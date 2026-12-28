package chargercmd

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/power"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/ui"
)

// fakeMotor is the vibration motor: the pulses asked, and the error each
// gets.
type fakeMotor struct {
	pulses []time.Duration
	fail   error
}

func (m *fakeMotor) Vibrate(d time.Duration) error { m.pulses = append(m.pulses, d); return m.fail }
func (m *fakeMotor) Name() string                  { return "fake-vibrator" }

// ringingIn is telephonyd's event for a call ringing in from number.
func ringingIn(id, number string) ui.TelCall {
	return ui.TelCall{ID: id, Number: number, Dir: "in", State: "incoming"}
}

// The emergency service calls back after the emergency call, the screen
// gone dark: it lights and shows the call as telephonyd gives it, its
// number big, Answer focused, and rings at the Shell's ring volume, past
// the screen's time too. ↑ ↓ and the volume keys move between Answer and
// Decline; the call key answers, once: the ring stops, the page says so,
// and once telephonyd says the call is active the call page has it, with
// its controls (the keypad's tones, the speaker). The far end hangs up:
// the numbers' page again as it was, saying the call ended, the sound
// back on the earpiece. The log has the call's id, never its number.
func TestDataLockedAnswersTheCallBack(t *testing.T) {
	r, p := newSOSRig(t, &gbStatus)
	s := r.d.sound.(*fakeSound)
	r.d.ringVol = 0.6
	r.d.key(r.at(2*time.Second), "enter")
	r.d.dialed(r.at(2*time.Second), "112", "c1", nil)
	r.d.telCall(r.at(3*time.Second), ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: "active", Emergency: true})
	r.d.key(r.at(4*time.Second), "f4")
	r.d.telCall(r.at(4*time.Second), ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: "ended", Reason: "local", Emergency: true})
	r.d.tick(r.at(5*time.Second+lockedScreenTime), power.Supply{}, false)
	if r.d.on || r.d.page != pageSOS {
		t.Fatalf("after the emergency call: screen on %v, page %q", r.d.on, r.d.page)
	}

	r.d.telCall(r.at(2*time.Minute), ringingIn("c2", callBack))
	f := r.scr.last(t)
	if !r.d.on || f.Title != "Incoming call" || page(f) != callBack+"|[Answer]|Decline" || f.Body[0].Style != ui.StyleBig || f.Soft[1] != "Answer" ||
		f.Soft[2] != "Decline" {
		t.Fatalf("ringing: screen on %v, %q %q, soft keys %q", r.d.on, f.Title, page(f), f.Soft)
	}
	if got := strings.Join(s.ringtones, ","); got != "on" || !slices.Contains(s.volumes, "ring 0.6") {
		t.Errorf("ringing: the ringtone %q, volumes %q", got, s.volumes)
	}
	if c := callStatus(t, r.d); c["dir"] != "in" || c["state"] != "incoming" || c["ringing"] != true {
		t.Errorf("ringing: status %v", c)
	}
	r.d.tick(r.at(2*time.Minute+2*lockedScreenTime), power.Supply{}, false)
	if !r.d.on {
		t.Error("the screen went dark while the call rang")
	}
	for _, k := range []struct{ key, focus string }{{"down", rowDecline}, {"volup", rowAnswer}, {"voldown", rowDecline}, {"up", rowAnswer}} {
		r.d.key(r.at(5*time.Minute), k.key)
		if r.d.focused() != k.focus {
			t.Errorf("%s: focus %q, want %q", k.key, r.d.focused(), k.focus)
		}
	}
	r.d.key(r.at(5*time.Minute), "call")
	r.d.key(r.at(5*time.Minute), "call")
	if got := page(r.scr.last(t)); strings.Join(p.answers, ",") != "c2" || got != callBack+"|Answering…|[Answer]|Decline" ||
		strings.Join(s.ringtones, ",") != "on,off" {
		t.Errorf("answering: telephonyd answered %q, page %q, the ringtone %q", p.answers, got, s.ringtones)
	}
	r.d.answered(r.at(5*time.Minute), "c2", nil)
	r.d.telCall(r.at(5*time.Minute), ui.TelCall{ID: "c2", Number: callBack, Dir: "in", State: "active"})
	f = r.scr.last(t)
	if f.Title != "Incoming call" || page(f) != callBack+"|In call|[Hang up]|Speaker|Mute" || r.d.page != pageCall {
		t.Fatalf("answered: %q %q", f.Title, page(f))
	}
	for _, k := range []string{"5", "down", "enter"} {
		r.d.key(r.at(5*time.Minute), k)
	}
	if strings.Join(p.tones, ",") != "c2 5" || strings.Join(s.routes, ",") != ui.RouteSpeaker || strings.Join(s.voices, ",") != "on,off,on" {
		t.Errorf("in the call: tones %q, routes %q, the voice %q", p.tones, s.routes, s.voices)
	}

	r.d.telCall(r.at(6*time.Minute), ui.TelCall{ID: "c2", Number: callBack, Dir: "in", State: "ended", Reason: "remote"})
	f = r.scr.last(t)
	if f.Title != "Emergency call" || page(f) != "Call ended|"+sosOnly+"|[112]|999|911" || r.d.call != nil {
		t.Errorf("the call over: %q %q", f.Title, page(f))
	}
	if strings.Join(s.routes, ",") != ui.RouteSpeaker+","+ui.RouteEarpiece || strings.Join(s.voices, ",") != "on,off,on,off" ||
		strings.Join(s.ringtones, ",") != "on,off" {
		t.Errorf("the call over: routes %q, the voice %q, the ringtone %q", s.routes, s.voices, s.ringtones)
	}
	for _, w := range []string{"incoming call c2", "ringing: on (ring)", "incoming call c2: answering", "ringing: off", "incoming call c2: active",
		"incoming call: speaker on", "incoming call c2: ended remote"} {
		if !slices.Contains(r.logs, w) {
			t.Errorf("log %q: no %q", r.logs, w)
		}
	}
	for _, l := range r.logs {
		if strings.Contains(l, callBack) {
			t.Errorf("the log has the caller's number: %q", l)
		}
	}
}

// On the data locked page a call rings in: the end key declines it (the
// ring stops, the page says the call is ending, OK does nothing more);
// telephonyd failing to is said and the call rings again; Back declines
// it then, and once telephonyd ends it as rejected the data locked page
// is back with the row that was focused, saying the call was declined
// until the next key. A withheld number shows as unknown. On the 6T the
// volume keys move to Decline and the power key declines; on Answer it
// answers; an answer that fails is said and the call rings again, and may
// be answered again; the caller giving up is a missed call.
func TestDataLockedDeclinesACall(t *testing.T) {
	r := newLockedRig(t, shellWhy)
	p, s := &fakePhone{}, &fakeSound{}
	r.d.phone, r.d.sound = p, s
	r.d.begin(r.at(0), power.Supply{}, false)
	r.d.key(r.at(time.Second), "down")
	r.d.telCall(r.at(2*time.Second), ringingIn("c2", callBack))
	r.d.key(r.at(3*time.Second), "f4")
	r.d.key(r.at(3*time.Second), "enter")
	if got := page(r.scr.last(t)); strings.Join(p.hangups, ",") != "c2" || len(p.answers) != 0 || got != callBack+"|Ending call…|[Answer]|Decline" ||
		strings.Join(s.ringtones, ",") != "on,off" {
		t.Errorf("declining: hung up %q, answered %q, page %q, the ringtone %q", p.hangups, p.answers, got, s.ringtones)
	}
	r.d.hungUp(r.at(4*time.Second), "c2", errors.New("no such call"))
	if got := page(r.scr.last(t)); got != callBack+"|Hanging up failed: no such call|[Answer]|Decline" || strings.Join(s.ringtones, ",") != "on,off,on" {
		t.Errorf("declining failed: page %q, the ringtone %q", got, s.ringtones)
	}
	r.d.key(r.at(5*time.Second), "esc")
	r.d.telCall(r.at(6*time.Second), ui.TelCall{ID: "c2", Number: callBack, Dir: "in", State: "ended", Reason: "rejected"})
	f := r.scr.last(t)
	if strings.Join(p.hangups, ",") != "c2,c2" || f.Title != "Data locked" || !strings.HasPrefix(page(f), "Declined|The phone's data is locked") ||
		r.d.focused() != actPoweroff || r.d.call != nil {
		t.Errorf("declined: hung up %q, %q %q, focus %q", p.hangups, f.Title, page(f), r.d.focused())
	}
	r.d.key(r.at(7*time.Second), "up")
	if got := page(r.scr.last(t)); strings.HasPrefix(got, "Declined") || r.d.focused() != actReboot {
		t.Errorf("the next key: %q, focus %q", got, r.d.focused())
	}

	r.d.telCall(r.at(8*time.Second), ringingIn("c3", ""))
	if got := page(r.scr.last(t)); got != "Unknown number|[Answer]|Decline" {
		t.Errorf("a withheld number: %q", got)
	}
	r.d.key(r.at(9*time.Second), "voldown")
	r.d.key(r.at(9*time.Second), "power")
	r.d.telCall(r.at(10*time.Second), ui.TelCall{ID: "c3", Dir: "in", State: "ended", Reason: "rejected"})
	r.d.telCall(r.at(11*time.Second), ringingIn("c4", callBack))
	r.d.key(r.at(12*time.Second), "power")
	r.d.answered(r.at(13*time.Second), "c4", errors.New("no incoming call with that id"))
	if got := page(r.scr.last(t)); strings.Join(p.hangups, ",") != "c2,c2,c3" || strings.Join(p.answers, ",") != "c4" ||
		got != callBack+"|Answering failed: no incoming call with that id|[Answer]|Decline" || !r.d.ringing {
		t.Errorf("the power key: hung up %q, answered %q, page %q, ringing %v", p.hangups, p.answers, got, r.d.ringing)
	}
	r.d.key(r.at(14*time.Second), "enter")
	r.d.telCall(r.at(15*time.Second), ui.TelCall{ID: "c4", Number: callBack, Dir: "in", State: "ended", Reason: "missed"})
	f = r.scr.last(t)
	if strings.Join(p.answers, ",") != "c4,c4" || !strings.HasPrefix(page(f), "Missed call|") || r.d.focused() != actReboot || r.d.ringing ||
		strings.Join(s.ringtones, ",") != "on,off,on,off,on,off,on,off,on,off" {
		t.Errorf("missed: answered %q, page %q, focus %q, the ringtone %q", p.answers, page(f), r.d.focused(), s.ringtones)
	}
	for _, w := range []string{"incoming call c2: declining", "incoming call c2: hanging up failed: no such call", "incoming call c2: ended rejected",
		"incoming call c4: answering failed: no incoming call with that id", "incoming call c4: ended missed"} {
		if !slices.Contains(r.logs, w) {
			t.Errorf("log %q: no %q", r.logs, w)
		}
	}
}

// A call ringing in beside the screen's is declined at once, the screen's
// call going on as it was, nothing ringing: beside an emergency call
// before its dial is answered and once active, beside a call ringing and
// beside one answered. Told of the call again (telephonyd reconnecting),
// the screen does not decline it twice. The answered call hung up from
// the call page, the numbers' page it rang over is back.
func TestDataLockedDeclinesASecondCall(t *testing.T) {
	r, p := newSOSRig(t, &gbStatus)
	s := r.d.sound.(*fakeSound)
	r.d.key(r.at(2*time.Second), "enter")
	r.d.telCall(r.at(2*time.Second), ringingIn("c2", "555"))
	r.d.dialed(r.at(3*time.Second), "112", "c1", nil)
	active := ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: "active", Emergency: true}
	r.d.telCall(r.at(3*time.Second), active)
	r.d.telCall(r.at(4*time.Second), ringingIn("c3", callBack))
	r.d.telCalls(r.at(5*time.Second), []ui.TelCall{active, ringingIn("c3", callBack)})
	f := r.scr.last(t)
	if strings.Join(p.hangups, ",") != "c2,c3" || r.d.page != pageCall || f.Title != "Emergency call" || page(f) != "112|In call|[Hang up]|Speaker|Mute" ||
		len(s.ringtones) != 0 {
		t.Errorf("beside the emergency call: hung up %q, %q %q, the ringtone %q", p.hangups, f.Title, page(f), s.ringtones)
	}
	r.d.telCall(r.at(6*time.Second), ui.TelCall{ID: "c3", Number: callBack, Dir: "in", State: "ended", Reason: "rejected"})
	if r.d.page != pageCall || r.d.call == nil || r.d.call.ID != "c1" {
		t.Errorf("the call declined ended: page %q, call %+v", r.d.page, r.d.call)
	}
	r.d.telCall(r.at(7*time.Second), ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: "ended", Reason: "remote", Emergency: true})

	r.d.telCall(r.at(8*time.Second), ringingIn("c4", callBack))
	r.d.telCall(r.at(9*time.Second), ringingIn("c5", "555"))
	if got := page(r.scr.last(t)); got != callBack+"|[Answer]|Decline" || r.d.call.ID != "c4" || strings.Join(p.hangups, ",") != "c2,c3,c5" {
		t.Errorf("beside a call ringing: %q, hung up %q", got, p.hangups)
	}
	r.d.key(r.at(10*time.Second), "call")
	r.d.telCall(r.at(10*time.Second), ui.TelCall{ID: "c4", Number: callBack, Dir: "in", State: "active"})
	r.d.telCall(r.at(11*time.Second), ringingIn("c6", "555"))
	if got := page(r.scr.last(t)); got != callBack+"|In call|[Hang up]|Speaker|Mute" || strings.Join(p.hangups, ",") != "c2,c3,c5,c6" ||
		strings.Join(s.ringtones, ",") != "on,off" {
		t.Errorf("beside a call answered: %q, hung up %q, the ringtone %q", got, p.hangups, s.ringtones)
	}
	r.d.key(r.at(12*time.Second), "enter")
	r.d.telCall(r.at(12*time.Second), ui.TelCall{ID: "c4", Number: callBack, Dir: "in", State: "ended", Reason: "local"})
	if f := r.scr.last(t); strings.Join(p.hangups, ",") != "c2,c3,c5,c6,c4" || f.Title != "Emergency call" || page(f) != "Call ended|"+sosOnly+"|[112]|999|911" {
		t.Errorf("hung up: hung up %q, %q %q", p.hangups, f.Title, page(f))
	}
	for _, w := range []string{"incoming call c2: declined beside call 112", "incoming call c3: declined beside call c1",
		"incoming call c5: declined beside call c4", "incoming call c6: declined beside call c4", "incoming call c4: hanging up"} {
		if count(r.logs, w) != 1 {
			t.Errorf("log %q: not one %q", r.logs, w)
		}
	}
}

// The progress screen of a move into encryption shows no call ringing in
// and declines none, nor does a screen restarting the phone.
func TestDataLockedLeavesACallAloneWhileMovingOrLeaving(t *testing.T) {
	r := newLockedRig(t, "")
	p := &fakePhone{}
	r.d.phone, r.d.sound, r.d.moving = p, &fakeSound{}, filepath.Join(t.TempDir(), "moving")
	r.d.begin(r.at(0), power.Supply{}, false)
	r.d.telCall(r.at(time.Second), ringingIn("c1", callBack))
	if r.d.call != nil || r.d.ringing || len(p.hangups) != 0 || r.scr.last(t).Screen != "datamoving" {
		t.Errorf("moving: call %+v, ringing %v, hung up %q, screen %q", r.d.call, r.d.ringing, p.hangups, r.scr.last(t).Screen)
	}

	l := newLockedRig(t, shellWhy)
	lp := &fakePhone{}
	l.d.phone, l.d.sound = lp, &fakeSound{}
	l.d.begin(l.at(0), power.Supply{}, false)
	l.d.key(l.at(time.Second), "enter")
	l.d.telCall(l.at(2*time.Second), ringingIn("c1", callBack))
	if l.d.call != nil || l.d.ringing || len(lp.hangups) != 0 || page(l.scr.last(t)) != "Restarting…" {
		t.Errorf("restarting: call %+v, ringing %v, hung up %q, page %q", l.d.call, l.d.ringing, lp.hangups, page(l.scr.last(t)))
	}
	for _, logs := range [][]string{r.logs, l.logs} {
		if !slices.Contains(logs, "incoming call c1: not shown on this screen") {
			t.Errorf("log %q", logs)
		}
	}
}

// The ring follows the Shell's sound mode. The silent mode setting:
// vibrate, no ringtone, the motor pulsing 800 ms at once and then at the
// ticks 1.5 s apart at least, the page saying so. The sound switch
// overrides the setting: silent, neither, the page saying so; ring, the
// ringtone at once at the Shell's ring volume, and again on the next
// phone-audiod; vibrate again, the motor at once. A position the screen
// does not know is logged and changes nothing. A motor failing is said
// once. Once answered, nothing rings or pulses, nor on the next
// phone-audiod; with no motor, vibrate mode is quiet.
func TestDataLockedRingsInTheShellsSoundMode(t *testing.T) {
	r := newLockedRig(t, shellWhy)
	s, m := &fakeSound{}, &fakeMotor{}
	r.d.phone, r.d.sound, r.d.motor, r.d.silent, r.d.ringVol = &fakePhone{}, s, m, true, 0.7
	r.d.begin(r.at(0), power.Supply{}, false)
	r.d.telCall(r.at(time.Second), ringingIn("c1", callBack))
	if got := page(r.scr.last(t)); got != callBack+"|Silent mode · vibrate|[Answer]|Decline" || len(s.ringtones) != 0 ||
		!slices.Equal(m.pulses, []time.Duration{800 * time.Millisecond}) || !slices.Contains(r.logs, "ringing: on (vibrate)") {
		t.Errorf("silent mode: page %q, the ringtone %q, pulses %v, log %q", got, s.ringtones, m.pulses, r.logs)
	}
	for _, at := range []time.Duration{2 * time.Second, 3 * time.Second, 4 * time.Second, 5 * time.Second} {
		r.d.tick(r.at(at), power.Supply{}, false)
	}
	if len(m.pulses) != 3 {
		t.Errorf("the ticks: pulses %v", m.pulses)
	}
	r.d.soundSwitched(r.at(6*time.Second), ui.SoundSilent)
	r.d.tick(r.at(8*time.Second), power.Supply{}, false)
	if got := page(r.scr.last(t)); got != callBack+"|Silent mode · no vibration|[Answer]|Decline" || len(s.ringtones) != 0 || len(m.pulses) != 3 {
		t.Errorf("switched to silent: page %q, the ringtone %q, pulses %v", got, s.ringtones, m.pulses)
	}
	r.d.soundSwitched(r.at(9*time.Second), ui.SoundRing)
	r.d.audioUp("r2")
	if got := page(r.scr.last(t)); got != callBack+"|[Answer]|Decline" || strings.Join(s.ringtones, ",") != "on,on" ||
		strings.Join(s.volumes, ",") != "ring 0.7,ring 0.7" || len(m.pulses) != 3 {
		t.Errorf("switched to ring: page %q, the ringtone %q, volumes %q, pulses %v", got, s.ringtones, s.volumes, m.pulses)
	}
	r.d.soundSwitched(r.at(10*time.Second), ui.SoundVibrate)
	r.d.soundSwitched(r.at(10*time.Second), "loud")
	r.d.soundSwitched(r.at(10*time.Second), ui.SoundVibrate)
	if strings.Join(s.ringtones, ",") != "on,on,off" || len(m.pulses) != 4 || r.d.soundMode() != ui.SoundVibrate ||
		count(r.logs, "sound switch: vibrate") != 1 || !slices.Contains(r.logs, `sound switch: unknown position "loud"`) {
		t.Errorf("switched to vibrate: the ringtone %q, pulses %v, log %q", s.ringtones, m.pulses, r.logs)
	}
	m.fail = errors.New("input/output error")
	r.d.tick(r.at(12*time.Second), power.Supply{}, false)
	r.d.tick(r.at(14*time.Second), power.Supply{}, false)
	if len(m.pulses) != 6 || count(r.logs, "vibration motor fake-vibrator: input/output error") != 1 {
		t.Errorf("the motor failing: pulses %v, log %q", m.pulses, r.logs)
	}

	r.d.key(r.at(15*time.Second), "call")
	r.d.tick(r.at(17*time.Second), power.Supply{}, false)
	r.d.audioUp("r3")
	if c := callStatus(t, r.d); len(m.pulses) != 6 || strings.Join(s.ringtones, ",") != "on,on,off" || c["ringing"] != false || c["answering"] != true {
		t.Errorf("answering: pulses %v, the ringtone %q, status %v", m.pulses, s.ringtones, c)
	}
	r.d.telCall(r.at(18*time.Second), ui.TelCall{ID: "c1", Number: callBack, Dir: "in", State: "ended", Reason: "remote"})
	r.d.motor = nil
	r.d.telCall(r.at(20*time.Second), ringingIn("c2", callBack))
	r.d.tick(r.at(22*time.Second), power.Supply{}, false)
	if len(m.pulses) != 6 || len(s.ringtones) != 3 || !r.d.ringing {
		t.Errorf("no motor: pulses %v, the ringtone %q, ringing %v", m.pulses, s.ringtones, r.d.ringing)
	}
}

// Every word of the ringing call's page, and of what the screen says of
// the call after, is translated (zh-Hans, zh-Hant, es): none is the
// English.
func TestDataLockedCallBackIsTranslated(t *testing.T) {
	words := func(r *lockedRig) []string {
		r.d.phone, r.d.sound, r.d.silent = &fakePhone{}, &fakeSound{}, true
		r.d.begin(r.at(0), power.Supply{}, false)
		var out []string
		add := func() {
			f := r.d.frame(r.at(time.Second))
			out = append(append(out, f.Title, f.Soft[1], f.Soft[2]), strings.Split(page(f), "|")...)
		}
		r.d.telCall(r.at(time.Second), ringingIn("c1", ""))
		add()
		r.d.soundSwitched(r.at(time.Second), ui.SoundSilent)
		add()
		r.d.key(r.at(time.Second), "down")
		add()
		r.d.key(r.at(time.Second), "up")
		r.d.key(r.at(time.Second), "call")
		add()
		r.d.answered(r.at(time.Second), "c1", errors.New("x"))
		add()
		r.d.telCall(r.at(time.Second), ui.TelCall{ID: "c1", Dir: "in", State: "active"})
		add()
		r.d.telCall(r.at(time.Second), ui.TelCall{ID: "c1", Dir: "in", State: "ended", Reason: "missed"})
		add()
		r.d.telCall(r.at(time.Second), ringingIn("c2", ""))
		r.d.key(r.at(time.Second), "f4")
		r.d.telCall(r.at(time.Second), ui.TelCall{ID: "c2", Dir: "in", State: "ended", Reason: "rejected"})
		add()
		return out
	}
	english := words(newLockedRig(t, shellWhy))
	for _, lang := range []string{i18n.SimplifiedChinese, i18n.TraditionalChinese, i18n.Spanish} {
		r := newLockedRig(t, shellWhy)
		i18n.SetLang(lang)
		got := words(r)
		if len(got) != len(english) {
			t.Fatalf("%s: %q, English %q", lang, got, english)
		}
		for i, w := range got {
			if english[i] != "" && w == english[i] {
				t.Errorf("%s: %q not translated", lang, english[i])
			}
		}
	}
	r := newLockedRig(t, shellWhy)
	i18n.SetLang(i18n.SimplifiedChinese)
	r.d.phone, r.d.sound = &fakePhone{}, &fakeSound{}
	r.d.begin(r.at(0), power.Supply{}, false)
	r.d.telCall(r.at(time.Second), ringingIn("c1", callBack))
	if f := r.scr.last(t); f.Title != "\u6765\u7535" || f.Soft[1] != "\u63a5\u542c" || f.Soft[2] != "\u62d2\u7edd" {
		t.Errorf("zh-Hans: %q, %q", f.Title, f.Soft)
	}
}
