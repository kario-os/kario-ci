package mediad

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/media"
	"golang.org/x/sys/unix"
)

// dmabufStandIn exports a slot as a memfd of its size, where the kernel makes
// no dmabufs.
func dmabufStandIn(_ *os.File, _, size int) (*os.File, error) {
	fd, err := unix.MemfdCreate("dmabuf-standin", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "dmabuf-standin")
	return f, f.Truncate(int64(size))
}

// A surface mediad cannot hand over (a connection that carries no
// descriptors) is closed at once: it was left mapped, its memfd open.
func TestFramesSurfaceNotHandedOverIsClosed(t *testing.T) {
	// surfaces are the surfaces' memfds open (other tests' streams close
	// theirs meanwhile), by device and inode.
	surfaces := func() map[[2]uint64]bool {
		ents, _ := os.ReadDir("/proc/self/fd")
		open := map[[2]uint64]bool{}
		for _, e := range ents {
			var st unix.Stat_t
			l, err := os.Readlink("/proc/self/fd/" + e.Name())
			if err == nil && bytes.HasPrefix([]byte(l), []byte("/memfd:phone-surface ")) && unix.Stat("/proc/self/fd/"+e.Name(), &st) == nil {
				open[[2]uint64{st.Dev, st.Ino}] = true
			}
		}
		return open
	}
	s := scanServer(t, "")
	s.export = dmabufStandIn
	for _, dmabuf := range []string{"", `,"dmabuf":true`} {
		before := surfaces()
		server, client := net.Pipe()
		go func() {
			_, _ = client.Write([]byte(`{"t":"surface","stream":"v","w":8,"h":6` + dmabuf + "}\n"))
			client.Close()
		}()
		s.stream(server)
		n := 0
		for k := range surfaces() {
			if !before[k] {
				n++
			}
		}
		if n != 0 {
			t.Errorf("request %q: %d surfaces left open", dmabuf, n)
		}
	}
}

// A subscription to a surface gets one laid out for import with its two
// slots' dmabufs when it asks and the kernel makes them, and the frames
// of the stream in it; else the RGB surface, as before: when the kernel
// makes none (the probe at start found no udmabuf), and when it does not
// ask (a renderer without "dmabuf").
func TestFramesDmabuf(t *testing.T) {
	for _, c := range []struct {
		name          string
		export        media.DmabufExporter
		ask, imported bool
	}{
		{"asked", dmabufStandIn, true, true},
		{"no udmabuf", nil, true, false},
		{"not asked", dmabufStandIn, false, false},
	} {
		s := scanServer(t, "")
		s.export = c.export
		s.streams["v"] = func(_ float64, f *media.Frame) {
			for i := range f.Pix {
				f.Pix[i] = 0x40
			}
		}
		sock := filepath.Join(t.TempDir(), "frames.sock")
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		go func() {
			if nc, err := ln.Accept(); err == nil {
				s.stream(nc)
			}
		}()
		sub, err := media.SubscribeSurface(sock, "v", 8, 6, c.ask, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := sub.Stride != 0 && len(sub.Bufs) == 2; got != c.imported {
			t.Errorf("%s: stride %d, %d dmabufs", c.name, sub.Stride, len(sub.Bufs))
		}
		view, err := media.OpenSurface(sub.File)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		for end := time.Now().Add(5 * time.Second); view.Seq() == 0; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: no frame", c.name)
			}
		}
		if f := view.Latest(); f == nil || f.Pix[0] != 0x40 || f.Pix[len(f.Pix)-1] != 0x40 {
			t.Errorf("%s: the frame %+v", c.name, f)
		}
		sub.Close()
	}
}

// A subscription line that never ends is refused once it is longer than
// any request, rather than read on into memory.
func TestFramesRequestBounded(t *testing.T) {
	s := scanServer(t, "")
	server, client := net.Pipe()
	defer client.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.stream(server)
	}()
	go func() {
		chunk := bytes.Repeat([]byte("x"), 64<<10)
		for i := 0; i < 64; i++ {
			if _, err := client.Write(chunk); err != nil {
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("4 MB without a newline: the frames socket still reads")
	}
}
