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
		want := []string{tr.T("Screen reader on"), line("Display", "Bold text", tr.T("switch"), tr.T("on"), tr.T("item %d of %d", 1, 4))}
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
		if got := said(c, 0)[n:]; len(got) != 1 || got[0] != line("Display", "PIN", tr.T("edit box"), tr.T("%d characters entered", 3), tr.T("item %d of %d", 3, 4)) {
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
	t.Cleanup(func() { i18n.SetLang(i18n.DefaultLang) })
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
