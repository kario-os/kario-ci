package main

import (
	"slices"
	"testing"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/ui"
)

// A contact's Options › Speed dial shows the keys 2 to 9 for the number in
// focus: a free key takes it, a key with another contact asks first, the
// key it is on frees it; the number's row says which keys it is on.
func TestSpeedDialFromContact(t *testing.T) {
	i18ntest.SetLang(t, "en")
	ann := ui.Contact{ID: "c1", Name: "Ann", Number: "1001", Book: "a1/b1",
		Numbers: []ui.ContactNumber{{Number: "1001", Label: ui.NumberMobile}, {Number: "1002", Label: ui.NumberWork}}}
	bob := ui.SpeedDial{Key: "3", ID: "c7", Name: "Bob", Number: "2001"}
	f := &fakeShell{list: []ui.Contact{ann}, books: []ui.ContactBook{{ID: "a1/b1", Name: "Contacts", Default: true}},
		dials: []ui.SpeedDial{bob}}
	startContacts(t, f)
	f.send(action("list", "c:c1", ui.ActionOpen))
	view := f.page(f.wait(0, "push:view:Ann"))
	if !slices.ContainsFunc(view.Actions, func(a ui.Action) bool { return a.ID == "speeddial" }) {
		t.Fatalf("view actions %+v", view.Actions)
	}

	n := f.count()
	f.send(action("view", "n:1", "speeddial"))
	page := f.page(f.wait(n, "push:speeddial:Speed dial · 1002"))
	if len(page.Body) != len(ui.SpeedDialKeys)+1 || page.Body[0].Title != "Not set" || page.Body[0].Actions[0].ID != "sk-set" {
		t.Fatalf("speed dial page %+v", page.Body)
	}
	if b := page.Body[1]; b.Title != "Bob" || b.Actions[0].ID != "sk-set" || b.Actions[0].Confirm != "Key 3 calls Bob now. Put Ann on it instead?" {
		t.Errorf("a key with another contact: %+v", b)
	}

	n = f.count()
	f.send(action("speeddial", "sk:2", "sk-set"))
	f.wait(n, "toast:Speed dial 2: Ann")
	f.wait(n, "pop")
	view = f.page(f.wait(n, "update:view:Ann"))
	if view.Body[1].ID != "n:1" || view.Body[1].Subtitle != "Work · Speed dial 2" || view.Body[0].Subtitle != "Mobile" {
		t.Errorf("number rows after assigning: %+v", view.Body)
	}
	f.mu.Lock()
	got := slices.Clone(f.dials)
	f.mu.Unlock()
	if want := []ui.SpeedDial{{Key: "2", ID: "c1", Name: "Ann", Number: "1002"}, bob}; !slices.Equal(got, want) {
		t.Errorf("keys %+v, want %+v", got, want)
	}

	n = f.count()
	f.send(action("view", "n:1", "speeddial"))
	page = f.page(f.wait(n, "push:speeddial:"))
	if a := page.Body[0].Actions; len(a) != 1 || a[0].ID != "sk-clear" {
		t.Fatalf("the number's own key: %+v", page.Body[0])
	}
	n = f.count()
	f.send(action("speeddial", "sk:2", "sk-clear"))
	f.wait(n, "toast:Speed dial 2 removed")
	view = f.page(f.wait(n, "update:view:Ann"))
	if view.Body[1].Subtitle != "Work" {
		t.Errorf("number row after removing: %+v", view.Body[1])
	}
	f.mu.Lock()
	got = slices.Clone(f.dials)
	f.mu.Unlock()
	if !slices.Equal(got, []ui.SpeedDial{bob}) {
		t.Errorf("keys after removing %+v", got)
	}
}
