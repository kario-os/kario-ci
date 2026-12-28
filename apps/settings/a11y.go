package main

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Settings › Accessibility, grouped as Android's and Xiaomi's are: the
// screen reader, seeing, the keys, hearing, the shortcut. The system keeps
// and applies the settings (shell/a11y.go); this page shows and changes
// them.

// a11yInfo is settings.get's "accessibility" (in "settings").
type a11yInfo struct {
	HighContrast  bool    `json:"high_contrast_text"`
	BoldText      bool    `json:"bold_text"`
	Invert        bool    `json:"color_inversion"`
	Correction    string  `json:"color_correction"`
	Magnification int     `json:"magnification"`
	Reader        bool    `json:"screen_reader"`
	OnDemand      bool    `json:"screen_reader_on_demand"`
	RepeatDelay   int     `json:"key_repeat_delay"`
	RepeatRate    int     `json:"key_repeat_rate"`
	Sticky        bool    `json:"sticky_keys"`
	SlowKeys      int     `json:"slow_keys"`
	LongPress     int     `json:"long_press"`
	KeyFeedback   string  `json:"key_feedback"`
	Mono          bool    `json:"mono_audio"`
	Balance       float64 `json:"audio_balance"`
	Shortcut      string  `json:"shortcut"`
}

// voiceInfo is settings.get's "speech": what phone-audiod's speech service
// speaks with (shell/a11y.go), absent where the system does not know.
type voiceInfo struct {
	Speech *struct {
		Engine    string `json:"engine"`
		Simulated bool   `json:"simulated"`
		// Voices are the languages it has a voice of (en-US).
		Voices []string `json:"voices"`
	} `json:"speech"`
}

const a11yGroup = groupPrefix + "a11y"

// a11yRows are the page's rows, each under the heading before it.
func a11yRows() []string {
	return []string{ui.SettingScreenReader, ui.SettingReaderOnDemand, ui.SettingSpeechVolume,
		ui.SettingLargeText, ui.SettingHighContrast, ui.SettingBoldText, ui.SettingColorInversion, ui.SettingColorCorrection, ui.SettingMagnification,
		ui.SettingKeyRepeatDelay, ui.SettingKeyRepeatRate, ui.SettingLongPress, ui.SettingPowerEndsCall, ui.SettingSlowKeys, ui.SettingStickyKeys,
		ui.SettingKeyFeedback, ui.SettingMonoAudio, ui.SettingAudioBalance,
		ui.SettingA11yShortcut}
}

func a11yHeading(row string) string {
	switch row {
	case ui.SettingScreenReader:
		return tr.T("Screen reader")
	case ui.SettingLargeText:
		return tr.T("Seeing")
	case ui.SettingKeyRepeatDelay:
		return tr.T("Keys")
	case ui.SettingMonoAudio:
		return tr.T("Hearing")
	case ui.SettingA11yShortcut:
		return tr.T("Shortcut")
	}
	return ""
}

// a11yNote is what the page says after a section: what it cannot do yet.
func (p *app) a11yNote(row string) string {
	switch row {
	case ui.SettingSpeechVolume:
		return p.voiceNote()
	case ui.SettingKeyFeedback:
		return tr.T("The timing takes effect on the phone's own keypad; in a computer's terminal the terminal repeats keys")
	case ui.SettingAudioBalance:
		return tr.T("Captions: nothing the phone plays has text to show yet")
	}
	return ""
}

// voiceNote is what the screen reader cannot say: anything where the speech
// service has no voice (there is none, or its engine is the simulated
// one), else the page's language, the system's, if no voice speaks it.
func (p *app) voiceNote() string {
	v := p.s.Speech
	lang := tr.Lang()
	switch {
	case v == nil || v.Simulated:
		return tr.T("No voice yet: the phone has no speech engine, so the reader writes what it would say into the system log")
	case len(v.Voices) == 0:
		// An engine that does not name its voices (an older phone-audiod's).
		return ""
	case slices.ContainsFunc(v.Voices, func(l string) bool { return baseLang(l) == baseLang(lang) }):
		return ""
	}
	var spoken []string
	for _, l := range v.Voices {
		if n := spokenName(l); !slices.Contains(spoken, n) {
			spoken = append(spoken, n)
		}
	}
	return tr.T("%s has no voice yet: the screen reader speaks only %s", spokenName(lang), andList(spoken))
}

// baseLang is a tag's language without its script or region (zh-Hans: zh).
func baseLang(tag string) string {
	b, _, _ := strings.Cut(tag, "-")
	return strings.ToLower(b)
}

// spokenName names a tag's language (en-US: English).
func spokenName(tag string) string {
	switch baseLang(tag) {
	case "zh":
		return tr.T("Chinese")
	case "en":
		return tr.T("English")
	case "es":
		return tr.T("Spanish")
	}
	return tag
}

// andList lists names as a sentence does: A, B and C.
func andList(names []string) string {
	s := names[0]
	for i, n := range names[1:] {
		if i == len(names)-2 {
			s = tr.T("%s and %s", s, n)
		} else {
			s = tr.T("%s, %s", s, n)
		}
	}
	return s
}

// a11yPage is the group's page: its rows under headings, with the notes.
func (p *app) a11yPage(s ui.Screen) ui.Screen {
	s.Body = nil
	for _, id := range a11yRows() {
		if h := a11yHeading(id); h != "" {
			s.Body = append(s.Body, sdk.Section(h))
		}
		if n, ok := p.row(id); ok {
			s.Body = append(s.Body, n)
		}
		if note := p.a11yNote(id); note != "" {
			s.Body = append(s.Body, sdk.Styled(ui.StyleDim, note))
		}
	}
	return s
}

// a11ySummary is the group's line on the top: what is on.
func (p *app) a11ySummary() string {
	a := p.s.Settings.A11y
	var on []string
	for _, f := range []struct {
		on    bool
		label string
	}{{a.Reader, tr.T("Screen reader")}, {a.HighContrast, tr.T("High-contrast text")}, {a.BoldText, tr.T("Bold text")},
		{a.Invert, tr.T("Colour inversion")}, {a.Correction != "", tr.T("Colour correction")}, {a.Sticky, tr.T("Sticky keys")},
		{a.SlowKeys > 0, tr.T("Slow keys")}, {a.Mono, tr.T("Mono audio")}} {
		if f.on {
			on = append(on, f.label)
		}
	}
	if len(on) == 0 {
		return tr.T("Screen reader, colours, magnifier, keys, sound")
	}
	return strings.Join(on, " · ")
}

func secs(ms int) string {
	return tr.T("%s s", strconv.FormatFloat(float64(ms)/1000, 'f', -1, 64))
}

func correctionName(c string) string {
	switch c {
	case ui.CorrectDeuteranomaly:
		return tr.T("Deuteranomaly (red-green)")
	case ui.CorrectProtanomaly:
		return tr.T("Protanomaly (red-green)")
	case ui.CorrectTritanomaly:
		return tr.T("Tritanomaly (blue-yellow)")
	}
	return tr.T("Off")
}

func feedbackName(f string) string {
	switch f {
	case ui.FeedbackSound:
		return tr.T("Sound")
	case ui.FeedbackVibrate:
		return tr.T("Vibration")
	case ui.FeedbackBoth:
		return tr.T("Sound and vibration")
	}
	return tr.T("None")
}

func shortcutName(s string) string {
	switch s {
	case ui.ShortcutReader:
		return tr.T("Screen reader")
	case ui.ShortcutInvert:
		return tr.T("Colour inversion")
	case ui.ShortcutOff:
		return tr.T("Off")
	}
	return tr.T("Magnification")
}

// largeTextStep is Large text's step (ui.LargeTextZooms): 0 off, 1 large,
// 2 larger.
func (p *app) largeTextStep() int {
	switch st := p.s.Settings; {
	case !st.LargeText:
		return 0
	case st.LargerText:
		return 2
	}
	return 1
}

func largeTextName(step int) string {
	switch step {
	case 1:
		return tr.T("Large")
	case 2:
		return tr.T("Larger")
	}
	return tr.T("Off")
}

func largeTextHint(step int) string {
	switch step {
	case 1:
		return tr.T("One size bigger: text, rows and bars together")
	case 2:
		return tr.T("Two sizes bigger: fewer lines fit on the screen")
	}
	return tr.T("The system and every app get bigger, in two sizes")
}

func balanceName(b float64) string {
	switch n := int(math.Round(math.Abs(b) * 100)); {
	case n == 0:
		return tr.T("Centre")
	case b < 0:
		return tr.T("Left %d%%", n)
	default:
		return tr.T("Right %d%%", n)
	}
}

// a11yRow is the page's row of that ID.
func (p *app) a11yRow(id string) (ui.Node, bool) {
	a := p.s.Settings.A11y
	toggle := func(title, sub string, on bool) ui.Node {
		return ui.Node{Kind: ui.KindItem, ID: id, Title: title, Subtitle: sub, Role: ui.RoleSwitch, Checked: on,
			Actions: []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}}
	}
	row := func(title, sub string) ui.Node {
		return ui.Node{Kind: ui.KindItem, ID: id, Title: title, Subtitle: sub}
	}
	switch id {
	case ui.SettingScreenReader:
		return toggle(tr.T("Screen reader"), tr.T("Says what the focus is on and what changes; the keys move as always"), a.Reader), true
	case ui.SettingLargeText:
		i := p.largeTextStep()
		return stepChoices(row(tr.T("Large text"), largeTextHint(i)), i, indexes(len(ui.LargeTextZooms)), largeTextName), true
	case ui.SettingReaderOnDemand:
		sub := tr.T("Hold both volume keys to hear the item again")
		if a.OnDemand {
			sub = tr.T("Silent until you hold both volume keys: then it reads the item")
		}
		return stepChoices(row(tr.T("Reading"), sub), a.OnDemand, []bool{false, true}, readingName), true
	case ui.SettingSpeechVolume:
		return p.speechVolumeRow(), true
	case ui.SettingHighContrast:
		return toggle(tr.T("High-contrast text"), tr.T("Text in black or white, the colours of states darker or lighter"), a.HighContrast), true
	case ui.SettingBoldText:
		return toggle(tr.T("Bold text"), tr.T("All text in the bold face"), a.BoldText), true
	case ui.SettingColorInversion:
		return toggle(tr.T("Colour inversion"), tr.T("Light becomes dark and dark light; colours keep their hue"), a.Invert), true
	case ui.SettingColorCorrection:
		return stepChoices(row(tr.T("Colour correction"), tr.T("Shifts colours so that a weak cone's differences show")), a.Correction, ui.ColorCorrections, correctionName), true
	case ui.SettingMagnification:
		sub := tr.T("Press both volume keys at once to zoom around the focus; again to stop")
		if a.Shortcut != "" {
			sub = tr.T("The accessibility shortcut does something else now (Shortcut, below)")
		}
		return stepChoices(row(tr.T("Magnification"), sub), max(a.Magnification, ui.DefaultMagnification), ui.MagnificationLevels, zoomName), true
	case ui.SettingKeyRepeatDelay:
		return stepChoices(row(tr.T("Key repeat delay"), tr.T("How long a key is held before it repeats")), a.RepeatDelay, ui.KeyRepeatDelays, secs), true
	case ui.SettingKeyRepeatRate:
		return stepChoices(row(tr.T("Key repeat rate"), tr.T("How fast a held key repeats")), a.RepeatRate, ui.KeyRepeatRates, rateName), true
	case ui.SettingLongPress:
		return stepChoices(row(tr.T("Long press"), tr.T("How long a key is held for its second meaning (a digit, the power menu)")), a.LongPress, ui.LongPressDelays, secs), true
	case ui.SettingPowerEndsCall:
		if p.s.PowerEndsCall == nil {
			return ui.Node{}, false
		}
		return toggle(tr.T("Power key ends call"), tr.T("In a call, with the screen on, a press of the power key hangs up"), *p.s.PowerEndsCall), true
	case ui.SettingSlowKeys:
		return stepChoices(row(tr.T("Slow keys"), tr.T("A key counts only once held this long; brushed keys do not")), a.SlowKeys, ui.SlowKeyDelays, slowName), true
	case ui.SettingStickyKeys:
		return toggle(tr.T("Sticky keys"), tr.T("Shift, Fn, Ctrl and Alt need not be held: press one, then the key; twice locks Shift and Fn"), a.Sticky), true
	case ui.SettingKeyFeedback:
		return stepChoices(row(tr.T("Key feedback"), tr.T("A click, a short vibration or both at each key")), a.KeyFeedback, ui.KeyFeedbacks, feedbackName), true
	case ui.SettingMonoAudio:
		return toggle(tr.T("Mono audio"), tr.T("Both channels together, for one ear or one earphone"), a.Mono), true
	case ui.SettingAudioBalance:
		return ui.Node{Kind: ui.KindItem, ID: id, Title: tr.T("Left/right balance"), Subtitle: tr.T("← towards the left · → towards the right, in steps of 10%"),
			Trailing: balanceName(a.Balance), Actions: []ui.Action{{ID: "right", Label: tr.T("To the right"), Primary: true, Key: "right"},
				{ID: "left", Label: tr.T("To the left"), Key: "left"}}}, true
	case ui.SettingA11yShortcut:
		return stepChoices(row(tr.T("Accessibility shortcut"), tr.T("Both volume keys at once; held, they read the focused item")), a.Shortcut, ui.A11yShortcuts, shortcutName), true
	}
	return ui.Node{}, false
}

func readingName(onDemand bool) string {
	if onDemand {
		return tr.T("On demand")
	}
	return tr.T("When the focus moves")
}

func zoomName(m int) string { return tr.T("%d×", m) }

func rateName(r int) string {
	if r > 0 {
		return tr.T("%d a second", r)
	}
	return tr.T("No repeat")
}

func slowName(ms int) string {
	if ms > 0 {
		return secs(ms)
	}
	return tr.T("Off")
}

// speechVolumeRow is the speech volume's row, on the sound page and under
// the screen reader's heading.
func (p *app) speechVolumeRow() ui.Node {
	return ui.Node{Kind: ui.KindItem, ID: ui.SettingSpeechVolume, Title: tr.T("Speech volume"),
		Subtitle: tr.T("The voice of the screen reader and of reading aloud; never below %d%%", int(math.Round(ui.MinSpeechVolume*100))),
		Trailing: pct(p.s.Settings.SpeechVolume), Actions: []ui.Action{
			{ID: "up", Label: tr.T("Louder"), Primary: true, Key: "right"}, {ID: "down", Label: tr.T("Quieter"), Key: "left"}}}
}

// stepSpeechVolume is a press on the speech volume's row, kept at once as
// the other volumes are.
func (p *app) stepSpeechVolume(up bool) {
	step := -0.1
	if up {
		step = 0.1
	}
	p.s.Settings.SpeechVolume = max(ui.MinSpeechVolume, clamp(p.s.Settings.SpeechVolume+step))
	p.set(ui.SettingSpeechVolume, p.s.Settings.SpeechVolume)
}

// step moves through choices from cur, by +1 or -1, wrapping.
func step[T comparable](choices []T, cur T, by int) (T, int) {
	i := slices.Index(choices, cur)
	i = (max(i, 0) + by + len(choices)) % len(choices)
	return choices[i], i
}

// a11yAction handles a press on the page's rows, and on Large text's on
// the Appearance page.
func (p *app) a11yAction(e sdk.ActionEvent) bool {
	if !onMenu(e.Screen) && (e.Screen != ui.SettingTheme || e.Node != ui.SettingLargeText) || !slices.Contains(a11yRows(), e.Node) {
		return false
	}
	a := &p.s.Settings.A11y
	flag := map[string]*bool{ui.SettingScreenReader: &a.Reader, ui.SettingHighContrast: &a.HighContrast, ui.SettingBoldText: &a.BoldText,
		ui.SettingColorInversion: &a.Invert, ui.SettingStickyKeys: &a.Sticky, ui.SettingMonoAudio: &a.Mono}[e.Node]
	// The choices whose setting is the index of the value.
	named := map[string]struct {
		p       *string
		choices []string
	}{ui.SettingColorCorrection: {&a.Correction, ui.ColorCorrections}, ui.SettingKeyFeedback: {&a.KeyFeedback, ui.KeyFeedbacks},
		ui.SettingA11yShortcut: {&a.Shortcut, ui.A11yShortcuts}}[e.Node]
	// Kept at once, as the volumes are: the next press steps on from it.
	switch {
	case flag != nil:
		*flag = !*flag
		p.set(e.Node, map[bool]float64{true: 1, false: 0}[*flag])
	case e.Node == ui.SettingPowerEndsCall:
		if p.s.PowerEndsCall == nil {
			return true
		}
		on := !*p.s.PowerEndsCall
		p.s.PowerEndsCall = &on
		p.set(e.Node, map[bool]float64{true: 1, false: 0}[on])
	case e.Node == ui.SettingSpeechVolume:
		p.stepSpeechVolume(e.Action == "up")
	case e.Node == ui.SettingAudioBalance:
		by := map[string]int{"right": 1, "left": -1}[e.Action]
		if by == 0 {
			return true
		}
		a.Balance = math.Max(-1, math.Min(1, math.Round((a.Balance+0.1*float64(by))*10)/10))
		p.set(e.Node, a.Balance)
	case e.Node == ui.SettingLargeText:
		i, ok := chosen(e.Action, p.largeTextStep(), indexes(len(ui.LargeTextZooms)))
		if !ok {
			return true
		}
		p.s.Settings.LargeText, p.s.Settings.LargerText = i > 0, i > 1
		p.set(e.Node, float64(i))
	case e.Node == ui.SettingReaderOnDemand:
		on, ok := chosen(e.Action, a.OnDemand, []bool{false, true})
		if !ok {
			return true
		}
		a.OnDemand = on
		p.set(e.Node, map[bool]float64{true: 1, false: 0}[on])
	case named.p != nil:
		v, ok := chosen(e.Action, *named.p, named.choices)
		if !ok {
			return true
		}
		*named.p = v
		p.set(e.Node, float64(slices.Index(named.choices, v)))
	default:
		ints := map[string]struct {
			p       *int
			choices []int
		}{ui.SettingMagnification: {&a.Magnification, ui.MagnificationLevels}, ui.SettingKeyRepeatDelay: {&a.RepeatDelay, ui.KeyRepeatDelays},
			ui.SettingKeyRepeatRate: {&a.RepeatRate, ui.KeyRepeatRates}, ui.SettingLongPress: {&a.LongPress, ui.LongPressDelays},
			ui.SettingSlowKeys: {&a.SlowKeys, ui.SlowKeyDelays}}[e.Node]
		if ints.p == nil {
			return false
		}
		v, ok := chosen(e.Action, *ints.p, ints.choices)
		if !ok {
			return true
		}
		*ints.p = v
		p.set(e.Node, float64(v))
	}
	p.updateMenu()
	return true
}
