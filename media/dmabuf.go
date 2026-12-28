package media

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Video frames as dmabufs (23-renderer-protocol.md §4.3): a surface laid
// out for a GPU to take its slots as they are, each slot a dmabuf of the
// same memfd (the kernel's udmabuf), so a renderer that declares "dmabuf"
// can import the frame where the media service wrote it.
//
//	header (44 bytes, little endian): "PHSURF2\x00", width, height,
//	latest slot (0 or 1), the two slots' frame numbers (as PHSURF1's),
//	then the rows' stride in bytes, the two slots' offsets and the pixel
//	format (DRM_FORMAT_XBGR8888)
//	slot 0, slot 1: each on pages of its own, height rows of stride
//	bytes, 4 bytes a pixel: R, G, B and one unused (0xff)
//
// The writer brackets its writes to a slot with DMA_BUF_IOCTL_SYNC on the
// slot's dmabuf: the start waits for the GPU's reads of the frame it
// overwrites, the end makes what it wrote the device's to read.
const (
	SurfaceXMagic  = "PHSURF2\x00"
	surfaceXHeader = 44
	// FourccXBGR8888 is DRM_FORMAT_XBGR8888; SurfaceXFormat its letters,
	// as the side channel names the format.
	FourccXBGR8888 = 'X' | 'B'<<8 | '2'<<16 | '4'<<24
	SurfaceXFormat = "XB24"
	// xStrideAlign: GPUs import linear rows of a multiple of their
	// alignment (Adreno 64 bytes, AMD 256).
	xStrideAlign = 256
)

// linux/udmabuf.h and linux/dma-buf.h.
const (
	udmabufCreate       = 0x40187542 // _IOW('u', 0x42, struct udmabuf_create)
	udmabufFlagsCloexec = 0x01
	dmaBufIoctlSync     = 0x40086200 // _IOW('b', 0, struct dma_buf_sync)
	dmaBufSyncWrite     = 2
	dmaBufSyncStart     = 0
	dmaBufSyncEnd       = 4
)

// A DmabufExporter makes size bytes of a memfd from off a dmabuf.
type DmabufExporter func(memfd *os.File, off, size int) (*os.File, error)

// UdmabufPath is the kernel's udmabuf device (CONFIG_UDMABUF).
var UdmabufPath = "/dev/udmabuf"

// Udmabuf makes the dmabuf through UdmabufPath: the memfd's size sealed
// against shrinking and not against writing, off and size whole pages.
func Udmabuf(memfd *os.File, off, size int) (*os.File, error) {
	dev, err := os.OpenFile(UdmabufPath, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer dev.Close()
	req := struct {
		memfd, flags uint32
		offset, size uint64
	}{uint32(memfd.Fd()), udmabufFlagsCloexec, uint64(off), uint64(size)}
	fd, _, errno := unix.Syscall(unix.SYS_IOCTL, dev.Fd(), udmabufCreate, uintptr(unsafe.Pointer(&req)))
	if errno != 0 {
		return nil, fmt.Errorf("UDMABUF_CREATE: %w", errno)
	}
	return os.NewFile(fd, "dmabuf"), nil
}

var dmaSync = syncDmabuf

// syncDmabuf is DMA_BUF_IOCTL_SYNC, again while a wait for the device is
// interrupted.
func syncDmabuf(buf *os.File, flags uint64) error {
	for {
		_, _, errno := unix.Syscall(unix.SYS_IOCTL, buf.Fd(), dmaBufIoctlSync, uintptr(unsafe.Pointer(&flags)))
		switch errno {
		case 0:
			return nil
		case unix.EINTR, unix.EAGAIN:
			continue
		}
		return fmt.Errorf("DMA_BUF_IOCTL_SYNC: %w", errno)
	}
}

// ProbeDmabufs says why export makes no dmabuf a writer can sync (nil:
// it makes them), on a page of its own.
func ProbeDmabufs(export DmabufExporter) error {
	page := os.Getpagesize()
	f, mem, err := sealedMemfd(page)
	if err != nil {
		return err
	}
	defer f.Close()
	defer unix.Munmap(mem)
	b, err := export(f, 0, page)
	if err != nil {
		return err
	}
	defer b.Close()
	if err := dmaSync(b, dmaBufSyncStart|dmaBufSyncWrite); err != nil {
		return err
	}
	return dmaSync(b, dmaBufSyncEnd|dmaBufSyncWrite)
}

// NewDmabufSurface makes a w×h surface laid out for import (the writer's
// side), its slots made dmabufs by export.
func NewDmabufSurface(w, h int, export DmabufExporter) (*Surface, error) {
	if err := surfaceFits(w, h); err != nil {
		return nil, err
	}
	if export == nil {
		return nil, errors.New("no dmabufs")
	}
	page := os.Getpagesize()
	align := func(n, to int) int { return (n + to - 1) / to * to }
	stride := align(4*w, xStrideAlign)
	slot := align(stride*h, page)
	off := [2]int{align(surfaceXHeader, page), align(surfaceXHeader, page) + slot}
	f, mem, err := sealedMemfd(off[1] + slot)
	if err != nil {
		return nil, err
	}
	copy(mem, SurfaceXMagic)
	for i, v := range []int{w, h, 0, 0, 0, stride, off[0], off[1], FourccXBGR8888} {
		binary.LittleEndian.PutUint32(mem[8+4*i:], uint32(v))
	}
	s := &Surface{W: w, H: h, file: f, mem: mem, stride: stride, off: off}
	for i := range s.bufs {
		if s.bufs[i], err = export(f, off[i], slot); err != nil {
			s.Close()
			return nil, err
		}
	}
	return s, nil
}

// Dmabufs are the surface's slots as dmabufs, none for one not exported.
func (s *Surface) Dmabufs() []*os.File {
	var out []*os.File
	for _, b := range s.bufs {
		if b != nil {
			out = append(out, b)
		}
	}
	return out
}

// SyncErr is the first DMA_BUF_IOCTL_SYNC of Publish's that failed.
func (s *Surface) SyncErr() error { return s.syncErr }

func (s *Surface) sync(slot uint32, flags uint64) {
	if b := s.bufs[slot]; b != nil {
		if err := dmaSync(b, flags|dmaBufSyncWrite); err != nil && s.syncErr == nil {
			s.syncErr = err
		}
	}
}

// BufferFormat names a web page's buffers on the side channel
// (23-renderer-protocol.md §4.4): DRM_FORMAT_XRGB8888, a pixel's bytes B,
// G, R and one unused.
const BufferFormat = "XR24"

const dmaBufSyncRead = 1

// CheckBuffer says why buf is not a DMA-BUF of size bytes (the kernel's)
// holding a frame of w×h at offset, rows stride bytes apart, 4 bytes a
// pixel; nil when it is.
func CheckBuffer(buf *os.File, w, h, stride, offset int, size int64) error {
	if err := BufferFits(w, h, stride, offset, size); err != nil {
		return err
	}
	var st unix.Statfs_t
	if err := unix.Fstatfs(int(buf.Fd()), &st); err != nil {
		return err
	}
	if st.Type != unix.DMA_BUF_MAGIC {
		return errors.New("not a DMA-BUF")
	}
	end, err := unix.Seek(int(buf.Fd()), 0, io.SeekEnd)
	if err != nil {
		return err
	}
	if end != size {
		return fmt.Errorf("a DMA-BUF of %d bytes, said to be %d", end, size)
	}
	return nil
}

// BufferFits says why a w×h frame at offset, rows stride bytes apart, 4
// bytes a pixel, is not within size bytes; nil when it is.
func BufferFits(w, h, stride, offset int, size int64) error {
	if w <= 0 || h <= 0 || w > surfaceSide || h > surfaceSide || stride < 4*w || stride > 4*surfaceSide+xStrideAlign ||
		offset < 0 || int64(offset) > size || int64(stride)*int64(h-1)+4*int64(w) > size-int64(offset) {
		return fmt.Errorf("%dx%d at %d, rows %d bytes apart, not within %d bytes", w, h, offset, stride, size)
	}
	return nil
}

// ReadBuffer has read take size bytes of buf mapped, between
// DMA_BUF_IOCTL_SYNC's start and end for reading: the start waits for the
// device's writes, which the CPU then sees.
func ReadBuffer(buf *os.File, size int64, read func([]byte)) error {
	mem, err := unix.Mmap(int(buf.Fd()), 0, int(size), unix.PROT_READ, unix.MAP_SHARED)
	if err != nil {
		return err
	}
	defer unix.Munmap(mem)
	if err := dmaSync(buf, dmaBufSyncStart|dmaBufSyncRead); err != nil {
		return err
	}
	read(mem)
	return dmaSync(buf, dmaBufSyncEnd|dmaBufSyncRead)
}

// putXBGR writes f's RGB as XBGR8888 rows of stride bytes into dst, four
// pixels (three words in, four out) at a time.
func putXBGR(dst []byte, stride int, f *Frame) {
	const x = 0xff << 24
	le := binary.LittleEndian
	for y := 0; y < f.H; y++ {
		src, row := f.Pix[3*f.W*y:3*f.W*(y+1)], dst[stride*y:stride*y+4*f.W]
		i := 0
		for ; i+4 <= f.W; i += 4 {
			s, d := src[3*i:][:12], row[4*i:][:16]
			a, b, c := le.Uint32(s), le.Uint32(s[4:]), le.Uint32(s[8:])
			le.PutUint32(d, a|x)
			le.PutUint32(d[4:], a>>24|b<<8|x)
			le.PutUint32(d[8:], b>>16|c<<16|x)
			le.PutUint32(d[12:], c>>8|x)
		}
		for ; i < f.W; i++ {
			le.PutUint32(row[4*i:], uint32(src[3*i])|uint32(src[3*i+1])<<8|uint32(src[3*i+2])<<16|x)
		}
	}
}
