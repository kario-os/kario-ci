// Clock: the time, and alarms kept by the system (alarm.* capabilities) so
// they ring on time even when this app is frozen or not running.
package main

import (
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

type clockApp struct {
	app    *sdk.App
	alarms []ui.Alarm
	onMain bool
	// draft is the alarm the new or edit page makes; nil on the main page.
	draft *draft
	// calendar is the region's holiday calendar (holidays.get): whether
	// workdays skip public holidays.
	calendar ui.HolidayCalendar
	sounds   soundPicker
}

// draft is the alarm on the new or edit page: as it was opened (no ID for
// a new one) and the repeat and sound chosen so far; the fields' text is
// the Shell's until they are saved.
type draft struct {
	alarm  ui.Alarm
	repeat string
	days   [7]bool // by time.Weekday
	sound  string
	// typed is what the fields hold, by field.
	typed map[string]string
}

// The repeats the page offers, the repeat row's actions "rep:" and each.
const (
	repeatOnce     = "once"
	repeatDaily    = "daily"
	repeatWorkdays = "workdays"
	repeatWeekends = "weekends"
	repeatDays     = "days"
)

var repeatOrder = []string{repeatOnce, repeatDaily, repeatWorkdays, repeatWeekends, repeatDays}

// repeatNames name the repeats.
var repeatNames = map[string]string{repeatOnce: "Once", repeatDaily: "Daily", repeatWorkdays: "Working days",
	repeatWeekends: "Weekends", repeatDays: "Chosen days"}

// dayNames are the days of the week by time.Weekday, as the chosen days'
// rows list them; dayShort, as an alarm's row sums them up.
var (
	dayNames = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
	dayShort = []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
)

// week is the order the days are listed in.
var week = []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday}

var weekendDays = [7]bool{time.Sunday: true, time.Saturday: true}

// weekday is the date line by day of the week, given the formatted date.
var weekday = []string{"Sunday, %s", "Monday, %s", "Tuesday, %s", "Wednesday, %s", "Thursday, %s", "Friday, %s", "Saturday, %s"}

// timeAccept is what the time field takes besides the digits (normalize).
const timeAccept = "+:"

// normalize accepts "0730", "730", "7:30", "07:30", and "+10" for ten
// minutes from now; a full-width colon counts as a colon.
func normalize(s string) (string, bool) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\uff1a", ":"))
	var h, m int
	switch {
	case strings.HasPrefix(s, "+"):
		var mins int
		if _, err := fmt.Sscanf(s[1:], "%d", &mins); err != nil || mins < 1 || mins > 24*60 {
			return "", false
		}
		return sdk.Now().Add(time.Duration(mins) * time.Minute).Format("15:04"), true
	case strings.Contains(s, ":"):
		if _, err := fmt.Sscanf(s, "%d:%d", &h, &m); err != nil {
			return "", false
		}
	case len(s) == 3 || len(s) == 4:
		if _, err := fmt.Sscanf(s[:len(s)-2]+" "+s[len(s)-2:], "%d %d", &h, &m); err != nil {
			return "", false
		}
	default:
		return "", false
	}
	if h < 0 || h > 23 || m < 0 || m > 59 {
		return "", false
	}
	return fmt.Sprintf("%02d:%02d", h, m), true
}

// repeatOf is how a repeats, as the page offers it, and its days.
func repeatOf(a ui.Alarm) (string, [7]bool) {
	var days [7]bool
	for _, d := range a.Days {
		if d >= 0 && d < 7 {
			days[d] = true
		}
	}
	switch {
	case a.Daily:
		return repeatDaily, days
	case a.Workdays:
		return repeatWorkdays, days
	case days == weekendDays:
		return repeatWeekends, days
	case days != [7]bool{}:
		return repeatDays, days
	}
	return repeatOnce, days
}

// repeatText says how a repeats: its chosen days by name.
func repeatText(a ui.Alarm) string {
	r, days := repeatOf(a)
	if r != repeatDays {
		return tr.T(repeatNames[r])
	}
	var out []string
	for _, d := range week {
		if days[d] {
			out = append(out, tr.T(dayShort[d]))
		}
	}
	return strings.Join(out, " ")
}

// subtitle is a's row's second line: its label, how it repeats and, on,
// which day it rings next.
func subtitle(a ui.Alarm, now time.Time) string {
	var sub []string
	if a.Label != "" {
		sub = append(sub, a.Label)
	}
	sub = append(sub, repeatText(a))
	if a.On && a.Next != 0 {
		next := time.UnixMilli(a.Next).In(now.Location())
		date := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }
		switch days := int(date(next).Sub(date(now)).Hours() / 24); {
		case days <= 0:
			sub = append(sub, tr.T("Rings today"))
		case days == 1:
			sub = append(sub, tr.T("Rings tomorrow"))
		case days < 7:
			sub = append(sub, tr.T("Rings on %s", tr.T(dayNames[next.Weekday()])))
		default:
			sub = append(sub, tr.T("Rings on %s", next.Format(tr.T("January 2"))))
		}
	}
	return strings.Join(sub, " · ")
}

func (c *clockApp) mainScreen() ui.Screen {
	now := sdk.Now()
	s := ui.Screen{ID: "main", Title: tr.T("Alarms"), Right: "new", Actions: []ui.Action{{ID: "new", Label: tr.T("New alarm"), Key: "n"}}}
	s.Body = append(s.Body,
		ui.Node{Kind: ui.KindText, Style: ui.StyleBig, Text: now.Format("15:04")},
		ui.Node{Kind: ui.KindText, Style: ui.StyleDim, Text: tr.T(weekday[now.Weekday()], now.Format(tr.T("January 2, 2006")))},
		sdk.Section(tr.T("Alarms")))
	for _, a := range c.alarms {
		state := tr.T("Off")
		if a.On {
			state = tr.T("On")
		}
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "a:" + a.ID, Icon: tr.T("A"), Title: a.Time,
			Subtitle: subtitle(a, now), Trailing: state,
			Actions: []ui.Action{
				{ID: "edit", Label: tr.T("Edit"), Primary: true},
				{ID: "on", Label: tr.T("Turn on"), Key: "right", Hidden: a.On},
				{ID: "off", Label: tr.T("Turn off"), Key: "left", Hidden: !a.On},
				{ID: "delete", Label: tr.T("Delete"), Key: "d", Group: ui.GroupDanger},
			}})
	}
	if len(c.alarms) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No alarms. Press the right soft key to add one.")))
	}
	return s
}

// editScreen is the new or edit page of the draft: its time, how it
// repeats (the chosen days' rows under it), its sound, its label; the
// right soft key saves it, as the button at the end does. OK in a field
// saves it too, but only while the field holds something: in an empty one
// OK goes on to the next (the Shell submits no empty field, so a submit
// there would name what OK does not do; the label is optional).
func (c *clockApp) editScreen() ui.Screen {
	d := c.draft
	s := ui.Screen{ID: "new", Title: tr.T("New alarm"), Right: "save", Actions: []ui.Action{{ID: "save", Label: tr.T("Save")}}}
	if d.alarm.ID != "" {
		s.ID, s.Title = "edit", tr.T("Edit alarm")
		s.Actions = append(s.Actions, ui.Action{ID: "delete", Label: tr.T("Delete"), Key: "d", Group: ui.GroupDanger})
	}
	repeat := ui.Node{Kind: ui.KindItem, ID: "repeat", Title: tr.T("Repeat"), Trailing: tr.T(repeatNames[d.repeat]),
		Actions: sdk.Choices("rep:", d.repeat, repeatOrder, func(r string) string { return tr.T(repeatNames[r]) })}
	s.Body = []ui.Node{
		{Kind: ui.KindInput, ID: "time", Value: d.alarm.Time, Placeholder: tr.T("Time: 07:30, 0730, or +10 (in 10 minutes)"), Keyboard: "number", Accept: timeAccept, Live: true},
		repeat,
	}
	switch d.repeat {
	case repeatWorkdays:
		note := tr.T("Monday to Friday: this phone has no holiday calendar for its region")
		if len(c.calendar.DaysOff)+len(c.calendar.Workdays) > 0 {
			note = tr.T("Monday to Friday, by the holiday calendar: not on public holidays, and on the weekend days it makes workdays")
		}
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, note))
	case repeatDays:
		for _, wd := range week {
			n := ui.Node{Kind: ui.KindItem, ID: fmt.Sprint("day:", int(wd)), Title: tr.T(dayNames[wd]), Role: ui.RoleCheckbox, Checked: d.days[wd],
				Actions: []ui.Action{{ID: "day", Label: tr.T("Choose"), Primary: true}}}
			if d.days[wd] {
				n.Trailing, n.Actions[0].Label = "✓", tr.T("Remove")
			}
			s.Body = append(s.Body, n)
		}
	}
	s.Body = append(s.Body, c.soundRow(),
		ui.Node{Kind: ui.KindInput, ID: "label", Value: d.alarm.Label, Placeholder: tr.T("Label (optional)"), Live: true},
		sdk.Button("save", tr.T("Save"), "save"))
	for i := range s.Body {
		if n := &s.Body[i]; n.Kind == ui.KindInput && strings.TrimSpace(d.typed[n.ID]) != "" {
			n.Submit = "save"
		}
	}
	return s
}

// reload shows the alarms as the system keeps them. Decoded into a slice
// of its own: the old one's alarms would keep what the answer leaves out
// (a label, when it rings next).
func (c *clockApp) reload(show func(ui.Screen)) {
	var kept []ui.Alarm
	if c.app.Call(ui.CapAlarmList, nil, &kept) == nil {
		c.alarms = kept
	}
	show(c.mainScreen())
}

func (c *clockApp) find(node string) *ui.Alarm {
	for i := range c.alarms {
		if "a:"+c.alarms[i].ID == node {
			return &c.alarms[i]
		}
	}
	return nil
}

// open pushes the new or edit page of a, and reads the holiday calendar
// its workdays go by.
func (c *clockApp) open(a ui.Alarm) {
	app := c.app
	r, days := repeatOf(a)
	c.onMain, c.draft = false, &draft{alarm: a, repeat: r, days: days, sound: a.Sound, typed: map[string]string{"time": a.Time, "label": a.Label}}
	app.Push(c.editScreen())
	app.Go(ui.CapHolidaysGet, nil, &c.calendar, func(err error) {
		if err == nil && c.draft != nil && c.draft.repeat == repeatWorkdays {
			app.Update(c.editScreen())
		}
	})
}

// save sets the draft's alarm: an edited one keeps its ID, so the system
// moves that alarm instead of adding one.
func (c *clockApp) save(e sdk.ActionEvent) {
	app, d := c.app, c.draft
	if d == nil {
		return
	}
	t, ok := normalize(e.Fields["time"])
	if !ok {
		app.Toast(tr.T("Time format: 07:30, 0730 or +10"))
		return
	}
	a := ui.Alarm{ID: d.alarm.ID, Time: t, Label: strings.TrimSpace(e.Fields["label"]), Sound: d.sound, On: true}
	switch d.repeat {
	case repeatDaily:
		a.Daily = true
	case repeatWorkdays:
		a.Workdays = true
	case repeatWeekends:
		a.Days = []int{int(time.Sunday), int(time.Saturday)}
	case repeatDays:
		for wd, on := range d.days {
			if on {
				a.Days = append(a.Days, wd)
			}
		}
		switch len(a.Days) {
		case 0:
			app.Toast(tr.T("Choose the days it rings on"))
			return
		case len(d.days):
			a.Days, a.Daily = nil, true
		}
	}
	app.Go(ui.CapAlarmSet, a, &a, func(err error) {
		if err != nil {
			c.notKept(err)
			return
		}
		app.Toast(tr.T("Alarm set for %s", t))
		app.Pop()
	})
}

// notKept tells the user the system did not keep a change: for want of
// space what the system says (its dialog, else its sentence; the app's own
// where the system cannot say), else why. A refused page stays, with what
// was typed on it, to try again.
func (c *clockApp) notKept(err error) {
	if !sdk.StorageFull(err) {
		c.app.Toast(sdk.Reason(err))
		return
	}
	told, e := c.app.TellStorageFull()
	switch {
	case e != nil:
		c.app.Toast(tr.T("The phone's storage is full, so the change was not saved. Free some space in Settings › My device › Storage, then try again."))
	case !told.Shown:
		c.app.Toast(told.Text)
	}
}

// remove deletes the alarm id from the list at once and from the system;
// refused, the list is the system's again.
func (c *clockApp) remove(id string, then func()) {
	c.alarms = slices.DeleteFunc(c.alarms, func(a ui.Alarm) bool { return a.ID == id })
	then()
	c.app.Go(ui.CapAlarmCancel, ui.Alarm{ID: id}, nil, func(err error) {
		if err != nil {
			c.notKept(err)
		}
		if c.onMain {
			c.reload(c.app.Update)
		}
	})
}

func (c *clockApp) action(e sdk.ActionEvent) {
	app := c.app
	switch {
	case e.Action == "new":
		c.open(ui.Alarm{On: true})
	case e.Action == "edit":
		if a := c.find(e.Node); a != nil {
			c.open(*a)
		}
	case e.Action == "changed" && c.draft != nil:
		was := strings.TrimSpace(c.draft.typed[e.Node]) != ""
		c.draft.typed[e.Node] = e.Value
		if was != (strings.TrimSpace(e.Value) != "") {
			app.Update(c.editScreen())
		}
	case e.Action == "save":
		c.save(e)
	case strings.HasPrefix(e.Action, "rep:") && c.draft != nil:
		if r := strings.TrimPrefix(e.Action, "rep:"); slices.Contains(repeatOrder, r) {
			c.draft.repeat = r
			app.Update(c.editScreen())
		}
	case e.Action == ui.ActionOpen && e.Node == "sound" && c.draft != nil:
		c.openPicker()
	case e.Screen == soundScreen && e.Action == "pick":
		c.pick(e.Node)
	case e.Action == "day" && c.draft != nil:
		var wd int
		if _, err := fmt.Sscanf(e.Node, "day:%d", &wd); err == nil && wd >= 0 && wd < len(c.draft.days) {
			c.draft.days[wd] = !c.draft.days[wd]
			app.Update(c.editScreen())
		}
	case e.Action == "on" || e.Action == "off":
		if a := c.find(e.Node); a != nil && a.On != (e.Action == "on") {
			a.On = !a.On
			app.Update(c.mainScreen())
			app.Go(ui.CapAlarmSet, *a, nil, func(err error) {
				if err != nil {
					c.notKept(err)
				}
				c.reload(app.Update)
			})
		}
	case e.Action == "delete" && e.Screen == "edit" && c.draft != nil:
		c.remove(c.draft.alarm.ID, app.Pop)
	case e.Action == "delete":
		if a := c.find(e.Node); a != nil {
			c.remove(a.ID, func() { app.Update(c.mainScreen()) })
		}
	}
}

// handle sets what the app does with what the Shell sends.
func (c *clockApp) handle() {
	app := c.app
	app.OnStart = func(string) { c.onMain = true; c.reload(app.Reset) }
	app.OnLifecycle = func(state string) {
		if state == ui.StateForeground && c.onMain {
			c.reload(app.Update)
		}
	}
	app.OnPopped = func(id string) {
		if id == soundScreen {
			c.sounds.gen++
			return
		}
		c.onMain, c.draft = true, nil
		c.reload(app.Update)
	}
	app.OnEvent = func(name, _ string) {
		switch {
		case name == ui.EventAlarm && c.onMain:
			c.reload(app.Update)
		case name == ui.EventClock && c.onMain:
			app.Update(c.mainScreen())
		}
	}
	app.OnAction = c.action
}

func main() {
	app, err := sdk.New()
	if err != nil {
		log.Fatal(err)
	}
	c := &clockApp{app: app}
	c.handle()
	go func() {
		for range time.Tick(20 * time.Second) {
			app.Post(func() {
				if c.onMain {
					app.Update(c.mainScreen())
				}
			})
		}
	}()
	if err := app.Run(); err != nil {
		log.Print(err)
	}
}
