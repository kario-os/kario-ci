package boardprobe

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func newFake(t *testing.T, sku string) *Fake {
	t.Helper()
	p, err := FakePlan(sku)
	if err != nil {
		t.Fatal(err)
	}
	f, err := NewFake(t.TempDir(), p)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func item(t *testing.T, rep *Report, id string) Item {
	t.Helper()
	var ids []string
	for _, it := range rep.Items {
		if it.ID == id {
			return it
		}
		ids = append(ids, it.ID)
	}
	t.Fatalf("no item %s; there: %s", id, strings.Join(ids, " "))
	return Item{}
}

// expect checks item id's result and that its evidence has each of want.
func expect(t *testing.T, rep *Report, id string, res Result, want ...string) {
	t.Helper()
	it := item(t, rep, id)
	ev := strings.Join(it.Evidence, "\n")
	if it.Result != res {
		t.Errorf("%s: %s, want %s:\n%s", id, it.Result, res, ev)
	}
	for _, w := range want {
		if !strings.Contains(ev, w) {
			t.Errorf("%s: no %q in its evidence:\n%s", id, w, ev)
		}
	}
}

func (f *Fake) nodeOf(t *testing.T, compat string) string {
	t.Helper()
	n := f.find(compat)
	if n == "" {
		t.Fatalf("the fake has no node %s", compat)
	}
	return n
}

func (f *Fake) devOf(t *testing.T, compat string) string {
	t.Helper()
	d := f.devs[f.nodeOf(t, compat)]
	if d == "" {
		t.Fatalf("the fake has no device of %s", compat)
	}
	return d
}

func (f *Fake) remove(t *testing.T, rel string) {
	t.Helper()
	if _, err := os.Lstat(f.abs(rel)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(f.abs(rel)); err != nil {
		t.Fatal(err)
	}
}

func (f *Fake) unbind(t *testing.T, compat string) { f.remove(t, f.devOf(t, compat)+"/driver") }

// classOf is the class device of the device of compat's node.
func (f *Fake) classOf(t *testing.T, compat, class string) string {
	t.Helper()
	m, _ := filepath.Glob(f.abs(f.devOf(t, compat) + "/" + class + "/*"))
	if len(m) == 0 {
		t.Fatalf("no %s device of %s", class, compat)
	}
	rel, _ := filepath.Rel(f.Dir, m[0])
	return filepath.ToSlash(rel)
}

// inputDir is the input device named name.
func (f *Fake) inputDir(t *testing.T, name string) string {
	t.Helper()
	m, _ := filepath.Glob(f.abs("sys/class/input/event*"))
	for _, ev := range m {
		rel, _ := filepath.Rel(f.Dir, ev)
		if dir := filepath.ToSlash(rel) + "/device"; f.read(dir+"/name") == name {
			return dir
		}
	}
	t.Fatalf("no input device %q", name)
	return ""
}

func TestFakeBoardsPass(t *testing.T) {
	has := map[string][]string{
		"ref-t9-qcm6490-4g": {"dt.tree", "dt.overlay", "dt.firmware", "dt.deferred", "part.modem", "part.sound-card", "part.isp",
			"i2c.keypad", "i2c.camera-back", "i2c.camera-front", "i2c.focus", "i2c.light", "i2c.accelerometer", "i2c.haptics", "i2c.nfc",
			"pmic", "display.panel", "display.screen", "display.backlight", "keys.keypad", "keys.codes", "keys.pressed",
			"modem.remoteproc", "modem.qrtr", "modem.qmi", "dsp.adsp", "dsp.cdsp", "dsp.wpss", "audio.card", "audio.pcm",
			"audio.controls", "usb.device", "usb.phy", "usb.host", "power.battery", "power.charger", "power.glink", "rtc",
			"watchdog", "storage", "storage.clocks", "nfc", "led.notify", "sensor.light", "suspend.wakeup", "suspend.cycle"},
		"ref-flip-qcm6490-4g": {"dt.overlay", "part.display-2", "part.lid", "i2c.keypad", "i2c.nfc", "display.outer",
			"display.screen", "keys.lid", "modem.qmi", "storage.clocks", "suspend.cycle"},
		"ref-qwerty-qcm6490-4g": {"dt.overlay", "i2c.keypad", "i2c.nfc", "display.panel", "display.screen", "keys.keypad",
			"keys.codes", "keys.pressed", "modem.qmi", "nfc", "storage.clocks", "suspend.cycle"},
		"oneplus-fajita-t9": {"dt.tree", "part.wifi", "i2c.nfc", "i2c.fuel-gauge", "i2c.touchscreen", "pmic", "display.panel",
			"keys.codes", "keys.buttons", "keys.sound", "modem.remoteproc", "modem.qmi", "dsp.remoteprocs", "audio.controls",
			"usb.device", "rtc", "watchdog", "storage.clocks", "nfc", "led.torch", "suspend.cycle"},
		"qemu-t9": {"dt.tree", "part.wifi", "part.bluetooth", "part.camera-back", "part.sound-card", "display.screen", "keys.codes",
			"usb.host", "rtc", "watchdog", "storage", "led.notify", "led.torch", "suspend.cycle"},
		"qemu-flip": {"dt.tree", "display.outer", "display.screen", "keys.codes", "usb.host", "rtc", "watchdog", "storage",
			"suspend.cycle"},
	}
	none := map[string][]string{
		"oneplus-fajita-t9": {"dt.overlay", "dt.firmware", "i2c.keypad", "keys.keypad", "power.glink"},
		"qemu-t9": {"pmic", "i2c.touchscreen", "display.backlight", "modem.remoteproc", "dsp.remoteprocs", "power.battery",
			"storage.clocks", "suspend.wakeup"},
		"qemu-flip": {"dt.overlay", "keys.lid", "display.backlight", "suspend.wakeup"},
	}
	if got, want := FakeSKUs(), []string{"oneplus-fajita-t9", "qemu-flip", "qemu-t9", "ref-flip-qcm6490-4g", "ref-qwerty-qcm6490-4g",
		"ref-t9-qcm6490-4g"}; !slices.Equal(got, want) {
		t.Fatalf("FakeSKUs() = %v, want %v", got, want)
	}
	for _, sku := range FakeSKUs() {
		t.Run(sku, func(t *testing.T) {
			f := newFake(t, sku)
			rep := Probe(f.Env(), f.Plan)
			for _, it := range rep.Items {
				if it.Result == Fail || it.Result == Missing {
					t.Errorf("%s: %s\n  %s", it.ID, it.Result, strings.Join(it.Evidence, "\n  "))
				}
			}
			if rep.Failed() {
				t.Errorf("Failed() on a working board: %v", rep.Counts)
			}
			for _, id := range has[sku] {
				item(t, rep, id)
			}
			for _, id := range none[sku] {
				if slices.ContainsFunc(rep.Items, func(it Item) bool { return it.ID == id }) {
					t.Errorf("%s on %s, which has nothing for it to check", id, sku)
				}
			}
			if rep.SKU != sku || rep.Kernel != "6.18.0-kario" || rep.Model != f.Plan.Name {
				t.Errorf("report of %q, kernel %q, model %q", rep.SKU, rep.Kernel, rep.Model)
			}
			if f.Plan.Suspend && !f.Plan.Virtual && f.HW.Suspends != 1 {
				t.Errorf("%d suspends, want 1", f.HW.Suspends)
			}
		})
	}
}

func TestConfirms(t *testing.T) {
	for sku, want := range map[string]map[string][]string{
		"ref-t9-qcm6490-4g": {"dt.firmware": {"firmware.files"}, "display.backlight": {"backlight"}, "audio.controls": {"audio"},
			"usb.device": {"usb.device"}, "usb.phy": {"usb.phy"}, "usb.host": {"usb.host"}, "nfc": {"nfc"},
			"watchdog": {"watchdog.pretimeout", "watchdog.runtime"}, "led.notify": {"leds.notify"}, "sensor.light": {"light_sensor"}},
		"ref-flip-qcm6490-4g": {"keys.lid": {"input.lid"}, "led.keyboard": {"keyboard_backlight"}},
		"oneplus-fajita-t9": {"display.panel": {"display.panel"}, "i2c.touchscreen": {"display.touchscreen"},
			"keys.buttons": {"input.buttons"}, "keys.sound": {"input.sound_switch"},
			"audio.controls": {"audio.quiet_controls", "audio.call_controls"}},
	} {
		f := newFake(t, sku)
		rep := Probe(f.Env(), f.Plan)
		for id, fields := range want {
			if got := item(t, rep, id).Confirms; !slices.Equal(got, fields) {
				t.Errorf("%s %s confirms %v, want %v", sku, id, got, fields)
			}
		}
	}
}

func TestBrokenParts(t *testing.T) {
	const ref, flip, fajita = "ref-t9-qcm6490-4g", "ref-flip-qcm6490-4g", "oneplus-fajita-t9"
	for _, c := range []struct {
		name, sku string
		breakIt   func(t *testing.T, f *Fake)
		id        string
		res       Result
		want      []string
	}{
		{"panel unbound", ref, func(t *testing.T, f *Fake) { f.unbind(t, "densitron,dmt028vghmcmi-1a") },
			"display.panel", Fail, []string{"/panel@0: ", "(no driver)"}},
		{"sensor without a node", ref, func(t *testing.T, f *Fake) { f.remove(t, treeBase+f.nodeOf(t, "vishay,vcnl4040")) },
			"i2c.light", Missing, []string{"no node at 0x60", "a chip answers at 0x60 on i2c-9: it is there"}},
		{"sensor without a node, silent", ref, func(t *testing.T, f *Fake) {
			f.remove(t, treeBase+f.nodeOf(t, "vishay,vcnl4040"))
			f.HW.Answer[[2]int{9, 0x60}] = false
		}, "i2c.light", Missing, []string{"nothing answers at 0x60 on i2c-9 (remote I/O error)"}},
		{"sensor node disabled", ref, func(t *testing.T, f *Fake) {
			f.prop(f.nodeOf(t, "bosch,bma400"), "status", strProp("disabled"))
		}, "i2c.accelerometer", Fail, []string{"the node is disabled"}},
		{"another chip at the address", ref, func(t *testing.T, f *Fake) {
			f.prop(f.nodeOf(t, "vishay,vcnl4040"), "compatible", strProp("vishay,vcnl4000"))
		}, "i2c.light", Fail, []string{"the board file's part is vishay,vcnl4040"}},
		{"keypad unbound", ref, func(t *testing.T, f *Fake) { f.unbind(t, "ti,tca8418") },
			"i2c.keypad", Fail, []string{"9-0034 (no driver)", "a chip answers at 0x34"}},
		{"keypad without i2c-dev", ref, func(t *testing.T, f *Fake) {
			f.unbind(t, "ti,tca8418")
			f.remove(t, "dev/i2c-9")
		}, "i2c.keypad", Fail, []string{"no /dev/i2c-9 (i2c-dev)"}},
		{"keypad map short of a key", ref, func(t *testing.T, f *Fake) {
			f.set(f.inputDir(t, "tca8418")+"/capabilities/key", formatBitmap(slices.DeleteFunc(slices.Clone(f.Plan.Keypad.Codes),
				func(c int) bool { return c == 512 })...))
		}, "keys.keypad", Fail, []string{"not reported (its linux,keymap): 0"}},
		{"keypad cannot wake", ref, func(t *testing.T, f *Fake) { f.set(f.devOf(t, "ti,tca8418")+"/power/wakeup", "disabled") },
			"suspend.wakeup", Fail, []string{"the keypad (9-0034): power/wakeup disabled"}},
		{"no PMIC driver", ref, func(t *testing.T, f *Fake) { f.unbind(t, "qcom,spmi-pmic-arb") },
			"pmic", Fail, []string{"c440000.spmi (no driver)"}},
		{"overlay not applied", ref, func(t *testing.T, f *Fake) { f.remove(t, treeBase+"/__symbols__/sku_panel_in") },
			"dt.overlay", Fail, []string{"sku_panel_in"}},
		{"firmware not installed", ref, func(t *testing.T, f *Fake) { f.remove(t, "lib/firmware/qcom/qcm6490/kario-ref/adsp.mbn") },
			"dt.firmware", Missing, []string{"qcom/qcm6490/kario-ref/adsp.mbn"}},
		{"a device deferred", ref, func(t *testing.T, f *Fake) {
			f.set("sys/kernel/debug/devices_deferred", "3c80000.i2c\tsupplier 3c80000.i2c:keypad not ready")
		}, "dt.deferred", Fail, []string{"3c80000.i2c"}},
		{"modem offline", ref, func(t *testing.T, f *Fake) {
			f.set(f.classOf(t, "qcom,sc7280-mpss-pas", "remoteproc")+"/state", "offline")
		}, "modem.remoteproc", Fail, []string{"offline", "firmware qcom/qcm6490/kario-ref/modem.mbn"}},
		{"modem without voice", ref, func(t *testing.T, f *Fake) {
			f.HW.Servers = slices.DeleteFunc(f.HW.Servers, func(s Service) bool { return s.Service == 9 })
		}, "modem.qrtr", Fail, []string{"lacks VOICE (9)"}},
		{"no QMI services", ref, func(t *testing.T, f *Fake) { f.HW.Servers = nil }, "modem.qrtr", Fail, []string{"no node offers DMS (2)"}},
		{"QMI unanswered", ref, func(t *testing.T, f *Fake) { f.HW.RevErr = errors.New("no response within 3s") },
			"modem.qmi", Fail, []string{"no response within 3s"}},
		{"DSP crashed", ref, func(t *testing.T, f *Fake) {
			f.set(f.classOf(t, "qcom,fake-adsp-pas", "remoteproc")+"/state", "crashed")
		}, "dsp.adsp", Fail, []string{"crashed"}},
		{"no sound card", ref, func(t *testing.T, f *Fake) { f.remove(t, "sys/class/sound/card0") },
			"audio.card", Missing, []string{"no card 0"}},
		{"a control missing", ref, func(t *testing.T, f *Fake) { f.HW.Ctl[0] = f.HW.Ctl[0][1:] },
			"audio.controls", Fail, []string{"1 of", "not on the card"}},
		{"no gadget", ref, func(t *testing.T, f *Fake) { f.remove(t, "sys/class/udc") },
			"usb.device", Fail, []string{"no UDC in /sys/class/udc"}},
		{"no role switch", ref, func(t *testing.T, f *Fake) { f.remove(t, "sys/class/usb_role") },
			"usb.host", Fail, []string{"cannot turn host"}},
		{"no battery", ref, func(t *testing.T, f *Fake) { f.remove(t, "sys/class/power_supply/battery") },
			"power.battery", Missing, []string{"dsp.adsp"}},
		{"charging and discharging", ref, func(t *testing.T, f *Fake) {
			f.set("sys/class/power_supply/battery/status", "Discharging")
		}, "power.charger", Fail, []string{"the battery discharges"}},
		{"battery manager unbound", ref, func(t *testing.T, f *Fake) {
			f.remove(t, "sys/bus/auxiliary/devices/pmic_glink.power-supply.0/driver")
		}, "power.glink", Fail, []string{"pmic_glink.power-supply.0 (no driver)"}},
		{"RTC cannot wake", ref, func(t *testing.T, f *Fake) { f.remove(t, "sys/class/rtc/rtc0/wakealarm") },
			"rtc", Fail, []string{"no wakealarm"}},
		{"watchdog unarmed", ref, func(t *testing.T, f *Fake) { f.set("sys/class/watchdog/watchdog0/state", "inactive") },
			"watchdog", Fail, []string{"inactive"}},
		{"no watchdog", ref, func(t *testing.T, f *Fake) { f.remove(t, "sys/class/watchdog/watchdog0") },
			"watchdog", Missing, []string{"no watchdog0"}},
		{"UFS unbound", ref, func(t *testing.T, f *Fake) { f.unbind(t, "qcom,ufshc") }, "storage", Fail, []string{"(no driver)"}},
		{"UFS clocks leak", ref, func(t *testing.T, f *Fake) { f.HW.LeakyUFS = true },
			"storage.clocks", Fail, []string{"gcc_ufs_phy_axi_clk 0 -> 5", "bi_tcxo 4 -> 9", "f07317a8d57f"}},
		{"no debugfs", ref, func(t *testing.T, f *Fake) { f.remove(t, "sys/kernel/debug/clk") },
			"storage.clocks", Skip, []string{"mount -t debugfs"}},
		{"suspend refused", ref, func(t *testing.T, f *Fake) {
			f.HW.SuspendErr = errors.New("device or resource busy")
			f.set("sys/power/suspend_stats/last_failed_dev", "a600000.usb")
		}, "suspend.cycle", Fail, []string{"device or resource busy", "last failed device: a600000.usb"}},
		{"bring-up wake lock held", ref, func(t *testing.T, f *Fake) { f.set("sys/power/wake_lock", "phone-bringup") },
			"suspend.cycle", Skip, []string{"wake locks held: phone-bringup", "systemctl stop phone-bringup-awake"}},
		{"no AOSS count", ref, func(t *testing.T, f *Fake) { f.remove(t, "sys/kernel/debug/qcom_stats/aosd") },
			"suspend.cycle", Pass, []string{"qcom_stats: cxsd 0 -> 1, ddr 0 -> 1"}},
		{"NFC device file missing", ref, func(t *testing.T, f *Fake) { f.remove(t, "dev/nxp-nci") }, "nfc", Missing, nil},
		{"light sensor not on IIO", ref, func(t *testing.T, f *Fake) { f.remove(t, "sys/bus/iio/devices/iio:device0") },
			"sensor.light", Missing, nil},
		{"outer display without a card", flip, func(t *testing.T, f *Fake) { f.remove(t, "sys/class/drm/card1") },
			"display.outer", Fail, []string{"no DRM card of the outer display's device"}},
		{"outer label missing", flip, func(t *testing.T, f *Fake) { f.remove(t, treeBase+"/__symbols__/sku_outer") },
			"dt.overlay", Fail, []string{"sku_outer"}},
		{"no lid switch", flip, func(t *testing.T, f *Fake) {
			f.set(f.inputDir(t, "Lid")+"/name", "gpio-keys")
		}, "keys.lid", Missing, []string{"no such input device"}},
		{"lid cannot wake", flip, func(t *testing.T, f *Fake) { f.remove(t, "sys/devices/platform/lid/power/wakeup") },
			"suspend.wakeup", Fail, []string{"the lid", "no power/wakeup"}},
		{"another board's tree", fajita, func(t *testing.T, f *Fake) { f.prop("/", "compatible", strProp("oneplus,enchilada")) },
			"dt.tree", Fail, []string{"oneplus,enchilada"}},
		{"touchscreen unbound", fajita, func(t *testing.T, f *Fake) { f.unbind(t, "syna,rmi4-i2c") },
			"i2c.touchscreen", Fail, []string{"(no driver)"}},
		{"alert slider missing", fajita, func(t *testing.T, f *Fake) { f.set(f.inputDir(t, "Alert slider")+"/name", "x") },
			"keys.sound", Missing, nil},
		{"panel mode wrong", fajita, func(t *testing.T, f *Fake) { f.set("sys/class/drm/card0-DSI-1/modes", "720x1280") },
			"display.screen", Fail, []string{"modes 720x1280"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(t, c.sku)
			c.breakIt(t, f)
			rep := Probe(f.Env(), f.Plan)
			expect(t, rep, c.id, c.res, c.want...)
			if c.id == "suspend.cycle" && c.res == Skip && f.HW.Suspends > 0 {
				t.Error("suspended all the same")
			}
			if c.res == Fail || c.res == Missing {
				if !rep.Failed() {
					t.Error("Failed() false")
				}
			}
		})
	}
}

func TestRTCStopped(t *testing.T) {
	f := newFake(t, "ref-t9-qcm6490-4g")
	e := f.Env()
	e.Sleep = func(d time.Duration) { f.elapsed += d }
	expect(t, Probe(e, f.Plan), "rtc", Fail, "since_epoch 1797595200, 1.1 s later 1797595200", "it does not tick")
}

// An emulator's vCPU starved by its host sleeps 1.1 s for seconds: the RTC
// ticks on with the time that passed.
func TestRTCSlowSleep(t *testing.T) {
	for slow, want := range map[time.Duration]string{3: "3.3 s later 1797595203", 9: "9.9 s later 1797595209"} {
		f := newFake(t, "qemu-t9")
		e := f.Env()
		e.Sleep = func(d time.Duration) { f.Sleep(slow * d) }
		expect(t, Probe(e, f.Plan), "rtc", Pass, "since_epoch 1797595200, "+want)
	}
	f := newFake(t, "qemu-t9")
	e := f.Env()
	e.Sleep = func(d time.Duration) {
		f.Sleep(d)
		f.set("sys/class/rtc/rtc0/since_epoch", "1797595206")
	}
	expect(t, Probe(e, f.Plan), "rtc", Fail, "since_epoch 1797595200, 1.1 s later 1797595206", "it does not tick")
}

// The emulator as the selftest's machine makes it (fake.go): the probe
// finds its devices by the names QEMU and its kernel give them.
func TestEmulator(t *testing.T) {
	f := newFake(t, "qemu-t9")
	rep := Probe(f.Env(), f.Plan)
	expect(t, rep, "keys.codes", Pass, `"QEMU QEMU USB Keyboard": 0 1 2 3`)
	expect(t, rep, "display.screen", Pass, "card0-Virtual-1: connected, modes 480x640 ")
	expect(t, rep, "rtc", Pass, "rtc0 rtc-pl031 9010000.pl031", "device 9010000.pl031 bound to rtc-pl031")
	expect(t, rep, "watchdog", Pass, `"i6300ESB timer", timeout 120 s, active`)
	expect(t, rep, "storage", Pass, "vda: ", "vdb: ", "on 4010000000.pcie bound to pci-host-generic")
	expect(t, rep, "usb.host", Pass, "root hubs: usb1 usb2")
	expect(t, rep, "part.wifi", Pass, "phy0")
	expect(t, rep, "suspend.cycle", Skip, "the emulator is not suspended", "its RTC wakes it", "QEMU's xHCI", "28-battery.md §5")
	if f.HW.Suspends != 0 {
		t.Errorf("%d suspends of the emulator", f.HW.Suspends)
	}

	f = newFake(t, "qemu-flip")
	rep = Probe(f.Env(), f.Plan)
	expect(t, rep, "display.outer", Pass, "no labels in the emulator's tree: the virtio_gpu card whose connector prefers 144x168",
		"card1-Virtual-1: connected, modes 144x168 ")
	expect(t, rep, "display.screen", Pass, "card0-Virtual-1")
	if ev := strings.Join(item(t, rep, "display.screen").Evidence, "\n"); strings.Contains(ev, "card1") {
		t.Errorf("the outer card taken for the screen:\n%s", ev)
	}

	// A kernel whose virtio-gpu makes its card on the virtio device.
	f = newFake(t, "qemu-flip")
	for _, card := range []string{"card0", "card1"} {
		f.onVirtio(t, card)
	}
	rep = Probe(f.Env(), f.Plan)
	expect(t, rep, "display.outer", Pass, "card1: virtio", "bound to virtio_gpu", "card1-Virtual-1: connected, modes 144x168 ")
}

// onVirtio points the DRM card's device link at the virtio device under
// the PCI device it points at.
func (f *Fake) onVirtio(t *testing.T, card string) {
	t.Helper()
	link := f.abs("sys/class/drm/" + card + "/device")
	v, err := filepath.Glob(link + "/virtio*")
	if err != nil || len(v) != 1 {
		t.Fatalf("%s's virtio devices: %v %v", card, v, err)
	}
	to, err := filepath.EvalSymlinks(v[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(to, link); err != nil {
		t.Fatal(err)
	}
}

func TestEmulatorBroken(t *testing.T) {
	for _, c := range []struct {
		name, sku string
		breakIt   func(t *testing.T, f *Fake)
		id        string
		res       Result
		want      []string
	}{
		{"outer display preferring another mode", "qemu-flip", func(t *testing.T, f *Fake) {
			f.set("sys/class/drm/card1-Virtual-1/modes", "1920x1080\n144x168")
		}, "display.outer", Missing, []string{"card0-Virtual-1", "card1-Virtual-1", "no DRM card of the outer display's device"}},
		{"outer display unbound", "qemu-flip", func(t *testing.T, f *Fake) {
			v, err := filepath.Glob(f.abs("sys/class/drm/card1/device/virtio*/driver"))
			if err != nil || len(v) != 1 {
				t.Fatalf("card1's virtio drivers: %v %v", v, err)
			}
			if err := os.Remove(v[0]); err != nil {
				t.Fatal(err)
			}
		}, "display.outer", Missing, []string{"card1: 0000:00:", "bound to virtio-pci", "no DRM card of the outer display's device"}},
		{"outer display unbound, its card on the virtio device", "qemu-flip", func(t *testing.T, f *Fake) {
			f.onVirtio(t, "card1")
			f.remove(t, "sys/class/drm/card1/device/driver")
		}, "display.outer", Missing, []string{"card1: virtio", "(no driver)", "no DRM card of the outer display's device"}},
		{"no outer display", "qemu-flip", func(t *testing.T, f *Fake) { f.remove(t, "sys/class/drm/card1") },
			"display.outer", Missing, []string{"card0-Virtual-1", "no DRM card of the outer display's device"}},
		{"keyboard without shift", "qemu-t9", func(t *testing.T, f *Fake) {
			f.set(f.inputDir(t, "QEMU QEMU USB Keyboard")+"/capabilities/key", formatBitmap(slices.DeleteFunc(pcKeyboard(),
				func(c int) bool { return c == keyLeftShift || c == keyRightShift })...))
		}, "keys.codes", Missing, []string{"no input device reports pound (shift+4)"}},
		{"phone keypad codes on the PC keyboard", "qemu-t9", func(t *testing.T, f *Fake) {
			for i, k := range f.Plan.Keys {
				if k.Key == "1" {
					f.Plan.Keys[i] = Key{Key: "1", Code: 513}
				}
			}
		}, "keys.codes", Missing, []string{"no input device reports 1 (513)"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(t, c.sku)
			c.breakIt(t, f)
			rep := Probe(f.Env(), f.Plan)
			expect(t, rep, c.id, c.res, c.want...)
			if !rep.Failed() {
				t.Error("Failed() false")
			}
		})
	}
}

func TestOptions(t *testing.T) {
	f := newFake(t, "ref-t9-qcm6490-4g")
	f.remove(t, treeBase+f.nodeOf(t, "vishay,vcnl4040"))
	e := f.Env()
	e.Skip = []string{"dsp.*", "modem.qmi", "storage.clocks", "i2c.haptics"}
	e.NoSuspend, e.NoAsk = true, true
	f.HW.RevErr = errors.New("asked")
	f.HW.LeakyUFS = true
	f.HW.Answer = nil
	rep := Probe(e, f.Plan)
	for _, id := range []string{"dsp.adsp", "dsp.cdsp", "dsp.wpss", "modem.qmi", "storage.clocks", "i2c.haptics"} {
		expect(t, rep, id, Skip, "skipped (--skip)")
	}
	expect(t, rep, "suspend.cycle", Skip, "--no-suspend")
	expect(t, rep, "i2c.light", Missing, "the chip not asked (--no-ask)")
	if f.HW.Suspends != 0 || f.HW.Reads != 0 {
		t.Errorf("%d suspends, %d reads with both left out", f.HW.Suspends, f.HW.Reads)
	}
}

func TestNothingThere(t *testing.T) {
	for _, sku := range FakeSKUs() {
		p, err := FakePlan(sku)
		if err != nil {
			t.Fatal(err)
		}
		rep := Probe(&Env{Root: t.TempDir(), HW: &FakeHW{}, Sleep: func(time.Duration) {}}, p)
		expect(t, rep, "dt.tree", Missing)
		for _, it := range rep.Items {
			if it.Result == Pass {
				t.Errorf("%s: %s passes with nothing there: %v", sku, it.ID, it.Evidence)
			}
		}
		if !rep.Failed() {
			t.Errorf("%s: nothing there and nothing failed", sku)
		}
	}
}

func TestKeys(t *testing.T) {
	f := newFake(t, "ref-t9-qcm6490-4g")
	var keys []string
	for _, k := range f.Plan.Keys {
		if k.Key != "pound" {
			keys = append(keys, k.Key)
		}
	}
	if err := f.Press(keys...); err != nil {
		t.Fatal(err)
	}
	f.queue("tca8418", 30, false)
	var prompt bytes.Buffer
	rep := Keys(f.Env(), f.Plan, time.Second, &prompt)
	if rep.Mode != "keys" {
		t.Errorf("mode %q", rep.Mode)
	}
	expect(t, rep, "key.1", Pass, `"tca8418", scan code 0x`, "(row ")
	expect(t, rep, "key.power", Pass, `"pm8941_pwrkey"`)
	expect(t, rep, "key.vol-up", Pass, `"gpio-keys"`)
	expect(t, rep, "key.pound", Missing, "not pressed within 1s")
	expect(t, rep, "keys.other", Fail, `code 30 on event0 "tca8418"`)
	if got := item(t, rep, "key.1").Confirms; !slices.Equal(got, []string{"wiring.keypad_irq"}) {
		t.Errorf("key.1 confirms %v", got)
	}
	if got := item(t, rep, "key.power").Confirms; got != nil {
		t.Errorf("the power key confirms %v", got)
	}
	if !strings.Contains(prompt.String(), "press each key once") || !strings.Contains(prompt.String(), "  ok\n") {
		t.Errorf("prompt:\n%s", prompt.String())
	}

	for _, sku := range []string{"qemu-t9", "ref-qwerty-qcm6490-4g"} {
		f = newFake(t, sku)
		keys = nil
		for _, k := range f.Plan.Keys {
			keys = append(keys, k.Key)
		}
		if err := f.Press(keys...); err != nil {
			t.Fatal(err)
		}
		rep = Keys(f.Env(), f.Plan, time.Second, &prompt)
		if rep.Failed() || rep.Counts[Pass] != len(keys)+1 {
			t.Errorf("keys on %s: %v for %d keys and keys.other", sku, rep.Counts, len(keys))
		}
	}
	if err := f.Press("no-such-key"); err == nil {
		t.Error("Press of a key the board has not")
	}
}

// On a PC keyboard # is 3 with shift: the one press is not the other, and
// shift alone is no other key.
func TestKeysShift(t *testing.T) {
	for _, c := range []struct{ press, missing string }{{"3", "pound"}, {"pound", "3"}} {
		f := newFake(t, "qemu-t9")
		if err := f.Press(c.press); err != nil {
			t.Fatal(err)
		}
		var prompt bytes.Buffer
		rep := Keys(f.Env(), f.Plan, time.Second, &prompt)
		expect(t, rep, "key."+c.press, Pass, `"QEMU QEMU USB Keyboard"`)
		expect(t, rep, "key."+c.missing, Missing, "not pressed within 1s")
		expect(t, rep, "keys.other", Pass)
	}
	f := newFake(t, "qemu-t9")
	f.queue("QEMU QEMU USB Keyboard", 4, true)
	f.queue("QEMU QEMU USB Keyboard", 4, true)
	f.queue("QEMU QEMU USB Keyboard", 30, true)
	var prompt bytes.Buffer
	rep := Keys(f.Env(), f.Plan, time.Second, &prompt)
	expect(t, rep, "key.pound", Pass)
	expect(t, rep, "key.3", Missing)
	expect(t, rep, "keys.other", Fail, `code 30 on event1 "QEMU QEMU USB Keyboard"`)
	if it := item(t, rep, "key.pound"); it.What != "pound (shift+4)" {
		t.Errorf("key.pound: %q", it.What)
	}
}

func TestReportRoundTrip(t *testing.T) {
	f := newFake(t, "ref-flip-qcm6490-4g")
	f.HW.LeakyUFS = true
	rep := Probe(f.Env(), f.Plan)
	var js bytes.Buffer
	if err := rep.WriteJSON(&js); err != nil {
		t.Fatal(err)
	}
	back, err := ReadReport(bytes.NewReader(js.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(rep)
	b, _ := json.Marshal(back)
	if !bytes.Equal(a, b) {
		t.Errorf("round trip:\n%s\n%s", a, b)
	}
	var text bytes.Buffer
	if err := rep.WriteText(&text); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"phone-boardprobe probe: ref-flip-qcm6490-4g, board qcm6490-flip", "\n== Device tree and drivers\n",
		"\nPASS     dt.tree ", "\nFAIL     storage.clocks ", "         gcc_ufs_phy_axi_clk 0 -> 5\n",
		"confirms the board file's unverified input.lid", " 1 FAIL, 0 MISSING, "} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("no %q in:\n%s", want, text.String())
		}
	}
	if strings.Index(text.String(), "== Device tree") > strings.Index(text.String(), "== Suspend") {
		t.Error("sections out of order")
	}
}

func TestCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Main([]string{"--fake", "--sku", "ref-t9-qcm6490-4g", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d:\n%s", code, errOut.String())
	}
	rep, err := ReadReport(&out)
	if err != nil || rep.SKU != "ref-t9-qcm6490-4g" || rep.Mode != "probe" {
		t.Fatalf("--json: %v %+v", err, rep)
	}
	if !strings.Contains(errOut.String(), "== Suspend") {
		t.Errorf("--json without the text on standard error:\n%s", errOut.String())
	}
	file := filepath.Join(t.TempDir(), "boardprobe.json")
	var js bytes.Buffer
	rep.Items[0].Result = Fail
	rep.WriteJSON(&js)
	if err := os.WriteFile(file, js.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := Main([]string{"--show", file}, &out, &errOut); code != 1 || !strings.Contains(out.String(), "FAIL     dt.tree") {
		t.Errorf("--show: exit %d:\n%s", code, out.String())
	}
	out.Reset()
	if code := Main([]string{"keys", "--fake", "--sku", "oneplus-fajita-t9", "--timeout", "2s"}, &out, &errOut); code != 0 {
		t.Errorf("keys --fake: exit %d:\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "PASS     key.power ") {
		t.Errorf("keys --fake:\n%s", out.String())
	}
	for _, args := range [][]string{{"--fake"}, {"--fake", "--sku", "no-such-sku"}, {"--bogus"}, {"extra"},
		{"--plan", filepath.Join(t.TempDir(), "none.json")}, {"--show", filepath.Join(t.TempDir(), "none.json")}} {
		if code := Main(args, &out, &errOut); code != 2 {
			t.Errorf("%q: exit %d, want 2", args, code)
		}
	}
}
