package shell

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// sealTest is stCore with phone-keystored answering seal, unseal, forget
// and set_unlocked as it does, on a real store in the Shell's state
// directory, where Settings reads whether the device is unlocked.
type sealTest struct {
	*locTest
	req int
}

func newSealTest(t *testing.T) *sealTest {
	lt, _ := stCore(t)
	c := lt.c
	c.cfg.RunDir = t.TempDir()
	c.broker.clients = map[string]*wire.Client{}
	c.broker.forgets = loadForgets(filepath.Join(t.TempDir(), "svc-forget.json"), t.Logf)
	ks, err := keystore.Open(c.cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	go wire.Serve(filepath.Join(c.cfg.RunDir, svc.KeystoredSock), func(method string, params json.RawMessage) (any, error) {
		var p struct {
			App, Purpose, Data, Sealed string
			On                         bool
		}
		_ = json.Unmarshal(params, &p)
		switch method {
		case svc.KeySeal:
			plain, err := base64.StdEncoding.DecodeString(p.Data)
			if err != nil {
				return nil, err
			}
			sealed, err := ks.Seal(p.App, p.Purpose, plain)
			return ui.SealRes{Sealed: sealed}, err
		case svc.KeyUnseal:
			plain, err := ks.Unseal(p.App, p.Purpose, p.Sealed)
			return ui.UnsealRes{Data: base64.StdEncoding.EncodeToString(plain)}, err
		case svc.KeyForget:
			return map[string]bool{"ok": true}, ks.Forget(p.App)
		case svc.KeySetUnlocked:
			return map[string]bool{"unlocked": p.On}, ks.SetUnlocked(p.On)
		}
		return nil, errors.New("unknown method " + method)
	})
	return &sealTest{locTest: lt}
}

func sealApp(id string, perms ...string) *App {
	return &App{M: &Manifest{ID: id, Name: id, Permissions: perms}, running: true, ready: true, out: make(chan outbound, 16)}
}

// ask has a (origin: a mini-program it hosts) call capability and waits
// for the answer.
func (st *sealTest) ask(a *App, origin, capability string, args any) ui.Msg {
	st.t.Helper()
	st.req++
	raw, _ := json.Marshal(args)
	st.c.broker.handle(a, ui.Msg{T: ui.MsgReq, Req: st.req, Cap: capability, Args: raw, Origin: origin})
	var res ui.Msg
	st.pump(capability, func() bool {
		select {
		case o := <-a.out:
			res = o.m
			return true
		default:
			return false
		}
	})
	return res
}

func (st *sealTest) seal(a *App, origin, purpose, data string) string {
	st.t.Helper()
	res := st.ask(a, origin, ui.CapKeySeal, ui.SealArgs{Purpose: purpose, Data: base64.StdEncoding.EncodeToString([]byte(data))})
	var r ui.SealRes
	if !res.OK || json.Unmarshal(res.Data, &r) != nil || r.Sealed == "" {
		st.t.Fatalf("%s: keystore.seal answered %+v", permKey(a, origin), res)
	}
	return r.Sealed
}

// unseal is what keystore.unseal gave a back, or its refusal.
func (st *sealTest) unseal(a *App, origin, purpose, sealed string) (data, refusal string) {
	st.t.Helper()
	res := st.ask(a, origin, ui.CapKeyUnseal, ui.UnsealArgs{Purpose: purpose, Sealed: sealed})
	if !res.OK {
		return "", res.Err
	}
	var r ui.UnsealRes
	_ = json.Unmarshal(res.Data, &r)
	plain, err := base64.StdEncoding.DecodeString(r.Data)
	if err != nil {
		st.t.Fatalf("keystore.unseal answered %+v", res)
	}
	return string(plain), ""
}

// keystore.seal and keystore.unseal (22-developer-api.md §4.1): an app
// with the keystore permission gets back what it sealed, for the same
// purpose; another app, a mini-program it hosts, its host or another
// purpose get ui.ErrSealInvalid; an app without the permission gets
// neither call.
func TestAppSealThroughTheShell(t *testing.T) {
	st := newSealTest(t)
	chat := sealApp("com.example.chat", ui.PermKeystore)
	other := sealApp("com.example.other", ui.PermKeystore)
	sealed := st.seal(chat, "", "token", "secret-1")
	if got, refusal := st.unseal(chat, "", "token", sealed); refusal != "" || got != "secret-1" {
		t.Fatalf("unseal: %q %s", got, refusal)
	}
	mini := st.seal(chat, "shop.example", "token", "the mini-program's")
	if got, refusal := st.unseal(chat, "shop.example", "token", mini); refusal != "" || got != "the mini-program's" {
		t.Fatalf("the mini-program's own: %q %s", got, refusal)
	}
	for _, tc := range []struct {
		name            string
		a               *App
		origin, purpose string
		sealed          string
	}{
		{name: "another app", a: other, purpose: "token", sealed: sealed},
		{name: "a mini-program of the app", a: chat, origin: "shop.example", purpose: "token", sealed: sealed},
		{name: "the host of the mini-program", a: chat, purpose: "token", sealed: mini},
		{name: "another mini-program", a: chat, origin: "other.example", purpose: "token", sealed: mini},
		{name: "another purpose", a: chat, purpose: "session", sealed: sealed},
	} {
		if got, refusal := st.unseal(tc.a, tc.origin, tc.purpose, tc.sealed); refusal != ui.ErrSealInvalid {
			t.Errorf("%s: %q %q, want %q", tc.name, got, refusal, ui.ErrSealInvalid)
		}
	}
	plain := sealApp("com.example.plain")
	for _, capability := range []string{ui.CapKeySeal, ui.CapKeyUnseal} {
		if res := st.ask(plain, "", capability, ui.UnsealArgs{Purpose: "token", Sealed: sealed}); res.OK || !strings.Contains(res.Err, ui.PermKeystore) {
			t.Errorf("%s without the keystore permission: %+v", capability, res)
		}
	}
	big := base64.StdEncoding.EncodeToString(make([]byte, ui.SealMax+1))
	if res := st.ask(chat, "", ui.CapKeySeal, ui.SealArgs{Purpose: "token", Data: big}); res.OK {
		t.Errorf("%d bytes sealed", ui.SealMax+1)
	}
}

// What an app sealed fails with ui.ErrSealGone once its keys are cleared:
// after its uninstall (the Shell owes phone-keystored the app's forget call
// and makes it before any call for the id), after unlocking the device in
// Settings and after locking it again.
func TestAppSealGoneWithTheAppsKeys(t *testing.T) {
	st := newSealTest(t)
	c := st.c
	chat := sealApp("com.example.chat", ui.PermKeystore)
	gone := func(what, origin, sealed string) {
		t.Helper()
		if got, refusal := st.unseal(chat, origin, "token", sealed); refusal != ui.ErrSealGone {
			t.Fatalf("%s: %q %q, want %q", what, got, refusal, ui.ErrSealGone)
		}
	}
	opens := func(what, sealed, want string) {
		t.Helper()
		if got, refusal := st.unseal(chat, "", "token", sealed); refusal != "" || got != want {
			t.Fatalf("%s: %q %q", what, got, refusal)
		}
	}
	before := st.seal(chat, "", "token", "one")
	mini := st.seal(chat, "shop.example", "token", "mini")
	c.broker.forgets.add(chat.M.ID, svc.Keystored)
	gone("after an uninstall", "", before)
	gone("a mini-program's, after its host's uninstall", "shop.example", mini)
	if owedBy(c, svc.Keystored, chat.M.ID) {
		t.Fatal("phone-keystored still owed the forget call")
	}
	again := st.seal(chat, "", "token", "two")
	opens("sealed after the uninstall", again, "two")

	unlock := func(on bool) {
		t.Helper()
		v := 0.0
		if on {
			v = 1
		}
		if err := c.settingsSet(ui.SettingDeviceUnlocked, v); err != nil {
			t.Fatal(err)
		}
		o, ok := overlayOf[*confirmOverlay](c)
		if !ok || !o.trust {
			t.Fatalf("no confirmation of the system's own: %T", c.overlays)
		}
		o.onYes()
		st.pump("the device's unlock", func() bool { return c.unlocked() == on })
	}
	unlock(true)
	gone("after unlocking the device", "", again)
	unlocked := st.seal(chat, "", "token", "three")
	opens("sealed while unlocked", unlocked, "three")
	unlock(false)
	gone("after locking the device again", "", unlocked)
}
