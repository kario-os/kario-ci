package ext4

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"runtime"
	"testing"
	"time"
)

// dirBlock writes directory entries (name, inode, ...) into a block, the
// last one reaching its end.
func dirBlock(b []byte, entries ...any) {
	off := 0
	for i := 0; i < len(entries); i += 2 {
		name, ino := entries[i].(string), entries[i+1].(int)
		rec := 8 + (len(name)+3)&^3
		if i+2 == len(entries) {
			rec = len(b) - off
		}
		le.PutUint32(b[off:], uint32(ino))
		le.PutUint16(b[off+4:], uint16(rec))
		b[off+6] = byte(len(name))
		copy(b[off+8:], name)
		off += rec
	}
}

// image is a small ext4 image of 1 KiB blocks written by hand: a root
// directory with extents holding a file, a fast symlink and a directory
// without extents whose file goes through an indirect block.
func image() []byte {
	const bs = 1024
	img := make([]byte, 16*bs)
	sb := img[1024:]
	le.PutUint32(sb[0x00:], 32)
	le.PutUint32(sb[0x04:], 16)
	le.PutUint32(sb[0x14:], 1)
	le.PutUint32(sb[0x20:], 8192)
	le.PutUint32(sb[0x28:], 32)
	le.PutUint16(sb[0x38:], 0xEF53)
	le.PutUint32(sb[0x4C:], 1)
	le.PutUint16(sb[0x58:], 128)
	le.PutUint32(img[2*bs+0x08:], 3)
	inode := func(n int, mode uint16, size uint32, flags uint32) []byte {
		b := img[3*bs+(n-1)*128:]
		le.PutUint16(b, mode)
		le.PutUint32(b[0x04:], size)
		le.PutUint32(b[0x20:], flags)
		return b[0x28:]
	}
	extent := func(ib []byte, block uint32) {
		le.PutUint16(ib, extentMagic)
		le.PutUint16(ib[2:], 1)
		le.PutUint16(ib[4:], 4)
		le.PutUint16(ib[12+4:], 1)
		le.PutUint32(ib[12+8:], block)
	}
	dir := func(block int, entries ...any) {
		dirBlock(img[block*bs:(block+1)*bs], entries...)
	}
	extent(inode(2, ModeDir|0o755, bs, flagExtents), 10)
	dir(10, ".", 2, "..", 2, "file", 12, "dir", 13, "link", 14)
	extent(inode(12, ModeRegular|0o644, 5, flagExtents), 11)
	copy(img[11*bs:], "hello")
	le.PutUint32(inode(13, ModeDir|0o755, bs, 0), 12)
	dir(12, ".", 13, "..", 2, "deep", 15)
	le.PutUint32(inode(15, ModeRegular|0o644, 13*bs, 0)[12*4:], 13)
	le.PutUint32(img[13*bs:], 14)
	copy(img[14*bs:], "deep")
	copy(inode(14, ModeSymlink|0o777, 6, 0), "target")
	return img
}

var errEnough = errors.New("enough")

// FuzzImage is a slot image or a state partition the update tools read:
// on the build host the images given, on the phone the state partition.
func FuzzImage(f *testing.F) {
	f.Add(image())
	f.Fuzz(func(t *testing.T, img []byte) {
		if len(img) > 1<<18 {
			return
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			fs, err := Open(bytes.NewReader(img))
			if err != nil {
				return
			}
			// Walk gives a hard-linked file once per link; the harness
			// caps its own reads of them.
			n, read := 0, int64(0)
			fs.Walk(func(fl File) error {
				if n++; n > 4096 {
					return errEnough
				}
				if fl.IsRegular() && fl.Size < 1<<20 && read < 1<<24 {
					read += fl.Size
					fs.Read(fl)
				}
				return nil
			})
			if fl, err := fs.Lookup("/dir/deep"); err == nil && fl.Size < 1<<20 {
				fs.Read(fl)
			}
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("reading the image did not end")
		}
	})
}

// counter counts the bytes read through it.
type counter struct {
	r io.ReaderAt
	n int64
}

func (c *counter) ReadAt(b []byte, off int64) (int, error) {
	c.n += int64(len(b))
	return c.r.ReadAt(b, off)
}

// An extent tree whose every index entry points at the next level's one
// block would have Walk read 84^5 blocks for one inode; no more than the
// image holds are read.
func TestExtentTreeIsBounded(t *testing.T) {
	img := image()
	const bs = 1024
	img = append(img, make([]byte, 6*bs)...)
	le.PutUint32(img[1024+0x04:], 22)
	node := func(b []byte, depth int, child uint32) {
		le.PutUint16(b, extentMagic)
		n := (len(b) - 12) / 12
		le.PutUint16(b[2:], uint16(n))
		le.PutUint16(b[4:], uint16(n))
		le.PutUint16(b[6:], uint16(depth))
		for i := range n {
			e := b[12+12*i:]
			clear(e[:12])
			if depth == 0 {
				binary.LittleEndian.PutUint16(e[4:], 1)
				le.PutUint32(e[8:], 11)
			} else {
				le.PutUint32(e[4:], child)
			}
		}
	}
	node(img[3*bs+11*128+0x28:][:60], 5, 16)
	for level := 4; level >= 0; level-- {
		node(img[(16+4-level)*bs:][:bs], level, uint32(16+5-level))
	}
	c := &counter{r: bytes.NewReader(img)}
	done := make(chan error, 1)
	go func() {
		fs, err := Open(c)
		if err == nil {
			_, err = fs.Lookup("/file")
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("an extent tree of 4 billion leaves read")
		}
		if c.n > 2*int64(len(img)) {
			t.Fatalf("%d bytes read from an image of %d", c.n, len(img))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("reading the extent tree did not end")
	}
}

// allocated is what fn allocates, in bytes.
func allocated(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// inodeAt is inode n of image()'s inode table.
func inodeAt(img []byte, n int) []byte { return img[3*1024+(n-1)*128:] }

// The image the fuzzer found (testdata/fuzz/FuzzImage/2d3d20606044a77a):
// a directory of one block whose size claims 768 MiB had Walk allocate the
// 768 MiB before reading the block, and a fuzzing process doing so over
// and over ran out of memory.
func TestDirectorySizeIsBounded(t *testing.T) {
	img := image()
	le.PutUint32(inodeAt(img, 2)[0x04:], 0x30000000)
	fs, err := Open(bytes.NewReader(img))
	if err != nil {
		t.Fatal(err)
	}
	var walked, looked error
	n := allocated(func() {
		walked = fs.Walk(func(File) error { return nil })
		_, looked = fs.Lookup("/file")
	})
	if walked == nil || looked == nil || n > 1<<20 {
		t.Fatalf("walk: %v; lookup: %v; %d bytes allocated for an image of %d", walked, looked, n, len(img))
	}
	if _, err := fs.Read(File{Path: "/big", Size: 0x30000000}); err == nil {
		t.Error("read a file larger than its file system")
	}
}

// The same image's root was not even a directory: Walk read it as one.
func TestRootIsADirectory(t *testing.T) {
	img := image()
	le.PutUint16(inodeAt(img, 2), ModeRegular|0o644)
	fs, err := Open(bytes.NewReader(img))
	if err != nil {
		t.Fatal(err)
	}
	if err := fs.Walk(func(File) error { return nil }); err == nil {
		t.Fatal("walked a root that is a regular file")
	}
}

// Two extents of one file holding the same blocks would have Read read
// them once for each.
func TestExtentsDoNotOverlap(t *testing.T) {
	img := image()
	ib := inodeAt(img, 12)[0x28:]
	le.PutUint16(ib[2:], 2)
	le.PutUint16(ib[24+4:], 1)
	le.PutUint32(ib[24+8:], 11)
	fs, err := Open(bytes.NewReader(img))
	if err != nil {
		t.Fatal(err)
	}
	if f, err := fs.Lookup("/file"); err == nil {
		t.Fatalf("extents %v", f.Extents)
	}
}

// A file with an extent tree hard-linked from every entry of the root
// directory: its tree is read once, not once per link.
func TestHardLinksAreReadOnce(t *testing.T) {
	const bs = 1024
	img := append(image(), make([]byte, bs)...)
	le.PutUint32(img[1024+0x04:], 17)
	entries := []any{".", 2, "..", 2}
	for i := range 80 {
		entries = append(entries, fmt.Sprintf("f%02d", i), 12)
	}
	dirBlock(img[10*bs:11*bs], entries...)
	ib := inodeAt(img, 12)[0x28:]
	le.PutUint16(ib[6:], 1)
	clear(ib[12:24])
	le.PutUint32(ib[12+4:], 16)
	leaf := img[16*bs:]
	le.PutUint16(leaf, extentMagic)
	le.PutUint16(leaf[2:], 1)
	le.PutUint16(leaf[4:], (bs-12)/12)
	le.PutUint16(leaf[12+4:], 1)
	le.PutUint32(leaf[12+8:], 11)
	c := &counter{r: bytes.NewReader(img)}
	fs, err := Open(c)
	if err != nil {
		t.Fatal(err)
	}
	var links []File
	if err := fs.Walk(func(f File) error {
		if f.Inode == 12 {
			links = append(links, f)
		}
		return nil
	}); err != nil || len(links) != 80 {
		t.Fatalf("%d links walked: %v", len(links), err)
	}
	if c.n > 2*int64(len(img)) {
		t.Fatalf("%d bytes read from an image of %d", c.n, len(img))
	}
	for _, f := range links {
		if data, err := fs.Read(f); err != nil || string(data) != "hello" {
			t.Fatalf("%s: %q, %v", f.Path, data, err)
		}
	}
}

// A superblock claiming more blocks than the image has would make every
// bound taken from it worthless.
func TestImageShorterThanFileSystem(t *testing.T) {
	img := image()
	le.PutUint32(img[1024+0x04:], 1<<20)
	if _, err := Open(bytes.NewReader(img)); err == nil {
		t.Fatal("opened an image of 16 blocks whose file system has a million")
	}
}

// An inode table beyond the file system whose byte offset wraps around to
// the real table.
func TestInodeTableOutsideFileSystem(t *testing.T) {
	img := image()
	sb := img[1024:]
	le.PutUint32(sb[0x60:], incompat64Bit)
	le.PutUint16(sb[0xFE:], 64)
	le.PutUint32(img[2*1024+0x28:], 1<<22)
	fs, err := Open(bytes.NewReader(img))
	if err != nil {
		t.Fatal(err)
	}
	if err := fs.Walk(func(File) error { return nil }); err == nil {
		t.Fatal("read inodes from block 2^54+3")
	}
}
