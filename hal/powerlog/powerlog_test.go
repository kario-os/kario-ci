package powerlog

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/hal"
)

// fakeBoard points the package at a tree like a OnePlus 6T's, with the
// clocks at mono and boot; it returns a setter for its files.
func fakeBoard(t *testing.T, mono, boot *time.Duration) func(path, body string) {
	t.Helper()
	root := t.TempDir()
	oldSys, oldProc, oldClocks := hal.SysRoot, ProcRoot, clocks
	hal.SysRoot, ProcRoot = filepath.Join(root, "sys"), filepath.Join(root, "proc")
	clocks = func() (time.Duration, time.Duration) { return *mono, *boot }
	t.Cleanup(func() { hal.SysRoot, ProcRoot, clocks = oldSys, oldProc, oldClocks })
	set := func(path, body string) {
		t.Helper()
		p := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for p, b := range map[string]string{
		"proc/sys/kernel/random/boot_id":                                          "boot-1",
		"sys/class/power_supply/bq27411-0/type":                                   "Battery",
		"sys/class/power_supply/bq27411-0/capacity":                               "80",
		"sys/class/power_supply/bq27411-0/voltage_now":                            "3900000",
		"sys/class/power_supply/bq27411-0/current_now":                            "-60000",
		"sys/class/power_supply/bq27411-0/charge_now":                             "2000000",
		"sys/class/power_supply/bq27411-0/charge_full":                            "2700000",
		"sys/class/power_supply/bq27411-0/status":                                 "Discharging",
		"sys/class/power_supply/pmi8998-charger/type":                             "USB",
		"sys/class/power_supply/pmi8998-charger/online":                           "0",
		"sys/power/suspend_stats/success":                                         "4",
		"sys/power/suspend_stats/fail":                                            "0",
		"sys/power/suspend_stats/last_failed_dev":                                 "",
		"sys/power/pm_wakeup_irq":                                                 "167",
		"sys/class/wakeup/wakeup0/name":                                           "pm8xxx_rtc_alarm",
		"sys/class/wakeup/wakeup0/wakeup_count":                                   "2",
		"sys/class/wakeup/wakeup0/event_count":                                    "2",
		"sys/class/wakeup/wakeup0/active_count":                                   "2",
		"sys/class/wakeup/wakeup0/total_time_ms":                                  "0",
		"sys/class/wakeup/wakeup0/active_time_ms":                                 "0",
		"sys/class/wakeup/wakeup1/name":                                           "4080000.remoteproc:glink-edge.IPCRTR.-1.-1",
		"sys/class/wakeup/wakeup1/wakeup_count":                                   "7",
		"sys/class/wakeup/wakeup1/event_count":                                    "9",
		"sys/class/wakeup/wakeup1/active_count":                                   "9",
		"sys/class/wakeup/wakeup1/total_time_ms":                                  "12",
		"sys/class/wakeup/wakeup1/active_time_ms":                                 "0",
		"proc/interrupts":                                                         "           CPU0       CPU1\n 11:        100         50     GICv3  27 Level     arch_timer\n167:          3          0  pmic_arb 3 Edge      pm8xxx_rtc_alarm\nIPI0:        20         30       Rescheduling interrupts\nErr:          0\n",
		"proc/stat":                                                               "cpu  100 0 50 1000 10 5 5 0 0 0\ncpu0 50 0 25 500 5 2 2 0 0 0\n",
		"sys/devices/system/cpu/cpu0/cpuidle/state0/name":                         "WFI",
		"sys/devices/system/cpu/cpu0/cpuidle/state0/time":                         "1000",
		"sys/devices/system/cpu/cpu0/cpuidle/state0/usage":                        "10",
		"sys/devices/system/cpu/cpu0/cpuidle/state1/name":                         "little-rail-power-collapse",
		"sys/devices/system/cpu/cpu0/cpuidle/state1/time":                         "5000",
		"sys/devices/system/cpu/cpu0/cpuidle/state1/usage":                        "4",
		"sys/devices/system/cpu/cpu0/cpuidle/state1/s2idle/time":                  "0",
		"sys/devices/system/cpu/cpu0/cpuidle/state1/s2idle/usage":                 "0",
		"sys/devices/system/cpu/cpufreq/policy0/stats/time_in_state":              "300000 100\n1228800 50\n1766400 0",
		"sys/devices/system/cpu/cpufreq/policy4/stats/time_in_state":              "825600 200\n1996800 0\n2803200 10",
		"sys/class/devfreq/5000000.gpu/trans_stat":                                transStat(5000, 2000, 1000),
		"sys/class/devfreq/1d84000.ufshc/trans_stat":                              "     From  :   To\n           :  50000000 200000000   time(ms)\n*  50000000:         0         4     90000\n  200000000:         4         0      3000\nTotal transition : 8",
		"sys/kernel/debug/qcom_stats/aosd":                                        "Count: 0\nLast Entered At: 0\nLast Exited At: 0\nAccumulated Duration: 0",
		"sys/kernel/debug/qcom_stats/modem":                                       "Count: 5\nLast Entered At: 1\nLast Exited At: 2\nAccumulated Duration: 19200000",
		"sys/kernel/debug/pm_genpd/cluster-pd/idle_states":                        "State          Time Spent(ms) Usage      Rejected   Above      Below\nS0             40             3          0          0          0",
		"sys/fs/cgroup/system.slice/phone-display.service/cpu.stat":               "usage_usec 5000000\nuser_usec 4000000",
		"sys/fs/cgroup/system.slice/phone-display.service/apps/cpu.stat":          "usage_usec 1000000",
		"sys/fs/cgroup/phone-apps.slice/app-chat-123.scope/cpu.stat":              "usage_usec 2000000",
		"sys/class/net/wlan0/operstate":                                           "up",
		"sys/class/net/wlan0/statistics/rx_packets":                               "10",
		"sys/class/net/wlan0/statistics/tx_packets":                               "5",
		"sys/class/regulator/regulator.1/name":                                    "vreg_l14a_1p88",
		"sys/class/regulator/regulator.1/state":                                   "enabled",
		"sys/class/regulator/regulator.2/name":                                    "vreg_l28a_3p0",
		"sys/class/regulator/regulator.2/state":                                   "disabled",
		"sys/bus/platform/devices/ae00000.display-subsystem/power/runtime_status": "suspended",
		"sys/bus/platform/devices/1d84000.ufshc/power/runtime_status":             "active",
	} {
		set(p, b)
	}
	return set
}

func lines(t *testing.T, path string) []Record {
	t.Helper()
	recs, bad, err := ReadFile(path)
	if err != nil || bad != 0 {
		t.Fatalf("%s: %v, %d bad lines", path, err, bad)
	}
	return recs
}

// The first line holds everything, the next only what changed; a
// suspend's has the regulators and active devices, a resume's the wake
// interrupt by name; each line the standby phase it was asked for in.
func TestLinesHoldWhatChanged(t *testing.T) {
	mono, boot := time.Minute, time.Minute
	set := fakeBoard(t, &mono, &boot)
	path := filepath.Join(t.TempDir(), Name)
	l := Open(path)
	l.Sync(EvStart, "", "awake", map[string]int64{"screen": 1})
	mono, boot = 2*time.Minute, 2*time.Minute
	set("sys/class/power_supply/bq27411-0/capacity", "79")
	l.Sync(EvSuspend, "until 03:00:00", "deep", map[string]int64{"screen": 0})
	mono, boot = 2*time.Minute+time.Second, time.Hour
	set("sys/class/wakeup/wakeup1/wakeup_count", "8")
	set("sys/class/wakeup/wakeup1/event_count", "10")
	set("sys/class/wakeup/wakeup1/active_time_ms", "3")
	l.Sync(EvResume, "irq 167", "deep", map[string]int64{"screen": 0})

	recs := lines(t, path)
	if len(recs) != 3 {
		t.Fatalf("%d lines", len(recs))
	}
	first, susp, res := recs[0], recs[1], recs[2]
	if first.Standby != "awake" || susp.Standby != "deep" || res.Standby != "deep" {
		t.Errorf("standby phases %q, %q, %q; want awake, deep, deep", first.Standby, susp.Standby, res.Standby)
	}
	if !first.Full || first.BootID != "boot-1" || first.Ev != EvStart {
		t.Errorf("first line: %+v", first)
	}
	for k, want := range map[string]int64{
		"bat.pct": 80, "bat.uah": 2000000, "bat.ua": -60000, "bat.ext": 0, "screen": 1, "susp.success": 4,
		"ws.4080000.remoteproc:glink-edge.IPCRTR.-1.-1.wake": 7, "irq.11 arch_timer": 150, "irq.IPI0": 50,
		"idle.WFI.us": 1000, "idle.little-rail-power-collapse.s2us": 0, "stat.busy_ms": 1600, "stat.idle_ms": 10100,
		"soc.modem.ticks": 19200000, "soc.aosd.n": 0, "pd.cluster-pd.S0.ms": 40,
		"cpu.system.slice/phone-display.service": 5000, "cpu.system.slice/phone-display.service/apps": 1000,
		"cpu.phone-apps.slice/app-chat-123.scope": 2000, "net.wlan0.up": 1, "net.wlan0.rx": 10, "cpus": 1,
	} {
		if got, ok := first.V[k]; !ok || got != want {
			t.Errorf("first line %s = %d (%v), want %d", k, got, ok, want)
		}
	}
	if _, ok := first.V["irq.Err"]; ok {
		t.Error("the Err line counted as an interrupt")
	}
	if len(susp.V) != 2 || susp.V["bat.pct"] != 79 || susp.V["screen"] != 0 || susp.Why != "until 03:00:00" {
		t.Errorf("suspend line holds %v (%q), want the level and the screen", susp.V, susp.Why)
	}
	if !slices.Equal(susp.L[ListRegs], []string{"vreg_l14a_1p88"}) || !slices.Equal(susp.L[ListDevs], []string{"1d84000.ufshc"}) {
		t.Errorf("suspend line's lists %v", susp.L)
	}
	if res.WakeIRQ != "167 pm8xxx_rtc_alarm" {
		t.Errorf("wake irq %q", res.WakeIRQ)
	}
	if res.Boot-res.Mono != time.Hour.Milliseconds()-(2*time.Minute+time.Second).Milliseconds() {
		t.Errorf("suspended time %d ms", res.Boot-res.Mono)
	}
	if len(res.V) != 2 || res.V["ws.4080000.remoteproc:glink-edge.IPCRTR.-1.-1.wake"] != 8 {
		t.Errorf("resume line holds %v", res.V)
	}
	if !slices.Equal(res.L[ListActive], []string{"4080000.remoteproc:glink-edge.IPCRTR.-1.-1"}) || len(res.L) != 1 {
		t.Errorf("resume line's lists %v", res.L)
	}

	// A Shell started again begins with everything.
	l2 := Open(path)
	l2.Sync(EvStart, "", "", nil)
	if recs := lines(t, path); !recs[3].Full {
		t.Error("a new log's first line is not full")
	}
}

// Report 018: bi_tcxo was enabled 1774 times after 35.7 h (the UFS host
// enables its lane clocks, the crystal among them, once more at each of
// its resumes than it disables them), so the crystal stayed on in every
// suspend; the lines had only the names of the crystal's clocks held.
// Each line now has every crystal clock's enable count, 0s too, after
// the first only where it changed: a count that falls to 0 is written as
// 0. The SoC's other clocks are not the crystal's. The standby report
// gives the counts at the last suspend and names the leak.
func TestCrystalCountsInEveryLine(t *testing.T) {
	mono, boot := time.Minute, time.Minute
	set := fakeBoard(t, &mono, &boot)
	clk := func(name, n string) { set("sys/kernel/debug/clk/"+name+"/clk_enable_count", n) }
	clk("bi_tcxo", "1772")
	clk("bi_tcxo_ao", "1")
	clk("rf_clk2", "1")
	clk("gcc_ufs_phy_axi_clk", "1772")
	path := filepath.Join(t.TempDir(), Name)
	l := Open(path)
	l.Sync(EvStart, "", "awake", map[string]int64{"screen": 0})
	mono, boot = 2*time.Minute, 2*time.Minute
	clk("bi_tcxo", "1773")
	l.Sync(EvSuspend, "until 03:00:00", "deep", map[string]int64{"screen": 0})
	mono, boot = 2*time.Minute+time.Second, time.Hour
	clk("rf_clk2", "0")
	l.Sync(EvResume, "irq 167", "deep", map[string]int64{"screen": 0})

	recs := lines(t, path)
	if len(recs) != 3 {
		t.Fatalf("%d lines", len(recs))
	}
	first, susp, res := recs[0].V, recs[1].V, recs[2].V
	if first["xo.bi_tcxo"] != 1772 || first["xo.bi_tcxo_ao"] != 1 || first["xo.rf_clk2"] != 1 {
		t.Errorf("first line's crystal counts: %v", first)
	}
	if _, ok := first["xo.gcc_ufs_phy_axi_clk"]; ok {
		t.Error("a clock of gcc's counted as the crystal's")
	}
	if _, ok := susp["xo.rf_clk2"]; ok || susp["xo.bi_tcxo"] != 1773 {
		t.Errorf("suspend line %v: want bi_tcxo's new count, not rf_clk2's unchanged one", susp)
	}
	if n, ok := res["xo.rf_clk2"]; !ok || n != 0 {
		t.Errorf("resume line %v: want rf_clk2 at 0", res)
	}

	var out bytes.Buffer
	if err := Standby(&out, recs, recs[0].T.Add(-time.Minute), recs[2].T.Add(time.Minute), nil); err != nil {
		t.Fatal(err)
	}
	wantLines(t, out.String(),
		"Crystal (XO) clocks held at the last suspend (3; _ao: only awake; enable counts in brackets): bi_tcxo (1773) bi_tcxo_ao (1) rf_clk2 (1)",
		"Crystal clocks enabled more often than disabled (a driver's leak: the crystal stays on in every suspend, the SoC out of AOSS sleep; "+
			"on the 6T's 7.1 kernel the UFS lane clocks, 39-oneplus-6t.md §16.16): bi_tcxo 1773",
	)
}

// The QCM6490's 6.18 kernel: the LPI pin controller and the codec macros
// prepare q6afe's LPASS_HW_MACRO and LPASS_HW_DCODEC at probe and let go
// of them only at removal, so the ADSP keeps the audio block powered in
// every suspend (28-battery.md §13.2). A suspend's line names the LPASS
// clocks prepared, not the SoC's other clocks; the standby report, the
// report and the raw files name them, and once they are let go (the
// sound drivers unbound) the report no longer does.
func TestLPASSVotesAtSuspend(t *testing.T) {
	mono, boot := time.Minute, time.Minute
	set := fakeBoard(t, &mono, &boot)
	clk := func(name, n string) { set("sys/kernel/debug/clk/"+name+"/clk_prepare_count", n) }
	clk("LPASS_HW_MACRO", "2")
	clk("LPASS_HW_DCODEC", "2")
	clk("LPASS_AVTIMER_MACRO", "0")
	clk("gcc_ufs_phy_axi_clk", "1")
	path := filepath.Join(t.TempDir(), Name)
	l := Open(path)
	l.Sync(EvStart, "", "awake", map[string]int64{"screen": 0})
	mono, boot = 2*time.Minute, 2*time.Minute
	l.Sync(EvSuspend, "until 03:00:00", "deep", map[string]int64{"screen": 0})
	mono, boot = 2*time.Minute+time.Second, time.Hour
	l.Sync(EvResume, "irq 167", "deep", map[string]int64{"screen": 0})

	recs := lines(t, path)
	if got, want := recs[1].L["lpass"], []string{"LPASS_HW_DCODEC", "LPASS_HW_MACRO"}; !slices.Equal(got, want) {
		t.Fatalf("suspend line's LPASS clocks %v, want %v", got, want)
	}
	const held = "LPASS votes held at the last suspend (2; the ADSP keeps part of the audio block powered for each, 28-battery.md §13.2): LPASS_HW_DCODEC LPASS_HW_MACRO"
	from := recs[0].T.Add(-time.Minute)
	var out, report bytes.Buffer
	if err := Standby(&out, recs, from, recs[2].T.Add(time.Minute), nil); err != nil {
		t.Fatal(err)
	}
	wantLines(t, out.String(), "At the last suspend (read just before the devices suspend)", held)
	if err := Report(&report, recs, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	wantLines(t, report.String(), held)
	files := map[string]string{}
	for _, f := range RawFiles() {
		files[f.Name] = string(f.Body)
	}
	if raw := files["lpass_clocks.txt"]; !strings.Contains(raw, "/sys/kernel/debug/clk/LPASS_HW_MACRO/clk_prepare_count:2\n") ||
		!strings.Contains(raw, "/sys/kernel/debug/clk/LPASS_AVTIMER_MACRO/clk_prepare_count:0\n") || strings.Contains(raw, "gcc_") {
		t.Errorf("lpass_clocks.txt:\n%s", raw)
	}

	clk("LPASS_HW_MACRO", "0")
	clk("LPASS_HW_DCODEC", "0")
	mono, boot = 3*time.Minute, 2*time.Hour
	l.Sync(EvSuspend, "until 05:00:00", "deep", map[string]int64{"screen": 0})
	recs = lines(t, path)
	if got, ok := recs[3].L["lpass"]; !ok || len(got) != 0 {
		t.Errorf("suspend line after the votes went: %v (written: %v), want an empty list", got, ok)
	}
	out.Reset()
	if err := Standby(&out, recs, from, recs[3].T.Add(time.Minute), nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "LPASS votes") {
		t.Errorf("with the votes let go:\n%s", out.String())
	}
}

// Past Max the log starts over and keeps the old one as .1; a line cut
// short is skipped.
func TestLogStartsOver(t *testing.T) {
	mono, boot := time.Minute, time.Minute
	fakeBoard(t, &mono, &boot)
	path := filepath.Join(t.TempDir(), Name)
	l := Open(path)
	l.max = 1
	l.Sync(EvStart, "", "", nil)
	l.Sync(EvTick, "screen on", "", nil)
	if old := lines(t, path+".1"); len(old) != 1 || !old[0].Full {
		t.Fatalf("kept log: %+v", old)
	}
	if cur := lines(t, path); len(cur) != 1 || !cur[0].Full || cur[0].Ev != EvTick {
		t.Fatalf("new log: %+v", cur)
	}
	f, _ := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString(`{"t":"2026-11-28T23:00:00Z","ev":"tic`)
	f.Close()
	recs, bad, err := ReadFiles(path+".1", path, path+".missing")
	if err != nil || bad != 1 || len(recs) != 2 {
		t.Fatalf("ReadFiles: %d records, %d bad, %v", len(recs), bad, err)
	}
	if _, _, err := ReadFiles(path + ".none"); err == nil {
		t.Error("no log and no error")
	}
}

// A line cut short at the end of the log (a power cut or a forced reset
// mid-write) takes nothing with it: the next Shell's full line starts a
// line of its own, so that boot's lines are not read against the boot
// before's. The old code glued it to the cut one, and both were lost.
func TestALineCutShortTakesNothingWithIt(t *testing.T) {
	mono, boot := time.Minute, time.Minute
	set := fakeBoard(t, &mono, &boot)
	path := filepath.Join(t.TempDir(), Name)
	l := Open(path)
	l.Sync(EvStart, "", "", nil)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"t":"2026-11-28T23:00:00Z","ev":"tic`)
	f.Close()
	set("proc/sys/kernel/random/boot_id", "boot-2")
	l2 := Open(path)
	l2.Sync(EvStart, "", "", nil)
	l2.Sync(EvTick, "screen on", "", nil)
	recs, bad, err := ReadFile(path)
	if err != nil || bad != 1 || len(recs) != 3 {
		t.Fatalf("%d records, %d bad, %v; want 3 and the line cut short", len(recs), bad, err)
	}
	if !recs[1].Full || recs[1].BootID != "boot-2" || recs[2].Why != "screen on" {
		t.Errorf("the next Shell's lines: %+v, %+v", recs[1], recs[2])
	}
}

// A write the disk cuts short (full mid-line) starts over with a full
// line, on a line of its own; the old code wrote it straight after the
// cut one, and lost both.
func TestAWriteCutShortStartsOverOnALineOfItsOwn(t *testing.T) {
	mono, boot := time.Minute, time.Minute
	fakeBoard(t, &mono, &boot)
	path := filepath.Join(t.TempDir(), Name)
	l := Open(path)
	l.Sync(EvStart, "", "", nil)
	old := writeLine
	t.Cleanup(func() { writeLine = old })
	writeLine = func(f *os.File, b []byte) (int, error) {
		n, _ := f.Write(b[:len(b)/2])
		return n, syscall.ENOSPC
	}
	l.Sync(EvTick, "disk full", "", nil)
	writeLine = old
	l.Sync(EvTick, "disk freed", "", nil)
	recs, bad, err := ReadFile(path)
	if err != nil || bad != 1 || len(recs) != 2 {
		t.Fatalf("%d records, %d bad, %v; want 2 and the line cut short", len(recs), bad, err)
	}
	if r := recs[1]; !r.Full || r.Why != "disk freed" {
		t.Errorf("the line after: %+v, want a full one", r)
	}
}

// On external power is the chargers' word where one says, as the Shell
// reads it (power.Read): the 6T's bq27411 keeps saying Full at 100% after
// the cable is gone, and a bq27xxx says Not charging when its current
// reads 0; the old code took both for the charger, and the standby
// figures left those stretches out. With no charger to say, only Charging
// counts.
func TestExternalPowerIsTheChargersWord(t *testing.T) {
	mono, boot := time.Minute, time.Minute
	set := fakeBoard(t, &mono, &boot)
	ext := func(status string) (int64, bool) {
		set("sys/class/power_supply/bq27411-0/status", status)
		v := map[string]int64{}
		battery(v)
		n, ok := v["bat.ext"]
		return n, ok
	}
	for _, tc := range []struct {
		status, online string
		want           int64
	}{
		{"Full", "0", 0}, {"Not charging", "0", 0}, {"Discharging", "0", 0},
		{"Full", "1", 1}, {"Charging", "1", 1}, {"Discharging", "1", 1},
	} {
		set("sys/class/power_supply/pmi8998-charger/online", tc.online)
		if got, ok := ext(tc.status); !ok || got != tc.want {
			t.Errorf("battery %s, charger online %s: bat.ext %d (%v), want %d", tc.status, tc.online, got, ok, tc.want)
		}
	}
	if err := os.RemoveAll(filepath.Join(hal.SysRoot, "class", "power_supply", "pmi8998-charger")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		status string
		want   int64
	}{{"Charging", 1}, {"Full", 0}} {
		if got, ok := ext(tc.status); !ok || got != tc.want {
			t.Errorf("no charger, battery %s: bat.ext %d (%v), want %d", tc.status, got, ok, tc.want)
		}
	}
}

// A writer that does not get on (a stuck disk, an attribute that does not
// answer) holds the suspend up for l.wait at most, its queue full or not.
func TestSyncDoesNotHoldUpTheSuspend(t *testing.T) {
	for _, tc := range []struct {
		name  string
		queue int
	}{{"queue full", 0}, {"line queued", 1}} {
		t.Run(tc.name, func(t *testing.T) {
			l := &Log{wait: 50 * time.Millisecond, q: make(chan entry, tc.queue)}
			done := make(chan struct{})
			go func() {
				l.Sync(EvSuspend, "until 03:00:00", "", nil)
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("Sync still waiting for a writer that does not run")
			}
			if want := int32(1 - tc.queue); l.dropped.Load() != want {
				t.Errorf("dropped %d, want %d", l.dropped.Load(), want)
			}
		})
	}
}

// night builds the lines of a test's night.
type night struct {
	recs       []Record
	t0         time.Time
	mono, boot int64
}

func (n *night) add(ev string, awake, asleep time.Duration, why string, v map[string]int64) {
	n.mono += awake.Milliseconds()
	n.boot += (awake + asleep).Milliseconds()
	r := Record{T: n.t0.Add(time.Duration(n.boot) * time.Millisecond), Ev: ev, Mono: n.mono, Boot: n.boot, Why: why, V: v}
	if len(n.recs) == 0 {
		r.Full, r.BootID = true, "b1"
	}
	n.recs = append(n.recs, r)
}

const ipcrtr = "4080000.remoteproc:glink-edge.IPCRTR.-1.-1"

// A night: the screen goes off, then the phone sleeps an hour at a time,
// woken by the RTC or the modem, and Wi-Fi drops over the first suspend.
func TestReportNight(t *testing.T) {
	n := &night{t0: time.Date(2026, 11, 28, 23, 0, 0, 0, time.UTC)}
	n.add(EvStart, 0, 0, "", map[string]int64{
		"screen": 1, "bat.pct": 100, "bat.uah": 2700000, "bat.full_uah": 2700000, "bat.ext": 0, "cpus": 8,
		"ws." + ipcrtr + ".wake": 0, "ws." + ipcrtr + ".ev": 0, "ws.alarmtimer.wake": 0, "ws.alarmtimer.ev": 0,
		"irq.11 arch_timer": 0, "net.wlan0.up": 1, "net.wlan0.rx": 0, "cpu.system.slice/phone-display.service": 0,
		"cpu.phone-apps.slice/app-chat-5.scope": 0, "idle.WFI.us": 0, "idle.WFI.s2us": 0, "idle.WFI.s2n": 0, "idle.WFI.cpus": 8,
		"soc.aosd.n": 0, "soc.aosd.ticks": 0, "susp.success": 0,
	})
	n.add(EvScreenOff, 10*time.Minute, 0, "", map[string]int64{"screen": 0, "bat.uah": 2680000, "cpu.system.slice/phone-display.service": 60000})
	n.add(EvTick, 30*time.Second, 0, "app chat awake", map[string]int64{"cpu.phone-apps.slice/app-chat-5.scope": 3000})
	n.add(EvSuspend, 15*time.Second, 0, "until 00:15:00", map[string]int64{"bat.uah": 2679000})
	n.add(EvResume, time.Second, time.Hour, "irq 167", map[string]int64{"bat.uah": 2659000, "ws.alarmtimer.wake": 1, "ws.alarmtimer.ev": 1, "net.wlan0.up": 0,
		"susp.success": 1, "idle.WFI.s2n": 8})
	n.add(EvSuspend, 12*time.Second, 0, "", map[string]int64{"bat.uah": 2658000, "net.wlan0.up": 1, "net.wlan0.rx": 40})
	// The s2idle time is sched_clock's, which stops: a few ms, not the hour.
	n.add(EvResume, time.Second, time.Hour, "", map[string]int64{"bat.uah": 2638000, "ws." + ipcrtr + ".wake": 1, "ws." + ipcrtr + ".ev": 3,
		"irq.11 arch_timer": 500, "soc.aosd.n": 2, "soc.aosd.ticks": 19_200_000 * 60, "idle.WFI.s2us": 8 * 1_000, "idle.WFI.s2n": 20,
		"susp.success": 2})
	n.add(EvAborted, 11*time.Second, 0, "", map[string]int64{"bat.uah": 2637000, "bat.pct": 98, "ws." + ipcrtr + ".ev": 4})

	var out bytes.Buffer
	if err := Report(&out, n.recs, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	// 40 mAh over the two suspends' 2 h 2 s, 3 mAh over 68 s awake with
	// the screen off, 20 mAh over the 10 minutes on.
	for _, want := range []string{
		"1 boot(s), 8 lines",
		"  suspended          2.0 h     91 %",
		"  screen on          10.0 min  8 %",
		"Suspends: 2 (0 called off by a wake-up event, 0 failed); median 1.0 h asleep",
		"Awake after a wake with the screen off: median 12.0 s, longest 12.0 s (1 wakes)",
		"Battery: 100 % to 98 % (full charge 2700 mAh)",
		"  suspended          2.00   40   20.0   0.74",
		"  awake, screen off  0.02   3    158.8  5.88",
		"  screen on          0.17   20   120.0  4.44",
		"8 hours at the suspended rate: 5.9 % of the full charge",
		"8 hours with the screen off as in this log: 6.3 % of the full charge",
		"1      50 %   " + ipcrtr,
		"1      50 %   alarmtimer",
		"1        4       0.0 s   modem  " + ipcrtr,
		"the modem's wakeups: 1, Wi-Fi's: 0",
		"40  0    0             0              1 of 2               wlan0",
		"45.0 s  64 %   app chat awake",
		"23.0 s  33 %   just woke",
		"500  500              11 arch_timer",
		"1.0 min  9 %    phone-display.service",
		"3.0 s  0 %    app chat",
		// 20 entries by 8 CPUs in 2 suspends: four CPUs woke once inside one.
		"0.0 %  1.25       WFI",
		"2        1.0 min  1 %    aosd",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}
	// From 00:10:50, after the first wake: one suspend, no screen on.
	out.Reset()
	Report(&out, n.recs, n.t0.Add(70*time.Minute+50*time.Second), time.Time{})
	if got := out.String(); !strings.Contains(got, "1 boot(s), 3 lines") || !strings.Contains(got, "screen on          0.0 s") ||
		!strings.Contains(got, "Suspends: 1 (") {
		t.Errorf("from 00:10:50:\n%s", got)
	}
}

// No span runs across a reboot: the counters start over there.
func TestReportBoots(t *testing.T) {
	n := &night{t0: time.Date(2026, 11, 28, 23, 0, 0, 0, time.UTC)}
	n.add(EvStart, 0, 0, "", map[string]int64{"screen": 0, "bat.pct": 50, "irq.11 arch_timer": 1000})
	n.add(EvTick, time.Minute, 0, "", map[string]int64{"irq.11 arch_timer": 1100})
	n.recs = append(n.recs, Record{T: n.t0.Add(time.Hour), Ev: EvStart, Full: true, BootID: "b2", Mono: 1000, Boot: 1000,
		V: map[string]int64{"screen": 0, "bat.pct": 50, "irq.11 arch_timer": 5}})
	n.recs = append(n.recs, Record{T: n.t0.Add(time.Hour + time.Minute), Ev: EvTick, Mono: 61000, Boot: 61000, V: map[string]int64{"irq.11 arch_timer": 25}})
	var out bytes.Buffer
	Report(&out, n.recs, time.Time{}, time.Time{})
	if got := out.String(); !strings.Contains(got, "2 boot(s)") || !strings.Contains(got, "120  0                11 arch_timer") {
		t.Errorf("two boots:\n%s", got)
	}
}
