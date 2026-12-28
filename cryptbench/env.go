package cryptbench

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/datacrypt"
)

// Env is what a run reads and does on the phone; tests give a fake sysfs
// and procfs under Root and their own functions.
type Env struct {
	// Root is where /proc and /sys are.
	Root   string
	Kernel datacrypt.Kernel
	// Log takes progress lines.
	Log io.Writer
	// KernelLog is this boot's kernel messages.
	KernelLog func() ([]string, error)
	// DropCaches writes back and drops the page cache, so that the next
	// read comes from the disk; the inodes stay, with their files' keys
	// (removing a key evicts its inodes).
	DropCaches func() error
	// Free is the space left to path's file system's users.
	Free func(path string) (int64, error)
	// Dev is the device path's file system is on.
	Dev func(path string) (major, minor uint32, err error)
	// Rdev is the block device node path's own device.
	Rdev func(path string) (major, minor uint32, err error)
	// Mount mounts the ext4 on dev at dir with the options data.
	Mount func(dev, dir, data string) error
	// Remount remounts m keeping its options, data added.
	Remount func(m Mount, data string) error
	Unmount func(dir string) error
	// Mkfs makes an ext4 that takes encrypted directories on dev.
	Mkfs func(dev string) error
	// Loop attaches file to a free loop device.
	Loop func(file string) (dev string, detach func() error, err error)
	// Discard discards all of dev's blocks.
	Discard func(dev string) error
	// Own is this process's CPU time.
	Own func() time.Duration
	Now func() time.Time
	// Rand gives the keys and the references' contents.
	Rand io.Reader
}

func (e *Env) path(p ...string) string { return filepath.Join(append([]string{e.Root}, p...)...) }

func (e *Env) logf(format string, a ...any) {
	if e.Log != nil {
		io.WriteString(e.Log, "phone-cryptbench: "+strings.TrimRight(fmt.Sprintf(format, a...), "\n")+"\n")
	}
}

// read is a file under Root with its ends trimmed, "" without it.
func (e *Env) read(p ...string) string {
	b, err := os.ReadFile(e.path(p...))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimRight(string(b), "\x00"))
}

// CPUBusy is the busy time of all CPUs since boot (/proc/stat's cpu line:
// all but idle and iowait, in USER_HZ, which is 100 on Linux's arm64 and
// x86).
func (e *Env) CPUBusy() time.Duration {
	for _, l := range strings.Split(e.read("proc", "stat"), "\n") {
		f := strings.Fields(l)
		if len(f) < 8 || f[0] != "cpu" {
			continue
		}
		var busy int64
		for i, v := range f[1:] {
			if i == 3 || i == 4 || i >= 8 {
				continue
			}
			n, _ := strconv.ParseInt(v, 10, 64)
			busy += n
		}
		return time.Duration(busy) * 10 * time.Millisecond
	}
	return 0
}

// Mounts is /proc/self/mountinfo.
func (e *Env) Mounts() ([]Mount, error) {
	b, err := os.ReadFile(e.path("proc", "self", "mountinfo"))
	if err != nil {
		return nil, err
	}
	return ParseMountinfo(string(b))
}

// MountOf is the mount path is on.
func (e *Env) MountOf(path string) (Mount, error) {
	maj, min, err := e.Dev(path)
	if err != nil {
		return Mount{}, err
	}
	ms, err := e.Mounts()
	if err != nil {
		return Mount{}, err
	}
	m, ok := MountOf(ms, maj, min, path)
	if !ok {
		return Mount{}, fmt.Errorf("no mount of device %d:%d holds %s", maj, min, path)
	}
	return m, nil
}
