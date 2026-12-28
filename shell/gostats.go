package shell

import (
	"math"
	"os"
	"runtime/metrics"
	"runtime/pprof"
	"runtime/trace"
	"strconv"
	"strings"
	"sync"
)

// The Shell's own Go runtime (37-motion.md §7): what its garbage collector
// did, its heap and its settings, and what making a frame allocates, in
// the dump (phone-shell --dump) as "go"; the dump writes the allocation
// profile beside it (AllocProfilePath).

// allocMeter reads how much the process has allocated on the heap. The
// runtime counts a span's objects when it hands the span out, so what one
// frame allocated is coarse; summed over many frames it is not.
type allocMeter struct{ s [2]metrics.Sample }

type allocated struct{ bytes, objects uint64 }

func (m *allocMeter) now() allocated {
	if m.s[0].Name == "" {
		m.s[0].Name, m.s[1].Name = "/gc/heap/allocs:bytes", "/gc/heap/allocs:objects"
	}
	metrics.Read(m.s[:])
	return allocated{m.s[0].Value.Uint64(), m.s[1].Value.Uint64()}
}

func (a allocated) sub(b allocated) allocated {
	return allocated{a.bytes - b.bytes, a.objects - b.objects}
}

func (a allocated) add(b allocated) allocated {
	return allocated{a.bytes + b.bytes, a.objects + b.objects}
}

// FrameCost is what the device mode's loop allocated making frames
// (frameloop.go): Made frames, sent or not; Render, the text layout their
// scroll comes from; Push, building, encoding and patching them.
type FrameCost struct {
	Made         int
	Render, Push allocated
}

func (f *FrameCost) add(before, rendered, pushed allocated) {
	f.Made++
	f.Render = f.Render.add(rendered.sub(before))
	f.Push = f.Push.add(pushed.sub(rendered))
}

var goMetrics = []string{
	"/gc/cycles/total:gc-cycles",
	"/gc/cycles/forced:gc-cycles",
	"/sched/pauses/total/gc:seconds",
	"/cpu/classes/gc/mark/assist:cpu-seconds",
	"/cpu/classes/gc/total:cpu-seconds",
	"/cpu/classes/user:cpu-seconds",
	"/gc/heap/allocs:bytes",
	"/gc/heap/live:bytes",
	"/gc/heap/goal:bytes",
	"/gc/gogc:percent",
	"/gc/gomemlimit:bytes",
	"/sched/gomaxprocs:threads",
	"/memory/classes/total:bytes",
	"/memory/classes/heap/released:bytes",
	"/sched/goroutines:goroutines",
	"/memory/classes/heap/objects:bytes",
	"/memory/classes/heap/unused:bytes",
	"/memory/classes/heap/free:bytes",
	"/memory/classes/heap/stacks:bytes",
	"/memory/classes/os-stacks:bytes",
}

// goReport is the "go" of the dump. The CPU times are the runtime's
// estimates, brought up to date at the end of each cycle.
func goReport(cost FrameCost) map[string]any {
	s := make([]metrics.Sample, len(goMetrics))
	for i, n := range goMetrics {
		s[i].Name = n
	}
	metrics.Read(s)
	u := func(i int) uint64 { return s[i].Value.Uint64() }
	ms := func(i int) float64 { return round2(s[i].Value.Float64() * 1000) }
	mb := func(i int) float64 { return round2(float64(u(i)) / (1 << 20)) }
	pauses := s[2].Value.Float64Histogram()
	out := map[string]any{
		"gc_cycles": u(0), "gc_forced": u(1),
		"gc_pause_ms":  map[string]float64{"p50": pauseMS(pauses, 0.5), "p99": pauseMS(pauses, 0.99), "max": pauseMS(pauses, 1)},
		"gc_assist_ms": ms(3), "gc_cpu_ms": ms(4), "user_cpu_ms": ms(5),
		"allocated_mb": mb(6), "heap_live_mb": mb(7), "heap_goal_mb": mb(8),
		"gogc": u(9), "gomaxprocs": u(11), "goroutines": u(14),
		// What GOMEMLIMIT is held to: the runtime's memory less what it
		// gave back to the kernel.
		"go_memory_mb": round2(float64(u(12)-u(13)) / (1 << 20)),
		// Where it is: spans holding objects (the dead ones until a sweep
		// too), free spans not yet given back, given back, goroutine and
		// thread stacks.
		"heap_inuse_mb":    round2(float64(u(15)+u(16)) / (1 << 20)),
		"heap_free_mb":     mb(17),
		"heap_released_mb": mb(13),
		"stacks_mb":        round2(float64(u(18)+u(19)) / (1 << 20)),
	}
	if u(10) != math.MaxInt64 {
		out["gomemlimit_mb"] = mb(10)
	}
	if rss, peak, ok := rssMB(); ok {
		out["rss_mb"], out["rss_peak_mb"] = rss, peak
	}
	if n := uint64(cost.Made); n > 0 {
		kb := func(b uint64) float64 { return round2(float64(b) / float64(n) / 1024) }
		out["frames_made"] = n
		out["frame_render_kb"], out["frame_render_objects"] = kb(cost.Render.bytes), cost.Render.objects/n
		out["frame_push_kb"], out["frame_push_objects"] = kb(cost.Push.bytes), cost.Push.objects/n
	}
	return out
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// rssMB is this process's resident memory and its peak.
func rssMB() (rss, peak float64, ok bool) {
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0, 0, false
	}
	kb := func(name string) (float64, bool) {
		_, rest, found := strings.Cut(string(raw), "\n"+name+":")
		if !found {
			return 0, false
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			return 0, false
		}
		n, err := strconv.ParseFloat(f[0], 64)
		return round2(n / 1024), err == nil
	}
	rss, ok1 := kb("VmRSS")
	peak, ok2 := kb("VmHWM")
	return rss, peak, ok1 && ok2
}

// pauseMS is the quantile q of the pauses' histogram in ms, a bucket's
// upper bound (its lower one for the last, unbounded bucket).
func pauseMS(h *metrics.Float64Histogram, q float64) float64 {
	var total uint64
	for _, n := range h.Counts {
		total += n
	}
	if total == 0 {
		return 0
	}
	want := uint64(math.Ceil(q * float64(total)))
	var seen uint64
	for i, n := range h.Counts {
		seen += n
		if n > 0 && seen >= want {
			v := h.Buckets[i+1]
			if math.IsInf(v, 1) {
				v = h.Buckets[i]
			}
			return math.Round(v*1e6) / 1e3
		}
	}
	return 0
}

// StartGoTrace writes the Go execution trace of this process to path until
// stop (phone-shell's PHONE_SHELL_TRACE): what each goroutine ran, and the
// collector's cycles, pauses and assists.
func StartGoTrace(path string) (stop func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	if err := trace.Start(f); err != nil {
		f.Close()
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			trace.Stop()
			f.Close()
		})
	}, nil
}

// writeAllocProfile writes the heap profile with every allocation sampled
// since the start (pprof's "allocs"; go tool pprof -sample_index=alloc_space).
func writeAllocProfile(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	err = pprof.Lookup("allocs").WriteTo(f, 0)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
