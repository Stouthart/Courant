package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mmcdole/gofeed"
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
	var selected, other, failing atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/music":
			selected.Add(1)
		case "/failing":
			failing.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		default:
			other.Add(1)
		}
		io.WriteString(w, `<rss version="2.0"><channel><title>Feed</title></channel></rss>`)
	}))
	defer server.Close()
	music, news := mustFolder(t, st, "Music"), mustFolder(t, st, "News")
	m := mustFeed(t, st, music, server.URL+"/music")
	n := mustFeed(t, st, news, server.URL+"/news")
	bad := mustFeed(t, st, music, server.URL+"/failing")
	if _, err := st.db.Exec(`UPDATE feeds SET next_check = CASE WHEN id = ? THEN 9999999999 ELSE 0 END,
		errors = id = ?`, m, bad); err != nil {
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
	if n := failing.Load(); n != 0 {
		t.Errorf("Refresh checked the due failing feed %d times", n)
	}
	f.pass()
	if n := failing.Load(); n != 1 {
		t.Errorf("after the scheduled pass, failing feed was checked %d times; want once", n)
	}
}

// TestFeedRedirectChangesBase checks that a feed that moves for good, its bytes and its ETag the same at the new
// address, has its relative links and images read again from there, and that the feeds' backup names the new address.
func TestFeedRedirectChangesBase(t *testing.T) {
	st := newTestStore(t)
	var moved atomic.Bool
	body := `<rss version="2.0"><channel><title>Feed</title><item><guid>article-id</guid>
		<title>Article</title><link>article</link><description><![CDATA[<img src="photo.jpg">]]></description>
		</item></channel></rss>`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start/feed" && moved.Load() {
			http.Redirect(w, r, "/end/feed", http.StatusMovedPermanently)
			return
		}
		if r.Header.Get("If-None-Match") == `"v1"` || r.Header.Get("If-Modified-Since") != "" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Last-Modified", "Tue, 24 Nov 2026 10:00:00 GMT")
		io.WriteString(w, body)
	}))
	defer server.Close()
	f := newFetcher(t.Context(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext
	defer f.tr.CloseIdleConnections()
	id := mustFeed(t, st, mustFolder(t, st, "News"), server.URL+"/start/feed")
	bk := &backups{st: st, dir: t.TempDir()}
	bk.save()
	f.bk = bk
	if err := f.checkNow(id); err != nil {
		t.Fatal(err)
	}
	moved.Store(true)
	if err := f.checkNow(id); err != nil {
		t.Fatal(err)
	}
	var link, image string
	if err := st.ro.QueryRow(`SELECT link, image FROM items WHERE feed_id = ?`, id).Scan(&link, &image); err != nil {
		t.Fatal(err)
	}
	if link != server.URL+"/end/article" || image != server.URL+"/end/photo.jpg" {
		t.Errorf("after moving the feed, link = %q, image = %q", link, image)
	}
	bk.wait() // the backup is written off the check's path
	names, err := bk.list()
	if err != nil || len(names) == 0 {
		t.Fatalf("no backup: %v", err)
	}
	file, err := os.ReadFile(filepath.Join(bk.dir, names[len(names)-1]))
	if err != nil || !bytes.Contains(file, []byte(`xmlUrl="`+server.URL+`/end/feed"`)) {
		t.Errorf("backup does not have the new address: %s (%v)", file, err)
	}
}

// TestFeedRedirectForNowKeepsConditions checks that a feed behind a redirect for the moment (302) still asks only
// for what changed: the conditions it got where the redirect leads go there again, and "not changed" spares its body.
func TestFeedRedirectForNowKeepsConditions(t *testing.T) {
	st := newTestStore(t)
	var whole, spared atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start/feed" {
			http.Redirect(w, r, "/now/feed", http.StatusFound)
			return
		}
		if r.Header.Get("If-None-Match") == `"v1"` {
			spared.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		whole.Add(1)
		w.Header().Set("ETag", `"v1"`)
		io.WriteString(w, `<rss version="2.0"><channel><title>Feed</title></channel></rss>`)
	}))
	defer server.Close()
	f := newFetcher(t.Context(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext
	defer f.tr.CloseIdleConnections()
	id := mustFeed(t, st, mustFolder(t, st, "News"), server.URL+"/start/feed")
	for range 2 {
		if err := f.checkNow(id); err != nil {
			t.Fatal(err)
		}
	}
	if whole.Load() != 1 || spared.Load() != 1 {
		t.Errorf("the feed's body was sent %d times and spared %d times; want once each", whole.Load(), spared.Load())
	}
	if fd, err := st.getFeed(id); err != nil || fd.URL != server.URL+"/start/feed" {
		t.Errorf("address = %q, %v; a redirect for the moment doesn't move the feed", fd.URL, err)
	}
}

func TestFeedRedirectBecomesPermanentWithoutNewBody(t *testing.T) {
	st := newTestStore(t)
	var moved atomic.Bool
	var whole atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/feed" {
			code := http.StatusFound
			if moved.Load() {
				code = http.StatusMovedPermanently
			}
			http.Redirect(w, r, "/new/feed", code)
			return
		}
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		whole.Add(1)
		w.Header().Set("ETag", `"v1"`)
		io.WriteString(w, `<rss version="2.0"><channel><title>Feed</title></channel></rss>`)
	}))
	defer server.Close()
	f := newFetcher(t.Context(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext
	defer f.tr.CloseIdleConnections()
	id := mustFeed(t, st, mustFolder(t, st, "News"), server.URL+"/feed")
	f.bk = &backups{st: st, dir: t.TempDir()}
	f.bk.save()
	for range 2 {
		if err := f.checkNow(id); err != nil {
			t.Fatal(err)
		}
		moved.Store(true)
	}
	f.bk.wait()
	fd, err := st.getFeed(id)
	if err != nil || fd.URL != server.URL+"/new/feed" {
		t.Errorf("a permanent redirect with an unchanged body wasn't saved: %+v, %v", fd, err)
	}
	var opml bytes.Buffer
	if err := writeOPML(&opml, st); err != nil || !strings.Contains(opml.String(), `xmlUrl="`+server.URL+`/new/feed"`) {
		t.Errorf("the export keeps the old address: %s, %v", opml.String(), err)
	}
	names, err := f.bk.list()
	if err != nil || len(names) == 0 {
		t.Fatalf("no backup: %v", err)
	}
	file, err := os.ReadFile(filepath.Join(f.bk.dir, names[len(names)-1]))
	if err != nil || !bytes.Contains(file, []byte(`xmlUrl="`+server.URL+`/new/feed"`)) {
		t.Errorf("the backup keeps the old address: %s, %v", file, err)
	}
	if whole.Load() != 1 {
		t.Errorf("an unchanged feed was downloaded %d times", whole.Load())
	}
}

// TestFeedRedirectLeadsElsewhere checks that a redirect for the moment that leads to another address than before,
// alone or behind a move for good, has the feed read again from there, though its bytes and its ETag are the same:
// the conditions of the address before aren't asked of the new one, and the relative link follows.
func TestFeedRedirectLeadsElsewhere(t *testing.T) {
	for _, first := range []int{http.StatusFound, http.StatusMovedPermanently} {
		st := newTestStore(t)
		var to atomic.Value
		to.Store("/one/feed")
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/start/feed":
				if first == http.StatusFound {
					http.Redirect(w, r, to.Load().(string), http.StatusFound)
				} else {
					http.Redirect(w, r, "/moved/feed", http.StatusMovedPermanently)
				}
				return
			case "/moved/feed":
				http.Redirect(w, r, to.Load().(string), http.StatusFound)
				return
			}
			if r.Header.Get("If-None-Match") == `"v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"v1"`)
			io.WriteString(w, `<rss version="2.0"><channel><title>Feed</title><item><guid>article-id</guid>
				<title>Article</title><link>article</link></item></channel></rss>`)
		}))
		f := newFetcher(t.Context(), st)
		f.tr.DialContext = (&net.Dialer{}).DialContext
		id := mustFeed(t, st, mustFolder(t, st, "News"), server.URL+"/start/feed")
		link := func() string {
			t.Helper()
			if err := f.checkNow(id); err != nil {
				t.Fatal(err)
			}
			var l string
			if err := st.ro.QueryRow(`SELECT link FROM items WHERE feed_id = ?`, id).Scan(&l); err != nil {
				t.Fatal(err)
			}
			return strings.TrimPrefix(l, server.URL)
		}
		if l := link(); l != "/one/article" {
			t.Errorf("first step %d: link = %q, want /one/article", first, l)
		}
		if l := link(); l != "/one/article" { // the same address again: "not changed" is fine there
			t.Errorf("first step %d, again: link = %q, want /one/article", first, l)
		}
		to.Store("/two/feed")
		if l := link(); l != "/two/article" {
			t.Errorf("first step %d, led elsewhere: link = %q, want /two/article", first, l)
		}
		f.tr.CloseIdleConnections()
		server.Close()
	}
}

// TestFeedRedirectGoneOverRestart checks that a feed whose redirect is gone when Courant starts again is asked whole
// at its own address: what the redirect's destination gave isn't kept with the feed, so the feed's own address,
// though it has the same bytes and ETag, doesn't answer "not changed", and the relative link is read from there.
func TestFeedRedirectGoneOverRestart(t *testing.T) {
	st := newTestStore(t)
	var redirects atomic.Bool
	redirects.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start/feed" && redirects.Load() {
			http.Redirect(w, r, "/now/feed", http.StatusFound)
			return
		}
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		io.WriteString(w, `<rss version="2.0"><channel><title>Feed</title><item><guid>article-id</guid>
			<title>Article</title><link>article</link></item></channel></rss>`)
	}))
	defer server.Close()
	id := mustFeed(t, st, mustFolder(t, st, "News"), server.URL+"/start/feed")
	link := func() string {
		t.Helper()
		f := newFetcher(t.Context(), st) // a fetcher of its own each time, as after a start
		f.tr.DialContext = (&net.Dialer{}).DialContext
		defer f.tr.CloseIdleConnections()
		if err := f.checkNow(id); err != nil {
			t.Fatal(err)
		}
		var l string
		if err := st.ro.QueryRow(`SELECT link FROM items WHERE feed_id = ?`, id).Scan(&l); err != nil {
			t.Fatal(err)
		}
		return strings.TrimPrefix(l, server.URL)
	}
	if l := link(); l != "/now/article" {
		t.Errorf("behind the redirect: link = %q, want /now/article", l)
	}
	redirects.Store(false)
	if l := link(); l != "/start/article" {
		t.Errorf("the redirect gone, after a start: link = %q, want /start/article", l)
	}
	if fd, err := st.getFeed(id); err != nil || fd.ETag != `"v1"` {
		t.Errorf("ETag kept with the feed = %q, %v; its own address gave one", fd.ETag, err)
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
	go func() { f.pass(); close(passed) }()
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

// TestPublicOnly: only an address on the internet is dialed: not the home network's, the machine's own, a reserved
// one, or one that carries a home address inside (NAT64, 6to4, IPv4-compatible).
func TestPublicOnly(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:80", "192.168.8.2:8843", "10.1.2.3:80", "172.16.0.1:443",
		"[::1]:443", "[fe80::1]:80", "[fd2d:9903:d29f::1]:80", "100.100.1.1:80", "0.0.0.0:80", "[::ffff:192.168.8.1]:80",
		"[64:ff9b::c0a8:802]:80", "[2002:c0a8:802::1]:80", "[::192.168.8.2]:80", "0.1.2.3:80", "240.0.0.1:80",
		"255.255.255.255:80", "192.0.0.8:80", "198.18.0.1:80", "[fec0::1]:80", "[2001:db8::1]:80", "224.0.0.1:80"} {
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
		{errors.New("something else"), "Couldn't load that address: something else."},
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
		// As a browser reads them: quotes or none, and nothing from a comment or a script.
		`<!-- <meta property="og:image" content="/old.jpg"> --><meta property=og:image content=/new.jpg>`: "https://example.com/new.jpg",
		`<script>let s = '<meta property="og:image" content="/js.jpg">'</script>`:                         "",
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

// TestFeedLinksAsABrowserReadsThem: a feed link counts as a browser reads the page: quotes or none, an entity in its
// title decoded, nothing from a comment, and alternate as a word of rel, not a part of one.
func TestFeedLinksAsABrowserReadsThem(t *testing.T) {
	base, _ := url.Parse("https://example.com/news")
	got := feedLinks([]byte(`<!-- <link rel="alternate" type="application/rss+xml" href="/commented-out"> -->
<link title="News &gt; Notes" rel=alternate type=application/rss+xml href=/feed>
<link rel="not-alternate" type="application/rss+xml" href="/unrelated">`), base)
	want := choice{URL: "https://example.com/feed", Title: "News > Notes"}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("feedLinks = %+v, want only %+v", got, want)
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

// TestOwnAddr: this machine's own addresses are its own, whatever their kind, so publicOnly refuses them, as the
// router's internet address when Courant runs on it; another's isn't.
func TestOwnAddr(t *testing.T) {
	addrs, err := net.InterfaceAddrs()
	if err != nil || len(addrs) == 0 {
		t.Skip("no interfaces to read")
	}
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil && !ownAddr(p.Addr().Unmap()) {
			t.Errorf("%s not taken for this machine's", p.Addr())
		}
	}
	if ownAddr(netip.MustParseAddr("192.0.2.77")) || ownAddr(netip.MustParseAddr("8.8.8.8")) {
		t.Error("another's address taken for this machine's")
	}
}

// TestOwnNetwork: an IPv6 address in the network of one of this machine's own, one of the home network's devices, is
// its own too, as global as the internet's addresses are; an IPv4 address beside a public one of its own isn't (the
// home network's are private, which public refuses), nor one in a network wider than a site's (48 bits).
func TestOwnNetwork(t *testing.T) {
	own := []net.Addr{
		&net.IPNet{IP: net.ParseIP("2001:db8:1:2::5"), Mask: net.CIDRMask(64, 128)},
		&net.IPNet{IP: net.ParseIP("192.0.2.5"), Mask: net.CIDRMask(24, 32)},
		&net.IPNet{IP: net.ParseIP("2001:db9::1"), Mask: net.CIDRMask(32, 128)},
	}
	for addr, want := range map[string]bool{
		"2001:db8:1:2::5": true, "2001:db8:1:2::99": true, "2001:db8:1:3::1": false,
		"192.0.2.5": true, "192.0.2.10": false, "2001:db9:ffff::1": false,
	} {
		if got := ownOf(netip.MustParseAddr(addr), own); got != want {
			t.Errorf("%s: %v, want %v", addr, got, want)
		}
	}
}

// TestFeedRedirectReferer: a feed's redirect doesn't hand on the address before it, which can carry its key.
func TestFeedRedirectReferer(t *testing.T) {
	st := newTestStore(t)
	var referer atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			http.Redirect(rw, r, "/feed", http.StatusFound)
			return
		}
		referer.Store(r.Header.Get("Referer"))
		io.WriteString(rw, `<rss version="2.0"><channel><title>Feed</title></channel></rss>`)
	}))
	defer server.Close()
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext // the test server is on loopback, which publicOnly refuses
	fd, err := st.getFeed(mustFeed(t, st, mustFolder(t, st, "News"), server.URL+"/old?key=secret"))
	if err != nil {
		t.Fatal(err)
	}
	f.check(fd, true)
	if r, ok := referer.Load().(string); !ok || r != "" {
		t.Errorf("the feed after the redirect got Referer %q (asked: %v)", r, ok)
	}
}

// TestPageRedirectReferer: a page Courant reads (Add feed's address, the feed it finds there, an article's page for its
// image) doesn't hand on the address before a redirect, which can carry a feed's key.
func TestPageRedirectReferer(t *testing.T) {
	var referer atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			http.Redirect(rw, r, "/feed", http.StatusFound)
			return
		}
		referer.Store(r.Header.Get("Referer"))
		io.WriteString(rw, `<rss version="2.0"><channel><title>Feed</title></channel></rss>`)
	}))
	defer server.Close()
	f := newFetcher(context.Background(), newTestStore(t))
	f.tr.DialContext = (&net.Dialer{}).DialContext // the test server is on loopback, which publicOnly refuses
	if _, final, _, err := f.page(t.Context(), server.URL+"/old?key=secret", maxBody); err != nil || final.Path != "/feed" {
		t.Fatalf("page: %v, ended at %v", err, final)
	}
	if r, ok := referer.Load().(string); !ok || r != "" {
		t.Errorf("the page after the redirect got Referer %q (asked: %v)", r, ok)
	}
}

// TestNoAnswer: what counts as no answer at all, as while Courant's internet is down, and what is an answer.
func TestNoAnswer(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{&net.DNSError{Err: "server misbehaving", Name: "a.example", IsTemporary: true}, true}, // no resolver upstream
		{&net.DNSError{Err: "i/o timeout", Name: "a.example", IsTimeout: true}, true},
		{&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: network is unreachable")}, true},
		{fmt.Errorf("fetch: %w", context.DeadlineExceeded), true},
		{&net.DNSError{Err: "no such host", Name: "gone.example", IsNotFound: true}, false}, // the name doesn't exist
		{&net.OpError{Op: "dial", Net: "tcp", Err: errLocal}, false},
		{&statusError{http.StatusServiceUnavailable, "503 Service Unavailable"}, false},
		{errors.New("XML syntax error"), false},
	} {
		if got := noAnswer(c.err); got != c.want {
			t.Errorf("noAnswer(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}

// TestOutage: three sites or more without an answer in a row, then a reply from a site, makes those feeds due again,
// as Courant was offline; two sites, or a site that's down between replies, keep their backoff, as does a feed checked
// since. A refused local address neither adds to the run nor ends it; a reply ends it as it comes, also when its check
// fails later (a body cut short) or ends after others.
func TestOutage(t *testing.T) {
	st := newTestStore(t)
	folder := mustFolder(t, st, "News")
	var fds []feed
	for _, host := range []string{"a.example", "b.example", "c.example", "d.example", "e.example"} {
		fd, err := st.getFeed(mustFeed(t, st, folder, "https://"+host+"/feed"))
		if err != nil {
			t.Fatal(err)
		}
		fds = append(fds, fd)
	}
	const later = 9999999999 // the backoff each failure gave
	reset := func() {
		if _, err := st.db.Exec(`UPDATE feeds SET next_check = ?, errors = 1`, later); err != nil {
			t.Fatal(err)
		}
	}
	reset()
	f := newFetcher(context.Background(), st)
	offline := &net.DNSError{Err: "server misbehaving", Name: "x.example", IsTemporary: true}
	silent := func(fd feed) { f.heard(fd, later, false, offline) }
	answer := func(fd feed, err error) { f.replied(fd.ID); f.heard(fd, later, true, err) } // its reply, then its end
	due := func() (ids []int64) {
		for _, fd := range fds {
			if got, err := st.getFeed(fd.ID); err == nil && got.NextCheck == 0 {
				ids = append(ids, fd.ID)
			}
		}
		return ids
	}
	silent(fds[0])
	silent(fds[1])
	answer(fds[4], nil) // a reply after two sites: one down, or two, not an outage
	if ids := due(); len(ids) != 0 {
		t.Fatalf("feeds %v due again after two sites without an answer", ids)
	}

	for _, fd := range fds[:4] {
		silent(fd) // four sites, and one of them twice
	}
	silent(fds[0])
	f.heard(fds[4], later, false, &net.OpError{Op: "dial", Net: "tcp", Err: errLocal}) // no answer from the internet
	if ids := due(); len(ids) != 0 {
		t.Fatalf("feeds %v due again after a refused address", ids)
	}
	answer(fds[4], &statusError{http.StatusNotFound, "404 Not Found"}) // an error is a reply too
	if ids := due(); len(ids) != 4 {
		t.Fatalf("feeds %v due again after the outage, want the 4 that had no answer", ids)
	}
	if got, _ := st.getFeed(fds[4].ID); got.NextCheck == 0 {
		t.Error("the feed that replied is due again too")
	}

	reset()
	for _, fd := range fds[:4] {
		silent(fd)
	}
	if _, err := st.db.Exec(`UPDATE feeds SET next_check = ? WHERE id = ?`, later+60, fds[1].ID); err != nil {
		t.Fatal(err) // checked since, as with a 503 and its Retry-After
	}
	answer(fds[0], context.DeadlineExceeded) // a site that replied, its feed's body cut short
	if ids := due(); len(ids) != 2 || ids[0] != fds[2].ID || ids[1] != fds[3].ID {
		t.Fatalf("feeds %v due again, want only %d and %d: the one that replied and one checked since keep theirs",
			ids, fds[2].ID, fds[3].ID)
	}
	if got, _ := st.getFeed(fds[1].ID); got.NextCheck != later+60 {
		t.Errorf("the feed checked since: next check %d, want its own %d", got.NextCheck, later+60)
	}

	reset()
	f.replied(fds[0].ID) // a long download's reply, before the outage began
	for _, fd := range fds[1:4] {
		silent(fd)
	}
	f.heard(fds[0], later, true, context.DeadlineExceeded) // its check ends only now
	if ids := due(); len(ids) != 0 || len(f.quiet) != 3 {
		t.Fatalf("a reply from before the outage ended it: feeds %v due, %d still noted", ids, len(f.quiet))
	}
	answer(fds[4], nil)
	if ids := due(); len(ids) != 3 {
		t.Fatalf("feeds %v due again once a site replied after the outage, want the 3 that had no answer", ids)
	}

	reset()
	silent(fds[1])
	silent(fds[2])
	f.replied(fds[0].ID) // a slow feed's reply, between two sites and a third
	silent(fds[3])
	answer(fds[4], nil)               // a fast one, its check ending first
	f.heard(fds[0], later, true, nil) // then the slow one's
	if ids := due(); len(ids) != 0 {
		t.Fatalf("feeds %v due again: two sites, a reply, then one, are no three in a row", ids)
	}
}

// TestOutageCheck: a check notes whether the feed's site answered, whatever came of it: a connection refused is no
// answer, a 503 is one, and ends the outage.
func TestOutageCheck(t *testing.T) {
	st := newTestStore(t)
	busy := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Retry-After", "3600")
		rw.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer busy.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close() // its port no longer answers
	folder := mustFolder(t, st, "News")
	quiet := mustFeed(t, st, folder, closed.URL+"/feed")
	answers := mustFeed(t, st, folder, busy.URL+"/feed")
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext // the test servers are on loopback, which publicOnly refuses
	defer f.tr.CloseIdleConnections()
	f.quiet[1001], f.quiet[1002] = quietFeed{"a.example", 1}, quietFeed{"b.example", 1} // two more sites, feeds gone
	fd, _ := st.getFeed(quiet)
	if _, err := f.check(fd, false); err == nil || len(f.quiet) != 3 {
		t.Fatalf("a refused connection: %v, %d quiet, want 3", err, len(f.quiet))
	}
	fd, _ = st.getFeed(answers)
	if _, err := f.check(fd, false); err == nil || len(f.quiet) != 0 {
		t.Fatalf("a 503: %v, %d quiet, want the run ended", err, len(f.quiet))
	}
	if got, _ := st.getFeed(quiet); got.NextCheck != 0 {
		t.Error("the feed without an answer isn't due again")
	}
	if got, _ := st.getFeed(answers); got.NextCheck < time.Now().Add(time.Hour-time.Minute).Unix() {
		t.Errorf("the feed that answered lost its Retry-After: next check %d", got.NextCheck)
	}
}

// TestCheckFailing: Settings' Check failing feeds checks every failing feed at once, and only those, and goes back to
// Settings; the button shows only while feeds fail, on a phone too (not .wide).
func TestCheckFailing(t *testing.T) {
	st := newTestStore(t)
	var working atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/working" {
			working.Add(1)
		}
		io.WriteString(rw, `<rss version="2.0"><channel><title>Feed</title></channel></rss>`)
	}))
	defer server.Close()
	folder := mustFolder(t, st, "News")
	id := mustFeed(t, st, folder, server.URL+"/feed")
	if _, err := st.db.Exec(`UPDATE feeds SET next_check = 9999999999, errors = 3, last_error = 'no answer'`); err != nil {
		t.Fatal(err)
	}
	mustFeed(t, st, folder, server.URL+"/working") // working, and due: the next pass's, not this one's
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext // the test server is on loopback, which publicOnly refuses
	defer f.tr.CloseIdleConnections()
	h := newWeb(st, f, nil).routes()
	get := func() string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings?back=/news", nil))
		return rec.Body.String()
	}
	const button = `<button class="pill">Check failing feeds</button>`
	if page := get(); !strings.Contains(page, `action="/feeds/check-failing"`) || !strings.Contains(page, button) {
		t.Fatal("Settings lacks Check failing feeds while a feed fails")
	}
	// The sidebar's foot has the same check at the end of Settings' row, in the warning color, back to its own page.
	home := func() string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		return rec.Body.String()
	}
	const foot = `<form class="again" method="post" action="/feeds/check-failing"><input type="hidden" name="back" value="/">` +
		`<button class="icon warn spin" title="Check failing feeds" aria-label="Check failing feeds">`
	if !strings.Contains(home(), foot) {
		t.Error("the sidebar's foot lacks Check failing feeds while a feed fails")
	}
	form := strings.NewReader("back=%2Fsettings%3Fback%3D%2Fnews")
	r := httptest.NewRequest(http.MethodPost, "/feeds/check-failing", form)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/settings?back=/news" {
		t.Fatalf("POST: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if fd, err := st.getFeed(id); err != nil || fd.Errors != 0 {
		t.Fatalf("the failing feed after Check failing feeds: %+v, %v", fd, err)
	}
	if n := working.Load(); n != 0 {
		t.Errorf("a working feed checked %d times with the failing ones", n)
	}
	if strings.Contains(get(), `action="/feeds/check-failing"`) {
		t.Error("Settings shows Check failing feeds with none failing")
	}
	if strings.Contains(home(), `class="again"`) {
		t.Error("the sidebar's foot shows Check failing feeds with none failing")
	}
}

// TestCheckFailingShared: presses until Check failing feeds' pass has run share it, while Settings says Checking…; a
// press once it has run starts another.
func TestCheckFailingShared(t *testing.T) {
	st := newTestStore(t)
	mustFeed(t, st, mustFolder(t, st, "News"), "https://a.example/feed")
	if _, err := st.db.Exec(`UPDATE feeds SET next_check = 9999999999, errors = 1`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	f := newFetcher(ctx, st)
	h := newWeb(st, f, nil).routes()
	f.mu.Lock() // a pass running
	run := f.recheckFailing()
	if f.recheckFailing() != run {
		t.Fatal("a second press queued a second pass")
	}
	if ended, _ := run.wait(20 * time.Millisecond); ended || !f.checkingFailing() {
		t.Fatal("the pass ran, or isn't said to wait, while another ran")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings", nil))
	if !strings.Contains(rec.Body.String(), `<button class="pill" disabled>Checking…</button>`) {
		t.Error("Settings doesn't say Checking… while the pass waits")
	}
	cancel() // its pass needn't reach a.example
	f.mu.Unlock()
	if ended, err := run.wait(time.Minute); !ended || err != nil || f.checkingFailing() {
		t.Fatalf("the pass once its turn came: ended %v, %v, still checking %v", ended, err, f.checkingFailing())
	}
	next := f.recheckFailing()
	if next == run {
		t.Error("a press after the pass ran joined it")
	}
	next.wait(time.Minute)
}

// TestPageHead: a page read for its share image is read up to pageHead, not whole, and its image, in its head, is
// found all the same.
func TestPageHead(t *testing.T) {
	st := newTestStore(t)
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		io.WriteString(rw, `<html><head><meta property="og:image" content="/share.jpg"></head><body>`)
		rw.Write(bytes.Repeat([]byte("article "), 2*pageHead/8)) // twice what's read
	}))
	defer server.Close()
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext // the test server is on loopback, which publicOnly refuses
	defer f.tr.CloseIdleConnections()
	body, base, _, err := f.page(t.Context(), server.URL+"/article", pageHead)
	if err != nil || len(body) != pageHead {
		t.Fatalf("read %d bytes, %v; want the first %d", len(body), err, pageHead)
	}
	if img := ogImage(body, base); img != server.URL+"/share.jpg" {
		t.Errorf("share image %q", img)
	}
}

// TestFeedBounds: what a feed sends is kept within bounds: a title cut short, a link or an image's address longer
// than any real one left out, an id past maxGUID stored by its hash, the same at every check.
func TestFeedBounds(t *testing.T) {
	long := strings.Repeat("w", 10000) // no word to break at: cut at the most a title may be
	now := time.Now()
	base, _ := url.Parse("https://example.com/feed")
	items := func() []newItem {
		return convert(&gofeed.Feed{Items: []*gofeed.Item{
			{Title: long, Link: "https://example.com/a", GUID: long, PublishedParsed: &now,
				Description: `<img src="https://example.com/` + long + `.jpg">`},
			{Title: "No link a card can use", PublishedParsed: &now,
				Link: "https://example.com/" + strings.Repeat("x", maxAddr)},
		}}, base, now)
	}
	got := items()
	if len(got) != 1 {
		t.Fatalf("%d items, want the one with a usable link", len(got))
	}
	it := got[0]
	if n := utf8.RuneCountInString(it.Title); n != maxTitle || !strings.HasSuffix(it.Title, "…") {
		t.Errorf("title of %d characters: %.40q…", n, it.Title)
	}
	if it.Image != "" {
		t.Errorf("an image address of %d bytes kept", len(it.Image))
	}
	if !strings.HasPrefix(it.GUID, "sha256:") || len(it.GUID) > maxGUID || it.GUID != items()[0].GUID {
		t.Errorf("id %q", it.GUID)
	}
	for in, want := range map[string]string{
		"  Tech  ": "Tech", strings.Repeat("é", maxName+5): strings.Repeat("é", maxName),
	} {
		if got := short(in, maxName); got != want {
			t.Errorf("short(%.20q…) = %.20q…, %d characters", in, got, utf8.RuneCountInString(got))
		}
	}
}

// TestCheckBounds: a check keeps a failure's reason, a feed's validators and its moved address within bounds too.
func TestCheckBounds(t *testing.T) {
	st := newTestStore(t)
	long := strings.Repeat("x", 4000)
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/moved":
			http.Redirect(rw, r, "/feed?"+long, http.StatusMovedPermanently)
		case "/gone":
			rw.WriteHeader(http.StatusGone)
			return
		}
		rw.Header().Set("ETag", `"`+long+`"`)
		io.WriteString(rw, `<rss version="2.0"><channel><title>Feed</title></channel></rss>`)
	}))
	defer server.Close()
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext // the test server is on loopback, which publicOnly refuses
	defer f.tr.CloseIdleConnections()
	id := mustFeed(t, st, mustFolder(t, st, "News"), server.URL+"/moved")
	if err := f.checkNow(id); err != nil {
		t.Fatal(err)
	}
	if fd, _ := st.getFeed(id); fd.Errors != 0 || fd.URL != server.URL+"/moved" || fd.ETag != "" {
		t.Errorf("after a move to an address too long: errors %d, address of %d bytes, ETag of %d", fd.Errors, len(fd.URL),
			len(fd.ETag))
	}
	if n := utf8.RuneCountInString(clip(strings.Repeat("x", 2*maxError), maxError)); n != maxError {
		t.Errorf("a failure's reason of %d characters", n)
	}
}

// TestUndatedStay checks that an article without a date, dated by the check that found it, stays while its feed
// offers it, also a feed unchanged past keepFor: pruned, it would come back as a new article. Once the feed no longer
// offers it, it goes as any other.
func TestUndatedStay(t *testing.T) {
	st := newTestStore(t)
	var items atomic.Value
	items.Store(`<item><title>A</title><link>/a</link></item>
		<item><title>B</title><link>/b</link></item>`)
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(rw, `<rss version="2.0"><channel><title>F</title>%s</channel></rss>`, items.Load())
	}))
	defer server.Close()
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext // the test server is on loopback, which publicOnly refuses
	defer f.tr.CloseIdleConnections()
	id := mustFeed(t, st, mustFolder(t, st, "News"), server.URL+"/feed")
	check := func() {
		t.Helper()
		if err := f.checkNow(id); err != nil {
			t.Fatal(err)
		}
	}
	later := func() { // keepFor passes, and the hourly prune runs
		t.Helper()
		if _, err := st.db.Exec(`UPDATE items SET published = published - ?`, int64(keepFor/time.Second)+1); err != nil {
			t.Fatal(err)
		}
		if err := st.prune(time.Now().Add(-keepFor).Unix()); err != nil {
			t.Fatal(err)
		}
	}
	stored := func() string { // A to Z, an unread one starred
		var s string
		st.db.QueryRow(`SELECT coalesce(group_concat(t, ' '), '') FROM
			(SELECT title || iif(read, '', '*') AS t FROM items ORDER BY title)`).Scan(&s)
		return s
	}
	check()
	if _, err := st.db.Exec(`UPDATE items SET read = 1`); err != nil {
		t.Fatal(err)
	}
	later()
	check() // the same bytes: not read again
	if got := stored(); got != "A B" {
		t.Errorf("past keepFor, the feed unchanged: %q, want A B, read", got)
	}
	// as an upgrade from 4.5 leaves them: not marked, and the feed read whole once (readUndated)
	if _, err := st.db.Exec(`UPDATE items SET seen = 0; PRAGMA user_version = 2`); err != nil {
		t.Fatal(err)
	}
	if err := readUndated(st.db); err != nil {
		t.Fatal(err)
	}
	check()
	later()
	if got := stored(); got != "A B" {
		t.Errorf("after an upgrade: %q, want A B", got)
	}
	items.Store(`<item><title>B</title><link>/b</link></item>
		<item><title>C</title><link>/c</link></item>`)
	check()
	check() // unchanged since: what it no longer offers stays unmarked
	if err := st.prune(time.Now().Add(-keepFor).Unix()); err != nil {
		t.Fatal(err)
	}
	if got := stored(); got != "B C*" {
		t.Errorf("A no longer offered, C new: %q, want B C*", got)
	}
	items.Store("")
	check()
	later()
	if got := stored(); got != "" {
		t.Errorf("the feed offers nothing: %q, want nothing past keepFor", got)
	}
}

// TestFeedTooBig checks that a feed past maxFeed isn't parsed, which takes many times its size in memory: neither
// at a check nor when it's added.
func TestFeedTooBig(t *testing.T) {
	st := newTestStore(t)
	big := `<rss version="2.0"><channel><title>F</title><!--` + strings.Repeat("x", maxFeed) + `--></channel></rss>`
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page":
			io.WriteString(rw, `<html><head><link rel="alternate" type="application/rss+xml" href="/feed"></head></html>`)
		case "/huge": // past maxBody: a check stops reading at maxFeed
			io.WriteString(rw, big+strings.Repeat(" ", maxBody))
		default:
			io.WriteString(rw, big)
		}
	}))
	defer server.Close()
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext
	defer f.tr.CloseIdleConnections()
	folder := mustFolder(t, st, "News")
	for _, p := range []string{"/feed", "/huge"} {
		id := mustFeed(t, st, folder, server.URL+p)
		if err := f.checkNow(id); err != nil {
			t.Fatal(err)
		}
		if fd, err := st.getFeed(id); err != nil || fd.LastError != errFeedTooBig.Error() {
			t.Errorf("the check of %s: %q, %v; want %q", p, fd.LastError, err, errFeedTooBig)
		}
	}
	for _, p := range []string{"/feed", "/page"} {
		if _, err := f.findFeed(t.Context(), server.URL+p); err == nil || !strings.Contains(err.Error(), "larger than 4 MB") {
			t.Errorf("Add feed of %s: %v", p, err)
		}
	}
}

// TestFeedTooManyItems checks that a feed of empty items by the hundred thousand, which takes hundreds of times its
// bytes in memory to parse, isn't parsed: as RSS, as Atom or as JSON, at a check and when it's added; and that a large
// real feed still is.
func TestFeedTooManyItems(t *testing.T) {
	st := newTestStore(t)
	fill := func(head, each, tail string) string {
		return head + strings.Repeat(each, (maxFeed-len(head)-len(tail))/len(each)) + tail
	}
	var real strings.Builder
	real.WriteString(`<rss version="2.0"><channel><title>F</title>`)
	for i := range 3 * maxItems {
		fmt.Fprintf(&real, `<item><title>T</title><link>https://example.com/%d</link></item>`, i)
	}
	real.WriteString(`</channel></rss>`)
	bodies := map[string]string{
		"/rss":  fill(`<rss version="2.0"><channel><title>F</title>`, `<item/>`, `</channel></rss>`),
		"/atom": fill(`<feed xmlns="http://www.w3.org/2005/Atom"><title>F</title>`, `<entry/>`, `</feed>`),
		"/json": fill(`{"version":"https://jsonfeed.org/version/1.1","title":"F","items":[`, `{},`, `{}]}`),
		"/real": real.String(),
		// One article of code: its braces are text, however many, an escaped quote among them.
		"/code": `{"version":"https://jsonfeed.org/version/1.1","title":"F","items":[{"id":"1","url":"https://example.com/1",` +
			`"content_html":"` + strings.Repeat(`a{b\"{`, tooManyItems) + `"}]}`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		io.WriteString(rw, bodies[r.URL.Path])
	}))
	defer server.Close()
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext
	defer f.tr.CloseIdleConnections()
	folder := mustFolder(t, st, "News")
	for p := range bodies {
		id := mustFeed(t, st, folder, server.URL+p)
		if err := f.checkNow(id); err != nil {
			t.Fatal(err)
		}
		want := errTooManyItems.Error()
		if p == "/real" || p == "/code" {
			want = ""
		} else if _, err := f.findFeed(t.Context(), server.URL+p); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Add feed of %s: %v; want %q", p, err, want)
		}
		if fd, err := st.getFeed(id); err != nil || fd.LastError != want {
			t.Errorf("the check of %s: %q, %v; want %q", p, fd.LastError, err, want)
		}
	}
}

// TestParseOneAtATime checks that a feed is parsed only while no other is: eight checks at once would take eight
// times the memory.
func TestParseOneAtATime(t *testing.T) {
	parsing <- struct{}{}
	done := make(chan struct{})
	go func() {
		parseFeed([]byte(`<rss version="2.0"><channel><title>F</title></channel></rss>`))
		close(done)
	}()
	select {
	case <-done:
		t.Error("a feed was parsed while another was")
	case <-time.After(50 * time.Millisecond):
	}
	<-parsing
	<-done
}

// TestFindFeedRedirect checks that Add feed keeps the address a feed moved to for good (301, 308), and the one it was
// given when a redirect was for now: as a check does, which would otherwise keep a CDN's passing address.
func TestFindFeedRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/now":
			http.Redirect(rw, r, "/cdn/feed.xml?token=abc", http.StatusFound)
		case "/moved":
			http.Redirect(rw, r, "/feed.xml", http.StatusMovedPermanently)
		case "/both":
			http.Redirect(rw, r, "/now", http.StatusPermanentRedirect)
		case "/long": // moved for good to an address longer than maxAddr: the one asked is kept
			http.Redirect(rw, r, "/feed.xml?key="+strings.Repeat("x", maxAddr), http.StatusMovedPermanently)
		case "/page":
			io.WriteString(rw, `<html><head><link rel="alternate" type="application/rss+xml" href="/now"></head></html>`)
		case "/big-page": // larger than a feed may be, and so not one, but it names one
			io.WriteString(rw, `<html><head><link rel="alternate" type="application/rss+xml" href="/feed.xml"></head><body>`+
				strings.Repeat("x", maxFeed)+`</body></html>`)
		default:
			io.WriteString(rw, `<rss version="2.0"><channel><title>F</title></channel></rss>`)
		}
	}))
	defer server.Close()
	f := newFetcher(context.Background(), newTestStore(t))
	f.tr.DialContext = (&net.Dialer{}).DialContext
	defer f.tr.CloseIdleConnections()
	for asked, want := range map[string]string{
		"/now": "/now", "/moved": "/feed.xml", "/both": "/both", "/long": "/long", "/page": "/now", "/big-page": "/feed.xml",
	} {
		if fnd, err := f.findFeed(t.Context(), server.URL+asked); err != nil || fnd.URL != server.URL+want {
			t.Errorf("%s: %q, %v; want %s", asked, fnd.URL, err, want)
		}
	}
}

// TestExplainNoLookup checks that a lookup that failed, as while the internet or the router's DNS is down, isn't
// told as a name that doesn't exist.
func TestExplainNoLookup(t *testing.T) {
	for _, c := range []struct {
		err  *net.DNSError
		want string
	}{
		{&net.DNSError{Err: "no such host", Name: "x.example", IsNotFound: true}, "doesn't exist"},
		{&net.DNSError{Err: "server misbehaving", Name: "x.example", IsTemporary: true}, "lookup x.example: server misbehaving."},
		{&net.DNSError{Err: "i/o timeout", Name: "x.example", IsTimeout: true, IsTemporary: true}, "didn't answer in time"},
	} {
		if got := explain(&net.OpError{Op: "dial", Err: c.err}).Error(); !strings.Contains(got, c.want) {
			t.Errorf("%v: %q, want it to contain %q", c.err, got, c.want)
		}
	}
}

// TestPassUnwritable checks that while nothing can be written, as on a full drive, a pass asks the sites nothing: what
// it found would be lost, and with no next check saved, every feed that's due would be asked again each minute.
func TestPassUnwritable(t *testing.T) {
	st := newTestStore(t)
	var asked atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		io.WriteString(rw, `<rss version="2.0"><channel><title>F</title><item><title>A</title><link>https://example.com/a</link></item></channel></rss>`)
	}))
	defer server.Close()
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext
	mustFeed(t, st, mustFolder(t, st, "News"), server.URL)
	if _, err := st.db.Exec(`PRAGMA query_only = 1`); err != nil {
		t.Fatal(err)
	}
	for range 3 { // three minutes
		f.pass()
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("the feed was asked %d times in three passes, none of its answers kept", n)
	}
	st.db.Exec(`PRAGMA query_only = 0`)
	if f.pass(); asked.Load() != 1 {
		t.Errorf("with room again: asked %d times, want 1", asked.Load())
	}
}

// TestFailingBacksOff checks that each failure in a row doubles a feed's wait, up to maxBackoff.
func TestFailingBacksOff(t *testing.T) {
	st := newTestStore(t)
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext
	id := mustFeed(t, st, sql.NullInt64{}, server.URL)
	for k, want := range []time.Duration{2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 16 * time.Hour, maxBackoff} {
		fd, _ := st.getFeed(id)
		now := time.Now().Unix()
		f.check(fd, false)
		fd, _ = st.getFeed(id)
		if in := time.Duration(fd.NextCheck-now) * time.Second; in < want || in > min(want*11/10+2*time.Second, maxBackoff+2*time.Second) {
			t.Errorf("failure %d: next check in %v, want %v and up to a tenth more", k+1, in, want)
		}
	}
}

// manyNames is a feed whose channel declares n namespaces, which gofeed copies for every tag inside it.
func manyNames(n int, body string) string {
	var b strings.Builder
	b.WriteString(`<rss version="2.0"><channel`)
	for i := range n {
		fmt.Fprintf(&b, ` xmlns:p%d="u"`, i)
	}
	return b.String() + ">" + body + `</channel></rss>`
}

// TestFeedParseMemory checks that no feed within maxFeed takes more than 350 MB to parse, whatever it's made of. The
// first two get past tooManyItems, which counts <item and <entry as written; the last two have few items or none.
func TestFeedParseMemory(t *testing.T) {
	fill := func(head, each, tail string) string {
		return head + strings.Repeat(each, (maxFeed-len(head)-len(tail))/len(each)) + tail
	}
	for _, x := range []struct{ name, body string }{
		{"capital", fill(`<rss version="2.0"><channel>`, `<Item/>`, `</channel></rss>`)},
		{"prefix", fill(`<rss version="2.0" xmlns:r="http://purl.org/rss/1.0/"><channel>`, `<r:item/>`, `</channel></rss>`)},
		{"namespaces", manyNames(2000, strings.Repeat("<b>", 8000)+strings.Repeat("</b>", 8000))},
		{"base", `<rss version="2.0"><channel xml:base="http://e.example/` + strings.Repeat("a", 200000) + `/">` +
			strings.Repeat("<item><link>a</link></item>", 3000) + `</channel></rss>`},
	} {
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		before, peak := ms.HeapAlloc, uint64(0)
		stop, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				case <-time.After(2 * time.Millisecond):
					var ms runtime.MemStats
					runtime.ReadMemStats(&ms)
					peak = max(peak, ms.HeapAlloc)
				}
			}
		}()
		_, err := parseFeed([]byte(x.body))
		close(stop)
		<-done
		if peak > before+350<<20 {
			t.Errorf("%s: %d kB took %d MB to parse (%v)", x.name, len(x.body)>>10, (peak-before)>>20, err)
		}
	}
}

// TestFeedParseTime checks that a feed that is slow to parse doesn't hold up the others for long: feeds are parsed one
// at a time, and nothing ends one that goes on.
func TestFeedParseTime(t *testing.T) {
	st := newTestStore(t)
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			io.WriteString(rw, manyNames(12000, strings.Repeat("<b/>", 48000))) // 400 kB of the 4 MB a feed may be
			return
		}
		io.WriteString(rw, `<rss version="2.0"><channel><title>F</title></channel></rss>`)
	}))
	defer server.Close()
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext
	defer f.tr.CloseIdleConnections()
	folder := mustFolder(t, st, "News")
	slow, good := mustFeed(t, st, folder, server.URL+"/slow"), mustFeed(t, st, folder, server.URL+"/good")
	done := make(chan struct{})
	go func() { f.checkNow(slow); close(done) }()
	for len(parsing) == 0 {
		time.Sleep(time.Millisecond)
	}
	start := time.Now()
	f.checkNow(good)
	if d := time.Since(start); d > 15*time.Second {
		t.Errorf("the other feed's check waited %v", d.Round(time.Second))
	}
	<-done
	fd, _ := st.getFeed(slow)
	t.Logf("the slow feed: %q", fd.LastError)
}

// TestStartWait: Courant waits -delay before the first check only at a boot, or when it can't tell; a restart later
// on, as after an update, checks at once.
func TestStartWait(t *testing.T) {
	up := func(d time.Duration, ok bool) func() (time.Duration, bool) {
		return func() (time.Duration, bool) { return d, ok }
	}
	for _, c := range []struct {
		up   time.Duration
		ok   bool
		want time.Duration
	}{
		{40 * time.Second, true, 30 * time.Second},
		{4 * time.Minute, true, 30 * time.Second},
		{5 * time.Minute, true, 0},
		{3 * time.Hour, true, 0},
		{0, false, 30 * time.Second},
	} {
		if got := startWait(30*time.Second, up(c.up, c.ok)); got != c.want {
			t.Errorf("up %v (%v): waits %v, want %v", c.up, c.ok, got, c.want)
		}
	}
	if d, ok := uptime(); ok && d <= 0 {
		t.Errorf("uptime %v", d)
	}
}
