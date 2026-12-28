package ui

import "testing"

// Each effects level is the level of what it sets, whatever the animations
// and the wallpaper were; reduced or no animations stay so at every level,
// a wallpaper style that is no effect stays below the top level, and a mix
// of one's own is no level.
func TestEffectLevels(t *testing.T) {
	for _, motion := range MotionLevels {
		for _, wall := range WallpaperStyles {
			for i := range EffectLevels {
				m, tn, w, b, p := EffectsAt(i, motion, wall)
				if got := EffectLevel(m, tn, w, b, p); got != i {
					t.Errorf("level %d from motion %q, wallpaper %q: %q %q %q %v %v is level %d", i, motion, wall, m, tn, w, b, p, got)
				}
				if (motion == MotionReduced || motion == MotionOff) && m != motion {
					t.Errorf("level %d changed animations %q to %q", i, motion, m)
				}
				if wall != AnimatedWallpaper && i < 2 && w != wall {
					t.Errorf("level %d changed the wallpaper %q to %q", i, wall, w)
				}
			}
		}
	}
	for _, c := range []struct {
		motion, transition, wallpaper string
		blur, parallax                bool
		want                          int
	}{
		{"", "", "", false, false, 0},
		{MotionOff, "", "solid", false, false, 0},
		{MotionSpringy, "", "", true, true, 1},
		{MotionReduced, "", "solid", true, true, 1},
		{MotionSpringy, "", AnimatedWallpaper, true, true, 2},
		{MotionReduced, "", AnimatedWallpaper, true, true, 2},
		{"", "", "", true, false, -1},
		{MotionSpringy, "", "", false, false, -1},
		{"", "", AnimatedWallpaper, false, false, -1},
		{"", "fade", "", false, false, -1},
		{MotionSpringy, "zoom", AnimatedWallpaper, true, true, -1},
	} {
		if got := EffectLevel(c.motion, c.transition, c.wallpaper, c.blur, c.parallax); got != c.want {
			t.Errorf("%+v: level %d", c, got)
		}
	}
}
