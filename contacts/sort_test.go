package contacts

import (
	"fmt"
	"math/rand"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// thousands is a list of n contacts in no order.
func thousands(n int) []ui.Contact {
	out := make([]ui.Contact, n)
	for i := range out {
		k := i * 7919 % n
		out[i] = ui.Contact{ID: fmt.Sprint("c", i), Name: fmt.Sprintf("Name %04d", k), Pinyin: fmt.Sprintf("name %04d", k),
			Number: fmt.Sprintf("1390000%04d", i), Numbers: []ui.ContactNumber{{Number: fmt.Sprintf("1390000%04d", i), Label: ui.NumberMobile}}}
	}
	return out
}

// Every save sorts the whole list again on the Shell's loop: with
// thousands of contacts the sort made two strings at each of tens of
// thousands of comparisons. It makes each contact's key once, in the same
// order as before (by pinyin, then name; the order they came in for the
// same key).
func TestSortMakesEachKeyOnce(t *testing.T) {
	s := &Store{list: thousands(3000)}
	s.list = append(s.list, ui.Contact{ID: "same", Name: "Name 0005", Pinyin: "name 0005"})
	rng := rand.New(rand.NewSource(1))
	shuffle := func() { rng.Shuffle(len(s.list), func(i, j int) { s.list[i], s.list[j] = s.list[j], s.list[i] }) }
	shuffle()
	first := ""
	for _, c := range s.list {
		if c.Name == "Name 0005" {
			first = c.ID
			break
		}
	}
	s.sort()
	for i := 1; i < len(s.list); i++ {
		if sortKey(s.list[i-1]) > sortKey(s.list[i]) {
			t.Fatalf("not sorted at %d: %q before %q", i, s.list[i-1].Name, s.list[i].Name)
		}
	}
	if s.list[5].ID != first {
		t.Fatalf("of two with one key, %s first, not %s that came first", s.list[5].ID, first)
	}
	if n := testing.AllocsPerRun(3, func() { shuffle(); s.sort() }); n > 2*3000 {
		t.Fatalf("a sort of 3000 contacts: %v allocations", n)
	}
}

// BenchmarkSaveAmongThousands is a contact saved in a store of 3000 (the
// Shell's loop does it for the Contacts app; docs/37-motion.md §9). loop
// is what the loop pays with the file written behind it (SaveLater: sort,
// numbers indexed, the list handed over; the writer runs meanwhile, the
// newest list only); written is a save written on the spot, as the loop
// paid before and the writer pays now (sort, the file written, numbers
// indexed).
func BenchmarkSaveAmongThousands(b *testing.B) {
	open := func(b *testing.B) (*Store, ui.Contact) {
		s := Open(filepath.Join(b.TempDir(), "contacts.json"), func(name string) string { return name })
		if err := s.Seed(thousands(3000)); err != nil {
			b.Fatal(err)
		}
		c, err := s.Save(ui.Contact{Name: "Zed", Number: "13811112222"})
		if err != nil {
			b.Fatal(err)
		}
		return s, c
	}
	b.Run("loop", func(b *testing.B) {
		s, c := open(b)
		posted := make(chan func(), 1<<12)
		s.WriteBehind(func(f func()) { posted <- f }, nil)
		done := func(_ ui.Contact, err error) {
			if err != nil {
				b.Error(err)
			}
		}
		b.ReportAllocs()
		for i := 0; b.Loop(); i++ {
			c.Name = fmt.Sprint("Zed ", i%10)
			s.SaveLater(c, done)
			for len(posted) > 0 {
				(<-posted)()
			}
		}
		if !s.Flush(time.Minute) {
			b.Fatal("still writing")
		}
	})
	b.Run("written", func(b *testing.B) {
		s, c := open(b)
		b.ReportAllocs()
		var err error
		for i := 0; b.Loop(); i++ {
			c.Name = fmt.Sprint("Zed ", i%10)
			if c, err = s.Save(c); err != nil {
				b.Fatal(err)
			}
		}
	})
}
