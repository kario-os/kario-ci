package main

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// started runs the app on a socket the test plays the Shell on, with
// one alarm on, on its main page; msgs gets what it sends but its hello.
func started(t *testing.T) (*clockApp, *wire.Conn, <-chan ui.Msg) {
	t.Helper()
	i18ntest.SetLang(t, "en")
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

// OK in a field of the new alarm saves it (once, a new alarm's repeat),
// the centre soft key saying so (docs/33 §1.2: an input comes with its
// submit), but only while the field holds something: in an empty one, the
// optional label above all, OK goes on to the next, as in any field
// without a submit.
func TestOKInAFieldSavesOnce(t *testing.T) {
	c, shell, msgs := started(t)
	// The page also asks for the holiday calendar its workdays go by.
	nextNotHolidays := func() ui.Msg {
		t.Helper()
		for {
			if m := next(t, msgs); m.T != ui.MsgReq || m.Cap != ui.CapHolidaysGet {
				return m
			}
		}
	}
	submits := func(m ui.Msg) string {
		t.Helper()
		if m.Screen == nil || m.Screen.ID != "new" {
			t.Fatalf("not the new alarm: %+v", m)
		}
		var got []string
		for _, n := range m.Screen.Body {
			if n.Kind == ui.KindInput {
				got = append(got, n.ID+"="+n.Submit)
			}
		}
		return strings.Join(got, " ")
	}
	c.app.Post(func() { c.action(sdk.ActionEvent{Screen: "main", Action: "new"}) })
	m := nextNotHolidays()
	if got := submits(m); got != "time= label=" {
		t.Fatalf("empty: %s", got)
	}
	if len(m.Screen.Actions) != 1 || m.Screen.Actions[0] != (ui.Action{ID: "save", Label: "Save"}) {
		t.Fatalf("the submit's label, the centre soft key's: %+v", m.Screen.Actions)
	}
	for _, step := range []struct{ field, value, want string }{
		{"time", "0730", "time=save label="},
		{"label", "Wake up", "time=save label=save"},
		{"time", " ", "time= label=save"},
		{"time", "+10", "time=save label=save"},
		{"label", "", "time=save label="},
	} {
		c.app.Post(func() {
			c.action(sdk.ActionEvent{Screen: "new", Node: step.field, Action: "changed", Value: step.value})
		})
		if got := submits(nextNotHolidays()); got != step.want {
			t.Fatalf("%s %q: %s, want %s", step.field, step.value, got, step.want)
		}
	}
	c.app.Post(func() {
		c.action(sdk.ActionEvent{Screen: "new", Node: "time", Action: "save", Value: "0730", Fields: map[string]string{"time": "0730", "label": ""}})
	})
	set := nextNotHolidays()
	var a ui.Alarm
	if set.T != ui.MsgReq || set.Cap != ui.CapAlarmSet || json.Unmarshal(set.Args, &a) != nil || a.Time != "07:30" || a.Daily || !a.On {
		t.Fatalf("saved: %+v %+v", set, a)
	}
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: set.Req, OK: true, Data: set.Args})
	if toast, pop := nextNotHolidays(), nextNotHolidays(); toast.Text != "Alarm set for 07:30" || pop.T != ui.MsgPop {
		t.Fatalf("after saving: %+v %+v", toast, pop)
	}
}

// The weekdays and the repeats reach tr.T through a variable, which
// scripts/i18n-check.py does not see: they are in every catalog.
func TestWeekdaysTranslated(t *testing.T) {
	names := append(append(slices.Clone(weekday), dayNames...), dayShort...)
	for _, r := range repeatOrder {
		names = append(names, repeatNames[r])
	}
	if lack := i18n.Lacking(localeFS, names...); len(lack) > 0 {
		t.Errorf("no translation: %q", lack)
	}
}

// The row says how the alarm repeats and, on, which day it rings next.
func TestAlarmRowSaysWhen(t *testing.T) {
	i18ntest.SetLang(t, "en")
	now := time.Date(2026, 12, 18, 21, 0, 0, 0, time.Local) // a Friday
	at := func(month time.Month, d, h int) int64 {
		return time.Date(2026, month, d, h, 0, 0, 0, time.Local).UnixMilli()
	}
	for _, tc := range []struct {
		a    ui.Alarm
		want string
	}{
		{ui.Alarm{On: true, Next: at(12, 18, 22)}, "Once · Rings today"},
		{ui.Alarm{On: true, Daily: true, Label: "Up", Next: at(12, 19, 7)}, "Up · Daily · Rings tomorrow"},
		{ui.Alarm{On: true, Workdays: true, Next: at(12, 21, 7)}, "Working days · Rings on Monday"},
		{ui.Alarm{On: true, Days: []int{6, 0}, Next: at(12, 19, 7)}, "Weekends · Rings tomorrow"},
		{ui.Alarm{On: true, Days: []int{0, 3, 1}, Next: at(12, 20, 7)}, "Mon Wed Sun · Rings on Sunday"},
		{ui.Alarm{Workdays: true, Next: at(12, 21, 7)}, "Working days"},
		{ui.Alarm{On: true, Workdays: true, Next: at(13, 4, 7)}, "Working days · Rings on January 4"},
	} {
		if got := subtitle(tc.a, now); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.a, got, tc.want)
		}
	}
}

// Switching an alarm off and deleting one show before the system answers.
func TestAlarmShownFirst(t *testing.T) {
	c, shell, msgs := started(t)
	c.app.Post(func() { c.action(sdk.ActionEvent{Screen: "main", Node: "a:1", Action: "off"}) })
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

// A switch, a delete and an edit the system did not keep for want of space
// (the Shell's write error) have the system say so: its sentence, nothing
// more once its dialog said it, the app's own sentence where the system
// cannot say. The list is read again and shows the alarm as the system
// kept it, not as asked; the edit page stays with what was typed, and
// saves it once there is room. Another refusal says why, as before.
// Before, a refused switch or delete said nothing and an edit showed the
// raw error.
func TestAlarmNotKeptStorageFull(t *testing.T) {
	const said = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again."
	const full = "write /var/lib/phone/shell/.alarms.json.1.tmp: no space left on device"
	c, shell, msgs := started(t)
	own := tr.T("The phone's storage is full, so the change was not saved. Free some space in Settings › My device › Storage, then try again.")
	step := func(what string, ok func(ui.Msg) bool) ui.Msg {
		t.Helper()
		m := next(t, msgs)
		for m.T == ui.MsgReq && m.Cap == ui.CapHolidaysGet {
			_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: json.RawMessage(`{"region":"CN","days_off":[],"workdays":[]}`)})
			m = next(t, msgs)
		}
		if !ok(m) {
			t.Fatalf("%s: %s %s %q", what, m.T, m.Cap, m.Text)
		}
		return m
	}
	asks := func(capability string) func(ui.Msg) bool {
		return func(m ui.Msg) bool { return m.T == ui.MsgReq && m.Cap == capability }
	}
	toast := func(text string) func(ui.Msg) bool {
		return func(m ui.Msg) bool { return m.T == ui.MsgToast && m.Text == text }
	}
	reply := func(m ui.Msg, v any, why string) {
		res := ui.Msg{T: ui.MsgRes, Req: m.Req, OK: why == "", Err: why}
		if why == "" {
			res.Data, _ = json.Marshal(v)
		}
		_ = shell.Send(res)
	}
	listedAs := func(state string) func(ui.Msg) bool {
		return func(m ui.Msg) bool {
			n, ok := row(m)
			return m.T == ui.MsgUpdate && ok && n.Trailing == tr.T(state)
		}
	}
	kept := []ui.Alarm{{ID: "1", Time: "07:30", On: true}}

	c.app.Post(func() { c.action(sdk.ActionEvent{Screen: "main", Node: "a:1", Action: "off"}) })
	step("switched off", listedAs("Off"))
	reply(step("switched off", asks(ui.CapAlarmSet)), nil, full)
	reply(step("a refused switch", asks(ui.CapStorageFull)), ui.StorageFullRes{Text: said}, "")
	step("a refused switch", toast(said))
	reply(step("a refused switch", asks(ui.CapAlarmList)), kept, "")
	step("a refused switch", listedAs("On"))

	c.app.Post(func() { c.action(sdk.ActionEvent{Screen: "main", Node: "a:1", Action: "delete"}) })
	step("deleted", func(m ui.Msg) bool { _, ok := row(m); return m.T == ui.MsgUpdate && !ok })
	reply(step("deleted", asks(ui.CapAlarmCancel)), nil, full)
	reply(step("a refused delete", asks(ui.CapStorageFull)), ui.StorageFullRes{Shown: true, Text: said}, "")
	reply(step("a refused delete, the dialog shown", asks(ui.CapAlarmList)), kept, "")
	step("a refused delete", listedAs("On"))

	c.app.Post(func() { c.action(sdk.ActionEvent{Screen: "main", Node: "a:1", Action: "edit"}) })
	step("edit", func(m ui.Msg) bool { return m.T == ui.MsgPush && m.Screen.ID == "edit" })
	typed := map[string]string{"time": "0645", "label": "Wake"}
	save := func(why string) {
		t.Helper()
		c.app.Post(func() { c.action(sdk.ActionEvent{Screen: "edit", Node: "save", Action: "save", Fields: typed}) })
		set := step("saved", asks(ui.CapAlarmSet))
		var a ui.Alarm
		if err := json.Unmarshal(set.Args, &a); err != nil || a.ID != "1" || a.Time != "06:45" || a.Label != "Wake" || !a.On || a.Daily || a.Workdays || len(a.Days) > 0 {
			t.Fatalf("saved %s: %v", set.Args, err)
		}
		reply(set, a, why)
	}
	save(full)
	reply(step("a refused edit", asks(ui.CapStorageFull)), nil, `unknown capability "storage.full": not served`)
	step("a refused edit, an older system", toast(own))
	save("no such alarm")
	step("refused otherwise", toast("no such alarm"))
	save("")
	step("saved with room", toast(tr.T("Alarm set for %s", "06:45")))
	step("saved with room", func(m ui.Msg) bool { return m.T == ui.MsgPop })
}
