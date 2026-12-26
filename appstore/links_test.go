package appstore

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/pkg"
)

// linkSites stands for the domains of apps' https links: one https server
// whose certificate names example.com and its subdomains (not
// example.net), answering each domain's pkg.LinksPath as served says and
// counting the requests for it.
type linkSites struct {
	ts     *httptest.Server
	pool   *x509.CertPool
	mu     sync.Mutex
	served map[string]http.HandlerFunc
	hits   map[string]int
}

func newLinkSites(t *testing.T) *linkSites {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "example.com"},
		DNSNames: []string{"example.com", "*.example.com"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	ls := &linkSites{pool: x509.NewCertPool(), served: map[string]http.HandlerFunc{}, hits: map[string]int{}}
	ls.pool.AddCert(cert)
	ls.ts = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ls.mu.Lock()
		h := ls.served[r.Host+r.URL.Path]
		if r.URL.Path == pkg.LinksPath {
			ls.hits[r.Host]++
		}
		ls.mu.Unlock()
		if h == nil {
			http.NotFound(w, r)
			return
		}
		h(w, r)
	}))
	ls.ts.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	ls.ts.StartTLS()
	t.Cleanup(ls.ts.Close)
	return ls
}

// client is the store's own client (NewNoticeClient, trusting the sites'
// certificate), connecting to the sites whatever the domain.
func (ls *linkSites) client() *http.Client {
	c := NewNoticeClient(ls.pool, true)
	addr, d := ls.ts.Listener.Addr().String(), &net.Dialer{Timeout: 5 * time.Second}
	c.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return d.DialContext(ctx, network, addr)
	}
	return c
}

// serve answers path ("": pkg.LinksPath) of domain with h.
func (ls *linkSites) serve(domain, path string, h http.HandlerFunc) {
	if path == "" {
		path = pkg.LinksPath
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	ls.served[domain+path] = h
}

// fetched is how often each domain's pkg.LinksPath was asked for.
func (ls *linkSites) fetched() map[string]int {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return maps.Clone(ls.hits)
}

// naming is a pkg.LinksPath naming apps, each an ID and a developer key.
func naming(apps ...[2]string) http.HandlerFunc {
	var f struct {
		Apps []map[string]string `json:"apps"`
	}
	for _, a := range apps {
		f.Apps = append(f.Apps, map[string]string{"id": a[0], "developer_key": a[1]})
	}
	raw, _ := json.Marshal(f)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	}
}

// linkDomainsOf are the domains the phone opens the https links of from
// the package raw, installed and checked offline against roots.
func linkDomainsOf(t *testing.T, raw []byte, roots pkg.Roots) []string {
	t.Helper()
	p, err := pkg.Open(raw, roots)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), p.ID)
	if err := p.Extract(dir); err != nil {
		t.Fatal(err)
	}
	return pkg.LinkDomains(dir, roots)
}

// downloaded is the body of GET path (download's).
func downloaded(t *testing.T, ts *httptest.Server, path string) []byte {
	t.Helper()
	raw, _ := download(t, ts.URL+path)
	return raw
}

// linkAnswer is what POST /v1/submissions answers.
type linkAnswer struct {
	Status  string
	Warning string
	Entry   Entry
	Links   *struct {
		Granted bool
		Domains []struct{ Domain, Error string }
	}
}

func (a linkAnswer) granted() bool { return a.Links != nil && a.Links.Granted }

func submitLinks(t *testing.T, ts *httptest.Server, raw []byte) linkAnswer {
	t.Helper()
	var a linkAnswer
	if code := call(t, "POST", ts.URL+"/v1/submissions", "", raw, &a); code != 200 {
		t.Fatalf("submission refused: %d %+v", code, a)
	}
	return a
}

// The review fetches each domain of an app's https links once, two links
// of one domain being one fetch and a redirect on the same domain being
// followed, and when every one names the app with its developer's key
// signs the grant into the package it keeps: the phone, checking offline
// against the store's roots, finds the domains in the package it
// downloads, whose digest the catalogue has. The staff's decision fetches
// nothing again.
func TestLinksGranted(t *testing.T) {
	srv, ts := newServer(t)
	sites := newLinkSites(t)
	srv.LinksHTTP = sites.client()
	alice := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	sites.serve("pay.example.com", "", naming([2]string{"org.example.pay", alice.Cert.Pub}))
	sites.serve("example.com", "", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/kario/links.json", http.StatusFound)
	})
	sites.serve("example.com", "/kario/links.json", naming([2]string{"org.example.other", alice.Cert.Pub}, [2]string{"org.example.pay", alice.Cert.Pub}))
	raw := build(t, alice, map[string]any{"id": "org.example.pay", "name": "Pay", "version": "1.0", "exec": "phone-app-x",
		"links": []string{"examplepay:", "https://pay.example.com/kpay", "https://pay.example.com/order", "https://example.com"}})
	a := submitLinks(t, ts, raw)
	if a.Status != "pending_review" {
		t.Fatalf("a new app: %s, want the staff's review", a.Status)
	}
	if code := call(t, "POST", ts.URL+"/v1/admin/reviews/org.example.pay/1.0", token, map[string]string{}, nil); code != 200 {
		t.Fatalf("the staff's decision: %d", code)
	}
	got := downloaded(t, ts, "/v1/packages/org.example.pay/1.0")
	if domains := linkDomainsOf(t, got, srv.store.Roots()); !slices.Equal(domains, []string{"pay.example.com", "example.com"}) {
		t.Fatalf("the downloaded package opens the https links of %v, want pay.example.com and example.com", domains)
	}
	if fetched := sites.fetched(); !maps.Equal(fetched, map[string]int{"pay.example.com": 1, "example.com": 1}) {
		t.Errorf("fetched %v, want each domain once", fetched)
	}
	if a.Warning != "" || !a.granted() || len(a.Links.Domains) != 2 || a.Links.Domains[0].Error != "" || a.Links.Domains[1].Error != "" {
		t.Errorf("the answer: %+v", a)
	}
	if digest(got) != a.Entry.SHA256 || len(got) != a.Entry.Size || digest(got) == digest(raw) {
		t.Errorf("the entry's digest %s, size %d: not the package kept (%s, %d bytes)", a.Entry.SHA256, a.Entry.Size, digest(got), len(got))
	}
	srv.mu.Lock()
	e := srv.catalog["org.example.pay"]
	srv.mu.Unlock()
	if e.SHA256 != digest(got) {
		t.Errorf("the catalogue's digest %s, the download's %s", e.SHA256, digest(got))
	}
}

// Each version is checked anew: an update the site still names keeps its
// grant, in the delta a phone downloads too; once the site no longer names
// the app the next version has none, even when the developer put the
// older version's grant into the upload; once it names it again the next
// version has one again.
func TestLinksCheckedEachVersion(t *testing.T) {
	srv, ts := newServer(t)
	sites := newLinkSites(t)
	srv.LinksHTTP = sites.client()
	alice := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	named := naming([2]string{"org.example.pay", alice.Cert.Pub})
	sites.serve("pay.example.com", "", named)
	app := func(version string) []byte {
		return build(t, alice, map[string]any{"id": "org.example.pay", "name": "Pay", "version": version, "exec": "phone-app-x",
			"links": []string{"https://pay.example.com/kpay"}}, "v"+version)
	}
	roots := srv.store.Roots()
	if a := submitLinks(t, ts, app("1.0")); a.Status != "pending_review" || !a.granted() {
		t.Fatalf("1.0: %+v", a)
	}
	call(t, "POST", ts.URL+"/v1/admin/reviews/org.example.pay/1.0", token, map[string]string{}, nil)
	v10 := downloaded(t, ts, "/v1/packages/org.example.pay/1.0")
	if a := submitLinks(t, ts, app("1.1")); a.Status != "published" || !a.granted() || a.Warning != "" {
		t.Fatalf("1.1: %+v", a)
	}
	dir := filepath.Join(t.TempDir(), "org.example.pay")
	p, err := pkg.Open(v10, roots)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Extract(dir); err != nil {
		t.Fatal(err)
	}
	delta := downloaded(t, ts, "/v1/packages/org.example.pay/1.1?from=1.0")
	v11, err := pkg.ApplyDelta(delta, dir)
	if !pkg.IsDelta(delta) || err != nil {
		t.Fatalf("no delta from 1.0 to 1.1 (%v)", err)
	}
	if domains := linkDomainsOf(t, v11, roots); !slices.Equal(domains, []string{"pay.example.com"}) {
		t.Fatalf("1.1 by its delta opens the https links of %v", domains)
	}

	sites.serve("pay.example.com", "", naming([2]string{"org.example.other", alice.Cert.Pub}))
	a := submitLinks(t, ts, app("1.2"))
	if a.Status != "published" || a.granted() || !strings.Contains(a.Warning, "pay.example.com: does not name org.example.pay") {
		t.Fatalf("1.2, the site no longer naming the app: %+v", a)
	}
	if domains := linkDomainsOf(t, downloaded(t, ts, "/v1/packages/org.example.pay/1.2"), roots); domains != nil {
		t.Fatalf("1.2 opens the https links of %v", domains)
	}
	reused, err := pkg.AddLinks(app("1.3"), *linksOf(t, v11))
	if err != nil {
		t.Fatal(err)
	}
	if domains := linkDomainsOf(t, reused, roots); !slices.Equal(domains, []string{"pay.example.com"}) {
		t.Fatalf("1.1's grant does not count in 1.3 as uploaded: %v", domains)
	}
	if a := submitLinks(t, ts, reused); a.Status != "published" || a.granted() || a.Warning == "" {
		t.Fatalf("1.3 with 1.1's grant: %+v", a)
	}
	if domains := linkDomainsOf(t, downloaded(t, ts, "/v1/packages/org.example.pay/1.3"), roots); domains != nil {
		t.Fatalf("1.3 kept 1.1's grant: %v", domains)
	}

	sites.serve("pay.example.com", "", named)
	if a := submitLinks(t, ts, app("1.4")); a.Status != "published" || !a.granted() || a.Warning != "" {
		t.Fatalf("1.4, the site naming the app again: %+v", a)
	}
	if domains := linkDomainsOf(t, downloaded(t, ts, "/v1/packages/org.example.pay/1.4"), roots); !slices.Equal(domains, []string{"pay.example.com"}) {
		t.Fatalf("1.4 opens the https links of %v", domains)
	}
	if n := sites.fetched()["pay.example.com"]; n != 5 {
		t.Errorf("pay.example.com fetched %d times for 5 versions", n)
	}
}

// A grant the upload brings, the store's own from an older version of the
// app say, never reaches the package kept: the site not naming the app,
// the version is kept without one.
func TestLinksUploadedGrantDropped(t *testing.T) {
	srv, ts := newServer(t)
	sites := newLinkSites(t)
	srv.LinksHTTP = sites.client()
	alice := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	older, err := srv.store.GrantLinks("org.example.pay", alice.Cert, []string{"pay.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := pkg.AddLinks(build(t, alice, map[string]any{"id": "org.example.pay", "name": "Pay", "version": "1.0", "exec": "phone-app-x",
		"links": []string{"https://pay.example.com/kpay"}}), older)
	if err != nil {
		t.Fatal(err)
	}
	roots := srv.store.Roots()
	if domains := linkDomainsOf(t, raw, roots); !slices.Equal(domains, []string{"pay.example.com"}) {
		t.Fatalf("the older grant does not count in the upload: %v", domains)
	}
	a := submitLinks(t, ts, raw)
	path, _ := srv.packagePath("org.example.pay", "1.0")
	kept, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if domains := linkDomainsOf(t, kept, roots); domains != nil {
		t.Fatalf("the package kept opens the https links of %v, by the grant its upload brought", domains)
	}
	if a.granted() || !strings.Contains(a.Warning, "pay.example.com: HTTP 404") || digest(kept) != a.Entry.SHA256 {
		t.Errorf("the answer: %+v", a)
	}
}

// linksOf is the grant in the package raw's signature file.
func linksOf(t *testing.T, raw []byte) *pkg.Links {
	t.Helper()
	tr := tar.NewReader(bytes.NewReader(raw))
	for {
		hdr, err := tr.Next()
		if err != nil {
			t.Fatalf("no signature: %v", err)
		}
		if hdr.Name == pkg.SigPath {
			var sig pkg.Signature
			if err := json.NewDecoder(tr).Decode(&sig); err != nil || sig.Links == nil {
				t.Fatalf("no grant in the signature (%v)", err)
			}
			return sig.Links
		}
	}
}
