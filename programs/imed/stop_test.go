package imed

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

// TestMain runs this test binary as phone-imed for TestStopWritesThePicks,
// each of its syncs held up by PHONE_IMED_SYNC_DELAY as on a busy disk.
func TestMain(m *testing.M) {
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
