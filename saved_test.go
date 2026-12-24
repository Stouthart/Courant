package main

import (
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// savedSite is a test site with two folders, Music and News, and a few articles about synths, one of them read.
type savedSite struct {
	t           *testing.T
	st          *store
	h           http.Handler
	jar         map[string]string
	music, news int64
}

func newSavedSite(t *testing.T) *savedSite {
	st := newTestStore(t)
	music, news := mustFolder(t, st, "Music"), mustFolder(t, st, "News")
	m, n := mustFeed(t, st, music, "https://example.com/m"), mustFeed(t, st, news, "https://example.com/n")
	st.addItems(m, []newItem{
		{GUID: "a", Title: "Synthtopia", Link: "https://example.com/a", Published: 1000, Read: true},
		{GUID: "c", Title: "Synth review", Link: "https://example.com/c", Published: 3000},
		{GUID: "d", Title: "Drums", Link: "https://example.com/d", Published: 4000},
	})
	st.addItems(n, []newItem{{GUID: "b", Title: "Synth museum", Link: "https://example.com/b", Published: 2000}})
	return &savedSite{t: t, st: st, h: newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes(),
		jar: map[string]string{}, music: music.Int64, news: news.Int64}
}

// do sends a request with the site's cookies, keeping the ones it sets.
func (s *savedSite) do(method, target string, form url.Values) *httptest.ResponseRecorder {
	s.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	r := httptest.NewRequest(method, target, body)
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for name, value := range s.jar {
		r.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, r)
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(s.jar, c.Name)
		} else {
			s.jar[c.Name] = c.Value
		}
	}
	return rec
}

func (s *savedSite) get(target string) string {
	s.t.Helper()
	rec := s.do(http.MethodGet, target, nil)
	if rec.Code != http.StatusOK {
		s.t.Fatalf("%s: %d", target, rec.Code)
	}
	return rec.Body.String()
}

// save is the search bar's Save: where it leads.
func (s *savedSite) save(q string, folder int64) string {
	s.t.Helper()
	rec := s.do(http.MethodPost, "/searches", url.Values{"q": {q}, "folder": {fmt.Sprint(folder)}})
	if rec.Code != http.StatusSeeOther {
		s.t.Fatalf("saving %q: %d", q, rec.Code)
	}
	return rec.Header().Get("Location")
}

// TestSavedSearchSave checks the bookmark on the search bar: it shows once a search has words to look for, after the
// form's unseen Search, which Enter takes; keeps the words and folder in the box, and goes to its page; filled then, a
// tap lets it go, back to the search, but with other words or another folder in the box, searches those and keeps it;
// saved again it's the same search; words with nothing to look for go back to the search, and a NUL is refused.
func TestSavedSearchSave(t *testing.T) {
	s := newSavedSite(t)
	if page := s.get("/search"); strings.Contains(page, `class="keep`) || !strings.Contains(page, `<button class="enter" tabindex="-1">Search</button>`) {
		t.Error("the bookmark shows on the search bar before any words")
	}
	page := s.get("/search?q=synth")
	if !strings.Contains(page, `<button class="enter" tabindex="-1">Search</button>
<span class="words"><input type="search" name="q" value="synth" maxlength="200" placeholder="Search" aria-label="Search words"><button class="keep" formmethod="post" formaction="/searches" aria-label="Save search" aria-pressed="false" title="Add to Saved"><svg`) ||
		strings.Contains(page, `id="save"`) {
		t.Error("no bookmark beside a search's words, after Search, that posts the search form")
	}
	if page := s.get("/search?q=-synth"); strings.Contains(page, `class="keep`) {
		t.Error("the bookmark shows for words to leave out alone, which find nothing")
	}
	if to := s.save("  synth  ", 0); to != "/search/synth" {
		t.Errorf("saving goes to %q, want /search/synth", to)
	}
	var id int64
	s.st.ro.QueryRow(`SELECT id FROM searches`).Scan(&id)
	page = s.get("/search?q=synth&back=%2Fmusic")
	if !strings.Contains(page, fmt.Sprintf(`<button class="keep on" formmethod="post" formaction="/searches/%d/remove" name="after" value="/search?q=synth&amp;back=%%2Fmusic" aria-label="Save search" aria-pressed="true" title="Remove from Saved"><svg`, id)) {
		t.Error("a search kept already has no filled bookmark that lets it go, back to this search")
	}
	if page := s.get(fmt.Sprintf("/search?q=synth&folder=%d", s.music)); !strings.Contains(page, `<button class="keep" formmethod="post"`) {
		t.Error("the same words in a folder count as saved: a search is its words and its folder")
	}
	if to := s.save("synth", 0); to != "/search/synth" {
		t.Errorf("saved twice: to %q", to)
	}
	var n int
	s.st.ro.QueryRow(`SELECT COUNT(*) FROM searches`).Scan(&n)
	if n != 1 {
		t.Errorf("saved twice: %d searches, want 1", n)
	}
	// Other words, or another folder, in the box: the filled bookmark searches those, as Enter, and keeps the search.
	for _, box := range []struct {
		q      string
		folder int64
		want   string
	}{
		{"drums", 0, "/search?back=%2Fmusic&q=drums"},
		{"synth", s.music, fmt.Sprintf("/search?back=%%2Fmusic&folder=%d&q=synth", s.music)},
	} {
		rec := s.do(http.MethodPost, fmt.Sprintf("/searches/%d/remove", id), url.Values{"q": {box.q},
			"folder": {fmt.Sprint(box.folder)}, "back": {"/music"}, "after": {"/search?q=synth&back=%2Fmusic"}})
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != box.want {
			t.Errorf("filled bookmark with %q in %d: %d to %q, want %q", box.q, box.folder, rec.Code, rec.Header().Get("Location"), box.want)
		}
	}
	s.st.ro.QueryRow(`SELECT COUNT(*) FROM searches`).Scan(&n)
	if n != 1 {
		t.Error("the filled bookmark let the search go with other words or another folder in the box")
	}
	rec := s.do(http.MethodPost, fmt.Sprintf("/searches/%d/remove", id), url.Values{"q": {" synth "}, "folder": {"0"}, "back": {"/music"}, "after": {"/search?q=synth&back=%2Fmusic"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/search?q=synth&back=%2Fmusic" {
		t.Errorf("letting it go: %d to %q, want back to the search", rec.Code, rec.Header().Get("Location"))
	}
	if page := s.get("/search?q=synth"); !strings.Contains(page, `<button class="keep" formmethod="post"`) || strings.Contains(page, `href="/search/synth"`) {
		t.Error("let go, the search still counts as saved, or is still in Saved")
	}
	rec = s.do(http.MethodPost, fmt.Sprintf("/searches/%d/remove", id), url.Values{"q": {"drums"}, "after": {"//example.com"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Errorf("gone already, back to another site: %d to %q, want All", rec.Code, rec.Header().Get("Location"))
	}
	if to := s.save("-synth", s.music); to != fmt.Sprintf("/search?folder=%d&q=-synth", s.music) {
		t.Errorf("words to leave out alone go to %q, not back to the search", to)
	}
	if rec := s.do(http.MethodPost, "/searches", url.Values{"q": {"synth\x00x"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("a NUL in the words: %d, want 400", rec.Code)
	}
	if to := s.save("synth", 999); to != "/search/synth" {
		t.Errorf("a folder that's gone isn't all folders: to %q", to)
	}
	for k := range 25 { // no cap: nothing is counted on other pages
		s.save(fmt.Sprint("synth", k), 0)
	}
	if to := s.save("one more", 0); to != "/search/one-more" {
		t.Errorf("the 27th: to %q", to)
	}
}

// TestSavedSearchPage checks a saved search's page: its finds as the search lists them, read ones too, with read
// articles hidden or not, newest first; its words as the heading with how many it found; its row in the Saved card and
// the Saved tab chosen, All's not; the search form with its words and its bookmark filled, which lets it go, to the
// search of its words, and none in the header; its magnifier lit, closing it to its folder or All; Refresh in its
// folder; the folder before its words in the heading; the address as written; and another address leading home.
func TestSavedSearchPage(t *testing.T) {
	s := newSavedSite(t)
	s.save("synth", 0)
	s.save("synth", s.music)
	for _, read := range []string{"", "show"} {
		if read != "" {
			s.jar["read"] = read
		}
		page := s.get("/search/synth")
		review, museum, topia := strings.Index(page, ">Synth review<"), strings.Index(page, ">Synth museum<"), strings.Index(page, ">Synthtopia<")
		if !(review > 0 && review < museum && museum < topia) || strings.Contains(page, ">Drums<") {
			t.Errorf("read=%q: the page doesn't list all its finds, read too, newest first", read)
		}
		if !strings.Contains(page, `<h1 class="saved"><a class="brand phone wide" href="/" tabindex="-1">Courant</a><span class="sep phone wide">&nbsp;›</span><span class="title">synth</span><span class="count">3 found</span></h1>`) ||
			!strings.Contains(page, "<title>Courant › synth</title>") {
			t.Errorf("read=%q: the heading isn't its words with how many it found", read)
		}
	}
	delete(s.jar, "read")
	page := s.get("/search/synth")
	if !strings.Contains(page, `<a class="on" aria-current="page" href="/search/synth?back=%2f" title="synth · All folders"><span class="art">`) ||
		!strings.Contains(page, `<button class="chip saved on" aria-current="true" popovertarget="saved">Saved<svg class="i chev"`) ||
		strings.Contains(page, `<a class="on" aria-current="page" href="/">`) || strings.Contains(page, `<a class="chip on"`) {
		t.Error("the saved search isn't the chosen row, and Saved the chosen tab, or All still is")
	}
	if strings.Count(page, `<span class="t">synth</span></a>`) != 2 || strings.Count(page, `<span class="t">synth</span><span class="n where">Music</span></a>`) != 2 ||
		strings.Contains(page, `synth</span><span class="n">`) {
		t.Error("the two synth searches aren't in the sidebar and the menu, the one in Music with its folder at the end, without counts")
	}
	var id int64
	s.st.ro.QueryRow(`SELECT id FROM searches WHERE folder_id = 0`).Scan(&id)
	if !strings.Contains(page, `<form class="find seek" method="get" action="/search" role="search">`) ||
		!strings.Contains(page, `<input type="search" name="q" value="synth" maxlength="200" placeholder="Search" aria-label="Search words">`+
			fmt.Sprintf(`<button class="keep on" formmethod="post" formaction="/searches/%d/remove" name="after" value="/search?q=synth" aria-label="Save search" aria-pressed="true"`, id)) ||
		strings.Contains(page, `class="icon kept"`) || strings.Count(page, `formaction="/searches/`) != 1 {
		t.Error("no search form with its words and a filled bookmark that lets it go, to the search of its words, or one in the header still")
	}
	if !strings.Contains(page, `<a class="icon on" href="/" accesskey="s" title="Close Search · ⌃⌥S" aria-label="Close Search">`) {
		t.Error("the magnifier on a saved search isn't lit, closing it to All")
	}

	music := s.get("/search/synth-2")
	if !strings.Contains(music, ">Synth review<") || !strings.Contains(music, ">Synthtopia<") || strings.Contains(music, ">Synth museum<") ||
		!strings.Contains(music, `<a class="parent wide" href="/music">Music</a>`) ||
		!strings.Contains(music, "<title>Courant › Music › synth</title>") ||
		!strings.Contains(music, fmt.Sprintf(`<input type="hidden" name="folder" value="%d"><button class="icon spin"`, s.music)) ||
		!strings.Contains(music, `<a class="icon on" href="/music" accesskey="s"`) ||
		!strings.Contains(music, fmt.Sprintf(`<option value="%d" selected>Music</option>`, s.music)) ||
		!strings.Contains(music, fmt.Sprintf(`name="after" value="/search?folder=%d&amp;q=synth"`, s.music)) {
		t.Error("a saved search in Music: not Music's finds alone, or not under Music, or Refresh, the magnifier or the bookmark not in Music")
	}
	if strings.Contains(music, `class="on" aria-current="page" href="/music"`) || strings.Contains(music, `class="chip on" aria-current="true" href="/music"`) ||
		strings.Contains(music, `<a class="chip on" aria-current="page" href="/music">`) {
		t.Error("the folder a saved search searches is chosen with it")
	}
	rec := s.do(http.MethodPost, fmt.Sprintf("/searches/%d/remove", id), url.Values{"q": {"synth"}, "folder": {"0"}, "after": {"/search?q=synth"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/search?q=synth" {
		t.Errorf("letting it go on its page: %d to %q, want the search of its words", rec.Code, rec.Header().Get("Location"))
	}
	if rec := s.do(http.MethodGet, "/search/synth-2", nil); rec.Code != http.StatusFound {
		t.Errorf("the one in Music, alone now, keeps its address: %d", rec.Code)
	}
	rec = s.do(http.MethodGet, "/search/Synth?before=5-5", nil)
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/search/synth?before=5-5" {
		t.Errorf("/search/Synth: %d to %q, want the address as written", rec.Code, rec.Header().Get("Location"))
	}
	if rec := s.do(http.MethodGet, "/search/nothing", nil); rec.Code != http.StatusFound || rec.Header().Get("Location") != "/" {
		t.Errorf("a saved search that isn't there: %d, want All", rec.Code)
	}
}

// TestSavedSearchMenu checks the Saved card and the Saved tab: the Folders card holds All and the folders, the Saved
// card Favorites and the saved searches, A to Z; the tabs end in Saved, with its menu of the same rows, chosen on
// Favorites, where the heading keeps its name, and on a saved search's page, and not on a folder's; F on a link of its
// own for a phone.
func TestSavedSearchMenu(t *testing.T) {
	s := newSavedSite(t)
	s.save("synth", 0)
	s.save("Drums", s.music)
	page := s.get("/music")
	folders, saved := strings.Index(page, `<nav class="list" aria-label="Folders">`), strings.Index(page, `<p class="lname">Saved</p>
<nav class="list" aria-label="Saved">
<a class="favorites" href="/favorites" title="Favorites · ⌃⌥F"><span class="art"><svg`)
	if folders < 0 || saved < folders || strings.Index(page, `href="/music"><span class="art">`) > saved ||
		!strings.Contains(page[saved:], `<a href="/search/drums?back=%2fmusic" title="Drums · Music"><span class="art"><svg class="i"`) ||
		strings.Index(page[saved:], "/search/drums") > strings.Index(page[saved:], "/search/synth") {
		t.Error("the sidebar isn't Folders, then Saved with Favorites and the searches A to Z")
	}
	if !strings.Contains(page, `<button class="chip saved" popovertarget="saved">Saved<svg class="i chev"`) ||
		!strings.Contains(page, `<div class="menu phone" id="saved" popover><nav class="list" aria-label="Saved">`) ||
		strings.Contains(page, `class="chip heart`) || strings.Index(page, `href="/news">News`) > strings.Index(page, `class="chip saved`) {
		t.Error("the tabs don't end in Saved with its menu, or the heart's tab is still there")
	}
	if strings.Count(page, `href="/search/synth?back=%2fmusic"`) != 2 || strings.Count(page, `href="/favorites"`) != 3 {
		t.Error("the menu doesn't have the Saved card's rows, or no F of its own")
	}
	if !strings.Contains(page, `<a class="shortcut" href="/favorites" accesskey="f" tabindex="-1">Favorites</a>`) ||
		strings.Count(page, `accesskey="f"`) != 1 {
		t.Error("F isn't on a link of its own alone")
	}
	favs := s.get("/favorites")
	if !strings.Contains(favs, `<button class="chip saved on" aria-current="true" popovertarget="saved">`) || !strings.Contains(favs, `<h1 class="saved">`) ||
		strings.Count(favs, `<a class="favorites on" aria-current="page" href="/favorites"`) != 2 {
		t.Error("on Favorites, Saved isn't the chosen tab, or its row isn't chosen in the card and the menu")
	}
	if strings.Contains(page, `class="chip saved on"`) || strings.Contains(page, `<h1 class="saved">`) {
		t.Error("Saved is chosen on a folder's page")
	}
}

// TestSavedSearchKeys checks K and J: the sidebar's order, top to bottom, All, the folders, Favorites, then the saved
// searches, a saved search's page its own place whatever folder it searches; a link of their own each, out of sight.
func TestSavedSearchKeys(t *testing.T) {
	s := newSavedSite(t)
	s.save("synth", s.music)
	s.save("drums", 0)
	for path, want := range map[string][2]string{
		"/":                          {"/music", ""},
		"/music":                     {"/news", "/"},
		"/news":                      {"/favorites", "/music"},
		"/favorites":                 {"/search/drums?back=%2Ffavorites", "/news"},
		"/search/drums":              {"/search/synth?back=%2F", "/favorites"},
		"/search/synth":              {"", "/search/drums?back=%2Fmusic"}, // where synth, in Music, closes to
		"/search?q=drum":             {"", ""},
		"/search/drums?back=%2Fnews": {"/search/synth?back=%2Fnews", "/favorites"}, // where drums closes to
	} {
		page := s.get(path)
		for i, key := range []string{"k", "j"} {
			n := strings.Count(page, `accesskey="`+key+`"`)
			name := map[string]string{"k": "Next", "j": "Previous"}[key]
			switch {
			case want[i] == "" && n > 0:
				t.Errorf("%s: a %s key, want none", path, key)
			case want[i] != "" && (n != 1 || !strings.Contains(page, `<a class="shortcut" href="`+want[i]+`" accesskey="`+key+`" tabindex="-1">`+name+`</a>`)):
				t.Errorf("%s: %s isn't on a link of its own to %s (%d)", path, key, want[i], n)
			}
		}
	}
}

// TestSavedSearchFolderGone checks that a saved search whose folder goes searches all of them, as a search's address
// does, and becomes one with the same words searching all of them already: that one, with its id.
func TestSavedSearchFolderGone(t *testing.T) {
	s := newSavedSite(t)
	s.save("synth", s.news)
	s.save("museum", s.news)
	s.save("museum", 0)
	var museum int64
	s.st.ro.QueryRow(`SELECT id FROM searches WHERE words = 'museum' AND folder_id = 0`).Scan(&museum)
	var feed int64
	s.st.ro.QueryRow(`SELECT id FROM feeds WHERE folder_id = ?`, s.news).Scan(&feed)
	if err := s.st.updateFeed(feed, "Feed", "https://example.com/n", mustFolder(t, s.st, "Other")); err != nil {
		t.Fatal(err)
	}
	ss, err := s.st.searchList()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, x := range ss {
		got = append(got, fmt.Sprintf("%s/%d/%s", x.Words, x.FolderID, x.Folder))
	}
	if strings.Join(got, " ") != "museum/0/ synth/0/" || ss[0].ID != museum {
		t.Errorf("after News went: %v, want both in all folders, museum once, the one that searched all of them already", got)
	}
}

// TestSavedSearchBack checks that a saved search closes back to the page it was opened on, as a search does: its rows
// take the page along, and on a search or a saved search the page that one closes to; the address keeps it, for the
// next page, Refresh and the search form, and the bookmark's way on keeps it too; saving keeps it, and another site's
// address is All.
func TestSavedSearchBack(t *testing.T) {
	s := newSavedSite(t)
	s.save("synth", 0)
	s.save("drums", 0)
	page := s.get("/search/synth?back=%2Fmusic")
	if !strings.Contains(page, `<a class="icon on" href="/music" accesskey="s" title="Close Search`) {
		t.Error("opened from Music, the saved search doesn't close back to Music")
	}
	if !strings.Contains(page, `<input type="hidden" name="back" value="/search/synth?back=%2Fmusic"><button class="icon spin"`) ||
		!strings.Contains(page, `<input type="hidden" name="back" value="/music">`) ||
		!strings.Contains(page, `name="after" value="/search?back=%2Fmusic&amp;q=synth"`) {
		t.Error("Refresh, the search form or the bookmark's way on don't keep the page it was opened on")
	}
	if strings.Count(page, `href="/search/drums?back=%2fmusic"`) != 2 {
		t.Error("from one saved search to the next, the next doesn't close to where the first does")
	}
	if page := s.get("/search?q=synth&back=%2Fnews"); strings.Count(page, `href="/search/drums?back=%2fnews"`) != 2 { // the sidebar's, the menu's
		t.Error("from a search to a saved search, it doesn't close to where the search does")
	}
	rec := s.do(http.MethodPost, "/searches", url.Values{"q": {"museum"}, "folder": {"0"}, "back": {"/news"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/search/museum?back=%2Fnews" {
		t.Errorf("saved from a search opened on News: %d to %q, want its page closing to News", rec.Code, rec.Header().Get("Location"))
	}
	if page := s.get("/search/synth?back=%2F%2Fexample.com"); !strings.Contains(page, `<a class="icon on" href="/" accesskey="s"`) {
		t.Error("back to another site: the saved search doesn't close to All")
	}
}

// TestSaveNothingKeepsBack checks that saving only words to leave out goes back to the search, which still closes to
// the page it was opened on, as the filled bookmark's way on does.
func TestSaveNothingKeepsBack(t *testing.T) {
	s := newSavedSite(t)
	rec := s.do(http.MethodPost, "/searches", url.Values{"q": {"-synth"}, "folder": {"0"}, "back": {"/news"}})
	if to := rec.Header().Get("Location"); to != "/search?back=%2Fnews&q=-synth" {
		t.Errorf("to %q, want the search with its way back", to)
	}
}

// TestSavedFromSettings checks that a saved search opened from Settings closes back to that very Settings page,
// with its own way back, and that its gear goes there too: from one to the other and again, the address stays the
// same, where it once grew with each turn (18 kB after 35, refused at 41) and later lost Settings' way back.
func TestSavedFromSettings(t *testing.T) {
	s := newSavedSite(t)
	s.save("synth", 0)
	saved := regexp.MustCompile(`href="(/search/synth\?back=[^"]*)"`)
	gear := regexp.MustCompile(`<div class="side-foot"><a[^>]* href="([^"]*)"`)
	closeSearch := regexp.MustCompile(`<a class="icon on" href="([^"]*)" accesskey="s"`)
	link := func(page string, pattern *regexp.Regexp) string {
		t.Helper()
		m := pattern.FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("no link matching %s", pattern)
		}
		return html.UnescapeString(m[1])
	}
	const want = "/settings?back=%2Fmusic"
	at := want
	for range 5 {
		page := s.get(link(s.get(at), saved))
		if to := link(page, closeSearch); to != want {
			t.Errorf("Close Search goes to %q, want %q", to, want)
		}
		if at = link(page, gear); at != want {
			t.Fatalf("Settings goes to %q, want %q", at, want)
		}
	}
}

// TestSaveSearchGoneFolder checks that a search saved for a folder that's gone is kept for all folders, not under the
// folder's number, with which its bookmark couldn't let it go again; and that the searches come A to Z whatever their
// capitals.
func TestSaveSearchGoneFolder(t *testing.T) {
	s := newSavedSite(t)
	s.save("synth", 999)
	var folder int64
	if s.st.ro.QueryRow(`SELECT folder_id FROM searches`).Scan(&folder); folder != 0 {
		t.Errorf("kept with folder %d, want 0", folder)
	}
	s.save("Zebra", 0)
	s.save("apple", 0)
	var got []string
	ss, _ := s.st.searchList()
	for _, x := range ss {
		got = append(got, x.Words)
	}
	if strings.Join(got, " ") != "apple synth Zebra" {
		t.Errorf("order: %v", got)
	}
}
