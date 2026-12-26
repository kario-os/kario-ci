package usbshare

import (
	"crypto/ed25519"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kario-os/kario/devctl"
)

// keyLib is a library a computer may offer its key to; the person holding
// the phone allows the keys in allow.
type keyLib struct {
	*memLib
	mu      sync.Mutex
	offered []string
	allow   map[string]bool
}

func (l *keyLib) OfferKey(line string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.offered = append(l.offered, line)
	if !l.allow[line] {
		return errors.New("the person holding the phone did not allow this computer")
	}
	return nil
}

func (l *keyLib) offers() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.offered)
}

func newKeyLib(t *testing.T) (*keyLib, devctl.Key, devctl.Key) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key, other := devctl.KeyOf(pub, "carlos@laptop"), devctl.KeyOf(make(ed25519.PublicKey, ed25519.PublicKeySize), "x@y")
	return &keyLib{memLib: &memLib{files: map[string]map[string][]byte{}}, allow: map[string]bool{key.Line(): true}}, key, other
}

// A computer on the cable offers its key without the sharing's password,
// which it has no way to know: POST only, one Ed25519 authorized_keys
// line, which is all that reaches the phone's question; the answer is the
// reply. A library that takes no keys has no such page, and nothing else
// opens without the password.
func TestAComputerOffersItsKey(t *testing.T) {
	lib, key, other := newKeyLib(t)
	s := New(lib, "12345678")
	if w := do(s, "POST", devctl.KeyPath, "", strings.NewReader("  "+key.Line()+"\r\n"), nil); w.Code != http.StatusOK || w.Body.String() != "allowed\n" {
		t.Fatalf("allowed: %d %q", w.Code, w.Body)
	}
	if w := do(s, "POST", devctl.KeyPath, "", strings.NewReader(other.Line()), nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "did not allow") {
		t.Fatalf("not allowed: %d %q", w.Code, w.Body)
	}
	for _, body := range []string{"", "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQ", `command="sh" ` + key.Line(), key.Line() + "\n" + other.Line(),
		key.Line() + strings.Repeat("x", 4096)} {
		if w := do(s, "POST", devctl.KeyPath, "", strings.NewReader(body), nil); w.Code != http.StatusBadRequest {
			t.Errorf("%.40q: %d %q", body, w.Code, w.Body)
		}
	}
	if w := do(s, "GET", devctl.KeyPath, "", nil, nil); w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "POST" {
		t.Fatalf("GET: %d %v", w.Code, w.Header())
	}
	if got := lib.offers(); !slices.Equal(got, []string{key.Line(), other.Line()}) {
		t.Fatalf("offered to the phone: %q", got)
	}
	if w := do(s, "GET", "/", "", nil, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("the folders without the password: %d", w.Code)
	}
	plain, _ := newServer()
	if w := do(plain, "POST", devctl.KeyPath, "", strings.NewReader(key.Line()), nil); w.Code != http.StatusNotFound {
		t.Fatalf("a library without keys: %d", w.Code)
	}
}

// Through the sandboxed helper the offer reaches the Shell's library and
// the answer comes back; the Shell parses the line again, so one the
// helper made up is refused there, and a library without keys takes none.
func TestAKeyOfferCrossesToTheShell(t *testing.T) {
	lib, key, other := newKeyLib(t)
	s := newSplit(t, lib)
	if w := do(s.srv, "POST", devctl.KeyPath, "", strings.NewReader(key.Line()), nil); w.Code != http.StatusOK {
		t.Fatalf("allowed: %d %q", w.Code, w.Body)
	}
	if w := do(s.srv, "POST", devctl.KeyPath, "", strings.NewReader(other.Line()), nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "did not allow") {
		t.Fatalf("not allowed: %d %q", w.Code, w.Body)
	}
	if err := s.remote.OfferKey(`command="sh" ` + key.Line()); err == nil {
		t.Fatal("the Shell took a line with options from the helper")
	}
	if got := lib.offers(); !slices.Equal(got, []string{key.Line(), other.Line()}) {
		t.Fatalf("offered to the phone: %q", got)
	}
	plain := newSplit(t, newDirLib(t))
	if err := plain.remote.OfferKey(key.Line()); err == nil || !strings.Contains(err.Error(), "takes no key") {
		t.Fatalf("a library without keys: %v", err)
	}
}
