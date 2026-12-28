package contacts

import (
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/kario-os/kario/ui"
)

// Outcome is what importing one contact did (ImportMerging).
type Outcome int

const (
	// Added: a new contact.
	Added Outcome = iota
	// Merged: what it had more went into a contact of the same person.
	Merged
	// Same: the store has it, with all it has (or all that fits).
	Same
	// Unreadable: no name and no number.
	Unreadable
	// NoRoom: the store holds MaxContacts.
	NoRoom
)

// Imported is one imported contact's outcome and the contact it is, went
// into or is the same as ("" when Unreadable or NoRoom).
type Imported struct {
	Outcome Outcome
	ID      string
}

// Change is what an import added to a contact the store had before it,
// which Unmerge takes out again.
type Change struct {
	ID          string              `json:"id"`
	Name        string              `json:"name,omitempty"`
	Numbers     []string            `json:"numbers,omitempty"`
	Emails      []string            `json:"emails,omitempty"`
	Addresses   []ui.ContactAddress `json:"addresses,omitempty"`
	URLs        []string            `json:"urls,omitempty"`
	Notes       string              `json:"notes,omitempty"`
	Photo       string              `json:"photo,omitempty"`
	Nickname    string              `json:"nickname,omitempty"`
	Org         string              `json:"org,omitempty"`
	Title       string              `json:"title,omitempty"`
	Birthday    string              `json:"birthday,omitempty"`
	Anniversary string              `json:"anniversary,omitempty"`
}

func (d Change) empty() bool {
	return d.Name == "" && len(d.Numbers) == 0 && len(d.Emails) == 0 && len(d.Addresses) == 0 && len(d.URLs) == 0 &&
		d.Notes == "" && d.Photo == "" && d.Nickname == "" && d.Org == "" && d.Title == "" && d.Birthday == "" && d.Anniversary == ""
}

// add is d followed by what e added after it to the same contact.
func (d Change) add(e Change) Change {
	d.Name = firstOf(d.Name, e.Name)
	d.Numbers = append(d.Numbers, e.Numbers...)
	d.Emails = append(d.Emails, e.Emails...)
	d.Addresses = append(d.Addresses, e.Addresses...)
	d.URLs = append(d.URLs, e.URLs...)
	if e.Notes != "" {
		d.Notes = strings.TrimPrefix(d.Notes+"\n"+e.Notes, "\n")
	}
	d.Photo = firstOf(d.Photo, e.Photo)
	d.Nickname = firstOf(d.Nickname, e.Nickname)
	d.Org = firstOf(d.Org, e.Org)
	d.Title = firstOf(d.Title, e.Title)
	d.Birthday = firstOf(d.Birthday, e.Birthday)
	d.Anniversary = firstOf(d.Anniversary, e.Anniversary)
	return d
}

// AddChanges is list followed by more, each contact's changes in one, as
// Unmerge takes them out.
func AddChanges(list, more []Change) []Change {
	for _, d := range more {
		if i := slices.IndexFunc(list, func(x Change) bool { return x.ID == d.ID }); i >= 0 {
			list[i] = list[i].add(d)
		} else {
			list = append(list, d)
		}
	}
	return list
}

// Prepare cleans contacts to import and spells their names, the slow part
// of an import (thousands of names take seconds on a phone): it is safe to
// run away from the store, before ImportMerging, which keeps the spelling.
// each, if not nil, is called with how many are done every 100 contacts and
// at the end. What is no contact (no name, no number) comes back empty.
func Prepare(list []ui.Contact, pinyin func(string) string, each func(done int)) []ui.Contact {
	out := make([]ui.Contact, len(list))
	for i, x := range list {
		if c, err := Clean(x, pinyin); err == nil {
			out[i] = c
		}
		if each != nil && ((i+1)%100 == 0 || i+1 == len(list)) {
			each(i + 1)
		}
	}
	return out
}

// named reports whether a cleaned contact has a name other than its
// number (Clean gives one without a name its first number's).
func named(c ui.Contact) bool { return c.Name != c.Number }

// numberKeys is the NumberKey of each of a contact's numbers.
func numberKeys(c ui.Contact) []string {
	keys := make([]string, 0, len(c.Numbers))
	for _, n := range c.Numbers {
		keys = append(keys, ui.NumberKey(n.Number))
	}
	return keys
}

func within(a, b []string) bool {
	for _, k := range a {
		if !slices.Contains(b, k) {
			return false
		}
	}
	return true
}

func shared(a, b []string) int {
	n := 0
	for _, k := range a {
		if slices.Contains(b, k) {
			n++
		}
	}
	return n
}

// samePerson reports whether two contacts (x's numbers' keys xk, c's ck)
// are one person: the same name (in any case) and a number in common, or
// one of them without numbers; or one of them only a number (no name),
// all of whose numbers the other has.
func samePerson(x ui.Contact, xk []string, c ui.Contact, ck []string) bool {
	switch {
	case named(x) && named(c):
		return strings.EqualFold(x.Name, c.Name) && (len(xk) == 0 || len(ck) == 0 || shared(ck, xk) > 0)
	case named(c):
		return len(xk) > 0 && within(xk, ck)
	default:
		return len(ck) > 0 && within(ck, xk)
	}
}

// covered reports whether x has c's name (or c has none) and all its
// numbers: c brings nothing that tells the two apart.
func covered(x ui.Contact, xk []string, c ui.Contact, ck []string) bool {
	return (!named(c) || strings.EqualFold(x.Name, c.Name)) && within(ck, xk)
}

// absorb is x with what c has more: c's name if x has only a number, the
// numbers, e-mail, postal and web addresses x lacks, c's notes after x's,
// c's photo, nickname, organization, title, birthday and anniversary where
// x has none. ok is false when that would pass a limit. A photo c brings
// as PhotoData is in the change as "-", for the caller to store.
func absorb(x, c ui.Contact) (m ui.Contact, d Change, ok bool) {
	m = copyOf(x)
	d.ID = x.ID
	if !named(x) && named(c) {
		m.Name, m.Pinyin, d.Name = c.Name, c.Pinyin, c.Name
	}
	keys := numberKeys(x)
	for _, n := range c.Numbers {
		if k := ui.NumberKey(n.Number); !slices.Contains(keys, k) {
			keys = append(keys, k)
			m.Numbers = append(m.Numbers, n)
			d.Numbers = append(d.Numbers, n.Number)
		}
	}
	for _, e := range c.Emails {
		if !slices.ContainsFunc(m.Emails, func(h ui.ContactEmail) bool { return EmailKey(h.Address) == EmailKey(e.Address) }) {
			m.Emails = append(m.Emails, e)
			d.Emails = append(d.Emails, e.Address)
		}
	}
	for _, a := range c.Addresses {
		if !slices.ContainsFunc(m.Addresses, func(h ui.ContactAddress) bool { return AddressKey(h) == AddressKey(a) }) {
			m.Addresses = append(m.Addresses, a)
			d.Addresses = append(d.Addresses, a)
		}
	}
	for _, u := range c.URLs {
		if !slices.Contains(m.URLs, u) {
			m.URLs = append(m.URLs, u)
			d.URLs = append(d.URLs, u)
		}
	}
	if c.Notes != "" && !strings.Contains(x.Notes, c.Notes) {
		m.Notes = strings.TrimPrefix(x.Notes+"\n"+c.Notes, "\n")
		d.Notes = c.Notes
	}
	fill := func(have *string, add string, got *string) {
		if *have == "" && add != "" {
			*have, *got = add, add
		}
	}
	fill(&m.Nickname, c.Nickname, &d.Nickname)
	fill(&m.Org, c.Org, &d.Org)
	fill(&m.Title, c.Title, &d.Title)
	fill(&m.Birthday, c.Birthday, &d.Birthday)
	fill(&m.Anniversary, c.Anniversary, &d.Anniversary)
	if x.Photo == "" && c.PhotoData != nil {
		d.Photo = "-"
	} else {
		fill(&m.Photo, c.Photo, &d.Photo)
	}
	ok = len(m.Numbers) <= MaxNumbers && len(m.Emails) <= MaxEmails && len(m.Addresses) <= MaxAddresses &&
		len(m.URLs) <= MaxURLs && utf8.RuneCountInString(m.Notes) <= MaxNotes
	if len(m.Numbers) > 0 {
		m.Number = m.Numbers[0].Number
	}
	return m, d, ok
}

// importIndex finds the contacts an imported one could be: by name (in
// lower case, of those named) and by number (NumberKey).
type importIndex struct {
	keys   [][]string
	byName map[string][]int
	byNum  map[string][]int
}

func newImportIndex(list []ui.Contact) *importIndex {
	ix := &importIndex{byName: map[string][]int{}, byNum: map[string][]int{}}
	for i, c := range list {
		ix.keys = append(ix.keys, nil)
		ix.put(i, c)
	}
	return ix
}

// put indexes the contact at i (again, after it changed).
func (ix *importIndex) put(i int, c ui.Contact) {
	if i == len(ix.keys) {
		ix.keys = append(ix.keys, nil)
	}
	ix.keys[i] = numberKeys(c)
	if named(c) {
		n := strings.ToLower(c.Name)
		if !slices.Contains(ix.byName[n], i) {
			ix.byName[n] = append(ix.byName[n], i)
		}
	}
	for _, k := range ix.keys[i] {
		if !slices.Contains(ix.byNum[k], i) {
			ix.byNum[k] = append(ix.byNum[k], i)
		}
	}
}

func (ix *importIndex) candidates(c ui.Contact, ck []string) []int {
	var out []int
	if named(c) {
		out = append(out, ix.byName[strings.ToLower(c.Name)]...)
	}
	for _, k := range ck {
		out = append(out, ix.byNum[k]...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Existing is ids without those the store does not have.
func (s *Store) Existing(ids []string) []string {
	if len(ids) == 0 {
		return ids
	}
	have := make(map[string]bool, len(s.list))
	for _, c := range s.list {
		have[c.ID] = true
	}
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !have[id] })
}

// Plan is what ImportMerging would do with these contacts, changing
// nothing.
func (s *Store) Plan(list []ui.Contact, fixed func(book string) bool) []Imported {
	got, _, _ := s.importMerging(list, fixed, true)
	return got
}

// ImportMerging adds contacts in one write, as Import does, but merges
// each the store has already as the same person (one name and a number in
// common, or one of them only a number the other has; contacts earlier in
// list included): what it has more (absorb) goes into that contact,
// unless a book fixed reports read-only holds it or that would pass a
// limit; then it is a new contact, unless the other has its name and all
// its numbers (Same). A contact Prepare spelled keeps its spelling. It
// returns each contact's outcome and, in the order they were first
// changed, what went into contacts the store had before (Unmerge).
func (s *Store) ImportMerging(list []ui.Contact, fixed func(book string) bool) ([]Imported, []Change, error) {
	return s.importMerging(list, fixed, false)
}

func (s *Store) importMerging(list []ui.Contact, fixed func(book string) bool, dry bool) ([]Imported, []Change, error) {
	if fixed == nil {
		fixed = func(string) bool { return false }
	}
	old, seq := s.list, s.seq
	work := append([]ui.Contact(nil), s.list...)
	before := len(work)
	ix := newImportIndex(work)
	got := make([]Imported, len(list))
	var changes []Change
	at := map[string]int{} // contact ID -> index in changes
	fresh := map[string]bool{}
	changed := false
	for i, raw := range list {
		c, err := Clean(raw, nil)
		if err != nil {
			got[i] = Imported{Outcome: Unreadable}
			continue
		}
		c.ID = ""
		if c.Pinyin = strings.ToLower(oneLine(raw.Pinyin)); c.Pinyin == "" && s.pinyin != nil && !dry {
			c.Pinyin = s.pinyin(c.Name)
		}
		if c.Photo != "" && !s.HasPhoto(c.Photo) {
			c.Photo = ""
		}
		ck := numberKeys(c)
		same, into, cover, best := -1, -1, -1, -1
		var merged ui.Contact
		var d Change
		for _, j := range ix.candidates(c, ck) {
			x := work[j]
			if !samePerson(x, ix.keys[j], c, ck) {
				continue
			}
			m, dj, ok := absorb(x, c)
			switch {
			case dj.empty():
				if same < 0 {
					same = j
				}
			case ok && !fixed(x.Book):
				if n := shared(ck, ix.keys[j]); n > best {
					best, into, merged, d = n, j, m, dj
				}
			case covered(x, ix.keys[j], c, ck):
				if cover < 0 {
					cover = j
				}
			}
		}
		if into >= 0 && same < 0 && d.Photo == "-" {
			d.Photo = ""
			if dry {
				d.Photo = "-"
			} else if s.takePhoto(&c) == nil {
				merged.Photo, d.Photo = c.Photo, c.Photo
			}
			if d.empty() {
				same, into = into, -1
			}
		}
		switch {
		case same >= 0:
			got[i] = Imported{Outcome: Same, ID: work[same].ID}
		case into >= 0:
			work[into] = merged
			ix.put(into, merged)
			changed = true
			got[i] = Imported{Outcome: Merged, ID: merged.ID}
			if into >= before {
				continue
			}
			if k, ok := at[merged.ID]; ok {
				changes[k] = changes[k].add(d)
			} else {
				at[merged.ID] = len(changes)
				changes = append(changes, d)
			}
		case cover >= 0:
			got[i] = Imported{Outcome: Same, ID: work[cover].ID}
		case len(work) >= MaxContacts:
			got[i] = Imported{Outcome: NoRoom}
		default:
			if dry {
				c.PhotoData = nil
			} else if s.takePhoto(&c) != nil {
				c.Photo = ""
			}
			s.seq++
			c.ID = "c" + strconv.Itoa(s.seq)
			c.Book = s.bookOf(c.Book)
			work = append(work, c)
			ix.put(len(work)-1, c)
			fresh[c.ID], changed = true, true
			got[i] = Imported{Outcome: Added, ID: c.ID}
		}
	}
	if dry {
		s.seq = seq
		for i := range got {
			if fresh[got[i].ID] {
				got[i].ID = ""
			}
		}
		return got, changes, nil
	}
	if !changed {
		return got, nil, nil
	}
	s.list = work
	if err := s.commit(old); err != nil {
		s.seq = seq
		return nil, nil, err
	}
	return got, changes, nil
}

// Unmerge takes out of contacts what imports added to them (their
// changes), as far as it is still as they left it: a note or a field the
// user has changed since stays, as does a contact a book fixed reports
// read-only holds, or one that would be left with no name and no number.
// It says how many contacts changed, in one write.
func (s *Store) Unmerge(changes []Change, fixed func(book string) bool) (int, error) {
	if fixed == nil {
		fixed = func(string) bool { return false }
	}
	n := 0
	var err error
	berr := s.Batch(func() {
		for _, d := range changes {
			i := s.at(d.ID)
			if i < 0 || fixed(s.list[i].Book) {
				continue
			}
			x := s.list[i]
			c := unmerged(x, d)
			if reflect.DeepEqual(c, x) || c.Name == "" && len(c.Numbers) == 0 {
				continue
			}
			c.Number = ""
			if _, err = s.Save(c); err != nil {
				return
			}
			n++
		}
	})
	if err == nil {
		err = berr
	}
	if err != nil {
		return 0, err
	}
	return n, nil
}

// unmerged is x without what d added.
func unmerged(x ui.Contact, d Change) ui.Contact {
	c := copyOf(x)
	if d.Name != "" && x.Name == d.Name {
		c.Name = ""
	}
	gone := map[string]bool{}
	for _, n := range d.Numbers {
		gone[ui.NumberKey(n)] = true
	}
	c.Numbers = slices.DeleteFunc(c.Numbers, func(n ui.ContactNumber) bool { return gone[ui.NumberKey(n.Number)] })
	c.Emails = slices.DeleteFunc(c.Emails, func(e ui.ContactEmail) bool {
		return slices.ContainsFunc(d.Emails, func(a string) bool { return EmailKey(a) == EmailKey(e.Address) })
	})
	c.Addresses = slices.DeleteFunc(c.Addresses, func(a ui.ContactAddress) bool {
		return slices.ContainsFunc(d.Addresses, func(b ui.ContactAddress) bool { return AddressKey(a) == AddressKey(b) })
	})
	c.URLs = slices.DeleteFunc(c.URLs, func(u string) bool { return slices.Contains(d.URLs, u) })
	if d.Notes != "" {
		if c.Notes == d.Notes {
			c.Notes = ""
		} else if rest, ok := strings.CutSuffix(c.Notes, "\n"+d.Notes); ok {
			c.Notes = rest
		}
	}
	drop := func(have *string, added string) {
		if added != "" && *have == added {
			*have = ""
		}
	}
	drop(&c.Photo, d.Photo)
	drop(&c.Nickname, d.Nickname)
	drop(&c.Org, d.Org)
	drop(&c.Title, d.Title)
	drop(&c.Birthday, d.Birthday)
	drop(&c.Anniversary, d.Anniversary)
	return c
}
