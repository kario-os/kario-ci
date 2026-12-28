package keystore

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// Apps' sealed storage (keystore.seal, 22-developer-api.md §4.1): an app
// hands the keystore up to ui.SealMax bytes and a purpose and keeps what
// comes back; only it, for the same purpose, opens that again, on this
// phone, until its keys are cleared. The AES-256-GCM key is the backend's,
// derived from the device key and the data salt (Derived), the app's
// identity and a random value kept with the app's other keys
// (sealKeyName): a derivation alone could not be cleared, and deleting
// that value, as Forget, setUnlocked and a factory reset do with the app's
// directory, clears the key. The system's own secrets are apart
// (secret.go): unlocking keeps them.

var (
	ErrSealGone    = errors.New(ui.ErrSealGone)
	ErrSealInvalid = errors.New(ui.ErrSealInvalid)
)

const (
	appSealedPrefix = "k1."
	sealKeyName     = "seal.key"
	sealRandLen     = 32
	// A sealed value is its owner's tag, the key's ID, GCM's nonce and the
	// ciphertext with GCM's tag. The owner's tag tells a value of another
	// identity (or a changed one) from the owner's under a key no longer
	// here: another random value, device key or data salt.
	sealOwnerLen = 8
	sealKIDLen   = 8
	sealHead     = sealOwnerLen + sealKIDLen
	gcmNonceLen  = 12
	gcmTagLen    = 16
	sealedMax    = sealHead + gcmNonceLen + ui.SealMax + gcmTagLen
)

// sealOwner is the same on every phone: a value restored on another phone,
// or kept over a factory reset, is its owner's with the key gone.
func sealOwner(app string) []byte {
	sum := sha256.Sum256([]byte("kario-app-seal-owner\x00" + app))
	return sum[:sealOwnerLen]
}

func sealAD(app, purpose string) []byte {
	return []byte("kario-app-seal/1\x00" + app + "\x00" + purpose)
}

// sealKey names the identity's key in the backend, the random value made
// first when create; ErrSealGone when there is none. Call with s.mu held.
func (s *Store) sealKey(app string, create bool) (Derived, error) {
	dir, err := s.keyDir(app)
	if err != nil {
		return Derived{}, err
	}
	path := filepath.Join(dir, sealKeyName)
	var r []byte
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		if r, err = b64.DecodeString(string(trim(raw))); err != nil || len(r) != sealRandLen {
			r = nil
		}
	case !errors.Is(err, fs.ErrNotExist):
		return Derived{}, err
	}
	if r == nil {
		if !create {
			return Derived{}, ErrSealGone
		}
		r = make([]byte, sealRandLen)
		if _, err := rand.Read(r); err != nil {
			return Derived{}, err
		}
		if err := statefile.Write(path, []byte(b64.EncodeToString(r)+"\n"), 0o600); err != nil {
			return Derived{}, err
		}
	}
	k := s.derived("kario-app-seal")
	k.Context = append(append([]byte(app), 0), r...)
	return k, nil
}

// CheckSeal is the rule for a purpose and n bytes to seal, kept by Seal
// and Unseal (n 0) and by a host that checks its mini-program's call
// before asking.
func CheckSeal(purpose string, n int) error {
	if purpose == "" || len(purpose) > ui.SealPurposeMax {
		return fmt.Errorf("purpose: 1 to %d bytes", ui.SealPurposeMax)
	}
	if n > ui.SealMax {
		return fmt.Errorf("data: at most %d bytes", ui.SealMax)
	}
	return nil
}

// Seal seals data for the app (an identity, as Sign's: "app/origin" for a
// mini-program) and purpose: "k1." and base64url.
func (s *Store) Seal(app, purpose string, data []byte) (string, error) {
	if err := CheckSeal(purpose, len(data)); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k, err := s.sealKey(app, true)
	if err != nil {
		return "", err
	}
	body, err := s.be.Seal(k, data, sealAD(app, purpose))
	if err != nil {
		return "", err
	}
	out := make([]byte, 0, sealHead+len(body))
	out = append(append(append(out, sealOwner(app)...), s.be.KeyID(k)...), body...)
	return appSealedPrefix + b64url.EncodeToString(out), nil
}

// Unseal is what Seal sealed for the same app and purpose: ErrSealGone
// once the app's key it was sealed under was cleared, ErrSealInvalid when
// it was not sealed for them or was changed.
func (s *Store) Unseal(app, purpose, sealed string) ([]byte, error) {
	if err := CheckSeal(purpose, 0); err != nil {
		return nil, err
	}
	if _, err := s.keyDir(app); err != nil {
		return nil, err
	}
	rest, ok := strings.CutPrefix(sealed, appSealedPrefix)
	if !ok || len(rest) > b64url.EncodedLen(sealedMax) {
		return nil, ErrSealInvalid
	}
	raw, err := b64url.DecodeString(rest)
	if err != nil || len(raw) < sealHead+gcmNonceLen+gcmTagLen || !hmac.Equal(raw[:sealOwnerLen], sealOwner(app)) {
		return nil, ErrSealInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k, err := s.sealKey(app, false)
	if err != nil {
		return nil, err
	}
	if !hmac.Equal(raw[sealOwnerLen:sealHead], s.be.KeyID(k)) {
		return nil, ErrSealGone
	}
	data, err := s.be.Open(k, raw[sealHead:], sealAD(app, purpose))
	if err != nil {
		return nil, ErrSealInvalid
	}
	return data, nil
}
