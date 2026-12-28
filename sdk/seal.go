package sdk

import (
	"encoding/base64"

	"github.com/kario-os/kario/ui"
)

// Seal has the keystore seal data (at most ui.SealMax bytes) for this app
// and purpose (1 to ui.SealPurposeMax bytes) under a key of the app's that
// never leaves it (22-developer-api.md §4.1): keep what comes back where
// the app likes, and Unseal it when needed. A token or a database key kept
// this way is no use copied off the phone. It blocks, as Call does.
func (a *App) Seal(purpose string, data []byte) (string, error) {
	return a.SealAs("", purpose, data)
}

// SealAs is Seal for content the app hosts (a mini-program): what it
// seals is its own, apart from the app's.
func (a *App) SealAs(origin, purpose string, data []byte) (string, error) {
	var res ui.SealRes
	err := a.CallAs(origin, ui.CapKeySeal, ui.SealArgs{Purpose: purpose, Data: base64.StdEncoding.EncodeToString(data)}, &res)
	return res.Sealed, err
}

// Unseal is what Seal sealed for this app and the same purpose. Once the
// app's keys were cleared (an uninstall, a factory reset, the device
// unlocked or locked again) it is lost for good, SealGone(err): the app
// starts that over, as after a new install.
func (a *App) Unseal(purpose, sealed string) ([]byte, error) {
	return a.UnsealAs("", purpose, sealed)
}

// UnsealAs is Unseal for content the app hosts.
func (a *App) UnsealAs(origin, purpose, sealed string) ([]byte, error) {
	var res ui.UnsealRes
	if err := a.CallAs(origin, ui.CapKeyUnseal, ui.UnsealArgs{Purpose: purpose, Sealed: sealed}, &res); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(res.Data)
}

// SealGone: Unseal failed because the key it was sealed under was cleared,
// not because what it was given was not this app's for the purpose.
func SealGone(err error) bool { return Reason(err) == ui.ErrSealGone }
