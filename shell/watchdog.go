package shell

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"time"
)

// RendererWatch keeps a pixel renderer on the panel: a renderer that dies is
// started again and gets the whole current frame (the shell owns all state,
// so nothing is lost); after maxCrashes within crashWindow the shell moves to
// the fallback renderer when the image has one. Without one it keeps
// restarting the same renderer, a little slower. One that died on the GPU
// path, or did not start on it, is started on the CPU (gpuguard.go). On the
// device's loop (RunFrames) the one that died is reaped and the next started
// off the loop, which keeps turning; a start that fails counts as a crash
// and is tried again after a longer wait each time (retry), until the Shell
// has been without a renderer for rendererGone.
type RendererWatch struct {
	c       *Core
	dev     Device
	paths   []string
	args    []string
	idx     int
	crashes []time.Time
	G       *GUI
	// lost is when the renderer in G ended, zero while it runs; failed,
	// the starts that failed since.
	lost   time.Time
	failed int
}

const (
	maxCrashes  = 3
	crashWindow = time.Minute
	// exitWait: how long a renderer whose output ended has to exit before
	// it is killed (reap).
	exitWait = 500 * time.Millisecond
)

// crashBackoff is the wait before a start once maxCrashes crashed within
// crashWindow and no fallback is left, and after a start that failed:
// twice that after each start that failed in a row, up to startPauseMax.
//
// rendererGone is how long the Shell goes without a renderer before it
// gives up and exits failed (phone-shell's runGUI). The waits ride out
// what passes by itself (the renderer before letting go of the display,
// a GPU reset, memory freed), the screen dark meanwhile. Past that, a new
// Shell is the stronger remedy: systemd ends whatever is left in the
// service (a renderer before that still holds the display) and starts
// one, which takes the apps over from the fd store.
var (
	crashBackoff  = 2 * time.Second
	startPauseMax = 30 * time.Second
	rendererGone  = 5 * time.Minute
)

// RendererGoneEnv: seconds the Shell goes without a renderer before it
// gives up, in place of rendererGone (the tests' Shells).
const RendererGoneEnv = "PHONE_RENDERER_GONE"

// WatchRenderer starts the primary renderer (or the fallback when the
// primary does not start); args go to every renderer it starts.
func WatchRenderer(c *Core, dev Device, primary, fallback string, args ...string) (*RendererWatch, error) {
	w := &RendererWatch{c: c, dev: dev, paths: []string{primary}, args: args}
	if fallback != "" && fallback != primary {
		if _, err := os.Stat(fallback); err == nil {
			w.paths = append(w.paths, fallback)
		}
	}
	var err error
	for w.idx = range w.paths {
		if w.G, err = w.start(); err == nil {
			return w, nil
		}
		c.log.Printf("renderer %s: %v", w.paths[w.idx], err)
	}
	return nil, err
}

// rendererLaunch is one start of the renderer in use: what it starts
// with, read on the loop (launch), and what came of it (run, which
// changes nothing of the Shell's and so runs off the loop in RunFrames).
type rendererLaunch struct {
	path string
	dev  Device
	args []string
	// env: what it starts in; cpu: the same on the CPU, for a second try
	// when it asks for the GPU path and does not start there (nil: none).
	env, cpu []string
	g        *GUI
	m        guiMsg
	err      error
	// used: the env of the try that came of it; gpuErr: why the GPU
	// path's did not start.
	used   []string
	gpuErr error
}

// launch is the next start of the renderer in use; one that does not
// start on the GPU path is started once more on the CPU (gpuguard.go).
func (w *RendererWatch) launch() *rendererLaunch {
	l := &rendererLaunch{path: w.Path(), dev: w.dev, args: w.args, env: w.c.rendererEnv()}
	if w.c.gpuOff() == "" && gpuAsked(w.dev, l.env) {
		l.cpu = onCPU(l.env)
	}
	return l
}

func (l *rendererLaunch) run(c *Core) *rendererLaunch {
	l.used = l.env
	l.g, l.m, l.err = launchRenderer(c, l.path, l.dev, l.env, false, l.args...)
	if l.err != nil && l.cpu != nil {
		l.gpuErr, l.used = l.err, l.cpu
		l.g, l.m, l.err = launchRenderer(c, l.path, l.dev, l.cpu, false, l.args...)
	}
	return l
}

// take makes the renderer l started the Shell's; on the loop.
func (w *RendererWatch) take(l *rendererLaunch) (*GUI, error) {
	if l.gpuErr != nil {
		w.c.gpuFailed(fmt.Sprintf("the renderer did not start on the GPU path (%v)", l.gpuErr))
	}
	if l.err != nil {
		return nil, l.err
	}
	w.c.adoptGUI(l.g, l.m, l.dev)
	if !slices.Equal(l.used, w.c.rendererEnv()) {
		// The language, the time zone or the heat changed while it
		// started off the loop: the Recycle went to the one before.
		w.c.log.Printf("renderer: the language, time zone or GPU path changed while it started; starting it again")
		l.g.Recycle()
	}
	return l.g, nil
}

// start starts the renderer in use and waits for it.
func (w *RendererWatch) start() (*GUI, error) { return w.take(w.launch().run(w.c)) }

// Path is the renderer in use.
func (w *RendererWatch) Path() string { return w.paths[w.idx] }

// Restart replaces a renderer that exited, with one start; call it when
// G.Done() fires.
func (w *RendererWatch) Restart() error {
	crashed := !w.G.Recycled()
	time.Sleep(w.ended(w.G.reap(exitWait), crashed))
	return w.startNext(w.launch().run(w.c))
}

// ended takes the end of the renderer in G, how it ended (reap) and
// whether it crashed: one asked to quit for a language change has not.
// It says how long to wait before the next start.
func (w *RendererWatch) ended(reason string, crashed bool) time.Duration {
	now := time.Now()
	w.lost, w.failed = now, 0
	if crashed {
		w.c.rendererCrashed(w.Path(), reason)
		if w.G.info.Has("gpu") {
			w.c.gpuFailed("the renderer died on the GPU path (" + reason + ")")
		}
	}
	if w.count(now, crashed) {
		return crashBackoff
	}
	return 0
}

// count keeps the crashes of the last crashWindow, with one at now when
// crashed. At maxCrashes it moves on to the fallback renderer, or, with
// none left, says so: the next start waits.
func (w *RendererWatch) count(now time.Time, crashed bool) bool {
	if crashed {
		w.crashes = append(w.crashes, now)
	}
	recent := w.crashes[:0]
	for _, t := range w.crashes {
		if now.Sub(t) < crashWindow {
			recent = append(recent, t)
		}
	}
	w.crashes = recent
	if len(w.crashes) < maxCrashes {
		return false
	}
	if w.idx+1 < len(w.paths) {
		w.c.log.Printf("renderer %s crashed %d times in %s; switching to %s", w.Path(), len(w.crashes), crashWindow, w.paths[w.idx+1])
		w.idx++
		w.crashes = nil
		return false
	}
	return true
}

// startNext makes the renderer l started the one in use in place of the
// one that ended.
func (w *RendererWatch) startNext(l *rendererLaunch) error {
	g, err := w.take(l)
	if err != nil {
		return fmt.Errorf("restarting renderer %s: %w", w.Path(), err)
	}
	g.stats = w.G.stats
	w.G, w.lost, w.failed = g, time.Time{}, 0
	w.c.log.Printf("renderer restarted: %s (%s)", g.Info(), w.Path())
	return nil
}

// retry takes a start that failed with err as a crash and says how long
// to wait before the next one: crashBackoff, doubled for each start that
// failed before it in a row, at most startPauseMax and no later than the
// limit without a renderer (rendererGone). At the limit it returns the
// error to give up with instead.
func (w *RendererWatch) retry(err error) (time.Duration, error) {
	now := time.Now()
	limit := rendererGone
	if secs, e := strconv.Atoi(os.Getenv(RendererGoneEnv)); e == nil && secs > 0 {
		limit = time.Duration(secs) * time.Second
	}
	gone := now.Sub(w.lost)
	if gone >= limit {
		return 0, fmt.Errorf("%w; no renderer for %s", err, gone.Round(time.Second))
	}
	w.count(now, true)
	pause := min(crashBackoff<<min(w.failed, 16), startPauseMax, limit-gone)
	w.failed++
	w.c.screenLog("%v; trying again in %s", err, pause.Round(time.Millisecond))
	return pause, nil
}
