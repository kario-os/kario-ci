package main

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// The page groups its rows under headings (screen reader, seeing, keys,
// hearing, shortcut), says what is not there yet, and its switches tell
// the screen reader they are switches.
func TestA11yPage(t *testing.T) {
	i18ntest.SetLang(t, "en")
	var p app
	raw := `{"settings": {"accessibility": {"magnification": 2, "key_repeat_delay": 250, "key_repeat_rate": 30, "long_press": 600,
		"bold_text": true, "audio_balance": -0.3, "color_correction": "tritanomaly"}, "speech_volume": 0.7}, "power_ends_call": true}`
	if err := json.Unmarshal([]byte(raw), &p.s); err != nil {
		t.Fatal(err)
	}
	s, ok := p.groupScreen(a11yGroup)
	if !ok || s.Title != tr.T("Accessibility") {
		t.Fatalf("no page: %+v", s)
	}
	var heads []string
	rows := map[string]ui.Node{}
	notes := 0
	for _, n := range s.Body {
		switch {
		case n.Kind == ui.KindSection:
			heads = append(heads, n.Text)
		case n.Kind == ui.KindItem:
			rows[n.ID] = n
		case n.Style == ui.StyleDim:
			notes++
		}
	}
	if want := []string{"Screen reader", "Seeing", "Keys", "Hearing", "Shortcut"}; len(heads) != len(want) || heads[0] != want[0] || heads[4] != want[4] {
		t.Errorf("headings %q", heads)
	}
	if len(rows) != len(a11yRows()) || notes != 3 {
		t.Errorf("%d rows, %d notes", len(rows), notes)
	}
	if n := rows[ui.SettingBoldText]; switchState(n) != "On" {
		t.Errorf("bold text: %+v", n)
	}
	if n := rows[ui.SettingLargeText]; n.Role != "" || n.Trailing != "Off" || n.PrimaryAction() != nil || !steps(n) {
		t.Errorf("large text, a choice of the display group's too: %+v", n)
	}
	if n := rows[ui.SettingPowerEndsCall]; n.Role != ui.RoleSwitch || !n.Checked || n.Title != "Power key ends call" {
		t.Errorf("power key ends call: %+v", n)
	}
	// Where the end key is the power key the system names no such switch.
	p.s.PowerEndsCall = nil
	if _, ok := p.row(ui.SettingPowerEndsCall); ok {
		t.Error("a power key switch on a phone without a power key of its own")
	}
	for id, want := range map[string]string{ui.SettingAudioBalance: "Left 30%", ui.SettingColorCorrection: "Tritanomaly (blue-yellow)",
		ui.SettingKeyRepeatDelay: "0.25 s", ui.SettingKeyRepeatRate: "30 a second", ui.SettingLongPress: "0.6 s", ui.SettingSlowKeys: "Off",
		ui.SettingMagnification: "2×", ui.SettingA11yShortcut: "Magnification", ui.SettingReaderOnDemand: "When the focus moves", ui.SettingKeyFeedback: "None",
		ui.SettingSpeechVolume: "70%"} {
		if got := rows[id].Trailing; got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
	if got := p.a11ySummary(); got != "Bold text · Colour correction" {
		t.Errorf("summary %q", got)
	}
	if groupOf(ui.SettingStickyKeys) != a11yGroup || groupOf(ui.SettingLargeText) != groupPrefix+"display" {
		t.Error("deep links: a row of the page goes to it; large text stays on Display")
	}
}

// The note under the screen reader says what it cannot say, as settings.get's
// speech has it: everything with no voice (no speech service, or its
// simulated engine); with Pico's English and Spanish nothing in English or
// Spanish, and in Chinese that Chinese has none. It said "no voice yet"
// whatever the phone had.
func TestVoiceNote(t *testing.T) {
	const noVoice = "No voice yet: the phone has no speech engine, so the reader writes what it would say into the system log"
	const pico = `{"engine": "pico", "simulated": false, "voices": ["en-GB", "en-US", "es-ES"]}`
	for _, c := range []struct {
		lang, speech, want string
	}{
		{"en", `null`, noVoice},
		{"en", `{"engine": "simulated", "simulated": true}`, noVoice},
		{"en", pico, ""},
		{"es", pico, ""},
		{"zh-Hans", pico, "\u4e2d\u6587\u8fd8\u6ca1\u6709\u58f0\u97f3\uff1a\u5c4f\u5e55\u9605\u8bfb\u5668\u53ea\u4f1a\u8bf4\u82f1\u8bed\u548c\u897f\u73ed\u7259\u8bed"},
		{"zh-Hant", pico, "\u4e2d\u6587\u9084\u6c92\u6709\u8072\u97f3\uff1a\u87a2\u5e55\u95b1\u8b80\u5668\u53ea\u6703\u8aaa\u82f1\u6587\u548c\u897f\u73ed\u7259\u6587"},
		{"es", `{"engine": "pico", "voices": ["en-US"]}`, "Español aún no tiene voz; idiomas con voz del lector de pantalla: Inglés"},
		// An older phone-audiod names no voices.
		{"zh-Hans", `{"engine": "pico"}`, ""},
	} {
		i18ntest.SetLang(t, c.lang)
		var p app
		if err := json.Unmarshal([]byte(`{"speech": `+c.speech+`}`), &p.s); err != nil {
			t.Fatal(err)
		}
		s, _ := p.groupScreen(a11yGroup)
		i := slices.IndexFunc(s.Body, func(n ui.Node) bool { return n.ID == ui.SettingSpeechVolume })
		if i < 0 || i+1 >= len(s.Body) {
			t.Fatalf("no speech volume row: %+v", s.Body)
		}
		got := ""
		if n := s.Body[i+1]; n.Style == ui.StyleDim {
			got = n.Text
		}
		if got != c.want {
			t.Errorf("%s, speech %s: note %q, want %q", c.lang, c.speech, got, c.want)
		}
	}
}

// Large text has two steps (ui.LargeTextZooms): the row names the one the
// system has, → goes round off, large, larger, ← back, and a step picked
// from the row's menu goes to it, each sent as its index.
func TestLargeTextSteps(t *testing.T) {
	i18ntest.SetLang(t, "en")
	for raw, want := range map[string]string{`{}`: "Off", `{"large_text": true}`: "Large", `{"large_text": true, "larger_text": true}`: "Larger"} {
		var q app
		if err := json.Unmarshal([]byte(`{"settings": `+raw+`}`), &q.s); err != nil {
			t.Fatal(err)
		}
		if n, ok := q.row(ui.SettingLargeText); !ok || n.Trailing != want || n.Role == ui.RoleSwitch {
			t.Errorf("settings %s: the row %+v, want %q", raw, n, want)
		}
	}
	p, _, reqs := fakeShell(t)
	for _, c := range []struct {
		action, shown string
		want          float64
	}{{"next", "Large", 1}, {"next", "Larger", 2}, {"next", "Off", 0}, {"prev", "Larger", 2}, {"v:1", "Large", 1}, {"v:0", "Off", 0}} {
		p.a.Post(func() {
			p.action(sdk.ActionEvent{Screen: groupPrefix + "display", Node: ui.SettingLargeText, Action: c.action})
		})
	wait:
		for {
			select {
			case m := <-reqs:
				if m.Cap != ui.CapSettingsSet {
					continue
				}
				var args ui.SettingArgs
				if err := json.Unmarshal(m.Args, &args); err != nil || args.Key != ui.SettingLargeText || args.Value != c.want {
					t.Fatalf("%s: sent %s, want %v", c.action, m.Args, c.want)
				}
				p.a.Post(func() { p.sets = nil })
				break wait
			case <-time.After(3 * time.Second):
				t.Fatalf("%s: nothing sent", c.action)
			}
		}
		shown := make(chan string)
		p.a.Post(func() { n, _ := p.row(ui.SettingLargeText); shown <- n.Trailing })
		if got := <-shown; got != c.shown {
			t.Errorf("after %s the row says %q, want %q", c.action, got, c.shown)
		}
	}
}

// Each row sends its setting as the system takes it: a switch 1 or 0, a
// list's index, a time or rate itself, the balance in tenths; choices go
// round at their ends.
func TestA11yActions(t *testing.T) {
	p, _, reqs := fakeShell(t)
	ready := make(chan struct{})
	p.a.Post(func() {
		p.s.Settings.A11y = a11yInfo{Magnification: 2, RepeatDelay: 250, RepeatRate: 30, LongPress: 600}
		on := true
		p.s.PowerEndsCall = &on
		close(ready)
	})
	<-ready
	for _, c := range []struct {
		node, action string
		want         float64
	}{
		{ui.SettingBoldText, "toggle", 1},
		{ui.SettingBoldText, "toggle", 0},
		{ui.SettingColorCorrection, "prev", 3},
		{ui.SettingColorCorrection, "next", 0},
		{ui.SettingMagnification, "next", 3},
		{ui.SettingMagnification, "next", 2},
		{ui.SettingKeyRepeatRate, "prev", 0},
		{ui.SettingKeyRepeatDelay, "next", 500},
		{ui.SettingLongPress, "next", 1000},
		{ui.SettingSlowKeys, "next", 300},
		{ui.SettingAudioBalance, "left", -0.1},
		{ui.SettingAudioBalance, "right", 0},
		{ui.SettingA11yShortcut, "next", 1},
		{ui.SettingReaderOnDemand, "next", 1},
		{ui.SettingKeyFeedback, "prev", 3},
		{ui.SettingPowerEndsCall, "toggle", 0},
		{ui.SettingPowerEndsCall, "toggle", 1},
	} {
		p.a.Post(func() { p.action(sdk.ActionEvent{Screen: a11yGroup, Node: c.node, Action: c.action}) })
	wait:
		for {
			select {
			case m := <-reqs:
				if m.Cap != ui.CapSettingsSet {
					// The top's rows load what they show (hotspot, NFC).
					continue
				}
				var args ui.SettingArgs
				if err := json.Unmarshal(m.Args, &args); err != nil || args.Key != c.node || args.Value != c.want {
					t.Fatalf("%s %s: sent %s, want %v", c.node, c.action, m.Args, c.want)
				}
				// As if answered: the next change goes out.
				p.a.Post(func() { p.sets = nil })
				break wait
			case <-time.After(3 * time.Second):
				t.Fatalf("%s %s: nothing sent", c.node, c.action)
			}
		}
	}
}
