package shell

import (
	"strings"

	"github.com/kario-os/kario/ui"
)

// The system's notices in Settings' name each lead to the page of Settings
// that shows the same fact (apps/settings openNotif opens it). Once that
// page is in front, the user has read the notice: it leaves the centre as
// if opened, so Settings' badge (unread) does not stay behind with nothing
// in Settings to explain it. A notice of a state that goes on (an app
// using the location in the background, with its Stop) stays while the
// state lasts and counts in no badge.

// noticePage is the Settings page notice id leads to, "" for none.
func noticePage(id string) string {
	if app, ok := strings.CutPrefix(id, ui.NotifAppDataLimit+":"); ok {
		return "appdata:" + app
	}
	if strings.HasPrefix(id, ui.NotifPurchaseAsk+":") {
		return "minor-asks"
	}
	switch id {
	case ui.NotifDataCheck, ui.NotifStorage, ui.NotifIdentity:
		return "storage"
	case ui.NotifDataUsage:
		return "traffic"
	case ui.NotifHotspotLimit:
		return "hotspot"
	case ui.NotifDataRoaming:
		return "g.mobile"
	case ui.NotifSystemUpdate:
		return "update"
	case ui.NotifReports:
		return "reports"
	case ui.NotifUnusedPerms:
		return "perms"
	case ui.NotifBgLocation, ui.NotifSOSLocation:
		return "location"
	case familyNotif, familyLocNotif:
		return "minor"
	}
	return ""
}

// noticesRead: Settings, in front on a lit screen, shows a page notices of
// its lead to; they leave the centre.
func (c *Core) noticesRead(a *App) {
	if a == nil || a != c.fg || a.M.ID != healthApp || c.screen.off {
		return
	}
	v := a.top()
	if v == nil {
		return
	}
	out, read := c.notifs[:0], false
	for _, n := range c.notifs {
		if n.app == a && !n.ongoing && noticePage(n.n.ID) == v.S.ID {
			c.log.Printf("notice %s read on Settings' page %s", n.n.ID, v.S.ID)
			read = true
			continue
		}
		out = append(out, n)
	}
	c.notifs = out
	if read {
		c.updateLight()
	}
}
