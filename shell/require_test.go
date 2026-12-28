package shell

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/factory"
)

// require-previous goes on from a case of its own part only: the
// background jobs case (the second of its part) goes on from the weather
// case, which the chroot on Nura skipped (no location receiver the script
// can move), and it went on from the last case of the part before, failing
// at its first step. With only cases skipped for the environment before it
// in its part it is skipped too, saying which and why, also under --only,
// which runs the cases it goes on from (onlyCases).
func TestRequirePreviousStaysInItsPart(t *testing.T) {
	if !alone(t) {
		return
	}
	script := "== one\nsleep 10\n#part next\n== two\nrequire-env KARIO_TEST_NEVER_SET\nsleep 10\n" +
		"== three\nrequire-previous\nsleep 10\n== four\nsleep 10\n== five\nrequire-previous\nsleep 10\n"
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run(script)
	if got, want := caseLine(r.Cases), "one PASS, two SKIP, three SKIP, four PASS, five PASS"; got != want {
		t.Fatalf("cases %s, want %s\n%s", got, want, out.String())
	}
	if m := r.Cases[2].Message; m != previousFailed+": two (needs env KARIO_TEST_NEVER_SET)" {
		t.Errorf("three skipped for %q", m)
	}
	r.Only = regexp.MustCompile("three")
	r.Run(script)
	if got, want := caseLine(r.Cases), "one SKIP, two SKIP, three SKIP, four SKIP, five SKIP"; got != want {
		t.Errorf("--only three: %s, want %s\n%s", got, want, out.String())
	}
	if m := r.Cases[2].Message; m != previousFailed+": two (needs env KARIO_TEST_NEVER_SET)" {
		t.Errorf("--only three: three skipped for %q", m)
	}
}

// --only runs a case that goes on from the one before it (require-previous)
// after the cases it goes on from, as in the whole script: the chat
// sample's message menu case, the pay code's and the pinyin input's each
// failed alone at their first wait (2026-12-15), for the menu, the wallet
// or the chat the case before opens. The walk back stays in the part and
// passes a case that may be skipped for the environment.
func TestOnlyRunsWhatACaseGoesOnFrom(t *testing.T) {
	if !alone(t) {
		return
	}
	script := "sleep 10\n#part a\n== opens\nat sys.idle 8000\nkey enter\nat sys.menu\n" +
		"== menu\nrequire-previous\nat sys.menu 1000\nkey f4\nat sys.idle\n== other\nsleep 10\n" +
		"#part b\n== b plain\nsleep 10\n== b env\nrequire-env KARIO_TEST_NEVER_SET\nsleep 10\n" +
		"== b goes on\nrequire-previous\nsleep 10\n== b later\nsleep 10\n" +
		"#part c\n== c first\nrequire-previous\nsleep 10\n"
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out, Only: regexp.MustCompile("^(menu|b goes on|c first)$")}
	r.Run(script)
	want := "opens PASS, menu PASS, other SKIP, b plain PASS, b env SKIP, b goes on PASS, b later SKIP, c first PASS"
	if got := caseLine(r.Cases); got != want {
		t.Fatalf("cases %s, want %s\n%s", got, want, out.String())
	}
	if !strings.Contains(out.String(), `(require-previous): "opens", "b plain", "b env"`+"\n") {
		t.Errorf("the run does not say which cases it added:\n%s", out.String())
	}
	run, added := onlyCases(script, regexp.MustCompile("^other$"))
	if len(added) != 0 || len(run) != 1 || !run[3] {
		t.Errorf("a case going on from none: %v %v", run, added)
	}
}

// The kernel features case holds the image to its own kernel's: another
// system's kernel (the chroot kit runs Nura's, which has no Landlock) is
// reported, with what it lacks, and the case skipped; the image's own
// still fails for what it lacks.
func TestRequireOwnKernel(t *testing.T) {
	if !alone(t) {
		return
	}
	mods := t.TempDir()
	_ = os.MkdirAll(filepath.Join(mods, "6.18.0-yocto"), 0o755)
	if f := foreignKernel(mods, "6.18.0-yocto"); f != "" {
		t.Errorf("the image's kernel: %q", f)
	}
	f := foreignKernel(mods, "7.1.0-rc1-sdm845")
	if !strings.Contains(f, filepath.Join(mods, "7.1.0-rc1-sdm845")) {
		t.Errorf("another system's kernel: %q", f)
	}
	c := snapCore(t)
	c.kernel.Release, c.kernel.Foreign = "7.1.0-rc1-sdm845", f
	c.kernel.Missing = map[string]string{"landlock": "no Landlock (Linux 5.13)"}
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	r.Run("== kernel\nrequire-own-kernel\nkernel missing none\n")
	if got := caseLine(r.Cases); got != "kernel SKIP" {
		t.Fatalf("another system's kernel: %s\n%s", got, out.String())
	}
	if m := r.Cases[0].Message; !strings.Contains(m, "7.1.0-rc1-sdm845") || !strings.Contains(m, "it lacks landlock (no Landlock (Linux 5.13))") {
		t.Errorf("skipped for %q", m)
	}
	if rep := c.CompatReport(r.Cases, true); rep.Sandbox.Foreign != f {
		t.Errorf("the report's sandbox: %+v", rep.Sandbox)
	}
	c.kernel.Foreign = ""
	r.Run("== kernel\nrequire-own-kernel\nkernel missing none\n")
	if got := caseLine(r.Cases); got != "kernel FAIL" {
		t.Fatalf("the image's own kernel: %s\n%s", got, out.String())
	}
}

// A case of what Android's 5.10 kernel lacks runs on that kernel alone,
// and the mainline kernel's on it.
func TestRequireLinux(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	c.kernel.Missing = map[string]string{"landlock": "no Landlock (Linux 5.13)"}
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	for _, k := range []struct{ release, mainline, gki string }{
		{"5.10.272-android12-9", "SKIP", "PASS"},
		{"6.18.2-yocto-standard", "FAIL", "SKIP"},
		{"5.15.223", "SKIP", "SKIP"},
	} {
		c.kernel.Release = k.release
		r.Run("== mainline\nrequire-linux 6.12\nkernel missing none\n")
		mainline := caseLine(r.Cases)
		r.Run("== gki\nrequire-linux 5.10 5.13\nkernel missing landlock\n")
		if got, want := mainline+", "+caseLine(r.Cases), "mainline "+k.mainline+", gki "+k.gki; got != want {
			t.Errorf("Linux %s: %s, want %s\n%s", k.release, got, want, out.String())
		}
	}
	r.Run("== bad\nrequire-linux 6\nkernel missing landlock\n")
	if m := r.Cases[0].Message; caseLine(r.Cases) != "bad SKIP" || !strings.Contains(m, "not <from> [<below>]") {
		t.Errorf("a bad version: %s %q", caseLine(r.Cases), m)
	}
}

// With the firewall, a mobile data block holds on the links that count as
// mobile: the chroot's probe packets left by Nura's Wi-Fi (the data usage
// counted the store's 384 bytes as Wi-Fi), so a block let them through, as
// it should. The cases sending them say so instead of failing.
func TestRequireMobileRoute(t *testing.T) {
	c := snapCore(t)
	if off := c.mobileRouteOff(); off != "" {
		t.Errorf("without the firewall (the Shell's policy is checked): %q", off)
	}
	old := probeRoute
	t.Cleanup(func() { probeRoute = old })
	c.traffic = &traffic{}
	t.Cleanup(func() { c.traffic = nil })
	for dev, want := range map[string]string{"eth0": "", "rmnet_data0": "", "wlan0": "leave by wlan0, which counts as Wi-Fi"} {
		probeRoute = func() (string, error) { return dev, nil }
		if off := c.mobileRouteOff(); want == "" && off != "" || want != "" && !strings.Contains(off, want) {
			t.Errorf("by %s: %q, want %q", dev, off, want)
		}
	}
	probeRoute = func() (string, error) { return "", errors.New("network is unreachable") }
	if off := c.mobileRouteOff(); !strings.Contains(off, "no route") {
		t.Errorf("no route: %q", off)
	}
}

// The VPN's device cases send packets outside the tunnel (an app it leaves
// out; one the kill switch refuses): on the 6T, with no route for them,
// the kernel refused both at once (network unreachable) and the cases
// failed. Without a route they are skipped, saying why; elsewhere the
// policies are checked and no route is needed.
func TestRequireDirectRoute(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	old, kind, loaded := directRoute, c.vpn.kind, c.radios.data.loaded
	t.Cleanup(func() { directRoute, c.vpn.kind, c.traffic, c.radios.data.loaded = old, kind, nil, loaded })
	// The stand-in firewall has no counters for data usage to read.
	c.radios.data.loaded = false
	asked := 0
	directRoute = func() (string, error) { asked++; return "", errors.New("netlink receive: network is unreachable") }
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	c.vpn.kind = "sim"
	r.Run("== direct\nrequire-direct-route\n")
	if got := caseLine(r.Cases); got != "direct PASS" || asked != 0 {
		t.Fatalf("the simulated VPN: %s, the route asked %d times\n%s", got, asked, out.String())
	}
	c.vpn.kind, c.traffic = "networkd", &traffic{}
	r.Run("== direct\nrequire-direct-route\nvpn-route com.phone.browser direct 100\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "direct SKIP" || !strings.Contains(m, "needs direct-route: no route for the packets to 192.0.2.1") || !strings.Contains(m, "network is unreachable") {
		t.Fatalf("no route outside the tunnel: %s %q\n%s", got, m, out.String())
	}
	directRoute = func() (string, error) { return "qmapmux0.0", nil }
	r.Run("== direct\nrequire-direct-route\n")
	if got := caseLine(r.Cases); got != "direct PASS" {
		t.Fatalf("by the mobile data link: %s\n%s", got, out.String())
	}
}

// The VPN case runs with either backend and says why where there is none
// (the chroot: no systemd-networkd on Nura's bus).
func TestRequireVPNKinds(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	kind := c.vpn.kind
	t.Cleanup(func() { c.vpn.kind, c.vpn.none = kind, "" })
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	c.vpn.kind = "sim"
	r.Run("== both\nrequire-vpn sim networkd\n== device\nrequire-vpn networkd\n")
	if got := caseLine(r.Cases); got != "both PASS, device SKIP" {
		t.Fatalf("sim: %s\n%s", got, out.String())
	}
	if m := r.Cases[0].Message; m != "" {
		t.Errorf("a case that passed has the message %q (the report's cases said \"needs previous \")", m)
	}
	c.vpn.kind, c.vpn.none = "", "no systemd-networkd on the system bus"
	r.Run("== both\nrequire-vpn sim networkd\n")
	if m := r.Cases[0].Message; r.Cases[0].Status != "SKIP" || !strings.Contains(m, "none (no systemd-networkd on the system bus)") {
		t.Errorf("no VPN: %s %q", r.Cases[0].Status, m)
	}
}

// wifi-ap puts the access point up on the simulated Wi-Fi or a second
// radio of iwd's; without Wi-Fi the case says so (the chroot: the Shell runs
// none there, Nura's NetworkManager has the radio).
func TestRequireWifiAP(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	w := c.wifi
	t.Cleanup(func() { c.wifi = w })
	c.wifi = newSimWifi()
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	r.Run("== ap\nrequire-wifi-ap\n")
	if got := caseLine(r.Cases); got != "ap PASS" {
		t.Fatalf("the simulated Wi-Fi: %s\n%s", got, out.String())
	}
	c.wifi = nil
	r.Run("== ap\nrequire-wifi-ap\nwifi-ap Kario-Test kario-5678\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "ap SKIP" || !strings.Contains(m, "no Wi-Fi") {
		t.Fatalf("no Wi-Fi: %s %q\n%s", got, m, out.String())
	}
}

// The setup wizard's full keyboard case runs where the keys step shows
// its names: a computer's on the developer machine and on the emulator
// typing for its 9-key pad, the phone's own on qemu-qwerty; a name that is
// neither skips it, saying so.
func TestRequireKeyNames(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	for _, tc := range []struct {
		name, want, why string
		keys            factory.Hardware
	}{
		{"the developer machine", "pc PASS, phone SKIP, own SKIP", "the keys here have the pc names", factory.Hardware{}},
		{"the 9-key emulator", "pc PASS, phone SKIP, own SKIP", "the keys here have the pc names",
			factory.Hardware{Keypad: &factory.Keypad{Chip: "usb"}, Keys: nineKeyPad}},
		{"qemu-qwerty", "pc SKIP, phone PASS, own SKIP", "the keys here have the phone names", qemuQwertyKeys},
	} {
		c.cfg.SKU.Factory = tc.keys
		r.Run("== pc\nrequire-key-names pc\nsleep 10\n== phone\nrequire-key-names phone\nsleep 10\n== own\nrequire-key-names own\nsleep 10\n")
		if got := caseLine(r.Cases); got != tc.want {
			t.Fatalf("%s: %s, want %s\n%s", tc.name, got, tc.want, out.String())
		}
		for _, cs := range r.Cases[:2] {
			if cs.Status == "SKIP" && !strings.Contains(cs.Message, tc.why) {
				t.Errorf("%s: %s skipped for %q", tc.name, cs.Name, cs.Message)
			}
		}
		if m := r.Cases[2].Message; !strings.Contains(m, "pc or phone") {
			t.Errorf("%s: own skipped for %q", tc.name, m)
		}
	}
}

// device-wipe asks the running systemd about the image's
// phone-wipe.service. In a root that is not the one systemd runs in,
// systemctl prints nothing and exits 0, and the step said only `"" <nil>`;
// now it says what systemctl said, and require-systemd skips the case there.
func TestDeviceWipeSaysWhatSystemdSaid(t *testing.T) {
	if !alone(t) {
		return
	}
	script := filepath.Join(t.TempDir(), "data-wipe")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldScript, oldCtl := wipeScript, systemctl
	t.Cleanup(func() { wipeScript, systemctl = oldScript, oldCtl })
	wipeScript = script
	answer := func(out, said string, err error) {
		systemctl = func(...string) ([]byte, []byte, error) { return []byte(out), []byte(said), err }
	}
	chroot := "Running in chroot, ignoring command 'show'"
	for _, c := range []struct {
		out, said string
		err       error
		want      string
	}{
		{"", chroot, nil, "systemctl answered nothing: " + chroot},
		{"", "", nil, "systemctl answered nothing: it printed nothing"},
		{"", "System has not been booted with systemd as init system (PID 1). Can't operate.", errors.New("exit status 1"), "systemctl: exit status 1 System has not been booted"},
		{"Before=\nUnitFileState=\n", "", nil, "systemd has no such unit"},
		{"Before=sysinit.target\nUnitFileState=disabled\n", "", nil, "phone-wipe.service is disabled, not enabled"},
		{"Before=basic.target\nUnitFileState=enabled\n", "", nil, "does not come before sysinit.target (Before=basic.target)"},
	} {
		answer(c.out, c.said, c.err)
		if err := deviceWipe(io.Discard); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("systemctl %q %q %v: %v, want %q", c.out, c.said, c.err, err, c.want)
		}
	}
	answer("Before=sysinit.target shutdown.target\nUnitFileState=enabled\n", "", nil)
	if err := deviceWipe(io.Discard); err == nil || !strings.Contains(err.Error(), "data-wipe: exit status 3") {
		t.Errorf("past the unit: %v, want the script's failure", err)
	}
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	answer("", chroot, nil)
	r.Run("== wipe\nrequire-systemd\ndevice-wipe\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "wipe SKIP" || !strings.Contains(m, chroot) {
		t.Fatalf("another root's systemd: %s %q\n%s", got, m, out.String())
	}
	answer("Version=258\n", "", nil)
	r.Run("== wipe\nrequire-systemd\n")
	if got := caseLine(r.Cases); got != "wipe PASS" {
		t.Fatalf("this system's systemd: %s\n%s", got, out.String())
	}
}

// device-wipe on yocto's data-wipe: the data keys it plants are destroyed
// (secdiscardable overwritten in place), so is the file it plants in
// lost+found, and the wipe goes past an fstrim that fails, as on storage
// without discard (a stand-in), and says so. The data-wipe before
// 2026-12-14 fails it, and the one before 2026-12-16 at lost+found.
func TestDeviceWipeDestroysTheDataKeys(t *testing.T) {
	if !alone(t) {
		return
	}
	raw, err := os.ReadFile("../yocto/meta-phone/recipes-phone/phone-wipe/files/data-wipe")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := filepath.Join(bin, "data-wipe")
	fstrim := "#!/bin/sh\necho \"fstrim: $2: the discard operation is not supported\" >&2\nexit 1\n"
	for name, body := range map[string]string{"data-wipe": string(raw), "fstrim": fstrim} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	oldScript, oldCtl := wipeScript, systemctl
	t.Cleanup(func() { wipeScript, systemctl = oldScript, oldCtl })
	wipeScript = script
	systemctl = func(...string) ([]byte, []byte, error) {
		return []byte("Before=sysinit.target\nUnitFileState=enabled\n"), nil, nil
	}
	var out strings.Builder
	if err := deviceWipe(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "secdiscardable overwritten in place") || !strings.Contains(out.String(), "lost+found overwritten in place too") ||
		!strings.Contains(out.String(), "phone-wipe: fstrim failed (exit 1") {
		t.Fatalf("device-wipe said %q", out.String())
	}
}

// A capability only the skipped cases call (the location and the apps'
// settings cases, which need a location receiver the script can move) is
// counted skipped, with why, not never called; one whose case ran and did
// not call it still is never called.
func TestCompatReportCountsSkippedCapabilities(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	r.Run("== skipped\ncovers widget.set\nrequire-env KARIO_TEST_NEVER_SET\n== ran\ncovers location.stop\nsleep 10\n")
	if !slices.Equal(r.Cases[0].Covers, []string{"widget.set"}) || r.Cases[1].Covers != nil {
		t.Fatalf("covers %v, %v", r.Cases[0].Covers, r.Cases[1].Covers)
	}
	rep := c.CompatReport(r.Cases, true)
	if why := rep.Skipped["widget.set"]; !strings.Contains(why, "skipped: needs env KARIO_TEST_NEVER_SET") {
		t.Errorf("widget.set skipped for %q", why)
	}
	if slices.Contains(rep.Uncovered, "widget.set") || !slices.Contains(rep.Uncovered, "location.stop") {
		t.Errorf("never called: %v", rep.Uncovered)
	}
	if rep.Result != "FAIL" {
		t.Errorf("result %s with capabilities never called", rep.Result)
	}
}

// A touch phone's case runs where the SKU has a touchscreen, and on the
// developer machine, whose sku-touch on stands in for one; on a phone or
// the emulator whose SKU has none (the QCM6490 products, qemu-qwerty) it
// skips, saying so, sku-touch on or not.
func TestRequireSKUTouch(t *testing.T) {
	if !alone(t) {
		return
	}
	for _, tc := range []struct {
		id         string
		touch, sim bool
		want       string
	}{
		{"", false, false, "PASS"},
		{"qemu-t9", true, false, "PASS"},
		{"ref-t9-qcm6490-4g", false, false, "SKIP"},
		{"qemu-qwerty", false, true, "SKIP"},
	} {
		c := snapCore(t)
		c.cfg.SKU.ID, c.cfg.SKU.Touch = tc.id, tc.touch
		c.SetTouchSKU(tc.sim)
		r := &Runner{C: c, Out: &strings.Builder{}}
		if !r.Run("== swipe\nrequire-sku-touch\nsleep 10\n") || len(r.Cases) != 1 || r.Cases[0].Status != tc.want {
			t.Fatalf("SKU %q, touchscreen %v, sku-touch on %v: %+v, want %s", tc.id, tc.touch, tc.sim, r.Cases, tc.want)
		}
		if why := r.Cases[0].Message; tc.want == "SKIP" && why != "the SKU "+tc.id+" has no touchscreen" {
			t.Errorf("SKU %q skipped for %q", tc.id, why)
		}
	}
}
