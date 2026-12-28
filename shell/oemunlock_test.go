package shell

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// fakeOEMUnlock stands in for phone-oemunlock (programs/oemunlockcmd):
// frp is a file beside it holding the bit ("" for a board without frp:
// exit 3), and runs lists its calls.
func fakeOEMUnlock(t *testing.T, c *Core, frp string) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
d=$(dirname "$0")
echo "${1:-read}" >> "$d/runs"
[ -f "$d/frp" ] || { echo "phone-oemunlock: no frp partition"; exit 3; }
case "$1" in
on) printf 1 > "$d/frp"; echo "phone-oemunlock: allowed" ;;
off) printf 0 > "$d/frp"; echo "phone-oemunlock: not allowed" ;;
*) if [ "$(cat "$d/frp")" = 1 ]; then echo "phone-oemunlock: allowed"; else echo "phone-oemunlock: not allowed"; fi ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "phone-oemunlock"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if frp != "" {
		setFrp(t, dir, frp)
	}
	c.oem.prog = filepath.Join(dir, "phone-oemunlock")
	return dir
}

func setFrp(t *testing.T, dir, bit string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "frp"), []byte(bit), 0o644); err != nil {
		t.Fatal(err)
	}
}

func frpBit(dir string) string {
	b, _ := os.ReadFile(filepath.Join(dir, "frp"))
	return string(b)
}

func oemRuns(dir string) []string {
	b, _ := os.ReadFile(filepath.Join(dir, "runs"))
	return strings.Fields(string(b))
}

// developerMode turns developer mode on, which reads the bit, and waits
// for the helper's answer.
func (rt *resetTest) developerMode(dir string) {
	rt.t.Helper()
	n := len(oemRuns(dir))
	if err := rt.c.settingsSet(ui.SettingDeveloperMode, 1); err != nil {
		rt.t.Fatal(err)
	}
	rt.pump("the bit read", func() bool { return len(oemRuns(dir)) > n && !rt.c.oem.busy })
}

func oemShown(c *Core) (map[string]any, bool) {
	v, ok := c.developerView()[ui.SettingOEMUnlock].(map[string]any)
	return v, ok
}

// No switch where the helper finds no frp partition, and the helper is not
// run at all on a developer machine.
func TestOEMUnlockOnlyWithFrp(t *testing.T) {
	rt := newResetTest(t)
	c := rt.c
	dir := fakeOEMUnlock(t, c, "")
	rt.developerMode(dir)
	if v, ok := oemShown(c); ok {
		t.Fatalf("a switch without frp: %v", v)
	}
	var got error
	if !c.oemSetting(ui.SettingArgs{Key: ui.SettingOEMUnlock, Value: 1}, func(err error) { got = err }) || !errors.Is(got, errNoOEMUnlock) || len(c.overlays) != 0 {
		t.Fatalf("turned on without frp: %v %T", got, c.overlays)
	}
	c.oem = oemUnlock{}
	c.startOEMUnlock()
	if c.cfg.SKU.ID == "" && c.oem.prog != "" {
		t.Fatalf("a developer machine runs %s", c.oem.prog)
	}
}

// On takes the lock-screen PIN on the system's screen and then the system's
// own confirmation (keys from a computer answer neither); backing out
// writes nothing. Off takes neither. The switch shows what the helper read
// back.
func TestOEMUnlockTakesThePIN(t *testing.T) {
	rt := newResetTest(t)
	c := rt.c
	dir := fakeOEMUnlock(t, c, "0")
	rt.developerMode(dir)
	if v, ok := oemShown(c); !ok || v["allowed"] != false || v["theft"] != false {
		t.Fatalf("the switch: %v %v", v, ok)
	}
	if r, err := rt.ks.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatal(r, err)
	}
	c.lock.pin = true
	var got []error
	done := func(err error) { got = append(got, err) }
	on := ui.SettingArgs{Key: ui.SettingOEMUnlock, Value: 1}
	if !c.oemSetting(on, done) {
		t.Fatal("oem_unlock is not the switch's")
	}
	pad, ok := overlayOf[*lockSetOverlay](c)
	if !ok || pad.op != "oemunlock" {
		t.Fatalf("no PIN screen: %T", c.overlays)
	}
	rt.pin(pad, "1111")
	rt.pump("the key service", func() bool { return !pad.busy })
	if _, ok := overlayOf[*lockSetOverlay](c); !ok || len(got) != 0 {
		t.Fatal("a wrong PIN went on")
	}
	rt.pin(pad, "2468")
	rt.pump("the key service", func() bool { return !pad.busy })
	o := rt.confirmShown()
	if !strings.Contains(o.text, tr.T("Allow OEM unlocking?")) {
		t.Fatalf("confirmation %q", o.text)
	}
	if c.overlayTakes(o, Key{Name: KeyEnter, Injected: true}) {
		t.Fatal("a computer's key answered the confirmation")
	}
	o.key(c, Named(KeyEsc))
	if len(got) != 1 || !ui.Cancelled(got[0]) || frpBit(dir) != "0" {
		t.Fatalf("backing out: %v, frp %q", got, frpBit(dir))
	}

	c.oemSetting(on, done)
	pad, _ = overlayOf[*lockSetOverlay](c)
	rt.pin(pad, "2468")
	rt.pump("the key service", func() bool { return !pad.busy })
	rt.confirmShown().key(c, Named(KeyEnter))
	rt.pump("the helper", func() bool { return len(got) == 2 })
	if got[1] != nil || frpBit(dir) != "1" {
		t.Fatalf("on: %v, frp %q", got[1], frpBit(dir))
	}
	if v, _ := oemShown(c); v["allowed"] != true {
		t.Fatalf("the switch after on: %v", v)
	}

	c.oemSetting(ui.SettingArgs{Key: ui.SettingOEMUnlock, Value: 0}, done)
	if len(c.overlays) != 0 {
		t.Fatalf("off asks: %T", c.overlays)
	}
	rt.pump("the helper", func() bool { return len(got) == 3 })
	if got[2] != nil || frpBit(dir) != "0" {
		t.Fatalf("off: %v, frp %q", got[2], frpBit(dir))
	}
	if r := oemRuns(dir); strings.Join(r, " ") != "read on off" {
		t.Fatalf("the helper's runs: %q", r)
	}

	c.setMinor(true)
	var minor error
	c.oemSetting(on, func(err error) { minor = err })
	if minor == nil || len(c.overlays) != 0 || frpBit(dir) != "0" {
		t.Fatalf("minor mode: %v %T", minor, c.overlays)
	}
}

// Not offered while the anti-theft lock is on; the lock coming on turns
// it off; a bit found on under the lock is shown as on, to be turned off.
func TestOEMUnlockAndTheAntiTheftLock(t *testing.T) {
	rt := newResetTest(t)
	c := rt.c
	dir := fakeOEMUnlock(t, c, "1")
	rt.developerMode(dir)
	if !c.oem.allowed {
		t.Fatal("the bit on is not read as allowed")
	}
	rt.arm()
	rt.pump("the switch off", func() bool { return frpBit(dir) == "0" && !c.oem.busy })
	if v, _ := oemShown(c); v["allowed"] != false || v["theft"] != true {
		t.Fatalf("under the lock: %v", v)
	}
	var got error
	c.oemSetting(ui.SettingArgs{Key: ui.SettingOEMUnlock, Value: 1}, func(err error) { got = err })
	if got == nil || got.Error() != tr.T("Not while the anti-theft lock is on: sign out of the Kario account first") || len(c.overlays) != 0 || frpBit(dir) != "0" {
		t.Fatalf("on under the lock: %v %T frp %q", got, c.overlays, frpBit(dir))
	}
	setFrp(t, dir, "1")
	rt.developerMode(dir)
	if v, _ := oemShown(c); v["allowed"] != true || v["theft"] != true || frpBit(dir) != "1" {
		t.Fatalf("found on under the lock: %v, frp %q", v, frpBit(dir))
	}
}

// Developer mode going off turns it off, and so does a factory reset.
func TestOEMUnlockOffWithDeveloperModeAndReset(t *testing.T) {
	rt := newResetTest(t)
	c := rt.c
	dir := fakeOEMUnlock(t, c, "1")
	rt.developerMode(dir)
	if err := c.settingsSet(ui.SettingDeveloperMode, 0); err != nil {
		t.Fatal(err)
	}
	rt.pump("the switch off", func() bool { return frpBit(dir) == "0" && !c.oem.busy })
	setFrp(t, dir, "1")
	c.resetSetting(ui.SettingArgs{Key: ui.SettingFactoryReset, Value: 1}, func(error) {})
	rt.confirmShown().key(c, Named(KeyEnter))
	rt.pump("the restart", func() bool { return rt.restarts == 1 })
	if frpBit(dir) != "0" {
		t.Fatalf("after the reset frp is %q", frpBit(dir))
	}
}

// The selftest's steps: require-frp skips without the helper or without a
// partition named frp; oem-unlock takes the helper's answer and the
// partition's last byte, and fails where the two disagree.
func TestOEMUnlockSteps(t *testing.T) {
	c := snapCore(t)
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	run := func(script string) (string, string) {
		t.Helper()
		r.Run("== oem\n" + script)
		if len(r.Cases) != 1 {
			t.Fatalf("%q: cases %v\n%s", script, r.Cases, out.String())
		}
		return r.Cases[0].Status, r.Cases[0].Message
	}
	c.oem = oemUnlock{}
	if got, m := run("require-frp\noem-unlock allowed\n"); got != "SKIP" || m != "needs frp: phone-oemunlock runs on a phone only" {
		t.Fatalf("a developer machine: %s %q", got, m)
	}
	dir := fakeOEMUnlock(t, c, "")
	if got, m := run("require-frp\noem-unlock allowed\n"); got != "SKIP" || m != "needs frp: no partition is named frp" {
		t.Fatalf("no frp: %s %q", got, m)
	}
	setFrp(t, dir, "0")
	oldBlock, oldDev := frpBlock, frpDev
	t.Cleanup(func() { frpBlock, frpDev = oldBlock, oldDev })
	sys := t.TempDir()
	frpBlock, frpDev = filepath.Join(sys, "class", "block"), filepath.Join(sys, "dev")
	for dev, uevent := range map[string]string{"vda": "MAJOR=254\nDEVNAME=vda\nDEVTYPE=disk\n", "vdb1": "MAJOR=254\nDEVNAME=vdb1\nDEVTYPE=partition\nPARTNAME=frp\n"} {
		if err := os.MkdirAll(filepath.Join(frpBlock, dev), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(frpBlock, dev, "uevent"), []byte(uevent), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The helper's file stands for the partition: "0" and "1" end in the bit.
	if err := os.MkdirAll(frpDev, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "frp"), filepath.Join(frpDev, "vdb1")); err != nil {
		t.Fatal(err)
	}
	if got, m := run("require-frp\noem-unlock not-allowed\n"); got != "PASS" {
		t.Fatalf("not allowed: %s %q\n%s", got, m, out.String())
	}
	if want := "PHONE-OEMUNLOCK: not allowed; the last byte of " + filepath.Join(frpDev, "vdb1") + " (frp) is 0x30\n"; !strings.Contains(out.String(), want) {
		t.Fatalf("no %q in\n%s", want, out.String())
	}
	if got, m := run("oem-unlock allowed\n"); got != "FAIL" || !strings.Contains(m, `phone-oemunlock says "phone-oemunlock: not allowed" (<nil>), not allowed`) {
		t.Fatalf("allowed while not: %s %q", got, m)
	}
	setFrp(t, dir, "1")
	if got, m := run("oem-unlock allowed\n"); got != "PASS" {
		t.Fatalf("allowed: %s %q\n%s", got, m, out.String())
	}
	if err := os.Remove(filepath.Join(frpDev, "vdb1")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(frpDev, "vdb1"), []byte{0xa5, 0xfe}, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, m := run("oem-unlock allowed\n"); got != "FAIL" || !strings.Contains(m, "phone-oemunlock says allowed, but the last byte of "+filepath.Join(frpDev, "vdb1")+" (frp) is 0xfe") {
		t.Fatalf("the partition disagrees: %s %q", got, m)
	}
	if got, m := run("oem-unlock on\n"); got != "FAIL" || !strings.Contains(m, "usage: oem-unlock allowed|not-allowed") {
		t.Fatalf("a wrong word: %s %q", got, m)
	}
	if runs := oemRuns(dir); strings.Join(runs, " ") != "read read read read read read" {
		t.Fatalf("the helper's runs: %v", runs)
	}
}
