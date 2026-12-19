package sensor

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/kario-os/kario/hal"
)

func near(a, b Vector) bool {
	return math.Abs(a.X-b.X) < 1e-9 && math.Abs(a.Y-b.Y) < 1e-9 && math.Abs(a.Z-b.Z) < 1e-9
}

func removeIIO(t *testing.T, root, dev string, files ...string) {
	t.Helper()
	for _, f := range files {
		os.Remove(filepath.Join(root, "bus", "iio", "devices", dev, f))
	}
}

// The first device with all three axes; raw counts times the shared
// scale (plus an offset), or an axis's own scale, or m/s² as they are;
// turned into the screen's frame by the mount matrix; a light sensor, an
// accelerometer missing an axis or a raw count without a scale is none.
func TestOpenAccel(t *testing.T) {
	root := t.TempDir()
	hal.SysRoot = root
	t.Cleanup(func() { hal.SysRoot = "/sys" })
	fakeIIO(t, root, "iio:device0", map[string]string{"name": "stk3310", "in_illuminance_raw": "250"})
	fakeIIO(t, root, "iio:device1", map[string]string{"name": "half", "in_accel_x_raw": "1", "in_accel_y_raw": "2"})
	if a := OpenAccel(); a != nil {
		t.Fatalf("an accelerometer where there is none: %s", a.Name())
	}
	fakeIIO(t, root, "iio:device2", map[string]string{"name": "bma400", "in_accel_x_raw": "0", "in_accel_y_raw": "1024",
		"in_accel_z_raw": "-8", "in_accel_scale": "0.009576", "in_accel_offset": "8"})
	a := OpenAccel()
	if a == nil || a.Name() != "bma400" {
		t.Fatalf("OpenAccel() = %v", a)
	}
	if v, err := a.Read(); err != nil || !near(v, Vector{X: 8 * 0.009576, Y: 1032 * 0.009576, Z: 0}) {
		t.Errorf("Read() = %+v, %v", v, err)
	}
	fakeIIO(t, root, "iio:device2", map[string]string{"in_accel_z_scale": "0.5", "in_accel_z_offset": "0", "in_accel_x_input": "-1.5"})
	if v, err := a.Read(); err != nil || !near(v, Vector{X: -1.5, Y: 1032 * 0.009576, Z: -4}) {
		t.Errorf("an axis's own scale and offset, an axis in m/s²: %+v, %v", v, err)
	}

	// A part mounted turned a quarter clockwise: its x is the screen's -y.
	fakeIIO(t, root, "iio:device2", map[string]string{"in_mount_matrix": "0, 1, 0; -1, 0, 0; 0, 0, 1"})
	a = OpenAccel()
	if v, err := a.Read(); err != nil || !near(v, Vector{X: 1032 * 0.009576, Y: 1.5, Z: -4}) {
		t.Errorf("turned by the mount matrix: %+v, %v", v, err)
	}
	fakeIIO(t, root, "iio:device2", map[string]string{"in_accel_mount_matrix": "-1, 0, 0; 0, -1, 0; 0, 0, -1"})
	a = OpenAccel()
	if v, _ := a.Read(); !near(v, Vector{X: 1.5, Y: -1032 * 0.009576, Z: 4}) {
		t.Errorf("in_accel_mount_matrix before in_mount_matrix: %+v", v)
	}

	fakeIIO(t, root, "iio:device2", map[string]string{"in_accel_x_input": "x", "in_accel_x_raw": "3"})
	removeIIO(t, root, "iio:device2", "in_accel_scale", "in_accel_x_scale")
	if _, err := a.Read(); err == nil {
		t.Error("a raw count without a scale read")
	}
}

// A mount matrix is nine numbers in three rows; anything else, or all
// zeros, is none.
func TestParseMount(t *testing.T) {
	if m, ok := parseMount("1, 0, 0; 0, 1, 0; 0, 0, 1"); !ok || m != identity {
		t.Errorf("the identity: %v %v", m, ok)
	}
	if m, ok := parseMount(" 0.5,-0.866,0;0.866, 0.5, 0; 0, 0, 1 "); !ok || m[1] != -0.866 || m[3] != 0.866 {
		t.Errorf("a turn of 60 degrees: %v %v", m, ok)
	}
	for _, bad := range []string{"", "1, 0, 0; 0, 1, 0", "1, 0; 0, 1; 0, 0", "1, 0, 0; 0, 1, 0; 0, 0, x", "0, 0, 0; 0, 0, 0; 0, 0, 0", "1, 0, 0; 0, 1, 0; 0, 0, NaN"} {
		if _, ok := parseMount(bad); ok {
			t.Errorf("%q read as a mount matrix", bad)
		}
	}
}

// tilted is what a phone reads still with the up direction up degrees
// clockwise from the screen's top, its screen leaning back degrees from
// upright.
func tilted(up, back float64) Vector {
	g := StandardGravity
	r, b := up*math.Pi/180, back*math.Pi/180
	return Vector{X: g * math.Cos(b) * math.Sin(r), Y: g * math.Cos(b) * math.Cos(r), Z: g * math.Sin(b)}
}

// Each edge up, or flat; held near the middle between two edges, or
// tilted near flat, an orientation holds until well past it; a phone
// swung or dropped keeps the one before.
func TestOrientationOf(t *testing.T) {
	for _, o := range []string{OrientNormal, OrientBottomUp, OrientLeftUp, OrientRightUp, OrientFaceUp, OrientFaceDown} {
		v, ok := Rest(o)
		if !ok {
			t.Fatalf("no rest for %s", o)
		}
		for _, prev := range []string{"", OrientNormal, OrientFaceUp} {
			if got := OrientationOf(v, prev); got != o {
				t.Errorf("at rest %s (before %q): %q", o, prev, got)
			}
		}
	}
	if _, ok := Rest("sideways"); ok {
		t.Error("a rest for no orientation")
	}
	for _, c := range []struct {
		up, back float64
		prev     string
		want     string
	}{
		{30, 0, "", OrientNormal},
		{50, 0, "", OrientRightUp},
		{50, 0, OrientNormal, OrientNormal},
		{59, 0, OrientNormal, OrientNormal},
		{61, 0, OrientNormal, OrientRightUp},
		{-50, 0, OrientNormal, OrientNormal},
		{-70, 0, OrientNormal, OrientLeftUp},
		{170, 20, OrientRightUp, OrientBottomUp},
		{-175, 0, OrientBottomUp, OrientBottomUp},
		{140, 0, OrientBottomUp, OrientBottomUp},
		{0, 60, OrientNormal, OrientNormal},
		{0, 70, OrientNormal, OrientFaceUp},
		{0, 60, OrientFaceUp, OrientFaceUp},
		{0, 50, OrientFaceUp, OrientNormal},
		{90, 50, OrientFaceUp, OrientRightUp},
		{0, -70, OrientLeftUp, OrientFaceDown},
		{0, -60, OrientFaceDown, OrientFaceDown},
	} {
		if got := OrientationOf(tilted(c.up, c.back), c.prev); got != c.want {
			t.Errorf("leaning %g° to %g° back, before %q: %q, want %q", c.up, c.back, c.prev, got, c.want)
		}
	}
	for _, v := range []Vector{{Y: 2}, {X: 9, Y: 9, Z: 9}, {}} {
		if got := OrientationOf(v, OrientLeftUp); got != OrientLeftUp {
			t.Errorf("in motion %+v: %q, want the one before", v, got)
		}
	}
}

// The step count reads where the device counts steps; one with activity
// recognition alone counts none.
func TestMotionSteps(t *testing.T) {
	root := t.TempDir()
	hal.SysRoot = root
	t.Cleanup(func() { hal.SysRoot = "/sys" })
	fakeIIO(t, root, "iio:device0", map[string]string{"name": "bma400", "in_steps_input": "120", "in_steps_en": "1"})
	m := OpenMotion()
	if m == nil || !m.CountsSteps() {
		t.Fatalf("no step counter: %v", m)
	}
	if n, err := m.Steps(); n != 120 || err != nil {
		t.Errorf("Steps() = %d, %v", n, err)
	}
	fakeIIO(t, root, "iio:device0", map[string]string{"in_steps_input": "131"})
	if n, _ := m.Steps(); n != 131 {
		t.Errorf("after 11 more steps: %d", n)
	}
	removeIIO(t, root, "iio:device0", "in_steps_input")
	fakeIIO(t, root, "iio:device0", map[string]string{"in_activity_still_input": "1"})
	if m.CountsSteps() {
		t.Error("activity recognition alone counts steps")
	}
	if _, err := m.Steps(); err == nil {
		t.Error("a step count read where there is none")
	}
}

// The simulated accelerometer reads upright until set; its step counter
// counts what it is set to.
func TestSimAccel(t *testing.T) {
	s := NewSimAccel()
	if v, err := s.Read(); err != nil || OrientationOf(v, "") != OrientNormal {
		t.Errorf("at first %+v, %v", v, err)
	}
	v, _ := Rest(OrientLeftUp)
	s.Set(v)
	s.SetSteps(42)
	if got, _ := s.Read(); got != v {
		t.Errorf("set %+v, read %+v", v, got)
	}
	if n, err := s.Steps(); n != 42 || err != nil {
		t.Errorf("Steps() = %d, %v", n, err)
	}
	var _ Accel = s
	var _ StepCounter = s
	var _ StepCounter = &IIOMotion{}
}
