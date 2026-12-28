package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

var sixThemes = []string{"Dark", "Light", "Retro green", "Amber", "True black", "Terminal"}

// rowsOf is a page's rows by ID. No two rows share a title: the palette's
// Go to finds a row by its title (the selftest's theme cases).
func rowsOf(t *testing.T, s ui.Screen) map[string]ui.Node {
	t.Helper()
	rows, titles := map[string]ui.Node{}, map[string]bool{}
	for _, n := range s.Body {
		if n.Kind != ui.KindItem {
			continue
		}
		rows[n.ID] = n
		if titles[n.Title] {
			t.Errorf("%s: two rows titled %q", s.ID, n.Title)
		}
		titles[n.Title] = true
	}
	return rows
}

// textsOf are a page's lines of text.
func textsOf(s ui.Screen) []string {
	var out []string
	for _, n := range s.Body {
		if n.Kind == ui.KindText {
			out = append(out, n.Text)
		}
	}
	return out
}

// forgetFocus leaves the focus the pages of Appearance were told as a
// test found it.
func forgetFocus(t *testing.T) {
	was := appearanceFocus
	t.Cleanup(func() { appearanceFocus = was })
	appearanceFocus.screen, appearanceFocus.node = "", ""
}

// The Appearance page: the preview on top and what it shows, the themes
// the system names with the one in use current and focused, then the
// accent, the effects (their level on the right), large text and the
// standby screen's and icons' styles; no presets, and the effects and
// the styles on pages of their own. The page tells the app where its
// focus is.
func TestAppearancePage(t *testing.T) {
	i18ntest.SetLang(t, "en")
	forgetFocus(t)
	var p app
	p.s.Themes, p.s.ThemeIndex = sixThemes, 4
	p.s.Settings.Accent, p.s.Settings.ClockStyle = "pink", "analog"
	s := p.themeScreen()
	if !s.ViewFocus || s.Focus != "theme:4" {
		t.Errorf("view focus %v, focus %q", s.ViewFocus, s.Focus)
	}
	if len(s.Body) < 2 || s.Body[0].Kind != ui.KindCanvas || s.Body[0].Canvas == nil || s.Body[1].Text != "This is how it looks now" {
		t.Fatalf("the top of the page: %+v", s.Body[:min(2, len(s.Body))])
	}
	rows := rowsOf(t, s)
	for i, name := range sixThemes {
		n := rows[fmt.Sprint("theme:", i)]
		if n.Title != name || (n.Badge != "") != (i == 4) {
			t.Errorf("theme %d: %q, badge %q", i, n.Title, n.Badge)
		}
	}
	if n := rows[ui.SettingAccent]; n.Trailing != "Pink" {
		t.Errorf("accent: %q", n.Trailing)
	}
	if n := rows[effectsPage]; n.Trailing != "No effects" || !hasAction(n, ui.ActionOpen) {
		t.Errorf("effects: %q", n.Trailing)
	}
	if n := rows[ui.SettingLargeText]; n.Trailing != "Off" {
		t.Errorf("large text: %q", n.Trailing)
	}
	if n := rows[stylesPage]; !strings.Contains(n.Subtitle, "Dial") || !hasAction(n, ui.ActionOpen) {
		t.Errorf("styles: %q", n.Subtitle)
	}
	for _, n := range s.Body {
		if strings.HasPrefix(n.ID, "preset:") || slices.Contains([]string{ui.SettingMotion, ui.SettingTransition, ui.SettingBlur, ui.SettingParallax,
			ui.SettingIconStyle, ui.SettingClockStyle, ui.SettingWallpaperStyle}, n.ID) {
			t.Errorf("row %q on the Appearance page", n.ID)
		}
	}
}

// Appearance › Effects: the preview, the three levels with the one the
// settings are at current and focused, or none of them and a line saying
// the effects are as the user set them; then each effect, which says
// what it takes while it is on.
func TestEffectsPage(t *testing.T) {
	i18ntest.SetLang(t, "en")
	forgetFocus(t)
	var p app
	p.s.Themes = sixThemes
	s := p.effectsScreen()
	rows := rowsOf(t, s)
	if !s.ViewFocus || s.Focus != "effects:0" || s.Body[0].Kind != ui.KindCanvas || rows["effects:0"].Badge == "" || rows["effects:1"].Badge != "" {
		t.Errorf("no effects: view focus %v, focus %q, badges %q %q", s.ViewFocus, s.Focus, rows["effects:0"].Badge, rows["effects:1"].Badge)
	}
	if a, b := rows["effects:1"].Subtitle, rows["effects:2"].Subtitle; !strings.Contains(a, "0.8 mAh") || !strings.Contains(b, "2.8 mAh") {
		t.Errorf("what the levels take: %q, %q", a, b)
	}
	for _, id := range []string{ui.SettingMotion, ui.SettingTransition, ui.SettingBlur, ui.SettingParallax} {
		if _, ok := rows[id]; !ok {
			t.Errorf("no row %q", id)
		}
	}
	if slices.Contains(textsOf(s), "Custom: the effects below as you set them") {
		t.Error("custom at a level")
	}
	p.s.Settings.Blur, p.s.Settings.Transition = true, "zoom"
	s = p.effectsScreen()
	rows = rowsOf(t, s)
	if s.Focus != "" || rows["effects:0"].Badge != "" || rows["effects:1"].Badge != "" || !slices.Contains(textsOf(s), "Custom: the effects below as you set them") {
		t.Errorf("custom: focus %q, %q", s.Focus, textsOf(s))
	}
	if b, z := rows[ui.SettingBlur], rows[ui.SettingTransition]; !strings.Contains(b.Subtitle, "0.1 mAh") || !strings.Contains(z.Subtitle, "0.4 mAh") || z.Trailing != "Zoom" {
		t.Errorf("costs while on: blur %q, transition %q (%q)", b.Subtitle, z.Subtitle, z.Trailing)
	}
	if sub := rows[ui.SettingParallax].Subtitle; strings.Contains(sub, "mAh") {
		t.Errorf("parallax off: %q", sub)
	}
	if n := rowsOf(t, p.themeScreen())[effectsPage]; n.Trailing != "Custom" {
		t.Errorf("custom on the Appearance page: %q", n.Trailing)
	}
	st := &p.s.Settings
	st.Motion, st.Transition, st.WallpaperStyle, st.Blur, st.Parallax = ui.EffectsAt(2, st.Motion, st.WallpaperStyle)
	if s := p.effectsScreen(); s.Focus != "effects:2" || rowsOf(t, s)["effects:2"].Badge == "" || rowsOf(t, p.themeScreen())[effectsPage].Trailing != "All effects" {
		t.Errorf("all effects: focus %q", s.Focus)
	}
}

// Appearance › Standby screen and icons: the preview, the wallpaper's and
// the clock's styles, the icons'.
func TestStylesPage(t *testing.T) {
	i18ntest.SetLang(t, "en")
	var p app
	p.s.Settings.WallpaperStyle, p.s.Settings.WallpaperIdle = ui.AnimatedWallpaper, "/data/photo.jpg"
	s := p.stylesScreen()
	rows := rowsOf(t, s)
	if s.Body[0].Kind != ui.KindCanvas {
		t.Errorf("no preview on top: %+v", s.Body[0])
	}
	if w := rows[ui.SettingWallpaperStyle]; w.Trailing != "Animated" || !strings.Contains(w.Subtitle, "17 mAh") {
		t.Errorf("wallpaper: %q, %q", w.Trailing, w.Subtitle)
	}
	if c, i := rows[ui.SettingClockStyle], rows[ui.SettingIconStyle]; c.Trailing != "Large digits" || i.Trailing != "Square tiles" {
		t.Errorf("clock %q, icons %q", c.Trailing, i.Trailing)
	}
}

// A phone that had a preset (until 2026-12-23 Appearance had three, and
// choosing one changed the theme): the settings it left are each kept as
// they were (the system never stored the preset), so its pages show
// classic's as no effects on the theme in use, minimal's as true black,
// its styles and no effects, vivid's as all effects; settings.get from a
// system that still sends the preset is read the same.
func TestAppearanceOldPresets(t *testing.T) {
	i18ntest.SetLang(t, "en")
	forgetFocus(t)
	for _, c := range []struct {
		name, get        string
		theme, effects   string
		accent, contains string
	}{
		{"classic", `{"themes":["Dark","Light","Retro green","Amber","True black","Terminal"],"theme_index":0,"appearance_preset":0,"settings":{}}`,
			"theme:0", "No effects", "The theme's own", "Large digits · Photo or gradient · Square tiles"},
		{"minimal", `{"themes":["Dark","Light","Retro green","Amber","True black","Terminal"],"theme_index":4,"appearance_preset":1,
			"settings":{"icon_style":"tinted","clock_style":"minimal","wallpaper_style":"solid"}}`,
			"theme:4", "No effects", "The theme's own", "The time alone · One colour · Tinted, no tile"},
		{"vivid", `{"themes":["Dark","Light","Retro green","Amber","True black","Terminal"],"theme_index":1,"appearance_preset":2,
			"settings":{"accent":"purple","icon_style":"round","clock_style":"flip","wallpaper_style":"animated","motion":"springy","blur":true,"parallax":true}}`,
			"theme:1", "All effects", "Purple", "Flip cards · Animated · Round"},
	} {
		var p app
		if err := json.Unmarshal([]byte(c.get), &p.s); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		s := p.themeScreen()
		rows := rowsOf(t, s)
		if s.Focus != c.theme || rows[c.theme].Badge == "" || rows[effectsPage].Trailing != c.effects || rows[ui.SettingAccent].Trailing != c.accent || rows[stylesPage].Subtitle != c.contains {
			t.Errorf("%s: focus %q, effects %q, accent %q, styles %q", c.name, s.Focus, rows[effectsPage].Trailing, rows[ui.SettingAccent].Trailing, rows[stylesPage].Subtitle)
		}
	}
}

// The Display page's row opening the Appearance page reads as the page is
// titled, names the accent among what else is there and shows the theme
// on its right, in every language; its ID stays theme (settings.set's key,
// the palette's deep link).
func TestAppearanceRow(t *testing.T) {
	forgetFocus(t)
	var p app
	p.s.Themes, p.s.ThemeIndex = sixThemes, 4
	for _, lang := range []string{"en", "zh-Hans", "zh-Hant", "es"} {
		i18ntest.SetLang(t, lang)
		s, _ := p.groupScreen(groupOf(ui.SettingTheme))
		i := slices.IndexFunc(s.Body, func(n ui.Node) bool { return n.ID == ui.SettingTheme })
		if i < 0 {
			t.Fatalf("%s: no row %q on %q", lang, ui.SettingTheme, s.ID)
		}
		n, page := s.Body[i], p.themeScreen()
		accent := slices.IndexFunc(page.Body, func(r ui.Node) bool { return r.ID == ui.SettingAccent })
		if open := n.PrimaryAction(); n.Title != page.Title || n.Trailing != "True black" || !strings.Contains(n.Subtitle, page.Body[accent].Title) || open == nil || open.ID != ui.ActionOpen {
			t.Errorf("%s: %q, %q, %q (page %q)", lang, n.Title, n.Subtitle, n.Trailing, page.Title)
		}
	}
}

// A press keeps its choice at once and sets it; turning on an effect with
// a cost says what it takes, an effects level what its effects take
// together; a level sets the effects and leaves the theme; a theme is
// chosen by its row; large text steps on the Appearance page as on the
// Display page.
func TestAppearanceActions(t *testing.T) {
	forgetFocus(t)
	others := make(chan ui.Msg, 256)
	p, shell, reqs := fakeShellWith(t, others)
	toasts := make(chan string, 16)
	go func() {
		for m := range others {
			if m.T == ui.MsgToast {
				toasts <- m.Text
			}
		}
	}()
	p.a.Post(func() { p.s.Themes, p.s.ThemeIndex = sixThemes, 3 })
	for _, c := range []struct {
		screen, node, action, key string
		v                         float64
		toast                     string
	}{
		{effectsPage, ui.SettingBlur, "toggle", ui.SettingBlur, 1, "0.1 mAh"},
		{effectsPage, ui.SettingBlur, "toggle", ui.SettingBlur, 0, ""},
		{effectsPage, ui.SettingTransition, "next", ui.SettingTransition, 1, "0.8 mAh"},
		{effectsPage, ui.SettingTransition, "prev", ui.SettingTransition, 0, ""},
		{effectsPage, ui.SettingTransition, "prev", ui.SettingTransition, 3, "0.6 mAh"},
		{stylesPage, ui.SettingWallpaperStyle, "prev", ui.SettingWallpaperStyle, 2, "17 mAh"},
		{ui.SettingTheme, ui.SettingAccent, "next", ui.SettingAccent, 1, ""},
		{effectsPage, ui.SettingMotion, "prev", ui.SettingMotion, 3, "0.5 mAh"},
		{effectsPage, "effects:2", "choose", ui.SettingEffects, 2, "2.8 mAh"},
		{effectsPage, "effects:1", "choose", ui.SettingEffects, 1, "0.8 mAh"},
		{effectsPage, "effects:0", "choose", ui.SettingEffects, 0, ""},
		{ui.SettingTheme, ui.SettingLargeText, "next", ui.SettingLargeText, 1, ""},
		{ui.SettingTheme, "theme:5", "choose", ui.SettingTheme, 5, ""},
	} {
		p.a.Post(func() { p.action(sdk.ActionEvent{Screen: c.screen, Node: c.node, Action: c.action}) })
		select {
		case m := <-reqs:
			var args ui.SettingArgs
			if err := json.Unmarshal(m.Args, &args); err != nil || m.Cap != ui.CapSettingsSet || args.Key != c.key || args.Value != c.v {
				t.Fatalf("%s %s: %s %s", c.node, c.action, m.Cap, m.Args)
			}
			// The system answers with the state the press kept.
			kept := make(chan []byte)
			p.a.Post(func() {
				raw, _ := json.Marshal(p.s)
				kept <- raw
			})
			if err := shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: <-kept}); err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s %s: nothing set", c.node, c.action)
		}
		select {
		case got := <-toasts:
			if c.toast == "" || !strings.Contains(got, c.toast) {
				t.Errorf("%s %s: toast %q, want one with %q", c.node, c.action, got, c.toast)
			}
		case <-time.After(200 * time.Millisecond):
			if c.toast != "" {
				t.Errorf("%s %s: no toast, want one with %q", c.node, c.action, c.toast)
			}
		}
		if c.key != ui.SettingEffects {
			continue
		}
		state := make(chan string)
		p.a.Post(func() {
			st := p.s.Settings
			state <- fmt.Sprintf("%d %d %s %s %s %v %v", p.effectsLevel(), p.s.ThemeIndex, st.Accent, st.Motion, st.WallpaperStyle, st.Blur, st.Parallax)
		})
		want := map[float64]string{2: "2 3 blue springy animated true true", 1: "1 3 blue springy  true true", 0: "0 3 blue   false false"}[c.v]
		if got := <-state; got != want {
			t.Errorf("effects %v: %q, want %q", c.v, got, want)
		}
	}
}

// The preview draws what the focus is on as the system says it moves: a
// theme or an effects level not in use, named under it; once the page is
// gone back from, the next one opens on what is in use.
func TestAppearancePreviewFollowsTheFocus(t *testing.T) {
	forgetFocus(t)
	others := make(chan ui.Msg, 256)
	p, _, _ := fakeShellWith(t, others)
	p.a.Post(func() {
		p.s.Themes, p.s.ThemeIndex = sixThemes, 0
		p.a.Push(p.themeScreen())
		p.appearanceViewed(sdk.ViewEvent{Screen: ui.SettingTheme, Focus: "theme:1"})
	})
	deadline := time.After(2 * time.Second)
	for got := false; !got; {
		select {
		case m := <-others:
			if m.T == ui.MsgUpdate && m.Screen != nil && m.Screen.ID == ui.SettingTheme {
				if texts := textsOf(*m.Screen); len(texts) == 0 || texts[0] != "How “Light” looks: OK uses it" {
					t.Fatalf("the preview's caption: %q", texts)
				}
				got = true
			}
		case <-deadline:
			t.Fatal("the page was not drawn again")
		}
	}
	gone := make(chan string)
	p.a.Post(func() {
		appearancePopped(ui.SettingTheme)
		gone <- textsOf(p.themeScreen())[0]
	})
	if caption := <-gone; caption != "This is how it looks now" {
		t.Errorf("opened again: %q", caption)
	}
}

// The preview's model: the settings in use, but for the theme or the
// effects level the focus is on, named while it is not in use; another
// row, or another page's focus, changes nothing. A level previewed keeps
// the theme, reduced animations and a wallpaper that is not animated.
func TestAppearanceLook(t *testing.T) {
	i18ntest.SetLang(t, "en")
	forgetFocus(t)
	var p app
	p.s.Themes, p.s.ThemeIndex = sixThemes, 4
	st := &p.s.Settings
	st.Accent, st.Motion, st.WallpaperStyle, st.Transition = "teal", ui.MotionReduced, "solid", "zoom"
	use := look{theme: "oled", accent: "teal", motion: ui.MotionReduced, wallpaper: "solid", transition: "zoom"}
	for _, c := range []struct {
		screen, node, on string
		want             func(l look) look
		trying           string
	}{
		{ui.SettingTheme, "", ui.SettingTheme, nil, ""},
		{ui.SettingTheme, "theme:1", ui.SettingTheme, func(l look) look { l.theme = "light"; return l }, "Light"},
		{ui.SettingTheme, "theme:4", ui.SettingTheme, nil, ""},
		{ui.SettingTheme, ui.SettingAccent, ui.SettingTheme, nil, ""},
		{ui.SettingTheme, "theme:1", effectsPage, nil, ""},
		{ui.SettingTheme, "theme:9", ui.SettingTheme, nil, ""},
		{effectsPage, "effects:2", effectsPage, func(l look) look {
			l.transition, l.wallpaper, l.blur, l.parallax = "", ui.AnimatedWallpaper, true, true
			return l
		}, "All effects"},
		{effectsPage, "effects:1", effectsPage, func(l look) look { l.transition, l.blur, l.parallax = "", true, true; return l }, "Some effects"},
		{effectsPage, "effects:0", effectsPage, func(l look) look { l.transition = ""; return l }, "No effects"},
		{effectsPage, ui.SettingBlur, effectsPage, nil, ""},
	} {
		appearanceFocus.screen, appearanceFocus.node = c.screen, c.node
		want := use
		if c.want != nil {
			want = c.want(use)
		}
		if got, trying := p.look(c.on); got != want || trying != c.trying {
			t.Errorf("%s on %s, drawn on %s: %+v %q, want %+v %q", c.node, c.screen, c.on, got, trying, want, c.trying)
		}
	}
}
