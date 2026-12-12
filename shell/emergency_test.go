package shell

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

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
