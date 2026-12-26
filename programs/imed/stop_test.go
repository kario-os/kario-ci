package imed

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/sdwatch/sdwatchtest"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

// TestMain runs this test binary as phone-imed for TestStopWritesThePicks,
// each of its syncs held up by PHONE_IMED_SYNC_DELAY as on a busy disk,
// and for TestMainPetsSystemdsWatchdog.
func TestMain(m *testing.M) {
	sdwatchtest.AsMain(Main)
	if os.Getenv("PHONE_IMED_AS_MAIN") == "1" {
		if d, err := time.ParseDuration(os.Getenv("PHONE_IMED_SYNC_DELAY")); err == nil {
			statefile.WatchSyncs(func(string) { time.Sleep(d) })
		}
		Main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// imeTimeout is how long the Shell waits for phone-imed's answer
// (shell/imeclient.go).
const imeTimeout = 2 * time.Second

// systemd kills phone-imed once its unit's TimeoutStopSec is up after
// SIGTERM: the manager's default (10 s, the layer's
// system.conf.d/50-phone.conf) is shorter than stopWait, and the picks
// still being written would be lost.
func TestTheUnitWaitsForTheDictionary(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "yocto", "meta-phone", "recipes-phone", "phone-fw", "files", "phone-imed.service"))
	if err != nil {
		t.Fatal(err)
	}
	set := regexp.MustCompile(`(?m)^TimeoutStopSec=(.*)$`).FindAllStringSubmatch(string(raw), -1)
	if set == nil {
		t.Fatalf("phone-imed.service sets no TimeoutStopSec: the manager's default stops it, which waits up to %v for the dictionary", stopWait)
	}
	v := set[len(set)-1][1]
	n, err := strconv.Atoi(strings.TrimSuffix(v, "s"))
	if err != nil || !strings.HasSuffix(v, "s") {
		t.Fatalf("phone-imed.service: TimeoutStopSec=%s, not whole seconds", v)
	}
	if got := time.Duration(n) * time.Second; got <= stopWait {
		t.Errorf("phone-imed.service: TimeoutStopSec=%s, not above stopWait (%v)", v, stopWait)
	}
}

// TestStopWritesThePicks: on a disk that takes a second for each sync, a
// pick still answers within the Shell's imeTimeout (the user dictionary is
// written behind it), and phone-imed stopped by SIGTERM right after it ends
// by that signal once the pick is in the dictionary's file.
func TestStopWritesThePicks(t *testing.T) {
	run, state := t.TempDir(), t.TempDir()
	var out syncBuffer
	cmd := exec.Command(os.Args[0], "--run-dir", run, "--state-dir", state, "--dict", filepath.Join(run, "none.dict"))
	cmd.Env = append(os.Environ(), "PHONE_IMED_AS_MAIN=1", "PHONE_IMED_SYNC_DELAY=1s")
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
	})
	sock := filepath.Join(run, svc.ImedSock)
	var cl *wire.Client
	for end := time.Now().Add(time.Minute); cl == nil; time.Sleep(20 * time.Millisecond) {
		if c, err := wire.Dial(sock); err == nil {
			cl = c
		} else if time.Now().After(end) {
			t.Fatalf("phone-imed did not serve in a minute: %v\n%s", err, out.String())
		}
	}
	defer cl.Close()
	var st ime.State
	if err := cl.CallTimeout(svc.IMEOpen, openArgs{Keypad: ime.QWERTY, Mode: ime.Zh}, &st, time.Minute); err != nil {
		t.Fatal(err)
	}
	var r keyReply
	for _, k := range "ni" {
		if err := cl.CallTimeout(svc.IMEKey, ime.Key{Name: "rune", Rune: k}, &r, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	began := time.Now()
	if err := cl.CallTimeout(svc.IMEKey, ime.Key{Name: "rune", Rune: ' '}, &r, time.Minute); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took >= imeTimeout {
		t.Errorf("the pick answered after %s, past the Shell's %s: it waited for the disk", took.Round(time.Millisecond), imeTimeout)
	}
	if r.Text == "" {
		t.Fatalf("the space committed nothing: %+v", r)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		done <- err
	case <-time.After(time.Minute):
		t.Fatalf("phone-imed still runs a minute after SIGTERM:\n%s", out.String())
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGTERM {
		t.Errorf("phone-imed ended with %v, want by SIGTERM", cmd.ProcessState)
	}
	raw, err := os.ReadFile(filepath.Join(state, "ime", "user.json"))
	if err != nil {
		t.Fatalf("the pick %q is not in the user dictionary: %v\n%s", r.Text, err, out.String())
	}
	var d struct {
		Words []struct {
			Word string `json:"w"`
		} `json:"words"`
	}
	if err := json.Unmarshal(raw, &d); err != nil || len(d.Words) != 1 || d.Words[0].Word != r.Text {
		t.Errorf("the user dictionary has %s (%v), want the pick %q", strings.TrimSpace(string(raw)), err, r.Text)
	}
}

// phone-imed starts where it cannot make its directory (the data partition
// full before it first ran; here a file in its place, which stops root
// too) and answers keys; once the directory can be made, the next pick
// writes the user dictionary.
func TestServesWithoutItsDirectory(t *testing.T) {
	run, state := t.TempDir(), filepath.Join(t.TempDir(), "phone")
	if err := os.WriteFile(state, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var out syncBuffer
	cmd := exec.Command(os.Args[0], "--run-dir", run, "--state-dir", state, "--dict", filepath.Join(run, "none.dict"))
	cmd.Env = append(os.Environ(), "PHONE_IMED_AS_MAIN=1")
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
	})
	var cl *wire.Client
	for end := time.Now().Add(time.Minute); cl == nil; time.Sleep(20 * time.Millisecond) {
		select {
		case err := <-done:
			done <- err
			t.Fatalf("phone-imed ended (%v) instead of serving:\n%s", err, out.String())
		default:
		}
		if c, err := wire.Dial(filepath.Join(run, svc.ImedSock)); err == nil {
			cl = c
		} else if time.Now().After(end) {
			t.Fatalf("phone-imed did not serve in a minute: %v\n%s", err, out.String())
		}
	}
	defer cl.Close()
	var st ime.State
	if err := cl.CallTimeout(svc.IMEOpen, openArgs{Keypad: ime.QWERTY, Mode: ime.Zh}, &st, time.Minute); err != nil {
		t.Fatal(err)
	}
	pick := func() string {
		t.Helper()
		var r keyReply
		for _, k := range "ni " {
			if err := cl.CallTimeout(svc.IMEKey, ime.Key{Name: "rune", Rune: k}, &r, time.Minute); err != nil {
				t.Fatal(err)
			}
		}
		if r.Text == "" {
			t.Fatalf("the space committed nothing: %+v", r)
		}
		return r.Text
	}
	pick()
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	word := pick()
	dict := filepath.Join(state, "ime", "user.json")
	for end := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		raw, err := os.ReadFile(dict)
		if err == nil && strings.Contains(string(raw), word) {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("%s without the pick %q a minute after the directory could be made: %v\n%s", dict, word, err, out.String())
		}
	}
}
