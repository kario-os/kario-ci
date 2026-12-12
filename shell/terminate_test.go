package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// phone-shell's SIGTERM handler is a goroutine of its own. Shutdown, which
// it called there, counts the data usage (harvestTraffic) as the loop's
// tick does, and reads the apps the loop starts and ends: it ran beside
// the loop (go test -race: harvestTraffic's count against the loop's).
// Terminate has the loop run it, after what the loop is doing.
func TestTerminateRunsOnTheLoop(t *testing.T) {
	c := loopCore(t, t.TempDir())
	called, counted := make(chan struct{}), make(chan struct{})
	beside := false
	c.Post(func() {
		defer close(counted)
		<-called
		for end := time.Now().Add(200 * time.Millisecond); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			c.countFrom(nil, nil)
		}
		beside = c.stopping.Load()
	})
	close(called)
	c.Terminate()
	<-counted
	if beside {
		t.Fatal("Shutdown ran while the loop was counting the data usage")
	}
	if !c.stopping.Load() {
		t.Fatal("Terminate returned before the Shell shut down")
	}
	if _, err := os.Stat(c.dataPath()); err != nil {
		t.Fatalf("the data usage was not written down: %v", err)
	}
}

// A loop that does not turn (a call parked for good, loopwatch.go) does not
// keep the apps alive past the Shell: once Terminate has waited
// terminateWait it shuts down without the loop, and the loop, should it
// turn again, does not shut down a second time.
func TestTerminateStuckLoop(t *testing.T) {
	saved := terminateWait
	terminateWait = 200 * time.Millisecond
	t.Cleanup(func() { terminateWait = saved })
	app, exited := standInApp(t)
	c := &Core{ev: make(chan func(), 1), apps: []*App{{running: true, proc: app.Process}}}
	t0 := time.Now()
	c.Terminate()
	took := time.Since(t0)
	select {
	case <-exited:
	case <-time.After(stopGrace):
		t.Fatal("the app outlived Terminate")
	}
	if took < terminateWait {
		t.Errorf("Terminate shut down after %v, before the loop had %v to take it", took, terminateWait)
	}
	late, lateExited := standInApp(t)
	c.apps = append(c.apps, &App{running: true, proc: late.Process})
	select {
	case f := <-c.ev:
		f()
	default:
		t.Fatal("Terminate posted nothing to the loop")
	}
	select {
	case err := <-lateExited:
		t.Fatalf("the loop shut down again when it turned: an app started since ended (%v)", err)
	case <-time.After(100 * time.Millisecond):
	}
}

// A Shell whose loop has ended can be shutting down already (the end of a
// selftest run, a terminal Shell quitting) when the SIGTERM comes: no loop
// takes Terminate's Shutdown, and the one it then runs itself waits for
// the one in progress instead of running beside it (go test -race: both
// count the data usage).
func TestTerminateWhileShuttingDown(t *testing.T) {
	saved := terminateWait
	terminateWait = 100 * time.Millisecond
	t.Cleanup(func() { terminateWait = saved })
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "apps", "sys"), 0o755)
	if err := os.WriteFile(filepath.Join(root, "apps", "sys", "manifest.json"), []byte(`{"id": "com.test.sys", "name": "Sys", "exec": "true"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	run, err := os.MkdirTemp("", "terminate-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(run)
	c, err := New(Config{W: 40, H: 24, AppsDir: filepath.Join(root, "apps"), AppBinDir: filepath.Join(root, "bin"), RunDir: run,
		StateDir: filepath.Join(root, "state"), Log: discardLog{}, FreezeAfter: -1})
	if err != nil {
		t.Fatal(err)
	}
	// A helper takes longer than terminateWait to end.
	gone := make(chan struct{})
	c.helpers.add(helperProc{done: gone, stop: func() {
		go func() {
			time.Sleep(500 * time.Millisecond)
			close(gone)
		}()
	}})
	first := make(chan struct{})
	go func() {
		defer close(first)
		c.Shutdown()
	}()
	for !c.stopping.Load() {
		time.Sleep(time.Millisecond)
	}
	c.Terminate()
	select {
	case <-gone:
	default:
		t.Error("Terminate returned while the Shutdown in progress still waited for a helper")
	}
	<-first
}

// standInApp is an app's stand-in that runs until it is ended, and its end.
func standInApp(t *testing.T) (*exec.Cmd, <-chan error) {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Signal(syscall.SIGKILL) })
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	return cmd, exited
}
