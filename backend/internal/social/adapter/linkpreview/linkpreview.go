// Package linkpreview reads the preview card of a linked page (FR-8.8; docs/decisions.md
// 2026-12-03): it fetches the page and its image only through platform/safehttp, which
// keeps every request on the public internet, and reads nothing of the page but the
// og:title, og:site_name, og:description and og:image of its head, as plain text.
package linkpreview

import (
	"bytes"
	"context"
	"errors"
	"mime"
	"net/url"
	"strings"
	"unicode"

	"golang.org/x/net/html"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/safehttp"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/social/domain"
)

// Limits of a preview.
const (
	// MaxPageBytes is the most of a page read; MaxImageBytes of its image.
	MaxPageBytes  = 1 << 20
	MaxImageBytes = 5 << 20
	// The longest title, site name and description kept, in characters.
	MaxTitle       = 300
	MaxSiteName    = 100
	MaxDescription = 500
	// maxTokens bounds how much of a page's head is read.
	maxTokens = 20000
)

// Errors of reading a page.
var (
	ErrNoCard  = errors.New("linkpreview: the page has no og:title")
	ErrCharset = errors.New("linkpreview: the page is not UTF-8")
)

// Fetcher implements the social domain's PreviewFetcher.
type Fetcher struct {
	client *safehttp.Client
}

var _ domain.PreviewFetcher = (*Fetcher)(nil)

// New returns a Fetcher on the safe client.
func New(client *safehttp.Client) *Fetcher {
	return &Fetcher{client: client}
}

// Page fetches an HTML page and reads its card.
func (f *Fetcher) Page(ctx context.Context, rawURL string) (domain.PreviewCard, error) {
	res, err := f.client.Fetch(ctx, rawURL, "text/html,application/xhtml+xml;q=0.9",
		func(m string) bool { return m == "text/html" || m == "application/xhtml+xml" }, MaxPageBytes)
	if err != nil {
		return domain.PreviewCard{}, err
	}
	return Parse(res.Body, res.Charset, res.URL)
}

// Image fetches a JPEG, PNG, GIF or WebP image; its content is checked again by the media
// module, which encodes it anew.
func (f *Fetcher) Image(ctx context.Context, rawURL string) ([]byte, error) {
	res, err := f.client.Fetch(ctx, rawURL, "image/webp,image/png,image/jpeg,image/gif;q=0.9",
		func(m string) bool {
			return m == "image/jpeg" || m == "image/png" || m == "image/gif" || m == "image/webp"
		}, MaxImageBytes)
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

// Parse reads the card from a page's head. charset is the Content-Type's (lower case, "" when
// none); a page that says it is in another charset than UTF-8, in the header or in a meta
// tag, has no card. The first of each og: tag counts (property or name); og:image is made
// absolute against base and must be http or https. A page without og:title has no card.
func Parse(body []byte, charset string, base *url.URL) (domain.PreviewCard, error) {
	if !utf8Charset(charset) {
		return domain.PreviewCard{}, ErrCharset
	}
	z := html.NewTokenizer(bytes.NewReader(body))
	z.SetMaxBuf(MaxPageBytes)
	tags := map[string]string{}
	for range maxTokens {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		if tt == html.EndTagToken {
			if name, _ := z.TagName(); string(name) == "head" {
				break
			}
			continue
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		name, hasAttr := z.TagName()
		if string(name) == "body" {
			break
		}
		if string(name) != "meta" || !hasAttr {
			continue
		}
		attrs := map[string]string{}
		for more := true; more; {
			var k, v []byte
			k, v, more = z.TagAttr()
			if _, seen := attrs[string(k)]; !seen {
				attrs[string(k)] = string(v)
			}
		}
		if cs, ok := attrs["charset"]; ok && !utf8Charset(strings.ToLower(strings.TrimSpace(cs))) {
			return domain.PreviewCard{}, ErrCharset
		}
		if strings.EqualFold(attrs["http-equiv"], "content-type") {
			if _, params, err := mime.ParseMediaType(attrs["content"]); err == nil && !utf8Charset(strings.ToLower(params["charset"])) {
				return domain.PreviewCard{}, ErrCharset
			}
		}
		key := strings.ToLower(strings.TrimSpace(attrs["property"]))
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(attrs["name"]))
		}
		switch key {
		case "og:title", "og:site_name", "og:description", "og:image":
			if _, seen := tags[key]; !seen {
				tags[key] = attrs["content"]
			}
		}
	}
	card := domain.PreviewCard{Title: plain(tags["og:title"], MaxTitle)}
	if card.Title == "" {
		return domain.PreviewCard{}, ErrNoCard
	}
	if s := plain(tags["og:site_name"], MaxSiteName); s != "" {
		card.SiteName = &s
	}
	if s := plain(tags["og:description"], MaxDescription); s != "" {
		card.Description = &s
	}
	card.ImageURL = imageURL(tags["og:image"], base)
	return card, nil
}

func utf8Charset(cs string) bool {
	return cs == "" || cs == "utf-8" || cs == "utf8" || cs == "us-ascii"
}

// plain makes a tag's text plain (NFR-8.2): valid UTF-8, without control or format
// characters (bidi overrides among them), every run of white space one space, trimmed, at
// most max characters. HTML entities were decoded by the tokenizer; nothing is HTML now.
func plain(s string, maxLen int) string {
	s = strings.ToValidUTF8(s, "�")
	var b strings.Builder
	space := false
	n := 0
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		case unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r):
			continue
		}
		if space {
			if n+1 >= maxLen {
				break
			}
			b.WriteByte(' ')
			n++
			space = false
		}
		if n >= maxLen {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

// imageURL resolves og:image against the page's address; "" unless http or https, without a
// user or password, within safehttp.MaxURLLength.
func imageURL(ref string, base *url.URL) string {
	ref = strings.TrimSpace(ref)
	if ref == "" || base == nil {
		return ""
	}
	u, err := base.Parse(ref)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Host == "" {
		return ""
	}
	out := u.String()
	if len(out) > safehttp.MaxURLLength {
		return ""
	}
	return out
}
