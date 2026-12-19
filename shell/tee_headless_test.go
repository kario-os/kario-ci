package shell

import (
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
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/keystore/ta"
	"github.com/kario-os/kario/svc"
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
	// signsStatements: sign signs a statement too (a 1.0 TA);
	// statesOtherKey, statesOtherTA: the statement names another key or
	// UUID than the TA's.
	signsStatements, statesOtherKey, statesOtherTA bool
	// supplicant: tee-supplicant's state, as systemctl shows it.
	supplicant string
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
			if strings.HasPrefix(string(msg), ta.StatementTag) && !f.signsStatements {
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
	oldClient, oldDev, oldTA, oldExec, oldCtl := teeClient, teeDevice, teeTADir, teeExec, systemctl
	t.Cleanup(func() { teeClient, teeDevice, teeTADir, teeExec, systemctl = oldClient, oldDev, oldTA, oldExec, oldCtl })
	teeClient, teeDevice, teeTADir = filepath.Join(dir, "phone-tee-test"), filepath.Join(dir, "tee0"), filepath.Join(dir, "optee_armtz")
	teeExec, systemctl = f.exec(t), f.systemctl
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
		"PHONE-TEE p256: protocol 1.1, algorithms 0x6; a 65-byte public key, the same in a new session; a 64-byte signature verified in the REE; deleted",
		"PHONE-TEE ed25519: protocol 1.1, algorithms 0x6; a 32-byte public key, the same in a new session; a 64-byte signature verified in the REE; deleted",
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
// phone-tee-test (f.exec) sees the same device key.
type rigTA struct{ f *fakeTA }

const rigDevice = "ed25519/device"

func (a rigTA) Version() (uint32, uint32, error) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	return a.f.proto, a.f.algs, nil
}

func (a rigTA) key() (ed25519.PrivateKey, error) {
	if k, ok := a.f.keys[rigDevice].(ed25519.PrivateKey); ok {
		return k, nil
	}
	return nil, &ta.Error{Op: "fake", Result: ta.ResultItemNotFound, Origin: ta.OriginTrustedApp}
}

func (a rigTA) Generate(ta.Alg, uint32) ([]byte, error) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	if _, err := a.key(); err == nil {
		return nil, &ta.Error{Op: "fake", Result: ta.ResultAccessConflict, Origin: ta.OriginTrustedApp}
	}
	_, k, err := ed25519.GenerateKey(rand.Reader)
	a.f.keys[rigDevice] = k
	return k.Public().(ed25519.PublicKey), err
}

func (a rigTA) PublicKey(ta.Alg, uint32) ([]byte, error) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	k, err := a.key()
	if err != nil {
		return nil, err
	}
	return k.Public().(ed25519.PublicKey), nil
}

func (a rigTA) Sign(_ ta.Alg, _ uint32, msg []byte) ([]byte, error) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	k, err := a.key()
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(string(msg), ta.StatementTag) && !a.f.signsStatements {
		return nil, &ta.Error{Op: "fake", Result: ta.ResultAccessDenied, Origin: ta.OriginTrustedApp}
	}
	return ed25519.Sign(k, msg), nil
}

func (a rigTA) Statement(nonce, deviceID, pubSM2 string) ([]byte, []byte, error) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	k, err := a.key()
	if err != nil {
		return nil, nil, err
	}
	pub, uuid := k.Public().(ed25519.PublicKey), ta.UUID
	if a.f.statesOtherKey {
		pub, _, _ = ed25519.GenerateKey(rand.Reader)
	}
	if a.f.statesOtherTA {
		uuid = "00000000-0000-0000-0000-000000000000"
	}
	st := []byte(ta.StatementV0 + nonce + "|" + deviceID + "|" + base64.StdEncoding.EncodeToString(pub) + "|" + pubSM2 + "|" + uuid)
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
		return ks.Attest(p.App, p.Nonce, p.Alg)
	case svc.KeyCSR:
		id, pub, pubSM2 := ks.CSR()
		return map[string]string{"device_id": id, "device_pub": pub, "device_pub_sm2": pubSM2}, nil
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

const keystoreTEECase = "== tee\nrequire-tee\nrequire-svc phone-keystored\nkeystore-tee %d\n"

// The run's phone-keystored keeps its device key in the TA, hands over the
// TA's statement of its keys, keeps the key the TA refuses to delete,
// comes back with it when started again, refuses to start without
// tee-supplicant, and serves the same key once it is back.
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
	pub := k.devicePub(t)
	for _, want := range []string{fmt.Sprintf("PHONE-KEYSTORE-TEE: the device key %x is the TA's", pub),
		"the TA's statement of the keys verified with it and names the TA " + ta.UUID + ", which refuses to sign one handed to it and to delete the device key"} {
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
	if want := []string{"sign ed25519 device " + ta.StatementV0}; !slices.Equal(handed, want) {
		t.Errorf("phone-tee-test signed %q, want %q", handed, want)
	}
	if want := []string{"delete ed25519 device"}; !slices.Equal(deleted, want) {
		t.Errorf("phone-tee-test deleted %q, want %q", deleted, want)
	}
	ks := k.store()
	if up != "active" || ks == nil {
		t.Fatalf("left tee-supplicant %s, phone-keystored serving %v", up, ks != nil)
	}
	if _, devPub, _ := ks.CSR(); devPub != base64.StdEncoding.EncodeToString(pub) {
		t.Errorf("phone-keystored's device key %s, the TA's %x", devPub, pub)
	}
	if _, err := os.Stat(filepath.Join(r.C.cfg.StateDir, "keystore", "device.key")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("device.key: %v", err)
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
		{"a 1.0 TA, whose SIGN signs a statement", func(_ *testing.T, k *keystoredRig) { k.f.signsStatements = true },
			"keystore-tee: the TA's SIGN signed a statement handed to it"},
		{"a TA whose DELETE takes the device key", func(_ *testing.T, k *keystoredRig) { k.f.deletesDevice = true },
			"keystore-tee: the TA's DELETE deleted the device key"},
		{"a statement of another key", func(_ *testing.T, k *keystoredRig) { k.f.statesOtherKey = true }, "keystore-tee: the TA stated"},
		{"a statement naming another TA", func(_ *testing.T, k *keystoredRig) { k.f.statesOtherTA = true }, "keystore-tee: the TA stated"},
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
			r.Run(fmt.Sprintf(keystoreTEECase, 300))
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
