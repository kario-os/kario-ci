package shell

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// vpnAsk sends a vpn.* call whose answer the test takes later (vpnAnswer).
func vpnAsk(c *Core, capName, id string) chan error {
	done := make(chan error, 1)
	raw, _ := json.Marshal(ui.VPNArgs{ID: id})
	c.dispatchVPN(nil, ui.Msg{Cap: capName, Args: raw}, func(_ any, err error) { done <- err })
	return done
}

// vpnAnswer runs the loop until the call's answer.
func vpnAnswer(t *testing.T, c *Core, what string, done chan error) error {
	t.Helper()
	for end := time.After(5 * time.Second); ; {
		select {
		case err := <-done:
			return err
		case f := <-c.ev:
			f()
		case <-end:
			t.Fatalf("%s: no answer in 5 s", what)
		}
	}
}

// vpnStaysDown: no tunnel comes up again (always-on's retries and watch run
// every 20 ms here).
func vpnStaysDown(t *testing.T, c *Core, be *fakeVPN) {
	t.Helper()
	n := be.count()
	time.Sleep(100 * time.Millisecond)
	for len(c.ev) > 0 {
		(<-c.ev)()
	}
	if be.count() != n || c.vpnUp() || be.leftover() || c.vpn.retry != nil {
		t.Fatalf("up again after the disconnect: %d more ups, up %v, tunnel %v, retry %v", be.count()-n, c.vpnUp(), be.leftover(), c.vpn.retry != nil)
	}
}

// A disconnect or a delete asked while the tunnel comes up (Settings › VPN
// offers both then) takes it down as soon as it is up, with always-on and
// the kill switch. Chain r112's product selftest: the user disconnected the
// always-on split tunnel while the Shell made it again for per-app routing;
// always-on went off, the disconnect was refused ("still connecting"), and
// the tunnel came up and stayed up.
func TestVPNDisconnectWhileItComesUp(t *testing.T) {
	for _, capName := range []string{ui.CapVPNDisconnect, ui.CapVPNDelete} {
		t.Run(capName, func(t *testing.T) {
			fastVPN(t)
			be := &fakeVPN{}
			c := vpnCore(t, be)
			v := &c.vpn
			split, _ := c.vpnImportFile(vpnFile(t, c, "split.conf", strings.Replace(vpnConf(true, "198.51.100.1:51820"), "0.0.0.0/0", "10.8.0.0/24", 1)))
			if _, err := vpnSetCall(t, c, ui.VPNArgs{ID: split.ID, AlwaysOn: on(true)}); err != nil {
				t.Fatal(err)
			}
			vpnPump(t, c, "connected", c.vpnUp)
			if _, err := vpnSetCall(t, c, ui.VPNArgs{KillSwitch: on(true)}); err != nil {
				t.Fatal(err)
			}
			except := ui.VPNAppsExcept
			if _, err := vpnSetCall(t, c, ui.VPNArgs{Apps: &except}); err != nil {
				t.Fatal(err)
			}
			vpnPump(t, c, "the split tunnel made again", func() bool { return be.count() == 2 && c.vpnUp() })
			release := make(chan struct{})
			be.set(func(f *fakeVPN) { f.release = release })
			if _, err := vpnSetCall(t, c, ui.VPNArgs{Apps: new(string)}); err != nil || v.state != ui.VPNConnecting {
				t.Fatalf("all apps: %v, %q (want the tunnel made again)", err, v.state)
			}
			asked := []chan error{vpnAsk(c, capName, split.ID)}
			if capName == ui.CapVPNDisconnect {
				asked = append(asked, vpnAsk(c, capName, split.ID))
			}
			for i, done := range asked {
				select {
				case err := <-done:
					t.Fatalf("answer %d while the tunnel comes up: %v", i, err)
				default:
				}
			}
			if s := c.vpnView(split).State; s != ui.VPNDisconnecting || c.vpnUp() {
				t.Fatalf("shown while the disconnect waits: %q, up %v", s, c.vpnUp())
			}
			close(release)
			be.set(func(f *fakeVPN) { f.release = nil })
			for i, done := range asked {
				if err := vpnAnswer(t, c, capName, done); err != nil {
					t.Fatalf("answer %d: %v", i, err)
				}
			}
			if v.state != "" || v.st.Active != "" || be.leftover() || be.last != "down" {
				t.Fatalf("after: state %q, active %q, tunnel %v, last call %s", v.state, v.st.Active, be.leftover(), be.last)
			}
			if v.st.AlwaysOn != "" || v.st.KillSwitch || c.vpnLockOn() {
				t.Fatalf("always on %q, kill switch %v", v.st.AlwaysOn, v.st.KillSwitch)
			}
			if gone := v.profile(split.ID) == nil; gone != (capName == ui.CapVPNDelete) {
				t.Fatalf("profile gone: %v", gone)
			}
			vpnStaysDown(t, c, be)
		})
	}
}

// The same while always-on brings a tunnel that went down up again, and
// when that attempt then fails: no retry after the disconnect.
func TestVPNDisconnectDuringAnAlwaysOnRetry(t *testing.T) {
	for _, fails := range []bool{false, true} {
		t.Run(map[bool]string{false: "up", true: "fails"}[fails], func(t *testing.T) {
			fastVPN(t)
			be := &fakeVPN{}
			c := vpnCore(t, be)
			v := &c.vpn
			a, _ := c.vpnImportFile(vpnFile(t, c, "a.conf", vpnConf(true, "198.51.100.1:51820")))
			if _, err := vpnSetCall(t, c, ui.VPNArgs{ID: a.ID, AlwaysOn: on(true)}); err != nil {
				t.Fatal(err)
			}
			vpnPump(t, c, "connected", c.vpnUp)
			release := make(chan struct{})
			be.set(func(f *fakeVPN) { f.alive, f.release = false, release })
			vpnPump(t, c, "coming up again", func() bool { return v.state == ui.VPNConnecting })
			done := vpnAsk(c, ui.CapVPNDisconnect, a.ID)
			if fails {
				be.set(func(f *fakeVPN) { f.upErr = errors.New("no network") })
			}
			close(release)
			be.set(func(f *fakeVPN) { f.release = nil })
			if err := vpnAnswer(t, c, "disconnect", done); err != nil {
				t.Fatal(err)
			}
			if v.state != "" || v.st.Active != "" || v.st.AlwaysOn != "" || be.leftover() {
				t.Fatalf("after: state %q, active %q, always on %q, tunnel %v", v.state, v.st.Active, v.st.AlwaysOn, be.leftover())
			}
			vpnStaysDown(t, c, be)
		})
	}
}

// A disconnect while one is under way answers when that one ends; a tunnel
// that does not come down keeps always-on and the kill switch, which go
// off only with a disconnect that happens.
func TestVPNDisconnectWhileItGoesDown(t *testing.T) {
	fastVPN(t)
	be := &fakeVPN{}
	c := vpnCore(t, be)
	v := &c.vpn
	a, _ := c.vpnImportFile(vpnFile(t, c, "a.conf", vpnConf(true, "198.51.100.1:51820")))
	if _, err := vpnSetCall(t, c, ui.VPNArgs{ID: a.ID, AlwaysOn: on(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err := vpnSetCall(t, c, ui.VPNArgs{KillSwitch: on(true)}); err != nil {
		t.Fatal(err)
	}
	vpnPump(t, c, "connected", c.vpnUp)
	be.set(func(f *fakeVPN) { f.stuck = true })
	if _, err := vpnCall(t, c, ui.CapVPNDisconnect, a.ID); err == nil || !c.vpnUp() {
		t.Fatalf("stuck tunnel: %v, up %v", err, c.vpnUp())
	}
	if v.st.AlwaysOn != a.ID || !v.st.KillSwitch {
		t.Fatalf("a refused disconnect turned always-on off: %q, kill switch %v", v.st.AlwaysOn, v.st.KillSwitch)
	}
	hold := make(chan struct{})
	be.set(func(f *fakeVPN) { f.stuck, f.hold = false, hold })
	first := vpnAsk(c, ui.CapVPNDisconnect, a.ID)
	if v.state != ui.VPNDisconnecting {
		t.Fatalf("state %q", v.state)
	}
	second := vpnAsk(c, ui.CapVPNDisconnect, a.ID)
	select {
	case err := <-second:
		t.Fatalf("the second disconnect answered while the first goes on: %v", err)
	default:
	}
	close(hold)
	be.set(func(f *fakeVPN) { f.hold = nil })
	for i, done := range []chan error{first, second} {
		if err := vpnAnswer(t, c, "disconnect", done); err != nil {
			t.Fatalf("disconnect %d: %v", i, err)
		}
	}
	if c.vpnUp() || v.st.AlwaysOn != "" || v.st.KillSwitch || be.downs != 2 {
		t.Fatalf("after: up %v, always on %q, kill switch %v, %d downs", c.vpnUp(), v.st.AlwaysOn, v.st.KillSwitch, be.downs)
	}
	vpnStaysDown(t, c, be)
}
