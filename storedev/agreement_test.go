package storedev

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/appstore"
	"github.com/kario-os/kario/pkg"
)

// The client against the store backend's own code (appstore): a store
// without an agreement, or an older one, says so and takes no acceptance;
// with one, a developer reads it and accepts it later (once, however often
// they send it) or while registering, signed as the store checks. An
// acceptance of what was read before the store put another version in
// force is refused, saying which is in force, and registers nobody; a
// refusal of something else stays as the store said it.
func TestAgreementAtStore(t *testing.T) {
	root, err := pkg.DevStore(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := appstore.New(t.TempDir(), root, "staff-token")
	ts := httptest.NewServer(srv.Routes())
	defer ts.Close()
	as := func(name string) *Client {
		_, key, _ := ed25519.GenerateKey(nil)
		return &Client{Store: ts.URL, Dev: Developer{Name: name, Key: key}}
	}
	alice, bob, carol := as("Alice"), as("Bob"), as("Carol")
	version := func(v string) appstore.Agreement {
		sum := sha256.Sum256([]byte("The developer agreement, version " + v))
		return appstore.Agreement{ID: "kario-store", Version: v, SHA256: hex.EncodeToString(sum[:]), URL: "https://store.example/agreement/" + v}
	}
	v1, v2 := version("1"), version("2")

	older := httptest.NewServer(http.NotFoundHandler())
	defer older.Close()
	if _, err := (&Client{Store: older.URL}).Agreement(); !errors.Is(err, ErrNoAgreement) {
		t.Fatalf("an older store: %v", err)
	}
	if _, err := alice.Agreement(); !errors.Is(err, ErrNoAgreement) {
		t.Fatalf("a store without an agreement: %v", err)
	}
	if _, err := bob.Register("company", "91310000MA1FL0000N", &Agreement{ID: v1.ID, Version: v1.Version, SHA256: v1.SHA256}); !errors.Is(err, ErrNoAgreement) {
		t.Fatalf("registering accepting one there: %v", err)
	}
	r, err := alice.Register("company", "91110108MA01ABCD2H", nil)
	if err != nil || r.Status != "pending" || r.Cert != nil || len(r.Agreements) != 0 {
		t.Fatalf("Alice registers: %+v %v", r, err)
	}

	if err := srv.SetAgreement(&v1, 72*time.Hour); err != nil {
		t.Fatal(err)
	}
	a, err := alice.Agreement()
	if err != nil || a.ID != v1.ID || a.Version != v1.Version || a.SHA256 != v1.SHA256 || a.URL != v1.URL || !strings.HasPrefix(a.Due, "20") {
		t.Fatalf("the agreement in force: %+v %v", a, err)
	}
	if a.AcceptedAt(r.Agreements) != "" {
		t.Fatalf("accepted before: %+v", r)
	}
	at, err := alice.Accept(a)
	if err != nil || !strings.HasPrefix(at, "20") {
		t.Fatalf("Alice accepts: %q %v", at, err)
	}
	if again, err := alice.Accept(a); err != nil || again != at {
		t.Fatalf("Alice accepts again: %q %v, the store has %q", again, err, at)
	}
	if r, err := bob.Register("company", "91310000MA1FL0000N", &a); err != nil || r.Status != "pending" || a.AcceptedAt(r.Agreements) == "" {
		t.Fatalf("Bob registers accepting it: %+v %v", r, err)
	}
	if _, err := as("Alice").Register("company", "91110108MA01ABCD2H", &a); err == nil || err.Error() != "store: this developer name is registered with another key" {
		t.Fatalf("Alice's name with another key: %v", err)
	}

	if err := srv.SetAgreement(&v2, 72*time.Hour); err != nil {
		t.Fatal(err)
	}
	refused := "store: the developer agreement in force is kario-store version 2 (https://store.example/agreement/2, SHA-256 " + v2.SHA256 +
		"); not kario-store version 1 with SHA-256 " + v1.SHA256 + ", which it gave before: the agreement changed since, the store took nothing"
	if _, err := alice.Accept(a); err == nil || !strings.HasPrefix(err.Error(), refused) {
		t.Fatalf("accepting version 1 once version 2 is in force: %v", err)
	}
	if _, err := carol.Register("company", "91110108MA01ABCD2H", &a); err == nil || !strings.HasPrefix(err.Error(), refused) {
		t.Fatalf("registering accepting version 1 once version 2 is in force: %v", err)
	}
	b, err := carol.Agreement()
	if err != nil || b.Version != "2" {
		t.Fatalf("the agreement in force: %+v %v", b, err)
	}
	if _, err := carol.Accept(b); err == nil || !strings.Contains(err.Error(), "no such developer") {
		t.Fatalf("Carol was registered: %v", err)
	}
}
