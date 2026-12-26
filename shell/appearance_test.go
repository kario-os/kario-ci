package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// At its defaults the frame carries no appearance (each screen draws as
// before it existed); each list and switch goes into it by index, an
// index of no choice or not whole is refused and changes nothing.
func TestAppearanceSettings(t *testing.T) {
	c, _ := saverCore(t)
	if a := c.appearanceFrame(); a != nil {
		t.Fatalf("at the defaults: %+v", *a)
	}
	f := &Frame{}
	c.lookFrame(f)
	if f.Appearance != nil {
		t.Fatalf("a frame at the defaults: %+v", *f.Appearance)
	}
	for _, s := range []struct {
		key  string
		v    float64
		want FrameAppearance
	}{
		{ui.SettingAccent, 7, FrameAppearance{Accent: "pink"}},
		{ui.SettingIconStyle, 1, FrameAppearance{Icons: "round"}},
		{ui.SettingClockStyle, 2, FrameAppearance{Clock: "analog"}},
		{ui.SettingWallpaperStyle, 2, FrameAppearance{Wallpaper: ui.AnimatedWallpaper}},
		{ui.SettingTransition, 3, FrameAppearance{Transition: "flip"}},
		{ui.SettingBlur, 1, FrameAppearance{Blur: true}},
		{ui.SettingParallax, 1, FrameAppearance{Parallax: true}},
		{ui.SettingMotion, 3, FrameAppearance{Spring: true}},
	} {
		mustSet(t, c, s.key, s.v)
		if a := c.appearanceFrame(); a == nil || *a != s.want {
			t.Errorf("%s %v: %+v, want %+v", s.key, s.v, a, s.want)
		}
		bad := []float64{-1, 0.5}
		if s.key != ui.SettingBlur && s.key != ui.SettingParallax {
			bad = append(bad, 99)
		}
		for _, v := range bad {
			if err := c.settingsSet(s.key, v); err == nil {
				t.Errorf("%s %v: no error", s.key, v)
			}
		}
		if a := c.appearanceFrame(); a == nil || *a != s.want {
			t.Errorf("%s: a bad index changed it to %+v", s.key, a)
		}
		mustSet(t, c, s.key, 0)
		if a := c.appearanceFrame(); a != nil {
			t.Errorf("%s 0: %+v", s.key, *a)
		}
	}
}

// The battery saver in force leaves out of the frame what costs (springs,
// blur, parallax; the motion it reduces holds an animated wallpaper
// still) and keeps the looks that cost nothing.
func TestAppearanceUnderTheBatterySaver(t *testing.T) {
	c, _ := saverCore(t)
	for key, v := range map[string]float64{ui.SettingAccent: 2, ui.SettingWallpaperStyle: 2, ui.SettingBlur: 1, ui.SettingParallax: 1, ui.SettingMotion: 3} {
		mustSet(t, c, key, v)
	}
	mustSet(t, c, ui.SettingBatterySaver, 1)
	want := FrameAppearance{Accent: "teal", Wallpaper: ui.AnimatedWallpaper}
	if a := c.appearanceFrame(); a == nil || *a != want || c.motion() != motionReduced {
		t.Fatalf("the saver in force: %+v, motion %q; want %+v, reduced", a, c.motion(), want)
	}
	mustSet(t, c, ui.SettingBatterySaver, 0)
	if a := c.appearanceFrame(); a == nil || !a.Spring || !a.Blur || !a.Parallax || c.motion() != "" {
		t.Fatalf("the saver off: %+v, motion %q", a, c.motion())
	}
}

// levelOf is the effects level the settings are at.
func levelOf(c *Core) int {
	s := c.settings
	return ui.EffectLevel(s.Motion, s.Transition, s.WallpaperStyle, s.Blur, s.Parallax)
}

// An effects level sets the effects that cost battery and nothing else:
// the theme, the accent, the icons, the clock and large text stay as the
// user chose them, and so do animations reduced or off; a wallpaper style
// that is no effect comes back below the top level.
func TestAppearanceEffects(t *testing.T) {
	c, _ := saverCore(t)
	if l := levelOf(c); l != 0 {
		t.Fatalf("the defaults are at level %d", l)
	}
	mustSet(t, c, ui.SettingTheme, 1)
	mustSet(t, c, ui.SettingAccent, 7)
	mustSet(t, c, ui.SettingIconStyle, 2)
	mustSet(t, c, ui.SettingClockStyle, 2)
	mustSet(t, c, ui.SettingLargeText, 1)
	kept := func(when string) {
		t.Helper()
		if s := c.settings; s.Theme != "light" || s.Accent != "pink" || s.IconStyle != "tinted" || s.ClockStyle != "analog" || !s.LargeText {
			t.Errorf("%s: theme %q, accent %q, icons %q, clock %q, large text %v", when, s.Theme, s.Accent, s.IconStyle, s.ClockStyle, s.LargeText)
		}
	}
	mustSet(t, c, ui.SettingEffects, 2)
	want := FrameAppearance{Accent: "pink", Icons: "tinted", Clock: "analog", Wallpaper: ui.AnimatedWallpaper, Spring: true, Blur: true, Parallax: true}
	if a := c.appearanceFrame(); a == nil || *a != want || levelOf(c) != 2 {
		t.Fatalf("all effects: %+v, level %d; want %+v", a, levelOf(c), want)
	}
	kept("all effects")
	mustSet(t, c, ui.SettingEffects, 1)
	want.Wallpaper = ""
	if a := c.appearanceFrame(); a == nil || *a != want || levelOf(c) != 1 {
		t.Errorf("some effects: %+v, level %d; want %+v", a, levelOf(c), want)
	}
	mustSet(t, c, ui.SettingWallpaperStyle, 1)
	mustSet(t, c, ui.SettingTransition, 1)
	if l := levelOf(c); l != -1 {
		t.Errorf("some effects with fading pages: level %d, want a mix of one's own", l)
	}
	mustSet(t, c, ui.SettingMotion, 2)
	mustSet(t, c, ui.SettingEffects, 0)
	want = FrameAppearance{Accent: "pink", Icons: "tinted", Clock: "analog", Wallpaper: "solid"}
	if a := c.appearanceFrame(); a == nil || *a != want || c.settings.Motion != ui.MotionOff || levelOf(c) != 0 {
		t.Errorf("no effects with no animations: %+v, motion %q, level %d; want %+v", a, c.settings.Motion, levelOf(c), want)
	}
	mustSet(t, c, ui.SettingEffects, 2)
	if s := c.settings; s.Motion != ui.MotionOff || s.WallpaperStyle != ui.AnimatedWallpaper || levelOf(c) != 2 {
		t.Errorf("all effects with no animations: motion %q, wallpaper %q, level %d", s.Motion, s.WallpaperStyle, levelOf(c))
	}
	kept("each level")
	for _, v := range []float64{3, -1, 0.5} {
		if err := c.settingsSet(ui.SettingEffects, v); err == nil || levelOf(c) != 2 {
			t.Errorf("level %v: error %v, level %d", v, err, levelOf(c))
		}
	}
}

// A phone that chose a preset before there were effects levels has what
// the preset set, each kept on its own: it looks the same after the update,
// at the effects level of the preset's effects. Presets were never kept
// themselves, so there is nothing to move.
func TestAppearanceOldPresets(t *testing.T) {
	for _, p := range []struct {
		name, saved string
		theme       string
		want        *FrameAppearance
		level       int
	}{
		{"classic", `{}`, "", nil, 0},
		{"minimal", `{"theme":"oled","icon_style":"tinted","clock_style":"minimal","wallpaper_style":"solid"}`, "oled",
			&FrameAppearance{Icons: "tinted", Clock: "minimal", Wallpaper: "solid"}, 0},
		{"vivid", `{"accent":"purple","icon_style":"round","clock_style":"flip","wallpaper_style":"animated","motion":"springy","blur":true,"parallax":true}`, "",
			&FrameAppearance{Accent: "purple", Icons: "round", Clock: "flip", Wallpaper: ui.AnimatedWallpaper, Spring: true, Blur: true, Parallax: true}, 2},
		{"vivid, reduced", `{"accent":"purple","icon_style":"round","clock_style":"flip","wallpaper_style":"animated","motion":"reduced","blur":true,"parallax":true}`, "",
			&FrameAppearance{Accent: "purple", Icons: "round", Clock: "flip", Wallpaper: ui.AnimatedWallpaper, Blur: true, Parallax: true}, 2},
	} {
		c, _ := saverCore(t)
		if !c.settingsW.flush(raceScale * time.Minute) {
			t.Fatal("the settings still being written")
		}
		path := c.settingsPath()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(p.saved), 0o600); err != nil {
			t.Fatal(err)
		}
		c.loadSettings()
		a := c.appearanceFrame()
		if c.settings.Theme != p.theme || (a == nil) != (p.want == nil) || a != nil && *a != *p.want || levelOf(c) != p.level {
			t.Errorf("%s: theme %q, %+v, level %d; want %q, %+v, level %d", p.name, c.settings.Theme, a, levelOf(c), p.theme, p.want, p.level)
		}
	}
}

// The Shell's themes are ui.Themes, in their order: settings.set theme
// takes the index, and Settings draws its preview by the ID.
func TestThemesAreUIs(t *testing.T) {
	if len(themes) != len(ui.Themes) {
		t.Fatalf("%d themes, ui.Themes has %d", len(themes), len(ui.Themes))
	}
	for i, th := range themes {
		if th.ID != ui.Themes[i] {
			t.Errorf("theme %d is %q, ui.Themes says %q", i, th.ID, ui.Themes[i])
		}
	}
}

// The appearance is kept with the settings: a Shell started again has it,
// and the six themes are settings.get's.
func TestAppearanceKept(t *testing.T) {
	c, _ := saverCore(t)
	mustSet(t, c, ui.SettingTheme, 5)
	mustSet(t, c, ui.SettingClockStyle, 1)
	mustSet(t, c, ui.SettingBlur, 1)
	raw, err := os.ReadFile(c.settingsPath())
	if err != nil {
		t.Fatal(err)
	}
	var kept sysSettings
	if err := json.Unmarshal(raw, &kept); err != nil || kept.Theme != "terminal" || kept.ClockStyle != "flip" || !kept.Blur {
		t.Fatalf("kept: theme %q, clock %q, blur %v (%v)", kept.Theme, kept.ClockStyle, kept.Blur, err)
	}
	g := c.settingsGet()
	if names := g["themes"].([]string); len(names) != 6 || g["theme_index"] != 5 {
		t.Errorf("themes %v, index %v", names, g["theme_index"])
	}
}
