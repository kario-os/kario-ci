package cryptbench

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/datacrypt"
)

// System is the phone's.
func System() *Env {
	return &Env{
		Root:       "/",
		Kernel:     datacrypt.Linux{},
		KernelLog:  kernelLog,
		DropCaches: dropCaches,
		Free: func(path string) (int64, error) {
			var st unix.Statfs_t
			if err := unix.Statfs(path, &st); err != nil {
				return 0, err
			}
			return int64(st.Bavail) * int64(st.Bsize), nil
		},
		Dev: func(path string) (uint32, uint32, error) {
			var st unix.Stat_t
			if err := unix.Stat(path, &st); err != nil {
				return 0, 0, &os.PathError{Op: "stat", Path: path, Err: err}
			}
			return unix.Major(uint64(st.Dev)), unix.Minor(uint64(st.Dev)), nil
		},
		Rdev: func(path string) (uint32, uint32, error) {
			var st unix.Stat_t
			if err := unix.Stat(path, &st); err != nil {
				return 0, 0, &os.PathError{Op: "stat", Path: path, Err: err}
			}
			if st.Mode&unix.S_IFMT != unix.S_IFBLK {
				return 0, 0, fmt.Errorf("%s is not a block device", path)
			}
			return unix.Major(uint64(st.Rdev)), unix.Minor(uint64(st.Rdev)), nil
		},
		Mount: func(dev, dir, data string) error {
			if err := unix.Mount(dev, dir, "ext4", unix.MS_NOSUID|unix.MS_NODEV, data); err != nil {
				return &os.PathError{Op: "mount " + dev, Path: dir, Err: err}
			}
			return nil
		},
		Remount: remount,
		Unmount: func(dir string) error {
			if err := unix.Unmount(dir, 0); err != nil {
				return &os.PathError{Op: "umount", Path: dir, Err: err}
			}
			return nil
		},
		Mkfs:    mkfs,
		Loop:    loop,
		Discard: discard,
		Own: func() time.Duration {
			var ru unix.Rusage
			if unix.Getrusage(unix.RUSAGE_SELF, &ru) != nil {
				return 0
			}
			return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
		},
		Now:  time.Now,
		Rand: rand.Reader,
	}
}

func dropCaches() error {
	unix.Sync()
	return os.WriteFile("/proc/sys/vm/drop_caches", []byte("1\n"), 0)
}

var klogPrefix = regexp.MustCompile(`^(<\d+>)?(\[\s*\d+\.\d+\]\s?)?`)

// kernelLog is this boot's kernel messages: the journal's, which keeps
// what the ring has lost since, and the ring's.
func kernelLog() ([]string, error) {
	seen := map[string]bool{}
	var lines []string
	add := func(l string) {
		if l = strings.TrimSpace(l); l != "" && !seen[l] {
			seen[l] = true
			lines = append(lines, l)
		}
	}
	if out, err := exec.Command("journalctl", "-k", "-b", "-o", "cat", "-q", "--no-pager").Output(); err == nil {
		for _, l := range strings.Split(string(out), "\n") {
			add(l)
		}
	}
	n, err := unix.Klogctl(unix.SYSLOG_ACTION_SIZE_BUFFER, nil)
	if err == nil {
		buf := make([]byte, n)
		if n, err = unix.Klogctl(unix.SYSLOG_ACTION_READ_ALL, buf); err == nil {
			for _, l := range strings.Split(string(buf[:n]), "\n") {
				add(klogPrefix.ReplaceAllString(l, ""))
			}
		}
	}
	if err != nil && len(lines) == 0 {
		return nil, fmt.Errorf("neither the journal nor the kernel ring: %w", err)
	}
	return lines, nil
}

var mountFlags = map[string]uintptr{
	"ro": unix.MS_RDONLY, "nosuid": unix.MS_NOSUID, "nodev": unix.MS_NODEV, "noexec": unix.MS_NOEXEC,
	"noatime": unix.MS_NOATIME, "nodiratime": unix.MS_NODIRATIME, "relatime": unix.MS_RELATIME,
	"sync": unix.MS_SYNCHRONOUS, "dirsync": unix.MS_DIRSYNC, "lazytime": unix.MS_LAZYTIME,
}

// remount keeps the flags mount(2) would otherwise reset; ext4 keeps the
// options data leaves out.
func remount(m Mount, data string) error {
	flags := uintptr(unix.MS_REMOUNT)
	for _, o := range append(append([]string{}, m.Opts...), m.Super...) {
		flags |= mountFlags[o]
	}
	if err := unix.Mount("", m.Point, "", flags, data); err != nil {
		return &os.PathError{Op: "remount " + data, Path: m.Point, Err: err}
	}
	return nil
}

func mkfs(dev string) error {
	bin, err := exec.LookPath("mke2fs")
	if err != nil {
		for _, p := range []string{"/usr/sbin/mke2fs", "/sbin/mke2fs"} {
			if _, e := os.Stat(p); e == nil {
				bin, err = p, nil
				break
			}
		}
	}
	if err != nil {
		return errors.New("no mke2fs (e2fsprogs-mke2fs)")
	}
	out, err := exec.Command(bin, "-t", "ext4", "-F", "-q", "-b", "4096", "-O", "encrypt,stable_inodes", dev).CombinedOutput()
	if err != nil {
		return fmt.Errorf("mke2fs %s: %v: %s", dev, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// loop attaches file to a free loop device, which goes away when the last
// user lets go of it.
func loop(file string) (string, func() error, error) {
	ctl, err := os.OpenFile("/dev/loop-control", os.O_RDWR, 0)
	if err != nil {
		return "", nil, err
	}
	n, err := unix.IoctlRetInt(int(ctl.Fd()), unix.LOOP_CTL_GET_FREE)
	ctl.Close()
	if err != nil {
		return "", nil, fmt.Errorf("LOOP_CTL_GET_FREE: %w", err)
	}
	dev := fmt.Sprintf("/dev/loop%d", n)
	f, err := os.OpenFile(file, os.O_RDWR, 0)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	l, err := os.OpenFile(dev, os.O_RDWR, 0)
	if err != nil {
		return "", nil, err
	}
	if err := unix.IoctlSetInt(int(l.Fd()), unix.LOOP_SET_FD, int(f.Fd())); err != nil {
		l.Close()
		return "", nil, fmt.Errorf("LOOP_SET_FD %s: %w", dev, err)
	}
	info := unix.LoopInfo64{Flags: unix.LO_FLAGS_AUTOCLEAR}
	copy(info.File_name[:], file)
	if err := unix.IoctlLoopSetStatus64(int(l.Fd()), &info); err != nil {
		unix.IoctlSetInt(int(l.Fd()), unix.LOOP_CLR_FD, 0)
		l.Close()
		return "", nil, fmt.Errorf("LOOP_SET_STATUS64 %s: %w", dev, err)
	}
	return dev, func() error {
		err := unix.IoctlSetInt(int(l.Fd()), unix.LOOP_CLR_FD, 0)
		if cerr := l.Close(); err == nil {
			err = cerr
		}
		return err
	}, nil
}

func discard(dev string) error {
	f, err := os.OpenFile(dev, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	r := [2]uint64{0, uint64(size)}
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, f.Fd(), unix.BLKDISCARD, uintptr(unsafe.Pointer(&r))); e != 0 {
		return fmt.Errorf("BLKDISCARD %s: %w", dev, e)
	}
	return nil
}

func adviseRandom(f *os.File) error {
	return unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_RANDOM)
}

func isNoKey(err error) bool { return errors.Is(err, unix.ENOKEY) }
