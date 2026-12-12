package main

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// started runs the app on a socket the test plays the Shell on, with
// one alarm on, on its main page; msgs gets what it sends but its hello.
func started(t *testing.T) (*clockApp, *wire.Conn, <-chan ui.Msg) {
	t.Helper()
	i18n.SetLang("en")
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell := wire.New(os.NewFile(uintptr(fds[1]), "shell"))
	t.Cleanup(func() { shell.Close() })
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	app, err := sdk.New()
	if err != nil {
		t.Fatal(err)
	}
	c := &clockApp{app: app, alarms: []ui.Alarm{{ID: "1", Time: "07:30", On: true}}, onMain: true}
	go app.Run()
	msgs := make(chan ui.Msg, 64)
	go func() {
		for {
			var m ui.Msg
			if shell.Recv(&m) != nil {
				return
			}
			if m.T != ui.MsgHello {
				msgs <- m
			}
		}
	}()
	app.Post(func() { app.Reset(c.mainScreen()) })
	<-msgs
	return c, shell, msgs
}

func next(t *testing.T, msgs <-chan ui.Msg) ui.Msg {
	t.Helper()
	select {
	case m := <-msgs:
		return m
	case <-time.After(2 * time.Second):
		t.Fatal("nothing from the app")
	}
	return ui.Msg{}
}

func row(m ui.Msg) (ui.Node, bool) {
	if m.Screen == nil {
		return ui.Node{}, false
	}
	for _, n := range m.Screen.Body {
		if n.ID == "a:1" {
			return n, true
		}
	}
	return ui.Node{}, false
}

// Every time the new alarm's time field says it takes can be typed where
// the system's on-screen keypad types (a phone with a touchscreen and no
// keys that type, the OnePlus 6T): its digits and the field's Accept, which
// has the + of "+10".
func TestTimeFieldAcceptsWhatItTakes(t *testing.T) {
	c, _, msgs := started(t)
	c.app.Post(func() { c.action(sdk.ActionEvent{Screen: "main", Action: "new"}) })
	m := next(t, msgs)
	var field ui.Node
	for _, n := range m.Screen.Body {
		if n.ID == "time" {
			field = n
		}
	}
	if field.Keyboard != ui.KeyboardNumber {
		t.Fatalf("the time field: %+v", field)
	}
	for _, s := range []string{"07:30", "0730", "730", "7:30", "+10", "+90"} {
		if _, ok := normalize(s); !ok {
			t.Errorf("%q not taken", s)
		}
		if rest := strings.Trim(s, "0123456789"+field.Accept); rest != "" {
			t.Errorf("%q: %q has no key on a keypad of digits and %q", s, rest, field.Accept)
		}
	}
}

// Switching an alarm off and deleting one show before the system answers.
func TestAlarmShownFirst(t *testing.T) {
	c, shell, msgs := started(t)
	c.app.Post(func() { c.action(sdk.ActionEvent{Screen: "main", Node: "a:1", Action: "toggle"}) })
	if m := next(t, msgs); m.T != ui.MsgUpdate {
		t.Fatalf("switched off: %s before the page", m.T)
	} else if n, _ := row(m); n.Trailing != tr.T("Off") {
		t.Fatalf("switched off: %+v", n)
	}
	set := next(t, msgs)
	data, _ := json.Marshal(ui.Alarm{ID: "1", Time: "07:30"})
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: set.Req, OK: true, Data: data})
	list := next(t, msgs)
	data, _ = json.Marshal([]ui.Alarm{{ID: "1", Time: "07:30"}})
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: list.Req, OK: true, Data: data})
	next(t, msgs)
	c.app.Post(func() { c.action(sdk.ActionEvent{Screen: "main", Node: "a:1", Action: "delete"}) })
	if m := next(t, msgs); m.T != ui.MsgUpdate {
		t.Fatalf("deleted: %s before the page", m.T)
	} else if _, ok := row(m); ok {
		t.Fatal("deleted: the alarm is still listed")
	}
}
