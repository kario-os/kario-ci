package shellcmd

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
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

// A renderer that cannot be started again (it died, and the next one does
// not answer: the display held by the one before, a GPU that hangs) ends
// the Shell failed: phone-display.service restarts only a Shell that
// failed, and one that exited with status 0 left the panel black until the
// phone restarted.
func TestRendererGoneForGoodFailsTheShell(t *testing.T) {
	bin, _, _ := fakeServices(t, nil)
	prefix := filepath.Dir(bin)
	apps := filepath.Join(prefix, "share", "phone", "apps", "x")
	if err := os.MkdirAll(apps, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(apps, "manifest.json"), []byte(`{"id": "com.test.x", "name": "x", "exec": "true"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// The first renderer answers, takes a frame and dies; the next one
	// exits before it says hello.
	renderer, started := filepath.Join(prefix, "renderer"), filepath.Join(prefix, "renderer.started")
	script := "#!/bin/sh\n[ -e " + started + " ] && exit 1\n: > " + started + "\nread hello\n" +
		`echo '{"t":"ready","proto":"phone.frame/1","renderer":{"name":"once"},"features":["snap"]}'` + "\nread frame\nexit 1\n"
	if err := os.WriteFile(renderer, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestShellProcess$")
	cmd.Env = append(os.Environ(), "GODEBUG=disablethp=1", "PHONE_TEST_SHELL_ARGS="+strings.Join([]string{
		"--services", "spawn", "--sim-dir", prefix, "--prefix", prefix, "--device", "bar-t9", "--gui", renderer, "--gui-fallback", ""}, "\n"))
	done := make(chan error, 1)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("the Shell went on without a renderer:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "PHONE-GUI-READY") || !strings.Contains(out.String(), "PHONE-GUI-EXIT") {
		t.Fatalf("the renderer did not come up and go:\n%s", out.String())
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() == 0 {
		t.Fatalf("the Shell without a renderer exited %v, want a failure systemd restarts:\n%s", err, out.String())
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
