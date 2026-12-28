package power

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kario-os/kario/hal"
)

func TestGaugeOfTheFirstBattery(t *testing.T) {
	supplies(t, map[string]map[string]string{
		"bq27411-0": {"type": "Battery", "capacity": "100", "status": "Full", "capacity_level": "Full", "current_now": "1520000"},
		"pmi8998":   {"type": "USB", "online": "1"},
		"zz-second": {"type": "Battery", "capacity": "3", "status": "Charging", "capacity_level": "Critical"},
	})
	g, ok := ReadGauge()
	if !ok || g != (Gauge{Status: "Full", Current: 1520000, HasCurrent: true}) {
		t.Fatalf("ReadGauge() = %+v, %v", g, ok)
	}
}

func TestGaugeCriticalWithoutCurrentOrCapacity(t *testing.T) {
	supplies(t, map[string]map[string]string{
		"battery": {"type": "Battery", "status": "Charging", "capacity_level": "Critical"},
	})
	g, ok := ReadGauge()
	if !ok || g != (Gauge{Status: "Charging", NoCapacity: true, Critical: true, Empty: true}) {
		t.Fatalf("ReadGauge() = %+v, %v", g, ok)
	}
	supplies(t, map[string]map[string]string{"usb": {"type": "USB", "online": "1"}})
	if g, ok := ReadGauge(); ok || g != (Gauge{}) {
		t.Errorf("no battery: ReadGauge() = %+v, %v", g, ok)
	}
}

// Empty is Android's rule: capacity_level Critical, or 0% on a gauge
// without capacity_level, its battery present; a read that fails is not
// empty, nor is 0% on a gauge whose capacity_level says otherwise. Before,
// the gauge said nothing of 0%.
func TestGaugeEmptyByAndroidsRule(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		// failing: attributes whose read fails (the bq27411's ENODEV
		// while it cannot read its flags).
		failing []string
		empty   bool
	}{
		{"Critical", map[string]string{"capacity": "2", "capacity_level": "Critical"}, nil, true},
		{"0% without capacity_level", map[string]string{"capacity": "0"}, nil, true},
		{"1% without capacity_level", map[string]string{"capacity": "1"}, nil, false},
		{"0% at Low", map[string]string{"capacity": "0", "capacity_level": "Low"}, nil, false},
		{"0%, not present", map[string]string{"capacity": "0", "present": "0"}, nil, false},
		{"0%, capacity_level failing", map[string]string{"capacity": "0"}, []string{"capacity_level"}, false},
		{"the bq27411 without its flags", map[string]string{"present": "0"}, []string{"capacity", "capacity_level"}, false},
		{"no capacity", map[string]string{}, nil, false},
	} {
		files := map[string]string{"type": "Battery", "status": "Discharging"}
		for f, v := range tc.files {
			files[f] = v
		}
		supplies(t, map[string]map[string]string{"battery": files})
		for _, f := range tc.failing {
			// A directory: reading it fails with EISDIR, not ENOENT.
			if err := os.Mkdir(filepath.Join(hal.SysRoot, "class", "power_supply", "battery", f), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if g, ok := ReadGauge(); !ok || g.Empty != tc.empty {
			t.Errorf("%s: ReadGauge() = %+v, %v; want Empty %v", tc.name, g, ok, tc.empty)
		}
	}
}
