package shell

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// Fake apps (TestFakeApp) that hand over their state when asked for it.
// savesCallsID, the first time, then at once asks phone-mediad for a call,
// as a VoIP app does when the user calls again right as its call ends;
// savesID sends nothing more. Both are SDK apps, which answer pings.
// silentSaveID sends nothing more either, not even the answer to a ping.
const (
	savesID      = "test.saves"
	savesCallsID = "test.savescalls"
	silentSaveID = "test.silentsave"
)

func savesApp(calls bool) int {
	// The process the Shell started (TestFakeApp): its connection, not sdktest's.
	app, err := sdk.New()
	if err != nil {
		return 2
	}
	app.OnSave = func() any { return "main" }
	app.OnStart = func(string) { app.Reset(ui.Screen{ID: "main", Title: "Calls"}) }
	app.OnLifecycle = func(state string) {
		if state == ui.StateBackground && calls {
			calls = false
			app.Go(ui.CapCallStart, ui.CallStartArgs{Peer: "lisi"}, nil, nil)
		}
	}
	_ = app.Run()
	return 0
}

func silentSaveApp() int {
	fd := os.NewFile(3, "ui")
	nc, err := net.FileConn(fd)
	fd.Close()
	if err != nil {
		return 2
	}
	f := &fakeConn{uc: nc.(*net.UnixConn), rd: bufio.NewReader(nc)}
	defer runtime.KeepAlive(f)
	f.hello()
	_ = f.send(ui.Msg{T: ui.MsgReset, Screen: page("main", 1)})
	for {
		m, err := f.recv()
		if err != nil {
			return 0
		}
		if m.T == ui.MsgLifecycle && m.State == ui.StateBackground {
			_ = f.send(ui.Msg{T: ui.MsgState, Data: json.RawMessage(`"main"`)})
		}
	}
}

// procLang is the PHONE_LANG process p started with.
func procLang(t *testing.T, p *os.Process) string {
	t.Helper()
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", p.Pid))
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range bytes.Split(raw, []byte{0}) {
		if v, ok := strings.CutPrefix(string(kv), "PHONE_LANG="); ok {
			return v
		}
	}
	return ""
}

// setLanguage chooses the language id in Settings, as the user does.
func setLanguage(t *testing.T, c *Core, id string) {
	t.Helper()
	for i, l := range i18n.Languages() {
		if l.ID == id {
			if err := c.setLocale(ui.SettingLanguage, float64(i+1)); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("no language %s", id)
}

// otherLanguage is an offered language other than l.
func otherLanguage(l string) string {
	if l == i18n.Spanish {
		return i18n.English
	}
	return i18n.Spanish
}

// voipCall gives a a call of its own, as phone-mediad's answer to its
// media.call.start does.
func voipCall(c *Core, a *App, id string) {
	c.addCall(&callInfo{id: id, peer: "zhangsan", app: a, started: time.Now(), ended: make(chan struct{})}, nil)
}

// mediadRig is a hostile rig with apps, each granted the microphone, and
// a phone-mediad that answers the nth call.start with the call "call<n>"
// once the test sends on starts.
func mediadRig(t *testing.T, apps map[string]string) (*hostileRig, chan<- struct{}) {
	t.Helper()
	r := newHostileRig(t, apps)
	settingsWritten(t, r.c)
	starts, stop := make(chan struct{}, 4), t.Context()
	var n atomic.Int32
	startFakeProc(t, filepath.Join(r.c.cfg.RunDir, svc.MediadSock), func(method string, _ json.RawMessage) (any, error) {
		if method != svc.MediaCallStart {
			return map[string]int{"seconds": 1}, nil
		}
		select {
		case <-starts:
		case <-stop.Done():
			return nil, errors.New("the test ended")
		}
		id := fmt.Sprintf("call%d", n.Add(1))
		return ui.CallStartResult{CallID: id, Local: id + ".local", Remote: id + ".remote"}, nil
	})
	for id := range apps {
		r.c.broker.perms[id] = map[string]string{ui.PermMicrophone: "granted"}
	}
	return r, starts
}

// appReq has the Shell take a's request for cp with args, as from the app.
func appReq(r *hostileRig, a *App, cp string, args any) {
	raw, _ := json.Marshal(args)
	r.c.broker.handle(a, ui.Msg{T: ui.MsgReq, Req: 1 << 20, Cap: cp, Args: raw})
}

// A language change does not end an app in a call: it keeps the language
// it started in. Once all its calls are over, one on hold and a second one,
// it restarts in the new one, the app on the screen at once, as the change
// restarts one with no call; while one of its calls goes on it does not.
// Before, it kept the old language until it next started.
func TestLanguageRestartsTheAppOnceItsCallsAreOver(t *testing.T) {
	if !alone(t) {
		return
	}
	t.Setenv("PHONE_LANG", "")
	r := newHostileRig(t, map[string]string{})
	settingsWritten(t, r.c)
	a := r.launch(probeID)
	to := otherLanguage(procLang(t, a.proc))
	voipCall(r.c, a, "v1")
	voipCall(r.c, a, "v2")
	setLanguage(t, r.c, to)
	pid := a.proc.Pid
	r.pump(3 * onTick)
	if a.relaunch || a.ending || a.proc.Pid != pid {
		t.Fatalf("restarted in its calls: asked %v, ending %v; log:\n%s", a.relaunch, a.ending, r.shellLog())
	}
	r.c.dropCall("v2")
	r.pump(3 * onTick)
	if a.relaunch || a.ending || a.proc.Pid != pid {
		t.Fatalf("restarted with its call on hold going on: asked %v, ending %v; log:\n%s", a.relaunch, a.ending, r.shellLog())
	}
	r.c.dropCall("v1")
	if !r.until(fakeAppHello, func() bool { return a.running && a.ready && a.proc.Pid != pid }) {
		t.Fatalf("not started again once its calls were over (running %v, asked %v, ending %v); log:\n%s",
			a.running, a.relaunch, a.ending, r.shellLog())
	}
	if got := procLang(t, a.proc); got != to || r.c.fg != a {
		t.Fatalf("started again with PHONE_LANG %q (want %s), in front %v", got, to, r.c.fg == a)
	}
}

// A language change does not end an app whose call rings (the call would
// go as a missed one). Declined, the app is told, and runs the wake that
// lets it tell its server; then, in the background, it ends with its
// tombstone, as the change ends a background app, and opened it starts in
// the new language.
func TestLanguageRestartsARingingAppOnceItsCallIsDeclined(t *testing.T) {
	if !alone(t) {
		return
	}
	t.Setenv("PHONE_LANG", "")
	r, a := ringsRig(t)
	settingsWritten(t, r.c)
	r.c.SetFreezeAfter(200 * time.Millisecond)
	to := otherLanguage(procLang(t, a.proc))
	setLanguage(t, r.c, to)
	pid := a.proc.Pid
	r.pump(overlayArmDelay + 2*onTick)
	if a.ending || a.proc.Pid != pid || ringScreen(r.c, a, "ring:1") == nil {
		t.Fatalf("switched as its call rang: ending %v, the call on the screen %v; log:\n%s",
			a.ending, ringScreen(r.c, a, "ring:1") != nil, r.shellLog())
	}
	r.c.Key(Named(KeyEsc))
	r.pump(pushWakeBudget / 2)
	if a.ending || a.proc.Pid != pid {
		t.Fatalf("ended within the wake that tells it of the decline; log:\n%s", r.shellLog())
	}
	if !r.until(pushWakeBudget+fakeAppHello, func() bool { return !a.running }) {
		t.Fatalf("still running in the old language after its call was declined; log:\n%s", r.shellLog())
	}
	if a.tomb == nil {
		t.Fatalf("ended without its tombstone; log:\n%s", r.shellLog())
	}
	r.c.Launch(a, "")
	if !r.until(fakeAppHello, func() bool { return a.running && a.ready }) {
		t.Fatalf("not started again when opened; log:\n%s", r.shellLog())
	}
	if got := procLang(t, a.proc); got != to {
		t.Fatalf("started again with PHONE_LANG %q, want %s", got, to)
	}
}

// Answered on the incoming-call screen, the app has no call yet: it asks
// phone-mediad for one. Its restart for a language that changed as the
// call rang waits for that call, and once it is over the app restarts on
// the screen.
func TestLanguageRestartWaitsForTheAnsweredCall(t *testing.T) {
	if !alone(t) {
		return
	}
	t.Setenv("PHONE_LANG", "")
	r, starts := mediadRig(t, map[string]string{ringsID: `,"permissions":["voip","microphone"]`})
	a := r.app(ringsID)
	if err := r.c.spawn(a); err != nil {
		t.Fatal(err)
	}
	if !r.until(fakeAppHello, func() bool { return ringScreen(r.c, a, "ring:1") != nil }) {
		t.Fatalf("no incoming-call screen (running %v)", a.running)
	}
	to := otherLanguage(procLang(t, a.proc))
	setLanguage(t, r.c, to)
	pid := a.proc.Pid
	r.pump(overlayArmDelay)
	r.c.Key(Named(KeyEnter))
	if r.c.fg != a {
		t.Fatal("answered, the app is not in front")
	}
	r.pump(3 * onTick)
	if a.relaunch || a.ending || a.proc.Pid != pid {
		t.Fatalf("restarted as it answered, before its call started: asked %v, ending %v; log:\n%s", a.relaunch, a.ending, r.shellLog())
	}
	starts <- struct{}{}
	appReq(r, a, ui.CapCallStart, ui.CallStartArgs{Peer: "zhangsan"})
	if !r.until(10*time.Second, func() bool { return r.c.calls["call1"] != nil }) {
		t.Fatalf("its call did not start; log:\n%s", r.shellLog())
	}
	r.pump(3 * onTick)
	if a.relaunch || a.ending || a.proc.Pid != pid {
		t.Fatalf("restarted in its call: asked %v, ending %v; log:\n%s", a.relaunch, a.ending, r.shellLog())
	}
	appReq(r, a, ui.CapCallEnd, ui.CallControlArgs{CallID: "call1"})
	if !r.until(fakeAppHello, func() bool { return a.running && a.ready && a.proc.Pid != pid }) {
		t.Fatalf("not started again once its call was over (running %v, asked %v, ending %v); log:\n%s",
			a.running, a.relaunch, a.ending, r.shellLog())
	}
	if got := procLang(t, a.proc); got != to || r.c.fg != a {
		t.Fatalf("started again with PHONE_LANG %q (want %s), in front %v", got, to, r.c.fg == a)
	}
}

// An app asked for its state to restart for a language once its call is
// over may start another call in that wait: its media.call.start still
// with phone-mediad as the wait runs out, it is not ended. The restart is
// called off, the new call starts and goes on, and the app restarts once
// that call is over too.
func TestLanguageRestartCalledOffByACallStartedInTheSaveWait(t *testing.T) {
	if !alone(t) {
		return
	}
	t.Setenv("PHONE_LANG", "")
	const id = "test.slowchoice"
	r, starts := mediadRig(t, map[string]string{id: `,"permissions":["microphone"]`})
	a := r.launch(id)
	to := otherLanguage(procLang(t, a.proc))
	starts <- struct{}{}
	appReq(r, a, ui.CapCallStart, ui.CallStartArgs{Peer: "zhangsan"})
	if !r.until(10*time.Second, func() bool { return r.c.calls["call1"] != nil }) {
		t.Fatalf("its call did not start; log:\n%s", r.shellLog())
	}
	setLanguage(t, r.c, to)
	pid := a.proc.Pid
	appReq(r, a, ui.CapCallEnd, ui.CallControlArgs{CallID: "call1"})
	if !r.until(4*onTick, func() bool { return a.relaunch }) {
		t.Fatalf("its call over, the app in front was not asked for its state to restart; log:\n%s", r.shellLog())
	}
	appReq(r, a, ui.CapCallStart, ui.CallStartArgs{Peer: "lisi"})
	r.pump(r.c.saveWait() + 2*onTick)
	if a.relaunch || a.ending || a.proc.Pid != pid {
		t.Fatalf("with its call starting as the wait for its state ran out: still asked %v, ending %v; log:\n%s",
			a.relaunch, a.ending, r.shellLog())
	}
	starts <- struct{}{}
	if !r.until(10*time.Second, func() bool { return r.c.calls["call2"] != nil }) {
		t.Fatalf("its second call did not start; log:\n%s", r.shellLog())
	}
	r.pump(3 * onTick)
	if a.relaunch || a.ending || a.proc.Pid != pid || r.c.calls["call2"] == nil {
		t.Fatalf("restarted in its second call: asked %v, ending %v, the call on %v; log:\n%s",
			a.relaunch, a.ending, r.c.calls["call2"] != nil, r.shellLog())
	}
	appReq(r, a, ui.CapCallEnd, ui.CallControlArgs{CallID: "call2"})
	if !r.until(fakeAppHello, func() bool { return a.running && a.ready && a.proc.Pid != pid }) {
		t.Fatalf("not started again once its second call was over (running %v, asked %v, ending %v); log:\n%s",
			a.running, a.relaunch, a.ending, r.shellLog())
	}
	if got := procLang(t, a.proc); got != to || r.c.fg != a {
		t.Fatalf("started again with PHONE_LANG %q (want %s), in front %v", got, to, r.c.fg == a)
	}
}

// The same when the app hands over its state first and asks for the call
// right after it: it is not ended on its state, so its media.call.start
// is not lost with the process. It keeps its process and its new call,
// stays in the old language, and restarts once that call is over too.
// Before, it was ended as soon as its state was in.
func TestLanguageRestartCalledOffByACallStartedRightAfterTheState(t *testing.T) {
	if !alone(t) {
		return
	}
	t.Setenv("PHONE_LANG", "")
	r, starts := mediadRig(t, map[string]string{savesCallsID: `,"permissions":["microphone"]`})
	a := r.launch(savesCallsID)
	to := otherLanguage(procLang(t, a.proc))
	starts <- struct{}{}
	appReq(r, a, ui.CapCallStart, ui.CallStartArgs{Peer: "zhangsan"})
	if !r.until(10*time.Second, func() bool { return r.c.calls["call1"] != nil }) {
		t.Fatalf("its call did not start; log:\n%s", r.shellLog())
	}
	setLanguage(t, r.c, to)
	pid := a.proc.Pid
	appReq(r, a, ui.CapCallEnd, ui.CallControlArgs{CallID: "call1"})
	if !r.until(4*onTick, func() bool { return a.callStarts > 0 || a.ending || !a.running || a.proc.Pid != pid }) {
		t.Fatalf("its call over, no call asked for by the app (asked for its state %v); log:\n%s", a.relaunch, r.shellLog())
	}
	r.pump(r.c.saveWait() + 2*onTick)
	if a.ending || !a.running || a.proc.Pid != pid || a.relaunch || !a.langLate || a.saved == nil {
		t.Fatalf("with its call asked for right after its state: ending %v, running %v, process %d (was %d), asked %v, left late %v, state %s; log:\n%s",
			a.ending, a.running, a.proc.Pid, pid, a.relaunch, a.langLate, a.saved, r.shellLog())
	}
	starts <- struct{}{}
	if !r.until(10*time.Second, func() bool { return r.c.calls["call2"] != nil }) {
		t.Fatalf("its second call did not start; log:\n%s", r.shellLog())
	}
	r.pump(3 * onTick)
	if a.relaunch || a.ending || a.proc.Pid != pid || !a.langLate || r.c.calls["call2"] == nil {
		t.Fatalf("restarted in its second call: asked %v, ending %v, left late %v, the call on %v; log:\n%s",
			a.relaunch, a.ending, a.langLate, r.c.calls["call2"] != nil, r.shellLog())
	}
	appReq(r, a, ui.CapCallEnd, ui.CallControlArgs{CallID: "call2"})
	if !r.until(fakeAppHello, func() bool { return a.running && a.ready && a.proc.Pid != pid }) {
		t.Fatalf("not started again once its second call was over (running %v, asked %v, ending %v); log:\n%s",
			a.running, a.relaunch, a.ending, r.shellLog())
	}
	if got := procLang(t, a.proc); got != to || r.c.fg != a {
		t.Fatalf("started again with PHONE_LANG %q (want %s), in front %v", got, to, r.c.fg == a)
	}
}

// An app on the screen that hands over its state for a language change
// and sends nothing more is ended as before: one that answers pings once
// it has answered the one sent after its state, one that answers none
// holdMax after its state, either well before its wait for the state
// would have run out. Each starts again in the new language.
func TestLanguageRestartEndsAnAppQuietAfterItsState(t *testing.T) {
	if !alone(t) {
		return
	}
	t.Setenv("PHONE_LANG", "")
	r := newHostileRig(t, map[string]string{savesID: "", silentSaveID: ""})
	settingsWritten(t, r.c)
	lang := ""
	for _, id := range []string{savesID, silentSaveID} {
		a := r.launch(id)
		if lang == "" {
			lang = procLang(t, a.proc)
		}
		lang = otherLanguage(lang)
		pid := a.proc.Pid
		t0 := time.Now()
		setLanguage(t, r.c, lang)
		if !r.until((r.c.holdMax()+r.c.saveWait())/2, func() bool { return a.ending || !a.running || a.proc.Pid != pid }) {
			t.Fatalf("%s: still running %s after the change (asked %v, state %s); log:\n%s",
				id, time.Since(t0).Round(time.Millisecond), a.relaunch, a.saved, r.shellLog())
		}
		if !r.until(fakeAppHello, func() bool { return a.running && a.ready && a.proc.Pid != pid }) {
			t.Fatalf("%s: not started again (running %v, asked %v, ending %v); log:\n%s", id, a.running, a.relaunch, a.ending, r.shellLog())
		}
		if got := procLang(t, a.proc); got != lang || r.c.fg != a {
			t.Fatalf("%s: started again with PHONE_LANG %q (want %s), in front %v", id, got, lang, r.c.fg == a)
		}
	}
}
