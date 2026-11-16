package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFeedPaths(t *testing.T) {
	fs := []folder{{ID: 1, Name: "Music"}, {ID: 2, Name: "All"}}
	withSlugs(fs) // a folder called All may not take /all: that's where feeds in no folder live
	paths := feedPaths(fs, []feedName{
		{ID: 10, FolderID: 1, Title: "Synthtopia"},
		{ID: 11, FolderID: 1, Title: "Synthtopia!"}, // same name: numbered, in A-to-Z order
		{ID: 12, FolderID: 2, Title: "Synthtopia"},  // same name in another folder: no number
		{ID: 13, FolderID: 0, Title: "Loose Feed"},
		{ID: 14, FolderID: 1, Title: "B-Side"}, // A to Z in any capitals, not by id: "b side" comes first
		{ID: 15, FolderID: 1, Title: "b side"},
	})
	for id, want := range map[int64]string{10: "/music/synthtopia", 11: "/music/synthtopia-2",
		12: "/all-2/synthtopia", 13: "/all/loose-feed", 14: "/music/b-side-2", 15: "/music/b-side"} {
		if got := paths[id].Path; got != want {
			t.Errorf("feed %d: %q, want %q", id, got, want)
		}
	}
}

// TestFeedPage requests a feed's page as a browser would: its articles only, its breadcrumb, an address in other
// capitals sent to the right one, an unknown feed home, and Mark all read for that feed alone.
func TestFeedPage(t *testing.T) {
	st := newTestStore(t)
	music := mustFolder(t, st, "Music")
	synth := mustFeed(t, st, music, "https://example.com/synth")
	other := mustFeed(t, st, music, "https://example.com/other")
	st.updateFeed(synth, "Synthtopia", "https://example.com/synth", music)
	st.addItems(synth, []newItem{{GUID: "s", Title: "A synth article", Link: "https://example.com/s", Published: 2000}})
	st.addItems(other, []newItem{{GUID: "o", Title: "Another article", Link: "https://example.com/o", Published: 1000}})
	h := newWeb(st, nil, &backups{st: st, dir: t.TempDir()}).routes()
	get := func(path string) *http.Response {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Result()
	}

	resp := get("/music/synthtopia")
	body, _ := io.ReadAll(resp.Body)
	page := string(body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, "<title>Courant › Music › Synthtopia</title>") ||
		!strings.Contains(page, "A synth article") || strings.Contains(page, "Another article") {
		t.Errorf("feed page: %d\n%s", resp.StatusCode, page)
	}
	if !strings.Contains(page, `class="src" href="/music/synthtopia"`) {
		t.Error("a card's source name doesn't link to its feed")
	}
	if resp := get("/Music/Synthtopia"); resp.StatusCode != http.StatusMovedPermanently ||
		resp.Header.Get("Location") != "/music/synthtopia" {
		t.Errorf("capitals: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp := get("/music/nothing-here"); resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/" {
		t.Errorf("unknown feed: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp := get("/all"); resp.StatusCode != http.StatusFound {
		t.Errorf("/all on its own: %d, want a redirect home", resp.StatusCode)
	}

	maxID, _ := st.maxItemID()
	if err := st.markAllRead(scope{folder: music.Int64, feed: synth}, maxID); err != nil {
		t.Fatal(err)
	}
	if _, n := pageCounts(t, st, scope{feed: other}); n != 1 {
		t.Errorf("Mark all read on one feed touched another: %d unread left there, want 1", n)
	}
}
