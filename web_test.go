package main

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{
		"Science & Tech": "science-tech",
		"  News  ":       "news",
		"Café":           "café",
		"!!!":            "folder",
	} {
		if got := slug(in); got != want {
			t.Errorf("slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWithSlugs(t *testing.T) {
	fs := []folder{{Name: "Feeds"}, {Name: "Tech"}, {Name: "tech!"}}
	withSlugs(fs)
	for i, want := range []string{"feeds-2", "tech", "tech-2"} { // reserved, then taken
		if fs[i].Slug != want {
			t.Errorf("folder %q got slug %q, want %q", fs[i].Name, fs[i].Slug, want)
		}
	}
}

func TestNumAndEvery(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567"} {
		if got := num(n); got != want {
			t.Errorf("num(%d) = %q, want %q", n, got, want)
		}
	}
	for sec, want := range map[int64]string{30: "1m", 900: "15m", 3600: "1h", 5400: "1h 30m"} {
		if got := every(sec); got != want {
			t.Errorf("every(%d) = %q, want %q", sec, got, want)
		}
	}
}

func TestBack(t *testing.T) {
	for in, want := range map[string]string{
		"/apple": "/apple", "/": "/", "": "/", "//evil.example": "/", "/\\evil.example": "/",
		"https://evil.example": "/", "/\t/evil.example": "/", "/\n/evil.example": "/", "/\r/evil.example": "/",
	} {
		r := httptest.NewRequest(http.MethodPost, "/refresh", strings.NewReader(url.Values{"back": {in}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if got := back(r); got != want {
			t.Errorf("back(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNote(t *testing.T) {
	for query, want := range map[string]string{
		"msg=imported&n=1":   "Imported 1 new feed.",
		"msg=imported&n=12":  "Imported 12 new feeds.",
		"msg=imported&n=bad": "",
		"msg=added":          "Feed added.",
		"msg=nonsense":       "",
	} {
		if got := note(httptest.NewRequest(http.MethodGet, "/feeds?"+query, nil)); got != want {
			t.Errorf("note(%q) = %q, want %q", query, got, want)
		}
	}
}

// TestMarkAllSetting checks that Mark all read is hidden until a device turns it on in Settings.
func TestMarkAllSetting(t *testing.T) {
	st := newTestStore(t)
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	hasButton := func(cookie string) bool {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if cookie != "" {
			r.Header.Set("Cookie", cookie)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return strings.Contains(rec.Body.String(), `action="/read-all"`)
	}
	if hasButton("") {
		t.Error("Mark all read shows without the setting")
	}
	r := httptest.NewRequest(http.MethodPost, "/settings/markall", strings.NewReader("markall=on"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	cookie := rec.Result().Cookies()
	if len(cookie) != 1 || cookie[0].Value != "on" || !hasButton("markall=on") {
		t.Errorf("turning it on: cookies %v", cookie)
	}
}

func TestGzipped(t *testing.T) {
	page := strings.Repeat("<p>Courant</p>", 200)
	h := gzipped(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page":
			rw.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(rw, page)
		case "/image":
			rw.Header().Set("Content-Type", "image/png")
			rw.Write([]byte("\x89PNG"))
		case "/redirect":
			http.Redirect(rw, r, "/", http.StatusSeeOther)
		}
	}))
	get := func(path, encoding string) *http.Response {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if encoding != "" {
			r.Header.Set("Accept-Encoding", encoding)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Result()
	}

	resp := get("/page", "gzip, br")
	if resp.Header.Get("Content-Encoding") != "gzip" || resp.Header.Get("Vary") != "Accept-Encoding" {
		t.Fatalf("page not compressed: %v", resp.Header)
	}
	zr, err := gzip.NewReader(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if body, _ := io.ReadAll(zr); string(body) != page {
		t.Error("the compressed page doesn't decompress to the original")
	}
	if resp := get("/page", ""); resp.Header.Get("Content-Encoding") != "" {
		t.Error("compressed for a client that doesn't accept gzip")
	}
	if resp := get("/image", "gzip"); resp.Header.Get("Content-Encoding") != "" {
		t.Error("compressed an image")
	}
	if resp := get("/redirect", "gzip"); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Content-Encoding") != "" {
		t.Errorf("redirect changed: %d %v", resp.StatusCode, resp.Header)
	}
}

// TestReadAllInvalidScope checks that a bad or negative number in Mark all read's form is refused, not taken as All.
func TestReadAllInvalidScope(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	if _, err := st.addItems(fid, []newItem{{GUID: "1", Title: "Unread", Published: 1000}}); err != nil {
		t.Fatal(err)
	}
	h := newWeb(st, nil, nil).routes()
	for _, values := range []string{
		"folder=0&feed=bad&max=100", "folder=-1&feed=0&max=100", "folder=0&feed=-1&max=100", "folder=0&feed=0&max=-1",
	} {
		r := httptest.NewRequest(http.MethodPost, "/read-all", strings.NewReader(values))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", values, rec.Code)
		}
	}
	if _, unread, err := st.counts(scope{}); err != nil || unread != 1 {
		t.Fatalf("a bad form changed unread items: %d, %v", unread, err)
	}
}

// TestFeedGroupsOpen checks that the Feeds page opens one folder: the first that fails, or the one ?open= names.
func TestFeedGroupsOpen(t *testing.T) {
	st := newTestStore(t)
	a := mustFeed(t, st, mustFolder(t, st, "A"), "https://example.com/a")
	b := mustFeed(t, st, mustFolder(t, st, "B"), "https://example.com/b")
	if _, err := st.db.Exec(`UPDATE feeds SET errors = 1 WHERE id IN (?, ?)`, a, b); err != nil {
		t.Fatal(err)
	}
	h := newWeb(st, nil, nil).routes()
	for path, want := range map[string]string{"/feeds": `id="folder-1" name="folders" open`,
		"/feeds?open=folder-2": `id="folder-2" name="folders" open`} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		body := rec.Body.String()
		if n := strings.Count(body, `name="folders" open`); n != 1 || !strings.Contains(body, want) {
			t.Errorf("%s: %d folders open, want only %s", path, n, want)
		}
	}
}

// TestSaveFeedDuringCheck saves a new address while a check of the old one is under way: the check must not save
// the old address over it when it ends.
func TestSaveFeedDuringCheck(t *testing.T) {
	st := newTestStore(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			once.Do(func() { close(entered); <-release })
		}
		io.WriteString(rw, `<rss version="2.0"><channel><title>Feed</title></channel></rss>`)
	}))
	defer server.Close()
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext // the test server is on loopback, which publicOnly refuses
	id := mustFeed(t, st, mustFolder(t, st, "News"), server.URL+"/old")
	checked := make(chan error, 1)
	go func() { checked <- f.checkNow(id) }()
	<-entered
	h := newWeb(st, f, &backups{st: st, dir: t.TempDir()}).routes()
	saved := make(chan int, 1)
	go func() {
		values := url.Values{"title": {"New"}, "url": {server.URL + "/new"}, "folder": {"0"}}
		r := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/feeds/%d", id), strings.NewReader(values.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		saved <- rec.Code
	}()
	time.Sleep(100 * time.Millisecond) // the save arrives while the old check is still in flight
	close(release)
	if err := <-checked; err != nil {
		t.Fatal(err)
	}
	if code := <-saved; code != http.StatusSeeOther {
		t.Fatalf("save status %d", code)
	}
	if fd, err := st.getFeed(id); err != nil || fd.URL != server.URL+"/new" {
		t.Errorf("the running check saved the old address over the edit: %s, %v", fd.URL, err)
	}
}
