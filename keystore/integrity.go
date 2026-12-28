package keystore

import (
	"slices"

	"github.com/kario-os/kario/ui"
)

// Integrity is a relying party's label for an attestation, after Play
// Integrity's device recognition verdicts (22-developer-api.md §4.1).
type Integrity string

const (
	// IntegrityDevice: the chain reaches the root, the statement and its
	// risk signals are intact, the device booted verified (green, or a
	// simulated boot state) and was never unlocked since the factory.
	IntegrityDevice Integrity = "device"
	// IntegrityBasic: the chain and the statement hold, but the device is
	// unlocked now or was before, booted with the owner's key or not
	// verified, or its system sends no risk signals.
	IntegrityBasic Integrity = "basic"
	// IntegrityNone: the attestation does not verify.
	IntegrityNone Integrity = "none"
)

// Why a verdict is below IntegrityDevice (Verdict.Reasons); IntegrityNone
// gives VerifyAttestation's error instead.
const (
	ReasonUnlocked     = "unlocked"
	ReasonEverUnlocked = "ever_unlocked"
	ReasonNoSignals    = "no_signals"
	// ReasonSelfSigned: yellow, verified with the owner's key.
	ReasonSelfSigned = "self_signed"
	// ReasonNotVerified: red, or a boot state this package does not know.
	ReasonNotVerified = "not_verified"
)

// Verdict is Judge's answer. Developer mode, USB debugging and a
// development build lower no label: they are the backend's policy
// (PayRefusal), as Play Integrity leaves them to the app.
type Verdict struct {
	Integrity     Integrity `json:"integrity"`
	Reasons       []string  `json:"reasons,omitempty"`
	DeveloperMode bool      `json:"developer_mode"`
	USBDebugging  bool      `json:"usb_debugging"`
	DevInstall    bool      `json:"dev_install,omitempty"`
	DevKey        string    `json:"dev_key,omitempty"`
	Level         int       `json:"level,omitempty"`
	// Security is where the device certificate says the device key lives
	// (ui.Security*), never the attestation's own security, which no
	// signature covers.
	Security string `json:"security,omitempty"`
}

// Judge verifies a and labels it.
func Judge(roots *Roots, a *ui.Attestation, wantApp, wantNonce string) Verdict {
	if a == nil {
		return Verdict{Integrity: IntegrityNone, Reasons: []string{"no attestation"}}
	}
	security, err := verifyAttestation(roots, a, wantApp, wantNonce)
	if err != nil {
		return Verdict{Integrity: IntegrityNone, Reasons: []string{err.Error()}}
	}
	v := Verdict{Integrity: IntegrityDevice, Security: security}
	boot, _ := ParseBoot(a.Boot)
	switch boot {
	case BootGreen, BootState:
	case BootUnlocked:
		v.Reasons = append(v.Reasons, ReasonUnlocked)
	case BootYellow:
		v.Reasons = append(v.Reasons, ReasonSelfSigned)
	default:
		v.Reasons = append(v.Reasons, ReasonNotVerified)
	}
	if s := a.Signals; s == nil {
		v.Reasons = append(v.Reasons, ReasonNoSignals)
	} else {
		if s.EverUnlocked && boot != BootUnlocked {
			v.Reasons = append(v.Reasons, ReasonEverUnlocked)
		}
		v.DeveloperMode, v.USBDebugging, v.Level = s.DeveloperMode, s.USBDebugging, s.Level
		v.DevInstall, v.DevKey = s.DevInstall, s.DevKey
	}
	if len(v.Reasons) > 0 {
		v.Integrity = IntegrityBasic
	}
	return v
}

// ReasonDeveloperMode: PayRefusal's, developer mode is on and the app is
// not a development build of one of the developer's own keys.
const ReasonDeveloperMode = ui.SettingDeveloperMode

// PayRefusal is the payment policy of Kario's payment examples
// (22-developer-api.md §4.1): "" when v lets a payment go ahead, else why
// not: "none", a basic verdict's first reason, or ReasonDeveloperMode.
// Every basic verdict is refused but one whose only reason is
// ever_unlocked, a phone locked again; no_signals is refused too: a
// statement whose signals were taken off reads as one from an older
// system. Developer mode is let through only for a development build
// signed by one of devKeys, the app developer's own: the development
// store certifies any key for any app ID, so the build's ID alone proves
// nothing.
func PayRefusal(v Verdict, devKeys ...string) string {
	relocked := v.Integrity == IntegrityBasic && slices.Equal(v.Reasons, []string{ReasonEverUnlocked})
	switch {
	case relocked:
	case v.Integrity == IntegrityBasic && len(v.Reasons) > 0:
		return v.Reasons[0]
	case v.Integrity != IntegrityDevice:
		return string(IntegrityNone)
	}
	if v.DeveloperMode && !(v.DevInstall && v.DevKey != "" && slices.Contains(devKeys, v.DevKey)) {
		return ReasonDeveloperMode
	}
	return ""
}
