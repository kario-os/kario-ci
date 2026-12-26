package shell

import (
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/kario-os/kario/ui"
)

// recordOOMScores replaces writeOOMScore with a record of what it wrote.
func recordOOMScores(t *testing.T) map[int]int {
	t.Helper()
	got := map[int]int{}
	saved := writeOOMScore
	writeOOMScore = func(pid, score int) error { got[pid] = score; return nil }
	t.Cleanup(func() { writeOOMScore = saved })
	return got
}

// Every app has the place the low-memory killer gives it: the foreground
// and apps working in the background lowest, then running background apps,
// then frozen ones, each by class; a background app's pages above all. A
// process the app forked before its score was written gets it too, and
// nothing is written again while nothing changes.
func TestOOMScoresFollowTheKillOrder(t *testing.T) {
	got := recordOOMScores(t)
	base := t.TempDir()
	app := func(id string, pid int, frozen bool) *App {
		return &App{M: &Manifest{ID: id}, running: true, frozen: frozen, proc: &os.Process{Pid: pid}}
	}
	fg, voip := app("fg", 101, false), app("voip", 102, false)
	voip.M.Background, voip.M.Permissions = []string{ui.PermVoIP}, []string{ui.PermVoIP}
	recent, old, pushed := app("recent", 103, true), app("old", 104, true), app("pushed", 105, true)
	running, browser := app("running", 106, false), app("browser", 107, true)
	c := &Core{log: log.New(io.Discard, "", 0), cg: &cgroups{base: base}, webprocs: map[string]*webProc{}}
	c.apps = []*App{fg, voip, recent, old, pushed, running, browser}
	c.fg = fg
	c.mru = []*App{fg, recent, browser, running, old, voip}
	c.webprocs["browser"] = &webProc{app: browser, cmd: &exec.Cmd{Process: &os.Process{Pid: 201}}}
	c.webprocs["fg"] = &webProc{app: fg, cmd: &exec.Cmd{Process: &os.Process{Pid: 202}}}
	if err := os.MkdirAll(filepath.Join(base, "app.old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "app.old", "cgroup.procs"), []byte("104\n301\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.setOOMScores()
	want := map[int]int{101: 0, 102: workingOOMScore, 103: frozenOOMScore, 104: frozenOOMScore + 20, 301: frozenOOMScore + 20,
		105: frozenOOMScore + 40, 106: bgOOMScore + 20, 107: frozenOOMScore, 201: pagesOOMScore, 202: 0}
	for pid, s := range want {
		if got[pid] != s {
			t.Errorf("pid %d: oom_score_adj %d, want %d (all: %v)", pid, got[pid], s, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("wrote %v, want %v", got, want)
	}
	clear(got)
	c.setOOMScores()
	if len(got) != 0 {
		t.Fatalf("nothing changed, wrote %v", got)
	}
	// The frozen app comes to the front, the one in front goes back.
	recent.frozen = false
	c.fg = recent
	c.mru = []*App{recent, fg, browser, running, old, voip}
	c.setOOMScores()
	if got[103] != 0 || got[101] != bgOOMScore {
		t.Fatalf("after the switch wrote %v", got)
	}
}

// The selftest reads a system service's place by its unit: systemd's
// MainPID, then that process's oom_score_adj. A unit systemd lacks, one not
// running, a process gone and another root's systemd each say so.
func TestOOMScoreOfAUnit(t *testing.T) {
	if !alone(t) {
		return
	}
	proc := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proc, "4242"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proc, "4242", "oom_score_adj"), []byte("-200\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldProc, oldCtl := procRoot, systemctl
	t.Cleanup(func() { procRoot, systemctl = oldProc, oldCtl })
	procRoot = proc
	var asked []string
	answer := func(out, said string, err error) {
		systemctl = func(args ...string) ([]byte, []byte, error) {
			asked = args
			return []byte(out), []byte(said), err
		}
	}
	answer("LoadState=loaded\nActiveState=active\nMainPID=4242\n", "", nil)
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run("== smsd\noom-score unit phone-smsd.service -200\n")
	if got := caseLine(r.Cases); got != "smsd PASS" {
		t.Fatalf("smsd at -200: %s\n%s", got, out.String())
	}
	if want := []string{"show", "-p", "LoadState", "-p", "ActiveState", "-p", "MainPID", "phone-smsd.service"}; !slices.Equal(asked, want) {
		t.Errorf("asked systemctl %q, want %q", asked, want)
	}
	r.Run("== smsd low\noom-score unit phone-smsd.service -900\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "smsd low FAIL" || !strings.Contains(m, "oom_score_adj of unit phone-smsd.service is -200, want -900..-900") {
		t.Fatalf("smsd at -200, want -900: %s %q\n%s", got, m, out.String())
	}
	chroot := "Running in chroot, ignoring command 'show'"
	for _, c := range []struct {
		out, said string
		want      string
	}{
		{"", chroot, "phone-smsd.service: systemctl answered nothing: " + chroot},
		{"LoadState=not-found\nActiveState=inactive\nMainPID=0\n", "", "phone-smsd.service: systemd has no such unit"},
		{"LoadState=loaded\nActiveState=inactive\nMainPID=0\n", "", "phone-smsd.service is not running (inactive)"},
		{"LoadState=loaded\nActiveState=active\nMainPID=4343\n", "", filepath.Join(proc, "4343", "oom_score_adj")},
	} {
		answer(c.out, c.said, nil)
		if _, err := r.C.OOMScore("unit phone-smsd.service"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("systemctl %q %q: %v, want %q", c.out, c.said, err, c.want)
		}
	}
}

// An app the kernel's OOM killer ended for the system's memory (its group
// counts the kill but never reached its own limit) went as the low-memory
// killer would end it: a tombstone, no crash record, no word of a memory
// limit; in front, the user is told the phone ran short. One ended at its
// own limit is told as before.
func TestSystemOOMKillKeepsTheTombstone(t *testing.T) {
	for _, tc := range []struct {
		name     string
		events   string
		fg       bool
		tomb     bool
		toast    string
		crashes  int
		kernelOK int
	}{
		{"background", "low 0\nhigh 0\nmax 0\noom 0\noom_kill 1\n", false, true, "", 0, 1},
		{"foreground", "low 0\nhigh 0\nmax 0\noom 0\noom_kill 1\n", true, true, "The phone ran short of memory and closed “%s”", 0, 1},
		{"own limit", "low 0\nhigh 0\nmax 900\noom 1\noom_kill 1\n", false, false, "“%s” went over its memory limit (%d MB) and was stopped by the system", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := loopCore(t, t.TempDir())
			base := t.TempDir()
			const id = "com.test.big"
			if err := os.MkdirAll(filepath.Join(base, "app."+id), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(base, "app."+id, "memory.events"), []byte(tc.events), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sleep", "60")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			_ = cmd.Process.Kill()
			err := cmd.Wait()
			a := &App{M: &Manifest{ID: id, Name: "Big"}, running: true, ready: true, proc: cmd.Process, saved: []byte(`{"draft":"x"}`)}
			a.stack = []*View{newView(ui.Screen{ID: "main", Title: "Big"})}
			_ = c.onLoop(func() error {
				c.cg = &cgroups{base: base}
				c.apps = append(c.apps, a)
				c.mru = append([]*App{a}, c.mru...)
				if tc.fg {
					c.fg = a
				}
				c.toast = nil
				c.appExited(a, err)
				return nil
			})
			_ = c.onLoop(func() error {
				if (a.tomb != nil) != tc.tomb {
					t.Errorf("tombstone %v, want %v", a.tomb != nil, tc.tomb)
				}
				if tc.tomb && (a.tomb == nil || string(a.tomb.state) != `{"draft":"x"}`) {
					t.Errorf("tombstone %+v, without the state it saved", a.tomb)
				}
				want := ""
				switch {
				case tc.toast == "":
				case tc.tomb:
					want = tr.T(tc.toast, a.M.Name)
				default:
					want = tr.T(tc.toast, a.M.Name, appMemoryMax>>20)
				}
				if got := ""; c.toast != nil {
					got = c.toast.body
					if got != want {
						t.Errorf("toast %q, want %q", got, want)
					}
				} else if want != "" {
					t.Errorf("no toast, want %q", want)
				}
				if n := len(c.Crashes()); n != tc.crashes {
					t.Errorf("%d crash records", n)
				}
				if n := c.KernelOOMKills(); n != tc.kernelOK {
					t.Errorf("%d kernel OOM kills counted, want %d", n, tc.kernelOK)
				}
				return nil
			})
		})
	}
}

// Without groups (a developer machine, a kernel with only cgroup v1) a
// SIGKILL the Shell did not send while the kernel's count of OOM kills
// went up is the same; one without it is still a crash.
func TestSystemOOMKillWithoutGroups(t *testing.T) {
	for _, oomKill := range []bool{true, false} {
		t.Run(fmt.Sprint("OOM kill ", oomKill), func(t *testing.T) {
			replaceHook(t, &systemOOMKills, func() int64 { return map[bool]int64{true: 8, false: 7}[oomKill] })
			c := loopCore(t, t.TempDir())
			cmd := exec.Command("sleep", "60")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			_ = syscall.Kill(cmd.Process.Pid, syscall.SIGKILL)
			err := cmd.Wait()
			a := &App{M: &Manifest{ID: "com.test.big", Name: "Big"}, running: true, ready: true, proc: cmd.Process, oomKillsAt: 7}
			a.stack = []*View{newView(ui.Screen{ID: "main", Title: "Big"})}
			_ = c.onLoop(func() error {
				c.apps = append(c.apps, a)
				c.appExited(a, err)
				return nil
			})
			_ = c.onLoop(func() error {
				if (a.tomb != nil) != oomKill {
					t.Errorf("OOM kill %v: tombstone %v", oomKill, a.tomb != nil)
				}
				if n := len(c.Crashes()); n != map[bool]int{true: 0, false: 1}[oomKill] {
					t.Errorf("OOM kill %v: %d crash records", oomKill, n)
				}
				return nil
			})
		})
	}
}
