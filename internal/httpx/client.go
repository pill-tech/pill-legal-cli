// Package httpx is the only network client in pill-legal.
//
// Every request goes through a Client bound to a fixed Policy: an exact
// HTTPS host allowlist, GET-only (plus an explicit per-URL POST allowlist used
// solely by the Korea MCP endpoint), public-IP-only dialing, bounded
// redirects, per-origin rate limiting and hard response size caps.
package httpx

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// MaxCompressedBytes caps bytes read from the wire.
	MaxCompressedBytes = 64 << 20
	// MaxExpandedBytes caps bytes after gzip decoding.
	MaxExpandedBytes = 128 << 20
	// MaxRedirects is the number of same-host redirects followed.
	MaxRedirects = 3
	// MaxExpansionRatio guards gzip bombs (expanded/compressed).
	MaxExpansionRatio = 200
	defaultTimeout    = 120 * time.Second
)

// UserAgent identifies the client to every provider.
var UserAgent = "pill-legal/0.1.0 (+https://github.com/pill-tech/pill-legal-cli)"

// Policy fixes what a Client may talk to.
type Policy struct {
	// Hosts are exact, lower-case host names (no ports, no wildcards).
	Hosts []string
	// PostURLs are exact https URLs (scheme://host/path, no query) that may
	// receive POST. Empty for every provider except Korea MCP.
	PostURLs []string
	// MinInterval is the minimum spacing between request starts per origin.
	// Zero means DefaultInterval.
	MinInterval time.Duration
	// MaxWait bounds how long a call waits for its rate-limit slot.
	MaxWait time.Duration
	// AcceptEmpty202POST lets an allowlisted POST receive an empty 202
	// (JSON-RPC notifications on the Korea MCP endpoint). GET never does.
	AcceptEmpty202POST bool
}

// DefaultInterval is the conservative default spacing per origin.
const DefaultInterval = 5 * time.Second

// Options are construction-time knobs. Production code passes the zero value.
type Options struct {
	// StateDir holds the cross-process rate-limit state. Empty disables the
	// file-backed limiter (the in-process limiter always applies).
	StateDir string
	// RootCAs and DialContext exist only so unit tests can point an allowlisted
	// host name at an httptest TLS server. The CLI never sets them.
	RootCAs     *x509.CertPool
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)
	// Sleep is replaceable in tests.
	Sleep func(context.Context, time.Duration) error
}

// Client is a policy-bound HTTP client.
type Client struct {
	policy Policy
	hosts  map[string]bool
	posts  map[string]bool
	hc     *http.Client
	lim    *limiter
}

// Response is a fully read, size-capped response.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
	URL    string
}

// Error is a structured network/policy failure.
type Error struct {
	Code       string // policy, network, http_status, rate_limited, challenge, too_large
	Message    string
	Status     int
	RetryAfter time.Duration
	URL        string
	retryable  bool // connection reset/closed before any response
}

// ipv4Only marks the retry attempt's context.
type ipv4Only struct{}

// transient reports connection resets and premature closes.
func transient(err error) bool {
	return errors.Is(err, syscall.ECONNRESET) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNABORTED)
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// New builds a Client for a policy.
func New(p Policy, o Options) *Client {
	if p.MinInterval <= 0 {
		p.MinInterval = DefaultInterval
	}
	if p.MaxWait <= 0 {
		p.MaxWait = 3 * time.Minute
	}
	c := &Client{policy: p, hosts: map[string]bool{}, posts: map[string]bool{}}
	for _, h := range p.Hosts {
		c.hosts[strings.ToLower(h)] = true
	}
	for _, u := range p.PostURLs {
		c.posts[u] = true
	}
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: dialControl}
	baseDial := dialer.DialContext
	if o.DialContext != nil {
		baseDial = o.DialContext
	}
	// The single transient-error retry dials IPv4 only: some providers reset
	// IPv6 connections from some networks. Control still checks the address.
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if ctx.Value(ipv4Only{}) != nil && network == "tcp" {
			network = "tcp4"
		}
		return baseDial(ctx, network, addr)
	}
	tr := &http.Transport{
		Proxy:                  nil, // never route through environment proxies
		DialContext:            dial,
		ForceAttemptHTTP2:      true,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: o.RootCAs},
		TLSHandshakeTimeout:    20 * time.Second,
		ResponseHeaderTimeout:  90 * time.Second,
		DisableCompression:     true, // we decode gzip ourselves under caps
		MaxResponseHeaderBytes: 1 << 20,
	}
	c.hc = &http.Client{Transport: tr, Timeout: defaultTimeout, CheckRedirect: c.checkRedirect}
	sleep := o.Sleep
	if sleep == nil {
		sleep = ctxSleep
	}
	c.lim = newLimiter(o.StateDir, p.MinInterval, p.MaxWait, sleep)
	return c
}

// CheckURL validates a URL against the policy.
func (c *Client) CheckURL(u *url.URL) error {
	if u == nil {
		return &Error{Code: "policy", Message: "missing URL"}
	}
	if u.Scheme != "https" {
		return &Error{Code: "policy", Message: "non-HTTPS URL refused", URL: u.Redacted()}
	}
	if u.User != nil {
		return &Error{Code: "policy", Message: "credentials in URL refused"}
	}
	if u.Opaque != "" {
		return &Error{Code: "policy", Message: "opaque URL refused"}
	}
	if p := u.Port(); p != "" && p != "443" {
		return &Error{Code: "policy", Message: "non-default port refused", URL: u.Redacted()}
	}
	h := strings.ToLower(u.Hostname())
	if !c.hosts[h] {
		return &Error{Code: "policy", Message: "host not in allowlist: " + h, URL: u.Redacted()}
	}
	if ip := net.ParseIP(h); ip != nil {
		return &Error{Code: "policy", Message: "IP literal hosts refused"}
	}
	return nil
}

func (c *Client) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > MaxRedirects {
		return &Error{Code: "policy", Message: fmt.Sprintf("more than %d redirects", MaxRedirects)}
	}
	// Check the original method: net/http rewrites a 303 after POST to GET
	// before calling CheckRedirect, and a POST must never follow a redirect.
	if via[0].Method != http.MethodGet || req.Method != http.MethodGet {
		return &Error{Code: "policy", Message: "redirect of non-GET request refused"}
	}
	if err := c.CheckURL(req.URL); err != nil {
		return err
	}
	orig := via[0].URL
	if !strings.EqualFold(req.URL.Hostname(), orig.Hostname()) {
		return &Error{Code: "policy", Message: "cross-host redirect refused: " + req.URL.Hostname(), URL: req.URL.Redacted()}
	}
	return nil
}

// dialControl runs on the actual socket address after DNS resolution, so a
// rebinding answer cannot smuggle a private address past the check.
func dialControl(network, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return &Error{Code: "policy", Message: "unresolved dial address refused"}
	}
	if BlockedIP(ip) {
		return &Error{Code: "policy", Message: "non-public address refused: " + ip.String()}
	}
	return nil
}

var _, nat64WellKnown, _ = net.ParseCIDR("64:ff9b::/96")

var blockedNets = func() []*net.IPNet {
	var out []*net.IPNet
	for _, s := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
		"172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.168.0.0/16", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		"::/128", "::1/128", "64:ff9b:1::/48", "100::/64", "2001:db8::/32", "fc00::/7", "fe80::/10", "ff00::/8",
		"fd00:ec2::254/128",
	} {
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			panic(err)
		}
		out = append(out, n)
	}
	return out
}()

// BlockedIP reports whether ip is loopback, private, link-local, metadata,
// multicast, documentation or otherwise non-public.
func BlockedIP(ip net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	// RFC 6052 well-known NAT64 prefix: judge the embedded IPv4 address, so
	// public IPv4 stays reachable over NAT64 while 64:ff9b::127.0.0.1 or
	// 64:ff9b::169.254.169.254 stay blocked.
	if len(ip) == net.IPv6len && nat64WellKnown.Contains(ip) {
		return BlockedIP(net.IPv4(ip[12], ip[13], ip[14], ip[15]).To4())
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, n := range blockedNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// Get performs a policy-checked GET.
func (c *Client) Get(ctx context.Context, rawURL string, hdr map[string]string) (*Response, error) {
	return c.do(ctx, http.MethodGet, rawURL, nil, hdr)
}

// Post performs a policy-checked POST to an exact allowlisted URL.
func (c *Client) Post(ctx context.Context, rawURL string, body []byte, hdr map[string]string) (*Response, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, &Error{Code: "policy", Message: "bad URL"}
	}
	if u.RawQuery != "" || u.Fragment != "" || !c.posts[u.Scheme+"://"+strings.ToLower(u.Host)+u.Path] {
		return nil, &Error{Code: "policy", Message: "POST not allowed to " + u.Redacted()}
	}
	return c.do(ctx, http.MethodPost, rawURL, body, hdr)
}

func (c *Client) do(ctx context.Context, method, rawURL string, body []byte, hdr map[string]string) (*Response, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, &Error{Code: "policy", Message: "bad URL"}
	}
	if err := c.CheckURL(u); err != nil {
		return nil, err
	}
	origin := strings.ToLower(u.Hostname())
	release, err := c.lim.acquire(ctx, origin)
	if err != nil {
		return nil, err
	}
	resp, err := c.roundTrip(ctx, method, u, body, hdr)
	// One spaced retry for a GET whose connection was reset or closed before
	// a response arrived. Never for POST, and never for an HTTP status: 403,
	// 429, challenges and empty 202 still fail closed.
	var ne *Error
	if method == http.MethodGet && resp == nil && errors.As(err, &ne) && ne.retryable {
		release(0)
		if release, err = c.lim.acquire(ctx, origin); err != nil {
			return nil, err
		}
		c.hc.CloseIdleConnections()
		resp, err = c.roundTrip(context.WithValue(ctx, ipv4Only{}, true), method, u, body, hdr)
	}
	var ra time.Duration
	quota := false
	if resp != nil {
		ra, quota = cooldown(resp.Status, resp.Header, time.Now())
	}
	release(ra)
	if err != nil {
		return nil, err
	}
	if method == http.MethodPost && c.policy.AcceptEmpty202POST && resp.Status == http.StatusAccepted {
		return resp, nil
	}
	if quota {
		return resp, &Error{Code: "rate_limited", Status: resp.Status, RetryAfter: ra,
			Message: fmt.Sprintf("provider API quota exhausted (HTTP %d, X-RateLimit-Remaining: 0); retry after %s", resp.Status, ra.Round(time.Second)), URL: resp.URL}
	}
	return resp, checkStatus(resp, ra)
}

func (c *Client) roundTrip(ctx context.Context, method string, u *url.URL, body []byte, hdr map[string]string) (*Response, error) {
	var rb io.Reader
	if body != nil {
		rb = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rb)
	if err != nil {
		return nil, &Error{Code: "policy", Message: "bad request"}
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept-Encoding", "gzip")
	for k, v := range hdr {
		if strings.EqualFold(k, "Host") || strings.EqualFold(k, "Accept-Encoding") {
			continue
		}
		req.Header.Set(k, v)
	}
	res, err := c.hc.Do(req)
	if err != nil {
		var pe *Error
		if errors.As(err, &pe) {
			return nil, pe
		}
		return nil, &Error{Code: "network", Message: scrub(err.Error()), URL: u.Redacted(), retryable: transient(err)}
	}
	defer res.Body.Close()
	if res.Request != nil && res.Request.URL != nil {
		if err := c.CheckURL(res.Request.URL); err != nil {
			return nil, err
		}
	}
	raw, err := readCapped(res.Body, MaxCompressedBytes)
	if err != nil {
		var re *Error
		if errors.As(err, &re) && re.Code == "network" {
			re.retryable = true // body cut off mid-transfer
		}
		return nil, err
	}
	data := raw
	if strings.EqualFold(strings.TrimSpace(res.Header.Get("Content-Encoding")), "gzip") {
		data, err = Gunzip(raw)
		if err != nil {
			return nil, err
		}
		res.Header.Del("Content-Encoding")
	}
	final := u.String()
	if res.Request != nil && res.Request.URL != nil {
		final = res.Request.URL.String()
	}
	return &Response{Status: res.StatusCode, Header: res.Header, Body: data, URL: final}, nil
}

func readCapped(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, &Error{Code: "network", Message: "reading body: " + scrub(err.Error()), retryable: transient(err)}
	}
	if int64(len(b)) > max {
		return nil, &Error{Code: "too_large", Message: fmt.Sprintf("response exceeds %d bytes", max)}
	}
	return b, nil
}

// Gunzip decodes a gzip body under the expanded cap and ratio guard.
func Gunzip(raw []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, &Error{Code: "parse", Message: "bad gzip stream"}
	}
	defer zr.Close()
	limit := int64(MaxExpandedBytes)
	if r := int64(len(raw)) * MaxExpansionRatio; r < limit && len(raw) > 0 {
		limit = r
	}
	b, err := io.ReadAll(io.LimitReader(zr, limit+1))
	if err != nil {
		return nil, &Error{Code: "parse", Message: "bad gzip stream"}
	}
	if int64(len(b)) > limit {
		return nil, &Error{Code: "too_large", Message: "gzip expansion exceeds cap or ratio guard"}
	}
	return b, nil
}

func checkStatus(r *Response, ra time.Duration) error {
	switch {
	case r.Status == http.StatusAccepted && len(bytes.TrimSpace(r.Body)) == 0:
		return &Error{Code: "http_status", Status: r.Status, Message: "provider returned an empty 202 (not ready); not retrying", URL: r.URL}
	case r.Status == http.StatusTooManyRequests:
		return &Error{Code: "rate_limited", Status: r.Status, RetryAfter: ra, Message: "provider rate limit (429); stopping", URL: r.URL}
	case r.Status == http.StatusForbidden:
		return &Error{Code: "http_status", Status: r.Status, RetryAfter: ra, Message: "provider refused (403); stopping", URL: r.URL}
	case r.Status == http.StatusNotModified:
		return nil
	case r.Status < 200 || r.Status > 299:
		return &Error{Code: "http_status", Status: r.Status, RetryAfter: ra, Message: fmt.Sprintf("provider returned HTTP %d", r.Status), URL: r.URL}
	}
	if isChallenge(r) {
		return &Error{Code: "challenge", Status: r.Status, Message: "provider served a bot challenge; stopping without bypass", URL: r.URL}
	}
	return nil
}

func isChallenge(r *Response) bool {
	if strings.EqualFold(r.Header.Get("cf-mitigated"), "challenge") {
		return true
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if !strings.Contains(ct, "html") {
		return false
	}
	head := r.Body
	if len(head) > 8192 {
		head = head[:8192]
	}
	low := bytes.ToLower(head)
	for _, m := range []string{"challenge-platform", "<title>just a moment", "cf-browser-verification", "captcha", "<title>attention required"} {
		if bytes.Contains(low, []byte(m)) {
			return true
		}
	}
	return false
}

// MaxRetryAfter caps any provider-requested cool-down.
const MaxRetryAfter = time.Hour

func clampWait(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	if d > MaxRetryAfter {
		return MaxRetryAfter
	}
	return d
}

func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		if n <= 0 {
			return 0
		}
		if n > int64(MaxRetryAfter/time.Second) {
			return MaxRetryAfter
		}
		return time.Duration(n) * time.Second
	}
	if len(v) > 0 && v[0] >= '0' && v[0] <= '9' && strings.Trim(v, "0123456789") == "" {
		return MaxRetryAfter // numeric but overflowing int64
	}
	if t, err := http.ParseTime(v); err == nil {
		return clampWait(t.Sub(now))
	}
	return 0
}

// cooldown derives the wait a response asks for: Retry-After, or for a
// GitHub-style exhausted quota (403/429 with X-RateLimit-Remaining: 0) the
// X-RateLimit-Reset epoch. Always clamped to MaxRetryAfter.
func cooldown(status int, h http.Header, now time.Time) (time.Duration, bool) {
	ra := parseRetryAfter(h.Get("Retry-After"), now)
	quota := (status == http.StatusForbidden || status == http.StatusTooManyRequests) &&
		strings.TrimSpace(h.Get("X-RateLimit-Remaining")) == "0"
	if quota && ra == 0 {
		if reset, err := strconv.ParseInt(strings.TrimSpace(h.Get("X-RateLimit-Reset")), 10, 64); err == nil && reset > 0 {
			if reset > now.Add(MaxRetryAfter).Unix() {
				ra = MaxRetryAfter
			} else {
				ra = clampWait(time.Unix(reset, 0).Sub(now))
			}
		}
		if ra == 0 {
			ra = time.Minute
		}
	}
	return ra, quota
}

// scrub keeps network error text to a single line.
func scrub(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

func ctxSleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
