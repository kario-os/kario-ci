package ime

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// words are the Chinese the tests expect (testdata/words.json): words by
// their pinyin, stroke codes as glyphs.
var words = func() (w struct {
	Pinyin  map[string]string `json:"pinyin"`
	Strokes map[string]string `json:"strokes"`
}) {
	raw, err := os.ReadFile("testdata/words.json")
	if err == nil {
		err = json.Unmarshal(raw, &w)
	}
	if err != nil {
		panic(err)
	}
	return w
}()

// zh is the word spelt py in testdata/words.json.
func zh(py string) string {
	w, ok := words.Pinyin[py]
	if !ok {
		panic("testdata/words.json has no " + py)
	}
	return w
}

func typeAll(e *Engine, s string) string {
	var out strings.Builder
	for _, r := range s {
		_, c := e.Handle(Key{Name: "rune", Rune: r})
		out.WriteString(c)
	}
	return out.String()
}

func texts(e *Engine) []string {
	var out []string
	for _, c := range e.cands {
		out = append(out, c.Text)
	}
	return out
}

func has(list []string, w string, within int) bool {
	for i, x := range list {
		if i >= within {
			break
		}
		if x == w {
			return true
		}
	}
	return false
}

func TestLoadTime(t *testing.T) {
	t0 := time.Now()
	d := load()
	t.Logf("dictionaries: %d zh, %d en, %d syllables in %v (%s)", d.zhCount(), d.enCount(), len(d.syllable), time.Since(t0), DictSource)
}

func TestQwertyPinyin(t *testing.T) {
	e := New(QWERTY)
	typeAll(e, "zhongguo")
	if !has(texts(e), zh("zhongguo"), 1) {
		t.Fatalf("zhongguo -> %v", texts(e))
	}
	_, c := e.Handle(Key{Name: "rune", Rune: ' '})
	if c != zh("zhongguo") {
		t.Fatalf("space committed %q", c)
	}
	if !e.Active() || !has(texts(e), zh("ren"), 5) {
		t.Fatalf("association after zhongguo: %v", texts(e))
	}
}

func TestPartialSyllableAndAbbreviation(t *testing.T) {
	e := New(QWERTY)
	typeAll(e, "nihaom")
	if !has(texts(e), zh("nihaoma"), 5) && !has(texts(e), zh("nihao"), 8) {
		t.Fatalf("nihaom -> %v", texts(e))
	}
	e.Cancel()
	typeAll(e, "zg")
	if !has(texts(e), zh("zhongguo"), 3) {
		t.Fatalf("abbreviation zg -> %v", texts(e))
	}
}

func TestPartialCommitKeepsRest(t *testing.T) {
	e := New(QWERTY)
	typeAll(e, "womenzhongguo")
	// pick the candidate covering only the first syllables, rest keeps composing
	for i, c := range e.cands {
		if c.Text == zh("women") {
			_, got := e.Handle(Key{Name: "rune", Rune: rune('1' + i%pageSize)})
			if e.sel != 0 {
				e.sel = i
			}
			_ = got
			break
		}
	}
	e.Cancel()
	typeAll(e, "womenzhongguo")
	idx := -1
	for i, c := range e.cands {
		if c.Text == zh("women") {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatalf("women not offered: %v", texts(e))
	}
	got := e.commit(idx)
	if got != zh("women") || e.buf != "zhongguo" || !has(texts(e), zh("zhongguo"), 1) {
		t.Fatalf("partial commit: got %q, rest %q, cands %v", got, e.buf, texts(e))
	}
}

func TestT9Pinyin(t *testing.T) {
	e := New(T9Pad)
	typeAll(e, "94664486")
	if !has(texts(e), zh("zhongguo"), 3) {
		t.Fatalf("94664486 -> %v (spellings %v)", texts(e), e.spells)
	}
	if len(e.spells) == 0 || e.spells[0] != "zhong'guo" {
		t.Logf("spellings: %v", e.spells)
	}
	_, c := e.Handle(Key{Name: "enter"})
	if c != zh("zhongguo") && !has(texts(e), zh("zhongguo"), 1) {
		t.Fatalf("enter committed %q", c)
	}
}

// Words of today the 2009 lists lack (data/zh-extra.tsv, en-extra.tsv) come
// as words, and first: weixin is WeChat, pengyouquan its Moments, 277 app.
func TestNewerWords(t *testing.T) {
	for _, pad := range []Keypad{QWERTY, T9Pad} {
		for _, py := range []string{"weixin", "pengyouquan"} {
			e := New(pad)
			in := py
			if pad == T9Pad {
				in = T9(py)
			}
			typeAll(e, in)
			if !has(texts(e), zh(py), 1) {
				t.Errorf("%s %s -> %v", pad, in, texts(e)[:min(len(e.cands), pageSize)])
			}
		}
	}
	e := New(T9Pad)
	e.SetMode(En)
	for _, w := range []string{"app", "emoji", "selfie"} {
		e.Cancel()
		typeAll(e, T9(w))
		if !has(texts(e), w, 1) {
			t.Errorf("Smart English %s -> %v", T9(w), texts(e))
		}
	}
}

// Words that spell the input to the end of their last syllable come before
// words that only complete it: 5433 is ji de before jie d... (jiefang),
// and the keyboard's xian is xian before xiang.
func TestWholeSyllablesFirst(t *testing.T) {
	e := New(T9Pad)
	typeAll(e, "5433")
	if !has(texts(e), zh("jide"), pageSize) {
		t.Errorf("5433 -> %v", texts(e)[:min(len(e.cands), 2*pageSize)])
	}
	e = New(QWERTY)
	typeAll(e, "xian")
	if !has(texts(e), zh("xian"), pageSize) {
		t.Errorf("xian -> %v", texts(e)[:min(len(e.cands), 2*pageSize)])
	}
}

func TestT9SpellingFilter(t *testing.T) {
	e := New(T9Pad)
	typeAll(e, "64")
	if len(e.spells) < 2 {
		t.Fatalf("expected several readings for 64, got %v", e.spells)
	}
	e.Handle(Key{Name: "up"})
	e.Handle(Key{Name: "right"})
	want := e.spells[e.spellSel]
	e.Handle(Key{Name: "enter"})
	for _, c := range e.cands {
		if c.Pinyin != "" && !strings.HasPrefix(c.Pinyin, want) && !strings.HasPrefix(want, c.Pinyin) {
			t.Fatalf("spelling %q not applied: %v has %q", want, c.Text, c.Pinyin)
		}
	}
}

// A tap on the candidate bar (pick) takes what it touched as the keys
// would: a candidate as its digit, on the page shown; a reading on the
// 9-key pad's pinyin row as going there and OK.
func TestPick(t *testing.T) {
	digit := func(r rune) Key { return Key{Name: "rune", Rune: r} }
	for _, c := range []struct {
		pad       Keypad
		typed     string
		before    []Key
		row, item int
		keys      []Key
	}{
		{QWERTY, "zhongguo", nil, 0, 2, []Key{digit('3')}},
		{QWERTY, "zhongguo", []Key{{Name: "down"}}, 0, 1, []Key{digit('2')}},
		{T9Pad, "64", nil, 1, 3, []Key{{Name: "down"}, digit('4')}},
		{T9Pad, "64", nil, 0, 1, []Key{{Name: "up"}, {Name: "right"}, {Name: "enter"}}},
	} {
		tapped, keyed := New(c.pad), New(c.pad)
		for _, e := range []*Engine{tapped, keyed} {
			typeAll(e, c.typed)
			for _, k := range c.before {
				e.Handle(k)
			}
		}
		rows := tapped.Rows()
		if c.row >= len(rows) || c.item >= len(rows[c.row].Items) {
			t.Fatalf("%s: the bar %v has no item %d in row %d", c.typed, rows, c.item, c.row)
		}
		var want string
		for _, k := range c.keys {
			_, text := keyed.Handle(k)
			want += text
		}
		ok, got := tapped.Handle(Key{Name: "pick", Row: c.row, Item: c.item})
		if !ok || got != want || !reflect.DeepEqual(tapped.Rows(), keyed.Rows()) {
			t.Errorf("%s: a tap on %q of %v typed %q (%v), leaving %v; the keys typed %q, leaving %v",
				c.typed, rows[c.row].Items[c.item], rows, got, ok, tapped.Rows(), want, keyed.Rows())
		}
	}
	e := New(QWERTY)
	typeAll(e, "zhongguo")
	rows := e.Rows()
	for _, k := range []Key{{Name: "pick", Row: 1}, {Name: "pick", Item: len(rows[0].Items)}, {Name: "pick", Item: -1}} {
		if _, text := e.Handle(k); text != "" || !reflect.DeepEqual(e.Rows(), rows) {
			t.Errorf("a tap on row %d item %d, which the bar %v does not have, typed %q, leaving %v", k.Row, k.Item, rows, text, e.Rows())
		}
	}
}

func TestEnglish(t *testing.T) {
	e := New(QWERTY)
	e.Handle(Key{Name: "ime"})
	typeAll(e, "hel")
	if texts(e)[0] != "hel" || !has(texts(e), "hello", 9) || !has(texts(e), "help", 9) {
		t.Fatalf("hel -> %v", texts(e))
	}
	e.Cancel()
	e.SetKeypad(T9Pad)
	e.SetMode(En)
	typeAll(e, "43556")
	if !has(texts(e), "hello", 2) {
		t.Fatalf("T9 43556 -> %v", texts(e))
	}
	_, c := e.Handle(Key{Name: "rune", Rune: '0'})
	if !strings.HasSuffix(c, " ") {
		t.Fatalf("0 should commit with a space, got %q", c)
	}
}

// Completions take the case of what was typed: a capital first (the start
// of a sentence) capitalises them, capitals throughout make them capitals.
func TestEnglishCase(t *testing.T) {
	e := New(QWERTY)
	e.SetMode(En)
	typeAll(e, "Hel")
	if got := texts(e); got[0] != "Hel" || !has(got, "Hello", 9) || has(got, "hello", 9) {
		t.Fatalf("Hel -> %v", got)
	}
	e.Cancel()
	typeAll(e, "HEL")
	if got := texts(e); !has(got, "HELLO", 9) {
		t.Fatalf("HEL -> %v", got)
	}
	for before, want := range map[string]bool{"": true, "Hi. ": true, "Hi!": true, "\u597d\u3002": true, "Hi ": false, "6": false} {
		if SentenceStart(before) != want {
			t.Errorf("SentenceStart(%q) = %v", before, !want)
		}
	}
}

// Chr held with a key types its variants: accented letters, capitals for
// a capital; in pinyin mode a mark's Chinese forms come first.
func TestVariants(t *testing.T) {
	if got := Variants('e', false); len(got) < 4 || got[0] != "\u00e9" || got[1] != "\u00e8" {
		t.Errorf("e: %q", got)
	}
	if got := Variants('N', false); len(got) == 0 || got[0] != "\u00d1" {
		t.Errorf("N: %q", got)
	}
	if got := Variants('.', true); len(got) < 3 || got[0] != "\u3002" || got[1] != "\u2026\u2026" {
		t.Errorf(". in pinyin: %q", got)
	}
	if got := Variants('.', false); len(got) == 0 || got[0] != "\u2026" {
		t.Errorf(". in English: %q", got)
	}
	if got := Variants(',', false); got != nil {
		t.Errorf(", in English has variants %q", got)
	}
	if got := Variants('q', true); got != nil {
		t.Errorf("q: %q", got)
	}
}

func TestPunctuationAndModes(t *testing.T) {
	e := New(QWERTY)
	if _, c := e.Handle(Key{Name: "rune", Rune: ','}); c != "\uff0c" {
		t.Fatalf("zh comma -> %q", c)
	}
	e.SetKeypad(T9Pad)
	e.Handle(Key{Name: "rune", Rune: '1'})
	if !e.Composing() || len(e.cands) == 0 {
		t.Fatal("1 should open the punctuation picker")
	}
	if _, c := e.Handle(Key{Name: "enter"}); c != "\uff0c" {
		t.Fatalf("punctuation picker committed %q", c)
	}
	for _, want := range []Mode{Stroke, En, Abc, Lower, Upper, Zh} {
		e.Handle(Key{Name: "rune", Rune: '#'})
		if e.Mode != want {
			t.Fatalf("# cycled to %s, want %s", e.Mode, want)
		}
	}
	e.Handle(Key{Name: "rune", Rune: '#', Long: true})
	if e.Mode != Num {
		t.Fatalf("long # -> %s, want 123", e.Mode)
	}
	e.Handle(Key{Name: "rune", Rune: '#', Long: true})
	if e.Mode != Zh {
		t.Fatalf("long # again -> %s, want back to pinyin", e.Mode)
	}
}

// In an e-mail or web address the marks are ASCII: 1 on the 9-key pad
// lists the marks of its multi-tap in pinyin and smart English, a word
// being composed going in first, and a keyboard's punctuation in pinyin
// is not made full-width; in other fields pinyin's stay Chinese (smart
// English's: TestSmartEnglishPunctuation).
func TestAddressPunctuationIsASCII(t *testing.T) {
	e := New(T9Pad)
	addr := func(r rune) (bool, string) { return e.Handle(Key{Name: "rune", Rune: r, Address: true}) }
	for _, m := range []Mode{Zh, En} {
		e.SetMode(m)
		addr('1')
		if got := e.Rows()[0].Items; strings.Join(got, "") != ".,?!'" || !e.Rows()[0].More {
			t.Errorf("%s: 1 lists %q", m, got)
		}
		for range 9 {
			e.Handle(Key{Name: "right"})
		}
		if _, c := e.Handle(Key{Name: "enter"}); c != "@" {
			t.Errorf("%s: the tenth mark is %q", m, c)
		}
	}
	e.SetMode(En)
	typeAll(e, "4663")
	word := e.Preedit()
	if _, c := addr('1'); c != word || e.Rows()[0].Items[0] != "." {
		t.Errorf("1 after a word: %q, then %v", c, e.Rows())
	}
	if _, c := e.Handle(Key{Name: "enter"}); c != "." {
		t.Errorf("then OK: %q", c)
	}
	e.SetMode(Zh)
	e.Handle(Key{Name: "rune", Rune: '1'})
	if _, c := e.Handle(Key{Name: "enter"}); c != "\uff0c" {
		t.Errorf("1 in another field: %q", c)
	}

	k := New(QWERTY)
	for _, r := range ",.:" {
		if ok, c := k.Handle(Key{Name: "rune", Rune: r, Address: true}); ok || c != "" {
			t.Errorf("%q in an address: %v %q", r, ok, c)
		}
	}
	typeAll(k, "ni")
	if _, c := k.Handle(Key{Name: "rune", Rune: '.', Address: true}); !strings.HasSuffix(c, ".") || strings.Contains(c, "\u3002") {
		t.Errorf("pinyin and . in an address: %q", c)
	}
	if _, c := k.Handle(Key{Name: "rune", Rune: ','}); c != "\uff0c" {
		t.Errorf(", in another field: %q", c)
	}
}

// Nokia multi-tap: repeated presses step through a key, a different key or
// the timeout commits, Abc capitalises the start of a sentence.
func TestT9MultiTap(t *testing.T) {
	clock := time.Unix(0, 0)
	e := New(T9Pad)
	e.now = func() time.Time { return clock }
	e.SetMode(Abc)
	var out strings.Builder
	press := func(s string) {
		for _, r := range s {
			_, c := e.Handle(Key{Name: "rune", Rune: r, Before: out.String()})
			out.WriteString(c)
			clock = clock.Add(200 * time.Millisecond)
		}
	}
	press("4433555")
	_, c := e.Handle(Key{Name: "right"})
	out.WriteString(c)
	press("555666")
	clock = clock.Add(2 * time.Second)
	out.WriteString(e.Tick())
	if out.String() != "Hello" {
		t.Fatalf("multi-tap gave %q", out.String())
	}
	_, c = e.Handle(Key{Name: "rune", Rune: '5', Long: true})
	if c != "5" {
		t.Fatalf("long 5 gave %q", c)
	}
}

func TestT9StarNextMatchAndSymbols(t *testing.T) {
	e := New(T9Pad)
	e.SetMode(En)
	typeAll(e, "4663")
	first := e.Preedit()
	e.Handle(Key{Name: "rune", Rune: '*'})
	if e.Preedit() == first {
		t.Fatalf("* did not move to the next match (%v)", texts(e))
	}
	_, c := e.Handle(Key{Name: "right"})
	if c == "" || strings.HasSuffix(c, " ") {
		t.Fatalf("right should accept the word without a space, got %q", c)
	}
	e.SetMode(Zh)
	typeAll(e, "64")
	e.Handle(Key{Name: "rune", Rune: '*'})
	if e.spelling == "" || e.spelling != e.spells[1] {
		t.Fatalf("* should select the next spelling, got %q of %v", e.spelling, e.spells)
	}
	e.Cancel()
	e.Handle(Key{Name: "rune", Rune: '*'})
	if !e.WantSymbols {
		t.Fatal("* with nothing composing should open the symbol table")
	}
}

// Star says what * does in each state, as a press then does: the symbol
// table with nothing composed, a multi-tap letter pending or predictions
// shown; the next word, candidate or mark while composing; the next
// reading where pinyin has several; nothing amid strokes; in 123 and on a
// keyboard it is typed.
func TestStarSaysWhatStarDoes(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(e *Engine)
		want  Star
	}{
		{"nothing composed", func(e *Engine) {}, StarSymbols},
		{"an English word", func(e *Engine) { e.SetMode(En); typeAll(e, "4663") }, StarNext},
		{"pinyin with readings", func(e *Engine) { typeAll(e, "64") }, StarPinyin},
		{"pinyin with one reading", func(e *Engine) { typeAll(e, "8244236") }, StarNext},
		{"a reading chosen", func(e *Engine) { typeAll(e, "64*") }, StarPinyin},
		{"punctuation", func(e *Engine) { typeAll(e, "1") }, StarNext},
		{"a multi-tap letter", func(e *Engine) { e.SetMode(Abc); typeAll(e, "4") }, StarSymbols},
		{"predictions", func(e *Engine) { typeAll(e, "94664486"); e.Handle(Key{Name: "enter"}) }, StarSymbols},
		{"strokes", func(e *Engine) { e.SetMode(Stroke); typeAll(e, "25") }, StarNone},
		{"strokes numbered", func(e *Engine) { e.SetMode(Stroke); typeAll(e, "25"); e.Handle(Key{Name: "down"}) }, StarNext},
		{"123", func(e *Engine) { e.SetMode(Num) }, StarTypes},
		{"a keyboard", func(e *Engine) { e.SetKeypad(QWERTY); typeAll(e, "ni") }, StarTypes},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := New(T9Pad)
			c.setup(e)
			if got := e.Star(); got != c.want || e.State().Star != got {
				t.Fatalf("Star %q (state %q), want %q", got, e.State().Star, c.want)
			}
			if c.name == "pinyin with one reading" && len(e.spells) != 1 {
				t.Fatalf("8244236 has the readings %v", e.spells)
			}
			preedit, sel, spell, buf := e.Preedit(), e.sel, e.spellSel, e.buf
			ok, text := e.Handle(Key{Name: "rune", Rune: '*'})
			moved := e.sel != sel || e.Preedit() != preedit
			switch c.want {
			case StarSymbols:
				if !e.WantSymbols {
					t.Error("* opened no symbol table")
				}
			case StarNext:
				if e.WantSymbols || e.spellSel != spell || !moved {
					t.Errorf("* went to no next match: symbols %v, reading %d to %d, %q to %q", e.WantSymbols, spell, e.spellSel, preedit, e.Preedit())
				}
			case StarPinyin:
				if e.WantSymbols || e.spellSel == spell || e.spelling != e.spells[e.spellSel] {
					t.Errorf("* went to no next reading: %d to %d of %v", spell, e.spellSel, e.spells)
				}
			case StarNone:
				if !ok || e.WantSymbols || moved || e.buf != buf {
					t.Errorf("* did something: %v, symbols %v, %q to %q", ok, e.WantSymbols, buf, e.buf)
				}
			case StarTypes:
				if ok && !strings.HasSuffix(text, "*") || e.WantSymbols {
					t.Errorf("* was not typed: %v %q, symbols %v", ok, text, e.WantSymbols)
				}
			}
		})
	}
}

func TestT9NumberedPickAndSeparator(t *testing.T) {
	e := New(T9Pad)
	typeAll(e, "94664")
	e.Handle(Key{Name: "rune", Rune: '0'})
	typeAll(e, "486")
	if !strings.Contains(e.buf, "'") || !has(texts(e), zh("zhongguo"), 3) {
		t.Fatalf("0 should separate syllables: buf %q, %v", e.buf, texts(e))
	}
	e.Handle(Key{Name: "down"})
	idx := -1
	for i, c := range e.cands[:min(len(e.cands), pageSize)] {
		if c.Text == zh("zhongguo") {
			idx = i
		}
	}
	_, c := e.Handle(Key{Name: "rune", Rune: rune('1' + idx)})
	if c != zh("zhongguo") {
		t.Fatalf("numbered pick %d gave %q", idx+1, c)
	}
	// The association list is active on the 9-key pad: OK takes its first item.
	if !e.Active() {
		t.Fatal("association should follow a commit")
	}
	if _, c := e.Handle(Key{Name: "enter"}); c == "" {
		t.Fatal("OK should commit the highlighted association")
	}
}

// On a keyboard the predictions after a commit wait for ▶, so that a digit
// typed next goes in: they show no numbers until then, and after it 1-5
// pick, as they label.
func TestKeyboardPredictionsNumberedWhenActive(t *testing.T) {
	e := New(QWERTY)
	typeAll(e, "zhongguo")
	if _, c := e.Handle(Key{Name: "rune", Rune: ' '}); c != zh("zhongguo") || !e.assoc || len(e.cands) < 2 {
		t.Fatalf("space committed %q, predictions %v", c, texts(e))
	}
	if row := e.Rows()[0]; row.Numbered || row.Active {
		t.Errorf("predictions before \u25b6: %+v", row)
	}
	if ok, c := e.Handle(Key{Name: "rune", Rune: '2'}); ok || c != "" || e.Active() {
		t.Fatalf("2 before \u25b6: %v %q, predictions left %v", ok, c, e.Active())
	}
	typeAll(e, "zhongguo")
	e.Handle(Key{Name: "rune", Rune: ' '})
	second := e.cands[1].Text
	e.Handle(Key{Name: "right"})
	if row := e.Rows()[0]; !row.Numbered || !row.Active {
		t.Errorf("predictions after \u25b6: %+v", row)
	}
	if ok, c := e.Handle(Key{Name: "rune", Rune: '2'}); !ok || c != second {
		t.Fatalf("2 after \u25b6: %v %q, want %q", ok, c, second)
	}
}

// Regression: on a keyboard in English, ▲ ▼ paged the candidates of the
// word being typed, so they never left the field (a sign-up form's name).
// They put the word in as typed, or the candidate ◀ ▶ moved to, and leave
// the key to the field. Keyboard pinyin and the 9-key pad keep them.
func TestKeyboardEnglishUpDownLeaveTheWord(t *testing.T) {
	english := func() *Engine {
		e := New(QWERTY)
		e.SetMode(En)
		return e
	}
	for _, key := range []string{"down", "up"} {
		e := english()
		typeAll(e, "alic")
		if ok, text := e.Handle(Key{Name: key}); ok || text != "alic" || e.Active() {
			t.Errorf("alic, then %s: %v %q, a bar up %v; want alic put in, the key left to the field, no bar", key, ok, text, e.Active())
		}
	}

	e := english()
	typeAll(e, "hel")
	e.Handle(Key{Name: "right"})
	want := e.cands[e.sel].Text
	if ok, text := e.Handle(Key{Name: "down"}); ok || text != want || want == "hel" {
		t.Errorf("hel, \u25b6, then \u25bc: %v %q, want %q (the highlighted candidate)", ok, text, want)
	}

	e = english()
	userDictIn(t, e)
	typeAll(e, "hel")
	_, picked := e.Handle(Key{Name: "rune", Rune: '2'})
	typeAll(e, "hel")
	if e.cands[e.sel].Text != picked {
		t.Fatalf("hel after %q was picked: the highlight is not on it, %v", picked, texts(e))
	}
	if ok, text := e.Handle(Key{Name: "down"}); ok || text != "hel" {
		t.Errorf("hel with %q ranked first, then \u25bc: %v %q, want hel as typed", picked, ok, text)
	}

	e = New(QWERTY)
	typeAll(e, "zhongguo")
	if ok, text := e.Handle(Key{Name: "down"}); !ok || text != "" || !e.Composing() || e.sel != pageSize {
		t.Errorf("keyboard pinyin, then \u25bc: %v %q, composing %v, highlight %d; want the next page", ok, text, e.Composing(), e.sel)
	}
	e = New(T9Pad)
	e.SetMode(En)
	typeAll(e, "4663")
	if ok, text := e.Handle(Key{Name: "down"}); !ok || text != "" || !e.numbered {
		t.Errorf("Smart English, then \u25bc: %v %q, numbered %v; want the candidates numbered", ok, text, e.numbered)
	}
}

// Stroke input: five keys for the five stroke classes in writing order, 6
// for a stroke not remembered; the most frequent matches first.
func TestStrokes(t *testing.T) {
	e := New(T9Pad)
	e.Handle(Key{Name: "rune", Rune: '#'})
	if e.Mode != Stroke || e.Indicator() != tr.T("Strokes") {
		t.Fatalf("# from pinyin -> %s", e.Mode)
	}
	typeAll(e, "2512")
	if e.Preedit() != words.Strokes["2512"] || !has(texts(e), zh("zhong"), 3) {
		t.Fatalf("2512 (%s) -> %v", e.Preedit(), texts(e))
	}
	e.Cancel()
	typeAll(e, "1")
	if !has(texts(e), zh("yi"), 5) {
		t.Fatalf("1 -> %v", texts(e))
	}
	e.Cancel()
	typeAll(e, "6334")
	if !has(texts(e), zh("huo"), 5) {
		t.Fatalf("6334 (6 = any) -> %v", texts(e))
	}
	e.Cancel()
	typeAll(e, "25112141")
	_, c := e.Handle(Key{Name: "enter"})
	if c != zh("guo") {
		t.Fatalf("25112141 committed %q, want %s", c, zh("guo"))
	}
	// Digits beyond the five classes and the wildcard are not strokes.
	typeAll(e, "3")
	before := e.buf
	e.Handle(Key{Name: "rune", Rune: '8'})
	if e.buf != before {
		t.Fatalf("8 changed the stroke code to %q", e.buf)
	}
}
