package lastboot

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// The Shell's restarts within a boot: phone-display.service's
// ExecStopPost runs phone-lastboot shell-stopped each time the Shell
// stops, and a stop systemd took for a failure (its watchdog, a signal, a
// crash) is kept in ShellFile beside File; a clean stop (shutdown,
// systemctl restart) is not. The next Shell reads it as it starts.
const (
	// ShellFile holds the Shell's last stops that systemd took for a
	// failure, newest first.
	ShellFile = "shell.json"
	// ShellKeep: the stops kept; older ones go.
	ShellKeep = 4
)

// The results systemd gives a stop ($SERVICE_RESULT) that matter here.
const (
	ShellClean    = "success"
	ShellWatchdog = "watchdog"
)

// ShellStop is one stop of the Shell that systemd took for a failure.
type ShellStop struct {
	// Boot is the boot id of the boot it stopped in.
	Boot string `json:"boot"`
	// Result is systemd's $SERVICE_RESULT (watchdog, signal, core-dump,
	// exit-code, timeout, oom-kill ...); Code and Status how the process
	// ended ($EXIT_CODE: exited, killed, dumped; $EXIT_STATUS: its exit
	// status or signal, "ABRT").
	Result string    `json:"result"`
	Code   string    `json:"code,omitempty"`
	Status string    `json:"status,omitempty"`
	Time   time.Time `json:"time"`
}

// ShellStops is ShellFile.
type ShellStops struct {
	Stops []ShellStop `json:"stops"`
}

// ReadShellStops is the Shell's stops kept in stateDir, newest first; nil
// when there are none, the file does not read or the crash store is
// locked.
func ReadShellStops(stateDir string) []ShellStop {
	var s ShellStops
	if Locked(stateDir) {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, Dir, ShellFile))
	if err != nil || json.Unmarshal(raw, &s) != nil {
		return nil
	}
	return s.Stops
}

// ShellStopped keeps the Shell's stop that env describes as systemd gives
// it to ExecStopPost; false for a clean stop or none (not under systemd),
// which keeps nothing. With the crash store locked it keeps nothing and
// says statefile.ErrLocked: the stops kept there would read as none.
//
// Written as systemd restarts the Shell, which waits for it: renamed into
// place without fsync, so a power cut may lose it, but then the boot it
// names is gone and with it the only reader that tells the user.
func ShellStopped(p Paths, env func(string) string, now time.Time) (ShellStop, bool, error) {
	result := env("SERVICE_RESULT")
	if result == "" || result == ShellClean {
		return ShellStop{}, false, nil
	}
	if Locked(p.State) {
		return ShellStop{}, false, lockedErr(p.State)
	}
	boot, err := p.bootID()
	if err != nil {
		return ShellStop{}, false, err
	}
	s := ShellStop{Boot: boot, Result: result, Code: env("EXIT_CODE"), Status: env("EXIT_STATUS"), Time: now.UTC()}
	stops := append([]ShellStop{s}, ReadShellStops(p.State)...)
	raw, _ := json.MarshalIndent(ShellStops{Stops: stops[:min(len(stops), ShellKeep)]}, "", "  ")
	return s, true, renameInto(filepath.Join(p.State, Dir, ShellFile), append(raw, '\n'))
}

// renameInto replaces path with raw through a temporary file beside it,
// without the syncs statefile.Write does; the temporary files a writer
// killed in mid-write left go first.
func renameInto(path string, raw []byte) error {
	dir, base := filepath.Dir(path), filepath.Base(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	left, _ := filepath.Glob(filepath.Join(dir, "."+base+".*.tmp"))
	for _, l := range left {
		_ = os.Remove(l)
	}
	f, err := os.CreateTemp(dir, "."+base+".*.tmp")
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// LastShellStop is the Shell's newest stop kept in stateDir; false when
// there is none or it is not of boot.
func LastShellStop(stateDir, boot string) (ShellStop, bool) {
	stops := ReadShellStops(stateDir)
	if len(stops) == 0 || boot == "" || stops[0].Boot != boot {
		return ShellStop{}, false
	}
	return stops[0], true
}
