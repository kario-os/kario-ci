package lastbootcmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/lastboot"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
)

func TestBootShutdownShow(t *testing.T) {
	d := t.TempDir()
	p := lastboot.Paths{Pstore: filepath.Join(d, "pstore"), State: filepath.Join(d, "state"), BootID: filepath.Join(d, "boot_id")}
	if err := os.MkdirAll(p.Pstore, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := func(want int, args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if got := run(args, &out, p); got != want {
			t.Fatalf("phone-lastboot %v: exit %d, want %d\n%s", args, got, want, out.String())
		}
		return out.String()
	}
	setBoot := func(id string) {
		if err := os.WriteFile(p.BootID, []byte(id+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	setBoot("b1")
	cmd(1, "show")
	cmd(2, "reboot")
	if out := cmd(0, "boot"); !strings.Contains(out, "the boot before (no record) ended: normal") {
		t.Fatalf("first boot: %s", out)
	}
	cmd(0, "shutdown")
	setBoot("b2")
	cmd(0, "boot")
	if err := os.WriteFile(filepath.Join(p.Pstore, "dmesg-ramoops-0"), []byte("Panic#1 Part1\n<0>[ 5.0] Kernel panic - not syncing: sysrq triggered crash\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	// Not shut down: the panic, read in the next boot.
	setBoot("b3")
	out := cmd(0, "boot")
	if !strings.Contains(out, "the boot before (b2) ended: panic (Kernel panic - not syncing: sysrq triggered crash)") ||
		!strings.Contains(out, "pstore's dmesg-ramoops-0 kept in "+filepath.Join(p.State, "crashes", "b2")) {
		t.Fatalf("after the panic: %s", out)
	}
	out = cmd(0, "show")
	if !strings.Contains(out, "this boot: b3, shut down: false") || !strings.Contains(out, "last restart: panic (Kernel panic") ||
		!strings.Contains(out, "kept: "+filepath.Join(p.State, "crashes", "b2")+": dmesg-ramoops-0 restart.json") {
		t.Fatalf("show: %s", out)
	}
	// Not shut down again, the console kept, no panic: a reset, cause unknown.
	if err := os.WriteFile(filepath.Join(p.Pstore, "console-ramoops-0"), []byte("[ 9.0] sysrq: Resetting\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	setBoot("b4")
	if out := cmd(0, "boot"); !strings.Contains(out, "the boot before (b3) ended: reset\n") {
		t.Fatalf("after the reset: %s", out)
	}
	// The watchdog's driver found its timer had reset the machine.
	p.Watchdogs = filepath.Join(d, "watchdog")
	if err := os.MkdirAll(filepath.Join(p.Watchdogs, "watchdog0"), 0o755); err != nil {
		t.Fatal(err)
	}
	for f, v := range map[string]string{"identity": "i6300ESB timer\n", "bootstatus": "32\n"} {
		if err := os.WriteFile(filepath.Join(p.Watchdogs, "watchdog0", f), []byte(v), 0o444); err != nil {
			t.Fatal(err)
		}
	}
	setBoot("b5")
	if out := cmd(0, "boot"); !strings.Contains(out, "the boot before (b4) ended: watchdog (reset by i6300ESB timer)") {
		t.Fatalf("after the watchdog: %s", out)
	}
	if out := cmd(0, "show"); !strings.Contains(out, "last restart: watchdog (reset by i6300ESB timer) (boot b4,") {
		t.Fatalf("show: %s", out)
	}
}

// The PMIC's reasons in this boot's kernel log (kario-bsp's qcom-pon
// line): boot and show say them and the cause they prove.
func TestBootSaysThePMIC(t *testing.T) {
	d := t.TempDir()
	p := lastboot.Paths{Pstore: filepath.Join(d, "pstore"), State: filepath.Join(d, "state"), BootID: filepath.Join(d, "boot_id")}
	if err := os.MkdirAll(p.Pstore, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"b1", "b2"} {
		if err := os.WriteFile(p.BootID, []byte(id+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if id == "b2" {
			p.KernelLog = func() string {
				return "<6>[    0.734512] qcom-pon c440000.spmi:pmic@0:pon@800: PON reasons: subtype=0x04 pon_reason1=0x01 warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x80 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00 (cold; on: hard-reset; off: kpdpwr)\n"
			}
		}
		var out bytes.Buffer
		if run([]string{"boot"}, &out, p) != 0 {
			t.Fatalf("boot %s: %s", id, out.String())
		}
		if id == "b2" && !strings.Contains(out.String(), "the boot before (b1) ended: reset (cause: power-key)\n"+
			"phone-lastboot: the PMIC's reasons: subtype=0x04 pon_reason1=0x01 warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x80 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00 (cold; on: hard-reset; off: kpdpwr)\n") {
			t.Fatalf("boot: %s", out.String())
		}
	}
	var out bytes.Buffer
	if run([]string{"show"}, &out, p) != 0 || !strings.Contains(out.String(), "last restart: reset (cause: power-key) (boot b1,") ||
		!strings.Contains(out.String(), "\nthe PMIC's reasons: subtype=0x04 pon_reason1=0x01 ") {
		t.Fatalf("show: %s", out.String())
	}
}

// The shutdown says what it shuts down to; the next boot says what the
// PMIC proves came of it where that was something else: a restart after
// which the power key turned the phone on powered off.
func TestShutdownToWhat(t *testing.T) {
	d := t.TempDir()
	p := lastboot.Paths{Pstore: filepath.Join(d, "pstore"), State: filepath.Join(d, "state"), BootID: filepath.Join(d, "boot_id"),
		Shutdown: func() string { return lastboot.ShutdownRestart }}
	if err := os.MkdirAll(p.Pstore, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if got := run(args, &out, p); got != 0 {
			t.Fatalf("phone-lastboot %v: exit %d\n%s", args, got, out.String())
		}
		return out.String()
	}
	pon := func(reason1 string) func() string {
		return func() string {
			return "<6>[    0.734512] qcom-pon c440000.spmi:pmic@0:pon@800: PON reasons: subtype=0x04 pon_reason1=" + reason1 + " warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x02 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00\n"
		}
	}
	for _, b := range []struct{ id, reason1, want string }{
		{"b1", "", "the boot before (no record) ended: normal\n"},
		{"b2", "0x01", "the boot before (b1) ended: normal (shut down to restart)\n" +
			"phone-lastboot: the PMIC's reasons: subtype=0x04 pon_reason1=0x01 warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x02 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00 (cold; on: hard-reset; off: ps-hold)\n"},
		{"b3", "0x80", "the boot before (b2) ended: normal (shut down to restart; instead: power-off)\n" +
			"phone-lastboot: the PMIC's reasons: subtype=0x04 pon_reason1=0x80 warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x02 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00 (cold; on: kpd; off: ps-hold)\n" +
			"phone-lastboot: the boot before: shut down to restart, but the phone powered off and was started again by the power key\n"},
	} {
		if err := os.WriteFile(p.BootID, []byte(b.id+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		p.KernelLog = nil
		if b.reason1 != "" {
			p.KernelLog = pon(b.reason1)
		}
		if out := cmd("boot"); !strings.HasSuffix(out, b.want) {
			t.Fatalf("boot %s:\n%s\nwant it to end\n%s", b.id, out, b.want)
		}
		if b.id == "b3" {
			break
		}
		if out := cmd("shutdown"); out != "phone-lastboot: this boot ended as it should: shutting down to restart\n" {
			t.Fatalf("shutdown: %q", out)
		}
	}
	if out := cmd("show"); !strings.Contains(out, "this boot: b3, shut down: false\n") ||
		!strings.Contains(out, "last restart: normal (shut down to restart; instead: power-off) (boot b2,") {
		t.Fatalf("show: %s", out)
	}
	p.Shutdown = func() string { return lastboot.ShutdownPowerOff }
	cmd("shutdown")
	if out := cmd("show"); !strings.Contains(out, "this boot: b3, shut down: true (to power off)\n") {
		t.Fatalf("show after the power-off: %s", out)
	}
}

// phone-charger-generator asks, before boot has run, what the boot before
// was shut down to: a restart that a charger powered on again (the 6T,
// 39-oneplus-6t.md §16.24) boots the system, a power-off charger mode.
func TestAsked(t *testing.T) {
	d := t.TempDir()
	p := lastboot.Paths{Pstore: filepath.Join(d, "pstore"), State: filepath.Join(d, "state"), BootID: filepath.Join(d, "boot_id")}
	if err := os.MkdirAll(p.Pstore, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if got := run(args, &out, p); got != 0 {
			t.Fatalf("phone-lastboot %v: exit %d\n%s", args, got, out.String())
		}
		return out.String()
	}
	for _, b := range []struct {
		id, shutdown, pon, before, after string
	}{
		{"b1", lastboot.ShutdownRestart, "", "", ""},
		{"b2", lastboot.ShutdownPowerOff, "0x10", "restart\n", "phone-lastboot: the boot before: shut down to restart, but the phone powered off and was started again by a charger (USB)\n"},
		{"b3", "", "0x10", "power-off\n", "phone-lastboot: the boot before (b2) ended: normal (shut down to power off)\n"},
		{"b4", "", "", "", ""},
	} {
		if err := os.WriteFile(p.BootID, []byte(b.id+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		p.KernelLog = nil
		if b.pon != "" {
			p.KernelLog = func() string {
				return "<6>[    0.734512] qcom-pon c440000.spmi:pmic@0:pon@800: PON reasons: subtype=0x04 pon_reason1=" + b.pon + " warm_reset_reason1=0x00 off_reason=0x80 poff_reason1=0x02 fault_reason1=0x00 fault_reason2=0x00 s3_reset_reason=0x00\n"
			}
		}
		if got := cmd("asked"); got != b.before {
			t.Fatalf("boot %s, before boot: asked %q, want %q", b.id, got, b.before)
		}
		if out := cmd("boot"); !strings.Contains(out, b.after) {
			t.Fatalf("boot %s:\n%s\nwant\n%s", b.id, out, b.after)
		}
		if got := cmd("asked"); got != b.before {
			t.Fatalf("boot %s, after boot: asked %q, want %q", b.id, got, b.before)
		}
		if b.shutdown != "" {
			p.Shutdown = func() string { return b.shutdown }
			cmd("shutdown")
		}
	}
}

// phone-display.service's ExecStopPost: systemd's watchdog aborted the
// Shell, the stop is kept; a stop systemd asked for is not.
func TestShellStopped(t *testing.T) {
	d := t.TempDir()
	p := lastboot.Paths{State: filepath.Join(d, "state"), BootID: filepath.Join(d, "boot_id")}
	if err := os.WriteFile(p.BootID, []byte("b1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := func(want int, args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if got := run(args, &out, p); got != want {
			t.Fatalf("phone-lastboot %v: exit %d, want %d\n%s", args, got, want, out.String())
		}
		return out.String()
	}
	t.Setenv("SERVICE_RESULT", "success")
	t.Setenv("EXIT_CODE", "killed")
	t.Setenv("EXIT_STATUS", "TERM")
	if out := cmd(0, "shell-stopped"); out != "" {
		t.Fatalf("a clean stop: %q", out)
	}
	if _, err := os.Stat(filepath.Join(p.State, lastboot.Dir, lastboot.ShellFile)); err == nil {
		t.Fatal("a clean stop kept")
	}
	t.Setenv("SERVICE_RESULT", "watchdog")
	t.Setenv("EXIT_STATUS", "ABRT")
	if out := cmd(0, "shell-stopped"); !strings.Contains(out, "the Shell stopped: watchdog (killed ABRT), kept in "+filepath.Join(p.State, "crashes", "shell.json")) {
		t.Fatalf("the watchdog's stop: %q", out)
	}
	s, ok := lastboot.LastShellStop(p.State, "b1")
	if !ok || s.Result != "watchdog" || s.Code != "killed" || s.Status != "ABRT" || time.Since(s.Time) > time.Minute {
		t.Fatalf("kept %+v %v", s, ok)
	}
}

// A store that does not answer (a FIFO nobody writes stands for it) does
// not hold up the Shell's restart past shellStopWait.
func TestShellStoppedDoesNotWait(t *testing.T) {
	d := t.TempDir()
	p := lastboot.Paths{State: filepath.Join(d, "state"), BootID: filepath.Join(d, "boot_id")}
	if err := os.WriteFile(p.BootID, []byte("b1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(p.State, lastboot.Dir, lastboot.ShellFile)
	if err := os.MkdirAll(filepath.Dir(fifo), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() {
		if f, err := os.OpenFile(fifo, os.O_WRONLY, 0); err == nil {
			f.Close()
		}
		// The write run gave up on goes on once the FIFO answers; its
		// rename must be done before TempDir's cleanup removes the tree.
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if fi, err := os.Lstat(fifo); err == nil && fi.Mode().IsRegular() {
				return
			}
		}
		t.Error("the write shell-stopped gave up on did not end")
	})
	old := shellStopWait
	shellStopWait = 200 * time.Millisecond
	t.Cleanup(func() { shellStopWait = old })
	t.Setenv("SERVICE_RESULT", "watchdog")
	var out bytes.Buffer
	start := time.Now()
	if got := run([]string{"shell-stopped"}, &out, p); got != 1 || !strings.Contains(out.String(), "not kept within 200ms") {
		t.Fatalf("exit %d: %s", got, out.String())
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("took %s", took)
	}
}

// boot turns the lockup detectors' panics off where pstore has no backend;
// show lists the frames under a detector's line.
func TestBootGuardsLockupPanics(t *testing.T) {
	d := t.TempDir()
	p := lastboot.Paths{Pstore: filepath.Join(d, "pstore"), State: filepath.Join(d, "state"), BootID: filepath.Join(d, "boot_id"),
		Sysctl: filepath.Join(d, "sys"), Backend: filepath.Join(d, "backend")}
	for _, dir := range []string{p.Pstore, p.Sysctl} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, s string) {
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(p.BootID, "b1\n")
	write(p.Backend, "(null)\n")
	write(filepath.Join(p.Sysctl, "softlockup_panic"), "1\n")
	var out bytes.Buffer
	if run([]string{"boot"}, &out, p) != 0 || !strings.Contains(out.String(), "no pstore backend, softlockup_panic set to 0") {
		t.Fatalf("boot: %s", out.String())
	}
	if raw, _ := os.ReadFile(filepath.Join(p.Sysctl, "softlockup_panic")); string(raw) != "0\n" {
		t.Fatalf("softlockup_panic %q", raw)
	}
	write(p.BootID, "b2\n")
	write(filepath.Join(p.Pstore, "console-ramoops-0"), "[ 842.1] INFO: task modprobe:702 blocked for more than 20 seconds.\n[ 842.2] Call trace:\n[ 842.3]  __switch_to+0xf0/0x158 (T)\n[ 842.4]  schedule+0x34/0x110\n")
	out.Reset()
	if run([]string{"boot"}, &out, p) != 0 {
		t.Fatalf("boot: %s", out.String())
	}
	out.Reset()
	if run([]string{"show"}, &out, p) != 0 ||
		!strings.Contains(out.String(), "last restart: watchdog (INFO: task modprobe:702 blocked for more than 20 seconds.)") ||
		!strings.Contains(out.String(), "\n  __switch_to+0xf0/0x158 (T)\n  schedule+0x34/0x110\n") {
		t.Fatalf("show: %s", out.String())
	}
}

// With the crash store locked (43-phone-partitions.md §11.3) show says so
// rather than showing a record, and boot keeps nothing and leaves pstore.
func TestCrashStoreLocked(t *testing.T) {
	d := t.TempDir()
	p := lastboot.Paths{Pstore: filepath.Join(d, "pstore"), State: filepath.Join(d, "state"), BootID: filepath.Join(d, "boot_id")}
	if err := os.MkdirAll(p.Pstore, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.BootID, []byte("b1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if run([]string{"boot"}, &out, p) != 0 {
		t.Fatalf("boot: %s", out.String())
	}
	crashes := filepath.Join(p.State, lastboot.Dir)
	statefiletest.Encrypt(t, map[string]statefile.Crypt{crashes: statefile.Locked})
	out.Reset()
	if run([]string{"show"}, &out, p) != 1 || !strings.Contains(out.String(), crashes+": "+statefile.ErrLocked.Error()) {
		t.Errorf("show: %s", out.String())
	}
	if err := os.WriteFile(p.BootID, []byte("b2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Pstore, "dmesg-ramoops-0"), []byte("Panic#1 Part1\n<0>[ 5.0] Kernel panic - not syncing: sysrq triggered crash\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if run([]string{"boot"}, &out, p) != 1 || !strings.Contains(out.String(), "pstore left as it is") {
		t.Errorf("boot: %s", out.String())
	}
	if _, err := os.Stat(filepath.Join(p.Pstore, "dmesg-ramoops-0")); err != nil {
		t.Errorf("pstore: %v", err)
	}
}
