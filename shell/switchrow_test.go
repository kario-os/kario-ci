package shell

import (
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// A switch row (ui.RoleSwitch) goes to a renderer that draws switches
// ("switch") as the item's switch, on or off, with no words for its state;
// any other renderer gets its state in words as trailing text, the app's
// own trailing text kept. A row that is no switch sends neither.
func TestSwitchRowSwitchOrWords(t *testing.T) {
	lt, _ := stCore(t)
	c := lt.c
	v := newView(ui.Screen{ID: "wifi"})
	if switchText(true) == switchText(false) || switchText(true) == "" {
		t.Fatalf("on %q, off %q", switchText(true), switchText(false))
	}
	for _, on := range []bool{true, false} {
		row := ui.Node{Kind: ui.KindItem, ID: "power", Title: "Wi-Fi", Role: ui.RoleSwitch, Checked: on}
		for _, tc := range []struct {
			features []string
			trailing string
			drawn    bool
		}{
			{[]string{"switch"}, "", true},
			{[]string{"wifi", "digits"}, switchText(on), false},
			{nil, switchText(on), false},
		} {
			c.renderer = &RendererInfo{Features: tc.features}
			if tc.features == nil {
				c.renderer = nil
			}
			fn, ok := c.frameNode(&row, v, Device{})
			if !ok || fn.Trailing != tc.trailing || (fn.Switch != nil) != tc.drawn || fn.Switch != nil && *fn.Switch != on {
				t.Fatalf("on %v, features %v: trailing %q, switch %v", on, tc.features, fn.Trailing, fn.Switch)
			}
		}
		c.renderer = nil
		own := row
		own.Trailing = "2 devices"
		if fn, _ := c.frameNode(&own, v, Device{}); fn.Trailing != "2 devices" {
			t.Fatalf("the app's trailing text became %q", fn.Trailing)
		}
	}
	c.renderer = &RendererInfo{Features: []string{"switch"}}
	plain := ui.Node{Kind: ui.KindItem, ID: "anim", Title: "Animations", Trailing: "Reduced"}
	if fn, _ := c.frameNode(&plain, v, Device{}); fn.Switch != nil || fn.Trailing != "Reduced" {
		t.Fatalf("a row that is no switch: switch %v, trailing %q", fn.Switch, fn.Trailing)
	}
	c.renderer = nil
}

// The text screen draws a switch row's state at the row's end, the knob
// at the right when on, at the left when off; the app's trailing text
// stands left of it and a long title is cut before it. A row that is no
// switch keeps its trailing text at the end.
func TestSwitchRowOnTheTextScreen(t *testing.T) {
	lt, _ := stCore(t)
	c := lt.c
	line := func(n ui.Node, focused bool) string {
		first, _, _ := strings.Cut(c.drawItem(&n, 40, focused).Plain(), "\n")
		return first
	}
	sw := func(title, trailing string, on bool) ui.Node {
		return ui.Node{Kind: ui.KindItem, ID: "x", Title: title, Trailing: trailing, Role: ui.RoleSwitch, Checked: on}
	}
	for _, tc := range []struct {
		n       ui.Node
		focused bool
		want    string
	}{
		{sw("Wi-Fi", "", true), false, "[ ●]"},
		{sw("Wi-Fi", "", false), true, "[● ]"},
		{sw("Bluetooth", "2 devices", true), false, "2 devices [ ●]"},
		{ui.Node{Kind: ui.KindItem, ID: "x", Title: "Animations", Trailing: "Reduced"}, false, "Animations" + strings.Repeat(" ", 20) + "Reduced"},
	} {
		got := line(tc.n, tc.focused)
		if !strings.HasSuffix(got, tc.want) || !strings.Contains(got, tc.n.Title) {
			t.Errorf("%q: %q, want it to end %q", tc.n.Title, got, tc.want)
		}
	}
	long := line(sw("A title far too long for the row it is in", "", true), false)
	if !strings.HasSuffix(long, "… [ ●]") && !strings.HasSuffix(long, "…  [ ●]") && !strings.HasSuffix(long, "…   [ ●]") {
		t.Errorf("a long title: %q", long)
	}
}
