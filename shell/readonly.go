package shell

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// stateReadOnly: the file system dir is on is mounted read-only (tests
// replace it).
var stateReadOnly = func(dir string) bool {
	var s unix.Statfs_t
	return unix.Statfs(dir, &s) == nil && s.Flags&unix.ST_RDONLY != 0
}

// tellReadOnly: the state directory is on a file system mounted read-only
// (phone-initramfs could mount the data partition only read-only, or on
// A/B not at all, which leaves /var/lib on the read-only root), so nothing
// the phone writes is kept. The log says so at every start, the user is
// told once a boot in Settings' name, and the saves that come back every
// few seconds stop trying (c.readOnly). The mark that the user was told is
// in the run directory: the state directory cannot keep it.
func (c *Core) tellReadOnly() {
	if c.cfg.StateDir == "" || !stateReadOnly(c.cfg.StateDir) {
		return
	}
	c.readOnly.Store(true)
	c.log.Printf("storage: %s is on a file system mounted read-only: nothing the phone writes is kept until it starts with the data partition writable", c.cfg.StateDir)
	boot := bootID()
	if c.cfg.RunDir != "" {
		told := filepath.Join(c.cfg.RunDir, "read-only-told")
		if raw, _ := os.ReadFile(told); strings.TrimSpace(string(raw)) == boot {
			return
		}
		if err := statefile.Write(told, []byte(boot+"\n"), 0o600); err != nil {
			c.log.Printf("storage: %v", err)
		}
	}
	n := ui.Notification{ID: ui.NotifReadOnly, Title: tr.T("The phone cannot save anything"),
		Body: tr.T("Its storage could only be opened read-only as it started: what you change or save now is lost at the next restart. Restart the phone; if this happens again, back up what matters to you.")}
	c.Post(func() {
		if s := c.appByID(healthApp); s != nil {
			c.addNotif(s, n)
		}
	})
}

// userSaves runs f, what the Shell does for the user: a key, a touch, a
// request of the app in front. While the state directory is read-only,
// what f wrote there is lost at the next start, and the user, who saw the
// change made, is told so once a boot (tellLost). The Shell's background
// saves do not run in f, and the regular ones stop trying (c.readOnly).
// A write another goroutine begins while f runs counts as f's: it is lost
// as well.
func (c *Core) userSaves(f func()) {
	if !c.readOnly.Load() {
		f()
		return
	}
	n := statefile.Writes()
	f()
	if statefile.Writes() != n {
		c.tellLost()
	}
}

// tellLost says, in a toast, that a change the user made is not kept; once
// a boot, its mark in the run directory as tellReadOnly's. The toast is
// held: what the change itself shows (an app's own toast, the power
// menu's "Battery saver on") comes right after it, else it would hide it
// at once.
func (c *Core) tellLost() {
	if c.lostSaid {
		return
	}
	c.lostSaid = true
	c.log.Printf("storage: a change made by the user is not kept: %s is read-only", c.cfg.StateDir)
	boot := bootID()
	told := c.toldPath("read-only-lost-told")
	if raw, _ := os.ReadFile(told); strings.TrimSpace(string(raw)) == boot {
		return
	}
	if err := statefile.Write(told, []byte(boot+"\n"), 0o600); err != nil {
		c.log.Printf("storage: %v", err)
	}
	c.holdToast(tr.T("Changes are not kept: the phone's storage is read-only now; they are gone at the next restart"))
}

// toldPath is where a notice told once keeps its mark: the state
// directory, or the run directory while that is read-only.
func (c *Core) toldPath(name string) string {
	if c.readOnly.Load() && c.cfg.RunDir != "" {
		return filepath.Join(c.cfg.RunDir, name)
	}
	return filepath.Join(c.cfg.StateDir, "shell", name)
}
