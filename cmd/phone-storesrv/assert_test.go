package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/keyset"
	"github.com/kario-os/kario/licence"
)

// With the account service's root in --account-roots, its assertion for
// this store and phone gets the account's purchases, with each statement
// of the phone once; one for another store or expired gets nothing.
// --header-accounts, a simulator's, takes the name and says so at start.
func TestBuyerByAssertion(t *testing.T) {
	phone := newDevice()
	_, root, _ := ed25519.GenerateKey(rand.Reader)
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Now()
	cert, err := licence.CertifyAccount(root, "kario-account", key.Public().(ed25519.PublicKey), now.Add(-time.Hour), now.Add(80*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	roots := t.TempDir()
	if err := os.WriteFile(filepath.Join(roots, "kario-account.pub"), []byte(keyset.Set{root.Public().(ed25519.PublicKey)}.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	assert := func(audience string, issued time.Time) string {
		a := licence.Assertion{Account: "acct-alice", Name: "alice@kario.test", Device: phone.id, Audience: audience,
			Issued: issued.Unix(), Expires: issued.Add(licence.MaxAssertion).Unix(), Nonce: fmt.Sprintf("%016d", issued.UnixNano())}
		raw, err := (&licence.Signer{Key: key, Cert: cert}).Sign(licence.FormatAssertion, a, issued)
		if err != nil {
			t.Fatal(err)
		}
		return base64.StdEncoding.EncodeToString(raw)
	}
	base, _ := serve(t, "--account-roots", roots)
	origin, err := licence.Origin(base)
	if err != nil {
		t.Fatal(err)
	}
	h := map[string]string{licence.HeaderAssertion: assert(origin, now), licence.HeaderDevice: phone.attest()}
	if code := licences(t, base, h); code != 200 {
		t.Fatalf("a sync with the assertion: %d", code)
	}
	if code := licences(t, base, h); code != 403 {
		t.Fatalf("the same request again: %d", code)
	}
	for name, a := range map[string]string{"for another store": assert("https://store.example.com", now), "expired": assert(origin, now.Add(-12*time.Minute))} {
		if code := licences(t, base, map[string]string{licence.HeaderAssertion: a, licence.HeaderDevice: phone.attest()}); code != 401 {
			t.Errorf("an assertion %s: %d", name, code)
		}
	}

	base, logPath := serve(t, "--header-accounts")
	if code := licences(t, base, map[string]string{licence.HeaderAccount: "alice@kario.test", licence.HeaderDevice: phone.attest()}); code != 200 {
		t.Fatalf("a sync by the account's name on a store taking it: %d", code)
	}
	if logs, _ := os.ReadFile(logPath); !strings.Contains(string(logs), "WARNING: --header-accounts") {
		t.Errorf("no warning at start:\n%s", logs)
	}
}
