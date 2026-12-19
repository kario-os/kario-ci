package main

import (
	"bytes"
	"encoding/base64"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/pushgw"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
)

// places are the state file's places as the phone's unit names them:
// where it was, at the state directory's top, and pushgw/'s.
func places(t *testing.T) (was, path string) {
	t.Helper()
	state := t.TempDir()
	return filepath.Join(state, "pushgw-state.json"), filepath.Join(state, "pushgw", "pushgw-state.json")
}

// oldState writes at was a gateway's state, kept with its copy, with a
// device whose secret is secret, and returns it.
func oldState(t *testing.T, was, secret string) string {
	t.Helper()
	key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	st := `{"key":"` + key + `","seq":3,"devices":{"dev-1":{"secret":"` + secret + `"}}}`
	if err := statefile.WriteKeep(was, []byte(st), 0o600); err != nil {
		t.Fatal(err)
	}
	return st
}

func fileIs(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Errorf("%s: %q, %v; want %q", path, got, err, want)
	}
}

// start is the gateway's start on the unit's places, with what it logged;
// the state it read is left as it was (a new key would be written over
// it).
func start(t *testing.T, was, path string) (string, string) {
	t.Helper()
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	st := stateFile(time.Now(), path, was)
	if _, err := pushgw.New(st, "", time.Minute); err != nil {
		t.Fatalf("New: %v\n%s", err, logged.String())
	}
	return st, logged.String()
}

// On a phone whose data is not encrypted (every board today) the state
// stays at the state directory's top, where the gateway reads and writes
// it as before; pushgw/ is not made.
func TestStateStaysWithoutEncryption(t *testing.T) {
	was, path := places(t)
	st := oldState(t, was, "0123456789abcdef")
	if got, logged := start(t, was, path); got != was || strings.Contains(logged, "moved") {
		t.Fatalf("the state is at %s, want %s; log:\n%s", got, was, logged)
	}
	fileIs(t, was, st)
	if _, err := os.Lstat(filepath.Dir(path)); err == nil {
		t.Errorf("%s made", filepath.Dir(path))
	}
}

// Where pushgw/ is encrypted (a board whose data is, 43-phone-partitions.md
// §11.3) the state and its copy move into it as the gateway starts, which
// reads them there.
func TestStateMovesIntoAnEncryptedPushgwDirectory(t *testing.T) {
	was, path := places(t)
	st := oldState(t, was, "0123456789abcdef")
	statefiletest.Encrypt(t, map[string]statefile.Crypt{filepath.Dir(path): statefile.Open})
	got, logged := start(t, was, path)
	if got != path || !strings.Contains(logged, "state: moved "+was+" into "+filepath.Dir(path)) {
		t.Fatalf("the state is at %s, want %s; log:\n%s", got, path, logged)
	}
	fileIs(t, path, st)
	fileIs(t, path+statefile.Bak, st)
	for _, p := range []string{was, was + statefile.Bak} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s still there", p)
		}
	}
}

// With no room on the data partition for its copy (a file system that
// takes no more than 4 KiB of a file, the state being 8) the state does
// not move: the gateway starts from it at the top and says so, and pushgw/
// gets no part of it.
func TestStateOnAFullDataPartition(t *testing.T) {
	was, path := places(t)
	st := oldState(t, was, strings.Repeat("x", 8<<10))
	statefiletest.Encrypt(t, map[string]statefile.Crypt{filepath.Dir(path): statefile.Open})
	statefiletest.FailPast(t, 4<<10, func() {
		got, logged := start(t, was, path)
		if got != was {
			t.Fatalf("the state is at %s, want %s", got, was)
		}
		fileIs(t, was, st)
		fileIs(t, was+statefile.Bak, st)
		if want := "state: " + was + " not moved into " + filepath.Dir(path); !strings.Contains(logged, want) {
			t.Errorf("the log does not say %q:\n%s", want, logged)
		}
		if ents, _ := os.ReadDir(filepath.Dir(path)); len(ents) != 0 {
			t.Errorf("pushgw/ has %v", ents)
		}
	})
}
