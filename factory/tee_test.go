package factory

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
		if err != nil || keystore.VerifyTEEStatement("station-1:n", got, ev) != nil {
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

// standInTA is Kario's TA in memory: the Ed25519 device key, made once,
// and its statements of it, which SIGN refuses to sign as the TA does.
type standInTA struct {
	mu  sync.Mutex
	key ed25519.PrivateKey
}

func (f *standInTA) Version() (uint32, uint32, error) { return ta.Protocol, 1 << ta.Ed25519, nil }

func (f *standInTA) Generate(ta.Alg, uint32) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, f.key, _ = ed25519.GenerateKey(rand.Reader)
	return f.key.Public().(ed25519.PublicKey), nil
}

func (f *standInTA) PublicKey(ta.Alg, uint32) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.key == nil {
		return nil, &ta.Error{Op: "stand-in", Result: ta.ResultItemNotFound, Origin: ta.OriginTrustedApp}
	}
	return f.key.Public().(ed25519.PublicKey), nil
}

func (f *standInTA) Sign(_ ta.Alg, _ uint32, msg []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.HasPrefix(string(msg), ta.StatementTag) {
		return nil, &ta.Error{Op: "stand-in", Result: ta.ResultAccessDenied, Origin: ta.OriginTrustedApp}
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

func (f *standInTA) Close() error { return nil }

// teeKeystore is a unit's keystore whose Ed25519 device key is in a TA
// (standInTA), opened as phone-keystored opens it.
func teeKeystore(t *testing.T) *keystore.Store {
	t.Helper()
	dir := t.TempDir()
	tee := keystore.TEE{Device: filepath.Join(dir, "tee0"), TAFile: filepath.Join(dir, ta.UUID+".ta")}
	for _, p := range []string{tee.Device, tee.TAFile} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := &standInTA{}
	tee.Dial = func(string) (keystore.TA, error) { return f, nil }
	ks, why, err := keystore.OpenSelected(filepath.Join(dir, "state"), tee)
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
// on that chain and software on the SM2 and P-256 ones, when it is let to
// and the TA's statement for its nonce verifies; software on every chain
// otherwise: by default (Provision, which does not ask for the
// statement), for a software unit, and for a statement of another nonce
// or TA, or none. Each unit installs its certificates, and attests at
// those levels.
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
