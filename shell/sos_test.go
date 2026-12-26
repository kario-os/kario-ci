package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/audio/route"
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
// 120 and 119; abroad, where the choice is not one of the country's, the
// country's first (911 in the United States).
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
	c.tel = &telStatus{Emergency: sosUS, EmergencyFrom: "network", NetMCC: "310"}
	if n := c.sosNumber(); n != "911" {
		t.Fatalf("abroad with 120 chosen: calls %s", n)
	}
	c.tel = &telStatus{Emergency: sosChina, EmergencyCountry: "CN"}
	_ = c.sosSet(ui.SettingArgs{Key: ui.SettingSOSNumber})
	if c.sosNumber() != "110" || c.settings.SOSNumber != "" {
		t.Fatalf("sos_number 0: calls %s", c.sosNumber())
	}
}

// telephonyd names no country where its table has none of the country's
// own numbers (the United States, India, Germany): the SOS takes the
// country of the network, the cell or the last network it went by
// (last_mcc: out of reach, in airplane mode), or of the last fix
// (located); without the last network's code, or with one of no country,
// 112; with no clue, the region. The last network's and the last fix's
// cases are telephonyd's status as the Shell reads it: before last_mcc was
// read, the United States' offered 112.
func TestSOSCountryFromTheClues(t *testing.T) {
	c := menuCore(t)
	bare := []string{"112", "911"}
	said := func(status string) *telStatus {
		var s telStatus
		if err := json.Unmarshal([]byte(status), &s); err != nil {
			t.Fatal(err)
		}
		return &s
	}
	lastNetwork := func(mcc string) *telStatus {
		return said(`{"emergency_numbers":["112","911"],"emergency_from":"last-network","last_mcc":"` + mcc + `"}`)
	}
	for _, x := range []struct {
		name, region string
		tel          *telStatus
		want         []string
		calls        string
	}{
		{"the network, the United States", "CN", &telStatus{Emergency: bare, EmergencyFrom: "network", NetMCC: "310"}, []string{"911"}, "911"},
		{"a cell, India", "CN", &telStatus{Emergency: bare, EmergencyFrom: "cell", CellMCC: "404"}, []string{"112"}, "112"},
		{"the network, Germany", "CN", &telStatus{Emergency: bare, EmergencyFrom: "network", NetMCC: "262"}, []string{"112"}, "112"},
		{"the network, Japan", "CN", &telStatus{Emergency: []string{"112", "911", "110", "118", "119"}, EmergencyCountry: "JP", EmergencyFrom: "network", NetMCC: "440"},
			[]string{"110", "119", "118"}, "110"},
		{"the last network", "CN", &telStatus{Emergency: bare, EmergencyFrom: "last-network"}, []string{"112"}, "112"},
		{"the last network, the United States", "CN", lastNetwork("310"), []string{"911"}, "911"},
		{"the last network, Mexico", "CN", lastNetwork("334"), []string{"911"}, "911"},
		{"the last network, India", "CN", lastNetwork("404"), []string{"112"}, "112"},
		{"the last network, its code empty", "US", lastNetwork(""), []string{"112"}, "112"},
		{"the last network, its code short", "US", lastNetwork("31"), []string{"112"}, "112"},
		{"the last network, its code not digits", "US", lastNetwork("3x0"), []string{"112"}, "112"},
		{"the last network, its code no country's", "US", lastNetwork("901"), []string{"112"}, "112"},
		{"the last fix, the United States", "CN", said(`{"emergency_numbers":["112","911"],"emergency_from":"located","located":"US"}`), []string{"911"}, "911"},
		{"the last fix, India", "US", said(`{"emergency_numbers":["112","911"],"emergency_from":"located","located":"IN"}`), []string{"112"}, "112"},
		{"the last fix, Taiwan", "CN", said(`{"emergency_numbers":["112","911","110","119"],"emergency_country":"TW","emergency_from":"located","located":"CN-TW"}`), []string{"110", "119", "112"}, "110"},
		{"the region, the United States", "US", &telStatus{Emergency: bare, EmergencyFrom: "region"}, []string{"911"}, "911"},
		{"the region, China", "CN", &telStatus{Emergency: sosChina, EmergencyCountry: "CN", EmergencyFrom: "region"}, []string{"110", "120", "119"}, "110"},
		{"no clue", "CN", &telStatus{Emergency: bare}, []string{"110", "120", "119"}, "112"},
		{"no telephonyd", "CN", nil, []string{"110", "120", "119"}, "112"},
	} {
		c.settings.Region, c.tel = x.region, x.tel
		if got := c.sosNumbers(); !slices.Equal(got, x.want) || c.sosNumber() != x.calls {
			t.Errorf("%s: offers %v and calls %s, want %v and %s", x.name, got, c.sosNumber(), x.want, x.calls)
		}
	}
}

// Each line of sosCountries names only numbers telephonyd's table gives
// the country, or 112 and 911, and has its source in sosCountryLines.
func TestSOSCountryLinesAreTheTables(t *testing.T) {
	table := emergencyTable(t)
	for country, l := range sosCountries {
		for _, n := range l {
			if n != "112" && n != "911" && !slices.Contains(table[country], n) {
				t.Errorf("%s: %s is no emergency number of telephonyd's table there (%v)", country, n, table[country])
			}
		}
		sourced := false
		for _, x := range sosCountryLines {
			sourced = sourced || x.country == country && slices.Equal(x.want, l)
		}
		if !sourced {
			t.Errorf("%s: its line %v has no source in sosCountryLines", country, l)
		}
	}
}

// India's rule follows the SKU wherever the phone is: settings.get says
// three presses and the emergency number first; in China it is 110, called
// before the contacts. Without the rule, five presses and the contacts
// first.
func TestSOSIndiasRuleAbroad(t *testing.T) {
	c := menuCore(t)
	c.profile = &Profile{SOSRule: "in"}
	c.tel = &telStatus{Registered: true, Sim: "ready", Radio: true, Emergency: sosChina, EmergencyCountry: "CN"}
	c.settings.SOSContacts = []sosContact{{Number: "13800000001"}}
	if v := c.sosView(); v["presses"] != 3 || v["rule"] != "IN" || v["emergency_first"] != true || v["number"] != "110" {
		t.Fatalf("settings.get's sos: %v", v)
	}
	if q, why := c.sosQueue(); why != "" || len(q) != 3 || !q[0].emergency || q[0].Number != "110" {
		t.Fatalf("calls %+v (%s)", q, why)
	}
	c.profile = nil
	if v := c.sosView(); v["presses"] != 5 || v["rule"] != "" || v["emergency_first"] != false {
		t.Fatalf("no rule: settings.get's sos: %v", v)
	}
	if q, _ := c.sosQueue(); len(q) != 3 || q[0].emergency || !q[2].emergency {
		t.Fatalf("no rule: calls %+v", q)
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

// audiod serves a stand-in phone-audiod, which records the calls' routes,
// and waits until the Shell has it.
func (r *sosRig) audiod() *volumeAudiod {
	r.t.Helper()
	f := &volumeAudiod{}
	sock := filepath.Join(r.c.cfg.RunDir, svc.AudiodSock)
	go wire.Serve(sock, f.handle)
	waitSock(r.t, sock)
	until(r.t, r.c, "phone-audiod up", func() bool { return r.c.audioUp })
	return f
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

// Under a flip's shut lid each call of the SOS goes on the speaker once it
// is up, as the call screen's speaker key puts one there: a contact's, the
// next one after the last one's end put the sound back on the earpiece,
// the emergency number's. Opening the lid leaves it there, and shutting it
// again does not hang up. With the lid open, on a phone without one, or
// with a headset on, the calls are routed as any. Before, the SOS's calls
// were on the earpiece under the shut lid too.
func TestSOSSpeakerUnderTheShutLid(t *testing.T) {
	for _, x := range []struct {
		name               string
		lid, shut, headset bool
	}{
		{name: "shut", lid: true, shut: true},
		{name: "open", lid: true},
		{name: "no lid"},
		{name: "shut, a headset on", lid: true, shut: true, headset: true},
	} {
		t.Run(x.name, func(t *testing.T) {
			r := newSOSRig(t, "13800000001")
			f := r.audiod()
			c := r.c
			speaker := x.shut && !x.headset
			var want []string
			up := func(step string) {
				t.Helper()
				if speaker {
					want = append(want, ui.RouteSpeaker)
				}
				f.routed(t, step, want...)
			}
			over := func(step string) {
				t.Helper()
				want = append(want, ui.RouteEarpiece)
				f.routed(t, step, want...)
			}
			r.loop(func() {
				if x.lid {
					c.cfg.SKU.Lid = "Lid"
				}
				if x.headset {
					c.audioOutputs(callOutputs(route.Wired, nil, speakerOut, earpieceOut, headsetOut))
				}
				c.lidSwitched(x.shut)
				c.sosStart()
				c.sosFire("the countdown ended")
			})
			id := r.calling(1)
			r.event(id, "13800000001", "alerting", "")
			up("the contact's call")
			r.event(id, "13800000001", "ended", "busy")
			over("the contact busy")
			id = r.calling(2)
			r.event(id, "13800000001", "dialing", "")
			up("the contact's second call")
			r.event(id, "13800000001", "ended", "busy")
			over("the contact busy again")
			id = r.calling(3)
			r.event(id, "110", "active", "")
			up("the emergency call answered")
			if speaker {
				until(t, c, "the call on the speaker", func() bool { return c.callTouch.route == ui.RouteSpeaker })
				r.loop(func() {
					c.lidSwitched(false)
					c.lidSwitched(true)
				})
				time.Sleep(300 * time.Millisecond)
				r.loop(func() {
					if c.callTouch.route != ui.RouteSpeaker || c.cells[id].State != "active" {
						t.Errorf("the lid opened and shut again: the call %q on %q", c.cells[id].State, c.callTouch.route)
					}
				})
				if _, hangups, _ := r.got(); slices.Contains(hangups, id) {
					t.Errorf("shutting the lid again hung up the emergency call: %v", hangups)
				}
			}
			r.event(id, "110", "ended", "remote")
			over("the emergency call over")
		})
	}
}

// The dialer hears where the call's sound is (ui.EventCallRoute) when the
// SOS puts it on the speaker, and when it changes again, so that its
// speaker key takes it off with one press.
func TestSOSSpeakerTellsTheDialer(t *testing.T) {
	r := newSOSRig(t)
	f := r.audiod()
	c := r.c
	d := &App{M: &Manifest{ID: appDialer, Name: "Phone"}, running: true, ready: true, out: make(chan outbound, appOutQueue)}
	var told []string
	heard := func(want string) {
		t.Helper()
		for end := time.After(raceScale * 10 * time.Second); !slices.Contains(told, want); {
			select {
			case o := <-d.out:
				if o.m.Event == ui.EventCallRoute {
					told = append(told, o.m.Value)
				}
			case <-end:
				t.Fatalf("the dialer was told %q, not %q", told, want)
			}
		}
	}
	r.loop(func() {
		c.apps = append(c.apps, d)
		c.cfg.SKU.Lid = "Lid"
		c.lidSwitched(true)
		c.sosStart()
		c.sosFire("the countdown ended")
	})
	id := r.calling(1)
	r.event(id, "110", "alerting", "")
	f.routed(t, "the emergency call", ui.RouteSpeaker)
	heard(ui.RouteSpeaker)
	r.loop(func() { c.callRouted(ui.RouteEarpiece) })
	heard(ui.RouteEarpiece)
	if !slices.Equal(told, []string{ui.RouteSpeaker, ui.RouteEarpiece}) {
		t.Fatalf("the dialer was told %q", told)
	}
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

// With location off, once the SOS is over one notification in Settings'
// name says the SOS used the receiver: which (the SKU's; the products'
// is the modem's GPS, through ModemManager), from when and how long; it
// leads to Settings › Location. Not while the SOS still calls; at once for
// a countdown cancelled; never with location on. Before, nothing said so.
func TestSOSLocationOffNotice(t *testing.T) {
	r := newSOSRig(t, "13800000001")
	c := r.c
	title := tr.T("Location was used for the SOS while Location was off")
	notices := func() (out []*notif) {
		for _, n := range c.notifs {
			if n.app.M.ID == healthApp && n.n.Title == title {
				out = append(out, n)
			}
		}
		return out
	}
	var clocks []string
	r.loop(func() {
		c.apps = append(c.apps, settingsApp())
		c.settings.LocationOff = true
		c.loc.spec.Kind = location.KindModemManager
		clocks = append(clocks, c.clockText(c.now()))
	})
	r.fire()
	id := r.calling(1)
	r.event(id, "13800000001", "alerting", "")
	r.loop(func() {
		c.locHandOut(location.Fix{Lat: 31.23041, Lon: 121.47371, AccuracyM: 4})
		if c.loc.running || len(notices()) != 0 {
			t.Errorf("the better fix texted, the SOS calling: the receiver on %v, %d notices", c.loc.running, len(notices()))
		}
	})
	r.event(id, "13800000001", "active", "")
	r.loop(func() {
		clocks = append(clocks, c.clockText(c.now()))
		l := notices()
		if len(l) != 1 {
			t.Errorf("the SOS over: %d notices", len(l))
			return
		}
		n := l[0]
		if !strings.Contains(n.n.Body, tr.T("the modem's GPS")) || !slices.ContainsFunc(clocks, func(s string) bool { return strings.Contains(n.n.Body, s) }) {
			t.Errorf("the notice names no receiver or time (%v): %s", clocks, n.n.Body)
		}
		if p := noticePage(n.n.ID); p != "location" {
			t.Errorf("the notice %q leads to %q", n.n.ID, p)
		}
	})
	r.event(id, "13800000001", "ended", "remote")
	r.loop(func() {
		c.notifs = nil
		c.sosStart()
		c.sosCancel("test")
		if len(notices()) != 1 {
			t.Errorf("cancelled: %d notices", len(notices()))
		}
		c.notifs, c.settings.LocationOff = nil, false
	})
	r.fire()
	id = r.calling(2)
	r.event(id, "13800000001", "active", "")
	r.event(id, "13800000001", "ended", "remote")
	r.loop(func() {
		if len(notices()) != 0 {
			t.Errorf("location on: %d notices", len(notices()))
		}
	})
}

// In minor mode with remote management the SOS tells the parent's page as
// it goes (the countdown ended, or OK): when, the position the contacts
// were texted, and whom it calls; a better fix texted again is told under
// the same ID. With the account server out of reach the texts and calls go
// all the same, and the page hears once the server answers. Unlinked,
// nothing goes. Before, the parent's account heard nothing.
func TestSOSTellsTheParent(t *testing.T) {
	const sosReq = "POST /v1/family/device/sos"
	ft := newFamTest(t)
	c, f := ft.c, ft.c.family()
	var mu sync.Mutex
	var texts []svc.SMSSendReq
	_, err := wire.ServeHub(filepath.Join(c.cfg.RunDir, svc.SmsdSock), func(method string, params json.RawMessage) (any, error) {
		if method != svc.SMSSend {
			return nil, nil
		}
		var req svc.SMSSendReq
		_ = json.Unmarshal(params, &req)
		mu.Lock()
		defer mu.Unlock()
		texts = append(texts, req)
		return ui.SMS{ID: fmt.Sprintf("m%d", len(texts)), Peer: req.To, Text: req.Text, State: ui.SMSSent}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	texted := func(n int) func() bool {
		return func() bool { mu.Lock(); defer mu.Unlock(); return len(texts) == n }
	}
	// telephonyd refuses each call, and the SOS ends after the last.
	if _, err := wire.ServeHub(filepath.Join(c.cfg.RunDir, svc.TelephonydSock), func(string, json.RawMessage) (any, error) {
		return nil, errors.New("no carrier")
	}); err != nil {
		t.Fatal(err)
	}
	c.tel = &telStatus{Registered: true, Operator: "Kario Mobile", Sim: "ready", Radio: true, Emergency: sosChina, EmergencyCountry: "CN"}
	c.settings.SOSContacts = []sosContact{{Number: "13800000001"}}
	fire := func() {
		c.sos.countdown = &sosOverlay{at: time.Now(), until: time.Now().Add(sosCountdown)}
		c.sosFire("OK")
	}
	fire()
	ft.pump("the text", texted(1))
	ft.pump("the SOS over", func() bool { return c.sos.run == nil })
	if n := ft.requests(sosReq); n != 0 {
		t.Fatalf("unlinked: %d SOS requests", n)
	}

	ft.bind()
	ft.tick()
	c.loc.last, c.loc.lastAt = location.Fix{Lat: 31.2304, Lon: 121.4737, AccuracyM: 900, Network: true}, time.Now()
	at := c.now().Unix()
	fire()
	ft.pump("the parent told", func() bool { return ft.requests(sosReq) == 1 })
	ft.pump("the text", texted(2))
	ft.pump("the check", func() bool { return !f.busy })
	told := ft.body(sosReq)
	mu.Lock()
	text := texts[1].Text
	mu.Unlock()
	if told["lat"] != 31.2304 || told["lon"] != 121.4737 || told["accuracy_m"] != 900.0 || told["source"] != ui.LocationSourceNetwork ||
		!strings.Contains(text, tr.T("%.5f N", 31.2304)) || !strings.Contains(text, "±900") {
		t.Errorf("told %v; texted %q", told, text)
	}
	if got, _ := told["at"].(float64); int64(got) < at-2 || int64(got) > at+2 || fmt.Sprint(told["calls"]) != "[13800000001 110]" {
		t.Errorf("told it went at %v (at %d), calling %v", told["at"], at, told["calls"])
	}
	ft.fix(location.Fix{Lat: 31.23041, Lon: 121.47371, AccuracyM: 4})
	ft.pump("the better fix told", func() bool { return ft.requests(sosReq) == 2 })
	ft.pump("the better fix texted", texted(3))
	ft.pump("the check", func() bool { return !f.busy })
	if again := ft.body(sosReq); again["id"] != told["id"] || again["accuracy_m"] != 4.0 || again["source"] != ui.LocationSourceGNSS {
		t.Errorf("the better fix told as %v, first %v", again, told["id"])
	}
	ft.pump("the SOS over", func() bool { return c.sos.run == nil })

	ft.down.Store(true)
	fire()
	ft.pump("the text, the server down", texted(4))
	ft.pump("the SOS over", func() bool { return c.sos.run == nil })
	ft.pump("the check", func() bool { return !f.busy })
	if raw, _ := os.ReadFile(c.familyPath()); ft.requests(sosReq) != 2 || !strings.Contains(string(raw), `"sos"`) {
		t.Fatalf("the server down: %d SOS requests; family.json: %s", ft.requests(sosReq), raw)
	}
	ft.down.Store(false)
	ft.tick()
	if later := ft.body(sosReq); ft.requests(sosReq) != 3 || later["id"] == told["id"] {
		t.Fatalf("the server back: %d SOS requests, the last %v", ft.requests(sosReq), later)
	}
	if raw, _ := os.ReadFile(c.familyPath()); strings.Contains(string(raw), `"sos"`) {
		t.Errorf("told, still in family.json: %s", raw)
	}
}

// e2eSOSPageEnv tells the child of TestSOSSafetyPageOnTheStack to run.
const e2eSOSPageEnv = "KARIO_E2E_SOS_PAGE"

// Settings' Safety and emergency page changes the SOS through
// settings.set, on the whole stack: the selftest's case at the page runs a
// step at a time, and the SOS as the Shell has it after each step changes
// as the case changed it on the page, in order. A contact added twice
// changes nothing; in minor mode the alarm goes off only after the
// parental PIN the system asked for; the case leaves the SOS as it found
// it.
func TestSOSSafetyPageOnTheStack(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end stack skipped in -short mode")
	}
	if os.Getenv(e2eSOSPageEnv) != "" {
		sosSafetyPageOnTheStack(t)
		return
	}
	go stagedPrefix()
	t.Parallel()
	prefix, err := stagedPrefix()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(prefix), "run-"+t.Name())
	r := runChild(t, nil, e2eSOSPageEnv+"=1", e2ePrefixEnv+"="+prefix, e2eRunFileEnv+"="+file)
	reapChild(file)
	r.report(t)
}

func sosSafetyPageOnTheStack(t *testing.T) {
	c, _ := e2eStack(t)
	boot, _, _ := strings.Cut(SelftestScript, "\n"+partMark)
	var out strings.Builder
	r := &Runner{C: c, Out: &out, Scale: raceScale}
	if !r.Run(boot + "\nat sys.idle 5000\n") {
		t.Fatalf("the boot:\n%s", out.String())
	}
	_, steps := caseWithStep(t, SelftestScript, "at safety")
	asked := tr.T("A parent's PIN is needed to change the SOS.")
	state := func() string {
		var contacts []string
		for _, x := range c.settings.SOSContacts {
			contacts = append(contacts, x.Number)
		}
		s := fmt.Sprintf("alarm off %v, number %q, contacts %v", c.settings.SOSAlarmOff, c.settings.SOSNumber, contacts)
		if c.minorOn() {
			s += ", minor mode"
		}
		if o, ok := overlayOf[*parentPadOverlay](c); ok && o.op == "verify" && o.why == asked {
			s += ", the PIN asked for"
		}
		return s
	}
	seen := []string{state()}
	for _, l := range steps {
		cmd, arg, _ := strings.Cut(strings.TrimSpace(l), " ")
		switch {
		case cmd == "" || strings.HasPrefix(cmd, "#"):
			continue
		case cmd == "require-tel":
			r.waitFor(func(string) bool { return c.HasTelephony() }, 3000)
			if !c.HasTelephony() {
				t.Skip("no phone-telephonyd (make telephonyd)")
			}
			continue
		}
		if err := r.step(cmd, arg); err != nil {
			t.Fatalf("%s: %v; the SOS so far:\n%s\nthe screen:\n%s", l, err, strings.Join(seen, "\n"), r.screen())
		}
		if s := state(); s != seen[len(seen)-1] {
			seen = append(seen, s)
		}
	}
	found := `alarm off false, number "", contacts []`
	want := []string{
		found,
		`alarm off true, number "", contacts []`,
		found,
		`alarm off false, number "120", contacts []`,
		found,
		`alarm off false, number "", contacts [13800000002]`,
		found,
		found + ", minor mode",
		found + ", minor mode, the PIN asked for",
		`alarm off true, number "", contacts [], minor mode`,
		found + ", minor mode",
		found,
	}
	if !slices.Equal(seen, want) {
		t.Errorf("the SOS as the Shell had it, step by step:\n%s\nwant\n%s", strings.Join(seen, "\n"), strings.Join(want, "\n"))
	}
}
