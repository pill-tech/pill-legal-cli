package httpx

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// testClient points every allowlisted host at srv.
func testClient(t *testing.T, srv *httptest.Server, p Policy) *Client {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	addr := srv.Listener.Addr().String()
	if p.MinInterval == 0 {
		p.MinInterval = time.Millisecond
	}
	return New(p, Options{
		StateDir: t.TempDir(),
		RootCAs:  pool,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		},
	})
}

func newTLS(t *testing.T, h http.HandlerFunc) *httptest.Server {
	srv := httptest.NewUnstartedServer(h)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	// httptest certs are valid for example.com; allowlisted hosts in tests use it.
	return srv
}

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func TestCheckURL(t *testing.T) {
	c := New(Policy{Hosts: []string{"api.gleif.org"}}, Options{})
	cases := map[string]bool{
		"https://api.gleif.org/api/v1/x":   true,
		"https://API.GLEIF.ORG/x":          true,
		"https://api.gleif.org:443/x":      true,
		"http://api.gleif.org/x":           false,
		"https://api.gleif.org:8443/x":     false,
		"https://evil.org/x":               false,
		"https://api.gleif.org.evil.org/x": false,
		"https://user:pw@api.gleif.org/x":  false,
		"https://127.0.0.1/x":              false,
		"https://169.254.169.254/latest":   false,
		"file:///etc/passwd":               false,
		"https://xapi.gleif.org/":          false,
		"https://api.gleif.org@evil.org/":  false,
	}
	for raw, ok := range cases {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := c.CheckURL(u) == nil; got != ok {
			t.Errorf("CheckURL(%q) ok=%v want %v", raw, got, ok)
		}
	}
}

func TestBlockedIP(t *testing.T) {
	blocked := []string{"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1",
		"0.0.0.0", "::1", "fe80::1", "fc00::1", "fd00:ec2::254", "::ffff:127.0.0.1", "224.0.0.1", "198.18.0.1"}
	for _, s := range blocked {
		if !BlockedIP(net.ParseIP(s)) {
			t.Errorf("%s should be blocked", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111", "151.101.1.69"} {
		if BlockedIP(net.ParseIP(s)) {
			t.Errorf("%s should be allowed", s)
		}
	}
}

func TestDialControlRefusesPrivate(t *testing.T) {
	if err := dialControl("tcp", "127.0.0.1:443", nil); code(err) != "policy" {
		t.Fatalf("loopback dial not refused: %v", err)
	}
	if err := dialControl("tcp", "169.254.169.254:443", nil); code(err) != "policy" {
		t.Fatalf("metadata dial not refused: %v", err)
	}
	if err := dialControl("tcp", "93.184.215.14:443", nil); err != nil {
		t.Fatalf("public dial refused: %v", err)
	}
}

func TestRealDialerRefusesLoopback(t *testing.T) {
	// No DialContext override: the production dialer must refuse 127.0.0.1
	// even if DNS answered with it. "localhost" resolves to loopback.
	c := New(Policy{Hosts: []string{"localhost"}, MinInterval: time.Millisecond}, Options{})
	_, err := c.Get(context.Background(), "https://localhost/", nil)
	if code(err) != "policy" {
		t.Fatalf("expected policy refusal dialing loopback, got %v", err)
	}
}

func TestRedirects(t *testing.T) {
	var hits int32
	srv := newTLS(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		switch r.URL.Path {
		case "/cross":
			http.Redirect(w, r, "https://evil.example/x", http.StatusFound)
		case "/plain":
			http.Redirect(w, r, "http://example.com/x", http.StatusFound)
		case "/meta":
			http.Redirect(w, r, "https://169.254.169.254/latest/meta-data", http.StatusFound)
		case "/same":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/ok":
			w.Write([]byte("fine"))
		}
	})
	c := testClient(t, srv, Policy{Hosts: []string{"example.com"}})
	ctx := context.Background()
	for _, p := range []string{"/cross", "/plain", "/meta", "/loop"} {
		if _, err := c.Get(ctx, "https://example.com"+p, nil); code(err) != "policy" {
			t.Errorf("%s: expected policy error, got %v", p, err)
		}
	}
	res, err := c.Get(ctx, "https://example.com/same", nil)
	if err != nil || string(res.Body) != "fine" {
		t.Fatalf("same-host redirect: %v %q", err, res)
	}
}

func TestPostAllowlist(t *testing.T) {
	srv := newTLS(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.Write([]byte(`{"ok":true}`))
		}
	})
	c := testClient(t, srv, Policy{Hosts: []string{"example.com"}, PostURLs: []string{"https://example.com/lawmcp"}})
	ctx := context.Background()
	if _, err := c.Post(ctx, "https://example.com/lawmcp", []byte("{}"), nil); err != nil {
		t.Fatalf("allowed POST failed: %v", err)
	}
	for _, u := range []string{"https://example.com/other", "https://example.com/lawmcp?x=1", "https://example.com/lawmcp/", "http://example.com/lawmcp"} {
		if _, err := c.Post(ctx, u, []byte("{}"), nil); code(err) != "policy" {
			t.Errorf("POST %s should be refused, got %v", u, err)
		}
	}
	g := testClient(t, srv, Policy{Hosts: []string{"example.com"}})
	if _, err := g.Post(ctx, "https://example.com/lawmcp", nil, nil); code(err) != "policy" {
		t.Errorf("POST without allowlist should be refused")
	}
}

func TestStatusHandling(t *testing.T) {
	srv := newTLS(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/202":
			w.WriteHeader(http.StatusAccepted)
		case "/429":
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
		case "/403":
			w.WriteHeader(http.StatusForbidden)
		case "/challenge":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte("<html><head><title>Just a moment...</title></head></html>"))
		case "/404":
			http.NotFound(w, r)
		}
	})
	c := testClient(t, srv, Policy{Hosts: []string{"example.com"}, MaxWait: time.Second})
	ctx := context.Background()
	if _, err := c.Get(ctx, "https://example.com/202", nil); code(err) != "http_status" {
		t.Errorf("empty 202: %v", err)
	}
	_, err := c.Get(ctx, "https://example.com/429", nil)
	var he *Error
	if !errors.As(err, &he) || he.Code != "rate_limited" || he.RetryAfter != 7*time.Second {
		t.Errorf("429: %v", err)
	}
	// Retry-After is honored: the next call to the origin refuses rather than
	// waiting past MaxWait.
	if _, err := c.Get(ctx, "https://example.com/404", nil); code(err) != "rate_limited" {
		t.Errorf("Retry-After not honored: %v", err)
	}
	c2 := testClient(t, srv, Policy{Hosts: []string{"example.com"}})
	if _, err := c2.Get(ctx, "https://example.com/403", nil); code(err) != "http_status" {
		t.Errorf("403: %v", err)
	}
	if _, err := c2.Get(ctx, "https://example.com/challenge", nil); code(err) != "challenge" {
		t.Errorf("challenge: %v", err)
	}
	if _, err := c2.Get(ctx, "https://example.com/404", nil); code(err) != "http_status" {
		t.Errorf("404: %v", err)
	}
}

func TestGzipBombGuard(t *testing.T) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.Write(bytes.Repeat([]byte{0}, 50<<20))
	zw.Close()
	bomb := buf.Bytes()
	srv := newTLS(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(bomb)
	})
	c := testClient(t, srv, Policy{Hosts: []string{"example.com"}})
	if _, err := c.Get(context.Background(), "https://example.com/", nil); code(err) != "too_large" {
		t.Fatalf("gzip bomb not refused: %v", err)
	}
	// A normal gzip body decodes.
	var ok bytes.Buffer
	zw = gzip.NewWriter(&ok)
	zw.Write([]byte(strings.Repeat("statute ", 100)))
	zw.Close()
	if b, err := Gunzip(ok.Bytes()); err != nil || !strings.HasPrefix(string(b), "statute") {
		t.Fatalf("gunzip: %v", err)
	}
}

func TestBodyCap(t *testing.T) {
	if _, err := readCapped(strings.NewReader(strings.Repeat("x", 11)), 10); code(err) != "too_large" {
		t.Fatalf("cap not enforced: %v", err)
	}
	if b, err := readCapped(strings.NewReader("0123456789"), 10); err != nil || len(b) != 10 {
		t.Fatalf("exact cap: %v", err)
	}
}

func TestRateLimitSpacing(t *testing.T) {
	srv := newTLS(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("x")) })
	c := testClient(t, srv, Policy{Hosts: []string{"example.com"}, MinInterval: 150 * time.Millisecond})
	ctx := context.Background()
	start := time.Now()
	for i := 0; i < 3; i++ {
		if _, err := c.Get(ctx, "https://example.com/", nil); err != nil {
			t.Fatal(err)
		}
	}
	if el := time.Since(start); el < 300*time.Millisecond {
		t.Fatalf("3 requests took %v; spacing not enforced", el)
	}
}

func TestRateLimitAcrossProcesses(t *testing.T) {
	dir := t.TempDir()
	a := newLimiter(dir, 200*time.Millisecond, time.Minute, ctxSleep)
	b := newLimiter(dir, 200*time.Millisecond, time.Minute, ctxSleep)
	rel, err := a.acquire(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	rel(0)
	start := time.Now()
	rel, err = b.acquire(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	rel(0)
	if time.Since(start) < 150*time.Millisecond {
		t.Fatal("second limiter sharing state dir did not wait")
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if d := parseRetryAfter("12", now); d != 12*time.Second {
		t.Fatal(d)
	}
	if d := parseRetryAfter(now.Add(30*time.Second).Format(http.TimeFormat), now); d != 30*time.Second {
		t.Fatal(d)
	}
	if d := parseRetryAfter("soon", now); d != 0 {
		t.Fatal(d)
	}
}
