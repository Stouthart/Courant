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
)

func newTestStore(t *testing.T) *store {
	t.Helper()
	st, err := openStore(filepath.Join(t.TempDir(), "courant.db"))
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
		t.Errorf("recapitalising a folder's own name: %v", err)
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
	fid := mustFeed(t, st, sql.NullInt64{}, "https://example.com/feed")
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

	// Mark all read goes up to the newest id the page knew of: an item that arrived later stays unread.
	if err := st.markAllRead(scope{}, 3); err != nil {
		t.Fatal(err)
	}
	if _, total, _ := st.folders(); total != 7 {
		t.Errorf("Mark all read up to id 3 left %d unread, want 7", total)
	}
	maxID, _ := st.maxItemID()
	if err := st.markAllRead(scope{}, maxID); err != nil {
		t.Fatal(err)
	}
	if _, total, _ := st.folders(); total != 0 {
		t.Errorf("after Mark all read, %d unread", total)
	}
}

func TestUpdateFeed(t *testing.T) {
	st := newTestStore(t)
	id := mustFeed(t, st, sql.NullInt64{}, "https://example.com/old")
	f, _ := st.getFeed(id)
	f.ETag, f.Errors, f.LastOK, f.Interval = `"abc"`, 2, 12345, 7200
	if err := st.saveFeed(f, 99999); err != nil {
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
	if n, err := readOPML(b, bytes.NewReader(first.Bytes())); n != 4 || err != nil {
		t.Fatalf("readOPML = %d, %v", n, err)
	}
	var second bytes.Buffer
	if err := writeOPML(&second, b); err != nil {
		t.Fatal(err)
	}
	if first.String() != second.String() {
		t.Errorf("an export imported and exported again differs:\n%s\n---\n%s", first.String(), second.String())
	}
	if n, _ := readOPML(b, bytes.NewReader(first.Bytes())); n != 0 {
		t.Errorf("importing the same file twice added %d feeds", n)
	}

	c := newTestStore(t)
	odd := `<opml><body><outline text="X" xmlUrl="javascript:alert(1)"><outline text="Kept" xmlUrl="https://example.com/k" htmlUrl="javascript:x"/></outline></body></opml>`
	if n, err := readOPML(c, strings.NewReader(odd)); n != 1 || err != nil {
		t.Errorf("readOPML with a javascript: address = %d, %v; want 1, the child kept", n, err)
	}
	if fs, _ := c.feedList(0); len(fs) != 1 || fs[0].Site != "" {
		t.Errorf("imported feeds = %+v; want one, without the javascript: site", fs)
	}
}

// TestBackups checks that a backup is skipped when nothing changed, that backups a few milliseconds apart don't
// overwrite each other, and that only the newest keepBackups stay.
func TestBackups(t *testing.T) {
	st := newTestStore(t)
	b := &backups{st: st, dir: t.TempDir()}
	b.save()
	b.save()
	if names, err := b.list(); err != nil || len(names) != 1 {
		t.Fatalf("the same list saved twice: %v, %v; want one file", names, err)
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
	if all, unread, _ := st.counts(scope{}); all != 2 || unread != 1 {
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
	if all, unread, _ := st.counts(scope{}); all != 1 || unread != 1 {
		t.Errorf("All counts %d, %d unread; want 1, 1", all, unread)
	}
	if _, total, _ := st.folders(); total != 1 {
		t.Errorf("the All chip counts %d, want 1", total)
	}
	if all, _, _ := st.counts(scope{folder: music.Int64}); all != 1 {
		t.Errorf("Music's own page has %d articles, want 1", all)
	}
	maxID, _ := st.maxItemID()
	if err := st.markAllRead(scope{}, maxID); err != nil {
		t.Fatal(err)
	}
	if _, unread, _ := st.counts(scope{folder: music.Int64}); unread != 1 {
		t.Error("Mark all read on All marked Music's article too")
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
	if before == schema {
		t.Fatal("the schema's in_all line changed; update this test")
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

	if err := st.removeFeed(a); err != nil || !exists(music) {
		t.Errorf("Music went with a feed still in it: %v", err)
	}
	if err := st.removeFeed(b); err != nil || exists(music) {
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
