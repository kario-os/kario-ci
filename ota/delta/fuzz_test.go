package delta

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/kario-os/kario/ota/verity"
)

func fuzzManifest() *Manifest {
	d := verity.Descriptor{DataBlocks: 4, HashOffset: 4 * BlockSize, Salt: []byte{1}}
	h := strings.Repeat("ab", 32)
	return &Manifest{Format: Format, BlockSize: BlockSize, Source: Image{Size: 4 * BlockSize, SHA256: h, RootHash: h}, Target: Image{Size: 4 * BlockSize, SHA256: h}, Verity: VerityOf(d),
		Ops: []Op{
			{Type: Zero, Dst: []Extent{{0, 1}}, DstSHA256: h},
			{Type: SourceCopy, Src: []Extent{{2, 2}}, Dst: []Extent{{1, 2}}, SrcSHA256: h, DstSHA256: h},
			{Type: Replace, Dst: []Extent{{3, 1}}, Compression: CompressXZ, DataLength: 100, DataSHA256: h, DstSHA256: h},
		}}
}

// FuzzManifest is an incremental update payload's header and manifest:
// what is accepted encodes to a payload accepted the same.
func FuzzManifest(f *testing.F) {
	var b bytes.Buffer
	WriteHeader(&b, fuzzManifest())
	f.Add(b.Bytes())
	f.Fuzz(func(t *testing.T, data []byte) {
		m, err := ReadManifest(bytes.NewReader(data))
		if err != nil {
			return
		}
		var again bytes.Buffer
		if err := WriteHeader(&again, m); err != nil {
			t.Fatal(err)
		}
		n, err := ReadManifest(&again)
		if err != nil || !reflect.DeepEqual(m, n) {
			t.Fatalf("round trip: %+v, then %+v (%v)", m, n, err)
		}
	})
}

// gptEntry is a GPT partition entry: its name, first and last sector.
type gptEntry struct {
	name        string
	first, last uint64
}

// gptHead is a disk of 2048 bytes: a GPT of four entries from LBA 2, the
// first of them parts.
func gptHead(parts ...gptEntry) []byte {
	head := make([]byte, 2048)
	copy(head[512:], "EFI PART")
	le := binary.LittleEndian
	le.PutUint64(head[512+72:], 2)
	le.PutUint32(head[512+80:], 4)
	le.PutUint32(head[512+84:], 128)
	for i, p := range parts {
		e := head[1024+128*i:]
		le.PutUint64(e[32:], p.first)
		le.PutUint64(e[40:], p.last)
		for j, c := range utf16.Encode([]rune(p.name)) {
			le.PutUint16(e[56+2*j:], c)
		}
	}
	return head
}

// allocated is what fn allocates, in bytes.
func allocated(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// FuzzSlot is a slot or disk image phone-ota-delta reads: read in 10
// seconds and, unless gzip-compressed (a stream may hold far more than its
// own size), with a few times its size allocated.
func FuzzSlot(f *testing.F) {
	f.Add(gptHead(gptEntry{"rootfs_a", 3, 3}))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<17 {
			return
		}
		p := filepath.Join(t.TempDir(), "slot.img")
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		done := make(chan uint64, 1)
		go func() {
			done <- allocated(func() { LoadSlot(p, "", "a") })
		}()
		select {
		case n := <-done:
			if !bytes.HasPrefix(data, []byte{0x1f, 0x8b}) && n > 4<<20+8*uint64(len(data)) {
				t.Fatalf("%d bytes allocated reading an image of %d", n, len(data))
			}
		case <-time.After(10 * time.Second):
			t.Fatal("reading the image did not end")
		}
	})
}

// The disk wt-otaext4fuzz's probe made (testdata/fuzz/FuzzSlot/
// partition-past-end): 2048 bytes whose GPT has rootfs_a start at the
// disk's end and claim 4 GiB less a sector. LoadSlot allocated the 4 GiB
// before reading, from the plain file and from its gzip stream alike, and
// then said only "EOF"; a process doing so over and over runs out of
// memory.
func TestPartitionLengthIsBounded(t *testing.T) {
	disk := gptHead(gptEntry{"rootfs_a", 4, 4 + (4<<30)/512 - 2}, gptEntry{"state", 5, 5})
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(disk)
	_ = zw.Close()
	dir := t.TempDir()
	for name, b := range map[string][]byte{"disk.img": disk, "disk.img.gz": gz.Bytes()} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		var err error
		n := allocated(func() { _, err = LoadSlot(p, "", "a") })
		if err == nil || !strings.Contains(err.Error(), "partition rootfs_a: bytes 2048 to 4294968832, past the end of the disk (2048 bytes)") || n > 4<<20 {
			t.Errorf("%s: %v; %d bytes allocated for a disk of %d", name, err, n, len(disk))
		}
	}
}

// A partition entry whose sectors, counted in bytes, run past an int64
// gave a negative start or length, or one whose sum wraps, and LoadSlot
// sliced the disk with it.
func TestGPTPartitionsDoNotWrap(t *testing.T) {
	for _, e := range [][2]uint64{{1<<64 - 1, 1<<64 - 1}, {1, 1<<55 - 1}, {1<<54 - 1, 1<<54 - 1}} {
		disk := gptHead(gptEntry{"rootfs_a", e[0], e[1]}, gptEntry{"state", e[0], e[1]})
		parts, _ := gptPartitions(disk)
		for _, p := range parts {
			if p.start < 0 || p.len <= 0 || p.start > math.MaxInt64-p.len {
				t.Fatalf("sectors %d to %d: partition %+v", e[0], e[1], p)
			}
		}
		path := filepath.Join(t.TempDir(), "disk.img")
		if err := os.WriteFile(path, disk, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadSlot(path, "", "a"); err == nil {
			t.Fatalf("sectors %d to %d: loaded", e[0], e[1])
		}
	}
}

// A partition table whose entries' LBA wraps around when counted in bytes
// is not a partition table.
func TestGPTOffsetsDoNotWrap(t *testing.T) {
	head := make([]byte, 2048)
	copy(head[512:], "EFI PART")
	for i, b := range []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f, 0x00} {
		head[512+72+i] = b
	}
	head[512+80], head[512+84] = 4, 128
	if parts, ok := gptPartitions(head); ok {
		t.Fatalf("partitions %v", parts)
	}
}
