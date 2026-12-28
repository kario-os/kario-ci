package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/appreview/devrun"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// The store's runtime review (package appreview, 33-app-guidelines.md
// §2.1) has the headless Shell install a submitted app and drive it with a
// keyboard robot: the step review <package> <store.pub> <out.json>
// [seconds] [seed] installs it, its store's root trusted, drives it from
// the seed for the seconds (scaled), writes what it saw (devrun.Run) and
// uninstalls it.

const (
	reviewSeconds = 20
	// reviewExits: after this many ends of the app's process the drive
	// ends.
	reviewExits = 12
	// reviewGap: in front this long without a page of its own is kept.
	reviewGap = 3 * time.Second
	// reviewGrace: an exit this soon after the start is a crash at launch.
	reviewGrace = 3 * time.Second
	// reviewByItself: an action unanswered this long (no request out)
	// no longer explains a new page: that came by itself.
	reviewByItself = 2 * time.Second
	// reviewSettle: a page this soon after the process's first is part of
	// its start.
	reviewSettle = time.Second
	reviewPause  = 120 * time.Millisecond
	// What a run keeps of each list, enough for a reviewer.
	reviewScreens = 40
	reviewEvents  = 50
	reviewUntried = 20
	reviewKeys    = 8
)

func (r *Runner) reviewStep(arg string) error {
	f := strings.Fields(arg)
	if len(f) < 3 || len(f) > 5 {
		return errors.New("usage: review <package> <store.pub> <out.json> [seconds] [seed]")
	}
	secs, seed := reviewSeconds, uint64(1)
	var err error
	if len(f) > 3 {
		if secs, err = strconv.Atoi(f[3]); err != nil || secs <= 0 {
			return fmt.Errorf("review: seconds %q", f[3])
		}
	}
	if len(f) > 4 {
		if seed, err = strconv.ParseUint(f[4], 10, 64); err != nil {
			return fmt.Errorf("review: seed %q", f[4])
		}
	}
	run := devrun.Run{Keypad: r.C.cfg.Keypad, Screen: fmt.Sprintf("%dx%d", r.C.cfg.W, r.C.cfg.H), Seed: seed, FirstPage: -1}
	a, err := r.reviewInstall(f[0], f[1])
	if err != nil {
		run.Install = err.Error()
	} else {
		run.App, run.Version = a.M.ID, a.M.Version
		b := newReviewBot(r, a, &run, seed, time.Duration(secs*max(1, r.Scale))*time.Second)
		b.drive()
		finished := false
		r.C.removeApp(a, func(bool) { finished = true })
		r.pkgDone(&finished)
	}
	out, err := json.MarshalIndent(run, "", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintf(r.Out, "review: %s: %d keys in %d ms, %d launches, %d exits, %d screens\n",
		firstNonEmpty(run.App, run.Install), run.Keys, run.MS, run.Launches, len(run.Exits), len(run.Screens))
	return statefile.Write(f[2], append(out, '\n'), 0o600)
}

// reviewInstall installs the package at path as the developer link does,
// the store whose root is at root (its name the file's) trusted as one
// provisioned at the factory.
func (r *Runner) reviewInstall(path, root string) (*App, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pub, err := os.ReadFile(root)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(r.C.cfg.StateDir, "factory", "stores")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if err := statefile.Write(filepath.Join(dir, filepath.Base(root)), pub, 0o644); err != nil {
		return nil, err
	}
	p, err := pkg.OpenFor(raw, r.C.storeRoots(), pkg.HostArch())
	if err != nil {
		return nil, err
	}
	finished := false
	r.C.devInstall(raw, func(_ string, e error) { err, finished = e, true })
	if !r.pkgDone(&finished) {
		return nil, errors.New("the install did not finish")
	}
	if err != nil {
		return nil, err
	}
	a := r.C.appByID(p.ID)
	if a == nil {
		return nil, fmt.Errorf("%s is not there after its install", p.ID)
	}
	return a, nil
}

// reviewBot drives one app and keeps what it sees.
type reviewBot struct {
	r   *Runner
	a   *App
	run *devrun.Run
	rnd *rand.Rand
	end time.Time
	// start: the drive's; firstLaunch the robot's first start of the app,
	// launchedAt the latest process's, broughtAt the robot's last launch.
	start, firstLaunch, launchedAt, broughtAt time.Time
	keys                                      []string
	// awaited: as of the last event or key, an action of the robot's
	// may still bring a page; acted: the robot sent the process an action.
	awaited, acted bool
	// pid is the app's process as last seen, ended its being ended by the
	// system; paged: that process has shown a page (first at pagedAt).
	pid          int
	ended, paged bool
	pagedAt      time.Time
	launching    bool
	front        bool
	blankSince   time.Time
	topSerial    uint64
	topID        string
	crashAt      time.Time
	overlays     map[overlay]bool
	notifs       map[*notif]bool
	undeclared   map[string]bool
	dialogs      map[string]bool
	screens      map[string]bool
	snapSerial   uint64
	// seen: the actions of the app's pages, by page, node and action,
	// with their labels; tried those the robot went for.
	seen  map[string]string
	tried map[string]bool
	// want: the menu entry the robot opened the menu for.
	want string
	// perm: the permissions the dialog on screen asks for, in the run.
	perm  map[*permOverlay][]int
	stuck int
	stop  bool
}

func newReviewBot(r *Runner, a *App, run *devrun.Run, seed uint64, d time.Duration) *reviewBot {
	b := &reviewBot{r: r, a: a, run: run, rnd: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)), end: time.Now().Add(d),
		overlays: map[overlay]bool{}, notifs: map[*notif]bool{}, undeclared: map[string]bool{}, dialogs: map[string]bool{},
		screens: map[string]bool{}, seen: map[string]string{}, tried: map[string]bool{}, perm: map[*permOverlay][]int{}}
	for _, rec := range r.C.Crashes() {
		if rec.App == a.M.ID && rec.Time.After(b.crashAt) {
			b.crashAt = rec.Time
		}
	}
	for _, x := range r.C.notifs {
		b.notifs[x] = true
	}
	for _, o := range r.C.overlays {
		b.overlays[o] = true
	}
	return b
}

func (b *reviewBot) scaled(d time.Duration) time.Duration {
	return d * time.Duration(max(1, b.r.Scale))
}

func (b *reviewBot) ms(t time.Time) int64 { return t.Sub(b.start).Milliseconds() }

func (b *reviewBot) drive() {
	c := b.r.C
	b.start = time.Now()
	c.broker.called = b.called
	defer func() { c.broker.called = nil }()
	for time.Now().Before(b.end) && !b.stop {
		b.observe()
		b.move()
		b.r.pumpEach(reviewPause, b.observe)
	}
	b.observe()
	now := time.Now()
	b.blankEnd(now)
	b.run.MS = b.ms(now)
	for k := range b.seen {
		if b.tried[k] {
			b.run.Actions.Tried++
		} else {
			b.run.Actions.Untried = append(b.run.Actions.Untried, b.seen[k])
		}
	}
	b.run.Actions.Seen = len(b.seen)
	slices.Sort(b.run.Actions.Untried)
	if len(b.run.Actions.Untried) > reviewUntried {
		b.run.Actions.Untried = b.run.Actions.Untried[:reviewUntried]
	}
	for _, l := range c.LatePages() {
		if l.App == b.a.M.ID {
			b.run.Late = append(b.run.Late, devrun.Late{Screen: l.Screen, Action: l.Action, Cap: l.Cap, WaitMS: l.Wait.Milliseconds(), N: l.N})
		}
	}
}

// observe looks at the app after each event: its process, its pages, the
// system's dialogs and its notifications.
func (b *reviewBot) observe() {
	c, a := b.r.C, b.a
	now := time.Now()
	pid := 0
	if a.running && a.proc != nil {
		pid = a.proc.Pid
	}
	if b.pid != 0 && pid != b.pid {
		b.exited(now)
	}
	if pid != 0 && pid != b.pid {
		b.launchedAt, b.paged, b.ended, b.acted = now, false, false, false
	}
	b.pid = pid
	if pid != 0 && (a.killed || a.ending) {
		b.ended = true
	}
	if pid != 0 && a.ready && !a.stale && a.top() != nil && !b.paged {
		b.paged, b.pagedAt = true, now
		if b.run.FirstPage < 0 && !b.firstLaunch.IsZero() {
			b.run.FirstPage = now.Sub(b.firstLaunch).Milliseconds()
		}
	}
	front := c.fg == a
	blank := front && (pid == 0 || !a.ready || a.stale || a.top() == nil)
	if blank && b.blankSince.IsZero() {
		b.blankSince = now
	} else if !blank {
		b.blankEnd(now)
	}
	for _, o := range c.overlays {
		if !b.overlays[o] {
			b.overlays[o] = true
			b.overlay(o, now)
		}
	}
	for _, x := range c.notifs {
		if x.app == a && !b.notifs[x] {
			b.notifs[x] = true
			if len(b.run.Notifications) < reviewEvents {
				b.run.Notifications = append(b.run.Notifications, devrun.Notification{At: b.ms(now), ID: x.n.ID, Kind: x.n.Kind,
					Title: x.n.Title, Body: x.n.Body, InFront: front})
			}
		}
	}
	if front && !b.front && !b.launching {
		b.interrupt(now, devrun.ToFront, "")
	}
	if front {
		b.launching = false
	}
	b.front = front
	if v := a.top(); front && pid != 0 && v != nil && v.serial != b.topSerial {
		if b.topSerial != 0 && v.serial > b.topSerial && v.S.ID != b.topID && !b.awaited && b.paged &&
			now.Sub(b.pagedAt) > b.scaled(reviewSettle) && now.Sub(b.broughtAt) > b.scaled(reviewSettle) {
			b.interrupt(now, devrun.PageByItself, firstNonEmpty(v.S.Title, v.S.ID))
		}
		b.topSerial, b.topID = v.serial, v.S.ID
	}
	b.awaited = b.awaiting()
}

// awaiting: the app's last action is not answered by its screen and may
// still be (a request out or just answered, or sent a moment ago).
func (b *reviewBot) awaiting() bool {
	w := &b.a.late
	return w.on && (w.waiting() || time.Since(w.at) < b.scaled(reviewByItself))
}

func (b *reviewBot) blankEnd(now time.Time) {
	if b.blankSince.IsZero() {
		return
	}
	if d := now.Sub(b.blankSince); d > b.scaled(reviewGap) && len(b.run.NoPage) < reviewEvents {
		b.run.NoPage = append(b.run.NoPage, devrun.Gap{At: b.ms(b.blankSince), MS: d.Milliseconds(), Why: devrun.GapNoPage, Screen: b.topID})
	}
	b.blankSince = time.Time{}
}

func (b *reviewBot) interrupt(now time.Time, kind, text string) {
	if len(b.run.Interruptions) < reviewEvents {
		b.run.Interruptions = append(b.run.Interruptions, devrun.Event{At: b.ms(now), Kind: kind, Text: text})
	}
}

func (b *reviewBot) exited(now time.Time) {
	a := b.a
	e := devrun.Exit{At: b.ms(now), Screen: b.topID, Keys: slices.Clone(b.keys),
		AtLaunch: !b.paged || !b.acted && now.Sub(b.launchedAt) < b.scaled(reviewGrace)}
	for _, rec := range b.r.C.Crashes() {
		if rec.App == a.M.ID && rec.Time.After(b.crashAt) {
			b.crashAt = rec.Time
			e.Crash, e.Reason, e.Log = true, rec.Reason, rec.Log[max(0, len(rec.Log)-8):]
		}
	}
	if !e.Crash && b.ended {
		e.System, e.Reason = true, "ended by the system"
	}
	if len(b.run.Exits) < reviewEvents {
		b.run.Exits = append(b.run.Exits, e)
	}
	b.topSerial, b.topID = 0, ""
}

func (b *reviewBot) overlay(o overlay, now time.Time) {
	a := b.a
	switch o := o.(type) {
	case *permOverlay:
		if o.app != a {
			return
		}
		for _, p := range o.perms {
			why := a.M.Purposes[p]
			if o.origin != "" {
				why = o.purposes[p]
			}
			b.perm[o] = append(b.perm[o], len(b.run.Permissions))
			b.run.Permissions = append(b.run.Permissions, devrun.Permission{At: b.ms(now), Perm: p, Declared: a.M.Has(p), Purpose: why, Dialog: true})
		}
	case *anrOverlay:
		if o.app == a && len(b.run.NoPage) < reviewEvents {
			b.run.NoPage = append(b.run.NoPage, devrun.Gap{At: b.ms(now), Why: devrun.GapNotRespond, Screen: b.topID})
		}
	case *incomingOverlay:
		if o.app == a {
			b.interrupt(now, devrun.CallScreen, o.n.Title)
		}
	case *alarmOverlay:
		if o.entry.App == a.M.ID {
			b.interrupt(now, devrun.Alarm, o.entry.Label)
		}
	case *menuOverlay:
	case *confirmOverlay:
		b.dialog(now, "confirm", o.text)
	default:
		b.dialog(now, strings.TrimPrefix(fmt.Sprintf("%T", o), "*shell."), "")
	}
}

func (b *reviewBot) dialog(now time.Time, kind, text string) {
	if b.r.C.fg != b.a || b.dialogs[kind+text] || len(b.run.Dialogs) >= reviewEvents {
		return
	}
	b.dialogs[kind+text] = true
	b.run.Dialogs = append(b.run.Dialogs, devrun.Event{At: b.ms(now), Kind: kind, Text: text})
}

// called is the broker's hook: each capability the app calls.
func (b *reviewBot) called(a *App, capName string, need []string) {
	if a != b.a {
		return
	}
	if b.run.Caps == nil {
		b.run.Caps = map[string]int{}
	}
	b.run.Caps[capName]++
	for _, p := range need {
		if !a.M.Has(p) && !b.undeclared[p] {
			b.undeclared[p] = true
			b.run.Permissions = append(b.run.Permissions, devrun.Permission{At: b.ms(time.Now()), Perm: p, Cap: capName})
		}
	}
}

func (b *reviewBot) press(k Key) {
	gen := b.a.late.gen
	b.r.press(k)
	if b.a.late.gen != gen {
		b.acted = true
	}
	name := k.Name
	if k.Name == KeyRunes {
		name = string(k.Runes)
	}
	if b.keys = append(b.keys, name); len(b.keys) > reviewKeys {
		b.keys = b.keys[1:]
	}
	b.run.Keys++
	b.awaited = b.awaited || b.awaiting()
}

// move is the robot's next step: answer the dialog on top, bring the app
// back, try an action of the page not tried yet, or a key at random.
func (b *reviewBot) move() {
	c, a := b.r.C, b.a
	if o := c.topOverlay(); o != nil {
		b.answer(o)
		return
	}
	b.want, b.stuck = "", 0
	if c.fg != a {
		b.launch()
		return
	}
	v := a.top()
	if v == nil || !a.ready || a.stale {
		return
	}
	b.snap(v)
	todo := b.actions(v)
	if len(todo) > 0 && b.rnd.IntN(10) < 7 {
		b.try(v, todo[b.rnd.IntN(len(todo))])
		return
	}
	b.random(v)
}

func (b *reviewBot) launch() {
	c, a := b.r.C, b.a
	if len(b.run.Exits) >= reviewExits || c.crashLooping(a) {
		b.stop = true
		return
	}
	now := time.Now()
	if b.run.Launches == 0 {
		b.firstLaunch = now
	}
	b.run.Launches++
	b.launching, b.broughtAt = true, now
	c.Launch(a, "")
}

func (b *reviewBot) answer(o overlay) {
	if b.stuck++; b.stuck > 10 {
		b.r.C.popOverlay(o)
		b.stuck = 0
		return
	}
	switch o := o.(type) {
	case *permOverlay:
		yes := o.app == b.a && b.rnd.IntN(10) < 7
		answer := "deny"
		if yes && o.yes {
			answer = "allow"
		}
		for _, i := range b.perm[o] {
			b.run.Permissions[i].Answer = answer
		}
		delete(b.perm, o)
		if yes {
			b.press(Named(KeyEnter))
		} else {
			b.press(Named(KeyEsc))
		}
	case *menuOverlay:
		b.menu(o)
	case *anrOverlay, *incomingOverlay, *alarmOverlay:
		b.press(Named(KeyEsc))
	default:
		if b.rnd.IntN(10) < 3 {
			b.press(Named(KeyEnter))
		} else {
			b.press(Named(KeyEsc))
		}
	}
}

// system are the menu's groups that leave the app.
func reviewSystemGroup(g string) bool {
	return g == tr.T("System") || g == tr.T("Apps") || g == tr.T("Commands") || g == tr.T("Go to")
}

func (b *reviewBot) menu(o *menuOverlay) {
	vis := o.visible()
	pick := -1
	if b.want != "" {
		for i, e := range vis {
			if !reviewSystemGroup(e.group) && strings.TrimPrefix(e.label, "✓ ") == b.want {
				pick = i
				break
			}
		}
		b.want = ""
	} else {
		var app []int
		for i, e := range vis {
			if !reviewSystemGroup(e.group) {
				app = append(app, i)
			}
		}
		if len(app) > 0 {
			pick = app[b.rnd.IntN(len(app))]
		}
	}
	if pick < 0 {
		b.press(Named(KeyEsc))
		return
	}
	b.press(Named(KeyFirst))
	for range pick {
		b.press(Named(KeyDown))
	}
	b.press(Named(KeyEnter))
}

// reviewTarget is an action of a page: the soft key, a page action (node
// empty) or a node's.
type reviewTarget struct {
	key, node string
	act       ui.Action
	right     bool
}

// actions notes the page's actions as seen and gives those not tried.
func (b *reviewBot) actions(v *View) []reviewTarget {
	var all []reviewTarget
	if act := pageAction(v, v.S.Right); act != nil {
		all = append(all, reviewTarget{key: v.S.ID + "/right/" + act.ID, act: *act, right: true})
	}
	for _, act := range v.S.Actions {
		if !act.Hidden {
			all = append(all, reviewTarget{key: v.S.ID + "//" + act.ID, act: act})
		}
	}
	for _, i := range v.focusables() {
		n := &v.S.Body[i]
		for _, act := range n.Actions {
			if !act.Hidden && n.ID != "" {
				all = append(all, reviewTarget{key: v.S.ID + "/" + n.ID + "/" + act.ID, node: n.ID, act: act})
			}
		}
	}
	var todo []reviewTarget
	for _, t := range all {
		if _, ok := b.seen[t.key]; !ok {
			b.seen[t.key] = firstNonEmpty(v.S.Title, v.S.ID) + ": " + firstNonEmpty(t.act.Label, t.act.ID)
		}
		if !b.tried[t.key] {
			todo = append(todo, t)
		}
	}
	return todo
}

func (b *reviewBot) try(v *View, t reviewTarget) {
	b.tried[t.key] = true
	switch {
	case t.right:
		b.press(Named(KeyF2))
	case t.node == "":
		b.want = t.act.Label
		b.press(Named(KeyTab))
	case b.focus(v, t.node):
		if t.act.Primary {
			b.press(Named(KeyEnter))
		} else {
			b.want = t.act.Label
			b.press(Named(KeyTab))
		}
	}
}

// focus moves the focus to the node with the arrows; false when the page
// changed or the node cannot be reached.
func (b *reviewBot) focus(v *View, id string) bool {
	for n := 0; n < 2*len(v.S.Body)+2 && v.focus != id; n++ {
		k := KeyDown
		if v.indexOf(id) < v.focusIdx {
			k = KeyUp
		}
		b.press(Named(k))
		b.r.pumpEach(30*time.Millisecond, b.observe)
		if b.a.top() != v || b.r.C.topOverlay() != nil {
			return false
		}
	}
	return v.focus == id
}

var reviewWeights = []struct {
	key string
	n   int
}{
	{KeyDown, 22}, {KeyUp, 10}, {KeyEnter, 18}, {KeyTab, 8}, {KeyF2, 6}, {KeyLeft, 6}, {KeyRight, 6},
	{KeyRunes, 12}, {KeyBackspace, 6}, {KeyEsc, 4}, {KeyFirst, 1}, {KeyLast, 1},
}

func (b *reviewBot) random(v *View) {
	if n := v.focused(); n != nil && n.Kind == ui.KindInput && b.rnd.IntN(3) > 0 {
		for range 1 + b.rnd.IntN(6) {
			b.press(Runes(b.char()))
		}
		if b.rnd.IntN(2) == 0 {
			b.press(Named(KeyEnter))
		}
		return
	}
	total := 0
	for _, w := range reviewWeights {
		total += w.n
	}
	n := b.rnd.IntN(total)
	for _, w := range reviewWeights {
		if n -= w.n; n < 0 {
			if w.key == KeyRunes {
				b.press(Runes(b.char()))
			} else {
				b.press(Named(w.key))
			}
			return
		}
	}
}

// char is a key the device's keypad has.
func (b *reviewBot) char() string {
	keys := "abcdefghijklmnopqrstuvwxyz0123456789 "
	if b.r.C.cfg.Keypad == "t9" {
		keys = "0123456789*#"
	}
	return string(keys[b.rnd.IntN(len(keys))])
}

// snap keeps the first look of each of the app's pages, once it is on top
// a second move in a row (the Shell's start of the app has drawn it).
func (b *reviewBot) snap(v *View) {
	key := v.S.ID + "\x00" + v.S.Title
	if b.screens[key] || len(b.run.Screens) >= reviewScreens {
		return
	}
	if b.snapSerial != v.serial {
		b.snapSerial = v.serial
		return
	}
	b.screens[key] = true
	s := devrun.Screen{At: b.ms(time.Now()), ID: v.S.ID, Text: b.r.C.Render().Plain()}
	if b.r.GUI != nil {
		name := fmt.Sprintf("review-%02d", len(b.run.Screens))
		if b.r.GUI.Snap(name) == nil {
			s.PNG = name + ".png"
		}
	}
	b.run.Screens = append(b.run.Screens, s)
}
