package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/media"
	"golang.org/x/sys/unix"
)

// A page's frames handed over in their buffers (23-renderer-protocol.md
// §4.4) on webTapRig's 1026×1892 page: rows of 4104 bytes padded to 64,
// in buffers of webBufSize bytes.
const webBufStride, webBufSize = 4160, 4160 * 1892

// standInBuffers has the Shell take memfds called "web-buffer-standin"
// for the DMA-BUFs phone-webview hands a page's frames over in, where the
// kernel makes none: their size and the frame's rows checked as
// CheckBuffer checks a DMA-BUF's, any other file as before.
func standInBuffers(t *testing.T) {
	t.Helper()
	check := checkWebBuffer
	checkWebBuffer = func(f *os.File, w, h, stride, offset int, size int64) error {
		if memfdName(f) != "web-buffer-standin" {
			return check(f, w, h, stride, offset, size)
		}
		if st, err := f.Stat(); err != nil || st.Size() != size {
			return fmt.Errorf("a stand-in not of %d bytes (%v)", size, err)
		}
		return media.BufferFits(w, h, stride, offset, size)
	}
	t.Cleanup(func() { checkWebBuffer = check })
}

// bufStandIn is a buffer's stand-in, the Shell's to close once handed over.
func bufStandIn(t *testing.T) *os.File {
	t.Helper()
	fd, err := unix.MemfdCreate("web-buffer-standin", unix.MFD_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(fd), "web-buffer-standin")
	if err := f.Truncate(webBufSize); err != nil {
		t.Fatal(err)
	}
	return f
}

// openStandInBuffers counts this process's descriptors on stand-ins.
func openStandInBuffers() int {
	ents, _ := os.ReadDir("/proc/self/fd")
	n := 0
	for _, e := range ents {
		if l, err := os.Readlink("/proc/self/fd/" + e.Name()); err == nil && strings.HasPrefix(l, "/memfd:web-buffer-standin ") {
			n++
		}
	}
	return n
}

// webBuffer is phone-webview's message handing buffer n of the page over.
func webBuffer(n int) string {
	return fmt.Sprintf(`{"t":"buffer","view":1,"buf":%d,"w":1026,"h":1892,"format":"XR24","modifier":0,"stride":%d,"offset":0,"size":%d}`, n, webBufStride, webBufSize)
}

// webSays is phone-webview's message raw handled on the Shell's loop, with
// the descriptor it carried (nil: none).
func webSays(t *testing.T, r *webTapRig, raw string, file *os.File) {
	t.Helper()
	var m webMsg
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	_ = r.c.onLoop(func() error { r.c.webMessage(r.wv.proc, m, file); return nil })
}

// sideSaid is what the renderer got on the side channel since last asked:
// each message and, after " +", how many descriptors it carried (closed).
func sideSaid(t *testing.T, side *os.File) []string {
	t.Helper()
	var got []string
	for {
		buf, oob := make([]byte, 512), make([]byte, unix.CmsgSpace(4*8))
		n, oobn, _, _, err := unix.Recvmsg(int(side.Fd()), buf, oob, unix.MSG_DONTWAIT)
		if errors.Is(err, unix.EAGAIN) {
			return got
		}
		if err != nil {
			t.Fatalf("the side channel: %v", err)
		}
		fds := 0
		msgs, _ := unix.ParseSocketControlMessage(oob[:oobn])
		for i := range msgs {
			rights, _ := unix.ParseUnixRights(&msgs[i])
			for _, fd := range rights {
				unix.Close(fd)
				fds++
			}
		}
		got = append(got, fmt.Sprintf("%s +%d", buf[:n], fds))
	}
}

// pushedPage is the frame number and buffer (0: the surface) of the page
// in the frame Push sent; ok false when it sent none.
func pushedPage(t *testing.T, r *webTapRig, w *sentLines) (seq, buf int, ok bool) {
	t.Helper()
	n := w.count()
	if err := r.c.onLoop(func() error { return r.c.gui.Push() }); err != nil {
		t.Fatal(err)
	}
	if w.count() == n {
		return 0, 0, false
	}
	body, _ := w.last(t)["body"].([]any)
	for _, b := range body {
		node, _ := b.(map[string]any)
		if img, _ := node["image"].(map[string]any); img["surface"] == "web:"+r.wv.key {
			s, _ := img["seq"].(float64)
			n, _ := img["buf"].(float64)
			return int(s), int(n), true
		}
	}
	t.Fatalf("the frame shows no picture of the page: %v", body)
	return 0, 0, false
}

// A page's frames handed over in their buffers (feature "handover") reach
// the renderer as phone-webview hands them over: each buffer on the side
// channel once, with its DMA-BUF, before the first frame naming it; the
// frame's picture names the buffer its frame is in, none when it was
// copied into the surface. A buffer the web process let go of goes once
// no frame is in it, the renderer told after the next frame; the Shell
// then holds no descriptor of it. A renderer that does not take them gets
// neither buffers nor frames naming them.
func TestAWebPagesFramesAreNamedInTheirBuffers(t *testing.T) {
	standInBuffers(t)
	base := openStandInBuffers()
	r, w, renderer := sideRig(t, "shm", "presented", "handover")
	_ = r.c.onLoop(func() error { r.wv.hz, r.wv.presented, r.wv.handover = r.c.webPanel(); return nil })
	surface := "web:" + r.wv.key
	hello := func(n int) string {
		return fmt.Sprintf(`{"buf":%d,"format":"XR24","h":1892,"id":%q,"modifier":0,"offset":0,"size":%d,"stride":%d,"t":"buffer","w":1026} +1`, n, surface, webBufSize, webBufStride)
	}
	drop := func(n int) string { return fmt.Sprintf(`{"buf":%d,"id":%q,"t":"drop"} +0`, n, surface) }
	step := func(what string, says []string, seq, buf int, side ...string) {
		t.Helper()
		for _, s := range says {
			var f *os.File
			if strings.Contains(s, `"t":"buffer"`) {
				f = bufStandIn(t)
			}
			webSays(t, r, s, f)
		}
		gotSeq, gotBuf, ok := pushedPage(t, r, w)
		if !ok || gotSeq != seq || gotBuf != buf {
			t.Fatalf("%s: frame sent %v, the page's frame %d in buffer %d; want frame %d in buffer %d", what, ok, gotSeq, gotBuf, seq, buf)
		}
		if got := sideSaid(t, renderer); strings.Join(got, "\n") != strings.Join(side, "\n") {
			t.Fatalf("%s: the side channel got\n%s\nwant\n%s", what, strings.Join(got, "\n"), strings.Join(side, "\n"))
		}
	}
	step("the page's frame 1, in its surface", nil, 1, 0, fmt.Sprintf(`{"h":1892,"id":%q,"t":"surface","w":1026} +1`, surface))
	step("frame 2 handed over in buffer 1", []string{webBuffer(1), `{"t":"frame","view":1,"seq":2,"buf":1}`}, 2, 1, hello(1))
	step("frame 3 in buffer 2", []string{webBuffer(2), `{"t":"frame","view":1,"seq":3,"buf":2}`}, 3, 2, hello(2))
	step("frame 4 in buffer 1 again", []string{`{"t":"frame","view":1,"seq":4,"buf":1}`}, 4, 1)
	step("frame 5 copied into the surface", []string{`{"t":"frame","view":1,"seq":5}`}, 5, 0)
	step("frame 6 in a buffer never handed over", []string{`{"t":"frame","view":1,"seq":6,"buf":7}`}, 6, 0)
	step("buffer 1 let go of, frame 7 in buffer 2", []string{`{"t":"buffer-gone","view":1,"buf":1}`, `{"t":"frame","view":1,"seq":7,"buf":2}`}, 7, 2, drop(1))
	step("buffer 2 let go of while frame 8 is in it", []string{`{"t":"frame","view":1,"seq":8,"buf":2}`, `{"t":"buffer-gone","view":1,"buf":2}`}, 8, 2)
	if n := openStandInBuffers() - base; n != 1 {
		t.Errorf("the Shell holds %d buffers' descriptors while a frame is in one; want 1", n)
	}
	step("frame 9 in the surface", []string{`{"t":"frame","view":1,"seq":9}`}, 9, 0, drop(2))
	if n := openStandInBuffers() - base; n != 0 {
		t.Errorf("the Shell holds %d buffers' descriptors after the web process let go of them", n)
	}

	_ = r.c.onLoop(func() error { r.c.gui.info.Features = []string{"shm", "presented"}; return nil })
	r.drawn()
	step("a renderer that does not take them: frame 10 in buffer 3", []string{`{"t":"frame","view":1,"seq":10,"buf":3}`}, 10, 0)
	webSays(t, r, webBuffer(3), bufStandIn(t))
	if n := openStandInBuffers() - base; n != 0 {
		t.Errorf("a buffer handed over for a renderer that does not take them kept (%d descriptors)", n)
	}
	step("then frame 11 in buffer 3", []string{`{"t":"frame","view":1,"seq":11,"buf":3}`}, 11, 0)
}

// A buffer that does not hold the view's frames as the renderer reads them
// (not a DMA-BUF, another format or size, a number given before or 0, more
// than webMaxBufs, none at all) is refused and closed, and the web process
// is told its frames are copied into the surface (panel, handover false)
// for good: a frame naming a buffer the Shell does not hold would show
// the surface's old frame.
func TestAWebBufferNotHoldingThePageIsRefused(t *testing.T) {
	standInBuffers(t)
	r, _, _ := sideRig(t, "shm", "presented", "handover")
	t.Cleanup(func() { _ = r.c.onLoop(func() error { r.wv.release(); return nil }) })
	r.toWeb()
	again := func() {
		_ = r.c.onLoop(func() error {
			r.wv.copied = false
			r.wv.hz, r.wv.presented, r.wv.handover = r.c.webPanel()
			return nil
		})
	}
	again()
	for n := 1; n <= webMaxBufs; n++ {
		webSays(t, r, webBuffer(n), bufStandIn(t))
	}
	r.sent("8 buffers handed over")
	notDmabuf, err := os.CreateTemp(t.TempDir(), "buffer")
	if err != nil {
		t.Fatal(err)
	}
	_ = notDmabuf.Truncate(webBufSize)
	for _, c := range []struct {
		what, msg string
		file      *os.File
	}{
		{"a ninth", webBuffer(9), bufStandIn(t)},
		{"a number given before", webBuffer(3), bufStandIn(t)},
		{"number 0", webBuffer(0), bufStandIn(t)},
		{"no DMA-BUF", webBuffer(10), nil},
		{"not a DMA-BUF", webBuffer(11), notDmabuf},
		{"XB24", strings.Replace(webBuffer(12), "XR24", "XB24", 1), bufStandIn(t)},
		{"another size", strings.Replace(webBuffer(13), `"w":1026`, `"w":1000`, 1), bufStandIn(t)},
		{"rows outside it", strings.Replace(webBuffer(14), `"offset":0`, `"offset":4096`, 1), bufStandIn(t)},
	} {
		if c.what == "a number given before" {
			_ = r.c.onLoop(func() error { r.wv.bufs[8].file.Close(); delete(r.wv.bufs, 8); return nil })
		}
		webSays(t, r, c.msg, c.file)
		if c.file != nil {
			if _, err := c.file.Stat(); !errors.Is(err, os.ErrClosed) {
				t.Errorf("%s: the refused buffer's descriptor is open (%v)", c.what, err)
			}
		}
		r.sent(c.what, `{"handover":false,"hz":60,"presented":true,"t":"panel","view":1}`)
		r.drawn()
		r.sent(c.what + ", then drawn again")
		var kept int
		_ = r.c.onLoop(func() error { kept = len(r.wv.bufs); return nil })
		if c.what == "a ninth" && kept != webMaxBufs || c.what != "a ninth" && kept != webMaxBufs-1 {
			t.Errorf("%s: the Shell keeps %d buffers", c.what, kept)
		}
		again()
	}
	_ = r.c.onLoop(func() error { r.wv.handover = false; return nil })
	webSays(t, r, webBuffer(15), bufStandIn(t))
	r.sent("a buffer handed over unasked")
}

// 200 page loads, each handing the page's frames over in three new
// buffers (a web process's pool) that it lets go of when the next page
// comes: the Shell holds a descriptor of no buffer it was told is gone,
// and has the renderer let go of every one.
func TestWebBuffersAreLetGoOfAfter200Loads(t *testing.T) {
	standInBuffers(t)
	base := openStandInBuffers()
	r, w, renderer := sideRig(t, "shm", "presented", "handover")
	_ = r.c.onLoop(func() error { r.wv.hz, r.wv.presented, r.wv.handover = r.c.webPanel(); return nil })
	seq, n, handed, dropped := 1, 0, 0, 0
	count := func() {
		for _, m := range sideSaid(t, renderer) {
			handed += strings.Count(m, `"t":"buffer"`)
			dropped += strings.Count(m, `"t":"drop"`)
		}
	}
	for load := 0; load < 200; load++ {
		for i := 0; i < 3; i++ {
			n++
			seq++
			webSays(t, r, webBuffer(n), bufStandIn(t))
			webSays(t, r, fmt.Sprintf(`{"t":"frame","view":1,"seq":%d,"buf":%d}`, seq, n), nil)
			if _, buf, ok := pushedPage(t, r, w); !ok || buf != n {
				t.Fatalf("load %d: the frame in buffer %d named buffer %d (sent %v)", load, n, buf, ok)
			}
		}
		for i := n - 2; i <= n; i++ {
			webSays(t, r, fmt.Sprintf(`{"t":"buffer-gone","view":1,"buf":%d}`, i), nil)
		}
		seq++
		webSays(t, r, fmt.Sprintf(`{"t":"frame","view":1,"seq":%d}`, seq), nil)
		pushedPage(t, r, w)
		count()
		if open := openStandInBuffers() - base; open != 0 {
			t.Fatalf("load %d: the Shell holds %d descriptors of buffers let go of", load, open)
		}
	}
	if handed != 600 || dropped != 600 {
		t.Errorf("the renderer was handed %d buffers and told to let go of %d; want 600 and 600", handed, dropped)
	}
}

// A web process hears whether its page's frames may be handed over in
// their buffers (phone-webview's "panel", handover): only for a renderer
// that takes them and says when it showed a frame (on which a buffer goes
// back), as that changes; a view whose buffer was refused not again.
func TestAWebViewIsToldItsFramesMayBeHandedOver(t *testing.T) {
	r, _ := presentRig(t, "shm", "presented", "handover")
	step := func(what string, change func(c *Core), want ...string) {
		t.Helper()
		_ = r.c.onLoop(func() error { change(r.c); return nil })
		r.drawn()
		r.sent(what, want...)
	}
	step("opened as the panel is", func(c *Core) { r.wv.hz, r.wv.presented, r.wv.handover = c.webPanel() })
	if !r.wv.handover {
		t.Fatal("a renderer that takes them: the view not told its frames may be handed over")
	}
	step("a renderer that does not take them", func(c *Core) { c.gui.info.Features = []string{"shm", "presented"} },
		`{"handover":false,"hz":60,"presented":true,"t":"panel","view":1}`)
	step("one that does", func(c *Core) { c.gui.info.Features = []string{"shm", "presented", "handover"} },
		`{"handover":true,"hz":60,"presented":true,"t":"panel","view":1}`)
	step("one that takes them, never saying what it showed", func(c *Core) { c.gui.info.Features = []string{"shm", "handover"} },
		`{"handover":false,"hz":60,"presented":false,"t":"panel","view":1}`)
	step("one that does both", func(c *Core) { c.gui.info.Features = []string{"shm", "presented", "handover"} },
		`{"handover":true,"hz":60,"presented":true,"t":"panel","view":1}`)
	step("a buffer refused", func(c *Core) {
		c.webBuffer(r.wv, webMsg{T: "buffer", View: 1, Buf: 1, Format: "AB24", W: 1026, H: 1892}, nil)
	}, `{"handover":false,"hz":60,"presented":true,"t":"panel","view":1}`)
	step("the panel at 120 Hz", func(c *Core) { c.display.st.Hz = 120 }, `{"handover":false,"hz":120,"presented":true,"t":"panel","view":1}`)
}

// webBufferFile is a w×h buffer as phone-webview's pool holds one: XR24
// from offset 0 in rows padded to 64 bytes, the kernel's udmabuf over a
// memfd (mem: its pixels, to draw into); the test skips where the kernel
// makes none.
func webBufferFile(t *testing.T, w, h int) (*os.File, []byte, int, int64) {
	t.Helper()
	stride, page := (4*w+63)/64*64, os.Getpagesize()
	size := (stride*h + page - 1) / page * page
	fd, err := unix.MemfdCreate("web-buffer", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		t.Fatal(err)
	}
	memfd := os.NewFile(uintptr(fd), "web-buffer")
	defer memfd.Close()
	if err := memfd.Truncate(int64(size)); err != nil {
		t.Fatal(err)
	}
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_ADD_SEALS, unix.F_SEAL_SHRINK|unix.F_SEAL_GROW); err != nil {
		t.Fatal(err)
	}
	mem, err := unix.Mmap(fd, 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Munmap(mem) })
	buf, err := media.Udmabuf(memfd, 0, size)
	if err != nil {
		t.Skipf("no dmabuf of the kernel's to hand a frame over in (%v)", err)
	}
	t.Cleanup(func() { buf.Close() })
	return buf, mem, stride, int64(size)
}

// End to end with phone-paint (headless, drawn on the CPU): a page's
// frame handed over in a buffer (the kernel's udmabuf, XR24 in padded
// rows, as phone-webview's pool holds one) is drawn exactly as the same
// frame copied into the page's surface, in a snapshot and in a
// screenshot (whose renderer gets copies of the buffers' descriptors),
// and said shown, which the web process hears; the Shell reads the
// buffer as painted (WebPainted), and as not once it is a single colour.
func TestAWebPagesFrameHandedOverIsDrawnByPhonePaint(t *testing.T) {
	snaps := t.TempDir()
	w := newWebPaint(t, "--headless", "--snap-dir", snaps)
	if !w.g.info.Has("handover") || !w.wv.handover {
		t.Fatalf("phone-paint's features %v, the view told handover %v: want both", w.g.info.Features, w.wv.handover)
	}
	buf, mem, stride, size := webBufferFile(t, 64, 48)
	f := media.NewFrame(64, 48)
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			r, g, b := byte(4*x), byte(5*y), byte(x^y)
			copy(f.Pix[3*(64*y+x):], []byte{r, g, b})
			copy(mem[y*stride+4*x:], []byte{b, g, r, 0x5a})
		}
	}
	w.c.snapping = &snapView{}
	shots := func(name string) (snap, shot string) {
		t.Helper()
		w.c.Render()
		if err := w.g.Snap(name); err != nil {
			t.Fatal(err)
		}
		img, err := readPNG(filepath.Join(snaps, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		s, err := w.c.devShotFrame()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := s.draw(w.c)
		s.close()
		w.c.dev.shooting = false
		if err != nil {
			t.Fatalf("%s: the screenshot: %v", name, err)
		}
		shot2, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		return pixelSum(img), pixelSum(shot2)
	}
	f.Seq = 2
	w.surf.Publish(f)
	w.wv.seq = 2
	snap, shot := shots("in-surface")
	w.c.webBuffer(w.wv, webMsg{T: "buffer", View: 1, Buf: 1, W: 64, H: 48, Format: media.BufferFormat, Stride: stride, Size: size}, buf)
	if w.wv.bufs[1] == nil {
		t.Fatal("the kernel's dmabuf holding the page's frame refused")
	}
	w.wv.seq, w.wv.buf = 3, 1
	if s2, sh2 := shots("handed-over"); s2 != snap || sh2 != shot {
		t.Errorf("the frame handed over drawn otherwise than in its surface: snapshot alike %v, screenshot alike %v", s2 == snap, sh2 == shot)
	}
	for end := time.Now().Add(raceScale * 10 * time.Second); ; {
		m := webNext(w.web, time.Until(end))
		if m == `{"seq":3,"t":"presented","view":1}` {
			break
		}
		if m == "" {
			t.Fatal("the frame handed over never said shown")
		}
	}
	if ok, why := w.c.WebPainted(); !ok {
		t.Errorf("the frame handed over not painted: %s", why)
	}
	for i := 0; i < len(mem); i += 4 {
		copy(mem[i:], []byte{0x30, 0x20, 0x10, 0})
	}
	if ok, why := w.c.WebPainted(); ok || !strings.Contains(why, "frame 3 is a single colour #102030") {
		t.Errorf("a single colour handed over: painted %v (%s)", ok, why)
	}
}
