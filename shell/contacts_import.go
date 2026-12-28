package shell

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/contacts"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// The last import of contacts from a vCard file, a contact card or the
// SIM card (contacts.go) stays in <state>/shell/contacts-import.json until
// it is undone or another import takes its place: the IDs of the contacts
// it added, and what it merged into contacts there before
// (contacts.Change: those numbers, notes and other fields themselves, as
// contacts.json has them), which the undo takes out. What concerns a
// contact since deleted goes from it (pruneImports), as from a move's
// record (switch.go).

type contactsImport struct {
	At      int64             `json:"at"`
	Source  string            `json:"source"`
	Added   []string          `json:"added,omitempty"`
	Changes []contacts.Change `json:"changes,omitempty"`
}

func (r *contactsImport) empty() bool { return len(r.Added)+len(r.Changes) == 0 }

func (c *Core) contactsImportPath() string {
	return filepath.Join(c.cfg.StateDir, "shell", "contacts-import.json")
}

func (c *Core) lastImport() *contactsImport {
	w := &c.sw
	if !w.impLoaded {
		w.impLoaded = true
		if raw, err := os.ReadFile(c.contactsImportPath()); err == nil {
			var r contactsImport
			if json.Unmarshal(raw, &r) == nil && !r.empty() {
				w.imp = &r
			}
		}
	}
	return w.imp
}

func (c *Core) saveImport() {
	r := c.sw.imp
	if r == nil {
		_ = os.Remove(c.contactsImportPath())
		return
	}
	raw, _ := json.Marshal(r)
	if err := statefile.Write(c.contactsImportPath(), raw, 0o600); err != nil {
		c.log.Printf("contacts: %v", err)
	}
}

// readContacts runs read (a file's, a card's, the SIM card's contacts)
// and spells the names away from the loop, which takes seconds for
// thousands, saying how far it got meanwhile; then offers them.
func (c *Core) readContacts(source, from string, read func() ([]ui.Contact, int, error), done func(ui.ContactsFile, error)) {
	go func() {
		list, bad, err := read()
		if err == nil {
			total, last := len(list), time.Now()
			list = contacts.Prepare(list, ime.Pinyin, func(n int) {
				if n < total && time.Since(last) >= time.Second/2 {
					last = time.Now()
					c.Post(func() { c.showToast(tr.T("Reading “%s”: %d of %d contacts…", source, n, total)) })
				}
			})
		}
		c.Post(func() {
			if err != nil {
				done(ui.ContactsFile{}, err)
				return
			}
			c.offerContacts(list, bad, source, from, done)
		})
	}()
}

// importCounts is what an import does (or would do) with source's
// contacts, bad of them unreadable before.
func importCounts(source string, got []contacts.Imported, bad int) ui.ContactsFile {
	res := ui.ContactsFile{File: source, Unreadable: bad}
	for _, g := range got {
		switch g.Outcome {
		case contacts.Added:
			res.Count++
		case contacts.Merged:
			res.Merged++
		case contacts.Same:
			res.Same++
		case contacts.Unreadable:
			res.Unreadable++
		case contacts.NoRoom:
			res.Full++
		}
	}
	res.Skipped = res.Same + res.Unreadable + res.Full
	return res
}

// someNames is the first three names and how many more.
func someNames(names []string) string {
	if len(names) > 3 {
		names = append(names[:3:3], tr.T("and %d more", len(names)-3))
	}
	return strings.Join(names, tr.T(", "))
}

// importText is the question before an import: the new contacts, the
// contacts of the same person that get what they lack, what is left out.
func importText(res ui.ContactsFile, fresh, into []string, from string) string {
	var text string
	if res.Count > 0 {
		text = tr.T("“%s” holds %d new contacts:\n%s\nFrom: %s\nAdd them to Contacts?", res.File, res.Count, someNames(fresh), from)
		if res.Merged > 0 {
			text += "\n" + tr.T("%d more go into contacts of the same person: %s", res.Merged, someNames(into))
		}
	} else {
		text = tr.T("“%s” has more for %d contacts of the same person:\n%s\nFrom: %s\nAdd it to them?", res.File, res.Merged, someNames(into), from)
	}
	if n := res.Same + res.Unreadable; n > 0 {
		text += "\n" + tr.T("%d others are in Contacts already or have no name and number", n)
	}
	if res.Full > 0 {
		text += "\n" + tr.T("%d do not fit: Contacts are full (%d)", res.Full, contacts.MaxContacts)
	}
	return text
}

// undoContactsImport takes the last import out again once the user
// agrees: the contacts it added go, and what it merged into others comes
// out of them, as far as it is still as the import left it.
func (c *Core) undoContactsImport(done func(ui.ContactsFile, error)) {
	r := c.lastImport()
	if r == nil {
		done(ui.ContactsFile{}, errors.New(tr.T("There is no import to undo")))
		return
	}
	text := tr.T("Undo the import from “%s”?\nThe %d contacts it added are deleted; what it merged into %d others comes out of them.", r.Source, len(r.Added), len(r.Changes))
	c.pushOverlay(&confirmOverlay{text: text, yes: tr.T("Undo"),
		onYes: func() {
			if c.sw.imp != r {
				done(ui.ContactsFile{}, errors.New(tr.T("There is no import to undo")))
				return
			}
			book := c.contactBook()
			deleted, unmerged := 0, 0
			var err error
			berr := book.Batch(func() {
				if deleted, err = book.DeleteIDs(r.Added); err == nil {
					unmerged, err = book.Unmerge(r.Changes, c.readOnlyBook)
				}
			})
			if err = errors.Join(err, berr); err != nil {
				done(ui.ContactsFile{}, contactsErr(err))
				return
			}
			c.sw.imp = nil
			c.saveImport()
			c.contactsChanged()
			c.log.Printf("contacts: undid the import from %s: %d deleted, %d unmerged", r.Source, deleted, unmerged)
			c.showToast(tr.T("The import from “%s” is undone", r.Source))
			done(ui.ContactsFile{File: r.Source, Count: deleted, Merged: unmerged, Undone: true}, nil)
		},
		onNo: func() { done(ui.ContactsFile{}, errors.New(ui.ErrCancelled)) }})
}

// pruneImports drops from the last import and the last move what concerns
// contacts that are gone: the undo has nothing to do there, and the merged
// numbers and notes of a deleted contact are not kept.
func (c *Core) pruneImports() {
	book := c.contactBook()
	if r := c.lastImport(); r != nil {
		added, changes := book.Existing(r.Added), keptChanges(book, r.Changes)
		if len(added) != len(r.Added) || len(changes) != len(r.Changes) {
			r.Added, r.Changes = added, changes
			if r.empty() {
				c.sw.imp = nil
			}
			c.saveImport()
		}
	}
	if r := c.switchLast(); r != nil && len(r.Changes) > 0 {
		if changes := keptChanges(book, r.Changes); len(changes) != len(r.Changes) {
			r.Changes = changes
			c.saveSwitch()
		}
	}
}

func keptChanges(book *contacts.Store, changes []contacts.Change) []contacts.Change {
	if len(changes) == 0 {
		return changes
	}
	ids := make([]string, len(changes))
	for i, d := range changes {
		ids[i] = d.ID
	}
	have := map[string]bool{}
	for _, id := range book.Existing(ids) {
		have[id] = true
	}
	var out []contacts.Change
	for _, d := range changes {
		if have[d.ID] {
			out = append(out, d)
		}
	}
	return out
}
