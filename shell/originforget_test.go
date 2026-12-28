package shell

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// origin.forget (22-developer-api.md §4.1): an app has the system forget
// what it keeps for an origin it hosts, a mini-program its host deletes:
// the user's answers with their use and the dates the system took them
// back, the approximate location, the files handed to it, and in
// phone-keystored its keys, so what it sealed is gone. The app's own and
// its other origins' stay; an origin with a slash, never an identity of
// phone-keystored, has its records forgotten and nothing owed. A request
// naming no origin is refused. Before, no capability did any of it.
func TestOriginForgetThroughTheShell(t *testing.T) {
	st := newSealTest(t)
	c := st.c
	chat := sealApp("com.example.chat", ui.PermKeystore)
	shop, other, slash := permKey(chat, "shop.example"), permKey(chat, "other.example"), permKey(chat, "path.example/a")
	own := st.seal(chat, "", "token", "own")
	mini := st.seal(chat, "shop.example", "token", "mini")
	kept := st.seal(chat, "other.example", "token", "kept")

	c.files = openFiles(filepath.Join(c.cfg.StateDir, "files"), t.Logf)
	use := c.appUse()
	keys := []string{chat.M.ID, shop, other, slash}
	for _, key := range keys {
		c.broker.perms[key] = map[string]string{ui.PermCamera: "granted"}
		c.broker.usage[key] = map[string]*permUse{ui.PermCamera: {Last: c.now().UnixMilli(), Count: 1}}
		use.Reset[key] = map[string]int64{ui.PermMicrophone: c.now().UnixMilli()}
		c.locSetApprox(key, true)
		c.files.Grants[key] = map[string]bool{"f1": true}
	}
	records := map[string]func(key string) bool{
		"its answers":                    func(key string) bool { return c.broker.perms[key] != nil },
		"their use":                      func(key string) bool { return c.broker.usage[key] != nil },
		"the dates they were taken back": func(key string) bool { return c.appUse().Reset[key] != nil },
		"its approximate location":       func(key string) bool { return c.settings.LocationApprox[key] },
		"the files handed to it":         func(key string) bool { return c.files.Grants[key] != nil },
	}

	if res := st.ask(chat, "shop.example", ui.CapOriginForget, nil); !res.OK || string(res.Data) != `{"forgotten":true}` {
		t.Fatalf("origin.forget: %+v", res)
	}
	if res := st.ask(chat, "path.example/a", ui.CapOriginForget, nil); !res.OK {
		t.Fatalf("origin.forget of an origin with a slash: %+v", res)
	}
	for _, key := range keys {
		forgotten := key == shop || key == slash
		for what, holds := range records {
			if holds(key) == forgotten {
				t.Errorf("%s: %s kept %v, want %v", key, what, holds(key), !forgotten)
			}
		}
	}
	if owedBy(c, svc.Keystored, slash) {
		t.Errorf("%s: its keys owed to keystore, though it never had any", slash)
	}

	if got, refusal := st.unseal(chat, "shop.example", "token", mini); refusal != ui.ErrSealGone {
		t.Errorf("the forgotten mini-program's: %q %q, want %q", got, refusal, ui.ErrSealGone)
	}
	if owedBy(c, svc.Keystored, shop) {
		t.Error("phone-keystored still owed the forget call")
	}
	for origin, want := range map[string][2]string{"": {own, "own"}, "other.example": {kept, "kept"}} {
		if got, refusal := st.unseal(chat, origin, "token", want[0]); refusal != "" || got != want[1] {
			t.Errorf("%s: %q %q, want %q", permKey(chat, origin), got, refusal, want[1])
		}
	}
	again := st.seal(chat, "shop.example", "token", "again")
	if got, refusal := st.unseal(chat, "shop.example", "token", again); refusal != "" || got != "again" {
		t.Errorf("sealed by a mini-program of the name after: %q %q", got, refusal)
	}

	if res := st.ask(chat, "", ui.CapOriginForget, nil); res.OK || !strings.Contains(res.Err, "names no content") {
		t.Errorf("origin.forget naming no origin: %+v", res)
	}
	if c.broker.perms[chat.M.ID] == nil {
		t.Error("origin.forget naming no origin forgot the app's answers")
	}
}

// While phone-keystored cannot drop a deleted mini-program's keys, the
// Shell keeps the debt and refuses the calls made for the mini-program's
// identity until it has, so one installed again under the name makes no
// key the debt would take; its host's calls and its host's other
// mini-programs' go on. Once dropped, the identity has another key.
func TestOriginForgetOwedUntilDropped(t *testing.T) {
	r := newSvcRig(t)
	r.startAll()
	c, _ := r.boot(time.Hour)
	const host = "com.example.host"
	mini, other := host+"/shop.example", host+"/other.example"
	sign := func(id string) (string, error) {
		var proof ui.KeyProof
		err := c.broker.rpc(svc.Keystored, svc.KeySign, map[string]string{"app": id, "key": "k", "payload": "x"}, &proof)
		return proof.AppPub, err
	}
	pubs := map[string]string{}
	for _, id := range []string{host, mini, other} {
		pub, err := sign(id)
		if err != nil {
			t.Fatal(err)
		}
		pubs[id] = pub
	}
	r.mu.Lock()
	r.fail[svc.Keystored] = true
	r.mu.Unlock()
	c.forgetOrigin(mini)
	if _, err := sign(mini); err == nil || !strings.Contains(err.Error(), "deleted by its host") {
		t.Errorf("a key for the deleted mini-program's identity: %v", err)
	}
	if !owedBy(c, svc.Keystored, mini) {
		t.Error("keystored's failed forget is not owed")
	}
	for _, id := range []string{host, other} {
		if pub, err := sign(id); err != nil || pub != pubs[id] {
			t.Errorf("%s: %v, key changed %v", id, err, pub != pubs[id])
		}
	}

	r.mu.Lock()
	r.fail[svc.Keystored] = false
	r.mu.Unlock()
	pub, err := sign(mini)
	if err != nil {
		t.Fatal(err)
	}
	if pub == pubs[mini] {
		t.Error("the deleted mini-program's key survived")
	}
	if owedBy(c, svc.Keystored, mini) {
		t.Error("still owed once keystored dropped the keys")
	}
	if pub, _ := sign(host); pub != pubs[host] {
		t.Error("the host's key went with its mini-program's")
	}
}
