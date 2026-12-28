package keystore

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// Each risk signal is in what the device key signs: an attestation whose
// signals were edited, or moved onto another statement, does not verify.
func TestAttestSignals(t *testing.T) {
	s, dir := open(t)
	root, err := LoadRootPub(RootPubPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	for _, alg := range []string{"", AlgSM2, AlgP256} {
		a, err := s.AttestEnv("com.example.pay", "n1", alg, true, false)
		if err != nil {
			t.Fatal(err)
		}
		want := ui.AttestSignals{DeveloperMode: true, Level: ui.PlatformLevel}
		if a.Signals == nil || *a.Signals != want {
			t.Fatalf("%q: signals %+v, want %+v", alg, a.Signals, want)
		}
		if err := VerifyAttestation(root, a, "com.example.pay", "n1"); err != nil {
			t.Fatalf("%q: %v", alg, err)
		}
		for name, edit := range map[string]func(*ui.AttestSignals){
			"developer mode": func(x *ui.AttestSignals) { x.DeveloperMode = !x.DeveloperMode },
			"USB debugging":  func(x *ui.AttestSignals) { x.USBDebugging = !x.USBDebugging },
			"ever unlocked":  func(x *ui.AttestSignals) { x.EverUnlocked = !x.EverUnlocked },
			"level":          func(x *ui.AttestSignals) { x.Level++ },
		} {
			edited := *a.Signals
			edit(&edited)
			if bytes.Equal(AttestSignalsMsg(a.DeviceID, a.AppID, a.Nonce, a.Boot, edited), AttestSignalsMsg(a.DeviceID, a.AppID, a.Nonce, a.Boot, *a.Signals)) {
				t.Errorf("%q: %s is not in the signed message", alg, name)
			}
			forged := *a
			forged.Signals = &edited
			if VerifyAttestation(root, &forged, "com.example.pay", "n1") == nil {
				t.Errorf("%q: an attestation with %s edited verified", alg, name)
			}
		}
		other, _ := s.AttestEnv("com.example.pay", "n2", alg, false, false)
		moved := *other
		moved.Signals, moved.SigSignals = a.Signals, a.SigSignals
		if VerifyAttestation(root, &moved, "com.example.pay", "n2") == nil {
			t.Errorf("%q: signals moved onto another statement verified", alg)
		}
	}
	if a, _ := s.Attest("com.example.pay", "n", ""); a.Signals != nil || a.SigSignals != "" {
		t.Errorf("Attest (the factory station's) carries signals: %+v", a)
	}
}

// A verifier that predates the signals reads the statement as before: the
// JSON it knows and the signature over it are unchanged.
func TestOldVerifierAcceptsSignals(t *testing.T) {
	s, dir := open(t)
	root, _ := LoadRootPub(RootPubPath(dir))
	a, err := s.AttestEnv("com.example.bank", "order-42", "", true, true)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(a)
	var old struct {
		Alg        string `json:"alg,omitempty"`
		DeviceID   string `json:"device_id"`
		DevicePub  string `json:"device_pub"`
		DeviceCert string `json:"device_cert"`
		AppID      string `json:"app_id"`
		Nonce      string `json:"nonce"`
		Boot       string `json:"boot"`
		Sig        string `json:"sig"`
		Security   string `json:"security,omitempty"`
	}
	if err := json.Unmarshal(raw, &old); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyDevice(root, old.Alg, old.DeviceID, old.DevicePub, old.DeviceCert); err != nil {
		t.Fatal(err)
	}
	if !verifyApp(old.Alg, old.DevicePub, AttestMsg(old.DeviceID, old.AppID, old.Nonce, old.Boot), old.Sig) {
		t.Fatal("the statement's own signature no longer verifies the old way")
	}
}

// Unlocking leaves a record that locking again does not remove; a store
// unlocked before there was one gets it when it is locked again.
func TestEverUnlocked(t *testing.T) {
	s, _ := open(t)
	if s.EverUnlocked() {
		t.Fatal("a new device says it was unlocked")
	}
	if a, _ := s.AttestEnv("com.example.a", "n", "", false, false); a.Signals.EverUnlocked {
		t.Fatal("a new device attests ever unlocked")
	}
	if err := s.SetUnlocked(true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetUnlocked(false); err != nil {
		t.Fatal(err)
	}
	a, _ := s.AttestEnv("com.example.a", "n", "", false, false)
	if a.Boot != BootState || !a.Signals.EverUnlocked {
		t.Fatalf("locked again: boot %q, signals %+v", a.Boot, a.Signals)
	}

	old, dir2 := open(t)
	if err := statefile.Write(UnlockedPath(dir2), []byte("unlocked by the owner\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !old.EverUnlocked() {
		t.Fatal("an unlocked device without the record says it never was")
	}
	if err := old.SetUnlocked(false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(EverUnlockedPath(dir2)); err != nil || !old.EverUnlocked() {
		t.Fatalf("locking a device unlocked before the record left none: %v", err)
	}
}

// Judge's labels (22-developer-api.md §4.1).
func TestJudge(t *testing.T) {
	s, dir := open(t)
	root, _ := LoadRootPub(RootPubPath(dir))
	const app = "com.example.bank"
	env := func(nonce string, dev, usb bool) *ui.Attestation {
		t.Helper()
		a, err := s.AttestEnv(app, nonce, "", dev, usb)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	plain, _ := s.Attest(app, "plain", "")
	stripped := env("stripped", true, false)
	stripped.Signals = nil
	edited := env("edited", true, false)
	edited.Signals.DeveloperMode = false
	type want struct {
		integrity Integrity
		reasons   []string
		dev, usb  bool
	}
	check := func(name string, a *ui.Attestation, nonce string, w want) {
		t.Helper()
		v := Judge(root, a, app, nonce)
		if v.Integrity != w.integrity || (w.integrity != IntegrityNone && !slices.Equal(v.Reasons, w.reasons)) ||
			v.DeveloperMode != w.dev || v.USBDebugging != w.usb {
			t.Errorf("%s: %+v, want %+v", name, v, w)
		}
		if w.integrity == IntegrityDevice && v.Level != ui.PlatformLevel {
			t.Errorf("%s: level %d", name, v.Level)
		}
	}
	check("locked, never unlocked", env("a", false, false), "a", want{integrity: IntegrityDevice})
	check("developer mode", env("b", true, false), "b", want{integrity: IntegrityDevice, dev: true})
	check("USB debugging", env("c", true, true), "c", want{integrity: IntegrityDevice, dev: true, usb: true})
	check("no signals (an older system)", plain, "plain", want{integrity: IntegrityBasic, reasons: []string{ReasonNoSignals}})
	check("signals stripped", stripped, "stripped", want{integrity: IntegrityBasic, reasons: []string{ReasonNoSignals}})
	check("signals edited", edited, "edited", want{integrity: IntegrityNone})
	check("another nonce", env("d", false, false), "e", want{integrity: IntegrityNone})
	check("nothing", nil, "f", want{integrity: IntegrityNone})
	_, dir2 := open(t)
	otherRoot, _ := LoadRootPub(RootPubPath(dir2))
	if v := Judge(otherRoot, env("g", false, false), app, "g"); v.Integrity != IntegrityNone {
		t.Errorf("another maker's root: %+v", v)
	}
	if err := s.SetUnlocked(true); err != nil {
		t.Fatal(err)
	}
	check("unlocked", env("h", false, false), "h", want{integrity: IntegrityBasic, reasons: []string{ReasonUnlocked}})
	if err := s.SetUnlocked(false); err != nil {
		t.Fatal(err)
	}
	check("locked again", env("i", false, false), "i", want{integrity: IntegrityBasic, reasons: []string{ReasonEverUnlocked}})
}

// A verdict's security is the device certificate's: the statement's own
// is the keystore's word, which no signature covers, so a statement that
// says more, less or nothing changes neither the level nor the label.
func TestJudgeIgnoresUnsignedSecurity(t *testing.T) {
	s, dir := open(t)
	root, _ := LoadRootPub(RootPubPath(dir))
	const app = "com.example.bank"
	for _, alg := range []string{"", AlgSM2} {
		for _, claim := range []string{ui.SecurityTEE, "", "strongbox"} {
			a, err := s.AttestEnv(app, "n", alg, false, false)
			if err != nil {
				t.Fatal(err)
			}
			if a.Security != ui.SecuritySoftware {
				t.Fatalf("%q: a keystore whose certificate states no level attests security %q", alg, a.Security)
			}
			a.Security = claim
			if v := Judge(root, a, app, "n"); v.Integrity != IntegrityDevice || v.Security != ui.SecuritySoftware {
				t.Errorf("%q: a software certificate under the claim %q: %+v", alg, claim, v)
			}
		}
	}
}

// appKeysInTEE is a backend that keeps the app keys and the device keys in
// the TEE, as a TA that made them all would.
type appKeysInTEE struct{ Backend }

func (appKeysInTEE) Level() string { return ui.SecurityTEE }

func (appKeysInTEE) DeviceLevel(string) string { return ui.SecurityTEE }

// The keystore's attestations say what its device certificate states: a
// store holding tee certificates, as one whose TEE made its device keys
// would, attests tee on both chains, and its verdicts agree. Its proofs say
// where its app keys are, which no certificate states: software there, and
// tee only from a backend that keeps app keys in the TEE beside a
// certificate that says tee.
func TestKeystoreReportsCertifiedSecurity(t *testing.T) {
	ca, err := LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	certifyTEE := func(s *Store) {
		t.Helper()
		id, pub, pubSM2 := s.CSR()
		tee, err := ca.CertifySecurity(CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}, ui.SecurityTEE)
		if err != nil {
			t.Fatal(err)
		}
		s.devCert, s.devCertSM2 = tee.Cert, tee.CertSM2
	}
	s, _ := open(t)
	certifyTEE(s)
	roots, _ := ParseRoots(ca.Root)
	const app = "com.example.bank"
	for _, alg := range []string{"", AlgSM2} {
		a, err := s.AttestEnv(app, "n", alg, false, false)
		if err != nil || a.Security != ui.SecurityTEE {
			t.Fatalf("%q: attestation %+v: %v", alg, a, err)
		}
		if v := Judge(roots, a, app, "n"); v.Integrity != IntegrityDevice || v.Security != ui.SecurityTEE {
			t.Errorf("%q: %+v", alg, v)
		}
		alias := "k" + alg
		p, err := s.Sign(app, alias, alg, "x")
		if err != nil || p.Security != ui.SecuritySoftware || VerifySign(roots, p, app, alias, "x") != nil {
			t.Errorf("%q: proof %+v: %v", alg, p, err)
		}
	}

	dir := t.TempDir()
	hw, err := OpenWith(dir, appKeysInTEE{NewSoftware(dir)})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := hw.Sign(app, "k", "", "x"); err != nil || p.Security != ui.SecuritySoftware {
		t.Errorf("app keys in the TEE under the development root's certificate: proof %+v: %v", p, err)
	}
	certifyTEE(hw)
	for _, alg := range []string{"", AlgSM2} {
		alias := "k" + alg
		p, err := hw.Sign(app, alias, alg, "x")
		if err != nil || p.Security != ui.SecurityTEE || VerifySign(roots, p, app, alias, "x") != nil {
			t.Errorf("%q: app keys in the TEE under a tee certificate: proof %+v: %v", alg, p, err)
		}
	}
}

const testDevKey = "ZGV2ZWxvcGVyIGtleSBmb3IgdGhlIHRlc3QgMDEyMzQ="

// A development build's signals (v2) are signed apart from v1's, which
// stay as they were: a verifier that knows only v1 still accepts the
// statement, and none of v2's can be added, edited or moved.
func TestDevBuildSignals(t *testing.T) {
	s, dir := open(t)
	root, err := LoadRootPub(RootPubPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	const app = "com.example.bank"
	signals := func(x *ui.Attestation, edit func(*ui.AttestSignals)) {
		c := *x.Signals
		edit(&c)
		x.Signals = &c
	}
	for _, alg := range []string{"", AlgSM2, AlgP256} {
		a, err := s.AttestWith(app, "n1", alg, ui.AttestSignals{DeveloperMode: true, DevInstall: true, DevKey: testDevKey, EverUnlocked: true, Level: 99})
		if err != nil {
			t.Fatal(err)
		}
		want := ui.AttestSignals{DeveloperMode: true, DevInstall: true, DevKey: testDevKey, Level: ui.PlatformLevel}
		if a.Signals == nil || *a.Signals != want || a.SigSignalsV2 == "" {
			t.Fatalf("%q: signals %+v (v2 signature %q), want %+v", alg, a.Signals, a.SigSignalsV2, want)
		}
		if err := VerifyAttestation(root, a, app, "n1"); err != nil {
			t.Fatalf("%q: %v", alg, err)
		}
		if !verifyApp(a.Alg, a.DevicePub, AttestSignalsMsg(a.DeviceID, a.AppID, a.Nonce, a.Boot, *a.Signals), a.SigSignals) {
			t.Errorf("%q: a verifier of v1's signals no longer accepts the statement", alg)
		}
		plain, err := s.AttestWith(app, "n2", alg, ui.AttestSignals{DeveloperMode: true, DevKey: testDevKey})
		if err != nil {
			t.Fatal(err)
		}
		if plain.Signals.DevKey != "" || plain.SigSignalsV2 != "" {
			t.Errorf("%q: not a development build, yet signals %+v, v2 signature %q", alg, plain.Signals, plain.SigSignalsV2)
		}
		for name, forge := range map[string]func() *ui.Attestation{
			"made a development build": func() *ui.Attestation {
				f := *plain
				signals(&f, func(x *ui.AttestSignals) { x.DevInstall, x.DevKey = true, testDevKey })
				return &f
			},
			"given a developer key": func() *ui.Attestation {
				f := *plain
				signals(&f, func(x *ui.AttestSignals) { x.DevKey = testDevKey })
				return &f
			},
			"given another statement's v2 signature": func() *ui.Attestation {
				f := *plain
				signals(&f, func(x *ui.AttestSignals) { x.DevInstall, x.DevKey = true, testDevKey })
				f.SigSignalsV2 = a.SigSignalsV2
				return &f
			},
			"the development build taken off": func() *ui.Attestation {
				f := *a
				signals(&f, func(x *ui.AttestSignals) { x.DevInstall = false })
				return &f
			},
			"another developer key": func() *ui.Attestation {
				f := *a
				signals(&f, func(x *ui.AttestSignals) { x.DevKey = "b3RoZXIga2V5" })
				return &f
			},
			"the developer key taken off": func() *ui.Attestation {
				f := *a
				signals(&f, func(x *ui.AttestSignals) { x.DevKey = "" })
				return &f
			},
			"the v2 signature taken off": func() *ui.Attestation {
				f := *a
				f.SigSignalsV2 = ""
				return &f
			},
		} {
			f := forge()
			if VerifyAttestation(root, f, app, f.Nonce) == nil {
				t.Errorf("%q: a statement %s verified", alg, name)
			}
		}
		moved := *plain
		moved.Signals, moved.SigSignals, moved.SigSignalsV2 = a.Signals, a.SigSignals, a.SigSignalsV2
		if VerifyAttestation(root, &moved, app, "n2") == nil {
			t.Errorf("%q: a development build's signals moved onto another statement verified", alg)
		}
	}
}

// PayRefusal: only a device verdict pays, and under developer mode only a
// development build of one of the developer's own keys.
func TestPayRefusal(t *testing.T) {
	s, dir := open(t)
	root, _ := LoadRootPub(RootPubPath(dir))
	const app = "com.example.bank"
	n := 0
	judge := func(env *ui.AttestSignals) Verdict {
		t.Helper()
		n++
		nonce := string(rune('a' + n))
		a, err := s.Attest(app, nonce, "")
		if env != nil {
			a, err = s.AttestWith(app, nonce, "", *env)
		}
		if err != nil {
			t.Fatal(err)
		}
		return Judge(root, a, app, nonce)
	}
	forged, _ := s.AttestWith(app, "forged", "", ui.AttestSignals{DeveloperMode: true})
	forged.Signals.DevInstall, forged.Signals.DevKey = true, testDevKey
	for _, tc := range []struct {
		name    string
		v       Verdict
		devKeys []string
		want    string
	}{
		{name: "developer mode off", v: judge(&ui.AttestSignals{}), want: ""},
		{name: "developer mode off, a development build", v: judge(&ui.AttestSignals{DevInstall: true, DevKey: testDevKey}), want: ""},
		{name: "developer mode", v: judge(&ui.AttestSignals{DeveloperMode: true}), devKeys: []string{testDevKey}, want: ReasonDeveloperMode},
		{name: "USB debugging", v: judge(&ui.AttestSignals{DeveloperMode: true, USBDebugging: true}), want: ReasonDeveloperMode},
		{name: "the developer's own build", v: judge(&ui.AttestSignals{DeveloperMode: true, USBDebugging: true, DevInstall: true, DevKey: testDevKey}),
			devKeys: []string{"b3RoZXIga2V5", testDevKey}, want: ""},
		{name: "a development build of another key", v: judge(&ui.AttestSignals{DeveloperMode: true, DevInstall: true, DevKey: testDevKey}),
			devKeys: []string{"b3RoZXIga2V5"}, want: ReasonDeveloperMode},
		{name: "a development build, no keys allowed", v: judge(&ui.AttestSignals{DeveloperMode: true, DevInstall: true, DevKey: testDevKey}), want: ReasonDeveloperMode},
		{name: "a development build without a key (kario run)", v: judge(&ui.AttestSignals{DeveloperMode: true, DevInstall: true}),
			devKeys: []string{""}, want: ReasonDeveloperMode},
		{name: "a store build made a development build", v: Judge(root, forged, app, "forged"), devKeys: []string{testDevKey}, want: string(IntegrityNone)},
		{name: "no signals (an older system, or taken off)", v: judge(nil), want: ReasonNoSignals},
		{name: "nothing judged", v: Verdict{}, want: string(IntegrityNone)},
		{name: "a basic verdict without a reason", v: Verdict{Integrity: IntegrityBasic}, want: string(IntegrityNone)},
		{name: "locked again", v: Verdict{Integrity: IntegrityBasic, Reasons: []string{ReasonEverUnlocked}}, want: ""},
		{name: "locked again, developer mode", v: Verdict{Integrity: IntegrityBasic, Reasons: []string{ReasonEverUnlocked}, DeveloperMode: true},
			want: ReasonDeveloperMode},
		{name: "locked again, the developer's own build", v: Verdict{Integrity: IntegrityBasic, Reasons: []string{ReasonEverUnlocked},
			DeveloperMode: true, DevInstall: true, DevKey: testDevKey}, devKeys: []string{testDevKey}, want: ""},
		{name: "locked again with the owner's key", v: Verdict{Integrity: IntegrityBasic, Reasons: []string{ReasonSelfSigned, ReasonEverUnlocked}},
			want: ReasonSelfSigned},
		{name: "ever unlocked, no longer a basic verdict", v: Verdict{Integrity: IntegrityNone, Reasons: []string{ReasonEverUnlocked}},
			want: string(IntegrityNone)},
	} {
		if got := PayRefusal(tc.v, tc.devKeys...); got != tc.want {
			t.Errorf("%s: %+v: refusal %q, want %q", tc.name, tc.v, got, tc.want)
		}
	}
	if err := s.SetUnlocked(true); err != nil {
		t.Fatal(err)
	}
	if got := PayRefusal(judge(&ui.AttestSignals{})); got != ReasonUnlocked {
		t.Errorf("unlocked: refusal %q", got)
	}
	if err := s.SetUnlocked(false); err != nil {
		t.Fatal(err)
	}
	v := judge(&ui.AttestSignals{})
	if got := PayRefusal(v); got != "" || v.Integrity != IntegrityBasic || !slices.Equal(v.Reasons, []string{ReasonEverUnlocked}) {
		t.Errorf("locked again: %+v, refusal %q", v, got)
	}
	if got := PayRefusal(judge(&ui.AttestSignals{DeveloperMode: true})); got != ReasonDeveloperMode {
		t.Errorf("locked again, developer mode: refusal %q", got)
	}
}
