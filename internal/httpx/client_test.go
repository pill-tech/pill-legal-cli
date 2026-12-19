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
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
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

func TestStaleLockFromKilledHolderRecovers(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "example.com.lock")
	// A SIGKILLed holder left its lock behind 11s ago.
	if err := os.WriteFile(lock, []byte("999999:deadbeef\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-11 * time.Second)
	os.Chtimes(lock, old, old)
	l := newLimiter(dir, time.Millisecond, time.Minute, ctxSleep)
	start := time.Now()
	rel, err := l.acquire(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	rel(0)
	if el := time.Since(start); el > 2*time.Second {
		t.Fatalf("stale lock delayed acquire by %v", el)
	}
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Fatal("lock not released after use")
	}
}

func TestFreshForeignLockWaitsThenBreaksWithinStaleWindow(t *testing.T) {
	saved := staleLock
	staleLock = 300 * time.Millisecond
	defer func() { staleLock = saved }()
	dir := t.TempDir()
	lock := filepath.Join(dir, "example.com.lock")
	os.WriteFile(lock, []byte("1:live\n"), 0o600)
	l := newLimiter(dir, time.Millisecond, time.Minute, ctxSleep)
	start := time.Now()
	rel, err := l.acquire(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	rel(0)
	el := time.Since(start)
	if el < 250*time.Millisecond || el > 3*time.Second {
		t.Fatalf("expected to wait about staleLock, waited %v", el)
	}
}

func TestUnlockNeverRemovesAnotherHoldersLock(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "example.com.lock")
	ours := []byte("1:ours\n")
	os.WriteFile(lock, []byte("2:theirs\n"), 0o600)
	removeIfOwned(lock, ours)
	if b, err := os.ReadFile(lock); err != nil || string(b) != "2:theirs\n" {
		t.Fatalf("foreign lock removed or changed: %q %v", b, err)
	}
	os.WriteFile(lock, ours, 0o600)
	removeIfOwned(lock, ours)
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Fatal("own lock not removed")
	}
}

func TestLockNotHeldAcrossSleepOrRequest(t *testing.T) {
	dir := t.TempDir()
	l := newLimiter(dir, 400*time.Millisecond, time.Minute, ctxSleep)
	rel, err := l.acquire(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	// While the "request" is in flight the cross-process lock must be free.
	if _, err := os.Stat(filepath.Join(dir, "example.com.lock")); !os.IsNotExist(err) {
		t.Fatal("lock file held during request")
	}
	rel(0)
	// A second process reserves the following slot without waiting on a lock.
	other := newLimiter(dir, 400*time.Millisecond, time.Minute, ctxSleep)
	slot, err := other.reserve(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(slot); d < 250*time.Millisecond || d > 500*time.Millisecond {
		t.Fatalf("second reservation should be one interval out, got %v", d)
	}
}

func TestNAT64(t *testing.T) {
	for s, blocked := range map[string]bool{
		"64:ff9b::93.184.216.34":   false,
		"64:ff9b::127.0.0.1":       true,
		"64:ff9b::169.254.169.254": true,
		"64:ff9b::10.0.0.1":        true,
		"64:ff9b:1::93.184.216.34": true,
	} {
		if got := BlockedIP(net.ParseIP(s)); got != blocked {
			t.Errorf("%s blocked=%v want %v", s, got, blocked)
		}
	}
}

func TestRetryAfterClampAndQuota(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Duration{
		"99999999999999999999999": MaxRetryAfter,
		"9223372036854775807":     MaxRetryAfter,
		"7200":                    MaxRetryAfter,
		"-5":                      0,
		now.Add(48 * time.Hour).Format(http.TimeFormat): MaxRetryAfter,
	} {
		if got := parseRetryAfter(v, now); got != want {
			t.Errorf("Retry-After %q -> %v want %v", v, got, want)
		}
	}
	h := http.Header{}
	h.Set("X-RateLimit-Remaining", "0")
	h.Set("X-RateLimit-Reset", strconv.FormatInt(now.Add(15*time.Minute).Unix(), 10))
	if d, q := cooldown(403, h, now); !q || d != 15*time.Minute {
		t.Fatalf("github quota: %v %v", d, q)
	}
	h.Set("X-RateLimit-Reset", "99999999999")
	if d, _ := cooldown(403, h, now); d != MaxRetryAfter {
		t.Fatalf("reset not clamped: %v", d)
	}
	if _, q := cooldown(200, h, now); q {
		t.Fatal("200 treated as quota exhaustion")
	}
}

func TestGitHubQuotaIsRateLimitedAndPersisted(t *testing.T) {
	srv := newTLS(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(10*time.Minute).Unix(), 10))
		w.WriteHeader(http.StatusForbidden)
	})
	c := testClient(t, srv, Policy{Hosts: []string{"example.com"}, MaxWait: time.Second})
	_, err := c.Get(context.Background(), "https://example.com/x", nil)
	var he *Error
	if !errors.As(err, &he) || he.Code != "rate_limited" || he.RetryAfter < 9*time.Minute {
		t.Fatalf("quota 403: %v", err)
	}
	if _, err := c.Get(context.Background(), "https://example.com/x", nil); code(err) != "rate_limited" || !strings.Contains(err.Error(), "cooling down") {
		t.Fatalf("reset not persisted into NotBefore: %v", err)
	}
}

func TestPOSTNeverFollowsRedirect(t *testing.T) {
	srv := newTLS(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/lawmcp" {
			http.Redirect(w, r, "/elsewhere", http.StatusSeeOther)
			return
		}
		w.Write([]byte("followed"))
	})
	c := testClient(t, srv, Policy{Hosts: []string{"example.com"}, PostURLs: []string{"https://example.com/lawmcp"}})
	if _, err := c.Post(context.Background(), "https://example.com/lawmcp", []byte("{}"), nil); code(err) != "policy" {
		t.Fatalf("303 after POST followed: %v", err)
	}
}

func TestGETRetriesOnceAfterConnectionReset(t *testing.T) {
	var hits int32
	srv := newTLS(t, func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&hits, 1)
		if r.URL.Path == "/always" || n == 1 {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		w.Write([]byte("ok"))
	})
	c := testClient(t, srv, Policy{Hosts: []string{"example.com"}})
	res, err := c.Get(context.Background(), "https://example.com/flaky", nil)
	if err != nil || string(res.Body) != "ok" || atomic.LoadInt32(&hits) != 2 {
		t.Fatalf("retry: %v hits=%d", err, hits)
	}
	// A fresh client (no reused keep-alive connection, so net/http adds no
	// retry of its own) must make exactly two attempts.
	fresh := testClient(t, srv, Policy{Hosts: []string{"example.com"}})
	atomic.StoreInt32(&hits, 10)
	if _, err := fresh.Get(context.Background(), "https://example.com/always", nil); code(err) != "network" || atomic.LoadInt32(&hits) != 12 {
		t.Fatalf("must retry exactly once: %v hits=%d", err, hits)
	}
	post := testClient(t, srv, Policy{Hosts: []string{"example.com"}, PostURLs: []string{"https://example.com/always"}})
	if _, err := post.Post(context.Background(), "https://example.com/always", []byte("{}"), nil); code(err) != "network" || atomic.LoadInt32(&hits) != 13 {
		t.Fatalf("POST must not retry: %v hits=%d", err, hits)
	}
}

func TestRetryDialsIPv4Only(t *testing.T) {
	var networks []string
	var mu sync.Mutex
	srv := newTLS(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Attempt") == "" {
			w.Write([]byte("ok"))
		}
	})
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	addr := srv.Listener.Addr().String()
	first := true
	c := New(Policy{Hosts: []string{"example.com"}, MinInterval: time.Millisecond}, Options{
		StateDir: t.TempDir(), RootCAs: pool,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			mu.Lock()
			networks = append(networks, network)
			f := first
			first = false
			mu.Unlock()
			if f {
				return nil, syscall.ECONNRESET
			}
			var d net.Dialer
			return d.DialContext(ctx, "tcp", addr)
		},
	})
	res, err := c.Get(context.Background(), "https://example.com/", nil)
	if err != nil || string(res.Body) != "ok" {
		t.Fatalf("%v", err)
	}
	if len(networks) != 2 || networks[0] != "tcp" || networks[1] != "tcp4" {
		t.Fatalf("dial networks %v", networks)
	}
}
