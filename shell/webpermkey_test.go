package shell

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// webAsk is the page's call of capName as origin's, and the Shell's answer
// within wait, nil for none.
func webAsk(t *testing.T, r *webRig, id int, capName, origin string, wait time.Duration) map[string]any {
	t.Helper()
	r.send(t, fmt.Sprintf(`{"t":"call","view":1,"id":%d,"cap":%q,"args":{},"origin":%q}`, id, capName, origin))
	return webAnswer(r, id, wait)
}

// webConsent waits for the permission dialog and answers it with keys.
func webConsent(t *testing.T, c *Core, keys ...string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		var up bool
		onLoopIn(t, c, "the permission dialog", func() {
			o, ok := overlayOf[*permOverlay](c)
			if up = ok; ok {
				for _, k := range keys {
					o.key(c, Named(k))
				}
			}
		})
		if up {
			return
		}
	}
	t.Fatal("no permission dialog in 5 s")
}

// webDialogUp says whether a permission dialog is on the screen.
func webDialogUp(t *testing.T, c *Core) bool {
	var up bool
	onLoopIn(t, c, "the overlays", func() { _, up = overlayOf[*permOverlay](c) })
	return up
}

// A page's grant given while the phone spoke Simplified Chinese still
// applies once it speaks English. Grants were kept under the words "Web
// page <host>" of the language in force: after the switch the page was
// asked again, and the answer given in Chinese was left behind.
func TestWebGrantOutlivesALanguageSwitch(t *testing.T) {
	if !alone(t) {
		return
	}
	c := loopCore(t, t.TempDir())
	r := newWebRig(t, c)
	speak := func(lang string) {
		onLoopIn(t, c, "switching the language", func() {
			c.settings.Language = lang
			c.applyLocale()
			c.loc.last, c.loc.lastAt = beijing, time.Now()
		})
	}
	onLoopIn(t, c, "the location", func() {
		r.a.M.Permissions = []string{ui.PermLocation}
		c.locInit()
	})
	speak(i18n.SimplifiedChinese)
	r.send(t, `{"t":"state","view":1,"url":"https://maps.example/","title":"Maps","origin":"https://maps.example"}`)
	if m := webAsk(t, r, 1, ui.CapLocationGet, "https://maps.example", 300*time.Millisecond); m != nil {
		t.Fatalf("answered before the user was asked: %v", m)
	}
	webConsent(t, c, KeyEnter)
	if m := webAnswer(r, 1, 5*time.Second); m == nil || m["ok"] != true {
		t.Fatalf("the call the user allowed: %v", m)
	}
	speak(i18n.English)
	if m := webAsk(t, r, 2, ui.CapLocationGet, "https://maps.example", 3*time.Second); m == nil || m["ok"] != true {
		t.Fatalf("after the switch to English: %v (asked again: %v), want the location the user gave", m, webDialogUp(t, c))
	}
}

// An http page is not the https page of its host. What the user gave
// https://maps.example is not given to http://maps.example, whose content
// anyone on the way may have written, nor is what the user gave the test
// server's http page given to an https one of the same host and port. Both
// pages of a host were the one "Web page <host>".
func TestWebHTTPPageGetsNotTheHTTPSGrant(t *testing.T) {
	r := webMapsGranted(t)
	c := r.c
	r.send(t, `{"t":"state","view":1,"url":"http://maps.example/","title":"Maps","origin":"http://maps.example"}`)
	if m := webAsk(t, r, 1, ui.CapLocationGet, "http://maps.example", 5*time.Second); m == nil || m["ok"] != false {
		t.Errorf("http://maps.example's call: %v, want it refused", m)
	}
	if webDialogUp(t, c) {
		t.Errorf("http://maps.example's call brought up a permission dialog")
	}
	r.send(t, `{"t":"state","view":1,"url":"https://maps.example/","title":"Maps","origin":"https://maps.example"}`)
	if m := webAsk(t, r, 2, ui.CapLocationGet, "https://maps.example", 5*time.Second); m == nil || m["ok"] != true {
		t.Errorf("https://maps.example's call: %v, want the location the user gave it", m)
	}

	onLoopIn(t, c, "granting the test server's page", func() {
		c.broker.perms[permKey(r.a, webOrigin("http://127.0.0.1:8791/"))] = map[string]string{ui.PermLocation: "granted"}
		c.loc.lastAt = time.Now()
	})
	r.send(t, `{"t":"state","view":1,"url":"https://127.0.0.1:8791/","title":"Maps","origin":"https://127.0.0.1:8791"}`)
	if m := webAsk(t, r, 3, ui.CapLocationGet, "https://127.0.0.1:8791", 300*time.Millisecond); m != nil {
		t.Errorf("https://127.0.0.1:8791's call was answered at once: %v, want the user asked", m)
	}
	webConsent(t, c, KeyEsc)
	r.send(t, `{"t":"state","view":1,"url":"http://127.0.0.1:8791/","title":"Maps","origin":"http://127.0.0.1:8791"}`)
	if m := webAsk(t, r, 4, ui.CapLocationGet, "http://127.0.0.1:8791", 5*time.Second); m == nil || m["ok"] != true {
		t.Errorf("http://127.0.0.1:8791's call: %v, want the location the user gave it", m)
	}
}

// webStateCore is loopCore on the state directory state, with the app
// com.test.web installed in the image.
func webStateCore(t *testing.T, state string) *Core {
	t.Helper()
	apps := t.TempDir()
	_ = os.MkdirAll(filepath.Join(apps, "web"), 0o755)
	_ = os.WriteFile(filepath.Join(apps, "web", "manifest.json"), []byte(`{"id": "com.test.web", "name": "Web", "exec": "true"}`), 0o644)
	run, err := os.MkdirTemp("", "webperm-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, AppBinDir: t.TempDir(), RunDir: run, StateDir: state, Log: testLog(t)})
	if err != nil {
		t.Fatal(err)
	}
	runLoop(t, c)
	return c
}

// What was kept under a page's old key, "<app>/" and the words "Web page
// <host>" in the language then in force (each catalog's), moves to the
// page's origin as the Shell starts: to its https page's, the old key
// naming no scheme (an http page asks again). The grants go, written at
// once, and with them when each was last used, the location's precision
// and what the check of unused apps took back. Two old keys of one origin
// meet with a refusal of either standing. A mini-program's key stays.
func TestWebOldGrantKeysMoved(t *testing.T) {
	state := t.TempDir()
	old := func(lang, host string) string { return "com.test.web/" + tr.In(lang).T("Web page %s", host) }
	seed := func(name string, v any, write func(string, []byte, os.FileMode) error) {
		raw, _ := json.Marshal(v)
		path := filepath.Join(state, "shell", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := write(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	seed("perms.json", map[string]map[string]string{
		old(i18n.SimplifiedChinese, "maps.example"):       {ui.PermLocation: "granted"},
		old(i18n.TraditionalChinese, "shop.example:8443"): {ui.PermCamera: "granted"},
		old(i18n.Spanish, "news.example"):                 {ui.PermLocation: "granted", ui.PermMicrophone: "denied"},
		old(i18n.English, "news.example"):                 {ui.PermLocation: "denied"},
		"com.test.web/Coffee":                             {ui.PermCamera: "granted"},
	}, statefile.WriteKeep)
	seed("perm-usage.json", map[string]map[string]permUse{old(i18n.SimplifiedChinese, "maps.example"): {ui.PermLocation: {Last: 1000, Count: 2}}}, statefile.Write)
	seed("settings.json", map[string]any{"location_approximate": map[string]bool{old(i18n.Spanish, "news.example"): true}}, statefile.Write)
	seed("app-use.json", map[string]any{"opened": map[string]int64{}, "reset": map[string]map[string]int64{old(i18n.TraditionalChinese, "shop.example:8443"): {ui.PermCamera: 5000}}},
		statefile.Write)

	c := webStateCore(t, state)
	want := map[string]map[string]string{
		"com.test.web/https:maps.example":      {ui.PermLocation: "granted"},
		"com.test.web/https:shop.example:8443": {ui.PermCamera: "granted"},
		"com.test.web/https:news.example":      {ui.PermLocation: "denied", ui.PermMicrophone: "denied"},
		"com.test.web/Coffee":                  {ui.PermCamera: "granted"},
	}
	onLoopIn(t, c, "the records", func() {
		if !reflect.DeepEqual(c.broker.perms, want) {
			t.Errorf("grants %v, want %v", c.broker.perms, want)
		}
		if u := c.broker.usage["com.test.web/https:maps.example"][ui.PermLocation]; u == nil || u.Last != 1000 || u.Count != 2 {
			t.Errorf("the use of the location: %v", c.broker.usage)
		}
		if approx := c.settings.LocationApprox; len(approx) != 1 || !approx["com.test.web/https:news.example"] {
			t.Errorf("the approximate location: %v", approx)
		}
		if reset := c.appUse().Reset; len(reset) != 1 || reset["com.test.web/https:shop.example:8443"][ui.PermCamera] != 5000 {
			t.Errorf("what the check of unused apps took back: %v", reset)
		}
	})
	var saved map[string]map[string]string
	if _, err := statefile.ReadJSON(filepath.Join(state, "shell", "perms.json"), &saved); err != nil || !reflect.DeepEqual(saved, want) {
		t.Errorf("perms.json: %v (%v), want %v", saved, err, want)
	}
}
