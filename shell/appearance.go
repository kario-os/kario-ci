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

// setAppearance is settings.set for Appearance's lists, its switches and
// its effects levels. A level sets only the effects (ui.EffectsAt): never
// the theme a user chose, nor animations reduced or off.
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
	case ui.SettingEffects:
		if i >= len(ui.EffectLevels) {
			return errors.New("no such effects level")
		}
		s.Motion, s.Transition, s.WallpaperStyle, s.Blur, s.Parallax = ui.EffectsAt(i, s.Motion, s.WallpaperStyle)
	}
	return nil
}
