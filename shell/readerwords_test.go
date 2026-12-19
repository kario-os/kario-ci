package shell

import (
	"testing"
	"unicode"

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
