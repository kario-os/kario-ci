package shell

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kario-os/kario/ota/bootstate"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// tellDataCheck: phone-initramfs checked the data partition this boot
// after an unclean shutdown, and the check repaired files or could not
// repair it (bootstate.DataCheck). The user is told once, in Settings'
// name: a restart of the shell in the same boot does not tell again, nor
// does a later boot. Settings › My device › Storage shows the same
// (dataCheckView), with the time it was told.
func (c *Core) tellDataCheck() {
	d, ok := bootstate.ReadDataCheck(c.update.slots)
	if !ok || d.Boot != bootID() {
		return
	}
	if _, told := c.dataCheckToldAt(d.Boot); told {
		return
	}
	n := ui.Notification{ID: ui.NotifDataCheck, Title: tr.T("Some files were repaired"),
		Body: tr.T("The phone switched off unexpectedly; its storage was checked and repaired as it started again.")}
	if d.Result == bootstate.Unrepaired {
		n.Title, n.Body = tr.T("The phone's storage has errors"),
			tr.T("The phone switched off unexpectedly, and the check as it started again could not repair its storage. Back up what matters to you.")
	}
	c.log.Printf("storage: the data partition, not unmounted cleanly, was checked as the phone started: %s, %d into lost+found", d.Result, d.Lost)
	c.markDataCheckTold(d.Boot + "\nat=" + strconv.FormatInt(c.now().Unix(), 10) + "\n")
	c.Post(func() {
		if s := c.appByID(healthApp); s != nil {
			c.addNotif(s, n)
		}
	})
}

// tellRemade: phone-keystored made the device key anew where there had
// been one (keystore.RemadePath: a repair of the data partition cleared
// the keystore's files), id the device's new ID. The user is told once,
// in Settings' name, by the ID in the mark: a restart of the Shell does
// not tell again, nor does a later boot; a key made anew again does.
func (c *Core) tellRemade(id string) {
	told := c.toldPath("identity-told")
	if raw, _ := os.ReadFile(told); id == "" || strings.TrimSpace(string(raw)) == id {
		return
	}
	s := c.appByID(healthApp)
	if s == nil {
		return
	}
	c.log.Printf("keystore: the device key was made anew where there had been one: the device's ID is now %s, its keys and certificates new", id)
	if err := statefile.Write(told, []byte(id+"\n"), 0o600); err != nil {
		c.log.Printf("keystore: %v", err)
	}
	c.addNotif(s, ui.Notification{ID: ui.NotifIdentity, Title: tr.T("The device's keys and certificates were made anew"),
		Body: tr.T("The old ones were lost when the phone's storage was repaired. Services that knew this phone by them may ask you to sign in again.")})
}

// writeDataCheckTold writes the mark that the check was told (tests fill
// the disk).
var writeDataCheckTold = statefile.Write

// markDataCheckTold keeps the mark that this boot's check was told: in the
// state directory, for later boots' Settings, or, where the data partition
// cannot take it (full), in the run directory, which the boot keeps.
func (c *Core) markDataCheckTold(line string) {
	told := c.dataCheckTold()
	err := writeDataCheckTold(told, []byte(line), 0o600)
	if run := c.dataCheckToldRun(); err != nil && run != "" && run != told {
		c.log.Printf("storage: %v; the mark goes into %s", err, run)
		err = writeDataCheckTold(run, []byte(line), 0o600)
	}
	if err != nil {
		c.log.Printf("storage: %v", err)
	}
}

func (c *Core) dataCheckTold() string {
	return c.toldPath("data-check-told")
}

func (c *Core) dataCheckToldRun() string {
	if c.cfg.RunDir == "" {
		return ""
	}
	return filepath.Join(c.cfg.RunDir, "data-check-told")
}

// dataCheckToldAt: whether the user was told of boot's check, by the mark
// in the state directory or the one in the run directory, and when (as
// readDataCheckTold).
func (c *Core) dataCheckToldAt(boot string) (int64, bool) {
	for _, path := range []string{c.dataCheckTold(), c.dataCheckToldRun()} {
		if path == "" {
			continue
		}
		if b, at := readDataCheckTold(path); b == boot {
			return at, true
		}
	}
	return 0, false
}

// readDataCheckTold: the boot whose check was told, and when (Unix
// seconds; 0 in a mark from before the time was kept).
func readDataCheckTold(path string) (string, int64) {
	raw, _ := os.ReadFile(path)
	boot, rest, _ := strings.Cut(string(raw), "\n")
	at, _ := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(rest, "at=")), 10, 64)
	return strings.TrimSpace(boot), at
}

// dataCheckInfo is settings.get's storage.data_check: the last check of
// the data partition that repaired files or could not repair it. At is
// when the user was told (Unix seconds, 0 not known), Lost how many files
// and directories went into lost+found (-1 not known).
type dataCheckInfo struct {
	Result string `json:"result"`
	At     int64  `json:"at"`
	Lost   int    `json:"lost"`
}

func (c *Core) dataCheckView() *dataCheckInfo {
	if c.update.slots == "" {
		return nil
	}
	d, ok := bootstate.ReadDataCheck(c.update.slots)
	if !ok {
		return nil
	}
	v := &dataCheckInfo{Result: d.Result, Lost: d.Lost}
	v.At, _ = c.dataCheckToldAt(d.Boot)
	return v
}
