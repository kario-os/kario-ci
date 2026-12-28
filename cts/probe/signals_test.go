package main

import (
	"strings"
	"testing"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/ui"
)

// attestShell answers attest.get as a Shell would, by attest.
type attestShell func(args ui.AttestArgs) (*ui.Attestation, error)

func (f attestShell) Call(_ string, args, out any) error {
	a, err := f(args.(ui.AttestArgs))
	if err == nil {
		*out.(*ui.Attestation) = *a
	}
	return err
}

// A certified device's attestation carries the risk signals, signed, on
// every chain; a system that sends none, edits them, says another level
// or calls the probe a development build fails.
func TestSignalsCheck(t *testing.T) {
	const id = "com.phone.ctsprobe"
	dir := t.TempDir()
	ks, err := keystore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	root, err := keystore.LoadRootPub(keystore.RootPubPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	with := func(env ui.AttestSignals, edit func(*ui.Attestation)) attestShell {
		return func(args ui.AttestArgs) (*ui.Attestation, error) {
			a, err := ks.AttestWith(id, args.Nonce, args.Alg, env)
			if err == nil && edit != nil {
				edit(a)
			}
			return a, err
		}
	}
	for _, tc := range []struct {
		name  string
		shell attestShell
		level int
		want  string
	}{
		{name: "the signals", shell: with(ui.AttestSignals{}, nil)},
		{name: "developer mode", shell: with(ui.AttestSignals{DeveloperMode: true, USBDebugging: true}, nil)},
		{name: "no signals", shell: func(args ui.AttestArgs) (*ui.Attestation, error) { return ks.Attest(id, args.Nonce, args.Alg) },
			want: tr.T("%s: the attestation carries no risk signals", "ed25519")},
		{name: "none on the SM2 chain", shell: func(args ui.AttestArgs) (*ui.Attestation, error) {
			if args.Alg == keystore.AlgSM2 {
				return ks.Attest(id, args.Nonce, args.Alg)
			}
			return ks.AttestWith(id, args.Nonce, args.Alg, ui.AttestSignals{})
		}, want: tr.T("%s: the attestation carries no risk signals", "sm2")},
		{name: "none on the P-256 chain", shell: func(args ui.AttestArgs) (*ui.Attestation, error) {
			if args.Alg == keystore.AlgP256 {
				return ks.Attest(id, args.Nonce, args.Alg)
			}
			return ks.AttestWith(id, args.Nonce, args.Alg, ui.AttestSignals{})
		}, want: tr.T("%s: the attestation carries no risk signals", "p256")},
		{name: "edited", shell: with(ui.AttestSignals{DeveloperMode: true}, func(a *ui.Attestation) { a.Signals.DeveloperMode = false }),
			want: tr.T("%s: the attestation does not verify: %s", "ed25519", "attestation risk signals signature invalid")},
		{name: "another level", shell: with(ui.AttestSignals{}, nil), level: ui.PlatformLevel + 1,
			want: tr.T("%s: the risk signals say platform level %d, the system is %d", "ed25519", ui.PlatformLevel, ui.PlatformLevel+1)},
		{name: "the probe a development build", shell: with(ui.AttestSignals{DevInstall: true, DevKey: "a2V5"}, nil),
			want: tr.T("%s: the risk signals call an app that came with the system a development build", "ed25519")},
	} {
		level := ui.PlatformLevel
		if tc.level != 0 {
			level = tc.level
		}
		err := signalsCheck(tc.shell, root, id, level)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}
