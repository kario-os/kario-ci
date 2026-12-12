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
	"sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/unix"
)

// A Surface is a stream's frames in shared memory (a memfd), so pixels go
// from the media service to the renderer without passing through the
// shell, which forwards the fd once and then only a sequence number per
// frame. Two slots: the writer fills the one not shown, then flips.
//
//	header (32 bytes, little endian): "PHSURF1\x00", width, height,
//	latest slot (0 or 1), the two slots' frame numbers
//	slot 0, slot 1: width × height × 3 bytes of RGB
//
// A reader takes the latest slot and checks its frame number did not change
// while it copied (the writer would have to flip twice in that time).
//
// A surface laid out for import (PHSURF2, dmabuf.go) has the same header
// words and slots of 4 bytes a pixel instead.
const (
	SurfaceMagic  = "PHSURF1\x00"
	surfaceHeader = 32
	// surfaceSide bounds a side a reader takes from the header (the
	// writer's, which may be another's to write any time), so the size
	// it computes cannot overflow.
	surfaceSide = 1 << 15
)

type Surface struct {
	W, H int
	file *os.File
	mem  []byte
	// stride: the rows' bytes of a surface laid out for import (0: RGB
	// rows of 3 × W); off: its slots' offsets; bufs: its slots as
	// dmabufs, none where it was not exported; syncErr: the first
	// DMA_BUF_IOCTL_SYNC that failed.
	stride  int
	off     [2]int
	bufs    [2]*os.File
	syncErr error
}

func surfaceSize(w, h int) int { return surfaceHeader + 2*w*h*3 }

// NewSurface makes a w×h surface (the writer's side).
func NewSurface(w, h int) (*Surface, error) {
	if err := surfaceFits(w, h); err != nil {
		return nil, err
	}
	f, mem, err := sealedMemfd(surfaceSize(w, h))
	if err != nil {
		return nil, err
	}
	copy(mem, SurfaceMagic)
	binary.LittleEndian.PutUint32(mem[8:], uint32(w))
	binary.LittleEndian.PutUint32(mem[12:], uint32(h))
	return &Surface{W: w, H: h, file: f, mem: mem, off: [2]int{surfaceHeader, surfaceHeader + w*h*3}}, nil
}

func surfaceFits(w, h int) error {
	if w <= 0 || h <= 0 || w > surfaceSide || h > surfaceSide || w*h > 1920*1080 {
		return fmt.Errorf("bad surface size %dx%d", w, h)
	}
	return nil
}

// sealedMemfd is a memfd of size bytes, mapped for writing, its size
// sealed.
func sealedMemfd(size int) (*os.File, []byte, error) {
	fd, err := unix.MemfdCreate("phone-surface", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return nil, nil, err
	}
	f := os.NewFile(uintptr(fd), "phone-surface")
	if err := f.Truncate(int64(size)); err != nil {
		f.Close()
		return nil, nil, err
	}
	// The size is fixed from now on, so a reader's mapping stays valid.
	_, _ = unix.FcntlInt(f.Fd(), unix.F_ADD_SEALS, unix.F_SEAL_SHRINK|unix.F_SEAL_GROW|unix.F_SEAL_SEAL)
	mem, err := unix.Mmap(int(f.Fd()), 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, mem, nil
}

// File is the memfd to hand to readers.
func (s *Surface) File() *os.File { return s.file }

func (s *Surface) word(at int) *uint32 { return (*uint32)(unsafe.Pointer(&s.mem[at])) }

// Publish writes a frame into the slot not shown and makes it the latest.
func (s *Surface) Publish(f *Frame) {
	if f.W != s.W || f.H != s.H {
		return
	}
	next := 1 - atomic.LoadUint32(s.word(16))
	if s.stride == 0 {
		copy(s.mem[s.off[next]:], f.Pix)
	} else {
		s.sync(next, dmaBufSyncStart)
		putXBGR(s.mem[s.off[next]:], s.stride, f)
		s.sync(next, dmaBufSyncEnd)
	}
	atomic.StoreUint32(s.word(20+4*int(next)), f.Seq)
	atomic.StoreUint32(s.word(16), next)
}

func (s *Surface) Close() {
	_ = unix.Munmap(s.mem)
	_ = s.file.Close()
	for _, b := range s.bufs {
		if b != nil {
			b.Close()
		}
	}
}

// OpenSurface maps a surface someone handed over (the reader's side).
func OpenSurface(f *os.File) (*Surface, error) {
	st, err := f.Stat()
	if err != nil || st.Size() < surfaceHeader {
		return nil, errors.New("not a surface")
	}
	mem, err := unix.Mmap(int(f.Fd()), 0, int(st.Size()), unix.PROT_READ, unix.MAP_SHARED)
	if err != nil {
		return nil, err
	}
	l, err := layoutOf(mem, st.Size())
	if err != nil {
		_ = unix.Munmap(mem)
		return nil, errors.New("not a surface")
	}
	return &Surface{W: l.w, H: l.h, file: f, mem: mem, stride: l.stride, off: l.off}, nil
}

// layout is what a surface's header says: its size, and for one laid out
// for import its rows' bytes; where its slots are.
type layout struct {
	w, h   int
	stride int
	off    [2]int
}

// layoutOf reads a surface's header (head: at least its first bytes) and
// checks it describes a surface in size bytes.
func layoutOf(head []byte, size int64) (layout, error) {
	bad := errors.New("not a surface")
	if len(head) < 16 {
		return layout{}, bad
	}
	w, h := int64(binary.LittleEndian.Uint32(head[8:])), int64(binary.LittleEndian.Uint32(head[12:]))
	if w > surfaceSide || h > surfaceSide {
		return layout{}, bad
	}
	switch string(head[:8]) {
	case SurfaceMagic:
		if int64(surfaceHeader)+2*w*h*3 > size {
			return layout{}, bad
		}
		return layout{w: int(w), h: int(h), off: [2]int{surfaceHeader, surfaceHeader + int(w*h*3)}}, nil
	case SurfaceXMagic:
		if len(head) < surfaceXHeader {
			return layout{}, bad
		}
		word := func(at int) int64 { return int64(binary.LittleEndian.Uint32(head[at:])) }
		stride, off0, off1 := word(28), word(32), word(36)
		// The slots after the header, apart, inside the file.
		if word(40) != FourccXBGR8888 || stride < 4*w || stride%4 != 0 || stride > 4*surfaceSide+xStrideAlign ||
			off0 < surfaceXHeader || off1 < off0+stride*h || off1+stride*h > size {
			return layout{}, bad
		}
		return layout{w: int(w), h: int(h), stride: int(stride), off: [2]int{int(off0), int(off1)}}, nil
	}
	return layout{}, bad
}

// SealedSurface checks that f, which another process made, is a w×h
// surface whose size is sealed: a mapping of it stays valid whatever its
// maker does (one it could shrink would crash the reader).
func SealedSurface(f *os.File, w, h int) error {
	l, err := sealedLayout(f, w, h)
	if err == nil && l.stride != 0 {
		err = fmt.Errorf("not a %dx%d surface", w, h)
	}
	return err
}

// sealedLayout is SealedSurface for either layout.
func sealedLayout(f *os.File, w, h int) (layout, error) {
	if w <= 0 || h <= 0 || w > surfaceSide || h > surfaceSide {
		return layout{}, fmt.Errorf("bad surface size %dx%d", w, h)
	}
	seals, err := unix.FcntlInt(f.Fd(), unix.F_GET_SEALS, 0)
	if err != nil || seals&unix.F_SEAL_SHRINK == 0 {
		return layout{}, errors.New("the surface can shrink")
	}
	var head [surfaceXHeader]byte
	n, _ := f.ReadAt(head[:], 0)
	st, err := f.Stat()
	if err != nil {
		return layout{}, fmt.Errorf("not a %dx%d surface", w, h)
	}
	l, err := layoutOf(head[:n], st.Size())
	if err != nil || l.w != w || l.h != h {
		return layout{}, fmt.Errorf("not a %dx%d surface", w, h)
	}
	return l, nil
}

// Seq is the newest frame's number, 0 before the first.
func (s *Surface) Seq() uint32 {
	return atomic.LoadUint32(s.word(20 + 4*int(atomic.LoadUint32(s.word(16))&1)))
}

// View calls fn with the newest frame in place: its pixels are the shared
// memory's, for fn to read and not keep (a copy for a surface laid out for
// import). It reports whether the frame stayed whole meanwhile (the writer
// would have to flip twice).
func (s *Surface) View(fn func(f *Frame)) bool {
	slot := atomic.LoadUint32(s.word(16)) & 1
	seq := atomic.LoadUint32(s.word(20 + 4*int(slot)))
	if s.stride == 0 {
		n := s.W * s.H * 3
		at := s.off[slot]
		fn(&Frame{W: s.W, H: s.H, Seq: seq, Pix: s.mem[at : at+n : at+n]})
	} else {
		f := NewFrame(s.W, s.H)
		f.Seq = seq
		s.rgb(int(slot), f.Pix)
		fn(f)
	}
	return atomic.LoadUint32(s.word(20+4*int(slot))) == seq
}

// Latest copies the newest complete frame out.
func (s *Surface) Latest() *Frame {
	for try := 0; try < 3; try++ {
		slot := atomic.LoadUint32(s.word(16)) & 1
		seq := atomic.LoadUint32(s.word(20 + 4*int(slot)))
		f := NewFrame(s.W, s.H)
		s.rgb(int(slot), f.Pix)
		if atomic.LoadUint32(s.word(20+4*int(slot))) == seq {
			f.Seq = seq
			return f
		}
	}
	return nil
}

// rgb copies a slot's pixels into pix as RGB.
func (s *Surface) rgb(slot int, pix []byte) {
	if s.stride == 0 {
		copy(pix, s.mem[s.off[slot]:])
		return
	}
	for y := 0; y < s.H; y++ {
		row, out := s.mem[s.off[slot]+y*s.stride:], pix[3*s.W*y:]
		for x := 0; x < s.W; x++ {
			out[3*x], out[3*x+1], out[3*x+2] = row[4*x], row[4*x+1], row[4*x+2]
		}
	}
}

// SurfaceSub is a subscription by surface: the fd once, then a frame
// number per frame (the pixels are in the shared memory).
type SurfaceSub struct {
	Stream string
	W, H   int
	File   *os.File
	// Dmabuf: asked for a surface laid out for import; Stride: its rows'
	// bytes when it is one (0: RGB, the media service made no dmabufs);
	// Bufs: its slots as dmabufs.
	Dmabuf bool
	Stride int
	Bufs   []*os.File
	conn   *net.UnixConn
	mu     sync.Mutex
	seq    uint32
	frames int
	closed bool
}

// SubscribeSurface subscribes to stream at w×h; with dmabuf, to a surface
// laid out for import and its slots as dmabufs, where the media service
// makes them (an RGB one where it does not).
func SubscribeSurface(sock, stream string, w, h int, dmabuf bool, onFrame func()) (*SurfaceSub, error) {
	nc, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(SubscribeReq{T: "surface", Stream: stream, W: w, H: h, Dmabuf: dmabuf})
	if _, err := nc.Write(append(b, '\n')); err != nil {
		nc.Close()
		return nil, err
	}
	buf, oob := make([]byte, 64), make([]byte, unix.CmsgSpace(4*3))
	n, oobn, _, _, err := nc.ReadMsgUnix(buf, oob)
	fds := receivedFds(oob[:oobn])
	if err != nil || n == 0 {
		closeFds(fds)
		nc.Close()
		return nil, fmt.Errorf("surface: %v", err)
	}
	if len(fds) == 0 {
		nc.Close()
		return nil, errors.New("surface: no fd from the media service")
	}
	s := &SurfaceSub{Stream: stream, W: w, H: h, Dmabuf: dmabuf, conn: nc}
	if err := s.take(fds); err != nil {
		nc.Close()
		return nil, fmt.Errorf("surface %s: %v", stream, err)
	}
	go func() {
		br := bufio.NewReader(nc)
		var b [4]byte
		for {
			if _, err := io.ReadFull(br, b[:]); err != nil {
				s.mu.Lock()
				s.closed = true
				s.mu.Unlock()
				return
			}
			s.mu.Lock()
			s.seq = binary.LittleEndian.Uint32(b[:])
			s.frames++
			s.mu.Unlock()
			if onFrame != nil {
				onFrame()
			}
		}
	}()
	return s, nil
}

// receivedFds are the descriptors a message carried, every one: those the
// receiver does not keep are its to close.
func receivedFds(oob []byte) []int {
	msgs, err := unix.ParseSocketControlMessage(oob)
	if err != nil {
		return nil
	}
	var fds []int
	for i := range msgs {
		if got, err := unix.ParseUnixRights(&msgs[i]); err == nil {
			fds = append(fds, got...)
		}
	}
	return fds
}

func closeFds(fds []int) {
	for _, fd := range fds {
		_ = unix.Close(fd)
	}
}

// take keeps the descriptors the media service sent, every one closed
// when it refuses them: the surface, which the renderer maps, then a
// surface laid out for import's slots as dmabufs, each holding a slot,
// which the renderer imports.
func (s *SurfaceSub) take(fds []int) error {
	files := make([]*os.File, len(fds))
	for i, fd := range fds {
		files[i] = os.NewFile(uintptr(fd), "surface:"+s.Stream)
	}
	refuse := func(err error) error {
		for _, f := range files {
			f.Close()
		}
		return err
	}
	l, err := sealedLayout(files[0], s.W, s.H)
	switch {
	case err != nil:
		return refuse(err)
	case l.stride != 0 && !s.Dmabuf:
		return refuse(errors.New("laid out for import, not asked for"))
	case len(files) == 1:
	case l.stride == 0 || len(files) != 1+len(l.off):
		return refuse(fmt.Errorf("%d descriptors", len(files)))
	}
	for _, b := range files[1:] {
		if n, err := b.Seek(0, io.SeekEnd); err != nil || n < int64(l.stride*l.h) {
			return refuse(fmt.Errorf("a dmabuf of %d bytes for a slot of %d", n, l.stride*l.h))
		}
	}
	s.File, s.Stride, s.Bufs = files[0], l.stride, files[1:]
	return nil
}

// Seq is the latest frame's number and how many frames came.
func (s *SurfaceSub) Seq() (uint32, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seq, s.frames
}

func (s *SurfaceSub) Ended() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *SurfaceSub) Close() {
	_ = s.conn.Close()
	_ = s.File.Close()
	for _, b := range s.Bufs {
		_ = b.Close()
	}
}

// ServeSurface is the media service's side: it sends the surface's fd (and
// its slots' dmabufs), then for each frame publishes it and sends its
// number.
func ServeSurface(nc *net.UnixConn, surf *Surface) error {
	fds := []int{int(surf.File().Fd())}
	for _, b := range surf.bufs {
		if b != nil {
			fds = append(fds, int(b.Fd()))
		}
	}
	_, _, err := nc.WriteMsgUnix([]byte("surface"), unix.UnixRights(fds...), nil)
	return err
}

// Notify tells the subscriber a frame is in the surface.
func Notify(w io.Writer, seq uint32) error {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], seq)
	_, err := w.Write(b[:])
	return err
}
