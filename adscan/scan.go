package adscan

import (
	"bytes"
	"debug/elf"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

// MaxFindings bounds what a scan reports: enough to act on, and an answer
// a submission cannot blow up.
const MaxFindings = 100

// Finding is a match of the list in a file: where, what, and whose.
type Finding struct {
	File string `json:"file"`
	// Line and Column (1-based; the column in bytes) in a text file;
	// Offset, in bytes, in any.
	Line   int `json:"line,omitempty"`
	Column int `json:"column,omitempty"`
	Offset int `json:"offset"`
	// Symbol is the native module's dynamic symbol the match is in.
	Symbol string `json:"symbol,omitempty"`
	// Match is the list's domain or marker; Entry and Kind its entry's.
	Match string `json:"match"`
	Entry string `json:"entry"`
	Kind  string `json:"kind"`
	// More counts its other matches in the file.
	More int `json:"more,omitempty"`
}

func (f Finding) String() string {
	if f.Kind == KindUnscanned {
		return fmt.Sprintf("%s: cannot be scanned: %s", f.File, f.Match)
	}
	at := f.File
	if f.Line > 0 {
		at += fmt.Sprintf(":%d:%d", f.Line, f.Column)
	} else {
		at += fmt.Sprintf(" at byte %d", f.Offset)
	}
	if f.Symbol != "" {
		at += " (dynamic symbol " + f.Symbol + ")"
	}
	s := fmt.Sprintf("%s: %s [%s: %s]", at, f.Match, f.Kind, f.Entry)
	if f.More > 0 {
		s += fmt.Sprintf(", %d more in the file", f.More)
	}
	return s
}

// Summary is the first max findings and how many more there are.
func Summary(found []Finding, max int) string {
	var parts []string
	for i, f := range found {
		if i == max {
			parts = append(parts, fmt.Sprintf("and %d more", len(found)-max))
			break
		}
		parts = append(parts, f.String())
	}
	return strings.Join(parts, "; ")
}

// Error refuses an app or a program for what the scan found in it.
type Error struct{ Findings []Finding }

func (e *Error) Error() string {
	if e.Unscanned() {
		return "it has compressed data the scan for third-party advertising or tracking cannot look into, which Kario does not allow (" + Section + "): " + Summary(e.Findings, 5)
	}
	return "found third-party advertising or tracking, which Kario does not allow (" + Section + "): " + Summary(e.Findings, 5)
}

// Unscanned is whether every finding is compressed data the scan could
// not look into, none a match of the list.
func (e *Error) Unscanned() bool {
	return !slices.ContainsFunc(e.Findings, func(f Finding) bool { return f.Kind != KindUnscanned })
}

// pattern is what the matcher looks for: a domain (lowercase; wild, its
// last label "*" left off), a marker, or a package marker's slashed form.
type pattern struct {
	text, match  string
	entry        int
	domain, wild bool
	pkg          bool
}

// Scanner finds a list's domains and markers.
type Scanner struct {
	list *List
	pats []pattern
	m    *matcher
}

// New is a scanner of l.
func New(l *List) *Scanner {
	s := &Scanner{list: l}
	for i, e := range l.Entries {
		for _, d := range e.Domains {
			p := pattern{text: d, match: d, entry: i, domain: true}
			if strings.HasSuffix(d, ".*") {
				p.text, p.wild = strings.TrimSuffix(d, "*"), true
			}
			s.pats = append(s.pats, p)
		}
		for _, mk := range e.Markers {
			pk := packageRe.MatchString(mk)
			s.pats = append(s.pats, pattern{text: mk, match: mk, entry: i, pkg: pk})
			if pk {
				s.pats = append(s.pats, pattern{text: strings.ReplaceAll(mk, ".", "/"), match: mk, entry: i, pkg: true})
			}
		}
	}
	keys := make([]string, len(s.pats))
	for i, p := range s.pats {
		keys[i] = strings.ToLower(p.text)
	}
	s.m = newMatcher(keys)
	return s
}

// List is the list the scanner looks for.
func (s *Scanner) List() *List { return s.list }

// Files scans a package's files (pkg.Package's Data), in name order, and
// what is compressed in them.
func (s *Scanner) Files(files map[string][]byte) []Finding {
	u := s.unpacker()
	var out []Finding
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if out = append(out, u.file(name, files[name], 0)...); len(out) >= MaxFindings {
			return out[:MaxFindings]
		}
	}
	return out
}

// Dir scans an unpacked package or program, its signature (META/) aside.
func (s *Scanner) Dir(fsys fs.FS) ([]Finding, error) {
	u := s.unpacker()
	var out []Finding
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && p == "META":
			return fs.SkipDir
		case !d.Type().IsRegular() || len(out) >= MaxFindings:
			return nil
		}
		raw, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		out = append(out, u.file(p, raw, 0)...)
		return nil
	})
	if len(out) > MaxFindings {
		out = out[:MaxFindings]
	}
	return out, err
}

// File scans one file and what is compressed in it, as a package of that
// one file: the first match of each domain or marker in each, and how many
// more there are.
func (s *Scanner) File(name string, raw []byte) []Finding {
	return s.unpacker().file(name, raw, 0)
}

// scan finds the list in raw but for the spans (in order) that the scans
// of its members cover.
func (s *Scanner) scan(name string, raw []byte, skip []span) []Finding {
	var syms *elfSyms
	if bytes.HasPrefix(raw, []byte(elf.ELFMAG)) {
		syms = elfSymbols(raw)
	}
	text := utf8.Valid(raw) && bytes.IndexByte(raw, 0) < 0
	var at lineAt
	first := map[string]int{}
	var out []Finding
	s.m.scan(raw, func(pi, end int) {
		p := &s.pats[pi]
		start := end - len(p.text)
		if !p.at(raw, start, end) || inSpans(skip, start) {
			return
		}
		if k, ok := first[p.match]; ok {
			out[k].More++
			return
		}
		e := s.list.Entries[p.entry]
		f := Finding{File: name, Offset: start, Match: p.match, Entry: e.Name, Kind: e.Kind}
		if text {
			f.Line, f.Column = at.find(raw, start)
		}
		if syms != nil {
			f.Symbol = syms.at(raw, start)
		}
		first[p.match] = len(out)
		out = append(out, f)
	})
	return out
}

// lineAt is the line and column of the matches in a text, counted from
// the last one: matches end in order and hold no newline, so one that
// starts before the last is on its line.
type lineAt struct{ off, line, start int }

func (l *lineAt) find(raw []byte, off int) (line, column int) {
	if l.line == 0 {
		l.line = 1
	}
	if off > l.off {
		if n := bytes.Count(raw[l.off:off], []byte{'\n'}); n > 0 {
			l.line += n
			l.start = l.off + bytes.LastIndexByte(raw[l.off:off], '\n') + 1
		}
		l.off = off
	}
	return l.line, off - l.start + 1
}

func lower(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

func hostByte(c byte) bool { return 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-' }

func identByte(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '_'
}

// at says whether the pattern's text at [i, j) is a whole domain or
// marker: a domain not inside a longer host name, a marker in its case,
// a package not inside a longer one, a class name not inside a longer
// word (it may go on: GDTSplashAdDelegate).
func (p *pattern) at(raw []byte, i, j int) bool {
	if p.domain {
		if i > 0 && hostByte(lower(raw[i-1])) {
			return false
		}
		if p.wild {
			return j < len(raw) && 'a' <= lower(raw[j]) && lower(raw[j]) <= 'z'
		}
		return j == len(raw) || !hostByte(lower(raw[j])) && (raw[j] != '.' || j+1 == len(raw) || !hostByte(lower(raw[j+1])))
	}
	if string(raw[i:j]) != p.text {
		return false
	}
	if p.pkg {
		if i > 0 {
			if c := raw[i-1]; 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '_' || c == '.' {
				return false
			}
		}
		return j == len(raw) || !identByte(raw[j])
	}
	if i > 0 {
		if c := raw[i-1]; 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' {
			return false
		}
	}
	return true
}

// elfSyms is where a native module keeps its dynamic symbols' names
// (.dynstr) and which names those are.
type elfSyms struct {
	lo, hi int
	names  map[string]bool
}

func elfSymbols(raw []byte) (e *elfSyms) {
	defer func() {
		if recover() != nil {
			e = nil
		}
	}()
	f, err := elf.NewFile(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	sec := f.Section(".dynstr")
	if sec == nil || sec.Type == elf.SHT_NOBITS || sec.Offset > uint64(len(raw)) || sec.Size > uint64(len(raw))-sec.Offset {
		return nil
	}
	syms, err := f.DynamicSymbols()
	if err != nil {
		return nil
	}
	e = &elfSyms{lo: int(sec.Offset), hi: int(sec.Offset + sec.Size), names: map[string]bool{}}
	for _, s := range syms {
		e.names[s.Name] = true
	}
	return e
}

// at is the dynamic symbol whose name has the byte at off, or "".
func (e *elfSyms) at(raw []byte, off int) string {
	if off < e.lo || off >= e.hi {
		return ""
	}
	i := e.lo + bytes.LastIndexByte(raw[e.lo:off], 0) + 1
	j := bytes.IndexByte(raw[off:e.hi], 0)
	if j < 0 {
		j = e.hi
	} else {
		j += off
	}
	if name := string(raw[i:j]); e.names[name] {
		return name
	}
	return ""
}

// matcher finds all of a set of lowercase strings in any case in one pass
// (Aho-Corasick), as a table of states by byte class: an upper-case letter
// is in its lower case's class, the bytes no string has share class 0.
type matcher struct {
	class [256]uint8
	width int
	next  []int32
	out   [][]int32
}

func newMatcher(pats []string) *matcher {
	m := &matcher{width: 1}
	for _, p := range pats {
		for i := 0; i < len(p); i++ {
			if m.class[p[i]] == 0 {
				m.class[p[i]] = uint8(m.width)
				m.width++
			}
		}
	}
	for c := 'A'; c <= 'Z'; c++ {
		m.class[c] = m.class[c+'a'-'A']
	}
	w := m.width
	add := func() int32 {
		m.out = append(m.out, nil)
		for range w {
			m.next = append(m.next, -1)
		}
		return int32(len(m.out) - 1)
	}
	add()
	for pi, p := range pats {
		s := int32(0)
		for i := 0; i < len(p); i++ {
			c := int(m.class[p[i]])
			if m.next[int(s)*w+c] < 0 {
				t := add()
				m.next[int(s)*w+c] = t
			}
			s = m.next[int(s)*w+c]
		}
		m.out[s] = append(m.out[s], int32(pi))
	}
	fail := make([]int32, len(m.out))
	var queue []int32
	for c := range w {
		if t := m.next[c]; t < 0 {
			m.next[c] = 0
		} else {
			queue = append(queue, t)
		}
	}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		m.out[s] = append(m.out[s], m.out[fail[s]]...)
		for c := range w {
			t := m.next[int(s)*w+c]
			if t < 0 {
				m.next[int(s)*w+c] = m.next[int(fail[s])*w+c]
				continue
			}
			fail[t] = m.next[int(fail[s])*w+c]
			queue = append(queue, t)
		}
	}
	return m
}

// scan calls found with each string's index and the offset just past it,
// for every place it is in b, in the order the places end.
func (m *matcher) scan(b []byte, found func(pat, end int)) {
	s := int32(0)
	for i, c := range b {
		s = m.next[int(s)*m.width+int(m.class[c])]
		for _, pi := range m.out[s] {
			found(int(pi), i+1)
		}
	}
}
