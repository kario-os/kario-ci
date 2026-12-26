package shell

import (
	"sync"
	"sync/atomic"
	"time"
)

// What Shutdown ends besides the apps: every helper process the Shell
// starts and leaves running, each the way its own stop does, and it waits
// for each, so that a Shell that shuts down and goes on in the same
// process (the end-to-end tests, a restart in place) leaves none behind.
// Shutdown may run off the loop (Terminate, when the loop is stuck), so
// the helpers are kept in a set with a lock of its own and Shutdown
// touches none of their other state: each one's end on the loop
// (usbHelperEnded, webProcEnded, a compile's) tidies up after it, and
// nothing starts again once the Shell is stopping. The renderer is its
// starter's (StartGUI): every one closes it, and Close waits.

// terminateWait is how long Terminate waits for the loop to take its
// Shutdown: a loop that has not turned for as long is stuck (loopwatch.go).
var terminateWait = loopStuck

// Terminate is Shutdown for a caller off the loop (phone-shell's SIGTERM
// handler); it returns once the Shell has shut down. Shutdown reads and
// writes the loop's state (the apps, the data usage it counts last), so it
// runs on the loop. A stuck loop would never run it, and on the phone the
// apps are in scopes of their own, which outlive the Shell: once the loop
// has not taken it for terminateWait, it runs where it is.
func (c *Core) Terminate() {
	var taken atomic.Bool
	done := make(chan struct{})
	shutdown := func() {
		if taken.CompareAndSwap(false, true) {
			c.Shutdown()
			close(done)
		}
	}
	// Post waits while the loop's queue is full.
	go c.Post(shutdown)
	select {
	case <-done:
	case <-time.After(terminateWait):
		shutdown()
		<-done
	}
}

// killedWait is how long a killed helper may take to be gone: one in
// uninterruptible I/O cannot end at once.
const killedWait = time.Second

// helperProc is a helper process that has started.
type helperProc struct {
	done <-chan struct{} // closed once it is gone (waited for)
	stop func()          // asks it to end, the way its own stop does
	kill func() error
	app  bool // an app's (its web process): it ends after the apps
}

// wait waits for the helper until by, then kills it.
func (h helperProc) wait(by time.Time) {
	if h.done == nil {
		return
	}
	select {
	case <-h.done:
		return
	case <-time.After(time.Until(by)):
	}
	if h.kill != nil {
		_ = h.kill()
	}
	select {
	case <-h.done:
	case <-time.After(killedWait):
	}
}

// helperSet are the helpers running.
type helperSet struct {
	mu    sync.Mutex
	l     []helperProc
	ended bool
}

// add keeps h until it is gone; once Shutdown has ended the helpers, it
// stops h at once.
func (s *helperSet) add(h helperProc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		h.stop()
		return
	}
	live := s.l[:0]
	for _, o := range s.l {
		select {
		case <-o.done:
		default:
			live = append(live, o)
		}
	}
	s.l = append(live, h)
}

// end stops the apps' helpers (app) or the others; from then on add stops
// what it is given.
func (s *helperSet) end(app bool) []helperProc {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ended = true
	var out []helperProc
	rest := s.l[:0]
	for _, h := range s.l {
		if h.app != app {
			rest = append(rest, h)
			continue
		}
		h.stop()
		out = append(out, h)
	}
	s.l = rest
	return out
}

// stateWriter is one of the Shell's writers of state files that work off
// the loop, with its wait: whether all it was given is written.
type stateWriter struct {
	name  string
	flush func(time.Duration) bool
}

// writeGrace is a stop's budget for each of the stopWriters, waited for
// in turn.
const writeGrace = 2 * time.Second

// stopWriters are the writers Shutdown waits for, a stop's budget each.
// The services' forgets (svcForgets.flush) it does not wait for.
func (c *Core) stopWriters() []stateWriter {
	ws := []stateWriter{{"thumbnails", c.flushThumbs}, {"crash records", c.crashWrites.flush}, {"problem reports", c.reports.w.flush},
		{"screen time", c.stime.w.flush}, {"bytecode", c.jsc.w.flush}, {"installs", c.pkgs.w.flush},
		{"language copy", c.locale.copyW.flush}, {"app use", c.useW.flush}, {"jobs", c.jobsW.flush},
		{"input method's dictionary", c.ime.flush}, {"settings", c.settingsW.flush}, {"located country", c.loc.locatedW.flush}}
	if c.alarms != nil {
		ws = append(ws, stateWriter{"alarms", c.alarms.w.flush})
	}
	if c.broker != nil {
		ws = append(ws, stateWriter{"permission use", c.broker.usageW.flush})
	}
	if c.addressBook != nil {
		ws = append(ws, stateWriter{"contacts", c.addressBook.Flush})
	}
	return ws
}

// endHelpers stops the helpers no app uses.
func (c *Core) endHelpers() []helperProc {
	out := c.helpers.end(false)
	if w, ok := c.wifi.(*iwdRadio); ok {
		out = append(out, w.stopEAP())
	}
	return out
}
