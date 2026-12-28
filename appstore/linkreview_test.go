package appstore

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/pkg"
)

// A domain that does not name the app with its developer's key leaves the
// package without a grant, none of its domains granted, and the answer,
// the developer's listing and the staff's queue say which domain and why:
// no file, a file naming another app or the app with another key, a
// redirect to another host, a file over the limit or not the format, a
// certificate the store does not trust, no answer in time. The package
// is taken all the same.
func TestLinksNotGranted(t *testing.T) {
	srv, ts := newServer(t)
	srv.linksWait = 2 * time.Second
	sites := newLinkSites(t)
	srv.LinksHTTP = sites.client()
	alice, bob := developer(t, ts, "Alice", "91110108MA01ABCD2H"), developer(t, ts, "Bob", "91310000MA1FL0000N")
	sites.serve("elsewhere.example.com", "", naming([2]string{"org.example.moved", alice.Cert.Pub}))
	sites.serve("moved.example.com", "", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://elsewhere.example.com"+pkg.LinksPath, http.StatusMovedPermanently)
	})
	sites.serve("other.example.com", "", naming([2]string{"org.example.another", alice.Cert.Pub}))
	sites.serve("bob.example.com", "", naming([2]string{"org.example.key", bob.Cert.Pub}))
	large := naming([2]string{"org.example.big", alice.Cert.Pub})
	sites.serve("big.example.com", "", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte(" "), linksMaxFile))
		large(w, r)
	})
	sites.serve("html.example.com", "", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "<html>links</html>") })
	sites.serve("slow.example.com", "", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	})
	sites.serve("pay.example.com", "", naming([2]string{"org.example.half", alice.Cert.Pub}))
	sites.serve("pay.example.net", "", naming([2]string{"org.example.cert", alice.Cert.Pub}))
	for _, c := range []struct{ id, domain, why string }{
		{"org.example.missing", "missing.example.com", "HTTP 404"},
		{"org.example.someone", "other.example.com", "does not name org.example.someone"},
		{"org.example.key", "bob.example.com", "names org.example.key with another developer key"},
		{"org.example.moved", "moved.example.com", "redirects to another host"},
		{"org.example.big", "big.example.com", "over 64 KB"},
		{"org.example.html", "html.example.com", `not JSON of the form {"apps": [{"id", "developer_key"}]}`},
		{"org.example.cert", "pay.example.net", "its TLS certificate is not trusted"},
		{"org.example.slow", "slow.example.com", "no answer in time"},
		{"org.example.half", "missing.example.com", "HTTP 404"},
	} {
		links := []string{"https://" + c.domain + "/app"}
		if c.id == "org.example.half" {
			links = []string{"https://pay.example.com/kpay", links[0]}
		}
		a := submitLinks(t, ts, build(t, alice, map[string]any{"id": c.id, "name": "App", "version": "1.0", "exec": "phone-app-x", "links": links}))
		line := c.domain + ": " + c.why
		if a.Status != "pending_review" || !strings.HasPrefix(a.Warning, "links: ") || !strings.Contains(a.Warning, line) ||
			strings.Contains(a.Warning, "pay.example.com:") || a.Links == nil || a.granted() {
			t.Errorf("%s: %+v, want a warning with %q", c.id, a, line)
			continue
		}
		path, _ := srv.packagePath(c.id, "1.0")
		kept, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if domains := linkDomainsOf(t, kept, srv.store.Roots()); domains != nil {
			t.Errorf("%s: the package kept opens the https links of %v", c.id, domains)
		}
		if digest(kept) != a.Entry.SHA256 {
			t.Errorf("%s: kept a package other than the one the answer names", c.id)
		}
	}
	half := func(l *LinkCheck) bool {
		return l != nil && !l.Granted && len(l.Domains) == 2 && l.Domains[0] == (LinkDomain{Domain: "pay.example.com"}) &&
			l.Domains[1] == (LinkDomain{Domain: "missing.example.com", Error: "HTTP 404"})
	}
	var queue struct {
		Reviews map[string]Pending
	}
	if code := call(t, "GET", ts.URL+"/v1/admin/queue", token, nil, &queue); code != 200 || !half(queue.Reviews["org.example.half@1.0"].Links) {
		t.Errorf("the staff's queue: %d %+v", code, queue.Reviews["org.example.half@1.0"].Links)
	}
	var mine struct {
		Pending []Pending
	}
	if code := devState(t, ts, "Alice", alice.Key, &mine); code != 200 || !slices.ContainsFunc(mine.Pending, func(p Pending) bool { return p.ID == "org.example.half" && half(p.Links) }) {
		t.Errorf("the developer's listing: %d %+v", code, mine.Pending)
	}
}

// With a runtime review the check made at the upload goes with the
// submission, in the state too: the runtime review and then the staff's
// decision publish the package with its grant, fetching nothing again.
// Without the grant the package kept is the upload byte for byte, the one
// its symbol file names the digest of.
func TestLinksThroughRuntimeReview(t *testing.T) {
	srv, ts := newServer(t)
	sites := newLinkSites(t)
	srv.LinksHTTP = sites.client()
	f := &fakeRuntime{verdicts: map[string]string{}, release: make(chan struct{})}
	srv.Runtime = f.review
	alice := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	sites.serve("pay.example.com", "", naming([2]string{"org.example.pay", alice.Cert.Pub}))
	raw := build(t, alice, map[string]any{"id": "org.example.pay", "name": "Pay", "version": "1.0", "exec": "phone-app-x",
		"links": []string{"https://pay.example.com/kpay"}})
	if a := submitLinks(t, ts, raw); a.Status != "runtime_review" || !a.granted() {
		t.Fatalf("submission: %+v", a)
	}
	again := New(srv.dir, srv.store, token)
	if l := again.reviewing["org.example.pay@1.0"].Links; l == nil || !l.Granted {
		t.Fatalf("the state keeps the check with the submission: %+v", l)
	}
	close(f.release)
	waitFor(t, srv, "the runtime review", func() bool { _, ok := srv.pending["org.example.pay@1.0"]; return ok })
	if code := call(t, "POST", ts.URL+"/v1/admin/reviews/org.example.pay/1.0", token, map[string]string{}, nil); code != 200 {
		t.Fatalf("the staff's decision: %d", code)
	}
	if domains := linkDomainsOf(t, downloaded(t, ts, "/v1/packages/org.example.pay/1.0"), srv.store.Roots()); !slices.Equal(domains, []string{"pay.example.com"}) {
		t.Fatalf("published through the runtime review, the package opens the https links of %v", domains)
	}
	if _, kept, err := srv.Submitted("org.example.pay", "1.0"); err != nil {
		t.Fatal(err)
	} else if built, err := pkg.DropLinks(kept); err != nil || !bytes.Equal(built, raw) {
		t.Errorf("the package kept without its grant is not the one uploaded, whose digest its symbol file names (%v)", err)
	}
	if n := sites.fetched()["pay.example.com"]; n != 1 {
		t.Errorf("pay.example.com fetched %d times", n)
	}
}
