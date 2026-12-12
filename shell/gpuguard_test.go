package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/svc"
)

// gpuRenderer is a renderer that takes the GPU path (feature "gpu") unless
// PHONE_PAINT_GPU=0, and there does what onGPU says: "crash" after ready,
// "fail" before it, "stay" until asked to quit.
func gpuRenderer(t *testing.T, onGPU string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "gpu-"+onGPU)
	script := `#!/bin/sh
read hello
on=1
[ "$PHONE_PAINT_GPU" = 0 ] && on=0
[ $on = 1 ] && [ ` + onGPU + ` = fail ] && exit 1
f='"snap"'
[ $on = 1 ] && f='"snap","gpu"'
echo "{\"t\":\"ready\",\"proto\":\"phone.frame/1\",\"renderer\":{\"name\":\"gpu\"},\"features\":[$f]}"
[ $on = 1 ] && [ ` + onGPU + ` = crash ] && exit 1
while read l; do case $l in *'"quit"'*) exit 0 ;; esac; done
`
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func gpuCore(t *testing.T) (*Core, Device) {
	t.Helper()
	_ = os.Unsetenv("PHONE_PAINT_GPU")
	apps := t.TempDir()
	_ = os.MkdirAll(filepath.Join(apps, "x"), 0o755)
	_ = os.WriteFile(filepath.Join(apps, "x", "manifest.json"), []byte(`{"id": "com.test.x", "name": "x", "exec": "true"}`), 0o644)
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, RunDir: t.TempDir(), StateDir: t.TempDir(), Log: testLog(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	dev, _ := DeviceByID("bar-t9")
	dev.GPU = "compose"
	return c, dev
}

func waitDone(t *testing.T, g *GUI, what string) {
	t.Helper()
	select {
	case <-g.Done():
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: the renderer did not exit", what)
	}
}

func keepsOn(t *testing.T, g *GUI, what string) {
	t.Helper()
	select {
	case <-g.Done():
		t.Fatalf("%s: the renderer exited", what)
	case <-time.After(300 * time.Millisecond):
	}
}

// A renderer that dies on the GPU path (a crash in Mesa, a GPU hang) is
// started again on the CPU, and so is every one after it: the board's GPU
// path does not crash it over and over.
func TestRendererThatDiedOnTheGPUGoesToTheCPU(t *testing.T) {
	if !alone(t) {
		return
	}
	c, dev := gpuCore(t)
	w, err := WatchRenderer(c, dev, gpuRenderer(t, "crash"), "")
	if err != nil {
		t.Fatal(err)
	}
	if !w.G.Info().Has("gpu") {
		t.Fatal("the first renderer is not on the GPU path")
	}
	waitDone(t, w.G, "on the GPU path")
	if err := w.Restart(); err != nil {
		t.Fatal(err)
	}
	if w.G.Info().Has("gpu") || c.gpuOff() == "" {
		t.Fatalf("started again on the GPU path it died on (off: %q)", c.gpuOff())
	}
	keepsOn(t, w.G, "on the CPU")
	w.G.Close()
}

// A renderer asked for the GPU path that exits before it is ready (Mesa
// crashing in eglInitialize, seccomp killing it) is started on the CPU;
// on a board without the GPU path nothing is tried twice.
func TestRendererThatCannotStartOnTheGPUStartsOnTheCPU(t *testing.T) {
	if !alone(t) {
		return
	}
	c, dev := gpuCore(t)
	r := gpuRenderer(t, "fail")
	w, err := WatchRenderer(c, dev, r, "")
	if err != nil {
		t.Fatalf("no renderer: %v", err)
	}
	if w.G.Info().Has("gpu") || c.gpuOff() == "" {
		t.Fatalf("on the GPU path (off: %q)", c.gpuOff())
	}
	keepsOn(t, w.G, "on the CPU")
	w.G.Close()

	// PHONE_PAINT_GPU=1 asks for it on a board without it: the same.
	c2, cpu := gpuCore(t)
	cpu.GPU = ""
	t.Setenv("PHONE_PAINT_GPU", "1")
	w, err = WatchRenderer(c2, cpu, r, "")
	if err != nil || w.G.Info().Has("gpu") || c2.gpuOff() == "" {
		t.Fatalf("PHONE_PAINT_GPU=1: %v, off %q", err, c2.gpuOff())
	}
	w.G.Close()
	_ = os.Unsetenv("PHONE_PAINT_GPU")

	c3, _ := gpuCore(t)
	if _, err := WatchRenderer(c3, cpu, r+".missing", ""); err == nil || c3.gpuOff() != "" {
		t.Fatalf("a board without the GPU path: %v, off %q", err, c3.gpuOff())
	}
}

// While displayd's thermal cap is in force the renderer draws on the CPU,
// started again for it (no crash counted); once the cap has gone it takes
// the GPU path again.
func TestHeatMovesTheRendererOffTheGPU(t *testing.T) {
	if !alone(t) {
		return
	}
	c, dev := gpuCore(t)
	w, err := WatchRenderer(c, dev, gpuRenderer(t, "stay"), "")
	if err != nil {
		t.Fatal(err)
	}
	if !w.G.Info().Has("gpu") {
		t.Fatal("not on the GPU path")
	}
	c.displayRate(svc.DisplayStatus{Seq: 1, Hz: 60, Want: 60, Reason: "idle"})
	keepsOn(t, w.G, "cool")
	c.displayRate(svc.DisplayStatus{Seq: 2, Hz: 60, Want: 60, Reason: "idle", Caps: map[string]int{svc.DisplayCapThermal: 60}})
	waitDone(t, w.G, "hot")
	if err := w.Restart(); err != nil {
		t.Fatal(err)
	}
	if w.G.Info().Has("gpu") {
		t.Fatal("hot and still on the GPU path")
	}
	// The state held while displayd is reconnecting says nothing of heat.
	c.displayRate(svc.DisplayStatus{})
	c.displayRate(svc.DisplayStatus{Seq: 3, Hz: 60, Want: 60, Reason: "idle", Caps: map[string]int{svc.DisplayCapThermal: 60}})
	keepsOn(t, w.G, "still hot")
	c.displayRate(svc.DisplayStatus{Seq: 4, Hz: 60, Want: 60, Reason: "idle"})
	waitDone(t, w.G, "cooled")
	if err := w.Restart(); err != nil {
		t.Fatal(err)
	}
	if !w.G.Info().Has("gpu") || len(w.crashes) != 0 || c.gpu.failed != "" {
		t.Fatalf("cooled: gpu %v, %d crashes, failed %q", w.G.Info().Has("gpu"), len(w.crashes), c.gpu.failed)
	}
	w.G.Close()
}

// No board names its zones to displayd: the Shell's own level, from the
// zones it sorts by kind (the 6T's gpu-top-thermal, bq27411-0), moves the
// renderer off the GPU path too, and back once under hot.
func TestShellsHeatMovesTheRendererOffTheGPU(t *testing.T) {
	if !alone(t) {
		return
	}
	c, dev := gpuCore(t)
	w, err := WatchRenderer(c, dev, gpuRenderer(t, "stay"), "")
	if err != nil {
		t.Fatal(err)
	}
	if !w.G.Info().Has("gpu") {
		t.Fatal("not on the GPU path")
	}
	c.displayRate(svc.DisplayStatus{Seq: 1, Hz: 60, Want: 60, Reason: "idle"})
	if err := c.SetThermal("gpu-top-thermal", 85); err != nil {
		t.Fatal(err)
	}
	keepsOn(t, w.G, "warm")
	if err := c.SetThermal("gpu-top-thermal", 91); err != nil {
		t.Fatal(err)
	}
	waitDone(t, w.G, "hot")
	if err := w.Restart(); err != nil {
		t.Fatal(err)
	}
	if w.G.Info().Has("gpu") || !strings.Contains(c.gpuOff(), "gpu-top-thermal") {
		t.Fatalf("hot: gpu %v, off %q", w.G.Info().Has("gpu"), c.gpuOff())
	}
	// displayd's answer to the Shell's own cap is no word of displayd's heat.
	c.displayRate(svc.DisplayStatus{Seq: 2, Hz: 60, Want: 60, Reason: "idle", Caps: map[string]int{svc.DisplayCapHeat: 60}})
	keepsOn(t, w.G, "still hot")
	if err := c.SetThermal("gpu-top-thermal", 86); err != nil {
		t.Fatal(err)
	}
	waitDone(t, w.G, "warm again")
	if err := w.Restart(); err != nil {
		t.Fatal(err)
	}
	if !w.G.Info().Has("gpu") || len(w.crashes) != 0 || c.gpu.failed != "" || c.ThermalLevel() != "warm" {
		t.Fatalf("warm again: gpu %v, %d crashes, failed %q, level %s", w.G.Info().Has("gpu"), len(w.crashes), c.gpu.failed, c.ThermalLevel())
	}
	w.G.Close()
}
