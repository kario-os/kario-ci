package ime

import (
	"cmp"
	_ "embed"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

//go:embed data/charwords-extra.tsv
var charWordExtra string

// gb2312Rows are the characters of GB 2312's rows first to last (lead
// bytes); row 55 (D7) stops at D7F9.
func gb2312Rows(t *testing.T, first, last byte) []string {
	var cs []string
	dec := simplifiedchinese.GBK.NewDecoder()
	for hi := first; hi <= last; hi++ {
		for lo := byte(0xA1); lo <= 0xFE && (hi != 0xD7 || lo <= 0xF9); lo++ {
			b, err := dec.Bytes([]byte{hi, lo})
			r, _ := utf8.DecodeRune(b)
			if err != nil || utf8.RuneCount(b) != 1 || !unicode.Is(unicode.Han, r) {
				t.Fatalf("GB 2312 %X%X: %q, %v", hi, lo, b, err)
			}
			cs = append(cs, string(b))
		}
	}
	return cs
}

// charwords.tsv is what tools/imedict/charwords.py makes of the
// hand-checked charwords-extra.tsv and of zh.tsv.gz: for each character of
// GB 2312 level 1 the word of charwords-extra.tsv if it lists the character
// (- for none; it may list level-2 characters too), else the most frequent
// two-character word holding it, else the most frequent longer one, among
// the words reading it as its most frequent single-character entry does if
// there are any, else among all; a word's first entry gives its reading,
// and phrases with the particles de and le are left out. Most common
// characters have a word, and none is on the deny list.
func TestCharWords(t *testing.T) {
	level1, level2 := gb2312Rows(t, 0xB0, 0xD7), gb2312Rows(t, 0xD8, 0xF7)
	if len(level1) != 3755 || len(level2) != 3008 {
		t.Fatalf("GB 2312: %d level-1 and %d level-2 characters", len(level1), len(level2))
	}
	common, inGB := map[string]bool{}, map[string]bool{}
	for _, c := range level1 {
		common[c] = true
	}
	all := slices.Concat(level1, level2)
	for _, c := range all {
		inGB[c] = true
	}

	const capital = "\u5927\u5199"
	extra := map[string]string{}
	for _, l := range strings.Split(strings.TrimSuffix(charWordExtra, "\n"), "\n") {
		if strings.HasPrefix(l, "#") {
			continue
		}
		c, w, _ := strings.Cut(l, "\t")
		holds := utf8.RuneCountInString(w) > 1 && strings.Contains(w, c)
		if !inGB[c] || extra[c] != "" || w != "-" && w != capital && !holds {
			t.Errorf("charwords-extra.tsv: %q", l)
		}
		extra[c] = w
	}

	reading := map[string]string{}
	lines(zhData, func(l string) {
		if p := strings.Split(l, "\t"); utf8.RuneCountInString(p[0]) == 1 && reading[p[0]] == "" {
			reading[p[0]] = p[2]
		}
	})
	particle := map[string]string{"\u7684": "de", "\u4e86": "le"}
	kinds, seen := map[string]*[4]string{}, map[string]bool{}
	lines(zhData, func(l string) {
		p := strings.Split(l, "\t")
		if seen[p[0]] {
			return
		}
		seen[p[0]] = true
		rs, syls := []rune(p[0]), strings.Fields(p[2])
		if len(rs) < 2 || len(syls) != len(rs) {
			return
		}
		for i, r := range rs {
			if particle[string(r)] == syls[i] {
				return
			}
		}
		for i, r := range rs {
			c := string(r)
			if !common[c] {
				continue
			}
			if kinds[c] == nil {
				kinds[c] = new([4]string)
			}
			kind := 0
			if syls[i] != reading[c] {
				kind = 2
			}
			if len(rs) > 2 {
				kind++
			}
			if kinds[c][kind] == "" {
				kinds[c][kind] = p[0]
			}
		}
	})

	want := map[string]string{}
	for _, c := range all {
		w, ok := extra[c]
		if k := kinds[c]; !ok && k != nil {
			w = cmp.Or(k[:]...)
		}
		if w != "" && w != "-" {
			want[c] = w
		}
	}
	var words []string
	for _, l := range strings.Split(strings.TrimSuffix(charWordData, "\n"), "\n") {
		if !strings.HasPrefix(l, "#") {
			_, w, _ := strings.Cut(l, "\t")
			words = append(words, w)
		}
	}
	bad := 0
	for _, c := range all {
		if got := CharWord(c); got != want[c] {
			if bad++; bad <= 10 {
				t.Errorf("%s: %q, want %q", c, got, want[c])
			}
		}
	}
	if len(words) != len(want) || bad > 0 {
		t.Errorf("%d words, want %d; %d differ: run tools/imedict/charwords.py", len(words), len(want), bad)
	}

	// Vulgar, sexual, violent or insulting words, and a singer's name.
	deny := strings.Fields("\u5f3a\u5978 \u50bb\u903c \u715e\u7b14 \u9634\u830e \u52c3\u8d77 \u777e\u4e38 \u4e73\u623f " +
		"\u5375\u5de2 \u88f8\u4f53 \u6deb\u8361 \u6deb\u79fd \u5993\u5973 \u8d31\u4eba \u755c\u751f \u79bd\u517d " +
		"\u72d7\u5c4e \u626f\u6de1 \u767d\u75f4 \u7b28\u86cb \u81ea\u6740 \u5c60\u6740 \u6390\u6b7b \u7838\u6b7b " +
		"\u997f\u6b7b \u8272\u72fc \u5077\u7aa5 \u6881\u9759\u8339")
	for _, w := range words {
		for _, d := range deny {
			if strings.Contains(w, d) {
				t.Errorf("%s holds %s, which the deny list forbids: give its character a word in charwords-extra.tsv", w, d)
			}
		}
	}

	n, hand := 0, 0
	for _, c := range level1 {
		if want[c] != "" {
			n++
		}
		if _, ok := extra[c]; ok {
			hand++
		}
	}
	if n < 3400 {
		t.Errorf("%d of the 3755 common characters have a word", n)
	}
	t.Logf("%d of 3755 common characters have a word; charwords-extra.tsv lists %d level-1 and %d level-2 characters",
		n, hand, len(extra)-hand)
	for _, cw := range [][2]string{
		{"\u5f20", "\u4e00\u5f20"},
		{"\u957f", "\u957f\u671f"},
		{"\u5978", "\u5978\u8bc8"},
		{"\u859b", "\u59d3\u859b"},
		{"\u95eb", "\u59d3\u95eb"},
		{"\u58f9", capital},
		{"\u658c", ""},
		{"\u5f20\u4e09", ""},
		{"a", ""},
	} {
		if got := CharWord(cw[0]); got != cw[1] {
			t.Errorf("CharWord(%q) = %q, want %q", cw[0], got, cw[1])
		}
	}
}
