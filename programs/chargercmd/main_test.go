package chargercmd

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal"
)

// The test binary is the renderer too: CHARGER_TEST_RENDERER names the
// file it writes every line it was sent to.
func TestMain(m *testing.M) {
	if log := os.Getenv("CHARGER_TEST_RENDERER"); log != "" {
		fakeRenderer(log, os.Getenv("CHARGER_TEST_SCRIPT"), os.Getenv("CHARGER_TEST_SYS"))
		return
	}
	os.Exit(m.Run())
}

// fakeRenderer speaks the protocol as phone-paint on a panel: ready with
// the power key and the panel's power, each "power" answered. What it
// does with the key follows the script:
//   - "hold": at the first frame reports the power key down 700 ms before
//     (as phone-paint with power_down after a wake), holds it once a frame
//     shows the hold, exits once a frame says "Starting…";
//   - "look": exits after the first frame;
//   - "low": holds the key at the first frame (a renderer that does not
//     report the key-down); once a frame says the start waits for the
//     level, the battery (in the fake sysfs) charges to 3%; exits once a
//     frame says "Starting…";
//   - "sleep": presses the key at the first frame (the screen goes off),
//     exits once the charger suspended (sysfs's power/state says mem);
//   - "warn": presses the key at the first frame (off) and again once the
//     panel is off (on); answers the first turning on with phone-paint's
//     warning, and exits at the second, writing to the log how long after
//     the panel went off again it was asked ({"t": "gap", "ms": …}).
//
// It exits after 20 s in any case.
func fakeRenderer(logPath, script, sys string) {
	logf, err := os.Create(logPath)
	if err != nil {
		os.Exit(3)
	}
	defer logf.Close()
	go func() {
		time.Sleep(20 * time.Second)
		os.Exit(0)
	}()
	if script == "sleep" {
		go func() {
			for {
				if raw, _ := os.ReadFile(filepath.Join(sys, "power", "state")); string(raw) == "mem" {
					os.Exit(0)
				}
				time.Sleep(20 * time.Millisecond)
			}
		}()
	}
	out := json.NewEncoder(os.Stdout)
	frames, ons, held := 0, 0, false
	var offAt time.Time
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		fmt.Fprintln(logf, sc.Text())
		var m struct {
			T    string `json:"t"`
			On   bool   `json:"on"`
			Idle struct {
				Hint string `json:"hint"`
			} `json:"idle"`
		}
		_ = json.Unmarshal(sc.Bytes(), &m)
		switch m.T {
		case "hello":
			_ = out.Encode(map[string]any{"t": "ready", "proto": "phone.frame/1.3", "features": []string{"kms", "keys", "power"}, "renderer": map[string]string{"name": "fake"}})
		case "power":
			answer := map[string]any{"t": "power", "on": m.On}
			if m.On {
				ons++
			}
			switch {
			case script == "warn" && m.On && ons == 1:
				answer["warn"] = "no page flip completed in 500 ms after the panel came on"
			case script == "warn" && m.On:
				fmt.Fprintf(logf, `{"t":"gap","ms":%d}`+"\n", time.Since(offAt).Milliseconds())
				return
			}
			_ = out.Encode(answer)
			if script == "warn" && !m.On {
				offAt = time.Now()
				if ons == 0 {
					_ = out.Encode(map[string]any{"t": "key", "key": "power", "text": "", "ms": 120})
				}
			}
		case "frame":
			frames++
			switch {
			case frames == 1 && script == "hold":
				_ = out.Encode(map[string]any{"t": "key", "key": "power", "text": "", "down": true, "ms": 700})
			case frames == 1:
				_ = out.Encode(map[string]any{"t": "key", "key": "power", "text": "", "long": script != "sleep" && script != "warn", "ms": 2000})
			}
			switch {
			case script == "look":
				return
			case script == "hold" && m.Idle.Hint == "Keep holding to start" && !held:
				held = true
				_ = out.Encode(map[string]any{"t": "key", "key": "power", "text": "", "long": true, "ms": 2000})
			case script == "low" && m.Idle.Hint == "Starting at 3%":
				_ = os.WriteFile(filepath.Join(sys, "class", "power_supply", "bq27411-0", "capacity"), []byte("3\n"), 0o644)
			case (script == "low" || script == "hold") && m.Idle.Hint == "Starting…":
				return
			}
		}
	}
}

// chargerRun is what a run of phone-charger left: its log, the frames
// it sent and its last status.
type chargerRun struct {
	log    string
	hello  string
	keys   string
	sent   []string
	frames []map[string]any
	status map[string]any
	sys    string
}

// lines is a frame's idle lines and hint, "|" between them.
func lines(f map[string]any) string {
	idle := f["idle"].(map[string]any)
	var out []string
	for _, l := range idle["lines"].([]any) {
		out = append(out, l.(string))
	}
	return strings.Join(append(out, idle["hint"].(string)), "|")
}

// runCharger runs phone-charger on a fake sysfs (the 6T's bq27411 with
// battery's attributes, its PMI8998 USB charger, an RTC, /sys/power with
// mem, a power key that wakes) and the fake renderer playing script; sku
// is sku.json's extra fields.
func runCharger(t *testing.T, script, sku string, battery map[string]string) chargerRun {
	t.Helper()
	dir := t.TempDir()
	saved := hal.SysRoot
	hal.SysRoot = filepath.Join(dir, "sys")
	t.Cleanup(func() { hal.SysRoot = saved })
	files := map[string]string{
		"class/power_supply/pmi8998/type":                "USB",
		"class/power_supply/pmi8998/online":              "1",
		"class/power_supply/pmi8998/usb_type":            "[SDP] DCP CDP",
		"class/power_supply/pmi8998/device/power/wakeup": "disabled",
		"class/rtc/rtc0/wakealarm":                       "",
		"class/input/input0/device/power/wakeup":         "enabled",
		"power/state":                                    "freeze mem",
		"power/wakeup_count":                             "42",
	}
	for f, v := range battery {
		files["class/power_supply/bq27411-0/"+f] = v
	}
	for f, v := range files {
		p := filepath.Join(hal.SysRoot, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	skuFile := filepath.Join(dir, "sku.json")
	if err := os.WriteFile(skuFile, []byte(`{"id":"test","device":"bar-t9","width":1080,"height":2180,"scale":4.5`+sku+`}`), 0o644); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "state")
	if err := os.MkdirAll(state, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "settings.json"), []byte(`{"language":"en","theme":"amber"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	sent := filepath.Join(dir, "sent.jsonl")
	t.Setenv("CHARGER_TEST_RENDERER", sent)
	t.Setenv("CHARGER_TEST_SCRIPT", script)
	t.Setenv("CHARGER_TEST_SYS", hal.SysRoot)
	status := filepath.Join(dir, "run", "charger")
	var log bytes.Buffer
	code := run([]string{"--sku", skuFile, "--renderer", exe, "--state-dir", state, "--status", status, "--dry-run"}, &log, dir)
	if code != 1 || !strings.Contains(log.String(), "the renderer exited") {
		t.Fatalf("run: %d, log:\n%s", code, log.String())
	}
	raw, err := os.ReadFile(sent)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Split(strings.TrimSpace(string(raw)), "\n")
	res := chargerRun{log: log.String(), hello: all[0], keys: all[1], sent: all, sys: hal.SysRoot}
	for _, l := range all[2:] {
		var f map[string]any
		if json.Unmarshal([]byte(l), &f) == nil && f["t"] == "frame" {
			res.frames = append(res.frames, f)
		}
	}
	raw, _ = os.ReadFile(status)
	if err := json.Unmarshal(raw, &res.status); err != nil {
		t.Fatalf("status %q: %v", raw, err)
	}
	return res
}

var charging64 = map[string]string{"type": "Battery", "capacity": "64", "status": "Charging"}

func TestRunStartsTheSystemOnAHold(t *testing.T) {
	r := runCharger(t, "hold", "", charging64)
	if !strings.Contains(r.log, "dry run: would reboot") {
		t.Errorf("no reboot on the hold; log:\n%s", r.log)
	}
	// Without "suspend" in sku.json (the emulator's), the Shell's no sleep.
	if !strings.Contains(r.log, "sleep: off (the board cannot be woken from suspend)") || r.status["sleep"] != "off: the board cannot be woken from suspend" {
		t.Errorf("sleep %v; log:\n%s", r.status["sleep"], r.log)
	}
	var hello struct {
		T, Proto string
		Device   struct{ ID string }
	}
	if err := json.Unmarshal([]byte(r.hello), &hello); err != nil || hello.T != "hello" || hello.Proto != "phone.frame/1" || hello.Device.ID != "bar-t9" {
		t.Errorf("hello %q", r.hello)
	}
	if r.keys != `{"power_down":true,"power_long":2000,"t":"keys"}` {
		t.Errorf("keys %q, want the power key's hold at 2000 ms and its key-down", r.keys)
	}
	if len(r.frames) < 3 {
		t.Fatalf("%d frames, want 3 or more: %v", len(r.frames), r.frames)
	}
	st := r.frames[0]["status"].(map[string]any)
	if st["battery"] != 64.0 || st["charging"] != true || r.frames[0]["theme"] != "amber" || lines(r.frames[0]) != "Charging, 64%|Hold the power key to start" {
		t.Errorf("first frame %v", r.frames[0])
	}
	// The key-down 700 ms before the read: the hold shows at once, at 35%.
	if l, p := lines(r.frames[1]), r.frames[1]["idle"].(map[string]any)["progress"]; l != "Charging, 64%|Keep holding to start" || p != 0.35 {
		t.Errorf("at the key-down: %q, progress %v", l, p)
	}
	last := r.frames[len(r.frames)-1]
	if l, p := lines(last), last["idle"].(map[string]any)["progress"]; l != "Charging, 64%|Starting…" || p != nil {
		t.Errorf("after the hold: %q, progress %v", l, p)
	}
	if !strings.Contains(r.log, "power key: down (700 ms before the renderer read it)") || !strings.Contains(r.log, "power key: held (2000 ms)") {
		t.Errorf("log:\n%s", r.log)
	}
	if r.status["leaving"] != "reboot" || r.status["level"] != 64.0 || r.status["screen"] != "on" || r.status["holding"] != false {
		t.Errorf("status %v", r.status)
	}
}

// The panel comes on with phone-paint's warning (no page flip after it
// came on: a command-mode DSI panel that did not come up after a suspend,
// as the Shell met on the 6T): the charger turns it off and on once more,
// the second time panelSettle after it went off, as the Shell does.
// Before, the charger lit the backlight over a dark panel.
func TestRunTurnsAWarnedPanelOffAndOn(t *testing.T) {
	r := runCharger(t, "warn", "", charging64)
	var powers, gap []string
	for _, l := range r.sent {
		switch {
		case strings.Contains(l, `"t":"power"`):
			powers = append(powers, l)
		case strings.Contains(l, `"t":"gap"`):
			gap = append(gap, l)
		}
	}
	want := []string{`{"on":false,"t":"power"}`, `{"on":true,"t":"power"}`, `{"on":false,"t":"power"}`, `{"on":true,"t":"power"}`}
	if strings.Join(powers, " ") != strings.Join(want, " ") {
		t.Errorf("asked %v, want %v", powers, want)
	}
	if !strings.Contains(r.log, "panel: on, but no page flip completed in 500 ms after the panel came on; turning it off and on again") {
		t.Errorf("log:\n%s", r.log)
	}
	var g struct{ Ms int64 }
	if len(gap) != 1 || json.Unmarshal([]byte(gap[0]), &g) != nil || g.Ms < panelSettle.Milliseconds() {
		t.Errorf("on again %v after the panel went off, want %s or more", gap, panelSettle)
	}
}

// The 6T's gauge full, with its current: the screen says Full and the
// current.
func TestRunShowsFullAndTheCurrent(t *testing.T) {
	r := runCharger(t, "look", "", map[string]string{"type": "Battery", "capacity": "100", "status": "Full", "capacity_level": "Full", "current_now": "120000"})
	if len(r.frames) != 1 || lines(r.frames[0]) != "Full|120 mA|Hold the power key to start" {
		t.Fatalf("frames %v", r.frames)
	}
	if r.status["status"] != "Full" || r.status["current_ua"] != 120000.0 {
		t.Errorf("status %v", r.status)
	}
}

// At 2% a hold waits; the battery at 3%, the system starts.
func TestRunLowBatteryStartsOnceCharged(t *testing.T) {
	r := runCharger(t, "low", "", map[string]string{"type": "Battery", "capacity": "2", "status": "Charging"})
	var seen []string
	for _, f := range r.frames {
		if l := lines(f); len(seen) == 0 || seen[len(seen)-1] != l {
			seen = append(seen, l)
		}
	}
	want := []string{
		"Charging, 2% - too low to start|Hold the power key to start",
		"Charging, 2% - too low to start|Starting at 3%",
		"Charging, 3%|Starting…",
	}
	if strings.Join(seen, "\n") != strings.Join(want, "\n") {
		t.Errorf("screens:\n%s\nwant:\n%s\nlog:\n%s", strings.Join(seen, "\n"), strings.Join(want, "\n"), r.log)
	}
	low := strings.Index(r.log, "battery at 2%: too low to start; starting at 3%")
	reboot := strings.Index(r.log, "dry run: would reboot")
	if low < 0 || reboot < low || !strings.Contains(r.log, "battery at 3%: starting") {
		t.Errorf("log:\n%s", r.log)
	}
}

// On a board that sleeps, the screen off: the phone suspends through
// /sys/power with the RTC set for the refresh, the charger made a wake
// source.
func TestRunSuspendsWithTheScreenOff(t *testing.T) {
	r := runCharger(t, "sleep", `,"suspend":true`, charging64)
	if !strings.Contains(r.log, "sleep: mem 5s after the screen goes off; woken by the power key, the RTC every 10m0s and the chargers pmi8998") {
		t.Errorf("no sleep at the start; log:\n%s", r.log)
	}
	if !strings.Contains(r.log, "sleep: mem until ") {
		t.Fatalf("never suspended; log:\n%s", r.log)
	}
	for f, want := range map[string]string{"power/state": "mem", "power/wakeup_count": "42", "class/rtc/rtc0/wakealarm": "0",
		"class/power_supply/pmi8998/device/power/wakeup": "enabled"} {
		if raw, _ := os.ReadFile(filepath.Join(r.sys, f)); string(raw) != want {
			t.Errorf("%s: %q, want %q", f, raw, want)
		}
	}
	if r.status["sleep"] != "mem" || r.status["screen"] != "off" || r.status["panel"] != "off" {
		t.Errorf("status %v", r.status)
	}
}
