package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/ui"
)

// ANR ("application not responding", as on Android): after the user acts in
// the foreground app the shell sends it a ping, which the SDK answers from
// the loop that runs the app's handlers. An app still silent after ANRAfter
// is stuck (an endless loop, a blocking call in a handler), and the system,
// not the app, offers to close it or to wait. An app waiting for one of its
// capability requests (a consent dialog the user is reading) is not stuck,
// nor one whose process waits for a CPU. The offer is a decision
// (input.go): the keys the user went on pressing at the stuck app do not
// answer it. Background and frozen apps are not probed: nobody is waiting
// for them.

const defaultANRAfter = 5 * time.Second

// anrStarvedMax: the app's own wait for a CPU is left out of the ANR clock
// up to this many times ANRAfter, so an app kept off the CPU for good (or
// stuck spinning beside busier threads of its own) is still reported.
const anrStarvedMax = 2

func (c *Core) anrAfter() time.Duration {
	if c.cfg.ANRAfter > 0 {
		return c.cfg.ANRAfter
	}
	return defaultANRAfter
}

// probe pings the app unless a ping is already out.
func (c *Core) probe(a *App) {
	if !a.running || !a.ready || !a.ping.sent.IsZero() {
		return
	}
	a.ping.seq++
	a.ping.sent = c.now()
	a.ping.checked = a.ping.sent
	a.ping.cpu = cpuWait{}
	a.send(ui.Msg{T: ui.MsgPing, Value: strconv.Itoa(a.ping.seq)})
}

func (c *Core) pong(a *App, v string) {
	if v != strconv.Itoa(a.ping.seq) {
		return
	}
	seq := a.ping.seq
	a.ping.sent = time.Time{}
	if c.dropANR(a) {
		c.log.Printf("%s answers again", a.M.ID)
	}
	c.inputPong(a)
	c.settlePong(a, seq)
}

// dropANR takes a's ANR dialog down, if it is up: the app answered, or its
// process ended (nothing is left to close or wait for).
func (c *Core) dropANR(a *App) bool {
	for _, o := range c.overlays {
		if o, ok := o.(*anrOverlay); ok && o.app == a {
			c.popOverlay(o)
			return true
		}
	}
	return false
}

// cpuWait is what the ANR clock knows of the app's wait for a CPU since
// its ping: the total wait as last read (seen: it could be read), and how
// much of it has been left out.
type cpuWait struct {
	last, left time.Duration
	seen       bool
}

// appCPUWait is how long the app's process has waited for a CPU in all:
// the some total of its group's cpu.pressure, or without one the run delay
// of its threads (the second field of each one's schedstat).
var appCPUWait = func(c *Core, a *App) (time.Duration, bool) {
	if c.cg != nil {
		if us, ok := psiTotal(c.cg.value(a.M.ID, "cpu.pressure"), "some"); ok {
			return time.Duration(us) * time.Microsecond, true
		}
	}
	if a.proc == nil {
		return 0, false
	}
	dir := filepath.Join("/proc", strconv.Itoa(a.proc.Pid), "task")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0, false
	}
	var sum time.Duration
	ok := false
	for _, e := range ents {
		raw, err := os.ReadFile(filepath.Join(dir, e.Name(), "schedstat"))
		if f := strings.Fields(string(raw)); err == nil && len(f) >= 2 {
			if ns, err := strconv.ParseInt(f[1], 10, 64); err == nil {
				sum += time.Duration(ns)
				ok = true
			}
		}
	}
	return sum, ok
}

// leaveOutCPUWait moves a's ping on by what its process has waited for a
// CPU since the last check: while its threads were runnable and not run (a
// slow phone's few cores busy with the renderer, a service, a background
// app) it could not answer either. At most the time it has been silent so
// far: a thread's run delay is added when it gets the CPU again, late and
// at once. The wait is read from the first check after the ping on, so up
// to one tick of it still counts, as for the loop's own stall.
func (c *Core) leaveOutCPUWait(a *App, now time.Time) {
	w, ok := appCPUWait(c, a)
	p := &a.ping.cpu
	if !ok {
		p.seen = false
		return
	}
	if p.seen {
		if d := min(w-p.last, anrStarvedMax*c.anrAfter()-p.left, now.Sub(a.ping.sent)); d > 0 {
			p.left += d
			a.ping.sent = a.ping.sent.Add(d)
		}
	}
	p.last, p.seen = w, true
}

type anrOverlay struct {
	confirmOverlay
	app *App
}

func (o *anrOverlay) key(c *Core, k Key) {
	switch k.Name {
	case KeyEnter:
		c.popOverlay(o)
		o.onYes()
	case KeyEsc:
		c.popOverlay(o)
		o.onNo()
	}
}

// checkANR runs on the clock's tick; waited is how long that tick waited
// for the loop.
func (c *Core) checkANR(waited time.Duration) {
	a := c.fg
	if a == nil || a.ping.sent.IsZero() || a.killed {
		return
	}
	now := c.now()
	// The clock goes on at most a check's interval at a time: while the
	// loop itself did not run (a durable write waiting for a busy disk, a
	// process starved of the CPU) the app's answer may have been waiting
	// behind it.
	if gap, tick := now.Sub(a.ping.checked), time.Duration(c.screen.tick.Load()); !a.ping.checked.IsZero() && gap > tick {
		a.ping.sent = a.ping.sent.Add(gap - tick)
	}
	a.ping.checked = now
	c.leaveOutCPUWait(a, now)
	if a.waiting > 0 || a.debugging || c.voipRinging(a) || time.Now().UnixNano() < a.heldUntil.Load() {
		// Waiting on the system (a dialog the user has not answered, its
		// call's incoming-call screen, which the dialog would cover),
		// paused in the computer's debugger, or its answer held back while
		// the Shell rests for the loop's time its messages took (guard.go):
		// not stuck.
		a.ping.sent, a.ping.cpu.left = now, 0
		return
	}
	// The loop runs in order: an answer read before the tick was posted
	// has been handled, one read since waits behind it while the loop
	// catches up on what came in meanwhile (after a stall, the ticks
	// posted during it run one after another, each after the housekeeping
	// of the one before). The app is judged as of the tick's posting.
	silent := now.Sub(a.ping.sent) - waited
	if silent < c.anrAfter() {
		return
	}
	for _, o := range c.overlays {
		if _, ok := o.(*anrOverlay); ok {
			return
		}
	}
	c.log.Printf("%s has not answered for %s (ANR)", a.M.ID, silent.Round(time.Millisecond))
	c.report(Report{Kind: reportHang, Who: reportApp, Name: a.M.ID, Label: a.M.Name, AppVersion: a.M.Version,
		Reason: fmt.Sprintf("no answer to the system for %s after the user acted", c.anrAfter()),
		Log:    c.runLog("shell.log", reportLines)})
	o := &anrOverlay{app: a}
	o.confirmOverlay = confirmOverlay{
		text: tr.T("“%s” is not responding\nClose it, or wait a little longer?", a.M.Name), yes: tr.T("Close app"), no: tr.T("Wait"),
		onYes: func() {
			c.log.Printf("%s closed by the user after an ANR", a.M.ID)
			c.endApp(a, endUnwanted)
		},
		// Waiting starts the clock again; the same ping is still out.
		onNo: func() { a.ping.sent, a.ping.cpu.left = c.now(), 0 },
	}
	c.pushOverlay(o)
}
