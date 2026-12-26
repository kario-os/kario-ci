package shell

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

// waitSock waits until a fake service listens at path.
func waitSock(t *testing.T, path string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		} else if time.Now().After(end) {
			t.Fatal(err)
		}
	}
}

// The camera's selftest lines with a mediad whose camera is libcamera's:
// require-camera picks cases by the kind of camera, camera-off waits until
// phone-camerad stopped it.
func TestCameraSteps(t *testing.T) {
	c := snapCore(t)
	var on atomic.Value
	on.Store("back")
	sock := filepath.Join(c.cfg.RunDir, svc.MediadSock)
	go wire.ServeFiles(sock, func(method string, _ json.RawMessage, files []*os.File) (any, error) {
		closeFiles(files)
		if method != svc.MediaInfo {
			return nil, errors.New("not here")
		}
		return map[string]any{"camera": "libcamera:imx519", "camera_on": on.Load(), "frames": 40}, nil
	})
	waitSock(t, sock)
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	if err := r.step("camera-off", "300"); err == nil || !strings.Contains(err.Error(), "back camera is still on") {
		t.Errorf("camera-off with the camera on: %v", err)
	}
	time.AfterFunc(300*time.Millisecond, func() { on.Store("") })
	r.Run("== lc\nrequire-camera libcamera\ncamera-frames 30\ncamera-off 5000\n== other\nrequire-camera v4l2 synthetic\n")
	if got := caseLine(r.Cases); got != "lc PASS, other SKIP" {
		t.Fatalf("cases %s\n%s", got, out.String())
	}
	if m := r.Cases[1].Message; m != "needs camera v4l2 synthetic" {
		t.Errorf("skipped for %q", m)
	}
}

// fakePattern draws camerad's fake camera provider's pattern
// (camerad/test/fakeprovider.cpp) into f as phone-camerad hands it on:
// upright, or turned half a turn.
func fakePattern(f *media.Frame, turned bool) {
	for y := 0; y < f.H; y++ {
		for x := 0; x < f.W; x++ {
			u, v := x, y
			if turned {
				u, v = f.W-1-x, f.H-1-y
			}
			switch {
			case v < f.H/4:
				f.Set(x, y, 0, 255, 1)
			case u < f.W/2:
				f.Set(x, y, 254, 0, 0)
			default:
				f.Set(x, y, 0, 0, 254)
			}
		}
	}
}

// camera-pattern subscribes to the viewfinder's stream at 3:4, so that
// mediad crops none of the camera's upright frame away, and passes once a
// frame is the pattern upright; a black frame before it (the camera still
// starting) does not fail it, a pattern turned does, and so does no
// viewfinder.
func TestCameraPattern(t *testing.T) {
	c := snapCore(t)
	ln, err := net.Listen("unix", filepath.Join(c.cfg.RunDir, svc.MediadFramesSock))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var turned atomic.Bool
	asked := make(chan media.SubscribeReq, 4)
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer nc.Close()
				var req media.SubscribeReq
				line, err := bufio.NewReader(nc).ReadBytes('\n')
				if err != nil || json.Unmarshal(line, &req) != nil {
					return
				}
				asked <- req
				f := media.NewFrame(req.W, req.H)
				if media.WriteFrame(nc, f) != nil {
					return
				}
				fakePattern(f, turned.Load())
				for f.Seq = 1; media.WriteFrame(nc, f) == nil; f.Seq++ {
					time.Sleep(20 * time.Millisecond)
				}
			}()
		}
	}()
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	if err := r.step("camera-pattern", "300"); err == nil || !strings.Contains(err.Error(), "no viewfinder") {
		t.Errorf("without a viewfinder: %v", err)
	}
	c.overlays = append(c.overlays, &captureOverlay{app: c.appByID("test.still"), stream: "cam1", shoot: func() {}, cancel: func() {}})
	if err := r.step("camera-pattern", "3000"); err != nil {
		t.Fatalf("upright: %v\n%s", err, out.String())
	}
	if req := <-asked; req != (media.SubscribeReq{T: "subscribe", Stream: "cam1", W: patternW, H: patternH}) || patternW*4 != patternH*3 {
		t.Errorf("asked for %+v", req)
	}
	if !strings.Contains(out.String(), "PHONE-CAMERA-PATTERN: stream=cam1 frame=90x120 upright") {
		t.Errorf("said %q", out.String())
	}
	turned.Store(true)
	err = r.step("camera-pattern", "500")
	if err == nil || !strings.Contains(err.Error(), "not upright") || !strings.Contains(err.Error(), "(22,15) is blue (0 0 254), not green") {
		t.Errorf("turned: %v", err)
	}
	for _, tc := range []struct {
		r, g, b uint8
		want    string
	}{{0, 255, 1, "green"}, {254, 0, 0, "red"}, {0, 0, 254, "blue"}, {200, 200, 200, "other"}, {120, 30, 30, "other"}, {0, 0, 0, "other"}} {
		if got := colorName(tc.r, tc.g, tc.b); got != tc.want {
			t.Errorf("colorName(%d %d %d) = %s, want %s", tc.r, tc.g, tc.b, got, tc.want)
		}
	}
}
