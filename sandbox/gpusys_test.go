package sandbox

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

// A process with the GPU reads, of /sys, its render nodes' devices, where
// libdrm (and so Mesa) tells what a node is: the msm device of the 6T's
// and the QCM6490's Adreno, QEMU's virtio device and the PCI device above
// it, whose ids libdrm reads in its place; nothing else, and nothing for a
// node without a device in /sys or one that is not a character device.
func TestGPUSys(t *testing.T) {
	sys := t.TempDir()
	mk := func(dir string, links map[string]string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(sys, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, target := range links {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(sys, name)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(sys, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	const virtio = "devices/pci0000:00/0000:00:02.0/virtio1"
	const msm = "devices/platform/soc@0/ae00000.display-subsystem"
	mk("bus/virtio", nil)
	mk("bus/platform", nil)
	mk(virtio+"/drm/renderD128", map[string]string{
		virtio + "/drm/renderD128/device": "../../../virtio1",
		virtio + "/subsystem":             "../../../../bus/virtio",
		"dev/char/226:128":                "../../" + virtio + "/drm/renderD128",
	})
	mk(msm+"/drm/renderD129", map[string]string{
		msm + "/drm/renderD129/device": "../../../ae00000.display-subsystem",
		msm + "/subsystem":             "../../../../bus/platform",
		"dev/char/226:129":             "../../" + msm + "/drm/renderD129",
	})
	devs := map[string]uint64{
		"/dev/dri/renderD128": unix.Mkdev(226, 128),
		"/dev/dri/renderD129": unix.Mkdev(226, 129),
		"/dev/dri/renderD130": unix.Mkdev(226, 130), // no device in /sys
	}
	dev := func(path string) (uint64, error) {
		if d, ok := devs[path]; ok {
			return d, nil
		}
		return 0, errors.New("not a character device")
	}
	dirs, links := gpuSysFor([]string{"/dev/dri/renderD128", "/dev/dri/renderD129", "/dev/dri/renderD130", "/dev/dri/odd"}, dev, sys)
	real := func(p string) string {
		r, err := filepath.EvalSymlinks(filepath.Join(sys, p))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	wantDirs := []string{real(virtio), real(filepath.Dir(virtio)), real(msm)}
	wantLinks := []string{filepath.Join(sys, "dev/char/226:128"), filepath.Join(sys, "dev/char/226:129")}
	if !slices.Equal(dirs, wantDirs) {
		t.Errorf("directories %q, want %q", dirs, wantDirs)
	}
	if !slices.Equal(links, wantLinks) {
		t.Errorf("links %q, want %q", links, wantLinks)
	}
}
