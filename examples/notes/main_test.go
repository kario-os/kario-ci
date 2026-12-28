package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/kario-os/kario/statefile/statefiletest"
	"github.com/kario-os/kario/ui"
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

// A save the full disk refused shows what the system says, or nothing when
// its dialog said it; any other failure, or the system not answering,
// shows the error.
func TestNotSavedFullDisk(t *testing.T) {
	full := &fs.PathError{Op: "write", Path: "notes.json.tmp", Err: syscall.ENOSPC}
	asked := 0
	tell := func(res ui.StorageFullRes, err error) func() (ui.StorageFullRes, error) {
		return func() (ui.StorageFullRes, error) {
			asked++
			return res, err
		}
	}
	const said = "Storage full: only 30.0 MB free of 16.00 GB."
	denied := &fs.PathError{Op: "open", Path: "notes.json", Err: syscall.EACCES}
	for _, tc := range []struct {
		err   error
		tell  func() (ui.StorageFullRes, error)
		want  string
		asked int
	}{
		{full, tell(ui.StorageFullRes{Text: said}, nil), said, 1},
		{full, tell(ui.StorageFullRes{Shown: true, Text: said}, nil), "", 1},
		{full, tell(ui.StorageFullRes{}, errors.New("unknown capability")), tr.T("Not saved: %v", full), 1},
		{denied, tell(ui.StorageFullRes{Text: said}, nil), tr.T("Not saved: %v", denied), 0},
	} {
		asked = 0
		if got := notSaved(tc.err, tc.tell); got != tc.want || asked != tc.asked {
			t.Errorf("%v: %q, asked %d times; want %q, %d", tc.err, got, asked, tc.want, tc.asked)
		}
	}
}
