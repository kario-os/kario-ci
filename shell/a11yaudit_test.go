package shell

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// badA11yPage is a page with each thing the audit finds fault with, and
// a row without fault before each.
func badA11yPage() ui.Screen {
	act := []ui.Action{{ID: "open", Label: "Open", Primary: true}}
	return ui.Screen{ID: "bad", Title: "Bad", Body: []ui.Node{
		{Kind: ui.KindText, Text: "Not focusable: ⌫"},
		{Kind: ui.KindItem, ID: "ok", Title: "Wi-Fi", Actions: act},
		{Kind: ui.KindItem, Title: "No ID", Actions: act},
		{Kind: ui.KindItem, ID: "ok", Title: "Wi-Fi again", Actions: act},
		{Kind: ui.KindButton, ID: "del", Text: "⌫"},
		{Kind: ui.KindButton, ID: "del2", Text: "⌫", A11yLabel: "Delete"},
		{Kind: ui.KindInput, ID: "q"},
		{Kind: ui.KindInput, ID: "q2", Placeholder: "Search"},
		{Kind: ui.KindItem, ID: "7", Title: "7", Style: ui.StyleTile, Actions: act},
	}}
}

// The audit names a focusable node without an ID, one with the ID of one
// before it, one said without words (a symbol, a field without a
// placeholder) and a menu entry without words, on the system's and the
// core apps' screens only.
func TestA11yProblems(t *testing.T) {
	c := loopCore(t, t.TempDir())
	if err := c.onLoop(func() error {
		c.booted = time.Now().Add(-bootDuration)
		c.sys.stack = append(c.sys.stack, newView(badA11yPage()))
		got := c.a11yProblems()
		want := []string{
			`/bad: node 2 (item "") has no ID: the keys never reach it`,
			`/bad: node 3 (item "ok") has the ID of one before it: the focus never reaches it`,
			`/bad: node 4 (button "del") is said without words (label "⌫")`,
			`/bad: node 6 (input "q") is said without words (label "")`,
		}
		if len(got) != len(want) {
			return fmt.Errorf("problems %q", got)
		}
		for i := range want {
			if !strings.HasSuffix(got[i], want[i]) {
				t.Errorf("problem %d: %q, want …%q", i, got[i], want[i])
			}
		}
		c.pushOverlay(&menuOverlay{title: "Options", entries: []menuEntry{{label: "Copy"}, {label: "+"}}})
		if got := c.a11yProblems(); len(got) != 1 || !strings.HasSuffix(got[0], `menu: the entry "+" has no words to say`) {
			t.Errorf("a menu: %q", got)
		}
		c.overlays = nil
		b := badA11yPage().Body
		c.sys.stack[len(c.sys.stack)-1] = newView(ui.Screen{ID: "good", Title: "Good", Body: []ui.Node{b[0], b[1], b[5], b[7], b[8]}})
		if got := c.a11yProblems(); len(got) != 0 {
			t.Errorf("a good page: %q", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"com.phone.settings": true, "com.example.chat": true, "com.example.pay": true, "com.phone.hellocpp": false,
		"com.phone.hellopy": false, "com.phone.ctsprobe": false, "com.example.notes": false, "test.still": false} {
		if got := a11yAudited(&App{M: &Manifest{ID: id}}); got != want {
			t.Errorf("%s audited %v", id, got)
		}
	}
}

// A case showing a screen the audit finds fault with fails at its end,
// naming the problem; it ran through, so the case after it that needs it
// runs, and a problem already named fails no other case.
func TestSelftestA11yAudit(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	c.Post(func() { c.sys.stack = append(c.sys.stack, newView(badA11yPage())) })
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	if r.Run("== one\nsleep 10\n== two\nrequire-previous\nsleep 10\n") {
		t.Fatalf("passed:\n%s", out.String())
	}
	if got := caseLine(r.Cases); got != "one FAIL, two PASS" {
		t.Fatalf("cases %s\n%s", got, out.String())
	}
	if m := r.Cases[0].Message; !strings.HasPrefix(m, a11yFails+": ") || !strings.Contains(m, `node 4 (button "del") is said without words`) {
		t.Errorf("message %q", m)
	}
}

// The reader's "item 2 of 3" counts what the keys move through: a
// focusable node without an ID, which they pass by, is not counted.
func TestScreenReaderPlace(t *testing.T) {
	c := loopCore(t, t.TempDir())
	act := []ui.Action{{ID: "open", Label: "Open", Primary: true}}
	v := newView(ui.Screen{ID: "list", Title: "List", Body: []ui.Node{
		{Kind: ui.KindItem, Title: "Header row", Actions: act},
		{Kind: ui.KindItem, ID: "a", Title: "Alpha", Actions: act},
		{Kind: ui.KindItem, ID: "b", Title: "Beta", Actions: act},
	}})
	_ = c.onLoop(func() error {
		c.booted = time.Now().Add(-bootDuration)
		c.sys.stack = append(c.sys.stack, v)
		if _, _, focus, item := c.readerView(); focus != "a" || item.place != tr.T("item %d of %d", 1, 2) {
			t.Errorf("on %q: %q", focus, item.place)
		}
		c.moveFocus(v, 1)
		if _, _, focus, item := c.readerView(); focus != "b" || item.place != tr.T("item %d of %d", 2, 2) {
			t.Errorf("on %q: %q", focus, item.place)
		}
		return nil
	})
}
