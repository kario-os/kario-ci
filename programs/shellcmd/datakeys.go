package shellcmd

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/wipe"
)

// bootState is the early boot of the Shell's own state directory, before
// its services start, as a phone's systemd runs it before the units of
// the state directory: the wipe a factory reset asked for
// (phone-wipe.service; with crypt, the list's directories beside the
// state directory too), and on a board whose data is encrypted (crypt,
// --crypt) phone-datakeys after it (phone-datakeys.service), which a
// restart's power-off (rebooted) comes before, taking the classes' keys
// out of the kernel (phone-datakeys stop). Whether the wipe erased the
// state; a unit phone-datakeys held back is an error, as that service
// would not start on the phone.
func bootState(bin, crypt, runDir, stateDir, persistDir string, rebooted bool, out io.Writer) (bool, error) {
	if crypt != "" && rebooted {
		if err := dataKeys(bin, "stop", crypt, runDir, stateDir, persistDir, out); err != nil {
			return false, err
		}
	}
	did, err := wipe.Boot(stateDir, persistDir)
	if err != nil {
		return did, fmt.Errorf("factory reset: %w", err)
	}
	if crypt == "" {
		return did, nil
	}
	// phone-datakeys made the list's directories beside the state
	// directory, which keep the destroyed keys' policies: phone-wipe.service
	// removes them on a phone (/var/lib/iwd, /var/lib/bluetooth).
	for _, d := range datacrypt.Classes() {
		rel, beside := strings.CutPrefix(d.Path, "../")
		if !did || !beside || d.Class == datacrypt.None {
			continue
		}
		if err := os.RemoveAll(filepath.Join(filepath.Dir(stateDir), rel)); err != nil {
			return did, fmt.Errorf("factory reset: %w", err)
		}
	}
	if err := dataKeys(bin, "start", crypt, runDir, stateDir, persistDir, out); err != nil {
		return did, err
	}
	var held []string
	dir := datacrypt.HeldDir(runDir)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		why, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		held = append(held, e.Name()+" ("+strings.TrimSpace(string(why))+")")
	}
	if len(held) > 0 {
		return did, fmt.Errorf("phone-datakeys held back %s", strings.Join(held, ", "))
	}
	return did, nil
}

// dataKeys runs bin's phone-datakeys cmd on the state directory, what it
// says to out.
func dataKeys(bin, cmd, crypt, runDir, stateDir, persistDir string, out io.Writer) error {
	c := exec.Command(filepath.Join(bin, "phone-datakeys"), cmd, "--crypt", crypt, "--state-dir", stateDir, "--run-dir", runDir, "--persist-dir", persistDir)
	c.Stdout, c.Stderr = out, out
	if err := c.Run(); err != nil {
		return fmt.Errorf("phone-datakeys %s: %w", cmd, err)
	}
	return nil
}
