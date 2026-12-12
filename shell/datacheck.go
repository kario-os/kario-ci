package shell

import (
	"os"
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
	told := c.dataCheckTold()
	if boot, _ := readDataCheckTold(told); boot == d.Boot {
		return
	}
	n := ui.Notification{ID: ui.NotifDataCheck, Title: tr.T("Some files were repaired"),
		Body: tr.T("The phone switched off unexpectedly; its storage was checked and repaired as it started again.")}
	if d.Result == bootstate.Unrepaired {
		n.Title, n.Body = tr.T("The phone's storage has errors"),
			tr.T("The phone switched off unexpectedly, and the check as it started again could not repair its storage. Back up what matters to you.")
	}
	c.log.Printf("storage: the data partition, not unmounted cleanly, was checked as the phone started: %s, %d into lost+found", d.Result, d.Lost)
	line := d.Boot + "\nat=" + strconv.FormatInt(c.now().Unix(), 10) + "\n"
	if err := statefile.Write(told, []byte(line), 0o600); err != nil {
		c.log.Printf("storage: %v", err)
	}
	c.Post(func() {
		if s := c.appByID(healthApp); s != nil {
			c.addNotif(s, n)
		}
	})
}

func (c *Core) dataCheckTold() string {
	return c.toldPath("data-check-told")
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
	if boot, at := readDataCheckTold(c.dataCheckTold()); boot == d.Boot {
		v.At = at
	}
	return v
}
