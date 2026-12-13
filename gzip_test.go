package main

import "testing"

// TestCompressible, as Deck's and Pulse's: text goes compressed, an SVG logo too (it is text); a picture as it is.
func TestCompressible(t *testing.T) {
	for typ, want := range map[string]bool{"text/html; charset=utf-8": true, "text/css": true,
		"application/manifest+json": true, "image/svg+xml": true, "image/png": false, "image/jpeg": false} {
		if got := compressible(typ); got != want {
			t.Errorf("%s: %v, want %v", typ, got, want)
		}
	}
}
