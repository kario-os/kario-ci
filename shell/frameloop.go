package shell

import (
	"time"

	cv "github.com/kario-os/kario/canvas"
)

// The device mode's loop (phone-shell --gui): the Shell's events run, and
// the renderer is sent a frame when something changed. A frame goes out
// as soon as an event has run, so an input is drawn without waiting, and
// at most one a period of the panel's rate (framePeriod) since the last
// one sent: events come in bursts (a held key, an app's pages, a video's
// frames) and the renderer draws no more than the panel shows (it merges
// frames that queue). A
// push that changed nothing sends nothing and does not count, so an app's
// answer to a key goes out at once as well. An idle phone does not wake
// up to draw, and one with its screen dark (off, or at the face in a
// call) arms no frame timer at all (wakes.go), the boot animation's
// included; the boot animation ticks while it runs and the screen is on.

// framePeriod is the shortest time between two frames sent: a period of
// the panel's rate in whole milliseconds (16 at 60 Hz, 8 at 120), so that
// no frame is held past the refresh that could show it.
func (c *Core) framePeriod() time.Duration {
	return time.Duration(1000/c.panelHz()) * time.Millisecond
}

// framePacer says when the next frame may go: at once, or a frame period
// after the last one sent.
type framePacer struct{ sent time.Time }

func (p *framePacer) delay(now time.Time, period time.Duration) time.Duration {
	return max(0, period-now.Sub(p.sent))
}

// RunFrames is the device mode's loop until the Shell quits. A renderer
// that exits is started again and told about through restarted; one that
// does not start is tried again later (retry), the loop turning on with
// nothing drawn, until the Shell gives up: restarted gets the error, and
// the loop ends. The one that exited is reaped and the next started off
// the loop: a start waits up to 10 s for ready, twice when the GPU path
// failed, and an incoming call, alarms and the apps cannot wait that long.
func (w *RendererWatch) RunFrames(restarted func(error)) {
	c := w.c
	var pace framePacer
	var meter allocMeter
	var can *cv.Canvas
	// died is nil while there is no renderer; then reaped brings how the
	// one that died ended, again times the next start and started brings
	// what came of it, each nil while not under way.
	var frame, again <-chan time.Time
	var reaped chan string
	var started chan *rendererLaunch
	var crashed bool
	died := w.G.Done()
	soon := func() {
		if frame == nil && died != nil && !c.screen.dark() {
			frame = time.After(pace.delay(time.Now(), c.framePeriod()))
		}
	}
	defer func() {
		if started != nil {
			go func(ch <-chan *rendererLaunch) {
				if l := <-ch; l.g != nil {
					l.g.Close()
				}
			}(started)
		}
	}()
	soon()
	for !c.Quit() {
		select {
		case f := <-c.Events():
			c.wakes.event(f)
			f()
			soon()
		case <-frame:
			frame = nil
			c.wakes.frame()
			if !c.screen.dark() {
				n := w.G.stats.Frames
				before := meter.now()
				can = c.Layout(can)
				rendered := meter.now()
				_ = w.G.Push()
				w.G.stats.Cost.add(before, rendered, meter.now())
				if w.G.stats.Frames != n {
					pace.sent = time.Now()
				}
			}
			if c.BootProgress() >= 0 {
				soon()
			}
		case <-died:
			// The renderer died; the shell has every piece of state, so a
			// new one only needs the current frame.
			died, frame = nil, nil
			g, ch := w.G, make(chan string, 1)
			crashed, reaped = !g.Recycled(), ch
			go func() { ch <- g.reap(exitWait) }()
		case reason := <-reaped:
			reaped = nil
			again = time.After(w.ended(reason, crashed))
		case <-again:
			again = nil
			l, ch := w.launch(), make(chan *rendererLaunch, 1)
			started = ch
			go func() { ch <- l.run(c) }()
		case l := <-started:
			started = nil
			if err := w.startNext(l); err != nil {
				pause, gaveUp := w.retry(err)
				if gaveUp != nil {
					restarted(gaveUp)
					return
				}
				again = time.After(pause)
				continue
			}
			restarted(nil)
			died = w.G.Done()
			soon()
		}
	}
}
