package shell

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// frontRig is the Shell after a restart that kept test.one and test.two
// (sleeps stand in for their processes, the test plays them over their
// connections), the previous Shell having left the record record makes of
// their pids; before runs on its loop ahead of Adopt.
type frontRig struct {
	c    *Core
	logs *logBuf
	run  string
	one  *frontPeer
	two  *frontPeer
}

// frontPeer is an app taken over, as the test plays it.
type frontPeer struct {
	a    *App
	pid  int
	conn *os.File
	rd   *bufio.Reader
}

func newFrontRig(t *testing.T, record func(one, two int) frontRecord, before func(*Core)) *frontRig {
	t.Helper()
	root := t.TempDir()
	apps := filepath.Join(root, "apps")
	run, err := os.MkdirTemp("", "front-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	r := &frontRig{logs: &logBuf{}, run: run}
	var list []Inherited
	for _, id := range []string{"test.one", "test.two"} {
		dir := filepath.Join(apps, id)
		_ = os.MkdirAll(dir, 0o755)
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"id":"`+id+`","name":"`+id+`","exec":"none"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		app, shell := os.NewFile(uintptr(fds[0]), "app"), os.NewFile(uintptr(fds[1]), "shell")
		sleep := exec.Command("sleep", "60")
		if err := sleep.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = sleep.Process.Kill(); _ = sleep.Wait() })
		t.Cleanup(func() { app.Close() })
		p := &frontPeer{pid: sleep.Process.Pid, conn: app, rd: bufio.NewReader(app)}
		if id == "test.one" {
			r.one = p
		} else {
			r.two = p
		}
		list = append(list, Inherited{ID: id, Pid: p.pid, File: shell, Major: ui.ProtoMajor})
	}
	raw, _ := json.Marshal(record(r.one.pid, r.two.pid))
	if err := os.WriteFile(filepath.Join(run, frontFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	r.c, err = New(Config{W: 40, H: 24, AppsDir: apps, AppBinDir: filepath.Join(root, "bin"), RunDir: run, StateDir: filepath.Join(root, "state"),
		Log: io.MultiWriter(r.logs, testLog(t)), FreezeAfter: -1})
	if err != nil {
		t.Fatal(err)
	}
	runLoop(t, r.c)
	_ = r.c.onLoop(func() error {
		if before != nil {
			before(r.c)
		}
		r.c.Adopt(list)
		r.one.a, r.two.a = r.c.appByID("test.one"), r.c.appByID("test.two")
		return nil
	})
	for _, p := range []*frontPeer{r.one, r.two} {
		if m := p.next(t); m.T != ui.MsgResync {
			t.Fatalf("%s got %s first", p.a.M.ID, m.T)
		}
	}
	return r
}

// inOne records test.one, the pid it was taken over with, as in front.
func inOne(one, _ int) frontRecord { return frontRecord{App: "test.one", Pid: one} }

func (p *frontPeer) next(t *testing.T) ui.Msg {
	t.Helper()
	_ = p.conn.SetReadDeadline(time.Now().Add(raceScale * 10 * time.Second))
	line, err := p.rd.ReadBytes('\n')
	if err != nil {
		t.Fatalf("%s: %v", p.a.M.ID, err)
	}
	var m ui.Msg
	_ = json.Unmarshal(line, &m)
	return m
}

// answer is the app's answer to resync: its page again.
func (p *frontPeer) answer(t *testing.T, title string) {
	t.Helper()
	raw, _ := json.Marshal(ui.Msg{T: ui.MsgReset, Screen: &ui.Screen{ID: "main", Title: title}})
	if _, err := p.conn.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
}

// told reads what the Shell sends the app until it is told it is in front.
func (p *frontPeer) told(t *testing.T) {
	t.Helper()
	for m := p.next(t); m.T != ui.MsgLifecycle || m.State != ui.StateForeground; m = p.next(t) {
	}
}

func (r *frontRig) front() frontRecord {
	var f frontRecord
	raw, _ := os.ReadFile(filepath.Join(r.run, frontFile))
	_ = json.Unmarshal(raw, &f)
	return f
}

func setFrontWait(t *testing.T, d time.Duration) {
	saved := frontWait
	frontWait = d
	t.Cleanup(func() { frontWait = saved })
}

// After a restart that kept the apps, the app the user was in comes back
// in front on its page, whichever of the apps taken over answers resync
// first: the other one's page does not bring it, nor does it bring the
// other one. Before, every app taken over stayed in the background and
// the standby screen came up.
func TestFrontBackWhicheverAnswersFirst(t *testing.T) {
	setFrontWait(t, time.Minute)
	for _, first := range []string{"test.one", "test.two"} {
		t.Run(first+" first", func(t *testing.T) {
			r := newFrontRig(t, inOne, nil)
			if first == "test.two" {
				r.two.answer(t, "Two")
				until(t, r.c, "test.two's page", func() bool { return title(r.two.a) == "Two" })
				_ = r.c.onLoop(func() error {
					if r.c.fg != nil {
						t.Errorf("%s in front before test.one's page came", r.c.fg.M.ID)
					}
					return nil
				})
				r.one.answer(t, "One")
			} else {
				r.one.answer(t, "One")
				until(t, r.c, "test.one back in front", func() bool { return r.c.fg == r.one.a })
				r.two.answer(t, "Two")
				until(t, r.c, "test.two's page", func() bool { return title(r.two.a) == "Two" })
			}
			until(t, r.c, "test.one back in front on its page", func() bool { return r.c.fg == r.one.a && title(r.one.a) == "One" })
			r.one.told(t)
			_ = r.c.onLoop(func() error {
				if top := r.c.current().top(); top == nil || top.S.Title != "One" {
					t.Errorf("on the screen %v", top)
				}
				return nil
			})
			if f := r.front(); f != (frontRecord{App: "test.one", Pid: r.one.pid}) {
				t.Errorf("the record for the next Shell: %+v", f)
			}
		})
	}
}

// With a PIN every start is locked: the app comes back behind the lock
// screen, and the PIN gives it back. An app that is not the process the
// record names (it ended with the old Shell) does not come back, nor does
// one when the screen changed before its page came. One that does not
// answer comes back once frontWait is over, to show its page when it
// does.
func TestFrontBackLockedGoneMovedLate(t *testing.T) {
	t.Run("locked", func(t *testing.T) {
		setFrontWait(t, time.Minute)
		r := newFrontRig(t, inOne, func(c *Core) {
			c.lock.pin = true
			c.lockNow("start")
		})
		r.one.answer(t, "One")
		until(t, r.c, "test.one behind the lock", func() bool { return r.c.lock.behind == r.one.a })
		_ = r.c.onLoop(func() error {
			if r.c.fg != nil || !r.c.secureLocked() {
				t.Errorf("locked %v, in front %v", r.c.secureLocked(), r.c.fg)
			}
			r.c.unlockNow("PIN")
			return nil
		})
		until(t, r.c, "test.one in front after the unlock", func() bool { return r.c.fg == r.one.a && title(r.one.a) == "One" })
	})
	t.Run("gone", func(t *testing.T) {
		setFrontWait(t, time.Minute)
		r := newFrontRig(t, func(one, two int) frontRecord { return frontRecord{App: "test.one", Pid: one + two} }, nil)
		r.one.answer(t, "One")
		until(t, r.c, "test.one's page", func() bool { return title(r.one.a) == "One" })
		_ = r.c.onLoop(func() error {
			if n := r.logs.count("front: test.one pid="); r.c.fg != nil || n != 1 {
				t.Errorf("in front %v; %d lines that it was not taken over", r.c.fg, n)
			}
			return nil
		})
		if f := r.front(); f != (frontRecord{}) {
			t.Errorf("the record for the next Shell: %+v", f)
		}
	})
	t.Run("moved", func(t *testing.T) {
		setFrontWait(t, time.Minute)
		r := newFrontRig(t, inOne, nil)
		_ = r.c.onLoop(func() error { r.c.Launch(r.two.a, ""); return nil })
		r.one.answer(t, "One")
		until(t, r.c, "test.one left behind", func() bool { return r.logs.count("front: test.one stays behind") == 1 })
		_ = r.c.onLoop(func() error {
			if r.c.fg != r.two.a {
				t.Errorf("in front %v", r.c.fg)
			}
			return nil
		})
		if f := r.front(); f != (frontRecord{App: "test.two", Pid: r.two.pid}) {
			t.Errorf("the record for the next Shell: %+v", f)
		}
	})
	t.Run("late", func(t *testing.T) {
		setFrontWait(t, 100*time.Millisecond)
		r := newFrontRig(t, inOne, nil)
		until(t, r.c, "test.one back in front without its page", func() bool { return r.c.fg == r.one.a })
		r.one.answer(t, "One")
		until(t, r.c, "test.one's page in front", func() bool { return r.c.current() == r.one.a && title(r.one.a) == "One" })
	})
}

// The Shell keeps the app the user is in for the next one at each change:
// the app in front, the one a secure lock hides, none on the system's
// screens.
func TestFrontRecorded(t *testing.T) {
	r := newFrontRig(t, func(int, int) frontRecord { return frontRecord{} }, nil)
	one, two := frontRecord{App: "test.one", Pid: r.one.pid}, frontRecord{App: "test.two", Pid: r.two.pid}
	for _, step := range []struct {
		what string
		do   func(c *Core)
		want frontRecord
	}{
		{"test.one opened", func(c *Core) { c.Launch(r.one.a, "") }, one},
		{"test.two opened", func(c *Core) { c.Launch(r.two.a, "") }, two},
		{"home", func(c *Core) { c.GoHome() }, frontRecord{}},
		{"test.one opened again", func(c *Core) { c.Launch(r.one.a, "") }, one},
		{"locked with a PIN", func(c *Core) { c.lock.pin = true; c.lockNow("screen off") }, one},
		{"unlocked", func(c *Core) { c.unlockNow("PIN") }, one},
		{"the menu", func(c *Core) { c.openSystem("sys.menu") }, frontRecord{}},
	} {
		_ = r.c.onLoop(func() error { step.do(r.c); return nil })
		if f := r.front(); f != step.want {
			t.Errorf("%s: the record %+v, want %+v", step.what, f, step.want)
		}
	}
}
