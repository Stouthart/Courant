package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"html"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mmcdole/gofeed"
	ext "github.com/mmcdole/gofeed/extensions"
)

// What a feed sends is kept within bounds, so a broken or hostile one can't make every page that shows its articles
// megabytes long: a summary and a title cut short, a feed's or a folder's name too (typed or imported as well); a link
// or an image's address longer than any real one is none; an item's id past maxGUID goes by its hash.
const (
	maxSummary = 400           // characters kept; a card shows three lines
	maxTitle   = 300           // of an article's title; a card shows three lines of it
	maxName    = 100           // of a feed's or a folder's name
	maxAddr    = 2000          // bytes of a link, a feed's or an image's address: what browsers and servers take anyway
	maxGUID    = 500           // bytes of an item's id as stored
	maxError   = 300           // characters of a failed check's reason, which the Feeds page shows
	maxItems   = 1000          // of one check: no real feed offers more within keepFor, and each is a write
	maxKept    = 10 * maxItems // of one feed, its newest (addItems): one that floods can't fill the drive
	wantWidth  = 768           // image width to aim for: a card is up to about 380 px wide, so this covers a 2x screen
)

// convert turns a parsed feed into items to store, all unread. Items older than keepFor are left out; older ones
// than unreadWindow come in unread too, but don't count (moveUnreadWindow).
func convert(p *gofeed.Feed, base *url.URL, now time.Time) []newItem {
	// A relative item link belongs to the site the feed names, not to the feed's own address: HBR's feed lives on
	// feeds.harvardbusiness.org, its articles on hbr.org.
	if site := resolve(base, p.Link); site != "" {
		base, _ = url.Parse(site)
	}
	// A guid that several items share, as a feed that gives each the site's address, names none of them: each goes by
	// its link, or the first would take the others' text in turn (addItems) and they'd never be stored.
	guids := make(map[string]int, len(p.Items))
	for _, it := range p.Items {
		if it.GUID != "" {
			guids[it.GUID]++
		}
	}
	horizon := now.Add(-keepFor)
	items := make([]newItem, 0, min(len(p.Items), maxItems))
	links := make(map[string]bool, cap(items))
	for _, it := range p.Items {
		if len(items) == maxItems {
			break
		}
		link := resolve(base, it.Link)
		if link == "" && len(it.Links) > 0 {
			link = resolve(base, it.Links[0])
		}
		if link == "" || links[link] {
			continue // a card needs somewhere to go; one link is one article, the first item with it gives its text
		}
		pub := cmp.Or(it.PublishedParsed, it.UpdatedParsed)
		undated := pub == nil || pub.After(now) // some feeds date their items in the future
		if undated {
			pub = &now
		}
		if pub.Before(horizon) {
			continue
		}
		links[link] = true
		page, _ := url.Parse(link)
		summary := plain(it.Description)
		if summary == "" { // a description can be just an image; only then the whole article
			summary = plain(it.Content)
		}
		guid := it.GUID
		if guids[guid] > 1 {
			guid = ""
		}
		items = append(items, newItem{
			GUID:      itemGUID(guid, link),
			Title:     clip(cmp.Or(plain(it.Title), "(untitled)"), maxTitle),
			Link:      link,
			Summary:   clip(summary, maxSummary),
			Image:     resolve(page, image(it)),
			Published: pub.Unix(),
			Undated:   undated,
		})
	}
	return items
}

// itemGUID is the id an item is stored under: its own, or else its link; one past maxGUID goes by its hash, and an
// item stored under the long one is still found by its link.
func itemGUID(guid, link string) string {
	guid = cmp.Or(guid, link)
	if len(guid) > maxGUID {
		sum := sha256.Sum256([]byte(guid))
		guid = "sha256:" + hex.EncodeToString(sum[:])
	}
	return guid
}

// resolve makes ref absolute against base; it returns "" unless the result is an http or https URL, of maxAddr bytes
// at most.
func resolve(base *url.URL, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.Opaque != "" {
		return ""
	}
	if s := u.String(); len(s) <= maxAddr {
		return s
	}
	return ""
}

// image picks an item's picture from what the feed offers, best first: Media RSS images, an image enclosure, the
// first <img> of the teaser, then of the article (at its srcset size), and the feed's thumbnails last. One whose
// address marks it as a thumbnail only wins when nothing else is offered; a Blogger image is asked for at 800 px.
func image(it *gofeed.Item) string {
	var media []map[string][]ext.Extension
	if m := it.Extensions["media"]; m != nil {
		media = append(media, m)
		for _, g := range m["group"] {
			media = append(media, g.Children)
		}
	}
	var offered []string
	for _, m := range media {
		offered = append(offered, mediaContent(m))
	}
	for _, e := range it.Enclosures {
		if strings.HasPrefix(e.Type, "image/") || e.Type == "" && imageExt(e.URL) {
			offered = append(offered, e.URL)
		}
	}
	offered = append(offered, firstImg(it.Description), firstImg(it.Content))
	if it.Image != nil {
		offered = append(offered, it.Image.URL)
	}
	for _, m := range media {
		offered = append(offered, mediaThumbnail(m))
	}
	small := ""
	for _, u := range offered {
		if u = blogger(strings.TrimSpace(u)); u == "" {
			continue
		}
		if !looksSmall(u) {
			return u
		}
		small = cmp.Or(small, u)
	}
	return small
}

var (
	thumbWord   = regexp.MustCompile(`(?i)(^|[/_.-])thumb(nail)?s?([/_.-]|$)`) // not "thumbor", a resizing service
	wpSize      = regexp.MustCompile(`-(\d+)x\d+\.[A-Za-z]+$`)
	bloggerSize = regexp.MustCompile(`^[swh]\d+(-[a-z0-9]+)*$`)
)

// looksSmall tells from an image's address that it's a thumbnail: a thumb or thumbnail folder or name, or a
// WordPress size under 400 px wide, such as photo-150x150.jpg.
func looksSmall(u string) bool {
	p, err := url.Parse(u)
	if err != nil {
		return false
	}
	if thumbWord.MatchString(p.Path) {
		return true
	}
	if m := wpSize.FindStringSubmatch(p.Path); m != nil {
		w, _ := strconv.Atoi(m[1])
		return w < 400
	}
	return false
}

// blogger asks Blogger for an image 800 px wide. Its addresses carry the size as the folder before the file name,
// such as s72-c for the 72 px thumbnails its feeds offer, and the same image comes in any size.
func blogger(u string) string {
	p, err := url.Parse(u)
	if err != nil || !(p.Host == "blogger.googleusercontent.com" || strings.HasSuffix(p.Host, ".bp.blogspot.com")) {
		return u
	}
	dir, file := path.Split(p.Path)
	parent, size := path.Split(strings.TrimSuffix(dir, "/"))
	if file == "" || !bloggerSize.MatchString(size) {
		return u
	}
	p.Path, p.RawPath = parent+"w800/"+file, ""
	return p.String()
}

// mediaThumbnail returns a media:thumbnail, on its own or inside a media:content.
func mediaThumbnail(m map[string][]ext.Extension) string {
	for _, c := range m["thumbnail"] {
		if u := cmp.Or(c.Attrs["url"], strings.TrimSpace(c.Value)); u != "" {
			return u
		}
	}
	for _, c := range m["content"] {
		for _, t := range c.Children["thumbnail"] {
			if u := t.Attrs["url"]; u != "" {
				return u
			}
		}
	}
	return ""
}

// mediaContent picks a media:content that is an image. Of several with a width, it takes the size closest to
// wantWidth from above, as with a srcset.
func mediaContent(m map[string][]ext.Extension) string {
	first, best, bestW := "", "", 0
	for _, c := range m["content"] {
		u, typ, medium := cmp.Or(c.Attrs["url"], strings.TrimSpace(c.Value)), c.Attrs["type"], c.Attrs["medium"]
		if u == "" || !(medium == "image" || strings.HasPrefix(typ, "image/") || medium == "" && typ == "" && imageExt(u)) {
			continue
		}
		first = cmp.Or(first, u)
		if w, _ := strconv.Atoi(c.Attrs["width"]); w > 0 && better(w, bestW) {
			best, bestW = u, w
		}
	}
	return cmp.Or(best, first)
}

func imageExt(u string) bool {
	switch strings.ToLower(path.Ext(strings.SplitN(u, "?", 2)[0])) {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".avif":
		return true
	}
	return false
}

var (
	imgTag     = regexp.MustCompile(`(?i)<img\b[^>]*>`)
	srcAttr    = regexp.MustCompile(`(?i)\bsrc\s*=\s*["']([^"']+)["']`)
	srcsetAttr = regexp.MustCompile(`(?i)\bsrcset\s*=\s*["']([^"']+)["']`)
	tiny       = regexp.MustCompile(`(?i)\b(?:width|height)\s*=\s*["']?1(?:["'\s/>]|$)`)
)

// firstImg returns the first <img> in HTML that isn't a 1-pixel tracker or a data: URL: the size its srcset offers
// closest to wantWidth from above, else its src, which is often the full-size original.
func firstImg(s string) string {
	if !strings.Contains(s, "<") { // plain text: no tags at all; the expressions themselves ignore case
		return ""
	}
	for _, tag := range imgTag.FindAllString(s, 5) {
		if tiny.MatchString(tag) {
			continue
		}
		if m := srcsetAttr.FindStringSubmatch(tag); m != nil {
			if u := pickSrcset(html.UnescapeString(m[1])); u != "" && !strings.HasPrefix(u, "data:") {
				return u
			}
		}
		if m := srcAttr.FindStringSubmatch(tag); m != nil && !strings.HasPrefix(m[1], "data:") {
			return html.UnescapeString(m[1])
		}
	}
	return ""
}

// pickSrcset chooses from a srcset such as "a.jpg 300w, b.jpg 768w, c.jpg 1024w": with widths, the one closest to
// wantWidth from above, else the widest; with densities (1x, 2x), 2x, else the highest. A URL runs to the first
// space, so one with a comma in it (w_300,h_200) stays whole.
func pickSrcset(set string) string {
	bestW, bestX, wURL, xURL := 0, 0.0, "", ""
	for s := strings.TrimSpace(set); s != ""; s = strings.TrimLeft(s, " \t\n\r,") {
		u, desc := s, ""
		if end := strings.IndexAny(s, " \t\n\r"); end >= 0 {
			u, s = s[:end], s[end:]
			if !strings.HasSuffix(u, ",") { // a trailing comma ends an implicit 1x candidate, not its URL's commas
				if c := strings.IndexByte(s, ','); c >= 0 {
					desc, s = s[:c], s[c+1:]
				} else {
					desc, s = s, ""
				}
			}
		} else {
			s = ""
		}
		u, desc = strings.TrimRight(u, ","), strings.TrimSpace(desc)
		switch {
		case strings.HasSuffix(desc, "w"):
			if w, err := strconv.Atoi(strings.TrimSuffix(desc, "w")); err == nil && w > 0 && better(w, bestW) {
				wURL, bestW = u, w
			}
		default: // a density, or none, which means 1x
			x := 1.0
			if d, ok := strings.CutSuffix(desc, "x"); ok {
				if v, err := strconv.ParseFloat(d, 64); err == nil {
					x = v
				}
			}
			if xURL == "" || x == 2 || bestX != 2 && x > bestX {
				xURL, bestX = u, x
			}
		}
	}
	return cmp.Or(wURL, xURL)
}

// better tells whether width w is a better pick than cur (0 is none yet): one of at least wantWidth beats one
// below it, the smaller of two above it wins, and the larger of two below it.
func better(w, cur int) bool {
	switch {
	case cur == 0:
		return true
	case w >= wantWidth:
		return cur < wantWidth || w < cur
	default:
		return cur < wantWidth && w > cur
	}
}

// plain turns an HTML fragment into one line of text. A '<' starts a tag only when a letter, '/', '!' or '?'
// follows, so a title like "a < b" survives.
func plain(s string) string {
	if !strings.ContainsAny(s, "<&") {
		return strings.Join(strings.Fields(s), " ")
	}
	var b strings.Builder
	b.Grow(len(s))
	inTag := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inTag:
			inTag = c != '>'
		case c == '<' && i+1 < len(s) && isTagStart(s[i+1]):
			inTag = true
			b.WriteByte(' ')
		default:
			b.WriteByte(c)
		}
	}
	return strings.Join(strings.Fields(html.UnescapeString(b.String())), " ")
}

func isTagStart(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || c == '/' || c == '!' || c == '?'
}

// short is a name someone typed, or an OPML file brought: its first n characters, no more.
func short(s string, n int) string {
	s = strings.TrimSpace(s)
	for i := range s {
		if n == 0 {
			return strings.TrimSpace(s[:i])
		}
		n--
	}
	return s
}

// clip shortens s to at most n characters, its ellipsis counted: cut at a word boundary where there is one.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	cut, room := 0, n-1 // the ellipsis takes one
	for i := range s {
		if room <= 0 {
			cut = i
			break
		}
		room--
	}
	if sp := strings.LastIndexByte(s[:cut], ' '); sp > 0 {
		cut = sp
	}
	return strings.TrimRight(s[:cut], " ,.;:") + "…"
}
