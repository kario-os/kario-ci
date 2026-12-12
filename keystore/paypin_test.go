package keystore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The payment PIN's behaviour that phones already had a file for. These
// tests use only what the store had before paypin.go, so they also run on
// the old code (where they fail).

// A phone's pin.json from before (one salted SHA-256): its PIN still pays,
// and the first right try rewrites the file in the slow form, so a copy of
// the file no longer gives the PIN away to a million SHA-256s.
func TestPayPINOldFileRewrittenSlow(t *testing.T) {
	dir := t.TempDir()
	salt := []byte("0123456789abcdef")
	sum := sha256.Sum256(append(append([]byte{}, salt...), "246813"...))
	old, _ := json.Marshal(map[string]any{"salt": hex.EncodeToString(salt), "hash": hex.EncodeToString(sum[:]), "failures": 0})
	if err := os.MkdirAll(filepath.Join(dir, "keystore"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "keystore", "pin.json")
	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatal(err)
	}
	ls := openLock(t, dir)
	if _, _, err := ls.Confirm("com.phone.wallet", "pay", "", "p", "x", DefaultPIN); err == nil {
		t.Fatal("the factory default paid on a phone whose PIN was changed")
	}
	if _, _, err := ls.Confirm("com.phone.wallet", "pay", "", "p", "x", "246813"); err != nil {
		t.Fatalf("the PIN of the old file: %v", err)
	}
	var f struct {
		Salt, Hash string
		Iter       int
	}
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	s, _ := hex.DecodeString(f.Salt)
	again := sha256.Sum256(append(append([]byte{}, s...), "246813"...))
	if f.Iter == 0 || f.Hash == hex.EncodeToString(again[:]) {
		t.Fatalf("pin.json still one SHA-256 of the PIN after a right try: %s", raw)
	}
	if _, _, err := ls.Confirm("com.phone.wallet", "pay", "", "p", "x", "246813"); err != nil {
		t.Fatalf("the PIN after the rewrite: %v", err)
	}
}

// Five wrong payment PINs ask for a wait, as the lock-screen PIN's do; once
// it is over the right PIN pays again. Before, the fifth locked payments
// for good: only erasing the phone brought them back.
func TestPayPINWaitEnds(t *testing.T) {
	ls := openLock(t, "")
	for i := 1; i <= 5; i++ {
		if _, _, err := ls.Confirm("com.phone.wallet", "pay", "", "p", "x", "000000"); err == nil {
			t.Fatalf("wrong PIN %d paid", i)
		}
	}
	if _, _, err := ls.Confirm("com.phone.wallet", "pay", "", "p", "x", DefaultPIN); err == nil {
		t.Fatal("the right PIN paid during the wait")
	}
	ls.pass(pinDelay(5))
	if _, _, err := ls.Confirm("com.phone.wallet", "pay", "", "p", "x", DefaultPIN); err != nil {
		t.Fatalf("the payment PIN stayed locked after the wait: %v", err)
	}
}
