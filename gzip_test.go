package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestCompressible, as Deck's and Pulse's: text goes compressed, an SVG logo too (it is text); a picture as it is.
func TestCompressible(t *testing.T) {
	for typ, want := range map[string]bool{"text/html; charset=utf-8": true, "text/css": true,
		"application/manifest+json": true, "image/svg+xml": true, "image/png": false, "image/jpeg": false} {
		if got := compressible(typ); got != want {
			t.Errorf("%s: %v, want %v", typ, got, want)
		}
	}
}

// readFromRecorder is a connection that says when its ReadFrom is used, as net/http's is for a file it can send whole.
type readFromRecorder struct {
	*httptest.ResponseRecorder
	used bool
}

func (r *readFromRecorder) ReadFrom(src io.Reader) (int64, error) {
	r.used = true
	return io.Copy(r.ResponseRecorder, src)
}

// TestGzipReadFrom checks that what isn't compressed, such as a cached image, reaches the connection's own ReadFrom,
// which copies with net/http's pooled buffer (or sendfile) rather than a new one; and that text is still compressed.
func TestGzipReadFrom(t *testing.T) {
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{7}, 40_000)...)
	css := strings.Repeat("body { color: red; }\n", 2000)
	for _, c := range []struct {
		name, body string
		gzipped    bool
	}{{"image.png", string(png), false}, {"style.css", css, true}} {
		h := gzipped(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			http.ServeContent(rw, r, c.name, time.Time{}, strings.NewReader(c.body))
		}))
		r := httptest.NewRequest(http.MethodGet, "/"+c.name, nil)
		r.Header.Set("Accept-Encoding", "gzip")
		rec := &readFromRecorder{ResponseRecorder: httptest.NewRecorder()}
		h.ServeHTTP(rec, r)
		got := rec.Body.Bytes()
		if c.gzipped {
			zr, err := gzip.NewReader(rec.Body)
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			got, _ = io.ReadAll(zr)
		}
		if string(got) != c.body || rec.used == c.gzipped {
			t.Errorf("%s: %d bytes of %d, connection's ReadFrom used: %v; want all, %v", c.name, len(got), len(c.body),
				rec.used, !c.gzipped)
		}
	}
}
