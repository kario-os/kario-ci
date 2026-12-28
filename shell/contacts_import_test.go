package shell

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// posted runs the Shell's posted work until cond holds.
func posted(t *testing.T, c *Core, cond func() bool) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for !cond() {
		select {
		case f := <-c.ev:
			f()
		case <-deadline:
			t.Fatal("what was posted did not come to it")
		}
	}
}

// importMenu asks for an import as app and gives the system's menu.
func importMenu(t *testing.T, c *Core, b *broker, app *App, r *answer) *menuOverlay {
	t.Helper()
	b.dispatchContacts(app, req(ui.CapContactsImport, nil), r.reply)
	m, ok := c.overlays[len(c.overlays)-1].(*menuOverlay)
	if !ok {
		t.Fatalf("no menu: %+v %+v", c.overlays, r)
	}
	c.popOverlay(m)
	return m
}

// A vCard's contacts of people Contacts has merge into theirs; the import
// is kept, and undone (from the menu or by the Contacts app, asking) it
// takes out the new contacts and what went into the others. A third
// party's app cannot ask for the undo; what concerns a deleted contact
// goes from the record.
func TestImportContactsMergeAndUndo(t *testing.T) {
	mgr := &App{M: &Manifest{ID: appContacts, Name: "Contacts", Permissions: []string{ui.PermContacts}}, running: true}
	other := &App{M: &Manifest{ID: "com.example.crm", Name: "CRM", Permissions: []string{ui.PermContacts}, installed: true}, running: true}
	c, b := contactsRig(t, mgr, other)
	c.ev = make(chan func(), 64)
	book := c.contactBook()
	ann, _ := book.Save(ui.Contact{Name: "Ann", Number: "1"})
	liu, _ := book.Save(ui.Contact{Number: "13900000000"})
	vcf := "BEGIN:VCARD\r\nFN:Ann\r\nTEL:1\r\nEMAIL:ann@x.test\r\nEND:VCARD\r\nBEGIN:VCARD\r\nFN:Bo\r\nTEL:2\r\nEND:VCARD\r\n" +
		"BEGIN:VCARD\r\nFN:Liu\r\nTEL:139 0000 0000\r\nEND:VCARD\r\nBEGIN:VCARD\r\nFN:ann\r\nTEL:1\r\nEND:VCARD\r\n"
	c.files.add("friends.vcf", []byte(vcf), c.now())
	var r answer
	m := importMenu(t, c, b, mgr, &r)
	if len(m.entries) != 1 {
		t.Fatalf("an undo with nothing to undo: %+v", m.entries)
	}
	m.entries[0].run()
	posted(t, c, func() bool { return len(c.overlays) > 0 })
	want := tr.T("“%s” holds %d new contacts:\n%s\nFrom: %s\nAdd them to Contacts?", "friends.vcf", 1, "Bo", "Contacts") + "\n" +
		tr.T("%d more go into contacts of the same person: %s", 2, "Ann"+tr.T(", ")+"13900000000") + "\n" +
		tr.T("%d others are in Contacts already or have no name and number", 1)
	confirm(t, c, want).onYes()
	res, _ := r.data.(ui.ContactsFile)
	if r.err != nil || res != (ui.ContactsFile{File: "friends.vcf", Count: 1, Merged: 2, Same: 1, Skipped: 1}) {
		t.Fatalf("import: %+v %+v", r, res)
	}
	if a, _ := book.Get(ann.ID); len(a.Emails) != 1 {
		t.Fatalf("Ann: %+v", a)
	}
	if l, _ := book.Get(liu.ID); l.Name != "Liu" {
		t.Fatalf("Liu: %+v", l)
	}
	if c.toast == nil || c.toast.body != tr.T("Added %d contacts, merged %d into contacts of the same person", 1, 2) {
		t.Fatalf("toast %+v", c.toast)
	}
	raw, err := os.ReadFile(c.contactsImportPath())
	if err != nil || !strings.Contains(string(raw), `"source":"friends.vcf"`) || !strings.Contains(string(raw), "ann@x.test") {
		t.Fatalf("the record: %s %v", raw, err)
	}

	b.dispatchContacts(other, req(ui.CapContactsImport, ui.ContactsImportArgs{Undo: true}), r.reply)
	if r.err == nil || len(c.overlays) != 0 {
		t.Fatalf("a third party's undo: %+v", r)
	}
	m = importMenu(t, c, b, mgr, &r)
	if last := m.entries[len(m.entries)-1]; last.key != "u" || last.label != tr.T("Undo the import from “%s”", "friends.vcf") {
		t.Fatalf("the menu's undo: %+v", last)
	}
	m.entries[len(m.entries)-1].run()
	confirm(t, c, tr.T("Undo the import from “%s”?\nThe %d contacts it added are deleted; what it merged into %d others comes out of them.", "friends.vcf", 1, 2)).onNo()
	if !ui.Cancelled(r.err) || book.Len() != 3 {
		t.Fatalf("no: %+v", r)
	}

	b.dispatchContacts(mgr, req(ui.CapContactsImport, ui.ContactsImportArgs{Undo: true}), r.reply)
	confirm(t, c, "friends.vcf").onYes()
	res, _ = r.data.(ui.ContactsFile)
	if r.err != nil || res != (ui.ContactsFile{File: "friends.vcf", Count: 1, Merged: 2, Undone: true}) || book.Len() != 2 {
		t.Fatalf("undo: %+v %+v", r, res)
	}
	if a, _ := book.Get(ann.ID); len(a.Emails) != 0 {
		t.Fatalf("Ann: %+v", a)
	}
	if l, _ := book.Get(liu.ID); l.Name != "13900000000" {
		t.Fatalf("Liu: %+v", l)
	}
	if _, err := os.Stat(c.contactsImportPath()); !os.IsNotExist(err) {
		t.Fatalf("the record is still there: %v", err)
	}
	b.dispatchContacts(mgr, req(ui.CapContactsImport, ui.ContactsImportArgs{Undo: true}), r.reply)
	if r.err == nil || r.err.Error() != tr.T("There is no import to undo") {
		t.Fatalf("twice: %+v", r)
	}

	m = importMenu(t, c, b, mgr, &r)
	m.entries[0].run()
	posted(t, c, func() bool { return len(c.overlays) > 0 })
	confirm(t, c, "Bo").onYes()
	b.dispatchContacts(mgr, req(ui.CapContactsDelete, ui.ContactIDArgs{ID: ann.ID}), r.reply)
	if r.err != nil || len(c.lastImport().Changes) != 1 || c.lastImport().Changes[0].ID != liu.ID {
		t.Fatalf("after Ann went: %+v %+v", r, c.lastImport())
	}
	if raw, _ := os.ReadFile(c.contactsImportPath()); strings.Contains(string(raw), "ann@x.test") {
		t.Fatalf("a deleted contact's part kept: %s", raw)
	}
	c.sw.imp, c.sw.impLoaded = nil, false
	if r := c.lastImport(); r == nil || len(r.Added) != 1 {
		t.Fatalf("read again: %+v", r)
	}
}

// Contacts the store has in full, and contacts that do not fit, are said
// before anything is added; a file that only adds to contacts there asks
// so.
func TestImportContactsTexts(t *testing.T) {
	res := ui.ContactsFile{File: "a.vcf", Merged: 4, Same: 1, Unreadable: 1, Full: 2}
	got := importText(res, nil, []string{"A", "B", "C", "D"}, "Contacts")
	want := tr.T("“%s” has more for %d contacts of the same person:\n%s\nFrom: %s\nAdd it to them?", "a.vcf", 4, strings.Join([]string{"A", "B", "C", tr.T("and %d more", 1)}, tr.T(", ")), "Contacts") +
		"\n" + tr.T("%d others are in Contacts already or have no name and number", 2) + "\n" + tr.T("%d do not fit: Contacts are full (%d)", 2, 5000)
	if got != want {
		t.Fatalf("%q\nwant %q", got, want)
	}
}

// The SIM card's contacts come through telephonyd's phonebook.read; one
// whose number Contacts has without a name gives it the name.
func TestImportSIMMerges(t *testing.T) {
	st := newSwitchTest(t)
	c := st.c
	c.tel.Sim = "ready"
	st.svcs.mu.Lock()
	st.svcs.phonebook = []map[string]any{{"index": 1, "name": "\u5218\u963f\u59e8", "number": "13800138000"}, {"index": 2, "name": "\u738b\u5e08\u5085", "number": "+8613912345678"}}
	st.svcs.mu.Unlock()
	book := c.contactBook()
	aunt, _ := book.Save(ui.Contact{Number: "138 0013 8000"})
	mgr := &App{M: &Manifest{ID: appContacts, Name: "Contacts", Permissions: []string{ui.PermContacts}}, running: true}
	var r answer
	m := importMenu(t, c, c.broker, mgr, &r)
	if len(m.entries) != 1 || m.entries[0].key != "s" {
		t.Fatalf("%+v", m.entries)
	}
	m.entries[0].run()
	st.pump("the dialog", func() bool { return len(c.overlays) > 0 })
	want := tr.T("“%s” holds %d new contacts:\n%s\nFrom: %s\nAdd them to Contacts?", tr.T("The SIM card"), 1, "\u738b\u5e08\u5085", "Contacts") + "\n" +
		tr.T("%d more go into contacts of the same person: %s", 1, "138 0013 8000")
	confirm(t, c, want).onYes()
	if res, _ := r.data.(ui.ContactsFile); r.err != nil || res.Count != 1 || res.Merged != 1 {
		t.Fatalf("%+v", r)
	}
	if x, _ := book.Get(aunt.ID); x.Name != "\u5218\u963f\u59e8" || len(x.Numbers) != 1 {
		t.Fatalf("%+v", x)
	}
	if l := st.log.String(); strings.Contains(l, "13800138000") || strings.Contains(l, "\u5218") {
		t.Fatalf("content in the log:\n%s", l)
	}
	m = importMenu(t, c, c.broker, mgr, &r)
	m.entries[0].run()
	st.pump("the answer", func() bool { return r.n == 2 })
	if res, _ := r.data.(ui.ContactsFile); r.err != nil || res.Same != 2 || len(c.overlays) != 0 {
		t.Fatalf("again: %+v %+v", r, c.overlays)
	}
}
