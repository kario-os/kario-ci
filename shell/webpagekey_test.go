package shell

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

const webPayPrompt, webPayload = "Pay Morning Light Cafe 18.00", `{"amount":1800}`

// webKeysCore is webStateCore with phone-keystored on ks, the store in
// state, up before the Shell starts (setup, if any, run before that), and
// a rig showing a page of com.test.web, which may use keys.
func webKeysCore(t *testing.T, state string, ks *keystore.Store, setup func(*webKeystored)) (*webRig, *webKeystored) {
	t.Helper()
	apps := t.TempDir()
	_ = os.MkdirAll(filepath.Join(apps, "web"), 0o755)
	_ = os.WriteFile(filepath.Join(apps, "web", "manifest.json"), []byte(`{"id": "com.test.web", "name": "Web", "exec": "true"}`), 0o644)
	run, err := os.MkdirTemp("", "webkeys-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	k := serveWebKeystored(t, ks, run)
	if setup != nil {
		setup(k)
	}
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, AppBinDir: t.TempDir(), RunDir: run, StateDir: state, Log: testLog(t)})
	if err != nil {
		t.Fatal(err)
	}
	runLoop(t, c)
	r := newWebRig(t, c)
	onLoopIn(t, c, "the page's host", func() { r.a.M.Permissions = []string{ui.PermKeystore} })
	return r, k
}

// seedWebGrants writes perms.json as a Shell of before 2026-12-18 left it.
func seedWebGrants(t *testing.T, state string, perms map[string]map[string]string) {
	t.Helper()
	raw, _ := json.Marshal(perms)
	if err := statefile.WriteKeep(filepath.Join(state, "shell", "perms.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// webConfirmAnswer has the view show a page of origin, which confirms a
// payment with its key "pay", the user typing the payment PIN; the answer
// the page gets.
func webConfirmAnswer(t *testing.T, r *webRig, id int, origin string) map[string]any {
	t.Helper()
	r.send(t, fmt.Sprintf(`{"t":"state","view":1,"url":%q,"title":"Pay","origin":%q}`, origin+"/", origin),
		fmt.Sprintf(`{"t":"call","view":1,"id":%d,"cap":%q,"args":{"key":"pay","prompt":%q,"payload":%q},"origin":%q}`,
			id, ui.CapAuthConfirm, webPayPrompt, webPayload, origin))
	typed := false
	for end := time.Now().Add(5 * time.Second); !typed && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		onLoopIn(t, r.c, "the confirmation", func() {
			if o, ok := overlayOf[*authOverlay](r.c); ok {
				o.submit(keystore.DefaultPIN)
				typed = true
			}
		})
	}
	if !typed {
		t.Fatalf("%s: no confirmation on the screen in 5 s", origin)
	}
	return webAnswer(r, id, 10*time.Second)
}

// webConfirm is webConfirmAnswer's proof, which the page must get.
func webConfirm(t *testing.T, r *webRig, id int, origin string) *ui.KeyProof {
	t.Helper()
	m := webConfirmAnswer(t, r, id, origin)
	if m == nil || m["ok"] != true {
		t.Fatalf("%s's confirmation: %v", origin, m)
	}
	raw, _ := json.Marshal(m["result"])
	var p ui.KeyProof
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	return &p
}

// A key a page made for auth.confirm while the phone spoke Simplified
// Chinese, kept under the page's name in Chinese, is the key the page
// confirms with once the update moved its grants to its origin, and still
// once the phone speaks English: the site that enrolled its public half
// knows it. Before, the page got a new key there, its site asked it to
// enrol again, and the old key stayed where nothing reached it.
func TestWebPageKeyOutlivesTheUpdate(t *testing.T) {
	state := t.TempDir()
	ks, err := keystore.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	old := "com.test.web/" + tr.In(i18n.SimplifiedChinese).T("Web page %s", "maps.example")
	was, _, err := ks.Confirm(old, "pay", "", webPayPrompt, webPayload, keystore.DefaultPIN)
	if err != nil {
		t.Fatal(err)
	}
	seedWebGrants(t, state, map[string]map[string]string{old: {ui.PermLocation: "granted"}})
	r, _ := webKeysCore(t, state, ks, nil)
	root, err := keystore.LoadRootPub(keystore.RootPubPath(state))
	if err != nil {
		t.Fatal(err)
	}
	const page = "com.test.web/https:maps.example"
	p := webConfirm(t, r, 1, "https://maps.example")
	if err := keystore.VerifyConfirm(root, p, page, "pay", webPayPrompt, webPayload); err != nil || p.AppPub != was.AppPub {
		t.Fatalf("after the update the page confirms as %s (%v) with a new key: %v", p.AppID, err, p.AppPub != was.AppPub)
	}
	onLoopIn(t, r.c, "switching to English", func() {
		r.c.settings.Language = i18n.English
		r.c.applyLocale()
	})
	if p := webConfirm(t, r, 2, "https://maps.example"); p.AppPub != was.AppPub || p.AppID != page {
		t.Errorf("in English the page confirms as %s with a new key: %v", p.AppID, p.AppPub != was.AppPub)
	}
}

// The old name said no scheme: a key kept under it moves to the https page
// of its host, as its grants did, never to an http page, which anyone on
// the network's way may stand in for. The test server's http page on the
// phone's own loopback (a secure context, which may use keys) gets a key of
// its own, the https page of that host and port the old one; an http page
// of a site whose grants moved is refused keys, its https page has the old
// one. Before, the https pages got new keys.
func TestWebHTTPPageKeyStaysWithTheHTTPSPage(t *testing.T) {
	state := t.TempDir()
	ks, err := keystore.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	confirm := func(id string) string {
		t.Helper()
		p, _, err := ks.Confirm(id, "pay", "", webPayPrompt, webPayload, keystore.DefaultPIN)
		if err != nil {
			t.Fatal(err)
		}
		return p.AppPub
	}
	local := confirm("com.test.web/" + tr.In(i18n.SimplifiedChinese).T("Web page %s", "127.0.0.1:8791"))
	intranetOld := "com.test.web/" + tr.In(i18n.TraditionalChinese).T("Web page %s", "intranet.example")
	intranet := confirm(intranetOld)
	seedWebGrants(t, state, map[string]map[string]string{intranetOld: {ui.PermCamera: "granted"}})
	r, _ := webKeysCore(t, state, ks, nil)
	if p := webConfirm(t, r, 1, "http://127.0.0.1:8791"); p.AppPub == local || p.AppID != "com.test.web/http:127.0.0.1:8791" {
		t.Errorf("the loopback http page confirms as %s, with the old key: %v", p.AppID, p.AppPub == local)
	}
	if p := webConfirm(t, r, 2, "https://127.0.0.1:8791"); p.AppPub != local {
		t.Errorf("the https page of the same host and port confirms as %s with a new key", p.AppID)
	}
	r.send(t, `{"t":"state","view":1,"url":"http://intranet.example/","title":"Intranet","origin":"http://intranet.example"}`)
	if m := webAsk(t, r, 3, ui.CapAuthConfirm, "http://intranet.example", 5*time.Second); m == nil || m["ok"] != false {
		t.Errorf("http://intranet.example's confirmation: %v, want it refused", m)
	}
	if p := webConfirm(t, r, 4, "https://intranet.example"); p.AppPub != intranet {
		t.Errorf("https://intranet.example confirms as %s with a new key", p.AppID)
	}
}
