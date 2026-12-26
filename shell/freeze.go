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
// stays awake too: a frozen one would not answer its debugger; so does one
// in a call, or whose call rings on the incoming-call screen.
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
			time.Since(a.bgSince) < after || a.debugging || c.runsInBackground(a) || c.inCall(a) || c.voipRinging(a) {
			continue
		}
		if err := c.freezeApp(a, true); err == nil {
			a.frozen = true
			how := after.String() + " in background"
			if a.bgWhy != "" {
				how = a.bgWhy
			}
			a.bgWhy = ""
			c.log.Printf("froze %s after %s", a.M.ID, how)
			c.btSearchEnd(a, "it was frozen")
			c.keepaliveFrozen(a)
		}
	}
}

func (c *Core) thaw(a *App) {
	a.bgSince, a.bgWhy = time.Time{}, ""
	if !a.frozen {
		return
	}
	if a.proc != nil && !c.thawApp(a, "thawed "+a.M.ID) {
		return
	}
	a.frozen = false
	c.netThawed(a)
	c.viewThawed(a)
}

// thawApp lets a frozen app's process run again and logs line. A thaw that
// fails (the group's cgroup.freeze or the SIGCONT refused) is tried once
// more; an app still stopped after that is killed at once, keeping its
// tombstone as the low-memory killer's ends do, and stays frozen until it
// has exited: counted as running, it would get the not-responding dialog
// on the screen or be ended once its queue filled, with nothing saying
// why. One being ended already is left to its end's kill.
func (c *Core) thawApp(a *App, line string) bool {
	err := c.freezeApp(a, false)
	if err != nil {
		c.log.Printf("%s: thawing it failed (%v); trying once more", a.M.ID, err)
		err = c.freezeApp(a, false)
	}
	switch {
	case err == nil:
		c.log.Print(line)
		return true
	case a.killed:
		c.log.Printf("%s: thawing it failed again (%v); it is being ended", a.M.ID, err)
	default:
		c.log.Printf("%s: thawing it failed again (%v); it cannot run, ending it (tombstone)", a.M.ID, err)
		a.ending = true
		c.kill(a)
	}
	return false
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

// voipRinging: one of the app's incoming-call screens is up (voipRingMax
// at most). It is kept as Android keeps an app whose self-managed call
// rings: not frozen, not ended for its background CPU nor by the
// low-memory killer, after the background apps for the kernel's OOM
// killer. The guard's limits and its own memory limit (memstall.go) still
// end it. Not inCall: an app in a call may record in the background
// (audio.go), one whose call only rings may not.
func (c *Core) voipRinging(a *App) bool {
	for _, o := range c.overlays {
		if in, ok := o.(*incomingOverlay); ok && in.app == a {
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

// FrontStart says, for a failed selftest, how far the app in front without
// a page of its own (its screen saying it is starting) has got: no process
// and none on its way (then also its last start's error and the last lines
// of its own log, where phone-sandbox says why it refused a start, which
// ProcReport shows only for a running app), its old process still ending,
// held for an install or a backup, started with no hello yet, or ready and
// resting (guard.go) or not. nil when the app in front has a page, or no
// app is in front.
func (c *Core) FrontStart() []string {
	a := c.fg
	if a == nil || a.top() != nil {
		return nil
	}
	pid := 0
	if a.proc != nil {
		pid = a.proc.Pid
	}
	now := time.Now()
	s := a.M.ID + " in front without a page: "
	switch {
	case a.running && a.relaunch:
		return []string{s + fmt.Sprintf("its old process (pid %d) is being ended; it starts again once that has exited", pid)}
	case !a.running && c.pkgs.held == a:
		return []string{s + "no process: held while its code is replaced or its data backed up"}
	case !a.running:
		s += "no process and none on its way; "
		if a.exited.IsZero() {
			s += "it never ran"
		} else {
			s += fmt.Sprintf("the last one exited %s ago (%s)", now.Sub(a.exited).Round(time.Millisecond), a.exitedHow)
		}
		if !a.spawnFailed.IsZero() {
			s += fmt.Sprintf("; its last start failed %s ago: %s", now.Sub(a.spawnFailed).Round(time.Millisecond), a.spawnErr)
		}
		out := []string{s}
		for _, l := range logTail(filepath.Join(c.cfg.RunDir, a.M.ID+".log"), procReportLog) {
			if l != "" {
				out = append(out, "    log: "+l)
			}
		}
		return out
	case !a.ready:
		return []string{s + fmt.Sprintf("started %s ago (pid %d), no hello yet", now.Sub(a.started).Round(time.Millisecond), pid)}
	case a.heldUntil.Load() > now.UnixNano():
		return []string{s + fmt.Sprintf("ready (pid %d), its messages rested for another %s", pid, time.Unix(0, a.heldUntil.Load()).Sub(now).Round(time.Millisecond))}
	}
	return []string{s + fmt.Sprintf("ready (pid %d), started %s ago, no page sent yet", pid, now.Sub(a.started).Round(time.Millisecond))}
}

// KillApp ends an app process at once, the way the kernel's OOM killer
// does (selftest). A process already gone, its exit not yet taken in
// (os.ErrProcessDone), is not marked killed: its exit says how it went, a
// crash or an end for memory.
func (c *Core) KillApp(id string) error {
	a := c.appByID(id)
	if a == nil || !a.running || a.proc == nil {
		return fmt.Errorf("%s is not running", id)
	}
	if err := a.proc.Kill(); err != nil {
		return err
	}
	a.killed = true
	return nil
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
	c.endForMemory(a, "the selftest's lowmem-kill")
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
