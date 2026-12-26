package shell

import (
	"fmt"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// freezeRig is a running background app in a stand-in cgroup, its process
// a sleep in a group of its own. stuck makes the group's cgroup.freeze a
// directory, which no write gets into (as root neither): every freeze and
// thaw of the app fails.
func freezeRig(t *testing.T, id string, frozen, stuck bool) (*Core, *App, *strings.Builder, <-chan error) {
	t.Helper()
	base := memTempDir(t)
	freeze := filepath.Join(base, "app."+id, "cgroup.freeze")
	if err := os.MkdirAll(filepath.Dir(freeze), 0o755); err != nil {
		t.Fatal(err)
	}
	if stuck {
		if err := os.Mkdir(freeze, 0o755); err != nil {
			t.Fatal(err)
		}
	} else if err := os.WriteFile(freeze, []byte(map[bool]string{true: "1", false: "0"}[frozen]), 0o644); err != nil {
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
	logged := &strings.Builder{}
	c := &Core{log: log.New(logged, "", 0), cg: &cgroups{base: base, feat: cgFeatures{Freezer: true}}}
	a := &App{M: &Manifest{ID: id}, running: true, ready: true, frozen: frozen, proc: cmd.Process,
		bgSince: time.Now().Add(-time.Minute)}
	c.apps = []*App{a}
	return c, a, logged, exited
}

// Only a frozen group may swap: freezing opens its memory.swap.max once it
// is frozen, thawing closes it before the group runs again, and a freeze
// that does not happen leaves it closed.
func TestOnlyFrozenGroupsSwap(t *testing.T) {
	base := memTempDir(t)
	d := filepath.Join(base, "app.test.swap")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	for f, v := range map[string]string{"cgroup.freeze": "0", "memory.swap.max": "0"} {
		if err := os.WriteFile(filepath.Join(d, f), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	g := &cgroups{base: base, feat: cgFeatures{Freezer: true}}
	swap := func() string { return cgRead(filepath.Join(d, "memory.swap.max")) }
	if err := g.freeze("test.swap", true); err != nil || swap() != "max" {
		t.Fatalf("frozen: %v, memory.swap.max %q, want max", err, swap())
	}
	if err := g.freeze("test.swap", false); err != nil || swap() != "0" || cgRead(filepath.Join(d, "cgroup.freeze")) != "0" {
		t.Fatalf("thawed: %v, memory.swap.max %q, want 0", err, swap())
	}
	if err := os.Remove(filepath.Join(d, "cgroup.freeze")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(d, "cgroup.freeze"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := g.freeze("test.swap", true); err == nil || swap() != "0" {
		t.Fatalf("a freeze that failed: %v, memory.swap.max %q, want 0", err, swap())
	}
}

// An app scope's swap is systemd's property too, and a daemon-reload
// writes MemorySwapMax=0 into the group again over the "max" a freeze
// wrote (17-app-sandbox.md §5.1): the freeze sets the property after the
// group is frozen, the thaw before it thaws. A delegated group's is the
// file alone, and a freeze that failed sets nothing.
func TestScopeSwapPropertyFollowsTheFreezer(t *testing.T) {
	d := filepath.Join(memTempDir(t), "app-test.swap-42.scope")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	for f, v := range map[string]string{"cgroup.freeze": "0", "memory.swap.max": "0"} {
		if err := os.WriteFile(filepath.Join(d, f), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var set []string
	old := setScopeSwapMax
	setScopeSwapMax = func(_ *dbus.Conn, unit string, max uint64) {
		v := strconv.FormatUint(max, 10)
		if max == math.MaxUint64 {
			v = "infinity"
		}
		set = append(set, fmt.Sprintf("%s MemorySwapMax=%s, cgroup.freeze %s, memory.swap.max %s", unit, v,
			cgRead(filepath.Join(d, "cgroup.freeze")), cgRead(filepath.Join(d, "memory.swap.max"))))
	}
	t.Cleanup(func() { setScopeSwapMax = old })
	g := &cgroups{scopes: true, dirs: map[string]string{"test.swap": d}, feat: cgFeatures{Freezer: true}}
	if err := g.freeze("test.swap", true); err != nil {
		t.Fatal(err)
	}
	if err := g.freeze("test.swap", false); err != nil {
		t.Fatal(err)
	}
	want := []string{"app-test.swap-42.scope MemorySwapMax=infinity, cgroup.freeze 1, memory.swap.max max",
		"app-test.swap-42.scope MemorySwapMax=0, cgroup.freeze 1, memory.swap.max 0"}
	if strings.Join(set, "\n") != strings.Join(want, "\n") {
		t.Fatalf("set through systemd:\n%s\nwant:\n%s", strings.Join(set, "\n"), strings.Join(want, "\n"))
	}
	set = nil
	delegated := &cgroups{base: filepath.Dir(d), feat: cgFeatures{Freezer: true}}
	if err := os.Rename(d, filepath.Join(filepath.Dir(d), "app.test.swap")); err != nil {
		t.Fatal(err)
	}
	if err := delegated.freeze("test.swap", true); err != nil || len(set) != 0 {
		t.Fatalf("a delegated group's freeze: %v, set through systemd %q, want nothing", err, set)
	}
	if err := os.Rename(filepath.Join(filepath.Dir(d), "app.test.swap"), d); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(d, "cgroup.freeze")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(d, "cgroup.freeze"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := g.freeze("test.swap", true); err == nil || len(set) != 0 {
		t.Fatalf("a freeze that failed: %v, set through systemd %q, want nothing", err, set)
	}
}

// A thaw that fails twice leaves no app counted as running while it stays
// stopped: it is killed with its tombstone and stays frozen until it has
// exited, and the log says why. One being ended already is left to its end.
func TestFailedThawEndsTheApp(t *testing.T) {
	for _, how := range []string{"thaw", "wake", "ending"} {
		t.Run(how, func(t *testing.T) {
			c, a, logged, exited := freezeRig(t, "test.stuck", true, true)
			switch how {
			case "thaw":
				c.thaw(a)
			case "wake":
				c.wake(a, 3*time.Second, "push p1")
			case "ending":
				a.killed = true
				c.thaw(a)
			}
			got := logged.String()
			if n := strings.Count(got, "test.stuck: thawing it failed"); n != 2 {
				t.Errorf("%d failed thaws logged, want 2 (the second try); log:\n%s", n, got)
			}
			if strings.Contains(got, "thawed test.stuck") || strings.Contains(got, "woke test.stuck") {
				t.Errorf("logged as thawed; log:\n%s", got)
			}
			if !a.frozen {
				t.Error("counted as thawed while its process stays stopped")
			}
			if how == "ending" {
				if a.ending || !strings.Contains(got, "it is being ended") {
					t.Errorf("ending %v: an app being ended is left to its end; log:\n%s", a.ending, got)
				}
				select {
				case <-exited:
					t.Error("killed at the thaw: its end kills it after the grace")
				case <-time.After(200 * time.Millisecond):
				}
				return
			}
			if !a.killed || !a.ending || !strings.Contains(got, "it cannot run, ending it (tombstone)") {
				t.Errorf("killed %v, ending %v: want it ended with its tombstone; log:\n%s", a.killed, a.ending, got)
			}
			select {
			case <-exited:
			case <-time.After(5 * time.Second):
				t.Fatal("its process still runs 5s after the failed thaw")
			}
		})
	}
}

// The freeze line says what ended the app's time in the background: the
// freeze delay since it left the screen, a wake, or its job's end.
func TestFreezeLineSaysWhy(t *testing.T) {
	const after = 100 * time.Millisecond
	freezes := func(t *testing.T, c *Core, a *App) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !a.frozen && time.Now().Before(deadline) {
			c.freezeIdle()
			time.Sleep(10 * time.Millisecond)
		}
		if !a.frozen {
			t.Fatal("never frozen")
		}
	}
	for _, tc := range []struct{ name, want string }{
		{"left the screen", "froze test.chat after 100ms in background"},
		{"woken", "froze test.chat after its 50ms wake (push p1)"},
		{"woken, then on the screen", "froze test.chat after 100ms in background"},
		{"job ended", "froze test.chat after its job sync ended"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, a, logged, _ := freezeRig(t, "test.chat", true, false)
			c.cfg.FreezeAfter = after
			switch tc.name {
			case "left the screen":
				c.thaw(a)
				a.bgSince = time.Now()
			case "woken":
				c.wake(a, 50*time.Millisecond, "push p1")
			case "woken, then on the screen":
				c.wake(a, 50*time.Millisecond, "push p1")
				c.thaw(a)
				a.bgSince = time.Now()
			case "job ended":
				c.thaw(a)
				a.bgSince = time.Now()
				c.endJob(&job{App: "test.chat", ID: "sync"})
			}
			if a.frozen {
				t.Fatalf("still frozen; log:\n%s", logged.String())
			}
			freezes(t, c, a)
			if got := logged.String(); !strings.Contains(got, tc.want+"\n") {
				t.Errorf("want %q; log:\n%s", tc.want, got)
			}
			if a.bgWhy != "" {
				t.Errorf("bgWhy %q kept after the freeze", a.bgWhy)
			}
		})
	}
}

// A background start that is never ready does not keep the app awake:
// bgStartMax after the push that started it, the start counts as failed
// and the app is frozen, saying so, the push waiting for its next wake or
// the foreground. The next push thaws it for another bgStartMax; ready
// then, it has that push's wake from then, no longer held by its start's.
func TestBackgroundStartFrozenWhenNeverReady(t *testing.T) {
	const after, wake = 100 * time.Millisecond, 50 * time.Millisecond
	saved := bgStartMax
	bgStartMax = time.Second
	t.Cleanup(func() { bgStartMax = saved })
	c, a, logged, _ := freezeRig(t, "test.chat", false, false)
	c.cfg.FreezeAfter = after
	a.ready, a.bgSince = false, time.Time{}
	frozenAfter := func(since time.Time) time.Duration {
		t.Helper()
		for !a.frozen && time.Since(since) < 10*time.Second {
			c.freezeIdle()
			time.Sleep(5 * time.Millisecond)
		}
		if !a.frozen {
			t.Fatalf("never frozen; log:\n%s", logged.String())
		}
		return time.Since(since)
	}
	pushed := time.Now()
	c.wakeOnStart(a, wake, "push p1")
	if took := frozenAfter(pushed); took < bgStartMax {
		t.Fatalf("frozen %v after the push started it, before bgStartMax (%v); log:\n%s", took, bgStartMax, logged.String())
	}
	if want := "froze test.chat after 1s without being ready (push p1): a failed background start\n"; !strings.Contains(logged.String(), want) {
		t.Fatalf("want %q; log:\n%s", want, logged.String())
	}
	c.wakeOnStart(a, wake, "push p2")
	if want := "woke test.chat for 1s (push p2, until it is ready)\n"; a.frozen || !strings.Contains(logged.String(), want) {
		t.Fatalf("frozen %v; want %q; log:\n%s", a.frozen, want, logged.String())
	}
	time.Sleep(bgStartMax / 2)
	c.freezeIdle()
	if a.frozen {
		t.Fatalf("frozen within bgStartMax of the push that thawed it; log:\n%s", logged.String())
	}
	a.ready = true
	ready := time.Now()
	c.wokenReady(a)
	if took := frozenAfter(ready); took < wake || took >= bgStartMax/2 {
		t.Fatalf("frozen %v after it was ready, want after its %v wake; log:\n%s", took, wake, logged.String())
	}
	if want := "froze test.chat after its 50ms wake (push p2)\n"; !strings.Contains(logged.String(), want) {
		t.Fatalf("want %q; log:\n%s", want, logged.String())
	}
}
