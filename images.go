package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// The image cache sits between the cards and the sites: a card's image is /img/<article id>/<key>, and the first time
// a browser asks for one, Courant fetches it from its site, keeps a copy in a folder next to the database, and sends
// that once it's whole; from then on, any device gets the copy. So a browser asks no other site for anything, not
// even for an image Courant can't fetch, which then doesn't show; an http:// image comes over HTTPS like the page,
// and an image crosses the internet once, but only the images someone looks at. A copy is kept for 30 days, as the
// articles are, and the copies take up to a limit (-images), past which the oldest go; one asked for after either is
// fetched again. While the drive is below imageFloor free, images are fetched and sent, but not kept. A device can
// choose the sites in Settings instead.
const (
	imageFloor  = 1 << 30          // free space left on the drive; below it, images are sent but not kept
	imageRetry  = 24 * time.Hour   // an image whose site has none isn't tried again for this long, nor one that waits most
	imageAgain  = time.Minute      // one whose failure may pass (passing) waits this long at least
	imageWait   = 30 * time.Second // for one image
	imageJobs   = 8                // images fetched at once, at most
	imageAccept = "image/avif,image/webp,image/png,image/jpeg,image/gif,image/*;q=0.8,*/*;q=0.5"
	immutable   = "private, max-age=31536000, immutable" // private: a shared cache in front must not keep what the sign-in guards
	imageLimit  = "5GB"                                  // -images: about 28,000 images of 180 kB, 30 days of most reading
)

// imageTypes are the kinds of image kept, by the extension a copy's file gets, and the type it's served with. No
// SVG: it's a document, which can hold scripts and links.
var imageTypes = map[string]string{
	"avif": "image/avif", "gif": "image/gif", "jpg": "image/jpeg", "png": "image/png", "webp": "image/webp",
}

var errNotImage = errors.New("not an image Courant keeps")

// imageCopy is one file in the folder, <key>.<ext>.
type imageCopy struct {
	ext  string
	size int64
	made time.Time
}

type imageCache struct {
	ctx    context.Context
	st     *store
	tr     *http.Transport
	dir    string
	limit  int64         // what the copies may take (-images); past it, the oldest go
	floor  uint64        // imageFloor; a test raises it
	low    atomic.Bool   // the drive was below the floor at the last look, which the log said once
	jobs   chan struct{} // a place for each image being fetched, imageJobs in all
	mu     sync.RWMutex
	have   map[string]imageCopy     // a copy's key (imageKey) → its file; files are renamed and deleted under mu
	bytes  int64                    // their sizes, added up
	busy   map[string]chan struct{} // the keys being fetched: closed when done
	failed map[string]time.Time     // a key → until when its image isn't tried again
	done   chan struct{}
}

// cacheInfo is what the Settings page says of the cache.
type cacheInfo struct {
	Count int
	Bytes int64
	Limit int64
	Low   bool // below the floor: new images are sent but not kept
}

// newImageCache opens the folder, making it when it's new, and takes stock of the copies in it. What a power cut can
// leave, an unfinished download or an empty copy, is deleted.
func newImageCache(ctx context.Context, st *store, tr *http.Transport, dir string, limit int64) (*imageCache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	c := &imageCache{ctx: ctx, st: st, tr: tr, dir: dir, limit: limit, floor: imageFloor,
		jobs: make(chan struct{}, imageJobs), have: map[string]imageCopy{}, busy: map[string]chan struct{}{},
		failed: map[string]time.Time{}, done: make(chan struct{})}
	for _, e := range entries {
		name := e.Name()
		key, ext, _ := strings.Cut(name, ".")
		info, err := e.Info()
		switch {
		case err != nil || !e.Type().IsRegular():
		case strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".tmp"), isKey(key) && info.Size() == 0:
			os.Remove(filepath.Join(dir, name))
		case isKey(key) && imageTypes[ext] != "":
			c.have[key] = imageCopy{ext, info.Size(), info.ModTime()}
			c.bytes += info.Size()
		}
	}
	return c, nil
}

// imageKey names an image's copy: the first half of its address's SHA-256, in hex.
func imageKey(addr string) string {
	sum := sha256.Sum256([]byte(addr))
	return hex.EncodeToString(sum[:16])
}

func isKey(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, c := range []byte(s) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// addr is where a card's image comes from: Courant, by the article and the image's key, which can't be asked for
// any other address; without a cache, the site.
func (c *imageCache) addr(id int64, image string) string {
	if c == nil || image == "" {
		return image
	}
	return "/img/" + strconv.FormatInt(id, 10) + "/" + imageKey(image)
}

// info is the cache's size, for Settings; nil without a cache.
func (c *imageCache) info() *cacheInfo {
	if c == nil {
		return nil
	}
	free, err := c.free()
	c.mu.RLock()
	defer c.mu.RUnlock()
	return &cacheInfo{Count: len(c.have), Bytes: c.bytes, Limit: c.limit, Low: err != nil || free <= c.floor}
}

// ServeHTTP answers /img/<id>/<key>: the copy when there is one, without a look at the database; else the article's
// image, fetched now, when its key is the one asked for. What can't be fetched, or is gone, shows as the card's own
// gray (unavailable): the browser is never sent to the site.
func (c *imageCache) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	key := r.PathValue("key")
	if c == nil || err != nil || !isKey(key) {
		http.NotFound(rw, r)
		return
	}
	if c.serve(rw, r, key) {
		return
	}
	image, err := c.st.itemImage(id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		log.Print(err)
	}
	if err != nil || image == "" || imageKey(image) != key { // gone, or a page from before the image changed
		unavailable(rw)
		return
	}
	c.fetch(rw, r, image, key)
}

// serve sends a copy. It's false when there's none.
func (c *imageCache) serve(rw http.ResponseWriter, r *http.Request, key string) bool {
	c.mu.RLock()
	cp, ok := c.have[key]
	c.mu.RUnlock()
	if !ok {
		return false
	}
	f, err := os.Open(filepath.Join(c.dir, key+"."+cp.ext))
	if err != nil {
		c.forget(key, cp) // deleted meanwhile, or by hand: fetch it again
		return false
	}
	defer f.Close()
	send(rw, r, f, cp.ext, cp.made)
	return true
}

// send sends an image, whole, which the browser may keep for good: its address names the image, and the copy
// doesn't change while it's kept.
func send(rw http.ResponseWriter, r *http.Request, f io.ReadSeeker, ext string, made time.Time) {
	rw.Header().Set("Content-Type", imageTypes[ext])
	rw.Header().Set("Cache-Control", immutable)
	http.ServeContent(rw, r, "", made, f)
}

// blank is a transparent GIF of one pixel.
var blank = []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00" +
	",\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;")

// unavailable answers for an image Courant can't show: blank, so the card shows its own gray in its place, 16:9 as any
// image's (an error would show the browser's broken-image box, which Safari draws in a size of its own, making a row
// of cards taller); and nothing the browser keeps, so a later page asks again.
func unavailable(rw http.ResponseWriter) {
	rw.Header().Set("Content-Type", "image/gif")
	rw.Header().Set("Cache-Control", "no-store")
	rw.Write(blank)
}

// passing is a failure that may pass: no answer, as while the network starts after a restart; a busy or failing site
// (408, 429, 5xx); an image cut off. Tried again after a minute (imageAgain), or as late as the site asks
// (Retry-After), up to a day; where a site that has no such image, or sends what isn't one, waits the day.
type passing struct {
	err   error
	after time.Duration
}

func (p *passing) Error() string { return p.err.Error() }

func (p *passing) Unwrap() error { return p.err }

// cutOff is a body's read error: one that may pass, but one too big for Courant, which stays so.
func cutOff(err error) error {
	if errors.Is(err, errTooBig) {
		return err
	}
	return &passing{err, imageAgain}
}

// fetch gets an image from its site, one request at a time per image: another for it, such as the same picture on
// another card, waits, then gets the copy, or, when none was kept, fetches it in turn. An image that couldn't be
// fetched isn't tried again for a day, or for as long as a failure that may pass asks (passing).
func (c *imageCache) fetch(rw http.ResponseWriter, r *http.Request, image, key string) {
	for {
		c.mu.Lock()
		_, ok := c.have[key]
		failed := time.Now().Before(c.failed[key])
		wait, busy := c.busy[key]
		if !ok && !failed && !busy {
			done := make(chan struct{})
			c.busy[key] = done
			c.mu.Unlock()
			c.lead(rw, r, image, key, done)
			return
		}
		c.mu.Unlock()
		switch {
		case ok:
			if c.serve(rw, r, key) {
				return
			}
			continue // gone meanwhile
		case failed:
			unavailable(rw)
			return
		}
		select {
		case <-wait:
		case <-r.Context().Done():
			return
		}
	}
}

// lead fetches an image for its request and for those waiting on done, once there's a place among the imageJobs.
// The download goes on when the browser goes, scrolled past, so the next request finds the copy. The request gets
// the download itself, from the file it has open, so it's sent whether it's kept or not. One not kept, in memory
// while the drive is low, holds its place until it's sent, so no more than imageJobs are held at once.
func (c *imageCache) lead(rw http.ResponseWriter, r *http.Request, image, key string, done chan struct{}) {
	release := func() {
		c.mu.Lock()
		delete(c.busy, key)
		c.mu.Unlock()
		close(done)
	}
	select {
	case c.jobs <- struct{}{}:
	case <-r.Context().Done():
		release()
		return
	case <-c.ctx.Done():
		release()
		return
	}
	placed := true
	leave := func() {
		if placed {
			placed = false
			<-c.jobs
		}
	}
	defer leave()
	img, err := c.download(image, c.room())
	if err != nil {
		leave()
		if c.ctx.Err() == nil {
			retry := imageRetry
			if p, ok := errors.AsType[*passing](err); ok {
				retry = p.after
			}
			c.mu.Lock()
			c.failed[key] = time.Now().Add(retry)
			c.mu.Unlock()
		}
		release()
		unavailable(rw)
		return
	}
	defer img.close()
	if img.file != nil && c.keep(img.file.Name(), key, img.ext, img.n) {
		leave()
	}
	release()
	send(rw, r, img, img.ext, time.Now())
}

// fetched is a whole image, downloaded: in a temporary file, open, or in memory while the drive is low.
type fetched struct {
	io.ReadSeeker
	file *os.File // nil in memory
	ext  string
	n    int64
}

// close lets the download go: the temporary file, unless it was kept under its copy's name.
func (d *fetched) close() {
	if d.file != nil {
		d.file.Close()
		os.Remove(d.file.Name())
	}
}

// download fetches an image, as the fetcher does (public addresses only), whole or not at all: to a temporary file in
// the folder, or, with spool false, below the floor, into memory, so nothing touches the drive.
func (c *imageCache) download(image string, spool bool) (*fetched, error) {
	ctx, cancel := context.WithTimeout(c.ctx, imageWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, image, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", imageAccept)
	client := &http.Client{Transport: c.tr, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return http.ErrUseLastResponse // the tenth answer, a redirect still, which is no image (nine followed)
		}
		r.Header.Del("Referer") // an image's address can carry a key: never handed on to the next
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		if err = bare(err); errors.Is(err, errLocal) { // a site at a home address is refused, not out of reach
			return nil, err
		}
		return nil, &passing{err, imageAgain}
	}
	defer resp.Body.Close()
	if code := resp.StatusCode; code != http.StatusOK {
		err := &statusError{code, resp.Status}
		if code == http.StatusRequestTimeout || code == http.StatusTooManyRequests || code >= 500 {
			return nil, &passing{err, min(imageRetry, max(imageAgain, serverHint(resp.Header, time.Now())))}
		}
		return nil, err
	}
	if resp.ContentLength > maxBody {
		return nil, errTooBig
	}
	body := bufio.NewReader(resp.Body)
	head, err := body.Peek(512)      // a short image has fewer, and io.EOF
	if err != nil && err != io.EOF { // cut off within them: the copy below wouldn't see it, as Peek clears the error
		return nil, &passing{err, imageAgain}
	}
	ext := imageKind(head)
	if ext == "" {
		return nil, errNotImage
	}
	if !spool {
		data, err := readBody(body, maxBody, errTooBig) // a body cut short, against its length, is an error here, as below
		if err != nil {
			return nil, cutOff(err)
		}
		return &fetched{bytes.NewReader(data), nil, ext, int64(len(data))}, nil
	}
	f, err := os.CreateTemp(c.dir, ".*.tmp")
	if err != nil {
		return nil, &passing{err, imageAgain}
	}
	n, err := io.Copy(f, io.LimitReader(body, maxBody+1))
	if err == nil && n > maxBody {
		err = errTooBig
	}
	if err != nil { // sending seeks to the start itself
		f.Close()
		os.Remove(f.Name())
		return nil, cutOff(err)
	}
	return &fetched{f, f, ext, n}, nil
}

// keep gives a whole download its copy's name, when the drive has room above the floor and it fits in the limit at
// all, and trims the copies when they take more than the limit now. The rename is under mu, so a cleanup can't take
// it for an old copy.
func (c *imageCache) keep(tmp, key, ext string, n int64) bool {
	if n > c.limit || !c.room() {
		return false
	}
	c.mu.Lock()
	err := os.Rename(tmp, filepath.Join(c.dir, key+"."+ext))
	if err == nil {
		c.bytes += n - c.have[key].size // a copy made again, after it was deleted by hand, replaces its entry
		c.have[key] = imageCopy{ext, n, time.Now()}
	}
	over := c.bytes > c.limit
	c.mu.Unlock()
	if err != nil {
		log.Print(err)
		return false
	}
	if over {
		c.trim()
	}
	return true
}

// forget drops a copy whose file is gone from the books, unless a new one took its place meanwhile.
func (c *imageCache) forget(key string, cp imageCopy) {
	c.mu.Lock()
	if now, ok := c.have[key]; ok && now == cp {
		c.bytes -= cp.size
		delete(c.have, key)
	}
	c.mu.Unlock()
}

// run deletes the copies past keepFor once an hour, from the start, until the context ends; at the start also those
// past a limit made lower since.
func (c *imageCache) run() {
	defer close(c.done)
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		c.cleanup(time.Now())
		select {
		case <-c.ctx.Done():
			return
		case <-t.C:
		}
	}
}

// stop waits for run to end.
func (c *imageCache) stop() { <-c.done }

// cleanup deletes the copies made before now less keepFor, and forgets the failures whose day is up.
func (c *imageCache) cleanup(now time.Time) {
	var old []string
	c.mu.Lock()
	for key, cp := range c.have {
		if cp.made.Before(now.Add(-keepFor)) {
			c.bytes -= cp.size
			delete(c.have, key)
			old = append(old, key+"."+cp.ext)
		}
	}
	for key, until := range c.failed {
		if !now.Before(until) {
			delete(c.failed, key)
		}
	}
	c.mu.Unlock()
	c.unlink(old)
	if len(old) > 0 {
		log.Printf("image cache: %d copies past %d days deleted", len(old), keepFor/(24*time.Hour))
	}
	c.trim()
}

// trim deletes the oldest copies while the copies take more than the limit, down to nine tenths of it, so it doesn't
// come back with every new image.
func (c *imageCache) trim() {
	var old []string
	c.mu.Lock()
	if c.bytes > c.limit {
		keys := make([]string, 0, len(c.have))
		for key := range c.have {
			keys = append(keys, key)
		}
		slices.SortFunc(keys, func(a, b string) int { return c.have[a].made.Compare(c.have[b].made) })
		for _, key := range keys {
			if c.bytes <= c.limit/10*9 {
				break
			}
			cp := c.have[key]
			c.bytes -= cp.size
			delete(c.have, key)
			old = append(old, key+"."+cp.ext)
		}
	}
	c.mu.Unlock()
	c.unlink(old)
	if len(old) > 0 {
		log.Printf("image cache: %d oldest copies deleted, to stay under %s", len(old), size(c.limit))
	}
}

// unlink deletes the files of copies taken off the books, one at a time under mu, but not one that's back: a new copy
// of the same image, kept since. Holding mu for each file alone keeps a big cleanup from holding up the images.
func (c *imageCache) unlink(names []string) {
	for _, name := range names {
		key, ext, _ := strings.Cut(name, ".")
		c.mu.Lock()
		if c.have[key].ext != ext {
			if err := os.Remove(filepath.Join(c.dir, name)); err != nil && !os.IsNotExist(err) {
				log.Print(err)
			}
		}
		c.mu.Unlock()
	}
}

// parseSize reads -images: a size such as 5GB, 500MB or 1.5TB, counted in thousands as the drive's maker does, or 0
// for no cache.
func parseSize(s string) (int64, error) {
	t := strings.ToUpper(strings.TrimSpace(s))
	if t == "0" {
		return 0, nil
	}
	for _, u := range []struct {
		suffix string
		times  float64
	}{{"KB", 1e3}, {"MB", 1e6}, {"GB", 1e9}, {"TB", 1e12}} {
		if n, ok := strings.CutSuffix(t, u.suffix); ok {
			if v, err := strconv.ParseFloat(strings.TrimSpace(n), 64); err == nil && v >= 0 && v*u.times < 1<<62 {
				return int64(v * u.times), nil
			}
			break
		}
	}
	return 0, fmt.Errorf("-images %q: a size such as 5GB or 500MB, or 0 for no image cache", s)
}

// free is the space left on the cache's drive, in bytes.
func (c *imageCache) free() (uint64, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(c.dir, &s); err != nil {
		return 0, err
	}
	return uint64(s.Bavail) * uint64(s.Bsize), nil
}

// room tells whether the drive has more than the floor free, and logs once when it no longer has, and once when it
// has again.
func (c *imageCache) room() bool {
	free, err := c.free()
	if err != nil {
		log.Print(err)
		return false
	}
	low := free <= c.floor
	if c.low.Swap(low) != low {
		if low {
			log.Printf("image cache: less than %d MB free, new images are sent but not kept", c.floor>>20)
		} else {
			log.Print("image cache: room again")
		}
	}
	return !low
}

// imageKind tells an image by its first bytes, whatever its server calls it: the extension its copy gets, or "" for
// anything else. Go's sniffer knows the four older kinds; an AVIF names its brand in its first box.
func imageKind(head []byte) string {
	if len(head) >= 12 && string(head[4:8]) == "ftyp" && (string(head[8:12]) == "avif" || string(head[8:12]) == "avis") {
		return "avif"
	}
	switch http.DetectContentType(head) {
	case "image/jpeg":
		return "jpg"
	case "image/png":
		return "png"
	case "image/gif":
		return "gif"
	case "image/webp":
		return "webp"
	}
	return ""
}
