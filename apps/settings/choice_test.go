package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// menuOf is a row's trailing text and its values as its menu lists them,
// the one in force ticked: "15 s: Off [15 s] 30 s 1 min". Hidden actions
// (← and → on a row that steps) are in no menu.
func menuOf(n ui.Node) string {
	var cs []string
	for _, a := range n.Actions {
		if a.Hidden {
			continue
		}
		if a.Checked {
			a.Label = "[" + a.Label + "]"
		}
		cs = append(cs, a.Label)
	}
	return n.Trailing + ": " + strings.Join(cs, " ")
}

// choices is menuOf a row whose menu picks one value: such a row has no
// primary action, so OK (or a tap) opens the menu, not a page.
func choices(t *testing.T, n ui.Node) string {
	t.Helper()
	if n.PrimaryAction() != nil {
		t.Errorf("%s has a primary action, so OK does not open its menu: %+v", n.ID, n.Actions)
	}
	return menuOf(n)
}

// Settings' short lists of one value are one row each, as the battery
// saver's level is (owner 2026-12-09, A): Keypad lock's auto lock and
// screen off, each app's daily limit in Screen time, the USB mode. The row
// says the value in force and its menu lists the values, that one ticked;
// no row of its own for each value (Keypad lock, USB), no page of its own
// (the daily limit's).
func TestChoiceRows(t *testing.T) {
	i18ntest.SetLang(t, "en")
	var p app
	raw := `{"settings": {"auto_lock": 15, "screen_off": 60}, "auto_lock_choices": [0, 15, 30, 60],
		"screen_off_choices": [15, 30, 60, 120, 300, 600, 1800], "usb": {"mode": "mtp"}}`
	for _, s := range []string{raw, wellbeingGet} {
		if err := json.Unmarshal([]byte(s), &p.s); err != nil {
			t.Fatal(err)
		}
	}
	lock := p.lockScreen()
	if got := choices(t, node(lock, ui.SettingAutoLock)); got != "15 s: Off [15 s] 30 s 1 min" {
		t.Errorf("auto lock: %q", got)
	}
	if got := choices(t, node(lock, ui.SettingScreenOff)); got != "1 min: 15 s 30 s [1 min] 2 min 5 min 10 min, uses more battery 30 min, uses more battery" {
		t.Errorf("screen off: %q", got)
	}
	for _, n := range lock.Body {
		if n.Focusable() && n.ID != ui.SettingAutoLock && n.ID != ui.SettingScreenOff {
			t.Errorf("Keypad lock: a row of its own for a value: %+v", n)
		}
	}
	// Its trailing text stays today's time, as the section's other rows;
	// the subtitle says the limit.
	calc := node(p.screenTimeScreen(), "st:com.phone.calc")
	if got := choices(t, calc); got != "1 h 15 min: No limit 15 min a day 30 min a day [1 h a day]" || calc.Subtitle != "This week 1 h 25 min · 1 h a day" {
		t.Errorf("the calculator's limit: %q, %q", got, calc.Subtitle)
	}
	usb := node(p.usbScreen(), ui.SettingUSBMode)
	if got := choices(t, usb); got != "File transfer (MTP): Network sharing [File transfer (MTP)]" || usb.Title != "Use USB for" || !strings.HasPrefix(usb.Subtitle, "In the computer's file manager") {
		t.Errorf("USB: %q, %+v", got, usb)
	}
	p.s.USB.Mode = ""
	if usb := node(p.usbScreen(), ui.SettingUSBMode); menuOf(usb) != "Network sharing: [Network sharing] File transfer (MTP)" || !strings.HasPrefix(usb.Subtitle, "In a browser") {
		t.Errorf("USB, the default: %+v", usb)
	}
	for _, n := range p.usbScreen().Body {
		if n.Focusable() && n.ID != ui.SettingUSBMode {
			t.Errorf("USB: a row of its own for a mode: %+v", n)
		}
	}
}

// A value chosen from a row's menu goes to settings.set and the row says
// the system's answer; no page opens.
func TestChoiceSetsInPlace(t *testing.T) {
	others := make(chan ui.Msg, 256)
	p, shell, unbuffered := fakeShellWith(t, others)
	reqs := make(chan ui.Msg, 256)
	go func() {
		for m := range unbuffered {
			reqs <- m
		}
	}()
	calc := strings.Replace(wellbeingGet, `"limit": 60`, `"limit": 30`, 1)
cases:
	for _, c := range []struct {
		state  string
		page   func() ui.Screen
		ev     sdk.ActionEvent
		want   ui.SettingArgs
		answer string
		// shown is menuOf the row after the answer, sub its subtitle.
		shown, sub string
	}{
		{`{"settings": {"auto_lock": 15}, "auto_lock_choices": [0, 15, 30, 60]}`, p.lockScreen,
			sdk.ActionEvent{Screen: "lock", Node: ui.SettingAutoLock, Action: "lock:60"}, ui.SettingArgs{Key: ui.SettingAutoLock, Value: 60},
			`{"settings": {"auto_lock": 60}, "auto_lock_choices": [0, 15, 30, 60]}`, "1 min: Off 15 s 30 s [1 min]", ""},
		{`{"settings": {"screen_off": 0}, "screen_off_choices": [15, 30, 60, 600]}`, p.lockScreen,
			sdk.ActionEvent{Screen: "lock", Node: ui.SettingScreenOff, Action: "screen:600"}, ui.SettingArgs{Key: ui.SettingScreenOff, Value: 600},
			`{"settings": {"screen_off": 600}, "screen_off_choices": [15, 30, 60, 600]}`, "10 min: 15 s 30 s 1 min [10 min, uses more battery]",
			"Uses more battery: the screen draws the most"},
		{wellbeingGet, p.screenTimeScreen,
			sdk.ActionEvent{Screen: "screentime", Node: "st:com.phone.calc", Action: "lim:30"}, ui.SettingArgs{Key: ui.SettingScreenLimit, Value: 30, Text: "com.phone.calc"},
			calc, "1 h 15 min: No limit 15 min a day [30 min a day] 1 h a day", "This week 1 h 25 min · 30 min a day"},
		{`{"usb": {"mode": "network"}}`, p.usbScreen,
			sdk.ActionEvent{Screen: "usb", Node: ui.SettingUSBMode, Action: "usb:mtp"}, ui.SettingArgs{Key: ui.SettingUSBMode, Value: 1},
			`{"usb": {"mode": "mtp"}}`, "File transfer (MTP): Network sharing [File transfer (MTP)]",
			"In the computer's file manager, as other phones are: Windows Explorer, Linux file managers; on a Mac, Android File Transfer or OpenMTP. With a lock-screen PIN, only once the phone is unlocked"},
	} {
		what := c.ev.Node + " " + c.ev.Action
		pushed := make(chan string, 1)
		p.a.Post(func() {
			if err := json.Unmarshal([]byte(c.state), &p.s); err != nil {
				t.Error(err)
			}
			s := c.page()
			p.push(s)
			pushed <- s.ID
		})
		id := <-pushed
		for m := range others {
			if m.T == ui.MsgPush && m.Screen != nil && m.Screen.ID == id {
				break
			}
		}
		opened := make(chan bool, 1)
		p.a.Post(func() {
			n := len(p.pages)
			p.action(c.ev)
			opened <- len(p.pages) != n
		})
		if <-opened {
			t.Errorf("%s: a page opened", what)
		}
	set:
		for {
			select {
			case m := <-reqs:
				if m.Cap != ui.CapSettingsSet {
					continue
				}
				var args ui.SettingArgs
				if err := json.Unmarshal(m.Args, &args); err != nil || args != c.want {
					t.Fatalf("%s: sent %s, want %+v", what, m.Args, c.want)
				}
				// app.set shows the press before it sends the request, and
				// its answer replaces the whole state: that early update must
				// not end the case, or the answer lands in the next one.
			early:
				for {
					select {
					case m := <-others:
						if m.T == ui.MsgPush && m.Screen != nil {
							t.Errorf("%s: page %s opened", what, m.Screen.ID)
						}
					default:
						break early
					}
				}
				if err := shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: json.RawMessage(c.answer)}); err != nil {
					t.Fatal(err)
				}
				break set
			case <-time.After(3 * time.Second):
				t.Errorf("%s: nothing sent", what)
				continue cases
			}
		}
		end := time.After(3 * time.Second)
	shown:
		for {
			select {
			case m := <-others:
				if m.T == ui.MsgPush && m.Screen != nil {
					t.Errorf("%s: page %s opened", what, m.Screen.ID)
				}
				if m.T != ui.MsgUpdate || m.Screen == nil || m.Screen.ID != id {
					continue
				}
				if n := node(*m.Screen, c.ev.Node); menuOf(n) == c.shown && n.Subtitle == c.sub {
					break shown
				}
			case <-end:
				t.Fatalf("%s: the row does not say %q, %q", what, c.shown, c.sub)
			}
		}
	}
}
