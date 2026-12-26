package shell

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// gpuTime is what the kernel counts of a process's GPU use in its DRM
// files' fdinfo (drm-usage-stats, kernels since 5.19): the drivers, the
// clients (one an open of a DRM node: a descriptor duplicated, as Mesa
// does the one it is given, is the same client), and each engine's busy
// time (ns) and cycles summed over the clients. The renderer cannot read
// its own /proc in its sandbox; the Shell, its parent and root, reads it
// for the renderer's numbers (23-renderer-protocol.md §3.1).
type gpuTime struct {
	Drivers []string          `json:"drivers"`
	Clients int               `json:"clients"`
	Engines map[string]uint64 `json:"engines"`
	Cycles  map[string]uint64 `json:"cycles,omitempty"`
}

// readGPUTime reads a process's fdinfo directory; false when none of its
// files is a DRM node's.
func readGPUTime(dir string) (gpuTime, bool, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return gpuTime{}, false, err
	}
	type client struct{ pdev, id string }
	engines := map[client]map[string]uint64{}
	cycles := map[client]map[string]uint64{}
	var drivers []string
	for _, e := range ents {
		// A file closed meanwhile is gone.
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		f := map[string]string{}
		for _, line := range strings.Split(string(raw), "\n") {
			if k, v, ok := strings.Cut(line, ":"); ok && strings.HasPrefix(k, "drm-") {
				f[k] = strings.TrimSpace(v)
			}
		}
		if f["drm-driver"] == "" {
			continue
		}
		if !slices.Contains(drivers, f["drm-driver"]) {
			drivers = append(drivers, f["drm-driver"])
		}
		cl := client{f["drm-pdev"], f["drm-client-id"]}
		if cl.id == "" {
			cl.id = "fd " + e.Name()
		}
		if engines[cl] == nil {
			engines[cl], cycles[cl] = map[string]uint64{}, map[string]uint64{}
		}
		for k, v := range f {
			n, _, _ := strings.Cut(v, " ")
			u, err := strconv.ParseUint(n, 10, 64)
			if err != nil {
				continue
			}
			if name, ok := strings.CutPrefix(k, "drm-engine-"); ok && !strings.HasPrefix(name, "capacity-") {
				engines[cl][name] = max(engines[cl][name], u)
			} else if name, ok := strings.CutPrefix(k, "drm-cycles-"); ok {
				cycles[cl][name] = max(cycles[cl][name], u)
			}
		}
	}
	if len(drivers) == 0 {
		return gpuTime{}, false, nil
	}
	slices.Sort(drivers)
	t := gpuTime{Drivers: drivers, Clients: len(engines), Engines: map[string]uint64{}}
	for cl := range engines {
		for name, ns := range engines[cl] {
			t.Engines[name] += ns
		}
		for name, n := range cycles[cl] {
			if t.Cycles == nil {
				t.Cycles = map[string]uint64{}
			}
			t.Cycles[name] += n
		}
	}
	return t, true, nil
}

// gpuTime is what the kernel counts of the renderer's GPU use; false
// where it has no DRM file (headless) or it cannot be read (said in the
// log).
func (g *GUI) gpuTime() (gpuTime, bool) {
	if g.fdinfo == "" {
		return gpuTime{}, false
	}
	t, ok, err := readGPUTime(g.fdinfo)
	if err != nil {
		g.c.log.Printf("renderer: its GPU's time: %v", err)
	}
	return t, ok
}
