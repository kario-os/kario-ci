package media

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// standIn exports a slot as a memfd of its size (named dmabuf-standin):
// what the subscription and the Shell do with the descriptors, where the
// kernel makes no dmabufs; got: the offsets and sizes asked.
type standIn struct{ got [][2]int }

func (e *standIn) export(_ *os.File, off, size int) (*os.File, error) {
	e.got = append(e.got, [2]int{off, size})
	fd, err := unix.MemfdCreate("dmabuf-standin", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "dmabuf-standin")
	return f, f.Truncate(int64(size))
}

// openNamed counts this process's descriptors on memfds called name.
func openNamed(t *testing.T, name string) int {
	t.Helper()
	ents, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range ents {
		if l, err := os.Readlink("/proc/self/fd/" + e.Name()); err == nil && strings.HasPrefix(l, "/memfd:"+name+" ") {
			n++
		}
	}
	return n
}

func testFrame(w, h int, seq uint32) *Frame {
	f := NewFrame(w, h)
	for i := range f.Pix {
		f.Pix[i] = byte(i*7) + byte(seq)
	}
	f.Seq = seq
	return f
}

// A surface laid out for import: rows of 4 bytes a pixel (R, G, B, 0xff)
// a multiple of 256 bytes long, each slot on whole pages of its own and
// exported as one, the header saying where; a reader gets the RGB back.
func TestDmabufSurfaceLayout(t *testing.T) {
	var e standIn
	s, err := NewDmabufSurface(5, 3, e.export)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	page := os.Getpagesize()
	if len(e.got) != 2 || e.got[0] != [2]int{page, page} || e.got[1] != [2]int{2 * page, page} {
		t.Fatalf("exported %v, want each slot's whole pages: [[%d %d] [%d %d]]", e.got, page, page, 2*page, page)
	}
	if len(s.Dmabufs()) != 2 {
		t.Fatalf("%d dmabufs", len(s.Dmabufs()))
	}
	head := s.mem[:surfaceXHeader]
	word := func(at int) uint32 { return binary.LittleEndian.Uint32(head[at:]) }
	if string(head[:8]) != SurfaceXMagic || word(8) != 5 || word(12) != 3 || word(28) != 256 ||
		word(32) != uint32(page) || word(36) != uint32(2*page) || word(40) != 0x34324258 {
		t.Fatalf("header % x", head)
	}
	f := testFrame(5, 3, 1)
	s.Publish(f)
	slot := s.mem[2*page:]
	for _, p := range [][2]int{{0, 0}, {4, 0}, {0, 2}, {4, 2}} {
		x, y := p[0], p[1]
		got, want := slot[256*y+4*x:256*y+4*x+4], append(f.Pix[3*(5*y+x):3*(5*y+x)+3:3*(5*y+x)+3], 0xff)
		if string(got) != string(want) {
			t.Errorf("pixel %d,%d: % x, want % x", x, y, got, want)
		}
	}
	r, err := OpenSurface(s.File())
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Munmap(r.mem)
	if r.W != 5 || r.H != 3 || r.Seq() != 1 {
		t.Fatalf("read as %dx%d, frame %d", r.W, r.H, r.Seq())
	}
	s.Publish(testFrame(5, 3, 2))
	if got := r.Latest(); got == nil || got.Seq != 2 || string(got.Pix) != string(testFrame(5, 3, 2).Pix) {
		t.Errorf("read back %+v", got)
	}
	var viewed []byte
	if !r.View(func(f *Frame) { viewed = append(viewed, f.Pix...) }) || string(viewed) != string(testFrame(5, 3, 2).Pix) {
		t.Errorf("viewed % x", viewed)
	}
	if err := SealedSurface(s.File(), 5, 3); err == nil {
		t.Error("SealedSurface (the RGB layout, for web views) took one laid out for import")
	}
	for w := 1; w <= 9; w++ {
		x, err := NewDmabufSurface(w, 2, e.export)
		if err != nil {
			t.Fatal(err)
		}
		f := testFrame(w, 2, uint32(w))
		x.Publish(f)
		for i := 0; i < 2*w; i++ {
			px := x.mem[x.off[1]+256*(i/w)+4*(i%w):][:4]
			if string(px) != string(append(f.Pix[3*i:3*i+3:3*i+3], 0xff)) {
				t.Errorf("%d wide, pixel %d: % x, want % x ff", w, i, px, f.Pix[3*i:3*i+3])
			}
		}
		x.Close()
	}
}

// Publish brackets its writes to a slot with DMA_BUF_IOCTL_SYNC on that
// slot's dmabuf: the start before the first byte, the end after the last,
// both for writing; nothing for an RGB surface.
func TestDmabufSurfacePublishSyncs(t *testing.T) {
	var e standIn
	s, err := NewDmabufSurface(4, 2, e.export)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	type call struct {
		slot   int
		flags  uint64
		pixels byte
	}
	var calls []call
	real := dmaSync
	t.Cleanup(func() { dmaSync = real })
	dmaSync = func(b *os.File, flags uint64) error {
		for i, sb := range s.bufs {
			if sb == b {
				calls = append(calls, call{i, flags, s.mem[s.off[i]]})
			}
		}
		return nil
	}
	f := NewFrame(4, 2)
	for seq := uint32(1); seq <= 2; seq++ {
		for i := range f.Pix {
			f.Pix[i] = byte(10 * seq)
		}
		f.Seq = seq
		s.Publish(f)
	}
	want := []call{{1, dmaBufSyncStart | dmaBufSyncWrite, 0}, {1, dmaBufSyncEnd | dmaBufSyncWrite, 10},
		{0, dmaBufSyncStart | dmaBufSyncWrite, 0}, {0, dmaBufSyncEnd | dmaBufSyncWrite, 20}}
	if len(calls) != len(want) {
		t.Fatalf("syncs %+v, want %+v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Errorf("sync %d: %+v, want %+v", i, calls[i], want[i])
		}
	}
	rgb, err := NewSurface(4, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer rgb.Close()
	calls = nil
	rgb.Publish(f)
	if len(calls) != 0 {
		t.Errorf("an RGB surface synced: %+v", calls)
	}
}

// A sync the kernel refuses is kept for the media service to log, and the
// frame still goes out.
func TestDmabufSurfaceSyncErr(t *testing.T) {
	var e standIn
	s, err := NewDmabufSurface(4, 2, e.export)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Publish(testFrame(4, 2, 1))
	if !errors.Is(s.SyncErr(), unix.ENOTTY) || s.Seq() != 1 {
		t.Errorf("sync on a memfd: %v, frame %d", s.SyncErr(), s.Seq())
	}
}

// What makes no dmabuf, or one a writer cannot sync, is no export: the
// media service falls back to the RGB surface; nothing is left open.
func TestProbeDmabufs(t *testing.T) {
	before := openNamed(t, "dmabuf-standin")
	refuse := func(*os.File, int, int) (*os.File, error) { return nil, unix.ENOENT }
	if err := ProbeDmabufs(refuse); !errors.Is(err, unix.ENOENT) {
		t.Errorf("an exporter that makes none: %v", err)
	}
	var e standIn
	if err := ProbeDmabufs(e.export); !errors.Is(err, unix.ENOTTY) {
		t.Errorf("one that cannot be synced: %v", err)
	}
	if _, err := NewDmabufSurface(4, 2, refuse); err == nil {
		t.Error("a surface laid out for import without its dmabufs")
	}
	if _, err := NewDmabufSurface(4, 2, nil); err == nil {
		t.Error("a surface laid out for import without an exporter")
	}
	if n := openNamed(t, "dmabuf-standin") - before; n != 0 {
		t.Errorf("%d stand-ins still open", n)
	}
}

// serveOnce answers one subscription on sock with send's descriptors, then
// holds the connection; it records the request once it has closed its
// copies of them.
func serveOnce(t *testing.T, send func(SubscribeReq) []*os.File) (string, chan SubscribeReq) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "frames.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	reqs := make(chan SubscribeReq, 1)
	go func() {
		nc, err := ln.Accept()
		if err != nil {
			return
		}
		defer nc.Close()
		var req SubscribeReq
		line, _ := bufio.NewReader(nc).ReadBytes('\n')
		_ = json.Unmarshal(line, &req)
		fs := send(req)
		var fds []int
		for _, f := range fs {
			fds = append(fds, int(f.Fd()))
		}
		_, _, _ = nc.(*net.UnixConn).WriteMsgUnix([]byte("surface"), unix.UnixRights(fds...), nil)
		for _, f := range fs {
			f.Close()
		}
		reqs <- req
		_, _ = io.Copy(io.Discard, nc)
	}()
	return sock, reqs
}

// A subscription asking for dmabufs keeps the surface laid out for import
// and its two slots' dmabufs, or the RGB surface where the media service
// made none; one not asking takes only the RGB surface.
func TestSubscribeDmabufSurface(t *testing.T) {
	var e standIn
	sock, reqs := serveOnce(t, func(req SubscribeReq) []*os.File {
		s, err := NewDmabufSurface(req.W, req.H, e.export)
		if err != nil {
			return nil
		}
		s.Publish(testFrame(req.W, req.H, 1))
		fs := []*os.File{s.File()}
		_ = unix.Munmap(s.mem)
		return append(fs, s.Dmabufs()...)
	})
	sub, err := SubscribeSurface(sock, "play1", 6, 4, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if req := <-reqs; !req.Dmabuf || req.T != "surface" || req.W != 6 || req.H != 4 {
		t.Errorf("asked %+v", req)
	}
	if !sub.Dmabuf || sub.Stride != 256 || len(sub.Bufs) != 2 {
		t.Fatalf("kept stride %d, %d dmabufs", sub.Stride, len(sub.Bufs))
	}
	r, err := OpenSurface(sub.File)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Munmap(r.mem)
	if f := r.Latest(); f == nil || string(f.Pix) != string(testFrame(6, 4, 1).Pix) {
		t.Errorf("the frame through the subscription: %+v", f)
	}

	sock, reqs = serveOnce(t, func(req SubscribeReq) []*os.File {
		s, _ := NewSurface(req.W, req.H)
		_ = unix.Munmap(s.mem)
		return []*os.File{s.File()}
	})
	rgb, err := SubscribeSurface(sock, "play1", 6, 4, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rgb.Close()
	<-reqs
	if !rgb.Dmabuf || rgb.Stride != 0 || len(rgb.Bufs) != 0 {
		t.Errorf("the RGB fallback kept as stride %d, %d dmabufs", rgb.Stride, len(rgb.Bufs))
	}

	sock, reqs = serveOnce(t, func(SubscribeReq) []*os.File { return nil })
	if s, err := SubscribeSurface(sock, "play1", 6, 4, false, nil); err == nil {
		s.Close()
	}
	if req := <-reqs; req.Dmabuf {
		t.Error("asked for dmabufs without wanting them")
	}
	if b, _ := json.Marshal(SubscribeReq{T: "surface", Stream: "cam", W: 4, H: 2}); strings.Contains(string(b), "dmabuf") {
		t.Errorf("an RGB subscription says %s (an older media service reads it as before)", b)
	}
}

// What the subscription refuses, it refuses whole, closing every
// descriptor: a surface laid out for import not asked for (the renderer
// would not read it), one with a single dmabuf or a dmabuf shorter than
// its slot, and dmabufs beside an RGB surface.
func TestSubscribeDmabufSurfaceRefuses(t *testing.T) {
	var e standIn
	x := func(req SubscribeReq) *Surface {
		s, err := NewDmabufSurface(req.W, req.H, e.export)
		if err != nil {
			t.Error(err)
			return nil
		}
		_ = unix.Munmap(s.mem)
		return s
	}
	short := func() *os.File {
		f, _ := (&standIn{}).export(nil, 0, 64)
		return f
	}
	for name, c := range map[string]struct {
		dmabuf bool
		send   func(SubscribeReq) []*os.File
	}{
		"not asked": {false, func(req SubscribeReq) []*os.File { s := x(req); return append([]*os.File{s.File()}, s.Dmabufs()...) }},
		"one dmabuf": {true, func(req SubscribeReq) []*os.File {
			s := x(req)
			s.bufs[1].Close()
			return []*os.File{s.File(), s.bufs[0]}
		}},
		"short dmabuf": {true, func(req SubscribeReq) []*os.File {
			s := x(req)
			s.bufs[1].Close()
			return []*os.File{s.File(), s.bufs[0], short()}
		}},
		"beside RGB": {true, func(req SubscribeReq) []*os.File {
			rgb, _ := NewSurface(req.W, req.H)
			_ = unix.Munmap(rgb.mem)
			return []*os.File{rgb.File(), short(), short()}
		}},
	} {
		sent := map[[2]uint64]bool{}
		sock, reqs := serveOnce(t, func(req SubscribeReq) []*os.File {
			fs := c.send(req)
			for _, f := range fs {
				sent[fileKey(f)] = true
			}
			return fs
		})
		if s, err := SubscribeSurface(sock, "play1", 6, 4, c.dmabuf, nil); err == nil {
			s.Close()
			t.Errorf("%s: subscribed", name)
		}
		<-reqs
		if n := openInodes(t, sent); n != 0 {
			t.Errorf("%s: %d of the %d descriptors still open", name, n, len(sent))
		}
	}
}

// fileKey names an open file by its device and inode.
func fileKey(f *os.File) [2]uint64 {
	var st unix.Stat_t
	if unix.Fstat(int(f.Fd()), &st) != nil {
		return [2]uint64{}
	}
	return [2]uint64{st.Dev, st.Ino}
}

// openInodes counts this process's descriptors on the files of keys
// (other tests' files open and close meanwhile).
func openInodes(t *testing.T, keys map[[2]uint64]bool) int {
	t.Helper()
	ents, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range ents {
		var st unix.Stat_t
		if unix.Stat("/proc/self/fd/"+e.Name(), &st) == nil && keys[[2]uint64{st.Dev, st.Ino}] {
			n++
		}
	}
	return n
}

// Through the kernel's udmabuf (CONFIG_UDMABUF, /dev/udmabuf open to the
// test; skipped without): each slot's dmabuf is a dmabuf of the slot's
// pages, holding what Publish wrote there, which syncs, and the
// subscription takes it.
func TestUdmabuf(t *testing.T) {
	dev, err := os.OpenFile(UdmabufPath, os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no udmabuf here: %v", err)
	}
	dev.Close()
	if err := ProbeDmabufs(Udmabuf); err != nil {
		t.Fatalf("probe: %v", err)
	}
	s, err := NewDmabufSurface(33, 7, Udmabuf)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for seq := uint32(1); seq <= 2; seq++ {
		s.Publish(testFrame(33, 7, seq))
	}
	if err := s.SyncErr(); err != nil {
		t.Fatalf("sync: %v", err)
	}
	slot := s.off[1] - s.off[0]
	for i, b := range s.bufs {
		var st unix.Statfs_t
		if err := unix.Fstatfs(int(b.Fd()), &st); err != nil || st.Type != unix.DMA_BUF_MAGIC {
			t.Errorf("slot %d: not a dmabuf (%x, %v)", i, st.Type, err)
		}
		if n, err := b.Seek(0, io.SeekEnd); err != nil || n != int64(slot) {
			t.Errorf("slot %d: a dmabuf of %d bytes (%v), want %d", i, n, err, slot)
		}
		m, err := unix.Mmap(int(b.Fd()), 0, slot, unix.PROT_READ, unix.MAP_SHARED)
		if err != nil {
			t.Fatalf("slot %d: mapping its dmabuf: %v", i, err)
		}
		n := s.stride * s.H
		if string(m[:n]) != string(s.mem[s.off[i]:s.off[i]+n]) || m[0] == 0 {
			t.Errorf("slot %d: its dmabuf does not hold the slot's pixels", i)
		}
		_ = unix.Munmap(m)
	}

	sock, _ := serveOnce(t, func(req SubscribeReq) []*os.File {
		x, err := NewDmabufSurface(req.W, req.H, Udmabuf)
		if err != nil {
			t.Error(err)
			return nil
		}
		_ = unix.Munmap(x.mem)
		return append([]*os.File{x.File()}, x.Dmabufs()...)
	})
	sub, err := SubscribeSurface(sock, "play1", 33, 7, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if len(sub.Bufs) != 2 || sub.Stride != 256 {
		t.Errorf("subscribed with %d dmabufs, stride %d", len(sub.Bufs), sub.Stride)
	}
}

// The media service's CPU a frame: the RGB surface's copy against the
// rows of XBGR8888 (the syncs not counted: a stand-in's fail at once).
func BenchmarkPublish(b *testing.B) {
	for _, size := range [][2]int{{480, 640}, {1080, 1920}} {
		w, h := size[0], size[1]
		f := testFrame(w, h, 1)
		rgb, err := NewSurface(w, h)
		if err != nil {
			b.Fatal(err)
		}
		var e standIn
		x, err := NewDmabufSurface(w, h, e.export)
		if err != nil {
			b.Fatal(err)
		}
		for _, c := range []struct {
			name string
			s    *Surface
		}{{"rgb", rgb}, {"xbgr", x}} {
			b.Run(fmt.Sprintf("%s-%dx%d", c.name, w, h), func(b *testing.B) {
				b.SetBytes(int64(len(f.Pix)))
				for range b.N {
					c.s.Publish(f)
				}
			})
		}
		rgb.Close()
		x.Close()
	}
}

// A header laid out for import is a surface only with its slots after the
// header, apart and inside the file, rows of at least 4 bytes a pixel and
// the format said: OpenSurface (the Shell, mediad reading phone-camerad's)
// and the renderer map it by what it says.
func TestDmabufSurfaceHeaderRefused(t *testing.T) {
	good := func() []byte {
		head := make([]byte, surfaceXHeader)
		copy(head, SurfaceXMagic)
		for i, v := range []uint32{4, 2, 0, 0, 0, 256, 4096, 8192, FourccXBGR8888} {
			binary.LittleEndian.PutUint32(head[8+4*i:], v)
		}
		return head
	}
	const size = 12288
	if l, err := layoutOf(good(), size); err != nil || l.stride != 256 || l.off != [2]int{4096, 8192} {
		t.Fatalf("the good header: %+v %v", l, err)
	}
	for name, c := range map[string]struct {
		at   int
		v    uint32
		size int64
	}{
		"slot 0 in the header":    {32, 40, size},
		"slots overlapping":       {36, 4096 + 256, size},
		"slot 1 past the end":     {36, 12288 - 256, size},
		"a short file":            {0, 0, 8192 + 511},
		"rows of 3 bytes":         {28, 12, size},
		"rows not of whole words": {28, 258, size},
		"a huge stride":           {28, 1 << 31, size},
		"another format":          {40, 0x34325258, size},
		"too wide":                {8, surfaceSide + 1, size},
	} {
		head := good()
		if c.at != 0 {
			binary.LittleEndian.PutUint32(head[c.at:], c.v)
		}
		if l, err := layoutOf(head, c.size); err == nil {
			t.Errorf("%s: taken as %+v", name, l)
		}
	}
	if _, err := layoutOf(good()[:40], size); err == nil {
		t.Error("a header cut short")
	}
}

// A web page's buffer (23-renderer-protocol.md §4.4) holds its frame only
// with the frame's rows inside its bytes, whatever numbers phone-webview
// gives: none wraps past a check into a read outside the mapping.
func TestBufferFits(t *testing.T) {
	if err := BufferFits(4, 2, 64, 128, 128+64+16); err != nil {
		t.Fatalf("a frame ending at the buffer's end: %v", err)
	}
	for name, c := range map[string][5]int64{
		"a row past the end":    {4, 2, 64, 128, 128 + 64 + 15},
		"rows of 3 bytes":       {4, 2, 12, 0, 4096},
		"no width":              {0, 2, 64, 0, 4096},
		"no height":             {4, 0, 64, 0, 4096},
		"too wide":              {surfaceSide + 1, 1, 4 * (surfaceSide + 1), 0, 1 << 40},
		"a stride wrapping":     {4, 5, 1 << 62, 0, 4096},
		"an offset wrapping":    {4, 2, 64, 1<<63 - 8, 1<<63 - 1},
		"an offset past it":     {4, 2, 64, 8192, 4096},
		"a negative offset":     {4, 2, 64, -64, 4096},
		"a stride beyond a row": {4, 2, 4*surfaceSide + xStrideAlign + 4, 0, 1 << 40},
	} {
		if err := BufferFits(int(c[0]), int(c[1]), int(c[2]), int(c[3]), c[4]); err == nil {
			t.Errorf("%s: fits", name)
		}
	}
}

// CheckBuffer takes the kernel's DMA-BUF of the size said, nothing else,
// and ReadBuffer reads what was written to it between
// DMA_BUF_IOCTL_SYNC's start and end.
func TestCheckAndReadBuffer(t *testing.T) {
	page := os.Getpagesize()
	f, mem, err := sealedMemfd(page)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	defer unix.Munmap(mem)
	if err := CheckBuffer(f, 4, 2, 64, 0, int64(page)); err == nil {
		t.Error("a memfd taken for a DMA-BUF")
	}
	b, err := Udmabuf(f, 0, page)
	if err != nil {
		t.Skipf("no dmabuf of the kernel's (%v)", err)
	}
	defer b.Close()
	if err := CheckBuffer(b, 4, 2, 64, 0, int64(page)); err != nil {
		t.Fatalf("the kernel's DMA-BUF: %v", err)
	}
	if err := CheckBuffer(b, 4, 2, 64, 0, int64(2*page)); err == nil {
		t.Error("a DMA-BUF said to be bigger than it is taken")
	}
	copy(mem[64:], "frame")
	var got string
	if err := ReadBuffer(b, int64(page), func(m []byte) { got = string(m[64:69]) }); err != nil || got != "frame" {
		t.Errorf("read %q (%v)", got, err)
	}
}
