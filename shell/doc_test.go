package shell

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	cv "github.com/kario-os/kario/canvas"
)

func docText(res *docResult) []string {
	var out []string
	for _, l := range res.lines {
		out = append(out, strings.TrimRight(string(plain(l)), " "))
	}
	return out
}

// A document's paragraph breaks where the text renderer's other text does
// (canvas.Wrap), which phone-paint shows as laid out here: not before a
// closing mark (even after another one), after an opening mark, inside a
// doubled dash, or inside a Latin word that follows a Han character; a
// word that fills its line or is longer than one gives a closing mark
// after it its last characters (a web page's site and the full-width
// colon after it, a word before a full stop or a closing parenthesis); a
// variation selector, a joiner, a keycap or a skin tone stays with the
// character before it; a tab breaks as the space Text draws for it and a
// line break other than LF (U+2028, U+2029) ends a line. Before, a tab
// was no break and U+2028 stayed in the line.
func TestDocBreaksAsWrapDoes(t *testing.T) {
	// H a Han character, P the ideographic full stop, L and R the curly
	// double quotes, D the em dash, ( and ) the full-width parentheses.
	zh := strings.NewReplacer("H", "\u4e2d", "P", "\u3002", "L", "\u201c", "R", "\u201d", "D", "\u2014",
		"(", "\uff08", ")", "\uff09").Replace
	for _, c := range []struct {
		text string
		w    int
	}{
		{"HHHLHPRHH", 11}, {"HHHHHLHR", 11}, {"HHHHDDHH", 9}, {"HHkario", 6}, {"HH abc HHHHHHPR", 12},
		{"HHHHHHHHH phone-test-other.localhost:40179\uff1a", 32}, {"abcdefghijklmnopqrstP", 10}, {"(abcdefghijklmnopqr)", 10},
		{"\u300c\u56fd\u2b50\ufe0f\u300d", 6}, {"H\U0001F43B\u200d\u2744\ufe0fP", 5}, {"abcdefgh\u2764\ufe0fP", 9},
		{"abcdefgh1\ufe0f\u20e3P", 9}, {"HHH\U0001F44D\U0001F3FDP", 8}, {"HHH\U0001F44D\U0001F3FD", 3},
		{"lunch\tat noon,\tthen a walk", 10}, {"one\u2028two\u2029three four", 9}, {"HH\tHH\u2028HHHH", 6},
	} {
		s := zh(c.text)
		got, want := docText(renderDoc(s, c.w)), cv.Wrap(s, c.w)
		if !slices.Equal(got, want) {
			t.Errorf("%s in %d columns: got %q, want %q", c.text, c.w, got, want)
		}
		for _, l := range got {
			if r := []rune(l); len(r) > 0 && cv.NoLineStart(r[0]) {
				t.Errorf("%s in %d columns: line %q starts with a closing mark or the rest of an emoji sequence", c.text, c.w, l)
			}
		}
	}
}

// Lists nested past half the width stay within it: a first item goes on
// its parent's first line, after the parent's markers, and that line stops
// growing where the indentation under it does, whatever the item holds
// (an empty heading, a word) and whatever the markers (bar-t9's 32 and 37
// columns too). The text is all still there.
func TestDocDeepListsFit(t *testing.T) {
	for _, w := range []int{32, 37, 48, 61} {
		for _, marker := range []string{"* ", "- ", "1. ", "* > "} {
			for _, text := range []string{"#", "##", "x", "deep words here"} {
			depths:
				for depth := 1; depth <= w+2; depth++ {
					chain := strings.Repeat(marker, depth) + text
					docs := []string{chain}
					if !strings.Contains(marker, ">") {
						docs = append(docs, chain+"\n"+strings.Repeat(" ", (depth-1)*len(marker))+marker+text)
					}
					for _, doc := range docs {
						res := renderDoc(doc, w)
						var all []string
						for _, l := range res.lines {
							s := string(plain(l))
							if n := cv.StringWidth(s); n > w {
								t.Errorf("%d deep %q at width %d: a line %d cells wide: %q", depth, marker+text, w, n, s)
								break depths
							}
							all = append(all, s)
						}
						joined, first := strings.Join(all, "\n"), "• "
						if marker == "1. " {
							first = marker
						}
						if !strings.HasPrefix(joined, first) {
							t.Errorf("%d deep %q at width %d: not starting with %q: %q", depth, marker+text, w, first, all)
						}
						for _, word := range strings.Fields(strings.TrimLeft(text, "#")) {
							if !strings.Contains(joined, word) {
								t.Errorf("%d deep %q at width %d: %q missing: %q", depth, marker+text, w, word, all)
							}
						}
					}
				}
			}
		}
	}
}

// cellsOf is a line as its cells, a character two cells wide followed by
// a zero.
func cellsOf(l []srune) []rune {
	var out []rune
	for _, x := range l {
		out = append(out, x.r)
		for range cv.RuneWidth(x.r) - 1 {
			out = append(out, 0)
		}
	}
	return out
}

// docField is a table cell as drawn: its text, at cells at to at+n.
type docField struct {
	text  string
	at, n int
}

// fieldsOf is a table row's cells, from cell pre on, split at its │.
func fieldsOf(cells []rune, pre int) []docField {
	var out []docField
	start := pre
	for i := pre; i <= len(cells); i++ {
		if i < len(cells) && cells[i] != '│' {
			continue
		}
		a, b := start, i
		for a < b && cells[a] == ' ' {
			a++
		}
		for b > a && cells[b-1] == ' ' {
			b--
		}
		out = append(out, docField{strings.ReplaceAll(string(cells[a:b]), "\x00", ""), a, b - a})
		start = i + 1
	}
	return out
}

// shownAs: field is cell, or its start cut with … and least cells wide.
func shownAs(field, cell string, least int) bool {
	cut, ok := strings.CutSuffix(field, "…")
	return field == cell || ok && strings.HasPrefix(cell, cut) && cv.StringWidth(field) >= least
}

// tableProblem lays out a table of rows (the first its header) at width w,
// quoted, and says what is wrong with it, if anything.
func tableProblem(rows [][]string, quote string, w int, pan bool) string {
	ncol := len(rows[0])
	var src strings.Builder
	for i, row := range rows {
		src.WriteString(quote + "| " + strings.Join(row, " | ") + " |\n")
		if i == 0 {
			src.WriteString(quote + strings.Repeat("|---", ncol) + "|\n")
		}
	}
	pre := cv.StringWidth(quote)
	room, least := w-pre, 3*(ncol-1)
	for col := range ncol {
		n := 0
		for _, row := range rows {
			n = max(n, cv.StringWidth(row[col]))
		}
		least += min(n, 2)
	}
	res := layDoc(src.String(), w, pan)
	lines, wide := res.lines, least > room && pan
	if len(res.wide) > 1 || wide != (len(res.wide) == 1) {
		return fmt.Sprintf("wide blocks %+v", res.wide)
	}
	var stops []int
	if wide {
		wb := res.wide[0]
		if wb.avail != room || wb.n != len(rows)+1 || wb.first+wb.n != len(lines) || cv.StringWidth(string(plain(lines[wb.first])))-pre != wb.width {
			return fmt.Sprintf("wide block %+v of %d lines: %q", wb, len(lines), docText(res))
		}
		if hint := strings.Join(docText(&docResult{lines: lines[:wb.first]}), ""); !strings.Contains(hint, "←") || !strings.Contains(hint, "→") {
			return fmt.Sprintf("no hint above: %q", hint)
		}
		for p := 0; ; p = min(wb.width-wb.avail, p+max(1, wb.avail/2)) {
			stops = append(stops, p)
			if p == wb.width-wb.avail {
				break
			}
		}
		lines = lines[wb.first:]
	}
	if len(lines) != len(rows)+1 {
		return fmt.Sprintf("%d lines: %q", len(lines), docText(res))
	}
	top := len(res.lines) - len(lines)
	for i, l := range lines {
		y := top + i
		for _, p := range append([]int{0, 7, 1 << 20}, stops...) {
			if s := string(plain(res.shown(y, p))); cv.StringWidth(s) > w {
				return fmt.Sprintf("moved %d, a line %d cells wide: %q", p, cv.StringWidth(s), s)
			}
		}
		if i == 1 {
			continue
		}
		row, full := rows[max(0, i-1)], cellsOf(l)
		fields, shortest := fieldsOf(full, pre), 1
		switch {
		case least > room && !pan:
			k := len(fields) - 1
			if k < 1 || k >= ncol || fields[k].text != "…" {
				return fmt.Sprintf("not first columns and a … column: %q", string(plain(l)))
			}
			fields, shortest = fields[:k], room/2
		case len(fields) != ncol:
			return fmt.Sprintf("%d cells, not %d: %q", len(fields), ncol, string(plain(l)))
		case wide:
			shortest = room / 2
		}
		for j, f := range fields {
			if !shownAs(f.text, row[j], shortest) {
				return fmt.Sprintf("cell %d %q drawn as %q", j, row[j], f.text)
			}
			if !wide {
				continue
			}
			whole := false
			for _, p := range stops {
				if pre+p <= f.at && f.at+f.n <= pre+p+room {
					got := cellsOf(res.shown(y, p))
					whole = f.at-p+f.n <= len(got) && string(got[f.at-p:f.at-p+f.n]) == string(full[f.at:f.at+f.n])
					break
				}
			}
			if !whole {
				return fmt.Sprintf("cell %d %q not whole at any stop of %v", j, row[j], stops)
			}
		}
	}
	return ""
}

// A table too wide for the document even at two cells a column (any app's
// Markdown may hold one) is drawn whole for ← → to move, as a diagram is:
// each cell shows whole at one of the stops the keys reach (a long one at
// least half a window of it), under a hint. Where ← → cannot reach the
// document, the columns that fit show and a last … column stands for the
// rest. No line is wider than the document either way, bar-t9's 32 and 37
// columns included, and a table that fits at two cells a column is laid
// out as before.
func TestDocWideTablesFit(t *testing.T) {
	for name, cell := range map[string]func(col, row int) string{
		"letters": func(col, row int) string { return string(rune('a' + (col+13*row)%26)) },
		"words":   func(col, row int) string { return fmt.Sprintf("%c%02d", 'a'+row, col) },
		"han":     func(col, row int) string { return fmt.Sprintf("\u4e2d%02d", col) },
		"long":    func(col, row int) string { return fmt.Sprintf("%02d", col) + strings.Repeat("y", 40) },
	} {
		for _, quote := range []string{"", "> "} {
			for _, w := range []int{32, 37, 48, 61} {
				for _, pan := range []bool{false, true} {
					for ncol := 1; ncol <= 40; ncol++ {
						rows := make([][]string, 3)
						for r := range rows {
							for col := range ncol {
								rows[r] = append(rows[r], cell(col, r))
							}
						}
						if p := tableProblem(rows, quote, w, pan); p != "" {
							t.Errorf("%s, %d columns at width %d, quote %q, ← → %t: %s", name, ncol, w, quote, pan, p)
							break
						}
					}
				}
			}
		}
	}
}

func TestTexToUnicode(t *testing.T) {
	for src, want := range map[string]string{
		`x^2 + y^2 = r^2`:                                "x² + y² = r²",
		`\sum_{i=1}^{n} a_i`:                             "∑ᵢ₌₁ⁿ aᵢ",
		`\frac{a+b}{2} \le \sqrt{x+1}`:                   "(a+b)/2 ≤ √(x+1)",
		`\alpha \to \infty`:                              "α → ∞",
		`x \in \mathbb{R}`:                               "x ∈ ℝ",
		`e^{i\pi} + 1 = 0`:                               "e^(iπ) + 1 = 0",
		`\text{price} = 3 \times q`:                      "price = 3 × q",
		`\left( \frac{1}{n} \right)^{2}`:                 "( 1/n )²",
		`\log_{10} x \neq \sqrt[3]{8}`:                   "log₁₀ x ≠ ∛8",
		`f'(x) = \lim_{h \to 0} \frac{f(x+h) - f(x)}{h}`: "f′(x) = lim_(h → 0) (f(x+h) - f(x))/h",
	} {
		if got := texToUnicode(src); got != want {
			t.Errorf("%s: got %q, want %q", src, got, want)
		}
	}
}

// A backslash before a punctuation mark shows the mark alone, kept from
// being markup (how Settings shows a licence's plain text); in code the
// backslash stays.
func TestDocBackslashEscapes(t *testing.T) {
	res := renderDoc("\\# not a heading\\\n\\* not \\*emphasis\\* 2\\.0\\, C\\:\\\\path \\$x\\$ \\<b\\> `a\\*b`", 80)
	if got, want := docText(res), []string{"# not a heading", "* not *emphasis* 2.0, C:\\path $x$ <b> a\\*b"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for _, l := range res.lines {
		for _, r := range l {
			if r.st.Italic || r.st.FG == colMath {
				t.Fatalf("markup: %+v", r)
			}
		}
	}
}

func TestDocMath(t *testing.T) {
	res := renderDoc("Area $\\pi r^2$, price $5 to $10.\n\n$$E = mc^2$$\n\n```math\na^2 + b^2 = c^2\n```", 40)
	lines := docText(res)
	if !strings.Contains(lines[0], "Area π r²") || !strings.Contains(lines[0], "price $5 to $10") {
		t.Fatalf("inline: %q", lines)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "  E = mc²") || !strings.Contains(joined, "  a² + b² = c²") {
		t.Fatalf("display: %q", lines)
	}
	for _, l := range res.lines {
		for _, r := range l {
			if r.r == 'π' && (r.st.FG != colMath || !r.st.Italic) {
				t.Fatalf("math style: %+v", r.st)
			}
		}
	}
}

func TestDocHighlight(t *testing.T) {
	res := renderDoc("```go\n// add two\nfunc add(a int) int { return a + 1 } /* x\ny */ s := \"go\"\n```", 80)
	colour := map[string]any{}
	for _, l := range res.lines {
		text := string(plain(l))
		for _, w := range []string{"func", "return", "add(", "1", "\"go\"", "// add two", "y */"} {
			if i := strings.Index(text, w); i >= 0 && colour[w] == nil {
				colour[w] = l[len([]rune(text[:i]))].st.FG
			}
		}
	}
	want := map[string]any{
		"func": colKeyword, "return": colKeyword, "add(": colCodeText, "1": colNumber,
		"\"go\"": colString, "// add two": colComment, "y */": colComment,
	}
	for w, c := range want {
		if colour[w] != c {
			t.Errorf("%s: got %v, want %v", w, colour[w], c)
		}
	}
	plainRes := renderDoc("```\nfunc x\n```", 40)
	if plainRes.lines[0][1].st.FG != colCode {
		t.Fatalf("unknown language should stay plain")
	}
}
