package shell

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/location"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// telephonyd's emergency numbers in China and in the United States
// (telephonyd/src/emergency.cpp).
var (
	sosChina = []string{"112", "911", "110", "120", "119", "122"}
	sosUS    = []string{"112", "911"}
)

// The emergency numbers are those where the phone is (owner, 2026-12-05):
// telephonyd's, 112 and 911 without it. 120 is one in China and an
// ordinary number in the United States; it used to be one everywhere, as
// were 110, 119, 122 and 999.
func TestEmergencyNumbersFollowTheCountry(t *testing.T) {
	c := loopCore(t, t.TempDir())
	_ = c.onLoop(func() error {
		for _, tc := range []struct {
			tel     *telStatus
			yes, no []string
		}{
			{nil, sosUS, []string{"110", "119", "120", "122", "999"}},
			{&telStatus{Emergency: sosChina, EmergencyCountry: "CN", EmergencyFrom: "network"}, sosChina, []string{"999", "000"}},
			{&telStatus{Emergency: sosUS, EmergencyFrom: "network"}, sosUS, []string{"110", "120", "122", "999"}},
			{&telStatus{Emergency: []string{"112", "911", "999"}, EmergencyCountry: "GB", EmergencyFrom: "cell"}, []string{"999"}, []string{"120"}},
			{&telStatus{}, sosUS, []string{"120"}},
		} {
			c.tel = tc.tel
			for _, n := range tc.yes {
				if !c.emergencyNumber(n) {
					t.Errorf("%+v: %s is not an emergency number", tc.tel, n)
				}
			}
			for _, n := range tc.no {
				if c.emergencyNumber(n) {
					t.Errorf("%+v: %s is an emergency number", tc.tel, n)
				}
			}
		}
		return nil
	})
}

// The locked keypad takes the same numbers: 120 typed there is an
// emergency number in China, not in the United States; and a SIM's longer
// number (EF_ECC holds six digits), which the keypad's last three digits
// never matched, is called with the call key.
func TestLockedKeypadTakesTheCountrysNumbers(t *testing.T) {
	r := newCallRig(t)
	sos := func(n string) string { return tr.T("Emergency number %s · press Call to dial", n) }
	typed := func(digits string) string {
		r.c.lockedKey(Named(KeyEsc))
		for _, d := range digits {
			r.c.lockedKey(Runes(string(d)))
		}
		if r.c.toast == nil {
			return ""
		}
		return r.c.toast.body
	}
	r.loop(func() {
		r.c.keylock = true
		r.c.tel = &telStatus{Registered: true, Sim: "ready", Radio: true, Emergency: sosUS}
		if got := typed("120"); got == sos("120") {
			t.Errorf("120 in the United States: %q", got)
		}
		if got := typed("911"); got != sos("911") {
			t.Errorf("911 in the United States: %q", got)
		}
		r.c.tel = &telStatus{Registered: true, Sim: "ready", Radio: true, Emergency: sosChina}
		if got := typed("5120"); got != sos("120") {
			t.Errorf("120 in China: %q", got)
		}
		r.c.tel = &telStatus{Registered: true, Sim: "ready", Radio: true, Emergency: append(slices.Clone(sosUS), "1234")}
		if got := typed("91234"); got != sos("1234") {
			t.Errorf("the SIM's 1234: %q", got)
		}
		r.c.lockedKey(Named(KeyCall))
	})
	r.waitAsked(svc.TelDial + ` {"number":"1234"}`)
}

// France's two-digit emergency numbers (telephonyd's table: 15, 17 and 18)
// on the locked keypad, a secure lock's PIN pad and the dialer: 15 typed on
// the keypad is one and goes out on the call key only; 150, 99, and 15 in
// China are none, and the call key then dials nothing. The PIN pad dials 17
// as typed, not 99; in airplane mode the dialer's 18 goes to telephonyd and
// 99 is refused. telephonyd's table had no line for France, whose numbers
// it would not dial (fewer than three digits).
func TestLockedScreenTakesFrancesTwoDigitNumbers(t *testing.T) {
	fr := emergencyTable(t)["FR"]
	if !slices.Equal(fr, []string{"15", "17", "18"}) {
		t.Fatalf("telephonyd's table gives France %v, want 15 17 18", fr)
	}
	france := telStatus{Registered: true, Sim: "ready", Radio: true, Emergency: append([]string{"112", "911"}, fr...), EmergencyCountry: "FR",
		EmergencyFrom: "network"}
	r := newCallRig(t)
	r.takenOn()
	sos := func(n string) string { return tr.T("Emergency number %s · press Call to dial", n) }
	unlock := tr.T("Press “Unlock”, then *")
	typed := func(digits string) string {
		r.c.lockedKey(Named(KeyEsc))
		for _, d := range digits {
			r.c.lockedKey(Runes(string(d)))
		}
		if r.c.toast == nil {
			return ""
		}
		return r.c.toast.body
	}
	dials := func() []string {
		r.mu.Lock()
		defer r.mu.Unlock()
		var out []string
		for _, a := range r.asked {
			if strings.HasPrefix(a, svc.TelDial+" ") {
				out = append(out, strings.TrimPrefix(a, svc.TelDial+" "))
			}
		}
		return out
	}
	r.loop(func() {
		r.c.keylock = true
		st := france
		r.c.tel = &st
		if got := typed("15"); got != sos("15") {
			t.Errorf("15 in France: %q", got)
		}
		for _, d := range []string{"150", "99"} {
			if got := typed(d); got != unlock {
				t.Errorf("%s in France: %q", d, got)
			}
			r.c.lockedKey(Named(KeyCall))
		}
		r.c.tel = &telStatus{Registered: true, Sim: "ready", Radio: true, Emergency: sosChina, EmergencyCountry: "CN", EmergencyFrom: "network"}
		if got := typed("15"); got != unlock {
			t.Errorf("15 in China: %q", got)
		}
		r.c.lockedKey(Named(KeyCall))
	})
	time.Sleep(100 * time.Millisecond)
	if got := dials(); len(got) != 0 {
		t.Fatalf("dialled %q with no emergency number typed", got)
	}
	r.loop(func() {
		st := france
		r.c.tel = &st
		typed("15")
		r.c.lockedKey(Named(KeyCall))
	})
	r.waitAsked(svc.TelDial + ` {"number":"15"}`)
	r.loop(func() {
		r.c.keylock = false
		r.c.openLockPad("", true)
		pad, ok := overlayOf[*lockPadOverlay](r.c)
		if !ok {
			t.Fatal("no PIN pad")
		}
		for _, k := range []Key{Runes("9"), Runes("9"), Named(KeyCall)} {
			pad.key(r.c, k)
		}
		if pad.note != tr.T("Only emergency numbers can be called while locked") {
			t.Errorf("99 on the PIN pad: note %q", pad.note)
		}
		pad.digits = ""
		for _, k := range []Key{Runes("1"), Runes("7"), Named(KeyCall)} {
			pad.key(r.c, k)
		}
		if _, up := overlayOf[*lockPadOverlay](r.c); up {
			t.Error("17 on the PIN pad: the pad is still up")
		}
	})
	r.waitAsked(svc.TelDial + ` {"number":"17"}`)
	dial := func(number string) error {
		got := make(chan error, 1)
		r.loop(func() {
			st := france
			r.c.settings.Airplane, r.c.tel = true, &st
			r.c.broker.dispatchPhone(r.dialer, req(ui.CapTelDial, ui.DialArgs{Number: number}), func(_ any, err error) { got <- err })
		})
		return <-got
	}
	if err := dial("99"); err == nil || err.Error() != telWhyText(tr, ui.TelWhyAirplane, false) {
		t.Errorf("99 in airplane mode: %v", err)
	}
	if err := dial("18"); err != nil && err.Error() == telWhyText(tr, ui.TelWhyAirplane, false) {
		t.Errorf("18 in airplane mode: %v", err)
	}
	r.waitAsked(svc.TelDial + ` {"number":"18"}`)
	if got := dials(); !slices.Equal(got, []string{`{"number":"15"}`, `{"number":"17"}`, `{"number":"18"}`}) {
		t.Errorf("dialled %q, want 15, 17 and 18", got)
	}
}

// The dialer's calls go by the same numbers: in airplane mode or without
// a SIM the Shell refuses 120 in the United States, where it is an
// ordinary number, and hands it to telephonyd in China.
func TestDialChecksTheCountrysNumbers(t *testing.T) {
	r := newCallRig(t)
	r.takenOn()
	dial := func(number string) error {
		got := make(chan error, 1)
		r.loop(func() {
			r.c.broker.dispatchPhone(r.dialer, req(ui.CapTelDial, ui.DialArgs{Number: number}), func(_ any, err error) { got <- err })
		})
		return <-got
	}
	dials := func() []string {
		r.mu.Lock()
		defer r.mu.Unlock()
		var out []string
		for _, a := range r.asked {
			if strings.HasPrefix(a, svc.TelDial+" ") {
				out = append(out, a)
			}
		}
		return out
	}
	for _, sim := range []string{"ready", "absent"} {
		why := map[string]string{"ready": ui.TelWhyAirplane, "absent": ui.TelWhyNoSIM}[sim]
		r.loop(func() {
			r.c.settings.Airplane = sim == "ready"
			r.c.tel = &telStatus{Sim: sim, Radio: sim == "absent", Emergency: sosUS}
		})
		r.mu.Lock()
		r.asked = nil
		r.mu.Unlock()
		if err := dial("120"); err == nil || err.Error() != telWhyText(tr, why, false) {
			t.Errorf("SIM %s, 120 in the United States: %v", sim, err)
		}
		if got := dials(); len(got) != 0 {
			t.Errorf("SIM %s: telephonyd asked %q", sim, got)
		}
		r.loop(func() { r.c.tel.Emergency = sosChina })
		if err := dial("120"); err != nil && err.Error() == telWhyText(tr, why, false) {
			t.Errorf("SIM %s, 120 in China: %v", sim, err)
		}
		r.waitAsked(svc.TelDial + ` {"number":"120"}`)
	}
}

// telephonyd hears the region in force, its last clue to the country's
// emergency numbers: as it connects, again after it restarted, and at
// each change, once each.
func TestTelephonydHearsTheRegion(t *testing.T) {
	r := newCallRig(t)
	r.takenOn()
	regions := func() []string {
		r.mu.Lock()
		defer r.mu.Unlock()
		var out []string
		for _, a := range r.asked {
			if strings.HasPrefix(a, svc.TelRegionSet+" ") {
				out = append(out, strings.TrimPrefix(a, svc.TelRegionSet+" "))
			}
		}
		return out
	}
	r.loop(func() {
		r.c.tel, r.c.locale.telRegion = nil, ""
		r.c.settings.Region = "GB"
		r.c.telRegion()
	})
	time.Sleep(100 * time.Millisecond)
	if got := regions(); len(got) != 0 {
		t.Fatalf("told without telephonyd: %q", got)
	}
	r.loop(func() {
		r.c.telEvent(telEvent{ID: 2, OK: true, Result: json.RawMessage(`{"registered":true,"sim":"ready","radio":true}`)})
	})
	r.waitAsked(svc.TelRegionSet + ` {"region":"GB"}`)
	r.loop(func() {
		r.c.telRegion()
		r.c.settings.Region = "US"
		r.c.telRegion()
	})
	r.waitAsked(svc.TelRegionSet + ` {"region":"US"}`)
	r.loop(func() {
		r.c.tel, r.c.locale.telRegion = nil, ""
		r.c.telEvent(telEvent{ID: 2, OK: true, Result: json.RawMessage(`{"registered":true,"sim":"ready","radio":true}`)})
	})
	want := []string{`{"region":"GB"}`, `{"region":"US"}`, `{"region":"US"}`}
	for end := time.Now().Add(3 * time.Second); len(regions()) < len(want) && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	time.Sleep(100 * time.Millisecond)
	if got := regions(); !slices.Equal(got, want) {
		t.Errorf("told %q, want %q", got, want)
	}
}

// telephonyd hears the country of the Shell's last fix, whatever the fix
// was for, and its age in seconds with the region: at once after a fix in
// Strasbourg, not for one at sea or in the same country a moment later,
// and as it connects again an hour on, with the hour's age; a fix across
// the Rhine in Kehl says Germany, one in Taipei CN-TW (Taiwan, in China
// as the border table draws it). The Shell used to tell the region alone,
// and telephonyd went by it where no network was seen.
func TestTelephonydHearsTheLastFix(t *testing.T) {
	r := newCallRig(t)
	r.takenOn()
	told := func() []string {
		r.mu.Lock()
		defer r.mu.Unlock()
		var out []string
		for _, a := range r.asked {
			if strings.HasPrefix(a, svc.TelRegionSet+" ") {
				out = append(out, strings.TrimPrefix(a, svc.TelRegionSet+" "))
			}
		}
		return out
	}
	r.loop(func() {
		r.c.settings.Region = "CN"
		r.c.locHandOut(location.Fix{Lat: 48.5818, Lon: 7.7510, AccuracyM: 8})
	})
	r.waitAsked(svc.TelRegionSet + ` {"located":"FR","located_age":0,"region":"CN"}`)
	r.loop(func() {
		r.c.locHandOut(location.Fix{Lat: 45, Lon: -30, AccuracyM: 8})
		r.c.locHandOut(location.Fix{Lat: 48.8566, Lon: 2.3522, AccuracyM: 8})
		r.c.clockSkew += time.Hour
		r.c.tel, r.c.locale.telRegion = nil, ""
		r.c.telEvent(telEvent{ID: 2, OK: true, Result: json.RawMessage(`{"registered":true,"sim":"ready","radio":true}`)})
	})
	r.waitAsked(svc.TelRegionSet + ` {"located":"FR","located_age":360`)
	r.loop(func() { r.c.locHandOut(location.Fix{Lat: 48.5712, Lon: 7.8150, AccuracyM: 8}) })
	r.waitAsked(svc.TelRegionSet + ` {"located":"DE","located_age":0,"region":"CN"}`)
	r.loop(func() { r.c.locHandOut(location.Fix{Lat: 25.0330, Lon: 121.5654, AccuracyM: 8}) })
	r.waitAsked(svc.TelRegionSet + ` {"located":"CN-TW","located_age":0,"region":"CN"}`)
	time.Sleep(100 * time.Millisecond)
	if got := told(); len(got) != 4 {
		t.Errorf("told %q, want France, France an hour on, Germany, Taiwan", got)
	}
}
