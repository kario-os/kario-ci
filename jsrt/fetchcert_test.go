package jsrt

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

func TestFetchCertificate(t *testing.T)     { testFetchCertificate(t, jsrtEngine(t)) }
func TestNodeFetchCertificate(t *testing.T) { testFetchCertificate(t, nodeEngine(t)) }

// testCA is an authority of the test's own.
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newTestCA(t *testing.T, name string) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &testCA{cert, key}
}

func (ca *testCA) pem() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw})
}

// issue is a certificate the authority signs for ip, valid from from to
// until.
func (ca *testCA) issue(t *testing.T, ip net.IP, from, until time.Time) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "kario fetch test server"}, NotBefore: from, NotAfter: until,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{ip}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

var (
	certFetchFailed = regexp.MustCompile(`err TypeError: fetch: ([^|]*?)( code=\S+)?( reason=\S+)? \|`)
	certWSFailed    = regexp.MustCompile(`state 0 arraybuffer \| error ([^|]*?)( code=\S+)?( reason=\S+)? \| close 1006 ([^|]*) false 3`)
)

// A certificate TLS refuses fails fetch, and a WebSocket's opening
// handshake, with code "certificate" and why in reason (22-developer-api.md
// §9.4), the message TLS's own words naming the certificate as before: one
// no authority the app trusts signed (itself, another authority), one
// expired or not valid yet by the phone's date, one for another address.
// The trusted authority's good certificate is taken; a connection refused
// has neither code nor reason.
func testFetchCertificate(t *testing.T, start engine) {
	ca, other := newTestCA(t, "kario fetch test CA"), newTestCA(t, "kario fetch other CA")
	lo, now, day := net.IPv4(127, 0, 0, 1), time.Now(), 24*time.Hour
	mux := http.NewServeMux()
	mux.Handle("/", fetchServer())
	mux.Handle("/ws", &wsServer{later: make(chan struct{}, 1)})
	serve := func(cert tls.Certificate) string {
		srv := httptest.NewUnstartedServer(mux)
		srv.Config.ErrorLog = log.New(io.Discard, "", 0)
		srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
		srv.StartTLS()
		t.Cleanup(srv.Close)
		return srv.Listener.Addr().String()
	}
	good := serve(ca.issue(t, lo, now.Add(-time.Hour), now.Add(time.Hour)))
	self, _ := selfSigned(t, lo)
	cases := []struct {
		name, host, reason string
	}{
		{"self-signed", serve(self), ui.CertUntrusted},
		{"another authority's", serve(other.issue(t, lo, now.Add(-time.Hour), now.Add(time.Hour))), ui.CertUntrusted},
		{"expired", serve(ca.issue(t, lo, now.Add(-2*day), now.Add(-day))), ui.CertExpired},
		{"not valid yet", serve(ca.issue(t, lo, now.Add(day), now.Add(2*day))), ui.CertNotYetValid},
		{"another address's", serve(ca.issue(t, net.IPv4(127, 0, 0, 2), now.Add(-time.Hour), now.Add(time.Hour))), ui.CertName},
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refused := l.Addr().String()
	l.Close()
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, ca.pem(), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fetchCAEnv, caFile)
	t.Setenv("NODE_EXTRA_CA_CERTS", caFile)

	s := start(t, t.TempDir(), "en", filepath.Join(appCopy(t, "fetch"), "main.js"))
	s.hello("", nil)
	s.screenText("ready")
	run := func(plan map[string]any, want string) string {
		t.Helper()
		raw, _ := json.Marshal(plan)
		s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "fetch", Value: string(raw)})
		return s.screenText(want)
	}
	run(map[string]any{"url": "https://" + good + "/hello"}, "ok 200 true false yes hi")
	run(map[string]any{"ws": "wss://" + good + "/ws?hello", "count": 1}, "open  1 | text hello | got 1 | close 1000 enough true 3")
	coded := " code=" + ui.FetchErrorCertificate
	for _, c := range cases {
		got := run(map[string]any{"url": "https://" + c.host + "/hello"}, "err TypeError: fetch:")
		if m := certFetchFailed.FindStringSubmatch(got); m == nil || !strings.Contains(m[1], "certificate") || m[2] != coded || m[3] != " reason="+c.reason {
			t.Errorf("fetch, %s certificate: %q, not TLS's words with code %q and reason %q", c.name, got, ui.FetchErrorCertificate, c.reason)
		}
		got = run(map[string]any{"ws": "wss://" + c.host + "/ws"}, "close 1006")
		if m := certWSFailed.FindStringSubmatch(got); m == nil || !strings.Contains(m[1], "certificate") || m[2] != coded || m[3] != " reason="+c.reason || m[4] != m[1] {
			t.Errorf("WebSocket, %s certificate: %q, not TLS's words with code %q and reason %q, then the close", c.name, got, ui.FetchErrorCertificate, c.reason)
		}
	}
	got := run(map[string]any{"url": "https://" + refused + "/hello"}, "err TypeError: fetch:")
	if m := certFetchFailed.FindStringSubmatch(got); m == nil || m[2] != "" || m[3] != "" {
		t.Errorf("fetch, connection refused: %q, not a TypeError without code and reason", got)
	}
	got = run(map[string]any{"ws": "wss://" + refused + "/ws"}, "close 1006")
	if m := certWSFailed.FindStringSubmatch(got); m == nil || m[2] != "" || m[3] != "" {
		t.Errorf("WebSocket, connection refused: %q, not an error without code and reason", got)
	}
}
