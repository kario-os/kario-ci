package shell

import (
	"math"
	"math/rand/v2"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/kario-os/kario/ui"
)

// The cuts as they were when they converted all of the text first.
func oldCapRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func oldFirstLine(s string, n int) string {
	s, _, cut := strings.Cut(s, "\n")
	if r := []rune(s); len(r) > n {
		s, cut = string(r[:n]), true
	}
	if cut {
		s += "…"
	}
	return s
}

func oldWidgetText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if rs := []rune(s); len(rs) > maxWidgetRunes {
		s = string(rs[:maxWidgetRunes])
	}
	return s
}

// textCapPieces make up the texts the cuts are compared on: runes of every
// width, spaces strings.Fields knows, and bytes that are not UTF-8
// (truncated, surrogate, overlong, a lone continuation that may complete a
// truncated one before it).
var textCapPieces = []string{
	"a", "z", "1", " ", "  ", "\n", "\t", "\u00a0", "\u0085", "\u3000",
	"\u00e9", "\u2603", "\U0001F600", "\uFFFD",
	"\xff", "\x80", "\xc3", "\xe2\x98", "\xed\xa0\x80", "\xf0\x9f\x98", "\xc0\xaf",
}

func randomText(r *rand.Rand, pieces int) string {
	var b strings.Builder
	for range pieces {
		b.WriteString(textCapPieces[r.IntN(len(textCapPieces))])
	}
	return b.String()
}

// A page's title is the one line its bar shows (limitContent); the rest
// of the page keeps its lines, and nothing counts as cut. Before, a
// title's line breaks and tabs went to the bar as the app sent them.
func TestPageTitleIsOneLine(t *testing.T) {
	s := ui.Screen{ID: "p", Title: "Order\n#12\tpaid\x1b", Body: []ui.Node{{Kind: ui.KindText, Text: "line 1\nline 2"}}}
	if cut := limitContent(&s); cut || s.Title != "Order #12 paid" || s.Body[0].Text != "line 1\nline 2" {
		t.Errorf("cut %v, title %q, text %q", cut, s.Title, s.Body[0].Text)
	}
}

// TestAppTextCapsAsBefore: reading only what they keep, the cuts give what
// they gave converting all of the text, invalid UTF-8 included, at and
// around their limits.
func TestAppTextCapsAsBefore(t *testing.T) {
	r := rand.New(rand.NewPCG(46, 0xdb))
	limits := []int{1, 2, 3, maxWidgetRunes, 70, 200}
	var texts []string
	for _, s := range []string{"", " ", "\xff", strings.Repeat("a", maxWidgetRunes), strings.Repeat("a", maxWidgetRunes+1),
		strings.Repeat("a ", maxWidgetRunes), strings.Repeat(" \xff", maxWidgetRunes+1), strings.Repeat("\xe2\x98", 100)} {
		texts = append(texts, s, s+"\n"+s)
	}
	for range 4000 {
		s := randomText(r, r.IntN(260))
		texts = append(texts, s)
		var starts []int
		for i := range s {
			starts = append(starts, i)
		}
		for _, n := range limits {
			for _, k := range []int{n - 1, n, n + 1, n + 2} {
				if k >= 0 && k < len(starts) {
					texts = append(texts, s[:starts[k]])
				}
			}
		}
	}
	for _, s := range texts {
		rs := []rune(s)
		if got, want := widgetText(s), oldWidgetText(s); got != want {
			t.Fatalf("widgetText(%q) = %q, was %q", s, got, want)
		}
		for _, n := range limits {
			want, wantCut := s, len(rs) > n
			if wantCut {
				want = string(rs[:n])
			}
			if got, cut := cutRunes(s, n); got != want || cut != wantCut {
				t.Fatalf("cutRunes(%q, %d) = %q %v, want %q %v", s, n, got, cut, want, wantCut)
			}
			if end := runeEnd(s, n); (end < len(s)) != wantCut || utf8.RuneCountInString(s[:end]) != min(n, len(rs)) {
				t.Fatalf("runeEnd(%q, %d) = %d", s, n, end)
			}
			if got, want := capRunes(s, n), oldCapRunes(s, n); got != want {
				t.Fatalf("capRunes(%q, %d) = %q, was %q", s, n, got, want)
			}
			if got, want := firstLine(s, n), oldFirstLine(s, n); got != want {
				t.Fatalf("firstLine(%q, %d) = %q, was %q", s, n, got, want)
			}
		}
	}
}

// leastAllocated is the fewest bytes f allocated in a few runs: what else
// the test binary runs meanwhile only adds to a run's count.
func leastAllocated(f func()) uint64 {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	least := uint64(math.MaxUint64)
	var ms runtime.MemStats
	for range 5 {
		runtime.ReadMemStats(&ms)
		before := ms.TotalAlloc
		f()
		runtime.ReadMemStats(&ms)
		least = min(least, ms.TotalAlloc-before)
	}
	return least
}

// TestAppTextCapAllocs: an app's 4 MB toast, notification, widget line or
// file name costs the event loop what it keeps of it, not a copy of all of
// it (tools/hostileload's big app).
func TestAppTextCapAllocs(t *testing.T) {
	c := &Core{cfg: Config{StateDir: t.TempDir()}}
	c.prefs = appPrefs{Values: map[string]map[string]any{}, Widgets: map[string]string{}, WidgetArgs: map[string]string{}}
	a := &App{M: &Manifest{ID: "com.example.big", Widget: true}}
	for _, unit := range []string{"y", "\u00e9", "\u2603 ", "a\xff"} {
		big := strings.Repeat(unit, 4<<20/len(unit))
		for _, cut := range []struct {
			name string
			cut  func() string
		}{
			{"toast", func() string { return capRunes(big, maxToastRunes) }},
			{"notification", func() string {
				n := ui.Notification{Title: big, Body: big}
				limitNotif(&n)
				return n.Title + n.Body
			}},
			{"first line", func() string { return firstLine(big, 200) }},
			{"file name", func() string { name, _ := cleanFileName(big); return name }},
			{"widget", func() string { _ = c.setWidget(a, big, ""); return c.prefs.Widgets[a.M.ID] }},
		} {
			var kept string
			n := leastAllocated(func() { kept = cut.cut() })
			if limit := uint64(8*len(kept) + 64<<10); n > limit {
				t.Errorf("%s of %d × %q: allocated %d bytes to keep %d (limit %d)", cut.name, len(big)/len(unit), unit, n, len(kept), limit)
			}
		}
	}
}
