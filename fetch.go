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
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"runtime/metrics"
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
	quietAfter   = 2 * keepFor    // a feed that gave no new article for twice what Courant keeps is quiet (feedRow.Quiet)
	unreadWindow = 24 * time.Hour // an unread item counts this long after it was published (moveUnreadWindow)
	workers      = 8              // feeds checked at once, at most; one at a time per site (pass)
	maxBody      = 16 << 20
	maxFeed      = 4 << 20 // of a feed: parsing one can take 70 times its size in memory; an image may be maxBody
	userAgent    = "Mozilla/5.0 (compatible; Courant/" + version + ")"
	accept       = "application/rss+xml, application/atom+xml, application/feed+json, " +
		"application/xml;q=0.9, text/xml;q=0.9, */*;q=0.8"
)

type fetcher struct {
	ctx       context.Context
	st        *store
	bk        *backups
	tr        *http.Transport
	mu        sync.Mutex // one pass at a time
	feeds     sync.Map   // feed id → *sync.Mutex: one check of a feed at a time, so a single check can run beside a pass
	given     sync.Map   // feed id → given: what the address a redirect led to gave to ask it again; see update
	lastPrune time.Time
	done      chan struct{}
	waiting   sync.Mutex
	pending   map[int64]*refreshRun // a Refresh's pass still waiting for its turn, by folder (0: all): one to join
	failing   *refreshRun           // Check failing feeds' pass, from the press until it has run: one to join
	quietMu   sync.Mutex
	quiet     map[int64]quietFeed // the feeds whose check had no answer since a site last replied
	again     map[int64]int64     // the feeds of an outage that ended, to make due again, with their next check
}

// refreshRun is a pass someone asked for (Refresh, Check failing feeds): done closes when it has run, err is marking
// its feeds due, set before.
type refreshRun struct {
	done chan struct{}
	err  error
}

// quietFeed is a feed without an answer: its site, and the next check that check gave it.
type quietFeed struct {
	host string
	next int64
}

func newFetcher(ctx context.Context, st *store) *fetcher {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil // a proxy would be the only address publicOnly sees, not the feed's
	tr.MaxIdleConnsPerHost = 2
	tr.MaxResponseHeaderBytes = 256 << 10 // a site's headers are a few kB: not the megabytes Go would take
	tr.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: publicOnly}).DialContext
	return &fetcher{ctx: ctx, st: st, tr: tr, done: make(chan struct{}), quiet: map[int64]quietFeed{},
		again: map[int64]int64{}}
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

// redirect follows a redirect as a feed's check and a page Courant reads (discover.go) do: nine at most (ten requests,
// Go's own limit), and none hands on the address before it (Referer), which can carry a feed's key. The image cache
// has its own (images.go).
func redirect(r *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("too many redirects")
	}
	r.Header.Del("Referer")
	return nil
}

// errLocal refuses a connection to the router itself (its own internet address too) or the home network, so an
// address pasted in Add feed, or a feed's redirect, can't make Courant reach the LAN's devices and admin pages.
var errLocal = errors.New("a local network address")

// notPublic are the addresses that aren't the internet's though they're neither private nor link-local: reserved
// ones, and those that carry another address inside, a home one too (6to4).
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // this network
	netip.MustParsePrefix("100.64.0.0/10"),   // carrier-grade NAT, as private as 10/8
	netip.MustParsePrefix("192.0.0.0/24"),    // protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // documentation
	netip.MustParsePrefix("192.88.99.0/24"),  // 6to4 relays
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // documentation
	netip.MustParsePrefix("203.0.113.0/24"),  // documentation
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved
	netip.MustParsePrefix("2001::/23"),       // protocol assignments
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
	netip.MustParsePrefix("2002::/16"),       // 6to4, which can carry a home address
	netip.MustParsePrefix("3fff::/20"),       // documentation
}

// internetIPv6 are the internet's IPv6 addresses: NAT64's (64:ff9b::), which can carry a home address too, aren't.
var internetIPv6 = netip.MustParsePrefix("2000::/3")

// public: ip is an address on the internet: a global one, not private, not one of notPublic, as SoDeck checks a
// radio station's.
func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is6() && !internetIPv6.Contains(ip) {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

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
	if ip = ip.Unmap(); !public(ip) || ownAddr(ip) {
		return errLocal
	}
	return nil
}

// ownAddr: ip is an address of this machine's own, as its interfaces have them now, as the router's internet address
// when Courant runs on it, which could reach its services or a port it forwards home, or one of its network's devices
// over IPv6 (ownOf); all are, while they can't be read.
func ownAddr(ip netip.Addr) bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return true
	}
	return ownOf(ip, addrs)
}

// ownOf: ip is one of addrs, or an IPv6 address in the network of one of them, 48 bits or longer: the devices of the
// home network, whose IPv6 addresses are as global as the internet's, so public lets them by.
func ownOf(ip netip.Addr, addrs []net.Addr) bool {
	for _, a := range addrs {
		p, err := netip.ParsePrefix(a.String())
		if err != nil {
			continue
		}
		if p.Addr().Unmap() == ip || ip.Is6() && p.Addr().Is6() && p.Bits() >= 48 && p.Contains(ip) {
			return true
		}
	}
	return false
}

// statusError is an HTTP answer other than 200 or 304. Its text, such as "HTTP 404 Not Found", is what the feeds
// page shows; its code is what explain looks at.
type statusError struct {
	code   int
	status string
}

func (e *statusError) Error() string { return "HTTP " + e.status }

var errTooBig = fmt.Errorf("larger than %d MB", maxBody>>20)

var errFeedTooBig = fmt.Errorf("larger than %d MB", maxFeed>>20)

// tooManyItems is more items than a feed may list to be parsed: ten times what a check takes (maxItems). Empty items
// by the hundred thousand, as a broken or hostile feed can send within maxFeed, take hundreds of times their bytes in
// memory to parse.
const tooManyItems = 10 * maxItems

var errTooManyItems = fmt.Errorf("more than %s articles", num(tooManyItems))

var errTooHeavy = errors.New("more than Courant can read")

// parseMemory and parseTime are the most that parsing one feed may take, as bounded checks them at each read: the
// work on the 512 bytes before goes on, and the heap is all of Courant's, not the feed's alone. A real feed of almost
// maxFeed takes 25 to 60 MB and well under a second on a Mac, where 90 kB made for it takes 1.7 GB, and 400 kB half a
// minute: gofeed copies the namespaces in scope for each tag, and a long xml:base into each link.
const (
	parseMemory = 128 << 20
	parseTime   = 10 * time.Second
)

// bounded hands gofeed a feed's body, 512 bytes at a time, until the heap has grown to most or its time is up.
type bounded struct {
	io.Reader
	heap  []metrics.Sample
	most  uint64
	until time.Time
}

func (b *bounded) Read(p []byte) (int, error) {
	if metrics.Read(b.heap); b.heap[0].Value.Uint64() > b.most || time.Now().After(b.until) {
		return 0, errTooHeavy
	}
	return b.Reader.Read(p[:min(len(p), 512)])
}

// parsing lets one feed be parsed at a time: eight checks at once (workers) would take eight times the memory.
var parsing = make(chan struct{}, 1)

// parseFeed parses body as a feed, one at a time (parsing), unless it lists tooManyItems or more.
func parseFeed(body []byte) (*gofeed.Feed, error) {
	if listed(body) >= tooManyItems {
		return nil, errTooManyItems
	}
	parsing <- struct{}{}
	defer func() { <-parsing }()
	heap := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(heap)
	return gofeed.NewParser().Parse(&bounded{bytes.NewReader(body), heap, heap[0].Value.Uint64() + parseMemory,
		time.Now().Add(parseTime)})
}

// listed counts the items body lists, or more: each RSS item's and Atom entry's opening tag, or in JSON, which starts
// with a brace, each object, by its brace outside the strings: not those in an article's text, as its code's.
func listed(body []byte) int {
	b := bytes.TrimLeft(body, "\ufeff \t\r\n")
	if len(b) == 0 || b[0] != '{' {
		return bytes.Count(body, []byte("<item")) + bytes.Count(body, []byte("<entry"))
	}
	n, in, escaped := 0, false, false
	for _, c := range b {
		switch {
		case escaped:
			escaped = false
		case in && c == '\\':
			escaped = true
		case c == '"':
			in = !in
		case !in && c == '{':
			n++
		}
	}
	return n
}

// readBody reads at most limit bytes, and says so (tooBig) when there's more, rather than parsing a truncated feed and
// calling it "not a feed".
func readBody(r io.Reader, limit int, tooBig error) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err == nil && len(body) > limit {
		err = tooBig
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

// moveUnreadWindow lets the counts go by the last unreadWindow, moved on at every pass, once a minute. false when that
// can't be written.
func (f *fetcher) moveUnreadWindow(now time.Time) bool {
	err := f.st.moveUnreadWindow(now.Add(-unreadWindow).Unix())
	if err != nil {
		log.Print(err)
	}
	return err == nil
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
		f.pass()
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
				f.passLocked(folder, checkWorking)
			}
			f.mu.Unlock()
			close(run.done)
		}()
	}
	f.waiting.Unlock()
	_, err := run.wait(wait)
	return err
}

// wait waits up to d for run's pass: whether it ended, and its error.
func (run *refreshRun) wait(d time.Duration) (bool, error) {
	select {
	case <-run.done:
		return true, run.err
	case <-time.After(d):
		return false, nil
	}
}

// pass checks the feeds that are due, every folder's, as the schedule has it.
func (f *fetcher) pass() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.passLocked(0, checkDue)
}

// given is what an address a redirect led to gave to ask it again "only if changed": its ETag and Last-Modified.
type given struct{ from, etag, modified string }

// checkMode is which of the due feeds a pass checks: all of them, on the schedule; the working ones alone, for
// Refresh, which leaves failing feeds to the schedule so it doesn't wait for their timeouts, also one that happens to
// be due; or the failing ones alone, for Check failing feeds, so a working feed that happens to be due doesn't keep
// that waiting. The last two are passes someone asked for (manual; see check).
type checkMode uint8

const (
	checkDue checkMode = iota
	checkWorking
	checkFailing
)

// passLocked checks the due feeds of folder, or every folder for 0, its lock held, with one queue per host so a site
// serving several feeds gets one request at a time.
func (f *fetcher) passLocked(folder int64, mode checkMode) {
	if f.ctx.Err() != nil {
		return
	}
	now := time.Now()
	if !f.moveUnreadWindow(now) {
		return // as on a full drive: what the checks found would be lost, and every feed due asked again each minute
	}
	due, err := f.st.dueFeeds(now.Unix(), folder, mode == checkWorking, mode == checkFailing)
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
					if err != nil || fresh.NextCheck > now.Unix() ||
						mode == checkWorking && fresh.Errors > 0 || mode == checkFailing && fresh.Errors == 0 {
						m.Unlock()
						continue // removed, or checked on its own since this pass began: no longer one of this pass's
					}
					n, err := f.check(fresh, mode != checkDue)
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
	var replied atomic.Bool // its site replied, as it did: Courant's internet works (replied, heard)
	ctx := httptrace.WithClientTrace(f.ctx, &httptrace.ClientTrace{GotFirstResponseByte: func() {
		replied.Store(true)
		f.replied(fd.ID)
	}})
	was := fd.URL
	n, hint, ttl, err := f.update(ctx, &fd, start)
	if f.ctx.Err() != nil {
		return 0, f.ctx.Err() // shutting down: leave the schedule as it was
	}
	ival := time.Duration(fd.Interval) * time.Second
	var wait, limit time.Duration
	if err != nil {
		fd.Errors++
		fd.LastError = clip(err.Error(), maxError)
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
	next := time.Now().Add(wait).Unix()
	if kept, err := f.st.saveFeed(fd, next); err != nil {
		log.Print(err)
	} else if kept != "" && kept != was && f.bk != nil {
		f.bk.later() // the feed moved for good: the feeds' backup names its new address, as an export does
	}
	f.heard(fd, next, replied.Load(), err)
	return n, err
}

// offlineHosts: this many different sites in a row without an answer, and none with one in between, is Courant's own
// internet down, not the sites.
const offlineHosts = 3

// replied notes a reply from feed id's site as it comes, whatever comes of it (an error, a body cut short): Courant's
// internet works. It ends the run of feeds noted without an answer before it (heard), and when that run had
// offlineHosts sites or more, Courant was offline: those feeds are due again, checked at the next pass rather than
// after the backoff their failure gave them, but for the one that replied, whose check gives its own. A reply comes
// on its connection's goroutine, so this only notes them; the next check to end makes them due. One site that's down,
// or two, keep their backoff.
func (f *fetcher) replied(id int64) {
	f.quietMu.Lock()
	defer f.quietMu.Unlock()
	hosts := map[string]bool{}
	for _, q := range f.quiet {
		hosts[q.host] = true
	}
	if len(hosts) >= offlineHosts {
		for qid, q := range f.quiet {
			if qid != id {
				f.again[qid] = q.next
			}
		}
	}
	clear(f.quiet)
}

// heard notes how a check went, next the next check it gave the feed: without a reply from its site (replied) and
// without an answer at all (noAnswer), its feed joins the run; any other check, as one of a local address (errLocal),
// neither adds nor ends. Then it makes the feeds of an ended outage due again, each while it keeps the next check it
// was noted with, so one checked since keeps that check's (a newer check's Retry-After, say).
func (f *fetcher) heard(fd feed, next int64, replied bool, err error) {
	f.quietMu.Lock()
	if !replied && err != nil && noAnswer(err) {
		f.quiet[fd.ID] = quietFeed{hostOf(fd.URL), next}
	}
	again := f.again
	if len(again) > 0 {
		f.again = map[int64]int64{}
	}
	f.quietMu.Unlock()
	if len(again) == 0 {
		return
	}
	n, err := f.st.dueAgain(again)
	if err != nil {
		log.Print(err)
		return
	}
	log.Printf("online again: the %d feeds that had no answer meanwhile are checked again", n)
}

// noAnswer: a check had no answer at all, as while Courant's internet is down: no name lookup (but a name the
// lookup says doesn't exist), no connection, no reply in time. A refused address (errLocal), or any reply, even an
// error, is an answer.
func noAnswer(err error) bool {
	if errors.Is(err, errLocal) {
		return false
	}
	if de, ok := errors.AsType[*net.DNSError](err); ok {
		return !de.IsNotFound
	}
	if oe, ok := errors.AsType[*net.OpError](err); ok {
		return oe.Op == "dial" || oe.Timeout()
	}
	if timedOut(err) {
		return true
	}
	return errors.Is(err, context.DeadlineExceeded)
}

// timedOut: a network error that says it ran out of time.
func timedOut(err error) bool {
	ne, ok := errors.AsType[net.Error](err)
	return ok && ne.Timeout()
}

// recheckFailing makes the failing feeds due, once the pass before it is done, and checks them, as refresh does the
// working ones (Settings › Check failing feeds, as after an outage too short for heard to notice). Presses until its
// pass has run share it, as its feeds are all due by then: a press after it starts another.
func (f *fetcher) recheckFailing() *refreshRun {
	f.waiting.Lock()
	defer f.waiting.Unlock()
	if f.failing != nil {
		return f.failing
	}
	run := &refreshRun{done: make(chan struct{})}
	f.failing = run
	go func() {
		f.mu.Lock()
		if run.err = f.st.dueFailing(); run.err == nil {
			f.passLocked(0, checkFailing)
		}
		f.mu.Unlock()
		f.waiting.Lock()
		f.failing = nil
		f.waiting.Unlock()
		close(run.done)
	}()
	return run
}

// checkingFailing: Check failing feeds' pass waits for its turn or runs; never without a fetcher (a test's web).
func (f *fetcher) checkingFailing() bool {
	if f == nil {
		return false
	}
	f.waiting.Lock()
	defer f.waiting.Unlock()
	return f.failing != nil
}

// update fetches one feed and stores its new items. It returns how many were new, the server's hint for the
// earliest next check, and the feed's RSS <ttl> when its content changed (else 0).
func (f *fetcher) update(ctx context.Context, fd *feed, now time.Time) (int, time.Duration, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fd.URL, nil)
	if err != nil {
		return 0, 0, 0, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", accept)
	// "Only if changed" (ETag, Last-Modified) is asked of the address that gave those alone. The feed's own address
	// has them in the database, with the feed. One a redirect led to has them here, in memory, with that address
	// (given), which a redirect for the moment leads to again and again; after a start such a feed is fetched whole
	// once. Any other address is asked for the feed whole: one a redirect newly leads to, or the feed's own once the
	// redirect is gone, never answers "not changed" for what another address had, so the feed's relative links are
	// read from where it is. Go hands a redirect's request the first one's headers at every step, so each step is
	// set here.
	from, etag, modified := req.URL.String(), fd.ETag, fd.Modified
	if v, ok := f.given.Load(fd.ID); ok {
		g := v.(given)
		from, etag, modified = g.from, g.etag, g.modified
	}
	conditions := func(r *http.Request) {
		r.Header.Del("If-None-Match")
		r.Header.Del("If-Modified-Since")
		if r.URL.String() != from {
			return
		}
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		if modified != "" {
			r.Header.Set("If-Modified-Since", modified)
		}
	}
	conditions(req)

	permanent := true // while every redirect is a 301 or 308, the feed has moved for good
	client := http.Client{
		Transport: f.tr,
		Timeout:   30 * time.Second,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if c := r.Response.StatusCode; c != http.StatusMovedPermanently && c != http.StatusPermanentRedirect {
				permanent = false
			}
			conditions(r)
			return redirect(r, via)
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
		// "Not changed" in answer to no condition, as from an address a redirect newly leads to: nothing was read,
		// so nothing is taken for unchanged.
		if resp.Request.Header.Get("If-None-Match") == "" && resp.Request.Header.Get("If-Modified-Since") == "" {
			return 0, hint, 0, &statusError{resp.StatusCode, resp.Status}
		}
		if permanent { // a redirect that was temporary can become permanent while its feed stays unchanged
			fd.URL = cmp.Or(resolve(nil, resp.Request.URL.String()), fd.URL)
		}
		return 0, hint, 0, nil
	default:
		return 0, hint, 0, &statusError{resp.StatusCode, resp.Status}
	}

	body, err := readBody(resp.Body, maxFeed, errFeedTooBig)
	if err != nil {
		return 0, hint, 0, err
	}
	// The same bytes from another address aren't the same feed: its relative links and images lead from there. So
	// the address the feed came from counts with its bytes, and a feed that moved, for good or for the moment, is
	// read again.
	final := resp.Request.URL.String()
	h := fnv.New64a()
	io.WriteString(h, final+"\x00")
	h.Write(body)
	sum := int64(h.Sum64())
	n, ttl := 0, time.Duration(0)
	if sum != fd.Hash { // a server without ETag or Last-Modified still sends the same bytes
		parsed, err := parseFeed(body)
		if errors.Is(err, errTooManyItems) || errors.Is(err, errTooHeavy) {
			return 0, hint, 0, err
		} else if err != nil {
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
	if permanent { // where it moved to, unless that's longer than an address may be (maxAddr)
		fd.URL = cmp.Or(resolve(nil, final), fd.URL)
	}
	etag, modified = validator(resp.Header.Get("ETag")), validator(resp.Header.Get("Last-Modified"))
	if resp.Request.Response == nil { // the feed's own address answered: what it gave is kept with the feed
		fd.ETag, fd.Modified = etag, modified
		f.given.Delete(fd.ID)
	} else { // a redirect led here: kept with this address, and not with the feed, whose address it isn't (yet)
		fd.ETag, fd.Modified = "", ""
		f.given.Store(fd.ID, given{final, etag, modified})
	}
	return n, hint, ttl, nil
}

// validator is an ETag or a Last-Modified as kept, to send back at the next check: none for one longer than any real
// one, which would be stored and sent with every check.
func validator(v string) string {
	if len(v) > 1024 {
		return ""
	}
	return v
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
