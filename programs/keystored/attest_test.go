package keystored

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// attest.get's risk signals are in the statement only when the Shell sends
// them (the factory station's request has none); whether the device was
// ever unlocked and the level are the keystore's own, whatever is sent.
func TestAttestSignals(t *testing.T) {
	dir := t.TempDir()
	ks, err := keystore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := handler(ks, nil)
	attest := func(params map[string]any) *ui.Attestation {
		t.Helper()
		params["app"], params["nonce"] = "com.example.bank", "n"
		raw, _ := json.Marshal(params)
		out, err := h(svc.KeyAttest, raw)
		if err != nil {
			t.Fatal(err)
		}
		return out.(*ui.Attestation)
	}
	a := attest(map[string]any{"signals": ui.AttestSignals{DeveloperMode: true, USBDebugging: true}})
	if want := (ui.AttestSignals{DeveloperMode: true, USBDebugging: true, Level: ui.PlatformLevel}); a.Signals == nil || *a.Signals != want {
		t.Fatalf("signals %+v, want %+v", a.Signals, want)
	}
	if a := attest(map[string]any{}); a.Signals != nil || a.SigSignals != "" {
		t.Fatalf("no signals asked, some given: %+v", a)
	}
	if err := ks.SetUnlocked(true); err != nil {
		t.Fatal(err)
	}
	if err := ks.SetUnlocked(false); err != nil {
		t.Fatal(err)
	}
	a = attest(map[string]any{"signals": map[string]any{"ever_unlocked": false, "level": 99}})
	if !a.Signals.EverUnlocked || a.Signals.Level != ui.PlatformLevel {
		t.Fatalf("the caller's word on the device's own signals was taken: %+v", a.Signals)
	}
	root, err := keystore.LoadRootPub(keystore.RootPubPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	const key = "ZGV2ZWxvcGVyIGtleQ=="
	a = attest(map[string]any{"signals": map[string]any{"developer_mode": true, "dev_install": true, "dev_key": key}})
	if !a.Signals.DevInstall || a.Signals.DevKey != key || a.SigSignalsV2 == "" || keystore.VerifyAttestation(root, a, "com.example.bank", "n") != nil {
		t.Fatalf("the Shell's development build: signals %+v, v2 signature %q", a.Signals, a.SigSignalsV2)
	}
	if a = attest(map[string]any{"signals": map[string]any{"dev_key": key}}); a.Signals.DevKey != "" || a.SigSignalsV2 != "" {
		t.Fatalf("a developer key without a development build was signed: %+v", a.Signals)
	}
}

// A station's attestation (keystore.ProvisionApp) signs ProvisionMsgV1,
// naming the device's P-256 key beside its other two: on every chain it
// passes for the CSR keystored answers, and on none for that CSR with the
// P-256 key left out, with risk signals asked for or not, so a station
// that relays the request cannot drop the key.
func TestProvisionAttestNamesP256Key(t *testing.T) {
	const nonce = "station-1:n"
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := handler(ks, nil)
	out, err := h(svc.KeyCSR, json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(out)
	var csr keystore.CSR
	if err := json.Unmarshal(raw, &csr); err != nil || csr.DevicePubP256 == "" {
		t.Fatalf("keystored's CSR %s: %v", raw, err)
	}
	dropped := csr
	dropped.DevicePubP256 = ""
	attest := func(params map[string]any) *ui.Attestation {
		t.Helper()
		params["app"], params["nonce"] = keystore.ProvisionApp, nonce
		raw, _ := json.Marshal(params)
		out, err := h(svc.KeyAttest, raw)
		if err != nil {
			t.Fatal(err)
		}
		return out.(*ui.Attestation)
	}
	for alg, check := range map[string]func(keystore.CSR, *ui.Attestation, string) error{
		"":               keystore.VerifyPossession,
		keystore.AlgSM2:  keystore.VerifyPossessionSM2,
		keystore.AlgP256: keystore.VerifyPossessionP256,
	} {
		a := attest(map[string]any{"alg": alg})
		if err := check(csr, a, nonce); err != nil {
			t.Errorf("%q: the station's attestation for keystored's CSR: %v", alg, err)
		}
		if alg != keystore.AlgP256 && check(dropped, a, nonce) == nil {
			t.Errorf("%q: the station's attestation passed for the CSR without its P-256 key", alg)
		}
	}
	a := attest(map[string]any{"signals": ui.AttestSignals{}})
	if keystore.VerifyPossession(csr, a, nonce) != nil || keystore.VerifyPossession(dropped, a, nonce) == nil {
		t.Errorf("with risk signals asked for, the station's attestation does not name the P-256 key: %+v", a)
	}
}

// keystored attests no nonce with a "|" (keystore.CheckAttest), for the
// Shell's apps as for the factory station: mini-program "o|x"'s statement
// of "n" would read as mini-program "o"'s of "x|n".
func TestAttestRefusesNonceWithBar(t *testing.T) {
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := handler(ks, nil)
	for _, params := range []map[string]any{
		{"app": "com.example.host/o", "nonce": "x|n", "signals": ui.AttestSignals{}},
		{"app": keystore.ProvisionApp, "nonce": "s|n"},
	} {
		raw, _ := json.Marshal(params)
		if _, err := h(svc.KeyAttest, raw); !errors.Is(err, keystore.ErrNonceBar) {
			t.Errorf("%v: %v", params, err)
		}
	}
	raw, _ := json.Marshal(map[string]any{"app": "com.example.host/o|x", "nonce": "n", "signals": ui.AttestSignals{}})
	if _, err := h(svc.KeyAttest, raw); err != nil {
		t.Fatalf("an origin with a bar: %v", err)
	}
}
