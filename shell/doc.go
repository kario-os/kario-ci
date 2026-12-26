package shell

import (
	"fmt"
	"slices"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	gtext "github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/ui"
)

// Markdown documents are rendered by the system, not by a browser: the same
// node shows up as styled text here and as rich layout in a pixel renderer.

type srune struct {
	r  rune
	st cv.Style
}

type docLink struct {
	text, url string
}

type docResult struct {
	lines [][]srune
	links []docLink
	wide  []docWide
}

var (
	md = goldmark.New(goldmark.WithExtensions(extension.GFM),
		goldmark.WithParserOptions(parser.WithInlineParsers(util.Prioritized(mathParser{}, 500))))
	colCode   = cv.RGB{232, 182, 120}
	colMath   = cv.RGB{140, 200, 235}
	colCodeBG = cv.RGB{34, 36, 46}
	colQuote  = cv.RGB{150, 155, 170}
)

var kindMath = ast.NewNodeKind("Math")

type mathSpan struct {
	ast.BaseInline
	tex string
}

func (n *mathSpan) Kind() ast.NodeKind         { return kindMath }
func (n *mathSpan) Dump(src []byte, level int) { ast.DumpHelper(n, src, level, nil, nil) }

// mathParser takes $…$ as inline math with pandoc's rules, so prices stay
// text: no space after the opening $, none before the closing one, and the
// closing $ is not followed by a digit. $$ is left to the paragraph.
type mathParser struct{}

func (mathParser) Trigger() []byte { return []byte{'$'} }

func (mathParser) Parse(parent ast.Node, block gtext.Reader, pc parser.Context) ast.Node {
	line, _ := block.PeekLine()
	if len(line) < 3 || line[1] == ' ' || line[1] == '$' {
		return nil
	}
	for i := 2; i < len(line) && line[i] != '\n'; i++ {
		if line[i] == '\\' {
			i++
			continue
		}
		if line[i] == '$' && line[i-1] != ' ' && (i+1 >= len(line) || line[i+1] < '0' || line[i+1] > '9') {
			block.Advance(i + 1)
			return &mathSpan{tex: string(line[1:i])}
		}
	}
	return nil
}

// displayMath returns the formula of a $$…$$ paragraph.
func displayMath(n ast.Node, src []byte) (string, bool) {
	var b strings.Builder
	for i := 0; i < n.Lines().Len(); i++ {
		seg := n.Lines().At(i)
		b.Write(seg.Value(src))
	}
	t := strings.TrimSpace(b.String())
	if len(t) < 5 || !strings.HasPrefix(t, "$$") || !strings.HasSuffix(t, "$$") {
		return "", false
	}
	return t[2 : len(t)-2], true
}

func (r *docRenderer) formula(tex string, prefix, cont []srune) {
	sty := cv.Style{FG: colMath, BG: colBG, Italic: true}
	for _, part := range strings.Split(texToUnicode(tex), "; ") {
		p := append(append([]srune{}, prefix...), runesOf("  ", stBase)...)
		r.wrap(runesOf(part, sty), p, append(append([]srune{}, cont...), runesOf("  ", stBase)...))
		prefix = cont
	}
}

type docRenderer struct {
	src   []byte
	w     int
	pan   bool
	lines [][]srune
	links []docLink
	wide  []docWide
}

func runesOf(s string, st cv.Style) []srune {
	out := make([]srune, 0, len(s))
	for _, r := range s {
		out = append(out, srune{r, st})
	}
	return out
}

func renderDoc(text string, w int) *docResult { return layDoc(text, w, false) }

// layDoc is renderDoc with, when pan, diagrams and tables too wide drawn
// whole for ← → to move (docpan.go) instead of shown as their source or
// first columns.
func layDoc(text string, w int, pan bool) *docResult {
	r := &docRenderer{src: []byte(text), w: w, pan: pan}
	root := md.Parser().Parse(gtext.NewReader(r.src))
	first := true
	for n := root.FirstChild(); n != nil; n = n.NextSibling() {
		if !first {
			r.lines = append(r.lines, nil)
		}
		first = false
		r.block(n, nil, nil)
	}
	return &docResult{lines: r.lines, links: r.links, wide: r.wide}
}

// links extracts link targets without laying out, for building actions.
func docLinks(text string) []docLink {
	return renderDoc(text, 80).links
}

// nest is prefix indented by add, while that stays within half the width:
// deeper lists and quotes line up with the last level shown, so a page of
// a thousand nested quotes costs no more to lay out than one of a few.
func (r *docRenderer) nest(prefix, add []srune) []srune {
	if cv.StringWidth(string(plain(prefix)))+cv.StringWidth(string(plain(add))) > r.w/2 {
		return prefix
	}
	return append(append([]srune{}, prefix...), add...)
}

func (r *docRenderer) block(n ast.Node, prefix, cont []srune) {
	switch b := n.(type) {
	case *ast.Heading:
		hs := bold(stBase)
		if b.Level == 1 {
			hs.FG = colAccent
		} else if b.Level >= 3 {
			hs.FG = cv.RGB{200, 205, 220}
		}
		mark := strings.Repeat("#", b.Level) + " "
		r.wrap(r.inline(b, hs), append(append([]srune{}, prefix...), runesOf(mark, st(colDim, colBG))...), cont)
	case *ast.Paragraph, *ast.TextBlock:
		if tex, ok := displayMath(n, r.src); ok {
			r.formula(tex, prefix, cont)
			return
		}
		r.wrap(r.inline(n, stBase), prefix, cont)
	case *ast.List:
		i := b.Start
		if i == 0 {
			i = 1
		}
		for item := b.FirstChild(); item != nil; item = item.NextSibling() {
			marker := "• "
			if b.IsOrdered() {
				marker = fmt.Sprintf("%d. ", i)
				i++
			}
			mark := runesOf(marker, st(colAccent, colBG))
			mp := append(append([]srune{}, cont...), mark...)
			pad := r.nest(cont, runesOf(strings.Repeat(" ", cv.StringWidth(marker)), stBase))
			if item == b.FirstChild() {
				// A first item goes on its parent's first line, after the
				// parent's markers. Once those reach past the indentation
				// under them (nest stopped it), deeper first items add no
				// marker there: their text lines up with the last one shown.
				mp = append(append([]srune{}, prefix...), mark...)
				if cv.StringWidth(string(plain(prefix))) > cv.StringWidth(string(plain(cont))) {
					mp = r.nest(prefix, mark)
				}
			}
			firstChild := true
			for c := item.FirstChild(); c != nil; c = c.NextSibling() {
				if firstChild {
					r.block(c, mp, pad)
				} else {
					r.block(c, pad, pad)
				}
				firstChild = false
			}
		}
	case *ast.Blockquote:
		bar := runesOf("│ ", st(colDim, colBG))
		p, c := r.nest(prefix, bar), r.nest(cont, bar)
		firstChild := true
		for ch := b.FirstChild(); ch != nil; ch = ch.NextSibling() {
			if !firstChild {
				r.lines = append(r.lines, c)
			}
			r.block(ch, p, c)
			p, firstChild = c, false
		}
	case *ast.FencedCodeBlock, *ast.CodeBlock:
		code := st(colCode, colCodeBG)
		if fb, ok := b.(*ast.FencedCodeBlock); ok && string(fb.Language(r.src)) == "mermaid" {
			var src strings.Builder
			for i := 0; i < n.Lines().Len(); i++ {
				seg := n.Lines().At(i)
				src.Write(seg.Value(r.src))
			}
			avail := r.w - cv.StringWidth(string(plain(prefix)))
			art, note := renderMermaid(src.String(), avail, r.pan)
			if note != "" {
				r.wrap(runesOf(note, st(colDim, colBG)), prefix, cont)
				prefix = cont
			}
			if art != nil {
				if room := r.w - cv.StringWidth(string(plain(prefix))); art.width > room {
					r.wide = append(r.wide, docWide{first: len(r.lines), n: len(art.lines), pre: len(prefix), width: art.width, avail: room})
				}
				for _, l := range art.lines {
					r.lines = append(r.lines, append(append([]srune{}, prefix...), l...))
					prefix = cont
				}
				return
			}
		}
		var lx *lexer
		if fb, ok := b.(*ast.FencedCodeBlock); ok {
			lang := string(fb.Language(r.src))
			if lang == "math" {
				var src strings.Builder
				for i := 0; i < n.Lines().Len(); i++ {
					seg := n.Lines().At(i)
					src.WriteString(strings.TrimRight(string(seg.Value(r.src)), "\n") + " \\\\ ")
				}
				r.formula(strings.TrimSuffix(strings.TrimSpace(src.String()), "\\\\"), prefix, cont)
				return
			}
			if lang != "" {
				r.wrap(runesOf(lang, st(colDim, colBG)), prefix, cont)
				prefix = cont
			}
			lx = lexerFor(lang)
		}
		inBlock := false
		lines := n.Lines()
		for i := 0; i < lines.Len(); i++ {
			seg := lines.At(i)
			s := strings.TrimRight(string(seg.Value(r.src)), "\n")
			s = strings.ReplaceAll(s, "\t", "    ")
			rs := runesOf(" "+s, code)
			if lx != nil {
				rs = append(runesOf(" ", code), lx.highlight(s, &inBlock, colCodeBG)...)
			}
			r.wrapCode(rs, prefix, cont, code)
			prefix = cont
		}
	case *ast.ThematicBreak:
		used := cv.StringWidth(string(plain(prefix)))
		r.lines = append(r.lines, append(append([]srune{}, prefix...), runesOf(strings.Repeat("─", max(0, r.w-used)), st(colDim, colBG))...))
	case *east.Table:
		r.table(b, prefix)
	case *ast.HTMLBlock:
		lines := n.Lines()
		for i := 0; i < lines.Len(); i++ {
			seg := lines.At(i)
			r.wrap(runesOf(strings.TrimRight(string(seg.Value(r.src)), "\n"), st(colDim, colBG)), prefix, cont)
			prefix = cont
		}
	default:
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			r.block(c, prefix, cont)
			prefix = cont
		}
	}
}

func cvTruncate(s string, w int) string { return cv.Truncate(s, w) }

func plain(rs []srune) []rune {
	out := make([]rune, len(rs))
	for i, x := range rs {
		out[i] = x.r
	}
	return out
}

func isASCIIWord(r rune) bool { return r < 128 && r != ' ' }

// inline flattens inline content into styled runes.
func (r *docRenderer) inline(n ast.Node, base cv.Style) []srune {
	var out []srune
	var walk func(n ast.Node, sty cv.Style)
	walk = func(n ast.Node, sty cv.Style) {
		dim := st(colDim, sty.BG)
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			switch x := c.(type) {
			case *ast.Text:
				text := x.Segment.Value(r.src)
				// Outside code, a backslash before a punctuation mark only
				// keeps it from being markup (CommonMark's backslash escapes):
				// the segment still holds it.
				if _, code := n.(*ast.CodeSpan); !code {
					text = util.UnescapePunctuations(text)
				}
				out = append(out, runesOf(string(text), sty)...)
				if x.HardLineBreak() {
					out = append(out, srune{'\n', sty})
				} else if x.SoftLineBreak() && len(out) > 0 && isASCIIWord(out[len(out)-1].r) {
					out = append(out, srune{' ', sty})
				}
			case *ast.String:
				out = append(out, runesOf(string(x.Value), sty)...)
			case *mathSpan:
				m := sty
				m.FG, m.Italic = colMath, true
				out = append(out, runesOf(texToUnicode(x.tex), m)...)
			case *ast.Emphasis:
				s := sty
				if x.Level >= 2 {
					s.Bold = true
				} else {
					s.Italic = true
				}
				walk(x, s)
			case *ast.CodeSpan:
				s := sty
				s.FG, s.BG = colCode, colCodeBG
				walk(x, s)
			case *ast.Link:
				s := sty
				s.FG, s.Under = colAccent, true
				start := len(out)
				walk(x, s)
				r.links = append(r.links, docLink{text: string(plain(out[start:])), url: string(x.Destination)})
				out = append(out, runesOf(fmt.Sprintf("[%d]", len(r.links)), dim)...)
			case *ast.AutoLink:
				s := sty
				s.FG, s.Under = colAccent, true
				label := string(x.Label(r.src))
				out = append(out, runesOf(label, s)...)
				r.links = append(r.links, docLink{text: label, url: string(x.URL(r.src))})
				out = append(out, runesOf(fmt.Sprintf("[%d]", len(r.links)), dim)...)
			case *ast.Image:
				alt := strings.TrimSpace(string(plain(r.inline(x, sty))))
				out = append(out, runesOf(tr.T("[Image: %s]", alt), dim)...)
			case *east.Strikethrough:
				s := sty
				s.Dim = true
				walk(x, s)
			case *east.TaskCheckBox:
				box := "☐ "
				if x.IsChecked {
					box = "☑ "
				}
				out = append(out, runesOf(box, st(colAccent, sty.BG))...)
			case *ast.RawHTML:
				for i := 0; i < x.Segments.Len(); i++ {
					seg := x.Segments.At(i)
					out = append(out, runesOf(string(seg.Value(r.src)), dim)...)
				}
			default:
				walk(c, sty)
			}
		}
	}
	walk(n, base)
	return out
}

// wrap lays runes into lines of r.w cells, breaking them as cv.Wrap does
// (where cv.Breaks allows, a line break ending a line and a tab laid out
// as the space Text draws).
func (r *docRenderer) wrap(rs []srune, prefix, cont []srune) {
	start := len(r.lines)
	line := append([]srune{}, prefix...)
	lo := len(prefix)
	width := cv.StringWidth(string(plain(prefix)))
	contW := cv.StringWidth(string(plain(cont)))
	// cut: where in line the last break is (0: none); drop: a space that
	// did not fit broke the line, so the spaces after it go.
	cut, drop := 0, false
	flush := func() {
		r.lines = append(r.lines, line)
		line, lo, width, cut = append([]srune{}, cont...), len(cont), contW, 0
	}
	// down ends the line before line[at] and starts the next with the rest
	// (not before all the line holds: cv.Cut found no cut before a skin
	// tone).
	down := func(at int) {
		if at == lo && len(line) > lo {
			return
		}
		carry := append([]srune{}, line[at:]...)
		line = line[:at]
		for len(line) > lo && line[len(line)-1].r == ' ' {
			line = line[:len(line)-1]
		}
		flush()
		for _, c := range carry {
			line = append(line, c)
			width += cv.RuneWidth(c.r)
		}
	}
	for _, x := range rs {
		if cv.LineBreak(x.r) {
			flush()
			drop = false
			continue
		}
		if x.r == '\t' {
			x.r = ' '
		}
		if drop && x.r == ' ' {
			continue
		}
		drop = false
		rw := cv.RuneWidth(x.r)
		can := len(line) > lo && cv.Breaks(line[len(line)-1].r, x.r)
		if width+rw > r.w {
			if x.r == ' ' {
				flush()
				drop = true
				continue
			}
			switch {
			case can:
				down(len(line))
			case cut > lo:
				down(cut)
			default:
				down(lo + cv.Cut(plain(line[lo:]), x.r, r.w-contW-rw))
			}
			if width+rw > r.w && len(line) > lo {
				down(lo + cv.Cut(plain(line[lo:]), x.r, r.w-contW-rw))
			}
		} else if can {
			cut = len(line)
		}
		line = append(line, x)
		width += rw
	}
	if len(line) > lo || len(r.lines) == start {
		r.lines = append(r.lines, line)
	}
}

func (r *docRenderer) wrapCode(rs []srune, prefix, cont []srune, code cv.Style) {
	line := append([]srune{}, prefix...)
	width := cv.StringWidth(string(plain(prefix)))
	pad := func() {
		for ; width < r.w; width++ {
			line = append(line, srune{' ', code})
		}
	}
	for _, x := range rs {
		rw := cv.RuneWidth(x.r)
		if width+rw > r.w {
			pad()
			r.lines = append(r.lines, line)
			line = append([]srune{}, cont...)
			width = cv.StringWidth(string(plain(cont)))
		}
		line = append(line, x)
		width += rw
	}
	pad()
	r.lines = append(r.lines, line)
}

func (r *docRenderer) table(t *east.Table, prefix []srune) {
	var rows [][]string
	header := 0
	for row := t.FirstChild(); row != nil; row = row.NextSibling() {
		var cells []string
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			cells = append(cells, strings.TrimSpace(string(plain(r.inline(cell, stBase)))))
		}
		if _, ok := row.(*east.TableHeader); ok {
			header = len(rows) + 1
		}
		rows = append(rows, cells)
	}
	if len(rows) == 0 {
		return
	}
	ncol := 0
	for _, row := range rows {
		ncol = max(ncol, len(row))
	}
	widths := make([]int, ncol)
	for _, row := range rows {
		for i, c := range row {
			widths[i] = max(widths[i], cv.StringWidth(c))
		}
	}
	room := r.w - cv.StringWidth(string(plain(prefix)))
	fit := slices.Clone(widths)
	for total(fit) > room-3*(ncol-1) {
		wi := 0
		for i := range fit {
			if fit[i] > fit[wi] {
				wi = i
			}
		}
		if fit[wi] <= 2 {
			break
		}
		fit[wi]--
	}
	// Too wide even at two cells a column, the table keeps each column's
	// width, up to what one stop of the window shows whole, for ← → to
	// move (docpan.go); where they cannot, the columns that fit are shown
	// and a last … column stands for the rest.
	shown, more, pan := ncol, false, false
	if total(fit) <= room-3*(ncol-1) {
		widths = fit
	} else {
		most := max(1, room-panStep(room)+1)
		for i := range widths {
			widths[i] = min(widths[i], most)
		}
		if pan = r.pan && room > 0; pan {
			r.wrap(runesOf(tr.T("(The table is %d characters wide: ← → move it)", total(widths)+3*(ncol-1)), st(colDim, colBG)), prefix, prefix)
		} else {
			shown = 0
			for used := 1; shown < ncol && used+widths[shown]+3 <= room; shown++ {
				used += widths[shown] + 3
			}
			if shown == 0 && ncol > 0 {
				shown, widths[0] = 1, max(1, room-4)
			}
			more = shown < ncol
		}
	}
	first := len(r.lines)
	sep := runesOf(" │ ", st(colDim, colBG))
	for ri, row := range rows {
		line := append([]srune{}, prefix...)
		s := stBase
		if ri < header {
			s = bold(stBase)
		}
		for i := 0; i < shown; i++ {
			c := ""
			if i < len(row) {
				c = row[i]
			}
			c = cv.Truncate(c, widths[i])
			line = append(line, runesOf(c+strings.Repeat(" ", widths[i]-cv.StringWidth(c)), s)...)
			if i < shown-1 || more {
				line = append(line, sep...)
			}
		}
		if more {
			line = append(line, runesOf("…", st(colDim, colBG))...)
		}
		r.lines = append(r.lines, line)
		if ri == header-1 {
			var u []srune
			u = append(u, prefix...)
			for i := 0; i < shown; i++ {
				u = append(u, runesOf(strings.Repeat("─", widths[i]), st(colDim, colBG))...)
				if i < shown-1 || more {
					u = append(u, runesOf("─┼─", st(colDim, colBG))...)
				}
			}
			if more {
				u = append(u, runesOf("─", st(colDim, colBG))...)
			}
			r.lines = append(r.lines, u)
		}
	}
	if pan {
		r.wide = append(r.wide, docWide{first: first, n: len(r.lines) - first, pre: len(prefix), width: total(widths) + 3*(ncol-1), avail: room})
	}
}

func total(ws []int) int {
	s := 0
	for _, w := range ws {
		s += w
	}
	return s
}

// laidDoc is layDoc, cached: the text layout and the pixel renderer's lay
// out the same document at their own widths, frame after frame.
func (c *Core) laidDoc(text string, w int, pan bool) *docResult {
	key := fmt.Sprintf("%d\x00%t\x00%s", w, pan, text)
	res := c.docCache[key]
	if res == nil {
		if len(c.docCache) > 64 {
			c.docCache = map[string]*docResult{}
		}
		res = layDoc(text, w, pan)
		c.docCache[key] = res
	}
	return res
}

func (c *Core) drawDoc(v *View, n *ui.Node, W int, focused bool) *cv.Canvas {
	res := c.laidDoc(n.Text, W-3, docPans(v, n))
	b := cv.New(W, max(1, len(res.lines)), stBase)
	for y := range res.lines {
		x := 2
		for _, sr := range res.shown(y, v.pan) {
			x += b.Text(x, y, string(sr.r), sr.st, W-x)
		}
	}
	if focused {
		for y := 0; y < b.H; y++ {
			b.Text(0, y, "▌", st(colAccent, colBG), 1)
		}
	}
	return b
}
