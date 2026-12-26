package sandbox

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// gpuSys is what of /sys a process with the GPU reads (Policy.GPU). Mesa
// finds a render node through libdrm's drmGetDevices2, which skips a node
// whose device it cannot read in /sys: its bus (the device's subsystem
// link), its ids (uevent, vendor, device…) and its other nodes (drm/).
// dirs are those devices' directories, of a virtio device (QEMU's
// virtio-gpu) the PCI device above it too, whose ids libdrm reads in its
// place; links the /sys/dev/char entries libdrm reaches them through. The
// rest of /sys stays closed: an interface's MAC and the SoC's serial number
// are in other devices'.
func gpuSys() (dirs, links []string) {
	nodes, _ := filepath.Glob("/dev/dri/renderD*")
	return gpuSysFor(nodes, charDev, "/sys")
}

// charDev is the device number of path, a character device.
func charDev(path string) (uint64, error) {
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		return 0, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFCHR {
		return 0, fmt.Errorf("%s: not a character device", path)
	}
	return st.Rdev, nil
}

func gpuSysFor(nodes []string, dev func(string) (uint64, error), sys string) (dirs, links []string) {
	for _, n := range nodes {
		rdev, err := dev(n)
		if err != nil {
			continue
		}
		link := filepath.Join(sys, "dev", "char", fmt.Sprintf("%d:%d", unix.Major(rdev), unix.Minor(rdev)))
		d, err := filepath.EvalSymlinks(filepath.Join(link, "device"))
		if err != nil {
			continue
		}
		links = append(links, link)
		dirs = append(dirs, d)
		if s, err := os.Readlink(filepath.Join(d, "subsystem")); err == nil && filepath.Base(s) == "virtio" {
			dirs = append(dirs, filepath.Dir(d))
		}
	}
	return dirs, links
}
