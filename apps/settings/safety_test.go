package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// sosShell is settings.get's "sos" as a test's system has it.
type sosShell struct {
	On             bool        `json:"on"`
	Alarm          bool        `json:"alarm"`
	EmergencyFirst bool        `json:"emergency_first"`
	Number         string      `json:"number"`
	Numbers        []string    `json:"numbers"`
	Contacts       []sosPerson `json:"contacts"`
	Max            int         `json:"max"`
	Parent         bool        `json:"parent"`
	Presses        int         `json:"presses"`
	Rule           string      `json:"rule"`
	Name           string      `json:"name"`
	Medical        string      `json:"medical"`
	NameMax        int         `json:"name_max"`
	MedicalMax     int         `json:"medical_max"`
}

type sosPerson struct {
	Slot   int    `json:"slot"`
	Name   string `json:"name"`
	Number string `json:"number"`
}

func newSOSShell() sosShell {
	return sosShell{On: true, Alarm: true, Number: "110", Numbers: []string{"110", "120", "119"}, Max: 3, Presses: 5,
		Contacts: []sosPerson{{1, "Li Si", "13800000002"}, {2, "", "13900007771"}}, Medical: "Blood type O", NameMax: 40, MedicalMax: 200}
}

func (s sosShell) get() map[string]any { return map[string]any{"sos": s} }

func sosApp(t *testing.T, s sosShell) *app {
	t.Helper()
	var p app
	raw, _ := json.Marshal(s.get())
	if err := json.Unmarshal(raw, &p.s); err != nil {
		t.Fatal(err)
	}
	return &p
}

// focusable is the rows of s D-pad focus stops on, in order.
func focusable(s ui.Screen) string {
	var ids []string
	for _, n := range s.Body {
		if n.Focusable() {
			ids = append(ids, n.ID)
		}
	}
	return strings.Join(ids, " ")
}

// Settings › Safety and emergency shows the SOS as the system has it: its
// switches are switches, the emergency number is one row whose menu lists
// the country's numbers, each emergency contact a row OK changes and x
// removes, and a row adds one while there are fewer than three.
func TestSafetyPage(t *testing.T) {
	i18ntest.SetLang(t, "en")
	p := sosApp(t, newSOSShell())
	if got := p.safetyItem().Subtitle; got != "SOS on · 110 · 2 of 3 contacts" {
		t.Errorf("Settings' row says %q", got)
	}
	s := p.safetyScreen()
	if got, want := focusable(s), "sos sos_alarm sos_number sos_emergency_first sos_name sos_medical sosc:1 sosc:2 sosc:add"; got != want {
		t.Errorf("rows %q, want %q", got, want)
	}
	for id, want := range map[string]string{ui.SettingSOSName: "Your name: Not set", ui.SettingSOSMedical: "Medical notes: Blood type O"} {
		n := node(s, id)
		if got := n.Title + ": " + n.Subtitle; got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
		if a := n.PrimaryAction(); a == nil || a.ID != "change" || a.Label != "Change" {
			t.Errorf("%s: OK does not change it: %+v", id, n.Actions)
		}
	}
	if !strings.Contains(texts(s), "The lock screen's right soft key shows these and the emergency contacts to whoever holds the phone, without unlocking it; OK there calls a contact. Apps never see them.") {
		t.Errorf("no word of the lock screen: %q", texts(s))
	}
	old := newSOSShell()
	old.NameMax, old.MedicalMax = 0, 0
	if s := sosApp(t, old).safetyScreen(); node(s, ui.SettingSOSName).ID != "" || node(s, ui.SettingSOSMedical).ID != "" {
		t.Error("rows for a system without the emergency information")
	}
	for id, want := range map[string]string{ui.SettingSOS: "On", ui.SettingSOSAlarm: "On", ui.SettingSOSFirst: "Off"} {
		n := node(s, id)
		if got := switchState(n); got != want {
			t.Errorf("%s shows %q, want a switch %s", id, got, want)
		}
		if a := n.PrimaryAction(); a == nil || a.ID != "toggle" || a.Label != "Switch" {
			t.Errorf("%s: OK does not switch it: %+v", id, n.Actions)
		}
	}
	number := node(s, ui.SettingSOSNumber)
	if got := choices(t, number); got != "110: [110] 120 119" {
		t.Errorf("emergency number: %q", got)
	}
	if want := []ui.Action{{ID: "num:110", Label: "110", Checked: true}, {ID: "num:120", Label: "120"}, {ID: "num:119", Label: "119"}}; !reflect.DeepEqual(number.Actions, want) {
		t.Errorf("emergency number's actions: %+v", number.Actions)
	}
	if number.Subtitle != "Called after the emergency contacts" {
		t.Errorf("emergency number: %q", number.Subtitle)
	}
	c1 := node(s, "sosc:1")
	if c1.Title != "Li Si" || c1.Subtitle != "13800000002" || c1.Icon != "1" {
		t.Errorf("contact 1: %+v", c1)
	}
	if a := c1.PrimaryAction(); a == nil || a.ID != "change" || a.Label != "Change" {
		t.Errorf("contact 1: OK does not change it: %+v", c1.Actions)
	}
	if a, _ := actionOf(c1, "remove"); a.Key != "x" || a.Confirm != "Remove Li Si from the emergency contacts?" {
		t.Errorf("contact 1's remove: %+v", a)
	}
	if c2 := node(s, "sosc:2"); c2.Title != "13900007771" || c2.Subtitle != "" {
		t.Errorf("a contact without a name: %+v", c2)
	}
	if add := node(s, "sosc:add"); add.Subtitle != "From Contacts, up to 3" || add.PrimaryAction() == nil {
		t.Errorf("add: %+v", add)
	}
	if strings.Contains(texts(s), "parental PIN") {
		t.Error("the PIN note out of minor mode")
	}

	full := newSOSShell()
	full.Contacts = append(full.Contacts, sosPerson{3, "Wang Wu", "13800000003"})
	if s := sosApp(t, full).safetyScreen(); node(s, "sosc:add").ID != "" {
		t.Error("a fourth contact can be added")
	}

	none := newSOSShell()
	none.Contacts = []sosPerson{}
	s = sosApp(t, none).safetyScreen()
	if !strings.Contains(texts(s), "No emergency contact yet: the SOS calls the emergency number at once.") {
		t.Errorf("no contacts: %q", texts(s))
	}
	if got := node(s, ui.SettingSOSNumber).Subtitle; got != "Called at once: no emergency contact is set" {
		t.Errorf("no contacts: the number %q", got)
	}

	first := newSOSShell()
	first.EmergencyFirst = true
	s = sosApp(t, first).safetyScreen()
	if got := node(s, ui.SettingSOSNumber).Subtitle; got != "Called first, then the emergency contacts" || switchState(node(s, ui.SettingSOSFirst)) != "On" {
		t.Errorf("emergency number first: %q", got)
	}

	minor := newSOSShell()
	minor.Parent = true
	s = sosApp(t, minor).safetyScreen()
	if got := s.Body[0].Text; got != "Minor mode is on: changes need the parental PIN, asked for on the system's screen." {
		t.Errorf("minor mode: the page starts with %q", got)
	}

	rule := newSOSShell()
	rule.Rule, rule.Presses, rule.EmergencyFirst = "IN", 3, true
	s = sosApp(t, rule).safetyScreen()
	if node(s, ui.SettingSOSAlarm).ID != "" {
		t.Error("an alarm switch for an SOS without a countdown")
	}
	if n := node(s, ui.SettingSOSFirst); n.Focusable() || n.Trailing != "On" || n.Subtitle != "Always first on this phone, as the law where it is sold asks" {
		t.Errorf("under a rule the order is a switch: %+v", n)
	}
	if got := node(s, ui.SettingSOS).Subtitle; got != "Press the power key 3 times quickly" {
		t.Errorf("under a rule: %q", got)
	}

	off := newSOSShell()
	off.On = false
	p = sosApp(t, off)
	if got := p.safetyItem().Subtitle; got != "SOS off" || switchState(node(p.safetyScreen(), ui.SettingSOS)) != "Off" {
		t.Errorf("SOS off: %q", got)
	}

	var bare app
	if got := texts(bare.safetyScreen()); got != "This system has no SOS\n" || bare.safetyItem().Subtitle != "" {
		t.Errorf("a system without the SOS: %q", got)
	}
}

// Each change on the page is the system's: the page sends it to
// settings.set and shows the SOS as the answer has it, never its own guess
// before; a refusal is the system's words, a parental PIN not given leaves
// the page as it was, and a press while a change waits is not taken.
func TestSafetyPageAsksTheSystem(t *testing.T) {
	i18ntest.SetLang(t, "en")
	f := newShownFirst(t)
	sys := newSOSShell()
	raw, _ := json.Marshal(sys.get())
	f.started(string(raw))
	press := func(node, action string) {
		f.do(func() { f.p.action(sdk.ActionEvent{Screen: safetyPage, Node: node, Action: action}) })
	}
	set := func(want ui.SettingArgs) ui.Msg {
		t.Helper()
		m := f.req(ui.CapSettingsSet)
		var args ui.SettingArgs
		if err := json.Unmarshal(m.Args, &args); err != nil || args != want {
			t.Fatalf("settings.set %s, want %+v", m.Args, want)
		}
		return m
	}
	answer := func(m ui.Msg) {
		t.Helper()
		f.answer(m, sys.get(), "")
	}
	shown := func(why string, ok func(ui.Screen) bool) {
		t.Helper()
		end := time.After(2 * time.Second)
		for {
			select {
			case s := <-f.pages:
				if s.ID == safetyPage && ok(s) {
					return
				}
			case <-end:
				t.Fatalf("%s: not on the page", why)
			}
		}
	}
	quiet := func(why string) {
		t.Helper()
		end := time.After(300 * time.Millisecond)
		for {
			select {
			case m := <-f.reqs:
				if m.Cap == ui.CapSettingsSet {
					t.Fatalf("%s: settings.set %s", why, m.Args)
				}
			case text := <-f.toasts:
				t.Fatalf("%s: toast %q", why, text)
			case <-end:
				return
			}
		}
	}
	now := func() (s ui.Screen) {
		f.do(func() { s = f.p.safetyScreen() })
		return s
	}

	f.do(func() { f.p.action(sdk.ActionEvent{Screen: "root", Node: safetyPage, Action: ui.ActionOpen}) })
	f.row(safetyPage, ui.SettingSOSAlarm, "opened from Settings' list")

	press(ui.SettingSOSAlarm, "toggle")
	m := set(ui.SettingArgs{Key: ui.SettingSOSAlarm, Value: 0})
	press(ui.SettingSOSAlarm, "toggle")
	quiet("a second press while the first waits")
	if got := switchState(node(now(), ui.SettingSOSAlarm)); got != "On" {
		t.Fatalf("the page switched the alarm %s before the system did", got)
	}
	sys.Alarm = false
	answer(m)
	f.shows(safetyPage, ui.SettingSOSAlarm, "Off", "the system's answer")

	press(ui.SettingSOSNumber, "num:120")
	sys.Number = "120"
	answer(set(ui.SettingArgs{Key: ui.SettingSOSNumber, Text: "120"}))
	f.shows(safetyPage, ui.SettingSOSNumber, "120", "the number the system calls")
	// The country's first number is its default: settings as before 120.
	press(ui.SettingSOSNumber, "num:110")
	sys.Number = "110"
	answer(set(ui.SettingArgs{Key: ui.SettingSOSNumber}))
	f.shows(safetyPage, ui.SettingSOSNumber, "110", "back to the country's default")

	press("sosc:add", "add")
	f.answer(f.req(ui.CapContactsPick), ui.Contact{Name: "Wang Wu", Number: "13800000003"}, "")
	m = set(ui.SettingArgs{Key: ui.SettingSOSContact, Value: 3, Text: "13800000003"})
	sys.Contacts = append(sys.Contacts, sosPerson{3, "Wang Wu", "13800000003"})
	answer(m)
	shown("the third contact", func(s ui.Screen) bool {
		return node(s, "sosc:3").Title == "Wang Wu" && node(s, "sosc:add").ID == ""
	})

	press("sosc:1", "change")
	f.answer(f.req(ui.CapContactsPick), ui.Contact{Number: "13900007771"}, "")
	m = set(ui.SettingArgs{Key: ui.SettingSOSContact, Value: 1, Text: "13900007771"})
	f.answer(m, nil, "13900007771 is an emergency contact already")
	select {
	case got := <-f.toasts:
		if got != "13900007771 is an emergency contact already" {
			t.Errorf("the refusal shows as %q, not in the system's words", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a refusal without the system's words")
	}
	if got := node(now(), "sosc:1").Title; got != "Li Si" {
		t.Errorf("after the refusal contact 1 is %q", got)
	}

	// Minor mode: the parent does not give the PIN.
	press("sosc:2", "remove")
	f.answer(set(ui.SettingArgs{Key: ui.SettingSOSContact, Value: 2}), nil, ui.ErrCancelled)
	quiet("the parental PIN not given")
	if got := node(now(), "sosc:2").Title; got != "13900007771" {
		t.Errorf("the PIN not given, contact 2 is %q", got)
	}

	press("sosc:2", "remove")
	sys.Contacts = []sosPerson{{1, "Li Si", "13800000002"}, {2, "Wang Wu", "13800000003"}}
	answer(set(ui.SettingArgs{Key: ui.SettingSOSContact, Value: 2}))
	shown("contact 2 removed", func(s ui.Screen) bool {
		return node(s, "sosc:2").Title == "Wang Wu" && node(s, "sosc:3").ID == "" && node(s, "sosc:add").ID == "sosc:add"
	})
	var row string
	f.do(func() { row = f.p.safetyItem().Subtitle })
	if row != "SOS on · 110 · 2 of 3 contacts" {
		t.Errorf("Settings' row says %q", row)
	}
}

// The name and the medical notes each have a page of their own, a field
// with the text in force and the system's limit: Save sends the text to
// settings.set and the page shows what the system answers; "" clears; a
// refusal is the system's words, the text staying as it was.
func TestSafetyPageEmergencyInformation(t *testing.T) {
	i18ntest.SetLang(t, "en")
	f := newShownFirst(t)
	sys := newSOSShell()
	raw, _ := json.Marshal(sys.get())
	f.started(string(raw))
	f.do(func() { f.p.push(f.p.safetyScreen()) })
	f.row(safetyPage, ui.SettingSOSName, "the page")
	edit := func(id string) ui.Screen {
		t.Helper()
		f.do(func() { f.p.action(sdk.ActionEvent{Screen: safetyPage, Node: id, Action: "change"}) })
		end := time.After(2 * time.Second)
		for {
			select {
			case s := <-f.pages:
				if s.ID == id {
					return s
				}
			case <-end:
				t.Fatalf("no page for %s", id)
			}
		}
	}
	save := func(id, text string) ui.Msg {
		t.Helper()
		f.do(func() {
			f.p.action(sdk.ActionEvent{Screen: id, Action: "save", Fields: map[string]string{"v": text}})
		})
		m := f.req(ui.CapSettingsSet)
		var args ui.SettingArgs
		if err := json.Unmarshal(m.Args, &args); err != nil || args != (ui.SettingArgs{Key: id, Text: text}) {
			t.Fatalf("settings.set %s, want %s %q", m.Args, id, text)
		}
		return m
	}
	subtitle := func(id, want string) {
		t.Helper()
		end := time.After(2 * time.Second)
		for {
			select {
			case s := <-f.pages:
				if s.ID == safetyPage && node(s, id).Subtitle == want {
					return
				}
			case <-end:
				t.Fatalf("%s does not show %q", id, want)
			}
		}
	}

	s := edit(ui.SettingSOSName)
	if in := node(s, "v"); s.Title != "Your name" || in.Kind != ui.KindInput || in.Value != "" || in.Submit != "save" ||
		!strings.Contains(texts(s), "Up to 40 characters") {
		t.Fatalf("the name's page: %+v", s)
	}
	sys.Name = "Zhang San"
	f.answer(save(ui.SettingSOSName, "Zhang San"), sys.get(), "")
	subtitle(ui.SettingSOSName, "Zhang San")

	s = edit(ui.SettingSOSMedical)
	if in := node(s, "v"); s.Title != "Medical notes" || in.Value != "Blood type O" || !strings.Contains(texts(s), "Up to 200 characters") {
		t.Fatalf("the notes' page: %+v", s)
	}
	f.answer(save(ui.SettingSOSMedical, strings.Repeat("o", 201)), nil, "At most 200 characters")
	select {
	case got := <-f.toasts:
		if got != "At most 200 characters" {
			t.Errorf("the refusal shows as %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a refusal without the system's words")
	}
	sys.Medical = ""
	f.answer(save(ui.SettingSOSMedical, ""), sys.get(), "")
	subtitle(ui.SettingSOSMedical, "Blood type, allergies, medication")
}
