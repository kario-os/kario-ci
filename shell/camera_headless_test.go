package shell

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
