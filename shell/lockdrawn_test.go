package shell

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

// pinCore is snapCore's Shell started with a lock-screen PIN set (its
// lock.json says so): it starts locked. Its log goes to the logBuf.
func pinCore(t *testing.T) (*Core, *logBuf) {
	t.Helper()
	root := t.TempDir()
	run, err := os.MkdirTemp("", "lockdrawn-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	app := filepath.Join(root, "apps", "test.still")
	prefs := filepath.Join(root, "state", "shell")
	for _, d := range []string{app, prefs} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(app, "manifest.json"), []byte(`{"id":"test.still","name":"Still","exec":"none"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prefs, "lock.json"), []byte(`{"secure": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := &logBuf{}
	c, err := New(Config{W: 40, H: 24, AppsDir: filepath.Join(root, "apps"), AppBinDir: filepath.Join(root, "bin"), RunDir: run,
		StateDir: filepath.Join(root, "state"), FreezeAfter: -1, Log: logs})
	if err != nil {
		t.Fatal(err)
	}
	jobsWritten(t, c)
	t.Cleanup(c.Shutdown)
	return c, logs
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// A Shell that starts with a lock-screen PIN says in its log the first
// time it draws the lock screen: how long after it started and after the
// kernel booted (45-6t-checklist.md §14.137 takes the boot to the lock
// screen from it). Not while the boot animation plays or the screen is
// dark, and once a start: neither the next draw nor a later lock says it
// again. The next start says it again; where CLOCK_BOOTTIME cannot be
// read, the line has the Shell's time alone. A Shell without a PIN starts
// unlocked and says it at its first lock, with why it locked.
func TestTheFirstLockScreenIsLogged(t *testing.T) {
	saved := sinceBoot
	t.Cleanup(func() { sinceBoot = saved })
	sinceBoot = func() (time.Duration, bool) { return 12345 * time.Millisecond, true }
	const said = "lock screen first drawn"
	c, logs := pinCore(t)
	if !c.Locked() {
		t.Fatal("a Shell with a PIN started unlocked")
	}
	c.RestartBoot()
	c.Render()
	if n := logs.count(said); n != 0 {
		t.Fatalf("said %d times while the boot animation played:\n%s", n, logs)
	}
	c.booted = time.Now().Add(-bootDuration)
	c.screen.off = true
	c.Render()
	if n := logs.count(said); n != 0 {
		t.Fatalf("said %d times with the screen off:\n%s", n, logs)
	}
	c.screen.off = false
	c.Render()
	line := regexp.MustCompile(`(?m)lock screen first drawn \(locked: start\): [0-9]+ ms after the Shell started, 12345 ms after the kernel booted$`)
	if n := logs.count(said); n != 1 || !line.MatchString(logs.String()) {
		t.Fatalf("the first lock screen drawn: said %d times, want once as %s:\n%s", n, line, logs)
	}
	c.Render()
	c.unlockNow("test")
	c.Render()
	c.lockNow("screen off")
	c.Render()
	if n := logs.count(said); n != 1 {
		t.Fatalf("said %d times after another draw, an unlock and a lock, want once:\n%s", n, logs)
	}

	sinceBoot = func() (time.Duration, bool) { return 0, false }
	again, logs := pinCore(t)
	again.booted = time.Now().Add(-bootDuration)
	again.Render()
	line = regexp.MustCompile(`(?m)lock screen first drawn \(locked: start\): [0-9]+ ms after the Shell started$`)
	if n := logs.count(said); n != 1 || !line.MatchString(logs.String()) {
		t.Fatalf("the next start without CLOCK_BOOTTIME: said %d times, want once as %s:\n%s", n, line, logs)
	}

	plain := snapCore(t)
	logs = &logBuf{}
	plain.log.SetOutput(logs)
	plain.booted = time.Now().Add(-bootDuration)
	plain.Render()
	if plain.Locked() || logs.count(said) != 0 {
		t.Fatalf("without a PIN: locked %v at the start, said:\n%s", plain.Locked(), logs)
	}
	plain.lockNow("keypad")
	plain.Render()
	if !regexp.MustCompile(`(?m)lock screen first drawn \(locked: keypad\): [0-9]+ ms after the Shell started$`).MatchString(logs.String()) {
		t.Fatalf("without a PIN, the first lock:\n%s", logs)
	}
}
