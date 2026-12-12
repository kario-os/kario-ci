package shell

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

const transitSEAID = "F04B4152494F5345"

// fakeSE is phone-nfcd's secure element as the Shell sees it: it keeps
// what it was asked and lets one identity through its rules. hold, when
// set, keeps se.open waiting until it is closed.
type fakeSE struct {
	mu      sync.Mutex
	allowed string
	asked   []string
	args    []svc.NFCSEArgs
	ident   map[string]string
	hold    chan struct{}
}

func (f *fakeSE) handle(method string, params json.RawMessage) (any, error) {
	if !strings.HasPrefix(method, "se.") {
		return map[string]bool{"ok": true}, nil
	}
	var a svc.NFCSEArgs
	_ = json.Unmarshal(params, &a)
	f.mu.Lock()
	f.asked, f.args = append(f.asked, method), append(f.args, a)
	hold := f.hold
	f.mu.Unlock()
	switch method {
	case svc.NFCSEReaders:
		return []ui.SEReader{{Name: "eSE1", Present: true}}, nil
	case svc.NFCSEOpen:
		if hold != nil {
			<-hold
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		s := fmt.Sprintf("e%d", len(f.asked))
		f.ident[s] = a.Identity
		return ui.SESession{Session: s}, nil
	case svc.NFCSEChannel:
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.ident[a.Session] != f.allowed {
			return nil, errors.New(ui.ErrSEDenied)
		}
		return ui.SEChannel{Channel: "c1", Select: "9000"}, nil
	}
	return map[string]bool{"ok": true}, nil
}

// last is the last request of method, and how many there were.
func (f *fakeSE) last(method string) (svc.NFCSEArgs, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out svc.NFCSEArgs
	n := 0
	for i, m := range f.asked {
		if m == method {
			out, n = f.args[i], n+1
		}
	}
	return out, n
}

func seRig(t *testing.T) (*Core, *fakeSE) {
	c := loopCore(t, t.TempDir())
	f := &fakeSE{ident: map[string]string{}}
	startFakeProc(t, c.nfcSock(), f.handle)
	return c, f
}

func seApp(id string, aids ...string) *App {
	return &App{M: &Manifest{ID: id, Name: id, Permissions: []string{ui.PermSE}, SEAIDs: aids}, running: true, ready: true,
		out: make(chan outbound, appOutQueue)}
}

// installed makes a an installed app whose developer's key is pub.
func installed(t *testing.T, a *App, pub ed25519.PublicKey) {
	a.M.installed, a.M.dir = true, t.TempDir()
	raw, _ := json.Marshal(installRecord{Developer: "Carol", DevPub: base64.StdEncoding.EncodeToString(pub)})
	if err := os.WriteFile(filepath.Join(a.M.dir, installRecordFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

// seAsk is the app's request, answered.
func seAsk(t *testing.T, c *Core, a *App, m ui.Msg) answer {
	t.Helper()
	var r answer
	_ = c.onLoop(func() error { c.broker.dispatchSE(a, m, r.reply); return nil })
	until(t, c, "the answer to "+m.Cap, func() bool { return r.n > 0 })
	var out answer
	_ = c.onLoop(func() error { out = r; return nil })
	return out
}

// The manifest decides which AIDs an app may ask for, the element's rules
// which apps reach them: they name an installed app by its developer's
// key, an app of the system image by its ID.
func TestSEManifestAndRules(t *testing.T) {
	c, f := seRig(t)
	pub, _, _ := ed25519.GenerateKey(nil)
	sum := sha256.Sum256(pub)
	key := strings.ToUpper(hex.EncodeToString(sum[:]))
	f.allowed = key
	store := seApp("com.example.transit", transitSEAID)
	installed(t, store, pub)
	image := seApp("com.phone.transit", transitSEAID)
	_ = c.onLoop(func() error { c.apps = append(c.apps, store, image); return nil })

	if r := seAsk(t, c, store, req(ui.CapSEReaders, nil)); r.err != nil || len(r.data.([]ui.SEReader)) != 1 {
		t.Fatalf("readers: %+v %v", r.data, r.err)
	}
	r := seAsk(t, c, store, req(ui.CapSEOpen, ui.SEOpenArgs{Reader: "eSE1"}))
	if a, _ := f.last(svc.NFCSEOpen); r.err != nil || a.App != store.M.ID || a.Identity != key || a.Reader != "eSE1" {
		t.Fatalf("an installed app's session: %v, nfcd asked %+v, want its developer key's hash %s", r.err, a, key)
	}
	session := r.data.(ui.SESession).Session
	if r := seAsk(t, c, store, req(ui.CapSEChannel, ui.SEChannelArgs{Session: session, AID: "f04b4152494f5345"})); r.err != nil || r.data.(ui.SEChannel).Select != "9000" {
		t.Fatalf("a declared AID the rules allow: %+v %v", r.data, r.err)
	}
	_, before := f.last(svc.NFCSEChannel)
	if r := seAsk(t, c, store, req(ui.CapSEChannel, ui.SEChannelArgs{Session: session, AID: "F0465154524E53"})); r.err == nil || r.err.Error() != ui.ErrSEUndeclared {
		t.Fatalf("an AID the manifest does not declare: %v", r.err)
	}
	if _, n := f.last(svc.NFCSEChannel); n != before {
		t.Fatal("nfcd was asked for an AID the manifest does not declare")
	}

	r = seAsk(t, c, image, req(ui.CapSEOpen, ui.SEOpenArgs{Reader: "eSE1"}))
	if a, _ := f.last(svc.NFCSEOpen); r.err != nil || a.Identity != ui.SEImageApp+image.M.ID {
		t.Fatalf("a system app's session: %v, identity %q", r.err, a.Identity)
	}
	if r := seAsk(t, c, image, req(ui.CapSEChannel, ui.SEChannelArgs{Session: r.data.(ui.SESession).Session, AID: transitSEAID})); r.err == nil || r.err.Error() != ui.ErrSEDenied {
		t.Fatalf("an app the element's rules do not name: %v", r.err)
	}

	// No developer key known, a mini-program, no permission: nfcd is not
	// asked.
	_, opened := f.last(svc.NFCSEOpen)
	lost := seApp("com.example.lost", transitSEAID)
	lost.M.installed, lost.M.dir = true, t.TempDir()
	if r := seAsk(t, c, lost, req(ui.CapSEOpen, ui.SEOpenArgs{Reader: "eSE1"})); r.err == nil || r.err.Error() != ui.ErrSEDenied {
		t.Fatalf("an installed app with no install record: %v", r.err)
	}
	mini := req(ui.CapSEOpen, ui.SEOpenArgs{Reader: "eSE1"})
	mini.Origin = "m.example.com"
	if r := seAsk(t, c, store, mini); r.err == nil || !strings.Contains(r.err.Error(), "mini-program") {
		t.Fatalf("a mini-program: %v", r.err)
	}
	bare := seApp("com.example.bare", transitSEAID)
	bare.M.Permissions = nil
	_ = c.onLoop(func() error { c.broker.handle(bare, req(ui.CapSEOpen, ui.SEOpenArgs{Reader: "eSE1"})); return nil })
	select {
	case o := <-bare.out:
		if !strings.Contains(o.m.Err, "permission not declared in manifest: "+ui.PermSE) {
			t.Fatalf("without the permission: %+v", o.m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer without the permission")
	}
	if _, n := f.last(svc.NFCSEOpen); n != opened {
		t.Fatalf("nfcd opened %d sessions it should not have", n-opened)
	}
}

// An app's sessions end when it ends; one nfcd opened just after the app
// ended is closed at once.
func TestSESessionsEndWithTheApp(t *testing.T) {
	c, f := seRig(t)
	a, idle := seApp("com.example.transit", transitSEAID), seApp("com.example.idle")
	_ = c.onLoop(func() error { c.apps = append(c.apps, a, idle); return nil })
	if r := seAsk(t, c, a, req(ui.CapSEOpen, ui.SEOpenArgs{Reader: "eSE1"})); r.err != nil {
		t.Fatal(r.err)
	}
	_ = c.onLoop(func() error {
		idle.killed = true
		c.appExited(idle, nil)
		a.killed = true
		c.appExited(a, nil)
		return nil
	})
	until(t, c, "se.end", func() bool { _, n := f.last(svc.NFCSEEnd); return n > 0 })
	time.Sleep(100 * time.Millisecond)
	if end, n := f.last(svc.NFCSEEnd); n != 1 || end.App != a.M.ID {
		t.Fatalf("se.end %d times, last for %q: want once, for the app with a session", n, end.App)
	}

	f.mu.Lock()
	f.hold = make(chan struct{})
	f.mu.Unlock()
	_ = c.onLoop(func() error { a.running, a.killed = true, false; return nil })
	var r answer
	_ = c.onLoop(func() error {
		c.broker.dispatchSE(a, req(ui.CapSEOpen, ui.SEOpenArgs{Reader: "eSE1"}), r.reply)
		return nil
	})
	until(t, c, "se.open asked", func() bool { _, n := f.last(svc.NFCSEOpen); return n == 2 })
	_ = c.onLoop(func() error { a.killed = true; c.appExited(a, nil); return nil })
	close(f.hold)
	until(t, c, "the late session closed", func() bool { _, n := f.last(svc.NFCSEClose); return n == 1 })
	cl, _ := f.last(svc.NFCSEClose)
	var got answer
	_ = c.onLoop(func() error { got = r; return nil })
	if cl.App != a.M.ID || cl.Session == "" || got.err == nil || got.err.Error() != ui.ErrSEClosed {
		t.Fatalf("the session opened after the app ended: closed %+v, the app told %v", cl, got.err)
	}
	if _, n := f.last(svc.NFCSEEnd); n != 1 {
		t.Fatalf("se.end %d times", n)
	}
}
