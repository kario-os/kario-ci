package sdk

import (
	"cmp"
	"slices"
	"strconv"

	"github.com/kario-os/kario/ui"
)

// ListWindow is the part of a long list a page carries (a contacts list, a
// chat's messages). The Shell cuts a page at ui.MaxScreenNodes nodes, which
// leaves a list of thousands out of reach past them, and each update sends
// the whole page again. The part starts as the list's first Page entries
// (or its last, End); Page more come in at its end when the screen nears it
// (the page asks what shows with ui.Screen.View, and View takes the event),
// and at its start the same way, those at the far end going past Max. A dim
// line before the part and one after it say how many entries are there, and
// OK on them moves the part there, so a renderer that sends no view (a
// system before platform level 2) reaches every entry as well.
//
// A window serves one list on one page: the page makes the part's nodes with
// Nodes, hands its view events to View and its actions to Action, and is
// made again (Update) when either says so. The zero ListWindow carries the
// whole list.
type ListWindow struct {
	// Page: how many entries the part starts with and how many come in at a
	// time (0: the whole list); Ahead: the screen showing one of the part's
	// last Ahead entries (or first) brings more; Max: the most it carries
	// (0: no limit).
	Page, Ahead, Max int
	// BeforeName and AfterName name the lines before and after the part: a
	// line's node ID is its name, a colon and how many entries it stands for
	// (a view of the page before the part moved names other lines, and as
	// entries come in above, the Shell keeps the entry under the line in
	// place, not the line: 22-developer-api.md §2, update), and OK on it
	// runs the action of that name. "before" and "after" when empty.
	BeforeName, AfterName string

	n, from, to int
	// placed: from (and to, but with end) are the part's, else it is the
	// list's first Page entries, or with end its last. end: the part runs to
	// the list's end, however many entries come there.
	placed, end bool
	// ids: the node IDs of the entries the page carries, as Nodes last made
	// them; shown: the last view showed the line before the part or what is
	// above it, the line after it or what is below it.
	ids   []string
	shown [2]bool
}

// ListLines are what a ListWindow's lines say: Before and After, how many
// entries come before and after the part (nil: no such line), and Label,
// what OK on them reads.
type ListLines struct {
	Before, After func(n int) string
	Label         string
}

// Part is the part of the list (as Nodes last had it) the page carries: its
// first entry and its end.
func (w *ListWindow) Part() (from, to int) {
	n := w.n
	if w.Page <= 0 {
		return 0, n
	}
	to = min(w.Page, n)
	switch {
	case w.end && w.placed:
		from, to = w.from, n
	case w.end:
		from, to = n-w.Page, n
	case w.placed:
		from, to = w.from, min(w.to, n)
	}
	from = max(0, min(from, to))
	if from == to {
		// The list shrank under the part: its last entries.
		from = max(0, to-w.Page)
	}
	if w.Max > 0 {
		from = max(from, to-w.Max)
	}
	return from, to
}

// Nodes makes the page's nodes for the part of a list of n entries: item(i)
// for each entry i the part carries (one node with an ID each), under the
// line before them and over the line after them.
func (w *ListWindow) Nodes(n int, item func(i int) ui.Node, lines ListLines) []ui.Node {
	w.n = n
	from, to := w.Part()
	if w.end && w.Page > 0 {
		// Entries coming at the end join the part; its start stays.
		w.from, w.placed = from, true
	}
	out := make([]ui.Node, 0, to-from+2)
	if from > 0 && lines.Before != nil {
		out = append(out, listLine(w.name(0), from, lines.Before(from), lines.Label))
	}
	w.ids = w.ids[:0]
	for i := from; i < to; i++ {
		node := item(i)
		w.ids = append(w.ids, node.ID)
		out = append(out, node)
	}
	if to < n && lines.After != nil {
		out = append(out, listLine(w.name(1), n-to, lines.After(n-to), lines.Label))
	}
	return out
}

func listLine(name string, n int, title, label string) ui.Node {
	return ui.Node{Kind: ui.KindItem, ID: name + ":" + strconv.Itoa(n), Title: title, Style: ui.StyleDim,
		Actions: []ui.Action{{ID: name, Label: label, Primary: true}}}
}

// name is the line before the part's (side 0) or after it's (1).
func (w *ListWindow) name(side int) string {
	if side == 0 {
		return cmp.Or(w.BeforeName, "before")
	}
	return cmp.Or(w.AfterName, "after")
}

// View takes a view event of the page (App.OnView). The screen nearing the
// part's end, with entries after it, moves the part Page entries on; nearing
// its start, back. Nearing is showing one of the part's last (first) Ahead
// entries, or coming to the line after (before) it or past it; a line staying
// on the screen (the focus on it) brings no more. True: the part moved, make
// the page again.
func (w *ListWindow) View(e ViewEvent) bool {
	from, to := w.Part()
	k := len(w.ids)
	before, after := w.name(0)+":"+strconv.Itoa(from), w.name(1)+":"+strconv.Itoa(w.n-to)
	// at is where a node is on the part: an entry's index, -1 the line
	// before, k the line after; not on it, false.
	at := func(id string) (int, bool) {
		switch {
		case id == "":
			return 0, false
		case from > 0 && id == before:
			return -1, true
		case to < w.n && id == after:
			return k, true
		}
		i := slices.Index(w.ids, id)
		return i, i >= 0
	}
	f, fOn := at(e.First)
	l, lOn := at(e.Last)
	// What shows runs from First to Last in the page's order, and the
	// part's nodes are together: one end on the part and the other off it
	// is the screen going past the part's end there.
	start := from > 0 && (fOn && f < 0 || lOn && l < 0 || !fOn && e.First != "" && lOn)
	end := to < w.n && (fOn && f == k || lOn && l == k || !lOn && e.Last != "" && fOn)
	nearStart := start && !w.shown[0] || fOn && f >= 0 && f < k && f < w.Ahead
	nearEnd := end && !w.shown[1] || lOn && l >= 0 && l < k && l >= k-w.Ahead
	w.shown = [2]bool{start, end}
	switch {
	case nearEnd && to < w.n:
		return w.move(1)
	case nearStart && from > 0:
		return w.move(-1)
	}
	return false
}

// Action takes an action on the page: OK on one of the lines moves the part
// there. True: it was one, make the page again.
func (w *ListWindow) Action(e ActionEvent) bool {
	switch e.Action {
	case w.name(0):
		w.move(-1)
	case w.name(1):
		w.move(1)
	default:
		return false
	}
	return true
}

// move moves the part Page entries on (dir 1) or back (-1).
func (w *ListWindow) move(dir int) bool {
	from, to := w.Part()
	switch {
	case w.Page <= 0:
		return false
	case dir > 0 && to < w.n:
		to = min(w.n, to+w.Page)
		if w.Max > 0 {
			from = max(from, to-w.Max)
		}
	case dir < 0 && from > 0:
		from = max(0, from-w.Page)
		if w.Max > 0 && to-from > w.Max {
			to, w.end = from+w.Max, false
		}
	default:
		return false
	}
	w.from, w.to, w.placed = from, to, true
	return true
}

// Start puts the part back at the list's first Page entries (a new search).
func (w *ListWindow) Start() {
	w.placed, w.end, w.shown = false, false, [2]bool{}
}

// End puts the part at the list's last Page entries, where it stays as
// entries come at the end (a chat's newest messages) until it moves back
// past Max.
func (w *ListWindow) End() {
	w.placed, w.end, w.shown = false, true, [2]bool{}
}

// Inserted and Removed keep the part on the entries it carries as entry i
// comes into the list or goes, so the focus stays where it was: one before
// the part moves it a place. A part at the list's start stays there, so what
// comes in at the top shows. Make the page again after them.
func (w *ListWindow) Inserted(i int) {
	w.n++
	if !w.placed {
		return
	}
	if w.from > 0 && i <= w.from {
		w.from++
	}
	if i < w.to {
		w.to++
	}
}

func (w *ListWindow) Removed(i int) {
	w.n = max(0, w.n-1)
	if !w.placed {
		return
	}
	if i < w.from {
		w.from--
	}
	if i < w.to {
		w.to--
	}
}
