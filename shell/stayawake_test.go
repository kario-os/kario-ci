package shell

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/ui"
)

// awakeCore is a Shell on the simulated cable and a charger that says
// whether it is plugged in, its sleep a kernel that resumes at once.
func awakeCore(t *testing.T) (*Core, *wokenSleeper) {
	t.Helper()
	c := snapCore(t)
	if !c.usb.sim {
		t.Skip("a USB device controller on this machine")
	}
	s := &wokenSleeper{slept: make(chan struct{}, 1)}
	c.sleep.sys, c.sleep.allowed = s, true
	c.SetPower(Power{Level: 50, Plug: true})
	c.checkCharger()
	return c, s
}

func mustSet(t *testing.T, c *Core, key string, v float64) {
	t.Helper()
	if err := c.settingsSet(key, v); err != nil {
		t.Fatalf("%s %v: %v", key, v, err)
	}
}

// plugComputer plugs the cable to a computer in and trusts it, as the
// user's Trust does, without the sharing helper.
func plugComputer(t *testing.T, c *Core, level int) {
	t.Helper()
	c.SetPower(Power{Level: level, Charging: true, Plug: true})
	c.usb.simOn = true
	c.checkCharger()
	if c.usb.prompt == nil {
		t.Fatal("no question for the computer")
	}
	c.popOverlay(c.usb.prompt)
	c.usb.trusted = true
}

func unplug(c *Core, level int) {
	c.usb.simOn = false
	c.SetPower(Power{Level: level, Plug: true})
	c.checkCharger()
}

// screenOffAWhile: the screen went off long enough ago for the phone to
// sleep.
func screenOffAWhile(c *Core) {
	if !c.ScreenOff() {
		c.screenOff("power key")
	}
	c.screen.offAt = c.now().Add(-time.Minute)
	c.sleep.woke = c.now().Add(-time.Minute)
}

func awakeWhy(c *Core) string {
	c.checkAwake()
	_, why := c.sleepPlan()
	return why
}

// sleepsNow: the housekeeping's sleep decision suspends the phone, and it
// resumes.
func sleepsNow(t *testing.T, c *Core, s *wokenSleeper) {
	t.Helper()
	c.checkSleep()
	if !c.sleep.going {
		t.Fatalf("no suspend: awake for %q", c.sleep.why)
	}
	pumpUntil(t, c, func() bool { return len(s.slept) == 1 })
	<-s.slept
	pumpUntil(t, c, func() bool { return !c.sleep.going })
}

// Keep awake for a trusted computer: the Shell does not suspend while the
// trusted computer has the link configured, the screen off and the link
// idle; the status bar says so and the log has each start and end. It
// lets go below 15% of battery and holds again from 20%, and the cable
// pulled lets the phone sleep at the next decision. It is set only in
// developer mode, which turns it off. Before, there was no such option.
func TestUSBAwakeOption(t *testing.T) {
	c, s := awakeCore(t)
	log := screenLogTo(t)
	if err := c.settingsSet(ui.SettingUSBAwake, 1); !errors.Is(err, errDevOptions) || c.settings.USBAwake {
		t.Fatalf("set without developer mode: %v", err)
	}
	mustSet(t, c, ui.SettingDeveloperMode, 1)
	mustSet(t, c, ui.SettingUSBAwake, 1)
	if c.usbAwake() || strings.Contains(log.String(), "kept awake") {
		t.Fatal("held without a computer")
	}
	plugComputer(t, c, 50)
	screenOffAWhile(c)
	if why := awakeWhy(c); why != "trusted computer (developer option)" {
		t.Fatalf("awake for %q", why)
	}
	if !strings.Contains(log.String(), "phone-shell: developer option usb_awake on\n") ||
		!strings.Contains(log.String(), "phone-shell: sleep: kept awake for the trusted computer (developer option)\n") {
		t.Errorf("the log:\n%s", log.String())
	}
	c.Wake("key")
	if mid, kind := c.statusMid(); kind != "awake" || mid != tr.T("● Awake for the computer") {
		t.Errorf("the status bar: %q %q", mid, kind)
	}
	screenOffAWhile(c)

	for _, step := range []struct {
		level int
		holds bool
	}{{14, false}, {19, false}, {20, true}, {16, true}, {9, false}} {
		c.SetPower(Power{Level: step.level, Charging: true, Plug: true})
		if why := awakeWhy(c); (why == "trusted computer (developer option)") != step.holds {
			t.Fatalf("battery at %d%%: awake for %q, want the hold %v", step.level, why, step.holds)
		}
	}
	if !strings.Contains(log.String(), "sleep: no longer kept awake for the computer (battery at 14%, below 15%)") {
		t.Errorf("the low battery's release not logged:\n%s", log.String())
	}
	if v := c.developerView(); v["usb_awake_low"] != true || v["usb_awake_holds"] != false {
		t.Errorf("settings.get's developer: %v", v)
	}
	c.SetPower(Power{Level: 60, Charging: true, Plug: true})
	if why := awakeWhy(c); why != "trusted computer (developer option)" {
		t.Fatalf("charged again: awake for %q", why)
	}

	unplug(c, 60)
	if c.usb.trusted {
		t.Fatal("the trust outlived the cable")
	}
	sleepsNow(t, c, s)
	if !strings.Contains(log.String(), "sleep: no longer kept awake for the computer (the computer is gone)") {
		t.Errorf("the unplugging not logged:\n%s", log.String())
	}

	// The trust ended with the cable still in (sharing failed, a reset
	// that did not configure it again).
	plugComputer(t, c, 60)
	screenOffAWhile(c)
	if why := awakeWhy(c); why != "trusted computer (developer option)" {
		t.Fatalf("plugged in again: awake for %q", why)
	}
	c.endSharing("test")
	screenOffAWhile(c)
	sleepsNow(t, c, s)

	c.usb.trusted = true
	screenOffAWhile(c)
	if why := awakeWhy(c); why != "trusted computer (developer option)" {
		t.Fatalf("trusted again: awake for %q", why)
	}
	mustSet(t, c, ui.SettingDeveloperMode, 0)
	if c.settings.USBAwake || awakeWhy(c) == "trusted computer (developer option)" {
		t.Fatal("developer mode off left the option on")
	}
	if !strings.Contains(log.String(), "phone-shell: developer option usb_awake off (developer mode off)\n") ||
		!strings.Contains(log.String(), "sleep: no longer kept awake for the computer (developer mode off)") {
		t.Errorf("developer mode off not logged:\n%s", log.String())
	}
	c.usb.trusted = false
}

// Keep awake for a trusted computer does not let go on a battery that has
// not answered since the Shell started (a QCM6490 phone's while its ADSP
// boots or restarts, hal/power's Supply.NotReady): there is no level to
// be below 15%. Before, it read 0% and let go.
func TestUSBAwakeHoldsBeforeTheBatteryAnswers(t *testing.T) {
	c, _ := awakeCore(t)
	mustSet(t, c, ui.SettingDeveloperMode, 1)
	mustSet(t, c, ui.SettingUSBAwake, 1)
	plugComputer(t, c, 50)
	battmgrStandIn(t)
	c.powerOverride = nil
	c.checkAwake()
	if !c.usbAwake() {
		t.Fatal("the computer's hold let go on a battery that does not answer")
	}
}

// Without the option, a trusted computer keeps the phone awake only while
// it uses the link: the sharing helper reads or writes, or a developer
// request runs, and for usbBusyFor after. Idle, the phone sleeps with the
// computer on the cable (it re-enumerates the phone at the wake). Before,
// any trusted computer kept it awake for as long as it was plugged in.
func TestTrustedComputerAwakeOnlyWhileInUse(t *testing.T) {
	c, s := awakeCore(t)
	plugComputer(t, c, 50)
	screenOffAWhile(c)
	sleepsNow(t, c, s)
	if !c.usb.trusted {
		t.Fatal("the simulated sleep ended the trust")
	}

	counters := map[int]uint64{}
	saved := helperIO
	helperIO = func(pid int) (uint64, error) {
		n, ok := counters[pid]
		if !ok {
			return 0, os.ErrNotExist
		}
		return n, nil
	}
	t.Cleanup(func() { helperIO = saved })
	helper := &usbHelper{cmd: &exec.Cmd{Process: &os.Process{Pid: 4242}}, greeted: true}
	c.usb.helper = helper
	t.Cleanup(func() { c.usb.helper = nil })
	counters[4242] = 1000
	screenOffAWhile(c)
	if why := awakeWhy(c); why != "" {
		t.Fatalf("the helper idle: awake for %q", why)
	}
	c.sleep.awake.sampledAt = c.now().Add(-offTick)
	if why := awakeWhy(c); why != "" || !c.sleep.awake.counting {
		t.Fatalf("the counters' second read: awake for %q, counting %v", why, c.sleep.awake.counting)
	}
	counters[4242] = 5000
	c.sleep.awake.sampledAt = c.now().Add(-offTick)
	if why := awakeWhy(c); why != "computer using USB" {
		t.Fatalf("the helper serving: awake for %q", why)
	}
	c.clockSkew += usbBusyFor - time.Second
	screenOffAWhile(c)
	if why := awakeWhy(c); why != "computer using USB" {
		t.Fatalf("just after: awake for %q", why)
	}
	c.clockSkew += 2 * time.Second
	screenOffAWhile(c)
	sleepsNow(t, c, s)

	// Counters that cannot be read count as use, as before.
	delete(counters, 4242)
	helper.cmd.Process.Pid = 4343
	screenOffAWhile(c)
	if why := awakeWhy(c); why != "computer using USB" {
		t.Fatalf("unreadable counters: awake for %q", why)
	}
	counters[4343] = 7
	c.sleep.awake.sampledAt = time.Time{}
	c.checkAwake()
	c.usb.helper = nil

	c.dev.open = 1
	screenOffAWhile(c)
	if why := awakeWhy(c); why != "computer using USB" {
		t.Fatalf("a developer request running: awake for %q", why)
	}
	c.dev.open = 0
	c.usbUsed()
	if why := awakeWhy(c); why != "computer using USB" {
		t.Fatalf("a developer request just ended: awake for %q", why)
	}
	c.clockSkew += usbBusyFor
	screenOffAWhile(c)
	sleepsNow(t, c, s)
	unplug(c, 50)
}

// The sharing helper's own start is not the computer's use: what it reads
// and writes before its hello, and the Shell's answer it reads after,
// hold nothing, however far the clock moved meanwhile (a slow emulator,
// the selftest's timeshift). Before, the counters counted from the first
// sample after the helper started, and the rest of its start held the
// phone for a minute (r123's QEMU selftest, the developer option's case:
// "slept 1 times in this case, not 2 (awake: computer using USB)").
func TestHelperStartIsNotAUse(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the helper runs without phone-sandbox, which root refuses")
	}
	c, s := awakeCore(t)
	dir, bin := t.TempDir(), t.TempDir()
	gate, answered := filepath.Join(dir, "gate"), filepath.Join(dir, "answered")
	if err := syscall.Mkfifo(gate, 0o600); err != nil {
		t.Fatal(err)
	}
	// The stand-in says hello when the test opens the gate, reads the
	// Shell's answer, and then waits for its end of the pair to close.
	pid := standIn(t, filepath.Join(bin, usbHelperProgram), "", "read go < '"+gate+"'\n"+
		`printf '{"id":1,"method":"hello","params":{"uid":1}}\n' >&4`+"\n"+
		"read welcome <&4\n: > '"+answered+"'\nexec "+lookPath(t, "cat")+" <&4 >/dev/null\n")
	c.cfg.AppBinDir = bin
	c.SetPower(Power{Level: 50, Charging: true, Plug: true})
	c.checkCharger()
	if err := startSharing(c, ""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c.endSharing("test")
		unplug(c, 50)
	})
	counters := map[int]uint64{pid(): 100}
	saved := helperIO
	helperIO = func(pid int) (uint64, error) { return counters[pid], nil }
	t.Cleanup(func() { helperIO = saved })

	screenOffAWhile(c)
	if why := awakeWhy(c); why != "" {
		t.Fatalf("the helper starting: awake for %q", why)
	}
	counters[pid()] += 4000
	c.clockSkew += 31 * time.Second
	screenOffAWhile(c)
	if why := awakeWhy(c); why != "" {
		t.Fatalf("the helper's start after a sample: awake for %q", why)
	}

	g, err := os.OpenFile(gate, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	g.Close()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(answered); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the stand-in did not read the Shell's answer")
		}
	}
	// The hello's event was queued before the answer went out. The
	// housekeeping's ticks queue beside it and each reads the counters, so
	// the queue runs only up to the hello's, with the screen on (a sleep
	// queued there stays a plan).
	c.Wake("key")
	lg, ok := c.cfg.Log.(*tailLog)
	if !ok {
		t.Fatal("the Shell's log is not the test's")
	}
	for end := time.After(10 * time.Second); !strings.Contains(lg.String(), "usb sharing: helper pid "); {
		select {
		case f := <-c.ev:
			f()
		case <-end:
			t.Fatal("the hello never reached the Shell's loop")
		}
	}
	counters[pid()] += 300
	c.clockSkew += 31 * time.Second
	screenOffAWhile(c)
	if why := awakeWhy(c); why != "" {
		t.Fatalf("the hello: awake for %q", why)
	}
	counters[pid()] += 60
	c.clockSkew += 91 * time.Second
	screenOffAWhile(c)
	if why := awakeWhy(c); why != "" {
		t.Fatalf("the answer read after the hello's sample: awake for %q", why)
	}
	sleepsNow(t, c, s)

	counters[pid()] += 500
	c.clockSkew += offTick
	screenOffAWhile(c)
	if why := awakeWhy(c); why != "computer using USB" {
		t.Fatalf("the computer using the link: awake for %q", why)
	}
}

// What holds the phone for a trusted computer is said where it is read:
// the reason keeps its words (the awake step, the tester's steps grep
// them) and the log line and the selftest's slept and awake failures add
// which use it is. usb-quiet waits until the helper's counters count and
// nothing uses the link. Before, every use said "computer using USB" and
// nothing more (r123's QEMU selftest could not tell which).
func TestUSBUseSaysWhich(t *testing.T) {
	c, s := awakeCore(t)
	plugComputer(t, c, 50)
	c.Wake("key")
	log := screenLogTo(t)
	r := &Runner{C: c, Out: &strings.Builder{}}
	counters := map[int]uint64{4242: 1000}
	saved := helperIO
	helperIO = func(pid int) (uint64, error) {
		n, ok := counters[pid]
		if !ok {
			return 0, os.ErrNotExist
		}
		return n, nil
	}
	t.Cleanup(func() { helperIO = saved })
	helper := &usbHelper{cmd: &exec.Cmd{Process: &os.Process{Pid: 4242}}}
	c.usb.helper = helper
	t.Cleanup(func() { c.usb.helper = nil })
	// The runner's steps run the Shell's queued events, a sleep among
	// them: the screen stays on until something holds the phone.
	quiet := func(want string) {
		t.Helper()
		err := r.step("usb-quiet", "50")
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Fatalf("usb-quiet: %v, want %q", err, want)
		}
	}

	awakeWhy(c)
	quiet("the sharing helper has not said hello")
	helper.greeted = true
	awakeWhy(c)
	quiet("the sharing helper's counters do not count yet")
	c.sleep.awake.sampledAt = c.now().Add(-offTick)
	awakeWhy(c)
	quiet("")

	counters[4242] = 3048
	c.sleep.awake.sampledAt = c.now().Add(-offTick)
	c.checkAwake()
	quiet("the sharing helper read or wrote 2048 bytes")
	c.clockSkew += 3 * time.Second
	screenOffAWhile(c)
	c.checkSleep()
	if !strings.Contains(log.String(), "phone-shell: sleep: awake (computer using USB (the sharing helper read or wrote 2048 bytes 3s ago))\n") {
		t.Errorf("the log:\n%s", log.String())
	}
	want := "computer using USB (the sharing helper read or wrote 2048 bytes "
	if err := r.step("slept", "1 50"); err == nil || !strings.Contains(err.Error(), "(awake: "+want) {
		t.Errorf("slept: %v", err)
	}
	if err := r.step("awake", "trusted computer (developer option) 50"); err == nil || !strings.Contains(err.Error(), `awake for "`+want) {
		t.Errorf("awake: %v", err)
	}
	if err := r.step("awake", "computer using USB 50"); err != nil {
		t.Errorf("awake for the reason alone: %v", err)
	}

	detail := func() string {
		c.checkSleep()
		return c.AwakeDetail()
	}
	helper.cmd.Process.Pid = 4343
	c.sleep.awake.sampledAt = time.Time{}
	if d := detail(); d != "computer using USB (the sharing helper's counters cannot be read: file does not exist)" {
		t.Errorf("unreadable counters: %q", d)
	}
	counters[4343] = 7
	c.sleep.awake.sampledAt = time.Time{}
	c.checkAwake()
	c.usb.helper = nil

	c.dev.open = 1
	if d := detail(); d != "computer using USB (developer link: 1 request(s) running)" {
		t.Errorf("a developer request running: %q", d)
	}
	c.dev.open = 0
	c.usbUsed()
	c.clockSkew += 12 * time.Second
	if d := detail(); d != "computer using USB (a developer link request ended 12s ago)" {
		t.Errorf("a developer request ended: %q", d)
	}
	c.clockSkew += usbBusyFor
	screenOffAWhile(c)
	sleepsNow(t, c, s)
	if d := c.AwakeDetail(); d != "" {
		t.Errorf("asleep: %q", d)
	}
	unplug(c, 50)
}

// Stay awake while charging: while external power is in, the screen does
// not dim nor time out; the power key and a shut lid still turn it off,
// and unplugged it times out again. The same on every form factor. It is
// set only in developer mode, which turns it off. Before, the screen
// always timed out.
func TestStayAwakeWhileCharging(t *testing.T) {
	for _, sku := range []SKU{{Device: "bar-t9"}, {Device: "bar-qwerty"}, {Device: "communicator"}, {Device: "bar-t9", Touch: true}, {Device: "bar-t9", Lid: "Lid"}} {
		name := sku.Device + map[bool]string{true: "-touch"}[sku.Touch] + map[bool]string{true: "-lid"}[sku.Lid != ""]
		t.Run(name, func(t *testing.T) {
			c, _ := awakeCore(t)
			c.cfg.SKU = sku
			log := screenLogTo(t)
			idle := func() {
				c.screen.active, c.lastKey = c.now().Add(-time.Hour), c.now().Add(-time.Hour)
				c.checkScreen()
			}
			if err := c.settingsSet(ui.SettingStayAwake, 1); !errors.Is(err, errDevOptions) {
				t.Fatalf("set without developer mode: %v", err)
			}
			mustSet(t, c, ui.SettingDeveloperMode, 1)
			mustSet(t, c, ui.SettingStayAwake, 1)
			c.SetPower(Power{Level: 40, Charging: true, Plug: true})
			c.checkScreen()
			c.checkAwake()
			idle()
			if c.ScreenOff() || c.screen.dimmed {
				t.Fatalf("charging: off %v, dimmed %v", c.ScreenOff(), c.screen.dimmed)
			}
			if mid, kind := c.statusMid(); kind != "awake" || mid != tr.T("● Screen on while charging") {
				t.Errorf("the status bar: %q %q", mid, kind)
			}
			if !strings.Contains(log.String(), "phone-shell: screen: kept on while charging (developer option)\n") {
				t.Errorf("not logged:\n%s", log.String())
			}
			c.screenOff("power key")
			idle()
			if !c.ScreenOff() {
				t.Fatal("the power key's off did not last")
			}
			c.Wake("key")
			if sku.Lid != "" {
				c.lidSwitched(true)
				idle()
				if !c.ScreenOff() || c.Wake("charger") {
					t.Fatal("the shut lid's off did not last")
				}
				c.lidSwitched(false)
			}
			c.SetPower(Power{Level: 40, Plug: true})
			c.checkScreen()
			c.checkAwake()
			idle()
			if !c.ScreenOff() {
				t.Fatal("unplugged: the screen did not time out")
			}
			if _, kind := c.statusMid(); kind == "awake" {
				t.Error("the status bar still says so")
			}
			if !strings.Contains(log.String(), "screen: no longer kept on (external power out)") {
				t.Errorf("the end not logged:\n%s", log.String())
			}
			c.SetPower(Power{Level: 40, Charging: true, Plug: true})
			c.checkScreen()
			mustSet(t, c, ui.SettingDeveloperMode, 0)
			idle()
			if !c.ScreenOff() || c.settings.StayAwake {
				t.Fatalf("developer mode off: screen off %v, option %v", c.ScreenOff(), c.settings.StayAwake)
			}
		})
	}
}

// The screen goes off after 10 and 30 minutes too, as Android's choices;
// settings.get lists them and settings.set takes them, nothing between.
func TestScreenOffLongChoices(t *testing.T) {
	c := snapCore(t)
	choices, _ := c.settingsGet()["screen_off_choices"].([]int)
	if !slices.Contains(choices, 600) || !slices.Contains(choices, 1800) || choices[len(choices)-1] != 1800 {
		t.Fatalf("the choices: %v", choices)
	}
	for _, s := range []int{600, 1800} {
		mustSet(t, c, ui.SettingScreenOff, float64(s))
		if c.screenTimeout() != time.Duration(s)*time.Second {
			t.Fatalf("%d s: the timeout is %v", s, c.screenTimeout())
		}
	}
	for _, v := range []float64{900, 600.5, -1} {
		if err := c.settingsSet(ui.SettingScreenOff, v); err == nil {
			t.Fatalf("%v s taken", v)
		}
	}
	mustSet(t, c, ui.SettingScreenOff, 0)
	if c.settings.ScreenOff != 0 || c.screenTimeout() != defaultScreenOff*time.Second {
		t.Fatalf("0: %d s, the timeout %v", c.settings.ScreenOff, c.screenTimeout())
	}
	mustSet(t, c, ui.SettingScreenOff, 1800)
	c.screen.active, c.lastKey = c.now().Add(-29*time.Minute), c.now().Add(-29*time.Minute)
	c.checkScreen()
	if c.ScreenOff() {
		t.Fatal("off before 30 minutes")
	}
	c.screen.active, c.lastKey = c.now().Add(-30*time.Minute), c.now().Add(-30*time.Minute)
	c.checkScreen()
	if !c.ScreenOff() {
		t.Fatal("still on after 30 minutes")
	}
}

// Awake for sound says by what, in the log and in the selftest's sleep
// steps, with what phone-audiod itself plays: a stream the Shell kept past
// its end shows as one audiod no longer has. The runner counts the holds
// for the run's result. Before, all said "sound" (chain r125).
func TestWhatHoldsThePhoneForSound(t *testing.T) {
	r, f := audioRunner(t)
	c := r.C
	c.sleep.sys, c.sleep.allowed = &wokenSleeper{slept: make(chan struct{}, 1)}, true
	log := screenLogTo(t)
	ring := audio.Stream{ID: "a8", App: "system", Name: "ringtone", Category: audio.Ring, State: ui.PlayPlaying}
	f.event(ring)
	if _, ok := r.waitFor(func(string) bool { return c.soundPlaying() }, 5000); !ok {
		t.Fatal("the ringtone does not hold the phone awake")
	}
	screenOffAWhile(c)
	c.checkSleep()
	named := `a8 system "ringtone" ring`
	if !strings.Contains(log.String(), "phone-shell: sleep: awake (sound ("+named+"; for ") {
		t.Errorf("the log:\n%s", log.String())
	}
	if err := r.step("slept", "1 50"); err == nil || !strings.Contains(err.Error(), "(awake: sound ("+named+"; for ") ||
		!strings.HasSuffix(err.Error(), "; phone-audiod plays nothing") {
		t.Errorf("slept: %v", err)
	}
	f.mu.Lock()
	f.now = []audio.Stream{ring}
	f.mu.Unlock()
	if err := r.step("awake", "call 50"); err == nil || !strings.HasSuffix(err.Error(), "; phone-audiod plays "+named) {
		t.Errorf("awake: %v", err)
	}
	if got := r.soundReport(); !strings.HasPrefix(got, "the phone was held awake for sound 2 times, the longest ") ||
		!strings.HasSuffix(got, "; held at the end by "+named) {
		t.Errorf("the run's result: %s", got)
	}

	ring.State = ui.PlayEnded
	f.event(ring)
	if _, ok := r.waitFor(func(string) bool { return !c.soundPlaying() }, 5000); !ok {
		t.Fatal("the ringtone holds the phone awake after its end")
	}
	if got := r.soundReport(); !strings.HasSuffix(got, "("+named+")") {
		t.Errorf("the run's result: %s", got)
	}
	if d := c.awakeDetail("sound"); d != "sound (nothing plays)" {
		t.Errorf("awake for %q with nothing playing", d)
	}
}
