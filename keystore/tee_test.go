package keystore

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kario-os/kario/gm"
	"github.com/kario-os/kario/keystore/ta"
	"github.com/kario-os/kario/ui"
)

// fakeTA is Kario's TA in memory: the Ed25519 device key, made once, SIGN
// refusing its statements' tag as the TA does, and what a TEE can do
// wrong.
type fakeTA struct {
	mu          sync.Mutex
	key         ed25519.PrivateKey
	proto, algs uint32
	signs       int
	// fail is every command's error (a TEE that stopped answering).
	fail error
	// statedPub, statedTA: what its statements put in for its key and
	// UUID (nil, "": its own).
	statedPub []byte
	statedTA  string
}

func newFakeTA() *fakeTA { return &fakeTA{proto: ta.Protocol, algs: 1<<ta.P256 | 1<<ta.Ed25519} }

func taErr(r uint32) error { return &ta.Error{Op: "fake", Result: r, Origin: ta.OriginTrustedApp} }

func (f *fakeTA) check(a ta.Alg, key uint32) error {
	if f.fail != nil {
		return f.fail
	}
	if a != ta.Ed25519 || key != ta.KeyDevice {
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
	f.signs++
	return ed25519.Sign(f.key, msg), nil
}

func (f *fakeTA) Statement(nonce, deviceID, pubSM2 string) ([]byte, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, nil, f.fail
	}
	if f.key == nil {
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
	return st, ed25519.Sign(f.key, st), nil
}

func (f *fakeTA) Close() error { return nil }

func (f *fakeTA) pub() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return b64.EncodeToString(f.key.Public().(ed25519.PublicKey))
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
// their own; the level is tee only for the Ed25519 chain's device key;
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

// The P-256 device key is the software backend's inside the TEE one, as
// the SM2 key is (Kario's TA has P-256, but the store does not ask it for
// that key yet): its file under keystore/, its signatures never the TA's,
// its level software, so a tee certificate of it is refused, and its chain
// works under the Ed25519 root beside the TA's key.
func TestTEEBackendP256(t *testing.T) {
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
	const app, payload = "com.example.pay", `{"amount":1800}`
	signs := f.signs
	a, err := s.Attest(app, "n", AlgP256)
	if err != nil || VerifyAttestation(root, a, app, "n") != nil || a.DevicePub != s.DevicePubP256() || a.Security != ui.SecuritySoftware {
		t.Fatalf("P-256 attestation: %v %+v", err, a)
	}
	p, err := s.Sign(app, "codes-p256", AlgP256, payload)
	if err != nil || VerifySign(root, p, app, "codes-p256", payload) != nil || p.Security != ui.SecuritySoftware {
		t.Fatalf("P-256 sign: %v %+v", err, p)
	}
	if f.signs != signs {
		t.Errorf("the TA's Ed25519 key signed %d times on the P-256 chain", f.signs-signs)
	}
	if lv := s.DeviceLevel(AlgP256); lv != ui.SecuritySoftware {
		t.Errorf("the P-256 device key's level: %q", lv)
	}
	if _, err := os.Stat(DeviceP256KeyPath(state)); err != nil {
		t.Errorf("the P-256 device key's file: %v", err)
	}

	ca, err := LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, pub, pubSM2 := s.CSR()
	csr := CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2, DevicePubP256: s.DevicePubP256()}
	tee, err := ca.CertifyLevels(csr, Levels{Ed25519: ui.SecurityTEE, SM2: ui.SecuritySoftware, P256: ui.SecurityTEE})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.InstallDeviceCerts(tee); err == nil || !strings.Contains(err.Error(), "keeps it in software") || s.Provisioned() {
		t.Errorf("a tee certificate of the P-256 key, which is in software: %v", err)
	}
	pair, err := ca.CertifyLevels(csr, Levels{Ed25519: ui.SecurityTEE, SM2: ui.SecuritySoftware, P256: ui.SecuritySoftware})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.InstallDeviceCerts(pair); err != nil {
		t.Fatal(err)
	}
	roots, _ := ParseRoots(pair.Root)
	for alg, want := range map[string]string{"": ui.SecurityTEE, AlgP256: ui.SecuritySoftware} {
		a, err := s.Attest(app, "n", alg)
		if err != nil || VerifyAttestation(roots, a, app, "n") != nil || a.Security != want {
			t.Errorf("%s after the factory's certificates: %v %q, want %q", algName(alg), err, a.Security, want)
		}
	}
}

// On the TEE backend the normal world composes the provisioning message
// from the TA's key and the SM2 one, as in software, and the TA signs it
// through SIGN, which refuses only its statements' tag: the station's
// checks pass for the keystore's own keys, and the TA's key vouches for no
// other SM2 key.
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
// device keys, a TEE phone's SM2 and P-256 device keys and seed, and no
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
		{tee, []string{DeviceSM2KeyPath(tee), DeviceP256KeyPath(tee), SeedPath(tee)}},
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

// The TEE statement is the TA's: composed there with the device key and
// the TA's UUID, it verifies for this nonce and these keys only. A TA
// that states another key or UUID gives none; a software phone has none.
func TestTEEEvidence(t *testing.T) {
	soft, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if ev, err := soft.TEEEvidence("n"); ev != nil || err != nil {
		t.Errorf("a software phone's TEE statement: %+v %v", ev, err)
	}

	f := newFakeTA()
	s, err := teeStore(t, t.TempDir(), f)
	if err != nil {
		t.Fatal(err)
	}
	id, pub, pubSM2 := s.CSR()
	csr := CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}
	const nonce = "c0ffee"
	ev, err := s.TEEEvidence(nonce)
	if err != nil || ev == nil || VerifyTEEStatement(nonce, csr, ev) != nil {
		t.Fatalf("the TA's statement: %+v %v", ev, err)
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
	} {
		if err := VerifyTEEStatement(c.nonce, c.csr, c.ev); err == nil || !strings.Contains(err.Error(), c.want) {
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
