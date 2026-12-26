package ui

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/kario-os/kario/phonenum"
)

// matchesBefore is ContactMatches as it was before it read the pinyin in
// place and remembered the numbers' keys, with the mixed spelling (zsan)
// since.
func matchesBefore(c Contact, typed string) bool {
	q := strings.ToLower(strings.TrimSpace(typed))
	if q == "" {
		return true
	}
	if strings.Contains(strings.ToLower(c.Name), q) {
		return true
	}
	digits := strings.Trim(q, "0123456789+*#") == ""
	if !digits {
		for _, e := range c.Emails {
			if strings.Contains(strings.ToLower(e.Address), q) {
				return true
			}
		}
	}
	if digits {
		for _, n := range NumbersOf(c) {
			if strings.Contains(n.Number, q) || strings.Contains(NumberKey(n.Number), q) {
				return true
			}
		}
	}
	syl := strings.Fields(c.Pinyin)
	for i := range syl {
		full, initials := strings.Join(syl[i:], ""), ""
		for _, s := range syl[i:] {
			initials += s[:1]
		}
		if digits {
			full, initials = KeypadDigits(full), KeypadDigits(initials)
		}
		if strings.HasPrefix(full, q) || strings.HasPrefix(initials, q) || spellsMixed(syl[i:], q, digits) {
			return true
		}
	}
	return false
}

// spellsMixed: q is syl each spelt out or by its initial, the last
// perhaps in part.
func spellsMixed(syl []string, q string, digits bool) bool {
	if q == "" || len(syl) == 0 {
		return q == ""
	}
	full, initial := syl[0], syl[0][:1]
	if digits {
		full, initial = KeypadDigits(full), KeypadDigits(initial)
	}
	return strings.HasPrefix(full, q) ||
		strings.HasPrefix(q, full) && spellsMixed(syl[1:], q[len(full):], digits) ||
		strings.HasPrefix(q, initial) && spellsMixed(syl[1:], q[len(initial):], digits)
}

// pinyinRankBefore is pinyinRank by spellsMixed from each syllable on.
func pinyinRankBefore(pinyin, q string, digits bool) int {
	for i, syl := 0, strings.Fields(pinyin); i < len(syl); i++ {
		if spellsMixed(syl[i:], q, digits) {
			if i == 0 {
				return MatchName
			}
			return MatchNameLater
		}
	}
	return 0
}

// manyContacts is a book of n contacts with Chinese names, their pinyin
// and a mobile number each, as tools/perf/seed.py makes them.
func manyContacts(n int) []Contact {
	sur := [][2]string{{"\u5f20", "zhang"}, {"\u738b", "wang"}, {"\u674e", "li"}, {"\u5218", "liu"}, {"\u9648", "chen"}, {"\u6768", "yang"}, {"\u9ec4", "huang"}, {"\u8d75", "zhao"}}
	given := [][2]string{{"\u4f1f", "wei"}, {"\u82b3", "fang"}, {"\u5a1c", "na"}, {"\u654f", "min"}, {"\u9759", "jing"}, {"\u4e3d", "li"}, {"\u5f3a", "qiang"}, {"\u78ca", "lei"}, {"\u519b", "jun"}, {"\u6d0b", "yang"}}
	out := make([]Contact, n)
	for i := range out {
		s, g, h := sur[i%len(sur)], given[i/len(sur)%len(given)], given[i/len(sur)/len(given)%len(given)]
		out[i] = Contact{ID: fmt.Sprintf("c%d", i+1), Name: s[0] + g[0] + h[0], Pinyin: s[1] + " " + g[1] + " " + h[1], Number: fmt.Sprintf("13%09d", i*7919%1000000000)}
	}
	return out
}

// What a search matches is what it matched before, and the pinyin ranks
// as spellsMixed from its first syllable or a later one, for pinyin with
// any case, spaces, digits and letters outside ASCII, for numbers written
// in any way, in two regions.
func TestContactMatchesAsBefore(t *testing.T) {
	defer phonenum.SetDefault("")
	rng := rand.New(rand.NewSource(37))
	pick := func(alphabet []string, n int) string {
		var b strings.Builder
		for range n {
			b.WriteString(alphabet[rng.Intn(len(alphabet))])
		}
		return b.String()
	}
	pinyin := []string{"a", "n", "g", "z", "h", "s", "i", "w", "A", "Z", "1", " ", " ", "\t", "\u00fc", "\u00a0"}
	typed := []string{"a", "n", "g", "z", "h", "s", "Z", " ", "2", "4", "6", "9", "1", "0", "+", "*", "#"}
	numbers := []string{"13800000001", "138 0000 0001", "+86 139 1234 5678", "010-6552 0000", "10086", "1-800-FLOWERS", ""}
	names := []string{"Zhang San", "\u5f20\u4e09", "", "ZHANG"}
	matched, n := 0, 0
	for _, region := range []string{"CN", "US"} {
		phonenum.SetDefault(region)
		for range 3000 {
			c := Contact{Name: names[rng.Intn(len(names))], Pinyin: pick(pinyin, rng.Intn(14)), Number: numbers[rng.Intn(len(numbers))]}
			if rng.Intn(3) == 0 {
				c.Numbers = []ContactNumber{{Number: numbers[rng.Intn(len(numbers))]}, {Number: numbers[rng.Intn(len(numbers))]}}
			}
			if rng.Intn(5) == 0 {
				c.Emails = []ContactEmail{{Address: "Zhang.San@example.com"}}
			}
			qs := []string{pick(typed, 1+rng.Intn(4)), KeypadDigits(c.Pinyin), strings.TrimSpace(c.Pinyin)}
			if len(c.Pinyin) > 2 {
				i := rng.Intn(len(c.Pinyin) - 1)
				qs = append(qs, c.Pinyin[i:i+2], KeypadDigits(c.Pinyin[i:]))
			}
			if syl := strings.Fields(c.Pinyin); len(syl) > 1 {
				var mixed strings.Builder
				for _, s := range syl[rng.Intn(2):] {
					if rng.Intn(2) == 0 {
						s = s[:1]
					}
					mixed.WriteString(s)
				}
				qs = append(qs, mixed.String(), KeypadDigits(mixed.String()))
			}
			for _, q := range qs {
				n++
				got, want := ContactMatches(c, q), matchesBefore(c, q)
				if got != want {
					t.Fatalf("in %s, %+v typed %q: %v, before %v", region, c, q, got, want)
				}
				if rank := ContactRank(c, q); (rank > 0) != got {
					t.Fatalf("in %s, %+v typed %q: matches %v, rank %d", region, c, q, got, rank)
				}
				if lq := strings.ToLower(strings.TrimSpace(q)); lq != "" {
					digits := strings.Trim(lq, "0123456789+*#") == ""
					if got, want := pinyinRank(c.Pinyin, lq, digits), pinyinRankBefore(c.Pinyin, lq, digits); got != want {
						t.Fatalf("pinyin %q typed %q: rank %d, by spellsMixed %d", c.Pinyin, q, got, want)
					}
				}
				if got {
					matched++
				}
			}
		}
	}
	if matched < n/10 {
		t.Fatalf("only %d of %d matched: the cases say little", matched, n)
	}
}

// Each key typed in a search matches every contact of the list again: in
// a book of thousands that made tens of thousands of strings a key, the
// garbage collector's work on the 6T's cores (docs/37-motion.md §9).
func TestContactMatchesAllocatesNothing(t *testing.T) {
	list := manyContacts(3000)
	for _, q := range []string{"94", "zh", "138", "zw", "zhangwei", "zweif", "99343"} {
		match := func() {
			for _, c := range list {
				ContactMatches(c, q)
			}
		}
		rank := func() {
			for _, c := range list {
				ContactRank(c, q)
			}
		}
		match()
		if n := testing.AllocsPerRun(5, match); n != 0 {
			t.Errorf("%q typed: %v allocations to search 3000 contacts", q, n)
		}
		if n := testing.AllocsPerRun(5, rank); n != 0 {
			t.Errorf("%q typed: %v allocations to rank 3000 contacts", q, n)
		}
	}
}

// BenchmarkContactMatches is a search of 3000 contacts: one key typed in
// Contacts or Phone.
func BenchmarkContactMatches(b *testing.B) {
	list := manyContacts(3000)
	for _, q := range []string{"94", "zh", "138", "13800"} {
		b.Run("q="+q, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				for _, c := range list {
					ContactMatches(c, q)
				}
			}
		})
	}
}
