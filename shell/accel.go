package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/hal/sensor"
	"github.com/kario-os/kario/ui"
)

// The accelerometer (24-sku-framework.md §5): which way up the phone is
// held, for the app in front (orientation.watch) and the system camera's
// photos; the steps its counter counted (steps.get); lift to wake. It is
// read only while something wants it: an app in front watching with the
// screen on, the system camera's viewfinder, or lift to wake with the
// screen off; every accelPoll, off the loop (a read goes over I2C).
// A board without one (no "accelerometer" in sku.json) has none of it.

const accelPoll = 200 * time.Millisecond

// accelSim is sku.json's accelerometer on the emulator.
const accelSim = "sim"

// accelIIO is sku.json's accelerometer of a board whose part is one.
const accelIIO = sensor.BackendIIO

// turnedQuality is the JPEG quality of a photo the system turned upright,
// phone-mediad's own.
const turnedQuality = 90

type accelState struct {
	dev   sensor.Accel
	steps sensor.StepCounter
	sim   *sensor.SimAccel
	// since: when the step counter started (a part's at the phone's
	// start, the simulated one's with this Shell).
	since time.Time
	// polling: the reads run; gen counts the runs, a reading of one
	// before is dropped; stop ends the run's reads.
	polling bool
	gen     int
	stop    chan struct{}
	// orient: the orientation now, "" until the run's first reading;
	// upright: its last upright one.
	orient, upright string
	// sleeps: the suspends counted at the reading before (sleep.go).
	sleeps int
	// watches: the apps watching the orientation.
	watches map[*App]bool
	// readErr: the read error logged last, each logged once in a row.
	readErr string
	// lifts counts the screen lit by lifting the phone; looked: those the
	// selftest's accel lifted has seen.
	lifts, looked int
}

// setupAccel opens the accelerometer the SKU names; on the developer
// machine (no SKU id) the simulated one.
func (c *Core) setupAccel(sku SKU) {
	s := &c.accel
	switch {
	case sku.Accelerometer == accelSim || sku.ID == "" && sku.Accelerometer == "":
		sim := sensor.NewSimAccel()
		s.dev, s.steps, s.sim, s.since = sim, sim, sim, time.Now()
		c.log.Printf("accelerometer: simulated")
	case sku.Accelerometer == accelIIO && os.Geteuid() == 0:
		if a := sensor.OpenAccel(); a != nil {
			s.dev = a
		}
		if m := sensor.OpenMotion(); m != nil && m.CountsSteps() {
			var up unix.Timespec
			_ = unix.ClockGettime(unix.CLOCK_BOOTTIME, &up)
			s.steps, s.since = m, time.Now().Add(-time.Duration(up.Nano()))
		}
		switch {
		case s.dev == nil:
			c.log.Printf("accelerometer: the board has one, but no IIO device reads acceleration")
		case s.steps == nil:
			c.log.Printf("accelerometer %s (no step counter)", s.dev.Name())
		default:
			c.log.Printf("accelerometer %s, step counter %s", s.dev.Name(), s.steps.Name())
		}
	}
}

// accelWanted: something reads the orientation now.
func (c *Core) accelWanted() bool {
	return c.fg != nil && c.accel.watches[c.fg] && !c.screen.off || c.captureShown() || c.liftWatch()
}

// liftWatch: lifting the phone would light the screen now.
func (c *Core) liftWatch() bool {
	return c.settings.LiftToWake && c.screen.off && !c.lidShut()
}

func (c *Core) captureShown() bool {
	for _, o := range c.overlays {
		if _, ok := o.(*captureOverlay); ok {
			return true
		}
	}
	return false
}

// accelFollow starts the reads when something wants them and stops them
// when nothing does any more; a reading also stops them (accelRead).
func (c *Core) accelFollow() {
	s := &c.accel
	want := s.dev != nil && c.accelWanted()
	switch {
	case want && !s.polling:
		s.polling, s.orient, s.upright = true, "", ""
		s.gen++
		gen, dev, stop := s.gen, s.dev, make(chan struct{})
		s.stop = stop
		go func() {
			t := time.NewTicker(accelPoll)
			defer t.Stop()
			for {
				v, err := dev.Read()
				c.Post(func() { c.accelRead(gen, v, err) })
				select {
				case <-stop:
					return
				case <-t.C:
				}
			}
		}()
	case !want && s.polling:
		s.polling, s.orient = false, ""
		close(s.stop)
	}
}

// accelRead takes a reading of run gen: a new orientation goes to the
// app in front if it watches, and a phone lifted from lying flat lights
// the screen with lift to wake on. A suspend between two readings
// forgets the one before: the phone lifted minutes ago and put in a
// pocket upright is no lift.
func (c *Core) accelRead(gen int, v sensor.Vector, err error) {
	s := &c.accel
	if gen != s.gen || !s.polling {
		return
	}
	if !c.accelWanted() {
		c.accelFollow()
		return
	}
	if err != nil {
		if e := err.Error(); e != s.readErr {
			s.readErr = e
			c.log.Printf("accelerometer: %v", err)
		}
		return
	}
	s.readErr = ""
	prev := s.orient
	if n := c.sleep.sleeps; n != s.sleeps {
		s.sleeps, prev = n, ""
	}
	o := sensor.OrientationOf(v, prev)
	if o == "" || o == s.orient {
		return
	}
	s.orient = o
	if !sensor.Flat(o) {
		s.upright = o
	}
	if sensor.Flat(prev) && (o == ui.OrientNormal || o == ui.OrientLeftUp || o == ui.OrientRightUp) && c.liftWatch() {
		s.lifts++
		c.screenLog("lift to wake: lifted from %s to %s", prev, o)
		c.Wake("lifted")
	}
	if a := c.fg; a != nil && s.watches[a] {
		c.orientationEvent(a)
	}
}

func (c *Core) orientationState(a *App) ui.OrientationState {
	return ui.OrientationState{Watching: c.accel.watches[a], Orientation: c.accel.orient, Upright: c.accel.upright}
}

func (c *Core) orientationEvent(a *App) {
	raw, _ := json.Marshal(c.orientationState(a))
	a.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventOrientation, Value: string(raw)})
}

// orientationWatch is orientation.watch: the app in front only, until
// orientation.stop or it ends.
func (c *Core) orientationWatch(a *App) (any, error) {
	s := &c.accel
	switch {
	case s.dev == nil:
		return nil, errors.New(ui.ErrNoAccelerometer)
	case a != c.fg:
		return nil, errors.New(ui.ErrOrientationFront)
	}
	if s.watches == nil {
		s.watches = map[*App]bool{}
	}
	s.watches[a] = true
	c.accelFollow()
	return c.orientationState(a), nil
}

func (c *Core) orientationStop(a *App) ui.OrientationState {
	delete(c.accel.watches, a)
	c.accelFollow()
	return ui.OrientationState{}
}

// accelForeground follows the foreground: an app watching that comes to
// the front gets the orientation now, which changed unseen meanwhile.
func (c *Core) accelForeground() {
	s := &c.accel
	c.accelFollow()
	if a := c.fg; a != nil && s.watches[a] && s.orient != "" {
		c.orientationEvent(a)
	}
}

// accelGone forgets an app that ended.
func (c *Core) accelGone(a *App) {
	delete(c.accel.watches, a)
	c.accelFollow()
}

// stepsGet is steps.get: the step counter is read off the loop.
func (c *Core) stepsGet(reply func(any, error)) {
	s := &c.accel
	switch {
	case s.dev == nil && s.steps == nil:
		reply(nil, errors.New(ui.ErrNoAccelerometer))
		return
	case s.steps == nil:
		reply(nil, errors.New(ui.ErrNoStepCounter))
		return
	}
	sc, since := s.steps, s.since
	go func() {
		n, err := sc.Steps()
		c.Post(func() {
			if err != nil {
				c.log.Printf("steps.get: %v", err)
				reply(nil, errors.New(ui.ErrStepsUnreadable))
				return
			}
			reply(ui.Steps{Steps: n, Since: since.Unix()}, nil)
		})
	}()
}

// photoTurn is the quarter turns clockwise that stand a photo taken now
// upright: the camera's frames are upright on a phone held normal, so
// one held with its right edge up took the scene turned a quarter
// clockwise.
func (c *Core) photoTurn() int {
	return (4 - ui.OrientationTurn(c.accel.upright)) % 4
}

// turnPhoto turns a JPEG or PNG photo by turn quarter turns clockwise,
// in its own format; not one over maxPhotoSide a side, decoded whole.
func turnPhoto(raw []byte, turn int) ([]byte, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if cfg.Width > maxPhotoSide || cfg.Height > maxPhotoSide {
		return nil, errors.New("too large to turn")
	}
	img, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	turned := turnRGBA(toRGBA(img), turn)
	var b bytes.Buffer
	if format == "png" {
		err = png.Encode(&b, turned)
	} else {
		err = jpeg.Encode(&b, turned, &jpeg.Options{Quality: turnedQuality})
	}
	return b.Bytes(), err
}

func toRGBA(img image.Image) *image.RGBA {
	if r, ok := img.(*image.RGBA); ok && r.Rect.Min == (image.Point{}) {
		return r
	}
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Rect, img, b.Min, draw.Src)
	return out
}

// turnRGBA turns img (its origin at 0, 0) by turn quarter turns
// clockwise.
func turnRGBA(img *image.RGBA, turn int) *image.RGBA {
	turn = (turn%4 + 4) % 4
	if turn == 0 {
		return img
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	if turn%2 == 1 {
		out = image.NewRGBA(image.Rect(0, 0, h, w))
	}
	for y := range h {
		for x := range w {
			var dx, dy int
			switch turn {
			case 1:
				dx, dy = h-1-y, x
			case 2:
				dx, dy = w-1-x, h-1-y
			default:
				dx, dy = y, w-1-x
			}
			i, j := img.PixOffset(x, y), out.PixOffset(dx, dy)
			copy(out.Pix[j:j+4], img.Pix[i:i+4])
		}
	}
	return out
}

// accelView is settings.get's "accelerometer", absent without one.
func (c *Core) accelView() map[string]any {
	s := &c.accel
	if s.dev == nil {
		return nil
	}
	return map[string]any{"name": s.dev.Name(), "simulated": s.sim != nil, "steps": s.steps != nil}
}

// setLiftToWake is settings.set lift_to_wake.
func (c *Core) setLiftToWake(on bool) error {
	if c.accel.dev == nil {
		return errors.New(ui.ErrNoAccelerometer)
	}
	c.settings.LiftToWake = on
	c.whenKept(c.accelFollow)
	return nil
}

// SetTilt has the simulated accelerometer read a phone held still o
// (selftest); false with a real one or no such orientation.
func (c *Core) SetTilt(o string) bool {
	v, ok := sensor.Rest(o)
	if !ok || c.accel.sim == nil {
		return false
	}
	c.accel.sim.Set(v)
	return true
}
