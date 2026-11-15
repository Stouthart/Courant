package main

import (
	"database/sql"
	"errors"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const schema = `
CREATE TABLE IF NOT EXISTS folders (
  id     INTEGER PRIMARY KEY,
  name   TEXT NOT NULL UNIQUE,
  in_all INTEGER NOT NULL DEFAULT 1 -- 0: its articles are left out of All
);
CREATE TABLE IF NOT EXISTS feeds (
  id         INTEGER PRIMARY KEY,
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
  last_ok    INTEGER NOT NULL DEFAULT 0     -- unix time
);
CREATE TABLE IF NOT EXISTS items (
  id        INTEGER PRIMARY KEY,
  feed_id   INTEGER NOT NULL REFERENCES feeds (id) ON DELETE CASCADE,
  guid      TEXT NOT NULL,
  title     TEXT NOT NULL,
  link      TEXT NOT NULL,
  summary   TEXT NOT NULL,
  image     TEXT NOT NULL,
  published INTEGER NOT NULL,
  read      INTEGER NOT NULL DEFAULT 0,
  UNIQUE (feed_id, guid)
);
-- The article pages, newest first, read or not.
DROP INDEX IF EXISTS items_unread;
CREATE INDEX IF NOT EXISTS items_newest ON items (published DESC, id DESC);
-- The unread counts per feed and per folder: without it SQLite walks all unread items for each (20 ms → 0.3 ms).
CREATE INDEX IF NOT EXISTS items_feed_unread ON items (feed_id) WHERE read = 0;
CREATE INDEX IF NOT EXISTS feeds_folder ON feeds (folder_id);
-- Folder names are unique however they're capitalised, so Tech and tech can't both exist.
CREATE UNIQUE INDEX IF NOT EXISTS folders_name_nocase ON folders (name COLLATE NOCASE);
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
	Read                              bool
}

// card is an item as the article page shows it.
type card struct {
	ID        int64
	FeedID    int64
	Feed      string
	FeedPath  string // the feed's own page, /<folder>/<feed>, set by the web side
	Title     string
	Summary   string
	Image     string
	Published int64
	Read      bool
}

// scope narrows the article pages to a folder or a single feed; both 0 is everything.
type scope struct{ folder, feed int64 }

// feedName is a feed as its address needs it.
type feedName struct {
	ID, FolderID int64
	Title        string
}

type folder struct {
	ID     int64
	Name   string
	Slug   string // its address, /<slug>, set by withSlugs
	Unread int
}

// feedRow is a feed as the feeds page shows it; FolderID is 0 for none. Path is its article page, set by the web side.
type feedRow struct {
	ID, FolderID                              int64
	Folder, Title, URL, Site, LastError, Path string
	Interval, Next, LastOK                    int64
	Errors, Unread                            int
}

// folderRow is a folder as the feeds page lists it.
type folderRow struct {
	ID    int64
	Name  string
	InAll bool // false: its articles are left out of All
	Feeds int
}

func openStore(path string) (*store, error) {
	db, err := sql.Open("sqlite", "file:"+path+
		"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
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
	if _, err := db.Exec(`DELETE FROM folders WHERE NOT EXISTS (SELECT 1 FROM feeds WHERE folder_id = folders.id)`); err != nil {
		db.Close()
		return nil, err
	}
	ro, err := sql.Open("sqlite", "file:"+path+"?_pragma=query_only(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		db.Close()
		return nil, err
	}
	ro.SetMaxOpenConns(4)
	return &store{db, ro}, nil
}

// migrate adds the columns a database made by an older Courant lacks: CREATE TABLE IF NOT EXISTS leaves an
// existing table as it is.
func migrate(db *sql.DB) error {
	var has bool
	err := db.QueryRow(`SELECT COUNT(*) > 0 FROM pragma_table_info('folders') WHERE name = 'in_all'`).Scan(&has)
	if err != nil || has {
		return err
	}
	_, err = db.Exec(`ALTER TABLE folders ADD COLUMN in_all INTEGER NOT NULL DEFAULT 1`)
	return err
}

func (s *store) close() error {
	s.ro.Close()
	return s.db.Close()
}

// folderID returns the id of the folder with this name, however it's capitalised, creating it if needed; an empty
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
	err = s.db.QueryRow(`INSERT INTO feeds (folder_id, title, url, site) VALUES (?, ?, ?, ?)
		ON CONFLICT (url) DO NOTHING RETURNING id`, folder, title, url, site).Scan(&id)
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
// older items arriving read. SQLite's UPDATE reads the old row in every expression, so url = ?3 compares with it.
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
		title = ?2, url = ?3, folder_id = ?4
		WHERE id = ?1`, id, title, url, folder)
	if err != nil || old == folder {
		return err
	}
	return s.dropIfEmpty(old)
}

// removeFeed deletes a feed and, through the foreign key, its items; its folder goes too when it was the last feed
// in it.
func (s *store) removeFeed(id int64) error {
	var folder sql.NullInt64
	err := s.db.QueryRow(`DELETE FROM feeds WHERE id = ? RETURNING folder_id`, id).Scan(&folder)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // already gone
	}
	if err != nil {
		return err
	}
	return s.dropIfEmpty(folder)
}

// dropIfEmpty deletes a folder no feed is in any more: a folder exists for its feeds.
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
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE
}

func (s *store) dueFeeds(now int64) ([]feed, error) {
	rows, err := s.ro.Query(`SELECT `+feedColumns+` FROM feeds WHERE next_check <= ? ORDER BY next_check`, now)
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

// saveFeed stores a feed's state after a check. A moved URL is kept only if no other feed has it already.
func (s *store) saveFeed(f feed, next int64) error {
	_, err := s.db.Exec(`UPDATE feeds SET
		url = CASE WHEN EXISTS (SELECT 1 FROM feeds WHERE url = ?2 AND id <> ?1) THEN url ELSE ?2 END,
		etag = ?3, modified = ?4, hash = ?5, interval = ?6, next_check = ?7, errors = ?8, last_error = ?9,
		last_ok = ?10
		WHERE id = ?1`, f.ID, f.URL, f.ETag, f.Modified, f.Hash, f.Interval, next, f.Errors, f.LastError, f.LastOK)
	return err
}

// addItems stores the items a feed doesn't have yet and returns how many that were. An item it has already gets
// the image the feed offers now, if it offers one, so a better choice of image reaches the cards on screen too.
func (s *store) addItems(feedID int64, items []newItem) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	insert, err := tx.Prepare(`INSERT INTO items (feed_id, guid, title, link, summary, image, published, read)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (feed_id, guid) DO NOTHING`)
	if err != nil {
		return 0, err
	}
	defer insert.Close()
	update, err := tx.Prepare(`UPDATE items SET image = ?1 WHERE feed_id = ?2 AND guid = ?3 AND image <> ?1`)
	if err != nil {
		return 0, err
	}
	defer update.Close()
	added := 0
	for _, it := range items {
		res, err := insert.Exec(feedID, it.GUID, it.Title, it.Link, it.Summary, it.Image, it.Published, it.Read)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			added++
		} else if it.Image != "" {
			if _, err := update.Exec(it.Image, feedID, it.GUID); err != nil {
				return 0, err
			}
		}
	}
	return added, tx.Commit()
}

// hasItem tells whether a feed's item is stored already.
func (s *store) hasItem(feedID int64, guid string) bool {
	var one int
	return s.ro.QueryRow(`SELECT 1 FROM items WHERE feed_id = ? AND guid = ?`, feedID, guid).Scan(&one) == nil
}

// inScope is the WHERE part shared by the article queries: in the scope's folder (?1) and feed (?2), read or not.
// All, both 0, has only the feeds shownInAll.
const inScope = `(?1 = 0 OR f.folder_id = ?1) AND (?2 = 0 OR i.feed_id = ?2) AND (?1 + ?2 > 0 OR ` + shownInAll + `)`

// shownInAll is true for a feed (f) that has no folder, or whose folder is in All.
const shownInAll = `f.folder_id IS NULL OR f.folder_id NOT IN (SELECT id FROM folders WHERE in_all = 0)`

// articles returns a scope's items, read or not, newest first, older than the (published, id) cursor.
func (s *store) articles(sc scope, beforePub, beforeID int64, limit int) ([]card, error) {
	rows, err := s.ro.Query(`SELECT i.id, i.feed_id, f.title, i.title, i.summary, i.image, i.published, i.read
		FROM items i JOIN feeds f ON f.id = i.feed_id
		WHERE `+inScope+` AND (i.published < ?3 OR (i.published = ?3 AND i.id < ?4))
		ORDER BY i.published DESC, i.id DESC LIMIT ?5`, sc.folder, sc.feed, beforePub, beforeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cs []card
	for rows.Next() {
		var c card
		if err := rows.Scan(&c.ID, &c.FeedID, &c.Feed, &c.Title, &c.Summary, &c.Image, &c.Published, &c.Read); err != nil {
			return nil, err
		}
		cs = append(cs, c)
	}
	return cs, rows.Err()
}

// counts counts a scope's items and the unread ones among them; the folder chips have their counts from folders.
func (s *store) counts(sc scope) (all, unread int, err error) {
	err = s.ro.QueryRow(`SELECT COUNT(*), COALESCE(SUM(i.read = 0), 0) FROM items i JOIN feeds f ON f.id = i.feed_id
		WHERE `+inScope, sc.folder, sc.feed).Scan(&all, &unread)
	return all, unread, err
}

// newerCount counts the items at or before the (published, id) cursor in the newest-first order: the
// number shown on the pages before it.
func (s *store) newerCount(sc scope, pub, id int64) (int, error) {
	var n int
	err := s.ro.QueryRow(`SELECT COUNT(*) FROM items i JOIN feeds f ON f.id = i.feed_id
		WHERE `+inScope+` AND (i.published > ?3 OR (i.published = ?3 AND i.id >= ?4))`,
		sc.folder, sc.feed, pub, id).Scan(&n)
	return n, err
}

// cursorAt returns the (published, id) of the item at position n, counting from 0 in the newest-first
// order: the cursor of the page that starts after it.
func (s *store) cursorAt(sc scope, n int) (pub, id int64, err error) {
	err = s.ro.QueryRow(`SELECT i.published, i.id FROM items i JOIN feeds f ON f.id = i.feed_id
		WHERE `+inScope+` ORDER BY i.published DESC, i.id DESC LIMIT 1 OFFSET ?3`, sc.folder, sc.feed, n).
		Scan(&pub, &id)
	return pub, id, err
}

// feedNames returns every feed's id, folder and title, for their addresses.
func (s *store) feedNames() ([]feedName, error) {
	rows, err := s.ro.Query(`SELECT id, COALESCE(folder_id, 0), title FROM feeds`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ns []feedName
	for rows.Next() {
		var n feedName
		if err := rows.Scan(&n.ID, &n.FolderID, &n.Title); err != nil {
			return nil, err
		}
		ns = append(ns, n)
	}
	return ns, rows.Err()
}

// markRead marks one item read and returns its link.
func (s *store) markRead(id int64) (string, error) {
	var link string
	err := s.db.QueryRow(`UPDATE items SET read = 1 WHERE id = ? RETURNING link`, id).Scan(&link)
	return link, err
}

// markAllRead marks a scope's unread items read up to maxID, so items that arrived after the page was shown stay
// unread.
func (s *store) markAllRead(sc scope, maxID int64) error {
	_, err := s.db.Exec(`UPDATE items SET read = 1 WHERE read = 0 AND id <= ?3
		AND (?1 = 0 OR feed_id IN (SELECT id FROM feeds WHERE folder_id = ?1)) AND (?2 = 0 OR feed_id = ?2)
		AND (?1 + ?2 > 0 OR feed_id IN (SELECT f.id FROM feeds f WHERE `+shownInAll+`))`,
		sc.folder, sc.feed, maxID)
	return err
}

func (s *store) maxItemID() (int64, error) {
	var id int64
	err := s.ro.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM items`).Scan(&id)
	return id, err
}

// folders returns every folder with its unread count, A to Z, plus All's unread total.
func (s *store) folders() ([]folder, int, error) {
	rows, err := s.ro.Query(`SELECT fo.id, fo.name, COUNT(i.id)
		FROM folders fo
		LEFT JOIN feeds f ON f.folder_id = fo.id
		LEFT JOIN items i ON i.feed_id = f.id AND i.read = 0
		GROUP BY fo.id ORDER BY fo.name COLLATE NOCASE`)
	if err != nil {
		return nil, 0, err
	}
	var fs []folder
	for rows.Next() {
		var f folder
		if err := rows.Scan(&f.ID, &f.Name, &f.Unread); err != nil {
			rows.Close()
			return nil, 0, err
		}
		fs = append(fs, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var total int
	err = s.ro.QueryRow(`SELECT COUNT(*) FROM items i JOIN feeds f ON f.id = i.feed_id WHERE i.read = 0 AND (` +
		shownInAll + `)`).Scan(&total)
	return fs, total, err
}

// feedList returns every feed, failing ones first, then by folder and title, A to Z; or only feed id when id > 0.
func (s *store) feedList(id int64) ([]feedRow, error) {
	rows, err := s.ro.Query(`SELECT f.id, COALESCE(f.folder_id, 0), COALESCE(fo.name, ''), f.title, f.url, f.site,
		  f.last_error, f.interval, f.next_check, f.last_ok, f.errors,
		  (SELECT COUNT(*) FROM items i WHERE i.feed_id = f.id AND i.read = 0)
		FROM feeds f LEFT JOIN folders fo ON fo.id = f.folder_id
		WHERE ?1 = 0 OR f.id = ?1
		ORDER BY f.errors = 0, fo.name COLLATE NOCASE, f.title COLLATE NOCASE`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var fs []feedRow
	for rows.Next() {
		var f feedRow
		err := rows.Scan(&f.ID, &f.FolderID, &f.Folder, &f.Title, &f.URL, &f.Site, &f.LastError, &f.Interval, &f.Next,
			&f.LastOK, &f.Errors, &f.Unread)
		if err != nil {
			return nil, err
		}
		fs = append(fs, f)
	}
	return fs, rows.Err()
}

// refreshAll makes every working feed due now. Failing feeds keep their backoff: rechecking them would only make
// Refresh wait for their timeouts.
func (s *store) refreshAll() error {
	_, err := s.db.Exec(`UPDATE feeds SET next_check = 0 WHERE errors = 0`)
	return err
}

// prune deletes items published before a unix time, read or not.
func (s *store) prune(before int64) error {
	_, err := s.db.Exec(`DELETE FROM items WHERE published < ?`, before)
	return err
}
