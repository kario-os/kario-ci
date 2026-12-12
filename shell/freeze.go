package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kario-os/kario/ui"
)

// Background apps are suspended shortly after they leave the screen, the way
// iOS suspends apps and Android freezes cached ones: they get the
// "background" lifecycle message, a grace period to save state, then SIGSTOP.
// Only apps declaring a background mode the system supports keep running:
// VoIP (with its permission), audio while their media plays, or location
// while they watch it, allowed all the time. An app the computer debugs
// stays awake too: a frozen one would not answer its debugger.
// Production uses the cgroup v2 freezer, which also covers child processes.

const defaultFreezeAfter = 10 * time.Second

func (c *Core) runsInBackground(a *App) bool {
	for _, m := range a.M.Background {
		if m == ui.PermVoIP && a.M.Has(ui.PermVoIP) {
			return true
		}
		// Background audio (like iOS): only while its media is playing.
		if m == "audio" && c.appAudioPlaying(a.M.ID) {
			return true
		}
		// Location (iOS's location updates): while it watches the
		// location with the user's leave to have it all the time.
		if m == "location" && c.locKeepsRunning(a) {
			return true
		}
	}
	return false
}

func (c *Core) freezeAfter() time.Duration {
	if c.cfg.FreezeAfter == 0 {
		return defaultFreezeAfter
	}
	return c.cfg.FreezeAfter
}

func (c *Core) freezeIdle() {
	after := c.freezeAfter()
	if after < 0 {
		return
	}
	for _, a := range c.apps {
		if !a.running || a.frozen || a.killed || a == c.fg || a.proc == nil || a.bgSince.IsZero() ||
			time.Since(a.bgSince) < after || a.debugging || c.runsInBackground(a) || c.inCall(a) {
			continue
		}
		if err := c.freezeApp(a, true); err == nil {
			a.frozen = true
			c.log.Printf("froze %s after %s in background", a.M.ID, after)
			c.btSearchEnd(a, "it was frozen")
			c.keepaliveFrozen(a)
		}
	}
}

func (c *Core) thaw(a *App) {
	a.bgSince = time.Time{}
	was := a.frozen
	if a.frozen && a.proc != nil {
		_ = c.freezeApp(a, false)
		c.log.Printf("thawed %s", a.M.ID)
	}
	a.frozen = false
	if was {
		c.netThawed(a)
		c.viewThawed(a)
	}
}

// freezeApp uses the app's cgroup freezer (the whole process tree), or
// SIGSTOP / SIGCONT without one (no cgroups, or a kernel before 5.2): to
// the app's process group, which its children stay in unless they leave.
func (c *Core) freezeApp(a *App, on bool) error {
	c.freezeWeb(a, on)
	if c.cgFreezer() {
		return c.cg.freeze(a.M.ID, on)
	}
	sig := map[bool]syscall.Signal{true: syscall.SIGSTOP, false: syscall.SIGCONT}[on]
	if pg, err := syscall.Getpgid(a.proc.Pid); err == nil && pg == a.proc.Pid {
		return syscall.Kill(-pg, sig)
	}
	return a.proc.Signal(sig)
}

func (c *Core) cgFreezer() bool { return c.cg != nil && c.cg.feat.Freezer }

// inCall: the app has a call going on: a VoIP app's, or the dialer during
// a cellular call (its call screen follows the call in the background, and
// a frozen app's queue would fill up with the call's events).
func (c *Core) inCall(a *App) bool {
	for _, ci := range c.calls {
		if ci.app == a {
			return true
		}
	}
	if a.M.ID == appDialer {
		if len(c.cells) > 0 {
			return true
		}
		if v := a.top(); v != nil && v.S.ID == "call" {
			return true
		}
	}
	return false
}

// procReportLog is how many lines of an app's own log ProcReport shows.
const procReportLog = 6

// ProcReport describes every app process for a failed selftest: whether it
// said hello, what it is executing (still phone-sandbox, or the app),
// where the kernel has it waiting, its jobs, and the last lines of its own
// log (what it did with a job, which the Shell's log does not say).
func (c *Core) ProcReport() []string {
	var out []string
	for _, a := range c.apps {
		if !a.running || a.proc == nil {
			continue
		}
		pid := strconv.Itoa(a.proc.Pid)
		read := func(name string) string {
			raw, err := os.ReadFile("/proc/" + pid + "/" + name)
			if err != nil {
				return "?"
			}
			return strings.TrimSpace(string(raw))
		}
		out = append(out, fmt.Sprintf("%s pid=%s ready=%v frozen=%v up=%s comm=%s wchan=%s", a.M.ID, pid, a.ready, a.frozen,
			time.Since(a.started).Round(time.Millisecond), read("comm"), read("wchan")))
		if !a.ready {
			for _, l := range strings.Split(read("stack"), "\n") {
				out = append(out, "    "+l)
			}
		}
		for _, j := range c.jobs {
			if j.App == a.M.ID {
				out = append(out, fmt.Sprintf("    job %s: runs=%d next=%s retry=%v held=%q", j.ID, j.Runs,
					j.Next.Sub(c.now()).Round(time.Second), j.Retry, j.held))
			}
		}
		for _, l := range logTail(filepath.Join(c.cfg.RunDir, a.M.ID+".log"), procReportLog) {
			if l != "" {
				out = append(out, "    log: "+l)
			}
		}
	}
	return out
}

// KillApp ends an app process at once, the way the kernel's OOM killer
// does (selftest).
func (c *Core) KillApp(id string) error {
	a := c.appByID(id)
	if a == nil || !a.running || a.proc == nil {
		return fmt.Errorf("%s is not running", id)
	}
	a.killed = true
	return a.proc.Kill()
}

// TermApp sends a running app SIGTERM as Shutdown does, thawed first
// (selftest); unlike Shutdown, a non-zero exit after it is a crash.
func (c *Core) TermApp(id string) error {
	a := c.appByID(id)
	if a == nil || !a.running || a.proc == nil {
		return fmt.Errorf("%s is not running", id)
	}
	c.thaw(a)
	return a.proc.Signal(syscall.SIGTERM)
}

// ClearAppData removes a stopped app's data directory, as Android's Clear
// storage does: its next start is that of a new install (selftest).
func (c *Core) ClearAppData(id string) error {
	a := c.appByID(id)
	switch {
	case a == nil:
		return fmt.Errorf("%s is not installed", id)
	case a.running:
		return fmt.Errorf("%s is running", id)
	}
	return os.RemoveAll(filepath.Join(c.cfg.StateDir, "apps", a.M.ID))
}

// EndInBackground ends a background app the way the low-memory killer does,
// so it keeps a tombstone (selftest).
func (c *Core) EndInBackground(id string) error {
	a := c.appByID(id)
	if a == nil || !a.running || a.proc == nil || a == c.fg {
		return fmt.Errorf("%s is not running in the background", id)
	}
	c.stopInBackground(a)
	return nil
}

// SetFreezeAfter overrides the grace period (selftest); negative disables.
func (c *Core) SetFreezeAfter(d time.Duration) { c.cfg.FreezeAfter = d }

// ProcState reports what the kernel says about an app process: "frozen"
// (stopped), "running" or "stopped" (no process).
func (c *Core) ProcState(id string) string {
	a := c.appByID(id)
	if a == nil || !a.running || a.proc == nil {
		return "stopped"
	}
	if c.cgFreezer() {
		if c.cg.frozen(id) {
			return "frozen"
		}
		return "running"
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(a.proc.Pid) + "/stat")
	if err != nil {
		return "stopped"
	}
	s := string(raw)
	if i := strings.LastIndexByte(s, ')'); i >= 0 && i+2 < len(s) && (s[i+2] == 'T' || s[i+2] == 't') {
		return "frozen"
	}
	return "running"
}
