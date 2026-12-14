package main

import (
	"bytes"
	"errors"
	"html"
	stdimage "image" // image is the package's own, an article's picture
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestLogo uploads a logo, shows and hides it in this device's sidebar alone, refuses what isn't an image with its
// reason on Settings, keeps an SVG's script from running, and removes it, file and all, each time back on Settings as
// it was opened.
func TestLogo(t *testing.T) {
	st := newTestStore(t)
	mustFeed(t, st, mustFolder(t, st, "News"), "https://example.com/feed")
	w := newWeb(st, nil, &backups{st: st, dir: t.TempDir()})
	lg, err := openLogo(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.logo = lg
	h := w.routes()
	device := "" // this device's logo cookie, as its browser keeps it
	send := func(method, target string, body io.Reader, ct string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, target, body)
		if ct != "" {
			r.Header.Set("Content-Type", ct)
		}
		if device != "" {
			r.Header.Set("Cookie", device)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		for _, c := range rec.Result().Cookies() {
			if c.Name == "logo" {
				device = ""
				if c.MaxAge >= 0 {
					device = "logo=" + c.Value
				}
			}
		}
		return rec
	}
	const here = "/settings?back=%2Fnews" // Settings opened from the News folder
	upload := func(b []byte) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, _ := mw.CreateFormFile("logo", "logo")
		fw.Write(b)
		mw.Close()
		return send(http.MethodPost, "/settings/logo?back="+url.QueryEscape(here), &buf, mw.FormDataContentType())
	}
	form := func(target string, v url.Values) *httptest.ResponseRecorder {
		v.Set("back", here)
		return send(http.MethodPost, target, strings.NewReader(v.Encode()), "application/x-www-form-urlencoded")
	}
	sidebar := func() bool {
		return strings.Contains(send(http.MethodGet, "/news", nil, "").Body.String(), `<div class="side-logo">`)
	}
	another := func() bool { // another device's sidebar, without a cookie
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/news", nil))
		return strings.Contains(rec.Body.String(), `<div class="side-logo">`)
	}

	if page := send(http.MethodGet, here, nil, "").Body.String(); !strings.Contains(page, `<section class="section desk" id="logo">`) ||
		!strings.Contains(page, `<span class="meta">None</span>`) {
		t.Fatal("Settings has no Logo card, or it doesn't say None")
	}
	png := wholePNG
	if rec := upload(png); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != here+"#logo" {
		t.Fatalf("upload: %d to %q; want 303 to %s#logo", rec.Code, rec.Header().Get("Location"), here)
	}
	pngName := "logo-" + logoHash(png) + ".png"
	if s := lg.get(); s.File != pngName || s.Type != "image/png" || !sidebar() {
		t.Fatalf("after the upload: %+v, in the sidebar %v", s, sidebar())
	}
	rec := send(http.MethodGet, "/logo?v="+lg.get().V, nil, "")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") ||
		rec.Body.String() != string(png) {
		t.Errorf("logo: %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Cache-Control"))
	}
	r := httptest.NewRequest(http.MethodGet, "/logo", nil)
	r.Header.Set("If-None-Match", rec.Header().Get("ETag"))
	same := httptest.NewRecorder()
	h.ServeHTTP(same, r)
	if same.Code != http.StatusNotModified {
		t.Errorf("asked whether it changed, with its ETag %q: %d, want 304", rec.Header().Get("ETag"), same.Code)
	}
	if got := same.Result().Header.Get("Cache-Control"); got != "private, no-cache" {
		t.Errorf("unversioned logo: Cache-Control %q, want private, no-cache", got)
	}
	// Hide: this device's alone, by its cookie; another still shows it.
	if rec := form("/settings/logo/show", url.Values{"logo": {"hide"}}); rec.Header().Get("Location") != here+"#logo" ||
		device != "logo=hide" || sidebar() || !another() {
		t.Errorf("Hide: to %q, cookie %q, in this sidebar %v, in another's %v", rec.Header().Get("Location"), device,
			sidebar(), another())
	}
	if page := send(http.MethodGet, here, nil, "").Body.String(); !strings.Contains(page, `<img class="logo-preview"`) ||
		!strings.Contains(page, `value="hide" aria-pressed="true"`) {
		t.Error("hidden, the logo has no preview in Settings, or Hide isn't chosen")
	}

	// An SVG replaces it, shown again on the device that sent it; the PNG's file goes, and it's served in a sandbox.
	svg := []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	svgName := "logo-" + logoHash(svg) + ".svg"
	upload(svg)
	if s := lg.get(); s.File != svgName || device != "" || !sidebar() {
		t.Errorf("after the SVG: %+v, cookie %q, in the sidebar %v", s, device, sidebar())
	}
	if _, err := os.Stat(filepath.Join(lg.dir, pngName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the PNG stayed: %v", err)
	}
	if csp := send(http.MethodGet, "/logo", nil, "").Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
		t.Errorf("an SVG's CSP %q has no sandbox", csp)
	}

	// Compressed on the way, the SVG has a weak ETag: a download resumed with If-Range gets the whole logo again,
	// rather than the uncompressed bytes after compressed ones; asking whether it changed still gets a 304.
	logoWith := func(hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/logo", nil)
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	zipped := logoWith("Accept-Encoding", "gzip")
	etag := zipped.Header().Get("ETag")
	if zipped.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("the SVG went %q, want gzip", zipped.Header().Get("Content-Encoding"))
	}
	if rec := logoWith("Accept-Encoding", "gzip", "Range", "bytes=10-", "If-Range", etag); rec.Code != http.StatusOK ||
		rec.Body.Len() != len(svg) {
		t.Errorf("resumed with If-Range %s: %d, %d bytes; want 200, the whole %d", etag, rec.Code, rec.Body.Len(), len(svg))
	}
	if rec := logoWith("Accept-Encoding", "gzip", "If-None-Match", etag); rec.Code != http.StatusNotModified {
		t.Errorf("asked whether it changed, with %s: %d, want 304", etag, rec.Code)
	}

	// Not an image, an SVG with a DTD, too big: refused with the reason on Settings, said once, the logo as it was.
	for name, c := range map[string]struct {
		b    []byte
		code string
	}{
		"text": {[]byte("hello"), "type"},
		"DTD":  {[]byte(`<!DOCTYPE svg [<!ENTITY a "b">]><svg xmlns="http://www.w3.org/2000/svg"/>`), "type"},
		"HTML": {[]byte(`<html><svg/></html>`), "type"},
		"big":  {append(append([]byte{}, png...), make([]byte, maxLogo)...), "big"},
		"huge": {append(append([]byte{}, png...), make([]byte, 4*maxLogo)...), "big"}, // past the form's own limit
	} {
		rec := upload(c.b)
		to := rec.Header().Get("Location")
		if rec.Code != http.StatusSeeOther || to != "/settings?back=%2Fnews&err="+c.code+"#logo" || lg.get().File != svgName {
			t.Errorf("%s: %d to %q, logo %q", name, rec.Code, to, lg.get().File)
			continue
		}
		page := send(http.MethodGet, strings.TrimSuffix(to, "#logo"), nil, "").Body.String()
		if !strings.Contains(page, `<p class="err" role="alert">`+html.EscapeString(logoErrs[c.code])+`</p>`) ||
			strings.Contains(page, "err=") {
			t.Errorf("%s: Settings doesn't say %q, or its forms come back with the error", name, logoErrs[c.code])
		}
	}

	form("/settings/logo/remove", url.Values{})
	if s := lg.get(); s != (logoInfo{}) || sidebar() {
		t.Errorf("after Remove: %+v, in the sidebar %v", s, sidebar())
	}
	if _, err := os.Stat(filepath.Join(lg.dir, svgName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the SVG stayed: %v", err)
	}
	if again, err := openLogo(lg.dir); err != nil || again.get() != (logoInfo{}) {
		t.Errorf("read again, as at a start: %+v, %v", again.get(), err)
	}

	// No place for a logo: no card, no address, and a folder named Logo gets another.
	h = newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	if strings.Contains(send(http.MethodGet, "/settings", nil, "").Body.String(), `id="logo"`) {
		t.Error("without a place for the logo, Settings still has its card")
	}
	fs := []folder{{Name: "Logo"}}
	withSlugs(fs)
	if fs[0].Slug != "logo-2" {
		t.Errorf("a folder named Logo got %q, the logo's address", fs[0].Slug)
	}
}

// TestLogoKept opens a logo saved before the hashed names, logo.svg with the logo.json of before: the logo, its
// details read from the image, and logo.json goes; a new upload replaces it and removes the old file.
func TestLogoKept(t *testing.T) {
	dir := t.TempDir()
	svg := []byte("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!-- Generated by an editor -->\n" +
		`<svg width="650" height="229" viewBox="0 0 650 229" xmlns="http://www.w3.org/2000/svg"><g id="Layer"><path d="M0 0h1v1z"/></g></svg>` + "\n")
	os.WriteFile(filepath.Join(dir, "logo.svg"), svg, 0o600)
	os.WriteFile(filepath.Join(dir, "logo.json"), []byte(`{"file": "logo.svg", "type": "image/png", "size": 1, "v": "0", "hidden": true}`), 0o600)
	lg, err := openLogo(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s := lg.get(); s.File != "logo.svg" || s.Type != "image/svg+xml" || s.Size != len(svg) || s.V != logoHash(svg) {
		t.Fatalf("the old logo: %+v", s)
	}
	if _, err := os.Stat(filepath.Join(dir, "logo.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("logo.json stayed: %v", err)
	}
	png := wholePNG
	if err := lg.upload(png, "image/png"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "logo.svg")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the old logo.svg stayed: %v", err)
	}
}

// TestLogoFound: at a start the newest logo file is the logo, and an older one, left by an upload that couldn't
// remove it, goes; other files stay as they are, and a logo file that isn't an image is no logo.
func TestLogoFound(t *testing.T) {
	dir := t.TempDir()
	png := wholePNG
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)
	older, newer := "logo-"+logoHash(png)+".png", "logo-"+logoHash(svg)+".svg"
	os.WriteFile(filepath.Join(dir, older), png, 0o600)
	os.WriteFile(filepath.Join(dir, newer), svg, 0o600)
	os.WriteFile(filepath.Join(dir, "logo.txt"), []byte("mine"), 0o600)
	hour := time.Now().Add(-time.Hour)
	os.Chtimes(filepath.Join(dir, older), hour, hour)
	lg, err := openLogo(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s := lg.get(); s.File != newer {
		t.Errorf("the logo: %+v; want %s, the newest", s, newer)
	}
	if _, err := os.Stat(filepath.Join(dir, older)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the older logo stayed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "logo.txt")); err != nil {
		t.Errorf("another file went: %v", err)
	}
	// Newer files that aren't whole images, an SVG that isn't one and a PNG cut short: the older logo, and they go.
	dir = t.TempDir()
	broken, cut := "logo-0123456789abcdef.svg", "logo-fedcba9876543210.png"
	os.WriteFile(filepath.Join(dir, older), png, 0o600)
	os.WriteFile(filepath.Join(dir, broken), []byte("<html><svg/></html>"), 0o600)
	os.WriteFile(filepath.Join(dir, cut), png[:33], 0o600)
	os.Chtimes(filepath.Join(dir, older), hour, hour)
	if lg, err := openLogo(dir); err != nil || lg.get().File != older {
		t.Errorf("beside a broken newer file: %+v, %v; want %s", lg.get(), err, older)
	}
	for _, name := range []string{broken, cut} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s stayed: %v", name, err)
		}
	}
	// No image at all: no logo, and nothing goes.
	dir = t.TempDir()
	os.WriteFile(filepath.Join(dir, "logo.svg"), []byte("<html><svg/></html>"), 0o600)
	if lg, err := openLogo(dir); err != nil || lg.get() != (logoInfo{}) {
		t.Errorf("a logo.svg that isn't one: %+v, %v; want no logo", lg.get(), err)
	}
	if _, err := os.Stat(filepath.Join(dir, "logo.svg")); err != nil {
		t.Errorf("with no logo found, a file went: %v", err)
	}
}

// TestLogoRemoveAll: Remove removes every logo file, an older one an upload left behind too, so none comes back at the
// next start.
func TestLogoRemoveAll(t *testing.T) {
	dir := t.TempDir()
	lg, err := openLogo(dir)
	if err != nil {
		t.Fatal(err)
	}
	png := wholePNG
	if err := lg.upload(png, "image/png"); err != nil {
		t.Fatal(err)
	}
	left := filepath.Join(dir, "logo.svg") // an older logo an upload couldn't remove
	os.WriteFile(left, []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), 0o600)
	hour := time.Now().Add(-time.Hour)
	os.Chtimes(left, hour, hour)
	if err := lg.remove(); err != nil {
		t.Fatal(err)
	}
	if files, _ := logoFiles(dir); len(files) > 0 {
		t.Errorf("after Remove: %v left", files)
	}
	if again, err := openLogo(dir); err != nil || again.get() != (logoInfo{}) {
		t.Errorf("after Remove, at a start: %+v, %v; want no logo", again.get(), err)
	}
}

// TestLogoFailsWhole: an upload that can't be written leaves the logo as it was, and a Remove that can't remove the
// file says so, the logo staying, as it would come back at the next start.
func TestLogoFailsWhole(t *testing.T) {
	dir := t.TempDir()
	lg, err := openLogo(dir)
	if err != nil {
		t.Fatal(err)
	}
	png := wholePNG
	if err := lg.upload(png, "image/png"); err != nil {
		t.Fatal(err)
	}
	was := lg.get()
	os.Chmod(dir, 0o500) // the folder can't be written: nothing new in it, nothing out of it
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if err := lg.upload([]byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), "image/svg+xml"); err == nil || lg.get() != was {
		t.Errorf("an upload that can't be written: %v, logo %+v; want an error, the logo as it was", err, lg.get())
	}
	if err := lg.remove(); err == nil || lg.get() != was {
		t.Errorf("a Remove that can't remove: %v, logo %+v; want an error, the logo as it was", err, lg.get())
	}
	// From Settings: back there with what went wrong, as a Remove.
	w := newWeb(newTestStore(t), nil, nil)
	w.logo = lg
	r := httptest.NewRequest(http.MethodPost, "/settings/logo/remove", strings.NewReader("back=%2Fsettings"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	w.routes().ServeHTTP(rec, r)
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "err=gone") || logoErrs["gone"] != "The logo couldn't be removed; the log says why." {
		t.Errorf("a Remove that can't remove, from Settings: back to %q; want err=gone, which says it couldn't be removed", loc)
	}
}

// wholePNG is a whole PNG, of one pixel, as a logo.
var wholePNG = func() []byte {
	var b bytes.Buffer
	png.Encode(&b, stdimage.NewNRGBA(stdimage.Rect(0, 0, 1, 1)))
	return b.Bytes()
}()

// TestLogoWhole: a PNG, JPEG or WebP is a logo only when it's whole: not cut short, as at its signature alone, nor
// with a checksum that's off, nor with lengths that don't add up; never a panic. A JPEG may carry more after its end,
// as a phone's moving photo does, but its end must be one, not the same bytes inside a segment; and a scan's
// restarts are part of it, also after a fill byte. Stray bytes between segments, also a 0xFF 0x00, are passed over,
// as browsers and Go's decoder do; every JPEG taken here, Go's decoder takes too.
func TestLogoWhole(t *testing.T) {
	var j bytes.Buffer
	if err := jpeg.Encode(&j, stdimage.NewGray(stdimage.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	jpg := j.Bytes()
	comment := []byte("\xff\xfe\x00\x04\xff\xd9") // a comment whose text is the end marker's bytes
	restarts := restartJPEG(t)
	sof := bytes.Index(jpg, []byte{0xFF, 0xC0})
	webp := []byte("RIFF\x1a\x00\x00\x00WEBPVP8L\x0d\x00\x00\x00\x2f\x00\x00\x00\x10\x07\x10\x11\x11\x88\x88\xfe\x07\x00")
	flipped := bytes.Clone(wholePNG)
	flipped[len(flipped)-14] ^= 1 // in the IDAT's checksum, before IEND
	// A tEXt chunk after IHDR, its checksum off: a browser shows the image all the same.
	textOff := slices.Concat(wholePNG[:33], []byte("\x00\x00\x00\x01tEXta\x00\x00\x00\x00"), wholePNG[33:])
	for _, c := range []struct {
		name string
		in   []byte
		want string
	}{
		{"PNG", wholePNG, "image/png"},
		{"PNG signature alone", wholePNG[:8], ""},
		{"PNG up to its IHDR", wholePNG[:33], ""},
		{"PNG without IEND", wholePNG[:len(wholePNG)-12], ""},
		{"PNG with a checksum off", flipped, ""},
		{"PNG with an extra's checksum off", textOff, "image/png"},
		{"JPEG", jpg, "image/jpeg"},
		{"JPEG with more after its end", append(bytes.Clone(jpg), "a moving photo"...), "image/jpeg"},
		{"JPEG cut short", jpg[:len(jpg)-2], ""},
		{"JPEG with its end in a segment after the scan", slices.Concat(jpg[:len(jpg)-2], comment), ""},
		{"JPEG with a segment after the scan", slices.Concat(jpg[:len(jpg)-2], comment, jpg[len(jpg)-2:]), "image/jpeg"},
		{"JPEG with restarts, a fill byte before one", restarts, "image/jpeg"},
		{"JPEG with restarts cut short", restarts[:len(restarts)-2], ""},
		{"JPEG with stray bytes before a segment", slices.Concat(jpg[:sof], []byte{0, 0x12}, jpg[sof:]), "image/jpeg"},
		{"JPEG with a stray 0xFF 0x00 before a segment", slices.Concat(jpg[:sof], []byte{0xFF, 0}, jpg[sof:]), "image/jpeg"},
		{"WebP", webp, "image/webp"},
		{"WebP cut short", webp[:len(webp)-4], ""},
		{"WebP shorter than its own header", slices.Concat(webp[:4], []byte{0, 0, 0, 0}, webp[8:]), ""},
	} {
		if got := logoType(c.in); got != c.want {
			t.Errorf("%s: logoType = %q, want %q", c.name, got, c.want)
		}
		if _, err := jpeg.Decode(bytes.NewReader(c.in)); c.want == "image/jpeg" && err != nil {
			t.Errorf("%s: Go's decoder refuses it: %v", c.name, err) // then it's no JPEG to take
		}
	}
}

// restartJPEG is a JPEG of two 8×8 blocks with a restart after each, and a fill byte before its marker, as an encoder
// may write. A restart starts the data afresh, so each block's data is as it is alone; Go's decoder takes it.
func restartJPEG(t *testing.T) []byte {
	t.Helper()
	encode := func(m stdimage.Image) (head, data []byte) {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, m, nil); err != nil {
			t.Fatal(err)
		}
		j := b.Bytes()
		sos := bytes.Index(j, []byte{0xFF, 0xDA})
		end := sos + 2 + (int(j[sos+2])<<8 | int(j[sos+3]))
		return j[:end], j[end : len(j)-2]
	}
	head, _ := encode(stdimage.NewGray(stdimage.Rect(0, 0, 16, 8)))
	_, dark := encode(stdimage.NewGray(stdimage.Rect(0, 0, 8, 8)))
	white := stdimage.NewGray(stdimage.Rect(0, 0, 8, 8))
	for i := range white.Pix {
		white.Pix[i] = 0xFF
	}
	_, light := encode(white)
	sos := bytes.Index(head, []byte{0xFF, 0xDA})
	dri := []byte{0xFF, 0xDD, 0, 4, 0, 1} // a restart after every block
	b := slices.Concat(head[:sos], dri, head[sos:], dark, []byte{0xFF, 0xFF, 0xD0}, light, []byte{0xFF, 0xD9})
	if _, err := jpeg.Decode(bytes.NewReader(b)); err != nil {
		t.Fatalf("Go's decoder refuses the JPEG with restarts: %v", err)
	}
	return b
}

// TestLogoType takes a PNG, JPEG, WebP or a plain SVG document, and refuses anything else as an SVG.
func TestLogoType(t *testing.T) {
	const ns = `xmlns="http://www.w3.org/2000/svg"`
	for in, want := range map[string]string{
		`<?xml version="1.0"?><!-- c --><svg ` + ns + `><g/></svg>` + "\n": "image/svg+xml",
		`<svg ` + ns + `/>`:                  "image/svg+xml",
		`<svg/>`:                             "", // no namespace
		`<svg xmlns="http://example.com"/>`:  "",
		`<svg ` + ns + `/><svg ` + ns + `/>`: "", // two roots
		`<svg ` + ns + `/>and text`:          "",
		`<svg ` + ns + `><g></svg>`:          "", // not well-formed
		`<svg ` + ns + `>`:                   "", // unfinished
		`<!DOCTYPE svg><svg ` + ns + `/>`:    "",
		`<html><svg ` + ns + `/></html>`:     "",
	} {
		if got := logoType([]byte(in)); got != want {
			t.Errorf("logoType(%.40q) = %q, want %q", in, got, want)
		}
	}
}

// TestDropFile says in the log when a file that's no longer needed can't be removed, and nothing for one already gone.
func TestDropFile(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	dir := t.TempDir()
	dropFile(filepath.Join(dir, "gone.png"))
	if buf.Len() != 0 {
		t.Errorf("a file already gone: %q", buf.String())
	}
	os.MkdirAll(filepath.Join(dir, "full", "x"), 0o700) // a folder with something in it can't be removed
	dropFile(filepath.Join(dir, "full"))
	if !strings.Contains(buf.String(), "full") {
		t.Errorf("a file that stays: %q; want it in the log", buf.String())
	}
}

// TestSavedUnflushed: a logo or a backup that has its name, but whose folder couldn't be flushed to the drive after,
// is saved all the same: said in the log, not a failure, so what shows is what the drive, and the next start, have.
func TestSavedUnflushed(t *testing.T) {
	real := syncDir
	syncDir = func(string) error { return errors.New("no flush for folders here") }
	defer func() { syncDir = real }()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	dir := t.TempDir()
	lg, err := openLogo(dir)
	if err != nil {
		t.Fatal(err)
	}
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)
	if err := lg.upload(svg, "image/svg+xml"); err != nil {
		t.Fatalf("a logo saved, its folder not flushed: %v", err)
	}
	again, err := openLogo(dir)
	if err != nil || lg.get().File == "" || again.get() != lg.get() || !strings.Contains(buf.String(), "is saved, but") {
		t.Errorf("the logo now %+v, at the next start %+v, %v; log %q", lg.get(), again.get(), err, buf.String())
	}
	buf.Reset()
	bk := &backups{st: newTestStore(t), dir: filepath.Join(dir, "backups")}
	bk.save()
	if names, err := bk.list(); err != nil || len(names) != 1 || !strings.Contains(buf.String(), "is saved, but") {
		t.Errorf("backups %v, %v; log %q", names, err, buf.String())
	}
}

// TestLogoBackStaysHere checks that a logo form's way back stays on this site, also where parsing and writing it
// again would turn /%2F… into //….
func TestLogoBackStaysHere(t *testing.T) {
	for _, b := range []string{"/%2Fevil.example/ ", "/%2F ", "//evil.example", "/settings?back=%2Fnews"} {
		r := httptest.NewRequest(http.MethodPost, "/settings/logo/remove", strings.NewReader(url.Values{"back": {b}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.ParseForm()
		if got := logoBack(r, "type"); !strings.HasPrefix(got, "/") || strings.HasPrefix(got, "//") {
			t.Errorf("back %q: %q", b, got)
		}
	}
}
