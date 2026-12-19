package shell

import (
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
// colon after it, a word before a full stop or a closing parenthesis).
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
	} {
		s := zh(c.text)
		got, want := docText(renderDoc(s, c.w)), cv.Wrap(s, c.w)
		if !slices.Equal(got, want) {
			t.Errorf("%s in %d columns: got %q, want %q", c.text, c.w, got, want)
		}
		for _, l := range got {
			if r := []rune(l); len(r) > 0 && cv.NoLineStart(r[0]) {
				t.Errorf("%s in %d columns: line %q starts with a closing mark", c.text, c.w, l)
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
