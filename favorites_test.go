package main

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// favoritesOf lists a store's favorites as "title|summary|read|favorite_at", by link.
func favoritesOf(t *testing.T, st *store) map[string]string {
	t.Helper()
	rows, err := st.db.Query(`SELECT link, title, summary, read, favorite_at FROM items WHERE favorite_at > 0`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]string{}
	for rows.Next() {
		var link, title, summary string
		var read bool
		var at int64
		if err := rows.Scan(&link, &title, &summary, &read, &at); err != nil {
			t.Fatal(err)
		}
		got[link] = fmt.Sprintf("%s|%s|%t|%d", title, summary, read, at)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

// exported is a store's favorites file.
func exported(t *testing.T, st *store) string {
	t.Helper()
	file, err := favoritesRSS(st, "https://courant.example/favorites")
	if err != nil {
		t.Fatal(err)
	}
	return string(file)
}

// read puts a favorites file into a store and returns "added, skipped for their feed, skipped for no address".
func read(t *testing.T, st *store, file string) string {
	t.Helper()
	added, noFeed, noLink, err := readFavorites(st, strings.NewReader(file), time.Unix(2_000_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprint(added, noFeed, noLink)
}

// TestFavoritesRoundTrip: an export put into another Courant with the same feeds gives the same export, favorites
// of one second and two feeds' items under one id included; a second import adds nothing; and an import only adds:
// a favorite stays as it is, an article that is here becomes one with the text it has, one that is gone comes back
// read, and one whose feed isn't here is skipped.
func TestFavoritesRoundTrip(t *testing.T) {
	a := newTestStore(t)
	news := mustFeed(t, a, mustFolder(t, a, "News"), "https://example.com/news")
	tech := mustFeed(t, a, sql.NullInt64{}, "https://example.com/tech")
	a.addItems(news, []newItem{
		{GUID: "n1", Title: `Tags like <div> & "quotes"`, Link: "https://example.com/n1",
			Summary: "AT&amp;T, as typed\tand <b>bold</b> <", Image: "https://example.com/n1.jpg?a=1&b=2", Published: 1_900_000_000},
		{GUID: "n2", Title: "Not a favorite", Link: "https://example.com/n2", Published: 1_900_000_100},
		{GUID: "same", Title: "News, same id", Link: "https://example.com/n3", Published: 1_900_000_300},
	})
	a.addItems(tech, []newItem{
		{GUID: "t1", Title: "Tech one", Link: "https://example.com/t1", Published: 1_900_000_200},
		{GUID: "same", Title: "Tech, same id", Link: "https://example.com/t3", Published: 1_900_000_300},
		{GUID: " spaced\tid ", Title: " A title with space around ", Link: "https://example.com/t4", Published: 1_900_000_400},
	})
	if _, err := a.db.Exec(`UPDATE items SET favorite_at = 1900001000 WHERE guid = 'n1';
		UPDATE items SET favorite_at = 1900002000 WHERE guid = 't1';
		UPDATE items SET favorite_at = 1900003000 WHERE guid = 'same';
		UPDATE items SET favorite_at = 1900000500 WHERE link = 'https://example.com/t4'`); err != nil { // two in one second
		t.Fatal(err)
	}
	first := exported(t, a)
	if order := []string{"News, same id", "Tech, same id", "Tech one", "Tags like", "with space around"}; !inOrder(first, order...) ||
		strings.Contains(first, "Not a favorite") {
		t.Errorf("the export isn't the five favorites, the newest first, one second's by their feed:\n%s", first)
	}
	for _, want := range []string{
		`<guid isPermaLink="false">sha256:` + fmt.Sprintf("%x", sha256.Sum256([]byte("https://example.com/news same"))) + `</guid>`,
		`<courant:guid>same</courant:guid>`,
		`<courant:guid> spaced&#x9;id </courant:guid>`,
		`<description>AT&amp;amp;amp;T, as typed&#x9;and &amp;lt;b&amp;gt;bold&amp;lt;/b&amp;gt; &amp;lt;</description>`, // as HTML
		`<title>Tags like &lt;div&gt; &amp; &#34;quotes&#34;</title>`,
	} {
		if !strings.Contains(first, want) {
			t.Errorf("the export lacks %s:\n%s", want, first)
		}
	}

	// Every item's guid is one of its own in the file, for a reader that trims them too: two feeds' items under one
	// id, and one feed's two ids that differ by a space at the end.
	if _, err := a.db.Exec(`INSERT INTO items (feed_id, guid, title, link, summary, image, published, read, favorite_at)
		VALUES (?1, 'key', 'K1', 'https://example.com/k1', '', '', 1, 1, 7), (?1, 'key ', 'K2', 'https://example.com/k2', '', '', 1, 1, 7)`,
		tech); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(`<guid isPermaLink="false">([^<]*)</guid>`).FindAllStringSubmatch(exported(t, a), -1) {
		if id := strings.TrimSpace(m[1]); seen[id] || !strings.HasPrefix(id, "sha256:") || len(id) != 71 {
			t.Errorf("guid %q: not a hash, or one another item has", m[1])
		} else {
			seen[id] = true
		}
	}
	if len(seen) != 7 {
		t.Errorf("%d guids in the export, want 7", len(seen))
	}
	if _, err := a.db.Exec(`DELETE FROM items WHERE guid IN ('key', 'key ')`); err != nil {
		t.Fatal(err)
	}

	// Another Courant with the news feed only, its n1 there but no favorite and reworded since.
	b := newTestStore(t)
	bNews := mustFeed(t, b, sql.NullInt64{}, "https://example.com/news")
	b.addItems(bNews, []newItem{{GUID: "n1", Title: "Reworded", Link: "https://example.com/n1", Published: 1_900_000_000}})
	if got := read(t, b, first); got != "2 3 0" {
		t.Fatalf("readFavorites = %s; want 2 added, 3 skipped (no tech feed here), 0", got)
	}
	if got := favoritesOf(t, b); len(got) != 2 || got["https://example.com/n1"] != "Reworded||false|1900001000" {
		t.Errorf("favorites = %v; want n1 with the text it had, unread as it was, a favorite since the file's time", got)
	}

	// With the tech feed too, the skipped ones come in, read; the one that is a favorite already stays as it is.
	mustFeed(t, b, sql.NullInt64{}, "https://example.com/tech")
	if _, err := b.db.Exec(`UPDATE items SET favorite_at = 5 WHERE guid = 'n1'`); err != nil {
		t.Fatal(err)
	}
	if got := read(t, b, first); got != "3 0 0" {
		t.Fatalf("a second import = %s; want 3 added, none skipped", got)
	}
	got := favoritesOf(t, b)
	if got["https://example.com/n1"] != "Reworded||false|5" || got["https://example.com/t1"] != "Tech one||true|1900002000" {
		t.Errorf("favorites = %v; want n1 untouched and t1 put back, read", got)
	}
	if got := read(t, b, first); got != "0 0 0" {
		t.Errorf("the same file once more: %s; want nothing added or skipped", got)
	}

	// Into an empty Courant with the same feeds, the file's items the other way around: the same export, byte for
	// byte, whatever order the favorites were stored in.
	c := newTestStore(t)
	mustFeed(t, c, sql.NullInt64{}, "https://example.com/tech")
	mustFeed(t, c, sql.NullInt64{}, "https://example.com/news")
	head, rest, _ := strings.Cut(first, "    <item>\n")
	items := strings.Split(strings.TrimSuffix(rest, "  </channel>\n</rss>\n"), "    <item>\n")
	reversed := head
	for _, it := range slices.Backward(items) {
		reversed += "    <item>\n" + it
	}
	if got := read(t, c, reversed+"  </channel>\n</rss>\n"); got != "5 0 0" {
		t.Fatalf("into an empty one = %s; want 5 added", got)
	}
	var spaced, around string // Courant's own id and title, as they stand
	if c.db.QueryRow(`SELECT guid, title FROM items WHERE link = 'https://example.com/t4'`).Scan(&spaced, &around); spaced != " spaced\tid " || around != " A title with space around " {
		t.Errorf("an id and a title with space around them came back as %q, %q", spaced, around)
	}
	if second := exported(t, c); first != second {
		t.Errorf("an export imported and exported again differs:\n%s\n---\n%s", first, second)
	}
	var n int
	if c.db.QueryRow(`SELECT count(*) FROM items_fts WHERE items_fts MATCH 'quotes'`).Scan(&n); n != 1 {
		t.Errorf("search finds %d of the imported articles by a word of its title, want 1", n)
	}

	// A file of the first 3.2 build, without courant:guid: its guid is the item's own, its summary as it stands.
	d := newTestStore(t)
	mustFeed(t, d, sql.NullInt64{}, "https://example.com/news")
	old := `<rss xmlns:courant="` + favNS + `"><channel><item><title>T</title><link>https://example.com/o</link>
<guid> o1 </guid><description>AT&amp;amp;T</description><source url="https://example.com/news">N</source>
<courant:favorite>Tue, 06 Jan 2026 08:00:00 +0000</courant:favorite></item></channel></rss>`
	if got := read(t, d, old); got != "1 0 0" {
		t.Fatalf("an older file = %s; want 1 added", got)
	}
	var guid, summary string
	if d.db.QueryRow(`SELECT guid, summary FROM items`).Scan(&guid, &summary); guid != " o1 " || summary != "AT&amp;T" {
		t.Errorf("an older file's item stored as %q, %q; want its id and its summary as they stand", guid, summary)
	}
}

// inOrder tells whether the parts stand in s, each after the one before.
func inOrder(s string, parts ...string) bool {
	at := 0
	for _, p := range parts {
		i := strings.Index(s[at:], p)
		if i < 0 {
			return false
		}
		at += i + len(p)
	}
	return true
}

// TestFavoritesFile: what isn't an RSS file is refused whole, as a bad file, as is one without a channel or with
// more after </rss>; an item without a feed or without an address to open, or with one that isn't http(s), is
// skipped and counted for what it lacks; another reader's file comes in as a feed's items do, its HTML to text and
// its dates never in the future; and a database that fails isn't the file's fault.
func TestFavoritesFile(t *testing.T) {
	now := time.Unix(2_000_000_000, 0)
	st := newTestStore(t)
	mustFeed(t, st, sql.NullInt64{}, "https://example.com/feed")
	const item = `<item><title>One</title><link>https://example.com/1</link><source url="https://example.com/feed">F</source></item>`
	for _, doc := range []string{
		`<opml version="2.0"><body><outline text="A" xmlUrl="https://example.com/feed"/></body></opml>`,
		`<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>One</title></entry></feed>`,
		`<rss><channel>` + item + `</channel></rss><rss/>`,
		`<rss><channel>` + item + `</channel></rss>text`,
		`<rss><channel>` + item,
		`<rss/>`,
		`<rss version="2.0"><item/></rss>`,
		`not XML`,
		``,
	} {
		added, noFeed, noLink, err := readFavorites(st, strings.NewReader(doc), now)
		if _, bad := errors.AsType[badFile](err); added+noFeed+noLink != 0 || !bad {
			t.Errorf("%.40q…: %d added, %d and %d skipped, %v; want none, and a bad file", doc, added, noFeed, noLink, err)
		}
	}
	if got := favoritesOf(t, st); len(got) != 0 {
		t.Fatalf("refused files left favorites: %v", got)
	}
	if got := read(t, st, `<rss><channel><title>None yet</title></channel></rss>`); got != "0 0 0" {
		t.Errorf("a channel without items = %s; want nothing, and no error", got)
	}

	doc := `<?xml version="1.0"?><rss version="2.0" xmlns:media="http://search.yahoo.com/mrss/" xmlns:atom="http://www.w3.org/2005/Atom">
<channel><title>Starred</title>
<item><title>A &lt;b&gt;bold&lt;/b&gt; title</title><media:title>Not this</media:title><link>https://example.com/a</link>
  <atom:link href="https://example.com/other"/><description>&lt;p&gt;Fish &amp;amp; chips&lt;/p&gt;</description>
  <pubDate>Tue, 18 May 2100 03:33:20 +0000</pubDate><media:content url="/a.jpg" medium="image"/>
  <source url=" https://example.com/feed ">F</source></item>
<item><title>No feed named</title><link>https://example.com/b</link></item>
<item><title>Its feed isn't here</title><link>https://example.com/c</link><source url="https://example.com/gone">G</source></item>
<item><title>No link</title><source url="https://example.com/feed">F</source></item>
<item><title>A script</title><link>javascript:alert(1)</link><source url="https://example.com/feed">F</source></item>
</channel></rss>
<!-- exported -->
`
	if got := read(t, st, doc); got != "1 2 2" {
		t.Fatalf("readFavorites = %s; want 1 added, 2 skipped for their feed, 2 for no address to open", got)
	}
	var title, summary, image, guid string
	var published, at int64
	if err := st.db.QueryRow(`SELECT title, summary, image, guid, published, favorite_at FROM items`).
		Scan(&title, &summary, &image, &guid, &published, &at); err != nil {
		t.Fatal(err)
	}
	if title != "A bold title" || summary != "Fish & chips" || image != "https://example.com/a.jpg" ||
		guid != "https://example.com/a" || published != now.Unix() || at != now.Unix() {
		t.Errorf("stored %q, %q, %q, %q, published %d, favorite at %d; want text, the image's whole address, the link as "+
			"its id, and both times now", title, summary, image, guid, published, at)
	}

	st.db.Close()
	_, _, _, err := readFavorites(st, strings.NewReader(`<rss><channel>`+item+`</channel></rss>`), now)
	if _, bad := errors.AsType[badFile](err); err == nil || bad {
		t.Errorf("with the database closed: %v; want an error that isn't the file's", err)
	}
}

// TestFavoritesPages: the Feeds page offers the export and the import below OPML, each control with a name of its
// own; both exports download as a file, neither typed as what it holds (download); an import comes back to its
// card, which says what it did; a file that can't be one, or is over the limit every import has, says so in red;
// and a failure of Courant's own is no remark on the file.
func TestFavoritesPages(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	st.addItems(fid, []newItem{{GUID: "a", Title: "Kept", Link: "https://example.com/a", Published: 1000}})
	if _, err := st.db.Exec(`UPDATE items SET favorite_at = 2000`); err != nil {
		t.Fatal(err)
	}
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	post := func(path, body, contentType string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	upload := func(field, file string) string {
		return "--b\r\nContent-Disposition: form-data; name=\"" + field + "\"; filename=\"f\"\r\n\r\n" + file + "\r\n--b--\r\n"
	}
	const form = "multipart/form-data; boundary=b"

	page := get("/feeds").Body.String()
	opml, favs := strings.Index(page, `id="opml"`), strings.Index(page, `id="favorites"`)
	if opml < 0 || favs < opml || !strings.Contains(page[favs:], `href="/favorites.rss" aria-label="Export favorites"`) ||
		!strings.Contains(page[favs:], `action="/favorites/import"`) ||
		!strings.Contains(page[favs:], `aria-label="Import favorites">Import<`) ||
		!strings.Contains(page[opml:favs], `aria-label="Export OPML">Export<`) ||
		!strings.Contains(page[opml:favs], `aria-label="Import OPML">Import<`) {
		t.Error("the Feeds page has no Favorites card below OPML, each with an Export and an Import of its own name")
	}
	rec := get("/favorites.rss")
	file := rec.Body.String()
	if ct, cd := rec.Header().Get("Content-Type"), rec.Header().Get("Content-Disposition"); rec.Code != http.StatusOK ||
		ct != "application/octet-stream" || !strings.HasPrefix(cd, `attachment; filename="courant-favorites-`) ||
		!strings.HasSuffix(cd, `.rss"`) || !strings.Contains(file, "<link>http://example.com/favorites</link>") ||
		!strings.Contains(file, `<source url="https://example.com/feed">`) {
		t.Errorf("the export: %d, %q, %q:\n%s", rec.Code, ct, cd, file)
	}
	if o := get("/feeds.opml"); o.Header().Get("Content-Type") != rec.Header().Get("Content-Type") ||
		o.Header().Get("Cache-Control") != rec.Header().Get("Cache-Control") ||
		!strings.HasPrefix(o.Header().Get("Content-Disposition"), `attachment; filename="courant-2`) ||
		!strings.Contains(o.Body.String(), `xmlUrl="https://example.com/feed"`) {
		t.Errorf("the OPML export doesn't download as the favorites do: %v", o.Header())
	}

	if _, err := st.db.Exec(`UPDATE items SET favorite_at = 0`); err != nil {
		t.Fatal(err)
	}
	more := strings.Replace(file, "</channel>",
		`<item><link>https://example.com/x</link><source url="https://example.com/gone">G</source></item>`+
			`<item><title>No link</title><source url="https://example.com/feed">F</source></item></channel>`, 1)
	rec = post("/favorites/import", upload("rss", more), form)
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || loc != "/feeds?msg=favorites&n=1&skipped=1&nolink=1#favorites" {
		t.Fatalf("an import: %d to %q", rec.Code, loc)
	}
	if got := favoritesOf(t, st); got["https://example.com/a"] != "Kept||false|2000" {
		t.Errorf("after the import, favorites = %v", got)
	}
	// What it did, in its own card: where the page comes back to, not at the top.
	const note = `<p class="note" role="status">`
	page = get(strings.TrimSuffix(loc, "#favorites")).Body.String()
	favs = strings.Index(page, `id="favorites"`)
	if want := note + "Imported 1 new favorite. 1 skipped: its feed isn&#39;t in Courant. 1 skipped: no address to open.</p>"; strings.Count(page, note) != 1 || !strings.Contains(page[favs:], want) {
		t.Errorf("the Favorites card doesn't say what the import did, there alone:\n%s", page[favs:])
	}
	page = get("/feeds?msg=imported&n=2").Body.String()
	opml, favs = strings.Index(page, `id="opml"`), strings.Index(page, `id="favorites"`)
	if strings.Count(page, note) != 1 || !strings.Contains(page[opml:favs], note+"Imported 2 new feeds.</p>") {
		t.Error("the OPML card doesn't say what its import did, there alone")
	}
	if page := get("/feeds?msg=renamed").Body.String(); strings.Index(page, note+"Folder renamed.") > strings.Index(page, `id="add"`) {
		t.Error("another note isn't at the top of the page")
	}
	for q, want := range map[string]string{
		"n=0&skipped=0&nolink=0":  "Imported 0 new favorites.",
		"n=12&skipped=3&nolink=0": "Imported 12 new favorites. 3 skipped: their feeds aren&#39;t in Courant.",
		"n=2&skipped=0&nolink=2":  "Imported 2 new favorites. 2 skipped: no address to open.",
	} {
		if page := get("/feeds?msg=favorites&" + q).Body.String(); !strings.Contains(page, note+want+`</p>`) {
			t.Errorf("?%s: no note %q", q, want)
		}
	}
	for _, q := range []string{"n=x&skipped=1&nolink=0", "n=1&skipped=1", "n=1&skipped=-1&nolink=0"} {
		if page := get("/feeds?msg=favorites&" + q).Body.String(); strings.Contains(page, `role="status"`) {
			t.Errorf("?%s: a note for counts that aren't numbers", q)
		}
	}

	// The same limit for either import, the file's own size: one of maxImport is read, one byte more isn't. And a
	// limit to what one file brings, however small: nothing of it comes in.
	const alert = `class="note err" role="alert">`
	const many = `<item><link>https://example.com/m</link><source url="https://example.com/feed"/></item>`
	manyFeeds := func(n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, `<outline text="F" xmlUrl="https://example.com/f%d"/>`, i)
		}
		return b.String()
	}
	for _, c := range []struct{ path, field, body, want string }{
		{"/favorites/import", "", "", "Choose an RSS file of favorites to import."},
		{"/feeds/import", "", "", "Choose an OPML file to import."},
		{"/favorites/import", "rss", "<opml></opml>", "That file isn&#39;t RSS: "},
		{"/favorites/import", "rss", "<rss/>", "That file isn&#39;t RSS: it has no channel."},
		{"/favorites/import", "rss", file + "<rss></rss>", "That file isn&#39;t RSS: there&#39;s more after &lt;/rss&gt;."},
		{"/feeds/import", "opml", "<opml></opml><opml/>", "That file isn&#39;t OPML: there&#39;s more after &lt;/opml&gt;."},
		{"/feeds/import", "opml", file, "That file isn&#39;t OPML: "},
		{"/favorites/import", "rss", strings.Repeat("x", maxImport), "That file isn&#39;t RSS: "},
		{"/feeds/import", "opml", strings.Repeat("x", maxImport), "That file isn&#39;t OPML: "},
		{"/favorites/import", "rss", strings.Repeat("x", maxImport+1), "That file is too large (over 2 MB)."},
		{"/feeds/import", "opml", strings.Repeat("x", maxImport+1), "That file is too large (over 2 MB)."},
		{"/favorites/import", "rss", strings.Repeat("x", 4*maxImport), "That file is too large (over 2 MB)."},
		{"/feeds/import", "opml", strings.Repeat("x", 4*maxImport), "That file is too large (over 2 MB)."},
		{"/favorites/import", "rss", "<rss><channel>" + strings.Repeat(many, maxFavorites+1) + "</channel></rss>",
			"That file has too many favorites for one import (over 2,000)."},
		{"/feeds/import", "opml", "<opml><body>" + manyFeeds(maxFeeds+1) + "</body></opml>",
			"That file has too many feeds for one import (over 1,000)."},
	} {
		body, ct := upload(c.field, c.body), form
		if c.field == "" {
			body, ct = "", ""
		}
		if page := post(c.path, body, ct).Body.String(); !strings.Contains(page, alert+c.want) {
			t.Errorf("%s with %.20q… (%d bytes): no note %q", c.path, c.body, len(c.body), c.want)
		}
	}

	if fs, _ := st.feedList(0, dayWindow); len(fs) != 1 {
		t.Errorf("a refused OPML file added feeds: %d now, want the 1 there was", len(fs))
	}
	if rec := post("/feeds/import", upload("opml", "<opml><body>"+manyFeeds(maxFeeds)+"</body></opml>"), form); rec.Header().Get("Location") != fmt.Sprintf("/feeds?msg=imported&n=%d#opml", maxFeeds) {
		t.Errorf("an OPML file of exactly the most feeds: %d to %q", rec.Code, rec.Header().Get("Location"))
	}

	// A database that fails: Courant's own error, not a file that "isn't RSS" or "isn't OPML".
	st.db.Close()
	for path, field := range map[string]string{"/favorites/import": "rss", "/feeds/import": "opml"} {
		doc := file
		if field == "opml" {
			doc = `<opml><body><outline text="A" xmlUrl="https://example.com/new"/></body></opml>`
		}
		if rec := post(path, upload(field, doc), form); rec.Code != http.StatusInternalServerError ||
			strings.Contains(rec.Body.String(), "That file isn") {
			t.Errorf("%s with the database closed: %d, %.200q", path, rec.Code, rec.Body.String())
		}
	}
}
