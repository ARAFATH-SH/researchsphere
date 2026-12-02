// Package safehttp fetches web pages and images a user named (link previews, FR-8.8) without
// letting the address reach anything but the public internet (docs/decisions.md,
// 2026-12-03): only http and https on their usual ports, every address a name resolves to
// checked before any connection, the connection made to the address that was checked (so a
// name that resolves differently a moment later, DNS rebinding, changes nothing) and checked
// again by the dialer, at most 3 redirects, each checked the same way, no proxy, no cookies,
// a time limit for the whole fetch and a size limit on what is read. Standard library only.
package safehttp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Errors of a fetch. Each wraps the cause; callers need only say that there is no result.
var (
	ErrInvalidURL       = errors.New("safehttp: the address is not an http or https URL this client may fetch")
	ErrBlocked          = errors.New("safehttp: the address is not on the public internet")
	ErrTooManyRedirects = errors.New("safehttp: too many redirects")
	ErrStatus           = errors.New("safehttp: the answer is not 200 OK")
	ErrContentType      = errors.New("safehttp: the answer is not of an accepted type")
	ErrTooLarge         = errors.New("safehttp: the answer is over the size limit")
)

// Defaults of the link preview fetch.
const (
	DefaultTimeout      = 5 * time.Second
	DefaultMaxRedirects = 3
	// MaxURLLength is the longest address fetched.
	MaxURLLength = 2048
)

// Resolver looks a host name up (net.Resolver satisfies it).
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Options configure a Client. Zero values take the defaults.
type Options struct {
	Timeout      time.Duration // the whole fetch, the body included
	MaxRedirects int
	UserAgent    string
}

// Client fetches with the rules of the package. It is safe for concurrent use.
type Client struct {
	timeout      time.Duration
	maxRedirects int
	userAgent    string
	http         *http.Client

	// Set only by this package's tests: the resolver, the address and port rules and the
	// address a checked connection goes to.
	resolver  Resolver
	allow     func(netip.Addr) bool
	allowPort func(int) bool
	connect   func(ctx context.Context, network, addr string) (net.Conn, error)
}

// New returns a Client.
func New(o Options) *Client {
	c := &Client{
		timeout: o.Timeout, maxRedirects: o.MaxRedirects, userAgent: o.UserAgent,
		resolver: net.DefaultResolver, allow: AddrAllowed,
		allowPort: func(p int) bool { return p == 80 || p == 443 },
	}
	if c.timeout <= 0 {
		c.timeout = DefaultTimeout
	}
	if c.maxRedirects <= 0 {
		c.maxRedirects = DefaultMaxRedirects
	}
	if c.userAgent == "" {
		c.userAgent = "ResearchSphere-LinkPreview/1.0"
	}
	dialer := &net.Dialer{Timeout: c.timeout, Control: c.control}
	c.connect = dialer.DialContext
	transport := &http.Transport{
		Proxy:                  nil, // never through a proxy: the address check must be the last word
		DialContext:            c.dial,
		ForceAttemptHTTP2:      true,
		TLSHandshakeTimeout:    c.timeout,
		ResponseHeaderTimeout:  c.timeout,
		MaxResponseHeaderBytes: 64 << 10,
		DisableKeepAlives:      true,
	}
	c.http = &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > c.maxRedirects {
				return ErrTooManyRedirects
			}
			return c.checkURL(req.URL)
		},
		// No Jar: no cookies are kept or sent.
	}
	return c
}

// Response is a fetched answer.
type Response struct {
	URL         *url.URL // after redirects
	ContentType string   // the media type, lower case, without parameters
	Charset     string   // the charset parameter, lower case, "" when none
	Body        []byte
}

// Fetch GETs rawURL. accept is given the answer's media type and says whether to read it;
// at most maxBytes of the body are read (after any decompression), else ErrTooLarge.
func (c *Client) Fetch(ctx context.Context, rawURL string, acceptHeader string, accept func(mediaType string) bool, maxBytes int64) (*Response, error) {
	u, err := ParseURL(rawURL)
	if err != nil {
		return nil, err
	}
	if err := c.checkURL(u); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURL, err) //nolint:errorlint // the kind is the point
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", acceptHeader)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err // wraps ErrBlocked, ErrInvalidURL or ErrTooManyRedirects when those were the cause
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: %d", ErrStatus, res.StatusCode)
	}
	mediaType, params, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	mediaType = strings.ToLower(mediaType)
	if !accept(mediaType) {
		return nil, fmt.Errorf("%w: %q", ErrContentType, mediaType)
	}
	if res.ContentLength > maxBytes {
		return nil, ErrTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("safehttp: read: %w", err)
	}
	if int64(len(body)) > maxBytes {
		return nil, ErrTooLarge
	}
	return &Response{URL: res.Request.URL, ContentType: mediaType, Charset: strings.ToLower(params["charset"]), Body: body}, nil
}

// ParseURL reads an absolute http or https URL of at most MaxURLLength characters with a host
// and without a user name or password; anything else is ErrInvalidURL.
func ParseURL(raw string) (*url.URL, error) {
	if len(raw) > MaxURLLength {
		return nil, ErrInvalidURL
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, ErrInvalidURL
	}
	return u, nil
}

// checkURL applies the URL rules to the first address and to every redirect.
func (c *Client) checkURL(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return ErrInvalidURL
	}
	if u.User != nil || u.Hostname() == "" || len(u.String()) > MaxURLLength {
		return ErrInvalidURL
	}
	port := 80
	if u.Scheme == "https" {
		port = 443
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			return ErrInvalidURL
		}
		port = n
	}
	if !c.allowPort(port) {
		return fmt.Errorf("%w: port %d", ErrBlocked, port)
	}
	return nil
}

// dial resolves the host once, refuses it when any of its addresses is not allowed, and
// connects to the checked addresses only.
func (c *Client) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, ErrInvalidURL
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 || !c.allowPort(port) {
		return nil, fmt.Errorf("%w: port %s", ErrBlocked, portText)
	}
	var addrs []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{ip}
	} else {
		if addrs, err = c.resolver.LookupNetIP(ctx, "ip", host); err != nil {
			return nil, fmt.Errorf("safehttp: resolve: %w", err)
		}
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("%w: %s has no address", ErrBlocked, host)
	}
	for _, a := range addrs {
		if !c.allow(a.Unmap()) {
			return nil, fmt.Errorf("%w: %s", ErrBlocked, host)
		}
	}
	var last error
	for _, a := range addrs {
		conn, err := c.connect(ctx, network, netip.AddrPortFrom(a.Unmap(), uint16(port)).String()) //nolint:gosec // 1 to 65535, checked above
		if err == nil {
			return conn, nil
		}
		last = err
	}
	return nil, last
}

// control checks the address the socket is about to connect to, once more.
func (c *Client) control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !c.allow(ap.Addr().Unmap()) || !c.allowPort(int(ap.Port())) {
		return fmt.Errorf("%w: %s", ErrBlocked, address)
	}
	return nil
}
