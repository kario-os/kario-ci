package shell

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"testing"
	"time"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/ui"
)

// The device mode's loop draws every frame on one canvas (Layout): what
// it draws is what a new canvas gets, from a screen of many rows to one of
// wide characters and one of a single row.
func TestLayoutDrawsWhatRenderDraws(t *testing.T) {
	ids := make([]string, 30)
	for i := range ids {
		ids[i] = strconv.Itoa(i)
	}
	wide := []ui.Node{
		{Kind: ui.KindItem, ID: "w1", Title: "\u5f20\u4e09 \u674e\u56db \u738b\u4e94 \u8d75\u516d \u5f20\u4e09 \u674e\u56db \u738b\u4e94 \u8d75\u516d", Actions: pick},
		{Kind: ui.KindText, ID: "w2", Text: "\u4e00\u4e8c\u4e09\u56db\u4e94\u516d\u4e03\u516b\u4e5d\u5341 \u4e00\u4e8c\u4e09\u56db\u4e94\u516d\u4e03\u516b\u4e5d\u5341 \u4e00\u4e8c\u4e09"},
	}
	c, v := bumpCore(t, 1, items(ids...)...)
	_ = c.onLoop(func() error {
		var can *cv.Canvas
		for i, body := range [][]ui.Node{v.S.Body, wide, items("a")} {
			v.S.Body, v.focus, v.ensure = body, body[0].ID, true
			if i == 0 {
				v.focus = ids[len(ids)-1]
			}
			can = c.Layout(can)
			if got, want := can.ANSI(), c.Render().ANSI(); got != want {
				t.Errorf("screen %d drawn on the kept canvas:\n%s\nwant\n%s", i, can.Plain(), c.Render().Plain())
			}
		}
		return nil
	})
}

// phone-shell --dump tells what the Shell's collector did, its memory and
// what making a frame allocated, and writes the allocation profile beside
// the dump (37-motion.md §7).
func TestDumpTellsTheShellsGo(t *testing.T) {
	c := loopCore(t, t.TempDir())
	if err := c.onLoop(c.WriteDump); err != nil {
		t.Fatal(err)
	}
	var d struct{ Go map[string]any }
	raw, err := os.ReadFile(DumpPath(c.cfg.RunDir))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"gc_cycles", "gc_pause_ms", "gc_assist_ms", "gc_cpu_ms", "heap_live_mb", "heap_goal_mb", "allocated_mb", "go_memory_mb",
		"heap_inuse_mb", "heap_free_mb", "heap_released_mb", "stacks_mb", "gogc", "gomaxprocs", "goroutines", "rss_mb", "rss_peak_mb"} {
		if _, ok := d.Go[k]; !ok {
			t.Errorf("no %s in the dump's go: %v", k, d.Go)
		}
	}
	if n, _ := d.Go["goroutines"].(float64); n < 1 {
		t.Errorf("goroutines in the dump's go: %v", d.Go["goroutines"])
	}
	// What the runtime holds is at least its heap in use and its stacks.
	mb := func(k string) float64 { v, _ := d.Go[k].(float64); return v }
	if mb("heap_inuse_mb") <= 0 || mb("stacks_mb") <= 0 || mb("go_memory_mb") < mb("heap_inuse_mb")+mb("stacks_mb")-0.02 {
		t.Errorf("the runtime's memory in the dump's go: %v", d.Go)
	}
	if _, ok := d.Go["frames_made"]; ok {
		t.Errorf("frames made without a renderer: %v", d.Go)
	}
	prof, err := os.ReadFile(AllocProfilePath(c.cfg.RunDir))
	if err != nil || len(prof) < 2 || prof[0] != 0x1f || prof[1] != 0x8b {
		t.Fatalf("the allocation profile (gzipped protobuf): %v, %d bytes", err, len(prof))
	}

	var cost FrameCost
	cost.add(allocated{}, allocated{3 << 10, 3}, allocated{4 << 10, 5})
	cost.add(allocated{}, allocated{1 << 10, 1}, allocated{4 << 10, 3})
	g := goReport(cost)
	if g["frames_made"] != uint64(2) || g["frame_render_kb"] != 2.0 || g["frame_render_objects"] != uint64(2) ||
		g["frame_push_kb"] != 2.0 || g["frame_push_objects"] != uint64(2) {
		t.Errorf("two frames: %v", g)
	}
}

type discardCloser struct{ io.Writer }

func (discardCloser) Close() error { return nil }

// BenchmarkDeviceFrame is a frame of the device mode's loop on a list of
// 20 items: the focus moves, the screen is laid out and the frame sent, as
// a patch (37-motion.md §7).
func BenchmarkDeviceFrame(b *testing.B) { deviceFrames(b, 20, false) }

// BenchmarkLongPageFrame is BenchmarkDeviceFrame on pages of n items, the
// focus moving, or the page sent again (replaced: each key typed in a
// search does it): what a page cut at ui.MaxScreenNodes costs a frame
// against one of a few hundred (37-motion.md §9).
func BenchmarkLongPageFrame(b *testing.B) {
	for _, n := range []int{100, 300, ui.MaxScreenNodes - 1} {
		for _, replaced := range []bool{false, true} {
			b.Run(fmt.Sprintf("%d/replaced=%v", n, replaced), func(b *testing.B) { deviceFrames(b, n, replaced) })
		}
	}
}

func deviceFrames(b *testing.B, n int, replaced bool) {
	c := loopCore(b, b.TempDir())
	ids := make([]string, n)
	for i := range ids {
		ids[i] = strconv.Itoa(i)
	}
	page := ui.Screen{ID: "test", Title: "List", Body: items(ids...)}
	v := newView(page)
	dev, _ := DeviceByID("bar-t9")
	g := &GUI{c: c, dev: dev, in: discardCloser{io.Discard}, enc: json.NewEncoder(io.Discard),
		info: RendererInfo{Features: []string{"patch"}}, sent: map[string]string{}}
	b.ReportAllocs()
	_ = c.onLoop(func() error {
		c.booted = time.Now().Add(-bootDuration)
		c.sys.stack = append(c.sys.stack, v)
		c.gui = g
		var can *cv.Canvas
		frame := func(i int) {
			if replaced {
				v.replace(page)
			} else {
				v.focus, v.ensure = ids[i%len(ids)], true
			}
			can = c.Layout(can)
			_ = g.Push()
		}
		frame(0)
		b.ResetTimer()
		for i := range b.N {
			frame(i + 1)
		}
		b.StopTimer()
		c.gui = nil
		return nil
	})
	if !replaced && g.stats.Patches < b.N {
		b.Fatalf("%d frames, %d as patches", b.N, g.stats.Patches)
	}
}
