package shell

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/hal"
	halpower "github.com/kario-os/kario/hal/power"
	"github.com/kario-os/kario/ui"
)

// sysTree points hal.SysRoot at a tree of its own for the test.
func sysTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	saved := hal.SysRoot
	hal.SysRoot = root
	t.Cleanup(func() { hal.SysRoot = saved })
	return root
}

// supply writes a power supply's attributes into the tree at root.
func supply(t *testing.T, root, name string, attrs map[string]string) string {
	t.Helper()
	d := filepath.Join(root, "class", "power_supply", name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	for f, v := range attrs {
		if err := os.WriteFile(filepath.Join(d, f), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

// The OnePlus 6T's supplies: the bq27411 fuel gauge, which says "Full" at
// 100% plugged in or not, and the PMI8998 charger.
func fajitaSupplies(t *testing.T, root string, online bool) {
	t.Helper()
	charger := map[string]string{"type": "USB", "online": "0", "status": "Discharging", "usb_type": "[Unknown] SDP DCP CDP"}
	if online {
		charger = map[string]string{"type": "USB", "online": "1", "status": "Full", "usb_type": "Unknown [SDP] DCP CDP"}
	}
	supply(t, root, "bq27411-0", map[string]string{"type": "Battery", "capacity": "100", "status": "Full"})
	supply(t, root, "pmi8998-charger", charger)
}

func chargerToast(c *Core) string {
	if c.toast == nil {
		return ""
	}
	return c.toast.body
}

// battmgrStandIn stands in for halpower.Read with a battery that answers
// as the returned func last set it, at first not at all: the QCM6490
// phones' qcom_battmgr before the ADSP's battery manager is up (hal/power's
// Supply.NotReady).
func battmgrStandIn(t *testing.T) (set func(halpower.Supply)) {
	t.Helper()
	var now atomic.Pointer[halpower.Supply]
	now.Store(&halpower.Supply{NotReady: true})
	saved := readSupply
	readSupply = func() (halpower.Supply, bool) { return *now.Load(), true }
	t.Cleanup(func() { readSupply = saved })
	return func(s halpower.Supply) { now.Store(&s) }
}

// The ADSP restarting on a QCM6490 phone, which has its battery manager
// not answer for a few seconds: the Shell keeps the battery's last
// reading, 64% on a fast charger, for itself, the status bar and
// Settings; the battery answering again is no plug (no toast), the
// battery saver stays out of force on the charger meanwhile and still
// turns off charged to 90%; each change is logged once. Before, the
// battery read 0% off external power until it answered: the saver went in
// force, forgot it was filling and stayed on at 90%, and the answer came
// with a "Fast charging" toast as if the charger had been plugged in.
func TestTheLastReadingHoldsWhileTheADSPRestarts(t *testing.T) {
	c := snapCore(t)
	logged := &syncBuffer{}
	c.log = log.New(logged, "", 0)
	set := battmgrStandIn(t)
	fast := halpower.Supply{Level: 64, Charging: true, Plug: true, Source: halpower.USBPD, Fast: true}
	set(fast)
	c.checkCharger()
	mustSet(t, c, ui.SettingBatterySaver, 1)
	c.toast = nil
	set(halpower.Supply{NotReady: true})
	for range 3 {
		c.checkCharger()
		c.checkSaver()
	}
	if p := c.power(); p.Level != 64 || !p.Charging || !p.Fast {
		t.Fatalf("while the battery does not answer: %+v, want its last reading, 64%% on a fast charger", p)
	}
	if s := c.frameStatus(); s.Battery != 64 || !s.Charging {
		t.Errorf("the status bar: %d%%, charging %v", s.Battery, s.Charging)
	}
	if b := c.settingsGet()["battery"].(map[string]any); b["level"] != 64 || b["charging"] != true {
		t.Errorf("settings.get's battery: %v", b)
	}
	if c.saverOn() {
		t.Error("the battery saver in force on the charger while the battery did not answer")
	}
	fast.Level = 65
	set(fast)
	c.checkCharger()
	if toast := chargerToast(c); toast != "" {
		t.Errorf("the battery answering again: toast %q", toast)
	}
	for _, level := range []int{89, 90} {
		fast.Level = level
		set(fast)
		c.checkSaver()
	}
	if c.settings.BatterySaver {
		t.Error("the battery saver still on, charged to 90% after the restart")
	}
	for _, line := range []string{"power: the battery does not answer: keeping its last reading (64%, on external power) until it does\n",
		"power: the battery answers again: 65%, on external power\n"} {
		if n := strings.Count(logged.String(), line); n != 1 {
			t.Errorf("%q %d times in the log:\n%s", line, n, logged.String())
		}
	}
}

// The 6T's bq27411 failing reads of its level while the PMI8998 answers
// (hal/power's Supply.NoLevel), a fast charger plugged in meanwhile: the
// Shell keeps the last level, 40%, with the charger's word, for itself,
// the status bar and Settings; the level answering again is taken; each
// change is logged once. With no level read since the Shell started, the
// level is unknown (so the status bar says) and the charger still counts.
// Before, each such read
// was a battery at 0%.
func TestAFailedGaugeReadKeepsTheLevel(t *testing.T) {
	c := snapCore(t)
	logged := &syncBuffer{}
	c.log = log.New(logged, "", 0)
	set := battmgrStandIn(t)
	set(halpower.Supply{Level: 40, Plug: true})
	c.checkCharger()
	fast := halpower.Supply{Charging: true, Plug: true, Source: halpower.USBPD, Fast: true}
	noLevel := fast
	noLevel.NoLevel = true
	set(noLevel)
	for range 3 {
		c.checkCharger()
		c.checkSaver()
	}
	if p := c.power(); p.Level != 40 || !p.Charging || !p.Fast || !p.NoLevel || p.Unknown || p.NotReady {
		t.Fatalf("while the level does not answer: %+v, want 40%% on the fast charger", p)
	}
	if s := c.frameStatus(); s.Battery != 40 || !s.Charging {
		t.Errorf("the status bar: %d%%, charging %v", s.Battery, s.Charging)
	}
	if b := c.settingsGet()["battery"].(map[string]any); b["level"] != 40 || b["charging"] != true {
		t.Errorf("settings.get's battery: %v", b)
	}
	fast.Level = 41
	set(fast)
	if p := c.power(); p.Level != 41 || p.NoLevel || p.Unknown {
		t.Errorf("the level answering again: %+v", p)
	}
	for _, line := range []string{"power: the battery's level does not answer: keeping 40% until it does\n",
		"power: the battery's level answers again: 41%\n"} {
		if n := strings.Count(logged.String(), line); n != 1 {
			t.Errorf("%q %d times in the log:\n%s", line, n, logged.String())
		}
	}
	set(noLevel)
	c = snapCore(t)
	if p := c.power(); !p.Unknown || !p.Charging || !p.Fast || p.NotReady {
		t.Errorf("no level read yet: %+v, want the level unknown on the fast charger", p)
	}
	if s := c.frameStatus(); !s.BatteryUnknown || !s.Charging {
		t.Errorf("no level read yet: the status bar %+v, want the level unknown, charging", s)
	}
}

// Before the battery first answers (a QCM6490 phone's first seconds: the
// ADSP's battery manager is not up), the frame's status says its level is
// not known (battery_unknown, beside battery 0 for a renderer without it)
// and so does settings.get's battery. Once it answered the field is gone,
// and a reading held while it does not answer again shows its last level.
// Before, both said 0% and nothing more.
func TestTheFrameBeforeTheBatteryAnswers(t *testing.T) {
	c := snapCore(t)
	set := battmgrStandIn(t)
	look := func() (status, battery map[string]any) {
		t.Helper()
		raw, err := json.Marshal(c.frameStatus())
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &status); err != nil {
			t.Fatal(err)
		}
		return status, c.settingsGet()["battery"].(map[string]any)
	}
	status, battery := look()
	if status["battery_unknown"] != true || status["battery"] != 0.0 || status["charging"] != nil {
		t.Errorf("the status before the battery answers: %v", status)
	}
	if battery["unknown"] != true {
		t.Errorf("settings.get's battery before it answers: %v", battery)
	}
	set(halpower.Supply{Level: 64, Charging: true, Plug: true})
	for _, when := range []string{"answered", "not answering again"} {
		status, battery = look()
		if _, ok := status["battery_unknown"]; ok || status["battery"] != 64.0 || status["charging"] != true {
			t.Errorf("%s: the status %v, want 64%% charging", when, status)
		}
		if battery["unknown"] != false || battery["level"] != 64 {
			t.Errorf("%s: settings.get's battery %v, want 64%%", when, battery)
		}
		set(halpower.Supply{NotReady: true})
	}
}

// The text renderer's battery before the battery first answers: "--%"
// where its percentage goes, never 0%; with the percentage off the
// battery sign, which says no level; once it answered, its percentage.
func TestTheTextBatteryBeforeTheBatteryAnswers(t *testing.T) {
	c := snapCore(t)
	set := battmgrStandIn(t)
	for _, step := range []struct {
		hide       bool
		has, hasnt string
	}{
		{false, " --%", "0%"},
		{true, "🔋", "%"},
	} {
		c.settings.HidePercent = step.hide
		if bar := statusText(c); !strings.Contains(bar, step.has) || strings.Contains(bar, step.hasnt) {
			t.Errorf("before the battery answers, percentage hidden %v: %q", step.hide, bar)
		}
	}
	c.settings.HidePercent = false
	set(halpower.Supply{Level: 64, Charging: true, Plug: true})
	if bar := statusText(c); !strings.Contains(bar, " ⚡64%") || strings.Contains(bar, "--") {
		t.Errorf("answered at 64%% on the charger: %q", bar)
	}
}

// Report 006 (docs/39-oneplus-6t.md §16.10): on the 6T at 100%, the
// charger pulled out and plugged in again with the screen off did
// nothing. Its fuel gauge kept saying "Full", which counted as charging,
// so the Shell never saw the charger go; now the charger's online decides.
func TestPluggingInAtAFullBatteryLightsTheScreen(t *testing.T) {
	root := sysTree(t)
	fajitaSupplies(t, root, true)
	c := loopCore(t, t.TempDir())
	_ = c.onLoop(func() error {
		c.screenOff("test")
		return nil
	})
	fajitaSupplies(t, root, false)
	var off bool
	_ = c.onLoop(func() error {
		c.checkScreen()
		off = c.ScreenOff()
		return nil
	})
	if !off {
		t.Fatal("pulling the charger out lit the screen")
	}
	fajitaSupplies(t, root, true)
	var toast string
	_ = c.onLoop(func() error {
		c.checkScreen()
		off, toast = c.ScreenOff(), chargerToast(c)
		return nil
	})
	if off || toast != tr.T("Charging") {
		t.Fatalf("plugged in again: screen off %v, toast %q", off, toast)
	}
}

// Report 006: the Shell's loop stopped for good once, the screen on, while
// it read the charger's usb_type: the PMI8998 answers EAGAIN until it has
// detected the charger, and Go parked the read on its poller, waiting for
// the attribute to say it was ready, which sysfs never does (a FIFO with
// nothing in it stands in). The housekeeping now goes on; the screen
// lights at the plug and the toast waits until the charger is known.
func TestTheHousekeepingGoesOnWhileTheChargerIsDetected(t *testing.T) {
	sysTree(t)
	c := loopCore(t, t.TempDir())
	_ = c.onLoop(func() error {
		c.screenOff("test")
		return nil
	})
	root := sysTree(t)
	supply(t, root, "bq27411-0", map[string]string{"type": "Battery", "capacity": "100", "status": "Full"})
	d := supply(t, root, "pmi8998-charger", map[string]string{"type": "USB", "online": "1", "status": "Not charging"})
	fifo := filepath.Join(d, "usb_type")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("no FIFO:", err)
	}
	fd, err := syscall.Open(fifo, syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Before loopCore's cleanup, which needs the loop: closing the last
	// writer ends a read parked on it.
	t.Cleanup(func() { syscall.Close(fd) })
	type state struct {
		off   bool
		toast string
	}
	done := make(chan state, 1)
	go func() {
		_ = c.onLoop(func() error {
			c.expire(0)
			done <- state{c.ScreenOff(), chargerToast(c)}
			return nil
		})
	}()
	select {
	case s := <-done:
		if s.off || s.toast != "" {
			t.Fatalf("the charger still detected: screen off %v, toast %q (want on, none yet)", s.off, s.toast)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the housekeeping has not returned in 5 s: the loop is stuck reading usb_type")
	}
	syscall.Close(fd)
	os.Remove(fifo)
	supply(t, root, "pmi8998-charger", map[string]string{"usb_type": "Unknown SDP [DCP] CDP"})
	var toast string
	_ = c.onLoop(func() error {
		c.checkScreen()
		toast = chargerToast(c)
		return nil
	})
	if toast != tr.T("Fast charging") {
		t.Fatalf("the charger detected as a dedicated one: toast %q", toast)
	}
}

// A charger whose type never comes still gets its toast, chargeToastWait
// after the plug.
func TestTheChargersToastWaitsNoLongerThanItsTime(t *testing.T) {
	c := loopCore(t, t.TempDir())
	var toast string
	_ = c.onLoop(func() error {
		c.screenOff("test")
		c.powerOverride = &Power{Level: 50, Charging: true, Detecting: true}
		c.checkCharger()
		toast = chargerToast(c)
		return nil
	})
	if toast != "" {
		t.Fatalf("toast %q before the charger is known", toast)
	}
	_ = c.onLoop(func() error {
		c.screen.pluggedAt = time.Now().Add(-chargeToastWait)
		c.checkCharger()
		toast = chargerToast(c)
		return nil
	})
	if toast != tr.T("Charging") {
		t.Fatalf("toast %q after %s", toast, chargeToastWait)
	}
}

// The kernel's uevent for the charger has the Shell check it at once, not
// at the next housekeeping (every 5 s with the screen off).
func TestAChargerUeventChecksTheChargerAtOnce(t *testing.T) {
	root := sysTree(t)
	fajitaSupplies(t, root, false)
	var changed func()
	saved := watchSupplies
	watchSupplies = func(f func()) error {
		changed = f
		return nil
	}
	t.Cleanup(func() { watchSupplies = saved })
	c := loopCore(t, t.TempDir())
	_ = c.onLoop(func() error {
		c.watchPower(SKU{ID: "oneplus-fajita"})
		c.screenOff("test")
		return nil
	})
	if changed == nil {
		t.Fatal("no uevent watch on a phone with a battery")
	}
	fajitaSupplies(t, root, true)
	changed()
	var off bool
	var toast string
	_ = c.onLoop(func() error {
		off, toast = c.ScreenOff(), chargerToast(c)
		return nil
	})
	if off || toast != tr.T("Charging") {
		t.Fatalf("after the uevent: screen off %v, toast %q", off, toast)
	}
}
