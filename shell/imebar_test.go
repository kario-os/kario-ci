package shell

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ui"
)

// The highlighted candidate is always on the text renderer's bar, Nokia's
// way: of five numbered words of four characters (bank of China, the
// Chinese people, the Chinese nation, People's Daily, Peking University)
// three fit in 40 columns; with the fourth or fifth highlighted the bar is
// drawn from a later one, ‹ before it, and › after it where more are cut
// off there; the highlighted word is whole and in the highlight's style
// (an inactive row's selected one in the accent). The bar dropped the
// words that did not fit, the highlighted one with them, and said nothing
// of those cut off.
func TestTheHighlightedCandidateIsOnTheBar(t *testing.T) {
	c := loopCore(t, t.TempDir())
	w := []string{"\u4e2d\u56fd\u94f6\u884c", "\u4e2d\u56fd\u4eba\u6c11", "\u4e2d\u534e\u6c11\u65cf", "\u4eba\u6c11\u65e5\u62a5", "\u5317\u4eac\u5927\u5b66"}
	first := " 1" + w[0] + " 2" + w[1] + " 3" + w[2] + "        ›"
	bars := []string{first, first, first, "‹2" + w[1] + " 3" + w[2] + " 4" + w[3] + "        ›", "‹3" + w[2] + " 4" + w[3] + " 5" + w[4]}
	_ = c.onLoop(func() error {
		c.booted = time.Now().Add(-bootDuration)
		v := newView(ui.Screen{ID: "t", Body: []ui.Node{{Kind: ui.KindInput, ID: "f"}}})
		c.sys.stack = []*View{v}
		c.imeTarget()
		y := c.cfg.H - 2
		for _, active := range []bool{true, false} {
			for sel, want := range bars {
				c.ime.st = ime.State{Active: true, Rows: []ime.Row{{Items: w, Sel: sel, Active: active, Numbered: true}}}
				can := c.Render()
				if got := strings.Split(can.Plain(), "\n")[y]; got != want {
					t.Errorf("sel %d, active %v: the bar is %q, want %q", sel, active, got, want)
				}
				label := fmt.Sprintf("%d%s", sel+1, w[sel])
				s := st(colAccent, colMenu)
				if active {
					s = bold(st(colFG, colMenuSel))
				}
				one := cv.New(cv.StringWidth(label), 1, s)
				one.Text(0, 0, label, s, one.W)
				if !strings.Contains(strings.Split(can.ANSI(), "\n")[y], strings.TrimSuffix(one.ANSI(), "\x1b[0m")) {
					t.Errorf("sel %d, active %v: %s is not on the bar in the highlight's style", sel, active, label)
				}
			}
		}
		return nil
	})
}

// Which candidates the bar shows: all that fit from the first while the
// highlighted one is among them; past them, from the first after which it
// fits; a word wider than the bar alone.
func TestIMESpan(t *testing.T) {
	ws := []int{9, 9, 9, 9, 9}
	for sel, want := range [][2]int{{0, 3}, {0, 3}, {0, 3}, {1, 4}, {2, 5}} {
		if s, e := imeSpan(ws, sel, 38); [2]int{s, e} != want {
			t.Errorf("sel %d: %d to %d, want %v", sel, s, e, want)
		}
	}
	for _, tc := range []struct {
		ws         []int
		sel        int
		start, end int
	}{
		{ws, -1, 0, 3},
		{[]int{50, 2}, 0, 0, 1},
		{[]int{2, 50, 2}, 1, 1, 2},
		{[]int{2, 2, 2}, 2, 0, 3},
	} {
		if s, e := imeSpan(tc.ws, tc.sel, 38); s != tc.start || e != tc.end {
			t.Errorf("%v, sel %d: %d to %d, want %d to %d", tc.ws, tc.sel, s, e, tc.start, tc.end)
		}
	}
}

// On a touchscreen (the OnePlus 6T) a tap on a candidate takes it as its
// digit would, a tap on a reading of the 9-key pad's pinyin row as OK on
// it would; one beside the candidates, or on rows that changed under the
// finger, takes nothing.
func TestATapOnACandidatePicksIt(t *testing.T) {
	if !alone(t) {
		return
	}
	r := keypadRig(t)
	r.preferT9(true)
	r.focusOn(0)
	r.keys("6", "4")
	bar := func() []ime.Row {
		var rows []ime.Row
		_ = r.c.onLoop(func() error { rows = r.c.ime.Rows(); return nil })
		return rows
	}
	tap := func(row int, item *int) {
		r.drawn()
		r.tap(120, 600, TouchHit{Area: "ime", Row: row, Item: item})
		r.idle()
	}
	rows := bar()
	if len(rows) != 2 || len(rows[0].Items) < 2 || len(rows[1].Items) < 3 {
		t.Fatalf("64 on the 9-key pad shows %v, not its readings and candidates", rows)
	}
	same := func(what string) {
		t.Helper()
		if got := bar(); r.value("name") != "" || !slices.EqualFunc(got, rows, sameRow) {
			t.Fatalf("%s: the field has %q, the bar %v", what, r.value("name"), got)
		}
	}
	tap(1, nil)
	same("a tap beside the candidates")
	two := 2
	r.drawn()
	r.say("down", 120, 600, &TouchHit{Area: "ime", Row: 1, Item: &two})
	r.idle()
	_ = r.c.onLoop(func() error { r.c.ime.Handle(ime.Key{Name: "right"}); return nil })
	r.say("up", 120, 600, nil)
	r.idle()
	_ = r.c.onLoop(func() error { r.c.ime.Handle(ime.Key{Name: "left"}); return nil })
	same("a tap on a candidate the bar moved from under the finger")

	one := 1
	tap(0, &one)
	if rows = bar(); len(rows) != 2 || rows[0].Sel != 1 || rows[0].Active || !rows[1].Active || len(rows[1].Items) < 2 || r.value("name") != "" {
		t.Fatalf("a tap on the second reading left the field %q and the bar %v", r.value("name"), rows)
	}
	tap(1, &one)
	if got := r.value("name"); got != rows[1].Items[1] {
		t.Fatalf("a tap on the second of %v typed %q", rows[1].Items, got)
	}
}

// On ref-t9 a Bluetooth keyboard beside the keypad (its keys carry the
// renderer's "full", docs/23 §2) types as the full keyboard's input method
// does on a keyboard phone: its letters spell pinyin with candidates, its
// digits are digits; the pad's digits compose on the 9-key pad as before.
// A key of the one while the other composes puts the other's word in
// first, as OK takes it; the indicator follows the keyboard typed on. Off
// the field the phone's own keys go on, and unplugging the keyboard goes
// back to them. Before, the keyboard's letters went in as they are and its
// digits composed on the 9-key pad.
func TestAKeyboardBesideTheNineKeyPad(t *testing.T) {
	c := loopCore(t, t.TempDir())
	const pad, kbd = `"dev":1`, `"dev":2,"full":true`
	_ = c.onLoop(func() error {
		v := newView(ui.Screen{ID: "t", Body: []ui.Node{{Kind: ui.KindInput, ID: "f"}, {Kind: ui.KindItem, ID: "row", Title: "Row"}}})
		c.sys.stack = []*View{v}
		c.SetKeypad("t9")
		c.inputAdded(1, "keyboard", "tca8418-keypad", "", true, true)
		c.inputAdded(2, "keyboard", "BT Keyboard", "bluetooth", true, true)
		// typed has the renderer's key lines taken as phone-paint's are.
		typed := func(from string, texts ...string) {
			var lines []string
			for _, s := range texts {
				lines = append(lines, `{"t":"key","key":"","text":"`+s+`",`+from+`}`)
			}
			g := &GUI{c: c, done: make(chan struct{})}
			g.read(strings.NewReader(strings.Join(lines, "\n")+"\n"), c.frameVersions())
			for len(c.ev) > 0 {
				(<-c.ev)()
			}
		}
		// first is the candidate OK would take.
		first := func() string {
			rows := c.ime.Rows()
			if len(rows) == 0 || len(rows[len(rows)-1].Items) == 0 {
				return ""
			}
			return rows[len(rows)-1].Items[0]
		}
		// is: the input method has keypad's keys, the indicator says
		// indicator, it composes preedit ("*": anything, not nothing) and
		// the field has field.
		is := func(what string, keypad ime.Keypad, indicator, preedit, field string) bool {
			t.Helper()
			got, own, ind, pre := c.ime.Keypad(), c.ownKeypad(), c.ime.Indicator(), c.ime.Preedit()
			if got != keypad || own != ime.T9Pad || ind != indicator || pre != preedit && (preedit != "*" || pre == "") || v.inputs["f"] != field {
				t.Errorf("%s: the input method has the %s keys (the phone's own %s), says %q, composes %q, the field has %q; want the %s keys, %q, %q, %q",
					what, got, own, ind, pre, v.inputs["f"], keypad, indicator, preedit, field)
				return false
			}
			return true
		}
		zh, pinyin := ime.New(ime.QWERTY).Indicator(), ime.New(ime.T9Pad).Indicator()

		typed(kbd, "n", "i")
		if !is("ni on the keyboard", ime.QWERTY, zh, "ni", "") {
			return nil
		}
		if rows := c.ime.Rows(); !slices.Contains(rows[len(rows)-1].Items, "\u4f60") {
			t.Errorf("ni on the keyboard: the candidates are %v", rows)
		}
		ni := first()
		typed(pad, "2")
		if !is("then 2 on the pad", ime.T9Pad, pinyin, "*", ni) {
			return nil
		}
		two := first()
		typed(kbd, "h")
		if !is("then h on the keyboard", ime.QWERTY, zh, "h", ni+two) {
			return nil
		}
		h := first()
		typed(kbd, " ", "2")
		if !is("then Space and 2 on the keyboard", ime.QWERTY, zh, "", ni+two+h+"2") {
			return nil
		}
		text := v.inputs["f"]
		v.focus, v.focusIdx = "row", v.indexOf("row")
		c.keypadLayout()
		if !is("off the field", ime.T9Pad, pinyin, "", text) || !c.nineKeys() {
			return nil
		}
		v.focus, v.focusIdx = "f", v.indexOf("f")
		if mode := c.inputMode(); mode != zh {
			t.Errorf("back on the field, before a frame's keypad: the status bar says %q, want %q", mode, zh)
		}
		if !is("back on the field", ime.QWERTY, zh, "", text) {
			return nil
		}
		c.inputAdded(2, "keyboard", "BT Keyboard", "bluetooth", false, true)
		if !is("the keyboard unplugged", ime.T9Pad, pinyin, "", text) {
			return nil
		}
		typed(pad, "2")
		is("2 on the pad", ime.T9Pad, pinyin, "*", text)
		return nil
	})
}
