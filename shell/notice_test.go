package shell

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/ota/bootstate"
	"github.com/kario-os/kario/ui"
)

// A notice in Settings' name badges Settings until the user reads it:
// opened from the centre, cleared, or Settings showing its page by any
// way (here, the data check's notice and the plan's, read on Settings ›
// My device › Storage and Settings › Data usage); the menu's root page
// reads none. A notice of a state that goes on (an app using the
// location in the background) counts in no badge and stays.
func TestNoticeReadOnItsPage(t *testing.T) {
	s := settingsApp()
	c := &Core{log: log.New(io.Discard, "", 0), apps: []*App{s}}
	c.addNotif(s, ui.Notification{ID: ui.NotifDataCheck, Title: "Some files were repaired"})
	c.addNotif(s, ui.Notification{ID: ui.NotifDataUsage, Title: "Data plan"})
	c.notifs = append(c.notifs, &notif{app: s, seen: true, ongoing: true,
		n: ui.Notification{ID: ui.NotifBgLocationUse + ":com.example.maps", Title: "Maps"}})
	if u := c.unread(s); u != 2 {
		t.Fatalf("badge %d, want 2", u)
	}
	c.fg = s
	page := func(m string, id string) {
		t.Helper()
		c.appMsg(s, ui.Msg{T: m, Screen: &ui.Screen{ID: id, Title: id}})
	}
	page(ui.MsgReset, "root")
	if u := c.unread(s); u != 2 {
		t.Fatalf("on Settings' root the badge is %d, want 2", u)
	}
	page(ui.MsgPush, "storage")
	if u := c.unread(s); u != 1 || len(c.notifs) != 2 || c.notifs[0].n.ID != ui.NotifDataUsage {
		t.Fatalf("after Storage's page: badge %d, %d notices, the first %s", u, len(c.notifs), c.notifs[0].n.ID)
	}
	c.fg = nil
	page(ui.MsgPush, "traffic")
	if u := c.unread(s); u != 1 {
		t.Fatalf("Settings in the background read the plan's notice: badge %d", u)
	}
	c.fg = s
	c.screen.off = true
	page(ui.MsgPush, "traffic")
	if u := c.unread(s); u != 1 {
		t.Fatalf("read with the screen off: badge %d", u)
	}
	c.screen.off = false
	page(ui.MsgReset, "traffic")
	page(ui.MsgPush, "location")
	if u := c.unread(s); u != 0 || len(c.notifs) != 1 || !c.notifs[0].ongoing {
		t.Fatalf("after Data usage and Location: badge %d, %d notices", u, len(c.notifs))
	}
}

// Every notice the system posts in Settings' name leads to a page of
// Settings (apps/settings openNotif opens the same IDs).
func TestEveryNoticeHasAPage(t *testing.T) {
	for _, id := range []string{ui.NotifDataCheck, ui.NotifIdentity, ui.NotifStorage, ui.NotifDataUsage, ui.NotifAppDataLimit + ":com.example.maps",
		ui.NotifHotspotLimit, ui.NotifDataRoaming, ui.NotifSystemUpdate, ui.NotifReports, ui.NotifUnusedPerms,
		ui.NotifBgLocation, ui.NotifSOSLocation, familyNotif, familyLocNotif, askNotifID("ask-0123456789abcdef")} {
		if noticePage(id) == "" {
			t.Errorf("%s leads nowhere", id)
		}
	}
	if p := noticePage(ui.NotifAppDataLimit + ":com.example.maps"); p != "appdata:com.example.maps" {
		t.Errorf("an app's data limit leads to %s", p)
	}
}

// Settings › Storage's data check: the last check that repaired files or
// could not repair it, with how many went into lost+found and when the
// user was told; still there in a later boot, gone with no record.
func TestDataCheckView(t *testing.T) {
	const boot = "0b6f1c2e-5d3a-4f7e-9a1b-2c3d4e5f6a7b"
	setBootID(t, boot)
	c := updateCore(t, "true")
	if v := c.storageView(); v.DataCheck != nil {
		t.Fatalf("no record: %+v", v.DataCheck)
	}
	at := time.Date(2026, 12, 6, 0, 20, 0, 0, time.UTC)
	c.clockSkew = time.Until(at)
	_ = os.WriteFile(filepath.Join(c.update.slots, bootstate.DataCheckFile), []byte("result=repaired\nboot="+boot+"\nlost=2\n"), 0o644)
	c.apps = []*App{{M: &Manifest{ID: healthApp, Name: "Settings"}}}
	c.tellDataCheck()
	v := c.storageView()
	if v.DataCheck == nil || v.DataCheck.Result != bootstate.Repaired || v.DataCheck.Lost != 2 || v.Total == 0 ||
		v.DataCheck.At < at.Unix()-2 || v.DataCheck.At > at.Unix()+2 {
		t.Fatalf("told: %+v %+v", v, v.DataCheck)
	}
	told := v.DataCheck.At
	c2 := restarted(t, c, "1d2c3b4a-0000-4000-8000-000000000001")
	if v := c2.storageView(); v.DataCheck == nil || v.DataCheck.At != told || v.DataCheck.Lost != 2 {
		t.Fatalf("a later boot: %+v", v.DataCheck)
	}
	// A mark from before the time was kept, a record from before lost was.
	_ = os.WriteFile(c.dataCheckTold(), []byte(boot+"\n"), 0o600)
	_ = os.WriteFile(filepath.Join(c.update.slots, bootstate.DataCheckFile), []byte("result=unrepaired\nboot="+boot+"\n"), 0o644)
	if v := c2.storageView(); v.DataCheck == nil || *v.DataCheck != (dataCheckInfo{Result: bootstate.Unrepaired, Lost: -1}) {
		t.Fatalf("older files: %+v", v.DataCheck)
	}
	setBootID(t, boot)
	c3 := updateCore(t, "true")
	c3.cfg.StateDir, c3.update.slots = c.cfg.StateDir, c.update.slots
	c3.apps = c.apps
	c3.tellDataCheck()
	if len(c3.ev) != 0 {
		t.Fatal("the old mark's boot told again")
	}
}
