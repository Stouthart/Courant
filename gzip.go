package main

import (
	"compress/gzip"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// gzipped compresses text answers for browsers that accept gzip, a page to about a tenth of its size. Bitmaps,
// redirects, errors and range requests pass through as they are; an SVG logo is text.
func gzipped(h http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Add("Vary", "Accept-Encoding")
		if !acceptsGzip(strings.Join(r.Header.Values("Accept-Encoding"), ",")) || r.Header.Get("Range") != "" {
			h.ServeHTTP(rw, r)
			return
		}
		gw := &gzipWriter{ResponseWriter: rw}
		defer gw.close()
		h.ServeHTTP(gw, r)
	})
}

// acceptsGzip reads Accept-Encoding: gzip as a whole word, not refused with q=0. Browsers just list it; this is for
// any other client that says no.
func acceptsGzip(header string) bool {
	for part := range strings.SplitSeq(header, ",") {
		coding, params, err := mime.ParseMediaType(strings.TrimSpace(part))
		if err != nil || coding != "gzip" {
			continue
		}
		if q, ok := params["q"]; ok {
			v, err := strconv.ParseFloat(q, 64)
			return err == nil && v > 0 && v <= 1
		}
		return true
	}
	return false
}

// gzipFree holds writers at the fastest level (on the router it compresses an article page in 1.9 ms, where the
// default level takes 5.2 for 1.1 kB less), a few, kept: a sync.Pool loses them at nearly every page's garbage
// collection, and a new one is most of a page's memory.
var gzipFree = make(chan *gzip.Writer, 4)

// gzipWriter decides at the header whether to compress: only a 200 of a text type.
type gzipWriter struct {
	http.ResponseWriter
	gz      *gzip.Writer
	decided bool
}

func (g *gzipWriter) WriteHeader(code int) {
	if !g.decided {
		g.decided = true
		h := g.Header()
		if code == http.StatusOK && h.Get("Content-Encoding") == "" && compressible(h.Get("Content-Type")) {
			h.Del("Content-Length")
			h.Set("Content-Encoding", "gzip")
			select {
			case g.gz = <-gzipFree:
				g.gz.Reset(g.ResponseWriter)
			default:
				g.gz, _ = gzip.NewWriterLevel(g.ResponseWriter, gzip.BestSpeed)
			}
		}
	}
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipWriter) Write(b []byte) (int, error) {
	if !g.decided {
		if g.Header().Get("Content-Type") == "" {
			g.Header().Set("Content-Type", http.DetectContentType(b))
		}
		g.WriteHeader(http.StatusOK)
	}
	if g.gz != nil {
		return g.gz.Write(b)
	}
	return g.ResponseWriter.Write(b)
}

// ReadFrom hands what isn't compressed, such as an image's file, on to the connection's own ReadFrom, which copies
// with net/http's pooled buffer, over HTTP/1.1; HTTP/2 has none, so a buffer of copyBufs does, rather than a new one
// of 32 kB for each answer.
func (g *gzipWriter) ReadFrom(src io.Reader) (int64, error) {
	if rf, ok := g.ResponseWriter.(io.ReaderFrom); ok && g.decided && g.gz == nil {
		return rf.ReadFrom(src)
	}
	buf := copyBufs.Get().(*[64 << 10]byte)
	defer copyBufs.Put(buf)
	return io.CopyBuffer(struct{ io.Writer }{g}, src, buf[:])
}

// copyBufs are the buffers ReadFrom copies with where the connection can't (HTTP/2), kept for the next answer.
var copyBufs = sync.Pool{New: func() any { return new([64 << 10]byte) }}

func (g *gzipWriter) close() {
	if g.gz != nil {
		g.gz.Close()
		select {
		case gzipFree <- g.gz:
		default:
		}
	}
}

func compressible(contentType string) bool {
	mt, _, _ := strings.Cut(contentType, ";")
	switch strings.TrimSpace(mt) {
	case "text/html", "text/css", "text/plain", "application/json", "application/manifest+json", "image/svg+xml":
		return true
	}
	return false
}
