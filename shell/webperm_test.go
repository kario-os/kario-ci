package shell

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// A page's key is its origin in words of no language: the scheme, the host
// in lower case and a port other than the scheme's, with no "/" (an
// identity's origin holds none). People read it in their language, with
// the scheme only where the page is not secure. Only http(s) pages with a
// host have one; a mini-program's origin is no page's.
func TestWebOriginKeys(t *testing.T) {
	for raw, want := range map[string]string{
		"https://Maps.Example:443/a?b#c":  "https:maps.example",
		"https://user:pw@maps.example/":   "https:maps.example",
		"https://maps.example:8443/":      "https:maps.example:8443",
		"http://maps.example:80/":         "http:maps.example",
		"http://[::1]:8080/":              "http:[::1]:8080",
		"http://localhost:8791/web-test/": "http:localhost:8791",
		"ftp://maps.example/":             "",
		"https:maps.example":              "",
	} {
		o := webOrigin(raw)
		if o != want {
			t.Errorf("webOrigin(%q) = %q, want %q", raw, o, want)
		}
		if u := webOriginURL(o); o != "" && (u == nil || webOrigin(u.String()) != o) {
			t.Errorf("%q is not read back as a page's origin: %v", o, u)
		}
	}
	for _, o := range []string{"Coffee", "mp:com.example.mini", "https:", "https://maps.example", "https:Maps.example", "https:maps.example:443", "https:maps.example/a",
		"Asks to use (granted to \u201cWeb\u201d):"} {
		if u := webOriginURL(o); u != nil {
			t.Errorf("%q taken for a page's origin: %v", o, u)
		}
	}
	for o, secure := range map[string]bool{
		"https:maps.example": true, "http:127.0.0.1:8791": true, "http:127.1.2.3": true, "http:[::1]:8080": true, "http:localhost": true,
		"http:app.localhost:8080": true, "http:maps.example": false, "http:127.0.0.1.example": false, "http:localhost.example": false,
		"http:10.0.2.2:8791": false, "Coffee": false,
	} {
		if webSecure(o) != secure {
			t.Errorf("webSecure(%q) = %v, want %v", o, !secure, secure)
		}
	}
	for o, want := range map[string]string{
		"https:maps.example":      tr.T("Web page %s", "maps.example"),
		"https:maps.example:8443": tr.T("Web page %s", "maps.example:8443"),
		"http:127.0.0.1:8791":     tr.T("Web page %s", "127.0.0.1:8791"),
		"http:maps.example":       tr.T("Web page %s", "http://maps.example"),
		"Coffee":                  "Coffee",
	} {
		if got := originName(o); got != want {
			t.Errorf("originName(%q) = %q, want %q", o, got, want)
		}
	}
	for _, l := range i18n.Languages() {
		words := tr.In(l.ID).T("Web page %s", "Maps.Example:8443")
		if o, ok := oldWebOrigin(words); !ok || o != "https:maps.example:8443" {
			t.Errorf("%s: the old origin %q is %q (%v), want the https page's", l.ID, words, o, ok)
		}
		for _, host := range []string{"", "a/b", "a b", "a@b"} {
			if o, ok := oldWebOrigin(tr.In(l.ID).T("Web page %s", host)); ok {
				t.Errorf("%s: %q taken for an old page's origin: %q", l.ID, host, o)
			}
		}
	}
	if o, ok := oldWebOrigin("Coffee"); ok {
		t.Errorf("a mini-program's origin taken for an old page's: %q", o)
	}
}

// On a development image with the apps in network namespaces of their own
// the stand-ins for app servers serve their pages on the phone's service
// address, which is the phone's own as the loopback is: such a page is a
// secure one to the Shell, named without its scheme. With the switch off
// (the address would be anybody's on the way out) or on a user image it
// is not, nor is another address beside it.
func TestWebSecureServiceAddr(t *testing.T) {
	oldNets, oldImage := appNets, testImage
	t.Cleanup(func() { appNets, testImage = oldNets, oldImage })
	host := svc.ServiceAddr + ":8791"
	for _, c := range []struct{ on, dev, secure bool }{{false, true, false}, {true, false, false}, {true, true, true}} {
		appNets = func() bool { return c.on }
		testImage = func() error {
			if c.dev {
				return nil
			}
			return errors.New("a user image")
		}
		name := tr.T("Web page %s", "http://"+host)
		if c.secure {
			name = tr.T("Web page %s", host)
		}
		if got, n := webSecure("http:"+host), originName("http:"+host); got != c.secure || n != name {
			t.Errorf("switch on %v, a development image %v: secure %v, named %q; want %v, %q", c.on, c.dev, got, n, c.secure, name)
		}
		if webSecure("http:100.115.91.2:8791") {
			t.Errorf("switch on %v, a development image %v: the address beside the service address is secure", c.on, c.dev)
		}
	}
}

// A page without a secure connection (http, but on the phone's own
// loopback) gets none of the capabilities pages may call, and no dialog
// asks for it: browsers keep them to secure contexts, and what such a page
// says anyone on the way may have written. The test server's loopback page
// is asked for, under its own key.
func TestWebInsecurePageRefused(t *testing.T) {
	r := webMapsGranted(t)
	c := r.c
	r.send(t, `{"t":"state","view":1,"url":"http://maps.example/","title":"Maps","origin":"http://maps.example"}`)
	for i, capName := range []string{ui.CapLocationGet, ui.CapShareOpen, ui.CapClipboardSet, ui.CapAuthConfirm} {
		m := webAsk(t, r, i+1, capName, "http://maps.example", 5*time.Second)
		if err, _ := m["error"].(string); m == nil || m["ok"] != false || !strings.Contains(err, "https") {
			t.Errorf("%s of http://maps.example: %v, want it refused for want of https", capName, m)
		}
	}
	if webDialogUp(t, c) {
		t.Error("an insecure page brought up a permission dialog")
	}
	r.send(t, `{"t":"state","view":1,"url":"http://127.0.0.1:8791/web-test/map/","title":"Map","origin":"http://127.0.0.1:8791"}`)
	if m := webAsk(t, r, 9, ui.CapLocationGet, "http://127.0.0.1:8791", 300*time.Millisecond); m != nil {
		t.Fatalf("the loopback page's call was answered at once: %v, want the user asked", m)
	}
	webConsent(t, c, KeyEnter)
	if m := webAnswer(r, 9, 5*time.Second); m == nil || m["ok"] != true {
		t.Fatalf("the loopback page's call the user allowed: %v", m)
	}
	onLoopIn(t, c, "the grant", func() {
		if got := c.broker.perms[r.a.M.ID+"/http:127.0.0.1:8791"][ui.PermLocation]; got != "granted" {
			t.Errorf("the loopback page's grant: %v", c.broker.perms)
		}
	})
}

// An app does not name a web page's origin itself: a request whose origin
// reads as one is refused, so the app's own content takes no page's grant
// (that origin is the Shell's to give, webCall). Nor one pages had until
// 2026-12-18, under which the app would make grants or keys that then move
// to a page's. A mini-program's origin is the app's to name, as before.
func TestAppNamesNoWebOrigin(t *testing.T) {
	maps := locApp("com.example.maps")
	lt := newLocTest(t, maps)
	lt.c.fg = maps
	lt.grant(maps, "granted")
	lt.c.broker.perms[maps.M.ID+"/https:maps.example"] = map[string]string{ui.PermLocation: "granted"}
	for _, origin := range []string{"https:maps.example", "http:127.0.0.1:8791",
		tr.In(i18n.SimplifiedChinese).T("Web page %s", "maps.example"), tr.In(i18n.English).T("Web page %s", "maps.example")} {
		lt.c.broker.handle(maps, ui.Msg{T: ui.MsgReq, Req: 7, Cap: ui.CapLocationGet, Origin: origin})
		if r := lt.reply(maps); r.OK || !strings.Contains(r.Err, "web page") || len(lt.c.overlays) != 0 {
			t.Errorf("origin %q: %+v, want it refused", origin, r)
		}
	}
	lt.c.broker.handle(maps, ui.Msg{T: ui.MsgReq, Req: 8, Cap: ui.CapLocationGet, Origin: "mp:com.example.mini"})
	if o := lt.dialog(); o.web || o.origin != "mp:com.example.mini" {
		t.Errorf("the mini-program's dialog: %+v", o)
	}
}

// A page's dialog gives why its host lets pages ask (the host's purpose:
// a page names none), beside the page, on the text and pixel renderers;
// a mini-program's gives the one its host passed on for it.
func TestWebDialogGivesItsHostsPurpose(t *testing.T) {
	c := textCore(t)
	host := &App{M: &Manifest{ID: "com.example.browser", Name: "Browser", Permissions: []string{ui.PermLocation},
		Purposes: map[string]string{ui.PermLocation: "Tell pages that ask where you are"}}}
	page := &permOverlay{app: host, origin: "https:maps.example", perms: []string{ui.PermLocation}, yes: true, location: true, web: true}
	mini := &permOverlay{app: host, origin: "Coffee", purposes: map[string]string{ui.PermLocation: "Find the nearest shop"}, perms: []string{ui.PermLocation},
		yes: true, location: true}
	for _, tc := range []struct {
		o        *permOverlay
		why, not string
	}{{page, "Tell pages that ask where you are", "Find"}, {mini, "Find the nearest shop", "Tell pages"}} {
		want := tr.T("%s: %s", permLabel(ui.PermLocation), tc.why)
		if got := tc.o.label(ui.PermLocation); got != want {
			t.Errorf("%s: the label %q, want %q", tc.o.origin, got, want)
		}
		can := cv.New(60, 24, cv.Style{})
		c.cfg.W, c.cfg.H = 60, 24
		tc.o.render(c, can)
		if screen := can.Plain(); !strings.Contains(screen, want) || !strings.Contains(screen, originName(tc.o.origin)) || strings.Contains(screen, tc.not) {
			t.Errorf("%s: the dialog shows\n%s", tc.o.origin, screen)
		}
		if f := tc.o.frame(c); len(f.Items) != 1 || f.Items[0].Text != want {
			t.Errorf("%s: the pixel renderers' items %+v", tc.o.origin, f.Items)
		}
	}
}

// A page may be allowed a permission this time only (Android's "Only this
// time", the browsers' "Allow this time"): nothing is written, Settings
// still says Ask, and the page keeps it while a view of its host shows a
// page of its site. Its page going to another site, its view closing or
// its web process ending takes it back; the next call asks again. The
// location so allowed is the precise one.
func TestWebThisTimeOnly(t *testing.T) {
	c := loopCore(t, t.TempDir())
	r := newWebRig(t, c)
	key := permKey(r.a, "https:maps.example")
	maps := `{"t":"state","view":1,"url":"https://maps.example/","title":"Maps","origin":"https://maps.example"}`
	onLoopIn(t, c, "the location", func() {
		r.a.M.Permissions = []string{ui.PermLocation}
		c.locInit()
		c.loc.last, c.loc.lastAt = beijing, time.Now()
	})
	allowOnce := func(id int) {
		t.Helper()
		if m := webAsk(t, r, id, ui.CapLocationGet, "https://maps.example", 300*time.Millisecond); m != nil {
			t.Fatalf("call %d answered before the user was asked: %v", id, m)
		}
		onLoopIn(t, c, "the dialog", func() {
			o, ok := overlayOf[*permOverlay](c)
			if !ok {
				t.Errorf("call %d: no dialog", id)
				return
			}
			want := []string{tr.T("Precise"), tr.T("Approximate"), tr.T("This time only"), tr.T("Deny")}
			if names, sel := o.choices(); !slices.Equal(names, want) || sel != 0 {
				t.Errorf("the answers %q, %d selected", names, sel)
			}
			if f := o.frame(c); !slices.Equal(f.Choices, want) || f.Choice != 0 {
				t.Errorf("the pixel renderers' answers %q, %d selected", f.Choices, f.Choice)
			}
			o.key(c, Named(KeyRight))
			o.key(c, Named(KeyRight))
			if _, sel := o.choices(); sel != 2 || !o.thisTime || !o.yes {
				t.Errorf("Right twice: %d selected", sel)
			}
			o.key(c, Named(KeyEnter))
		})
		m := webAnswer(r, id, 5*time.Second)
		if res, _ := m["result"].(map[string]any); m == nil || m["ok"] != true || res["lat"] != beijing.Lat || res["approximate"] == true {
			t.Fatalf("call %d allowed this time: %v, want the precise location", id, m)
		}
	}
	once := func(want bool) {
		t.Helper()
		onLoopIn(t, c, "the grant", func() {
			if c.broker.once[key][ui.PermLocation] != want || c.broker.perms[key][ui.PermLocation] != "" || c.settings.LocationApprox[key] {
				t.Errorf("this time only %v, want %v; kept %v, approximate %v", c.broker.once, want, c.broker.perms[key], c.settings.LocationApprox)
			}
		})
	}

	r.send(t, maps)
	allowOnce(1)
	once(true)
	if raw, err := os.ReadFile(c.broker.path); err == nil && strings.Contains(string(raw), "maps.example") {
		t.Errorf("written: %s", raw)
	}
	if m := webAsk(t, r, 2, ui.CapLocationGet, "https://maps.example", 5*time.Second); m == nil || m["ok"] != true {
		t.Fatalf("the page's next call: %v, want the location", m)
	}

	r.send(t, `{"t":"state","view":1,"url":"https://evil.example/","title":"Evil","origin":"https://evil.example"}`, maps)
	r.sync(t)
	once(false)
	allowOnce(3)
	onLoopIn(t, c, "closing the view", func() { c.closeWebView(r.wv) })
	once(false)
	onLoopIn(t, c, "the view again", func() { c.webviews[r.wv.key] = r.wv })
	allowOnce(4)
	r.end(t)
	once(false)
}

// Settings' rows name a page as people read it, in the language in use,
// with the scheme where the page is not secure; the row's key, which
// perm.set takes, is in no language's words.
func TestWebPermissionRowsNameThePage(t *testing.T) {
	browser, sys := locApp("com.example.browser"), settingsApp()
	browser.M.Name = "Browser"
	lt := newLocTest(t, browser, sys)
	p := lt.c.broker.perms
	p[browser.M.ID+"/https:maps.example"] = map[string]string{ui.PermLocation: "granted"}
	p[browser.M.ID+"/http:127.0.0.1:8791"] = map[string]string{ui.PermLocation: "denied"}
	p[browser.M.ID+"/http:news.example"] = map[string]string{ui.PermLocation: "denied"}
	lt.req(sys, ui.CapPermList, nil)
	var list []ui.PermEntry
	_ = json.Unmarshal(lt.reply(sys).Data, &list)
	names := map[string]string{}
	for _, e := range list {
		names[e.App] = e.Name
	}
	for key, host := range map[string]string{"https:maps.example": "maps.example", "http:127.0.0.1:8791": "127.0.0.1:8791", "http:news.example": "http://news.example"} {
		if got, want := names[browser.M.ID+"/"+key], tr.T("%s “%s”", "Browser", tr.T("Web page %s", host)); got != want {
			t.Errorf("the row of %s: %q, want %q", key, got, want)
		}
	}
	if r := lt.permSet(sys, browser.M.ID+"/https:maps.example", ui.PermLocation, "ask"); !r.OK || p[browser.M.ID+"/https:maps.example"][ui.PermLocation] != "" {
		t.Errorf("Ask next time: %+v, grants %v", r, p)
	}
}

// On the narrowest screen each answer of a page's dialog shows whole, in
// each language, side by side where they fit and else one under another,
// with the host's purpose and the note on precision.
func TestWebDialogFits(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	c := textCore(t)
	c.cfg.W, c.cfg.H = 36, 20
	host := &App{M: &Manifest{ID: "com.example.browser", Name: "Browser", Permissions: []string{ui.PermLocation},
		Purposes: map[string]string{ui.PermLocation: "Where"}}}
	for _, lang := range []string{i18n.English, i18n.SimplifiedChinese, i18n.TraditionalChinese, i18n.Spanish} {
		i18n.SetLang(lang)
		for _, o := range []*permOverlay{{app: host, origin: "https:maps.example", perms: []string{ui.PermLocation}, yes: true, location: true, web: true},
			{app: host, origin: "https:maps.example", perms: []string{ui.PermLocation}, yes: true, location: true, approxOnly: true, approx: true, web: true}} {
			can := cv.New(36, 20, cv.Style{})
			o.render(c, can)
			screen := can.Plain()
			names, _ := o.choices()
			for _, name := range names {
				if !strings.Contains(screen, " "+name+" ") {
					t.Errorf("%s: %q cut or covered:\n%s", lang, name, screen)
				}
			}
			for _, want := range []string{o.note(), tr.T("%s: %s", permLabel(ui.PermLocation), "Where")} {
				if !strings.Contains(screen, want) {
					t.Errorf("%s: %q not on the screen:\n%s", lang, want, screen)
				}
			}
		}
	}
}
