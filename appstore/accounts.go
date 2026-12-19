package appstore

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/kario-os/kario/keyset"
	"github.com/kario-os/kario/licence"
)

// Accounts says which Kario account a purchase's request comes from
// (docs/07 §8): AssertAccounts by the account service's signed assertion,
// HeaderAccounts (a simulator's) by what the request says.
type Accounts interface {
	Account(r *http.Request) (Account, error)
}

// Account is a request's account: Key what the store numbers it by, Name
// the account's name (what the phone's purchase statement says), Device
// the phone the account service vouched for it on ("" when no one
// vouched: the request's own phone counts).
type Account struct {
	Key    string
	Name   string
	Device string
}

var errNoAccount = errors.New("sign in to a Kario account")

// HeaderAccounts takes the account's name as the request says it
// (licence.HeaderAccount, percent-encoded): anyone may say any name, so
// only a simulated store (phone-storesrv --header-accounts) runs so.
type HeaderAccounts struct{}

func (HeaderAccounts) Account(r *http.Request) (Account, error) {
	name, err := url.PathUnescape(r.Header.Get(licence.HeaderAccount))
	if err != nil || name == "" || len(name) > 254 {
		return Account{}, errNoAccount
	}
	return Account{Key: name, Name: name}, nil
}

// AssertAccounts takes the account from the account service's assertion
// (licence.HeaderAssertion, the kario-account-assert/1 record in base64):
// signed by a key a root of Roots certified, for Audience (this store's
// origin, licence.Origin), current by Clock within licence.AssertSkew. It
// names the phone the account is signed in on, which the store holds the
// request to; that phone's statement with each request is what the store
// takes once only (Server.deviceOf, an order's nonce).
type AssertAccounts struct {
	// Roots are the account services' root keys by service name, asked
	// at each request (a directory read again: pkg.LoadRoots).
	Roots    func() map[string]keyset.Set
	Audience string
	// Clock is the time (default time.Now).
	Clock func() time.Time
}

func (a *AssertAccounts) Account(r *http.Request) (Account, error) {
	h := r.Header.Get(licence.HeaderAssertion)
	if h == "" {
		return Account{}, errNoAccount
	}
	raw, err := b64.DecodeString(h)
	if err != nil {
		return Account{}, errors.New("the account's assertion is not base64")
	}
	var roots map[string]keyset.Set
	if a.Roots != nil {
		roots = a.Roots()
	}
	as, err := licence.Verifier{Accounts: roots}.Assertion(raw)
	if err != nil {
		return Account{}, fmt.Errorf("the account's assertion: %w", err)
	}
	now := time.Now()
	if a.Clock != nil {
		now = a.Clock()
	}
	if as.Audience != a.Audience {
		return Account{}, fmt.Errorf("the account's assertion is for another store (%s)", as.Audience)
	}
	if err := as.Current(now); err != nil {
		return Account{}, err
	}
	return Account{Key: as.Service + "\x00" + as.Account, Name: as.Name, Device: as.Device}, nil
}
