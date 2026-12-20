package main

import (
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/mmcdole/gofeed"
	ext "github.com/mmcdole/gofeed/extensions"
)

func TestPlain(t *testing.T) {
	for in, want := range map[string]string{
		"a &amp; b":                     "a & b",
		"<p>Hello <b>world</b></p>":     "Hello world",
		"a < b":                         "a < b",
		"  many   spaces\n here ":       "many spaces here",
		"<![CDATA[x]]>text<br/>more":    "text more",
		"&lt;script&gt;alert()&lt;/sc…": "<script>alert()</sc…",
	} {
		if got := plain(in); got != want {
			t.Errorf("plain(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestClip(t *testing.T) {
	if got := clip("short", 10); got != "short" {
		t.Errorf("short text changed: %q", got)
	}
	if got, want := clip("one two three four", 12), "one two…"; got != want {
		t.Errorf("clip = %q, want %q", got, want)
	}
	if got, want := clip("unbroken", 5), "unbr…"; got != want { // no word boundary: five characters, the ellipsis one
		t.Errorf("clip = %q, want %q", got, want)
	}
	if got, want := clip("ééé ééé ééé", 6), "ééé…"; got != want { // counts characters, not bytes
		t.Errorf("clip = %q, want %q", got, want)
	}
}

func TestResolve(t *testing.T) {
	base, _ := url.Parse("https://example.com/news/item")
	for in, want := range map[string]string{
		"/img/a.jpg":          "https://example.com/img/a.jpg",
		"b.jpg":               "https://example.com/news/b.jpg",
		"http://other.nl/x":   "http://other.nl/x",
		"https:article":       "",
		"https://:443/path":   "",
		"javascript:alert(1)": "",
		"mailto:a@b.c":        "",
		"   ":                 "",
	} {
		if got := resolve(base, in); got != want {
			t.Errorf("resolve(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPickSrcset(t *testing.T) {
	for in, want := range map[string]string{
		"a.jpg 300w, b.jpg 768w, c.jpg 1024w": "b.jpg", // the smallest at least 768
		"c.jpg 2048w, b.jpg 1024w":            "b.jpg", // order doesn't matter
		"a.jpg 300w, b.jpg 600w":              "b.jpg", // all too small: the widest
		"a.jpg 1x, b.jpg 2x, c.jpg 3x":        "b.jpg", // densities: 2x
		"a.jpg 1x, c.jpg 1.5x":                "c.jpg", // no 2x: the highest
		"a.jpg":                               "a.jpg", // no descriptor
		"a.jpg, b.jpg 2x":                     "b.jpg", // the first candidate has an implicit 1x
		"a.jpg, b.jpg 1.5x":                   "b.jpg",
		"a.jpg, b.jpg, c.jpg 2x":              "c.jpg",
		"https://x/w_300,h_200/a.jpg 300w, https://x/w_800,h_450/a.jpg 800w": "https://x/w_800,h_450/a.jpg",
	} {
		if got := pickSrcset(in); got != want {
			t.Errorf("pickSrcset(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFirstImg(t *testing.T) {
	for in, want := range map[string]string{
		`<img src="https://t.co/p.gif" width="1" height="1"><img src="https://x/a.jpg">`: "https://x/a.jpg",
		`<img src="data:image/png;base64,AAAA"><img src="https://x/b.jpg">`:              "https://x/b.jpg",
		`<IMG SRC='https://x/c.jpg'>`: "https://x/c.jpg",
		`<img src="https://x/full.jpg" srcset="https://x/s.jpg 300w, https://x/m.jpg 768w, https://x/full.jpg 2560w">`: "https://x/m.jpg",
		`<p>no image</p>`: "",
	} {
		if got := firstImg(in); got != want {
			t.Errorf("firstImg(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMediaImage(t *testing.T) {
	m := map[string][]ext.Extension{"content": {
		{Attrs: map[string]string{"url": "https://x/400.jpg", "medium": "image", "width": "400"}},
		{Attrs: map[string]string{"url": "https://x/2048.jpg", "medium": "image", "width": "2048"}},
		{Attrs: map[string]string{"url": "https://x/1024.jpg", "medium": "image", "width": "1024"}},
		{Attrs: map[string]string{"url": "https://x/clip.mp4", "medium": "video", "width": "800"}},
	}}
	if got, want := mediaContent(m), "https://x/1024.jpg"; got != want {
		t.Errorf("mediaContent = %q, want %q", got, want)
	}
	thumb := map[string][]ext.Extension{"thumbnail": {{Attrs: map[string]string{"url": "https://x/t.jpg"}}}}
	if got, want := mediaThumbnail(thumb), "https://x/t.jpg"; got != want {
		t.Errorf("mediaThumbnail = %q, want %q", got, want)
	}
}

// TestImage covers the feeds that showed blurry thumbnails: Sound On Sound (a thumbnail in Media RSS, the real
// image in the article) and Archimago (only Blogger's 72 px thumbnail), and the ones that showed the wrong image or
// none: Macworld, HubSpot, DJ Mag and ArchDaily.
func TestImage(t *testing.T) {
	media := func(kind, u string) ext.Extensions {
		return ext.Extensions{"media": {kind: {{Attrs: map[string]string{"url": u, "medium": "image"}}}}}
	}
	for name, c := range map[string]struct {
		it   *gofeed.Item
		want string
	}{
		"article image over a thumbnail": {&gofeed.Item{
			Extensions:  media("content", "https://cdn.example/styles/thumbnail/s3/a.jpg"),
			Description: `<p><img width="1200" src="https://cdn.example/styles/medium/s3/a.jpg"></p>`},
			"https://cdn.example/styles/medium/s3/a.jpg"},
		"Blogger thumbnail at 800 px": {&gofeed.Item{
			Image: &gofeed.Image{URL: "https://blogger.googleusercontent.com/img/b/R29v/AVvX/s72-w640-h344-c/New%20Dimensions!.jpg"}},
			"https://blogger.googleusercontent.com/img/b/R29v/AVvX/w800/New%20Dimensions%21.jpg"},
		"only a small one: still used": {&gofeed.Item{
			Extensions: media("thumbnail", "https://x.example/photo-150x150.jpg")},
			"https://x.example/photo-150x150.jpg"},
		"a resizing service isn't a thumbnail": {&gofeed.Item{
			Extensions: media("content", "https://cdn.example/thumbor/abc=/1200x800/x.jpg"),
			Content:    `<img src="https://cdn.example/other.jpg">`},
			"https://cdn.example/thumbor/abc=/1200x800/x.jpg"},
		"WordPress large size is fine": {&gofeed.Item{
			Extensions: media("content", "https://x.example/photo-1024x576.jpg")},
			"https://x.example/photo-1024x576.jpg"},
		"the enclosure over a box in the article (Macworld)": {&gofeed.Item{
			Enclosures: []*gofeed.Enclosure{{URL: "https://x.example/cover.jpg", Type: "image/jpeg"}},
			Content:    `<p><img width="400px" src="https://shop.example/product.jpg"></p>`},
			"https://x.example/cover.jpg"},
		"the teaser's image over the article's first (HubSpot)": {&gofeed.Item{
			Description: `<img src="https://x.example/featured.png" class="hs-featured-image">`,
			Content:     `<img class="hs-cta-img" src="https://x.example/cta.png">`},
			"https://x.example/featured.png"},
		"a Media RSS address as text (DJ Mag)": {&gofeed.Item{
			Extensions: ext.Extensions{"media": {"content": {{Value: " https://djmag.example/a.jpg.webp?itok=x "}}}}},
			"https://djmag.example/a.jpg.webp?itok=x"},
		"an enclosure without a type (ArchDaily)": {&gofeed.Item{
			Enclosures: []*gofeed.Enclosure{{URL: "https://images.example/newsletter/a.jpg?1794"}}},
			"https://images.example/newsletter/a.jpg?1794"},
	} {
		if got := image(c.it); got != c.want {
			t.Errorf("%s: image = %q, want %q", name, got, c.want)
		}
	}
}

func TestConvert(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	old, future, recent := now.Add(-90*24*time.Hour), now.Add(time.Hour), now.Add(-10*24*time.Hour)
	base, _ := url.Parse("https://example.com/feed")
	p := &gofeed.Feed{Items: []*gofeed.Item{
		{Title: "Image only in the description", Link: "/a", PublishedParsed: &recent,
			Description: `<img src="/i.jpg">`, Content: "<p>The body text.</p>"},
		{Title: "Too old", Link: "/b", PublishedParsed: &old},
		{Title: "From the future", Link: "/c", PublishedParsed: &future},
		{Title: "No link"},
		{Title: "No date", Link: "/d"},
		{Title: "At this instant", Link: "/e", PublishedParsed: &now},
	}}
	items := convert(p, base, now)
	if len(items) != 4 {
		t.Fatalf("got %d items, want 4 (too old and linkless left out): %+v", len(items), items)
	}
	if items[0].Undated || !items[1].Undated || !items[2].Undated || items[2].Published != now.Unix() || items[3].Undated {
		t.Errorf("dated by this check, a future one and one without a date only: %+v", items)
	}
	a := items[0]
	if a.Summary != "The body text." || a.Image != "https://example.com/i.jpg" || a.Link != "https://example.com/a" {
		t.Errorf("first item = %+v", a)
	}
	if a.Read {
		t.Error("a 10-day-old item arrived read; it should arrive unread, and only not count")
	}
	if items[1].Published != now.Unix() || items[1].Read {
		t.Errorf("a future date should become now and stay unread: %+v", items[1])
	}

	// HBR: the feed on feeds.harvardbusiness.org, its articles on hbr.org, linked without the host
	hbr := &gofeed.Feed{Link: "http://hbr.org", Items: []*gofeed.Item{{Title: "T", Link: "/2026/11/a", PublishedParsed: &recent}}}
	feedURL, _ := url.Parse("http://feeds.harvardbusiness.org/harvardbusiness/")
	if got := convert(hbr, feedURL, now); len(got) != 1 || got[0].Link != "http://hbr.org/2026/11/a" {
		t.Errorf("a relative link on HBR's feed: %+v", got)
	}
}

// TestConvertMaxItems checks that repeats don't use up the limit, and the first item for a link wins.
func TestConvertMaxItems(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	p := &gofeed.Feed{Items: []*gofeed.Item{{Title: "First", Link: "/0"}, {Title: "Repeat", Link: "/0"}}}
	for i := range maxItems + 500 {
		p.Items = append(p.Items, &gofeed.Item{Title: "T", Link: fmt.Sprintf("/%d", i)})
	}
	base, _ := url.Parse("https://example.com/feed")
	items := convert(p, base, now)
	if len(items) != maxItems {
		t.Fatalf("got %d items, want %d", len(items), maxItems)
	}
	if want := fmt.Sprintf("https://example.com/%d", maxItems-1); items[0].Title != "First" || items[maxItems-1].Link != want {
		t.Errorf("first title %q, last link %q; want First, %q", items[0].Title, items[maxItems-1].Link, want)
	}
}

// TestConvertSharedGUID checks a feed whose items all carry one guid, as one that gives each the site's address: each
// goes by its link, so all of them are stored, each with its own text.
func TestConvertSharedGUID(t *testing.T) {
	now := time.Now()
	p := &gofeed.Feed{}
	for i, title := range []string{"One", "Two", "Three"} {
		pub := now.Add(-time.Duration(3-i) * time.Hour)
		p.Items = append(p.Items, &gofeed.Item{Title: title, Link: fmt.Sprintf("/%d", i+1),
			GUID: "https://example.com/", PublishedParsed: &pub})
	}
	base, _ := url.Parse("https://example.com/feed")
	st := newTestStore(t)
	fid := mustFeed(t, st, mustFolder(t, st, "News"), base.String())
	if _, err := st.addItems(fid, convert(p, base, now)); err != nil {
		t.Fatal(err)
	}
	var titles string
	want := "One https://example.com/1, Two https://example.com/2, Three https://example.com/3"
	if err := st.db.QueryRow(`SELECT group_concat(title || ' ' || link, ', ')
		FROM (SELECT title, link FROM items ORDER BY id)`).Scan(&titles); err != nil || titles != want {
		t.Errorf("three articles under one guid: %s, %v; want all three at their links", titles, err)
	}
}
