package shell

import (
	"encoding/json"
	"os"
	"testing"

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

// A preset sets the theme, the animations and the whole page at once and
// is the one settings.get names while nothing differs; it leaves the
// animations reduced or off as they are. Classic is every default.
func TestAppearancePresets(t *testing.T) {
	c, _ := saverCore(t)
	if p := c.settingsGet()[ui.SettingAppearancePreset]; p != 0 {
		t.Fatalf("the defaults are classic: %v", p)
	}
	mustSet(t, c, ui.SettingAppearancePreset, 2)
	want := FrameAppearance{Accent: "purple", Icons: "round", Clock: "flip", Wallpaper: ui.AnimatedWallpaper, Spring: true, Blur: true, Parallax: true}
	if a := c.appearanceFrame(); a == nil || *a != want || c.settings.Theme != "" || c.appearancePreset() != 2 {
		t.Fatalf("vivid: %+v, theme %q, preset %d", a, c.settings.Theme, c.appearancePreset())
	}
	mustSet(t, c, ui.SettingAccent, 1)
	if p := c.appearancePreset(); p != -1 {
		t.Errorf("vivid in another colour is no preset: %d", p)
	}
	mustSet(t, c, ui.SettingAppearancePreset, 1)
	if s := c.settings; s.Theme != "oled" || s.Motion != "" || s.Transition != "" || s.ClockStyle != "minimal" || c.appearancePreset() != 1 {
		t.Errorf("minimal: theme %q, motion %q, transition %q, clock %q, preset %d", s.Theme, s.Motion, s.Transition, s.ClockStyle, c.appearancePreset())
	}
	mustSet(t, c, ui.SettingMotion, 1)
	mustSet(t, c, ui.SettingAppearancePreset, 2)
	if a := c.appearanceFrame(); c.settings.Motion != ui.MotionReduced || a == nil || a.Spring || c.appearancePreset() != 2 {
		t.Errorf("vivid over reduced motion: motion %q, %+v, preset %d", c.settings.Motion, a, c.appearancePreset())
	}
	mustSet(t, c, ui.SettingMotion, 0)
	mustSet(t, c, ui.SettingAppearancePreset, 0)
	if a := c.appearanceFrame(); a != nil || c.settings.Theme != "" || c.appearancePreset() != 0 {
		t.Errorf("classic: %+v, theme %q", a, c.settings.Theme)
	}
	if err := c.settingsSet(ui.SettingAppearancePreset, 3); err == nil {
		t.Error("a fourth preset")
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
