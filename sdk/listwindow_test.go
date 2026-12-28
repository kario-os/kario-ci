package sdk

import (
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/kario-os/kario/ui"
)

// entries are n entries' node IDs, e0 to e<n-1>.
func entries(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "e" + strconv.Itoa(i)
	}
	return out
}

var testLines = ListLines{
	Before: func(n int) string { return fmt.Sprintf("%d before these", n) },
	After:  func(n int) string { return fmt.Sprintf("%d more", n) },
	Label:  "Show them",
}

// windowPage is the IDs of the nodes w makes for list.
func windowPage(w *ListWindow, list []string) []string {
	var ids []string
	for _, n := range w.Nodes(len(list), func(i int) ui.Node { return ui.Node{Kind: ui.KindItem, ID: list[i], Title: list[i]} }, testLines) {
		ids = append(ids, n.ID)
	}
	return ids
}

func view(first, last string) ViewEvent { return ViewEvent{Screen: "list", First: first, Last: last} }

// The zero ListWindow carries the whole list; with a Page, no entries, or
// fewer than a page, are a page with no lines that no view or OK moves.
func TestListWindowShortLists(t *testing.T) {
	var all ListWindow
	if ids := windowPage(&all, entries(3000)); len(ids) != 3000 || ids[0] != "e0" || ids[2999] != "e2999" {
		t.Fatalf("the zero window: %d nodes, %v ... %v", len(ids), ids[:1], ids[len(ids)-1:])
	}
	if all.View(view("e2990", "e2999")) || all.Action(ActionEvent{Action: "after"}) && windowPage(&all, entries(3000))[0] != "e0" {
		t.Fatal("the zero window moved")
	}
	for _, n := range []int{0, 1, 30, 100} {
		w := ListWindow{Page: 100, Ahead: 20, Max: 300}
		ids := windowPage(&w, entries(n))
		if !slices.Equal(ids, entries(n)) {
			t.Fatalf("%d entries: %v", n, ids)
		}
		last := ""
		if n > 0 {
			last = ids[n-1]
		}
		if w.View(view("", "")) || w.View(view(last, last)) || w.View(view("after:0", "before:0")) {
			t.Fatalf("%d entries: a view moved the part", n)
		}
		if !w.Action(ActionEvent{Action: "after"}) || !w.Action(ActionEvent{Action: "before"}) || w.Action(ActionEvent{Action: "open"}) {
			t.Fatalf("%d entries: OK on the lines not taken as theirs", n)
		}
		if from, to := w.Part(); from != 0 || to != n || !slices.Equal(windowPage(&w, entries(n)), entries(n)) {
			t.Fatalf("%d entries: moved to %d, %d", n, from, to)
		}
	}
}

// A list of thousands starts as its first Page entries and a line for the
// rest; the screen nearing the part's end brings Page more, the first going
// past Max, down to the end, where no view moves it on; its start coming on
// the screen brings them back. Each move keeps what the view showed (the
// focus among it) on the page, and a page made again with nothing moved is
// the same.
func TestListWindowMovesWithTheView(t *testing.T) {
	list := entries(3000)
	w := ListWindow{Page: 100, Ahead: 20, Max: 300}
	ids := windowPage(&w, list)
	if len(ids) != 101 || ids[0] != "e0" || ids[99] != "e99" || ids[100] != "after:2900" {
		t.Fatalf("opened: %d nodes, %v ... %v", len(ids), ids[:1], ids[99:])
	}
	if again := windowPage(&w, list); !slices.Equal(again, ids) {
		t.Fatalf("made again: %v ... %v", again[:1], again[len(again)-2:])
	}
	if w.View(view(ids[40], ids[79])) {
		t.Fatal("the screen far from the part's end moved it")
	}
	for range 40 {
		if ids[len(ids)-1] == "e2999" {
			break
		}
		first, last := ids[len(ids)-12], ids[len(ids)-2]
		if !w.View(view(first, last)) {
			t.Fatalf("the part's end on the screen did not move it: %v ... %v", ids[:2], ids[len(ids)-2:])
		}
		ids = windowPage(&w, list)
		if len(ids) > 302 || !slices.Contains(ids, first) || !slices.Contains(ids, last) {
			t.Fatalf("moved on: %d nodes, %v ... %v, the view's %s to %s", len(ids), ids[:2], ids[len(ids)-1:], first, last)
		}
	}
	if from, to := w.Part(); from != 2700 || to != 3000 || ids[0] != "before:2700" || ids[1] != "e2700" {
		t.Fatalf("at the end: %d to %d, %v", from, to, ids[:2])
	}
	if w.View(view("e2990", "e2999")) || w.Action(ActionEvent{Action: "after"}) && w.to != 3000 {
		t.Fatal("the end moved on")
	}
	if !w.View(view("e2715", "e2725")) {
		t.Fatal("the part's first entries on the screen did not move it back")
	}
	if ids = windowPage(&w, list); ids[0] != "before:2600" || ids[1] != "e2600" || ids[len(ids)-1] != "after:100" || !slices.Contains(ids, "e2725") {
		t.Fatalf("moved back: %v ... %v", ids[:2], ids[len(ids)-2:])
	}
	if !w.Action(ActionEvent{Action: "before"}) {
		t.Fatal("OK on the line before not taken")
	}
	if ids = windowPage(&w, list); ids[0] != "before:2500" || ids[len(ids)-1] != "after:200" {
		t.Fatalf("OK on the line before: %v ... %v", ids[:1], ids[len(ids)-1:])
	}
	w.Start()
	if ids = windowPage(&w, list); len(ids) != 101 || ids[0] != "e0" {
		t.Fatalf("started again: %v", ids[:2])
	}
}

// A line coming on the screen moves the part once: the line staying there
// (the focus on it, kept in view as the part moves) brings no more until it
// has left the screen. A node above the part's first (a search field) with
// one of its entries, or one below it with an entry, is the screen past the
// part's start or end.
func TestListWindowLines(t *testing.T) {
	list := entries(3000)
	w := ListWindow{Page: 100, Ahead: 20, Max: 300, BeforeName: "earlier", AfterName: "later"}
	windowPage(&w, list)
	for range 6 {
		if !w.Action(ActionEvent{Screen: "list", Node: "later", Action: "later"}) {
			t.Fatal("OK on the line after not taken")
		}
	}
	nodes := w.Nodes(len(list), func(i int) ui.Node { return ui.Node{ID: list[i]} }, testLines)
	if line := nodes[0]; line.ID != "earlier:400" || line.Title != "400 before these" || line.Style != ui.StyleDim ||
		len(line.Actions) != 1 || line.Actions[0] != (ui.Action{ID: "earlier", Label: "Show them", Primary: true}) {
		t.Fatalf("the line before: %+v", line)
	}
	if line := nodes[len(nodes)-1]; line.ID != "later:2300" || line.Title != "2300 more" || line.Actions[0].ID != "later" {
		t.Fatalf("the line after: %+v", line)
	}
	ids := windowPage(&w, list)
	if !w.View(view(ids[0], ids[30])) {
		t.Fatal("the line before coming on the screen did not move the part")
	}
	if ids = windowPage(&w, list); ids[0] != "earlier:300" || w.View(view(ids[0], ids[30])) {
		t.Fatalf("moved back to %v, or the line staying on the screen moved it again", ids[:2])
	}
	if w.View(view(ids[25], ids[60])) || !w.View(view(ids[0], ids[30])) {
		t.Fatal("the line coming on the screen again did not move the part")
	}
	if ids = windowPage(&w, list); ids[0] != "earlier:200" || w.View(view(ids[25], ids[60])) {
		t.Fatalf("moved back to %v, or the middle of the part moved it", ids[:2])
	}
	if !w.View(view("q", ids[30])) {
		t.Fatal("the search field above the part with its entries did not move it back")
	}
	if ids = windowPage(&w, list); ids[0] != "earlier:100" || w.View(view("q", ids[30])) {
		t.Fatalf("moved back to %v, or the field staying on the screen moved it again", ids[:2])
	}
	if !w.View(view(ids[len(ids)-30], "footer")) {
		t.Fatal("a node below the part with its entries did not move it on")
	}
	if ids = windowPage(&w, list); ids[0] != "earlier:200" || w.View(view(ids[len(ids)-30], "footer")) {
		t.Fatalf("moved on to %v, or the node staying on the screen moved it again", ids[:2])
	}
	if w.View(view(ids[150], ids[200])) || !w.View(view(ids[len(ids)-1], "footer")) {
		t.Fatal("the line after coming on the screen did not move the part")
	}
	if ids = windowPage(&w, list); ids[0] != "earlier:300" || w.View(view("footer", "footer2")) || w.View(view("q", "q")) {
		t.Fatalf("moved on to %v, or a view off the part moved it", ids[:2])
	}
}

// A view naming entries of a page before the list shrank (a contact
// deleted elsewhere) or lines that page had does not move the part, and the
// part of a list shrunk under it is the list's last entries.
func TestListWindowViewPastTheEnd(t *testing.T) {
	list := entries(3000)
	w := ListWindow{Page: 100, Ahead: 20, Max: 300}
	windowPage(&w, list)
	for range 25 {
		w.Action(ActionEvent{Action: "after"})
	}
	old := windowPage(&w, list)
	if from, to := w.Part(); from != 2300 || to != 2600 {
		t.Fatalf("moved on by OK to %d, %d", from, to)
	}
	short := list[:150]
	ids := windowPage(&w, short)
	if from, to := w.Part(); from != 50 || to != 150 || ids[0] != "before:50" || ids[len(ids)-1] != "e149" {
		t.Fatalf("the list shrunk to 150: %d to %d, %v ... %v", from, to, ids[:2], ids[len(ids)-1])
	}
	for _, v := range []ViewEvent{view(old[1], old[len(old)-2]), view(old[0], old[len(old)-1]), view("e149", "e2999"), view("e149", "e149")} {
		if w.View(v) {
			t.Fatalf("%+v moved the part of %v ... %v", v, ids[:2], ids[len(ids)-1])
		}
	}
	if from, to := w.Part(); from != 50 || to != 150 {
		t.Fatalf("moved to %d, %d", from, to)
	}
	windowPage(&w, nil)
	if from, to := w.Part(); from != 0 || to != 0 || w.View(view("e149", "e149")) {
		t.Fatalf("the list emptied: %d, %d", from, to)
	}
}

// Entries coming into the list or going before the part keep it on the
// entries it carries (the one with the focus stays on the page), one coming
// in on a part at Max pushing its first out; at the list's start, one coming
// in at the top shows.
func TestListWindowKeepsItsEntries(t *testing.T) {
	list := entries(3000)
	w := ListWindow{Page: 100, Ahead: 20, Max: 300}
	windowPage(&w, list)
	for range 10 {
		w.Action(ActionEvent{Action: "after"})
	}
	before := windowPage(&w, list)
	list = slices.Insert(list, 5, "new")
	w.Inserted(5)
	if ids := windowPage(&w, list); !slices.Equal(ids[1:len(ids)-1], before[1:len(before)-1]) || ids[0] != "before:801" {
		t.Fatalf("one came in before the part: %v ... %v, was %v ... %v", ids[:2], ids[len(ids)-2:], before[:2], before[len(before)-2:])
	}
	list = slices.Delete(list, 0, 2)
	w.Removed(0)
	w.Removed(0)
	if ids := windowPage(&w, list); !slices.Equal(ids[1:len(ids)-1], before[1:len(before)-1]) || ids[0] != "before:799" {
		t.Fatalf("two went before the part: %v ... %v", ids[:2], ids[len(ids)-2:])
	}
	list = slices.Insert(list, 850, "inside")
	w.Inserted(850)
	if ids := windowPage(&w, list); len(ids) != len(before) || ids[len(ids)-2] != before[len(before)-2] || !slices.Contains(ids, "inside") {
		t.Fatalf("one came in on the part, at Max: %d nodes, %v ... %v", len(ids), ids[:2], ids[len(ids)-2:])
	}

	w.Start()
	list = entries(3000)
	windowPage(&w, list)
	w.Action(ActionEvent{Action: "after"})
	windowPage(&w, list)
	list = slices.Insert(list, 0, "top")
	w.Inserted(0)
	if ids := windowPage(&w, list); ids[0] != "top" || ids[200] != "e199" {
		t.Fatalf("one came in at the top of the part at the start: %v ... %v", ids[:2], ids[len(ids)-2:])
	}
}

// End: the part is the list's last Page entries and takes in those coming
// at the end; moving back brings Page more before them, and with a Max the
// newest go past it, the part then no longer at the end.
func TestListWindowAtTheEnd(t *testing.T) {
	list := entries(120)
	w := ListWindow{Page: 50, Ahead: 10, BeforeName: "earlier"}
	w.End()
	ids := windowPage(&w, list)
	if ids[0] != "earlier:70" || ids[1] != "e70" || ids[len(ids)-1] != "e119" || len(ids) != 51 {
		t.Fatalf("opened at the end: %d, %v ... %v", len(ids), ids[:2], ids[len(ids)-1])
	}
	list = append(list, "e120", "e121")
	if ids = windowPage(&w, list); ids[0] != "earlier:70" || ids[len(ids)-1] != "e121" {
		t.Fatalf("two more came: %v ... %v", ids[:2], ids[len(ids)-1])
	}
	if w.View(view(ids[11], "compose")) {
		t.Fatal("the 11th entry and the input under the part moved it")
	}
	if !w.View(view(ids[10], "compose")) {
		t.Fatal("the 10th entry did not move the part")
	}
	if ids = windowPage(&w, list); ids[0] != "earlier:20" || ids[len(ids)-1] != "e121" {
		t.Fatalf("moved back: %v ... %v", ids[:2], ids[len(ids)-1])
	}
	list = slices.Delete(list, 0, 1)
	w.Removed(0)
	if ids = windowPage(&w, list); ids[0] != "earlier:19" || ids[1] != "e20" {
		t.Fatalf("the first went: %v", ids[:2])
	}
	if !w.Action(ActionEvent{Screen: "chat", Node: "earlier", Action: "earlier"}) {
		t.Fatal("OK on the line not taken")
	}
	if ids = windowPage(&w, list); ids[0] != "e1" || ids[len(ids)-1] != "e121" {
		t.Fatalf("OK on the line: %v ... %v", ids[:2], ids[len(ids)-1])
	}

	list = entries(300)
	w = ListWindow{Page: 50, Ahead: 10, Max: 100}
	w.End()
	windowPage(&w, list)
	w.Action(ActionEvent{Action: "before"})
	ids = windowPage(&w, list)
	w.Action(ActionEvent{Action: "before"})
	ids = windowPage(&w, list)
	if from, to := w.Part(); from != 150 || to != 250 || ids[len(ids)-1] != "after:50" {
		t.Fatalf("moved back past Max: %d to %d, ... %v", from, to, ids[len(ids)-1])
	}
	list = append(list, "e300")
	if ids = windowPage(&w, list); ids[len(ids)-1] != "after:51" {
		t.Fatalf("one more came with the part off the end: ... %v", ids[len(ids)-1])
	}
}
