package shellcmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/shell"
)

// TestShellProcess is not a test: run as a child process it is phone-shell
// with the arguments in PHONE_TEST_SHELL_ARGS (one a line).
func TestShellProcess(t *testing.T) {
	args := os.Getenv("PHONE_TEST_SHELL_ARGS")
	if args == "" {
		t.Skip("helper process")
	}
	os.Args = append([]string{"phone-shell"}, strings.Split(args, "\n")...)
	Main()
}

// goneShell runs phone-shell in the device mode, with env added, on a
// renderer that answers at its first start, takes a frame and dies, and
// exits before its hello at every start after that (the display held by
// the one before, a GPU that hangs); the Shell gives up on it after a
// second (RendererGoneEnv). With app, the developer's app there is opened
// at start, the renderer answers once the app has written its pid there,
// and the test's end ends the app. It returns the Shell's output once the
// Shell has exited.
func goneShell(t *testing.T, app string, env ...string) (string, error) {
	t.Helper()
	bin, _, _ := fakeServices(t, nil)
	prefix := filepath.Dir(bin)
	apps := filepath.Join(prefix, "share", "phone", "apps", "x")
	if err := os.MkdirAll(apps, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(apps, "manifest.json"), []byte(`{"id": "com.test.x", "name": "x", "exec": "true"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	renderer, started := filepath.Join(prefix, "renderer"), filepath.Join(prefix, "renderer.started")
	args := []string{"--services", "spawn", "--sim-dir", prefix, "--prefix", prefix, "--device", "bar-t9", "--gui", renderer, "--gui-fallback", ""}
	wait := ""
	if app != "" {
		args = append(args, "--dev-app", app)
		wait = "while [ ! -e " + filepath.Join(app, "pid") + " ]; do sleep 0.05; done\n"
		t.Cleanup(func() {
			raw, _ := os.ReadFile(filepath.Join(app, "pid"))
			if pid, _ := strconv.Atoi(strings.TrimSpace(string(raw))); pid > 0 && appRunning(pid) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		})
	}
	script := "#!/bin/sh\n[ -e " + started + " ] && exit 1\n: > " + started + "\n" + wait + "read hello\n" +
		`echo '{"t":"ready","proto":"phone.frame/1","renderer":{"name":"once"},"features":["snap"]}'` + "\nread frame\nexit 1\n"
	if err := os.WriteFile(renderer, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestShellProcess$")
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "NOTIFY_SOCKET=") && !strings.HasPrefix(kv, "PHONE_FDSTORE=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "GODEBUG=disablethp=1", shell.RendererGoneEnv+"=1", "PHONE_TEST_SHELL_ARGS="+strings.Join(args, "\n"))
	cmd.Env = append(cmd.Env, env...)
	done := make(chan error, 1)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return out.String(), err
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("the Shell went on without a renderer:\n%s", out.String())
	}
	return "", nil
}

// A renderer that does not come back ends the Shell failed once the Shell
// has tried it for long enough: phone-display.service restarts only a
// Shell that failed, and one that exited with status 0 left the panel
// black until the phone restarted.
func TestRendererGoneForGoodFailsTheShell(t *testing.T) {
	out, err := goneShell(t, "")
	if !strings.Contains(out, "PHONE-GUI-READY") || !strings.Contains(out, "PHONE-GUI-EXIT") {
		t.Fatalf("the renderer did not come up and go:\n%s", out)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() == 0 {
		t.Fatalf("the Shell without a renderer exited %v, want a failure systemd restarts:\n%s", err, out)
	}
}

// notifyStore stands in for systemd's fd store behind a NOTIFY_SOCKET: it
// keeps the descriptors the Shell stores, and what it was told.
type notifyStore struct {
	sock string
	mu   sync.Mutex
	told []string
}

func newNotifyStore(t *testing.T, sock string) *notifyStore {
	t.Helper()
	ln, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: sock, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	s := &notifyStore{sock: sock}
	var kept []*os.File
	done := make(chan struct{})
	t.Cleanup(func() {
		ln.Close()
		<-done
		for _, f := range kept {
			f.Close()
		}
	})
	go func() {
		defer close(done)
		buf, oob := make([]byte, 4096), make([]byte, 4096)
		for {
			n, oobn, _, _, err := ln.ReadMsgUnix(buf, oob)
			if err != nil {
				return
			}
			msgs, _ := syscall.ParseSocketControlMessage(oob[:oobn])
			for _, m := range msgs {
				fds, _ := syscall.ParseUnixRights(&m)
				for _, fd := range fds {
					kept = append(kept, os.NewFile(uintptr(fd), "stored"))
				}
			}
			s.mu.Lock()
			s.told = append(s.told, string(buf[:n]))
			s.mu.Unlock()
		}
	}()
	return s
}

func (s *notifyStore) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.told, " | ")
}

// appRunning says whether pid is still the app a test started: its script
// or the sleep it became (a zombie's command line is empty).
func appRunning(pid int) bool {
	raw, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	return strings.Contains(string(raw), "stays") || string(raw) == "sleep\x00120\x00"
}

// A Shell that gives up on its renderer leaves the apps to the Shell
// systemd starts next, as its crash does, when their connections are in
// the fd store; without it (a developer machine) it ends them. Before, it
// ended them either way, and the phone came back with no app running.
func TestRendererGoneForGoodLeavesTheApps(t *testing.T) {
	for _, store := range []bool{true, false} {
		name := "none"
		if store {
			name = "fdstore"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			app := filepath.Join(dir, "app")
			if err := os.MkdirAll(app, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(app, "manifest.json"), []byte(`{"id": "com.test.stays", "name": "stays", "exec": "stays"}`), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(app, "stays"), []byte("#!/bin/sh\necho $$ > "+filepath.Join(app, "pid")+"\nexec sleep 120\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			var env []string
			var stored *notifyStore
			if store {
				stored = newNotifyStore(t, filepath.Join(dir, "notify"))
				env = []string{"PHONE_FDSTORE=1", "NOTIFY_SOCKET=" + stored.sock}
			}
			out, err := goneShell(t, app, env...)
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() == 0 || !strings.Contains(out, "PHONE-GUI-EXIT") {
				t.Fatalf("the Shell exited %v, want it to give up on its renderer:\n%s", err, out)
			}
			raw, err := os.ReadFile(filepath.Join(app, "pid"))
			pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil || pid <= 0 {
				t.Fatalf("the app did not start (%v):\n%s", err, out)
			}
			if !store {
				for end := time.Now().Add(5 * time.Second); appRunning(pid); time.Sleep(20 * time.Millisecond) {
					if time.Now().After(end) {
						t.Fatalf("the app (pid %d) outlived the Shell without the fd store", pid)
					}
				}
				return
			}
			time.Sleep(300 * time.Millisecond)
			if !appRunning(pid) {
				t.Fatalf("the app (pid %d) did not outlive the Shell that gave up on its renderer:\n%s", pid, out)
			}
			if want := fmt.Sprintf("FDNAME=app-com.test.stays-%d", pid); !strings.Contains(stored.String(), want) {
				t.Errorf("the fd store was told %q, not %s", stored, want)
			}
		})
	}
}

// A stop (systemd's SIGTERM) ends the device-mode Shell with status 143
// once it has shut down (Core.Terminate): the data usage is written down.
// Under go test -race no race may be reported.
func TestSIGTERMShutsTheShellDown(t *testing.T) {
	bin, _, state := fakeServices(t, nil)
	prefix := filepath.Dir(bin)
	apps := filepath.Join(prefix, "share", "phone", "apps", "x")
	if err := os.MkdirAll(apps, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(apps, "manifest.json"), []byte(`{"id": "com.test.x", "name": "x", "exec": "true"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	renderer := filepath.Join(prefix, "renderer")
	script := "#!/bin/sh\nread hello\n" +
		`echo '{"t":"ready","proto":"phone.frame/1","renderer":{"name":"stays"},"features":["snap"]}'` + "\nexec cat >/dev/null\n"
	if err := os.WriteFile(renderer, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestShellProcess$")
	cmd.Env = append(os.Environ(), "GODEBUG=disablethp=1", "PHONE_TEST_SHELL_ARGS="+strings.Join([]string{
		"--services", "spawn", "--sim-dir", prefix, "--prefix", prefix, "--device", "bar-t9", "--gui", renderer, "--gui-fallback", ""}, "\n"))
	pr, pw := io.Pipe()
	var out strings.Builder
	w := io.MultiWriter(&out, pw)
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		pw.Close()
		done <- err
	}()
	ready := make(chan bool, 1)
	go func() {
		lines := bufio.NewScanner(pr)
		for lines.Scan() {
			if strings.HasPrefix(lines.Text(), "PHONE-GUI-READY") {
				ready <- true
				break
			}
		}
		close(ready)
		_, _ = io.Copy(io.Discard, pr)
	}()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatalf("the Shell ended before its renderer was up: %v\n%s", <-done, out.String())
		}
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("the renderer did not come up:\n%s", out.String())
	}
	usage := filepath.Join(state, "shell", "data-usage.json")
	if _, err := os.Stat(usage); err == nil {
		t.Fatalf("%s is there before the stop", usage)
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	var err error
	select {
	case err = <-done:
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("the Shell went on after SIGTERM:\n%s", out.String())
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 143 {
		t.Fatalf("the stopped Shell exited %v, want status 143:\n%s", err, out.String())
	}
	if _, err := os.Stat(usage); err != nil {
		t.Errorf("the Shell did not shut down (the data usage is not written down): %v", err)
	}
	if strings.Contains(out.String(), "WARNING: DATA RACE") {
		t.Errorf("a data race:\n%s", out.String())
	}
}
