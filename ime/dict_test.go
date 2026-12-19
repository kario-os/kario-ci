package ime

import (
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestMappedDictMatchesBuilt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ime.dict")
	if err := WriteDict(path); err != nil {
		t.Fatal(err)
	}
	b, err := mapFile(path)
	if err != nil {
		t.Fatal(err)
	}
	mapped, err := openDict(b)
	if err != nil {
		t.Fatal(err)
	}
	built := load()
	for _, q := range []struct {
		s  string
		t9 bool
	}{{"zhongguo", false}, {"zgr", false}, {"94664486", true}, {"xian", false}, {"ni'hao", false}} {
		a, b := built.zhCandidates(q.s, q.t9, "", false), mapped.zhCandidates(q.s, q.t9, "", false)
		if !reflect.DeepEqual(a, b) || len(a) == 0 {
			t.Fatalf("%s: built %v, mapped %v", q.s, a, b)
		}
	}
	if a, b := built.enCandidates("4663", true), mapped.enCandidates("4663", true); !reflect.DeepEqual(a, b) || len(a) == 0 {
		t.Fatalf("en: %v vs %v", a, b)
	}
	if a, b := built.association(zh("zhongguo")), mapped.association(zh("zhongguo")); !reflect.DeepEqual(a, b) || len(a) == 0 {
		t.Fatalf("association: %v vs %v", a, b)
	}
}

func TestDamagedDictRejected(t *testing.T) {
	blob := BuildDict()
	for name, b := range map[string][]byte{
		"short":    blob[:20],
		"magic":    append([]byte("XXXXXXXX"), blob[8:]...),
		"truncate": blob[:len(blob)/2],
	} {
		if _, err := openDict(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	other := append([]byte{}, blob...)
	other[8] ^= 1
	if _, err := openDict(other); err == nil {
		t.Errorf("stale source checksum accepted")
	}
}

// The supplements (data/zh-extra.tsv, en-extra.tsv) are well formed: a
// frequency on their list's scale, and each Chinese character read as the
// 2009 list reads it, so that no syllable comes from a typo.
func TestExtraWords(t *testing.T) {
	readings := map[string]map[string]bool{}
	lines(zhData, func(l string) {
		if p := strings.Split(l, "\t"); len(p) == 3 && utf8.RuneCountInString(p[0]) == 1 {
			if readings[p[0]] == nil {
				readings[p[0]] = map[string]bool{}
			}
			readings[p[0]][p[2]] = true
		}
	})
	seen := map[string]bool{}
	n := 0
	merged(nil, zhExtra, zhKey, func(p []string) {
		n++
		f, err := strconv.ParseFloat(p[1], 64)
		if len(p) != 3 || err != nil || f <= 0 || seen[p[0]] {
			t.Errorf("zh-extra.tsv: %q", p)
			return
		}
		seen[p[0]] = true
		syls := strings.Fields(p[2])
		if len(syls) != utf8.RuneCountInString(p[0]) {
			t.Errorf("zh-extra.tsv: %s has %d syllables", p[0], len(syls))
			return
		}
		for i, r := range []rune(p[0]) {
			if !readings[string(r)][syls[i]] {
				t.Errorf("zh-extra.tsv: %s: %c is not read %s", p[0], r, syls[i])
			}
		}
	})
	merged(nil, enExtra, enKey, func(p []string) {
		n++
		f, err := strconv.Atoi(p[1])
		if len(p) != 2 || err != nil || f < 1 || f > 255 || T9(p[0]) == "" || seen[p[0]] {
			t.Errorf("en-extra.tsv: %q", p)
		}
		seen[p[0]] = true
	})
	if n < 100 {
		t.Errorf("%d supplement words", n)
	}
}
