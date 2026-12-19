package providers

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pill-tech/pill-legal-cli/internal/envelope"
	"github.com/pill-tech/pill-legal-cli/internal/httpx"
)

// allHosts lists every host any provider may contact; the test certificate
// covers exactly these.
func allHosts() []string {
	set := map[string]bool{}
	for _, p := range []httpx.Policy{gleifPolicy, wblPolicy, eurlexPolicy, ukPolicy, caPolicy, auPolicy, jpPolicy, koreaPolicy, twPolicy, uyPolicy} {
		for _, h := range p.Hosts {
			set[h] = true
		}
	}
	for _, c := range euCountries {
		for _, h := range c.hosts {
			set[h] = true
		}
	}
	var out []string
	for h := range set {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}

type fixture struct {
	status  int
	ctype   string
	body    []byte
	headers map[string]string
}

type request struct {
	Method, Host, Path, Query string
	Body                      []byte
	Header                    http.Header
}

type fakeNet struct {
	t        *testing.T
	srv      *httptest.Server
	pool     *x509.CertPool
	mu       sync.Mutex
	routes   map[string]func(r *http.Request, body []byte) fixture
	requests []request
}

func certFor(t *testing.T, hosts []string) (tls.Certificate, *x509.CertPool) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "pill-legal test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: hosts,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}

func newFakeNet(t *testing.T) *fakeNet {
	f := &fakeNet{t: t, routes: map[string]func(*http.Request, []byte) fixture{}}
	cert, pool := certFor(t, allHosts())
	f.pool = pool
	f.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.requests = append(f.requests, request{Method: r.Method, Host: r.Host, Path: r.URL.Path, Query: r.URL.RawQuery, Body: body, Header: r.Header.Clone()})
		h := f.routes[r.Host+r.URL.Path]
		f.mu.Unlock()
		if h == nil {
			http.Error(w, "no fixture for "+r.Host+r.URL.Path, http.StatusNotFound)
			return
		}
		fx := h(r, body)
		for k, v := range fx.headers {
			w.Header().Set(k, v)
		}
		if fx.ctype != "" {
			w.Header().Set("Content-Type", fx.ctype)
		}
		if fx.status == 0 {
			fx.status = 200
		}
		w.WriteHeader(fx.status)
		w.Write(fx.body)
	}))
	f.srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	f.srv.StartTLS()
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeNet) route(hostPath string, fx fixture) {
	f.routes[hostPath] = func(*http.Request, []byte) fixture { return fx }
}

func (f *fakeNet) file(hostPath, name, ctype string) {
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		f.t.Fatal(err)
	}
	f.route(hostPath, fixture{body: b, ctype: ctype})
}

func (f *fakeNet) runtime() *Runtime {
	addr := f.srv.Listener.Addr().String()
	iv := map[string]time.Duration{}
	for _, c := range Registry() {
		iv[c.Group] = time.Millisecond
	}
	for k := range euCountries {
		iv["eu-national-"+k] = time.Millisecond
	}
	return &Runtime{CacheRoot: f.t.TempDir(), Intervals: iv, HTTPOptions: httpx.Options{
		RootCAs: f.pool,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		},
	}}
}

func (f *fakeNet) reqs() []request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]request(nil), f.requests...)
}

// run executes one command through the registry and returns the envelope.
func run(t *testing.T, rt *Runtime, args ...string) (*envelope.Envelope, error) {
	t.Helper()
	cmd, rest := find(t, args)
	a := Args{Flags: map[string]string{}}
	for i := 0; i < len(rest); i++ {
		if strings.HasPrefix(rest[i], "--") {
			a.Flags[strings.TrimPrefix(rest[i], "--")] = rest[i+1]
			i++
			continue
		}
		a.Pos = append(a.Pos, rest[i])
	}
	env, err := cmd.Run(context.Background(), rt, a)
	if err == nil {
		checkEnvelope(t, env)
	}
	return env, err
}

func find(t *testing.T, args []string) (Command, []string) {
	for _, c := range Registry() {
		if c.Group == args[0] && (c.Name == "" || (len(args) > 1 && c.Name == args[1])) {
			if c.Name == "" {
				return c, args[1:]
			}
			return c, args[2:]
		}
	}
	t.Fatalf("no command %v", args)
	return Command{}, nil
}

func checkEnvelope(t *testing.T, env *envelope.Envelope) {
	t.Helper()
	var buf bytes.Buffer
	if err := envelope.Write(&buf, env); err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range envelope.Fields {
		if _, ok := m[k]; !ok {
			t.Errorf("envelope missing %q", k)
		}
	}
	if len(m) != len(envelope.Fields) {
		t.Errorf("envelope has %d keys, want %d", len(m), len(envelope.Fields))
	}
	if env.Country == "" || env.Authority == "" || env.Kind == "" || env.OfficialURL == "" || env.RightsNotice == "" || env.Language == "" {
		t.Errorf("envelope has empty required fields: %+v", env)
	}
	if !strings.HasPrefix(env.OfficialURL, "https://") {
		t.Errorf("official_url not https: %s", env.OfficialURL)
	}
}

func dataMap(t *testing.T, env *envelope.Envelope) map[string]any {
	t.Helper()
	b, _ := json.Marshal(env.Data)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("data is not an object: %s", b)
	}
	return m
}

func mkZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fw, _ := w.Create(n)
		fw.Write(files[n])
	}
	w.Close()
	return buf.Bytes()
}
