package factory

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/keystore/ta"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// A unit whose device key is in the TEE offers the station its TA's
// statement for the station's nonce, as keystored gave it: through the
// runner and through the socket alike. A software unit offers none
// (TestStationAPI).
func TestStationTEEStatement(t *testing.T) {
	s := loadSKU(t, "qemu-t9")
	f := newFake(t, s, false)
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csr := keystore.CSR{DeviceID: keystore.DeviceIDFor(pub), DevicePub: base64.StdEncoding.EncodeToString(pub), DevicePubSM2: "BM4b"}
	var mu sync.Mutex
	var asked []string
	err = f.serve(svc.KeystoredSock, func(method string, params json.RawMessage) (any, error) {
		switch method {
		case svc.KeyCSR:
			return csr, nil
		case svc.KeyTEEStatement:
			var p struct{ Nonce string }
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, err
			}
			mu.Lock()
			asked = append(asked, p.Nonce)
			mu.Unlock()
			sig := ed25519.Sign(key, keystore.TEEStatement(p.Nonce, csr, ta.UUID))
			return &keystore.TEEEvidence{Format: keystore.TEEFormat, TA: ta.UUID, Sig: base64.StdEncoding.EncodeToString(sig)}, nil
		}
		return nil, fmt.Errorf("keystored: %s", method)
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(NewServer(f.Env, s, "").Station())
	defer ts.Close()

	for name, k := range map[string]Keystore{"the runner": Dial(ts.URL), "the socket": KeystoreSock(filepath.Join(f.Env.RunDir, svc.KeystoredSock))} {
		got, err := k.CSR()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		ev, err := k.TEEEvidence("station-1:n")
		if err == nil {
			_, err = keystore.VerifyTEEStatement("station-1:n", got, ev)
		}
		if err != nil {
			t.Errorf("%s: %+v %v", name, ev, err)
		}
	}
	for _, body := range []string{`{}`, `{"nonce":""}`, `{"nonce":"` + strings.Repeat("n", 257) + `"}`} {
		res, err := http.Post(ts.URL+PathTEE, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("POST %s %.24s: %d", PathTEE, body, res.StatusCode)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(asked) != 2 || asked[0] != "station-1:n" || asked[1] != "station-1:n" {
		t.Errorf("keystored was asked for the statements of %q", asked)
	}
}

// standInTA is Kario's TA in memory: the Ed25519 device key, and with
// p256 the P-256 one, each made once, and its statements of them (v1, of
// a TA of 1.7, naming the P-256 key), which SIGN refuses to sign as the
// TA does. proto is the protocol it speaks (0: ta.Protocol).
type standInTA struct {
	mu      sync.Mutex
	key     ed25519.PrivateKey
	keyP256 *ecdsa.PrivateKey
	p256    bool
	proto   uint32
}

func taRefuses(r uint32) error {
	return &ta.Error{Op: "stand-in", Result: r, Origin: ta.OriginTrustedApp}
}

func (f *standInTA) Version() (uint32, uint32, error) {
	proto, algs := f.proto, uint32(1<<ta.Ed25519)
	if proto == 0 {
		proto = ta.Protocol
	}
	if f.p256 {
		algs |= 1 << ta.P256
	}
	return proto, algs, nil
}

func (f *standInTA) Generate(a ta.Alg, _ uint32) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a == ta.P256 {
		f.keyP256, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		return f.keyP256.PublicKey.Bytes()
	}
	_, f.key, _ = ed25519.GenerateKey(rand.Reader)
	return f.key.Public().(ed25519.PublicKey), nil
}

func (f *standInTA) PublicKey(a ta.Alg, _ uint32) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case a == ta.P256 && f.keyP256 != nil:
		return f.keyP256.PublicKey.Bytes()
	case a != ta.P256 && f.key != nil:
		return f.key.Public().(ed25519.PublicKey), nil
	}
	return nil, taRefuses(ta.ResultItemNotFound)
}

func (f *standInTA) Sign(a ta.Alg, _ uint32, msg []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.HasPrefix(string(msg), ta.StatementTag) {
		return nil, taRefuses(ta.ResultAccessDenied)
	}
	if a == ta.P256 {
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
	return ed25519.Sign(f.key, msg), nil
}

func (f *standInTA) Statement(nonce, deviceID, pubSM2 string) ([]byte, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pub := base64.StdEncoding.EncodeToString(f.key.Public().(ed25519.PublicKey))
	st := []byte(ta.StatementV0 + nonce + "|" + deviceID + "|" + pub + "|" + pubSM2 + "|" + ta.UUID)
	return st, ed25519.Sign(f.key, st), nil
}

func (f *standInTA) StatementV1(nonce, deviceID, pubSM2 string) ([]byte, []byte, error) {
	if proto, _, _ := f.Version(); proto < ta.StatementV1Protocol {
		return nil, nil, taRefuses(ta.ResultNotSupported)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var p256 []byte
	if f.keyP256 != nil {
		p256, _ = f.keyP256.PublicKey.Bytes()
	}
	b64 := base64.StdEncoding.EncodeToString
	st := []byte(ta.StatementV1 + nonce + "|" + deviceID + "|" + b64(f.key.Public().(ed25519.PublicKey)) + "|" + pubSM2 + "|" + b64(p256) + "|" + ta.UUID)
	return st, ed25519.Sign(f.key, st), nil
}

func (f *standInTA) Close() error { return nil }

// teeKeystore is a unit's keystore whose Ed25519 device key is in a TA
// (standInTA) offering no P-256, opened as phone-keystored opens it;
// teeP256Keystore's TA keeps the P-256 device key too, and
// olderP256Keystore's does as well but speaks 1.6, before statement v1.
func teeKeystore(t *testing.T) *keystore.Store { return teeKeystoreOf(t, &standInTA{}) }

func teeP256Keystore(t *testing.T) *keystore.Store {
	return teeKeystoreOf(t, &standInTA{p256: true})
}

func olderP256Keystore(t *testing.T) *keystore.Store {
	return teeKeystoreOf(t, &standInTA{p256: true, proto: ta.ApartProtocol})
}

func teeKeystoreOf(t *testing.T, f *standInTA) *keystore.Store {
	t.Helper()
	ks := openTEE(t, f, filepath.Join(t.TempDir(), "state"))
	if p256 := ks.DeviceLevel(keystore.AlgP256); (p256 == ui.SecurityTEE) != f.p256 {
		t.Fatalf("the P-256 device key at %s", p256)
	}
	return ks
}

// openTEE opens the keystore of the state directory over f as
// phone-keystored does.
func openTEE(t *testing.T, f *standInTA, state string) *keystore.Store {
	t.Helper()
	dir := t.TempDir()
	tee := keystore.TEE{Device: filepath.Join(dir, "tee0"), TAFile: filepath.Join(dir, ta.UUID+".ta")}
	for _, p := range []string{tee.Device, tee.TAFile} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tee.Dial = func(string) (keystore.TA, error) { return f, nil }
	ks, why, err := keystore.OpenSelected(state, tee)
	if err != nil || ks.DeviceLevel("") != ui.SecurityTEE {
		t.Fatalf("%s: %v", why, err)
	}
	return ks
}

func softwareKeystore(t *testing.T) *keystore.Store {
	t.Helper()
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return ks
}

// statementUnit is a unit that counts the station's asks for its TA's
// statement and may hand over something else (evidence).
type statementUnit struct {
	storeUnit
	asked    int
	evidence func(ks *keystore.Store, nonce string) (*keystore.TEEEvidence, error)
}

func (u *statementUnit) TEEEvidence(nonce string) (*keystore.TEEEvidence, error) {
	u.asked++
	if u.evidence != nil {
		return u.evidence(u.ks, nonce)
	}
	return u.storeUnit.TEEEvidence(nonce)
}

// The station certifies a unit whose TA keeps its Ed25519 device key tee
// on that chain and software on the SM2 one, when it is let to and the
// TA's statement for its nonce verifies; tee on the P-256 chain too where
// the TA keeps that key and speaks 1.7, whose statement v1 names it,
// software where the TA speaks 1.6 (v0) or the key is in software.
// Software on every chain otherwise: by default (Provision, which does not
// ask for the statement), for a software unit, and for a statement of
// another nonce or TA, v1 handed over as v0, or none. Each unit installs
// its certificates, and attests at those levels.
func TestProvisionLevels(t *testing.T) {
	const app, nonce = "com.example.pay", "station-1:n"
	ca, err := keystore.LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	roots, _ := keystore.ParseRoots(ca.Root)
	software := keystore.Levels{Ed25519: ui.SecuritySoftware, SM2: ui.SecuritySoftware, P256: ui.SecuritySoftware}
	for _, c := range []struct {
		name     string
		unit     func(*testing.T) *keystore.Store
		tee      bool
		evidence func(*keystore.Store, string) (*keystore.TEEEvidence, error)
		want     keystore.Levels
		asked    int
	}{
		{"a TEE unit", teeKeystore, true, nil, keystore.Levels{Ed25519: ui.SecurityTEE, SM2: ui.SecuritySoftware, P256: ui.SecuritySoftware}, 1},
		{"a TEE unit by default", teeKeystore, false, nil, software, 0},
		{"a TEE unit keeping its P-256 key in the TA", teeP256Keystore, true, nil, keystore.Levels{Ed25519: ui.SecurityTEE, SM2: ui.SecuritySoftware, P256: ui.SecurityTEE}, 1},
		{"a TEE unit keeping its P-256 key in the TA by default", teeP256Keystore, false, nil, software, 0},
		{"a TA of 1.6 keeping the P-256 key", olderP256Keystore, true, nil, keystore.Levels{Ed25519: ui.SecurityTEE, SM2: ui.SecuritySoftware, P256: ui.SecuritySoftware}, 1},
		{"v1 handed over as v0", teeP256Keystore, true, func(ks *keystore.Store, n string) (*keystore.TEEEvidence, error) {
			ev, err := ks.TEEEvidence(n)
			if ev != nil {
				ev.Format = keystore.TEEFormat
			}
			return ev, err
		}, software, 1},
		{"a software unit", softwareKeystore, true, nil, software, 1},
		{"another nonce's statement", teeKeystore, true, func(ks *keystore.Store, _ string) (*keystore.TEEEvidence, error) {
			return ks.TEEEvidence("station-1:other")
		}, software, 1},
		{"a statement naming another TA", teeKeystore, true, func(ks *keystore.Store, n string) (*keystore.TEEEvidence, error) {
			ev, err := ks.TEEEvidence(n)
			if ev != nil {
				ev.TA = "another-ta"
			}
			return ev, err
		}, software, 1},
		{"a runner older than the statement", teeKeystore, true, func(*keystore.Store, string) (*keystore.TEEEvidence, error) {
			return nil, errors.New("runner: POST " + PathTEE + ": 404 ")
		}, software, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			ks := c.unit(t)
			u := &statementUnit{storeUnit: storeUnit{ks}, evidence: c.evidence}
			var id string
			var err error
			if c.tee {
				var lv keystore.Levels
				id, lv, err = ProvisionLevels(u, ca, nonce, true)
				if lv != c.want {
					t.Errorf("levels %+v, want %+v", lv, c.want)
				}
			} else {
				id, err = Provision(u, ca, nonce)
			}
			if devID, _, _ := ks.CSR(); err != nil || id != devID || !ks.Provisioned() {
				t.Fatalf("provisioned %q (%v): %v", id, ks.Provisioned(), err)
			}
			if u.asked != c.asked {
				t.Errorf("asked for the TA's statement %d times, want %d", u.asked, c.asked)
			}
			for alg, want := range map[string]string{"": c.want.Ed25519, keystore.AlgSM2: c.want.SM2, keystore.AlgP256: c.want.P256} {
				a, err := ks.AttestEnv(app, "n", alg, false, false)
				if err != nil || a.Security != want {
					t.Fatalf("%q attestation: %v %+v", alg, err, a)
				}
				if v := keystore.Judge(roots, a, app, "n"); v.Integrity != keystore.IntegrityDevice || v.Security != want {
					t.Errorf("%q: %+v, want %s", alg, v, want)
				}
			}
		})
	}
}

// Statement v1 covers the P-256 chain for the P-256 key the CSR names
// alone: checked against a CSR naming another P-256 key, or none, it does
// not verify, and UnitLevels states software on every chain.
func TestUnitLevelsP256Named(t *testing.T) {
	const nonce = "station-1:n"
	ks := teeP256Keystore(t)
	u := storeUnit{ks}
	csr, err := u.CSR()
	if err != nil || csr.DevicePubP256 == "" {
		t.Fatalf("%+v %v", csr, err)
	}
	if lv := UnitLevels(u, csr, nonce, true); lv != (keystore.Levels{Ed25519: ui.SecurityTEE, SM2: ui.SecuritySoftware, P256: ui.SecurityTEE}) {
		t.Errorf("the CSR's own P-256 key: %+v", lv)
	}
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	other, _ := k.PublicKey.Bytes()
	otherP256, noP256 := csr, csr
	otherP256.DevicePubP256, noP256.DevicePubP256 = base64.StdEncoding.EncodeToString(other), ""
	if lv := UnitLevels(u, otherP256, nonce, true); lv != (keystore.Levels{Ed25519: ui.SecuritySoftware, SM2: ui.SecuritySoftware, P256: ui.SecuritySoftware}) {
		t.Errorf("a CSR naming another P-256 key: %+v", lv)
	}
	if lv := UnitLevels(u, noP256, nonce, true); lv != (keystore.Levels{Ed25519: ui.SecuritySoftware, SM2: ui.SecuritySoftware}) {
		t.Errorf("a CSR naming no P-256 key: %+v", lv)
	}
}

// unaskingSock is a station older than the ask for the P-256 key in the
// TA: its request is keystored's ordinary one.
type unaskingSock struct{ KeystoreSock }

func (k unaskingSock) CSR() (keystore.CSR, error) { return keystore.ReadCSR(string(k.KeystoreSock)) }

// A TEE unit set up before its TA kept the P-256 device key keeps that key
// in software, and the station provisioning it asks for the TA's
// (Keystore.CSR): it certifies that one, tee as the TA's statement v1
// names it, and the certificates installed move the device key into the
// TA. So through the runner (a unit only it certified itself, which the
// runner's gate lets in; the runner writes the certificates between
// keystored's check and its install) and through the socket (a unit a
// station provisioned before, provisioned again). A station that does not
// ask certifies the software key, which stays.
func TestStationMovesP256(t *testing.T) {
	const app, nonce = "com.example.pay", "station-2:n"
	s := loadSKU(t, "qemu-t9")
	sock := func(f *Fake) string { return filepath.Join(f.Env.RunDir, svc.KeystoredSock) }
	for _, c := range []struct {
		name        string
		provisioned bool
		station     func(f *Fake, runner string) Keystore
		moved       bool
	}{
		{"the runner", false, func(_ *Fake, runner string) Keystore { return Dial(runner) }, true},
		{"the socket", true, func(f *Fake, _ string) Keystore { return KeystoreSock(sock(f)) }, true},
		{"a station that does not ask", true, func(f *Fake, _ string) Keystore { return unaskingSock{KeystoreSock(sock(f))} }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ca, err := keystore.LoadCA(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			state := filepath.Join(t.TempDir(), "state")
			stand := &standInTA{}
			ks := openTEE(t, stand, state)
			if c.provisioned {
				if _, err := Provision(storeUnit{ks}, ca, "station-1:n"); err != nil {
					t.Fatal(err)
				}
			}
			stand.p256 = true
			ks = openTEE(t, stand, state)
			was, err := ks.StationCSR(false)
			if err != nil || ks.DeviceLevel(keystore.AlgP256) != ui.SecuritySoftware || ks.Provisioned() != c.provisioned {
				t.Fatalf("not a unit set up before: %+v %v", was, err)
			}
			f := newFakeWith(t, s, FakeOptions{Store: ks, StateDir: state})
			runner := httptest.NewServer(NewServer(f.Env, s, "").Station())
			defer runner.Close()

			id, lv, err := ProvisionLevels(c.station(f, runner.URL), ca, nonce, true)
			want := keystore.Levels{Ed25519: ui.SecurityTEE, SM2: ui.SecuritySoftware, P256: ui.SecuritySoftware}
			if c.moved {
				want.P256 = ui.SecurityTEE
			}
			if err != nil || id != was.DeviceID || lv != want {
				t.Fatalf("provisioned %q at %+v, want %+v: %v", id, lv, want, err)
			}
			now, err := ks.StationCSR(false)
			if err != nil {
				t.Fatal(err)
			}
			_, soft := os.Stat(keystore.DeviceP256KeyPath(state))
			taKey := stand.pubP256()
			switch {
			case c.moved && (now.DevicePubP256 != taKey || taKey == "" || ks.DeviceLevel(keystore.AlgP256) != ui.SecurityTEE || !errors.Is(soft, os.ErrNotExist)):
				t.Errorf("not moved: the P-256 device key %s at %s, the TA's %q, the software key's file: %v", now.DevicePubP256, ks.DeviceLevel(keystore.AlgP256), taKey, soft)
			case !c.moved && (now != was || taKey != "" || ks.DeviceLevel(keystore.AlgP256) != ui.SecuritySoftware || soft != nil):
				t.Errorf("moved: the P-256 device key %s at %s (was %s), the TA's %q, the software key's file: %v", now.DevicePubP256, ks.DeviceLevel(keystore.AlgP256), was.DevicePubP256, taKey, soft)
			}
			roots, _ := keystore.ParseRoots(ca.Root)
			a, err := ks.AttestEnv(app, "n", keystore.AlgP256, false, false)
			if err != nil {
				t.Fatal(err)
			}
			if v := keystore.Judge(roots, a, app, "n"); v.Integrity != keystore.IntegrityDevice || v.Security != want.P256 || a.DevicePub != now.DevicePubP256 {
				t.Errorf("the P-256 attestation %+v: %+v", a, v)
			}
		})
	}
}

// A Fake over a store its caller set up before (FakeOptions.Store: a TEE
// unit whose P-256 device key is in software) serves keystored over that
// store from NewFake on and opens none in its directory: the csr names
// that store's device keys, the TA's P-256 one as a station asks, and the
// runner writes the certificates into the store's state directory before
// keystored takes them up. After the Fake's Close the store is still the
// caller's to use. A Store without its StateDir is refused.
func TestFakeOverAStore(t *testing.T) {
	const app, nonce = "com.example.pay", "n"
	s := loadSKU(t, "qemu-t9")
	state := filepath.Join(t.TempDir(), "state")
	stand := &standInTA{}
	openTEE(t, stand, state)
	stand.p256 = true
	ks := openTEE(t, stand, state)
	if ks.DeviceLevel(keystore.AlgP256) != ui.SecuritySoftware || ks.Provisioned() {
		t.Fatalf("not a unit set up before: the P-256 device key at %s", ks.DeviceLevel(keystore.AlgP256))
	}
	f := newFakeWith(t, s, FakeOptions{Store: ks, StateDir: state})
	if f.Store != ks || f.Env.StateDir != state {
		t.Fatalf("the Fake's store %p in %q, given %p in %q", f.Store, f.Env.StateDir, ks, state)
	}
	if _, err := os.Stat(filepath.Join(f.Dir, "keystore")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the Fake opened a store of its own: %v", err)
	}

	got, err := KeystoreSock(filepath.Join(f.Env.RunDir, svc.KeystoredSock)).CSR()
	if err != nil {
		t.Fatal(err)
	}
	id, pub, sm2 := ks.CSR()
	taKey := stand.pubP256()
	if got.DeviceID != id || got.DevicePub != pub || got.DevicePubSM2 != sm2 || taKey == "" || got.DevicePubP256 != taKey {
		t.Errorf("the csr %+v, the store's %s %s %s and its TA's P-256 key %q", got, id, pub, sm2, taKey)
	}

	runner := httptest.NewServer(NewServer(f.Env, s, "").Station())
	defer runner.Close()
	ca, err := keystore.LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if pid, err := Provision(Dial(runner.URL), ca, "station-1:n"); err != nil || pid != id {
		t.Fatalf("provisioned %q: %v", pid, err)
	}
	f.mu.Lock()
	calls := f.certCalls
	f.mu.Unlock()
	if want := []string{"check_cert (device.cert there: false)", "install_cert (device.cert there: true)"}; !slices.Equal(calls, want) || !ks.Provisioned() {
		t.Errorf("keystored was asked %q, want %q; the store provisioned: %v", calls, want, ks.Provisioned())
	}

	f.Close()
	roots, _ := keystore.ParseRoots(ca.Root)
	if a, err := ks.Attest(app, nonce, ""); err != nil || keystore.VerifyAttestation(roots, a, app, nonce) != nil {
		t.Errorf("the store after the Fake's Close: %v", err)
	}
	if _, err := NewFake(t.TempDir(), s, FakeOptions{Store: ks}); err == nil {
		t.Error("a Store without its StateDir")
	}
}

// pubP256 is the TA's P-256 key, "" for none.
func (f *standInTA) pubP256() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.keyP256 == nil {
		return ""
	}
	raw, _ := f.keyP256.PublicKey.Bytes()
	return base64.StdEncoding.EncodeToString(raw)
}
