package shell

import (
	"cmp"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/web/smooth"
)

// How smoothly the web view shows pages, measured in make
// web-sandbox-test's container (14-tui-route-and-app-framework.md §5,
// smoothness): a page at a phone's
// size and scale with the browser's memory options, a finger's drag and
// then its fling as the Shell sends them (webscroll.go), and when the
// frames came back. It judges nothing. PHONE_WEB_SMOOTH names the pages:
// addresses, comma separated, "local" for the heavy pages served here (the
// kinds a video site has: a feed of covers, a long comment list, an
// article, search results, an animation, and a page for each video file of
// PHONE_WEB_SMOOTH_VIDEO, comma separated, relative to PHONE_WEB_SANDBOX),
// or one of those by its name (feed, comments, news, search, anim, video
// for every video's). PHONE_WEB_SMOOTH_PHONE is the phone (smoothPhones),
// PHONE_WEB_SMOOTH_ENV variables for phone-webview and WebKit
// (GALLIUM_DRIVER=softpipe WEBKIT_SKIA_CPU_PAINTING_THREADS=4, say),
// PHONE_WEB_SMOOTH_HZ a panel's rate the page is told, its frames said
// shown at each of its refreshes as the Shell says them (simPanel); unset,
// the page is opened as by a Shell before both. PHONE_WEB_SMOOTH_LOG a
// regular expression for webview.log's lines to print after each page
// (GStreamer's and WebKit's own, with GST_DEBUG). PHONE_WEB_SMOOTH_GPU=1
// asks for the GPU path with the render node in the sandbox, as a SKU with
// web_gpu does (make web-gpu-test's guest has one).

type smoothPhone struct {
	w, h          int
	scale         float64
	tierMB, memMB int
}

var smoothPhones = map[string]smoothPhone{
	"6t":  {1026, 1892, 4.5, 2048, 8192}, // the OnePlus 6T: the 2 GB tier, 8 GB in it
	"ref": {456, 512, 2, 4096, 4096},     // the QCM6490 reference phones' 480x640 screen
}

// vsync is a 60 Hz panel's period; a frame later than 1.5 of the panel's
// shows as a stutter.
const vsync = time.Second / 60

func TestWebSandboxSmooth(t *testing.T) {
	list := os.Getenv("PHONE_WEB_SMOOTH")
	if list == "" {
		t.Skip("a measurement: PHONE_WEB_SMOOTH=local or addresses, in make web-sandbox-test's container")
	}
	dir := webSandboxDir(t)
	name := cmp.Or(os.Getenv("PHONE_WEB_SMOOTH_PHONE"), "6t")
	phone, ok := smoothPhones[name]
	if !ok {
		t.Fatalf("PHONE_WEB_SMOOTH_PHONE: no phone %q", name)
	}
	old := webMemTotal
	webMemTotal = func() int { return phone.memMB * 7 / 8 }
	t.Cleanup(func() { webMemTotal = old })
	env := strings.Fields(os.Getenv("PHONE_WEB_SMOOTH_ENV"))
	hz, _ := strconv.Atoi(os.Getenv("PHONE_WEB_SMOOTH_HZ"))
	var logRe *regexp.Regexp
	if s := os.Getenv("PHONE_WEB_SMOOTH_LOG"); s != "" {
		logRe = regexp.MustCompile(s)
	}
	for _, u := range smoothPages(t, "PHONE_WEB_SMOOTH", list, dir) {
		t.Run(smoothName(u), func(t *testing.T) { smoothPage(t, name, phone, u, env, hz, logRe) })
	}
}

// smoothPages are the pages list names (variable's value): addresses, and
// the local pages by name or all of them ("local"), served from dir.
func smoothPages(t *testing.T, variable, list, dir string) []string {
	var pages, local []string
	for _, p := range strings.Split(list, ",") {
		switch p = strings.TrimSpace(p); {
		case p == "":
		case strings.Contains(p, "://"):
			pages = append(pages, p)
		default:
			if local == nil {
				local = serveSmoothPages(t, dir)
			}
			n := len(pages)
			for _, u := range local {
				if base := u[strings.LastIndexByte(u, '/')+1:]; p == "local" || base == p || strings.HasPrefix(base, p+"-") {
					pages = append(pages, u)
				}
			}
			if len(pages) == n {
				t.Fatalf("%s: no local page %q", variable, p)
			}
		}
	}
	return pages
}

// How many pages the browser keeps open within its pages' memory (14 §5,
// the browser's pages): views opened one after another at a phone's size
// with the browser's options, as the Shell opens a browser's new pages,
// each loaded, painted and let settle, then hidden as the next opens, as
// the Shell hides the pages a browser keeps (ui.Node's Keep); the tree's
// PSS after each, and once more after all were hidden but the last for a
// while. PHONE_WEB_TABS names the pages as PHONE_WEB_SMOOTH does, in the
// order they open; PHONE_WEB_SMOOTH_PHONE is the phone and
// PHONE_WEB_SMOOTH_ENV the web view's variables. It judges nothing: it
// prints PHONE-WEBTABS lines.
func TestWebSandboxTabs(t *testing.T) {
	list := os.Getenv("PHONE_WEB_TABS")
	if list == "" {
		t.Skip("a measurement: PHONE_WEB_TABS=local or addresses, in make web-sandbox-test's container")
	}
	dir := webSandboxDir(t)
	name := cmp.Or(os.Getenv("PHONE_WEB_SMOOTH_PHONE"), "ref")
	phone, ok := smoothPhones[name]
	if !ok {
		t.Fatalf("PHONE_WEB_SMOOTH_PHONE: no phone %q", name)
	}
	old := webMemTotal
	webMemTotal = func() int { return phone.memMB * 7 / 8 }
	t.Cleanup(func() { webMemTotal = old })
	pages := smoothPages(t, "PHONE_WEB_TABS", list, dir)
	c := &Core{}
	c.cfg.SKU.MemoryMB = phone.tierMB
	w := startSandboxedWebGPU(t, c, &App{M: &Manifest{ID: appBrowser}}, webCloneflags(true), sandboxGPU{}, strings.Fields(os.Getenv("PHONE_WEB_SMOOTH_ENV"))...)
	w.until(time.Minute, "ready", func(m webMsg) bool { return m.T == "ready" })
	r, i := w.record(), 0
	// next is the first message from i on that ok takes, within d.
	next := func(d time.Duration, ok func(webMsg) bool) (webMsg, bool) {
		for until := time.Now().Add(d); time.Now().Before(until); time.Sleep(50 * time.Millisecond) {
			r.mu.Lock()
			ms, done := r.msgs[i:], r.done
			r.mu.Unlock()
			for k, s := range ms {
				if ok(s.m) {
					i += k + 1
					return s.m, true
				}
			}
			i += len(ms)
			if done {
				t.Fatalf("phone-webview ended; webview.log:\n%s", w.logText())
			}
		}
		return webMsg{}, false
	}
	mem := sampleTreeMem(t, w.pid)
	report := func(what string) {
		now, procs := treeMem(w.pid)
		_, peak := mem.get()
		line := fmt.Sprintf("PHONE-WEBTABS phone=%s %s: PSS %.0f MB now, %.0f MB peak, of %d MB (%s)", name, what, now, peak, w.memory>>20, procs)
		fmt.Println(line)
		t.Log(line)
	}
	report("no page")
	for k, u := range pages {
		view := k + 1
		if k > 0 {
			w.send(map[string]any{"t": "show", "view": view - 1, "visible": false})
		}
		opened := time.Now()
		w.send(map[string]any{"t": "open", "view": view, "url": u, "w": phone.w, "h": phone.h, "scale": phone.scale})
		started := false
		st, loaded := next(2*time.Minute, func(m webMsg) bool {
			started = started || m.T == "state" && m.View == view && m.Loading
			return started && m.T == "state" && m.View == view && !m.Loading
		})
		if !loaded || st.Error != "" {
			t.Logf("%s: not loaded in 2 minutes or failed: %q", u, st.Error)
		}
		load := time.Since(opened)
		for until := time.Now().Add(time.Minute); time.Now().Before(until); time.Sleep(100 * time.Millisecond) {
			if s := w.surface(view); s != nil {
				if f := s.Latest(); f != nil && varied(f.Pix) {
					break
				}
			}
		}
		time.Sleep(3 * time.Second)
		report(fmt.Sprintf("pages=%d shown=%s load=%.1fs title=%q", view, smoothName(u), load.Seconds(), st.Title))
	}
	time.Sleep(20 * time.Second)
	report(fmt.Sprintf("pages=%d, all but the last hidden for 20 s more", len(pages)))
	if n := strings.Count(w.logText(), "the web process ended: "); n > 0 {
		report(fmt.Sprintf("web processes ended: %d", n))
	}
	w.send(map[string]any{"t": "show", "view": len(pages), "visible": false})
	shown := time.Now()
	w.send(map[string]any{"t": "show", "view": 1, "visible": true})
	_, ok = next(30*time.Second, func(m webMsg) bool { return m.T == "frame" && m.View == 1 })
	report(fmt.Sprintf("the first page shown again: a new frame %v (in %v)", ok, time.Since(shown).Round(10*time.Millisecond)))
}

func smoothName(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return u
	}
	if p.Hostname() == "127.0.0.1" {
		return "local" + strings.ReplaceAll(p.Path, "/", "-")
	}
	return strings.NewReplacer("/", "-", "?", "-", "&", "-", "=", "-").Replace(strings.TrimSuffix(p.Host+p.Path, "/"))
}

// smoothPage opens u, lets it settle, measures it at rest, under a drag
// and a fling, and the time from a single move to the next frame, then
// prints a PHONE-WEBSMOOTH line, and webview.log's lines logRe takes. hz:
// the panel's rate (0: none told).
func smoothPage(t *testing.T, phoneName string, phone smoothPhone, u string, env []string, hz int, logRe *regexp.Regexp) {
	c := &Core{}
	c.cfg.SKU.MemoryMB = phone.tierMB
	var gpu sandboxGPU
	if os.Getenv("PHONE_WEB_SMOOTH_GPU") == "1" {
		gpu = sandboxGPU{policy: true, ask: true}
	}
	w := startSandboxedWebGPU(t, c, &App{M: &Manifest{ID: appBrowser}}, webCloneflags(true), gpu, env...)
	r := w.record()
	i := 0
	r.wait(t, &i, time.Minute, "ready", func(m webMsg) bool { return m.T == "ready" })
	path := "shm"
	switch {
	case strings.Contains(w.logLine("phone-webview: WPE WebKit "), "frames by DMA-BUF"):
		path = "dmabuf"
	case gpu.ask:
		path = "shm (no GPU path)"
	}
	mem := sampleTreeMem(t, w.pid)
	opened := time.Now()
	open := map[string]any{"t": "open", "view": 1, "url": u, "w": phone.w, "h": phone.h, "scale": phone.scale}
	period, panel := vsync, "untold (60 Hz)"
	if hz > 0 {
		open["hz"], open["presented"] = hz, true
		w.simPanel(t, r).present(hz)
		period, panel = time.Second/time.Duration(hz), fmt.Sprintf("%d Hz, presented", hz)
	}
	w.send(open)
	started := false
	st := r.wait(t, &i, 2*time.Minute, "the page loaded", func(m webMsg) bool {
		started = started || m.T == "state" && m.Loading
		return started && m.T == "state" && !m.Loading
	})
	if st.m.Error != "" {
		t.Fatalf("%s did not load: %s", u, st.m.Error)
	}
	load := st.at.Sub(opened)
	deadline := time.Now().Add(time.Minute)
	for f := w.surface(1).Latest(); f == nil || !varied(f.Pix); f = w.surface(1).Latest() {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not painted a minute after it loaded", u)
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(3 * time.Second)
	loadedMB, _ := mem.get()

	restFrom := r.lastState().Title
	cpu0, t0 := treeCPU(w.pid), time.Now()
	time.Sleep(3 * time.Second)
	t1 := time.Now()
	idle := statsOf(r.frames(t0, t1), t0, t1, period)
	idleCPU := (treeCPU(w.pid) - cpu0).Seconds() / t1.Sub(t0).Seconds()
	// A page whose title changes as it plays (the video pages') says what it
	// played while at rest.
	rest := ""
	if restTo := r.lastState().Title; restTo != restFrom {
		rest = fmt.Sprintf(" (the page's title %q, then %q)", restFrom, restTo)
	}

	// A reading drag (500 logical pixels a second for 2 s), let go at
	// 2500 a second: the Shell's fling until it is slower than webFlingStop.
	x, y := phone.w/2, phone.h*2/3
	var dys []float64
	for k := 0; k < 125; k++ {
		dys = append(dys, 500*webFlingStep.Seconds()*phone.scale)
	}
	for v := 2500.0; v > webFlingStop; v *= math.Exp(-webFlingStep.Seconds() / webFriction.Seconds()) {
		dys = append(dys, v*webFlingStep.Seconds()*phone.scale)
	}
	cpu0, t0 = treeCPU(w.pid), time.Now()
	own0 := pidCPU(w.pid)
	w.drive(x, y, dys)
	time.Sleep(300 * time.Millisecond)
	t1 = time.Now()
	moving := statsOf(r.frames(t0, t1), t0, t1, period)
	movingCPU := (treeCPU(w.pid) - cpu0).Seconds() / t1.Sub(t0).Seconds()
	perFrame := "no frames"
	if moving.n > 0 {
		own := pidCPU(w.pid) - own0
		all := treeCPU(w.pid) - cpu0
		perFrame = fmt.Sprintf("%.1f ms a frame (phone-webview %.1f, its web and network processes %.1f)",
			ms(all)/float64(moving.n), ms(own)/float64(moving.n), ms(all-own)/float64(moving.n))
	}

	// A single move after a quiet moment, to the next frame: the page's
	// answer to a finger, without the Shell and the renderer.
	var lat []time.Duration
	for k := 0; k < 6 && r.quiet(400*time.Millisecond, 3*time.Second); k++ {
		sent := time.Now()
		w.drive(x, y, []float64{40 * phone.scale})
		if f, ok := r.nextFrame(sent, 2*time.Second); ok {
			lat = append(lat, f.Sub(sent))
		}
	}
	latency := "none (the page never rests)"
	if len(lat) > 0 {
		slices.Sort(lat)
		latency = fmt.Sprintf("median %v, worst %v of %d", lat[len(lat)/2].Round(time.Millisecond), lat[len(lat)-1].Round(time.Millisecond), len(lat))
	}
	log := w.logText()
	copyMS := "?"
	if m := regexp.MustCompile(`view 1: \d+ frames, ([\d.]+) ms a frame to copy`).FindAllStringSubmatch(log, -1); len(m) > 0 {
		copyMS = m[len(m)-1][1]
	}
	ended := ""
	if n := strings.Count(log, "the web process ended: "); n > 0 {
		ended = fmt.Sprintf("; the web process ended %d times", n)
	}
	_, peakMB := mem.get()
	nowMB, procs := treeMem(w.pid)
	last := r.lastState()
	line := fmt.Sprintf("PHONE-WEBSMOOTH %s phone=%s frames=%q env=%q panel=%q: load %.1f s; moving: %s, %.1f cores, CPU %s; at rest: %.1f frames/s, %.2f cores%s; "+
		"move to frame: %s; copy %s ms a frame; PSS %.0f MB loaded, %.0f MB now, %.0f MB peak, of %d MB (%s)%s; %s %q",
		smoothName(u), phoneName, path, strings.Join(env, " "), panel, load.Seconds(), moving, movingCPU, perFrame, idle.fps, idleCPU, rest,
		latency, copyMS, loadedMB, nowMB, peakMB, w.memory>>20, procs, ended, last.URL, last.Title)
	fmt.Println(line)
	t.Log(line)
	if logRe != nil {
		for _, l := range strings.Split(log, "\n") {
			if logRe.MatchString(l) {
				fmt.Println("  webview.log:", l)
			}
		}
	}
}

// drive sends a finger's moves at the view's x, y, dys surface pixels up
// each, one every webFlingStep, then lifts it.
func (w *sandboxedWeb) drive(x, y int, dys []float64) {
	tick := time.NewTicker(webFlingStep)
	defer tick.Stop()
	for _, dy := range dys {
		w.send(map[string]any{"t": "scroll", "view": 1, "x": x, "y": y, "dx": 0, "dy": int(math.Round(dy))})
		<-tick.C
	}
	w.send(map[string]any{"t": "scroll", "view": 1, "x": x, "y": y, "dx": 0, "dy": 0, "end": true})
}

type frameStats struct {
	n               int
	fps, within     float64
	p50, p95, worst time.Duration
}

// statsOf are the frames ts, which came between from and to: how many a
// second, and of the gaps between them the share within 1.5 vsync, the
// panel's period.
func statsOf(ts []time.Time, from, to time.Time, vsync time.Duration) frameStats {
	s := frameStats{n: len(ts), fps: float64(len(ts)) / to.Sub(from).Seconds()}
	if len(ts) < 2 {
		return s
	}
	gaps := make([]time.Duration, 0, len(ts)-1)
	for k := 1; k < len(ts); k++ {
		gaps = append(gaps, ts[k].Sub(ts[k-1]))
	}
	slices.Sort(gaps)
	ok := 0
	for _, g := range gaps {
		if g <= vsync*3/2 {
			ok++
		}
	}
	s.within = 100 * float64(ok) / float64(len(gaps))
	s.p50, s.p95, s.worst = gaps[len(gaps)/2], gaps[len(gaps)*95/100], gaps[len(gaps)-1]
	return s
}

func (s frameStats) String() string {
	return fmt.Sprintf("%d frames, %.1f a second, %.0f%% of gaps within 1.5 vsync, median %v, 95th %v, worst %v",
		s.n, s.fps, s.within, s.p50.Round(time.Millisecond), s.p95.Round(time.Millisecond), s.worst.Round(time.Millisecond))
}

type stampedMsg struct {
	at time.Time
	m  webMsg
}

// webRecord keeps every message of a sandboxed web with when it came (the
// web's until and painted cannot be used beside it).
type webRecord struct {
	mu   sync.Mutex
	msgs []stampedMsg
	done bool
	wake chan struct{}
}

func (w *sandboxedWeb) record() *webRecord {
	r := &webRecord{wake: make(chan struct{}, 1)}
	go func() {
		for m := range w.msgs {
			r.mu.Lock()
			r.msgs = append(r.msgs, stampedMsg{time.Now(), m})
			r.mu.Unlock()
			select {
			case r.wake <- struct{}{}:
			default:
			}
		}
		r.mu.Lock()
		r.done = true
		r.mu.Unlock()
		select {
		case r.wake <- struct{}{}:
		default:
		}
	}()
	return r
}

// wait is the first message from *i on that ok takes, *i moved past it;
// the test fails after d.
func (r *webRecord) wait(t *testing.T, i *int, d time.Duration, what string, ok func(webMsg) bool) stampedMsg {
	t.Helper()
	deadline := time.After(d)
	for {
		r.mu.Lock()
		ms, done := r.msgs[*i:], r.done
		r.mu.Unlock()
		for k, s := range ms {
			if ok(s.m) {
				*i += k + 1
				return s
			}
		}
		*i += len(ms)
		if done {
			t.Fatalf("phone-webview ended while waiting for %s", what)
		}
		select {
		case <-r.wake:
		case <-deadline:
			t.Fatalf("no %s in %v", what, d)
		}
	}
}

// frames are when view 1's frames came, after from up to to.
func (r *webRecord) frames(from, to time.Time) []time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ts []time.Time
	for _, s := range r.msgs {
		if s.m.T == "frame" && s.m.View == 1 && s.at.After(from) && !s.at.After(to) {
			ts = append(ts, s.at)
		}
	}
	return ts
}

// rate is how many frames of view 1 came a second over span, from settle
// on.
func (r *webRecord) rate(settle, span time.Duration) float64 {
	time.Sleep(settle)
	from := time.Now()
	time.Sleep(span)
	to := time.Now()
	return float64(len(r.frames(from, to))) / to.Sub(from).Seconds()
}

// lastSeq is the number of the newest of view's frames that came no later
// than by.
func (r *webRecord) lastSeq(view int, by time.Time) (uint32, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k := len(r.msgs) - 1; k >= 0; k-- {
		if m := r.msgs[k].m; m.T == "frame" && m.View == view && !r.msgs[k].at.After(by) {
			return m.Seq, true
		}
	}
	return 0, false
}

// quiet waits until no frame came for q, at most most; false if none
// such came.
func (r *webRecord) quiet(q, most time.Duration) bool {
	end := time.Now().Add(most)
	for {
		last := time.Time{}
		if f := r.frames(time.Time{}, time.Now()); len(f) > 0 {
			last = f[len(f)-1]
		}
		if time.Since(last) >= q {
			return true
		}
		if time.Now().After(end) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// nextFrame is when the first frame after after came, waiting at most d.
func (r *webRecord) nextFrame(after time.Time, d time.Duration) (time.Time, bool) {
	end := time.Now().Add(d)
	for {
		if f := r.frames(after, time.Now()); len(f) > 0 {
			return f[0], true
		}
		if time.Now().After(end) {
			return time.Time{}, false
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// lastState is the page's last state that has its address.
func (r *webRecord) lastState() webMsg {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k := len(r.msgs) - 1; k >= 0; k-- {
		if r.msgs[k].m.T == "state" && r.msgs[k].m.URL != "" {
			return r.msgs[k].m
		}
	}
	return webMsg{}
}

// treeMem is the PSS of pid and every process under it in MB, and the
// processes with theirs ("WebKitWebProcess 310", ...). Where a process's
// PSS cannot be read (no CAP_SYS_PTRACE over the sandbox), its resident
// memory counts instead, marked "rss".
func treeMem(pid int) (float64, string) {
	kb := 0
	var each []procMem
	for _, p := range append([]int{pid}, descendants(pid)...) {
		m, ok := readProcMem(p)
		if !ok {
			if m.name == "" {
				continue
			}
			raw, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", p))
			for _, l := range strings.Split(string(raw), "\n") {
				if v, found := strings.CutPrefix(l, "VmRSS:"); found {
					m.pss, _ = strconv.Atoi(strings.Fields(v)[0])
					m.name += " rss"
				}
			}
		}
		if m.pss > 0 {
			kb += m.pss
			each = append(each, m)
		}
	}
	sort.Slice(each, func(a, b int) bool { return each[a].pss > each[b].pss })
	var names []string
	for _, m := range each {
		names = append(names, fmt.Sprintf("%s %d", m.name, m.pss>>10))
	}
	return float64(kb) / 1024, strings.Join(names, ", ")
}

// treeCPU is the processor time pid and the processes under it have used.
func treeCPU(pid int) time.Duration {
	var d time.Duration
	for _, p := range append([]int{pid}, descendants(pid)...) {
		d += pidCPU(p)
	}
	return d
}

// pidCPU is the processor time pid has used.
func pidCPU(pid int) time.Duration {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	s := string(raw)
	f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	if len(f) <= 12 {
		return 0
	}
	u, _ := strconv.ParseInt(f[11], 10, 64)
	k, _ := strconv.ParseInt(f[12], 10, 64)
	return time.Duration(u+k) * 10 * time.Millisecond // USER_HZ
}

type treeMemSampler struct {
	mu        sync.Mutex
	now, peak float64
}

// sampleTreeMem measures pid's tree every 250 ms until the test ends.
func sampleTreeMem(t *testing.T, pid int) *treeMemSampler {
	s := &treeMemSampler{}
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		for {
			mb, _ := treeMem(pid)
			s.mu.Lock()
			s.now, s.peak = mb, max(s.peak, mb)
			s.mu.Unlock()
			select {
			case <-stop:
				return
			case <-tick.C:
			}
		}
	}()
	return s
}

func (s *treeMemSampler) get() (now, peak float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now, s.peak
}

// serveSmoothPages serves the local pages (web/smooth) on the loopback and
// returns their addresses; PHONE_WEB_SMOOTH_VIDEO's relative files are in
// dir. The pages are made before the first is opened, so its load time is
// the web view's alone.
func serveSmoothPages(t *testing.T, dir string) []string {
	var videos []string
	for _, f := range strings.Split(os.Getenv("PHONE_WEB_SMOOTH_VIDEO"), ",") {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		if !filepath.IsAbs(f) {
			f = filepath.Join(dir, f)
		}
		videos = append(videos, f)
	}
	h := smooth.Handler(videos...)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	var out []string
	for _, p := range smooth.Names(videos...) {
		out = append(out, "http://"+ln.Addr().String()+"/"+p)
	}
	return out
}
