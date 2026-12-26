package decoder

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/media/decoder/decodertest"
	"github.com/kario-os/kario/subproc"
)

// fields are a stand-in's key=value lines.
func fields(out []byte) map[string]string {
	got := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			got[k] = v
		}
	}
	return got
}

// listen is the decoders' socket at a new path in dir, each connection
// answered as phone-decoders.socket's instances answer theirs, by Serve
// with c; served gets what each Serve returned.
func listen(t *testing.T, dir string, c Config) (path string, served <-chan error) {
	t.Helper()
	path = filepath.Join(dir, "decoders.sock")
	l, err := net.ListenUnix("unixpacket", &net.UnixAddr{Name: path, Net: "unixpacket"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 16)
	go func() {
		for {
			conn, err := l.AcceptUnix()
			if err != nil {
				return
			}
			f, err := conn.File()
			conn.Close()
			if err != nil {
				errs <- err
				continue
			}
			go func() {
				defer f.Close()
				errs <- Serve(c, f)
			}()
		}
	}()
	return path, errs
}

// runnable lays out an install prefix every user may run from, as the
// image's /usr: the test binary as bin/decoder.test, linked as
// bin/ffprobe and as lib/phone/bin's phone-sandbox and phone-decode; bin
// is the PATH. As root a decoder runs as UID, which must reach it.
func runnable(t *testing.T) string {
	t.Helper()
	exe, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "decoder-prefix")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	bin, lib := filepath.Join(dir, "bin"), filepath.Join(dir, "lib", "phone", "bin")
	for _, d := range []string{dir, bin, filepath.Join(dir, "lib"), filepath.Dir(lib), lib} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "decoder.test"), exe, 0o755); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		filepath.Join(bin, "ffprobe"):       "decoder.test",
		filepath.Join(lib, "phone-sandbox"): "../../../bin/decoder.test",
		filepath.Join(lib, RelayName):       "../../../bin/decoder.test",
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	return dir
}

// fake is a decoders' socket whose instance runs no decoder: it answers
// each request with give's reply for it and the descriptors it handed.
func fake(t *testing.T, give func(request, []*os.File) reply) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "decoders.sock")
	l, err := net.ListenUnix("unixpacket", &net.UnixAddr{Name: path, Net: "unixpacket"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.AcceptUnix()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				f, err := conn.File()
				if err != nil {
					return
				}
				defer f.Close()
				fd := int(f.Fd())
				req, files, err := readRequest(fd, requestWait)
				if err != nil {
					_ = refuse(fd, err)
					return
				}
				r := give(req, files)
				for _, h := range files {
					h.Close()
				}
				_ = answer(fd, r)
			}()
		}
	}()
	return path
}

// The relay hands its 0, 1 and 2 and the descriptors its service gave it
// with its request, and ends as the instance says the decoder ended: its
// exit status; 128 and the signal that killed it, SIGKILL as itself;
// cpuExit at its CPU-time limit; failExit, why on its standard error,
// when it did not run.
func TestRelay(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	relay := filepath.Join(t.TempDir(), RelayName)
	if err := os.Symlink(exe, relay); err != nil {
		t.Fatal(err)
	}
	var (
		mu     sync.Mutex
		got    request
		handed int
	)
	socket := fake(t, func(r request, files []*os.File) reply {
		mu.Lock()
		got, handed = r, len(files)
		mu.Unlock()
		var want reply
		_ = json.Unmarshal([]byte(r.Args[0]), &want)
		return want
	})
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	for _, c := range []struct {
		reply  reply
		exit   int
		signal syscall.Signal
		why    string
	}{
		{reply{}, 0, 0, ""},
		{reply{Exit: 3}, 3, 0, ""},
		{reply{Signal: int(syscall.SIGTERM)}, 128 + int(syscall.SIGTERM), 0, ""},
		{reply{Signal: int(syscall.SIGKILL)}, -1, syscall.SIGKILL, ""},
		{reply{Signal: int(syscall.SIGKILL), CPU: true}, cpuExit, 0, ""},
		{reply{Error: "no ffmpeg on PATH"}, failExit, 0, RelayName + ": no ffmpeg on PATH"},
	} {
		raw, _ := json.Marshal(c.reply)
		cmd := exec.Command(relay, socket, "7", "ffmpeg", string(raw))
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		cmd.ExtraFiles = []*os.File{r, w}
		_ = cmd.Run()
		ws, _ := cmd.ProcessState.Sys().(syscall.WaitStatus)
		switch {
		case c.signal != 0 && (!ws.Signaled() || ws.Signal() != c.signal):
			t.Errorf("%s: the relay ended %v, want killed by %v", raw, cmd.ProcessState, c.signal)
		case c.signal == 0 && ws.ExitStatus() != c.exit:
			t.Errorf("%s: the relay ended %v, want exit status %d", raw, cmd.ProcessState, c.exit)
		case strings.TrimSpace(stderr.String()) != c.why:
			t.Errorf("%s: the relay said %q, want %q", raw, stderr.String(), c.why)
		}
		mu.Lock()
		if got.Program != "ffmpeg" || got.CPU != 7 || !slices.Equal(got.Args, []string{string(raw)}) || handed != 5 {
			t.Errorf("%s: the instance got %+v and %d descriptors, want 0, 1, 2 and the 2 handed", raw, got, handed)
		}
		mu.Unlock()
	}
	for _, c := range []struct {
		args []string
		why  string
	}{
		{[]string{socket, "1", "sh"}, `no decoder "sh"`},
		{[]string{filepath.Join(t.TempDir(), "none.sock"), "1", "ffmpeg"}, "the decoders' socket"},
		{[]string{socket, "a second", "ffmpeg"}, "CPU time"},
		{[]string{socket, "1"}, "usage"},
	} {
		out, err := exec.Command(relay, c.args...).CombinedOutput()
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != failExit || !strings.Contains(string(out), c.why) {
			t.Errorf("%q: %v, %q, want exit status %d and %q", c.args, err, out, failExit, c.why)
		}
	}
}

// A request may name FFmpeg's two programs, AMR-NB's encoder and audiod's
// MIDI synthesizer, by name only. Before 2026-12-21 phone-midi was refused.
func TestRequestPrograms(t *testing.T) {
	for _, p := range []string{"ffprobe", "ffmpeg", "phone-amrenc", "phone-midi"} {
		if err := (request{Program: p}).check(); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	for _, p := range []string{"/usr/bin/phone-midi", "phone-midi2", "sh"} {
		if err := (request{Program: p}).check(); err == nil {
			t.Errorf("%s taken", p)
		}
	}
}

// An instance runs no decoder for a request that is not one: a program
// other than ffprobe, ffmpeg, phone-amrenc and phone-midi, a CPU time out of
// bounds, without 0, 1 and 2, more descriptors than it takes; the relay reads why.
func TestServeRefuses(t *testing.T) {
	stdio := []int{0, 1, 2}
	for _, c := range []struct {
		name string
		req  string
		fds  []int
		why  string
	}{
		{"a shell", `{"program":"sh"}`, stdio, `no decoder "sh"`},
		{"a path", `{"program":"/usr/bin/ffmpeg"}`, stdio, "no decoder"},
		{"CPU time below", `{"program":"ffmpeg","cpu":-1}`, stdio, "CPU time"},
		{"CPU time above", fmt.Sprintf(`{"program":"ffmpeg","cpu":%d}`, maxCPU+1), stdio, "CPU time"},
		{"no 1 and 2", `{"program":"ffmpeg"}`, []int{0}, "descriptors"},
		{"too many", `{"program":"ffmpeg"}`, slices.Repeat(stdio, 3), "more than"},
		{"not JSON", `ffmpeg -i x`, stdio, "the request"},
	} {
		t.Run(c.name, func(t *testing.T) {
			fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			conn := os.NewFile(uintptr(fds[0]), "connection")
			defer conn.Close()
			defer unix.Close(fds[1])
			if err := unix.Sendmsg(fds[1], []byte(c.req), unix.UnixRights(c.fds...), nil, 0); err != nil {
				t.Fatal(err)
			}
			if err := Serve(Config{Launcher: "/nonexistent/phone-sandbox"}, conn); err == nil || !strings.Contains(err.Error(), c.why) {
				t.Errorf("Serve: %v, want %q", err, c.why)
			}
			b := make([]byte, 4096)
			n, err := unix.Read(fds[1], b)
			var r reply
			if err != nil || json.Unmarshal(b[:n], &r) != nil || !strings.Contains(r.Error, c.why) {
				t.Errorf("the relay read %q (%v), want %q", b[:max(n, 0)], err, c.why)
			}
		})
	}
}

// phone-decoderstart hands Refuse its connection as a File nothing else
// holds: garbage collected while Refuse waits for the request, it stays
// open, and the relay reads why. Before, the File's finalizer closed it
// and the relay's request was reset.
func TestRefuseKeepsConnection(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fds[1])
	refused := make(chan error, 1)
	go func() { refused <- Refuse(os.NewFile(uintptr(fds[0]), "connection"), errors.New("not for this peer")) }()
	for range 5 {
		runtime.GC()
		time.Sleep(20 * time.Millisecond)
	}
	if err := unix.Sendmsg(fds[1], []byte(`{"program":"ffprobe"}`), unix.UnixRights(0, 1, 2), nil, 0); err != nil {
		t.Errorf("the request: %v", err)
	}
	b := make([]byte, 4096)
	n, err := unix.Read(fds[1], b)
	var r reply
	if err != nil || json.Unmarshal(b[:n], &r) != nil || r.Error != "not for this peer" {
		t.Errorf("the relay read %q (%v), want why it was refused", b[:max(n, 0)], err)
	}
	select {
	case err := <-refused:
		if err == nil || err.Error() != "not for this peer" {
			t.Errorf("Refuse: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("Refuse did not return")
	}
}

// Through the decoders' socket a decoder runs on the relay's descriptors,
// confined as the instance's launcher has it, and the service sees it end
// as it did: its output, its exit status, the kernel's kill at its
// CPU-time limit (ErrCPU). A relay its service killed leaves no decoder.
func TestSocket(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the instance would run the decoder as its uid: TestSocketGroups")
	}
	launcher := decodertest.Launcher(t)
	dir := runnable(t)
	socket, served := listen(t, dir, Config{Launcher: launcher})
	c := Config{Socket: socket, Relay: filepath.Join(dir, "lib", "phone", "bin", RelayName)}
	instance := func() {
		t.Helper()
		select {
		case err := <-served:
			if err != nil {
				t.Errorf("the instance: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the instance did not end with its decoder")
		}
	}

	input := filepath.Join(dir, "input")
	if err := os.WriteFile(input, []byte("the handed file"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(input)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	in, err := Input(f)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	t.Setenv(standInEnv, dir)
	cmd, err := c.Command(context.Background(), 3*time.Second, "ffprobe")
	if err != nil {
		t.Fatal(err)
	}
	cmd.ExtraFiles = []*os.File{in}
	out, err := subproc.CombinedOutput(cmd)
	if err != nil {
		t.Fatalf("through the socket: %v\n%s", err, out)
	}
	got := fields(out)
	t.Logf("applied: %s", got["applied"])
	for k, v := range map[string]string{"input": "ok:the handed file", "socket-unix": "EPERM", "cpu": "3/3"} {
		if got[k] != v {
			t.Errorf("%s = %q, want %q\n%s", k, got[k], v, out)
		}
	}
	instance()
	t.Setenv(standInEnv, "")

	run := func(how string) error {
		t.Helper()
		t.Setenv(endEnv, how)
		cmd, err := c.Command(context.Background(), time.Second, "ffprobe")
		if err != nil {
			t.Fatal(err)
		}
		if err := subproc.Start(cmd); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err = <-done:
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("%s: the decoder was not killed at its CPU-time limit", how)
		}
		instance()
		return c.Ended(cmd, time.Second, err)
	}
	var ee *exec.ExitError
	if err := run("fail"); !errors.As(err, &ee) || ee.ExitCode() != 1 {
		t.Errorf("a decoder that failed: %v, want exit status 1", err)
	}
	if err := run("burn"); !errors.Is(err, ErrCPU) || err.Error() != ErrCPU.Error()+" (1s)" {
		t.Errorf("burnt its CPU time: %v, want %v (1s)", err, ErrCPU)
	}

	t.Setenv(endEnv, "sleep")
	cmd, err = c.Command(context.Background(), 0, "ffprobe")
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := subproc.Start(cmd); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	pid, perr := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(line), "pid="))
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if err != nil || perr != nil {
		t.Fatalf("the decoder said %q (%v, %v)", line, err, perr)
	}
	instance()
	if err := unix.Kill(pid, 0); err != unix.ESRCH {
		t.Errorf("the decoder (pid %d) outlived its relay: %v", pid, err)
	}
}

// phone-decoderstart hands Serve its connection as a File nothing else
// holds: garbage collected while the decoder runs, it stays open, and the
// relay ends as its decoder did. Before, the File's finalizer closed it
// under the decoder, and the relay read no answer: "answered nothing
// (refused, or its instance ended)", the gallery's video not opened.
func TestServeKeepsConnection(t *testing.T) {
	launcher, _ := decodertest.Recorder(t)
	dir := runnable(t)
	path := filepath.Join(dir, "decoders.sock")
	l, err := unix.Socket(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(l)
	if err := unix.Bind(l, &unix.SockaddrUnix{Name: path}); err != nil {
		t.Fatal(err)
	}
	if err := unix.Listen(l, 1); err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() {
		fd, _, err := unix.Accept4(l, unix.SOCK_CLOEXEC)
		if err != nil {
			served <- err
			return
		}
		served <- Serve(Config{Launcher: launcher}, os.NewFile(uintptr(fd), "connection"))
	}()

	t.Setenv(endEnv, "read")
	c := Config{Socket: path, Relay: filepath.Join(dir, "lib", "phone", "bin", RelayName)}
	cmd, err := c.Command(context.Background(), 0, "ffprobe")
	if err != nil {
		t.Fatal(err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := subproc.Start(cmd); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(stdout).ReadString('\n'); line != "reading\n" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("the decoder said %q (%v): %s", line, err, &stderr)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	for range 5 {
		runtime.GC()
		select {
		case err := <-ended:
			t.Fatalf("the relay ended while its decoder ran: %v: %s", err, &stderr)
		case <-time.After(20 * time.Millisecond):
		}
	}
	stdin.Close()
	select {
	case err := <-ended:
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 3 {
			t.Errorf("the relay ended %v, want exit status 3 as its decoder: %s", err, &stderr)
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("the relay did not end with its decoder")
	}
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("the instance: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("the instance did not end with its decoder")
	}
}

// A service that is not root, in a supplementary group, gets its decoder
// as the decoders' own user without groups: the socket's root instance
// starts it, not the service. Before the socket the decoder ran as the
// service's user, in its groups.
func TestSocketGroups(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root: the service's user and groups, and the instance's")
	}
	launcher := decodertest.Launcher(t)
	dir := runnable(t)
	input := filepath.Join(dir, "input")
	if err := os.WriteFile(input, []byte("the handed file"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(standInEnv, dir)
	socket, served := listen(t, dir, Config{Launcher: launcher, Root: true})
	cmd := exec.Command(filepath.Join(dir, "bin", "decoder.test"))
	cmd.Env = append(os.Environ(), serviceEnv+"="+input, socketEnv+"="+socket)
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 1000, Gid: 1000, Groups: []uint32{1001}}}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the service: %v\n%s", err, out)
	}
	got := fields(out)
	t.Logf("%s; applied: %s", got["config"], got["applied"])
	if got["uid"] != strconv.Itoa(UID) || got["groups"] != "" || got["input"] != "ok:the handed file" {
		t.Errorf("the decoder of a service running as 1000 in 1001 ran as %q in %q and read %q, want %d without groups\n%s",
			got["uid"], got["groups"], got["input"], UID, out)
	}
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("the instance: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("no instance answered the service")
	}
}

// A decoder is the kernel's OOM killer's first: its oom_score_adj is
// OOMScore, at least the apps' highest (990), whoever started it. Where
// Landlock keeps the decoder from its own /proc entry the test reads it
// there.
func TestOOMScore(t *testing.T) {
	launcher := decodertest.Launcher(t)
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		program = filepath.Join(runnable(t), "bin", "ffprobe")
	}
	t.Setenv(endEnv, "oom")
	cmd, err := (Config{Launcher: launcher}).Command(context.Background(), 0, program)
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := subproc.Start(cmd); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("the decoder said %q (%v)", line, err)
	}
	own := strings.TrimPrefix(strings.TrimSpace(line), "oom-score=")
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/oom_score_adj", cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	seen := strings.TrimSpace(string(raw))
	t.Logf("the decoder read %s in its /proc/self/oom_score_adj, %s in its /proc entry from outside", own, seen)
	for _, s := range []string{own, seen} {
		n, err := strconv.Atoi(s)
		if err != nil && s == own {
			continue
		}
		if err != nil || n < 900 || n != OOMScore {
			t.Errorf("the decoder's oom_score_adj is %s, want %d (at least 900)", s, OOMScore)
		}
	}
}
