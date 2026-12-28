package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// svcRig is the phone's services as an uninstall sees them, each brought up
// and down at will on the run directory the Shells started on the phone
// share: phone-keystored with a real keystore, phone-pushd standing in for
// the gateway's tokens (a revoke makes the next token another), phone-nfcd
// holding the user's choices of apps' cards.
type svcRig struct {
	t   *testing.T
	ph  *cutPhone
	run string
	ks  *keystore.Store
	dir string // keystored's state
	mu  sync.Mutex
	// calls: "service method app", in the order the services took them.
	calls []string
	gen   map[string]int
	nfc   map[string]bool
	// old: the services too old to know their forget call.
	old  map[string]bool
	fail map[string]bool // the services whose forget call fails
	up   map[string]*rigService
	// before, if set, runs as a service takes a call, before it answers.
	before func(service, method string)
}

type rigService struct {
	ln    net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

// rigForgets are the services' calls dropping an app's entries.
var rigForgets = map[string]string{svc.Keystored: svc.KeyForget, svc.Pushd: svc.PushUnregister, svc.Nfcd: svc.NFCForget}

func newSvcRig(t *testing.T) *svcRig {
	run, err := os.MkdirTemp("", "svcforget-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	r := &svcRig{t: t, ph: newCutPhone(t), run: run, dir: t.TempDir(), gen: map[string]int{}, nfc: map[string]bool{},
		old: map[string]bool{}, fail: map[string]bool{}, up: map[string]*rigService{}}
	if r.ks, err = keystore.Open(r.dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.stopAll)
	return r
}

func (r *svcRig) handle(service string) wire.Handler {
	return func(method string, params json.RawMessage) (any, error) {
		r.mu.Lock()
		before := r.before
		r.mu.Unlock()
		if before != nil {
			before(service, method)
		}
		var p struct{ App, Key, Payload string }
		_ = json.Unmarshal(params, &p)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.calls = append(r.calls, service+" "+method+" "+p.App)
		ok := map[string]bool{"ok": true}
		if method == rigForgets[service] {
			switch {
			case r.old[service]:
				return nil, fmt.Errorf("unknown method %q", method)
			case r.fail[service]:
				return nil, errors.New("disk full")
			}
		}
		switch service + " " + method {
		case svc.Keystored + " " + svc.KeySign:
			return r.ks.Sign(p.App, p.Key, "", p.Payload)
		case svc.Keystored + " " + svc.KeyPushKey:
			k, err := r.ks.PushKey(p.App)
			return map[string]string{"key": k}, err
		case svc.Keystored + " " + svc.KeyForget:
			return ok, r.ks.Forget(p.App)
		case svc.Pushd + " " + svc.PushPending:
			return []any{}, nil
		case svc.Pushd + " " + svc.PushRegister:
			return map[string]string{"token": fmt.Sprintf("t-%s-%d", p.App, r.gen[p.App])}, nil
		case svc.Pushd + " " + svc.PushUnregister:
			r.gen[p.App]++
			return ok, nil
		case svc.Nfcd + " " + svc.NFCForget:
			delete(r.nfc, p.App)
			return ok, nil
		}
		return nil, fmt.Errorf("unknown method %q", method)
	}
}

// start brings the service up; phone-pushd and phone-nfcd take the Shell's
// subscription.
func (r *svcRig) start(service string) {
	path := filepath.Join(r.run, svc.Sock(service))
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		r.t.Fatal(err)
	}
	s := &rigService{ln: ln}
	r.mu.Lock()
	r.up[service] = s
	r.mu.Unlock()
	h := r.handle(service)
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.conns = append(s.conns, nc)
			s.mu.Unlock()
			go wire.ServeConn(wire.New(nc), func(method string, params json.RawMessage) (any, error) {
				if method == wire.Subscribe {
					return map[string]bool{"ok": true}, nil
				}
				return h(method, params)
			})
		}
	}()
}

// stop takes the service down: no socket, its connections closed.
func (r *svcRig) stop(service string) {
	r.mu.Lock()
	s := r.up[service]
	delete(r.up, service)
	r.mu.Unlock()
	if s == nil {
		return
	}
	s.ln.Close()
	s.mu.Lock()
	for _, c := range s.conns {
		c.Close()
	}
	s.mu.Unlock()
	_ = os.Remove(filepath.Join(r.run, svc.Sock(service)))
}

// reboot is the power coming back: the services and the run directory
// (a tmpfs) are new, so nothing the Shell before the cut had under way
// reaches them.
func (r *svcRig) reboot() {
	r.stopAll()
	run, err := os.MkdirTemp("", "svcforget-")
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { os.RemoveAll(run) })
	r.mu.Lock()
	r.run = run
	r.mu.Unlock()
	r.startAll()
}

func (r *svcRig) startAll() {
	for _, s := range []string{svc.Keystored, svc.Pushd, svc.Nfcd} {
		r.start(s)
	}
}

func (r *svcRig) stopAll() {
	for _, s := range []string{svc.Keystored, svc.Pushd, svc.Nfcd} {
		r.stop(s)
	}
}

// boot starts a Shell on the phone's state and the rig's run directory, as
// the phone's next start does (its event loop does not run); retry is how
// long it waits before asking a service again.
func (r *svcRig) boot(retry time.Duration) (*Core, *syncBuffer) {
	r.t.Helper()
	logs := &syncBuffer{}
	r.ph.shellsWritten()
	c, err := New(Config{W: 40, H: 24, AppsDir: filepath.Join(r.ph.root, "apps"), AppBinDir: filepath.Join(r.ph.root, "bin"),
		RunDir: r.run, StateDir: r.ph.state(), FreezeAfter: -1, Log: io.MultiWriter(logs, testLog(r.t))})
	if err != nil {
		r.t.Fatal(err)
	}
	r.ph.shells = append(r.ph.shells, c)
	useWritten(r.t, c)
	jobsWritten(r.t, c)
	usageWritten(r.t, c)
	r.t.Cleanup(c.Shutdown)
	f := c.broker.forgets
	f.mu.Lock()
	f.retry, f.retryMax = retry, retry
	f.mu.Unlock()
	return c, logs
}

// owedBy: the Shell owes the service the app's forget call.
func owedBy(c *Core, service, id string) bool { return c.broker.forgets.owes(service, id) }

// waitTrue waits up to 10 seconds for cond.
func waitTrue(cond func() bool) bool {
	for deadline := time.Now().Add(10 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			return false
		}
	}
	return true
}

// install installs the cut app on c, as the installer does.
func (r *svcRig) install(c *Core, version string) *App {
	r.t.Helper()
	p, err := pkg.Open(r.ph.pkg(version), c.storeRoots())
	if err != nil {
		r.t.Fatal(err)
	}
	m, err := c.checkPackage(p)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := c.unpackHere(p, m); err != nil {
		r.t.Fatal(err)
	}
	return c.appByID(m.ID)
}

// keys has the app make what it keeps in the services, as it would through
// its capabilities: an app key, a mini-program's key, its push key and its
// push token, and a choice of its card in nfcd. It returns the app key's
// public half and the token.
func (r *svcRig) keys(c *Core, id string) (pub, token string, err error) {
	var proof ui.KeyProof
	if err = c.broker.rpc(svc.Keystored, svc.KeySign, map[string]string{"app": id, "key": "pay", "payload": "x"}, &proof); err != nil {
		return "", "", err
	}
	if err = c.broker.rpc(svc.Keystored, svc.KeySign, map[string]string{"app": id + "/m.example.com", "key": "k", "payload": "x"}, nil); err != nil {
		return "", "", err
	}
	if err = c.broker.rpc(svc.Keystored, svc.KeyPushKey, map[string]string{"app": id}, nil); err != nil {
		return "", "", err
	}
	var tok struct{ Token string }
	if err = c.broker.rpc(svc.Pushd, svc.PushRegister, map[string]string{"app": id}, &tok); err != nil {
		return "", "", err
	}
	r.mu.Lock()
	r.nfc[id] = true
	r.mu.Unlock()
	return proof.AppPub, tok.Token, nil
}

// held lists what the services still keep of the app.
func (r *svcRig) held(id string) []string {
	var out []string
	if _, err := os.Stat(filepath.Join(r.dir, "keystore", "apps", id)); err == nil {
		out = append(out, "its keys")
	}
	if _, err := os.Stat(filepath.Join(r.dir, "keystore", "push", id+".key")); err == nil {
		out = append(out, "its push key")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.nfc[id] {
		out = append(out, "its cards' choices")
	}
	registered := false
	for _, call := range r.calls {
		switch call {
		case svc.Pushd + " " + svc.PushRegister + " " + id:
			registered = true
		case svc.Pushd + " " + svc.PushUnregister + " " + id:
			registered = false
		}
	}
	if registered {
		out = append(out, "its push token")
	}
	return out
}

// settled waits until the services keep nothing of the app and the Shell
// owes them nothing for it.
func (r *svcRig) settled(c *Core, id string) {
	r.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		held := r.held(id)
		var owed []string
		for s := range rigForgets {
			if owedBy(c, s, id) {
				owed = append(owed, s)
			}
		}
		if len(held) == 0 && len(owed) == 0 {
			return
		}
		if time.Now().After(deadline) {
			r.mu.Lock()
			calls := slices.Clone(r.calls)
			r.mu.Unlock()
			r.t.Fatalf("the services keep %v of %s, still owed by %v; they took %q", held, id, owed, calls)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Uninstalling an app has every service drop what it kept under the app's
// id: phone-keystored its keys, its mini-programs' and its push key,
// phone-pushd its push token, phone-nfcd the user's choices of its cards.
// Before, nfcd was never asked, and pushd only once the Shell had heard
// from it since it started.
func TestUninstallDropsKeysAndPushRegistration(t *testing.T) {
	r := newSvcRig(t)
	r.startAll()
	c, _ := r.boot(time.Hour)
	a := r.install(c, "1.0")
	if _, _, err := r.keys(c, cutID); err != nil {
		t.Fatal(err)
	}
	if held := r.held(cutID); len(held) != 4 {
		t.Fatalf("before the uninstall the services keep %v", held)
	}
	c.removeHere(a)
	r.settled(c, cutID)
	if raw, _ := os.ReadFile(filepath.Join(r.ph.state(), "shell", "svc-forget.json")); strings.Contains(string(raw), cutID) {
		t.Errorf("still owed on the disk: %s", raw)
	}
}

// A power cut after any step of an uninstall, the services down before it:
// at the next start, with the services up, they drop what they kept of the
// app. Before, an uninstall cut after the Shell had forgotten its own
// records left the keys and the token for good: nothing at the next start
// named the app.
func TestUninstallOwedAtStart(t *testing.T) {
	r := newSvcRig(t)
	r.startAll()
	c, _ := r.boot(time.Hour)
	r.install(c, "1.0")
	c.Shutdown()
	var steps []string
	func() {
		saved := removeStep
		defer func() { removeStep = saved }()
		removeStep = func(step string) { steps = append(steps, step) }
		c, _ := r.boot(time.Hour)
		c.removeHere(c.appByID(cutID))
		c.Shutdown()
	}()
	for n, step := range steps {
		t.Run("after "+step, func(t *testing.T) {
			r := newSvcRig(t)
			r.startAll()
			c, _ := r.boot(time.Hour)
			r.install(c, "1.0")
			if _, _, err := r.keys(c, cutID); err != nil {
				t.Fatal(err)
			}
			r.stopAll()
			func() {
				saved := removeStep
				defer func() { removeStep = saved }()
				i := 0
				removeStep = func(string) {
					if i++; i == n+1 {
						panic(powerCut{})
					}
				}
				defer func() {
					if p := recover(); p != nil && p != (powerCut{}) {
						panic(p)
					}
				}()
				c.removeHere(c.appByID(cutID))
			}()
			c.Shutdown()
			r.reboot()
			c, _ = r.boot(time.Hour)
			if c.appByID(cutID) != nil {
				t.Fatalf("%s is installed after the start", cutID)
			}
			r.settled(c, cutID)
		})
	}
}

// A service down at the uninstall drops the app's keys when it is up
// again, with nothing else asked of it: phone-keystored and phone-nfcd
// when the Shell asks again, phone-pushd as soon as the Shell hears from
// it. Before, the call failed and was never made again.
func TestUninstallServiceDownReconciledLater(t *testing.T) {
	r := newSvcRig(t)
	r.startAll()
	c, logs := r.boot(50 * time.Millisecond)
	a := r.install(c, "1.0")
	if _, _, err := r.keys(c, cutID); err != nil {
		t.Fatal(err)
	}
	r.stopAll()
	c.removeHere(a)
	time.Sleep(3 * time.Second)
	if held := r.held(cutID); len(held) != 4 {
		t.Fatalf("with the services down, they keep %v", held)
	}
	r.startAll()
	r.settled(c, cutID)
	for _, s := range []string{svc.Keystored, svc.Pushd, svc.Nfcd} {
		if !strings.Contains(logs.String(), "uninstalled: "+cutID+": "+s+" dropped what it kept for it") {
			t.Errorf("no line in the log for %s:\n%s", s, logs)
		}
	}
}

// The same id installed again starts with no keys and no push token, the
// services down at the uninstall and still down at the install: its first
// calls have the services drop the old ones first, and none of what it
// makes then is dropped later. An id installed with no code in packages/
// before starts from nothing too, whatever the services kept under it
// (keys an uninstall before this Shell left, a debt lost). Before, the app
// installed again signed with the uninstalled app's key and got its
// token.
func TestReinstallStartsClean(t *testing.T) {
	r := newSvcRig(t)
	r.startAll()
	c, _ := r.boot(50 * time.Millisecond)
	a := r.install(c, "1.0")
	pub1, tok1, err := r.keys(c, cutID)
	if err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	mark := len(r.calls)
	r.mu.Unlock()
	r.stopAll()
	c.removeHere(a)
	r.install(c, "2.0")
	r.startAll()
	pub2, tok2, err := r.keys(c, cutID)
	if err != nil {
		t.Fatal(err)
	}
	if pub2 == pub1 || tok2 == tok1 {
		t.Errorf("installed again: the old key %v, the old token %v", pub2 == pub1, tok2 == tok1)
	}
	r.mu.Lock()
	calls := slices.Clone(r.calls)
	r.mu.Unlock()
	calls = calls[mark:]
	order := func(first, then string) {
		if i, j := slices.Index(calls, first), slices.Index(calls, then); i < 0 || j < 0 || i > j {
			t.Errorf("%q not before %q: %q", first, then, calls)
		}
	}
	order(svc.Keystored+" "+svc.KeyForget+" "+cutID, svc.Keystored+" "+svc.KeySign+" "+cutID)
	order(svc.Pushd+" "+svc.PushUnregister+" "+cutID, svc.Pushd+" "+svc.PushRegister+" "+cutID)
	time.Sleep(500 * time.Millisecond)
	var again ui.KeyProof
	if err := c.broker.rpc(svc.Keystored, svc.KeySign, map[string]string{"app": cutID, "key": "pay", "payload": "y"}, &again); err != nil || again.AppPub != pub2 {
		t.Errorf("the new install's key went: %v", err)
	}

	t.Run("left by an older uninstall", func(t *testing.T) {
		r := newSvcRig(t)
		r.startAll()
		left, err := r.ks.Sign(cutID, "pay", "", "x")
		if err != nil {
			t.Fatal(err)
		}
		c, _ := r.boot(time.Hour)
		r.install(c, "1.0")
		pub, _, err := r.keys(c, cutID)
		if err != nil {
			t.Fatal(err)
		}
		if pub == left.AppPub {
			t.Error("the new install signs with the key left under its id")
		}
		r.install(c, "2.0")
		if pub2, _, err := r.keys(c, cutID); err != nil || pub2 != pub {
			t.Errorf("an update lost the app's key: %v", err)
		}
	})
}

// A service that cannot drop an app's keys keeps the debt, and the calls
// made for the app installed again under the id are refused until it has
// (keys made then would go at the next round); other calls go on. A
// service too old to know its forget call has nothing to drop: the
// uninstall goes on without it.
func TestForgetFailingAndOlderServices(t *testing.T) {
	r := newSvcRig(t)
	r.startAll()
	c, logs := r.boot(time.Hour)
	a := r.install(c, "1.0")
	if _, _, err := r.keys(c, cutID); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.fail[svc.Keystored], r.old[svc.Nfcd] = true, true
	r.mu.Unlock()
	c.removeHere(a)
	r.install(c, "2.0")
	err := c.broker.rpc(svc.Keystored, svc.KeySign, map[string]string{"app": cutID, "key": "pay", "payload": "x"}, nil)
	if err == nil || !strings.Contains(err.Error(), "has not yet dropped") {
		t.Errorf("a key made for the app installed again: %v", err)
	}
	if err := c.broker.rpc(svc.Keystored, svc.KeySign, map[string]string{"app": "com.example.other", "key": "pay", "payload": "x"}, nil); err != nil {
		t.Errorf("another app's call: %v", err)
	}
	if !owedBy(c, svc.Keystored, cutID) {
		t.Error("keystored's failed forget is not owed")
	}
	if !waitTrue(func() bool {
		return !owedBy(c, svc.Nfcd, cutID) && strings.Contains(logs.String(), "nfcd has no forget call")
	}) {
		t.Errorf("the older nfcd: owed %v, the log:\n%s", owedBy(c, svc.Nfcd, cutID), logs)
	}
	r.mu.Lock()
	r.fail[svc.Keystored] = false
	r.mu.Unlock()
	if _, _, err := r.keys(c, cutID); err != nil {
		t.Fatal(err)
	}
	if owedBy(c, svc.Keystored, cutID) {
		t.Error("still owed once keystored dropped the keys")
	}
}

// The selftest's app-svc step: new fails while the app keeps what was
// saved and passes once it is installed again; gone waits for the
// services to drop it.
func TestAppSvcStep(t *testing.T) {
	r := newSvcRig(t)
	r.startAll()
	c, _ := r.boot(50 * time.Millisecond)
	run := &Runner{C: c, Out: io.Discard}
	a := r.install(c, "1.0")
	if err := run.appSvcStep(cutID + " save"); err != nil {
		t.Fatal(err)
	}
	if err := run.appSvcStep(cutID + " new"); err == nil || !strings.Contains(err.Error(), "its key, its push key, its push token") {
		t.Errorf("new on the same install: %v", err)
	}
	c.removeHere(a)
	a = r.install(c, "2.0")
	if err := run.appSvcStep(cutID + " new"); err != nil {
		t.Error(err)
	}
	r.stopAll()
	c.removeHere(a)
	if err := run.appSvcStep(cutID + " gone 300"); err == nil {
		t.Error("gone with the services down")
	}
	r.startAll()
	if err := run.appSvcStep(cutID + " gone"); err != nil {
		t.Error(err)
	}
}

// A first install of an id has phone-keystored and phone-nfcd drop what
// they may keep under it, but asks phone-pushd nothing: its call names the
// app to the push gateway, which would learn every app installed on the
// phone, ones never registered for push too. Uninstalls still void the
// token (TestUninstallDropsKeysAndPushRegistration).
func TestFreshInstallTellsThePushGatewayNothing(t *testing.T) {
	r := newSvcRig(t)
	r.startAll()
	c, _ := r.boot(50 * time.Millisecond)
	r.install(c, "1.0")
	calls := func() []string {
		r.mu.Lock()
		defer r.mu.Unlock()
		return slices.Clone(r.calls)
	}
	if !waitTrue(func() bool {
		got := calls()
		return slices.Contains(got, svc.Keystored+" "+svc.KeyForget+" "+cutID) && slices.Contains(got, svc.Nfcd+" "+svc.NFCForget+" "+cutID)
	}) {
		t.Fatalf("the local services were not asked to drop what they keep of the new id: %q", calls())
	}
	time.Sleep(500 * time.Millisecond)
	if got := calls(); slices.Contains(got, svc.Pushd+" "+svc.PushUnregister+" "+cutID) || owedBy(c, svc.Pushd, cutID) {
		t.Errorf("a first install had phone-pushd revoke the app at the push gateway: %q", got)
	}
}
