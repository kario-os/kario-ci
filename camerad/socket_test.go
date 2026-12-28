package camerad_test

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/camerad"
	"github.com/kario-os/kario/camerad/cameradtest"
	"github.com/kario-os/kario/media"
)

// served is what the next instance's Serve returned.
func served(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the instance did not end")
		return nil
	}
}

// Where mediad is not root, phone-camerad.socket's instance lists the
// cameras as List does in mediad, by id, lines that are not one left out.
func TestSocketList(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	listed := slices.Clone(cameradtest.Cameras)
	slices.Reverse(listed)
	c, ch := cameradtest.Socket(t, cameradtest.Options{Log: log, Cameras: listed})
	cams, err := camerad.List(c, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cams, cameradtest.Cameras) {
		t.Errorf("cameras %+v", cams)
	}
	if err := served(t, ch); err != nil {
		t.Errorf("served: %v", err)
	}
	if got := cameradtest.Log(log); !slices.Equal(got, []string{"list"}) {
		t.Errorf("log %q", got)
	}
	if _, err := camerad.List(camerad.Config{Program: c.Program, Socket: filepath.Join(t.TempDir(), "none.sock")}, time.Second); err == nil {
		t.Error("a socket nobody listens on listed cameras")
	}
}

// An instance that cannot run the helper answers why, which List returns.
func TestSocketListFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "camerad.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	missing := camerad.Config{Program: filepath.Join(t.TempDir(), camerad.Program)}
	ch := make(chan error, 1)
	go func() {
		uc, err := ln.AcceptUnix()
		if err != nil {
			ch <- err
			return
		}
		f, err := uc.File()
		uc.Close()
		if err != nil {
			ch <- err
			return
		}
		ch <- camerad.Serve(missing, f)
		f.Close()
	}()
	_, err = camerad.List(camerad.Config{Program: missing.Program, Socket: path}, 10*time.Second)
	if err == nil || !strings.Contains(err.Error(), "no such file") {
		t.Errorf("listed through an instance without a helper: %v", err)
	}
	if err := served(t, ch); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("served: %v", err)
	}
}

// phone-camerastart hands Serve its connection as a File nothing else
// holds: garbage collected while the cameras are listed, it stays open,
// and mediad reads them. Before, the File's finalizer closed it first, and
// mediad read none.
func TestSocketListKeepsConnection(t *testing.T) {
	dir := t.TempDir()
	log, gate := filepath.Join(dir, "log"), filepath.Join(dir, "gate")
	c := cameradtest.Config(t, cameradtest.Options{Log: log, ListGate: gate})
	path := filepath.Join(dir, "camerad.sock")
	l, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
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
	ch := make(chan error, 1)
	go func() {
		fd, _, err := unix.Accept4(l, unix.SOCK_CLOEXEC)
		if err == nil {
			err = camerad.Serve(c, os.NewFile(uintptr(fd), "connection"))
			// mediad reads to the end the instance's exit makes: the
			// collector closes the File, unreachable now.
			runtime.GC()
		}
		ch <- err
	}()
	var cams []camerad.Camera
	listed := make(chan error, 1)
	go func() {
		var err error
		cams, err = camerad.List(camerad.Config{Program: c.Program, Socket: path}, 10*time.Second)
		listed <- err
	}()
	for deadline := time.Now().Add(10 * time.Second); !slices.Contains(cameradtest.Log(log), "list"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the instance did not list the cameras")
		}
	}
	for range 5 {
		runtime.GC()
		time.Sleep(20 * time.Millisecond)
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-listed:
		if err != nil || !slices.Equal(cams, cameradtest.Cameras) {
			t.Errorf("listed %+v (%v), want the stand-in's cameras", cams, err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("List did not return")
	}
	if err := served(t, ch); err != nil {
		t.Errorf("served: %v", err)
	}
}

// phone-camerastart hands Refuse its connection as a File nothing else
// holds: garbage collected while Refuse waits for the request, it stays
// open, and mediad reads why. Before, mediad's request was reset.
func TestRefuseKeepsConnection(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fds[1])
	ch := make(chan error, 1)
	go func() {
		ch <- camerad.Refuse(os.NewFile(uintptr(fds[0]), "connection"), errors.New("not for this peer"))
	}()
	for range 5 {
		runtime.GC()
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := unix.Write(fds[1], []byte(`{"list":true}`+"\n")); err != nil {
		t.Errorf("the request: %v", err)
	}
	b := make([]byte, 4096)
	n, err := unix.Read(fds[1], b)
	if got := string(b[:max(n, 0)]); err != nil || got != `{"error":"not for this peer"}`+"\n" {
		t.Errorf("mediad read %q (%v), want why it was refused", got, err)
	}
	if err := served(t, ch); err == nil || err.Error() != "not for this peer" {
		t.Errorf("Refuse: %v", err)
	}
	// Its end closes once collected: left to a later test's collection, it
	// could close while TestSocketNoHello counts the files open.
	for deadline := time.Now().Add(5 * time.Second); ; {
		runtime.GC()
		p := []unix.PollFd{{Fd: int32(fds[1]), Events: unix.POLLIN}}
		if n, _ := unix.Poll(p, 20); n > 0 {
			if n, err := unix.Read(fds[1], b); n == 0 && err == nil {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the instance's end of the connection outlived Refuse")
		}
	}
}

// The helper an instance runs speaks to mediad on the connection itself:
// its hello and surface, frames in place, a focus request out and its sweep
// back; Close shuts the connection and returns once the helper is gone,
// so the next one finds the camera free.
func TestSocketStart(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	c, ch := cameradtest.Socket(t, cameradtest.Options{Log: log})
	h, err := camerad.Start(c, "back", 60, 80, 15, 10*time.Second)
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
	var left [3]byte
	if !h.View(func(f *media.Frame) { copy(left[:], f.Pix[(60*f.W+5)*3:]) }) || left != [3]byte{200, 0, 0} {
		t.Errorf("frame: left %v", left)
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
	select {
	case <-h.Done():
		t.Fatal("done while the helper runs")
	default:
	}
	h.Close()
	select {
	case <-h.Done():
	default:
		t.Fatal("the helper's connection outlived Close")
	}
	if got := cameradtest.Log(log); !slices.Equal(got, []string{"start back 60x80", "focus", "end"}) {
		t.Errorf("log %q", got)
	}
	if err := served(t, ch); err != nil {
		t.Errorf("served: %v", err)
	}
}

// What mediad sends after its request is the helper's to read: the
// instance reads the request alone.
func TestSocketRequestAlone(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	c, ch := cameradtest.Socket(t, cameradtest.Options{Log: log})
	nc, err := net.Dial("unix", c.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	if _, err := io.WriteString(nc, `{"camera":"back","w":60,"h":80,"fps":15}`+"\nfocus\n"); err != nil {
		t.Fatal(err)
	}
	_ = nc.SetReadDeadline(time.Now().Add(10 * time.Second))
	r := bufio.NewReader(nc)
	var lines []string
	for len(lines) < 2 {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("after %q: %v", lines, err)
		}
		lines = append(lines, line)
	}
	if !strings.HasPrefix(lines[0], `{"hello":`) || lines[1] != "{\"focus\":{\"position\":42}}\n" {
		t.Errorf("lines %q", lines)
	}
	nc.(*net.UnixConn).CloseWrite()
	if _, err := io.Copy(io.Discard, r); err != nil {
		t.Error(err)
	}
	if err := served(t, ch); err != nil {
		t.Errorf("served: %v", err)
	}
	if got := cameradtest.Log(log); !slices.Equal(got, []string{"start back 60x80", "focus", "end"}) {
		t.Errorf("log %q", got)
	}
}

// The instance runs as root: what mediad asks that the helper is never
// asked for is refused before the helper runs, as an error line Start
// returns; a helper that fails, sends a surface it could shrink or none,
// is not taken; one that crashes is Done.
func TestSocketRefused(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	c, ch := cameradtest.Socket(t, cameradtest.Options{Log: log})
	for _, r := range []struct {
		camera string
		fps    int
		want   string
	}{
		{"--list", 15, `bad camera "--list"`},
		{"", 15, `bad camera ""`},
		{"back\n--list", 15, "bad camera"},
		{strings.Repeat("x", 257), 15, "bad camera"},
		{"back", 0, "bad frame rate 0"},
		{"back", 61, "bad frame rate 61"},
	} {
		_, err := camerad.Start(c, r.camera, 60, 80, r.fps, 10*time.Second)
		if err == nil || !strings.Contains(err.Error(), "the camera: "+r.want) {
			t.Errorf("%q at %d: %v, want %q", r.camera, r.fps, err, r.want)
		}
		if err := served(t, ch); err == nil || !strings.Contains(err.Error(), r.want) {
			t.Errorf("%q at %d: served %v", r.camera, r.fps, err)
		}
	}
	if got := cameradtest.Log(log); len(got) != 0 {
		t.Errorf("the helper ran: %q", got)
	}
	for _, line := range []string{"not json\n", strings.Repeat("x", 5000) + "\n"} {
		nc, err := net.Dial("unix", c.Socket)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(nc, line)
		_ = nc.SetReadDeadline(time.Now().Add(10 * time.Second))
		got, _ := io.ReadAll(nc)
		nc.Close()
		if !strings.HasPrefix(string(got), `{"error":"the request`) {
			t.Errorf("%.20q: answered %q", line, got)
		}
		if err := served(t, ch); err == nil {
			t.Errorf("%.20q: served", line)
		}
	}
	for mode, want := range map[string]string{
		cameradtest.Fail:     "no back camera",
		cameradtest.Unsealed: "can shrink",
		cameradtest.NoFile:   "no surface",
	} {
		c, ch := cameradtest.Socket(t, cameradtest.Options{Mode: mode})
		_, err := camerad.Start(c, "back", 60, 80, 15, 10*time.Second)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", mode, err, want)
		}
		served(t, ch)
	}
	c, ch = cameradtest.Socket(t, cameradtest.Options{Mode: cameradtest.Crash})
	h, err := camerad.Start(c, "front", 30, 40, 15, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	select {
	case <-h.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("a crashed helper is not done")
	}
	if err := served(t, ch); err == nil || !strings.Contains(err.Error(), "exit status 3") {
		t.Errorf("served: %v", err)
	}
}

// A helper stuck before its hello fails Start once timeout passes; the
// instance kills it stopWait after mediad shut the connection, and Start
// returns once it is gone, nothing of it left open.
func TestSocketNoHello(t *testing.T) {
	c, ch := cameradtest.Socket(t, cameradtest.Options{Mode: cameradtest.Fail})
	if _, err := camerad.Start(c, "back", 60, 80, 15, 10*time.Second); err == nil {
		t.Fatal("a failing helper was taken")
	}
	served(t, ch)
	log := filepath.Join(t.TempDir(), "log")
	c, ch = cameradtest.Socket(t, cameradtest.Options{Mode: cameradtest.Silent, Log: log})
	before := openFiles(t)
	start := time.Now()
	_, err := camerad.Start(c, "back", 60, 80, 15, 200*time.Millisecond)
	if !errors.Is(err, os.ErrDeadlineExceeded) || !strings.Contains(err.Error(), "said no hello") {
		t.Fatalf("a helper that never says hello: %v", err)
	}
	if d := time.Since(start); d < 3*time.Second {
		t.Errorf("Start returned %s in, before the helper was killed", d)
	}
	got := cameradtest.Log(log)
	var pid int
	if len(got) != 2 || got[0] != "start back 60x80" {
		t.Fatalf("log %q", got)
	} else if _, err := fmt.Sscanf(got[1], "silent %d", &pid); err != nil {
		t.Fatalf("log %q: %v", got, err)
	}
	if err := served(t, ch); err == nil || !strings.Contains(err.Error(), "killed") {
		t.Errorf("served: %v", err)
	}
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Errorf("the helper (pid %d) outlived Start: %v", pid, err)
	}
	if after := openFiles(t); len(after) != len(before) {
		t.Errorf("%d files open before Start, %d after: %q", len(before), len(after), after)
	}
}
