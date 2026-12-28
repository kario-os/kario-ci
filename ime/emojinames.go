package ime

import (
	_ "embed"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/kario-os/kario/i18n"
)

// emoji-names.tsv: the CLDR short names of the emoji of one code point
// (tools/imedict/emojinames.py, Unicode License v3: NOTICE.CLDR), each
// emoji written as Unicode writes it fully qualified. Its lines are read
// where it is embedded, as charwords.tsv's; only the index of where each
// emoji's line is stays in memory.
//
//go:embed data/emoji-names.tsv
var emojiNameData string

// emojiNameLangs are the languages of emoji-names.tsv's columns after the
// emoji.
var emojiNameLangs = []string{i18n.English, i18n.Spanish, i18n.SimplifiedChinese, i18n.TraditionalChinese}

// emojiLine is where an emoji's names start in emojiNameData; text: it is
// written with U+FE0F after it, being shown as text by default.
type emojiLine struct {
	at   int32
	text bool
}

var emojiLines = sync.OnceValue(func() map[rune]emojiLine {
	lines := map[rune]emojiLine{}
	for i := 0; i < len(emojiNameData); {
		line, _, _ := strings.Cut(emojiNameData[i:], "\n")
		if e, _, ok := strings.Cut(line, "\t"); ok && !strings.HasPrefix(line, "#") {
			r, n := utf8.DecodeRuneInString(e)
			lines[r] = emojiLine{int32(i + len(e) + 1), e[n:] == "\ufe0f"}
		}
		i += len(line) + 1
	}
	return lines
})

// EmojiName is the CLDR short name in lang of the emoji r ("" when r is
// none, or has no name in lang), and whether r is shown as an emoji by
// default, without U+FE0F after it (not ❤ but 😂).
func EmojiName(r rune, lang string) (name string, byDefault bool) {
	l, ok := emojiLines()[r]
	if !ok {
		return "", false
	}
	col := slices.Index(emojiNameLangs, i18n.Canonical(lang))
	if col < 0 {
		return "", false
	}
	line, _, _ := strings.Cut(emojiNameData[l.at:], "\n")
	for range col {
		_, line, _ = strings.Cut(line, "\t")
	}
	name, _, _ = strings.Cut(line, "\t")
	return name, !l.text
}
