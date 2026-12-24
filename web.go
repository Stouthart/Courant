package main

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"hash/fnv"
	"html/template"
	"io"
	"io/fs"
	"log"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

//go:embed web
var webFS embed.FS

const (
	pageSize = 60
	// eagerImages are a page's first images, loaded at once, not lazily: a wide screen's first row (six cards at most
	// beside the sidebar), a tablet's first screen.
	eagerImages = 6
	refreshWait = 20 * time.Second // how long Refresh waits for the pass before showing the page
	csp         = "default-src 'self'; img-src * data:; script-src 'none'; base-uri 'none'; " +
		"form-action 'self'; frame-ancestors 'none'"
)

type web struct {
	st            *store
	f             *fetcher
	bk            *backups
	img           *imageCache // nil: the cards show their images from the sites
	logo          *logoStore  // nil: no logo, and no Logo card in Settings
	favicon       []byte      // the tab's icon, also at /favicon.ico
	tpl           *template.Template
	static        http.Handler
	assetHash     string            // all static files' hash, in their addresses, so a new build's stylesheet or icon isn't cached
	etags         map[string]string // each static file's own hash, by its name: its ETag
	auth          *auth             // the login; nil: none, as in the tests that don't test it
	secureCookies bool              // an HTTPS reverse proxy in front of plain HTTP
}

// page is what every template gets.
type page struct {
	Title      string
	Parent     string // the page above this one in the breadcrumb, such as Feeds above a feed; "" for none
	Up         string // where Parent links: a feed's folder, or Feeds from a feed's edit page
	V          string
	Theme      string // "light" or "dark" from the browser's cookie; "" follows the system
	Path       string // where Refresh comes back to
	Folder     int64
	Feed       int64  // the one feed shown, or 0
	Favorites  bool   // the Favorites page
	HideRead   bool   // the browser hides read articles (Settings), and this page leaves them out
	Window     window // how long an unread article counts in this browser (Settings), set by side
	NewTab     bool   // the browser opens an article in a new tab (Settings)
	List       bool   // the browser shows the articles as a list, not as cards (Settings, or the header's toggle)
	FeedCount  int    // All's or a folder's feeds, which its heading counts; 0 elsewhere
	NoFeeds    bool   // not one feed yet: an empty list says where to add the first
	SiteImages bool   // the browser has its images from the sites, not from Courant (Settings)
	Search     bool   // the search page; Folder is the folder it searches, 0 for all
	Query      string // its words, as typed; on a saved search's page, its words, in its search form as on the search's
	Savable    bool   // the search has words to look for, so the bookmark shows beside them, as on a saved search's
	Kept       int64  // and the saved search of those words and that folder, which the filled bookmark lets go; 0 for none
	Saved      int64  // the saved search shown; Folder is the folder it searches, 0 for all
	Plain      string // and the search of its words and folder, where its bookmark goes once it lets it go
	Close      string // where its magnifier closes it, or a saved search's page, to: the folder it searches, or All
	NextChip   string // the chips either side of this page's, for the keys K and J (neighbors); "" for none
	PrevChip   string
	Here       string // this page's address, with its cursor, for the hearts on its cards to come back to
	Folders    []folder
	Searches   []savedSearch        // the saved searches, A to Z, under Favorites in the Saved card and menu
	Kids       map[int64][]sideFeed // each folder's feeds, A to Z, under its row in the sidebar
	Total      int
	Unread     int
	Count      int // the scope's articles, read or not
	Cards      []card
	From       int // the cards' place in the list: From–To of Count
	To         int
	Newer      string // the page before, "" on the first
	Older      string // the page after, "" on the last
	MaxID      int64
	Feeds      []feedRow
	// The feeds pages.
	FolderList []folderRow
	Edit       feedRow    // the feed an edit page shows
	Sel        int64      // the folder the folder list has selected
	Form       addForm    // the Add form's values, kept after an error
	Choices    []choice   // several feeds found on one page, to pick from
	Note       string     // a short confirmation after a change
	OPMLNote   string     // an OPML import's, shown in its own card on the Feeds page
	FavNote    string     // and a favorites import's, in its
	Err        string     // what went wrong with a form
	Groups     []group    // the feeds page's folders with their feeds
	QuietDays  int        // how many days without a new article make a feed quiet (quietAfter), for its note
	Open       string     // the group to show open, from ?open=
	Back       string     // where an edit page's back arrow goes, or the page a search was opened on
	Totals     totals     // the Settings page's Feeds card
	Checking   bool       // and its Check failing feeds, its pass waiting or running
	Cache      *cacheInfo // and its Images card; nil without a cache
	LogoCard   bool       // and its Logo card, while there's a place for the logo
	LogoV      string     // the logo's address, shown or not; "" for none
	LogoOn     bool       // it shows in this browser
	LogoIs     string     // its type and size
	Logo       string     // the logo's address while it shows in the sidebar; "" for none
	Failing    int        // the feeds whose last check failed: the gear and the sidebar's Settings say so
	Settings   bool       // Settings or a feeds page: the sidebar's Settings is the chosen row, no folder is
	Setup      setupView  // the setup page's code
	Sec        secView    // and Settings' Security card, while there is a login
}

// SettingsLink is the way to Settings, with a way back to this page; on Settings itself, that way back, so a second
// press closes it, as its back arrow does. On a search opened from Settings it is the Settings page the search closes
// to, as it was: from one to the other and again, the address stays the same, where each would hold the one before.
func (p page) SettingsLink() string {
	if p.Path == "/settings" {
		return p.Back
	}
	if p.Search || p.Saved > 0 {
		if to, err := url.Parse(p.Close); err == nil && to.Path == "/settings" {
			return p.Close
		}
	}
	here := p.Here
	if here == "" {
		here = p.Path
	}
	return "/settings?back=" + url.QueryEscape(here)
}

// Origin is where a saved search opened from this page closes to (its back): this page, or on a search or a saved
// search, where that one closes to, so going from one to the next still closes to the page the first was opened on.
func (p page) Origin() string {
	switch {
	case p.Search || p.Saved > 0:
		return p.Close
	case p.Here != "":
		return p.Here
	}
	return p.Path
}

// side reads what the sidebar and the chips show, on every page: the folders with their unread counts in the
// browser's window (Unread for, which it sets on the page) and, under each, its feeds; All's count, the saved
// searches (no count: each would be a search on every page), and the feeds failing, which turn the way to Settings to
// the warning color. The feeds come back too, A to Z, with their addresses, which the article pages go on with.
func (w *web) side(p *page, r *http.Request) ([]feedName, map[int64]feedAddr, error) {
	p.Window = unreadFor(r)
	fs, names, total, err := w.st.folders(p.Window)
	if err != nil {
		return nil, nil, err
	}
	if p.Searches, err = w.st.searchList(); err != nil {
		return nil, nil, err
	}
	withSearchSlugs(p.Searches)
	withSlugs(fs)
	names = byTitle(names)
	paths := feedPaths(fs, names)
	p.Folders, p.Total, p.Kids = fs, total, map[int64][]sideFeed{}
	for _, n := range names {
		if n.Failing {
			p.Failing++
		}
		if n.FolderID != 0 { // a feed in no folder has no row: All has them, and its page is /all/<feed>
			p.Kids[n.FolderID] = append(p.Kids[n.FolderID], sideFeed{n.ID, n.Title, paths[n.ID].Path, n.Unread})
		}
	}
	return names, paths, nil
}

// sideFeed is a feed's row in the sidebar, under its folder's.
type sideFeed struct {
	ID          int64
	Title, Path string
	Unread      int
}

func newWeb(st *store, f *fetcher, bk *backups) *web {
	tpl := template.Must(template.New("").Funcs(template.FuncMap{
		"age": age, "ago": ago, "every": every, "when": when, "num": num, "size": size,
		"version": func() string { return version },
	}).ParseFS(webFS, "web/*.html"))
	static, err := fs.Sub(webFS, "web/static")
	if err != nil {
		panic(err)
	}
	h := fnv.New32a()
	etags := map[string]string{}
	if err := fs.WalkDir(static, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(static, path)
		h.Write([]byte(path))
		h.Write(b)
		one := fnv.New32a() // the file's own, for its ETag
		one.Write(b)
		etags[path] = fmt.Sprintf("%08x", one.Sum32())
		return err
	}); err != nil {
		panic(err)
	}
	favicon, err := fs.ReadFile(static, "favicon.png")
	if err != nil {
		panic(err)
	}
	return &web{st: st, f: f, bk: bk, tpl: tpl, static: http.FileServerFS(static), favicon: favicon,
		assetHash: fmt.Sprintf("%08x", h.Sum32()), etags: etags}
}

func (w *web) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", w.index)
	mux.HandleFunc("GET /favorites", w.index)
	mux.HandleFunc("GET /favourites", movedToFavorites) // the address before the US spelling: bookmarks
	mux.HandleFunc("POST /favourites/{id}", w.favorite) // a heart on a page still open from before it, taken as it is
	mux.HandleFunc("GET /search", w.index)
	mux.HandleFunc("GET /search/{saved}", w.index) // a saved search, more specific than a folder's feed
	mux.HandleFunc("POST /searches", w.saveSearch)
	mux.HandleFunc("POST /searches/{id}/remove", w.removeSearch)
	mux.HandleFunc("GET /{slug}", w.index)        // a folder; the fixed paths below are more specific and win
	mux.HandleFunc("GET /{slug}/{feed}", w.index) // one feed of a folder, or of /all for a feed in none
	mux.HandleFunc("GET /read/{id}", w.read)
	mux.HandleFunc("POST /read-all", w.readAll)
	mux.HandleFunc("GET /favorites.rss", w.exportFavorites)
	mux.HandleFunc("POST /favorites/import", w.importFavorites) // more specific than a favorite's {id}, so it wins
	mux.HandleFunc("POST /favorites/{id}", w.favorite)
	mux.HandleFunc("POST /refresh", w.refresh)
	mux.HandleFunc("GET /feeds", w.feeds)
	mux.HandleFunc("GET /feeds.opml", w.exportFeeds)
	mux.HandleFunc("POST /feeds/add", w.addFeed)
	mux.HandleFunc("POST /feeds/import", w.importFeeds)
	mux.HandleFunc("POST /feeds/check-failing", w.checkFailing)
	mux.HandleFunc("GET /feeds/{id}", w.editFeed)
	mux.HandleFunc("POST /feeds/{id}", w.saveFeed)
	mux.HandleFunc("POST /feeds/{id}/check", w.checkFeed)
	mux.HandleFunc("POST /feeds/{id}/remove", w.removeFeed)
	mux.HandleFunc("POST /folders/{id}/rename", w.renameFolder)
	mux.HandleFunc("POST /folders/{id}/all", w.folderInAll)
	mux.HandleFunc("GET /settings", w.settings)
	mux.HandleFunc("POST /settings/theme", w.setTheme)
	mux.HandleFunc("POST /settings/read", w.setRead)
	mux.HandleFunc("POST /settings/unread", w.setUnread)
	mux.HandleFunc("POST /settings/open", w.setOpen)
	mux.HandleFunc("POST /settings/view", w.setView)
	mux.HandleFunc("POST /settings/images", w.setImages)
	if w.auth != nil { // the sign-in, the setup before the first password, and the Security card's two forms
		mux.HandleFunc("GET /login", w.login)
		mux.HandleFunc("POST /login", w.login)
		mux.HandleFunc("GET /setup", w.setup)
		mux.HandleFunc("POST /setup", w.setup)
		mux.HandleFunc("POST /logout", w.logout)
		mux.HandleFunc("POST /settings/password", w.changePassword)
	}
	if w.logo != nil {
		mux.HandleFunc("POST /settings/logo", w.uploadLogo)
		mux.HandleFunc("POST /settings/logo/show", w.showLogo)
		mux.HandleFunc("POST /settings/logo/remove", w.removeLogo)
		mux.HandleFunc("GET /logo", w.serveLogo)
	}
	mux.Handle("GET /img/{id}/{key}", w.img) // without the cache, every address there is a 404
	// One level of files: /static/{file} is more specific than /{slug}/{feed}, where a /static/ prefix would clash.
	files := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		// An address carrying the static files' hash may be kept for good: the next build's has another. The
		// manifest and the icons it names have none, so a browser keeps them a day.
		if r.URL.Query().Get("v") == w.assetHash {
			rw.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			rw.Header().Set("Cache-Control", "public, max-age=86400")
		}
		// The file's own hash as ETag, so a browser that asks again after its day gets a 304, also after a build that
		// changed other files: an embedded file has no time for Last-Modified. Weak, as the logo's: text is gzipped on
		// the way, so the bytes aren't always the same. A missing file gets none.
		if tag, ok := w.etags[strings.TrimPrefix(r.URL.Path, "/")]; ok {
			rw.Header().Set("ETag", `W/"`+tag+`"`)
		}
		w.static.ServeHTTP(rw, r) // a missing file stays a 404: an image or stylesheet shouldn't get a page
	})
	mux.Handle("GET /static/{file}", http.StripPrefix("/static", files))
	// The tab's icon where a browser looks for it first, as Safari does for its tabs, before the page names it: the
	// same PNG. Without it, that address went on to All, and Safari showed a letter.
	mux.HandleFunc("GET /favicon.ico", func(rw http.ResponseWriter, r *http.Request) {
		hd := rw.Header()
		hd.Set("Content-Type", "image/png")
		hd.Set("Cache-Control", "public, max-age=86400")
		hd.Set("ETag", `"`+w.etags["favicon.png"]+`"`) // so asking whether it changed gets a 304
		http.ServeContent(rw, r, "", time.Time{}, bytes.NewReader(w.favicon))
	})
	mux.HandleFunc("GET /", home) // any other address
	// The security headers on every answer, a refused cross-site post's too; then the login, which lets nothing through
	// but the sign-in and the style sheets before a form is read.
	return headers(http.NewCrossOriginProtection().Handler(
		w.guard(smallForms(gzipped(mux), "/feeds/import", "/favorites/import", "/settings/logo"))))
}

// maxForm is the most a form other than an upload may send: far more than any of them does.
const maxForm = 64 << 10

// smallForms reads every posted form but an upload whole before its handler does, 64 KB at most: FormValue would read
// a post of any size (a file part in it even onto the disk, which on the router is its memory) and leave out what it
// couldn't parse. A form too large is refused (413), and one that isn't well-formed (400); the uploads keep their own
// limits.
func smallForms(h http.Handler, uploads ...string) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && !slices.Contains(uploads, r.URL.Path) {
			r.Body = http.MaxBytesReader(rw, r.Body, maxForm)
			// A plain form first: ParseMultipartForm alone would drop its error for ErrNotMultipart. Then the rest of
			// the body, which the multipart parser leaves after the closing boundary: the whole of it counts.
			err := r.ParseForm()
			if err == nil {
				if err = r.ParseMultipartForm(maxForm); errors.Is(err, http.ErrNotMultipart) {
					err = nil
				}
			}
			if err == nil {
				_, err = io.Copy(io.Discard, r.Body)
			}
			_, tooLarge := errors.AsType[*http.MaxBytesError](err)
			switch {
			case tooLarge:
				http.Error(rw, "That form is too large.", http.StatusRequestEntityTooLarge)
				return
			case err != nil:
				http.Error(rw, "Bad form.", http.StatusBadRequest)
				return
			}
		}
		h.ServeHTTP(rw, r)
	})
}

// headers adds the security headers every response gets: no scripts at all, a referrer for Courant itself alone, and
// Courant's pages, images and files for its own pages alone: another site can't embed them, or keep a hold on a page
// it opened (Cross-Origin-Resource-Policy, Cross-Origin-Opener-Policy).
// Not no-referrer: with it a browser sends its forms with Origin: null, and over plain HTTP to an address on the LAN,
// where it sends no Sec-Fetch-Site either, the cross-origin check refuses them: the setup form of a Docker install
// opened at http://<the machine>:8843 among them. A site Courant links to gets no referrer either way. Over HTTPS,
// HSTS: the browser keeps to HTTPS for Courant's name for a year, its other names aside.
func headers(h http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		hd := rw.Header()
		hd.Set("Content-Security-Policy", csp)
		hd.Set("Referrer-Policy", "same-origin")
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Cross-Origin-Resource-Policy", "same-origin")
		hd.Set("Cross-Origin-Opener-Policy", "same-origin")
		if r.TLS != nil { // over HTTPS only: a browser ignores it over HTTP, and a test copy on HTTP mustn't set it
			hd.Set("Strict-Transport-Security", "max-age=31536000")
		}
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

	p := page{Title: "All", Path: "/", List: listView(r), NewTab: newTab(r)}
	names, paths, err := w.side(&p, r)
	if err != nil {
		w.fail(rw, err)
		return
	}
	p.Here = r.URL.RequestURI()

	var sc scope
	if r.URL.Path == "/favorites" {
		sc.favorites, p.Favorites, p.Title, p.Path = true, true, "Favorites", "/favorites"
	} else if r.URL.Path == "/search" {
		// Its words and folder in the address, so Back and a bookmark keep them; a folder that's gone, or a number
		// that isn't one, searches them all.
		q, ok := searchText(r.URL.Query().Get("q"))
		if !ok {
			http.Error(rw, "Bad search.", http.StatusBadRequest)
			return
		}
		fid, _ := strconv.ParseInt(r.URL.Query().Get("folder"), 10, 64)
		p.Search, p.Query, p.Title, p.Close = true, q, "Search", "/"
		for _, fo := range p.Folders {
			if fo.ID == fid {
				p.Folder, p.Close = fid, "/"+fo.Slug
			}
		}
		for _, x := range p.Searches { // kept already: the filled bookmark lets it go
			if x.Words == q && x.FolderID == p.Folder {
				p.Kept = x.ID
			}
		}
		if r.URL.Query().Has("back") { // the page the magnifier was tapped on: closing goes back there, not to the folder
			p.Back = back(r)
			p.Close = p.Back
		}
		p.Path = plainSearch(q, p.Folder, p.Back)
		if sc.search, sc.folder = ftsQuery(q), p.Folder; sc.search == "" { // no words yet: the search bar alone
			w.keptOn(rw, r, p.Path)
			w.render(rw, r, "index", p)
			return
		}
		p.Savable = true
	} else if s := r.PathValue("saved"); s != "" {
		// A saved search: what it finds, listed as the search lists it, with its words for a name, under the folder it
		// searches, if one, as a feed's page is under its folder.
		want, found := slug(s), false
		for _, x := range p.Searches {
			if x.Slug == want {
				p.Saved, p.Title, p.Path, p.Query, p.Folder, found = x.ID, x.Words, x.Path, x.Words, x.FolderID, true
				sc.search, sc.folder = ftsQuery(x.Words), x.FolderID
			}
		}
		if !found || sc.search == "" {
			home(rw, r)
			return
		}
		p.Savable, p.Kept, p.Close = true, p.Saved, "/"
		for _, fo := range p.Folders {
			if fo.ID == p.Folder {
				p.Parent, p.Up, p.Close = fo.Name, "/"+fo.Slug, "/"+fo.Slug
			}
		}
		if r.URL.Path != p.Path { // /search/Helmond → the address as written
			u := *r.URL
			u.Path = p.Path
			http.Redirect(rw, r, u.String(), http.StatusMovedPermanently)
			return
		}
		if r.URL.Query().Has("back") { // the page its row was tapped on (Origin): closing goes back there, as a search's
			p.Back = back(r)
			p.Close = p.Back
			p.Path += "?" + url.Values{"back": {p.Back}}.Encode()
		}
		p.Plain = plainSearch(p.Query, p.Folder, p.Back)
	} else if s := r.PathValue("slug"); s != "" {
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
					p.Feed, p.Parent, p.Up, p.Title, p.Path = fid, p.Title, p.Path, a.Title, a.Path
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
	if !p.Search { // a search isn't one of the lists: J and K are for the sidebar's and the chips' own pages
		p.NextChip, p.PrevChip = neighbors(p.Folders, p.Searches, p.Folder, p.Saved, p.Favorites, p.Origin())
	}
	// All's and a folder's heading says how many feeds it has, as its row in the sidebar or its chip has the unread
	// count: a folder its own, All those whose articles it lists (in no folder, or in one that isn't left out of All).
	if !p.Search && !p.Favorites && p.Feed == 0 && p.Saved == 0 {
		inAll := map[int64]bool{0: true}
		for _, fo := range p.Folders {
			inAll[fo.ID] = fo.InAll
		}
		for _, n := range names {
			if n.FolderID == p.Folder && p.Folder != 0 || p.Folder == 0 && inAll[n.FolderID] {
				p.FeedCount++
			}
		}
	}
	p.NoFeeds = len(names) == 0
	// A browser that hides read articles has them left out of every page but Favorites, where nearly all are read,
	// and a search, saved or not, which looks for read ones too.
	sc.unread = !sc.favorites && sc.search == "" && hideRead(r)
	p.HideRead, sc.window = sc.unread, p.Window
	if ids := w.keptOn(rw, r, p.Path); sc.unread { // the ones just opened from here stay, for their hearts
		sc.kept = ids
	}
	if p.Count, p.Unread, err = w.st.counts(sc, p.Folders, names); err != nil {
		w.fail(rw, err)
		return
	}
	if sc.search != "" { // many finds: walking the newest finds a page sooner than sorting them all (walk)
		sc.walk = manyFinds(p.Count, names)
	}
	if p.Cards, err = w.st.articles(sc, pub, id, pageSize+1); err != nil {
		w.fail(rw, err)
		return
	}
	// A later page left empty, as its articles were read (and hidden) or pruned meanwhile: the first page instead,
	// rather than nothing and "61–60 of 60".
	if len(p.Cards) == 0 && pub != math.MaxInt64 {
		http.Redirect(rw, r, p.Path, http.StatusFound)
		return
	}
	eager := eagerImages // the first screen's images, the largest things on it, load at once
	cached := !siteImages(r)
	for i := range p.Cards {
		p.Cards[i].FeedPath = paths[p.Cards[i].FeedID].Path
		if cached {
			p.Cards[i].Image = w.img.addr(p.Cards[i].ID, p.Cards[i].Image)
		}
		if eager > 0 && p.Cards[i].Image != "" {
			p.Cards[i].Eager, eager = true, eager-1
		}
	}
	if len(p.Cards) > pageSize {
		last := p.Cards[pageSize-1]
		p.Older = pageAt(p.Path, last.Published, last.ID)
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
				p.Newer = pageAt(p.Path, cp, ci)
			case !errors.Is(err, sql.ErrNoRows):
				w.fail(rw, err)
				return
			}
		}
	}
	w.render(rw, r, "index", p)
}

// manyFinds tells whether a search finds so many that walking the articles newest first, until a page of finds,
// beats sorting all the finds: from about √(4 × all). Sorting costs each find a look-up, so a page of 61 costs
// as many as there are finds; a walk passes about 61 × all ÷ finds articles, each much cheaper. Measured on the
// router, of 6,763 articles: eindhoven's 117 finds take 5.3 ms either way; iphone's 209 sorted 7.4 ms, walked 4.9;
// de's 3,740 sorted 70 ms, walked 11; synth's 46 sorted 3 ms, walked 9.
func manyFinds(finds int, ns []feedName) bool {
	all := 0
	for _, n := range ns {
		all += n.All
	}
	return finds*finds > 4*all
}

// neighbors are the addresses of the lists either side of the current one, for the keys K and J, as they sit on the
// keyboard (J the one to the left), in the sidebar's order, top to bottom: All, the folders, then the Saved card's,
// Favorites and the saved searches. The folder of a feed's page counts as its own, and a saved search's page (saved)
// as its own, whatever folder it searches. "" past either end.
func neighbors(fs []folder, ss []savedSearch, folder, saved int64, favorites bool, back string) (next, prev string) {
	order := make([]string, 0, 2+len(fs)+len(ss))
	order = append(order, "/")
	i := 0 // All's place
	for _, f := range fs {
		if f.ID == folder {
			i = len(order)
		}
		order = append(order, "/"+f.Slug)
	}
	if favorites {
		i = len(order)
	}
	order = append(order, "/favorites")
	for _, x := range ss { // with back (page.Origin), as its row has it, so it closes where the row's would
		if x.ID == saved {
			i = len(order)
		}
		order = append(order, x.Path+"?"+url.Values{"back": {back}}.Encode())
	}
	if i+1 < len(order) {
		next = order[i+1]
	}
	if i > 0 {
		prev = order[i-1]
	}
	return next, prev
}

// pageAt is the address of a page of articles that starts after the (published, id) cursor: path, which may have
// a query of its own (a search's), with before= added.
func pageAt(path string, pub, id int64) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return fmt.Sprintf("%s%sbefore=%d-%d", path, sep, pub, id)
}

// favorite makes an article one of the favorites (on=1) or takes it out (on=0), then shows the page it was on, at
// its card.
func (w *web) favorite(rw http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	on := r.FormValue("on")
	if !ok || on != "0" && on != "1" {
		http.Error(rw, "Bad form.", http.StatusBadRequest)
		return
	}
	if err := w.st.setFavorite(id, on == "1"); err != nil {
		w.fail(rw, err)
		return
	}
	http.Redirect(rw, r, fmt.Sprintf("%s#c%d", back(r), id), http.StatusSeeOther)
}

// read marks an item read and sends the browser on to the article. Opened from a list (back), it stays on that list,
// while it hides read articles, until another list is shown or Refresh (keep, keptOn), so going back finds it there.
// The cookie that says so changes also on a list that shows them: a browser that keeps a page for Back (Edge) then
// asks for it again, with the article read.
// A request that isn't someone opening it (navigation), such as a link checker's HEAD or a browser's prefetch, only
// learns where it leads: nothing is marked or kept.
func (w *web) read(rw http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		home(rw, r)
		return
	}
	opened := navigation(r)
	look := w.st.markRead
	if !opened {
		look = w.st.itemLink
	}
	link, err := look(id)
	if errors.Is(err, sql.ErrNoRows) { // pruned since the page was shown
		home(rw, r)
		return
	}
	if err != nil && opened { // not marked, as on a full drive: it opens all the same
		log.Print(err)
		link, err = w.st.itemLink(id)
	}
	if err != nil {
		w.fail(rw, err)
		return
	}
	if opened && r.URL.Query().Has("back") {
		w.keep(rw, r, back(r), id)
	}
	http.Redirect(rw, r, link, http.StatusSeeOther)
}

// navigation tells a page someone goes to from one fetched without them: a HEAD, a prefetch (Sec-Purpose, or the
// older Purpose), a fetch that isn't a navigation (Sec-Fetch-Mode), or a visit from another site (Sec-Fetch-Site),
// as a link elsewhere can make, which mustn't mark an article read either. A browser that sends none of these
// headers is taken at its word, as one that goes there.
func navigation(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "none", "same-origin":
	default:
		return false
	}
	mode := r.Header.Get("Sec-Fetch-Mode")
	return r.Method == http.MethodGet && (mode == "" || mode == "navigate") && r.Header.Get("Sec-Purpose") == "" &&
		!strings.EqualFold(r.Header.Get("Purpose"), "prefetch")
}

// readAll is a folder's Mark as read, on the Feeds page: its unread articles read, up to the newest the page knew of
// (max), so ones that arrived since stay unread. It takes a folder only, never All or a single feed.
func (w *web) readAll(rw http.ResponseWriter, r *http.Request) {
	folder, err1 := strconv.ParseInt(r.FormValue("folder"), 10, 64)
	maxID, err2 := strconv.ParseInt(r.FormValue("max"), 10, 64)
	if err1 != nil || err2 != nil || folder <= 0 || maxID < 0 {
		http.Error(rw, "Bad form.", http.StatusBadRequest)
		return
	}
	if err := w.st.markFolderRead(folder, maxID); err != nil {
		w.fail(rw, err)
		return
	}
	http.Redirect(rw, r, back(r), http.StatusSeeOther)
}

// refresh checks the feeds of the folder the page is in: a folder's, the folder of a feed's page, the folder a search
// is in; every folder's on All, a search of all folders, and a feed in no folder (no folder field). Favorites has
// no Refresh: it lists what you kept. It lets go of the read articles a page kept on show (kept).
func (w *web) refresh(rw http.ResponseWriter, r *http.Request) {
	folder, err := strconv.ParseInt(cmp.Or(r.FormValue("folder"), "0"), 10, 64)
	if err != nil || folder < 0 {
		http.Error(rw, "Bad form.", http.StatusBadRequest)
		return
	}
	if err := w.f.refresh(folder, refreshWait); err != nil {
		w.fail(rw, err)
		return
	}
	if _, err := r.Cookie("kept"); err == nil {
		w.setChoice(rw, r, "kept", "")
	}
	http.Redirect(rw, r, back(r), http.StatusSeeOther)
}

// totals are what the Settings page's Feeds card counts, which no other page adds up: every feed, every unread
// article (All leaves out the folders kept out of it) and the read ones of the same window, and the failing feeds.
type totals struct{ Feeds, Unread, Read, Failing, Quiet int }

// settings is the Settings page: the way to Feeds (from two columns up, as on a phone there's none), with the
// totals, View, Read articles, Unread for, Open articles, Images with the cache's size, Appearance, the Logo and
// Security.
func (w *web) settings(rw http.ResponseWriter, r *http.Request) {
	p := page{Title: "Settings", Path: "/settings", HideRead: hideRead(r), SiteImages: siteImages(r), Cache: w.img.info(),
		List: listView(r), NewTab: newTab(r), Settings: true, Here: r.URL.RequestURI(), Back: "/"}
	if r.URL.Query().Has("back") { // the page Settings was opened from, which closing it goes back to
		p.Back = back(r)
	}
	// What went wrong with the logo, or came of the password, said once: the forms come back without it.
	if q := r.URL.Query(); q.Has("err") || q.Has("pw") {
		p.Err = logoErrs[q.Get("err")]
		p.Sec.Note, p.Sec.Err = pwMessage(q.Get("pw"), q.Get("n"))
		q.Del("err")
		q.Del("pw")
		q.Del("n")
		p.Here = "/settings"
		if len(q) > 0 {
			p.Here += "?" + q.Encode()
		}
	}
	if w.auth != nil {
		p.Sec.On = true
		_, id, err := w.auth.current()
		if err != nil {
			w.fail(rw, err)
			return
		}
		p.Sec.Browsers, err = w.st.sessionCount(r.Context(), id, w.auth.now())
		if err != nil {
			w.fail(rw, err)
			return
		}
	}
	if w.logo != nil {
		p.LogoCard = true
		if s := w.logo.get(); s.File != "" {
			p.LogoV, p.LogoOn, p.LogoIs = "/logo?v="+s.V, !logoHidden(r), logoKind(s)
		}
	}
	_, _, err := w.side(&p, r)
	if err == nil {
		p.Totals, err = w.st.feedTotals(p.Window)
		p.Checking = p.Totals.Failing > 0 && w.f.checkingFailing()
	}
	if err != nil {
		w.fail(rw, err)
		return
	}
	w.render(rw, r, "settings", p)
}

// setTheme saves Appearance, so each browser keeps its own choice; System forgets it.
func (w *web) setTheme(rw http.ResponseWriter, r *http.Request) {
	switch v := r.FormValue("theme"); v {
	case "light", "dark":
		w.setChoice(rw, r, "theme", v)
	case "system":
		w.setChoice(rw, r, "theme", "")
	default:
		http.Error(rw, "Bad form.", http.StatusBadRequest)
		return
	}
	http.Redirect(rw, r, toSettings(r), http.StatusSeeOther)
}

// setRead saves Read articles, so each browser keeps its own choice; Hide, the default, forgets it.
func (w *web) setRead(rw http.ResponseWriter, r *http.Request) {
	switch r.FormValue("read") {
	case "show":
		w.setChoice(rw, r, "read", "show")
	case "hide":
		w.setChoice(rw, r, "read", "")
	default:
		http.Error(rw, "Bad form.", http.StatusBadRequest)
		return
	}
	http.Redirect(rw, r, toSettings(r), http.StatusSeeOther)
}

// setUnread saves Unread for, so each browser keeps its own choice; a day, the default, forgets it.
func (w *web) setUnread(rw http.ResponseWriter, r *http.Request) {
	switch v := r.FormValue("unread"); v {
	case "week", "month":
		w.setChoice(rw, r, "unread", v)
	case "day":
		w.setChoice(rw, r, "unread", "")
	default:
		http.Error(rw, "Bad form.", http.StatusBadRequest)
		return
	}
	http.Redirect(rw, r, toSettings(r), http.StatusSeeOther)
}

// setOpen saves Open articles, so each browser keeps its own choice; New tab, the default, forgets it.
func (w *web) setOpen(rw http.ResponseWriter, r *http.Request) {
	switch r.FormValue("open") {
	case "tab":
		w.setChoice(rw, r, "open", "")
	case "same":
		w.setChoice(rw, r, "open", "same")
	default:
		http.Error(rw, "Bad form.", http.StatusBadRequest)
		return
	}
	http.Redirect(rw, r, toSettings(r), http.StatusSeeOther)
}

// setImages saves Images, so each browser keeps its own choice; Courant, the default, forgets it.
func (w *web) setImages(rw http.ResponseWriter, r *http.Request) {
	switch r.FormValue("images") {
	case "sites":
		w.setChoice(rw, r, "images", "sites")
	case "courant":
		w.setChoice(rw, r, "images", "")
	default:
		http.Error(rw, "Bad form.", http.StatusBadRequest)
		return
	}
	http.Redirect(rw, r, toSettings(r), http.StatusSeeOther)
}

// setView saves View, from Settings or from the header's toggle (from two cards across), which comes back to its page
// (back): each browser keeps its own; Cards, the default, forgets it.
func (w *web) setView(rw http.ResponseWriter, r *http.Request) {
	switch r.FormValue("view") {
	case "list":
		w.setChoice(rw, r, "view", "list")
	case "cards":
		w.setChoice(rw, r, "view", "")
	default:
		http.Error(rw, "Bad form.", http.StatusBadRequest)
		return
	}
	http.Redirect(rw, r, toSettings(r), http.StatusSeeOther)
}

// toSettings is where a setting's form comes back to: the page it was sent from (back), Settings with its own way back
// or the page of the header's toggle, else Settings.
func toSettings(r *http.Request) string {
	if r.Form.Has("back") {
		return back(r)
	}
	return "/settings"
}

// listView is the browser's View choice: true for the articles as a list, false, the default, for cards.
func listView(r *http.Request) bool {
	c, err := r.Cookie("view")
	return err == nil && c.Value == "list"
}

// newTab is the browser's Open articles choice: true, the default, to open an article in a new tab, the list staying
// where it was; false in the tab it's read in. A cookie from before New tab was the default says "tab", which means
// the same.
func newTab(r *http.Request) bool {
	c, err := r.Cookie("open")
	return err != nil || c.Value != "same"
}

// siteImages is the browser's Images choice: true to have the images from the sites, not from Courant's cache.
func siteImages(r *http.Request) bool {
	c, err := r.Cookie("images")
	return err == nil && c.Value == "sites"
}

// hideRead is the browser's Read articles choice: true, the default, to leave the read ones out of the article pages.
// A cookie from before Hide was the default says "hide", which means the same.
func hideRead(r *http.Request) bool {
	c, err := r.Cookie("read")
	return err != nil || c.Value != "show"
}

// Mail is the address of a card's envelope: a new email in the browser's mail app, the article's title its subject
// and its link the text.
func (c card) Mail() string {
	return "mailto:?subject=" + mailEscape(c.Title) + "&body=" + mailEscape(c.Link)
}

// mailEscape escapes s for a mailto: address's subject or body (RFC 6068): letters, digits and -._~!$*,:@ stay, as
// they do in the page's href; the rest is escaped, a space as %20, as a + there is a plus.
func mailEscape(s string) string {
	const hex = "0123456789ABCDEF"
	b := make([]byte, 0, len(s)+len(s)/2)
	for i := range len(s) {
		switch c := s[i]; {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', strings.IndexByte("-._~!$*,:@", c) >= 0:
			b = append(b, c)
		default:
			b = append(b, '%', hex[c>>4], hex[c&15])
		}
	}
	return string(b)
}

// unreadFor is the browser's Unread for choice: how long an unread article counts, a day (the default), a week or
// a month.
func unreadFor(r *http.Request) window {
	c, err := r.Cookie("unread")
	switch {
	case err != nil:
		return dayWindow
	case c.Value == "week":
		return weekWindow
	case c.Value == "month":
		return monthWindow
	}
	return dayWindow
}

// keptMax is how many read articles a list that hides them keeps on show at most: a bound on the cookie's size.
const keptMax = 100

// kept is the list that a browser that hides read articles last opened articles from, as its key (keptKey), and their
// ids, newest last. They stay on that list, read now, until another list is shown or Refresh (keptOn), so Back finds
// them there for a heart. The cookie holds the key, a bar, and the ids with dots between.
func kept(r *http.Request) (string, []int64) {
	c, err := r.Cookie("kept")
	if err != nil {
		return "", nil
	}
	key, list, _ := strings.Cut(c.Value, "|")
	var ids []int64
	for s := range strings.SplitSeq(list, ".") {
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil || id <= 0 {
			return "", nil
		}
		ids = append(ids, id)
	}
	return key, ids[max(0, len(ids)-keptMax):]
}

// keptKey names a list (its path, no cursor) in the kept cookie: the first half of the path's SHA-256, in hex, so the
// cookie stays small however long a folder's or feed's name, and the ids are what keptMax bounds.
func keptKey(path string) string {
	sum := sha256.Sum256([]byte(path))
	return fmt.Sprintf("%x", sum[:16])
}

// keptOn is what the list at path keeps on show of the articles opened from it (kept). Going to another list, another
// folder or feed, All, Favorites or a search, lets them go; another page of the same list doesn't, and neither does
// a request no one made by going there (navigation), such as a prefetch.
func (w *web) keptOn(rw http.ResponseWriter, r *http.Request, path string) []int64 {
	list, ids := kept(r)
	if list == keptKey(path) {
		return ids
	}
	if list != "" && navigation(r) {
		w.setChoice(rw, r, "kept", "")
	}
	return nil
}

// keep adds an article opened from list to the ones that list keeps on show (kept), or starts them anew for another
// list; a list that shows read articles has no use for them. One opened again moves to the end; past keptMax the
// oldest goes. The cookie has no expiry: it lasts until another list or Refresh lets it go, or the browser closes.
func (w *web) keep(rw http.ResponseWriter, r *http.Request, list string, id int64) {
	key := keptKey(list)
	previous, ids := kept(r)
	if previous != key {
		ids = nil
	}
	ids = append(slices.DeleteFunc(ids, func(k int64) bool { return k == id }), id)
	ids = ids[max(0, len(ids)-keptMax):]
	v := make([]string, len(ids))
	for i, k := range ids {
		v[i] = strconv.FormatInt(k, 10)
	}
	http.SetCookie(rw, &http.Cookie{Name: "kept", Value: key + "|" + strings.Join(v, "."), Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: w.secureCookies || r.TLS != nil})
}

// setChoice keeps a browser's setting in a cookie for ten years; an empty value forgets it. Secure as the session
// cookie's is (secureCookies): behind an HTTPS proxy every cookie goes over HTTPS alone.
func (w *web) setChoice(rw http.ResponseWriter, r *http.Request, name, value string) {
	c := &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: w.secureCookies || r.TLS != nil, MaxAge: 10 * 365 * 24 * 60 * 60}
	if value == "" {
		c.MaxAge = -1
	}
	http.SetCookie(rw, c)
}

// theme is the browser's Appearance choice: "light", "dark", or "" to follow the system.
func theme(r *http.Request) string {
	if c, err := r.Cookie("theme"); err == nil && (c.Value == "light" || c.Value == "dark") {
		return c.Value
	}
	return ""
}

// movedToFavorites sends the Favorites' address before the US spelling, /favourites, on to /favorites, with its
// query: for good (308).
func movedToFavorites(rw http.ResponseWriter, r *http.Request) {
	to := "/favorites"
	if r.URL.RawQuery != "" {
		to += "?" + r.URL.RawQuery
	}
	http.Redirect(rw, r, to, http.StatusPermanentRedirect)
}

// reserved are the first path segments Courant uses itself, so no folder gets one as its address; favourites is the
// Favorites' address before the US spelling, which still leads there.
var reserved = map[string]bool{
	"all": true, "favorites": true, "favourites": true, "feeds": true, "folders": true, "img": true, "login": true,
	"logo": true, "logout": true, "read": true, "read-all": true, "refresh": true, "search": true, "searches": true,
	"settings": true, "setup": true, "static": true,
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

// byTitle orders feeds case-insensitively, breaking ties by id.
func byTitle(names []feedName) []feedName {
	type keyed struct {
		feedName
		key string // its title in lower case, made once rather than at every comparison
	}
	sorted := make([]keyed, len(names))
	for i, n := range names {
		sorted[i] = keyed{n, strings.ToLower(n.Title)}
	}
	slices.SortFunc(sorted, func(a, b keyed) int { return cmp.Or(cmp.Compare(a.key, b.key), cmp.Compare(a.ID, b.ID)) })
	out := make([]feedName, len(sorted))
	for i, k := range sorted {
		out[i] = k.feedName
	}
	return out
}

// feedPaths gives every feed its address. Folders need their slugs set (withSlugs) and names must be in byTitle
// order so collisions get the same -2, -3 … suffixes on every page.
func feedPaths(fs []folder, names []feedName) map[int64]feedAddr {
	folderSlug := map[int64]string{0: "all"}
	for _, f := range fs {
		folderSlug[f.ID] = f.Slug
	}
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
func back(r *http.Request) string { return localPath(r.FormValue("back")) }

// localPath is v if it is an address on this site, else "/": also for the sign-in's way on (next).
func localPath(v string) string {
	if !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") || strings.ContainsAny(v, "\\\t\r\n") {
		return "/"
	}
	return v
}

func (w *web) render(rw http.ResponseWriter, r *http.Request, name string, p page) {
	w.renderStatus(rw, r, name, p, http.StatusOK)
}

func (w *web) renderStatus(rw http.ResponseWriter, r *http.Request, name string, p page, status int) {
	p.V, p.Theme = w.assetHash, theme(r)
	if w.logo != nil && !logoHidden(r) { // the sidebar's logo, unless this browser hides it
		if s := w.logo.get(); s.File != "" {
			p.Logo = "/logo?v=" + s.V
		}
	}
	var buf *bytes.Buffer
	select {
	case buf = <-pageBufs:
		buf.Reset()
	default:
		buf = new(bytes.Buffer)
	}
	defer func() {
		select {
		case pageBufs <- buf:
		default:
		}
	}()
	if err := w.tpl.ExecuteTemplate(buf, name, p); err != nil {
		w.fail(rw, err)
		return
	}
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	// no-store, not no-cache: Back asks for the page again, rather than showing a snapshot from before. Edge keeps one
	// for Back all the same, unless an HttpOnly cookie changed since: opening an article changes kept (read), so the
	// list comes again with it read; from one list to another, Back can show the list as it was left.
	rw.Header().Set("Cache-Control", "no-store")
	rw.WriteHeader(status)
	rw.Write(buf.Bytes())
}

// pageBufs keeps a few pages' buffers, grown to a page's size, for the next pages.
var pageBufs = make(chan *bytes.Buffer, 4)

func (w *web) fail(rw http.ResponseWriter, err error) {
	log.Print(err)
	http.Error(rw, "Something went wrong; the log has the details.", http.StatusInternalServerError)
}

// age is how long ago a unix time was, as on the cards: now, 5m, 3h, 2d, then a date, with its year past half a year.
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
	case d < 183*24*time.Hour:
		return time.Unix(unix, 0).Format("Jan 2")
	}
	return time.Unix(unix, 0).Format("Jan 2, 2006") // a favorite, kept past keepFor: a date that could be next year's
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

// size writes a number of bytes as the disk's maker counts them, in thousands: 512 bytes, 18 kB, 9.5 MB, 1.8 GB.
func size(n int64) string {
	if n < 1000 {
		return strconv.FormatInt(n, 10) + " bytes"
	}
	v, unit := float64(n)/1000, "kB"
	for _, u := range []string{"MB", "GB", "TB"} {
		if v < 999.5 {
			break
		}
		v, unit = v/1000, u
	}
	if v < 9.95 {
		return strconv.FormatFloat(v, 'f', 1, 64) + " " + unit
	}
	return strconv.FormatFloat(v, 'f', 0, 64) + " " + unit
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
