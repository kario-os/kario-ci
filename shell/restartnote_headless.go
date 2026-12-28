package shell

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/kario-os/kario/hal/lastboot"
)

// The selftest's step for the notice after systemd restarted the Shell
// (restartnote.go):
//
//	shell-stopped <result>   keep a stop of the Shell in this boot as
//	                         phone-display.service's ExecStopPost does, with
//	                         systemd's result (watchdog, core-dump ...); the
//	                         Shell that starts next finds it
//	shell-stopped clear      remove the stops kept and the told mark
func (r *Runner) shellStoppedStep(arg string) error {
	state := r.C.cfg.StateDir
	file := filepath.Join(state, lastboot.Dir, lastboot.ShellFile)
	switch arg {
	case "":
		return errors.New("usage: shell-stopped <result>|clear")
	case "clear":
		for _, p := range []string{file, r.C.restartToldPath()} {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return nil
	}
	if _, err := os.Stat(file); err == nil {
		return fmt.Errorf("%s is there already: a stop this case did not make", file)
	}
	env := map[string]string{"SERVICE_RESULT": arg, "EXIT_CODE": "killed", "EXIT_STATUS": "ABRT"}
	_, _, err := lastboot.ShellStopped(lastboot.Paths{State: state, BootID: bootIDFile}, func(k string) string { return env[k] }, time.Now())
	return err
}
