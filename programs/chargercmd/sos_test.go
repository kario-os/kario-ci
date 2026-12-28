package chargercmd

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
	"github.com/kario-os/kario/hal/power"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

const sosOnly = "Only emergency numbers can be called from here."

// fakePhone is telephonyd as the screen's dialer: what was dialled,
// answered, hung up, muted ("<id> on|off") and sent as tones ("<id>
// <tones>"); the answers the tests give themselves.
type fakePhone struct{ dials, answers, hangups, mutes, tones []string }

func (p *fakePhone) dial(number string)      { p.dials = append(p.dials, number) }
func (p *fakePhone) answer(id string)        { p.answers = append(p.answers, id) }
func (p *fakePhone) hangup(id string)        { p.hangups = append(p.hangups, id) }
func (p *fakePhone) mute(id string, on bool) { p.mutes = append(p.mutes, id+" "+onOff(on)) }
func (p *fakePhone) dtmf(id, tones string)   { p.tones = append(p.tones, id+" "+tones) }

// fakeSound is phone-audiod as the call page's: the routes asked, the
// call volumes set ("<output> <level>") and the ring's ("ring <level>"),
// the ringback, the voice and the ringtone turned on and off ("on",
// "off") and the runs it came back with, in turn.
type fakeSound struct{ routes, volumes, rings, voices, ringtones, backs []string }

func (s *fakeSound) route(speaker bool) {
	s.routes = append(s.routes, map[bool]string{false: ui.RouteEarpiece, true: ui.RouteSpeaker}[speaker])
}
func (s *fakeSound) volume(output string, v float64) {
	s.volumes = append(s.volumes, fmt.Sprintf("%s %.1f", output, v))
}
func (s *fakeSound) ringVolume(v float64) { s.volumes = append(s.volumes, fmt.Sprintf("ring %.1f", v)) }
func (s *fakeSound) tone(name string, on bool) {
	switch name {
	case toneRingback:
		s.rings = append(s.rings, onOff(on))
	case toneVoice:
		s.voices = append(s.voices, onOff(on))
	case toneRing:
		s.ringtones = append(s.ringtones, onOff(on))
	default:
		panic("no tone " + name)
	}
}
func (s *fakeSound) back(run string) { s.backs = append(s.backs, run) }

var gbStatus = telStatus{Emergency: []string{"112", "999", "911"}, EmergencyCountry: "gb"}

// newSOSRig is the data locked screen lit, telephonyd's status st (nil:
// not connected), the emergency numbers' page open; phone-audiod is
// r.d.sound, a fakeSound.
func newSOSRig(t *testing.T, st *telStatus) (*lockedRig, *fakePhone) {
	t.Helper()
	r := newLockedRig(t, shellWhy)
	p := &fakePhone{}
	r.d.phone, r.d.sound = p, &fakeSound{}
	r.d.begin(r.at(0), power.Supply{}, false)
	if st != nil {
		r.d.telUp(r.at(0), *st)
	}
	r.d.key(r.at(time.Second), "call")
	return r, p
}

// Emergency is the data locked page's third row: OK on it, or the
// call key anywhere on the page, opens the emergency numbers, those
// telephonyd says where the phone is (112 and 911 while it said none),
// the first focused; Back or the end key goes back to the row.
func TestDataLockedOffersTheEmergencyNumbers(t *testing.T) {
	r := newLockedRig(t, shellWhy)
	r.d.phone = &fakePhone{}
	r.d.begin(r.at(0), power.Supply{}, false)
	for _, k := range []string{"down", "down", "enter"} {
		r.d.key(r.at(time.Second), k)
	}
	f := r.scr.last(t)
	if f.Title != "Emergency call" || page(f) != "No phone service|"+sosOnly+"|[112]|911" || f.Soft[1] != "Call" || f.Soft[2] != "Back" ||
		f.Body[f.Focus].ID != "sos:112" || r.d.focused() != "112" || len(r.acts) != 0 {
		t.Errorf("without telephonyd: %q %q, soft %q, focus %d, acts %v", f.Title, page(f), f.Soft, f.Focus, r.acts)
	}
	r.d.key(r.at(2*time.Second), "down")
	r.d.telUp(r.at(2*time.Second), gbStatus)
	if got := page(r.scr.last(t)); got != sosOnly+"|112|999|[911]" {
		t.Errorf("telephonyd's numbers, the focus kept on 911: %q", got)
	}
	if !slices.Contains(r.logs, "emergency numbers: 112 911 (phone-telephonyd not connected)") ||
		!slices.Contains(r.logs, "phone-telephonyd: emergency numbers 112 999 911 (GB)") {
		t.Errorf("log %q", r.logs)
	}
	for _, k := range []string{"esc", "up", "down"} {
		r.d.key(r.at(3*time.Second), k)
	}
	if f := r.scr.last(t); f.Title != "Data locked" || f.Soft[1] != "Emergency" {
		t.Errorf("back: %q, soft %q", f.Title, f.Soft)
	}
	r.d.key(r.at(4*time.Second), "up")
	r.d.key(r.at(4*time.Second), "call")
	r.d.key(r.at(4*time.Second), "f4")
	r.d.key(r.at(4*time.Second), "call")
	if f := r.scr.last(t); f.Title != "Emergency call" || page(f) != sosOnly+"|[112]|999|911" || len(r.acts) != 0 {
		t.Errorf("the call key on Power off: %q %q, acts %v", f.Title, page(f), r.acts)
	}
}

// OK dials the number focused: the call's page as the Shell's call screen
// has it (the number, its state, Hang up focused) follows telephonyd's
// events; the screen stays on through the call; the end key hangs up,
// and the numbers' page says the call ended.
func TestDataLockedDialsAnEmergencyNumber(t *testing.T) {
	r, p := newSOSRig(t, &gbStatus)
	r.d.key(r.at(2*time.Second), "down")
	r.d.key(r.at(2*time.Second), "enter")
	f := r.scr.last(t)
	if strings.Join(p.dials, ",") != "999" || f.Title != "Emergency call" || page(f) != "999|Calling…|[Hang up]|Speaker" || f.Soft[1] != "Hang up" ||
		f.Body[0].Style != ui.StyleBig || f.Body[f.Focus].ID != "hangup" {
		t.Fatalf("dialled %v: %q %q, soft %q", p.dials, f.Title, page(f), f.Soft)
	}
	r.d.dialed(r.at(3*time.Second), "999", "c7", nil)
	r.d.telCall(r.at(3*time.Second), ui.TelCall{ID: "c3", Number: "555", State: "incoming"})
	r.d.telCall(r.at(3*time.Second), ui.TelCall{ID: "c7", Number: "999", Dir: "out", State: "dialing", Waiting: ui.TelWaitModem, Emergency: true})
	if got := page(r.scr.last(t)); got != "999|Waiting for the modem…|[Hang up]|Speaker" {
		t.Errorf("waiting: %q", got)
	}
	r.d.telCall(r.at(4*time.Second), ui.TelCall{ID: "c7", Number: "999", Dir: "out", State: "alerting", Emergency: true})
	if got := page(r.scr.last(t)); got != "999|Ringing…|[Hang up]|Speaker" {
		t.Errorf("alerting: %q", got)
	}
	r.d.telCall(r.at(5*time.Second), ui.TelCall{ID: "c7", Number: "999", Dir: "out", State: "active", Emergency: true, Connected: r.at(5 * time.Second).Unix()})
	r.d.tick(r.at(70*time.Second+lockedScreenTime), power.Supply{}, false)
	if got := page(r.scr.last(t)); !r.d.on || got != "999|In call 02:05|[Hang up]|Speaker|Mute" {
		t.Errorf("in the call, past the screen's time: on %v, %q", r.d.on, got)
	}
	for _, k := range []string{"up", "f4", "f4", "enter"} {
		r.d.key(r.at(80*time.Second+lockedScreenTime), k)
	}
	if got := page(r.scr.last(t)); strings.Join(p.hangups, ",") != "c7" || got != "999|Ending call…|[Hang up]|Speaker|Mute" {
		t.Errorf("hung up %v: %q", p.hangups, got)
	}
	r.d.telCall(r.at(81*time.Second+lockedScreenTime), ui.TelCall{ID: "c7", Number: "999", State: "ended", Reason: "local"})
	if f := r.scr.last(t); page(f) != "Call ended|"+sosOnly+"|112|[999]|911" || r.d.call != nil {
		t.Errorf("ended: %q", page(f))
	}
	want := []string{"emergency call 999 from the data locked screen", "emergency call 999: call c7", "emergency call c7: alerting",
		"emergency call c7: active", "emergency call c7: hanging up", "emergency call c7: ended local"}
	for _, w := range want {
		if !slices.Contains(r.logs, w) {
			t.Errorf("log %q: no %q", r.logs, w)
		}
	}
	r.d.key(r.at(82*time.Second+lockedScreenTime), "up")
	if got := page(r.scr.last(t)); got != sosOnly+"|[112]|999|911" {
		t.Errorf("the next key: %q", got)
	}
}

// Only telephonyd's emergency numbers are dialled: the numbers' page
// takes no digits (the call page's keypad only sends tones), and any
// other is refused, 911 too where it is not one.
func TestDataLockedDialsOnlyEmergencyNumbers(t *testing.T) {
	r, p := newSOSRig(t, &telStatus{Emergency: []string{"112", "999"}, EmergencyCountry: "gb"})
	for _, k := range []string{"9", "1", "1", "#"} {
		r.d.key(r.at(2*time.Second), k)
	}
	n := len(r.scr.frames)
	for _, number := range []string{"12345", "911", ""} {
		r.d.dial(number)
	}
	if len(p.dials) != 0 || len(p.tones) != 0 || r.d.call != nil || r.d.page != pageSOS || len(r.scr.frames) != n ||
		!slices.Contains(r.logs, "12345 is not an emergency number here: not dialled") || !slices.Contains(r.logs, "911 is not an emergency number here: not dialled") {
		t.Errorf("dialled %v, call %v, page %q, log %q", p.dials, r.d.call, r.d.page, r.logs)
	}
}

// What a dial came to is said as the Shell's systemDial says it: without
// telephonyd or a modem there is no phone service; refusals beside
// another call in the Shell's words; anything else, and a call that
// failed on the network, the modem did not place it.
func TestDataLockedSaysWhyACallFailed(t *testing.T) {
	r, p := newSOSRig(t, nil)
	r.d.key(r.at(2*time.Second), "enter")
	if f := r.scr.last(t); len(p.dials) != 0 || page(f) != "Cannot call 112: no phone service|No phone service|"+sosOnly+"|[112]|911" {
		t.Errorf("no telephonyd: dialled %v, %q", p.dials, page(f))
	}
	r.d.telUp(r.at(3*time.Second), gbStatus)
	for err, want := range map[error]string{
		errors.New(svc.TelErrNoModem):        "Cannot call 112: no phone service",
		errors.New(svc.TelErrNoModemManager): "Cannot call 112: no phone service",
		errNoTelephonyd:                      "Cannot call 112: no phone service",
		errors.New(svc.TelErrEmergencyCall):  "Emergency call failed: An emergency call is in progress",
		errors.New("a call is ringing"):      "Emergency call failed: A call is ringing",
		errors.New("Modem: SIM busy"):        "Emergency call failed: The modem did not place the call",
		wire.ErrTimeout:                      "Emergency call failed: The modem did not place the call",
	} {
		r.d.key(r.at(4*time.Second), "enter")
		r.d.dialed(r.at(5*time.Second), "112", "", err)
		if f := r.scr.last(t); page(f) != want+"|"+sosOnly+"|[112]|999|911" || f.Body[0].Style != ui.StyleAccent || r.d.call != nil {
			t.Errorf("%v: %q", err, page(f))
		}
	}
	r.d.key(r.at(6*time.Second), "enter")
	r.d.dialed(r.at(6*time.Second), "112", "c2", nil)
	r.d.telCall(r.at(7*time.Second), ui.TelCall{ID: "c2", Number: "112", State: "ended", Reason: "failed", Error: "network: no service"})
	if got := page(r.scr.last(t)); got != "Emergency call failed: The modem did not place the call|"+sosOnly+"|[112]|999|911" {
		t.Errorf("failed on the network: %q", got)
	}
	r.d.dialed(r.at(8*time.Second), "112", "c4", nil)
	if r.d.call != nil || r.d.page != pageSOS {
		t.Errorf("an answer for no call: %v, %q", r.d.call, r.d.page)
	}
}

// The call's events may come before the dial's answer, and the end key
// before it: the call follows them all the same, the hang-up is sent once
// there is an id; a hang-up that fails is said and may be tried again.
func TestDataLockedCallBeforeTheDialIsAnswered(t *testing.T) {
	r, p := newSOSRig(t, &gbStatus)
	r.d.key(r.at(2*time.Second), "call")
	r.d.telCall(r.at(2*time.Second), ui.TelCall{ID: "c9", Number: "112", State: "alerting"})
	r.d.key(r.at(3*time.Second), "f4")
	if len(p.hangups) != 0 || page(r.scr.last(t)) != "112|Ending call…|[Hang up]|Speaker" {
		t.Errorf("hung up %v before the id: %q", p.hangups, page(r.scr.last(t)))
	}
	r.d.dialed(r.at(4*time.Second), "112", "c9", nil)
	if strings.Join(p.hangups, ",") != "c9" || r.d.call.State != "alerting" {
		t.Errorf("hung up %v, call %+v", p.hangups, r.d.call)
	}
	r.d.hungUp(r.at(5*time.Second), "c9", errors.New("no such call"))
	if got := page(r.scr.last(t)); got != "112|Ringing…|Hanging up failed: no such call|[Hang up]|Speaker" {
		t.Errorf("the hang-up failed: %q", got)
	}
	r.d.key(r.at(6*time.Second), "enter")
	if strings.Join(p.hangups, ",") != "c9,c9" {
		t.Errorf("tried again: %v", p.hangups)
	}
}

// telephonyd went away in the call: the screen has no phone service until
// it is back, and a call it no longer has ended with it.
func TestDataLockedCallWhenTelephonydGoesAway(t *testing.T) {
	r, _ := newSOSRig(t, &gbStatus)
	r.d.key(r.at(2*time.Second), "call")
	r.d.dialed(r.at(2*time.Second), "112", "c1", nil)
	r.d.telCalls(r.at(2*time.Second), []ui.TelCall{{ID: "c1", Number: "112", State: "active"}})
	r.d.telLost(r.at(3 * time.Second))
	if got := page(r.scr.last(t)); !strings.HasPrefix(got, "112|In call|") {
		t.Errorf("telephonyd away in the call: %q", got)
	}
	r.d.telUp(r.at(4*time.Second), gbStatus)
	r.d.telCalls(r.at(4*time.Second), nil)
	if got := page(r.scr.last(t)); got != "Emergency call failed: The modem did not place the call|"+sosOnly+"|[112]|999|911" || !slices.Contains(r.logs, "phone-telephonyd went away") {
		t.Errorf("back without the call: %q, log %q", got, r.logs)
	}
}

// settle returns once what was sent to the turn before it has run, and
// after its wait where the turn is held up (a service that does not
// answer) or full.
func TestSettleWaitsForTheTurnNoLongerThanItsWait(t *testing.T) {
	turn := inTurn()
	var done []int
	for i := range 3 {
		turn <- func() { time.Sleep(20 * time.Millisecond); done = append(done, i) }
	}
	if !settle(turn, 10*time.Second) || !slices.Equal(done, []int{0, 1, 2}) {
		t.Fatalf("settled with %v run", done)
	}
	held := make(chan struct{})
	defer close(held)
	turn <- func() { <-held }
	start := time.Now()
	if settle(turn, 100*time.Millisecond) || time.Since(start) > 5*time.Second {
		t.Errorf("held up: settled, or only after %s", time.Since(start))
	}
	for full := false; !full; {
		select {
		case turn <- func() {}:
		default:
			full = true
		}
	}
	start = time.Now()
	if settle(turn, 100*time.Millisecond) || time.Since(start) > 5*time.Second {
		t.Errorf("full: settled, or only after %s", time.Since(start))
	}
}

// Every word of the emergency pages is translated.
func TestDataLockedEmergencyCallIsTranslated(t *testing.T) {
	words := func(lang string) []string {
		r, _ := newSOSRig(t, nil)
		i18n.SetLang(lang)
		var out []string
		add := func() {
			f := r.d.frame(r.at(10 * time.Second))
			out = append(out, f.Title, f.Soft[1])
			if f.Soft[2] != "" {
				out = append(out, f.Soft[2])
			}
			for _, n := range f.Body {
				if !strings.HasPrefix(n.ID, "sos:") && n.Style != ui.StyleBig {
					out = append(out, n.Text+n.Title)
				}
			}
		}
		add()
		r.d.telUp(r.at(time.Second), gbStatus)
		for _, c := range []ui.TelCall{{State: "dialing"}, {State: "dialing", Waiting: ui.TelWaitRadio}, {State: "dialing", Waiting: ui.TelWaitModem},
			{State: "alerting"}, {State: "active"}, {State: "held"}} {
			c.ID, c.Number = "c1", "112"
			r.d.call, r.d.page = &c, pageCall
			add()
		}
		r.d.ending = true
		add()
		r.d.ending, r.d.speaker = false, true
		r.d.call = &ui.TelCall{ID: "c1", Number: "112", State: "active", Muted: true, DTMF: "12"}
		add()
		for _, o := range []route.Output{{Kind: route.Earpiece}, {Kind: route.Speaker}, {Kind: route.Wired, Mic: true}, {Kind: route.Wired}} {
			out = append(out, callVolumeShown(o, 0.5))
		}
		for _, err := range []error{errNoTelephonyd, errors.New(svc.TelErrEmergencyCall), errors.New("x")} {
			out = append(out, sosRefusal(err, "112"))
		}
		return append(out, tr.T("Call ended"), tr.T("Hanging up failed: %v", "x"), sosBusy("another call is being set up"), sosBusy("two calls already"),
			sosBusy("a call is ringing"))
	}
	english := words(i18n.English)
	for _, lang := range []string{i18n.SimplifiedChinese, i18n.TraditionalChinese, i18n.Spanish} {
		for i, w := range words(lang) {
			if w == english[i] || w == "" {
				t.Errorf("%s: %q not translated", lang, english[i])
			}
		}
	}
}

// phone-charger --data-locked with telephonyd's socket in --run-dir (a
// fake one): the numbers are telephonyd's; 999 is dialled and refused
// (no modem), the screen says so; 112 is dialled, the call's states
// shown; the end key hangs it up; Back, and Restart. The renderer's
// script (sosKeys) waits for each page.
func TestRunCallsFromTheDataLockedScreen(t *testing.T) {
	run := t.TempDir()
	var mu sync.Mutex
	var dials, hangups []string
	events := make(chan any, 8)
	hub, err := wire.ServeHub(filepath.Join(run, svc.TelephonydSock), func(method string, params json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case svc.TelStatus:
			return map[string]any{"radio": true, "emergency_numbers": gbStatus.Emergency, "emergency_country": "gb"}, nil
		case svc.TelCalls:
			return []ui.TelCall{}, nil
		case svc.TelDial:
			var a ui.DialArgs
			_ = json.Unmarshal(params, &a)
			dials = append(dials, a.Number)
			if a.Number != "112" {
				return nil, errors.New(svc.TelErrNoModem)
			}
			for _, st := range []string{"dialing", "alerting", "active"} {
				events <- map[string]any{"event": svc.TelEventCall, "call": ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: st, Emergency: true}}
			}
			return map[string]string{"call_id": "c1"}, nil
		case svc.TelHangup:
			var a ui.CallIDArgs
			_ = json.Unmarshal(params, &a)
			hangups = append(hangups, a.CallID)
			events <- map[string]any{"event": svc.TelEventCall, "call": ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: "ended", Reason: "local"}}
			return map[string]bool{"ok": true}, nil
		}
		return nil, errors.New("not here: " + method)
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for ev := range events {
			time.Sleep(30 * time.Millisecond)
			hub.Broadcast(ev)
		}
	}()
	held := filepath.Join(t.TempDir(), "phone-display.service")
	if err := os.WriteFile(held, []byte(shellWhy+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := runCharger(t, "sos", "", charging64, "--data-locked", held, "--run-dir", run)
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(dials, ",") != "999,112" || strings.Join(hangups, ",") != "c1" {
		t.Errorf("dialled %v, hung up %v", dials, hangups)
	}
	for _, w := range []string{"phone-telephonyd: emergency numbers 112 999 911 (GB)", "emergency call 999 failed: " + svc.TelErrNoModem,
		"emergency call 112 from the data locked screen", "emergency call c1: active", "emergency call c1: ended local", "dry run: would reboot"} {
		if !strings.Contains(r.log, w) {
			t.Errorf("log: no %q:\n%s", w, r.log)
		}
	}
	var call map[string]any
	for _, f := range r.frames {
		if b := f["body"].([]any); f["title"] == "Emergency call" && len(b) > 0 && b[0].(map[string]any)["text"] == "112" {
			call = f
		}
	}
	if call == nil || call["soft"].([]any)[1] != "Hang up" || call["body"].([]any)[0].(map[string]any)["style"] != ui.StyleBig {
		t.Errorf("the call's page %v", call)
	}
	if r.status["leaving"] != "reboot" || r.status["tel"] != true || r.status["country"] != "gb" || r.status["page"] != "" || r.status["call"] != nil {
		t.Errorf("status %v", r.status)
	}
}
