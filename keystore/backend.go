package keystore

import (
	"errors"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/hal/fingerprint"
	"github.com/kario-os/kario/ui"
)

// Backend keeps the device's private keys and the device seed, and does
// every operation that needs one, and keeps the PINs' wrong tries and a
// monotonic counter, which the state dir's files going back must not take
// back, and makes and checks the AuthTokens: the store above it keeps the
// files and the rules, and never sees a private key or the tokens' key.
// The software backend (NewSoftware) keeps them in files under the state
// dir and in memory; a TEE's keeps them in its trusted application
// (31-lock-and-biometrics.md §12.7). No method returns a private key or a
// secret derived from one.
type Backend interface {
	// Level is where the app keys, the push keys, the sealing keys, the
	// PINs and the tokens' key are, and the fingerprints are matched:
	// ui.SecuritySoftware or ui.SecurityTEE.
	Level() string
	// DeviceLevel is where the device key of alg's chain is: the TEE
	// backend's TA may hold one chain's and not the other's.
	DeviceLevel(alg string) string
	// DeviceKey is the public half of the device key of an algorithm's
	// chain (Ed25519 "", or AlgSM2 or AlgP256: the point's bytes, P-256's
	// uncompressed), made when there is none (fresh). The device's ID is
	// DeviceIDFor the Ed25519 one.
	DeviceKey(alg string) (pub []byte, fresh bool, err error)
	// Attest signs st with the device key of alg's chain, under the
	// device's own ID; for ProvisionApp, ProvisionMsg naming its own
	// device keys: its P-256 one too (ProvisionMsgV1) where st asks for v1
	// and it has one.
	Attest(alg string, st Statement) (AttestSigs, error)
	// NewAppKey makes an app key of alg and certifies it with the device
	// key of the same chain, under the device's own ID.
	NewAppKey(alg string, c KeyCert) (AppKey, error)
	// SignApp signs msg with the app key of alg NewAppKey made for c (k:
	// its blob, public half and certificate as NewAppKey gave them): the
	// signature, base64. A key presented with another c than it was made
	// for signs nothing. A key that needs the user (keyAuth) signs only
	// with token, a token this backend made for the act it needs, at most
	// bioTokenFor old, for an operation (its challenge not 0), and takes
	// each challenge once: ErrBadToken otherwise.
	SignApp(alg string, k AppKey, c KeyCert, token string, msg []byte) (string, error)
	// RebindAppKey is k, an app key of alg this backend made for c, made
	// over for app in c's place (Store.Rename): the same private key,
	// which never leaves the backend, and public half, the device key's
	// certificate of it for app, and its blob as the backend keeps it for
	// app (a TA's binds what the key is for). A key not made for c is
	// ErrForeignKey, as SignApp refuses it.
	RebindAppKey(alg string, k AppKey, c KeyCert, app string) (AppKey, error)
	// PushKey is the public half (base64) of the X25519 push key kept at
	// path, made on first use.
	PushKey(path string) (string, error)
	// RotatePush keeps the push key at cur as prev and makes a new one at
	// cur, whose public half it returns.
	RotatePush(cur, prev string) (string, error)
	// OpenPush opens push data (push.Seal) sealed to the key at cur, or to
	// the one at prev.
	OpenPush(cur, prev, sealed string) ([]byte, error)
	// Seal seals plain under k with AES-256-GCM, ad bound in: a random
	// nonce and the ciphertext. Open is what Seal sealed under k with ad.
	Seal(k Derived, plain, ad []byte) ([]byte, error)
	Open(k Derived, sealed, ad []byte) ([]byte, error)
	// KeyID tells k's secret from another without showing it: 8 bytes.
	KeyID(k Derived) []byte
	// EnrollPIN hashes pin under k with a new salt and iter rounds, and
	// forgets the wrong tries of k's PIN (its label names which PIN).
	EnrollPIN(k Derived, pin string, iter int) (PINRecord, error)
	// CheckPIN checks pin against rec, k's PIN, unless the wait after its
	// last wrong try is on: the try counts as a wrong one, kept, before
	// the check, as Gatekeeper counts it (the power cut while the PIN is
	// checked does not take it back), and a right PIN clears the count.
	// The answer is PINResult's, a right PIN's with a token for challenge
	// and rec.User of pinAuth's type (none for the parental PIN); ""
	// (the store's for a PIN not of its form) is wrong unchecked. The
	// waits are pinDelay's, started again when the backend starts (in
	// Kario's TA, which the TEE backend has check the PINs: when the phone
	// starts).
	CheckPIN(k Derived, pin string, rec PINRecord, challenge uint64) (PINResult, error)
	// PINTries is the wrong tries in a row of k's PIN and the wait left
	// (PINResult's Failures and WaitMS).
	PINTries(k Derived) PINResult
	// Match has match (the sensor's matcher) compare sample with the
	// templates of fingers, sealed under k, and for the finger it is makes
	// a token of the match (AuthFingerprint, the finger's ID, challenge
	// and user): the finger's ID and the token, 0 and "" for none. A TEE
	// reads the finger from the sensor itself and keeps the templates
	// (31-lock-and-biometrics.md §12.7).
	Match(k Derived, match func(fingerprint.Template, fingerprint.Sample) bool, sample fingerprint.Sample, fingers []SealedFinger, challenge, user uint64) (uint64, string, error)
	// CheckToken is what a token this backend made says, and how old it
	// is; ErrBadToken for any other.
	CheckToken(token string) (AuthToken, time.Duration, error)
	// Counter is the value of the monotonic counter name, one more first
	// when inc: it never goes back, in a TEE not even with the state dir.
	Counter(name string, inc bool) (uint64, error)
	// NewDataKey makes a data class's master key (43-phone-partitions.md
	// §11.4), 64 random bytes, and wraps it under k, and under pin unless
	// it is "".
	NewDataKey(k Derived, pin string) (DataKey, error)
	// AddDataKey unwraps key under k and pin and adds it to the kernel
	// (kern, the file system of mnt): the one way a master key leaves the
	// backend. ErrDataKeyPIN where it does not unwrap: pin is not the one
	// key is wrapped under ("" for a key wrapped under none), or what it
	// is wrapped under is gone.
	AddDataKey(k Derived, key DataKey, pin string, kern datacrypt.Kernel, mnt string) error
	// RewrapDataKey is key's master key, unwrapped under k and old,
	// wrapped under k and pin; ErrDataKeyPIN as AddDataKey's.
	RewrapDataKey(k Derived, key DataKey, old, pin string) (DataKey, error)
	// RetireDataKeys has every wrap of k's master key but keep, the one
	// its class's file holds, never unwrap again, whatever the disk still
	// holds of them: the ones RewrapDataKey replaced, and any a power cut
	// or a failed PIN change left (the software backend zeroes each one's
	// secdiscardable in place, then removes it).
	RetireDataKeys(k Derived, keep DataKey) error
}

// DataKey is a data class's master key as the backend wrapped it: Blob,
// only the backend opens it, base64; ID, the identifier fscrypt names it
// by; PIN, wrapped under a PIN.
type DataKey struct {
	Blob string               `json:"blob"`
	ID   datacrypt.Identifier `json:"id"`
	PIN  bool                 `json:"pin,omitempty"`
}

// ErrForeignKey: an app key is not one the backend made for what it is
// presented as (SignApp, RebindAppKey), or its blob does not hold a key.
var ErrForeignKey = errors.New("not a key this device made for it")

// ErrDataKeyPIN: a data key does not unwrap under the PIN given.
var ErrDataKeyPIN = errors.New("the data key does not unwrap (another PIN, or what it is wrapped under is gone)")

// Statement is what an attestation states (AttestMsg, ProvisionMsg for
// ProvisionApp: ProvisionMsgV1 where ProvisionV1 is set and the backend
// has a P-256 device key) and, unless Signals is nil, the risk signals
// signed beside it (AttestSignalsMsg, and AttestSignalsMsgV2 when they
// carry one of v2's).
type Statement struct {
	App, Nonce, Boot string
	ProvisionV1      bool
	Signals          *ui.AttestSignals
}

// AttestSigs are an attestation's signatures, base64: ui.Attestation's
// Sig, SigSignals and SigSignalsV2, and the boot state they state: the
// statement's in the software backend, a TEE's own in its.
type AttestSigs struct{ Sig, SigSignals, SigSignalsV2, Boot string }

// KeyCert is what an app key's certificate names besides the device and
// the key: AppKeyCertMsgAlg's, or AppKeyCertMsgBio's with Bio.
type KeyCert struct {
	App, Alias string
	UserAuth   bool
	Bio        bool
}

// AppKey is an app key NewAppKey made: Blob, its private half as only the
// backend can use it (the software backend's is the key itself, base64,
// as an app key's file has always held it), its public half and the
// device key's certificate of it, base64.
type AppKey struct{ Blob, Pub, Cert string }

// Derived names a secret the backend derives from the device key: Label's
// with the data salt (DataSaltPath; nil on a store made before there was
// one), and with a Context the secret that one derives over it (an app's
// sealing key over its identity and random value).
type Derived struct {
	Label   string
	Salt    []byte
	Context []byte
}

// PINRecord is a PIN as its file keeps it: the salt and the hash, hex, the
// rounds, and the secure user ID its tokens carry (the lock-screen PIN's).
// Default: the payment PIN is the factory default (DefaultPIN), no hash;
// Legacy: the payment PIN's form before the rounds, one SHA-256 over the
// salt and the PIN.
type PINRecord struct {
	Salt, Hash      string
	Iter            int
	User            uint64
	Default, Legacy bool
}

// SealedFinger is an enrolled finger as Match takes it: the ID its token
// names, and its template as Seal sealed it.
type SealedFinger struct {
	ID       uint64
	Template []byte
}
