package shell

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/clipperhouse/uax29/v2/graphemes"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ui"
)

// A text field has a caret and a selection, as on Nokia's QWERTY phones:
// ← → move the caret, with Shift held they select (the E71's "press and
// hold shift and scroll"); Fn + ← → (first, last) go to the start and the
// end; Ctrl + ← → go a word at a time (wordStarts), as on a computer;
// Ctrl + C X V A Z copy, cut, paste, select all and undo (where the
// keyboard has no Ctrl key its configuration says what is: Fn + Chr, as
// on the E71); a held Backspace deletes a word at a time. The options menu
// offers the same (editEntries). Positions count runes; the caret moves,
// selects and deletes a character as the user sees it (charBounds), and a
// password shows a dot for each (shownText). The caret starts at the end
// and goes back there when the text changes under it (the app set the
// value, a script filled it in).

// undoDepth is how many edits of a field Undo can take back.
const undoDepth = 20

type fieldEdit struct {
	// text is the value caret and anchor are positions in.
	text          string
	caret, anchor int
	undo          []editSnap
	// typing: the last edit typed text; typing that goes on with its word
	// joins its undo step (startsStep).
	typing bool
	// edited: an edit here made text, not a change under it.
	edited bool
}

type editSnap struct {
	text  string
	caret int
}

// edit is the caret and selection of field id.
func (v *View) edit(id string) *fieldEdit {
	if v.edits == nil {
		v.edits = map[string]*fieldEdit{}
	}
	text := v.inputs[id]
	e := v.edits[id]
	if e == nil || e.text != text {
		n := len([]rune(text))
		e = &fieldEdit{text: text, caret: n, anchor: n}
		v.edits[id] = e
	}
	return e
}

// caretIn is the caret and anchor of field id holding text, as edit would
// give them, without making the field's edit state; edited: an edit in the
// field made text (not the app setting it).
func (v *View) caretIn(id, text string) (caret, anchor int, edited bool) {
	if e := v.edits[id]; e != nil && e.text == text {
		return e.caret, e.anchor, e.edited
	}
	n := len([]rune(text))
	return n, n, false
}

// selection is the selected runes [from, to); ok is false when none are.
func (e *fieldEdit) selection() (from, to int, ok bool) {
	from, to = min(e.caret, e.anchor), max(e.caret, e.anchor)
	return from, to, from < to
}

func (e *fieldEdit) remember(typing bool, s string) {
	if typing && e.typing && !e.startsStep(s) {
		return
	}
	e.undo = append(e.undo, editSnap{e.text, e.caret})
	if len(e.undo) > undoDepth {
		e.undo = e.undo[len(e.undo)-undoDepth:]
	}
	e.typing = typing
}

// startsStep: typing s starts an undo step of its own, so that Undo takes
// back a word at a time: s starts a word (at the start or after a space:
// a word Smart English puts in whole, with its space, is one), or has a
// Chinese character or a mark (a Chinese word the input method puts in at
// once, punctuation). Letters typed one at a time and the spaces after
// them join their word's step.
func (e *fieldEdit) startsStep(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || !wordRune(r) && r != '\'' && !unicode.IsSpace(r) {
			return true
		}
	}
	from, _, _ := e.selection()
	before := []rune(e.text)[:from]
	first, _ := utf8.DecodeRuneInString(s)
	return wordRune(first) && (len(before) == 0 || unicode.IsSpace(before[len(before)-1]))
}

func (v *View) setText(id string, e *fieldEdit, rs []rune, caret int) {
	e.text, e.edited = string(rs), true
	e.caret, e.anchor = caret, caret
	v.inputs[id] = e.text
}

func (v *View) node(id string) *ui.Node {
	if i := v.indexOf(id); i >= 0 {
		return &v.S.Body[i]
	}
	return nil
}

// insertText types s into field id at the caret, over the selection. A
// web page's field (its own editor) takes it at the end.
func (v *View) insertText(id, s string) {
	if s == "" {
		return
	}
	if n := v.node(id); n == nil || n.Kind != ui.KindInput {
		v.inputs[id] += s
		return
	}
	e := v.edit(id)
	e.remember(true, s)
	rs := []rune(e.text)
	from, to, _ := e.selection()
	in := []rune(s)
	out := append(append(append(make([]rune, 0, len(rs)+len(in)), rs[:from]...), in...), rs[to:]...)
	v.setText(id, e, out, from+len(in))
}

// textBefore is the text before the caret of field n: the input method's
// context (half-width marks after digits, capitals after a full stop).
func (v *View) textBefore(n *ui.Node) string {
	if n.Kind != ui.KindInput {
		return v.inputs[n.ID]
	}
	e := v.edit(n.ID)
	return string([]rune(e.text)[:e.caret])
}

// deleteText deletes the selection, else the character (word: the word)
// before the caret (dir < 0) or after it.
func (v *View) deleteText(id string, dir int, word bool) {
	e := v.edit(id)
	rs := []rune(e.text)
	from, to, sel := e.selection()
	if !sel {
		switch {
		case dir < 0 && word:
			from, to = wordStart(rs, e.caret), e.caret
		case dir < 0:
			from, to = charBefore(e.text, e.caret), e.caret
		default:
			from, to = e.caret, charAfter(e.text, e.caret)
		}
	}
	if from == to {
		return
	}
	e.remember(false, "")
	v.setText(id, e, append(append(make([]rune, 0, len(rs)), rs[:from]...), rs[to:]...), from)
}

// charBounds are the boundaries of the characters of s as the user sees
// them, in runes from 0 to its end: extended grapheme clusters (UAX #29),
// so that an emoji with its U+FE0F, skin tone or zero-width joins, a flag,
// a letter with its combining marks or a Hangul syllable of jamo is one.
func charBounds(s string) []int {
	b, n := []int{0}, 0
	for g := graphemes.FromString(s); g.Next(); {
		n += utf8.RuneCountInString(g.Value())
		b = append(b, n)
	}
	return b
}

// charBefore is the boundary of the characters of s before rune i,
// charAfter the one after it.
func charBefore(s string, i int) int {
	b := charBounds(s)
	k, _ := slices.BinarySearch(b, i)
	return b[max(0, k-1)]
}

func charAfter(s string, i int) int {
	b := charBounds(s)
	k, at := slices.BinarySearch(b, i)
	if at {
		k++
	}
	return b[min(k, len(b)-1)]
}

// charCount is how many characters s has as the user sees them.
func charCount(s string) int { return len(charBounds(s)) - 1 }

// shownText is field n's text s as the renderers draw it, and where rune
// i of s is in that: a password's is a dot for each character as the
// user sees it, as one Backspace takes it, a rune inside one at its end.
func shownText(n *ui.Node, s string) (string, func(int) int) {
	if !n.Secret {
		return s, func(i int) int { return i }
	}
	b := charBounds(s)
	return strings.Repeat("•", len(b)-1), func(i int) int { return dotAt(b, i) }
}

// dotAt is where rune i of a password whose characters end at b
// (charBounds) is among its dots: at the end of the character it is in.
func dotAt(b []int, i int) int {
	k, _ := slices.BinarySearch(b, i)
	return min(k, len(b)-1)
}

// wordStart is where the word before i starts, spaces before i included: a
// run of letters and digits or of other marks; a Chinese character is a
// word of its own (the text has no word breaks). It goes a character
// (charBounds) at a time, each of the kind of its first rune: a letter
// with its accents is a letter, an emoji with its U+FE0F a mark.
func wordStart(rs []rune, i int) int {
	b := charBounds(string(rs))
	k, _ := slices.BinarySearch(b, i)
	before := func(k int) rune { return rs[b[k-1]] }
	for k > 0 && unicode.IsSpace(before(k)) {
		k--
	}
	if k > 0 && unicode.Is(unicode.Han, before(k)) {
		return b[k-1]
	}
	if k == 0 {
		return 0
	}
	word := wordRune(before(k))
	for k > 0 && !unicode.IsSpace(before(k)) && !unicode.Is(unicode.Han, before(k)) && wordRune(before(k)) == word {
		k--
	}
	return b[k]
}

func wordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// wordStarts are where the words of s start, in runes: a run of letters
// and digits (an apostrophe between two of them inside it: don't), or a
// word of a run of Chinese characters, which has no spaces: the input
// method dictionary's longest word at each place in turn (ime.WordLen), a
// character alone where none is longer. It goes a character (charBounds)
// at a time, each of the kind of its first rune, so that a word never
// ends inside an emoji or before a letter's accent.
func wordStarts(s string) []int {
	rs := []rune(s)
	b := charBounds(s)
	n := len(b) - 1
	han := func(k int) bool { return k < n && unicode.Is(unicode.Han, rs[b[k]]) }
	word := func(k int) bool { return k < n && wordRune(rs[b[k]]) && !han(k) }
	joins := func(k int) bool { return k < n && (rs[b[k]] == '\'' || rs[b[k]] == '\u2019') && word(k+1) }
	var starts []int
	for k := 0; k < n; {
		switch {
		case han(k):
			var run []rune
			for j := k; han(j); j++ {
				run = append(run, rs[b[j]])
			}
			for j := 0; j < len(run); j += ime.WordLen(run[j:]) {
				starts = append(starts, b[k+j])
			}
			k += len(run)
		case word(k):
			starts = append(starts, b[k])
			k++
			for word(k) || joins(k) {
				k++
			}
		default:
			k++
		}
	}
	return starts
}

// wordBefore is the start of the word before rune i of s (wordStarts), else
// its start; wordAfter the start of the word after i, else its end: where
// Ctrl + ← → put the caret.
func wordBefore(s string, i int) int {
	starts := wordStarts(s)
	k, _ := slices.BinarySearch(starts, i)
	if k == 0 {
		return 0
	}
	return starts[k-1]
}

func wordAfter(s string, i int) int {
	starts := wordStarts(s)
	k, at := slices.BinarySearch(starts, i)
	if at {
		k++
	}
	if k == len(starts) {
		return len([]rune(s))
	}
	return starts[k]
}

// moveCaret puts the caret of field id at to; extend keeps the anchor (a
// selection). A to inside a character (a finger dragging the caret over
// the renderer's runes) goes to its end when it is after the caret, else
// to its start.
func (v *View) moveCaret(id string, to int, extend bool) {
	e := v.edit(id)
	b := charBounds(e.text)
	k, at := slices.BinarySearch(b, max(0, min(b[len(b)-1], to)))
	if !at && to < e.caret {
		k--
	}
	e.caret = b[k]
	if !extend {
		e.anchor = e.caret
	}
	e.typing = false
}

func (v *View) undoEdit(id string) {
	e := v.edit(id)
	if len(e.undo) == 0 {
		return
	}
	s := e.undo[len(e.undo)-1]
	e.undo = e.undo[:len(e.undo)-1]
	v.setText(id, e, []rune(s.text), s.caret)
	e.typing = false
}

// selectedText is what Copy takes from field n: the selection, else the
// whole text; nothing from a password.
func (v *View) selectedText(n *ui.Node) string {
	if n.Secret {
		return ""
	}
	e := v.edit(n.ID)
	if from, to, ok := e.selection(); ok {
		return string([]rune(e.text)[from:to])
	}
	return e.text
}

// editKey is a key for the focused text field n that moves its caret or
// edits it; false hands it on. In an empty field ← → go on as they do
// elsewhere (← goes back); in one with text they stop at its ends.
func (c *Core) editKey(v *View, n *ui.Node, k Key) bool {
	if c.imeComposing(v, n) {
		// Not while a word is being composed at the caret.
		switch k.Name {
		case KeyFirst, KeyLast, KeyDelete, KeySelectAll, KeyCopy, KeyCut, KeyPaste, KeyUndo:
			return true
		}
	}
	e := v.edit(n.ID)
	length := len([]rune(e.text))
	from, to, sel := e.selection()
	switch k.Name {
	case KeyLeft, KeyRight:
		if length == 0 {
			return false
		}
		step := map[string]func(string, int) int{KeyLeft: charBefore, KeyRight: charAfter}[k.Name]
		if k.Ctrl {
			step = map[string]func(string, int) int{KeyLeft: wordBefore, KeyRight: wordAfter}[k.Name]
		}
		switch {
		case k.Shift:
			v.moveCaret(n.ID, step(e.text, e.caret), true)
		case sel && !k.Ctrl && k.Name == KeyLeft:
			v.moveCaret(n.ID, from, false)
		case sel && !k.Ctrl:
			v.moveCaret(n.ID, to, false)
		default:
			v.moveCaret(n.ID, step(e.text, e.caret), false)
		}
	case KeyUp, KeyDown:
		// A field is one line: Shift + ↑ ↓ select to its start or end.
		if !k.Shift {
			return false
		}
		v.moveCaret(n.ID, map[string]int{KeyUp: 0, KeyDown: length}[k.Name], true)
	case KeyFirst:
		v.moveCaret(n.ID, 0, k.Shift)
	case KeyLast:
		v.moveCaret(n.ID, length, k.Shift)
	case KeyBackspace:
		v.deleteText(n.ID, -1, k.Long)
	case KeyDelete:
		v.deleteText(n.ID, 1, false)
	case KeySelectAll:
		e.anchor, e.caret, e.typing = 0, length, false
	case KeyCopy:
		if t := v.selectedText(n); t != "" {
			c.copyText(t)
		}
	case KeyCut:
		if sel && !n.Secret {
			c.copyText(string([]rune(e.text)[from:to]))
			v.deleteText(n.ID, -1, false)
		}
	case KeyPaste:
		v.insertText(n.ID, c.clipText())
	case KeyUndo:
		v.undoEdit(n.ID)
	default:
		return false
	}
	return true
}

// typeChr types a key pressed with Chr held into field n: the key's
// variants in turn (in pinyin mode Chinese punctuation first, not in an
// address), the nth replacing the one before it, as the E71 did. False
// for a key without variants, which types as usual.
func (c *Core) typeChr(v *View, n *ui.Node, k Key) bool {
	if k.Chr < 1 || len(k.Runes) != 1 {
		return false
	}
	vs := ime.Variants(k.Runes[0], c.ime.Mode() == ime.Zh && !c.addressField(v, n))
	if len(vs) == 0 {
		return false
	}
	if k.Chr > 1 && n.Kind == ui.KindInput {
		if prev := vs[(k.Chr-2)%len(vs)]; strings.HasSuffix(v.textBefore(n), prev) {
			e := v.edit(n.ID)
			e.anchor = e.caret - len([]rune(prev))
		}
	}
	v.insertText(n.ID, vs[(k.Chr-1)%len(vs)])
	return true
}
