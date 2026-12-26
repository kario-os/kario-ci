package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ui"
)

// Off, the accessibility settings add nothing to a frame (a renderer's
// pictures stay as they were); each one is checked, kept and read back.
func TestA11ySettings(t *testing.T) {
	dir := t.TempDir()
	c := loopCore(t, dir)
	dev, _ := DeviceByID("bar-t9")
	_ = c.onLoop(func() error {
		raw, _ := json.Marshal(c.Frame(dev))
		for _, k := range []string{"contrast", "bold", "invert", "daltonize", "magnify"} {
			if strings.Contains(string(raw), `"`+k+`"`) {
				t.Errorf("a default frame has %q", k)
			}
		}
		for _, bad := range []struct {
			key string
			v   float64
		}{
			{ui.SettingMagnification, 5}, {ui.SettingKeyRepeatDelay, 300}, {ui.SettingKeyRepeatRate, 7},
			{ui.SettingSlowKeys, 200}, {ui.SettingLongPress, 0}, {ui.SettingColorCorrection, 4},
			{ui.SettingColorCorrection, 1.5}, {ui.SettingKeyFeedback, -1}, {ui.SettingA11yShortcut, 4},
			{ui.SettingAudioBalance, 1.5},
		} {
			if err := c.settingsSet(bad.key, bad.v); err == nil {
				t.Errorf("%s %v was taken", bad.key, bad.v)
			}
		}
		for key, v := range map[string]float64{ui.SettingHighContrast: 1, ui.SettingBoldText: 1, ui.SettingColorInversion: 1,
			ui.SettingColorCorrection: 3, ui.SettingMagnification: 3, ui.SettingKeyRepeatDelay: 1000, ui.SettingKeyRepeatRate: 0,
			ui.SettingSlowKeys: 500, ui.SettingLongPress: 1500, ui.SettingStickyKeys: 1, ui.SettingKeyFeedback: 2,
			ui.SettingMonoAudio: 1, ui.SettingAudioBalance: -0.33, ui.SettingA11yShortcut: 2} {
			if err := c.settingsSet(key, v); err != nil {
				t.Errorf("%s %v: %v", key, v, err)
			}
		}
		f := c.Frame(dev)
		if !f.Contrast || !f.Bold || !f.Invert || f.Daltonize != ui.CorrectTritanomaly || f.Magnify != 0 {
			t.Errorf("frame %+v", f)
		}
		want := a11ySettings{HighContrast: true, BoldText: true, Invert: true, Correction: ui.CorrectTritanomaly, Magnification: 3,
			RepeatDelay: 1000, RepeatRate: 0, SlowKeys: 500, LongPress: 1500, Sticky: true, KeyFeedback: ui.FeedbackVibrate,
			Mono: true, Balance: -0.3, Shortcut: ui.ShortcutInvert, ShortcutAsked: true}
		if c.settings.A11y != want {
			t.Errorf("settings %+v", c.settings.A11y)
		}
		if k := c.keySettings(); k["repeat_delay"] != 1000 || k["repeat_rate"] != 0 || k["slow"] != 500 || k["long_press"] != 1500 || k["sticky"] != true || k["power_long"] != int64(1500) {
			t.Errorf("keys %v", k)
		}
		return nil
	})
	var saved struct {
		A11y a11ySettings `json:"accessibility"`
	}
	raw, _ := os.ReadFile(c.settingsPath())
	if err := json.Unmarshal(raw, &saved); err != nil || saved.A11y.LongPress != 1500 || saved.A11y.Correction != ui.CorrectTritanomaly {
		t.Fatalf("saved %+v: %v", saved.A11y, err)
	}
	applyTheme("", false)
	textBold = false
	// A settings file from before keeps the defaults.
	_ = os.WriteFile(c.settingsPath(), []byte(`{"ring_volume": 0.5}`), 0o600)
	_ = c.onLoop(func() error {
		c.loadSettings()
		if c.settings.A11y != defaultA11y() || c.settings.RingVolume != 0.5 {
			t.Errorf("old file: %+v", c.settings.A11y)
		}
		return nil
	})
}

// settings.get tells what phone-audiod's speech service speaks with, for
// Settings › Accessibility to say what the screen reader cannot say (it
// said "no voice yet" with Pico speaking English and Spanish): asked as
// the Shell connects to audiod, taken from the selftest's speech.sim,
// forgotten when audiod goes away. An audiod without the speech service
// leaves it out.
func TestSettingsTellTheVoice(t *testing.T) {
	speech := func(r *Runner) string {
		t.Helper()
		raw, err := json.Marshal(r.C.settingsGet()["speech"])
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	f := &fakeAudiod{speech: map[string]any{"engine": "pico", "simulated": false, "voices": []string{"en-GB", "en-US", "es-ES"}, "speaking": false}}
	r := fakeAudiodRunner(t, f)
	const pico = `{"engine":"pico","simulated":false,"voices":["en-GB","en-US","es-ES"]}`
	if _, ok := r.waitFor(func(string) bool { return speech(r) == pico }, 5000); !ok {
		t.Fatalf("settings.get's speech with Pico: %s", speech(r))
	}
	f.mu.Lock()
	f.speech = map[string]any{"engine": "simulated", "simulated": true, "speaking": false}
	f.mu.Unlock()
	if err := r.step("speech-engine", "ok"); err != nil {
		t.Fatal(err)
	}
	if got := speech(r); got != `{"engine":"simulated","simulated":true}` {
		t.Errorf("after speech.sim to the simulated engine: %s", got)
	}
	r.C.audioLost()
	if got := speech(r); got != "null" {
		t.Errorf("audiod gone: %s", got)
	}

	r, _ = audioRunner(t)
	r.pump(300 * time.Millisecond)
	if got := speech(r); got != "null" || !r.C.HasAudio() {
		t.Errorf("an audiod without the speech service: %s, audio up %v", got, r.C.HasAudio())
	}
}

// The text renderer's high contrast: its text is the black or white
// farthest from the theme's background; bold text is bold.
func TestTextRendererContrast(t *testing.T) {
	t.Cleanup(func() { applyTheme("", false); textBold = false })
	for theme, want := range map[string]cv.RGB{"": {R: 255, G: 255, B: 255}, "light": {}, "retro": {}, "amber": {R: 255, G: 255, B: 255}} {
		applyTheme(theme, true)
		if colFG != want || colDim != want {
			t.Errorf("%q: text %v, secondary %v", theme, colFG, colDim)
		}
	}
	applyTheme("light", false)
	if colDim == colFG {
		t.Error("without high contrast secondary text is dimmer")
	}
	textBold = true
	if !st(colFG, colBG).Bold {
		t.Error("bold text is not bold")
	}
}

// readerCore is a Core with the screen reader on and a page of the
// system's in front: a switch, a value, a field, a button.
func readerCore(t *testing.T) (*Core, *View) {
	c := loopCore(t, t.TempDir())
	v := newView(ui.Screen{ID: "test", Title: "Display", Body: []ui.Node{
		{Kind: ui.KindSection, Text: "Seeing"},
		{Kind: ui.KindItem, ID: "bold", Title: "Bold text", Role: ui.RoleSwitch, Checked: true, Actions: []ui.Action{{ID: "toggle", Label: "Switch", Primary: true}}},
		{Kind: ui.KindItem, ID: "vol", Title: "Media", Subtitle: "Music and videos", Trailing: "70%", Actions: []ui.Action{{ID: "up", Label: "Louder", Primary: true}}},
		{Kind: ui.KindInput, ID: "pin", Placeholder: "PIN", Secret: true},
		{Kind: ui.KindButton, ID: "save", Text: "Save", A11yLabel: "Save the changes", Actions: []ui.Action{{ID: "save", Label: "Save"}}},
	}})
	v.focus = "bold"
	_ = c.onLoop(func() error {
		c.booted = time.Now().Add(-bootDuration)
		c.sys.stack = append(c.sys.stack, v)
		c.Render()
		return nil
	})
	return c, v
}

func said(c *Core, from int) []string {
	lines, _ := c.spokenSince(from)
	return lines
}

// The reader says the page and the focus (role, state, place in the
// list), then what changes; keys move as before.
func TestScreenReader(t *testing.T) {
	c, v := readerCore(t)
	line := func(parts ...string) string {
		out := parts[0]
		for _, p := range parts[1:] {
			out = tr.T("%s, %s", out, p)
		}
		return out
	}
	if err := c.onLoop(func() error {
		if len(said(c, 0)) != 0 {
			return fmt.Errorf("off, it said %q", said(c, 0))
		}
		if err := c.settingsSet(ui.SettingScreenReader, 1); err != nil {
			return err
		}
		c.Render()
		want := []string{tr.T("Screen reader on"), line("Display", "Seeing", "Bold text", tr.T("switch"), tr.T("on"), tr.T("item %d of %d", 1, 4))}
		if got := said(c, 0); strings.Join(got, "|") != strings.Join(want, "|") {
			return fmt.Errorf("turned on: %q, want %q", got, want)
		}
		c.Render()
		if len(said(c, 2)) != 0 {
			return fmt.Errorf("nothing changed, it said %q", said(c, 2))
		}
		c.moveFocus(v, 1)
		c.Render()
		if got := said(c, 2); len(got) != 1 || got[0] != line("Media", "Music and videos", "70%", tr.T("item %d of %d", 2, 4)) {
			return fmt.Errorf("down: %q", got)
		}
		v.S.Body[2].Trailing = "80%"
		c.Render()
		if got := said(c, 3); len(got) != 1 || got[0] != line("80%", tr.T("item %d of %d", 2, 4)) {
			return fmt.Errorf("its value changed: %q", got)
		}
		c.moveFocus(v, 1)
		v.inputs["pin"] = "123"
		c.Render()
		if got := said(c, 4); len(got) != 1 || got[0] != line("PIN", tr.T("edit box"), tr.T("%d characters entered", 3), tr.T("item %d of %d", 3, 4)) {
			return fmt.Errorf("a PIN field: %q", got)
		}
		c.moveFocus(v, 1)
		c.Render()
		if got := said(c, 5); len(got) != 1 || got[0] != line("Save the changes", tr.T("button"), tr.T("item %d of %d", 4, 4)) {
			return fmt.Errorf("a button with its own label: %q", got)
		}
		c.showToast("Saved")
		c.Render()
		if got := said(c, 6); len(got) != 1 || got[0] != "Saved" {
			return fmt.Errorf("a toast: %q", got)
		}
		yes, no := (&confirmOverlay{}).labels()
		c.pushOverlay(&confirmOverlay{text: "Discard the changes?"})
		c.Render()
		if got := said(c, 7); len(got) != 1 || got[0] != line("Discard the changes?", tr.T("OK: %s; Back: %s", yes, no)) {
			return fmt.Errorf("a dialog: %q", got)
		}
		m := &menuOverlay{title: "Options", entries: []menuEntry{{label: "Copy"}, {label: "Forward"}}}
		c.pushOverlay(m)
		c.Render()
		m.sel = 1
		c.Render()
		if got := said(c, 8); len(got) != 2 || got[0] != line("Options", "Copy", tr.T("item %d of %d", 1, 2)) ||
			got[1] != line("Forward", tr.T("item %d of %d", 2, 2)) {
			return fmt.Errorf("a menu: %q", got)
		}
		c.popOverlay(m)
		c.overlays = nil
		c.Render()
		// On demand: nothing by itself; the shortcut held reads.
		if err := c.settingsSet(ui.SettingReaderOnDemand, 1); err != nil {
			return err
		}
		n := len(said(c, 0))
		c.moveFocus(v, -1)
		c.showToast("Another")
		c.Render()
		if got := said(c, 0)[n:]; len(got) != 0 {
			return fmt.Errorf("on demand, it said %q", got)
		}
		c.Key(Key{Name: KeyA11y, Long: true})
		if got := said(c, 0)[n:]; len(got) != 1 || got[0] != line("Display", "Seeing", "PIN", tr.T("edit box"), tr.T("%d characters entered", 3), tr.T("item %d of %d", 3, 4)) {
			return fmt.Errorf("read on demand: %q", got)
		}
		if err := c.settingsSet(ui.SettingScreenReader, 0); err != nil {
			return err
		}
		if got := said(c, 0); got[len(got)-1] != tr.T("Screen reader off") {
			return fmt.Errorf("turned off: %q", got)
		}
		// Off, the long press is a hold on its way to the shortcut's 3 s:
		// nothing said or shown.
		n = len(said(c, 0))
		c.toast = nil
		c.Key(Key{Name: KeyA11y, Long: true})
		c.moveFocus(v, 1)
		c.Render()
		if len(said(c, 0)) != n || c.toast != nil {
			return fmt.Errorf("off: said %q, toast %+v", said(c, 0)[n:], c.toast)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// In a text field the reader says what the input method highlights as the
// keys go (the candidate, the letter a multi-tap key is on), what goes
// into the field and not all its text again, then the suggestion OK would
// take, and the mode # turns to.
func TestScreenReaderReadsTheInputMethod(t *testing.T) {
	c := loopCore(t, t.TempDir())
	v := newView(ui.Screen{ID: "msg", Title: "Message", Body: []ui.Node{{Kind: ui.KindInput, ID: "f", Placeholder: "Text"}}})
	highlit := func() string {
		for _, r := range c.ime.Rows() {
			if r.Active {
				return r.Items[r.Sel]
			}
		}
		return ""
	}
	if err := c.onLoop(func() error {
		c.booted = time.Now().Add(-bootDuration)
		c.sys.stack = append(c.sys.stack, v)
		c.SetKeypad("t9")
		c.ime.SetMode(ime.Zh)
		if err := c.settingsSet(ui.SettingScreenReader, 1); err != nil {
			return err
		}
		c.Render()
		for round := range 2 {
			_, from := c.spokenSince(0)
			c.Key(Runes("94664486"))
			c.Render()
			word := highlit()
			if got := said(c, from); len(got) != 1 || got[0] != withWord(word) {
				return fmt.Errorf("pinyin typed: %q, want the candidate %q", got, word)
			}
			_, from = c.spokenSince(0)
			c.Key(Named(KeyEnter))
			c.Render()
			if got, next := said(c, from), highlit(); len(got) != 2 || got[0] != word || got[1] != withWord(next) {
				return fmt.Errorf("OK (word %d): %q, want %q then the suggestion %q", round+1, got, word, withWord(next))
			}
			c.Key(Named(KeyEsc))
			c.Render()
		}
		_, from := c.spokenSince(0)
		c.Key(Runes("#"))
		c.Render()
		if got := said(c, from); len(got) != 1 || got[0] != c.ime.Indicator() {
			return fmt.Errorf("#: %q, want %q", got, c.ime.Indicator())
		}
		c.SetIMEMode(string(ime.Lower))
		c.Render()
		for _, want := range []string{"a", "b"} {
			_, from = c.spokenSince(0)
			c.Key(Runes("2"))
			c.Render()
			if got := said(c, from); len(got) != 1 || got[0] != want {
				return fmt.Errorf("multi-tap 2: %q, want %q", got, want)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// withWord is how the reader says a candidate highlighted the first time
// in a composition: a common character with a word holding it.
func withWord(s string) string {
	if w := ime.CharWord(s); w != "" {
		return tr.T("%s, %s", s, tr.T("%s's %s", w, s))
	}
	return s
}

// readerIMECore is a Core with the reader on, in Simplified Chinese, and a
// message field focused, its input method 9-key pinyin.
func readerIMECore(t *testing.T) *Core {
	c := loopCore(t, t.TempDir())
	v := newView(ui.Screen{ID: "msg", Title: "Message", Body: []ui.Node{{Kind: ui.KindInput, ID: "f", Placeholder: "Text"}}})
	if err := c.onLoop(func() error {
		i18n.SetLang(i18n.SimplifiedChinese)
		c.booted = time.Now().Add(-bootDuration)
		c.sys.stack = append(c.sys.stack, v)
		c.SetKeypad("t9")
		c.ime.SetMode(ime.Zh)
		err := c.settingsSet(ui.SettingScreenReader, 1)
		c.Render()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return c
}

// A mark alone is said by its name, as a speech engine says nothing for
// most marks: the punctuation bar's highlight and the mark OK puts in, the
// mark a multi-tap key is on, the symbol table's highlight and, back from
// the table, the mark it put in (not the page again).
func TestScreenReaderSaysMarksByName(t *testing.T) {
	c := readerIMECore(t)
	comma, stop := tr.T("comma"), tr.T("full stop")
	symbols := func(i int) string {
		return tr.T("item %d of %d", i, len(symbolPages[0]))
	}
	if err := c.onLoop(func() error {
		if comma != "\u9017\u53f7" || stop != "\u53e5\u53f7" {
			return fmt.Errorf("comma %q, full stop %q in Simplified Chinese", comma, stop)
		}
		for i, s := range []struct {
			k    Key
			mode ime.Mode
			want []string
		}{
			{Runes("1"), ime.Zh, []string{comma}},
			{Runes("1"), ime.Zh, []string{stop}},
			{Named(KeyEnter), ime.Zh, []string{stop}},
			{Runes("1"), ime.Lower, []string{tr.T("dot")}},
			{Runes("1"), ime.Lower, []string{comma}},
			{Named(KeyRight), ime.Lower, []string{comma}},
			{Runes("*"), ime.Lower, []string{joinSpoken(tr.T("Symbols %d/%d · * next page", 1, len(symbolPages)), comma, symbols(1))}},
			{Named(KeyRight), ime.Lower, []string{joinSpoken(stop, symbols(2))}},
			{Named(KeyEnter), ime.Lower, []string{stop}},
		} {
			if c.ime.Mode() != s.mode {
				c.SetIMEMode(string(s.mode))
				c.Render()
			}
			_, from := c.spokenSince(0)
			c.Key(s.k)
			c.Render()
			if got := said(c, from); !slices.Equal(got, s.want) {
				return fmt.Errorf("key %d (%s %q): said %q, want %q", i+1, s.k.Name, string(s.k.Runes), got, s.want)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A common character highlighted alone is said with a word holding it the
// first time in a composition, as its homophones sound the same (zhang:
// U+5F20 in yi zhang, U+7AE0 in wen zhang); highlighted again it is said
// alone. A word highlighted, and what goes in, are said as written.
func TestScreenReaderDescribesCharacters(t *testing.T) {
	c := readerIMECore(t)
	const zhang, yiZhang, zhangSan = "\u5f20", "\u4e00\u5f20", "\u5f20\u4e09"
	highlit := func() string {
		for _, r := range c.ime.Rows() {
			if r.Active {
				return r.Items[r.Sel]
			}
		}
		return ""
	}
	// press says one line: the highlighted candidate, with its word the
	// first time.
	heard := map[string]bool{}
	press := func(k Key) (string, error) {
		_, from := c.spokenSince(0)
		c.Key(k)
		c.Render()
		h := highlit()
		want := h
		if !heard[h] {
			want = withWord(h)
		}
		heard[h] = true
		if got := said(c, from); len(got) != 1 || got[0] != want {
			return "", fmt.Errorf("%s %q: said %q, want %q", k.Name, string(k.Runes), got, want)
		}
		return want, nil
	}
	find := func(digits, cand string) (string, error) {
		clear(heard)
		line, err := press(Runes(digits))
		for n := 0; err == nil && highlit() != cand; n++ {
			if n == 60 {
				return "", fmt.Errorf("%s: no %q in 60 candidates", digits, cand)
			}
			line, err = press(Named(KeyRight))
		}
		return line, err
	}
	if err := c.onLoop(func() error {
		if w := ime.CharWord(zhang); w != yiZhang {
			return fmt.Errorf("the word for U+5F20: %q, want %q", w, yiZhang)
		}
		line, err := find("94264", zhang)
		if err != nil {
			return err
		}
		if want := "\u5f20\uff0c\u4e00\u5f20\u7684\u5f20"; line != want {
			return fmt.Errorf("U+5F20 highlighted: %q, want %q", line, want)
		}
		if _, err := press(Named(KeyLeft)); err != nil {
			return err
		}
		if line, err := press(Named(KeyRight)); err != nil || line != zhang {
			return fmt.Errorf("U+5F20 highlighted again: %q, %v", line, err)
		}
		_, from := c.spokenSince(0)
		c.Key(Named(KeyEnter))
		c.Render()
		if got := said(c, from); len(got) == 0 || got[0] != zhang {
			return fmt.Errorf("U+5F20 put in: %q", got)
		}
		c.Key(Named(KeyEsc))
		c.Render()
		if line, err := find("94264726", zhangSan); err != nil || line != zhangSan {
			return fmt.Errorf("the word highlighted: %q, %v", line, err)
		}
		_, from = c.spokenSince(0)
		c.Key(Named(KeyEnter))
		c.Render()
		if got := said(c, from); len(got) == 0 || got[0] != zhangSan {
			return fmt.Errorf("the word put in: %q, want %q first", got, zhangSan)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// An emoji is said by its CLDR short name in the interface language, as a
// speech engine says nothing for one (or its code point): the symbol
// table's emoji page highlighting U+1F602 says it in Simplified Chinese,
// the emoji OK puts in is said by name back in the field, and a message
// in a list, a field's text and a toast say the name in place. An emoji
// without a name (a flag) is said as before.
func TestScreenReaderSaysEmojiNames(t *testing.T) {
	c := readerIMECore(t)
	const tears, heart, thumbs = "\u7b11\u54ed\u4e86", "\u7ea2\u5fc3", "\u62c7\u6307\u5411\u4e0a"
	const okay = "\u597d\u7684"
	emoji := func(i int) string { return tr.T("item %d of %d", i, emojiPage) }
	if err := c.onLoop(func() error {
		c.SetIMEMode(string(ime.Lower))
		c.Render()
		for i, s := range []struct {
			k    Key
			want []string
		}{
			{Runes("*"), nil},
			{Runes("*"), nil},
			{Runes("*"), nil},
			{Runes("*"), []string{joinSpoken(tr.T("Emoji %d/%d · * next page", 1, 4), tears, emoji(1))}},
			{Named(KeyRight), []string{joinSpoken(heart, emoji(2))}},
			{Named(KeyEnter), []string{heart}},
		} {
			_, from := c.spokenSince(0)
			c.Key(s.k)
			c.Render()
			if got := said(c, from); s.want != nil && !slices.Equal(got, s.want) {
				return fmt.Errorf("key %d (%s %q): said %q, want %q", i+1, s.k.Name, string(s.k.Runes), got, s.want)
			}
		}
		v := newView(ui.Screen{ID: "chats", Title: "Chats", Body: []ui.Node{
			{Kind: ui.KindItem, ID: "li", Title: "Li Si", Subtitle: okay + "\U0001F602", Actions: []ui.Action{{ID: "open", Label: "Open", Primary: true}}},
			{Kind: ui.KindInput, ID: "f", Placeholder: "Text"},
		}})
		v.focus = "li"
		v.inputs["f"] = "ok\U0001F602"
		c.sys.stack = append(c.sys.stack, v)
		for _, s := range []struct {
			what string
			do   func()
			want string
		}{
			{"a message in a list", func() {}, joinSpoken("Chats", "Li Si", okay+tears, tr.T("item %d of %d", 1, 2))},
			{"a field's text", func() { c.moveFocus(v, 1) }, joinSpoken("Text", tr.T("edit box"), "ok "+tears, tr.T("item %d of %d", 2, 2))},
			{"a toast", func() { c.showToast("\U0001F44D") }, thumbs},
			{"a flag", func() { c.showToast("\U0001F1E8\U0001F1F3") }, "\U0001F1E8\U0001F1F3"},
		} {
			_, from := c.spokenSince(0)
			s.do()
			c.Render()
			if got := said(c, from); !slices.Equal(got, []string{s.want}) {
				return fmt.Errorf("%s: said %q, want %q", s.what, got, s.want)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The name goes where the emoji was, as TalkBack says it: with a space
// between it and a word or another name beside it (none between Han
// characters), a zero-width joiner between two names as one, and no mark
// added, so the speech engine pauses where it did. One shown as text (no
// U+FE0F after it) and one without a name (a flag, a keycap) stay.
func TestScreenReaderSaysEmojiInPlace(t *testing.T) {
	c := loopCore(t, t.TempDir())
	const tears = "\u7b11\u54ed\u4e86"
	for _, s := range []struct {
		lang, text, want string
	}{
		{i18n.English, "lol\U0001F602\U0001F602!", "lol face with tears of joy face with tears of joy!"},
		{i18n.English, "I \u2764\ufe0f you", "I red heart you"},
		{i18n.English, "I \u2764 you", "I \u2764 you"},
		{i18n.English, "\U0001F44D\U0001F3FDok", "thumbs up medium skin tone ok"},
		{i18n.English, "\U0001F468\u200d\U0001F469\u200d\U0001F467", "man woman girl"},
		{i18n.English, "\U0001F1E8\U0001F1F3 1\ufe0f\u20e3", "\U0001F1E8\U0001F1F3 1\ufe0f\u20e3"},
		{i18n.Spanish, "vale\U0001F44D", "vale pulgar hacia arriba"},
		{i18n.SimplifiedChinese, "\u597d\u7684\U0001F602\u3002", "\u597d\u7684" + tears + "\u3002"},
		{i18n.SimplifiedChinese, "ok\U0001F602\U0001F602", "ok " + tears + " " + tears},
		{i18n.TraditionalChinese, "\U0001F44D", "\u8b9a"},
	} {
		if err := c.onLoop(func() error {
			i18n.SetLang(s.lang)
			_, from := c.spokenSince(0)
			c.speak(s.text, true)
			if got := said(c, from); !slices.Equal(got, []string{s.want}) {
				return fmt.Errorf("%s %q: said %q, want %q", s.lang, s.text, got, s.want)
			}
			return nil
		}); err != nil {
			t.Error(err)
		}
	}
}

// The caret moving in a field says what it moved over, as a phone's screen
// reader does: a character (a mark, an emoji or a space by its name, a
// common one with its word), the text Home or End went over; with Shift,
// what the selection let go of and took in. A key that leaves the caret
// where it is says nothing.
func TestScreenReaderSaysTheCaretMoves(t *testing.T) {
	c := readerIMECore(t)
	const tears, good = "\u7b11\u54ed\u4e86", "\u597d"
	sel, unsel := tr.T("selected"), tr.T("not selected")
	if err := c.onLoop(func() error {
		v := c.current().top()
		v.inputs["f"] = "ok\uff0c" + good + "\U0001F602 a"
		c.Render()
		rest := "k\uff0c" + good + tears + " a"
		shift := func(name string) Key { return Key{Name: name, Shift: true} }
		for i, s := range []struct {
			k    Key
			want []string
		}{
			{Named(KeyLeft), []string{"a"}},
			{Named(KeyLeft), []string{tr.T("space")}},
			{Named(KeyLeft), []string{tears}},
			{Named(KeyLeft), []string{withWord(good)}},
			{Named(KeyLeft), []string{tr.T("comma")}},
			{Named(KeyRight), []string{tr.T("comma")}},
			{Named(KeyFirst), []string{"ok\uff0c"}},
			{Named(KeyLeft), nil},
			{Named(KeyRight), []string{"o"}},
			{shift(KeyRight), []string{joinSpoken("k", sel)}},
			{shift(KeyLeft), []string{joinSpoken("k", unsel)}},
			{shift(KeyLast), []string{joinSpoken(rest, sel)}},
			{shift(KeyUp), []string{joinSpoken(rest, unsel, "o", sel)}},
			{Named(KeyRight), []string{joinSpoken("o", unsel)}},
			{Named(KeyLast), []string{rest}},
			{Named(KeyRight), nil},
			{Named(KeySelectAll), []string{joinSpoken("o"+rest, sel)}},
		} {
			_, from := c.spokenSince(0)
			c.Key(s.k)
			c.Render()
			if got := said(c, from); !slices.Equal(got, s.want) {
				return fmt.Errorf("key %d (%s, shift %v): said %q, want %q", i+1, s.k.Name, s.k.Shift, got, s.want)
			}
		}
		if got := v.inputs["f"]; got != "ok\uff0c"+good+"\U0001F602 a" {
			return fmt.Errorf("the field holds %q after the moves", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// Deleting in a field says what went, as TalkBack does, not the text
// left: a character (a mark, an emoji or a space by its name), the word a
// held Backspace takes, what Undo takes back, a selection deleted, or cut
// from the options menu. Typing and the app changing the text are said as
// before; a password field says no character.
func TestScreenReaderSaysWhatIsDeleted(t *testing.T) {
	c := readerIMECore(t)
	const tears, good = "\u7b11\u54ed\u4e86", "\u597d"
	if err := c.onLoop(func() error {
		v := c.current().top()
		v.inputs["f"] = "ok\uff0c" + good + "\U0001F602 hello"
		c.Render()
		for i, s := range []struct {
			k    Key
			want []string
		}{
			{Key{Name: KeyBackspace, Long: true}, []string{"hello"}},
			{Named(KeyBackspace), []string{tr.T("space")}},
			{Named(KeyLeft), []string{tears}},
			{Named(KeyDelete), []string{tears}},
			{Named(KeyBackspace), []string{good}},
			{Named(KeyBackspace), []string{tr.T("comma")}},
			{Runes(good), []string{good}},
			{Named(KeyUndo), []string{good}},
			{Runes(good), []string{good}},
			{Named(KeyLeft), []string{withWord(good)}},
			{Key{Name: KeyFirst, Shift: true}, []string{joinSpoken("ok", tr.T("selected"))}},
			{Named(KeyBackspace), []string{"ok"}},
			{Named(KeySelectAll), []string{joinSpoken(good, tr.T("selected"))}},
		} {
			_, from := c.spokenSince(0)
			c.Key(s.k)
			c.Render()
			if got := said(c, from); !slices.Equal(got, s.want) {
				return fmt.Errorf("key %d (%s %q, long %v, shift %v): said %q, want %q", i+1, s.k.Name, string(s.k.Runes), s.k.Long, s.k.Shift, got, s.want)
			}
		}
		m := &menuOverlay{title: "Options", entries: c.editEntries(v, v.focused())}
		c.pushOverlay(m)
		c.Render()
		m.sel = slices.IndexFunc(m.visible(), func(e menuEntry) bool { return e.label == tr.T("Cut") })
		if m.sel < 0 {
			return fmt.Errorf("no Cut in the options menu: %+v", m.visible())
		}
		c.Render()
		_, from := c.spokenSince(0)
		c.Key(Named(KeyEnter))
		c.Render()
		if got, want := said(c, from), []string{good, tr.T("Copied")}; !slices.Equal(got, want) || v.inputs["f"] != "" {
			return fmt.Errorf("the options menu's Cut: said %q, want %q; the field holds %q", got, want, v.inputs["f"])
		}
		page := func(value string, body ...ui.Node) ui.Screen {
			return ui.Screen{ID: "msg", Title: "Message", Body: append([]ui.Node{{Kind: ui.KindInput, ID: "f", Placeholder: "Text", Value: value}}, body...)}
		}
		for _, s := range []struct{ value, want string }{
			{"ok\uff0c" + good, "ok\uff0c" + good},
			{"ok\uff0c", "ok\uff0c"},
			{"", tr.T("empty")},
		} {
			_, from := c.spokenSince(0)
			v.replace(page(s.value))
			c.Render()
			if got := said(c, from); !slices.Equal(got, []string{s.want}) {
				return fmt.Errorf("the app set %q: said %q, want %q", s.value, got, s.want)
			}
		}
		v.replace(page("", ui.Node{Kind: ui.KindInput, ID: "pin", Placeholder: "PIN", Secret: true, Value: "123"}))
		c.moveFocus(v, 1)
		c.Render()
		_, from = c.spokenSince(0)
		c.Key(Named(KeyBackspace))
		c.Render()
		if got, want := said(c, from), []string{joinSpoken(tr.T("%d characters entered", 2), tr.T("item %d of %d", 2, 2))}; !slices.Equal(got, want) || v.inputs["pin"] != "12" {
			return fmt.Errorf("Backspace in a password field: said %q, want %q; the field holds %q", got, want, v.inputs["pin"])
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The caret moving over one common character says it with a word holding
// it, as Chinese screen readers do, every time: a homophone typed is told
// apart by ear (zhang: U+5F20 in yi zhang, not U+7AE0). One without a word
// (U+658C) is said alone, a mark by its name; a selection says the
// character alone, as before. In English letters are said as before.
func TestScreenReaderSaysTheCaretsCharacterWithAWord(t *testing.T) {
	c := readerIMECore(t)
	const zhang, bin, rest = "\u5f20", "\u658c", "\u658c\uff0ca"
	const yiZhang = "\u5f20\uff0c\u4e00\u5f20\u7684\u5f20"
	type step struct {
		k    Key
		want string
	}
	moves := func(steps ...step) error {
		for i, s := range steps {
			_, from := c.spokenSince(0)
			c.Key(s.k)
			c.Render()
			if got := said(c, from); !slices.Equal(got, []string{s.want}) {
				return fmt.Errorf("key %d (%s, shift %v): said %q, want %q", i+1, s.k.Name, s.k.Shift, got, s.want)
			}
		}
		return nil
	}
	if err := c.onLoop(func() error {
		if w := ime.CharWord(bin); w != "" {
			return fmt.Errorf("U+658C has the word %q", w)
		}
		v := c.current().top()
		v.inputs["f"] = zhang + rest
		c.Render()
		if err := moves(
			step{Named(KeyLeft), "a"},
			step{Named(KeyLeft), tr.T("comma")},
			step{Named(KeyLeft), bin},
			step{Named(KeyLeft), yiZhang},
			step{Named(KeyRight), yiZhang},
			step{Key{Name: KeyLeft, Shift: true}, joinSpoken(zhang, tr.T("selected"))},
			step{Named(KeyRight), joinSpoken(zhang, tr.T("not selected"))},
			step{Named(KeyLast), rest},
		); err != nil {
			return err
		}
		i18n.SetLang(i18n.English)
		c.SetIMEMode(string(ime.Lower))
		v.inputs["f"] = "ok,"
		c.Render()
		return moves(
			step{Named(KeyLeft), "comma"},
			step{Named(KeyLeft), "k"},
			step{Named(KeyLeft), "o"},
		)
	}); err != nil {
		t.Fatal(err)
	}
}

// Ctrl + ← → say the word the caret went over, as ← → say a character: a
// Chinese word (the input method dictionary's), one character with a word
// holding it, a word with the space, mark or emoji after it (the emoji by
// its name); with Shift, what the selection took in or let go of. Ctrl + ←
// at the start says nothing.
func TestScreenReaderSaysTheWordTheCaretPasses(t *testing.T) {
	c := readerIMECore(t)
	const today, weather, good, use = "\u4eca\u5929", "\u5929\u6c14", "\u5f88\u597d", "\u7528"
	const thumbs = "\u62c7\u6307\u5411\u4e0a \u4e2d\u7b49\u80a4\u8272"
	sel, unsel := tr.T("selected"), tr.T("not selected")
	word := func(name string, shift bool) Key { return Key{Name: name, Ctrl: true, Shift: shift} }
	type step struct {
		k    Key
		want []string
	}
	moves := func(text string, steps ...step) error {
		c.current().top().inputs["f"] = text
		c.Render()
		for i, s := range steps {
			_, from := c.spokenSince(0)
			c.Key(s.k)
			c.Render()
			if got := said(c, from); !slices.Equal(got, s.want) {
				return fmt.Errorf("%+q, key %d (%s, ctrl %v, shift %v): said %q, want %q", text, i+1, s.k.Name, s.k.Ctrl, s.k.Shift, got, s.want)
			}
		}
		return nil
	}
	if err := c.onLoop(func() error {
		if err := moves(today+weather+good,
			step{word(KeyLeft, false), []string{good}},
			step{word(KeyLeft, false), []string{weather}},
			step{word(KeyRight, false), []string{weather}},
			step{word(KeyRight, true), []string{joinSpoken(good, sel)}},
			step{word(KeyLeft, false), []string{joinSpoken(good, unsel)}},
			step{word(KeyLeft, true), []string{joinSpoken(weather, sel)}},
		); err != nil {
			return err
		}
		return moves(use+"Go, big "+good+"\U0001F44D\U0001F3FDok",
			step{word(KeyLeft, false), []string{"ok"}},
			step{word(KeyLeft, false), []string{good + thumbs}},
			step{word(KeyLeft, false), []string{"big"}},
			step{word(KeyLeft, false), []string{"Go,"}},
			step{word(KeyLeft, false), []string{withWord(use)}},
			step{word(KeyLeft, false), nil},
			step{word(KeyRight, false), []string{withWord(use)}},
		)
	}); err != nil {
		t.Fatal(err)
	}
}

// An emoji goes in one press, as the user sees it, and the reader says its
// name: a zero-width-joined family, one with a skin tone (← over it too),
// ❤️ from the emoji page. Regression: Backspace took a code point at a
// time; after ❤️ the first took the invisible U+FE0F alone and the reader
// said nothing.
func TestScreenReaderSaysTheWholeEmojiDeleted(t *testing.T) {
	c := readerIMECore(t)
	const heart, thumbs, family = "\u7ea2\u5fc3", "\u62c7\u6307\u5411\u4e0a \u4e2d\u7b49\u80a4\u8272", "\u7537\u4eba \u5973\u4eba \u5973\u5b69"
	if err := c.onLoop(func() error {
		v := c.current().top()
		v.inputs["f"] = "ok\u2764\ufe0f\U0001F44D\U0001F3FD\U0001F468\u200d\U0001F469\u200d\U0001F467"
		c.Render()
		for i, s := range []struct {
			k          Key
			want, left string
		}{
			{Named(KeyBackspace), family, "ok\u2764\ufe0f\U0001F44D\U0001F3FD"},
			{Named(KeyLeft), thumbs, "ok\u2764\ufe0f\U0001F44D\U0001F3FD"},
			{Named(KeyBackspace), heart, "ok\U0001F44D\U0001F3FD"},
			{Named(KeyDelete), thumbs, "ok"},
		} {
			_, from := c.spokenSince(0)
			c.Key(s.k)
			c.Render()
			if got := said(c, from); !slices.Equal(got, []string{s.want}) || v.inputs["f"] != s.left {
				return fmt.Errorf("key %d (%s): said %q, want %q; the field holds %+q, want %+q", i+1, s.k.Name, got, s.want, v.inputs["f"], s.left)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A password field's count is of its characters as the user sees them,
// as its dots are: ❤️, 👍🏽 and e with U+0301 are three, and one
// Backspace leaves two. Regression: the reader counted code points, six
// and then four.
func TestScreenReaderCountsAPasswordAsShown(t *testing.T) {
	c := readerIMECore(t)
	if err := c.onLoop(func() error {
		v := c.current().top()
		v.replace(ui.Screen{ID: "msg", Title: "Message", Body: []ui.Node{
			{Kind: ui.KindInput, ID: "f", Placeholder: "Text"},
			{Kind: ui.KindInput, ID: "pin", Placeholder: "PIN", Secret: true, Value: password3},
		}})
		c.Render()
		place := tr.T("item %d of %d", 2, 2)
		_, from := c.spokenSince(0)
		c.moveFocus(v, 1)
		c.Render()
		if got, want := said(c, from), []string{joinSpoken("PIN", tr.T("edit box"), tr.T("%d characters entered", 3), place)}; !slices.Equal(got, want) {
			return fmt.Errorf("the focus on a password of three characters: said %q, want %q", got, want)
		}
		_, from = c.spokenSince(0)
		c.Key(Named(KeyBackspace))
		c.Render()
		if got, want := said(c, from), []string{joinSpoken(tr.T("%d characters entered", 2), place)}; !slices.Equal(got, want) || v.inputs["pin"] != "\u2764\ufe0f\U0001F44D\U0001F3FD" {
			return fmt.Errorf("Backspace in it: said %q, want %q; the field holds %+q", got, want, v.inputs["pin"])
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// Turning a page of the symbol table (* and #, Chr / Sym out of a key's
// variants) says the page's name with the entry, as opening it does; the
// highlight moving on the page says the entry alone.
func TestScreenReaderSaysSymbolPages(t *testing.T) {
	c := readerIMECore(t)
	const heart = "\u7ea2\u5fc3"
	symbols := func(page int) string { return tr.T("Symbols %d/%d · * next page", page, len(symbolPages)) }
	place := func(i int) string { return tr.T("item %d of %d", i, len(symbolPages[0])) }
	vs := ime.Variants('e', false)
	if err := c.onLoop(func() error {
		c.SetIMEMode(string(ime.Lower))
		c.Render()
		for i, s := range []struct {
			k    Key
			want []string
		}{
			{Runes("*"), []string{joinSpoken(symbols(1), tr.T("comma"), place(1))}},
			{Runes("*"), []string{joinSpoken(symbols(2), tr.T("comma"), place(1))}},
			{Named(KeyRight), []string{joinSpoken(tr.T("dot"), place(2))}},
			{Runes("*"), []string{joinSpoken(symbols(3), tr.T("frowning face"), place(2))}},
			{Runes("#"), []string{joinSpoken(symbols(2), tr.T("dot"), place(2))}},
			{Named(KeySym), []string{joinSpoken(symbols(3), tr.T("frowning face"), place(2))}},
			{Runes("*"), []string{joinSpoken(tr.T("Emoji %d/%d · * next page", 1, 4), heart, tr.T("item %d of %d", 2, emojiPage))}},
			{Runes("e"), []string{joinSpoken(tr.T("Variants of “%s” · press it again for the next", "e"), vs[0], tr.T("item %d of %d", 1, len(vs)))}},
			{Named(KeySym), []string{joinSpoken(tr.T("Emoji %d/%d · * next page", 1, 4), "\u7b11\u54ed\u4e86", tr.T("item %d of %d", 1, emojiPage))}},
		} {
			_, from := c.spokenSince(0)
			c.Key(s.k)
			c.Render()
			if got := said(c, from); !slices.Equal(got, s.want) {
				return fmt.Errorf("key %d (%s %q): said %q, want %q", i+1, s.k.Name, string(s.k.Runes), got, s.want)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A live line is said when it changes, after the focus and before a
// toast, the focus elsewhere; a page that opens reads its title and focus
// only, and a line without the role is never said by itself.
func TestScreenReaderLive(t *testing.T) {
	c := loopCore(t, t.TempDir())
	page := func(result string) ui.Screen {
		return ui.Screen{ID: "calc", Title: "Calculator", Body: []ui.Node{
			{Kind: ui.KindText, Text: "12+30"},
			{Kind: ui.KindText, Text: result, Role: ui.RoleLive, A11yLabel: map[bool]string{true: "Equals " + strings.TrimPrefix(result, "= ")}[result != ""]},
			{Kind: ui.KindItem, ID: "eq", Title: "=", A11yLabel: "Equals", Actions: []ui.Action{{ID: "press", Label: "Equals", Primary: true}}},
		}}
	}
	v := newView(page("= 42"))
	if err := c.onLoop(func() error {
		c.booted = time.Now().Add(-bootDuration)
		c.sys.stack = append(c.sys.stack, v)
		_ = c.settingsSet(ui.SettingScreenReader, 1)
		c.Render()
		if got := said(c, 1); len(got) != 1 || got[0] != tr.T("%s, %s", "Calculator", "Equals") {
			return fmt.Errorf("the page opened: %q", got)
		}
		v.replace(page("= 43"))
		v.S.Body[0].Text = "12+31"
		c.showToast("Copied")
		c.Render()
		if got := said(c, 2); strings.Join(got, "|") != "Equals 43|Copied" {
			return fmt.Errorf("the result changed: %q", got)
		}
		c.Render()
		v.replace(page(""))
		c.Render()
		if got := said(c, 4); len(got) != 0 {
			return fmt.Errorf("nothing new to say: %q", got)
		}
		v.replace(page("= 5"))
		c.Render()
		if got := said(c, 4); len(got) != 1 || got[0] != "Equals 5" {
			return fmt.Errorf("a result again: %q", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// Back from reading on demand, the reader says the focused item's state
// once, whether the page showed the new value before the setting came
// (Settings does; r90-product: a frame drawn between them, nothing said)
// or after.
func TestScreenReaderLeavesOnDemand(t *testing.T) {
	for _, screenFirst := range []bool{true, false} {
		c, v := readerCore(t)
		_ = c.onLoop(func() error {
			_ = c.settingsSet(ui.SettingScreenReader, 1)
			c.moveFocus(v, 1)
			c.Render()
			_ = c.settingsSet(ui.SettingReaderOnDemand, 1)
			c.Render()
			n := len(said(c, 0))
			if screenFirst {
				v.S.Body[2].Trailing = "80%"
				c.Render()
				_ = c.settingsSet(ui.SettingReaderOnDemand, 0)
			} else {
				_ = c.settingsSet(ui.SettingReaderOnDemand, 0)
				v.S.Body[2].Trailing = "80%"
			}
			c.Render()
			c.Render()
			want, times := tr.T("%s, %s", "80%", tr.T("item %d of %d", 2, 4)), 0
			got := said(c, 0)[n:]
			for _, l := range got {
				if l == want {
					times++
				}
			}
			if times != 1 || got[len(got)-1] != want {
				t.Errorf("screen first %v: said %q, want %q once", screenFirst, got, want)
			}
			return nil
		})
	}
}

// A dialog that closes and another that opens before the reader looks
// again are two, and both are said, though the second may get the
// address of the first: here it is put there, as the allocator may. The
// "not responding" dialog is said by the confirmation inside it.
func TestScreenReaderDialogAtTheAddressOfOneGone(t *testing.T) {
	for _, anr := range []bool{false, true} {
		c, _ := readerCore(t)
		_ = c.onLoop(func() error {
			_ = c.settingsSet(ui.SettingScreenReader, 1)
			c.Render()
			at := &anrOverlay{}
			show := func(text string) string {
				*at = anrOverlay{confirmOverlay: confirmOverlay{text: text}}
				var o overlay = &at.confirmOverlay
				if anr {
					o = at
				}
				c.pushOverlay(o)
				n := len(said(c, 0))
				c.Render()
				got := said(c, 0)[n:]
				c.popOverlay(o)
				return strings.Join(got, "|")
			}
			yes, no := (&confirmOverlay{}).labels()
			for _, text := range []string{"Delete the photo?", "Forget the network?"} {
				if got, want := show(text), tr.T("%s, %s", text, tr.T("OK: %s; Back: %s", yes, no)); got != want {
					t.Errorf("ANR %v: %q at the address of the one before said %q, want %q", anr, text, got, want)
				}
			}
			return nil
		})
	}
}

// The shortcut does what Settings chose: the magnifier (the frame zooms
// around the focus), the screen reader or colour inversion on and off.
func TestA11yShortcut(t *testing.T) {
	c := loopCore(t, t.TempDir())
	dev, _ := DeviceByID("bar-t9")
	if err := c.onLoop(func() error {
		c.booted = time.Now().Add(-bootDuration)
		c.settings.A11y.ShortcutAsked = true
		c.Key(Named(KeyA11y))
		if f := c.Frame(dev); f.Magnify != 2 {
			return fmt.Errorf("magnifier: %v", f.Magnify)
		}
		_ = c.settingsSet(ui.SettingMagnification, 3)
		if f := c.Frame(dev); f.Magnify != 3 {
			return fmt.Errorf("3×: %v", f.Magnify)
		}
		c.Key(Named(KeyA11y))
		if f := c.Frame(dev); f.Magnify != 0 {
			return fmt.Errorf("magnifier off: %v", f.Magnify)
		}
		c.Key(Named(KeyA11y))
		_ = c.settingsSet(ui.SettingA11yShortcut, 2)
		if f := c.Frame(dev); f.Magnify != 0 {
			return errors.New("another shortcut left the magnifier on")
		}
		c.Key(Named(KeyA11y))
		if !c.Frame(dev).Invert {
			return errors.New("the shortcut did not invert the colours")
		}
		c.Key(Named(KeyA11y))
		if c.Frame(dev).Invert {
			return errors.New("again did not stop it")
		}
		_ = c.settingsSet(ui.SettingA11yShortcut, 1)
		c.Key(Named(KeyA11y))
		if !c.settings.A11y.Reader {
			return errors.New("the shortcut did not turn the screen reader on")
		}
		c.Key(Named(KeyA11y))
		_ = c.settingsSet(ui.SettingA11yShortcut, 3)
		c.Key(Named(KeyA11y))
		if a := c.settings.A11y; a.Reader || a.Invert || c.a11y.magnifying {
			return fmt.Errorf("off, the shortcut did something: %+v", a)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The first time the shortcut would turn its feature on it asks, once
// (Android's accessibility shortcut dialog; owner 2026-12-05 after the
// magnifier came on by accident on 017): yes turns it on, no or Esc turns
// the shortcut off, and either is kept; a shortcut chosen in Settings
// counts as the answer and undoes a no; turning a feature off never asks.
// Before, the first shortcut zoomed at once.
func TestA11yShortcutAsksTheFirstTime(t *testing.T) {
	c := loopCore(t, t.TempDir())
	dev, _ := DeviceByID("bar-t9")
	question := func(feature string) (*confirmOverlay, error) {
		d, ok := overlayOf[*confirmOverlay](c)
		if !ok || d.text != tr.T("Turn on %s with the accessibility shortcut? Both volume keys held for 3 seconds turn it on and off from now on; Settings › Accessibility › Accessibility shortcut changes it.", tr.T(feature)) {
			return nil, fmt.Errorf("no question about %s: %+v", feature, c.overlays)
		}
		return d, nil
	}
	if err := c.onLoop(func() error {
		c.booted = time.Now().Add(-bootDuration)
		c.Key(Named(KeyA11y))
		if f := c.Frame(dev); f.Magnify != 0 {
			return fmt.Errorf("the first shortcut zoomed at once: magnify %v", f.Magnify)
		}
		d, err := question("magnification")
		if err != nil {
			return err
		}
		c.Key(Named(KeyA11y))
		if n := len(c.overlays); n != 1 {
			return fmt.Errorf("held again under the question: %d overlays", n)
		}
		c.overlayShown[d] = time.Now().Add(-overlayArmDelay)
		c.Key(Named(KeyEnter))
		if f := c.Frame(dev); f.Magnify != 2 || len(c.overlays) != 0 || !c.settings.A11y.ShortcutAsked {
			return fmt.Errorf("yes: magnify %v, overlays %d, asked %v", f.Magnify, len(c.overlays), c.settings.A11y.ShortcutAsked)
		}
		c.Key(Named(KeyA11y))
		if f := c.Frame(dev); f.Magnify != 0 || len(c.overlays) != 0 {
			return fmt.Errorf("off asks nothing: magnify %v, overlays %d", f.Magnify, len(c.overlays))
		}
		for _, set := range [][2]any{{ui.SettingA11yShortcut, 1}, {ui.SettingShortcutAsked, 0}} {
			if err := c.settingsSet(set[0].(string), float64(set[1].(int))); err != nil {
				return err
			}
		}
		c.Key(Named(KeyA11y))
		if _, err := question("the screen reader"); err != nil {
			return err
		}
		c.Key(Named(KeyEsc))
		if a := c.settings.A11y; a.Reader || a.Shortcut != ui.ShortcutOff || !a.ShortcutAsked || c.toast == nil ||
			c.toast.body != tr.T("The accessibility shortcut is off: Settings › Accessibility › Accessibility shortcut turns it on again") {
			return fmt.Errorf("no: %+v, toast %+v", a, c.toast)
		}
		c.Key(Named(KeyA11y))
		if a := c.settings.A11y; a.Reader || len(c.overlays) != 0 {
			return fmt.Errorf("after no, the shortcut did something: %+v, overlays %d", a, len(c.overlays))
		}
		if err := c.settingsSet(ui.SettingA11yShortcut, 2); err != nil {
			return err
		}
		c.Key(Named(KeyA11y))
		if !c.Frame(dev).Invert || len(c.overlays) != 0 {
			return fmt.Errorf("chosen in Settings: invert %v, overlays %d", c.Frame(dev).Invert, len(c.overlays))
		}
		if err := c.settingsSet(ui.SettingShortcutAsked, 0); err != nil {
			return err
		}
		c.Key(Named(KeyA11y))
		if c.Frame(dev).Invert || len(c.overlays) != 0 {
			return fmt.Errorf("turning it off asked: invert %v, overlays %d", c.Frame(dev).Invert, len(c.overlays))
		}
		c.Key(Named(KeyA11y))
		if d, err = question("colour inversion"); err != nil {
			return err
		}
		c.overlayShown[d] = time.Now().Add(-overlayArmDelay)
		c.Key(Named(KeyEnter))
		if !c.Frame(dev).Invert {
			return errors.New("yes left the colours as they were")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// Settings shows a switch changed before the Shell has the setting
// (d105-product: colour correction off on the page, the frame still
// deuteranomaly): frame-a11y waits for the frame as the other steps wait.
func TestFrameA11yWaitsForTheSetting(t *testing.T) {
	c := snapCore(t)
	r := &Runner{C: c, Out: &strings.Builder{}}
	c.settings.A11y.Correction = "deuteranomaly"
	time.AfterFunc(300*time.Millisecond, func() { c.Post(func() { c.settings.A11y.Correction = "" }) })
	if err := r.step("frame-a11y", "daltonize -"); err != nil {
		t.Fatal(err)
	}
	if err := r.step("frame-a11y", `daltonize "deuteranomaly" 200`); err == nil {
		t.Fatal("frame-a11y passed for a correction the frame no longer has")
	}
	if err := r.step("frame-a11y", "magnify 2 100"); err == nil || !strings.Contains(err.Error(), "want 2") {
		t.Fatalf("magnify 2 with a wait: %v", err)
	}
}

// Large text and the animations go into every frame beside the looks, and
// a case that changed them waits for them the same way before the next
// case's appstop ends Settings (r112's pixel run: the Shell kept reduced
// motion, and the photo viewer's drag became the Shell's own swipe).
func TestFrameA11ySeesZoomAndMotion(t *testing.T) {
	c := snapCore(t)
	r := &Runner{C: c, Out: &strings.Builder{}}
	c.settings.Motion, c.settings.LargeText = ui.MotionReduced, true
	for _, arg := range []string{`motion "reduced"`, "zoom 1.2"} {
		if err := r.step("frame-a11y", arg); err != nil {
			t.Fatal(err)
		}
	}
	time.AfterFunc(300*time.Millisecond, func() { c.Post(func() { c.settings.Motion, c.settings.LargeText = "", false }) })
	for _, arg := range []string{"motion -", "zoom -"} {
		if err := r.step("frame-a11y", arg); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.step("frame-a11y", `motion "reduced" 200`); err == nil {
		t.Fatal("frame-a11y passed for animations the frame no longer has")
	}
}

// Large text has two steps, as Settings sends them (0 off, 1 large, 2
// larger): the frame's zoom and the width touches are said in follow each,
// a value of no step is refused, and the step is kept over a restart. The
// settings of a Shell before the second step (large_text alone) read as
// the first.
func TestLargeTextSteps(t *testing.T) {
	c := localeCore(t)
	_ = os.MkdirAll(filepath.Join(c.cfg.StateDir, "shell"), 0o700)
	c.screenDev = Device{Width: 480, Height: 640, Scale: 2}
	zoom := func() float64 {
		var f Frame
		c.lookFrame(&f)
		return f.Zoom
	}
	for _, s := range []struct{ v, zoom, width float64 }{{2, 1.4, 480 / 2.8}, {1, 1.2, 200}, {0, 0, 240}, {2, 1.4, 480 / 2.8}} {
		if err := c.settingsSet(ui.SettingLargeText, s.v); err != nil {
			t.Fatal(err)
		}
		if z, w := zoom(), c.touchWidth(); z != s.zoom || math.Abs(w-s.width) > 1e-9 {
			t.Errorf("large_text %v: zoom %v, touches %v px wide; want %v, %v", s.v, z, w, s.zoom, s.width)
		}
	}
	for _, v := range []float64{3, -1, 0.5} {
		if err := c.settingsSet(ui.SettingLargeText, v); err == nil {
			t.Errorf("large_text %v taken", v)
		}
	}
	if !c.settingsW.flush(raceScale * time.Minute) {
		t.Fatal("the settings still being written")
	}
	c.loadSettings()
	if z := zoom(); z != 1.4 {
		t.Fatalf("after a restart: zoom %v", z)
	}
	if err := os.WriteFile(c.settingsPath(), []byte(`{"large_text": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c.loadSettings()
	if z := zoom(); z != 1.2 {
		t.Fatalf("an older Shell's large text: zoom %v", z)
	}
}

// a11y-setting waits for the Shell's own setting: a string without its
// quotes, a number as JSON has it, - for one the JSON leaves out.
func TestA11ySettingStep(t *testing.T) {
	c := snapCore(t)
	r := &Runner{C: c, Out: &strings.Builder{}}
	for _, arg := range []string{"key_feedback -", "sticky_keys -", "key_repeat_delay 250", "magnification 2 100"} {
		if err := r.step("a11y-setting", arg); err != nil {
			t.Fatalf("%s: %v", arg, err)
		}
	}
	both := float64(slices.Index(ui.KeyFeedbacks, ui.FeedbackBoth))
	time.AfterFunc(300*time.Millisecond, func() { c.Post(func() { _ = c.settingsSet(ui.SettingKeyFeedback, both) }) })
	if err := r.step("a11y-setting", "key_feedback both"); err != nil {
		t.Fatal(err)
	}
	if err := r.step("a11y-setting", "key_feedback - 200"); err == nil || !strings.Contains(err.Error(), "key_feedback is both, want -") {
		t.Fatalf("key_feedback - once it is both: %v", err)
	}
	for _, bad := range []string{"key_feedback", "key_feedback both soon", "key_feedback both 100 more"} {
		if err := r.step("a11y-setting", bad); err == nil || !strings.HasPrefix(err.Error(), "usage: a11y-setting") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// keyFeedbackLines are the selftest's lines from Settings › Accessibility
// showing the key feedback chosen to the vibration of the key after it.
func keyFeedbackLines(t *testing.T) []string {
	t.Helper()
	lines := strings.Split(SelftestScript, "\n")
	for i, l := range lines {
		if l != "vibrated" {
			continue
		}
		from := i
		for from > 0 && !strings.HasPrefix(lines[from], "wait-re ") {
			from--
		}
		start := from
		for start > 0 && !strings.HasPrefix(lines[start], "== ") {
			start--
		}
		if slices.Contains(lines[start:from], "at g.a11y") {
			return slices.Clone(lines[from : i+1])
		}
	}
	t.Fatal("no case of Settings › Accessibility vibrates")
	return nil
}

// Settings shows the key feedback a press chose before the Shell has it
// (r94-product: the key pressed once the page showed sound and vibration
// did not vibrate). The case's own lines run with the page showing the
// choice and the setting on its way to the Shell behind the key: without
// their wait for the Shell they fail, as on the phone; as the script has
// them they pass.
func TestKeyFeedbackCaseWaitsForTheShell(t *testing.T) {
	lines := keyFeedbackLines(t)
	without := slices.DeleteFunc(slices.Clone(lines), func(l string) bool { return strings.HasPrefix(l, "a11y-setting ") })
	for _, tc := range []struct {
		name  string
		lines []string
		pass  bool
	}{{"without the wait", without, false}, {"as the script has it", lines, true}} {
		t.Run(tc.name, func(t *testing.T) {
			c := snapCore(t)
			title, value, _ := strings.Cut(strings.TrimPrefix(lines[0], "wait-re "), " +")
			v := newView(ui.Screen{ID: "g.a11y", Title: "Accessibility", Body: []ui.Node{
				{Kind: ui.KindItem, ID: ui.SettingKeyFeedback, Title: title, Trailing: value},
				{Kind: ui.KindItem, ID: ui.SettingMonoAudio, Title: "Mono audio", Trailing: "Off"},
			}})
			v.focus = ui.SettingKeyFeedback
			c.booted = time.Now().Add(-bootDuration)
			c.sys.stack = append(c.sys.stack, v)
			both := float64(slices.Index(ui.KeyFeedbacks, ui.FeedbackBoth))
			c.Post(func() { _ = c.settingsSet(ui.SettingKeyFeedback, both) })
			r := &Runner{C: c, Out: &strings.Builder{}}
			var failed string
			var err error
			for _, l := range tc.lines {
				cmd, arg, _ := strings.Cut(l, " ")
				if err = r.step(cmd, arg); err != nil {
					failed = l
					break
				}
			}
			switch {
			case tc.pass && err != nil:
				t.Fatalf("%q: %v", failed, err)
			case !tc.pass && (err == nil || failed != "vibrated" || err.Error() != "no vibration"):
				t.Fatalf("%q: %v, want the vibration missed", failed, err)
			case c.settings.A11y.KeyFeedback != ui.FeedbackBoth || c.Vibrations() != map[bool]int{true: 1, false: 0}[tc.pass]:
				t.Fatalf("key feedback %q, %d vibrations", c.settings.A11y.KeyFeedback, c.Vibrations())
			}
		})
	}
}

// A key pressed clicks, vibrates or both; a key held for an app and
// replayed does not again, nor does one in silent mode click.
func TestKeyFeedback(t *testing.T) {
	c := loopCore(t, t.TempDir())
	if err := c.onLoop(func() error {
		c.booted = time.Now().Add(-bootDuration)
		c.Press(Named(KeyDown))
		if c.a11y.clicks != 0 || c.vibrations != 0 {
			return errors.New("feedback by default")
		}
		_ = c.settingsSet(ui.SettingKeyFeedback, 3)
		c.Press(Named(KeyDown))
		c.Press(Runes("5"))
		if c.a11y.clicks != 2 || c.vibrations != 2 {
			return fmt.Errorf("both: %d clicks, %d vibrations", c.a11y.clicks, c.vibrations)
		}
		c.Key(Named(KeyDown))
		if c.a11y.clicks != 2 || c.vibrations != 2 {
			return errors.New("a replayed key gave feedback")
		}
		c.Press(Named(KeyFnOnce))
		if c.a11y.clicks != 2 {
			return errors.New("Fn's state is not a key press")
		}
		c.settings.Silent = true
		c.Press(Named(KeyDown))
		if c.a11y.clicks != 2 || c.vibrations != 3 {
			return fmt.Errorf("silent mode: %d clicks, %d vibrations", c.a11y.clicks, c.vibrations)
		}
		_ = c.settingsSet(ui.SettingKeyFeedback, 1)
		c.settings.Silent = false
		c.Press(Named(KeyDown))
		if c.a11y.clicks != 3 || c.vibrations != 3 {
			return fmt.Errorf("sound: %d clicks, %d vibrations", c.a11y.clicks, c.vibrations)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A renderer that reads the keys gets their timing at start and again on
// each change; one that does not is not sent it.
func TestRendererKeySettings(t *testing.T) {
	c := loopCore(t, t.TempDir())
	dir := t.TempDir()
	got := filepath.Join(dir, "got.jsonl")
	renderer := func(features string) string {
		p := filepath.Join(dir, "renderer-"+features)
		script := "#!/bin/sh\nread hello\necho '{\"t\":\"ready\",\"proto\":\"phone.frame/1\",\"renderer\":{\"name\":\"x\"},\"features\":[" + features + "]}'\ncat >> " + got + "\n"
		if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	dev, _ := DeviceByID("bar-t9")
	keys := func(n int) []map[string]any {
		t.Helper()
		var out []map[string]any
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			out = nil
			raw, _ := os.ReadFile(got)
			for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				var m map[string]any
				if json.Unmarshal([]byte(l), &m) == nil && m["t"] == "keys" {
					out = append(out, m)
				}
			}
			if len(out) >= n {
				break
			}
		}
		return out
	}
	snaps, reads := renderer(`"snap"`), renderer(`"keys"`)
	err := c.onLoop(func() error {
		g, err := StartGUI(c, snaps, dev)
		if err != nil {
			return err
		}
		g.Close()
		_, err = StartGUI(c, reads, dev)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.onLoop(func() error { c.gui.Close(); return nil }) })
	if k := keys(1); len(k) != 1 || k[0]["repeat_delay"] != float64(250) || k[0]["repeat_rate"] != float64(30) || k[0]["long_press"] != float64(600) || k[0]["slow"] != float64(0) || k[0]["sticky"] != false || k[0]["power_long"] != float64(600) {
		t.Fatalf("at start: %v", k)
	}
	_ = c.onLoop(func() error { return c.settingsSet(ui.SettingSlowKeys, 300) })
	if k := keys(2); len(k) != 2 || k[1]["slow"] != float64(300) {
		t.Fatalf("on change: %v", k)
	}
	// The power key's long press follows the long press, not below 500 ms.
	_ = c.onLoop(func() error { return c.settingsSet(ui.SettingLongPress, 400) })
	if k := keys(3); len(k) != 3 || k[2]["long_press"] != float64(400) || k[2]["power_long"] != float64(500) {
		t.Fatalf("a short long press: %v", k)
	}
}
