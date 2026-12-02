package safehttp

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAddrAllowed(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "127.1.2.3", "10.0.0.1", "172.16.0.1", "172.31.255.255", "192.168.1.1",
		"169.254.169.254", "169.254.0.1", "100.64.0.1", "0.0.0.0", "0.1.2.3", "255.255.255.255",
		"224.0.0.1", "192.0.2.1", "198.18.0.1", "240.0.0.1",
		"::1", "::", "fe80::1", "fc00::1", "fd00:ec2::254", "ff02::1", "2001:db8::1", "2001::1",
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:169.254.169.254",
		"64:ff9b::a00:1", "64:ff9b::7f00:1", "64:ff9b:1::808:808", "2002:a00:1::", "2002:7f00:1::",
		"fe80::1%eth0",
	}
	for _, s := range blocked {
		if AddrAllowed(netip.MustParseAddr(s)) {
			t.Errorf("%s is allowed", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "93.184.216.34", "::ffff:8.8.8.8", "2606:4700:4700::1111", "64:ff9b::808:808", "2002:808:808::"} {
		if !AddrAllowed(netip.MustParseAddr(s)) {
			t.Errorf("%s is refused", s)
		}
	}
	if AddrAllowed(netip.Addr{}) {
		t.Error("the zero address is allowed")
	}
}

// fakeResolver answers from a map; each lookup returns the next answer for a name, so a
// test can resolve a name differently the second time (DNS rebinding).
type fakeResolver struct {
	mu      sync.Mutex
	answers map[string][][]netip.Addr
	calls   map[string]int
}

func (r *fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.calls == nil {
		r.calls = map[string]int{}
	}
	as := r.answers[host]
	if len(as) == 0 {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	i := min(r.calls[host], len(as)-1)
	r.calls[host]++
	return as[i], nil
}

func addrs(ss ...string) []netip.Addr {
	out := make([]netip.Addr, len(ss))
	for i, s := range ss {
		out[i] = netip.MustParseAddr(s)
	}
	return out
}

// testClient sends every checked connection to srv and records the addresses it was given.
func testClient(t *testing.T, srv *httptest.Server, r *fakeResolver) (*Client, *[]string) {
	t.Helper()
	c := New(Options{Timeout: time.Second})
	c.resolver = r
	var dialed []string
	var mu sync.Mutex
	c.connect = func(ctx context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		dialed = append(dialed, addr)
		mu.Unlock()
		if srv == nil {
			return nil, errors.New("no server")
		}
		var d net.Dialer
		return d.DialContext(ctx, network, srv.Listener.Addr().String())
	}
	return c, &dialed
}

func isHTML(m string) bool { return m == "text/html" }

func fetch(c *Client, u string) (*Response, error) {
	return c.Fetch(context.Background(), u, "text/html", isHTML, 1<<20)
}

func TestFetchRefusesBadURLsAndAddresses(t *testing.T) {
	r := &fakeResolver{answers: map[string][][]netip.Addr{
		"localhost":        {addrs("127.0.0.1", "::1")},
		"internal.example": {addrs("10.0.0.7")},
		"mixed.example":    {addrs("93.184.216.34", "192.168.0.10")},
		"metadata.example": {addrs("169.254.169.254")},
		"v6local.example":  {addrs("::1")},
		"mapped.example":   {addrs("::ffff:127.0.0.1")},
		"nat64.example":    {addrs("64:ff9b::a9fe:a9fe")}, // 169.254.169.254
	}}
	c, dialed := testClient(t, nil, r)
	tests := map[string]error{
		"ftp://example.com/":          ErrInvalidURL,
		"file:///etc/passwd":          ErrInvalidURL,
		"javascript:alert(1)":         ErrInvalidURL,
		"http://user:pw@example.com/": ErrInvalidURL,
		"http:///path":                ErrInvalidURL,
		"http://example.com/" + strings.Repeat("a", MaxURLLength): ErrInvalidURL,
		"http://example.com:8080/":                                ErrBlocked,
		"https://example.com:22/":                                 ErrBlocked,
		"http://127.0.0.1/":                                       ErrBlocked,
		"http://10.0.0.1/":                                        ErrBlocked,
		"http://169.254.169.254/latest/meta-data":                 ErrBlocked,
		"http://[::1]/":                                           ErrBlocked,
		"http://[::ffff:7f00:1]/":                                 ErrBlocked,
		"http://0.0.0.0/":                                         ErrBlocked,
		"http://localhost/":                                       ErrBlocked,
		"http://internal.example/":                                ErrBlocked,
		"http://mixed.example/":                                   ErrBlocked,
		"http://metadata.example/":                                ErrBlocked,
		"http://v6local.example/":                                 ErrBlocked,
		"http://mapped.example/":                                  ErrBlocked,
		"http://nat64.example/":                                   ErrBlocked,
	}
	for u, want := range tests {
		if _, err := fetch(c, u); !errors.Is(err, want) {
			t.Errorf("%.60s: %v, want %v", u, err, want)
		}
	}
	if len(*dialed) != 0 {
		t.Errorf("connections were made: %v", *dialed)
	}
}

// The dialer's own check refuses a private address even if one got past the lookup.
func TestControlRefusesPrivateAddresses(t *testing.T) {
	c := New(Options{})
	for _, a := range []string{"127.0.0.1:80", "[::1]:443", "10.1.2.3:80", "169.254.169.254:80", "8.8.8.8:8080"} {
		if err := c.control("tcp", a, nil); !errors.Is(err, ErrBlocked) {
			t.Errorf("%s: %v", a, err)
		}
	}
	if err := c.control("tcp", "8.8.8.8:443", nil); err != nil {
		t.Errorf("public: %v", err)
	}
}

// DNS rebinding: the name is resolved once per connection and the connection goes to the
// address that was checked, whatever the name resolves to afterwards.
func TestFetchDNSRebinding(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html>ok</html>"))
	}))
	defer srv.Close()
	r := &fakeResolver{answers: map[string][][]netip.Addr{
		"rebind.example": {addrs("93.184.216.34"), addrs("127.0.0.1")},
	}}
	c, dialed := testClient(t, srv, r)
	res, err := fetch(c, "http://rebind.example/")
	if err != nil || string(res.Body) != "<html>ok</html>" || res.Charset != "utf-8" {
		t.Fatalf("first fetch: %v", err)
	}
	if len(*dialed) != 1 || (*dialed)[0] != "93.184.216.34:80" {
		t.Errorf("dialed %v, want the checked address", *dialed)
	}
	// The second lookup answers with loopback: refused before any connection.
	if _, err := fetch(c, "http://rebind.example/"); !errors.Is(err, ErrBlocked) {
		t.Errorf("rebound: %v", err)
	}
	if len(*dialed) != 1 {
		t.Errorf("a connection followed the rebound name: %v", *dialed)
	}
}

func TestFetchRedirects(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/to-private", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://10.0.0.1/admin", http.StatusFound)
	})
	mux.HandleFunc("/to-metadata-name", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://metadata.example/", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/to-port", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://public.example:6379/", http.StatusFound)
	})
	mux.HandleFunc("/to-file", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "file:///etc/passwd", http.StatusFound)
	})
	mux.HandleFunc("/hop/", func(w http.ResponseWriter, r *http.Request) {
		n := len(strings.TrimPrefix(r.URL.Path, "/hop/"))
		if n == 0 {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("end"))
			return
		}
		http.Redirect(w, r, "/hop/"+strings.Repeat("x", n-1), http.StatusFound) //nolint:gosec // a test server redirecting to itself
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	r := &fakeResolver{answers: map[string][][]netip.Addr{
		"public.example":   {addrs("93.184.216.34")},
		"metadata.example": {addrs("169.254.169.254")},
	}}
	c, dialed := testClient(t, srv, r)
	for path, want := range map[string]error{
		"/to-private": ErrBlocked, "/to-metadata-name": ErrBlocked, "/to-port": ErrBlocked,
		"/to-file": ErrInvalidURL, "/hop/xxxx": ErrTooManyRedirects,
	} {
		*dialed = nil
		if _, err := fetch(c, "http://public.example"+path); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", path, err, want)
		}
		for _, d := range *dialed {
			if d != "93.184.216.34:80" {
				t.Errorf("%s dialed %s", path, d)
			}
		}
	}
	if res, err := fetch(c, "http://public.example/hop/xxx"); err != nil || string(res.Body) != "end" || res.URL.Path != "/hop/" {
		t.Errorf("3 redirects: %v", err)
	}
}

func TestFetchLimits(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/big", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(bytes.Repeat([]byte("a"), 1<<20+1))
	})
	mux.HandleFunc("/exact", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(bytes.Repeat([]byte("a"), 1<<20))
	})
	mux.HandleFunc("/gzip-bomb", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		_, _ = gz.Write(make([]byte, 8<<20)) // 8 MB of zeros, a few KB on the wire
		_ = gz.Close()
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.(http.Flusher).Flush()
		time.Sleep(1500 * time.Millisecond)
	})
	mux.HandleFunc("/image", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("\x89PNG"))
	})
	mux.HandleFunc("/missing", http.NotFound)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	r := &fakeResolver{answers: map[string][][]netip.Addr{"public.example": {addrs("93.184.216.34")}}}
	c, _ := testClient(t, srv, r)
	for path, want := range map[string]error{
		"/big": ErrTooLarge, "/gzip-bomb": ErrTooLarge, "/image": ErrContentType, "/missing": ErrStatus,
	} {
		if _, err := fetch(c, "http://public.example"+path); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", path, err, want)
		}
	}
	if res, err := fetch(c, "http://public.example/exact"); err != nil || len(res.Body) != 1<<20 {
		t.Errorf("exactly 1 MB: %v", err)
	}
	start := time.Now()
	if _, err := fetch(c, "http://public.example/slow"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("slow: %v", err)
	}
	if d := time.Since(start); d > 1400*time.Millisecond {
		t.Errorf("the 1 s limit took %v", d)
	}
}
