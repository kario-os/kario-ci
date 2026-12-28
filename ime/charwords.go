package ime

import (
	_ "embed"
	"strings"
)

// charwords.tsv: for each common character (GB 2312 level 1) a word holding
// it, from the hand-checked charwords-extra.tsv or else from zh.tsv.gz
// (tools/imedict/charwords.py). Searched where it is embedded, as the
// Shell's screen reader asks for a word now and then: a table would stay in
// the Shell's memory.
//
//go:embed data/charwords.tsv
var charWordData string

// CharWord is a common word holding the character c, by which a listener
// tells it from its homophones (U+5F20 in a word other than U+7AE0's), or
// for a financial numeral the word for capital; "" for a rare character, a
// character with no fitting word or anything but one character.
func CharWord(c string) string {
	if c == "" || strings.ContainsAny(c, "\t\n") {
		return ""
	}
	i := strings.Index(charWordData, "\n"+c+"\t")
	if i < 0 {
		return ""
	}
	w, _, _ := strings.Cut(charWordData[i+len(c)+2:], "\n")
	return w
}
