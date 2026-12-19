package shell

import (
	"slices"

	"github.com/kario-os/kario/ime"
)

// markNames are the marks the input method, the symbol table and a
// keyboard put in, by the name the screen reader says for one alone: a
// speech engine says nothing for most marks, it only pauses at them.
var markNames = map[string]string{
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

// spokenMark is how the reader says a text: a mark alone by its name, the
// rest as written.
func spokenMark(s string) string {
	if name, ok := markNames[s]; ok {
		return tr.T(name)
	}
	return s
}

// spokenCandidate is how the reader says what the input method highlights:
// a common character the first time in a composition with a word holding
// it, as its homophones sound the same; a mark by its name; the rest as
// written.
func (r *readerState) spokenCandidate(s string) string {
	w := ime.CharWord(s)
	if w == "" || slices.Contains(r.described, s) {
		return spokenMark(s)
	}
	r.described = append(r.described, s)
	return joinSpoken(s, tr.T("%s's %s", w, s))
}
