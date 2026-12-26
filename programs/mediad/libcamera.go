package mediad

import (
	"errors"
	"io/fs"
	"log"
	"sync"
	"time"

	"github.com/kario-os/kario/camerad"
	"github.com/kario-os/kario/media"
)

// The camera through libcamera: phone-camerad (package camerad) runs it in
// its sandbox while something looks at it (a viewfinder or a scan on
// screen, a photo being taken) and for linger after, so the sensor and the
// lens are powered no longer. One camera runs at a time: the sensors share
// the camera receiver, and libcamera holds its media device.

const (
	// lcW×lcH is the helper's frame, upright: the photo. Viewfinders and the
	// scanner take its middle, scaled.
	lcW, lcH = 1200, 1600
	lcFPS    = 15
	// linger: the camera stays on this long after the last look, so a
	// screen drawn again or an app switched back to does not restart it.
	linger = 3 * time.Second
	// switchAfter: the running camera gives way to the other one asked for
	// once nothing looked at it for this long; one still looked at keeps
	// running and the other shows nothing.
	switchAfter = time.Second
	startWait   = 20 * time.Second
	listWait    = 20 * time.Second
	// A helper that failed is started again after retryMin, doubling up to
	// retryMax while it keeps failing.
	retryMin, retryMax = time.Second, 30 * time.Second
	// stillFrames: a photo from a camera just started waits for this many
	// frames (the software ISP's exposure and white balance settle), at
	// most stillWait (within the Shell's 15 s for a call).
	stillFrames = 8
	stillWait   = 10 * time.Second
	stillPoll   = 20 * time.Millisecond
	lcTick      = 100 * time.Millisecond
	// refocusTries: a scan that read nothing in this many tries sweeps the
	// lens again.
	refocusTries = 12
)

// lc is the libcamera camera when phone-camerad finds one.
var lc *lcCamera

// listEvery, listFor: a helper that found no camera as mediad started,
// maybe before the kernel's camera drivers probed (mediad starts on the
// Shell's first call), lists them again this often for this long.
var listEvery, listFor = 5 * time.Second, time.Minute

// useLibcamera makes the cameras the helper listed the service's; s.mu is
// held once the service runs.
func useLibcamera(helper camerad.Config, cams []camerad.Camera) {
	if lc != nil {
		lc.Close()
	}
	lc = newLibcamera(helper, cams, lcW, lcH)
	backend := camerad.BackendLibcamera
	if helper.Backend == camerad.BackendHAL {
		backend = camerad.BackendHAL
	}
	camera, cameraName = lc.Source("back"), backend+":"+lc.pick("back").Model
	for _, c := range cams {
		log.Printf("camera: %s %s (%s)", c.Location, c.Model, c.ID)
	}
}

// relist lists the cameras again until the helper finds one (listEvery,
// listFor), else tries the V4L2 cameras; the viewfinders, scans and calls
// opened from then on use the camera found.
func (s *server) relist(helper camerad.Config) {
	for end := time.Now().Add(listFor); time.Now().Before(end); {
		time.Sleep(listEvery)
		cams, err := camerad.List(helper, listWait)
		if err != nil || len(cams) == 0 {
			continue
		}
		s.mu.Lock()
		useLibcamera(helper, cams)
		s.card = nil
		s.mu.Unlock()
		return
	}
	log.Printf("camera: phone-camerad found none in %s", listFor)
	s.mu.Lock()
	defer s.mu.Unlock()
	if openV4L2() {
		s.card = nil
	}
}

type lcCamera struct {
	cfg  camerad.Config
	cams []camerad.Camera
	w, h int
	kick chan struct{}
	// quit is closed by Close, ran once run returned.
	quit, ran chan struct{}
	closing   sync.Once

	mu      sync.Mutex
	wanted  map[string]time.Time // camera id: when it was last looked at
	helper  *camerad.Helper
	on      string // the helper's camera
	started time.Time
	frames  int // the frames of the helpers before
	fails   int // helpers in a row that failed
	retry   time.Time
}

func newLibcamera(cfg camerad.Config, cams []camerad.Camera, w, h int) *lcCamera {
	l := &lcCamera{cfg: cfg, cams: cams, w: w, h: h, kick: make(chan struct{}, 1), quit: make(chan struct{}),
		ran: make(chan struct{}), wanted: map[string]time.Time{}}
	go l.run()
	return l
}

// Close turns the camera off for good: the helper ends and none starts
// again, whatever looks at it. It returns once run has.
func (l *lcCamera) Close() {
	l.closing.Do(func() { close(l.quit) })
	<-l.ran
}

// pick is the camera facing that side (back when ""), else the first.
func (l *lcCamera) pick(facing string) camerad.Camera {
	if facing == "" {
		facing = "back"
	}
	for _, c := range l.cams {
		if c.Location == facing {
			return c
		}
	}
	return l.cams[0]
}

// want notes that camera id is looked at now; the helper if it runs id.
func (l *lcCamera) want(id string) *camerad.Helper {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.wanted[id] = time.Now()
	if l.helper != nil && l.on == id {
		return l.helper
	}
	l.poke()
	return nil
}

// poke wakes run; l.mu is held.
func (l *lcCamera) poke() {
	select {
	case l.kick <- struct{}{}:
	default:
	}
}

func (l *lcCamera) run() {
	defer close(l.ran)
	tick := time.NewTicker(lcTick)
	defer tick.Stop()
	for {
		select {
		case <-l.kick:
		case <-tick.C:
		case <-l.quit:
		}
		// Before a step, whichever woke it: a step may start a helper.
		select {
		case <-l.quit:
			l.mu.Lock()
			hp := l.helper
			l.mu.Unlock()
			if hp != nil {
				l.stop(hp, false)
			}
			return
		default:
		}
		l.step(time.Now())
	}
}

// step starts, stops or swaps the helper for what is looked at.
func (l *lcCamera) step(now time.Time) {
	l.mu.Lock()
	hp, on, seen, retry := l.helper, l.on, l.wanted[l.on], l.retry
	next, last := "", time.Time{}
	for id, t := range l.wanted {
		if now.Sub(t) < linger && t.After(last) {
			next, last = id, t
		}
	}
	l.mu.Unlock()
	if hp != nil {
		select {
		case <-hp.Done():
			l.stop(hp, true)
			return
		default:
		}
		if now.Sub(seen) >= linger || next != on && now.Sub(seen) >= switchAfter {
			l.stop(hp, false)
		}
		return
	}
	if next == "" || now.Before(retry) {
		return
	}
	nh, err := camerad.Start(l.cfg, next, l.w, l.h, lcFPS, startWait)
	l.mu.Lock()
	defer l.mu.Unlock()
	if err != nil {
		l.failed(now)
		log.Printf("camera %s: %v", next, err)
		return
	}
	l.helper, l.on, l.started = nh, next, now
	hi := nh.Hello
	log.Printf("camera on: %s %s, %dx%d from %s %s, orientation %d, lens %v", hi.Location, hi.Model, hi.W, hi.H, hi.Format, hi.Buffer, hi.Orientation, hi.Lens)
}

// stop ends hp; crashed: it ended by itself.
func (l *lcCamera) stop(hp *camerad.Helper, crashed bool) {
	n, err := int(hp.Seq()), hp.Err()
	hp.Close()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.helper, l.frames = nil, l.frames+n
	if !crashed {
		l.fails = 0
		log.Printf("camera off after %d frames", n)
		l.poke()
		return
	}
	if time.Since(l.started) > retryMax {
		l.fails = 0
	}
	l.failed(time.Now())
	log.Printf("camera %s: the helper ended after %d frames (%v)", l.on, n, err)
}

// failed puts the next start off; l.mu is held.
func (l *lcCamera) failed(now time.Time) {
	l.fails++
	l.retry = now.Add(min(retryMin<<min(l.fails-1, 5), retryMax))
}

// Source is the camera facing that side: the middle of its frames, filling
// the frame asked for; grey while it starts.
func (l *lcCamera) Source(facing string) media.Source {
	id := l.pick(facing).ID
	return func(_ float64, f *media.Frame) {
		drawn := false
		if hp := l.want(id); hp != nil {
			hp.View(func(src *media.Frame) { cover(f, src); drawn = true })
		}
		if !drawn {
			media.Off(0, f)
		}
	}
}

// Look is Source in grey, for the scanner.
func (l *lcCamera) Look(facing string) media.GraySource {
	id := l.pick(facing).ID
	return func(_ float64, g *media.Gray) {
		drawn := false
		if hp := l.want(id); hp != nil {
			hp.View(func(src *media.Frame) { coverGray(g, src); drawn = true })
		}
		if !drawn {
			for i := range g.Pix {
				g.Pix[i] = 25
			}
		}
	}
}

// Still is a photo from the camera facing that side, its whole frame: the
// newest once the camera has given stillFrames.
func (l *lcCamera) Still(facing string) (*media.Frame, error) {
	id := l.pick(facing).ID
	deadline := time.Now().Add(stillWait)
	for {
		if hp := l.want(id); hp != nil && hp.Seq() >= stillFrames {
			f := media.NewFrame(hp.Hello.W, hp.Hello.H)
			if hp.View(func(src *media.Frame) { copy(f.Pix, src.Pix) }) {
				return f, nil
			}
		}
		if time.Now().After(deadline) {
			return nil, errors.New("the camera gave no picture")
		}
		time.Sleep(stillPoll)
	}
}

// Focus sweeps the running camera's lens again.
func (l *lcCamera) Focus() {
	l.mu.Lock()
	hp := l.helper
	l.mu.Unlock()
	if hp != nil && hp.Hello.Lens {
		_ = hp.Focus()
	}
}

// info adds the cameras, the one running (its side, "" with none) and the
// frames so far to info's answer.
func (l *lcCamera) info(m map[string]any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n, on := l.frames, ""
	if l.helper != nil {
		n += int(l.helper.Seq())
		for _, c := range l.cams {
			if c.ID == l.on {
				on = c.Location
			}
		}
	}
	m["frames"], m["cameras"], m["camera_on"] = n, l.cams, on
}

// cover fills dst with the middle of src at dst's aspect, scaled.
func cover(dst, src *media.Frame) {
	ox, oy, vw, vh := middle(src.W, src.H, dst.W, dst.H)
	for y := 0; y < dst.H; y++ {
		row := src.Pix[(oy+(2*y+1)*vh/(2*dst.H))*src.W*3:]
		out := dst.Pix[y*dst.W*3:]
		for x := 0; x < dst.W; x++ {
			sx := (ox + (2*x+1)*vw/(2*dst.W)) * 3
			copy(out[3*x:3*x+3], row[sx:sx+3])
		}
	}
}

// coverGray is cover's luminance.
func coverGray(dst *media.Gray, src *media.Frame) {
	ox, oy, vw, vh := middle(src.W, src.H, dst.W, dst.H)
	for y := 0; y < dst.H; y++ {
		row := src.Pix[(oy+(2*y+1)*vh/(2*dst.H))*src.W*3:]
		out := dst.Pix[y*dst.W:]
		for x := 0; x < dst.W; x++ {
			p := row[(ox+(2*x+1)*vw/(2*dst.W))*3:]
			out[x] = uint8((77*int(p[0]) + 150*int(p[1]) + 29*int(p[2])) >> 8)
		}
	}
}

// middle is the largest rectangle of w×h's aspect in the middle of sw×sh.
func middle(sw, sh, w, h int) (x, y, vw, vh int) {
	vw, vh = sw, sh
	if w*sh > h*sw {
		vh = sw * h / w
	} else {
		vw = sh * w / h
	}
	return (sw - vw) / 2, (sh - vh) / 2, vw, vh
}

// cameraConfig is how to run phone-camerad: helper, or lib/phone/bin's in
// the install prefix when ""; false without one ("none", or not
// installed). As root it runs only through phone-sandbox, beside it. With
// socket (phone-camerad.socket, where mediad runs as a user of its own)
// that socket's instances run it.
func cameraConfig(helper, socket string) (camerad.Config, bool) {
	if helper == "none" {
		return camerad.Config{}, false
	}
	c, err := camerad.Installed(helper)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("camera: %v", err)
		}
		return camerad.Config{}, false
	}
	if socket != "" {
		return throughSocket(c, socket), true
	}
	return c, true
}

// throughSocket is how to run the helper c says through socket: its
// instances run it with a Config of their own, so mediad keeps the program
// and the board's backend, which names the camera (useLibcamera).
func throughSocket(c camerad.Config, socket string) camerad.Config {
	return camerad.Config{Program: c.Program, Backend: c.Backend, Socket: socket}
}
