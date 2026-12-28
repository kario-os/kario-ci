package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// setArgs is alarm.set's argument as the system reads it.
type setArgs struct {
	ID       string `json:"id"`
	Time     string `json:"time"`
	Label    string `json:"label"`
	Daily    bool   `json:"daily"`
	Workdays bool   `json:"workdays"`
	Days     []int  `json:"days"`
	On       bool   `json:"on"`
	Sound    string `json:"sound"`
}

// await is the next page the app sends (capability "") or its next
// request for the capability, what it sends meanwhile passed over; the
// holiday calendar it asks for is answered with none.
func await(t *testing.T, shell *wire.Conn, msgs <-chan ui.Msg, capability string) ui.Msg {
	t.Helper()
	for {
		m := next(t, msgs)
		if m.T == ui.MsgReq && m.Cap == ui.CapHolidaysGet {
			_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: json.RawMessage(`{"region":"CN","days_off":[],"workdays":[]}`)})
			continue
		}
		if (capability == "" && m.Screen != nil) || (capability != "" && m.T == ui.MsgReq && m.Cap == capability) {
			return m
		}
	}
}

// edited opens the alarm's page with OK, as the Shell sends it, runs
// choose there, saves the page with fields and answers what it sets with
// the alarm.
func edited(t *testing.T, c *clockApp, shell *wire.Conn, msgs <-chan ui.Msg, choose func(), fields map[string]string) setArgs {
	t.Helper()
	c.app.Post(func() { c.action(sdk.ActionEvent{Screen: "main", Node: "a:1", Action: "edit"}) })
	page := await(t, shell, msgs, "")
	if page.T != ui.MsgPush || page.Screen.ID != "edit" {
		t.Fatalf("OK on the alarm: %s %+v", page.T, page.Screen)
	}
	for _, n := range page.Screen.Body {
		if n.ID == "time" && n.Value != "07:30" {
			t.Fatalf("the time field: %+v", n)
		}
	}
	if choose != nil {
		choose()
	}
	c.app.Post(func() { c.action(sdk.ActionEvent{Screen: "edit", Node: "save", Action: "save", Fields: fields}) })
	set := await(t, shell, msgs, ui.CapAlarmSet)
	var a setArgs
	if err := json.Unmarshal(set.Args, &a); err != nil {
		t.Fatal(err)
	}
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: set.Req, OK: true, Data: set.Args})
	return a
}

// OK on an alarm opens its page with its time; saved, the system gets the
// same alarm (its ID) at the new time and label, on. Before, OK only
// switched it off or on, and changing its time took deleting it and
// typing a new one.
func TestAnAlarmEdited(t *testing.T) {
	c, shell, msgs := started(t)
	a := edited(t, c, shell, msgs, nil, map[string]string{"time": "0645", "label": " Up "})
	if a.ID != "1" || a.Time != "06:45" || a.Label != "Up" || !a.On || a.Daily || a.Workdays || len(a.Days) > 0 {
		t.Fatalf("set %+v", a)
	}
	for m := next(t, msgs); m.T != ui.MsgPop; m = next(t, msgs) {
		if m.T == ui.MsgPush || (m.T == ui.MsgReq && m.Cap != ui.CapHolidaysGet) {
			t.Fatalf("saved: %s %s before going back", m.T, m.Cap)
		}
	}
}

// The repeat row offers once, every day, working days, weekends and
// chosen days, the one in force ticked and OK opening the menu on it;
// each is set as the system reads it. Before, the page had a button for
// once and one for every day.
func TestAlarmRepeats(t *testing.T) {
	for _, tc := range []struct {
		choose []sdk.ActionEvent
		want   string
	}{
		{nil, `{"id":"1","time":"07:30","on":true}`},
		{[]sdk.ActionEvent{{Node: "repeat", Action: "rep:daily"}}, `{"id":"1","time":"07:30","daily":true,"on":true}`},
		{[]sdk.ActionEvent{{Node: "repeat", Action: "rep:workdays"}}, `{"id":"1","time":"07:30","workdays":true,"on":true}`},
		{[]sdk.ActionEvent{{Node: "repeat", Action: "rep:weekends"}}, `{"id":"1","time":"07:30","days":[0,6],"on":true}`},
		{[]sdk.ActionEvent{{Node: "repeat", Action: "rep:days"}, {Node: "day:5", Action: "day"}, {Node: "day:1", Action: "day"},
			{Node: "day:3", Action: "day"}, {Node: "day:5", Action: "day"}}, `{"id":"1","time":"07:30","days":[1,3],"on":true}`},
	} {
		c, shell, msgs := started(t)
		var page *ui.Screen
		a := edited(t, c, shell, msgs, func() {
			for _, e := range tc.choose {
				e.Screen = "edit"
				c.app.Post(func() { c.action(e) })
				page = await(t, shell, msgs, "").Screen
			}
		}, map[string]string{"time": "07:30"})
		var want setArgs
		_ = json.Unmarshal([]byte(tc.want), &want)
		if !reflect.DeepEqual(a, want) {
			t.Errorf("%v: set %+v, want %+v", tc.choose, a, want)
		}
		if page == nil {
			continue
		}
		for _, n := range page.Body {
			if n.ID != "repeat" {
				continue
			}
			var ticked []string
			for _, act := range n.Actions {
				if act.Checked {
					ticked = append(ticked, act.ID)
				}
			}
			if len(n.Actions) != 5 || len(ticked) != 1 || ticked[0] != tc.choose[0].Action || n.PrimaryAction() != nil {
				t.Errorf("%v: the repeat row %+v", tc.choose, n)
			}
		}
	}
}

// The edit page's Sound row names the alarm's sound and opens the music
// library's tracks (media.list@2, page after page, the demo tracks left
// out) after the phone's tone, the one in force ticked; picking one goes
// back to the page, which names it, and saving sets the alarm with its
// media ID. Opened again, the alarm goes back to the tone the same way. A
// track the list did not name is shown by its file's name. Before, an
// alarm had no sound to choose.
func TestAlarmSound(t *testing.T) {
	const midi, song = "music:Tones/tone.mid", "music:Pop/Wake up.flac"
	_, shell, msgs := started(t)
	send := func(m ui.Msg) {
		t.Helper()
		if err := shell.Send(m); err != nil {
			t.Fatal(err)
		}
	}
	// act is the Shell's action, after what it sent before.
	act := func(screen, node, action string, fields map[string]string) {
		send(ui.Msg{T: ui.MsgAction, ScreenID: screen, Node: node, Action: action, Fields: fields})
	}
	answer := func(m ui.Msg, v any) {
		data, _ := json.Marshal(v)
		send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: data})
	}
	// page is the next page id that ok takes, the pages before passed over.
	page := func(id string, ok func(ui.Screen) bool) ui.Screen {
		t.Helper()
		for {
			if m := await(t, shell, msgs, ""); m.Screen.ID == id && ok(*m.Screen) {
				return *m.Screen
			}
		}
	}
	whole := func(ui.Screen) bool { return true }
	node := func(s ui.Screen, id string) ui.Node {
		for _, n := range s.Body {
			if n.ID == id {
				return n
			}
		}
		return ui.Node{}
	}
	// edit opens the alarm's page once the system listed it with sound.
	edit := func(sound string) ui.Screen {
		t.Helper()
		send(ui.Msg{T: ui.MsgPopped, ScreenID: "edit"})
		answer(await(t, shell, msgs, ui.CapAlarmList), []setArgs{{ID: "1", Time: "07:30", On: true, Sound: sound}})
		page("main", whole)
		act("main", "a:1", "edit", nil)
		return page("edit", whole)
	}
	// choose opens the picker, answers its reads with pages and picks
	// the row of track id: the picker as listed, the page it went back to.
	choose := func(id string, pages ...ui.MediaPage) (ui.Screen, ui.Screen) {
		t.Helper()
		act("edit", "sound", ui.ActionOpen, nil)
		if s := page("sound", whole); !s.Busy {
			t.Fatalf("the picker before the library is read: %+v", s)
		}
		offset := 0
		for _, p := range pages {
			m := await(t, shell, msgs, ui.CapMediaList2)
			var args ui.MediaListArgs
			if err := json.Unmarshal(m.Args, &args); err != nil || args.Kind != ui.MediaAudio || args.Offset != offset {
				t.Fatalf("asked %s", m.Args)
			}
			answer(m, p)
			offset = p.Next
		}
		picker := page("sound", func(s ui.Screen) bool { return !s.Busy })
		act("sound", "t:"+id, "pick", nil)
		back := page("edit", whole)
		if m := next(t, msgs); m.T != ui.MsgPop {
			t.Fatalf("picked: %s, not back to the page", m.T)
		}
		send(ui.Msg{T: ui.MsgPopped, ScreenID: "sound"})
		return picker, back
	}
	save := func() setArgs {
		t.Helper()
		act("edit", "save", "save", map[string]string{"time": "07:30"})
		set := await(t, shell, msgs, ui.CapAlarmSet)
		var a setArgs
		if err := json.Unmarshal(set.Args, &a); err != nil {
			t.Fatal(err)
		}
		send(ui.Msg{T: ui.MsgRes, Req: set.Req, OK: true, Data: set.Args})
		for m := next(t, msgs); m.T != ui.MsgPop; m = next(t, msgs) {
		}
		return a
	}

	act("main", "a:1", "edit", nil)
	if n := node(page("edit", whole), "sound"); n.Title != "Sound" || n.Subtitle != "Default tone" || n.PrimaryAction() == nil || n.PrimaryAction().ID != ui.ActionOpen {
		t.Fatalf("the sound row: %+v", n)
	}
	picker, back := choose(midi,
		ui.MediaPage{Total: 3, Next: 2, Items: []ui.MediaItem{
			{ID: midi, Kind: ui.MediaAudio, Title: "Test tone 440 Hz", Format: "MIDI"},
			{ID: "demo:1", Kind: ui.MediaAudio, Title: "Demo"}}},
		ui.MediaPage{Total: 3, Items: []ui.MediaItem{{ID: song, Kind: ui.MediaAudio, Title: "Morning", Artist: "Band", Format: "FLAC"}}})
	if n := node(picker, "t:"); n.Title != "Default tone" || n.Trailing != "✓" {
		t.Errorf("the tone's row: %+v", n)
	}
	if n := node(picker, "t:"+midi); n.Title != "Test tone 440 Hz" || n.Subtitle != "MIDI" || n.Trailing != "" {
		t.Errorf("the MIDI file's row: %+v", n)
	}
	if n := node(picker, "t:"+song); n.Title != "Morning" || n.Subtitle != "Band · FLAC" {
		t.Errorf("the second page's track: %+v", n)
	}
	if n := node(picker, "t:demo:1"); n.ID != "" {
		t.Errorf("a demo track listed: %+v", n)
	}
	if n := node(back, "sound"); n.Subtitle != "Test tone 440 Hz" {
		t.Errorf("picked, the sound row: %+v", n)
	}
	if a := save(); a.ID != "1" || a.Time != "07:30" || a.Sound != midi {
		t.Fatalf("saved %+v", a)
	}

	if n := node(edit(midi), "sound"); n.Subtitle != "Test tone 440 Hz" {
		t.Errorf("opened again, the sound row: %+v", n)
	}
	picker, back = choose("", ui.MediaPage{Total: 1, Items: []ui.MediaItem{{ID: midi, Kind: ui.MediaAudio, Title: "Test tone 440 Hz", Format: "MIDI"}}})
	if node(picker, "t:").Trailing != "" || node(picker, "t:"+midi).Trailing != "✓" {
		t.Errorf("the alarm's track not ticked: %+v", picker.Body)
	}
	if n := node(back, "sound"); n.Subtitle != "Default tone" {
		t.Errorf("back to the tone, the sound row: %+v", n)
	}
	if a := save(); a.ID != "1" || a.Sound != "" {
		t.Fatalf("saved back to the tone %+v", a)
	}

	if n := node(edit(song), "sound"); n.Subtitle != "Wake up" {
		t.Errorf("a track the list did not name: %+v", n)
	}
}

// The repeat row's actions are the repeats in the page's order, each
// "rep:" and its name, the one in force checked, none primary or with a
// key; the row's end names it.
func TestRepeatRowActions(t *testing.T) {
	i18ntest.SetLang(t, "en")
	c := &clockApp{draft: &draft{alarm: ui.Alarm{ID: "1", Time: "07:30"}, repeat: repeatWorkdays}}
	want := []ui.Action{{ID: "rep:once", Label: "Once"}, {ID: "rep:daily", Label: "Daily"}, {ID: "rep:workdays", Label: "Working days", Checked: true},
		{ID: "rep:weekends", Label: "Weekends"}, {ID: "rep:days", Label: "Chosen days"}}
	for _, n := range c.editScreen().Body {
		if n.ID == "repeat" {
			if !reflect.DeepEqual(n.Actions, want) || n.Trailing != "Working days" {
				t.Fatalf("the repeat row: %+v", n)
			}
			return
		}
	}
	t.Fatal("no repeat row")
}

// Chosen days, listed Monday first, are not saved with none chosen; all
// seven are every day.
func TestChosenDays(t *testing.T) {
	c, shell, msgs := started(t)
	c.app.Post(func() {
		c.action(sdk.ActionEvent{Screen: "main", Node: "a:1", Action: "edit"})
		c.action(sdk.ActionEvent{Screen: "edit", Node: "repeat", Action: "rep:days"})
		c.action(sdk.ActionEvent{Screen: "edit", Node: "save", Action: "save", Fields: map[string]string{"time": "07:30"}})
	})
	await(t, shell, msgs, "")
	page := await(t, shell, msgs, "")
	if m := next(t, msgs); m.T != ui.MsgToast || m.Text != tr.T("Choose the days it rings on") {
		t.Fatalf("saved with no day: %s %q", m.T, m.Text)
	}
	var days []string
	for _, n := range page.Screen.Body {
		if strings.HasPrefix(n.ID, "day:") && n.Role == ui.RoleCheckbox && !n.Checked {
			days = append(days, n.Title)
		}
	}
	if strings.Join(days, " ") != "Monday Tuesday Wednesday Thursday Friday Saturday Sunday" {
		t.Fatalf("the days: %q", days)
	}
	c.app.Post(func() {
		for d := range 7 {
			c.action(sdk.ActionEvent{Screen: "edit", Node: fmt.Sprint("day:", d), Action: "day"})
		}
		c.action(sdk.ActionEvent{Screen: "edit", Node: "save", Action: "save", Fields: map[string]string{"time": "07:30"}})
	})
	var a setArgs
	_ = json.Unmarshal(await(t, shell, msgs, ui.CapAlarmSet).Args, &a)
	if !a.Daily || len(a.Days) > 0 {
		t.Fatalf("all seven days: %+v", a)
	}
}

// Every action of an alarm's row is reached on a 9-key pad, whose keys
// have no letters: OK edits it, → turns it on and ← off as a switch
// slides, and Delete (d on a keyboard) is in the options menu, as is the
// one of on and off that changes something. Before, OK switched it.
func TestAlarmRowKeys(t *testing.T) {
	i18ntest.SetLang(t, "en")
	c := &clockApp{alarms: []ui.Alarm{{ID: "1", Time: "07:30", On: true}, {ID: "2", Time: "08:00"}}}
	s := c.mainScreen()
	for _, id := range []string{"a:1", "a:2"} {
		var n ui.Node
		for _, b := range s.Body {
			if b.ID == id {
				n = b
			}
		}
		menu := map[string]string{}
		keys := map[string]string{}
		for _, a := range n.Actions {
			if a.Key != "" {
				keys[a.Key] = a.ID
			}
			if !a.Hidden {
				menu[a.ID] = a.Key
			}
		}
		want := map[string]string{"edit": "", "off": "left", "delete": "d"}
		if id == "a:2" {
			want = map[string]string{"edit": "", "on": "right", "delete": "d"}
		}
		if p := n.PrimaryAction(); p == nil || p.ID != "edit" || !reflect.DeepEqual(menu, want) || keys["left"] != "off" || keys["right"] != "on" {
			t.Errorf("%s: the menu %v (want %v), keys %v", id, menu, want, keys)
		}
	}
}

// The edit page's Delete has the letter of the alarm row's Delete.
func TestEditDeleteLetter(t *testing.T) {
	i18ntest.SetLang(t, "en")
	a := ui.Alarm{ID: "1", Time: "07:30", On: true}
	c := &clockApp{alarms: []ui.Alarm{a}}
	row := ""
	for _, n := range c.mainScreen().Body {
		for _, act := range n.Actions {
			if n.ID == "a:1" && act.ID == "delete" {
				row = act.Key
			}
		}
	}
	r, days := repeatOf(a)
	c.draft = &draft{alarm: a, repeat: r, days: days, typed: map[string]string{"time": a.Time}}
	page, found := "", false
	for _, act := range c.editScreen().Actions {
		if act.ID == "delete" {
			page, found = act.Key, true
		}
	}
	if !found || row == "" || page != row {
		t.Errorf("Delete's letter: %q on the edit page (offered %v), %q on the row", page, found, row)
	}
}
