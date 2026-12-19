// Package account is the phone's side of signing in to the Kario account
// with a code (docs/19-core-apps.md §1.1): the account server sends a code
// to the account's email address, and the code back gets this phone a
// password of its own for CardDAV and CalDAV. That password is an app
// password the server mints for the device and names after it, which the
// account's page lists and revokes like the ones the user makes, and which
// the phone revokes itself when it signs out. The account's own requests
// (export, deletion, minor mode's page) take a session, never an app
// password: the phone holds no more than it syncs with.
//
// client.go is the phone's side of the HTTP API; Assert.Check is the
// server's check of an assertion's request; package accounttest is a
// server in memory for tests and the selftest.
package account

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/licence"
)

// A code is CodeLen digits, good for CodeTTL and CodeAttempts tries, once
// (the server's rules; the phone only shows them).
const (
	CodeLen      = 6
	CodeTTL      = 10 * time.Minute
	CodeAttempts = 5
)

// CodeSent answers a code's request: how it went ("email") and for how
// many seconds it holds.
type CodeSent struct {
	Sent      string `json:"sent"`
	ExpiresIn int    `json:"expires_in"`
}

// SignIn is a phone's sign-in with a code. Agree is the user's consent to
// the account's privacy terms, which a new account needs (a sign-in
// without it to an address with no account is refused, and the code holds
// for the next); Device names the phone on the account's page.
type SignIn struct {
	Email  string `json:"email"`
	Code   string `json:"code"`
	Agree  bool   `json:"agree,omitempty"`
	Device string `json:"device"`
}

// Device answers a sign-in: the app password the server made for the
// phone (ID and Name as the account's page lists it), shown this once,
// and what CardDAV and CalDAV sign in with: the user name (the account's
// identifier) and the server. NewAccount: the sign-in made the account.
type Device struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Created    string `json:"created"`
	Password   string `json:"password"`
	Username   string `json:"username"`
	Server     string `json:"server"`
	NewAccount bool   `json:"new_account,omitempty"`
}

// Assert asks, by the phone's password, for the account's assertion to a
// store (docs/07 §8): Audience the store's origin (licence.Origin),
// Device the phone's keystore ID, and Statement the phone's proof that it
// is that phone: the keystore's attestation for licence.StoreIdentity
// over an AssertNonce for Audience, in base64 as a store's
// licence.HeaderDevice carries one. A password alone gets no assertion.
type Assert struct {
	Audience  string `json:"audience"`
	Device    string `json:"device"`
	Statement string `json:"statement"`
}

const assertPrefix = "kario-assert-req/1:"

// AssertNonce is the nonce of the statement an Assert carries, made at t
// for the store audience: no store takes it for a statement of its own
// (licence.DeviceNonce, licence.RequestNonce), nor an account server for
// another store's assertion.
func AssertNonce(t time.Time, audience, random string) string {
	sum := sha256.Sum256([]byte(audience))
	return fmt.Sprintf("%s%d:%s:%s", assertPrefix, t.Unix(), random, hex.EncodeToString(sum[:16]))
}

// AssertTime is when the AssertNonce nonce for audience was made; an
// error for a nonce for another audience, a store's or none.
func AssertTime(nonce, audience string) (int64, error) {
	f := strings.Split(strings.TrimPrefix(nonce, assertPrefix), ":")
	if !strings.HasPrefix(nonce, assertPrefix) || len(f) != 3 || f[1] == "" || len(f[1]) > 32 {
		return 0, errors.New("not a statement for an assertion")
	}
	t, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil || t <= 0 || AssertNonce(time.Unix(t, 0), audience, f[1]) != nonce {
		return 0, errors.New("the statement is for another store")
	}
	return t, nil
}

// Check is the account server's check of the statement in a: the
// keystore's attestation for licence.StoreIdentity, verified against
// roots (nil for a server without the device certificate roots: by its
// own device key, as a store without them; keystore.VerifyStatement),
// over an AssertNonce for a.Audience made within licence.NonceWindow of
// now, by the phone a.Device names. It gives the nonce, which the server
// takes once.
func (a Assert) Check(roots *keystore.Roots, now time.Time) (string, error) {
	att, err := keystore.VerifyStatement(roots, a.Statement, licence.StoreIdentity)
	if errors.Is(err, keystore.ErrNoStatement) {
		return "", errors.New("the phone did not say which it is")
	}
	if err != nil {
		return "", fmt.Errorf("the phone's statement: %w", err)
	}
	at, err := AssertTime(att.Nonce, a.Audience)
	window := int64(licence.NonceWindow / time.Second)
	switch {
	case err != nil:
		return "", fmt.Errorf("the phone's statement: %w", err)
	case att.DeviceID != a.Device:
		return "", errors.New("the phone's statement is another phone's")
	case now.Unix()-at > window || at-now.Unix() > window:
		return "", errors.New("the phone's statement is stale: check its clock")
	}
	return att.Nonce, nil
}

// Assertion answers it: the kario-account-assert/1 record in base64 (what
// the store's X-Kario-Assertion takes) and for how many seconds it holds,
// which the phone counts by its own clock.
type Assertion struct {
	Assertion string `json:"assertion"`
	ExpiresIn int    `json:"expires_in"`
}

// Failure is the body of an answer that is not a success: what went
// wrong, for a refused code the tries it has left, and Consent when no
// account has the address yet.
type Failure struct {
	Error        string `json:"error"`
	AttemptsLeft *int   `json:"attempts_left,omitempty"`
	Consent      bool   `json:"consent,omitempty"`
}
