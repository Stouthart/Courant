package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestServerHint(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		header http.Header
		want   time.Duration
	}{
		{http.Header{"Retry-After": {"120"}}, 2 * time.Minute},
		{http.Header{"Retry-After": {now.Add(time.Hour).Format(http.TimeFormat)}}, time.Hour},
		{http.Header{"Cache-Control": {"public, max-age=600"}}, 10 * time.Minute},
		{http.Header{"Retry-After": {"60"}, "Cache-Control": {"max-age=300"}}, 5 * time.Minute}, // the longer
		{http.Header{}, 0},
	} {
		if got := serverHint(c.header, now); got != c.want {
			t.Errorf("serverHint(%v) = %v, want %v", c.header, got, c.want)
		}
	}
}

// TestRefreshChecksOnlySelectedFolder checks that a folder's Refresh fetches that folder's feeds alone, leaving
// another folder's due feed for the next pass, and that a Refresh of every folder fetches them all.
func TestRefreshChecksOnlySelectedFolder(t *testing.T) {
	st := newTestStore(t)
	var selected, other atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/music" {
			selected.Add(1)
		} else {
			other.Add(1)
		}
		io.WriteString(w, `<rss version="2.0"><channel><title>Feed</title></channel></rss>`)
	}))
	defer server.Close()
	music, news := mustFolder(t, st, "Music"), mustFolder(t, st, "News")
	m := mustFeed(t, st, music, server.URL+"/music")
	n := mustFeed(t, st, news, server.URL+"/news")
	if _, err := st.db.Exec(`UPDATE feeds SET next_check = CASE WHEN id = ? THEN 9999999999 ELSE 0 END`, m); err != nil {
		t.Fatal(err)
	}
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext // the test server is on loopback, which publicOnly refuses
	defer f.tr.CloseIdleConnections()
	if err := f.refresh(music.Int64, time.Minute); err != nil { // returns as the pass ends, long before a minute
		t.Fatal(err)
	}
	if selected.Load() != 1 || other.Load() != 0 {
		t.Fatalf("folder refresh fetched selected=%d other=%d, want 1 and 0", selected.Load(), other.Load())
	}
	fd, err := st.getFeed(n)
	if err != nil || fd.NextCheck != 0 {
		t.Fatalf("unrelated due feed changed: %+v, %v", fd, err)
	}
	if err := f.refresh(0, time.Minute); err != nil {
		t.Fatal(err)
	}
	if selected.Load() != 2 || other.Load() != 1 {
		t.Fatalf("all-folder refresh fetched selected=%d other=%d, want 2 and 1", selected.Load(), other.Load())
	}
}

// TestRefreshJoins checks that presses of Refresh while a pass runs share one pass that waits for its turn, and that
// it checks their feeds once it runs.
func TestRefreshJoins(t *testing.T) {
	st := newTestStore(t)
	var fetched atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched.Add(1)
		io.WriteString(w, `<rss version="2.0"><channel><title>Feed</title></channel></rss>`)
	}))
	defer server.Close()
	music := mustFolder(t, st, "Music")
	mustFeed(t, st, music, server.URL+"/music")
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext // the test server is on loopback, which publicOnly refuses
	defer f.tr.CloseIdleConnections()
	f.mu.Lock() // a pass running
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if err := f.refresh(music.Int64, time.Minute); err != nil {
				t.Error(err)
			}
		})
	}
	time.Sleep(100 * time.Millisecond) // the three have pressed, and wait
	f.waiting.Lock()
	n := len(f.pending)
	f.waiting.Unlock()
	if n != 1 {
		t.Fatalf("%d passes waiting, want one", n)
	}
	f.mu.Unlock()
	wg.Wait()
	if n := fetched.Load(); n != 1 {
		t.Errorf("the feed was fetched %d times, want once", n)
	}
	if len(f.pending) != 0 {
		t.Errorf("%d passes still waiting", len(f.pending))
	}
}

// TestRefreshDuringCheck presses Refresh while the feed's own check is in flight: the press gets a check after it,
// as the one in flight writes the feed's next check when it ends.
func TestRefreshDuringCheck(t *testing.T) {
	st := newTestStore(t)
	var fetched atomic.Int32
	inFlight, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fetched.Add(1) == 1 {
			close(inFlight)
			<-release
		}
		io.WriteString(w, `<rss version="2.0"><channel><title>Feed</title></channel></rss>`)
	}))
	defer server.Close()
	music := mustFolder(t, st, "Music")
	mustFeed(t, st, music, server.URL+"/music")
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext // the test server is on loopback, which publicOnly refuses
	defer f.tr.CloseIdleConnections()
	passed := make(chan struct{})
	go func() { f.pass(false, 0); close(passed) }()
	<-inFlight
	done := make(chan error)
	go func() { done <- f.refresh(music.Int64, time.Minute) }()
	time.Sleep(100 * time.Millisecond) // pressed, and waiting for the check in flight
	close(release)
	<-passed
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := fetched.Load(); n != 2 {
		t.Errorf("the feed was fetched %d times, want twice", n)
	}
}

func TestTTLHint(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"<rss><channel><ttl>60</ttl></channel></rss>": time.Hour,
		"<rss><ttl> 15 </ttl></rss>":                  15 * time.Minute,
		"<rss><ttl>soon</ttl></rss>":                  0,
		"<feed></feed>":                               0,
	} {
		if got := ttlHint([]byte(in)); got != want {
			t.Errorf("ttlHint(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestPublicOnly(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:80", "192.168.8.2:8843", "10.1.2.3:80", "172.16.0.1:443",
		"[::1]:443", "[fe80::1]:80", "[fd2d:9903:d29f::1]:80", "100.100.1.1:80", "0.0.0.0:80", "[::ffff:192.168.8.1]:80"} {
		if err := publicOnly("tcp", addr, nil); !errors.Is(err, errLocal) {
			t.Errorf("publicOnly(%s) = %v, want errLocal", addr, err)
		}
	}
	for _, addr := range []string{"8.8.8.8:443", "93.184.216.34:80", "[2606:4700::1111]:443"} {
		if err := publicOnly("tcp", addr, nil); err != nil {
			t.Errorf("publicOnly(%s) = %v, want nil", addr, err)
		}
	}
}

func TestExplain(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{&statusError{403, "403 Forbidden"}, "refuses feed readers (HTTP 403 Forbidden)"},
		{&statusError{404, "404 Not Found"}, "Nothing at that address"},
		{fmt.Errorf("dial: %w", errLocal), "on your own network"},
		{errors.New("something else"), "Couldn't load that address: something else"},
	} {
		if got := explain(c.err).Error(); !strings.Contains(got, c.want) {
			t.Errorf("explain(%v) = %q, want it to contain %q", c.err, got, c.want)
		}
	}
}

func TestOgImage(t *testing.T) {
	base, _ := url.Parse("https://example.com/2026/11/article")
	for page, want := range map[string]string{
		`<meta property="og:image" content="https://cdn.example/a.jpg">`:                          "https://cdn.example/a.jpg",
		`<META content='/img/b.png?w=1200&amp;h=630' property='og:image' />`:                      "https://example.com/img/b.png?w=1200&h=630",
		`<meta property="og:title" content="T"><meta name="og:image" content="c.jpg">`:            "https://example.com/2026/11/c.jpg",
		`<meta property="og:image:width" content="1200">`:                                         "",
		`<meta name="twitter:image" content="/images/logo.png">`:                                  "https://example.com/images/logo.png",
		`<meta name="twitter:image" content="/t.png"><meta property="og:image" content="/o.jpg">`: "https://example.com/o.jpg",
		// An empty or unusable one is passed over, for the next og:image or the twitter:image.
		`<meta property="og:image" content=""><meta name="twitter:image" content="/t.png">`:              "https://example.com/t.png",
		`<meta property="og:image" content="data:bad"><meta property="og:image" content="/o.jpg">`:       "https://example.com/o.jpg",
		`<meta name="twitter:image" content="data:bad"><meta name="twitter:image:src" content="/t.png">`: "https://example.com/t.png",
		`<p>No head at all</p>`: "",
	} {
		if got := ogImage([]byte(page), base); got != want {
			t.Errorf("ogImage(%s) = %q, want %q", page, got, want)
		}
	}
}

// TestFeedLinksEscapedURL checks that &amp; in a page's feed link becomes &, as the browser would read it.
func TestFeedLinksEscapedURL(t *testing.T) {
	base, _ := url.Parse("https://example.com/news")
	got := feedLinks([]byte(`<link rel="alternate" type="application/rss+xml" href="/feed?a=1&amp;b=2">`), base)
	if len(got) != 1 || got[0].URL != "https://example.com/feed?a=1&b=2" {
		t.Fatalf("feedLinks = %+v", got)
	}
}

// TestCheckHints checks the schedule against the server's hints: never before its Retry-After or max-age, whatever
// the jitter, yet within the caps, failing or not; and an RSS <ttl> that keeps holding while the server answers
// 304 Not Modified. Each schedule is drawn 20 times, so jitter that undercuts a hint or a ttl, or overshoots a cap,
// shows.
func TestCheckHints(t *testing.T) {
	st := newTestStore(t)
	var unchanged atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/max-age":
			rw.Header().Set("Cache-Control", "max-age=7200")
		case "/forever":
			rw.Header().Set("Cache-Control", "max-age=31536000")
		case "/retry":
			rw.Header().Set("Retry-After", "7200")
			rw.WriteHeader(http.StatusServiceUnavailable)
			return
		case "/ttl":
			if r.Header.Get("If-None-Match") == `"v1"` {
				unchanged.Add(1)
				rw.WriteHeader(http.StatusNotModified)
				return
			}
			rw.Header().Set("ETag", `"v1"`)
			io.WriteString(rw, `<rss version="2.0"><channel><title>Feed</title><ttl>180</ttl></channel></rss>`)
			return
		}
		io.WriteString(rw, `<rss version="2.0"><channel><title>Feed</title></channel></rss>`)
	}))
	defer server.Close()
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext // the test server is on loopback, which publicOnly refuses
	folder := mustFolder(t, st, "News")
	check := func(id int64, manual bool) feed { // the feed as the check left it
		t.Helper()
		fd, err := st.getFeed(id)
		if err != nil {
			t.Fatal(err)
		}
		f.check(fd, manual)
		if fd, err = st.getFeed(id); err != nil {
			t.Fatal(err)
		}
		return fd
	}
	for _, c := range []struct {
		path       string
		floor, cap time.Duration
	}{
		{"/max-age", 2 * time.Hour, maxInterval},
		{"/forever", maxInterval, maxInterval},
		{"/retry", 2 * time.Hour, maxBackoff}, // while the backoff doubles past the cap
	} {
		id := mustFeed(t, st, folder, server.URL+c.path)
		for range 20 {
			before := time.Now().Unix()
			fd := check(id, true) // a manual check keeps the interval, so each draw is the same schedule
			lo, hi := before+int64(c.floor/time.Second), time.Now().Unix()+int64(c.cap/time.Second)
			if fd.NextCheck < lo || fd.NextCheck > hi {
				t.Fatalf("%s: next check in %d s, want %d to %d", c.path, fd.NextCheck-before, lo-before, hi-before)
			}
		}
	}
	id := mustFeed(t, st, folder, server.URL+"/ttl")
	for k := range 21 { // the first check reads the ttl; the 20 after it get 304, unchanged
		before := time.Now().Unix()
		if fd := check(id, k > 0); fd.Interval < 3*3600 || fd.NextCheck < before+3*3600 {
			t.Fatalf("check %d: interval %d s, next in %d s: below the feed's ttl of 3 hours", k, fd.Interval,
				fd.NextCheck-before)
		}
	}
	if unchanged.Load() != 20 {
		t.Fatalf("%d answers of 304, want 20", unchanged.Load())
	}
}
