package shell

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// buildFrameStats builds webview/framestats_test.c (framestats.h without
// WebKit) optimized as phone-webview is, every warning an error.
func buildFrameStats(t *testing.T) string {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no cc: framestats.h not built")
	}
	bin := filepath.Join(t.TempDir(), "framestats_test")
	if out, err := exec.Command(cc, "-O2", "-Wall", "-Wextra", "-Werror", "-o", bin, "../webview/framestats_test.c").CombinedOutput(); err != nil {
		t.Fatalf("cc framestats_test.c: %v\n%s", err, out)
	}
	return bin
}

func runFrameStats(t *testing.T, bin, input string, args ...string) []string {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("framestats_test %s: %v", strings.Join(args, " "), err)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
}

func usTime(us int64) time.Time { return time.Unix(0, 0).Add(time.Duration(us) * time.Microsecond) }

// phone-webview's frame lines on a phone (45 §14.128) measure frames as
// TestWebSandboxSmooth's statsOf does in the container: the same frames
// give the same share of gaps within 1.5 refresh periods, median, 95th
// percentile and worst gap, and frames a second.
func TestWebFrameStats(t *testing.T) {
	bin := buildFrameStats(t)
	type frames struct {
		from, to int64
		ts       []int64
	}
	even := func(start, gap int64, n int) []int64 {
		ts := make([]int64, n)
		for k := range ts {
			ts[k] = start + gap*int64(k)
		}
		return ts
	}
	cases := []frames{
		{1000000, 2000000, nil},
		{1000000, 2000000, []int64{1500000}},
		{1000000, 1000000, []int64{1000000}},
		{1000000, 1050000, []int64{1010000, 1034999}}, // a gap of 24.999 ms: within 1.5 refresh periods
		{1000000, 1050000, []int64{1010000, 1035000}}, // 25 ms: a stutter
		{1000000, 3001000, even(1001000, 16667, 120)},
		{1000000, 61000000, even(1000000, 16667, 3600)},
	}
	rnd := rand.New(rand.NewSource(1))
	for k := 0; k < 300; k++ {
		n := rnd.Intn(400)
		if k%100 == 0 {
			n = 3600
		}
		from := 1 + rnd.Int63n(1e12)
		at := from + rnd.Int63n(200000)
		ts := make([]int64, n)
		for i := range ts {
			switch d := rnd.Intn(20); {
			case d == 0:
				at += 16667 * (2 + rnd.Int63n(4))
			case d == 1:
				at += rnd.Int63n(2000000)
			case d == 2:
				at += 24999 + rnd.Int63n(2)
			default:
				at += 16667 + rnd.Int63n(3000) - 1500
			}
			ts[i] = at
		}
		cases = append(cases, frames{from, at + rnd.Int63n(300000), ts})
	}
	var in strings.Builder
	for _, c := range cases {
		fmt.Fprintf(&in, "%d %d", c.from, c.to)
		for _, x := range c.ts {
			fmt.Fprintf(&in, " %d", x)
		}
		in.WriteByte('\n')
	}
	lines := runFrameStats(t, bin, in.String(), "stats")
	if len(lines) != len(cases) {
		t.Fatalf("framestats_test stats: %d lines for %d cases", len(lines), len(cases))
	}
	same := func(a, b float64) bool {
		return a == b || math.IsNaN(a) && math.IsNaN(b) || math.Abs(a-b) <= 1e-12*math.Max(math.Abs(a), math.Abs(b))
	}
	for k, c := range cases {
		ts := make([]time.Time, len(c.ts))
		for i, x := range c.ts {
			ts[i] = usTime(x)
		}
		want := statsOf(ts, usTime(c.from), usTime(c.to), vsync)
		f := strings.Fields(lines[k])
		if len(f) != 6 {
			t.Fatalf("case %d: %q", k, lines[k])
		}
		var got frameStats
		var err [6]error
		got.n, err[0] = strconv.Atoi(f[0])
		got.fps, err[1] = strconv.ParseFloat(f[1], 64)
		got.within, err[2] = strconv.ParseFloat(f[2], 64)
		for i, d := range []*time.Duration{&got.p50, &got.p95, &got.worst} {
			var us int64
			us, err[3+i] = strconv.ParseInt(f[3+i], 10, 64)
			*d = time.Duration(us) * time.Microsecond
		}
		if e := slices.IndexFunc(err[:], func(e error) bool { return e != nil }); e >= 0 {
			t.Fatalf("case %d: %q: %v", k, lines[k], err[e])
		}
		if got.n != want.n || !same(got.fps, want.fps) || got.within != want.within || got.p50 != want.p50 || got.p95 != want.p95 || got.worst != want.worst {
			t.Errorf("case %d (%d frames): framestats.h %+v, statsOf %+v", k, len(c.ts), got, want)
		}
	}
	if !strings.HasPrefix(lines[3], "2 ") || strings.Fields(lines[3])[2] != "100" || strings.Fields(lines[4])[2] != "0" {
		t.Errorf("a gap of 24.999 ms is within 1.5 refresh periods, one of 25 ms not: %q, %q", lines[3], lines[4])
	}
}

// What phone-webview writes as a view's frames come: a burst after input
// ends a quarter of a second after the last input once that has had its
// frame (5 s at most); one without input after 3 s without a frame, at a
// minute, or at 3600 frames; input ends a burst without input; a lone frame
// without input, or input with no frame, writes nothing. A frame handed
// over in its buffer is no copy: the copy a frame is of those copied, and
// a burst of frames all handed over copied nothing.
func TestWebFrameBursts(t *testing.T) {
	bin := buildFrameStats(t)
	var ev []string
	// A fling: a step every 16 ms, its frame 9 ms after it, but the 11th's
	// 40 ms after it, the two steps that came meanwhile with none of their own.
	const t0 = 1000000
	var frames []int64
	for k := int64(0); k < 30; k++ {
		ev = append(ev, fmt.Sprintf("i %d", t0+16000*k))
		switch k {
		case 10, 11:
		case 12:
			frames = append(frames, t0+200000)
			ev = append(ev, fmt.Sprintf("f %d 2500", t0+200000))
		default:
			frames = append(frames, t0+16000*k+9000)
			ev = append(ev, fmt.Sprintf("f %d 2500", t0+16000*k+9000))
		}
	}
	ev = append(ev, "d", "t 1713999", "t 1714000")
	ts := make([]time.Time, len(frames))
	for i, x := range frames {
		ts[i] = usTime(x)
	}
	s := statsOf(ts, usTime(t0), ts[len(ts)-1], vsync)
	ms := func(d time.Duration) float64 { return float64(d) / 1e6 }
	fling := fmt.Sprintf("after input, 28 frames in 0.47 s: %.1f a second, %.1f%% of gaps within 1.5 refresh periods (25 ms), median %.1f ms, 95th %.1f ms, worst %.1f ms; "+
		"input to the next frame: median 9.0 ms, worst 40.0 ms of 28; copy 2.5 ms a frame", s.fps, s.within, ms(s.p50), ms(s.p95), ms(s.worst))
	ev = append(ev,
		// A key, its frame 80 ms after it.
		"i 10000000", "f 10080000 3000", "d", "t 10250000",
		// A key with no frame: nothing, 5 s after it. Then a key whose
		// frame came 400 ms after it.
		"i 20000000", "t 20250000", "d", "t 25000000", "d", "i 30000000", "f 30400000 1000",
		// An animation, a key during it, the key's frame.
		"f 40000000 1000", "f 40016667 1000", "f 40033334 1000", "i 40040000", "f 40050000 2000", "t 40290000")
	// A page that changes twice a second, 65 s, the view then freed.
	for k := int64(0); k <= 130; k++ {
		ev = append(ev, fmt.Sprintf("f %d 1000", 100000000+500000*k))
	}
	ev = append(ev, "e",
		// A lone frame.
		"f 200000000 1000", "t 203000000", "d")
	// A minute and a frame at 60 a second.
	for k := int64(0); k <= 3600; k++ {
		ev = append(ev, fmt.Sprintf("f %d 1000", 300000000+16667*k))
	}
	ev = append(ev, "e",
		// A key, its frame handed over in its buffer.
		"i 400000000", "f 400080000 0 h", "t 400250000",
		// An animation of three frames, one copied: of the two handed
		// over, one copied all the same (PHONE_WEBVIEW_DEBUG's
		// handover-copy), which is no copy of the burst's.
		"f 500000000 0 h", "f 500016667 3000", "f 500033334 4000 h", "t 503033334")
	got := runFrameStats(t, bin, strings.Join(ev, "\n")+"\n", "burst")
	want := []string{
		"end 1714000",
		fling,
		"end 10250000",
		"after input, 1 frame in 0.08 s; input to the next frame: median 80.0 ms, worst 80.0 ms of 1; copy 3.0 ms a frame",
		"end 25000000",
		"none",
		"after input, 1 frame in 0.40 s; input to the next frame: median 400.0 ms, worst 400.0 ms of 1; copy 1.0 ms a frame",
		"without input, 3 frames in 0.03 s: 60.0 a second, 100.0% of gaps within 1.5 refresh periods (25 ms), median 16.7 ms, 95th 16.7 ms, worst 16.7 ms; copy 1.0 ms a frame",
		"after input, 1 frame in 0.01 s; input to the next frame: median 10.0 ms, worst 10.0 ms of 1; copy 2.0 ms a frame",
		"without input, 121 frames in 60.00 s: 2.0 a second, 0.0% of gaps within 1.5 refresh periods (25 ms), median 500.0 ms, 95th 500.0 ms, worst 500.0 ms; copy 1.0 ms a frame",
		"without input, 10 frames in 4.50 s: 2.0 a second, 0.0% of gaps within 1.5 refresh periods (25 ms), median 500.0 ms, 95th 500.0 ms, worst 500.0 ms; copy 1.0 ms a frame",
		"none",
		"without input, 3600 frames in 59.98 s: 60.0 a second, 100.0% of gaps within 1.5 refresh periods (25 ms), median 16.7 ms, 95th 16.7 ms, worst 16.7 ms; copy 1.0 ms a frame",
		"after input, 1 frame in 0.08 s; input to the next frame: median 80.0 ms, worst 80.0 ms of 1; nothing copied",
		"way handed over",
		"without input, 3 frames in 0.03 s: 60.0 a second, 100.0% of gaps within 1.5 refresh periods (25 ms), median 16.7 ms, 95th 16.7 ms, worst 16.7 ms; copy 3.0 ms a frame",
		"way 2 of 3 handed over",
	}
	if !slices.Equal(got, want) {
		t.Errorf("framestats_test burst:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if s.within >= 100 || s.worst != 47*time.Millisecond {
		t.Errorf("the fling's late frame is no stutter: %v", s)
	}
}

type procEntry struct {
	comm  string
	ppid  int
	fds   map[string]string // fd -> what it is
	info  map[string]string // fd -> its fdinfo
	nofds bool              // fd/ cannot be listed
}

// fakeProcRoot is a /proc of these processes.
func fakeProcRoot(t *testing.T, procs map[int]procEntry) string {
	t.Helper()
	root := t.TempDir()
	for pid, p := range procs {
		dir := filepath.Join(root, strconv.Itoa(pid))
		for _, d := range []string{dir, filepath.Join(dir, "fdinfo")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		stat := fmt.Sprintf("%d (%s) S %d %d %d 0 -1 4194560 1200 0 0 0 31 9 0 0 20 0 9 0 812 1500000000 30000\n", pid, p.comm, p.ppid, pid, pid)
		if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644); err != nil {
			t.Fatal(err)
		}
		if p.nofds {
			if err := os.WriteFile(filepath.Join(dir, "fd"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.Mkdir(filepath.Join(dir, "fd"), 0o755); err != nil {
			t.Fatal(err)
		}
		for fd, target := range p.fds {
			if err := os.Symlink(target, filepath.Join(dir, "fd", fd)); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "fdinfo", fd), []byte("pos:\t0\nflags:\t02100002\nmnt_id:\t26\nino:\t1037\n"+p.info[fd]), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return root
}

// msmInfo is the fdinfo of a GPU device the msm driver (the 6T's Adreno
// 630) counts GPU time on.
func msmInfo(client int, ns int64) string {
	return fmt.Sprintf("drm-driver:\tmsm\ndrm-client-id:\t%d\ndrm-pdev:\t5000000.gpu\ndrm-engine-gpu:\t%d ns\ndrm-engine-capacity-gpu:\t5000000000\ndrm-cycles-gpu:\t81234567\ndrm-maxfreq-gpu:\t710000000 Hz\ndrm-total-memory:\t24 MiB\n",
		client, ns)
}

// Each frame line says what composed the pages (45 §14.128): the GPU when
// one of phone-webview's processes has a GPU device open and has used it,
// its time counted once a client however many descriptors it has; the
// CPU when none has one open or none has used it; not known where that
// cannot be told. Only phone-webview's own processes count.
func TestWebFrameGPU(t *testing.T) {
	bin := buildFrameStats(t)
	webview := procEntry{comm: "phone-webview", ppid: 0, fds: map[string]string{"0": "/dev/null"}}
	network := procEntry{comm: "WPENetworkProce", ppid: 1, fds: map[string]string{"0": "/dev/null", "9": "socket:[4401]"}}
	odd := procEntry{comm: "a) S 1 (b", ppid: 2, fds: map[string]string{"0": "/dev/null"}}
	other := procEntry{comm: "phone-paint", ppid: 2, fds: map[string]string{"5": "/dev/dri/renderD128"}, info: map[string]string{"5": msmInfo(1, 999000000000)}}
	web := func(fds, info map[string]string) procEntry {
		fds["0"], fds["3"], fds["4"] = "/dev/null", "socket:[4400]", "/memfd:phone-webview (deleted)"
		return procEntry{comm: "WPEWebProcess", ppid: 1, fds: fds, info: info}
	}
	missing := filepath.Join(t.TempDir(), "nothing")
	for _, c := range []struct {
		what  string
		procs map[int]procEntry
		want  string
	}{
		{"no web process", map[int]procEntry{1: webview, 9: other, 10: odd}, "composed on: not known (no web process)"},
		{"no device", map[int]procEntry{1: webview, 7: web(map[string]string{}, nil), 8: network, 10: odd, 9: other},
			"composed on the CPU: no web process has a GPU device open"},
		{"the GPU used", map[int]procEntry{1: webview, 8: network, 9: other, 7: web(
			map[string]string{"5": "/dev/dri/renderD128", "6": "/dev/dri/renderD128", "11": "/dev/dri/renderD128"},
			map[string]string{"5": msmInfo(4, 1520000000), "6": msmInfo(4, 1520000000), "11": msmInfo(6, 480999999)})},
			"composed on the GPU: WPEWebProcess 7 has /dev/dri/renderD128 open (msm, 2000 ms of GPU time so far)"},
		{"the GPU open, not used", map[int]procEntry{1: webview, 7: web(map[string]string{"5": "/dev/dri/renderD128"}, map[string]string{"5": msmInfo(4, 0)})},
			"composed on the CPU: WPEWebProcess 7 has /dev/dri/renderD128 open (msm, no GPU time so far)"},
		{"a driver that counts no time", map[int]procEntry{1: webview, 7: web(map[string]string{"5": "/dev/dri/card0"}, map[string]string{"5": "drm-driver:\tvc4\n"})},
			"composed on: not known (WPEWebProcess 7 has /dev/dri/card0 open (vc4), which counts no GPU time)"},
		{"descriptors not listed", map[int]procEntry{1: webview, 7: {comm: "WPEWebProcess", ppid: 1, nofds: true}},
			"composed on: not known (PROC/7/fd: Not a directory)"},
	} {
		root := fakeProcRoot(t, c.procs)
		got := runFrameStats(t, bin, "", "gpu", root, "1")
		if want := strings.ReplaceAll(c.want, "PROC", root); len(got) != 1 || got[0] != want {
			t.Errorf("%s: %q, want %q", c.what, got, want)
		}
	}
	if got := runFrameStats(t, bin, "", "gpu", missing, "1"); len(got) != 1 || got[0] != "composed on: not known ("+missing+": No such file or directory)" {
		t.Errorf("no /proc: %q", got)
	}
}

// Frames by DMA-BUF (webview/gpu.h) can only have been drawn on the GPU:
// with a device open the line says so whatever its driver counts
// (virtio_gpu, QEMU's, counts no time), with the time where it does, and
// how the frames went on: handed over in their buffers, copied into the
// surface, or so many of them handed over.
func TestWebFrameGPUDmabuf(t *testing.T) {
	bin := buildFrameStats(t)
	webview := procEntry{comm: "phone-webview", ppid: 0, fds: map[string]string{"0": "/dev/null"}}
	web := func(fds, info map[string]string) procEntry {
		fds["0"], fds["3"] = "/dev/null", "socket:[4400]"
		return procEntry{comm: "WPEWebProcess", ppid: 1, fds: fds, info: info}
	}
	render := map[string]string{"5": "/dev/dri/renderD128"}
	for _, c := range []struct {
		what, way string
		procs     map[int]procEntry
		want      string
	}{
		{"msm counting", "handed over", map[int]procEntry{1: webview, 7: web(render, map[string]string{"5": msmInfo(4, 1520000000)})},
			"composed on the GPU (frames by DMA-BUF), handed over: WPEWebProcess 7 has /dev/dri/renderD128 open (msm, 1520 ms of GPU time so far)"},
		{"msm, no time yet", "copied", map[int]procEntry{1: webview, 7: web(map[string]string{"5": "/dev/dri/renderD128"}, map[string]string{"5": msmInfo(4, 0)})},
			"composed on the GPU (frames by DMA-BUF), copied: WPEWebProcess 7 has /dev/dri/renderD128 open (msm, 0 ms of GPU time so far)"},
		{"virtio_gpu", "2 of 3 handed over", map[int]procEntry{1: webview, 7: web(map[string]string{"5": "/dev/dri/renderD128"}, map[string]string{"5": "drm-driver:\tvirtio_gpu\ndrm-client-id:\t3\n"})},
			"composed on the GPU (frames by DMA-BUF), 2 of 3 handed over: WPEWebProcess 7 has /dev/dri/renderD128 open (virtio_gpu, which counts no GPU time)"},
		{"no device", "copied", map[int]procEntry{1: webview, 7: web(map[string]string{}, nil)},
			"composed on: not known (frames by DMA-BUF, copied, but no web process has a GPU device open)"},
		{"no web process", "handed over", map[int]procEntry{1: webview}, "composed on: not known (no web process)"},
	} {
		got := runFrameStats(t, bin, "", "gpu", fakeProcRoot(t, c.procs), "1", c.way)
		if len(got) != 1 || got[0] != c.want {
			t.Errorf("%s: %q, want %q", c.what, got, c.want)
		}
	}
}
