package sdk

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// rowOf is a choice row as its menu lists it: its trailing text, then its
// actions, the one in force in brackets, a primary one starred.
func rowOf(n ui.Node) string {
	var as []string
	for _, a := range n.Actions {
		s := a.ID + "=" + a.Label
		if a.Checked {
			s = "[" + s + "]"
		}
		if a.Primary {
			s += "*"
		}
		as = append(as, s)
	}
	return n.Trailing + ": " + strings.Join(as, " ")
}

// A choice row of a few values has them as its actions, the one in force
// checked, none primary (so OK and a tap open them beside the row), and
// says that one; its own trailing text stays. One of more than the menu
// lists opens a page instead, titled as the row, the one in force ticked
// and focused, whose rows send the actions the menu's values would.
func TestChoiceRow(t *testing.T) {
	label := func(m int) string {
		if m == 0 {
			return "Off"
		}
		return fmt.Sprint(m, " min")
	}
	row := ui.Node{Kind: ui.KindItem, ID: "lock", Title: "Auto lock"}
	if got := rowOf(ChoiceRow(row, "lock:", 5, []int{0, 1, 5, 10}, label)); got != "5 min: lock:0=Off lock:1=1 min [lock:5=5 min] lock:10=10 min" {
		t.Errorf("four values: %q", got)
	}
	row.Trailing = "today 1 h"
	if got := rowOf(ChoiceRow(row, "lock:", 1, []int{0, 1}, label)); got != "today 1 h: lock:0=Off [lock:1=1 min]" {
		t.Errorf("a trailing text of its own: %q", got)
	}
	row.Trailing = ""

	var nine []int
	for i := range ui.ChoiceMenuMax + 1 {
		nine = append(nine, i)
	}
	if got := rowOf(ChoiceRow(row, "lock:", 3, nine[:ui.ChoiceMenuMax], label)); strings.Contains(got, "*") || !strings.Contains(got, "[lock:3=3 min]") {
		t.Errorf("%d values: %q", ui.ChoiceMenuMax, got)
	}
	long := ChoiceRow(row, "lock:", 3, nine, label)
	if got := rowOf(long); got != "3 min: "+ui.ActionOpen+"=Auto lock*" {
		t.Errorf("%d values: %q", len(nine), got)
	}
	page := ChoicePage("lockpage", long.Title, "lock:", 3, nine, label)
	if page.ID != "lockpage" || page.Title != "Auto lock" || page.Focus != "lock:3" || len(page.Body) != len(nine) {
		t.Fatalf("the page: %+v", page)
	}
	for i, n := range page.Body {
		p := n.PrimaryAction()
		if want := fmt.Sprint("lock:", i); n.ID != want || p == nil || p.ID != want || n.Title != label(i) || n.Role != ui.RoleRadio || n.Checked != (i == 3) || (n.Trailing == "✓") != (i == 3) {
			t.Errorf("the page's row %d: %+v", i, n)
		}
	}
}

// Choices are of any comparable values, a string's "" among them.
func TestChoicesOfStrings(t *testing.T) {
	name := map[string]string{"": "None", "card1": "Metro", "card2": "Bus"}
	acts := Choices("x:", "", []string{"", "card1", "card2"}, func(id string) string { return name[id] })
	if got := rowOf(ui.Node{Actions: acts}); got != ": [x:=None] x:card1=Metro x:card2=Bus" {
		t.Errorf("%q", got)
	}
}
