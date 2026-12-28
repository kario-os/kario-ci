package statecutcmd

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// lose stands in for the power cut on the developer machine, whose page
// cache no cut loses: it calls snap with dir as the cut found it, then
// takes away by hand what the cut would have lost (the control file, and
// the data written in place after a synced truncation) unless keep.
func lose(t *testing.T, dir string, keep bool, snap func()) {
	t.Helper()
	old := cutPower
	t.Cleanup(func() { cutPower = old })
	cutPower = func() error {
		if snap != nil {
			snap()
		}
		if !keep {
			_ = os.Remove(filepath.Join(dir, unsyncedFile))
			for _, f := range held {
				_ = f.Truncate(0)
			}
		}
		for _, f := range held {
			f.Close()
		}
		held = nil
		return nil
	}
}

func checked(dir string) (string, bool) {
	var b bytes.Buffer
	ok := check(dir, &b)
	return b.String(), ok
}

// onDisk: each of a round's files and its copy in dir by the generation it
// holds whole, -1 for none.
func onDisk(dir string) map[string]int {
	m := map[string]int{}
	for _, w := range writes {
		m[w.name()] = -1
		if raw, err := os.ReadFile(filepath.Join(dir, w.name())); err == nil {
			if g, err := parse(w.f, raw); err == nil {
				m[w.name()] = g
			}
		}
	}
	return m
}

// tempOf: the generation the one temporary file of name in dir holds
// whole, -1 for none, -2 for more than one.
func tempOf(dir, name string) int {
	gen := -1
	for _, t := range temps(dir) {
		if t.file != name {
			continue
		}
		if gen != -1 {
			return -2
		}
		raw, _ := os.ReadFile(filepath.Join(dir, t.temp))
		for _, w := range writes {
			if w.name() == name {
				if g, err := parse(w.f, raw); err == nil {
					gen = g
				}
			}
		}
	}
	return gen
}

// TestEveryPointLeavesWhatTheReadersTake makes the emulator's cuts in their
// order on one directory, each stopped where the cut comes, and checks
// each as the next boot does.
func TestEveryPointLeavesWhatTheReadersTake(t *testing.T) {
	old := streamDelay
	t.Cleanup(func() { streamDelay = old })
	streamDelay = func() time.Duration { return 20 * time.Millisecond }
	dir := filepath.Join(t.TempDir(), "statecut")
	if out, ok := checked(dir); !ok || out != "nothing cut yet\nnext: data\n" {
		t.Fatalf("before any cut: %v %q", ok, out)
	}
	var found map[string]int
	var temp int
	point := ""
	lose(t, dir, false, func() {
		found = onDisk(dir)
		temp = map[string]int{"data": tempOf(dir, "small.json"), "copy": tempOf(dir, "kept.json.bak")}[point]
	})
	// At the cut, by point: the generation of each file and copy on the
	// disk (page cache included), the one temporary file of the write cut.
	atCut := map[string]struct {
		disk string
		temp int
	}{
		"data":    {"small.json 1, big.json 1, kept.json 1, kept.json.bak 1, raw.bin 1", 2},
		"renamed": {"small.json 3, big.json 3, kept.json 2, kept.json.bak 2, raw.bin 2", 0},
		"copy":    {"small.json 5, big.json 5, kept.json 5, kept.json.bak 4, raw.bin 4", 5},
		"torn":    {"small.json 6, big.json 6, kept.json 6, kept.json.bak 6, raw.bin 6", 0},
	}
	// What the check after it says, by point.
	says := map[string][]string{
		"data": {"the write cut, small.json of generation 2: not there, the old one read",
			"left by the write cut: .small.json."},
		"renamed": {"the write cut, big.json of generation 3: there"},
		"copy":    {"the write cut, kept.json.bak of generation 5: not there, the old one read", "left by the write cut: .kept.json.bak."},
		"torn": {"torn.json, torn: read from its copy and written again", "torn.bin, torn: read from its copy and written again",
			"lone.json, torn without a copy: read as damaged, the defaults"},
	}
	var out string
	for i, p := range points {
		point = p
		found, temp = nil, 0
		if err := cut(dir, p); !errors.Is(err, errRunning) {
			t.Fatalf("cut %d (%s): %v", i+1, p, err)
		}
		if want, ok := atCut[p]; ok {
			var got []string
			for _, w := range writes {
				got = append(got, fmt.Sprintf("%s %d", w.name(), found[w.name()]))
			}
			if g := strings.Join(got, ", "); g != want.disk || temp != want.temp {
				t.Errorf("cut %d (%s) came at: %s, temporary file of generation %d; want %s, %d", i+1, p, g, temp, want.disk, want.temp)
			}
		}
		var ok bool
		out, ok = checked(dir)
		head := fmt.Sprintf("cut %d (%s): ", i+1, p)
		if !ok || !strings.Contains(out, head+"PASS\n") {
			t.Fatalf("check after cut %d:\n%s", i+1, out)
		}
		for _, s := range append(says[p], unsyncedFile+": not there, lost with the page cache") {
			if !strings.Contains(out, head+s) {
				t.Errorf("check after cut %d (%s) does not say %q:\n%s", i+1, p, s, out)
			}
		}
		if i+1 < len(points) && !strings.HasSuffix(out, "next: "+points[i+1]+"\n") {
			t.Errorf("check after cut %d names the wrong next point:\n%s", i+1, out)
		}
	}
	if !strings.HasSuffix(out, "done: 7 cuts\n") {
		t.Errorf("after the last cut:\n%s", out)
	}
	if left := temps(dir); len(left) > 0 {
		t.Errorf("temporary files left after the stream's last round: %v", left)
	}
}

// TestCheckRefusesWhatACutMustNotLeave: each state the check is there to
// catch fails it, naming what is wrong.
func TestCheckRefusesWhatACutMustNotLeave(t *testing.T) {
	putAt := func(name string, gen int) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			for _, f := range append(append([]file{}, order...), torn...) {
				if f.name == name {
					if err := put(dir, f, gen); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
	}
	halve := func(name string) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			path := filepath.Join(dir, name)
			st, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Truncate(path, st.Size()/2); err != nil {
				t.Fatal(err)
			}
		}
	}
	both := func(a, b func(*testing.T, string)) func(*testing.T, string) {
		return func(t *testing.T, dir string) { a(t, dir); b(t, dir) }
	}
	place := func(name string, data []byte) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	dropTemps := func(t *testing.T, dir string) {
		for _, l := range temps(dir) {
			if err := os.Remove(filepath.Join(dir, l.temp)); err != nil {
				t.Fatal(err)
			}
		}
	}
	// After a first cut at "renamed": small.json 2, big.json 2, kept.json,
	// its copy and raw.bin 1; the cut came in big.json's write, small.json's
	// had returned.
	for _, c := range []struct {
		name, point string
		keep        bool // the stand-in loses nothing
		before      func(*testing.T, string)
		spoil       func(*testing.T, string)
		want        string
	}{
		{name: "a later write there with an earlier one lost", point: "renamed", spoil: putAt("raw.bin", 2), want: "out of write order: small.json 2, big.json 2, kept.json 1, kept.json.bak 1, raw.bin 2"},
		{name: "a write that had returned lost", point: "renamed", spoil: both(putAt("small.json", 1), putAt("big.json", 1)), want: "a write that had returned is lost: small.json 1, big.json 1, kept.json 1, kept.json.bak 1, raw.bin 1, small.json of generation 2 had returned"},
		{name: "a write after the cut there", point: "renamed", spoil: putAt("kept.json", 2), want: "a write begun after the cut is there"},
		{name: "a file without a copy cut short", point: "renamed", spoil: halve("big.json"), want: "big.json: damaged"},
		{name: "a file with a copy cut short", point: "renamed", spoil: halve("kept.json"), want: "kept.json was damaged, its copy read"},
		{name: "a copy cut short", point: "renamed", spoil: halve("kept.json.bak"), want: "kept.json.bak: "},
		{name: "a torn file outside the torn point", point: "renamed", spoil: halve("torn.json"), want: "torn.json: generation 1 from its copy; want generation 1 from the file"},
		{name: "the control file whole", point: "renamed", spoil: place(unsyncedFile, unsyncedData), want: "never synced, is there whole: the cut lost no page cache and proved nothing"},
		{name: "a temporary file of a write not cut", point: "renamed", spoil: place(".raw.bin.123.tmp", nil), want: "temporary files left: .raw.bin.123.tmp"},
		{name: "a temporary file of a write that had returned", point: "copy", spoil: both(dropTemps, place(".big.json.9.tmp", nil)), want: "temporary files left: .big.json.9.tmp)"},
		{name: "a temporary file of a write after the cut", point: "copy", spoil: both(dropTemps, place(".raw.bin.9.tmp", nil)), want: "temporary files left: .raw.bin.9.tmp)"},
		{name: "two temporary files of the write cut", point: "data", spoil: place(".small.json.123.tmp", nil), want: "temporary files left: "},
		{name: "a temporary file at the torn point", point: "torn", spoil: place(".torn.json.bak.77.tmp", nil), want: "temporary files left: .torn.json.bak.77.tmp"},
		{name: "a temporary file the next write did not remove", point: "renamed", before: place(".plan.json.5.tmp", nil), want: "temporary files an earlier cut left, still there after their files were written again: .plan.json.5.tmp"},
		{name: "data written in place and never synced outlives the cut", point: "torn", keep: true, want: "torn.json, torn: generation 2 from the file, written in place and never synced, yet there: the cut lost no page cache; want generation 1 from its copy"},
		{name: "a torn file without a copy read whole", point: "torn", keep: true, want: "lone.json, torn without a copy: generation 2 from the file, written in place and never synced, yet there"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "statecut")
			lose(t, dir, c.keep, nil)
			if c.before != nil {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				c.before(t, dir)
			}
			if err := cut(dir, c.point); !errors.Is(err, errRunning) {
				t.Fatalf("cut: %v", err)
			}
			if c.spoil != nil {
				c.spoil(t, dir)
			}
			out, ok := checked(dir)
			if ok || !strings.Contains(out, "cut 1 ("+c.point+"): FAIL (") || !strings.Contains(out, c.want) {
				t.Errorf("check passed or does not say %q:\n%s", c.want, out)
			}
		})
	}
}

// TestCheckTakesTheRenameACutLost: what QEMU's cut at "copy" left (cut 3
// of the first make yocto-statecut-test, 2026-12-12). WriteKeep had synced
// kept.json's temporary file and renamed it, but syncs the directory only
// after the copy: the rename was lost with the page cache, the old
// kept.json is read and its synced temporary file is left.
func TestCheckTakesTheRenameACutLost(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "statecut")
	lose(t, dir, false, nil)
	if err := cut(dir, "copy"); !errors.Is(err, errRunning) {
		t.Fatalf("cut: %v", err)
	}
	for _, l := range temps(dir) {
		if err := os.Remove(filepath.Join(dir, l.temp)); err != nil {
			t.Fatal(err)
		}
	}
	kept := order[2]
	if err := put(dir, kept, 1); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".kept.json.3229912907.tmp"), content(kept, 2), 0o600); err != nil {
		t.Fatal(err)
	}
	out, ok := checked(dir)
	for _, s := range []string{
		"cut 1 (copy): generations small.json 2, big.json 2, kept.json 1, kept.json.bak 1, raw.bin 1\n",
		"cut 1 (copy): the write cut, kept.json.bak of generation 2: not there, the old one read\n",
		"cut 1 (copy): left by the write cut: .kept.json.3229912907.tmp (its file's next write removes it)\n",
		"cut 1 (copy): PASS\n",
	} {
		if !ok || !strings.Contains(out, s) {
			t.Errorf("check does not say %q:\n%s", s, out)
		}
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"check"}, {"cut", "x"}, {"cut", "x", "nowhere"}, {"undo", "x"}} {
		var b bytes.Buffer
		if code := run(args, &b); code != 2 || b.String() != "phone-statecut check DIR | cut DIR data|renamed|copy|torn|stream\n" {
			t.Errorf("%q: %d %q", args, code, b.String())
		}
	}
}
