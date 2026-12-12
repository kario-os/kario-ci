package shell

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/tools/prebuilt"
)

// msmFdinfo is an msm DRM file's fdinfo as the 6T's kernel writes it
// (msm_gpu_show_fdinfo): its client's busy time on the GPU, its cycles,
// the fastest clock, its memory.
func msmFdinfo(client int, ns, cycles uint64) string {
	return fmt.Sprintf("pos:\t0\nflags:\t02100002\nmnt_id:\t24\nino:\t1063\ndrm-driver:\tmsm\ndrm-client-id:\t%d\ndrm-pdev:\tae00000.display-subsystem\n"+
		"drm-engine-gpu:\t%d ns\ndrm-cycles-gpu:\t%d\ndrm-maxfreq-gpu:\t710000000 Hz\ndrm-total-memory:\t40960 KiB\ndrm-resident-memory:\t40960 KiB\n", client, ns, cycles)
}

// fdinfoDir is a process's fdinfo directory of files (name: text).
func fdinfoDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The kernel's count of the renderer's GPU use is each engine's busy time
// and cycles summed over its clients: a descriptor duplicated (Mesa's of
// the card it is given) counts once, files of no DRM node and an engine's
// capacity not at all.
func TestGPUTimeSumsTheRenderersClientsOnce(t *testing.T) {
	dir := fdinfoDir(t, map[string]string{
		"0": "pos:\t0\nflags:\t02\nmnt_id:\t25\nino:\t4\n",
		"5": msmFdinfo(7, 3_210_000_000, 1_300_000_000),
		// Its duplicate, read a little later.
		"9":  msmFdinfo(7, 3_210_500_000, 1_300_200_000),
		"11": msmFdinfo(8, 500_000_000, 200_000_000) + "drm-engine-capacity-gpu:\t1\n",
	})
	got, ok, err := readGPUTime(dir)
	want := gpuTime{Drivers: []string{"msm"}, Clients: 2, Engines: map[string]uint64{"gpu": 3_710_500_000}, Cycles: map[string]uint64{"gpu": 1_500_200_000}}
	if err != nil || !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v (%v, %v), want %+v", got, ok, err, want)
	}
	// Headless, or on a kernel before 5.19, no file says it is a DRM
	// node's: no GPU time. A process gone is an error.
	if got, ok, err := readGPUTime(fdinfoDir(t, map[string]string{"0": "pos:\t0\nflags:\t02\n"})); ok || err != nil {
		t.Errorf("no DRM file: %+v (%v, %v)", got, ok, err)
	}
	if _, _, err := readGPUTime(filepath.Join(dir, "gone")); err == nil {
		t.Error("no error for a process gone")
	}
}

// sentSince is what the Shell sent from line n on.
func (w *sentLines) sentSince(n int) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.lines[n:]...)
}

// The renderer's numbers carry the kernel's count of its GPU's time (it
// cannot read its own /proc in its sandbox): the Shell's stats has it,
// asked for by phone-shell --dump or by the renderer when its sequence
// played out; a renderer of no DRM file gets none.
func TestStatsCarryTheRenderersGPUTime(t *testing.T) {
	c := loopCore(t, t.TempDir())
	g, w, out := latencyGUI(t, c)
	g.fdinfo = fdinfoDir(t, map[string]string{"5": msmFdinfo(7, 2_500_000_000, 1_000_000_000)})
	stats := func(what string, ask func()) map[string]any {
		t.Helper()
		n := w.count()
		ask()
		for end := time.Now().Add(raceScale * 10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			for _, l := range w.sentSince(n) {
				var m map[string]any
				if json.Unmarshal([]byte(l), &m) == nil && m["t"] == "stats" {
					return m
				}
			}
		}
		t.Fatalf("%s: no stats sent", what)
		return nil
	}
	want := map[string]any{"drivers": []any{"msm"}, "clients": 1.0, "engines": map[string]any{"gpu": 2.5e9}, "cycles": map[string]any{"gpu": 1e9}}
	if m := stats("the renderer's own", func() { say(t, out, map[string]any{"t": "stats"}) }); !reflect.DeepEqual(m["gpu"], want) {
		t.Errorf("the renderer's own: gpu %v, want %v", m["gpu"], want)
	}
	if m := stats("the dump's", func() { _ = c.onLoop(c.WriteDump) }); !reflect.DeepEqual(m["gpu"], want) {
		t.Errorf("the dump's: gpu %v, want %v", m["gpu"], want)
	}
	g.fdinfo = fdinfoDir(t, map[string]string{"0": "pos:\t0\n"})
	if m := stats("headless", func() { say(t, out, map[string]any{"t": "stats"}) }); m["gpu"] != nil {
		t.Errorf("headless: gpu %v", m["gpu"])
	}
}

// A renderer the Shell starts is told in hello that its own stats is
// answered (gpu_time), and is: from its process's fdinfo, which here has
// no DRM file, so the answer has no gpu.
func TestTheRenderersOwnStatsIsAnswered(t *testing.T) {
	c := loopCore(t, t.TempDir())
	dir := t.TempDir()
	hello, got, renderer := filepath.Join(dir, "hello.json"), filepath.Join(dir, "got.json"), filepath.Join(dir, "renderer")
	// It asks once the Shell has it (the rate the test sends after the
	// start): the Shell answers a renderer that said latency.
	script := "#!/bin/sh\nread hello\necho \"$hello\" > " + hello + "\n" +
		"echo '{\"t\":\"ready\",\"proto\":\"phone.frame/1\",\"renderer\":{\"name\":\"x\"},\"features\":[\"latency\"]}'\n" +
		"while read l; do case $l in *'\"t\":\"rate\"'*) echo '{\"t\":\"stats\"}' ;; *'\"t\":\"stats\"'*) echo \"$l\" > " + got + " ;; esac; done\n"
	if err := os.WriteFile(renderer, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	dev, _ := DeviceByID("bar-t9")
	var g *GUI
	if err := c.onLoop(func() (err error) { g, err = StartGUI(c, renderer, dev); return err }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.onLoop(func() error { g.Close(); return nil }) })
	_ = c.onLoop(func() error { g.Rate(60); return nil })
	var h struct {
		Stats   string
		GPUTime bool `json:"gpu_time"`
	}
	raw, _ := os.ReadFile(hello)
	if err := json.Unmarshal(raw, &h); err != nil || h.Stats == "" || !h.GPUTime {
		t.Fatalf("hello %s (%v)", raw, err)
	}
	var m map[string]any
	for end := time.Now().Add(raceScale * 10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		raw, _ = os.ReadFile(got)
		if m = nil; json.Unmarshal(raw, &m) == nil && m["t"] == "stats" {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("its stats was not answered: %q", raw)
		}
	}
	if m["gpu"] != nil || !strings.HasSuffix(g.fdinfo, "/fdinfo") {
		t.Errorf("answered %v, from %s", m, g.fdinfo)
	}
}

// The answer is the loop's to write, as every message to the renderer is
// (a write it has not taken is what its watchdog reads, paintwatch.go):
// the renderer's "stats" waits while the loop is busy.
func TestTheRenderersStatsIsAnsweredByTheLoop(t *testing.T) {
	c := loopCore(t, t.TempDir())
	dir := t.TempDir()
	asked, got, renderer := filepath.Join(dir, "asked"), filepath.Join(dir, "got.json"), filepath.Join(dir, "renderer")
	script := "#!/bin/sh\nread hello\n" +
		"echo '{\"t\":\"ready\",\"proto\":\"phone.frame/1\",\"renderer\":{\"name\":\"x\"},\"features\":[\"latency\"]}'\n" +
		"while read l; do case $l in *'\"t\":\"rate\"'*) echo '{\"t\":\"stats\"}'; : > " + asked + " ;; *'\"t\":\"stats\"'*) echo \"$l\" > " + got + " ;; esac; done\n"
	if err := os.WriteFile(renderer, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	dev, _ := DeviceByID("bar-t9")
	var g *GUI
	if err := c.onLoop(func() (err error) { g, err = StartGUI(c, renderer, dev); return err }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.onLoop(func() error { g.Close(); return nil }) })
	var early bool
	if err := c.onLoop(func() error {
		g.Rate(60)
		for end := time.Now().Add(raceScale * 10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(asked); err == nil {
				break
			}
			if time.Now().After(end) {
				return fmt.Errorf("the renderer did not ask")
			}
		}
		time.Sleep(raceScale * 500 * time.Millisecond)
		_, err := os.Stat(got)
		early = err == nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if early {
		t.Fatal("its stats was answered while the loop was busy")
	}
	for end := time.Now().Add(raceScale * 10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(got); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("its stats was not answered once the loop was free")
		}
	}
}

// The whole way on phone-paint (built here: make paint; skipped without
// it): at the end of its sequence (PHONE_PAINT_PLAY) the renderer asks,
// the Shell reads its fdinfo (a 6T's, put in /proc's place) and answers,
// and the numbers it writes then have the GPU's time, which phone-paint
// --stats lays out with the run's.
func TestPlayedNumbersHaveTheGPUTimeOnPhonePaint(t *testing.T) {
	paint := prebuilt.Paint(t)
	play := filepath.Join(t.TempDir(), "gpu.play")
	if err := os.WriteFile(play, []byte("wait sys.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PHONE_PAINT_PLAY", play)
	old := procRoot
	t.Cleanup(func() { procRoot = old })
	procRoot = t.TempDir()
	dev, _ := DeviceByID("bar-t9")
	c, g, _ := paintCore(t, paint, dev)
	fdinfo := filepath.Join(procRoot, strconv.Itoa(g.Pid()), "fdinfo")
	if err := os.MkdirAll(fdinfo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fdinfo, "5"), []byte(msmFdinfo(7, 2_000_000_000, 800_000_000)), 0o644); err != nil {
		t.Fatal(err)
	}
	// Its sequence waits for this frame.
	c.Render()
	if err := g.Push(); err != nil {
		t.Fatal(err)
	}
	stats := filepath.Join(c.cfg.RunDir, PaintStatsFile)
	var s struct {
		Play    struct{ State string }
		GPUTime struct {
			S       float64
			Engines map[string]float64
			Drivers []string
		} `json:"gpu_time"`
	}
	for end := time.Now().Add(raceScale * 30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		// The test is the Shell's loop here: it runs what the reader hands
		// the loop (the answer to the renderer's "stats").
		for len(c.Events()) > 0 {
			(<-c.Events())()
		}
		raw, _ := os.ReadFile(stats)
		if json.Unmarshal(raw, &s) == nil && s.Play.State == "done" {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("no numbers of the sequence played: %s", raw)
		}
	}
	if s.GPUTime.S != 2 || s.GPUTime.Engines["gpu"] != 2 || !reflect.DeepEqual(s.GPUTime.Drivers, []string{"msm"}) {
		t.Fatalf("gpu_time %+v", s.GPUTime)
	}
	// The gate's verdict (not all measured: exit status 1) is not this test's.
	out, _ := exec.Command(paint, "--stats", stats).Output()
	if !regexp.MustCompile(`paint-stats: renderer GPU: 2\.00 s busy in [0-9.]+ s \([0-9]+% of the time; gpu 2\.00 s at 400 MHz; msm\)`).Match(out) {
		t.Errorf("phone-paint --stats:\n%s", out)
	}
}
