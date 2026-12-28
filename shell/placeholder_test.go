package shell

import (
	"encoding/json"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

const (
	startAsksID = "test.startasks"
	// startStall: how long the loop stands still in the start's second
	// request; a rest for it was about five times as long.
	startStall = time.Second
	// startWork: the CPU time the Shell spends on that request instead;
	// it earns a rest of about five times the part over appLoopBurst.
	startWork = 500 * time.Millisecond
	// startPageWithin: the start's page after the stall (two round trips
	// and the page, on a busy machine), well under that rest.
	startPageWithin = 2500 * time.Millisecond
)

// startAsksApp starts as Settings does (apps/settings/main.go's load): its
// first page waits for the answers to three requests, one after another.
func startAsksApp() int {
	// The process the Shell started (TestFakeApp): its connection, not sdktest's.
	app, err := sdk.New()
	if err != nil {
		return 2
	}
	app.OnStart = func(string) {
		var perms, st, radio json.RawMessage
		app.Go(ui.CapPermList, nil, &perms, func(error) {
			app.Go(ui.CapSettingsGet, nil, &st, func(error) {
				app.Go(ui.CapRadioState, nil, &radio, func(error) {
					app.Reset(ui.Screen{ID: "root", Title: "Started"})
				})
			})
		})
	}
	_ = app.Run()
	return 0
}

const ringsID = "test.rings"

// ringsApp reports an incoming call as the chat sample does for its VoIP
// push (a "call" notification), its list behind it.
func ringsApp() int {
	// The process the Shell started (TestFakeApp): its connection, not sdktest's.
	app, err := sdk.New()
	if err != nil {
		return 2
	}
	app.OnStart = func(string) {
		app.Reset(ui.Screen{ID: "list", Title: "Chats"})
		app.Notify(ui.Notification{ID: "ring:1", Kind: "call", Title: "Zhang San", Body: "Invites you to a video call"})
	}
	_ = app.Run()
	return 0
}

// stallLog holds the loop the first time the Shell logs a line naming
// mark: for startStall without work (a durable write on a busy disk), or
// with work, on the CPU for startWork. ended: when it let go.
type stallLog struct {
	w     io.Writer
	mark  string
	work  bool
	once  atomic.Bool
	ended atomic.Int64
}

func (l *stallLog) Write(p []byte) (int, error) {
	if strings.Contains(string(p), l.mark) && l.once.CompareAndSwap(false, true) {
		if l.work {
			busyFor(startWork)
		} else {
			time.Sleep(startStall)
		}
		l.ended.Store(time.Now().UnixNano())
	}
	return l.w.Write(p)
}

// startRig is a Shell with startAsksApp whose loop is held where
// settings.get first sets up location (locInit), inside the app's request:
// standing still, or working for the app.
func startRig(t *testing.T, work bool) (*hostileRig, *stallLog) {
	t.Helper()
	r := newHostileRig(t, map[string]string{startAsksID: `,"permissions":["system"]`})
	l := &stallLog{w: r.c.log.Writer(), mark: "location: receiver", work: work}
	r.c.log.SetOutput(l)
	r.c.booted = time.Now().Add(-bootDuration)
	return r, l
}

// stallOver waits for the hold in a's start and says when it ended.
func (r *hostileRig) stallOver(a *App, l *stallLog) time.Time {
	r.t.Helper()
	if !r.until(fakeAppHello, func() bool { return l.ended.Load() != 0 || !a.running }) || !a.running {
		r.t.Fatalf("the start never asked for settings.get (running %v)", a.running)
	}
	return time.Unix(0, l.ended.Load())
}

// firstPage waits startPageWithin from since for a's first page.
func (r *hostileRig) firstPage(a *App, since time.Time, what string) {
	r.t.Helper()
	r.until(time.Until(since.Add(startPageWithin)), func() bool { return a.top() != nil })
	if a.top() == nil {
		r.t.Fatalf("no page %v after %s (the Shell rests reading it until %v after); the screen:\n%s",
			time.Since(since).Round(time.Millisecond), what, time.Unix(0, a.heldUntil.Load()).Sub(since).Round(time.Millisecond), r.c.Render().Plain())
	}
	r.t.Logf("the first page %v after %s", time.Since(since).Round(time.Millisecond), what)
}

// restOfWork waits for the rest a's start earned with the Shell's work
// and checks it is as long as that work makes it.
func (r *hostileRig) restOfWork(a *App, ended time.Time) time.Time {
	r.t.Helper()
	if !r.until(startWork, func() bool { return a.heldUntil.Load() != 0 || a.top() != nil }) || a.top() != nil {
		r.t.Fatalf("not rested for %v of the loop's CPU spent on its request (page %v)", startWork, a.top() != nil)
	}
	held := time.Unix(0, a.heldUntil.Load())
	if least := (startWork - appLoopBurst) * (1 + appLoopShare); held.Sub(ended) < least {
		r.t.Fatalf("rested until %v after the work, under the %v that work earns", held.Sub(ended).Round(time.Millisecond), least)
	}
	r.t.Logf("rested until %v after the work", held.Sub(ended).Round(time.Millisecond))
	return held
}

// pageAfter waits for a's first page and checks it came only after held.
func (r *hostileRig) pageAfter(a *App, held time.Time) {
	r.t.Helper()
	var seen time.Time
	r.until(time.Until(held.Add(startPageWithin)), func() bool {
		if a.top() != nil && seen.IsZero() {
			seen = time.Now()
		}
		return !seen.IsZero()
	})
	switch {
	case seen.IsZero():
		r.t.Fatalf("no page %v after the rest", startPageWithin)
	case seen.Before(held):
		r.t.Fatalf("the page came %v before the rest was over", held.Sub(seen).Round(time.Millisecond))
	}
	r.t.Logf("the page %v after the rest", seen.Sub(held).Round(time.Millisecond))
}

// Settings' start while the loop stands still in its second request (a
// durable write on a busy disk, a machine that stood still: the selftest
// after a Shell restart, where settings.get first set up location): the
// Shell charged the stall to the app and rested reading it for five times
// as long, the first page waited behind the rest, and the screen said the
// app was starting all that time. The page comes once the stall is over.
func TestPlaceholderNotKeptByALoopStall(t *testing.T) {
	if !alone(t) {
		return
	}
	r, l := startRig(t, false)
	a := r.launch(startAsksID)
	r.firstPage(a, r.stallOver(a, l), "the loop's stall")
}

// The same start in the background: a stall is not charged there either,
// so there is no rest of the stall's for opening the app to wait out.
func TestPlaceholderNoRestForAStall(t *testing.T) {
	if !alone(t) {
		return
	}
	r, l := startRig(t, false)
	a := r.app(startAsksID)
	if err := r.c.spawn(a); err != nil {
		t.Fatal(err)
	}
	ended := r.stallOver(a, l)
	r.firstPage(a, ended, "the loop's stall in the background")
	// The start's own messages may earn a short rest (longer under -race);
	// the stall's would be about five times startStall.
	if held := a.heldUntil.Load(); held != 0 && time.Unix(0, held).Sub(ended) > startStall {
		t.Fatalf("rested until %v after the stall", time.Unix(0, held).Sub(ended).Round(time.Millisecond))
	}
	r.c.Launch(a, "")
	if !r.until(time.Second, func() bool { return r.c.fg == a && a.top() != nil }) {
		t.Fatalf("opened, the app shows no page (in front %v)", r.c.fg == a)
	}
}

// A start whose request makes the Shell work on the CPU (a hostile app,
// or a request that dear) is rested for that work as before: opening the
// app does not end the rest, its page comes once the rest is over.
func TestPlaceholderWaitsForARestOfWork(t *testing.T) {
	if !alone(t) {
		return
	}
	r, l := startRig(t, true)
	a := r.app(startAsksID)
	if err := r.c.spawn(a); err != nil {
		t.Fatal(err)
	}
	held := r.restOfWork(a, r.stallOver(a, l))
	if time.Until(held) < startWork {
		t.Fatalf("the rest is nearly over (%v left) before the app is opened", time.Until(held).Round(time.Millisecond))
	}
	r.c.Launch(a, "")
	r.pageAfter(a, held)
}

// The same work in the start of an app in front: rested for it as before,
// the screen saying the app is starting meanwhile.
func TestAnAppsHeavyStartIsRested(t *testing.T) {
	if !alone(t) {
		return
	}
	r, l := startRig(t, true)
	a := r.launch(startAsksID)
	held := r.restOfWork(a, r.stallOver(a, l))
	if s := r.c.Render().Plain(); !strings.Contains(s, tr.T("Starting “%s”…", a.M.Name)) {
		t.Fatalf("while it rests, the screen:\n%s", s)
	}
	r.pageAfter(a, held)
}

// An app whose process ends while its incoming-call screen is up (ended by
// the system, crashed) takes the screen and its ring with it. Answered, the
// screen brought to the front the app with no process, which nothing
// started: its screen said it was starting for good (the soak's round 91 of
// 2026-12-12, the chat sample's start on the screen after the answer, no
// process).
func TestPlaceholderNotKeptByACallWhoseAppEnded(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newHostileRig(t, map[string]string{ringsID: `,"permissions":["voip"]`})
	a := r.app(ringsID)
	if err := r.c.spawn(a); err != nil {
		t.Fatal(err)
	}
	ringing := func() bool {
		for _, o := range r.c.overlays {
			if in, ok := o.(*incomingOverlay); ok && in.app == a {
				return true
			}
		}
		return false
	}
	if !r.until(fakeAppHello, ringing) {
		t.Fatalf("no incoming-call screen (running %v)", a.running)
	}
	if err := r.c.KillApp(ringsID); err != nil {
		t.Fatal(err)
	}
	if !r.until(fakeAppHello, func() bool { return !a.running }) {
		t.Fatal("the app did not end")
	}
	if ring := r.c.sysWant["voip-ring:"+ringsID]; ringing() || ring {
		t.Errorf("the app ended, yet its incoming-call screen is up (%v) or its ring on (%v)", ringing(), ring)
	}
	r.pump(overlayArmDelay)
	r.c.Key(Named(KeyEnter))
	r.pump(200 * time.Millisecond)
	if r.c.fg == a && !a.running {
		t.Fatalf("answered after the app ended: in front with no process and none on its way; the screen:\n%s", r.c.Render().Plain())
	}
}

// After a Shell restart an app taken over has no page until it sends its
// pages again (ui.MsgResync); opened before that, the screen says it is
// starting. A message of its that holds the loop without work then does
// not hold its pages back, nor later ones; the same time of work on the
// CPU is rested for as before.
func TestPlaceholderAfterARestartNotKeptByAStall(t *testing.T) {
	if !alone(t) {
		return
	}
	c, a, _, app := anrRig(t)
	send := func(m any) {
		b, _ := json.Marshal(m)
		if _, err := app.Write(append(b, '\n')); err != nil {
			t.Fatal(err)
		}
	}
	held := func(mark string, m ui.Msg, title string) time.Duration {
		send(map[string]any{"t": mark})
		for handled := false; !handled; time.Sleep(time.Millisecond) {
			_ = c.onLoop(func() error { handled = a.guard.unknown[mark]; return nil })
		}
		sent := time.Now()
		send(m)
		for shown := ""; shown != title; time.Sleep(5 * time.Millisecond) {
			if time.Since(sent) > slowFor*(1+appLoopShare)+5*time.Second {
				t.Fatalf("%q never shown", title)
			}
			_ = c.onLoop(func() error {
				if v := a.top(); v != nil {
					shown = v.S.Title
				}
				return nil
			})
		}
		return time.Since(sent)
	}
	quick := slowFor * (1 + appLoopShare) / 2
	if d := held(stallMark, ui.Msg{T: ui.MsgReset, Screen: &ui.Screen{ID: "main", Title: "Slow"}}, "Slow"); d > quick {
		t.Fatalf("no page %v after it was sent: held behind a rest for the loop's stall", d.Round(time.Millisecond))
	} else {
		t.Logf("the pages %v after they were sent", d.Round(time.Millisecond))
	}
	if d := held(stallMark+"-paged", ui.Msg{T: ui.MsgUpdate, Screen: &ui.Screen{ID: "main", Title: "Slow again"}}, "Slow again"); d > quick {
		t.Fatalf("with its page up, the message after a stall was read %v after it was sent: rested for the stall", d.Round(time.Millisecond))
	}
	if d := held(slowMark, ui.Msg{T: ui.MsgUpdate, Screen: &ui.Screen{ID: "main", Title: "Worked"}}, "Worked"); d < slowFor {
		t.Fatalf("the message after %v of the loop's work for the app was read %v after it was sent, not rested", slowFor, d.Round(time.Millisecond))
	}
}
