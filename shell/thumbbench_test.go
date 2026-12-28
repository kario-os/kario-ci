package shell

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// TestThumbGridTimings measures a photo grid as phone-shell --gui runs it
// (RunFrames' pacing; each frame is Render, Frame and the JSON), with the
// library's thumbnails as stored: KARIO_THUMB_BENCH=1, under taskset for
// the cores (docs/19-core-apps.md §2.1).
func TestThumbGridTimings(t *testing.T) {
	if os.Getenv("KARIO_THUMB_BENCH") == "" {
		t.Skip("KARIO_THUMB_BENCH=1 measures the photo grid")
	}
	sizes := []int{50, 200, 1000}
	if s := os.Getenv("KARIO_THUMB_BENCH_N"); s != "" {
		sizes = nil
		for _, f := range strings.Split(s, ",") {
			n, _ := strconv.Atoi(f)
			sizes = append(sizes, n)
		}
	}
	thumbs := sampleThumbs(t)
	t.Logf("per thumbnail, median of the %d sample photos' thumbnails:", len(thumbs))
	for _, side := range []int{160, 240} {
		costs := thumbCosts(t, thumbs, side)
		for _, name := range slices.Sorted(maps.Keys(costs)) {
			t.Logf("  %d px  %-40s %6.2f ms", side, name, ms(costs[name]))
		}
	}
	for _, legacy := range []bool{false, true} {
		t.Logf("thumbnails stored as %s:", map[bool]string{false: "now (at the cell's side)", true: "PNG before (moved over as shown)"}[legacy])
		for _, width := range []int{480, 1080} {
			for _, n := range sizes {
				r := newGridRig(t, width, n, thumbs, legacy)
				r.run(t)
			}
		}
	}
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// sampleThumbs are the stored thumbnails of the image's sample photos.
func sampleThumbs(t *testing.T) []*image.RGBA {
	files, _ := filepath.Glob("../examples/photos/*.jpg")
	sort.Strings(files)
	var out []*image.RGBA
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		img, _, _, err := decodePhoto(raw)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, scaleCrop(img, thumbSide, thumbSide))
	}
	if len(out) == 0 {
		t.Fatal("no sample photos in examples/photos")
	}
	return out
}

// thumbCosts times the steps from a stored thumbnail to a surface for a
// cell of side: from the PNG stored before, from a file stored at 240 px
// (the samples) and at the cell's side (photos taken on the phone), and
// moving a PNG over (the write is the writer's, apart).
func thumbCosts(t *testing.T, thumbs []*image.RGBA, side int) map[string]time.Duration {
	dir := t.TempDir()
	d := map[string][]time.Duration{}
	add := func(name string, t0 time.Time) time.Time {
		now := time.Now()
		d[name] = append(d[name], now.Sub(t0))
		return now
	}
	for i, th := range thumbs {
		old := filepath.Join(dir, fmt.Sprintf("p%d.png", i))
		b, _ := encodePNG(th)
		_ = os.WriteFile(old, b, 0o600)
		stored := filepath.Join(dir, fmt.Sprintf("p%d%s", i, thumbExt))
		_ = os.WriteFile(stored, encodeThumb(rgbFrame(th)), 0o600)
		atCell := filepath.Join(dir, fmt.Sprintf("c%d%s", i, thumbExt))
		_ = os.WriteFile(atCell, encodeThumb(scaleCropRGB(rgbFrame(th), side, side)), 0o600)
		moved := filepath.Join(dir, fmt.Sprintf("m%d%s", i, thumbExt))
		for range 20 {
			t0 := time.Now()
			raw, _ := os.ReadFile(old)
			img, err := png.Decode(bytes.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			t1 := add("before: read and decode the PNG", t0)
			small := scaleCrop(img, side, side)
			t2 := add("before: cut to the cell", t1)
			s, err := rgbaSurface(small)
			if err != nil {
				t.Fatal(err)
			}
			add("before: surface", t2)
			add("before: whole", t0)
			s.Close()

			t0 = time.Now()
			f, err := readThumb(stored)
			if err != nil {
				t.Fatal(err)
			}
			t1 = add("now, stored 240: read and check", t0)
			cell := scaleCropRGB(f, side, side)
			t2 = add("now, stored 240: cut to the cell", t1)
			if s, err = frameSurface(cell); err != nil {
				t.Fatal(err)
			}
			add("now, stored 240: surface", t2)
			add("now, stored 240: whole", t0)
			s.Close()

			t0 = time.Now()
			if f, err = readThumb(atCell); err != nil {
				t.Fatal(err)
			}
			if s, err = frameSurface(scaleCropRGB(f, side, side)); err != nil {
				t.Fatal(err)
			}
			add("now, stored at the cell: whole", t0)
			s.Close()

			_ = os.Remove(moved)
			_ = os.WriteFile(legacyThumb(moved), b, 0o600)
			t0 = time.Now()
			f, w := findThumb(moved, "", nil, side, side)
			if s, err = frameSurface(scaleCropRGB(f, side, side)); err != nil || w == nil {
				t.Fatal(err)
			}
			t1 = add("moving over: decode, cut, surface", t0)
			w.do()
			add("moving over: the write (statefile)", t1)
			s.Close()
		}
	}
	out := map[string]time.Duration{}
	for k, v := range d {
		out[k] = median(v)
	}
	return out
}

func median(d []time.Duration) time.Duration {
	if len(d) == 0 {
		return 0
	}
	d = slices.Clone(d)
	slices.Sort(d)
	return d[len(d)/2]
}

// gridRig is a Shell with n photos and a loop like RunFrames that records
// each frame it would send.
type gridRig struct {
	c      *Core
	dev    Device
	n      int
	app    *App
	grid   *View
	mu     sync.Mutex
	frames []rigFrame
	stop   chan struct{}
	ended  chan struct{}
}

type rigFrame struct {
	at          time.Time
	cost        time.Duration // Render, Frame and the JSON, on the loop
	shown, have int           // the tiles near the focus, and those with pixels
}

func (f rigFrame) complete() bool { return f.shown > 0 && f.have == f.shown }

func newGridRig(t *testing.T, width, n int, thumbs []*image.RGBA, legacy bool) *gridRig {
	apps := t.TempDir()
	_ = os.MkdirAll(filepath.Join(apps, "sys"), 0o755)
	_ = os.WriteFile(filepath.Join(apps, "sys", "manifest.json"), []byte(`{"id": "com.test.sys", "name": "Sys", "exec": "true"}`), 0o644)
	run, err := os.MkdirTemp("", "thumbbench-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, AppBinDir: t.TempDir(), RunDir: run, StateDir: t.TempDir(), Log: io.Discard, ANRAfter: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	r := &gridRig{c: c, dev: Device{Width: width, Height: width * 4 / 3, Scale: float64(width) / 240}, n: n, stop: make(chan struct{}), ended: make(chan struct{})}
	samples, _ := filepath.Glob("../examples/photos/*.jpg")
	sort.Strings(samples)
	stored := make([][]byte, len(thumbs))
	store := min(thumbSide, width/storeColumns)
	for i, th := range thumbs {
		stored[i] = encodeThumb(scaleCropRGB(rgbFrame(th), store, store))
		if legacy {
			stored[i], _ = encodePNG(th)
		}
	}
	var body []ui.Node
	for i := range n {
		k := i % len(thumbs)
		c.media.seq++
		it := &mediaItem{ID: fmt.Sprintf("p%d", c.media.seq), Name: fmt.Sprintf("Photo %d", i), W: 1200, H: 800, At: int64(i), Ext: "jpg"}
		abs, _ := filepath.Abs(samples[k])
		_ = os.Symlink(abs, c.media.path(it))
		path := c.media.thumb(it.ID)
		if legacy {
			path = legacyThumb(path)
		}
		if err := os.WriteFile(path, stored[k], 0o600); err != nil {
			t.Fatal(err)
		}
		c.media.items = append(c.media.items, it)
		body = append(body, ui.Node{Kind: ui.KindItem, Style: ui.StyleTile, ID: it.ID, Title: it.Name, Src: ui.MediaPrefix + it.ID, Actions: pick})
	}
	r.grid = newView(ui.Screen{ID: "grid", Title: "Grid", Columns: 3, Body: body})
	r.app = &App{M: &Manifest{ID: "com.phone.gallery", Name: "Gallery", Permissions: []string{ui.PermPhotos}, Granted: []string{ui.PermPhotos}}, running: true, ready: true}
	r.app.stack = []*View{newView(ui.Screen{ID: "start", Title: "Gallery"})}
	c.fg = r.app
	c.booted = time.Now().Add(-bootDuration)
	c.renderer = &RendererInfo{Features: []string{"shm"}}
	c.screenDev = r.dev
	go r.loop()
	t.Cleanup(func() {
		_ = c.onLoop(func() error { c.Shutdown(); return nil })
		close(r.stop)
		<-r.ended
		writersDone(t, c)
	})
	return r
}

func (r *gridRig) loop() {
	defer close(r.ended)
	c := r.c
	var pace framePacer
	var frame <-chan time.Time
	var last string
	for {
		select {
		case f := <-c.Events():
			loopEvent(f)
			if frame == nil {
				frame = time.After(pace.delay(time.Now(), c.framePeriod()))
			}
		case <-frame:
			frame = nil
			t0 := time.Now()
			c.Render()
			f := c.Frame(r.dev)
			raw, _ := json.Marshal(f)
			cost := time.Since(t0)
			if string(raw) == last {
				continue
			}
			last, pace.sent = string(raw), time.Now()
			rf := rigFrame{at: time.Now(), cost: cost}
			for _, n := range f.Body {
				if n.Kind != "grid" {
					continue
				}
				for k, tile := range n.Tiles {
					if thumbShown(k, n.Sel, n.Columns) {
						rf.shown++
						if tile.Pixels != nil {
							rf.have++
						}
					}
				}
			}
			r.mu.Lock()
			r.frames = append(r.frames, rf)
			r.mu.Unlock()
		case <-r.stop:
			return
		}
	}
}

// do runs f on the loop and returns when it ran, and the frames recorded
// before it.
func (r *gridRig) do(f func()) (time.Time, int) {
	var at time.Time
	var n int
	_ = r.c.onLoop(func() error {
		at = time.Now()
		f()
		r.mu.Lock()
		n = len(r.frames)
		r.mu.Unlock()
		return nil
	})
	return at, n
}

// settle waits for a complete frame after the from'th and returns the
// frames since then, the last complete.
func (r *gridRig) settle(t *testing.T, from int) []rigFrame {
	end := time.Now().Add(60 * time.Second)
	for {
		r.mu.Lock()
		fs := slices.Clone(r.frames[from:])
		r.mu.Unlock()
		if len(fs) > 0 && fs[len(fs)-1].complete() {
			return fs
		}
		if time.Now().After(end) {
			t.Fatalf("the grid of %d is not complete after a minute: %+v", r.n, fs)
		}
		time.Sleep(time.Millisecond)
	}
}

type stepStats struct {
	first, cost, complete []time.Duration
	frames                []int
}

func (s *stepStats) add(at time.Time, fs []rigFrame) {
	s.first = append(s.first, fs[0].cost)
	var worst time.Duration
	for _, f := range fs {
		worst = max(worst, f.cost)
	}
	s.cost = append(s.cost, worst)
	s.complete = append(s.complete, fs[len(fs)-1].at.Sub(at))
	s.frames = append(s.frames, len(fs))
}

func (s stepStats) String() string {
	slices.Sort(s.frames)
	return fmt.Sprintf("first frame %5.2f ms (worst frame %5.2f), complete after %6.1f ms (max %6.1f), in frame %d",
		ms(median(s.first)), ms(median(s.cost)), ms(median(s.complete)), ms(slices.Max(s.complete)), s.frames[len(s.frames)/2])
}

func (r *gridRig) run(t *testing.T) {
	c, a, v := r.c, r.app, r.grid
	side := min(thumbSide, max(32, r.dev.Width/3))
	label := fmt.Sprintf("%d photos, %d px wide (cells %d px)", r.n, r.dev.Width, side)
	var open stepStats
	at, from := r.do(func() { a.stack = append(a.stack, v) })
	open.add(at, r.settle(t, from))
	t.Logf("%s\n  open:         %s", label, open)

	var step stepStats
	for range 12 {
		at, from := r.do(func() { c.Key(Named(KeyDown)) })
		step.add(at, r.settle(t, from))
	}
	t.Logf("  a row down:   %s", step)

	var held stepStats
	_, from = r.do(func() { c.Key(Named(KeyFirst)) })
	r.settle(t, from)
	at, from = r.do(func() {})
	for range min(30, (r.n+2)/3-1) {
		r.do(func() { c.Key(Named(KeyDown)) })
		time.Sleep(33 * time.Millisecond)
	}
	last, _ := r.do(func() {})
	fs := r.settle(t, from)
	held.add(at, fs)
	incomplete := 0
	for _, f := range fs[:len(fs)-1] {
		if !f.complete() {
			incomplete++
		}
	}
	t.Logf("  held ↓ 30/s:  complete %.1f ms after the last key, %d of %d frames incomplete, worst frame %.2f ms",
		ms(fs[len(fs)-1].at.Sub(last)), incomplete, len(fs)-1, ms(slices.Max(held.cost)))

	var back stepStats
	firstHave := ""
	for range 3 {
		_, from := r.do(func() {
			a.stack = append(a.stack, newView(ui.Screen{ID: "view", Title: "Photo", Body: []ui.Node{{Kind: ui.KindText, Text: "a photo"}}}))
		})
		r.waitFrames(t, from)
		time.Sleep(50 * time.Millisecond)
		at, from := r.do(func() { a.stack = a.stack[:len(a.stack)-1] })
		fs := r.settle(t, from)
		back.add(at, fs)
		firstHave = fmt.Sprintf("%d of %d", fs[0].have, fs[0].shown)
	}
	t.Logf("  Back to it:   %s; its first frame has %s", back, firstHave)
	_, _ = r.do(func() { a.stack = a.stack[:len(a.stack)-1] })
}

func (r *gridRig) waitFrames(t *testing.T, from int) {
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		r.mu.Lock()
		n := len(r.frames)
		r.mu.Unlock()
		if n > from {
			return
		}
	}
	t.Fatal("no frame")
}
