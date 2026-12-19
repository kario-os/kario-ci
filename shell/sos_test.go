package shell

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/location"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// Five presses of the power key in a burst bring the SOS's countdown up
// over everything, the screen lit: it says how long, and how to cancel;
// Back cancels it. Only what the Shell had before the SOS is used here, so
// that the base runs it too (its fifth press turns the screen off).
func TestSOSPowerKeyBurst(t *testing.T) {
	c := powerCore(t)
	c.cfg.W, c.cfg.H = 40, 24
	for range 5 {
		c.PowerKey(false)
	}
	if c.ScreenOff() || len(c.overlays) != 1 {
		t.Fatalf("five presses: screen off %v, %d overlays", c.ScreenOff(), len(c.overlays))
	}
	s := c.Render().Plain()
	for _, want := range []string{tr.T("SOS"), tr.T("Calling in %d s", 5), tr.T("OK calls now · Back cancels")} {
		if !strings.Contains(s, want) {
			t.Errorf("the countdown does not say %q:\n%s", want, s)
		}
	}
	c.Key(Named(KeyEsc))
	if len(c.overlays) != 0 {
		t.Fatalf("Back left %d overlays", len(c.overlays))
	}
}

// The burst counts only short presses each within doublePress of the one
// before, five of them; a long press starts the count again, and so does
// the SOS switched off, a call or a ring.
func TestSOSPressCount(t *testing.T) {
	gap := doublePress - 50*time.Millisecond
	for _, x := range []struct {
		name  string
		gaps  []time.Duration
		long  int
		setup func(c *Core)
		want  bool
	}{
		{name: "five quick", gaps: []time.Duration{gap, gap, gap, gap}, long: -1, want: true},
		{name: "four quick", gaps: []time.Duration{gap, gap, gap}, long: -1},
		{name: "one slow", gaps: []time.Duration{gap, doublePress + 50*time.Millisecond, gap, gap}, long: -1},
		{name: "a long press", gaps: []time.Duration{gap, gap, gap, gap, gap}, long: 2},
		{name: "switched off", gaps: []time.Duration{gap, gap, gap, gap}, long: -1, setup: func(c *Core) { c.settings.SOSOff = true }},
		{name: "in a call", gaps: []time.Duration{gap, gap, gap, gap}, long: -1,
			setup: func(c *Core) { c.cells = map[string]ui.TelCall{"c1": {ID: "c1", State: "active"}} }},
		{name: "ringing", gaps: []time.Duration{gap, gap, gap, gap}, long: -1, setup: func(c *Core) { c.sysWant = map[string]bool{"ring:1": true} }},
	} {
		c := powerCore(t)
		if x.setup != nil {
			x.setup(c)
		}
		at := time.Now()
		got := c.sosPress(Key{Name: KeyPower}, at)
		for i, g := range x.gaps {
			at = at.Add(g)
			got = c.sosPress(Key{Name: KeyPower, Long: i == x.long}, at)
		}
		if got != x.want {
			t.Errorf("%s: the last press starts the SOS %v, want %v", x.name, got, x.want)
		}
	}
}

// The countdown: the alarm sounds (not with the alarm off); a sixth press
// does nothing; Back, the end key and the right soft key cancel it, with
// nothing dialled; OK in its first moment is not taken.
func TestSOSCountdownKeys(t *testing.T) {
	for _, k := range []string{KeyEsc, KeyF4, KeyF2} {
		c := powerCore(t)
		c.settings.SOSAlarmOff = k == KeyF2
		for range 5 {
			c.PowerKey(false)
		}
		o := c.sos.countdown
		if o == nil {
			t.Fatal("five presses: no countdown")
		}
		if c.sysWant[sosSound] == (k == KeyF2) {
			t.Errorf("alarm off %v: the alarm sounds %v", k == KeyF2, c.sysWant[sosSound])
		}
		c.PowerKey(false)
		c.Key(Named(KeyEnter))
		if c.sos.countdown != o || c.sos.run != nil || c.ScreenOff() {
			t.Fatalf("a sixth press and OK at once: countdown %v, run %v, screen off %v", c.sos.countdown, c.sos.run, c.ScreenOff())
		}
		c.Key(Named(k))
		if c.sos.countdown != nil || c.sos.run != nil || c.sysWant[sosSound] || len(c.overlays) != 0 {
			t.Fatalf("%s: countdown %v, run %v, sounding %v, overlays %d", k, c.sos.countdown, c.sos.run, c.sysWant[sosSound], len(c.overlays))
		}
	}
}

// Under a flip's shut lid the countdown shows on the outer display, the
// inner one staying off; the keypad counts for nothing there, a volume key
// cancels.
func TestSOSUnderTheShutLid(t *testing.T) {
	c := lidCore(t)
	c.lidSwitched(true)
	for range 5 {
		c.PowerKey(false)
	}
	o := c.sos.countdown
	if o == nil || !c.ScreenOff() {
		t.Fatalf("five presses under the lid: countdown %v, screen off %v", o, c.ScreenOff())
	}
	f := c.outerFrame()
	if f.Mode != outerAlarm || f.Head != tr.T("SOS") || f.Title != tr.T("Calling in %d s", 5) || !slices.Contains(f.Lines, tr.T("A volume key cancels")) {
		t.Fatalf("the outer display: %+v", f)
	}
	c.Press(Named(KeyEsc))
	if c.sos.countdown != o {
		t.Fatal("a keypad key under the lid cancelled the countdown")
	}
	c.Press(Named(KeyVolDown))
	if c.sos.countdown != nil || len(c.overlays) != 0 || c.outerFrame().Mode == outerAlarm {
		t.Fatalf("a volume key under the lid: countdown %v, overlays %d", c.sos.countdown, len(c.overlays))
	}
}

// The emergency number: 110 in China, or the one Settings chose of 110,
// 120 and 119; where the choice is no emergency number, 112.
func TestSOSNumber(t *testing.T) {
	c := menuCore(t)
	c.tel = &telStatus{Emergency: sosChina, EmergencyCountry: "CN"}
	if n := c.sosNumber(); n != "110" || !slices.Equal(c.sosNumbers(), []string{"110", "120", "119"}) {
		t.Fatalf("in China: %s of %v", n, c.sosNumbers())
	}
	if err := c.sosSet(ui.SettingArgs{Key: ui.SettingSOSNumber, Value: 120}); err != nil || c.sosNumber() != "120" {
		t.Fatalf("sos_number 120: %v, calls %s", err, c.sosNumber())
	}
	if err := c.sosSet(ui.SettingArgs{Key: ui.SettingSOSNumber, Value: 999}); err == nil || c.settings.SOSNumber != "120" {
		t.Fatalf("sos_number 999 in China: %v, kept %q", err, c.settings.SOSNumber)
	}
	c.tel = &telStatus{Emergency: sosUS, EmergencyCountry: "US"}
	if n := c.sosNumber(); n != "112" {
		t.Fatalf("abroad with 120 chosen: calls %s", n)
	}
	c.tel = &telStatus{Emergency: sosChina, EmergencyCountry: "CN"}
	_ = c.sosSet(ui.SettingArgs{Key: ui.SettingSOSNumber})
	if c.sosNumber() != "110" || c.settings.SOSNumber != "" {
		t.Fatalf("sos_number 0: calls %s", c.sosNumber())
	}
}

// The contacts: up to three, a phone number each, none twice and no
// emergency number; settings.get lists them; "" removes one. Minor mode
// lets calls and texts to them through, and changing them takes the
// parental PIN.
func TestSOSContacts(t *testing.T) {
	lt, _, ks := minorCore(t)
	c := lt.c
	c.tel = &telStatus{Emergency: sosChina, EmergencyCountry: "CN"}
	set := func(slot int, number string) error {
		var got error
		if !c.sosSetting(ui.SettingArgs{Key: ui.SettingSOSContact, Value: float64(slot), Text: number}, func(err error) { got = err }) {
			t.Fatal("sos_contact is not the SOS's")
		}
		return got
	}
	for _, x := range []struct {
		slot   int
		number string
		ok     bool
	}{{1, "13800000001", true}, {2, "13800000002", true}, {3, "+86 138 0000 0001", false}, {4, "13800000004", false}, {3, "110", false}, {3, "x", false}} {
		if err := set(x.slot, x.number); (err == nil) != x.ok {
			t.Errorf("sos_contact %d %q: %v", x.slot, x.number, err)
		}
	}
	view, _ := c.settingsGet()[ui.SettingSOS].(map[string]any)
	if l, _ := view["contacts"].([]map[string]any); len(l) != 2 || l[1]["number"] != "13800000002" || view["number"] != "110" || view["on"] != true {
		t.Fatalf("settings.get's sos: %v", view)
	}
	ks.SetParentPIN("", "1357")
	c.setMinor(true)
	c.parental.p.Contacts = nil
	if c.minorRefuses("13800000002") || c.minorRefuses("+86 138 0000 0001") || !c.minorRefuses("13800000009") {
		t.Fatal("minor mode does not let the SOS's contacts through")
	}
	var got error
	c.sosSetting(ui.SettingArgs{Key: ui.SettingSOSContact, Value: 1}, func(err error) { got = err })
	if len(c.settings.SOSContacts) != 2 {
		t.Fatal("minor mode: a contact removed without the parental PIN")
	}
	enterPIN(lt, "1357")
	if got != nil || len(c.settings.SOSContacts) != 1 || c.settings.SOSContacts[0].Number != "13800000002" {
		t.Fatalf("minor mode after the PIN: %v, %v", got, c.settings.SOSContacts)
	}
}

// sosRig is a Shell with a stand-in telephonyd, which gives each dial a
// call id (s1, s2...) and records the dials and the hang-ups, and a
// stand-in phone-smsd, which records the texts. The test plays the calls'
// events.
type sosRig struct {
	t       *testing.T
	c       *Core
	mu      sync.Mutex
	status  telStatus
	dials   []string
	hangups []string
	texts   []svc.SMSSendReq
}

func newSOSRig(t *testing.T, contacts ...string) *sosRig {
	r := &sosRig{t: t, c: loopCore(t, t.TempDir()),
		status: telStatus{Registered: true, Operator: "Kario Mobile", Sim: "ready", Radio: true, Emergency: sosChina, EmergencyCountry: "CN"}}
	ring := sosRing
	sosRing = 150 * time.Millisecond
	t.Cleanup(func() { sosRing = ring })
	run := r.c.cfg.RunDir
	_, err := wire.ServeHub(filepath.Join(run, svc.TelephonydSock), func(method string, params json.RawMessage) (any, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		switch method {
		case svc.TelStatus:
			return r.status, nil
		case svc.TelDial:
			var d ui.DialArgs
			_ = json.Unmarshal(params, &d)
			r.dials = append(r.dials, d.Number)
			return map[string]string{"call_id": fmt.Sprintf("s%d", len(r.dials))}, nil
		case svc.TelHangup:
			var a ui.CallIDArgs
			_ = json.Unmarshal(params, &a)
			r.hangups = append(r.hangups, a.CallID)
		}
		return map[string]bool{"ok": true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = wire.ServeHub(filepath.Join(run, svc.SmsdSock), func(method string, params json.RawMessage) (any, error) {
		if method != svc.SMSSend {
			return nil, nil
		}
		var req svc.SMSSendReq
		_ = json.Unmarshal(params, &req)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.texts = append(r.texts, req)
		return ui.SMS{ID: fmt.Sprintf("m%d", len(r.texts)), Peer: req.To, Text: req.Text, State: ui.SMSSent}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	until(t, r.c, "the telephony subscription", func() bool { return r.c.tel != nil })
	r.loop(func() {
		// Only the fixes the test hands out count.
		r.c.locInit()
		if r.c.loc.sim != nil {
			r.c.loc.sim.Sky(false)
		}
		for i, n := range contacts {
			if err := r.c.sosSet(ui.SettingArgs{Key: ui.SettingSOSContact, Value: float64(i + 1), Text: n}); err != nil {
				t.Fatal(err)
			}
		}
	})
	return r
}

func (r *sosRig) loop(f func()) {
	r.t.Helper()
	_ = r.c.onLoop(func() error { f(); return nil })
}

// setStatus changes what telephonyd says and the Shell has.
func (r *sosRig) setStatus(f func(s *telStatus)) {
	r.mu.Lock()
	f(&r.status)
	r.mu.Unlock()
	r.loop(func() { f(r.c.tel) })
}

// fire brings the countdown up and presses OK past its first moment.
func (r *sosRig) fire() {
	r.t.Helper()
	r.loop(func() {
		r.c.sosStart()
		r.c.sos.countdown.at = time.Now().Add(-time.Second)
		r.c.Key(Named(KeyEnter))
		if r.c.sos.countdown != nil || r.c.sos.run == nil {
			r.t.Error("OK did not start the SOS")
		}
	})
}

func (r *sosRig) got() (dials, hangups []string, texts []svc.SMSSendReq) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.dials), slices.Clone(r.hangups), slices.Clone(r.texts)
}

// calling waits until the SOS has the n-th dial's call up.
func (r *sosRig) calling(n int) string {
	r.t.Helper()
	id := fmt.Sprintf("s%d", n)
	until(r.t, r.c, "the SOS's call "+id, func() bool { return r.c.sos.run != nil && r.c.sos.run.call == id })
	return id
}

func (r *sosRig) event(id, number, state, reason string) {
	r.loop(func() { r.c.cellCall(ui.TelCall{ID: id, Number: number, Dir: "out", State: state, Reason: reason}) })
}

// After OK the contacts are texted where the phone is, then called in
// turn, twice round: one busy, one not answering in sosRing, which the SOS
// hangs up; then the emergency number, which it never hangs up; its answer
// ends the SOS.
func TestSOSCallsTheContactsThenTheEmergencyNumber(t *testing.T) {
	r := newSOSRig(t, "13800000001", "13800000002")
	c := r.c
	r.loop(func() {
		c.loc.last, c.loc.lastAt = location.Fix{Lat: 31.2304, Lon: 121.4737, AccuracyM: 15}, time.Now()
	})
	r.fire()
	until(t, c, "the texts", func() bool { _, _, texts := r.got(); return len(texts) == 2 })
	_, _, texts := r.got()
	var to []string
	for _, m := range texts {
		for _, want := range []string{tr.T("%.5f N", 31.2304), tr.T("%.5f E", 121.4737), "±15", tr.T("The phone calls my emergency contacts, then %s.", "110")} {
			if !strings.Contains(m.Text, want) {
				t.Errorf("the text to %s does not say %q: %s", m.To, want, m.Text)
			}
		}
		to = append(to, m.To)
	}
	if slices.Sort(to); !slices.Equal(to, []string{"13800000001", "13800000002"}) {
		t.Errorf("texted %v", to)
	}
	r.event(r.calling(1), "13800000001", "ended", "busy")
	id := r.calling(2)
	r.event(id, "13800000002", "alerting", "")
	until(t, c, "the unanswered call hung up", func() bool { _, h, _ := r.got(); return slices.Contains(h, id) })
	r.event(id, "13800000002", "ended", "local")
	r.event(r.calling(3), "13800000001", "ended", "remote")
	r.event(r.calling(4), "13800000002", "ended", "busy")
	id = r.calling(5)
	r.event(id, "110", "alerting", "")
	time.Sleep(3 * sosRing)
	r.event(id, "110", "active", "")
	dials, hangups, _ := r.got()
	if want := []string{"13800000001", "13800000002", "13800000001", "13800000002", "110"}; !slices.Equal(dials, want) {
		t.Errorf("dialled %v, want %v", dials, want)
	}
	if !slices.Equal(hangups, []string{"s2"}) {
		t.Errorf("hung up %v, want only the unanswered contact's call", hangups)
	}
	r.loop(func() {
		if c.sos.run != nil {
			t.Error("the emergency call's answer did not end the SOS")
		}
	})
}

// A contact's answer ends the SOS; so does the user hanging up a call of
// its, before it is answered.
func TestSOSEndsOnAnswerOrHangUp(t *testing.T) {
	r := newSOSRig(t, "13800000001", "13800000002")
	r.fire()
	r.event(r.calling(1), "13800000001", "active", "")
	r.event("s1", "13800000001", "ended", "remote")
	r.fire()
	id := r.calling(2)
	r.loop(func() { r.c.endingCell(id, true) })
	r.event(id, "13800000001", "ended", "local")
	time.Sleep(3 * sosRing)
	dials, _, _ := r.got()
	if !slices.Equal(dials, []string{"13800000001", "13800000001"}) {
		t.Fatalf("dialled %v", dials)
	}
	r.loop(func() {
		if r.c.sos.run != nil {
			t.Error("the user's hang-up did not end the SOS")
		}
	})
}

// Where no ordinary call goes out (no SIM, no service, airplane mode) the
// SOS calls the emergency number at once and texts nobody; so it does
// with no contact set.
func TestSOSWithoutCallsCallsTheEmergencyNumber(t *testing.T) {
	for _, x := range []struct {
		name   string
		status func(s *telStatus)
		none   bool
	}{
		{name: "no SIM", status: func(s *telStatus) { s.Sim, s.Registered = "absent", false }},
		{name: "SIM locked", status: func(s *telStatus) { s.Sim, s.Registered = "pin", false }},
		{name: "no service", status: func(s *telStatus) { s.Registered = false }},
		{name: "no contact", status: func(*telStatus) {}, none: true},
	} {
		t.Run(x.name, func(t *testing.T) {
			contacts := []string{"13800000001"}
			if x.none {
				contacts = nil
			}
			r := newSOSRig(t, contacts...)
			r.setStatus(x.status)
			r.fire()
			r.calling(1)
			time.Sleep(300 * time.Millisecond)
			if dials, _, texts := r.got(); !slices.Equal(dials, []string{"110"}) || len(texts) != 0 {
				t.Fatalf("dialled %v, texted %d", dials, len(texts))
			}
		})
	}
}

// With location off the receiver runs for the SOS, from the countdown;
// cancelled, it stops. A better fix within sosFollowUp is texted once
// more, a network fix first texted being bettered by the receiver's.
func TestSOSLocation(t *testing.T) {
	r := newSOSRig(t, "13800000001")
	c := r.c
	r.loop(func() {
		c.settings.LocationOff = true
		c.locInit()
		if c.loc.src == nil {
			t.Fatal("the test Shell has no receiver")
		}
		c.sosStart()
		if !c.loc.running {
			t.Error("the countdown with location off: the receiver is off")
		}
		c.sosCancel("test")
		if c.loc.running {
			t.Error("cancelled: the receiver still runs with location off")
		}
	})
	r.loop(func() {
		c.loc.last, c.loc.lastAt = location.Fix{Lat: 31.2304, Lon: 121.4737, AccuracyM: 900, Network: true}, time.Now()
	})
	r.fire()
	until(t, c, "the text", func() bool { _, _, texts := r.got(); return len(texts) == 1 })
	r.loop(func() {
		if !c.loc.running {
			t.Error("after the texts: the receiver is off")
		}
		c.locHandOut(location.Fix{Lat: 31.23041, Lon: 121.47371, AccuracyM: 12})
		c.locHandOut(location.Fix{Lat: 31.23041, Lon: 121.47371, AccuracyM: 4})
	})
	until(t, c, "the second text", func() bool { _, _, texts := r.got(); return len(texts) == 2 })
	time.Sleep(300 * time.Millisecond)
	_, _, texts := r.got()
	if len(texts) != 2 || !strings.Contains(texts[0].Text, tr.T("network location")) || !strings.Contains(texts[1].Text, "±12") {
		t.Fatalf("texts %q", texts)
	}
	r.loop(func() {
		if c.sosLocating() {
			t.Error("the better fix texted: the SOS still keeps the receiver")
		}
	})
}
