package shell

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// lockedSOSRig is newSOSRig's Shell with two emergency contacts, locked
// with a PIN or by the keypad.
func lockedSOSRig(t *testing.T, pin bool) *sosRig {
	r := newSOSRig(t, "13800000002", "13900007771")
	r.loop(func() {
		r.c.booted = time.Now().Add(-bootDuration)
		r.c.cfg.W, r.c.cfg.H = 40, 24
		r.c.lock.pin = pin
		r.c.lockNow("test")
	})
	return r
}

// callLabel is the page's choice calling number: with the contact
// book's name for it after it, if it has one.
func callLabel(c *Core, number string) string {
	if name := c.contactName(number); name != "" {
		return tr.T("Call %s (%s)", number, name)
	}
	return tr.T("Call %s", number)
}

// armed lets OK answer the top dialog at once, past its first moment.
func armed(c *Core) {
	if o := c.topOverlay(); o != nil {
		c.overlayShown[o] = time.Now().Add(-time.Second)
	}
}

func dialled(t *testing.T, r *sosRig, want ...string) {
	t.Helper()
	until(t, r.c, "the call", func() bool { dials, _, _ := r.got(); return len(dials) >= len(want) })
	if dials, _, _ := r.got(); !slices.Equal(dials, want) {
		t.Fatalf("dialled %q, want %q", dials, want)
	}
}

// On the locked phone the right soft key, labelled, brings up the
// emergency information without unlocking: a call for each emergency
// contact, then Close; Back goes back to the lock screen. From the PIN pad
// too, its digits dropped; OK on a contact calls that contact, the page
// and the pad gone, the phone still locked. Only what the Shell had before
// is used here: there the right soft key did nothing, and no number but
// an emergency one could be called locked.
func TestLockScreenCallsAnEmergencyContact(t *testing.T) {
	r := lockedSOSRig(t, true)
	c := r.c
	r.loop(func() {
		if got := c.Frame(Device{Width: 240, Height: 320}).Soft; got != [3]string{tr.T("Unlock"), "", tr.T("Emergency")} {
			t.Errorf("the locked soft keys %q", got)
		}
		c.Key(Named(KeyF2))
		f := c.Frame(Device{Width: 240, Height: 320})
		want := []string{callLabel(c, "13800000002"), callLabel(c, "13900007771"), tr.T("Close")}
		if f.Overlay == nil || f.Overlay.Title != tr.T("Emergency information") || !slices.Equal(f.Overlay.Choices, want) || f.Overlay.Choice != 0 || !c.secureLocked() {
			t.Errorf("the right soft key: %+v, secure lock %v", f.Overlay, c.secureLocked())
			return
		}
		if f.Soft[2] != "" {
			t.Errorf("the right soft key still says %q over the page", f.Soft[2])
		}
		c.Key(Named(KeyEsc))
		if len(c.overlays) != 0 || !c.secureLocked() {
			t.Errorf("Back: %d overlays, secure lock %v", len(c.overlays), c.secureLocked())
			return
		}

		c.Key(Runes("1"))
		c.Key(Runes("3"))
		pad, _ := c.topOverlay().(*lockPadOverlay)
		c.Key(Named(KeyF2))
		if f := c.Frame(Device{Width: 240, Height: 320}); f.Overlay == nil || f.Overlay.Title != tr.T("Emergency information") || pad == nil || pad.digits != "" {
			t.Errorf("the right soft key on the PIN pad: %+v, pad %+v", f.Overlay, pad)
			return
		}
		c.Key(Named(KeyRight))
		armed(c)
		c.Key(Named(KeyEnter))
		if len(c.overlays) != 0 || !c.secureLocked() {
			t.Errorf("after the call: %d overlays, secure lock %v", len(c.overlays), c.secureLocked())
		}
	})
	if !t.Failed() {
		dialled(t, r, "13900007771")
	}
}

// Typed on the locked phone's PIN pad, every number but an emergency one
// is still refused, an emergency contact's too (the page calls those): a
// stranger's number dials nothing.
func TestLockedKeypadRefusesOtherNumbers(t *testing.T) {
	r := lockedSOSRig(t, true)
	c := r.c
	r.loop(func() {
		for _, n := range []string{"13700001234", "13900007771"} {
			c.Key(Named(KeyCall))
			pad, ok := c.topOverlay().(*lockPadOverlay)
			if !ok {
				t.Error("the call key: no PIN pad")
				return
			}
			for _, d := range n {
				c.Key(Runes(string(d)))
			}
			c.Key(Named(KeyCall))
			if pad.note != tr.T("Only emergency numbers can be called while locked") || !pad.bad {
				t.Errorf("%s with the call key: %+v", n, pad)
			}
			c.Key(Named(KeyEsc))
		}
		c.Key(Named(KeyCall))
		for _, d := range "110" {
			c.Key(Runes(string(d)))
		}
		c.Key(Named(KeyCall))
	})
	if !t.Failed() {
		dialled(t, r, "110")
	}
}

// The page shows the owner's name and the medical notes above the calls,
// on both renderers, the PIN pad naming the key in the text renderer;
// keys from a computer cannot answer it. Without a PIN (the keypad lock)
// it is the same; where an ordinary call cannot go out the page says why
// and dials nothing. With nothing to show, the right soft key is not
// labelled and does nothing.
func TestLockScreenEmergencyInformation(t *testing.T) {
	r := lockedSOSRig(t, false)
	c := r.c
	r.loop(func() {
		for _, a := range []ui.SettingArgs{{Key: ui.SettingSOSName, Text: "Zhang San"}, {Key: ui.SettingSOSMedical, Text: "Allergic: penicillin"}} {
			if err := c.sosSet(a); err != nil {
				t.Error(err)
				return
			}
		}
		if !c.locked() || c.secureLocked() {
			t.Errorf("locked %v, secure %v", c.locked(), c.secureLocked())
			return
		}
		if s := c.Render().Plain(); !strings.Contains(s, "F2"+tr.T("Emergency")) {
			t.Errorf("the text renderer's lock screen does not name the right soft key:\n%s", s)
		}
		c.Key(Named(KeyF2))
		o, ok := overlayOf[*sosInfoOverlay](c)
		if !ok {
			t.Errorf("the right soft key: overlays %T", c.overlays)
			return
		}
		lines := []string{tr.T("Name: %s", "Zhang San"), tr.T("Medical notes: %s", "Allergic: penicillin")}
		if f := c.Frame(Device{Width: 240, Height: 320}); f.Overlay == nil || !slices.Equal(f.Overlay.Lines, lines) ||
			!slices.Equal(f.Overlay.Footer, []string{tr.T("OK calls the contact chosen · Back closes")}) {
			t.Errorf("the page's frame: %+v", f.Overlay)
		}
		s := c.Render().Plain()
		for _, w := range append(lines, tr.T("Emergency information"), callLabel(c, "13800000002"), tr.T("Close"), tr.T("Enter calls the contact chosen · Esc closes")) {
			if !pageSays(s, w) {
				t.Errorf("the text renderer's page does not say %q:\n%s", w, s)
			}
		}
		if !refusesInjected(o) {
			t.Error("a computer's keys could call from the locked phone")
		}

		c.settings.Airplane = true
		armed(c)
		c.Key(Named(KeyCall))
		why := telWhyText(tr, ui.TelWhyAirplane, false)
		if f := c.Frame(Device{Width: 240, Height: 320}); f.Overlay == nil || f.Overlay.Note != why || !f.Overlay.NoteBad {
			t.Errorf("in airplane mode: %+v", f.Overlay)
			return
		}
		if s := c.Render().Plain(); !strings.Contains(s, strings.Fields(why)[0]) {
			t.Errorf("in airplane mode the text renderer's page does not say why:\n%s", s)
		}
		c.settings.Airplane = false
		c.Key(Named(KeyEnter))
		if len(c.overlays) != 0 || !c.locked() {
			t.Errorf("after the call: overlays %T, locked %v", c.overlays, c.locked())
		}
	})
	if t.Failed() {
		return
	}
	dialled(t, r, "13800000002")

	pin := lockedSOSRig(t, true)
	pin.loop(func() {
		if err := pin.c.sosSet(ui.SettingArgs{Key: ui.SettingSOSName, Text: "Zhang San"}); err != nil {
			t.Error(err)
			return
		}
		pin.c.Key(Runes("1"))
		if s := pin.c.Render().Plain(); !pageSays(s, tr.T("F2 emergency information")) {
			t.Errorf("the PIN pad does not name the right soft key:\n%s", s)
		}
	})

	bare := newSOSRig(t)
	bare.loop(func() {
		c := bare.c
		c.lock.pin = true
		c.lockNow("test")
		if got := c.Frame(Device{Width: 240, Height: 320}).Soft[2]; got != "" {
			t.Errorf("nothing set: the right soft key says %q", got)
		}
		c.Key(Named(KeyF2))
		if len(c.overlays) != 0 {
			t.Errorf("nothing set: the right soft key brought up %T", c.overlays)
		}
	})
}

// pageSays is whether the text renderer's screen s shows w, which in a
// longer language may wrap over rows inside the page's border.
func pageSays(s, w string) bool {
	return strings.Contains(nospace(strings.NewReplacer("║", "", "│", "").Replace(s)), nospace(w))
}

// A contact's name, however long, follows the number on the page, so that
// where the choice is cut it is the name's end, never the number: in the
// text renderer here, in phone-paint at 188 pixels on a 240-pixel screen.
func TestSOSInfoKeepsTheNumberWhole(t *testing.T) {
	r := lockedSOSRig(t, false)
	c := r.c
	r.loop(func() {
		name := "María José Fernández de la Vega"
		c.settings.SOSContacts[1].Name = name
		c.Key(Named(KeyF2))
		f := c.Frame(Device{Width: 240, Height: 320})
		if f.Overlay == nil || len(f.Overlay.Choices) != 3 || f.Overlay.Choices[1] != tr.T("Call %s (%s)", "13900007771", name) {
			t.Errorf("the page's choices: %+v", f.Overlay)
			return
		}
		if s := c.Render().Plain(); !strings.Contains(s, tr.T("Call %s", "13900007771")) {
			t.Errorf("the text renderer cut the number:\n%s", s)
		}
	})
}

// sos_name and sos_medical: kept on one line, at most 40 and 200
// characters, "" clearing them; settings.get's "sos" has them and their
// limits; minor mode asks for the parental PIN, as for the contacts.
func TestSOSInfoSettings(t *testing.T) {
	lt, _, ks := minorCore(t)
	c := lt.c
	set := func(key, text string) error {
		var got error
		if !c.sosSetting(ui.SettingArgs{Key: key, Text: text}, func(err error) { got = err }) {
			t.Fatalf("%s is not the SOS's", key)
		}
		return got
	}
	if err := set(ui.SettingSOSName, "  Zhang\n San\t"); err != nil || c.settings.SOSName != "Zhang San" {
		t.Fatalf("the name: %v, %q", err, c.settings.SOSName)
	}
	if err := set(ui.SettingSOSMedical, "Blood type O\nPenicillin allergy"); err != nil || c.settings.SOSMedical != "Blood type O Penicillin allergy" {
		t.Fatalf("the notes: %v, %q", err, c.settings.SOSMedical)
	}
	if err := set(ui.SettingSOSName, strings.Repeat("é", maxSOSName+1)); err == nil || c.settings.SOSName != "Zhang San" {
		t.Fatalf("a name too long: %v, %q", err, c.settings.SOSName)
	}
	if err := set(ui.SettingSOSName, strings.Repeat("é", maxSOSName)); err != nil {
		t.Fatalf("a name at the limit, in characters: %v", err)
	}
	if err := set(ui.SettingSOSName, "Zhang San"); err != nil {
		t.Fatal(err)
	}
	if err := set(ui.SettingSOSMedical, strings.Repeat("o", maxSOSMedical)); err != nil {
		t.Fatalf("notes at the limit: %v", err)
	}
	view, _ := c.settingsGet()[ui.SettingSOS].(map[string]any)
	if view["name"] != "Zhang San" || view["medical"] != strings.Repeat("o", maxSOSMedical) || view["name_max"] != maxSOSName || view["medical_max"] != maxSOSMedical {
		t.Fatalf("settings.get's sos: %v", view)
	}
	ks.SetParentPIN("", "1357")
	c.setMinor(true)
	var got error
	c.sosSetting(ui.SettingArgs{Key: ui.SettingSOSName}, func(err error) { got = err })
	if c.settings.SOSName != "Zhang San" {
		t.Fatal("minor mode: the name cleared without the parental PIN")
	}
	enterPIN(lt, "1357")
	if got != nil || c.settings.SOSName != "" {
		t.Fatalf("minor mode after the PIN: %v, %q", got, c.settings.SOSName)
	}
}
