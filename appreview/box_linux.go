package appreview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/user"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/kario-os/kario/sandbox"
	"golang.org/x/sys/unix"
)

// The review's sandbox, which holds a hostile app (33-app-guidelines.md
// §2.3). The runner starts itself again as the helper (HelperEnv names
// its spec) in new user, PID, network, mount, IPC and UTS namespaces and
// in the review's cgroup (Options.Cgroup), and maps the user namespace
// through newuidmap and newgidmap: root in it is the runner's user,
// boxUID the first of that user's subordinate ids, which owns no file of
// the store host's. The helper is the PID namespace's init. It builds a
// root of its own and moves into it (buildRoot): the system's code and
// spec.Code read-only, a /etc of its own, the namespace's /proc, five
// device nodes and the box, a tmpfs with the submission and the scripts
// (read-only), the Shells' records and their scratch; nothing else of the
// host's, not its processes, its users' files, its sockets nor the
// review's logs. It sets the network up (netns_linux.go) and runs each
// Shell through itself again (confineEnv): that process drops to boxUID
// and confines itself as phone-sandbox confines apps (no_new_privs,
// Landlock, seccomp, limits) before it execs the Shell, whose apps
// phone-sandbox confines in turn. When a Shell ends, or its time is up,
// the helper kills every other process in the namespace; when the helper
// ends the kernel kills whatever is left, and the runner the cgroup.

const (
	// HelperEnv names the helper's spec file in its environment.
	HelperEnv = "KARIO_REVIEW_NETNS"
	// mappedEnv marks the helper started again once its user namespace
	// is mapped.
	mappedEnv = "KARIO_REVIEW_MAPPED"
	// confineEnv holds, for the helper started again for a Shell, what it
	// confines itself to and the Shell it then runs (confineSpec).
	confineEnv = "KARIO_REVIEW_CONFINE"
	// SandboxEnv lists, in the review's Shell's environment, the layers
	// that confine it.
	SandboxEnv = "KARIO_REVIEW_SANDBOX"
	// boxUID is the Shell's uid and gid in the review's user namespace.
	boxUID = 1000
	// boxDir is the box in the sandbox: a tmpfs of boxMB with in (the
	// work directory's, read-only), out (copied back to the work
	// directory's at the end), tmp and home.
	boxDir = "/review"
	boxMB  = 1024
	// syncFD and upstreamFD are the helper's: the pipe the runner writes
	// to once the user namespace is mapped, and forward mode's way out.
	syncFD, upstreamFD = 3, 4
	// logCap bounds what of a Shell's output its log keeps.
	logCap = 16 << 20
)

// The cgroup's limits when Options give none: the Shell, its services
// and the app together.
const (
	DefaultMemoryMB = 2048
	DefaultPids     = 1024
)

// errNoSandbox: this host cannot give the review its sandbox, so the
// review does not run.
var errNoSandbox = errors.New("no sandbox")

// boxLayers are the sandbox's namespaces, which hold the Shell before it
// confines itself.
var boxLayers = []string{"user", "pid", "mount", "net", "ipc", "uts", "cgroupns"}

// systemDirs are the system's code: read-only in the sandbox.
var systemDirs = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32"}

// etcFiles are what of the host's /etc the sandbox has, read-only (the
// libraries' and certificates' configuration); it writes its own passwd,
// group, hosts, hostname, resolv.conf and nsswitch.conf.
var etcFiles = []string{"alternatives", "ca-certificates", "ca-certificates.conf", "crypto-policies", "fonts", "gai.conf",
	"host.conf", "ld.so.cache", "ld.so.conf", "ld.so.conf.d", "localtime", "mime.types", "os-release", "pki",
	"protocols", "services", "ssl", "timezone"}

// IsHelper says whether this process is the review's helper, or the
// helper started again to confine a Shell.
func IsHelper() bool { return os.Getenv(HelperEnv) != "" || os.Getenv(confineEnv) != "" }

// HelperMain is the helper: it runs the spec in its environment and
// exits. A program that runs reviews calls it first when IsHelper.
func HelperMain() {
	if raw := os.Getenv(confineEnv); raw != "" {
		os.Exit(confineMain(raw))
	}
	os.Exit(helperMain(os.Getenv(HelperEnv)))
}

type helperSpec struct {
	Net  string
	Runs []shellRun
	// Self is this program, which confines each Shell; Code what the
	// Shells read and run besides the system's (the prefix, the Shell's
	// binary, Self); Root the empty directory the sandbox's root is built
	// on; In and Out the work directory's in (the box's, read-only) and
	// out (where the box's is copied); Result the result's file.
	Self          string
	Code          []string
	Root, In, Out string
	Result        string
	// Pids bounds the Shells' processes and threads (boxUID's
	// RLIMIT_NPROC).
	Pids int64
}

type helperResult struct {
	Error    string
	Contacts []Contact
	Dropped  int
	Runs     []runResult
	// Resolvers and Ports: where the recorder answered and listened.
	Resolvers []string
	Ports     []uint16
	// Notes: what the namespace lacks (names then may not all be seen).
	Notes []string
	// Layers: what confined the Shells.
	Layers []string
	// CPUMS and MaxRSSKB: what the helper and all it started took, as the
	// runner saw it end; UID the host's uid the Shells ran as.
	CPUMS, MaxRSSKB int64
	UID             int `json:"-"`
}

func helperMain(specFile string) int {
	_ = unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(unix.SIGKILL), 0, 0, 0)
	if os.Getenv(mappedEnv) == "" {
		// Not root in the namespace when it was executed (the runner maps
		// it after), this process has none of the namespace's
		// capabilities; executed again as its root, it has them all.
		cloexecFrom(upstreamFD + 1)
		if !mapped() {
			fmt.Fprintln(os.Stderr, "appreview helper: the user namespace was not mapped")
			return 2
		}
		env := append(os.Environ(), mappedEnv+"=1")
		err := unix.Exec("/proc/self/exe", os.Args, env)
		fmt.Fprintln(os.Stderr, "appreview helper:", err)
		return 2
	}
	cloexecFrom(syncFD)
	lifeline()
	raw, err := os.ReadFile(specFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "appreview helper:", err)
		return 2
	}
	var spec helperSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		fmt.Fprintln(os.Stderr, "appreview helper:", err)
		return 2
	}
	out, err := os.OpenFile(spec.Result, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, "appreview helper:", err)
		return 2
	}
	defer out.Close()
	raw, _ = json.Marshal(helperRun(spec))
	if _, err := out.Write(raw); err != nil {
		fmt.Fprintln(os.Stderr, "appreview helper:", err)
		return 2
	}
	return 0
}

// cloexecFrom keeps the descriptors from fd up, which this process was
// handed (the runner's way out among them), from all it executes: the
// Shells get their own descriptors and none other.
func cloexecFrom(fd int) {
	if unix.CloseRange(uint(fd), ^uint(0), unix.CLOSE_RANGE_CLOEXEC) == nil {
		return
	}
	fds, _ := os.ReadDir("/proc/self/fd")
	for _, e := range fds {
		if n, err := strconv.Atoi(e.Name()); err == nil && n >= fd {
			unix.CloseOnExec(n)
		}
	}
}

// mapped waits for the runner to have mapped the user namespace. It
// reads the descriptor as it is: an os.File's finalizer could close it
// before the helper is executed again.
func mapped() bool {
	var b [1]byte
	n, err := unix.Read(syncFD, b[:])
	for err == unix.EINTR {
		n, err = unix.Read(syncFD, b[:])
	}
	return n == 1 && os.Getuid() == 0
}

// lifeline ends the helper, and with it the whole namespace, when the
// runner is gone: the runner holds the sync pipe open until the helper
// ends. (The parent-death signal may come too late: the runner is out of
// the PID namespace, where getppid cannot tell.)
func lifeline() {
	f := os.NewFile(syncFD, "sync")
	go func() {
		var b [1]byte
		_, _ = f.Read(b[:])
		os.Exit(3)
	}()
}

func helperRun(spec helperSpec) helperResult {
	var res helperResult
	fail := func(what string, err error) helperResult {
		res.Error = what + ": " + err.Error()
		return res
	}
	// The way out is the runner's: what this process starts must not
	// have it (net.FileConn's copy closes on exec).
	var ctl *net.UnixConn
	if spec.Net == NetForward {
		f := os.NewFile(upstreamFD, "upstream")
		c, err := net.FileConn(f)
		f.Close()
		if err != nil {
			return fail("forward mode's socket", err)
		}
		ctl = c.(*net.UnixConn)
		defer ctl.Close()
	}
	if err := unix.Unshare(unix.CLONE_NEWCGROUP); err != nil {
		return fail("cgroup namespace", err)
	}
	logs := make([]*os.File, len(spec.Runs))
	for i, run := range spec.Runs {
		f, err := os.OpenFile(run.Log, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return fail("log", err)
		}
		defer f.Close()
		logs[i] = f
	}
	out, err := os.Open(spec.Out)
	if err != nil {
		return fail("records", err)
	}
	defer out.Close()
	servers := resolvers()
	if err := buildRoot(spec, servers); err != nil {
		return fail("the sandbox", err)
	}
	if err := anyIP(); err != nil {
		return fail("network namespace", err)
	}
	var up dialer
	if ctl != nil {
		up = upstreamVia(ctl)
	}
	rec := newRecorder(procOwner, up)
	stop, err := rec.listen(servers, &res)
	if err != nil {
		return fail("the recorder", err)
	}
	res.Layers = slices.Concat(boxLayers, []string{"uid", "nonewprivs", "rlimit", "landlock", "landlock-v" + strconv.Itoa(sandbox.ProbeKernel().Landlock), "seccomp"})
	for i, run := range spec.Runs {
		res.Runs = append(res.Runs, runBoxed(spec, run, logs[i]))
	}
	stop()
	res.Contacts, res.Dropped = rec.Contacts()
	if err := copyOut(path.Join(boxDir, "out"), int(out.Fd()), 0); err != nil {
		res.Notes = append(res.Notes, "the Shells' records: "+err.Error())
	}
	return res
}

// buildRoot gives the namespace a root of its own and moves into it.
func buildRoot(spec helperSpec, servers []netip.Addr) error {
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("private mounts: %w", err)
	}
	root := spec.Root
	if err := unix.Mount("tmpfs", root, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=0755,size=16m"); err != nil {
		return fmt.Errorf("root: %w", err)
	}
	for _, dir := range systemDirs {
		if err := bindSystem(root, dir); err != nil {
			return err
		}
	}
	for _, p := range spec.Code {
		if !underSystem(p) {
			if err := bindRO(p, filepath.Join(root, p)); err != nil {
				return err
			}
		}
	}
	if err := ownEtc(filepath.Join(root, "etc"), servers); err != nil {
		return fmt.Errorf("/etc: %w", err)
	}
	if err := ownBox(filepath.Join(root, boxDir), spec.In); err != nil {
		return fmt.Errorf("the box: %w", err)
	}
	proc := filepath.Join(root, "proc")
	if err := os.Mkdir(proc, 0o555); err != nil {
		return err
	}
	if err := unix.Mount("proc", proc, "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return fmt.Errorf("/proc: %w", err)
	}
	if err := ownDev(filepath.Join(root, "dev")); err != nil {
		return fmt.Errorf("/dev: %w", err)
	}
	for _, d := range []string{"run", "tmp"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			return err
		}
	}
	if err := os.Chdir(root); err != nil {
		return err
	}
	if err := unix.PivotRoot(".", "."); err != nil {
		return fmt.Errorf("pivot_root: %w", err)
	}
	if err := unix.Unmount(".", unix.MNT_DETACH); err != nil {
		return fmt.Errorf("the host's root: %w", err)
	}
	if err := os.Chdir("/"); err != nil {
		return err
	}
	// The kernel's boot arguments, which no app needs.
	_ = unix.Mount("/dev/null", "/proc/cmdline", "", unix.MS_BIND, "")
	if err := unix.Sethostname([]byte("kario-review")); err != nil {
		return fmt.Errorf("hostname: %w", err)
	}
	return readOnly("/")
}

func underSystem(p string) bool {
	return slices.ContainsFunc(systemDirs, func(d string) bool { return p == d || strings.HasPrefix(p, d+"/") })
}

// bindSystem puts the system's dir in the root: read-only, or the
// symlink it is (/bin to usr/bin).
func bindSystem(root, dir string) error {
	st, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode()&fs.ModeSymlink != 0 {
		t, err := os.Readlink(dir)
		if err != nil {
			return err
		}
		return os.Symlink(t, filepath.Join(root, dir))
	}
	return bindRO(dir, filepath.Join(root, dir))
}

// bindRO binds src (a directory or a file, symlinks followed) at dst,
// read-only.
func bindRO(src, dst string) error {
	st, err := os.Stat(src)
	if err != nil {
		return err
	}
	if st.IsDir() {
		err = os.MkdirAll(dst, 0o755)
	} else if err = os.MkdirAll(filepath.Dir(dst), 0o755); err == nil {
		err = touch(dst)
	}
	if err != nil {
		return err
	}
	if err := unix.Mount(src, dst, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return &os.PathError{Op: "bind", Path: src, Err: err}
	}
	if err := readOnly(dst); err != nil {
		return &os.PathError{Op: "remount read-only", Path: src, Err: err}
	}
	return nil
}

// readOnly remounts the mount at dst read-only, nosuid and nodev. A user
// namespace may not clear the flags the host's mount had: they are kept.
func readOnly(dst string) error {
	var st unix.Statfs_t
	if err := unix.Statfs(dst, &st); err != nil {
		return err
	}
	flags := uintptr(unix.MS_REMOUNT | unix.MS_BIND | unix.MS_RDONLY | unix.MS_NOSUID | unix.MS_NODEV)
	for stf, msf := range map[int64]uintptr{unix.ST_NOEXEC: unix.MS_NOEXEC, unix.ST_NOATIME: unix.MS_NOATIME,
		unix.ST_NODIRATIME: unix.MS_NODIRATIME, unix.ST_RELATIME: unix.MS_RELATIME} {
		if int64(st.Flags)&stf != 0 {
			flags |= msf
		}
	}
	if int64(st.Flags)&(unix.ST_NOATIME|unix.ST_RELATIME) == 0 {
		flags |= unix.MS_STRICTATIME
	}
	return unix.Mount("", dst, "", flags, "")
}

func touch(p string) error {
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	return f.Close()
}

// ownEtc writes the sandbox's /etc: etcFiles from the host's (symlinks
// as they are), and its own users, names and resolver, the recorder.
func ownEtc(etc string, servers []netip.Addr) error {
	if err := os.Mkdir(etc, 0o755); err != nil {
		return err
	}
	for _, name := range etcFiles {
		src, dst := filepath.Join("/etc", name), filepath.Join(etc, name)
		st, err := os.Lstat(src)
		if err != nil {
			continue
		}
		if st.Mode()&fs.ModeSymlink != 0 {
			t, err := os.Readlink(src)
			if err == nil {
				err = os.Symlink(t, dst)
			}
			if err != nil {
				return err
			}
			continue
		}
		if err := bindRO(src, dst); err != nil {
			return err
		}
	}
	var conf strings.Builder
	for _, a := range servers {
		fmt.Fprintf(&conf, "nameserver %s\n", a)
	}
	conf.WriteString("options timeout:2 attempts:1\n")
	own := map[string]string{
		"resolv.conf":   conf.String(),
		"nsswitch.conf": "passwd: files\ngroup: files\nshadow: files\nhosts: files dns\nnetworks: files\nprotocols: files\nservices: files\n",
		"hosts":         "127.0.0.1 localhost\n::1 localhost\n",
		"hostname":      "kario-review\n",
		"passwd": fmt.Sprintf("root:x:0:0:root:/:/usr/sbin/nologin\nreview:x:%d:%d:review:%s:/usr/sbin/nologin\nnobody:x:65534:65534:nobody:/:/usr/sbin/nologin\n",
			boxUID, boxUID, path.Join(boxDir, "home")),
		"group": fmt.Sprintf("root:x:0:\nreview:x:%d:\nnogroup:x:65534:\n", boxUID),
	}
	for name, body := range own {
		if err := os.WriteFile(filepath.Join(etc, name), []byte(body), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// ownBox mounts the box, a tmpfs of boxUID's: in (the runner's work
// directory's, read-only), out, tmp and home.
func ownBox(box, in string) error {
	if err := os.MkdirAll(box, 0o755); err != nil {
		return err
	}
	opts := fmt.Sprintf("mode=0700,uid=%d,gid=%d,size=%dm", boxUID, boxUID, boxMB)
	if err := unix.Mount("tmpfs", box, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, opts); err != nil {
		return err
	}
	for _, d := range []string{"in", "out", "tmp", "home"} {
		p := filepath.Join(box, d)
		if err := os.Mkdir(p, 0o700); err != nil {
			return err
		}
		if err := os.Lchown(p, boxUID, boxUID); err != nil {
			return err
		}
	}
	if err := unix.Mount(in, filepath.Join(box, "in"), "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return &os.PathError{Op: "bind", Path: in, Err: err}
	}
	return readOnly(filepath.Join(box, "in"))
}

// ownDev mounts the sandbox's /dev: the host's null, zero, full, random
// and urandom, and the links into /proc's descriptors.
func ownDev(dev string) error {
	if err := os.Mkdir(dev, 0o755); err != nil {
		return err
	}
	if err := unix.Mount("tmpfs", dev, "tmpfs", unix.MS_NOSUID|unix.MS_NOEXEC, "mode=0755,size=64k"); err != nil {
		return err
	}
	for _, n := range []string{"null", "zero", "full", "random", "urandom"} {
		p := filepath.Join(dev, n)
		if err := touch(p); err != nil {
			return err
		}
		if err := unix.Mount("/dev/"+n, p, "", unix.MS_BIND, ""); err != nil {
			return &os.PathError{Op: "bind", Path: "/dev/" + n, Err: err}
		}
	}
	for name, target := range map[string]string{"fd": "/proc/self/fd", "stdin": "/proc/self/fd/0", "stdout": "/proc/self/fd/1", "stderr": "/proc/self/fd/2"} {
		if err := os.Symlink(target, filepath.Join(dev, name)); err != nil {
			return err
		}
	}
	return readOnly(dev)
}

// confineSpec is a Shell's run as the helper hands it to itself started
// again: the policy it confines itself to as boxUID, then the Shell.
type confineSpec struct {
	Args, Env []string
	Policy    sandbox.Policy
	Pids      int64
}

// boxPolicy is the Shell's: the system's code and spec.Code to read and
// run, /etc and /proc to read, the box to write, its tmp (where the Shell
// installs apps) to run too, the namespace's ports to connect to and to
// listen on (its simulated servers).
func boxPolicy(spec helperSpec) sandbox.Policy {
	tmp := path.Join(boxDir, "tmp")
	return sandbox.Policy{DataDir: boxDir, Code: slices.Concat(systemDirs, spec.Code, []string{tmp}),
		ReadOnly: []string{"/etc", "/proc"}, Net: true, Listen: true}
}

// confineMain is the helper started again for a Shell: it drops to
// boxUID, confines itself and execs the Shell. Without Landlock or
// seccomp the Shell does not run.
func confineMain(raw string) int {
	runtime.LockOSThread()
	var c confineSpec
	if err := json.Unmarshal([]byte(raw), &c); err != nil || len(c.Args) == 0 {
		fmt.Fprintln(os.Stderr, "appreview: the Shell's run:", err)
		return 126
	}
	applied, err := confine(c)
	if err != nil {
		fmt.Fprintln(os.Stderr, "appreview: the Shell's sandbox:", err)
		return 126
	}
	env := append(slices.Clone(c.Env), SandboxEnv+"="+strings.Join(slices.Concat(boxLayers, applied), ","))
	err = syscall.Exec(c.Args[0], c.Args, env)
	fmt.Fprintln(os.Stderr, "appreview: the Shell:", err)
	return 127
}

func confine(c confineSpec) ([]string, error) {
	if err := syscall.Setgroups(nil); err != nil {
		return nil, fmt.Errorf("setgroups: %w", err)
	}
	if err := syscall.Setresgid(boxUID, boxUID, boxUID); err != nil {
		return nil, fmt.Errorf("setresgid: %w", err)
	}
	if err := syscall.Setresuid(boxUID, boxUID, boxUID); err != nil {
		return nil, fmt.Errorf("setresuid: %w", err)
	}
	// Changing credentials clears the parent-death signal.
	if err := unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(unix.SIGKILL), 0, 0, 0); err != nil {
		return nil, err
	}
	if c.Pids > 0 {
		if err := unix.Setrlimit(unix.RLIMIT_NPROC, &unix.Rlimit{Cur: uint64(c.Pids), Max: uint64(c.Pids)}); err != nil {
			return nil, fmt.Errorf("RLIMIT_NPROC: %w", err)
		}
	}
	applied, err := sandbox.Apply(c.Policy)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(applied, "landlock") || !slices.Contains(applied, "seccomp") {
		return nil, fmt.Errorf("Landlock and seccomp are both needed, this kernel gave %s", strings.Join(applied, ","))
	}
	return append([]string{"uid", "nonewprivs"}, applied...), nil
}

// runBoxed runs one Shell, confined (confineMain), and returns once it
// and every other process in the namespace have ended.
func runBoxed(spec helperSpec, run shellRun, logf *os.File) runResult {
	res := runResult{Device: run.Device}
	raw, err := json.Marshal(confineSpec{Args: run.Args, Env: run.Env, Policy: boxPolicy(spec), Pids: spec.Pids})
	if err != nil {
		res.Exit = err.Error()
		return res
	}
	null, err := os.Open(os.DevNull)
	if err != nil {
		res.Exit = err.Error()
		return res
	}
	defer null.Close()
	// Through a pipe, so the log stops at logCap whatever the app writes.
	pr, pw, err := os.Pipe()
	if err != nil {
		res.Exit = err.Error()
		return res
	}
	copied := make(chan struct{})
	go func() {
		defer close(copied)
		_, _ = io.Copy(&capped{w: logf, left: logCap}, pr)
		pr.Close()
	}()
	start := time.Now()
	pid, err := syscall.ForkExec(spec.Self, []string{spec.Self}, &syscall.ProcAttr{
		Env:   []string{confineEnv + "=" + string(raw)},
		Files: []uintptr{null.Fd(), pw.Fd(), pw.Fd()},
	})
	pw.Close()
	if err != nil {
		<-copied
		res.Exit = err.Error()
		return res
	}
	var killed atomic.Bool
	timer := time.AfterFunc(time.Duration(run.TimeoutMS)*time.Millisecond, func() {
		killed.Store(true)
		_ = syscall.Kill(-1, syscall.SIGKILL)
	})
	var ws syscall.WaitStatus
	var ru syscall.Rusage
	for {
		w, err := syscall.Wait4(-1, &ws, 0, &ru)
		if err == syscall.EINTR {
			continue
		}
		if err != nil || w == pid {
			break
		}
	}
	timer.Stop()
	endAll()
	<-copied
	res.MS = time.Since(start).Milliseconds()
	switch {
	case killed.Load():
		res.Exit = fmt.Sprintf("killed after %d ms", run.TimeoutMS)
	case ws.Signaled():
		res.Exit = "signal: " + ws.Signal().String()
	case ws.ExitStatus() != 0:
		res.Exit = fmt.Sprintf("exit status %d", ws.ExitStatus())
	}
	res.CPUMS = (time.Duration(ru.Utime.Nano()) + time.Duration(ru.Stime.Nano())).Milliseconds()
	res.MaxRSSKB = ru.Maxrss
	return res
}

// endAll kills every process in the namespace but this one, its init,
// and reaps them all.
func endAll() {
	for {
		_ = syscall.Kill(-1, syscall.SIGKILL)
		_, err := syscall.Wait4(-1, nil, 0, nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return
		}
	}
}

// capped writes the first left bytes to w and drops the rest, saying so
// once.
type capped struct {
	w    io.Writer
	left int64
	cut  bool
}

func (c *capped) Write(p []byte) (int, error) {
	if c.left <= 0 {
		if !c.cut {
			c.cut = true
			fmt.Fprintf(c.w, "\n[appreview: the rest of the log is left out, past %d MB]\n", logCap>>20)
		}
		return len(p), nil
	}
	q := p[:min(int64(len(p)), c.left)]
	n, err := c.w.Write(q)
	c.left -= int64(n)
	if err != nil {
		return n, err
	}
	return len(p), nil
}

// copyOut copies the box's out (its files, and those of its directories)
// to the runner's, which dir opens: never through a link, nothing but
// regular files.
func copyOut(src string, dir, depth int) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		from := filepath.Join(src, e.Name())
		switch {
		case e.Type().IsRegular():
			errs = append(errs, copyFile(from, dir, e.Name()))
		case e.IsDir() && depth == 0:
			if err := unix.Mkdirat(dir, e.Name(), 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
				errs = append(errs, err)
				continue
			}
			sub, err := unix.Openat(dir, e.Name(), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			errs = append(errs, copyOut(from, sub, depth+1))
			unix.Close(sub)
		}
	}
	return errors.Join(errs...)
}

func copyFile(from string, dir int, name string) error {
	in, err := os.OpenFile(from, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	fd, err := unix.Openat(dir, name, unix.O_WRONLY|unix.O_CREAT|unix.O_TRUNC|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	out := os.NewFile(uintptr(fd), name)
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// ids are the runner's uid and gid and the first of its subordinate
// ones, which boxUID is mapped to.
type ids struct{ uid, gid, subUID, subGID int }

// boxReady says why this host cannot give the review its sandbox, nil
// when it can as far as can be told before trying, with the ids to map.
func boxReady() (ids, error) {
	if os.Getuid() == 0 {
		return ids{}, errors.New("the runner is root: reviews run as a user of their own, with subordinate ids")
	}
	k := sandbox.ProbeKernel()
	if k.Landlock == 0 {
		return ids{}, errors.New("the kernel has no Landlock (Linux 5.13 or later, landlock in lsm=)")
	}
	if !k.SeccompFilter || !k.NoNewPrivs {
		return ids{}, errors.New("the kernel has no seccomp filters")
	}
	for _, t := range []string{"newuidmap", "newgidmap"} {
		if _, err := tool(t); err != nil {
			return ids{}, err
		}
	}
	u, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		return ids{}, err
	}
	id := ids{uid: os.Getuid(), gid: os.Getgid()}
	if id.subUID, err = subID("/etc/subuid", u.Username, id.uid); err != nil {
		return ids{}, err
	}
	if id.subGID, err = subID("/etc/subgid", u.Username, id.uid); err != nil {
		return ids{}, err
	}
	return id, nil
}

// subID is the first of the user's subordinate ids in file (lines
// name:first:count, the user by name or by number).
func subID(file, name string, uid int) (int, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Split(strings.TrimSpace(line), ":")
		if len(f) != 3 || f[0] != name && f[0] != strconv.Itoa(uid) {
			continue
		}
		first, err1 := strconv.Atoi(f[1])
		count, err2 := strconv.Atoi(f[2])
		if err1 == nil && err2 == nil && first > 0 && count > 0 {
			return first, nil
		}
	}
	return 0, fmt.Errorf("%s gives %s no subordinate ids", file, name)
}

func tool(name string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	for _, dir := range []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"} {
		if p := filepath.Join(dir, name); unix.Access(p, unix.X_OK) == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("no %s (the uidmap package)", name)
}

// mapIDs maps pid's user namespace: root in it is the runner's user and
// group, boxUID their first subordinate ids.
func mapIDs(pid int, id ids) error {
	for _, m := range []struct {
		tool     string
		own, sub int
	}{{"newuidmap", id.uid, id.subUID}, {"newgidmap", id.gid, id.subGID}} {
		bin, err := tool(m.tool)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		out, err := exec.CommandContext(ctx, bin, strconv.Itoa(pid), "0", strconv.Itoa(m.own), "1",
			strconv.Itoa(boxUID), strconv.Itoa(m.sub), "1").CombinedOutput()
		cancel()
		if err != nil {
			return fmt.Errorf("%s: %v: %s", m.tool, err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// namespaced runs the shells in the review's sandbox, in cg when there
// is one; errNoSandbox when this host cannot give it.
func namespaced(spec helperSpec, self []string, work string, timeout time.Duration, cg *cgroup) (helperResult, error) {
	var res helperResult
	id, err := boxReady()
	if err != nil {
		return res, fmt.Errorf("%w: %v", errNoSandbox, err)
	}
	res.UID = id.subUID
	spec.Root, spec.Result = filepath.Join(work, "root"), filepath.Join(work, "netns.json")
	if err := os.MkdirAll(spec.Root, 0o700); err != nil {
		return res, err
	}
	raw, _ := json.Marshal(spec)
	specFile := filepath.Join(work, "netns-spec.json")
	if err := os.WriteFile(specFile, raw, 0o600); err != nil {
		return res, err
	}
	logf, err := os.Create(filepath.Join(work, "netns.log"))
	if err != nil {
		return res, err
	}
	defer logf.Close()
	syncR, syncW, err := os.Pipe()
	if err != nil {
		return res, err
	}
	defer syncW.Close()
	files := []*os.File{syncR}
	var ctl *net.UnixConn
	if spec.Net == NetForward {
		var theirs *os.File
		if ctl, theirs, err = upstreamPair(); err != nil {
			syncR.Close()
			return res, err
		}
		defer ctl.Close()
		files = append(files, theirs)
	}
	cmd := exec.Command(self[0], self[1:]...)
	cmd.Env = append(os.Environ(), HelperEnv+"="+specFile)
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.ExtraFiles = files
	// No Pdeathsig: in a new PID namespace the child's getppid is 0, which
	// the syscall package takes for its parent's death.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: unix.CLONE_NEWUSER | unix.CLONE_NEWPID | unix.CLONE_NEWNET | unix.CLONE_NEWNS | unix.CLONE_NEWIPC | unix.CLONE_NEWUTS,
	}
	if cg != nil {
		cmd.SysProcAttr.UseCgroupFD, cmd.SysProcAttr.CgroupFD = true, cg.fd
	}
	err = cmd.Start()
	for _, f := range files {
		f.Close()
	}
	if err != nil {
		return res, fmt.Errorf("%w: %v", errNoSandbox, err)
	}
	if err := mapIDs(cmd.Process.Pid, id); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return res, fmt.Errorf("%w: %v", errNoSandbox, err)
	}
	if _, err := syncW.Write([]byte{1}); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return res, err
	}
	if ctl != nil {
		go serveUpstream(ctl)
	}
	timer := time.AfterFunc(timeout, func() { _ = cmd.Process.Kill() })
	err = cmd.Wait()
	timer.Stop()
	if err != nil {
		log, _ := os.ReadFile(filepath.Join(work, "netns.log"))
		return res, fmt.Errorf("the sandbox's helper: %v: %s", err, tail(string(log), 400))
	}
	out, err := os.ReadFile(spec.Result)
	if err != nil {
		return res, err
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return res, err
	}
	if ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
		res.CPUMS = (time.Duration(ru.Utime.Nano()) + time.Duration(ru.Stime.Nano())).Milliseconds()
		res.MaxRSSKB = ru.Maxrss
	}
	if res.Error != "" && len(res.Runs) == 0 {
		return res, fmt.Errorf("%w: %s", errNoSandbox, res.Error)
	}
	return res, nil
}

// cgroup is a review's own group in Options.Cgroup, a delegated cgroup v2
// directory: memory.max and pids.max bound the helper and all it starts,
// and at the end whatever is still in it is killed.
type cgroup struct {
	dir          string
	fd           int
	memory, pids int64
}

var cgroups atomic.Int64

func newCgroup(parent string, memory, pids int64) (*cgroup, error) {
	sweep(parent)
	ctl := filepath.Join(parent, "cgroup.subtree_control")
	raw, err := os.ReadFile(ctl)
	if err != nil {
		return nil, fmt.Errorf("the review's cgroup: %w", err)
	}
	var need []string
	for _, c := range []string{"memory", "pids"} {
		if !slices.Contains(strings.Fields(string(raw)), c) {
			need = append(need, "+"+c)
		}
	}
	if len(need) > 0 {
		if err := os.WriteFile(ctl, []byte(strings.Join(need, " ")), 0o644); err != nil {
			return nil, fmt.Errorf("the review's cgroup %s: %s: %w (a delegated cgroup holding no process is needed)", parent, strings.Join(need, " "), err)
		}
	}
	cg := &cgroup{dir: filepath.Join(parent, fmt.Sprintf("review-%d-%d", os.Getpid(), cgroups.Add(1))), fd: -1, memory: memory, pids: pids}
	if err := os.Mkdir(cg.dir, 0o755); err != nil {
		return nil, fmt.Errorf("the review's cgroup: %w", err)
	}
	for file, v := range map[string]int64{"memory.max": memory, "pids.max": pids} {
		if err := os.WriteFile(filepath.Join(cg.dir, file), []byte(strconv.FormatInt(v, 10)), 0o644); err != nil {
			cg.remove()
			return nil, fmt.Errorf("the review's cgroup: %w", err)
		}
	}
	// Not past the limit into swap, where the kernel accounts it.
	_ = os.WriteFile(filepath.Join(cg.dir, "memory.swap.max"), []byte("0"), 0o644)
	if cg.fd, err = unix.Open(cg.dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0); err != nil {
		cg.remove()
		return nil, fmt.Errorf("the review's cgroup: %w", err)
	}
	return cg, nil
}

// sweep removes the groups of the runners that are gone, killed before
// they could remove their own; one that still holds a process stays.
func sweep(parent string) {
	dirs, _ := filepath.Glob(filepath.Join(parent, "review-*-*"))
	for _, d := range dirs {
		f := strings.Split(filepath.Base(d), "-")
		if pid, err := strconv.Atoi(f[1]); err == nil && pid > 0 && syscall.Kill(pid, 0) == syscall.ESRCH {
			_ = os.Remove(d)
		}
	}
}

// remove kills what is left in the group and removes it, giving the most
// memory (bytes) and processes it held.
func (cg *cgroup) remove() (memPeak, pidsPeak int64) {
	read := func(name string) int64 {
		raw, _ := os.ReadFile(filepath.Join(cg.dir, name))
		n, _ := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		return n
	}
	memPeak, pidsPeak = read("memory.peak"), read("pids.peak")
	if cg.fd >= 0 {
		unix.Close(cg.fd)
		cg.fd = -1
	}
	if os.WriteFile(filepath.Join(cg.dir, "cgroup.kill"), []byte("1"), 0o644) != nil {
		// Before Linux 5.14: what is listed, until nothing is.
		for i := 0; i < 50; i++ {
			raw, _ := os.ReadFile(filepath.Join(cg.dir, "cgroup.procs"))
			pids := strings.Fields(string(raw))
			if len(pids) == 0 {
				break
			}
			for _, p := range pids {
				if n, err := strconv.Atoi(p); err == nil {
					_ = syscall.Kill(n, syscall.SIGKILL)
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	for i := 0; i < 250; i++ {
		if err := os.Remove(cg.dir); err == nil || errors.Is(err, fs.ErrNotExist) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return memPeak, pidsPeak
}
