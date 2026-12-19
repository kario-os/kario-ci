package keystored

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// Who may call what on keystored.sock (docs/17 §5.8), on made-up peers.
// keystored used to answer whoever opened its socket, every method: each
// refusal here was an answer.
func TestCallers(t *testing.T) {
	c := callers{self: 1000, pushd: 9806}
	var (
		root   = &wire.Peer{PID: 1}
		self   = &wire.Peer{PID: 2, UID: 1000, GID: 1000}
		pushd  = &wire.Peer{PID: 3, UID: 9806, GID: 9806}                         // its own group, as wt-svcuserpushd's user
		member = &wire.Peer{PID: 4, UID: 9900, GID: 9900, Groups: []uint32{9806}} // by SupplementaryGroups=
		other  = &wire.Peer{PID: 5, UID: 9800, GID: 9800, Groups: []uint32{9802}} // phone-smsd
	)
	const bank = "com.example.bank"
	noGroup := callers{self: 1000, pushd: -1}
	for _, tc := range []struct {
		name    string
		c       callers
		peer    *wire.Peer
		method  string
		app     string
		signals bool
		ok      bool
	}{
		{"root signs", c, root, svc.KeySign, bank, false, true},
		{"root has any app attested, with signals", c, root, svc.KeyAttest, bank, true, true},
		{"root checks the lock-screen PIN", c, root, keystore.MethodLockVerify, "", false, true},
		{"root samples the runtime", c, root, wire.GoRuntime, "", false, true},
		{"keystored's own user (a developer machine)", c, self, keystore.MethodLockSetPIN, "", false, true},
		{"the group attests as pushd", c, pushd, svc.KeyAttest, push.RegisterApp, false, true},
		{"a member by a supplementary group attests as pushd", c, member, svc.KeyAttest, push.RegisterApp, false, true},
		{"the group attests as another app", c, pushd, svc.KeyAttest, bank, false, false},
		{"the group attests with the Shell's risk signals", c, member, svc.KeyAttest, push.RegisterApp, true, false},
		{"the group signs", c, pushd, svc.KeySign, push.RegisterApp, false, false},
		{"the group moves an origin's keys", c, member, svc.KeyRename, push.RegisterApp + "/x", false, false},
		{"the group checks a PIN", c, member, keystore.MethodLockVerify, "", false, false},
		{"the group samples the runtime", c, pushd, wire.GoRuntime, "", false, false},
		{"another user attests as pushd", c, other, svc.KeyAttest, push.RegisterApp, false, false},
		{"another user reads the lock status", c, other, keystore.MethodLockStatus, "", false, false},
		{"no credentials", c, nil, svc.KeyAttest, push.RegisterApp, false, false},
		{"no group on this system", noGroup, pushd, svc.KeyAttest, push.RegisterApp, false, false},
		{"no group on this system, a caller in root's group", noGroup, &wire.Peer{UID: 9806}, svc.KeyAttest, push.RegisterApp, false, false},
	} {
		err := tc.c.may(tc.peer, tc.method, tc.app, tc.signals)
		switch {
		case (err == nil) != tc.ok:
			t.Errorf("%s: %v, want allowed %v", tc.name, err, tc.ok)
		case err != nil && !strings.HasPrefix(err.Error(), tc.method+": refused"):
			t.Errorf("%s: %q does not name the method", tc.name, err)
		}
	}
}

// The gate reads attest's app as the handler does; its log line names the
// method and the caller, not what was asked (the app, the nonce, the
// signals), and a method written to forge a line stays on its own.
func TestCallersGate(t *testing.T) {
	var logged syncBuffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	c := callers{self: 1000, pushd: 9806}
	pushd := &wire.Peer{PID: 3, UID: 9806, GID: 9806}
	ask := func(peer *wire.Peer, method string, params any) error {
		raw, _ := json.Marshal(params)
		return c.gate(peer, method, raw)
	}
	if err := ask(pushd, svc.KeyAttest, map[string]string{"app": push.RegisterApp, "nonce": "n-asked"}); err != nil {
		t.Fatal(err)
	}
	if err := ask(pushd, svc.KeyAttest, map[string]any{"app": push.RegisterApp, "nonce": "n-asked", "signals": ui.AttestSignals{DeveloperMode: true}}); err == nil {
		t.Fatal("pushd's attestation with signals")
	}
	if err := ask(pushd, svc.KeyAttest, map[string]string{"app": "com.example.bank", "nonce": "n-asked"}); err == nil {
		t.Fatal("pushd's attestation as another app")
	}
	if err := c.gate(&wire.Peer{}, svc.KeySign, json.RawMessage(`not json`)); err != nil {
		t.Fatalf("root's request that does not parse is the handler's to answer: %v", err)
	}
	if err := c.gate(pushd, "sign\nphone-keystored: forged", json.RawMessage(`{}`)); err == nil {
		t.Fatal("a made-up method")
	}
	log.SetOutput(os.Stderr)
	var refused []string
	for _, l := range strings.Split(logged.String(), "\n") {
		if strings.Contains(l, "refused") {
			refused = append(refused, l)
		}
	}
	if len(refused) != 3 || strings.Contains(logged.String(), "\nphone-keystored: forged") {
		t.Fatalf("refusals logged:\n%s", logged.String())
	}
	for _, l := range refused {
		if !strings.Contains(l, "uid 9806 gid 9806 pid 3") {
			t.Errorf("%q does not name the caller", l)
		}
	}
	for _, asked := range []string{"com.example.bank", "n-asked", "developer_mode"} {
		if strings.Contains(logged.String(), asked) {
			t.Errorf("the log has what was asked (%s):\n%s", asked, logged.String())
		}
	}
}

// Over a socket, by the credentials the kernel gives: this test's process
// as keystored's own user (the Shell on a developer machine) has every
// method; as a member of the group (keystored made to take this process's
// own group as phone-pushd's, and another user as its own), the push
// identity's attestation alone.
func TestCallersOverTheSocket(t *testing.T) {
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	serve := func(name string, c callers) *wire.Client {
		path := filepath.Join(dir, name)
		go func() { _ = wire.ServeGated(path, c.gate, handler(ks, nil)) }()
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			cl, err := wire.Dial(path)
			if err == nil {
				t.Cleanup(func() { cl.Close() })
				return cl
			}
			if time.Now().After(end) {
				t.Fatal(err)
			}
		}
	}
	attest := func(cl *wire.Client, app string) error {
		var a ui.Attestation
		if err := cl.Call(svc.KeyAttest, map[string]string{"app": app, "nonce": "n"}, &a); err != nil {
			return err
		}
		if a.AppID != app {
			return fmt.Errorf("attested %q, asked %q", a.AppID, app)
		}
		return nil
	}
	shell := serve("own.sock", callersOf(os.Geteuid()))
	var st keystore.LockStatus
	if err := attest(shell, "com.example.bank"); err != nil {
		t.Fatal(err)
	}
	if err := shell.Call(keystore.MethodLockStatus, nil, &st); err != nil {
		t.Fatal(err)
	}
	if err := shell.Call(wire.GoRuntime, nil, nil); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		t.Skip("as root this process is root to keystored too")
	}
	group := serve("group.sock", callers{self: uint32(os.Geteuid()) + 1, pushd: os.Getegid()})
	if err := attest(group, push.RegisterApp); err != nil {
		t.Fatal(err)
	}
	for _, refused := range []error{
		attest(group, "com.example.bank"),
		group.Call(keystore.MethodLockStatus, nil, &st),
		group.Call(wire.GoRuntime, nil, nil),
	} {
		if refused == nil || !strings.Contains(refused.Error(), ": refused: the group "+push.Group) {
			t.Errorf("the group: %v", refused)
		}
	}
}

// phone-keystored serves through the gate and says whom it answers; its
// own user, the Shell on a developer machine, still has every method.
func TestMainAnswersItsOwnUser(t *testing.T) {
	k := startKeystored(t, t.TempDir(), "")
	var st keystore.LockStatus
	if err := k.call(keystore.MethodLockStatus, nil, &st); err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("callers: root and uid %d every method", os.Geteuid()); !strings.Contains(k.log.String(), want) {
		t.Fatalf("no %q in:\n%s", want, k.log.String())
	}
}
