package shell

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// pushd is told the network each time the phone moves to another one
// (Wi-Fi joined or turned off, mobile data up, down or at a new address,
// IPv6 alone included), Wi-Fi first while both are up, and not told again
// what it was told last; coming back, it is told again.
func TestPushFollowsTheNetwork(t *testing.T) {
	ht := newHotspotTest(t, newSimWifi())
	c := ht.c
	c.cfg.RunDir = t.TempDir()
	c.broker.clients = map[string]*wire.Client{}
	told := make(chan string, 16)
	if _, err := wire.ServeHub(filepath.Join(c.cfg.RunDir, svc.PushdSock), func(method string, params json.RawMessage) (any, error) {
		if method == svc.PushNetChanged {
			var n pushNetLink
			_ = json.Unmarshal(params, &n)
			told <- fmt.Sprintf("%s %s", n.Network, n.Link)
		}
		return map[string]bool{"ok": true}, nil
	}); err != nil {
		t.Fatal(err)
	}
	expect := func(what, want string) {
		t.Helper()
		var got string
		ht.pump(what, func() bool {
			select {
			case got = <-told:
				return true
			default:
				return false
			}
		})
		if got != want {
			t.Fatalf("%s: pushd told %q, want %q", what, got, want)
		}
	}
	quiet := func(what string) {
		t.Helper()
		end := time.Now().Add(300 * time.Millisecond)
		ht.pump(what, func() bool { return time.Now().After(end) })
		select {
		case got := <-told:
			t.Fatalf("%s: pushd told %q again", what, got)
		default:
		}
	}
	wifi := func(cap string, args ui.WifiArgs) {
		t.Helper()
		ht.req(ht.app, cap, args)
		if r := ht.reply(ht.app); !r.OK {
			t.Fatalf("%s: %s", cap, r.Err)
		}
	}
	mobile := func(state string, v4, v6 string) {
		st := &telStatus{Backend: "sim", Radio: true, Registered: true, DataState: state}
		if state == "connected" {
			st.DataIP = &cellLink{Iface: "rmnet_data0"}
			if v4 != "" {
				st.DataIP.IPv4 = &cellIP{Address: v4}
			}
			if v6 != "" {
				st.DataIP.IPv6 = &cellIP{Address: v6}
			}
		}
		c.telEvent(telEvent{Event: svc.TelEventStatus, Status: st})
	}

	c.pushUp = true
	c.pushNetCheck(true)
	expect("pushd up", "none ")
	wifi(ui.CapWifiConnect, ui.WifiArgs{SSID: "Kario-Office", Passphrase: "kario1234"})
	expect("Wi-Fi joined", "wifi Kario-Office 192.168.50.23")
	c.netMoved()
	quiet("the same network")
	mobile("connected", "10.64.12.7", "")
	quiet("mobile data up under Wi-Fi")
	wifi(ui.CapWifiSet, ui.WifiArgs{Enabled: on(false)})
	expect("Wi-Fi off", "mobile 10.64.12.7")
	mobile("connected", "10.64.12.9", "")
	expect("a new mobile address", "mobile 10.64.12.9")
	mobile("connected", "", "2001:db8:4f::7")
	expect("IPv6-only mobile data", "mobile 2001:db8:4f::7")
	mobile("idle", "", "")
	expect("mobile data down", "none ")
	c.pushNetCheck(true)
	expect("pushd back", "none ")
}
