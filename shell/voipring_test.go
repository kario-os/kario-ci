package shell

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/ui"
)

// ringScreen is a's incoming-call screen for its call id, nil if none is up.
func ringScreen(c *Core, a *App, id string) *incomingOverlay {
	for _, o := range c.overlays {
		if in, ok := o.(*incomingOverlay); ok && in.app == a && in.n.ID == id {
			return in
		}
	}
	return nil
}

// missedNotice is the system's notice of a's call from caller that was
// missed, nil if there is none.
func missedNotice(c *Core, a *App, caller string) *notif {
	want := tr.T("Missed call: %s (%s)", caller, a.M.Name)
	for _, n := range c.notifs {
		if n.app == c.sys && n.n.Title == want {
			return n
		}
	}
	return nil
}

func notifTitles(c *Core) []string {
	var out []string
	for _, n := range c.notifs {
		out = append(out, n.app.M.Name+" · "+n.n.Title)
	}
	return out
}

// ringsRig is a Shell with the fake VoIP app test.rings started in the
// background and its first call ringing.
func ringsRig(t *testing.T) (*hostileRig, *App) {
	t.Helper()
	r := newHostileRig(t, map[string]string{ringsID: `,"permissions":["voip"]`})
	a := r.app(ringsID)
	if err := r.c.spawn(a); err != nil {
		t.Fatal(err)
	}
	if !r.until(fakeAppHello, func() bool { return ringScreen(r.c, a, "ring:1") != nil }) {
		t.Fatalf("no incoming-call screen (running %v)", a.running)
	}
	return r, a
}

// A VoIP app whose call rings on the incoming-call screen is not frozen,
// however long ago the push's wake ended (Android keeps an app whose
// self-managed call rings in the foreground class). Declined, it is told
// and runs pushWakeBudget to tell its server, then it is frozen again. A
// call reported as the freezer took it (read off its socket before, handled
// after) wakes it.
func TestRingingAppNotFrozen(t *testing.T) {
	if !alone(t) {
		return
	}
	const after = 200 * time.Millisecond
	r, a := ringsRig(t)
	r.c.SetFreezeAfter(after)
	r.c.wake(a, 10*time.Millisecond, "push p1")
	r.pump(4*after + 2*onTick)
	if a.frozen || r.c.ProcState(ringsID) != "running" {
		t.Fatalf("frozen while its call rings (%s); log:\n%s", r.c.ProcState(ringsID), r.shellLog())
	}
	r.pump(overlayArmDelay)
	r.c.Key(Named(KeyEsc))
	if ringScreen(r.c, a, "ring:1") != nil {
		t.Fatal("declined, the call is still on the screen")
	}
	r.pump(pushWakeBudget / 2)
	if a.frozen {
		t.Fatalf("frozen at once after the decline, before it could tell its server; log:\n%s", r.shellLog())
	}
	if !r.until(pushWakeBudget+2*time.Second, func() bool { return a.frozen }) {
		t.Fatalf("not frozen again %v after its call was declined; log:\n%s", pushWakeBudget+2*time.Second, r.shellLog())
	}
	r.c.notify(a, ui.Notification{ID: "ring:2", Kind: "call", Title: "Li Si"})
	if ringScreen(r.c, a, "ring:2") == nil || a.frozen || r.c.ProcState(ringsID) != "running" {
		t.Fatalf("a call reported as it was frozen: on the screen %v, frozen %v (%s)",
			ringScreen(r.c, a, "ring:2") != nil, a.frozen, r.c.ProcState(ringsID))
	}
}

// A call left to ring voipRingMax is missed: its screen and its ring go,
// and the system leaves a notice naming the caller as the app's call did,
// and the app; opened, the notice opens the app.
func TestRingingCallMissedWhenItRingsOut(t *testing.T) {
	if !alone(t) {
		return
	}
	r, a := ringsRig(t)
	in := ringScreen(r.c, a, "ring:1")
	in.at = in.at.Add(-voipRingMax)
	if !r.until(2*time.Second, func() bool { return ringScreen(r.c, a, "ring:1") == nil }) {
		t.Fatalf("still on the screen %v after the call began to ring", voipRingMax)
	}
	if r.c.sysWant["voip-ring:"+ringsID] {
		t.Error("rung out, its ring sounds on")
	}
	n := missedNotice(r.c, a, "Zhang San")
	if n == nil {
		t.Fatalf("no missed-call notice; notifications: %q", notifTitles(r.c))
	}
	r.c.openSystem("sys.notifs")
	i := slices.Index(r.c.notifs, n)
	r.c.systemAction(r.c.sys.top(), &ui.Node{ID: fmt.Sprintf("n:%d", i)}, ui.Action{ID: ui.ActionOpen})
	if r.c.fg != a || missedNotice(r.c, a, "Zhang San") != nil {
		t.Fatalf("opened, the notice did not open the app (in front: %v) or stayed", r.c.fg == a)
	}
}

// A call whose app's process ends while it rings is missed too (the screen
// and the ring end with the process, TestPlaceholderNotKeptByACallWhoseAppEnded);
// a call the user declined is not, as the dialer's declined calls are not.
func TestRingingCallMissedWithItsApp(t *testing.T) {
	if !alone(t) {
		return
	}
	r, a := ringsRig(t)
	r.pump(overlayArmDelay)
	r.c.Key(Named(KeyEsc))
	r.pump(200 * time.Millisecond)
	if n := missedNotice(r.c, a, "Zhang San"); n != nil {
		t.Fatalf("a declined call left a missed-call notice: %q", n.n.Title)
	}
	r.c.notify(a, ui.Notification{ID: "ring:2", Kind: "call", Title: "Li Si"})
	if ringScreen(r.c, a, "ring:2") == nil {
		t.Fatal("no incoming-call screen for the second call")
	}
	if err := r.c.KillApp(ringsID); err != nil {
		t.Fatal(err)
	}
	if !r.until(fakeAppHello, func() bool { return !a.running }) {
		t.Fatal("the app did not end")
	}
	if missedNotice(r.c, a, "Li Si") == nil {
		t.Fatalf("its process ended as its call rang, and no missed-call notice; notifications: %q", notifTitles(r.c))
	}
}

// topCall is the incoming-call screen on top, past its first moment
// (overlayArmDelay): a key the person presses now answers it.
func topCall(t *testing.T, c *Core) *incomingOverlay {
	t.Helper()
	n := len(c.overlays)
	if n == 0 {
		t.Fatal("no incoming-call screen")
	}
	in, ok := c.overlays[n-1].(*incomingOverlay)
	if !ok {
		t.Fatalf("on top: %T", c.overlays[n-1])
	}
	c.overlayShown[in] = time.Now().Add(-overlayArmDelay)
	return in
}

// Declining one of two calls of an app that ring at once leaves its ring
// to the other, still on its screen; the ring stops once that one is
// declined too, or rings out. Another app's call still ringing does not
// keep it.
func TestRingingGoesOnWhenItsOtherCallIsDeclined(t *testing.T) {
	c, _ := callsCore(t)
	a, b := c.appByID("com.test.a"), c.appByID("com.test.b")
	ring := "voip-ring:" + a.M.ID
	c.notify(b, ui.Notification{ID: "ring:1", Kind: "call", Title: "Wang Wu"})
	c.notify(a, ui.Notification{ID: "ring:1", Kind: "call", Title: "Zhang San"})
	c.notify(a, ui.Notification{ID: "ring:2", Kind: "call", Title: "Li Si"})
	if in := topCall(t, c); in.app != a || in.n.ID != "ring:2" {
		t.Fatalf("on top: %s's %s", in.app.M.ID, in.n.ID)
	}
	c.Key(Named(KeyEsc))
	if ringScreen(c, a, "ring:2") != nil || ringScreen(c, a, "ring:1") == nil {
		t.Fatalf("Esc on ring:2: its screen up %v, ring:1's %v", ringScreen(c, a, "ring:2") != nil, ringScreen(c, a, "ring:1") != nil)
	}
	if !c.sysWant[ring] {
		t.Fatal("ring:2 declined, the ring stopped with ring:1 still on the screen")
	}
	topCall(t, c)
	c.Key(Named(KeyEsc))
	if ringScreen(c, a, "ring:1") != nil || c.sysWant[ring] {
		t.Fatalf("ring:1 declined too: its screen up %v, the ring %v", ringScreen(c, a, "ring:1") != nil, c.sysWant[ring])
	}
	if ringScreen(c, b, "ring:1") == nil || !c.sysWant["voip-ring:com.test.b"] {
		t.Fatalf("A's calls declined: B's screen up %v, its ring %v", ringScreen(c, b, "ring:1") != nil, c.sysWant["voip-ring:com.test.b"])
	}

	c.notify(a, ui.Notification{ID: "ring:3", Kind: "call", Title: "Zhang San"})
	c.notify(a, ui.Notification{ID: "ring:4", Kind: "call", Title: "Li Si"})
	topCall(t, c)
	c.Key(Named(KeyEsc))
	if ringScreen(c, a, "ring:3") == nil || !c.sysWant[ring] {
		t.Fatalf("ring:4 declined: ring:3's screen up %v, the ring %v", ringScreen(c, a, "ring:3") != nil, c.sysWant[ring])
	}
	ringScreen(c, a, "ring:3").at = time.Now().Add(-voipRingMax)
	c.ringOut()
	if ringScreen(c, a, "ring:3") != nil || c.sysWant[ring] || missedNotice(c, a, "Zhang San") == nil {
		t.Errorf("ring:3 rung out: its screen up %v, the ring %v, notifications %q", ringScreen(c, a, "ring:3") != nil, c.sysWant[ring], notifTitles(c))
	}
}

// Answering one of two calls of an app that ring at once brings the app to
// the front and leaves the other ringing on its screen, as the dialer's
// waiting call rings during a call; the ring stops once that one is
// declined.
func TestRingingGoesOnWhenItsOtherCallIsAnswered(t *testing.T) {
	c, _ := callsCore(t)
	a := c.appByID("com.test.a")
	ring := "voip-ring:" + a.M.ID
	c.notify(a, ui.Notification{ID: "ring:1", Kind: "call", Title: "Zhang San"})
	c.notify(a, ui.Notification{ID: "ring:2", Kind: "call", Title: "Li Si"})
	topCall(t, c)
	c.Key(Named(KeyEnter))
	if c.fg != a || ringScreen(c, a, "ring:2") != nil {
		t.Fatalf("Enter on ring:2: the app in front %v, its screen up %v", c.fg == a, ringScreen(c, a, "ring:2") != nil)
	}
	if ringScreen(c, a, "ring:1") == nil || !c.sysWant[ring] {
		t.Fatalf("ring:2 answered: ring:1's screen up %v, the ring %v", ringScreen(c, a, "ring:1") != nil, c.sysWant[ring])
	}
	topCall(t, c)
	c.Key(Named(KeyEsc))
	if ringScreen(c, a, "ring:1") != nil || c.sysWant[ring] || c.fg != a {
		t.Fatalf("ring:1 declined: its screen up %v, the ring %v, the app in front %v", ringScreen(c, a, "ring:1") != nil, c.sysWant[ring], c.fg == a)
	}
}

// ringsUp has a's calls ring, the last on top, each up past its first
// moment (overlayArmDelay).
func ringsUp(c *Core, a *App, ids ...string) {
	for _, id := range ids {
		c.notify(a, ui.Notification{ID: id, Kind: "call", Title: "Caller " + id})
	}
	for _, o := range c.overlays {
		c.overlayShown[o] = time.Now().Add(-overlayArmDelay)
	}
}

// Of two calls of an app ringing at once, the one under the top screen
// takes no answer in its first overlayArmDelay once uncovered, as a screen
// just come up: a quick second Enter after answering the top call does not
// answer it, an Enter that late does. Esc declines an uncovered call at
// once, as it does any ringing call, but not one pressed before it was
// uncovered. A call that goes from under the top screen leaves the top
// one answering at once.
func TestRingingCallUncoveredArmsAgain(t *testing.T) {
	c, _ := callsCore(t)
	a := c.appByID("com.test.a")
	ring := "voip-ring:" + a.M.ID
	ringsUp(c, a, "ring:1", "ring:2")
	c.Key(Named(KeyEnter))
	if c.fg != a || ringScreen(c, a, "ring:2") != nil {
		t.Fatalf("Enter on ring:2: the app in front %v, its screen up %v", c.fg == a, ringScreen(c, a, "ring:2") != nil)
	}
	c.Key(Named(KeyEnter))
	if ringScreen(c, a, "ring:1") == nil {
		t.Fatal("a second Enter at once after ring:2 was answered answered ring:1 too")
	}
	time.Sleep(overlayArmDelay)
	c.Key(Named(KeyEnter))
	if ringScreen(c, a, "ring:1") != nil || c.sysWant[ring] {
		t.Fatalf("Enter %s after ring:1 was uncovered: its screen up %v, the ring %v", overlayArmDelay, ringScreen(c, a, "ring:1") != nil, c.sysWant[ring])
	}

	ringsUp(c, a, "ring:3", "ring:4")
	before := time.Now()
	c.Key(Named(KeyEsc))
	if ringScreen(c, a, "ring:4") != nil || ringScreen(c, a, "ring:3") == nil {
		t.Fatalf("Esc on ring:4: its screen up %v, ring:3's %v", ringScreen(c, a, "ring:4") != nil, ringScreen(c, a, "ring:3") != nil)
	}
	c.Key(Key{Name: KeyEsc, At: before})
	if ringScreen(c, a, "ring:3") == nil {
		t.Fatal("an Esc pressed before ring:3 was uncovered declined it")
	}
	c.Key(Named(KeyEsc))
	if ringScreen(c, a, "ring:3") != nil || c.sysWant[ring] {
		t.Fatalf("Esc at once on the uncovered ring:3: its screen up %v, the ring %v", ringScreen(c, a, "ring:3") != nil, c.sysWant[ring])
	}

	ringsUp(c, a, "ring:5", "ring:6")
	c.withdrawCall(a, "ring:5")
	c.Key(Named(KeyEnter))
	if ringScreen(c, a, "ring:6") != nil {
		t.Fatal("ring:5 withdrawn from under it, ring:6 took no Enter")
	}
}

// The app in front whose call rings on the incoming-call screen is not
// reported as not responding: the user is at the system's screen, and the
// dialog would go up over the call (Enter there closes the app, and the
// call with it). The clock starts again once the screen is gone.
func TestANRNotWhileItsCallRings(t *testing.T) {
	if !alone(t) {
		return
	}
	c, a, rd, app := anrRig(t)
	ring := &incomingOverlay{app: a, n: ui.Notification{ID: "ring:1", Kind: "call", Title: "Zhang San"}, at: time.Now()}
	_ = c.onLoop(func() error {
		c.pushOverlay(ring)
		c.probe(a)
		return nil
	})
	nextPing(t, rd, app)
	time.Sleep(3 * time.Second)
	var shown bool
	_ = c.onLoop(func() error { shown = anrShown(c); return nil })
	if shown {
		t.Fatal("reported as not responding while its call rings")
	}
	_ = c.onLoop(func() error { c.popOverlay(ring); return nil })
	until(t, c, "ANR dialog for the app still silent once its call screen went", func() bool { return anrShown(c) })
}

// An app whose call rings is not named for its background CPU, as one in a
// call is not; once the screen is gone it is.
func TestBackgroundCPUNotWhileItsCallRings(t *testing.T) {
	c := textCore(t)
	a := c.appByID("com.test.a")
	a.running = true
	now := c.now()
	s := &appCPU{samples: []cpuSample{{at: now, bg: bgCPUWindow / 2}}}
	named := func() bool {
		return slices.ContainsFunc(c.notifs, func(n *notif) bool { return n.app == c.sys && n.n.ID == "bgcpu:"+a.M.ID })
	}
	ring := &incomingOverlay{app: a, n: ui.Notification{ID: "ring:1", Kind: "call", Title: "Zhang San"}, at: time.Now()}
	c.overlays = append(c.overlays, ring)
	c.checkBackgroundCPU(a, s, now)
	if named() {
		t.Fatal("named for its background CPU while its call rings")
	}
	c.overlays = slices.DeleteFunc(c.overlays, func(o overlay) bool { return o == overlay(ring) })
	c.checkBackgroundCPU(a, s, now)
	if !named() {
		t.Fatal("not named for its background CPU once its call screen went")
	}
}

// An app whose call rings has the place of an app working in the
// background: the kernel's OOM killer takes it after the background apps,
// and the low-memory killer ends neither it nor its pages. Once the screen
// is gone it is a background app again.
func TestRingingAppAfterTheBackgroundApps(t *testing.T) {
	got := recordOOMScores(t)
	appMem, webMem := appMemoryOf, webMemoryOf
	appMemoryOf = func(*Core, *App) int64 { return 0 }
	webMemoryOf = func(*Core, *webProc) int64 { return 0 }
	t.Cleanup(func() { appMemoryOf, webMemoryOf = appMem, webMem })
	a := &App{M: &Manifest{ID: ringsID}, running: true, proc: &os.Process{Pid: 101}}
	c := &Core{log: log.New(io.Discard, "", 0), cg: &cgroups{base: t.TempDir()}, webprocs: map[string]*webProc{}}
	c.apps = []*App{a}
	c.webprocs[ringsID] = &webProc{app: a, cmd: &exec.Cmd{Process: &os.Process{Pid: 201}}}
	c.overlays = []overlay{&incomingOverlay{app: a, n: ui.Notification{ID: "ring:1", Kind: "call", Title: "Zhang San"}, at: time.Now()}}
	c.setOOMScores()
	if got[101] != workingOOMScore || got[201] != workingOOMScore {
		t.Errorf("while its call rings: oom_score_adj %d, its pages' %d; want %d", got[101], got[201], workingOOMScore)
	}
	if v, p := c.lowMemVictim(false), c.lowMemWebVictim(); v != nil || p != nil {
		t.Errorf("while its call rings, the low-memory killer would end it (%v) or its pages (%v)", v != nil, p != nil)
	}
	c.overlays = nil
	c.setOOMScores()
	if want := bgOOMScore + 2*classOOMStep; got[101] != want {
		t.Errorf("its call screen gone: oom_score_adj %d, want %d", got[101], want)
	}
	if c.lowMemVictim(false) != a || c.lowMemWebVictim() == nil {
		t.Error("its call screen gone, the low-memory killer would not end it or its pages")
	}
}

// ringOf is a's call ringing on its incoming-call screen, not pushed.
func ringOf(a *App) *incomingOverlay {
	return &incomingOverlay{app: a, n: ui.Notification{ID: "ring:1", Kind: "call", Title: "Zhang San"}, at: time.Now()}
}

// The store's background update of an app whose call rings is left for the
// user (and the store's next run), as one of an app in a call is: installed
// now, it would end the app, and the call as a missed call. Once the
// screen is gone it is installed without asking.
func TestQuietUpdateWaitsForARingingCall(t *testing.T) {
	c := textCore(t)
	a := c.appByID("com.test.a")
	a.M.installed, a.M.dir = true, t.TempDir()
	rec, _ := json.Marshal(installRecord{Version: "1.0"})
	if err := os.WriteFile(filepath.Join(a.M.dir, installRecordFile), rec, 0o644); err != nil {
		t.Fatal(err)
	}
	p, m := &pkg.Package{ID: a.M.ID, Version: "1.1"}, &Manifest{ID: a.M.ID}
	c.overlays = append(c.overlays, ringOf(a))
	if err := c.quietUpdate(p, m); err == nil || err.Error() != ui.ErrNeedsUser {
		t.Fatalf("while its call rings: %v, want %q", err, ui.ErrNeedsUser)
	}
	c.overlays = nil
	if err := c.quietUpdate(p, m); err != nil {
		t.Fatalf("its call screen gone: %v", err)
	}
}

// An app whose call rings counts as in front for its mobile data, as one
// in a call does: with its background data off it can still take the
// call. Once the screen is gone the block is back.
func TestRingingAppKeepsItsBackgroundData(t *testing.T) {
	c, store, _ := netCore(t, "2026-12-15")
	setApp(t, c, ui.SettingAppBackgroundData, "com.phone.store", 0)
	if b := blocks(c); b["com.phone.store"] != ui.NetBlockedBackground {
		t.Fatalf("background data off: %v", b)
	}
	c.overlays = append(c.overlays, ringOf(store))
	if b := blocks(c); b["com.phone.store"] != "" {
		t.Fatalf("while its call rings: %v", b)
	}
	c.overlays = nil
	if b := blocks(c); b["com.phone.store"] != ui.NetBlockedBackground {
		t.Fatalf("its call screen gone: %v", b)
	}
}

// A language switch does not end an app whose call rings, as it does not
// one in a call: ended, the call would go as a missed call. Its call
// declined, the next switch ends it as any background app.
func TestLanguageSwitchSparesARingingApp(t *testing.T) {
	if !alone(t) {
		return
	}
	r, a := ringsRig(t)
	r.c.restartForLanguage()
	r.pump(500 * time.Millisecond)
	if a.ending || !a.running || ringScreen(r.c, a, "ring:1") == nil {
		t.Fatalf("switched as its call rang: ending %v, running %v, the call on the screen %v; log:\n%s",
			a.ending, a.running, ringScreen(r.c, a, "ring:1") != nil, r.shellLog())
	}
	r.pump(overlayArmDelay)
	r.c.Key(Named(KeyEsc))
	r.c.restartForLanguage()
	if !a.ending {
		t.Fatalf("its call declined, a switch does not end it; log:\n%s", r.shellLog())
	}
}

// The phone does not suspend while an app's call rings, its ring silenced
// (the lid shut, the power key) or not, as it does not while the SIM's
// call rings: suspended, the call could be neither answered nor rung out.
// The app is kept awake by its call, not as a background app in its grace
// (awakeApp), as one in a call is.
func TestPhoneAwakeWhileACallRings(t *testing.T) {
	c := snapCore(t)
	ring := ringOf(c.appByID("test.still"))
	c.pushOverlay(ring)
	screenOffAWhile(c)
	if _, why := c.nextSleep(); why != "call" {
		t.Fatalf("its ring silenced, the screen off a minute: awake for %q, want call", why)
	}
	c.popOverlay(ring)
	if _, why := c.nextSleep(); why == "call" {
		t.Fatal("its call screen gone, still awake for the call")
	}

	a := &App{M: &Manifest{ID: ringsID}, running: true, proc: &os.Process{}, bgSince: time.Now()}
	bare := &Core{cfg: Config{FreezeAfter: time.Minute}, apps: []*App{a}, overlays: []overlay{ringOf(a)}}
	if got := bare.awakeApp(); got != nil {
		t.Fatalf("while its call rings, %s is awake as a background app in its grace", got.M.ID)
	}
	bare.overlays = nil
	if bare.awakeApp() != a {
		t.Fatal("its call screen gone, in its grace it does not keep the phone awake")
	}
}
