package shell

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/devctl"
	"github.com/kario-os/kario/hal"
	"github.com/kario-os/kario/hal/powerlog"
	"github.com/kario-os/kario/push"
)

// writePowerLog writes recs as the Shell's power log in dir.
func writePowerLog(t *testing.T, dir string, recs ...powerlog.Record) {
	t.Helper()
	var buf bytes.Buffer
	for _, r := range recs {
		raw, _ := json.Marshal(r)
		buf.Write(append(raw, '\n'))
	}
	_ = os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, powerlog.Name), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeKernel points hal and the power log at a tree like the 6T's.
func fakeKernel(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	oldSys, oldProc := hal.SysRoot, powerlog.ProcRoot
	hal.SysRoot, powerlog.ProcRoot = filepath.Join(root, "sys"), filepath.Join(root, "proc")
	t.Cleanup(func() { hal.SysRoot, powerlog.ProcRoot = oldSys, oldProc })
	for p, b := range map[string]string{
		"proc/sys/kernel/random/boot_id":            "b",
		"proc/interrupts":                           "           CPU0\n167:          3  pmic_arb 3 Edge      pm8xxx_rtc_alarm\n",
		"sys/power/suspend_stats/success":           "40",
		"sys/power/suspend_stats/fail":              "1",
		"sys/power/mem_sleep":                       "[s2idle]",
		"sys/class/wakeup/wakeup0/name":             "alarmtimer.0.auto",
		"sys/class/wakeup/wakeup0/wakeup_count":     "38",
		"sys/class/wakeup/wakeup0/event_count":      "38",
		"sys/class/wakeup/wakeup0/active_time_ms":   "0",
		"sys/class/power_supply/bq27411-0/type":     "Battery",
		"sys/class/power_supply/bq27411-0/capacity": "71",
		"sys/class/power_supply/bq27411-0/status":   "Discharging",
		"sys/class/power_supply/bq27411-0/uevent":   "POWER_SUPPLY_NAME=bq27411-0\nPOWER_SUPPLY_CAPACITY=71",
	} {
		path := filepath.Join(root, p)
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(b+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// phone-dev standby-report: the tester's one command for a night. Root on
// a bring-up image gets it with developer mode off (another user and an
// image without phone-bringup do not); the text is the last hours of the
// power log hour by hour, the kernel's counters since boot, the budget
// where the SKU names a battery, and the Shell now, and the zip kept in
// the developer directory holds it with the logs, phone-powerlog report's
// tables and the kernel's files.
func TestDevStandbyReport(t *testing.T) {
	if !alone(t) {
		return
	}
	fakeKernel(t)
	c := loopCore(t, t.TempDir())
	me := uint32(os.Geteuid())
	bringupDir, rootUID = filepath.Join(t.TempDir(), "none"), me
	_, _, err := devFetch(c, devctl.Request{Op: devctl.OpStandbyReport})
	wantRefused(t, "a standby report on an image without phone-bringup", err, errDevModeOff)
	bringupDir, rootUID = t.TempDir(), me+1
	_, _, err = devFetch(c, devctl.Request{Op: devctl.OpStandbyReport})
	wantRefused(t, "a standby report for a user who is not root", err, errDevModeOff)
	rootUID = me

	now := time.Now()
	start := powerlog.Record{T: now.Add(-2 * time.Hour), Ev: powerlog.EvStart, Full: true, BootID: "b", V: map[string]int64{
		"screen": 0, "bat.pct": 80, "bat.uah": 2000000, "bat.ext": 0, "ws.alarmtimer.0.auto.wake": 0, "ws.alarmtimer.0.auto.ev": 0, powerlog.ShellPushes: 0}}
	writePowerLog(t, c.cfg.StateDir, start,
		powerlog.Record{T: now.Add(-2*time.Hour + time.Minute), Ev: powerlog.EvSuspend, Mono: 60_000, Boot: 60_000,
			V: map[string]int64{powerlog.ShellPushes: 1, powerlog.NetKey("com.example.chat", powerlog.NetPush): 1}},
		powerlog.Record{T: now.Add(-time.Hour + time.Minute), Ev: powerlog.EvResume, Mono: 61_000, Boot: 3_661_000,
			V: map[string]int64{"bat.pct": 79, "bat.uah": 1970000, "ws.alarmtimer.0.auto.wake": 1, "ws.alarmtimer.0.auto.ev": 1}})

	text, note, err := devFetch(c, devctl.Request{Op: devctl.OpStandbyReport, Hours: 3})
	if err != nil {
		t.Fatalf("a standby report for root on a bring-up image: %v", err)
	}
	sq := strings.Join(strings.Fields(string(text)), " ")
	for _, want := range []string{
		"Standby report: ", " (3.0 h)", "Suspended 1.0 h (98 % of the time logged): 1 wakes",
		"1 0 0 1.0 com.example.chat", "1 1.0 1 0.0 s RTC alarmtimer.0.auto",
		"Since boot (the kernel's counters at ", "suspend_stats 40 suspends, 1 failed", "battery 71 %",
		"The Shell now", "sleep: this phone does not suspend", "push: no connection to phone-pushd", "wake audit: ",
	} {
		if !strings.Contains(sq, want) {
			t.Errorf("the report lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(sq, "Budget:") {
		t.Errorf("a budget without a battery in the SKU:\n%s", text)
	}
	m := regexp.MustCompile(`^saved (.+) \((\d+) bytes\)$`).FindStringSubmatch(note)
	if m == nil {
		t.Fatalf("the note says %q, not where the zip was kept", note)
	}
	if dir, name := filepath.Split(m[1]); dir != c.devDir()+"/" || !regexp.MustCompile(`^standby-\d{8}-\d{6}(-\d+)?\.zip$`).MatchString(name) {
		t.Fatalf("kept as %s, not standby-<time>.zip in %s", m[1], c.devDir())
	}
	raw, err := os.ReadFile(m[1])
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(m[1]); st.Mode().Perm() != 0o600 {
		t.Errorf("%s: mode %v", m[1], st.Mode().Perm())
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("the kept report is no zip: %v", err)
	}
	files := map[string]string{}
	for _, f := range z.File {
		r, _ := f.Open()
		body, _ := io.ReadAll(r)
		r.Close()
		files[f.Name] = string(body)
	}
	for _, name := range []string{"README.txt", "standby.txt", "report.txt", "shell.json", "power.jsonl",
		"raw/interrupts", "raw/wakeup.txt", "raw/power.txt", "raw/power_supply.txt"} {
		if _, ok := files[name]; !ok {
			t.Errorf("no %s in %v", name, slices.Sorted(maps.Keys(files)))
		}
	}
	if files["standby.txt"] != string(text) {
		t.Error("standby.txt is not the text the reply had")
	}
	if !strings.Contains(files["report.txt"], "Suspends: 1 ") || !strings.Contains(files["raw/wakeup.txt"], "/sys/class/wakeup/wakeup0/wakeup_count:38") {
		t.Errorf("report.txt:\n%s\nraw/wakeup.txt:\n%s", files["report.txt"], files["raw/wakeup.txt"])
	}
	var shell map[string]any
	if err := json.Unmarshal([]byte(files["shell.json"]), &shell); err != nil || shell["sleeps"] != false {
		t.Errorf("shell.json: %v %s", err, files["shell.json"])
	}

	text, _, err = devFetch(c, devctl.Request{Op: devctl.OpStandbyReport})
	if err != nil || !strings.Contains(string(text), fmt.Sprintf(" (%d.0 h)", devctl.StandbyHours)) {
		t.Errorf("without hours: %v\n%s", err, text)
	}
	if n, _ := filepath.Glob(filepath.Join(c.devDir(), "standby-*.zip")); len(n) != 2 {
		t.Errorf("two reports, %d zips kept: %v", len(n), n)
	}

	// An SKU that names its battery gets the night measured against it,
	// before the Shell's part: 30 mAh in the 61 min 1 s with the screen
	// off is 29.50 mA, against the 6.93 mA a week of light use on 2500
	// mAh leaves.
	onLoopIn(t, c, "the SKU's battery", func() {
		c.cfg.SKU.ID, c.cfg.SKU.Battery = "ref-t9-qcm6490-4g", &powerlog.Battery{CapacityMAh: 2500, UseDays: 7}
	})
	text, _, err = devFetch(c, devctl.Request{Op: devctl.OpStandbyReport, Hours: 3})
	sq = strings.Join(strings.Fields(string(text)), " ")
	for _, want := range []string{
		"Budget: ref-t9-qcm6490-4g, 2500 mAh, light use 7 days",
		"standby current 29.50 mA (charge_now) 6.93 mA or less (light use 7 days) no",
		"suspended 98.3 % 99 % or more no",
		"At this rate: 3.2 days with only standby, 2.6 days of light use (light use 7 days)",
	} {
		if err != nil || !strings.Contains(sq, want) {
			t.Errorf("with the SKU's battery the report lacks %q (%v):\n%s", want, err, text)
		}
	}
	if strings.Index(sq, "Budget:") > strings.Index(sq, "The Shell now") {
		t.Errorf("the budget is not before the Shell's part:\n%s", text)
	}
}

// The Shell's own counters go into the power log: pushd's heartbeats and
// pushes, each installed app's network wakes (a push for it, data on its
// own connection that woke it, the system's wake for its heartbeat; not a
// heartbeat that rode another wake; no counter of its own for a push to
// an app id not installed, which the gateway names) and the wake audit's
// timers and events with the screen off, from its start. The resume's
// line has the suspend's (the Shell counts nothing while the phone
// sleeps), so it repeats none of them.
func TestPowerLogShellCounters(t *testing.T) {
	c := snapCore(t)
	s := &wokenSleeper{slept: make(chan struct{}, 1)}
	c.sleep.sys, c.sleep.allowed = s, true
	c.setupPowerLog()
	c.screenOff("timeout")
	c.wakes.due(time.Hour)
	c.wakes.event(nil)
	c.pushWindow(28 * time.Minute)
	c.pushMsg(push.Message{ID: "p1", App: "test.still", Title: "hi"})
	c.pushMsg(push.Message{ID: "p2", App: "com.example.gone", Title: "hi"})
	c.keepaliveUsed("com.example.chat", keepOwn)
	c.keepaliveUsed("com.example.mail", keepData)
	c.keepaliveUsed("com.example.mail", keepShared)
	c.screen.offAt = c.now().Add(-time.Minute)
	c.checkSleep()
	pumpUntil(t, c, func() bool { return len(s.slept) == 1 })
	pumpUntil(t, c, func() bool { return !c.sleep.going })
	recs := powerLines(t, c, 4)
	if recs[0].V[powerlog.ShellTimers] != 0 || recs[0].V[powerlog.ShellPushes] != 0 {
		t.Errorf("the start's line: %v", recs[0].V)
	}
	susp, res := recs[2], recs[3]
	if susp.Ev != powerlog.EvSuspend || res.Ev != powerlog.EvResume {
		t.Fatalf("lines %s %s", susp.Ev, res.Ev)
	}
	for k, want := range map[string]int64{
		powerlog.ShellBeats: 1, powerlog.ShellPushes: 2,
		powerlog.NetKey("test.still", powerlog.NetPush): 1, powerlog.NetKey("com.example.chat", powerlog.NetBeat): 1,
		powerlog.NetKey("com.example.mail", powerlog.NetData): 1,
	} {
		if got := susp.V[k]; got != want {
			t.Errorf("the suspend's line: %s = %d, want %d (%v)", k, got, want, susp.V)
		}
	}
	if susp.V[powerlog.ShellTimers] < 1 || susp.V[powerlog.ShellEvents] < 1 {
		t.Errorf("the suspend's line has no wake audit: %v", susp.V)
	}
	if _, ok := susp.V[powerlog.NetKey("com.example.mail", powerlog.NetBeat)]; ok {
		t.Error("a heartbeat that rode another wake counted as a wake")
	}
	if _, ok := susp.V[powerlog.NetKey("com.example.gone", powerlog.NetPush)]; ok {
		t.Error("a push for an app not installed has a counter of its own")
	}
	for k := range res.V {
		if strings.HasPrefix(k, "sh.") {
			t.Errorf("the resume's line repeats %s", k)
		}
	}
}
