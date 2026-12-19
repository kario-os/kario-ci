package keystored

import (
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The Shell moves a web page's keys from its identity of before
// 2026-12-18 to its origin's: the key confirms, under the new identity,
// with the public half it had, and phone-keystored says what moved. A
// move from the app's own identity is refused.
func TestRenameOverTheSocket(t *testing.T) {
	state := t.TempDir()
	k := startKeystored(t, state, "")
	const host, prompt, payload = "com.test.web", "Pay 1", `{"amount":100}`
	from, to := host+"/\u7f51\u9875 maps.example", host+"/https:maps.example"
	confirm := func(id string) *ui.KeyProof {
		t.Helper()
		var p ui.KeyProof
		if err := k.call(svc.KeyConfirm, map[string]string{"app": id, "key": "pay", "prompt": prompt, "payload": payload, "pin": keystore.DefaultPIN}, &p); err != nil {
			t.Fatalf("confirm as %s: %v", id, err)
		}
		return &p
	}
	was := confirm(from)
	var res struct{ Moved []string }
	if err := k.call(svc.KeyRename, map[string]string{"app": from, "to": to}, &res); err != nil || !slices.Equal(res.Moved, []string{"pay"}) {
		t.Fatalf("rename: %v %v", res.Moved, err)
	}
	p := confirm(to)
	root, err := keystore.LoadRootPub(keystore.RootPubPath(state))
	if err != nil {
		t.Fatal(err)
	}
	if err := keystore.VerifyConfirm(root, p, to, "pay", prompt, payload); err != nil || p.AppPub != was.AppPub {
		t.Fatalf("the moved key: %v (the same key: %v)", err, p.AppPub == was.AppPub)
	}
	if !strings.Contains(k.log.String(), "keys [pay] moved to "+to) {
		t.Errorf("the log does not say what moved:\n%s", k.log.String())
	}
	if err := k.call(svc.KeyRename, map[string]string{"app": host, "to": to}, &res); err == nil {
		t.Error("moved the app's own keys to an origin")
	}
}
