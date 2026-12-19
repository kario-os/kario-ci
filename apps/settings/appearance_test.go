package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

var sixThemes = []string{"Dark", "Light", "Retro green", "Amber", "True black", "Terminal"}

// The Appearance page: the presets, the themes the system names, the
// rest of its rows; an effect with a cost says what it takes while it is
// on. No two rows share a title: the palette's Go to finds a theme by its
// title (the selftest's theme cases).
func TestAppearancePage(t *testing.T) {
	i18ntest.SetLang(t, "en")
	var p app
	p.s.Themes, p.s.ThemeIndex, p.s.AppearancePreset = sixThemes, 4, -1
	p.s.Settings.Blur, p.s.Settings.Transition = true, "zoom"
	s := p.themeScreen()
	rows := map[string]ui.Node{}
	titles := map[string]bool{}
	for _, n := range s.Body {
		if n.Kind != ui.KindItem {
			continue
		}
		rows[n.ID] = n
		if titles[n.Title] {
			t.Errorf("two rows titled %q", n.Title)
		}
		titles[n.Title] = true
	}
	for _, id := range []string{"preset:0", "preset:2", "theme:0", "theme:5", ui.SettingAccent, ui.SettingIconStyle, ui.SettingWallpaperStyle, ui.SettingClockStyle,
		ui.SettingParallax, ui.SettingMotion, ui.SettingTransition, ui.SettingBlur} {
		if _, ok := rows[id]; !ok {
			t.Errorf("no row %q", id)
		}
	}
	if rows["theme:4"].Badge == "" || rows["preset:0"].Badge != "" {
		t.Errorf("current: theme %q, preset %q", rows["theme:4"].Badge, rows["preset:0"].Badge)
	}
	if b, z := rows[ui.SettingBlur], rows[ui.SettingTransition]; !strings.Contains(b.Subtitle, "0.1 mAh") || !strings.Contains(z.Subtitle, "0.4 mAh") || z.Trailing != "Zoom" {
		t.Errorf("costs while on: blur %q, transition %q (%q)", b.Subtitle, z.Subtitle, z.Trailing)
	}
	if sub := rows[ui.SettingParallax].Subtitle; strings.Contains(sub, "mAh") {
		t.Errorf("parallax off: %q", sub)
	}
}

// The Display page's row opening the Appearance page reads as the page is
// titled, names the accent among what else is there and shows the theme
// on its right, in every language; its ID stays theme (settings.set's key,
// the palette's deep link).
func TestAppearanceRow(t *testing.T) {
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
// a cost says what it takes, the vivid preset what its effects take
// together; a theme and a preset are chosen by their rows.
func TestAppearanceActions(t *testing.T) {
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
	p.a.Post(func() { p.s.Themes = sixThemes })
	for _, c := range []struct {
		node, action, key string
		v                 float64
		toast             string
	}{
		{ui.SettingBlur, "toggle", ui.SettingBlur, 1, "0.1 mAh"},
		{ui.SettingBlur, "toggle", ui.SettingBlur, 0, ""},
		{ui.SettingTransition, "next", ui.SettingTransition, 1, "0.8 mAh"},
		{ui.SettingTransition, "prev", ui.SettingTransition, 0, ""},
		{ui.SettingTransition, "prev", ui.SettingTransition, 3, "0.6 mAh"},
		{ui.SettingWallpaperStyle, "prev", ui.SettingWallpaperStyle, 2, "17 mAh"},
		{ui.SettingAccent, "next", ui.SettingAccent, 1, ""},
		{ui.SettingMotion, "prev", ui.SettingMotion, 3, "0.5 mAh"},
		{"preset:2", "choose", ui.SettingAppearancePreset, 2, "2.8 mAh"},
		{"theme:5", "choose", ui.SettingTheme, 5, ""},
	} {
		p.a.Post(func() { p.action(sdk.ActionEvent{Screen: ui.SettingTheme, Node: c.node, Action: c.action}) })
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
	}
}
