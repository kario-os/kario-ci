package sandbox

import (
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Apply confines the calling thread, which must be locked and must exec next.
// It returns the names of the layers that took effect.
func Apply(p Policy) ([]string, error) {
	abi := landlockABI()
	if err := landlockRefusal(p, abi); err != nil {
		return nil, err
	}
	if err := testCARefusal(p); err != nil {
		return nil, err
	}
	if err := netnsRefusal(p); err != nil {
		return nil, err
	}
	if p.OOMScore != 0 {
		if err := os.WriteFile("/proc/self/oom_score_adj", []byte(strconv.Itoa(p.OOMScore)), 0); err != nil {
			return nil, fmt.Errorf("oom score: %w", err)
		}
	}
	var done []string
	if p.Namespaces {
		// While root, and before the empty /run hides the namespace's file.
		if p.NetNS != "" {
			if err := joinNetNS(p.NetNS); err != nil {
				return nil, fmt.Errorf("netns: %w", err)
			}
		}
		if err := privateProc(); err != nil {
			return nil, fmt.Errorf("mounts: %w", err)
		}
		// Before the empty /run, which may hide the bundle.
		if p.TestCA != "" {
			if err := bindTestCA(p.TestCA); err != nil {
				return nil, fmt.Errorf("mounts: %w", err)
			}
		}
		keep, files, err := runFiles(p)
		if err != nil {
			return nil, err
		}
		if err := emptyRun(keep, files); err != nil {
			return nil, fmt.Errorf("mounts: %w", err)
		}
		if abi == 0 && !slices.Contains(p.Skip, SkipLandlock) {
			keep, links := under(sysDir, slices.Concat(p.Code, p.ReadOnly, p.ReadFiles)), []string(nil)
			if p.GPU {
				var dirs []string
				dirs, links = gpuSys()
				keep = append(keep, dirs...)
			}
			if err := emptySys(keep, links); err != nil {
				return nil, fmt.Errorf("mounts: %w", err)
			}
		}
		done = append(done, "ns")
		if !p.Net {
			done = append(done, "nonet")
		} else {
			done = append(done, "net")
		}
		if p.NetNS != "" {
			done = append(done, "netns")
		}
	}
	core := uint64(0)
	if p.Core {
		core = unix.RLIM_INFINITY
	}
	limits := map[int]uint64{unix.RLIMIT_CORE: core, unix.RLIMIT_NOFILE: MaxFiles}
	if p.CPU > 0 {
		limits[unix.RLIMIT_CPU] = p.CPU
	}
	if p.Memory > 0 {
		limits[unix.RLIMIT_DATA] = p.Memory
	}
	for res, v := range limits {
		if err := unix.Setrlimit(res, &unix.Rlimit{Cur: v, Max: v}); err != nil {
			return nil, fmt.Errorf("rlimit %d: %w", res, err)
		}
	}
	done = append(done, "rlimit")
	if p.UID != 0 {
		groups := make([]int, len(p.Groups))
		for i, g := range p.Groups {
			groups[i] = int(g)
		}
		if err := syscall.Setgroups(groups); err != nil {
			return nil, err
		}
		if err := syscall.Setresgid(int(p.gid()), int(p.gid()), int(p.gid())); err != nil {
			return nil, err
		}
		if err := syscall.Setresuid(int(p.UID), int(p.UID), int(p.UID)); err != nil {
			return nil, err
		}
		// RLIMIT_NPROC bounds the app's uid, set once the process is that
		// uid: a thread the runtime starts while the credentials change
		// (each change stops the world) counts with the caller's uid,
		// whose processes may be over it (a rootless container's root is
		// its user, with all that user's processes).
		tasks := cmp.Or(p.Tasks, AppTasks)
		if err := unix.Setrlimit(unix.RLIMIT_NPROC, &unix.Rlimit{Cur: tasks, Max: tasks}); err != nil {
			return nil, fmt.Errorf("rlimit %d: %w", unix.RLIMIT_NPROC, err)
		}
		// Changing credentials clears the parent-death signal.
		if !p.Survive {
			if err := unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(unix.SIGKILL), 0, 0, 0); err != nil {
				return nil, err
			}
		}
		done = append(done, "uid")
	}
	if !p.Helper {
		if err := os.MkdirAll(TempDir(p), 0o700); err != nil {
			return nil, err
		}
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return nil, fmt.Errorf("no_new_privs: %w", err)
	}
	if abi > 0 && !slices.Contains(p.Skip, SkipLandlock) {
		if err := landlock(p, abi); err != nil {
			return nil, fmt.Errorf("landlock: %w", err)
		}
		done = append(done, "landlock", "landlock-v"+strconv.Itoa(abi))
	}
	if slices.Contains(p.Skip, SkipSeccomp) {
		return done, nil
	}
	if err := seccomp(p); err != nil {
		return nil, fmt.Errorf("seccomp: %w", err)
	}
	return append(done, "seccomp"), nil
}

// landlockRefusal is why Apply refuses p on a kernel whose Landlock ABI is
// abi (0: none). A helper's policy needs Landlock: started by a service
// that is not root, the helper keeps the service's uid and groups, and
// Landlock alone keeps it from the service's files, its devices and its
// runtime directory. One that may go without has the namespaces.
func landlockRefusal(p Policy, abi int) error {
	switch {
	case p.LandlockOptional && !p.Namespaces:
		return errors.New("landlock: a policy goes without it only with the namespaces")
	case abi > 0 || !p.Helper || p.LandlockOptional || slices.Contains(p.Skip, SkipLandlock):
		return nil
	}
	return errors.New("landlock: the kernel has none, and a helper does not run without it")
}

// testCARefusal is why Apply refuses p's TestCA: it is bound in the
// process's own mount namespace alone, never the caller's, and only on an
// image that allows it.
func testCARefusal(p Policy) error {
	switch {
	case p.TestCA == "":
		return nil
	case !p.Namespaces:
		return errors.New("test CA: only in a mount namespace of the process's own")
	}
	return AllowsTestCA()
}

// netnsRefusal is why Apply refuses p's NetNS: a process joins an app's
// network namespace only as the Shell starts it on the device, root in
// namespaces of its own, and only one that may use the network.
func netnsRefusal(p Policy) error {
	if p.DNS != "" {
		if p.NetNS == "" {
			return errors.New("dns: only in a network namespace of the process's own (netns)")
		}
		if _, err := netip.ParseAddr(p.DNS); err != nil {
			return fmt.Errorf("dns: %w", err)
		}
	}
	switch {
	case p.NetNS == "":
		return nil
	case !p.Namespaces:
		return errors.New("netns: only in namespaces of the process's own")
	case !p.Net:
		return errors.New("netns: only for a process with the network")
	}
	return nil
}

// joinNetNS moves the calling thread into the network namespace a file at
// path holds; a file holding none (one whose namespace was unmounted) is
// refused, never left for the namespace the thread is in.
func joinNetNS(path string) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer unix.Close(fd)
	if err := unix.Setns(fd, unix.CLONE_NEWNET); err != nil {
		return &os.PathError{Op: "setns", Path: path, Err: err}
	}
	return nil
}

// bindTestCA binds bundle, read-only, over the system's CA bundle. The
// process reaches it by the system's path, so Landlock's rule for /etc
// covers it.
func bindTestCA(bundle string) error {
	if err := unix.Mount(bundle, SystemCAs, "", unix.MS_BIND, ""); err != nil {
		return &os.PathError{Op: "bind", Path: SystemCAs, Err: err}
	}
	if err := unix.Mount("", SystemCAs, "", unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return &os.PathError{Op: "remount", Path: SystemCAs, Err: err}
	}
	return nil
}

// privateProc runs as root inside the new mount and pid namespaces: a /proc
// that shows only this app's processes, and not the boot arguments
// (hideBootArgs). The namespace's copy of MediaDir, sticks and all, is
// let go: a copy would keep a stick's file system mounted, and the stick
// marked in use, after the Shell ejects it.
func privateProc() error {
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return err
	}
	if err := unix.Unmount(MediaDir, unix.MNT_DETACH); err != nil && !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOENT) {
		return &os.PathError{Op: "detach", Path: MediaDir, Err: err}
	}
	if err := unix.Mount("proc", "/proc", "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return err
	}
	return hideBootArgs()
}

const (
	runDir = "/run"
	sysDir = "/sys"
)

// under is what of paths lies in dir.
func under(dir string, paths []string) []string {
	var in []string
	for _, p := range paths {
		if p = filepath.Clean(p); p == dir || strings.HasPrefix(p, dir+"/") {
			in = append(in, p)
		}
	}
	return in
}

// emptyRun mounts an empty /run, read-only, over the system's. Landlock
// does not mediate connecting to a socket by its path (ABI 6 scopes only
// abstract ones), and the system's /run has sockets anyone may connect
// to: systemd-resolved's answers names without the network, the system
// bus leads to ModemManager. keep, what the policy reads in /run, is
// bound back read-only where it is (a read-only mount still lets a
// process connect to a socket in it); files are written in it, by path.
func emptyRun(keep []string, files map[string][]byte) error {
	return emptyDir(runDir, keep, nil, files)
}

// runFiles is what Apply keeps of the system's /run for p and what it
// writes there: with p.DNS, ResolvConf's file where it lies (it must lie
// under /run, as systemd-resolved's does), naming p.DNS, and nothing of
// the system's around it.
func runFiles(p Policy) ([]string, map[string][]byte, error) {
	keep := under(runDir, p.ReadOnly)
	if p.DNS == "" {
		return keep, nil, nil
	}
	f := resolvTarget(ResolvConf)
	if len(under(runDir, []string{f})) == 0 {
		return nil, nil, fmt.Errorf("dns: %s is %s, not under %s", ResolvConf, f, runDir)
	}
	keep = slices.DeleteFunc(keep, func(k string) bool { return f == k || strings.HasPrefix(f, k+"/") })
	return keep, map[string][]byte{f: resolvFor(p.DNS)}, nil
}

// emptySys stands in for Landlock where the kernel has none (Nura's,
// 41-design-gaps.md §11): Landlock lets a process read nothing in /sys but
// what its policy names, and /sys tells anyone the interfaces' MACs
// (class/net/*/address), Qualcomm's serial number
// (devices/soc0/serial_number) and, through /proc/device-tree, the boot
// loader's arguments (chosen/bootargs). keep, what the policy reads in
// /sys, is bound back; links, symbolic links the process reads through
// (gpuSys's), are made again; a policy that reads all of it
// (phone-camerad's: libcamera finds the cameras there) keeps the system's,
// submounts and all.
func emptySys(keep, links []string) error {
	if slices.Contains(keep, sysDir) {
		return nil
	}
	return emptyDir(sysDir, keep, links, nil)
}

// emptyDir mounts an empty tmpfs, read-only, over dir; keep, paths in it,
// are bound back read-only where they are, and links, symbolic links in
// it, made again with their targets (bound where they lead, a relative
// link would lead elsewhere).
func emptyDir(dir string, keep, links []string, files map[string][]byte) error {
	var fds []int
	defer func() {
		for _, fd := range fds {
			unix.Close(fd)
		}
	}()
	// Opened before the empty dir hides them.
	var kept []string
	for _, path := range keep {
		fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENOENT) {
			continue
		}
		if err != nil {
			return &os.PathError{Op: "open", Path: path, Err: err}
		}
		fds = append(fds, fd)
		kept = append(kept, path)
	}
	targets := make([]string, len(links))
	for i, l := range links {
		t, err := os.Readlink(l)
		if err != nil {
			return err
		}
		targets[i] = t
	}
	const flags = unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC
	if err := unix.Mount("tmpfs", dir, "tmpfs", flags, "mode=0755"); err != nil {
		return err
	}
	// The app's uid must get through the mount points root makes.
	defer unix.Umask(unix.Umask(0))
	for i, path := range kept {
		if err := mountPoint(fds[i], path); err != nil {
			return err
		}
		if err := unix.Mount("/proc/self/fd/"+strconv.Itoa(fds[i]), path, "", unix.MS_BIND, ""); err != nil {
			return &os.PathError{Op: "bind", Path: path, Err: err}
		}
		if err := unix.Mount("", path, "", unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY|flags, ""); err != nil {
			return &os.PathError{Op: "remount", Path: path, Err: err}
		}
	}
	for i, l := range links {
		if err := os.MkdirAll(filepath.Dir(l), 0o755); err != nil {
			return err
		}
		if err := os.Symlink(targets[i], l); err != nil {
			return err
		}
	}
	for path, data := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return err
		}
	}
	return unix.Mount("", dir, "", unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY|flags, "")
}

// mountPoint makes path in the empty dir, a directory or an empty file as
// what fd opens is, for it to be bound on.
func mountPoint(fd int, path string) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		return os.MkdirAll(path, 0o755)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return unix.Mknod(path, unix.S_IFREG|0o644, 0)
}

// TempDir is the app's own temporary directory; there is no shared /tmp.
func TempDir(p Policy) string { return filepath.Join(p.DataDir, "tmp") }

// bootArgs are the files of /proc that give anyone the kernel's boot
// arguments, the boot loader's among them: the 6T's androidboot.serialno, a
// number that names the phone, needs no permission and outlives a
// reinstall. /proc/bootconfig is where Android 12's boot loaders put
// theirs; a kernel without CONFIG_BOOT_CONFIG has no such file.
var bootArgs = []string{"/proc/cmdline", "/proc/bootconfig"}

// hideBootArgs binds /dev/null over each of bootArgs there is, read-only:
// the app reads them empty. No nodev: /dev/null must stay a device to open.
func hideBootArgs() error {
	for _, p := range bootArgs {
		if _, err := os.Stat(p); os.IsNotExist(err) {
			continue
		}
		if err := unix.Mount("/dev/null", p, "", unix.MS_BIND, ""); err != nil {
			return &os.PathError{Op: "bind", Path: p, Err: err}
		}
		if err := unix.Mount("", p, "", unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NOEXEC, ""); err != nil {
			return &os.PathError{Op: "remount", Path: p, Err: err}
		}
	}
	return nil
}
