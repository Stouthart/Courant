package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// choice is one of several feeds a page advertises.
type choice struct{ URL, Title string }

// found is what an address someone pasted turned out to be: a feed, or several to choose from.
type found struct {
	URL, Title, Site string
	Choices          []choice
}

// startTags calls each with the attributes of every start tag called name in a page, as a browser reads them: quoted
// or not, their entities decoded, the first of a name counting, and none from a comment, a script or a style. Names
// are in lower case. Where each says false, the rest of the page goes unread.
func startTags(body []byte, name string, each func(attr map[string]string) bool) {
	z := html.NewTokenizer(bytes.NewReader(body))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return
		case html.StartTagToken, html.SelfClosingTagToken:
			tag, more := z.TagName()
			if string(tag) != name {
				continue
			}
			a := map[string]string{}
			for more {
				var k, v []byte
				k, v, more = z.TagAttr()
				if _, ok := a[string(k)]; !ok {
					a[string(k)] = string(v)
				}
			}
			if !each(a) {
				return
			}
		}
	}
}

// One check of a feed reads at most maxPages article pages, in pageTime all told: Add feed and Check now wait for
// their check, and the server ends an answer after a minute.
const (
	maxPages = 20
	pageTime = 20 * time.Second
	pageHead = 512 << 10 // of an article page read for its share image, which its head names: not megabytes of page
)

// pageImages gives each new, unread item without a picture the share image of its article page (og:image): some
// feeds offer none, or offer it where no standard looks. An item already stored isn't tried again, so one whose page
// wasn't reached in time keeps no picture.
func (f *fetcher) pageImages(feedID int64, items []newItem) {
	ctx, cancel := context.WithTimeout(f.ctx, pageTime)
	defer cancel()
	n := 0
	for i := range items {
		it := &items[i]
		if ctx.Err() != nil {
			return
		}
		if it.Image != "" || it.Read || n == maxPages || f.st.hasItem(feedID, it.GUID, it.Link) {
			continue
		}
		n++
		if body, base, _, err := f.page(ctx, it.Link, pageHead); err == nil {
			it.Image = ogImage(body, base)
		}
	}
}

// ogImage returns a page's share image, made absolute: the first usable <meta property="og:image" content="…">,
// else its first usable twitter:image, which some sites offer instead. An empty one, or one that isn't http(s),
// is passed over.
func ogImage(body []byte, base *url.URL) string {
	var image, twitter string
	startTags(body, "meta", func(a map[string]string) bool {
		switch strings.ToLower(cmp.Or(a["property"], a["name"])) {
		case "og:image":
			image = resolve(base, a["content"])
		case "twitter:image", "twitter:image:src":
			twitter = cmp.Or(twitter, resolve(base, a["content"]))
		}
		return image == ""
	})
	return cmp.Or(image, twitter)
}

// findFeed turns a pasted address into a feed: the address itself when it is one, else the feed its page
// advertises. Comment feeds are dropped when there is anything else; several left come back as choices.
func (f *fetcher) findFeed(ctx context.Context, raw string) (found, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return found{}, errors.New("That isn't a web address.")
	}
	body, final, keep, err := f.page(ctx, u.String(), maxBody)
	if err != nil {
		return found{}, explain(err)
	}
	if len(body) <= maxFeed { // a larger one can still be a page that names its feed
		p, err := parseFeed(body)
		if err == nil {
			return named(found{URL: keep, Title: cmp.Or(plain(p.Title), final.Host), Site: resolve(final, p.Link)})
		} else if errors.Is(err, errTooManyItems) {
			return found{}, fmt.Errorf("That feed lists %v.", errTooManyItems)
		}
	}
	links := feedLinks(body, final)
	switch len(links) {
	case 0:
		if len(body) > maxFeed {
			return found{}, fmt.Errorf("That address is %v and names no feed.", errFeedTooBig)
		}
		return found{}, errors.New("No feed found at that address.")
	case 1:
		body, feedURL, keep, err := f.page(ctx, links[0].URL, maxBody)
		if err != nil {
			return found{}, fmt.Errorf("The page names a feed, but it doesn't load: %v.", err)
		}
		if len(body) > maxFeed {
			return found{}, fmt.Errorf("The page names a feed, but it's %v.", errFeedTooBig)
		}
		p, err := parseFeed(body)
		if errors.Is(err, errTooManyItems) {
			return found{}, fmt.Errorf("The page names a feed, but it lists %v.", errTooManyItems)
		} else if err != nil {
			return found{}, errors.New("The page names a feed, but it isn't one.")
		}
		return named(found{URL: keep, Title: cmp.Or(plain(p.Title), links[0].Title, final.Host),
			Site: cmp.Or(resolve(feedURL, p.Link), resolve(nil, final.String()))})
	}
	return found{Choices: links}, nil
}

// named is a feed found, its name within maxName; an address longer than maxAddr, as a redirect can give, is none.
func named(f found) (found, error) {
	if len(f.URL) > maxAddr {
		return found{}, errors.New("That feed's address is too long.")
	}
	f.Title = clip(f.Title, maxName)
	return f, nil
}

// explain turns a failed fetch into a sentence for the Add form.
func explain(err error) error {
	if errors.Is(err, errLocal) {
		return errors.New("That address is on your own network; Courant only reads feeds from the internet.")
	}
	if dns, ok := errors.AsType[*net.DNSError](err); ok && dns.IsNotFound {
		return errors.New("That address doesn't exist.")
	}
	if errors.Is(err, context.DeadlineExceeded) || timedOut(err) {
		return errors.New("That site didn't answer in time.")
	}
	if se, ok := errors.AsType[*statusError](err); ok {
		switch se.code {
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("That site refuses feed readers (%v).", se)
		case http.StatusNotFound:
			return errors.New("Nothing at that address (HTTP 404).")
		}
	}
	return fmt.Errorf("Couldn't load that address: %v.", err)
}

// page fetches an address as the fetcher does and returns the body, the address it ended at, and the address to keep:
// that one while every redirect was a 301 or 308, else the one asked for, as the checks keep a feed's (fetch). The
// whole body, an error past maxBody, or with a lower limit its first limit bytes, the rest unread.
func (f *fetcher) page(ctx context.Context, addr string, limit int64) ([]byte, *url.URL, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return nil, nil, "", err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", accept+", text/html;q=0.8")
	permanent := true
	resp, err := (&http.Client{Transport: f.tr, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if c := r.Response.StatusCode; c != http.StatusMovedPermanently && c != http.StatusPermanentRedirect {
			permanent = false
		}
		return redirect(r, via)
	}}).Do(req)
	if err != nil {
		return nil, nil, "", bare(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, "", &statusError{resp.StatusCode, resp.Status}
	}
	keep := addr
	if permanent { // unless that's longer than an address may be (maxAddr), as fetch has it
		keep = cmp.Or(resolve(nil, resp.Request.URL.String()), addr)
	}
	if limit < maxBody {
		body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
		return body, resp.Request.URL, keep, err
	}
	body, err := readBody(resp.Body, maxBody, errTooBig)
	return body, resp.Request.URL, keep, err
}

// feedLinks reads <link rel="alternate" type="application/rss+xml" …> and its Atom and JSON kin from a page.
func feedLinks(body []byte, base *url.URL) []choice {
	var all []choice
	seen := map[string]bool{}
	startTags(body, "link", func(a map[string]string) bool {
		t := strings.ToLower(a["type"])
		if !slices.Contains(strings.Fields(strings.ToLower(a["rel"])), "alternate") ||
			!(strings.Contains(t, "rss") || strings.Contains(t, "atom") || strings.Contains(t, "feed+json")) {
			return true
		}
		if u := resolve(base, a["href"]); u != "" && !seen[u] {
			seen[u] = true
			all = append(all, choice{URL: u, Title: clip(strings.Join(strings.Fields(a["title"]), " "), maxName)})
		}
		return true
	})
	var posts []choice
	for _, c := range all {
		if !strings.Contains(strings.ToLower(c.URL+" "+c.Title), "comment") {
			posts = append(posts, c)
		}
	}
	if len(posts) > 0 {
		return posts
	}
	return all
}
