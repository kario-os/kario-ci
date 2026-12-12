package shell

import (
	"bytes"
	"log"
	"strings"
	"testing"
	"time"
)

// The OnePlus 6T's touchscreen as phone-paint reports it: its taps press
// OK, the phone's keys do not; and what the accessibility shortcut says
// where only the touchscreen chooses.
const (
	sixTTouch     = `{"t":"input","name":"Synaptics RMI4 Touch Sensor","kind":"touchscreen","added":true,"ok":true}`
	needsKeyboard = "The magnifier needs a keyboard: it follows the focus, and a touch does nothing under it"
)

// tapAsThePhone is a tap as phone-paint on a panel passes it on: none at
// all while the frame drawn is magnified (paint/src/main.rs, takes_touch).
func tapAsThePhone(r *touchRig, x, y float64, hit TouchHit) bool {
	if r.frame().Magnify > 0 {
		return false
	}
	r.tap(x, y, hit)
	return true
}

// powerEntry is the index of label among the power menu's items as drawn.
func powerEntry(t *testing.T, c *Core, label string) int {
	t.Helper()
	item := -1
	_ = c.onLoop(func() error {
		if m, ok := powerMenu(c); ok {
			for i, it := range m.frame(c).Items {
				if it.Text == label {
					item = i
				}
			}
		}
		return nil
	})
	if item < 0 {
		t.Fatalf("no %q in the power menu", label)
	}
	return item
}

// The power menu, and the question asking again for its choice, are never
// magnified, so the renderer takes their taps: Power off tapped asks
// again. Closed, the page is magnified again. Before, the menu was zoomed
// with the rest, the renderer dropped every tap, and on the 6T, whose
// power key only closes the menu, nothing but a forced restart powered
// the phone off (the owner's report on image 017, 2026-12-05).
func TestTapThePowerMenuUnderTheMagnifier(t *testing.T) {
	r := newTouchRig(t, "touch")
	for _, line := range []string{sixTPower, sixTVolume, sixTTouch, btKeyboard} {
		if _, err := r.out.Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	r.idle()
	_ = r.c.onLoop(func() error {
		r.c.booted = time.Now().Add(-bootDuration)
		r.c.settings.A11y.ShortcutAsked = true
		r.c.Key(Named(KeyA11y))
		return nil
	})
	if f := r.frame(); f.Magnify != 2 {
		t.Fatalf("the accessibility shortcut: magnify %v", f.Magnify)
	}
	_ = r.c.onLoop(func() error { r.c.PowerKey(true); return nil })
	if f := r.frame(); f.Magnify != 0 || f.Overlay == nil {
		t.Errorf("the power menu: magnify %v, overlay %v", f.Magnify, f.Overlay != nil)
	}
	item := powerEntry(t, r.c, tr.T("Power off"))
	if !tapAsThePhone(r, 120, 250, TouchHit{Area: "overlay", Kind: "menu", Item: ip(item)}) {
		t.Fatal("the renderer drops a tap on Power off: the power menu is magnified")
	}
	until(t, r.c, "the question Power off the phone?", func() bool {
		d, ok := overlayOf[*confirmOverlay](r.c)
		if ok {
			r.c.overlayShown[d] = time.Now().Add(-time.Second)
		}
		return ok && d.text == tr.T("Power off the phone?")
	})
	if f := r.frame(); f.Magnify != 0 {
		t.Errorf("the question: magnify %v", f.Magnify)
	}
	if !tapAsThePhone(r, 120, 170, TouchHit{Area: "overlay", Kind: "confirm", Choice: ip(0)}) {
		t.Fatal("the renderer drops a tap on the question")
	}
	until(t, r.c, "Power off answered", func() bool { return r.c.toast != nil && r.c.toast.body == tr.T("Not a phone: it stays on") })
	if f := r.frame(); f.Magnify != 2 || f.Overlay != nil {
		t.Errorf("the power menu gone: magnify %v, overlay %v", f.Magnify, f.Overlay != nil)
	}
}

// The screen going off ends the magnifier (as on Android): pressing the
// power key twice puts back a screen the shortcut zoomed by accident, and
// the journal says so. Before, it stayed zoomed until both volume keys
// were pressed together again, which a hand round the phone does not
// know to do.
func TestScreenOffEndsTheMagnifier(t *testing.T) {
	c := menuCore(t)
	var said bytes.Buffer
	c.log = log.New(&said, "", 0)
	c.settings.A11y.ShortcutAsked = true
	c.Key(Named(KeyA11y))
	if magnified(c) != 2 {
		t.Fatalf("the shortcut: magnified %v", magnified(c))
	}
	c.PowerKey(false)
	if !c.ScreenOff() {
		t.Fatal("the power key left the screen on")
	}
	c.nfc.powerAt = time.Time{}
	c.PowerKey(false)
	if c.ScreenOff() || magnified(c) != 0 {
		t.Errorf("off and on again: screen off %v, magnified %v", c.ScreenOff(), magnified(c))
	}
	for _, want := range []string{"a11y shortcut: the magnifier on (2×)", "magnifier off (the screen went off)"} {
		if !strings.Contains(said.String(), want) {
			t.Errorf("the log has no %q:\n%s", want, said.String())
		}
	}
}

// The magnifier follows the focus and the renderer takes no touch under
// it: where nothing but the touchscreen chooses (the 6T with no keyboard)
// the shortcut leaves it off and says why; with a keyboard it zooms, and
// the keyboard gone, it ends. Before, the 6T was left zoomed with no way
// to tap or choose anything.
func TestMagnifierNeedsAKeyboard(t *testing.T) {
	c := menuCore(t)
	reported(t, c, sixTPower, sixTVolume, sixTTouch)
	c.settings.A11y.ShortcutAsked = true
	c.Key(Named(KeyA11y))
	if magnified(c) != 0 || c.a11y.magnifying {
		t.Fatalf("the 6T with no keyboard: magnified %v", magnified(c))
	}
	if c.toast == nil || c.toast.body != tr.T(needsKeyboard) {
		t.Errorf("the shortcut said nothing of why: %+v", c.toast)
	}
	reported(t, c, btKeyboard)
	c.Key(Named(KeyA11y))
	if magnified(c) != 2 {
		t.Fatalf("with a keyboard: magnified %v", magnified(c))
	}
	reported(t, c, btKeyboardRm)
	if magnified(c) != 0 || c.toast == nil || c.toast.body != tr.T("Magnification off") {
		t.Errorf("the keyboard gone: magnified %v, toast %+v", magnified(c), c.toast)
	}
}

// magnified is how much the frame drawn now zooms (0: not).
func magnified(c *Core) float64 {
	var f Frame
	c.a11yFrame(&f)
	return f.Magnify
}

// On the 6T with no keyboard the power menu takes taps, and its own keys
// as ever: the volume keys set the volume and the power key only closes
// the menu. So the power and a volume key squeezed again and again, the
// volume key's repeats running on as the menu opens, never power the
// phone off.
func TestPowerMenuSqueezedNoKeyboard(t *testing.T) {
	c := menuCore(t)
	reported(t, c, sixTPower, sixTVolume, sixTTouch)
	for i := range 3 {
		c.nfc.powerAt = time.Time{}
		c.PowerKey(true)
		m, ok := powerMenu(c)
		if !ok {
			t.Fatalf("squeeze %d: a long press opened no power menu", i)
		}
		for range 5 {
			c.Press(Named(KeyVolDown))
		}
		if m.sel != 0 {
			t.Errorf("squeeze %d: the volume keys moved the highlight to %q", i, selected(m))
		}
		c.PowerKey(false)
		if _, ok := powerMenu(c); ok || c.toast != nil && c.toast.body == tr.T("Not a phone: it stays on") {
			t.Fatalf("squeeze %d: the power key left the menu open (%v) or powered off (%+v)", i, ok, c.toast)
		}
	}
}
