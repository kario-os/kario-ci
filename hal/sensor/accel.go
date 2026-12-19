package sensor

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Accel is an accelerometer: the acceleration the phone feels in m/s², in
// the screen's frame (x to the screen's right, y to its top, z out of its
// face, as Android's), the push against gravity included: lying still
// face up it reads StandardGravity on z.
type Accel interface {
	Read() (Vector, error)
	Name() string
}

// StepCounter is an accelerometer's step counter.
type StepCounter interface {
	// Steps: the steps counted since the counter started.
	Steps() (int64, error)
	Name() string
}

// Vector is an acceleration in m/s².
type Vector struct{ X, Y, Z float64 }

const StandardGravity = 9.80665

// IIOAccel is an accelerometer of the IIO subsystem (the BMA400 of the
// reference phones, the kernel's bma400 driver).
type IIOAccel struct {
	dir, name string
	// mount turns the part's axes into the screen's, row by row.
	mount [9]float64
}

var identity = [9]float64{1, 0, 0, 0, 1, 0, 0, 0, 1}

// mountFiles are where the IIO subsystem puts a device's mount matrix
// (the device tree's mount-matrix), the first there is used.
var mountFiles = []string{"in_accel_mount_matrix", "in_mount_matrix", "mount_matrix"}

// OpenAccel is the first IIO device that reads acceleration on all three
// axes, nil when there is none.
func OpenAccel() *IIOAccel {
	ents, _ := os.ReadDir(iioRoot())
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), "iio:device") {
			continue
		}
		dir := filepath.Join(iioRoot(), e.Name())
		if !hasAxes(dir) {
			continue
		}
		a := &IIOAccel{dir: dir, name: read(filepath.Join(dir, "name")), mount: identity}
		for _, f := range mountFiles {
			if m, ok := parseMount(read(filepath.Join(dir, f))); ok {
				a.mount = m
				break
			}
		}
		return a
	}
	return nil
}

func hasAxes(dir string) bool {
	for _, ax := range []string{"x", "y", "z"} {
		if !exists(filepath.Join(dir, "in_accel_"+ax+"_raw")) && !exists(filepath.Join(dir, "in_accel_"+ax+"_input")) {
			return false
		}
	}
	return true
}

// parseMount reads a mount matrix as the kernel writes it: "a, b, c; d,
// e, f; g, h, i"; one of zeros is none.
func parseMount(s string) ([9]float64, bool) {
	var m [9]float64
	rows := strings.Split(s, ";")
	if len(rows) != 3 {
		return m, false
	}
	some := false
	for i, r := range rows {
		cols := strings.Split(r, ",")
		if len(cols) != 3 {
			return m, false
		}
		for j, col := range cols {
			v, err := strconv.ParseFloat(strings.TrimSpace(col), 64)
			if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
				return m, false
			}
			m[3*i+j], some = v, some || v != 0
		}
	}
	return m, some
}

func (a *IIOAccel) Name() string { return a.name }

// Read reads the three axes and turns them by the mount matrix.
func (a *IIOAccel) Read() (Vector, error) {
	var s [3]float64
	for i, ax := range []string{"x", "y", "z"} {
		v, err := a.axis(ax)
		if err != nil {
			return Vector{}, err
		}
		s[i] = v
	}
	m := a.mount
	return Vector{
		X: m[0]*s[0] + m[1]*s[1] + m[2]*s[2],
		Y: m[3]*s[0] + m[4]*s[1] + m[5]*s[2],
		Z: m[6]*s[0] + m[7]*s[1] + m[8]*s[2],
	}, nil
}

// axis reads in_accel_<ax>_input (m/s²), or in_accel_<ax>_raw with its
// offset and scale, the axis's own or those the axes share: (raw +
// offset) * scale.
func (a *IIOAccel) axis(ax string) (float64, error) {
	file := func(name string) string { return filepath.Join(a.dir, "in_accel_"+name) }
	if v, ok := number(file(ax + "_input")); ok {
		return v, nil
	}
	raw, ok := number(file(ax + "_raw"))
	if !ok {
		return 0, fmt.Errorf("%s: no %s acceleration reading", a.name, ax)
	}
	scale, ok := number(file(ax + "_scale"))
	if !ok {
		scale, ok = number(file("scale"))
	}
	if !ok {
		return 0, fmt.Errorf("%s: no scale for the %s acceleration", a.name, ax)
	}
	offset, ok := number(file(ax + "_offset"))
	if !ok {
		offset, _ = number(file("offset"))
	}
	return (raw + offset) * scale, nil
}

// Steps reads the step counter (in_steps_input), which the part keeps
// from its start.
func (m *IIOMotion) Steps() (int64, error) {
	n, ok := number(filepath.Join(m.dir, "in_steps_input"))
	if !ok {
		return 0, errors.New(m.name + ": the step count does not read")
	}
	return int64(n), nil
}

// CountsSteps: the device has a step counter, not only activity
// recognition.
func (m *IIOMotion) CountsSteps() bool { return exists(filepath.Join(m.dir, "in_steps_input")) }

// Orientations, as ui names them: the screen's edge that is up, or flat.
const (
	OrientNormal   = "normal"
	OrientBottomUp = "bottom-up"
	OrientLeftUp   = "left-up"
	OrientRightUp  = "right-up"
	OrientFaceUp   = "face-up"
	OrientFaceDown = "face-down"
)

// edges are the upright orientations by the angle of the up direction in
// the screen's plane, clockwise from its top.
var edges = []struct {
	o     string
	angle float64
}{{OrientNormal, 0}, {OrientRightUp, 90}, {OrientBottomUp, 180}, {OrientLeftUp, -90}}

// What changes the orientation. A reading counts when it is 0.5 g to 1.5
// g in all: the phone held, not swung or dropped. The phone lies flat
// when its screen leans more than flatEnter degrees from upright, and
// stands again below flatLeave; an upright orientation holds until the up
// direction is edgeKeep degrees from its edge (45 is halfway to the
// next), so that a phone held near the middle does not flip back and
// forth.
const (
	flatEnter = 65
	flatLeave = 55
	edgeKeep  = 60
)

// OrientationOf is the orientation of a phone reading v that was prev
// before ("" for none); prev again for a reading of a phone in motion.
func OrientationOf(v Vector, prev string) string {
	g := math.Sqrt(v.X*v.X + v.Y*v.Y + v.Z*v.Z)
	if g < 0.5*StandardGravity || g > 1.5*StandardGravity {
		return prev
	}
	tilt := math.Asin(v.Z/g) * 180 / math.Pi
	limit := float64(flatEnter)
	if Flat(prev) {
		limit = flatLeave
	}
	switch {
	case tilt >= limit:
		return OrientFaceUp
	case tilt <= -limit:
		return OrientFaceDown
	}
	up := math.Atan2(v.X, v.Y) * 180 / math.Pi
	best, far := "", 360.0
	for _, e := range edges {
		d := angleApart(up, e.angle)
		if e.o == prev && d <= edgeKeep {
			return prev
		}
		if d < far {
			best, far = e.o, d
		}
	}
	return best
}

func angleApart(a, b float64) float64 {
	d := math.Mod(math.Abs(a-b), 360)
	return math.Min(d, 360-d)
}

// Flat: lying face up or face down.
func Flat(o string) bool { return o == OrientFaceUp || o == OrientFaceDown }

// Rest is what an accelerometer reads held still o; false for no
// orientation.
func Rest(o string) (Vector, bool) {
	g := StandardGravity
	switch o {
	case OrientNormal:
		return Vector{Y: g}, true
	case OrientBottomUp:
		return Vector{Y: -g}, true
	case OrientLeftUp:
		return Vector{X: -g}, true
	case OrientRightUp:
		return Vector{X: g}, true
	case OrientFaceUp:
		return Vector{Z: g}, true
	case OrientFaceDown:
		return Vector{Z: -g}, true
	}
	return Vector{}, false
}

// SimAccel is an accelerometer with a step counter in memory, held still
// upright until set.
type SimAccel struct {
	mu    sync.Mutex
	v     Vector
	steps int64
}

func NewSimAccel() *SimAccel {
	v, _ := Rest(OrientNormal)
	return &SimAccel{v: v}
}

func (s *SimAccel) Name() string { return "sim" }

func (s *SimAccel) Read() (Vector, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.v, nil
}

func (s *SimAccel) Steps() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.steps, nil
}

func (s *SimAccel) Set(v Vector) {
	s.mu.Lock()
	s.v = v
	s.mu.Unlock()
}

func (s *SimAccel) SetSteps(n int64) {
	s.mu.Lock()
	s.steps = n
	s.mu.Unlock()
}
