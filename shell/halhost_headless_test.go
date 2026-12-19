package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/kario-os/kario/wire"
)

// fakeHAL plays phone-hal-bridge, the fake HAL service behind it and
// systemd restarting that service.
type fakeHAL struct {
	mu    sync.Mutex
	st    halState
	pid   int
	texts []string
	// seen: whether the client library notices the restart.
	seen bool
}

func (f *fakeHAL) serve(method string, params json.RawMessage) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case "state":
		return f.st, nil
	case "echo":
		if !f.st.Up {
			return nil, errors.New(halTestName + ": not registered (down)")
		}
		var p struct{ Text string }
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		f.texts = append(f.texts, p.Text)
		return halEcho{Text: p.Text, PID: f.pid}, nil
	}
	return nil, fmt.Errorf("unknown method %q", method)
}

func (f *fakeHAL) kill(pid int, sig syscall.Signal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if pid != f.pid || sig != syscall.SIGKILL {
		return fmt.Errorf("killed %d with %v, the service is %d", pid, sig, f.pid)
	}
	f.pid++
	if f.seen {
		f.st.Deaths++
		f.st.Arrivals++
	}
	return nil
}

func (f *fakeHAL) systemctl(args ...string) ([]byte, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if args[len(args)-1] != halFakeUnit {
		return nil, []byte("no such unit"), errors.New("exit status 5")
	}
	return fmt.Appendf(nil, "LoadState=loaded\nActiveState=active\nMainPID=%d\n", f.pid), nil, nil
}

const halTestName = "kario.hal.test.IEcho/default"

// startFakeHAL points the steps at f until the test ends.
func startFakeHAL(t *testing.T, f *fakeHAL) {
	t.Helper()
	dir, err := os.MkdirTemp("", "hal-")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "hal-bridge.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go wire.ServeConn(wire.New(nc), f.serve)
		}
	}()
	oldPath, oldKill, oldCtl := halBridgePath, halKill, systemctl
	t.Cleanup(func() {
		halBridgePath, halKill, systemctl = oldPath, oldKill, oldCtl
		ln.Close()
		os.RemoveAll(dir)
	})
	halBridgePath, halKill, systemctl = path, f.kill, f.systemctl
}

func TestHalHostCallAndRestart(t *testing.T) {
	f := &fakeHAL{st: halState{Name: halTestName, Up: true, Arrivals: 1}, pid: 100, seen: true}
	startFakeHAL(t, f)
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run("== hal\nrequire-hal-host\nhal-host call hello there\nhal-host restart 3000\nhal-host call again 3000\n")
	if got := caseLine(r.Cases); got != "hal PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
	}
	for _, want := range []string{
		`PHONE-HAL-HOST call "hello there" (process 100)`,
		"PHONE-HAL-HOST restart (process 100 → 101; the client saw it go 0 → 1, come 1 → 2)",
		`PHONE-HAL-HOST call "again" (process 101)`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
	f.mu.Lock()
	got := strings.Join(f.texts, "|")
	f.mu.Unlock()
	if got != "hello there|after restart|again" {
		t.Errorf("the fake HAL was asked %q", got)
	}
}

// A service systemd restarted that the client library did not see go is
// a failure: Kario's services would go on with a dead binder.
func TestHalHostRestartUnseen(t *testing.T) {
	f := &fakeHAL{st: halState{Name: halTestName, Up: true, Arrivals: 1}, pid: 100}
	startFakeHAL(t, f)
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run("== hal\nhal-host restart 300\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "hal FAIL" || !strings.Contains(m, "the client did not see "+halTestName+" (process 100) go and come back: died 0 → 0, came 1 → 1") {
		t.Fatalf("got %s: %s\n%s", got, m, out.String())
	}
}

func TestHalHostDown(t *testing.T) {
	f := &fakeHAL{st: halState{Name: halTestName}, pid: 100}
	startFakeHAL(t, f)
	for _, c := range []struct{ step, want string }{
		{"hal-host call x 300", "hal-host call: " + halTestName + ": not registered (down)"},
		{"hal-host restart", "hal-host restart: " + halTestName + " is not up"},
		{"hal-host call", "usage: hal-host"},
		{"hal-host restart now", "usage: hal-host"},
	} {
		var out strings.Builder
		r := &Runner{C: snapCore(t), Out: &out}
		r.Run("== hal\n" + c.step + "\n")
		if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "hal FAIL" || !strings.Contains(m, c.want) {
			t.Errorf("%s: got %s: %q, want %q\n%s", c.step, got, m, c.want, out.String())
		}
	}
	f.mu.Lock()
	pid := f.pid
	f.mu.Unlock()
	if pid != 100 {
		t.Errorf("the service was killed while down: process %d", pid)
	}
}

func TestHalHostSkipsWithoutBridge(t *testing.T) {
	old := halBridgePath
	t.Cleanup(func() { halBridgePath = old })
	halBridgePath = filepath.Join(t.TempDir(), "none.sock")
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run("== hal\nrequire-hal-host\nhal-host call x\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "hal SKIP" || !strings.Contains(m, "needs hal-host: no phone-hal-bridge") {
		t.Fatalf("got %s: %s\n%s", got, m, out.String())
	}
}
