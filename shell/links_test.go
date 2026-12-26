package shell

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/appstore"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/ui"
)

// linkShell is the Shell with a shop's page in front (com.test.web, a web
// view phone-webview speaks for through cli) and Pay, of the system
// image, which opens the links of examplepay: and
// https://pay.example.com/kpay.
type linkShell struct {
	*locTest
	page, pay *App
	wv        *webView
}

const linkShop = "https://shop.example.com/"

func newLinkShell(t *testing.T) *linkShell {
	lt, _ := stCore(t)
	pay := &App{M: &Manifest{ID: "com.example.pay", Name: "Pay", Links: []string{"examplepay:", "https://pay.example.com/kpay"}},
		running: true, ready: true, out: make(chan outbound, 64)}
	lt.c.apps = append(lt.c.apps, pay)
	page := webPage(lt.c, linkShop)
	srv, cli, err := sidePair()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		srv.Close()
		cli.Close()
	})
	wv := &webView{proc: &webProc{app: page, ctl: srv}, id: 1, key: page.M.ID + "/page/web", src: linkShop, url: linkShop,
		origin: pageOrigin(linkShop), visible: true}
	lt.c.webviews = map[string]*webView{wv.key: wv}
	return &linkShell{locTest: lt, page: page, pay: pay, wv: wv}
}

// moved: the page went to u, and u committed.
func (s *linkShell) moved(u string) {
	s.c.webMessage(s.wv.proc, webMsg{T: "state", View: s.wv.id, URL: u, Title: "Shop", Origin: pageOrigin(u)}, nil)
}

// blocked: phone-webview did not let the page go to u.
func (s *linkShell) blocked(u string) {
	s.c.webMessage(s.wv.proc, webMsg{T: "blocked", View: s.wv.id, URI: u}, nil)
}

// press is a key the user pressed in the page.
func (s *linkShell) press(name string) {
	v := s.page.top()
	s.c.webNodeKey(s.page, v, &v.S.Body[0], Key{Name: name})
}

// linkOpened is the link a was last opened with, if it was.
func linkOpened(t *testing.T, a *App) (ui.Link, bool) {
	t.Helper()
	var l ui.Link
	found := false
	for {
		m, ok := next(a)
		if !ok {
			return l, found
		}
		if m.T == ui.MsgEvent && m.Event == ui.EventOpen && strings.HasPrefix(m.Value, ui.LinkPrefix) {
			if err := json.Unmarshal([]byte(m.Value[len(ui.LinkPrefix):]), &l); err != nil {
				t.Fatal(err)
			}
			found = true
		}
	}
}

// A link the page goes to that an app declared opens the app with it once
// the user chose the app: a scheme phone-webview does not open, and an
// https link under the app's path. The app hears the link and where it
// came from as the system saw it, the page's origin; two apps for a link
// are a choice of the two.
func TestLinkOpensDeclaredApp(t *testing.T) {
	s := newLinkShell(t)
	shop := ui.Link{From: "https://shop.example.com", FromName: tr.T("Web page %s", "shop.example.com")}
	for _, c := range []struct {
		name, how, link string
	}{
		{"a scheme", "blocked", "examplepay:pay?order=kpay1.e30.AAAA"},
		{"an https link", "moved", "https://pay.example.com/kpay/o?order=kpay1.e30.AAAA"},
		{"the https path itself", "moved", "https://pay.example.com/kpay"},
	} {
		s.moved(linkShop)
		s.c.setForeground(s.page)
		if c.how == "blocked" {
			s.blocked(c.link)
		} else {
			s.moved(c.link)
		}
		o, ok := overlayOf[*confirmOverlay](s.c)
		if !ok || !strings.Contains(o.text, "Pay") || !strings.Contains(o.text, "shop.example.com") || !strings.Contains(o.text, c.link) {
			t.Fatalf("%s: no offer over the page: %+v", c.name, s.c.overlays)
		}
		if l, ok := linkOpened(t, s.pay); ok {
			t.Fatalf("%s: opened with %+v before the user chose", c.name, l)
		}
		o.key(s.c, Key{Name: KeyEnter})
		want := shop
		want.URL = c.link
		if l, ok := linkOpened(t, s.pay); !ok || l != want || s.c.fg != s.pay {
			t.Fatalf("%s: opened with %+v (%v), want %+v; in front %s", c.name, l, ok, want, s.c.fg.M.ID)
		}
	}

	s.moved("data:text/html,<a href=examplepay:x>pay</a>")
	s.c.setForeground(s.page)
	s.blocked("examplepay:x")
	o, ok := overlayOf[*confirmOverlay](s.c)
	if !ok {
		t.Fatal("no offer for a page without an origin")
	}
	o.key(s.c, Key{Name: KeyEnter})
	if l, _ := linkOpened(t, s.pay); l != (ui.Link{URL: "examplepay:x", From: "com.test.web", FromName: "Web"}) {
		t.Fatalf("a page without an origin: opened with %+v", l)
	}

	// The app sent its view to the link itself: it is the app's, not the
	// shop's it showed.
	s.moved(linkShop)
	s.c.setForeground(s.page)
	s.wv.src = "examplepay:z"
	s.blocked("examplepay:z")
	if o, ok = overlayOf[*confirmOverlay](s.c); !ok {
		t.Fatal("no offer for the app's own src")
	}
	o.key(s.c, Key{Name: KeyEnter})
	if l, _ := linkOpened(t, s.pay); l != (ui.Link{URL: "examplepay:z", From: "com.test.web", FromName: "Web"}) {
		t.Fatalf("the app's own src: opened with %+v", l)
	}
	s.wv.src = linkShop

	bank := &App{M: &Manifest{ID: "com.example.bank", Name: "Bank", Links: []string{"examplepay:"}}, running: true, ready: true, out: make(chan outbound, 64)}
	s.c.apps = append(s.c.apps, bank)
	s.moved(linkShop)
	s.c.setForeground(s.page)
	s.blocked("examplepay:y")
	ch, ok := overlayOf[*shareOverlay](s.c)
	if !ok || len(ch.targets) != 2 || ch.targets[0] != s.pay || ch.targets[1] != bank {
		t.Fatalf("two apps for the link: %+v", s.c.overlays)
	}
	ch.key(s.c, Key{Name: KeyRunes, Runes: []rune("2")})
	if l, ok := linkOpened(t, bank); !ok || l.URL != "examplepay:y" {
		t.Fatalf("the chosen app opened with %+v (%v)", l, ok)
	}
	if l, ok := linkOpened(t, s.pay); ok {
		t.Fatalf("the other app opened too: %+v", l)
	}
}

// An https link a page reaches through another site's redirect is offered
// as the page's, the one committed in the view, and the app that opens it
// hears it came from there. Before, it was offered as the site of the
// address before the last move, the redirect's: a page could send the
// user to a payment link through a shop's open redirect, and the payment
// app heard the shop sent it.
func TestLinkMovedFromTheCommittedPage(t *testing.T) {
	s := newLinkShell(t)
	const evil, pay = "https://evil.example/", "https://pay.example.com/kpay/o?order=kpay1.e30.AAAA"
	s.moved(evil)
	s.c.setForeground(s.page)
	for _, u := range []string{"https://shop.example.com/go?to=kpay", pay} {
		s.c.webMessage(s.wv.proc, webMsg{T: "state", View: s.wv.id, URL: u, Title: "Evil", Loading: true, Origin: pageOrigin(evil), Provisional: true}, nil)
	}
	o, ok := overlayOf[*confirmOverlay](s.c)
	if !ok || !strings.Contains(o.text, "evil.example") || strings.Contains(o.text, "shop.example.com") {
		t.Fatalf("the offer: %+v, want one named evil.example", s.c.overlays)
	}
	o.key(s.c, Key{Name: KeyEnter})
	want := ui.Link{URL: pay, From: "https://evil.example", FromName: tr.T("Web page %s", "evil.example")}
	if l, ok := linkOpened(t, s.pay); !ok || l != want {
		t.Fatalf("opened with %+v (%v), want %+v", l, ok, want)
	}
}

// A link no app declared stays in the page: a scheme phone-webview does
// not open is logged as before, and an https link of another host, outside
// the app's path, on another port or over http loads with nothing over
// it. Nor is an app offered its own page's links.
func TestLinkUndeclaredStaysInPage(t *testing.T) {
	s := newLinkShell(t)
	var logged bytes.Buffer
	s.c.log = log.New(&logged, "", 0)
	s.blocked("otherpay:pay?x=1")
	for _, u := range []string{"https://shop.example.com/kpay", "https://pay.example.com/", "https://pay.example.com/kpayx",
		"https://pay.example.com.evil.example/kpay", "https://evilpay.example.com/kpay", "http://pay.example.com/kpay",
		"https://pay.example.com:8443/kpay", "https://user@pay.example.com/kpay"} {
		s.moved(u)
		s.moved(linkShop)
	}
	if len(s.c.overlays) != 0 {
		t.Fatalf("offered: %+v", s.c.overlays)
	}
	if l, ok := linkOpened(t, s.pay); ok {
		t.Fatalf("opened with %+v", l)
	}
	if !strings.Contains(logged.String(), "not opened: otherpay:pay?x=1") || s.wv.url != linkShop || s.c.fg != s.page {
		t.Fatalf("the page at %s, %s in front; logged:\n%s", s.wv.url, s.c.fg.M.ID, logged.String())
	}

	s.wv.proc.app = s.pay
	s.c.setForeground(s.pay)
	s.blocked("examplepay:own")
	s.moved("https://pay.example.com/kpay/own")
	if len(s.c.overlays) != 0 {
		t.Fatalf("an app offered its own page's link: %+v", s.c.overlays)
	}
}

// A page never opens an app by itself: the user's no leaves it in the
// page, and it asks again only after the user pressed OK in it (moving
// does not count), so a page cannot ask over and over; it asks once at a
// time, and not while its app is not in front.
func TestLinkNeedsUserChoice(t *testing.T) {
	s := newLinkShell(t)
	s.c.setForeground(s.c.appByID("com.phone.calc"))
	s.blocked("examplepay:behind")
	s.moved("https://pay.example.com/kpay/behind")
	if len(s.c.overlays) != 0 {
		t.Fatalf("offered behind another app: %+v", s.c.overlays)
	}
	s.moved(linkShop)
	s.c.setForeground(s.page)

	var logged bytes.Buffer
	s.c.log = log.New(&logged, "", 0)
	s.blocked("examplepay:a")
	o, ok := overlayOf[*confirmOverlay](s.c)
	if !ok {
		t.Fatal("no offer")
	}
	s.blocked("examplepay:b")
	s.moved("https://pay.example.com/kpay/b")
	if len(s.c.overlays) != 1 {
		t.Fatalf("offered twice at once: %+v", s.c.overlays)
	}
	o.key(s.c, Key{Name: KeyEsc})
	if !strings.Contains(logged.String(), "the user said no") {
		t.Fatalf("logged:\n%s", logged.String())
	}

	s.moved(linkShop)
	for _, key := range []string{"", KeyDown, KeyRight} {
		if key != "" {
			s.press(key)
		}
		s.blocked("examplepay:again")
		s.moved("https://pay.example.com/kpay/again")
		s.moved(linkShop)
		if len(s.c.overlays) != 0 {
			t.Fatalf("after no and %q, offered again: %+v", key, s.c.overlays)
		}
	}
	if l, ok := linkOpened(t, s.pay); ok || s.c.fg != s.page {
		t.Fatalf("opened with %+v; %s in front", l, s.c.fg.M.ID)
	}

	s.press(KeyEnter)
	s.blocked("examplepay:c")
	if o, ok = overlayOf[*confirmOverlay](s.c); !ok {
		t.Fatal("no offer after OK in the page")
	}
	o.key(s.c, Key{Name: KeyEsc})
	s.blocked("examplepay:d")
	if len(s.c.overlays) != 0 {
		t.Fatalf("offered again after the second no: %+v", s.c.overlays)
	}
	if l, ok := linkOpened(t, s.pay); ok {
		t.Fatalf("opened with %+v", l)
	}
}

// An installed app's https links count only for a domain its store
// verified, in the grant beside the developer's signature, checked offline
// against the store roots the phone trusts: without one, with one for
// another domain or signed by a store the phone does not trust, the link
// stays in the page while the app's scheme still opens it; the store
// backend's review signs one the phone takes. The developer's app from
// kario run has no https links.
func TestLinkUnverifiedHTTPSIgnored(t *testing.T) {
	s := newLinkShell(t)
	drop := func(a *App) { s.c.apps = slices.DeleteFunc(s.c.apps, func(x *App) bool { return x == a }) }
	drop(s.pay)
	tmp := t.TempDir()
	store, err := pkg.DevStore(filepath.Join(tmp, "store"), filepath.Join(s.c.cfg.StateDir, "factory", "stores"))
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := pkg.DevStore(filepath.Join(tmp, "stranger"), filepath.Join(tmp, "untrusted"))
	if err != nil {
		t.Fatal(err)
	}
	dev, err := pkg.DevDeveloper(filepath.Join(tmp, "dev"), "example", store)
	if err != nil {
		t.Fatal(err)
	}
	links := []string{"examplepay:", "https://pay.example.com/kpay"}
	src := filepath.Join(tmp, "src")
	m, _ := json.Marshal(map[string]any{"id": "com.example.pay", "name": "Pay", "exec": "pay", "version": "1.0", "links": links})
	for name, body := range map[string][]byte{"manifest.json": m, "pay": []byte("#!/bin/sh\n")} {
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, name), body, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := pkg.Build(src, dev)
	if err != nil {
		t.Fatal(err)
	}
	grant := func(by *pkg.Store, domains ...string) []byte {
		t.Helper()
		l, err := by.GrantLinks("com.example.pay", dev.Cert, domains)
		if err != nil {
			t.Fatal(err)
		}
		out, err := pkg.AddLinks(raw, l)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	install := func(raw []byte) *App {
		t.Helper()
		p, err := pkg.Open(raw, s.c.storeRoots())
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(t.TempDir(), "com.example.pay")
		if err := p.Extract(dir); err != nil {
			t.Fatal(err)
		}
		a := &App{M: &Manifest{ID: "com.example.pay", Name: "Pay", Links: links, installed: true, dir: dir}, running: true, ready: true, out: make(chan outbound, 64)}
		s.c.apps = append(s.c.apps, a)
		return a
	}
	offered := func(a *App, link string) bool {
		t.Helper()
		defer drop(a)
		s.moved(linkShop)
		s.c.setForeground(s.page)
		if strings.HasPrefix(link, "https:") {
			s.moved(link)
		} else {
			s.blocked(link)
		}
		o, ok := overlayOf[*confirmOverlay](s.c)
		if !ok {
			return false
		}
		o.key(s.c, Key{Name: KeyEnter})
		l, opened := linkOpened(t, a)
		if !opened || l.URL != link {
			t.Fatalf("offered %s, then opened with %+v (%v)", link, l, opened)
		}
		return true
	}
	const link = "https://pay.example.com/kpay/o?order=kpay1.e30.AAAA"
	for _, c := range []struct {
		name string
		raw  []byte
	}{
		{"no grant", raw},
		{"a grant for another domain", grant(store, "example.com", "shop.example.com")},
		{"a grant from a store the phone does not trust", grant(stranger, "pay.example.com")},
	} {
		if offered(install(c.raw), link) {
			t.Errorf("%s: the https link was offered", c.name)
		}
		if !offered(install(c.raw), "examplepay:x") {
			t.Errorf("%s: the scheme was not offered", c.name)
		}
	}
	if !offered(install(grant(store, "pay.example.com")), link) {
		t.Error("a verified domain's link was not offered")
	}
	if !offered(install(storeReviewed(t, store, dev, raw)), link) {
		t.Error("the link of a domain the store backend's review verified was not offered")
	}

	s.c.cfg.DevApp = filepath.Join(tmp, "devapp")
	devApp := func() *App {
		a := &App{M: &Manifest{ID: "com.example.pay", Name: "Pay", Links: links, dir: s.c.cfg.DevApp}, running: true, ready: true, out: make(chan outbound, 64)}
		s.c.apps = append(s.c.apps, a)
		return a
	}
	if offered(devApp(), link) || !offered(devApp(), "examplepay:x") {
		t.Error("the developer's app: an https link offered, or its scheme not")
	}
}

// storeReviewed is raw as the store backend (appstore) publishes it once
// its staff passed the new app, the review having found the app with its
// developer's key in pay.example.com's pkg.LinksPath.
func storeReviewed(t *testing.T, store *pkg.Store, dev pkg.Developer, raw []byte) []byte {
	t.Helper()
	file, _ := json.Marshal(map[string]any{"apps": []map[string]string{{"id": "com.example.pay", "developer_key": dev.Cert.Pub}}})
	s := appstore.New(t.TempDir(), store, "token")
	s.LinksHTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		code, body := http.StatusNotFound, []byte{}
		if r.URL.String() == "https://pay.example.com"+pkg.LinksPath {
			code, body = http.StatusOK, file
		}
		return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
	})}
	ts := httptest.NewServer(s.Routes())
	defer ts.Close()
	do := func(method, path, auth string, body []byte) []byte {
		t.Helper()
		req, err := http.NewRequest(method, ts.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, out)
		}
		return out
	}
	reg, _ := json.Marshal(map[string]string{"name": dev.Cert.Name, "pub": dev.Cert.Pub, "kind": "company", "number": "91110108MA01ABCD2H"})
	do("POST", "/v1/developers", "", reg)
	do("POST", "/v1/admin/developers/"+dev.Cert.Name, "token", nil)
	do("POST", "/v1/submissions", "", raw)
	do("POST", "/v1/admin/reviews/com.example.pay/1.0", "token", []byte("{}"))
	return do("GET", "/v1/packages/com.example.pay/1.0", "", nil)
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The installer takes a manifest's links only as schemes that are not the
// web's or the system's, and https links of a domain, with a clean path,
// no port, query or wildcard; at most 8, none twice.
func TestLinkDeclarations(t *testing.T) {
	c := &Core{log: log.New(io.Discard, "", 0)}
	pack := func(links string) *pkg.Package {
		return &pkg.Package{Manifest: []byte(`{"id":"com.example.pay","name":"N","exec":"app","links":` + links + `}`),
			Files: []pkg.File{{Path: "app", Mode: 0o755}}}
	}
	for _, good := range []string{`[]`, `["examplepay:","https://pay.example.com/kpay","https://example.com","https://pay.example.com/a-b/c_d/"]`} {
		if _, err := c.checkPackage(pack(good)); err != nil {
			t.Errorf("%s refused: %v", good, err)
		}
	}
	nine := `["a1:","a2:","a3:","a4:","a5:","a6:","a7:","a8:","a9:"]`
	for _, bad := range []string{`["https:"]`, `["http:"]`, `["tel:"]`, `["sms:"]`, `["intent:"]`, `["javascript:"]`, `["x:"]`, `["Examplepay:"]`,
		`["example_pay:"]`, `["examplepay://"]`, `["examplepay:pay"]`, `["http://pay.example.com"]`, `["https://pay.example.com:8443/kpay"]`,
		`["https://pay.example.com/kpay?x=1"]`, `["https://pay.example.com/kpay#x"]`, `["https://pay.example.com/*"]`, `["https://*.example.com"]`,
		`["https://192.168.1.1/pay"]`, `["https://localhost/pay"]`, `["https://Pay.Example.com/kpay"]`, `["https://pay.example.com/a/../b"]`,
		`["https://pay.example.com//kpay"]`, `["https://pay.example.com/k%20pay"]`, `["https://user@pay.example.com/"]`, `["https://pay.example.com."]`,
		`["examplepay:","examplepay:"]`, nine} {
		if _, err := c.checkPackage(pack(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}
