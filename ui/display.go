package ui

// The panel's refresh rate (08-display-adaptive-refresh.md): the system
// picks it, high while something moves and lower when nothing does. An
// app only says what it shows with display.hint: {animating_ms} while it
// animates on its own (a game, a chart drawn frame by frame) asks for the
// high rate that long, {fps} for a rate its content's frame rate divides
// (a video at 24, 30 or 60 frames a second), {clear} takes its hint back.
// Only the app in front; DisplayHintBurst hints at once, then
// DisplayHintPerSecond a second; its hint goes when it leaves the front.
// The answer is the rate now.
const (
	CapDisplayHint = "display.hint"

	DisplayHintMaxMS     = 3000
	DisplayHintMaxFPS    = 240
	DisplayHintBurst     = 8
	DisplayHintPerSecond = 4

	ErrDisplayHintRate = "too many display hints"
	ErrDisplayNotFront = "only the app in front hints the display"
)

// DisplayHintArgs: animate for AnimatingMS (at most DisplayHintMaxMS; ask
// again to go on), or content of FPS frames a second until cleared, or
// Clear.
type DisplayHintArgs struct {
	AnimatingMS int  `json:"animating_ms,omitempty"`
	FPS         int  `json:"fps,omitempty"`
	Clear       bool `json:"clear,omitempty"`
}

// DisplayHintRes: the rate the panel runs at now and the ones it has,
// lowest first.
type DisplayHintRes struct {
	Hz    int   `json:"hz"`
	Rates []int `json:"rates"`
}

// Settings › Display and brightness › Refresh rate: settings.set
// refresh_rate takes the index in RefreshRates: automatic, always the
// standard StandardHz, or always the panel's highest. The row is there
// only when the panel has more than one rate; settings.get's "display"
// has them, the rate now and why.
const (
	SettingRefreshRate = "refresh_rate"
	RefreshAuto        = "auto"
	RefreshStandard    = "standard"
	RefreshHigh        = "high"

	StandardHz = 60
)

// RefreshRates are the refresh rate's choices in order.
var RefreshRates = []string{RefreshAuto, RefreshStandard, RefreshHigh}

// Settings › Display and brightness › Appearance (26-design-system.md §8),
// beside the theme, the animations and large text: settings.set takes the
// index in each list (0 the default, what every phone starts with), blur
// and parallax 1 on; effects the index in EffectLevels, which sets the
// effects that cost battery together (EffectsAt) and nothing else.
const (
	SettingAccent         = "accent"
	SettingIconStyle      = "icon_style"
	SettingClockStyle     = "clock_style"
	SettingWallpaperStyle = "wallpaper_style"
	SettingTransition     = "transition"
	SettingBlur           = "blur"
	SettingParallax       = "parallax"
	SettingEffects        = "effects"

	AnimatedWallpaper = "animated"
)

var (
	// Themes are the themes settings.set theme takes the index of, in
	// order ("" dark, the default; 26-design-system.md §2); settings.get's
	// themes are their names.
	Themes = []string{"", "light", "retro", "amber", "oled", "terminal"}
	// Accents name the colours the theme's accent and focus are made of
	// ("" the theme's own).
	Accents         = []string{"", "blue", "teal", "green", "yellow", "orange", "red", "pink", "purple"}
	IconStyles      = []string{"", "round", "tinted"}
	ClockStyles     = []string{"", "flip", "analog", "minimal"}
	WallpaperStyles = []string{"", "solid", AnimatedWallpaper}
	Transitions     = []string{"", "fade", "zoom", "flip"}
	// EffectLevels: none of the effects that cost battery, all of them but
	// the animated wallpaper, all of them (26-design-system.md §8.2).
	EffectLevels = []string{"", "some", "all"}
)

// EffectsAt is what level i of EffectLevels sets, from the animations and
// the wallpaper style as they are: springy animations above level 0
// (reduced or off, an accessibility choice, stay so), pages that slide
// (the parallax and the springs show on those), the animated wallpaper at
// the top level (below it an animated one goes back to the default, any
// other stays), blur and parallax above level 0. No level changes the
// theme, the accent, the icons, the clock or the text size.
func EffectsAt(i int, motion, wallpaper string) (motionTo, transition, wallpaperTo string, blur, parallax bool) {
	motionTo, wallpaperTo = motion, wallpaper
	if motion == "" || motion == MotionSpringy {
		motionTo = ""
		if i > 0 {
			motionTo = MotionSpringy
		}
	}
	switch {
	case i >= 2:
		wallpaperTo = AnimatedWallpaper
	case wallpaper == AnimatedWallpaper:
		wallpaperTo = ""
	}
	return motionTo, "", wallpaperTo, i > 0, i > 0
}

// EffectLevel is the index in EffectLevels of the level these settings
// are at, -1 for a mix of one's own.
func EffectLevel(motion, transition, wallpaper string, blur, parallax bool) int {
	for i := range EffectLevels {
		m, t, w, b, p := EffectsAt(i, motion, wallpaper)
		if m == motion && t == transition && w == wallpaper && b == blur && p == parallax {
			return i
		}
	}
	return -1
}

// What each Appearance effect with a cost takes from the battery in a day
// of light use (28-battery.md §13.1), in mAh, on the phone it costs most
// (37-motion.md §4.1, measured on the renderer's CPU path); the animated
// wallpaper also for each hour the standby screen shows. Turning one on
// says so.
const (
	CostBlurMAh         = 0.1
	CostSpringyMAh      = 0.5
	CostFadeMAh         = 0.8
	CostZoomMAh         = 0.4
	CostFlipMAh         = 0.6
	CostParallaxMAh     = 0.2
	CostAnimatedMAh     = 2.0
	CostAnimatedHourMAh = 17
)
