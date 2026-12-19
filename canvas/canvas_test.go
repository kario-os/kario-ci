package canvas

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestWideGlyphs(t *testing.T) {
	c := New(10, 1, Style{})
	if n := c.Text(0, 0, "\u5f20\u4e09ab", Style{}, 10); n != 6 {
		t.Fatalf("width = %d, want 6", n)
	}
	if got := strings.TrimRight(c.Plain(), "\n"); got != "\u5f20\u4e09ab" {
		t.Fatalf("plain = %q", got)
	}
	c.Text(1, 0, "x", Style{}, 1)
	if got := strings.TrimRight(c.Plain(), "\n"); got != " x\u4e09ab" {
		t.Fatalf("overwriting half of a wide glyph: %q", got)
	}
}

// A canvas cleared is a new one: the device mode's loop draws every frame
// on the same canvas (shell.Core.Layout).
func TestClearIsNew(t *testing.T) {
	base := Style{FG: RGB{1, 2, 3}, BG: RGB{4, 5, 6}, Bold: true}
	c := New(6, 2, Style{})
	c.Text(0, 0, "\u5f20\u4e09ab", Style{Under: true}, 6)
	c.Pixels(0, 1, 6, 1, func(i, j int) RGB { return RGB{255, 255, 255} }, true)
	c.Clear(base)
	if want := New(6, 2, base); !reflect.DeepEqual(c, want) {
		t.Fatalf("cleared %+v, want %+v", c, want)
	}
	c.Text(0, 1, "\u5f20\u4e09ab", Style{Under: true}, 6)
	if r := Reuse(c, 4, 3, base); r != c || !reflect.DeepEqual(r, New(4, 3, base)) {
		t.Fatalf("reused as 4x3: %+v", r)
	}
	if r := Reuse(c, 5, 3, base); r == c || !reflect.DeepEqual(r, New(5, 3, base)) {
		t.Fatalf("reused as 5x3, more cells than it has: %+v", r)
	}
	if r := Reuse(nil, 2, 1, base); !reflect.DeepEqual(r, New(2, 1, base)) {
		t.Fatalf("reused nothing: %+v", r)
	}
}

func TestSecureCellsMasked(t *testing.T) {
	c := New(4, 1, Style{})
	c.Pixels(0, 0, 4, 1, func(i, j int) RGB { return RGB{255, 255, 255} }, true)
	if strings.ContainsRune(c.Plain(), '▀') || strings.Contains(c.ANSIMasked(), "▀") {
		t.Fatal("secure pixels leaked into a snapshot")
	}
	if !strings.Contains(c.ANSI(), "▀") {
		t.Fatal("secure pixels missing from the live screen")
	}
	c = New(8, 2, Style{})
	c.Text(0, 0, "2812", Style{}, 8)
	c.Text(0, 1, "3456", Style{}, 8)
	c.Mask(1, 0, 2, 9)
	if got := c.Plain(); got != "2▒▒2\n3▒▒6\n" || !strings.Contains(c.ANSI(), "2812") {
		t.Fatalf("masked text: %q", got)
	}
}

// Six wide characters fill a line of 12 cells, so the closing corner bracket
// (U+300D) would start the second line.
func TestWrapKinsoku(t *testing.T) {
	for _, l := range Wrap("\u5411\u300c"+strings.Repeat("\u4e2d", 4)+"\u300d\u4ed8\u6b3e", 12) {
		if r := []rune(l); len(r) > 0 && NoLineStart(r[0]) {
			t.Fatalf("line starts with closing punctuation: %q", l)
		}
	}
}

// spellZH writes test text in ASCII: H a Han character, C the full-width
// comma, P the ideographic full stop, L and R the curly double quotes, D
// the em dash, E the ellipsis, ( and ) the full-width parentheses.
var spellZH = strings.NewReplacer("H", "\u4e2d", "C", "\uff0c", "P", "\u3002", "L", "\u201c", "R", "\u201d",
	"D", "\u2014", "E", "\u2026", "(", "\uff08", ")", "\uff09").Replace

type wrapCase struct {
	text string
	w    int
	want []string
}

// wrapsAs checks each text (spelt as spellZH) wrapped in w cells against
// the lines wanted, none wider than w.
func wrapsAs(t *testing.T, cases []wrapCase) {
	t.Helper()
	for _, c := range cases {
		want := make([]string, len(c.want))
		for i, l := range c.want {
			want[i] = spellZH(l)
		}
		got := Wrap(spellZH(c.text), c.w)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s in %d cells: got %q, want %q", c.text, c.w, got, want)
		}
		for _, l := range got {
			if StringWidth(l) > c.w {
				t.Errorf("%s in %d cells: line %q is %d cells", c.text, c.w, l, StringWidth(l))
			}
		}
	}
}

// A closing mark never starts a line, even after another closing mark, and
// an opening mark never ends one: the text goes down from the break before
// them. A doubled dash or ellipsis and a Latin word stay whole; a word too
// long for a line gets a line of its own and is cut there.
func TestWrapKeepsMarksAndWordsTogether(t *testing.T) {
	wrapsAs(t, []wrapCase{
		{"HHHHHCHH", 10, []string{"HHHH", "HCHH"}},
		{"HHHLHPRHH", 11, []string{"HHH", "LHPRHH"}},
		{"HHHHHLHR", 11, []string{"HHHHH", "LHR"}},
		{"HHHHDDHH", 9, []string{"HHHH", "DDHH"}},
		{"HHHHEE", 9, []string{"HHH", "HEE"}},
		{"HHkario", 6, []string{"HH", "kario"}},
		{"ab cd efgh", 7, []string{"ab cd", "efgh"}},
		{"ab cd.", 5, []string{"ab", "cd."}},
		{"a abcdefghij", 5, []string{"a", "abcde", "fghij"}},
		{"abcde  fg", 5, []string{"abcde", "fg"}},
	})
}

// A word that fills its line, or is cut for being longer than one, gives
// the closing mark after it its last characters rather than let the mark
// start the next line alone, after another mark too; a doubled dash at its
// end stays whole. The first text is a web page's dialog naming its site
// in the 32 cells a 40-column screen's dialog has. A run of marks longer
// than the line is cut where it overflows.
func TestWrapFullWordTakesItsMarkDown(t *testing.T) {
	page := "\u300c\u6d4f\u89c8\u5668\u300d\u91cc\u7684\u7f51\u9875"
	wrapsAs(t, []wrapCase{
		{page + " phone-test-other.localhost:40179\uff1a", 32, []string{page, "phone-test-other.localhost:4017", "9\uff1a"}},
		{"abcdefghijP", 10, []string{"abcdefghi", "jP"}},
		{"abcdefghijklmnopqrstP", 10, []string{"abcdefghij", "klmnopqrs", "tP"}},
		{"(abcdefghijklmnopqr)", 10, []string{"(abcdefgh", "ijklmnopq", "r)"}},
		{"abcdefghPR", 10, []string{"abcdefg", "hPR"}},
		{"abcdefghiDD", 10, []string{"abcdefghi", "DD"}},
		{"PPPPPPP", 10, []string{"PPPPP", "PP"}},
	})
}

// A line quoting apps' texts (the permission dialog's, the security
// check's) wraps in every width its quoted texts fit, losing nothing but
// the spaces at a break, no line wider than the width, and each line after
// the first starting with the system's own characters, never inside a
// quoted text or at its start (phone-paint's
// a_quoting_line_wraps_only_before_the_systems_words).
func TestWrapQuoteBreaksOnlyBeforeTheSystemsWords(t *testing.T) {
	mini, shop := "\u5c0f\u7a0b\u5e8f", "\u6668\u5149\u5496\u5561\u70b9\u9910"
	span := func(line, part string) [2]int {
		at := utf8.RuneCountInString(line[:strings.Index(line, part)])
		return [2]int{at, at + utf8.RuneCountInString(part)}
	}
	who := "\u300c" + mini + "\u300d\u4e2d\u7684\u300c" + shop + "\u300d"
	app := "\u5e94\u7528\uff1a" + mini + "\uff08com.phone.miniapp\uff09"
	cases := []struct {
		line  string
		spans [][2]int
		least int
	}{
		{who, [][2]int{span(who, mini), span(who, shop)}, 16},
		{app, [][2]int{span(app, mini)}, 12},
		{"In \u201cMini programs\u201d: \u201cMorning coffee\u201d", [][2]int{{4, 17}, {21, 35}}, 16},
		{"Source: Pay sample (hosted by this app)", [][2]int{{8, 18}}, 18},
		{"Put the QR code in the frame \u00b7 asked by \u201cPay sample\u201d (Pay)", [][2]int{{41, 51}, {54, 57}}, 13},
	}
	for _, c := range cases {
		for w := c.least; w <= StringWidth(c.line); w++ {
			lines := WrapQuote(c.line, c.spans, w)
			if lines == nil {
				t.Fatalf("%q in %d: not wrapped", c.line, w)
			}
			if got, want := strings.ReplaceAll(strings.Join(lines, ""), " ", ""), strings.ReplaceAll(c.line, " ", ""); got != want {
				t.Fatalf("%q in %d: %q", c.line, w, lines)
			}
			chars, at := []rune(c.line), 0
			for i, l := range lines {
				if StringWidth(l) > w {
					t.Fatalf("%q in %d: %q is %d cells", c.line, w, l, StringWidth(l))
				}
				for chars[at] == ' ' {
					at++
				}
				for _, s := range c.spans {
					if i > 0 && s[0] <= at && at < s[1] {
						t.Fatalf("%q in %d: %q starts inside a quoted text", c.line, w, l)
					}
				}
				at += utf8.RuneCountInString(l)
			}
		}
	}
}

// A quoted text that does not fit on a line with what may not be parted
// from it is cut in its middle, its beginning and its end kept; without
// spans, or with spans that do not fit the line, there is nothing to wrap
// by.
func TestWrapQuoteCutsATooLongTextInItsMiddle(t *testing.T) {
	line := "Source: abcdefghijklmnopqrstuvwxyz0123456789 (hosted by this app)"
	if got, want := WrapQuote(line, [][2]int{{8, 44}}, 30), []string{"Source: abcdefghi\u2026yz0123456789", "(hosted by this app)"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	// "Source:" in Chinese stays whole beside the cut text.
	source := "\u6765\u6e90\uff1a" + strings.Repeat("\u5bbd", 20) + "\uff08\u7531\u8be5\u5e94\u7528\u627f\u8f7d\uff09"
	if got := WrapQuote(source, [][2]int{{3, 23}}, 24); len(got) != 2 || !strings.HasPrefix(got[0], "\u6765\u6e90\uff1a\u5bbd") || !strings.Contains(got[0], "\u2026") ||
		StringWidth(got[0]) > 24 || got[1] != "\uff08\u7531\u8be5\u5e94\u7528\u627f\u8f7d\uff09" {
		t.Errorf("got %q", got)
	}
	for _, spans := range [][][2]int{nil, {{8, 99}}, {{8, 20}, {10, 30}}} {
		if got := WrapQuote(line, spans, 30); got != nil {
			t.Errorf("spans %v: %q", spans, got)
		}
	}
	if got := WrapQuote("Source: ab (hosted)", [][2]int{{8, 10}}, 8); got != nil {
		t.Errorf("no room for a cut: %q", got)
	}
}

func TestWrapCJK(t *testing.T) {
	// Four wide characters, a full-width comma (U+FF0C), six more.
	lines := Wrap(strings.Repeat("\u4e2d", 4)+"\uff0c"+strings.Repeat("\u4e2d", 6), 10)
	for _, l := range lines {
		if StringWidth(l) > 10 {
			t.Fatalf("line %q is %d cells", l, StringWidth(l))
		}
	}
	if len(lines) != 3 {
		t.Fatalf("got %d lines: %q", len(lines), lines)
	}
}
