package shell

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// The kernel's OOM killer comes before the low-memory killer when memory
// goes faster than the Shell looks (once a second), and it chooses by
// oom_score_adj (Android's ActivityManager and lmkd keep the same file):
// every app and web process has the place the low-memory killer would give
// it, so the kernel's victim is the one the Shell would have ended first.
// The Shell takes shellOOMScore for itself, and its renderer, a child,
// inherits it; telephonyd's unit sets the same (OOMScoreAdjust). Apps and
// web processes inherit it too and are raised from it as they start; what
// they fork before that is in their group, which is written whole.

const (
	// shellOOMScore: the Shell and its renderer. Not -1000 (never): a
	// Shell that leaks is still ended last, and systemd restarts it.
	shellOOMScore = -900
	fgOOMScore    = 0
	// workingOOMScore: an app working in the background (a call, one
	// ringing, audio playing, VoIP, location), which the low-memory killer
	// never ends.
	workingOOMScore = 200
	bgOOMScore      = 700 // running in the background
	frozenOOMScore  = 900
	pagesOOMScore   = 950 // a background app's web process: before any app
	// classOOMStep: per bgClass below 2, the most recent.
	classOOMStep = 20
)

// oomScore is the app's place for the kernel's OOM killer, in the
// low-memory killer's order (lowMemRank).
func (c *Core) oomScore(a *App, class map[*App]int) int {
	switch {
	case a == c.fg:
		return fgOOMScore
	case c.runsInBackground(a) || c.inCall(a) || c.voipRinging(a):
		return workingOOMScore
	case a.frozen:
		return frozenOOMScore + (2-class[a])*classOOMStep
	}
	return bgOOMScore + (2-class[a])*classOOMStep
}

// pagesScore is the place of the app's web process: the app's own while
// it is in front or working.
func (c *Core) pagesScore(a *App, class map[*App]int) int {
	if s := c.oomScore(a, class); s <= workingOOMScore {
		return s
	}
	return pagesOOMScore + (2-class[a])*classOOMStep
}

// oomSet is the score last written for a process.
type oomSet struct {
	pid, score int
}

// setOOMScores gives every app and web process its place; only what
// changed is written.
func (c *Core) setOOMScores() {
	class := c.bgClass()
	for _, a := range c.apps {
		if !a.running || a.proc == nil || a.killed {
			continue
		}
		c.setOOMScore(&a.oom, a.proc.Pid, a.M.ID, a.M.ID, c.oomScore(a, class))
		if p := c.webprocs[a.M.ID]; p != nil && !p.ended && p.cmd != nil && p.cmd.Process != nil {
			c.setOOMScore(&p.oom, p.cmd.Process.Pid, webGroup(a), a.M.ID+" pages", c.pagesScore(a, class))
		}
	}
}

func (c *Core) setOOMScore(set *oomSet, pid int, group, name string, score int) {
	if set.pid == pid && set.score == score {
		return
	}
	first := set.pid != pid
	*set = oomSet{pid, score}
	if err := writeOOMScore(pid, score); err != nil {
		if first {
			c.log.Printf("%s: oom_score_adj %d: %v", name, score, err)
		}
		return
	}
	// The main process first: what it forks from now on inherits its score.
	if c.cg != nil {
		for _, f := range strings.Fields(c.cg.value(group, "cgroup.procs")) {
			if n, err := strconv.Atoi(f); err == nil && n != pid {
				_ = writeOOMScore(n, score)
			}
		}
	}
}

// writeOOMScore sets a process's oom_score_adj (tests replace it).
var writeOOMScore = func(pid, score int) error {
	return os.WriteFile("/proc/"+strconv.Itoa(pid)+"/oom_score_adj", []byte(strconv.Itoa(score)), 0)
}

// protectShell gives the Shell shellOOMScore; only root may lower it.
func (c *Core) protectShell() {
	if os.Geteuid() != 0 {
		return
	}
	if err := writeOOMScore(os.Getpid(), shellOOMScore); err != nil {
		c.log.Printf("oom_score_adj %d: %v", shellOOMScore, err)
	}
}

// procRoot holds the processes' files (tests put another in its place).
var procRoot = "/proc"

// OOMScore reads a process's oom_score_adj: an app's, its pages' ("<id>
// pages"), the Shell's ("shell"), the renderer's ("renderer") or a system
// service's main process ("unit <name>") (selftest).
func (c *Core) OOMScore(who string) (int, error) {
	pid := 0
	switch id, pages := strings.CutSuffix(who, " pages"); {
	case strings.HasPrefix(who, "unit "):
		var err error
		if pid, err = unitPID(strings.TrimPrefix(who, "unit ")); err != nil {
			return 0, err
		}
	case who == "shell":
		pid = os.Getpid()
	case who == "renderer":
		if c.gui != nil && c.gui.cmd != nil && c.gui.cmd.Process != nil {
			pid = c.gui.cmd.Process.Pid
		}
	case pages:
		if p := c.webprocs[id]; p != nil && !p.ended && p.cmd != nil && p.cmd.Process != nil {
			pid = p.cmd.Process.Pid
		}
	default:
		if a := c.appByID(id); a != nil && a.running && a.proc != nil {
			pid = a.proc.Pid
		}
	}
	if pid == 0 {
		return 0, errors.New(who + " is not running")
	}
	raw, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "oom_score_adj"))
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(raw)))
}

// unitPID is the main process of a system service, as systemd has it.
func unitPID(unit string) (int, error) {
	out, said, err := systemctl("show", "-p", "LoadState", "-p", "ActiveState", "-p", "MainPID", unit)
	if off := systemctlOff(out, said, err, "MainPID="); off != "" {
		return 0, errors.New(unit + ": " + off)
	}
	props := unitProps(out)
	if props["LoadState"] == "not-found" {
		return 0, errors.New(unit + ": systemd has no such unit")
	}
	pid, _ := strconv.Atoi(props["MainPID"])
	if pid <= 0 {
		return 0, fmt.Errorf("%s is not running (%s)", unit, props["ActiveState"])
	}
	return pid, nil
}

// Ended by the kernel's OOM killer for the system's memory, not its own
// limit, an app went the way the low-memory killer would have ended it: it
// keeps its tombstone, it is no crash, and it did not go over its limit.
// Its group (memory.events) counts an OOM kill without having reached its
// own limit's OOM; without groups, or a kernel whose groups count only
// their own OOM kills, the kernel's count (/proc/vmstat, 4.13) went up
// while it ran and it died of a SIGKILL the Shell did not send.
func (c *Core) killedForSystemMemory(a *App, err error) bool {
	if a.killed {
		return false
	}
	if c.cg != nil {
		ooms, kills := c.cg.memEvents(a.M.ID)
		if kills > 0 && ooms == 0 {
			return true
		}
	}
	return sigkilled(err) && a.oomKillsAt >= 0 && systemOOMKills() > a.oomKillsAt
}

// systemOOMKills is the kernel's count of OOM kills, -1 without one (tests
// replace it).
var systemOOMKills = func() int64 {
	raw, err := os.ReadFile("/proc/vmstat")
	if err != nil {
		return -1
	}
	for _, l := range strings.Split(string(raw), "\n") {
		if n, ok := strings.CutPrefix(l, "oom_kill "); ok {
			v, err := strconv.ParseInt(n, 10, 64)
			if err == nil {
				return v
			}
		}
	}
	return -1
}

func sigkilled(err error) bool {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return false
	}
	ws, ok := ee.Sys().(syscall.WaitStatus)
	return ok && ws.Signaled() && ws.Signal() == syscall.SIGKILL
}

// KernelOOMKills counts apps the kernel's OOM killer ended for the
// system's memory.
func (c *Core) KernelOOMKills() int { return c.lowMem.kernelKills }
