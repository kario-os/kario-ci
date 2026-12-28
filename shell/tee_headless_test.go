package shell

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/datacrypt/datacrypttest"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/keystore/ta"
	"github.com/kario-os/kario/keystore/ta/tatest"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wipe"
	"github.com/kario-os/kario/wire"
)

// fakeTA plays phone-tee-test and Kario's TA behind it, its keys in
// memory, and the faults the step must catch.
type fakeTA struct {
	mu    sync.Mutex
	proto uint32
	algs  uint32
	keys  map[string]any
	calls []string
	// otherPub: public answers another key; badSig: sign signs another
	// message; keepOnDelete: delete leaves the key; deletesDevice: delete
	// takes the device key too (a TA before CFG_TA_VERSION 3).
	otherPub, badSig, keepOnDelete, deletesDevice bool
	// signsStatements: sign signs a statement too (a 1.0 TA); signsV1:
	// it refuses v0 alone; statesOtherKey, statesOtherTA, statesOtherP256:
	// the statement names another key, UUID or (v1) P-256 key than the TA's.
	signsStatements, signsV1, statesOtherKey, statesOtherTA, statesOtherP256 bool
	// supplicant: tee-supplicant's state, as systemctl shows it.
	supplicant string
	// For phone-tee-test run as a user (execAs): pinned, the TA answers
	// root and keystored (0: rigKeystored) alone; rootOnly, it refuses
	// keystored DELETE; noGroup, /dev/tee0 opens for root alone. as: each
	// run's uid, groups and arguments.
	pinned, rootOnly, noGroup bool
	keystored                 uint32
	as                        []string
}

// The tee-clients step's group and phone-keystored's uid, as the rig has them.
const (
	rigTeeGroup  = 4242
	rigKeystored = 9821
)

// execAs is exec run as cred's user, as the TA answers that user.
func (f *fakeTA) execAs(t *testing.T) func(context.Context, *syscall.Credential, ...string) ([]byte, []byte, error) {
	run := f.exec(t)
	return func(ctx context.Context, cred *syscall.Credential, args ...string) ([]byte, []byte, error) {
		f.mu.Lock()
		f.as = append(f.as, fmt.Sprintf("%d %v %s", cred.Uid, cred.Groups, strings.Join(args, " ")))
		pinned, rootOnly, noGroup, ks := f.pinned, f.rootOnly, f.noGroup, f.keystored
		f.mu.Unlock()
		if ks == 0 {
			ks = rigKeystored
		}
		switch {
		case (noGroup && cred.Uid != 0) || !slices.Contains(cred.Groups, rigTeeGroup):
			return nil, []byte("phone-tee-test: initialize context: TEEC error 0xffff0008 (origin 1)\n"), errors.New("exit status 1")
		case pinned && cred.Uid != 0 && cred.Uid != ks:
			return f.fail("open session", ta.ResultAccessDenied)
		case rootOnly && cred.Uid == ks && args[0] == "delete":
			return f.fail("delete", ta.ResultAccessDenied)
		}
		return run(ctx, args...)
	}
}

// refusesSign: SIGN refuses msg, a statement; call with f.mu held.
func (f *fakeTA) refusesSign(msg []byte) bool {
	if f.signsV1 && strings.HasPrefix(string(msg), ta.StatementV1) {
		return false
	}
	return strings.HasPrefix(string(msg), ta.StatementTag) && !f.signsStatements
}

func (f *fakeTA) fail(verb string, code uint32) ([]byte, []byte, error) {
	return nil, fmt.Appendf(nil, "phone-tee-test: %s: TEEC error 0x%08x (origin 4)\n", verb, code), errors.New("exit status 1")
}

func pubOf(t *testing.T, k any) []byte {
	switch k := k.(type) {
	case *ecdsa.PrivateKey:
		b, err := k.PublicKey.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		return b
	case ed25519.PrivateKey:
		return k.Public().(ed25519.PublicKey)
	}
	t.Fatalf("no key %T", k)
	return nil
}

func newKey(t *testing.T, a ta.Alg) any {
	if a == ta.P256 {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func (f *fakeTA) exec(t *testing.T) func(context.Context, ...string) ([]byte, []byte, error) {
	return func(_ context.Context, args ...string) ([]byte, []byte, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, strings.Join(args, " "))
		if args[0] == "version" {
			return fmt.Appendf(nil, "protocol %08x algs %08x\n", f.proto, f.algs), nil, nil
		}
		alg, err := ta.ParseAlg(args[1])
		if err != nil {
			return nil, []byte(err.Error()), errors.New("exit status 2")
		}
		name := args[1] + "/" + args[2]
		k, ok := f.keys[name]
		switch args[0] {
		case "generate":
			if ok {
				return f.fail("generate", 0xffff0003)
			}
			k = newKey(t, alg)
			f.keys[name] = k
			return []byte(hex.EncodeToString(pubOf(t, k)) + "\n"), nil, nil
		case "public":
			if !ok {
				return f.fail("public", 0xffff0008)
			}
			if f.otherPub {
				k = newKey(t, alg)
			}
			return []byte(hex.EncodeToString(pubOf(t, k)) + "\n"), nil, nil
		case "sign":
			if !ok {
				return f.fail("sign", 0xffff0008)
			}
			msg, _ := hex.DecodeString(args[3])
			if f.refusesSign(msg) {
				return f.fail("sign", ta.ResultAccessDenied)
			}
			if f.badSig {
				msg = append(msg, 'x')
			}
			var sig []byte
			switch k := k.(type) {
			case *ecdsa.PrivateKey:
				h := sha256.Sum256(msg)
				r, s, err := ecdsa.Sign(rand.Reader, k, h[:])
				if err != nil {
					t.Fatal(err)
				}
				sig = make([]byte, ta.SigLen)
				r.FillBytes(sig[:32])
				s.FillBytes(sig[32:])
			case ed25519.PrivateKey:
				sig = ed25519.Sign(k, msg)
			}
			return []byte(hex.EncodeToString(sig) + "\n"), nil, nil
		case "delete":
			if args[2] == "device" && !f.deletesDevice {
				return f.fail("delete", ta.ResultAccessDenied)
			}
			if !ok {
				return f.fail("delete", 0xffff0008)
			}
			if !f.keepOnDelete {
				delete(f.keys, name)
			}
			return []byte("deleted\n"), nil, nil
		}
		return nil, []byte("usage"), errors.New("exit status 2")
	}
}

func (f *fakeTA) systemctl(args ...string) ([]byte, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if args[len(args)-1] != teeSupplicant {
		return nil, []byte("no such unit"), errors.New("exit status 5")
	}
	if f.supplicant != "active" {
		return fmt.Appendf(nil, "LoadState=loaded\nActiveState=%s\nMainPID=0\n", f.supplicant), nil, nil
	}
	return []byte("LoadState=loaded\nActiveState=active\nMainPID=321\n"), nil, nil
}

// startFakeTA points the steps at f, and at a client, a driver and a TA
// file that are there, until the test ends.
func startFakeTA(t *testing.T, f *fakeTA) string {
	t.Helper()
	dir := t.TempDir()
	for _, p := range []string{"phone-tee-test", "tee0", filepath.Join("optee_armtz", ta.UUID+".ta")} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, p), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldClient, oldDev, oldTA, oldExec, oldAs, oldCtl := teeClient, teeDevice, teeTADir, teeExec, teeExecAs, systemctl
	t.Cleanup(func() {
		teeClient, teeDevice, teeTADir, teeExec, teeExecAs, systemctl = oldClient, oldDev, oldTA, oldExec, oldAs, oldCtl
	})
	teeClient, teeDevice, teeTADir = filepath.Join(dir, "phone-tee-test"), filepath.Join(dir, "tee0"), filepath.Join(dir, "optee_armtz")
	teeExec, teeExecAs, systemctl = f.exec(t), f.execAs(t), f.systemctl
	return dir
}

func newFakeTA() *fakeTA {
	return &fakeTA{proto: ta.Protocol, algs: 1<<ta.P256 | 1<<ta.Ed25519, keys: map[string]any{}, supplicant: "active"}
}

func TestTeeTASignsAndCleansUp(t *testing.T) {
	f := newFakeTA()
	startFakeTA(t, f)
	device := newKey(t, ta.P256)
	f.keys["p256/device"] = device
	// One a run cut off before its end left behind.
	f.keys["p256/selftest"] = newKey(t, ta.P256)
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run("== tee\nrequire-tee\ntee-ta p256 3000\ntee-ta ed25519\n")
	if got := caseLine(r.Cases); got != "tee PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
	}
	for _, want := range []string{
		"PHONE-TEE p256: protocol 1.7, algorithms 0x6; a 65-byte public key, the same in a new session; a 64-byte signature verified in the REE; deleted",
		"PHONE-TEE ed25519: protocol 1.7, algorithms 0x6; a 32-byte public key, the same in a new session; a 64-byte signature verified in the REE; deleted",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var verbs, want []string
	for _, c := range f.calls {
		if w := strings.Fields(c); w[0] == "sign" {
			msg, _ := hex.DecodeString(w[3])
			if !strings.HasPrefix(string(msg), "kario-tee-selftest|"+w[1]+"|") {
				t.Errorf("signed %q", msg)
			}
			c = strings.Join(w[:3], " ")
		}
		verbs = append(verbs, c)
	}
	for _, alg := range []string{"p256", "ed25519"} {
		want = append(want, "version")
		for _, verb := range []string{"delete", "generate", "public", "sign", "delete", "public"} {
			want = append(want, verb+" "+alg+" selftest")
		}
	}
	if !slices.Equal(verbs, want) {
		t.Errorf("phone-tee-test ran\n%q, want\n%q", verbs, want)
	}
	if len(f.keys) != 1 || f.keys["p256/device"] != device {
		t.Errorf("left the TA with %v, want the device key alone, untouched", slices.Sorted(maps.Keys(f.keys)))
	}
}

func TestTeeTAFailures(t *testing.T) {
	for _, c := range []struct {
		name  string
		step  string
		setup func(f *fakeTA, dir string)
		want  string
	}{
		{"another key read back", "tee-ta p256", func(f *fakeTA, _ string) { f.otherPub = true }, "is not the one generated"},
		{"a signature of another message", "tee-ta p256", func(f *fakeTA, _ string) { f.badSig = true },
			"the TA's signature, checked in the REE: p256: the signature does not verify"},
		{"ed25519's too", "tee-ta ed25519", func(f *fakeTA, _ string) { f.badSig = true }, "ed25519: the signature does not verify"},
		{"a key delete leaves", "tee-ta p256", func(f *fakeTA, _ string) { f.keepOnDelete = true }, "the key is still there after delete"},
		{"another major", "tee-ta p256", func(f *fakeTA, _ string) { f.proto = 0x00020001 }, "the TA speaks protocol 2.1, the Shell 1.x"},
		{"no Ed25519 in this TEE", "tee-ta ed25519", func(f *fakeTA, _ string) { f.algs = 1 << ta.P256 }, "the TA does not offer ed25519 (algorithms 0x2)"},
		{"no tee-supplicant", "tee-ta p256 300", func(f *fakeTA, _ string) { f.supplicant = "failed" },
			"tee-ta: " + teeSupplicant + " is not running (failed)"},
		{"no driver", "tee-ta p256", func(_ *fakeTA, dir string) { os.Remove(filepath.Join(dir, "tee0")) }, "tee-ta: no TEE driver"},
		{"no TA", "tee-ta p256", func(_ *fakeTA, dir string) { os.Remove(filepath.Join(dir, "optee_armtz", ta.UUID+".ta")) }, "tee-ta: no Kario TA"},
		{"no algorithm", "tee-ta rsa", func(*fakeTA, string) {}, "usage: tee-ta"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeTA()
			dir := startFakeTA(t, f)
			c.setup(f, dir)
			var out strings.Builder
			r := &Runner{C: snapCore(t), Out: &out}
			r.Run("== tee\nrequire-tee\n" + c.step + "\n")
			if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "tee FAIL" || !strings.Contains(m, c.want) {
				t.Errorf("got %s: %q, want %q\n%s", got, m, c.want, out.String())
			}
		})
	}
}

// Every image but the TEE overlay's, and the host: no client, skipped.
func TestTeeSkipsWithoutClient(t *testing.T) {
	f := newFakeTA()
	startFakeTA(t, f)
	teeClient = filepath.Join(t.TempDir(), "none")
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run("== tee\nrequire-tee\ntee-ta p256\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "tee SKIP" || !strings.Contains(m, "needs tee: no phone-tee-test") {
		t.Fatalf("got %s: %s\n%s", got, m, out.String())
	}
	if len(f.calls) != 0 {
		t.Errorf("ran phone-tee-test while skipping: %q", f.calls)
	}
}

// rigTA is Kario's TA as keystore's TEE backend reaches it, on f's keys:
// phone-tee-test (f.exec) sees the same device keys.
type rigTA struct{ f *fakeTA }

const (
	rigDevice     = "ed25519/device"
	rigDeviceP256 = "p256/device"
)

func (a rigTA) Version() (uint32, uint32, error) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	return a.f.proto, a.f.algs, nil
}

// key is the device key of alg; call with f.mu held.
func (a rigTA) key(alg ta.Alg) (any, error) {
	if !ta.Offers(a.f.algs, alg) {
		return nil, &ta.Error{Op: "fake", Result: ta.ResultNotSupported, Origin: ta.OriginTrustedApp}
	}
	if k, ok := a.f.keys[alg.String()+"/device"]; ok {
		return k, nil
	}
	return nil, &ta.Error{Op: "fake", Result: ta.ResultItemNotFound, Origin: ta.OriginTrustedApp}
}

// rigPub is k's public half as the TA answers it.
func rigPub(k any) []byte {
	switch k := k.(type) {
	case *ecdsa.PrivateKey:
		b, _ := k.PublicKey.Bytes()
		return b
	case ed25519.PrivateKey:
		return k.Public().(ed25519.PublicKey)
	}
	return nil
}

func (a rigTA) Generate(alg ta.Alg, _ uint32) ([]byte, error) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	if _, err := a.key(alg); err == nil {
		return nil, &ta.Error{Op: "fake", Result: ta.ResultAccessConflict, Origin: ta.OriginTrustedApp}
	} else if !ta.IsResult(err, ta.ResultItemNotFound) {
		return nil, err
	}
	var k any
	if alg == ta.P256 {
		k, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	} else {
		_, k, _ = ed25519.GenerateKey(rand.Reader)
	}
	a.f.keys[alg.String()+"/device"] = k
	return rigPub(k), nil
}

func (a rigTA) PublicKey(alg ta.Alg, _ uint32) ([]byte, error) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	k, err := a.key(alg)
	if err != nil {
		return nil, err
	}
	return rigPub(k), nil
}

func (a rigTA) Sign(alg ta.Alg, _ uint32, msg []byte) ([]byte, error) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	k, err := a.key(alg)
	if err != nil {
		return nil, err
	}
	if a.f.refusesSign(msg) {
		return nil, &ta.Error{Op: "fake", Result: ta.ResultAccessDenied, Origin: ta.OriginTrustedApp}
	}
	ek, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return ed25519.Sign(k.(ed25519.PrivateKey), msg), nil
	}
	h := sha256.Sum256(msg)
	r, s, err := ecdsa.Sign(rand.Reader, ek, h[:])
	if err != nil {
		return nil, err
	}
	sig := make([]byte, ta.SigLen)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return sig, nil
}

func (a rigTA) Statement(nonce, deviceID, pubSM2 string) ([]byte, []byte, error) {
	return a.statement(false, nonce, deviceID, pubSM2)
}

func (a rigTA) StatementV1(nonce, deviceID, pubSM2 string) ([]byte, []byte, error) {
	return a.statement(true, nonce, deviceID, pubSM2)
}

func (a rigTA) statement(v1 bool, nonce, deviceID, pubSM2 string) ([]byte, []byte, error) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	if v1 && a.f.proto < ta.StatementV1Protocol {
		return nil, nil, &ta.Error{Op: "fake", Result: ta.ResultNotSupported, Origin: ta.OriginTrustedApp}
	}
	dk, err := a.key(ta.Ed25519)
	if err != nil {
		return nil, nil, err
	}
	k := dk.(ed25519.PrivateKey)
	pub, uuid := k.Public().(ed25519.PublicKey), ta.UUID
	if a.f.statesOtherKey {
		pub, _, _ = ed25519.GenerateKey(rand.Reader)
	}
	if a.f.statesOtherTA {
		uuid = "00000000-0000-0000-0000-000000000000"
	}
	b64 := base64.StdEncoding.EncodeToString
	st := []byte(ta.StatementV0 + nonce + "|" + deviceID + "|" + b64(pub) + "|" + pubSM2 + "|" + uuid)
	if v1 {
		var p256 []byte
		if pk, err := a.key(ta.P256); err == nil {
			p256 = rigPub(pk)
		}
		if a.f.statesOtherP256 {
			other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			p256 = rigPub(other)
		}
		st = []byte(ta.StatementV1 + nonce + "|" + deviceID + "|" + b64(pub) + "|" + pubSM2 + "|" + b64(p256) + "|" + uuid)
	}
	return st, ed25519.Sign(k, st), nil
}

func (rigTA) Close() error { return nil }

// keystoredRig is the run's phone-keystored on the Shell's keystored.sock,
// opening the Shell's state dir as phone-keystored does
// (keystore.OpenSelected) with f's TA, which does not answer while
// tee-supplicant is stopped. kill is its supervisor's: the process ends
// and is started again until one opens, each logging as phone-keystored
// does into the run's phone-keystored.log; systemctl stops and starts
// tee-supplicant. fallback: a phone-keystored that takes software keys
// when the TEE does not answer; evidence: what it makes of the TA's
// statement before handing it over (nil: nothing).
type keystoredRig struct {
	f        *fakeTA
	tee      keystore.TEE
	state    string
	log      string
	fallback bool
	evidence func(*keystore.TEEEvidence) *keystore.TEEEvidence
	mu       sync.Mutex
	ks       *keystore.Store
	done     bool
}

func startKeystoredRig(t *testing.T, r *Runner, f *fakeTA) *keystoredRig {
	t.Helper()
	startFakeTA(t, f)
	c := r.C
	k := &keystoredRig{f: f, state: c.cfg.StateDir, log: filepath.Join(c.cfg.RunDir, keystoredSvc+".log")}
	k.tee = keystore.TEE{Device: teeDevice, TAFile: filepath.Join(teeTADir, ta.UUID+".ta"), Dial: func(string) (keystore.TA, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.supplicant != "active" {
			return nil, ta.ErrTimeout
		}
		return rigTA{f}, nil
	}}
	t.Cleanup(func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		k.done = true
	})
	systemctl, r.KillService = k.systemctl, k.kill
	sock := c.svcSock(keystoredSvc)
	go wire.Serve(sock, k.handle)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(sock); err == nil {
			return k
		}
		if time.Now().After(end) {
			t.Fatal("the rig's keystored.sock did not appear")
		}
	}
}

// start is one process of phone-keystored: whether it opened.
func (k *keystoredRig) start() bool {
	ks, why, err := keystore.OpenSelected(k.state, k.tee)
	if err != nil && k.fallback {
		ks, err = keystore.Open(k.state)
		why = "software: the fallback"
	}
	line := "device key: " + why
	if err != nil {
		line = err.Error()
	}
	if f, ferr := os.OpenFile(k.log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); ferr == nil {
		fmt.Fprintf(f, "phone-keystored: 2026/12/13 12:00:00 %s\n", line)
		f.Close()
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.ks = ks
	return err == nil
}

func (k *keystoredRig) kill(name string) error {
	if name != keystoredSvc {
		return errors.New("no service " + name)
	}
	k.mu.Lock()
	k.ks = nil
	k.mu.Unlock()
	go func() {
		for !k.start() {
			time.Sleep(10 * time.Millisecond)
			k.mu.Lock()
			done := k.done
			k.mu.Unlock()
			if done {
				return
			}
		}
	}()
	return nil
}

func (k *keystoredRig) store() *keystore.Store {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.ks
}

func (k *keystoredRig) handle(method string, params json.RawMessage) (any, error) {
	ks := k.store()
	if ks == nil {
		return nil, errors.New("phone-keystored is not running")
	}
	var p struct{ App, Nonce, Alg string }
	_ = json.Unmarshal(params, &p)
	switch method {
	case svc.KeyAttest:
		if p.App == keystore.ProvisionApp {
			return ks.AttestProvision(p.Nonce, p.Alg)
		}
		return ks.Attest(p.App, p.Nonce, p.Alg)
	case svc.KeyCSR:
		id, pub, pubSM2 := ks.CSR()
		return map[string]string{"device_id": id, "device_pub": pub, "device_pub_sm2": pubSM2, "device_pub_p256": ks.DevicePubP256()}, nil
	case svc.KeyTEEStatement:
		ev, err := ks.TEEEvidence(p.Nonce)
		if err == nil && k.evidence != nil {
			ev = k.evidence(ev)
		}
		return ev, err
	}
	return nil, errors.New("unknown method " + method)
}

func (k *keystoredRig) systemctl(args ...string) ([]byte, []byte, error) {
	if len(args) == 2 && args[1] == teeSupplicant && (args[0] == "stop" || args[0] == "start") {
		k.f.mu.Lock()
		defer k.f.mu.Unlock()
		k.f.supplicant = map[string]string{"stop": "inactive", "start": "active"}[args[0]]
		return nil, nil, nil
	}
	return k.f.systemctl(args...)
}

func (k *keystoredRig) devicePub(t *testing.T) []byte {
	t.Helper()
	k.f.mu.Lock()
	defer k.f.mu.Unlock()
	return pubOf(t, k.f.keys[rigDevice])
}

func (k *keystoredRig) devicePubP256(t *testing.T) []byte {
	t.Helper()
	k.f.mu.Lock()
	defer k.f.mu.Unlock()
	return pubOf(t, k.f.keys[rigDeviceP256])
}

const keystoreTEECase = "== tee\nrequire-tee\nrequire-svc phone-keystored\nkeystore-tee %d\n"

// rigFailLimit is the failure tests' limit of a step through the rig: a
// case without tee-supplicant or without an attestation waits all of it;
// the others need it for phone-keystored, which answers over its socket
// and starts again off the step, attested every 250 ms.
const rigFailLimit = 2000

// The run's phone-keystored keeps its device keys, Ed25519 and P-256, in
// the TA, hands over the TA's statement v1 of its keys, naming both, and
// the P-256 key's proof of possession, keeps the keys the TA refuses to
// delete, comes back with them when started again, refuses to start
// without tee-supplicant, and serves the same keys once it is back. The
// step hands SIGN the statement v0 and v1 to refuse.
func TestKeystoreTEE(t *testing.T) {
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	f := newFakeTA()
	k := startKeystoredRig(t, r, f)
	k.start()
	r.Run(fmt.Sprintf(keystoreTEECase, 5000))
	if got := caseLine(r.Cases); got != "tee PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
	}
	pub, pubP256 := k.devicePub(t), k.devicePubP256(t)
	for _, want := range []string{fmt.Sprintf("PHONE-KEYSTORE-TEE: the device key %x is the TA's", pub),
		fmt.Sprintf("the P-256 device key %x is the TA's, its attestation verified against the device certificate and its proof of possession against the request's key, no keystore/device-p256.key; ", pubP256),
		"the TA's statement v1 of the keys verified with the device key and names the P-256 one and the TA " + ta.UUID + ", which refuses to sign a statement handed to it (v0 or v1) and to delete either device key"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
	said, _ := os.ReadFile(k.log)
	for _, want := range []string{keystore.TEEReason + ", a new phone", keystore.TEEReason + ", as ", keystore.NoSoftwareKey} {
		if !strings.Contains(string(said), want) {
			t.Errorf("phone-keystored did not log %q:\n%s", want, said)
		}
	}
	f.mu.Lock()
	up := f.supplicant
	var handed, deleted []string
	for _, c := range f.calls {
		switch w := strings.Fields(c); w[0] {
		case "sign":
			msg, _ := hex.DecodeString(w[3])
			handed = append(handed, strings.Join(w[:3], " ")+" "+string(msg[:min(len(msg), len(ta.StatementV0))]))
		case "delete":
			deleted = append(deleted, c)
		}
	}
	f.mu.Unlock()
	if want := []string{"sign ed25519 device " + ta.StatementV0, "sign ed25519 device " + ta.StatementV1}; !slices.Equal(handed, want) {
		t.Errorf("phone-tee-test signed %q, want %q", handed, want)
	}
	if want := []string{"delete ed25519 device", "delete p256 device"}; !slices.Equal(deleted, want) {
		t.Errorf("phone-tee-test deleted %q, want %q", deleted, want)
	}
	ks := k.store()
	if up != "active" || ks == nil {
		t.Fatalf("left tee-supplicant %s, phone-keystored serving %v", up, ks != nil)
	}
	if _, devPub, _ := ks.CSR(); devPub != base64.StdEncoding.EncodeToString(pub) || ks.DevicePubP256() != base64.StdEncoding.EncodeToString(pubP256) {
		t.Errorf("phone-keystored's device keys %s %s, the TA's %x %x", devPub, ks.DevicePubP256(), pub, pubP256)
	}
	for _, name := range []string{"device.key", "device-p256.key"} {
		if _, err := os.Stat(filepath.Join(r.C.cfg.StateDir, "keystore", name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestKeystoreTEEFailures(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, k *keystoredRig)
		want  string
	}{
		{"a software keystore", func(t *testing.T, k *keystoredRig) {
			if _, err := keystore.Open(k.state); err != nil {
				t.Fatal(err)
			}
		}, teeNoKey},
		{"a fallback to software keys", func(_ *testing.T, k *keystoredRig) { k.fallback = true },
			"keystore-tee: with " + teeSupplicant + " stopped: phone-keystored took software keys"},
		{"another key in the TA", func(t *testing.T, k *keystoredRig) {
			k.start()
			k.f.mu.Lock()
			defer k.f.mu.Unlock()
			k.f.keys[rigDevice] = newKey(t, ta.Ed25519)
		}, "the TEE's signature does not verify with its device key"},
		{"the P-256 device key in software", func(_ *testing.T, k *keystoredRig) { k.f.algs = 1 << ta.Ed25519 },
			"a software device key beside the TA's (keystore/device-p256.key)"},
		{"another P-256 key in the TA", func(t *testing.T, k *keystoredRig) {
			k.start()
			k.f.mu.Lock()
			defer k.f.mu.Unlock()
			k.f.keys[rigDeviceP256] = newKey(t, ta.P256)
		}, "the TEE's signature does not verify with its P-256 device key"},
		{"a 1.0 TA, whose SIGN signs a statement", func(_ *testing.T, k *keystoredRig) { k.f.signsStatements = true },
			"keystore-tee: the TA's SIGN signed a statement handed to it"},
		{"a TA whose DELETE takes the device key", func(_ *testing.T, k *keystoredRig) { k.f.deletesDevice = true },
			"keystore-tee: the TA's DELETE deleted the device key"},
		{"a TA whose SIGN signs a statement v1", func(_ *testing.T, k *keystoredRig) { k.f.signsV1 = true },
			`keystore-tee: the TA's SIGN signed a statement handed to it, "kario-tee-keys-v1|"`},
		{"a statement of another key", func(_ *testing.T, k *keystoredRig) { k.f.statesOtherKey = true }, "keystore-tee: the TA stated"},
		{"a statement naming another TA", func(_ *testing.T, k *keystoredRig) { k.f.statesOtherTA = true }, "keystore-tee: the TA stated"},
		{"a statement v1 of another P-256 key", func(_ *testing.T, k *keystoredRig) { k.f.statesOtherP256 = true }, "keystore-tee: the TA stated"},
		{"a TA of 1.6, before statement v1", func(_ *testing.T, k *keystoredRig) { k.f.proto = ta.ApartProtocol },
			"keystore-tee: the TA's statement (kario-ta-device-key) covers the Ed25519 chain alone: not v1 (kario-ta-device-keys-v1) naming the P-256 device key"},
		{"a statement v1 handed over as v0", func(_ *testing.T, k *keystoredRig) {
			k.evidence = func(ev *keystore.TEEEvidence) *keystore.TEEEvidence {
				ev.Format = keystore.TEEFormat
				return ev
			}
		}, "keystore-tee: the TEE statement is not signed by the device key"},
		{"no statement from phone-keystored", func(_ *testing.T, k *keystoredRig) {
			k.evidence = func(*keystore.TEEEvidence) *keystore.TEEEvidence { return nil }
		}, "keystore-tee: phone-keystored offers no statement of the TA's"},
		{"a statement handed over as another TA's", func(_ *testing.T, k *keystoredRig) {
			k.evidence = func(ev *keystore.TEEEvidence) *keystore.TEEEvidence {
				ev.TA = "00000000-0000-0000-0000-000000000000"
				return ev
			}
		}, "not Kario's " + ta.UUID},
		{"no tee-supplicant", func(_ *testing.T, k *keystoredRig) { k.f.supplicant = "failed" },
			"keystore-tee: " + teeSupplicant + " is not running (failed)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out strings.Builder
			r := &Runner{C: snapCore(t), Out: &out}
			f := newFakeTA()
			k := startKeystoredRig(t, r, f)
			c.setup(t, k)
			if k.store() == nil {
				k.start()
			}
			r.Run(fmt.Sprintf(keystoreTEECase, rigFailLimit))
			if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "tee FAIL" || !strings.Contains(m, c.want) {
				t.Errorf("got %s: %q, want %q\n%s", got, m, c.want, out.String())
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if c.name != "no tee-supplicant" && f.supplicant != "active" {
				t.Errorf("left tee-supplicant %s", f.supplicant)
			}
		})
	}
}

// Without a supervisor to end and start phone-keystored (systemd's, on
// a phone), the case is skipped.
func TestKeystoreTEESkipsWithoutSupervisor(t *testing.T) {
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	f := newFakeTA()
	k := startKeystoredRig(t, r, f)
	k.start()
	r.KillService = nil
	r.Run(fmt.Sprintf(keystoreTEECase, 300))
	if got := caseLine(r.Cases); got != "tee SKIP" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
	}
}

const (
	teeClientsCase = "== tee\nrequire-tee\ntee-clients %d\n"
	// keystoredStatus is /proc/<pid>/status of the system's phone-keystored.
	keystoredStatus = "Name:\tphone-keystore\nUid:\t9821\t9821\t9821\t9821\nGid:\t9821\t9821\t9821\t9821\nGroups:\t4242 \n"
)

// startTeeClients points the tee-clients step at f and at the rig's
// phone-keystored as the system's, whose process status is status.
func startTeeClients(t *testing.T, r *Runner, f *fakeTA, status string) *keystoredRig {
	t.Helper()
	k := startKeystoredRig(t, r, f)
	k.start()
	proc := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proc, "77"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proc, "77", "status"), []byte(status), 0o644); err != nil {
		t.Fatal(err)
	}
	oldProc, oldLookup, oldSock, oldCtl := procRoot, teeLookup, teeKeystoredSock, systemctl
	t.Cleanup(func() { procRoot, teeLookup, teeKeystoredSock, systemctl = oldProc, oldLookup, oldSock, oldCtl })
	procRoot, teeKeystoredSock = proc, r.C.svcSock(keystoredSvc)
	teeLookup = func(name string, group bool) (uint32, error) {
		switch {
		case group && name == teeClientGroup:
			return rigTeeGroup, nil
		case !group && name == keystoredSvc:
			return rigKeystored, nil
		}
		return 0, errors.New("no " + name)
	}
	systemctl = func(args ...string) ([]byte, []byte, error) {
		if args[len(args)-1] == teeKeystoredUnit {
			return []byte("LoadState=loaded\nActiveState=active\nMainPID=77\n"), nil, nil
		}
		return oldCtl(args...)
	}
	return k
}

// Kario's TA answers root and phone-keystored alone: phone-tee-test as
// nobody in teeclnt is refused its session, as phone-keystored answered
// but refused DELETE; the system's phone-keystored, its own user in
// teeclnt, hands over the TA's statement v1 of the TA's device keys.
func TestTeeClients(t *testing.T) {
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	f := newFakeTA()
	f.pinned, f.rootOnly = true, true
	k := startTeeClients(t, r, f, keystoredStatus)
	r.Run(fmt.Sprintf(teeClientsCase, 5000))
	if got := caseLine(r.Cases); got != "tee PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
	}
	want := fmt.Sprintf("PHONE-TEE-CLIENTS: uid 65534 in teeclnt refused its session by the TA; phone-keystored (uid 9821) answered, refused DELETE (root's alone); root answered; phone-keystored.service, uid 9821 in teeclnt, handed over the TA's statement v1 of the device key %x and the P-256 device key %x, verified", k.devicePub(t), k.devicePubP256(t))
	if !strings.Contains(out.String(), want) {
		t.Errorf("no %q in\n%s", want, out.String())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if want := []string{"65534 [4242] version", "9821 [4242] version", "9821 [4242] delete p256 selftest"}; !slices.Equal(f.as, want) {
		t.Errorf("phone-tee-test ran as\n%q, want\n%q", f.as, want)
	}
}

// The TA before this check answers any user that opens /dev/tee0: the
// step fails on it, as on a TA built for another uid, one that lets
// phone-keystored delete, a /dev/tee0 the group does not open, and a
// system phone-keystored that is root's, outside teeclnt, on a key that
// is not the TA's (saying why, as it logged), on a P-256 key not the
// TA's, handing over no statement, or v0 alone (a TA of 1.6).
func TestTeeClientsFailures(t *testing.T) {
	for _, c := range []struct {
		name   string
		status string
		setup  func(t *testing.T, f *fakeTA, k *keystoredRig)
		want   string
	}{
		{"the TA answering anyone", "", func(_ *testing.T, f *fakeTA, _ *keystoredRig) { f.pinned, f.rootOnly = false, false },
			"tee-clients: the TA answered uid 65534, in teeclnt, neither root nor phone-keystored: protocol"},
		{"a TA built for another uid", "", func(_ *testing.T, f *fakeTA, _ *keystoredRig) { f.keystored = 9822 },
			"tee-clients: as phone-keystored (uid 9821, in teeclnt): \"\" phone-tee-test version: exit status 1: phone-tee-test: " + teeRefused},
		{"a TA that lets phone-keystored delete", "", func(_ *testing.T, f *fakeTA, _ *keystoredRig) { f.rootOnly = false },
			"tee-clients: phone-keystored's DELETE: phone-tee-test delete p256 selftest: exit status 1: phone-tee-test: delete: TEEC error 0xffff0008"},
		{"/dev/tee0 not the group's", "", func(_ *testing.T, f *fakeTA, _ *keystoredRig) { f.noGroup = true },
			"tee-clients: uid 65534, in teeclnt: phone-tee-test version: exit status 1: phone-tee-test: initialize context"},
		{"the system's phone-keystored as root", strings.ReplaceAll(keystoredStatus, "Uid:\t9821\t9821", "Uid:\t0\t0"), nil,
			"tee-clients: phone-keystored.service: process 77 runs as uid [0 0 9821 9821], not phone-keystored's 9821"},
		{"the system's phone-keystored outside teeclnt", strings.ReplaceAll(keystoredStatus, "4242", ""), nil,
			"tee-clients: phone-keystored.service: process 77 is in the groups [], not in teeclnt (4242)"},
		{"the system's phone-keystored on a key not the TA's", "", func(t *testing.T, f *fakeTA, _ *keystoredRig) {
			f.mu.Lock()
			f.keys[rigDevice] = newKey(t, ta.Ed25519)
			f.mu.Unlock()
			old := unitJournal
			t.Cleanup(func() { unitJournal = old })
			unitJournal = func(unit string) ([]byte, error) {
				if unit != teeKeystoredUnit {
					return nil, fmt.Errorf("journal of %s", unit)
				}
				return []byte(`{"MESSAGE":"phone-keystored: 2026/12/20 05:20:00 device key: software: the TEE's TA does not answer: no"}` + "\n"), nil
			}
		}, "the TA's is "},
		{"the system's phone-keystored handing over no statement", "", func(_ *testing.T, _ *fakeTA, k *keystoredRig) {
			k.evidence = func(*keystore.TEEEvidence) *keystore.TEEEvidence { return nil }
		}, "tee-clients: phone-keystored.service: it offers no statement of the TA's"},
		{"the system's phone-keystored on a P-256 key the TA does not hold", "", func(t *testing.T, f *fakeTA, _ *keystoredRig) {
			f.mu.Lock()
			f.keys[rigDeviceP256] = newKey(t, ta.P256)
			f.mu.Unlock()
			old := unitJournal
			t.Cleanup(func() { unitJournal = old })
			unitJournal = func(unit string) ([]byte, error) { return nil, fmt.Errorf("journal of %s", unit) }
		}, "tee-clients: phone-keystored.service: its request names the P-256 device key "},
		{"the system's phone-keystored on a TA of 1.6", "", func(_ *testing.T, f *fakeTA, k *keystoredRig) {
			f.mu.Lock()
			f.proto = ta.ApartProtocol
			f.mu.Unlock()
			k.start()
		}, "tee-clients: phone-keystored.service: the TA's statement (kario-ta-device-key) covers the Ed25519 chain alone"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out strings.Builder
			r := &Runner{C: snapCore(t), Out: &out}
			f := newFakeTA()
			f.pinned, f.rootOnly = true, true
			k := startTeeClients(t, r, f, cmp.Or(c.status, keystoredStatus))
			if c.setup != nil {
				c.setup(t, f, k)
			}
			r.Run(fmt.Sprintf(teeClientsCase, rigFailLimit))
			if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "tee FAIL" || !strings.Contains(m, c.want) {
				t.Errorf("got %s: %q, want %q\n%s", got, m, c.want, out.String())
			}
			if m := r.Cases[0].Message; strings.Contains(c.name, "not the TA's") &&
				!strings.HasSuffix(m, " (device key: software: the TEE's TA does not answer: no)") {
				t.Errorf("the reason phone-keystored logged is not in %q", m)
			}
		})
	}
}

// dataTA is Kario's TA's data keys (tatest's) behind the sessions the
// tee-data step opens, and the faults it must catch.
type dataTA struct {
	mu    sync.Mutex
	d     *tatest.Data
	proto uint32
	pin   []byte
	// anyPIN: an unwrap takes any PIN; keepsRetired: a retire destroys
	// nothing; retiresAll: a retire keeping a wrap that is not there
	// destroys the others; forgets: a new session finds no wrap;
	// keepsDestroyed: a destroy destroys nothing; inREEFS: the TA's
	// objects are in OP-TEE's REE FS (teeREEFS), lost with it, as before
	// protocol 1.3.
	anyPIN, keepsRetired, retiresAll, forgets bool
	keepsDestroyed, inREEFS                   bool
	dials, closed                             int
	// tick: the TA's time that passes before each PIN_CHECK and
	// PIN_TRIES, as on a real TA, whose PIN_TRIES answers what is left of
	// a wait.
	tick time.Duration
	// tee: the device key's (rigTA's), nil for none.
	tee *fakeTA
}

type dataSession struct{ f *dataTA }

// startDataTA points the tee-data step at f, its driver and tee-supplicant
// fakeTA's, until the test ends.
func startDataTA(t *testing.T, f *dataTA) *fakeTA {
	t.Helper()
	tee := newFakeTA()
	startFakeTA(t, tee)
	old := teeDial
	t.Cleanup(func() { teeDial = old })
	teeDial = func(device string, limit time.Duration) (teeData, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if device != teeDevice || limit <= 0 {
			return nil, fmt.Errorf("dialled %s within %v", device, limit)
		}
		f.dials++
		if f.forgets && f.dials > 1 {
			f.d = tatest.NewData()
		}
		return dataSession{f}, nil
	}
	return tee
}

func (s dataSession) Version() (uint32, uint32, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	return s.f.proto, 1 << ta.Ed25519, nil
}

func (s dataSession) DataNew(class, head, pin []byte) ([]byte, [ta.DataIDLen]byte, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	return s.f.d.DataNew(class, head, pin)
}

func (s dataSession) DataUnwrap(class, blob, pin []byte) ([]byte, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if s.f.anyPIN && len(pin) > 0 {
		pin = s.f.pin
	}
	return s.f.d.DataUnwrap(class, blob, pin)
}

func (s dataSession) DataRewrap(class, head, blob, old, pin []byte) ([]byte, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.pin = bytes.Clone(pin)
	return s.f.d.DataRewrap(class, head, blob, old, pin)
}

func (s dataSession) DataRetire(class, keep []byte) error {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if s.f.keepsRetired {
		return nil
	}
	err := s.f.d.DataRetire(class, keep)
	if s.f.retiresAll && ta.IsResult(err, ta.ResultItemNotFound) {
		d := tatest.NewData()
		d.HUK = s.f.d.HUK
		s.f.d = d
	}
	return err
}

func (s dataSession) DataDestroy(domain []byte) error {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if s.f.keepsDestroyed {
		return nil
	}
	return s.f.d.DataDestroy(domain)
}

func (s dataSession) PINEnroll(class, pin []byte) error {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	return s.f.d.PINEnroll(class, pin)
}

func (s dataSession) PINCheck(class, pin []byte) (int, time.Duration, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.d.Advance(s.f.tick)
	return s.f.d.PINCheck(class, pin)
}

func (s dataSession) PINTries(class []byte) (int, time.Duration, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.d.Advance(s.f.tick)
	return s.f.d.PINTries(class)
}

func (s dataSession) PINForget(class []byte) error {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	return s.f.d.PINForget(class)
}

func (s dataSession) PublicKey(a ta.Alg, key uint32) ([]byte, error) {
	if s.f.tee == nil {
		return nil, &ta.Error{Op: "fake", Result: ta.ResultItemNotFound, Origin: ta.OriginTrustedApp}
	}
	return rigTA{s.f.tee}.PublicKey(a, key)
}

func (s dataSession) Close() error {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.closed++
	return nil
}

const teeDataCase = "== tee\nrequire-tee\ntee-data %d\n"

// The step's wraps are of a class of its own: the one a run cut off left
// is retired, and the step leaves the TA one wrap, the last, in two
// sessions it closes.
func TestTeeData(t *testing.T) {
	f := &dataTA{d: tatest.NewData(), proto: ta.Protocol}
	startDataTA(t, f)
	head := make([]byte, ta.DataHeadLen)
	head[0] = ta.DataVersion
	if _, _, err := f.d.DataNew(teeDataClass, head, nil); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run(fmt.Sprintf(teeDataCase, 3000))
	if got := caseLine(r.Cases); got != "tee PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
	}
	if !strings.Contains(out.String(), "PHONE-TEE-DATA: protocol 1.7; a 64-byte key made in the TA, unwrapped under its identifier ") {
		t.Errorf("no PHONE-TEE-DATA line in\n%s", out.String())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if n := f.d.Wraps(teeDataClass); n != 1 || f.dials != 2 || f.closed != 2 {
		t.Errorf("left %d wraps; %d sessions, %d closed", n, f.dials, f.closed)
	}
	if strings.HasPrefix(string(teeDataClass), "kario-data-") {
		t.Error("the step's class is a data class's")
	}
}

func TestTeeDataFailures(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(f *dataTA, tee *fakeTA)
		want  string
	}{
		{"a TA without data keys", func(f *dataTA, _ *fakeTA) { f.proto = 0x00010001 }, "tee-data: the TA speaks protocol 1.1, its data keys are 1.7's"},
		{"another major", func(f *dataTA, _ *fakeTA) { f.proto = 0x00020002 }, "tee-data: the TA speaks protocol 2.2"},
		{"any PIN opens", func(f *dataTA, _ *fakeTA) { f.anyPIN = true }, "tee-data: under another PIN: <nil>, not MAC_INVALID"},
		{"a retire destroys nothing", func(f *dataTA, _ *fakeTA) { f.keepsRetired = true }, "tee-data: DATA_RETIRE keeping a wrap that is not there: <nil>"},
		{"a retire keeping nothing destroys all", func(f *dataTA, _ *fakeTA) { f.retiresAll = true },
			"tee-data: after a retire keeping a wrap that is not there: "},
		{"a new session finds nothing", func(f *dataTA, _ *fakeTA) { f.forgets = true }, "tee-data: the kept wrap, in a new session: "},
		{"the TA fails", func(f *dataTA, _ *fakeTA) { f.d.Fail = ta.ErrTimeout }, "tee-data: DATA_NEW: "},
		{"no tee-supplicant", func(_ *dataTA, tee *fakeTA) { tee.supplicant = "failed" }, "tee-data: " + teeSupplicant + " is not running (failed)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &dataTA{d: tatest.NewData(), proto: ta.Protocol}
			tee := startDataTA(t, f)
			c.setup(f, tee)
			var out strings.Builder
			r := &Runner{C: snapCore(t), Out: &out}
			r.Run(fmt.Sprintf(teeDataCase, 300))
			if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "tee FAIL" || !strings.Contains(m, c.want) {
				t.Errorf("got %s: %q, want %q\n%s", got, m, c.want, out.String())
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.dials != f.closed {
				t.Errorf("%d sessions, %d closed", f.dials, f.closed)
			}
		})
	}
}

// resetTA is Kario's TA as keystore's TEE backend reaches it for the
// tee-reset step's state directory: rigTA's device key, and the data keys
// the step's own sessions see.
type resetTA struct {
	rigTA
	dataSession
}

func (a resetTA) Version() (uint32, uint32, error) { return a.rigTA.Version() }

func (a resetTA) PublicKey(alg ta.Alg, key uint32) ([]byte, error) {
	return a.rigTA.PublicKey(alg, key)
}

func (resetTA) Close() error { return nil }

// startResetTA points the tee-reset step at f, with a device key in the
// TA, OP-TEE's REE FS in a directory of the test's holding "before", and
// a systemctl that stops and starts tee-supplicant (f.started).
func startResetTA(t *testing.T, f *dataTA) *fakeTA {
	t.Helper()
	tee := startDataTA(t, f)
	f.tee = tee
	tee.keys[rigDevice] = newKey(t, ta.Ed25519)
	oldREE, oldStore, oldCtl := teeREEFS, teeStore, systemctl
	t.Cleanup(func() { teeREEFS, teeStore, systemctl = oldREE, oldStore, oldCtl })
	teeREEFS = filepath.Join(t.TempDir(), "tee")
	if err := os.MkdirAll(teeREEFS, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(teeREEFS, "dirf.db"), []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	teeStore = func(device string) keystore.TEE {
		return keystore.TEE{Device: device, TAFile: filepath.Join(teeTADir, ta.UUID+".ta"), Dial: func(string) (keystore.TA, error) {
			return resetTA{rigTA{tee}, dataSession{f}}, nil
		}}
	}
	systemctl = func(args ...string) ([]byte, []byte, error) {
		if len(args) == 2 && args[1] == teeSupplicant && (args[0] == "stop" || args[0] == "start") {
			tee.mu.Lock()
			tee.supplicant = map[string]string{"stop": "inactive", "start": "active"}[args[0]]
			tee.mu.Unlock()
			if args[0] == "start" {
				f.started(t)
			}
			return nil, nil, nil
		}
		return tee.systemctl(args...)
	}
	return tee
}

// started is tee-supplicant starting: systemd makes OP-TEE's REE FS where
// there is none (StateDirectory=tee), and a TA whose objects were there
// (inREEFS) has lost them.
func (f *dataTA) started(t *testing.T) {
	marker := filepath.Join(teeREEFS, "dirf.db")
	if _, err := os.Stat(marker); err == nil {
		return
	}
	if err := os.MkdirAll(teeREEFS, 0o700); err != nil {
		t.Error(err)
	}
	if err := os.WriteFile(marker, []byte("new"), 0o600); err != nil {
		t.Error(err)
	}
	if f.inREEFS {
		f.mu.Lock()
		d := tatest.NewData()
		d.HUK = f.d.HUK
		f.d = d
		f.mu.Unlock()
		f.tee.mu.Lock()
		delete(f.tee.keys, rigDevice)
		f.tee.mu.Unlock()
	}
}

const teeResetCase = "== tee\nrequire-tee\ntee-reset %d\n"

// The TA's objects outlive OP-TEE's REE FS, which is put back as it was;
// a factory reset of a state directory ends its keys in the TA and leaves
// the new installation's, which the record names alone; the step leaves
// no wrap in the TA and closes every session. Before the TEE backend
// recorded and destroyed its installations' domains, the old keys still
// opened after the reset.
func TestTeeReset(t *testing.T) {
	f := &dataTA{d: tatest.NewData(), proto: ta.Protocol}
	tee := startResetTA(t, f)
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run(fmt.Sprintf(teeResetCase, 3000))
	if got := caseLine(r.Cases); got != "tee PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
	}
	if !strings.Contains(out.String(), "PHONE-TEE-RESET: protocol 1.7; with "+teeREEFS+" made anew the TA answered, its device key ") {
		t.Errorf("no PHONE-TEE-RESET line in\n%s", out.String())
	}
	if b, err := os.ReadFile(filepath.Join(teeREEFS, "dirf.db")); err != nil || string(b) != "before" {
		t.Errorf("the REE FS after the step: %q %v", b, err)
	}
	if _, err := os.Lstat(teeREEFS + ".selftest"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("left the REE FS aside: %v", err)
	}
	if tee.supplicant != "active" {
		t.Errorf("left tee-supplicant %s", tee.supplicant)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if n := f.d.Objects(); n != 0 || f.dials != f.closed {
		t.Errorf("left %d wraps in the TA; %d sessions, %d closed", n, f.dials, f.closed)
	}
}

func TestTeeResetFailures(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(f *dataTA, tee *fakeTA)
		want  string
	}{
		{"the TA's objects in the REE FS", func(f *dataTA, _ *fakeTA) { f.inREEFS = true }, " made anew: the device key: "},
		{"a destroy that destroys nothing", func(f *dataTA, _ *fakeTA) { f.keepsDestroyed = true }, "tee-reset: a key of before the factory reset (domain "},
		{"an older TA", func(f *dataTA, tee *fakeTA) { f.proto, tee.proto = 0x00010002, 0x00010002 }, "tee-reset: the TA speaks protocol 1.2, its storage in RPMB is 1.7's"},
		{"a REE FS a run left aside", func(*dataTA, *fakeTA) { os.Mkdir(teeREEFS+".selftest", 0o700) }, ".selftest is there (a run cut short?)"},
		{"no tee-supplicant", func(_ *dataTA, tee *fakeTA) { tee.supplicant = "failed" }, "tee-reset: " + teeSupplicant + " is not running (failed)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &dataTA{d: tatest.NewData(), proto: ta.Protocol}
			tee := startResetTA(t, f)
			c.setup(f, tee)
			var out strings.Builder
			r := &Runner{C: snapCore(t), Out: &out}
			r.Run(fmt.Sprintf(teeResetCase, 300))
			if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "tee FAIL" || !strings.Contains(m, c.want) {
				t.Errorf("got %s: %q, want %q\n%s", got, m, c.want, out.String())
			}
			if b, err := os.ReadFile(filepath.Join(teeREEFS, "dirf.db")); err != nil || string(b) != "before" {
				t.Errorf("the REE FS after the step: %q %v", b, err)
			}
			if c.name != "no tee-supplicant" && tee.supplicant != "active" {
				t.Errorf("left tee-supplicant %s", tee.supplicant)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.dials != f.closed {
				t.Errorf("%d sessions, %d closed", f.dials, f.closed)
			}
		})
	}
}

const teePINCase = "== tee\nrequire-tee\ntee-pin %d\n"

// startPINTA is startResetTA with the step's waits moving the fake TA's
// time; slept has them.
func startPINTA(t *testing.T, f *dataTA) (tee *fakeTA, slept *time.Duration) {
	t.Helper()
	tee = startResetTA(t, f)
	slept = new(time.Duration)
	old := teeSleep
	t.Cleanup(func() { teeSleep = old })
	teeSleep = func(d time.Duration) {
		f.mu.Lock()
		defer f.mu.Unlock()
		*slept += d
		f.d.Advance(d)
	}
	return tee, slept
}

// The TA counts the step's wrong PINs, at its verifier and at its key
// under the PIN, each in a class of its own (protocol 1.6), and refuses
// the right one during the waits, the counts and the waits outliving
// OP-TEE's REE FS and the session; after the waits the right PIN checks
// right and opens the key. A run cut short during a wait leaves the
// classes' records in the TA, which the next run destroys first; the
// step leaves no PIN and no wrap in the TA, the REE FS as it was, and
// closes every session. Before, the step enrolled the PIN and made the
// key in one class, which the TA of 1.6 refuses.
func TestTeePIN(t *testing.T) {
	f := &dataTA{d: tatest.NewData(), proto: ta.Protocol}
	tee, slept := startPINTA(t, f)
	left := bytes.Repeat([]byte{1}, ta.DataPINLen)
	if err := f.d.PINEnroll(teePINClass, left); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		f.d.PINCheck(teePINClass, make([]byte, ta.DataPINLen))
	}
	head := make([]byte, ta.DataHeadLen)
	head[0], head[1] = ta.DataVersion, ta.DataFlagPIN
	if _, _, err := f.d.DataNew(teePINKeyClass, head, left); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run(fmt.Sprintf(teePINCase, 3000))
	if got := caseLine(r.Cases); got != "tee PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
	}
	if want := "PHONE-TEE-PIN: protocol 1.7; 5 wrong PINs counted in the TA through PIN_CHECK, 5 at a key under the PIN through DATA_UNWRAP (a class each), a wait of 30s after the last of each; during it the right PIN refused (PIN_CHECK: the wait; DATA_UNWRAP: ACCESS_DENIED), a wrong one not counted; with " +
		teeREEFS + " made anew, in a new session, the counts and the waits (30s left) still there, the right PIN refused; after the wait the right PIN checked right and unwrapped the key (identifier "; !strings.Contains(out.String(), want) {
		t.Errorf("no PHONE-TEE-PIN line in\n%s", out.String())
	}
	if *slept != 31*time.Second {
		t.Errorf("waited %v", *slept)
	}
	if b, err := os.ReadFile(filepath.Join(teeREEFS, "dirf.db")); err != nil || string(b) != "before" {
		t.Errorf("the REE FS after the step: %q %v", b, err)
	}
	if tee.supplicant != "active" {
		t.Errorf("left tee-supplicant %s", tee.supplicant)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if n, p := f.d.Objects(), f.d.PINRecords(); n != 0 || p != 0 || f.dials != f.closed {
		t.Errorf("left %d wraps and %d PINs in the TA; %d sessions, %d closed", n, p, f.dials, f.closed)
	}
	for _, class := range [][]byte{teePINClass, teePINKeyClass, teeEnrollClass, teeEnrollVerifierClass} {
		if strings.HasPrefix(string(class), "kario-data-") || strings.HasPrefix(string(class), "kario-lock-pin\x00") {
			t.Errorf("the step's class %q is a phone's", class)
		}
	}
}

func TestTeePINFailures(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(f *dataTA, tee *fakeTA)
		want  string
	}{
		{"an older TA", func(f *dataTA, tee *fakeTA) { f.proto, tee.proto = 0x00010003, 0x00010003 }, "tee-pin: the TA speaks protocol 1.3, its PINs are 1.4's"},
		{"the count in the REE FS", func(f *dataTA, _ *fakeTA) { f.inREEFS = true }, " made anew: PIN_TRIES: "},
		{"the TA fails", func(f *dataTA, _ *fakeTA) { f.d.Fail = ta.ErrTimeout }, "tee-pin: DATA_DESTROY of what a run before left: "},
		{"no tee-supplicant", func(_ *dataTA, tee *fakeTA) { tee.supplicant = "failed" }, "tee-pin: " + teeSupplicant + " is not running (failed)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &dataTA{d: tatest.NewData(), proto: ta.Protocol}
			tee, _ := startPINTA(t, f)
			c.setup(f, tee)
			var out strings.Builder
			r := &Runner{C: snapCore(t), Out: &out}
			r.Run(fmt.Sprintf(teePINCase, 300))
			if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "tee FAIL" || !strings.Contains(m, c.want) {
				t.Errorf("got %s: %q, want %q\n%s", got, m, c.want, out.String())
			}
			if b, err := os.ReadFile(filepath.Join(teeREEFS, "dirf.db")); err != nil || string(b) != "before" {
				t.Errorf("the REE FS after the step: %q %v", b, err)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.dials != f.closed {
				t.Errorf("%d sessions, %d closed", f.dials, f.closed)
			}
		})
	}
}

const teePINEnrollCase = "== tee\nrequire-tee\ntee-pin-enroll %d\n"

// The TA keeps a key's count of wrong PINs from a verifier the REE
// enrolls into the key's domain (protocol 1.6): the enrolment and
// PIN_FORGET refused, the check finding no verifier, the count and the
// wait kept; and keeps keys from going under a PIN where a verifier came
// first. A run cut short leaves the classes' records, which the next run
// destroys first; the step leaves nothing in the TA and closes its
// session.
func TestTeePINEnroll(t *testing.T) {
	f := &dataTA{d: tatest.NewData(), proto: ta.Protocol}
	_, slept := startPINTA(t, f)
	if err := f.d.PINEnroll(teeEnrollClass, bytes.Repeat([]byte{1}, ta.DataPINLen)); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run(fmt.Sprintf(teePINEnrollCase, 3000))
	if got := caseLine(r.Cases); got != "tee PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
	}
	if want := "PHONE-TEE-PIN-ENROLL: protocol 1.7; 5 wrong PINs at a key under a PIN counted through DATA_UNWRAP, a wait of 30s; a verifier of a PIN the REE knows into the key's domain: PIN_ENROLL ACCESS_CONFLICT, PIN_CHECK ITEM_NOT_FOUND, PIN_FORGET ACCESS_CONFLICT, the count and the wait (30s left) kept, the right PIN refused; after the wait it unwrapped the key (identifier "; !strings.Contains(out.String(), want) {
		t.Errorf("no PHONE-TEE-PIN-ENROLL line in\n%s", out.String())
	}
	if *slept != 31*time.Second {
		t.Errorf("waited %v", *slept)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if n, p := f.d.Objects(), f.d.PINRecords(); n != 0 || p != 0 || f.dials != f.closed {
		t.Errorf("left %d wraps and %d PINs in the TA; %d sessions, %d closed", n, p, f.dials, f.closed)
	}
}

// What the step catches: a TA that takes the verifier, as before protocol
// 1.6 (the hole: after the wait a right check of it sets the count to 0,
// and wrong PINs at the key go on without a wait), a TA before 1.4, a TA
// failing, no tee-supplicant.
func TestTeePINEnrollFailures(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(f *dataTA, tee *fakeTA)
		want  string
	}{
		{"a TA of 1.5", func(f *dataTA, tee *fakeTA) {
			f.proto, tee.proto, f.d.Shared = ta.ForgetProtocol, ta.ForgetProtocol, true
		},
			"tee-pin-enroll: the count of a key's wrong PINs does not hold: PIN_ENROLL took a verifier of a PIN the REE knows into the domain of a key under a PIN (protocol 1.5; refused from 1.6), and after the wait of 30s a right PIN_CHECK of it set the count of 5 wrong PINs at the key to 0; then 12 more wrong PINs at the key through DATA_UNWRAP, a right check after every 4, and never a wait"},
		{"an older TA", func(f *dataTA, tee *fakeTA) { f.proto, tee.proto = 0x00010003, 0x00010003 }, "tee-pin-enroll: the TA speaks protocol 1.3, its PINs are 1.4's"},
		{"the TA fails", func(f *dataTA, _ *fakeTA) { f.d.Fail = ta.ErrTimeout }, "tee-pin-enroll: DATA_DESTROY of what a run before left: "},
		{"no tee-supplicant", func(_ *dataTA, tee *fakeTA) { tee.supplicant = "failed" }, "tee-pin-enroll: " + teeSupplicant + " is not running (failed)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &dataTA{d: tatest.NewData(), proto: ta.Protocol}
			tee, _ := startPINTA(t, f)
			c.setup(f, tee)
			var out strings.Builder
			r := &Runner{C: snapCore(t), Out: &out}
			r.Run(fmt.Sprintf(teePINEnrollCase, 300))
			if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "tee FAIL" || !strings.Contains(m, c.want) {
				t.Errorf("got %s: %q, want %q\n%s", got, m, c.want, out.String())
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.dials != f.closed {
				t.Errorf("%d sessions, %d closed", f.dials, f.closed)
			}
		})
	}
}

// On a real TA time passes between commands, so PIN_TRIES after the wrong
// PIN that starts a wait answers a little less than the whole wait; both
// PIN steps take what is left. Before, they wanted the whole wait and
// failed on QEMU's OP-TEE ("a wait of 29.973s, not 5 and 30s").
func TestTeePINTimeMoves(t *testing.T) {
	for _, c := range []struct{ name, script, want string }{
		{"tee-pin", teePINCase, "PHONE-TEE-PIN: protocol 1.7; "},
		{"tee-pin-enroll", teePINEnrollCase, "PHONE-TEE-PIN-ENROLL: protocol 1.7; "},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &dataTA{d: tatest.NewData(), proto: ta.Protocol, tick: 50 * time.Millisecond}
			startPINTA(t, f)
			var out strings.Builder
			r := &Runner{C: snapCore(t), Out: &out}
			r.Run(fmt.Sprintf(c.script, 3000))
			if got := caseLine(r.Cases); got != "tee PASS" {
				t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
			}
			if !strings.Contains(out.String(), c.want) {
				t.Errorf("no %q line in\n%s", c.want, out.String())
			}
		})
	}
}

// A TEE step whose only argument is its limit waits that long, not its
// default minute (TestStepTimeoutAlone): before, each failure test's case
// without tee-supplicant waited the minute out.
func TestTeeStepTimeoutAlone(t *testing.T) {
	r := &Runner{C: snapCore(t), Out: &strings.Builder{}}
	f := newFakeTA()
	f.supplicant = "failed"
	startKeystoredRig(t, r, f)
	for _, cmd := range []string{"tee-clients", "keystore-tee", "tee-data", "tee-reset", "tee-pin", "tee-pin-enroll"} {
		t0 := time.Now()
		if err := r.step(cmd, "200"); err == nil || !strings.Contains(err.Error(), teeSupplicant+" is not running (failed)") {
			t.Fatalf("%s 200 without tee-supplicant: %v", cmd, err)
		}
		if d := time.Since(t0); d > 3*time.Second {
			t.Errorf("%s 200 gave up after %v: it waited its default instead", cmd, d.Round(time.Millisecond))
		}
	}
}

const teeRebootCase = "== tee\nrequire-tee\nrequire-env PHONE_TEE_PIN_REBOOT\ntee-pin-reboot %s 3000\n"

// rebootPhone is the machine of the tee-pin-reboot step's boots: the TA
// (f's, its storage kept across them), the system's phone-keystored on a
// state directory of its own over the same TA, the boot's ID and clock;
// a root of the test's holding the step's paths, its state directory and
// record and the persistent area, as the step names them. ends:
// phone-keystored's unit has the TA end the installations a factory reset
// ended before each start (phone-tee's ExecStartPre); quiet: its start
// logs nothing of it; erase: what each boot does first (the system's wipe
// where one was asked for, teeSystemWipe, unless a test says otherwise);
// down: why phone-keystored did not start.
type rebootPhone struct {
	f       *dataTA
	state   string
	ends    bool
	quiet   bool
	erase   func(t *testing.T, varlib, persist string)
	mu      sync.Mutex
	ks      *keystore.Store
	down    error
	journal []string
	boot    int
	up      time.Duration
}

func startRebootPhone(t *testing.T, ends bool) *rebootPhone {
	t.Helper()
	t.Setenv("PHONE_TEE_PIN_REBOOT", "1")
	f := &dataTA{d: tatest.NewData(), proto: ta.Protocol}
	startPINTA(t, f)
	dir := t.TempDir()
	root := filepath.Join(dir, "root")
	p := &rebootPhone{f: f, state: filepath.Join(root, teeSystemState), ends: ends, erase: teeSystemWipe}
	oldFile, oldPersist, oldState, oldSock, oldBoot := teeRebootFile, teePersist, teeSystemState, teeKeystoredSock, bootIDFile
	oldMono, oldJournal, sleep := monoNow, unitJournal, teeSleep
	t.Cleanup(func() {
		teeRebootFile, teePersist, teeSystemState, teeKeystoredSock, bootIDFile = oldFile, oldPersist, oldState, oldSock, oldBoot
		monoNow, unitJournal, teeSleep = oldMono, oldJournal, sleep
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.ks != nil {
			p.ks.CancelSensor()
		}
	})
	teeRebootFile, teePersist, teeSystemState = filepath.Join(root, teeRebootFile), filepath.Join(root, teePersist), p.state
	if err := os.MkdirAll(teePersist, 0o755); err != nil {
		t.Fatal(err)
	}
	teeKeystoredSock, bootIDFile = filepath.Join(dir, "keystored.sock"), filepath.Join(dir, "boot_id")
	monoNow = func() time.Duration {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.up
	}
	teeSleep = func(d time.Duration) {
		sleep(d)
		p.mu.Lock()
		defer p.mu.Unlock()
		p.up += d
	}
	unitJournal = func(unit string) ([]byte, error) {
		if unit != teeKeystoredUnit {
			return nil, fmt.Errorf("journal of %s", unit)
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		var b []byte
		for i, l := range p.journal {
			e, _ := json.Marshal(map[string]string{"__MONOTONIC_TIMESTAMP": fmt.Sprint(1000 + i), "_PID": "42", "MESSAGE": l})
			b = append(append(b, e...), '\n')
		}
		return b, nil
	}
	go wire.Serve(teeKeystoredSock, p.handle)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(teeKeystoredSock); err == nil {
			return p
		}
		if time.Now().After(end) {
			t.Fatal("the system's keystored.sock did not appear")
		}
	}
}

// restart starts the machine again, the step up after its start: a new
// boot, the TEE's time from up; the boot's erase first (p.erase);
// phone-keystored started as its unit has it.
func (p *rebootPhone) restart(t *testing.T, up time.Duration) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.boot++
	if err := os.WriteFile(bootIDFile, []byte(fmt.Sprintf("boot-%d\n", p.boot)), 0o644); err != nil {
		t.Fatal(err)
	}
	p.f.mu.Lock()
	p.f.d.Reboot(up)
	p.f.mu.Unlock()
	p.up = up
	if p.ks != nil {
		p.ks.CancelSensor()
	}
	p.erase(t, filepath.Dir(p.state), teePersist)
	tee := teeStore(teeDevice)
	p.journal = nil
	if p.ends {
		ended, err := keystore.EndInstallations(p.state, tee)
		if err != nil {
			t.Fatal(err)
		}
		if len(ended) > 0 && !p.quiet {
			p.journal = append(p.journal, fmt.Sprintf("phone-keystored: the TA destroyed the domains no longer in use (the installations a factory reset ended, a PIN's a reset replaced): %v", ended))
		}
	}
	p.ks, _, p.down = keystore.OpenSelected(p.state, tee)
}

// loseTA is the TA's storage gone, as an emulated RPMB kept on the data
// partition goes with it: the device key and every PIN record.
func (p *rebootPhone) loseTA() {
	p.f.mu.Lock()
	d := tatest.NewData()
	d.HUK = p.f.d.HUK
	p.f.d = d
	p.f.mu.Unlock()
	p.f.tee.mu.Lock()
	delete(p.f.tee.keys, rigDevice)
	p.f.tee.mu.Unlock()
}

// teeSystemWipe is the system's wipe at boot where a factory reset was
// asked for: Go's wipe.Boot, the same as phone-wipe.service's.
func teeSystemWipe(t *testing.T, varlib, persist string) {
	t.Helper()
	if _, err := wipe.Boot(filepath.Join(varlib, "phone"), persist); err != nil {
		t.Fatal(err)
	}
}

// teeDataWipe is yocto's data-wipe, the phone's shell code of the wipe.
const teeDataWipe = "../yocto/meta-phone/recipes-phone/phone-wipe/files/data-wipe"

// runDataWipe runs sh with args, data-wipe's path in "$1" of a -c's,
// mount, umount, mkfs.ext4 and fstrim stand-ins first in PATH: a directory
// is the partition, a link the mount; mkfs.ext4 empties the partition.
func runDataWipe(t *testing.T, args ...string) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	script, err := filepath.Abs(teeDataWipe)
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	for name, body := range map[string]string{
		"mount":     `[ "$1" = -t ] && shift 2; rmdir "$2" && ln -s "$1" "$2"`,
		"umount":    `rm "$1" && mkdir "$1"`,
		"mkfs.ext4": `for d; do :; done; find "$d" -mindepth 1 -maxdepth 1 -exec rm -rf {} +; mkdir "$d/lost+found"`,
		"fstrim":    `exit 0`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i, a := range args {
		if a == "DATA-WIPE" {
			args[i] = script
		}
	}
	cmd := exec.Command("sh", args...)
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("data-wipe %q: %v\n%s", args, err, out)
	}
}

// teeEmptyWipe is phone-wipe.service where a factory reset was asked for:
// data-wipe empty, the data emptied in place.
func teeEmptyWipe(t *testing.T, varlib, persist string) {
	t.Helper()
	runDataWipe(t, "DATA-WIPE", "empty", varlib, persist)
}

// teeFormatWipe is slot-init on the A/B disk where a factory reset was
// asked for: data-wipe's wipe_format, the data partition (varlib) made
// anew, the state partition (persist, mounted in varlib once the system
// runs) outside it meanwhile, as the initramfs has it.
func teeFormatWipe(t *testing.T, varlib, persist string) {
	t.Helper()
	state, mnt := filepath.Join(t.TempDir(), "state"), t.TempDir()
	if err := os.Rename(persist, state); err != nil {
		t.Fatal(err)
	}
	runDataWipe(t, "-c", `. "$1"; if wipe_requested "$4"; then wipe_format "$2" "$3" "$4"; fi`, "sh", "DATA-WIPE", varlib, mnt, state)
	if err := os.Rename(state, persist); err != nil {
		t.Fatal(err)
	}
}

// teeRescueErase is rescue mode's erase, chosen and confirmed (rescue's
// rescue_erase): the reset asked for in the persistent area, then the
// data partition made anew where a state partition holds that area
// (teeFormatWipe), else emptied in place (wipe_empty, the area the data
// partition's slots/).
func teeRescueErase(withState bool) func(t *testing.T, varlib, persist string) {
	return func(t *testing.T, varlib, persist string) {
		t.Helper()
		if err := wipe.Request(persist, "rescue"); err != nil {
			t.Fatal(err)
		}
		if withState {
			teeFormatWipe(t, varlib, persist)
			return
		}
		if filepath.Dir(persist) != varlib {
			t.Fatalf("without a state partition the persistent area is the data's slots/, not %s", persist)
		}
		runDataWipe(t, "-c", `. "$1"; wipe_empty "$2" "$3"`, "sh", "DATA-WIPE", varlib, persist)
	}
}

func (p *rebootPhone) handle(method string, params json.RawMessage) (any, error) {
	var a struct{ Old, PIN string }
	_ = json.Unmarshal(params, &a)
	p.mu.Lock()
	ks, down := p.ks, p.down
	p.mu.Unlock()
	if down != nil {
		return nil, down
	}
	switch method {
	case keystore.MethodLockStatus:
		return ks.LockStatus(), nil
	case keystore.MethodLockSetPIN:
		return ks.SetLockPIN(a.Old, a.PIN)
	case keystore.MethodLockClearPIN:
		return ks.ClearLockPIN(a.Old)
	case keystore.MethodLockVerify:
		return ks.VerifyLockPIN(a.PIN, 0)
	case keystore.MethodPayStatus:
		return ks.PayStatus(), nil
	case keystore.MethodPaySetPIN:
		return ks.SetPayPIN(a.Old, a.PIN)
	case keystore.MethodParentStatus:
		return ks.ParentStatus(), nil
	case keystore.MethodParentSetPIN:
		return ks.SetParentPIN(a.Old, a.PIN)
	case keystore.MethodParentVerify:
		return ks.VerifyParentPIN(a.PIN)
	case keystore.MethodParentResetPIN:
		return ks.ResetParentPIN(a.PIN)
	}
	return nil, errors.New("unknown method " + method)
}

// run is the step's phase in this boot: what it printed, and its case.
func (p *rebootPhone) run(t *testing.T, phase string) (string, CaseResult) {
	t.Helper()
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run(fmt.Sprintf(teeRebootCase, phase))
	return out.String(), r.Cases[0]
}

// Three boots of one machine. The first: five wrong PINs a minute and a
// half after the step began. After a real restart, the step a minute
// after the boot (the TEE's time before the last try's): the TA counts
// them and gives the whole wait again, refuses the right PIN during it,
// then opens; the phone's lock screen PIN through the system's
// phone-keystored set, removed (its record gone from the TA), set again
// and tried wrong twice; the payment PIN set and tried wrong twice; the
// parental PIN set, tried wrong twice and reset into a domain of its own;
// a factory reset asked for. At the boot after, the wipe done by each of
// the system's ways (Go's, phone-wipe.service's in place, slot-init's
// making the A/B disk's data partition anew), phone-keystored's start has
// the TA destroy the records of those PINs of before (four domains), and a
// lock screen PIN set and cleared there records its domain. The step
// leaves no PIN record in the TA and no file of its own. Its record from
// one boot to the next is where the step puts it: one in /var/lib (before
// 2026-12-21) is lost with the data partition slot-init makes anew.
func TestTeePINReboot(t *testing.T) {
	for _, w := range []struct {
		name  string
		erase func(t *testing.T, varlib, persist string)
	}{
		{"Go's wipe", teeSystemWipe},
		{"phone-wipe.service", teeEmptyWipe},
		{"slot-init on the A/B disk", teeFormatWipe},
	} {
		t.Run(w.name, func(t *testing.T) {
			p := startRebootPhone(t, true)
			p.erase = w.erase
			p.restart(t, time.Minute)
			out, c := p.run(t, "wrong")
			if c.Status != "PASS" {
				t.Fatalf("wrong: %s %s\n%s", c.Status, c.Message, out)
			}
			if want := "PHONE-TEE-PIN-REBOOT: wrong: protocol 1.7; 5 wrong PINs counted in the TA, the last 2m30s after boot boot-1 started, a wait of 30s after it"; !strings.Contains(out, want) {
				t.Errorf("no %q in\n%s", want, out)
			}
			p.restart(t, time.Minute)
			out, c = p.run(t, "wait")
			if c.Status != "PASS" {
				t.Fatalf("wait: %s %s\n%s", c.Status, c.Message, out)
			}
			want := "PHONE-TEE-PIN-REBOOT: wait: protocol 1.7; boot boot-2, at the step 1m0s after it started (the last wrong PIN: 2m30s after boot boot-1 started): the TA counts 5, the whole wait again (30s of 30s); " +
				"the right PIN refused during it, then opened, the count cleared; the class destroyed; the phone's lock screen PIN set through phone-keystored, its record in the TA; removed, the record gone (PIN_FORGET); set again, 2 wrong tries counted in the TA (domain "
			if !strings.Contains(out, want) || !strings.Contains(out, "; a factory reset asked for") {
				t.Errorf("no %q in\n%s", want, out)
			}
			saysOthers(t, out, "; a factory reset asked for")
			if !wipe.Requested(teePersist) {
				t.Error("no factory reset asked for")
			}
			p.restart(t, time.Minute)
			p.checkReset(t)
		})
	}
	if strings.HasPrefix(string(teeRebootClass), "kario-data-") || strings.HasPrefix(string(teeRebootClass), "kario-lock-pin\x00") {
		t.Error("the step's class is a phone's")
	}
}

// Rescue mode's erase, on the A/B disk (its state partition holding the
// persistent area: the data partition made anew) and without a state
// partition (the area the data partition's slots/: emptied in place, as
// the 6T's): a boot sets the three PINs as the wait phase does (the lock
// phase), asking for no factory reset; rescue mode erases; at the boot
// after, the TA keeps no record of those PINs.
func TestTeePINRebootRescue(t *testing.T) {
	for _, withState := range []bool{true, false} {
		t.Run(fmt.Sprintf("state partition %v", withState), func(t *testing.T) {
			p := startRebootPhone(t, true)
			p.restart(t, time.Minute)
			out, c := p.run(t, "lock")
			if c.Status != "PASS" {
				t.Fatalf("lock: %s %s\n%s", c.Status, c.Message, out)
			}
			if want := "PHONE-TEE-PIN-REBOOT: lock: protocol 1.7; boot boot-1: the phone's lock screen PIN set through phone-keystored, its record in the TA; removed, the record gone (PIN_FORGET); set again, 2 wrong tries counted in the TA (domain "; !strings.Contains(out, want) || !strings.Contains(out, "; no factory reset asked for\n") {
				t.Errorf("no %q in\n%s", want, out)
			}
			saysOthers(t, out, "; no factory reset asked for\n")
			if wipe.Requested(teePersist) {
				t.Error("a factory reset asked for")
			}
			teeRescueErase(withState)(t, filepath.Dir(p.state), teePersist)
			p.restart(t, time.Minute)
			p.checkReset(t)
		})
	}
}

// saysOthers: out, the wait or lock phase's, says the payment and parental
// PINs' part (teeRebootOthers) before end: each of the three domains in it
// is a different one.
func saysOthers(t *testing.T, out, end string) {
	t.Helper()
	m := regexp.MustCompile(`; the payment PIN set from the factory default through phone-keystored, 2 wrong tries counted in the TA \(domain ([0-9a-f]{32})\); ` +
		`the parental PIN set, 2 wrong tries counted in the TA \(domain ([0-9a-f]{32})\), reset through the parent's account into a domain of its own \(([0-9a-f]{32})\), which counts none, ` +
		`the old one's verifier dropped \(PIN_CHECK ITEM_NOT_FOUND\) and its 2 tries kept; the new PIN right, the old one wrong, counted in the new domain` + regexp.QuoteMeta(end)).FindStringSubmatch(out)
	if m == nil || m[1] == m[2] || m[2] == m[3] || m[1] == m[3] {
		t.Errorf("no payment and parental PINs' part in three domains of their own, before %q, in\n%s", end, out)
	}
}

// checkReset runs the reset phase, which passes: the TA keeps no record
// of the lock screen, payment and parental PINs of before,
// phone-keystored's start named their four domains; no PIN record left
// in the TA, no file of the step's.
func (p *rebootPhone) checkReset(t *testing.T) {
	t.Helper()
	out, c := p.run(t, "reset")
	if c.Status != "PASS" {
		t.Fatalf("reset: %s %s\n%s", c.Status, c.Message, out)
	}
	want := "PHONE-TEE-PIN-REBOOT: reset: protocol 1.7; the factory reset done (its request gone, a new data salt); phone-keystored started, no lock screen PIN, the payment PIN the factory default, no parental PIN, its start: \"the TA destroyed the domains no longer in use (the installations a factory reset ended, a PIN's a reset replaced): ["
	if !strings.Contains(out, want) || !strings.Contains(out, "PIN_TRIES and PIN_CHECK ITEM_NOT_FOUND), the state directory's record names them no more; the TA's device key the one recorded before; a lock screen PIN set and cleared after it, phone-keystored recording its domain") {
		t.Errorf("no %q in\n%s", want, out)
	}
	m := regexp.MustCompile(`the TA keeps no record of the PINs of before \(the lock screen PIN's domain ([0-9a-f]{32}), the payment PIN's ([0-9a-f]{32}), the parental PIN's ([0-9a-f]{32}) and ([0-9a-f]{32}):`).FindStringSubmatch(out)
	if i := strings.Index(out, want); m == nil || i < 0 {
		t.Errorf("no four domains of before in\n%s", out)
	} else {
		ended, _, _ := strings.Cut(out[i+len(want):], "]")
		for _, d := range m[1:] {
			if !strings.Contains(ended, d) {
				t.Errorf("the start ended [%s], not %s", ended, d)
			}
		}
	}
	if _, err := os.Stat(teeRebootFile); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the step's record: %v", err)
	}
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	if n := p.f.d.PINRecords(); n != 0 {
		t.Errorf("%d PIN records left in the TA", n)
	}
}

// On an image with phone-datakeys, which ends the installations at boot,
// phone-keystored's start finds none left to end and says nothing: the
// reset phase passes, and says so.
func TestTeePINRebootDatakeys(t *testing.T) {
	p := startRebootPhone(t, true)
	p.quiet = true
	ctl := systemctl
	t.Cleanup(func() { systemctl = ctl })
	systemctl = func(args ...string) ([]byte, []byte, error) {
		if slices.Equal(args, []string{"show", "-p", "LoadState", datakeysUnit}) {
			return []byte("LoadState=loaded\n"), nil, nil
		}
		return ctl(args...)
	}
	p.restart(t, time.Minute)
	if out, c := p.run(t, "lock"); c.Status != "PASS" {
		t.Fatalf("lock: %s %s\n%s", c.Status, c.Message, out)
	}
	teeRescueErase(true)(t, filepath.Dir(p.state), teePersist)
	p.restart(t, time.Minute)
	out, c := p.run(t, "reset")
	if want := "its start: nothing in its log (phone-datakeys.service ended the installation at boot);"; c.Status != "PASS" || !strings.Contains(out, want) {
		t.Fatalf("reset: %s %s, want %q\n%s", c.Status, c.Message, want, out)
	}
}

// What the step catches: a TA before protocol 1.5; a machine that did not
// restart; a boot that reaches the step later than the last wrong PIN
// was (no restart to see); a TA that keeps no count across a restart; and
// the lock screen PIN of before still in the TA after the factory reset,
// where nothing ends the installation at phone-keystored's start (before
// phone-tee's ExecStartPre, on an image without phone-datakeys); a record
// phone-keystored cannot read after the sweep rewrote it (root's, not
// handed back); the record of the TA lost with the data (the sweep has
// nothing to go by: the PIN of before still in the TA); the TA's storage
// lost with it (phone-keystored refuses the phone whose device key the
// TA lost), with the record too (a new device key); phone-keystored's
// start naming no domain it ended on an image without phone-datakeys; the
// parental PIN's domain after its reset missing from the record (the TA
// keeps it after the factory reset); a reset asked for before rescue
// mode's erase; a payment PIN set before the lock phase.
func TestTeePINRebootFailures(t *testing.T) {
	for _, c := range []struct {
		name, phase string
		ends        bool
		setup       func(t *testing.T, p *rebootPhone)
		want        string
	}{
		{"an older TA", "wrong", true, func(_ *testing.T, p *rebootPhone) {
			p.f.mu.Lock()
			defer p.f.mu.Unlock()
			p.f.proto = ta.PINProtocol
		},
			"tee-pin-reboot wrong: the TA speaks protocol 1.4, a PIN forgotten and a missing record found are 1.5's"},
		{"not restarted", "wait", true, func(*testing.T, *rebootPhone) {}, "tee-pin-reboot wait: boot boot-1 is the one of the wrong PINs: the machine did not restart"},
		{"a late boot", "wait", true, func(t *testing.T, p *rebootPhone) { p.restart(t, 5*time.Minute) },
			"tee-pin-reboot wait: this boot reached the step 5m0s after it started, the last wrong PIN was 2m30s after the first did"},
		{"no count across a restart", "wait", true, func(t *testing.T, p *rebootPhone) {
			p.f.mu.Lock()
			d := tatest.NewData()
			d.HUK = p.f.d.HUK
			p.f.d = d
			p.f.mu.Unlock()
			p.restart(t, time.Minute)
		}, "tee-pin-reboot wait: PIN_TRIES: "},
		{"the installation not ended", "reset", false, func(t *testing.T, p *rebootPhone) {
			p.restart(t, time.Minute)
			if out, c := p.run(t, "wait"); c.Status != "PASS" {
				t.Fatalf("wait: %s %s\n%s", c.Status, c.Message, out)
			}
			p.restart(t, time.Minute)
		}, "tee-pin-reboot reset: the lock screen PIN of before (domain "},
		{"the record left to root", "reset", true, func(t *testing.T, p *rebootPhone) {
			if os.Geteuid() == 0 {
				t.Skip("root reads a file of mode 0")
			}
			p.restart(t, time.Minute)
			if out, c := p.run(t, "wait"); c.Status != "PASS" {
				t.Fatalf("wait: %s %s\n%s", c.Status, c.Message, out)
			}
			p.restart(t, time.Minute)
			if err := os.Chmod(keystore.DeviceTEEPath(p.state), 0); err != nil {
				t.Fatal(err)
			}
		}, "tee-pin-reboot reset: a lock screen PIN set after the factory reset (phone-keystored writing "},
		{"the record lost with the data", "reset", true, func(t *testing.T, p *rebootPhone) {
			p.restart(t, time.Minute)
			if out, c := p.run(t, "wait"); c.Status != "PASS" {
				t.Fatalf("wait: %s %s\n%s", c.Status, c.Message, out)
			}
			if err := os.Remove(keystore.DeviceTEEPath(p.state)); err != nil {
				t.Fatal(err)
			}
			p.restart(t, time.Minute)
		}, "tee-pin-reboot reset: the lock screen PIN of before (domain "},
		{"the TA's storage lost with the data", "reset", true, func(t *testing.T, p *rebootPhone) {
			p.restart(t, time.Minute)
			if out, c := p.run(t, "wait"); c.Status != "PASS" {
				t.Fatalf("wait: %s %s\n%s", c.Status, c.Message, out)
			}
			p.loseTA()
			p.restart(t, time.Minute)
		}, "the TEE has lost the device key"},
		{"the TA's storage and the record lost with the data", "reset", true, func(t *testing.T, p *rebootPhone) {
			p.restart(t, time.Minute)
			if out, c := p.run(t, "wait"); c.Status != "PASS" {
				t.Fatalf("wait: %s %s\n%s", c.Status, c.Message, out)
			}
			p.loseTA()
			if err := os.Remove(keystore.DeviceTEEPath(p.state)); err != nil {
				t.Fatal(err)
			}
			p.restart(t, time.Minute)
		}, "the erase did not keep the record"},
		{"no word of the domains ended", "reset", true, func(t *testing.T, p *rebootPhone) {
			p.restart(t, time.Minute)
			if out, c := p.run(t, "wait"); c.Status != "PASS" {
				t.Fatalf("wait: %s %s\n%s", c.Status, c.Message, out)
			}
			p.quiet = true
			p.restart(t, time.Minute)
		}, "tee-pin-reboot reset: phone-keystored's start names no domain it ended, and the image has no phone-datakeys.service to have ended "},
		{"the parental PIN's new domain not recorded", "reset", true, func(t *testing.T, p *rebootPhone) {
			p.restart(t, time.Minute)
			if out, c := p.run(t, "wait"); c.Status != "PASS" {
				t.Fatalf("wait: %s %s\n%s", c.Status, c.Message, out)
			}
			var step teeReboot
			raw, err := os.ReadFile(teeRebootFile)
			if err != nil || json.Unmarshal(raw, &step) != nil || len(step.Parent) != 2 {
				t.Fatalf("%s: %s %v", teeRebootFile, raw, err)
			}
			class, _ := hex.DecodeString(step.Parent[1])
			dom := hex.EncodeToString(ta.DataDomain(class))
			path := keystore.DeviceTEEPath(p.state)
			var rec map[string]any
			if raw, err = os.ReadFile(path); err != nil || json.Unmarshal(raw, &rec) != nil {
				t.Fatalf("%s: %s %v", path, raw, err)
			}
			data, _ := rec["data"].([]any)
			if rec["data"] = slices.DeleteFunc(data, func(d any) bool { return d == dom }); len(rec["data"].([]any)) != len(data)-1 {
				t.Fatalf("%s names not %s once: %s", path, dom, raw)
			}
			raw, _ = json.Marshal(rec)
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			p.restart(t, time.Minute)
		}, "tee-pin-reboot reset: the parental PIN of before (domain "},
		{"a reset asked for before rescue mode's erase", "lock", true, func(t *testing.T, p *rebootPhone) {
			if err := wipe.Request(teePersist, "selftest"); err != nil {
				t.Fatal(err)
			}
		}, "tee-pin-reboot lock: a factory reset's request waits already"},
		{"a payment PIN set already", "lock", true, func(t *testing.T, p *rebootPhone) {
			if r, err := p.ks.SetPayPIN(keystore.DefaultPIN, "135790"); err != nil || !r.OK {
				t.Fatalf("%+v %v", r, err)
			}
		}, "tee-pin-reboot lock: the phone's payment and parental PINs: the payment PIN is not the factory default"},
		{"an unknown phase", "sideways", true, func(*testing.T, *rebootPhone) {}, "tee-pin-reboot: \"sideways\": not wrong, wait, lock or reset"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := startRebootPhone(t, c.ends)
			p.restart(t, time.Minute)
			if c.phase != "wrong" && c.phase != "sideways" && c.phase != "lock" {
				if out, r := p.run(t, "wrong"); r.Status != "PASS" {
					t.Fatalf("wrong: %s %s\n%s", r.Status, r.Message, out)
				}
			}
			c.setup(t, p)
			out, r := p.run(t, c.phase)
			if r.Status != "FAIL" || !strings.Contains(r.Message, c.want) {
				t.Errorf("got %s: %q, want %q\n%s", r.Status, r.Message, c.want, out)
			}
		})
	}
}

// bootTA is Kario's TA as phone-datakeys reaches it at boot: the device
// key (rigTA's) and the data keys (tatest's).
type bootTA struct {
	rigTA
	*tatest.Data
}

// datakeysPhone is the phone's state directory after phone-datakeys
// opened it at boot with backend be (the TEE's: f's TA), the device
// class's key added to kern; the step pointed at them, phone-datakeys'
// unit active and its journal saying journal.
type datakeysPhone struct {
	state   string
	kern    *datacrypttest.Kernel
	de      datacrypt.Identifier
	unit    string
	journal []string
}

func startDatakeysPhone(t *testing.T, tee bool) *datakeysPhone {
	t.Helper()
	f := newFakeTA()
	startFakeTA(t, f)
	p := &datakeysPhone{state: filepath.Join(t.TempDir(), "phone"), kern: datacrypttest.New(), unit: "ActiveState=active\nResult=success\n"}
	cfg := keystore.TEE{}
	if tee {
		cfg = keystore.TEE{Device: teeDevice, TAFile: filepath.Join(teeTADir, ta.UUID+".ta"), Required: true,
			Dial: func(string) (keystore.TA, error) { return bootTA{rigTA{f}, tatest.NewData()}, nil }}
	}
	be, why, err := keystore.SelectBackend(p.state, cfg)
	if err != nil {
		t.Fatal(err)
	}
	dk, err := keystore.OpenDataKeys(p.state, be)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{datacrypt.DE, datacrypt.CE} {
		if _, err := dk.Ensure(c); err != nil {
			t.Fatal(err)
		}
	}
	if p.de, err = dk.Add(datacrypt.DE, "", p.kern, p.state); err != nil {
		t.Fatal(err)
	}
	p.journal = []string{"phone-datakeys: the keystore's backend: " + why, "phone-datakeys: the de key " + p.de.String() + ": in the kernel"}
	oldState, oldKern, oldCtl, oldJournal := teeSystemState, teeKernel, systemctl, unitJournal
	t.Cleanup(func() { teeSystemState, teeKernel, systemctl, unitJournal = oldState, oldKern, oldCtl, oldJournal })
	teeSystemState, teeKernel = p.state, p.kern
	systemctl = func(args ...string) ([]byte, []byte, error) {
		if args[len(args)-1] == datakeysUnit {
			return []byte(p.unit), nil, nil
		}
		return f.systemctl(args...)
	}
	unitJournal = func(unit string) ([]byte, error) {
		if unit != datakeysUnit {
			return nil, fmt.Errorf("journal of %s", unit)
		}
		var b []byte
		for i, l := range p.journal {
			e, _ := json.Marshal(map[string]string{"__MONOTONIC_TIMESTAMP": fmt.Sprint(1000 + i), "_PID": "42", "MESSAGE": l})
			b = append(append(b, e...), '\n')
		}
		return b, nil
	}
	return p
}

const datakeysTEECase = "== tee\nrequire-tee\ndatakeys-tee\n"

// The phone's phone-datakeys opened the device class at boot through the
// TA: the unit active, its journal, the state directory's keys.
func TestDatakeysTEE(t *testing.T) {
	p := startDatakeysPhone(t, true)
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run(datakeysTEECase)
	if got := caseLine(r.Cases); got != "tee PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
	}
	want := "PHONE-DATAKEYS-TEE: " + datakeysUnit + " active, its backend the TEE's, the de key " + p.de.String() + " added at boot; in " + p.state + ": "
	if !strings.Contains(out.String(), want) {
		t.Errorf("no %q in\n%s", want, out.String())
	}
}

func TestDatakeysTEEFailures(t *testing.T) {
	for _, c := range []struct {
		name  string
		tee   bool
		setup func(p *datakeysPhone)
		want  string
	}{
		{"the unit failed", true, func(p *datakeysPhone) { p.unit = "ActiveState=failed\nResult=exit-code\n" }, "datakeys-tee: " + datakeysUnit + " is failed (exit-code)"},
		{"software keys", false, func(*datakeysPhone) {}, "datakeys-tee: no \"phone-datakeys: the keystore's backend: " + keystore.TEEReason},
		{"software keys, the journal not saying so", false, func(p *datakeysPhone) {
			p.journal[0] = "phone-datakeys: the keystore's backend: " + keystore.TEEReason + ", a new phone"
		}, "no record of the TA's device key"},
		{"the de key not in the kernel", true, func(p *datakeysPhone) { p.kern.Boot() }, "the de key " + "%s" + " in the kernel: absent"},
		{"the de key not added at boot", true, func(p *datakeysPhone) { p.journal = p.journal[:1] }, ": in the kernel\" in " + datakeysUnit + "'s journal"},
		{"a software device key beside", true, func(p *datakeysPhone) {
			os.WriteFile(filepath.Join(p.state, "keystore", "device.key"), []byte("x"), 0o600)
		}, "a software device key"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := startDatakeysPhone(t, c.tee)
			c.setup(p)
			want := c.want
			if strings.Contains(want, "%s") {
				want = fmt.Sprintf(want, p.de)
			}
			var out strings.Builder
			r := &Runner{C: snapCore(t), Out: &out}
			r.Run(datakeysTEECase)
			if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "tee FAIL" || !strings.Contains(m, want) {
				t.Errorf("got %s: %q, want %q\n%s", got, m, want, out.String())
			}
		})
	}
}
