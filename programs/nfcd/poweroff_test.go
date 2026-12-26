package nfcd

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// A card in the element answers with the phone switched off or its battery
// flat only when its switch in Cards says so, and Cards offers the switch
// only for a card in an element behind a controller that can route to it
// then (CORE_INIT_RSP's NFCC Features; the simulated one's SetPowerOff),
// a card that may answer locked: neither a payment card nor one the host
// answers. Off by default; on, the card's route carries the off states the
// controller supports (both: 3F) while the card answers locked with the
// screen off, and not otherwise. nfcd keeps the choice with the card order
// across a restart: a controller supporting none offers no switch and
// routes nothing for the phone off, one supporting battery off only routes
// that (3D). Forgetting the app drops it. Before, no route carried those
// states and nfc.set had no such key.
func TestPowerOffSwitch(t *testing.T) {
	dir := t.TempDir()
	transit := seCard
	transit.Express = false
	pay := svc.NFCAppCard{App: walletID, AppName: "Feiqian", Card: "bank", Name: "Feiqian bank card", Category: ui.NFCPayment,
		AIDs: []string{"F046424E4B31"}, SE: true}
	points := svc.NFCAppCard{App: walletID, AppName: "Feiqian", Card: "points", Name: "Feiqian points", Category: ui.NFCOther,
		AIDs: []string{"F0504F494E54"}}
	id := walletID + "/transit"
	aid, _ := hex.DecodeString(transitAID)
	var w *world
	var pl *powerLog
	start := func(off, battery bool) {
		sim := nfc.NewSim()
		sim.SetSE(openElement(dir))
		sim.SetPowerOff(off, battery)
		pl = &powerLog{Sim: sim}
		w = newWorldOn(t, dir, sim, pl)
		w.policy(true, false, transit, pay, points)
	}
	check := func(when string, can, on bool, powers nfc.Powers) {
		t.Helper()
		for _, c := range w.must(svc.NFCState, nil).(svc.NFCStateRes).Cards {
			if c.CanPowerOff != (can && c.ID == id) || c.PowerOff != (on && c.ID == id) {
				t.Fatalf("%s: %s offered %v, on %v", when, c.ID, c.CanPowerOff, c.PowerOff)
			}
		}
		se, _ := pl.routes()
		for _, a := range se {
			if bytes.Equal(a.AID, aid) && a.Powers != powers {
				t.Fatalf("%s: the transit card's route powers %02X, want %02X", when, a.Powers, powers)
			}
		}
	}
	set := func(card string, on bool) error {
		_, err := w.call(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetPowerOff, Card: card, On: on})
		return err
	}
	screenOn := nfc.PowersOf(nfc.ScreenOnUnlocked, nfc.ScreenOnLocked)
	all := nfc.PowersAll | nfc.PowerSwitchedOff | nfc.PowerBatteryOff

	start(true, true)
	check("by default", true, false, screenOn)
	for _, c := range []string{walletID + "/bank", walletID + "/points", walletID + "/none"} {
		if err := set(c, true); err == nil {
			t.Fatalf("%s turned on", c)
		}
	}
	if err := set(id, true); err != nil {
		t.Fatal(err)
	}
	check("on, not answering locked", true, false, screenOn)
	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetLocked, Card: id, On: true})
	check("on, answering locked", true, true, all)

	start(true, true)
	check("started again", true, true, all)
	start(false, true)
	check("battery off only", true, true, nfc.PowersAll|nfc.PowerBatteryOff)
	start(false, false)
	check("neither", false, false, nfc.PowersAll)
	if err := set(id, true); err == nil {
		t.Fatal("turned on with a controller supporting neither")
	}
	start(true, true)
	check("the choice kept", true, true, all)
	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetLocked, Card: id, On: false})
	check("not answering locked", true, false, screenOn)
	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetLocked, Card: id, On: true})
	check("answering locked again", true, true, all)
	if err := set(id, false); err != nil {
		t.Fatal(err)
	}
	check("off", true, false, nfc.PowersAll)
	if err := set(id, true); err != nil {
		t.Fatal(err)
	}

	w.must(svc.NFCForget, map[string]string{"app": walletID})
	w.e.mu.Lock()
	kept := len(w.e.st.PowerOff)
	w.e.mu.Unlock()
	if kept != 0 {
		t.Fatal("the app forgotten, its card's choice kept")
	}
	start(true, true)
	check("forgotten", true, false, screenOn)
}
