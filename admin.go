package main

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The feeds pages manage the subscriptions: add, edit, move, check and remove feeds, rename and remove folders,
// export and import OPML, and the favorites as RSS. Every change that alters the feed list saves an OPML backup
// afterwards.

// addForm is the Add form's input: an address, and a folder chosen or a new one named.
type addForm struct {
	URL       string
	Folder    int64
	NewFolder string
}

// notes are the confirmations a redirect carries as ?msg=…, so a reload doesn't repeat the change.
var notes = map[string]string{
	"added": "Feed added.", "exists": "You already follow that feed.", "saved": "Saved.", "checked": "Checked.",
	"removed": "Feed removed.", "renamed": "Folder renamed.",
	"adding": "Feed added. Its first check is still under way: its articles come in a moment.", // while it is (editPage)
	"hidden": "That folder is left out of All now.", "shown": "That folder is in All again.",
	"marked": "Folder marked as read.",
}

func note(r *http.Request) string {
	q := r.URL.Query()
	if q.Get("msg") == "imported" {
		n, err := strconv.Atoi(q.Get("n"))
		switch {
		case err != nil || n < 0:
			return ""
		case n == 1:
			return "Imported 1 new feed."
		}
		return fmt.Sprintf("Imported %d new feeds.", n)
	}
	if q.Get("msg") == "favorites" { // n new ones; those left out for their feed, and for having no address
		n, err1 := strconv.Atoi(q.Get("n"))
		skipped, err2 := strconv.Atoi(q.Get("skipped"))
		nolink, err3 := strconv.Atoi(q.Get("nolink"))
		if err1 != nil || err2 != nil || err3 != nil || n < 0 || skipped < 0 || nolink < 0 {
			return ""
		}
		s := fmt.Sprintf("Imported %d new favorites.", n)
		if n == 1 {
			s = "Imported 1 new favorite."
		}
		switch skipped {
		case 0:
		case 1:
			s += " 1 skipped: its feed isn't in Courant."
		default:
			s += fmt.Sprintf(" %d skipped: their feeds aren't in Courant.", skipped)
		}
		if nolink > 0 {
			s += fmt.Sprintf(" %d skipped: no address to open.", nolink)
		}
		return s
	}
	return notes[q.Get("msg")]
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

// group is a folder on the feeds page with its feeds, failing ones first. Key is its anchor and ?open= value.
type group struct {
	Key, Name              string
	ID                     int64 // 0 for the feeds without a folder
	InAll                  bool  // false: its articles are left out of All
	Feeds                  []feedRow
	Count, Unread, Failing int
	Quiet                  int  // the feeds that answer and gave no new article for quietAfter
	HasUnread              bool // any of its feeds has an unread article, older ones too: Mark as read shows
}

// groupKey names a folder's group: folder-<id>, or no-folder.
func groupKey(folderID int64) string {
	if folderID == 0 {
		return "no-folder"
	}
	return fmt.Sprintf("folder-%d", folderID)
}

// pageHere is a feeds page's own address, for Settings to come back to (SettingsLink): its path and query, as the
// open folder, less the one-time note (msg, n, skipped, nolink), which would show again; after a post (an error shown on the page), its
// path alone, as the post's own address is no page.
func pageHere(r *http.Request, path string) string {
	if r.Method != http.MethodGet || r.URL.Path != path {
		return path
	}
	q := r.URL.Query()
	q.Del("msg")
	q.Del("n")
	q.Del("skipped")
	q.Del("nolink")
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

// feedsPage is the Feeds page's content: one group per folder, A to Z, then the feeds without one. Handlers add a
// note, an error or choices before rendering it.
func (w *web) feedsPage(r *http.Request) (page, error) {
	p := page{Title: "Feeds", Path: "/feeds", Here: pageHere(r, "/feeds"), Note: note(r), Open: r.URL.Query().Get("open"),
		Settings: true}
	// What an import did shows in its own card, where the page comes back to, not at the top, out of sight.
	switch r.URL.Query().Get("msg") {
	case "imported":
		p.OPMLNote, p.Note = p.Note, ""
	case "favorites":
		p.FavNote, p.Note = p.Note, ""
	}
	_, _, err := w.side(&p)
	if err != nil {
		return p, err
	}
	if p.Feeds, err = w.st.feedList(0); err != nil {
		return p, err
	}
	if p.FolderList, err = w.st.folderList(); err != nil {
		return p, err
	}
	// Mark read in a folder goes up to the newest article this page knew of: one arriving after it stays unread.
	if p.MaxID, err = w.st.maxItemID(); err != nil {
		return p, err
	}
	// Each feed's name opens its articles, at the address the article pages give it.
	fs := make([]folder, len(p.FolderList))
	for i, fo := range p.FolderList {
		fs[i] = folder{ID: fo.ID, Name: fo.Name}
	}
	withSlugs(fs)
	names := make([]feedName, len(p.Feeds))
	for i, f := range p.Feeds {
		names[i] = feedName{ID: f.ID, FolderID: f.FolderID, Title: f.Title}
	}
	paths := feedPaths(fs, byTitle(names))
	for i := range p.Feeds {
		p.Feeds[i].Path = paths[p.Feeds[i].ID].Path
	}
	p.QuietDays = int(quietAfter / (24 * time.Hour))
	byFolder := map[int64][]feedRow{}
	for _, f := range p.Feeds {
		byFolder[f.FolderID] = append(byFolder[f.FolderID], f)
	}
	add := func(id int64, name string, inAll bool) {
		g := group{Key: groupKey(id), Name: name, ID: id, InAll: inAll, Feeds: byFolder[id], Count: len(byFolder[id])}
		for _, f := range g.Feeds {
			g.Unread += f.Unread
			g.HasUnread = g.HasUnread || f.HasUnread
			if f.Errors > 0 {
				g.Failing++
			}
			if f.Quiet {
				g.Quiet++
			}
		}
		p.Groups = append(p.Groups, g)
		if p.Open == "" && g.Failing > 0 { // one folder opens: the one ?open= names, else the first that fails
			p.Open = g.Key
		}
	}
	for _, fo := range p.FolderList {
		add(fo.ID, fo.Name, fo.InAll)
	}
	if len(byFolder[0]) > 0 {
		add(0, "No folder", true)
	}
	return p, nil
}

func (w *web) feeds(rw http.ResponseWriter, r *http.Request) {
	p, err := w.feedsPage(r)
	if err != nil {
		w.fail(rw, err)
		return
	}
	w.render(rw, r, "feeds", p)
}

// errNoFolder is a form naming a folder that was removed after the form was shown.
var errNoFolder = errors.New("That folder isn't there any more; choose another.")

// folderOf turns the form's folder fields into a folder id: a new name wins over the list's choice; 0 is none.
func (w *web) folderOf(r *http.Request) (sql.NullInt64, error) {
	if name := short(r.FormValue("newfolder"), maxName); name != "" {
		return w.st.folderID(name)
	}
	id, _ := strconv.ParseInt(r.FormValue("folder"), 10, 64)
	if id <= 0 {
		return sql.NullInt64{}, nil
	}
	if ok, err := w.st.folderExists(id); err != nil || !ok {
		return sql.NullInt64{}, cmp.Or(err, errNoFolder)
	}
	return sql.NullInt64{Int64: id, Valid: true}, nil
}

// addWait is how long Add feed takes at most, finding the feed and waiting for its first check: under the minute
// after which the server ends an answer, so it always gets to say the feed was added. A test's is shorter.
var addWait = 50 * time.Second

// addFeed adds what was pasted: a feed, or the feed its page advertises. Several feeds on one page come back as
// choices; the new feed is checked at once, so its articles are there when its page opens, or, when that check takes
// longer than addWait leaves, come a moment later, as its page says.
func (w *web) addFeed(rw http.ResponseWriter, r *http.Request) {
	start := time.Now()
	form := addForm{URL: strings.TrimSpace(r.FormValue("url")), NewFolder: short(r.FormValue("newfolder"), maxName)}
	form.Folder, _ = strconv.ParseInt(r.FormValue("folder"), 10, 64)
	again := func(msg string, choices []choice) {
		p, err := w.feedsPage(r)
		if err != nil {
			w.fail(rw, err)
			return
		}
		p.Err, p.Choices, p.Form, p.Sel = msg, choices, form, form.Folder
		w.render(rw, r, "feeds", p)
	}
	if form.URL == "" {
		again("Paste a feed or site address.", nil)
		return
	}
	if len(form.URL) > maxAddr {
		again("That address is too long.", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	fnd, err := w.f.findFeed(ctx, form.URL)
	if err != nil {
		again(err.Error(), nil)
		return
	}
	if len(fnd.Choices) > 0 {
		again("", fnd.Choices)
		return
	}
	fid, err := w.folderOf(r)
	if errors.Is(err, errNoFolder) {
		again(err.Error(), nil)
		return
	} else if err != nil {
		w.fail(rw, err)
		return
	}
	id, added, err := w.st.addFeed(fid, fnd.Title, fnd.URL, fnd.Site)
	if err != nil {
		w.fail(rw, err)
		return
	}
	if !added {
		if err := w.st.dropIfEmpty(fid); err != nil { // a new folder the feed didn't go to
			w.fail(rw, err)
			return
		}
		http.Redirect(rw, r, fmt.Sprintf("/feeds/%d?msg=exists", id), http.StatusSeeOther)
		return
	}
	w.bk.later() // off this answer's path, which has addWait to keep: a slow drive doesn't hold it up
	checked, msg := make(chan error, 1), "added"
	go func() { checked <- w.f.checkNow(id) }() // seen through, whether or not this answer waits for it
	select {
	case err := <-checked:
		if err != nil {
			w.fail(rw, err)
			return
		}
	case <-time.After(max(0, addWait-time.Since(start))):
		msg = "adding"
	}
	http.Redirect(rw, r, fmt.Sprintf("/feeds/%d?msg=%s", id, msg), http.StatusSeeOther)
}

// editPage is one feed's page: its name, folder and address to change, its status, Check now and Remove.
func (w *web) editPage(r *http.Request, id int64) (page, error) {
	fs, err := w.st.feedList(id)
	if err != nil {
		return page{}, err
	}
	if len(fs) == 0 {
		return page{}, sql.ErrNoRows
	}
	p := page{Title: fs[0].Title, Parent: "Feeds", Path: fmt.Sprintf("/feeds/%d", id), Edit: fs[0], Sel: fs[0].FolderID,
		Note: note(r), Settings: true,
		Back: fmt.Sprintf("/feeds?open=%s#feed-%d", groupKey(fs[0].FolderID), id)}
	p.Up, p.Here = p.Back, pageHere(r, p.Path)
	// Added, its first check still under way (addFeed): said only while it is. Once the feed has been checked, well
	// or not, a reload of that address says it was added, as its status below then tells the rest.
	if r.URL.Query().Get("msg") == "adding" && (fs[0].LastOK > 0 || fs[0].Errors > 0) {
		p.Note = notes["added"]
	}
	if _, _, err = w.side(&p); err != nil {
		return p, err
	}
	p.FolderList, err = w.st.folderList()
	return p, err
}

func (w *web) editFeed(rw http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		home(rw, r)
		return
	}
	p, err := w.editPage(r, id)
	if errors.Is(err, sql.ErrNoRows) {
		http.Redirect(rw, r, "/feeds", http.StatusFound)
		return
	}
	if err != nil {
		w.fail(rw, err)
		return
	}
	w.render(rw, r, "feed", p)
}

// saveFeed stores a new name, folder or address. A new address is checked at once, like a new feed.
func (w *web) saveFeed(rw http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		home(rw, r)
		return
	}
	p, err := w.editPage(r, id)
	if errors.Is(err, sql.ErrNoRows) { // removed meanwhile, in another tab: as editFeed
		http.Redirect(rw, r, "/feeds", http.StatusSeeOther)
		return
	} else if err != nil {
		w.fail(rw, err)
		return
	}
	again := func(msg string) {
		p.Err, p.Note = msg, ""
		w.render(rw, r, "feed", p)
	}
	title, addr := short(r.FormValue("title"), maxName), strings.TrimSpace(r.FormValue("url"))
	if title == "" {
		again("The feed needs a name.")
		return
	}
	if len(addr) > maxAddr {
		again("The feed address is too long.")
		return
	}
	if addr = resolve(nil, addr); addr == "" {
		again("The feed address must start with http:// or https://.")
		return
	}
	fid, err := w.folderOf(r)
	if errors.Is(err, errNoFolder) {
		again(err.Error())
		return
	} else if err != nil {
		w.fail(rw, err)
		return
	}
	// A check of this feed under way would save the old address over the new one when it ends: wait for it.
	m := w.f.feedLock(id)
	m.Lock()
	err = w.st.updateFeed(id, title, addr, fid)
	m.Unlock()
	if isUnique(err) {
		if err := w.st.dropIfEmpty(fid); err != nil { // a new folder the feed didn't go to
			w.fail(rw, err)
			return
		}
		again("Another feed already has that address.")
		return
	} else if err != nil {
		w.fail(rw, err)
		return
	}
	w.bk.save()
	if addr != p.Edit.URL {
		if err := w.f.checkNow(id); err != nil && !errors.Is(err, sql.ErrNoRows) { // as checkFeed
			w.fail(rw, err)
			return
		}
	}
	http.Redirect(rw, r, fmt.Sprintf("/feeds/%d?msg=saved", id), http.StatusSeeOther)
}

func (w *web) checkFeed(rw http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		home(rw, r)
		return
	}
	if err := w.f.checkNow(id); err != nil && !errors.Is(err, sql.ErrNoRows) {
		w.fail(rw, err)
		return
	}
	http.Redirect(rw, r, fmt.Sprintf("/feeds/%d?msg=checked", id), http.StatusSeeOther)
}

// checkFailing checks every failing feed again now (Settings › Check failing feeds), as Check now does one, waiting
// up to refreshWait as Refresh does, and goes back to Settings: its Feeds card counts what still fails, or says
// Checking… while the check goes on.
func (w *web) checkFailing(rw http.ResponseWriter, r *http.Request) {
	if _, err := w.f.recheckFailing().wait(refreshWait); err != nil {
		w.fail(rw, err)
		return
	}
	http.Redirect(rw, r, toSettings(r), http.StatusSeeOther)
}

// removeFeed deletes a feed and its articles, but only with the form's confirmation box checked.
func (w *web) removeFeed(rw http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		home(rw, r)
		return
	}
	if r.FormValue("sure") != "yes" {
		http.Redirect(rw, r, fmt.Sprintf("/feeds/%d", id), http.StatusSeeOther)
		return
	}
	key := "" // the folder it was in, to show open afterwards
	if fs, err := w.st.feedList(id); err == nil && len(fs) > 0 {
		key = groupKey(fs[0].FolderID)
	}
	if err := w.st.removeFeed(id); err != nil {
		w.fail(rw, err)
		return
	}
	w.bk.save()
	http.Redirect(rw, r, fmt.Sprintf("/feeds?msg=removed&open=%s#%s", key, key), http.StatusSeeOther)
}

func (w *web) renameFolder(rw http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	name := short(r.FormValue("name"), maxName)
	if !ok || name == "" {
		http.Redirect(rw, r, "/feeds", http.StatusSeeOther)
		return
	}
	if err := w.st.renameFolder(id, name); isUnique(err) {
		p, err := w.feedsPage(r)
		if err != nil {
			w.fail(rw, err)
			return
		}
		p.Err, p.Open = fmt.Sprintf("There's already a folder called %s.", name), groupKey(id)
		w.render(rw, r, "feeds", p)
		return
	} else if err != nil {
		w.fail(rw, err)
		return
	}
	w.bk.save()
	key := groupKey(id)
	http.Redirect(rw, r, fmt.Sprintf("/feeds?msg=renamed&open=%s#%s", key, key), http.StatusSeeOther)
}

// folderInAll shows a folder's articles in All (in=1), or leaves them out (in=0). OPML has no place for it, so a
// backup doesn't keep it.
func (w *web) folderInAll(rw http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	in := r.FormValue("in")
	if !ok || in != "0" && in != "1" {
		http.Redirect(rw, r, "/feeds", http.StatusSeeOther)
		return
	}
	if err := w.st.setInAll(id, in == "1"); err != nil {
		w.fail(rw, err)
		return
	}
	msg, key := "hidden", groupKey(id)
	if in == "1" {
		msg = "shown"
	}
	http.Redirect(rw, r, fmt.Sprintf("/feeds?msg=%s&open=%s#%s", msg, key, key), http.StatusSeeOther)
}

// download sends a file to save under name, whole. Typed as bytes, not as what it holds: Safari takes a feed's type
// (application/rss+xml) for a feed to subscribe to and, having no reader for it, offers the App Store rather than the
// download. Both exports go the same way.
func download(rw http.ResponseWriter, name string, file []byte) {
	rw.Header().Set("Cache-Control", "no-store")
	rw.Header().Set("Content-Type", "application/octet-stream")
	rw.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	rw.Write(file)
}

// maxImport is the most an OPML or a favorites file may be, as a logo's (maxLogo), where a real file has kilobytes:
// a larger one is refused, none of it parsed. maxFeeds is the most feeds one OPML upload may add, as each is fetched
// from then on: 2 MB of the barest outlines would be 35,000.
const (
	maxImport = 2 << 20
	maxFeeds  = 1000
)

// upload reads the file an import's form sent as field, maxImport at most, with only the form around it on top. When
// there's none, or too much, it says so on the Feeds page, in red, as for anything else there, and returns false.
func (w *web) upload(rw http.ResponseWriter, r *http.Request, field, what string) ([]byte, bool) {
	refuse := func(msg string) { w.refuse(rw, r, msg) }
	r.Body = http.MaxBytesReader(rw, r.Body, maxImport+(64<<10))
	file, _, err := r.FormFile(field)
	if err != nil {
		if tooLarge := (*http.MaxBytesError)(nil); errors.As(err, &tooLarge) {
			refuse("That file is too large (over 2 MB).")
		} else {
			refuse("Choose " + what + " to import.")
		}
		return nil, false
	}
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, maxImport+1))
	switch {
	case err != nil:
		w.fail(rw, err)
		return nil, false
	case len(b) > maxImport:
		refuse("That file is too large (over 2 MB).")
		return nil, false
	}
	return b, true
}

// refuse shows the Feeds page with what was wrong with an import's file.
func (w *web) refuse(rw http.ResponseWriter, r *http.Request, msg string) {
	p, err := w.feedsPage(r)
	if err != nil {
		w.fail(rw, err)
		return
	}
	p.Err = msg
	w.render(rw, r, "feeds", p)
}

// exportFeeds downloads the feed list as OPML, the same as a backup.
func (w *web) exportFeeds(rw http.ResponseWriter, r *http.Request) {
	var buf bytes.Buffer
	if err := writeOPML(&buf, w.st); err != nil {
		w.fail(rw, err)
		return
	}
	download(rw, "courant-"+time.Now().Format("2006-01-02")+".opml", buf.Bytes())
}

// importFeeds adds the feeds in an uploaded OPML file; feeds already there stay as they are, and the new ones are
// checked in the next pass, within a minute.
func (w *web) importFeeds(rw http.ResponseWriter, r *http.Request) {
	file, ok := w.upload(rw, r, "opml", "an OPML file")
	if !ok {
		return
	}
	n, err := readOPML(w.st, bytes.NewReader(file), maxFeeds)
	if bad := (badFile{}); errors.As(err, &bad) {
		w.refuse(rw, r, "That file isn't OPML: "+err.Error())
		return
	} else if errors.Is(err, errTooMany) {
		w.refuse(rw, r, "That file has too many feeds for one import (over 1,000).")
		return
	} else if err != nil {
		w.fail(rw, err)
		return
	}
	if n > 0 {
		w.bk.save()
	}
	http.Redirect(rw, r, fmt.Sprintf("/feeds?msg=imported&n=%d#opml", n), http.StatusSeeOther)
}

// exportFavorites downloads the favorites as an RSS file, its channel linking to the Favorites page it came from.
func (w *web) exportFavorites(rw http.ResponseWriter, r *http.Request) {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	file, err := favoritesRSS(w.st, scheme+"://"+r.Host+"/favorites")
	if err != nil {
		w.fail(rw, err)
		return
	}
	download(rw, "courant-favorites-"+time.Now().Format("2006-01-02")+".rss", file)
}

// importFavorites puts the favorites of an uploaded RSS file back: only the ones that aren't favorites yet, each
// under its own feed, and none whose feed isn't here (readFavorites).
func (w *web) importFavorites(rw http.ResponseWriter, r *http.Request) {
	file, ok := w.upload(rw, r, "rss", "an RSS file of favorites")
	if !ok {
		return
	}
	n, skipped, nolink, err := readFavorites(w.st, bytes.NewReader(file), time.Now())
	if bad := (badFile{}); errors.As(err, &bad) {
		w.refuse(rw, r, "That file isn't RSS: "+err.Error())
		return
	} else if errors.Is(err, errTooMany) {
		w.refuse(rw, r, "That file has too many favorites for one import (over 2,000).")
		return
	} else if err != nil {
		w.fail(rw, err)
		return
	}
	http.Redirect(rw, r, fmt.Sprintf("/feeds?msg=favorites&n=%d&skipped=%d&nolink=%d#favorites", n, skipped, nolink),
		http.StatusSeeOther)
}
