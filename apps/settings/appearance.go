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
// (26-design-system.md §8): the preview (preview.go) on top, the six
// themes under it, then the accent, the effects, large text and the
// standby screen's and main menu's styles. Each is chosen on its own: the
// effects, on a page of their own, are set together by a level or one by
// one, and a level changes no theme, accent or style. The effects' page
// and the styles' have the preview on top too, so it shows on the
// smallest screens while the focus is on what it draws; on the themes and
// the levels it draws the one the focus is on before OK chooses it. An
// effect with a cost says what it takes from the battery while it is on,
// and when it is turned on.

// The Appearance page's own pages.
const (
	effectsPage = ui.SettingEffects
	stylesPage  = "styles"
)

// appearanceFocus is the row the focus is on in the page of Appearance on
// top, as the system says it moves (ui.Screen.ViewFocus); forgotten when
// the page is gone back from, so the next one opens on what is in use.
var appearanceFocus struct{ screen, node string }

// appearanceLists are the rows of Appearance that step through a list.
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

// effectsName is the name of an effects level (ui.EffectLevels), or of
// effects set one by one for -1.
func effectsName(level int) string {
	switch level {
	case 0:
		return tr.T("No effects")
	case 1:
		return tr.T("Some effects")
	case 2:
		return tr.T("All effects")
	}
	return tr.T("Custom")
}

// effectsCost is what an effects level takes from the battery in a day of
// light use, in mAh: the springs, the blur and the parallax, and at the
// top the animated wallpaper too.
func effectsCost(level int) float64 {
	const some = ui.CostSpringyMAh + ui.CostBlurMAh + ui.CostParallaxMAh
	return [...]float64{0, some, some + ui.CostAnimatedMAh}[level]
}

func effectsHint(level int) string {
	n := strconv.FormatFloat(effectsCost(level), 'f', -1, 64)
	switch level {
	case 1:
		return tr.T("Springs, blur and parallax: about %s mAh a day", n)
	case 2:
		return tr.T("Those and an animated wallpaper: about %s mAh a day", n)
	}
	return tr.T("As the phone came: no effect that costs battery")
}

// effectsLevel is the effects level the settings are at, -1 for effects
// set one by one.
func (p *app) effectsLevel() int {
	st := p.s.Settings
	return ui.EffectLevel(st.Motion, st.Transition, st.WallpaperStyle, st.Blur, st.Parallax)
}

// appearanceChoice is a row that steps through a list's choices (← →); a
// choice with a cost says what it takes in place of sub.
func (p *app) appearanceChoice(id, title, sub string) ui.Node {
	v := *p.appearanceValue(id)
	if c := choiceCost(id, v); c > 0 {
		sub = costLine(id, c)
	}
	return ui.Node{Kind: ui.KindItem, ID: id, Title: title, Subtitle: sub, Trailing: choiceName(id, v),
		Actions: []ui.Action{{ID: "next", Label: tr.T("Next"), Primary: true, Key: "right"}, {ID: "prev", Label: tr.T("Previous"), Key: "left"}}}
}

// effectSwitch is an effect's switch, which says what it takes while on.
func effectSwitch(id, title, sub string, on bool, cost float64) ui.Node {
	if on {
		sub = costLine(id, cost)
	}
	return ui.Node{Kind: ui.KindItem, ID: id, Title: title, Subtitle: sub, Role: ui.RoleSwitch, Checked: on, Trailing: onOff(on),
		Actions: []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}}
}

// preview is the top of a page of Appearance: the look drawn small, and
// what it is.
func (p *app) preview(screen string) []ui.Node {
	l, trying := p.look(screen)
	caption := tr.T("This is how it looks now")
	if trying != "" {
		caption = tr.T("How “%s” looks: OK uses it", trying)
	}
	return []ui.Node{{Kind: ui.KindCanvas, ID: "preview", Title: tr.T("Preview"), Canvas: l.canvas()}, sdk.Styled(ui.StyleDim, caption)}
}

// look is what the preview of a page of Appearance draws: the settings in
// use but for the theme or the effects level the focus is on, named in
// trying while it is not the one in use.
func (p *app) look(screen string) (l look, trying string) {
	st := p.s.Settings
	theme := func(i int) string {
		if i < 0 || i >= len(ui.Themes) {
			return ""
		}
		return ui.Themes[i]
	}
	l = look{theme: theme(p.s.ThemeIndex), accent: st.Accent, icons: st.IconStyle, clock: st.ClockStyle, wallpaper: st.WallpaperStyle,
		photo: st.WallpaperIdle != "", motion: st.Motion, transition: st.Transition, blur: st.Blur, parallax: st.Parallax, text: p.largeTextStep()}
	if appearanceFocus.screen != screen {
		return l, ""
	}
	at := func(prefix string) int {
		s, ok := strings.CutPrefix(appearanceFocus.node, prefix)
		i, err := strconv.Atoi(s)
		if !ok || err != nil {
			return -1
		}
		return i
	}
	if i := at("theme:"); screen == ui.SettingTheme && i >= 0 && i < len(p.s.Themes) && i != p.s.ThemeIndex {
		l.theme = theme(i)
		return l, p.s.Themes[i]
	}
	if i := at("effects:"); screen == effectsPage && i >= 0 && i < len(ui.EffectLevels) && i != p.effectsLevel() {
		l.motion, l.transition, l.wallpaper, l.blur, l.parallax = ui.EffectsAt(i, l.motion, l.wallpaper)
		return l, effectsName(i)
	}
	return l, ""
}

// themeScreen is the Appearance page; it opens on the theme in use.
func (p *app) themeScreen() ui.Screen {
	st := p.s.Settings
	s := ui.Screen{ID: ui.SettingTheme, Title: tr.T("Appearance"), ViewFocus: true}
	if p.s.ThemeIndex >= 0 && p.s.ThemeIndex < len(p.s.Themes) {
		s.Focus = fmt.Sprint("theme:", p.s.ThemeIndex)
	}
	s.Body = append(p.preview(s.ID), sdk.Section(tr.T("Theme")))
	for i, name := range p.s.Themes {
		n := ui.Node{Kind: ui.KindItem, ID: fmt.Sprint("theme:", i), Title: name, Actions: []ui.Action{{ID: "choose", Label: tr.T("Use"), Primary: true}}}
		if i == p.s.ThemeIndex {
			n.Badge = tr.T("Current")
		}
		s.Body = append(s.Body, n)
	}
	large, _ := p.a11yRow(ui.SettingLargeText)
	styles := []string{choiceName(ui.SettingClockStyle, st.ClockStyle), choiceName(ui.SettingWallpaperStyle, st.WallpaperStyle), choiceName(ui.SettingIconStyle, st.IconStyle)}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("The system and every app change colour together; web pages and photos stay as they are")),
		sdk.Section(tr.T("Besides the theme")),
		p.appearanceChoice(ui.SettingAccent, tr.T("Accent colour"), tr.T("The focused row and what stands out")),
		ui.Node{Kind: ui.KindItem, ID: effectsPage, Title: tr.T("Effects"), Subtitle: tr.T("Springs, blur, parallax, transitions and the animated wallpaper"),
			Trailing: effectsName(p.effectsLevel()), Actions: []ui.Action{sdk.Open(tr.T("Open"))}},
		large,
		ui.Node{Kind: ui.KindItem, ID: stylesPage, Title: tr.T("Standby screen and icons"), Subtitle: strings.Join(styles, " · "), Actions: []ui.Action{sdk.Open(tr.T("Open"))}},
		sdk.Styled(ui.StyleDim, tr.T("A theme keeps your accent, effects, text size and styles")))
	return s
}

// effectsScreen is Appearance › Effects: the levels, then each effect.
func (p *app) effectsScreen() ui.Screen {
	st := p.s.Settings
	level := p.effectsLevel()
	s := ui.Screen{ID: effectsPage, Title: tr.T("Effects"), ViewFocus: true}
	if level >= 0 {
		s.Focus = fmt.Sprint("effects:", level)
	}
	s.Body = p.preview(s.ID)
	for i := range ui.EffectLevels {
		n := ui.Node{Kind: ui.KindItem, ID: fmt.Sprint("effects:", i), Title: effectsName(i), Subtitle: effectsHint(i), Actions: []ui.Action{{ID: "choose", Label: tr.T("Use"), Primary: true}}}
		if i == level {
			n.Badge = tr.T("Current")
		}
		s.Body = append(s.Body, n)
	}
	if level < 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Custom: the effects below as you set them")))
	}
	motion, _ := p.row(ui.SettingMotion)
	s.Body = append(s.Body, sdk.Section(tr.T("Each effect")),
		motion,
		p.appearanceChoice(ui.SettingTransition, tr.T("Page transitions"), tr.T("How a page comes in and goes back")),
		effectSwitch(ui.SettingBlur, tr.T("Blur behind menus"), tr.T("The page under a menu or dialog blurred, not dimmed"), st.Blur, ui.CostBlurMAh),
		effectSwitch(ui.SettingParallax, tr.T("Parallax"), tr.T("The wallpaper moves less than a page sliding over it"), st.Parallax, ui.CostParallaxMAh),
		sdk.Styled(ui.StyleDim, tr.T("The preview shows the blur and the wallpaper; springs, parallax and transitions show as you use the phone")),
		sdk.Styled(ui.StyleDim, tr.T("Effects that cost battery are off until you turn them on. Reduced or no animations, and the battery saver, stop the moving ones; high contrast and the screen reader work with all of them")))
	return s
}

// stylesScreen is Appearance › Standby screen and icons.
func (p *app) stylesScreen() ui.Screen {
	st := p.s.Settings
	wallHint := tr.T("Your photo, else the theme's gradient")
	if st.WallpaperStyle != "" && (st.WallpaperIdle != "" || st.WallpaperLock != "") {
		wallHint = tr.T("Your photo is kept for when you choose it again")
	}
	s := ui.Screen{ID: stylesPage, Title: tr.T("Standby screen and icons")}
	s.Body = append(p.preview(s.ID), sdk.Section(tr.T("Standby screen")),
		p.appearanceChoice(ui.SettingWallpaperStyle, tr.T("Wallpaper style"), wallHint),
		p.appearanceChoice(ui.SettingClockStyle, tr.T("Clock style"), tr.T("How the standby screen shows the time")),
		sdk.Section(tr.T("Main menu")),
		p.appearanceChoice(ui.SettingIconStyle, tr.T("Icon style"), tr.T("The main menu's apps")))
	return s
}

// appearanceScreen is the page of Appearance of that ID.
func (p *app) appearanceScreen(id string) ui.Screen {
	switch id {
	case effectsPage:
		return p.effectsScreen()
	case stylesPage:
		return p.stylesScreen()
	}
	return p.themeScreen()
}

// appearanceViewed is the focus moving on a page of Appearance: its
// preview draws what the focus is on.
func (p *app) appearanceViewed(e sdk.ViewEvent) {
	if e.Screen != ui.SettingTheme && e.Screen != effectsPage || appearanceFocus.screen == e.Screen && appearanceFocus.node == e.Focus {
		return
	}
	appearanceFocus.screen, appearanceFocus.node = e.Screen, e.Focus
	p.a.Update(p.appearanceScreen(e.Screen))
}

// appearancePopped forgets the focus of a page of Appearance gone back
// from.
func appearancePopped(id string) {
	if id == appearanceFocus.screen {
		appearanceFocus.screen, appearanceFocus.node = "", ""
	}
}

// appearanceAction handles the presses on the pages of Appearance but on
// their Animations and Large text rows (the Display page's rows).
func (p *app) appearanceAction(e sdk.ActionEvent) bool {
	if e.Screen != ui.SettingTheme && e.Screen != effectsPage && e.Screen != stylesPage || e.Node == ui.SettingMotion || e.Node == ui.SettingLargeText {
		return false
	}
	st := &p.s.Settings
	switch {
	case e.Node == effectsPage || e.Node == stylesPage:
		p.push(p.appearanceScreen(e.Node))
	case e.Action == "choose" && strings.HasPrefix(e.Node, "effects:"):
		var i int
		fmt.Sscanf(e.Node, "effects:%d", &i)
		if i < 0 || i >= len(ui.EffectLevels) {
			return true
		}
		// Kept at once, as the volumes are.
		st.Motion, st.Transition, st.WallpaperStyle, st.Blur, st.Parallax = ui.EffectsAt(i, st.Motion, st.WallpaperStyle)
		p.set(ui.SettingEffects, float64(i))
		if i == 2 {
			p.a.Toast(costLine(ui.SettingWallpaperStyle, effectsCost(i)))
		} else if i > 0 {
			p.a.Toast(costLine("", effectsCost(i)))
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
