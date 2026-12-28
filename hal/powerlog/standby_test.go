package powerlog

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// squeeze is out with each run of spaces one space, so that tests do not
// depend on the columns' widths.
func squeeze(out string) string {
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		lines = append(lines, strings.Join(strings.Fields(l), " "))
	}
	return strings.Join(lines, "\n")
}

func wantLines(t *testing.T, got string, want ...string) {
	t.Helper()
	sq := squeeze(got)
	for _, w := range want {
		if !strings.Contains(sq, w) {
			t.Errorf("report lacks %q:\n%s", w, got)
		}
	}
}

// A standby night from 22:00 to 01:00: half an hour with the screen on,
// then two hours suspended, woken by the RTC at 23:31 and by the modem at
// 00:31, a push heartbeat and pushes in the seconds awake, a suspend a
// wake-up event called off. The spans across 23:00 and 00:00 go into
// both hours by their share; every number below is worked out by hand.
func TestStandbyNight(t *testing.T) {
	n := &night{t0: time.Date(2026, 12, 4, 22, 0, 0, 0, time.UTC)}
	n.add(EvStart, 0, 0, "", map[string]int64{
		"screen": 1, "bat.pct": 90, "bat.uah": 3000000, "bat.full_uah": 3300000, "bat.ua": -300000, "bat.ext": 0, "cpus": 8,
		"ws.alarmtimer.wake": 0, "ws.alarmtimer.ev": 0, "ws." + ipcrtr + ".wake": 0, "ws." + ipcrtr + ".ev": 0,
		"irq.120 ipa": 0, "irq.230 WLAN_CE_2": 0, "irq.11 arch_timer": 0, "susp.success": 0, "susp.fail": 0,
		"idle.cluster-pd.s2n": 0, "idle.cluster-pd.cpus": 8, "soc.aosd.ticks": 0, ShellTimers: 0, ShellEvents: 0, ShellBeats: 0, ShellPushes: 0,
	})
	n.add(EvScreenOff, 30*time.Minute, 0, "", map[string]int64{"screen": 0, "bat.uah": 2940000, "bat.pct": 88, "bat.ua": -100000})
	n.add(EvSuspend, time.Minute, 0, "until 23:31:00", map[string]int64{"bat.uah": 2938800, ShellTimers: 12, ShellEvents: 30})
	n.add(EvResume, 0, time.Hour, "", map[string]int64{"bat.uah": 2908800, "bat.pct": 87, "ws.alarmtimer.wake": 1, "ws.alarmtimer.ev": 1,
		"susp.success": 1, "idle.cluster-pd.s2n": 8, "soc.aosd.ticks": 19_200_000 * 1800, "irq.120 ipa": 40, "irq.11 arch_timer": 1000})
	n.add(EvSuspend, 10*time.Second, 0, "", map[string]int64{"bat.uah": 2907800, ShellTimers: 14, ShellBeats: 1, ShellPushes: 1,
		NetKey("com.example.chat", NetPush): 1})
	n.add(EvResume, 0, time.Hour, "", map[string]int64{"bat.uah": 2877800, "bat.pct": 86, "ws." + ipcrtr + ".wake": 1, "ws." + ipcrtr + ".ev": 3,
		"susp.success": 2, "idle.cluster-pd.s2n": 24, "soc.aosd.ticks": 19_200_000 * 3600, "irq.120 ipa": 100, "irq.230 WLAN_CE_2": 5})
	n.add(EvSuspend, 10*time.Second, 0, "", map[string]int64{"bat.uah": 2876800, ShellTimers: 16, ShellPushes: 3,
		NetKey("com.example.chat", NetPush): 2, NetKey("com.example.mail", NetPush): 1, NetKey("com.example.chat", NetBeat): 1})
	n.add(EvAborted, time.Second, 0, "", map[string]int64{"ws." + ipcrtr + ".ev": 4})

	var out bytes.Buffer
	if err := Standby(&out, n.recs, n.t0, n.t0.Add(3*time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	// 2 h 31 min 21 s logged (2.5225 h), 2 h of it suspended; 123.2 mAh.
	wantLines(t, out.String(),
		"Standby report: 2026-12-04 22:00 to 2026-12-05 01:00 (3.0 h)",
		"Logged 2.5 h, 2.5 h of it on battery; the screen on 30.0 min",
		"Suspended 2.0 h (79 % of the time logged): 2 wakes, 1 suspends called off by a wake-up event, 0 failed; suspend_stats: 2 suspends, 0 failed",
		// 24 entries by 8 CPUs in 2 suspends: one CPU in two woke inside one.
		"s2idle entries of each idle state a CPU and a suspend (1: once each suspend; more: a CPU woke inside one; the kernel does not count its time): cluster-pd 1.50",
		"SoC sleep modes' share of the time suspended: aosd 50 %",
		"Wakes: 0.8 an hour (RTC 0.4, modem 0.4)",
		"level 90 % to 86 %: 4.0 % used, 1.59 % an hour, 38 % a day at this rate",
		"charge 123 mAh used, 48.8 mA on average (charge_now); full charge 3300 mAh",
		"suspended 2.0 h (79 % of the time on battery)",
		// 60 mAh over the suspends' 2 h 1 s, 3.2 mAh over 80 s awake.
		"by state suspended 30.0 mA (60 mAh in 2.0 h); awake, screen off 144.0 mA (3 mAh in 1.3 min); screen on 120.0 mA (60 mAh in 30.0 min)",
		"mode first last entered time share",
		"aosd - - 0 1.0 h 50 %",
		"hour logged (min) power level used % mAh mA suspended screen on (min)",
		// 22:00: 30 + 1 min awake and 29 of the first suspend's 60.
		"22:00 60 battery 88 % 2.5 76 75.7 48 % 30.0",
		// 23:00: 31 min of the first suspend, 10 s awake, 1730 s of the second.
		"23:00 60 battery 87 % 1.0 31 30.9 100 % 0.0",
		// 00:00 to 00:31:21: 1870 s of the second suspend, 11 s awake.
		"00:00 31 battery 86 % 0.5 17 31.7 99 % 0.0",
		"hour wakes called off RTC modem Wi-Fi modem irqs Wi-Fi irqs Shell timers push beats pushes app net wakes",
		"22:00 0 0 0 0 0 0 0 12 0 0 0",
		"23:00 1 0 1 0 0 40 0 2 1 1 1",
		"00:00 1 1 0 1 0 60 5 2 0 2 3",
		"1 0.4 4 0.0 s modem "+ipcrtr,
		"1 0.4 1 0.0 s RTC alarmtimer",
		"16 6.3 the Shell's timers due with the screen off (its wake audit)",
		"30 11.9 the Shell's loop events with the screen off",
		"1 0.4 push heartbeats (lines on pushd's gateway connection)",
		"3 1.2 pushes",
		"100 39.6 modem interrupts (120 ipa: 100)",
		"5 2.0 Wi-Fi interrupts (230 WLAN_CE_2: 5)",
		"pushes data heartbeats per hour app",
		"2 0 1 1.2 com.example.chat",
		"1 0 0 0.4 com.example.mail",
	)
	if strings.Index(out.String(), "com.example.chat") > strings.Index(out.String(), "com.example.mail") {
		t.Errorf("the app with more network wakes is not first:\n%s", out.String())
	}

	out.Reset()
	if err := Standby(&out, nil, n.t0, n.t0.Add(3*time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	wantLines(t, out.String(), "No power log lines in this time")
}

// A vendor's daemon holds a wake lock and the modem's channel is active as
// suspends are called off, and the bring-up lock holds the wake-up count
// once: the standby report counts what held suspends up by holder, most
// first, the vendor's wake lock called out as foreign
// (24-sku-framework.md §8.10.4). The Shell counts them on its loop, so a
// called-off suspend's counts come in the line after it.
func TestStandbyNamesWhatHeldSuspendsUp(t *testing.T) {
	const vendor = "qcom_rx_wakelock"
	n := &night{t0: time.Date(2026, 12, 17, 22, 0, 0, 0, time.UTC)}
	n.add(EvStart, 0, 0, "", map[string]int64{"screen": 0, "bat.pct": 80, "bat.ext": 0})
	n.add(EvSuspend, 30*time.Second, 0, "until 22:15:00", nil)
	n.add(EvAborted, time.Second, 0, "suspend aborted by a wake-up event (ipcrtr); held by wake lock "+vendor+" (foreign; active 2s)", nil)
	n.add(EvSuspend, 10*time.Second, 0, "until 22:15:00", map[string]int64{HeldKey(vendor, true, HeldAbort): 1, HeldKey(ipcrtr, false, HeldAbort): 1})
	n.add(EvAborted, time.Second, 0, "suspend aborted by a wake-up event; held by wake lock "+vendor+" (foreign; active 12s)", nil)
	n.add(EvTick, time.Hour-42*time.Second, 0, "wake lock "+vendor+" (foreign) held", map[string]int64{
		HeldKey(vendor, true, HeldAbort): 2, HeldKey(vendor, true, HeldWait): 1, HeldKey("phone-bringup", true, HeldWait): 1})

	var out bytes.Buffer
	if err := Standby(&out, n.recs, n.t0, n.t0.Add(time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	wantLines(t, out.String(),
		"2 suspends called off by a wake-up event",
		"What held suspends up (called off: suspends called off while it was held or active; count waits: the Shell's waits for the wake-up count past its bound; foreign: a wake lock Kario's programs do not take, a vendor daemon's)",
		"called off count waits per hour kind holder",
		"2 1 3.0 - wake lock "+vendor+" (foreign)",
		"1 0 1.0 modem "+ipcrtr,
		"0 1 1.0 - wake lock phone-bringup",
	)
	s := strings.Join(strings.Fields(out.String()), " ")
	if i, j, k := strings.Index(s, vendor+" (foreign)"), strings.Index(s, "modem "+ipcrtr), strings.Index(s, "wake lock phone-bringup"); i < 0 || i > j || j > k {
		t.Errorf("not most first, then by name:\n%s", out.String())
	}

	out.Reset()
	if err := Standby(&out, keyWakeNight().recs, keyWakeNight().t0, keyWakeNight().t0.Add(time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "What held suspends up") {
		t.Errorf("a log without the counts (before 2026-12-17) has the table:\n%s", out.String())
	}
}

const pwrkey = "c440000.spmi:pmic@0:pon@800:pwrkey"

// keyWakeNight is report 017b's power-key wake from a Shell before
// 2026-12-08: the loop logged the screen coming on before the goroutine
// that suspended logged the resume, with the suspend's Shell values (the
// screen off, 25 events where the screen's line had 26), and the line
// after it left the screen out (0, as that line said).
func keyWakeNight() *night {
	n := &night{t0: time.Date(2026, 12, 7, 22, 0, 0, 0, time.UTC)}
	n.add(EvStart, 0, 0, "", map[string]int64{"screen": 0, "bat.pct": 80, "bat.uah": 2000000, "bat.ext": 0, "susp.success": 0,
		"ws.rtc.wake": 0, "ws.rtc.ev": 0, "ws." + pwrkey + ".wake": 0, "ws." + pwrkey + ".ev": 0, ShellEvents: 0, ShellTimers: 0})
	n.add(EvSuspend, 30*time.Second, 0, "until 22:15:27", map[string]int64{ShellEvents: 10, ShellTimers: 3})
	n.add(EvResume, 0, 15*time.Minute, "", map[string]int64{"ws.rtc.wake": 1, "ws.rtc.ev": 1, "susp.success": 1, "bat.uah": 1991000})
	n.recs[len(n.recs)-1].WakeIRQ = "90 pm8xxx_rtc_alarm"
	n.add(EvSuspend, 14*time.Second, 0, "until 22:30:41", map[string]int64{ShellEvents: 25, ShellTimers: 6})
	n.add(EvScreenOn, 100*time.Millisecond, 10*time.Minute, "key", map[string]int64{"screen": 1, ShellEvents: 26,
		"ws." + pwrkey + ".wake": 1, "ws." + pwrkey + ".ev": 1, "susp.success": 2, "bat.uah": 1985000})
	n.add(EvResume, 100*time.Millisecond, 0, "", map[string]int64{"screen": 0, ShellEvents: 25})
	n.recs[len(n.recs)-1].WakeIRQ = "91 pm8941_pwrkey"
	n.add(EvScreenOff, time.Minute, 0, "timeout", map[string]int64{ShellEvents: 40, "bat.uah": 1982000})
	n.add(EvSuspend, 30*time.Second, 0, "until 22:56:30", map[string]int64{ShellEvents: 50, ShellTimers: 12})
	n.add(EvResume, 0, 30*time.Minute, "", map[string]int64{"ws.rtc.wake": 2, "ws.rtc.ev": 2, "susp.success": 3, "bat.uah": 1964000})
	n.recs[len(n.recs)-1].WakeIRQ = "90 pm8xxx_rtc_alarm"
	return n
}

// Report 017b's night read 16265 Shell events with the screen off (1365 an
// hour) where it had 1276: each key wake's stale resume line took the
// counter one below the screen's line, which read as the Shell starting
// over. The key's wakes went uncounted (51 of 53) and the screen read off
// from the key on. Such a line's Shell values give way to the lines before
// it, and the suspend's end is that line wherever it comes.
func TestStandbyKeyWakeOldShell(t *testing.T) {
	n := keyWakeNight()
	var out bytes.Buffer
	if err := Standby(&out, n.recs, n.t0, n.t0.Add(2*time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	wantLines(t, out.String(),
		"Logged 57.2 min, 57.2 min of it on battery; the screen on 1.0 min",
		"Suspended 55.0 min (96 % of the time logged): 3 wakes, 0 suspends called off by a wake-up event, 0 failed; suspend_stats: 3 suspends, 0 failed",
		"Wakes: 3.1 an hour (RTC 2.1, keys 1.0)",
		"50 52.4 the Shell's loop events with the screen off",
	)
	out.Reset()
	if err := Report(&out, n.recs, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	wantLines(t, out.String(),
		"screen on 1.0 min",
		"Suspends: 3 (0 called off by a wake-up event, 0 failed)",
		"What woke the phone (3 wakes)",
		"1 33 % "+pwrkey,
	)
}

// The floor: a night whose suspends never reached AOSS sleep or CX
// collapse, with the ADSP awake throughout (report 017b: 33 mA
// suspended). The standby report shows qcom_stats at the first and the
// last line, says so, names the subsystem that never slept, and what was
// on at the last suspend: the regulators, the devices, the crystal's
// clocks.
func TestStandbyFloor(t *testing.T) {
	n := &night{t0: time.Date(2026, 12, 7, 22, 0, 0, 0, time.UTC)}
	hour := int64(19_200_000 * 3600)
	n.add(EvStart, 0, 0, "", map[string]int64{"screen": 0, "bat.pct": 80, "bat.uah": 2000000, "bat.ext": 0, "susp.success": 0,
		"soc.aosd.n": 0, "soc.aosd.ticks": 0, "soc.cxsd.n": 0, "soc.cxsd.ticks": 0, "soc.adsp.n": 15, "soc.adsp.ticks": 37145749,
		"soc.cdsp.n": 1311, "soc.cdsp.ticks": 5 * hour})
	n.add(EvSuspend, 30*time.Second, 0, "until 23:00:30", map[string]int64{"bat.uah": 1999700})
	n.recs[len(n.recs)-1].L = map[string][]string{ListRegs: {"vreg_l20a_2p95", "vreg_l28a_3p0"}, ListDevs: {"a600000.usb"},
		ListXO: {"bi_tcxo", "bi_tcxo_ao", "ln_bb_clk2"}}
	n.add(EvResume, 0, time.Hour, "", map[string]int64{"bat.uah": 1966700, "susp.success": 1, "soc.cdsp.n": 1320, "soc.cdsp.ticks": 6 * hour})

	var out bytes.Buffer
	if err := Standby(&out, n.recs, n.t0, n.t0.Add(2*time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	wantLines(t, out.String(),
		"SoC sleep modes' share of the time suspended: aosd 0 %, cxsd 0 %; subsystems asleep: adsp 0 %, cdsp 99 %",
		"by state suspended 33.0 mA (33 mAh in 1.0 h)",
		"mode first last entered time share",
		"adsp 15 15 0 0.0 s 0 %",
		"aosd 0 0 0 0.0 s 0 %",
		"cdsp 1311 1320 9 1.0 h 99 %",
		"cxsd 0 0 0 0.0 s 0 %",
		"The SoC reached neither AOSS sleep (aosd) nor CX collapse (cxsd) in these suspends: what the phone drew suspended is the SoC's floor, not the wakes'",
		"Never asleep in these hours (their votes keep the SoC's rails and crystal on): adsp",
		"At the last suspend (read just before the devices suspend)",
		"regulators on (2) vreg_l20a_2p95 vreg_l28a_3p0",
		"runtime-active (1) a600000.usb",
		"Crystal (XO) clocks held at the last suspend (3; _ao: only awake): bi_tcxo bi_tcxo_ao ln_bb_clk2",
	)
	// One suspend that reached CX collapse is no floor of the SoC's.
	n.recs[len(n.recs)-1].V["soc.cxsd.n"], n.recs[len(n.recs)-1].V["soc.cxsd.ticks"] = 3, hour/2
	out.Reset()
	Standby(&out, n.recs, n.t0, n.t0.Add(2*time.Hour), nil)
	if strings.Contains(out.String(), "reached neither") || !strings.Contains(squeeze(out.String()), "cxsd 0 3 3 30.0 min 50 %") {
		t.Errorf("with CX collapse reached:\n%s", out.String())
	}
}

// crystalNight: a suspend a quarter of an hour long for each of counts,
// bi_tcxo's enable count at its line (bi_tcxo_ao's at ao).
func crystalNight(ao int64, counts ...int64) *night {
	n := &night{t0: time.Date(2026, 12, 14, 22, 0, 0, 0, time.UTC)}
	n.add(EvStart, 0, 0, "", map[string]int64{"screen": 0, "bat.pct": 80, "bat.uah": 2000000, "bat.ext": 0, "susp.success": 0,
		"xo.bi_tcxo": counts[0] - 3, "xo.bi_tcxo_ao": ao, "xo.rf_clk2": 1, "xo.ln_bb_clk2": 0})
	xo := map[string][]string{ListXO: {"bi_tcxo", "bi_tcxo_ao", "rf_clk2"}}
	for i, c := range counts {
		n.add(EvSuspend, 15*time.Second, 0, "", map[string]int64{"xo.bi_tcxo": c})
		n.recs[len(n.recs)-1].L = xo
		n.add(EvResume, 0, 15*time.Minute, "", map[string]int64{"susp.success": int64(i + 1)})
	}
	return n
}

// Report 018: bi_tcxo enabled 1774 times after 35.7 h, one more at each
// of the UFS host's resumes (ufs-qcom enables its lane clocks, the
// crystal among them, without the guard its disable has), held through
// every suspend. A count that rises from suspend to suspend is named
// with its rise; one high from the start is named too; a count that
// stays where drivers keep it (8 on the 6T awake), an _ao clock's (held
// only awake) and a log without counts are not.
func TestStandbyCrystalLeak(t *testing.T) {
	standby := func(n *night) string {
		t.Helper()
		var out bytes.Buffer
		if err := Standby(&out, n.recs, n.t0, n.t0.Add(2*time.Hour), nil); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	const leak = "Crystal clocks enabled more often than disabled"
	out := standby(crystalNight(1, 40, 52, 64))
	wantLines(t, out,
		"Crystal (XO) clocks held at the last suspend (3; _ao: only awake; enable counts in brackets): bi_tcxo (64) bi_tcxo_ao (1) rf_clk2 (1)",
		leak+" (a driver's leak: the crystal stays on in every suspend, the SoC out of AOSS sleep; on the 6T's 7.1 kernel the UFS lane clocks, 39-oneplus-6t.md §16.16): bi_tcxo 64 (up 24 in 2 suspends)",
	)
	var report bytes.Buffer
	n := crystalNight(1, 40, 52, 64)
	if err := Report(&report, n.recs, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	wantLines(t, report.String(), "bi_tcxo 64 (up 24 in 2 suspends)")

	wantLines(t, standby(crystalNight(1, 1772, 1773, 1774)), "UFS lane clocks, 39-oneplus-6t.md §16.16): bi_tcxo 1774")
	// A boot counts from its own first suspend: 30 after 8 in the boot
	// before is no rise.
	reboot := crystalNight(1, 8, 8)
	reboot.add(EvStart, 10*time.Second, 0, "", map[string]int64{"screen": 0, "bat.pct": 79, "bat.uah": 1990000, "bat.ext": 0, "susp.success": 0,
		"xo.bi_tcxo": 30, "xo.bi_tcxo_ao": 1, "xo.rf_clk2": 1, "xo.ln_bb_clk2": 0})
	reboot.recs[len(reboot.recs)-1].Full, reboot.recs[len(reboot.recs)-1].BootID = true, "b2"
	for i := range 2 {
		reboot.add(EvSuspend, 15*time.Second, 0, "", map[string]int64{})
		reboot.recs[len(reboot.recs)-1].L = map[string][]string{ListXO: {"bi_tcxo", "bi_tcxo_ao", "rf_clk2"}}
		reboot.add(EvResume, 0, 15*time.Minute, "", map[string]int64{"susp.success": int64(i + 1)})
	}
	for name, n := range map[string]*night{"the fixed kernel": crystalNight(1, 8, 9, 8), "an _ao clock": crystalNight(150, 8, 8, 8), "a reboot": reboot} {
		if out := standby(n); strings.Contains(out, leak) || !strings.Contains(out, "enable counts in brackets") {
			t.Errorf("%s:\n%s", name, out)
		}
	}
	old := crystalNight(1, 1772, 1773, 1774)
	for i := range old.recs {
		for k := range old.recs[i].V {
			if strings.HasPrefix(k, "xo.") {
				delete(old.recs[i].V, k)
			}
		}
	}
	if out := standby(old); strings.Contains(out, leak) ||
		!strings.Contains(squeeze(out), "Crystal (XO) clocks held at the last suspend (3; _ao: only awake): bi_tcxo bi_tcxo_ao rf_clk2") {
		t.Errorf("a log from before the counts:\n%s", out)
	}
}

// rtcNight: three suspends whose lines set the wake 15 minutes on; the
// RTC ends the first and the last, late by first and last, the modem the
// second, 5 minutes in. withWake false: an older Shell's lines, without
// the wake.
func rtcNight(first, last time.Duration, withWake bool) *night {
	n := &night{t0: time.Date(2026, 12, 14, 22, 0, 0, 0, time.UTC)}
	n.add(EvStart, 0, 0, "", map[string]int64{"screen": 0, "bat.pct": 80, "bat.uah": 2000000, "bat.ext": 0, "susp.success": 0,
		"ws.rtc.wake": 0, "ws." + ipcrtr + ".wake": 0})
	suspend := func(awake time.Duration) {
		n.add(EvSuspend, awake, 0, "", map[string]int64{})
		if r := &n.recs[len(n.recs)-1]; withWake {
			r.V[ShellWakeAt] = r.T.Add(15 * time.Minute).Unix()
		}
	}
	suspend(30 * time.Second)
	n.add(EvResume, 0, 15*time.Minute+first, "", map[string]int64{"ws.rtc.wake": 1, "susp.success": 1})
	suspend(15 * time.Second)
	n.add(EvResume, 0, 5*time.Minute, "", map[string]int64{"ws." + ipcrtr + ".wake": 1, "susp.success": 2})
	suspend(15 * time.Second)
	n.add(EvResume, 0, 15*time.Minute+last, "", map[string]int64{"ws.rtc.wake": 2, "susp.success": 3})
	return n
}

// Report 018's RTC wakes came 0.6 to 2.5 s after the wake the Shell set.
// A kernel whose SoC reaches its deepest sleep while the PMIC's
// interrupt is not wired through the PDC hears the alarm minutes late
// (patch set 18 of 39-oneplus-6t.md §16.16): the report says how many
// RTC wakes came a minute or more late and the latest. The modem's wake,
// early by the plan, is not the RTC's; without the wake in the lines
// nothing is said.
func TestStandbyRTCLate(t *testing.T) {
	standby := func(n *night) string {
		t.Helper()
		var out bytes.Buffer
		if err := Standby(&out, n.recs, n.t0, n.t0.Add(2*time.Hour), nil); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	wantLines(t, standby(rtcNight(time.Second, 2*time.Second, true)), "RTC 2 of these wakes at the time the Shell set, the latest 2.0 s after it")
	wantLines(t, standby(rtcNight(time.Second, 6*time.Minute+12*time.Second, true)),
		"RTC 1 of 2 of these wakes 1.0 min or more after the time the Shell set (the latest 6.2 min): alarms ring late. "+
			"On the 6T: a kernel whose SoC reaches AOSS sleep or CX collapse while the PMIC's interrupt is not wired through the PDC (39-oneplus-6t.md §16.16); "+
			"the QCM6490's device tree wires it through the PDC (28-battery.md §13.2)")
	wantLines(t, standby(rtcNight(-time.Second, -2*time.Second, true)), "RTC 2 of these wakes at the time the Shell set, the latest 1.0 s before it")
	if out := standby(rtcNight(time.Second, 6*time.Minute, false)); strings.Contains(out, "the time the Shell set") {
		t.Errorf("without the wake in the lines:\n%s", out)
	}
}

// The QCM6490's (sc7280) names: its Wi-Fi is WCN6750 behind the WPSS,
// whose interrupts are ath11k's copy engines (ce2 wakes the phone) and
// DP_EXT_IRQ; the charger reports over the ADSP's PMIC_RTR_ADSP_APPS
// channel and a cable wakes through USB's PHY interrupts; Bluetooth
// wakes through its UART's wake interrupt. Each is counted under its
// kind, a Bluetooth wake in a column of its own; the 6T's names keep
// theirs.
func TestStandbySC7280Names(t *testing.T) {
	for _, c := range [][2]string{
		{"230 ce2", "Wi-Fi"},
		{"231 DP_EXT_IRQ", "Wi-Fi"},
		{"17a10040.wifi", "Wi-Fi"},
		{"8a00000.remoteproc", "Wi-Fi"},
		{"8a00000.remoteproc:glink-edge.IPCRTR.-1.-1", "Wi-Fi"},
		{"3700000.remoteproc", "DSP"},
		{"a300000.remoteproc", "DSP"},
		{"3700000.remoteproc:glink-edge.PMIC_RTR_ADSP_APPS.-1.-1", "charger"},
		{"120 dp_hs_phy_irq", "charger"},
		{"122 ss_phy_irq", "charger"},
		{"99c000.serial", "Bluetooth"},
		{"140 99c000.serial:wakeup", "Bluetooth"},
		{ipcrtr, "modem"},
		{"120 ipa", "modem"},
		{"230 WLAN_CE_2", "Wi-Fi"},
		{"pm8xxx_rtc_alarm", "RTC"},
		{"91 pm8941_pwrkey", "keys"},
		{"pmi8998-charger", "charger"},
		{"11 arch_timer", ""},
		{"300 space2", ""},
	} {
		if got := kind(c[0]); got != c[1] {
			t.Errorf("kind(%q) = %q, want %q", c[0], got, c[1])
		}
	}

	// 22:00 to 22:46: the Wi-Fi's copy engine ends the first suspend,
	// Bluetooth's wake-up source the second, its wake interrupt alone the
	// third.
	n := &night{t0: time.Date(2026, 12, 18, 22, 0, 0, 0, time.UTC)}
	n.add(EvStart, 0, 0, "", map[string]int64{"screen": 0, "bat.pct": 80, "bat.uah": 2000000, "bat.ext": 0, "susp.success": 0,
		"irq.230 ce2": 0, "irq.231 DP_EXT_IRQ": 0, "ws.99c000.serial.wake": 0, "ws.99c000.serial.ev": 0})
	n.add(EvSuspend, 30*time.Second, 0, "", map[string]int64{})
	n.add(EvResume, 0, 15*time.Minute, "", map[string]int64{"susp.success": 1, "irq.230 ce2": 1, "irq.231 DP_EXT_IRQ": 6})
	n.recs[len(n.recs)-1].WakeIRQ = "230 ce2"
	n.add(EvSuspend, 15*time.Second, 0, "", map[string]int64{})
	n.add(EvResume, 0, 15*time.Minute, "", map[string]int64{"susp.success": 2, "ws.99c000.serial.wake": 1, "ws.99c000.serial.ev": 1})
	n.add(EvSuspend, 15*time.Second, 0, "", map[string]int64{})
	n.add(EvResume, 0, 15*time.Minute, "", map[string]int64{"susp.success": 3})
	n.recs[len(n.recs)-1].WakeIRQ = "140 99c000.serial:wakeup"

	var out bytes.Buffer
	if err := Standby(&out, n.recs, n.t0, n.t0.Add(time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	// 46 min logged: 3 wakes are 3.9 an hour.
	wantLines(t, out.String(),
		"Wakes: 3.9 an hour (Wi-Fi 1.3, Bluetooth 2.6)",
		"hour wakes called off RTC modem Wi-Fi Bluetooth modem irqs Wi-Fi irqs Shell timers push beats pushes app net wakes",
		"22:00 3 0 0 0 1 2 0 7 0 0 0 0",
		"1 1.3 1 0.0 s Bluetooth 99c000.serial",
		"7 9.1 Wi-Fi interrupts (231 DP_EXT_IRQ: 6, 230 ce2: 1)",
	)
	var report bytes.Buffer
	if err := Report(&report, n.recs, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	wantLines(t, report.String(), "6 6 Wi-Fi 231 DP_EXT_IRQ", "1 1 Wi-Fi 230 ce2")
}

// Devices waiting for a consumer that never probes keep their sync_state
// from coming (on the QCM6490 the GPU's GMU without a driver holds back
// gcc's and gpucc's, venus and IPA without their firmware the
// interconnects', the RPMh power domains' and videocc's): until it
// comes the interconnects keep every bus at its highest bandwidth and
// the RPMh power domains each rail in use at its highest level, asleep
// too. The part since boot names the devices whose state_synced is 0,
// and says the SoC cannot sleep when an interconnect or the RPMh power
// domains are among them; the 6T's clock controllers alone are named
// only, and with every one synced nothing is said.
func TestStandbySyncStatePending(t *testing.T) {
	mono, boot := 2*time.Hour, 10*time.Hour
	set := fakeBoard(t, &mono, &boot)
	synced := func(dev, v string) { set("sys/bus/platform/devices/"+dev+"/state_synced", v) }
	synced("100000.clock-controller", "0")
	synced("3d90000.clock-controller", "0")
	synced("1500000.interconnect", "0")
	synced("18200000.rsc:power-controller", "0")
	synced("c3f0000.sram", "1")
	standby := func() (Record, string) {
		t.Helper()
		now := Now()
		var out bytes.Buffer
		if err := Standby(&out, nil, now.T.Add(-time.Hour), now.T, &now); err != nil {
			t.Fatal(err)
		}
		return now, out.String()
	}
	const cannot = "An interconnect or the RPMh power domains among them hold the boot's highest votes in every suspend: " +
		"the SoC reaches neither AOSS sleep nor CX collapse (28-battery.md §13.2)"

	now, out := standby()
	want := []string{"100000.clock-controller", "1500000.interconnect", "18200000.rsc:power-controller", "3d90000.clock-controller"}
	if got := now.L["unsynced"]; !slices.Equal(got, want) {
		t.Errorf("Now's unsynced devices %v, want %v", got, want)
	}
	wantLines(t, out,
		"sync_state 4 devices still wait for theirs (state_synced 0): 100000.clock-controller 1500000.interconnect 18200000.rsc:power-controller 3d90000.clock-controller",
		cannot)

	synced("1500000.interconnect", "1")
	synced("18200000.rsc:power-controller", "1")
	_, out = standby()
	wantLines(t, out, "sync_state 2 devices still wait for theirs (state_synced 0): 100000.clock-controller 3d90000.clock-controller")
	if strings.Contains(out, "hold the boot's highest votes") {
		t.Errorf("the clock controllers alone:\n%s", out)
	}

	synced("100000.clock-controller", "1")
	synced("3d90000.clock-controller", "1")
	if now, out = standby(); len(now.L["unsynced"]) != 0 || strings.Contains(out, "sync_state") {
		t.Errorf("every device synced: %v\n%s", now.L["unsynced"], out)
	}
}

// A span's shares of the wall clock's hours add up to the span to the
// nanosecond: the report's totals are the hours' sums, and an hour
// suspended that came out a nanosecond short read "Suspended 60.0 min"
// (shell's TestDevStandbyReport, about one run in twelve: where the hours
// cut its span depends on the time it runs).
func TestStandbyHoursAddUpToTheSpans(t *testing.T) {
	base := time.Date(2026, 12, 6, 21, 0, 0, 0, time.UTC)
	short := 0
	for k := range 500 {
		t0 := base.Add(time.Duration(k) * (7*time.Second + 123_456_789))
		recs := []Record{
			{T: t0, Ev: EvStart, Full: true, BootID: "b", V: map[string]int64{"screen": 0, "bat.pct": 80, "bat.uah": 2000000, "bat.ext": 0}},
			{T: t0.Add(time.Minute), Ev: EvSuspend, Mono: 60_000, Boot: 60_000},
			{T: t0.Add(time.Hour + time.Minute), Ev: EvResume, Mono: 61_000, Boot: 3_661_000, V: map[string]int64{"bat.pct": 79, "bat.uah": 1970000}},
		}
		from, to := t0.Add(-time.Hour), t0.Add(2*time.Hour)
		var logged, asleep, battery, batAsleep time.Duration
		for _, h := range hoursOf(replayOf(recs, from, to), from, to) {
			logged, asleep, battery, batAsleep = logged+h.logged, asleep+h.asleep, battery+h.battery, batAsleep+h.batAsleep
		}
		if want := time.Hour + time.Minute + time.Second; logged != want || battery != want || asleep != time.Hour || batAsleep != time.Hour {
			short++
			if short <= 3 {
				t.Errorf("spans from %s: the hours hold %v logged, %v on battery, %v suspended, %v of it on battery; want %v, %v, 1h0m0s, 1h0m0s",
					t0.Format("15:04:05.000000000"), logged, battery, asleep, batAsleep, want, want)
			}
			continue
		}
		var out bytes.Buffer
		if err := Standby(&out, recs, from, to, nil); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(squeeze(out.String()), "Suspended 1.0 h (98 % of the time logged)") {
			t.Fatalf("spans from %s:\n%s", t0.Format("15:04:05.000000000"), out.String())
		}
	}
	if short > 0 {
		t.Errorf("%d of 500 placements of the same spans lost time between the hours", short)
	}
}

// Where the lines say the standby phase, the hour table has each hour's
// minutes in deep standby (phaseNight: light until 01:00, deep after);
// without phases (a Shell before 2026-12-07) it is as it was.
func TestStandbyDeepMinutes(t *testing.T) {
	n := phaseNight()
	var out bytes.Buffer
	if err := Standby(&out, n.recs, n.t0, n.t0.Add(3*time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	wantLines(t, out.String(),
		"hour logged (min) power level used % mAh mA suspended screen on (min) deep standby (min)",
		"00:00 60 battery 80 % 0.0 - - 98 % 0.0 0\n",
		"01:00 60 battery 80 % 0.0 - - 98 % 0.0 60\n",
		"02:00 60 battery 80 % 0.0 - - 98 % 0.0 60\n",
	)
	for i := range n.recs {
		n.recs[i].Standby = ""
	}
	out.Reset()
	if err := Standby(&out, n.recs, n.t0, n.t0.Add(3*time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	wantLines(t, out.String(), "screen on (min)\n", "00:00 60 battery 80 % 0.0 - - 98 % 0.0\n")
	if strings.Contains(out.String(), "deep standby") {
		t.Errorf("a column for the phase from a log without phases:\n%s", out.String())
	}
}

// A Shell that starts again counts its counters from zero: its start's
// line is what it counted, even above the last line of the one before.
// Without charge_now the mA are current_now's mean, on battery only; an
// hour partly on the charger says so, the charger's time leaves the
// battery's columns.
func TestStandbyRestartAndCharger(t *testing.T) {
	n := &night{t0: time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)}
	n.add(EvStart, 0, 0, "", map[string]int64{"screen": 0, "bat.pct": 50, "bat.ua": -40000, "bat.ext": 0, ShellTimers: 0, "cpus": 4})
	n.add(EvTick, 30*time.Minute, 0, "", map[string]int64{"bat.ua": -60000, ShellTimers: 5, "bat.pct": 49})
	n.add(EvStart, 15*time.Minute, 0, "", map[string]int64{"screen": 0, "bat.pct": 49, "bat.ua": -50000, "bat.ext": 0, ShellTimers: 8, "cpus": 4})
	n.recs[len(n.recs)-1].Full, n.recs[len(n.recs)-1].BootID = true, "b1"
	n.add(EvTick, 30*time.Minute, 0, "", map[string]int64{"bat.ext": 1, "bat.ua": 500000, "bat.pct": 52})
	n.add(EvTick, 30*time.Minute, 0, "", map[string]int64{"bat.pct": 55})

	var out bytes.Buffer
	if err := Standby(&out, n.recs, n.t0, n.t0.Add(2*time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	wantLines(t, out.String(),
		"level 50 % to 55 %: 1.0 % used, 1.33 % an hour, 32 % a day at this rate",
		"charge 41 mAh used, 55.0 mA on average (current_now, read awake)",
		"Hour by hour: battery and time (mA from current_now, read awake, on battery;",
		"10:00 60 both 49 % 1.0 41 55.0 0 % 0.0",
		"11:00 45 external 55 % - - - 0 % 0.0",
		"13 7.4 the Shell's timers due with the screen off",
	)
}

// Now reads the counters as they are; the report's part since boot says
// how long the phone was up and suspended, the battery as the gauge has
// it, s2idle's residency and the wake-up sources. RawFiles holds the
// kernel's files as they are, the attribute directories grep -H style,
// never /sys/power/wakeup_count (it waits while a wake-up is handled) and
// never what is not a file.
func TestStandbyNowAndRawFiles(t *testing.T) {
	mono, boot := 2*time.Hour, 10*time.Hour
	set := fakeBoard(t, &mono, &boot)
	set("sys/devices/system/cpu/cpu0/cpuidle/state1/s2idle/time", "4000")
	set("sys/devices/system/cpu/cpu0/cpuidle/state1/s2idle/usage", "4")
	set("sys/class/power_supply/bq27411-0/uevent", "POWER_SUPPLY_NAME=bq27411-0\nPOWER_SUPPLY_CHARGE_NOW=2000000")
	set("sys/power/wakeup_count", "12")
	set("sys/power/mem_sleep", "[s2idle]")
	set("sys/kernel/debug/wakeup_sources", "name\t\tactive_count\nalarmtimer\t2")
	if err := os.Symlink(boardPath("sys/devices"), boardPath("sys/class/wakeup/wakeup0/device")); err != nil {
		t.Fatal(err)
	}
	for p, b := range map[string]string{
		"proc/cmdline":                                                    "root=PARTLABEL=userdata console=ttyMSM0,115200",
		"proc/asound/cards":                                               " 0 [OnePlus6T      ]: OnePlus 6T - OnePlus 6T",
		"proc/asound/card0/pcm0p/sub0/status":                             "closed",
		"sys/kernel/debug/regulator/regulator_summary":                    " regulator  use open bypass  opmode voltage current     min     max\nvreg_l20a_2p95  1  1  0 normal  2960mV  0mA  2960mV  2960mV",
		"sys/kernel/debug/interconnect/interconnect_summary":              " node   tag  avg  peak\nqhm_qup1  0  0  0",
		"sys/kernel/debug/devices_deferred":                               "506a000.gmu\tplatform: wait for supplier",
		"sys/kernel/debug/cmd-db":                                         "Command DB DYNAMIC:\n  ARC (addr: 0x30000):\n    xo.lvl",
		"sys/kernel/debug/clk/clk_summary":                                "  bi_tcxo   2   2   0   19200000",
		"sys/kernel/debug/clk/bi_tcxo/clk_enable_count":                   "2",
		"sys/kernel/debug/clk/bi_tcxo_ao/clk_enable_count":                "0",
		"sys/kernel/debug/clk/ln_bb_clk2/clk_enable_count":                "1",
		"sys/kernel/debug/clk/gcc_ufs_phy_axi_clk/clk_enable_count":       "1",
		"sys/class/remoteproc/remoteproc0/name":                           "adsp",
		"sys/class/remoteproc/remoteproc0/state":                          "running",
		"sys/kernel/irq/121/actions":                                      "usb-plugin",
		"sys/kernel/irq/121/wakeup":                                       "enabled",
		"sys/devices/platform/soc/171c0000.slim-ngd/power/runtime_status": "active",
		"sys/devices/platform/soc/88c000.i2c/power/runtime_status":        "unsupported",
		"sys/devices/platform/soc/c3f0000.sram/state_synced":              "1",
		"sys/devices/platform/soc/100000.clock-controller/state_synced":   "0",
		"sys/class/rfkill/rfkill0/name":                                   "hci0",
		"sys/class/rfkill/rfkill0/type":                                   "bluetooth",
		"sys/class/rfkill/rfkill0/soft":                                   "0",
		"sys/kernel/debug/asoc/components":                                "wcd934x\nq6routing",
		"sys/kernel/debug/asoc/OnePlus 6T/dapm/bias_level":                "Off",
		"sys/kernel/debug/asoc/OnePlus 6T/wcd934x/dapm/bias_level":        "Standby",
	} {
		set(p, b)
	}
	if err := os.Symlink(boardPath("sys/devices/platform"), boardPath("sys/devices/platform/soc/171c0000.slim-ngd/loop")); err != nil {
		t.Fatal(err)
	}
	if got := XOClocks(); !slices.Equal(got, []string{"bi_tcxo", "ln_bb_clk2"}) {
		t.Errorf("XOClocks: %v, want bi_tcxo and ln_bb_clk2 (the _ao one and gcc's are not held)", got)
	}

	now := Now()
	if !now.Full || now.Ev != "now" || now.BootID != "boot-1" || now.V["bat.uah"] != 2000000 || now.Boot != boot.Milliseconds() {
		t.Fatalf("Now: %+v", now)
	}
	if _, gcc := now.V["xo.gcc_ufs_phy_axi_clk"]; gcc || now.V["xo.bi_tcxo"] != 2 || now.V["xo.ln_bb_clk2"] != 1 {
		t.Errorf("Now's crystal counts: bi_tcxo %d, ln_bb_clk2 %d, gcc's clock in: %v", now.V["xo.bi_tcxo"], now.V["xo.ln_bb_clk2"], gcc)
	}
	if n, ok := now.V["xo.bi_tcxo_ao"]; !ok || n != 0 {
		t.Errorf("Now's bi_tcxo_ao: %d (%v), want 0", n, ok)
	}
	var out bytes.Buffer
	if err := Standby(&out, nil, now.T.Add(-12*time.Hour), now.T, &now); err != nil {
		t.Fatal(err)
	}
	wantLines(t, out.String(),
		"up 10.0 h, suspended 8.0 h (80 %)",
		"suspend_stats 4 suspends, 0 failed",
		"battery 80 %, 3.900 V, current_now -60.0 mA, charge_now 2000 mAh (full charge 2700 mAh), on battery",
		"s2idle entries of each idle state a CPU and a suspend (1: once each suspend; more: a CPU woke inside one; the kernel does not count its time): little-rail-power-collapse 1.00",
		"SoC sleep modes' share of the time suspended: aosd 0 %; subsystems asleep: modem 0 %",
		"active now none",
		"7 0.7 9 0.0 s modem "+ipcrtr,
		"2 0.2 2 0.0 s RTC pm8xxx_rtc_alarm",
	)

	files := map[string]string{}
	raw := RawFiles()
	for _, f := range raw {
		files[f.Name] = string(f.Body)
	}
	for name, want := range map[string]string{
		"interrupts":           "167:          3          0  pmic_arb 3 Edge      pm8xxx_rtc_alarm",
		"cmdline":              "console=ttyMSM0,115200",
		"wakeup_sources":       "alarmtimer\t2",
		"wakeup.txt":           "/sys/class/wakeup/wakeup1/wakeup_count:7\n",
		"power.txt":            "/sys/power/suspend_stats/success:4\n",
		"power_supply.txt":     "/sys/class/power_supply/bq27411-0/uevent:POWER_SUPPLY_CHARGE_NOW=2000000\n",
		"cpuidle.txt":          "/sys/devices/system/cpu/cpu0/cpuidle/state1/s2idle/usage:4\n",
		"qcom_stats.txt":       "/sys/kernel/debug/qcom_stats/modem:Accumulated Duration: 19200000\n",
		"pm_genpd.txt":         "/sys/kernel/debug/pm_genpd/cluster-pd/idle_states:S0             40",
		"regulator_summary":    "vreg_l20a_2p95  1  1  0 normal  2960mV",
		"interconnect_summary": "qhm_qup1  0  0  0",
		"devices_deferred":     "506a000.gmu",
		"cmd-db":               "xo.lvl",
		"regulators.txt":       "/sys/class/regulator/regulator.1/name:vreg_l14a_1p88\n",
		"remoteproc.txt":       "/sys/class/remoteproc/remoteproc0/state:running\n",
		"irq_wakeup.txt":       "/sys/kernel/irq/121/wakeup:enabled\n",
		"xo_clocks.txt":        "/sys/kernel/debug/clk/ln_bb_clk2/clk_enable_count:1\n",
		"asound.txt":           "/proc/asound/card0/pcm0p/sub0/status:closed\n",
		"runtime_pm.txt":       "/sys/devices/platform/soc/171c0000.slim-ngd/power/runtime_status:active\n",
		"state_synced.txt":     "/sys/devices/platform/soc/100000.clock-controller/state_synced:0\n",
		"rfkill.txt":           "/sys/class/rfkill/rfkill0/type:bluetooth\n",
		"asoc.txt":             "/sys/kernel/debug/asoc/OnePlus 6T/wcd934x/dapm/bias_level:Standby\n",
		"clk_summary":          "bi_tcxo   2   2   0   19200000",
	} {
		if !strings.Contains(files[name], want) {
			t.Errorf("%s lacks %q:\n%s", name, want, files[name])
		}
	}
	if strings.Contains(files["runtime_pm.txt"], "unsupported") || strings.Count(files["runtime_pm.txt"], "slim-ngd") != 1 {
		t.Errorf("runtime_pm.txt lists a device without runtime PM or followed a link:\n%s", files["runtime_pm.txt"])
	}
	if strings.Contains(files["xo_clocks.txt"], "gcc_") {
		t.Errorf("xo_clocks.txt has a clock of gcc's:\n%s", files["xo_clocks.txt"])
	}
	for _, want := range []string{"/sys/kernel/debug/asoc/components:q6routing\n", "/sys/kernel/debug/asoc/OnePlus 6T/dapm/bias_level:Off\n"} {
		if !strings.Contains(files["asoc.txt"], want) {
			t.Errorf("asoc.txt lacks %q:\n%s", want, files["asoc.txt"])
		}
	}
	if raw[len(raw)-1].Name != "clk_summary" {
		t.Errorf("clk_summary is not read last (it resumes the clock controllers): %s is", raw[len(raw)-1].Name)
	}
	if !strings.Contains(files["power.txt"], "/sys/power/mem_sleep:[s2idle]\n") || strings.Contains(files["power.txt"], "wakeup_count") {
		t.Errorf("power.txt:\n%s", files["power.txt"])
	}
	if strings.Contains(files["wakeup.txt"], "/device") {
		t.Errorf("wakeup.txt followed a link:\n%s", files["wakeup.txt"])
	}
}

// jumpNight: four hours suspended at about 30 mA, 14 s awake after each
// wake, with three steps of charge_now no draw explains: a fall of 74 mAh
// in 14 s awake (at most 15.6 mAh at 4 A, and the gauge's 8), a rise of
// 20 mAh on battery, a fall of 100 mAh in a quarter of an hour suspended
// (at most 62.5 mAh at 250 mA); a rise of 2 mAh is the gauge's wobble and
// stays. Then 3 s with the screen on and 1 mAh in them.
func jumpNight() *night {
	n := &night{t0: time.Date(2026, 12, 4, 22, 0, 0, 0, time.UTC)}
	n.add(EvStart, 0, 0, "", map[string]int64{"screen": 0, "bat.pct": 80, "bat.uah": 2000000, "bat.full_uah": 3000000, "bat.ext": 0})
	n.add(EvSuspend, 2*time.Minute, 0, "", map[string]int64{"bat.uah": 1996000})
	n.add(EvResume, 0, time.Hour, "", map[string]int64{"bat.uah": 1966000})
	n.add(EvSuspend, 14*time.Second, 0, "", map[string]int64{"bat.uah": 1892000})
	n.add(EvResume, 0, time.Hour, "", map[string]int64{"bat.uah": 1862000})
	n.add(EvSuspend, 14*time.Second, 0, "", map[string]int64{"bat.uah": 1882000})
	n.add(EvResume, 0, time.Hour, "", map[string]int64{"bat.uah": 1852000})
	n.add(EvSuspend, 14*time.Second, 0, "", map[string]int64{"bat.uah": 1854000})
	n.add(EvResume, 0, time.Hour, "", map[string]int64{"bat.uah": 1822000})
	n.add(EvSuspend, 14*time.Second, 0, "", map[string]int64{"bat.uah": 1821000})
	n.add(EvResume, 0, 15*time.Minute, "", map[string]int64{"bat.uah": 1721000})
	n.add(EvScreenOn, 3*time.Second, 0, "key", map[string]int64{"screen": 1})
	n.add(EvScreenOff, 3*time.Second, 0, "", map[string]int64{"screen": 0, "bat.uah": 1720000})
	return n
}

// The gauge's jumps are out of every mA, and the report says which: the
// old code read 52.2 mA suspended, 1146 mA awake with the screen off and
// 1200 mA from the 3 s with it on. Suspended 122 mAh in 4 h; awake, screen
// off 3 mAh in 151 s; on battery 126 mAh in the 14554 s of 15482 that
// charge_now covers: 31.2 mA, 134 mAh at that rate; with the screen off
// 125 mAh in 14551 s, 30.93 mA.
func TestStandbyGaugeJump(t *testing.T) {
	n := jumpNight()
	var out bytes.Buffer
	if err := Standby(&out, n.recs, n.t0, n.t0.Add(5*time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	left := "3 jumps of charge_now, out of every mA (a fall faster than the phone draws, or a rise on battery): " +
		"a fall of 74 mAh in 14.0 s awake, screen off (2026-12-04 23:02:00 to 23:02:14); " +
		"a rise of 20 mAh in 14.0 s awake, screen off (2026-12-05 00:02:14 to 00:02:28); " +
		"a fall of 100 mAh in 15.0 min suspended (2026-12-05 02:02:56 to 02:17:56)"
	wantLines(t, out.String(),
		"charge 134 mAh used, 31.2 mA on average (charge_now); full charge 3000 mAh",
		"left out "+left,
		"by state suspended 30.5 mA (122 mAh in 4.0 h); awake, screen off 71.5 mA (3 mAh in 2.5 min); screen on too short to measure (3.0 s)",
	)
	if !strings.Contains(out.String(), "  left out") || strings.Index(out.String(), "  left out") > strings.Index(out.String(), "  by state") {
		t.Errorf("the left-out line is not under On battery, before by state:\n%s", out.String())
	}

	out.Reset()
	if err := Report(&out, n.recs, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	wantLines(t, out.String(),
		"suspended 4.25 122 30.5 1.02",
		"awake, screen off 0.05 3 71.5 2.38",
		"screen on 0.00 - too short 0.00",
		"8 hours at the suspended rate: 8.1 % of the full charge",
		"8 hours with the screen off as in this log: 8.2 % of the full charge",
		"left out: "+left,
	)

	b := Battery{CapacityMAh: 3700}
	out.Reset()
	if err := Budget(&out, n.recs, n.t0, n.t0.Add(5*time.Hour), "oneplus-fajita-t9", b); err != nil {
		t.Fatal(err)
	}
	wantLines(t, out.String(), "standby current 30.93 mA (charge_now, 3 jumps of it left out: 194 mAh) - -")
	if m := Measure(n.recs, n.t0, n.t0.Add(5*time.Hour), b); fmt.Sprintf("%.2f %d %.0f", m.MA, m.Jumps, m.JumpMAh) != "30.93 3 194" {
		t.Errorf("Measure: %.2f mA, %d jumps of %.0f mAh; want 30.93 mA, 3 of 194", m.MA, m.Jumps, m.JumpMAh)
	}

	// Under a minute on battery charge_now's steps say no mA (one step in
	// 40 s is 90 mA): the hour has none, nor the state.
	short := &night{t0: time.Date(2026, 12, 4, 22, 0, 0, 0, time.UTC)}
	short.add(EvStart, 0, 0, "", map[string]int64{"screen": 0, "bat.pct": 80, "bat.uah": 2000000, "bat.ext": 0})
	short.add(EvTick, 40*time.Second, 0, "", map[string]int64{"bat.uah": 1999000})
	out.Reset()
	if err := Standby(&out, short.recs, short.t0, short.t0.Add(time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	wantLines(t, out.String(),
		"charge too short to measure (40.0 s on battery)",
		"by state awake, screen off too short to measure (40.0 s)",
		"22:00 1 battery 80 % 0.0 - - 0 % 0.0",
	)
	if strings.Contains(out.String(), "left out") {
		t.Errorf("a left-out line without a jump:\n%s", out.String())
	}
}

// Report 019's three nights on the 6T (gaps/in/019-power; the lines'
// times, events and battery values, nights 2 and 3 in one log), over each
// report's hours. Night 2's gauge fell 74 mAh in the 14 s awake from
// 13:19:06: its report read 40.4 mA, 111.0 mA for the hour of it (35 to 38
// around it) and 318.0 mA awake with the screen off, the standby page 41.0
// mA; its 2.6 s with the screen on read -1408.5 mA, one step of the gauge.
// Night 3's rose 20 mAh in 15 s at 06:57: 33.8 mA, 16.3 mA for its hour,
// -9.6 mA awake with the screen off. Night 1 had no jump: its numbers are
// its report's.
func TestStandbyReport019Nights(t *testing.T) {
	read := func(name string) []Record {
		recs, bad, err := ReadFile(filepath.Join("testdata", name))
		if err != nil || bad != 0 {
			t.Fatalf("%s: %d bad lines, %v", name, bad, err)
		}
		return recs
	}
	night1, nights23 := read("report019-night1.jsonl"), read("report019-nights2-3.jsonl")
	fajita := Battery{CapacityMAh: 3700}
	for _, c := range []struct {
		name  string
		recs  []Record
		to    time.Time
		hours int
		want  []string
	}{
		{"night 1", night1, time.Date(2026, 12, 24, 7, 26, 49, 0, time.UTC), 27, []string{
			"charge 1076 mAh used, 44.0 mA on average (charge_now)",
			"by state suspended 40.9 mA (965 mAh in 23.6 h); awake, screen off 90.0 mA (58 mAh in 38.7 min); screen on 229.9 mA (53 mAh in 13.8 min)",
			"06:00 60 battery 98 % 2.6 62 62.4 78 % 9.7",
			"standby current 42.24 mA (charge_now) - -",
		}},
		{"night 2", nights23, time.Date(2026, 12, 25, 3, 8, 49, 0, time.UTC), 19, []string{
			"charge 644 mAh used, 36.2 mA on average (charge_now)",
			"left out 1 jump of charge_now, out of every mA (a fall faster than the phone draws, or a rise on battery): " +
				"a fall of 74 mAh in 14.3 s awake, screen off (2026-12-24 13:19:06 to 13:19:20)",
			"by state suspended 34.5 mA (600 mAh in 17.4 h); awake, screen off 121.5 mA (45 mAh in 22.2 min); screen on too short to measure (2.6 s)",
			"13:00 60 battery 94 % 1.2 37 37.2 98 % 0.0",
			"standby current 36.28 mA (charge_now, 1 jump of it left out: 74 mAh) - -",
		}},
		{"night 3", nights23, time.Date(2026, 12, 25, 11, 3, 29, 0, time.UTC), 9, []string{
			"charge 288 mAh used, 36.4 mA on average (charge_now)",
			"left out 1 jump of charge_now, out of every mA (a fall faster than the phone draws, or a rise on battery): " +
				"a rise of 20 mAh in 14.4 s awake, screen off (2026-12-25 06:56:59 to 06:57:14)",
			"by state suspended 35.0 mA (270 mAh in 7.7 h); awake, screen off 88.5 mA (18 mAh in 12.2 min)",
			"06:00 60 battery 86 % 2.0 36 36.5 97 % 0.0",
			"standby current 36.39 mA (charge_now, 1 jump of it left out: 20 mAh) - -",
		}},
	} {
		from := c.to.Add(-time.Duration(c.hours) * time.Hour)
		var out bytes.Buffer
		if err := Standby(&out, c.recs, from, c.to, nil); err != nil {
			t.Fatal(err)
		}
		out.WriteString("\n")
		if err := Budget(&out, c.recs, from, c.to, "oneplus-fajita-t9", fajita); err != nil {
			t.Fatal(err)
		}
		sq := squeeze(out.String())
		for _, w := range c.want {
			if !strings.Contains(sq, w) {
				t.Errorf("%s lacks %q:\n%s", c.name, w, out.String())
			}
		}
		if c.name == "night 1" && strings.Contains(sq, "left out") {
			t.Errorf("%s has no jump:\n%s", c.name, out.String())
		}
	}

	// The standby page (shell/standbybudget.go) at 03:10, with the lines
	// written by then: the night is 10:46:41 to 03:08:08, 16.4 h on
	// battery with the screen off.
	now := time.Date(2026, 12, 25, 3, 10, 0, 0, time.UTC)
	seen := slices.DeleteFunc(slices.Clone(nights23), func(r Record) bool { return r.T.After(now) })
	from, to := LastNight(seen, now.Add(-24*time.Hour), 3*time.Hour)
	m := Measure(seen, from, to, fajita)
	if got := fmt.Sprintf("%s %s %.1f h %.2f mA %d %.0f", from.Format("15:04:05"), to.Format("15:04:05"), m.Logged.Hours(), m.MA, m.Jumps, m.JumpMAh); got != "10:46:41 03:08:08 16.4 h 36.51 mA 1 74" {
		t.Errorf("the page's night: %s, want 10:46:41 03:08:08 16.4 h 36.51 mA 1 74 (the old code: 41.02 mA)", got)
	}
}

// boardPath is a path in the fake board's tree (fakeBoard).
func boardPath(rel string) string {
	root := filepath.Dir(ProcRoot)
	return filepath.Join(root, rel)
}
