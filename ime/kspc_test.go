package ime

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

// Keystrokes per character (KSPC) on everyday messages
// (testdata/corpus.json), typed by a user who knows where every word is:
// what a method needs at best, without errors. Every key goes through
// Handle and what the field gets is checked. The published figures to
// compare with (docs/16 §7): MacKenzie 2002, English words and spaces on
// the 9-key pad, 1.0072 with Nokia's dictionary (T9) and 2.0342 multi-tap;
// Liu 2010, Chinese messages on 9-key phones, under 4 for the phrase
// methods (Nokia's on the 6131, T9 on a Samsung), errors and corrections
// included, and at least 4.88 for pinyin one character at a time, counting
// Chinese characters and punctuation.

type corpusFile struct {
	Zh       []zhLine `json:"zh"`
	ZhModern []zhLine `json:"zh_modern"`
	En       []string `json:"en"`
	EnModern []string `json:"en_modern"`
}

type zhLine struct {
	Text   string `json:"text"`
	Pinyin string `json:"pinyin"`
}

func readCorpus(t testing.TB) corpusFile {
	t.Helper()
	var c corpusFile
	raw, err := os.ReadFile("testdata/corpus.json")
	if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// zhUnit is a character of a Chinese line: Han with its syllable, or a
// mark without.
type zhUnit struct{ ch, syl string }

func zhUnits(t testing.TB, l zhLine) []zhUnit {
	t.Helper()
	syls := strings.Fields(l.Pinyin)
	var out []zhUnit
	for _, r := range l.Text {
		u := zhUnit{ch: string(r)}
		if unicode.Is(unicode.Han, r) {
			if len(syls) == 0 {
				t.Fatalf("%s: a syllable short", l.Text)
			}
			u.syl, syls = syls[0], syls[1:]
		}
		out = append(out, u)
	}
	if len(syls) > 0 {
		t.Fatalf("%s: %d syllables over", l.Text, len(syls))
	}
	return out
}

func joinUnits(us []zhUnit) string {
	var b strings.Builder
	for _, u := range us {
		b.WriteString(u.ch)
	}
	return b.String()
}

func ksRune(r rune) Key    { return Key{Name: "rune", Rune: r} }
func ksNamed(n string) Key { return Key{Name: n} }

func ksRepeat(k Key, n int) []Key {
	out := make([]Key, n)
	for i := range out {
		out[i] = k
	}
	return out
}

func ksRunes(s string) []Key {
	var out []Key
	for _, r := range s {
		out = append(out, ksRune(r))
	}
	return out
}

// typist presses keys on an engine: it counts them, keeps what the field
// gets (what Handle returns, and a rune it leaves to the field) and times
// each key.
type typist struct {
	e             *Engine
	keys          int
	out           strings.Builder
	took          []time.Duration
	picks, firsts int
	hard          []string
	slow          time.Duration
	slowest       string // the slowest key, and the input it left
}

func (ty *typist) press(ks ...Key) {
	for _, k := range ks {
		k.Before = ty.out.String()
		t0 := time.Now()
		handled, text := ty.e.Handle(k)
		d := time.Since(t0)
		if d > ty.slow {
			ty.slow, ty.slowest = d, fmt.Sprintf("%s%q, input %q", k.Name, k.Rune, ty.e.buf)
		}
		ty.took = append(ty.took, d)
		ty.keys++
		ty.out.WriteString(text)
		if !handled && k.Name == "rune" {
			ty.out.WriteRune(k.Rune)
		}
	}
}

// pickKeys take candidate i of what e shows. On the 9-key pad OK takes the
// first; Down numbers the page (Down again turns it, not on the
// suggestions after a commit) and a digit takes one, or Right steps to it
// and OK takes it, whichever is fewer. On a keyboard (pinyin: Down leaves
// an English word) Down turns the page, space or a digit takes one; the suggestions after a commit want Right
// first, then a digit (where the engine takes one) or Right to it and OK.
func pickKeys(e *Engine, i int) []Key {
	next := e.assoc && !e.Composing()
	if e.Keypad == T9Pad {
		p := i / pageSize
		switch {
		case i == 0:
			return []Key{ksNamed("enter")}
		case next && p == 0, !next && 2+p < i+1:
			return append(ksRepeat(ksNamed("down"), 1+p), ksRune(rune('1'+i%pageSize)))
		}
		return append(ksRepeat(ksNamed("right"), i), ksNamed("enter"))
	}
	if next {
		if ks := []Key{ksNamed("right"), ksRune(rune('1' + i%pageSize))}; i < pageSize && takes(e, ks, e.cands[i].Text) {
			return ks
		}
		return append(ksRepeat(ksNamed("right"), i+1), ksNamed("enter"))
	}
	ks := ksRepeat(ksNamed("down"), i/pageSize)
	if i%pageSize == 0 {
		return append(ks, ksRune(' '))
	}
	return append(ks, ksRune(rune('1'+i%pageSize)))
}

func clone(e *Engine) *Engine {
	c := *e
	return &c
}

// takes: keys ks put text in, tried on a copy of e that learns nothing.
func takes(e *Engine, ks []Key, text string) bool {
	c := clone(e)
	c.user = nil
	out := ""
	for _, k := range ks {
		_, s := c.Handle(k)
		out += s
	}
	return out == text
}

// takeQuietly does to a composition what committing candidate i does,
// without learning: the exploring typist's copy of the engine.
func takeQuietly(e *Engine, i int) {
	c := e.cands[i]
	rest := ""
	if c.Consumed < len(e.buf) {
		rest = strings.TrimLeft(e.buf[c.Consumed:], "'")
	}
	e.Cancel()
	if rest != "" {
		e.buf = rest
		e.refresh()
	}
}

// option is a way to type what comes next: its keys, how many characters
// they type, and the candidates they take (firsts: the first shown).
type option struct {
	keys          []Key
	n             int
	picks, firsts int
	hard          []string // pieces that took three keys or more to take
}

// fewer: fewer keys a character, then more characters.
func (o option) fewer(p option) bool {
	if a, b := len(o.keys)*p.n, len(p.keys)*o.n; a != b {
		return a < b
	}
	return o.n > p.n
}

// zhTypist types Chinese lines, each step the way with the fewest keys a
// character among: a suggestion after the last commit, the syllables of
// the next one to six characters (on a keyboard their initials too)
// followed by the candidates that type them, or (strokes) the fewest
// strokes after which the character shows.
type zhTypist struct {
	typist
	strokes map[string]string
}

func (z *zhTypist) line(t testing.TB, us []zhUnit) {
	t.Helper()
	z.e.Cancel()
	z.out.Reset()
	for i := 0; i < len(us); {
		var o option
		switch {
		case us[i].syl == "" && z.e.Mode == Stroke:
			// 1 is a stroke: * opens the symbol table (the Shell's), whose
			// first page has the Chinese marks six to a row, in the order
			// of the 9-key pad's list; Right and Down to the mark, OK.
			z.press(ksRune('*'))
			z.e.WantSymbols = false
			k := slices.Index(marks.punct, us[i].ch)
			if k < 0 {
				t.Fatalf("the symbol table has no %s", us[i].ch)
			}
			z.keys += k%6 + k/6 + 1
			z.out.WriteString(us[i].ch)
			i++
			continue
		case us[i].syl == "":
			o = z.mark(t, us[i].ch)
		default:
			o = z.best(t, us, i)
		}
		at := z.out.Len()
		z.press(o.keys...)
		if got, want := z.out.String()[at:], joinUnits(us[i:i+o.n]); got != want {
			t.Fatalf("%s %s: typed %q for %q with %v", z.e.Keypad, z.e.Mode, got, want, o.keys)
		}
		z.picks += o.picks
		z.firsts += o.firsts
		z.hard = append(z.hard, o.hard...)
		i += o.n
	}
}

func (z *zhTypist) best(t testing.TB, us []zhUnit, i int) option {
	t.Helper()
	end := i
	for end < len(us) && us[end].syl != "" {
		end++
	}
	want := joinUnits(us[i:end])
	var opts []option
	if z.e.assoc && !z.e.Composing() {
		for k, c := range z.e.cands {
			if k < 2*pageSize && c.Text != "" && strings.HasPrefix(want, c.Text) {
				opts = append(opts, option{keys: pickKeys(z.e, k), n: utf8.RuneCountInString(c.Text), picks: 1, firsts: b2i(k == 0)})
			}
		}
	}
	add := func(o option) { opts = append(opts, o) }
	switch {
	case z.e.Mode == Stroke:
		if o, ok := z.stroke(us[i].ch); ok {
			add(o)
		}
	default:
		z.compose(us[i:min(end, i+4)], false, add)
		if z.e.Keypad == QWERTY {
			z.compose(us[i:min(end, i+4)], true, add)
		}
	}
	if len(opts) == 0 {
		t.Fatalf("%s %s: no way to type %s in %s", z.e.Keypad, z.e.Mode, us[i].ch, want)
	}
	best := opts[0]
	for _, o := range opts[1:] {
		if o.fewer(best) {
			best = o
		}
	}
	return best
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// compose types the syllables of us (or their initials) one after another
// into one composition; after each it tries to take what they type so far
// (takeAll) and adds the way it found.
func (z *zhTypist) compose(us []zhUnit, initials bool, add func(option)) {
	c := clone(z.e)
	var keys []Key
	ends := make([]int, len(us))
	n := 0
	for k, u := range us {
		s := u.syl
		if initials {
			s = s[:1]
		}
		if c.Keypad == T9Pad {
			s = T9(s)
		}
		for _, r := range s {
			keys = append(keys, ksRune(r))
			c.Handle(ksRune(r))
		}
		n += len(s)
		ends[k] = n
		if initials && k == 0 {
			continue
		}
		if o, ok := takeAll(clone(c), us[:k+1], ends[:k+1], keys); ok {
			add(o)
		}
	}
}

// takeAll takes candidates in turn until the composition c of us is
// typed: each time the longest that types what is left and covers its
// syllables' input (ends) exactly, on the first ten pages as shown or (on
// the 9-key pad) after * picked another spelling, with the fewest keys.
func takeAll(c *Engine, us []zhUnit, ends []int, typed []Key) (option, bool) {
	o := option{keys: slices.Clone(typed), n: len(us)}
	for done := 0; done < len(us); {
		base := 0
		if done > 0 {
			base = ends[done-1]
		}
		var keys []Key
		var from *Engine
		size, at := 0, 0
		for s := 0; s <= 5; s++ {
			e := c
			if s > 0 {
				if c.Keypad != T9Pad || s >= len(c.spells) {
					break
				}
				e = clone(c)
				for range s {
					e.Handle(ksRune('*'))
				}
			}
			for k, cand := range e.cands {
				if k >= 10*pageSize {
					break
				}
				m := utf8.RuneCountInString(cand.Text)
				if m < size || done+m > len(us) || cand.Text != joinUnits(us[done:done+m]) || cand.Consumed != ends[done+m-1]-base {
					continue
				}
				if ks := append(ksRepeat(ksRune('*'), s), pickKeys(e, k)...); m > size || len(ks) < len(keys) {
					keys, from, size, at = ks, e, m, k
				}
			}
		}
		if size == 0 {
			return option{}, false
		}
		o.keys = append(o.keys, keys...)
		o.picks++
		o.firsts += b2i(len(keys) == 1)
		if len(keys) >= 3 {
			o.hard = append(o.hard, fmt.Sprintf("%s:%d", joinUnits(us[done:done+size]), len(keys)))
		}
		takeQuietly(from, at)
		c = from
		done += size
	}
	return o, true
}

// stroke types the fewest strokes of ch after which it shows on the first
// ten pages, and takes it.
func (z *zhTypist) stroke(ch string) (option, bool) {
	code, ok := z.strokes[ch]
	if !ok {
		return option{}, false
	}
	var best option
	c := clone(z.e)
	for m := 1; m <= len(code); m++ {
		c.Handle(ksRune(rune(code[m-1])))
		for k, cand := range c.cands {
			if k >= 10*pageSize {
				break
			}
			if cand.Text == ch {
				o := option{keys: append(ksRunes(code[:m]), pickKeys(c, k)...), n: 1, picks: 1, firsts: b2i(k == 0)}
				if best.n == 0 || len(o.keys) < len(best.keys) {
					best = o
				}
				break
			}
		}
	}
	return best, best.n > 0
}

// mark types a punctuation mark: on the 9-key pad 1 lists them; on a
// keyboard the ASCII key types its full-width form.
func (z *zhTypist) mark(t testing.TB, ch string) option {
	t.Helper()
	if z.e.Keypad == QWERTY {
		for r, w := range marks.fullWidth {
			if w == ch {
				return option{keys: []Key{ksRune(r)}, n: 1}
			}
		}
		t.Fatalf("no key types %s", ch)
	}
	c := clone(z.e)
	c.Handle(ksRune('1'))
	for k, cand := range c.cands {
		if cand.Text == ch {
			return option{keys: append([]Key{ksRune('1')}, pickKeys(c, k)...), n: 1}
		}
	}
	t.Fatalf("1 does not list %s: %v", ch, texts(c))
	return option{}
}

// enTypist types English words, each followed by a space.
type enTypist struct {
	typist
	complete bool // a word may be taken before all its letters are typed
	oov      []string
}

// smart types a word in Smart English: a suggestion after the last word,
// or its digits (complete: the fewest after which it is offered), * to the
// next match until it shows, 0 for the space; a word it cannot offer in
// abc (# twice there, # four times back).
func (y *enTypist) smart(t testing.TB, w string) {
	t.Helper()
	var best option
	if y.e.assoc && !y.e.Composing() {
		for k, c := range y.e.cands {
			if strings.EqualFold(strings.TrimSpace(c.Text), w) {
				best = option{keys: pickKeys(y.e, k), n: 1, picks: 1, firsts: b2i(k == 0)}
				break
			}
		}
	}
	digits := T9(w)
	c := clone(y.e)
	for m := 1; m <= len(digits); m++ {
		c.Handle(ksRune(rune(digits[m-1])))
		if m < len(digits) && !y.complete {
			continue
		}
		for k, cand := range c.cands {
			if strings.EqualFold(cand.Text, w) {
				o := option{keys: append(append(ksRunes(digits[:m]), ksRepeat(ksRune('*'), k)...), ksRune('0')), n: 1, picks: 1, firsts: b2i(k == 0)}
				if best.n == 0 || len(o.keys) < len(best.keys) {
					best = o
				}
				break
			}
		}
	}
	if best.n == 0 {
		y.oov = append(y.oov, w)
		keys := ksRepeat(ksRune('#'), 2)
		keys = append(keys, multiTapKeys(w)...)
		best = option{keys: append(append(keys, ksRune('0')), ksRepeat(ksRune('#'), 4)...), n: 1}
	}
	y.typeWord(t, w, best)
}

func (y *enTypist) typeWord(t testing.TB, w string, o option) {
	t.Helper()
	at := y.out.Len()
	y.press(o.keys...)
	if got := y.out.String()[at:]; !strings.EqualFold(got, w+" ") {
		t.Errorf("%s %s: typed %q for %q with %v", y.e.Keypad, y.e.Mode, got, w+" ", o.keys)
		y.out.Reset()
		y.out.WriteString(strings.Repeat("x", at) + w + " ")
	}
	y.picks += o.picks
	y.firsts += o.firsts
}

// multiTapKeys type w in multi-tap: each letter's key as often as it is
// listed there, Right between two letters on one key (MacKenzie's NEXT).
func multiTapKeys(w string) []Key {
	var out []Key
	var last rune
	for _, ch := range strings.ToLower(w) {
		for key, letters := range multiTap {
			i := strings.IndexRune(letters, ch)
			if i < 0 {
				continue
			}
			if key == last {
				out = append(out, ksNamed("right"))
			}
			out = append(out, ksRepeat(ksRune(key), i+1)...)
			last = key
			break
		}
	}
	return out
}

// keyboard types a word on a keyboard: its letters and space, or
// (complete) the fewest letters after which the first page offers it, its
// number and space.
func (y *enTypist) keyboard(t testing.TB, w string) {
	t.Helper()
	best := option{keys: append(ksRunes(w), ksRune(' ')), n: 1}
	stem, _, _ := strings.Cut(w, "'")
	c := clone(y.e)
	for m := 1; y.complete && m < len(stem); m++ {
		c.Handle(ksRune(rune(stem[m-1])))
		for k, cand := range c.cands {
			if k > 0 && k < pageSize && strings.EqualFold(cand.Text, w) {
				if o := (option{keys: append(ksRunes(stem[:m]), ksRune(rune('1'+k)), ksRune(' ')), n: 1, picks: 1}); len(o.keys) < len(best.keys) {
					best = o
				}
				break
			}
		}
	}
	y.typeWord(t, w, best)
}

// kspcRow is a method's count over a part of the corpus.
type kspcRow struct {
	method        string
	keys, chars   int
	picks, firsts int
	took          []time.Duration
	oov, hard     []string
	slowest       string
}

func (r kspcRow) kspc() float64 { return float64(r.keys) / float64(r.chars) }

func (r kspcRow) String() string {
	ts := slices.Clone(r.took)
	slices.Sort(ts)
	q := func(p float64) time.Duration {
		if len(ts) == 0 {
			return 0
		}
		return ts[min(len(ts)-1, int(p*float64(len(ts))))]
	}
	first := ""
	if r.picks > 0 {
		first = fmt.Sprintf("%3.0f%%", 100*float64(r.firsts)/float64(r.picks))
	}
	s := fmt.Sprintf("%-38s %5d keys %5d chars  KSPC %.3f  first %4s  key median %v p99 %v max %v (%s)",
		r.method, r.keys, r.chars, r.kspc(), first, q(0.5).Round(time.Microsecond), q(0.99).Round(time.Microsecond), q(1).Round(time.Microsecond), r.slowest)
	if len(r.oov) > 0 {
		s += fmt.Sprintf("  not offered: %v", r.oov)
	}
	if len(r.hard) > 0 {
		s += fmt.Sprintf("  %d hard picks: %v", len(r.hard), r.hard[:min(len(r.hard), 40)])
	}
	return s
}

func strokeCodes() map[string]string {
	m := map[string]string{}
	lines(strokeData, func(l string) {
		if ch, code, ok := strings.Cut(l, "\t"); ok {
			m[ch] = code
		}
	})
	return m
}

// typeZh types lines with e; chars counts Han characters and marks.
func typeZh(t testing.TB, method string, e *Engine, lines []zhLine) kspcRow {
	t.Helper()
	z := &zhTypist{typist: typist{e: e}}
	if e.Mode == Stroke {
		z.strokes = strokeCodes()
	}
	row := kspcRow{method: method}
	for _, l := range lines {
		us := zhUnits(t, l)
		z.line(t, us)
		row.chars += len(us)
		if e.user != nil {
			e.FlushUserDict(time.Minute)
		}
	}
	row.keys, row.picks, row.firsts, row.took, row.hard, row.slowest = z.keys, z.picks, z.firsts, z.took, z.hard, z.slowest
	return row
}

// typeEn types lines with e; chars counts letters and the spaces after
// words, as MacKenzie does.
func typeEn(t testing.TB, method string, e *Engine, lines []string, complete bool) kspcRow {
	t.Helper()
	y := &enTypist{typist: typist{e: e}, complete: complete}
	row := kspcRow{method: method}
	for _, l := range lines {
		e.Cancel()
		y.out.Reset()
		for _, w := range strings.Fields(l) {
			switch {
			case e.Keypad == QWERTY:
				y.keyboard(t, w)
			case e.Mode == Lower:
				y.typeWord(t, w, option{keys: append(multiTapKeys(w), ksRune('0')), n: 1})
			default:
				y.smart(t, w)
			}
			row.chars += utf8.RuneCountInString(w) + 1
		}
		if e.user != nil {
			e.FlushUserDict(time.Minute)
		}
	}
	row.keys, row.picks, row.firsts, row.took, row.oov, row.slowest = y.keys, y.picks, y.firsts, y.took, y.oov, y.slowest
	return row
}

func engine(k Keypad, m Mode, user string) *Engine {
	e := New(k)
	if user != "" {
		e.SetUserDict(user)
	}
	e.SetMode(m)
	return e
}

// Every character of the corpus is read as the dictionary reads it.
func TestCorpusPinyin(t *testing.T) {
	d := load()
	readings := map[string][]string{}
	for id := int32(0); int(id) < d.zhCount(); id++ {
		if w := d.zhWord(id); utf8.RuneCountInString(w) == 1 {
			readings[w] = append(readings[w], d.zhPinyin(id))
		}
	}
	c := readCorpus(t)
	for _, l := range append(c.Zh, c.ZhModern...) {
		for _, u := range zhUnits(t, l) {
			if u.syl != "" && !slices.Contains(readings[u.ch], u.syl) {
				t.Errorf("%s: %s is not read %s but %v", l.Text, u.ch, u.syl, readings[u.ch])
			}
		}
	}
}

// The keys each method takes over the corpus, logged for docs/16 §7, and
// kept from growing: a ranking or dictionary change that costs keys fails
// here.
func TestKeystrokesPerCharacter(t *testing.T) {
	load()
	c := readCorpus(t)
	dir := t.TempDir()
	add := func(r kspcRow, most float64) {
		t.Log(r)
		if r.kspc() > most {
			t.Errorf("%s: %.3f keys a character, more than %.2f", r.method, r.kspc(), most)
		}
	}
	// The bounds: what this tree measured (docs/16 §7), about 3% over.
	add(typeZh(t, "9-key pinyin", engine(T9Pad, Zh, ""), c.Zh), 3.45)
	add(typeZh(t, "9-key pinyin, newer words", engine(T9Pad, Zh, ""), c.ZhModern), 3.85)
	learnt := engine(T9Pad, Zh, filepath.Join(dir, "zh9.json"))
	typeZh(t, "", learnt, c.Zh)
	add(typeZh(t, "9-key pinyin, typed before", learnt, c.Zh), 3.35)
	add(typeZh(t, "9-key strokes", engine(T9Pad, Stroke, ""), c.Zh), 3.5)
	add(typeZh(t, "keyboard pinyin", engine(QWERTY, Zh, ""), c.Zh), 2.15)
	add(typeZh(t, "keyboard pinyin, newer words", engine(QWERTY, Zh, ""), c.ZhModern), 2.6)
	add(typeEn(t, "Smart English", engine(T9Pad, En, ""), c.En, false), 1.03)
	add(typeEn(t, "Smart English, longer matches", engine(T9Pad, En, ""), c.En, true), 0.94)
	add(typeEn(t, "Smart English, newer words", engine(T9Pad, En, ""), c.EnModern, false), 1.04)
	en := engine(T9Pad, En, filepath.Join(dir, "en9.json"))
	typeEn(t, "", en, c.En, false)
	add(typeEn(t, "Smart English, typed before", en, c.En, false), 0.62)
	en = engine(T9Pad, En, filepath.Join(dir, "en9new.json"))
	typeEn(t, "", en, c.EnModern, false)
	add(typeEn(t, "Smart English, newer words typed before", en, c.EnModern, false), 0.48)
	add(typeEn(t, "multi-tap abc", engine(T9Pad, Lower, ""), c.En, false), 2.0)
	add(typeEn(t, "keyboard English", engine(QWERTY, En, ""), c.En, false), 1.0)
	add(typeEn(t, "keyboard English, completions", engine(QWERTY, En, ""), c.En, true), 0.83)
}

// fullUserDict is a user dictionary at its limit, as after years of
// typing: the most frequent words, each picked once.
func fullUserDict(t testing.TB) *userDict {
	u := openUser(filepath.Join(t.TempDir(), "user.json"))
	d := load()
	for id := int32(0); len(u.Words) < maxUserWords && int(id) < d.zhCount(); id++ {
		u.Words = append(u.Words, userWord{Word: d.zhWord(id), Pinyin: d.zhPinyin(id), Count: 1})
	}
	u.index()
	return u
}

// The time a key takes, with a user dictionary at its limit, logged.
func TestKeyTimeWithAFullUserDict(t *testing.T) {
	load()
	c := readCorpus(t)
	for _, k := range []Keypad{T9Pad, QWERTY} {
		e := New(k)
		e.user = fullUserDict(t)
		t.Log(typeZh(t, fmt.Sprintf("%s pinyin, user dictionary full", k), e, c.Zh[:10]))
	}
}

// The slowest inputs, a key at a time: the first digit in Smart English
// ranks every word on that key, a long pinyin input has many readings, the
// first stroke lists a fifth of the characters.
func BenchmarkKeys(b *testing.B) {
	load()
	for _, c := range []struct {
		name string
		pad  Keypad
		mode Mode
		keys string
		full bool
	}{
		{"smart-english-4", T9Pad, En, "4", false},
		{"smart-english-4663", T9Pad, En, "4663", false},
		{"9key-pinyin-zhongguoyinhang", T9Pad, Zh, "94664486946642", false},
		{"9key-pinyin-full-user-dict", T9Pad, Zh, "94664486946642", true},
		{"strokes-1", T9Pad, Stroke, "1", false},
		{"keyboard-pinyin-long", QWERTY, Zh, "womenmingtianjian", false},
		{"keyboard-pinyin-full-user-dict", QWERTY, Zh, "womenmingtianjian", true},
	} {
		b.Run(c.name, func(b *testing.B) {
			e := engine(c.pad, c.mode, "")
			if c.full {
				e.user = fullUserDict(b)
			}
			for b.Loop() {
				e.Cancel()
				for _, r := range c.keys {
					e.Handle(ksRune(r))
				}
			}
		})
	}
}
