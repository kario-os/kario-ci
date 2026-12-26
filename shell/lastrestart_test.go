package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/lastboot"
)

// keepRestart has phone-lastboot find a panic of boot b1 in boot b2, as it
// does at boot, in stateDir.
func keepRestart(t *testing.T, stateDir string) {
	t.Helper()
	d := t.TempDir()
	p := lastboot.Paths{Pstore: filepath.Join(d, "pstore"), State: stateDir, BootID: filepath.Join(d, "boot_id")}
	if err := os.MkdirAll(p.Pstore, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ boot, dmesg string }{{"b1", ""}, {"b2", "Panic#1 Part1\n<0>[ 57.4] Kernel panic - not syncing: sysrq triggered crash\n"}} {
		if err := os.WriteFile(p.BootID, []byte(step.boot+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if step.dmesg != "" {
			if err := os.WriteFile(filepath.Join(p.Pstore, "dmesg-ramoops-0"), []byte(step.dmesg), 0o444); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := lastboot.Collect(p, time.Now(), t.Logf); err != nil {
			t.Fatal(err)
		}
	}
}

// Settings › About › Last restart: how the boot before ended, from the
// record phone-lastboot keeps in the crash store; nothing where there is
// none (the developer machine).
func TestSettingsLastRestart(t *testing.T) {
	c := menuCore(t)
	get := func() map[string]any {
		raw, _ := json.Marshal(c.settingsGet())
		var got struct {
			LastRestart map[string]any `json:"last_restart"`
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		return got.LastRestart
	}
	if got := get(); got != nil {
		t.Fatalf("no record, yet settings.get says %v", got)
	}
	keepRestart(t, c.cfg.StateDir)
	got := get()
	if got["reason"] != lastboot.Panic || got["summary"] != "Kernel panic - not syncing: sysrq triggered crash" || got["boot"] != "b1" {
		t.Fatalf("last_restart: %v", got)
	}
}

// A kernel panic or a lockup detector that ended the boot before is a
// problem report of the Shell's first start in the next boot (not of a
// restarted Shell's); a clean end or a reset without a detector's line is
// not.
func TestReportOfTheKernelEndingTheBootBefore(t *testing.T) {
	dir := t.TempDir()
	c := reportsCore(t, dir)
	p := lastboot.Paths{Pstore: filepath.Join(dir, "pstore"), State: c.cfg.StateDir, BootID: filepath.Join(dir, "boot_id")}
	if err := os.MkdirAll(p.Pstore, 0o755); err != nil {
		t.Fatal(err)
	}
	boot := func(id string, pstore map[string]string) {
		t.Helper()
		_ = os.WriteFile(p.BootID, []byte(id+"\n"), 0o644)
		for n, body := range pstore {
			_ = os.WriteFile(filepath.Join(p.Pstore, n), []byte(body), 0o444)
		}
		if _, err := lastboot.Collect(p, time.Now(), t.Logf); err != nil {
			t.Fatal(err)
		}
	}
	shell := func() *Core {
		reportsWritten(t, c)
		c = reportsCore(t, dir)
		c.KeepCrashOutput()
		return c
	}
	boot("b1", nil)
	if reps := shell().Reports(); len(reps) != 0 {
		t.Fatalf("first boot: %+v", reps)
	}
	boot("b2", map[string]string{"dmesg-ramoops-0": "Panic#1 Part1\n<0>[  236.081010] watchdog: BUG: soft lockup - CPU#4 stuck for 23s! [modprobe:611]\n" +
		"<4>[  236.081350] Call trace:\n<4>[  236.081353]  __delay+0x48/0x60 (P)\n<4>[  236.081370]  test_lockup+0x1d0/0x320 [test_lockup]\n" +
		"<0>[  236.081487] Kernel panic - not syncing: softlockup: hung tasks\n"})
	reps := shell().Reports()
	if len(reps) != 1 {
		t.Fatalf("after the lockup: %+v", reps)
	}
	r := reps[0]
	if r.Kind != reportHang || r.Who != reportKernel || r.Reason != "BUG: soft lockup - CPU#4 stuck for 23s! [modprobe:611]" ||
		strings.Join(r.Log, "\n") != "__delay+0x48/0x60 (P)\ntest_lockup+0x1d0/0x320 [test_lockup]" {
		t.Fatalf("report %+v", r)
	}
	if n := c.reportsNotif(); n == nil || n.n.Title != tr.T("The phone froze and restarted") || c.banner != nil {
		t.Fatalf("notification %+v, banner %v", n, c.banner)
	}
	if reps := shell().Reports(); len(reps) != 1 || reps[0].Count != 1 || c.reportsNotif() != nil {
		t.Fatalf("a restarted Shell: %+v, notification %v", reps, c.reportsNotif())
	}
	boot("b3", map[string]string{"dmesg-ramoops-0": "Panic#1 Part1\n<0>[ 57.4] Kernel panic - not syncing: sysrq triggered crash\n"})
	reps = shell().Reports()
	if len(reps) != 2 || reps[1].Kind != reportCrash || reps[1].Who != reportKernel || reps[1].Reason != "Kernel panic - not syncing: sysrq triggered crash" {
		t.Fatalf("after the panic: %+v", reps)
	}
	if n := c.reportsNotif(); n == nil || n.n.Title != tr.T("The phone restarted after a kernel crash") {
		t.Fatalf("notification %+v", n)
	}
	if name, raw := reportText([]*Report{&reps[1]}); !strings.Contains(string(raw), "What:    crash of kernel linux\n") || !strings.Contains(name, "-kernel-crash.txt") {
		t.Fatalf("saved as %s:\n%s", name, raw)
	}
	if err := lastboot.MarkClean(p); err != nil {
		t.Fatal(err)
	}
	boot("b4", map[string]string{"console-ramoops-0": "[ 1.0] INFO: task modprobe:702 blocked for more than 20 seconds.\n"})
	boot("b5", map[string]string{"console-ramoops-0": "[ 1.0] systemd[1]: Started phone-display.service.\n"})
	if reps := shell().Reports(); len(reps) != 2 {
		t.Fatalf("a clean end, then a reset without a detector: %+v", reps)
	}
}

// The bug report's note names a restart after which the PMIC powered the
// phone on cold (the power key), and says nothing of one it reset.
func TestBugreportNoteRestartThatPoweredOff(t *testing.T) {
	d := t.TempDir()
	p := lastboot.Paths{Pstore: filepath.Join(d, "pstore"), State: filepath.Join(d, "state"), BootID: filepath.Join(d, "boot_id"),
		Shutdown: func() string { return lastboot.ShutdownRestart }}
	if err := os.MkdirAll(p.Pstore, 0o755); err != nil {
		t.Fatal(err)
	}
	pon := func(reasons string) func() string {
		return func() string {
			return "<6>[    0.734512] qcom-pon c440000.spmi:pmic@0:pon@800: PON reasons: subtype=0x04 " + reasons + "\n"
		}
	}
	boot := func(id string) {
		t.Helper()
		_ = os.WriteFile(p.BootID, []byte(id+"\n"), 0o644)
		if _, err := lastboot.Collect(p, time.Now(), t.Logf); err != nil {
			t.Fatal(err)
		}
		if err := lastboot.MarkClean(p); err != nil {
			t.Fatal(err)
		}
	}
	if got := devReportRestartNote(""); got != "" {
		t.Fatalf("no state directory: %q", got)
	}
	boot("b1")
	p.KernelLog = pon("pon_reason1=0x80 warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x80 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00 (cold; on: kpd; off: kpdpwr)")
	boot("b2")
	want := "\nlast restart: shut down to restart, but the phone powered off and was started again by the power key (restarts/last.txt)"
	if got := devReportRestartNote(p.State); got != want {
		t.Fatalf("after a restart the power key started:\n%q\nwant\n%q", got, want)
	}
	p.KernelLog = pon("pon_reason1=0x01 warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x02 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00 (cold; on: hard-reset; off: ps-hold)")
	boot("b3")
	if got := devReportRestartNote(p.State); got != "" {
		t.Fatalf("after a restart the PMIC reset: %q", got)
	}
}
