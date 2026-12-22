package main

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Saved searches: a search kept with Favorites, in the sidebar's Saved card and the Saved tab's menu, with an address
// of its own. Its page lists what it finds as the search does: all of it, read or not, newest first, with how many it
// found; nothing is counted on any other page. The bookmark beside the search bar's words keeps the words and folder
// in the box, and filled, on the search or on the saved search's own page, lets the search go.

// searchesTable keeps each saved search's words (searchText) and the folder it searches, 0 for all. A folder that
// goes leaves its searches searching all of them, as a search's address does with a folder that's gone; where the
// same words search all of them already, that one stays, with its id, and the folder's goes. The trigger is made anew
// at each start, so a database with an older one has this one.
const searchesTable = `
CREATE TABLE IF NOT EXISTS searches (
  id        INTEGER PRIMARY KEY AUTOINCREMENT, -- never one a removed search had: a page still open names it
  words     TEXT NOT NULL,
  folder_id INTEGER NOT NULL DEFAULT 0,
  UNIQUE (words, folder_id)
);
DROP TRIGGER IF EXISTS searches_folder_gone;
CREATE TRIGGER searches_folder_gone AFTER DELETE ON folders BEGIN
  UPDATE OR IGNORE searches SET folder_id = 0 WHERE folder_id = OLD.id;
  DELETE FROM searches WHERE folder_id = OLD.id;
END;
`

// savedSearch is a saved search as the sidebar and the Saved tab's menu show it.
type savedSearch struct {
	ID, FolderID int64
	Words        string // what it searches for, as saved, which its row shows
	Folder       string // the folder it searches, "" for all of them
	Slug, Path   string // its address, /search/<slug> (withSearchSlugs)
}

// searchText is a search box's words as Courant searches for them and keeps them: one space between words, and the
// first searchChars characters, as the field takes (maxlength). false for a NUL, which FTS5 can't take in a term (it
// ends a quoted one: "unterminated string").
func searchText(q string) (string, bool) {
	if strings.ContainsRune(q, 0) {
		return "", false
	}
	q = strings.Join(strings.Fields(q), " ")
	if n := 0; len(q) > searchChars {
		for i := range q {
			if n == searchChars {
				return strings.TrimSpace(q[:i]), true
			}
			n++
		}
	}
	return q, true
}

// searchList returns the saved searches, A to Z by their words, those of all folders before those of one, with the
// name of the folder each searches. A folder id that names none, as no folder that goes leaves (searchesTable), is all.
func (s *store) searchList() ([]savedSearch, error) {
	rows, err := s.ro.Query(`SELECT s.id, s.words, COALESCE(fo.id, 0), COALESCE(fo.name, '')
		FROM searches s LEFT JOIN folders fo ON fo.id = s.folder_id
		ORDER BY s.words COLLATE NOCASE, fo.name COLLATE NOCASE, s.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ss []savedSearch
	for rows.Next() {
		var x savedSearch
		if err := rows.Scan(&x.ID, &x.Words, &x.FolderID, &x.Folder); err != nil {
			return nil, err
		}
		ss = append(ss, x)
	}
	return ss, rows.Err()
}

// saveSearch keeps a search, its words and the folder it searches (0, or one that's gone, for all), and returns its
// id; one kept already keeps its own. One transaction on the write connection, so a folder can't go between the look
// and the insert.
func (s *store) saveSearch(words string, folder int64) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var ok bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM folders WHERE id = ?)`, folder).Scan(&ok); err != nil {
		return 0, err
	}
	if !ok {
		folder = 0
	}
	var id int64
	err = tx.QueryRow(`SELECT id FROM searches WHERE words = ? AND folder_id = ?`, words, folder).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRow(`INSERT INTO searches (words, folder_id) VALUES (?, ?) RETURNING id`, words, folder).Scan(&id)
	}
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// removeSearch lets a saved search go if words and folder are still its own, and says whether it's gone: also one gone
// already; not one with other words or another folder, which stays.
func (s *store) removeSearch(id int64, words string, folder int64) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM searches WHERE id = ? AND words = ? AND folder_id = ?`, id, words, folder)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err == nil, err
	}
	var kept bool
	err = s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM searches WHERE id = ?)`, id).Scan(&kept)
	return !kept, err
}

// plainSearch is the search page's address for words and a folder (0 for all), with back, the page the search was
// opened on, where there is one, as the search bar's Enter makes it.
func plainSearch(words string, folder int64, back string) string {
	v := url.Values{}
	if words != "" {
		v.Set("q", words)
	}
	if folder > 0 {
		v.Set("folder", strconv.FormatInt(folder, 10))
	}
	if back != "" {
		v.Set("back", back)
	}
	if len(v) == 0 {
		return "/search"
	}
	return "/search?" + v.Encode()
}

// withSearchSlugs gives every saved search its address, /search/<slug>: its words made a slug as a folder's name is,
// -2, -3 … added to one that's taken. In searchList's order, so the numbering stays the same from page to page.
func withSearchSlugs(ss []savedSearch) {
	taken := map[string]bool{}
	for i := range ss {
		base := slug(ss[i].Words)
		s := base
		for n := 2; taken[s]; n++ {
			s = fmt.Sprintf("%s-%d", base, n)
		}
		taken[s] = true
		ss[i].Slug, ss[i].Path = s, "/search/"+s
	}
}

// saveSearch is the search bar's bookmark: it keeps the words and the folder in the box, and goes to the saved
// search's page, which closes to where the search would have (back); one kept already goes there too. Words with nothing to look for, as only ones to
// leave out, go back to the search.
func (w *web) saveSearch(rw http.ResponseWriter, r *http.Request) {
	q, ok := searchText(r.FormValue("q"))
	if !ok {
		http.Error(rw, "Bad search.", http.StatusBadRequest)
		return
	}
	folder, _ := strconv.ParseInt(r.FormValue("folder"), 10, 64)
	if folder < 0 {
		folder = 0
	}
	if ftsQuery(q) == "" {
		http.Redirect(rw, r, plainSearch(q, folder, ""), http.StatusSeeOther)
		return
	}
	id, err := w.st.saveSearch(q, folder)
	if err != nil {
		w.fail(rw, err)
		return
	}
	ss, err := w.st.searchList()
	if err != nil {
		w.fail(rw, err)
		return
	}
	withSearchSlugs(ss)
	for _, x := range ss {
		if x.ID == id {
			if r.FormValue("back") != "" { // the page the search was opened on: the saved search closes to it too
				x.Path += "?" + url.Values{"back": {back(r)}}.Encode()
			}
			http.Redirect(rw, r, x.Path, http.StatusSeeOther)
			return
		}
	}
	home(rw, r) // removed on another page in the meantime
}

// removeSearch is the filled bookmark: it lets a saved search go and goes on (after), to the search it was tapped on,
// its bookmark empty again, or from the saved search's own page, gone with it, to the search of the same words and
// folder (page.Plain); one gone already goes on all the same. No script follows the typing, so it stays filled while
// the box gets other words or another folder: tapped then, it keeps the saved search and searches those, as Enter
// does. A page from before the bookmark was in the search form sends back, not after.
func (w *web) removeSearch(rw http.ResponseWriter, r *http.Request) {
	q, ok := searchText(r.FormValue("q"))
	if !ok {
		http.Error(rw, "Bad search.", http.StatusBadRequest)
		return
	}
	folder, _ := strconv.ParseInt(r.FormValue("folder"), 10, 64)
	if folder < 0 {
		folder = 0
	}
	gone := true
	if id, ok := pathID(r); ok {
		var err error
		if gone, err = w.st.removeSearch(id, q, folder); err != nil {
			w.fail(rw, err)
			return
		}
	}
	to := back(r)
	if !gone {
		to = plainSearch(q, folder, r.FormValue("back"))
	} else if after := r.FormValue("after"); after != "" {
		to = localPath(after)
	}
	http.Redirect(rw, r, to, http.StatusSeeOther)
}
