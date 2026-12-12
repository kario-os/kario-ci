package shell

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/ui"
)

// beforeStart plays the Shell that started id and restarted before the
// app's start went out: it starts the app as spawn does, on a connection
// of its own, reads its hello (with read) and goes, leaving the connection
// to the next Shell as an in-place restart does (PHONE_HANDOFF).
func beforeStart(t *testing.T, c *Core, id string, read bool) Inherited {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.SetNonblock(fds[0], true); err != nil {
		t.Fatal(err)
	}
	conn, child := os.NewFile(uintptr(fds[0]), "shell"), os.NewFile(uintptr(fds[1]), "app")
	defer conn.Close()
	defer child.Close()
	dataDir := filepath.Join(c.cfg.StateDir, "apps", id)
	_ = os.MkdirAll(dataDir, 0o700)
	var cmd *exec.Cmd
	_ = c.onLoop(func() error {
		a := c.appByID(id)
		if cmd, err = c.appCommand(a, dataDir); err == nil {
			cmd.Dir = a.M.dir
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd.ExtraFiles = []*os.File{child}
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + dataDir, "PHONE_UI_FD=3", "PHONE_APP_ID=" + id,
		"PHONE_DATA_DIR=" + dataDir}, c.cfg.AppEnv...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	// One byte at a time: what follows hello is the next Shell's to read.
	var line []byte
	_ = conn.SetReadDeadline(time.Now().Add(raceScale * 10 * time.Second))
	for b := make([]byte, 1); read && (len(line) == 0 || line[len(line)-1] != '\n'); line = append(line, b[0]) {
		if _, err := conn.Read(b); err != nil {
			t.Fatalf("%s's hello: %v", id, err)
		}
	}
	var hello ui.Msg
	if read && (json.Unmarshal(line, &hello) != nil || hello.T != ui.MsgHello) {
		t.Fatalf("%s said %q first", id, line)
	}
	fd, err := unix.Dup(fds[0])
	if err != nil {
		t.Fatal(err)
	}
	_ = unix.SetNonblock(fd, false)
	t.Setenv(handoffEnv, fmt.Sprintf("%d=%s", fd, connName(id, cmd.Process.Pid)))
	list := InheritedApps()
	if len(list) != 1 {
		t.Fatalf("handed over %+v", list)
	}
	return list[0]
}

// A Shell that restarts after it read an app's hello but before the app
// has its start (the hello or the start still in the old Shell's queues,
// or a crash) leaves the next one an app it takes for ready, with no
// pages, which never started: the screen said it was starting for good. The
// app answers resync with hello again, and the next Shell starts it. One
// that went before it read the hello leaves it to the next, which starts
// the app on it and ignores the hello that answers resync: one start
// either way. The Go, C and both TypeScript SDKs (the ones this machine
// can run).
func TestStartLostInARestart(t *testing.T) {
	if !alone(t) {
		return
	}
	if os.Geteuid() == 0 {
		t.Skip("the apps run without phone-sandbox, which root refuses")
	}
	root := t.TempDir()
	apps, bin := filepath.Join(root, "apps"), filepath.Join(root, "bin")
	_ = os.MkdirAll(bin, 0o755)
	ids := sdkApps(t, apps, bin)
	run, err := os.MkdirTemp("", "startlost-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	logs := &logBuf{}
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, AppBinDir: bin, RunDir: run, StateDir: filepath.Join(root, "state"),
		Log: io.MultiWriter(logs, testLog(t)), FreezeAfter: -1, AppEnv: []string{fakeAppEnv + "=1"}})
	if err != nil {
		t.Fatal(err)
	}
	runLoop(t, c)
	for _, id := range ids {
		for _, read := range []bool{true, false} {
			name := strings.TrimPrefix(id, "test.sdk")
			if !read {
				name += " hello unread"
			}
			t.Run(name, func(t *testing.T) {
				starts, ignored := logs.count(id+" ready "), logs.count(id+": second hello ignored")
				in := beforeStart(t, c, id, read)
				var a *App
				_ = c.onLoop(func() error {
					c.Adopt([]Inherited{in})
					a = c.appByID(id)
					c.setForeground(a)
					return nil
				})
				t.Cleanup(func() {
					_ = c.onLoop(func() error { c.kill(a); return nil })
					until(t, c, id+" ended", func() bool { return !a.running })
				})
				until(t, c, id+"'s page after the restart", func() bool { return title(a) == "started" })
				if !read {
					until(t, c, "the hello that answered resync ignored", func() bool { return logs.count(id+": second hello ignored") == ignored+1 })
				}
				_ = c.onLoop(func() error {
					if n := logs.count(id+" ready ") - starts; n != 1 || !c.Adopted(id) || a.guard.bad != 0 {
						t.Errorf("%d starts, adopted %v, %d malformed messages", n, c.Adopted(id), a.guard.bad)
					}
					return nil
				})
			})
		}
	}
}

// An app that answers resync with its pages, as every app did before
// hello came again, is adopted as it always was: its pages show and it
// gets no second start.
func TestAdoptedAnswersWithItsPages(t *testing.T) {
	c, a, rd, app := anrRig(t)
	var got []string
	next := func() ui.Msg {
		t.Helper()
		_ = app.SetReadDeadline(time.Now().Add(raceScale * 10 * time.Second))
		line, err := rd.ReadBytes('\n')
		if err != nil {
			t.Fatalf("after %v: %v", got, err)
		}
		var m ui.Msg
		_ = json.Unmarshal(line, &m)
		got = append(got, m.T)
		return m
	}
	if m := next(); m.T != ui.MsgResync {
		t.Fatalf("the adopted app got %s first", m.T)
	}
	if _, err := app.WriteString(`{"t":"reset","screen":{"id":"main","title":"again","body":[]}}` + "\n"); err != nil {
		t.Fatal(err)
	}
	until(t, c, "the adopted app's page", func() bool { return title(a) == "again" })
	_ = c.onLoop(func() error { a.send(ui.Msg{T: ui.MsgPing, Value: "after"}); return nil })
	for next().T != ui.MsgPing {
	}
	if strings.Contains(strings.Join(got, " "), ui.MsgStart) {
		t.Errorf("the adopted app got %v", got)
	}
	_ = c.onLoop(func() error {
		if !c.Adopted(a.M.ID) || !a.ready {
			t.Errorf("adopted %v, ready %v", c.Adopted(a.M.ID), a.ready)
		}
		return nil
	})
}
