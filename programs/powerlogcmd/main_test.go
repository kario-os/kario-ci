package powerlogcmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/powerlog"
)

func writeLog(t *testing.T, path string, recs ...powerlog.Record) {
	t.Helper()
	var buf bytes.Buffer
	for _, r := range recs {
		raw, _ := json.Marshal(r)
		buf.Write(append(raw, '\n'))
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// report reads the state directory's log, the kept one first, and keeps
// to -since.
func TestReport(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 11, 28, 23, 0, 0, 0, time.Local)
	rec := func(min int, ev string, mono, boot int64, v map[string]int64) powerlog.Record {
		return powerlog.Record{T: t0.Add(time.Duration(min) * time.Minute), Ev: ev, Mono: mono, Boot: boot, V: v}
	}
	first := rec(0, powerlog.EvStart, 0, 0, map[string]int64{"screen": 0, "bat.pct": 90, "bat.uah": 2000000, "bat.full_uah": 2700000})
	first.Full, first.BootID = true, "b"
	writeLog(t, filepath.Join(dir, powerlog.Name+".1"), first, rec(1, powerlog.EvSuspend, 60_000, 60_000, nil))
	writeLog(t, filepath.Join(dir, powerlog.Name),
		rec(61, powerlog.EvResume, 61_000, 3_661_000, map[string]int64{"bat.uah": 1980000, "ws.alarmtimer.wake": 1}),
		rec(62, powerlog.EvSuspend, 71_000, 3_671_000, nil),
		rec(122, powerlog.EvResume, 72_000, 7_272_000, map[string]int64{"bat.uah": 1960000, "bat.pct": 89}))

	var out, errOut bytes.Buffer
	if code := run([]string{"report", "-state-dir", dir}, &out, &errOut, t0.Add(3*time.Hour)); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !regexp.MustCompile(`Suspends: 2 `).MatchString(out.String()) || !strings.Contains(out.String(), "90 % to 89 %") {
		t.Errorf("report:\n%s", out.String())
	}
	out.Reset()
	since := "@" + strconv.FormatInt(t0.Add(61*time.Minute).Unix(), 10)
	if code := run([]string{"report", "-state-dir", dir, "-since", since}, &out, &errOut, t0.Add(3*time.Hour)); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "Suspends: 1 ") {
		t.Errorf("since %s:\n%s", since, out.String())
	}
	out.Reset()
	if code := run([]string{"report", "-since", "00:01", filepath.Join(dir, powerlog.Name+".1"), filepath.Join(dir, powerlog.Name)}, &out, &errOut, t0.Add(3*time.Hour)); code != 0 ||
		!strings.Contains(out.String(), "Suspends: 1 ") {
		t.Errorf("since 00:01 (exit %d):\n%s", code, out.String())
	}
}

// standby is the standby report of the N hours up to the log's last line
// (on a computer, the log copied off the phone), or up to -until.
func TestStandby(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 12, 4, 22, 0, 0, 0, time.Local)
	rec := func(min int, ev string, mono, boot int64, v map[string]int64) powerlog.Record {
		return powerlog.Record{T: t0.Add(time.Duration(min) * time.Minute), Ev: ev, Mono: mono, Boot: boot, V: v}
	}
	first := rec(0, powerlog.EvStart, 0, 0, map[string]int64{"screen": 0, "bat.pct": 90, "bat.uah": 2000000, powerlog.ShellBeats: 0})
	first.Full, first.BootID = true, "b"
	writeLog(t, filepath.Join(dir, powerlog.Name), first,
		rec(1, powerlog.EvSuspend, 60_000, 60_000, map[string]int64{powerlog.ShellBeats: 1}),
		rec(61, powerlog.EvResume, 61_000, 3_661_000, map[string]int64{"bat.uah": 1980000, "ws.alarmtimer.wake": 1, "ws.alarmtimer.ev": 1}),
		rec(62, powerlog.EvSuspend, 71_000, 3_671_000, nil),
		rec(122, powerlog.EvResume, 72_000, 7_272_000, map[string]int64{"bat.uah": 1960000, "bat.pct": 89}))

	var out, errOut bytes.Buffer
	if code := run([]string{"standby", "-hours", "3", filepath.Join(dir, powerlog.Name)}, &out, &errOut, t0.Add(48*time.Hour)); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	got := out.String()
	if !strings.Contains(got, "Standby report: 2026-12-04 21:02 to 2026-12-05 00:02 (3.0 h)") || !strings.Contains(got, "Suspended 2.0 h") ||
		strings.Contains(got, "Since boot") {
		t.Errorf("standby:\n%s", got)
	}
	out.Reset()
	if code := run([]string{"standby", "-hours", "1", "-until", "23:30", "-state-dir", dir}, &out, &errOut, t0.Add(2*time.Hour)); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if got := out.String(); !strings.Contains(got, "Standby report: 2026-12-04 22:30 to 2026-12-04 23:30 (1.0 h)") || !strings.Contains(got, "Logged 10.0 s,") {
		t.Errorf("standby to 23:30:\n%s", got)
	}
	for _, args := range [][]string{{"standby", "-hours", "0"}, {"standby", "-since", "22:00"}} {
		if code := run(args, &out, &errOut, t0); code != 2 {
			t.Errorf("%q: exit %d", args, code)
		}
	}
}

// Both end with the budget where the SKU's sku.json (-sku) names its
// battery: 40 mAh in 2 h 1 min 12 s on battery with the screen off is
// 19.80 mA. No such file (a computer without the phone's): no budget; a
// sku.json that does not parse is an error.
func TestBudgetFromTheSKU(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 12, 4, 22, 0, 0, 0, time.Local)
	rec := func(min int, ev string, mono, boot int64, v map[string]int64) powerlog.Record {
		return powerlog.Record{T: t0.Add(time.Duration(min) * time.Minute), Ev: ev, Mono: mono, Boot: boot, V: v}
	}
	first := rec(0, powerlog.EvStart, 0, 0, map[string]int64{"screen": 0, "bat.pct": 90, "bat.uah": 2000000})
	first.Full, first.BootID = true, "b"
	writeLog(t, filepath.Join(dir, powerlog.Name), first,
		rec(1, powerlog.EvSuspend, 60_000, 60_000, nil),
		rec(61, powerlog.EvResume, 61_000, 3_661_000, map[string]int64{"bat.uah": 1980000, "ws.alarmtimer.wake": 1}),
		rec(62, powerlog.EvSuspend, 71_000, 3_671_000, nil),
		rec(122, powerlog.EvResume, 72_000, 7_272_000, map[string]int64{"bat.uah": 1960000, "bat.pct": 89}))
	sku := filepath.Join(dir, "sku.json")
	if err := os.WriteFile(sku, []byte(`{"id": "ref-t9-qcm6490-4g", "battery": {"capacity_mah": 2500, "use_target_days": 7}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"standby", "-hours", "3", "-sku", sku, filepath.Join(dir, powerlog.Name)}, {"report", "-sku", sku, "-state-dir", dir}} {
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut, t0.Add(48*time.Hour)); code != 0 {
			t.Fatalf("%q: exit %d: %s", args, code, errOut.String())
		}
		got := strings.Join(strings.Fields(out.String()), " ")
		if !strings.Contains(got, "Budget: ref-t9-qcm6490-4g, 2500 mAh, light use 7 days") ||
			!strings.Contains(got, "standby current 19.80 mA (charge_now) 6.93 mA or less (light use 7 days) no") {
			t.Errorf("%q:\n%s", args, out.String())
		}
	}
	var out, errOut bytes.Buffer
	if code := run([]string{"report", "-sku", filepath.Join(dir, "none.json"), "-state-dir", dir}, &out, &errOut, t0); code != 0 || strings.Contains(out.String(), "Budget:") {
		t.Errorf("no sku.json (exit %d):\n%s", code, out.String())
	}
	if err := os.WriteFile(sku, []byte(`{"id": `), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"report", "-sku", sku, "-state-dir", dir}, &out, &errOut, t0); code != 1 || !strings.Contains(errOut.String(), "sku.json") {
		t.Errorf("a broken sku.json: exit %d, %s", code, errOut.String())
	}
}

func TestBadArguments(t *testing.T) {
	var out, errOut bytes.Buffer
	for _, args := range [][]string{nil, {"show"}, {"report", "-since", "yesterday"}, {"report", "-until", "@x"}} {
		if code := run(args, &out, &errOut, time.Now()); code != 2 {
			t.Errorf("%q: exit %d", args, code)
		}
	}
	if code := run([]string{"report", "-state-dir", t.TempDir()}, &out, &errOut, time.Now()); code != 1 || !strings.Contains(errOut.String(), "no power log") {
		t.Errorf("no log: exit %d, %s", code, errOut.String())
	}
}

// The image has it: kario-system runs it and stage.sh links it.
func TestInstalled(t *testing.T) {
	read := func(p string) string {
		raw, err := os.ReadFile(filepath.Join("..", "..", p))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if !regexp.MustCompile(`for b in [^;]* phone-powerlog[ ;]`).MatchString(read("scripts/stage.sh")) {
		t.Error("stage.sh does not link phone-powerlog to kario-system")
	}
	if !regexp.MustCompile(`"phone-powerlog": +powerlogcmd\.Main,`).MatchString(read("cmd/kario-system/main.go")) {
		t.Error("kario-system does not run phone-powerlog")
	}
}

func TestParseTime(t *testing.T) {
	now := time.Date(2026, 11, 29, 7, 30, 0, 0, time.Local)
	for in, want := range map[string]time.Time{
		"@1700000000":          time.Unix(1700000000, 0),
		"2026-11-28T23:10:00Z": time.Date(2026, 11, 28, 23, 10, 0, 0, time.UTC),
		"06:00":                time.Date(2026, 11, 29, 6, 0, 0, 0, time.Local),
		"23:10":                time.Date(2026, 11, 28, 23, 10, 0, 0, time.Local),
	} {
		got, err := parseTime(in, now)
		if err != nil || !got.Equal(want) {
			t.Errorf("%s: %v %v, want %v", in, got, err, want)
		}
	}
}
