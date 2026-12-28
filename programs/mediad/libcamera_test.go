package mediad

import (
	"encoding/json"
	"image/jpeg"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/camerad"
	"github.com/kario-os/kario/camerad/cameradtest"
	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/media/decoder/decodertest"
	"github.com/kario-os/kario/sdwatch/sdwatchtest"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

func TestMain(m *testing.M) {
	decodertest.Run()
	burnIfAsked()
	cameradtest.Run()
	sdwatchtest.AsMain(Main)
	os.Exit(m.Run())
}

var front, back = cameradtest.Cameras[0], cameradtest.Cameras[1]

// standIn makes the stand-in helper the service's camera, its frames
// w×h; the log of what the stand-ins did is at the path returned.
func standIn(t *testing.T, o cameradtest.Options, w, h int) (*lcCamera, string) {
	t.Helper()
	o.Log = filepath.Join(t.TempDir(), "log")
	keepCamera(t)
	l := newLibcamera(cameradtest.Config(t, o), cameradtest.Cameras, w, h)
	t.Cleanup(l.Close)
	lc = l
	return l, o.Log
}

// keepCamera gives the service its camera back after the test, once the
// one the test left there is closed: a camera's run outliving its test
// starts helpers that write into the test's directories after it.
func keepCamera(t *testing.T) {
	old, oldCamera, oldName := lc, camera, cameraName
	t.Cleanup(func() {
		if lc != nil && lc != old {
			lc.Close()
		}
		lc, camera, cameraName = old, oldCamera, oldName
	})
}

func waitFor(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within %s", what, d)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// drawn calls src until it shows a frame (not media.Off's grey).
func drawn(t *testing.T, src media.Source, f *media.Frame) {
	t.Helper()
	waitFor(t, 5*time.Second, "a camera frame", func() bool {
		src(0, f)
		r, _, _ := f.At(f.W/4, f.H-1)
		return r != 25
	})
}

func (l *lcCamera) running() string {
	m := map[string]any{}
	l.info(m)
	return m["camera_on"].(string)
}

func starts(log string) (ids []string) {
	for _, e := range cameradtest.Log(log) {
		if f := strings.Fields(e); len(f) == 3 && f[0] == "start" {
			ids = append(ids, f[1])
		}
	}
	return ids
}

// The helper starts when something looks at the camera, not before, shows
// it upright (the green band at the top, red on the left) and the middle of
// it for a frame of another shape, and ends linger after the last look.
func TestLibcameraOnDemand(t *testing.T) {
	l, log := standIn(t, cameradtest.Options{}, 240, 320)
	time.Sleep(3 * lcTick)
	if got := cameradtest.Log(log); len(got) != 0 || l.running() != "" {
		t.Fatalf("a camera nobody looks at runs: %q", got)
	}
	src := l.Source("")
	f := media.NewFrame(120, 160)
	drawn(t, src, f)
	if r, g, b := f.At(60, 5); r != 0 || g != 200 || b != 0 {
		t.Errorf("top %d %d %d, want green", r, g, b)
	}
	if r, _, b := f.At(10, 100); r != 200 || b != 0 {
		t.Errorf("left %d %d", r, b)
	}
	if r, _, b := f.At(110, 100); r != 0 || b != 200 {
		t.Errorf("right %d %d", r, b)
	}
	if l.running() != "back" {
		t.Errorf("running %q", l.running())
	}
	// 160×120 takes rows 70..249 of 320: below the green band.
	wide := media.NewFrame(160, 120)
	src(0, wide)
	if r, g, _ := wide.At(80, 0); r != 0 || g != 0 {
		t.Errorf("the middle of a wide frame starts at %d %d", r, g)
	}
	start := time.Now()
	waitFor(t, linger+2*time.Second, "the camera off", func() bool { return l.running() == "" })
	if d := time.Since(start); d < linger-lcTick {
		t.Errorf("off after %s, before linger", d)
	}
	waitFor(t, 2*time.Second, "the helper's end", func() bool { return slices.Contains(cameradtest.Log(log), "end") })
	if got := starts(log); !slices.Equal(got, []string{back.ID}) {
		t.Errorf("started %q", got)
	}
	m := map[string]any{}
	l.info(m)
	if m["frames"].(int) < 1 || len(m["cameras"].([]camerad.Camera)) != 3 {
		t.Errorf("info %v", m)
	}
}

func TestCover(t *testing.T) {
	src := media.NewFrame(4, 8)
	for y := 0; y < 8; y++ {
		for x := 0; x < 4; x++ {
			src.Set(x, y, uint8(x), uint8(y), 0)
		}
	}
	dst := media.NewFrame(2, 2)
	cover(dst, src)
	// The middle 4×4 (rows 2..5) halved: pixels 1 and 3, rows 3 and 5.
	for _, c := range []struct{ x, y, r, g int }{{0, 0, 1, 3}, {1, 0, 3, 3}, {0, 1, 1, 5}, {1, 1, 3, 5}} {
		if r, g, _ := dst.At(c.x, c.y); int(r) != c.r || int(g) != c.g {
			t.Errorf("(%d,%d) = %d %d, want %d %d", c.x, c.y, r, g, c.r, c.g)
		}
	}
	g := media.NewGray(8, 2)
	coverGray(g, src)
	if x, y, w, h := middle(4, 8, 8, 2); x != 0 || y != 3 || w != 4 || h != 1 {
		t.Fatalf("middle %d %d %d %d", x, y, w, h)
	}
	for x := 0; x < 8; x++ {
		want := uint8((77*(x/2) + 150*3) >> 8)
		if g.Pix[x] != want || g.Pix[8+x] != want {
			t.Errorf("grey %d: %d %d, want %d", x, g.Pix[x], g.Pix[8+x], want)
		}
	}
}

// A photo is the camera's whole frame, upright, as JPEG; the viewfinder of
// camera.open picks the side asked for.
func TestLibcameraStill(t *testing.T) {
	_, log := standIn(t, cameradtest.Options{}, 240, 320)
	s := scanServer(t, "")
	if _, err := s.do(t, svc.MediaCameraOpen, map[string]string{"facing": "sideways"}); err == nil {
		t.Error("a sideways camera opened")
	}
	res, err := s.do(t, svc.MediaCameraOpen, map[string]string{"app": "com.phone.camera", "facing": "front"})
	if err != nil {
		t.Fatal(err)
	}
	id := res.(map[string]string)["cam_id"]
	res, err = s.do(t, svc.MediaCameraCapture, map[string]string{"cam_id": id})
	if err != nil {
		t.Fatal(err)
	}
	out := res.(wire.Files)
	defer out.Files[0].Close()
	if wh := out.Result.(map[string]int); wh["w"] != 240 || wh["h"] != 320 {
		t.Errorf("photo %v", wh)
	}
	img, err := jpeg.Decode(out.Files[0])
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 240 || b.Dy() != 320 {
		t.Fatalf("photo is %v", b)
	}
	if r, g, _, _ := img.At(120, 10).RGBA(); r>>8 > 30 || g>>8 < 170 {
		t.Errorf("photo's top %d %d, want green", r>>8, g>>8)
	}
	if got := starts(log); !slices.Equal(got, []string{front.ID}) {
		t.Errorf("started %q", got)
	}
	if s.source(id) != nil || len(s.facing) != 0 {
		t.Error("the viewfinder outlived its photo")
	}
}

// One camera runs at a time: the other one asked for waits while the
// running one is still looked at, and takes over once it is not.
func TestLibcameraSwitch(t *testing.T) {
	l, log := standIn(t, cameradtest.Options{}, 60, 80)
	f := media.NewFrame(30, 40)
	backSrc, frontSrc := l.Source("back"), l.Source("front")
	drawn(t, backSrc, f)
	end := time.Now().Add(2 * switchAfter)
	for time.Now().Before(end) {
		backSrc(0, f)
		frontSrc(0, f)
		time.Sleep(20 * time.Millisecond)
	}
	if l.running() != "back" {
		t.Fatalf("both looked at: %q runs", l.running())
	}
	drawn(t, frontSrc, f)
	if l.running() != "front" {
		t.Fatalf("running %q", l.running())
	}
	if got := starts(log); !slices.Equal(got, []string{back.ID, front.ID}) {
		t.Errorf("started %q", got)
	}
}

// The scanner reads a code from the camera's frames, and sweeps the lens
// again when it reads nothing for a while; codes are not held up to a
// sensor.
func TestLibcameraScan(t *testing.T) {
	const wifi = "WIFI:S:Kario;T:WPA;P:kario-wifi-1;;"
	standIn(t, cameradtest.Options{Code: wifi}, 480, 640)
	s := scanServer(t, "")
	id := s.open(t)
	select {
	case r := <-s.wait(t, id):
		if r.err != nil || r.text != wifi {
			t.Fatalf("%q, %v", r.text, r.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no code read in 10 s")
	}
	if _, err := s.do(t, svc.MediaSimCode, map[string]string{"text": "hello"}); err == nil {
		t.Error("a code held up to libcamera's camera")
	}

	_, log := standIn(t, cameradtest.Options{}, 120, 160)
	id = s.open(t)
	defer s.do(t, svc.MediaScanClose, map[string]string{"scan_id": id})
	waitFor(t, refocusTries*scanEvery+5*time.Second, "a focus sweep", func() bool {
		return slices.Contains(cameradtest.Log(log), "focus")
	})
}

// A helper that ends by itself is started again while the camera is looked
// at, later each time it keeps failing.
func TestLibcameraRestart(t *testing.T) {
	l, log := standIn(t, cameradtest.Options{Mode: cameradtest.Crash}, 60, 80)
	src := l.Source("back")
	f := media.NewFrame(30, 40)
	waitFor(t, 3*retryMin+5*time.Second, "a second start", func() bool {
		src(0, f)
		return len(starts(log)) >= 2
	})
	l.mu.Lock()
	fails, wait := l.fails, time.Until(l.retry)
	l.mu.Unlock()
	if fails < 1 || wait > retryMin<<min(fails-1, 5) {
		t.Errorf("%d failures, next start in %s", fails, wait)
	}
}

// A camera closed is off for good: its helper ends, and looking at it, or
// its helper crashing, starts no other.
func TestLibcameraClose(t *testing.T) {
	for _, mode := range []string{cameradtest.OK, cameradtest.Crash} {
		l, log := standIn(t, cameradtest.Options{Mode: mode}, 60, 80)
		src := l.Source("back")
		f := media.NewFrame(30, 40)
		waitFor(t, 3*retryMin+5*time.Second, mode+": a start", func() bool {
			src(0, f)
			return len(starts(log)) >= 1
		})
		l.Close()
		if on := l.running(); on != "" {
			t.Errorf("%s: %q runs after Close", mode, on)
		}
		n := len(starts(log))
		for range 3 * int(retryMin/lcTick) {
			src(0, f)
			time.Sleep(lcTick)
		}
		if got := starts(log); len(got) != n {
			t.Errorf("%s: started after Close: %q", mode, got)
		}
		l.Close()
	}
}

// Every camera a test makes is closed by its end, so none of its helpers
// writes into the test's directories after it (TestLibcameraRestart failed
// so under the build host's race filler, 2026-12-19: "TempDir RemoveAll
// cleanup: ... directory not empty").
func TestLibcameraTestsLeaveNoCamera(t *testing.T) {
	runs := func() int {
		buf := make([]byte, 1<<20)
		return strings.Count(string(buf[:runtime.Stack(buf, true)]), "mediad.(*lcCamera).run(")
	}
	before := runs()
	t.Run("restart", func(t *testing.T) {
		l, log := standIn(t, cameradtest.Options{Mode: cameradtest.Crash}, 60, 80)
		src := l.Source("back")
		f := media.NewFrame(30, 40)
		waitFor(t, 3*retryMin+5*time.Second, "a start", func() bool {
			src(0, f)
			return len(starts(log)) >= 1
		})
	})
	t.Run("socket", TestLibcameraThroughTheSocket)
	t.Run("open", TestOpenCamera)
	t.Run("board", TestBoardCamera)
	t.Run("relist", TestRelist)
	if after := runs(); after > before {
		t.Errorf("%d cameras' run outlived their tests", after-before)
	}
}

func TestOpenCamera(t *testing.T) {
	standIn(t, cameradtest.Options{}, 60, 80)
	lc = nil
	openCamera(cameradtest.Config(t, cameradtest.Options{}), true)
	if lc == nil || cameraName != "libcamera:imx519" {
		t.Fatalf("camera %q", cameraName)
	}
	res, err := scanServer(t, "").do(t, svc.MediaInfo, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m := res.(map[string]any); m["camera_on"] != "" || len(m["cameras"].([]camerad.Camera)) != 3 {
		t.Errorf("info %v", m)
	}
	const sock = "/run/phone/camerad.sock"
	for _, s := range []string{"", sock} {
		if _, ok := cameraConfig("none", s); ok {
			t.Error("--camera-helper none runs a helper")
		}
		// QEMU's image: no helper, so V4L2 whatever socket there is.
		if _, ok := cameraConfig(filepath.Join(t.TempDir(), camerad.Program), s); ok {
			t.Error("a helper that is not there")
		}
	}
	dir := t.TempDir()
	helper := filepath.Join(dir, camerad.Program)
	for _, p := range []string{helper, filepath.Join(dir, "phone-sandbox")} {
		if err := os.WriteFile(p, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if c, ok := cameraConfig(helper, ""); !ok || c.Program != helper || c.Launcher != filepath.Join(dir, "phone-sandbox") || c.Backend != "" || c.Socket != "" {
		t.Errorf("config %+v", c)
	}
	// Not root: phone-camerad.socket's instance runs the helper, with a
	// Config of its own; mediad passes it nothing to run as root with.
	if c, ok := cameraConfig(helper, sock); !ok || !reflect.DeepEqual(c, camerad.Config{Program: helper, Socket: sock}) {
		t.Errorf("config through the socket %+v", c)
	}
}

// Where mediad is not root, phone-camerad.socket's instances run the
// helper: the same frames, one camera at a time, the one before gone before
// the next starts, and the camera off once nothing looks.
func TestLibcameraThroughTheSocket(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	cfg, served := cameradtest.Socket(t, cameradtest.Options{Log: log})
	keepCamera(t)
	lc = newLibcamera(cfg, cameradtest.Cameras, 60, 80)
	l := lc
	f := media.NewFrame(30, 40)
	drawn(t, l.Source("back"), f)
	if r, g, b := f.At(15, 1); r != 0 || g != 200 || b != 0 {
		t.Errorf("top %d %d %d, want green", r, g, b)
	}
	drawn(t, l.Source("front"), f)
	if l.running() != "front" {
		t.Fatalf("running %q", l.running())
	}
	want := []string{"start " + back.ID + " 60x80", "end", "start " + front.ID + " 60x80"}
	if got := cameradtest.Log(log); !slices.Equal(got, want) {
		t.Errorf("log %q, want %q", got, want)
	}
	waitFor(t, linger+2*time.Second, "the camera off", func() bool { return l.running() == "" })
	if got := cameradtest.Log(log); !slices.Equal(got, append(want, "end")) {
		t.Errorf("log %q", got)
	}
	for range 2 {
		select {
		case err := <-served:
			if err != nil {
				t.Errorf("served: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("an instance outlived its helper")
		}
	}
}

// mediad's frames socket is in the runtime directory systemd makes for it
// (RuntimeDirectory=phone/mediad: /run/phone is root's), the run
// directory's without one (the Shell's own mediad, a developer machine).
func TestFramesSock(t *testing.T) {
	t.Setenv("RUNTIME_DIRECTORY", "")
	if got := framesSock("/run/phone"); got != "/run/phone/"+svc.MediadFramesSock {
		t.Errorf("without a runtime directory: %s", got)
	}
	t.Setenv("RUNTIME_DIRECTORY", "/run/phone/mediad")
	if got := framesSock("/run/phone"); got != "/run/phone/mediad/"+svc.MediadFramesSock {
		t.Errorf("in its runtime directory: %s", got)
	}
}

// The board picks the helper's backend (sku.json's "camera"), and the
// camera's name says which.
func TestBoardCamera(t *testing.T) {
	dir := t.TempDir()
	sku := filepath.Join(dir, "sku.json")
	if b := camerad.BoardBackend(sku); b != "" {
		t.Errorf("no sku.json: %q", b)
	}
	for _, c := range [][2]string{{`{"id":"x"}`, ""}, {`{"camera":"hal"}`, "hal"}, {`{"camera":`, ""}} {
		if err := os.WriteFile(sku, []byte(c[0]), 0o644); err != nil {
			t.Fatal(err)
		}
		if b := camerad.BoardBackend(sku); b != c[1] {
			t.Errorf("%s: %q", c[0], b)
		}
	}
	standIn(t, cameradtest.Options{}, 60, 80)
	lc = nil
	cfg := cameradtest.Config(t, cameradtest.Options{})
	cfg.Backend = camerad.BackendHAL
	useLibcamera(cfg, cameradtest.Cameras)
	if cameraName != "hal:imx519" {
		t.Errorf("camera %q", cameraName)
	}
	// Through phone-camerad.socket too, whose instances read the board's
	// backend themselves (it named the hal backend's camera libcamera's).
	root := camerad.Config{Program: "/usr/lib/phone/bin/phone-camerad", Launcher: "/usr/lib/phone/bin/phone-sandbox",
		Root: true, GID: 9811, Backend: camerad.BackendHAL}
	want := camerad.Config{Program: root.Program, Backend: camerad.BackendHAL, Socket: "/run/phone/camerad.sock"}
	if c := throughSocket(root, want.Socket); !reflect.DeepEqual(c, want) {
		t.Errorf("through the socket %+v", c)
	}
}

// A helper that found no camera as the service started (the drivers had not
// probed yet) lists them again, and once it finds them they are the
// service's: the synthetic table's code is no longer held up.
func TestRelist(t *testing.T) {
	standIn(t, cameradtest.Options{}, 60, 80)
	lc = nil
	saved := listEvery
	listEvery = 50 * time.Millisecond
	t.Cleanup(func() { listEvery = saved })
	file := filepath.Join(t.TempDir(), "cameras.json")
	s := scanServer(t, demoMerchantCode)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.relist(cameradtest.Config(t, cameradtest.Options{CamerasFile: file}))
	}()
	time.Sleep(4 * listEvery)
	s.mu.Lock()
	early := lc
	s.mu.Unlock()
	if early != nil {
		t.Fatal("a camera before the helper lists one")
	}
	raw, _ := json.Marshal(cameradtest.Cameras)
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the cameras listed were not taken")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if lc == nil || cameraName != "libcamera:imx519" || s.card != nil {
		t.Errorf("camera %q, table code %v", cameraName, s.card)
	}
}

// A V4L2 camera streams once opened, so with a helper there the service
// tries V4L2 only after the helper listed no camera for listFor.
func TestRelistThenV4L2(t *testing.T) {
	standIn(t, cameradtest.Options{}, 60, 80)
	lc = nil
	savedEvery, savedFor, savedDevices := listEvery, listFor, v4l2Devices
	listEvery, listFor = 20*time.Millisecond, 100*time.Millisecond
	dev := filepath.Join(t.TempDir(), "video0")
	if err := os.WriteFile(dev, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	v4l2Devices = filepath.Join(filepath.Dir(dev), "video*")
	var logged logBuf
	log.SetOutput(&logged)
	t.Cleanup(func() {
		listEvery, listFor, v4l2Devices = savedEvery, savedFor, savedDevices
		log.SetOutput(os.Stderr)
	})
	cfg := cameradtest.Config(t, cameradtest.Options{CamerasFile: filepath.Join(t.TempDir(), "none.json")})
	if !openCamera(cfg, true) || lc != nil {
		t.Fatalf("a helper that lists none: camera %q", cameraName)
	}
	if strings.Contains(logged.String(), dev) {
		t.Fatalf("V4L2 tried while the helper may still list a camera:\n%s", logged.String())
	}
	s := scanServer(t, demoMerchantCode)
	s.relist(cfg)
	if l := logged.String(); !strings.Contains(l, "camera "+dev+":") || !strings.Contains(l, "found none in") {
		t.Errorf("V4L2 not tried once the helper gave up:\n%s", l)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if lc != nil || cam != nil || s.card == nil {
		t.Errorf("camera %q, table code %v", cameraName, s.card)
	}
}
