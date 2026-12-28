package nfcd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// wakeLog is a controller without observe mode (the NCI backend), logging
// in order what the engine had it do: "listen" (an identity presented),
// "stop" (none), and its wake-up's "wake on" and "wake off".
type wakeLog struct {
	*nfc.Sim
	mu  sync.Mutex
	log []string
}

func (l *wakeLog) Info() nfc.Info { return nfc.Info{Name: "nci"} }

func (l *wakeLog) Present(id *nfc.Identity) error {
	l.add(map[bool]string{true: "listen", false: "stop"}[id != nil])
	return l.Sim.Present(id)
}

func (l *wakeLog) wake(on bool) error {
	l.add(map[bool]string{true: "wake on", false: "wake off"}[on])
	return nil
}

func (l *wakeLog) add(s string) {
	l.mu.Lock()
	l.log = append(l.log, s)
	l.mu.Unlock()
}

// took checks what the controller was told since the last check, waiting
// a little for the engine's start.
func (l *wakeLog) took(t *testing.T, step string, want ...string) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		l.mu.Lock()
		got := l.log
		if len(got) < len(want) && time.Now().Before(end) {
			l.mu.Unlock()
			continue
		}
		l.log = nil
		l.mu.Unlock()
		if !slices.Equal(got, want) {
			t.Fatalf("%s: the controller was told %q, want %q", step, got, want)
		}
		return
	}
}

func setEnabled(t *testing.T, e *engine, on bool) {
	t.Helper()
	raw, _ := json.Marshal(ui.NFCSetArgs{Key: ui.NFCSetEnabled, On: on})
	if _, err := e.handle(svc.NFCSet, raw); err != nil {
		t.Fatal(err)
	}
}

// The controller's interrupt wakes the phone only while NFC is on: its
// wake-up is taken before the controller listens and given back once it
// stopped, when NFC is switched off and when nfcd ends; started with NFC
// off, nfcd gives it back at once (the I2C core arms it at the
// controller's probe).
func TestWakeFollowsNFC(t *testing.T) {
	l := &wakeLog{Sim: nfc.NewSim()}
	e := newEngine(l, t.TempDir(), func(svc.NFCEvent) {})
	e.wake = l.wake
	e.st.Doors = []door{{ID: "door:1", Name: "Home", UID: "04A1B2C3"}}
	go e.run()
	l.took(t, "start", "wake on", "listen")
	setEnabled(t, e, false)
	l.took(t, "NFC off", "stop", "wake off")
	setEnabled(t, e, false)
	l.took(t, "NFC off again")
	setEnabled(t, e, true)
	l.took(t, "NFC on", "wake on", "listen")
	e.stop()
	l.took(t, "nfcd ending", "wake off")
	setEnabled(t, e, false)
	setEnabled(t, e, true)
	l.took(t, "after the end", "stop", "listen")

	off := &wakeLog{Sim: nfc.NewSim()}
	e = newEngine(off, t.TempDir(), func(svc.NFCEvent) {})
	e.wake = off.wake
	e.st.Enabled = false
	e.st.Doors = []door{{ID: "door:1", Name: "Home", UID: "04A1B2C3"}}
	go e.run()
	off.took(t, "started with NFC off", "stop", "wake off")
	e.stop()
	off.took(t, "nfcd ending with NFC off")
}

// Stopped by its unit (SIGTERM), phone-nfcd gives the wake-up back
// (engine.stop) and still ends by that signal, at once: systemd would
// otherwise wait out TimeoutStopSec and kill it.
func TestSIGTERMEndsNfcd(t *testing.T) {
	run := t.TempDir()
	var out bytes.Buffer
	cmd := exec.Command(os.Args[0], "--run-dir", run, "--state-dir", t.TempDir(), "--controller", "sim")
	cmd.Env = append(os.Environ(), "PHONE_NFCD_AS_MAIN=1")
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ended := false
	t.Cleanup(func() {
		if !ended {
			_ = cmd.Process.Kill()
			<-done
		}
	})
	for end := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(run, svc.NfcdSock)); err == nil {
			break
		}
		select {
		case err := <-done:
			ended = true
			t.Fatalf("phone-nfcd ended (%v) instead of serving:\n%s", err, out.String())
		default:
		}
		if time.Now().After(end) {
			t.Fatal("phone-nfcd did not serve in a minute")
		}
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		ended = true
	case <-time.After(10 * time.Second):
		t.Fatal("phone-nfcd still runs 10 s after SIGTERM")
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGTERM {
		t.Errorf("phone-nfcd ended with %v, want by SIGTERM:\n%s", cmd.ProcessState, out.String())
	}
}

// A driver without a wake-up is asked once: switching NFC on and off
// again does not ask (nor log) again.
func TestNoWakeupAskedOnce(t *testing.T) {
	e := newEngine(nfc.NewSim(), t.TempDir(), func(svc.NFCEvent) {})
	var asked []bool
	e.wake = func(on bool) error {
		asked = append(asked, on)
		if on {
			return fmt.Errorf("%w for /dev/nxp-nci", nfc.ErrNoWakeup)
		}
		return nil
	}
	e.mu.Lock()
	e.applyEnabled(func() {})
	e.mu.Unlock()
	for _, on := range []bool{false, true, false, true} {
		setEnabled(t, e, on)
	}
	e.stop()
	if !slices.Equal(asked, []bool{true}) {
		t.Fatalf("the wake-up was asked for %v", asked)
	}
}
