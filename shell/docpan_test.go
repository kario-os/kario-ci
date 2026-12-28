package shell

import (
	"strings"
	"testing"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/ui"
)

// wideSeq: five participants side by side, wider than any bar phone's
// document, and no way round to make it narrower.
const wideSeq = "sequenceDiagram\n  Alice->>Bob: hi\n  Bob->>Carol: hi\n  Carol->>Dave: hi\n  Dave->>Erin: hi\n  Erin-->>Alice: bye"

func wideDoc(before string) string { return before + "```mermaid\n" + wideSeq + "\n```\n" }

// The window shows a diagram too wide for the document its width at a
// time, from where ← → moved it; a character two columns wide cut by an
// edge is a space, so the columns stay where they are. Without ← → (pan
// false) the diagram shows its source, as before.
func TestDocPanShown(t *testing.T) {
	res := layDoc(wideDoc(""), 32, true)
	if len(res.wide) != 1 || res.wide[0].width <= 32 || res.wide[0].avail != 32 {
		t.Fatalf("wide diagrams: %+v", res.wide)
	}
	w := res.wide[0]
	text := func(pan int) string {
		var b strings.Builder
		for y := w.first; y < w.first+w.n; y++ {
			line := string(plain(res.shown(y, pan)))
			if n := cv.StringWidth(line); n > 32 {
				t.Errorf("moved %d: a line %d columns wide: %q", pan, n, line)
			}
			b.WriteString(line + "\n")
		}
		return b.String()
	}
	if s := text(0); !strings.Contains(s, "Alice") || strings.Contains(s, "Erin") {
		t.Errorf("at the start:\n%s", s)
	}
	if s := text(1 << 20); strings.Contains(s, "Alice") || !strings.Contains(s, "Erin") {
		t.Errorf("at the end:\n%s", s)
	}
	var src strings.Builder
	for _, l := range renderDoc(wideDoc(""), 32).lines {
		src.WriteString(string(plain(l)) + "\n")
	}
	if !strings.Contains(src.String(), "sequenceDiagram") {
		t.Errorf("without ← → no source:\n%s", src.String())
	}

	cut := &docResult{lines: [][]srune{runesOf("ab\u4e2d\u6587cd", stBase)}, wide: []docWide{{n: 1, width: 8, avail: 4}}}
	for pan, want := range map[int]string{0: "ab\u4e2d", 1: "b\u4e2d ", 3: " \u6587c", 4: "\u6587cd", 9: "\u6587cd"} {
		if got := string(plain(cut.shown(0, pan))); got != want {
			t.Errorf("moved %d: %q, want %q", pan, got, want)
		}
	}
}

func screenOf(c *Core) string {
	var s string
	_ = c.onLoop(func() error { s = c.Render().Plain(); return nil })
	return s
}

func panOf(c *Core, v *View) int {
	var p int
	_ = c.onLoop(func() error { p = v.pan; return nil })
	return p
}

// ← → move the diagram when the document has the focus, half the window
// a step; at either end the window stays put (a bump that way), and ←
// does not leave the page as it would with no diagram to move.
func TestDocPanKeys(t *testing.T) {
	c, v := bumpCore(t, 0, ui.Node{Kind: ui.KindDoc, ID: "doc", Text: wideDoc("# Flow\n\n"), Actions: pick})
	if s := screenOf(c); !strings.Contains(s, "Alice") || strings.Contains(s, "Erin") || strings.Contains(s, "sequenceDiagram") {
		t.Fatalf("before a key:\n%s", s)
	}
	if b := pressed(c, KeyLeft); b[0] != "-1,0" {
		t.Errorf("← at the start: bump %q", b[0])
	}
	moves := 0
	for ; moves < 10 && pressed(c, KeyRight)[0] == ""; moves++ {
	}
	if moves == 0 || moves == 10 {
		t.Fatalf("→ moved the diagram %d times", moves)
	}
	if s := screenOf(c); strings.Contains(s, "Alice") || !strings.Contains(s, "Erin") {
		t.Errorf("at the end:\n%s", s)
	}
	for moves = 0; moves < 10 && pressed(c, KeyLeft)[0] == ""; moves++ {
	}
	if panOf(c, v) != 0 || moves == 0 {
		t.Errorf("← back to %d in %d moves", panOf(c, v), moves)
	}
	_ = c.onLoop(func() error {
		if top := c.sys.stack[len(c.sys.stack)-1]; top != v {
			t.Error("← left the page")
		}
		return nil
	})
}

// ← → that are the app's (a reader's previous and next chapter), or that
// cannot reach the document (another element has the focus, the document
// none), leave the diagram to its source.
func TestDocPanNotReached(t *testing.T) {
	for name, body := range map[string][]ui.Node{
		"bound": {{Kind: ui.KindDoc, ID: "doc", Text: wideDoc(""), Actions: []ui.Action{{ID: "next", Label: "Next", Key: "right"}}}},
		"other": {{Kind: ui.KindItem, ID: "a", Title: "A", Actions: pick}, {Kind: ui.KindDoc, Text: wideDoc("")}},
	} {
		c, v := bumpCore(t, 0, body...)
		if s := screenOf(c); !strings.Contains(s, "sequenceDiagram") {
			t.Errorf("%s: no source:\n%s", name, s)
		}
		_ = c.onLoop(func() error {
			if c.panKey(v, v.focused(), 1) {
				t.Errorf("%s: → moved the diagram", name)
			}
			return nil
		})
	}
}

// A document without links takes no focus; on a page where nothing does,
// ← → still reach its diagram.
func TestDocPanNoFocus(t *testing.T) {
	c, _ := bumpCore(t, 0, ui.Node{Kind: ui.KindDoc, Text: wideDoc("")})
	if b := pressed(c, KeyRight); b[0] != "" {
		t.Errorf("→: bump %q", b[0])
	}
	if s := screenOf(c); !strings.Contains(s, "Erin") {
		t.Errorf("after →:\n%s", s)
	}
}

// Only a diagram in view takes ← →: one further down the article leaves
// them to what they otherwise do, until ↓ brings it in.
func TestDocPanOnlyInView(t *testing.T) {
	c, v := bumpCore(t, 0, ui.Node{Kind: ui.KindDoc, ID: "doc", Text: wideDoc(strings.Repeat("Line.\n\n", 30)), Actions: pick})
	_ = c.onLoop(func() error {
		if c.panKey(v, v.focused(), 1) {
			t.Error("moved a diagram out of view")
		}
		for range 30 {
			c.Key(Named(KeyDown))
			c.Render()
		}
		if !c.panKey(v, v.focused(), 1) {
			t.Error("did not move the diagram in view")
		}
		return nil
	})
}

// wideTable has twelve columns, wider than a bar phone's document even at
// two cells a column.
var wideTable = "| Alpha | Bravo | Charlie | Delta | Echo | Foxtrot | Golf | Hotel | India | Juliett | Kilo | Lima |\n" +
	strings.Repeat("|---", 12) + "|\n| 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9 | 10 | 11 | 12 |\n"

// ← → move a table too wide as they move a diagram, to its last column
// and back, with a bump at either end. Where they are the app's, the
// first columns show and a last … column stands for the rest.
func TestDocPanTable(t *testing.T) {
	c, v := bumpCore(t, 0, ui.Node{Kind: ui.KindDoc, ID: "doc", Text: wideTable, Actions: pick})
	if s := screenOf(c); !strings.Contains(s, "Alpha") || strings.Contains(s, "Lima") || !strings.Contains(s, "←") {
		t.Fatalf("before a key:\n%s", s)
	}
	moves := 0
	for ; moves < 10 && pressed(c, KeyRight)[0] == ""; moves++ {
	}
	if moves == 0 || moves == 10 {
		t.Fatalf("→ moved the table %d times", moves)
	}
	if s := screenOf(c); strings.Contains(s, "Alpha") || !strings.Contains(s, "Lima") {
		t.Errorf("at the end:\n%s", s)
	}
	for moves = 0; moves < 10 && pressed(c, KeyLeft)[0] == ""; moves++ {
	}
	if panOf(c, v) != 0 || moves == 0 {
		t.Errorf("← back to %d in %d moves", panOf(c, v), moves)
	}

	c, v = bumpCore(t, 0, ui.Node{Kind: ui.KindDoc, ID: "doc", Text: wideTable, Actions: []ui.Action{{ID: "next", Label: "Next", Key: "right"}}})
	if s := screenOf(c); !strings.Contains(s, "Delta │ …") || strings.Contains(s, "Echo") {
		t.Errorf("→ the app's:\n%s", s)
	}
	_ = c.onLoop(func() error {
		if c.panKey(v, v.focused(), 1) {
			t.Error("→ the app's moved the table")
		}
		return nil
	})
}

func frameDocText(c *Core, dev Device) []string {
	var out []string
	_ = c.onLoop(func() error {
		for _, line := range c.Frame(dev).Body[0].Doc {
			var b strings.Builder
			for _, r := range line {
				b.WriteString(r.Text)
			}
			out = append(out, b.String())
		}
		return nil
	})
	return out
}

// On the panel the pixel renderer is, the window is the frame's document
// width (32 columns on bar-t9), and what is in view is by its layout.
func TestDocPanPixel(t *testing.T) {
	c, v := bumpCore(t, 0, ui.Node{Kind: ui.KindDoc, ID: "doc", Text: wideDoc(strings.Repeat("Line.\n\n", 30)), Actions: pick})
	dev, _ := DeviceByID("bar-t9")
	lines := frameDocText(c, dev)
	_ = c.onLoop(func() error {
		c.renderer = &RendererInfo{Features: []string{"kms", "layout"}}
		c.layout = &Layout{Screen: v.frameScreen, Area: 50, Nodes: []LayoutNode{{Y: 0, H: 4000}}}
		if c.panKey(v, v.focused(), 1) {
			t.Error("moved a diagram out of the renderer's view")
		}
		c.layout.Offset = 3950
		if !c.panKey(v, v.focused(), 1) || v.pan == 0 {
			t.Error("did not move the diagram in the renderer's view")
		}
		return nil
	})
	moved := frameDocText(c, dev)
	if len(moved) != len(lines) {
		t.Fatalf("%d lines, %d before", len(moved), len(lines))
	}
	all := strings.Join(moved, "\n")
	for _, l := range moved {
		if n := cv.StringWidth(l); n > dev.DocCols {
			t.Errorf("a line %d columns wide: %q", n, l)
		}
	}
	if !strings.Contains(all, "Erin") || strings.Contains(strings.Join(lines, "\n"), "Erin") {
		t.Errorf("before:\n%s\nafter:\n%s", strings.Join(lines, "\n"), all)
	}
}
