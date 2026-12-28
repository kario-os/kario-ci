package delta

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"

	"github.com/kario-os/kario/ota/verity"
)

// memChild names the directory of the payload a child of the memory test
// applies.
const memChild = "KARIO_DELTA_MEMORY_TEST"

// bigFile: a program of the size of the largest the phone has (kario-system
// is about 28 MB), larger than the memory the test allows the applier.
const bigFile = 32 << 20

// countedAt counts what is read through it.
type countedAt struct {
	r io.ReaderAt
	n int64
}

func (c *countedAt) ReadAt(p []byte, off int64) (int, error) {
	n, err := c.r.ReadAt(p, off)
	c.n += int64(n)
	return n, err
}

// The applier patches a large program without holding it: the old file is
// read from the source slot as the patch needs it and the new one is
// written as it is made, so its peak memory (a process of its own, as on
// the phone) stays below the program's size; the slot comes out the
// target byte for byte.
func TestBigFilePatchMemory(t *testing.T) {
	if dir := os.Getenv(memChild); dir != "" {
		memoryChild(t, dir)
		return
	}
	t.Parallel()
	if testing.Short() {
		t.Skip("a 32 MiB program to diff")
	}
	if _, err := os.Stat("/proc/self/status"); err != nil {
		t.Skip("no /proc/self/status to read the applier's peak memory from")
	}
	prog := program(t, bigFile)
	src, srcDesc := slotImage(t, map[string][]byte{"usr/bin/kario-system": prog, "etc/phone.conf": []byte("rollout=1\n")}, "48M")
	dst, dstDesc := slotImage(t, map[string][]byte{"usr/bin/kario-system": rebuild(prog, 3), "etc/phone.conf": []byte("rollout=10\n")}, "48M")
	v := versions{src, dst, srcDesc, dstDesc}
	payload := generateWith(t, v, Format, DefaultPiece)
	m, in := pieceOps(t, payload)
	pieces := 0
	for _, i := range in {
		pieces = max(pieces, len(m.Ops[i].Pieces))
	}
	if pieces < bigFile/DefaultPiece {
		t.Fatalf("the program's patch in %d pieces", pieces)
	}
	dir := t.TempDir()
	part := inactive(t, src)
	for name, b := range map[string][]byte{"payload": payload, "source.desc": srcDesc.Marshal(), "target.desc": dstDesc.Marshal()} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, p := range map[string]string{"source": src, "target": part} {
		if err := os.Symlink(p, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestBigFilePatchMemory$", "-test.v")
	cmd.Env = append(os.Environ(), memChild+"="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the applier: %v\n%s", err, out)
	}
	said := regexp.MustCompile(`source read (\d+) bytes, peak (\d+) kB`).FindSubmatch(out)
	if said == nil {
		t.Fatalf("the applier said:\n%s", out)
	}
	sourceRead, _ := strconv.ParseInt(string(said[1]), 10, 64)
	peak, _ := strconv.ParseInt(string(said[2]), 10, 64)
	peak <<= 10
	want, _ := os.ReadFile(dst)
	got, _ := os.ReadFile(part)
	if !bytes.Equal(got[:len(want)], want) {
		t.Fatal("the slot written is not the target")
	}
	t.Logf("a %d MiB program in %d pieces of %d MiB (payload %d bytes): applied with a peak of %.1f MiB, %.1f MiB of the source read for a %.1f MiB image",
		bigFile>>20, pieces, DefaultPiece>>20, len(payload), float64(peak)/(1<<20), float64(sourceRead)/(1<<20), float64(len(want))/(1<<20))
	if raceEnabled {
		t.Log("the peak is not held to the limit under the race detector")
		return
	}
	if peak >= bigFile*3/4 {
		t.Fatalf("peak memory %d bytes patching a %d-byte program", peak, bigFile)
	}
}

// slotChild names the image a child of the slot memory test loads, with
// the descriptor slot.desc beside it.
const slotChild = "KARIO_DELTA_SLOT_TEST"

// LoadSlot holds a slot with a peak of little more than the slot, from a
// disk image (the partition's length from its GPT) or a slot image: a plain
// file in one allocation of what it holds, a disk's gzip stream in steps of
// 8 times up to the partition's length. A gzip-compressed slot image has no
// length to go by and grows as io.ReadAll does: logged, not held to the
// bound. KARIO_DELTA_SLOT_MIB sets the slot's size (default 256, at most
// 4096; 2048 is a QCM6490 system_a).
func TestLoadSlotMemory(t *testing.T) {
	if path := os.Getenv(slotChild); path != "" {
		slotMemoryChild(t, path)
		return
	}
	t.Parallel()
	if testing.Short() {
		t.Skip("slot images of 256 MiB")
	}
	if raceEnabled {
		t.Skip("the race detector's shadow memory is not the slot's")
	}
	if _, err := os.Stat("/proc/self/status"); err != nil {
		t.Skip("no /proc/self/status to read the peak memory from")
	}
	size := int64(256 << 20)
	if mib, err := strconv.Atoi(os.Getenv("KARIO_DELTA_SLOT_MIB")); err == nil && mib > 0 {
		size = int64(mib) << 20
	}
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	desc := verity.Descriptor{DataBlocks: uint64(size) / BlockSize, HashOffset: uint64(size), Salt: []byte{1}}
	if err := os.WriteFile(at("slot.desc"), desc.Marshal(), 0o644); err != nil {
		t.Fatal(err)
	}
	sparseImage(t, at("disk.img"), gptHead(gptEntry{"rootfs_a", 2048, 2048 + uint64(size)/512 - 1}), 1<<20+size)
	sparseImage(t, at("slot.img"), nil, size)
	gzipImage(t, at("disk.img"))
	gzipImage(t, at("slot.img"))
	for _, c := range []struct {
		image string
		held  bool
	}{{"disk.img", true}, {"disk.img.gz", true}, {"slot.img", true}, {"slot.img.gz", false}} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestLoadSlotMemory$", "-test.v")
		cmd.Env = append(os.Environ(), slotChild+"="+at(c.image))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", c.image, err, out)
		}
		said := regexp.MustCompile(`loaded (\d+) bytes, allocated (\d+) bytes, peak (\d+) kB over (\d+) kB`).FindSubmatch(out)
		if said == nil {
			t.Fatalf("%s: the child said:\n%s", c.image, out)
		}
		var n [4]int64
		for i := range n {
			n[i], _ = strconv.ParseInt(string(said[i+1]), 10, 64)
		}
		over := (n[2] - n[3]) << 10
		t.Logf("%s: a %d MiB slot, %.1f MiB allocated, peak %.1f MiB over the process's %.1f MiB: %.3f times the slot",
			c.image, size>>20, float64(n[1])/(1<<20), float64(over)/(1<<20), float64(n[3])/1024, float64(over)/float64(size))
		if n[0] != size {
			t.Errorf("%s: %d bytes loaded, not %d", c.image, n[0], size)
		}
		if c.held && over > size+size/4+8<<20 {
			t.Errorf("%s: a peak of %d bytes over the process's for a %d-byte slot", c.image, over, size)
		}
	}
}

// sparseImage writes head at the start of a file of size bytes, the rest
// a hole.
func sparseImage(t *testing.T, path string, head []byte, size int64) {
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(head); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
}

// gzipImage writes path.gz.
func gzipImage(t *testing.T, path string) {
	src, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.Create(path + ".gz")
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	zw, _ := gzip.NewWriterLevel(dst, gzip.BestSpeed)
	if _, err := io.Copy(zw, src); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

// slotMemoryChild loads the image at path as phone-ota-delta generate does
// and says what that allocated and the process's peak, over what it held
// before.
func slotMemoryChild(t *testing.T, path string) {
	kB := func(field string) int64 {
		status, err := os.ReadFile("/proc/self/status")
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(`(?m)^` + field + `:\s+(\d+) kB`).FindSubmatch(status)
		if m == nil {
			t.Fatalf("no %s in %s", field, status)
		}
		n, _ := strconv.ParseInt(string(m[1]), 10, 64)
		return n
	}
	before := kB("VmRSS")
	var s *Slot
	var err error
	n := allocated(func() { s, err = LoadSlot(path, filepath.Join(filepath.Dir(path), "slot.desc"), "a") })
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("loaded %d bytes, allocated %d bytes, peak %d kB over %d kB\n", len(s.Data), n, kB("VmHWM"), before)
}

// memoryChild applies the payload in dir as phone-ota-delta does: the
// payload read as a stream, the slots as files.
func memoryChild(t *testing.T, dir string) {
	at := func(name string) string { return filepath.Join(dir, name) }
	desc := func(name string) verity.Descriptor {
		raw, err := os.ReadFile(at(name))
		if err != nil {
			t.Fatal(err)
		}
		d, err := verity.ParseDescriptor(raw)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	srcDesc, dstDesc := desc("source.desc"), desc("target.desc")
	p, err := os.Open(at("payload"))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	s, err := os.Open(at("source"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	d, err := os.OpenFile(at("target"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ss, _ := s.Stat()
	ds, _ := d.Stat()
	src := &countedAt{r: s}
	if _, err := Apply(bufio.NewReaderSize(p, 1<<20), ApplyConfig{Source: src, SourceSize: ss.Size(), SourceDesc: &srcDesc,
		Target: d, TargetSize: ds.Size(), TargetDesc: dstDesc}); err != nil {
		t.Fatal(err)
	}
	// The process's own peak: getrusage's would be the test's, which the
	// child had until it ran this binary.
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Fatal(err)
	}
	hwm := regexp.MustCompile(`(?m)^VmHWM:\s+(\d+) kB`).FindSubmatch(status)
	if hwm == nil {
		t.Fatalf("no VmHWM in %s", status)
	}
	fmt.Printf("source read %d bytes, peak %s kB\n", src.n, hwm[1])
}
