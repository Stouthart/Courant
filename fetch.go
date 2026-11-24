package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"math/rand/v2"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mmcdole/gofeed"
)

const (
	minInterval  = 15 * time.Minute // a busy feed is checked at most this often
	maxInterval  = 6 * time.Hour    // a quiet feed at least this often
	maxBackoff   = 24 * time.Hour   // a failing feed at least this often
	keepFor      = 30 * 24 * time.Hour
	unreadWindow = 24 * time.Hour // an unread item counts this long after it was published (moveUnreadWindow)
	workers      = 4
	maxBody      = 16 << 20
	userAgent    = "Mozilla/5.0 (compatible; Courant/" + version + ")"
	accept       = "application/rss+xml, application/atom+xml, application/feed+json, " +
		"application/xml;q=0.9, text/xml;q=0.9, */*;q=0.8"
)

type fetcher struct {
	ctx       context.Context
	st        *store
	tr        *http.Transport
	mu        sync.Mutex // one pass at a time
	feeds     sync.Map   // feed id → *sync.Mutex: one check of a feed at a time, so a single check can run beside a pass
	lastPrune time.Time
	done      chan struct{}
	waiting   sync.Mutex
	pending   map[int64]*refreshRun // a Refresh's pass still waiting for its turn, by folder (0: all): one to join
}

// refreshRun is a Refresh's pass: done closes when it has run, err is marking its feeds due, set before.
type refreshRun struct {
	done chan struct{}
	err  error
}

func newFetcher(ctx context.Context, st *store) *fetcher {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil // a proxy would be the only address publicOnly sees, not the feed's
	tr.MaxIdleConnsPerHost = 2
	tr.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: publicOnly}).DialContext
	return &fetcher{ctx: ctx, st: st, tr: tr, done: make(chan struct{})}
}

// feedLock is the lock a check of one feed holds.
func (f *fetcher) feedLock(id int64) *sync.Mutex {
	m, _ := f.feeds.LoadOrStore(id, new(sync.Mutex))
	return m.(*sync.Mutex)
}

// checkNow checks one feed at once (Add feed, Check now, a new address). It doesn't wait for a running pass, only
// for that pass's check of this same feed; the result lands in the database as any check's does.
func (f *fetcher) checkNow(id int64) error {
	m := f.feedLock(id)
	m.Lock()
	defer m.Unlock()
	fd, err := f.st.getFeed(id)
	if err != nil {
		return err
	}
	f.check(fd, true)
	return nil
}

// errLocal refuses a connection to the router itself or the home network, so an address pasted in Add feed, or a
// feed's redirect, can't make Courant reach the LAN's devices and admin pages.
var errLocal = errors.New("a local network address")

var sharedSpace = netip.MustParsePrefix("100.64.0.0/10") // carrier-grade NAT, as private as 10/8

// publicOnly checks each address the fetcher dials, after DNS, so a name that resolves to the LAN is caught too.
func publicOnly(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast() ||
		sharedSpace.Contains(ip) {
		return errLocal
	}
	return nil
}

// statusError is an HTTP answer other than 200 or 304. Its text, such as "HTTP 404 Not Found", is what the feeds
// page shows; its code is what explain looks at.
type statusError struct {
	code   int
	status string
}

func (e *statusError) Error() string { return "HTTP " + e.status }

var errTooBig = fmt.Errorf("larger than %d MB", maxBody>>20)

// readBody reads at most maxBody bytes, and says so when there's more, rather than parsing a truncated feed and
// calling it "not a feed".
func readBody(r io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxBody+1))
	if err == nil && len(body) > maxBody {
		err = errTooBig
	}
	return body, err
}

// bare drops the `Get "<url>":` a failed request starts with: the feeds page already shows the address.
func bare(err error) error {
	if ue, ok := errors.AsType[*url.Error](err); ok {
		return ue.Err
	}
	return err
}

// moveUnreadWindow lets the counts go by the last unreadWindow, moved on at every pass, once a minute.
func (f *fetcher) moveUnreadWindow(now time.Time) {
	if err := f.st.moveUnreadWindow(now.Add(-unreadWindow).Unix()); err != nil {
		log.Print(err)
	}
}

// run checks the due feeds once a minute until the context ends.
func (f *fetcher) run(delay time.Duration) {
	defer close(f.done)
	f.moveUnreadWindow(time.Now()) // the counts right from the start, also after Courant was down a while
	select {
	case <-f.ctx.Done():
		return
	case <-time.After(delay):
	}
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		f.pass(false, 0)
		select {
		case <-f.ctx.Done():
			return
		case <-t.C:
		}
	}
}

// stop waits for run to end and for any pass a Refresh started.
func (f *fetcher) stop() {
	<-f.done
	f.mu.Lock()
}

// refresh makes a folder's feeds due, or every folder's for 0, and waits up to wait for the pass that checks them.
// Presses while a pass runs share one that waits for its turn, its folder's or every folder's, rather than queue a
// pass each; that one leaves the waiting as it starts, so a press after it gets its own. It makes the feeds due only
// then, with the pass before it done: a check in flight as you pressed writes its feed's next check as it ends, which
// would otherwise undo the press for that feed.
func (f *fetcher) refresh(folder int64, wait time.Duration) error {
	f.waiting.Lock()
	run, ok := f.pending[folder]
	if !ok {
		run, ok = f.pending[0]
	}
	if !ok {
		run = &refreshRun{done: make(chan struct{})}
		if f.pending == nil {
			f.pending = map[int64]*refreshRun{}
		}
		f.pending[folder] = run
		go func() {
			f.mu.Lock()
			f.waiting.Lock()
			delete(f.pending, folder)
			f.waiting.Unlock()
			if run.err = f.st.refreshFolder(folder); run.err == nil {
				f.passLocked(true, folder)
			}
			f.mu.Unlock()
			close(run.done)
		}()
	}
	f.waiting.Unlock()
	select {
	case <-run.done:
		return run.err
	case <-time.After(wait):
		return nil
	}
}

// pass checks the due feeds of folder, or every folder for 0, with one queue per host so a site serving several
// feeds gets one request at a time. manual marks a pass someone asked for with Refresh; see check.
func (f *fetcher) pass(manual bool, folder int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.passLocked(manual, folder)
}

// passLocked is pass, its lock held.
func (f *fetcher) passLocked(manual bool, folder int64) {
	if f.ctx.Err() != nil {
		return
	}
	now := time.Now()
	f.moveUnreadWindow(now)
	due, err := f.st.dueFeeds(now.Unix(), folder)
	if err != nil {
		log.Print(err)
		return
	}

	var queues [][]feed
	index := map[string]int{}
	for _, fd := range due {
		h := hostOf(fd.URL)
		i, ok := index[h]
		if !ok {
			i = len(queues)
			index[h] = i
			queues = append(queues, nil)
		}
		queues[i] = append(queues[i], fd)
	}

	ch := make(chan []feed)
	var wg sync.WaitGroup
	var added, failed atomic.Int64
	for range min(workers, len(queues)) {
		wg.Go(func() {
			for q := range ch {
				for _, fd := range q {
					m := f.feedLock(fd.ID)
					if !m.TryLock() {
						continue // being checked on its own right now
					}
					fresh, err := f.st.getFeed(fd.ID)
					if err != nil || fresh.NextCheck > now.Unix() {
						m.Unlock()
						continue // removed, or checked on its own since this pass began
					}
					n, err := f.check(fresh, manual)
					m.Unlock()
					added.Add(int64(n))
					if err != nil && f.ctx.Err() == nil {
						failed.Add(1)
					}
				}
			}
		})
	}
	for _, q := range queues {
		ch <- q
	}
	close(ch)
	wg.Wait()

	if added.Load() > 0 || failed.Load() > 0 {
		log.Printf("checked %d feeds: %d new items, %d failed", len(due), added.Load(), failed.Load())
	}
	if now.Sub(f.lastPrune) >= time.Hour {
		if err := f.st.prune(now.Add(-keepFor).Unix()); err != nil {
			log.Print(err)
		}
		f.lastPrune = now
	}
}

// check updates one feed and schedules its next check, counted from when the check ended: sooner when it had news,
// later when it didn't, and backing off while it fails. The jitter only ever adds time, so no wait is shorter than
// the interval. The server's own hint (Retry-After, max-age) is a floor, applied after the jitter, so a check never
// comes before the server asked, within the caps (maxInterval, maxBackoff), which keep a CDN that says a day, or a
// year, from stalling a feed. An RSS <ttl>, read with a feed's new content, is the least its interval drops to: the
// interval only grows while the feed is unchanged, so the ttl holds then too, across restarts as well. A manual
// check (Refresh, Check now) can shorten the interval but never stretches it: finding nothing minutes after the
// last check says nothing about how often the feed posts.
func (f *fetcher) check(fd feed, manual bool) (int, error) {
	if f.ctx.Err() != nil {
		return 0, f.ctx.Err()
	}
	start := time.Now()
	n, hint, ttl, err := f.update(&fd, start)
	if f.ctx.Err() != nil {
		return 0, f.ctx.Err() // shutting down: leave the schedule as it was
	}
	ival := time.Duration(fd.Interval) * time.Second
	var wait, limit time.Duration
	if err != nil {
		fd.Errors++
		fd.LastError = err.Error()
		wait, limit = ival<<min(fd.Errors, 10), maxBackoff
	} else {
		if n > 0 {
			ival = max(ival/2, minInterval)
		} else if !manual {
			ival = min(ival*3/2, maxInterval)
		}
		ival = min(max(ival, ttl), maxInterval)
		fd.Interval = int64(ival / time.Second)
		fd.Errors, fd.LastError, fd.LastOK = 0, "", start.Unix()
		wait, limit = ival, maxInterval
	}
	wait += time.Duration(rand.Float64() * 0.1 * float64(wait)) // up to 10 % more, so feeds don't move in lockstep
	wait = min(max(wait, hint), limit)
	if err := f.st.saveFeed(fd, time.Now().Add(wait).Unix()); err != nil {
		log.Print(err)
	}
	return n, err
}

// update fetches one feed and stores its new items. It returns how many were new, the server's hint for the
// earliest next check, and the feed's RSS <ttl> when its content changed (else 0).
func (f *fetcher) update(fd *feed, now time.Time) (int, time.Duration, time.Duration, error) {
	req, err := http.NewRequestWithContext(f.ctx, http.MethodGet, fd.URL, nil)
	if err != nil {
		return 0, 0, 0, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", accept)
	if fd.ETag != "" {
		req.Header.Set("If-None-Match", fd.ETag)
	}
	if fd.Modified != "" {
		req.Header.Set("If-Modified-Since", fd.Modified)
	}

	permanent := true // while every redirect is a 301 or 308, the feed has moved for good
	client := http.Client{
		Transport: f.tr,
		Timeout:   30 * time.Second,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			if c := r.Response.StatusCode; c != http.StatusMovedPermanently && c != http.StatusPermanentRedirect {
				permanent = false
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, 0, 0, bare(err)
	}
	defer resp.Body.Close()

	hint := serverHint(resp.Header, now)
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotModified:
		if permanent {
			fd.URL = resp.Request.URL.String()
		}
		return 0, hint, 0, nil
	default:
		return 0, hint, 0, &statusError{resp.StatusCode, resp.Status}
	}

	body, err := readBody(resp.Body)
	if err != nil {
		return 0, hint, 0, err
	}
	h := fnv.New64a()
	h.Write(body)
	sum := int64(h.Sum64())
	n, ttl := 0, time.Duration(0)
	if sum != fd.Hash { // a server without ETag or Last-Modified still sends the same bytes
		parsed, err := gofeed.NewParser().Parse(bytes.NewReader(body))
		if err != nil {
			mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
			return 0, hint, 0, fmt.Errorf("not a feed (%s)", cmp.Or(mt, "no content type"))
		}
		items := convert(parsed, resp.Request.URL, now)
		f.pageImages(fd.ID, items)
		n, err = f.st.addItems(fd.ID, items)
		if err != nil {
			return 0, hint, 0, err
		}
		fd.Hash = sum
		ttl = ttlHint(body)
	}
	// Only a body that parsed updates these, so a broken feed isn't later mistaken for an unchanged one.
	if permanent {
		fd.URL = resp.Request.URL.String()
	}
	fd.ETag, fd.Modified = resp.Header.Get("ETag"), resp.Header.Get("Last-Modified")
	return n, hint, ttl, nil
}

// serverHint reads how long the server asks to be left alone: Retry-After or Cache-Control max-age.
func serverHint(h http.Header, now time.Time) time.Duration {
	var d time.Duration
	if v := h.Get("Retry-After"); v != "" {
		if s, err := strconv.Atoi(v); err == nil {
			d = time.Duration(s) * time.Second
		} else if t, err := http.ParseTime(v); err == nil {
			d = t.Sub(now)
		}
	}
	for part := range strings.SplitSeq(h.Get("Cache-Control"), ",") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(part), "max-age="); ok {
			if s, err := strconv.Atoi(v); err == nil {
				d = max(d, time.Duration(s)*time.Second)
			}
		}
	}
	return d
}

// ttlHint reads an RSS <ttl>, the feed's own minimum time between checks, in minutes.
func ttlHint(body []byte) time.Duration {
	_, rest, ok := bytes.Cut(body, []byte("<ttl>"))
	if !ok {
		return 0
	}
	v, _, ok := bytes.Cut(rest, []byte("<"))
	if !ok {
		return 0
	}
	m, err := strconv.Atoi(string(bytes.TrimSpace(v)))
	if err != nil || m <= 0 {
		return 0
	}
	return time.Duration(m) * time.Minute
}

func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Hostname()
	}
	return raw
}
