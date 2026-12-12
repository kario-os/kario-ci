package shell

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/kario-os/kario/hal/rtc"
	"github.com/kario-os/kario/ota"
	"github.com/kario-os/kario/statefile"
)

// The Shell's state files (11-platform-architecture.md §17) are written
// whole with statefile.Write; those whose loss would weaken the phone's
// protections with statefile.WriteKeep, which keeps a copy to read when
// the file is damaged. A damaged file without a usable copy is said once
// in the log when it is read, and the Shell goes on from the defaults,
// except where that would hold back less than before (lock.go, minor.go,
// broker.go, install.go, antitheft.go, sandbox.go): there it holds back
// more.

// syncFile makes a file an index is about to name whole on the disk
// (statefile.SyncFile; tests watch it).
var syncFile = statefile.SyncFile

// readState decodes the state file at path into v (statefile.ReadJSON) and
// logs a damaged one. It reports whether v was decoded, from path or from
// its copy; damaged: neither was whole.
func readState(logf func(string, ...any), path string, v any) (ok, damaged bool) {
	bak, err := statefile.ReadJSON(path, v)
	switch {
	case err == nil && bak:
		logf("state: %s was damaged; read the copy kept of it", path)
	case errors.Is(err, statefile.ErrDamaged):
		logf("state: %s: %v; starting from the defaults", path, err)
		return false, true
	}
	return err == nil, false
}

// sweepOldTemps removes, as the Shell starts, the temporary files its state
// files' writers before statefile left when the Shell was killed between
// writing one and renaming it (a power cut, the OOM killer, the watchdog).
// statefile's own sweep does not know these names; the VPN's held the
// WireGuard keys, anti-theft's the account's token.
func (c *Core) sweepOldTemps(start time.Time) {
	shell := filepath.Join(c.cfg.StateDir, "shell")
	old := []statefile.Old{
		{Dir: shell, Name: ".vpn-*"},
		{Dir: c.cfg.PersistDir, Name: "antitheft.json.tmp"},
		{Dir: c.cfg.PersistDir, Name: rtc.OffsetFile + ".tmp"},
		{Dir: shell, Name: ota.HolidaysFile + ".tmp"},
		{Dir: shell, Name: "netloc.json.tmp"},
		{Dir: filepath.Join(shell, "gnss"), Name: "assist-????????????.bin.tmp"},
		{Dir: filepath.Join(c.cfg.StateDir, "trust"), Name: devStoreName + ".pub.new"},
	}
	caches := filepath.Join(c.cfg.StateDir, jsCacheDir)
	ents, _ := os.ReadDir(caches)
	for _, e := range ents {
		if e.IsDir() {
			d := filepath.Join(caches, e.Name())
			old = append(old, statefile.Old{Dir: d, Name: jsCacheFile + ".new"}, statefile.Old{Dir: d, Name: jsCacheRecord + ".new"})
		}
	}
	statefile.SweepOld(start, c.log.Printf, old...)
}
