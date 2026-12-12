package shell

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/ota/bootstate"
	"github.com/kario-os/kario/ui"
)

// The boot whose data partition phone-initramfs checked and repaired after
// an unclean shutdown (its data check record names this boot): the shell
// tells the user once, in Settings' name; not again when it restarts in
// the same boot, nor in a later boot. A check that could not repair says
// so; a record of an earlier boot is not told.
func TestDataCheckTold(t *testing.T) {
	const boot = "0b6f1c2e-5d3a-4f7e-9a1b-2c3d4e5f6a7b"
	settings := []*App{{M: &Manifest{ID: healthApp, Name: "Settings"}}}
	quiet := func(c *Core) {
		t.Helper()
		c.apps = settings
		time.Sleep(50 * time.Millisecond)
		for len(c.ev) > 0 {
			(<-c.ev)()
		}
		if n := dataCheckNotice(c); n != nil {
			t.Fatalf("told: %+v", n)
		}
	}
	setBootID(t, boot)
	c := updateCore(t, "true")
	_ = os.WriteFile(filepath.Join(c.update.slots, bootstate.DataCheckFile), []byte("result=repaired\nboot="+boot+"\n"), 0o644)
	c.apps = settings
	c.reportUpdate()
	pumpUntil(t, c, func() bool { return dataCheckNotice(c) != nil })
	if n := dataCheckNotice(c); n.Title != tr.T("Some files were repaired") ||
		n.Body != tr.T("The phone switched off unexpectedly; its storage was checked and repaired as it started again.") {
		t.Fatalf("notified %+v", n)
	}
	quiet(restarted(t, c, ""))
	quiet(restarted(t, c, "1d2c3b4a-0000-4000-8000-000000000001"))

	c = updateCore(t, "true")
	_ = os.WriteFile(filepath.Join(c.update.slots, bootstate.DataCheckFile), []byte("result=unrepaired\nboot="+boot+"\n"), 0o644)
	c.apps = settings
	setBootID(t, boot)
	c.reportUpdate()
	pumpUntil(t, c, func() bool { return dataCheckNotice(c) != nil })
	if n := dataCheckNotice(c); n.Title != tr.T("The phone's storage has errors") {
		t.Fatalf("notified %+v", n)
	}
}

func dataCheckNotice(c *Core) *ui.Notification {
	for _, n := range c.notifs {
		if n.app != nil && n.app.M.ID == healthApp && n.n.ID == ui.NotifDataCheck {
			return &n.n
		}
	}
	return nil
}
