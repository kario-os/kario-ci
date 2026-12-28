package camerad_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/camerad"
	"github.com/kario-os/kario/camerad/cameradtest"
	"github.com/kario-os/kario/media"
)

func TestMain(m *testing.M) {
	if os.Getenv(halSandboxEnv) != "" {
		runtime.LockOSThread()
		halSandboxChild()
		return
	}
	cameradtest.Run()
	os.Exit(m.Run())
}

// The cameras, by id whatever order libcamera has them in; lines that are
// not one are left out.
func TestList(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	listed := slices.Clone(cameradtest.Cameras)
	slices.Reverse(listed)
	cams, err := camerad.List(cameradtest.Config(t, cameradtest.Options{Log: log, Cameras: listed}), 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cams, cameradtest.Cameras) {
		t.Errorf("cameras %+v", cams)
	}
	if got := cameradtest.Log(log); !slices.Equal(got, []string{"list"}) {
		t.Errorf("log %q", got)
	}
}

// The helper's hello and surface: frames come in place, a focus request
// goes out and its sweep comes back, and closing the socket ends it.
func TestStart(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	h, err := camerad.Start(cameradtest.Config(t, cameradtest.Options{Log: log}), "back", 60, 80, 15, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if h.Hello.Model != "imx519" || h.Hello.W != 60 || h.Hello.H != 80 || h.Hello.Rotation != 270 || !h.Hello.Lens {
		t.Errorf("hello %+v", h.Hello)
	}
	deadline := time.Now().Add(5 * time.Second)
	for h.Seq() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	var top, left, right [3]byte
	if !h.View(func(f *media.Frame) {
		copy(top[:], f.Pix[(1*f.W+30)*3:])
		copy(left[:], f.Pix[(60*f.W+5)*3:])
		copy(right[:], f.Pix[(60*f.W+55)*3:])
	}) {
		t.Fatal("no frame to view")
	}
	if top != [3]byte{0, 200, 0} || left != [3]byte{200, 0, 0} || right != [3]byte{0, 0, 200} {
		t.Errorf("frame: top %v left %v right %v", top, left, right)
	}
	if f := h.Latest(); f == nil || f.W != 60 || f.H != 80 {
		t.Errorf("latest %+v", f)
	}
	if err := h.Focus(); err != nil {
		t.Fatal(err)
	}
	for h.Focused() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if h.Focused() != 1 {
		t.Errorf("focus sweeps %d", h.Focused())
	}
	h.Close()
	select {
	case <-h.Done():
	default:
		t.Fatal("the helper outlived Close")
	}
	if h.Seq() != 0 || h.View(func(*media.Frame) {}) {
		t.Error("frames after Close")
	}
	if got := cameradtest.Log(log); !slices.Equal(got, []string{"start back 60x80", "focus", "end"}) {
		t.Errorf("log %q", got)
	}
}

// A helper that fails, sends a surface it could shrink or none, is not
// taken; one that crashes is Done.
func TestStartRefused(t *testing.T) {
	for mode, want := range map[string]string{
		cameradtest.Fail:     "no back camera",
		cameradtest.Unsealed: "can shrink",
		cameradtest.NoFile:   "no surface",
	} {
		_, err := camerad.Start(cameradtest.Config(t, cameradtest.Options{Mode: mode}), "back", 60, 80, 15, 10*time.Second)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", mode, err, want)
		}
	}
	if _, err := camerad.Start(cameradtest.Config(t, cameradtest.Options{}), "back", 1921, 1080, 15, time.Second); err == nil {
		t.Error("a frame bigger than a surface")
	}
	h, err := camerad.Start(cameradtest.Config(t, cameradtest.Options{Mode: cameradtest.Crash}), "front", 30, 40, 15, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	select {
	case <-h.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("a crashed helper is not done")
	}
	if h.Hello.Location != "front" {
		t.Errorf("hello %+v", h.Hello)
	}
}

// A helper stuck before its hello fails Start once timeout passes, and is
// killed, its socket closed. Before, the timeout made Start panic: with an
// error ReadMsgUnix returns -1 bytes, and the hello took buf[:-1].
func TestStartNoHello(t *testing.T) {
	// The runtime's own descriptors (the poller's) are open after a first Start.
	if _, err := camerad.Start(cameradtest.Config(t, cameradtest.Options{Mode: cameradtest.Fail}), "back", 60, 80, 15, 10*time.Second); err == nil {
		t.Fatal("a failing helper was taken")
	}
	before := openFiles(t)
	log := filepath.Join(t.TempDir(), "log")
	_, err := camerad.Start(cameradtest.Config(t, cameradtest.Options{Mode: cameradtest.Silent, Log: log}), "back", 60, 80, 15, 200*time.Millisecond)
	if !errors.Is(err, os.ErrDeadlineExceeded) || !strings.Contains(err.Error(), "said no hello") {
		t.Fatalf("a helper that never says hello: %v", err)
	}
	got := cameradtest.Log(log)
	var pid int
	if len(got) != 2 || got[0] != "start back 60x80" {
		t.Fatalf("log %q", got)
	} else if _, err := fmt.Sscanf(got[1], "silent %d", &pid); err != nil {
		t.Fatalf("log %q: %v", got, err)
	}
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Errorf("the helper (pid %d) outlived Start: %v", pid, err)
	}
	if after := openFiles(t); len(after) != len(before) {
		t.Errorf("%d files open before Start, %d after: %q", len(before), len(after), after)
	}
}

// openFiles are what this process's descriptors refer to.
func openFiles(t *testing.T) []string {
	t.Helper()
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, fd := range fds {
		if to, err := os.Readlink(filepath.Join("/proc/self/fd", fd.Name())); err == nil {
			out = append(out, to)
		}
	}
	return out
}
