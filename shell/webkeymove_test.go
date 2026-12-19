package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// webKeystored is phone-keystored as web pages' keys need it, on a real
// store: the lock and payment PIN's status, sign, confirm and rename.
// fail has rename answer that the credential class is locked; renames
// counts its calls.
type webKeystored struct {
	fail    atomic.Bool
	renames atomic.Int32
}

func serveWebKeystored(t *testing.T, ks *keystore.Store, run string) *webKeystored {
	t.Helper()
	k := &webKeystored{}
	sock := filepath.Join(run, svc.KeystoredSock)
	go wire.Serve(sock, func(method string, params json.RawMessage) (any, error) {
		var p struct{ App, Key, Alg, Prompt, Payload, PIN, To string }
		_ = json.Unmarshal(params, &p)
		switch method {
		case keystore.MethodLockStatus:
			return ks.LockStatus(), nil
		case keystore.MethodPayStatus:
			return ks.PayStatus(), nil
		case svc.KeySign:
			return ks.Sign(p.App, p.Key, p.Alg, p.Payload)
		case svc.KeyConfirm:
			proof, r, err := ks.Confirm(p.App, p.Key, p.Alg, p.Prompt, p.Payload, p.PIN)
			if errors.Is(err, keystore.ErrWrongPIN) {
				return nil, fmt.Errorf("wrong_pin:%d", r.Left)
			}
			return proof, err
		case svc.KeyRename:
			k.renames.Add(1)
			if k.fail.Load() {
				return nil, keystore.ErrCredentialLocked
			}
			moved, err := ks.Rename(p.App, p.To)
			return map[string][]string{"moved": moved}, err
		}
		return nil, errors.New("unknown method " + method)
	})
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(sock); err == nil {
			return k
		}
		if time.Now().After(end) {
			t.Fatal("phone-keystored's socket not up in 5 s")
		}
	}
}

// webKeysOwed waits up to 5 s for the Shell to owe phone-keystored no
// move of web pages' keys; whether it does.
func webKeysOwed(state string) bool {
	path := filepath.Join(state, "shell", "web-keys.json")
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

// The moves the grants' found at the update are made as the Shell starts,
// with no page calling: the keys of two old identities of one page, each
// under the words of another language, are the page's after, and the old
// identities have none left.
func TestWebKeysMovedAtStart(t *testing.T) {
	state := t.TempDir()
	ks, err := keystore.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	zh := "com.test.web/" + tr.In(i18n.SimplifiedChinese).T("Web page %s", "maps.example")
	es := "com.test.web/" + tr.In(i18n.Spanish).T("Web page %s", "maps.example")
	sign := func(id, alias string) string {
		t.Helper()
		p, err := ks.Sign(id, alias, "", "x")
		if err != nil {
			t.Fatal(err)
		}
		return p.AppPub
	}
	pay, login := sign(zh, "pay"), sign(es, "login")
	seedWebGrants(t, state, map[string]map[string]string{zh: {ui.PermLocation: "granted"}, es: {ui.PermCamera: "denied"}})
	_, k := webKeysCore(t, state, ks, nil)
	if webKeysOwed(state) || k.renames.Load() == 0 {
		t.Fatalf("the moves are still owed 5 s after the start (%d renames)", k.renames.Load())
	}
	const page = "com.test.web/https:maps.example"
	if sign(page, "pay") != pay || sign(page, "login") != login {
		t.Error("the page's keys are not those its old identities had")
	}
	if sign(zh, "pay") == pay || sign(es, "login") == login {
		t.Error("an old identity still has its key")
	}
}

// Moves phone-keystored does not make stay owed, on the disk: an https
// page's call to it is refused meanwhile, so the page makes no key of its
// own that the move would keep over the old one. The class opening has it
// asked again, and the page then confirms with the old key.
func TestWebKeysWaitForTheCredentialClass(t *testing.T) {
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
	r, k := webKeysCore(t, state, ks, func(k *webKeystored) { k.fail.Store(true) })
	for end := time.Now().Add(5 * time.Second); k.renames.Load() == 0 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
	}
	if !webKeysOwed(state) {
		t.Fatal("the move phone-keystored refused is not owed")
	}
	if m := webConfirmAnswer(t, r, 1, "https://maps.example"); m == nil || m["ok"] != false || !strings.Contains(fmt.Sprint(m["error"]), "has not yet moved") {
		t.Fatalf("the page's call while its keys are not moved: %v", m)
	}
	k.fail.Store(false)
	onLoopIn(t, r.c, "the class opening", func() {
		r.c.credentialStatus(keystore.LockStatus{CredentialLocked: true}, keystore.LockStatus{})
	})
	if webKeysOwed(state) {
		t.Fatal("the move is still owed 5 s after the class opened")
	}
	if p := webConfirm(t, r, 2, "https://maps.example"); p.AppPub != was.AppPub {
		t.Error("the page confirms with a key of its own, not the one it had")
	}
}
