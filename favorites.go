package main

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net/url"
	"strings"
	"time"
)

// The favorites as an RSS file, to keep outside Courant and to put back: what an OPML backup can't bring back, as a
// feed stops offering an article long before its favorite goes. Any reader opens the file; only Courant reads from
// it where each article belongs (RSS's own <source>) and when it became a favorite.

// favNS is the namespace of what RSS has no place for: courant:favorite, when it became a favorite, and courant:guid,
// its id in its own feed. An article that carries the first was written by Courant, its title stored as it stands.
// mediaNS is Media RSS, for its image.
const (
	favNS   = "https://github.com/Stouthart/Courant"
	mediaNS = "http://search.yahoo.com/mrss/"
)

// maxFavorites is the most articles one favorites file may bring: what maxImport holds of real ones, at about a
// kilobyte each. A file of that size full of the barest items has over 23,000, which is two seconds of writes on a
// Mac and more on the router, with the fetcher waiting for its turn.
const maxFavorites = 2000

// favorite is an article in a favorites file: its feed's address, what it says, and when it became a favorite.
type favorite struct {
	newItem
	FeedURL string
	At      int64
}

// favoritesRSS is every favorite as an item of an RSS feed, the newest favorite first, with link as the channel's:
// the Favorites page it came from. It carries no date of its own, and favorites of one second go by their feed's
// address and their id, not by the order this database happened to store them in: two exports of the same
// favorites are the same bytes, from a Courant they were put back into as well.
//
// An item's guid is the hash of its feed's address and its own id: two feeds can each have an item under one id,
// and one feed two ids that differ by a space at the end, which a reader trims, and it would take either pair for one
// article. courant:guid keeps its own, as it stands. Its description is HTML, as a reader takes any feed's to be,
// so the summary's text is escaped for that too: a < in it stays a <.
func favoritesRSS(st *store, link string) ([]byte, error) {
	rows, err := st.ro.Query(`SELECT i.guid, i.title, i.link, i.summary, i.image, i.published, i.favorite_at,
		f.title, f.url FROM items i INDEXED BY items_favorite JOIN feeds f ON f.id = i.feed_id
		WHERE i.favorite_at > 0 ORDER BY i.favorite_at DESC, f.url, i.guid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	esc := func(s string) string {
		var b strings.Builder
		xml.EscapeText(&b, []byte(s)) // a strings.Builder's writes don't fail
		return b.String()
	}
	date := func(unix int64) string { return time.Unix(unix, 0).UTC().Format(time.RFC1123Z) }
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s<rss version=\"2.0\" xmlns:courant=\"%s\" xmlns:media=\"%s\">\n  <channel>\n"+
		"    <title>Courant favorites</title>\n    <link>%s</link>\n"+
		"    <description>The articles kept as favorites in Courant.</description>\n",
		xml.Header, favNS, mediaNS, esc(link))
	for rows.Next() {
		var f favorite
		var feed string
		if err := rows.Scan(&f.GUID, &f.Title, &f.Link, &f.Summary, &f.Image, &f.Published, &f.At, &feed,
			&f.FeedURL); err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "    <item>\n      <title>%s</title>\n      <link>%s</link>\n"+
			"      <guid isPermaLink=\"false\">sha256:%x</guid>\n      <pubDate>%s</pubDate>\n",
			esc(f.Title), esc(f.Link), sha256.Sum256([]byte(f.FeedURL+" "+f.GUID)), date(f.Published)) // no address has a space
		if f.Summary != "" {
			fmt.Fprintf(&b, "      <description>%s</description>\n", esc(html.EscapeString(f.Summary)))
		}
		if f.Image != "" {
			fmt.Fprintf(&b, "      <media:content url=\"%s\" medium=\"image\"/>\n", esc(f.Image))
		}
		fmt.Fprintf(&b, "      <source url=\"%s\">%s</source>\n      <courant:guid>%s</courant:guid>\n"+
			"      <courant:favorite>%s</courant:favorite>\n    </item>\n",
			esc(f.FeedURL), esc(feed), esc(f.GUID), date(f.At))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	b.WriteString("  </channel>\n</rss>\n")
	return b.Bytes(), nil
}

// readFavorites puts the favorites of an RSS file back, as addFavorites does, and returns how many became one, how
// many were skipped for their feed, which isn't here or which they don't name (a file that isn't Courant's), and
// how many for having no address to open. Other XML, such as OPML or an Atom feed, is refused (badFile), and so
// are an <rss> without a channel and a file with more after </rss>, before a single favorite goes in; one with more
// than maxFavorites articles is too (errTooMany). What a file brings is kept within the bounds a feed's items are
// (convert).
func readFavorites(st *store, r io.Reader, now time.Time) (added, noFeed, noLink int, err error) {
	// Each item's elements by their full names: a tag alone would also take media:title for the title, or an
	// atom:link without text for the link.
	var doc struct {
		XMLName xml.Name `xml:"rss"`
		Channel *struct {
			Items []struct {
				Els []struct {
					XMLName xml.Name
					Text    string `xml:",chardata"`
					URL     string `xml:"url,attr"`
				} `xml:",any"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	d := xml.NewDecoder(r)
	if err := d.Decode(&doc); err != nil {
		return 0, 0, 0, badFile{err}
	}
	if err := onlyBlank(d, "</rss>"); err != nil {
		return 0, 0, 0, err
	}
	if doc.Channel == nil {
		return 0, 0, 0, badFile{errors.New("it has no channel")}
	}
	if len(doc.Channel.Items) > maxFavorites {
		return 0, 0, 0, errTooMany
	}
	favs := make([]favorite, 0, len(doc.Channel.Items))
	for _, it := range doc.Channel.Items {
		var f favorite
		var pub, at, guid, own string
		ours, whole := false, false // Courant's own file; and one with courant:guid, its summary as HTML
		for _, e := range it.Els {
			switch text := strings.TrimSpace(e.Text); e.XMLName {
			case xml.Name{Local: "title"}:
				f.Title = e.Text
			case xml.Name{Local: "link"}:
				f.Link = text
			case xml.Name{Local: "guid"}:
				f.GUID, guid = text, e.Text
			case xml.Name{Local: "pubDate"}:
				pub = text
			case xml.Name{Local: "description"}:
				f.Summary = e.Text
			case xml.Name{Local: "source"}:
				f.FeedURL = strings.TrimSpace(e.URL)
			case xml.Name{Space: mediaNS, Local: "content"}:
				f.Image = e.URL
			case xml.Name{Space: favNS, Local: "favorite"}:
				at, ours = text, true
			case xml.Name{Space: favNS, Local: "guid"}:
				own, whole = e.Text, true
			}
		}
		if f.Link = resolve(nil, f.Link); f.Link == "" {
			noLink++
			continue
		}
		if f.FeedURL == "" {
			noFeed++
			continue
		}
		// Courant's own ids come back as they stand, a space around one too: only then is the next export the same.
		switch {
		case !ours: // another reader's file: HTML, as a feed's
			f.Title, f.Summary = plain(f.Title), plain(f.Summary)
		case whole: // the text back out of its HTML, and its own id
			f.Summary, f.GUID = html.UnescapeString(f.Summary), own
		default: // a first 3.2's file: its guid is the item's own, its summary as it stands
			f.GUID = guid
		}
		f.Title, f.Summary = clip(cmp.Or(f.Title, "(untitled)"), maxTitle), clip(f.Summary, maxSummary)
		page, _ := url.Parse(f.Link)
		f.Image, f.GUID = resolve(page, f.Image), itemGUID(f.GUID, f.Link)
		// Its own dates, neither in the future; without one, a favorite as of now, published when it became one.
		f.At = min(cmp.Or(rssDate(at), now.Unix()), now.Unix())
		f.Published = min(cmp.Or(rssDate(pub), f.At), now.Unix())
		favs = append(favs, f)
	}
	added, missing, err := st.addFavorites(favs)
	return added, noFeed + missing, noLink, err
}

// rssDate reads a date as an RSS file writes it, Courant's own first; 0 for none it knows.
func rssDate(s string) int64 {
	for _, layout := range []string{time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil && t.Unix() > 0 {
			return t.Unix()
		}
	}
	return 0
}
