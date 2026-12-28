package ui

import (
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/kario-os/kario/phonenum"
)

// ContactGroup is a group of contacts (contacts.groups): its members are
// contact IDs.
type ContactGroup struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Members []string `json:"members"`
}

// ContactGroupArgs: contacts.group's Op is ContactGroupCreate (Name),
// ContactGroupRename (ID, Name), ContactGroupDelete (ID: the contacts
// stay), ContactGroupAdd or ContactGroupRemove (ID, Contacts); it answers
// the group (ContactGroupDelete: the ID alone).
type ContactGroupArgs struct {
	Op       string   `json:"op"`
	ID       string   `json:"id,omitempty"`
	Name     string   `json:"name,omitempty"`
	Contacts []string `json:"contacts,omitempty"`
}

const (
	ContactGroupCreate = "create"
	ContactGroupRename = "rename"
	ContactGroupDelete = "delete"
	ContactGroupAdd    = "add"
	ContactGroupRemove = "remove"
)

// ContactMergeArgs: contacts.merge keeps the first contact with the names,
// numbers, e-mail and postal addresses, notes and groups of the others
// (its photo, or the first of theirs), and deletes the others; it answers
// the contact kept.
type ContactMergeArgs struct {
	IDs []string `json:"ids"`
}

// ContactPhotoArgs: contacts.photo takes a photo of the library the app
// may see (Media, its ID as media.pick handed it over) and answers
// the Photo a contact saved with it shows: the photo's middle square,
// at most ContactPhotoSide pixels, as a JPEG of at most
// ContactPhotoBytes.
type ContactPhotoArgs struct {
	Media string `json:"media"`
}

type ContactPhotoRes struct {
	Photo string `json:"photo"`
}

const (
	ContactPhotoSide  = 256
	ContactPhotoBytes = 48 << 10
)

// ContactBook is an address book a contacts account syncs (contacts.books):
// its ID (a Contact's Book), its name on the server, the account's name
// (the Kario account, or the server's host), and whether new contacts go
// to it. No book is the default when they stay on the phone. A ReadOnly
// book's contacts come from the server and are not changed on the phone;
// no contact goes into it.
type ContactBook struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Account  string `json:"account"`
	Default  bool   `json:"default,omitempty"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

// ContactDate is a contact's birthday and anniversary as contacts.dates
// gives them to the system's calendar app (Contact's formats): only
// contacts with one.
type ContactDate struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Birthday    string `json:"birthday,omitempty"`
	Anniversary string `json:"anniversary,omitempty"`
}

// BookPhone, as a new contact's Book, keeps it on the phone alone.
const BookPhone = "phone"

// SpeedDial is a key of the standby screen's speed dial (contacts.speeddial):
// holding Key there calls Number, a number of the contact ID, whose name
// is Name.
type SpeedDial struct {
	Key    string `json:"key"`
	ID     string `json:"id,omitempty"`
	Name   string `json:"name,omitempty"`
	Number string `json:"number"`
}

// SpeedDialArgs: contacts.speeddial without Key reads the keys assigned;
// with Key and Number it puts on Key the contact with that number (ID, when
// given, names the contact), with Key alone it frees the key. It answers
// the keys assigned, in SpeedDialKeys' order.
type SpeedDialArgs struct {
	Key    string `json:"key,omitempty"`
	ID     string `json:"id,omitempty"`
	Number string `json:"number,omitempty"`
}

// SpeedDialKeys are the keys a contact can be put on: 1 is voicemail's on
// other phones, and 0 lights the torch.
const SpeedDialKeys = "23456789"

// ContactDateParts reads a Contact's Birthday or Anniversary: its year (0
// for "--MM-DD", a date without one), month and day; ok is false for
// anything else (29 February is a date without a year, or in a leap year).
func ContactDateParts(s string) (y, m, d int, ok bool) {
	num := func(t string) int {
		n := 0
		for _, c := range t {
			if c < '0' || c > '9' {
				return -1
			}
			n = n*10 + int(c-'0')
		}
		return n
	}
	switch {
	case len(s) == 10 && s[4] == '-' && s[7] == '-':
		y, m, d = num(s[:4]), num(s[5:7]), num(s[8:])
		if y < 1 {
			return 0, 0, 0, false
		}
	case len(s) == 7 && s[:2] == "--" && s[4] == '-':
		m, d = num(s[2:4]), num(s[5:])
	default:
		return 0, 0, 0, false
	}
	days := [13]int{0, 31, 29, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
	if m < 1 || m > 12 || d < 1 || d > days[m] {
		return 0, 0, 0, false
	}
	if m == 2 && d == 29 && y != 0 && (y%4 != 0 || y%100 == 0 && y%400 != 0) {
		return 0, 0, 0, false
	}
	return y, m, d, true
}

// NumbersOf is a contact's numbers: Numbers, or Number alone in a contact
// written before numbers had labels.
func NumbersOf(c Contact) []ContactNumber {
	if len(c.Numbers) > 0 {
		return c.Numbers
	}
	if c.Number != "" {
		return []ContactNumber{{Number: c.Number, Label: NumberMobile}}
	}
	return nil
}

// NumberKey is how numbers are compared, as phone-smsd compares them
// (phonenum.Key): E.164 when the number has a length its country uses,
// read in the process's region (phonenum.Default: the shell's region,
// PHONE_REGION in an app), so "138 0013 8000", "+86 138-0013-8000" and
// "0086 13800138000" are one in China; a short code as its digits; a
// "number" with letters (a company's name) lower-cased. Remembered for the
// region (numberKey).
func NumberKey(number string) string { return numberKey(number) }

// NumberText is a number as the phone shows it (phonenum.Display): one
// written with a country code in the national form for the region's own
// numbers, grouped after +<country code> for the others; one written
// nationally, a short code or a name as written.
func NumberText(number string) string { return phonenum.Display(number, phonenum.Default()) }

var keypadDigit = map[rune]byte{}

func init() {
	for d, letters := range []string{"", "", "abc", "def", "ghi", "jkl", "mno", "pqrs", "tuv", "wxyz"} {
		for _, r := range letters {
			keypadDigit[r] = byte('0' + d)
		}
	}
}

// KeypadDigits spells letters as the 9-key keypad's digits ("zs" is "97");
// other characters are left out.
func KeypadDigits(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if d, ok := keypadDigit[r]; ok {
			b.WriteByte(d)
		}
	}
	return b.String()
}

// ContactDuplicates are the sets of contacts that look like one person:
// they share a number (as NumberKey compares them), or have the same name
// in any case (a name that is only the contact's number does not count).
// Each set holds IDs in the list's order, the sets in the order of their
// first contact.
func ContactDuplicates(list []Contact) [][]string {
	parent := make([]int, len(list))
	for i := range parent {
		parent[i] = i
	}
	var root func(int) int
	root = func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	join := func(a, b int) {
		if ra, rb := root(a), root(b); ra != rb {
			parent[max(ra, rb)] = min(ra, rb)
		}
	}
	first := map[string]int{}
	for i, c := range list {
		keys := []string{}
		if n := strings.ToLower(strings.TrimSpace(c.Name)); n != "" && c.Name != c.Number {
			keys = append(keys, "name:"+n)
		}
		for _, n := range NumbersOf(c) {
			if k := NumberKey(n.Number); k != "" {
				keys = append(keys, "number:"+k)
			}
		}
		for _, k := range keys {
			if j, ok := first[k]; ok {
				join(i, j)
			} else {
				first[k] = i
			}
		}
	}
	sets := map[int][]string{}
	var order []int
	for i, c := range list {
		r := root(i)
		if _, ok := sets[r]; !ok {
			order = append(order, r)
		}
		sets[r] = append(sets[r], c.ID)
	}
	var out [][]string
	for _, r := range order {
		if len(sets[r]) > 1 {
			out = append(out, sets[r])
		}
	}
	return out
}

// ContactMatches is the search of every contacts list (smart dialling in
// Phone, the search of Contacts): what was typed is in the name, in a
// number, in an e-mail address (unless it is digits alone), or spells the
// pinyin from any syllable on, each syllable spelt out or by its initial,
// the last perhaps in part ("zs", "zhangs", "zsan", "san"); digits also
// match those spelt on the 9-key keypad ("97", "9726", "726").
func ContactMatches(c Contact, typed string) bool {
	q := strings.ToLower(strings.TrimSpace(typed))
	if q == "" {
		return true
	}
	if strings.Contains(strings.ToLower(c.Name), q) {
		return true
	}
	digits := keypadOnly(q)
	if !digits {
		for _, e := range c.Emails {
			if strings.Contains(strings.ToLower(e.Address), q) {
				return true
			}
		}
	}
	if digits {
		if len(c.Numbers) == 0 && c.Number != "" && numberHas(c.Number, q) {
			return true
		}
		for _, n := range c.Numbers {
			if numberHas(n.Number, q) {
				return true
			}
		}
	}
	return pinyinRank(c.Pinyin, q, digits) > 0
}

// keypadOnly: what was typed is the keypad's digits, + * and #.
func keypadOnly(q string) bool {
	for i := 0; i < len(q); i++ {
		if b := q[i]; (b < '0' || b > '9') && b != '+' && b != '*' && b != '#' {
			return false
		}
	}
	return true
}

// How a contact matched what was typed (ContactRank), the better the
// higher.
const (
	// MatchNumber: a number, or the name, holds the digits typed; an
	// e-mail address holds what was typed.
	MatchNumber = iota + 1
	// MatchNumberStart: the digits start a number (as written, as compared
	// (NumberKey) or that without the region's own country code) or the
	// name.
	MatchNumberStart
	// MatchNameLater: the pinyin spells what was typed from a later
	// syllable on ("san"), or the name holds what was typed, not digits.
	MatchNameLater
	// MatchName: the pinyin spells what was typed from the first syllable
	// on ("zs", "zhangs", "zsan"), or the name starts with it, not digits.
	MatchName
)

// ContactRank is how contact c matched what was typed (Match*), 0 when it
// did not (ContactMatches); nothing typed is MatchName. Smart dialling
// lists the best first; Contacts' search keeps its order.
func ContactRank(c Contact, typed string) int {
	q := strings.ToLower(strings.TrimSpace(typed))
	if q == "" {
		return MatchName
	}
	if !keypadOnly(q) {
		name := strings.ToLower(c.Name)
		if strings.HasPrefix(name, q) {
			return MatchName
		}
		if rank := pinyinRank(c.Pinyin, q, false); rank > 0 {
			return rank
		}
		if strings.Contains(name, q) {
			return MatchNameLater
		}
		for _, e := range c.Emails {
			if strings.Contains(strings.ToLower(e.Address), q) {
				return MatchNumber
			}
		}
		return 0
	}
	rank := pinyinRank(c.Pinyin, q, true)
	if rank > 0 {
		return rank
	}
	switch {
	case strings.HasPrefix(c.Name, q):
		return MatchNumberStart
	case strings.Contains(c.Name, q):
		rank = MatchNumber
	}
	if len(c.Numbers) == 0 && c.Number != "" {
		rank = max(rank, numberRank(c.Number, q))
	}
	for _, n := range c.Numbers {
		if rank == MatchNumberStart {
			break
		}
		rank = max(rank, numberRank(n.Number, q))
	}
	return rank
}

// numberRank is MatchNumberStart or MatchNumber for digits typed that
// start or are in number, else 0.
func numberRank(number, q string) int {
	if strings.HasPrefix(number, q) {
		return MatchNumberStart
	}
	k, own := numberKeyOwn(number)
	switch {
	case strings.HasPrefix(k, q) || strings.HasPrefix(strings.TrimPrefix(k, own), q):
		return MatchNumberStart
	case strings.Contains(number, q) || strings.Contains(k, q):
		return MatchNumber
	}
	return 0
}

// pinyinRank is MatchName when q spells the syllables of pinyin from the
// first one on, MatchNameLater from a later one, else 0: each syllable
// spelt out or by its initial, the last perhaps in part ("zhangsan",
// "zhangs", "zs", "zsan"; later "san"), as written or, digits, on the
// keypad (KeypadDigits).
func pinyinRank(pinyin, q string, digits bool) int {
	if len(q) < 64 && ascii(pinyin) {
		return pinyinStarts(pinyin, q, digits)
	}
	switch {
	case pinyinWords(pinyin, q, digits, false):
		return MatchName
	case pinyinWords(pinyin, q, digits, true):
		return MatchNameLater
	}
	return 0
}

// pinyinStarts is pinyinRank for an ASCII pinyin and fewer than 64 bytes
// typed: bit o of first is set when the syllables so far, from the first
// one on, can spell q[:o], of later when they can from any. It reads
// pinyin where it is instead of making those strings: each key typed
// matches every contact of a list of thousands again.
func pinyinStarts(pinyin, q string, digits bool) int {
	first, later, rank := uint64(1), uint64(1), 0
	for i := 0; i < len(pinyin) && first|later != 0; {
		if asciiSpace(pinyin[i]) {
			i++
			continue
		}
		e := i + 1
		for e < len(pinyin) && !asciiSpace(pinyin[e]) {
			e++
		}
		syl := pinyin[i:e]
		_, typed := keyOf(syl[0], digits)
		var nextFirst, nextLater uint64
		for o := range len(q) {
			bit := uint64(1) << o
			if (first|later)&bit == 0 {
				continue
			}
			n, whole := spelt(syl, q[o:], digits)
			if n > 0 && o+n == len(q) {
				if first&bit != 0 {
					return MatchName
				}
				rank = MatchNameLater
			}
			var to uint64
			if whole {
				to |= 1 << (o + n)
			}
			if !typed {
				to |= bit
			} else if n > 0 {
				to |= 1 << (o + 1)
			}
			if first&bit != 0 {
				nextFirst |= to
			}
			if later&bit != 0 {
				nextLater |= to
			}
		}
		first, later = nextFirst, nextLater|1
		if rank > 0 {
			later = 0
		}
		i = e
	}
	return rank
}

// spelt is how much of rest syllable syl spells from its start, and
// whether all of it does.
func spelt(syl, rest string, digits bool) (int, bool) {
	n := 0
	for i := 0; i < len(syl); i++ {
		b, ok := keyOf(syl[i], digits)
		if !ok {
			continue
		}
		if n == len(rest) || b != rest[n] {
			return n, false
		}
		n++
	}
	return n, true
}

// keyOf is how a byte of an ASCII pinyin is typed: as written or, digits,
// its letter's key on the keypad (other bytes are not typed).
func keyOf(b byte, digits bool) (byte, bool) {
	if !digits {
		return b, true
	}
	if 'A' <= b && b <= 'Z' {
		b += 'a' - 'A'
	}
	if b < 'a' || b > 'z' {
		return 0, false
	}
	return keypadOf[b-'a'], true
}

// pinyinWords: q spells the syllables of pinyin, as strings.Fields splits
// them, from the first one on or, later, from any (pinyinRank for any
// pinyin).
func pinyinWords(pinyin, q string, digits, later bool) bool {
	reach := make([]bool, len(q)+1)
	for i, s := range strings.Fields(pinyin) {
		reach[0] = reach[0] || i == 0 || later
		full, initial := s, s[:1]
		if digits {
			full, initial = KeypadDigits(full), KeypadDigits(initial)
		}
		next := make([]bool, len(q)+1)
		for o := range len(q) {
			if !reach[o] {
				continue
			}
			rest := q[o:]
			if strings.HasPrefix(full, rest) {
				return true
			}
			if strings.HasPrefix(rest, full) {
				next[o+len(full)] = true
			}
			if strings.HasPrefix(rest, initial) {
				next[o+len(initial)] = true
			}
		}
		reach = next
	}
	return false
}

// keypadOf is keypadDigit of the letters a to z.
var keypadOf = [26]byte([]byte("22233344455566677778889999"))

func ascii(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// asciiSpace is what strings.Fields splits ASCII at.
func asciiSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\v' || b == '\f' || b == '\r'
}

// numberHas: digits typed are in the number as written or as compared
// (NumberKey).
func numberHas(number, q string) bool {
	return strings.Contains(number, q) || strings.Contains(numberKey(number), q)
}

// numberKeys remembers NumberKey of the numbers read, for the region it
// was read in: each key typed in a search reads every number of the list
// again, and the Shell every number of the contacts at each save, which
// costs more than the rest of the match or the save's sort. own is "+"
// and the region's country code.
var numberKeys struct {
	sync.Mutex
	region, own string
	keys        map[string]string
}

func numberKey(number string) string {
	k, _ := numberKeyOwn(number)
	return k
}

// numberKeyOwn is numberKey and the region's own "+<country code>".
func numberKeyOwn(number string) (string, string) {
	region := phonenum.Default()
	numberKeys.Lock()
	defer numberKeys.Unlock()
	if numberKeys.region != region || len(numberKeys.keys) >= 1<<14 {
		numberKeys.region, numberKeys.own, numberKeys.keys = region, "", map[string]string{}
		if r := phonenum.Lookup(region); r != nil && r.CC != "" {
			numberKeys.own = "+" + r.CC
		}
	}
	k, ok := numberKeys.keys[number]
	if !ok {
		k = phonenum.Key(number, region)
		numberKeys.keys[number] = k
	}
	return k, numberKeys.own
}
