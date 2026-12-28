package shell

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ui"
)

// input: the renderer says device id (on bus) came or went; ok: it can
// press OK.
func (r *touchRig) input(id int, kind, name, bus string, added, ok bool) {
	r.t.Helper()
	b, _ := json.Marshal(map[string]any{"t": "input", "kind": kind, "name": name, "added": added, "ok": ok, "id": id, "bus": bus})
	if _, err := r.out.Write(append(b, '\n')); err != nil {
		r.t.Fatal(err)
	}
	r.idle()
	r.do(func() {})
}

// An app that runs hears when the keys the phone types with outside a text
// field change (14 §5, 22 §5): on a 9-key phone (ref-t9, ref-flip) a
// Bluetooth keyboard paired makes them a keyboard's, and the last keyboard
// going the 9-key pad's again; on a touchscreen phone (the 6T) a USB
// keyboard makes them a keyboard's, from none. The phone's own keys, a
// mouse, a device that cannot press OK (a remote's buttons) and a second
// keyboard change nothing. An app started meanwhile has the keypad of
// then. Before, an app had the keypad it started with alone.
func TestAppsHearTheKeypad(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t)
	heard := make(chan string, 16)
	hear := func(m ui.Msg) {
		if m.Event == ui.EventKeypad {
			heard <- m.Value
		}
	}
	r.events.Store(&hear)
	hears := func(what string, want ...string) {
		t.Helper()
		var got []string
		for {
			wait := 5 * time.Second
			if len(got) >= len(want) {
				wait = 300 * time.Millisecond
			}
			select {
			case k := <-heard:
				if got = append(got, k); len(got) <= len(want) {
					continue
				}
			case <-time.After(wait):
			}
			break
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: the app heard %q, want %q", what, got, want)
		}
	}
	env := func(want string) {
		t.Helper()
		var got []string
		r.do(func() { got = r.c.keypadEnv() })
		if w := []string{ui.EnvKeypad + "=" + want}; want == "" && got != nil || want != "" && !slices.Equal(got, w) {
			t.Fatalf("an app started now has %q, want %s=%s", got, ui.EnvKeypad, want)
		}
	}

	r.do(func() {
		r.c.cfg.SKU.Touch = false
		r.c.SetKeypad(string(ime.T9Pad))
	})
	env(ui.KeypadT9)
	r.input(1, "keyboard", "tca8418", "i2c", true, true)
	r.input(2, "keyboard", "gpio-keys", "host", true, false)
	r.input(3, "mouse", "BT Mouse", "bluetooth", true, true)
	r.input(4, "keyboard", "BT Remote", "bluetooth", true, false)
	hears("the phone's own keys, a mouse, a remote")
	r.input(5, "keyboard", "BT Keyboard", "bluetooth", true, true)
	hears("a Bluetooth keyboard paired", ui.KeypadQwerty)
	env(ui.KeypadQwerty)
	r.input(6, "keyboard", "USB Keyboard", "usb", true, true)
	r.input(5, "keyboard", "BT Keyboard", "bluetooth", false, true)
	hears("a second keyboard, the first one gone")
	r.input(6, "keyboard", "USB Keyboard", "usb", false, true)
	hears("the last keyboard gone", ui.KeypadT9)
	env(ui.KeypadT9)

	r.do(func() { r.c.cfg.SKU.Touch = true })
	env("")
	r.input(7, "keyboard", "USB Keyboard", "usb", true, true)
	hears("a USB keyboard on a touchscreen phone", ui.KeypadQwerty)
	r.input(7, "keyboard", "USB Keyboard", "usb", false, true)
	hears("the USB keyboard gone", "")
}
