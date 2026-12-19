package shell

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/hal/lastboot"
	"github.com/kario-os/kario/statefile"
)

// After systemd restarted the Shell for a failure (its watchdog: a loop
// held up for WatchdogSec, loopwatch.go; a crash), the new Shell says so
// once: phone-display.service's ExecStopPost keeps the stop in the crash
// store (hal/lastboot's ShellStopped), the Shell reads it as it starts
// and, when it is of this boot and not told yet, shows a short notice
// once the boot animation is over and the screen is on, on the lock
// screen or the standby screen as the start left it, or over the app
// the user was in once it is back (frontback.go). The stop told is
// kept in <state dir>/shell/shell-restart-told, so a later restart in the
// same boot without a failure (an update's) does not tell it again.

func (c *Core) restartToldPath() string {
	return filepath.Join(c.cfg.StateDir, "shell", "shell-restart-told")
}

// readShellRestart is the start's part: the stop that systemd restarted
// the Shell after, when this boot's and not told, is marked told (before
// the loop runs: the mark's fsync stays off it) and its notice kept for
// tellShellRestart.
func (c *Core) readShellRestart() {
	if c.cfg.StateDir != "" && lastboot.Locked(c.cfg.StateDir) {
		c.log.Printf("restart: %s is locked; a restart after a failure is not told", filepath.Join(c.cfg.StateDir, lastboot.Dir))
		return
	}
	s, ok := lastboot.LastShellStop(c.cfg.StateDir, bootID())
	if !ok {
		return
	}
	mark := s.Boot + " " + s.Time.UTC().Format(time.RFC3339Nano)
	path := c.restartToldPath()
	if raw, _ := os.ReadFile(path); strings.TrimSpace(string(raw)) == mark {
		return
	}
	c.log.Printf("restart: systemd restarted the Shell after it stopped at %s: %s (%s %s)", s.Time.Format(time.RFC3339), s.Result, s.Code, s.Status)
	if err := statefile.Write(path, []byte(mark+"\n"), 0o600); err != nil {
		c.log.Printf("restart: %v", err)
	}
	c.restartNote = tr.T("The system quit unexpectedly and has been restarted")
	if s.Result == lastboot.ShellWatchdog {
		c.restartNote = tr.T("The system stopped responding and has been restarted")
	}
}

// tellShellRestart shows the start's notice once the lock screen, the
// standby screen or the app brought back is up and lit; on the loop.
func (c *Core) tellShellRestart() {
	if c.restartNote == "" || c.BootProgress() >= 0 || c.screen.off || c.front.app != nil {
		return
	}
	c.log.Printf("restart: told: %s", c.restartNote)
	c.showToast(c.restartNote)
	c.restartNote = ""
}
