package keystore

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
)

// AuthToken is an authenticator's word that the user just proved who they
// are, as Android's HardwareAuthToken: the backend's PIN check and
// fingerprint match make one (Backend.CheckPIN, Backend.Match), the
// operations that need the user (enrolling a finger, signing with a key
// that needs the user) take it. It carries a MAC under a key the backend
// makes at each start, so only the backend can make or check one and none
// outlives a restart; the store and the shell only pass them on.
type AuthToken struct {
	Challenge uint64
	// User is the secure user ID, made when the PIN is first set.
	User uint64
	// AuthID names the authenticator: 0 for a PIN, a finger's ID.
	AuthID uint64
	Type   uint32
	// Time is milliseconds on the backend's clock since it made its key.
	Time uint64
}

// Authenticator types, numbered as Android's HardwareAuthenticatorType
// but AuthPayPIN: Android has one PIN, and here a lock-screen PIN's token
// must not stand for the payment PIN.
const (
	AuthPIN         uint32 = 1
	AuthFingerprint uint32 = 2
	AuthPayPIN      uint32 = 4
)

const tokenLen = 1 + 8 + 8 + 8 + 4 + 8

var ErrBadToken = errors.New("bad_token")

// pinAuth is the authenticator type of a right PIN's token, by the label
// of the PIN's secret; the parental PIN makes none.
var pinAuth = map[string]uint32{lockPIN: AuthPIN, paymentPIN: AuthPayPIN}

// keyAuth is the authenticator a key certified for c signs only with a
// token of: a finger for a fingerprint-bound key, the payment PIN for
// another that needs the user (Confirm's), none (0) for the rest.
func keyAuth(c KeyCert) uint32 {
	switch {
	case c.Bio:
		return AuthFingerprint
	case c.UserAuth:
		return AuthPayPIN
	}
	return 0
}

func (t AuthToken) bytes() []byte {
	b := make([]byte, 0, tokenLen+sha256.Size)
	b = append(b, 0)
	b = binary.BigEndian.AppendUint64(b, t.Challenge)
	b = binary.BigEndian.AppendUint64(b, t.User)
	b = binary.BigEndian.AppendUint64(b, t.AuthID)
	b = binary.BigEndian.AppendUint32(b, t.Type)
	return binary.BigEndian.AppendUint64(b, t.Time)
}

// readToken is what a token says, the bytes its MAC covers and the MAC,
// unchecked.
func readToken(raw string) (t AuthToken, body, mac []byte, err error) {
	b, err := b64.DecodeString(raw)
	if err != nil || len(b) != tokenLen+sha256.Size || b[0] != 0 {
		return AuthToken{}, nil, nil, ErrBadToken
	}
	t = AuthToken{
		Challenge: binary.BigEndian.Uint64(b[1:]),
		User:      binary.BigEndian.Uint64(b[9:]),
		AuthID:    binary.BigEndian.Uint64(b[17:]),
		Type:      binary.BigEndian.Uint32(b[25:]),
		Time:      binary.BigEndian.Uint64(b[29:]),
	}
	return t, b[:tokenLen], b[tokenLen:], nil
}

// random64 is a random challenge or ID, never 0 (which means none).
func random64() uint64 {
	for {
		var b [8]byte
		_, _ = rand.Read(b[:])
		if v := binary.BigEndian.Uint64(b[:]); v != 0 {
			return v
		}
	}
}
