package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"hash/crc32"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The logo: an image of your own at the foot of the sidebar, uploaded in Settings, the same in every browser, which
// each browser shows or hides for itself (a cookie, as its other choices). It's kept next to the database, apart from
// it, as logo-<hash>.png (or .jpg, .webp, .svg): the file names itself. A new logo is written whole under its own name
// and the old one goes after, so whatever fails on the way, the logo shown stays whole; at a start the newest such file
// that's a whole image is the logo, and any other goes then; Remove removes them all. Its address with its hash is the
// one kept for good, and always has its bytes; any other ?v= gets the logo there is now, which a browser asks for
// again (no-cache). A file that can't be removed is said in the log.

const maxLogo = 2 << 20 // a logo of 700px wide is far smaller; a 2 MB one is a photo, or a mistake

// logoTypes are the images a logo may be, by MIME type, with the file's extension.
var logoTypes = map[string]string{
	"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp", "image/svg+xml": ".svg",
}

// logoName is a logo file's name as Courant writes it, logo-<hash>.<ext>, or logo.<ext> as the first ones were.
var logoName = regexp.MustCompile(`^logo(-[0-9a-f]{16})?\.(png|jpg|webp|svg)$`)

// logoErrs are what went wrong with an upload or a Remove, by the code its redirect to Settings carries as ?err=…, so
// a reload doesn't send the file again.
var logoErrs = map[string]string{
	"none": "No logo came with the form.",
	"big":  "That file is too large (over 2 MB).",
	"type": "That isn't a PNG, JPEG, WebP or SVG.",
	"save": "The logo couldn't be saved; the log says why.",
	"gone": "The logo couldn't be removed; the log says why.",
}

// logoInfo is the logo as the pages show it: its file, and its type, size and hash, read from the image.
type logoInfo struct {
	File string // "" for none
	Type string
	Size int
	V    string // the image's hash, in its address, so a browser keeps it until it changes
}

// logoStore is the logo, kept in the database's folder, with its image in memory. One change at a time, from start
// to end (mu): an upload or Remove.
type logoStore struct {
	dir   string
	mu    sync.RWMutex
	s     logoInfo
	image []byte // never changed once set, so a reader may keep it after the lock
}

// openLogo finds the logo in dir: of the logo files there, newest first, the first that's an image of its kind. Only
// then do the others go: older ones, left by an upload that couldn't remove the one before, and newer ones that
// aren't images. Without one that is, nothing goes, and there's no logo till an upload. logo.json goes too: it named
// the logo, and kept Show or Hide, before each browser chose for itself.
func openLogo(dir string) (*logoStore, error) {
	lg := &logoStore{dir: dir}
	files, err := logoFiles(dir)
	if err != nil {
		return nil, err
	}
	dropFile(filepath.Join(dir, "logo.json"))
	for i, name := range files {
		img, t, err := readLogo(filepath.Join(dir, name))
		if err != nil {
			log.Printf("logo: %v; not the logo", err)
			continue
		}
		for j, other := range files {
			if j != i {
				dropFile(filepath.Join(dir, other))
			}
		}
		lg.s, lg.image = describeLogo(name, t, img), img
		break
	}
	return lg, nil
}

// logoFiles are the logo files in dir, by their names, newest first.
func logoFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	type found struct {
		name string
		at   time.Time
	}
	var files []found
	for _, e := range entries {
		if !logoName.MatchString(e.Name()) {
			continue
		}
		if fi, err := e.Info(); err == nil {
			files = append(files, found{e.Name(), fi.ModTime()})
		}
	}
	slices.SortFunc(files, func(a, b found) int { return b.at.Compare(a.at) })
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.name
	}
	return names, nil
}

// readLogo reads a logo file: a plain file of 2 MB at most, which is a PNG, JPEG, WebP or SVG; with its type.
func readLogo(path string) ([]byte, string, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, "", err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxLogo {
		return nil, "", fmt.Errorf("%s isn't a logo file of 2 MB at most", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	t := logoType(b)
	if t == "" {
		return nil, "", fmt.Errorf("%s isn't a PNG, JPEG, WebP or SVG", path)
	}
	return b, t, nil
}

// describeLogo is what the pages show of an image of type t (logoType's, found once).
func describeLogo(file, t string, b []byte) logoInfo {
	return logoInfo{File: file, Type: t, Size: len(b), V: logoHash(b)}
}

// logoHash names an image: the first 16 hex digits of its SHA-256.
func logoHash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

func (lg *logoStore) get() logoInfo {
	lg.mu.RLock()
	defer lg.mu.RUnlock()
	return lg.s
}

// upload makes b, of type t, the logo: its file first, whole, then the old one goes.
func (lg *logoStore) upload(b []byte, t string) error {
	lg.mu.Lock()
	defer lg.mu.Unlock()
	name := "logo-" + logoHash(b) + logoTypes[t]
	if old := lg.s.File; name != old {
		if err := writeFile(filepath.Join(lg.dir, name), b); err != nil {
			return err // the old logo stays
		}
		if old != "" {
			dropFile(filepath.Join(lg.dir, old))
		}
	}
	lg.s, lg.image = describeLogo(name, t, b), b
	return nil
}

// remove forgets the logo and removes every logo file, any left behind by an upload too, the logo's own last: one
// that can't be removed is an error, as it would be the logo again at the next start, and the logo stays till then.
func (lg *logoStore) remove() error {
	lg.mu.Lock()
	defer lg.mu.Unlock()
	files, err := logoFiles(lg.dir)
	if err != nil {
		return err
	}
	files = append(slices.DeleteFunc(files, func(n string) bool { return n == lg.s.File }), lg.s.File)
	for _, name := range files {
		if name == "" {
			continue
		}
		if err := os.Remove(filepath.Join(lg.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	lg.s, lg.image = logoInfo{}, nil
	return nil
}

// logoHidden is the browser's Show or Hide for the logo: hidden while its cookie says so; shown, the default, without.
func logoHidden(r *http.Request) bool {
	c, err := r.Cookie("logo")
	return err == nil && c.Value == "hide"
}

// dropFile removes a file that's no longer needed, saying in the log when it can't: one left behind takes room, but
// the logo shown doesn't change.
func dropFile(path string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Print(err) // remove <path>: why
	}
}

// writeFile writes b to name by way of a file beside it, so a crash leaves the old one or the new one, never half:
// on the drive before it takes the name, so a power cut right after can't leave the name with an empty file; then the
// folder is flushed too, so the name itself outlasts one. Where that last flush fails, the save still stands and the
// log says so: the new file is in place, but a power cut right then could bring back the one before.
func writeFile(name string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(name), ".courant-write-*.tmp")
	if err != nil {
		return err
	}
	defer dropFile(tmp.Name()) // gone already once renamed
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), name); err != nil {
		return err
	}
	// It has its name now: saved, whatever comes of the folder's flush. One that fails is said, not returned, or the
	// caller would keep the logo before while the drive, and the next start, have the new one.
	if err := syncDir(filepath.Dir(name)); err != nil {
		log.Printf("%s is saved, but its folder couldn't be flushed to the drive: %v", name, err)
	}
	return nil
}

// syncDir has a folder's names on the drive: a file just renamed in it stays so after a power cut. A drive whose
// file system can't do that for a folder isn't an error: the rename is as safe as that drive makes it. A variable, as
// a test has it fail.
var syncDir = func(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = d.Sync()
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, errors.ErrUnsupported) {
		return nil
	}
	return err
}

// logoType is what b is as a logo: a PNG, JPEG or WebP by its first bytes, when it's whole (wholeImage), or an SVG:
// a well-formed document whose one root element is <svg> in SVG's namespace, without a DTD or entities, and nothing
// but white space beside it; "" for anything else.
func logoType(b []byte) string {
	switch t := http.DetectContentType(b); t {
	case "image/png", "image/jpeg", "image/webp":
		if !wholeImage(t, b) {
			return ""
		}
		return t
	}
	if bytes.IndexByte(b, 0) >= 0 || bytes.Contains(b, []byte("<!DOCTYPE")) || bytes.Contains(b, []byte("<!ENTITY")) {
		return ""
	}
	d := xml.NewDecoder(bytes.NewReader(b))
	depth, root := 0, false
	for {
		tok, err := d.Token()
		if err == io.EOF && root && depth == 0 {
			return "image/svg+xml"
		}
		if err != nil {
			return ""
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if depth == 0 {
				if root || t.Name.Local != "svg" || t.Name.Space != "http://www.w3.org/2000/svg" {
					return ""
				}
				root = true
			}
			depth++
		case xml.EndElement:
			depth--
		case xml.Directive:
			return ""
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(t)) > 0 {
				return ""
			}
		}
	}
}

// wholeImage says whether b, a PNG, JPEG or WebP by its first bytes, is all there, as a damaged or cut-short copy
// isn't: its header valid, and each of its parts where the one before says, up to its end. A PNG's chunks from IHDR
// by an IDAT to IEND, the checksum right of each that's needed to show it (a browser passes over one that isn't, as
// libpng does); a JPEG's markers, each segment by its length and a scan's data to the marker after it, up to its end
// (EOI) after a scan; a WebP's chunks to its RIFF length, the image among them. It reads no pixels, so a large image
// costs no memory.
func wholeImage(t string, b []byte) bool {
	switch t {
	case "image/png":
		if _, err := png.DecodeConfig(bytes.NewReader(b)); err != nil {
			return false
		}
		idat := false
		for b, first := b[8:], true; len(b) >= 12; first = false {
			n := binary.BigEndian.Uint32(b)
			if uint64(n) > uint64(len(b)-12) {
				return false
			}
			kind, needed := string(b[4:8]), b[4]&0x20 == 0 // a capital first: IHDR, PLTE, IDAT, IEND
			if needed && crc32.ChecksumIEEE(b[4:8+n]) != binary.BigEndian.Uint32(b[8+n:]) || first != (kind == "IHDR") {
				return false
			}
			switch kind {
			case "IDAT":
				idat = true
			case "IEND":
				return idat
			}
			b = b[12+n:]
		}
	case "image/jpeg":
		if _, err := jpeg.DecodeConfig(bytes.NewReader(b)); err != nil {
			return false
		}
		scan := false
		for i := 2; i+1 < len(b); {
			m := b[i+1]
			switch {
			case b[i] != 0xFF || m == 0x00: // stray bytes, 0xFF 0x00 too, which libjpeg and Go pass over
				i++
				continue
			case m == 0xFF: // a fill byte
				i++
				continue
			case m == 0xD9: // the end (EOI); anything after it is left as it is
				return scan
			case m == 0x01 || m >= 0xD0 && m <= 0xD7: // a marker on its own
				i += 2
				continue
			}
			if i+4 > len(b) {
				return false
			}
			n := int(binary.BigEndian.Uint16(b[i+2:]))
			if n < 2 || i+2+n > len(b) {
				return false
			}
			i += 2 + n
			// A scan: its data runs to the next marker, as 0xFF 0x00 is a 0xFF in it, and a restart, also after fill
			// bytes, is part of it. i stops at the marker's first 0xFF.
			if m == 0xDA {
				scan = true
				for i < len(b) {
					if b[i] != 0xFF {
						i++
						continue
					}
					j := i + 1
					for j < len(b) && b[j] == 0xFF {
						j++
					}
					if j == len(b) || b[j] != 0x00 && (b[j] < 0xD0 || b[j] > 0xD7) {
						break
					}
					i = j + 1
				}
			}
		}
	case "image/webp":
		if len(b) < 12 {
			return false
		}
		n := uint64(binary.LittleEndian.Uint32(b[4:])) + 8
		if n < 12 || n > uint64(len(b)) { // at least WEBP, and no longer than the file
			return false
		}
		img := false
		for b, first := b[12:n], true; len(b) > 0; first = false {
			if len(b) < 8 {
				return false
			}
			kind, size := string(b[:4]), uint64(binary.LittleEndian.Uint32(b[4:]))
			if size > uint64(len(b)-8) || first && kind != "VP8 " && kind != "VP8L" && kind != "VP8X" {
				return false
			}
			img = img || kind == "VP8 " || kind == "VP8L" || kind == "ANMF"
			b = b[8+size:]
			if size%2 == 1 && len(b) > 0 {
				b = b[1:] // a chunk's padding to an even length
			}
		}
		return img
	}
	return false
}

// logoBack is where a logo form goes back to: Settings as it was opened, at the Logo card, with what went wrong
// (logoErrs) when something did.
func logoBack(r *http.Request, code string) string {
	u, err := url.Parse(toSettings(r))
	if err != nil {
		u = &url.URL{Path: "/settings"}
	}
	if code != "" {
		q := u.Query()
		q.Set("err", code)
		u.RawQuery = q.Encode()
	}
	u.Fragment = "logo"
	return localPath(u.String()) // parsed and written again, /%2F… can come out as //…
}

// uploadLogo takes the logo sent with Settings' form, shows it in this browser, and goes back. Its back is in the
// form's address, so it holds also when the body is refused.
func (w *web) uploadLogo(rw http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(rw, r.Body, maxLogo+(64<<10)) // the form around it
	f, _, err := r.FormFile("logo")
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge { // too big by far: the form itself was cut
		http.Redirect(rw, r, logoBack(r, "big"), http.StatusSeeOther)
		return
	} else if err != nil {
		http.Redirect(rw, r, logoBack(r, "none"), http.StatusSeeOther)
		return
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxLogo+1))
	if err != nil || len(b) > maxLogo {
		http.Redirect(rw, r, logoBack(r, "big"), http.StatusSeeOther)
		return
	}
	t := logoType(b)
	if t == "" {
		http.Redirect(rw, r, logoBack(r, "type"), http.StatusSeeOther)
		return
	}
	if err := w.logo.upload(b, t); err != nil {
		log.Printf("logo: %v", err)
		http.Redirect(rw, r, logoBack(r, "save"), http.StatusSeeOther)
		return
	}
	w.setChoice(rw, r, "logo", "")
	http.Redirect(rw, r, logoBack(r, ""), http.StatusSeeOther)
}

// showLogo shows or hides the logo in this browser; Show, the default, forgets the choice.
func (w *web) showLogo(rw http.ResponseWriter, r *http.Request) {
	switch r.FormValue("logo") {
	case "show":
		w.setChoice(rw, r, "logo", "")
	case "hide":
		w.setChoice(rw, r, "logo", "hide")
	default:
		http.Error(rw, "Bad form.", http.StatusBadRequest)
		return
	}
	http.Redirect(rw, r, logoBack(r, ""), http.StatusSeeOther)
}

// removeLogo forgets the logo and removes its file.
func (w *web) removeLogo(rw http.ResponseWriter, r *http.Request) {
	code := ""
	if err := w.logo.remove(); err != nil {
		log.Printf("logo: %v", err)
		code = "gone"
	}
	http.Redirect(rw, r, logoBack(r, code), http.StatusSeeOther)
}

// serveLogo serves the logo from memory, kept for good under the address that carries its hash, and answers a
// browser that asks whether it changed (ETag). An SVG gets a sandbox, so a script in one never runs, also when it's
// opened on its own.
func (w *web) serveLogo(rw http.ResponseWriter, r *http.Request) {
	w.logo.mu.RLock()
	s, b := w.logo.s, w.logo.image
	w.logo.mu.RUnlock()
	if b == nil {
		http.NotFound(rw, r)
		return
	}
	hd := rw.Header()
	hd.Set("Content-Type", s.Type)
	etag := `"` + s.V + `"`
	if s.Type == "image/svg+xml" {
		// Weak: an SVG is gzipped on the way, and a range is of the plain bytes, so a download resumed with If-Range
		// gets the whole logo rather than plain bytes after compressed ones. A 304 takes a weak ETag as well.
		etag = "W/" + etag
		hd.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	}
	hd.Set("ETag", etag)
	if r.URL.Query().Get("v") == s.V {
		hd.Set("Cache-Control", immutable)
	} else {
		hd.Set("Cache-Control", "private, no-cache")
	}
	http.ServeContent(rw, r, "", time.Time{}, bytes.NewReader(b))
}

// logoKind is the logo's type as Settings names it, with its size.
func logoKind(s logoInfo) string {
	kind := strings.ToUpper(strings.TrimPrefix(logoTypes[s.Type], "."))
	if kind == "JPG" {
		kind = "JPEG"
	}
	return kind + " · " + size(int64(s.Size))
}
