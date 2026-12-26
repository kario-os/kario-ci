package chargercmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/hal"
	"github.com/kario-os/kario/sdwatch"
	"github.com/kario-os/kario/sdwatch/sdwatchtest"
	"github.com/kario-os/kario/shell"
)

// stuckRenderer is a renderer's input that, once stuck, takes nothing
// more until held is closed: a renderer that reads no more (stuck in the
// panel's driver), its pipe full.
type stuckRenderer struct {
	stuck    atomic.Bool
	in, held chan struct{}
}

func (s *stuckRenderer) Write(p []byte) (int, error) {
	if s.stuck.Swap(false) {
		s.in <- struct{}{}
		<-s.held
	}
	return len(p), nil
}

func (s *stuckRenderer) Close() error { return nil }

// looping runs the loop of a charger with the screen off on a machine
// without supplies, read every poll, until the test's end; msgs are the
// renderer's, turns counts the turns written to the status.
func looping(t *testing.T, in io.WriteCloser, poll time.Duration) (l *loop, msgs chan<- msg, turns *atomic.Int64) {
	t.Helper()
	saved := hal.SysRoot
	hal.SysRoot = t.TempDir()
	m := make(chan msg)
	turns = new(atomic.Int64)
	say := func(string, ...any) {}
	out := &output{r: &renderer{in: in}, say: say}
	c := &charger{looks: fakeLooks{}, screen: out, log: say, act: func(string) error { return nil }}
	l = &loop{c: c, out: out, sl: &dozer{off: "no sleep", say: say}, msgs: m, supplies: make(chan struct{}), poll: poll, say: say,
		status: func() { turns.Add(1) }, probes: make(chan struct{})}
	ended := make(chan struct{})
	go func() { l.run(); close(ended) }()
	t.Cleanup(func() {
		close(m)
		<-ended
		hal.SysRoot = saved
	})
	return l, m, turns
}

// A turn held up (a frame the renderer does not take: stuck in the
// panel's driver, its pipe full) stops the pets: systemd ends
// phone-charger a minute later, the renderer with it, and starts it again
// on the charger's screen.
func TestAHeldUpTurnStopsThePets(t *testing.T) {
	r := &stuckRenderer{in: make(chan struct{}), held: make(chan struct{})}
	l, msgs, _ := looping(t, r, slowPoll)
	sdwatchtest.HeldUp(t, l.probe, func() {
		r.stuck.Store(true)
		msgs <- msg{T: "key", Key: "power", Down: true}
		<-r.in
	}, func() { close(r.held) })
}

// The probes, a beat apart, put off none of the loop's ticks: with the
// screen off the supplies are still read every poll (a uevent the socket
// dropped is not missed for long).
func TestTheProbesPutOffNoTick(t *testing.T) {
	poll := 3 * sdwatchtest.Beat
	l, _, turns := looping(t, &stuckRenderer{}, poll)
	pets := sdwatchtest.Systemd(t)
	stop := sdwatch.Watch(l.probe)
	defer stop()
	for i := range 30 {
		if !pets.Next(t, 10*time.Second) {
			t.Fatalf("pet %d did not come", i+1)
		}
	}
	if n := turns.Load(); n < 3 {
		t.Errorf("%d ticks in 30 beats, polling every 3", n)
	}
}

// phone-charger on this machine's supplies (sku.json without suspend: no
// sleep), its renderer one that says it is ready and reads what it is
// sent, --dry-run: no reboot, no power-off.
func TestMainPetsSystemdsWatchdog(t *testing.T) { mainPets(t) }

// The data locked screen too (phone-datalocked.service's WatchdogSec).
func TestDataLockedMainPetsSystemdsWatchdog(t *testing.T) {
	held := filepath.Join(t.TempDir(), "phone-display.service")
	if err := os.WriteFile(held, []byte(shellWhy+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mainPets(t, "--data-locked", held)
}

// mainPets: phone-charger with args besides these pets the watchdog.
func mainPets(t *testing.T, args ...string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("as root phone-charger lights this machine's backlight")
	}
	dir := t.TempDir()
	renderer := filepath.Join(dir, "renderer")
	ready := fmt.Sprintf(`{"t":"ready","proto":%q}`, shell.RendererProto)
	if err := os.WriteFile(renderer, []byte("#!/bin/sh\necho '"+ready+"'\ncat >/dev/null\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	sku := filepath.Join(dir, "sku.json")
	if err := os.WriteFile(sku, []byte(`{"id":"test","device":"bar-t9","width":1080,"height":2180,"scale":4.5}`), 0o644); err != nil {
		t.Fatal(err)
	}
	sdwatchtest.MainPets(t, append([]string{"--sku", sku, "--renderer", renderer, "--state-dir", dir, "--status", filepath.Join(dir, "charger"),
		"--dry-run"}, args...)...)
}
