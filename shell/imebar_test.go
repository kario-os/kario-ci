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
