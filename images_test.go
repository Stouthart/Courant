package main

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testJPEG = "\xFF\xD8\xFF\xE0\x00\x10JFIF\x00 a JPEG's first bytes"
	testPNG  = "\x89PNG\x0D\x0A\x1A\x0A a PNG's first bytes"
	testSVG  = `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`
)

// imageSite serves a JPEG, a PNG and an SVG, and a 404 for anything else, counting the requests per path. /slow.jpg
// waits for release to close.
func imageSite(t *testing.T, release chan struct{}) (*httptest.Server, func(string) int) {
	t.Helper()
	var mu sync.Mutex
	asked := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/a.jpg", "/d.jpg", "/e.jpg":
			rw.Write([]byte(testJPEG))
		case "/slow.jpg":
			<-release
			rw.Write([]byte(testJPEG))
		case "/b.png":
			rw.Header().Set("Content-Type", "application/octet-stream") // what the server says doesn't count
			rw.Write([]byte(testPNG))
		case "/c.svg":
			rw.Header().Set("Content-Type", "image/svg+xml")
			rw.Write([]byte(testSVG))
		default:
			http.NotFound(rw, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, func(path string) int {
		mu.Lock()
		defer mu.Unlock()
		return asked[path]
	}
}

func newTestCache(t *testing.T, st *store, dir string) *imageCache {
	t.Helper()
	f := newFetcher(context.Background(), st)
	f.tr.DialContext = (&net.Dialer{}).DialContext // the test server is on loopback, which publicOnly refuses
	t.Cleanup(f.tr.CloseIdleConnections)
	c, err := newImageCache(context.Background(), st, f.tr, dir, 5e9)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// imageArticles stores one article per image, newest first, and returns their ids.
func imageArticles(t *testing.T, st *store, images ...string) []int64 {
	t.Helper()
	fid := mustFeed(t, st, mustFolder(t, st, "Tech"), "https://example.com/feed")
	var items []newItem
	for i, image := range images {
		n := fmt.Sprint(i + 1)
		items = append(items, newItem{GUID: n, Title: n, Link: "https://example.com/" + n, Image: image,
			Published: int64(len(images) - i)})
	}
	if _, err := st.addItems(fid, items); err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, len(images))
	for i := range images {
		if err := st.db.QueryRow(`SELECT id FROM items WHERE guid = ?`, fmt.Sprint(i+1)).Scan(&ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	return ids
}

// isBlank: rec is what a card shows for an image Courant can't show: the blank, which the browser doesn't keep.
func isBlank(rec *httptest.ResponseRecorder) bool {
	return rec.Code == http.StatusOK && rec.Body.String() == string(blank) && rec.Header().Get("Location") == "" &&
		rec.Header().Get("Content-Type") == "image/gif" && rec.Header().Get("Cache-Control") == "no-store"
}

func imageGetter(h http.Handler) func(string, ...*http.Cookie) *httptest.ResponseRecorder {
	return func(path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		for _, c := range cookies {
			r.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
}

// TestImageProxy checks that the cards point at Courant, that the first request for an image fetches it and keeps a
// copy, which every later one gets, also for another article with the same image, without asking the site again;
// that what can't be copied doesn't show, never sending the browser to the site, and isn't tried again for a day;
// and that /img fetches no address but the article's own image.
func TestImageProxy(t *testing.T) {
	st := newTestStore(t)
	server, asked := imageSite(t, nil)
	jpg, png, svg, gone := server.URL+"/a.jpg", server.URL+"/b.png", server.URL+"/c.svg", server.URL+"/gone.jpg"
	ids := imageArticles(t, st, jpg, jpg, png, svg, gone)
	dir := t.TempDir()
	c := newTestCache(t, st, dir)
	w := newWeb(st, nil, nil)
	w.img = c
	get := imageGetter(w.routes())

	page := get("/").Body.String()
	for i, image := range []string{jpg, jpg, png, svg, gone} {
		if want := fmt.Sprintf(`src="/img/%d/%s"`, ids[i], imageKey(image)); !strings.Contains(page, want) {
			t.Errorf("the page lacks %s", want)
		}
	}

	for i, id := range ids[:2] { // the same JPEG on two cards: fetched once
		rec := get(c.addr(id, jpg))
		if rec.Code != http.StatusOK || rec.Body.String() != testJPEG || rec.Header().Get("Content-Type") != "image/jpeg" ||
			rec.Header().Get("Cache-Control") != immutable || rec.Header().Get("Content-Encoding") != "" {
			t.Errorf("JPEG, card %d: %d %q %v", i, rec.Code, rec.Body.String(), rec.Header())
		}
	}
	if n := asked("/a.jpg"); n != 1 {
		t.Errorf("the JPEG was fetched %d times, want 1", n)
	}
	if b, err := os.ReadFile(filepath.Join(dir, imageKey(jpg)+".jpg")); err != nil || string(b) != testJPEG {
		t.Errorf("the JPEG's copy: %q, %v", b, err)
	}
	if rec := get(c.addr(ids[2], png)); rec.Body.String() != testPNG || rec.Header().Get("Content-Type") != "image/png" {
		t.Errorf("the PNG, sent as octet-stream: %q %q", rec.Body.String(), rec.Header().Get("Content-Type"))
	}
	if info := c.info(); info.Count != 2 || info.Bytes != int64(len(testJPEG)+len(testPNG)) || info.Low {
		t.Errorf("info = %+v, want 2 copies of %d bytes", info, len(testJPEG)+len(testPNG))
	}

	for round := range 2 { // the SVG and the 404 show blank; the second time without asking their site
		for _, v := range []struct {
			id    int64
			image string
		}{{ids[3], svg}, {ids[4], gone}} {
			if rec := get(c.addr(v.id, v.image)); !isBlank(rec) {
				t.Errorf("round %d, %s: %d %v", round, v.image, rec.Code, rec.Header())
			}
		}
	}
	if asked("/c.svg") != 1 || asked("/gone.jpg") != 1 {
		t.Errorf("the failures were asked again: svg %d, 404 %d", asked("/c.svg"), asked("/gone.jpg"))
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Errorf("the folder holds %d files, want the 2 copies", len(entries))
	}

	other := server.URL + "/d.jpg"
	for _, path := range []string{
		fmt.Sprintf("/img/%d/%s", ids[3], imageKey(other)), // another address than the article's image
		fmt.Sprintf("/img/%d/%s", ids[4]+100, imageKey(other)),
		"/img/x/" + imageKey(jpg),
		fmt.Sprintf("/img/%d/%s.jpg", ids[0], imageKey(jpg)),
		fmt.Sprintf("/img/%d/%s", ids[0], strings.ToUpper(imageKey(jpg))),
		"/img/" + imageKey(jpg) + ".jpg", // 2.0's first addresses
	} {
		rec := get(path)
		if rec.Code == http.StatusOK && !isBlank(rec) || strings.HasPrefix(rec.Header().Get("Location"), server.URL) {
			t.Errorf("GET %s = %d %q, want no image", path, rec.Code, rec.Header().Get("Location"))
		}
	}
	if asked("/d.jpg") != 0 {
		t.Error("an address no article has was fetched")
	}

	sites := &http.Cookie{Name: "images", Value: "sites"}
	page = get("/", sites).Body.String()
	for _, image := range []string{jpg, png, svg, gone} {
		if !strings.Contains(page, `src="`+image+`"`) {
			t.Errorf("with Sites, the page lacks the site's %s", image)
		}
	}
}

// TestImageProxyOnce checks that two requests for the same image at once fetch it once: the second waits for the
// first and gets the copy.
func TestImageProxyOnce(t *testing.T) {
	st := newTestStore(t)
	release := make(chan struct{})
	server, asked := imageSite(t, release)
	slow := server.URL + "/slow.jpg"
	ids := imageArticles(t, st, slow, slow)
	c := newTestCache(t, st, t.TempDir())
	w := newWeb(st, nil, nil)
	w.img = c
	get := imageGetter(w.routes())

	recs := make([]*httptest.ResponseRecorder, 2)
	var wg sync.WaitGroup
	wg.Go(func() { recs[0] = get(c.addr(ids[0], slow)) })
	for asked("/slow.jpg") == 0 {
		time.Sleep(time.Millisecond)
	}
	wg.Go(func() { recs[1] = get(c.addr(ids[1], slow)) })
	time.Sleep(50 * time.Millisecond) // the second is waiting now
	close(release)
	wg.Wait()
	for i, rec := range recs {
		if rec.Code != http.StatusOK || rec.Body.String() != testJPEG {
			t.Errorf("request %d: %d %q", i, rec.Code, rec.Body.String())
		}
	}
	if n := asked("/slow.jpg"); n != 1 {
		t.Errorf("fetched %d times, want 1", n)
	}
}

// TestImageProxyBrowserGone checks that a browser that scrolls past, and goes, doesn't stop the download: the next
// request gets the copy.
func TestImageProxyBrowserGone(t *testing.T) {
	st := newTestStore(t)
	release := make(chan struct{})
	server, asked := imageSite(t, release)
	slow := server.URL + "/slow.jpg"
	ids := imageArticles(t, st, slow)
	c := newTestCache(t, st, t.TempDir())
	w := newWeb(st, nil, nil)
	w.img = c
	h := w.routes()
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan struct{})
	go func() {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, c.addr(ids[0], slow), nil).WithContext(ctx))
		close(served)
	}()
	for asked("/slow.jpg") == 0 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	close(release)
	<-served
	if rec := imageGetter(h)(c.addr(ids[0], slow)); rec.Code != http.StatusOK || rec.Body.String() != testJPEG ||
		asked("/slow.jpg") != 1 {
		t.Errorf("after the browser went: %d %q, asked %d", rec.Code, rec.Body.String(), asked("/slow.jpg"))
	}
}

// TestImageProxyIncomplete checks that an image cut short, against its length, is neither sent nor kept, and is
// tried again after a minute: fetched to a file, and into memory below the floor; cut off after the first 512 bytes
// Courant looks at, and within them (where Peek has the error, not the copy).
func TestImageProxyIncomplete(t *testing.T) {
	st := newTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		data := testJPEG
		if strings.HasPrefix(r.URL.Path, "/long") {
			data += strings.Repeat("x", 1024)
		}
		rw.Header().Set("Content-Length", fmt.Sprint(len(data)+1))
		rw.Write([]byte(data))
	}))
	defer srv.Close()
	images := []string{srv.URL + "/long-a.jpg", srv.URL + "/short-a.jpg", srv.URL + "/long-b.jpg",
		srv.URL + "/short-b.jpg"}
	ids := imageArticles(t, st, images...)
	dir := t.TempDir()
	c := newTestCache(t, st, dir)
	w := newWeb(st, nil, nil)
	w.img = c
	get := imageGetter(w.routes())
	for i, floor := range []uint64{0, 0, math.MaxUint64, math.MaxUint64} {
		c.floor = floor
		if rec := get(c.addr(ids[i], images[i])); !isBlank(rec) {
			t.Errorf("%s cut short, floor %d: %d %v", images[i], floor, rec.Code, rec.Header())
		}
		retryWithin(t, c, images[i], imageAgain)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 || c.info().Count != 0 {
		t.Errorf("an image cut short left %v, %v, %+v", entries, err, c.info())
	}
}

// TestImageProxyJobs checks that no more than imageJobs images are fetched at once: the next waits for a place.
func TestImageProxyJobs(t *testing.T) {
	st := newTestStore(t)
	release := make(chan struct{})
	var now, peak atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		n := now.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		<-release
		now.Add(-1)
		rw.Write([]byte(testJPEG))
	}))
	defer srv.Close()
	var images []string
	for i := range imageJobs + 1 {
		images = append(images, fmt.Sprintf("%s/%d.jpg", srv.URL, i))
	}
	ids := imageArticles(t, st, images...)
	c := newTestCache(t, st, t.TempDir())
	w := newWeb(st, nil, nil)
	w.img = c
	get := imageGetter(w.routes())
	codes := make([]int, len(images))
	var wg sync.WaitGroup
	for i, image := range images {
		wg.Go(func() { codes[i] = get(c.addr(ids[i], image)).Code })
	}
	for deadline := time.Now().Add(5 * time.Second); now.Load() < imageJobs && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // the last one is waiting for a place now
	if n := now.Load(); n != imageJobs {
		t.Errorf("%d fetched at once, want %d", n, imageJobs)
	}
	close(release)
	wg.Wait()
	for i, code := range codes {
		if code != http.StatusOK {
			t.Errorf("image %d: %d", i, code)
		}
	}
	if p := peak.Load(); p != imageJobs || c.info().Count != len(images) {
		t.Errorf("peak %d, copies %d; want %d and %d", p, c.info().Count, imageJobs, len(images))
	}
}

// TestImageCacheFloor checks that below the floor an image is fetched and sent without touching the drive, which
// can't be written to here, and Settings says so; with room again, the next request keeps it.
func TestImageCacheFloor(t *testing.T) {
	st := newTestStore(t)
	server, asked := imageSite(t, nil)
	jpg := server.URL + "/a.jpg"
	ids := imageArticles(t, st, jpg)
	dir := t.TempDir()
	c := newTestCache(t, st, dir)
	c.floor = math.MaxUint64
	if err := os.Chmod(dir, 0o500); err != nil { // a full drive: nothing can be written
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if f, err := os.CreateTemp(dir, ".*.tmp"); err == nil { // as root, say: the bits don't stop it
		f.Close()
		os.Remove(f.Name())
		t.Log("the read-only folder takes files here, so this doesn't show that nothing is written")
	}
	w := newWeb(st, nil, nil)
	w.img = c
	get := imageGetter(w.routes())
	if rec := get(c.addr(ids[0], jpg)); rec.Code != http.StatusOK || rec.Body.String() != testJPEG ||
		rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Errorf("below the floor: %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 || asked("/a.jpg") != 1 || c.info().Count != 0 ||
		!c.low.Load() || !c.info().Low {
		t.Errorf("below the floor: files %v, asked %d, %+v", entries, asked("/a.jpg"), c.info())
	}
	if !strings.Contains(get("/settings").Body.String(), "less than 1 GB free: new images show, but aren't kept") {
		t.Error("Settings doesn't say the drive is low")
	}
	c.floor = 0
	os.Chmod(dir, 0o700)
	if rec := get(c.addr(ids[0], jpg)); rec.Code != http.StatusOK || asked("/a.jpg") != 2 || c.info().Count != 1 ||
		c.low.Load() {
		t.Errorf("room again: %d, asked %d, %+v, low %v", rec.Code, asked("/a.jpg"), c.info(), c.low.Load())
	}
}

// TestImageCacheUnlink checks that deleting the files of copies taken off the books spares one that's back: a new
// copy of the same image, kept between the two steps.
func TestImageCacheUnlink(t *testing.T) {
	st := newTestStore(t)
	dir := t.TempDir()
	c := newTestCache(t, st, dir)
	key := imageKey("https://x/a.jpg")
	file := filepath.Join(dir, key+".jpg")
	if err := os.WriteFile(file, []byte(testJPEG), 0o600); err != nil {
		t.Fatal(err)
	}
	c.have[key] = imageCopy{"jpg", int64(len(testJPEG)), time.Now()}
	c.unlink([]string{key + ".jpg"})
	if _, err := os.Stat(file); err != nil {
		t.Errorf("a copy back on the books was deleted: %v", err)
	}
	delete(c.have, key)
	c.unlink([]string{key + ".jpg"})
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("a copy off the books was kept: %v", err)
	}
}

// TestImageCacheStartup checks that a cache takes stock of the copies already there, and deletes what a power cut
// can leave: an unfinished download and an empty copy.
func TestImageCacheStartup(t *testing.T) {
	st := newTestStore(t)
	dir := t.TempDir()
	jpg := "https://example.com/a.jpg"
	files := map[string]string{
		imageKey(jpg) + ".jpg":               testJPEG,
		".123.tmp":                           "half",
		imageKey("https://x/b.png") + ".png": "",
		"notes.txt":                          "someone else's", // not Courant's to delete
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c := newTestCache(t, st, dir)
	for name := range files {
		_, err := os.Stat(filepath.Join(dir, name))
		if keep := files[name] != "" && name != ".123.tmp"; keep != (err == nil) {
			t.Errorf("%s: kept %v, want %v", name, err == nil, keep)
		}
	}
	if info := c.info(); info.Count != 1 || info.Bytes != int64(len(testJPEG)) {
		t.Errorf("info = %+v, want 1 copy of %d bytes", info, len(testJPEG))
	}
	w := newWeb(st, nil, nil)
	w.img = c
	ids := imageArticles(t, st, jpg) // a site that doesn't exist: the copy from before is all there is
	if rec := imageGetter(w.routes())(c.addr(ids[0], jpg)); rec.Code != http.StatusOK || rec.Body.String() != testJPEG {
		t.Errorf("a copy from before: %d %q", rec.Code, rec.Body.String())
	}
}

// TestImageCacheCleanup checks that a copy goes after keepFor, and a failure after its day.
func TestImageCacheCleanup(t *testing.T) {
	st := newTestStore(t)
	server, _ := imageSite(t, nil)
	jpg := server.URL + "/a.jpg"
	ids := imageArticles(t, st, jpg)
	dir := t.TempDir()
	c := newTestCache(t, st, dir)
	w := newWeb(st, nil, nil)
	w.img = c
	imageGetter(w.routes())(c.addr(ids[0], jpg))
	c.failed["f"] = time.Now().Add(keepFor) // up between the two cleanups
	c.cleanup(time.Now().Add(keepFor - time.Hour))
	if c.info().Count != 1 || len(c.failed) != 1 {
		t.Fatalf("before their time: %+v, failed %v", c.info(), c.failed)
	}
	c.cleanup(time.Now().Add(keepFor + time.Hour))
	if _, err := os.Stat(filepath.Join(dir, imageKey(jpg)+".jpg")); !os.IsNotExist(err) {
		t.Errorf("the copy outlived keepFor: %v", err)
	}
	if info := c.info(); info.Count != 0 || info.Bytes != 0 || len(c.failed) != 0 {
		t.Errorf("after: %+v, failed %v", info, c.failed)
	}
}

// TestImagesSetting checks the Images card: the choice per device, Courant by default, and the cache's size; no
// card without a cache, which also leaves the cards' images at their sites, and /img empty. No folder gets img.
func TestImagesSetting(t *testing.T) {
	st := newTestStore(t)
	c := newTestCache(t, st, t.TempDir())
	c.have[imageKey("https://x/a.jpg")] = imageCopy{"jpg", 1_800_000_000, time.Now()}
	c.bytes = 1_800_000_000
	w := newWeb(st, nil, nil)
	w.img = c
	h := w.routes()
	get := imageGetter(h)
	post := func(v string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/settings/images", strings.NewReader(url.Values{"images": {v}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}

	page := get("/settings").Body.String()
	for _, want := range []string{`<h2 id="images">Images</h2><span class="meta good">1 image · 1.8 GB of 5.0 GB</span>`,
		`<button class="seg on" name="images" value="courant" aria-pressed="true">Courant</button>`} {
		if !strings.Contains(page, want) {
			t.Errorf("Settings lacks %s", want)
		}
	}
	// The size line is green while the copies are under their limit and the drive has room; gray over the limit (till
	// the next clean-up) and in the warning color's own line, not green, while the drive is low.
	green := `<span class="meta good">1 image`
	limit, floor := c.limit, c.floor
	c.limit = 1_000_000_000
	if strings.Contains(get("/settings").Body.String(), green) {
		t.Error("the Images line is green over its limit")
	}
	c.limit, c.floor = limit, math.MaxUint64
	if page := get("/settings").Body.String(); strings.Contains(page, green) || !strings.Contains(page, `<p class="err">`) {
		t.Error("the Images line is green with the drive low, or lacks its warning")
	}
	c.floor = floor
	rec := post("sites")
	cookie := rec.Result().Cookies()
	if rec.Code != http.StatusSeeOther || len(cookie) != 1 || cookie[0].Name != "images" || cookie[0].Value != "sites" {
		t.Fatalf("Sites: %d %v", rec.Code, cookie)
	}
	if !strings.Contains(get("/settings", cookie[0]).Body.String(),
		`<button class="seg on" name="images" value="sites" aria-pressed="true">Sites</button>`) {
		t.Error("Settings doesn't show Sites as chosen")
	}
	if cookie := post("courant").Result().Cookies(); len(cookie) != 1 || cookie[0].MaxAge >= 0 {
		t.Errorf("Courant should forget the choice: %v", cookie)
	}
	if rec := post("both"); rec.Code != http.StatusBadRequest {
		t.Errorf("a bad choice: %d", rec.Code)
	}

	st2 := newTestStore(t) // no cache
	jpg := "https://example.com/a.jpg"
	ids := imageArticles(t, st2, jpg)
	get = imageGetter(newWeb(st2, nil, nil).routes())
	if strings.Contains(get("/settings").Body.String(), `id="images"`) {
		t.Error("an Images card without a cache")
	}
	if !strings.Contains(get("/").Body.String(), `src="`+jpg+`"`) {
		t.Error("without a cache, the card lacks the site's image")
	}
	if rec := get(fmt.Sprintf("/img/%d/%s", ids[0], imageKey(jpg))); rec.Code != http.StatusNotFound {
		t.Errorf("/img without a cache: %d, want 404", rec.Code)
	}
	fs := []folder{{Name: "Img"}}
	if withSlugs(fs); fs[0].Slug != "img-2" {
		t.Errorf("a folder named Img got %q, want img-2", fs[0].Slug)
	}
}

// TestImageCacheLimit checks that past the limit the oldest copies go, down to nine tenths of it, also at the
// hourly cleanup after the limit was lowered.
func TestImageCacheLimit(t *testing.T) {
	st := newTestStore(t)
	server, asked := imageSite(t, nil)
	a, d, e := server.URL+"/a.jpg", server.URL+"/d.jpg", server.URL+"/e.jpg"
	ids := imageArticles(t, st, a, d, e)
	dir := t.TempDir()
	c := newTestCache(t, st, dir)
	c.limit = int64(len(testJPEG))*5/2 + 1 // room for two and a half
	w := newWeb(st, nil, nil)
	w.img = c
	get := imageGetter(w.routes())
	for i, image := range []string{a, d, e} {
		if rec := get(c.addr(ids[i], image)); rec.Code != http.StatusOK {
			t.Fatalf("%s: %d", image, rec.Code)
		}
	}
	exists := func(image string) bool {
		_, err := os.Stat(filepath.Join(dir, imageKey(image)+".jpg"))
		return err == nil
	}
	if exists(a) || !exists(d) || !exists(e) || c.info().Count != 2 || c.info().Bytes != 2*int64(len(testJPEG)) {
		t.Errorf("past the limit: a %v, d %v, e %v, %+v; want the oldest, a, gone", exists(a), exists(d), exists(e), c.info())
	}
	if rec := get(c.addr(ids[0], a)); rec.Code != http.StatusOK || asked("/a.jpg") != 2 { // fetched again, d goes
		t.Errorf("the deleted one again: %d, asked %d", rec.Code, asked("/a.jpg"))
	}
	c.limit = int64(len(testJPEG)) // lowered, as after a restart with a smaller -images
	c.cleanup(time.Now())
	if c.info().Count != 0 {
		t.Errorf("at nine tenths of one image, every copy goes: %+v", c.info())
	}
}

// TestImageLargerThanCache checks that an image larger than the limit is sent, but not kept: keeping it would only
// have it trimmed away again at once.
func TestImageLargerThanCache(t *testing.T) {
	st := newTestStore(t)
	server, _ := imageSite(t, nil)
	jpg := server.URL + "/a.jpg"
	ids := imageArticles(t, st, jpg)
	dir := t.TempDir()
	c := newTestCache(t, st, dir)
	c.limit = int64(len(testJPEG) - 1)
	w := newWeb(st, nil, nil)
	w.img = c
	rec := imageGetter(w.routes())(c.addr(ids[0], jpg))
	if rec.Code != http.StatusOK || rec.Body.String() != testJPEG || c.info().Count != 0 {
		t.Errorf("an image larger than the cache: %d %q, %+v", rec.Code, rec.Body.String(), c.info())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("an image larger than the cache left %v", entries)
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{"5GB": 5e9, "500MB": 5e8, "1.5TB": 1.5e12, "750kB": 75e4, "5 gb": 5e9,
		"0": 0, "0GB": 0} {
		if got, err := parseSize(in); got != want || err != nil {
			t.Errorf("parseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "5", "GB", "-1GB", "5XB", "NaNGB", "InfGB", "9999999TB", "5GB5"} {
		if _, err := parseSize(in); err == nil {
			t.Errorf("parseSize(%q) took it", in)
		}
	}
}

// TestImageCacheStops checks that run ends when the context does.
func TestImageCacheStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c, err := newImageCache(ctx, newTestStore(t), http.DefaultTransport.(*http.Transport), t.TempDir(), 5e9)
	if err != nil {
		t.Fatal(err)
	}
	go c.run()
	cancel()
	c.stop()
}

func TestSize(t *testing.T) {
	for n, want := range map[int64]string{0: "0 bytes", 999: "999 bytes", 1000: "1.0 kB", 18712: "19 kB",
		9_949_999: "9.9 MB", 9_950_000: "10 MB", 354_300_000: "354 MB", 999_499_999: "999 MB", 999_500_000: "1.0 GB",
		1_800_000_000: "1.8 GB", 7_000_000_000_000: "7.0 TB"} {
		if got := size(n); got != want {
			t.Errorf("size(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestImageKind(t *testing.T) {
	for head, want := range map[string]string{
		testJPEG:                             "jpg",
		testPNG:                              "png",
		"GIF89a\x01\x00":                     "gif",
		"RIFF\x00\x00\x00\x00WEBPVP8 ":       "webp",
		"\x00\x00\x00\x1cftypavif\x00":       "avif",
		"\x00\x00\x00\x1cftypavis\x00":       "avif",
		"\x00\x00\x00\x1cftypheic\x00":       "",
		testSVG:                              "",
		"<!doctype html><title>Gone</title>": "",
		"":                                   "",
	} {
		if got := imageKind([]byte(head)); got != want {
			t.Errorf("imageKind(%q) = %q, want %q", head, got, want)
		}
	}
}

// TestImageProxyUnreached: an image whose site can't be reached at all, as before the network is up after a restart,
// shows blank and is tried again after a minute, not a day; a site that answered with no image waits the day.
func TestImageProxyUnreached(t *testing.T) {
	st := newTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {}))
	image := srv.URL + "/a.jpg"
	srv.Close() // nothing listens there now: refused, as an address not yet reachable
	ids := imageArticles(t, st, image)
	c := newTestCache(t, st, t.TempDir())
	w := newWeb(st, nil, nil)
	w.img = c
	get := imageGetter(w.routes())
	if rec := get(c.addr(ids[0], image)); !isBlank(rec) {
		t.Fatalf("an unreachable image: %d %v", rec.Code, rec.Header())
	}
	retryWithin(t, c, image, imageAgain)
}

// retryWithin: image isn't tried again before most of wait has passed, nor later than wait.
func retryWithin(t *testing.T, c *imageCache, image string, wait time.Duration) {
	t.Helper()
	c.mu.Lock()
	until := c.failed[imageKey(image)]
	c.mu.Unlock()
	if left := time.Until(until); left <= wait-5*time.Second || left > wait {
		t.Errorf("%s tried again in %v, want %v", image, left, wait)
	}
}

// TestImageProxyBusy: a busy or failing site's image is tried again as late as the site asks, a minute at least; one
// the site hasn't, after a day. A redirect to the image doesn't hand on the address before it (Referer).
func TestImageProxyBusy(t *testing.T) {
	st := newTestStore(t)
	var referer atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/busy":
			rw.Header().Set("Retry-After", "120")
			rw.WriteHeader(http.StatusServiceUnavailable)
		case "/many":
			rw.WriteHeader(http.StatusTooManyRequests)
		case "/moved":
			http.Redirect(rw, r, "/a.jpg", http.StatusFound)
		case "/a.jpg":
			referer.Store(r.Header.Get("Referer"))
			rw.Write([]byte(testJPEG))
		default:
			http.NotFound(rw, r)
		}
	}))
	defer srv.Close()
	images := []string{srv.URL + "/busy", srv.URL + "/many", srv.URL + "/gone", srv.URL + "/moved?key=secret"}
	ids := imageArticles(t, st, images...)
	c := newTestCache(t, st, t.TempDir())
	w := newWeb(st, nil, nil)
	w.img = c
	get := imageGetter(w.routes())
	for i, wait := range []time.Duration{2 * time.Minute, imageAgain, imageRetry} {
		if rec := get(c.addr(ids[i], images[i])); !isBlank(rec) {
			t.Fatalf("%s: %d %v", images[i], rec.Code, rec.Header())
		}
		retryWithin(t, c, images[i], wait)
	}
	if rec := get(c.addr(ids[3], images[3])); rec.Body.String() != testJPEG {
		t.Fatalf("the redirected image: %d %q", rec.Code, rec.Body.String())
	}
	if r, _ := referer.Load().(string); r != "" {
		t.Errorf("the redirect handed on %q", r)
	}
}

// TestImageFolderFails checks that an image the drive couldn't take is tried again in a minute, not left gray for a
// day: nothing was wrong with its site.
func TestImageFolderFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Write([]byte("\x89PNG\r\n\x1a\n" + strings.Repeat("x", 600)))
	}))
	defer srv.Close()
	dir := filepath.Join(t.TempDir(), "images")
	c, err := newImageCache(context.Background(), newTestStore(t), http.DefaultTransport.(*http.Transport), dir, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	c.floor = 0
	path := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c.dir = path
	rec := httptest.NewRecorder()
	started := time.Now()
	c.fetch(rec, httptest.NewRequest(http.MethodGet, "/img/1/k", nil), srv.URL+"/a.png", "k")
	if until, ok := c.failed["k"]; !ok || until.Before(started.Add(imageAgain)) || until.After(time.Now().Add(imageAgain)) {
		t.Errorf("retry at %v (present: %t), want it %v after the failure", until, ok, imageAgain)
	}
}
