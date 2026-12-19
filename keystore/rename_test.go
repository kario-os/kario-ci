package keystore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// oldPage is a web page's identity of before 2026-12-18, the Shell's
// Simplified Chinese "Web page maps.example", newPage the same page's of
// today.
const (
	webHost = "com.test.web"
	oldPage = webHost + "/\u7f51\u9875 maps.example"
	newPage = webHost + "/https:maps.example"
)

// Every key of an origin moves to the other: under its new identity each
// signs with the public key it had, its proof the device's for that
// identity; the host's keys and another origin's are untouched, and the
// old identity has nothing left.
func TestRenameMovesAnOriginsKeys(t *testing.T) {
	ls := openLock(t, "")
	defer ls.CancelSensor()
	root, err := LoadRootPub(RootPubPath(ls.dir))
	if err != nil {
		t.Fatal(err)
	}
	const prompt, payload = "Pay 1", `{"amount":100}`
	if r, err := ls.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatalf("lock PIN: %+v %v", r, err)
	}
	ls.enrol(t, "2468", "thumb", "Thumb")
	sign := func(id string) string {
		t.Helper()
		p, err := ls.Sign(id, "codes", "", "x")
		if err != nil || VerifySign(root, p, id, "codes", "x") != nil {
			t.Fatalf("sign as %s: %+v %v", id, p, err)
		}
		return p.AppPub
	}
	confirm := func(id string) string {
		t.Helper()
		p, _, err := ls.Confirm(id, "pay", "", prompt, payload, DefaultPIN)
		if err != nil || VerifyConfirm(root, p, id, "pay", prompt, payload) != nil {
			t.Fatalf("confirm as %s: %+v %v", id, p, err)
		}
		return p.AppPub
	}
	bio := func(id string) string {
		t.Helper()
		if err := ls.EnsureBioKey(id, "pay-bio", ""); err != nil {
			t.Fatal(err)
		}
		ls.CancelSensor()
		ls.press("thumb")
		r, err := ls.Authenticate(context.Background(), id, "pay-bio")
		if err != nil || !r.Match {
			t.Fatalf("match for %s: %+v %v", id, r, err)
		}
		p, err := ls.ConfirmBio(id, "pay-bio", "", prompt, payload, r.Token)
		if err != nil || VerifyConfirm(root, p, id, "pay-bio", prompt, payload) != nil || !p.Bio {
			t.Fatalf("confirm with a finger as %s: %+v %v", id, p, err)
		}
		return p.AppPub
	}
	const other = webHost + "/https:other.example"
	codes, pay, finger := sign(oldPage), confirm(oldPage), bio(oldPage)
	hostKey, otherKey := sign(webHost), confirm(other)
	if _, err := ls.Seal(oldPage, "notes", []byte("x")); err != nil {
		t.Fatal(err)
	}
	moved, err := ls.Rename(oldPage, newPage)
	if err != nil || !slices.Equal(moved, []string{"codes", "pay", "pay-bio"}) {
		t.Fatalf("moved %v: %v", moved, err)
	}
	dir, _ := ls.keyDir(oldPage)
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the old identity's directory after the move: %v", err)
	}
	if again, err := ls.Rename(oldPage, newPage); err != nil || len(again) != 0 {
		t.Errorf("a second move: %v %v", again, err)
	}
	if sign(newPage) != codes || confirm(newPage) != pay || bio(newPage) != finger {
		t.Error("a key moved to the new identity is not the one the old identity had")
	}
	if sign(webHost) != hostKey || confirm(other) != otherKey {
		t.Error("moving one origin's keys touched its host's or another origin's")
	}
	if sign(oldPage) == codes {
		t.Error("the old identity still signs with the key it had")
	}
}

// Of an alias both identities have, the key made last stays, whichever
// identity has it; the other aliases of both are all the new identity's.
// A move cut short, the old identity's files still there beside the new
// ones, ends with the same keys.
func TestRenameKeepsTheKeyMadeLast(t *testing.T) {
	for _, oldFirst := range []bool{true, false} {
		s, _ := open(t)
		pub := func(id, alias string) string {
			t.Helper()
			p, err := s.Sign(id, alias, "", "x")
			if err != nil {
				t.Fatal(err)
			}
			return p.AppPub
		}
		oldKey, newKey := pub(oldPage, "pay"), pub(newPage, "pay")
		onlyOld, onlyNew := pub(oldPage, "old"), pub(newPage, "new")
		first, last := oldPage, newPage
		if !oldFirst {
			first, last = newPage, oldPage
		}
		at := time.Now().Add(-time.Hour)
		for id, when := range map[string]time.Time{first: at, last: at.Add(time.Minute)} {
			dir, _ := s.keyDir(id)
			if err := os.Chtimes(filepath.Join(dir, "pay.json"), when, when); err != nil {
				t.Fatal(err)
			}
		}
		oldDir, _ := s.keyDir(oldPage)
		saved, times := map[string][]byte{}, map[string]time.Time{}
		for _, name := range []string{"pay.json", "old.json"} {
			path := filepath.Join(oldDir, name)
			raw, err := os.ReadFile(path)
			fi, err2 := os.Stat(path)
			if err != nil || err2 != nil {
				t.Fatal(err, err2)
			}
			saved[name], times[name] = raw, fi.ModTime()
		}
		if _, err := s.Rename(oldPage, newPage); err != nil {
			t.Fatal(err)
		}
		want := newKey
		if !oldFirst {
			want = oldKey
		}
		check := func(when string) {
			t.Helper()
			if got := pub(newPage, "pay"); got != want {
				t.Errorf("old key made first %v, %s: the key kept is not the one made last", oldFirst, when)
			}
			if pub(newPage, "old") != onlyOld || pub(newPage, "new") != onlyNew {
				t.Errorf("old key made first %v, %s: an alias one identity alone had is not the new one's", oldFirst, when)
			}
		}
		check("after the move")

		if err := os.MkdirAll(oldDir, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, raw := range saved {
			path := filepath.Join(oldDir, name)
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, times[name], times[name]); err != nil {
				t.Fatal(err)
			}
		}
		if moved, err := s.Rename(oldPage, newPage); err != nil || len(moved) != 0 {
			t.Errorf("old key made first %v: the move again moved %v: %v", oldFirst, moved, err)
		}
		check("after a move cut short, then again")
	}
}

// A key file of the old identity that does not parse, or holds a key the
// device did not make for that identity, is not moved: it signs for
// nobody, and goes.
func TestRenameDropsWhatItCannotMove(t *testing.T) {
	s, _ := open(t)
	const elsewhere = webHost + "/https:elsewhere.example"
	p, err := s.Sign(elsewhere, "k", "", "x")
	if err != nil {
		t.Fatal(err)
	}
	from, _ := s.keyDir(elsewhere)
	raw, err := os.ReadFile(filepath.Join(from, "k.json"))
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := s.keyDir(oldPage)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"k.json": raw, "torn.json": []byte(`{"priv":`)} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if moved, err := s.Rename(oldPage, newPage); err != nil || len(moved) != 0 {
		t.Fatalf("moved %v: %v", moved, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the old identity's directory after the move: %v", err)
	}
	if q, err := s.Sign(newPage, "k", "", "x"); err != nil || q.AppPub == p.AppPub {
		t.Errorf("the new identity signs with another identity's key: %v", err)
	}
}

// Keys move between two origins of one app alone: never from or to the
// app itself, nor to another app.
func TestRenameRefuses(t *testing.T) {
	s, _ := open(t)
	host, _ := s.Sign(webHost, "k", "", "x")
	page, _ := s.Sign(oldPage, "k", "", "x")
	for _, c := range [][2]string{
		{webHost, newPage},
		{oldPage, webHost},
		{oldPage, "com.other.app/https:maps.example"},
		{oldPage, webHost + "/"},
		{"../x/a", newPage},
	} {
		if moved, err := s.Rename(c[0], c[1]); err == nil {
			t.Errorf("moved %s to %s: %v", c[0], c[1], moved)
		}
	}
	if moved, err := s.Rename(oldPage, oldPage); err != nil || len(moved) != 0 {
		t.Errorf("moved to itself: %v %v", moved, err)
	}
	if p, _ := s.Sign(webHost, "k", "", "x"); p.AppPub != host.AppPub {
		t.Error("a refused move touched the host's key")
	}
	if p, _ := s.Sign(oldPage, "k", "", "x"); p.AppPub != page.AppPub {
		t.Error("a refused move touched the origin's key")
	}
}
