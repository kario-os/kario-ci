package pkg

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestIdentityNumbers(t *testing.T) {
	// GB 11643's example, and a credit code built for these tests.
	for _, ok := range []string{"11010519491231002X", "11010519491231002x"} {
		if !ValidResidentID(ok) {
			t.Errorf("%s refused", ok)
		}
	}
	for _, bad := range []string{"110105194912310021", "1101051949123100", "1101051949123100AX"} {
		if ValidResidentID(bad) {
			t.Errorf("%s accepted", bad)
		}
	}
	if !ValidCreditCode("91110108MA01ABCD2H") || !ValidCreditCode("91310000MA1FL0000N") {
		t.Error("valid credit code refused")
	}
	for _, bad := range []string{"91110108MA01ABCD2J", "91110108MA01ABCDIH", "91110108MA01ABCD2"} {
		if ValidCreditCode(bad) {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestRevocations(t *testing.T) {
	state := t.TempDir()
	store, err := DevStore(filepath.Join(state, "store"), filepath.Join(state, "trust"))
	must(t, err)
	roots := LoadRoots(filepath.Join(state, "trust"))
	signed, err := store.SignRevocations(Revocations{Issued: 7, Revoked: []Revoked{{App: "com.example.notes", Reason: "Collects data unlawfully", At: 7}}})
	must(t, err)
	raw, _ := json.Marshal(signed)
	r, err := VerifyRevocations(raw, roots)
	if err != nil || len(r.Revoked) != 1 || r.Revoked[0].App != "com.example.notes" {
		t.Fatalf("verify: %v %+v", err, r)
	}
	if strings.Contains(string(raw), "restored") {
		t.Fatalf("a list with nothing withdrawn: %s", raw)
	}
	forged := signed
	forged.Revoked = nil
	raw, _ = json.Marshal(forged)
	if _, err := VerifyRevocations(raw, roots); err == nil {
		t.Fatal("an emptied list verified")
	}

	// The takedown withdrawn: off Revoked, onto Restored, which a signature
	// of its own covers with the whole list.
	back, err := store.SignRevocations(Revocations{Issued: 8, Revoked: []Revoked{},
		Restored: []Restored{{App: "com.example.notes", Reason: "Appeal upheld", At: 8, Revoked: 7}}})
	must(t, err)
	raw, _ = json.Marshal(back)
	if r, err := VerifyRevocations(raw, roots); err != nil || len(r.Revoked) != 0 || len(r.Restored) != 1 || r.Restored[0] != back.Restored[0] {
		t.Fatalf("withdrawn: %v %+v", err, r)
	}
	for name, c := range map[string]struct {
		change func(*Revocations)
		ok     bool
	}{
		"reason changed":       {func(r *Revocations) { r.Restored[0].Reason = "Never mind" }, false},
		"its signature gone":   {func(r *Revocations) { r.RestoredSig = "" }, false},
		"onto the takedown":    {func(r *Revocations) { r.Issued, r.Revoked, r.Sig = 7, signed.Revoked, signed.Sig }, false},
		"another app restored": {func(r *Revocations) { r.Restored = append(r.Restored, Restored{App: "com.example.bad", At: 8}) }, false},
		"stripped":             {func(r *Revocations) { r.Restored, r.RestoredSig = nil, "" }, true},
	} {
		r := back
		r.Restored = slices.Clone(back.Restored)
		c.change(&r)
		raw, _ := json.Marshal(r)
		if _, err := VerifyRevocations(raw, roots); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}

	other, err := DevStore(filepath.Join(state, "other"), filepath.Join(state, "trust2"))
	must(t, err)
	theirs, err := other.SignRevocations(Revocations{Issued: 9})
	must(t, err)
	raw, _ = json.Marshal(theirs)
	if _, err := VerifyRevocations(raw, roots); err == nil {
		t.Fatal("a list from an untrusted store verified")
	}
}

// Retired licence keys go on the list under a signature of their own over
// the whole list; Sig and RestoredSig are what they were without them, so
// a system from before them verifies the list as before.
func TestRevocationsRetiredKeys(t *testing.T) {
	state := t.TempDir()
	store, err := DevStore(filepath.Join(state, "store"), filepath.Join(state, "trust"))
	must(t, err)
	roots := LoadRoots(filepath.Join(state, "trust"))
	base := Revocations{Issued: 9, Revoked: []Revoked{{App: "com.example.notes", Reason: "Malware", At: 7}},
		Restored: []Restored{{App: "com.example.chat", Reason: "Appeal upheld", At: 9, Revoked: 8}}}
	without, err := store.SignRevocations(base)
	must(t, err)
	with := base
	with.Keys = []RetiredKey{{Key: "0123456789abcdef", At: 1_800_000_000, Reason: "Leaked"}}
	signed, err := store.SignRevocations(with)
	must(t, err)
	raw, _ := json.Marshal(signed)
	r, err := VerifyRevocations(raw, roots)
	if err != nil || len(r.Keys) != 1 || r.Keys[0] != with.Keys[0] {
		t.Fatalf("verify: %v %+v", err, r)
	}
	if signed.Sig != without.Sig || signed.RestoredSig != without.RestoredSig || signed.KeysSig == "" {
		t.Errorf("the older signatures changed with the keys: %+v", signed)
	}
	for name, c := range map[string]struct {
		change func(*Revocations)
		ok     bool
	}{
		"time changed":       {func(r *Revocations) { r.Keys[0].At++ }, false},
		"another key":        {func(r *Revocations) { r.Keys = append(r.Keys, RetiredKey{Key: "fedcba9876543210", At: 1}) }, false},
		"its signature gone": {func(r *Revocations) { r.KeysSig = "" }, false},
		"takedown changed":   {func(r *Revocations) { r.Revoked[0].Reason = "Spam" }, false},
		"stripped":           {func(r *Revocations) { r.Keys, r.KeysSig = nil, "" }, true},
	} {
		r := signed
		r.Keys, r.Revoked = slices.Clone(signed.Keys), slices.Clone(signed.Revoked)
		c.change(&r)
		raw, _ := json.Marshal(r)
		if _, err := VerifyRevocations(raw, roots); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	bad := with
	bad.Keys = []RetiredKey{{Key: "not a key ID", At: 1}}
	badSigned, err := store.SignRevocations(bad)
	must(t, err)
	raw, _ = json.Marshal(badSigned)
	if _, err := VerifyRevocations(raw, roots); err == nil {
		t.Error("a badly named key verified")
	}
}
