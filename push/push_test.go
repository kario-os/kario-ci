package push

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
)

func TestToken(t *testing.T) {
	key := []byte("gateway key")
	tok := Token(key, "dev-1", "com.example.pay")
	d, a, err := ParseToken(key, tok)
	if err != nil || d != "dev-1" || a != "com.example.pay" {
		t.Fatalf("parse: %q %q %v", d, a, err)
	}
	if _, _, err := ParseToken([]byte("other key"), tok); err == nil {
		t.Fatal("token accepted under another gateway key")
	}
	forged := Token([]byte("guess"), "dev-1", "com.example.chat")
	if _, _, err := ParseToken(key, forged); err == nil {
		t.Fatal("forged token accepted")
	}
	if _, _, err := ParseToken(key, "garbage"); err == nil {
		t.Fatal("garbage accepted")
	}
}

// Gen is optional both ways: a first install's message is written as before
// Gen, a phone-pushd before it reads a later install's (unknown fields are
// skipped), and an older gateway's message reads as the first install's.
func TestMessageGenIsOptional(t *testing.T) {
	first, _ := json.Marshal(Message{ID: "m1", App: "com.example.chat", Sent: 1, Expires: 2})
	if want := `{"id":"m1","app":"com.example.chat","sent":1,"expires":2}`; string(first) != want {
		t.Fatalf("first install's message %s, want %s", first, want)
	}
	later, _ := json.Marshal(Message{ID: "m2", App: "com.example.chat", Gen: 3, Title: "hi"})
	var before struct {
		ID    string `json:"id"`
		App   string `json:"app"`
		Title string `json:"title,omitempty"`
	}
	if err := json.Unmarshal(later, &before); err != nil || before.ID != "m2" || before.Title != "hi" {
		t.Fatalf("read as before Gen: %+v %v", before, err)
	}
	var m Message
	if err := json.Unmarshal(first, &m); err != nil || m.Gen != 0 {
		t.Fatalf("an older gateway's message: %+v %v", m, err)
	}
	if err := json.Unmarshal(later, &m); err != nil || m.Gen != 3 {
		t.Fatalf("round trip: %+v %v", m, err)
	}
}

func TestSealOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k", "app.key")
	k, err := KeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := KeyFile(path)
	if PublicKey(again) != PublicKey(k) {
		t.Fatal("app key not kept")
	}
	sealed, err := Seal(PublicKey(k), []byte(`{"text":"hello"}`))
	if err != nil || !IsSealed(sealed) {
		t.Fatalf("seal: %v", err)
	}
	if strings.Contains(sealed, "hello") {
		t.Fatal("plaintext visible in sealed data")
	}
	plain, err := Open(k, sealed)
	if err != nil || string(plain) != `{"text":"hello"}` {
		t.Fatalf("open: %q %v", plain, err)
	}
	other, _ := KeyFile(filepath.Join(t.TempDir(), "other.key"))
	if _, err := Open(other, sealed); err == nil {
		t.Fatal("another app's key opened the data")
	}
	raw := []byte(sealed)
	raw[len(raw)-2] ^= 1
	if _, err := Open(k, string(raw)); err == nil {
		t.Fatal("tampered data opened")
	}
}

// A push key cut short by a power cut, a full disk or a killed writer reads
// from its copy, or is still the old one; with both torn a new key is made
// and the torn files set aside; one that cannot be read stays.
func TestPushKeyAfterACut(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "push", "app.key")
	k, err := KeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := PublicKey(k)
	sealed, _ := Seal(want, []byte("before the cut"))
	same := func(what string) {
		t.Helper()
		got, err := KeyFile(path)
		if err != nil || PublicKey(got) != want {
			t.Fatalf("%s: %v", what, err)
		}
		if plain, err := Open(got, sealed); err != nil || string(plain) != "before the cut" {
			t.Fatalf("%s: open: %q %v", what, plain, err)
		}
	}
	raw, _ := os.ReadFile(path)
	if err := os.WriteFile(path, raw[:len(raw)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	same("torn")
	if again, _ := os.ReadFile(path); !bytes.Equal(again, raw) {
		t.Fatal("the torn key was not written again from its copy")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	same("missing beside its copy")
	leftover := filepath.Join(dir, "push", ".app.key.123.tmp")
	if err := os.WriteFile(leftover, raw[:7], 0o600); err != nil {
		t.Fatal(err)
	}
	same("a killed writer's temporary file beside it")
	statefiletest.FailPast(t, 16, func() {
		if _, err := NewKeyFile(path); err == nil {
			t.Error("a new key written past a full disk")
		}
	})
	same("a new key cut short by a full disk")
	if _, err := NewKeyFile(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(leftover); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the killed writer's temporary file is still there: %v", err)
	}

	for _, p := range []string{path, path + statefile.Bak} {
		if err := os.WriteFile(p, raw[:5], 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fresh, err := KeyFile(path)
	if err != nil {
		t.Fatalf("both torn: %v", err)
	}
	if _, err := Open(fresh, sealed); err == nil {
		t.Fatal("both torn: the new key opens what was sealed to the old")
	}
	for _, p := range []string{path + ".damaged", path + statefile.Bak + ".damaged"} {
		if got, _ := os.ReadFile(p); !bytes.Equal(got, raw[:5]) {
			t.Fatalf("%s: %q, not the torn key set aside", p, got)
		}
	}
	if again, err := KeyFile(path); err != nil || PublicKey(again) != PublicKey(fresh) {
		t.Fatalf("the new key not kept: %v", err)
	}

	other := filepath.Join(dir, "other.key")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := KeyFile(other); err == nil {
		t.Fatal("a key that cannot be read replaced")
	}
	if _, err := os.Stat(other + ".damaged"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a key that cannot be read set aside: %v", err)
	}
}

func TestTokenGenerations(t *testing.T) {
	key := []byte("k")
	if _, _, gen, err := ParseTokenGen(key, Token(key, "d", "a")); err != nil || gen != 0 {
		t.Fatalf("first install: gen %d %v", gen, err)
	}
	tok := TokenAt(key, "d", "a", 2)
	if d, a, gen, err := ParseTokenGen(key, tok); err != nil || d != "d" || a != "a" || gen != 2 {
		t.Fatalf("gen 2: %s %s %d %v", d, a, gen, err)
	}
	if tok == Token(key, "d", "a") {
		t.Fatal("generations share a token")
	}
}
