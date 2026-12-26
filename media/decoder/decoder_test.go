package decoder

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/media/decoder/decodertest"
	"github.com/kario-os/kario/sandbox"
	"github.com/kario-os/kario/subproc"
)

// standInEnv makes the test binary a decoder (TestConfined) trying what a
// decoder must not, in the directory it names; endEnv one (TestEnded) that
// burns CPU on every core, sleeps, fails or reads its input through and
// exits 3, as it says. serviceEnv makes it a service that starts a
// decoder on the file it names, through the decoders' socket socketEnv
// names where the install prefix has the relay (TestSocketGroups). Called
// as phone-decode it is the relay.
const (
	standInEnv = "DECODER_TEST_STAND_IN"
	endEnv     = "DECODER_TEST_END"
	serviceEnv = "DECODER_TEST_SERVICE"
	socketEnv  = "DECODER_TEST_SOCKET"
)

func TestMain(m *testing.M) {
	decodertest.Run()
	if filepath.Base(os.Args[0]) == RelayName {
		os.Exit(Relay(os.Args[1:]))
	}
	if input := os.Getenv(serviceEnv); input != "" {
		service(input)
		return
	}
	if dir := os.Getenv(standInEnv); dir != "" {
		standIn(dir)
		return
	}
	switch os.Getenv(endEnv) {
	case "burn":
		for range runtime.GOMAXPROCS(0) {
			go func() {
				for {
				}
			}()
		}
		select {}
	case "sleep":
		fmt.Printf("pid=%d\n", os.Getpid())
		time.Sleep(time.Minute)
	case "oom":
		raw, err := os.ReadFile("/proc/self/oom_score_adj")
		fmt.Printf("oom-score=%s\n", cmp.Or(strings.TrimSpace(string(raw)), errName(err)))
		time.Sleep(time.Minute)
	case "fail":
		os.Exit(1)
	case "read":
		fmt.Println("reading")
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(3)
	}
	os.Exit(m.Run())
}

// service starts a decoder on input as a service run from the test
// binary's install prefix has it (find), and prints what it wrote.
func service(input string) {
	// A decoder it starts itself (no socket) inherits its environment and
	// must be the stand-in, not another service.
	os.Unsetenv(serviceEnv)
	exe, err := os.Executable()
	if err != nil {
		fmt.Println("service-error=" + err.Error())
		os.Exit(1)
	}
	c := find(exe, os.Geteuid() == 0, os.Getenv(socketEnv))
	fmt.Println("config=" + c.String())
	f, err := os.Open(input)
	if err != nil {
		fmt.Println("service-error=" + err.Error())
		os.Exit(1)
	}
	in, err := Input(f)
	if err != nil {
		fmt.Println("service-error=" + err.Error())
		os.Exit(1)
	}
	cmd, err := c.Command(context.Background(), 5*time.Second, "ffprobe")
	if err != nil {
		fmt.Println("service-error=" + err.Error())
		os.Exit(1)
	}
	cmd.ExtraFiles = []*os.File{in}
	out, err := subproc.CombinedOutput(cmd)
	os.Stdout.Write(out)
	if err != nil {
		fmt.Println("service-error=" + err.Error())
		os.Exit(1)
	}
	os.Exit(0)
}

func errName(err error) string {
	var e unix.Errno
	switch {
	case err == nil:
		return "ok"
	case errors.As(err, &e):
		return unix.ErrnoName(e)
	}
	return err.Error()
}

// standIn reads the input it was handed (fd 3), tries the files, sockets
// and limits a decoder must not have, and reports.
func standIn(dir string) {
	fmt.Println("applied=" + os.Getenv(sandbox.Env))
	fmt.Printf("uid=%d\n", os.Getuid())
	groups, err := unix.Getgroups()
	if err != nil {
		fmt.Println("groups=" + errName(err))
	} else {
		ids := make([]string, len(groups))
		for i, g := range groups {
			ids[i] = strconv.Itoa(g)
		}
		fmt.Println("groups=" + strings.Join(ids, ","))
	}
	b, err := io.ReadAll(os.NewFile(3, "input"))
	fmt.Println("input=" + errName(err) + ":" + string(b))
	_, err = os.ReadFile("/dev/fd/3")
	fmt.Println("input-by-name=" + errName(err))
	_, err = os.ReadFile(filepath.Join(dir, "outside"))
	fmt.Println("outside=" + errName(err))
	fmt.Println("write=" + errName(os.WriteFile(filepath.Join(dir, "made"), []byte("x"), 0o600)))
	for name, family := range map[string]int{"socket-unix": unix.AF_UNIX, "socket-inet": unix.AF_INET} {
		fd, err := unix.Socket(family, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if err == nil {
			unix.Close(fd)
		}
		fmt.Println(name + "=" + errName(err))
	}
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err == nil {
		unix.Close(fds[0])
		unix.Close(fds[1])
	}
	fmt.Println("socketpair=" + errName(err))
	for name, res := range map[string]int{"cpu": unix.RLIMIT_CPU, "data": unix.RLIMIT_DATA} {
		var l unix.Rlimit
		_ = unix.Getrlimit(res, &l)
		fmt.Printf("%s=%d/%d\n", name, l.Cur, l.Max)
	}
}

// The decoders' policy: their own uid and namespaces, the network's empty,
// which stand in for Landlock where the kernel has none; Landlock lets
// them run their program and read the system's libraries, nothing else,
// no data directory, no device; no sockets; bounded CPU time (whole
// seconds, rounded up) and memory; the OOM killer's first. Without root
// only the layers that need none, and Landlock not to be done without.
func TestPolicy(t *testing.T) {
	c := Config{Launcher: "/usr/lib/phone/bin/phone-sandbox", Root: true}
	p := c.Policy("/usr/bin/ffprobe", 2500*time.Millisecond)
	if p.UID != UID || p.GID != 0 || !p.Namespaces || !p.LandlockOptional || p.Net || !p.Helper || !p.NoSockets || p.DataDir != "" || p.GPU {
		t.Errorf("policy %+v", p)
	}
	if p.CPU != 3 || p.Memory != Memory || p.OOMScore != OOMScore || OOMScore < 990 {
		t.Errorf("CPU %d s, memory %d, OOM score %d, want 3 s, %d and %d (after the apps' 990)", p.CPU, p.Memory, p.OOMScore, Memory, OOMScore)
	}
	if want := []string{"/usr/bin/ffprobe", "/lib", "/lib64", "/usr/lib", "/usr/lib64"}; !slices.Equal(p.Code, want) {
		t.Errorf("code %q, want %q", p.Code, want)
	}
	if len(p.ReadOnly) != 0 || !slices.Equal(p.ReadFiles, []string{"/etc/ld.so.cache"}) || len(p.Devices) != 0 {
		t.Errorf("read only %q, read files %q, devices %q", p.ReadOnly, p.ReadFiles, p.Devices)
	}
	c.Root = false
	if p := c.Policy("/usr/bin/ffprobe", 0); p.UID != 0 || p.Namespaces || p.LandlockOptional || p.CPU != 0 || !p.NoSockets || p.Memory != Memory || p.OOMScore != OOMScore {
		t.Errorf("without root: %+v", p)
	}
}

// stub puts an executable named name first on PATH and returns its path.
func stub(t *testing.T, name string) string {
	t.Helper()
	bin := t.TempDir()
	p := filepath.Join(bin, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	return p
}

// A decoder's command is the launcher with the policy of the program found
// on PATH; as root in fresh namespaces, the network's empty. As root
// without the launcher it does not run at all.
func TestCommand(t *testing.T) {
	ffprobe := stub(t, "ffprobe")
	c := Config{Launcher: "/usr/lib/phone/bin/phone-sandbox", Root: true}
	cmd, err := c.Command(context.Background(), 30*time.Second, "ffprobe", "-v", "error", "fd:")
	if err != nil {
		t.Fatal(err)
	}
	if len(cmd.Args) != 6 || cmd.Args[0] != c.Launcher || cmd.Args[2] != ffprobe || cmd.Args[5] != "fd:" {
		t.Fatalf("args %q", cmd.Args)
	}
	var sent sandbox.Policy
	if err := json.Unmarshal([]byte(cmd.Args[1]), &sent); err != nil || sent.UID != UID || !sent.NoSockets || sent.CPU != 30 || sent.Code[0] != ffprobe {
		t.Errorf("the launcher gets %s (%v)", cmd.Args[1], err)
	}
	const fresh = syscall.CLONE_NEWNS | syscall.CLONE_NEWPID | syscall.CLONE_NEWIPC | syscall.CLONE_NEWUTS | syscall.CLONE_NEWNET
	if cmd.SysProcAttr.Cloneflags&fresh != fresh || cmd.SysProcAttr.Pdeathsig != syscall.SIGKILL {
		t.Errorf("attributes %+v", cmd.SysProcAttr)
	}
	if _, err := (Config{Root: true}).Command(context.Background(), 0, "ffprobe"); !errors.Is(err, ErrUnconfined) {
		t.Errorf("as root without the launcher: %v", err)
	}
	if err := (Config{Root: true}).Check("ffprobe"); !errors.Is(err, ErrUnconfined) {
		t.Errorf("checked as root without the launcher: %v", err)
	}
	if err := c.Check("ffprobe"); err != nil {
		t.Errorf("checked with the launcher: %v", err)
	}
	if _, err := c.Command(context.Background(), 0, "ffmpeg"); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("a decoder not on PATH: %v", err)
	}
	if err := (Config{Root: true}).Check("ffmpeg"); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("checked, a decoder not on PATH: %v", err)
	}
	s := Config{Socket: "/run/phone/decoders.sock", Relay: "/usr/lib/phone/bin/phone-decode", Root: true}
	cmd, err = s.Command(context.Background(), 2500*time.Millisecond, "ffprobe", "-v", "error", "fd:")
	if err != nil {
		t.Fatalf("through the socket, without the launcher: %v", err)
	}
	if want := []string{s.Relay, s.Socket, "3", "ffprobe", "-v", "error", "fd:"}; !slices.Equal(cmd.Args, want) || cmd.Path != s.Relay {
		t.Errorf("through the socket: %s %q, want %q", cmd.Path, cmd.Args, want)
	}
	if cmd.WaitDelay != relayWait || cmd.SysProcAttr.Cloneflags != 0 || cmd.SysProcAttr.Pdeathsig != syscall.SIGKILL {
		t.Errorf("through the socket: wait %v, attributes %+v", cmd.WaitDelay, cmd.SysProcAttr)
	}
	if err := s.Check("ffprobe"); err != nil {
		t.Errorf("checked, through the socket: %v", err)
	}
	if _, err := s.Command(context.Background(), 0, "ffmpeg"); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("through the socket, a decoder not on PATH: %v", err)
	}
	if os.Geteuid() == 0 {
		t.Skip("the tests run as root: no command without root's policy")
	}
	c.Root = false
	if cmd, _ := c.Command(context.Background(), 0, "ffprobe"); cmd.SysProcAttr.Cloneflags != 0 || cmd.SysProcAttr.Pdeathsig != syscall.SIGKILL {
		t.Errorf("without root: attributes %+v", cmd.SysProcAttr)
	}
	c.Launcher = ""
	if cmd, _ := c.Command(context.Background(), 0, "ffprobe", "fd:"); len(cmd.Args) != 2 || cmd.Path != ffprobe {
		t.Errorf("unconfined: %s %q", cmd.Path, cmd.Args)
	}
}

// The launcher is lib/phone/bin's in the service's install prefix; the
// decoders' socket counts where the image listens there and has the relay
// beside the launcher, whoever the service runs as.
func TestFind(t *testing.T) {
	prefix := t.TempDir()
	exe := filepath.Join(prefix, "bin", "kario-system")
	socket := filepath.Join(prefix, "decoders.sock")
	if c := find(exe, true, socket); c.Launcher != "" || !c.Root || c.Socket != "" {
		t.Errorf("without a launcher: %+v", c)
	}
	l := filepath.Join(prefix, "lib", "phone", "bin", "phone-sandbox")
	r := filepath.Join(prefix, "lib", "phone", "bin", RelayName)
	if err := os.MkdirAll(filepath.Dir(l), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{l, socket} {
		if err := os.WriteFile(f, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if c := find(exe, false, socket); c.Launcher != l || c.Root || c.Socket != "" || c.Relay != "" {
		t.Errorf("beside the launcher, without the relay: %+v", c)
	}
	if err := os.WriteFile(r, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, root := range []bool{false, true} {
		if c := find(exe, root, socket); c.Launcher != l || c.Root != root || c.Socket != socket || c.Relay != r {
			t.Errorf("with the socket, root %v: %+v", root, c)
		}
	}
	if c := find(exe, false, filepath.Join(prefix, "none.sock")); c.Socket != "" || c.Relay != "" {
		t.Errorf("without the socket: %+v", c)
	}
}

// A decoder through the launcher reads the file handed to it, from the
// start of a description of its own, and nothing else: no other file by
// name, nor the handed one by /dev/fd/3; it writes no file and makes no
// socket of any family; its CPU time and memory are bounded. Without
// root: the layers that need none, Landlock where the kernel has it.
func TestConfined(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the decoder's uid could not run the test binary")
	}
	c := Config{Launcher: decodertest.Launcher(t)}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "outside"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "input"), []byte("the handed file"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(dir, "input"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	head := make([]byte, 4)
	if _, err := io.ReadFull(f, head); err != nil {
		t.Fatal(err)
	}
	in, err := Input(f)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	t.Setenv(standInEnv, dir)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := c.Command(context.Background(), 3*time.Second, exe)
	if err != nil {
		t.Fatal(err)
	}
	cmd.ExtraFiles = []*os.File{in}
	out, err := subproc.CombinedOutput(cmd)
	if err != nil {
		t.Fatalf("decoder: %v\n%s", err, out)
	}
	got := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			got[k] = v
		}
	}
	applied := sandbox.ParseApplied(got["applied"])
	t.Logf("applied: %s", got["applied"])
	want := map[string]string{"input": "ok:the handed file", "socket-unix": "EPERM", "socket-inet": "EPERM", "socketpair": "EPERM",
		"cpu": "3/3", "data": fmt.Sprintf("%d/%d", Memory, Memory)}
	if applied["landlock"] {
		want["input-by-name"], want["outside"], want["write"] = "EACCES", "EACCES", "EACCES"
	}
	if !applied["seccomp"] || !applied["rlimit"] {
		t.Errorf("applied %q, want seccomp and rlimit", got["applied"])
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q\n%s", k, got[k], v, out)
		}
	}
	if rest, err := io.ReadAll(f); err != nil || string(rest) != "handed file" {
		t.Errorf("the service's description read on to %q (%v): the decoder moved it", rest, err)
	}
}

// A service that may not open the handed file by name (not root: the
// Shell's library, an app's file) still hands it to its decoder from the
// start: its own description, rewound.
func TestInputNotOpenable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens the file again by name")
	}
	path := filepath.Join(t.TempDir(), "input")
	if err := os.WriteFile(path, []byte("the handed file"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(4, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	in, err := Input(f)
	if err != nil {
		t.Fatalf("a file the service may not open by name: %v", err)
	}
	defer in.Close()
	if got, err := io.ReadAll(in); err != nil || string(got) != "the handed file" {
		t.Errorf("read %q (%v), want the whole file", got, err)
	}
}

// A decoder the kernel killed at its CPU-time limit is told from one that
// failed or that its service killed: it ended as "signal: killed", as the
// service's own kill does.
func TestEnded(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the decoder's uid could not run the test binary")
	}
	c := Config{Launcher: decodertest.Launcher(t)}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(how string, kill bool) error {
		t.Helper()
		t.Setenv(endEnv, how)
		cmd, err := c.Command(context.Background(), time.Second, exe)
		if err != nil {
			t.Fatal(err)
		}
		if err := subproc.Start(cmd); err != nil {
			t.Fatal(err)
		}
		if kill {
			time.Sleep(200 * time.Millisecond)
			_ = cmd.Process.Kill()
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err = <-done:
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("%s: the decoder was not killed at its CPU-time limit", how)
		}
		t.Logf("%s: %v, CPU time %v", how, err, cmd.ProcessState.UserTime()+cmd.ProcessState.SystemTime())
		return c.Ended(cmd, time.Second, err)
	}
	if err := run("burn", false); !errors.Is(err, ErrCPU) || err.Error() != ErrCPU.Error()+" (1s)" {
		t.Errorf("burnt its CPU time: %v, want %v (1s)", err, ErrCPU)
	}
	for _, e := range []struct {
		how  string
		kill bool
	}{{"sleep", true}, {"fail", false}} {
		if err := run(e.how, e.kill); err == nil || errors.Is(err, ErrCPU) {
			t.Errorf("%s: %v", e.how, err)
		}
	}
	if err := (Config{}).Ended(&exec.Cmd{}, time.Second, errors.New("x")); errors.Is(err, ErrCPU) {
		t.Errorf("never started: %v", err)
	}
}

// A decoder the kernel killed at its limit counts as killed there however
// short of it wait4's time falls on a busy machine: beside short-lived
// threads on a GitHub runner the kernel's clock read 1 s at each kill and
// wait4 818 to 957 ms. Before, Ended wanted 90% of the limit (TestEnded
// failed 20 to 26 times in 30 there).
func TestAtLimit(t *testing.T) {
	for _, c := range []struct {
		used time.Duration
		want bool
	}{
		{0, false}, {200 * time.Millisecond, false}, {499 * time.Millisecond, false},
		{500 * time.Millisecond, true}, {818 * time.Millisecond, true}, {898 * time.Millisecond, true},
		{time.Second, true}, {1002 * time.Millisecond, true},
	} {
		if got := atLimit(c.used, time.Second); got != c.want {
			t.Errorf("SIGKILL after %v of a 1s limit: at the limit %v, want %v", c.used, got, c.want)
		}
	}
}
