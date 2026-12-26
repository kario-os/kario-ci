package shell

import (
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/ime"
)

// Every mark the symbol table (the punctuation bar's are on its first
// page), multi-tap 1 and an ASCII key with its variants put in has a name
// for the screen reader; what is not a mark is said as written.
func TestMarksHaveNames(t *testing.T) {
	var marks []string
	for _, page := range symbolPages {
		marks = append(marks, page...)
	}
	for _, r := range ime.MultiTap('1') {
		if !unicode.IsDigit(r) {
			marks = append(marks, string(r))
		}
	}
	for r := rune('!'); r <= '~'; r++ {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			continue
		}
		marks = append(marks, string(r))
		for _, v := range ime.Variants(r, true) {
			if !unicode.IsLetter([]rune(v)[0]) {
				marks = append(marks, v)
			}
		}
	}
	for _, m := range marks {
		if markNames[m] == "" {
			t.Errorf("no name for %q", m)
		}
	}
	for _, s := range []string{"a", "\u5f20", "\u5f20\u4e09", "Hi!", "\uff0c\uff0c"} {
		if got := spokenMark(s); got != s {
			t.Errorf("%q said %q", s, got)
		}
	}
}

// Every emoji of the symbol table's pages is said alone by its CLDR short
// name in each language the system offers, none left to the speech
// engine, which says nothing (or its code point) for one; two emoji, or an
// emoji with a word, are not one alone.
func TestSymbolTableEmojiHaveNames(t *testing.T) {
	keepLocale(t)
	for _, l := range i18n.Languages() {
		i18n.SetLang(l.ID)
		unnamed := 0
		for _, e := range emojiTop {
			r, _ := utf8.DecodeRuneInString(e)
			name, _ := ime.EmojiName(r, l.ID)
			if got := spokenMark(e); got == e || got != name {
				unnamed++
				t.Errorf("%s: %q (%U) said %q, want its name %q", l.ID, e, r, got, name)
			}
		}
		if unnamed > 0 {
			t.Errorf("%s: %d of the symbol table's %d emoji without a name", l.ID, unnamed, len(emojiTop))
		}
		for _, s := range []string{"\U0001F602\U0001F602", "\U0001F602a", "\U0001F1E8\U0001F1F3"} {
			if got := spokenMark(s); got != s {
				t.Errorf("%s: %q said %q", l.ID, s, got)
			}
		}
	}
}
