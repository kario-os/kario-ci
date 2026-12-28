package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/sensor"
	"github.com/kario-os/kario/ui"
)

// accelTest is pictureCore (com.test.a in front, com.test.b behind) on
// the developer machine's simulated accelerometer; got keeps what each
// app was sent and the test has not looked at yet.
type accelTest struct {
	t    *testing.T
	c    *Core
	a, b *App
	got  map[*App][]ui.Msg
}

func newAccelTest(t *testing.T) *accelTest {
	c, a, b := pictureCore(t)
	if c.accel.sim == nil {
		t.Fatal("the developer machine has no simulated accelerometer")
	}
	for _, x := range []*App{a, b} {
		x.out = make(chan outbound, 256)
	}
	return &accelTest{t: t, c: c, a: a, b: b, got: map[*App][]ui.Msg{}}
}

func (at *accelTest) drain(a *App) {
	for {
		select {
		case o := <-a.out:
			at.got[a] = append(at.got[a], o.m)
		default:
			return
		}
	}
}

// until runs the loop until cond holds.
func (at *accelTest) until(what string, cond func() bool) {
	at.t.Helper()
	end := time.After(raceScale * 10 * time.Second)
	for !cond() {
		select {
		case f := <-at.c.ev:
			f()
		case <-time.After(5 * time.Millisecond):
		case <-end:
			at.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// run runs the loop for d.
func (at *accelTest) run(d time.Duration) {
	end := time.After(d)
	for {
		select {
		case f := <-at.c.ev:
			f()
		case <-end:
			return
		}
	}
}

// call is a's request of capName, run to its answer.
func (at *accelTest) call(a *App, capName string) ui.Msg {
	at.t.Helper()
	at.c.broker.handle(a, ui.Msg{T: ui.MsgReq, Req: 9, Cap: capName})
	var res ui.Msg
	at.until(capName+"'s answer", func() bool {
		at.drain(a)
		for i, m := range at.got[a] {
			if m.T == ui.MsgRes {
				res = m
				at.got[a] = slices.Delete(at.got[a], i, i+1)
				return true
			}
		}
		return false
	})
	return res
}

// orientations takes the orientation events a was sent, each as
// "<orientation>/<upright>".
func (at *accelTest) orientations(a *App) []string {
	at.drain(a)
	var out []string
	var rest []ui.Msg
	for _, m := range at.got[a] {
		if m.T != ui.MsgEvent || m.Event != ui.EventOrientation {
			rest = append(rest, m)
			continue
		}
		var st ui.OrientationState
		_ = json.Unmarshal([]byte(m.Value), &st)
		out = append(out, st.Orientation+"/"+st.Upright)
	}
	at.got[a] = rest
	return out
}

// event waits until a was sent the orientation want.
func (at *accelTest) event(a *App, want string) {
	at.t.Helper()
	var seen []string
	at.until("the event "+want+" for "+a.M.ID, func() bool {
		seen = append(seen, at.orientations(a)...)
		return slices.Contains(seen, want)
	})
}

func (at *accelTest) tilt(o string) {
	at.t.Helper()
	if !at.c.SetTilt(o) {
		at.t.Fatalf("no tilt %s", o)
	}
}

// The orientation goes to the app in front that watches it, as it
// changes, flat or upright (the last upright one kept); an app behind is
// refused. In the background its reads stop and nothing is sent; back
// in front it is told the orientation now. orientation.stop and the app
// ending stop the reads.
func TestOrientationWatch(t *testing.T) {
	at := newAccelTest(t)
	c, a, b := at.c, at.a, at.b
	if c.accel.polling {
		t.Fatal("the accelerometer is read with nothing wanting it")
	}
	if r := at.call(b, ui.CapOrientationWatch); r.Err != ui.ErrOrientationFront {
		t.Fatalf("an app behind: %+v", r)
	}
	r := at.call(a, ui.CapOrientationWatch)
	var st ui.OrientationState
	if err := json.Unmarshal(r.Data, &st); err != nil || !r.OK || !st.Watching {
		t.Fatalf("the app in front: %+v %v", r, err)
	}
	if !c.accel.polling {
		t.Fatal("watched, the accelerometer is not read")
	}
	at.event(a, ui.OrientNormal+"/"+ui.OrientNormal)
	at.tilt(ui.OrientRightUp)
	at.event(a, ui.OrientRightUp+"/"+ui.OrientRightUp)
	at.tilt(ui.OrientFaceUp)
	at.event(a, ui.OrientFaceUp+"/"+ui.OrientRightUp)
	if turn := c.photoTurn(); turn != 3 {
		t.Fatalf("a photo taken now, last held right edge up, is turned %d quarters", turn)
	}

	c.setForeground(b)
	if c.accel.polling {
		t.Fatal("the reads go on with the watching app behind")
	}
	at.tilt(ui.OrientLeftUp)
	at.run(3 * accelPoll)
	if got := at.orientations(a); len(got) != 0 {
		t.Fatalf("behind, the app was sent %v", got)
	}
	c.setForeground(a)
	at.event(a, ui.OrientLeftUp+"/"+ui.OrientLeftUp)

	r = at.call(a, ui.CapOrientationStop)
	if err := json.Unmarshal(r.Data, &st); err != nil || !r.OK || st.Watching {
		t.Fatalf("orientation.stop: %+v %v", r, err)
	}
	if c.accel.polling {
		t.Fatal("stopped, the accelerometer is still read")
	}
	at.call(a, ui.CapOrientationWatch)
	c.appExited(a, nil)
	if c.accel.polling || len(c.accel.watches) != 0 {
		t.Fatalf("the app ended: reading %v, watches %v", c.accel.polling, c.accel.watches)
	}
}

type brokenSteps struct{}

func (brokenSteps) Steps() (int64, error) { return 0, errors.New("i2c timeout") }
func (brokenSteps) Name() string          { return "broken" }

// steps.get needs the activity permission, declared and granted; it
// answers the count since the counter started; a counter that does not
// read says so, and a phone without one says that.
func TestStepsGet(t *testing.T) {
	at := newAccelTest(t)
	c, a := at.c, at.a
	if r := at.call(a, ui.CapStepsGet); r.OK || r.Err != "permission not declared in manifest: "+ui.PermActivity {
		t.Fatalf("not declared: %+v", r)
	}
	a.M.Permissions = []string{ui.PermActivity}
	c.broker.perms[a.M.ID] = map[string]string{ui.PermActivity: "granted"}
	c.accel.sim.SetSteps(1234)
	r := at.call(a, ui.CapStepsGet)
	var st ui.Steps
	if err := json.Unmarshal(r.Data, &st); err != nil || !r.OK || st.Steps != 1234 || st.Since != c.accel.since.Unix() {
		t.Fatalf("granted: %+v %+v %v", r, st, err)
	}
	c.accel.steps = brokenSteps{}
	if r := at.call(a, ui.CapStepsGet); r.Err != ui.ErrStepsUnreadable {
		t.Fatalf("a counter that does not read: %+v", r)
	}
	c.accel.steps = nil
	if r := at.call(a, ui.CapStepsGet); r.Err != ui.ErrNoStepCounter {
		t.Fatalf("no step counter: %+v", r)
	}
	if !knownPerms()[ui.PermActivity] || permLabel(ui.PermActivity) != tr.T("Physical activity") {
		t.Fatalf("the permission is not one the system knows: %v %q", knownPerms(), permLabel(ui.PermActivity))
	}
}

// Lift to wake: with it on and the screen off, the phone lifted from
// lying flat (face up or down) to upright lights the screen. Turned over
// flat, turned upside down (a pocket) or already upright when the reads
// begin, it stays off; a suspend between two readings forgets the one
// before. Off, nothing is read with the screen off.
func TestLiftToWake(t *testing.T) {
	at := newAccelTest(t)
	c := at.c
	c.screenOff("timeout")
	if c.accel.polling {
		t.Fatal("read with the screen off and lift to wake off")
	}
	if err := c.settingsSet(ui.SettingLiftToWake, 1); err != nil || !c.settings.LiftToWake {
		t.Fatalf("settings.set lift_to_wake: %v", err)
	}
	if !c.accel.polling {
		t.Fatal("lift to wake on, the screen off: not read")
	}
	reads := func(o string) { at.until("the reading "+o, func() bool { return c.accel.orient == o }) }
	at.until("the first reading", func() bool { return c.accel.orient == ui.OrientNormal })
	at.run(2 * accelPoll)
	if !c.ScreenOff() {
		t.Fatal("upright when the reads began: the screen lit")
	}
	at.tilt(ui.OrientFaceUp)
	reads(ui.OrientFaceUp)
	at.tilt(ui.OrientFaceDown)
	reads(ui.OrientFaceDown)
	at.tilt(ui.OrientBottomUp)
	reads(ui.OrientBottomUp)
	if !c.ScreenOff() {
		t.Fatal("turned over flat, then upside down: the screen lit")
	}
	at.tilt(ui.OrientFaceUp)
	reads(ui.OrientFaceUp)
	c.sleep.sleeps++
	at.tilt(ui.OrientNormal)
	reads(ui.OrientNormal)
	if !c.ScreenOff() || c.accel.lifts != 0 {
		t.Fatal("a lift across a suspend lit the screen")
	}
	at.tilt(ui.OrientFaceUp)
	reads(ui.OrientFaceUp)
	at.tilt(ui.OrientLeftUp)
	at.until("the screen lit", func() bool { return !c.ScreenOff() })
	if c.accel.lifts != 1 || c.screen.why != "lifted" {
		t.Fatalf("lifted: %d lifts, the screen on for %q", c.accel.lifts, c.screen.why)
	}
	at.run(2 * accelPoll)
	if c.accel.polling {
		t.Fatal("the screen on: still read")
	}
	if err := c.settingsSet(ui.SettingLiftToWake, 0); err != nil {
		t.Fatal(err)
	}
	c.screenOff("timeout")
	if c.accel.polling {
		t.Fatal("lift to wake off: read with the screen off")
	}
}

// A board without an accelerometer (sku.json without one, a SKU id) has
// none of it: no orientation, no steps, no lift to wake in Settings, no
// reads; the developer machine and the emulator's SKU have the
// simulated one.
func TestAccelerometerFromSKU(t *testing.T) {
	for _, tc := range []struct {
		sku SKU
		sim bool
	}{
		{SKU{}, true},
		{SKU{ID: "qemu-t9", Accelerometer: accelSim}, true},
		{SKU{ID: "oneplus-fajita-t9"}, false},
	} {
		c := &Core{log: log.New(io.Discard, "", 0)}
		c.setupAccel(tc.sku)
		if (c.accel.dev != nil) != tc.sim || (c.accel.sim != nil) != tc.sim || (c.accelView() != nil) != tc.sim {
			t.Errorf("%+v: accelerometer %v, simulated %v, in settings %v", tc.sku, c.accel.dev, c.accel.sim, c.accelView())
		}
	}
	at := newAccelTest(t)
	c, a := at.c, at.a
	c.accel = accelState{}
	a.M.Permissions = []string{ui.PermActivity}
	c.broker.perms[a.M.ID] = map[string]string{ui.PermActivity: "granted"}
	for _, capName := range []string{ui.CapOrientationWatch, ui.CapStepsGet} {
		if r := at.call(a, capName); r.Err != ui.ErrNoAccelerometer {
			t.Errorf("%s without one: %+v", capName, r)
		}
	}
	if err := c.settingsSet(ui.SettingLiftToWake, 1); err == nil || c.settings.LiftToWake {
		t.Error("lift to wake turned on without an accelerometer")
	}
	c.screenOff("timeout")
	c.Wake("key")
	if c.accel.polling || c.photoTurn() != 0 || c.SetTilt(ui.OrientRightUp) {
		t.Error("without an accelerometer something is read")
	}
	if _, ok := c.settingsGet()["accelerometer"]; ok {
		t.Error("settings.get shows an accelerometer on a phone without one")
	}
}

// sku.json's accelerometer is iio (a part the board has) or sim.
func TestSKUAccelerometer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sku.json")
	for body, ok := range map[string]bool{
		`{"id":"x","accelerometer":"iio"}`:    true,
		`{"id":"x","accelerometer":"sim"}`:    true,
		`{"id":"x"}`:                          true,
		`{"id":"x","accelerometer":"bma400"}`: false,
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadSKUFile(path); (err == nil) != ok {
			t.Errorf("%s: %v", body, err)
		}
	}
}

// The orientations are the same words in the API and in the sensor
// package that reads them.
func TestOrientationNames(t *testing.T) {
	for _, p := range [][2]string{
		{ui.OrientNormal, sensor.OrientNormal}, {ui.OrientBottomUp, sensor.OrientBottomUp}, {ui.OrientLeftUp, sensor.OrientLeftUp},
		{ui.OrientRightUp, sensor.OrientRightUp}, {ui.OrientFaceUp, sensor.OrientFaceUp}, {ui.OrientFaceDown, sensor.OrientFaceDown},
	} {
		if p[0] != p[1] {
			t.Errorf("ui %q, sensor %q", p[0], p[1])
		}
	}
}

// corners is a w×h picture of distinct corners: red at the top left,
// green at the top right, blue at the bottom left, white at the bottom
// right, black between.
func corners(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{A: 255})
		}
	}
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	img.Set(w-1, 0, color.RGBA{G: 255, A: 255})
	img.Set(0, h-1, color.RGBA{B: 255, A: 255})
	img.Set(w-1, h-1, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	return img
}

// cornersOf is the colours at the top left, top right, bottom left and
// bottom right, as RGB.
func cornersOf(img image.Image) [4][3]uint8 {
	b := img.Bounds()
	at := func(x, y int) [3]uint8 {
		r, g, bl, _ := img.At(x, y).RGBA()
		return [3]uint8{uint8(r >> 8), uint8(g >> 8), uint8(bl >> 8)}
	}
	return [4][3]uint8{at(b.Min.X, b.Min.Y), at(b.Max.X-1, b.Min.Y), at(b.Min.X, b.Max.Y-1), at(b.Max.X-1, b.Max.Y-1)}
}

// A quarter turn clockwise puts the top left at the top right, and so
// on round; the photo turned in its own format, its sides swapped.
func TestTurnPhoto(t *testing.T) {
	red, green, blue, white := [3]uint8{255, 0, 0}, [3]uint8{0, 255, 0}, [3]uint8{0, 0, 255}, [3]uint8{255, 255, 255}
	for turn, want := range map[int][4][3]uint8{
		0:  {red, green, blue, white},
		1:  {blue, red, white, green},
		2:  {white, blue, green, red},
		3:  {green, white, red, blue},
		-1: {green, white, red, blue},
		5:  {blue, red, white, green},
	} {
		img := turnRGBA(corners(3, 2), turn)
		w, h := 3, 2
		if turn%2 != 0 {
			w, h = 2, 3
		}
		if img.Rect.Dx() != w || img.Rect.Dy() != h || cornersOf(img) != want {
			t.Errorf("turn %d: %v, corners %v, want %dx%d %v", turn, img.Rect, cornersOf(img), w, h, want)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, corners(30, 20)); err != nil {
		t.Fatal(err)
	}
	raw, err := turnPhoto(b.Bytes(), 1)
	if err != nil {
		t.Fatal(err)
	}
	img, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil || format != "png" || img.Bounds().Dx() != 20 || img.Bounds().Dy() != 30 || cornersOf(img) != [4][3]uint8{blue, red, white, green} {
		t.Fatalf("the PNG turned: %s %v %v", format, img.Bounds(), err)
	}
	raw, err = turnPhoto(testJPEG(t, 48, 32), 3)
	if err != nil {
		t.Fatal(err)
	}
	if cfg, format, err := image.DecodeConfig(bytes.NewReader(raw)); err != nil || format != "jpeg" || cfg.Width != 32 || cfg.Height != 48 {
		t.Fatalf("the JPEG turned: %s %+v %v", format, cfg, err)
	}
	if _, err := turnPhoto([]byte("not a photo"), 1); err == nil {
		t.Fatal("a damaged photo turned")
	}
}

// A photo drawn turned (a viewer's Node.Turn) fits the space with its
// sides swapped, cached apart from the photo drawn upright.
func TestPhotoImageTurned(t *testing.T) {
	at := newAccelTest(t)
	c := at.c
	c.fg = nil
	it, err := c.media.add(testJPEG(t, 120, 80), "wide.jpg", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	addedThumbsMade(t, c.media)
	src := ui.MediaPrefix + it.ID
	up := c.photoImage(src, 60, 60, 0, false, false)
	turned := c.photoImage(src, 60, 60, 1, false, false)
	if up == nil || turned == nil || up.W != 60 || up.H != 40 || turned.W != 40 || turned.H != 60 {
		t.Fatalf("upright %+v, turned %+v", up, turned)
	}
	if again := c.photoImage(src, 60, 60, 5, false, false); again == nil || again.W != 40 {
		t.Fatalf("five quarters is one: %+v", again)
	}
	if f := c.frameImageTurned(src, nil, 8, 1, false, false); f == nil || f.W >= f.H {
		t.Fatalf("a frame's photo turned: %+v", f)
	}
	if f := c.frameImage(src, nil, 8, false); f == nil || f.W <= f.H {
		t.Fatalf("a frame's photo upright: %+v", f)
	}
}
