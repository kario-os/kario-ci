package main

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Settings › Safety and emergency (31-lock-and-biometrics.md §14): the
// SOS's switches, the emergency number it calls, the owner's name and the
// medical notes the lock screen's emergency information shows, and up to
// three emergency contacts picked from Contacts. The page shows the SOS
// as the system has it (settings.get's "sos") and keeps no state of its
// own: each change goes to settings.set, which in minor mode first asks
// for the parental PIN on the system's screen, and its answer is what the
// page shows next; a refusal (a contact twice, an emergency number, no
// phone number, a name too long) is the system's words.

const safetyPage = "safety"

// sosInfo is settings.get's "sos" (shell/sos.go's sosView); nil from a
// system without the SOS.
type sosInfo struct {
	SOS *struct {
		On             bool     `json:"on"`
		Alarm          bool     `json:"alarm"`
		EmergencyFirst bool     `json:"emergency_first"`
		Number         string   `json:"number"`
		Numbers        []string `json:"numbers"`
		Contacts       []struct {
			Slot   int    `json:"slot"`
			Name   string `json:"name"`
			Number string `json:"number"`
		} `json:"contacts"`
		Max int `json:"max"`
		// Parent: minor mode is on, every change takes the parental PIN.
		Parent bool `json:"parent"`
		// Presses start it; Rule: the country whose law the SKU follows
		// ("" none), which calls at once, the emergency number first.
		Presses int    `json:"presses"`
		Rule    string `json:"rule"`
		// Name and Medical: the lock screen's emergency information, at
		// most NameMax and MedicalMax characters (0 from a system
		// without it).
		Name       string `json:"name"`
		Medical    string `json:"medical"`
		NameMax    int    `json:"name_max"`
		MedicalMax int    `json:"medical_max"`
	} `json:"sos"`
}

func (p *app) safetyItem() ui.Node {
	n := ui.Node{Kind: ui.KindItem, ID: safetyPage, Title: tr.T("Safety and emergency"), Actions: []ui.Action{sdk.Open(tr.T("Open"))}}
	switch s := p.s.SOS; {
	case s == nil:
	case s.On:
		n.Subtitle = tr.T("SOS on · %s · %d of %d contacts", s.Number, len(s.Contacts), sosMax(s.Max))
	default:
		n.Subtitle = tr.T("SOS off")
	}
	return n
}

func sosMax(n int) int { return cmp.Or(n, 3) }

func sosSwitch(id, title, sub string, on bool) ui.Node {
	return ui.Node{Kind: ui.KindItem, ID: id, Title: title, Subtitle: sub, Role: ui.RoleSwitch, Checked: on,
		Actions: []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}}
}

func (p *app) safetyScreen() ui.Screen {
	s := ui.Screen{ID: safetyPage, Title: tr.T("Safety and emergency")}
	sos := p.s.SOS
	if sos == nil {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("This system has no SOS")))
		return s
	}
	if sos.Parent {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Minor mode is on: changes need the parental PIN, asked for on the system's screen.")))
	}
	s.Body = append(s.Body, sosSwitch(ui.SettingSOS, tr.T("Emergency SOS"), tr.T("Press the power key %d times quickly", cmp.Or(sos.Presses, 5)), sos.On))
	// A rule's SOS calls at once: no countdown to sound in.
	if sos.Rule == "" {
		s.Body = append(s.Body, sosSwitch(ui.SettingSOSAlarm, tr.T("Countdown alarm"), tr.T("Loud, even in silent mode"), sos.Alarm))
	}
	// None is primary: OK opens the row's menu on the number in force.
	number := ui.Node{Kind: ui.KindItem, ID: ui.SettingSOSNumber, Title: tr.T("Emergency number"), Trailing: sos.Number,
		Actions: sdk.Choices("num:", sos.Number, sos.Numbers, func(n string) string { return n })}
	switch {
	case len(sos.Contacts) == 0:
		number.Subtitle = tr.T("Called at once: no emergency contact is set")
	case sos.EmergencyFirst:
		number.Subtitle = tr.T("Called first, then the emergency contacts")
	default:
		number.Subtitle = tr.T("Called after the emergency contacts")
	}
	s.Body = append(s.Body, number)
	first := sosSwitch(ui.SettingSOSFirst, tr.T("Emergency number first"), tr.T("Before the emergency contacts"), sos.EmergencyFirst)
	if sos.Rule != "" {
		first.Role, first.Actions = "", nil
		first.Subtitle, first.Trailing = tr.T("Always first on this phone, as the law where it is sold asks"), onOff(true)
	}
	s.Body = append(s.Body, first)
	if sos.NameMax > 0 && sos.MedicalMax > 0 {
		s.Body = append(s.Body, sdk.Section(tr.T("Emergency information")),
			sosInfoRow(ui.SettingSOSName, tr.T("Your name"), sos.Name, tr.T("Not set")),
			sosInfoRow(ui.SettingSOSMedical, tr.T("Medical notes"), sos.Medical, tr.T("Blood type, allergies, medication")),
			sdk.Styled(ui.StyleDim, tr.T("The lock screen's right soft key shows these and the emergency contacts to whoever holds the phone, without unlocking it; OK there calls a contact. Apps never see them.")))
	}
	s.Body = append(s.Body, sdk.Section(tr.T("Emergency contacts")))
	if len(sos.Contacts) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No emergency contact yet: the SOS calls the emergency number at once.")))
	}
	for _, c := range sos.Contacts {
		name := cmp.Or(c.Name, c.Number)
		n := ui.Node{Kind: ui.KindItem, ID: fmt.Sprint("sosc:", c.Slot), Icon: strconv.Itoa(c.Slot), Title: name,
			Actions: []ui.Action{{ID: "change", Label: tr.T("Change"), Primary: true},
				{ID: "remove", Label: tr.T("Remove"), Key: "x", Confirm: tr.T("Remove %s from the emergency contacts?", name)}}}
		if c.Name != "" {
			n.Subtitle = c.Number
		}
		s.Body = append(s.Body, n)
	}
	if len(sos.Contacts) < sosMax(sos.Max) {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "sosc:add", Title: tr.T("Add emergency contact"),
			Subtitle: tr.T("From Contacts, up to %d", sosMax(sos.Max)), Actions: []ui.Action{{ID: "add", Label: tr.T("Choose"), Primary: true}}})
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("When the SOS goes, each emergency contact gets a text saying where the phone is, and the phone calls them in turn, twice round, until one answers.")))
	return s
}

func sosInfoRow(id, title, text, unset string) ui.Node {
	return ui.Node{Kind: ui.KindItem, ID: id, Title: title, Subtitle: cmp.Or(text, unset),
		Actions: []ui.Action{{ID: "change", Label: tr.T("Change"), Primary: true}}}
}

// sosInfoEdit is the page that changes the name (its ID
// ui.SettingSOSName) or the medical notes (ui.SettingSOSMedical).
func (p *app) sosInfoEdit(id string) ui.Screen {
	sos := p.s.SOS
	s := ui.Screen{ID: id, Title: tr.T("Your name"), Actions: []ui.Action{{ID: "save", Label: tr.T("Save")}}}
	in := ui.Node{Kind: ui.KindInput, ID: "v", Value: sos.Name, Placeholder: tr.T("Your name"), Submit: "save"}
	note := tr.T("So that whoever finds the phone, or helps you, knows who you are. Up to %d characters; empty shows none.", sos.NameMax)
	if id == ui.SettingSOSMedical {
		s.Title, in.Value, in.Placeholder = tr.T("Medical notes"), sos.Medical, tr.T("Blood type, allergies, medication")
		note = tr.T("For a first aider or a doctor: blood type, allergies, medication, conditions. Up to %d characters; empty shows none.", sos.MedicalMax)
	}
	s.Body = []ui.Node{sdk.Styled(ui.StyleDim, note), in}
	return s
}

// sosSet has the system change the SOS and shows the SOS as its answer
// has it. One change at a time: a press while one waits is not taken, as
// the rows it would act on (a contact's slot) may be about to move.
func (p *app) sosSet(args ui.SettingArgs) { p.sosSetThen(args, nil) }

// sosSetThen is sosSet, then done once the system took the change.
func (p *app) sosSetThen(args ui.SettingArgs, done func()) {
	if p.sosWaiting {
		return
	}
	p.sosWaiting = true
	p.a.Go(ui.CapSettingsSet, args, &p.s, func(err error) {
		p.sosWaiting = false
		if err != nil && !ui.Cancelled(err) {
			p.notKept(err, sdk.Reason(err))
		}
		if err == nil && done != nil {
			done()
		}
		p.a.Update(p.safetyScreen())
		p.updateMenu()
	})
}

// pickSOSContact puts the contact the user picks in Contacts' picker in
// emergency contact slot slot, at the number picked.
func (p *app) pickSOSContact(slot int) {
	var c ui.Contact
	p.a.Go(ui.CapContactsPick, nil, &c, func(err error) {
		switch {
		case ui.Cancelled(err):
		case err != nil:
			p.a.Toast(sdk.Reason(err))
		default:
			p.sosSet(ui.SettingArgs{Key: ui.SettingSOSContact, Value: float64(slot), Text: c.Number})
		}
	})
}

func (p *app) safetyAction(e sdk.ActionEvent) bool {
	if onMenu(e.Screen) && e.Node == safetyPage {
		p.push(p.safetyScreen())
		return true
	}
	sos := p.s.SOS
	if (e.Screen == ui.SettingSOSName || e.Screen == ui.SettingSOSMedical) && e.Action == "save" && sos != nil {
		v, ok := e.Fields["v"]
		if !ok {
			v = e.Value
		}
		p.sosSetThen(ui.SettingArgs{Key: e.Screen, Text: v}, p.a.Pop)
		return true
	}
	if e.Screen != safetyPage || sos == nil {
		return false
	}
	switch slot, _ := strconv.Atoi(strings.TrimPrefix(e.Node, "sosc:")); {
	case (e.Node == ui.SettingSOSName || e.Node == ui.SettingSOSMedical) && e.Action == "change":
		p.push(p.sosInfoEdit(e.Node))
	case e.Node == ui.SettingSOS:
		p.sosSet(ui.SettingArgs{Key: e.Node, Value: onOffValue(sos.On)})
	case e.Node == ui.SettingSOSAlarm:
		p.sosSet(ui.SettingArgs{Key: e.Node, Value: onOffValue(sos.Alarm)})
	case e.Node == ui.SettingSOSFirst && sos.Rule == "":
		p.sosSet(ui.SettingArgs{Key: e.Node, Value: onOffValue(sos.EmergencyFirst)})
	case e.Node == ui.SettingSOSNumber && strings.HasPrefix(e.Action, "num:"):
		n := strings.TrimPrefix(e.Action, "num:")
		if n == sos.Number {
			break
		}
		// The country's first is its default: "" keeps following the
		// country's, abroad too.
		if len(sos.Numbers) > 0 && n == sos.Numbers[0] {
			n = ""
		}
		p.sosSet(ui.SettingArgs{Key: e.Node, Text: n})
	case e.Node == "sosc:add" && !p.sosWaiting:
		p.pickSOSContact(len(sos.Contacts) + 1)
	case slot > 0 && e.Action == "change" && !p.sosWaiting:
		p.pickSOSContact(slot)
	case slot > 0 && e.Action == "remove":
		p.sosSet(ui.SettingArgs{Key: ui.SettingSOSContact, Value: float64(slot)})
	}
	return true
}
