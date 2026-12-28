package lp

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The build's writer and reader of the same format (phone-lpmake.py): its
// output is byte for byte AOSP lpmake's (yocto/super-test.py), and what it
// reads, liblp reads.
const lpmakePy = "../../yocto/meta-phone/files/phone-lpmake.py"

const mib = 1 << 20

// lpmake runs phone-lpmake.py with args, its output.
func lpmake(t *testing.T, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3 for phone-lpmake.py")
	}
	out, err := exec.Command("python3", append([]string{lpmakePy}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("phone-lpmake.py %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// superImage is a super image phone-lpmake.py makes of the partitions
// (NAME:BYTES), as the build makes one.
func superImage(t *testing.T, size string, parts ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "super.img")
	args := []string{"make", path, "--size", size}
	for _, p := range parts {
		args = append(args, "--partition", p)
	}
	lpmake(t, args...)
	return path
}

// lpdumpExtents is what AOSP's lpdump (android-tools) reads in slot's copy
// of the image: each partition's extents as "SECTORS@TARGET", or nil
// without lpdump.
func lpdumpExtents(t *testing.T, path string, slot int) map[string][]string {
	t.Helper()
	if _, err := exec.LookPath("lpdump"); err != nil {
		t.Logf("no lpdump (AOSP android-tools): not read by liblp itself")
		return nil
	}
	out, err := exec.Command("lpdump", "--slot="+strconv.Itoa(slot), path).CombinedOutput()
	if err != nil {
		t.Fatalf("lpdump --slot=%d: %v\n%s", slot, err, out)
	}
	got, name := map[string][]string{}, ""
	ext := regexp.MustCompile(`^\s+([0-9]+) \.\. ([0-9]+) linear \S+ ([0-9]+)$`)
	for _, l := range strings.Split(string(out), "\n") {
		if n, ok := strings.CutPrefix(strings.TrimSpace(l), "Name: "); ok {
			name = n
		} else if m := ext.FindStringSubmatch(l); m != nil {
			from, _ := strconv.ParseUint(m[1], 10, 64)
			to, _ := strconv.ParseUint(m[2], 10, 64)
			got[name] = append(got[name], fmt.Sprintf("%d@%s", to-from+1, m[3]))
		}
		if strings.HasPrefix(l, "Super partition layout") {
			break
		}
	}
	return got
}

func extents(m *Metadata) map[string][]string {
	got := map[string][]string{}
	for _, p := range m.Partitions {
		for _, e := range p.Extents {
			got[p.Name] = append(got[p.Name], fmt.Sprintf("%d@%d", e.Sectors, e.Target))
		}
	}
	return got
}

func read(t *testing.T, path string, slot int) (*Metadata, Geometry) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	g, err := ReadGeometry(f)
	if err != nil {
		t.Fatal(err)
	}
	m, backup, err := ReadSlot(f, g, slot)
	if err != nil || backup {
		t.Fatalf("slot %d: %v (backup %v)", slot, err, backup)
	}
	return m, g
}

// The build's image reads as it was made, and serializes back byte for
// byte: each copy of each slot.
func TestReadsTheBuildsImage(t *testing.T) {
	path := superImage(t, "12M", "system_a:2M", "system_b:2M")
	raw, _ := os.ReadFile(path)
	for slot := range 2 {
		m, g := read(t, path, slot)
		if g != (Geometry{65536, 2, 4096}) {
			t.Fatalf("geometry %+v", g)
		}
		want := &Metadata{Major: 10, Minor: 0, HeaderTail: []byte{},
			Partitions: []Partition{
				{Name: "system_a", Attributes: 1, Group: 1, Extents: []Extent{{4096, TargetLinear, 2048, 0}}},
				{Name: "system_b", Attributes: 1, Group: 2, Extents: []Extent{{4096, TargetLinear, 6144, 0}}}},
			Groups:       []Group{{"default", 0, 0}, {"kario_a", 0, 5 * mib}, {"kario_b", 0, 5 * mib}},
			BlockDevices: []BlockDevice{{2048, mib, 0, 12 * mib, "super", 0}}}
		if !reflect.DeepEqual(m, want) {
			t.Fatalf("slot %d: %+v", slot, m)
		}
		blob := m.Marshal()
		primary, backup := g.Offsets(slot)
		for _, at := range []int64{primary, backup} {
			if !bytes.Equal(raw[at:at+int64(len(blob))], blob) {
				t.Fatalf("slot %d: the copy at %d is not what Marshal writes", slot, at)
			}
		}
		if free, _ := m.Free(); free != 7*mib {
			t.Fatalf("free %d", free)
		}
	}
	if got := lpdumpExtents(t, path, 1); got != nil && !reflect.DeepEqual(got, map[string][]string{"system_a": {"4096@2048"}, "system_b": {"4096@6144"}}) {
		t.Fatalf("lpdump: %v", got)
	}
}

// What liblp refuses is refused; a slot's primary that does not check out
// gives way to its backup.
func TestRefused(t *testing.T) {
	path := superImage(t, "12M", "system_a:2M", "system_b:2M")
	good, _ := os.ReadFile(path)
	m, g := read(t, path, 0)
	blob := m.Marshal()
	primary, backup := g.Offsets(1)
	// Each change but the checksums' own is made past them: the checksums
	// are made to match what was changed.
	for _, c := range []struct {
		name string
		at   int
		b    []byte
		sums bool
	}{
		{"magic", 0, []byte{0}, true},
		{"version 11.0", 4, []byte{11}, true},
		{"version 10.3", 6, []byte{3}, true},
		{"header checksum", 20, []byte{blob[20] ^ 1}, false},
		{"tables checksum", 60, []byte{blob[60] ^ 1}, false},
		{"tables larger than a slot", 44, []byte{1, 0, 1, 0}, true},
		{"extent entry size", 100, []byte{25}, true},
		{"device entry size", 124, []byte{63}, true},
		{"a group out of range", 128 + 48, []byte{9}, true},
	} {
		raw := append([]byte{}, blob...)
		copy(raw[c.at:], c.b)
		if c.sums {
			s := sum(raw[128:])
			copy(raw[48:80], s[:])
			copy(raw[12:44], make([]byte, 32))
			s = sum(raw[:128])
			copy(raw[12:44], s[:])
		}
		if _, err := ParseMetadata(append(raw, make([]byte, 65536-len(raw))...), g); err == nil {
			t.Errorf("%s: read", c.name)
		}
	}
	if _, err := ParseMetadata(append(append([]byte{}, blob...), make([]byte, 65536-len(blob))...), g); err != nil {
		t.Fatalf("the copy itself: %v", err)
	}
	// Slot b's primary broken: its backup; both: no copy of slot b, slot a's
	// still read.
	broken := append([]byte{}, good...)
	broken[primary+20] ^= 1
	_ = os.WriteFile(path, broken, 0o644)
	f, _ := os.Open(path)
	if m, fromBackup, err := ReadSlot(f, g, 1); err != nil || !fromBackup || !reflect.DeepEqual(m.Marshal(), blob) {
		t.Fatalf("slot b from its backup: %v %v", err, fromBackup)
	}
	f.Close()
	broken[backup+60] ^= 1
	_ = os.WriteFile(path, broken, 0o644)
	f, _ = os.Open(path)
	defer f.Close()
	if _, _, err := ReadSlot(f, g, 1); err == nil {
		t.Fatal("slot b read with both copies broken")
	}
	if _, fromBackup, err := ReadSlot(f, g, 0); err != nil || fromBackup {
		t.Fatalf("slot a: %v %v", err, fromBackup)
	}
	if _, _, err := ReadSlot(f, g, 2); err == nil {
		t.Fatal("a third slot read")
	}
}

// A slot's partition grows into super's free space: its own extents kept
// (the last one extended where the free space follows it, a new one
// where it does not), every other extent where it was, each within its
// group's maximum; what does not fit is refused with the reason.
func TestGrow(t *testing.T) {
	path := superImage(t, "12M", "system_a:2M", "system_b:2M")
	m, g := read(t, path, 0)
	b, err := m.Grow("system_b", 4*mib)
	if err != nil {
		t.Fatal(err)
	}
	if got := extents(b); !reflect.DeepEqual(got, map[string][]string{"system_a": {"4096@2048"}, "system_b": {"8192@6144"}}) {
		t.Fatalf("system_b grown: %v", got)
	}
	if got := extents(m); !reflect.DeepEqual(got, map[string][]string{"system_a": {"4096@2048"}, "system_b": {"4096@6144"}}) {
		t.Fatalf("the metadata grown from changed: %v", got)
	}
	// From slot b's copy after that (slot b running): system_a's new
	// extent follows system_b's, and is rounded up to a whole MiB.
	a, err := b.Grow("system_a", 5*mib-4096)
	if err != nil {
		t.Fatal(err)
	}
	if got := extents(a); !reflect.DeepEqual(got, map[string][]string{"system_a": {"4096@2048", "6144@14336"}, "system_b": {"8192@6144"}}) {
		t.Fatalf("system_a grown: %v", got)
	}
	if free, _ := a.Free(); free != 2*mib {
		t.Fatalf("free after both: %d", free)
	}
	// A partition of two extents as slot-super (phone-lpmake.py) and
	// liblp read it, slot a's copy written.
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	err = WriteSlot(f, g, 0, a.Marshal())
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if out := lpmake(t, "dump", "--slot", "a", path); !strings.Contains(out, "partition system_a (kario_a, readonly): 4096 sectors at 2048, 6144 sectors at 14336\n") {
		t.Fatalf("phone-lpmake.py dump --slot a:\n%s", out)
	}
	if got := lpdumpExtents(t, path, 0); got != nil && !reflect.DeepEqual(got, extents(a)) {
		t.Fatalf("lpdump --slot=0: %v", got)
	}
	// Big enough already: as it is.
	if same, err := a.Grow("system_a", 3*mib); err != nil || !reflect.DeepEqual(same, a) {
		t.Fatalf("grown though it holds the size: %v", err)
	}
	// Over the group's maximum (half of the 11 MiB after the metadata).
	_, err = m.Grow("system_b", 6*mib)
	var room *NoRoom
	if !errors.As(err, &room) || err.Error() != "system_b would be 6291456 bytes, its group kario_b may hold 5242880" {
		t.Fatalf("over the group's maximum: %v", err)
	}
	if _, err := m.Grow("system_c", mib); err == nil || errors.As(err, &room) {
		t.Fatalf("no such partition: %v", err)
	}

	// Another partition (a group without a maximum) leaves 2 MiB free.
	path = superImage(t, "12M", "system_a:2M", "system_b:2M", "scratch:5M")
	m, _ = read(t, path, 0)
	_, err = m.Grow("system_b", 5*mib)
	if !errors.As(err, &room) || err.Error() != "system_b would be 5242880 bytes, 3145728 more than now: super has 2097152 bytes free" {
		t.Fatalf("no free space: %v", err)
	}
	b, err = m.Grow("system_b", 4*mib)
	if err != nil {
		t.Fatal(err)
	}
	if got := extents(b); !reflect.DeepEqual(got, map[string][]string{"system_a": {"4096@2048"}, "system_b": {"4096@6144", "4096@20480"}, "scratch": {"10240@10240"}}) {
		t.Fatalf("grown after another partition: %v", got)
	}
	// Two partitions of one group count together.
	path = superImage(t, "12M", "system_a:2M", "system_b:2M", "vendor_b:2M")
	m, _ = read(t, path, 0)
	if _, err = m.Grow("system_b", 4*mib); !errors.As(err, &room) ||
		err.Error() != "system_b would be 4194304 bytes, its group kario_b may hold 5242880 with its other partitions' 2097152" {
		t.Fatalf("a group of two: %v", err)
	}
}

// New extents start on the block device's alignment, and metadata whose
// extents overlap or leave super is not grown.
func TestGrowAlignedAndChecked(t *testing.T) {
	m := &Metadata{Major: 10,
		Partitions: []Partition{
			{Name: "system_a", Group: 1, Extents: []Extent{{Sectors: 2049, Target: 2048}}},
			{Name: "system_b", Group: 2, Extents: []Extent{{Sectors: 2048, Target: 8192}}}},
		Groups:       []Group{{Name: "default"}, {Name: "kario_a"}, {Name: "kario_b"}},
		BlockDevices: []BlockDevice{{FirstLogicalSector: 2048, Alignment: mib, Size: 12 * mib, Name: "super"}}}
	a, err := m.Grow("system_a", 2*mib)
	if err != nil {
		t.Fatal(err)
	}
	// Its end (4097) is not aligned: the next MiB, 6144, takes the rest.
	if got := extents(a)["system_a"]; !reflect.DeepEqual(got, []string{"2049@2048", "2047@6144"}) {
		t.Fatalf("system_a: %v", got)
	}
	over := a.clone()
	over.Partitions[1].Extents[0].Target = 6000
	if _, err := over.Grow("system_b", 4*mib); err == nil || strings.Contains(err.Error(), "free") {
		t.Fatalf("grown over an overlap: %v", err)
	}
	off := a.clone()
	off.Partitions[1].Extents[0].Target = 24576 - 1024
	if _, err := off.Grow("system_b", 4*mib); err == nil {
		t.Fatal("grown with an extent off super's end")
	}
}

// torn is super cut off after n writes: the one it is in half written.
type torn struct {
	f *os.File
	n int
}

func (t *torn) ReadAt(b []byte, at int64) (int, error) { return t.f.ReadAt(b, at) }
func (t *torn) Sync() error                            { return t.f.Sync() }
func (t *torn) WriteAt(b []byte, at int64) (int, error) {
	if t.n == 0 {
		n, _ := t.f.WriteAt(b[:len(b)/2], at)
		return n, errors.New("power cut")
	}
	t.n--
	return t.f.WriteAt(b, at)
}

// WriteSlot writes only the slot's two copies; cut off at any write, the
// slot reads as it was or as written, never as nothing.
func TestWriteSlot(t *testing.T) {
	path := superImage(t, "12M", "system_a:2M", "system_b:2M")
	orig, _ := os.ReadFile(path)
	m, g := read(t, path, 0)
	b, _ := m.Grow("system_b", 4*mib)
	blob := b.Marshal()
	primary, backup := g.Offsets(1)
	for _, brokenPrimary := range []bool{false, true} {
		start := append([]byte{}, orig...)
		if brokenPrimary {
			start[primary+20] ^= 1
		}
		for cut := 0; cut <= 2; cut++ {
			_ = os.WriteFile(path, start, 0o644)
			f, _ := os.OpenFile(path, os.O_RDWR, 0)
			err := WriteSlot(&torn{f: f, n: cut}, g, 1, blob)
			got, _, rerr := ReadSlot(f, g, 1)
			f.Close()
			if (err == nil) != (cut == 2) || rerr != nil {
				t.Fatalf("primary broken %v, cut at write %d: %v; reads %v", brokenPrimary, cut, err, rerr)
			}
			if s := got.Marshal(); !bytes.Equal(s, blob) && !bytes.Equal(s, m.Marshal()) {
				t.Fatalf("primary broken %v, cut at write %d: neither the old metadata nor the new", brokenPrimary, cut)
			}
			after, _ := os.ReadFile(path)
			for i := range after {
				in := func(at int64) bool { return int64(i) >= at && int64(i) < at+int64(len(blob)) }
				if after[i] != start[i] && !in(primary) && !in(backup) {
					t.Fatalf("byte %d written, outside slot b's copies", i)
				}
			}
			if cut == 2 && (!bytes.Equal(after[primary:primary+int64(len(blob))], blob) || !bytes.Equal(after[backup:backup+int64(len(blob))], blob)) {
				t.Fatal("slot b's primary and backup are not both the new metadata")
			}
		}
	}
	// What phone-lpmake.py (as slot-super checks it) and AOSP's lpdump read
	// of slot b; slot a's copy as it was.
	if out := lpmake(t, "dump", "--slot", "b", path); !strings.Contains(out, "partition system_b (kario_b, readonly): 8192 sectors at 6144\n") {
		t.Fatalf("phone-lpmake.py dump --slot b:\n%s", out)
	}
	if out := lpmake(t, "dump", "--slot", "a", path); !strings.Contains(out, "partition system_b (kario_b, readonly): 4096 sectors at 6144\n") {
		t.Fatalf("phone-lpmake.py dump --slot a:\n%s", out)
	}
	if got := lpdumpExtents(t, path, 1); got != nil && !reflect.DeepEqual(got, extents(b)) {
		t.Fatalf("lpdump --slot=1: %v", got)
	}
	if got := lpdumpExtents(t, path, 0); got != nil && !reflect.DeepEqual(got, extents(m)) {
		t.Fatalf("lpdump --slot=0: %v", got)
	}
	if err := WriteSlot(nil, g, 2, blob); err == nil {
		t.Fatal("wrote a third slot")
	}
	if err := WriteSlot(nil, g, 1, make([]byte, 65537)); err == nil {
		t.Fatal("wrote metadata larger than a slot")
	}
}

// Format 10.2's longer header (its flags) is kept as read.
func TestHeaderV12(t *testing.T) {
	path := superImage(t, "12M", "system_a:2M", "system_b:2M")
	m, g := read(t, path, 0)
	m.Minor, m.HeaderTail = 2, append([]byte{1, 0, 0, 0}, make([]byte, 124)...)
	raw := m.Marshal()
	got, err := ParseMetadata(append(raw, make([]byte, 65536-len(raw))...), g)
	if err != nil || !reflect.DeepEqual(got, m) || le.Uint32(raw[8:]) != 256 {
		t.Fatalf("10.2: %v", err)
	}
}
