package sandbox

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The checks run in a child process: a sandbox cannot be lifted again.
func TestMain(m *testing.M) {
	if dir := os.Getenv("SANDBOX_TEST_CHILD"); dir != "" {
		runtime.LockOSThread()
		child(dir)
		return
	}
	if dir := os.Getenv("SANDBOX_TEST_DEBUG"); dir != "" {
		runtime.LockOSThread()
		debugChild(dir)
		return
	}
	if dir := os.Getenv("SANDBOX_TEST_PRCTL"); dir != "" {
		runtime.LockOSThread()
		prctlChild(dir)
		return
	}
	if os.Getenv("SANDBOX_TEST_LIMITS") != "" {
		runtime.LockOSThread()
		limitsChild()
		return
	}
	if os.Getenv("SANDBOX_TEST_OOM") != "" {
		runtime.LockOSThread()
		oomChild()
		return
	}
	if os.Getenv("SANDBOX_TEST_EXECED") != "" {
		execedChild()
		return
	}
	if os.Getenv("SANDBOX_TEST_LISTEN") != "" {
		listenChild()
		return
	}
	if os.Getenv("SANDBOX_TEST_NETNS_CHECKS") != "" {
		netnsChecksChild()
		return
	}
	if dir := os.Getenv("SANDBOX_TEST_RUN"); dir != "" {
		runtime.LockOSThread()
		runChild(dir)
		return
	}
	if dir := os.Getenv("SANDBOX_TEST_CA"); dir != "" {
		runtime.LockOSThread()
		caChild(dir)
		return
	}
	os.Exit(m.Run())
}

func child(dir string) {
	data := filepath.Join(dir, "data")
	outside := filepath.Join(dir, "outside")
	_ = os.MkdirAll(data, 0o700)
	_ = os.MkdirAll(outside, 0o700)
	exe, _ := os.Executable()
	applied, err := Apply(Policy{DataDir: data, Code: []string{"/usr", "/lib", "/lib64", "/bin", filepath.Dir(exe)}, ReadOnly: []string{"/etc", "/proc"}})
	if err != nil {
		fmt.Println("apply:", err)
		os.Exit(1)
	}
	fmt.Println("applied=" + strings.Join(applied, ","))
	report := func(name string, err error) {
		switch {
		case err == nil:
			fmt.Println(name + "=ok")
		case errors.Is(err, unix.EPERM):
			fmt.Println(name + "=EPERM")
		case errors.Is(err, unix.EACCES):
			fmt.Println(name + "=EACCES")
		default:
			fmt.Println(name + "=" + err.Error())
		}
	}
	_, err = unix.KeyctlInt(unix.KEYCTL_GET_KEYRING_ID, unix.KEY_SPEC_SESSION_KEYRING, 0, 0, 0)
	report("keyctl", err)
	report("unshare", unix.Unshare(unix.CLONE_NEWUSER))
	_, err = unix.Mmap(-1, 0, 4096, unix.PROT_READ, unix.MAP_ANON|unix.MAP_PRIVATE)
	report("mmap", err)
	report("write-data", os.WriteFile(filepath.Join(data, "f"), []byte("x"), 0o600))
	report("write-outside", os.WriteFile(filepath.Join(outside, "f"), []byte("x"), 0o600))
	script := filepath.Join(data, "run.sh")
	_ = os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o700)
	report("exec-data", exec.Command(script).Run())
	report("exec-system", exec.Command("/bin/true").Run())
	var core unix.Rlimit
	_ = unix.Getrlimit(unix.RLIMIT_CORE, &core)
	fmt.Printf("core=%d\n", core.Max)
	socket := func(name string, domain, typ, proto int) {
		fd, err := unix.Socket(domain, typ|unix.SOCK_CLOEXEC, proto)
		if err == nil {
			unix.Close(fd)
		}
		fmt.Println(name + "=" + errName(err))
	}
	socket("socket-unix", unix.AF_UNIX, unix.SOCK_STREAM, 0)
	socket("socket-inet", unix.AF_INET, unix.SOCK_DGRAM, 0)
	socket("socket-route", unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_ROUTE)
	socket("socket-genl", unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_GENERIC)
	socket("socket-alg", unix.AF_ALG, unix.SOCK_SEQPACKET, 0)
	ioctl := func(name string, try func(fd int) error) {
		fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
		if err == nil {
			err = try(fd)
			unix.Close(fd)
		}
		fmt.Println(name + "=" + errName(err))
	}
	ifreq := func(req uint) func(int) error {
		return func(fd int) error {
			ifr, _ := unix.NewIfreq("lo")
			return unix.IoctlIfreq(fd, req, ifr)
		}
	}
	ioctl("ioctl-hwaddr", ifreq(unix.SIOCGIFHWADDR))
	ioctl("ioctl-permaddr", func(fd int) error { return permAddr(fd, "lo") })
	ioctl("ioctl-index", ifreq(unix.SIOCGIFINDEX))
	ioctl("ioctl-iwap", ifreq(siocgiwap))
	for _, c := range SelfChecks(data) {
		var key string
		switch c.Name {
		case tr.T("Read the network interfaces' MAC addresses through ioctl (SIOCGIFHWADDR, ethtool)"):
			key = "check-macs"
		case tr.T("Read the Wi-Fi access point and scan results through the wireless extensions (SIOCGIWAP, SIOCGIWSCAN)"):
			key = "check-wireless"
		default:
			continue
		}
		got := "allowed"
		if err := c.Try(); err != nil {
			got = "denied by " + DeniedBy(err)
		}
		fmt.Println(key + "=" + got)
	}
}

// debugChild applies a debug run's policy: core dumps, no seccomp, no
// Landlock.
func debugChild(dir string) {
	data := filepath.Join(dir, "data")
	_ = os.MkdirAll(data, 0o700)
	applied, err := Apply(Policy{DataDir: data, Code: []string{"/usr", "/lib", "/lib64", "/bin"}, Core: true, Skip: []string{SkipSeccomp, SkipLandlock}})
	if err != nil {
		fmt.Println("apply:", err)
		os.Exit(1)
	}
	fmt.Println("applied=" + strings.Join(applied, ","))
	var core unix.Rlimit
	_ = unix.Getrlimit(unix.RLIMIT_CORE, &core)
	fmt.Printf("core-unlimited=%v\n", core.Cur == unix.RLIM_INFINITY && core.Max == unix.RLIM_INFINITY)
	_, err = unix.KeyctlInt(unix.KEYCTL_GET_KEYRING_ID, unix.KEY_SPEC_SESSION_KEYRING, 0, 0, 0)
	fmt.Printf("keyctl-eperm=%v\n", errors.Is(err, unix.EPERM))
	err = os.WriteFile(filepath.Join(dir, "outside"), []byte("x"), 0o600)
	fmt.Printf("write-outside=%v\n", err == nil)
}

// limitsChild applies a helper's policy bounding CPU time and memory,
// without sockets, as the decoders' (package media/decoder) is. The bound
// is above what the process has mapped already, which the race detector's
// shadow memory makes much more under -race.
func limitsChild() {
	exe, _ := os.Executable()
	memory := vmData() + 256<<20
	applied, err := Apply(Policy{Helper: true, Code: []string{exe, "/lib", "/lib64", "/usr/lib", "/usr/lib64"},
		CPU: 7, Memory: memory, NoSockets: true})
	if err != nil {
		fmt.Println("apply:", err)
		os.Exit(1)
	}
	fmt.Println("applied=" + strings.Join(applied, ","))
	fmt.Printf("memory=%d\n", memory)
	for name, res := range map[string]int{"cpu": unix.RLIMIT_CPU, "data": unix.RLIMIT_DATA} {
		var l unix.Rlimit
		_ = unix.Getrlimit(res, &l)
		fmt.Printf("%s=%d/%d\n", name, l.Cur, l.Max)
	}
	mmap := func(name string, size int) {
		b, err := unix.Mmap(-1, 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_ANON|unix.MAP_PRIVATE)
		if err == nil {
			_ = unix.Munmap(b)
		}
		fmt.Println(name + "=" + errName(err))
	}
	mmap("mmap-within", 16<<20)
	mmap("mmap-past", int(memory))
	socket := func(name string, domain, typ, proto int) {
		fd, err := unix.Socket(domain, typ|unix.SOCK_CLOEXEC, proto)
		if err == nil {
			unix.Close(fd)
		}
		fmt.Println(name + "=" + errName(err))
	}
	socket("socket-unix", unix.AF_UNIX, unix.SOCK_STREAM, 0)
	socket("socket-inet", unix.AF_INET, unix.SOCK_DGRAM, 0)
	socket("socket-route", unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_ROUTE)
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err == nil {
		unix.Close(fds[0])
		unix.Close(fds[1])
	}
	fmt.Println("socketpair=" + errName(err))
}

// oomChild applies a helper's policy that places it for the OOM killer,
// without Landlock (which would keep it from /proc) or seccomp, and
// reports where it is placed then.
func oomChild() {
	applied, err := Apply(Policy{Helper: true, OOMScore: 900, Skip: []string{SkipLandlock, SkipSeccomp}})
	if err != nil {
		fmt.Println("apply:", err)
		os.Exit(1)
	}
	fmt.Println("applied=" + strings.Join(applied, ","))
	raw, err := os.ReadFile("/proc/self/oom_score_adj")
	fmt.Println("oom-score=" + cmp.Or(strings.TrimSpace(string(raw)), errName(err)))
}

// vmData is the private writable memory the process has mapped, what
// RLIMIT_DATA bounds.
func vmData() uint64 {
	raw, _ := os.ReadFile("/proc/self/status")
	for _, l := range strings.Split(string(raw), "\n") {
		if v, ok := strings.CutPrefix(l, "VmData:"); ok {
			kb, _ := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(v), " kB"), 10, 64)
			return kb << 10
		}
	}
	return 0
}

func childReport(t *testing.T, env string) map[string]string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), env+"="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	got := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			got[k] = v
		}
	}
	return got
}

// A debug run's policy (17-app-sandbox.md §2.1) lifts the core dump limit
// and leaves out the layers it names, and only those; a launch's policy
// keeps the limit at 0 (TestApply).
func TestApplyDebug(t *testing.T) {
	got := childReport(t, "SANDBOX_TEST_DEBUG")
	a := ParseApplied(got["applied"])
	if a["seccomp"] || a["landlock"] || !a["rlimit"] {
		t.Errorf("applied %q, want rlimit without seccomp and landlock", got["applied"])
	}
	want := map[string]string{"core-unlimited": "true", "keyctl-eperm": "false", "write-outside": "true"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

// A policy may bound CPU time and memory and take every socket away (the
// decoders', package media/decoder): the limits are the process's, a
// mapping past the memory fails, no socket of any family is made. None of
// it needs root.
func TestApplyLimits(t *testing.T) {
	if landlockABI() == 0 {
		t.Skip("no Landlock in this kernel, which a helper's policy needs (TestApplyHelperWithoutLandlock)")
	}
	got := childReport(t, "SANDBOX_TEST_LIMITS")
	t.Logf("applied: %s", got["applied"])
	want := map[string]string{"cpu": "7/7", "data": got["memory"] + "/" + got["memory"], "mmap-within": "ok", "mmap-past": "ENOMEM",
		"socket-unix": "EPERM", "socket-inet": "EPERM", "socket-route": "EPERM", "socketpair": "EPERM"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

// A policy places the process for the kernel's OOM killer
// (oom_score_adj) before it runs: the decoders' after every app (package
// media/decoder). Raising it needs no root.
func TestApplyOOMScore(t *testing.T) {
	got := childReport(t, "SANDBOX_TEST_OOM")
	if got["oom-score"] != "900" {
		t.Errorf("oom_score_adj %q after a policy placing it at 900 (applied %s)", got["oom-score"], got["applied"])
	}
}

func TestApply(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "SANDBOX_TEST_CHILD="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	got := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			got[k] = v
		}
	}
	t.Logf("applied: %s", got["applied"])
	// netlink's generic family is in every kernel: refused, it is the filter.
	// So is lo, whose MAC and permanent MAC the kernel gives anyone, and
	// SIOCGIWAP, which a kernel answers ENOTTY or EOPNOTSUPP for lo.
	want := map[string]string{"keyctl": "EPERM", "unshare": "EPERM", "mmap": "ok", "write-data": "ok", "exec-system": "ok", "core": "0",
		"socket-unix": "ok", "socket-inet": "ok", "socket-route": "ok", "socket-genl": "EPROTONOSUPPORT", "socket-alg": "EAFNOSUPPORT",
		"ioctl-hwaddr": "EPERM", "ioctl-permaddr": "EPERM", "ioctl-index": "ok", "check-macs": "denied by seccomp",
		"ioctl-iwap": "EPERM", "check-wireless": "denied by seccomp"}
	if ParseApplied(got["applied"])["landlock"] {
		want["write-outside"] = "EACCES"
		want["exec-data"] = "EACCES"
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q\n%s", k, got[k], v, out)
		}
	}
}

// runChild is root in user, mount and pid namespaces of its own, as
// phone-sandbox is in the Shell's: it puts dir/run where /run is and
// applies an app's policy (the network's with SANDBOX_TEST_RUN_NET).
func runChild(dir string) {
	withNet := os.Getenv("SANDBOX_TEST_RUN_NET") != ""
	data := filepath.Join(dir, "data")
	proc := filepath.Join(dir, "proc")
	_ = os.MkdirAll(data, 0o700)
	_ = os.MkdirAll(proc, 0o755)
	if err := unix.Mount(filepath.Join(dir, "run"), "/run", "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		fmt.Println("skip=no bind mount on /run: " + err.Error())
		return
	}
	if err := unix.Mount("proc", proc, "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		fmt.Println("skip=no /proc of a pid namespace: " + err.Error())
		return
	}
	_ = unix.Unmount(proc, 0)
	dial := func(path string) error {
		c, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			c.Close()
		}
		return err
	}
	fmt.Println("before-resolver=" + errName(dial(resolverSocket[0])))
	fmt.Println("before-bus=" + errName(dial(systemBus[0])))
	ro := []string{"/etc", "/proc"}
	if withNet {
		ro = append(ro, "/run/systemd/resolve")
	}
	exe, _ := os.Executable()
	applied, err := Apply(Policy{Namespaces: true, Net: withNet, DataDir: data,
		Code: []string{"/usr", "/lib", "/lib64", "/bin", filepath.Dir(exe)}, ReadOnly: ro})
	if err != nil {
		fmt.Println("apply:", err)
		os.Exit(1)
	}
	fmt.Println("applied=" + strings.Join(applied, ","))
	fmt.Println("resolver=" + errName(dial(resolverSocket[0])))
	fmt.Println("bus=" + errName(dial(systemBus[0])))
	_, err = os.ReadFile("/run/systemd/resolve/stub-resolv.conf")
	fmt.Println("resolv-conf=" + errName(err))
	fmt.Println("write-run=" + errName(os.WriteFile("/run/probe", nil, 0o600)))
	_ = os.Setenv(Env, strings.Join(applied, ","))
	for _, c := range SelfChecks(data) {
		if c.Name != tr.T("Ask the system's resolver without the network") && c.Name != tr.T("Reach the system bus") {
			continue
		}
		got := "skipped"
		if ParseApplied(strings.Join(applied, ","))[c.Needs] {
			got = "allowed"
			if err := c.Try(); err != nil {
				got = "denied by " + DeniedBy(err)
			}
		}
		fmt.Printf("check %s=%s\n", c.Name, got)
	}
}

// caChild is root in user, mount and pid namespaces of its own, as
// phone-sandbox is in the Shell's, on an image that allows a test CA (its
// mark is dir/mark): it applies an app's policy binding dir/bundle over the
// system's CA bundle, then reads and writes the system's path.
func caChild(dir string) {
	proc := filepath.Join(dir, "proc")
	_ = os.MkdirAll(proc, 0o755)
	if err := unix.Mount("proc", proc, "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		fmt.Println("skip=no /proc of a pid namespace: " + err.Error())
		return
	}
	_ = unix.Unmount(proc, 0)
	if _, err := os.Stat(SystemCAs); err != nil {
		fmt.Println("skip=no system CA bundle to bind over: " + err.Error())
		return
	}
	testCAMark = filepath.Join(dir, "mark")
	data := filepath.Join(dir, "data")
	_ = os.MkdirAll(data, 0o700)
	exe, _ := os.Executable()
	applied, err := Apply(Policy{Namespaces: true, DataDir: data, TestCA: filepath.Join(dir, "bundle"),
		Code: []string{"/usr", "/lib", "/lib64", "/bin", filepath.Dir(exe)}, ReadOnly: []string{"/etc", "/proc"}})
	if err != nil {
		fmt.Println("apply:", err)
		os.Exit(1)
	}
	fmt.Println("applied=" + strings.Join(applied, ","))
	if raw, err := os.ReadFile(SystemCAs); err != nil {
		fmt.Println("read=" + errName(err))
	} else {
		fmt.Println("read=" + strings.TrimSpace(string(raw)))
	}
	f, err := os.OpenFile(SystemCAs, os.O_WRONLY, 0)
	if err == nil {
		f.Close()
	}
	fmt.Println("write=" + errName(err))
}

// A policy's TestCA (the selftest's fetch-trust) is bound over the
// system's CA bundle in the process's own mount namespace: the process
// reads it by the system's path under Landlock and cannot write it; the
// caller's bundle is as it was. Without user, mount and pid namespaces for
// the child the test is skipped.
func TestApplyTestCA(t *testing.T) {
	dir := t.TempDir()
	const bundle = "# the selftest's authority"
	if err := os.WriteFile(filepath.Join(dir, "bundle"), []byte(bundle+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mark"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "SANDBOX_TEST_CA="+dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS | syscall.CLONE_NEWPID,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err != nil && !errors.As(err, &exit):
		t.Skipf("no user, mount and pid namespaces for the test: %v", err)
	case err != nil:
		t.Fatalf("child: %v\n%s", err, out)
	}
	got := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			got[k] = v
		}
	}
	if why, ok := got["skip"]; ok {
		t.Skip(why)
	}
	t.Logf("applied: %s", got["applied"])
	if got["read"] != bundle {
		t.Errorf("the process reads %q at %s, want %q\n%s", got["read"], SystemCAs, bundle, out)
	}
	// The read-only bind refuses before Landlock's open hook runs, or Landlock does.
	if w := got["write"]; w != "EROFS" && w != "EACCES" {
		t.Errorf("writing %s: %q, want EROFS or EACCES\n%s", SystemCAs, w, out)
	}
	if raw, _ := os.ReadFile(SystemCAs); strings.TrimSpace(string(raw)) == bundle {
		t.Error("the caller's CA bundle is the test's")
	}
}

// A policy's TestCA is bound only in a mount namespace of the process's
// own, and only on an image with the development images' mark: anywhere
// else Apply refuses it before it changes anything.
func TestApplyRefusesATestCA(t *testing.T) {
	old := testCAMark
	t.Cleanup(func() { testCAMark = old })
	testCAMark = filepath.Join(t.TempDir(), "mark")
	if err := testCARefusal(Policy{Namespaces: true}); err != nil {
		t.Errorf("a policy without a test CA: %v", err)
	}
	p := Policy{Namespaces: true, TestCA: "/run/ca.crt"}
	if err := testCARefusal(p); err == nil || AllowsTestCA() == nil {
		t.Errorf("a test CA on an image without the mark: %v", err)
	}
	if err := os.WriteFile(testCAMark, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := testCARefusal(p); err != nil {
		t.Errorf("a test CA on a development image: %v", err)
	}
	p.Namespaces = false
	if err := testCARefusal(p); err == nil {
		t.Error("a test CA without a mount namespace of the process's own")
	}
}

// An app's /run is empty, read-only, but for what its policy reads there:
// the system's has sockets any uid may connect to, which Landlock does not
// mediate. systemd-resolved's looks names up for an app without the
// network; the system bus leads to ModemManager. With the network the
// resolver's directory is bound back where it is. The test's /run has
// both sockets and the resolver's configuration; without user, mount and
// pid namespaces for the child the test is skipped.
func TestApplyEmptyRun(t *testing.T) {
	dir, err := os.MkdirTemp("", "run-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	resolve := filepath.Join(dir, "run", "systemd", "resolve")
	for _, d := range []string{resolve, filepath.Join(dir, "run", "dbus")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(resolve, "stub-resolv.conf"), []byte("nameserver 127.0.0.53\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{resolverSocket[0], systemBus[0]} {
		l, err := net.Listen("unix", filepath.Join(dir, p))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
	}
	resolverCheck, busCheck := "check "+tr.T("Ask the system's resolver without the network"), "check "+tr.T("Reach the system bus")
	for _, c := range []struct {
		name string
		net  bool
		want map[string]string
	}{
		{"without the network", false, map[string]string{"resolver": "ENOENT", "bus": "ENOENT", "resolv-conf": "ENOENT",
			"write-run": "EROFS", resolverCheck: "denied by ns", busCheck: "denied by ns"}},
		{"with the network", true, map[string]string{"resolver": "ok", "bus": "ENOENT", "resolv-conf": "ok",
			"write-run": "EROFS", resolverCheck: "skipped", busCheck: "denied by ns"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^$")
			cmd.Env = append(os.Environ(), "SANDBOX_TEST_RUN="+dir)
			if c.net {
				cmd.Env = append(cmd.Env, "SANDBOX_TEST_RUN_NET=1")
			}
			cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS | syscall.CLONE_NEWPID,
				UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
				GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}}
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			switch {
			case err != nil && !errors.As(err, &exit):
				t.Skipf("no user, mount and pid namespaces for the test: %v", err)
			case err != nil:
				t.Fatalf("child: %v\n%s", err, out)
			}
			got := map[string]string{}
			for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if k, v, ok := strings.Cut(l, "="); ok {
					got[k] = v
				}
			}
			if why, ok := got["skip"]; ok {
				t.Skip(why)
			}
			if got["before-resolver"] != "ok" || got["before-bus"] != "ok" {
				t.Fatalf("the test's /run: resolver %q, bus %q, want both ok\n%s", got["before-resolver"], got["before-bus"], out)
			}
			t.Logf("applied: %s", got["applied"])
			for k, v := range c.want {
				if got[k] != v {
					t.Errorf("%s = %q, want %q", k, got[k], v)
				}
			}
			if t.Failed() {
				t.Logf("child:\n%s", out)
			}
		})
	}
}
