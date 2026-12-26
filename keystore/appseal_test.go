package keystore

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

func mustSeal(t *testing.T, s *Store, app, purpose string, data []byte) string {
	t.Helper()
	sealed, err := s.Seal(app, purpose, data)
	if err != nil {
		t.Fatalf("seal %s %s: %v", app, purpose, err)
	}
	return sealed
}

func wantUnseal(t *testing.T, s *Store, what, app, purpose, sealed string, want error) {
	t.Helper()
	got, err := s.Unseal(app, purpose, sealed)
	if !errors.Is(err, want) || got != nil {
		t.Errorf("%s: %q %v, want %v", what, got, err, want)
	}
}

// What an app sealed opens for it and the same purpose alone, after a
// restart too; another app, a mini-program it hosts, another purpose or a
// changed byte get nothing.
func TestAppSealRoundTrip(t *testing.T) {
	s, dir := open(t)
	const app = "com.example.chat"
	secret := []byte("token-abcdefgh")
	sealed := mustSeal(t, s, app, "token", secret)
	if !strings.HasPrefix(sealed, "k1.") || strings.Contains(sealed, "abcdefgh") {
		t.Fatalf("sealed %q", sealed)
	}
	if again := mustSeal(t, s, app, "token", secret); again == sealed {
		t.Error("the same data sealed twice reads the same")
	}
	if got, err := s.Unseal(app, "token", sealed); err != nil || !bytes.Equal(got, secret) {
		t.Fatalf("unseal: %q %v", got, err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := reopened.Unseal(app, "token", sealed); err != nil || !bytes.Equal(got, secret) {
		t.Fatalf("after a restart: %q %v", got, err)
	}
	if got, err := s.Unseal(app, "flag", mustSeal(t, s, app, "flag", nil)); err != nil || len(got) != 0 {
		t.Errorf("nothing sealed: %q %v", got, err)
	}

	mustSeal(t, s, "com.example.other", "token", []byte("its own"))
	mini := mustSeal(t, s, app+"/shop.example", "token", []byte("the mini-program's"))
	wantUnseal(t, s, "another app", "com.example.other", "token", sealed, ErrSealInvalid)
	wantUnseal(t, s, "a mini-program of the app", app+"/shop.example", "token", sealed, ErrSealInvalid)
	wantUnseal(t, s, "the host of the mini-program", app, "token", mini, ErrSealInvalid)
	wantUnseal(t, s, "another mini-program", app+"/other.example", "token", mini, ErrSealInvalid)
	wantUnseal(t, s, "another purpose", app, "token2", sealed, ErrSealInvalid)
	if got, err := s.Unseal(app+"/shop.example", "token", mini); err != nil || string(got) != "the mini-program's" {
		t.Errorf("the mini-program's own: %q %v", got, err)
	}

	raw, _ := b64url.DecodeString(strings.TrimPrefix(sealed, "k1."))
	for i := range raw {
		changed := bytes.Clone(raw)
		changed[i] ^= 0x01
		got, err := s.Unseal(app, "token", "k1."+b64url.EncodeToString(changed))
		inKID := i >= sealOwnerLen && i < sealHead
		if got != nil || !errors.Is(err, ErrSealInvalid) && !(inKID && errors.Is(err, ErrSealGone)) {
			t.Fatalf("byte %d changed: %q %v", i, got, err)
		}
	}
	system, err := s.SealSecret("token", secret)
	if err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"no prefix":          strings.TrimPrefix(sealed, "k1."),
		"a system secret":    system,
		"cut short":          sealed[:len(sealed)-8],
		"just the head":      "k1." + b64url.EncodeToString(raw[:sealHead]),
		"not base64":         "k1.!!!!",
		"empty":              "",
		"longer than sealed": "k1." + strings.Repeat("A", b64url.EncodedLen(sealedMax)+4),
	} {
		wantUnseal(t, s, name, app, "token", bad, ErrSealInvalid)
	}
}

func TestAppSealLimits(t *testing.T) {
	s, _ := open(t)
	const app = "com.example.a"
	full := bytes.Repeat([]byte{0xa5}, ui.SealMax)
	long := strings.Repeat("p", ui.SealPurposeMax)
	if got, err := s.Unseal(app, long, mustSeal(t, s, app, long, full)); err != nil || !bytes.Equal(got, full) {
		t.Fatalf("%d bytes for a %d-byte purpose: %d bytes, %v", ui.SealMax, ui.SealPurposeMax, len(got), err)
	}
	sealed := mustSeal(t, s, app, "p", nil)
	for name, try := range map[string]func() error{
		"too much data":      func() error { _, err := s.Seal(app, "p", make([]byte, ui.SealMax+1)); return err },
		"no purpose":         func() error { _, err := s.Seal(app, "", []byte("x")); return err },
		"long purpose":       func() error { _, err := s.Seal(app, long+"p", []byte("x")); return err },
		"bad app":            func() error { _, err := s.Seal("../x", "p", []byte("x")); return err },
		"bad origin":         func() error { _, err := s.Seal(app+"/", "p", []byte("x")); return err },
		"unseal, no purpose": func() error { _, err := s.Unseal(app, "", sealed); return err },
		"unseal, bad app":    func() error { _, err := s.Unseal("../x", "p", sealed); return err },
	} {
		if err := try(); err == nil || errors.Is(err, ErrSealGone) || errors.Is(err, ErrSealInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Whatever clears an app's keys clears its sealing key: after an
// uninstall (Forget), unlocking the device, locking it again or a factory
// reset, what it sealed before fails with ErrSealGone, distinct from a
// value that was never its own; it seals anew under a new key. The
// system's own secrets stay.
func TestAppSealGoneWithTheAppsKeys(t *testing.T) {
	s, dir := open(t)
	const app, other = "com.example.chat", "com.example.other"
	gone := func(what, id, sealed string) {
		t.Helper()
		got, err := s.Unseal(id, "token", sealed)
		if !errors.Is(err, ErrSealGone) || err.Error() != ui.ErrSealGone || got != nil {
			t.Fatalf("%s: %q %v, want %q", what, got, err, ui.ErrSealGone)
		}
	}
	opens := func(what, id, sealed, want string) {
		t.Helper()
		if got, err := s.Unseal(id, "token", sealed); err != nil || string(got) != want {
			t.Fatalf("%s: %q %v", what, got, err)
		}
	}
	system, err := s.SealSecret("carddav:a1", []byte("app password"))
	if err != nil {
		t.Fatal(err)
	}

	before := mustSeal(t, s, app, "token", []byte("one"))
	mini := mustSeal(t, s, app+"/shop.example", "token", []byte("mini"))
	kept := mustSeal(t, s, other, "token", []byte("other"))
	if err := s.Forget(app); err != nil {
		t.Fatal(err)
	}
	gone("after an uninstall", app, before)
	gone("a mini-program, after its host's uninstall", app+"/shop.example", mini)
	opens("another app, after an uninstall", other, kept, "other")
	again := mustSeal(t, s, app, "token", []byte("two"))
	gone("before the uninstall, sealed anew since", app, before)
	opens("sealed after the uninstall", app, again, "two")

	if err := s.SetUnlocked(true); err != nil {
		t.Fatal(err)
	}
	gone("after unlocking the device", app, again)
	gone("another app, after unlocking the device", other, kept)
	unlocked := mustSeal(t, s, app, "token", []byte("three"))
	opens("sealed while unlocked", app, unlocked, "three")
	if err := s.SetUnlocked(false); err != nil {
		t.Fatal(err)
	}
	gone("after locking the device again", app, unlocked)

	locked := mustSeal(t, s, app, "token", []byte("four"))
	keyFile := filepath.Join(dir, "keystore", "apps", app, sealKeyName)
	keyRaw, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, keyRaw[:len(keyRaw)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	gone("a torn key file", app, locked)
	if err := os.WriteFile(keyFile, keyRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	opens("the key file mended", app, locked, "four")

	wipeKeeping(t, dir)
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	gone("after a factory reset", app, locked)
	if err := os.MkdirAll(filepath.Dir(keyFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, keyRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	gone("after a factory reset, the old key file put back", app, locked)
	opens("sealed after a factory reset", app, mustSeal(t, s, app, "token", []byte("five")), "five")
	if _, err := s.OpenSecret("carddav:a1", system); err == nil {
		t.Fatal("a system secret sealed before the reset opened after it")
	}
}

// Unlocking the device clears apps' sealing keys but not the system's own
// sealed secrets (SealSecret), which the system keeps over it.
func TestAppSealApartFromSystemSecrets(t *testing.T) {
	s, _ := open(t)
	system, err := s.SealSecret("carddav:a1", []byte("app password"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetUnlocked(true); err != nil {
		t.Fatal(err)
	}
	if got, err := s.OpenSecret("carddav:a1", system); err != nil || string(got) != "app password" {
		t.Fatalf("system secret after unlocking: %q %v", got, err)
	}
	if _, err := s.Unseal("com.example.a", "carddav:a1", system); !errors.Is(err, ErrSealInvalid) {
		t.Errorf("a system secret unsealed as an app's: %v", err)
	}
}

// Another phone, or this one before the device key changed, holds no key
// for the app: its values read as gone, not as someone else's.
func TestAppSealOnAnotherPhone(t *testing.T) {
	a, _ := open(t)
	b, _ := open(t)
	const app = "com.example.chat"
	sealed := mustSeal(t, a, app, "token", []byte("x"))
	wantUnseal(t, b, "no key yet", app, "token", sealed, ErrSealGone)
	mustSeal(t, b, app, "token", []byte("y"))
	wantUnseal(t, b, "its own key", app, "token", sealed, ErrSealGone)
	wantUnseal(t, b, "another app", "com.example.other", "token", sealed, ErrSealInvalid)
}
