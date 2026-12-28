package shell

import (
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// The apps hear of the network as their fetch needs it (netmove.go): on a
// phone whose radios carry their traffic, a move tells every app that runs
// (moved), the first look none; mobile data blocked for one is offline for
// it alone, none for all; a frozen app hears nothing and, thawed, what it
// missed; an app that starts offline is told at once, online not at all.
// Where the radios are simulated, none is not offline.
func TestNetMoveTellsApps(t *testing.T) {
	c, store, browser := netCore(t, "2026-11-20")
	c.cfg.SKU = SKU{ID: "test-phone", Modem: "modemmanager"}
	w := newSimWifi()
	if err := w.connect("Kario-Guest", ui.WifiArgs{}); err != nil {
		t.Fatal(err)
	}
	c.wifi = w
	s := &c.radios.netApps
	s.readRoutes = func() ([]string, error) { return nil, nil }
	s.startWait = time.Hour
	settle := func() { settleLooks(c) }
	// look: the network may have changed; what each app heard.
	look := func(moves int) (st, br []ui.NetState) {
		t.Helper()
		c.pushNetCheck(false)
		settle()
		if s.moves != moves {
			t.Fatalf("%d moves, want %d (%q)", s.moves, moves, s.link)
		}
		return netEvents(store), netEvents(browser)
	}

	if st, br := look(0); len(st)+len(br) != 0 || s.link != ui.NetWifi+" Kario-Guest 192.168.50.23" {
		t.Fatalf("the first look: %+v %+v (%q)", st, br, s.link)
	}
	w.setEnabled(false)
	c.tel = &telStatus{DataState: "connected"}
	moved := ui.NetState{Network: ui.NetMobile, Metered: true, BackgroundData: true, Moved: true}
	if st, br := look(1); len(st) != 1 || st[0] != moved || len(br) != 1 || br[0] != moved {
		t.Fatalf("Wi-Fi to mobile data: %+v %+v", st, br)
	}
	if st, br := look(1); len(st)+len(br) != 0 {
		t.Fatalf("no move: %+v %+v", st, br)
	}

	setApp(t, c, ui.SettingAppBackgroundData, "com.phone.store", 0)
	settle()
	if st := netEvents(store); len(st) != 1 || st[0] != (ui.NetState{Network: ui.NetMobile, Metered: true, Blocked: ui.NetBlockedBackground, Offline: true}) {
		t.Fatalf("its mobile data blocked: %+v", st)
	}
	if br := netEvents(browser); len(br) != 0 {
		t.Fatalf("the other app told: %+v", br)
	}

	c.tel = &telStatus{DataState: "off"}
	browser.frozen = true
	if st, br := look(2); len(st) != 1 || st[0] != (ui.NetState{Network: ui.NetNone, Blocked: ui.NetBlockedBackground, Offline: true, Moved: true}) || len(br) != 0 {
		t.Fatalf("to none, the browser frozen: %+v %+v", st, br)
	}
	c.thaw(browser)
	settle()
	if br := netEvents(browser); len(br) != 1 || br[0] != (ui.NetState{Network: ui.NetNone, BackgroundData: true, Offline: true, Moved: true}) {
		t.Fatalf("thawed: %+v", br)
	}

	appHello(c, store)
	settle()
	want := ui.NetState{Network: ui.NetNone, Blocked: ui.NetBlockedBackground, Offline: true}
	if net, st := startNet(t, store); net == nil || *net != want || len(st) != 1 || st[0] != want {
		t.Fatalf("started offline: start %+v, events %+v", net, st)
	}
	_ = w.setEnabled(true)
	_ = w.connect("Kario-Guest", ui.WifiArgs{})
	if st, br := look(3); len(st) != 1 || st[0].Offline || !st[0].Moved || len(br) != 1 || br[0].Network != ui.NetWifi || br[0].Offline {
		t.Fatalf("back on Wi-Fi: %+v %+v", st, br)
	}
	appHello(c, browser)
	settle()
	if net, br := startNet(t, browser); net != nil || len(br) != 0 {
		t.Fatalf("started online, told %+v %+v", net, br)
	}

	c.cfg.SKU = SKU{ID: "qemu-t9", Modem: "sim"}
	if st := c.netStateOf(browser, netNow{Kind: netNone}); st.Offline {
		t.Fatalf("none on the emulator: %+v", st)
	}
	if st := c.netStateOf(store, netNow{Kind: netMobile, Metered: true}); !st.Offline {
		t.Fatalf("blocked on the emulator's mobile data: %+v", st)
	}
}

// appHello takes a's hello as a new process's, what it was sent before
// dropped.
func appHello(c *Core, a *App) {
	for _, ok := next(a); ok; _, ok = next(a) {
	}
	a.ready, a.guard = false, appGuard{}
	c.appMsg(a, ui.Msg{T: ui.MsgHello, App: a.M.ID, Proto: ui.Proto})
}

// startNet is the net of the start a was sent, and the net.state events
// that followed it.
func startNet(t *testing.T, a *App) (*ui.NetState, []ui.NetState) {
	t.Helper()
	m, ok := next(a)
	if !ok || m.T != ui.MsgStart {
		t.Fatalf("%s: no start first: %+v", a.M.ID, m)
	}
	return m.Net, netEvents(a)
}

// An app's start waits for the look at the network its hello began
// (22-developer-api.md §9.4): one with the network permission that starts
// offline has it in start's net, and the same net.state event follows
// start; one whose look does not come within the wait starts without net
// and is told once a look is in; one without the permission starts at
// once.
func TestNetStateWithStart(t *testing.T) {
	c, store, browser := netCore(t, "2026-11-20")
	c.cfg.SKU = SKU{ID: "test-phone", Modem: "modemmanager"}
	c.wifi = newSimWifi()
	s := &c.radios.netApps
	s.readRoutes = func() ([]string, error) { return nil, nil }
	s.startWait = time.Hour

	appHello(c, store)
	if store.ready {
		t.Fatal("started before the look at the network")
	}
	settleLooks(c)
	want := ui.NetState{Network: ui.NetNone, BackgroundData: true, Offline: true}
	if net, st := startNet(t, store); net == nil || *net != want || len(st) != 1 || st[0] != want || !s.told[store.M.ID].offline {
		t.Fatalf("started offline: start %+v, events %+v, told %+v", net, st, s.told)
	}

	settings := c.appByID(appSettings)
	appHello(c, settings)
	if net, _ := startNet(t, settings); !settings.ready || net != nil {
		t.Fatalf("without the network permission: ready %v, net %+v", settings.ready, net)
	}

	gate := make(chan struct{})
	s.readRoutes = func() ([]string, error) { <-gate; return nil, nil }
	s.startWait = 50 * time.Millisecond
	at := time.Now()
	appHello(c, browser)
	for !browser.ready {
		select {
		case f := <-c.ev:
			f()
		case <-time.After(5 * time.Second):
			t.Fatal("not started without its look")
		}
	}
	if waited := time.Since(at); waited < s.startWait {
		t.Fatalf("started %s after its hello, its look not in", waited)
	}
	if net, st := startNet(t, browser); net != nil || len(st) != 0 {
		t.Fatalf("started without its look: start %+v, events %+v", net, st)
	}
	close(gate)
	settleLooks(c)
	if st := netEvents(browser); len(st) != 1 || st[0] != want {
		t.Fatalf("its look in late: %+v", st)
	}
}
