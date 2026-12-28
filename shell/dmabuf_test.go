package shell

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/svc"
	"golang.org/x/sys/unix"
)

// dmabufStandIn exports a slot as a memfd of its size (dmabuf-standin),
// where the kernel makes no dmabufs.
func dmabufStandIn(_ *os.File, _, size int) (*os.File, error) {
	fd, err := unix.MemfdCreate("dmabuf-standin", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "dmabuf-standin")
	return f, f.Truncate(int64(size))
}

// dmabufFrames is mediad's frames socket in c's run directory: a surface
// subscription gets one laid out for import, its slots stand-ins, when it
// asks, else an RGB one, with a frame in it; stream "ends" ends after it
// once ends is closed. asked: each subscription's request.
func dmabufFrames(t *testing.T, c *Core, ends <-chan struct{}) chan media.SubscribeReq {
	t.Helper()
	ln, err := net.Listen("unix", filepath.Join(c.cfg.RunDir, svc.MediadFramesSock))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	asked := make(chan media.SubscribeReq, 16)
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer nc.Close()
				var req media.SubscribeReq
				line, _ := bufio.NewReader(nc).ReadBytes('\n')
				_ = json.Unmarshal(line, &req)
				asked <- req
				surf, err := media.NewSurface(req.W, req.H)
				if req.Dmabuf {
					surf, err = media.NewDmabufSurface(req.W, req.H, dmabufStandIn)
				}
				if err != nil {
					return
				}
				defer surf.Close()
				f := media.NewFrame(req.W, req.H)
				f.Seq = 1
				surf.Publish(f)
				if media.ServeSurface(nc.(*net.UnixConn), surf) != nil || media.Notify(nc, 1) != nil {
					return
				}
				if req.Stream == "ends" {
					<-ends
					return
				}
				_, _ = io.Copy(io.Discard, nc)
			}()
		}
	}()
	return asked
}

// sideMsg is what the renderer's end of the side channel got next: the
// message and the files of the descriptors it carried.
func sideMsg(t *testing.T, side *os.File) (map[string]any, []*os.File) {
	t.Helper()
	buf, oob := make([]byte, 512), make([]byte, unix.CmsgSpace(4*8))
	n, oobn, _, _, err := unix.Recvmsg(int(side.Fd()), buf, oob, unix.MSG_DONTWAIT)
	if err != nil {
		t.Fatalf("the side channel: %v", err)
	}
	var files []*os.File
	msgs, _ := unix.ParseSocketControlMessage(oob[:oobn])
	for i := range msgs {
		fds, _ := unix.ParseUnixRights(&msgs[i])
		for _, fd := range fds {
			files = append(files, os.NewFile(uintptr(fd), "received"))
		}
	}
	t.Cleanup(func() {
		for _, f := range files {
			f.Close()
		}
	})
	var m map[string]any
	if err := json.Unmarshal(buf[:n], &m); err != nil {
		t.Fatalf("the side channel's message %q: %v", buf[:n], err)
	}
	return m, files
}

func memfdName(f *os.File) string {
	l, _ := os.Readlink("/proc/self/fd/" + strconv.Itoa(int(f.Fd())))
	name, _, _ := strings.Cut(strings.TrimPrefix(l, "/memfd:"), " ")
	return name
}

// For a renderer that declares "dmabuf" the Shell subscribes to a video's
// surface laid out for import and hands the renderer its memory and both
// slots' dmabufs in one message saying the format and the rows' bytes.
// Started again without it, the renderer gets the RGB surface from a new
// subscription, the frames between naming neither, and the old one's
// descriptors are closed; it is never sent one laid out for import. A
// subscription that ended is closed when it is replaced (it was left
// open).
func TestVideoSurfaceDmabufs(t *testing.T) {
	c := loopCore(t, t.TempDir())
	ends := make(chan struct{})
	asked := dmabufFrames(t, c, ends)
	shell, renderer, err := sidePair()
	if err != nil {
		t.Fatal(err)
	}
	defer shell.Close()
	defer renderer.Close()
	g := &GUI{c: c, side: shell}
	const key = "play1@64x48"
	// image is the frame's picture of stream at 64×48, for a renderer
	// with features, once a frame shows it.
	image := func(stream string, features ...string) *FrameImage {
		t.Helper()
		for end := time.Now().Add(raceScale * 10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			var img *FrameImage
			_ = c.onLoop(func() error {
				g.info = RendererInfo{Features: features}
				c.renderer = &g.info
				c.wantGUI, c.frameSurfs = map[string]bool{}, map[string]bool{}
				img = c.frameStream(stream, 64, 48, false)
				c.reconcileSubs()
				return nil
			})
			if img != nil {
				return img
			}
			if time.Now().After(end) {
				t.Fatalf("%s for %v: no picture", stream, features)
			}
		}
	}
	send := func() {
		t.Helper()
		if err := c.onLoop(func() error { _, err := g.sendSurface(key); return err }); err != nil {
			t.Fatal(err)
		}
	}

	if img := image("play1", "shm", "dmabuf"); img.Surface != key || img.Seq != 1 {
		t.Fatalf("the picture %+v", img)
	}
	if req := <-asked; !req.Dmabuf || req.Stream != "play1" {
		t.Errorf("subscribed with %+v", req)
	}
	var old *media.SurfaceSub
	_ = c.onLoop(func() error { old = c.surfs[key]; return nil })
	send()
	m, files := sideMsg(t, renderer)
	if m["t"] != "surface" || m["id"] != key || m["w"] != 64.0 || m["h"] != 48.0 || m["format"] != "XB24" || m["stride"] != 256.0 {
		t.Errorf("the message %v", m)
	}
	if len(files) != 3 || memfdName(files[0]) != "phone-surface" || memfdName(files[1]) != "dmabuf-standin" || memfdName(files[2]) != "dmabuf-standin" {
		t.Fatalf("%d descriptors: want the surface, then its two slots' dmabufs", len(files))
	}
	head := make([]byte, 8)
	if _, err := files[0].ReadAt(head, 0); err != nil || string(head) != media.SurfaceXMagic {
		t.Errorf("the memory's header %q (%v)", head, err)
	}
	for _, f := range files {
		f.Close()
	}

	_ = c.onLoop(func() error {
		g.info = RendererInfo{Features: []string{"shm"}}
		c.renderer = &g.info
		c.wantGUI, c.frameSurfs = map[string]bool{}, map[string]bool{}
		if img := c.frameStream("play1", 64, 48, false); img != nil {
			t.Errorf("a frame for a renderer without dmabuf names the surface laid out for import: %+v", img)
		}
		if _, err := g.sendSurface(key); err == nil {
			t.Error("a surface laid out for import sent to a renderer without dmabuf")
		}
		return nil
	})
	if img := image("play1", "shm"); img.Surface != key {
		t.Fatalf("the picture %+v", img)
	}
	if req := <-asked; req.Dmabuf {
		t.Errorf("subscribed again with %+v", req)
	}
	if _, err := old.File.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Errorf("the subscription laid out for import is still open (%v)", err)
	}
	send()
	m, files = sideMsg(t, renderer)
	if _, ok := m["format"]; ok || len(files) != 1 || memfdName(files[0]) != "phone-surface" {
		t.Errorf("the RGB surface sent as %v with %d descriptors", m, len(files))
	}
	for _, f := range files {
		f.Close()
	}
	for end := time.Now().Add(raceScale * 10 * time.Second); openStandIns() != 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d dmabufs still open", openStandIns())
		}
	}

	image("ends", "shm")
	<-asked
	_ = c.onLoop(func() error { old = c.surfs["ends@64x48"]; return nil })
	close(ends)
	for end := time.Now().Add(raceScale * 10 * time.Second); !old.Ended(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the subscription mediad ended goes on")
		}
	}
	image("ends", "shm")
	<-asked
	if _, err := old.File.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Errorf("the subscription that ended is still open after it was replaced (%v)", err)
	}
}

// openStandIns counts this process's descriptors on dmabufStandIn's.
func openStandIns() int {
	ents, _ := os.ReadDir("/proc/self/fd")
	n := 0
	for _, e := range ents {
		if l, err := os.Readlink("/proc/self/fd/" + e.Name()); err == nil && strings.HasPrefix(l, "/memfd:dmabuf-standin ") {
			n++
		}
	}
	return n
}
