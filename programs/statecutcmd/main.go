// phone-statecut cuts the power in the middle of state writes on the
// emulator and checks what the cut left the way the phone's readers read
// it (yocto/qemu-statecut.sh, 11-platform-architecture.md §17): every file
// package statefile wrote is whole, the old one or the new; every write
// that had returned is there; the writes' order holds across the cut (a
// later write is never there with an earlier one lost); a file torn in
// place is read from its copy, and one without a copy is read as damaged
// (the defaults).
//
//	phone-statecut check DIR         what the last cut left, then "next: POINT",
//	                                 or "done: N cuts" once every point was cut
//	phone-statecut cut DIR POINT     a whole round of writes, then the power cut
//	                                 at POINT of the next round
//
// POINT is one of
//
//	data     the first file's data written, before its temporary file is synced
//	renamed  the big file renamed, before its directory is synced
//	copy     the kept file renamed, before its copy's temporary file is synced
//	torn     three files written again in place, as writers did before
//	         statefile: truncated (the truncation synced), the data not
//	stream   rounds of writes, the power cut at a random moment among them
//
// The cut is sysrq's b: the kernel resets the machine at once, nothing
// synced, the page cache lost and the disk keeping what it was given
// (47-6t-checklist-part1.md §14.41 does the same on the phone). Right before it a
// control file is written and never synced: the check wants it gone or
// short, else the cut lost no page cache and proved nothing.
package statecutcmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/statefile"
)

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	os.Exit(run(os.Args[1:], os.Stdout))
}

func run(args []string, out io.Writer) int {
	switch {
	case len(args) == 2 && args[0] == "check":
		if !check(args[1], out) {
			return 1
		}
		return 0
	case len(args) == 3 && args[0] == "cut" && known(args[2]):
		fmt.Fprintf(out, "cut %s: %v\n", args[2], cut(args[1], args[2]))
		return 1
	}
	fmt.Fprintf(out, "phone-statecut check DIR | cut DIR %s\n", strings.Join(uniq(points), "|"))
	return 2
}

// points: the cuts in the order the test makes them, one a boot.
var points = []string{"data", "renamed", "copy", "torn", "stream", "stream", "stream"}

func known(point string) bool {
	for _, p := range points {
		if p == point {
			return true
		}
	}
	return false
}

func uniq(ss []string) []string {
	var out []string
	for _, s := range ss {
		if len(out) == 0 || out[len(out)-1] != s {
			out = append(out, s)
		}
	}
	return out
}

// file is one of the state files the test writes.
type file struct {
	name string
	size int  // about this many bytes
	keep bool // written with its copy (statefile.WriteKeep)
	raw  bool // not JSON: read with statefile.Read and a check
}

// order: a round's files in the order it writes them; kept.json's copy is
// written right after it (writes).
var order = []file{
	{name: "small.json", size: 100},
	{name: "big.json", size: 1 << 20},
	{name: "kept.json", size: 16 << 10, keep: true},
	{name: "raw.bin", size: 64 << 10, raw: true},
}

// torn: written whole before each cut; the torn point writes them again
// in place, which the cut leaves damaged.
var torn = []file{
	{name: "torn.json", size: 8 << 10, keep: true},
	{name: "torn.bin", size: 8 << 10, keep: true, raw: true},
	{name: "lone.json", size: 8 << 10},
}

// write is one of a round's writes: a file, or the copy written after it.
type write struct {
	f    file
	copy bool
}

func (w write) name() string {
	if w.copy {
		return w.f.name + statefile.Bak
	}
	return w.f.name
}

// writes: a round's writes in their order.
var writes = func() []write {
	var ws []write
	for _, f := range order {
		ws = append(ws, write{f: f})
		if f.keep {
			ws = append(ws, write{f: f, copy: true})
		}
	}
	return ws
}()

// at: the place of a round's i-th write among all writes, the first round
// being generation 1.
func at(gen, i int) int { return (gen-1)*len(writes) + i }

type record struct {
	Gen  int    `json:"gen"`
	Fill string `json:"fill"`
}

// fill: what follows a file's generation, each of its blocks telling the
// generation that wrote it.
func fill(gen, size int) string { return strings.Repeat(fmt.Sprintf("%07d.", gen), size/8) }

func content(f file, gen int) []byte {
	if f.raw {
		return []byte(fmt.Sprintf("kario-statecut gen=%d\n%s", gen, fill(gen, f.size)))
	}
	b, _ := json.Marshal(record{Gen: gen, Fill: fill(gen, f.size)})
	return b
}

// parse: the generation that wrote raw, when raw is all that one wrote.
func parse(f file, raw []byte) (int, error) {
	var gen int
	if f.raw {
		head, _, _ := bytes.Cut(raw, []byte("\n"))
		if _, err := fmt.Sscanf(string(head), "kario-statecut gen=%d", &gen); err != nil {
			return 0, fmt.Errorf("%d bytes, no generation line", len(raw))
		}
	} else {
		var r record
		if err := json.Unmarshal(raw, &r); err != nil {
			return 0, fmt.Errorf("%d bytes: %v", len(raw), err)
		}
		gen = r.Gen
	}
	if !bytes.Equal(raw, content(f, gen)) {
		return 0, fmt.Errorf("%d bytes, not what generation %d wrote", len(raw), gen)
	}
	return gen, nil
}

// read: the generation the phone's readers get from f: statefile.ReadJSON,
// or statefile.Read with parse for a file that is not JSON; bak: read
// from the copy (the file then written again from it).
func read(dir string, f file) (gen int, bak bool, err error) {
	path := filepath.Join(dir, f.name)
	if f.raw {
		raw, bak, err := statefile.Read(path, func(b []byte) error {
			_, err := parse(f, b)
			return err
		})
		if err != nil {
			return 0, false, err
		}
		gen, _ := parse(f, raw)
		return gen, bak, nil
	}
	var r record
	if bak, err = statefile.ReadJSON(path, &r); err != nil {
		return 0, false, err
	}
	if r.Fill != fill(r.Gen, f.size) {
		return 0, bak, fmt.Errorf("decodes, but is not what generation %d wrote", r.Gen)
	}
	return r.Gen, bak, nil
}

// plan is what a cut leaves for the check after it, written whole before
// the cut.
type plan struct {
	Cuts    int      `json:"cuts"` // the cuts made, this one too
	Point   string   `json:"point"`
	Base    int      `json:"base"`           // the generation the round before the cut wrote whole
	Durable int      `json:"durable"`        // the last write (at) that had returned before the cut
	Begun   int      `json:"begun"`          // the write the cut came in; -1: not known (stream)
	Left    []string `json:"left,omitempty"` // temporary files earlier cuts left that the whole round did not remove
}

const (
	planFile     = "plan.json"
	unsyncedFile = "unsynced.txt"
)

var unsyncedData = []byte("kario-statecut unsynced\n" + fill(0, 64<<10))

// errRunning: the power cut returned, so the machine still runs.
var errRunning = errors.New("still running after the power cut")

// cutPower cuts the power and returns only when that failed (tests stand
// in for it).
var cutPower = sysrq

// sysrq: sysrq's b, the machine reset at once with nothing synced.
func sysrq() error {
	if err := os.WriteFile("/proc/sysrq-trigger", []byte("b"), 0); err != nil {
		return err
	}
	time.Sleep(10 * time.Second)
	return errRunning
}

// streamDelay: how long the stream point writes before its cut.
var streamDelay = func() time.Duration { return 300*time.Millisecond + rand.N(1700*time.Millisecond) }

// halted unwinds the writes from the sync the cut came at, once cutPower
// returned.
type halted struct{ err error }

// held keeps the files torn in place open until the cut: closing a file
// truncated to nothing has ext4 start writing its data (auto_da_alloc).
var held []*os.File

// cut writes a whole round at the generation after the highest there and
// the torn files with it, then the plan, then cuts the power at point of
// the next round. It returns only when the power was not cut.
func cut(dir, point string) (err error) {
	dir = filepath.Clean(dir)
	var last plan
	if _, err := statefile.ReadJSON(filepath.Join(dir, planFile), &last); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	statefile.SyncDir(filepath.Dir(dir))
	if err := os.Remove(filepath.Join(dir, unsyncedFile)); err == nil {
		statefile.SyncDir(dir)
	}
	base := highest(dir) + 1
	if err := writeRound(dir, base); err != nil {
		return err
	}
	for _, f := range torn {
		if err := put(dir, f, base); err != nil {
			return err
		}
	}
	p := plan{Cuts: last.Cuts + 1, Point: point, Base: base, Durable: at(base, len(writes)-1), Begun: -1}
	for _, t := range temps(dir) {
		p.Left = append(p.Left, t.temp)
	}
	next := base + 1
	switch point {
	case "data":
		p.Begun = at(next, 0)
	case "renamed":
		p.Begun, p.Durable = at(next, 1), at(next, 0)
	case "copy":
		p.Begun, p.Durable = at(next, 3), at(next, 1)
	case "torn":
		p.Begun = p.Durable
	}
	raw, _ := json.Marshal(p)
	if err := statefile.Write(filepath.Join(dir, planFile), raw, 0o600); err != nil {
		return err
	}

	// power writes the control file and cuts the power; it returns only
	// when the machine still runs.
	power := func() error {
		unsynced(dir)
		if err := cutPower(); err != nil {
			return err
		}
		return errRunning
	}
	switch point {
	case "data", "renamed", "copy":
		defer statefile.WatchSyncs(nil)
		defer func() {
			if r := recover(); r != nil {
				h, ok := r.(halted)
				if !ok {
					panic(r)
				}
				err = h.err
			}
		}()
		target := map[string]string{"data": "small.json", "renamed": "big.json", "copy": "kept.json" + statefile.Bak}[point]
		seen := false
		statefile.WatchSyncs(func(path string) {
			switch {
			case point != "renamed" && path == filepath.Join(dir, target):
				panic(halted{power()})
			case path == filepath.Join(dir, target):
				seen = true
			case seen && path == dir:
				panic(halted{power()})
			}
		})
		if err := writeRound(dir, next); err != nil {
			return err
		}
		return fmt.Errorf("round %d ended without reaching %s", next, point)
	case "torn":
		for _, f := range torn {
			fh, err := tear(filepath.Join(dir, f.name), content(f, next))
			if err != nil {
				return err
			}
			held = append(held, fh)
		}
		return power()
	}
	done := make(chan error, 1)
	go func() {
		time.Sleep(streamDelay())
		done <- power()
	}()
	for g := next; ; g++ {
		select {
		case err := <-done:
			return err
		default:
		}
		if err := writeRound(dir, g); err != nil {
			return err
		}
	}
}

// highest: the highest generation a round's file or copy in dir holds
// whole; 0 for none.
func highest(dir string) int {
	top := 0
	for _, w := range writes {
		raw, err := os.ReadFile(filepath.Join(dir, w.name()))
		if err != nil {
			continue
		}
		if gen, err := parse(w.f, raw); err == nil && gen > top {
			top = gen
		}
	}
	return top
}

func writeRound(dir string, gen int) error {
	for _, f := range order {
		if err := put(dir, f, gen); err != nil {
			return err
		}
	}
	return nil
}

func put(dir string, f file, gen int) error {
	path := filepath.Join(dir, f.name)
	if f.keep {
		return statefile.WriteKeep(path, content(f, gen), 0o600)
	}
	return statefile.Write(path, content(f, gen), 0o600)
}

// tear writes data over path in place, as writers before package
// statefile did (os.WriteFile: truncated, then written), with the
// truncation synced, as ext4's next commit would have it within seconds,
// and the data not. The file stays open (held).
func tear(path string, data []byte) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return nil, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return nil, err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// unsynced writes the control file, never synced, right before the cut.
func unsynced(dir string) {
	_ = os.WriteFile(filepath.Join(dir, unsyncedFile), unsyncedData, 0o600)
}

type leftover struct{ file, temp string }

// temps: the temporary files of the test's files in dir, by statefile's
// names for them (".<name>.<digits>.tmp").
func temps(dir string) []leftover {
	names := []string{planFile}
	for _, w := range writes {
		names = append(names, w.name())
	}
	for _, f := range torn {
		names = append(names, f.name)
		if f.keep {
			names = append(names, f.name+statefile.Bak)
		}
	}
	ents, _ := os.ReadDir(dir)
	var found []leftover
	for _, e := range ents {
		for _, n := range names {
			rest, ok := strings.CutPrefix(e.Name(), "."+n+".")
			digits, tmp := strings.CutSuffix(rest, ".tmp")
			if ok && tmp && digits != "" && strings.Trim(digits, "0123456789") == "" {
				found = append(found, leftover{n, e.Name()})
			}
		}
	}
	return found
}

// check says what the last cut left, read as the phone's readers read it,
// and which point to cut next. It reports whether it found nothing wrong.
func check(dir string, out io.Writer) bool {
	dir = filepath.Clean(dir)
	var p plan
	if _, err := statefile.ReadJSON(filepath.Join(dir, planFile), &p); errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(out, "nothing cut yet\nnext: %s\n", points[0])
		return true
	} else if err != nil {
		fmt.Fprintf(out, "plan: FAIL (%v)\n", err)
		return false
	}
	var bad, notes []string
	gens := make([]int, len(writes))
	whole := true
	for i, w := range writes {
		var gen int
		var err error
		if w.copy {
			var raw []byte
			if raw, err = os.ReadFile(filepath.Join(dir, w.name())); err == nil {
				gen, err = parse(w.f, raw)
			}
		} else {
			var bak bool
			if gen, bak, err = read(dir, w.f); err == nil && bak {
				bad = append(bad, w.name()+" was damaged, its copy read")
			}
		}
		if err != nil {
			bad = append(bad, fmt.Sprintf("%s: %v", w.name(), err))
			whole = false
		}
		gens[i] = gen
	}
	if whole {
		last := 0
		for i, g := range gens {
			last = max(last, at(g, i))
		}
		for i, g := range gens {
			if g != (last-i)/len(writes)+1 {
				bad = append(bad, "out of write order: "+describe(gens))
				break
			}
		}
		if last < p.Durable {
			bad = append(bad, fmt.Sprintf("a write that had returned is lost: %s, %s of generation %d had returned",
				describe(gens), writes[p.Durable%len(writes)].name(), p.Durable/len(writes)+1))
		}
		if p.Begun >= 0 && last > p.Begun {
			bad = append(bad, "a write begun after the cut is there: "+describe(gens))
		}
		notes = append(notes, "generations "+describe(gens))
		if p.Begun >= 0 && p.Point != "torn" {
			outcome := "not there, the old one read"
			if last >= p.Begun {
				outcome = "there"
			}
			notes = append(notes, fmt.Sprintf("the write cut, %s of generation %d: %s",
				writes[p.Begun%len(writes)].name(), p.Begun/len(writes)+1, outcome))
		}
	}
	for _, f := range torn {
		gen, bak, err := read(dir, f)
		got := describeRead(gen, bak, err, p.Point == "torn" && gen == p.Base+1)
		switch {
		case p.Point != "torn":
			if err != nil || bak || gen != p.Base {
				bad = append(bad, fmt.Sprintf("%s: %s; want generation %d from the file", f.name, got, p.Base))
			}
		case !f.keep:
			if errors.Is(err, statefile.ErrDamaged) {
				notes = append(notes, f.name+", torn without a copy: read as damaged, the defaults")
			} else {
				bad = append(bad, fmt.Sprintf("%s, torn without a copy: %s; want it read as damaged", f.name, got))
			}
		case err != nil || !bak || gen != p.Base:
			bad = append(bad, fmt.Sprintf("%s, torn: %s; want generation %d from its copy", f.name, got, p.Base))
		default:
			path := filepath.Join(dir, f.name)
			a, _ := os.ReadFile(path)
			b, _ := os.ReadFile(path + statefile.Bak)
			if bytes.Equal(a, b) {
				notes = append(notes, f.name+", torn: read from its copy and written again")
			} else {
				bad = append(bad, f.name+", torn: read from its copy but not written again from it")
			}
		}
	}
	switch raw, err := os.ReadFile(filepath.Join(dir, unsyncedFile)); {
	case err == nil && bytes.Equal(raw, unsyncedData):
		bad = append(bad, unsyncedFile+", written right before the cut and never synced, is there whole: the cut lost no page cache and proved nothing")
	case err == nil:
		notes = append(notes, fmt.Sprintf("%s: %d of its %d bytes, the rest lost with the page cache", unsyncedFile, len(raw), len(unsyncedData)))
	default:
		notes = append(notes, unsyncedFile+": not there, lost with the page cache")
	}
	var stray []string
	left := temps(dir)
	for _, t := range left {
		mine := false
		switch {
		case p.Point == "stream":
			for _, w := range writes {
				mine = mine || t.file == w.name()
			}
		case p.Begun >= 0:
			// Any write after the last that had returned, up to the one cut,
			// may have lost its rename and left its synced temporary file:
			// WriteKeep syncs the directory only after the copy.
			for i := p.Durable + 1; i <= p.Begun; i++ {
				mine = mine || t.file == writes[i%len(writes)].name()
			}
		}
		if !mine || len(left) > 1 {
			stray = append(stray, t.temp)
		} else {
			notes = append(notes, "left by the write cut: "+t.temp+" (its file's next write removes it)")
		}
	}
	if len(stray) > 0 {
		bad = append(bad, "temporary files left: "+strings.Join(stray, " "))
	}
	if len(p.Left) > 0 {
		bad = append(bad, "temporary files an earlier cut left, still there after their files were written again: "+strings.Join(p.Left, " "))
	}
	head := fmt.Sprintf("cut %d (%s)", p.Cuts, p.Point)
	for _, n := range notes {
		fmt.Fprintf(out, "%s: %s\n", head, n)
	}
	if len(bad) > 0 {
		fmt.Fprintf(out, "%s: FAIL (%s)\n", head, strings.Join(bad, "; "))
	} else {
		fmt.Fprintf(out, "%s: PASS\n", head)
	}
	if p.Cuts < len(points) {
		fmt.Fprintf(out, "next: %s\n", points[p.Cuts])
	} else {
		fmt.Fprintf(out, "done: %d cuts\n", p.Cuts)
	}
	return len(bad) == 0
}

func describe(gens []int) string {
	var s []string
	for i, g := range gens {
		s = append(s, fmt.Sprintf("%s %d", writes[i].name(), g))
	}
	return strings.Join(s, ", ")
}

// describeRead: what a reader got; unsynced: the generation written in
// place and never synced.
func describeRead(gen int, bak bool, err error, unsynced bool) string {
	switch {
	case err != nil:
		return err.Error()
	case bak:
		return fmt.Sprintf("generation %d from its copy", gen)
	case unsynced:
		return fmt.Sprintf("generation %d from the file, written in place and never synced, yet there: the cut lost no page cache", gen)
	}
	return fmt.Sprintf("generation %d from the file", gen)
}
