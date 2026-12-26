package shell

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A restart's wait for the app's state is the process's it asked: when it
// runs out after that process handed its state over and the next one
// started, and a second save asked the next one in turn, the next one is
// not ended before its own state is in (kario run -watch, two saves 1.5 s
// apart: the app came back on its first page, its state lost).
func TestRelaunchWaitIsItsProcesss(t *testing.T) {
	c := &Core{ev: make(chan func(), 4), log: log.New(io.Discard, "", 0)}
	a := &App{M: &Manifest{ID: "com.example.dev"}, running: true, proc: &os.Process{Pid: 1}, killed: true}
	c.fg = a
	c.reloadApp(a)
	c.stateHandedOver(a)
	if !a.ending {
		t.Fatal("not ended once its state was in")
	}
	a.ending, a.relaunch, a.proc = false, false, &os.Process{Pid: 2}
	time.Sleep(c.saveWait() / 2)
	c.reloadApp(a)
	select {
	case f := <-c.ev:
		f()
	case <-time.After(5 * time.Second):
		t.Fatal("the first wait never ran out")
	}
	if a.ending {
		t.Fatal("the first save's wait ended the next process before it handed its state over")
	}
	c.stateHandedOver(a)
	if !a.ending {
		t.Fatal("the next process not ended once its state was in")
	}
}

// Opening an app the system has just ended, before its exit is in, starts
// it afresh on top once the old process is gone, instead of putting the
// dying one on screen and falling back to the home screen when it exits.
func TestLaunchWhileEnding(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newHostileRig(t, map[string]string{})
	a := r.launch(probeID)
	if !a.ready {
		t.Fatal("the probe did not come up")
	}
	old := a.proc.Pid
	r.c.kill(a)
	r.c.Launch(a, "")
	if !r.until(fakeAppHello, func() bool { return a.running && a.ready && a.proc != nil && a.proc.Pid != old }) {
		t.Fatalf("not started again: running %v, ready %v", a.running, a.ready)
	}
	if r.c.fg != a {
		t.Fatalf("the foreground is %v, want the relaunched app", r.c.fg)
	}
	r.pump(200 * time.Millisecond)
	if r.c.fg != a || !a.running {
		t.Fatal("the old process's exit took the new one off the screen")
	}
	r.c.kill(a)
	r.ended(a, 5*time.Second)
}

// The same, when the new process cannot start: the system's screens come
// back with the toast saying why, instead of the app in front with no
// process and none on its way, its screen saying it is starting for good.
func TestLaunchWhileEndingThatCannotStart(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newHostileRig(t, map[string]string{})
	a := r.launch(probeID)
	if !a.ready {
		t.Fatal("the probe did not come up")
	}
	if err := os.Remove(filepath.Join(r.c.cfg.AppBinDir, fakeAppExec)); err != nil {
		t.Fatal(err)
	}
	r.c.kill(a)
	r.c.Launch(a, "")
	if !a.relaunch {
		t.Fatal("opened while it ends, the app is not to start again after it")
	}
	if !r.until(fakeAppHello, func() bool { return !a.running && !a.relaunch }) {
		t.Fatalf("not ended (running %v)", a.running)
	}
	r.pump(100 * time.Millisecond)
	if r.c.fg == a {
		t.Fatalf("its start failed, yet it is in front with no process; the screen:\n%s", r.c.Render().Plain())
	}
	if want, _, _ := strings.Cut(tr.T("Cannot start: %v"), "%v"); r.c.toast == nil || !strings.HasPrefix(r.c.toast.body, want) {
		t.Errorf("toast %+v, want one saying %q", r.c.toast, want)
	}
}
