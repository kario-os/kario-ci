package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/ui"
)

func (f *fakeShell) page(i int) ui.Screen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pages[i]
}

func nodeIDs(s ui.Screen) []string {
	var out []string
	for _, n := range s.Body {
		if n.ID != "" {
			out = append(out, n.ID)
		}
	}
	return out
}

// view tells the app which nodes of its list show, and returns the list
// page it sends for it.
func (f *fakeShell) view(first, last string) ui.Screen {
	f.t.Helper()
	n := f.count()
	v, _ := json.Marshal(ui.ViewState{Screen: "list", First: first, Last: last})
	f.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventView, Value: string(v)})
	return f.page(f.wait(n, "update:list:"))
}

// A list of thousands opens on its first contacts, in a page far under
// the Shell's limit (which left those after the first thousand out of
// reach). Its end coming on the screen brings the next ones in and lets
// the first go, down to the last contact; its start coming on the screen
// brings them back; a search starts again on its first hits.
func TestLongListMovesWithTheView(t *testing.T) {
	i18ntest.SetLang(t, "en")
	list := make([]ui.Contact, 3000)
	for i := range list {
		list[i] = ui.Contact{ID: fmt.Sprintf("c%d", i+1), Name: fmt.Sprintf("Person %04d", i+1), Number: fmt.Sprintf("1380000%04d", i+1)}
	}
	f := &fakeShell{list: list}
	startContacts(t, f)
	s := f.page(f.wait(0, "reset:list:"))
	ids := nodeIDs(s)
	if len(s.Body) > listPage+3 || !s.View || ids[1] != "c:c1" || ids[len(ids)-1] != "after:2900" {
		t.Fatalf("opened: %d nodes, told what shows %v, %v ... %v", len(s.Body), s.View, ids[:2], ids[len(ids)-1])
	}
	for range 40 {
		ids = nodeIDs(s)
		last := ids[len(ids)-1]
		if !slices.Contains(ids, "c:c3000") {
			last = ids[len(ids)-2]
		} else {
			break
		}
		s = f.view(ids[len(ids)/2], last)
		if len(s.Body) > listWindow+4 {
			t.Fatalf("moving down: %d nodes", len(s.Body))
		}
	}
	ids = nodeIDs(s)
	if ids[1] != "before:2700" || ids[2] != "c:c2701" || ids[len(ids)-1] != "c:c3000" {
		t.Fatalf("at the end: %v ... %v", ids[:3], ids[len(ids)-1])
	}
	s = f.view(ids[1], ids[10])
	if ids = nodeIDs(s); ids[1] != "before:2600" || ids[2] != "c:c2601" || ids[len(ids)-1] != "after:100" {
		t.Fatalf("its start shown: %v ... %v", ids[:3], ids[len(ids)-1])
	}
	n := f.count()
	f.send(ui.Msg{T: ui.MsgAction, ScreenID: "list", Node: "q", Action: "changed", Value: "Person 29"})
	s = f.page(f.wait(n, "update:list:"))
	if ids = nodeIDs(s); len(ids) != 101 || ids[1] != "c:c2900" || ids[len(ids)-1] != "c:c2999" {
		t.Fatalf("searched: %d, %v ... %v", len(ids), ids[:2], ids[len(ids)-1])
	}
}
