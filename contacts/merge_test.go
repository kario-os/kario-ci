package contacts

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

func outcomes(got []Imported) string {
	names := []string{"added", "merged", "same", "unreadable", "noroom"}
	var out []string
	for _, g := range got {
		out = append(out, names[g.Outcome])
	}
	return strings.Join(out, " ")
}

func one(n string) []ui.ContactNumber { return []ui.ContactNumber{{Number: n}} }

func readOnly(book string) bool { return book == "acc/ro" }

// mergeRig is a store with the contacts the merge tests import into.
func mergeRig(t *testing.T) (*Store, string, map[string]string) {
	t.Helper()
	s, path := open(t)
	ids := map[string]string{}
	for _, c := range []ui.Contact{
		{Name: "Ann", Numbers: one("1001"), Emails: []ui.ContactEmail{{Address: "a@x.test"}}},
		{Numbers: one("13900000000")},
		{Name: "Zhang Wei", Numbers: one("1002")},
		{Name: "Zhang Wei", Numbers: one("1003"), Notes: "the other one"},
		{Name: "Ro", Numbers: one("1004"), Book: "acc/ro"},
	} {
		got, err := s.Save(c)
		if err != nil {
			t.Fatal(err)
		}
		ids[c.Name+c.Notes+got.Number] = got.ID
	}
	return s, path, ids
}

var mergeList = []ui.Contact{
	{Name: "Ann", Numbers: one("1001"), Emails: []ui.ContactEmail{{Address: "A@X.TEST"}}, Notes: "met at work"},
	{Name: "ann", Numbers: one("1001")},
	{Name: "Liu", Numbers: one("139 0000 0000")},
	{Name: "Zhang Wei", Numbers: one("1005")},
	{Name: "Zhang Wei", Numbers: []ui.ContactNumber{{Number: "1003"}, {Number: "1006"}}},
	{Name: "Ro", Numbers: one("1004"), Emails: []ui.ContactEmail{{Address: "ro@x.test"}}},
	{Name: "Ro", Numbers: one("1007")},
	{Name: " "},
	{Name: "Newbie", Numbers: one("2000"), Notes: "x"},
	{Name: "NEWBIE", Numbers: one("2000"), Emails: []ui.ContactEmail{{Address: "n@x.test"}}},
	{Numbers: one("1002")},
	{Name: "Ann", Org: "ACME", Notes: "met at work"},
}

const mergeOutcomes = "merged same merged added merged same added unreadable added merged same merged"

// Each contact goes in once: merged into the contact of the same person
// (one name and a number in common, or a name for a contact that was only
// a number), new when only the name is the same, left alone in a
// read-only book; what went into the contacts there before is one change
// each, in order.
func TestImportMerging(t *testing.T) {
	s, path, ids := mergeRig(t)
	plan := s.Plan(mergeList, readOnly)
	if s.Len() != 5 || outcomes(plan) != mergeOutcomes {
		t.Fatalf("plan: %s (%d contacts)", outcomes(plan), s.Len())
	}
	before, _ := os.Stat(path)
	got, changes, err := s.ImportMerging(mergeList, readOnly)
	if err != nil {
		t.Fatal(err)
	}
	if outcomes(got) != mergeOutcomes {
		t.Fatalf("got %s", outcomes(got))
	}
	for i := range got {
		if plan[i].Outcome != got[i].Outcome || plan[i].ID != "" && plan[i].ID != got[i].ID {
			t.Errorf("%d: planned %+v, did %+v", i, plan[i], got[i])
		}
	}
	ann, liu, wei2, ro := ids["Ann1001"], ids["13900000000"], ids["Zhang Weithe other one1003"], ids["Ro1004"]
	if got[0].ID != ann || got[1].ID != ann || got[2].ID != liu || got[4].ID != wei2 || got[5].ID != ro || got[10].ID != ids["Zhang Wei1002"] {
		t.Errorf("into: %+v (%v)", got, ids)
	}
	if got[9].ID != got[8].ID || plan[8].ID != "" || plan[9].ID != "" {
		t.Errorf("the second of one file merges into the first: %+v / plan %+v", got[8:10], plan[8:10])
	}
	want := []Change{
		{ID: ann, Notes: "met at work", Org: "ACME"},
		{ID: liu, Name: "Liu"},
		{ID: wei2, Numbers: []string{"1006"}},
	}
	if !reflect.DeepEqual(changes, want) {
		t.Errorf("changes:\n%+v\nwant\n%+v", changes, want)
	}
	if s.Len() != 8 {
		t.Errorf("%d contacts", s.Len())
	}
	a, _ := s.Get(ann)
	if a.Notes != "met at work" || a.Org != "ACME" || len(a.Emails) != 1 {
		t.Errorf("Ann: %+v", a)
	}
	l, _ := s.Get(liu)
	if l.Name != "Liu" || l.Pinyin != "liu" || l.Number != "13900000000" {
		t.Errorf("Liu: %+v", l)
	}
	if r, _ := s.Get(ro); len(r.Emails) != 0 || len(r.Numbers) != 1 {
		t.Errorf("the read-only contact changed: %+v", r)
	}
	if n, _ := s.Get(got[8].ID); n.Name != "Newbie" || n.Notes != "x" || len(n.Emails) != 1 {
		t.Errorf("Newbie: %+v", n)
	}
	if again := Open(path, spell); again.Len() != 8 {
		t.Errorf("written: %d", again.Len())
	}
	if after, _ := os.Stat(path); before.ModTime().After(after.ModTime()) {
		t.Error("not written")
	}
	if got, changes, _ := s.ImportMerging(mergeList, readOnly); strings.Count(outcomes(got), "same") != len(got)-1 || changes != nil {
		t.Errorf("again: %s %+v", outcomes(got), changes)
	}
}

// A merge that would pass a limit is a new contact, unless the one there
// has the name and the numbers; a full store takes no new one.
func TestImportMergingLimits(t *testing.T) {
	s, _ := open(t)
	var eight []ui.ContactNumber
	for i := range MaxNumbers {
		eight = append(eight, ui.ContactNumber{Number: fmt.Sprint(3000 + i)})
	}
	s.Save(ui.Contact{Name: "Full", Numbers: eight, Notes: strings.Repeat("n", MaxNotes-2)})
	got, changes, err := s.ImportMerging([]ui.Contact{
		{Name: "Full", Numbers: []ui.ContactNumber{{Number: "3000"}, {Number: "4000"}}},
		{Name: "Full", Numbers: one("3001"), Notes: "more"},
	}, nil)
	if err != nil || outcomes(got) != "added same" || changes != nil {
		t.Fatalf("%s %+v %v", outcomes(got), changes, err)
	}
	for s.Len() < MaxContacts {
		s.list = append(s.list, ui.Contact{ID: fmt.Sprint("x", s.Len()), Name: fmt.Sprint("p", s.Len())})
	}
	got, _, _ = s.ImportMerging([]ui.Contact{{Name: "One more", Number: "5"}, {Name: "Full", Numbers: one("3002"), Org: "Org"}}, nil)
	if outcomes(got) != "noroom merged" {
		t.Errorf("full: %s", outcomes(got))
	}
}

// Unmerge takes out what an import added as far as it is still as the
// import left it; what the user changed since stays.
func TestUnmerge(t *testing.T) {
	s, _, ids := mergeRig(t)
	got, changes, err := s.ImportMerging(mergeList, readOnly)
	if err != nil {
		t.Fatal(err)
	}
	var added []string
	for _, g := range got {
		if g.Outcome == Added {
			added = append(added, g.ID)
		}
	}
	ann, _ := s.Get(ids["Ann1001"])
	ann.Notes = "met at work, now a friend"
	ann.Groups = nil
	if _, err := s.Save(ann); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Unmerge(append(changes, Change{ID: "gone", Name: "x"}), readOnly); err != nil || n != 3 {
		t.Fatalf("unmerged %d: %v", n, err)
	}
	if n, _ := s.DeleteIDs(added); n != len(added) {
		t.Fatalf("deleted %d of %v", n, added)
	}
	a, _ := s.Get(ids["Ann1001"])
	if a.Org != "" || a.Notes != "met at work, now a friend" {
		t.Errorf("Ann: %+v", a)
	}
	if l, _ := s.Get(ids["13900000000"]); l.Name != "13900000000" || l.Pinyin != "13900000000" {
		t.Errorf("Liu: %+v", l)
	}
	if w, _ := s.Get(ids["Zhang Weithe other one1003"]); len(w.Numbers) != 1 || w.Notes != "the other one" {
		t.Errorf("Zhang Wei: %+v", w)
	}
	if s.Len() != 5 {
		t.Errorf("%d contacts", s.Len())
	}
	if n, err := s.Unmerge(changes, readOnly); n != 0 || err != nil {
		t.Errorf("twice: %d %v", n, err)
	}
}

// A photo comes with a merge into a contact without one, and goes again.
func TestImportMergingPhoto(t *testing.T) {
	s, _ := open(t)
	bob, _ := s.Save(ui.Contact{Name: "Bob", Number: "1"})
	jpg := picture(t, 40)
	got, changes, err := s.ImportMerging([]ui.Contact{{Name: "Bob", Number: "1", PhotoData: jpg}}, nil)
	if err != nil || outcomes(got) != "merged" || len(changes) != 1 || changes[0].Photo != PhotoKey(jpg) {
		t.Fatalf("%s %+v %v", outcomes(got), changes, err)
	}
	if b, _ := s.Get(bob.ID); b.Photo != PhotoKey(jpg) || !s.HasPhoto(b.Photo) {
		t.Fatalf("%+v", b)
	}
	if got, _, _ := s.ImportMerging([]ui.Contact{{Name: "Bob", Number: "1", PhotoData: picture(t, 41)}}, nil); outcomes(got) != "same" {
		t.Errorf("another photo for a contact with one: %s", outcomes(got))
	}
	if got, _, _ := s.ImportMerging([]ui.Contact{{Name: "Cy", Number: "2", PhotoData: []byte("no picture")}}, nil); outcomes(got) != "added" {
		t.Errorf("a broken photo: %s", outcomes(got))
	}
	s.Unmerge(changes, nil)
	if b, _ := s.Get(bob.ID); b.Photo != "" {
		t.Errorf("%+v", b)
	}
}

// Prepare spells the names away from the store, which keeps the
// spelling; what is no contact comes back empty.
func TestPrepare(t *testing.T) {
	var done []int
	list := make([]ui.Contact, 250)
	for i := range list {
		list[i] = ui.Contact{Name: fmt.Sprint("P", i), Number: fmt.Sprint(i + 10)}
	}
	list[3] = ui.Contact{Name: "\t"}
	got := Prepare(list, func(n string) string { return "spelt " + n }, func(n int) { done = append(done, n) })
	if !slices.Equal(done, []int{100, 200, 250}) || got[0].Pinyin != "spelt P0" || got[3].Name != "" {
		t.Fatalf("%v %+v %+v", done, got[0], got[3])
	}
	s, _ := open(t)
	called := 0
	s.pinyin = func(n string) string { called++; return n }
	res, _, err := s.ImportMerging(got, nil)
	if err != nil || called != 0 || res[3].Outcome != Unreadable || s.Len() != 249 {
		t.Fatalf("%d spelt again, %+v, %d: %v", called, res[3], s.Len(), err)
	}
	if c, _ := s.Get(res[0].ID); c.Pinyin != "spelt p0" {
		t.Errorf("%+v", c)
	}
}
