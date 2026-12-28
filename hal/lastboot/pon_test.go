package lastboot

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// The line kario-bsp's qcom-pon patch logs at the 6T's boot (PM8998's
// PON, a gen2 primary) for each way the boot before could end, as the
// patched driver prints it for the registers downstream's map gives each
// (kario-bsp's tests/pon-reason-test.py runs it and checks that these
// lines are here); not recorded on a phone.
const (
	ponPowerKey     = "qcom-pon c440000.spmi:pmic@0:pon@800: PON reasons: subtype=0x04 pon_reason1=0x01 warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x80 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00 (cold; on: hard-reset; off: kpdpwr)"
	ponPSHold       = "qcom-pon c440000.spmi:pmic@0:pon@800: PON reasons: subtype=0x04 pon_reason1=0x01 warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x02 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00 (cold; on: hard-reset; off: ps-hold)"
	ponWarm         = "qcom-pon c440000.spmi:pmic@0:pon@800: PON reasons: subtype=0x04 pon_reason1=0x01 warm_reset_reason1=0x02 off_reason=0x80 poff_reason1=0x80 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00 (warm; on: hard-reset; off: kpdpwr)"
	ponUnderVoltage = "qcom-pon c440000.spmi:pmic@0:pon@800: PON reasons: subtype=0x04 pon_reason1=0x80 warm_reset_reason1=0x00 off_reason=0x40 poff_reason1=0x00 fault_reason1=0x40 fault_reason2=0x00 s3_reset_reason=0x00 (cold; on: kpd; off: uvlo)"
	ponSMPL         = "qcom-pon c440000.spmi:pmic@0:pon@800: PON reasons: subtype=0x04 pon_reason1=0x02 warm_reset_reason1=0x00 off_reason=0x00 poff_reason1=0x00 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00 (cold; on: smpl; off: none)"
	ponS3           = "qcom-pon c440000.spmi:pmic@0:pon@800: PON reasons: subtype=0x04 pon_reason1=0x01 warm_reset_reason1=0x00 off_reason=0x20 poff_reason1=0x00 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x80 (cold; on: hard-reset; off: s3-kpdpwr-andor-resin)"

	// The power key turned the phone on, its power-off reason the power
	// key's too: without a hard reset that may be an older power-off's.
	ponKeyOn = "qcom-pon c440000.spmi:pmic@0:pon@800: PON reasons: subtype=0x04 pon_reason1=0x80 warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x80 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00 (cold; on: kpd; off: kpdpwr)"
	// A charger turned the phone on after a power-off (PS_HOLD dropped
	// to the PMIC's shutdown).
	ponCharger = "qcom-pon c440000.spmi:pmic@0:pon@800: PON reasons: subtype=0x04 pon_reason1=0x10 warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x02 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00 (cold; on: usb; off: ps-hold)"
	// The 6T's user image, report 019's bug report (the boot after the
	// flash; the boot before it was not recorded).
	ponReport019 = "qcom-pon c440000.spmi:pmic@0:pon@800: PON reasons: subtype=0x04 pon_reason1=0x21 warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x02 fault_reason1=0x00 fault_reason2=0x08 s3_reset_reason=0x80 (cold; on: hard-reset,pon1; off: ps-hold)"
	// Nothing named for the power-on.
	ponNone = "qcom-pon c440000.spmi:pmic@0:pon@800: PON reasons: subtype=0x04 pon_reason1=0x00 warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x02 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00 (cold; on: none; off: ps-hold)"
	// Two reset causes at once.
	ponBoth = "qcom-pon c440000.spmi:pmic@0:pon@800: PON reasons: subtype=0x04 pon_reason1=0x01 warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x82 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00 (cold; on: hard-reset; off: ps-hold,kpdpwr)"
)

// bootLog is a boot's kernel log as klogctl reads it, the PMIC's line
// among the probes.
func bootLog(pon string) string {
	return "<6>[    0.000000] Booting Linux on physical CPU 0x0000000000 [0x517f803c]\n" +
		"<6>[    0.612094] spmi spmi-0: PMIC arbiter version v3 (0x30000000)\n" +
		"<6>[    0.734512] " + pon + "\n" +
		"<6>[    0.735230] input: pm8941_pwrkey as /devices/platform/soc@0/c440000.spmi/spmi-0/0-00/c440000.spmi:pmic@0:pon@800/c440000.spmi:pmic@0:pon@800:pwrkey/input/input0\n"
}

func TestPonIn(t *testing.T) {
	for _, c := range []struct {
		name  string
		lines []string
		ok    bool
		want  Pon
	}{
		{"the power key held", []string{ponPowerKey}, true, Pon{
			Regs: "subtype=0x04 pon_reason1=0x01 warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x80 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00",
			On:   []string{"hard-reset"}, Off: []string{"kpdpwr"}}},
		{"a warm reset", []string{ponWarm}, true, Pon{
			Regs: "subtype=0x04 pon_reason1=0x01 warm_reset_reason1=0x02 off_reason=0x80 poff_reason1=0x80 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00",
			Warm: true, On: []string{"hard-reset"}, Off: []string{"kpdpwr"}}},
		{"a fault: the reason PON_OFF_REASON points to", []string{ponUnderVoltage}, true, Pon{
			Regs: "subtype=0x04 pon_reason1=0x80 warm_reset_reason1=0x00 off_reason=0x40 poff_reason1=0x00 fault_reason1=0x40 fault_reason2=0x00 s3_reset_reason=0x00",
			On:   []string{"kpd"}, Off: []string{"uvlo"}}},
		{"only the reasons PON_OFF_REASON points to", []string{"PON reasons: subtype=0x04 pon_reason1=0x01 warm_reset_reason1=0x00 off_reason=0x20 poff_reason1=0x80 fault_reason1=0x40 fault_reason2=0x10 s3_reset_reason=0xf0"}, true, Pon{
			Regs: "subtype=0x04 pon_reason1=0x01 warm_reset_reason1=0x00 off_reason=0x20 poff_reason1=0x80 fault_reason1=0x40 fault_reason2=0x10 s3_reset_reason=0xf0",
			On:   []string{"hard-reset"}, Off: []string{"s3-fault-n", "s3-pbs-watchdog", "s3-pbs-nack", "s3-kpdpwr-andor-resin"}}},
		{"gen1, its TFT warm reset", []string{"<6>[    0.5] qcom-pon 200f000.spmi:pmic@0:pon@800: PON reasons: subtype=0x01 pon_reason1=0x80 warm_reset_reason1=0x00 warm_reset_reason2=0x10 poff_reason1=0x00 poff_reason2=0x20 (warm; on: kpd; off: uvlo)"}, true, Pon{
			Regs: "subtype=0x01 pon_reason1=0x80 warm_reset_reason1=0x00 warm_reset_reason2=0x10 poff_reason1=0x00 poff_reason2=0x20",
			Warm: true, On: []string{"kpd"}, Off: []string{"uvlo"}}},
		{"the primary PMIC's, not a secondary's", []string{"PON reasons: subtype=0x05 pon_reason1=0x02 warm_reset_reason1=0x00 off_reason=0x00 poff_reason1=0x00 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00", ponPSHold}, true, Pon{
			Regs: "subtype=0x04 pon_reason1=0x01 warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x02 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00",
			On:   []string{"hard-reset"}, Off: []string{"ps-hold"}}},
		{"registers not read", []string{"qcom-pon c440000.spmi:pmic@0:pon@800: PON reasons: not read: -5"}, false, Pon{}},
		{"no subtype", []string{"PON reasons: pon_reason1=0x01"}, false, Pon{}},
		{"a subtype of another layout", []string{"PON reasons: subtype=0x09 pon_reason1=0x01 warm_reset_reason1=0x00"}, false, Pon{}},
		{"no line", []string{"input: pm8941_pwrkey as /devices/platform/soc@0"}, false, Pon{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := PonIn(logLines([]byte(strings.Join(c.lines, "\n"))))
			if ok != c.ok || got.Regs != c.want.Regs || got.Warm != c.want.Warm || !slices.Equal(got.On, c.want.On) || !slices.Equal(got.Off, c.want.Off) {
				t.Fatalf("got %+v %v, want %+v %v", got, ok, c.want, c.ok)
			}
		})
	}
}

// Go's names are the kernel's: the line's own part in brackets is what
// String gives.
func TestPonStringIsTheKernels(t *testing.T) {
	for _, l := range []string{ponPowerKey, ponPSHold, ponWarm, ponUnderVoltage, ponSMPL, ponS3, ponKeyOn, ponCharger, ponReport019, ponNone, ponBoth} {
		p, ok := PonIn([]string{l})
		if !ok || !strings.HasSuffix(l, "PON reasons: "+p.String()) {
			t.Errorf("%q: %v %q", l, ok, p.String())
		}
	}
}

// What the PMIC proves of a reset or a power loss, and only that: a
// warm reset, a power-off reason without a hard reset, two reset causes
// at once, or a power loss's reason beside a kept RAM prove nothing; a
// panic, a watchdog's word and a shutdown stand.
func TestPonProves(t *testing.T) {
	kept := map[string]string{"console-ramoops-0": consoleLog}
	for _, c := range []struct {
		name     string
		clean    bool
		files    map[string]string
		watchdog int
		pon      string
		reason   string
		cause    string
	}{
		{"the power key held, the RAM kept", false, kept, 0, ponPowerKey, Reset, CausePowerKey},
		{"the power key held, the RAM lost", false, nil, 0, ponPowerKey, Reset, CausePowerKey},
		{"the keys held to the S3 reset", false, kept, 0, ponS3, Reset, CausePowerKey},
		{"PS_HOLD, the RAM kept", false, kept, 0, ponPSHold, Reset, CausePSHold},
		{"PS_HOLD, the RAM lost", false, nil, 0, ponPSHold, Reset, CausePSHold},
		{"a warm reset", false, kept, 0, ponWarm, Reset, ""},
		{"a warm reset, the RAM lost", false, nil, 0, ponWarm, PowerLoss, ""},
		{"under-voltage, then the power key", false, nil, 0, ponUnderVoltage, PowerLoss, CauseUnderVoltage},
		{"a sudden momentary power loss", false, nil, 0, ponSMPL, PowerLoss, CauseSMPL},
		{"a power loss's reason, the RAM kept", false, kept, 0, ponSMPL, Reset, ""},
		{"the power key's power-off without a hard reset", false, nil, 0, ponKeyOn, PowerLoss, ""},
		{"two reset causes", false, kept, 0, ponBoth, Reset, ""},
		{"shut down", true, kept, 0, ponPSHold, Normal, ""},
		{"a panic", false, map[string]string{"dmesg-ramoops-0": panicDump}, 0, ponPSHold, Panic, ""},
		{"the watchdog's reset", false, kept, unix.WDIOF_CARDRESET, ponPSHold, Watchdog, ""},
		{"no line", false, kept, 0, "", Reset, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			ph := newPhone(t)
			ph.boot("b1", nil)
			if c.clean {
				ph.shutdown()
			}
			ph.watchdog("watchdog0", "qcom_wdt", c.watchdog)
			ph.p.KernelLog = func() string { return bootLog(c.pon) }
			r := ph.boot("b2", c.files)
			if r.Last.Reason != c.reason || r.Last.Cause != c.cause {
				t.Fatalf("got %q %q, want %q %q", r.Last.Reason, r.Last.Cause, c.reason, c.cause)
			}
			if (r.Last.Pon != nil) != (c.pon != "") {
				t.Fatalf("pon %+v", r.Last.Pon)
			}
			back, _ := Read(ph.p.State)
			if back.Last.Cause != c.cause || (back.Last.Pon == nil) != (c.pon == "") {
				t.Fatalf("read back: %+v", back.Last)
			}
			if len(c.files) > 0 {
				var rs Restart
				if err := json.Unmarshal([]byte(ph.kept("b1", RestartFile)), &rs); err != nil || rs.Cause != c.cause || (rs.Pon == nil) != (c.pon == "") {
					t.Fatalf("restart.json: %+v %v", rs, err)
				}
			}
		})
	}
}

// The reasons are this boot's: a line in the boot before's console
// (pstore's) is how the boot before that one ended.
func TestPonFromThisBootOnly(t *testing.T) {
	ph := newPhone(t)
	ph.boot("b1", nil)
	r := ph.boot("b2", map[string]string{"console-ramoops-0": bootLog(ponPowerKey)})
	if r.Last.Reason != Reset || r.Last.Cause != "" || r.Last.Pon != nil {
		t.Fatalf("%+v", r.Last)
	}
}

func TestPonTold(t *testing.T) {
	ph := newPhone(t)
	ph.boot("b1", nil)
	ph.p.KernelLog = func() string { return bootLog(ponPowerKey) }
	r := ph.boot("b2", nil)
	want := "reset without a shutdown, by the power key held to the PMIC's reset; the memory was not kept\n\n" +
		"how the boot before ended: reset (cause: power-key)\n" +
		"that boot: b1\n" +
		"read at the start of boot b2, 2026-11-30T08:02:00Z\n" +
		"the PMIC's reasons: subtype=0x04 pon_reason1=0x01 warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x80 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00 (cold; on: hard-reset; off: kpdpwr)\n" +
		"pstore kept nothing of it\n"
	if got := Text(r, "restarts/", "/var/lib/phone"); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// A shutdown held against what the PMIC says came of it: the kernel's
// restart is the PMIC's hard reset, so a restart the PMIC did not reset
// for powered off, and a power-off it reset for restarted; a warm reset,
// a power-on nothing is named for, or a shutdown not known prove nothing.
func TestPonInstead(t *testing.T) {
	for _, c := range []struct {
		name, asked, pon, instead string
		clean                     bool
	}{
		{"a restart, the PMIC's hard reset", ShutdownRestart, ponPSHold, "", true},
		{"a restart, report 019's record", ShutdownRestart, ponReport019, "", true},
		{"a restart, then the power key", ShutdownRestart, ponKeyOn, ShutdownPowerOff, true},
		{"a restart, then a charger", ShutdownRestart, ponCharger, ShutdownPowerOff, true},
		{"a restart, a warm reset", ShutdownRestart, ponWarm, "", true},
		{"a restart, nothing named", ShutdownRestart, ponNone, "", true},
		{"a power-off, then the power key", ShutdownPowerOff, ponKeyOn, "", true},
		{"a power-off, then a charger", ShutdownPowerOff, ponCharger, "", true},
		{"a power-off, the PMIC's hard reset", ShutdownPowerOff, ponPSHold, ShutdownRestart, true},
		{"a power-off, a warm reset", ShutdownPowerOff, ponWarm, ShutdownRestart, true},
		{"a shutdown not named", "", ponKeyOn, "", true},
		{"not shut down", ShutdownRestart, ponKeyOn, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ph := newPhone(t)
			ph.boot("b1", nil)
			if c.clean {
				ph.p.Shutdown = func() string { return c.asked }
				ph.shutdown()
			}
			ph.p.KernelLog = func() string { return bootLog(c.pon) }
			r := ph.boot("b2", nil)
			if r.Last.Instead != c.instead {
				t.Fatalf("instead %q, want %q: %+v", r.Last.Instead, c.instead, r.Last)
			}
			if back, _ := Read(ph.p.State); back.Last.Instead != c.instead {
				t.Fatalf("read back: %+v", back.Last)
			}
			if c.clean && r.Last.Reason != Normal {
				t.Fatalf("reason %q", r.Last.Reason)
			}
		})
	}
}

// The bug report's text of a restart that powered off.
func TestPonInsteadTold(t *testing.T) {
	ph := newPhone(t)
	ph.boot("b1", nil)
	ph.p.Shutdown = func() string { return ShutdownRestart }
	ph.shutdown()
	ph.p.KernelLog = func() string { return bootLog(ponKeyOn) }
	r := ph.boot("b2", nil)
	want := "shut down to restart, but the phone powered off and was started again by the power key\n\n" +
		"how the boot before ended: normal (shut down to restart; instead: power-off)\n" +
		"that boot: b1\n"
	if got := Text(r, "restarts/", "/var/lib/phone"); !strings.HasPrefix(got, want) {
		t.Fatalf("got\n%s\nwant it to start\n%s", got, want)
	}
}
