package nfc

import (
	"encoding/hex"
	"fmt"
	"testing"
)

// aospInit is the NCI 2.0 CORE_INIT_RSP payload of AOSP's packet tests
// (system/nfc's nci_packets.pdl): the status, NFCC Features 1A 7E 06 00
// (its third octet: switched off and the switched-on sub-states, no
// battery off), one logical connection, a routing table of 00 04 (1024
// bytes), control packets of FF, then the HCI connection, the largest
// NFC-V frame and five RF interfaces.
var aospInit, _ = hex.DecodeString("001A7E0600" + "01" + "0004" + "FF" + "FF" + "00" + "0C01" + "05" + "0100020003000000" + "9000")

// The power states a controller supports, in its NFCC Features right
// after CORE_INIT_RSP's status on both versions: the third octet's bit 0
// battery off, bit 1 switched off, bit 2 (2.0's, RFU on 1.0) the
// switched-on sub-states. The NXP 1.0 controller (03) has both off
// states; AOSP's 2.0 response (06) switched off and the sub-states. A
// response cut short before the features end says none.
func TestInitPowerStates(t *testing.T) {
	if MaxRoutingSize(aospInit, true) != 1024 || MaxControlSize(aospInit, true) != 255 {
		t.Fatalf("AOSP's CORE_INIT_RSP: routing %d, control %d", MaxRoutingSize(aospInit, true), MaxControlSize(aospInit, true))
	}
	sevens := func(v2 bool) []byte {
		pl := (&fakeNFCC{v2: v2}).initRsp()
		pl[3] = 0x07
		return pl
	}
	for _, c := range []struct {
		name               string
		pl                 []byte
		v2                 bool
		off, battery, subs bool
	}{
		{"NXP 1.0", nxpInit, false, true, true, false},
		{"AOSP 2.0", aospInit, true, true, false, true},
		{"2.0, all", sevens(true), true, true, true, true},
		{"1.0, bit 2 RFU", sevens(false), false, true, true, false},
		{"2.0, none", (&fakeNFCC{v2: true}).initRsp(), true, false, false, false},
		{"1.0, features only", nxpInit[:5], false, true, true, false},
		{"cut short", nxpInit[:4], false, false, false, false},
		{"2.0 cut short", aospInit[:3], true, false, false, false},
		{"empty", nil, true, false, false, false},
	} {
		off, battery, subs := InitPowerStates(c.pl, c.v2)
		if off != c.off || battery != c.battery || subs != c.subs {
			t.Errorf("%s: switched off %v, battery off %v, sub-states %v", c.name, off, battery, subs)
		}
	}

	for _, v2 := range []bool{true, false} {
		_, n := powerFake(t, v2, 0x07)
		info := n.Info()
		if !info.PowerOff || !info.BatteryOff || info.SubStates != v2 || info.OffPowers() != PowerSwitchedOff|PowerBatteryOff {
			t.Errorf("v2 %v: Info %+v", v2, info)
		}
		_, n = powerFake(t, v2, 0x02)
		if info := n.Info(); !info.PowerOff || info.BatteryOff || info.OffPowers() != PowerSwitchedOff {
			t.Errorf("v2 %v, switched off only: Info %+v", v2, info)
		}
		_, n = powerFake(t, v2, 0x00)
		if info := n.Info(); info.PowerOff || info.BatteryOff || info.SubStates || info.OffPowers() != 0 {
			t.Errorf("v2 %v, none: Info %+v", v2, info)
		}
	}

	s := NewSim()
	if info := s.Info(); info.PowerOff || info.BatteryOff {
		t.Fatalf("a Sim by default: %+v", info)
	}
	s.SetPowerOff(true, false)
	if info := s.Info(); !info.PowerOff || info.BatteryOff || info.OffPowers() != PowerSwitchedOff {
		t.Fatalf("Sim, SetPowerOff(true, false): %+v", info)
	}
}

// powerFake is a fake controller with an eSE (C0) whose CORE_INIT_RSP says
// it supports the power states power, its NFCC Features' third octet.
func powerFake(t *testing.T, v2 bool, power byte) (*fakeNFCC, *NCI) {
	f := &fakeNFCC{v2: v2, maker: 0x04, ee: [][]byte{eseNtf}, lmrt: 512}
	f.init = f.initRsp()
	f.init[3] = power
	return startFake(t, f)
}

// A route's power state for the phone switched off (bit 1, 02) and its
// battery off (bit 2, 04), byte by byte: the purse's route asks for the
// screen on, unlocked or locked, and both (17). Each goes to the eSE's
// entry only where CORE_INIT_RSP says the controller supports it: 17,
// 13, 15 or 11 on 2.0; on 1.0, where the screen is on, 07, 03, 05 or 01
// ("switched on" and the off states), and with the screen off, which the
// route leaves out, the off states alone (06, 02, 04), the entry gone
// without them. The host's entries never carry them.
//
// Once the phone answers nothing (NFC switched off) or a UID card only,
// a table with such entries gives way to an empty one (00 00), so that a
// phone switched off later does not answer; one without is left alone.
func TestNCIPowerOffRoutes(t *testing.T) {
	purse, hce := []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}, []byte{0xF0, 0x01, 0x02, 0x03, 0x04}
	id := &Identity{HCE: true, AIDs: [][]byte{hce}, SE: []OffHostAID{{AID: purse, Powers: PowersOf(ScreenOnUnlocked, ScreenOnLocked) | 0x06}}}
	uid := &Identity{UID: []byte{0x04, 0x01, 0x02, 0x03}}
	entry := func(ps string) string { return "0208C0" + ps + "F04651545241" }
	for _, c := range []struct {
		power           byte
		v2, v1on, v1off string
	}{
		{0x03, "17", "07", "06"},
		{0x02, "13", "03", "02"},
		{0x01, "15", "05", "04"},
		{0x00, "11", "01", ""},
	} {
		t.Run(fmt.Sprintf("2.0, features %02X", c.power), func(t *testing.T) {
			f, n := powerFake(t, true, c.power)
			if err := n.Present(id); err != nil {
				t.Fatal(err)
			}
			f.waitSent(t, MTCmd, GIDRF, OIDRFListenRouting, "0003"+entry(c.v2)+"02070039F001020304"+"0103003904")
			emptied(t, f, c.power != 0, "NFC switched off", func() error { return n.Present(nil) })
			if err := n.Present(id); err != nil {
				t.Fatal(err)
			}
			emptied(t, f, c.power != 0, "a UID card", func() error { return n.Present(uid) })
		})
		t.Run(fmt.Sprintf("1.0, features %02X", c.power), func(t *testing.T) {
			f, n := powerFake(t, false, c.power)
			if err := n.Present(id); err != nil {
				t.Fatal(err)
			}
			f.waitSent(t, MTCmd, GIDRF, OIDRFListenRouting, "0003"+entry(c.v1on)+"02070001F001020304"+"0103000104")
			if err := n.SetPowerState(ScreenOffLocked); err != nil {
				t.Fatal(err)
			}
			want := "0002" + "02070001F001020304" + "0103000104"
			if c.v1off != "" {
				want = "0003" + entry(c.v1off) + "02070001F001020304" + "0103000104"
			}
			if got := f.sent(MTCmd, GIDRF, OIDRFListenRouting); got[len(got)-1] != want {
				t.Fatalf("screen off: routing %s, want %s", got[len(got)-1], want)
			}
			emptied(t, f, c.power != 0, "NFC switched off", func() error { return n.Present(nil) })
		})
	}
}

// emptied checks that present wrote an empty routing table if want, and
// no table otherwise.
func emptied(t *testing.T, f *fakeNFCC, want bool, what string, present func() error) {
	t.Helper()
	before := len(f.sent(MTCmd, GIDRF, OIDRFListenRouting))
	if err := present(); err != nil {
		t.Fatal(err)
	}
	got := f.sent(MTCmd, GIDRF, OIDRFListenRouting)
	switch {
	case want && (len(got) != before+1 || got[len(got)-1] != "0000"):
		t.Fatalf("%s: the routing table was not emptied: %v", what, got[before:])
	case !want && len(got) != before:
		t.Fatalf("%s: a routing table was written: %v", what, got[before:])
	}
}
