package shell

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
)

// laidChars: the renderer laid the page on top out, its focused field's
// characters from from drawn at xs, in its layout numbered n (0: not
// numbered), as it says it.
func (r *touchRig) laidChars(from int, xs []float64, n int) {
	r.t.Helper()
	r.drawn()
	var l Layout
	_ = r.c.onLoop(func() error {
		v := r.c.current().top()
		l = Layout{Screen: v.frameScreen, Area: 240, Top: 41, Left: 6, Width: 228}
		for i := range v.frameNodes {
			l.Nodes = append(l.Nodes, LayoutNode{Y: float64(i) * 30, H: 27})
			l.Content = float64(i)*30 + 30
		}
		l.Nodes[v.frameFocus].Chars = &LayoutChars{From: from, X: xs}
		return nil
	})
	b, _ := json.Marshal(map[string]any{"t": "layout", "n": n, "layout": l})
	if _, err := r.out.Write(append(b, '\n')); err != nil {
		r.t.Fatal(err)
	}
	r.idle()
}

func (r *touchRig) caret(id string) int {
	var k int
	_ = r.c.onLoop(func() error { k = r.c.current().top().edit(id).caret; return nil })
	return k
}

// With the focus on a text field a finger dragged sideways takes the caret
// with it over the characters as the renderer drew them: dragged as far as
// n of them, narrow or wide, Latin or Chinese, at two sizes, the caret
// moves n, to the boundary nearest the finger, a finger put down away from
// it (report 018: at a character each 12 px it lagged the finger, under
// it).
func TestTouchDragPutsTheCaretUnderTheFinger(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t, "touch")
	r.tap(120, 120, r.row(3))
	until(t, r.c, "the focus on the field", func() bool { return r.c.current().top().focus == "q" })
	latin := map[rune]float64{'h': 6.7, 'e': 6.2, 'l': 2.6, 'o': 6.7, ' ': 2.9, 'w': 8.6, 'r': 4.2, 'd': 6.7}
	for _, tc := range []struct {
		what, text string
		wide       func(rune) float64
	}{
		{"Latin", "hello world", func(c rune) float64 { return latin[c] }},
		{"Latin half as large again", "hello world", func(c rune) float64 { return 1.5 * latin[c] }},
		{"Chinese", "\u4f60\u597d\u4e16\u754c\u670b\u53cb\u4eca\u5929\u5929\u6c14\u5f88\u597d", func(rune) float64 { return 11 }},
	} {
		text := []rune(tc.text)
		xs, narrow := []float64{13}, 100.0
		for _, c := range text {
			xs = append(xs, xs[len(xs)-1]+tc.wide(c))
			narrow = min(narrow, tc.wide(c))
		}
		_ = r.c.onLoop(func() error {
			v := r.c.current().top()
			v.setText("q", v.edit("q"), text, 2)
			return nil
		})
		r.laidChars(0, xs, 0)
		caretAt := func(want int, what string) {
			t.Helper()
			r.idle()
			until(t, r.c, fmt.Sprintf("%s: the caret at %d after %s", tc.what, want, what), func() bool { return r.c.current().top().edit("q").caret == want })
		}
		field := TouchHit{Area: "body", Screen: r.screen(), Node: ip(3), Tile: ip(0)}
		x := xs[2] + 40
		right := xs[7] - xs[2] + 0.3*narrow
		r.say("down", x, 120, &field)
		r.say("move", x+right/2, 121, nil)
		r.say("move", x+right, 121, nil)
		caretAt(7, "a drag as far as 5 characters to the right, the finger still down")
		back := xs[7] - xs[4]
		r.say("move", x+right-back/2, 122, nil)
		r.say("up", x+right-back, 122, nil)
		caretAt(4, "3 characters back")
	}
	r.noAction()
}

// The caret a finger drags goes to the boundary nearest it of the
// characters as the user sees them: over ❤️, drawn as one emoji, its
// U+FE0F 0 px wide, to before or after it. Regression: it went to the
// renderer's rune boundary nearest, between ❤ and U+FE0F.
func TestTouchDragKeepsAnEmojiWhole(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t, "touch")
	r.tap(120, 120, r.row(3))
	until(t, r.c, "the focus on the field", func() bool { return r.c.current().top().focus == "q" })
	_ = r.c.onLoop(func() error {
		v := r.c.current().top()
		v.setText("q", v.edit("q"), []rune("ab\u2764\ufe0fcd"), 2)
		return nil
	})
	xs := []float64{13, 19, 25, 39, 39, 45, 51}
	r.laidChars(0, xs, 0)
	field := TouchHit{Area: "body", Screen: r.screen(), Node: ip(3), Tile: ip(0)}
	x := xs[2] + 40
	r.say("down", x, 120, &field)
	for _, s := range []struct {
		dx   float64
		want int
	}{{10, 4}, {5, 2}, {13, 4}} {
		r.say("move", x+s.dx, 121, nil)
		r.idle()
		if k := r.caret("q"); k != s.want {
			t.Fatalf("dragged %.0f px from before \u2764 (\u2764 14 px wide, U+FE0F 0): the caret at %d, want %d", s.dx, k, s.want)
		}
	}
	r.say("up", x+13, 121, nil)
	r.noAction()
}

// A finger dragging the caret of a password takes it from dot to dot, a
// dot for each character as the user sees it: over ❤️, 👍🏽 and e with
// U+0301, laid out as three dots 8 px apart, it stops before or after
// each character. Regression: the dots were taken for runes, and the
// caret did not follow the finger.
func TestTouchDragOverAPasswordsDots(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t, "touch")
	r.push(ui.Screen{ID: "signin", Title: "Sign in", Body: []ui.Node{{Kind: ui.KindInput, ID: "pass", Secret: true}}})
	until(t, r.c, "the focus on the password", func() bool { return r.c.current().top().focus == "pass" })
	_ = r.c.onLoop(func() error {
		v := r.c.current().top()
		v.setText("pass", v.edit("pass"), []rune(password3), 6)
		return nil
	})
	xs := []float64{13, 21, 29, 37}
	r.laidChars(0, xs, 0)
	field := TouchHit{Area: "body", Screen: r.screen(), Node: ip(0), Tile: ip(0)}
	x := xs[3] + 40
	r.say("down", x, 120, &field)
	for _, s := range []struct {
		dx   float64
		want int
	}{{-10, 4}, {-15, 2}, {-26, 0}, {-2, 6}} {
		r.say("move", x+s.dx, 121, nil)
		r.idle()
		if k := r.caret("pass"); k != s.want {
			t.Fatalf("dragged %.0f px from the end over three dots 8 px apart: the caret at rune %d, want %d", s.dx, k, s.want)
		}
	}
	r.say("up", x-2, 121, nil)
	r.noAction()
}

// A field longer than its box: the caret taken past the end of the text
// shown goes on a character at a time while the finger stays there, each
// once the renderer has laid the text out scrolled to it, up to the end;
// back over the text it goes where the characters are drawn now; past
// the start the text scrolls back to it.
func TestTouchDragScrollsALongField(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t, "touch")
	r.tap(120, 120, r.row(3))
	until(t, r.c, "the focus on the field", func() bool { return r.c.current().top().focus == "q" })
	text := []rune(strings.Repeat("abcdefghij", 4))
	_ = r.c.onLoop(func() error {
		v := r.c.current().top()
		v.setText("q", v.edit("q"), text, 20)
		return nil
	})
	// The box shows 20 characters 6 px wide from from: kept while the caret
	// shows, else scrolled to it, as phone-paint does.
	from, n := 10, 0
	lay := func() {
		xs := make([]float64, 21)
		for k := range xs {
			xs[k] = 13 + 6*float64(k)
		}
		n++
		r.laidChars(from, xs, n)
	}
	lay()
	follow := func(want int, what string) {
		t.Helper()
		until(t, r.c, fmt.Sprintf("the caret at %d, %s", want, what), func() bool { return r.c.current().top().edit("q").caret == want })
		if want < from {
			from = want
		} else if want > from+20 {
			from = want - 20
		}
		lay()
	}
	field := TouchHit{Area: "body", Screen: r.screen(), Node: ip(3), Tile: ip(0)}
	r.say("down", 100, 120, &field)
	r.say("move", 112, 121, nil)
	r.idle()
	if k := r.caret("q"); k != 22 {
		t.Fatalf("12 px to the right over characters 6 px wide: the caret at %d, not 22", k)
	}
	r.say("move", 175, 121, nil)
	for want := 31; want <= 40; want++ {
		follow(want, "the finger held past the end of the text shown")
	}
	time.Sleep(4 * touchCaretScroll)
	if k := r.caret("q"); k != 40 {
		t.Fatalf("held past the end of the text: the caret at %d", k)
	}
	r.say("move", 120, 122, nil)
	r.idle()
	if k := r.caret("q"); k != 33 {
		t.Fatalf("back over the text scrolled to its end: the caret at %d, not 33", k)
	}
	r.say("move", 30, 122, nil)
	for want := 19; want >= 0; want-- {
		follow(want, "the finger held past the start of the text shown")
	}
	r.say("up", 30, 122, nil)
	r.idle()
	time.Sleep(2 * touchCaretScroll)
	if k := r.caret("q"); k != 0 {
		t.Fatalf("let go past the start: the caret at %d", k)
	}
	r.noAction()
}

// On phone-paint as built here the selftest's swipes on a focused field
// take its caret as far as the characters they cross as it drew them: in
// Latin, in bold (wider), with Large text's two steps (the frame zoomed)
// and in Chinese, to the left and back to the right.
func TestTouchCaretDragOnPhonePaint(t *testing.T) {
	if !alone(t) {
		return
	}
	form := ui.Screen{ID: "form", Title: "Form", Body: []ui.Node{{Kind: ui.KindInput, ID: "q", Placeholder: "Note"}}}
	r, step, _ := appSteps(t, form, prebuilt.Paint(t), "--headless", "--snap-dir", t.TempDir())
	c := r.C
	for _, tc := range []struct{ what, setting, on, text string }{
		{"Latin", "", "", "Kario keeps it simple"},
		{"bold", ui.SettingBoldText, "1", "Kario keeps it simple"},
		{"Large text", ui.SettingLargeText, "1", "Kario keeps it simple"},
		{"Larger text", ui.SettingLargeText, "2", "Kario keeps it simple"},
		{"Chinese", "", "", "\u4f60\u597d\uff0c\u4e16\u754c\uff0c\u4eca\u5929\u5929\u6c14\u5f88\u597d"},
	} {
		if tc.setting != "" {
			step("setting", tc.setting+" "+tc.on)
		}
		step("fill", tc.text)
		n := len([]rune(tc.text))
		drag := func(k int) {
			t.Helper()
			if err := r.touchReady("caret"); err != nil {
				t.Fatal(err)
			}
			v, l := c.current().top(), c.layout
			ch := c.fieldChars(v, "q")
			if ch == nil || ch.From != 0 || len(ch.X) != n+1 {
				t.Fatalf("%s: the field's characters as laid out: %+v", tc.what, ch)
			}
			at := v.edit("q").caret
			node := l.Nodes[v.frameFocus]
			y := l.Top + node.Y - l.Offset + node.H/2
			x0 := ch.X[at] + 24
			x1 := x0 + ch.X[at+k] - ch.X[at]
			step("touch", fmt.Sprintf("swipe %.2f %.2f %.2f %.2f 400", x0, y, x1, y))
			if got := v.edit("q").caret; got != at+k {
				t.Fatalf("%s: dragged %.1f px, as far as %d characters from %d: the caret at %d", tc.what, x1-x0, k, at, got)
			}
		}
		drag(-6)
		drag(3)
		if tc.setting != "" {
			step("setting", tc.setting+" 0")
		}
	}
}

// On phone-paint as built here a password shows a dot for each character
// as the user sees it: ❤️, 👍🏽 and e with U+0301 twice are laid out as
// six, and a swipe back over four of them takes the caret back over four
// characters. Regression: twelve dots.
func TestPasswordDotsOnPhonePaint(t *testing.T) {
	if !alone(t) {
		return
	}
	form := ui.Screen{ID: "form", Title: "Form", Body: []ui.Node{{Kind: ui.KindInput, ID: "q", Placeholder: "Password", Secret: true}}}
	r, step, _ := appSteps(t, form, prebuilt.Paint(t), "--headless", "--snap-dir", t.TempDir())
	c := r.C
	step("fill", password3+password3)
	if err := r.touchReady("dots"); err != nil {
		t.Fatal(err)
	}
	v, l := c.current().top(), c.layout
	node := l.Nodes[v.frameFocus]
	ch := node.Chars
	if ch == nil || ch.From != 0 || len(ch.X) != 7 {
		t.Fatalf("a password of six characters laid out as %+v, want six dots", ch)
	}
	y := l.Top + node.Y - l.Offset + node.H/2
	x0 := ch.X[6] + 24
	step("touch", fmt.Sprintf("swipe %.2f %.2f %.2f %.2f 400", x0, y, x0-(ch.X[6]-ch.X[2]), y))
	if got := v.edit("q").caret; got != 4 {
		t.Fatalf("swiped back over four dots from the end: the caret at rune %d, want 4", got)
	}
}
