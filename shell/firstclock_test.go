package shell

import (
	"encoding/binary"
	"net"
	"regexp"
	"testing"
	"time"
)

// No link the Shell gives networkd counts for its online state: the
// trusted computer's has no router, and Wi-Fi (iwd's) and mobile data are
// the phone's ways out. A link that counts and has no carrier holds the
// state at offline, and timesyncd, which waits for it, never set a
// freshly flashed phone's clock (docs/28 §6.1).
func TestShellLinksNeverHoldOnline(t *testing.T) {
	cell, err := cellNetwork(simCellLink())
	if err != nil {
		t.Fatal(err)
	}
	mms, err := cellMMSNetwork(mmsCellLink())
	if err != nil {
		t.Fatal(err)
	}
	out := regexp.MustCompile(`(?m)^(RequiredForOnline=no|Unmanaged=yes)$`)
	for name, conf := range map[string]string{"usb": usbNetConf("usb0"), "usb off": unmanagedConf("Name", "usb0"),
		"cell": cell, "mms": mms} {
		if !out.MatchString(conf) {
			t.Errorf("%s: counts for the online state:\n%s", name, conf)
		}
	}
}

// The first boot case's NTP server answers in server mode, synchronised,
// with the true time and the client's transmit time as the origin:
// timesyncd drops any other reply.
func TestFirstClockNTPServer(t *testing.T) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	go (&firstClock{truth: time.Now()}).serve(conn)
	client, err := net.DialUDP("udp4", nil, conn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	req := make([]byte, 48)
	req[0] = 4<<3 | 3
	binary.BigEndian.PutUint64(req[40:], 0x1122334455667788)
	if _, err := client.Write(req); err != nil {
		t.Fatal(err)
	}
	_ = client.SetReadDeadline(time.Now().Add(5 * time.Second))
	resp := make([]byte, 64)
	n, err := client.Read(resp)
	if err != nil {
		t.Fatal(err)
	}
	sent := int64(binary.BigEndian.Uint32(resp[40:])) - 2208988800
	if n != 48 || resp[0] != 4<<3|4 || resp[1] != 1 || binary.BigEndian.Uint64(resp[24:]) != 0x1122334455667788 ||
		time.Since(time.Unix(sent, 0)).Abs() > 2*time.Second {
		t.Errorf("reply % x (transmit %s)", resp[:n], time.Unix(sent, 0))
	}
}

// Until NTP has synchronised once since boot, a change of the network
// restarts timesyncd, at most every ntpNudgeEvery; not with automatic
// time off, without timesyncd, where the clock is not the Shell's, or
// once synchronised.
func TestNTPNudgedUntilFirstSync(t *testing.T) {
	c, _, _, _ := rtcCore(t, SKURTC{})
	c.locale.timeSync = "timedated"
	restart := restartTimesyncd
	t.Cleanup(func() { restartTimesyncd = restart })
	n := 0
	restartTimesyncd = func() error { n++; return nil }
	changed := func(want int, why string) {
		t.Helper()
		c.netChanged()
		settle(t, c)
		if n != want {
			t.Errorf("%s: timesyncd restarted %d times, want %d", why, n, want)
		}
	}
	changed(1, "Wi-Fi joined")
	changed(1, "within ntpNudgeEvery")
	c.locale.ntpNudged = time.Now().Add(-ntpNudgeEvery)
	changed(2, "after ntpNudgeEvery")
	for _, x := range []struct {
		why string
		set func()
	}{
		{"automatic time off", func() { c.settings.ManualTime = true }},
		{"no timesyncd", func() { c.locale.timeSync = "" }},
		{"not the Shell's clock", func() { canSetClock = func() bool { return false } }},
		{"synchronised", func() { ntpSynced = func() bool { return true } }},
	} {
		c.locale.ntpNudged, c.settings.ManualTime, c.locale.timeSync = time.Time{}, false, "timesyncd"
		canSetClock, ntpSynced = func() bool { return true }, func() bool { return false }
		x.set()
		changed(2, x.why)
	}
}
