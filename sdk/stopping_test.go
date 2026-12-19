package sdk

import (
	"os"
	"os/exec"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// termAppEnv has TestTermApp play the app TestSIGTERMEndsTheApp stops.
const termAppEnv = "SDK_TERM_APP"

// TestTermApp is not a test: run as a child process it is an app that
// shows a page and exits with status 0 once Run returns nil.
func TestTermApp(t *testing.T) {
	if os.Getenv(termAppEnv) == "" {
		t.Skip("helper process")
	}
	a, err := New()
	if err != nil {
		os.Exit(3)
	}
	a.OnStart = func(string) { a.Reset(ui.Screen{ID: "main", Title: "running"}) }
	if a.Run() != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// The system stops an app with SIGTERM (systemd stopping its scope at a
// power-off or a restart, the Shell's own stop): Run returns nil and the
// app ends with status 0. Uncaught, the signal killed it, and as the first
// process of its pid namespace (an app on the device), which the signal
// cannot end, Go's runtime exited with status 2: the Shell recorded a
// crash of Messages and Settings at power-offs (round 018). The kernel
// lets an unprivileged user make such a namespace in a user namespace of
// its own; where it does not, that case is skipped.
func TestSIGTERMEndsTheApp(t *testing.T) {
	ns := &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWPID,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}}}
	for _, c := range []struct {
		name string
		attr *syscall.SysProcAttr
	}{{"first process of its pid namespace", ns}, {"process of its own", nil}} {
		t.Run(c.name, func(t *testing.T) {
			fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			shell, child := os.NewFile(uintptr(fds[0]), "shell"), os.NewFile(uintptr(fds[1]), "app")
			defer shell.Close()
			cmd := exec.Command(os.Args[0], "-test.run=^TestTermApp$")
			cmd.Env = append(os.Environ(), termAppEnv+"=1", "PHONE_UI_FD=3", "PHONE_APP_ID=test.term")
			cmd.ExtraFiles = []*os.File{child}
			cmd.SysProcAttr = c.attr
			if err := cmd.Start(); err != nil {
				if c.attr != nil {
					t.Skipf("no pid namespace of its own for the app: %v", err)
				}
				t.Fatal(err)
			}
			child.Close()
			t.Cleanup(func() { _ = cmd.Process.Kill() })
			exited := make(chan error, 1)
			go func() { exited <- cmd.Wait() }()
			conn := wire.New(shell)
			msgs := make(chan ui.Msg, 16)
			go func() {
				defer close(msgs)
				for {
					var m ui.Msg
					if conn.Recv(&m) != nil {
						return
					}
					msgs <- m
				}
			}()
			until := func(what string, ok func(ui.Msg) bool) {
				t.Helper()
				for timeout := time.After(10 * time.Second); ; {
					select {
					case m, open := <-msgs:
						if !open {
							t.Fatalf("the app exited before its %s: %v", what, <-exited)
						}
						if ok(m) {
							return
						}
					case <-timeout:
						t.Fatalf("no %s from the app in 10 s", what)
					}
				}
			}
			until("hello", func(m ui.Msg) bool { return m.T == ui.MsgHello })
			if err := conn.Send(ui.Msg{T: ui.MsgStart}); err != nil {
				t.Fatal(err)
			}
			until("page", func(m ui.Msg) bool { return m.Screen != nil })
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-exited:
				if err != nil {
					t.Fatalf("ended with %v after SIGTERM, want status 0", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("still running 10 s after SIGTERM")
			}
		})
	}
}

// About to be stopped in the background (ui.EventStopping, the end of the
// connection right after, as the Shell sends them): the app hears the
// event, then hands over its state as it is now, before Run returns.
func TestStoppingHandsOverTheState(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell := wire.New(os.NewFile(uintptr(fds[1]), "shell"))
	defer shell.Close()
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	a, err := New()
	if err != nil {
		t.Fatal(err)
	}
	var heard []string
	n := 1
	a.OnEvent = func(name, value string) {
		heard = append(heard, "event "+name)
		n = 2
	}
	a.OnSave = func() any {
		heard = append(heard, "save")
		return map[string]int{"n": n}
	}
	ran := make(chan error, 1)
	go func() { ran <- a.Run() }()
	var m ui.Msg
	if err := shell.Recv(&m); err != nil || m.T != ui.MsgHello {
		t.Fatalf("hello: %+v %v", m, err)
	}
	for _, m := range []ui.Msg{{T: ui.MsgStart}, {T: ui.MsgEvent, Event: ui.EventStopping}} {
		if err := shell.Send(m); err != nil {
			t.Fatal(err)
		}
	}
	if err := shell.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 4)
	go func() {
		defer close(got)
		for {
			var m ui.Msg
			if shell.Recv(&m) != nil {
				return
			}
			if m.T == ui.MsgState {
				got <- string(m.Data)
			}
		}
	}()
	<-ran
	a.conn.Close()
	var states []string
	for s := range got {
		states = append(states, s)
	}
	if !slices.Equal(states, []string{`{"n":2}`}) || !slices.Equal(heard, []string{"event stopping", "save"}) {
		t.Fatalf("states %q, heard %q", states, heard)
	}
}
