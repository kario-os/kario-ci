package shell

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/jsrt"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// The event loop takes the keys and draws the screen, so a sync made on
// it (statefile's fsyncs of a file and of its directory) holds both until
// the flash has the data: tens of milliseconds on a quiet phone, a second
// and more beside a writer (docs/40 §6). It may wait for a change the user
// asked for and is told is made, which a power cut a moment later must not
// undo, and for what a new phone does once in its life. A periodic or
// background write never may: it goes off the loop, in its order
// (reportWriter).
//
// loopMayWait is every sync the loop may make, by the Shell's function
// that writes and the one that asked it to ("writer < caller"), and why it
// may keep the keys and the screen waiting for the flash.
var loopMayWait = map[string]string{
	"saveSettingsNow < keepSettings": "the user changed a setting in Settings, which shows the new value " +
		"once the request returns, or the write's error (the disk full); a power cut a moment later must not bring the old one back",
	"(*broker).save < (*broker).dispatch": "the user granted or took back a permission in Settings › App permissions; " +
		"a grant taken back must not come back with a power cut",
	"(*alarmStore).save < (*alarmStore).set": "the user set an alarm in Clock, which says when it rings " +
		"once the request returns; an alarm lost to a power cut does not ring",
	"(*alarmStore).save < (*alarmOverlay).snooze": "the user snoozed the alarm and is told it rings again in 5 minutes",
	"(*alarmStore).save < (*alarmStore).cancel":   "the user deleted an alarm in Clock; it must not ring after a power cut",
	"contactBook < contacts": "once, where there is no address book yet and the Shell seeds the sample " +
		"contacts (no SKU: the developer machine, the emulator, a demo); never on a phone",
	"saveLocState < locInit": "once in the phone's life: the coarse location's random grid, chosen the first " +
		"time location is set up, must stay the same after a power cut",
}

// loopOwes is what the loop still syncs that it may not: periodic or
// background writes, each with the step that takes it off the loop. No new
// entries: a write the actions make that is in neither list fails.
var loopOwes = map[string]string{}

// loopSync is a sync made on the loop: the file, and the Shell's calls
// that led to it, innermost first.
type loopSync struct {
	path  string
	calls []string
}

func (s loopSync) key() string {
	if len(s.calls) < 2 {
		return strings.Join(s.calls, "")
	}
	return s.calls[0] + " < " + s.calls[1]
}

// loopSyncs records the syncs c's loop makes. The loop is the goroutine
// that runs c's events, known by its number as the loop's watchdog knows
// it (loopwatch.go): phone-shell does not lock it to a thread.
type loopSyncs struct {
	gid  int64
	mu   sync.Mutex
	seen []loopSync
}

func watchLoopSyncs(t *testing.T, c *Core) *loopSyncs {
	w := &loopSyncs{}
	_ = c.onLoop(func() error { w.gid = goroutineID(); return nil })
	statefile.WatchSyncs(func(path string) {
		if goroutineID() != w.gid {
			return
		}
		calls := shellCalls()
		w.mu.Lock()
		defer w.mu.Unlock()
		w.seen = append(w.seen, loopSync{path, calls})
	})
	t.Cleanup(func() { statefile.WatchSyncs(nil) })
	return w
}

// take is what the loop synced since the last take.
func (w *loopSyncs) take() []loopSync {
	w.mu.Lock()
	defer w.mu.Unlock()
	seen := w.seen
	w.seen = nil
	return seen
}

const shellFunc = "github.com/kario-os/kario/shell."

// closureName is what Go adds to a function's name for the closures in
// it, a go statement's wrapper and a method value.
var closureName = regexp.MustCompile(`(\.func\d+|\.gowrap\d+|\.\d+|-fm)+$`)

// shellCalls is the Shell's calls that led to the caller's caller,
// innermost first, by name in the package (a closure's by the function
// it is in, a method of Core's without "(*Core)."), leaving out the
// tests' and the function literals package variables hold.
func shellCalls() []string {
	pc := make([]uintptr, 64)
	frames := runtime.CallersFrames(pc[:runtime.Callers(3, pc)])
	var calls []string
	for {
		f, more := frames.Next()
		name, ok := strings.CutPrefix(f.Function, shellFunc)
		name = strings.TrimPrefix(closureName.ReplaceAllString(name, ""), "(*Core).")
		if ok && !strings.HasSuffix(f.File, "_test.go") && !strings.Contains(name, "Test") && name != "init" && name != "glob." &&
			(len(calls) == 0 || calls[len(calls)-1] != name) {
			calls = append(calls, name)
		}
		if !more {
			return calls
		}
	}
}

// The loop waits for the flash only where loopMayWait says why it may (or
// loopOwes says it still does), through the user's common actions: a
// setting, a permission, an app reading the contacts under it, an alarm
// set, ringing, snoozed and deleted, a job scheduled and run, screen
// time's minute, an installation with its compile, the app opened, the
// network saying where the phone is, and the battery saver turning on at
// its level and off on the charger. The syncs are told by statefile on
// the loop's goroutine, so no busy disk is needed to see them, as the
// rigs' was (their state is in memory since, docs/40 §6). Before, screen
// time's minute and the compile's end synced on the loop (wt-rigmemdisk),
// and so did an alarm ringing, an installation's record of the new app,
// every switch to an installed app, a job an app scheduled, every wake's
// batch of jobs, every capability call under a runtime permission (its
// use), the SIM's region and the network's zone kept in the settings,
// and the battery saver turning on or off by itself.
func TestTheLoopWaitsForTheFlashOnlyForTheUser(t *testing.T) {
	if !alone(t) {
		return
	}
	var runtimeBin string
	t.Run("kario-jsrt", func(t *testing.T) { runtimeBin = jsrtBin(t) })
	bin := t.TempDir()
	if runtimeBin != "" {
		if err := os.Symlink(runtimeBin, filepath.Join(bin, jsrt.Program)); err != nil {
			t.Fatal(err)
		}
	}
	c := loopCore(t, bin)
	// The actions run the housekeeping's parts themselves: its tick is put
	// an hour away, and the one already on its way lands before them.
	c.screen.tick.Store(int64(time.Hour))
	time.Sleep(2 * onTick)
	syncs := watchLoopSyncs(t, c)
	app := func(id string, perms ...string) *App {
		return &App{M: &Manifest{ID: id, Name: id[strings.LastIndex(id, ".")+1:], Permissions: perms}}
	}
	settings, clock, mail, calc := app(appSettings, ui.PermSystem), app("com.phone.clock"), app("com.example.mail", ui.PermContacts), app("com.phone.calc")
	calc.running, calc.ready, calc.out = true, true, make(chan outbound, 64)
	on := func(f func()) { _ = c.onLoop(func() error { f(); return nil }) }
	on(func() { c.apps = append(c.apps, calc) })
	req := func(t *testing.T, a *App, cap string, args any) {
		t.Helper()
		raw, _ := json.Marshal(args)
		var res ui.Msg
		on(func() {
			c.broker.handleFor(a, ui.Msg{T: ui.MsgReq, Req: 1, Cap: cap, Args: raw}, func(m ui.Msg, files []*os.File) {
				closeFiles(files)
				res = m
			})
		})
		if res.T != ui.MsgRes || res.Err != "" {
			t.Fatalf("%s from %s: %+v", cap, a.M.ID, res)
		}
	}
	src, err := os.ReadFile(filepath.Join("..", "jsrt", "testdata", "app", "main.js"))
	if err != nil {
		t.Fatal(err)
	}
	raw, key := devPackage(t, filepath.Join(t.TempDir(), "devstore"), map[string]string{
		"manifest.json": `{"id": "com.example.jsc", "name": "JSC", "runtime": "js", "version": "1.0"}`,
		"main.js":       string(src),
	})
	if err := c.onLoop(func() error {
		c.settings.DeveloperMode = true
		_, err := c.devTrust(key)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var alarm ui.Alarm
	var installed *App
	actions := []struct {
		name string
		do   func(t *testing.T)
	}{
		{"a setting changed in Settings", func(t *testing.T) {
			req(t, settings, ui.CapSettingsSet, ui.SettingArgs{Key: ui.SettingAutoLock, Value: float64(autoLockChoices[len(autoLockChoices)-1])})
		}},
		{"a permission granted in Settings", func(t *testing.T) {
			req(t, settings, ui.CapPermSet, ui.PermSetArgs{App: mail.M.ID, Perm: ui.PermContacts, State: "granted"})
		}},
		{"an app reads the contacts", func(t *testing.T) {
			req(t, mail, ui.CapContacts, struct{}{})
			var uses int
			on(func() {
				if u := c.broker.usage[mail.M.ID][ui.PermContacts]; u != nil {
					uses = u.Count
				}
			})
			if uses != 1 {
				t.Fatalf("the use counted %d times", uses)
			}
		}},
		{"an alarm set in Clock", func(t *testing.T) {
			req(t, clock, ui.CapAlarmSet, ui.Alarm{Time: c.now().Add(time.Hour).Format("15:04"), Label: "Up", On: true})
			on(func() { alarm = c.alarms.of(clock.M.ID)[0] })
		}},
		{"the alarm ringing", func(t *testing.T) {
			var ringing bool
			on(func() {
				c.clockSkew += time.Hour + time.Minute
				c.fireAlarms()
				ringing = c.alarmRinging()
			})
			if !ringing {
				t.Fatal("the alarm does not ring")
			}
		}},
		{"the alarm snoozed", func(t *testing.T) {
			var snoozed bool
			on(func() {
				c.Key(Named(KeyEsc))
				snoozed = c.alarms.list[0].Snoozed
			})
			if !snoozed {
				t.Fatal("Back did not snooze the alarm")
			}
		}},
		{"the alarm deleted in Clock", func(t *testing.T) {
			req(t, clock, ui.CapAlarmCancel, ui.Alarm{ID: alarm.ID})
		}},
		{"a job scheduled by an app", func(t *testing.T) {
			req(t, mail, ui.CapJobSchedule, ui.JobArgs{ID: "sync", EveryMin: 15})
		}},
		{"the job's run", func(t *testing.T) {
			var runs int
			on(func() {
				c.clockSkew += time.Hour
				c.runJobs()
				runs, _ = c.JobRuns(mail.M.ID, "sync")
			})
			if runs != 1 {
				t.Fatalf("the job ran %d times", runs)
			}
		}},
		{"screen time's minute", func(t *testing.T) {
			on(func() {
				c.setForeground(calc)
				c.clockSkew += time.Minute
				c.stime.saved = c.stime.saved.Add(-stSaveEvery)
				c.screenTimeTick()
				c.setForeground(nil)
			})
		}},
		{"an installation and its compile", func(t *testing.T) {
			var p *pkg.Package
			if err := c.onLoop(func() error {
				var err error
				p, err = pkg.Open(raw, c.storeRoots())
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if err := installVia(c, p); err != nil {
				t.Fatal(err)
			}
			on(func() { installed = c.appByID("com.example.jsc") })
			if runtimeBin == "" {
				t.Skip("no kario-jsrt to compile with")
			}
			waitBuilt(t, c, 1)
		}},
		{"the app opened", func(t *testing.T) {
			if runtimeBin == "" {
				t.Skip("no kario-jsrt to run it")
			}
			on(func() { c.Launch(installed, "") })
			for end := time.Now().Add(raceScale * 30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				var shown bool
				on(func() { shown = installed.ready && len(installed.stack) > 0 })
				if shown {
					break
				}
				if time.Now().After(end) {
					t.Fatal("the app shows no page")
				}
			}
		}},
		{"the network saying where the phone is", func(t *testing.T) {
			var region, zone string
			on(func() {
				c.networkSays(netInfo{Sim: "ready", SimMCC: "46000", NetMCC: "460", NITZ: &nitz{Offset: 8 * 60}})
				region, zone = c.settings.SimRegion, c.settings.NetZone
			})
			if region != "CN" || zone != "Asia/Shanghai" {
				t.Fatalf("the SIM's region kept as %q, the network's zone as %q", region, zone)
			}
		}},
		{"the battery saver on by itself at its level", func(t *testing.T) {
			var inForce bool
			on(func() {
				c.powerOverride = &Power{Level: saverAtDefault, Simulated: true}
				c.checkSaver()
				inForce = c.saverOn()
			})
			if !inForce {
				t.Fatalf("not in force at %d%%", saverAtDefault)
			}
		}},
		{"the battery saver off, charged on the charger", func(t *testing.T) {
			var saver, fired bool
			on(func() {
				for _, level := range []int{saverAtDefault, saverOffAt} {
					c.powerOverride = &Power{Level: level, Charging: true, Simulated: true}
					c.checkSaver()
				}
				saver, fired = c.settings.BatterySaver, c.settings.BatterySaverFired
			})
			if saver || fired {
				t.Fatalf("charged to %d%%: the saver on %v, turned on by itself since the last charge %v", saverOffAt, saver, fired)
			}
		}},
	}
	allRan := !t.Failed()
	seen := map[string]bool{}
	for _, act := range actions {
		syncs.take()
		skipped := false
		ok := t.Run(act.name, func(t *testing.T) {
			defer func() { skipped = t.Skipped() }()
			act.do(t)
		})
		allRan = allRan && ok && !skipped
		byKey := map[string][]loopSync{}
		for _, s := range syncs.take() {
			byKey[s.key()] = append(byKey[s.key()], s)
		}
		for _, k := range slices.Sorted(maps.Keys(byKey)) {
			seen[k] = true
			var files []string
			for _, s := range byKey[k] {
				rel, err := filepath.Rel(c.cfg.StateDir, s.path)
				if err != nil || strings.HasPrefix(rel, "..") {
					rel = s.path
				}
				files = append(files, rel)
			}
			what := strings.Join(files, ", ") + " in " + strings.Join(byKey[k][0].calls, " < ")
			switch _, may := loopMayWait[k]; {
			case may:
			case loopOwes[k] != "":
				t.Logf("%s: still syncs on the loop (loopOwes): %s", act.name, what)
			default:
				t.Errorf("%s: the loop waited for the flash, %d syncs: %s", act.name, len(files), what)
			}
		}
	}
	if !allRan {
		return
	}
	for _, k := range slices.Sorted(maps.Keys(loopMayWait)) {
		if !seen[k] {
			t.Errorf("loopMayWait has %q, which no action made: remove it", k)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(loopOwes)) {
		if !seen[k] {
			t.Errorf("loopOwes has %q, which no action made any more: remove it", k)
		}
	}
}
