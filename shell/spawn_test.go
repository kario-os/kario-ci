package shell

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// An app whose program is missing or not executable may be started again
// and again (a push, a job, the user): a failed start leaves the Shell
// holding nothing, the app's log included.
func TestFailedStartLeavesNoDescriptor(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the app runs without phone-sandbox, which root refuses")
	}
	for name, prog := range map[string]string{"missing": "bin/gone", "not executable": "prog"} {
		t.Run(name, func(t *testing.T) {
			run, dir := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "prog"), []byte("#!/bin/sh\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			c := &Core{cfg: Config{RunDir: run, StateDir: t.TempDir(), AppBinDir: t.TempDir()}, log: log.New(io.Discard, "", 0)}
			a := &App{M: &Manifest{ID: "com.example.broken", Name: "B", Exec: prog, dir: dir}}
			start := func() {
				if err := c.spawn(a); err == nil {
					t.Fatal("the app started")
				}
			}
			start()
			const starts = 20
			fds0 := openFDs()
			for range starts {
				start()
			}
			logPath, err := filepath.EvalSymlinks(filepath.Join(run, a.M.ID+".log"))
			if err != nil {
				t.Fatalf("no start got as far as opening the app's log: %v", err)
			}
			if n := fdsOn(logPath); n != 0 {
				t.Errorf("the Shell holds the app's log %d times after %d failed starts", n, starts+1)
			}
			if n := openFDs() - fds0; n >= starts/2 {
				t.Errorf("the Shell holds %d more descriptors after %d failed starts", n, starts)
			}
		})
	}
}

// A Shell given its directories relative to where it started (phone-shell
// --prefix build/usr) starts its apps, each in its own directory: the
// palette's command opens the app's page, and an app writes into its data
// directory. Before, every start failed (fork/exec bin/fake-app: no such
// file or directory): Enter closed the palette, a toast said so, nothing
// opened.
func TestRelativeDirsStartApps(t *testing.T) {
	if !alone(t) {
		return
	}
	if os.Geteuid() == 0 {
		t.Skip("the fake apps run without phone-sandbox, which root refuses")
	}
	root := t.TempDir()
	write := func(path, text string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "bin", fakeAppExec), "#!/bin/sh\nexec "+strconv.Quote(os.Args[0])+" -test.run='^TestFakeApp$'\n", 0o755)
	write(filepath.Join(root, "apps", "test.noread", "manifest.json"),
		`{"id":"test.noread","name":"Rel","exec":"`+fakeAppExec+`","commands":[{"id":"main","label":"Main","arg":"main"}]}`, 0o644)
	write(filepath.Join(root, "apps", "test.dict", "manifest.json"), `{"id":"test.dict","name":"Dict","exec":"`+fakeAppExec+`"}`, 0o644)
	run, err := os.MkdirTemp("", "reldirs-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	t.Chdir(root)
	c, err := New(Config{W: 40, H: 24, AppsDir: "apps", AppBinDir: "bin", RunDir: run, StateDir: "state",
		Log: testLog(t), FreezeAfter: -1, ANRAfter: time.Hour, AppEnv: []string{fakeAppEnv + "=1"}})
	if err != nil {
		t.Fatal(err)
	}
	runLoop(t, c)
	var a *App
	_ = c.onLoop(func() error {
		a = c.appByID("test.noread")
		c.openMenu(c.sys, c.sys.top(), true)
		m := c.overlays[len(c.overlays)-1].(*menuOverlay)
		m.query = "Rel · Main"
		m.key(c, Named(KeyEnter))
		return nil
	})
	var shown, toast string
	for end := time.Now().Add(raceScale * 10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		_ = c.onLoop(func() error {
			shown = title(a)
			if c.toast != nil {
				toast = c.toast.body
			}
			return nil
		})
		if shown == "main" {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the palette's command opened no page (the screen's title %q, the last toast %q)", shown, toast)
		}
	}
	_ = c.onLoop(func() error { c.Launch(c.appByID("test.dict"), ""); return nil })
	data := filepath.Join(root, "state", "apps", "test.dict", fakeDict)
	until(t, c, "file the app wrote into its data directory", func() bool { _, err := os.Stat(data); return err == nil })
}

// An app whose log cannot be opened (no descriptor left, the run
// directory's inodes used up) starts with its output on /dev/null. It
// used to start with descriptors 1 and 2 closed: the first files it opened
// took them, and what it printed, a Go panic's stack too, went into those
// files.
func TestAppWithoutItsLogKeepsItsOutputOpen(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the app runs without phone-sandbox, which root refuses")
	}
	apps, run, state := t.TempDir(), t.TempDir(), t.TempDir()
	dir := filepath.Join(apps, "stdio")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"id":"test.stdio","name":"Stdio","exec":"./app"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nout=\nfor fd in 1 2; do\n\tif [ -e /proc/$$/fd/$fd ]; then out=\"$out$fd open \"; else out=\"$out$fd closed \"; fi\ndone\n" +
		"echo \"$out\" >\"$PHONE_DATA_DIR/fds\"\n"
	if err := os.WriteFile(filepath.Join(dir, "app"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	// A directory in the log's place: it cannot be opened for writing.
	if err := os.Mkdir(filepath.Join(run, "test.stdio.log"), 0o755); err != nil {
		t.Fatal(err)
	}
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, AppBinDir: t.TempDir(), RunDir: run, StateDir: state,
		Log: testLog(t), FreezeAfter: -1, ANRAfter: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	runLoop(t, c)
	_ = c.onLoop(func() error { c.Launch(c.appByID("test.stdio"), ""); return nil })
	var got string
	until(t, c, "the app's word on its descriptors", func() bool {
		raw, _ := os.ReadFile(filepath.Join(state, "apps", "test.stdio", "fds"))
		got = string(raw)
		return strings.HasSuffix(got, "\n")
	})
	if got != "1 open 2 open \n" {
		t.Errorf("started without its log, the app has %q; want descriptors 1 and 2 open", strings.TrimSpace(got))
	}
}

// fdsOn counts this process's descriptors open on path.
func fdsOn(path string) int {
	ents, _ := os.ReadDir("/proc/self/fd")
	n := 0
	for _, e := range ents {
		if p, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name())); err == nil && p == path {
			n++
		}
	}
	return n
}
