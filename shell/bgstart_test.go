package shell

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// slowStartID plays an app on a slow or loaded phone: it says hello
// slowStartHello after it starts (slowStartEnv's milliseconds when the
// Shell gives it that), and handles a push in pushHandling, then writes
// its value to pushHandled in its data directory.
const (
	slowStartID    = "test.slowstart"
	slowStartEnv   = "PHONE_FAKE_HELLO_MS"
	slowStartHello = 2 * time.Second
	pushHandling   = 100 * time.Millisecond
	pushHandled    = "handled"
)

func slowStartApp() int {
	// The process the Shell started (TestFakeApp): its connection, not sdktest's.
	app, err := sdk.New()
	if err != nil {
		return 2
	}
	hello := slowStartHello
	if ms, err := strconv.Atoi(os.Getenv(slowStartEnv)); err == nil {
		hello = time.Duration(ms) * time.Millisecond
	}
	time.Sleep(hello)
	app.OnStart = func(string) { app.Reset(ui.Screen{ID: "list", Title: "Chats"}) }
	app.OnEvent = func(name, value string) {
		if name == ui.EventPush {
			time.Sleep(pushHandling)
			_ = os.WriteFile(dataFile(pushHandled), []byte(value), 0o600)
		}
	}
	_ = app.Run()
	return 0
}

func testPush(value string) ui.Msg { return ui.Msg{T: ui.MsgEvent, Event: ui.EventPush, Value: value} }

// A push that starts its app in the background wakes it for the push's
// wake once the app is ready, not from its start: in r127's QEMU selftest
// the chat sample was ready 3.49 s after its start, got the push as its
// 3 s wake ended and was frozen 10 ms later, before it handled it. Whether
// the push starts the app, comes while the app starts (opened and left
// before its first page), or comes while its old process is being ended
// (wakeAfter; that one says hello within its grace, and the push held for
// the next process went to it and was lost), the app handles the push, has
// the whole wake after it is ready and is frozen after it: one push, one
// wake of the hourly budget.
func TestAPushThatStartsAnAppWakesItOnceReady(t *testing.T) {
	if !alone(t) {
		return
	}
	const after, wake = 200 * time.Millisecond, time.Second
	for _, how := range []string{"stopped", "starting", "ending"} {
		t.Run(how, func(t *testing.T) {
			r := newHostileRig(t, map[string]string{slowStartID: ""})
			a := r.app(slowStartID)
			r.c.SetFreezeAfter(after)
			push := func() { r.c.deliverBackground(a, testPush("p1"), wake, false, "push p1") }
			old := 0
			switch how {
			case "stopped":
				push()
			case "starting":
				r.c.Launch(a, "")
				r.c.GoHome()
				push()
			case "ending":
				env := r.c.cfg.AppEnv
				r.c.cfg.AppEnv = append(slices.Clone(env), slowStartEnv+"=0")
				if err := r.c.spawn(a); err != nil {
					t.Fatal(err)
				}
				r.c.cfg.AppEnv = env
				old = a.proc.Pid
				r.c.endApp(a, endUnhurried.within(fakeAppHello))
				push()
				if !r.until(fakeAppHello, func() bool { return !a.running || a.proc.Pid != old }) || !a.running {
					t.Fatalf("no process after the one that was ended (running %v, %d held); log:\n%s", a.running, len(a.pushQ), r.shellLog())
				}
			}
			if !r.until(fakeAppHello, func() bool { return a.running && a.proc.Pid != old && (a.ready || a.frozen) }) || !a.ready {
				t.Fatalf("not ready (running %v, frozen %v): frozen while it started, its wake counted from its start; log:\n%s",
					a.running, a.frozen, r.shellLog())
			}
			ready := time.Now()
			if !r.until(wake+10*time.Second, func() bool { return a.frozen }) {
				t.Fatalf("not frozen %v after it was ready; log:\n%s", time.Since(ready), r.shellLog())
			}
			awake := time.Since(ready)
			if raw, err := os.ReadFile(filepath.Join(r.state, "apps", slowStartID, pushHandled)); err != nil || string(raw) != "p1" {
				t.Fatalf("frozen %v after it was ready, the push not handled (%q, %v); log:\n%s", awake, raw, err, r.shellLog())
			}
			if awake < wake-50*time.Millisecond {
				t.Fatalf("frozen %v after it was ready, before its %v wake was over; log:\n%s", awake, wake, r.shellLog())
			}
			if n := len(a.pushWakes); n != 1 {
				t.Errorf("%d wakes of the hourly budget taken, want 1", n)
			}
		})
	}
}

// A VoIP push that starts its app has its deadline to report the call
// counted from when the app is ready too: before, a start slower than the
// deadline cost the app a strike (three in a day demote its VoIP pushes)
// for a call it had not yet been told of.
func TestAVoIPPushThatStartsAnAppCountsItsDeadlineFromReady(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newHostileRig(t, map[string]string{slowStartID: `,"permissions":["voip"]`})
	a := r.app(slowStartID)
	a.voipDue = r.c.now().Add(slowStartHello / 4)
	r.c.deliverBackground(a, testPush("v1"), pushVoIPBudget, true, "push v1")
	if !r.until(fakeAppHello, func() bool { return a.ready || !a.running }) || !a.running {
		t.Fatalf("not ready; log:\n%s", r.shellLog())
	}
	ready := r.c.now()
	r.pump(2 * onTick)
	if n := len(a.voipStrikes); n != 0 {
		t.Fatalf("%d strikes for a call the app was told of only now; log:\n%s", n, r.shellLog())
	}
	if due := a.voipDue.Sub(ready); due < pushVoIPBudget-100*time.Millisecond {
		t.Fatalf("its deadline to report the call %v after it was ready, want %v", due, pushVoIPBudget)
	}
}
