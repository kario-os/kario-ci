package main

import (
	"fmt"
	"slices"
	"testing"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

func bodyIDs(s ui.Screen) []string {
	var out []string
	for _, n := range s.Body {
		if n.ID != "" {
			out = append(out, n.ID)
		}
	}
	return out
}

func (f *fakePages) count(capName string) int {
	n := 0
	for _, r := range f.called {
		if r.cap == capName {
			n++
		}
	}
	return n
}

// With thousands of contacts the main page carried every one with a
// number, over the Shell's limit: it cut the page at the first thousand
// nodes, those after out of reach. The page now carries the first
// listPage, more as its end comes on the screen, back as its start does,
// and what typed digits find the same way; coming back to the app reads
// the contacts again only after the Shell said they changed.
func TestThousandsOfContactsOnTheMainPage(t *testing.T) {
	list := make([]ui.Contact, 3000)
	for i := range list {
		list[i] = ui.Contact{ID: fmt.Sprintf("c%d", i+1), Name: fmt.Sprintf("Person %04d", i+1), Number: fmt.Sprintf("1390000%04d", i+1)}
	}
	f := &fakePages{answers: map[string]any{ui.CapContacts: list}}
	d := newDialer(f)
	d.reload(f.Reset)
	s := f.top()
	ids := bodyIDs(s)
	if len(s.Body) > listPage+6 || !s.View || ids[len(ids)-1] != "after:2900" || ids[len(ids)-2] != "c:13900000100" {
		t.Fatalf("main page: %d nodes, told what shows %v, ends %v", len(s.Body), s.View, ids[len(ids)-2:])
	}
	for range 40 {
		if ids = bodyIDs(f.top()); slices.Contains(ids, "c:13900003000") {
			break
		}
		d.viewed(sdk.ViewEvent{Screen: "main", First: ids[len(ids)/2], Last: ids[len(ids)-2]})
		if n := len(f.top().Body); n > listWindow+6 {
			t.Fatalf("moving down: %d nodes", n)
		}
	}
	if ids[1] != "before:2700" || ids[2] != "c:13900002701" || ids[len(ids)-1] != "c:13900003000" {
		t.Fatalf("at the end: %v ... %v", ids[:3], ids[len(ids)-1])
	}
	d.viewed(sdk.ViewEvent{Screen: "main", First: ids[1], Last: ids[10]})
	if ids = bodyIDs(f.top()); ids[1] != "before:2600" || ids[len(ids)-1] != "after:100" {
		t.Fatalf("its start shown: %v ... %v", ids[:2], ids[len(ids)-1])
	}
	d.action(sdk.ActionEvent{Screen: "main", Node: "number", Action: "changed", Value: "139"})
	if ids = bodyIDs(f.top()); len(ids) != listPage+2 || ids[1] != "c:13900000001" || ids[len(ids)-1] != "after:2900" {
		t.Fatalf("typed 139: %d, %v ... %v", len(ids), ids[:2], ids[len(ids)-1])
	}
	d.action(sdk.ActionEvent{Screen: "main", Node: "number", Action: "changed", Value: "1390000299"})
	if ids = bodyIDs(f.top()); len(ids) != 11 || ids[1] != "c:13900002990" {
		t.Fatalf("typed 1390000299: %v", ids)
	}
	d.reload(f.Reset)
	if n := f.count(ui.CapContacts); n != 1 {
		t.Fatalf("came back with no change told: %d reads of the contacts", n)
	}
	d.event(ui.EventContacts, "")
	d.reload(f.Reset)
	if n := f.count(ui.CapContacts); n != 2 {
		t.Fatalf("came back after a change: %d reads of the contacts", n)
	}
}
