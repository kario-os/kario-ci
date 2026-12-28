package power

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"github.com/kario-os/kario/hal"
)

// Gauge is what the battery's fuel gauge says besides its level (Read);
// the zero value is a gauge that says nothing more.
type Gauge struct {
	// Status is the battery's own status: "Charging", "Discharging",
	// "Not charging", "Full", "Unknown" ("" without one).
	Status string
	// NoCapacity: the battery has no capacity to read, so Read's level
	// (0) means nothing.
	NoCapacity bool
	// Critical: capacity_level is "Critical", the gauge's own nearly
	// empty (the bq27411's SOCF flag, about 2% by default).
	Critical bool
	// Empty: the battery is empty by Android's rule (BatteryService), the
	// charger aside: Critical, or, where the gauge has no capacity_level,
	// a capacity of 0 with the battery present. A read that fails says
	// neither: the bq27411 fails every attribute but present while it
	// cannot read its flags.
	Empty bool
	// Current is current_now in microamps, when HasCurrent: positive into
	// the battery by the sysfs ABI, though older drivers and test_power
	// report a charge as negative.
	Current    int
	HasCurrent bool
}

// ReadGauge is the first battery's gauge, the battery Read reads; false
// when there is none.
func ReadGauge() (Gauge, bool) {
	dirs, _ := filepath.Glob(filepath.Join(hal.SysRoot, "class", "power_supply", "*"))
	for _, d := range dirs {
		if read(d, "type") != "Battery" {
			continue
		}
		level, lerr := attr(d, "capacity_level")
		g := Gauge{Status: read(d, "status"), Critical: level == "Critical"}
		capacity, err := strconv.Atoi(read(d, "capacity"))
		if err != nil {
			g.NoCapacity = true
		}
		g.Empty = g.Critical || errors.Is(lerr, os.ErrNotExist) && err == nil && capacity <= 0 && read(d, "present") != "0"
		if v, err := strconv.Atoi(read(d, "current_now")); err == nil {
			g.Current, g.HasCurrent = v, true
		}
		return g, true
	}
	return Gauge{}, false
}
