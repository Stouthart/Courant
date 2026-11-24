package main

import (
	"database/sql"
	"fmt"
	"html"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestFtsQuery checks what a search box's words become: beginnings, quoted phrases as typed (an unclosed quote
// takes the rest), FTS operators and punctuation as plain text, and nothing for nothing searchable.
func TestFtsQuery(t *testing.T) {
	for q, want := range map[string]string{
		"synth":                  `"synth"*`,
		"  synth   Eind ":        `"synth"* "Eind"*`,
		`"new synth" eindhoven`:  `"new synth" "eindhoven"*`,
		`"new   synth`:           `"new synth"`,
		`rain OR week NOT(x)`:    `"rain"* "OR"* "week"* "NOT(x)"*`,
		`e-mail c++ 2026`:        `"e-mail"* "c++"* "2026"*`,
		`&& - " " ***`:           ``,
		``:                       ``,
		`één`:                    `"één"*`,
		`a"b"c`:                  `"a"* "b" "c"*`,
		`"synth" "" "  " synth*`: `"synth" "synth*"*`,
		strings.Repeat("w ", 25): strings.TrimSpace(strings.Repeat(`"w"* `, searchWords)), // the first 20 words
	} {
		if got := ftsQuery(q); got != want {
			t.Errorf("ftsQuery(%q) = %s, want %s", q, got, want)
		}
	}
}

// TestSearch checks the search over titles and summaries: beginnings of words, every word, phrases, accents, a
// folder, read articles and a folder left out of All found too, the count, paging, and the index following the
// items as they're reworded, pruned and removed with their feed.
func TestSearch(t *testing.T) {
	st := newTestStore(t)
	music, news := mustFolder(t, st, "Music"), mustFolder(t, st, "News")
	if err := st.setInAll(news.Int64, false); err != nil {
		t.Fatal(err)
	}
	m, n := mustFeed(t, st, music, "https://example.com/m"), mustFeed(t, st, news, "https://example.com/n")
	add := func(fid int64, guid, title, summary string, published int64) {
		t.Helper()
		item := newItem{GUID: guid, Title: title, Summary: summary, Link: "https://example.com/" + guid, Published: published}
		if _, err := st.addItems(fid, []newItem{item}); err != nil {
			t.Fatal(err)
		}
	}
	add(m, "a", "Synthtopia reviews a new synth", "Modular gear", 1000)
	add(m, "b", "Café culture", "Één nieuwe plek in Eindhoven", 2000)
	add(n, "c", "Eindhoven news", "The synthesizer museum opens", 3000)
	add(n, "d", "Weather", "Rain all week", 4000)
	if _, err := st.db.Exec(`UPDATE items SET read = 1 WHERE guid = 'c'`); err != nil {
		t.Fatal(err)
	}
	find := func(q string, folder int64) string {
		t.Helper()
		sc := scope{search: ftsQuery(q), folder: folder}
		var titles []string
		for _, walk := range []bool{false, true} { // sorting the finds and walking the newest find the same
			sc.walk = walk
			cards, err := st.articles(sc, math.MaxInt64, math.MaxInt64, 100)
			if err != nil {
				t.Fatalf("%q: %v", q, err)
			}
			var these []string
			for _, c := range cards {
				these = append(these, c.Title)
			}
			if walk && strings.Join(these, " | ") != strings.Join(titles, " | ") {
				t.Errorf("%q walked finds %q, sorted %q", q, these, titles)
			}
			titles = these
		}
		cards := titles
		all, unread, err := st.counts(sc, nil, nil)
		if err != nil || all != len(cards) || unread != 0 {
			t.Errorf("%q counts %d, %d unread, %v; want %d, 0", q, all, unread, err, len(cards))
		}
		return strings.Join(titles, " | ")
	}
	for _, x := range []struct {
		q      string
		folder int64
		want   string
	}{
		{"synth", 0, "Eindhoven news | Synthtopia reviews a new synth"}, // newest first; read, out of All, found too
		{"synth eind", 0, "Eindhoven news"},
		{"SYNTH", music.Int64, "Synthtopia reviews a new synth"},
		{"een", 0, "Café culture"},
		{"cafe", 0, "Café culture"},
		{`"new synth"`, 0, "Synthtopia reviews a new synth"},
		{`"synth new"`, 0, ""},
		{"ynth", 0, ""},    // beginnings only
		{"rain OR", 0, ""}, // OR is a word to find, not an operator
		{"rain all", 0, "Weather"},
		{"eindhoven", music.Int64, "Café culture"},
	} {
		if got := find(x.q, x.folder); got != x.want {
			t.Errorf("%q in folder %d finds %q, want %q", x.q, x.folder, got, x.want)
		}
	}

	add(m, "a", "Synthtopia renamed", "Modular gear", 1000) // seen again, reworded
	if got := find("reviews", 0); got != "" {
		t.Errorf("the old title is still found: %q", got)
	}
	if got := find("renamed", 0); got != "Synthtopia renamed" {
		t.Errorf("the new title isn't found: %q", got)
	}
	if err := st.prune(1500); err != nil {
		t.Fatal(err)
	}
	if got := find("modular", 0); got != "" {
		t.Errorf("a pruned article is still found: %q", got)
	}
	if err := st.removeFeed(n); err != nil {
		t.Fatal(err)
	}
	if got := find("eindhoven", 0); got != "Café culture" {
		t.Errorf("after News's feed was removed: %q", got)
	}

	// Paging through 70 finds, 25 at a time, as the pager does, and where each page sits.
	for k := range 70 {
		add(m, fmt.Sprint("p", k), "Page test", "", int64(5000+k/2)) // pairs share a time
	}
	for _, walk := range []bool{false, true} {
		sc := scope{search: ftsQuery("page test"), walk: walk}
		pageThrough(t, st, sc, 70)
	}
}

// pageThrough pages through a search's finds, 25 at a time, as the pager does, checking where each page sits and
// that it sees them all.
func pageThrough(t *testing.T, st *store, sc scope, want int) {
	t.Helper()
	var seen int
	for pub, id := int64(math.MaxInt64), int64(math.MaxInt64); ; {
		cards, err := st.articles(sc, pub, id, 25)
		if err != nil {
			t.Fatal(err)
		}
		if len(cards) == 0 {
			break
		}
		seen += len(cards)
		last := cards[len(cards)-1]
		pub, id = last.Published, last.ID
		if n, err := st.newerCount(sc, pub, id); err != nil || n != seen {
			t.Errorf("walk %v: newerCount after %d is %d, %v", sc.walk, seen, n, err)
		}
		if p, i, err := st.cursorAt(sc, seen-1); err != nil || p != pub || i != id {
			t.Errorf("cursorAt %d is %d-%d, %v; want %d-%d", seen-1, p, i, err, pub, id)
		}
	}
	if seen != want {
		t.Errorf("walk %v: paging saw %d, want %d", sc.walk, seen, want)
	}
}

// TestSearchPage checks the search page: the bar alone, focused, before any words; the finds as cards, read ones
// too on a device that hides them; the folder chosen, or all for one that doesn't exist; "No articles match."; the
// icon starting on the folder it's tapped in; and the pager keeping the words.
func TestSearchPage(t *testing.T) {
	st := newTestStore(t)
	music, news := mustFolder(t, st, "Music"), mustFolder(t, st, "News")
	m, n := mustFeed(t, st, music, "https://example.com/m"), mustFeed(t, st, news, "https://example.com/n")
	st.addItems(m, []newItem{{GUID: "a", Title: "Synthtopia", Link: "https://example.com/a", Published: 1000, Read: true}})
	st.addItems(n, []newItem{{GUID: "b", Title: "Synth museum", Link: "https://example.com/b", Published: 2000}})
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path string, hide bool) string {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if hide {
			r.AddCookie(&http.Cookie{Name: "read", Value: "hide"})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d", path, rec.Code)
		}
		return rec.Body.String()
	}
	page := get("/search", false)
	if !strings.Contains(page, `<form class="find phone" method="get" action="/search" role="search">`) ||
		strings.Count(page, " autofocus>") != 2 || strings.Count(page, `<option value="0">All folders</option>`) != 2 ||
		strings.Contains(page, `class="chips`) || strings.Contains(page, `class="empty"`) ||
		!strings.Contains(page, "› Search</title>") {
		t.Error("the empty search page isn't the bar alone, focused, with All folders")
	}
	// The bar's copy for the sidebar: the articles' first row, right before them (.seek + .grid).
	if !regexp.MustCompile(`</header>\n<form class="find seek desk" method="get" action="/search" role="search">[^§]*?</form>\n<main class="grid" id="main" tabindex="-1">`).
		MatchString(page) {
		t.Error("with the sidebar, the search bar isn't the first row of the articles")
	}
	if page := get("/search?q=synth", true); !strings.Contains(page, ">Synthtopia<") || !strings.Contains(page, ">Synth museum<") ||
		!strings.Contains(page, `<span class="title">Search</span><span class="count">2 found</span></h1>`) ||
		strings.Contains(page, "autofocus") || !strings.Contains(page, `value="synth"`) {
		t.Error("searching synth: not both, the read one too, with the words kept and the 2 finds in the heading")
	}
	if page := get(fmt.Sprintf("/search?q=synth&folder=%d", music.Int64), false); !strings.Contains(page, ">Synthtopia<") ||
		strings.Contains(page, ">Synth museum<") || !strings.Contains(page, fmt.Sprintf(`<option value="%d" selected>Music</option>`, music.Int64)) {
		t.Error("searching synth in Music: not Synthtopia alone, or Music not chosen")
	}
	if page := get("/search?q=synth&folder=999", false); !strings.Contains(page, ">Synth museum<") || strings.Contains(page, " selected>") {
		t.Error("a folder that doesn't exist doesn't search them all")
	}
	if page := get("/search?q="+strings.Repeat("x", 300), false); !strings.Contains(page, `value="`+strings.Repeat("x", searchChars)+`" maxlength="200"`) {
		t.Error("a search of 300 characters doesn't keep its first 200, or the field takes more")
	}
	if page := get("/search?q=zzz", false); !strings.Contains(page, `<p class="empty">No articles match.</p>`) ||
		strings.Contains(page, `class="count"`) {
		t.Error(`no finds without "No articles match.", or with a count`)
	}
	rec := httptest.NewRecorder() // a NUL, which FTS5 can't take in a term, is refused, not an error page
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/search?q=synth%00museum", nil))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("a search with a NUL: %d, want 400", rec.Code)
	}
	if page := get(fmt.Sprintf("/search?q=synth&folder=%d", music.Int64), false); !strings.Contains(page,
		`<a class="icon on" href="/music" accesskey="s" title="Close search · ⌃⌥S" aria-label="Close search">`) {
		t.Error("the magnifier on a search in Music doesn't close it to Music, chosen")
	}
	if page := get("/search?q=synth", false); !strings.Contains(page, `<a class="icon on" href="/" accesskey="s"`) {
		t.Error("the magnifier on a search of all folders doesn't close it to All")
	}
	if page := get("/music", false); !strings.Contains(page, fmt.Sprintf(`href="/search?folder=%d&amp;back=%%2fmusic" accesskey="s"`, music.Int64)) {
		t.Error("the search icon in Music doesn't start on Music")
	}
	if page := get("/", false); !strings.Contains(page, `href="/search?back=%2f" accesskey="s"`) {
		t.Error("the search icon on All doesn't start on all folders")
	}

	var items []newItem
	for k := range pageSize + 5 {
		items = append(items, newItem{GUID: fmt.Sprint("p", k), Title: "Paged find", Link: fmt.Sprint("https://example.com/p", k),
			Published: int64(3000 + k)})
	}
	st.addItems(n, items)
	page = get("/search?q=paged", false)
	older := regexp.MustCompile(`href="(/search\?q=paged&amp;before=[0-9-]+)"`).FindStringSubmatch(page)
	if older == nil {
		t.Fatal("no Older link that keeps the words")
	}
	// Opened on a later page of News, the search closes back to it, whatever the folder, also from its own later pages.
	page = get("/search?q=paged&folder=0&back="+url.QueryEscape("/news?before=5-5"), false)
	if !strings.Contains(page, `<a class="icon on" href="/news?before=5-5"`) ||
		!strings.Contains(page, `<input type="hidden" name="back" value="/news?before=5-5">`) ||
		!strings.Contains(page, `back=%2Fnews%3Fbefore%3D5-5&amp;q=paged&amp;before=`) {
		t.Error("a search opened on a later page doesn't close to it, or its form or pager drops it")
	}
	if page := get("/search?q=synth&back=//example.com", false); !strings.Contains(page, `<a class="icon on" href="/" accesskey="s"`) {
		t.Error("a search closes to another site")
	}
	if page := get(html.UnescapeString(older[1]), false); strings.Count(page, ">Paged find<") != 5 ||
		!strings.Contains(page, fmt.Sprintf("%d–%d of %d", pageSize+1, pageSize+5, pageSize+5)) {
		t.Error("the second page of finds isn't the last 5")
	}
}

// TestMigrateSearch checks that a database from before the search gets its index, built from the items it has,
// and that one whose index lost a trigger gets it all anew, the index again in step with the items.
func TestMigrateSearch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(schema + `INSERT INTO feeds (title, url) VALUES ('Feed', 'https://example.com/feed');
		INSERT INTO items (feed_id, guid, title, link, summary, image, published) VALUES
		(1, 'a', 'Synthtopia', 'https://example.com/a', 'Modular gear', '', 1000)`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	found := func(st *store, q string) int {
		t.Helper()
		all, _, err := st.counts(scope{search: ftsQuery(q)}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return all
	}
	st, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if found(st, "modular") != 1 {
		t.Error("after the upgrade, the stored article isn't found")
	}
	if _, err := st.db.Exec(`DROP TRIGGER items_fts_insert`); err != nil {
		t.Fatal(err)
	}
	st.addItems(1, []newItem{{GUID: "b", Title: "Unindexed", Link: "https://example.com/b", Published: 2000}})
	st.close()
	if st, err = openStore(path); err != nil {
		t.Fatal(err)
	}
	defer st.close()
	if found(st, "unindexed") != 1 {
		t.Error("an article added while a trigger was missing isn't found after the index was rebuilt")
	}
	var n int
	st.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master
		WHERE name IN ('items_fts', 'items_fts_insert', 'items_fts_delete', 'items_fts_update')`).Scan(&n)
	if n != 4 {
		t.Errorf("%d of the index's 4 parts, want 4", n)
	}
}
