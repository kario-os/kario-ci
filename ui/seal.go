package ui

// Sealed storage for apps (keystore.seal, keystore.unseal;
// 22-developer-api.md §4.1): the system seals up to SealMax bytes for the
// app and a purpose of 1 to SealPurposeMax bytes; only that app, asking for
// the same purpose, gets them back, on this phone, until the app's keys are
// cleared (an uninstall, a factory reset, unlocking the device or locking
// it again). A mini-program's are its own, as its keys are.
const (
	SealMax        = 4 << 10
	SealPurposeMax = 128
)

// SealArgs: keystore.seal seals Data (base64) for Purpose.
type SealArgs struct {
	Purpose string `json:"purpose"`
	Data    string `json:"data"`
}

// SealRes is what keystore.seal made, for the app to keep.
type SealRes struct {
	Sealed string `json:"sealed"`
}

// UnsealArgs: keystore.unseal opens Sealed, sealed for Purpose.
type UnsealArgs struct {
	Purpose string `json:"purpose"`
	Sealed  string `json:"sealed"`
}

// UnsealRes is what was sealed, base64.
type UnsealRes struct {
	Data string `json:"data"`
}

// Why keystore.unseal refused: ErrSealGone, the app's key it was sealed
// under was cleared since, so what it sealed is lost for good;
// ErrSealInvalid, it was not sealed by this app for this purpose, or it
// was changed.
const (
	ErrSealGone    = "the key it was sealed under is gone"
	ErrSealInvalid = "not sealed by this app for this purpose, or changed"
)
