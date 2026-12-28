package shell

import (
	"os"
	"strings"

	"github.com/kario-os/kario/svc"
)

// gpuGuard keeps the pixel renderer off its GPU path (42-gpu-rendering.md
// §11) where the renderer cannot fall back by itself: for the rest of the
// session once a renderer died on that path, or exited while starting with
// it asked for (a crash in Mesa, a seccomp kill, a GPU hang the Shell had
// to end); and while the phone is hot: displayd's thermal cap is in force
// or the Shell's own level is hot (thermal.go). The renderers started then
// get PHONE_PAINT_GPU=0, which wins over the board's paint_gpu and an
// environment's own.
type gpuGuard struct {
	// failed: why the GPU path failed this session ("" while it has not).
	failed string
	// capped: displayd's thermal cap is in force.
	capped bool
	// hot: why the phone is hot (gpuHeat), "" while it is not.
	hot string
	// recycled: the renderer was asked to start again on the CPU for the
	// heat, and goes back to the GPU path when it is gone.
	recycled bool
}

const gpuOffEnv = "PHONE_PAINT_GPU=0"

// gpuOff is why the renderers started now draw on the CPU, "" when they
// may take the GPU path.
func (c *Core) gpuOff() string {
	switch {
	case c.gpu.failed != "":
		return c.gpu.failed
	case c.gpu.hot != "":
		return "the phone is hot (" + c.gpu.hot + ")"
	}
	return ""
}

// rendererEnv is the environment a pixel renderer starts in: the language
// and time zone in force, and the GPU path off while gpuOff says so.
func (c *Core) rendererEnv() []string {
	env := c.procEnv(os.Environ())
	if c.gpuOff() == "" {
		return env
	}
	return onCPU(env)
}

// onCPU is env with the GPU path off.
func onCPU(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, "PHONE_PAINT_GPU=") {
			out = append(out, kv)
		}
	}
	return append(out, gpuOffEnv)
}

// gpuAsked: a renderer started now would take the GPU path, by
// PHONE_PAINT_GPU in env (the last one, as getenv) or else the board's.
func gpuAsked(dev Device, env []string) bool {
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], "PHONE_PAINT_GPU="); ok {
			return v == "1" || v == "raster" || v == "soft"
		}
	}
	return dev.GPU == "compose" || dev.GPU == "raster"
}

// gpuFailed turns the GPU path off for the session; it says why once.
func (c *Core) gpuFailed(why string) {
	if c.gpu.failed != "" {
		return
	}
	c.gpu.failed = why
	c.log.Printf("renderer: %s; the renderers from now on draw on the CPU", why)
}

// gpuThermal follows displayd's thermal cap (gpuHeat). The empty state
// held from a (re)connection until displayd answers says nothing of the
// heat.
func (c *Core) gpuThermal(st svc.DisplayStatus) {
	if st.Want != 0 {
		c.gpu.capped = st.Caps[svc.DisplayCapThermal] > 0
	}
	c.gpuHeat()
}

// gpuHeat: while the phone is hot, by displayd's thermal cap (its
// --thermal-zones, which no board passes) or by the Shell's own level (the
// zones it sorts by kind, the 6T's among them), the renderer on the GPU
// path starts again on the CPU, and the one started so takes the GPU path
// again once neither says so.
func (c *Core) gpuHeat() {
	hot := ""
	switch {
	case c.gpu.capped:
		hot = "displayd's thermal cap"
	case c.thermalHot():
		hot = "thermal level " + c.thermal.level.String() + ": " + c.thermal.top.Type
	}
	was := c.gpu.hot
	c.gpu.hot = hot
	if (hot == "") == (was == "") {
		return
	}
	g := c.gui
	switch {
	case g == nil:
	case hot != "" && g.info.Has("gpu"):
		c.log.Printf("renderer: the phone is hot; starting it again on the CPU (%s)", hot)
		c.gpu.recycled = true
		g.Recycle()
	case hot == "" && c.gpu.recycled:
		c.gpu.recycled = false
		if c.gpu.failed == "" {
			c.log.Printf("renderer: the phone cooled down; starting it again on the GPU path")
			g.Recycle()
		}
	}
}
