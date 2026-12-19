package shell

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/sandbox"
	"golang.org/x/sys/unix"
)

// The web view's GPU path (webview/gpu.h, 14-tui-route-and-app-framework.md
// §5): with --gpu and the render node in its sandbox, the web process
// draws and composes pages on the GPU into buffers phone-webview makes on
// the render node, and phone-webview copies them into the view's surface.
// make web-gpu-test runs these in a QEMU guest whose GPU is virtio-gpu
// with virgl (webview/gpu.Containerfile); elsewhere they are skipped.

// webGPUNode is the machine's render node; the test is skipped without one.
func webGPUNode(t *testing.T) string {
	t.Helper()
	webSandboxDir(t)
	nodes, _ := filepath.Glob("/dev/dri/renderD*")
	if len(nodes) == 0 {
		t.Skip("no render node: make web-gpu-test runs this in a QEMU guest with virtio-gpu")
	}
	return nodes[0]
}

// startGPUWeb starts a sandboxed web with gpu, at the 6T's memory tier.
func startGPUWeb(t *testing.T, gpu sandboxGPU, extraEnv ...string) *sandboxedWeb {
	c := &Core{}
	c.cfg.SKU.MemoryMB = 2048
	return startSandboxedWebGPU(t, c, nil, webCloneflags(true), gpu, extraEnv...)
}

// loaded opens url in view at the reference phones' size and scale and
// waits until it has loaded and its frames are a painted page.
func (w *sandboxedWeb) loaded(view int, url string, d time.Duration) {
	w.t.Helper()
	w.send(map[string]any{"t": "open", "view": view, "url": url, "w": 456, "h": 512, "scale": 2})
	w.until(d, "the loaded page's state", func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			w.t.Fatalf("the page did not load: %s", m.Error)
		}
		return m.T == "state" && m.View == view && !m.Loading
	})
	w.painted(view, d)
}

// shows waits until the middle of view's newest frame is rgb, give or
// take 16 a channel.
func (w *sandboxedWeb) shows(view int, rgb [3]byte, d time.Duration) {
	w.t.Helper()
	deadline := time.Now().Add(d)
	for {
		if s := w.surface(view); s != nil {
			if f := s.Latest(); f != nil {
				r, g, b := f.At(f.W/2, f.H/2)
				if near16(r, rgb[0]) && near16(g, rgb[1]) && near16(b, rgb[2]) {
					return
				}
			}
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("view %d does not show #%02x%02x%02x after %v", view, rgb[0], rgb[1], rgb[2], d)
		}
		select {
		case _, open := <-w.msgs:
			if !open {
				w.t.Fatal("phone-webview ended")
			}
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func near16(a, b byte) bool { return int(a)-int(b) <= 16 && int(b)-int(a) <= 16 }

// A smoothness page (the feed: covers and text, web/smooth) through the
// GPU path: phone-webview says at its start that it composes on the GPU,
// on which render node, and that frames come by DMA-BUF; after a drag its
// line of the frames says the same of the web process, which has the
// render node open.
func TestWebGPUFrames(t *testing.T) {
	node := webGPUNode(t)
	w := startGPUWeb(t, sandboxGPU{policy: true, ask: true})
	w.until(time.Minute, "ready", func(m webMsg) bool { return m.T == "ready" })
	start := w.logLine("phone-webview: WPE WebKit ")
	want := regexp.MustCompile(`pages drawn on the GPU \(composed by the GPU: \S+ on ` + regexp.QuoteMeta(node) + `, frames by DMA-BUF \(XR24, linear\)\)`)
	if !want.MatchString(start) {
		t.Fatalf("phone-webview does not compose on the GPU: %q", start)
	}
	t.Log(start)
	feed := ""
	for _, u := range serveSmoothPages(t, "") {
		if strings.HasSuffix(u, "/feed") {
			feed = u
		}
	}
	if feed == "" {
		t.Fatal("no smoothness page feed")
	}
	w.loaded(1, feed, 3*time.Minute)
	line := w.dragLine(2 * time.Minute)
	t.Log(line)
	if frames := gpuDragLine(node); !frames.MatchString(line) {
		t.Errorf("the drag's line does not say the GPU composed (want %s)", frames)
	}
	if first := w.logLine("phone-webview: view 1: first frame "); first != "phone-webview: view 1: first frame (456x512)" {
		t.Errorf("the first frame: %q", first)
	}
}

// gpuDragLine is the line of a drag's frames composed on the GPU by a web
// process with node open.
func gpuDragLine(node string) *regexp.Regexp {
	return regexp.MustCompile(`^` + dragLinePrefix + `\d+ frames? in .*; copy [\d.]+ ms a frame` +
		`; composed on the GPU \(frames by DMA-BUF\): WPEWebProcess \d+ has ` + regexp.QuoteMeta(node) +
		` open \(\S+, (which counts no GPU time|\d+ ms of GPU time so far)\)$`)
}

// The browser on the 4 GB QCM6490 reference phones (their SKUs: the 4 GB
// tier, web_gpu), decided as the Shell decides it from the guest's own
// /proc/meminfo; PHONE_WEB_GPU_MEM is the guest's memory (make
// web-gpu-test WEB_GPU_ENV=PHONE_WEB_GPU_MEM=4096). With 4 GB the
// browser's pages get 1280 MB (WebKit told 7/8 of it) and are composed on
// the GPU, which the line of a drag's frames says; with 3 GB the browser
// is held back for memory (reading mode only, no web process). QEMU has
// no QCM6490: this is the rule and the path, not the board.
func TestWebGPUBrowserByMemory(t *testing.T) {
	node := webGPUNode(t)
	mb, err := strconv.Atoi(os.Getenv("PHONE_WEB_GPU_MEM"))
	if err != nil {
		t.Skip("PHONE_WEB_GPU_MEM, the guest's memory in MB, says what to expect")
	}
	c := &Core{}
	c.cfg.SKU.MemoryMB, c.cfg.SKU.WebGPU = 4096, true
	browser := &App{M: &Manifest{ID: appBrowser}}
	t.Logf("a guest of %d MB: MemTotal %d MB, the phone's memory by the rule %d MB", mb, webMemTotal(), webPhoneMB())
	if held := c.browserHeld(browser); held != (mb < 4096) {
		t.Fatalf("with %d MB the browser is held %v", mb, held)
	}
	if mb < 4096 {
		t.Logf("no browser: %s", c.browserHeldText())
		return
	}
	if !c.webGPU() {
		t.Fatal("the browser's pages are not asked onto the GPU")
	}
	if got := c.webMemory(browser); got != webBrowserMemory4GB {
		t.Fatalf("the browser's pages get %d MB, want %d MB", got>>20, webBrowserMemory4GB>>20)
	}
	w := startSandboxedWebGPU(t, c, browser, webCloneflags(true), sandboxGPU{policy: true, ask: true})
	w.until(time.Minute, "ready", func(m webMsg) bool { return m.T == "ready" })
	start := w.logLine("phone-webview: WPE WebKit ")
	want := regexp.MustCompile(`pages drawn on the GPU \(composed by the GPU: \S+ on ` + regexp.QuoteMeta(node) +
		`, frames by DMA-BUF \(XR24, linear\)\), memory limit ` + strconv.FormatInt(webBrowserMemory4GB*7/8>>20, 10) + ` MB `)
	if !want.MatchString(start) {
		t.Fatalf("phone-webview's start line %q, want %s", start, want)
	}
	t.Log(start)
	feed := ""
	for _, u := range serveSmoothPages(t, "") {
		if strings.HasSuffix(u, "/feed") {
			feed = u
		}
	}
	if feed == "" {
		t.Fatal("no smoothness page feed")
	}
	w.loaded(1, feed, 3*time.Minute)
	line := w.dragLine(2 * time.Minute)
	t.Log(line)
	if frames := gpuDragLine(node); !frames.MatchString(line) {
		t.Errorf("the drag's line does not say the GPU composed (want %s)", frames)
	}
}

// gpuPage has what the GPU and the CPU draw a little differently (text, a
// gradient, rounded corners, a canvas's circle) and two bars, red at the
// top and blue fixed at the bottom, that show a frame upside down.
const gpuPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario GPU</title>
<style>
body{margin:0;font:16px sans-serif;background:#fff;color:#123}
#top{height:40px;background:#e00000}
#bottom{position:fixed;left:0;right:0;bottom:0;height:40px;background:#0000e0}
.g{height:60px;background:linear-gradient(90deg,#00a0a0,#f0f000)}
.c{width:120px;height:60px;border-radius:20px;background:#40a040;margin:10px}
p{margin:8px}
</style>
<div id=top></div><div class=g></div><div class=c></div>
<canvas id=k width=100 height=50></canvas>
<p>The quick brown fox jumps over the lazy dog. 0123456789</p>
<div id=bottom></div>
<script>
var k = document.getElementById("k").getContext("2d");
k.fillStyle = "#a000a0";
k.beginPath();
k.arc(50, 25, 20, 0, 2 * Math.PI);
k.fill();
</script>`

func serveGPUPage(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, gpuPage)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "http://" + ln.Addr().String() + "/"
}

// frameDiff compares two frames of a size: the mean difference of a
// channel, the share of pixels with a channel more than far apart and the
// largest difference.
func frameDiff(a, b *media.Frame, far int) (mean, farShare float64, most int) {
	total, n := 0, 0
	for i := 0; i+2 < len(a.Pix); i += 3 {
		worst := 0
		for c := 0; c < 3; c++ {
			d := int(a.Pix[i+c]) - int(b.Pix[i+c])
			if d < 0 {
				d = -d
			}
			total += d
			worst = max(worst, d)
		}
		if worst > far {
			n++
		}
		most = max(most, worst)
	}
	px := len(a.Pix) / 3
	return float64(total) / float64(3*px), float64(n) / float64(px), most
}

// The same page through the GPU path and the shared-memory one: the view's
// surface, which phone-paint shows, has the same pixels but for the edges
// the GPU smooths otherwise (text, the gradient's steps, the curves), and
// the page is the right way up. Tolerance: a channel's mean difference at
// most 2 of 255, and at most 2% of pixels with a channel more than 48
// apart.
func TestWebGPUPixelsAsSharedMemory(t *testing.T) {
	webGPUNode(t)
	url := serveGPUPage(t)
	frames := map[string]*media.Frame{}
	for _, c := range []struct {
		name string
		gpu  sandboxGPU
	}{{"shm", sandboxGPU{}}, {"gpu", sandboxGPU{policy: true, ask: true}}} {
		t.Run(c.name, func(t *testing.T) {
			w := startGPUWeb(t, c.gpu)
			w.until(time.Minute, "ready", func(m webMsg) bool { return m.T == "ready" })
			if dmabuf := strings.Contains(w.logLine("phone-webview: WPE WebKit "), "frames by DMA-BUF"); dmabuf != c.gpu.ask {
				t.Fatalf("frames by DMA-BUF: %v, want %v: %q", dmabuf, c.gpu.ask, w.logLine("phone-webview: WPE WebKit "))
			}
			w.loaded(1, url, 3*time.Minute)
			time.Sleep(3 * time.Second)
			frames[c.name] = w.surface(1).Latest()
		})
	}
	shm, gpu := frames["shm"], frames["gpu"]
	if shm == nil || gpu == nil {
		t.Fatal("no frame of both paths")
	}
	for name, f := range frames {
		if x0, y0, x1, y1 := colourBox(f, [3]byte{0xe0, 0, 0}); x0 != 0 || y0 != 0 || x1 != f.W || y1 != 80 {
			t.Errorf("%s: the red bar is at %d,%d to %d,%d, want the top 80 rows", name, x0, y0, x1, y1)
		}
		if x0, y0, x1, y1 := colourBox(f, [3]byte{0, 0, 0xe0}); x0 != 0 || y0 != f.H-80 || x1 != f.W || y1 != f.H {
			t.Errorf("%s: the blue bar is at %d,%d to %d,%d, want the bottom 80 rows", name, x0, y0, x1, y1)
		}
	}
	mean, farShare, most := frameDiff(shm, gpu, 48)
	t.Logf("GPU path against shared memory: a channel %.2f apart on average, %.2f%% of pixels more than 48, at most %d",
		mean, 100*farShare, most)
	if mean > 2 || farShare > 0.02 {
		t.Errorf("the GPU path's frame is not the shared-memory one's: a channel %.2f apart on average, %.2f%% of pixels more than 48",
			mean, 100*farShare)
		writeFrameFile(t, "shm", shm)
		writeFrameFile(t, "gpu", gpu)
	}
}

// writeFrameFile keeps f as a PPM in the test's output directory
// (PHONE_WEB_GPU_OUT, make web-gpu-test's results), for a look.
func writeFrameFile(t *testing.T, name string, f *media.Frame) {
	dir := os.Getenv("PHONE_WEB_GPU_OUT")
	if dir == "" {
		return
	}
	path := filepath.Join(dir, strings.NewReplacer("/", "-").Replace(t.Name())+"-"+name+".ppm")
	raw := append([]byte(fmt.Sprintf("P6\n%d %d\n255\n", f.W, f.H)), f.Pix...)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Log(err)
	}
}

// Asked for the GPU without the render node in its sandbox, phone-webview
// says once why it has no GPU path and shows pages as without the GPU:
// drawn on the CPU, frames through shared memory, composed on the CPU.
func TestWebGPUFallback(t *testing.T) {
	webGPUNode(t)
	w := startGPUWeb(t, sandboxGPU{policy: false, ask: true})
	w.until(time.Minute, "ready", func(m webMsg) bool { return m.T == "ready" })
	const why = "phone-webview: no GPU path, frames through shared memory as without the GPU: "
	line := w.logLine(why)
	if line == "" || len(line) == len(why) {
		t.Fatalf("phone-webview does not say why it has no GPU path:\n%s", w.logText())
	}
	t.Log(line)
	if n := strings.Count(w.logText(), why); n != 1 {
		t.Errorf("phone-webview says it %d times", n)
	}
	if start := w.logLine("phone-webview: WPE WebKit "); !strings.Contains(start, "pages drawn on the CPU (composed by Mesa's software rasterizer)") {
		t.Errorf("phone-webview does not show pages as without the GPU: %q", start)
	}
	w.loaded(1, serveScrollPage(t), 3*time.Minute)
	if l := w.dragLine(2 * time.Minute); !strings.HasSuffix(l, "; composed on the CPU: no web process has a GPU device open") {
		t.Errorf("the drag's line: %q", l)
	}
}

// fdCount counts pid's descriptors, and of them DMA-BUFs.
func fdCount(pid int) (n, dmabufs int) {
	dir := fmt.Sprintf("/proc/%d/fd", pid)
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if l, _ := os.Readlink(filepath.Join(dir, e.Name())); strings.HasPrefix(l, "/dmabuf:") || l == "anon_inode:dmabuf" {
			dmabufs++
		}
	}
	return len(ents), dmabufs
}

// webProcesses are the web processes under pid (WPEWebProcess).
func webProcesses(pid int) []int {
	var out []int
	for _, p := range descendants(pid) {
		if comm, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", p)); strings.TrimSpace(string(comm)) == "WPEWebProcess" {
			out = append(out, p)
		}
	}
	return out
}

// loadPages serves pages whose path is a number, each painted a colour of
// two in turn (loadColour) with the number in its title.
func loadPages(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/"))
		c := loadColour(n)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>load %d</title>`+
			`<body style="margin:0;background:#%02x%02x%02x;font:16px sans-serif"><p>Page %d of the loads</p>`, n, c[0], c[1], c[2], n)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "http://" + ln.Addr().String() + "/"
}

func loadColour(n int) [3]byte {
	if n%2 == 0 {
		return [3]byte{0x20, 0x80, 0xc0}
	}
	return [3]byte{0xc0, 0x60, 0x20}
}

// loadNumbered opens page n of loadPages' url in view at the reference
// phones' size and waits until it shows.
func (w *sandboxedWeb) loadNumbered(view int, url string, n int) {
	w.t.Helper()
	w.send(map[string]any{"t": "open", "view": view, "url": fmt.Sprint(url, n), "w": 456, "h": 512, "scale": 2})
	title := fmt.Sprintf("load %d", n)
	w.until(2*time.Minute, "page "+title, func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			w.t.Fatalf("%s did not load: %s", title, m.Error)
		}
		return m.T == "state" && m.View == view && !m.Loading && m.Title == title
	})
	w.shows(view, loadColour(n), 2*time.Minute)
}

// A view on the GPU path closes as one through shared memory does, and the
// others go on: destroying its pool with WPEBackend-fdo 1.16's own call
// killed phone-webview at the first view that closed (gpu_pool_destroy).
func TestWebGPUViewCloses(t *testing.T) {
	webGPUNode(t)
	w := startGPUWeb(t, sandboxGPU{policy: true, ask: true})
	w.until(time.Minute, "ready", func(m webMsg) bool { return m.T == "ready" })
	url := loadPages(t)
	w.loadNumbered(1, url, 0)
	for k := 0; k < 3; k++ {
		w.loadNumbered(2, url, 100+k)
		w.send(map[string]any{"t": "close", "view": 2})
	}
	w.loadNumbered(1, url, 1)
	w.loadNumbered(2, url, 200)
}

// 200 page loads through the GPU path leave phone-webview and the web
// process with the descriptors they had after the first 20, give or take
// 3, and phone-webview with no more than 3 buffers of a view. A second
// view opened and closed leaves no buffer behind: WebKit keeps its web
// process for the next view, and phone-webview that process's connections,
// so 10 more closes after the first leave both processes with the
// descriptors they had after it, give or take 3, and phone-webview with
// the first view's DMA-BUFs alone. The web process lets a closed page's
// buffers go only with WPEBackend-fdo as the image has it (yocto's
// wpebackend-fdo append), which the guest has.
func TestWebGPUNoLeaks(t *testing.T) {
	webGPUNode(t)
	w := startGPUWeb(t, sandboxGPU{policy: true, ask: true})
	w.until(time.Minute, "ready", func(m webMsg) bool { return m.T == "ready" })
	if !strings.Contains(w.logLine("phone-webview: WPE WebKit "), "frames by DMA-BUF") {
		t.Fatalf("not the GPU path: %q", w.logLine("phone-webview: WPE WebKit "))
	}
	url := loadPages(t)
	load := func(view, n int) { w.loadNumbered(view, url, n) }
	type count struct{ webview, dmabufs, web, webPID int }
	measure := func() count {
		procs := webProcesses(w.pid)
		if len(procs) != 1 {
			t.Fatalf("%d web processes, want 1", len(procs))
		}
		var c count
		c.webview, c.dmabufs = fdCount(w.pid)
		c.web, _ = fdCount(procs[0])
		c.webPID = procs[0]
		return c
	}
	for n := 0; n < 20; n++ {
		load(1, n)
	}
	before := measure()
	start := time.Now()
	for n := 20; n < 200; n++ {
		load(1, n)
	}
	after := measure()
	t.Logf("180 loads in %v; descriptors after 20 loads: phone-webview %d (%d DMA-BUFs), the web process %d; after 200: %d (%d), %d",
		time.Since(start).Round(time.Second), before.webview, before.dmabufs, before.web, after.webview, after.dmabufs, after.web)
	if after.webPID != before.webPID {
		t.Errorf("the web process changed (%d, then %d): its descriptors are not comparable", before.webPID, after.webPID)
	}
	if after.webview > before.webview+3 || after.web > before.web+3 {
		t.Errorf("descriptors grew over 180 loads: phone-webview %d to %d, the web process %d to %d",
			before.webview, after.webview, before.web, after.web)
	}
	if after.dmabufs > 3 {
		t.Errorf("phone-webview holds %d DMA-BUFs for one view", after.dmabufs)
	}
	for _, m := range regexp.MustCompile(`view \d+: \d+ frames, [\d.]+ ms a frame to copy, (\d+) buffers on the GPU`).FindAllStringSubmatch(w.logText(), -1) {
		if n, _ := strconv.Atoi(m[1]); n > 3 {
			t.Errorf("a view had %d buffers on the GPU", n)
		}
	}

	closes := func(from, n int) {
		for k := from; k < from+n; k++ {
			load(2, 1000+k)
			w.send(map[string]any{"t": "close", "view": 2})
		}
	}
	// settled: phone-webview's descriptors once the closed views' buffers
	// went, within a minute, and the web processes'.
	settled := func() (n, dmabufs int, webs map[int]int) {
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
			if n, dmabufs = fdCount(w.pid); dmabufs <= after.dmabufs || time.Now().After(deadline) {
				break
			}
		}
		webs = map[int]int{}
		for _, p := range webProcesses(w.pid) {
			webs[p], _ = fdCount(p)
		}
		return n, dmabufs, webs
	}
	closes(0, 1)
	first, _, firstWebs := settled()
	closes(1, 10)
	n, dmabufs, webs := settled()
	t.Logf("descriptors after a second view's first close: phone-webview %d, the web processes %v; after 10 more: %d (%d DMA-BUFs), %v",
		first, firstWebs, n, dmabufs, webs)
	if dmabufs > after.dmabufs {
		t.Errorf("phone-webview holds %d DMA-BUFs after a second view closed 11 times, %d with the first view alone: "+
			"the web process kept a closed page's buffers (WPEBackend-fdo without the image's patch?)", dmabufs, after.dmabufs)
	}
	if n > first+3 {
		t.Errorf("phone-webview has %d descriptors after a second view closed 10 more times, %d after its first close", n, first)
	}
	for p, was := range firstWebs {
		if now, ok := webs[p]; ok && now > was+3 {
			t.Errorf("web process %d has %d descriptors after a second view closed 10 more times, %d after its first close", p, now, was)
		}
	}
}

// inWebSandbox runs script with /bin/sh in a web process's sandbox, the
// GPU's with gpu, as the web uid, and returns what it wrote.
func inWebSandbox(t *testing.T, gpu bool, script string, extraEnv ...string) string {
	dir := webSandboxDir(t)
	data := webSandboxData(t, t.TempDir())
	p := webPolicy(data, true, gpu, webDecoder{})
	p.UID, p.Namespaces = webSandboxUID, true
	raw, _ := json.Marshal(p)
	args := []string{filepath.Join(dir, "phone-sandbox"), string(raw), "/bin/sh", "-c", script}
	if slices.Contains(extraEnv, noLandlockEnv+"=1") {
		args = append([]string{os.Args[0]}, args...)
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = append(webEnv(data, "en", "UTC"), extraEnv...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: webCloneflags(true), Pdeathsig: syscall.SIGKILL}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return string(out)
}

// The web process's sandbox with the GPU: the render node, read and
// written, and what of /sys libdrm finds it through; not the card node
// (the display) and not the rest of /sys (an interface's MAC). With
// Landlock the sandbox itself refuses the card node, made open to anyone
// for the test; without (Nura's kernel) the card node's mode does, the
// video group's as the image's udev rules make it, and the sandbox's /sys
// holds the GPU's devices alone.
func TestWebGPUSandboxDevices(t *testing.T) {
	node := webGPUNode(t)
	cards, _ := filepath.Glob("/dev/dri/card*")
	if len(cards) == 0 {
		t.Skip("no card node")
	}
	card := cards[0]
	var st unix.Stat_t
	if err := unix.Stat(node, &st); err != nil {
		t.Fatal(err)
	}
	sys := fmt.Sprintf("/sys/dev/char/%d:%d/device/uevent", unix.Major(st.Rdev), unix.Minor(st.Rdev))
	var cardSt unix.Stat_t
	if err := unix.Stat(card, &cardSt); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(card, os.FileMode(cardSt.Mode&0o777)) })
	try := func(name, redirect string) string {
		return fmt.Sprintf("( exec 3%s ) 2>/dev/null && echo %s-open || echo %s-refused\n", redirect, name, name)
	}
	script := "echo \"layers $" + sandbox.Env + "\"\n" + try("render", "<>"+node) + try("card", "<>"+card) +
		try("sys", "<"+sys) + try("mac", "</sys/class/net/lo/address")
	for _, c := range []struct {
		name string
		env  []string
		mode os.FileMode
	}{
		{"landlock", nil, 0o666},
		{"no landlock", []string{noLandlockEnv + "=1"}, 0o660},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.env == nil && sandbox.ProbeKernel().Landlock == 0 {
				t.Skip("the kernel has no Landlock")
			}
			if err := os.Chmod(card, c.mode); err != nil {
				t.Fatal(err)
			}
			out := inWebSandbox(t, true, script, c.env...)
			t.Log(strings.TrimSpace(out))
			if landlock := strings.Contains(strings.SplitN(out, "\n", 2)[0], "landlock"); landlock != (c.env == nil) {
				t.Errorf("Landlock applied: %v", landlock)
			}
			for _, want := range []string{"render-open", "card-refused", "sys-open", "mac-refused"} {
				if !strings.Contains(out, want+"\n") {
					t.Errorf("want %s", want)
				}
			}
		})
	}
	t.Run("without the GPU", func(t *testing.T) {
		out := inWebSandbox(t, false, script)
		t.Log(strings.TrimSpace(out))
		for _, want := range []string{"render-refused", "card-refused", "sys-refused"} {
			if !strings.Contains(out, want+"\n") {
				t.Errorf("want %s", want)
			}
		}
	})
}
