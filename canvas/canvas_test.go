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

// A character keeps the variation selector after it (U+FE0F: as an emoji,
// U+FE0E: as text) and the joiner after it on its line: a break or a cut
// that would start a line with one goes before the character (phone-paint's
// a_selector_or_joiner_never_starts_a_line). However narrow the line, none
// starts one: having no width, they stay beside the character before them
// even where it alone overflows. A sequence that goes down whole is as wide
// as Text draws it (the man running, 3 cells), not as StringWidth counts it.
func TestWrapNeverStartsALineWithASelectorOrJoiner(t *testing.T) {
	wrapsAs(t, []wrapCase{
		{"\u300c\u56fd\U0001F321\ufe0f\u300d", 5, []string{"\u300c\u56fd", "\U0001F321\ufe0f\u300d"}},
		{"\u300c\u56fd\u2b50\ufe0f\u300d", 6, []string{"\u300c\u56fd", "\u2b50\ufe0f\u300d"}},
		{"H\U0001F43B\u200d\u2744\ufe0fP", 5, []string{"H", "\U0001F43B\u200d\u2744\ufe0fP"}},
		{"abcdefgh\u2764\ufe0fP", 9, []string{"abcdefgh", "\u2764\ufe0fP"}},
		{"abcdefgh\u263a\ufe0eP", 9, []string{"abcdefgh", "\u263a\ufe0eP"}},
		{"HH\U0001F3C3\u200d\u2642\ufe0fPxxx", 7, []string{"HH", "\U0001F3C3\u200d\u2642\ufe0fP", "xxx"}},
	})
	starts := func(l string) bool {
		r, _ := utf8.DecodeRuneInString(l)
		return r == '\ufe0e' || r == '\ufe0f' || r == '\u200d'
	}
	run := []rune("xx\u2764\ufe0fx\u263a\ufe0e\U0001F43B\u200d\u2744\ufe0f")
	for room := 0; room <= 8; room++ {
		if at := Cut(run, ')', room); starts(string(run[at:])) {
			t.Errorf("%q cut at %d for %d", string(run), at, room)
		}
	}
	drawn := func(l string) int {
		n := 0
		for _, r := range l {
			n += RuneWidth(r)
		}
		return n
	}
	for _, s := range []string{
		"\u300c\u56fd\U0001F321\ufe0f\u300d\U0001F468\u200d\U0001F469\u200d\U0001F467\u3002",
		"Wi-Fi\u2764\ufe0fxx\u263a\ufe0e\U0001F43B\u200d\u2744\ufe0fxxx)",
		"\u4e2d\u4e2d\U0001F3C3\u200d\u2642\ufe0f\u3002xxx \U0001F9D1\u200d\u2695\ufe0f\u3002",
	} {
		for w := 1; w <= drawn(s); w++ {
			lines := Wrap(s, w)
			if strings.ReplaceAll(strings.Join(lines, ""), " ", "") != strings.ReplaceAll(s, " ", "") {
				t.Errorf("%q in %d cells: %q", s, w, lines)
			}
			for _, l := range lines {
				if starts(l) {
					t.Errorf("%q in %d cells: %q starts a line with %U", s, w, lines, []rune(l)[0])
				}
				if w >= 2 && drawn(l) > w {
					t.Errorf("%q in %d cells: %q is drawn in %d", s, w, l, drawn(l))
				}
			}
		}
	}
}

// A keycap (U+20E3 after 1 U+FE0F) and a skin tone (after U+1F44D) stay
// with the character before them: a cut that would start a line with the
// keycap and a break beside the skin tone, two cells wide, go before that
// character (phone-paint's a_keycap_or_skin_tone_never_starts_a_line).
// However narrow the line, none starts one: a skin tone whose character
// starts the line stays beside it past the line's end, as a character
// wider than the line does, and from the four cells of the two up no line
// is drawn wider than the line. Each of them is in the list of marks.
func TestWrapKeepsAKeycapOrSkinToneWithItsCharacter(t *testing.T) {
	wrapsAs(t, []wrapCase{
		{"abcdefgh1\ufe0f\u20e3P", 9, []string{"abcdefgh", "1\ufe0f\u20e3P"}},
		{"HHH\U0001F44D\U0001F3FDP", 8, []string{"HHH", "\U0001F44D\U0001F3FDP"}},
		{"ab\U0001F44D\U0001F3FD", 4, []string{"ab", "\U0001F44D\U0001F3FD"}},
	})
	for r := rune(0); r <= 0x10ffff; r++ {
		if joined(r) && !NoLineStart(r) {
			t.Errorf("%U is not in no-line-start.txt", r)
		}
	}
	starts := func(l string) bool {
		r, _ := utf8.DecodeRuneInString(l)
		return joined(r)
	}
	run := []rune("xx1\ufe0f\u20e3x\U0001F44D\U0001F3FD")
	for room := 0; room <= 8; room++ {
		if at := Cut(run, ')', room); starts(string(run[at:])) {
			t.Errorf("%q cut at %d for %d", string(run), at, room)
		}
	}
	for _, s := range []string{
		"\u4e2d\U0001F44D\U0001F3FD\U0001F44D\U0001F3FFab1\ufe0f\u20e3\u3002#\ufe0f\u20e3x",
		"Wi-Fi\U0001F44B\U0001F3FB\U0001F469\U0001F3FD\u200d\U0001F4BBxx\u3002",
	} {
		for w := 1; w <= StringWidth(s); w++ {
			lines := Wrap(s, w)
			if strings.Join(lines, "") != s {
				t.Errorf("%q in %d cells: %q", s, w, lines)
			}
			for _, l := range lines {
				if starts(l) {
					t.Errorf("%q in %d cells: %q starts a line with %U", s, w, lines, []rune(l)[0])
				}
				if w >= 4 && StringWidth(l) > w {
					t.Errorf("%q in %d cells: %q is drawn in %d", s, w, l, StringWidth(l))
				}
			}
		}
	}
}

// StringWidth is what Text draws: an emoji sequence takes a cell or two
// for each of its characters, as many as Text fills, not the two cells
// go-runewidth gives a sequence.
func TestStringWidthIsWhatTextDraws(t *testing.T) {
	for _, s := range []string{
		"\U0001F3C3\u200d\u2642\ufe0f", "\U0001F44D\U0001F3FD", "\U0001F468\u200d\U0001F469\u200d\U0001F467",
		"1\ufe0f\u20e3", "\u2764\ufe0f", "\U0001F1E8\U0001F1F3", "\u4e2d\u6587abc", "Kario",
	} {
		c := New(40, 1, Style{})
		if got, want := StringWidth(s), c.Text(0, 0, s, Style{}, 40); got != want {
			t.Errorf("%q: StringWidth %d, Text draws %d cells", s, got, want)
		}
	}
}

// Text draws a tab and a line break (LF, VT, FF, NEL, U+2028, U+2029) as a
// space and every other control character (CR, the rest of C0, DEL, C1) not
// at all; RuneWidth and StringWidth measure what it draws, so a text cut
// with Truncate fits where Text would clip it. Before, a tab and a newline
// measured no cell: a text holding one was a cell wider than measured,
// overflowed its cut and stood half a cell off centre.
func TestControlsMeasureWhatTextDraws(t *testing.T) {
	controls := []rune{'\u2028', '\u2029'}
	for r := rune(0); r <= 0x9f; r++ {
		if r < 0x20 || r >= 0x7f {
			controls = append(controls, r)
		}
	}
	for _, r := range controls {
		s := "a" + string(r) + "b"
		want := "ab"
		if strings.ContainsRune("\t\n\v\f\u0085\u2028\u2029", r) {
			want = "a b"
		}
		c := New(10, 1, Style{})
		n := c.Text(0, 0, s, Style{}, 10)
		if got := strings.TrimRight(c.Plain(), "\n"); got != want || n != StringWidth(s) || RuneWidth(r) != n-2 {
			t.Errorf("%U: Text draws %q in %d cells, StringWidth %d, RuneWidth %d", r, got, n, StringWidth(s), RuneWidth(r))
		}
	}
	for _, s := range []string{"Lunch\tat noon", "Ann\r\nLee\u2028and\x1bfriends"} {
		for w := 1; w <= StringWidth(s)+1; w++ {
			got := Truncate(s, w)
			c := New(40, 1, Style{})
			if n := c.Text(0, 0, got, Style{}, 40); n > w || (got != s) != strings.HasSuffix(got, "\u2026") {
				t.Errorf("%q in %d cells: %q, drawn in %d", s, w, got, n)
			}
		}
	}
}

// Wrap starts a new line at every line break, not only LF, and breaks at a
// tab as at the space Text draws for it, dropping it there; no line is
// wider than the width as Text draws it. WrapQuote leaves a line holding a
// line break to be shown on one line. Before, a tab measured nothing and
// was no break: a line holding one was drawn a cell wider than the width,
// and U+2028 joined two lines' words.
func TestWrapBreaksAtLineBreaksAndTabs(t *testing.T) {
	for _, c := range []struct {
		text string
		w    int
		want []string
	}{
		{"abc\tdef", 5, []string{"abc", "def"}},
		{"ab\tcd", 5, []string{"ab cd"}},
		{"one\u2028two\u2029three\vfour\ffive\u0085six\nseven", 20, []string{"one", "two", "three", "four", "five", "six", "seven"}},
		{"Ann\r\nLee", 9, []string{"Ann\r", "Lee"}},
		{"a\u2028\u2028b", 9, []string{"a", "", "b"}},
	} {
		got := Wrap(c.text, c.w)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q in %d cells: got %q, want %q", c.text, c.w, got, c.want)
		}
	}
	text := "Lunch\tat noon,\tthen\ta walk\tby the lake"
	for w := 5; w <= StringWidth(text)+1; w++ {
		for _, l := range Wrap(text, w) {
			c := New(60, 1, Style{})
			if n := c.Text(0, 0, l, Style{}, 60); n > w || n != StringWidth(l) {
				t.Errorf("%q in %d cells: line %q drawn in %d cells, measured %d", text, w, l, n, StringWidth(l))
			}
		}
	}
	if got := WrapQuote("Source: Pay\u2028sample (hosted by this app)", [][2]int{{8, 18}}, 20); got != nil {
		t.Errorf("a line break in a quoting line: %q", got)
	}
	if got, want := WrapQuote("Source:\tPay sample (hosted by this app)", [][2]int{{8, 18}}, 20), []string{"Source: Pay sample", "(hosted by this app)"}; !reflect.DeepEqual(got, want) {
		t.Errorf("a tab in a quoting line: got %q, want %q", got, want)
	}
}

// A text cut to w cells ends in "…" where Text would clip it, and fits:
// four skin-toned thumbs (a cell more than 18 after "Team") lose the last
// one, as on a row of the flip's outer display.
func TestTruncateCutsWhatTextWouldClip(t *testing.T) {
	thumbs := "Team" + strings.Repeat("\U0001F44D\U0001F3FD", 4)
	if got, want := Truncate(thumbs, 18), "Team"+strings.Repeat("\U0001F44D\U0001F3FD", 3)+"\u2026"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	for _, s := range []string{thumbs, "\U0001F468\u200d\U0001F469\u200d\U0001F467 \U0001F3C3\u200d\u2642\ufe0f run"} {
		for w := 1; w <= StringWidth(s)+1; w++ {
			got := Truncate(s, w)
			c := New(40, 1, Style{})
			if n := c.Text(0, 0, got, Style{}, 40); n > w || (got != s) != strings.HasSuffix(got, "\u2026") {
				t.Errorf("%q in %d cells: %q, drawn in %d", s, w, got, n)
			}
		}
	}
}

// A quoted text cut in its middle keeps its characters with the rest of
// their emoji sequences: the end kept never starts with a variation
// selector or a skin tone, which would follow the "…"
// (phone-paint's a_quoted_texts_cut_never_parts_an_emoji_sequence).
func TestWrapQuoteCutNeverPartsAnEmojiSequence(t *testing.T) {
	for _, c := range []struct{ quoted, want string }{
		{"abcdefghijklmnopqrstuvw\u2764\ufe0fxy0123456789", "Source: abcdefghi\u2026xy0123456789"},
		{"abcdefghijklmnopqrstuv\U0001F44D\U0001F3FD0123456789", "Source: abcdefghijk\u20260123456789"},
	} {
		line := "Source: " + c.quoted + " (hosted by this app)"
		got := WrapQuote(line, [][2]int{{8, 8 + utf8.RuneCountInString(c.quoted)}}, 30)
		if want := []string{c.want, "(hosted by this app)"}; !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", c.quoted, got, want)
		}
	}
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
