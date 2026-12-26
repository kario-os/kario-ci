package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/push"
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

// pushed has a gateway on the state at path take a token for dev-1 and
// two pushes, the second in the log beside the file only (the first write
// after a start is the whole file), and returns their IDs.
func pushed(t *testing.T, path string) []string {
	t.Helper()
	g, err := pushgw.New(path, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(g.Routes())
	defer srv.Close()
	return pushTwice(t, srv.URL)
}

func pushTwice(t *testing.T, url string) []string {
	t.Helper()
	post := func(route string, body, out any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		resp, err := http.Post(url+route, "application/json", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %s %v", route, resp.Status, err)
		}
	}
	var tok struct{ Token string }
	post("/v1/device/token", map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "app": "com.example.chat"}, &tok)
	var ids []string
	for _, title := range []string{"with the file", "in the log"} {
		var sent struct{ ID string }
		post("/v1/push", push.Send{Token: tok.Token, Title: title}, &sent)
		ids = append(ids, sent.ID)
	}
	return ids
}

// has: the state file at path alone (as a gateway that reads no log reads
// it) holds these messages.
func has(t *testing.T, path string, ids ...string) bool {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if !bytes.Contains(raw, []byte(`"id":"`+id+`"`)) {
			return false
		}
	}
	return true
}

// Only the file and its copy move into an encrypted pushgw/: a log beside
// them at the top (a gateway killed there) is folded into the file first,
// so its changes move too, and none is left behind.
func TestStateMovesWithItsLog(t *testing.T) {
	was, path := places(t)
	oldState(t, was, "0123456789abcdef")
	ids := pushed(t, was)
	if has(t, was, ids[1]) {
		t.Fatalf("the second push in %s itself, not only in its log", was)
	}
	statefiletest.Encrypt(t, map[string]statefile.Crypt{filepath.Dir(path): statefile.Open})
	if got, logged := start(t, was, path); got != path {
		t.Fatalf("the state is at %s, want %s; log:\n%s", got, path, logged)
	}
	if !has(t, path, ids...) {
		t.Errorf("%s lacks a push the log beside %s held", path, was)
	}
	for _, p := range []string{was, was + ".log", path + ".log"} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s still there", p)
		}
	}
}

// SIGTERM (systemd stopping the unit) folds the state's log into its file
// before the gateway dies of it: a gateway that reads no log, started on
// the file next (a rollback), has every push the stopped one answered.
// Before, the file had them all anyway: the whole state was written for
// each.
func TestStopFoldsTheLog(t *testing.T) {
	if args := os.Getenv("PHONE_PUSHGW_ARGS"); args != "" {
		os.Args = append([]string{"phone-pushgw"}, strings.Fields(args)...)
		main()
		return
	}
	dir := t.TempDir()
	state, addr := filepath.Join(dir, "state.json"), filepath.Join(dir, "addr")
	cmd := exec.Command(os.Args[0], "-test.run=^TestStopFoldsTheLog$")
	cmd.Env = append(os.Environ(), "PHONE_PUSHGW_ARGS=--listen 127.0.0.1:0 --addr-file "+addr+" --state "+state)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	var url []byte
	for end := time.Now().Add(10 * time.Second); len(url) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("no address from the gateway:\n%s", out.Bytes())
		}
		url, _ = os.ReadFile(addr)
	}
	ids := pushTwice(t, strings.TrimSpace(string(url)))
	if has(t, state, ids[1]) {
		t.Fatalf("the second push in %s itself before the stop, not only in its log", state)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
		t.Fatalf("the gateway ended with %v, not of SIGTERM:\n%s", err, out.Bytes())
	}
	if !has(t, state, ids...) {
		t.Errorf("%s alone after the stop lacks a push answered:\n%s", state, out.Bytes())
	}
	if _, err := os.Lstat(state + ".log"); err == nil {
		t.Error("a log left after the stop")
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
