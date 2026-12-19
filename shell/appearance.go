package shell

import (
	"errors"
	"fmt"

	"github.com/kario-os/kario/ui"
)

// FrameAppearance is Settings › Display › Appearance beyond the theme and
// the animations (26-design-system.md §8), for the pixel renderer: each a
// name in its ui list ("" its default); Spring the springy animations,
// Blur the page blurred behind a menu or dialog, Parallax the standby
// wallpaper moving less than a page sliding over it.
type FrameAppearance struct {
	Accent     string `json:"accent,omitempty"`
	Icons      string `json:"icons,omitempty"`
	Clock      string `json:"clock,omitempty"`
	Wallpaper  string `json:"wallpaper,omitempty"`
	Transition string `json:"transition,omitempty"`
	Spring     bool   `json:"spring,omitempty"`
	Blur       bool   `json:"blur,omitempty"`
	Parallax   bool   `json:"parallax,omitempty"`
}

// appearanceFrame is what the frame carries of it, nil at the defaults;
// the battery saver leaves out the effects that cost (the motion it
// reduces holds an animated wallpaper still).
func (c *Core) appearanceFrame() *FrameAppearance {
	s := c.settings
	a := FrameAppearance{Accent: s.Accent, Icons: s.IconStyle, Clock: s.ClockStyle, Wallpaper: s.WallpaperStyle, Transition: s.Transition,
		Spring: s.Motion == ui.MotionSpringy, Blur: s.Blur, Parallax: s.Parallax}
	if c.saverOn() {
		a.Spring, a.Blur, a.Parallax = false, false, false
	}
	if a == (FrameAppearance{}) {
		return nil
	}
	return &a
}

// appearance is a preset's settings: the theme, the animations and the
// rest of the page.
type appearance struct {
	theme, accent, icons, clock, wallpaper, transition, motion string
	blur, parallax                                             bool
}

// appearancePresets are ui.AppearancePresets' (26-design-system.md §8.2):
// classic every default; minimal black and flat, with no effect that
// costs battery; vivid every effect that goes with the others: pages
// slide, as the springs and the parallax need.
var appearancePresets = map[string]appearance{
	"classic": {},
	"minimal": {theme: "oled", icons: "tinted", clock: "minimal", wallpaper: "solid"},
	"vivid":   {accent: "purple", icons: "round", clock: "flip", wallpaper: ui.AnimatedWallpaper, motion: ui.MotionSpringy, blur: true, parallax: true},
}

// appearancePreset is the index in ui.AppearancePresets of the preset the
// settings are, -1 for none. The animations reduced or off (an
// accessibility choice) go with any preset.
func (c *Core) appearancePreset() int {
	s := c.settings
	now := appearance{s.Theme, s.Accent, s.IconStyle, s.ClockStyle, s.WallpaperStyle, s.Transition, s.Motion, s.Blur, s.Parallax}
	for i, name := range ui.AppearancePresets {
		p := appearancePresets[name]
		if s.Motion == ui.MotionReduced || s.Motion == ui.MotionOff {
			p.motion = s.Motion
		}
		if p == now {
			return i
		}
	}
	return -1
}

// setAppearance is settings.set for Appearance's lists, its switches and
// its presets. A preset leaves the animations reduced or off as they are.
func (c *Core) setAppearance(key string, v float64) error {
	i := int(v)
	if float64(i) != v || i < 0 {
		return fmt.Errorf("%s takes an index", key)
	}
	s := &c.settings
	pick := func(list []string, p *string) error {
		if i >= len(list) {
			return fmt.Errorf("%s has no choice %d", key, i)
		}
		*p = list[i]
		return nil
	}
	switch key {
	case ui.SettingAccent:
		return pick(ui.Accents, &s.Accent)
	case ui.SettingIconStyle:
		return pick(ui.IconStyles, &s.IconStyle)
	case ui.SettingClockStyle:
		return pick(ui.ClockStyles, &s.ClockStyle)
	case ui.SettingWallpaperStyle:
		return pick(ui.WallpaperStyles, &s.WallpaperStyle)
	case ui.SettingTransition:
		return pick(ui.Transitions, &s.Transition)
	case ui.SettingBlur:
		s.Blur = v != 0
	case ui.SettingParallax:
		s.Parallax = v != 0
	case ui.SettingAppearancePreset:
		if i >= len(ui.AppearancePresets) {
			return errors.New("no such preset")
		}
		p := appearancePresets[ui.AppearancePresets[i]]
		s.Theme, s.Accent, s.IconStyle, s.ClockStyle, s.WallpaperStyle, s.Transition, s.Blur, s.Parallax = p.theme, p.accent, p.icons, p.clock, p.wallpaper, p.transition, p.blur, p.parallax
		if s.Motion == "" || s.Motion == ui.MotionSpringy {
			s.Motion = p.motion
		}
		c.whenKept(func() { applyTheme(s.Theme, s.A11y.HighContrast) })
	}
	return nil
}
