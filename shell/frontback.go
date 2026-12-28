package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// After a restart that kept the apps (systemd's fd store after a crash, an
// in-place restart), the app the user was in comes back in front on its
// page, as if nothing had happened. The Shell keeps that app (the one in
// front, or the one a secure lock hides) in <run dir>/shell-front.json as
// it changes; the next Shell, once it has taken that very process over
// (the same id and pid), brings it back when the app's first page after
// the resync is in, or frontWait after the take-over without it: the
// order in which the apps answer does not matter. With a PIN the start is
// locked (startLock): the app waits behind the lock screen and the unlock
// gives it back. Not taken over (it ended with the old Shell, a reboot),
// or the screen changed in the meantime (another app or a system screen
// came up, the setup wizard), the start's screen stays.

const frontFile = "shell-front.json"

// frontWait: how long the next Shell waits for the app's page before it
// brings the app back without it (stretched by holdScale where everything
// runs slower); a var for the tests.
var frontWait = 3 * time.Second

// frontRecord is the app the user is in and its process; empty for the
// system's screens.
type frontRecord struct {
	App string `json:"app,omitempty"`
	Pid int    `json:"pid,omitempty"`
}

// frontState: written, the record as last written or read; taken: this
// Shell has read it (at its first take-over: later ones would find its
// own); app, the app taken over that is to come back (pid its process),
// since when.
type frontState struct {
	written frontRecord
	taken   bool
	app     *App
	pid     int
	since   time.Time
}

func (c *Core) frontPath() string { return filepath.Join(c.cfg.RunDir, frontFile) }

// userFront is the app the user is in: the one in front, or the one a
// lock hides (lockNow's behind).
func (c *Core) userFront() frontRecord {
	a := c.fg
	if a == nil && c.keylock {
		a = c.lock.behind
	}
	if a == nil || !a.running || a.proc == nil {
		return frontRecord{}
	}
	return frontRecord{App: a.M.ID, Pid: a.proc.Pid}
}

// recordFront writes the app the user is in for the next Shell, when it
// changed. On the loop and not synced: the run directory is a tmpfs on a
// phone, gone at the next boot with the apps it names, and a record a
// crash cut short reads as none.
func (c *Core) recordFront() {
	if c.cfg.RunDir == "" {
		return
	}
	r := c.userFront()
	if r == c.front.written {
		return
	}
	c.front.written = r
	raw, _ := json.Marshal(r)
	if err := os.WriteFile(c.frontPath(), raw, 0o600); err != nil {
		c.log.Printf("front: %v", err)
	}
}

// takeFront, at the take-over (Adopt), finds the app the previous Shell
// had the user in among those taken over.
func (c *Core) takeFront() {
	if c.cfg.RunDir == "" || c.front.taken {
		return
	}
	c.front.taken = true
	var r frontRecord
	if raw, err := os.ReadFile(c.frontPath()); err != nil || json.Unmarshal(raw, &r) != nil {
		return
	}
	c.front.written = r
	if r.App == "" {
		return
	}
	a := c.appByID(r.App)
	if a == nil || !a.adopted || !a.running || a.proc == nil || a.proc.Pid != r.Pid {
		c.log.Printf("front: %s pid=%d, in front before the restart, was not taken over", r.App, r.Pid)
		c.recordFront()
		return
	}
	c.front.app, c.front.pid, c.front.since = a, r.Pid, time.Now()
	c.log.Printf("front: %s was in front before the restart; it comes back with its page", a.M.ID)
}

// frontBack brings the app taken over back once its page is in or
// frontWait has passed; at each page an app sends and at each tick.
func (c *Core) frontBack() {
	a := c.front.app
	if a == nil || len(a.stack) == 0 && time.Since(c.front.since) < frontWait*time.Duration(max(1, c.holdScale)) {
		return
	}
	c.front.app = nil
	top := c.sys.top()
	switch {
	case !a.running || !a.adopted || a.ending || a.killed || a.proc == nil || a.proc.Pid != c.front.pid:
		c.log.Printf("front: %s ended before it came back", a.M.ID)
	case c.secureLocked():
		if c.lock.behind == nil {
			c.lock.behind = a
		}
		c.log.Printf("front: %s back behind the lock", a.M.ID)
	case c.fg != nil || len(c.sys.stack) != 1 || top == nil || top.S.ID != "sys.idle":
		c.log.Printf("front: %s stays behind: the screen changed after the restart", a.M.ID)
	default:
		c.log.Printf("front: %s back in front (its page %v)", a.M.ID, len(a.stack) > 0)
		c.Launch(a, "")
	}
	c.recordFront()
}
