package datacrypt_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kario-os/kario/datacrypt"
)

// The move tells how far it is, for the screen at boot: before each
// directory how many of how many are moved and the one it moves, then all
// moved; nothing where nothing is left to move. A move a power cut stopped
// goes first, alone, the rest then counted with it.
func TestMoveTellsHowFar(t *testing.T) {
	var told []datacrypt.Progress
	tell := func(g datacrypt.Progress) { told = append(told, g) }
	p := newOldPhone(t)
	if err := datacrypt.RequestMove(p.persist); err != nil {
		t.Fatal(err)
	}
	if _, err := datacrypt.MoveTelling(p.k, p.state, p.persist, p.dirs, crypt, p.keys, tell); err != nil {
		t.Fatal(err)
	}
	if want := []datacrypt.Progress{{0, 3, "shell"}, {1, 3, "media"}, {2, 3, "../iwd"}, {3, 3, ""}}; !slices.Equal(told, want) {
		t.Errorf("told %v, want %v", told, want)
	}
	told = nil
	if r, err := datacrypt.MoveTelling(p.k, p.state, p.persist, p.dirs, crypt, p.keys, tell); err != nil || !r.Done || len(told) > 0 {
		t.Errorf("again: %+v %v, told %v", r, err, told)
	}

	p = newOldPhone(t)
	if err := datacrypt.RequestMove(p.persist); err != nil {
		t.Fatal(err)
	}
	power := errors.New("power cut")
	datacrypt.SetMoveCut(func(step string) error {
		if step == "record swap media" {
			return power
		}
		return nil
	})
	told = nil
	if _, err := datacrypt.MoveTelling(p.k, p.state, p.persist, p.dirs, crypt, p.keys, tell); !errors.Is(err, power) {
		t.Fatalf("%v, want the cut", err)
	}
	datacrypt.SetMoveCut(nil)
	if want := []datacrypt.Progress{{0, 3, "shell"}, {1, 3, "media"}}; !slices.Equal(told, want) {
		t.Errorf("cut: told %v, want %v", told, want)
	}
	p.k.Boot()
	p.addKeys()
	told = nil
	if r, err := datacrypt.MoveTelling(p.k, p.state, p.persist, p.dirs, crypt, p.keys, tell); err != nil || !r.Done {
		t.Fatalf("going on: %+v %v", r, err)
	}
	if want := []datacrypt.Progress{{0, 1, "media"}, {1, 2, "../iwd"}, {2, 2, ""}}; !slices.Equal(told, want) {
		t.Errorf("going on: told %v, want %v", told, want)
	}
	p.moved()
}

// What WriteMoving leaves ReadMoving reads; a file of another kind, or
// none, is an error.
func TestMovingFile(t *testing.T) {
	path := datacrypt.MovingFile(filepath.Join(t.TempDir(), "run"))
	for _, g := range []datacrypt.Progress{{0, 14, "shell"}, {13, 14, "../bluetooth"}, {14, 14, ""}} {
		if err := datacrypt.WriteMoving(path, g); err != nil {
			t.Fatal(err)
		}
		if got, err := datacrypt.ReadMoving(path); err != nil || got != g {
			t.Errorf("%v: read %v %v", g, got, err)
		}
	}
	for _, text := range []string{"", "moved=1\n", "moved=3\nof=2\n", "moved=x\nof=2\n", "moved=-1\nof=2\n"} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := datacrypt.ReadMoving(path); err == nil {
			t.Errorf("%q: %v, want an error", text, got)
		}
	}
	if _, err := datacrypt.ReadMoving(path + ".none"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("none: %v", err)
	}
}
