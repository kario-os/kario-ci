package main

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// The preview draws with 26-design-system.md's colours, Chinese and
// English (§2's table, §2.1's accents): one changed there and not here
// fails, and so does a theme or an accent the system has and the preview
// lacks.
func TestPreviewColoursAreTheDocs(t *testing.T) {
	row := regexp.MustCompile("^\\| `([a-z_]+)` \\|((?: `#[0-9a-f]{6}` \\|)+)")
	hex := regexp.MustCompile("#[0-9a-f]{6}")
	for _, doc := range []string{"../../docs/26-design-system.md", "../../docs/en/26-design-system.md"} {
		b, err := os.ReadFile(doc)
		if err != nil {
			t.Fatal(err)
		}
		rows := map[string][]string{}
		for _, line := range strings.Split(string(b), "\n") {
			if m := row.FindStringSubmatch(line); m != nil {
				rows[m[1]] = hex.FindAllString(m[2], -1)
			}
		}
		for _, r := range themeColors {
			if len(r.themes) != len(ui.Themes) || !slices.Equal(rows[r.role], r.themes) {
				t.Errorf("%s: %s is %v, the preview's %v", doc, r.role, rows[r.role], r.themes)
			}
		}
		for _, name := range ui.Accents[1:] {
			if c := accentColors[name]; !slices.Equal(rows[name], []string{c}) {
				t.Errorf("%s: accent %s is %v, the preview's %q", doc, name, rows[name], c)
			}
		}
	}
	if len(accentColors) != len(ui.Accents)-1 {
		t.Errorf("%d accents, the system's %d", len(accentColors), len(ui.Accents)-1)
	}
}

// An accent keeps §2.1's rules in every theme, as the screen's does: 3:1
// on the page; text 4.5:1 and the ink 7:1 on the focused row. An accent
// the theme does not know leaves its palette as it is.
func TestPreviewAccents(t *testing.T) {
	for _, theme := range ui.Themes {
		p := themePalette(theme)
		if p.accented("") != p || p.accented("mauve") != p {
			t.Errorf("%q: the theme's own accent changed", theme)
		}
		for _, name := range ui.Accents[1:] {
			a := p.accented(name)
			if contrast(a.accent, a.bg) < 3 || contrast(a.fg, a.focus) < 4.5 || contrast(ink(a.bg), a.focus) < 7 {
				t.Errorf("%q in %s: accent %v (%.2f:1), focus %v (%.2f:1, ink %.2f:1)", theme, name, a.accent, contrast(a.accent, a.bg),
					a.focus, contrast(a.fg, a.focus), contrast(ink(a.bg), a.focus))
			}
		}
	}
	if got := (rgb{0x10, 0x20, 0x30}).mix(rgb{0x11, 0x21, 0xff}, 0.5); got != (rgb{0x11, 0x21, 0x98}) {
		t.Errorf("mix rounds half away from zero: %v", got)
	}
}

// cell is the colour the system paints at (x, y) of a canvas
// (shell/canvasnode.go): the last of the shapes over it, else the
// background.
func cell(t *testing.T, c *ui.Canvas, x, y int) rgb {
	t.Helper()
	got := c.Bg
	for _, op := range c.Ops {
		var in bool
		switch op.Op {
		case "rect":
			in = op.Fill && x >= op.X && x < op.X+op.W && y >= op.Y && y < op.Y+op.H
		case "dot":
			in = x == op.X && y == op.Y
		case "circle":
			dx, dy := x-op.X, y-op.Y
			in = op.Fill && dx*dx+dy*dy <= op.R*op.R+op.R
		default:
			t.Fatalf("a %s: the preview draws filled rects, dots and filled circles", op.Op)
		}
		if in {
			got = op.Color
		}
	}
	return hexRGB(got)
}

// The preview in each theme, its accent, the styles and the effects: the
// colours at points of each panel. Panels start every 21 units: the page
// at 0, the page under a dialog at 21, the standby screen at 42 and the
// main menu at 63.
func TestPreviewDraws(t *testing.T) {
	type at struct {
		x, y int
		want rgb
		what string
	}
	check := func(name string, l look, points []at) {
		t.Helper()
		c := l.canvas()
		if c.W != previewW || c.H != previewH || len(c.Ops) > ui.MaxCanvasOps {
			t.Fatalf("%s: %dx%d, %d shapes", name, c.W, c.H, len(c.Ops))
		}
		for _, a := range points {
			if got := cell(t, c, a.x, a.y); got != a.want {
				t.Errorf("%s: %s at %d,%d is %v, want %v", name, a.what, a.x, a.y, got, a.want)
			}
		}
	}
	for i, theme := range ui.Themes {
		p := themePalette(theme)
		name := sixThemes[i]
		check(name, look{theme: theme}, []at{
			{8, 1, p.bar, "the status bar"},
			{3, 0, p.fg, "the time"},
			{1, 5, p.bg, "a row"},
			{0, 9, p.accent, "the focused row's bar"},
			{15, 9, p.focus, "the focused row"},
			{3, 10, p.fg, "its text"},
			{18, 8, p.line, "a gutter"},
			{60, 7, p.line, "a gutter"},
			{29, 4, p.line, "the dialog's edge"},
			{26, 12, p.sheet, "the dialog"},
			{34, 11, p.accent, "OK"},
			{32, 10, p.bg, "OK's label"},
			{21, 14, p.bg.mix(rgb{}, dialogScrim), "the page under the scrim"},
			{21, 9, p.accent.mix(rgb{}, dialogScrim), "the focused row under the scrim"},
			{30, 1, p.bar, "the status bar over the scrim"},
			{43, 0, p.idleTop, "the wallpaper's top"},
			{43, 14, p.idleTop.mix(p.idleBottom, 7.0/8), "the wallpaper's foot"},
			{48, 2, p.fg, "the operator"},
			{45, 4, p.fg, "the hour"},
			{44, 3, p.idleTop.mix(p.idleBottom, 1.0/8), "over the hour"},
			{48, 12, p.fg, "the date"},
			{64, 2, p.accent, "the focused app's frame"},
			{65, 3, p.accent, "its square tile"},
			{67, 5, white, "its glyph"},
			{73, 3, p.ok, "the next app's tile"},
			{65, 10, p.warn, "the third app's tile"},
		})
		check(name+" blur", look{theme: theme, blur: true}, []at{
			{21, 14, p.bg, "the page under the blur"},
			{21, 9, p.accent.mix(p.focus, blurMelt).mix(p.bg, blurTint), "the focused row under the blur"},
			{29, 4, p.line, "the dialog's edge"},
		})
		check(name+" larger text", look{theme: theme, text: 2}, []at{
			{3, 9, p.fg, "the focused row's text, taller"},
			{3, 11, p.fg, "the focused row's text, taller"},
			{3, 13, p.fg, "the next row's text, taller"},
		})
		check(name+" one colour, the time alone", look{theme: theme, wallpaper: "solid", clock: "minimal"}, []at{
			{43, 14, p.idleTop, "the wallpaper's foot"},
			{48, 2, p.idleTop, "no operator"},
			{45, 5, p.fg, "the hour, lower"},
			{48, 12, p.dim, "the date, dim"},
		})
		check(name+" flip cards", look{theme: theme, clock: "flip"}, []at{
			{44, 3, p.card, "the hour's card"},
			{45, 6, p.bg, "the card's split"},
			{55, 9, p.card, "the minute's card"},
		})
		check(name+" dial", look{theme: theme, clock: "analog"}, []at{
			{50, 7, p.accent, "the dial's centre"},
			{53, 7, p.fg, "three o'clock"},
			{49, 8, p.idleTop.mix(p.idleBottom, 4.0/8).mix(p.fg, 0.08), "the dial's face"},
		})
		animated := p.idleTop.mix(p.accent, wallTint)
		check(name+" animated", look{theme: theme, wallpaper: ui.AnimatedWallpaper}, []at{
			{43, 0, animated, "the wallpaper's top, the accent's wave on it"},
			{57, 7, wallBand(p, ui.AnimatedWallpaper, 7).mix(p.accent, wallGlow).mix(p.accent, wallGlow).mix(p.accent, wallGlow), "the glow's heart"},
			{60, 7, p.line, "the gutter, the glow kept in its panel"},
		})
		check(name+" photo", look{theme: theme, photo: true}, []at{
			{43, 0, photoBand(0), "the photo"},
			{48, 2, white, "the operator on the photo"},
		})
		check(name+" photo kept", look{theme: theme, photo: true, wallpaper: "solid"}, []at{
			{43, 0, p.idleTop, "one colour in place of the photo"},
		})
		check(name+" round icons", look{theme: theme, icons: "round"}, []at{
			{65, 3, p.focus, "the focused app's corner"},
			{67, 3, p.accent, "its round tile"},
			{67, 5, white, "its glyph"},
		})
		check(name+" tinted icons", look{theme: theme, icons: "tinted"}, []at{
			{65, 3, p.focus.mix(p.accent, iconTint), "the focused app's tint"},
			{67, 5, readable(p.accent, p.bg, 3), "its glyph in its colour"},
			{73, 3, p.card.mix(p.ok, iconTint), "the next app's tint"},
		})
		a := p.accented("pink")
		check(name+" pink", look{theme: theme, accent: "pink"}, []at{
			{0, 9, a.accent, "the focused row's bar"},
			{15, 9, a.focus, "the focused row"},
			{34, 11, a.accent, "OK"},
			{64, 2, a.accent, "the focused app's frame"},
		})
	}
}
