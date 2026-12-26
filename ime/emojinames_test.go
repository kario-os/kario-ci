package ime

import (
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/kario-os/kario/i18n"
)

// emoji-names.tsv is what tools/imedict/emojinames.py writes: a name in
// each language for every emoji, each emoji one code point (U+FE0F after
// one shown as text by default) once, in code point order, the names of
// a language within the budget of 64 KB; its notice is the CLDR licence
// its header names. A name checked by hand against each language's CLDR
// 49 annotations file (en.xml line 1013, es.xml 1113, zh.xml 729,
// zh_Hant.xml 1114) comes out of EmojiName.
func TestEmojiNames(t *testing.T) {
	notice, err := os.ReadFile("data/NOTICE.CLDR")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(notice), "UNICODE LICENSE V3") || !strings.Contains(string(notice), "SPDX-License-Identifier: Unicode-3.0") {
		t.Error("NOTICE.CLDR is not the Unicode License v3")
	}
	if want := fmt.Sprintf("\n# sha256 %x LICENSE\n", sha256.Sum256(notice)); !strings.Contains(emojiNameData, want) {
		t.Errorf("the header does not name NOTICE.CLDR's sha256 as the tag's LICENSE: %q", want)
	}
	if !strings.Contains(emojiNameData, "\n# CLDR 49 (unicode-org/cldr, tag release-49)") {
		t.Error("the header does not name the CLDR release")
	}
	size := make([]int, len(emojiNameLangs))
	var last rune
	n := 0
	for _, line := range strings.Split(strings.TrimSuffix(emojiNameData, "\n"), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		r, w := utf8.DecodeRuneInString(f[0])
		if len(f) != 1+len(emojiNameLangs) || f[0][w:] != "" && f[0][w:] != "\ufe0f" || r <= last {
			t.Fatalf("line %q: not an emoji of one code point after %U with a name in each language", line, last)
		}
		for i, name := range f[1:] {
			if name == "" {
				t.Errorf("%q: no name in %s", f[0], emojiNameLangs[i])
			}
			// A line said once more is the same line (the Shell's read aloud).
			if strings.ContainsFunc(name, func(r rune) bool { _, ok := emojiLines()[r]; return ok }) {
				t.Errorf("%q: the %s name %q holds an emoji", f[0], emojiNameLangs[i], name)
			}
			size[i] += len(name)
		}
		last = r
		n++
	}
	if n < 1400 {
		t.Errorf("%d emoji, want the 1408 of CLDR 49", n)
	}
	for i, s := range size {
		if s > 64<<10 {
			t.Errorf("%s: %d bytes of names, over 64 KB", emojiNameLangs[i], s)
		}
	}
	for _, c := range []struct {
		r          rune
		lang, name string
		byDefault  bool
	}{
		{'\u2764', i18n.English, "red heart", false},
		{'\U0001F44D', i18n.Spanish, "pulgar hacia arriba", true},
		{'\U0001F602', i18n.SimplifiedChinese, "\u7b11\u54ed\u4e86", true},
		{'\U0001F44D', i18n.TraditionalChinese, "\u8b9a", true},
		{'\U0001F602', "zh-CN", "\u7b11\u54ed\u4e86", true},
		{'\U0001F602', i18n.TraditionalChinese, "\u611f\u52d5", true},
		{'\U0001F3FD', i18n.SimplifiedChinese, "\u4e2d\u7b49\u80a4\u8272", true},
	} {
		if name, byDefault := EmojiName(c.r, c.lang); name != c.name || byDefault != c.byDefault {
			t.Errorf("EmojiName(%U, %s) = %q, %v; want %q, %v", c.r, c.lang, name, byDefault, c.name, c.byDefault)
		}
	}
	// Not emoji of one code point: a letter, a Han character, a mark, a
	// regional indicator (a flag is two), U+FE0F itself.
	for _, r := range []rune{'a', '\u597d', '\uff0c', '#', '\U0001F1E8', '\ufe0f', utf8.RuneError} {
		if name, _ := EmojiName(r, i18n.English); name != "" {
			t.Errorf("EmojiName(%U) = %q, want none", r, name)
		}
	}
	if name, _ := EmojiName('\U0001F602', ""); name != "" {
		t.Errorf("no language: %q", name)
	}
}
