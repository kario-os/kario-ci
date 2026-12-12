package sensor

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kario-os/kario/hal"
)

// The first device with a step counter or activity recognition, its step
// counter turned on; moved when the count changed since the read before
// or the engine does not see the phone still; a light sensor or a plain
// accelerometer is none.
func TestOpenMotion(t *testing.T) {
	root := t.TempDir()
	hal.SysRoot = root
	t.Cleanup(func() { hal.SysRoot = "/sys" })
	fakeIIO(t, root, "iio:device0", map[string]string{"name": "stk3310", "in_illuminance_raw": "250"})
	fakeIIO(t, root, "iio:device1", map[string]string{"name": "bmi160", "in_accel_x_raw": "12"})
	if OpenMotion() != nil {
		t.Fatal("an activity engine where there is none")
	}
	fakeIIO(t, root, "iio:device2", map[string]string{"name": "bma400", "in_accel_x_raw": "3", "in_steps_input": "120",
		"in_steps_en": "0", "in_activity_still_input": "1"})
	m := OpenMotion()
	if m == nil || m.Name() != "bma400" {
		t.Fatalf("OpenMotion() = %v", m)
	}
	dev := filepath.Join(root, "bus", "iio", "devices", "iio:device2")
	if b, _ := os.ReadFile(filepath.Join(dev, "in_steps_en")); string(b) != "1" {
		t.Errorf("the step counter left off: in_steps_en %q", b)
	}
	moved := func(want bool) {
		t.Helper()
		if got, err := m.Moved(); err != nil || got != want {
			t.Errorf("Moved() = %v, %v; want %v", got, err, want)
		}
	}
	moved(false)
	moved(false)
	fakeIIO(t, root, "iio:device2", map[string]string{"in_steps_input": "131"})
	moved(true)
	moved(false)
	fakeIIO(t, root, "iio:device2", map[string]string{"in_activity_still_input": "0"})
	moved(true)
	fakeIIO(t, root, "iio:device2", map[string]string{"in_activity_still_input": "1"})
	moved(false)

	os.Remove(filepath.Join(dev, "in_activity_still_input"))
	fakeIIO(t, root, "iio:device2", map[string]string{"in_steps_input": "x"})
	if _, err := m.Moved(); err == nil {
		t.Error("no error when neither reads")
	}

	steps := filepath.Join(root, "bus", "iio", "devices", "iio:device3")
	fakeIIO(t, root, "iio:device3", map[string]string{"name": "still-only", "in_activity_still_input": "0"})
	os.RemoveAll(dev)
	if m := OpenMotion(); m == nil || m.Name() != "still-only" {
		t.Fatalf("activity recognition alone: %v", m)
	} else if got, err := m.Moved(); err != nil || !got {
		t.Errorf("not still at the first read: %v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(steps, "in_steps_en")); err == nil {
		t.Error("in_steps_en written where the device has none")
	}
}
