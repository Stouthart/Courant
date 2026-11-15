package main

import (
	"bytes"
	"cmp"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"hash/fnv"
	"html/template"
	"io/fs"
	"log"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

//go:embed web
var webFS embed.FS

const (
	pageSize    = 60
	refreshWait = 20 * time.Second // how long Refresh waits for the pass before showing the page
	csp         = "default-src 'self'; img-src * data:; script-src 'none'; base-uri 'none'; " +
		"form-action 'self'; frame-ancestors 'none'"
)

type web struct {
	st      *store
	f       *fetcher
	bk      *backups
	tpl     *template.Template
	static  http.Handler
	cssHash string // style.css's hash, in its address, so a new build's CSS isn't served from the cache
}

// page is what every template gets.
type page struct {
	Title   string
	Parent  string // the page above this one in the breadcrumb, such as Feeds above a feed; "" for none
	V       string
	Theme   string // "light" or "dark" from the device's cookie; "" follows the device
	MarkAll bool   // the device shows Mark all read, a choice in Settings; off unless chosen
	Path    string // where Refresh and Mark all read come back to
	Folder  int64
	Feed    int64 // the one feed shown, or 0
	Folders []folder
	Total   int
	Unread  int
	Count   int // the scope's articles, read or not
	Cards   []card
	From    int // the cards' place in the list: From–To of Count
	To      int
	Newer   string // the page before, "" on the first
	Older   string // the page after, "" on the last
	MaxID   int64
	Feeds   []feedRow
	// The feeds pages.
	FolderList []folderRow
	Edit       feedRow  // the feed an edit page shows
	Sel        int64    // the folder the folder list has selected
	Form       addForm  // the Add form's values, kept after an error
	Choices    []choice // several feeds found on one page, to pick from
	Note       string   // a short confirmation after a change
	Err        string   // what went wrong with a form
	Groups     []group  // the feeds page's folders with their feeds
	Open       string   // the group to show open, from ?open=
	Back       string   // where an edit page's back arrow goes
}

func newWeb(st *store, f *fetcher, bk *backups) *web {
	tpl := template.Must(template.New("").Funcs(template.FuncMap{
		"age": age, "ago": ago, "every": every, "when": when, "num": num,
		"version": func() string { return version },
	}).ParseFS(webFS, "web/*.html"))
	static, err := fs.Sub(webFS, "web/static")
	if err != nil {
		panic(err)
	}
	css, err := fs.ReadFile(static, "style.css")
	if err != nil {
		panic(err)
	}
	h := fnv.New32a()
	h.Write(css)
	return &web{st: st, f: f, bk: bk, tpl: tpl, static: http.FileServerFS(static),
		cssHash: fmt.Sprintf("%08x", h.Sum32())}
}

func (w *web) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", w.index)
	mux.HandleFunc("GET /{slug}", w.index)        // a folder; the fixed paths below are more specific and win
	mux.HandleFunc("GET /{slug}/{feed}", w.index) // one feed of a folder, or of /all for a feed in none
	mux.HandleFunc("GET /read/{id}", w.read)
	mux.HandleFunc("POST /read-all", w.readAll)
	mux.HandleFunc("POST /refresh", w.refresh)
	mux.HandleFunc("GET /feeds", w.feeds)
	mux.HandleFunc("GET /feeds.opml", w.exportFeeds)
	mux.HandleFunc("POST /feeds/add", w.addFeed)
	mux.HandleFunc("POST /feeds/import", w.importFeeds)
	mux.HandleFunc("GET /feeds/{id}", w.editFeed)
	mux.HandleFunc("POST /feeds/{id}", w.saveFeed)
	mux.HandleFunc("POST /feeds/{id}/check", w.checkFeed)
	mux.HandleFunc("POST /feeds/{id}/remove", w.removeFeed)
	mux.HandleFunc("POST /folders/{id}/rename", w.renameFolder)
	mux.HandleFunc("POST /folders/{id}/all", w.folderInAll)
	mux.HandleFunc("GET /settings", w.settings)
	mux.HandleFunc("POST /settings/theme", w.setTheme)
	mux.HandleFunc("POST /settings/markall", w.setMarkAll)
	// One level of files: /static/{file} is more specific than /{slug}/{feed}, where a /static/ prefix would clash.
	mux.Handle("GET /static/{file}", http.StripPrefix("/static", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		// The stylesheet's address carries its hash, so a browser may keep it for good; icons and the manifest a day.
		if r.URL.Path == "/style.css" && r.URL.Query().Get("v") == w.cssHash {
			rw.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			rw.Header().Set("Cache-Control", "public, max-age=86400")
		}
		w.static.ServeHTTP(rw, r) // a missing file stays a 404: an image or stylesheet shouldn't get a page
	})))
	mux.HandleFunc("GET /", home) // any other address
	return http.NewCrossOriginProtection().Handler(headers(gzipped(mux)))
}

// headers adds the security headers every response gets: no scripts at all, and no referrer to the sites.
func headers(h http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		hd := rw.Header()
		hd.Set("Content-Security-Policy", csp)
		hd.Set("Referrer-Policy", "no-referrer")
		hd.Set("X-Content-Type-Options", "nosniff")
		h.ServeHTTP(rw, r)
	})
}

func (w *web) index(rw http.ResponseWriter, r *http.Request) {
	pub, id := int64(math.MaxInt64), int64(math.MaxInt64)
	if b := r.URL.Query().Get("before"); b != "" {
		p, i, _ := strings.Cut(b, "-")
		var err1, err2 error
		pub, err1 = strconv.ParseInt(p, 10, 64)
		id, err2 = strconv.ParseInt(i, 10, 64)
		if err1 != nil || err2 != nil {
			http.Error(rw, "Bad page cursor.", http.StatusBadRequest)
			return
		}
	}

	p := page{Title: "All", Path: "/"}
	var err error
	if p.Folders, p.Total, err = w.st.folders(); err != nil {
		w.fail(rw, err)
		return
	}
	withSlugs(p.Folders)
	names, err := w.st.feedNames()
	if err != nil {
		w.fail(rw, err)
		return
	}
	paths := feedPaths(p.Folders, names)

	var sc scope
	if s := r.PathValue("slug"); s != "" {
		want, feedSlug := slug(s), r.PathValue("feed")
		found := want == "all" && feedSlug != "" // /all only holds the feeds in no folder
		for _, fo := range p.Folders {
			if fo.Slug == want {
				p.Folder, p.Title, p.Path, found = fo.ID, fo.Name, "/"+fo.Slug, true
				break
			}
		}
		if !found {
			home(rw, r)
			return
		}
		sc.folder = p.Folder
		if feedSlug != "" {
			wantFeed := slug(feedSlug)
			for fid, a := range paths {
				if a.FolderID == p.Folder && a.Slug == wantFeed {
					p.Feed, p.Parent, p.Title, p.Path = fid, p.Title, a.Title, a.Path
				}
			}
			if p.Feed == 0 {
				home(rw, r)
				return
			}
			sc.feed = p.Feed
		}
		if r.URL.Path != p.Path { // /Apple or /music/Synthtopia → the address as written
			u := *r.URL
			u.Path = p.Path
			http.Redirect(rw, r, u.String(), http.StatusMovedPermanently)
			return
		}
	}
	if p.Count, p.Unread, err = w.st.counts(sc); err != nil {
		w.fail(rw, err)
		return
	}
	if p.Cards, err = w.st.articles(sc, pub, id, pageSize+1); err != nil {
		w.fail(rw, err)
		return
	}
	for i := range p.Cards {
		p.Cards[i].FeedPath = paths[p.Cards[i].FeedID].Path
	}
	if len(p.Cards) > pageSize {
		last := p.Cards[pageSize-1]
		p.Older = fmt.Sprintf("%s?before=%d-%d", p.Path, last.Published, last.ID)
		p.Cards = p.Cards[:pageSize]
	}
	// Where this page sits: the items before the cursor are the pages before it.
	offset := 0
	if pub != math.MaxInt64 {
		if offset, err = w.st.newerCount(sc, pub, id); err != nil {
			w.fail(rw, err)
			return
		}
	}
	p.From, p.To = offset+1, offset+len(p.Cards)
	if offset > 0 {
		p.Newer = p.Path
		if offset > pageSize { // the page before starts after the item at offset-pageSize-1
			switch cp, ci, err := w.st.cursorAt(sc, offset-pageSize-1); {
			case err == nil:
				p.Newer = fmt.Sprintf("%s?before=%d-%d", p.Path, cp, ci)
			case !errors.Is(err, sql.ErrNoRows):
				w.fail(rw, err)
				return
			}
		}
	}
	if p.MaxID, err = w.st.maxItemID(); err != nil {
		w.fail(rw, err)
		return
	}
	w.render(rw, r, "index", p)
}

// read marks an item read and sends the browser on to the article.
func (w *web) read(rw http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		home(rw, r)
		return
	}
	link, err := w.st.markRead(id)
	if errors.Is(err, sql.ErrNoRows) { // pruned since the page was shown
		home(rw, r)
		return
	}
	if err != nil {
		w.fail(rw, err)
		return
	}
	http.Redirect(rw, r, link, http.StatusSeeOther)
}

func (w *web) readAll(rw http.ResponseWriter, r *http.Request) {
	fid, err1 := strconv.ParseInt(r.FormValue("folder"), 10, 64)
	maxID, err2 := strconv.ParseInt(r.FormValue("max"), 10, 64)
	feed, err3 := strconv.ParseInt(cmp.Or(r.FormValue("feed"), "0"), 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || fid < 0 || feed < 0 || maxID < 0 { // never All by mistake
		http.Error(rw, "Bad form.", http.StatusBadRequest)
		return
	}
	if err := w.st.markAllRead(scope{fid, feed}, maxID); err != nil {
		w.fail(rw, err)
		return
	}
	http.Redirect(rw, r, back(r), http.StatusSeeOther)
}

func (w *web) refresh(rw http.ResponseWriter, r *http.Request) {
	if err := w.f.refresh(refreshWait); err != nil {
		w.fail(rw, err)
		return
	}
	http.Redirect(rw, r, back(r), http.StatusSeeOther)
}

func (w *web) settings(rw http.ResponseWriter, r *http.Request) {
	w.render(rw, r, "settings", page{Title: "Settings", Path: "/settings"})
}

// setTheme saves Appearance, so each device keeps its own choice; System forgets it.
func (w *web) setTheme(rw http.ResponseWriter, r *http.Request) {
	switch v := r.FormValue("theme"); v {
	case "light", "dark":
		setChoice(rw, r, "theme", v)
	case "system":
		setChoice(rw, r, "theme", "")
	default:
		http.Error(rw, "Bad form.", http.StatusBadRequest)
		return
	}
	http.Redirect(rw, r, "/settings", http.StatusSeeOther)
}

// setMarkAll saves whether this device shows Mark all read; Off, the default, forgets it.
func (w *web) setMarkAll(rw http.ResponseWriter, r *http.Request) {
	switch r.FormValue("markall") {
	case "on":
		setChoice(rw, r, "markall", "on")
	case "off":
		setChoice(rw, r, "markall", "")
	default:
		http.Error(rw, "Bad form.", http.StatusBadRequest)
		return
	}
	http.Redirect(rw, r, "/settings", http.StatusSeeOther)
}

// setChoice keeps a device's setting in a cookie for ten years; an empty value forgets it.
func setChoice(rw http.ResponseWriter, r *http.Request, name, value string) {
	c := &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: r.TLS != nil, MaxAge: 10 * 365 * 24 * 60 * 60}
	if value == "" {
		c.MaxAge = -1
	}
	http.SetCookie(rw, c)
}

// theme is the device's Appearance choice: "light", "dark", or "" to follow the device.
func theme(r *http.Request) string {
	if c, err := r.Cookie("theme"); err == nil && (c.Value == "light" || c.Value == "dark") {
		return c.Value
	}
	return ""
}

// reserved are the first path segments Courant uses itself, so no folder gets one as its address.
var reserved = map[string]bool{
	"all": true, "feeds": true, "folders": true, "read": true, "read-all": true, "refresh": true, "settings": true,
	"static": true,
}

// slug turns a folder name into its address: lower case, words joined by '-', so "Science & Tech" is science-tech.
func slug(name string) string {
	var b strings.Builder
	gap := false
	for _, c := range strings.ToLower(name) {
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) {
			gap = true
			continue
		}
		if gap && b.Len() > 0 {
			b.WriteByte('-')
		}
		b.WriteRune(c)
		gap = false
	}
	return cmp.Or(b.String(), "folder")
}

// withSlugs gives every folder its own address, adding -2, -3 … to a reserved word or a name that's taken.
// Folders come A to Z, so the numbering stays the same from page to page.
func withSlugs(fs []folder) {
	taken := map[string]bool{}
	for i := range fs {
		base := slug(fs[i].Name)
		s := base
		for n := 2; taken[s] || reserved[s]; n++ {
			s = fmt.Sprintf("%s-%d", base, n)
		}
		taken[s] = true
		fs[i].Slug = s
	}
}

// feedAddr is a feed's own article page: /<folder>/<feed>, or /all/<feed> for a feed in no folder.
type feedAddr struct {
	Path, Slug, Title string
	FolderID          int64
}

// feedPaths gives every feed its address. Folders need their slugs set (withSlugs); a feed's name is unique within
// its folder, adding -2, -3 … in A-to-Z order, so the numbering is the same on every page.
func feedPaths(fs []folder, names []feedName) map[int64]feedAddr {
	folderSlug := map[int64]string{0: "all"}
	for _, f := range fs {
		folderSlug[f.ID] = f.Slug
	}
	names = slices.Clone(names)
	slices.SortFunc(names, func(a, b feedName) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)), cmp.Compare(a.ID, b.ID))
	})
	taken := map[int64]map[string]bool{}
	paths := make(map[int64]feedAddr, len(names))
	for _, n := range names {
		if taken[n.FolderID] == nil {
			taken[n.FolderID] = map[string]bool{}
		}
		base := slug(n.Title)
		s := base
		for i := 2; taken[n.FolderID][s]; i++ {
			s = fmt.Sprintf("%s-%d", base, i)
		}
		taken[n.FolderID][s] = true
		paths[n.ID] = feedAddr{Path: "/" + folderSlug[n.FolderID] + "/" + s, Slug: s, Title: n.Title, FolderID: n.FolderID}
	}
	return paths
}

// home answers an address that leads nowhere (an old bookmark, a renamed folder, a pruned article) with the
// articles at /. The redirect is temporary, so a browser doesn't remember it for a folder made later.
func home(rw http.ResponseWriter, r *http.Request) {
	http.Redirect(rw, r, "/", http.StatusFound)
}

// back is the form's own page to return to; anything that isn't a local path becomes "/". A backslash, which a
// browser reads as a slash, or a tab or line break, which it drops, could turn /…/x into //x, another site.
func back(r *http.Request) string {
	v := r.FormValue("back")
	if !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") || strings.ContainsAny(v, "\\\t\r\n") {
		return "/"
	}
	return v
}

func (w *web) render(rw http.ResponseWriter, r *http.Request, name string, p page) {
	p.V, p.Theme = w.cssHash, theme(r)
	if c, err := r.Cookie("markall"); err == nil && c.Value == "on" {
		p.MarkAll = true
	}
	var buf bytes.Buffer
	if err := w.tpl.ExecuteTemplate(&buf, name, p); err != nil {
		w.fail(rw, err)
		return
	}
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	// no-store, not no-cache: it also keeps the page out of the back/forward cache, so Back shows the feeds as they
	// are now, and an article you opened as read, rather than a snapshot from before.
	rw.Header().Set("Cache-Control", "no-store")
	rw.Write(buf.Bytes())
}

func (w *web) fail(rw http.ResponseWriter, err error) {
	log.Print(err)
	http.Error(rw, "Something went wrong; the log has the details.", http.StatusInternalServerError)
}

// age is how long ago a unix time was, as on the cards: now, 5m, 3h, 2d, then a date.
func age(unix int64) string {
	d := time.Since(time.Unix(unix, 0))
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd", d/(24*time.Hour))
	}
	return time.Unix(unix, 0).Format("2 Jan")
}

// ago is age as a phrase: just now, 5m ago, a date.
func ago(unix int64) string {
	switch a := age(unix); {
	case a == "now":
		return "just now"
	case time.Since(time.Unix(unix, 0)) < 7*24*time.Hour:
		return a + " ago"
	default:
		return a
	}
}

// num writes a count with thousands separators: 1,197.
func num(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// every formats an interval in seconds: 15m, 1h 30m, 6h.
func every(sec int64) string {
	d := time.Duration(max(sec, 60)) * time.Second
	h, m := d/time.Hour, d%time.Hour/time.Minute
	switch {
	case h == 0:
		return fmt.Sprintf("%dm", m)
	case m == 0:
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dh %dm", h, m)
}

// when formats the next check: due, in 5m, in 2h.
func when(unix int64) string {
	d := time.Until(time.Unix(unix, 0))
	if d <= 0 {
		return "due"
	}
	return "in " + every(int64(d/time.Second))
}
