package shell

import (
	"errors"
	"fmt"
	"syscall"
)

// The services bluetoothd and iwd run as.
const (
	bluezUnit = "bluetooth.service"
	iwdUnit   = "iwd.service"
)

// btKill is the step bt-kill: bluetoothd ends abruptly, as a crash or the
// kernel's OOM killer ends it, and the step goes on once systemd's next
// one has BlueZ's name.
func (r *Runner) btKill() error {
	b, ok := r.C.bt.(*bluezRadio)
	if !ok {
		return errors.New("bt-kill: Bluetooth here is not BlueZ")
	}
	return r.unitKill("bluetoothd", bluezUnit, func() bool { return nameOwned(b.bus, bluezName) })
}

// wifiKill is the step wifi-kill: the same for iwd and its name.
func (r *Runner) wifiKill() error {
	w, ok := r.C.wifi.(*iwdRadio)
	if !ok {
		return errors.New("wifi-kill: Wi-Fi here is not iwd")
	}
	return r.unitKill("iwd", iwdUnit, func() bool { return nameOwned(w.bus, iwdName) })
}

// unitKill sends SIGKILL to systemd's main process of unit (daemon's) and
// waits until a new main process runs and owned says it has its bus name;
// what the Shell does with it is the case's to wait for (shell-log).
func (r *Runner) unitKill(daemon, unit string, owned func() bool) error {
	old, err := unitPID(unit)
	if err != nil {
		return fmt.Errorf("%s: %w", daemon, err)
	}
	if err := syscall.Kill(old, syscall.SIGKILL); err != nil {
		return fmt.Errorf("%s (process %d): %w", daemon, old, err)
	}
	now := 0
	if _, ok := r.waitFor(func(string) bool {
		p, err := unitPID(unit)
		now = p
		return err == nil && p != old && owned()
	}, 15000); !ok {
		return fmt.Errorf("%s (process %d) did not come back", daemon, old)
	}
	fmt.Fprintf(r.Out, "PHONE-SVC-KILLED %s (pid %d → %d)\n", daemon, old, now)
	return nil
}
