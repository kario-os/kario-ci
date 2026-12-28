package shell

import (
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ui"
)

// The keys the phone types with outside a text field as apps have them
// (ui.EnvKeypad): the phone's own keypad, none on a touchscreen phone (its
// keypad on screen is for text fields alone), but a keyboard's while one
// that types is plugged in or paired (USB, Bluetooth), on any phone. The
// apps that run hear of each change (ui.EventKeypad), so the browser's
// menu shows a 9-key pad's digits or a keyboard's letters as the keyboard
// comes and goes.

// appKeypad is ui.EnvKeypad's value now, "" for none.
func (c *Core) appKeypad() string {
	for _, d := range c.inputs.byID {
		if d.types && externalBus(d.bus) {
			return ui.KeypadQwerty
		}
	}
	if c.touchSKU() || c.keypad.own == "" && c.ime == nil {
		return ""
	}
	if c.ownKeypad() == ime.T9Pad {
		return ui.KeypadT9
	}
	return ui.KeypadQwerty
}

// keypadFollow tells the apps that run of a keypad other than the one they
// last had, at their start or by the event.
func (c *Core) keypadFollow() {
	k := c.appKeypad()
	if k == c.inputs.keypad {
		return
	}
	c.inputs.keypad = k
	c.log.Printf("input: the apps' keypad is now %q", k)
	for _, a := range c.apps {
		if a.running && a.ready {
			a.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventKeypad, Value: k})
		}
	}
}
