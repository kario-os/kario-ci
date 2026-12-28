// Package cameradtest is a stand-in for phone-camerad: a test binary that
// calls Run first in its TestMain becomes the helper when Config's
// environment says so, and speaks the helper's protocol with frames of its
// own (Mode). Tests of the camera's users need no libcamera.
package cameradtest

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/camerad"
	"github.com/kario-os/kario/media"
)

const (
	modeEnv    = "KARIO_CAMERAD_FAKE"
	logEnv     = "KARIO_CAMERAD_FAKE_LOG"
	codeEnv    = "KARIO_CAMERAD_FAKE_CODE"
	camerasEnv = "KARIO_CAMERAD_FAKE_CAMERAS"
	gateEnv    = "KARIO_CAMERAD_FAKE_GATE"
	ownerEnv   = "KARIO_CAMERAD_FAKE_OWNER"
)

// Modes of the stand-in.
const (
	OK       = "ok"       // hello, then frames until the socket closes
	Fail     = "fail"     // an error line instead of a hello
	Unsealed = "unsealed" // a surface whose size is not sealed
	NoFile   = "nofile"   // a hello without the surface
	Crash    = "crash"    // ends 5 frames after its hello
	Silent   = "silent"   // never says hello nor reads its socket (a sensor probe that does not return)
)

// Cameras are what the stand-in's --list prints, unless Options say: the
// 6T's, by id as List sorts them (its device tree's).
var Cameras = []camerad.Camera{
	{ID: "/base/soc@0/cci@ac4a000/i2c-bus@0/camera@10", Model: "imx371", Location: "front", Rotation: 90},
	{ID: "/base/soc@0/cci@ac4a000/i2c-bus@0/camera@1a", Model: "imx519", Location: "back", Rotation: 270},
	{ID: "/base/soc@0/cci@ac4a000/i2c-bus@1/camera@10", Model: "imx376", Location: "back", Rotation: 270},
}

// Options are the stand-in's.
type Options struct {
	Mode string
	// Log is a file the stand-in appends what it did to (Log).
	Log string
	// Code: frames show a QR code of this text, held up in the middle.
	Code    string
	Cameras []camerad.Camera
	// CamerasFile: the cameras are what this file holds (JSON) when the
	// stand-in runs, none while it is not there.
	CamerasFile string
	// ListGate: --list, once it logged "list", prints the cameras only
	// when this file is there.
	ListGate string
}

// Config runs the test binary as the stand-in, unconfined. Its stand-ins
// end with the test: one still running once the cleanups registered after
// Config ran (a helper's Close) is killed, and fails a test that passed.
func Config(t testing.TB, o Options) camerad.Config {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if o.Mode == "" {
		o.Mode = OK
	}
	cams := o.Cameras
	if cams == nil {
		cams = Cameras
	}
	raw, _ := json.Marshal(cams)
	if o.CamerasFile != "" {
		raw = []byte("@" + o.CamerasFile)
	}
	owner := strconv.FormatUint(owners.Add(1), 10)
	t.Cleanup(func() { endStandIns(t, owner) })
	return camerad.Config{Program: exe, Stderr: os.Stderr,
		Env: []string{modeEnv + "=" + o.Mode, logEnv + "=" + o.Log, codeEnv + "=" + o.Code, camerasEnv + "=" + string(raw), gateEnv + "=" + o.ListGate,
			ownerEnv + "=" + owner}}
}

// owners numbers the Configs: a stand-in's ownerEnv says whose it is.
var owners atomic.Uint64

// endStandIns kills owner's stand-ins still running, and returns once they
// are gone (their starter reaps them): none writes into the test's
// directories after it.
func endStandIns(t testing.TB, owner string) {
	left := running(ownerEnv, owner)
	if len(left) == 0 {
		return
	}
	for _, pid := range left {
		kill(pid, owner)
	}
	for deadline := time.Now().Add(10 * time.Second); len(running(ownerEnv, owner)) > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Errorf("stand-ins %v still ran 10 s after they were killed", running(ownerEnv, owner))
			return
		}
	}
	outlived(t, "stand-ins %v still ran after the test: killed", left)
}

// kill sends pid SIGKILL through a pidfd opened before it is found still
// owner's stand-in, so never to a process that took over a reaped
// stand-in's pid.
func kill(pid int, owner string) {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return
	}
	defer unix.Close(fd)
	if slices.Contains(running(ownerEnv, owner), pid) {
		_ = unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0)
	}
}

// outlived says what of t's ran on after it: a failure of a test that
// passed, a note on one that stopped early (failed or skipped), which
// leaves its helpers to the cleanups.
func outlived(t testing.TB, format string, args ...any) {
	t.Helper()
	if t.Failed() || t.Skipped() {
		t.Logf(format, args...)
		return
	}
	t.Errorf(format, args...)
}

// Socket stands in for phone-camerad.socket (Accept=yes) and its
// instances: each connection is served (camerad.Serve) with Config(t, o)
// in a goroutine of the test's, which holds it until Serve returns, as
// phone-camerastart holds its fd 3. The Config returned asks there
// (camerad.Config.Socket); what each Serve returned comes on the channel.
// The instances end with the test: a connection still served once the
// cleanups registered after Socket ran is shut, as mediad shuts it, and
// the cleanup returns once its instance has (it fails a test that passed).
func Socket(t testing.TB, o Options) (camerad.Config, <-chan error) {
	t.Helper()
	c := Config(t, o)
	path := filepath.Join(t.TempDir(), "camerad.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 64)
	var (
		mu       sync.Mutex
		serving  = map[int]bool{}
		wg       sync.WaitGroup
		accepted = make(chan struct{})
	)
	t.Cleanup(func() {
		ln.Close()
		<-accepted
		mu.Lock()
		n := len(serving)
		for fd := range serving {
			_ = unix.Shutdown(fd, unix.SHUT_RDWR)
		}
		mu.Unlock()
		wg.Wait()
		if n > 0 {
			outlived(t, "%d instances still served after the test: shut", n)
		}
	})
	go func() {
		defer close(accepted)
		for {
			uc, err := ln.AcceptUnix()
			if err != nil {
				return
			}
			f, err := uc.File()
			uc.Close()
			if err != nil {
				served <- err
				continue
			}
			fd := int(f.Fd())
			mu.Lock()
			serving[fd] = true
			mu.Unlock()
			wg.Add(1)
			go func() {
				defer wg.Done()
				err := camerad.Serve(c, f)
				mu.Lock()
				delete(serving, fd)
				mu.Unlock()
				f.Close()
				served <- err
			}()
		}
	}()
	return camerad.Config{Program: c.Program, Socket: path}, served
}

// Log is what the stand-ins appended to path: "list", "start <camera>
// <w>x<h>", "silent <pid>", "focus", "end".
func Log(path string) []string {
	raw, _ := os.ReadFile(path)
	if s := strings.TrimSpace(string(raw)); s != "" {
		return strings.Split(s, "\n")
	}
	return nil
}

func note(s string) {
	if p := os.Getenv(logEnv); p != "" {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err == nil {
			fmt.Fprintln(f, s)
			f.Close()
		}
	}
}

// Draw is a stand-in's frame: red on the left half, blue on the right, a
// green band along the top (where up is), and the code if any.
func Draw(f *media.Frame, card *media.Card) {
	for y := 0; y < f.H; y++ {
		for x := 0; x < f.W; x++ {
			switch {
			case y < f.H/8:
				f.Set(x, y, 0, 200, 0)
			case x < f.W/2:
				f.Set(x, y, 200, 0, 0)
			default:
				f.Set(x, y, 0, 0, 200)
			}
		}
	}
	if card != nil {
		card.Draw(f, media.View{Corners: media.Pose(0.3, 0, 0, 0, 0)})
	}
}

// Run is the stand-in when the environment says so (it does not return
// then), and nothing otherwise.
func Run() {
	mode := os.Getenv(modeEnv)
	if mode == "" {
		return
	}
	os.Exit(run(mode, os.Args[1:]))
}

func run(mode string, args []string) int {
	var cams []camerad.Camera
	raw := []byte(os.Getenv(camerasEnv))
	if path, ok := strings.CutPrefix(string(raw), "@"); ok {
		raw, _ = os.ReadFile(path)
	}
	_ = json.Unmarshal(raw, &cams)
	if len(args) == 1 && args[0] == "--list" {
		note("list")
		if gate := os.Getenv(gateEnv); gate != "" {
			for {
				if _, err := os.Stat(gate); err == nil {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		for _, c := range cams {
			raw, _ := json.Marshal(c)
			fmt.Println(string(raw))
		}
		fmt.Println("not json")
		return 0
	}
	camera, w, h := "back", 1200, 1600
	for i := 0; i+1 < len(args); i += 2 {
		switch args[i] {
		case "--camera":
			camera = args[i+1]
		case "--size":
			if a, b, ok := strings.Cut(args[i+1], "x"); ok {
				w, _ = strconv.Atoi(a)
				h, _ = strconv.Atoi(b)
			}
		}
	}
	note(fmt.Sprintf("start %s %dx%d", camera, w, h))
	if mode == Silent {
		note(fmt.Sprintf("silent %d", os.Getpid()))
		time.Sleep(time.Hour)
		return 1
	}
	defer note("end")
	var cam *camerad.Camera
	for i := range cams {
		if cams[i].Location == camera || cams[i].ID == camera {
			cam = &cams[i]
			break
		}
	}
	if cam == nil || mode == Fail {
		send(fmt.Sprintf("{\"error\":\"no %s camera\"}\n", camera), -1)
		return 1
	}
	surf, err := media.NewSurface(w, h)
	if err != nil {
		send(fmt.Sprintf("{\"error\":%q}\n", err.Error()), -1)
		return 1
	}
	fd := int(surf.File().Fd())
	if mode == Unsealed {
		fd, _ = unix.MemfdCreate("loose", 0)
		_ = unix.Ftruncate(fd, int64(32+2*w*h*3))
	}
	if mode == NoFile {
		fd = -1
	}
	hello, _ := json.Marshal(map[string]camerad.Hello{"hello": {Camera: *cam, W: w, H: h, Format: "XBGR8888",
		Buffer: fmt.Sprintf("%dx%d", h, w), Orientation: 8, Lens: true}})
	if !send(string(hello)+"\n", fd) {
		return 1
	}
	var card *media.Card
	if text := os.Getenv(codeEnv); text != "" {
		card, _ = media.NewCard(text)
	}
	cmds := make(chan string)
	go func() {
		defer close(cmds)
		buf := make([]byte, 256)
		for {
			n, err := syscall.Read(3, buf)
			if n <= 0 || err != nil {
				return
			}
			for _, l := range strings.Fields(string(buf[:n])) {
				cmds <- l
			}
		}
	}()
	f := media.NewFrame(w, h)
	Draw(f, card)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for seq := uint32(1); ; seq++ {
		f.Seq = seq
		surf.Publish(f)
		if mode == Crash && seq == 5 {
			return 3
		}
		select {
		case c, ok := <-cmds:
			if !ok {
				return 0
			}
			if c == "focus" {
				note("focus")
				send("{\"focus\":{\"position\":42}}\n", -1)
			}
		case <-tick.C:
		}
	}
}

// send writes s to the socket (fd 3), with fd attached when not -1.
func send(s string, fd int) bool {
	var oob []byte
	if fd >= 0 {
		oob = unix.UnixRights(fd)
	}
	return unix.Sendmsg(3, []byte(s), oob, nil, 0) == nil
}
