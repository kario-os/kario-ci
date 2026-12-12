package shell

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/wire"
	"golang.org/x/sys/unix"
)

// memTempDir is a temporary directory in memory where /dev/shm is a tmpfs,
// else t.TempDir(). A stand-in for cgroupfs belongs there: on XFS the
// O_TRUNC rewrite of cgWrite flushes the file to the disk at close, which
// cgroupfs never does. So do the hostile rig's state and log.
func memTempDir(t *testing.T) string {
	t.Helper()
	var st unix.Statfs_t
	if unix.Statfs("/dev/shm", &st) != nil || st.Type != unix.TMPFS_MAGIC {
		return t.TempDir()
	}
	dir, err := os.MkdirTemp("/dev/shm", "kario-shell-test-")
	if err != nil {
		return t.TempDir()
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// endApp returns at once. A frozen app is thawed through its cgroup before
// it is asked (its connection ends); one that stays is killed once the
// grace is up, by what the timer posts to the loop.
func TestEndKillsWhatStaysAfterTheGrace(t *testing.T) {
	const id, grace = "test.deaf", 300 * time.Millisecond
	base := memTempDir(t)
	freeze := filepath.Join(base, "app."+id, "cgroup.freeze")
	if err := os.MkdirAll(filepath.Dir(freeze), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(freeze, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	shellEnd, appEnd := wire.New(os.NewFile(uintptr(fds[0]), "shell")), wire.New(os.NewFile(uintptr(fds[1]), "app"))
	defer shellEnd.Close()
	defer appEnd.Close()

	var logged strings.Builder
	c := &Core{log: log.New(&logged, "", 0), ev: make(chan func(), 4),
		cg: &cgroups{base: base, feat: cgFeatures{Freezer: true}}}
	a := &App{M: &Manifest{ID: id}, running: true, ready: true, frozen: true, proc: cmd.Process, conn: shellEnd}
	// At once: what this thread waited for a CPU meanwhile (other jobs on
	// a busy host) left out.
	runtime.LockOSThread()
	tid := syscall.Gettid()
	t0, w0 := time.Now(), threadCPUWait(tid)
	c.endApp(a, endUnhurried.within(grace))
	took := time.Since(t0)
	cpuWait := max(0, threadCPUWait(tid)-w0)
	runtime.UnlockOSThread()
	if own := took - min(took, cpuWait); own > 50*time.Millisecond {
		t.Fatalf("endApp took %v (%v on the clock)", own, took)
	}
	if raw, _ := os.ReadFile(freeze); string(raw) != "0" || a.frozen {
		t.Fatalf("cgroup.freeze %q, frozen %v: not thawed", raw, a.frozen)
	}
	if !a.killed || a.ready {
		t.Fatalf("killed %v, ready %v", a.killed, a.ready)
	}
	var m map[string]any
	if err := appEnd.Recv(&m); !errors.Is(err, io.EOF) {
		t.Fatalf("the app reads %v, not the end of its connection", err)
	}
	c.endApp(a, endUnhurried.within(time.Millisecond))
	// What the process waits for a CPU meanwhile (its start, on a busy
	// machine) moves the kill on, and the check is posted again.
	limit := time.After(5 * time.Second)
	checks := 0
	for done := false; !done; {
		select {
		case f := <-c.ev:
			if waited := time.Since(t0); waited < grace {
				t.Fatalf("killed %v after it was asked, before the grace (%v) was up", waited, grace)
			}
			checks++
			f()
		case err = <-exited:
			done = true
		case <-limit:
			t.Fatalf("still running %v after it was asked, %d checks run; log:\n%s", time.Since(t0), checks, logged.String())
		}
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("it ended with %v, not killed; log:\n%s", err, logged.String())
	}
	c.appEnded(a)
	if ended, itself := c.EndedItself(id); !ended || itself {
		t.Fatalf("EndedItself = %v, %v after a kill once the grace was up", ended, itself)
	}
}

// endGraceCase is an app (cat, which ends by itself when the test closes
// its input at endsAt; 0: never) asked to end by end, whose process waits
// for a CPU, and whose tasks are stalled on I/O, for these shares of the
// time since the ask (appCPUWait and appIOStall replaced, as the ANR's
// tests replace the first; io below 0: no io.pressure to read). killAt:
// it is killed, not before then (0: it ends by itself); said: what the
// kill's line says was left out.
type endGraceCase struct {
	name           string
	cpu, io        float64
	endsAt, killAt time.Duration
	said           string
	end            func(c *Core, a *App)
}

// testEndGrace runs the cases; the Shell's loop is this goroutine.
func testEndGrace(t *testing.T, cases []endGraceCase) {
	const id = "test.starved"
	var asked time.Time
	var cpuShare, ioShare float64
	savedCPU, savedIO := appCPUWait, appIOStall
	appCPUWait = func(*Core, *App) (time.Duration, bool) {
		return time.Duration(cpuShare * float64(time.Since(asked))), true
	}
	appIOStall = func(*Core, *App) (time.Duration, bool) {
		return time.Duration(ioShare * float64(time.Since(asked))), ioShare >= 0
	}
	t.Cleanup(func() { appCPUWait, appIOStall = savedCPU, savedIO })
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("cat")
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			exited := make(chan error, 1)
			go func() { exited <- cmd.Wait() }()
			t.Cleanup(func() { _ = cmd.Process.Kill(); _ = in.Close() })
			fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			shellEnd, appEnd := wire.New(os.NewFile(uintptr(fds[0]), "shell")), wire.New(os.NewFile(uintptr(fds[1]), "app"))
			defer shellEnd.Close()
			defer appEnd.Close()
			var logged strings.Builder
			c := &Core{log: log.New(&logged, "", 0), ev: make(chan func(), 4)}
			a := &App{M: &Manifest{ID: id}, running: true, ready: true, proc: cmd.Process, conn: shellEnd}

			cpuShare, ioShare, asked = tc.cpu, tc.io, time.Now()
			tc.end(c, a)
			var ends <-chan time.Time
			if tc.endsAt > 0 {
				ends = time.After(tc.endsAt)
			}
			limit := time.After(max(tc.killAt, tc.endsAt) + 2*time.Second*raceScale)
			var killed time.Duration
			for a.running {
				select {
				case f := <-c.ev:
					f()
					if _, itself := c.EndedItself(id); !itself && killed == 0 {
						killed = time.Since(asked)
					}
				case <-ends:
					_ = in.Close()
				case err = <-exited:
					a.running = false
					c.appEnded(a)
				case <-limit:
					t.Fatalf("not ended %v after the ask; killed %v after it; log:\n%s", time.Since(asked), killed, logged.String())
				}
			}
			ended, itself := c.EndedItself(id)
			if tc.killAt == 0 {
				if err != nil || !ended || !itself {
					t.Fatalf("ended with %v, EndedItself = %v, %v (killed %v after the ask); log:\n%s",
						err, ended, itself, killed, logged.String())
				}
				return
			}
			var ee *exec.ExitError
			if !errors.As(err, &ee) || ee.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL || !ended || itself {
				t.Fatalf("ended with %v, EndedItself = %v, %v: not killed; log:\n%s", err, ended, itself, logged.String())
			}
			if killed < tc.killAt {
				t.Fatalf("killed %v after the ask, before %v: its waiting counted; log:\n%s", killed, tc.killAt, logged.String())
			}
			if want := "(" + tc.said + "); killing it"; !strings.Contains(logged.String(), want) {
				t.Errorf("the log does not say %q:\n%s", want, logged.String())
			}
		})
	}
}

// The grace is the app's own time: what its process waits for a CPU
// meanwhile is left out, up to endStarvedMax times the grace. An app kept
// off the CPU is not killed when the grace is up on the clock, and is once
// that much has been left out; one kept off two thirds of the time that
// ends half a grace after the grace was up on the clock ends by itself;
// the low-memory killer's short grace ends lowMemSettled after the ask.
func TestEndGraceLeavesOutTheAppsWaitForACPU(t *testing.T) {
	if !alone(t) {
		return
	}
	const grace = 600 * time.Millisecond
	unhurried := func(c *Core, a *App) { c.endApp(a, endUnhurried.within(grace)) }
	testEndGrace(t, []endGraceCase{
		{"kept off the CPU", 1, 0, 0, (1 + endStarvedMax) * grace,
			fmt.Sprintf("%v of it waiting for a CPU, 0s for the disk", endStarvedMax*grace), unhurried},
		{"kept off two thirds of the time", 2.0 / 3, 0, grace * 3 / 2, 0, "", unhurried},
		{"low memory", 1, 0, 0, lowMemSettled,
			fmt.Sprintf("%v of it waiting for a CPU", lowMemSettled-shortGrace), (*Core).stopInBackground},
	})
}

// An unhurried end leaves out the app's I/O stall too (its group's
// io.pressure): an app whose save on its way out waits for slow or busy
// flash (an app update writing) for two thirds of the time ends by itself
// half a grace after the grace was up on the clock. The cap holds, one for
// both waits: an app stalled on the disk for good is killed once
// endStarvedMax graces have been left out, and so is one starved and
// stalled at once (not once that much of each). Without io.pressure (no
// PSI) its wait for the disk counts, as before. The low-memory killer
// leaves out no I/O stall (docs/17 §5.5): its victim saving on a slow disk
// is killed at the short grace.
func TestEndGraceLeavesOutTheAppsIOStall(t *testing.T) {
	if !alone(t) {
		return
	}
	const grace = 600 * time.Millisecond
	unhurried := func(c *Core, a *App) { c.endApp(a, endUnhurried.within(grace)) }
	testEndGrace(t, []endGraceCase{
		{"saving on a slow disk", 0, 2.0 / 3, grace * 3 / 2, 0, "", unhurried},
		{"stalled on the disk for good", 0, 1, 0, (1 + endStarvedMax) * grace,
			fmt.Sprintf("0s of it waiting for a CPU, %v for the disk", endStarvedMax*grace), unhurried},
		{"starved and stalled", 1, 1, 0, (1 + endStarvedMax) * grace,
			fmt.Sprintf("%v of it waiting for a CPU, 0s for the disk", endStarvedMax*grace), unhurried},
		{"no io.pressure", 0, -1, grace * 3 / 2, grace, "0s of it waiting for a CPU, 0s for the disk", unhurried},
		{"low memory on a slow disk", 0, 2.0 / 3, shortGrace * 3 / 2, shortGrace, "0s of it waiting for a CPU",
			(*Core).stopInBackground},
	})
}

// The end kinds: the unhurried one leaves out the app's I/O stall, the
// low-memory killer's and the user's close of a stuck or spinning app do
// not, and how long an unhurried end can take covers its whole cap.
func TestEndKinds(t *testing.T) {
	if !endUnhurried.disk || endLowMemory.disk || endUnwanted.disk {
		t.Fatalf("the I/O stall left out: unhurried %v, low memory %v, unwanted %v", endUnhurried.disk, endLowMemory.disk, endUnwanted.disk)
	}
	if endUnhurried.grace != endGrace || endLowMemory.grace != shortGrace || endUnwanted.grace != shortGrace {
		t.Fatalf("graces %v, %v, %v", endUnhurried.grace, endLowMemory.grace, endUnwanted.grace)
	}
	if got := endUnhurried.latest(); got != (1+endStarvedMax)*endGrace {
		t.Errorf("an unhurried end killed %v after the ask at the latest, want %v", got, (1+endStarvedMax)*endGrace)
	}
	if got := endLowMemory.latest(); got != lowMemSettled {
		t.Errorf("a low-memory end killed %v after the ask at the latest, want %v", got, lowMemSettled)
	}
	if k := endUnhurried.within(time.Minute); k.grace != time.Minute || !k.disk || endUnhurried.grace != endGrace {
		t.Errorf("within: %+v, endUnhurried %+v", k, endUnhurried)
	}
}

// On a phone the app's I/O stall comes from its group's io.pressure (PSI's
// some total, µs); without the file (no PSI) or a group there is none.
func TestAppIOStallReadsTheGroupsPressure(t *testing.T) {
	a := &App{M: &Manifest{ID: "test.slow"}}
	if _, ok := appIOStall(&Core{}, a); ok {
		t.Error("an I/O stall without a group")
	}
	base := t.TempDir()
	c := &Core{cg: &cgroups{base: base}}
	if _, ok := appIOStall(c, a); ok {
		t.Error("an I/O stall without the group's io.pressure")
	}
	dir := filepath.Join(base, "app.test.slow")
	_ = os.MkdirAll(dir, 0o755)
	pressure := "some avg10=12.50 avg60=3.40 avg300=0.90 total=4567890\nfull avg10=10.00 avg60=2.00 avg300=0.50 total=3000000\n"
	if err := os.WriteFile(filepath.Join(dir, "io.pressure"), []byte(pressure), 0o644); err != nil {
		t.Fatal(err)
	}
	if w, ok := appIOStall(c, a); !ok || w != 4567890*time.Microsecond {
		t.Errorf("the stall from the group's io.pressure is %s (%v), want 4.56789s", w, ok)
	}
}
