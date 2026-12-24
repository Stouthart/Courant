package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// foldersTable and feedsTable are their columns, AUTOINCREMENT for the reason itemsTable is: a page still open
// elsewhere, or a check under way, holds a folder's or a feed's id, and a folder goes by itself with its last feed.
const foldersTable = `
  id     INTEGER PRIMARY KEY AUTOINCREMENT, -- never one a deleted folder had
  name   TEXT NOT NULL UNIQUE,
  in_all INTEGER NOT NULL DEFAULT 1 -- 0: its articles are left out of All
`

const feedsTable = `
  id         INTEGER PRIMARY KEY AUTOINCREMENT, -- never one a deleted feed had
  folder_id  INTEGER REFERENCES folders (id),
  title      TEXT NOT NULL,
  url        TEXT NOT NULL UNIQUE,
  site       TEXT NOT NULL DEFAULT '',
  etag       TEXT NOT NULL DEFAULT '',
  modified   TEXT NOT NULL DEFAULT '',
  hash       INTEGER NOT NULL DEFAULT 0,    -- of the last body that parsed
  interval   INTEGER NOT NULL DEFAULT 3600, -- seconds
  next_check INTEGER NOT NULL DEFAULT 0,    -- unix time
  errors     INTEGER NOT NULL DEFAULT 0,    -- failures in a row
  last_error TEXT NOT NULL DEFAULT '',
  last_ok    INTEGER NOT NULL DEFAULT 0,    -- unix time
  total      INTEGER NOT NULL DEFAULT 0,    -- its items, and
  unread     INTEGER NOT NULL DEFAULT 0,    -- its unread ones in the day's window (unread_since),
  unread7    INTEGER NOT NULL DEFAULT 0,    -- in the week's, and
  unread30   INTEGER NOT NULL DEFAULT 0,    -- in the month's (windows): all four kept by countTriggers
  last_new   INTEGER NOT NULL DEFAULT 0     -- unix time of the last check that added an article, or of the feed's start
`

const schema = `
CREATE TABLE IF NOT EXISTS folders (` + foldersTable + `);
CREATE TABLE IF NOT EXISTS feeds (` + feedsTable + `);
CREATE TABLE IF NOT EXISTS items (` + itemsTable + `);
-- Where the day's window starts that unread items count in (moveUnreadWindow): one row, a unix time; a longer window
-- starts as much earlier (window.since). An older unread item stays unread, and listed, but no longer counts.
CREATE TABLE IF NOT EXISTS unread_since (at INTEGER NOT NULL);
-- The article pages, newest first, read or not: All walks this one.
DROP INDEX IF EXISTS items_unread;
CREATE INDEX IF NOT EXISTS items_newest ON items (published DESC, id DESC);
-- A folder's or a feed's pages start from their feeds' own newest, so a small one doesn't walk everyone's (on the
-- router: a feed of 4 articles 17 ms → 1.4 ms).
CREATE INDEX IF NOT EXISTS items_feed_newest ON items (feed_id, published DESC, id DESC);
-- The same two walks over the unread articles alone, for a device that hides the read ones: however many are
-- read, a page finds its unread ones at once (100,000 articles with one unread: 26 ms → 0.03 ms).
CREATE INDEX IF NOT EXISTS items_unread_newest ON items (published DESC, id DESC) WHERE read = 0;
CREATE INDEX IF NOT EXISTS items_feed_unread_newest ON items (feed_id, published DESC, id DESC) WHERE read = 0;
-- For counting, which the feeds' own total and unread do now.
DROP INDEX IF EXISTS items_feed_unread;
DROP INDEX IF EXISTS items_feed_read;
CREATE INDEX IF NOT EXISTS feeds_folder ON feeds (folder_id);
-- Folder names are unique however they're capitalized, so Tech and tech can't both exist.
CREATE UNIQUE INDEX IF NOT EXISTS folders_name_nocase ON folders (name COLLATE NOCASE);
` + searchesTable

// itemsTable is the items' columns. AUTOINCREMENT, as an id outlives its item: a page still open elsewhere has it on
// its cards, and Mark read's watermark is one. A plain INTEGER PRIMARY KEY hands the highest id out again once its
// item is gone (its feed removed), and an old page would then open, favor or mark read a newer article.
const itemsTable = `
  id           INTEGER PRIMARY KEY AUTOINCREMENT, -- never one a deleted item had
  feed_id      INTEGER NOT NULL REFERENCES feeds (id) ON DELETE CASCADE,
  guid         TEXT NOT NULL,
  title        TEXT NOT NULL,
  link         TEXT NOT NULL,
  summary      TEXT NOT NULL,
  image        TEXT NOT NULL,
  published    INTEGER NOT NULL,
  read         INTEGER NOT NULL DEFAULT 0,
  favorite_at INTEGER NOT NULL DEFAULT 0, -- unix time it was made a favorite; 0 for not
  seen         INTEGER NOT NULL DEFAULT 0, -- not 0 while the feed's last body read offers this undated item (addItems)
  UNIQUE (feed_id, guid)

`

// store keeps folders, feeds and their items in one SQLite file. Writes go through db, a single connection, so
// every query on it must finish reading its rows before the next starts. Pages read through ro, a few read-only
// connections that WAL lets run while a write is under way, so a page never waits for the fetcher.
type store struct{ db, ro *sql.DB }

type feed struct {
	ID        int64
	Title     string
	URL       string
	ETag      string
	Modified  string
	Hash      int64
	Interval  int64 // seconds
	NextCheck int64 // unix time
	Errors    int
	LastError string
	LastOK    int64
}

// feedColumns and scan read a feed's fetch state, for dueFeeds and getFeed alike.
const feedColumns = `id, title, url, etag, modified, hash, interval, next_check, errors, last_error, last_ok`

func (f *feed) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&f.ID, &f.Title, &f.URL, &f.ETag, &f.Modified, &f.Hash, &f.Interval, &f.NextCheck, &f.Errors,
		&f.LastError, &f.LastOK)
}

type newItem struct {
	GUID, Title, Link, Summary, Image string
	Published                         int64
	Undated                           bool // dated by the check that found it, as it gives no date or a future one
	Read                              bool
}

// card is an item as the article page shows it.
type card struct {
	ID        int64
	FeedID    int64
	Feed      string
	FeedPath  string // the feed's own page, /<folder>/<feed>, set by the web side
	Title     string
	Link      string // the article on its site, which its envelope mails
	Summary   string
	Image     string
	Published int64
	Read      bool
	Favorite  bool // one of the favorites
	Eager     bool // one of the page's first images, without loading="lazy" (set by the web side)
}

// window is how long an unread article counts after it was published, and is listed while read ones are hidden: each
// browser's choice (Settings › Unread for), a day (the default, 0), a week, or the month Courant keeps articles for.
// The feeds keep their unread count for each, in its own column (countTriggers), so a page counts none.
type window int

const (
	dayWindow window = iota
	weekWindow
	monthWindow
)

// windows are each window's length and the feeds' column that counts its unread items.
var windows = [...]struct {
	length time.Duration
	col    string
}{{unreadWindow, "unread"}, {7 * 24 * time.Hour, "unread7"}, {keepFor, "unread30"}}

// col is the feeds' column with the window's unread count.
func (wi window) col() string { return windows[wi].col }

// since is the SQL of the window's start: the day's is stored (unread_since, moveUnreadWindow), a longer one starts as
// much earlier as it's longer, so the three move as one.
func (wi window) since() string {
	return `(SELECT at FROM unread_since)` + windowOffset(windows[wi].length)
}

// windowOffset is the SQL that takes a window's start back from the day's: "" for the day itself.
func windowOffset(length time.Duration) string {
	if d := int64((length - unreadWindow) / time.Second); d > 0 {
		return ` - ` + strconv.FormatInt(d, 10)
	}
	return ""
}

// scope narrows the article pages to a folder, a single feed or the favorites; all zero is All. unread lists only
// the unread ones in the window, the ones the counts count, for a device that hides read ones (Settings › Read
// articles), and kept with them: the ones it just opened from this page, read now, which stay for their hearts.
type scope struct {
	folder, feed int64
	favorites    bool
	unread       bool
	window       window  // the window that unread and the counts go by
	kept         []int64 // with unread: the ids of the read ones it keeps (keptFrom)
	search       string  // an FTS5 query (ftsQuery): the items it finds, in folder if one is given
	walk         bool    // a search with many finds: walk the newest, keeping the finds, rather than sort them all
}

// feedName is a feed as its address and the counts need it: its items and the unread ones among them; Failing for
// the gear, while its last check failed.
type feedName struct {
	ID, FolderID int64
	Title        string
	Failing      bool
	All, Unread  int
}

type folder struct {
	ID     int64
	Name   string
	Slug   string // its address, /<slug>, set by withSlugs
	InAll  bool   // false: its articles are left out of All
	Unread int
}

// feedRow is a feed as the feeds page shows it; FolderID is 0 for none. Path is its article page, set by the web side.
// Unread counts the window's unread items; HasUnread is true while any item is unread, older ones too.
type feedRow struct {
	ID, FolderID                              int64
	Folder, Title, URL, Site, LastError, Path string
	Interval, Next, LastOK, LastNew           int64
	Errors, Unread                            int
	HasUnread                                 bool
	Quiet                                     bool // it answers, and gave no new article for quietAfter
}

// folderRow is a folder as the feeds page lists it.
type folderRow struct {
	ID    int64
	Name  string
	InAll bool // false: its articles are left out of All
	Feeds int
}

// dbFile is the file SQLite opens for the database named path: where the name is a symbolic link, its target, which is
// where the -wal and -shm files are made too, not beside the link. A link to a file not made yet is followed by hand,
// to the name SQLite will make.
func dbFile(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	for range 40 { // as many links as the system follows
		fi, err := os.Lstat(path)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			break
		}
		to, err := os.Readlink(path)
		if err != nil {
			break
		}
		if !filepath.IsAbs(to) {
			to = filepath.Join(filepath.Dir(path), to)
		}
		path = to
	}
	return path
}

// chmod is os.Chmod, a variable as a test has it fail.
var chmod = os.Chmod

// secureDB makes the database and its write-ahead files readable by their owner alone: they hold the feeds' addresses,
// some with a key in them, the favorites, and the hashes of the sessions. A new database is made so, and SQLite gives
// its -wal and -shm files the database's mode; one from an older Courant is tightened. Best effort, and said when it
// fails: a drive without modes, or files that aren't ours to change, stay as they are, and the error says which, so
// opening goes on with the folder's own mode as the only protection.
func secureDB(path string) error {
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600); err == nil {
		f.Close() // an empty file is an empty database; a failure here is SQLite's to report when it opens the file
	}
	file := dbFile(path)
	var errs []error
	for _, name := range []string{file, file + "-wal", file + "-shm"} {
		fi, err := os.Stat(name)
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 == 0 {
			continue
		}
		if err := chmod(name, 0o600); err != nil {
			errs = append(errs, err)
		} else if fi, err := os.Stat(name); err == nil && fi.Mode().Perm()&0o077 != 0 {
			errs = append(errs, fmt.Errorf("%s is still %v after chmod 600", name, fi.Mode().Perm()))
		}
	}
	return errors.Join(errs...)
}

// dsn is the address SQLite gets for the database at path, with its settings (query): a URI, which SQLite reads for
// %XX escapes, a ? (where the settings begin) and a # in the path. So the path is escaped, as a file: URI's is, and what
// is opened, and made private (secureDB), is the file the path names.
func dsn(path, query string) string {
	return (&url.URL{Scheme: "file", OmitHost: true, Path: path, RawQuery: query}).String()
}

func openStore(path string) (*store, error) {
	if path == "" { // SQLite would make a temporary database that is gone at the end
		return nil, errors.New("the database needs a file name")
	}
	if path == ":memory:" { // SQLite's own name for a database in memory: -db names a file, and this one is called so
		path = "./" + path
	}
	if err := secureDB(path); err != nil {
		log.Printf("the database is readable by other users of this machine: %v", err)
	}
	db, err := sql.Open("sqlite", dsn(path,
		"_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite writes one at a time anyway; this way nothing waits on a file lock
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	// A folder exists for its feeds; one left empty before folders went with their last feed goes now.
	if _, err := db.Exec(`DELETE FROM folders
		WHERE NOT EXISTS (SELECT 1 FROM feeds WHERE folder_id = folders.id)`); err != nil {
		db.Close()
		return nil, err
	}
	ro, err := sql.Open("sqlite", dsn(path, "_pragma=query_only(1)&_pragma=busy_timeout(5000)"))
	if err != nil {
		db.Close()
		return nil, err
	}
	ro.SetMaxOpenConns(4)
	ro.SetMaxIdleConns(4) // kept open, all four: a page's images read at once, and one reopened costs its pragmas
	return &store{db, ro}, nil
}

// countTriggers keep each feed's total, and its unread items in each window, as its items come, go and are read,
// whatever the statement, so a page reads them from 100 feeds rather than counting every item (on the router 6 ms →
// 0.5). An unread item counts while it's published after its window's start: the triggers go by the stored start
// (unread_since), not by the clock, as moveUnreadWindow does, so the two always agree. An item never changes feed or
// date, but if one did, its counts would still be right. The longer windows' counts move with the start in a trigger
// too (unread_long_windows), not in moveUnreadWindow: 5.2, run on this database after a rollback, moves the start and
// the day's count alone, and the others would be wrong from then on.
var countTriggers = `
CREATE TRIGGER IF NOT EXISTS feed_counts_insert AFTER INSERT ON items BEGIN
  ` + counted("NEW", "+") + `
END;
CREATE TRIGGER IF NOT EXISTS feed_counts_delete AFTER DELETE ON items BEGIN
  ` + counted("OLD", "-") + `
END;
CREATE TRIGGER IF NOT EXISTS feed_counts_update AFTER UPDATE OF read, feed_id, published ON items
WHEN OLD.read IS NOT NEW.read OR OLD.feed_id IS NOT NEW.feed_id OR OLD.published IS NOT NEW.published BEGIN
  ` + counted("OLD", "-") + `
  ` + counted("NEW", "+") + `
END;
CREATE TRIGGER IF NOT EXISTS unread_long_windows AFTER UPDATE OF at ON unread_since WHEN OLD.at <> NEW.at BEGIN
  ` + longWindowMoved(weekWindow) + `;
  ` + longWindowMoved(monthWindow) + `;
END;
`

// counted is the statement that adds (sign "+") an item, NEW or OLD, to its feed's counts, or takes it off ("-"): to
// its total, and to the unread count of each window it's in, all from one read of the window's start.
func counted(item, sign string) string {
	return `UPDATE feeds SET total = total ` + sign + ` 1,
    (` + windowCols() + `) = (SELECT ` + windowCounts(item, sign) + ` FROM unread_since)
  WHERE id = ` + item + `.feed_id;`
}

// windowCols lists the feeds' columns with the windows' unread counts: unread, unread7, unread30.
func windowCols() string {
	cols := make([]string, len(windows))
	for i := range windows {
		cols[i] = window(i).col()
	}
	return strings.Join(cols, ", ")
}

// windowCounts is each window's count with the item added or taken off, against the start (at) read once.
func windowCounts(item, sign string) string {
	vals := make([]string, len(windows))
	for i, w := range windows {
		since := `at` + windowOffset(w.length)
		vals[i] = w.col + ` ` + sign + ` (` + item + `.read = 0 AND ` + item + `.published > ` + since + `)`
	}
	return strings.Join(vals, ",\n    ")
}

// migrate adds the columns a database made by an older Courant lacks: CREATE TABLE IF NOT EXISTS leaves an
// existing table as it is.
func migrate(db *sql.DB) error {
	var has bool
	if err := db.QueryRow(`SELECT COUNT(*) > 0 FROM pragma_table_info('folders') WHERE name = 'in_all'`).
		Scan(&has); err != nil {
		return err
	}
	if !has {
		if _, err := db.Exec(`ALTER TABLE folders ADD COLUMN in_all INTEGER NOT NULL DEFAULT 1`); err != nil {
			return err
		}
	}
	// Favorites: when an article was made one, 0 for not, with an index for the few that are. An older database
	// keeps what it holds: one from the day they were called Read later has the column as saved_at, one from before
	// the US spelling as favourite_at, with its index items_favourite. Both columns at once, as an older Courant
	// started on an upgraded database adds an empty favourite_at, keep favorite_at's and those made there since.
	var saved, british, favorite bool
	if err := db.QueryRow(`SELECT COALESCE(SUM(name = 'saved_at'), 0) > 0, COALESCE(SUM(name = 'favourite_at'), 0) > 0,
		COALESCE(SUM(name = 'favorite_at'), 0) > 0 FROM pragma_table_info('items')`).
		Scan(&saved, &british, &favorite); err != nil {
		return err
	}
	switch {
	case saved:
		if _, err := db.Exec(`DROP INDEX IF EXISTS items_saved;
			ALTER TABLE items RENAME COLUMN saved_at TO favorite_at`); err != nil {
			return err
		}
	case british && favorite:
		if _, err := db.Exec(`DROP INDEX IF EXISTS items_favourite;
			UPDATE items SET favorite_at = favourite_at WHERE favorite_at = 0 AND favourite_at > 0;
			ALTER TABLE items DROP COLUMN favourite_at`); err != nil {
			return err
		}
	case british:
		if _, err := db.Exec(`DROP INDEX IF EXISTS items_favourite;
			ALTER TABLE items RENAME COLUMN favourite_at TO favorite_at`); err != nil {
			return err
		}
	case !favorite:
		if _, err := db.Exec(`ALTER TABLE items ADD COLUMN favorite_at INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if err := autoincrementItems(db); err != nil {
		return err
	}
	if err := db.QueryRow(`SELECT COUNT(*) > 0 FROM pragma_table_info('items') WHERE name = 'seen'`).
		Scan(&has); err != nil {
		return err
	}
	if !has {
		if _, err := db.Exec(`ALTER TABLE items ADD COLUMN seen INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	// addItems' unmarking, which every changed feed's check runs, finds the few marked items without walking the rest.
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS items_seen ON items (feed_id, seen) WHERE seen > 0`); err != nil {
		return err
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS items_favorite ON items (favorite_at)
		WHERE favorite_at > 0`); err != nil {
		return err
	}
	// The feeds' counts are only as good as their triggers and the window's start: a database without them, or with
	// the triggers from before the window, from before the longer windows, from before they read its start once (all
	// three columns from one read) or from before the longer windows moved in a trigger, or with another month,
	// gets them, the columns if need be, and its counts once, together.
	if err := db.QueryRow(`SELECT (SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger' AND name LIKE 'feed_counts_%'
		AND sql LIKE ?1) = 3 AND (SELECT COUNT(*) FROM unread_since) = 1 AND EXISTS (SELECT 1 FROM sqlite_master
		WHERE type = 'trigger' AND name = 'unread_long_windows' AND instr(sql, ?2) > 0)`,
		"%("+windowCols()+") = (SELECT %FROM unread_since)%", longWindowMoved(monthWindow)).Scan(&has); err != nil {
		return err
	}
	if !has {
		if err := addCounts(db); err != nil {
			return err
		}
	}
	if err := autoincrementSubscriptions(db); err != nil {
		return err
	}
	if err := linkRule(db); err != nil {
		return err
	}
	if err := addSearch(db); err != nil {
		return err
	}
	if err := ownConditions(db); err != nil {
		return err
	}
	if err := addSessions(db); err != nil {
		return err
	}
	if err := quietClock(db); err != nil {
		return err
	}
	return readUndated(db)
}

// readUndated has every feed read whole at its next check, once: an undated item stays while its feed offers it, and
// only a check that reads the feed marks it so (addItems), which one stored before 5.0 isn't yet. The database's
// user_version says it is done: 3.
func readUndated(db *sql.DB) error {
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v >= 3 {
		return err
	}
	_, err := db.Exec(`UPDATE feeds SET etag = '', modified = '', hash = 0; PRAGMA user_version = 3`)
	return err
}

// quietClock starts, once, the clock a quiet feed is judged by (last_new): a feed added before it counts from now,
// as Courant kept no record of when an article last came, so none is called quiet before quietAfter has passed. The
// database's user_version says it is done: 2.
func quietClock(db *sql.DB) error {
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v >= 2 {
		return err
	}
	var has bool
	if err := db.QueryRow(`SELECT COUNT(*) > 0 FROM pragma_table_info('feeds') WHERE name = 'last_new'`).
		Scan(&has); err != nil {
		return err
	}
	if !has {
		if _, err := db.Exec(`ALTER TABLE feeds ADD COLUMN last_new INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if _, err := db.Exec(`UPDATE feeds SET last_new = ?`, time.Now().Unix()); err != nil {
		return err
	}
	_, err := db.Exec(`PRAGMA user_version = 2`)
	return err
}

// ownConditions drops, once, what the feeds have to ask "only if changed" (ETag, Last-Modified). A Courant up to 3.2
// kept there what the address a redirect led to gave as well, which a feed's own address, the redirect gone, may
// answer "not changed" to wrongly. From here on a feed has only what its own address gave (fetch.go, given), so
// every feed is fetched whole one time and nothing else changes. The database's user_version says it is done: 1.
func ownConditions(db *sql.DB) error {
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v >= 1 {
		return err
	}
	_, err := db.Exec(`UPDATE feeds SET etag = '', modified = ''; PRAGMA user_version = 1`)
	return err
}

// linkRule makes one article per link in a feed, as some feeds give one article several guids (BBC: …#2, …#8).
// Copies stored before that rule go, once: the oldest stays, read if any copy was, and a favorite if any copy was.
func linkRule(db *sql.DB) error {
	var has bool
	if err := db.QueryRow(`SELECT COUNT(*) > 0 FROM sqlite_master WHERE type = 'index' AND name = 'items_feed_link'`).
		Scan(&has); err != nil || has {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE items SET read = 1 WHERE read = 0 AND EXISTS
			(SELECT 1 FROM items d WHERE d.feed_id = items.feed_id AND d.link = items.link AND d.read = 1);
		UPDATE items SET favorite_at =
			(SELECT MAX(d.favorite_at) FROM items d WHERE d.feed_id = items.feed_id AND d.link = items.link)
		WHERE favorite_at = 0 AND EXISTS
			(SELECT 1 FROM items d WHERE d.feed_id = items.feed_id AND d.link = items.link AND d.favorite_at > 0);
		DELETE FROM items WHERE id NOT IN (SELECT MIN(id) FROM items GROUP BY feed_id, link);
		CREATE UNIQUE INDEX items_feed_link ON items (feed_id, link);`); err != nil {
		return err
	}
	return tx.Commit()
}

// autoincrementSubscriptions rebuilds folders and feeds from before AUTOINCREMENT, as autoincrementItems does the
// items: copies with every id, count and setting kept, in one transaction. The items point at the feeds, so foreign
// keys go off around it (SQLite can't switch them inside a transaction), as dropping feeds would otherwise take
// every item with it; a foreign key check before the commit stands in for them. The count triggers name the feeds,
// so they go first and come back with the schema's indexes. Only openStore calls it, before anything else uses the
// database.
func autoincrementSubscriptions(db *sql.DB) (err error) {
	var done bool
	if err := db.QueryRow(`SELECT COUNT(*) = 2 FROM sqlite_master
		WHERE type = 'table' AND name IN ('folders', 'feeds') AND upper(sql) LIKE '%AUTOINCREMENT%'`).
		Scan(&done); err != nil || done {
		return err
	}
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	defer func() { // on again, also after a failure
		_, on := conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`)
		err = errors.Join(err, on)
	}()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const folderCols = `id, name, in_all`
	const feedCols = `id, folder_id, title, url, site, etag, modified, hash, interval, next_check, errors, last_error,
		last_ok, total, unread, unread7, unread30`
	// A table that had AUTOINCREMENT already (one of the two) keeps its sequence, which may be past its highest id.
	if _, err := tx.Exec(`
		DROP TRIGGER IF EXISTS feed_counts_insert;
		DROP TRIGGER IF EXISTS feed_counts_delete;
		DROP TRIGGER IF EXISTS feed_counts_update;
		DROP TRIGGER IF EXISTS unread_long_windows;
		CREATE TABLE folders_new (` + foldersTable + `);
		CREATE TABLE feeds_new (` + feedsTable + `);
		INSERT INTO folders_new (` + folderCols + `) SELECT ` + folderCols + ` FROM folders;
		INSERT INTO feeds_new (` + feedCols + `) SELECT ` + feedCols + ` FROM feeds;
		UPDATE sqlite_sequence SET seq = MAX(seq, COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'folders'), 0))
			WHERE name = 'folders_new';
		UPDATE sqlite_sequence SET seq = MAX(seq, COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'feeds'), 0))
			WHERE name = 'feeds_new';
		DROP TABLE feeds;
		DROP TABLE folders;
		ALTER TABLE folders_new RENAME TO folders;
		ALTER TABLE feeds_new RENAME TO feeds;` + schema + countTriggers); err != nil {
		return err
	}
	var broken bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM pragma_foreign_key_check)`).Scan(&broken); err != nil {
		return err
	}
	if broken {
		return errors.New("folders and feeds not rebuilt: a feed's folder or an item's feed is missing")
	}
	return tx.Commit()
}

// autoincrementItems rebuilds an items table from before AUTOINCREMENT, as SQLite can't add it to one: a copy with
// every id kept, in one transaction, after which the schema puts back its indexes. Its triggers and items_feed_link
// go with the old table: migrate then makes them again (addCounts, the link rule), counting afresh.
func autoincrementItems(db *sql.DB) error {
	var table string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'items'`).
		Scan(&table); err != nil {
		return err
	}
	if strings.Contains(strings.ToUpper(table), "AUTOINCREMENT") {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const cols = `id, feed_id, guid, title, link, summary, image, published, read, favorite_at`
	if _, err := tx.Exec(`CREATE TABLE items_new (` + itemsTable + `);
		INSERT INTO items_new (` + cols + `) SELECT ` + cols + ` FROM items;
		DROP TABLE items;
		ALTER TABLE items_new RENAME TO items;` + schema); err != nil {
		return err
	}
	return tx.Commit()
}

// addCounts gives the feeds their total and unread columns if they lack them, one for each window, the day window's
// start (a day ago), the triggers that keep the counts, older ones replaced, and the counts as they are now, in one
// transaction.
func addCounts(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cols, set := []string{"total"}, `total = (SELECT COUNT(*) FROM items WHERE feed_id = feeds.id)`
	for i := range windows {
		wi := window(i)
		cols = append(cols, wi.col())
		set += `, ` + wi.col() + ` = (SELECT COUNT(*) FROM items WHERE feed_id = feeds.id AND read = 0
			AND published > ` + wi.since() + `)`
	}
	for _, col := range cols {
		var has bool
		if err := tx.QueryRow(`SELECT COUNT(*) > 0 FROM pragma_table_info('feeds') WHERE name = ?`, col).
			Scan(&has); err != nil {
			return err
		}
		if !has {
			if _, err := tx.Exec(`ALTER TABLE feeds ADD COLUMN ` + col + ` INTEGER NOT NULL DEFAULT 0`); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(`DELETE FROM unread_since`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO unread_since (at) VALUES (?)`, time.Now().Add(-unreadWindow).Unix()); err != nil {
		return err
	}
	if _, err := tx.Exec(`DROP TRIGGER IF EXISTS feed_counts_insert; DROP TRIGGER IF EXISTS feed_counts_delete;
		DROP TRIGGER IF EXISTS feed_counts_update; DROP TRIGGER IF EXISTS unread_long_windows;` + countTriggers +
		`UPDATE feeds SET ` + set); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) close() error {
	s.ro.Close()
	return s.db.Close()
}

// folderID returns the id of the folder with this name, however it's capitalized, creating it if needed; an empty
// name means no folder. The transaction holds the one write connection, so two requests can't both create it.
func (s *store) folderID(name string) (sql.NullInt64, error) {
	var id sql.NullInt64
	if name == "" {
		return id, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return id, err
	}
	defer tx.Rollback()
	err = tx.QueryRow(`SELECT id FROM folders WHERE name = ? COLLATE NOCASE`, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRow(`INSERT INTO folders (name) VALUES (?) RETURNING id`, name).Scan(&id)
	}
	if err != nil {
		return id, err
	}
	return id, tx.Commit()
}

// folderExists tells whether a folder id is still there: a form shown before the folder was removed may name it.
func (s *store) folderExists(id int64) (bool, error) {
	var ok bool
	err := s.ro.QueryRow(`SELECT EXISTS (SELECT 1 FROM folders WHERE id = ?)`, id).Scan(&ok)
	return ok, err
}

// addFeed adds a feed and returns its id; added is false when a feed with that URL was already there.
func (s *store) addFeed(folder sql.NullInt64, title, url, site string) (id int64, added bool, err error) {
	err = s.db.QueryRow(`INSERT INTO feeds (folder_id, title, url, site, last_new) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (url) DO NOTHING RETURNING id`, folder, title, url, site, time.Now().Unix()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = s.db.QueryRow(`SELECT id FROM feeds WHERE url = ?`, url).Scan(&id)
		return id, false, err
	}
	return id, err == nil, err
}

// getFeed returns one feed's fetch state, for a check outside the passes.
func (s *store) getFeed(id int64) (feed, error) {
	var f feed
	err := f.scan(s.ro.QueryRow(`SELECT `+feedColumns+` FROM feeds WHERE id = ?`, id))
	return f, err
}

// updateFeed saves an edited feed. A new address starts the feed afresh, as a new feed: checked at once, its
// quiet clock starting over. SQLite's UPDATE reads the old row in every expression, so url = ?3 compares with it.
// A folder the feed leaves goes when no feed is left in it.
func (s *store) updateFeed(id int64, title, url string, folder sql.NullInt64) error {
	var old sql.NullInt64
	if err := s.db.QueryRow(`SELECT folder_id FROM feeds WHERE id = ?`, id).Scan(&old); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE feeds SET
		etag       = CASE WHEN url = ?3 THEN etag ELSE '' END,
		modified   = CASE WHEN url = ?3 THEN modified ELSE '' END,
		hash       = CASE WHEN url = ?3 THEN hash ELSE 0 END,
		interval   = CASE WHEN url = ?3 THEN interval ELSE 3600 END,
		next_check = CASE WHEN url = ?3 THEN next_check ELSE 0 END,
		errors     = CASE WHEN url = ?3 THEN errors ELSE 0 END,
		last_error = CASE WHEN url = ?3 THEN last_error ELSE '' END,
		last_ok    = CASE WHEN url = ?3 THEN last_ok ELSE 0 END,
		last_new   = CASE WHEN url = ?3 THEN last_new ELSE ?5 END,
		title = ?2, url = ?3, folder_id = ?4
		WHERE id = ?1`, id, title, url, folder, time.Now().Unix())
	if err != nil || old == folder {
		return err
	}
	return s.dropIfEmpty(old)
}

// removeFeed deletes a feed and, through the foreign key, its items; its folder goes too when it was the last feed
// in it. It returns the folder the feed was in, 0 for none or for a feed already gone.
func (s *store) removeFeed(id int64) (int64, error) {
	var folder sql.NullInt64
	err := s.db.QueryRow(`DELETE FROM feeds WHERE id = ? RETURNING folder_id`, id).Scan(&folder)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil // already gone
	}
	if err != nil {
		return 0, err
	}
	return folder.Int64, s.dropIfEmpty(folder)
}

// dropIfEmpty deletes a folder no feed is in anymore: a folder exists for its feeds.
func (s *store) dropIfEmpty(folder sql.NullInt64) error {
	if !folder.Valid {
		return nil
	}
	_, err := s.removeFolder(folder.Int64)
	return err
}

// folderList returns every folder with its number of feeds, A to Z.
func (s *store) folderList() ([]folderRow, error) {
	rows, err := s.ro.Query(`SELECT fo.id, fo.name, fo.in_all, COUNT(f.id)
		FROM folders fo LEFT JOIN feeds f ON f.folder_id = fo.id
		GROUP BY fo.id ORDER BY fo.name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var fs []folderRow
	for rows.Next() {
		var f folderRow
		if err := rows.Scan(&f.ID, &f.Name, &f.InAll, &f.Feeds); err != nil {
			return nil, err
		}
		fs = append(fs, f)
	}
	return fs, rows.Err()
}

func (s *store) renameFolder(id int64, name string) error {
	_, err := s.db.Exec(`UPDATE folders SET name = ? WHERE id = ?`, name, id)
	return err
}

// setInAll shows a folder's articles in All, or leaves them out; its own pages show them either way.
func (s *store) setInAll(id int64, in bool) error {
	_, err := s.db.Exec(`UPDATE folders SET in_all = ? WHERE id = ?`, in, id)
	return err
}

// removeFolder deletes a folder only when no feed is in it; it reports whether it did.
func (s *store) removeFolder(id int64) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM folders WHERE id = ?1
		AND NOT EXISTS (SELECT 1 FROM feeds WHERE folder_id = ?1)`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// isUnique tells whether an error is SQLite's UNIQUE constraint: a URL or folder name that's taken.
func isUnique(err error) bool {
	se, ok := errors.AsType[*sqlite.Error](err)
	return ok && se.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE
}

// dueFeeds are the feeds due by now, of folder or every folder for 0: only the working ones with working, only the
// failing ones with failing.
func (s *store) dueFeeds(now, folder int64, working, failing bool) ([]feed, error) {
	rows, err := s.ro.Query(`SELECT `+feedColumns+` FROM feeds
		WHERE next_check <= ?1 AND (?2 = 0 OR folder_id = ?2)
		AND (NOT ?3 OR errors = 0) AND (NOT ?4 OR errors > 0) ORDER BY next_check`,
		now, folder, working, failing)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var fs []feed
	for rows.Next() {
		var f feed
		if err := f.scan(rows); err != nil {
			return nil, err
		}
		fs = append(fs, f)
	}
	return fs, rows.Err()
}

// saveFeed stores a feed's state after a check, and returns the address it has now: "" for a feed removed during
// the check. A moved URL is kept only if no other feed has it already.
func (s *store) saveFeed(f feed, next int64) (string, error) {
	var savedURL string
	err := s.db.QueryRow(`UPDATE feeds SET
		url = CASE WHEN EXISTS (SELECT 1 FROM feeds WHERE url = ?2 AND id <> ?1) THEN url ELSE ?2 END,
		etag = ?3, modified = ?4, hash = ?5, interval = ?6, next_check = ?7, errors = ?8, last_error = ?9,
		last_ok = ?10
		WHERE id = ?1 RETURNING url`, f.ID, f.URL, f.ETag, f.Modified, f.Hash, f.Interval, next, f.Errors, f.LastError,
		f.LastOK).Scan(&savedURL)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return savedURL, err
}

// addItems stores the items a feed doesn't have yet, by guid or by link, and returns how many that were. One it
// has already takes the feed's current title and summary, and its image when the feed offers one: a reworded
// headline, or a better choice of image, reaches the card on screen too.
func (s *store) addItems(feedID int64, items []newItem) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	// A guid or a link the feed has already adds nothing. That's checked before the insert rather than left to the
	// conflict, as an insert that conflicts still uses up an id (AUTOINCREMENT): tens of thousands a day, as every
	// check offers the stored items again. The conflict clause stays, as a safety net.
	insert, err := tx.Prepare(`INSERT INTO items (feed_id, guid, title, link, summary, image, published, read, seen)
		SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9
		WHERE NOT EXISTS (SELECT 1 FROM items WHERE feed_id = ?1 AND (guid = ?2 OR link = ?4))
		ON CONFLICT DO NOTHING`)
	if err != nil {
		return 0, err
	}
	defer insert.Close()
	// One item gets the update, by its link if one has it, as one link is one article; a guid that names another
	// item (a feed that reused it) changes nothing there. Found by its guid alone, an item takes the feed's link as
	// well, so its card opens what its text says: an article that moved, or a guid given to another one. A favorite
	// stays the article that was kept: it takes a new text for its own link only.
	// An undated item is marked (seen) while its feed offers it, which prune leaves: gone, it would come back as a new
	// article, dated by the check that found it again. A body read marks what it offers and unmarks the rest; a feed
	// that's unchanged, and so not read, still offers what it did. Marking writes only an item whose mark changes.
	update, err := tx.Prepare(`UPDATE items SET title = ?3, summary = ?4, image = iif(?5 = '', image, ?5), link = ?6,
		seen = ?7
		WHERE id = COALESCE((SELECT id FROM items WHERE feed_id = ?1 AND link = ?6),
			(SELECT id FROM items WHERE feed_id = ?1 AND guid = ?2)) -- its link's first: each is unique in a feed
		AND (favorite_at = 0 OR link = ?6)
		AND (title <> ?3 OR summary <> ?4 OR ?5 <> '' AND image <> ?5 OR link <> ?6 OR ?7 > seen)`)
	if err != nil {
		return 0, err
	}
	defer update.Close()
	added, undated := 0, []string{}
	for _, it := range items { // one per link (convert)
		mark := 0
		if it.Undated {
			mark = 1
			undated = append(undated, it.Link)
		}
		res, err := insert.Exec(feedID, it.GUID, it.Title, it.Link, it.Summary, it.Image, it.Published, it.Read, mark)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			added++
			continue
		}
		if _, err := update.Exec(feedID, it.GUID, it.Title, it.Summary, it.Image, it.Link, mark); err != nil {
			return 0, err
		}
	}
	offered, err := json.Marshal(undated)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`UPDATE items SET seen = 0 WHERE feed_id = ?1 AND seen > 0
		AND link NOT IN (SELECT value FROM json_each(?2))`, feedID, offered); err != nil {
		return 0, err
	}
	if added > 0 { // the quiet clock: a feed that gives articles isn't quiet
		if _, err := tx.Exec(`UPDATE feeds SET last_new = ? WHERE id = ?`, time.Now().Unix(), feedID); err != nil {
			return 0, err
		}
		// A feed keeps its newest maxKept, besides what prune leaves too: its favorites and the undated articles it
		// still offers. Its count (total) says first whether it has more at all, as finding the rest reads all of it.
		var total int
		if err := tx.QueryRow(`SELECT total FROM feeds WHERE id = ?`, feedID).Scan(&total); err != nil {
			return 0, err
		}
		if total > maxKept {
			if _, err := tx.Exec(`DELETE FROM items WHERE id IN (SELECT id FROM items WHERE feed_id = ?1 AND seen = 0
				AND favorite_at = 0 ORDER BY published DESC, id DESC LIMIT -1 OFFSET ?2)`, feedID, maxKept); err != nil {
				return 0, err
			}
		}
	}
	return added, tx.Commit()
}

// hasItem tells whether a feed's item is stored already, under this guid or this link.
func (s *store) hasItem(feedID int64, guid, link string) bool {
	var one int
	return s.ro.QueryRow(`SELECT 1 FROM items WHERE feed_id = ?1 AND (guid = ?2 OR link = ?3)`, feedID, guid, link).
		Scan(&one) == nil
}

// shownInAll is true for a feed (f) that has no folder, or whose folder is in All.
const shownInAll = `f.folder_id IS NULL OR f.folder_id NOT IN (SELECT id FROM folders WHERE in_all = 0)`

// from is the FROM and WHERE of a scope's article queries, items i and their feeds f, with the folder or feed for
// ?1 (0 for All and Favorites, which have no ?1), or a search's query. Each kind of page has its own, so SQLite picks
// the index that suits it: All walks items_newest; a folder or a feed starts from its feeds' items_feed_newest;
// Favorites from its few in items_favorite, which SQLite has to be told, as it would rather walk items_newest.
func (sc scope) from() (string, any) {
	const join = ` JOIN feeds f ON f.id = i.feed_id WHERE `
	if sc.search != "" { // the index's finds, newest first as anywhere; a folder by its id, a number
		items, where := `items i`, `i.id IN (SELECT rowid FROM items_fts WHERE items_fts MATCH ?1)`
		if sc.walk {
			items = `items i INDEXED BY items_newest`
		}
		if sc.folder > 0 {
			where += ` AND f.folder_id = ` + strconv.FormatInt(sc.folder, 10)
		}
		return items + join + where, sc.search
	}
	items, feedItems, unread := `items i`, `items i`, ""
	if sc.unread { // the same walks over the unread ones alone, which SQLite has to be told too
		items, feedItems = `items i INDEXED BY items_unread_newest`, `items i INDEXED BY items_feed_unread_newest`
		unread = ` AND i.read = 0 AND i.published > ` + sc.window.since()
	}
	switch {
	case sc.favorites:
		return `items i INDEXED BY items_favorite` + join + `i.favorite_at > 0` + unread, 0
	case sc.feed > 0:
		return feedItems + join + `i.feed_id = ?1` + unread, sc.feed
	case sc.folder > 0:
		return feedItems + join + `f.folder_id = ?1` + unread, sc.folder
	}
	return items + join + `(` + shownInAll + `)` + unread, 0
}

// keptFrom is the FROM and WHERE of the read items an unread scope keeps, those of its kept ids that are read and
// still in it, or "" for none. The ids and the folder or feed are numbers, written in, so it has no ?1. NOT INDEXED
// takes them by their ids, as SQLite would rather walk an index in the page's order. With from's unread ones
// (read = 0) it makes two parts that never share an item: the article queries join them.
func (sc scope) keptFrom() string {
	if !sc.unread || len(sc.kept) == 0 || sc.favorites || sc.search != "" {
		return ""
	}
	ids := make([]string, len(sc.kept))
	for i, id := range sc.kept {
		ids[i] = strconv.FormatInt(id, 10)
	}
	where := `(` + shownInAll + `)`
	switch {
	case sc.feed > 0:
		where = `i.feed_id = ` + strconv.FormatInt(sc.feed, 10)
	case sc.folder > 0:
		where = `f.folder_id = ` + strconv.FormatInt(sc.folder, 10)
	}
	return `items i NOT INDEXED JOIN feeds f ON f.id = i.feed_id WHERE i.id IN (` + strings.Join(ids, ",") +
		`) AND i.read = 1 AND ` + where
}

// articlesQuery is the articles query for a scope, with the scope's ?1; ?2 and ?3 are the cursor, ?4 the limit.
// With kept items, both parts take the cursor before SQLite merges them in order, so a page neither repeats nor
// skips one.
func articlesQuery(sc scope) (string, any) {
	from, id := sc.from()
	const cols = `SELECT i.id, i.feed_id, f.title, i.title, i.link, i.summary, i.image, i.published, i.read,
		i.favorite_at > 0 FROM `
	const before = ` AND (i.published < ?2 OR (i.published = ?2 AND i.id < ?3))`
	if kept := sc.keptFrom(); kept != "" {
		return cols + from + before + ` UNION ALL ` + cols + kept + before + ` ORDER BY 8 DESC, 1 DESC LIMIT ?4`, id
	}
	return cols + from + before + ` ORDER BY i.published DESC, i.id DESC LIMIT ?4`, id
}

// articles returns a scope's items, read or not, newest first, older than the (published, id) cursor.
func (s *store) articles(sc scope, beforePub, beforeID int64, limit int) ([]card, error) {
	q, id := articlesQuery(sc)
	rows, err := s.ro.Query(q, id, beforePub, beforeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cs []card
	for rows.Next() {
		var c card
		err := rows.Scan(&c.ID, &c.FeedID, &c.Feed, &c.Title, &c.Link, &c.Summary, &c.Image, &c.Published, &c.Read,
			&c.Favorite)
		if err != nil {
			return nil, err
		}
		cs = append(cs, c)
	}
	return cs, rows.Err()
}

// counts counts a scope's items and the unread ones among them in the window, as sums of its feeds' counts from
// folders; only Favorites count their own, from their index. A scope that lists only those unread ones has only
// them. A search counts what it finds, and no unread ones: its heading has no count.
func (s *store) counts(sc scope, fs []folder, ns []feedName) (all, unread int, err error) {
	if sc.search != "" { // from the index alone, unless a folder needs the feeds
		q := `SELECT COUNT(*) FROM items_fts WHERE items_fts MATCH ?1`
		if sc.folder > 0 {
			from, _ := sc.from()
			q = `SELECT COUNT(*) FROM ` + from
		}
		err = s.ro.QueryRow(q, sc.search).Scan(&all)
		return all, 0, err
	}
	if sc.favorites {
		err = s.ro.QueryRow(`SELECT COUNT(*), COALESCE(SUM(read = 0 AND published > `+sc.window.since()+`), 0)
			FROM items WHERE favorite_at > 0`).Scan(&all, &unread)
	} else {
		out := make(map[int64]bool) // the folders left out of All
		for _, f := range fs {
			if !f.InAll {
				out[f.ID] = true
			}
		}
		for _, n := range ns {
			if sc.feed > 0 && n.ID != sc.feed || sc.folder > 0 && n.FolderID != sc.folder ||
				sc.feed+sc.folder == 0 && out[n.FolderID] {
				continue
			}
			all, unread = all+n.All, unread+n.Unread
		}
	}
	if sc.unread { // the read ones it keeps add to what it lists, not to the unread
		all = unread
		if kept := sc.keptFrom(); kept != "" && err == nil {
			var n int
			err = s.ro.QueryRow(`SELECT COUNT(*) FROM ` + kept).Scan(&n)
			all += n
		}
	}
	return all, unread, err
}

// newerCount counts the items at or before the (published, id) cursor in the newest-first order: the
// number shown on the pages before it.
func (s *store) newerCount(sc scope, pub, id int64) (int, error) {
	from, sid := sc.from()
	const newer = ` AND (i.published > ?2 OR (i.published = ?2 AND i.id >= ?3))`
	q := `SELECT COUNT(*) FROM ` + from + newer
	if kept := sc.keptFrom(); kept != "" {
		q = `SELECT (` + q + `) + (SELECT COUNT(*) FROM ` + kept + newer + `)`
	}
	var n int
	err := s.ro.QueryRow(q, sid, pub, id).Scan(&n)
	return n, err
}

// cursorAt returns the (published, id) of the item at position n, counting from 0 in the newest-first
// order: the cursor of the page that starts after it.
func (s *store) cursorAt(sc scope, n int) (pub, id int64, err error) {
	from, sid := sc.from()
	q := `SELECT i.published, i.id FROM ` + from + ` ORDER BY i.published DESC, i.id DESC LIMIT 1 OFFSET ?2`
	if kept := sc.keptFrom(); kept != "" {
		q = `SELECT i.published, i.id FROM ` + from + ` UNION ALL SELECT i.published, i.id FROM ` + kept +
			` ORDER BY 1 DESC, 2 DESC LIMIT 1 OFFSET ?2`
	}
	err = s.ro.QueryRow(q, sid, n).Scan(&pub, &id)
	return pub, id, err
}

// markRead marks one item read and returns its link.
func (s *store) markRead(id int64) (string, error) {
	var link string
	err := s.db.QueryRow(`UPDATE items SET read = 1 WHERE id = ? RETURNING link`, id).Scan(&link)
	return link, err
}

// markFolderRead marks a folder's unread items read, older ones too, up to maxID, so items that arrived after the
// page was shown stay unread.
func (s *store) markFolderRead(folder, maxID int64) error {
	_, err := s.db.Exec(`UPDATE items SET read = 1 WHERE read = 0 AND id <= ?2
		AND feed_id IN (SELECT id FROM feeds WHERE folder_id = ?1)`, folder, maxID)
	return err
}

// moveUnreadWindow moves the day window's start to a unix time, the longer windows' as far (window.since), and the
// feeds' unread counts with them: the unread items a window leaves behind no longer count in it, and those it takes
// back in, should the clock have gone back, count again. The day's count here, the longer ones' in the trigger the
// new start sets off (unread_long_windows). One transaction on the write connection, which the triggers work through
// too, so a count can't drift.
func (s *store) moveUnreadWindow(start int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var at int64
	if err := tx.QueryRow(`SELECT at FROM unread_since`).Scan(&at); err != nil || at == start {
		return err
	}
	lo, hi, sign := at, start, -1 // forward: the ones published in (at, start] leave
	if start < at {
		lo, hi, sign = start, at, 1 // back: those in (start, at] return
	}
	if _, err := tx.Exec(windowMoved(dayWindow, "?1", "?2", "?3"), lo, hi, sign); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE unread_since SET at = ?`, start); err != nil {
		return err
	}
	return tx.Commit()
}

// longWindowMoved is the trigger's statement that moves a longer window's count with the start, from OLD.at to NEW.at.
func longWindowMoved(wi window) string {
	return windowMoved(wi, `MIN(OLD.at, NEW.at)`, `MAX(OLD.at, NEW.at)`, `iif(NEW.at < OLD.at, 1, -1)`)
}

// windowMoved is the statement that moves window wi's count as its start moves: the unread items published in
// (lo, hi] of the day's starts, taken back by the window's offset, leave it (sign -1, forward) or return (1, back).
// SQLite takes a sum past an integer's range on as a real: lo may be the lowest.
func windowMoved(wi window, lo, hi, sign string) string {
	off := windowOffset(windows[wi].length)
	in := `read = 0 AND published > ` + lo + off + ` AND published <= ` + hi + off
	return `UPDATE feeds SET ` + wi.col() + ` = ` + wi.col() + ` + ` + sign + ` *
    (SELECT COUNT(*) FROM items WHERE feed_id = feeds.id AND ` + in + `)
    WHERE id IN (SELECT feed_id FROM items WHERE ` + in + `)`
}

func (s *store) maxItemID() (int64, error) {
	var id int64
	err := s.ro.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM items`).Scan(&id)
	return id, err
}

// feedCountsQuery lists every feed with its folder, title, items and unread ones in a window, which the feeds keep
// themselves (countTriggers), and whether it's failing: it never reads an item.
func feedCountsQuery(wi window) string {
	return `SELECT id, COALESCE(folder_id, 0), title, errors > 0, total, ` + wi.col() + ` FROM feeds`
}

// folders returns every folder, A to Z, with its unread count in a window for its chip; every feed with its counts,
// for the feeds' addresses and a page's own counts (counts); and All's unread, for its chip.
func (s *store) folders(wi window) (fs []folder, ns []feedName, allUnread int, err error) {
	rows, err := s.ro.Query(`SELECT id, name, in_all FROM folders ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, nil, 0, err
	}
	for rows.Next() {
		var f folder
		if err := rows.Scan(&f.ID, &f.Name, &f.InAll); err != nil {
			rows.Close()
			return nil, nil, 0, err
		}
		fs = append(fs, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, 0, err
	}
	if rows, err = s.ro.Query(feedCountsQuery(wi)); err != nil {
		return nil, nil, 0, err
	}
	at := make(map[int64]int, len(fs)) // folder id → its place in fs
	for i, f := range fs {
		at[f.ID] = i
	}
	for rows.Next() {
		var n feedName
		if err := rows.Scan(&n.ID, &n.FolderID, &n.Title, &n.Failing, &n.All, &n.Unread); err != nil {
			rows.Close()
			return nil, nil, 0, err
		}
		if i, ok := at[n.FolderID]; ok {
			fs[i].Unread += n.Unread
		}
		ns = append(ns, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, 0, err
	}
	_, allUnread, err = s.counts(scope{window: wi}, fs, ns)
	return fs, ns, allUnread, err
}

// feedList returns every feed, failing ones first, then by folder and title, A to Z; or only feed id when id > 0.
// Their unread counts are a window's.
func (s *store) feedList(id int64, wi window) ([]feedRow, error) {
	rows, err := s.ro.Query(`SELECT f.id, COALESCE(f.folder_id, 0), COALESCE(fo.name, ''), f.title, f.url, f.site,
		  f.last_error, f.interval, f.next_check, f.last_ok, f.errors, f.`+wi.col()+`,
		  EXISTS (SELECT 1 FROM items i WHERE i.feed_id = f.id AND i.read = 0), f.last_new
		FROM feeds f LEFT JOIN folders fo ON fo.id = f.folder_id
		WHERE ?1 = 0 OR f.id = ?1
		ORDER BY f.errors = 0, fo.name COLLATE NOCASE, f.title COLLATE NOCASE`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var fs []feedRow
	now := time.Now().Unix()
	for rows.Next() {
		var f feedRow
		err := rows.Scan(&f.ID, &f.FolderID, &f.Folder, &f.Title, &f.URL, &f.Site, &f.LastError, &f.Interval, &f.Next,
			&f.LastOK, &f.Errors, &f.Unread, &f.HasUnread, &f.LastNew)
		if err != nil {
			return nil, err
		}
		f.Quiet = f.Errors == 0 && f.LastOK > 0 && f.LastNew > 0 && now-f.LastNew >= int64(quietAfter/time.Second)
		fs = append(fs, f)
	}
	return fs, rows.Err()
}

// feedTotals counts every feed, every unread article in a window, in All or not, the read ones of that window, and
// the feeds whose last check failed. The read ones are the window's articles less its unread: the feeds keep their
// unread counts themselves, and the window's articles are counted from the newest-first index alone, so no article
// is read for it. One statement, so the two agree.
func (s *store) feedTotals(wi window) (t totals, err error) {
	var inWindow int
	in := `(SELECT COUNT(*) FROM items WHERE published > ` + wi.since() + `)`
	if wi == monthWindow { // nearly every article: the feeds' totals less the few before it, 12 times as fast
		in = `COALESCE(SUM(total), 0) - (SELECT COUNT(*) FROM items WHERE published <= ` + wi.since() + `)`
	}
	err = s.ro.QueryRow(`SELECT COUNT(*), COALESCE(SUM(`+wi.col()+`), 0), COALESCE(SUM(errors > 0), 0), `+in+`,
		COALESCE(SUM(errors = 0 AND last_ok > 0 AND last_new > 0 AND last_new <= ?1), 0) FROM feeds`,
		time.Now().Add(-quietAfter).Unix()).Scan(&t.Feeds, &t.Unread, &t.Failing, &inWindow, &t.Quiet)
	t.Read = max(0, inWindow-t.Unread)
	return t, err
}

// refreshFolder makes the working feeds of one folder due now, or of every folder for 0. Failing feeds keep their
// backoff: rechecking them would only make Refresh wait for their timeouts.
func (s *store) refreshFolder(folder int64) error {
	_, err := s.db.Exec(`UPDATE feeds SET next_check = 0 WHERE errors = 0 AND (?1 = 0 OR folder_id = ?1)`, folder)
	return err
}

// dueFailing makes every failing feed due now (Settings › Check failing feeds).
func (s *store) dueFailing() error {
	_, err := s.db.Exec(`UPDATE feeds SET next_check = 0 WHERE errors > 0`)
	return err
}

// dueAgain makes feeds due now, those that had no answer while Courant's internet was down, once it's back: each by
// its id, while it keeps the next check given, so one checked since keeps that check's. It says how many.
func (s *store) dueAgain(next map[int64]int64) (int64, error) {
	if len(next) == 0 {
		return 0, nil
	}
	args := make([]any, 0, 2*len(next))
	for id, at := range next {
		args = append(args, id, at)
	}
	res, err := s.db.Exec(`UPDATE feeds SET next_check = 0 WHERE (id, next_check) IN (VALUES (?, ?)`+
		strings.Repeat(", (?, ?)", len(next)-1)+`)`, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// itemLink is one item's article address, without marking it read.
func (s *store) itemLink(id int64) (link string, err error) {
	err = s.ro.QueryRow(`SELECT link FROM items WHERE id = ?`, id).Scan(&link)
	return link, err
}

// itemImage is one item's image address, for the image cache to fetch.
func (s *store) itemImage(id int64) (image string, err error) {
	err = s.ro.QueryRow(`SELECT image FROM items WHERE id = ?`, id).Scan(&image)
	return image, err
}

// prune deletes items published before a unix time, read or not, but not the favorites, nor an undated item its
// feed still offers.
func (s *store) prune(before int64) error {
	_, err := s.db.Exec(`DELETE FROM items WHERE published < ? AND seen = 0 AND favorite_at = 0`, before)
	return err
}

// setFavorite makes an item one of the favorites, or takes it out again.
func (s *store) setFavorite(id int64, on bool) error {
	at := int64(0)
	if on {
		at = time.Now().Unix()
	}
	_, err := s.db.Exec(`UPDATE items SET favorite_at = ? WHERE id = ?`, at, id)
	return err
}

// addFavorites puts favorites back, each under the feed that has its address, and returns how many became one and
// how many were left out for having no such feed here. It only adds: an article that is a favorite already stays as
// it is, one that is here becomes a favorite and keeps the text it has, and one that is gone, as any older than
// keepFor, comes back as the file has it, read. All of them or, after an error, none.
func (s *store) addFavorites(favs []favorite) (added, missing int, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	feeds := map[string]int64{} // by address; 0 for one that isn't here
	for _, f := range favs {
		feed, known := feeds[f.FeedURL]
		if !known {
			if err := tx.QueryRow(`SELECT id FROM feeds WHERE url = ?`, f.FeedURL).Scan(&feed); err != nil &&
				!errors.Is(err, sql.ErrNoRows) {
				return 0, 0, err
			}
			feeds[f.FeedURL] = feed
		}
		if feed == 0 {
			missing++
			continue
		}
		// By its link first, as one link is one article (addItems).
		var id, at int64
		err := tx.QueryRow(`SELECT id, favorite_at FROM items WHERE feed_id = ?1 AND (guid = ?2 OR link = ?3)
			ORDER BY link = ?3 DESC LIMIT 1`, feed, f.GUID, f.Link).Scan(&id, &at)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			_, err = tx.Exec(`INSERT INTO items (feed_id, guid, title, link, summary, image, published, read, favorite_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?)`, feed, f.GUID, f.Title, f.Link, f.Summary, f.Image, f.Published, f.At)
		case err == nil && at == 0:
			_, err = tx.Exec(`UPDATE items SET favorite_at = ? WHERE id = ?`, f.At, id)
		case err == nil:
			continue
		}
		if err != nil {
			return 0, 0, err
		}
		added++
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return added, missing, nil
}
