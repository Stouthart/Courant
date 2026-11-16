package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestServerHint(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		header http.Header
		want   time.Duration
	}{
		{http.Header{"Retry-After": {"120"}}, 2 * time.Minute},
		{http.Header{"Retry-After": {now.Add(time.Hour).Format(http.TimeFormat)}}, time.Hour},
		{http.Header{"Cache-Control": {"public, max-age=600"}}, 10 * time.Minute},
		{http.Header{"Retry-After": {"60"}, "Cache-Control": {"max-age=300"}}, 5 * time.Minute}, // the longer
		{http.Header{}, 0},
	} {
		if got := serverHint(c.header, now); got != c.want {
			t.Errorf("serverHint(%v) = %v, want %v", c.header, got, c.want)
		}
	}
}

func TestTTLHint(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"<rss><channel><ttl>60</ttl></channel></rss>": time.Hour,
		"<rss><ttl> 15 </ttl></rss>":                  15 * time.Minute,
		"<rss><ttl>soon</ttl></rss>":                  0,
		"<feed></feed>":                               0,
	} {
		if got := ttlHint([]byte(in)); got != want {
			t.Errorf("ttlHint(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestPublicOnly(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:80", "192.168.8.2:8843", "10.1.2.3:80", "172.16.0.1:443",
		"[::1]:443", "[fe80::1]:80", "[fd2d:9903:d29f::1]:80", "100.100.1.1:80", "0.0.0.0:80", "[::ffff:192.168.8.1]:80"} {
		if err := publicOnly("tcp", addr, nil); !errors.Is(err, errLocal) {
			t.Errorf("publicOnly(%s) = %v, want errLocal", addr, err)
		}
	}
	for _, addr := range []string{"8.8.8.8:443", "93.184.216.34:80", "[2606:4700::1111]:443"} {
		if err := publicOnly("tcp", addr, nil); err != nil {
			t.Errorf("publicOnly(%s) = %v, want nil", addr, err)
		}
	}
}

func TestExplain(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{&statusError{403, "403 Forbidden"}, "refuses feed readers (HTTP 403 Forbidden)"},
		{&statusError{404, "404 Not Found"}, "Nothing at that address"},
		{fmt.Errorf("dial: %w", errLocal), "on your own network"},
		{errors.New("something else"), "Couldn't load that address: something else"},
	} {
		if got := explain(c.err).Error(); !strings.Contains(got, c.want) {
			t.Errorf("explain(%v) = %q, want it to contain %q", c.err, got, c.want)
		}
	}
}

func TestOgImage(t *testing.T) {
	base, _ := url.Parse("https://example.com/2026/11/article")
	for page, want := range map[string]string{
		`<meta property="og:image" content="https://cdn.example/a.jpg">`:                          "https://cdn.example/a.jpg",
		`<META content='/img/b.png?w=1200&amp;h=630' property='og:image' />`:                      "https://example.com/img/b.png?w=1200&h=630",
		`<meta property="og:title" content="T"><meta name="og:image" content="c.jpg">`:            "https://example.com/2026/11/c.jpg",
		`<meta property="og:image:width" content="1200">`:                                         "",
		`<meta name="twitter:image" content="/images/logo.png">`:                                  "https://example.com/images/logo.png",
		`<meta name="twitter:image" content="/t.png"><meta property="og:image" content="/o.jpg">`: "https://example.com/o.jpg",
		// An empty or unusable one is passed over, for the next og:image or the twitter:image.
		`<meta property="og:image" content=""><meta name="twitter:image" content="/t.png">`:              "https://example.com/t.png",
		`<meta property="og:image" content="data:bad"><meta property="og:image" content="/o.jpg">`:       "https://example.com/o.jpg",
		`<meta name="twitter:image" content="data:bad"><meta name="twitter:image:src" content="/t.png">`: "https://example.com/t.png",
		`<p>No head at all</p>`: "",
	} {
		if got := ogImage([]byte(page), base); got != want {
			t.Errorf("ogImage(%s) = %q, want %q", page, got, want)
		}
	}
}

// TestFeedLinksEscapedURL checks that &amp; in a page's feed link becomes &, as the browser would read it.
func TestFeedLinksEscapedURL(t *testing.T) {
	base, _ := url.Parse("https://example.com/news")
	got := feedLinks([]byte(`<link rel="alternate" type="application/rss+xml" href="/feed?a=1&amp;b=2">`), base)
	if len(got) != 1 || got[0].URL != "https://example.com/feed?a=1&b=2" {
		t.Fatalf("feedLinks = %+v", got)
	}
}
