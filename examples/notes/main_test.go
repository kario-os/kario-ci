package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kario-os/kario/statefile/statefiletest"
)

// Notes saved past a full disk (or cut by a power cut) leave the notes
// saved before: before, the file was cut to the bytes that fit.
func TestSaveCutShortKeepsTheNotesBefore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.json")
	before := []string{"milk", "call Li Lei"}
	if err := save(path, before); err != nil {
		t.Fatal(err)
	}
	statefiletest.FailPast(t, 16, func() {
		if err := save(path, append(before, "a much longer note than the disk has room for")); err == nil {
			t.Error("saved past a full disk")
		}
	})
	raw, _ := os.ReadFile(path)
	var got []string
	if err := json.Unmarshal(raw, &got); err != nil || !slices.Equal(got, before) {
		t.Fatalf("after the cut: %q (%v)", raw, err)
	}
}
