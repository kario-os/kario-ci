package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Settings › Display and brightness › Appearance opens the Appearance page
// (26-design-system.md §8): the presets, the six themes, then the accent
// and the icons, the standby screen's wallpaper, clock and parallax, the
// animations, the page transitions and the blur. An effect with a cost
// says what it takes from the battery while it is on, and when it is
// turned on.

// appearanceInfo is settings.get's part of it.
type appearanceInfo struct {
	// AppearancePreset: the index in ui.AppearancePresets of the preset
	// the settings are, -1 for none.
	AppearancePreset int `json:"appearance_preset"`
}

// appearanceLists are the page's rows that step through a list.
var appearanceLists = map[string][]string{ui.SettingAccent: ui.Accents, ui.SettingIconStyle: ui.IconStyles, ui.SettingClockStyle: ui.ClockStyles,
	ui.SettingWallpaperStyle: ui.WallpaperStyles, ui.SettingTransition: ui.Transitions}

// appearanceValue is where a list row's choice is kept.
func (p *app) appearanceValue(id string) *string {
	st := &p.s.Settings
	return map[string]*string{ui.SettingAccent: &st.Accent, ui.SettingIconStyle: &st.IconStyle, ui.SettingClockStyle: &st.ClockStyle,
		ui.SettingWallpaperStyle: &st.WallpaperStyle, ui.SettingTransition: &st.Transition}[id]
}

// choiceName is a list's choice as the page shows it.
func choiceName(id, v string) string {
	switch id {
	case ui.SettingAccent:
		return map[string]string{"": tr.T("The theme's own"), "blue": tr.T("Blue"), "teal": tr.T("Teal"), "green": tr.T("Green"), "yellow": tr.T("Yellow"),
			"orange": tr.T("Orange"), "red": tr.T("Red"), "pink": tr.T("Pink"), "purple": tr.T("Purple")}[v]
	case ui.SettingIconStyle:
		return map[string]string{"": tr.T("Square tiles"), "round": tr.T("Round"), "tinted": tr.T("Tinted, no tile")}[v]
	case ui.SettingClockStyle:
		return map[string]string{"": tr.T("Large digits"), "flip": tr.T("Flip cards"), "analog": tr.T("Dial"), "minimal": tr.T("The time alone")}[v]
	case ui.SettingWallpaperStyle:
		return map[string]string{"": tr.T("Photo or gradient"), "solid": tr.T("One colour"), ui.AnimatedWallpaper: tr.T("Animated")}[v]
	case ui.SettingTransition:
		return map[string]string{"": tr.T("Slide"), "fade": tr.T("Fade"), "zoom": tr.T("Zoom"), "flip": tr.T("3D flip")}[v]
	}
	return v
}

// choiceCost is what a choice takes from the battery in a day of light
// use, in mAh; 0 for one that costs nothing.
func choiceCost(id, v string) float64 {
	switch id {
	case ui.SettingTransition:
		return map[string]float64{"fade": ui.CostFadeMAh, "zoom": ui.CostZoomMAh, "flip": ui.CostFlipMAh}[v]
	case ui.SettingWallpaperStyle:
		if v == ui.AnimatedWallpaper {
			return ui.CostAnimatedMAh
		}
	case ui.SettingMotion:
		if v == ui.MotionSpringy {
			return ui.CostSpringyMAh
		}
	}
	return 0
}

// costLine is the battery warning of an effect that takes mah a day of
// light use (37-motion.md §4.1); the animated wallpaper's says what an
// hour of the standby screen takes too.
func costLine(id string, mah float64) string {
	n := strconv.FormatFloat(mah, 'f', -1, 64)
	if id == ui.SettingWallpaperStyle {
		return tr.T("Uses more battery: about %s mAh a day with light use, %d mAh for each hour the standby screen shows", n, ui.CostAnimatedHourMAh)
	}
	return tr.T("Uses more battery: about %s mAh a day with light use", n)
}

func presetName(name string) string {
	return map[string]string{"classic": tr.T("Classic"), "minimal": tr.T("Minimal"), "vivid": tr.T("Vivid")}[name]
}

func presetHint(name string) string {
	return map[string]string{"classic": tr.T("As the phone came: no effects"), "minimal": tr.T("True black, flat icons, the time alone on one colour; less battery on an OLED screen"),
		"vivid": tr.T("Springs, blur, parallax and an animated wallpaper, all on")}[name]
}

// vividCost is what the vivid preset's effects take together.
const vividCost = ui.CostSpringyMAh + ui.CostBlurMAh + ui.CostParallaxMAh + ui.CostAnimatedMAh

func (p *app) themeScreen() ui.Screen {
	st := p.s.Settings
	s := ui.Screen{ID: ui.SettingTheme, Title: tr.T("Appearance")}
	s.Body = append(s.Body, sdk.Section(tr.T("Presets")))
	for i, name := range ui.AppearancePresets {
		n := ui.Node{Kind: ui.KindItem, ID: fmt.Sprint("preset:", i), Title: presetName(name), Subtitle: presetHint(name), Actions: []ui.Action{{ID: "choose", Label: tr.T("Use"), Primary: true}}}
		if i == p.s.AppearancePreset {
			n.Badge = tr.T("Current")
		}
		s.Body = append(s.Body, n)
	}
	s.Body = append(s.Body, sdk.Section(tr.T("Theme")))
	for i, name := range p.s.Themes {
		n := ui.Node{Kind: ui.KindItem, ID: fmt.Sprint("theme:", i), Title: name, Actions: []ui.Action{{ID: "choose", Label: tr.T("Use"), Primary: true}}}
		if i == p.s.ThemeIndex {
			n.Badge = tr.T("Current")
		}
		s.Body = append(s.Body, n)
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("The system and every app change colour together; web pages and photos stay as they are")))
	choice := func(id, title, sub string) ui.Node {
		v := *p.appearanceValue(id)
		if c := choiceCost(id, v); c > 0 {
			sub = costLine(id, c)
		}
		return ui.Node{Kind: ui.KindItem, ID: id, Title: title, Subtitle: sub, Trailing: choiceName(id, v),
			Actions: []ui.Action{{ID: "next", Label: tr.T("Next"), Primary: true, Key: "right"}, {ID: "prev", Label: tr.T("Previous"), Key: "left"}}}
	}
	toggle := func(id, title, sub string, on bool, cost float64) ui.Node {
		if on {
			sub = costLine(id, cost)
		}
		return ui.Node{Kind: ui.KindItem, ID: id, Title: title, Subtitle: sub, Role: ui.RoleSwitch, Checked: on, Trailing: onOff(on),
			Actions: []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}}
	}
	wallHint := tr.T("Your photo, else the theme's gradient")
	if st.WallpaperStyle != "" && (st.WallpaperIdle != "" || st.WallpaperLock != "") {
		wallHint = tr.T("Your photo is kept for when you choose it again")
	}
	motion, _ := p.row(ui.SettingMotion)
	s.Body = append(s.Body, sdk.Section(tr.T("Colour and icons")),
		choice(ui.SettingAccent, tr.T("Accent colour"), tr.T("The focused row and what stands out")),
		choice(ui.SettingIconStyle, tr.T("Icon style"), tr.T("The main menu's apps")),
		sdk.Section(tr.T("Standby screen")),
		choice(ui.SettingWallpaperStyle, tr.T("Wallpaper style"), wallHint),
		choice(ui.SettingClockStyle, tr.T("Clock style"), tr.T("How the standby screen shows the time")),
		toggle(ui.SettingParallax, tr.T("Parallax"), tr.T("The wallpaper moves less than a page sliding over it"), st.Parallax, ui.CostParallaxMAh),
		sdk.Section(tr.T("Motion and effects")),
		motion,
		choice(ui.SettingTransition, tr.T("Page transitions"), tr.T("How a page comes in and goes back")),
		toggle(ui.SettingBlur, tr.T("Blur behind menus"), tr.T("The page under a menu or dialog blurred, not dimmed"), st.Blur, ui.CostBlurMAh),
		sdk.Styled(ui.StyleDim, tr.T("Effects that cost battery are off until you turn them on. Reduced or no animations, and the battery saver, stop the moving ones; high contrast and the screen reader work with all of them")))
	return s
}

// appearanceAction handles the Appearance page's presses but its
// Animations row's (the same row as on the Display page).
func (p *app) appearanceAction(e sdk.ActionEvent) bool {
	if e.Screen != ui.SettingTheme || e.Node == ui.SettingMotion {
		return false
	}
	st := &p.s.Settings
	switch {
	case e.Action == "choose" && strings.HasPrefix(e.Node, "preset:"):
		var i int
		fmt.Sscanf(e.Node, "preset:%d", &i)
		if i < 0 || i >= len(ui.AppearancePresets) {
			return true
		}
		p.s.AppearancePreset = i
		p.set(ui.SettingAppearancePreset, float64(i))
		if ui.AppearancePresets[i] == "vivid" {
			p.a.Toast(costLine("", vividCost))
		}
	case e.Action == "choose":
		var i int
		fmt.Sscanf(e.Node, "theme:%d", &i)
		p.s.ThemeIndex = i
		p.set(ui.SettingTheme, float64(i))
	case e.Action == "next" || e.Action == "prev":
		list, at := appearanceLists[e.Node], p.appearanceValue(e.Node)
		if at == nil {
			return true
		}
		i := slices.Index(list, *at)
		if e.Action == "next" {
			i = (i + 1) % len(list)
		} else {
			i = (i + len(list) - 1) % len(list)
		}
		// Kept at once, as the volumes are.
		*at = list[i]
		p.set(e.Node, float64(i))
		if c := choiceCost(e.Node, list[i]); c > 0 {
			p.a.Toast(costLine(e.Node, c))
		}
	case e.Action == "toggle" && (e.Node == ui.SettingBlur || e.Node == ui.SettingParallax):
		flag, cost := &st.Blur, ui.CostBlurMAh
		if e.Node == ui.SettingParallax {
			flag, cost = &st.Parallax, ui.CostParallaxMAh
		}
		*flag = !*flag
		p.set(e.Node, map[bool]float64{true: 1, false: 0}[*flag])
		if *flag {
			p.a.Toast(costLine(e.Node, cost))
		}
	default:
		return false
	}
	return true
}
