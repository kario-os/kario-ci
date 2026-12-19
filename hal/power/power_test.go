package power

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/hal"
)

func supplies(t *testing.T, s map[string]map[string]string) {
	t.Helper()
	root := t.TempDir()
	hal.SysRoot = root
	t.Cleanup(func() { hal.SysRoot = "/sys" })
	for name, files := range s {
		d := filepath.Join(root, "class", "power_supply", name)
		os.MkdirAll(d, 0o755)
		for f, v := range files {
			os.WriteFile(filepath.Join(d, f), []byte(v+"\n"), 0o644)
		}
	}
}

func TestPowerDeliveryIsFastCharging(t *testing.T) {
	supplies(t, map[string]map[string]string{
		"battery": {"type": "Battery", "capacity": "41", "status": "Charging"},
		"usb":     {"type": "USB", "online": "1", "usb_type": "Unknown SDP DCP CDP C [PD] PD_DRP PD_PPS"},
	})
	s, ok := Read()
	if !ok || s.Level != 41 || !s.Charging || s.Source != USBPD || !s.Fast {
		t.Fatalf("Read() = %+v, %v", s, ok)
	}
}

func TestAComputersPortIsNotFast(t *testing.T) {
	supplies(t, map[string]map[string]string{
		"bms": {"type": "Battery", "capacity": "90", "status": "Charging"},
		"usb": {"type": "USB", "online": "1", "usb_type": "Unknown [SDP] DCP CDP"},
	})
	if s, _ := Read(); s.Source != USB || s.Fast {
		t.Fatalf("Read() = %+v", s)
	}
}

func TestOldDriversNamePDInTheType(t *testing.T) {
	supplies(t, map[string]map[string]string{
		"battery": {"type": "Battery", "capacity": "10", "status": "Charging"},
		"pd":      {"type": "USB_PD", "online": "1"},
		"usb":     {"type": "USB", "online": "1"},
	})
	if s, _ := Read(); s.Source != USBPD || !s.Fast {
		t.Fatalf("Read() = %+v", s)
	}
}

func TestUnpluggedAndNoBattery(t *testing.T) {
	supplies(t, map[string]map[string]string{
		"battery": {"type": "Battery", "capacity": "77", "status": "Discharging"},
		"usb":     {"type": "USB", "online": "0", "usb_type": "[PD]"},
	})
	if s, ok := Read(); !ok || s.Charging || s.Source != None {
		t.Fatalf("Read() = %+v, %v", s, ok)
	}
	supplies(t, nil)
	if _, ok := Read(); ok {
		t.Fatal("a battery where there is none")
	}
}

// The OnePlus 6T unplugged at 100%: its bq27411 fuel gauge still says
// "Full", its PMI8998 charger is offline (docs/39-oneplus-6t.md §16.10).
// Not on external power: before, "Full" counted as charging, so the plug
// that followed changed nothing and never lit the screen.
func TestAFullBatteryUnpluggedIsNotCharging(t *testing.T) {
	supplies(t, map[string]map[string]string{
		"bq27411-0":       {"type": "Battery", "capacity": "100", "status": "Full"},
		"pmi8998-charger": {"type": "USB", "online": "0", "status": "Discharging", "usb_type": "[Unknown] SDP DCP CDP"},
	})
	if s, ok := Read(); !ok || s.Level != 100 || s.Charging || s.Source != None || s.Fast || !s.Plug {
		t.Fatalf("Read() = %+v, %v", s, ok)
	}
}

// Plugged in again, full: the charger's online says so, whatever the
// battery's status; "Not charging" (the charger resting at 100%) too.
func TestAFullBatteryPluggedInIsCharging(t *testing.T) {
	for _, status := range []string{"Full", "Not charging", "Discharging"} {
		supplies(t, map[string]map[string]string{
			"bq27411-0":       {"type": "Battery", "capacity": "100", "status": status},
			"pmi8998-charger": {"type": "USB", "online": "1", "status": "Full", "usb_type": "Unknown [SDP] DCP CDP"},
		})
		if s, _ := Read(); !s.Charging || s.Source != USB || s.Fast {
			t.Fatalf("battery %q: Read() = %+v", status, s)
		}
	}
}

func TestChargingOnUSB(t *testing.T) {
	supplies(t, map[string]map[string]string{
		"bq27411-0":       {"type": "Battery", "capacity": "60", "status": "Charging"},
		"pmi8998-charger": {"type": "USB", "online": "1", "status": "Charging", "usb_type": "Unknown SDP [DCP] CDP"},
	})
	if s, _ := Read(); !s.Charging || s.Source != USBDCP || !s.Fast || s.Detecting {
		t.Fatalf("Read() = %+v", s)
	}
}

// A computer's USB port gives less than the 6T draws with the screen on:
// on external power, the bq27411 says Discharging. Charging, it does not
// drain; unplugged, or with no charger to say, a discharge is no drain.
func TestAWeakSourceDrains(t *testing.T) {
	for _, c := range []struct {
		battery, online string
		want            bool
	}{{"Discharging", "1", true}, {"Charging", "1", false}, {"Not charging", "1", false}, {"Full", "1", false},
		{"Discharging", "0", false}, {"Discharging", "", false}} {
		usb := map[string]string{"type": "USB", "usb_type": "Unknown [SDP] DCP CDP"}
		if c.online != "" {
			usb["online"] = c.online
		}
		supplies(t, map[string]map[string]string{
			"bq27411-0":       {"type": "Battery", "capacity": "64", "status": c.battery},
			"pmi8998-charger": usb,
		})
		if s, _ := Read(); s.Draining != c.want || s.Charging != (c.online == "1") {
			t.Errorf("battery %q, online %q: Read() = %+v; want draining %v", c.battery, c.online, s, c.want)
		}
	}
}

// A laptop's AC adapter (a Mains supply) decides as a USB charger does.
func TestAMainsSupply(t *testing.T) {
	supplies(t, map[string]map[string]string{
		"AC":   {"type": "Mains", "online": "1"},
		"BAT0": {"type": "Battery", "capacity": "100", "status": "Not charging"},
	})
	if s, _ := Read(); !s.Charging || s.Source != Mains || !s.Fast {
		t.Fatalf("on AC: Read() = %+v", s)
	}
	supplies(t, map[string]map[string]string{
		"AC":   {"type": "Mains", "online": "0"},
		"BAT0": {"type": "Battery", "capacity": "100", "status": "Full"},
	})
	if s, _ := Read(); s.Charging || s.Source != None {
		t.Fatalf("off AC: Read() = %+v", s)
	}
}

// No charger supply at all: the battery's status is all there is, and
// only "Charging" means external power.
func TestNoChargerSupply(t *testing.T) {
	for status, want := range map[string]bool{"Charging": true, "Full": false, "Discharging": false, "Unknown": false} {
		supplies(t, map[string]map[string]string{
			"battery": {"type": "Battery", "capacity": "100", "status": status},
		})
		if s, ok := Read(); !ok || s.Charging != want || s.Plug {
			t.Errorf("battery %q alone: Read() = %+v, %v; want charging %v, no plug known", status, s, ok, want)
		}
	}
	// A charger whose online says nothing does not count as one.
	supplies(t, map[string]map[string]string{
		"battery": {"type": "Battery", "capacity": "80", "status": "Charging"},
		"usb":     {"type": "USB"},
	})
	if s, _ := Read(); !s.Charging {
		t.Errorf("a charger without online: Read() = %+v", s)
	}
}

// The 6T's bq27411 fails a read of its capacity (an I2C error: a directory
// in its place stands in) while the PMI8998 answers: the level says
// nothing, the charger's online and type still count. Before, it was a
// battery at 0% on the charger, and Settings refused an install for it.
func TestAGaugeThatDoesNotAnswerHasNoLevel(t *testing.T) {
	for _, c := range []struct {
		name, capacity string
		level          int
		noLevel        bool
	}{{"a read error", "", 0, true}, {"no number", "-", 0, true}, {"60%", "60", 60, false}, {"0%", "0", 0, false}} {
		bat := map[string]string{"type": "Battery", "status": "Charging"}
		if c.name != "a read error" {
			bat["capacity"] = c.capacity
		}
		supplies(t, map[string]map[string]string{
			"bq27411-0":       bat,
			"pmi8998-charger": {"type": "USB", "online": "1", "usb_type": "Unknown SDP [DCP] CDP"},
		})
		if c.name == "a read error" {
			if err := os.Mkdir(filepath.Join(hal.SysRoot, "class", "power_supply", "bq27411-0", "capacity"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		s, ok := Read()
		if !ok || s.NoLevel != c.noLevel || s.Level != c.level || s.NotReady || !s.Charging || !s.Plug || s.Source != USBDCP {
			t.Errorf("%s: Read() = %+v, %v; want level %d, no level %v, on the dedicated charger", c.name, s, ok, c.level, c.noLevel)
		}
	}
}

// Just plugged in, the PMI8998 has not detected the charger yet and its
// usb_type answers EAGAIN (a FIFO with nothing in it stands in): Read
// returns at once, on external power, the charger not known yet. Before,
// os.ReadFile parked on the EAGAIN for good, and with it the Shell's loop.
func TestAChargerStillBeingDetected(t *testing.T) {
	supplies(t, map[string]map[string]string{
		"bq27411-0":       {"type": "Battery", "capacity": "100", "status": "Full"},
		"pmi8998-charger": {"type": "USB", "online": "1", "status": "Not charging"},
	})
	p := filepath.Join(hal.SysRoot, "class", "power_supply", "pmi8998-charger", "usb_type")
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Skip("no FIFO:", err)
	}
	fd, err := syscall.Open(p, syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fd) })
	got := make(chan Supply, 1)
	go func() {
		s, _ := Read()
		got <- s
	}()
	select {
	case s := <-got:
		if !s.Charging || s.Source != USB || s.Fast || !s.Detecting {
			t.Fatalf("Read() = %+v", s)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Read waited on usb_type answering EAGAIN")
	}
}

// notAnswering has attributes of a supply answer EAGAIN at once, as
// qcom_battmgr's do before the ADSP's battery manager is up: FIFOs with a
// writer and nothing in them.
func notAnswering(t *testing.T, supply string, attrs ...string) {
	t.Helper()
	for _, a := range attrs {
		p := filepath.Join(hal.SysRoot, "class", "power_supply", supply, a)
		os.Remove(p)
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Skip("no FIFO:", err)
		}
		fd, err := syscall.Open(p, syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { syscall.Close(fd) })
	}
}

// battmgr is the QCM6490 phones' supplies: qcom_battmgr's (Linux 6.18
// drivers/power/supply/qcom_battmgr.c, the SM8350 variant SC7280 falls
// back to) with some of their properties: a battery without
// capacity_level, the USB port with every usb_type it declares, and a
// wireless charger the boards do not have.
func battmgr(usbType string) map[string]map[string]string {
	return map[string]map[string]string{
		"qcom-battmgr-bat": {"type": "Battery", "status": "Charging", "health": "Good", "present": "1", "capacity": "64",
			"current_now": "1200000", "technology": "Li-ion", "cycle_count": "12"},
		"qcom-battmgr-usb": {"type": "USB", "online": "1", "usb_type": usbType, "current_max": "3000000"},
		"qcom-battmgr-wls": {"type": "Wireless", "online": "0"},
	}
}

// Apple's 2.1 A brick shows as BrickID (power_supply_sysfs.c), which
// qcom_battmgr declares: a dedicated charger. A PD charger is fast, a
// computer's port is not; the wireless supply's offline says nothing.
// Before, the brick was a computer's port.
func TestQcomBattmgrChargers(t *testing.T) {
	for usbType, want := range map[string]Source{
		"Unknown SDP DCP CDP ACA C [PD] PD_DRP PD_PPS BrickID": USBPD,
		"Unknown SDP DCP CDP ACA C PD PD_DRP PD_PPS [BrickID]": USBDCP,
		"Unknown [SDP] DCP CDP ACA C PD PD_DRP PD_PPS BrickID": USB,
	} {
		supplies(t, battmgr(usbType))
		s, ok := Read()
		if !ok || s.Level != 64 || !s.Charging || !s.Plug || s.Source != want || s.Fast != (want != USB) {
			t.Errorf("usb_type %q: Read() = %+v, %v; want %q", usbType, s, ok, want)
		}
	}
}

// Before the ADSP's battery manager is up (and while the ADSP restarts)
// every qcom_battmgr property answers EAGAIN: Read says the supplies are
// not ready, the gauge has no level, and neither is a battery at 0% that
// is empty. Before, it was a battery at 0% with no charger said.
func TestQcomBattmgrBeforeTheADSP(t *testing.T) {
	supplies(t, battmgr("Unknown SDP DCP CDP ACA C [PD] PD_DRP PD_PPS BrickID"))
	notAnswering(t, "qcom-battmgr-bat", "status", "health", "present", "capacity", "current_now", "technology", "cycle_count")
	notAnswering(t, "qcom-battmgr-usb", "online", "usb_type", "current_max")
	notAnswering(t, "qcom-battmgr-wls", "online")
	got := make(chan Supply, 1)
	go func() {
		s, ok := Read()
		if !ok {
			t.Error("no battery")
		}
		got <- s
	}()
	select {
	case s := <-got:
		if !s.NotReady || s.Charging || s.Plug || s.Source != None {
			t.Fatalf("Read() = %+v", s)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Read waited on attributes answering EAGAIN")
	}
	if g, ok := ReadGauge(); !ok || !g.NoCapacity || g.Empty || g.Critical || g.HasCurrent {
		t.Errorf("ReadGauge() = %+v, %v", g, ok)
	}
	// The USB port's online alone not answering: whether a charger is in
	// is not known either (the wireless supply is not a charger here).
	supplies(t, battmgr("Unknown SDP DCP CDP ACA C [PD] PD_DRP PD_PPS BrickID"))
	notAnswering(t, "qcom-battmgr-usb", "online")
	if s, _ := Read(); !s.NotReady || s.Plug {
		t.Errorf("online alone: Read() = %+v", s)
	}
	// The 6T's bq27411 answering EAGAIN (its I2C read's error) beside the
	// PMI8998 that says: a battery without a level.
	supplies(t, map[string]map[string]string{
		"bq27411-0":       {"type": "Battery", "capacity": "60", "status": "Charging"},
		"pmi8998-charger": {"type": "USB", "online": "1", "usb_type": "Unknown SDP [DCP] CDP"},
	})
	notAnswering(t, "bq27411-0", "capacity", "status")
	if s, _ := Read(); s.NotReady || !s.NoLevel || !s.Charging || !s.Plug || s.Source != USBDCP {
		t.Errorf("the 6T's: Read() = %+v", s)
	}
	if g, _ := ReadGauge(); !g.NoCapacity || g.Empty {
		t.Errorf("the 6T's: ReadGauge() = %+v", g)
	}
}

func TestSupplyEvents(t *testing.T) {
	ev := func(fields ...string) []byte {
		var b []byte
		for _, f := range fields {
			b = append(b, f...)
			b = append(b, 0)
		}
		return b
	}
	plug := ev("change@/devices/platform/soc@0/c440000.spmi/spmi-0/0-02/c440000.spmi:pmic@2:charger@1000/power_supply/pmi8998-charger",
		"ACTION=change", "DEVPATH=/devices/platform/soc@0/c440000.spmi/spmi-0/0-02/c440000.spmi:pmic@2:charger@1000/power_supply/pmi8998-charger",
		"SUBSYSTEM=power_supply", "POWER_SUPPLY_NAME=pmi8998-charger", "POWER_SUPPLY_ONLINE=1", "SEQNUM=4242")
	if !supplyEvent(plug) {
		t.Error("the charger's uevent not taken")
	}
	if supplyEvent(ev("add@/devices/virtual/input/input9", "ACTION=add", "SUBSYSTEM=input", "NAME=power_supply")) {
		t.Error("an input device's uevent taken")
	}
}
