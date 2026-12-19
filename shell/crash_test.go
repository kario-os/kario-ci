package shell

import (
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/kario-os/kario/jsrt"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// crashesWritten waits for the crash records and the reports as
// reportsWritten does.
func crashesWritten(t *testing.T, c *Core) {
	t.Helper()
	w := &c.crashWrites
	w.flush(raceScale * time.Minute)
	w.mu.Lock()
	writing := w.writing
	w.mu.Unlock()
	if writing {
		t.Fatal("the crash records not written in a minute")
	}
	reportsWritten(t, c)
}

func TestCrashLoop(t *testing.T) {
	dir := t.TempDir()
	c := &Core{cfg: Config{StateDir: dir, RunDir: dir}, log: log.New(io.Discard, "", 0)}
	a := &App{M: &Manifest{ID: "com.example.a", Name: "A"}}
	b := &App{M: &Manifest{ID: "com.example.b", Name: "B"}}
	for i := 0; i < crashLoopCount-1; i++ {
		c.recordCrash(a, "exit status 2")
	}
	c.recordCrash(b, "signal: segmentation fault")
	if c.crashLooping(a) {
		t.Fatal("looping before the third crash")
	}
	c.recordCrash(a, "exit status 2")
	if !c.crashLooping(a) || c.crashLooping(b) {
		t.Fatal("crash loop not told apart")
	}
	c.clockSkew = crashLoopWindow + time.Minute
	if c.crashLooping(a) {
		t.Fatal("old crashes still count")
	}
	// A restart: Shutdown waits for the records to be written.
	crashesWritten(t, c)
	again := &Core{cfg: c.cfg, log: c.log}
	if n := len(again.Crashes()); n != crashLoopCount+1 {
		t.Fatalf("%d records after a restart", n)
	}
	for i := 0; i < maxCrashRecords+5; i++ {
		again.recordCrash(b, "exit status 1")
	}
	if n := len(again.Crashes()); n != maxCrashRecords {
		t.Fatalf("%d records kept", n)
	}
	crashesWritten(t, again)
}

// A crash record does not wait for the disk on the loop: with each write
// of the file taking a second (fsyncs on a busy disk), three crashes in a
// row are listed at once, and the file ends with all three.
func TestCrashRecordsWrittenOffTheLoop(t *testing.T) {
	dir := t.TempDir()
	c := &Core{cfg: Config{StateDir: dir, RunDir: dir}, log: log.New(io.Discard, "", 0)}
	a := &App{M: &Manifest{ID: "com.example.a", Name: "A"}}
	var writes atomic.Int32
	old := writeCrashes
	writeCrashes = func(path string, data []byte, perm fs.FileMode) error {
		writes.Add(1)
		time.Sleep(time.Second)
		return old(path, data, perm)
	}
	t.Cleanup(func() { writeCrashes = old })
	t0 := time.Now()
	for range 3 {
		c.recordCrash(a, "exit status 2")
	}
	if took := time.Since(t0); took > time.Second || len(c.Crashes()) != 3 {
		t.Fatalf("three crashes took the loop %v, %d records listed", took, len(c.Crashes()))
	}
	crashesWritten(t, c)
	again := &Core{cfg: c.cfg, log: c.log}
	if n, w := len(again.Crashes()), writes.Load(); n != 3 || w > 2 {
		t.Fatalf("%d records on the disk after %d writes, want 3 after at most 2", n, w)
	}
}

// A crash of native code keeps kario-jsrt's backtrace whole in the record:
// the one that ends the log and names the signal the app died of (or, as
// the first process of a pid namespace, exited with 128 + its number for),
// not one an earlier run left.
func TestCrashBacktrace(t *testing.T) {
	dir := t.TempDir()
	c := &Core{cfg: Config{StateDir: dir, RunDir: dir}, log: log.New(io.Discard, "", 0)}
	t.Cleanup(func() { crashesWritten(t, c) })
	a := &App{M: &Manifest{ID: "com.example.native", Name: "N"}}
	block := func(sig string, frames int) []string {
		out := []string{"kario-jsrt: crashed in native:probe.crash: " + sig + " at 0x0"}
		for i := 0; i < frames; i++ {
			out = append(out, fmt.Sprintf("kario-jsrt: #%d native:probe +0x%x build-id 5e1d", i, 0x1100+i))
		}
		return append(out, jsrt.BacktraceEnd)
	}
	write := func(lines ...[]string) {
		var all []string
		for _, l := range lines {
			all = append(all, l...)
		}
		if err := os.WriteFile(filepath.Join(dir, a.M.ID+".log"), []byte(strings.Join(all, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	older, newer := block("SIGSEGV", 2), block("SIGSEGV", 30)
	for _, c2 := range []struct {
		name, reason string
		log          [][]string
		want         []string
	}{
		{"the last", "signal: segmentation fault", [][]string{{"run 1"}, older, {"run 2"}, newer}, newer},
		{"core dumped", "signal: segmentation fault (core dumped)", [][]string{newer}, newer},
		{"an earlier run's", "signal: segmentation fault", [][]string{older, {"run 2", "panic: x"}}, nil},
		{"another signal", "signal: aborted", [][]string{newer}, nil},
		{"not a signal", "exit status 1", [][]string{newer}, nil},
		{"aborted", "signal: aborted", [][]string{block("SIGABRT", 3)}, block("SIGABRT", 3)},
		{"aborted as the first process", "exit status 134", [][]string{block("SIGABRT", 3)}, block("SIGABRT", 3)},
		{"another exit status", "exit status 134", [][]string{newer}, nil},
	} {
		write(c2.log...)
		c.recordCrash(a, c2.reason)
		r := c.Crashes()[len(c.Crashes())-1]
		if !slices.Equal(r.Backtrace, c2.want) {
			t.Errorf("%s: %d lines, want %d", c2.name, len(r.Backtrace), len(c2.want))
		}
	}
	if len(newer) <= crashLogLines {
		t.Fatal("the backtrace fits the log's tail: the case tells nothing")
	}
}

// A stop is no crash, even while the Shell runs on, not stopping: at a
// power-off systemd could stop an app before the Shell heard of it (round
// 018: four crashes of Messages and Settings, each as systemd stopped the
// app). What no one asked for still is: a crash signal, a non-zero exit.
func TestStopSignalIsNoCrash(t *testing.T) {
	for _, tc := range []struct {
		name    string
		sig     syscall.Signal
		crashes int
	}{
		{"SIGTERM", syscall.SIGTERM, 0}, {"SIGINT", syscall.SIGINT, 0}, {"SIGHUP", syscall.SIGHUP, 0},
		{"SIGSEGV", syscall.SIGSEGV, 1}, {"SIGABRT", syscall.SIGABRT, 1}, {"SIGBUS", syscall.SIGBUS, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if n := crashesAfter(t, diedOf(t, tc.sig)); n != tc.crashes {
				t.Errorf("%d crash records, want %d", n, tc.crashes)
			}
		})
	}
	t.Run("exit status 2", func(t *testing.T) {
		if n := crashesAfter(t, exec.Command("sh", "-c", "exit 2").Run()); n != 1 {
			t.Errorf("%d crash records, want 1", n)
		}
	})
}

// A Go app stopped by SIGTERM before the Shell heard of the power-off ends
// with status 0. As the first process of its pid namespace (an app on the
// device), which the signal cannot end, it exited with status 2, recorded
// as a crash; as a process of its own it died of the signal. (The kernel
// lets an unprivileged user make such a namespace in a user namespace of
// its own; where it does not, that case is skipped.)
func TestPowerOffStopOfAGoAppIsNoCrash(t *testing.T) {
	ns := &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWPID,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}}}
	for _, tc := range []struct {
		name string
		attr *syscall.SysProcAttr
	}{{"first process of its pid namespace", ns}, {"process of its own", nil}} {
		t.Run(tc.name, func(t *testing.T) {
			fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			parent, child := os.NewFile(uintptr(fds[0]), "shell"), os.NewFile(uintptr(fds[1]), "app")
			defer parent.Close()
			cmd := exec.Command(os.Args[0], "-test.run=^TestFakeApp$")
			cmd.Env = append(os.Environ(), fakeAppEnv+"=1", "PHONE_UI_FD=3", "PHONE_APP_ID=test.sdkgo")
			cmd.ExtraFiles = []*os.File{child}
			cmd.SysProcAttr = tc.attr
			if err := cmd.Start(); err != nil {
				if tc.attr != nil {
					t.Skipf("no pid namespace of its own for the app: %v", err)
				}
				t.Fatal(err)
			}
			child.Close()
			t.Cleanup(func() { _ = cmd.Process.Kill() })
			exited := make(chan error, 1)
			go func() { exited <- cmd.Wait() }()
			conn := wire.New(parent)
			msgs := make(chan ui.Msg, 16)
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
			until := func(what string, ok func(ui.Msg) bool) {
				t.Helper()
				for timeout := time.After(10 * time.Second); ; {
					select {
					case m, open := <-msgs:
						if !open {
							t.Fatalf("the app exited before its %s: %v", what, <-exited)
						}
						if ok(m) {
							return
						}
					case <-timeout:
						t.Fatalf("no %s from the app in 10 s", what)
					}
				}
			}
			until("hello", func(m ui.Msg) bool { return m.T == ui.MsgHello })
			if err := conn.Send(ui.Msg{T: ui.MsgStart}); err != nil {
				t.Fatal(err)
			}
			until("page", func(m ui.Msg) bool { return m.Screen != nil })
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			select {
			case err = <-exited:
			case <-time.After(10 * time.Second):
				t.Fatal("still running 10 s after SIGTERM")
			}
			if n := crashesAfter(t, err); n != 0 || err != nil {
				t.Errorf("ended with %v after SIGTERM: %d crash records", err, n)
			}
		})
	}
}

// crashesAfter is the number of crash records once a running app whose
// process ended with err has exited, the Shell not stopping.
func crashesAfter(t *testing.T, err error) (n int) {
	t.Helper()
	c := loopCore(t, t.TempDir())
	a := &App{M: &Manifest{ID: "com.test.stopped", Name: "Stopped"}, running: true, ready: true}
	a.stack = []*View{newView(ui.Screen{ID: "main", Title: "Stopped"})}
	_ = c.onLoop(func() error {
		c.apps = append(c.apps, a)
		c.appExited(a, err)
		n = len(c.Crashes())
		return nil
	})
	return n
}

// diedOf is how sleep ended once sent sig. A signal ignored where the test
// runs (SIGINT for a job in a shell's background, SIGHUP under nohup) is
// ignored by the child too: that case is skipped.
func diedOf(t *testing.T, sig syscall.Signal) error {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if ignores(cmd.Process.Pid, sig) {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Skipf("%v is ignored here", sig)
	}
	_ = cmd.Process.Signal(sig)
	return cmd.Wait()
}

// ignores tells whether process pid ignores sig (its SigIgn mask).
func ignores(pid int, sig syscall.Signal) bool {
	raw, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	for _, l := range strings.Split(string(raw), "\n") {
		if v, ok := strings.CutPrefix(l, "SigIgn:"); ok {
			mask, err := strconv.ParseUint(strings.TrimSpace(v), 16, 64)
			return err == nil && mask&(1<<(uint(sig)-1)) != 0
		}
	}
	return false
}

// Each app's scope starts before the Shell's own service, so a power-off
// or a restart stops the Shell first, which ends the apps itself: no exit
// is taken for a crash. A Shell outside a service (started by hand in a
// session's scope) orders nothing.
func TestScopesStopAfterTheShell(t *testing.T) {
	for _, tc := range []struct{ rel, want string }{
		{"/system.slice/phone-display.service", "phone-display.service"},
		{"/system.slice/phone-selftest.service", "phone-selftest.service"},
		{"/user.slice/user-1000.slice/session-3.scope", ""},
		{"/", ""},
		{"", ""},
	} {
		if got := serviceOf(tc.rel); got != tc.want {
			t.Errorf("serviceOf(%q) = %q, want %q", tc.rel, got, tc.want)
		}
	}
	before := func(g *cgroups) (dbus.Variant, bool) {
		for _, p := range g.scopeProps("com.example.a", appLimits) {
			if p.Name == "Before" {
				return p.Value, true
			}
		}
		return dbus.Variant{}, false
	}
	if v, _ := before(&cgroups{scopes: true, unit: "phone-display.service"}); v.Signature().String() != "as" ||
		!slices.Equal(v.Value().([]string), []string{"phone-display.service"}) {
		t.Errorf("the scope is ordered before %v, want [phone-display.service] (as)", v)
	}
	if v, set := before(&cgroups{scopes: true}); set {
		t.Errorf("a Shell outside a service orders its scopes before %v", v)
	}
}
