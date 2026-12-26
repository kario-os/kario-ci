package shell

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kario-os/kario/ime"
)

// markNames are the marks the input method, the symbol table and a
// keyboard put in, by the name the screen reader says for one alone: a
// speech engine says nothing for most marks, it only pauses at them.
var markNames = map[string]string{
	" ":      "space",
	"\uff0c": "comma", ",": "comma",
	"\u3002": "full stop", ".": "dot",
	"\uff1f": "question mark", "?": "question mark",
	"\uff01": "exclamation mark", "!": "exclamation mark",
	"\u3001": "enumeration comma",
	"\uff1a": "colon", ":": "colon",
	"\uff1b": "semicolon", ";": "semicolon",
	"…": "ellipsis", "……": "ellipsis",
	"“": "left quotation mark", "\u300c": "left quotation mark", "«": "left quotation mark",
	"”": "right quotation mark", "\u300d": "right quotation mark", "»": "right quotation mark",
	"‘": "left single quotation mark", "\u300e": "left single quotation mark",
	"’": "right single quotation mark", "\u300f": "right single quotation mark",
	"\"": "quotation mark", "'": "single quotation mark",
	"\uff08": "left parenthesis", "(": "left parenthesis",
	"\uff09": "right parenthesis", ")": "right parenthesis",
	"\u3010": "left bracket", "\u3014": "left bracket", "[": "left bracket",
	"\u3011": "right bracket", "\u3015": "right bracket", "]": "right bracket",
	"{": "left brace", "}": "right brace",
	"\u300a": "left title mark", "\u3008": "left title mark",
	"\u300b": "right title mark", "\u3009": "right title mark",
	"—": "dash", "——": "dash", "–": "dash",
	"-": "hyphen", "\uff0d": "hyphen", "_": "underscore",
	"\uff5e": "tilde", "~": "tilde",
	"·": "middle dot",
	"@": "at sign", "\uff20": "at sign",
	"#": "number sign", "*": "asterisk", "&": "ampersand",
	"/": "slash", "\\": "backslash", "|": "vertical bar", "^": "caret", "`": "grave accent",
	"+": "plus sign", "=": "equals sign", "<": "less-than sign", ">": "greater-than sign",
	"%": "percent sign", "\uff05": "percent sign",
	"$": "dollar sign", "\uffe5": "yuan sign", "¥": "yen sign", "€": "euro sign", "£": "pound sign", "¢": "cent sign",
	"¡": "inverted exclamation mark", "¿": "inverted question mark",
	"☺": "smiling face", "☹": "frowning face", "♥": "heart", "★": "solid star", "☆": "hollow star",
	"✓": "check mark", "✗": "cross mark",
	"→": "right arrow", "←": "left arrow", "↑": "up arrow", "↓": "down arrow",
	"♪": "musical note", "☀": "sun", "☁": "cloud", "☂": "umbrella", "☎": "telephone", "✉": "envelope", "✈": "airplane",
	"©": "copyright sign", "°": "degree sign", "±": "plus-minus sign", "×": "multiplication sign", "÷": "division sign",
	"∞": "infinity",
}

// spokenMark is how the reader says a text: a mark alone by its name, an
// emoji alone by its CLDR short name (ime.EmojiName), the rest as written.
func spokenMark(s string) string {
	if name, ok := markNames[s]; ok {
		return tr.T(name)
	}
	if r, n := utf8.DecodeRuneInString(s); n > 0 && (s[n:] == "" || s[n:] == "\ufe0f") {
		if name, _ := ime.EmojiName(r, tr.Lang()); name != "" {
			return name
		}
	}
	return s
}

// spokenEmoji is text as the reader says it: an emoji shown as one (by
// default, or with U+FE0F after it) by its name in place, as TalkBack
// does, a speech engine saying nothing for it. A space keeps the name from
// running into a word or another name beside it (none between Han
// characters), a zero-width joiner between two names is one; no mark is
// added, so the engine pauses as before. An emoji without a name stays.
func spokenEmoji(text string) string {
	lang := tr.Lang()
	var b strings.Builder
	var last rune
	named := false
	for i := 0; i < len(text); {
		r, n := utf8.DecodeRuneInString(text[i:])
		vs := strings.HasPrefix(text[i+n:], "\ufe0f")
		name, byDefault := ime.EmojiName(r, lang)
		switch {
		case named && r == '\u200d':
		case name == "" || !byDefault && !vs:
			if named && runTogether(last, r) {
				b.WriteByte(' ')
			}
			b.WriteString(text[i : i+n])
			last, named = r, false
		default:
			if first, _ := utf8.DecodeRuneInString(name); named || runTogether(last, first) {
				b.WriteByte(' ')
			}
			b.WriteString(name)
			last, _ = utf8.DecodeLastRuneInString(name)
			named = true
			if vs {
				n += len("\ufe0f")
			}
		}
		i += n
	}
	return b.String()
}

// runTogether: a word ending in a and one starting with b would run
// together side by side, but for two Han characters.
func runTogether(a, b rune) bool {
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	return word(a) && word(b) && !(unicode.Is(unicode.Han, a) && unicode.Is(unicode.Han, b))
}

// caretSpoken is what the reader says when the caret of a field moves, its
// text the same (was and now are the field before and after): what the
// caret moved over, as a phone's screen reader says it, one character as
// spokenChar says it, so that a homophone typed is told apart by ear; with
// the selection changed, what it let go of and what it took in.
func caretSpoken(was, now spokenItem) string {
	rs := []rune(now.value)
	over := func(from, to int) string { return spokenMark(string(rs[from:to])) }
	from, to := min(was.caret, was.anchor), max(was.caret, was.anchor)
	from2, to2 := min(now.caret, now.anchor), max(now.caret, now.anchor)
	if from == to && from2 == to2 {
		return spokenChar(string(rs[min(was.caret, now.caret):max(was.caret, now.caret)]))
	}
	var parts []string
	for _, s := range outside(from, to, from2, to2) {
		parts = append(parts, over(s[0], s[1]), tr.T("not selected"))
	}
	for _, s := range outside(from2, to2, from, to) {
		parts = append(parts, over(s[0], s[1]), tr.T("selected"))
	}
	return joinSpoken(parts...)
}

// deleted is what an edit took out of a field (was and now are the field
// before and after): the selection, or a run just before or after the
// caret, the caret left where the run was; "" for any other change, such
// as typing over a selection or the app setting the text.
func deleted(was, now spokenItem) string {
	if !was.edit || !now.edit || !now.edited || now.caret != now.anchor {
		return ""
	}
	rs, left := []rune(was.value), []rune(now.value)
	from, to := now.caret, now.caret+len(rs)-len(left)
	if from >= to || from > len(left) || string(rs[:from]) != string(left[:from]) || string(rs[to:]) != string(left[from:]) {
		return ""
	}
	if lo, hi := min(was.caret, was.anchor), max(was.caret, was.anchor); lo < hi && (lo != from || hi != to) || lo == hi && lo != from && lo != to {
		return ""
	}
	return string(rs[from:to])
}

// outside are the runs of [from, to) not in [from2, to2).
func outside(from, to, from2, to2 int) [][2]int {
	if from2 >= to2 || to2 <= from || from2 >= to {
		from2, to2 = to, to
	}
	var runs [][2]int
	if from < from2 {
		runs = append(runs, [2]int{from, from2})
	}
	if to2 < to {
		runs = append(runs, [2]int{to2, to})
	}
	return runs
}

// spokenChar is how the reader says a text alone: a common character with
// a word holding it (ime.CharWord), as its homophones sound the same; the
// rest as spokenMark says it.
func spokenChar(s string) string {
	if w := ime.CharWord(s); w != "" {
		return joinSpoken(s, tr.T("%s's %s", w, s))
	}
	return spokenMark(s)
}

// spokenCandidate is how the reader says what the input method highlights:
// a common character with its word the first time in a composition, after
// that alone (spokenChar, spokenMark).
func (r *readerState) spokenCandidate(s string) string {
	if ime.CharWord(s) == "" || slices.Contains(r.described, s) {
		return spokenMark(s)
	}
	r.described = append(r.described, s)
	return spokenChar(s)
}
