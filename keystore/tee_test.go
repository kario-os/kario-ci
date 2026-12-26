package keystore

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/gm"
	"github.com/kario-os/kario/keystore/ta"
	"github.com/kario-os/kario/keystore/ta/tatest"
	"github.com/kario-os/kario/ui"
)

// fakeTA is Kario's TA in memory: the Ed25519 and the P-256 device key,
// each made once, SIGN refusing its statements' tag as the TA does, the
// data keys (tatest's), and what a TEE can do wrong. signs and signsP256
// count SIGN's signatures with each key.
type fakeTA struct {
	mu               sync.Mutex
	key              ed25519.PrivateKey
	keyP256          *ecdsa.PrivateKey
	proto, algs      uint32
	signs, signsP256 int
	// fail is every command's error (a TEE that stopped answering).
	fail error
	// statedPub, statedTA: what its statements put in for its key and
	// UUID (nil, "": its own); statedP256: what v1's put in for the P-256
	// key (nil: its own, none where it has none).
	statedPub, statedP256 []byte
	statedTA              string
	data                  *tatest.Data
	// newFail, destroyFail: DataNew's and DataDestroy's error alone.
	newFail, destroyFail error
}

func newFakeTA() *fakeTA {
	return &fakeTA{proto: ta.Protocol, algs: 1<<ta.P256 | 1<<ta.Ed25519, data: tatest.NewData()}
}

func taErr(r uint32) error { return &ta.Error{Op: "fake", Result: r, Origin: ta.OriginTrustedApp} }

func (f *fakeTA) check(a ta.Alg, key uint32) error {
	if f.fail != nil {
		return f.fail
	}
	if !ta.Offers(f.algs, a) || key != ta.KeyDevice {
		return taErr(ta.ResultNotSupported)
	}
	return nil
}

func (f *fakeTA) Version() (uint32, uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.proto, f.algs, f.fail
}

func (f *fakeTA) Generate(a ta.Alg, key uint32) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(a, key); err != nil {
		return nil, err
	}
	if a == ta.P256 {
		if f.keyP256 != nil {
			return nil, taErr(ta.ResultAccessConflict)
		}
		f.keyP256, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		return f.keyP256.PublicKey.Bytes()
	}
	if f.key != nil {
		return nil, taErr(ta.ResultAccessConflict)
	}
	_, f.key, _ = ed25519.GenerateKey(rand.Reader)
	return f.key.Public().(ed25519.PublicKey), nil
}

func (f *fakeTA) PublicKey(a ta.Alg, key uint32) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(a, key); err != nil {
		return nil, err
	}
	if a == ta.P256 {
		if f.keyP256 == nil {
			return nil, taErr(ta.ResultItemNotFound)
		}
		return f.keyP256.PublicKey.Bytes()
	}
	if f.key == nil {
		return nil, taErr(ta.ResultItemNotFound)
	}
	return f.key.Public().(ed25519.PublicKey), nil
}

func (f *fakeTA) Sign(a ta.Alg, key uint32, msg []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(a, key); err != nil {
		return nil, err
	}
	if strings.HasPrefix(string(msg), ta.StatementTag) {
		return nil, taErr(ta.ResultAccessDenied)
	}
	if a == ta.P256 {
		if f.keyP256 == nil {
			return nil, taErr(ta.ResultItemNotFound)
		}
		f.signsP256++
		h := sha256.Sum256(msg)
		r, s, err := ecdsa.Sign(rand.Reader, f.keyP256, h[:])
		if err != nil {
			return nil, err
		}
		sig := make([]byte, ta.SigLen)
		r.FillBytes(sig[:32])
		s.FillBytes(sig[32:])
		return sig, nil
	}
	f.signs++
	return ed25519.Sign(f.key, msg), nil
}

func (f *fakeTA) Statement(nonce, deviceID, pubSM2 string) ([]byte, []byte, error) {
	return f.statement(false, nonce, deviceID, pubSM2)
}

func (f *fakeTA) StatementV1(nonce, deviceID, pubSM2 string) ([]byte, []byte, error) {
	return f.statement(true, nonce, deviceID, pubSM2)
}

func (f *fakeTA) statement(v1 bool, nonce, deviceID, pubSM2 string) ([]byte, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.fail != nil:
		return nil, nil, f.fail
	case v1 && f.proto < ta.StatementV1Protocol:
		return nil, nil, taErr(ta.ResultNotSupported)
	case f.key == nil:
		return nil, nil, taErr(ta.ResultItemNotFound)
	}
	pub, uuid := f.statedPub, f.statedTA
	if pub == nil {
		pub = f.key.Public().(ed25519.PublicKey)
	}
	if uuid == "" {
		uuid = ta.UUID
	}
	st := []byte(ta.StatementV0 + nonce + "|" + deviceID + "|" + b64.EncodeToString(pub) + "|" + pubSM2 + "|" + uuid)
	if v1 {
		p256 := f.statedP256
		if p256 == nil && f.keyP256 != nil {
			p256, _ = f.keyP256.PublicKey.Bytes()
		}
		st = []byte(ta.StatementV1 + nonce + "|" + deviceID + "|" + b64.EncodeToString(pub) + "|" + pubSM2 + "|" + b64.EncodeToString(p256) + "|" + uuid)
	}
	return st, ed25519.Sign(f.key, st), nil
}

func (f *fakeTA) failed() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fail
}

func (f *fakeTA) DataNew(class, head, pin []byte) ([]byte, [ta.DataIDLen]byte, error) {
	if err := f.failed(); err != nil {
		return nil, [ta.DataIDLen]byte{}, err
	}
	f.mu.Lock()
	err := f.newFail
	f.mu.Unlock()
	if err != nil {
		return nil, [ta.DataIDLen]byte{}, err
	}
	return f.data.DataNew(class, head, pin)
}

func (f *fakeTA) DataUnwrap(class, blob, pin []byte) ([]byte, error) {
	if err := f.failed(); err != nil {
		return nil, err
	}
	return f.data.DataUnwrap(class, blob, pin)
}

func (f *fakeTA) DataRewrap(class, head, blob, old, pin []byte) ([]byte, error) {
	if err := f.failed(); err != nil {
		return nil, err
	}
	return f.data.DataRewrap(class, head, blob, old, pin)
}

func (f *fakeTA) DataRetire(class, keep []byte) error {
	if err := f.failed(); err != nil {
		return err
	}
	return f.data.DataRetire(class, keep)
}

func (f *fakeTA) DataDestroy(domain []byte) error {
	if err := f.failed(); err != nil {
		return err
	}
	f.mu.Lock()
	err := f.destroyFail
	f.mu.Unlock()
	if err != nil {
		return err
	}
	return f.data.DataDestroy(domain)
}

func (f *fakeTA) PINEnroll(class, pin []byte) error {
	if err := f.failed(); err != nil {
		return err
	}
	return f.data.PINEnroll(class, pin)
}

func (f *fakeTA) PINCheck(class, pin []byte) (int, time.Duration, error) {
	if err := f.failed(); err != nil {
		return 0, 0, err
	}
	return f.data.PINCheck(class, pin)
}

func (f *fakeTA) PINTries(class []byte) (int, time.Duration, error) {
	if err := f.failed(); err != nil {
		return 0, 0, err
	}
	return f.data.PINTries(class)
}

func (f *fakeTA) PINForget(class []byte) error {
	if err := f.failed(); err != nil {
		return err
	}
	return f.data.PINForget(class)
}

func (f *fakeTA) Close() error { return nil }

func (f *fakeTA) pub() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return b64.EncodeToString(f.key.Public().(ed25519.PublicKey))
}

// pubP256 is the TA's P-256 device key, base64; "" for none.
func (f *fakeTA) pubP256() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.keyP256 == nil {
		return ""
	}
	raw, _ := f.keyP256.PublicKey.Bytes()
	return b64.EncodeToString(raw)
}

// teeOf is a TEE whose driver and TA's file are files in a temporary
// directory, dialling f (counted in dials), or failing with dialErr.
func teeOf(t *testing.T, f *fakeTA, dials *int, dialErr error) TEE {
	t.Helper()
	dir := t.TempDir()
	cfg := TEE{Device: filepath.Join(dir, "tee0"), TAFile: filepath.Join(dir, ta.UUID+".ta")}
	for _, p := range []string{cfg.Device, cfg.TAFile} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Dial = func(device string) (TA, error) {
		*dials++
		if device != cfg.Device {
			return nil, fmt.Errorf("dialled %s", device)
		}
		if dialErr != nil {
			return nil, dialErr
		}
		return f, nil
	}
	return cfg
}

func readDeviceTEE(t *testing.T, state string) deviceTEE {
	t.Helper()
	var rec deviceTEE
	raw, err := os.ReadFile(DeviceTEEPath(state))
	if err != nil || json.Unmarshal(raw, &rec) != nil {
		t.Fatalf("%s: %s %v", DeviceTEEPath(state), raw, err)
	}
	return rec
}

func noFile(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s: %v", path, err)
	}
}

// The TEE backend only where the TA answers and the phone has no software
// device key; once the device key is in the TA, the TEE backend or none.
func TestSelectBackend(t *testing.T) {
	wantSoftware := func(t *testing.T, be Backend, why string, err error, want string) {
		t.Helper()
		if _, ok := be.(*software); !ok || err != nil || !strings.Contains(why, want) {
			t.Errorf("%T %q %v, want software: %s", be, why, err, want)
		}
	}
	t.Run("no TEE", func(t *testing.T) {
		be, why, err := SelectBackend(t.TempDir(), TEE{})
		wantSoftware(t, be, why, err, "no TEE")
		be, why, err = SelectBackend(t.TempDir(), OPTEE(""))
		wantSoftware(t, be, why, err, "no TEE")
	})
	t.Run("no TA or no driver", func(t *testing.T) {
		dials := 0
		cfg := teeOf(t, newFakeTA(), &dials, nil)
		noTA := cfg
		noTA.TAFile += ".gone"
		be, why, err := SelectBackend(t.TempDir(), noTA)
		wantSoftware(t, be, why, err, "no Kario TA")
		noDev := cfg
		noDev.Device += ".gone"
		be, why, err = SelectBackend(t.TempDir(), noDev)
		wantSoftware(t, be, why, err, "no TEE driver")
		if dials != 0 {
			t.Errorf("dialled the TEE %d times", dials)
		}
	})
	t.Run("a software phone stays software", func(t *testing.T) {
		state := t.TempDir()
		if _, err := Open(state); err != nil {
			t.Fatal(err)
		}
		dials := 0
		be, why, err := SelectBackend(state, teeOf(t, newFakeTA(), &dials, nil))
		wantSoftware(t, be, why, err, "keystore/device.key")
		if dials != 0 {
			t.Errorf("dialled the TEE %d times", dials)
		}
		noFile(t, DeviceTEEPath(state))
	})
	t.Run("a TA that does not serve this phone", func(t *testing.T) {
		dials := 0
		be, why, err := SelectBackend(t.TempDir(), teeOf(t, nil, &dials, ta.ErrTimeout))
		wantSoftware(t, be, why, err, "does not answer")
		old := newFakeTA()
		old.proto = 2 << 16
		be, why, err = SelectBackend(t.TempDir(), teeOf(t, old, &dials, nil))
		wantSoftware(t, be, why, err, "protocol 2.0")
		p256 := newFakeTA()
		p256.algs = 1 << ta.P256
		be, why, err = SelectBackend(t.TempDir(), teeOf(t, p256, &dials, nil))
		wantSoftware(t, be, why, err, "no Ed25519")
	})
	t.Run("required: a new phone waits for the TA it has", func(t *testing.T) {
		dials := 0
		cfg := teeOf(t, newFakeTA(), &dials, nil)
		cfg.Required = true
		noDev := cfg
		noDev.Device += ".gone"
		dead := teeOf(t, nil, &dials, ta.ErrTimeout)
		dead.Required = true
		old := newFakeTA()
		old.proto = 2 << 16
		withOld := teeOf(t, old, &dials, nil)
		withOld.Required = true
		for name, c := range map[string]TEE{"no TEE driver": noDev, "does not answer": dead, "protocol 2.0": withOld} {
			state := t.TempDir()
			be, _, err := SelectBackend(state, c)
			if be != nil || err == nil || !strings.Contains(err.Error(), name) || !strings.HasSuffix(err.Error(), "; "+NoSoftwareKey) {
				t.Errorf("%s: %T %v", name, be, err)
			}
			noFile(t, filepath.Join(state, "keystore", "device.key"))
		}
		noTA := cfg
		noTA.TAFile += ".gone"
		be, why, err := SelectBackend(t.TempDir(), noTA)
		wantSoftware(t, be, why, err, "no Kario TA")
		be, why, err = SelectBackend(t.TempDir(), TEE{Required: true})
		wantSoftware(t, be, why, err, "no TEE")
		state := t.TempDir()
		if _, err := Open(state); err != nil {
			t.Fatal(err)
		}
		be, why, err = SelectBackend(state, noDev)
		wantSoftware(t, be, why, err, "keystore/device.key")
		if be, _, err := SelectBackend(t.TempDir(), cfg); err != nil {
			t.Errorf("%T %v", be, err)
		} else if _, ok := be.(*teeBackend); !ok {
			t.Errorf("%T, not the TEE backend", be)
		}
	})
	t.Run("a new phone with a TA", func(t *testing.T) {
		state := t.TempDir()
		f := newFakeTA()
		dials := 0
		be, why, err := SelectBackend(state, teeOf(t, f, &dials, nil))
		if _, ok := be.(*teeBackend); !ok || err != nil || !strings.Contains(why, "a new phone") {
			t.Fatalf("%T %q %v", be, why, err)
		}
		if _, err := OpenWith(state, be); err != nil {
			t.Fatal(err)
		}
		if rec := readDeviceTEE(t, state); rec.TA != ta.UUID || rec.Pub != f.pub() {
			t.Errorf("record %+v, the TA's key %s", rec, f.pub())
		}
		be, why, err = SelectBackend(state, teeOf(t, f, &dials, nil))
		if _, ok := be.(*teeBackend); !ok || err != nil || !strings.Contains(why, "records") {
			t.Fatalf("again: %T %q %v", be, why, err)
		}
		for name, dialErr := range map[string]error{"timeout": ta.ErrTimeout, "no session": taErr(ta.ResultCommunication)} {
			be, _, err := SelectBackend(state, teeOf(t, f, &dials, dialErr))
			if be != nil || err == nil || !strings.Contains(err.Error(), "no software key takes its place") {
				t.Errorf("%s: %T %v", name, be, err)
			}
		}
		if be, _, err := SelectBackend(state, TEE{}); be != nil || err == nil {
			t.Errorf("no TEE any more: %T %v", be, err)
		}
		noFile(t, filepath.Join(state, "keystore", "device.key"))
	})
}

// teeStore is a store over the TEE backend of f, as phone-keystored opens
// it (OpenSelected); an error says no software key takes its place.
func teeStore(t *testing.T, state string, f *fakeTA) (*Store, error) {
	t.Helper()
	dials := 0
	s, why, err := OpenSelected(state, teeOf(t, f, &dials, nil))
	if err != nil {
		if !strings.HasSuffix(err.Error(), "; "+NoSoftwareKey) {
			t.Errorf("a TEE phone's error without %q: %v", NoSoftwareKey, err)
		}
		return nil, err
	}
	if _, ok := s.be.(*teeBackend); !ok || !strings.Contains(why, "the TEE") {
		t.Fatalf("%T (%s), not the TEE backend", s.be, why)
	}
	return s, nil
}

// The device key is the TA's: attestations and app keys' certificates are
// its signatures and verify against the device certificate; the SM2
// chain, app keys, sealing and PINs work as in software, from a seed of
// their own; the level is tee for the Ed25519 chain's device key, not the
// SM2 one's (the P-256 one's: TestTEEBackendP256);
// the key and what was sealed survive a restart.
func TestTEEBackend(t *testing.T) {
	state := t.TempDir()
	f := newFakeTA()
	s, err := teeStore(t, state, f)
	if err != nil {
		t.Fatal(err)
	}
	root, err := LoadRootPub(RootPubPath(state))
	if err != nil {
		t.Fatal(err)
	}
	id, pub, _ := s.CSR()
	if pub != f.pub() || id != DeviceIDFor(f.key.Public().(ed25519.PublicKey)) {
		t.Fatalf("the device key %s (%s) is not the TA's %s", pub, id, f.pub())
	}
	const app, payload = "com.example.pay", `{"amount":1800}`
	signs := f.signs
	for _, alg := range []string{"", AlgSM2} {
		a, err := s.AttestWith(app, "n-"+algName(alg), alg, ui.AttestSignals{DevInstall: true, DevKey: "dev"})
		if err != nil || VerifyAttestation(root, a, app, "n-"+algName(alg)) != nil || a.SigSignalsV2 == "" {
			t.Fatalf("%s attestation: %v %+v", algName(alg), err, a)
		}
		p, err := s.Sign(app, "codes-"+algName(alg), alg, payload)
		if err != nil || VerifySign(root, p, app, "codes-"+algName(alg), payload) != nil || p.Security != ui.SecuritySoftware {
			t.Fatalf("%s sign: %v %+v", algName(alg), err, p)
		}
	}
	if got := f.signs - signs; got != 4 {
		t.Errorf("the TA signed %d times, want 4: the Ed25519 attestation's three statements and the app key's certificate", got)
	}
	sealed, err := s.Seal(app, "notes", []byte("kept"))
	if err != nil {
		t.Fatal(err)
	}
	if r, err := s.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatalf("lock PIN: %+v %v", r, err)
	}
	if lv := [3]string{s.DeviceLevel(""), s.DeviceLevel(AlgSM2), s.LockStatus().Security}; lv != [3]string{ui.SecurityTEE, ui.SecuritySoftware, ui.SecuritySoftware} {
		t.Errorf("levels (Ed25519 device key, SM2 device key, the rest): %v", lv)
	}
	noFile(t, filepath.Join(state, "keystore", "device.key"))
	if _, err := os.Stat(SeedPath(state)); err != nil {
		t.Errorf("the derived secrets' seed: %v", err)
	}

	again, err := teeStore(t, state, f)
	if err != nil {
		t.Fatal(err)
	}
	if id2, pub2, _ := again.CSR(); id2 != id || pub2 != pub {
		t.Errorf("after a restart the device is %s %s, was %s %s", id2, pub2, id, pub)
	}
	if got, err := again.Unseal(app, "notes", sealed); err != nil || string(got) != "kept" {
		t.Errorf("unseal after a restart: %q %v", got, err)
	}
	if r, err := again.VerifyLockPIN("2468", 0); err != nil || !r.OK {
		t.Errorf("lock PIN after a restart: %+v %v", r, err)
	}

	f.fail = ta.ErrTimeout
	if _, err := again.Attest(app, "late", ""); !errors.Is(err, ta.ErrTimeout) {
		t.Errorf("a TEE that stopped answering: %v", err)
	}
	if p, err := again.Sign(app, "codes-ed25519", "", payload); err != nil || VerifySign(root, p, app, "codes-ed25519", payload) != nil {
		t.Errorf("an app key made before, signing in software: %v", err)
	}
	if _, err := again.Sign(app, "new-key", "", payload); !errors.Is(err, ta.ErrTimeout) {
		t.Errorf("a new app key without the TA to certify it: %v", err)
	}
	f.fail = nil

	ca, err := LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, _, pubSM2 := again.CSR()
	csr := CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}
	both, err := ca.CertifySecurity(csr, ui.SecurityTEE)
	if err != nil {
		t.Fatal(err)
	}
	if err := again.InstallCert(both.Cert, both.CertSM2, both.Root); err == nil || !strings.Contains(err.Error(), "keeps it in software") {
		t.Errorf("a tee certificate of the SM2 key, which is in software: %v", err)
	}
	soft, err := ca.Certify(csr)
	if err != nil {
		t.Fatal(err)
	}
	if err := again.InstallCert(both.Cert, soft.CertSM2, both.Root); err != nil {
		t.Fatalf("a tee certificate of the TA's key: %v", err)
	}
	roots, _ := ParseRoots(both.Root)
	for alg, want := range map[string]string{"": ui.SecurityTEE, AlgSM2: ui.SecuritySoftware} {
		a, err := again.Attest(app, "n", alg)
		if err != nil || VerifyAttestation(roots, a, app, "n") != nil || a.Security != want {
			t.Errorf("%s after the factory's certificates: %v %q, want %q", algName(alg), err, a.Security, want)
		}
	}
}

// A new phone's P-256 device key is the TA's, as the Ed25519 one is: made
// there and recorded beside it, no file under keystore/, its level tee;
// the P-256 chain's attestations, app keys' certificates and proof of
// possession are the TA's signatures, verifying against the device
// certificate and the key the request names; the same key after a
// restart, and nothing signed on that chain while the TEE does not
// answer. The station's software certificate of it installs, as does a
// tee one, which a software P-256 key refuses.
func TestTEEBackendP256(t *testing.T) {
	state := t.TempDir()
	f := newFakeTA()
	s, err := teeStore(t, state, f)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.DevicePubP256(); got == "" || got != f.pubP256() || readDeviceTEE(t, state).P256 != got {
		t.Fatalf("the P-256 device key %s, the TA's %s, recorded %+v", got, f.pubP256(), readDeviceTEE(t, state))
	}
	noFile(t, DeviceP256KeyPath(state))
	if lv := [3]string{s.DeviceLevel(""), s.DeviceLevel(AlgSM2), s.DeviceLevel(AlgP256)}; lv != [3]string{ui.SecurityTEE, ui.SecuritySoftware, ui.SecurityTEE} {
		t.Errorf("the device keys' levels (Ed25519, SM2, P-256): %v", lv)
	}
	root, err := LoadRootPub(RootPubPath(state))
	if err != nil {
		t.Fatal(err)
	}
	const app, payload, nonce = "com.example.pay", `{"amount":1800}`, "station-1:n"
	signs, signsP256 := f.signs, f.signsP256
	a, err := s.AttestWith(app, "n", AlgP256, ui.AttestSignals{DevInstall: true, DevKey: "dev"})
	if err != nil || VerifyAttestation(root, a, app, "n") != nil || a.DevicePub != f.pubP256() || a.SigSignalsV2 == "" {
		t.Fatalf("P-256 attestation: %v %+v", err, a)
	}
	p, err := s.Sign(app, "codes-p256", AlgP256, payload)
	if err != nil || VerifySign(root, p, app, "codes-p256", payload) != nil || p.Security != ui.SecuritySoftware {
		t.Fatalf("P-256 sign: %v %+v", err, p)
	}
	id, pub, pubSM2 := s.CSR()
	csr := CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2, DevicePubP256: s.DevicePubP256()}
	pop, err := s.AttestProvision(nonce, AlgP256)
	if err != nil || VerifyPossessionP256(csr, pop, nonce) != nil {
		t.Fatalf("the P-256 proof of possession: %v %+v", err, pop)
	}
	if got := f.signsP256 - signsP256; got != 5 || f.signs != signs {
		t.Errorf("the TA's P-256 key signed %d times, its Ed25519 one %d, want 5 and 0: the attestation's three statements, the app key's certificate and the proof of possession", got, f.signs-signs)
	}

	again, err := teeStore(t, state, f)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.DevicePubP256(); got != s.DevicePubP256() || again.DeviceLevel(AlgP256) != ui.SecurityTEE {
		t.Errorf("after a restart the P-256 device key is %s (%s), was %s", got, again.DeviceLevel(AlgP256), s.DevicePubP256())
	}
	if p, err := again.Sign(app, "codes-p256", AlgP256, payload); err != nil || VerifySign(root, p, app, "codes-p256", payload) != nil {
		t.Errorf("the app key made before the restart: %v", err)
	}
	f.fail = ta.ErrTimeout
	if _, err := again.Attest(app, "late", AlgP256); !errors.Is(err, ta.ErrTimeout) {
		t.Errorf("a P-256 attestation while the TEE does not answer: %v", err)
	}
	f.fail = nil
	noFile(t, DeviceP256KeyPath(state))

	ca, err := LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, level := range []string{ui.SecuritySoftware, ui.SecurityTEE} {
		c, err := ca.CertifyLevels(csr, Levels{Ed25519: ui.SecurityTEE, SM2: ui.SecuritySoftware, P256: level})
		if err != nil {
			t.Fatal(err)
		}
		if err := again.InstallDeviceCerts(c); err != nil {
			t.Fatalf("a %s certificate of the TA's P-256 key: %v", level, err)
		}
		roots, _ := ParseRoots(c.Root)
		a, err := again.Attest(app, "n", AlgP256)
		if err != nil || VerifyAttestation(roots, a, app, "n") != nil || a.Security != level {
			t.Errorf("%s: the P-256 attestation %+v %v", level, a, err)
		}
		if v := Judge(roots, a, app, "n"); v.Security != level {
			t.Errorf("%s: the verdict %+v", level, v)
		}
	}
}

// The TA must hold the P-256 device key the record names, as it must the
// Ed25519 one: lost or replaced, the phone refuses to open and makes no
// software key in its place; back, it opens. A power cut after the TA made
// the key and before it was recorded comes back to the TA's key. A new
// phone whose TA does not offer P-256 keeps that key in software, its level
// software; a record naming the TA's key on a TA no longer offering P-256
// refuses.
func TestTEEDeviceKeyP256Record(t *testing.T) {
	state := t.TempDir()
	f := newFakeTA()
	s, err := teeStore(t, state, f)
	if err != nil {
		t.Fatal(err)
	}
	recorded := readDeviceTEE(t, state).P256
	kept := f.keyP256
	f.keyP256 = nil
	if _, err := teeStore(t, state, f); err == nil || !strings.Contains(err.Error(), "lost the P-256 device key") {
		t.Errorf("the TEE lost the P-256 key: %v", err)
	}
	if f.keyP256 != nil {
		t.Error("a new P-256 key made in place of the lost one")
	}
	f.keyP256, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if _, err := teeStore(t, state, f); err == nil || !strings.Contains(err.Error(), "another P-256 device key") {
		t.Errorf("the TEE holds another P-256 key: %v", err)
	}
	noFile(t, DeviceP256KeyPath(state))
	f.keyP256 = kept
	if again, err := teeStore(t, state, f); err != nil || again.DevicePubP256() != s.DevicePubP256() {
		t.Errorf("the TEE's P-256 key back: %v", err)
	}
	f.algs = 1 << ta.Ed25519
	if _, err := teeStore(t, state, f); err == nil || !strings.Contains(err.Error(), "the TEE's P-256 device key") {
		t.Errorf("a TA no longer offering the P-256 key it holds: %v", err)
	}
	noFile(t, DeviceP256KeyPath(state))
	if rec := readDeviceTEE(t, state); rec.P256 != recorded {
		t.Errorf("the record's P-256 key %q, was %q", rec.P256, recorded)
	}

	cut := t.TempDir()
	g := newFakeTA()
	if _, err := teeStore(t, cut, g); err != nil {
		t.Fatal(err)
	}
	rec := readDeviceTEE(t, cut)
	rec.P256 = ""
	if err := writeJSON(DeviceTEEPath(cut), rec); err != nil {
		t.Fatal(err)
	}
	made := g.keyP256
	if s, err := teeStore(t, cut, g); err != nil || g.keyP256 != made || s.DevicePubP256() != g.pubP256() || readDeviceTEE(t, cut).P256 != g.pubP256() {
		t.Errorf("after a cut before the P-256 key was recorded: %v, record %+v", err, readDeviceTEE(t, cut))
	}

	noP256 := newFakeTA()
	noP256.algs = 1 << ta.Ed25519
	soft := t.TempDir()
	s, err = teeStore(t, soft, noP256)
	if err != nil {
		t.Fatal(err)
	}
	if s.DeviceLevel(AlgP256) != ui.SecuritySoftware || s.DevicePubP256() == "" || noP256.keyP256 != nil || readDeviceTEE(t, soft).P256 != "" {
		t.Errorf("a TA without P-256: level %s, key %q, the TA's %v, record %+v", s.DeviceLevel(AlgP256), s.DevicePubP256(), noP256.keyP256 != nil, readDeviceTEE(t, soft))
	}
	if _, err := os.Stat(DeviceP256KeyPath(soft)); err != nil {
		t.Errorf("a TA without P-256: the software key %v", err)
	}
}

// setUp is a phone whose TEE backend was set up before the TA kept the
// P-256 device key, provisioned then: the station's request (csr, naming
// the software P-256 key), its certificates (certs) and the record (rec)
// as they were.
type setUp struct {
	state string
	f     *fakeTA
	ca    *CA
	csr   CSR
	certs DeviceCerts
	rec   []byte
}

// setUpBefore is such a phone, opened again on a TA that offers P-256 and
// holds no P-256 key.
func setUpBefore(t *testing.T) (*Store, setUp) {
	t.Helper()
	b := setUp{state: t.TempDir(), f: newFakeTA()}
	b.f.algs = 1 << ta.Ed25519
	s, err := teeStore(t, b.state, b.f)
	if err != nil {
		t.Fatal(err)
	}
	if b.rec, err = os.ReadFile(DeviceTEEPath(b.state)); err != nil || strings.Contains(string(b.rec), `"p256"`) {
		t.Fatalf("not the record of before: %s %v", b.rec, err)
	}
	if b.ca, err = LoadCA(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	id, pub, pubSM2 := s.CSR()
	b.csr = CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2, DevicePubP256: s.DevicePubP256()}
	if b.certs, err = b.ca.CertifyLevels(b.csr, Levels{Ed25519: ui.SecurityTEE, SM2: ui.SecuritySoftware, P256: ui.SecuritySoftware}); err != nil {
		t.Fatal(err)
	}
	if err := s.InstallDeviceCerts(b.certs); err != nil {
		t.Fatal(err)
	}
	b.f.algs = 1<<ta.P256 | 1<<ta.Ed25519
	if s, err = teeStore(t, b.state, b.f); err != nil {
		t.Fatal(err)
	}
	return s, b
}

// A phone whose TEE backend was set up before the TA kept the P-256 device
// key has it in software (keystore/device-p256.key, the record naming no
// P-256 key), and a station may have certified it: an ordinary start never
// moves it. It keeps that key, at software, the TA asked for no P-256 key,
// the station's certificate still verifying its attestations, and a tee
// certificate of it refused. Only a station's provisioning moves it
// (TestTEEP256Reprovision).
func TestTEEP256SetUpBefore(t *testing.T) {
	now, b := setUpBefore(t)
	f, csr := b.f, b.csr
	if now.DevicePubP256() != csr.DevicePubP256 || now.DeviceLevel(AlgP256) != ui.SecuritySoftware || f.keyP256 != nil || f.signsP256 != 0 {
		t.Errorf("the P-256 device key %s at %s (was %s), the TA's made %v, %d signatures", now.DevicePubP256(), now.DeviceLevel(AlgP256), csr.DevicePubP256, f.keyP256 != nil, f.signsP256)
	}
	if after, _ := os.ReadFile(DeviceTEEPath(b.state)); string(after) != string(b.rec) {
		t.Errorf("the record %s, was %s", after, b.rec)
	}
	roots, _ := ParseRoots(b.certs.Root)
	const app = "com.example.pay"
	for alg, want := range map[string]string{"": ui.SecurityTEE, AlgP256: ui.SecuritySoftware} {
		a, err := now.Attest(app, "n", alg)
		if err != nil || VerifyAttestation(roots, a, app, "n") != nil || a.Security != want {
			t.Errorf("%s under the station's certificates: %v %+v, want %s", algName(alg), err, a, want)
		}
	}
	if pop, err := now.AttestProvision("station-2:n", AlgP256); err != nil || VerifyPossessionP256(csr, pop, "station-2:n") != nil {
		t.Errorf("the software P-256 key's proof of possession: %v", err)
	}
	tee, err := b.ca.CertifyLevels(csr, Levels{Ed25519: ui.SecurityTEE, SM2: ui.SecuritySoftware, P256: ui.SecurityTEE})
	if err != nil {
		t.Fatal(err)
	}
	if err := now.InstallDeviceCerts(tee); err == nil || !strings.Contains(err.Error(), "keeps it in software") {
		t.Errorf("a tee certificate of the software P-256 key: %v", err)
	}
}

// A station provisioning such a phone again asks for the P-256 key in the
// TA (StationCSR with p256TEE): the request names the TA's key, made there
// and recorded nowhere, and so do the provisioning attestations, the TA
// signing the P-256 one, and the TA's statement (v1, covering the P-256
// chain), while the phone still signs with the software key under its
// certificate. The station's certificates of the TA's key check, and once
// installed the TA's key is the device's: recorded, the software key
// erased, its level tee, signing in the TA under the new certificate, the
// P-256 app keys the software key certified refused; so after a restart,
// the old key's certificate refused.
func TestTEEP256Reprovision(t *testing.T) {
	s, b := setUpBefore(t)
	const app, nonce, payload = "com.example.pay", "station-2:n", `{"amount":1800}`
	if _, err := s.Sign(app, "codes-p256", AlgP256, payload); err != nil {
		t.Fatal(err)
	}
	csr, err := s.StationCSR(true)
	if err != nil {
		t.Fatal(err)
	}
	taKey := b.f.pubP256()
	if want := (CSR{DeviceID: b.csr.DeviceID, DevicePub: b.csr.DevicePub, DevicePubSM2: b.csr.DevicePubSM2, DevicePubP256: taKey}); taKey == "" || csr != want {
		t.Fatalf("the station's request %+v, the TA's P-256 key %q", csr, taKey)
	}
	if again, err := s.StationCSR(true); err != nil || again != csr || b.f.pubP256() != taKey {
		t.Errorf("asked again: %+v %v", again, err)
	}
	unmoved := func(when string) {
		t.Helper()
		if s.DevicePubP256() != b.csr.DevicePubP256 || s.DeviceLevel(AlgP256) != ui.SecuritySoftware || readDeviceTEE(t, b.state).P256 != "" {
			t.Errorf("%s: the P-256 device key %s at %s, recorded %+v", when, s.DevicePubP256(), s.DeviceLevel(AlgP256), readDeviceTEE(t, b.state))
		}
		if _, err := os.Stat(DeviceP256KeyPath(b.state)); err != nil {
			t.Errorf("%s: the software key %v", when, err)
		}
	}
	unmoved("asked")

	signsP256 := b.f.signsP256
	ed, err := s.AttestProvision(nonce, "")
	if err != nil || VerifyPossession(csr, ed, nonce) != nil {
		t.Errorf("the Ed25519 proof of possession: %v", err)
	}
	if sm2, err := s.AttestProvision(nonce, AlgSM2); err != nil || VerifyPossessionSM2(csr, sm2, nonce) != nil {
		t.Errorf("the SM2 proof of possession: %v", err)
	}
	pop, err := s.AttestProvision(nonce, AlgP256)
	if err != nil || VerifyPossessionP256(csr, pop, nonce) != nil || pop.DevicePub != taKey || b.f.signsP256 != signsP256+1 {
		t.Errorf("the TA's P-256 proof of possession: %v %+v, %d signatures", err, pop, b.f.signsP256-signsP256)
	}
	ev, err := s.TEEEvidence(nonce)
	if err != nil {
		t.Fatal(err)
	}
	if chains, err := VerifyTEEStatement(nonce, csr, ev); err != nil || chains != (TEEChains{Ed25519: true, P256: true}) {
		t.Errorf("the TA's statement covers %+v: %v", chains, err)
	}
	oldRoots, _ := ParseRoots(b.certs.Root)
	signsP256 = b.f.signsP256
	if a, err := s.Attest(app, "n", AlgP256); err != nil || VerifyAttestation(oldRoots, a, app, "n") != nil || a.DevicePub != b.csr.DevicePubP256 || b.f.signsP256 != signsP256 {
		t.Errorf("an app's P-256 attestation before the certificates: %v %+v", err, a)
	}

	certs, err := b.ca.CertifyLevels(csr, Levels{Ed25519: ui.SecurityTEE, SM2: ui.SecuritySoftware, P256: ui.SecurityTEE})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CheckDeviceCerts(certs); err != nil {
		t.Fatalf("the station's certificates of the TA's key: %v", err)
	}
	unmoved("checked")
	if err := s.InstallDeviceCerts(certs); err != nil {
		t.Fatalf("the station's certificates of the TA's key: %v", err)
	}
	roots, _ := ParseRoots(certs.Root)
	moved := func(s *Store, when string) {
		t.Helper()
		if s.DevicePubP256() != taKey || s.DeviceLevel(AlgP256) != ui.SecurityTEE || readDeviceTEE(t, b.state).P256 != taKey {
			t.Errorf("%s: the P-256 device key %s at %s, recorded %+v, the TA's %s", when, s.DevicePubP256(), s.DeviceLevel(AlgP256), readDeviceTEE(t, b.state), taKey)
		}
		noFile(t, DeviceP256KeyPath(b.state))
		signs := b.f.signsP256
		a, err := s.Attest(app, "n", AlgP256)
		if err != nil || VerifyAttestation(roots, a, app, "n") != nil || a.DevicePub != taKey || a.Security != ui.SecurityTEE || b.f.signsP256 == signs {
			t.Errorf("%s: the P-256 attestation %v %+v", when, err, a)
		}
		if c, err := s.StationCSR(false); err != nil || c != csr {
			t.Errorf("%s: the request %+v %v", when, c, err)
		}
	}
	moved(s, "installed")
	if _, err := s.Sign(app, "codes-p256", AlgP256, payload); !errors.Is(err, ErrForeignKey) {
		t.Errorf("a P-256 app key the software key certified: %v", err)
	}
	again, err := teeStore(t, b.state, b.f)
	if err != nil {
		t.Fatal(err)
	}
	moved(again, "after a restart")
	for name, store := range map[string]*Store{"installed": s, "after a restart": again} {
		if err := store.InstallDeviceCerts(b.certs); err == nil {
			t.Errorf("%s: the software key's certificate installs", name)
		}
	}
	moved(again, "the old certificate refused")
}

// A station that stops after the request leaves the phone as it was: the
// software P-256 key and its certificate stay the device's, the TA's key
// is recorded nowhere (as after a power cut before the record,
// TestTEEDeviceKeyP256Record), and after a restart the request names the
// software key again; a station asking later gets the same TA key.
func TestTEEP256ReprovisionStopped(t *testing.T) {
	s, b := setUpBefore(t)
	const app, nonce = "com.example.pay", "station-2:n"
	csr, err := s.StationCSR(true)
	if err != nil || csr.DevicePubP256 == b.csr.DevicePubP256 {
		t.Fatalf("the station's request %+v: %v", csr, err)
	}
	if _, err := s.AttestProvision(nonce, AlgP256); err != nil {
		t.Fatal(err)
	}
	made := b.f.keyP256
	roots, _ := ParseRoots(b.certs.Root)
	again, err := teeStore(t, b.state, b.f)
	if err != nil {
		t.Fatal(err)
	}
	for name, store := range map[string]*Store{"stopped": s, "after a restart": again} {
		a, err := store.Attest(app, "n", AlgP256)
		if err != nil || VerifyAttestation(roots, a, app, "n") != nil || a.DevicePub != b.csr.DevicePubP256 || a.Security != ui.SecuritySoftware {
			t.Errorf("%s: the P-256 attestation %v %+v", name, err, a)
		}
		if store.DevicePubP256() != b.csr.DevicePubP256 || store.DeviceLevel(AlgP256) != ui.SecuritySoftware {
			t.Errorf("%s: the P-256 device key %s at %s", name, store.DevicePubP256(), store.DeviceLevel(AlgP256))
		}
		if rec, _ := os.ReadFile(DeviceTEEPath(b.state)); string(rec) != string(b.rec) {
			t.Errorf("%s: the record %s, was %s", name, rec, b.rec)
		}
		if _, err := os.Stat(DeviceP256KeyPath(b.state)); err != nil {
			t.Errorf("%s: the software key %v", name, err)
		}
	}
	if c, err := again.StationCSR(false); err != nil || c != b.csr {
		t.Errorf("the request after a restart %+v %v, want %+v", c, err, b.csr)
	}
	if c, err := again.StationCSR(true); err != nil || c != csr || b.f.keyP256 != made {
		t.Errorf("asked again after a restart: %+v %v, want %+v", c, err, csr)
	}
}

// On a phone the runner writes the station's certificates into factory/
// as root between keystored's check and its install (CheckDeviceCerts,
// WriteDeviceCerts, InstallDeviceCerts). A cut after the writing and
// before the TA's key is recorded is taken up at the next start, whose
// P-256 certificate names the TA's key, as is a cut after the record and
// before the software key is erased, and an A/B rollback to a release
// that dropped the record's P-256 key and made one in software.
func TestTEEP256ReprovisionCut(t *testing.T) {
	const app = "com.example.pay"
	s, b := setUpBefore(t)
	csr, err := s.StationCSR(true)
	if err != nil {
		t.Fatal(err)
	}
	certs, err := b.ca.CertifyLevels(csr, Levels{Ed25519: ui.SecurityTEE, SM2: ui.SecuritySoftware, P256: ui.SecurityTEE})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CheckDeviceCerts(certs); err != nil {
		t.Fatal(err)
	}
	if err := WriteDeviceCerts(b.state, certs); err != nil {
		t.Fatal(err)
	}
	softKey, err := os.ReadFile(DeviceP256KeyPath(b.state))
	if err != nil {
		t.Fatal(err)
	}
	roots, _ := ParseRoots(certs.Root)
	takenUp := func(state, taKey, when string) {
		t.Helper()
		s, err := teeStore(t, state, b.f)
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if s.DevicePubP256() != taKey || s.DeviceLevel(AlgP256) != ui.SecurityTEE || readDeviceTEE(t, state).P256 != taKey {
			t.Errorf("%s: the P-256 device key %s at %s, recorded %+v, the TA's %s", when, s.DevicePubP256(), s.DeviceLevel(AlgP256), readDeviceTEE(t, state), taKey)
		}
		noFile(t, DeviceP256KeyPath(state))
		if a, err := s.Attest(app, "n", AlgP256); err != nil || VerifyAttestation(roots, a, app, "n") != nil || a.Security != ui.SecurityTEE {
			t.Errorf("%s: the P-256 attestation %v %+v", when, err, a)
		}
	}
	takenUp(b.state, csr.DevicePubP256, "a cut before the record")
	if err := os.WriteFile(DeviceP256KeyPath(b.state), softKey, 0o600); err != nil {
		t.Fatal(err)
	}
	takenUp(b.state, csr.DevicePubP256, "a cut before the erasing")

	rec := readDeviceTEE(t, b.state)
	rec.P256 = ""
	if err := writeJSON(DeviceTEEPath(b.state), rec); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateP256(DeviceP256KeyPath(b.state)); err != nil {
		t.Fatal(err)
	}
	takenUp(b.state, csr.DevicePubP256, "an A/B rollback")
}

// Without the station's ask (StationCSR without p256TEE: phone-provision's
// request, a station older than the ask) provisioning again certifies the
// keys there are, as before: the request names the software P-256 key,
// the TA makes none, and its certificates install with nothing moved.
func TestTEEP256ReprovisionUnasked(t *testing.T) {
	s, b := setUpBefore(t)
	csr, err := s.StationCSR(false)
	if err != nil || csr != b.csr || b.f.keyP256 != nil {
		t.Fatalf("the request %+v %v, want %+v; the TA's P-256 key made: %v", csr, err, b.csr, b.f.keyP256 != nil)
	}
	certs, err := b.ca.CertifyLevels(csr, Levels{Ed25519: ui.SecurityTEE, SM2: ui.SecuritySoftware, P256: ui.SecuritySoftware})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.InstallDeviceCerts(certs); err != nil {
		t.Fatal(err)
	}
	if s.DevicePubP256() != b.csr.DevicePubP256 || s.DeviceLevel(AlgP256) != ui.SecuritySoftware || b.f.keyP256 != nil || b.f.signsP256 != 0 {
		t.Errorf("the P-256 device key %s at %s, the TA's made %v, %d signatures", s.DevicePubP256(), s.DeviceLevel(AlgP256), b.f.keyP256 != nil, b.f.signsP256)
	}
	if rec, _ := os.ReadFile(DeviceTEEPath(b.state)); string(rec) != string(b.rec) {
		t.Errorf("the record %s, was %s", rec, b.rec)
	}
	if _, err := os.Stat(DeviceP256KeyPath(b.state)); err != nil {
		t.Errorf("the software key %v", err)
	}
}

// The station's ask moves nothing where the P-256 device key is not a TEE
// phone's in software: a software phone's, one on a TA without P-256
// (staying in software, the TA asked for none), and one the TA keeps
// already (no other key made, the record as it was).
func TestStationCSRElsewhere(t *testing.T) {
	check := func(name string, s *Store, state string, level string) {
		t.Helper()
		id, pub, pubSM2 := s.CSR()
		want := CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2, DevicePubP256: s.DevicePubP256()}
		rec, _ := os.ReadFile(DeviceTEEPath(state))
		for _, ask := range []bool{true, false} {
			if got, err := s.StationCSR(ask); err != nil || got != want {
				t.Errorf("%s, asked %v: %+v %v, want %+v", name, ask, got, err, want)
			}
		}
		if s.DeviceLevel(AlgP256) != level || s.DevicePubP256() != want.DevicePubP256 {
			t.Errorf("%s: the P-256 device key %s at %s", name, s.DevicePubP256(), s.DeviceLevel(AlgP256))
		}
		if after, _ := os.ReadFile(DeviceTEEPath(state)); string(after) != string(rec) {
			t.Errorf("%s: the record %s, was %s", name, after, rec)
		}
	}
	state := t.TempDir()
	soft, err := Open(state)
	if err != nil {
		t.Fatal(err)
	}
	check("a software phone", soft, state, ui.SecuritySoftware)

	noP256 := newFakeTA()
	noP256.algs = 1 << ta.Ed25519
	state = t.TempDir()
	s, err := teeStore(t, state, noP256)
	if err != nil {
		t.Fatal(err)
	}
	check("a TA without P-256", s, state, ui.SecuritySoftware)
	if noP256.keyP256 != nil {
		t.Error("a TA without P-256 made a P-256 key")
	}

	f := newFakeTA()
	state = t.TempDir()
	if s, err = teeStore(t, state, f); err != nil {
		t.Fatal(err)
	}
	made := f.keyP256
	check("a TA keeping the key", s, state, ui.SecurityTEE)
	if f.keyP256 != made {
		t.Error("a TA keeping the key made another")
	}
}

// On the TEE backend the normal world composes the provisioning message
// from the TA's key and the SM2 one, as in software, and the TA signs it
// through SIGN, which refuses only its statements' tag: the station's
// checks pass for the keystore's own keys, and the TA's key vouches for no
// other SM2 key. The message v1 a station gets names the P-256 key, the
// TA's too: the TA's Ed25519 key signs that one, and vouches for no other
// P-256 key.
func TestTEEProvisionMsg(t *testing.T) {
	const nonce = "station-1:n"
	f := newFakeTA()
	s, err := teeStore(t, t.TempDir(), f)
	if err != nil {
		t.Fatal(err)
	}
	id, pub, pubSM2 := s.CSR()
	csr := CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}
	signs := f.signs
	ed, err := s.Attest(ProvisionApp, nonce, "")
	if err != nil || f.signs != signs+1 {
		t.Fatalf("the TA's provisioning attestation: %v, %d signatures", err, f.signs-signs)
	}
	sig, _ := b64.DecodeString(ed.Sig)
	if !ed25519.Verify(f.key.Public().(ed25519.PublicKey), ProvisionMsg(id, nonce, ed.Boot, f.pub(), pubSM2), sig) {
		t.Errorf("the TA did not sign the provisioning message of its key and %s", pubSM2)
	}
	if err := VerifyPossession(csr, ed, nonce); err != nil {
		t.Errorf("the TA's Ed25519 attestation: %v", err)
	}
	if sm2, err := s.Attest(ProvisionApp, nonce, AlgSM2); err != nil || VerifyPossessionSM2(csr, sm2, nonce) != nil {
		t.Errorf("the SM2 attestation beside the TA's: %v", err)
	}
	other, _ := gm.GenerateKey(rand.Reader)
	taken := csr
	taken.DevicePubSM2 = b64.EncodeToString(other.PublicKey.Bytes())
	if VerifyPossession(taken, ed, nonce) == nil {
		t.Errorf("the TA's key vouched for the SM2 key %s", taken.DevicePubSM2)
	}

	full := csr
	full.DevicePubP256 = s.DevicePubP256()
	signs = f.signs
	v1, err := s.AttestProvision(nonce, "")
	if err != nil || f.signs != signs+1 {
		t.Fatalf("the TA's provisioning attestation v1: %v, %d signatures", err, f.signs-signs)
	}
	sig, _ = b64.DecodeString(v1.Sig)
	if !ed25519.Verify(f.key.Public().(ed25519.PublicKey), ProvisionMsgV1(id, nonce, v1.Boot, f.pub(), pubSM2, full.DevicePubP256), sig) {
		t.Errorf("the TA did not sign the provisioning message v1 of its key, %s and %s", pubSM2, full.DevicePubP256)
	}
	if err := VerifyPossession(full, v1, nonce); err != nil {
		t.Errorf("the TA's Ed25519 attestation v1: %v", err)
	}
	for _, alg := range []string{AlgSM2, AlgP256} {
		a, err := s.AttestProvision(nonce, alg)
		check := VerifyPossessionSM2
		if alg == AlgP256 {
			check = VerifyPossessionP256
		}
		if err != nil || check(full, a, nonce) != nil {
			t.Errorf("the %s attestation v1 beside the TA's: %v", alg, err)
		}
	}
	otherP256, _ := Open(t.TempDir())
	taken = full
	taken.DevicePubP256 = otherP256.DevicePubP256()
	if VerifyPossession(taken, v1, nonce) == nil {
		t.Errorf("the TA's key vouched for the P-256 key %s", taken.DevicePubP256)
	}
}

// The device-p256 certificate states its level as the Ed25519 one does,
// signed by the Ed25519 root: software in the old form (DeviceCertMsgP256),
// any other level as "tee:" over DeviceCertMsgP256Security. Levels without
// P256 certify no P-256 key (the store's provisioning, which names none),
// nor does a CSR without one; CertifySecurity states its one level on the
// P-256 chain too.
func TestCertifyP256Level(t *testing.T) {
	ca, err := LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	roots, _ := ParseRoots(ca.Root)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, pub, pubSM2 := s.CSR()
	csr := CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2, DevicePubP256: s.DevicePubP256()}
	soft := Levels{Ed25519: ui.SecuritySoftware, SM2: ui.SecuritySoftware}
	if c, err := ca.CertifyLevels(csr, soft); err != nil || c.CertP256 != "" {
		t.Errorf("levels without P256: %q %v", c.CertP256, err)
	}
	noKey := csr
	noKey.DevicePubP256 = ""
	if c, err := ca.CertifyLevels(noKey, Levels{Ed25519: ui.SecuritySoftware, SM2: ui.SecuritySoftware, P256: ui.SecuritySoftware}); err != nil || c.CertP256 != "" {
		t.Errorf("a CSR without a P-256 key: %q %v", c.CertP256, err)
	}
	bar := csr
	bar.DevicePubP256 = "Y|" + csr.DevicePubP256
	if c, err := ca.Certify(bar); !errors.Is(err, ErrCSRBar) {
		t.Errorf("a P-256 key with a %q: %+v %v", "|", c, err)
	}
	if _, err := ca.CertifyLevels(csr, Levels{Ed25519: ui.SecuritySoftware, SM2: ui.SecuritySoftware, P256: "strongbox"}); err == nil {
		t.Error("an unknown level certified on the P-256 chain")
	}
	for _, level := range []string{ui.SecuritySoftware, ui.SecurityTEE} {
		lv := soft
		lv.P256 = level
		c, err := ca.CertifyLevels(csr, lv)
		if err != nil {
			t.Fatal(err)
		}
		one, err := ca.CertifySecurity(csr, level)
		if err != nil || one.CertP256 != c.CertP256 {
			t.Errorf("%s: CertifySecurity's P-256 certificate %q, CertifyLevels' %q (%v)", level, one.CertP256, c.CertP256, err)
		}
		if got, err := verifyDevice(roots, AlgP256, id, csr.DevicePubP256, c.CertP256); err != nil || got != level {
			t.Errorf("%s: the P-256 certificate %q says %q (%v)", level, c.CertP256, got, err)
		}
		if _, err := verifyDevice(roots, "", id, csr.DevicePubP256, c.CertP256); err == nil {
			t.Errorf("%s: the P-256 certificate passed as the Ed25519 chain's", level)
		}
		if _, err := verifyDevice(roots, AlgP256, id, csr.DevicePub, c.Cert); err == nil {
			t.Errorf("%s: the Ed25519 certificate passed as the P-256 chain's", level)
		}
		_, sig, _ := splitDeviceCert(c.CertP256)
		switch level {
		case ui.SecuritySoftware:
			if want, _ := SignDeviceCertP256(ca.Key, id, csr.DevicePubP256); c.CertP256 != want {
				t.Errorf("software: %q, not the old form %q", c.CertP256, want)
			}
		default:
			if !strings.HasPrefix(c.CertP256, level+":") {
				t.Errorf("%s: %q does not state it", level, c.CertP256)
			}
			if _, err := verifyDevice(roots, AlgP256, id, csr.DevicePubP256, sig); err == nil {
				t.Errorf("%s: its signature passed as a software certificate", level)
			}
		}
	}
	certs, err := ca.Certify(csr)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.InstallDeviceCerts(certs); err != nil {
		t.Fatal(err)
	}
	a, err := s.AttestEnv("com.example.pay", "n", AlgP256, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if v := Judge(roots, a, "com.example.pay", "n"); v.Integrity != IntegrityDevice || v.Security != ui.SecuritySoftware {
		t.Errorf("the verdict of a P-256 attestation: %+v", v)
	}
}

// The CA makes the pair a TEE that keeps only the Ed25519 device key can
// install: tee on that chain, software on the SM2 one, which a software
// keystore refuses. Tee on the SM2 chain is refused there, an empty or
// unknown level is not certified, and one level for both is
// CertifySecurity's pair.
func TestCertifyLevels(t *testing.T) {
	const app = "com.example.pay"
	ca, err := LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	roots, _ := ParseRoots(ca.Root)
	csrOf := func(s *Store) CSR {
		id, pub, pubSM2 := s.CSR()
		return CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}
	}
	mixed := Levels{Ed25519: ui.SecurityTEE, SM2: ui.SecuritySoftware}

	soft, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pair, err := ca.CertifyLevels(csrOf(soft), mixed)
	if err != nil {
		t.Fatal(err)
	}
	if err := soft.InstallCert(pair.Cert, pair.CertSM2, pair.Root); err == nil || !strings.Contains(err.Error(), "keeps it in software") || soft.Provisioned() {
		t.Errorf("a software keystore given tee on the Ed25519 chain: %v, provisioned %v", err, soft.Provisioned())
	}

	s, err := teeStore(t, t.TempDir(), newFakeTA())
	if err != nil {
		t.Fatal(err)
	}
	csr := csrOf(s)
	for name, lv := range map[string]Levels{
		"none":         {},
		"no SM2 level": {Ed25519: ui.SecurityTEE},
		"unknown":      {Ed25519: "strongbox", SM2: ui.SecuritySoftware},
	} {
		if c, err := ca.CertifyLevels(csr, lv); err == nil {
			t.Errorf("%s: certified %+v", name, c)
		}
	}
	for name, lv := range map[string]Levels{
		"tee on both":      {Ed25519: ui.SecurityTEE, SM2: ui.SecurityTEE},
		"tee on SM2 alone": {Ed25519: ui.SecuritySoftware, SM2: ui.SecurityTEE},
	} {
		c, err := ca.CertifyLevels(csr, lv)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.InstallCert(c.Cert, c.CertSM2, c.Root); err == nil || !strings.Contains(err.Error(), "keeps it in software") || s.Provisioned() {
			t.Errorf("%s, the SM2 key in software: %v", name, err)
		}
	}
	for _, level := range []string{ui.SecuritySoftware, ui.SecurityTEE} {
		one, err := ca.CertifySecurity(csr, level)
		if err != nil {
			t.Fatal(err)
		}
		each, err := ca.CertifyLevels(csr, Levels{Ed25519: level, SM2: level})
		if err != nil {
			t.Fatal(err)
		}
		if one.Cert != each.Cert || one.Root != each.Root {
			t.Errorf("%s on both chains: %+v, CertifySecurity's %+v", level, each, one)
		}
		for _, c := range []DeviceCerts{one, each} {
			stated, sig, err := splitDeviceCert(c.CertSM2)
			raw, _ := b64.DecodeString(sig)
			if err != nil || stated != level || !gm.Verify(roots.SM2, gm.DefaultUID, deviceCertMsg(AlgSM2, csr.DeviceID, csr.DevicePubSM2, level), raw) {
				t.Errorf("%s on both chains: the SM2 certificate %q (%s, %v)", level, c.CertSM2, stated, err)
			}
		}
	}

	pair, err = ca.CertifyLevels(csr, mixed)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(pair.Cert, ui.SecurityTEE+":") {
		t.Errorf("the Ed25519 certificate %q does not say tee", pair.Cert)
	}
	if sig, err := b64.DecodeString(pair.CertSM2); err != nil || !gm.Verify(roots.SM2, gm.DefaultUID, DeviceCertMsgSM2(csr.DeviceID, csr.DevicePubSM2), sig) {
		t.Errorf("the SM2 certificate %q is not a software one of the old form", pair.CertSM2)
	}
	if err := s.InstallCert(pair.Cert, pair.CertSM2, pair.Root); err != nil || !s.Provisioned() {
		t.Fatalf("tee on the Ed25519 chain, software on the SM2 one: %v", err)
	}
	for alg, want := range map[string]string{"": ui.SecurityTEE, AlgSM2: ui.SecuritySoftware} {
		a, err := s.AttestEnv(app, "n", alg, false, false)
		if err != nil || a.Security != want {
			t.Fatalf("%s attestation: %v %+v", algName(alg), err, a)
		}
		if v := Judge(roots, a, app, "n"); v.Integrity != IntegrityDevice || v.Security != want {
			t.Errorf("%s: %+v, want %s", algName(alg), v, want)
		}
	}
}

// The TA keeps the Ed25519 device key alone: the app keys, the payment PIN
// and the fingerprints stay in software. Under the pair TestCertifyLevels
// installs, the attestation says tee, and every proof says software, as
// the lock status does: Sign's, Confirm's and ConfirmBio's on both chains,
// and Confirm's with a key moved to another origin (Rename), which the
// TA's device key certified anew.
func TestTEEProofsSaySoftware(t *testing.T) {
	const app, prompt, payload = "com.example.pay", "Pay Morning Light Cafe ¥18.00", `{"amount":1800}`
	ca, err := LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dials := 0
	cfg := teeOf(t, newFakeTA(), &dials, nil)
	ls := lockWith(t, "", func(ls *lockStore) Backend {
		be, why, err := SelectBackend(ls.dir, cfg)
		if _, ok := be.(*teeBackend); err != nil || !ok {
			t.Fatalf("%T (%s), not the TEE backend: %v", be, why, err)
		}
		return be
	})
	defer ls.CancelSensor()
	id, pub, pubSM2 := ls.CSR()
	pair, err := ca.CertifyLevels(CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}, Levels{Ed25519: ui.SecurityTEE, SM2: ui.SecuritySoftware})
	if err != nil {
		t.Fatal(err)
	}
	if err := ls.InstallCert(pair.Cert, pair.CertSM2, pair.Root); err != nil {
		t.Fatal(err)
	}
	roots, _ := ParseRoots(pair.Root)
	if a, err := ls.AttestEnv(app, "n", "", false, false); err != nil || a.Security != ui.SecurityTEE {
		t.Fatalf("the TA's device key attests %+v: %v", a, err)
	}

	if r, err := ls.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatalf("lock PIN: %+v %v", r, err)
	}
	ls.enrol(t, "2468", "thumb", "Thumb")
	for _, alg := range []string{"", AlgSM2} {
		name := algName(alg)
		codes, pay, bio := "codes-"+name, "pay-"+name, "bio-"+name
		p, err := ls.Sign(app, codes, alg, "x")
		if err != nil || VerifySign(roots, p, app, codes, "x") != nil || p.Security != ui.SecuritySoftware {
			t.Errorf("%s sign: %+v %v", name, p, err)
		}
		p, _, err = ls.Confirm(app, pay, alg, prompt, payload, DefaultPIN)
		if err != nil || VerifyConfirm(roots, p, app, pay, prompt, payload) != nil || p.Security != ui.SecuritySoftware {
			t.Errorf("%s confirm: %+v %v", name, p, err)
		}
		if err := ls.EnsureBioKey(app, bio, alg); err != nil {
			t.Fatal(err)
		}
		ls.CancelSensor()
		ls.press("thumb")
		r, err := ls.Authenticate(context.Background(), app, bio)
		if err != nil || !r.Match {
			t.Fatalf("%s match: %+v %v", name, r, err)
		}
		p, err = ls.ConfirmBio(app, bio, alg, prompt, payload, r.Token)
		if err != nil || VerifyConfirm(roots, p, app, bio, prompt, payload) != nil || !p.Bio || p.Security != ui.SecuritySoftware {
			t.Errorf("%s confirm with a finger: %+v %v", name, p, err)
		}
		from, to := app+"/old-"+name, app+"/new-"+name
		was, _, err := ls.Confirm(from, pay, alg, prompt, payload, DefaultPIN)
		if err != nil {
			t.Fatalf("%s confirm as %s: %v", name, from, err)
		}
		if _, err := ls.Rename(from, to); err != nil {
			t.Fatalf("%s rename: %v", name, err)
		}
		p, _, err = ls.Confirm(to, pay, alg, prompt, payload, DefaultPIN)
		if err != nil || VerifyConfirm(roots, p, to, pay, prompt, payload) != nil || p.AppPub != was.AppPub || p.Security != ui.SecuritySoftware {
			t.Errorf("%s confirm with the key moved to %s: %+v %v", name, to, p, err)
		}
	}
	if st := ls.LockStatus(); st.Security != ui.SecuritySoftware {
		t.Errorf("lock status: %+v", st)
	}
}

// A phone whose device key is in the TA refuses to open when the TEE lost
// it or holds another; a power cut between the record and the key, or a
// state dir lost beside a TA that has the key, comes back to the TA's.
func TestTEEDeviceKeyRecord(t *testing.T) {
	state := t.TempDir()
	f := newFakeTA()
	if _, err := teeStore(t, state, f); err != nil {
		t.Fatal(err)
	}
	kept := f.key
	f.key = nil
	if _, err := teeStore(t, state, f); err == nil || !strings.Contains(err.Error(), "lost the device key") {
		t.Errorf("the TEE lost the key: %v", err)
	}
	if f.key != nil {
		t.Error("a new key made in place of the lost one")
	}
	_, f.key, _ = ed25519.GenerateKey(rand.Reader)
	if _, err := teeStore(t, state, f); err == nil || !strings.Contains(err.Error(), "another device key") {
		t.Errorf("the TEE holds another key: %v", err)
	}
	f.key = kept
	if _, err := teeStore(t, state, f); err != nil {
		t.Errorf("the TEE's key back: %v", err)
	}
	noFile(t, filepath.Join(state, "keystore", "device.key"))

	cut := t.TempDir()
	if err := writeJSON(DeviceTEEPath(cut), deviceTEE{TA: ta.UUID}); err != nil {
		t.Fatal(err)
	}
	g := newFakeTA()
	s, err := teeStore(t, cut, g)
	if err != nil || g.key == nil {
		t.Fatalf("after a cut before the key: %v", err)
	}
	if _, pub, _ := s.CSR(); readDeviceTEE(t, cut).Pub != pub || pub != g.pub() {
		t.Errorf("record %+v, device key %s", readDeviceTEE(t, cut), pub)
	}
	if _, err := os.Stat(DataSaltPath(cut)); err != nil {
		t.Errorf("no data salt for the new key: %v", err)
	}

	lost := t.TempDir()
	if s, err := teeStore(t, lost, f); err != nil || s.devPub != b64.EncodeToString(kept.Public().(ed25519.PublicKey)) {
		t.Errorf("a new state dir beside the TA's key: %v", err)
	}
	// Its record lost where a data salt shows there had been a key: the TA's
	// is the same device's, not one made anew, and keeps the data salt the
	// PINs and seals are derived with; a key the TA makes there is a new
	// device's, with a new salt.
	for _, c := range []struct {
		name   string
		ta     *fakeTA
		remade bool
	}{{"the TA's key kept", f, false}, {"a key the TA makes", newFakeTA(), true}} {
		dir := t.TempDir()
		if err := NewDataSalt(dir); err != nil {
			t.Fatal(err)
		}
		salt, _ := os.ReadFile(DataSaltPath(dir))
		s, err := teeStore(t, dir, c.ta)
		if err != nil {
			t.Fatal(err)
		}
		if r, now := s.Remade(); (r != nil) != c.remade || now != c.remade || (s.LockStatus().Remade != "") != c.remade {
			t.Errorf("%s: %+v %v %q", c.name, r, now, s.LockStatus().Remade)
		}
		if after, _ := os.ReadFile(DataSaltPath(dir)); (string(after) == string(salt)) == c.remade {
			t.Errorf("%s: the data salt kept is %v, want %v", c.name, string(after) == string(salt), !c.remade)
		}
	}

	if err := os.WriteFile(DeviceTEEPath(state), []byte(`{"ta":"another"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := teeStore(t, state, f); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Errorf("a record of another TA: %v", err)
	}
}

// SecretKeyPaths names the key files each backend really keeps (the
// sandbox's self-check tries them as an app): a software phone's three
// device keys, a TEE phone's SM2 device key and seed (and its P-256
// device key where the TA keeps none, TestTEEP256SetUpBefore), and no
// other key file beside them.
func TestSecretKeyPaths(t *testing.T) {
	soft, tee := t.TempDir(), t.TempDir()
	if _, err := Open(soft); err != nil {
		t.Fatal(err)
	}
	if _, err := teeStore(t, tee, newFakeTA()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		state string
		want  []string
	}{
		{soft, []string{DeviceKeyPath(soft), DeviceSM2KeyPath(soft), DeviceP256KeyPath(soft)}},
		{tee, []string{DeviceSM2KeyPath(tee), SeedPath(tee)}},
	} {
		var got []string
		for _, p := range SecretKeyPaths(c.state) {
			if _, err := os.Stat(p); err == nil {
				got = append(got, p)
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("key files there: %v, want %v", got, c.want)
		}
		keys, _ := filepath.Glob(filepath.Join(c.state, "keystore", "*.key"))
		for _, k := range keys {
			if !slices.Contains(SecretKeyPaths(c.state), k) {
				t.Errorf("%s: a key file SecretKeyPaths does not name", k)
			}
		}
	}
}

// TEEStatement's bytes, as the store rebuilds them: the first vector is
// kario-internal's (server/factory.TEEStatement's test), the second as
// Kario's TA composes one.
func TestTEEStatementBytes(t *testing.T) {
	for _, c := range []struct {
		nonce string
		csr   CSR
		ta    string
		want  string
	}{
		{"n0", CSR{DeviceID: "PH-1", DevicePub: "pub", DevicePubSM2: "sm2"}, "ta/1", "kario-tee-keys-v0|n0|PH-1|pub|sm2|ta/1"},
		{"5a1d7f0c9e2b", CSR{DeviceID: "PH-3c6e0b8a2f41", DevicePub: "Jn3H0bXkJm1VtP6m6m8u2n0qQe7X1yZ5cR9wT4sL2aE=", DevicePubSM2: "BM4b"}, ta.UUID,
			"kario-tee-keys-v0|5a1d7f0c9e2b|PH-3c6e0b8a2f41|Jn3H0bXkJm1VtP6m6m8u2n0qQe7X1yZ5cR9wT4sL2aE=|BM4b|e2b73337-c3da-4c34-b5f6-e09ee4b620b5"},
	} {
		got := string(TEEStatement(c.nonce, c.csr, c.ta))
		if got != c.want {
			t.Errorf("TEEStatement\n got %q\nwant %q", got, c.want)
		}
		if !strings.HasPrefix(got, ta.StatementV0) {
			t.Errorf("%q does not begin with the TA's %q", got, ta.StatementV0)
		}
	}
}

// TEEStatementV1's bytes: the first vector is the one kario-internal's
// copy tests too (server/factory.TEEStatementV1's), the second as Kario's
// TA composes one, the third from a TA keeping no P-256 key.
func TestTEEStatementV1Bytes(t *testing.T) {
	for _, c := range []struct {
		nonce string
		csr   CSR
		ta    string
		want  string
	}{
		{"n0", CSR{DeviceID: "PH-1", DevicePub: "pub", DevicePubSM2: "sm2", DevicePubP256: "p256"}, "ta/1", "kario-tee-keys-v1|n0|PH-1|pub|sm2|p256|ta/1"},
		{"5a1d7f0c9e2b", CSR{DeviceID: "PH-3c6e0b8a2f41", DevicePub: "Jn3H0bXkJm1VtP6m6m8u2n0qQe7X1yZ5cR9wT4sL2aE=", DevicePubSM2: "BM4b", DevicePubP256: "BLuW"}, ta.UUID,
			"kario-tee-keys-v1|5a1d7f0c9e2b|PH-3c6e0b8a2f41|Jn3H0bXkJm1VtP6m6m8u2n0qQe7X1yZ5cR9wT4sL2aE=|BM4b|BLuW|e2b73337-c3da-4c34-b5f6-e09ee4b620b5"},
		{"n0", CSR{DeviceID: "PH-1", DevicePub: "pub", DevicePubSM2: "sm2"}, "ta/1", "kario-tee-keys-v1|n0|PH-1|pub|sm2||ta/1"},
	} {
		got := string(TEEStatementV1(c.nonce, c.csr, c.ta))
		if got != c.want {
			t.Errorf("TEEStatementV1\n got %q\nwant %q", got, c.want)
		}
		if !strings.HasPrefix(got, ta.StatementV1) {
			t.Errorf("%q does not begin with the TA's %q", got, ta.StatementV1)
		}
	}
}

// The TEE statement is the TA's: composed there with the device key and
// the TA's UUID, it verifies for this nonce and these keys only. A TA
// that states another key or UUID gives none; a software phone has none.
// v0 here: a TA keeping no P-256 key (TestTEEEvidenceV1).
func TestTEEEvidence(t *testing.T) {
	soft, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if ev, err := soft.TEEEvidence("n"); ev != nil || err != nil {
		t.Errorf("a software phone's TEE statement: %+v %v", ev, err)
	}

	f := newFakeTA()
	f.algs = 1 << ta.Ed25519
	s, err := teeStore(t, t.TempDir(), f)
	if err != nil {
		t.Fatal(err)
	}
	id, pub, pubSM2 := s.CSR()
	csr := CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}
	const nonce = "c0ffee"
	ev, err := s.TEEEvidence(nonce)
	if err != nil || ev == nil {
		t.Fatalf("the TA's statement: %+v %v", ev, err)
	}
	if chains, err := VerifyTEEStatement(nonce, csr, ev); err != nil || chains != (TEEChains{Ed25519: true}) {
		t.Fatalf("the TA's statement covers %+v: %v", chains, err)
	}
	if raw, _ := json.Marshal(ev); string(raw) != `{"format":"`+TEEFormat+`","ta":"`+ta.UUID+`","sig":"`+ev.Sig+`"}` {
		t.Errorf("the evidence as the station sends it: %s", raw)
	}
	otherSM2 := csr
	otherSM2.DevicePubSM2 = b64.EncodeToString([]byte("another SM2 key"))
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	otherDevice := CSR{DeviceID: DeviceIDFor(otherPub), DevicePub: b64.EncodeToString(otherPub), DevicePubSM2: pubSM2}
	for name, c := range map[string]struct {
		nonce string
		csr   CSR
		ev    *TEEEvidence
		want  string
	}{
		"another nonce":      {"c0ffef", csr, ev, "not signed by the device key"},
		"another SM2 key":    {nonce, otherSM2, ev, "not signed by the device key"},
		"another device":     {nonce, otherDevice, ev, "not signed by the device key"},
		"another TA named":   {nonce, csr, &TEEEvidence{Format: TEEFormat, TA: "another-ta", Sig: ev.Sig}, "not Kario's"},
		"another format":     {nonce, csr, &TEEEvidence{Format: "stand-in", TA: ta.UUID, Sig: ev.Sig}, `format "stand-in"`},
		"a nonce with a bar": {"c0|ffee", csr, ev, `cannot hold "|"`},
		"none":               {nonce, csr, nil, "no TEE statement"},
		"named v1":           {nonce, csr, &TEEEvidence{Format: TEEFormatV1, TA: ta.UUID, Sig: ev.Sig}, "not signed by the device key"},
	} {
		if _, err := VerifyTEEStatement(c.nonce, c.csr, c.ev); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	if _, err := s.TEEEvidence("c0|ffee"); err == nil {
		t.Error("a statement for a nonce with a bar")
	}

	f.statedPub = otherPub
	if ev, err := s.TEEEvidence(nonce); ev != nil || err == nil || !strings.Contains(err.Error(), "the TA stated") {
		t.Errorf("a TA stating another key: %+v %v", ev, err)
	}
	f.statedPub, f.statedTA = nil, "00000000-0000-0000-0000-000000000000"
	if ev, err := s.TEEEvidence(nonce); ev != nil || err == nil || !strings.Contains(err.Error(), "the TA stated") {
		t.Errorf("a TA stating another UUID: %+v %v", ev, err)
	}
	f.statedTA, f.fail = "", ta.ErrTimeout
	if ev, err := s.TEEEvidence(nonce); ev != nil || !errors.Is(err, ta.ErrTimeout) {
		t.Errorf("a TEE that stopped answering: %+v %v", ev, err)
	}
}

// Where the TA speaks 1.7 and keeps the P-256 device key, the store hands
// over v1, which names that key too: it verifies for these three keys
// only, covering the P-256 chain beside the Ed25519 one. Handed over as
// v0 (the bytes a station older than v1 rebuilds) it does not verify, nor
// does v0 handed over as v1: the format names the bytes. A TA stating
// another P-256 key, or none, gives nothing; a TA of 1.6 keeping the key
// gives v0, covering the Ed25519 chain alone, and is not asked for v1.
func TestTEEEvidenceV1(t *testing.T) {
	f, state := newFakeTA(), t.TempDir()
	s, err := teeStore(t, state, f)
	if err != nil {
		t.Fatal(err)
	}
	if s.DeviceLevel(AlgP256) != ui.SecurityTEE {
		t.Fatalf("the P-256 device key at %s", s.DeviceLevel(AlgP256))
	}
	id, pub, pubSM2 := s.CSR()
	csr := CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2, DevicePubP256: s.DevicePubP256()}
	const nonce = "c0ffee"
	ev, err := s.TEEEvidence(nonce)
	if err != nil || ev == nil {
		t.Fatalf("the TA's statement: %+v %v", ev, err)
	}
	if chains, err := VerifyTEEStatement(nonce, csr, ev); err != nil || chains != (TEEChains{Ed25519: true, P256: true}) {
		t.Fatalf("the TA's statement covers %+v: %v", chains, err)
	}
	if raw, _ := json.Marshal(ev); string(raw) != `{"format":"kario-ta-device-keys-v1","ta":"`+ta.UUID+`","sig":"`+ev.Sig+`"}` {
		t.Errorf("the evidence as the station sends it: %s", raw)
	}
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	other, _ := k.PublicKey.Bytes()
	otherP256, noP256, otherSM2 := csr, csr, csr
	otherP256.DevicePubP256, noP256.DevicePubP256, otherSM2.DevicePubSM2 = b64.EncodeToString(other), "", b64.EncodeToString([]byte("another SM2 key"))
	for name, c := range map[string]struct {
		nonce string
		csr   CSR
		ev    *TEEEvidence
	}{
		"another nonce":     {"c0ffef", csr, ev},
		"another P-256 key": {nonce, otherP256, ev},
		"no P-256 key":      {nonce, noP256, ev},
		"another SM2 key":   {nonce, otherSM2, ev},
		"named v0":          {nonce, csr, &TEEEvidence{Format: TEEFormat, TA: ta.UUID, Sig: ev.Sig}},
	} {
		if chains, err := VerifyTEEStatement(c.nonce, c.csr, c.ev); err == nil || !strings.Contains(err.Error(), "not signed by the device key") {
			t.Errorf("%s: %+v %v", name, chains, err)
		}
	}
	for name, stated := range map[string][]byte{"another P-256 key": other, "no P-256 key": {}} {
		f.statedP256 = stated
		if ev, err := s.TEEEvidence(nonce); ev != nil || err == nil || !strings.Contains(err.Error(), "the TA stated") {
			t.Errorf("a TA stating %s: %+v %v", name, ev, err)
		}
	}
	f.statedP256 = nil

	f.proto = ta.ApartProtocol
	older, err := teeStore(t, state, f)
	if err != nil || older.DeviceLevel(AlgP256) != ui.SecurityTEE {
		t.Fatalf("a TA of 1.6: %v", err)
	}
	ev, err = older.TEEEvidence(nonce)
	if err != nil || ev == nil || ev.Format != TEEFormat {
		t.Fatalf("a TA of 1.6's statement: %+v %v", ev, err)
	}
	if chains, err := VerifyTEEStatement(nonce, csr, ev); err != nil || chains != (TEEChains{Ed25519: true}) {
		t.Errorf("a TA of 1.6's statement covers %+v: %v", chains, err)
	}
	if _, err := VerifyTEEStatement(nonce, csr, &TEEEvidence{Format: TEEFormatV1, TA: ta.UUID, Sig: ev.Sig}); err == nil {
		t.Error("v0 handed over as v1 verifies")
	}
}
