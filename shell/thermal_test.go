package shell

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/svc"
)

// A zone goes up as soon as it reaches a limit, straight to the highest it
// reached, and down a level only thermalCoolBy under the limit it leaves.
func TestZoneLevel(t *testing.T) {
	bat := thermalLimits[thermalBattery]
	if bat != [3]float64{42, 47, 60} {
		t.Fatalf("the battery's limits %v: the steps below assume 42/47/60", bat)
	}
	l := thermalNormal
	for _, s := range []struct {
		c    float64
		want thermalLevel
	}{
		{30, thermalNormal}, {41.9, thermalNormal}, {42, thermalWarm}, {46.9, thermalWarm}, {47, thermalHot},
		{44.5, thermalHot}, {43.9, thermalWarm}, {39.5, thermalWarm}, {38.9, thermalNormal},
		{61, thermalCritical}, {58, thermalCritical}, {56.9, thermalHot}, {20, thermalNormal},
	} {
		if l = zoneLevel(s.c, bat, l); l != s.want {
			t.Fatalf("at %.1f: %s, want %s", s.c, l, s.want)
		}
	}
}

// The zones of the OnePlus 6T's kernel (sdm845.dtsi's node names, the
// bq27411's supply): the cores, the clusters and the GPU have kinds, the
// battery its own; the modem's, the memory's and the PMIC's are the
// kernel's alone.
func TestThermalKind(t *testing.T) {
	for typ, want := range map[string]string{
		"cpu0-thermal": thermalCPU, "cpu7-thermal": thermalCPU, "cluster1-thermal": thermalCPU,
		"gpu-top-thermal": thermalGPU, "gpu-bottom-thermal": thermalGPU,
		"bq27411-0": thermalBattery, "battery": thermalBattery, "skin-therm": thermalSkin,
		"aoss0-thermal": "", "q6-modem-thermal": "", "mem-thermal": "", "wlan-thermal": "", "camera-thermal": "",
		"video-thermal": "", "modem-thermal": "", "pm8998-thermal": "", "pmi8998-charger": "",
	} {
		if got := thermalKind(typ); got != want {
			t.Errorf("%s: kind %q, want %q", typ, got, want)
		}
	}
}

// writeZones lays out zones as sysfs has them under root: type and temp
// (millidegrees, or anything that is not a number).
func writeZones(t *testing.T, root string, zones ...[2]string) {
	t.Helper()
	for i, z := range zones {
		dir := filepath.Join(root, "thermal_zone"+string(rune('0'+i)))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string]string{"type": z[0] + "\n", "temp": z[1] + "\n"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// Zones of a kind are read in degrees, one whose temperature does not
// read as Failed; the others are left out.
func TestReadZones(t *testing.T) {
	root := t.TempDir()
	writeZones(t, root, [2]string{"cpu0-thermal", "45200"}, [2]string{"modem-thermal", "88000"},
		[2]string{"gpu-top-thermal", "-"}, [2]string{"bq27411-0", "31000"})
	got := readZones(root)
	want := []thermalZone{{"thermal_zone0", "cpu0-thermal", thermalCPU, 45.2, false},
		{"thermal_zone2", "gpu-top-thermal", thermalGPU, 0, true}, {"thermal_zone3", "bq27411-0", thermalBattery, 31, false}}
	if !slices.Equal(got, want) {
		t.Fatalf("read %+v, want %+v", got, want)
	}
	if readZones(filepath.Join(root, "none")) != nil {
		t.Fatal("zones where there are none")
	}
}

// A zone whose temperature answers EAGAIN (a driver not ready; a FIFO
// with nothing in it stands in, as for the charger's usb_type) reads as
// Failed at once. The old read (os.ReadFile) parked on Go's poller for
// good, and with it the read's busy: the Shell read no zone again.
func TestReadZonesTakesATemperatureAnsweringEAGAIN(t *testing.T) {
	root := t.TempDir()
	writeZones(t, root, [2]string{"cpu0-thermal", "45200"}, [2]string{"bq27411-0", "31000"})
	temp := filepath.Join(root, "thermal_zone1", "temp")
	if err := os.Remove(temp); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(temp, 0o600); err != nil {
		t.Skip("no FIFO:", err)
	}
	fd, err := syscall.Open(temp, syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Closing the last writer ends a read parked on it.
	t.Cleanup(func() { syscall.Close(fd) })
	done := make(chan []thermalZone, 1)
	go func() { done <- readZones(root) }()
	select {
	case got := <-done:
		want := []thermalZone{{"thermal_zone0", "cpu0-thermal", thermalCPU, 45.2, false}, {"thermal_zone1", "bq27411-0", thermalBattery, 0, true}}
		if !slices.Equal(got, want) {
			t.Fatalf("read %+v, want %+v", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the zones' read has not returned in 2 s: it waits on a temperature answering EAGAIN")
	}
}

// The zones are read off the loop, at most once each thermalEvery; a read
// begun before the zones changed (a test's, the phone's own again) is not
// taken.
func TestThermalReadsOffTheLoop(t *testing.T) {
	c := snapCore(t)
	if err := c.SetThermal("cpu0-thermal", 50); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.thermal.root, "thermal_zone0", "temp"), []byte("91000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.thermal.at = time.Time{}
	c.checkThermal()
	pumpUntil(t, c, func() bool { return !c.thermal.busy })
	if c.ThermalLevel() != "hot" {
		t.Fatalf("level %s after the read, want hot", c.ThermalLevel())
	}
	c.checkThermal()
	if c.thermal.busy {
		t.Fatal("read again within thermalEvery")
	}
	c.thermal.at = time.Time{}
	c.checkThermal()
	c.ThermalReal()
	if err := c.SetThermal("cpu0-thermal", 50); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, c, func() bool { return !c.thermal.busy })
	if c.ThermalLevel() != "normal" {
		t.Fatalf("level %s: the read begun before the zones changed was taken", c.ThermalLevel())
	}
}

// With the screen off at normal the zones are read every thermalOffEvery,
// not with each housekeeping turn; a warm phone is read every
// thermalEvery, the screen off or not. Before, every 5 s with the screen
// off: a goroutine and a loop event each, on the 6T an I2C read of the
// fuel gauge.
func TestThermalScreenOffReadsLess(t *testing.T) {
	c := snapCore(t)
	if err := c.SetThermal("bq27411-0", 30); err != nil {
		t.Fatal(err)
	}
	c.screenOff("power key")
	read := func(ago time.Duration) bool {
		c.thermal.at = time.Now().Add(-ago)
		c.checkThermal()
		busy := c.thermal.busy
		pumpUntil(t, c, func() bool { return !c.thermal.busy })
		return busy
	}
	if read(thermalEvery + time.Second) {
		t.Fatalf("read %s after the last with the screen off at normal", thermalEvery+time.Second)
	}
	if !read(thermalOffEvery) {
		t.Fatalf("not read %s after the last with the screen off", thermalOffEvery)
	}
	if err := c.SetThermal("bq27411-0", 43); err != nil || c.ThermalLevel() != "warm" {
		t.Fatalf("level %s, %v", c.ThermalLevel(), err)
	}
	if !read(thermalEvery) {
		t.Fatalf("a warm phone with the screen off not read %s after the last", thermalEvery)
	}
	if err := c.SetThermal("bq27411-0", 30); err != nil {
		t.Fatal(err)
	}
	c.Wake("key")
	if !read(thermalEvery) {
		t.Fatalf("the screen on: not read %s after the last", thermalEvery)
	}
}

func battery(c float64) []thermalZone {
	return []thermalZone{{Name: "thermal_zone0", Type: "bq27411-0", Kind: thermalBattery, C: c}}
}

// Warm, a key or a touch boosts nothing, and the boost in force ends;
// cooled, they boost again. Before, nothing looked at the heat.
func TestThermalWarmStopsTheBoost(t *testing.T) {
	bt := newBoostTest(t, "calc")
	c := bt.c
	c.fg = bt.app("calc")
	c.boostFront(nil)
	c.displayInput()
	bt.want("a key", bt.floors("calc"), "40", "40")
	c.thermalRead(battery(43))
	bt.want("warm", bt.floors("calc"), "0", "0")
	c.displayInput()
	bt.want("a key while warm", bt.floors("calc"), "0", "0")
	c.thermalRead(battery(38))
	c.displayInput()
	bt.want("a key once cooled", bt.floors("calc"), "40", "40")
}

// Warm, an app's job out of the front and the contacts sync wait, as under
// the battery saver; the family check and the app in front's job run.
// Cooled, what waited runs.
func TestThermalWarmHoldsJobs(t *testing.T) {
	c, _ := saverCore(t)
	now := c.now()
	c.jobs = []*job{
		{App: "com.example.mail", ID: "sync", Every: 15, Next: now.Add(-time.Hour)},
		{App: "com.example.news", ID: "fetch", Every: 15, Next: now.Add(-time.Hour)},
		{App: systemJob, ID: accountJob, Every: 60, Next: now.Add(-2 * time.Hour)},
		{App: systemJob, ID: familyJob, Every: 60, Next: now.Add(-2 * time.Hour)},
	}
	c.thermalRead(battery(43))
	c.fg = &App{M: &Manifest{ID: "com.example.news"}}
	c.runJobs()
	c.fg = nil
	for _, j := range []struct {
		app, id string
		runs    int
	}{{"com.example.mail", "sync", 0}, {"com.example.news", "fetch", 1}, {systemJob, accountJob, 0}, {systemJob, familyJob, 1}} {
		if runs, _ := c.JobRuns(j.app, j.id); runs != j.runs {
			t.Errorf("%s %s: %d runs while warm, want %d", j.app, j.id, runs, j.runs)
		}
	}
	if why := c.JobHeld("com.example.mail", "sync"); why != "the phone is warm" {
		t.Errorf("held for %q", why)
	}
	c.thermalRead(battery(38))
	for _, j := range [][2]string{{"com.example.mail", "sync"}, {systemJob, accountJob}} {
		if runs, _ := c.JobRuns(j[0], j[1]); runs != 1 {
			t.Errorf("%s %s once cooled: %d runs", j[0], j[1], runs)
		}
	}
}

// Hot, the renderer is told 30 frames a second at most (a new renderer
// too), displayd the standard rate at most, the backlight is a fifth
// lower and a toast says so once; under the hot limit but not by
// thermalCoolBy nothing changes; warm again, all of it is lifted.
func TestThermalHot(t *testing.T) {
	dt := newDisplayTest(t)
	c := dt.c
	r, w := io.Pipe()
	c.gui = &GUI{c: c, in: w, info: RendererInfo{Features: []string{"fps"}}}
	lines := make(chan string, 16)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			if err != nil {
				return
			}
			for _, l := range strings.Split(strings.TrimSpace(string(buf[:n])), "\n") {
				lines <- l
			}
		}
	}()
	got := func() string {
		t.Helper()
		var l string
		dt.pump("a line to the renderer", func() bool {
			select {
			case l = <-lines:
				return true
			default:
				return false
			}
		})
		return l
	}
	var toasts []string
	c.onToast = func(s string) { toasts = append(toasts, s) }
	set := c.level()

	if err := c.SetThermal("gpu-top-thermal", 91); err != nil {
		t.Fatal(err)
	}
	if l := got(); c.ThermalLevel() != "hot" || l != `{"max":30,"t":"fps"}` {
		t.Fatalf("level %s, the renderer got %s", c.ThermalLevel(), l)
	}
	dt.wait(svc.DisplayCap, `"source":"heat"`, `"hz":60`)
	if l := c.level(); l != set*4/5 {
		t.Errorf("backlight %d%% while hot, want %d%%", l, set*4/5)
	}
	if len(toasts) != 1 || toasts[0] != tr.T("Phone is hot: slowing down to cool") {
		t.Errorf("toasts %q", toasts)
	}
	if r := c.thermalReport(); r["level"] != "hot" || r["fps"] != 30 || r["refresh_cap"] != 60 {
		t.Errorf("report %v", r)
	}

	c.displayRenderer()
	if l := got(); l != `{"max":30,"t":"fps"}` {
		t.Fatalf("a new renderer got %s", l)
	}
	dt.d.reset()
	if err := c.SetThermal("gpu-top-thermal", 88); err != nil {
		t.Fatal(err)
	}
	if c.ThermalLevel() != "hot" || len(toasts) != 1 || len(lines) > 0 {
		t.Fatalf("2 degrees under the hot limit: level %s, toasts %q, %d lines to the renderer", c.ThermalLevel(), toasts, len(lines))
	}

	if err := c.SetThermal("gpu-top-thermal", 86); err != nil {
		t.Fatal(err)
	}
	if l := got(); c.ThermalLevel() != "warm" || l != `{"max":0,"t":"fps"}` {
		t.Fatalf("level %s, the renderer got %s", c.ThermalLevel(), l)
	}
	dt.wait(svc.DisplayCap, `"source":"heat"`, `"hz":0`)
	if l := c.level(); l != set {
		t.Errorf("backlight %d%% once warm, want %d%%", l, set)
	}
}

// Critical: a notice on a lit screen; cooled before thermalOffAfter, the
// phone stays on; still critical after it, simulated zones power nothing
// off and the phone's own do (here, on no phone, the Shell only says so;
// their jump from 30 to 61 counts with the read after it).
func TestThermalCritical(t *testing.T) {
	c, logged := saverCore(t)
	if err := c.SetThermal("bq27411-0", 61); err != nil {
		t.Fatal(err)
	}
	if c.ThermalLevel() != "critical" || c.banner == nil || c.banner.title != tr.T("Phone too hot") {
		t.Fatalf("level %s, banner %+v", c.ThermalLevel(), c.banner)
	}
	if left := time.Until(c.thermal.offAt); left <= thermalOffAfter-time.Second || left > thermalOffAfter {
		t.Fatalf("powering off in %s", left)
	}
	if err := c.SetThermal("bq27411-0", 50); err != nil {
		t.Fatal(err)
	}
	if c.ThermalLevel() != "hot" || c.banner != nil || !c.thermal.offAt.IsZero() || !strings.Contains(logged.String(), "not powering off") {
		t.Fatalf("cooled: level %s, banner %+v, off at %v", c.ThermalLevel(), c.banner, c.thermal.offAt)
	}

	if err := c.SetThermal("bq27411-0", 61); err != nil {
		t.Fatal(err)
	}
	c.thermal.offAt = time.Now().Add(-time.Millisecond)
	if err := c.SetThermal("bq27411-0", 61); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logged.String(), "simulated zones power nothing off") || strings.Contains(logged.String(), "power: poweroff") {
		t.Fatalf("simulated zones: %s", logged.String())
	}

	c.ThermalReal()
	c.thermalRead(battery(30))
	c.thermalRead(battery(61))
	c.thermalRead(battery(61))
	if c.ThermalLevel() != "critical" || strings.Contains(logged.String(), "power: poweroff") {
		t.Fatalf("level %s; powered off at once: %s", c.ThermalLevel(), logged.String())
	}
	c.thermal.offAt = time.Now().Add(-time.Millisecond)
	c.thermalRead(battery(61))
	if !strings.Contains(logged.String(), "power: poweroff skipped (not a phone)") {
		t.Fatalf("the phone's own zones critical past the notice: %s", logged.String())
	}
}

// A read no zone can have (a fuel gauge not calibrated, the wrong unit, an
// 8-bit 255, the kernel's invalid -274) is logged once and does not
// count: a zone read nothing else sets no level, so it never powers the
// phone off, and the other zones still count. Before, a battery stuck at
// 6553.5 C was critical and powered the phone off 10 s later, at every
// boot.
func TestThermalFaultIsNoLevel(t *testing.T) {
	c, logged := saverCore(t)
	c.ThermalReal()
	for _, deg := range []float64{6553.5, 6553.5, -274, 151, 255} {
		c.thermalRead(battery(deg))
		if c.ThermalLevel() != "normal" || !c.thermal.offAt.IsZero() {
			t.Fatalf("at %.1f C: level %s, powering off at %v", deg, c.ThermalLevel(), c.thermal.offAt)
		}
	}
	if n := strings.Count(logged.String(), "not a temperature"); n != 1 {
		t.Fatalf("the fault logged %d times: %s", n, logged.String())
	}
	c.thermalRead(append(battery(6553.5), thermalZone{Name: "thermal_zone1", Type: "cpu0-thermal", Kind: thermalCPU, C: 91}))
	if c.ThermalLevel() != "hot" {
		t.Fatalf("with a good zone beside the fault: level %s, want hot", c.ThermalLevel())
	}
	c.thermalRead(battery(60))
	if c.ThermalLevel() != "critical" {
		t.Fatalf("the battery back at 60 C: level %s, want critical", c.ThermalLevel())
	}
	c.thermalRead(battery(30))
	c.thermalRead(battery(30))
}

// tsens hands a failed register read up as the temperature, a negative
// errno in millidegrees (get_temp_tsens_valid): -EIO, -EINVAL and
// -ETIMEDOUT read -0.005, -0.022 and -0.11 C. They are faults: a hot core
// stays hot, logged once, the read in the dump; a whole tenth under zero
// is a reading. Before, the core read as cold, and its next read brought
// the hot toast again.
func TestThermalTsensErrnoIsAFault(t *testing.T) {
	c, logged := saverCore(t)
	c.ThermalReal()
	var toasts []string
	c.onToast = func(s string) { toasts = append(toasts, s) }
	cpu := func(deg float64) []thermalZone {
		return []thermalZone{{Name: "thermal_zone1", Type: "cpu0-thermal", Kind: thermalCPU, C: deg}}
	}
	zone := func(typ string) map[string]any {
		z, _ := c.thermalReport()["zones"].(map[string]any)[typ].(map[string]any)
		return z
	}
	c.thermalRead(cpu(91))
	for _, deg := range []float64{-0.005, -0.022, -0.11} {
		c.thermalRead(cpu(deg))
		if z := zone("cpu0-thermal"); c.ThermalLevel() != "hot" || z["c"] != 91.0 || z["read"] != deg {
			t.Fatalf("at %g C: level %s, dump %v", deg, c.ThermalLevel(), z)
		}
	}
	c.thermalRead(cpu(91))
	if n := strings.Count(logged.String(), "not a temperature"); n != 1 || len(toasts) != 1 {
		t.Fatalf("the fault logged %d times, %d toasts: %s", n, len(toasts), logged.String())
	}
	c.thermalRead(append(cpu(91), thermalZone{Name: "thermal_zone2", Type: "cpu1-thermal", Kind: thermalCPU, C: -0.1}))
	if z := zone("cpu1-thermal"); z["c"] != -0.1 || z["read"] != nil {
		t.Fatalf("a core at -0.1 C: %v", z)
	}
}

// The phone's own zones: a read more than 20 degrees from the zone's last
// (a fuel gauge's word wrong over I2C) neither sets a level nor takes one
// away; it counts once the next read agrees, past 20 degrees on the same
// side, so a real rise or fall waits a read. A fault between them is no
// agreeing read; within 20 degrees a read counts at once, and simulated
// zones as they are set. Before, one battery read of 61 C was critical at
// once: the screen lit with the power-off notice.
func TestThermalJumpWaitsForTheNextRead(t *testing.T) {
	c, logged := saverCore(t)
	c.ThermalReal()
	step := func(deg float64, want string) {
		t.Helper()
		c.thermalRead(battery(deg))
		if c.ThermalLevel() != want {
			t.Fatalf("at %g C: level %s, want %s", deg, c.ThermalLevel(), want)
		}
	}
	step(30, "normal")
	step(61, "normal")
	if c.banner != nil || !c.thermal.offAt.IsZero() || !strings.Contains(logged.String(), "went from 30.0 to 61.0 C in one read") {
		t.Fatalf("one wrong read: banner %+v, off at %v", c.banner, c.thermal.offAt)
	}
	if z := c.thermalReport()["zones"].(map[string]any)["bq27411-0"].(map[string]any); z["c"] != 30.0 || z["read"] != 61.0 {
		t.Fatalf("dump %v", z)
	}
	step(31, "normal")
	step(55, "normal")
	step(61, "critical")
	if c.thermal.offAt.IsZero() {
		t.Fatal("critical, not powering off")
	}
	step(30, "critical")
	step(29, "normal")
	step(48, "hot")
	step(25, "hot")
	step(6553.5, "hot")
	step(26, "hot")
	step(26, "normal")

	if err := c.SetThermal("bq27411-0", 30); err != nil {
		t.Fatal(err)
	}
	if err := c.SetThermal("bq27411-0", 61); err != nil || c.ThermalLevel() != "critical" {
		t.Fatalf("simulated: level %s (%v)", c.ThermalLevel(), err)
	}
	if err := c.SetThermal("bq27411-0", 30); err != nil || c.ThermalLevel() != "normal" {
		t.Fatalf("simulated: level %s (%v)", c.ThermalLevel(), err)
	}
	c.ThermalReal()
}

// gaugeAt lays the 6T's battery zone out under root with temp (millidegrees;
// "" a read that fails, as bq27xxx's on an I2C error) and reads the zones.
func gaugeAt(t *testing.T, c *Core, root, temp string) {
	t.Helper()
	writeZones(t, root, [2]string{"bq27411-0", temp})
	c.thermalRead(readZones(root))
}

// A read that fails (the bq27411's I2C error fails the sysfs read) leaves
// the zone at its last read that counted: a critical's power-off keeps
// its time and its notice, and the log does not name the zones again; at
// that time a failed read powers the phone off too. Before, the zone was
// left out of the read: the phone was normal, and the next read started
// the 10 seconds again.
func TestThermalFailedReadKeepsTheCountdown(t *testing.T) {
	c, logged := saverCore(t)
	c.ThermalReal()
	root := t.TempDir()
	gaugeAt(t, c, root, "55000")
	gaugeAt(t, c, root, "61000")
	off, notice := c.thermal.offAt, c.banner
	if c.ThermalLevel() != "critical" || off.IsZero() || notice == nil {
		t.Fatalf("level %s, off at %v, banner %+v", c.ThermalLevel(), off, notice)
	}
	for _, temp := range []string{"", "61000", ""} {
		gaugeAt(t, c, root, temp)
		if c.ThermalLevel() != "critical" || !c.thermal.offAt.Equal(off) || c.banner != notice {
			t.Fatalf("after a read of %q: level %s, off at %v (was %v), banner %+v", temp, c.ThermalLevel(), c.thermal.offAt, off, c.banner)
		}
	}
	if s := logged.String(); strings.Contains(s, "not powering off") || strings.Count(s, "thermal: watching") != 1 {
		t.Fatalf("log: %s", s)
	}
	c.thermal.offAt = time.Now().Add(-time.Millisecond)
	gaugeAt(t, c, root, "")
	if !strings.Contains(logged.String(), "power: poweroff skipped (not a phone)") {
		t.Fatalf("a failed read past the notice: %s", logged.String())
	}
}

// The third failed read since the zone's last that counted leaves the
// zone out, logged once, until a read counts: a critical's power-off is
// called off. Left out, a read that does not count (a jump) does not
// hold the zone at its last either, and a failed read between a jump and
// the read after it is no agreeing read. A zone that never read sets no
// level; the dump has a held zone's failed reads.
func TestThermalFailedReadsLeaveTheZoneOut(t *testing.T) {
	c, logged := saverCore(t)
	c.ThermalReal()
	root := t.TempDir()
	step := func(temp, want string) {
		t.Helper()
		gaugeAt(t, c, root, temp)
		if c.ThermalLevel() != want {
			t.Fatalf("after a read of %q: level %s, want %s", temp, c.ThermalLevel(), want)
		}
	}
	zone := func() map[string]any {
		z, _ := c.thermalReport()["zones"].(map[string]any)["bq27411-0"].(map[string]any)
		return z
	}
	left := func(want int) {
		t.Helper()
		if n := strings.Count(logged.String(), "bq27411-0 (battery) did not read 3 times: left out until a read counts"); n != want {
			t.Fatalf("left out %d times, want %d: %s", n, want, logged.String())
		}
	}
	for range 4 {
		step("", "normal")
	}
	left(1)
	step("48000", "hot")
	step("", "hot")
	step("", "hot")
	if z := zone(); z["c"] != 48.0 || z["failed"] != 2 || z["read"] != nil {
		t.Fatalf("held: dump %v", z)
	}
	step("", "normal")
	step("", "normal")
	if z := zone(); z != nil {
		t.Fatalf("left out: dump %v", z)
	}
	left(2)
	step("70000", "normal")
	step("", "normal")
	step("70000", "normal")
	step("70000", "critical")
	if zone()["failed"] != nil || c.thermal.offAt.IsZero() {
		t.Fatalf("counted again: dump %v, off at %v", zone(), c.thermal.offAt)
	}
	step("", "critical")
	step("", "critical")
	step("", "normal")
	if c.banner != nil || !c.thermal.offAt.IsZero() || !strings.Contains(logged.String(), "not powering off") {
		t.Fatalf("left out while critical: banner %+v, off at %v", c.banner, c.thermal.offAt)
	}
	left(3)
}

// Warm, the automatic system update neither checks nor downloads, an hour
// later neither; it checks and installs in the tick after the phone
// cools, not autoUpdateRetry after it last looked, as after the battery
// saver. Before, a warm phone checked and downloaded.
func TestThermalWarmHoldsAutoUpdate(t *testing.T) {
	var checks, downloads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/phone.raucb" {
			downloads.Add(1)
			fmt.Fprint(w, "the bundle")
			return
		}
		checks.Add(1)
		fmt.Fprint(w, `{"version":"9.0.0","url":"phone.raucb"}`)
	}))
	defer srv.Close()
	c := updateCore(t, "true")
	c.cfg.UpdateURL, c.settings.AutoSystemUpdate = srv.URL, true
	c.update.unmetered = func(then func(bool)) { then(true) }
	c.update.install = func(url string, _ func(string)) (string, error) {
		if resp, err := http.Get(url); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
		return "", os.WriteFile(filepath.Join(c.update.slots, "boot"), []byte("slot=b\ngood=a\ntries=3\nbooted=a\n"), 0o644)
	}
	c.thermalRead(battery(43))
	for _, skew := range []time.Duration{0, autoUpdateRetry} {
		c.SetClockSkew(skew)
		c.updateTick()
		pumpUntil(t, c, func() bool { return !c.update.auto.busy })
	}
	if checks.Load() != 0 || downloads.Load() != 0 || c.update.state != "idle" || c.update.auto.last != "not now: the phone is warm" {
		t.Fatalf("warm: %d checks, %d downloads, %s, %q", checks.Load(), downloads.Load(), c.update.state, c.update.auto.last)
	}
	c.thermalRead(battery(38))
	c.updateTick()
	pumpUntil(t, c, func() bool { return c.update.state == "installed" })
	if checks.Load() != 1 || downloads.Load() != 1 || !c.updateStatus().Automatic {
		t.Fatalf("cooled: %d checks, %d downloads", checks.Load(), downloads.Load())
	}
}

// An automatic install the phone turns warm during stops where it goes on
// from, paused, and Settings says it waits for the phone to cool; it
// stays paused while warm and goes on in the tick after it cools, the
// incremental bundle resuming. Before, it went on installing.
func TestThermalWarmPausesAutoInstall(t *testing.T) {
	c := updateCore(t, filepath.Join(t.TempDir(), "rauc"))
	c.settings.AutoSystemUpdate, c.cfg.UpdateURL = true, "http://x"
	c.update.unmetered = func(then func(bool)) { then(true) }
	calls, _ := stoppableRauc(t, c, false)
	c.update.offer = &updateOffer{Version: "0.8.0", URL: "http://x/full.raucb", Delta: &updateDelta{From: "0.7.0", URL: "http://x/delta.raucb"}}
	c.startInstall(nil)
	c.updateTick()
	c.thermalRead(battery(43))
	c.updateTick()
	pumpUntil(t, c, func() bool { return c.update.state != "installing" })
	st := c.updateStatus()
	if c.update.paused != "the phone is warm" || st.PausedByUser || st.Available == nil ||
		st.Paused != tr.T("The automatic update is paused while the phone is warm; it goes on once it cools down") {
		t.Fatalf("warm: %+v (paused %q)", st, c.update.paused)
	}
	c.SetClockSkew(autoPauseCheck)
	c.updateTick()
	pumpUntil(t, c, func() bool { return !c.update.auto.busy })
	if c.update.state != "idle" || c.update.paused != "the phone is warm" {
		t.Fatalf("went on while warm: %s, %q", c.update.state, c.update.paused)
	}
	c.thermalRead(battery(38))
	c.updateTick()
	pumpUntil(t, c, func() bool { return c.update.state == "installed" })
	raw, _ := os.ReadFile(calls)
	if ran := strings.Fields(string(raw)); len(ran) != 2 || path.Base(ran[0]) != "delta.raucb" || path.Base(ran[1]) != "delta.raucb" {
		t.Fatalf("rauc ran for %q", raw)
	}
}

// Photo grids: warm, as under the battery saver, the loader makes the
// thumbnails the frame shows and none ahead of the focus; cooled, the
// next frame has those ahead made too. Before, a warm phone made them.
func TestThermalWarmHoldsThumbnailsAhead(t *testing.T) {
	c := loopCore(t, t.TempDir())
	grid := photoGrid(t, c, 3*30)
	kept := func() int {
		c.thumbs.mu.Lock()
		defer c.thumbs.mu.Unlock()
		return len(c.thumbs.kept)
	}
	if err := c.onLoop(func() error { return c.SetThermal("bq27411-0", 43) }); err != nil {
		t.Fatal(err)
	}
	frameNow(c, func() { c.sys.stack = append(c.sys.stack, grid) })
	have, shown := gridPixels(settledFrame(t, c))
	if have != shown || kept() != shown {
		t.Fatalf("warm: %d of %d shown tiles with pixels, %d made", have, shown, kept())
	}
	if err := c.onLoop(func() error { return c.SetThermal("bq27411-0", 38) }); err != nil {
		t.Fatal(err)
	}
	settledFrame(t, c)
	if n := kept(); n != shown+3*aheadRows {
		t.Fatalf("cooled: %d made, want %d shown and %d ahead", n, shown, 3*aheadRows)
	}
	_ = c.onLoop(func() error { c.ThermalReal(); return nil })
}

// The script's "thermal fps" checks what a renderer with "fps" was told,
// and the Shell's cap for one without it (the text renderer, told
// nothing). Before, it waited for a cap the text renderer never got.
func TestThermalFPSStep(t *testing.T) {
	c, _ := saverCore(t)
	r := &Runner{C: c, Out: io.Discard}
	if err := r.thermalStep("bq27411-0 48"); err != nil {
		t.Fatal(err)
	}
	if err := r.thermalStep("fps 30 100"); err != nil {
		t.Fatalf("no renderer with fps, hot: %v", err)
	}
	c.gui = &GUI{c: c, in: nopWriter{}, info: RendererInfo{Features: []string{"fps"}}}
	if err := r.thermalStep("fps 30 100"); err == nil {
		t.Fatal("a renderer with fps that was told nothing passed")
	}
	c.thermalRenderer()
	if err := r.thermalStep("fps 30 100"); err != nil {
		t.Fatalf("told: %v", err)
	}
	c.ThermalReal()
}

// The log names the zones watched, and says when there are none.
func TestThermalLogsTheZones(t *testing.T) {
	c := &Core{ev: make(chan func(), 8)}
	var out strings.Builder
	c.log = log.New(&out, "", 0)
	c.thermalWatched(nil)
	c.thermalWatched(nil)
	c.thermalWatched(battery(30))
	if s := out.String(); strings.Count(s, "no zone") != 1 || !strings.Contains(s, "watching bq27411-0 (battery)") {
		t.Fatalf("logged %q", s)
	}
}
