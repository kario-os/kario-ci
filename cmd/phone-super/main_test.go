package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kario-os/kario/ota/lp"
	"github.com/kario-os/kario/ota/verity"
)

// The build's writer of super images (yocto/super-test.py holds it to
// AOSP's lpmake), and its reader as slot-super maps a slot.
const lpmakePy = "../../yocto/meta-phone/files/phone-lpmake.py"

const mib = 1 << 20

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

// fakeMapper stands for the device mapper: each device's live table.
type fakeMapper struct {
	tables  map[string][]target
	reloads int
}

func (f *fakeMapper) table(name string) ([]target, error) {
	t, ok := f.tables[name]
	if !ok {
		return nil, fmt.Errorf("no device %s", name)
	}
	return slices.Clone(t), nil
}

func (f *fakeMapper) reload(name string, t []target) error {
	f.reloads++
	f.tables[name] = t
	return nil
}

// fakeDev is the block device number the slots are mapped on.
const fakeDev = "259:7"

// parseTable reads dmsetup's table lines as the kernel shows them.
func parseTable(t *testing.T, lines string) []target {
	t.Helper()
	var tab []target
	for _, l := range strings.Split(strings.TrimSpace(lines), "\n") {
		f := strings.Fields(l)
		start, _ := strconv.ParseUint(f[0], 10, 64)
		n, _ := strconv.ParseUint(f[1], 10, 64)
		tab = append(tab, target{start, n, f[2], strings.Join(f[3:], " ")})
	}
	return tab
}

// booted is the device mapper after phone-initramfs mapped the image's
// two slots, each from its own slot's copy (phone-lpmake.py's table, as
// slot-super maps them).
func booted(t *testing.T, path, base string) *fakeMapper {
	t.Helper()
	dm := &fakeMapper{tables: map[string][]target{}}
	for _, s := range []string{"a", "b"} {
		dm.tables[base+"_"+s] = parseTable(t, lpmake(t, "table", "--slot", s, path, base+"_"+s, fakeDev))
	}
	return dm
}

func metadata(t *testing.T, path string, slot int) (*lp.Metadata, lp.Geometry) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	g, err := lp.ReadGeometry(f)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := lp.ReadSlot(f, g, slot)
	if err != nil {
		t.Fatal(err)
	}
	return m, g
}

// only checks that of the image at path (before: was) only slot's two
// copies of the metadata changed, and each is want.
func only(t *testing.T, path string, was []byte, slot int, want *lp.Metadata) {
	t.Helper()
	now, _ := os.ReadFile(path)
	_, g := metadata(t, path, 1-slot)
	expect := slices.Clone(was)
	primary, backup := g.Offsets(slot)
	copy(expect[primary:], want.Marshal())
	copy(expect[backup:], want.Marshal())
	if !slices.Equal(now, expect) {
		t.Fatalf("super is not as it was with slot %d's two copies of the metadata the grown one", slot)
	}
}

func sectors(p *lp.Partition) []string {
	var s []string
	for _, e := range p.Extents {
		s = append(s, fmt.Sprintf("%d@%d", e.Sectors, e.Target))
	}
	return s
}

// An update whose root is bigger than its slot: the slot grows from the
// running slot's copy into super's free space, only the slot's own copy
// (primary and backup) is written, and its device is loaded with what the
// next boot maps from that copy. Then the other way, from the slot grown.
func TestGrow(t *testing.T) {
	path := superImage(t, "12M", "system_a:2M", "system_b:2M")
	was, _ := os.ReadFile(path)
	dm := booted(t, path, "system")
	running := slices.Clone(dm.tables["system_a"])
	msg, err := grow([]string{"-size", strconv.Itoa(4 * mib), "-super", path, "/dev/mapper/system_b"}, dm)
	if err != nil {
		t.Fatal(err)
	}
	if want := "system_b grown from 2097152 to 4194304 bytes for the image of 4194304, from slot a's copy: 8192 sectors at 6144; super has 5242880 bytes free"; msg != want {
		t.Fatalf("said %q", msg)
	}
	grown, _ := metadata(t, path, 1)
	if p, _ := grown.Partition("system_b"); !slices.Equal(sectors(p), []string{"8192@6144"}) {
		t.Fatalf("system_b: %v", sectors(p))
	}
	if a, _ := grown.Partition("system_a"); !slices.Equal(sectors(a), []string{"4096@2048"}) {
		t.Fatalf("the running slot's extents in slot b's copy: %v", sectors(a))
	}
	only(t, path, was, 1, grown)
	if dm.reloads != 1 || !slices.Equal(dm.tables["system_b"], parseTable(t, lpmake(t, "table", "--slot", "b", path, "system_b", fakeDev))) {
		t.Fatalf("system_b loaded with %v (%d loads), not what the next boot maps", dm.tables["system_b"], dm.reloads)
	}
	if !slices.Equal(dm.tables["system_a"], running) {
		t.Fatal("the running slot's device changed")
	}

	// Slot b boots (from its own copy, grown), and an update to slot a
	// needs 5 MiB less a block: from slot b's copy, past system_b.
	was, _ = os.ReadFile(path)
	dm = booted(t, path, "system")
	if _, err := grow([]string{"-size", strconv.Itoa(5*mib - 4096), "-super", path, "/dev/mapper/system_a"}, dm); err != nil {
		t.Fatal(err)
	}
	grownA, _ := metadata(t, path, 0)
	if p, _ := grownA.Partition("system_a"); !slices.Equal(sectors(p), []string{"4096@2048", "6144@14336"}) {
		t.Fatalf("system_a: %v", sectors(p))
	}
	if b, _ := grownA.Partition("system_b"); !slices.Equal(sectors(b), []string{"8192@6144"}) {
		t.Fatalf("the running slot's extents in slot a's copy: %v", sectors(b))
	}
	only(t, path, was, 0, grownA)
	if want := parseTable(t, "0 4096 linear 259:7 2048\n4096 6144 linear 259:7 14336"); !slices.Equal(dm.tables["system_a"], want) {
		t.Fatalf("system_a loaded with %v", dm.tables["system_a"])
	}
	// The slot holds the image already: nothing read or written (super
	// is not even opened).
	was, _ = os.ReadFile(path)
	msg, err = grow([]string{"-size", strconv.Itoa(5 * mib), "-super", "/nonexistent", "/dev/mapper/system_a"}, dm)
	if err != nil || msg != "system_a (5242880 bytes) holds the image of 5242880 bytes: not resized" || dm.reloads != 1 {
		t.Fatalf("an image the slot holds: %q, %v", msg, err)
	}
	if now, _ := os.ReadFile(path); string(now) != string(was) {
		t.Fatal("the image changed")
	}
}

// An incremental bundle's image is not its payload: the slot's verity
// descriptor gives the data and the hash tree after it.
func TestVerityDescriptor(t *testing.T) {
	path := superImage(t, "12M", "system_a:2M", "system_b:2M")
	d := verity.Descriptor{DataBlocks: 600, HashOffset: 600 * verity.BlockSize, Salt: []byte{1}}
	desc := filepath.Join(t.TempDir(), "target.verity.desc")
	_ = os.WriteFile(desc, d.Marshal(), 0o644)
	want := d.HashOffset + verity.TreeSize(d.DataBlocks)
	msg, err := grow([]string{"-verity", desc, "-super", path, "/dev/mapper/system_b"}, booted(t, path, "system"))
	if err != nil || !strings.HasPrefix(msg, fmt.Sprintf("system_b grown from 2097152 to 3145728 bytes for the image of %d,", want)) {
		t.Fatalf("%q, %v", msg, err)
	}
	_ = os.WriteFile(desc, []byte("not a descriptor"), 0o644)
	if _, err := grow([]string{"-verity", desc, "-super", path, "/dev/mapper/system_b"}, booted(t, path, "system")); err == nil {
		t.Fatal("grown for a descriptor that does not read")
	}
}

// What does not fit is refused with the reason and exit status 3, and so
// is, with 1, a running slot whose copy of the metadata cannot be trusted
// to say what is free: nothing on super or in the device mapper changes.
func TestRefused(t *testing.T) {
	for _, c := range []struct {
		name, size, want string
		parts            []string
		dm               func(*fakeMapper)
		image            func(raw []byte, g lp.Geometry)
		code             int
	}{
		{"over the group's maximum", "6M", "system_b would be 6291456 bytes, its group kario_b may hold 5242880", nil, nil, nil, 3},
		{"no free space", "5M", "system_b would be 5242880 bytes, 3145728 more than now: super has 2097152 bytes free",
			[]string{"scratch:5M"}, nil, nil, 3},
		{"the running slot not mapped as its copy says", "4M", "system_a is not mapped as the running slot's metadata says", nil,
			func(dm *fakeMapper) { dm.tables["system_a"][0].params = fakeDev + " 10240" }, nil, 1},
		{"the running slot not mapped", "4M", "system_a: no device system_a", nil,
			func(dm *fakeMapper) { delete(dm.tables, "system_a") }, nil, 1},
		{"the slot not mapped", "4M", "system_b: no device system_b", nil,
			func(dm *fakeMapper) { delete(dm.tables, "system_b") }, nil, 1},
		{"no copy of the running slot's", "4M", "the running slot's metadata", nil, nil,
			func(raw []byte, g lp.Geometry) {
				p, b := g.Offsets(0)
				raw[p+20] ^= 1
				raw[b+20] ^= 1
			}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := superImage(t, "12M", append([]string{"system_a:2M", "system_b:2M"}, c.parts...)...)
			dm := booted(t, path, "system")
			if c.dm != nil {
				c.dm(dm)
			}
			if c.image != nil {
				raw, _ := os.ReadFile(path)
				_, g := metadata(t, path, 1)
				c.image(raw, g)
				_ = os.WriteFile(path, raw, 0o644)
			}
			was, _ := os.ReadFile(path)
			tables := map[string][]target{}
			for k, v := range dm.tables {
				tables[k] = slices.Clone(v)
			}
			size, _ := strconv.Atoi(strings.TrimSuffix(c.size, "M"))
			_, err := grow([]string{"-size", strconv.Itoa(size * mib), "-super", path, "/dev/mapper/system_b"}, dm)
			if err == nil || !strings.Contains(err.Error(), c.want) || exitCode(err) != c.code {
				t.Fatalf("%v (exit status %d)", err, exitCode(err))
			}
			if now, _ := os.ReadFile(path); string(now) != string(was) {
				t.Fatal("super changed")
			}
			if dm.reloads != 0 || len(dm.tables) != len(tables) {
				t.Fatal("a device reloaded")
			}
			for k, v := range tables {
				if !slices.Equal(dm.tables[k], v) {
					t.Fatalf("%s changed", k)
				}
			}
		})
	}
	if _, _, _, _, err := slots("/dev/mapper/rootfs"); err == nil {
		t.Fatal("a partition without a slot suffix")
	}
	if exitCode(errors.New("other")) != 1 || exitCode(fmt.Errorf("x: %w", &lp.NoRoom{})) != 3 {
		t.Fatal("exit status")
	}
}

// The running slot's primary copy broken: the slot grows from its backup,
// and the running slot's copies stay as they are, the broken one too.
func TestFromTheRunningSlotsBackup(t *testing.T) {
	path := superImage(t, "12M", "system_a:2M", "system_b:2M")
	raw, _ := os.ReadFile(path)
	_, g := metadata(t, path, 0)
	primary, _ := g.Offsets(0)
	raw[primary+20] ^= 1
	_ = os.WriteFile(path, raw, 0o644)
	dm := booted(t, path, "system")
	msg, err := grow([]string{"-size", strconv.Itoa(3 * mib), "-super", path, "/dev/mapper/system_b"}, dm)
	if err != nil || !strings.Contains(msg, "from slot a's copy (its backup)") {
		t.Fatalf("%q, %v", msg, err)
	}
	grown, _ := metadata(t, path, 1)
	only(t, path, raw, 1, grown)
}

// The image of a board with super has it: stage.sh installs it, phone-fw
// packages it apart (phone-fw-super), that board's rauc-conf pulls it in,
// and the bundles' hooks run it from there. Without the binary the package
// is not made, and the image drops rauc-conf, whose dependency it is.
func TestInstalled(t *testing.T) {
	read := func(p string) string {
		raw, err := os.ReadFile(filepath.Join("..", "..", p))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if !strings.Contains(read("scripts/stage.sh"), `install -m 0755 "$src/phone-super" "$prefix/bin/phone-super"`) {
		t.Error("stage.sh does not install phone-super")
	}
	if !strings.Contains(read("yocto/meta-phone/recipes-phone/phone-fw/phone-fw_0.1.bb"), `FILES:${PN}-super = "${bindir}/phone-super"`) {
		t.Error("phone-fw does not package phone-super as phone-fw-super")
	}
	rauc := read("yocto/meta-phone/dynamic-layers/rauc/recipes-core/rauc/rauc-conf.bbappend")
	if !strings.Contains(rauc, `RDEPENDS:${PN} += "${@'phone-fw-super' if d.getVar('PHONE_SUPER') else ''}"`) {
		t.Error("a board with super's rauc-conf does not pull in phone-fw-super")
	}
	hooks := "yocto/meta-phone/dynamic-layers/rauc/recipes-phone/phone-bundle/files/"
	for _, h := range []string{"verity-hook", "delta-hook"} {
		if !strings.Contains(read(hooks+h), "super=${PHONE_SUPER:-/usr/bin/phone-super}") {
			t.Errorf("%s does not run /usr/bin/phone-super", h)
		}
	}
}
