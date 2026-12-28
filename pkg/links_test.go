package pkg

import (
	"archive/tar"
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// linkSetup is setup with its store at hand: an app directory, its
// developer, the store and the roots that trust it.
func linkSetup(t *testing.T) (string, *Store, Developer, Roots) {
	t.Helper()
	state := t.TempDir()
	store, err := DevStore(filepath.Join(state, "store"), filepath.Join(state, "trust"))
	must(t, err)
	dev, err := DevDeveloper(filepath.Join(state, "dev"), "example", store)
	must(t, err)
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"id": "com.example.pay", "version": "1.0", "exec": "pay"}`), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "pay"), []byte("#!/bin/sh\n"), 0o755))
	return dir, store, dev, LoadRoots(filepath.Join(state, "trust"))
}

// installed opens raw against roots and unpacks it, as the installer does.
func installed(t *testing.T, raw []byte, roots Roots) string {
	t.Helper()
	p, err := Open(raw, roots)
	must(t, err)
	dir := filepath.Join(t.TempDir(), "app")
	must(t, p.Extract(dir))
	must(t, VerifyDir(dir, roots))
	return dir
}

// The store's grant of link domains rides in the package after the
// developer signed it: the package still verifies (on a system that knows
// nothing of grants too, which checks what the developer signed), and the
// phone reads the domains back offline, against its store roots.
func TestLinkGrant(t *testing.T) {
	dir, store, dev, roots := linkSetup(t)
	raw, err := Build(dir, dev)
	must(t, err)
	if got := LinkDomains(installed(t, raw, roots), roots); got != nil {
		t.Fatalf("a package without a grant opens the links of %v", got)
	}
	l, err := store.GrantLinks("com.example.pay", dev.Cert, []string{"pay.example.com", "example.com"})
	must(t, err)
	granted, err := AddLinks(raw, l)
	must(t, err)
	inst := installed(t, granted, roots)
	if got := LinkDomains(inst, roots); !slices.Equal(got, []string{"pay.example.com", "example.com"}) {
		t.Fatalf("granted domains %v", got)
	}
	sigRaw, err := os.ReadFile(filepath.Join(inst, SigPath))
	must(t, err)
	var old struct {
		Format    string  `json:"format"`
		App       string  `json:"app"`
		Version   string  `json:"version"`
		Files     []File  `json:"files"`
		Developer DevCert `json:"developer"`
		Sig       string  `json:"sig"`
	}
	must(t, json.Unmarshal(sigRaw, &old))
	devSig, err := b64.DecodeString(old.Sig)
	must(t, err)
	devPub, err := b64.DecodeString(old.Developer.Pub)
	must(t, err)
	old.Sig, old.Developer.Key = "", ""
	oldRaw, _ := json.Marshal(old)
	if !ed25519.Verify(devPub, append([]byte(Format+"\n"), oldRaw...), devSig) {
		t.Fatal("a system from before grants finds the developer's signature broken")
	}
	if LinkDomains(inst, Roots{}) != nil {
		t.Fatal("domains granted by a store the phone does not trust")
	}
	dropped, err := DropLinks(granted)
	must(t, err)
	if got := LinkDomains(installed(t, dropped, roots), roots); got != nil {
		t.Fatalf("a package whose grant was dropped opens the links of %v", got)
	}
	if !bytes.Equal(dropped, raw) {
		t.Fatal("the package without its grant is not the one its developer built (a symbol file names that one's digest)")
	}
	if same, err := DropLinks(raw); err != nil || !bytes.Equal(same, raw) {
		t.Fatalf("a package without a grant changed when none was dropped (%v)", err)
	}
}

// A grant counts only as the store made it: for this app, this developer's
// key, these domains, by the store that certified the developer.
func TestLinkGrantRefused(t *testing.T) {
	dir, store, dev, _ := linkSetup(t)
	raw, err := Build(dir, dev)
	must(t, err)
	other, err := DevStore(filepath.Join(t.TempDir(), "store"), filepath.Join(t.TempDir(), "trust"))
	must(t, err)
	other.Name = "other"
	both := Roots{store.Name: store.Keys(), other.Name: other.Keys()}
	otherDev, err := DevDeveloper(t.TempDir(), "someone", store)
	must(t, err)
	grant := func(app string, cert DevCert, s *Store) Links {
		t.Helper()
		l, err := s.GrantLinks(app, cert, []string{"pay.example.com"})
		must(t, err)
		return l
	}
	good := grant("com.example.pay", dev.Cert, store)
	edited := good
	edited.Domains = []string{"bank.example.com"}
	moved := good
	moved.Store = "other"
	foreign := grant("com.example.pay", dev.Cert, store)
	foreign.Sig = grant("com.example.shop", dev.Cert, store).Sig
	for name, l := range map[string]Links{
		"another domain":        edited,
		"another app's":         foreign,
		"another developer's":   grant("com.example.pay", otherDev.Cert, store),
		"named for a store":     moved,
		"without its signature": {Domains: good.Domains, Store: good.Store},
	} {
		granted, err := AddLinks(raw, l)
		must(t, err)
		if got := LinkDomains(installed(t, granted, both), both); got != nil {
			t.Errorf("%s grant: domains %v", name, got)
		}
	}
	otherCert := dev.Cert
	otherCert.Store = "other"
	if _, err := other.GrantLinks("com.example.pay", otherCert, []string{"pay.example.com"}); err != nil {
		t.Fatalf("a store's grant for its own developer: %v", err)
	}
	if _, err := other.GrantLinks("com.example.pay", dev.Cert, []string{"pay.example.com"}); err == nil {
		t.Error("a store granted domains to another store's developer")
	}
	for _, bad := range [][]string{nil, {"Pay.example.com"}, {"pay.example.com."}, {"localhost"}, {"10.0.0.1"}, {"*.example.com"}, {"-a.example.com"}} {
		if _, err := store.GrantLinks("com.example.pay", dev.Cert, bad); err == nil {
			t.Errorf("granted %q", bad)
		}
	}
	if _, err := AddLinks(rewrite(t, raw, func(h *tar.Header, body []byte) []byte {
		if h.Name == SigPath {
			return nil
		}
		return body
	}), good); err == nil {
		t.Error("a grant added to a package without a signature")
	}
}

func TestValidDomain(t *testing.T) {
	for d, want := range map[string]bool{
		"example.com": true, "pay.example.com": true, "a-b.example.cn": true, "xn--fiqs8s.cn": true,
		"": false, "example": false, "Example.com": false, "example.com.": false, ".example.com": false,
		"exa_mple.com": false, "-x.example.com": false, "x-.example.com": false, "1.2.3.4": false, "example.com:443": false,
	} {
		if got := ValidDomain(d); got != want {
			t.Errorf("ValidDomain(%q) = %v", d, got)
		}
	}
}
