package lastboot

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// systemd's variables for ExecStopPost after its watchdog aborted the
// Shell, after a crash, and after a stop it asked for.
var (
	watchdogEnv = map[string]string{"SERVICE_RESULT": "watchdog", "EXIT_CODE": "killed", "EXIT_STATUS": "ABRT"}
	crashEnv    = map[string]string{"SERVICE_RESULT": "exit-code", "EXIT_CODE": "exited", "EXIT_STATUS": "2"}
	cleanEnv    = map[string]string{"SERVICE_RESULT": "success", "EXIT_CODE": "killed", "EXIT_STATUS": "TERM"}
)

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func (ph *phone) shellStopped(env map[string]string, minute int) (ShellStop, bool) {
	ph.t.Helper()
	s, ok, err := ShellStopped(ph.p, envOf(env), time.Date(2026, 11, 30, 9, minute, 0, 0, time.UTC))
	if err != nil {
		ph.t.Fatal(err)
	}
	return s, ok
}

func TestShellStopKept(t *testing.T) {
	ph := newPhone(t)
	ph.boot("b1", nil)
	s, ok := ph.shellStopped(watchdogEnv, 1)
	want := ShellStop{Boot: "b1", Result: ShellWatchdog, Code: "killed", Status: "ABRT", Time: time.Date(2026, 11, 30, 9, 1, 0, 0, time.UTC)}
	if !ok || s != want {
		t.Fatalf("kept %+v %v, want %+v", s, ok, want)
	}
	if got, ok := LastShellStop(ph.p.State, "b1"); !ok || got != want {
		t.Fatalf("read back %+v %v", got, ok)
	}
	if _, err := os.Stat(filepath.Join(ph.p.State, Dir, File)); err != nil {
		t.Fatalf("the boot's record: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(ph.p.State, Dir, ".*")); len(left) != 0 {
		t.Fatalf("temporary files left: %q", left)
	}
}

// A clean stop (shutdown, systemctl restart), or a run outside systemd,
// keeps nothing and leaves what was kept.
func TestShellCleanStopKeepsNothing(t *testing.T) {
	ph := newPhone(t)
	ph.boot("b1", nil)
	if _, ok := ph.shellStopped(cleanEnv, 1); ok {
		t.Fatal("a clean stop kept")
	}
	if _, err := os.Stat(filepath.Join(ph.p.State, Dir, ShellFile)); err == nil {
		t.Fatal("a clean stop wrote the file")
	}
	ph.shellStopped(crashEnv, 2)
	ph.shellStopped(cleanEnv, 3)
	if _, ok := ph.shellStopped(nil, 4); ok {
		t.Fatal("no SERVICE_RESULT kept")
	}
	if got := ReadShellStops(ph.p.State); len(got) != 1 || got[0].Result != "exit-code" {
		t.Fatalf("after clean stops: %+v", got)
	}
}

func TestShellStopsNewestFirstKeepFew(t *testing.T) {
	ph := newPhone(t)
	ph.boot("b1", nil)
	for m := 1; m <= ShellKeep+2; m++ {
		ph.shellStopped(watchdogEnv, m)
	}
	var minutes []int
	for _, s := range ReadShellStops(ph.p.State) {
		minutes = append(minutes, s.Time.Minute())
	}
	if want := []int{6, 5, 4, 3}; !slices.Equal(minutes, want) {
		t.Fatalf("kept %v, want %v", minutes, want)
	}
}

// The newest stop counts for this boot only; a damaged file or none is
// no stop.
func TestLastShellStopIsThisBoots(t *testing.T) {
	ph := newPhone(t)
	ph.boot("b1", nil)
	ph.shellStopped(watchdogEnv, 1)
	ph.shutdown()
	ph.boot("b2", nil)
	if s, ok := LastShellStop(ph.p.State, "b2"); ok {
		t.Fatalf("the boot before's stop taken for this boot's: %+v", s)
	}
	if _, ok := LastShellStop(ph.p.State, ""); ok {
		t.Fatal("a stop for no boot id")
	}
	if err := os.WriteFile(filepath.Join(ph.p.State, Dir, ShellFile), []byte(`{"stops":[{"boot":"b2","res`), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, ok := LastShellStop(ph.p.State, "b2"); ok {
		t.Fatalf("a damaged file read: %+v", s)
	}
	// The next stop starts the file over.
	ph.shellStopped(crashEnv, 2)
	if got := ReadShellStops(ph.p.State); len(got) != 1 || got[0].Boot != "b2" {
		t.Fatalf("after a damaged file: %+v", got)
	}
	if err := os.Remove(filepath.Join(ph.p.State, Dir, ShellFile)); err != nil {
		t.Fatal(err)
	}
	if _, ok := LastShellStop(ph.p.State, "b2"); ok {
		t.Fatal("a stop without the file")
	}
}

// A writer killed between its temporary file and the rename leaves the
// file; the next write removes it.
func TestShellStopSweepsTemporaryFiles(t *testing.T) {
	ph := newPhone(t)
	ph.boot("b1", nil)
	left := filepath.Join(ph.p.State, Dir, "."+ShellFile+".123.tmp")
	if err := os.WriteFile(left, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	ph.shellStopped(watchdogEnv, 1)
	if _, err := os.Stat(left); err == nil {
		t.Fatal("the temporary file left stays")
	}
}

// Without the boot id the stop is not kept for a boot it is not of.
func TestShellStopNeedsTheBootID(t *testing.T) {
	ph := newPhone(t)
	if _, _, err := ShellStopped(ph.p, envOf(watchdogEnv), time.Now()); err == nil {
		t.Fatal("kept without a boot id")
	}
}
