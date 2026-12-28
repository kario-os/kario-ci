package sdk

import (
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// A keypad event sets the keypad before the app hears of it: on a 9-key
// phone a keyboard paired, then gone; on a touchscreen phone one plugged
// in, then gone (none: ui.EnvKeypad unset). Before, an app had the keypad
// it started with alone.
func TestKeypadEvent(t *testing.T) {
	t.Setenv(ui.EnvKeypad, ui.KeypadT9)
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell := os.NewFile(uintptr(fds[1]), "shell")
	t.Cleanup(func() { shell.Close() })
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	a, err := New()
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 1)
	a.OnEvent = func(name, value string) {
		if name == ui.EventKeypad {
			_, set := os.LookupEnv(ui.EnvKeypad)
			got <- value + " " + Keypad() + " " + strconv.FormatBool(set)
		}
	}
	go func() { _ = a.Run() }()
	if k := Keypad(); k != ui.KeypadT9 {
		t.Fatalf("at the start: %q, want %s", k, ui.KeypadT9)
	}
	for _, k := range []string{ui.KeypadQwerty, ui.KeypadT9, "", ui.KeypadQwerty, ""} {
		if _, err := shell.Write([]byte(`{"t":"event","event":"keypad","value":"` + k + `"}` + "\n")); err != nil {
			t.Fatal(err)
		}
		select {
		case s := <-got:
			if want := k + " " + k + " " + strconv.FormatBool(k != ""); s != want {
				t.Errorf("the event %q: the app heard %q (its value, Keypad, set), want %q", k, s, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no keypad event %q", k)
		}
	}
}
