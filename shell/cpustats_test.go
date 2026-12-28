package shell

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

func TestProcCPU(t *testing.T) {
	stat := "4242 (phone-app (x) y) S 1 4242 4242 0 -1 4194560 1200 0 0 0 250 75 40 2 20 0 9 0 1000 123456 789 18446744073709551615"
	got, ok := procCPU(stat)
	if !ok || got != 3250*time.Millisecond {
		t.Fatalf("procCPU = %v, %v; want 3.25s", got, ok)
	}
	if got, ok := procChildCPU(stat); !ok || got != 420*time.Millisecond {
		t.Fatalf("procChildCPU = %v, %v; want 420ms", got, ok)
	}
	if _, ok := procCPU("4242 (short) S 1"); ok {
		t.Fatal("a short line parsed")
	}
	if _, ok := procChildCPU("4242 (short) S 1 4242 4242 0 -1 4194560 1200 0 0 0 250 75 40"); ok {
		t.Fatal("a line without cstime parsed")
	}
}

// The system's notice of an app's background CPU counts as the app's, as
// its missed calls do: apps named for their battery use push out neither
// the system's own notices ("File transfer on" here) nor each other's, and
// spend their own alerts, not the system's. The notice goes with the app
// (uninstalled, hidden in minor mode).
func TestBackgroundCPUNoticesCountAsTheirApps(t *testing.T) {
	c, _ := callsCore(t)
	c.addNotif(c.sys, ui.Notification{ID: "usb-sharing", Title: "File transfer on"})
	has := func(a *App, id string) bool {
		return slices.ContainsFunc(c.notifs, func(n *notif) bool { return n.app == a && n.n.ID == id })
	}
	now := c.now()
	var apps []*App
	for i := range max(maxNotifsPerApp, notifyAlertsPerMinute) + 1 {
		a := &App{M: &Manifest{ID: fmt.Sprintf("com.test.cpu%d", i), Name: fmt.Sprintf("CPU %d", i)}, running: true}
		apps = append(apps, a)
		c.checkBackgroundCPU(a, &appCPU{samples: []cpuSample{{at: now, bg: bgCPUWindow / 2}}}, now)
	}
	if !has(c.sys, "usb-sharing") || !has(c.sys, "bgcpu:"+apps[0].M.ID) {
		t.Fatalf("%d apps named for their background CPU pushed out the system's own notices; notifications: %q", len(apps), notifTitles(c))
	}
	c.addNotif(c.sys, ui.Notification{ID: "usb", Title: "Connected to a computer"})
	if b := c.bannerUp(); b == nil || b.of == nil || b.of.n.ID != "usb" {
		t.Errorf("after %d apps were named for their background CPU in a minute, the system's notice got no banner", len(apps))
	}
	c.clearNotifs(apps[0])
	if has(c.sys, "bgcpu:"+apps[0].M.ID) || !has(c.sys, "usb-sharing") || !has(c.sys, "bgcpu:"+apps[1].M.ID) {
		t.Errorf("CPU 0's notifications cleared: notifications %q", notifTitles(c))
	}
}
