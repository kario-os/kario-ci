package sdk

import (
	"os"

	"github.com/kario-os/kario/ui"
)

// Keypad is the keys the phone types with outside a text field now:
// ui.KeypadT9, ui.KeypadQwerty, or "" on a touchscreen phone with no
// keyboard connected. It is ui.EnvKeypad, which each keypad event
// (ui.EventKeypad: a keyboard plugged in or paired, or the last one gone)
// sets before the app hears of it; an app that shows its keys by it shows
// them again on the event.
func Keypad() string { return os.Getenv(ui.EnvKeypad) }

func setKeypad(k string) {
	if k == "" {
		_ = os.Unsetenv(ui.EnvKeypad)
		return
	}
	_ = os.Setenv(ui.EnvKeypad, k)
}
