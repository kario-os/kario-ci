package main

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/keystore/ta"
	"github.com/kario-os/kario/ui"
)

// keyShell answers keystore.sign and attest.get for the app id from ks,
// as a Shell would, the answer through JSON as over its socket.
// signArgs and attestArgs, when set, are what a faulty Shell asks the
// keystore for instead of the app's request; proof and att change its
// answer.
type keyShell struct {
	ks         *keystore.Store
	id         string
	signArgs   func(ui.SignArgs) ui.SignArgs
	attestArgs func(ui.AttestArgs) ui.AttestArgs
	proof      func(*ui.KeyProof)
	att        func(*ui.Attestation)
}

func (s keyShell) Call(capName string, args, out any) error {
	var res any
	switch a := args.(type) {
	case ui.SignArgs:
		if s.signArgs != nil {
			a = s.signArgs(a)
		}
		p, err := s.ks.Sign(s.id, a.Key, a.Alg, a.Payload)
		if err != nil {
			return err
		}
		if s.proof != nil {
			s.proof(p)
		}
		res = p
	case ui.AttestArgs:
		if s.attestArgs != nil {
			a = s.attestArgs(a)
		}
		att, err := s.ks.AttestWith(s.id, a.Nonce, a.Alg, ui.AttestSignals{})
		if err != nil {
			return err
		}
		if s.att != nil {
			s.att(att)
		}
		res = att
	default:
		return fmt.Errorf("%s: not a capability of this test", capName)
	}
	if out == nil {
		return nil
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// certified installs on ks the certificates ca signs at lv, as the
// factory does, and returns ca's root.
func certified(t *testing.T, ks *keystore.Store, ca *keystore.CA, lv keystore.Levels) *keystore.Roots {
	t.Helper()
	id, pub, pubSM2 := ks.CSR()
	certs, err := ca.CertifyLevels(keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2, DevicePubP256: ks.DevicePubP256()}, lv)
	if err == nil {
		err = ks.InstallDeviceCerts(certs)
	}
	if err != nil {
		t.Fatal(err)
	}
	root, err := keystore.ParseRoots(certs.Root)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// A certified device's P-256 chain passes and says its level: software,
// or tee where the certifier says the key is in the TEE. A Shell that
// signs in DER, answers on another chain, copies the level wrong or takes
// "P-256" for "p256" fails, and so does a device the factory certified no
// P-256 key of.
func TestP256Check(t *testing.T) {
	const id = "com.phone.ctsprobe"
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ca, err := keystore.LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	soft := ui.SecuritySoftware
	root := certified(t, ks, ca, keystore.Levels{Ed25519: soft, SM2: soft, P256: soft})
	devID, _, _ := ks.CSR()
	teeCert, err := keystore.SignDeviceCertP256Security(ca.Key, devID, ks.DevicePubP256(), ui.SecurityTEE)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		shell        keyShell
		level, want  string
		levelOnError bool
	}{
		{name: "the P-256 chain", level: soft},
		{name: "a device key the certifier says is in the TEE", shell: keyShell{
			proof: func(p *ui.KeyProof) { p.DeviceCert = teeCert },
			att:   func(a *ui.Attestation) { a.DeviceCert, a.Security = teeCert, ui.SecurityTEE },
		}, level: ui.SecurityTEE},
		{name: "a DER signature", shell: keyShell{proof: func(p *ui.KeyProof) { p.Sig = derSig(p.Sig) }},
			want: "signature invalid"},
		{name: "a DER attestation", shell: keyShell{att: func(a *ui.Attestation) { a.Sig = derSig(a.Sig) }},
			want: tr.T("%s: the attestation does not verify: %s", "p256", "attestation signature invalid")},
		{name: "an Ed25519 key for p256", shell: keyShell{signArgs: func(a ui.SignArgs) ui.SignArgs {
			if a.Alg == keystore.AlgP256 {
				a.Key, a.Alg = a.Key+"-ed25519", ""
			}
			return a
		}}, want: tr.T("%s with alg p256 answered with algorithm %q", ui.CapKeySign, "")},
		{name: "an Ed25519 attestation for p256", shell: keyShell{attestArgs: func(a ui.AttestArgs) ui.AttestArgs {
			if a.Alg == keystore.AlgP256 {
				a.Alg = ""
			}
			return a
		}}, want: tr.T("%s with alg p256 answered with algorithm %q", ui.CapAttest, "")},
		{name: "the level copied wrong", shell: keyShell{att: func(a *ui.Attestation) { a.Security = ui.SecurityTEE }},
			want: tr.T("the attestation says the device key is %s, its certificate %s", ui.SecurityTEE, soft), level: soft, levelOnError: true},
		{name: "P-256 signs as p256", shell: keyShell{signArgs: func(a ui.SignArgs) ui.SignArgs {
			if a.Alg == "P-256" {
				a.Alg = keystore.AlgP256
			}
			return a
		}}, want: tr.T("%s with the algorithm name %q was not refused", ui.CapKeySign, "P-256"), level: soft, levelOnError: true},
		{name: "P-256 attests as p256", shell: keyShell{attestArgs: func(a ui.AttestArgs) ui.AttestArgs {
			if a.Alg == "P-256" {
				a.Alg = keystore.AlgP256
			}
			return a
		}}, want: tr.T("%s with the algorithm name %q was not refused", ui.CapAttest, "P-256"), level: soft, levelOnError: true},
	} {
		tc.shell.ks, tc.shell.id = ks, id
		level, err := p256Check(tc.shell, root, id)
		switch {
		case tc.want == "" && (err != nil || level != tc.level):
			t.Errorf("%s: level %q, %v; want %q", tc.name, level, err, tc.level)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		case tc.want != "" && tc.levelOnError && level != tc.level:
			t.Errorf("%s: level %q, want %q", tc.name, level, tc.level)
		}
	}

	old, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	oldRoot := certified(t, old, ca, keystore.Levels{Ed25519: soft, SM2: soft})
	if level, err := p256Check(keyShell{ks: old, id: id}, oldRoot, id); err == nil || !strings.Contains(err.Error(), "no P-256 certificate") || level != "" {
		t.Errorf("a device certified without its P-256 key: %q, %v", level, err)
	}
}

// fakeTA is Kario's TA as the TEE backend uses it (keystore.TA), in
// memory, offering algs: the Ed25519 device key, and the P-256 one where
// it offers P-256.
type fakeTA struct {
	algs    uint32
	key     ed25519.PrivateKey
	keyP256 *ecdsa.PrivateKey
}

func notFound() error {
	return &ta.Error{Op: "fake", Result: ta.ResultItemNotFound, Origin: ta.OriginTrustedApp}
}

func (f *fakeTA) Version() (uint32, uint32, error) {
	return ta.Protocol, f.algs, nil
}

func (f *fakeTA) Generate(a ta.Alg, key uint32) ([]byte, error) {
	switch {
	case key != ta.KeyDevice || !ta.Offers(f.algs, a):
	case a == ta.Ed25519 && f.key == nil:
		_, f.key, _ = ed25519.GenerateKey(rand.Reader)
		return f.PublicKey(a, key)
	case a == ta.P256 && f.keyP256 == nil:
		f.keyP256, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		return f.PublicKey(a, key)
	}
	return nil, fmt.Errorf("fake TA: no key %d of algorithm %d made", key, a)
}

func (f *fakeTA) PublicKey(a ta.Alg, key uint32) ([]byte, error) {
	switch {
	case key != ta.KeyDevice:
	case a == ta.Ed25519 && f.key != nil:
		return f.key.Public().(ed25519.PublicKey), nil
	case a == ta.P256 && f.keyP256 != nil:
		return f.keyP256.PublicKey.Bytes()
	}
	return nil, notFound()
}

func (f *fakeTA) Sign(a ta.Alg, key uint32, msg []byte) ([]byte, error) {
	switch {
	case key != ta.KeyDevice:
	case a == ta.Ed25519 && f.key != nil:
		return ed25519.Sign(f.key, msg), nil
	case a == ta.P256 && f.keyP256 != nil:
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
	return nil, notFound()
}

func (f *fakeTA) Statement(string, string, string) ([]byte, []byte, error) {
	return nil, nil, fmt.Errorf("fake TA: no statements")
}

func (f *fakeTA) Close() error { return nil }

// On the TEE backend the P-256 chain passes at the level its certificate
// states, before provisioning and with the factory's certificates stating
// tee for the Ed25519 chain; the risk signals verify on every chain there
// too. Where the TA offers no P-256 the key is software and a certificate
// stating tee for it is refused; where the TA keeps it, today's stations
// certify it software (the TA's statement does not name it) and the probe
// says software, and a certificate stating tee makes it say tee.
func TestP256CheckOnTheTEEBackend(t *testing.T) {
	const id = "com.phone.ctsprobe"
	for _, c := range []struct {
		name string
		algs uint32
	}{{"a TA without P-256", 1 << ta.Ed25519}, {"a TA keeping the P-256 key", 1<<ta.P256 | 1<<ta.Ed25519}} {
		t.Run(c.name, func(t *testing.T) {
			state, dir := t.TempDir(), t.TempDir()
			f := &fakeTA{algs: c.algs}
			tee := keystore.TEE{Device: filepath.Join(dir, "tee0"), TAFile: filepath.Join(dir, ta.UUID+".ta"),
				Dial: func(string) (keystore.TA, error) { return f, nil }}
			for _, p := range []string{tee.Device, tee.TAFile} {
				if err := os.WriteFile(p, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			ks, why, err := keystore.OpenSelected(state, tee)
			if err != nil {
				t.Fatal(err)
			}
			inTA := ta.Offers(c.algs, ta.P256)
			if ks.DeviceLevel("") != ui.SecurityTEE || f.key == nil || (f.keyP256 != nil) != inTA {
				t.Fatalf("not the TEE backend: %s", why)
			}
			dev, err := keystore.LoadRootPub(keystore.RootPubPath(state))
			if err != nil {
				t.Fatal(err)
			}
			shell := keyShell{ks: ks, id: id}
			if level, err := p256Check(shell, dev, id); err != nil || level != ui.SecuritySoftware {
				t.Errorf("before provisioning: level %q, %v", level, err)
			}
			ca, err := keystore.LoadCA(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			root := certified(t, ks, ca, keystore.Levels{Ed25519: ui.SecurityTEE, SM2: ui.SecuritySoftware, P256: ui.SecuritySoftware})
			if level, err := p256Check(shell, root, id); err != nil || level != ui.SecuritySoftware {
				t.Errorf("with the factory's certificates: level %q, %v", level, err)
			}
			if err := signalsCheck(shell, root, id, ui.PlatformLevel); err != nil {
				t.Errorf("the risk signals: %v", err)
			}
			var a ui.Attestation
			if err := shell.Call(ui.CapAttest, ui.AttestArgs{Nonce: "n"}, &a); err != nil || keystore.Judge(root, &a, id, "n").Security != ui.SecurityTEE {
				t.Errorf("the Ed25519 chain: %v %+v", err, a)
			}
			devID, pub, pubSM2 := ks.CSR()
			teeP256, err := ca.CertifyLevels(keystore.CSR{DeviceID: devID, DevicePub: pub, DevicePubSM2: pubSM2, DevicePubP256: ks.DevicePubP256()},
				keystore.Levels{Ed25519: ui.SecurityTEE, SM2: ui.SecuritySoftware, P256: ui.SecurityTEE})
			if err != nil {
				t.Fatal(err)
			}
			if err := ks.InstallDeviceCerts(teeP256); (err == nil) != inTA {
				t.Fatalf("a certificate stating tee for the P-256 key: %v", err)
			}
			if level, err := p256Check(shell, root, id); inTA && (err != nil || level != ui.SecurityTEE) {
				t.Errorf("with a certificate stating tee for the TA's P-256 key: level %q, %v", level, err)
			}
		})
	}
}
