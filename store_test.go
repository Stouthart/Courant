package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mmcdole/gofeed"
)

func newTestStore(t *testing.T) *store {
	t.Helper()
	st, err := openStore(filepath.Join(t.TempDir(), "courant.db"))
	if err == nil { // every unread item counts, however old its date, as the tests' items are dated 1970
		err = st.moveUnreadWindow(math.MinInt64)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.close() })
	return st
}

func mustFolder(t *testing.T, st *store, name string) sql.NullInt64 {
	t.Helper()
	id, err := st.folderID(name)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func mustFeed(t *testing.T, st *store, folder sql.NullInt64, url string) int64 {
	t.Helper()
	id, _, err := st.addFeed(folder, "Feed "+url, url, "")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestFolders(t *testing.T) {
	st := newTestStore(t)
	tech := mustFolder(t, st, "Tech")
	if again := mustFolder(t, st, "tech"); again != tech {
		t.Errorf("tech and Tech are different folders: %v, %v", again, tech)
	}
	news := mustFolder(t, st, "News")
	if err := st.renameFolder(news.Int64, "TECH"); !isUnique(err) {
		t.Errorf("renaming to a taken name, case aside: %v, want a UNIQUE error", err)
	}
	if err := st.renameFolder(tech.Int64, "TECH"); err != nil {
		t.Errorf("recapitalizing a folder's own name: %v", err)
	}

	mustFeed(t, st, tech, "https://example.com/feed")
	if removed, err := st.removeFolder(tech.Int64); err != nil || removed {
		t.Errorf("removed a folder with a feed in it: %v, %v", removed, err)
	}
	if removed, err := st.removeFolder(news.Int64); err != nil || !removed {
		t.Errorf("couldn't remove an empty folder: %v, %v", removed, err)
	}
	if ok, _ := st.folderExists(news.Int64); ok {
		t.Error("a removed folder still exists")
	}
}

func TestAddItemsUpdatesImage(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, sql.NullInt64{}, "https://example.com/feed")
	item := newItem{GUID: "1", Title: "T", Link: "https://example.com/1", Image: "https://x/thumb.jpg", Published: 1000}
	st.addItems(fid, []newItem{item})
	image := func() string {
		cards, _ := st.articles(scope{}, math.MaxInt64, math.MaxInt64, 1)
		return cards[0].Image
	}
	item.Image = "https://x/large.jpg"
	if n, _ := st.addItems(fid, []newItem{item}); n != 0 || image() != "https://x/large.jpg" {
		t.Errorf("seen again with a better image: added %d, image %q", n, image())
	}
	item.Image = ""
	if st.addItems(fid, []newItem{item}); image() != "https://x/large.jpg" {
		t.Errorf("seen again without an image, the image became %q", image())
	}
}

func TestAddFeedTwice(t *testing.T) {
	st := newTestStore(t)
	id1, added1, _ := st.addFeed(sql.NullInt64{}, "A", "https://example.com/a", "")
	id2, added2, _ := st.addFeed(sql.NullInt64{}, "A again", "https://example.com/a", "")
	if !added1 || added2 || id1 != id2 {
		t.Errorf("adding a URL twice: %v %v %v %v", id1, added1, id2, added2)
	}
}

// TestPaging walks the pages as Older and Newer do, and checks the counts the pager shows.
func TestPaging(t *testing.T) {
	st := newTestStore(t)
	news := mustFolder(t, st, "News")
	fid := mustFeed(t, st, news, "https://example.com/feed")
	var items []newItem
	for i := range 10 {
		items = append(items, newItem{GUID: fmt.Sprint(i), Title: "T", Link: "https://example.com/" + fmt.Sprint(i),
			Published: int64(1000 + i%5)}) // pairs share a time, so the id breaks ties
	}
	if n, err := st.addItems(fid, items); n != 10 || err != nil {
		t.Fatalf("addItems = %d, %v", n, err)
	}
	if n, _ := st.addItems(fid, items); n != 0 {
		t.Errorf("the same items again added %d", n)
	}

	var seen []int64
	pub, id := int64(math.MaxInt64), int64(math.MaxInt64)
	for page := 0; ; page++ {
		cards, err := st.articles(scope{}, pub, id, 4)
		if err != nil {
			t.Fatal(err)
		}
		if len(cards) == 0 {
			break
		}
		if page > 0 {
			if n, _ := st.newerCount(scope{}, pub, id); n != len(seen) {
				t.Errorf("page %d: newerCount = %d, want %d", page, n, len(seen))
			}
			if cp, ci, _ := st.cursorAt(scope{}, len(seen)-1); cp != pub || ci != id {
				t.Errorf("page %d: cursorAt = %d-%d, want %d-%d", page, cp, ci, pub, id)
			}
		}
		for _, c := range cards {
			seen = append(seen, c.ID)
		}
		last := cards[len(cards)-1]
		pub, id = last.Published, last.ID
	}
	if len(seen) != 10 {
		t.Fatalf("paging saw %d items, want 10", len(seen))
	}

	// Mark as read goes up to the newest id the page knew of: an item that arrived later stays unread.
	if err := st.markFolderRead(news.Int64, 3); err != nil {
		t.Fatal(err)
	}
	if _, _, total, _ := st.folders(dayWindow); total != 7 {
		t.Errorf("Mark as read up to id 3 left %d unread, want 7", total)
	}
	maxID, _ := st.maxItemID()
	if err := st.markFolderRead(news.Int64, maxID); err != nil {
		t.Fatal(err)
	}
	if _, _, total, _ := st.folders(dayWindow); total != 0 {
		t.Errorf("after Mark as read, %d unread", total)
	}
}

func TestUpdateFeed(t *testing.T) {
	st := newTestStore(t)
	id := mustFeed(t, st, sql.NullInt64{}, "https://example.com/old")
	f, _ := st.getFeed(id)
	f.ETag, f.Errors, f.LastOK, f.Interval = `"abc"`, 2, 12345, 7200
	if _, err := st.saveFeed(f, 99999); err != nil {
		t.Fatal(err)
	}

	if err := st.updateFeed(id, "Renamed", "https://example.com/old", sql.NullInt64{}); err != nil {
		t.Fatal(err)
	}
	if g, _ := st.getFeed(id); g.ETag != `"abc"` || g.LastOK != 12345 || g.Title != "Renamed" {
		t.Errorf("a rename lost the feed's state: %+v", g)
	}
	if err := st.updateFeed(id, "Renamed", "https://example.com/new", sql.NullInt64{}); err != nil {
		t.Fatal(err)
	}
	if g, _ := st.getFeed(id); g.ETag != "" || g.LastOK != 0 || g.NextCheck != 0 || g.Errors != 0 || g.Interval != 3600 {
		t.Errorf("a new address kept the old state: %+v", g)
	}
	other := mustFeed(t, st, sql.NullInt64{}, "https://example.com/other")
	if err := st.updateFeed(other, "X", "https://example.com/new", sql.NullInt64{}); !isUnique(err) {
		t.Errorf("two feeds with one address: %v, want a UNIQUE error", err)
	}
}

func TestQuietClockAfterAddressEdit(t *testing.T) {
	st := newTestStore(t)
	id := mustFeed(t, st, sql.NullInt64{}, "https://example.com/old")
	old := time.Now().Add(-quietAfter - time.Hour).Unix()
	if _, err := st.db.Exec(`UPDATE feeds SET last_new = ?, last_ok = ? WHERE id = ?`,
		old, time.Now().Unix(), id); err != nil {
		t.Fatal(err)
	}
	if err := st.updateFeed(id, "Renamed", "https://example.com/old", sql.NullInt64{}); err != nil {
		t.Fatal(err)
	}
	rows, err := st.feedList(id, dayWindow)
	if err != nil || len(rows) != 1 || !rows[0].Quiet || rows[0].LastNew != old {
		t.Fatalf("a name change reset the quiet clock: %+v, %v", rows, err)
	}
	start := time.Now().Unix()
	if err := st.updateFeed(id, "Replaced", "https://example.com/new", sql.NullInt64{}); err != nil {
		t.Fatal(err)
	}
	fd, err := st.getFeed(id)
	if err != nil {
		t.Fatal(err)
	}
	fd.LastOK = time.Now().Unix()
	if _, err := st.saveFeed(fd, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	rows, err = st.feedList(id, dayWindow)
	if err != nil || len(rows) != 1 || rows[0].Quiet || rows[0].LastNew < start {
		t.Fatalf("the new address inherited the old quiet clock: %+v, %v", rows, err)
	}
	if totals, err := st.feedTotals(dayWindow); err != nil || totals.Quiet != 0 {
		t.Errorf("Settings still calls the new address quiet: %+v, %v", totals, err)
	}
}

// TestOPMLWhole: an OPML file with more after </opml> (a second document, the start of one, text, a second <?xml?>)
// is refused whole, not one of its feeds added; white space, comments and other processing instructions are fine.
func TestOPMLWhole(t *testing.T) {
	st := newTestStore(t)
	const doc = `<?xml version="1.0"?><opml version="2.0"><body><outline text="A" xmlUrl="https://example.com/feed"/></body></opml>`
	for _, more := range []string{`<opml/>`, `<opml`, `text`, `<?xml version="1.0"?>`} {
		if n, err := readOPML(st, strings.NewReader(doc+more), 0); n != 0 || err == nil {
			t.Errorf("with %q after it: %d added, %v; want none, and an error", more, n, err)
		}
	}
	if n, err := readOPML(st, strings.NewReader(doc+"\n<!-- exported -->\n<?app keep?>\n"), 0); n != 1 || err != nil {
		t.Errorf("with white space and a comment after it: %d added, %v; want its one feed, the first time", n, err)
	}
}

func TestOPMLRoundTrip(t *testing.T) {
	a := newTestStore(t)
	tech, news := mustFolder(t, a, "Tech"), mustFolder(t, a, "News")
	mustFeed(t, a, tech, "https://example.com/t1")
	mustFeed(t, a, tech, "https://example.com/t2")
	mustFeed(t, a, news, "https://example.com/n1")
	mustFeed(t, a, sql.NullInt64{}, "https://example.com/loose")
	var first bytes.Buffer
	if err := writeOPML(&first, a); err != nil {
		t.Fatal(err)
	}

	b := newTestStore(t)
	if n, err := readOPML(b, bytes.NewReader(first.Bytes()), 0); n != 4 || err != nil {
		t.Fatalf("readOPML = %d, %v", n, err)
	}
	var second bytes.Buffer
	if err := writeOPML(&second, b); err != nil {
		t.Fatal(err)
	}
	if first.String() != second.String() {
		t.Errorf("an export imported and exported again differs:\n%s\n---\n%s", first.String(), second.String())
	}
	if n, _ := readOPML(b, bytes.NewReader(first.Bytes()), 0); n != 0 {
		t.Errorf("importing the same file twice added %d feeds", n)
	}
	if _, err := a.db.Exec(`UPDATE feeds SET title = 'Same title' WHERE folder_id = ?`, tech); err != nil {
		t.Fatal(err)
	}
	first.Reset()
	if err := writeOPML(&first, a); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`UPDATE feeds SET errors = 1 WHERE url = 'https://example.com/t2'`); err != nil {
		t.Fatal(err)
	}
	second.Reset()
	if err := writeOPML(&second, a); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.Bytes(), second.Bytes()) {
		t.Error("a fetch failure changed the export despite no subscription changes")
	}

	c := newTestStore(t)
	odd := `<opml><body><outline text="X" xmlUrl="javascript:alert(1)"><outline text="Kept" xmlUrl="https://example.com/k" htmlUrl="javascript:x"/></outline></body></opml>`
	if n, err := readOPML(c, strings.NewReader(odd), 0); n != 1 || err != nil {
		t.Errorf("readOPML with a javascript: address = %d, %v; want 1, the child kept", n, err)
	}
	if fs, _ := c.feedList(0, dayWindow); len(fs) != 1 || fs[0].Site != "" {
		t.Errorf("imported feeds = %+v; want one, without the javascript: site", fs)
	}
	if _, err := readOPML(c, strings.NewReader(`<rss><channel><title>Not OPML</title></channel></rss>`), 0); err == nil {
		t.Error("a feed's XML was taken as an OPML file without feeds")
	}
}

// TestOwnConditions checks that a database from before a feed kept only what its own address gave loses its ETags
// and Last-Modified dates once, and that those kept after it stay at the next start.
func TestOwnConditions(t *testing.T) {
	st := newTestStore(t)
	id := mustFeed(t, st, sql.NullInt64{}, "https://example.com/feed")
	conditions := func() (string, string) {
		t.Helper()
		var etag, modified string
		if err := st.db.QueryRow(`SELECT etag, modified FROM feeds WHERE id = ?`, id).Scan(&etag, &modified); err != nil {
			t.Fatal(err)
		}
		return etag, modified
	}
	if _, err := st.db.Exec(`UPDATE feeds SET etag = '"elsewhere"', modified = 'Tue, 24 Nov 2026 10:00:00 GMT';
		PRAGMA user_version = 0`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(st.db); err != nil {
		t.Fatal(err)
	}
	if etag, modified := conditions(); etag != "" || modified != "" {
		t.Errorf("after the upgrade: %q, %q; want none", etag, modified)
	}
	if _, err := st.db.Exec(`UPDATE feeds SET etag = '"own"'`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(st.db); err != nil {
		t.Fatal(err)
	}
	if etag, _ := conditions(); etag != `"own"` {
		t.Errorf("at the next start: %q; want the feed's own kept", etag)
	}
}

func TestOPMLRollsBackOnWriteFailure(t *testing.T) {
	st := newTestStore(t)
	if _, err := st.db.Exec(`CREATE TRIGGER fail_feed BEFORE INSERT ON feeds WHEN NEW.url = 'https://example.com/bad'
		BEGIN SELECT RAISE(ABORT, 'fixture write failure'); END`); err != nil {
		t.Fatal(err)
	}
	opml := `<opml><body><outline text="Tech"><outline xmlUrl="https://example.com/ok"/>
		<outline xmlUrl="https://example.com/bad"/></outline></body></opml>`
	if n, err := readOPML(st, strings.NewReader(opml), 0); n != 0 || err == nil {
		t.Errorf("readOPML = %d, %v; want a write failure and no feeds added", n, err)
	}
	fs, err := st.folderList()
	if err != nil || len(fs) != 0 {
		t.Errorf("folders after failed import = %+v, %v; want none", fs, err)
	}
}

func TestOPMLDuplicateDoesNotCreateFolder(t *testing.T) {
	st := newTestStore(t)
	mustFeed(t, st, sql.NullInt64{}, "https://example.com/existing")
	opml := `<opml><body><outline text="Duplicate only"><outline xmlUrl="https://example.com/existing"/></outline>
		<outline text="New feeds"><outline xmlUrl="https://example.com/new"/></outline></body></opml>`
	if n, err := readOPML(st, strings.NewReader(opml), 0); n != 1 || err != nil {
		t.Fatalf("readOPML = %d, %v; want one new feed", n, err)
	}
	fs, err := st.folderList()
	if err != nil || len(fs) != 1 || fs[0].Name != "New feeds" {
		t.Fatalf("folders = %+v, %v; want only New feeds", fs, err)
	}
}

// TestBackups checks that a backup is skipped when nothing changed, that backups a few milliseconds apart don't
// overwrite each other, and that only the newest keepBackups stay: a file of another name in the folder, such as one
// saved from Feeds › Export, isn't one of them.
func TestBackups(t *testing.T) {
	st := newTestStore(t)
	b := &backups{st: st, dir: t.TempDir()}
	export := filepath.Join(b.dir, "courant-2026-12-01.opml")
	if err := os.WriteFile(export, []byte("<opml/>"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.save()
	b.save()
	if names, err := b.list(); err != nil || len(names) != 1 {
		t.Fatalf("the same list saved twice: %v, %v; want one file", names, err)
	} else if info, err := os.Stat(filepath.Join(b.dir, names[0])); err != nil {
		t.Fatal(err)
	} else if mode := info.Mode().Perm(); mode&0o077 != 0 {
		t.Errorf("backup permissions %o grant access to other users", mode)
	}
	for i := range keepBackups + 5 {
		mustFeed(t, st, sql.NullInt64{}, fmt.Sprintf("https://example.com/%d", i))
		time.Sleep(2 * time.Millisecond)
		b.save()
	}
	names, err := b.list()
	if err != nil || len(names) != keepBackups {
		t.Fatalf("after %d changes: %d backups, %v; want %d", keepBackups+5, len(names), err, keepBackups)
	}
	newest, _ := os.ReadFile(filepath.Join(b.dir, names[len(names)-1]))
	if n := strings.Count(string(newest), "xmlUrl="); n != keepBackups+5 {
		t.Errorf("the newest backup holds %d feeds, want %d", n, keepBackups+5)
	}
	if _, err := os.Stat(export); err != nil {
		t.Errorf("an export in the backups folder: %v; want it left alone", err)
	}
}

// TestReadStaysListed checks that an article you opened stays on the page, marked read, and leaves the unread count.
func TestReadStaysListed(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, sql.NullInt64{}, "https://example.com/feed")
	st.addItems(fid, []newItem{
		{GUID: "1", Title: "Old", Link: "https://example.com/1", Published: 1000},
		{GUID: "2", Title: "New", Link: "https://example.com/2", Published: 2000},
	})
	cards, _ := st.articles(scope{}, math.MaxInt64, math.MaxInt64, 10)
	if _, err := st.markRead(cards[1].ID); err != nil {
		t.Fatal(err)
	}
	cards, _ = st.articles(scope{}, math.MaxInt64, math.MaxInt64, 10)
	if len(cards) != 2 || cards[0].Read || !cards[1].Read {
		t.Errorf("after opening the older one: %+v", cards)
	}
	if all, unread := pageCounts(t, st, scope{}); all != 2 || unread != 1 {
		t.Errorf("counts = %d, %d unread, want 2, 1", all, unread)
	}
}

// TestInAll checks a folder left out of All: gone from All's articles, counts and Mark all read, there on its own
// page, and toggled from the Feeds page.
func TestInAll(t *testing.T) {
	st := newTestStore(t)
	music, news := mustFolder(t, st, "Music"), mustFolder(t, st, "News")
	m, n := mustFeed(t, st, music, "https://example.com/m"), mustFeed(t, st, news, "https://example.com/n")
	st.addItems(m, []newItem{{GUID: "m", Title: "M", Link: "https://example.com/m1", Published: 1000}})
	st.addItems(n, []newItem{{GUID: "n", Title: "N", Link: "https://example.com/n1", Published: 2000}})

	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	post := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/folders/%d/all", music.Int64), strings.NewReader("in=0"))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, post)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("hiding Music: %d", rec.Code)
	}

	if cards, _ := st.articles(scope{}, math.MaxInt64, math.MaxInt64, 10); len(cards) != 1 || cards[0].Title != "N" {
		t.Errorf("All shows %+v, want News's article only", cards)
	}
	if all, unread := pageCounts(t, st, scope{}); all != 1 || unread != 1 {
		t.Errorf("All counts %d, %d unread; want 1, 1", all, unread)
	}
	if _, _, total, _ := st.folders(dayWindow); total != 1 {
		t.Errorf("the All chip counts %d, want 1", total)
	}
	if all, _ := pageCounts(t, st, scope{folder: music.Int64}); all != 1 {
		t.Errorf("Music's own page has %d articles, want 1", all)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/feeds", nil))
	if body := rec.Body.String(); !strings.Contains(body, "not in All") || !strings.Contains(body, "Show in All") {
		t.Error("the Feeds page doesn't show Music as left out of All")
	}
}

// TestMigrateInAll opens a database made before folders had in_all: the column is added, every folder in All.
func TestMigrateInAll(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	before := strings.Replace(schema, "UNIQUE,\n  in_all INTEGER NOT NULL DEFAULT 1 -- 0: its articles are left out of All", "UNIQUE", 1)
	before = strings.Replace(before, favoriteLine, "", 1)
	if strings.Contains(before, "in_all") || strings.Contains(before, "favorite_at") {
		t.Fatal("the schema's in_all or favorite_at line changed; update this test")
	}
	if _, err := old.Exec(before + `INSERT INTO folders (name) VALUES ('Music');
		INSERT INTO feeds (folder_id, title, url) VALUES (1, 'Synthtopia', 'https://example.com/feed')`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	st, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	if fs, err := st.folderList(); err != nil || len(fs) != 1 || !fs[0].InAll {
		t.Errorf("after the upgrade: %+v, %v", fs, err)
	}
	if _, err := st.articles(scope{favorites: true}, math.MaxInt64, math.MaxInt64, 10); err != nil {
		t.Errorf("after the upgrade, items have no favorite_at: %v", err)
	}
}

// favoriteLine is the schema's favorite_at column, which the upgrade tests take out or put back as saved_at.
const favoriteLine = "  favorite_at INTEGER NOT NULL DEFAULT 0, -- unix time it was made a favorite; 0 for not\n"

// TestMigrateFavorites opens a database from when the favorites were called Read later: saved_at becomes
// favorite_at with what it held, and its index items_saved becomes items_favorite.
func TestMigrateFavorites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	before := strings.Replace(schema, favoriteLine, "  saved_at     INTEGER NOT NULL DEFAULT 0,\n", 1)
	if !strings.Contains(before, "saved_at") {
		t.Fatal("the schema's favorite_at line changed; update this test")
	}
	if _, err := old.Exec(before + `CREATE INDEX items_saved ON items (saved_at) WHERE saved_at > 0;
		INSERT INTO feeds (title, url) VALUES ('Synthtopia', 'https://example.com/feed');
		INSERT INTO items (feed_id, guid, title, link, summary, image, published, saved_at)
		VALUES (1, 'a', 'Kept', 'https://example.com/a', '', '', 1000, 123),
		       (1, 'b', 'Not', 'https://example.com/b', '', '', 2000, 0)`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	st, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	var cols, idx string
	if err := st.db.QueryRow(`SELECT
		(SELECT group_concat(name) FROM pragma_table_info('items') WHERE name IN ('saved_at', 'favorite_at')),
		(SELECT group_concat(name) FROM sqlite_master WHERE name IN ('items_saved', 'items_favorite'))`).
		Scan(&cols, &idx); err != nil {
		t.Fatal(err)
	}
	if cols != "favorite_at" || idx != "items_favorite" {
		t.Errorf("after the upgrade: columns %q, indexes %q; want favorite_at, items_favorite", cols, idx)
	}
	var at int64
	if err := st.db.QueryRow(`SELECT favorite_at FROM items WHERE guid = 'a'`).Scan(&at); err != nil || at != 123 {
		t.Errorf("the saved article's time: %d, %v; want 123", at, err)
	}
	if cards, err := st.articles(scope{favorites: true}, math.MaxInt64, math.MaxInt64, 10); err != nil ||
		len(cards) != 1 || cards[0].Title != "Kept" || !cards[0].Favorite {
		t.Errorf("the favorites after the upgrade: %+v, %v; want Kept", cards, err)
	}
}

// TestMigrateBritishFavorites opens a database from before the US spelling: favourite_at becomes favorite_at with
// what it held, and items_favourite items_favorite. One with both columns, as an older Courant started on an upgraded
// database leaves it, keeps favorite_at's and the favorites made in favourite_at meanwhile.
func TestMigrateBritishFavorites(t *testing.T) {
	british := "  favourite_at INTEGER NOT NULL DEFAULT 0,\n"
	for name, c := range map[string]struct {
		column, setup string // the items table's favorite column, and what the older Courant added
		want          map[string]int64
	}{
		"renamed": {british, `CREATE INDEX items_favourite ON items (favourite_at) WHERE favourite_at > 0;
			INSERT INTO items (feed_id, guid, title, link, summary, image, published, favourite_at)
			VALUES (1, 'a', 'Kept', 'https://example.com/a', '', '', 1000, 123),
			       (1, 'b', 'Not', 'https://example.com/b', '', '', 2000, 0)`,
			map[string]int64{"a": 123, "b": 0}},
		"both": {favoriteLine, `ALTER TABLE items ADD COLUMN favourite_at INTEGER NOT NULL DEFAULT 0;
			CREATE INDEX items_favourite ON items (favourite_at) WHERE favourite_at > 0;
			INSERT INTO items (feed_id, guid, title, link, summary, image, published, favorite_at, favourite_at)
			VALUES (1, 'a', 'Kept', 'https://example.com/a', '', '', 1000, 123, 0),
			       (1, 'b', 'Since', 'https://example.com/b', '', '', 2000, 0, 456),
			       (1, 'c', 'Not', 'https://example.com/c', '', '', 3000, 0, 0)`,
			map[string]int64{"a": 123, "b": 456, "c": 0}},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "old.db")
			old, err := sql.Open("sqlite", "file:"+path)
			if err != nil {
				t.Fatal(err)
			}
			before := strings.Replace(schema, favoriteLine, c.column, 1)
			if !strings.Contains(before, c.column) {
				t.Fatal("the schema's favorite_at line changed; update this test")
			}
			if _, err := old.Exec(before + `INSERT INTO feeds (title, url) VALUES ('Synthtopia', 'https://example.com/feed');` +
				c.setup); err != nil {
				t.Fatal(err)
			}
			old.Close()
			st, err := openStore(path)
			if err != nil {
				t.Fatal(err)
			}
			defer st.close()
			var cols, idx string
			if err := st.db.QueryRow(`SELECT
				(SELECT group_concat(name) FROM pragma_table_info('items') WHERE name LIKE 'favo%'),
				(SELECT group_concat(name) FROM sqlite_master WHERE name LIKE 'items_favo%')`).Scan(&cols, &idx); err != nil {
				t.Fatal(err)
			}
			if cols != "favorite_at" || idx != "items_favorite" {
				t.Errorf("after the upgrade: columns %q, indexes %q; want favorite_at, items_favorite", cols, idx)
			}
			for guid, want := range c.want {
				var at int64
				if err := st.db.QueryRow(`SELECT favorite_at FROM items WHERE guid = ?`, guid).Scan(&at); err != nil ||
					at != want {
					t.Errorf("%s's favorite_at: %d, %v; want %d", guid, at, err, want)
				}
			}
		})
	}
}

// TestFolderGoesWithLastFeed checks that a folder goes when its last feed is removed or moved out, and that one left
// empty before that goes when the database opens.
func TestFolderGoesWithLastFeed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "courant.db")
	st, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	music, linux, news := mustFolder(t, st, "Music"), mustFolder(t, st, "Linux"), mustFolder(t, st, "News")
	a, b := mustFeed(t, st, music, "https://example.com/a"), mustFeed(t, st, music, "https://example.com/b")
	c := mustFeed(t, st, linux, "https://example.com/c")
	exists := func(f sql.NullInt64) bool { ok, _ := st.folderExists(f.Int64); return ok }

	if _, err := st.removeFeed(a); err != nil || !exists(music) {
		t.Errorf("Music went with a feed still in it: %v", err)
	}
	if _, err := st.removeFeed(b); err != nil || exists(music) {
		t.Errorf("Music stayed after its last feed: %v", err)
	}
	if err := st.updateFeed(c, "C", "https://example.com/c", news); err != nil || exists(linux) || !exists(news) {
		t.Errorf("moving Linux's last feed to News: %v; Linux there %v, News there %v", err, exists(linux), exists(news))
	}
	if err := st.updateFeed(c, "C renamed", "https://example.com/c", news); err != nil || !exists(news) {
		t.Errorf("renaming a feed in place removed its folder: %v", err)
	}

	empty := mustFolder(t, st, "Empty")
	st.close()
	if st, err = openStore(path); err != nil {
		t.Fatal(err)
	}
	defer st.close()
	if ok, _ := st.folderExists(empty.Int64); ok {
		t.Error("a folder left empty earlier is still there after opening")
	}
}

// TestDuplicateLinks checks a feed that gives one article several guids (BBC's …#2, …#8): one card, with the newest
// title, keeping its read state.
func TestDuplicateLinks(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, sql.NullInt64{}, "https://example.com/feed")
	link := "https://example.com/a?at_medium=RSS"
	n, err := st.addItems(fid, []newItem{
		{GUID: "a#2", Title: "Old", Link: link, Published: 1000},
		{GUID: "a#8", Title: "Old", Link: link, Published: 1000}, // twice in one fetch
	})
	if err != nil || n != 1 {
		t.Fatalf("the first fetch added %d, %v; want 1", n, err)
	}
	cards, _ := st.articles(scope{}, math.MaxInt64, math.MaxInt64, 10)
	if _, err := st.markRead(cards[0].ID); err != nil {
		t.Fatal(err)
	}
	if n, err := st.addItems(fid, []newItem{{GUID: "a#5", Title: "New", Link: link, Published: 1000}}); err != nil || n != 0 {
		t.Fatalf("seen again under another guid: added %d, %v", n, err)
	}
	if cards, _ = st.articles(scope{}, math.MaxInt64, math.MaxInt64, 10); len(cards) != 1 || cards[0].Title != "New" ||
		!cards[0].Read {
		t.Errorf("after the new guid: %+v, want one read card titled New", cards)
	}
	if !st.hasItem(fid, "a#9", link) {
		t.Error("hasItem misses an article stored under another guid")
	}
}

// TestMigrateDuplicates opens a database holding copies stored before one link meant one article: the oldest stays,
// read if any copy was.
func TestMigrateDuplicates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "courant.db")
	st, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	fid := mustFeed(t, st, sql.NullInt64{}, "https://example.com/feed")
	if _, err := st.db.Exec(`DROP INDEX items_feed_link`); err != nil { // as a database made before it
		t.Fatal(err)
	}
	for i, guid := range []string{"a#1", "a#2", "a#3"} {
		if _, err := st.db.Exec(`INSERT INTO items (feed_id, guid, title, link, summary, image, published, read,
			favorite_at) VALUES (?, ?, 'T', 'https://example.com/a', '', '', 1000, ?, ?)`, fid, guid, i == 1, i*100); err != nil {
			t.Fatal(err)
		}
	}
	st.close()
	if st, err = openStore(path); err != nil {
		t.Fatal(err)
	}
	defer st.close()
	var n, read int
	var guid string
	if err := st.db.QueryRow(`SELECT COUNT(*), MAX(read), MIN(guid) FROM items`).Scan(&n, &read, &guid); err != nil ||
		n != 1 || read != 1 || guid != "a#1" {
		t.Errorf("after opening: %d items, read %d, guid %s, %v; want 1, 1, a#1", n, read, guid, err)
	}
	// The copy that stays (a#1) keeps the favorite one of the others was (a#3 at 200), so the 30 days pass it by.
	var at int64
	if err := st.db.QueryRow(`SELECT favorite_at FROM items`).Scan(&at); err != nil || at != 200 {
		t.Errorf("the favorite of a copy that went: %d, %v; want 200", at, err)
	}
	if err := st.prune(2000); err != nil {
		t.Fatal(err)
	}
	if cards, err := st.articles(scope{favorites: true}, math.MaxInt64, math.MaxInt64, 10); err != nil || len(cards) != 1 {
		t.Errorf("after pruning, the favorites are %+v, %v; want the one", cards, err)
	}
}

// pageCounts counts a scope as its article page does: folders, in the scope's window, then counts.
func pageCounts(t *testing.T, st *store, sc scope) (all, unread int) {
	t.Helper()
	fs, ns, _, err := st.folders(sc.window)
	if err == nil {
		all, unread, err = st.counts(sc, fs, ns)
	}
	if err != nil {
		t.Fatal(err)
	}
	return all, unread
}

// TestScopes checks every kind of page against plain SQL over the same items: the feeds' own counts, the counts
// summed from them, the chips, the articles in their order, and where a page sits; first as the items arrive, then
// after each kind of change. News is left out of All; one feed has no folder; some articles are read, some
// favorites, one is both.
func TestScopes(t *testing.T) {
	st := newTestStore(t)
	music, news := mustFolder(t, st, "Music"), mustFolder(t, st, "News")
	if err := st.setInAll(news.Int64, false); err != nil {
		t.Fatal(err)
	}
	m1, m2 := mustFeed(t, st, music, "https://example.com/m1"), mustFeed(t, st, music, "https://example.com/m2")
	n1, loose := mustFeed(t, st, news, "https://example.com/n1"), mustFeed(t, st, sql.NullInt64{}, "https://example.com/x")
	gone := mustFeed(t, st, news, "https://example.com/gone") // removed at the end
	add := func(k int, fid int64, read bool, title string) {
		link := fmt.Sprintf("https://example.com/a%d", k)
		// Some share a published time, so the order falls back on the id, as the cursor does.
		item := newItem{GUID: link, Title: title, Link: link, Published: int64(1000 + k/2*10), Read: read}
		if _, err := st.addItems(fid, []newItem{item}); err != nil {
			t.Fatal(err)
		}
	}
	for k, fid := range []int64{m1, m1, m1, m2, n1, n1, loose, m2, n1, m1, loose, m1, gone, gone} {
		add(k, fid, k%3 == 0, "first")
	}
	if _, err := st.db.Exec(`UPDATE items SET favorite_at = 1 WHERE id % 4 = 1`); err != nil {
		t.Fatal(err)
	}
	inAll := `(SELECT COALESCE(fe.folder_id, 0) <> ? FROM feeds fe WHERE fe.id = feed_id)`
	// Kept: read ones in Music (1, 4), in no folder (7) and in News, out of All (13); an unread one (2), listed once;
	// one that doesn't exist (99).
	kept, orKept := []int64{1, 2, 4, 7, 13, 99}, ` AND (read = 0 OR id IN (1, 2, 4, 7, 13, 99))`
	scopes := []struct {
		name  string
		sc    scope
		where string
		args  []any
	}{
		{"All", scope{}, inAll, []any{news.Int64}},
		{"Music", scope{folder: music.Int64}, `feed_id IN (?, ?)`, []any{m1, m2}},
		{"News", scope{folder: news.Int64}, `feed_id IN (?, ?)`, []any{n1, gone}},
		{"a feed", scope{folder: music.Int64, feed: m2}, `feed_id = ?`, []any{m2}},
		{"no folder", scope{feed: loose}, `feed_id = ?`, []any{loose}},
		{"Favorites", scope{favorites: true}, `favorite_at > 0`, nil},
		// A device that hides read articles: the same pages with the read ones left out.
		{"All unread", scope{unread: true}, inAll + ` AND read = 0`, []any{news.Int64}},
		{"Music unread", scope{folder: music.Int64, unread: true}, `feed_id IN (?, ?) AND read = 0`, []any{m1, m2}},
		{"a feed unread", scope{folder: music.Int64, feed: m2, unread: true}, `feed_id = ? AND read = 0`, []any{m2}},
		// And the read ones it keeps after they were opened from the page, those in the page, besides the unread ones.
		{"All unread, kept", scope{unread: true, kept: kept}, inAll + orKept, []any{news.Int64}},
		{"Music unread, kept", scope{folder: music.Int64, unread: true, kept: kept}, `feed_id IN (?, ?)` + orKept,
			[]any{m1, m2}},
		{"News unread, kept", scope{folder: news.Int64, unread: true, kept: kept}, `feed_id IN (?, ?)` + orKept,
			[]any{n1, gone}},
		{"a feed unread, kept", scope{folder: music.Int64, feed: m2, unread: true, kept: kept}, `feed_id = ?` + orKept,
			[]any{m2}},
		{"no folder unread, kept", scope{feed: loose, unread: true, kept: kept}, `feed_id = ?` + orKept, []any{loose}},
	}
	check := func(stage string) {
		t.Helper()
		var off int
		st.db.QueryRow(`SELECT COUNT(*) FROM feeds f WHERE total <> (SELECT COUNT(*) FROM items WHERE feed_id = f.id)
			OR unread <> (SELECT COUNT(*) FROM items WHERE feed_id = f.id AND read = 0
				AND published > (SELECT at FROM unread_since))`).Scan(&off)
		if off > 0 {
			t.Errorf("%s: the own counts of %d feeds are off", stage, off)
		}
		fs, ns, allUnread, err := st.folders(dayWindow)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range scopes {
			var all, unread int
			st.db.QueryRow(`SELECT COUNT(*), SUM(read = 0) FROM items WHERE `+x.where, x.args...).Scan(&all, &unread)
			if a, u, err := st.counts(x.sc, fs, ns); err != nil || a != all || u != unread {
				t.Errorf("%s, %s counts %d, %d unread, %v; want %d, %d", stage, x.name, a, u, err, all, unread)
			}
			if x.name == "All" && allUnread != unread {
				t.Errorf("%s: the All chip counts %d, want %d", stage, allUnread, unread)
			}
			var want []int64
			rows, err := st.db.Query(`SELECT id FROM items WHERE `+x.where+` ORDER BY published DESC, id DESC`, x.args...)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var id int64
				rows.Scan(&id)
				want = append(want, id)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			rows.Close()
			var got []int64 // two at a time, to page through them as the pager does
			for pub, id := int64(math.MaxInt64), int64(math.MaxInt64); ; {
				cards, err := st.articles(x.sc, pub, id, 2)
				if err != nil {
					t.Fatalf("%s, %s: %v", stage, x.name, err)
				}
				if len(cards) == 0 {
					break
				}
				for _, c := range cards {
					got = append(got, c.ID)
				}
				if len(got) > len(want) { // a page that repeats one would go on for good
					break
				}
				last := cards[len(cards)-1]
				pub, id = last.Published, last.ID
				if n, err := st.newerCount(x.sc, pub, id); err != nil || n != len(got) {
					t.Errorf("%s, %s: newerCount at %d is %d, %v; want %d", stage, x.name, len(got), n, err, len(got))
				}
				if p, i, err := st.cursorAt(x.sc, len(got)-1); err != nil || p != pub || i != id {
					t.Errorf("%s, %s: cursorAt %d is %d-%d, %v; want %d-%d", stage, x.name, len(got)-1, p, i, err, pub, id)
				}
			}
			if fmt.Sprint(got) != fmt.Sprint(want) || len(want) == 0 && stage == "as they arrive" {
				t.Errorf("%s, %s lists %v, want %v", stage, x.name, got, want)
			}
		}
		for _, f := range fs {
			var unread int
			st.db.QueryRow(`SELECT COUNT(*) FROM items WHERE read = 0 AND feed_id IN (SELECT id FROM feeds WHERE folder_id = ?)`,
				f.ID).Scan(&unread)
			if f.Unread != unread {
				t.Errorf("%s: the %s chip counts %d, want %d", stage, f.Name, f.Unread, unread)
			}
		}
	}
	check("as they arrive")
	cards, _ := st.articles(scope{folder: music.Int64}, math.MaxInt64, math.MaxInt64, 1)
	for range 2 { // the second time it's read already
		if _, err := st.markRead(cards[0].ID); err != nil {
			t.Fatal(err)
		}
	}
	check("one opened, twice")
	if err := st.markFolderRead(news.Int64, 9); err != nil {
		t.Fatal(err)
	}
	check("News read up to id 9")
	if err := st.prune(1020); err != nil {
		t.Fatal(err)
	}
	check("pruned")
	add(11, m1, false, "seen again") // stored already: only its title changes
	add(20, m2, false, "new")
	check("one new, one seen again")
	if _, err := st.removeFeed(gone); err != nil {
		t.Fatal(err)
	}
	check("a feed removed")
}

// TestQueryPlans checks that each kind of page reads the index it was written for, as SQLite would otherwise walk
// every article for a small feed, a small folder or the favorites, and count them all from the table.
func TestQueryPlans(t *testing.T) {
	st := newTestStore(t)
	plan := func(q string, args ...any) string {
		rows, err := st.ro.Query(`EXPLAIN QUERY PLAN `+q, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var steps []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			rows.Scan(&id, &parent, &unused, &detail)
			steps = append(steps, detail)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return strings.Join(steps, "; ")
	}
	for _, x := range []struct {
		name string
		sc   scope
		want string
	}{
		{"All", scope{}, "INDEX items_newest"},
		{"a folder", scope{folder: 1}, "INDEX items_feed_newest (feed_id=? AND published<?)"},
		{"a feed", scope{feed: 1}, "INDEX items_feed_newest (feed_id=? AND published<?)"},
		{"Favorites", scope{favorites: true}, "INDEX items_favorite"},
		{"a search", scope{search: `"synth"*`}, "SCAN items_fts VIRTUAL TABLE INDEX"},
		{"a search with many finds", scope{search: `"synth"*`, walk: true}, "INDEX items_newest"},
		{"All, unread only", scope{unread: true}, "INDEX items_unread_newest"},
		{"a folder, unread only", scope{folder: 1, unread: true},
			"INDEX items_feed_unread_newest (feed_id=? AND published>? AND published<?)"},
		{"a feed, unread only", scope{feed: 1, unread: true},
			"INDEX items_feed_unread_newest (feed_id=? AND published>? AND published<?)"},
	} {
		q, id := articlesQuery(x.sc)
		if p := plan(q, id, 1, 1, 61); !strings.Contains(p, x.want) {
			t.Errorf("%s reads %q, want %s", x.name, p, x.want)
		}
	}
	// With read ones kept: the unread ones read exactly as without them, merged in order with the kept ones, taken
	// by their ids.
	for _, x := range []struct {
		name string
		sc   scope
	}{
		{"All", scope{unread: true}},
		{"a folder", scope{folder: 1, unread: true}},
		{"a feed", scope{feed: 1, unread: true}},
	} {
		q, id := articlesQuery(x.sc)
		unread := plan(q, id, 1, 1, 61)
		x.sc.kept = []int64{1, 2}
		q, id = articlesQuery(x.sc)
		p := plan(q, id, 1, 1, 61)
		left, right, _ := strings.Cut(p, "; RIGHT; ")
		if left != "MERGE (UNION ALL); LEFT; "+unread || !strings.Contains(right, "SEARCH i USING INTEGER PRIMARY KEY") ||
			strings.Contains(right, "SCAN i") || strings.Contains(right, "INDEX items") {
			t.Errorf("%s, unread and kept, reads %q; want %q merged with the kept ones by id", x.name, p, unread)
		}
	}
	if p := plan(feedCountsQuery(dayWindow)); p != "SCAN feeds" {
		t.Errorf("the feeds' counts read %q, want the feeds alone", p)
	}
}

// TestMigrateCounts opens a database from before the feeds kept their own counts: the columns, the triggers and the
// counts come at once, and the triggers keep them from then on.
func TestMigrateCounts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	before := strings.Replace(schema, "  last_ok    INTEGER NOT NULL DEFAULT 0,    -- unix time\n"+
		"  total      INTEGER NOT NULL DEFAULT 0,    -- its items, and\n"+
		"  unread     INTEGER NOT NULL DEFAULT 0,    -- its unread ones in the day's window (unread_since),\n"+
		"  unread7    INTEGER NOT NULL DEFAULT 0,    -- in the week's, and\n"+
		"  unread30   INTEGER NOT NULL DEFAULT 0,    -- in the month's (windows): all four kept by countTriggers\n"+
		"  last_new   INTEGER NOT NULL DEFAULT 0     -- unix time of the last check that added an article, or of the feed's start\n",
		"  last_ok    INTEGER NOT NULL DEFAULT 0\n", 1)
	if strings.Contains(before, "total      INTEGER") {
		t.Fatal("the schema's total and unread lines changed; update this test")
	}
	if _, err := old.Exec(before + `INSERT INTO feeds (title, url) VALUES ('A', 'https://example.com/a'), ('B', 'https://example.com/b');
		INSERT INTO items (feed_id, guid, title, link, summary, image, published, read) VALUES
		(1, 'a1', '', 'https://example.com/a1', '', '', 1000, 0), (1, 'a2', '', 'https://example.com/a2', '', '', 1001, 1),
		(2, 'b1', '', 'https://example.com/b1', '', '', 1002, 0)`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	st, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	if err := st.moveUnreadWindow(math.MinInt64); err != nil { // its items are dated 1970: counted from the start
		t.Fatal(err)
	}
	counts := func() string {
		var c string
		st.db.QueryRow(`SELECT group_concat(id || ':' || total || '/' || unread, ' ') FROM feeds`).Scan(&c)
		return c
	}
	if c := counts(); c != "1:2/1 2:1/1" {
		t.Errorf("after the upgrade: %s, want 1:2/1 2:1/1", c)
	}
	st.addItems(2, []newItem{{GUID: "b2", Title: "B2", Link: "https://example.com/b2", Published: 1003}})
	st.markRead(1)
	if c := counts(); c != "1:2/0 2:2/2" {
		t.Errorf("after one new and one read: %s, want 1:2/0 2:2/2", c)
	}
}

// TestMigrateTriggerForm opens a database whose triggers read the window's start once for each window, as the first
// build of 5.3 had them: they make way for the ones that read it once, and the counts are made anew; opened again,
// it's left as it is.
func TestMigrateTriggerForm(t *testing.T) {
	path := filepath.Join(t.TempDir(), "courant.db")
	st, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	first := func(item, sign string) string {
		set := `total = total ` + sign + ` 1`
		for i := range windows {
			wi := window(i)
			set += `, ` + wi.col() + ` = ` + wi.col() + ` ` + sign + ` (` + item + `.read = 0 AND ` + item +
				`.published > ` + wi.since() + `)`
		}
		return `UPDATE feeds SET ` + set + ` WHERE id = ` + item + `.feed_id;`
	}
	if _, err := st.db.Exec(`DROP TRIGGER feed_counts_insert; DROP TRIGGER feed_counts_delete;
		DROP TRIGGER feed_counts_update;
		CREATE TRIGGER feed_counts_insert AFTER INSERT ON items BEGIN ` + first("NEW", "+") + ` END;
		CREATE TRIGGER feed_counts_delete AFTER DELETE ON items BEGIN ` + first("OLD", "-") + ` END;
		CREATE TRIGGER feed_counts_update AFTER UPDATE OF read, feed_id, published ON items BEGIN
		` + first("OLD", "-") + first("NEW", "+") + ` END;`); err != nil {
		t.Fatal(err)
	}
	fid := mustFeed(t, st, sql.NullInt64{}, "https://example.com/feed")
	if _, err := st.addItems(fid, []newItem{{GUID: "a", Title: "A", Link: "https://example.com/a",
		Published: time.Now().Unix()}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE feeds SET unread7 = 99`); err != nil {
		t.Fatal(err)
	}
	st.close()
	if st, err = openStore(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.close() }) // the one open last
	var old int
	var counts string
	if err := st.db.QueryRow(`SELECT (SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger'
		AND sql LIKE '%(SELECT at FROM unread_since)%'), (SELECT total || unread || unread7 || unread30 FROM feeds)`).
		Scan(&old, &counts); err != nil || old != 0 || counts != "1111" {
		t.Errorf("reopened: %d triggers of the first form, counts %s, %v; want none, 1111", old, counts, err)
	}
	if _, err := st.db.Exec(`UPDATE feeds SET unread7 = 99`); err != nil {
		t.Fatal(err)
	}
	st.close()
	if st, err = openStore(path); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRow(`SELECT unread7 FROM feeds`).Scan(&old); err != nil || old != 99 {
		t.Errorf("opened again: unread7 %d, %v; want 99, not counted anew", old, err)
	}
}

// TestMigrateWindows opens a database from 5.2, whose feeds counted the day's window alone: the week's and the
// month's columns come with their counts and the new triggers, the day's start stays a day ago, and the triggers
// keep all three from then on.
func TestMigrateWindows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	before := strings.Replace(schema, "  unread7    INTEGER NOT NULL DEFAULT 0,    -- in the week's, and\n"+
		"  unread30   INTEGER NOT NULL DEFAULT 0,    -- in the month's (windows): all four kept by countTriggers\n", "", 1)
	if strings.Contains(before, "unread7") {
		t.Fatal("the schema's unread7 and unread30 lines changed; update this test")
	}
	now := time.Now().Unix()
	const day = 24 * 60 * 60
	if _, err := old.Exec(before+`
		CREATE TRIGGER feed_counts_insert AFTER INSERT ON items BEGIN
		  UPDATE feeds SET total = total + 1,
		    unread = unread + (NEW.read = 0 AND NEW.published > (SELECT at FROM unread_since)) WHERE id = NEW.feed_id;
		END;
		CREATE TRIGGER feed_counts_delete AFTER DELETE ON items BEGIN
		  UPDATE feeds SET total = total - 1,
		    unread = unread - (OLD.read = 0 AND OLD.published > (SELECT at FROM unread_since)) WHERE id = OLD.feed_id;
		END;
		CREATE TRIGGER feed_counts_update AFTER UPDATE OF read, feed_id, published ON items
		WHEN OLD.read IS NOT NEW.read OR OLD.feed_id IS NOT NEW.feed_id OR OLD.published IS NOT NEW.published BEGIN
		  UPDATE feeds SET total = total - 1,
		    unread = unread - (OLD.read = 0 AND OLD.published > (SELECT at FROM unread_since)) WHERE id = OLD.feed_id;
		  UPDATE feeds SET total = total + 1,
		    unread = unread + (NEW.read = 0 AND NEW.published > (SELECT at FROM unread_since)) WHERE id = NEW.feed_id;
		END;
		INSERT INTO unread_since (at) VALUES (?1 - ?2);
		INSERT INTO feeds (title, url) VALUES ('A', 'https://example.com/a');
		INSERT INTO items (feed_id, guid, title, link, summary, image, published, read) VALUES
		(1, 'a1', '', 'https://example.com/a1', '', '', ?1 - 3600, 0),
		(1, 'a2', '', 'https://example.com/a2', '', '', ?1 - 3 * ?2, 0),
		(1, 'a3', '', 'https://example.com/a3', '', '', ?1 - 3 * ?2 - 60, 1),
		(1, 'a4', '', 'https://example.com/a4', '', '', ?1 - 20 * ?2, 0);
		PRAGMA user_version = 3`, now, day); err != nil {
		t.Fatal(err)
	}
	old.Close()
	st, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	counts := func() string {
		var c string
		st.db.QueryRow(`SELECT total || ' ' || unread || '/' || unread7 || '/' || unread30 FROM feeds`).Scan(&c)
		return c
	}
	var at int64
	st.db.QueryRow(`SELECT at FROM unread_since`).Scan(&at)
	if c := counts(); c != "4 1/2/3" || at < now-day || at > time.Now().Unix()-day {
		t.Errorf("after the upgrade: %s from %d, want 4 1/2/3 from a day ago (%d)", c, at, now-day)
	}
	st.markRead(2) // the one of three days ago
	st.addItems(1, []newItem{{GUID: "a5", Title: "A5", Link: "https://example.com/a5", Published: now - 10*day}})
	if c := counts(); c != "5 1/1/3" {
		t.Errorf("after one read and one new: %s, want 5 1/1/3", c)
	}
	// A 5.2 tick updates only the day count and the cutoff.
	if _, err := st.db.Exec(`UPDATE feeds SET unread = 0; UPDATE unread_since SET at = ?`, at+12*day); err != nil {
		t.Fatal(err)
	}
	if c := counts(); c != "5 0/0/2" {
		t.Errorf("after a 5.2 tick: %s, want 5 0/0/2", c)
	}
}

// TestItemIDsNeverReused checks that an item's id isn't handed out again once the item is gone, in a new database
// and in one from before AUTOINCREMENT, which the upgrade rebuilds with its ids, favorites and counts. A Mark read
// watermark from before must leave the new item unread, and an old card's id must find nothing.
func TestItemIDsNeverReused(t *testing.T) {
	for _, old := range []bool{false, true} {
		t.Run(fmt.Sprintf("old=%v", old), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "courant.db")
			db, err := sql.Open("sqlite", "file:"+path)
			if err != nil {
				t.Fatal(err)
			}
			before := schema
			if old {
				before = strings.ReplaceAll(before, " AUTOINCREMENT", "")
			}
			_, err = db.Exec(before + `INSERT INTO folders (name) VALUES ('News');
				INSERT INTO feeds (folder_id, title, url) VALUES (1, 'Feed', 'https://example.com/feed');
				INSERT INTO items (id, feed_id, guid, title, link, summary, image, published, favorite_at)
				VALUES (1, 1, 'kept', 'Kept', 'https://example.com/kept', '', '', 1, 123),
				       (9, 1, 'old', 'Old', 'https://example.com/old', '', '', 1, 0)`)
			db.Close()
			if err != nil {
				t.Fatal(err)
			}
			st, err := openStore(path)
			if err != nil {
				t.Fatal(err)
			}
			defer st.close()
			if err := st.moveUnreadWindow(math.MinInt64); err != nil { // its items are dated 1970
				t.Fatal(err)
			}
			if all, unread := pageCounts(t, st, scope{}); all != 2 || unread != 2 {
				t.Fatalf("after opening: %d, %d unread; want 2, 2", all, unread)
			}
			if err := st.prune(2); err != nil { // the highest id, 9, goes; the favorite stays
				t.Fatal(err)
			}
			if _, err := st.addItems(1, []newItem{{GUID: "new", Link: "https://example.com/new", Published: 3}}); err != nil {
				t.Fatal(err)
			}
			if err := st.markFolderRead(1, 9); err != nil { // a page from before the new item
				t.Fatal(err)
			}
			var id, at int64
			var read bool
			if err := st.db.QueryRow(`SELECT id, read FROM items WHERE guid = 'new'`).Scan(&id, &read); err != nil || id <= 9 || read {
				t.Errorf("the new item: id %d, read %v, %v; want an id above 9, unread", id, read, err)
			}
			if err := st.db.QueryRow(`SELECT favorite_at FROM items WHERE id = 1`).Scan(&at); err != nil || at != 123 {
				t.Errorf("the favorite: %d, %v; want 123", at, err)
			}
			if _, err := st.markRead(9); err != sql.ErrNoRows {
				t.Errorf("an old card's id found an item: %v", err)
			}
			if all, unread := pageCounts(t, st, scope{}); all != 2 || unread != 1 {
				t.Errorf("at the end: %d, %d unread; want 2, 1", all, unread)
			}
		})
	}
}

// TestSubscriptionIDsNeverReused checks that a feed's or a folder's id isn't handed out again once it's gone, in a
// new database, one from before AUTOINCREMENT and one with it on feeds only (whose sequence must survive), which the
// upgrade rebuilds with every id, count, favorite and foreign key. A check or a form from before must then find
// nothing, not the new feed or folder; and a restart must not hand the ids out either.
func TestSubscriptionIDsNeverReused(t *testing.T) {
	for _, mode := range []string{"new", "old", "mixed"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "courant.db")
			db, err := sql.Open("sqlite", "file:"+path)
			if err != nil {
				t.Fatal(err)
			}
			before := schema
			switch mode {
			case "old":
				before = strings.ReplaceAll(before, " AUTOINCREMENT", "")
			case "mixed":
				before = strings.Replace(before, foldersTable, strings.ReplaceAll(foldersTable, " AUTOINCREMENT", ""), 1)
			}
			_, err = db.Exec(before + `
				INSERT INTO folders (id, name, in_all) VALUES (1, 'Kept', 0), (2, 'Removed', 1);
				INSERT INTO feeds (id, folder_id, title, url) VALUES
					(1, 1, 'Kept', 'https://example.com/kept'), (2, 2, 'Removed', 'https://example.com/removed');
				INSERT INTO items (id, feed_id, guid, title, link, summary, image, published, favorite_at)
					VALUES (7, 1, 'kept', 'Kept', 'https://example.com/article', '', '', 1, 123);`)
			if err == nil && mode == "mixed" {
				_, err = db.Exec(`UPDATE sqlite_sequence SET seq = 99 WHERE name = 'feeds'`)
			}
			db.Close()
			if err != nil {
				t.Fatal(err)
			}
			st, err := openStore(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.moveUnreadWindow(math.MinInt64); err != nil { // its item is dated 1970
				t.Fatal(err)
			}
			old, err := st.getFeed(2) // as a check under way holds it
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.removeFeed(2); err != nil { // its folder goes with it
				t.Fatal(err)
			}
			folder := mustFolder(t, st, "New")
			id := mustFeed(t, st, folder, "https://example.com/new")
			if folder.Int64 <= 2 || id <= 2 {
				t.Errorf("handed out again: folder %d, feed %d", folder.Int64, id)
			}
			if mode == "mixed" && id <= 99 {
				t.Errorf("the feeds' sequence was lost: feed %d", id)
			}
			if _, err := st.saveFeed(old, 9999); err != nil {
				t.Fatal(err)
			}
			if err := st.renameFolder(2, "Stale form"); err != nil {
				t.Fatal(err)
			}
			if f, err := st.getFeed(id); err != nil || f.URL != "https://example.com/new" {
				t.Errorf("the old check changed the new feed: %+v, %v", f, err)
			}
			var name string
			if err := st.ro.QueryRow(`SELECT name FROM folders WHERE id = ?`, folder).Scan(&name); err != nil || name != "New" {
				t.Errorf("the old form changed the new folder: %q, %v", name, err)
			}
			var problems int
			if err := st.ro.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&problems); err != nil || problems != 0 {
				t.Errorf("foreign key problems: %d, %v", problems, err)
			}
			var on bool
			if err := st.db.QueryRow(`PRAGMA foreign_keys`).Scan(&on); err != nil || !on {
				t.Fatalf("foreign keys left off: %v", err)
			}
			cards, err := st.articles(scope{favorites: true}, math.MaxInt64, math.MaxInt64, 10)
			if err != nil || len(cards) != 1 || cards[0].ID != 7 || !cards[0].Favorite {
				t.Fatalf("the favorite: %+v, %v", cards, err)
			}
			if all, unread := pageCounts(t, st, scope{folder: 1}); all != 1 || unread != 1 {
				t.Errorf("Kept counts %d, %d unread; want 1, 1", all, unread)
			}
			if _, err := st.removeFeed(id); err != nil {
				t.Fatal(err)
			}
			st.close()
			if st, err = openStore(path); err != nil {
				t.Fatal(err)
			}
			defer st.close()
			nextFolder := mustFolder(t, st, "After restart")
			next := mustFeed(t, st, nextFolder, "https://example.com/next")
			if next <= id || nextFolder.Int64 <= folder.Int64 {
				t.Errorf("after a restart: feed %d after %d, folder %d after %d", next, id, nextFolder.Int64, folder.Int64)
			}
		})
	}
}

// TestSubscriptionRebuildRollsBack checks that a rebuild that can't keep its foreign keys changes nothing: the old
// tables stay as they were, without leftovers, and foreign keys are on again.
func TestSubscriptionRebuildRollsBack(t *testing.T) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "broken.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(strings.ReplaceAll(schema, " AUTOINCREMENT", "") +
		`INSERT INTO feeds (folder_id, title, url) VALUES (99, 'Orphan', 'https://example.com/feed')`); err != nil {
		t.Fatal(err)
	}
	if err := autoincrementSubscriptions(db); err == nil {
		t.Fatal("rebuilt with a feed whose folder is missing")
	}
	var title string
	if err := db.QueryRow(`SELECT title FROM feeds WHERE id = 1`).Scan(&title); err != nil || title != "Orphan" {
		t.Fatalf("the old feed: %q, %v", title, err)
	}
	var on bool
	if err := db.QueryRow(`PRAGMA foreign_keys`).Scan(&on); err != nil || !on {
		t.Fatalf("foreign keys left off: %v", err)
	}
	var left int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('feeds_new', 'folders_new')`).
		Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d tables left over, %v", left, err)
	}
}

// TestItemIdentityConflict checks that an item whose guid names one stored article and whose link names another
// updates only the one with its link, as one link is one article.
func TestItemIdentityConflict(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, sql.NullInt64{}, "https://example.com/feed")
	if _, err := st.addItems(fid, []newItem{
		{GUID: "a", Title: "Article A", Link: "https://example.com/a", Published: 1},
		{GUID: "b", Title: "Article B", Link: "https://example.com/b", Published: 2},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.addItems(fid, []newItem{{GUID: "a", Title: "Revised B", Link: "https://example.com/b", Published: 2}}); err != nil {
		t.Fatal(err)
	}
	cards, err := st.articles(scope{}, math.MaxInt64, math.MaxInt64, 10)
	if err != nil || len(cards) != 2 || cards[0].Title != "Revised B" || cards[1].Title != "Article A" {
		t.Fatalf("after the conflict: %+v, %v; want Revised B and Article A", cards, err)
	}
}

// TestItemNewLink checks an item the feed offers again under its guid with another link, as when an article moves or a
// feed gives its guid to another article: the stored one takes the link with the text, so its card opens what it says.
func TestItemNewLink(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, sql.NullInt64{}, "https://example.com/feed")
	for _, it := range []newItem{
		{GUID: "a", Title: "Old", Link: "https://example.com/old", Published: 1},
		{GUID: "a", Title: "New", Link: "https://example.com/new", Published: 1},
	} {
		if _, err := st.addItems(fid, []newItem{it}); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	var title, link string
	if err := st.db.QueryRow(`SELECT COUNT(*), MAX(title), MAX(link) FROM items`).Scan(&n, &title, &link); err != nil ||
		n != 1 || title != "New" || link != "https://example.com/new" {
		t.Errorf("%d items, %q at %q, %v; want one, New at its new link", n, title, link, err)
	}
}

// TestFavoriteKeepsItsArticle checks that a feed can't turn a favorite into another article: a guid it gives to a new
// one, as a feed that numbers its items by place, leaves the favorite's text and link as they were; a reworded title
// for the favorite's own link still reaches it.
func TestFavoriteKeepsItsArticle(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, sql.NullInt64{}, "https://example.com/feed")
	kept := newItem{GUID: "1", Title: "Kept", Link: "https://example.com/kept", Published: 1}
	if _, err := st.addItems(fid, []newItem{kept}); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := st.db.QueryRow(`SELECT id FROM items`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := st.setFavorite(id, true); err != nil {
		t.Fatal(err)
	}
	other := newItem{GUID: "1", Title: "Something else", Link: "https://elsewhere.example/other", Published: 2}
	if _, err := st.addItems(fid, []newItem{other}); err != nil {
		t.Fatal(err)
	}
	var title, link string
	if err := st.db.QueryRow(`SELECT title, link FROM items WHERE id = ?`, id).Scan(&title, &link); err != nil ||
		title != "Kept" || link != kept.Link {
		t.Errorf("the favorite after its guid went to another article: %q at %q, %v; want Kept at %s", title, link, err,
			kept.Link)
	}
	kept.Title = "Kept, reworded"
	if _, err := st.addItems(fid, []newItem{kept}); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRow(`SELECT title FROM items WHERE id = ?`, id).Scan(&title); err != nil ||
		title != kept.Title {
		t.Errorf("the favorite's own link reworded: %q, %v; want %q", title, err, kept.Title)
	}
}

// TestFeedTotalsRead checks Settings' read articles in each window against the items themselves: the month's comes from
// the feeds' totals less the articles before it, which old favorites and unpruned ones are among.
func TestFeedTotalsRead(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	now := time.Now().Unix()
	if err := st.moveUnreadWindow(now - 24*60*60); err != nil {
		t.Fatal(err)
	}
	var items []newItem
	for k := range 200 { // every 5 hours, back to 41 days ago
		link := fmt.Sprintf("https://example.com/%d", k)
		items = append(items, newItem{GUID: link, Title: link, Link: link, Published: now - int64(k)*5*60*60})
	}
	if _, err := st.addItems(fid, items); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE items SET read = 1 WHERE id % 3 = 0;
		UPDATE items SET favorite_at = 1 WHERE id % 7 = 0`); err != nil {
		t.Fatal(err)
	}
	for _, wi := range []window{dayWindow, weekWindow, monthWindow} {
		var want int
		if err := st.db.QueryRow(`SELECT COUNT(*) FROM items WHERE read = 1 AND published > ` + wi.since()).
			Scan(&want); err != nil {
			t.Fatal(err)
		}
		if tot, err := st.feedTotals(wi); err != nil || tot.Read != want {
			t.Errorf("%s: %d read, %v; want %d", wi.col(), tot.Read, err, want)
		}
	}
}

// TestReadPoolKeepsConnections checks that the read connections stay open after four reads at once, as a page's
// images make: one closed would be opened again, with its pragmas, for the next.
func TestReadPoolKeepsConnections(t *testing.T) {
	st := newTestStore(t)
	var conns []*sql.Conn
	for range 4 {
		c, err := st.ro.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	for _, c := range conns {
		c.Close()
	}
	if s := st.ro.Stats(); s.MaxIdleClosed > 0 || s.Idle != 4 {
		t.Errorf("after four reads at once: %d closed, %d open; want none, four", s.MaxIdleClosed, s.Idle)
	}
}

// TestFeedKeepsItsNewest checks that a feed keeps its newest maxKept articles, however many it gives, so one that
// floods can't fill the drive; its favorites and the undated articles it still offers stay as well, as prune leaves
// them, and its count follows.
func TestFeedKeepsItsNewest(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, sql.NullInt64{}, "https://example.com/feed")
	item := func(published int64, undated bool) newItem {
		link := fmt.Sprintf("https://example.com/%d", published)
		return newItem{GUID: link, Title: link, Link: link, Published: published, Undated: undated}
	}
	first := []newItem{item(1, false), item(2, true), item(3, false), item(4, false), item(5, false)}
	if _, err := st.addItems(fid, first); err != nil {
		t.Fatal(err)
	}
	if err := st.setFavorite(1, true); err != nil {
		t.Fatal(err)
	}
	more := []newItem{first[1]} // still offered, undated
	for p := range int64(maxKept) {
		more = append(more, item(6+p, false))
	}
	if _, err := st.addItems(fid, more); err != nil {
		t.Fatal(err)
	}
	var n, total, oldest int
	if err := st.db.QueryRow(`SELECT COUNT(*), (SELECT total FROM feeds), (SELECT MIN(published) FROM items
		WHERE favorite_at = 0 AND seen = 0) FROM items`).Scan(&n, &total, &oldest); err != nil ||
		n != maxKept+2 || total != n || oldest != 6 {
		t.Errorf("%d articles kept (count %d), the oldest from %d, %v; want %d (with the favorite and the undated one), "+
			"from 6", n, total, oldest, err, maxKept+2)
	}
}

// TestSkippedItemsUseNoID checks that an item the feed has already, offered again at every check, doesn't use up an
// id: the next new one gets the next number.
func TestSkippedItemsUseNoID(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, sql.NullInt64{}, "https://example.com/feed")
	a := newItem{GUID: "a", Title: "A", Link: "https://example.com/a", Published: 1}
	for range 5 {
		if _, err := st.addItems(fid, []newItem{a}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.addItems(fid, []newItem{{GUID: "b", Title: "B", Link: "https://example.com/b", Published: 2}}); err != nil {
		t.Fatal(err)
	}
	var ids string
	if err := st.db.QueryRow(`SELECT group_concat(id, ' ') FROM (SELECT id FROM items ORDER BY id)`).Scan(&ids); err != nil || ids != "1 2" {
		t.Errorf("ids %q, %v; want 1 2", ids, err)
	}
}

// BenchmarkUnreadPage times a page of unread articles among 100,000 read ones, as a device that hides the read
// ones sees it: the unread-only indexes find the one at once.
func BenchmarkUnreadPage(b *testing.B) {
	st, err := openStore(filepath.Join(b.TempDir(), "courant.db"))
	if err == nil { // its items are dated 1970, as newTestStore's
		err = st.moveUnreadWindow(math.MinInt64)
	}
	if err != nil {
		b.Fatal(err)
	}
	defer st.close()
	if _, err := st.db.Exec(`
		INSERT INTO folders (name) VALUES ('News');
		INSERT INTO feeds (folder_id, title, url) VALUES (1, 'News', 'https://example.com/feed');
		WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i < 100000)
		INSERT INTO items (feed_id, guid, title, link, summary, image, published, read)
			SELECT 1, CAST(i AS TEXT), 'T', 'https://example.com/' || i, '', '', i, i > 1 FROM n;`); err != nil {
		b.Fatal(err)
	}
	for _, x := range []struct {
		name string
		sc   scope
	}{{"All", scope{unread: true}}, {"Folder", scope{folder: 1, unread: true}}, {"Feed", scope{feed: 1, unread: true}}} {
		b.Run(x.name, func(b *testing.B) {
			for b.Loop() {
				if cards, err := st.articles(x.sc, math.MaxInt64, math.MaxInt64, pageSize+1); err != nil || len(cards) != 1 {
					b.Fatalf("%d cards, %v; want the one unread", len(cards), err)
				}
			}
		})
	}
}

// TestUnreadWindow checks the counts against plain SQL as the windows move: an unread item counts in a window while
// it's published after that window's start, whether it arrives, is opened, marked read with its folder, pruned or
// its feed removed, before or after a move; a move back, as after the clock was set back, counts again what it takes
// back in. A device that hides read articles lists exactly the ones counted, in each window. Its times are in units
// of 100 to two days, so the week's window starts 300 before the day's and the month's 1,450 before it.
func TestUnreadWindow(t *testing.T) {
	const u = 2 * 24 * 60 * 60 / 100
	st := newTestStore(t)
	music := mustFolder(t, st, "Music")
	a, b := mustFeed(t, st, music, "https://example.com/a"), mustFeed(t, st, sql.NullInt64{}, "https://example.com/b")
	add := func(fid int64, k int, published int64) {
		link := fmt.Sprintf("https://example.com/%d", k)
		if _, err := st.addItems(fid, []newItem{{GUID: link, Title: link, Link: link, Published: published * u}}); err != nil {
			t.Fatal(err)
		}
	}
	for k := range 20 {
		add([]int64{a, b}[k%2], k, int64(1000+k*100)) // 1000 … 2900
	}
	check := func(stage string) {
		t.Helper()
		var at int64
		if err := st.db.QueryRow(`SELECT at FROM unread_since`).Scan(&at); err != nil {
			t.Fatal(err)
		}
		for i, w := range windows {
			wi := window(i)
			offset := int64((w.length - unreadWindow) / time.Second) // the start, in SQL: the lowest less offset is a real
			var off, want int
			var from float64
			st.db.QueryRow(`SELECT COUNT(*) FROM feeds f WHERE `+w.col+` <>
				(SELECT COUNT(*) FROM items WHERE feed_id = f.id AND read = 0 AND published > ?1 - ?2)`, at, offset).Scan(&off)
			st.db.QueryRow(`SELECT COUNT(*), ?1 - ?2 FROM items WHERE read = 0 AND published > ?1 - ?2`, at, offset).
				Scan(&want, &from)
			if off > 0 {
				t.Errorf("%s, %s: the counts of %d feeds are off", stage, w.col, off)
			}
			if _, unread := pageCounts(t, st, scope{window: wi}); unread != want {
				t.Errorf("%s, %s: All counts %d unread, want %d", stage, w.col, unread, want)
			}
			if tot, err := st.feedTotals(wi); err != nil || tot.Unread != want {
				t.Errorf("%s, %s: Settings counts %d unread, %v; want %d", stage, w.col, tot.Unread, err, want)
			}
			cards, err := st.articles(scope{unread: true, window: wi}, math.MaxInt64, math.MaxInt64, 100)
			if err != nil || len(cards) != want {
				t.Errorf("%s, %s: hiding read ones lists %d, %v; want %d", stage, w.col, len(cards), err, want)
			}
			for _, c := range cards {
				if c.Read || float64(c.Published) <= from {
					t.Errorf("%s, %s: hiding read ones lists %+v", stage, w.col, c)
				}
			}
		}
	}
	move := func(start int64) {
		t.Helper()
		if err := st.moveUnreadWindow(start * u); err != nil {
			t.Fatal(err)
		}
	}
	check("all in the window")
	move(1950) // the day's from 1950, the week's from 1650, the month's from 500
	check("from 1950")
	add(a, 50, 1400) // arrives outside the day's and the week's windows: counts in the month's alone
	add(a, 51, 2950) // inside: counts
	check("one new outside, one inside")
	var inside, outside int64
	st.db.QueryRow(`SELECT id FROM items WHERE published = ?`, 2400*u).Scan(&inside)
	st.db.QueryRow(`SELECT id FROM items WHERE published = ?`, 1500*u).Scan(&outside)
	for _, id := range []int64{inside, outside} {
		if _, err := st.markRead(id); err != nil {
			t.Fatal(err)
		}
	}
	check("one opened inside the window, one outside")
	move(2550)
	check("moved on to 2550")
	move(1250)
	check("moved back to 1250, as the clock was set back")
	maxID, _ := st.maxItemID()
	add(a, 52, 2990) // after the Feeds page was shown: stays unread
	if err := st.markFolderRead(music.Int64, maxID); err != nil {
		t.Fatal(err)
	}
	check("Music marked read")
	if err := st.prune(1700 * u); err != nil {
		t.Fatal(err)
	}
	check("pruned before 1700")
	if _, err := st.removeFeed(b); err != nil {
		t.Fatal(err)
	}
	check("a feed removed")
	move(5000)
	check("nothing left in the window")
}

// TestQuietClock opens a database from before the quiet clock (3.2): the column comes with every feed counting from
// now, once; opened again, the clock isn't started over.
func TestQuietClock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	before := strings.Replace(schema, "DEFAULT 0,    -- in the month's (windows): all four kept by countTriggers\n"+
		"  last_new   INTEGER NOT NULL DEFAULT 0     -- unix time of the last check that added an article, or of the feed's start\n",
		"DEFAULT 0\n", 1)
	if strings.Contains(before, "last_new") {
		t.Fatal("the schema's last_new line changed; update this test")
	}
	if _, err := old.Exec(before + `INSERT INTO feeds (title, url) VALUES ('A', 'https://example.com/a'), ('B', 'https://example.com/b');
		PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	start := time.Now().Unix()
	st, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	var low, high, version int64
	st.db.QueryRow(`SELECT MIN(last_new), MAX(last_new), (SELECT user_version FROM pragma_user_version) FROM feeds`).Scan(&low, &high, &version)
	if low < start || high > time.Now().Unix() || version != 3 {
		t.Errorf("after the upgrade: last_new %d to %d (started %d), user_version %d", low, high, start, version)
	}
	if _, err := st.db.Exec(`UPDATE feeds SET last_new = 5`); err != nil {
		t.Fatal(err)
	}
	st.close()
	st, err = openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	st.db.QueryRow(`SELECT MAX(last_new) FROM feeds`).Scan(&high)
	if high != 5 {
		t.Errorf("opened again, the clock started over: %d", high)
	}
}

// TestQuietFeeds checks what a quiet feed is: one that answers and gave no new article for quietAfter, twice what
// Courant keeps; a new article starts the clock anew, and the page, the folder and Settings say so.
func TestQuietFeeds(t *testing.T) {
	if quietAfter != 2*keepFor {
		t.Fatalf("a quiet feed waits %v, want twice the %v kept", quietAfter, keepFor)
	}
	st := newTestStore(t)
	news := mustFolder(t, st, "News")
	quiet := mustFeed(t, st, news, "https://example.com/quiet")
	recent := mustFeed(t, st, news, "https://example.com/recent")
	failing := mustFeed(t, st, news, "https://example.com/failing")
	never := mustFeed(t, st, news, "https://example.com/never")
	fresh := mustFeed(t, st, news, "https://example.com/fresh")
	now := time.Now()
	old := now.Add(-quietAfter - time.Hour).Unix()
	if _, err := st.db.Exec(`UPDATE feeds SET last_ok = ?1, last_new = ?2 WHERE id = ?3`, now.Unix(), old, quiet); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE feeds SET last_ok = ?1, last_new = ?2 WHERE id = ?3`, now.Unix(), now.Add(-quietAfter+time.Hour).Unix(), recent); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE feeds SET last_ok = ?1, last_new = ?2, errors = 2 WHERE id = ?3`, now.Unix(), old, failing); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE feeds SET last_new = ?1 WHERE id = ?2`, old, never); err != nil { // never answered
		t.Fatal(err)
	}
	// "fresh" is a feed just added: its clock starts at its start.
	rows, err := st.feedList(0, dayWindow)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]bool{}
	for _, r := range rows {
		got[r.ID] = r.Quiet
	}
	if !got[quiet] || got[recent] || got[failing] || got[never] || got[fresh] {
		t.Errorf("quiet feeds: %v (quiet %d, recent %d, failing %d, never answered %d, fresh %d)", got, quiet, recent, failing, never, fresh)
	}
	if tot, err := st.feedTotals(dayWindow); err != nil || tot.Quiet != 1 {
		t.Errorf("Settings' count: %+v, %v", tot, err)
	}
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path string) string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Body.String()
	}
	days := fmt.Sprint(int(quietAfter / (24 * time.Hour)))
	if page := get("/feeds"); !strings.Contains(page, `<p class="meta">No new article for `+days+` days</p>`) ||
		strings.Count(page, "No new article for") != 1 || !strings.Contains(page, "5 feeds · 1 quiet") {
		t.Errorf("the Feeds page doesn't mark just the quiet feed and its folder")
	}
	if page := get("/settings"); !strings.Contains(page, "5 feeds · 1 quiet · 0 unread") {
		t.Error("Settings doesn't count the quiet feed")
	}
	// A new article starts the clock again; one the feed had already doesn't.
	if n, err := st.addItems(quiet, []newItem{{GUID: "1", Title: "T", Link: "https://example.com/1", Published: now.Unix()}}); err != nil || n != 1 {
		t.Fatalf("a new article: %d, %v", n, err)
	}
	if _, err := st.db.Exec(`UPDATE feeds SET last_new = ? WHERE id = ?`, old, quiet); err != nil {
		t.Fatal(err)
	}
	if n, err := st.addItems(quiet, []newItem{{GUID: "1", Title: "T", Link: "https://example.com/1", Published: now.Unix()}}); err != nil || n != 0 {
		t.Fatalf("the same article again: %d, %v", n, err)
	}
	if tot, _ := st.feedTotals(dayWindow); tot.Quiet != 1 {
		t.Errorf("an article the feed had already started the clock again: %+v", tot)
	}
	if _, err := st.addItems(quiet, []newItem{{GUID: "2", Title: "U", Link: "https://example.com/2", Published: now.Unix()}}); err != nil {
		t.Fatal(err)
	}
	if tot, _ := st.feedTotals(dayWindow); tot.Quiet != 0 {
		t.Errorf("a new article didn't start the clock again: %+v", tot)
	}
}

// TestSharedLink checks that items of one feed that share a link are one article, with the text of the first it
// lists, in most feeds its newest: an episode page's show link, say.
func TestSharedLink(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, sql.NullInt64{}, "https://example.com/feed")
	show := "https://example.com/show"
	fetch := func(titles ...string) {
		t.Helper()
		p := &gofeed.Feed{}
		for _, s := range titles {
			p.Items = append(p.Items, &gofeed.Item{GUID: s, Title: s, Link: show})
		}
		if _, err := st.addItems(fid, convert(p, nil, time.Now())); err != nil {
			t.Fatal(err)
		}
	}
	fetch("Episode 3", "Episode 2", "Episode 1")
	if cards, _ := st.articles(scope{}, math.MaxInt64, math.MaxInt64, 10); len(cards) != 1 || cards[0].Title != "Episode 3" {
		t.Errorf("the first fetch: %+v, want one card, Episode 3", cards)
	}
	fetch("Episode 3", "Episode 2", "Episode 1") // the same again changes nothing
	fetch("Episode 4", "Episode 3", "Episode 2", "Episode 1")
	if cards, _ := st.articles(scope{}, math.MaxInt64, math.MaxInt64, 10); len(cards) != 1 || cards[0].Title != "Episode 4" {
		t.Errorf("a new episode: %+v, want one card, Episode 4", cards)
	}
}

// TestMigrateSeen opens a database from before undated items were kept while offered: seen is added, 0 for all, with
// its index, and the next check of each feed reads it whole (readUndated), when it's due.
func TestMigrateSeen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "courant.db")
	st, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	fid := mustFeed(t, st, sql.NullInt64{}, "https://example.com/feed")
	st.addItems(fid, []newItem{{GUID: "a", Title: "A", Link: "https://example.com/a", Published: 1000, Undated: true}})
	if _, err := st.db.Exec(`DROP INDEX items_seen; ALTER TABLE items DROP COLUMN seen;
		UPDATE feeds SET etag = 'e', modified = 'm', hash = 42, next_check = 123; PRAGMA user_version = 2`); err != nil {
		t.Fatal(err)
	}
	st.close()
	if st, err = openStore(path); err != nil {
		t.Fatal(err)
	}
	defer st.close()
	var seen, index int64
	if err := st.db.QueryRow(`SELECT seen, (SELECT COUNT(*) FROM sqlite_schema WHERE name = 'items_seen') FROM items`).
		Scan(&seen, &index); err != nil || seen != 0 || index != 1 {
		t.Errorf("after the upgrade: seen %d, index %d, %v; want 0 and the index", seen, index, err)
	}
	if fd, err := st.getFeed(fid); err != nil || fd.ETag != "" || fd.Modified != "" || fd.Hash != 0 || fd.NextCheck != 123 {
		t.Errorf("after the upgrade: %+v, %v; want it read whole at its next check, not sooner", fd, err)
	}
}

// TestStartWritesNothing checks that a start on a database that has all it needs changes nothing in it.
func TestStartWritesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.db")
	var before, after int
	for _, v := range []*int{&before, &after} {
		st, err := openStore(path)
		if err != nil {
			t.Fatal(err)
		}
		st.db.QueryRow(`PRAGMA schema_version`).Scan(v)
		st.close()
	}
	if before != after {
		t.Errorf("schema_version %d, then %d after another start", before, after)
	}
}

// TestRewordKeepsImage checks that a reworded headline without an image keeps the one stored, as the share image its
// page gave.
func TestRewordKeepsImage(t *testing.T) {
	st := newTestStore(t)
	fid := mustFeed(t, st, sql.NullInt64{}, "https://example.com/feed")
	item := newItem{GUID: "1", Title: "T", Link: "https://example.com/1", Image: "https://x/og.jpg", Published: 1000}
	st.addItems(fid, []newItem{item})
	item.Title, item.Image = "Reworded", ""
	st.addItems(fid, []newItem{item})
	if c, _ := st.articles(scope{}, math.MaxInt64, math.MaxInt64, 1); c[0].Title != "Reworded" || c[0].Image != "https://x/og.jpg" {
		t.Errorf("%+v, want the new title and the old image", c[0])
	}
}

// TestMovedToTakenAddress checks that a feed that moves for good to the address of another keeps its own, and that
// its schedule is saved all the same: an error there would have it checked every minute.
func TestMovedToTakenAddress(t *testing.T) {
	st := newTestStore(t)
	mustFeed(t, st, sql.NullInt64{}, "https://example.com/new")
	id := mustFeed(t, st, sql.NullInt64{}, "https://example.com/old")
	fd, _ := st.getFeed(id)
	fd.URL = "https://example.com/new"
	if url, err := st.saveFeed(fd, 12345); err != nil || url != "https://example.com/old" {
		t.Errorf("moved to %q, %v; want its own address kept", url, err)
	}
	if fd, _ = st.getFeed(id); fd.NextCheck != 12345 {
		t.Errorf("next check %d, want 12345", fd.NextCheck)
	}
}
