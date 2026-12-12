package media

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestSurface(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "frames.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		nc, err := ln.Accept()
		if err != nil {
			return
		}
		defer nc.Close()
		var req SubscribeReq
		line, _ := bufio.NewReader(nc).ReadBytes('\n')
		_ = json.Unmarshal(line, &req)
		surf, err := NewSurface(req.W, req.H)
		if err != nil || ServeSurface(nc.(*net.UnixConn), surf) != nil {
			return
		}
		defer surf.Close()
		f := NewFrame(req.W, req.H)
		for seq := uint32(1); seq <= 3; seq++ {
			for i := range f.Pix {
				f.Pix[i] = byte(seq)
			}
			f.Seq = seq
			surf.Publish(f)
			if Notify(nc, seq) != nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		time.Sleep(time.Second)
	}()
	got := make(chan uint32, 8)
	sub, err := SubscribeSurface(sock, "cam", 32, 24, false, func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	view, err := OpenSurface(sub.File)
	if err != nil {
		t.Fatal(err)
	}
	if view.W != 32 || view.H != 24 {
		t.Fatalf("surface %dx%d", view.W, view.H)
	}
	go func() {
		for {
			if seq, n := sub.Seq(); n >= 3 {
				got <- seq
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	select {
	case seq := <-got:
		f := view.Latest()
		if seq != 3 || f == nil || f.Seq != 3 || f.Pix[0] != 3 || f.Pix[len(f.Pix)-1] != 3 {
			t.Fatalf("frame %d: %+v", seq, f)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no frames")
	}
}

// Seq and View read the newest frame in place; View says when the writer
// flipped twice while it read.
func TestSurfaceView(t *testing.T) {
	surf, err := NewSurface(4, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer surf.Close()
	view, err := OpenSurface(surf.File())
	if err != nil {
		t.Fatal(err)
	}
	if view.Seq() != 0 {
		t.Errorf("seq before the first frame: %d", view.Seq())
	}
	f := NewFrame(4, 2)
	for seq := uint32(1); seq <= 2; seq++ {
		for i := range f.Pix {
			f.Pix[i] = byte(10 * seq)
		}
		f.Seq = seq
		surf.Publish(f)
	}
	if view.Seq() != 2 {
		t.Errorf("seq %d, want 2", view.Seq())
	}
	var got Frame
	if !view.View(func(f *Frame) { got = Frame{W: f.W, H: f.H, Seq: f.Seq, Pix: append([]byte(nil), f.Pix...)} }) {
		t.Error("an undisturbed view was torn")
	}
	if got.W != 4 || got.H != 2 || got.Seq != 2 || len(got.Pix) != 24 || got.Pix[0] != 20 || got.Pix[23] != 20 {
		t.Errorf("view %+v", got)
	}
	torn := view.View(func(*Frame) {
		f.Seq = 3
		surf.Publish(f)
		f.Seq = 4
		surf.Publish(f)
	})
	if torn {
		t.Error("two flips during a view went unnoticed")
	}
}

// hostileSurface is a memfd another process made: size bytes, a header
// saying w×h, its size sealed or not.
func hostileSurface(t *testing.T, size int, w, h uint32, seal bool) *os.File {
	t.Helper()
	fd, err := unix.MemfdCreate("hostile-surface", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(fd), "hostile-surface")
	t.Cleanup(func() { f.Close() })
	head := make([]byte, surfaceHeader)
	copy(head, SurfaceMagic)
	binary.LittleEndian.PutUint32(head[8:], w)
	binary.LittleEndian.PutUint32(head[12:], h)
	if err := f.Truncate(int64(size)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(head, 0); err != nil {
		t.Fatal(err)
	}
	if seal {
		if _, err := unix.FcntlInt(f.Fd(), unix.F_ADD_SEALS, unix.F_SEAL_SHRINK|unix.F_SEAL_GROW); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// A header whose size overflows is not a surface: OpenSurface took one
// saying 2^32-1 × 2^32-1 in 4 KB, and Latest panicked making its frame.
func TestOpenSurfaceHugeHeader(t *testing.T) {
	for _, side := range [][2]uint32{{1<<32 - 1, 1<<32 - 1}, {1 << 31, 1 << 31}, {1<<32 - 1, 1}, {surfaceSide + 1, 1}} {
		s, err := OpenSurface(hostileSurface(t, 4096, side[0], side[1], true))
		if err == nil {
			s.Close()
			t.Errorf("a %dx%d header in 4 KB opened", side[0], side[1])
		}
	}
	if _, err := NewSurface(surfaceSide+1, 1); err == nil {
		t.Errorf("a surface %d wide made", surfaceSide+1)
	}
}

// SealedSurface takes a surface of the size asked whose size is sealed,
// as NewSurface and phone-webview make them, and nothing else.
func TestSealedSurface(t *testing.T) {
	good, err := NewSurface(4, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer good.Close()
	if err := SealedSurface(good.File(), 4, 2); err != nil {
		t.Errorf("NewSurface's: %v", err)
	}
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	for name, c := range map[string]struct {
		f    *os.File
		w, h int
	}{
		"unsealed":        {hostileSurface(t, surfaceSize(4, 2), 4, 2, false), 4, 2},
		"other size":      {good.File(), 2, 4},
		"header says 1x1": {hostileSurface(t, surfaceSize(4, 2), 1, 1, true), 4, 2},
		"short":           {hostileSurface(t, surfaceSize(4, 2)-1, 4, 2, true), 4, 2},
		"huge":            {hostileSurface(t, 4096, 1<<32-1, 1<<32-1, true), 1<<32 - 1, 1<<32 - 1},
		"not a memfd":     {null, 4, 2},
	} {
		if err := SealedSurface(c.f, c.w, c.h); err == nil {
			t.Errorf("%s: taken as a sealed %dx%d surface", name, c.w, c.h)
		}
	}
}

// openHostile counts this process's descriptors on hostileSurface's memfds.
func openHostile(t *testing.T) int {
	t.Helper()
	ents, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range ents {
		if l, err := os.Readlink("/proc/self/fd/" + e.Name()); err == nil && strings.HasPrefix(l, "/memfd:hostile-surface ") {
			n++
		}
	}
	return n
}

// A subscription keeps only a sealed surface of the size asked and closes
// every descriptor it does not keep: the old one kept an unsealed surface,
// which the Shell and the renderer map, and closed neither of two.
func TestSubscribeSurfaceRefuses(t *testing.T) {
	sealed := func() *os.File { return hostileSurface(t, surfaceSize(4, 2), 4, 2, true) }
	for name, files := range map[string]func() []*os.File{
		"unsealed":   func() []*os.File { return []*os.File{hostileSurface(t, surfaceSize(4, 2), 4, 2, false)} },
		"other size": func() []*os.File { return []*os.File{hostileSurface(t, surfaceSize(4, 2), 2, 4, true)} },
		"two":        func() []*os.File { return []*os.File{sealed(), sealed()} },
	} {
		before := openHostile(t)
		fs := files()
		sock := filepath.Join(t.TempDir(), "frames.sock")
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		served := make(chan struct{})
		go func() {
			defer close(served)
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			defer nc.Close()
			_, _ = bufio.NewReader(nc).ReadBytes('\n')
			var fds []int
			for _, f := range fs {
				fds = append(fds, int(f.Fd()))
			}
			_, _, _ = nc.(*net.UnixConn).WriteMsgUnix([]byte("surface"), unix.UnixRights(fds...), nil)
			for _, f := range fs {
				f.Close()
			}
			_, _ = io.Copy(io.Discard, nc)
		}()
		sub, err := SubscribeSurface(sock, "cam", 4, 2, false, nil)
		if err == nil {
			sub.Close()
			t.Errorf("%s: subscribed", name)
		}
		<-served
		ln.Close()
		if n := openHostile(t) - before; n != 0 {
			t.Errorf("%s: %d of its descriptors still open", name, n)
		}
	}
}
