package main

import (
	"compress/gzip"
	"context"
	"crypto/tls"
	"database/sql"
	"fmt"
	"html"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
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

// TestMarkFolderRead checks Mark read at the foot of a folder on the Feeds page: that folder only, up to the newest
// article the page knew of; and the article pages have no such button any more.
func TestMarkFolderRead(t *testing.T) {
	st := newTestStore(t)
	music, news := mustFolder(t, st, "Music"), mustFolder(t, st, "News")
	m, n := mustFeed(t, st, music, "https://example.com/m"), mustFeed(t, st, news, "https://example.com/n")
	st.addItems(m, []newItem{{GUID: "m", Title: "M", Link: "https://example.com/m1", Published: 1000}})
	st.addItems(n, []newItem{{GUID: "n", Title: "N", Link: "https://example.com/n1", Published: 1000}})
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path string) string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Body.String()
	}
	if strings.Contains(get("/"), `action="/read-all"`) {
		t.Error("the article page still has Mark all read")
	}
	if page := get("/feeds"); strings.Count(page, ">Mark as read<") != 2 {
		t.Fatal("the Feeds page lacks a Mark read for each folder with unread articles")
	}
	maxID, _ := st.maxItemID()
	st.addItems(m, []newItem{{GUID: "later", Title: "L", Link: "https://example.com/m2", Published: 2000}}) // after the page
	form := fmt.Sprintf("folder=%d&max=%d&back=%s", music.Int64, maxID, url.QueryEscape("/feeds?msg=marked&open=folder-1#folder-1"))
	r := httptest.NewRequest(http.MethodPost, "/read-all", strings.NewReader(form))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/feeds?msg=marked&open=folder-1#folder-1" {
		t.Fatalf("marking Music: %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if _, unread := pageCounts(t, st, scope{folder: music.Int64}); unread != 1 {
		t.Errorf("Music has %d unread, want 1: the article that arrived after the page", unread)
	}
	if _, unread := pageCounts(t, st, scope{folder: news.Int64}); unread != 1 {
		t.Error("marking Music read marked News too")
	}
}

// TestMarkFolderReadOlder checks that Mark as read stays while a folder's unread articles are all older than the
// unread window, so no count shows them, and goes once they are read.
func TestMarkFolderReadOlder(t *testing.T) {
	st := newTestStore(t)
	news := mustFolder(t, st, "News")
	st.addItems(mustFeed(t, st, news, "https://example.com/n"),
		[]newItem{{GUID: "n", Title: "N", Link: "https://example.com/n1", Published: 1000}})
	if err := st.moveUnreadWindow(2000); err != nil { // the article is older than the window
		t.Fatal(err)
	}
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path string) string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Body.String()
	}
	if page := get("/feeds"); strings.Contains(page, "1 unread") || !strings.Contains(page, ">Mark as read<") {
		t.Fatal("the Feeds page counts the older article, or has no Mark as read for it")
	}
	maxID, _ := st.maxItemID()
	form := fmt.Sprintf("folder=%d&max=%d", news.Int64, maxID)
	r := httptest.NewRequest(http.MethodPost, "/read-all", strings.NewReader(form))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(httptest.NewRecorder(), r)
	if strings.Contains(get("/feeds"), ">Mark as read<") {
		t.Error("Mark as read stayed once the folder was read")
	}
}

// TestRefreshFolder checks that Refresh makes due only the working feeds of the folder the page is in, and every
// folder's from All; its form names the folder on a folder's page, a feed's and a search in one, and no other; a
// bad folder is refused.
func TestRefreshFolder(t *testing.T) {
	st := newTestStore(t)
	music, news := mustFolder(t, st, "Music"), mustFolder(t, st, "News")
	m := mustFeed(t, st, music, "https://example.com/m")
	failing := mustFeed(t, st, music, "https://example.com/f")
	n := mustFeed(t, st, news, "https://example.com/n")
	if _, err := st.db.Exec(`UPDATE feeds SET next_check = 9999999999, errors = CASE WHEN id = ? THEN 1 ELSE 0 END`, failing); err != nil {
		t.Fatal(err)
	}
	due := func() (ids []int64) {
		rows, err := st.db.Query(`SELECT id FROM feeds WHERE next_check = 0 ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return ids
	}
	if err := st.refreshFolder(music.Int64); err != nil {
		t.Fatal(err)
	}
	if got := due(); !slices.Equal(got, []int64{m}) {
		t.Errorf("refreshing Music made due %v, want only its working feed %d", got, m)
	}
	if err := st.refreshFolder(0); err != nil {
		t.Fatal(err)
	}
	if got := due(); !slices.Equal(got, []int64{m, n}) {
		t.Errorf("refreshing every folder made due %v, want the working feeds %d and %d", got, m, n)
	}

	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path string) string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Body.String()
	}
	field := fmt.Sprintf(`<input type="hidden" name="folder" value="%d"><button class="icon spin" accesskey="r"`,
		music.Int64)
	for path, want := range map[string]bool{"/music": true, fmt.Sprintf("/search?q=x&folder=%d", music.Int64): true,
		"/": false, "/search?q=x": false} {
		if page := get(path); strings.Contains(page, field) != want || !strings.Contains(page, `action="/refresh"`) {
			t.Errorf("%s: Refresh's form names Music: %v, want %v", path, !want, want)
		}
	}
	if strings.Contains(get("/favorites"), `action="/refresh"`) { // what you kept: nothing a check would add to
		t.Error("Favorites has a Refresh")
	}
	src := regexp.MustCompile(`class="src" href="([^"]+)"`)
	st.addItems(m, []newItem{{GUID: "1", Title: "T", Link: "https://example.com/1", Published: 1000}})
	if a := src.FindStringSubmatch(get("/music")); a == nil || !strings.Contains(get(a[1]), field) {
		t.Error("a feed's page doesn't refresh its folder")
	}
	for _, bad := range []string{"folder=x", "folder=-1"} {
		r := httptest.NewRequest(http.MethodPost, "/refresh", strings.NewReader(bad))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", bad, rec.Code)
		}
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
	for _, refused := range []string{"gzip;q=0", "br, gzip;q=0.000", "xgzip", "*;q=1, gzip;q=0"} {
		if resp := get("/page", refused); resp.Header.Get("Content-Encoding") != "" {
			t.Errorf("compressed for Accept-Encoding %q", refused)
		}
	}
	if resp := get("/page", "gzip;q=0.5"); resp.Header.Get("Content-Encoding") != "gzip" {
		t.Error("not compressed for Accept-Encoding gzip;q=0.5")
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
		"max=100", "folder=0&max=100", "folder=-1&max=100", "folder=bad&max=100", "folder=1&max=-1", "folder=1",
	} {
		r := httptest.NewRequest(http.MethodPost, "/read-all", strings.NewReader(values))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", values, rec.Code)
		}
	}
	if _, unread := pageCounts(t, st, scope{}); unread != 1 {
		t.Fatalf("a bad form changed unread items: %d", unread)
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

// TestAccessKeys checks the keyboard on every kind of page: H (home, All) and F (Favorites) first, on links of their
// own, then each key on the link or button already there for it, the sidebar's first and then the header's, both on
// the same addresses (one or the other shows); K and J on the folders
// either side of the current one, All first, Favorites before it, a feed's folder its own, none on a search; N and P
// on the pager.
func TestAccessKeys(t *testing.T) {
	st := newTestStore(t)
	m := mustFeed(t, st, mustFolder(t, st, "Music"), "https://example.com/m")
	n := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/n")
	var items []newItem
	for k := range pageSize + 5 {
		items = append(items, newItem{GUID: fmt.Sprint(k), Title: "T", Link: fmt.Sprint("https://example.com/", k),
			Published: int64(1000 + k)})
	}
	st.addItems(n, items)
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d", path, rec.Code)
		}
		return rec.Body.String()
	}
	tag := regexp.MustCompile(`<(?:a|button)\b[^>]*\baccesskey="([^"]*)"[^>]*>`)
	href := regexp.MustCompile(`\bhref="([^"]*)"`)
	keys := func(page string) string { // key>where, in page order: a link's address without its query, "" for a button
		var out []string
		for _, k := range tag.FindAllStringSubmatch(page, -1) {
			where := ""
			if a := href.FindStringSubmatch(k[0]); a != nil {
				where, _, _ = strings.Cut(html.UnescapeString(a[1]), "?")
			}
			out = append(out, k[1]+">"+where)
		}
		return strings.Join(out, " ")
	}
	at := func(page, pattern string) string { // the first address matching pattern's group, unescaped
		t.Helper()
		a := regexp.MustCompile(pattern).FindStringSubmatch(page)
		if a == nil {
			t.Fatalf("no %s", pattern)
		}
		return html.UnescapeString(a[1])
	}
	news := get("/news")
	older, src := at(news, `href="([^"]+)" accesskey="n"`), at(news, `class="src" href="([^"]+)"`) // a feed's page
	// H and F come first, at the page's top; then the sidebar's Settings, beside its card. Then the header's: Refresh,
	// Search, View, the gear, J and K on links of their own. Neither the app's icon and name nor Favorites' rows have
	// a key of their own, which would show its focus ring.
	side := "h>/ f>/favorites ,>/settings "
	header := func(jk string) string { return "r> s>/search v> ,>/settings " + jk }
	for path, want := range map[string]string{
		"/":                         side + header("k>/music ") + "n>/",
		"/music":                    side + header("j>/ k>/news"),
		"/news":                     side + header("j>/music k>/favorites ") + "n>/news",
		older:                       side + header("j>/music k>/favorites ") + "p>/news#pages",
		src:                         side + header("j>/music k>/favorites ") + "n>" + src,
		"/favorites":                side + strings.Replace(header("j>/news"), "r> ", "", 1), // none there
		"/search?q=t":               side + "r> s>/ v> ,>/settings n>/search",
		"/settings":                 "h>/ f>/favorites ,>/ ,>/", // the sidebar's Settings and a phone's gear close it
		"/feeds":                    side + ",>/settings",       // without the sidebar Settings' key on a link
		fmt.Sprintf("/feeds/%d", m): side + ",>/settings",
	} {
		if got := keys(get(path)); got != want {
			t.Errorf("%s: keys %q, want %q", path, got, want)
		}
	}
}

// TestSidebar checks the sidebar on each kind of page: Favorites, All and the folders with their unread counts, the
// page's own one chosen (a feed's folder too, as part of it), none on a search, and Settings chosen on Settings and
// the feeds pages, with no folder; and the heading's count beside it.
func TestSidebar(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	mustFeed(t, st, mustFolder(t, st, "Music"), "https://example.com/m")
	st.addItems(fid, []newItem{{GUID: "1", Title: "T", Link: "https://example.com/1", Published: 1000}})
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path string) string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Body.String()
	}
	// the sidebar's chosen row: class "on", or "favorites on" for Favorites (a chip's "chip on" isn't one)
	chosen := regexp.MustCompile(`<a class="(?:favorites )?on" aria-current="(page|true)" href="([^"]+)"`)
	on := func(page string) string { // the sidebar's chosen rows, as current>address
		var out []string
		for _, m := range chosen.FindAllStringSubmatch(page, -1) {
			out = append(out, m[1]+">"+m[2])
		}
		return strings.Join(out, " ")
	}
	news := get("/news")
	feed := regexp.MustCompile(`class="src" href="([^"]+)"`).FindStringSubmatch(news)
	if feed == nil {
		t.Fatal("no feed link on /news")
	}
	for path, want := range map[string]string{
		"/": "page>/", "/news": "page>/news", "/favorites": "page>/favorites page>/favorites", // in the menu too
		feed[1]:       "page>" + feed[1],
		"/search?q=t": "", "/settings": "", "/settings?back=%2Fnews": "", // lit there, but closing: not this page
		"/feeds": "true>/settings?back=%2Ffeeds",
	} {
		if got := on(get(path)); got != want {
			t.Errorf("%s: chosen %q, want %q", path, got, want)
		}
	}
	// The heading's count: All's and a folder's feeds, on every screen; a feed's page keeps its own unread count. A
	// folder left out of All doesn't count there.
	for path, want := range map[string]string{
		"/":      `<span class="title">All</span><span class="count">2 feeds</span></h1>`,
		"/news":  `<span class="title">News</span><span class="count">1 feed</span></h1>`,
		"/music": `<span class="title">Music</span><span class="count">1 feed</span></h1>`,
		feed[1]:  `<span class="count">1 unread</span></h1>`,
	} {
		if !strings.Contains(get(path), want) {
			t.Errorf("%s: no %s", path, want)
		}
	}
	music, _ := st.folderID("Music")
	st.setInAll(music.Int64, false)
	if !strings.Contains(get("/"), `<span class="title">All</span><span class="count">1 feed</span>`) {
		t.Error("All counts the feeds of a folder left out of it")
	}
	// On Settings the sidebar's Settings is lit and goes back where Settings was opened from, as its key (⌃⌥,) does,
	// on a hidden link beside it, so the card shows no focus ring; a feed's page links its folder in the heading.
	for back, to := range map[string]string{"?back=%2Fnews": "/news", "": "/"} {
		if !strings.Contains(get("/settings"+back), `<a class="shortcut" href="`+to+`" accesskey="," tabindex="-1">Settings</a><a class="on" href="`+to+`" title=`) {
			t.Error("Settings' own link isn't lit, or doesn't go back where Settings was opened from, or has the key")
		}
	}
	if !strings.Contains(get(feed[1]), `<a class="parent wide" href="/news">News</a>`) {
		t.Error("a feed's heading doesn't link its folder")
	}
	if !strings.Contains(news, `<span class="t">All</span><span class="n">1</span>`) ||
		!strings.Contains(news, `<span class="t">News</span><span class="n">1</span>`) ||
		strings.Contains(news, `<span class="t">Music</span><span class="n">`) {
		t.Error("the sidebar's counts aren't All 1, News 1 and none for Music")
	}
}

// TestSidebarFeeds checks the feeds under their folders in the sidebar: A to Z in any capitals, with their unread
// counts, titles escaped; a folder open on its feeds' pages only; the feed shown the
// chosen row and its folder's plain; none under All, for a feed in no folder or a folder with none.
func TestSidebarFeeds(t *testing.T) {
	st := newTestStore(t)
	news := mustFolder(t, st, "News")
	music := mustFolder(t, st, "Music")
	mustFolder(t, st, "Empty")
	zebra := mustFeed(t, st, news, "https://example.com/z")
	alpha := mustFeed(t, st, news, "https://example.com/a")
	synth := mustFeed(t, st, music, "https://example.com/s")
	loose := mustFeed(t, st, sql.NullInt64{}, "https://example.com/l")
	st.updateFeed(zebra, "Zebra", "https://example.com/z", news)
	st.updateFeed(alpha, `<b>alpha</b> & "q"`, "https://example.com/a", news)
	st.updateFeed(synth, "Synthtopia", "https://example.com/s", music)
	st.updateFeed(loose, "Loose", "https://example.com/l", sql.NullInt64{})
	st.addItems(zebra, []newItem{{GUID: "1", Title: "T", Link: "https://example.com/1", Published: 1000},
		{GUID: "2", Title: "U", Link: "https://example.com/2", Published: 2000}})
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	side := func(path string) string { // the sidebar's folders, as one string
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		page := rec.Body.String()
		from := strings.Index(page, `<nav class="list"`)
		to := strings.Index(page, `</nav>`)
		if from < 0 || to < from {
			t.Fatalf("%s: no sidebar in %d bytes", path, len(page))
		}
		return page[from:to]
	}
	all := side("/")
	if n := strings.Count(all, `<input class="fold" type="checkbox" aria-label=`); n != 2 { // News and Music; Empty has none
		t.Errorf("All: %d chevrons, want 2 (News, Music; not Empty)", n)
	}
	for _, want := range []string{
		fmt.Sprintf(`<input class="fold" type="checkbox" aria-label="News: its feeds" aria-controls="side-feeds-%[1]d">
<div class="sub" id="side-feeds-%[1]d"><a href="/news/b-alpha-b-q"><span class="t">&lt;b&gt;alpha&lt;/b&gt; &amp; &#34;q&#34;</span></a>
<a href="/news/zebra"><span class="t">Zebra</span><span class="n">2</span></a>
</div></div>`, news.Int64),
		fmt.Sprintf(`<input class="fold" type="checkbox" aria-label="Music: its feeds" aria-controls="side-feeds-%[1]d">
<div class="sub" id="side-feeds-%[1]d"><a href="/music/synthtopia"><span class="t">Synthtopia</span></a>
</div></div>`, music.Int64),
	} {
		if !strings.Contains(all, want) {
			t.Errorf("All: the sidebar lacks\n%s\nin\n%s", want, all)
		}
	}
	if strings.Contains(all, "Loose") || strings.Contains(all, "/all/") {
		t.Error("a feed in no folder has a row in the sidebar")
	}
	if !strings.Contains(all, `<a href="/empty"`) || strings.Contains(all, `<div class="node"><a href="/empty"`) {
		t.Error("a folder with no feeds isn't a plain row")
	}
	// No page checks a folder but a feed's own page; the folder's name remains a link.
	checkedOn := regexp.MustCompile(`<input class="fold" type="checkbox" checked aria-label="([^"]+): its feeds"`)
	for path, want := range map[string]string{"/": "", "/news": "", "/news/zebra": "News", "/music": "", "/music/synthtopia": "Music",
		"/empty": "", "/all/loose": "", "/favorites": "", "/settings": "", "/search?q=t&folder=1": ""} {
		sb := side(path)
		got := ""
		if m := checkedOn.FindStringSubmatch(sb); m != nil {
			got = m[1]
		}
		if got != want || strings.Count(sb, "checked") > 1 || strings.Contains(sb, "<details") || strings.Contains(sb, "<summary") ||
			strings.Count(sb, `type="checkbox"`) != 2 {
			t.Errorf("%s: folder checked %q, want %q, or the wrong chevrons\n%s", path, got, want, sb)
		}
	}
	// The feed shown is the chosen row, and its folder's row plain; on the folder's own page, the folder's.
	zebraOn := `<a class="on" aria-current="page" href="/news/zebra">`
	if sb := side("/news/zebra"); !strings.Contains(sb, zebraOn) || strings.Contains(sb, `<a class="on" aria-current="page" href="/news">`) ||
		strings.Count(sb, `class="on"`) != 1 {
		t.Errorf("a feed's page: its row isn't the one chosen\n%s", sb)
	}
	if sb := side("/news"); strings.Contains(sb, zebraOn) || !strings.Contains(sb, `<a class="on" aria-current="page" href="/news"`) {
		t.Errorf("a folder's page: the folder's row isn't the one chosen\n%s", sb)
	}
	// A feed in no folder keeps All lit, as before.
	if sb := side("/all/loose"); !strings.Contains(sb, `<a class="on" aria-current="true" href="/"`) {
		t.Errorf("a loose feed's page: All isn't lit\n%s", sb)
	}
	// The chosen feed and the one under the pointer are green, 4px tight; the folders keep the accent.
	css, err := webFS.ReadFile("web/static/style.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"padding: 4.5px 16px 4.5px 48px;",
		"  z-index: 1;\n  top: 0;",
		`.pane .note:not(.section > .note), .section > .err[role="alert"] {`,
		".sub .on .t { color: var(--green); }",
		".sub a:hover .t {",
		".node > a { padding-right:",
		".fold:checked ~ .sub { display: block; position: relative; margin-top: -7px; padding-bottom: 8px; }",
	} {
		if !strings.Contains(string(css), want) {
			t.Errorf("the style sheet lacks %q", want)
		}
	}
}

// TestView checks View, per device: List from the header's toggle comes back to its page as rows, with the toggle
// offering Cards; Settings shows the choice and Cards forgets it; anything else is refused.
func TestView(t *testing.T) {
	st := newTestStore(t)
	mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	do := func(method, path, form, cookie string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(form))
		if form != "" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if cookie != "" {
			r.Header.Set("Cookie", cookie)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	rec := do(http.MethodPost, "/settings/view", "view=list&back=%2Fnews", "")
	c := rec.Result().Cookies()
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/news" || len(c) != 1 ||
		c[0].Name != "view" || c[0].Value != "list" {
		t.Fatalf("List: %d to %q, cookies %v", rec.Code, rec.Header().Get("Location"), c)
	}
	page := do(http.MethodGet, "/news", "", "view=list").Body.String()
	if !strings.Contains(page, `<main class="grid rows" id="main" tabindex="-1">`) ||
		!strings.Contains(page, `name="view" value="cards" accesskey="v" title="Cards · ⌃⌥V"`) {
		t.Error("with List, /news isn't rows, or its toggle doesn't offer Cards")
	}
	if page := do(http.MethodGet, "/news", "", "").Body.String(); !strings.Contains(page, `<main class="grid" id="main" tabindex="-1">`) ||
		!strings.Contains(page, `name="view" value="list" accesskey="v" title="List · ⌃⌥V"`) {
		t.Error("by default, /news isn't cards, or its toggle doesn't offer List")
	}
	if page := do(http.MethodGet, "/settings", "", "view=list").Body.String(); !strings.Contains(page,
		`<button class="seg on" name="view" value="list" aria-pressed="true">List</button>`) {
		t.Error("Settings doesn't show List chosen")
	}
	rec = do(http.MethodPost, "/settings/view", "view=cards", "view=list")
	if c := rec.Result().Cookies(); rec.Header().Get("Location") != "/settings" || len(c) != 1 || c[0].MaxAge >= 0 {
		t.Errorf("Cards from Settings: to %q, cookies %v; want back to Settings, the cookie gone",
			rec.Header().Get("Location"), c)
	}
	if rec := do(http.MethodPost, "/settings/view", "view=tiles", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("view=tiles: %d, want 400", rec.Code)
	}
}

// TestFailingGear checks the way to Settings on every page: the gear (a phone's) and the sidebar's Settings in the
// warning color, naming the failing feeds, while a feed is failing; plain, the sidebar's with the version, while none
// is.
func TestFailingGear(t *testing.T) {
	st := newTestStore(t)
	news := mustFolder(t, st, "News")
	fid := mustFeed(t, st, news, "https://example.com/feed")
	other := mustFeed(t, st, news, "https://example.com/other")
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path string) string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Body.String()
	}
	gear := `<a class="icon phone" href="/settings?back=%2F" accesskey="," title="Settings · ⌃⌥," ` +
		`aria-label="Settings">`
	if page := get("/"); !strings.Contains(page, gear) || !strings.Contains(page, `<span class="art"><svg`) ||
		!strings.Contains(page, `<span class="meta">Courant `+version+`</span>`) {
		t.Error("the gear or the sidebar's Settings isn't plain while no feed fails")
	}
	for n, ids := range map[string][]int64{"1 feed": {fid}, "2 feeds": {fid, other}} {
		if _, err := st.db.Exec(`UPDATE feeds SET errors = 0`); err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			if _, err := st.db.Exec(`UPDATE feeds SET errors = 1 WHERE id = ?`, id); err != nil {
				t.Fatal(err)
			}
		}
		want := `" accesskey="," title="Settings · ` + n + ` failing · ⌃⌥," aria-label="Settings, ` + n + ` failing">`
		side := ` · ` + n + ` failing · ⌃⌥,"><span class="art">` // the red line under it is the sign
		for _, path := range []string{"/", "/news", "/favorites", "/search?q=x"} {
			if page := get(path); !strings.Contains(page, `<a class="icon phone warn" href="/settings?back=`) ||
				!strings.Contains(page, want) || !strings.Contains(page, side) ||
				!strings.Contains(page, `<span class="meta err">`+n+` failing</span>`) {
				t.Errorf("%s: the gear or the sidebar's Settings doesn't show %s failing", path, n)
			}
		}
		for _, path := range []string{"/settings", "/feeds"} { // no gear there, but the sidebar's Settings says it too
			if !strings.Contains(get(path), side) {
				t.Errorf("%s: the sidebar's Settings doesn't show %s failing", path, n)
			}
		}
	}
}

// TestSettingsFeedsCard checks the way to Feeds: not in the article header any more, but on Settings' Feeds card,
// whose button phones don't get, with the totals and the failing feeds counted only when there are any.
func TestSettingsFeedsCard(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path string) string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Body.String()
	}
	if strings.Contains(get("/"), `href="/feeds"`) {
		t.Error("the article header still links to Feeds")
	}
	page := get("/settings")
	if !strings.Contains(page, `<a class="pill primary wide" href="/feeds">`) || // blue, as Add on Feeds
		!strings.Contains(page, "1 feed · 0 unread · 0 read</span></div>") || strings.Contains(page, "failing") {
		t.Error("Settings lacks the Feeds card or its totals, or counts failing feeds when none fail")
	}
	// The unread total also counts a folder left out of All.
	st.addItems(fid, []newItem{{GUID: "1", Title: "T", Link: "https://example.com/1", Published: 1000}})
	news, _ := st.folderID("News")
	st.setInAll(news.Int64, false)
	if !strings.Contains(get("/settings"), "1 feed · 1 unread · 0 read</span></div>") {
		t.Error("the unread total leaves out a folder that's left out of All")
	}
	if _, err := st.db.Exec(`UPDATE feeds SET errors = 1 WHERE id = ?`, fid); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(get("/settings"), `<span class="err">1 failing</span>`) {
		t.Error("Settings doesn't count the failing feed")
	}
	if feeds := get("/feeds"); !strings.Contains(feeds, `<a class="icon desk" href="/settings" title="Back to Settings"`) {
		t.Error("the Feeds page's back arrow doesn't lead to Settings")
	}
}

// TestStaticAddresses checks that the stylesheet and the icons carry the static files' hash in their addresses, so a
// browser keeps them for good and fetches them again after a build that changes any of them; other addresses a day.
func TestStaticAddresses(t *testing.T) {
	st := newTestStore(t)
	wb := newWeb(st, nil, &backups{st: st, dir: t.TempDir()})
	h := wb.routes()
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	page := get("/settings").Body.String()
	for _, file := range []string{"style.css", "favicon.png", "apple-touch-icon.png"} {
		addr := "/static/" + file + "?v=" + wb.assetHash
		if !strings.Contains(page, addr) {
			t.Errorf("the page doesn't link %s", addr)
		}
		if cc := get(addr).Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
			t.Errorf("%s: Cache-Control %q, want immutable", addr, cc)
		}
	}
	if cc := get("/static/icon-192.png").Header().Get("Cache-Control"); cc != "public, max-age=86400" {
		t.Errorf("an icon without the hash: Cache-Control %q, want a day", cc)
	}
}

// TestStaticNotModified checks that a static file asked for again with its own ETag gets a 304 with no body, gzipped
// or not; that each file has its own, so a build that changes one file leaves the others a 304; that text is gzipped
// on the way and a picture isn't; that another ETag gets the whole file; and that a missing file is a plain 404.
func TestStaticNotModified(t *testing.T) {
	st := newTestStore(t)
	wb := newWeb(st, nil, &backups{st: st, dir: t.TempDir()})
	h := wb.routes()
	get := func(path, etag string, gz bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		if gz {
			r.Header.Set("Accept-Encoding", "gzip")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	seen := map[string]string{}
	for _, c := range []struct {
		path, file string
		text       bool
	}{{"/static/manifest.json", "manifest.json", true}, {"/static/icon-192.png", "icon-192.png", false},
		{"/static/style.css?v=" + wb.assetHash, "style.css", true}} {
		for _, gz := range []bool{false, true} {
			first := get(c.path, "", gz)
			etag := first.Header().Get("ETag")
			if first.Code != http.StatusOK || wb.etags[c.file] == "" || etag != `W/"`+wb.etags[c.file]+`"` {
				t.Fatalf("%s (gzip %v): %d, ETag %q", c.path, gz, first.Code, etag)
			}
			if enc, want := first.Header().Get("Content-Encoding"), map[bool]string{true: "gzip"}[gz && c.text]; enc != want {
				t.Errorf("%s (gzip %v): Content-Encoding %q, want %q", c.path, gz, enc, want)
			}
			if rec := get(c.path, etag, gz); rec.Code != http.StatusNotModified || rec.Body.Len() != 0 ||
				rec.Header().Get("Content-Encoding") != "" {
				t.Errorf("%s (gzip %v) asked again: %d, %d bytes, %q", c.path, gz, rec.Code, rec.Body.Len(), rec.Header().Get("Content-Encoding"))
			}
			if rec := get(c.path, `W/"`+wb.assetHash+`"`, gz); rec.Code != http.StatusOK || rec.Body.Len() == 0 {
				t.Errorf("%s (gzip %v) with another ETag: %d, %d bytes", c.path, gz, rec.Code, rec.Body.Len())
			}
		}
		if other, ok := seen[wb.etags[c.file]]; ok {
			t.Errorf("%s has the ETag of %s", c.file, other)
		}
		seen[wb.etags[c.file]] = c.file
	}
	if rec := get("/favicon.ico", "", false); rec.Header().Get("ETag") != `"`+wb.etags["favicon.png"]+`"` {
		t.Errorf("/favicon.ico: ETag %q, want favicon.png's", rec.Header().Get("ETag"))
	}
	if rec := get("/static/nothing.css", `W/"`+wb.assetHash+`"`, false); rec.Code != http.StatusNotFound || rec.Header().Get("ETag") != "" {
		t.Errorf("a missing file: %d, ETag %q", rec.Code, rec.Header().Get("ETag"))
	}
}

// TestNoFeedsYet checks the empty list of a new install: with not one feed it says where to add the first, on All and
// on Favorites it only says there are no articles; with a feed and no article it is the plain empty list again.
func TestNoFeedsYet(t *testing.T) {
	st := newTestStore(t)
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path string) string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Body.String()
	}
	hint := `<p class="empty">No feeds yet. Add one on the <a class="link" href="/feeds">Feeds page</a>, or import an OPML file there.</p>`
	if page := get("/"); !strings.Contains(page, hint) || strings.Contains(page, "No unread articles.") {
		t.Error("all, without a feed: no hint, or the plain empty list too")
	}
	if page := get("/favorites"); strings.Contains(page, "No feeds yet.") || !strings.Contains(page, `<p class="empty">No articles.</p>`) {
		t.Error("Favorites, without a feed: not the plain empty list")
	}
	if page := get("/search?q=zzz"); strings.Contains(page, "No feeds yet.") {
		t.Error("a search, without a feed: it shows the hint")
	}
	mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	if page := get("/"); strings.Contains(page, "No feeds yet.") || !strings.Contains(page, `<p class="empty">No unread articles.</p>`) {
		t.Error("all, with a feed and no article: the hint stays, or not the plain empty list")
	}
}

// TestHideRead checks Settings › Read articles: Hide, the default and the left one, leaves the read ones out of All,
// a folder and a feed, and out of the counts the pager shows, but not out of Favorites; Show is the one choice kept
// in a cookie; a cookie from before, "hide", still hides; an unknown value is refused.
func TestHideRead(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	st.addItems(fid, []newItem{{GUID: "r", Title: "Read one", Link: "https://example.com/r", Published: 1000, Read: true},
		{GUID: "u", Title: "Unread one", Link: "https://example.com/u", Published: 2000}})
	if _, err := st.db.Exec(`UPDATE items SET favorite_at = 1 WHERE guid = 'r'`); err != nil {
		t.Fatal(err)
	}
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path, read string) string {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if read != "" {
			r.AddCookie(&http.Cookie{Name: "read", Value: read})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Body.String()
	}
	feedPage := "/news/" + slug("Feed https://example.com/feed") // as mustFeed names it
	for _, path := range []string{"/", "/news", feedPage} {
		for _, read := range []string{"", "hide"} {
			if page := get(path, read); strings.Contains(page, ">Read one<") || !strings.Contains(page, ">Unread one<") {
				t.Errorf("%s, read=%q: the read one shows, or the unread one doesn't", path, read)
			}
		}
		if page := get(path, "show"); !strings.Contains(page, ">Read one<") || !strings.Contains(page, ">Unread one<") {
			t.Errorf("%s, showing read articles: not both", path)
		}
	}
	if page := get("/favorites", ""); !strings.Contains(page, ">Read one<") {
		t.Error("Favorites left out a read favorite")
	}
	if _, err := st.markRead(2); err != nil {
		t.Fatal(err)
	}
	if page := get("/", ""); !strings.Contains(page, `<p class="empty">No unread articles.</p>`) {
		t.Error("all read and hidden: not \"No unread articles.\"")
	}
	hide := `<button class="seg on" name="read" value="hide" aria-pressed="true">Hide</button>`
	if page := get("/settings", ""); !strings.Contains(page, hide+"\n"+`<button class="seg" name="read" value="show"`) {
		t.Error("Settings doesn't show Hide first and chosen by default")
	}
	if page := get("/settings", "show"); !strings.Contains(page, `class="seg on" name="read" value="show"`) {
		t.Error("Settings doesn't show Show as chosen")
	}
	post := func(value string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/settings/read", strings.NewReader("read="+value))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	if c := post("show").Result().Cookies(); len(c) != 1 || c[0].Name != "read" || c[0].Value != "show" || c[0].MaxAge <= 0 {
		t.Errorf("Show set %+v", c)
	}
	if c := post("hide").Result().Cookies(); len(c) != 1 || c[0].Name != "read" || c[0].MaxAge >= 0 {
		t.Errorf("Hide set %+v; want the cookie forgotten", c)
	}
	if rec := post("maybe"); rec.Code != http.StatusBadRequest {
		t.Errorf("read=maybe: %d, want 400", rec.Code)
	}
}

// TestUnreadFor checks Settings › Unread for: a day, the default and the left one, a week or a month, each kept in
// a cookie, decide which unread articles a page that hides read ones lists, and every count: a feed's heading, the
// chips, the Feeds page, a feed's own page and Settings' totals. An unknown value, in the form or the cookie, is
// refused or taken as a day.
func TestUnreadFor(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	now := time.Now().Unix()
	const day = 24 * 60 * 60
	st.addItems(fid, []newItem{{GUID: "h", Title: "An hour old", Link: "https://example.com/h", Published: now - 3600},
		{GUID: "d", Title: "Three days old", Link: "https://example.com/d", Published: now - 3*day},
		{GUID: "w", Title: "Three weeks old", Link: "https://example.com/w", Published: now - 21*day},
		{GUID: "r", Title: "Read", Link: "https://example.com/r", Published: now - 2*day, Read: true}})
	if err := st.moveUnreadWindow(now - day); err != nil { // as a pass sets it
		t.Fatal(err)
	}
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path, unread string) string {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if unread != "" {
			r.AddCookie(&http.Cookie{Name: "unread", Value: unread})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Body.String()
	}
	feedPage := "/news/" + slug("Feed https://example.com/feed") // as mustFeed names it
	for _, x := range []struct {
		cookie string
		n      int
		listed []string
	}{
		{"", 1, []string{"An hour old"}},
		{"day", 1, []string{"An hour old"}},
		{"year", 1, []string{"An hour old"}},
		{"week", 2, []string{"An hour old", "Three days old"}},
		{"month", 3, []string{"An hour old", "Three days old", "Three weeks old"}},
	} {
		all := get("/", x.cookie)
		for _, title := range []string{"An hour old", "Three days old", "Three weeks old", "Read"} {
			if want := slices.Contains(x.listed, title); want != strings.Contains(all, ">"+title+"<") {
				t.Errorf("unread=%q: All lists %q: %v, want %v", x.cookie, title, !want, want)
			}
		}
		if !strings.Contains(all, fmt.Sprintf(`>News<span>%d</span></a>`, x.n)) {
			t.Errorf("unread=%q: the News chip doesn't count %d", x.cookie, x.n)
		}
		if page := get(feedPage, x.cookie); !strings.Contains(page, fmt.Sprintf(`<span class="count">%d unread</span>`, x.n)) {
			t.Errorf("unread=%q: the feed's heading doesn't count %d", x.cookie, x.n)
		}
		if page := get("/feeds", x.cookie); !strings.Contains(page, fmt.Sprintf(`<span class="meta">%d unread</span>`, x.n)) {
			t.Errorf("unread=%q: the Feeds page doesn't count %d", x.cookie, x.n)
		}
		if page := get("/feeds/1", x.cookie); !strings.Contains(page, fmt.Sprintf(`<p class="meta">%d unread`, x.n)) {
			t.Errorf("unread=%q: the feed's own page doesn't count %d", x.cookie, x.n)
		}
		read := 0 // the read one is two days old: in a week and a month
		if x.n > 1 {
			read = 1
		}
		settings := get("/settings", x.cookie)
		if want := fmt.Sprintf("1 feed · %d unread · %d read</span>", x.n, read); !strings.Contains(settings, want) {
			t.Errorf("unread=%q: Settings' totals %q, want %q", x.cookie, regexp.MustCompile(`\d+ feeds? · [^<]*`).
				FindString(settings), want)
		}
		chosen := map[int]string{1: "day", 2: "week", 3: "month"}[x.n]
		if !strings.Contains(settings, `class="seg on" name="unread" value="`+chosen+`" aria-pressed="true"`) ||
			strings.Count(settings, `class="seg on" name="unread"`) != 1 {
			t.Errorf("unread=%q: Settings doesn't show %s alone as chosen", x.cookie, chosen)
		}
	}
	post := func(value string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/settings/unread", strings.NewReader("unread="+value))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	for _, v := range []string{"week", "month"} {
		if c := post(v).Result().Cookies(); len(c) != 1 || c[0].Name != "unread" || c[0].Value != v || c[0].MaxAge <= 0 {
			t.Errorf("%s set %+v", v, c)
		}
	}
	if c := post("day").Result().Cookies(); len(c) != 1 || c[0].Name != "unread" || c[0].MaxAge >= 0 {
		t.Errorf("day set %+v; want the cookie forgotten", c)
	}
	if rec := post("year"); rec.Code != http.StatusBadRequest {
		t.Errorf("unread=year: %d, want 400", rec.Code)
	}
}

// TestMailLink checks each card's envelope, beside its heart and in its swipe: a mailto: address the mail app reads
// back as the article's title and link, whatever their signs (a + stays a plus, a space is %20), in cards and list.
func TestMailLink(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	title, link := `Tom & Jerry: "50% off" + more`, "https://example.com/a?b=1&c=two words"
	st.addItems(fid, []newItem{{GUID: "a", Title: title, Link: link, Published: time.Now().Unix()}})
	h := newWeb(st, nil, nil).routes()
	for _, view := range []string{"cards", "list"} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(&http.Cookie{Name: "view", Value: view})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		hrefs := regexp.MustCompile(`<a (?:class="mail" )?href="(mailto:[^"]*)" aria-label="Email ([^"]*)" title="Email">`).
			FindAllStringSubmatch(rec.Body.String(), -1)
		if len(hrefs) != 2 {
			t.Fatalf("%s: %d envelopes, want 2 (the card's and its swipe's)", view, len(hrefs))
		}
		for _, m := range hrefs {
			addr := html.UnescapeString(m[1])
			if strings.Contains(addr, "+") || strings.Contains(addr, " ") {
				t.Errorf("%s: %q has a + or a space", view, addr)
			}
			q, err := url.ParseQuery(strings.TrimPrefix(addr, "mailto:?"))
			if err != nil || q.Get("subject") != title || q.Get("body") != link || html.UnescapeString(m[2]) != title {
				t.Errorf("%s: %q reads back as %q, %q, %v", view, addr, q.Get("subject"), q.Get("body"), err)
			}
		}
	}
}

// TestMailEscaping checks a card's mail address against RFC 6068: what it and the page's own escaping allow as is
// stays (a link's colon, a title's comma), the rest is escaped, a space as %20 and a + as %2B, never as a + for a
// space.
func TestMailEscaping(t *testing.T) {
	c := card{Title: `Ça (va), "50%" & + ok? #1`, Link: "https://example.com/a?b=1&c=d;e#f"}
	want := "mailto:?subject=%C3%87a%20%28va%29,%20%2250%25%22%20%26%20%2B%20ok%3F%20%231" +
		"&body=https:%2F%2Fexample.com%2Fa%3Fb%3D1%26c%3Dd%3Be%23f"
	if got := c.Mail(); got != want {
		t.Errorf("Mail() =\n%s\nwant\n%s", got, want)
	}
}

// TestKeptForHearts checks that with read articles hidden, an article opened from a list stays on that list, read, so
// Back finds it there for its heart, also after the heart, on a later page of the list, and after a visit to Settings
// or Feeds; but showing another list (All, another folder, Favorites, the search bar, a search) or Refresh lets go of
// them. The cookie has no expiry, keeps keptMax at most, and an article opened from another list starts anew. Without
// Hide, or without the list it came from, nothing is kept.
func TestKeptForHearts(t *testing.T) {
	st := newTestStore(t)
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		io.WriteString(rw, `<rss version="2.0"><channel><title>Feed</title></channel></rss>`)
	}))
	defer server.Close()
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext // the test server is on loopback, which publicOnly refuses
	defer f.tr.CloseIdleConnections()
	news, music := mustFolder(t, st, "News"), mustFolder(t, st, "Music")
	n, m := mustFeed(t, st, news, server.URL+"/n"), mustFeed(t, st, music, server.URL+"/m")
	now := time.Now().Unix() // in the last 24 hours, as Refresh's pass moves the unread window to there
	var items []newItem
	for k := range 12 {
		link := fmt.Sprintf("https://example.com/%d", k)
		items = append(items, newItem{GUID: link, Title: fmt.Sprintf("News %d", k), Link: link, Published: now - int64(k)*60})
	}
	if _, err := st.addItems(n, items); err != nil {
		t.Fatal(err)
	}
	if _, err := st.addItems(m, []newItem{{GUID: "m", Title: "Music 0", Link: "https://example.com/m", Published: now}}); err != nil {
		t.Fatal(err)
	}
	id := func(title string) (id int64) {
		if err := st.db.QueryRow(`SELECT id FROM items WHERE title = ?`, title).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	h := newWeb(st, f, &backups{st: st, dir: t.TempDir()}).routes()
	jar := map[string]string{} // no read cookie: Hide, the default
	do := func(method, target string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		r := httptest.NewRequest(method, target, body)
		if form != nil {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		for name, value := range jar {
			r.AddCookie(&http.Cookie{Name: name, Value: value})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		for _, c := range rec.Result().Cookies() {
			if c.MaxAge < 0 {
				delete(jar, c.Name)
			} else {
				jar[c.Name] = c.Value
			}
		}
		return rec
	}
	open := func(title, from string) *httptest.ResponseRecorder {
		t.Helper()
		target := fmt.Sprintf("/read/%d", id(title))
		if from != "" {
			target += "?back=" + url.QueryEscape(from)
		}
		rec := do(http.MethodGet, target, nil)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("opening %s: %d", title, rec.Code)
		}
		return rec
	}
	shows := func(path string, titles ...string) {
		t.Helper()
		page := do(http.MethodGet, path, nil).Body.String()
		for _, title := range titles {
			if !strings.Contains(page, ">"+title+"<") {
				t.Errorf("%s doesn't show %s", path, title)
			}
		}
	}
	hides := func(path string, titles ...string) {
		t.Helper()
		page := do(http.MethodGet, path, nil).Body.String()
		for _, title := range titles {
			if strings.Contains(page, ">"+title+"<") {
				t.Errorf("%s shows %s", path, title)
			}
		}
	}

	n0 := id("News 0")
	if page := do(http.MethodGet, "/news", nil).Body.String(); !strings.Contains(page, fmt.Sprintf(`href="/read/%d?back=%%2fnews"`, n0)) {
		t.Fatal("hiding read articles, a card's link doesn't name its page")
	}
	if c := open("News 0", "/news").Result().Cookies(); len(c) != 1 || c[0].MaxAge != 0 || !c[0].Expires.IsZero() {
		t.Errorf("opened from /news: %+v; want a cookie without expiry", c)
	}
	if c := jar["kept"]; c != fmt.Sprintf("%s|%d", keptKey("/news"), n0) || len(keptKey("/news")) != 32 {
		t.Fatalf("opened from /news: kept=%q", c)
	}
	// The acceptance test: Back to the page, the article is there, read, and its heart works and keeps it there.
	page := do(http.MethodGet, "/news", nil).Body.String()
	if !strings.Contains(page, fmt.Sprintf(`id="c%d" class="card read"`, n0)) ||
		!strings.Contains(page, `<span class="t">News</span><span class="n">11</span>`) {
		t.Error("back on /news: the opened article isn't there as read, or it counts as unread")
	}
	if rec := do(http.MethodPost, fmt.Sprintf("/favorites/%d", n0), url.Values{"on": {"1"}, "back": {"/news"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("its heart: %d", rec.Code)
	}
	if page := do(http.MethodGet, "/news", nil).Body.String(); !strings.Contains(page, fmt.Sprintf(`formaction="/favorites/%d" name="on" value="0"`, n0)) {
		t.Error("after its heart: not there as a favorite")
	}
	if rec := do(http.MethodPost, fmt.Sprintf("/favorites/%d", n0), url.Values{"on": {"0"}, "back": {"/news"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("its heart off again: %d", rec.Code) // so Favorites, below, doesn't show it as one
	}
	for _, path := range []string{"/settings", "/feeds", fmt.Sprintf("/news?before=%d-%d", now+60, id("News 11")+1)} {
		do(http.MethodGet, path, nil) // not another list: Settings, Feeds, a page of this one
		shows("/news", "News 0")
	}
	q := url.Values{"q": {"nomatch"}}.Encode() // a search shows read ones too, so one that finds nothing
	for _, other := range []string{"/", "/music", "/favorites", "/search", "/search?" + q} {
		open("News 0", "/news")
		hides(other, "News 0") // another list doesn't show it, and showing it lets go
		if _, ok := jar["kept"]; ok {
			t.Errorf("%s didn't let go of the kept ones", other)
		}
		hides("/news", "News 0")
	}
	open("News 0", "/news")
	open("Music 0", "/") // another list's article starts anew
	shows("/", "Music 0")
	hides("/", "News 0")
	for k := range 12 { // all twelve stay: the cap, keptMax, is far off
		open(fmt.Sprintf("News %d", k), "/news")
	}
	shows("/news", "News 0", "News 5", "News 11")
	if c := jar["kept"]; strings.Count(c, ".") != 11 {
		t.Errorf("after twelve opened: kept=%q, want all twelve", c)
	}
	open("News 5", "/news") // again: the newest now, not a second copy
	if c := jar["kept"]; strings.Count(c, ".") != 11 || !strings.HasSuffix(c, fmt.Sprintf(".%d", id("News 5"))) {
		t.Errorf("News 5 again: kept=%q", c)
	}
	var many []string
	for k := range keptMax + 5 {
		many = append(many, fmt.Sprint(100000+k))
	}
	jar["kept"] = keptKey("/news") + "|" + strings.Join(many, ".") // past the cap: the oldest go
	open("News 1", "/news")
	if c := jar["kept"]; strings.Count(c, ".") != keptMax-1 || !strings.HasSuffix(c, fmt.Sprintf(".%d", id("News 1"))) {
		t.Errorf("past the cap: %d kept, want %d with News 1 last", strings.Count(c, ".")+1, keptMax)
	}
	open("News 2", "/news")
	if rec := do(http.MethodPost, "/refresh", url.Values{"back": {"/news"}, "folder": {fmt.Sprint(news.Int64)}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("Refresh: %d", rec.Code)
	}
	if _, ok := jar["kept"]; ok {
		t.Error("Refresh didn't let go of the kept ones")
	}
	hides("/news", "News 2")
	open("Music 0", "") // no list it came from
	if _, ok := jar["kept"]; ok {
		t.Error("opened without its list, it's kept")
	}
	jar["kept"] = fmt.Sprintf("%s|x.%d", keptKey("/news"), id("News 3")) // not ours: as none, not half
	hides("/news", "News 3")
	delete(jar, "kept")
	// Showing read articles, a card's link names its page all the same, and the kept cookie changes: a browser that
	// keeps a page for Back (Edge) then asks for it again, with the article read.
	jar["read"] = "show"
	if page := do(http.MethodGet, "/news", nil).Body.String(); !strings.Contains(page, fmt.Sprintf(`href="/read/%d?back=%%2fnews"`, n0)) {
		t.Error("showing read articles, a card's link doesn't name its page")
	}
	open("News 4", "/news")
	if _, ok := jar["kept"]; !ok {
		t.Error("showing read articles, opening one changes no cookie")
	}
}

// TestKeptBackgroundRequests checks that a request no one made by going there, a HEAD, a prefetch or a fetch that
// isn't a navigation, neither lets go of the kept articles nor, for an article's link, marks it read or keeps it; the
// link is still where it leads.
func TestKeptBackgroundRequests(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	if _, err := st.addItems(fid, []newItem{{GUID: "a", Title: "Article", Link: "https://example.com/a", Published: 1000}}); err != nil {
		t.Fatal(err)
	}
	h := newWeb(st, nil, nil).routes()
	for _, tc := range []struct {
		method, header, value string
	}{
		{http.MethodHead, "", ""},
		{http.MethodGet, "Sec-Purpose", "prefetch;prerender"},
		{http.MethodGet, "Purpose", "prefetch"},
		{http.MethodGet, "Sec-Fetch-Mode", "no-cors"},
		{http.MethodGet, "Sec-Fetch-Site", "cross-site"}, // a link on another site
		{http.MethodGet, "Sec-Fetch-Site", "same-site"},
	} {
		t.Run(tc.method+"/"+tc.header, func(t *testing.T) {
			for _, path := range []string{"/search", "/favorites", "/read/1?back=/news"} {
				if _, err := st.db.Exec(`UPDATE items SET read = 0 WHERE id = 1`); err != nil {
					t.Fatal(err)
				}
				r := httptest.NewRequest(tc.method, path, nil)
				if tc.header != "" {
					r.Header.Set(tc.header, tc.value)
				}
				r.AddCookie(&http.Cookie{Name: "kept", Value: keptKey("/news") + "|1"})
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, r)
				if rec.Header().Get("Set-Cookie") != "" {
					t.Errorf("%s changed the kept cookie", path)
				}
				if path == "/read/1?back=/news" && rec.Header().Get("Location") != "https://example.com/a" {
					t.Errorf("%s did not resolve the article link", path)
				}
				var read bool
				if err := st.ro.QueryRow(`SELECT read FROM items WHERE id = 1`).Scan(&read); err != nil || read {
					t.Errorf("%s changed read state: %v, %v", path, read, err)
				}
			}
		})
	}
	r := httptest.NewRequest(http.MethodGet, "/search", nil) // and a navigation does let go
	r.Header.Set("Sec-Fetch-Mode", "navigate")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.AddCookie(&http.Cookie{Name: "kept", Value: keptKey("/news") + "|1"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if c := rec.Result().Cookies(); len(c) != 1 || c[0].Name != "kept" || c[0].MaxAge >= 0 {
		t.Errorf("going to the search bar kept the kept cookie: %v", c)
	}
}

// TestKeptLongListPath checks that the kept cookie stays small for a list with a very long address, and still works.
func TestKeptLongListPath(t *testing.T) {
	st := newTestStore(t)
	name := strings.Repeat("界", 500)
	fid := mustFeed(t, st, mustFolder(t, st, name), "https://example.com/feed")
	if _, err := st.addItems(fid, []newItem{{GUID: "a", Title: "Article", Link: "https://example.com/a", Published: 1000}}); err != nil {
		t.Fatal(err)
	}
	h := newWeb(st, nil, nil).routes()
	path := "/" + name
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/read/1?"+url.Values{"back": {path}}.Encode(), nil))
	if header := rec.Header().Get("Set-Cookie"); len(header) == 0 || len(header) >= 200 {
		t.Fatalf("keeping an article from a long folder gave a %d-byte Set-Cookie header", len(header))
	}
	r := httptest.NewRequest(http.MethodGet, (&url.URL{Path: path}).EscapedPath(), nil)
	for _, c := range rec.Result().Cookies() {
		r.AddCookie(c)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if !strings.Contains(rec.Body.String(), `id="c1" class="card read"`) {
		t.Errorf("returning to the long folder did not show the kept article (HTTP %d)", rec.Code)
	}
}

// TestFirstImagesEager checks that a page loads its first eagerImages images at once and leaves every other one
// lazy: those of the first cards that have one, as the newest card of each page and the third here have none, and on
// a later page too.
func TestFirstImagesEager(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	var items []newItem
	for k := range pageSize + 10 {
		link, image := fmt.Sprintf("https://example.com/%d", k), fmt.Sprintf("https://example.com/%d.jpg", k)
		if k == 0 || k == 2 || k == pageSize {
			image = "" // the newest card of each page has none, nor the third
		}
		items = append(items, newItem{GUID: link, Title: fmt.Sprint(k), Link: link, Image: image, Published: int64(10000 - k)})
	}
	if _, err := st.addItems(fid, items); err != nil {
		t.Fatal(err)
	}
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path string) string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Body.String()
	}
	img := regexp.MustCompile(`<img src="([^"]+)" alt=""( loading="lazy")? decoding="async">`)
	check := func(path string, images int, eager ...int) {
		t.Helper()
		found := img.FindAllStringSubmatch(get(path), -1)
		if len(found) != images || len(eager) != eagerImages {
			t.Fatalf("%s has %d images, want %d; %d eager given, want %d", path, len(found), images, len(eager), eagerImages)
		}
		for i, f := range found {
			want := i < len(eager)
			if f[2] == "" != want || want && f[1] != fmt.Sprintf("https://example.com/%d.jpg", eager[i]) {
				t.Errorf("%s: image %d (%s) eager %v; want only those of %v eager", path, i, f[1], f[2] == "", eager)
			}
		}
	}
	check("/news", pageSize-2, 1, 3, 4, 5, 6, 7)
	older := regexp.MustCompile(`href="(/news\?before=\d+-\d+)" accesskey="n"`).FindStringSubmatch(get("/news"))
	if older == nil {
		t.Fatal("no Older link")
	}
	check(older[1], 9, pageSize+1, pageSize+2, pageSize+3, pageSize+4, pageSize+5, pageSize+6)
}

// TestFavorites checks the hearts: one on a card brings the page back at that card; the heart chip, there on every
// page, filled on Favorites; a favorite outlives the 30 days; and taking it out again.
// TestCloses: without the sidebar, Settings, Feeds and a feed's page end their header on a round ✕ (the sidebar's
// pages have a back arrow): Settings' back where it was opened from, with ⌃⌥,; Feeds' to Settings; a feed's to Feeds.
// There ⌃⌥, opens Settings as from any page, back to them again. No chips there: those are the article lists'.
func TestCloses(t *testing.T) {
	st := newTestStore(t)
	news := mustFolder(t, st, "News")
	fid := mustFeed(t, st, news, "https://example.com/feed")
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	header := func(path string) string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		_, b, _ := strings.Cut(rec.Body.String(), `<header class="bar">`)
		b, _, _ = strings.Cut(b, "</header>")
		return b
	}
	// Settings' key and back: Feeds as it was, its folder open again, without the one-time note.
	key := groupKey(news.Int64)
	link := func(page, pattern string) string {
		t.Helper()
		m := regexp.MustCompile(pattern).FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("no %s", pattern)
		}
		return html.UnescapeString(m[1])
	}
	toSettings := link(header("/feeds?open="+key+"&msg=added"), `<a class="phone shortcut" href="([^"]+)" accesskey=","`)
	if want := "/settings?back=" + url.QueryEscape("/feeds?open="+key); toSettings != want {
		t.Errorf("Feeds' Settings key goes to %s, want %s", toSettings, want)
	}
	back := link(header(toSettings), `<a class="icon phone" href="([^"]+)" accesskey=","`)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, back, nil))
	if !strings.Contains(rec.Body.String(), `<details class="group" id="`+key+`" name="folders" open>`) {
		t.Errorf("back from Settings at %s, the News folder isn't open", back)
	}
	// Feeds shown after a failed post (Add without an address): back to Feeds itself, not to the post's address.
	r := httptest.NewRequest(http.MethodPost, "/feeds/add", strings.NewReader("url="))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if !strings.Contains(rec.Body.String(), `<a class="phone shortcut" href="/settings?back=%2Ffeeds" accesskey=","`) {
		t.Error("Feeds after a failed Add sends Settings back to the post's address")
	}
	const x = `<path d="M19 6.41L17.59 5`
	for path, want := range map[string]string{
		"/settings?back=%2Fnews":      `<a class="icon phone" href="/news" accesskey="," title="Close Settings · ⌃⌥," aria-label="Close Settings">`,
		"/feeds":                      `<a class="icon phone" href="/settings" title="Close" aria-label="Back to Settings">`,
		fmt.Sprintf("/feeds/%d", fid): `<a class="icon phone" href="/feeds`,
	} {
		b := header(path)
		if !strings.Contains(b, want) || !strings.Contains(b, x) || strings.Contains(b, `class="chips`) {
			t.Errorf("%s: no ✕ as %s, or chips", path, want)
		}
	}
	// Beside the sidebar, Settings' arrow names the key as the ✕ does.
	if b := header("/settings?back=%2Fnews"); !strings.Contains(b,
		`<a class="icon desk" href="/news" title="Close Settings · ⌃⌥," aria-label="Close Settings">`) {
		t.Error("Settings' arrow doesn't name its key")
	}
}

// TestFavicon serves the tab's icon at /favicon.ico, where Safari looks for it, rather than sending it on to All.
func TestFavicon(t *testing.T) {
	st := newTestStore(t)
	w := newWeb(st, nil, &backups{st: st, dir: t.TempDir()})
	rec := httptest.NewRecorder()
	w.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/favicon.ico", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || len(w.favicon) == 0 ||
		rec.Body.String() != string(w.favicon) {
		t.Errorf("/favicon.ico: %d %q, %d bytes; want 200 image/png, the favicon's %d", rec.Code,
			rec.Header().Get("Content-Type"), rec.Body.Len(), len(w.favicon))
	}
	r := httptest.NewRequest(http.MethodGet, "/favicon.ico", nil)
	r.Header.Set("If-None-Match", rec.Header().Get("ETag"))
	same := httptest.NewRecorder()
	w.routes().ServeHTTP(same, r)
	if same.Code != http.StatusNotModified {
		t.Errorf("asked whether it changed, with its ETag %q: %d, want 304", rec.Header().Get("ETag"), same.Code)
	}
}

// TestFavoritesMoved follows the Favorites' address before the US spelling, /favourites, to /favorites, with its
// query, and takes a heart from a page still open from before it at its old address, back to that page's place.
func TestFavoritesMoved(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	st.addItems(fid, []newItem{{GUID: "a", Title: "A", Link: "https://example.com/a", Published: 1000}})
	cards, _ := st.articles(scope{}, math.MaxInt64, math.MaxInt64, 10)
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	for from, to := range map[string]string{"/favourites": "/favorites", "/favourites?before=9-2": "/favorites?before=9-2"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, from, nil))
		if rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != to {
			t.Errorf("%s: %d to %q; want 308 to %s", from, rec.Code, rec.Header().Get("Location"), to)
		}
	}
	id := cards[0].ID
	r := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/favourites/%d", id), strings.NewReader("on=1&back=%2Fnews%3Fbefore%3D9-2"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	favs, _ := st.articles(scope{favorites: true}, math.MaxInt64, math.MaxInt64, 10)
	if want := fmt.Sprintf("/news?before=9-2#c%d", id); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != want || len(favs) != 1 {
		t.Errorf("an old page's heart: %d to %q, %d favorites; want 303 to %s, 1", rec.Code, rec.Header().Get("Location"), len(favs), want)
	}
	fs := []folder{{Name: "Favorites"}, {Name: "Favourites"}}
	withSlugs(fs)
	if fs[0].Slug != "favorites-2" || fs[1].Slug != "favourites-2" {
		t.Errorf("folders named Favorites and Favourites got %q and %q; want favorites-2, favourites-2", fs[0].Slug, fs[1].Slug)
	}
}

func TestFavorites(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	st.addItems(fid, []newItem{{GUID: "old", Title: "Old", Link: "https://example.com/old", Published: 1000},
		{GUID: "new", Title: "New", Link: "https://example.com/new", Published: 2000}})
	cards, _ := st.articles(scope{}, math.MaxInt64, math.MaxInt64, 10)
	old := cards[1].ID
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path string) string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Body.String()
	}
	post := func(on string, back string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/favorites/%d", old),
			strings.NewReader(url.Values{"on": {on}, "back": {back}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	if page := get("/news"); !strings.Contains(page, `<a class="favorites" href="/favorites"`) ||
		!strings.Contains(page, fmt.Sprintf(`formaction="/favorites/%d" name="on" value="1"`, old)) {
		t.Fatal("before: no Favorites row, or no heart on the card")
	}
	if rec := post("1", "/news?before=5-5"); rec.Code != http.StatusSeeOther ||
		rec.Header().Get("Location") != fmt.Sprintf("/news?before=5-5#c%d", old) {
		t.Fatalf("adding it: %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	page := get("/favorites")
	if !strings.Contains(page, ">Old<") || strings.Contains(page, ">New<") || !strings.Contains(page, "› Favorites</title>") ||
		!strings.Contains(page, `<a class="favorites on" aria-current="page" href="/favorites"`) ||
		!strings.Contains(page, `<button class="chip saved on" aria-current="true" popovertarget="saved">`) ||
		strings.Contains(page, `class="chip on"`) || !strings.Contains(page, `class="fav on"`) {
		t.Error("the Favorites page doesn't list just the favorite, with its row and the Saved tab chosen and a filled heart")
	}
	if err := st.prune(3000); err != nil { // both are past the 30 days
		t.Fatal(err)
	}
	if cards, _ := st.articles(scope{}, math.MaxInt64, math.MaxInt64, 10); len(cards) != 1 || cards[0].ID != old {
		t.Errorf("after pruning: %+v, want only the favorite", cards)
	}
	if rec := post("0", "/favorites"); rec.Code != http.StatusSeeOther {
		t.Fatalf("taking it out: %d", rec.Code)
	}
	if page := get("/favorites"); strings.Contains(page, ">Old<") || !strings.Contains(page, `class="chip saved on"`) {
		t.Error("taken out, it's still a favorite, or the tab went")
	}
	if rec := post("2", "/"); rec.Code != http.StatusBadRequest {
		t.Errorf("on=2: %d, want 400", rec.Code)
	}
}

// TestSkipToContent: every page starts with Skip to content, to its one main, which can take the focus.
func TestSkipToContent(t *testing.T) {
	st := newTestStore(t)
	id := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	for _, path := range []string{"/", "/news", "/favorites", "/search?q=example", "/settings", "/feeds", fmt.Sprintf("/feeds/%d", id)} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		page := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(page, "<body>\n<a class=\"skip pill primary\" href=\"#main\">Skip to content</a>\n") ||
			strings.Count(page, "<main") != 1 || strings.Count(page, `<main class="`) != strings.Count(page, `" id="main" tabindex="-1"`) {
			t.Errorf("%s (%d): Skip to content isn't first, or not to the page's one main", path, rec.Code)
		}
	}
}

// TestSmallForms: a posted form is read whole before its handler, 64 KB at most: one too large is refused (413), and
// one that isn't well-formed (400), nothing done for either; also a multipart one, whose file part would otherwise
// go to the disk, and one with more after its closing boundary: the whole body counts. The uploads keep their own
// limits.
func TestSmallForms(t *testing.T) {
	h := newWeb(newTestStore(t), nil, nil).routes()
	file := "--b\r\nContent-Disposition: form-data; name=\"theme\"\r\n\r\ndark\r\n" +
		"--b\r\nContent-Disposition: form-data; name=\"x\"; filename=\"x\"\r\n\r\n" + strings.Repeat("x", maxForm) + "\r\n--b--\r\n"
	// A small form, and after its closing boundary more than the rest of the 64 KB, which the parser stops before.
	tail := "--b\r\nContent-Disposition: form-data; name=\"theme\"\r\n\r\ndark\r\n--b--\r\n" + strings.Repeat("x", maxForm)
	for _, c := range []struct {
		body, contentType string
		want              int
	}{
		{"theme=dark", "application/x-www-form-urlencoded", http.StatusSeeOther},
		{"theme=dark&x=%", "application/x-www-form-urlencoded", http.StatusBadRequest},
		{"theme=dark&x=" + strings.Repeat("x", maxForm), "application/x-www-form-urlencoded", http.StatusRequestEntityTooLarge},
		{file, "multipart/form-data; boundary=b", http.StatusRequestEntityTooLarge},
		{tail, "multipart/form-data; boundary=b", http.StatusRequestEntityTooLarge},
	} {
		r := httptest.NewRequest(http.MethodPost, "/settings/theme", strings.NewReader(c.body))
		r.Header.Set("Content-Type", c.contentType)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if got := rec.Header().Get("Set-Cookie"); rec.Code != c.want || (got != "") != (c.want == http.StatusSeeOther) {
			t.Errorf("%.24q…: %d, cookie %q; want %d, and a cookie only when taken", c.body, rec.Code, got, c.want)
		}
	}
}

// TestImportErrors checks that an import without a file, or with one over 2 MB, says so on the Feeds page, in red,
// as a file that isn't OPML does.
func TestImportErrors(t *testing.T) {
	st := newTestStore(t)
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	post := func(body, contentType string) string {
		r := httptest.NewRequest(http.MethodPost, "/feeds/import", strings.NewReader(body))
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Body.String()
	}
	if page := post("", ""); !strings.Contains(page, `class="note err" role="alert">Choose an OPML file to import.`) {
		t.Error("no file: no note")
	}
	big := "--b\r\nContent-Disposition: form-data; name=\"opml\"; filename=\"big.opml\"\r\n\r\n" +
		strings.Repeat("x", maxImport+1) + "\r\n--b--\r\n"
	if page := post(big, "multipart/form-data; boundary=b"); !strings.Contains(page, `role="alert">That file is too large`) {
		t.Error("a file over 2 MB: no note")
	}
}

// TestEmptyLaterPage checks that a later page whose articles were all read (and hidden), or pruned, since its link
// was made goes to the first page, rather than showing nothing with "61–60 of 60".
func TestEmptyLaterPage(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	items := make([]newItem, pageSize+1)
	for i := range items {
		items[i] = newItem{GUID: fmt.Sprint(i), Title: "Article", Link: fmt.Sprintf("https://example.com/%d", i),
			Published: int64(i + 1)}
	}
	if _, err := st.addItems(fid, items); err != nil {
		t.Fatal(err)
	}
	h := newWeb(st, nil, nil).routes()
	pub, id, err := st.cursorAt(scope{}, pageSize-1)
	if err != nil {
		t.Fatal(err)
	}
	later := fmt.Sprintf("/news?before=%d-%d", pub, id)
	for _, how := range []string{"read and hidden", "pruned", "all pruned"} {
		switch how {
		case "read and hidden":
			if _, err := st.db.Exec(`UPDATE items SET read = 1 WHERE published < ?`, pub); err != nil {
				t.Fatal(err)
			}
		case "pruned":
			err = st.prune(pub)
		case "all pruned":
			err = st.prune(math.MaxInt64)
		}
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodGet, later, nil)
		if how == "read and hidden" {
			r.AddCookie(&http.Cookie{Name: "read", Value: "hide"})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/news" {
			t.Errorf("%s: %d to %q; want /news", how, rec.Code, rec.Header().Get("Location"))
		}
	}
}

// BenchmarkPages serves the pages as a browser gets them, gzipped, from a database about the router's size: 11
// folders, 99 feeds and 10,000 articles over 30 days, 70 % read, a few favorites.
func BenchmarkPages(b *testing.B) {
	st, err := openStore(filepath.Join(b.TempDir(), "courant.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer st.close()
	now := time.Now().Unix()
	if _, err := st.db.Exec(fmt.Sprintf(`
		WITH RECURSIVE n(i) AS (VALUES(0) UNION ALL SELECT i+1 FROM n WHERE i < 10)
		INSERT INTO folders (name) SELECT 'Folder' || i FROM n;
		WITH RECURSIVE n(i) AS (VALUES(0) UNION ALL SELECT i+1 FROM n WHERE i < 98)
		INSERT INTO feeds (folder_id, title, url) SELECT i / 9 + 1, 'Feed' || i, 'https://example.com/f' || i FROM n;
		WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i < 10000)
		INSERT INTO items (feed_id, guid, title, link, summary, image, published, read, favorite_at)
		SELECT i %% 99 + 1, 'g' || i,
			CASE i %% 20 WHEN 0 THEN 'Apple announces the ' WHEN 1 THEN 'De nieuwe ' ELSE 'An article about the ' END ||
				'thing number ' || i,
			'https://example.com/a/' || i,
			'A summary of the article that runs on for a while, as summaries do, with a few more words, number ' || i,
			'https://example.com/i/' || i || '.jpg',
			%d - i * 260, i %% 10 < 7, CASE WHEN i %% 500 = 0 THEN %d ELSE 0 END
		FROM n;`, now, now)); err != nil {
		b.Fatal(err)
	}
	if err := st.moveUnreadWindow(now - 86400); err != nil {
		b.Fatal(err)
	}
	// Behind the login, as on the router: every request is checked against its session cookie. The password is hashed
	// and checked once here, cheaply; that cost is not what the pages cost.
	old := passwordCost
	passwordCost = argonCost{1, 8, 1}
	b.Cleanup(func() { passwordCost = old })
	file := filepath.Join(b.TempDir(), "password")
	if _, err := setPassword(file, testPassword); err != nil {
		b.Fatal(err)
	}
	w := newWeb(st, nil, &backups{st: st, dir: b.TempDir()})
	w.auth = newAuth(file, st)
	h := w.routes()
	in := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{"password": {testPassword}, "next": {"/"}}.Encode()))
	in.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, in)
	session := cookieNamed(rec, cookieName)
	if session == nil {
		b.Fatalf("signing in: %d", rec.Code)
	}
	for _, path := range []string{"/", "/folder3", "/folder3/feed27", "/favorites", "/search", "/search?q=apple", "/search?q=de",
		"/feeds", "/settings"} {
		b.Run(strings.NewReplacer("/", "_", "?", "_", "=", "_").Replace(path), func(b *testing.B) {
			for b.Loop() {
				r := httptest.NewRequest(http.MethodGet, path, nil)
				r.AddCookie(session)
				r.Header.Set("Accept-Encoding", "gzip")
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, r)
				if rec.Code != http.StatusOK {
					b.Fatalf("%s: %d", path, rec.Code)
				}
			}
		})
	}
}

// TestReadHead checks that a HEAD of an article's link, from a link checker or a prefetch, learns where it leads but
// marks nothing read; the GET a tap sends does.
func TestReadHead(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, mustFolder(t, st, "Tech"), "https://example.com/feed")
	if _, err := st.addItems(fid, []newItem{{GUID: "1", Title: "One", Link: "https://example.com/1"}}); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := st.db.QueryRow(`SELECT id FROM items`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	h := newWeb(st, nil, nil).routes()
	read := func() (r bool) {
		st.db.QueryRow(`SELECT read FROM items WHERE id = ?`, id).Scan(&r)
		return r
	}
	for _, method := range []string{http.MethodHead, http.MethodGet} {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(method, fmt.Sprintf("/read/%d?back=/", id), nil)
		r.AddCookie(&http.Cookie{Name: "read", Value: "hide"})
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "https://example.com/1" {
			t.Errorf("%s: %d %v", method, rec.Code, rec.Header())
		}
		kept := strings.Contains(rec.Header().Get("Set-Cookie"), "kept=")
		if want := method == http.MethodGet; read() != want || kept != want {
			t.Errorf("%s: read %v, kept %v; want %v", method, read(), kept, want)
		}
	}
}

// TestHSTS checks Strict-Transport-Security: a year on an HTTPS response, none over plain HTTP.
func TestHSTS(t *testing.T) {
	h := headers(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	for _, secure := range []bool{false, true} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if secure {
			r.TLS = &tls.ConnectionState{}
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		got, want := rec.Header().Get("Strict-Transport-Security"), map[bool]string{true: "max-age=31536000"}[secure]
		if got != want {
			t.Errorf("TLS %v: %q, want %q", secure, got, want)
		}
		// Courant's own pages alone.
		for _, name := range []string{"Cross-Origin-Resource-Policy", "Cross-Origin-Opener-Policy"} {
			if got := rec.Header().Get(name); got != "same-origin" {
				t.Errorf("TLS %v: %s %q, want same-origin", secure, name, got)
			}
		}
	}
}

// TestReferrerPolicy: a referrer for Courant itself alone. Not no-referrer: a browser then sends its forms with
// Origin: null, which the cross-origin check refuses over plain HTTP to a LAN address (no Sec-Fetch-Site there). A form
// that names its own origin passes the check, and one from another site doesn't.
func TestReferrerPolicy(t *testing.T) {
	h := headers(http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.WriteHeader(http.StatusNoContent)
	})))
	for _, secure := range []bool{false, true} {
		origin := "http://192.168.8.2:8843"
		if secure {
			origin = "https://192.168.8.2:8843"
		}
		r := httptest.NewRequest(http.MethodPost, origin+"/setup", nil)
		r.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if got := rec.Header().Get("Referrer-Policy"); got != "same-origin" {
			t.Errorf("TLS %v: Referrer-Policy %q, want same-origin", secure, got)
		}
		if rec.Code != http.StatusNoContent {
			t.Errorf("TLS %v: a form from its own page got %d", secure, rec.Code)
		}
	}
	for _, origin := range []string{"null", "http://example.com"} {
		r := httptest.NewRequest(http.MethodPost, "http://192.168.8.2:8843/setup", nil)
		r.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusForbidden {
			t.Errorf("Origin %q got %d, want 403", origin, rec.Code)
		}
	}
}

// TestAddFeedWait: Add feed answers within addWait also when the new feed's first check takes longer: the feed is
// added, its page says the check is still under way, and the check is seen through. Names come in within maxName,
// and an address too long is refused.
func TestAddFeedWait(t *testing.T) {
	st := newTestStore(t)
	var asked atomic.Int32
	release := make(chan struct{})
	freed := sync.OnceFunc(func() { close(release) })
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if asked.Add(1) > 1 { // its first check, after Add feed found it: slow
			<-release
		}
		io.WriteString(rw, `<rss version="2.0"><channel><title>`+strings.Repeat("F", 500)+`</title>
			<item><title>One</title><link>https://example.com/1</link></item></channel></rss>`)
	}))
	defer server.Close()
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext // the test server is on loopback, which publicOnly refuses
	defer f.tr.CloseIdleConnections()
	old := addWait
	addWait = 200 * time.Millisecond
	defer func() { addWait = old }()
	bk := &backups{st: st, dir: t.TempDir()}
	h := newWeb(st, f, bk).routes()
	page := func(target string) string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec.Body.String()
	}
	post := func(form url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/feeds/add", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	bk.mu.Lock() // a backup that doesn't get on, as on a slow drive: the answer doesn't wait for it either
	unblock := sync.OnceFunc(bk.mu.Unlock)
	start := time.Now()
	answered, finished := make(chan *httptest.ResponseRecorder, 1), make(chan struct{})
	go func() {
		defer close(finished)
		answered <- post(url.Values{"url": {server.URL + "/feed"}, "newfolder": {strings.Repeat("N", maxName+20)}})
	}()
	// Whatever comes, a failure too: the held answer and the backup are let go and the POST has ended, before addWait
	// is put back and the server closes (the last deferred runs first), so nothing is left waiting on them.
	defer func() {
		freed()
		unblock()
		<-finished
	}()
	var rec *httptest.ResponseRecorder
	select {
	case rec = <-answered:
	case <-time.After(10 * time.Second):
		t.Fatal("Add feed didn't answer while its backup, or its first check, was held up")
	}
	unblock()
	if rec.Code != http.StatusSeeOther || !strings.HasSuffix(rec.Header().Get("Location"), "?msg=adding") ||
		time.Since(start) > 5*time.Second {
		t.Fatalf("Add feed with a slow first check: %d %q after %v", rec.Code, rec.Header().Get("Location"),
			time.Since(start))
	}
	fs, err := st.feedList(0, dayWindow)
	if err != nil || len(fs) != 1 || utf8.RuneCountInString(fs[0].Title) != maxName || len(fs[0].Folder) != maxName {
		t.Fatalf("the feed added: %v, %+v", err, fs)
	}
	added := rec.Header().Get("Location")
	if !strings.Contains(page(added), "Its first check is still under way") {
		t.Error("the feed's page doesn't say its first check is still under way")
	}
	freed() // the check goes on, and ends
	m := f.feedLock(fs[0].ID)
	m.Lock() // held by the check until it ends
	fd, err := st.getFeed(fs[0].ID)
	m.Unlock()
	if err != nil || fd.LastOK == 0 {
		t.Errorf("the first check wasn't seen through: %+v, %v", fd, err)
	}
	if p := page(added); strings.Contains(p, "still under way") || !strings.Contains(p, "Feed added.") {
		t.Error("the same address, once the check has ended, doesn't say Feed added.")
	}
	bk.wait()
	if names, err := bk.list(); err != nil || len(names) == 0 {
		t.Errorf("the backup after Add feed: %v, %v", names, err)
	}
	rec = post(url.Values{"url": {"https://example.com/" + strings.Repeat("x", maxAddr)}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "That address is too long.") {
		t.Errorf("an address too long: %d", rec.Code)
	}
}

// TestTotalsRead: Settings' Feeds card counts the read articles of the unread ones' window, the last 24 hours: one
// read there counts, an older one doesn't, and reading another moves it from unread to read.
func TestTotalsRead(t *testing.T) {
	st := newTestStore(t)
	id := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	now := time.Now().Unix()
	var items []newItem
	for k, age := range []int64{600, 1200, 1800, 48 * 3600, 72 * 3600} { // three in the window, two before it
		link := fmt.Sprintf("https://example.com/%d", k)
		items = append(items, newItem{GUID: link, Title: fmt.Sprintf("Article %d", k), Link: link, Published: now - age})
	}
	if _, err := st.addItems(id, items); err != nil {
		t.Fatal(err)
	}
	if err := st.moveUnreadWindow(now - int64(unreadWindow/time.Second)); err != nil { // as a pass sets it
		t.Fatal(err)
	}
	read := func(title string) {
		t.Helper()
		var item int64
		if err := st.db.QueryRow(`SELECT id FROM items WHERE title = ?`, title).Scan(&item); err != nil {
			t.Fatal(err)
		}
		if _, err := st.markRead(item); err != nil {
			t.Fatal(err)
		}
	}
	h := newWeb(st, nil, nil).routes()
	card := func() string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings", nil))
		return rec.Body.String()
	}
	if page := card(); !strings.Contains(page, "1 feed · 3 unread · 0 read</span>") {
		t.Errorf("nothing read yet: %s", regexp.MustCompile(`\d+ feeds? · [^<]*`).FindString(page))
	}
	read("Article 0") // in the window
	read("Article 3") // before it: neither counted as unread, nor as read
	if tot, err := st.feedTotals(dayWindow); err != nil || tot.Unread != 2 || tot.Read != 1 {
		t.Errorf("totals %+v, %v; want 2 unread and 1 read", tot, err)
	}
	if page := card(); !strings.Contains(page, "1 feed · 2 unread · 1 read</span>") {
		t.Errorf("one read in the window: %s", regexp.MustCompile(`\d+ feeds? · [^<]*`).FindString(page))
	}
}

// TestOpenArticles checks Settings › Open articles: Same tab, the default and the left one, opens an article where
// the list is; New tab, the one choice kept in a cookie, gives every article's link a tab of its own, without a
// way back to the list's window (noopener), in the cards and in the list, and no other link; an unknown value is
// refused.
func TestOpenArticles(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	st.addItems(fid, []newItem{{GUID: "a", Title: "One", Link: "https://example.com/a", Published: 1000},
		{GUID: "b", Title: "Two", Link: "https://example.com/b", Published: 2000}})
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path string, cookies ...string) string {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		for _, c := range cookies {
			name, value, _ := strings.Cut(c, "=")
			r.AddCookie(&http.Cookie{Name: name, Value: value})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Body.String()
	}
	const blank = ` target="_blank" rel="noopener"`
	for _, path := range []string{"/", "/news", "/favorites", "/search?q=one", "/settings", "/feeds"} {
		if page := get(path, "open=same"); strings.Contains(page, "_blank") {
			t.Errorf("%s, Same tab: a link opens a new tab", path)
		}
	}
	// New tab is the default: with no choice kept, with the one a device kept before it was, and with one unknown.
	for _, c := range []string{"", "open=tab", "open=yes"} {
		for _, view := range []string{"view=cards", "view=list"} {
			page := get("/", c, view)
			if n := strings.Count(page, blank); n != 2 || strings.Count(page, "_blank") != 2 ||
				!strings.Contains(page, `<a class="open" href="/read/2?back=%2f"`+blank+`>Two</a>`) {
				t.Errorf("%s with %q: %d links open a new tab, want the two articles' alone", view, c, n)
			}
		}
		for _, path := range []string{"/settings", "/feeds"} {
			if page := get(path, c); strings.Contains(page, "_blank") {
				t.Errorf("%s with %q: a link opens a new tab", path, c)
			}
		}
	}
	if page := get("/", "read=show"); !strings.Contains(page, `<a class="open" href="/read/2?back=%2f"`+blank+`>Two</a>`) {
		t.Error("New tab, read articles shown: the article's link doesn't open a new tab")
	}
	tab := `<button class="seg on" name="open" value="tab" aria-pressed="true">New tab</button>`
	if page := get("/settings"); !strings.Contains(page, tab+"\n"+`<button class="seg" name="open" value="same"`) ||
		strings.Index(page, `id="read"`) > strings.Index(page, `id="open"`) || strings.Index(page, `id="open"`) > strings.Index(page, `id="appearance"`) {
		t.Error("Settings doesn't show Open articles after Read articles, New tab first and chosen by default")
	}
	if page := get("/settings", "open=same"); !strings.Contains(page, `class="seg on" name="open" value="same" aria-pressed="true">Same tab<`) {
		t.Error("Settings doesn't show Same tab as chosen")
	}
	post := func(value string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/settings/open", strings.NewReader("back=%2Fsettings%3Fback%3D%252Fnews&open="+value))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	rec := post("same")
	if c := rec.Result().Cookies(); len(c) != 1 || c[0].Name != "open" || c[0].Value != "same" || c[0].MaxAge <= 0 ||
		rec.Header().Get("Location") != "/settings?back=%2Fnews" {
		t.Errorf("Same tab set %+v, to %q", c, rec.Header().Get("Location"))
	}
	if c := post("tab").Result().Cookies(); len(c) != 1 || c[0].Name != "open" || c[0].MaxAge >= 0 {
		t.Errorf("New tab set %+v; want the cookie forgotten", c)
	}
	if rec := post("window"); rec.Code != http.StatusBadRequest {
		t.Errorf("open=window: %d, want 400", rec.Code)
	}
}

// TestSettingsPills checks what moves a chosen pill to a new choice (settings.css): Settings alone links that sheet,
// by the static files' hash, so no other page takes part; and every row of choices on Settings is one the sheet
// names, by the label its form has, each under a name of its own.
func TestSettingsPills(t *testing.T) {
	st := newTestStore(t)
	mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	w := newWeb(st, nil, &backups{st: st, dir: t.TempDir()})
	h := w.routes()
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	link := `<link rel="stylesheet" href="/static/settings.css?v=` + w.assetHash + `">`
	settings := get("/settings?back=%2Fnews").Body.String()
	// Its last line: the version in a part that shows only without the sidebar, which has it; the copyright always.
	if !strings.Contains(settings, `<p class="copyright"><span class="phone">Courant `+version+` · </span>Copyright © `) {
		t.Error("Settings' last line doesn't keep the version to the layout without the sidebar")
	}
	if strings.Count(settings, link) != 1 {
		t.Error("Settings doesn't link its own sheet once")
	}
	for _, path := range []string{"/", "/news", "/favorites", "/search", "/feeds", "/feeds/1"} {
		if strings.Contains(get(path).Body.String(), "settings.css") {
			t.Errorf("%s links Settings' sheet", path)
		}
	}
	if rec := get("/static/settings.css?v=" + w.assetHash); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("the sheet: %d, %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	sheet, err := webFS.ReadFile("web/static/settings.css")
	if err != nil {
		t.Fatal(err)
	}
	named := map[string]string{} // a form's label → its pill's name
	for _, m := range regexp.MustCompile(`\.segs\[(aria-labelledby|aria-label)="([^"]+)"\] \.on \{ view-transition-name: ([a-z-]+); \}`).
		FindAllStringSubmatch(string(sheet), -1) {
		named[m[1]+`="`+m[2]+`"`] = m[3]
	}
	forms := regexp.MustCompile(`<form class="segs[^"]*"[^>]* (aria-labelledby="[^"]+"|aria-label="[^"]+")>`).
		FindAllStringSubmatch(settings, -1)
	if len(forms) != 6 { // View, Read articles, Unread for, Open articles, Images (no cache here: none), Appearance; no logo yet
		t.Logf("%d rows of choices on this Settings", len(forms))
	}
	names := map[string]bool{}
	for _, f := range forms {
		name, ok := named[f[1]]
		if !ok || names[name] {
			t.Errorf("the row %s has no name of its own in the sheet", f[1])
		}
		names[name] = true
	}
	if len(forms) < 5 || len(named) != 7 {
		t.Errorf("%d rows on Settings, %d named in the sheet; want at least 5, and 7", len(forms), len(named))
	}
}

// TestFeedFormsLeaveNoFolder checks that a new folder named in Add feed or a feed's page goes again when the feed
// doesn't go there: one followed already, or an address another feed has.
func TestFeedFormsLeaveNoFolder(t *testing.T) {
	st := newTestStore(t)
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		io.WriteString(rw, `<rss version="2.0"><channel><title>F</title></channel></rss>`)
	}))
	defer server.Close()
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext // the test server is on loopback, which publicOnly refuses
	defer f.tr.CloseIdleConnections()
	news := mustFolder(t, st, "News")
	mustFeed(t, st, news, server.URL+"/feed")
	other := mustFeed(t, st, news, server.URL+"/other")
	h := newWeb(st, f, &backups{st: st, dir: t.TempDir()}).routes()
	post := func(path string, form url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	folders := func() string {
		var s string
		st.db.QueryRow(`SELECT group_concat(name, ' ') FROM (SELECT name FROM folders ORDER BY name)`).Scan(&s)
		return s
	}
	if rec := post("/feeds/add", url.Values{"url": {server.URL + "/feed"}, "newfolder": {"Ghost"}}); rec.Code != 303 ||
		!strings.HasSuffix(rec.Header().Get("Location"), "?msg=exists") || folders() != "News" {
		t.Errorf("Add feed of one followed: %d %q, folders %q", rec.Code, rec.Header().Get("Location"), folders())
	}
	if rec := post(fmt.Sprintf("/feeds/%d", other), url.Values{"title": {"X"}, "url": {server.URL + "/feed"},
		"newfolder": {"Ghost"}}); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Another feed already has") ||
		folders() != "News" {
		t.Errorf("an address another feed has: %d, folders %q", rec.Code, folders())
	}
	if rec := post("/feeds/add", url.Values{"url": {server.URL + "/feed"}, "newfolder": {"news"}}); folders() != "News" {
		t.Errorf("Add feed of one followed, to its own folder: %d, folders %q", rec.Code, folders())
	}
}

// TestSaveRemovedFeed checks that saving the page of a feed removed meanwhile, in another tab, goes to Feeds, as
// opening it does.
func TestSaveRemovedFeed(t *testing.T) {
	st := newTestStore(t)
	id := mustFeed(t, st, sql.NullInt64{}, "https://example.com/feed")
	if _, err := st.removeFeed(id); err != nil {
		t.Fatal(err)
	}
	h := newWeb(st, newFetcher(context.Background(), st), &backups{st: st, dir: t.TempDir()}).routes()
	r := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/feeds/%d", id),
		strings.NewReader(url.Values{"title": {"X"}, "url": {"https://example.com/feed"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/feeds" {
		t.Errorf("%d %q, want 303 /feeds", rec.Code, rec.Header().Get("Location"))
	}
}

// TestAge checks the cards' times: past half a year with the year, as a date that could be next year's.
func TestAge(t *testing.T) {
	now := time.Now()
	for d, want := range map[time.Duration]string{30 * time.Second: "now", 5 * time.Minute: "5m", 3 * time.Hour: "3h",
		2 * 24 * time.Hour: "2d", 100 * 24 * time.Hour: now.Add(-100 * 24 * time.Hour).Format("Jan 2"),
		400 * 24 * time.Hour: now.Add(-400 * 24 * time.Hour).Format("Jan 2, 2006")} {
		if got := age(now.Add(-d).Unix()); got != want {
			t.Errorf("%v ago: %q, want %q", d, got, want)
		}
	}
}

// TestRemoveFeedOpensItsFolder checks that removing a feed comes back to the Feeds page with its folder open, or
// with the feeds without a folder open for one in none; and that its folder still opens, as it was, when it went with
// its last feed.
func TestRemoveFeedOpensItsFolder(t *testing.T) {
	st := newTestStore(t)
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	music := mustFolder(t, st, "Music")
	a, b := mustFeed(t, st, music, "https://example.com/a"), mustFeed(t, st, music, "https://example.com/b")
	none := mustFeed(t, st, sql.NullInt64{}, "https://example.com/c")
	key := groupKey(music.Int64)
	for _, c := range []struct {
		id   int64
		want string
	}{{a, key}, {none, "no-folder"}, {b, key}} {
		r := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/feeds/%d/remove", c.id), strings.NewReader("sure=yes"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if got, want := rec.Header().Get("Location"), "/feeds?msg=removed&open="+c.want+"#"+c.want; got != want {
			t.Errorf("feed %d removed: to %q, want %q", c.id, got, want)
		}
	}
}

// TestNewerArrow checks the header's arrow on a list: none on the first page, and on a later one the arrow before the
// title, to the page before, the same address as the pager's Newer: at that page's pager, where Older was taken.
func TestNewerArrow(t *testing.T) {
	st := newTestStore(t)
	n := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/n")
	var items []newItem
	for k := range 2*pageSize + 5 {
		items = append(items, newItem{GUID: fmt.Sprint(k), Title: "T", Link: fmt.Sprint("https://example.com/", k),
			Published: int64(1000 + k)})
	}
	st.addItems(n, items)
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d", path, rec.Code)
		}
		return rec.Body.String()
	}
	arrow := regexp.MustCompile(`<a class="icon desk" href="([^"]*)" title="Newer · ⌃⌥P" aria-label="Newer">`)
	newer := regexp.MustCompile(`<a class="icon" href="([^"]*)" accesskey="p"`)
	older := regexp.MustCompile(`<a class="icon" href="([^"]*)" accesskey="n"`)
	page := get("/news")
	if !strings.Contains(page, `<nav class="pager" id="pages"`) {
		t.Error("no pager to come back to")
	}
	if arrow.MatchString(page) {
		t.Error("the first page has an arrow to a page before")
	}
	want := "/news"
	for range 2 { // the second page, back to the first; the third, back to the second
		next := html.UnescapeString(older.FindStringSubmatch(page)[1])
		page = get(next)
		a, p := arrow.FindStringSubmatch(page), newer.FindStringSubmatch(page)
		if a == nil || p == nil || a[1] != p[1] || html.UnescapeString(a[1]) != want+"#pages" {
			t.Fatalf("%s: arrow %v, pager %v, want %s", next, a, p, want)
		}
		want = next
	}
}

// TestReadUnmarked checks that an article opens also when it can't be marked read, as on a full drive or one gone
// read-only.
func TestReadUnmarked(t *testing.T) {
	s := newSavedSite(t)
	if _, err := s.st.db.Exec(`PRAGMA query_only = 1`); err != nil { // every write fails, as on a full drive
		t.Fatal(err)
	}
	rec := s.do(http.MethodGet, "/read/3", nil)
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "https://example.com/") {
		t.Errorf("opening an article: %d to %q %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
}
