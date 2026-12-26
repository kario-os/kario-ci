package main

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/kario-os/kario/ui"
)

// The preview on top of the pages of Appearance (26-design-system.md §8):
// the phone drawn small in a look, on a canvas of previewW x previewH
// units that the screen scales to its width (the text renderer draws two
// of its rows to a line). Four panels side by side, in the gutters the
// theme's line colour: a list page (the status bar, the title, rows of
// text with the second focused), the same page under a dialog (dimmed, or
// blurred with the blur on; the dialog's edge, its text and OK in the
// accent), the standby screen (its wallpaper and clock) and the main menu
// (its icons, the first focused). Shapes and colours only: nothing to
// translate or to fit, the same on every screen.
const (
	previewW, previewH = 80, 16
	panelW, panelGap   = 17, 4
)

// look is what the preview draws.
type look struct {
	// theme is one of ui.Themes; the others are Settings' values.
	theme, accent, icons, clock, wallpaper string
	// photo: the user has a photo for the standby screen, which shows it
	// with the wallpaper style "".
	photo              bool
	motion, transition string
	blur, parallax     bool
	// text is Large text's step (ui.LargeTextZooms).
	text int
}

// Each as phone-paint's of that name in capitals (design.rs, paint.rs,
// effects.rs), so that the preview mixes as the screen does.
const (
	focusTint   = 0.28
	dialogScrim = 0.55
	blurTint    = 0.35
	wallTint    = 0.22
	wallGlow    = 0.06
	iconTint    = 0.2
)

// blurMelt is how far the blur melts a line of text into what it is on at
// the preview's size.
const blurMelt = 0.6

// rgb is a colour of the preview.
type rgb struct{ r, g, b uint8 }

func hexRGB(s string) rgb {
	v, _ := strconv.ParseUint(strings.TrimPrefix(s, "#"), 16, 32)
	return rgb{uint8(v >> 16), uint8(v >> 8), uint8(v)}
}

func (c rgb) String() string { return fmt.Sprintf("#%02x%02x%02x", c.r, c.g, c.b) }

// mix is c taken t of the way to o, in float32 and rounded half away from
// zero as phone-paint's Rgb::mix; the conversions keep the steps rounded
// apart where the compiler would fuse them.
func (c rgb) mix(o rgb, t float32) rgb {
	m := func(a, b uint8) uint8 {
		d := float32(float32(b)-float32(a)) * t
		return uint8(math.Round(float64(float32(a) + float32(d))))
	}
	return rgb{m(c.r, o.r), m(c.g, o.g), m(c.b, o.b)}
}

var white = rgb{0xff, 0xff, 0xff}

// lum is c's relative luminance (WCAG 2).
func lum(c rgb) float64 {
	ch := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.03928 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return float64(0.2126*ch(c.r)) + float64(0.7152*ch(c.g)) + float64(0.0722*ch(c.b))
}

// contrast is the WCAG 2 contrast ratio of a and b.
func contrast(a, b rgb) float64 {
	x, y := lum(a), lum(b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

// ink is the black or the white farther from bg.
func ink(bg rgb) rgb {
	if contrast(rgb{}, bg) > contrast(white, bg) {
		return rgb{}
	}
	return white
}

// toward is c mixed towards to a sixteenth at a time until it has least
// contrast against bg.
func toward(c, to, bg rgb, least float64) rgb {
	out := c
	for t := float32(0); contrast(out, bg) < least && t < 1; {
		t += 1.0 / 16
		out = c.mix(to, t)
	}
	return out
}

// readable is c, or nearer black or white until it has least contrast on
// bg.
func readable(c, bg rgb, least float64) rgb { return toward(c, ink(bg), bg, least) }

// palette is a theme's colours that the preview draws with.
type palette struct {
	bg, fg, dim, accent, ok, warn, bar, title, focus, card, sheet, line, idleTop, idleBottom rgb
}

// themeColors is §2's table: each role's colour in each theme, in
// ui.Themes' order.
var themeColors = []struct {
	role   string
	themes []string
}{
	{"bg", []string{"#101218", "#f4f5f7", "#b4c69c", "#15120c", "#000000", "#050a05"}},
	{"fg", []string{"#e6e6ea", "#1d2129", "#1c2814", "#f3e6c8", "#e6e6ea", "#4af626"}},
	{"dim", []string{"#8a8d99", "#5f6675", "#3a4830", "#a89a7c", "#8a8d99", "#2fa83f"}},
	{"accent", []string{"#4ca3ff", "#1f6feb", "#243818", "#ffb000", "#4ca3ff", "#5df2d6"}},
	{"ok", []string{"#5cc87a", "#1a8f4a", "#243818", "#9cc85a", "#5cc87a", "#6cf05a"}},
	{"warn", []string{"#f0a83c", "#c26a00", "#5a4010", "#ff8a3c", "#f0a83c", "#e6c229"}},
	{"bar", []string{"#07080c", "#e4e6eb", "#a2b688", "#0c0a06", "#000000", "#000000"}},
	{"title", []string{"#1b1e2a", "#ffffff", "#a8bb8e", "#241e13", "#000000", "#081208"}},
	{"focus", []string{"#1f3352", "#d6e6ff", "#92a876", "#3e3012", "#1f3352", "#123d1a"}},
	{"card", []string{"#1a1c25", "#ffffff", "#a9bc90", "#221d14", "#0e0f14", "#081208"}},
	{"sheet", []string{"#202330", "#ffffff", "#a9bc90", "#221d14", "#161820", "#0b170b"}},
	{"line", []string{"#2c2f3b", "#d5d9e0", "#8a9e70", "#3b3326", "#262831", "#1c3a1c"}},
	{"idle_top", []string{"#1c2a4a", "#dce8fa", "#b8caa0", "#2a1e0c", "#000000", "#000000"}},
	{"idle_bottom", []string{"#2a1c3a", "#f6e9f2", "#a6ba8c", "#161008", "#000000", "#041204"}},
}

// accentColors are §2.1's accents.
var accentColors = map[string]string{"blue": "#4ca3ff", "teal": "#2ec4b6", "green": "#5cc87a", "yellow": "#f2c94c", "orange": "#ff9f43",
	"red": "#ff6b6b", "pink": "#ff79c6", "purple": "#b07cff"}

// themePalette is the palette of a theme of ui.Themes (another name: the
// dark one's, as on the screen).
func themePalette(theme string) palette {
	i := max(slices.Index(ui.Themes, theme), 0)
	var p palette
	roles := map[string]*rgb{"bg": &p.bg, "fg": &p.fg, "dim": &p.dim, "accent": &p.accent, "ok": &p.ok, "warn": &p.warn, "bar": &p.bar,
		"title": &p.title, "focus": &p.focus, "card": &p.card, "sheet": &p.sheet, "line": &p.line, "idle_top": &p.idleTop, "idle_bottom": &p.idleBottom}
	for _, r := range themeColors {
		*roles[r.role] = hexRGB(r.themes[i])
	}
	return p
}

// accented is p in an accent of accentColors (another name: p as it is):
// the accent moved towards the theme's ink until it keeps 3:1 on the
// page; the focused row the page with focusTint of it, less where the
// text would not keep 4.5:1 on it or the ink 7:1 (§2.1).
func (p palette) accented(name string) palette {
	base, ok := accentColors[name]
	if !ok {
		return p
	}
	p.accent = toward(hexRGB(base), ink(p.bg), p.bg, 3)
	t := float32(focusTint)
	p.focus = p.bg.mix(p.accent, t)
	for t > 0 && (contrast(p.fg, p.focus) < 4.5 || contrast(ink(p.bg), p.focus) < 7) {
		t -= 1.0 / 32
		p.focus = p.bg.mix(p.accent, max(t, 0))
	}
	return p
}

// canvas is the preview of l.
func (l look) canvas() *ui.Canvas {
	p := themePalette(l.theme).accented(l.accent)
	d := sketch{&ui.Canvas{W: previewW, H: previewH, Bg: p.line.String()}}
	x := func(panel int) int { return panel * (panelW + panelGap) }
	d.page(x(0), p, l.text, false, false)
	d.page(x(1), p, l.text, true, l.blur)
	d.dialog(x(1), p)
	d.standby(x(2), p, l)
	d.menu(x(3), p, l.icons)
	return d.c
}

// sketch is a canvas being drawn.
type sketch struct{ c *ui.Canvas }

func (d sketch) rect(x, y, w, h int, c rgb) {
	d.c.Ops = append(d.c.Ops, ui.DrawOp{Op: "rect", X: x, Y: y, W: w, H: h, Color: c.String(), Fill: true})
}

func (d sketch) dot(x, y int, c rgb) {
	d.c.Ops = append(d.c.Ops, ui.DrawOp{Op: "dot", X: x, Y: y, Color: c.String()})
}

func (d sketch) circle(x, y, r int, c rgb) {
	d.c.Ops = append(d.c.Ops, ui.DrawOp{Op: "circle", X: x, Y: y, R: r, Color: c.String(), Fill: true})
}

// disc fills a disc of radius r round (cx, cy) as the canvas fills a
// circle, but row by row in each row's colour and only inside the panel
// at x.
func (d sketch) disc(x, cx, cy, r int, color func(y int) rgb) {
	for y := max(cy-r, 0); y <= min(cy+r, previewH-1); y++ {
		dy := y - cy
		hw := int(math.Sqrt(float64(r*r + r - dy*dy)))
		if x0, x1 := max(cx-hw, x), min(cx+hw, x+panelW-1); x0 <= x1 {
			d.rect(x0, y, x1-x0+1, 1, color(y))
		}
	}
}

// status draws a panel's status bar: the time, and the battery at the end.
func (d sketch) status(x int, p palette) {
	d.rect(x, 0, panelW, 2, p.bar)
	d.rect(x+1, 0, 4, 1, p.fg)
	d.rect(x+panelW-4, 0, 3, 1, p.fg)
}

// page draws a list page in the panel at x: the status bar, the title and
// rows of text (taller with large text), the second focused with the
// accent's bar at its edge. Under a dialog the scrim dims it below the
// status bar or, with the blur, its text melts into what it is on, under
// a tint of the page.
func (d sketch) page(x int, p palette, text int, under, blur bool) {
	surface, mark := func(c rgb) rgb { return c }, func(c, _ rgb) rgb { return c }
	switch {
	case under && blur:
		surface = func(c rgb) rgb { return c.mix(p.bg, blurTint) }
		mark = func(c, on rgb) rgb { return c.mix(on, blurMelt).mix(p.bg, blurTint) }
	case under:
		surface = func(c rgb) rgb { return c.mix(rgb{}, dialogScrim) }
		mark = func(c, _ rgb) rgb { return c.mix(rgb{}, dialogScrim) }
	}
	d.status(x, p)
	d.rect(x, 2, panelW, 2, surface(p.title))
	d.rect(x+2, 2, 7, 1, mark(p.fg, p.title))
	th := 1 + text
	for i, y := 0, 4; y+4 <= previewH; i, y = i+1, y+4 {
		row := p.bg
		if i == 1 {
			row = p.focus
		}
		d.rect(x, y, panelW, 4, surface(row))
		if i == 1 {
			d.rect(x, y, 1, 4, mark(p.accent, row))
		}
		w := min([]int{9, 12, 7}[i%3]*(5+text)/5, panelW-3)
		d.rect(x+2, y+2-th/2, w, th, mark(p.fg, row))
	}
}

// dialog draws a dialog over the page in the panel at x: its edge, its
// title and text, Cancel and OK in the accent.
func (d sketch) dialog(x int, p palette) {
	d.rect(x+1, 4, panelW-2, 10, p.line)
	d.rect(x+2, 5, panelW-4, 8, p.sheet)
	d.rect(x+3, 6, 8, 1, p.fg)
	d.rect(x+3, 8, 10, 1, p.dim)
	d.rect(x+4, 10, 3, 1, p.fg)
	d.rect(x+9, 10, 5, 2, p.accent)
	d.rect(x+10, 10, 3, 1, p.bg)
}

// wallBand is the standby wallpaper without a photo at row y, in bands of
// two rows: the theme's gradient, its top colour alone, or the animated
// one as it starts.
func wallBand(p palette, kind string, y int) rgb {
	t := float32(y/2) / (previewH / 2)
	switch kind {
	case "solid":
		return p.idleTop
	case ui.AnimatedWallpaper:
		wave := 0.5 + 0.5*math.Cos(2*math.Pi*float64(t))
		return p.idleTop.mix(p.idleBottom, t).mix(p.accent, float32(wallTint*wave))
	}
	return p.idleTop.mix(p.idleBottom, t)
}

// photoBand is a photo at row y as the preview draws one, sky over hills,
// under the scrim the screen lays over a photo.
func photoBand(y int) rgb {
	t := float32(y/2) / (previewH / 2)
	c := hexRGB("#4f7db0").mix(hexRGB("#a9c4dc"), 1.6*t)
	if y >= previewH*5/8 {
		c = hexRGB("#4a6b3f").mix(hexRGB("#2c4226"), t)
	}
	return c.mix(rgb{}, 0.57-0.45*t)
}

// standby draws the standby screen in the panel at x: the wallpaper (the
// photo, the theme's gradient, one colour of it, or the animated one with
// its glow as it starts) and the clock in its style, white on a photo.
func (d sketch) standby(x int, p palette, l look) {
	photo := l.photo && l.wallpaper == ""
	band, fg, soft := func(y int) rgb { return wallBand(p, l.wallpaper, y) }, p.fg, p.dim
	if photo {
		band, fg, soft = photoBand, white, white
	}
	for y := 0; y < previewH; y += 2 {
		d.rect(x, y, panelW, 2, band(y))
	}
	if l.wallpaper == ui.AnimatedWallpaper && !photo {
		for k := 3; k >= 1; k-- {
			d.disc(x, x+panelW*4/5, previewH*9/20, (panelW*14*k+50)/100, func(y int) rgb {
				c := band(y)
				for range 4 - k {
					c = c.mix(p.accent, wallGlow)
				}
				return c
			})
		}
	}
	d.clock(x, p, l.clock, band, fg, soft, photo)
}

// clockGlyphs are 9:41, each digit three units wide and five high.
var clockGlyphs = []struct {
	dx   int
	rows [5]string
}{
	{2, [5]string{"###", "#.#", "###", "..#", "###"}},
	{6, [5]string{".", "#", ".", "#", "."}},
	{8, [5]string{"#.#", "#.#", "###", "..#", "..#"}},
	{12, [5]string{".#.", ".#.", ".#.", ".#.", ".#."}},
}

// digits draws 9:41 at row y of the panel at x.
func (d sketch) digits(x, y int, c rgb) {
	for _, g := range clockGlyphs {
		for j, row := range g.rows {
			for i := 0; i < len(row); {
				n := 0
				for i+n < len(row) && row[i+n] == '#' {
					n++
				}
				if n == 0 {
					i++
					continue
				}
				d.rect(x+g.dx+i, y+j, n, 1, c)
				i += n
			}
		}
	}
}

// clock draws the standby screen's clock in its style in the panel at x,
// the operator over it but with the time alone, the date under it (dim
// with the time alone): large digits, each digit on a card split across
// its middle, a dial at ten past ten with the accent at its centre, or
// the time alone a little lower.
func (d sketch) clock(x int, p palette, style string, band func(int) rgb, fg, soft rgb, photo bool) {
	if style != "minimal" {
		d.rect(x+5, 2, 7, 1, fg)
	}
	switch style {
	case "flip":
		card, split := p.card, p.bg
		if photo {
			card, split = band(6).mix(rgb{}, 0.45), rgb{}
		}
		for _, g := range clockGlyphs {
			if len(g.rows[0]) == 3 {
				d.rect(x+g.dx, 3, 3, 7, card)
			}
		}
		d.digits(x, 4, fg)
		for _, g := range clockGlyphs {
			if len(g.rows[0]) == 3 {
				d.rect(x+g.dx, 6, 3, 1, split)
			}
		}
	case "analog":
		d.disc(x, x+8, 7, 4, func(y int) rgb {
			if photo {
				return band(y).mix(rgb{}, 0.35)
			}
			return band(y).mix(fg, 0.08)
		})
		for _, at := range [][2]int{{8, 4}, {11, 7}, {8, 10}, {5, 7}, {7, 6}, {6, 6}, {9, 6}, {10, 5}} {
			d.dot(x+at[0], at[1], fg)
		}
		d.dot(x+8, 7, p.accent)
	case "minimal":
		d.digits(x, 5, fg)
	default:
		d.digits(x, 4, fg)
	}
	date := fg
	if style == "minimal" {
		date = soft
	}
	d.rect(x+4, 12, 9, 1, date)
}

// menu draws the main menu in the panel at x: four apps, the first
// focused (the accent's frame round the focus colour), the others on
// cards, their icons in the style and in the colours phone-paint gives
// the first of them.
func (d sketch) menu(x int, p palette, style string) {
	d.status(x, p)
	d.rect(x, 2, panelW, previewH-2, p.bg)
	for i, c := range []rgb{p.accent, p.ok, p.warn, hexRGB("#b07cff")} {
		cx, cy := x+1+8*(i%2), 2+7*(i/2)
		under := p.card
		if i == 0 {
			under = p.focus
			d.rect(cx, cy, 7, 7, p.accent)
		}
		d.rect(cx+1, cy+1, 5, 5, under)
		d.icon(cx+1, cy+1, style, c, under, p.bg)
	}
}

// icon draws an app's icon five units square at (x, y) on under: a square
// tile or a round one with its glyph in white, or the glyph in its colour
// (readable on the page) on a tint of it.
func (d sketch) icon(x, y int, style string, c, under, page rgb) {
	switch style {
	case "round":
		d.circle(x+2, y+2, 2, c)
		d.dot(x+2, y+2, white)
	case "tinted":
		d.rect(x, y, 5, 5, under.mix(c, iconTint))
		d.rect(x+1, y+1, 3, 3, readable(c, page, 3))
	default:
		d.rect(x, y, 5, 5, c)
		d.dot(x+2, y+2, white)
	}
}
