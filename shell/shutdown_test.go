package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/devctl"
	"github.com/kario-os/kario/jsrt"
	"github.com/kario-os/kario/jsrt/nativetest"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// An app still writing its storage when the Shell stops (the runtime's
// writer thread waits for fsync, which takes seconds on slow flash) gets to
// finish before it is killed.
func TestShutdownWaitsForAnAppFinishingAWrite(t *testing.T) {
	done := filepath.Join(t.TempDir(), "written")
	cmd := exec.Command("sh", "-c", `trap 'sleep 1.5; echo ok > "$0"; exit 0' TERM; while :; do sleep 0.05; done`, done)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	c := &Core{apps: []*App{{running: true, proc: cmd.Process}}}
	t0 := time.Now()
	c.Shutdown()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("the app was killed %v after SIGTERM, before it finished: %v", time.Since(t0).Round(10*time.Millisecond), err)
	}
	if _, err := os.Stat(done); err != nil {
		t.Fatalf("the app's write did not happen: %v", err)
	}
}

// On the device an app is the first process of a pid namespace of its own
// (sandbox.go), which SIGTERM's default action cannot end. A TypeScript app
// in the middle of a storage write when the Shell stops still ends by
// itself once the write is on disk, long before the grace is up, and how
// it ends is no crash. (The kernel lets an unprivileged user make such a
// namespace in a user namespace of its own; where it does not, the test is
// skipped.)
func TestShutdownTypeScriptAppAsFirstProcess(t *testing.T) {
	bin := jsrtBin(t)
	main := filepath.Join(t.TempDir(), "main.js")
	if err := os.WriteFile(main, []byte(storageMain(t)), 0o644); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	parent, child := os.NewFile(uintptr(fds[0]), "shell"), os.NewFile(uintptr(fds[1]), "app")
	defer parent.Close()
	cmd := exec.Command("/usr/bin/env", "LD_PRELOAD="+nativetest.SlowFS(t), "SLOWFS_DELAY_MS=500", bin, main)
	cmd.Env = []string{"PHONE_UI_FD=3", "PHONE_APP_ID=" + storeID, "PHONE_DATA_DIR=" + data, "PATH=" + os.Getenv("PATH")}
	cmd.ExtraFiles = []*os.File{child}
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWPID,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}}}
	if err := cmd.Start(); err != nil {
		t.Skipf("no pid namespace of its own for the app: %v", err)
	}
	child.Close()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	conn := wire.New(parent)
	msgs := make(chan ui.Msg, 64)
	go func() {
		defer close(msgs)
		for {
			var m ui.Msg
			if conn.Recv(&m) != nil {
				return
			}
			msgs <- m
		}
	}()
	until := func(ok func(ui.Msg) bool) {
		t.Helper()
		for timeout := time.After(10 * time.Second); ; {
			select {
			case m, open := <-msgs:
				if !open {
					t.Fatalf("the app exited: %v", <-exited)
				}
				if ok(m) {
					return
				}
			case <-timeout:
				t.Fatal("no answer from the app")
			}
		}
	}
	until(func(m ui.Msg) bool { return m.T == ui.MsgHello })
	_ = conn.Send(ui.Msg{T: ui.MsgStart})
	_ = conn.Send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateForeground})
	until(func(m ui.Msg) bool { return m.Screen != nil })
	_ = conn.Send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "save", Value: "x"})
	until(func(m ui.Msg) bool { return m.T == ui.MsgToast && m.Text == "saved x" })
	stored := func() string {
		raw, err := os.ReadFile(filepath.Join(data, jsrt.StorageFile))
		if errors.Is(err, os.ErrNotExist) {
			return ""
		}
		var m map[string]string
		if err != nil || json.Unmarshal(raw, &m) != nil {
			t.Fatalf("storage file: %v %q", err, raw)
		}
		return m["v"]
	}
	if got := stored(); got != "" {
		t.Fatalf("the write is done already (storage %q): fsync is not slow", got)
	}

	c := &Core{apps: []*App{{running: true, proc: cmd.Process}}}
	t0 := time.Now()
	c.Shutdown()
	took := time.Since(t0)
	err = <-exited
	t.Logf("ended %v after SIGTERM: %v", took.Round(time.Millisecond), err)
	if took >= stopGrace {
		t.Fatalf("still running when the grace (%v) was up: killed (%v)", stopGrace, err)
	}
	if r := exitReason(err); r != "" {
		t.Fatalf("its end reads as a crash: %s", r)
	}
	if got := stored(); got != `"x"` {
		t.Fatalf("ended before the write: storage %q", got)
	}
}

// A Shell that has shut down posts no more housekeeping to its loop, which
// no one runs any more: otherwise the goroutine, and the whole Shell with
// it, stays for as long as the process (FuzzAppMsg starts a Shell for each
// input).
func TestShutdownStopsHousekeeping(t *testing.T) {
	c := idleCore(t)
	c.Shutdown()
	count := func(d time.Duration) (n int) {
		for end := time.After(d); ; {
			select {
			case <-c.ev:
				n++
			case <-end:
				return n
			}
		}
	}
	count(time.Second)
	if n := count(time.Second); n > 10 {
		t.Fatalf("%d events in a second after Shutdown", n)
	}
}

// systemd kills the Shell once phone-display.service's TimeoutStopSec is
// up after its SIGTERM (a power-off, a restart, an update's): the manager's
// default (10 s, the layer's system.conf.d/50-phone.conf) is shorter than
// the Shell's own longest stop, Terminate's wait for a stuck loop, the
// apps' and helpers' grace, a helper killed after it, each writer's
// budget in turn, and would cut the last writes short.
func TestTheUnitWaitsForTheShellsStop(t *testing.T) {
	c := idleCore(t)
	defer c.Shutdown()
	longest := terminateWait + stopGrace + killedWait + time.Duration(len(c.stopWriters()))*writeGrace
	raw, err := os.ReadFile(filepath.Join("..", "yocto", "meta-phone", "recipes-phone", "phone-fw", "files", "phone-display.service"))
	if err != nil {
		t.Fatal(err)
	}
	set := regexp.MustCompile(`(?m)^TimeoutStopSec=(.*)$`).FindAllStringSubmatch(string(raw), -1)
	if set == nil {
		t.Fatalf("phone-display.service sets no TimeoutStopSec: the manager's default stops the Shell, whose own stop takes up to %v", longest)
	}
	v := set[len(set)-1][1]
	n, err := strconv.Atoi(strings.TrimSuffix(v, "s"))
	if err != nil || !strings.HasSuffix(v, "s") {
		t.Fatalf("phone-display.service: TimeoutStopSec=%s, not whole seconds", v)
	}
	if got := time.Duration(n) * time.Second; got <= longest {
		t.Errorf("phone-display.service: TimeoutStopSec=%s, not above the Shell's own longest stop, %v", v, longest)
	}
}

// idleCore is a Shell from New with a state directory and an app that
// never runs, ticking every 10 ms; no one runs its loop.
func idleCore(t *testing.T) *Core {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "apps", "test.idle")
	_ = os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"id":"test.idle","name":"Idle","exec":"./none"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	run, err := os.MkdirTemp("", "shutdown-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	c, err := New(Config{W: 40, H: 24, AppsDir: filepath.Join(root, "apps"), AppBinDir: filepath.Join(root, "bin"), RunDir: run,
		StateDir: filepath.Join(root, "state"), Log: discardLog{}, FreezeAfter: -1})
	if err != nil {
		t.Fatal(err)
	}
	c.screen.tick.Store(int64(10 * time.Millisecond))
	return c
}

// The ticks posted while the loop was busy with Shutdown run after it. One
// saved the screen time counted since the last save, off the loop, after
// Shutdown had waited for the writers: into a state directory its owner
// was removing by then (TestANRLeavesOutTheAppsWaitForACPU's, under CI's
// -race). A tick after Shutdown does nothing.
func TestNoHousekeepingAfterShutdown(t *testing.T) {
	c := idleCore(t)
	var wrote atomic.Int32
	saved, own := writeScreenTime, c.stPath()
	writeScreenTime = func(path string, raw []byte, perm fs.FileMode) error {
		if path == own {
			wrote.Add(1)
		}
		return saved(path, raw, perm)
	}
	t.Cleanup(func() { writeScreenTime = saved })
	for end := time.Now().Add(10 * time.Second); len(c.ev) < 3; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d events posted in 10 s, ticking every 10 ms", len(c.ev))
		}
	}
	c.stime.dirty, c.stime.saved = true, time.Time{}
	c.Shutdown()
	for len(c.ev) > 0 {
		(<-c.ev)()
	}
	if !c.stime.w.flush(10 * time.Second) {
		t.Fatal("the screen time still being written 10 s after the ticks")
	}
	if n := wrote.Load(); n > 0 {
		t.Errorf("the screen time written %d times by the ticks after Shutdown", n)
	}
}

// Shutdown ends every helper process the Shell started, each the way its
// own stop does, and waits for it. A Shell that shut down and went on in
// the same process (the end-to-end tests, kario test's runs on a real
// Shell, a restart in place) kept them until the process ended: the USB
// sharing helper while the cable was in, a compile, the web processes,
// the selftest's access point and device, a computer's followed log.
// Checked by pid: no child of the test process (zombies too, a helper not
// waited for) is left when Shutdown returns. Alone: the other tests'
// Shells have children of their own.
func TestShutdownEndsHelpers(t *testing.T) {
	if !alone(t) {
		return
	}
	cat, sleep := lookPath(t, "cat"), lookPath(t, "sleep")
	usb := func(t *testing.T, mode, helper string, ends bool) {
		if os.Geteuid() == 0 {
			t.Skip("the helper runs without phone-sandbox, which root refuses")
		}
		bin := t.TempDir()
		pid := standIn(t, filepath.Join(bin, usbHelperProgram), "", helper)
		before := children()
		c := loopCore(t, bin)
		if err := startSharingLoop(c, mode); err != nil {
			t.Fatal(err)
		}
		if took := checkShutdown(t, loopShutdown(c), before, pid()); ends && took >= stopGrace {
			t.Errorf("Shutdown took %v: the helper did not end when its pair closed", took)
		}
		time.Sleep(100 * time.Millisecond)
		_ = c.onLoop(func() error { return nil })
		for pid, what := range newChildren(before) {
			t.Errorf("pid %d (%s) started after Shutdown", pid, what)
		}
	}
	// The helper (no PATH) ends when the Shell's end of the pair on fd 4
	// closes, as phone-usbshared does, or holds on to it.
	t.Run("usb sharing", func(t *testing.T) { usb(t, "", "exec "+cat+" <&4 >/dev/null\n", true) })
	t.Run("usb file transfer", func(t *testing.T) { usb(t, ui.USBModeMTP, "exec "+cat+" <&4 >/dev/null\n", true) })
	t.Run("usb helper holding on", func(t *testing.T) { usb(t, "", "exec "+sleep+" 600\n", false) })

	t.Run("compile", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("the compiler runs without phone-sandbox, which root refuses")
		}
		bin := t.TempDir()
		pid := standIn(t, filepath.Join(bin, jsrt.Program), "case \"$1\" in --version) echo 'kario-jsrt (stand-in)'; exit 0;; esac\n", "exec sleep 600\n")
		before := children()
		c := loopCore(t, bin)
		src, err := os.ReadFile(filepath.Join("..", "jsrt", "testdata", "app", "main.js"))
		if err != nil {
			t.Fatal(err)
		}
		raw, key := devPackage(t, filepath.Join(t.TempDir(), "devstore"), map[string]string{
			"manifest.json": `{"id": "com.example.jsc", "name": "JSC", "runtime": "js", "version": "1.0"}`,
			"main.js":       string(src),
		})
		var p *pkg.Package
		if err := c.onLoop(func() error {
			c.settings.DeveloperMode = true
			if _, err := c.devTrust(key); err != nil {
				return err
			}
			var err error
			p, err = pkg.Open(raw, c.storeRoots())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := installVia(c, p); err != nil {
			t.Fatal(err)
		}
		checkShutdown(t, loopShutdown(c), before, pid())
	})

	t.Run("web process", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("PHONE_WEBVIEW is not taken as root")
		}
		webview := filepath.Join(t.TempDir(), "phone-webview")
		pid := standIn(t, webview, "", "exec sleep 600\n")
		t.Setenv("PHONE_WEBVIEW", webview)
		before := children()
		c := loopCore(t, t.TempDir())
		if err := c.onLoop(func() error { return frontWebProc(c) }); err != nil {
			t.Fatal(err)
		}
		checkShutdown(t, loopShutdown(c), before, pid())
	})

	t.Run("enterprise access point", func(t *testing.T) {
		dir := t.TempDir()
		hostapd, stopped := filepath.Join(dir, "hostapd"), filepath.Join(dir, "stopped")
		pid := standIn(t, hostapd, "", "trap 'echo > "+stopped+"; exit 0' TERM\necho AP-ENABLED\nwhile :; do sleep 0.05; done\n")
		log, err := os.Create(filepath.Join(dir, "hostapd.log"))
		if err != nil {
			t.Fatal(err)
		}
		before := children()
		w := &iwdRadio{}
		if _, err := w.runEAP(log, hostapd, filepath.Join(dir, "hostapd.conf")); err != nil {
			t.Fatal(err)
		}
		c := &Core{wifi: w}
		checkShutdown(t, c.Shutdown, before, pid())
		if _, err := os.Stat(stopped); err != nil {
			t.Errorf("hostapd was not stopped as its parent's death stops it (SIGTERM): %v", err)
		}
	})

	t.Run("hotspot device", func(t *testing.T) {
		h := newHotspotClient("device", "wlan2", t.TempDir(), "Kario-test")
		before := children()
		go ownThread(func() {
			defer close(h.done)
			h.serve()
		})
		if _, err := h.start(h.path("sleep.log"), "sleep", "600"); err != nil {
			t.Fatal(err)
		}
		var pids []int
		for pid := range newChildren(before) {
			pids = append(pids, pid)
		}
		c := &Core{}
		c.helpers.add(h.helper())
		checkShutdown(t, c.Shutdown, before, pids...)
	})

	t.Run("followed log", func(t *testing.T) {
		journal := filepath.Join(t.TempDir(), "journalctl")
		pid := standIn(t, journal, "", "echo journal\nexec sleep 600\n")
		before := children()
		c := devOpen(t)
		_ = c.onLoop(func() error { c.dev.journal = journal; return nil })
		followed := make(chan error, 1)
		go func() {
			followed <- devctl.Call(c.DevLinkPath(), devctl.Request{Op: devctl.OpSyslog, Unit: "iwd", Follow: true}, nil, io.Discard, nil)
		}()
		started := pid()
		heldHelper(t, c)
		checkShutdown(t, loopShutdown(c), before, started)
		select {
		case <-followed:
		case <-time.After(5 * time.Second):
			t.Error("the computer's syslog -f went on after Shutdown")
		}
	})

	// phone-shell's SIGTERM handler shuts down off the loop when the loop
	// is stuck (Terminate): the helpers end without it.
	t.Run("off the loop", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("the helpers run without phone-sandbox, which root refuses")
		}
		saved := terminateWait
		terminateWait = 100 * time.Millisecond
		t.Cleanup(func() { terminateWait = saved })
		bin := t.TempDir()
		usbPid := standIn(t, filepath.Join(bin, usbHelperProgram), "", "exec "+cat+" <&4 >/dev/null\n")
		webview := filepath.Join(t.TempDir(), "phone-webview")
		webPid := standIn(t, webview, "", "exec sleep 600\n")
		t.Setenv("PHONE_WEBVIEW", webview)
		before := children()
		c := loopCore(t, bin)
		if err := startSharingLoop(c, ""); err != nil {
			t.Fatal(err)
		}
		if err := c.onLoop(func() error { return frontWebProc(c) }); err != nil {
			t.Fatal(err)
		}
		stuck, free := make(chan struct{}), make(chan struct{})
		defer close(free)
		c.Post(func() {
			close(stuck)
			<-free
		})
		<-stuck
		checkShutdown(t, c.Terminate, before, usbPid(), webPid())
	})
}

// startSharing plugs the simulated cable in and trusts the computer, with
// USB mode mode, on a Shell without a loop of its own (snapCore): it runs
// what is posted to the loop until the start, which waits off the loop,
// has ended.
func startSharing(c *Core, mode string) error {
	if err := trustComputer(c, mode); err != nil {
		return err
	}
	for end := time.Now().Add(10 * time.Second); c.usb.start != nil; {
		select {
		case f := <-c.ev:
			f()
		case <-time.After(time.Until(end)):
			return errors.New("sharing did not start within 10s")
		}
	}
	if c.usb.helper == nil {
		return errors.New("sharing started no helper")
	}
	return nil
}

// startSharingLoop is startSharing on a Shell whose loop runs on its own
// goroutine (loopCore).
func startSharingLoop(c *Core, mode string) error {
	if err := c.onLoop(func() error { return trustComputer(c, mode) }); err != nil {
		return err
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var started bool
		err := c.onLoop(func() error {
			if started = c.usb.start == nil; started && c.usb.helper == nil {
				return errors.New("sharing started no helper")
			}
			return nil
		})
		if started {
			return err
		}
		if time.Now().After(end) {
			return errors.New("sharing did not start within 10s")
		}
	}
}

// trustComputer plugs the simulated cable in and answers the question
// whether to trust the computer with Trust, with USB mode mode; on the
// loop.
func trustComputer(c *Core, mode string) error {
	c.settings.USBMode = mode
	if err := c.PlugUSB(true); err != nil {
		return err
	}
	if c.usb.prompt == nil {
		return errors.New("no question whether to trust the computer")
	}
	c.usb.prompt.onYes()
	return nil
}

// frontWebProc starts the web process of loopCore's app, on the loop. The
// Shell starts one only for the app in front showing a web node, and its
// housekeeping (each tick) stops one whose app is not running: so the app
// runs in front, and the housekeeping runs once here.
func frontWebProc(c *Core) error {
	a := c.appByID("com.test.sys")
	a.running, c.fg = true, a
	p, err := c.webProcFor(a)
	if err != nil {
		return err
	}
	c.expire(0)
	if p.ended {
		return errors.New("the housekeeping stopped the web process")
	}
	return nil
}

// heldHelper waits until the Shell holds a helper: the computer's followed
// log is started off the loop and added to the helpers Shutdown ends after
// its process has started, which may have written its pid by then.
func heldHelper(t *testing.T, c *Core) {
	t.Helper()
	until(t, c, "helper the Shell holds", func() bool {
		c.helpers.mu.Lock()
		defer c.helpers.mu.Unlock()
		return len(c.helpers.l) > 0
	})
}

// checkShutdown runs shutdown and fails t for each child of the test
// process not in before that is left when it returns; started must be
// children before it. It returns how long shutdown took.
func checkShutdown(t *testing.T, shutdown func(), before map[int]string, started ...int) time.Duration {
	t.Helper()
	now := children()
	for _, pid := range started {
		if _, ok := now[pid]; !ok {
			t.Fatalf("pid %d is no child of the test (children %v)", pid, now)
		}
	}
	if len(started) == 0 {
		t.Fatal("no helper started")
	}
	t0 := time.Now()
	shutdown()
	took := time.Since(t0)
	t.Logf("Shutdown took %v", took.Round(time.Millisecond))
	for pid, what := range newChildren(before) {
		t.Errorf("pid %d (%s) is left when Shutdown returns", pid, what)
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	return took
}

// loopShutdown shuts c down on its loop (loopCore).
func loopShutdown(c *Core) func() {
	return func() { _ = c.onLoop(func() error { c.Shutdown(); return nil }) }
}

// children are the test process's children, zombies too, by pid: their
// name and state.
func children() map[int]string {
	out := map[int]string{}
	self := strconv.Itoa(os.Getpid())
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		s := string(raw)
		open, end := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
		if err != nil || open < 0 || end < open {
			continue
		}
		if f := strings.Fields(s[end+1:]); len(f) > 1 && f[1] == self {
			out[pid] = fmt.Sprintf("%s, state %s", s[open+1:end], f[0])
		}
	}
	return out
}

// newChildren are the children not in before.
func newChildren(before map[int]string) map[int]string {
	out := children()
	for pid := range before {
		delete(out, pid)
	}
	return out
}

// standIn writes a helper's stand-in at path: a shell script that runs pre,
// writes its pid where the returned function waits for it, then runs body.
func standIn(t *testing.T, path, pre, body string) (pid func() int) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "pid")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+pre+"echo $$ > '"+file+"'\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return func() int {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			raw, _ := os.ReadFile(file)
			if n, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil {
				return n
			}
			if time.Now().After(end) {
				t.Fatalf("%s did not start", filepath.Base(path))
			}
		}
	}
}

// lookPath is prog's path, for a helper started without PATH.
func lookPath(t *testing.T, prog string) string {
	t.Helper()
	p, err := exec.LookPath(prog)
	if err != nil {
		t.Skip(err)
	}
	p, err = filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
