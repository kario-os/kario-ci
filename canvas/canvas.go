// Package canvas is the shell's cell buffer: a grid of terminal cells with
// truecolor attributes, correct handling of double-width (CJK) glyphs, and
// half-block pixel blitting for images and video.
package canvas

import (
	_ "embed"
	"sort"
	"strconv"
	"strings"

	"github.com/mattn/go-runewidth"
)

type RGB struct{ R, G, B uint8 }

type Style struct {
	FG, BG    RGB
	Bold, Dim bool
	Under     bool
	Italic    bool
}

type cell struct {
	r    rune
	cont bool // right half of a wide glyph
	st   Style
	mask bool // secure content: never exported in snapshots
}

type Canvas struct {
	W, H  int
	cells []cell
	Base  Style
}

var cond = func() *runewidth.Condition {
	c := runewidth.NewCondition()
	c.EastAsianWidth = false
	return c
}()

func RuneWidth(r rune) int { return cond.RuneWidth(r) }

func StringWidth(s string) int { return cond.StringWidth(s) }

func New(w, h int, base Style) *Canvas {
	c := &Canvas{W: w, H: h, cells: make([]cell, w*h), Base: base}
	c.Fill(0, 0, w, h, base)
	return c
}

// Clear blanks the canvas in base, as New leaves it.
func (c *Canvas) Clear(base Style) {
	c.Base = base
	c.Fill(0, 0, c.W, c.H, base)
}

// Reuse is New(w, h, base) made of old when old (which may be nil) holds
// that many cells; the caller must be done with old.
func Reuse(old *Canvas, w, h int, base Style) *Canvas {
	if old == nil || cap(old.cells) < w*h {
		return New(w, h, base)
	}
	old.W, old.H, old.cells = w, h, old.cells[:w*h]
	old.Clear(base)
	return old
}

func (c *Canvas) at(x, y int) *cell { return &c.cells[y*c.W+x] }

func (c *Canvas) Fill(x, y, w, h int, st Style) {
	for j := y; j < y+h; j++ {
		for i := x; i < x+w; i++ {
			c.put(i, j, ' ', st, false)
		}
	}
}

// put writes one narrow cell, breaking any wide glyph it overlaps.
func (c *Canvas) put(x, y int, r rune, st Style, mask bool) {
	if x < 0 || y < 0 || x >= c.W || y >= c.H {
		return
	}
	cl := c.at(x, y)
	if cl.cont && x > 0 {
		c.at(x-1, y).r = ' '
	}
	if !cl.cont && x+1 < c.W && c.at(x+1, y).cont {
		n := c.at(x+1, y)
		n.cont, n.r = false, ' '
	}
	*cl = cell{r: r, st: st, mask: mask}
}

// Text draws s starting at (x,y), clipped to maxW cells; returns cells used.
func (c *Canvas) Text(x, y int, s string, st Style, maxW int) int {
	used := 0
	for _, r := range s {
		if r == '\n' || r == '\t' {
			r = ' '
		}
		w := RuneWidth(r)
		if w == 0 {
			continue
		}
		if used+w > maxW || x+used+w > c.W {
			break
		}
		c.put(x+used, y, r, st, false)
		if w == 2 {
			c.put(x+used+1, y, ' ', st, false)
			c.at(x+used+1, y).cont = true
		}
		used += w
	}
	return used
}

// Restyle changes colors of a region without touching glyphs.
func (c *Canvas) Restyle(x, y, w int, f func(Style) Style) {
	if y < 0 || y >= c.H {
		return
	}
	for i := x; i < x+w && i < c.W; i++ {
		if i >= 0 {
			cl := c.at(i, y)
			cl.st = f(cl.st)
		}
	}
}

// Pixels blits an image of w x 2h pixels into w x h cells using upper
// half-block glyphs (two vertical pixels per cell).
func (c *Canvas) Pixels(x, y, w, h int, px func(i, j int) RGB, mask bool) {
	for j := 0; j < h; j++ {
		for i := 0; i < w; i++ {
			c.put(x+i, y+j, '▀', Style{FG: px(i, 2*j), BG: px(i, 2*j+1)}, mask)
		}
	}
}

// Mask marks cells secure content (what snapshots never show) as they are.
func (c *Canvas) Mask(x, y, w, h int) {
	for j := max(0, y); j < min(c.H, y+h); j++ {
		for i := max(0, x); i < min(c.W, x+w); i++ {
			c.at(i, j).mask = true
		}
	}
}

func (c *Canvas) Box(x, y, w, h int, st Style, double bool) {
	tl, tr, bl, br, hz, vt := '┌', '┐', '└', '┘', '─', '│'
	if double {
		tl, tr, bl, br, hz, vt = '╔', '╗', '╚', '╝', '═', '║'
	}
	c.Fill(x, y, w, h, st)
	for i := x + 1; i < x+w-1; i++ {
		c.put(i, y, hz, st, false)
		c.put(i, y+h-1, hz, st, false)
	}
	for j := y + 1; j < y+h-1; j++ {
		c.put(x, j, vt, st, false)
		c.put(x+w-1, j, vt, st, false)
	}
	c.put(x, y, tl, st, false)
	c.put(x+w-1, y, tr, st, false)
	c.put(x, y+h-1, bl, st, false)
	c.put(x+w-1, y+h-1, br, st, false)
}

// Blit copies another canvas into this one at (x,y).
func (c *Canvas) Blit(x, y int, o *Canvas) {
	for j := 0; j < o.H; j++ {
		for i := 0; i < o.W; i++ {
			if x+i < 0 || y+j < 0 || x+i >= c.W || y+j >= c.H {
				continue
			}
			*c.at(x+i, y+j) = *o.at(i, j)
		}
	}
}

func sgr(b *strings.Builder, st Style) {
	b.WriteString("\x1b[0")
	if st.Bold {
		b.WriteString(";1")
	}
	if st.Dim {
		b.WriteString(";2")
	}
	if st.Italic {
		b.WriteString(";3")
	}
	if st.Under {
		b.WriteString(";4")
	}
	b.WriteString(";38;2;")
	b.WriteString(strconv.Itoa(int(st.FG.R)) + ";" + strconv.Itoa(int(st.FG.G)) + ";" + strconv.Itoa(int(st.FG.B)))
	b.WriteString(";48;2;")
	b.WriteString(strconv.Itoa(int(st.BG.R)) + ";" + strconv.Itoa(int(st.BG.G)) + ";" + strconv.Itoa(int(st.BG.B)))
	b.WriteByte('m')
}

// ANSI renders the canvas as truecolor escape sequences, one line per row.
func (c *Canvas) ANSI() string { return c.ansi(false) }

// ANSIMasked is ANSI with secure cells blanked, for screenshots.
func (c *Canvas) ANSIMasked() string { return c.ansi(true) }

var maskStyle = Style{FG: RGB{90, 90, 90}, BG: RGB{40, 40, 40}}

func (c *Canvas) ansi(mask bool) string {
	var b strings.Builder
	b.Grow(c.W * c.H * 8)
	for y := 0; y < c.H; y++ {
		var last *Style
		for x := 0; x < c.W; x++ {
			cl := c.at(x, y)
			if cl.cont {
				continue
			}
			st, r := cl.st, cl.r
			if mask && cl.mask {
				st, r = maskStyle, '▒'
			}
			if last == nil || *last != st {
				sgr(&b, st)
				last = &st
			}
			b.WriteRune(r)
		}
		b.WriteString("\x1b[0m")
		if y < c.H-1 {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// Plain renders glyphs only, with secure cells masked; used for snapshots and
// automated tests, which therefore can never capture a payment code.
func (c *Canvas) Plain() string {
	var b strings.Builder
	for y := 0; y < c.H; y++ {
		var line strings.Builder
		for x := 0; x < c.W; x++ {
			cl := c.at(x, y)
			if cl.cont {
				continue
			}
			if cl.mask {
				line.WriteRune('▒')
			} else {
				line.WriteRune(cl.r)
			}
		}
		b.WriteString(strings.TrimRight(line.String(), " "))
		b.WriteByte('\n')
	}
	return b.String()
}

//go:embed no-line-start.txt
var noLineStartFile string

//go:embed no-line-end.txt
var noLineEndFile string

// noLineStart: no-line-start.txt lists the closing punctuation, full-width
// and ASCII, that Chinese typesetting (kinsoku: GB/T 15834-2011 §5.1, W3C
// clreq) does not allow at the start of a line; noLineEnd, from
// no-line-end.txt, the opening punctuation it does not allow at the end of
// one. phone-paint and phone-rescue break lines by the same lists
// (paint/src/canvas.rs, cmd/phone-rescue/font.go).
var (
	noLineStart = strings.TrimSpace(noLineStartFile)
	noLineEnd   = strings.TrimSpace(noLineEndFile)
)

// doubled: a dash or an ellipsis of two is never broken.
const doubled = "\u2014\u2015\u2026\u22ef"

// NoLineStart reports closing punctuation that Chinese typesetting (kinsoku)
// does not allow at the start of a line.
func NoLineStart(r rune) bool {
	return strings.ContainsRune(noLineStart, r)
}

// apart reports whether the marks let a line break between a and b: not
// before a space or closing punctuation, after opening punctuation or
// inside a doubled dash or ellipsis.
func apart(a, b rune) bool {
	return b != ' ' && !NoLineStart(b) && !strings.ContainsRune(noLineEnd, a) && !(a == b && strings.ContainsRune(doubled, a))
}

// Breaks reports whether a line may break between a and b: after a space or
// beside a wide (CJK) character, but not before closing punctuation, after
// opening punctuation or inside a doubled dash or ellipsis. Latin words and
// numbers stay whole.
func Breaks(a, b rune) bool {
	return apart(a, b) && (a == ' ' || RuneWidth(a) == 2 || RuneWidth(b) == 2)
}

// Cut is where run, a word with no break that does not fit on its line
// before next, is cut: the last place the marks allow (apart) whose rest
// of the run fits in room cells, so a closing mark takes the word's last
// characters down rather than start the next line alone; len(run) where
// there is none.
func Cut(run []rune, next rune, room int) int {
	return cutBy(run, next, room, RuneWidth)
}

func cutBy(run []rune, next rune, room int, width func(rune) int) int {
	w := 0
	for i := len(run); i > 0; i-- {
		b := next
		if i < len(run) {
			b = run[i]
			w += width(b)
		}
		if w > room {
			break
		}
		if apart(run[i-1], b) {
			return i
		}
	}
	return len(run)
}

// Wrap breaks s into lines of at most w cells where Breaks allows, dropping
// the spaces at a break. What does not fit goes to the next line from the
// last break, so a closing mark takes the character before it along and an
// opening mark goes down with the character after it; a run with no break
// that does not fit (a long word) is cut where Cut says.
func Wrap(s string, w int) []string {
	return wrapBy(s, w, RuneWidth, StringWidth)
}

// wrapBy is Wrap with a character's width and a string's (measure) as
// given.
func wrapBy(s string, w int, width func(rune) int, measure func(string) int) []string {
	if w <= 0 {
		return nil
	}
	var lines []string
	for _, para := range strings.Split(s, "\n") {
		var cur []rune
		// cut: where in cur the last break is (0: none); drop: a space
		// that did not fit broke the line, so the spaces after it go.
		cw, cut, drop := 0, 0, false
		down := func(at int) {
			rest := append([]rune(nil), cur[at:]...)
			lines = append(lines, strings.TrimRight(string(cur[:at]), " "))
			cur, cw, cut = rest, measure(string(rest)), 0
		}
		for _, r := range para {
			if drop && r == ' ' {
				continue
			}
			drop = false
			rw := width(r)
			can := len(cur) > 0 && Breaks(cur[len(cur)-1], r)
			if cw+rw > w && len(cur) > 0 {
				if r == ' ' {
					lines, cur, cw, cut, drop = append(lines, string(cur)), nil, 0, 0, true
					continue
				}
				switch {
				case can:
					down(len(cur))
				case cut > 0:
					down(cut)
				default:
					down(cutBy(cur, r, w-rw, width))
				}
				if cw+rw > w && len(cur) > 0 {
					down(cutBy(cur, r, w-rw, width))
				}
			} else if can {
				cut = len(cur)
			}
			cur = append(cur, r)
			cw += rw
		}
		lines = append(lines, string(cur))
	}
	return lines
}

// The characters a quoted text stands for while its line is broken
// (WrapQuote): from quotedWide one breaking as a wide character does,
// from quotedNarrow one breaking as a Latin one.
const (
	quotedWide   = 0x3f000
	quotedNarrow = 0xf0000
	quotedMax    = 256
)

func quotedUnit(r rune) int {
	for _, base := range []rune{quotedWide, quotedNarrow} {
		if r >= base && r < base+quotedMax {
			return int(r - base)
		}
	}
	return -1
}

// WrapQuote is line, quoting apps' or the store's texts (spans: the
// characters [from, to) of each), broken as Wrap breaks a line into lines
// of at most w cells, but never inside a quoted text or at its start: each
// line after the first starts with the system's own characters. A quoted
// text goes down with what no break may part from it (at least the
// character before it, the marks round it); where that does not fit on a
// line, the text is cut in its middle, its end kept, taking along what
// comes before it from the line's start where that is at most half a line,
// so a label such as "Source:" stays beside it. nil where the spans do
// not fit line or a cut leaves no room: the line is then shown on one
// line, as one without spans. phone-paint's wrap_quote_by.
func WrapQuote(line string, spans [][2]int, w int) []string {
	chars := []rune(line)
	n := len(chars)
	var ss [][2]int
	for _, s := range spans {
		if s[0] < s[1] {
			ss = append(ss, s)
		}
	}
	sort.Slice(ss, func(i, j int) bool { return ss[i][0] < ss[j][0] || ss[i][0] == ss[j][0] && ss[i][1] < ss[j][1] })
	if len(ss) == 0 || w <= 0 {
		return nil
	}
	for i, s := range ss {
		if s[0] < 0 || s[1] > n || i > 0 && s[0] < ss[i-1][1] {
			return nil
		}
	}
	for _, r := range chars {
		if r == '\n' || quotedUnit(r) >= 0 {
			return nil
		}
	}
	type unit struct {
		a, b  int
		spans [][2]int
	}
	var units []unit
	for _, s := range ss {
		a := max(s[0]-1, 0)
		for a > 0 && !Breaks(chars[a-1], chars[a]) {
			a--
		}
		b := s[1]
		for b < n && chars[b] != ' ' && !Breaks(chars[b-1], chars[b]) {
			b++
		}
		if k := len(units) - 1; k >= 0 && a < units[k].b {
			units[k].b = max(units[k].b, b)
			units[k].spans = append(units[k].spans, s)
			continue
		}
		units = append(units, unit{a, b, [][2]int{s}})
	}
	widthOf := func(rs ...[]rune) int {
		sum := 0
		for _, p := range rs {
			for _, r := range p {
				sum += RuneWidth(r)
			}
		}
		return sum
	}
	for k, u := range units {
		if widthOf(chars[u.a:u.b]) > w && 2*widthOf(chars[:u.a]) <= w {
			var inner [][2]int
			for _, v := range units[:k+1] {
				inner = append(inner, v.spans...)
			}
			units = append([]unit{{0, u.b, inner}}, units[k+1:]...)
			break
		}
	}
	if len(units) > quotedMax {
		return nil
	}
	shown, widths := make([]string, len(units)), make([]int, len(units))
	for k, u := range units {
		var parts [][]rune
		var quoted []int
		at := u.a
		for _, s := range u.spans {
			parts = append(parts, chars[at:s[0]])
			quoted = append(quoted, len(parts))
			parts = append(parts, chars[s[0]:s[1]])
			at = s[1]
		}
		parts = append(parts, chars[at:u.b])
		for widthOf(parts...) > w {
			i := quoted[0]
			for _, q := range quoted {
				if widthOf(parts[q]) > widthOf(parts[i]) {
					i = q
				}
			}
			p := parts[i]
			room := w - (widthOf(parts...) - widthOf(p)) - RuneWidth('…')
			tail, tw := 0, 0
			for j := len(p) - 1; j >= 0; j-- {
				if tail > 0 && float64(tw+RuneWidth(p[j])) > float64(room)*0.6 {
					break
				}
				tw += RuneWidth(p[j])
				tail++
			}
			head, hw := 0, 0
			for _, r := range p[:len(p)-tail] {
				if hw+RuneWidth(r)+tw > room {
					break
				}
				hw += RuneWidth(r)
				head++
			}
			if head == 0 || head+tail >= len(p) {
				return nil
			}
			parts[i] = append(append(append([]rune(nil), p[:head]...), '…'), p[len(p)-tail:]...)
		}
		var b strings.Builder
		for _, p := range parts {
			b.WriteString(string(p))
		}
		shown[k], widths[k] = b.String(), widthOf(parts...)
	}
	var marked []rune
	at := 0
	for k, u := range units {
		marked = append(marked, chars[at:u.a]...)
		base := rune(quotedNarrow)
		if RuneWidth(chars[u.a]) == 2 {
			base = quotedWide
		}
		marked = append(marked, base+rune(k))
		at = u.b
	}
	marked = append(marked, chars[at:]...)
	width := func(r rune) int {
		if k := quotedUnit(r); k >= 0 {
			return widths[k]
		}
		return RuneWidth(r)
	}
	lines := wrapBy(string(marked), w, width, func(s string) int {
		n := 0
		for _, r := range s {
			n += width(r)
		}
		return n
	})
	for i, l := range lines {
		var b strings.Builder
		for _, r := range l {
			if k := quotedUnit(r); k >= 0 {
				b.WriteString(shown[k])
			} else {
				b.WriteRune(r)
			}
		}
		lines[i] = b.String()
	}
	return lines
}

// Truncate clips s to w cells, adding an ellipsis when clipped.
func Truncate(s string, w int) string {
	if StringWidth(s) <= w {
		return s
	}
	var b strings.Builder
	used := 0
	for _, r := range s {
		rw := RuneWidth(r)
		if used+rw > w-1 {
			break
		}
		b.WriteRune(r)
		used += rw
	}
	return b.String() + "…"
}
