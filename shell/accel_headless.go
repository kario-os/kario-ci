package shell

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/ui"
)

// accelStep is the script's accel command (headless.go): the simulated
// accelerometer and what the Shell made of it.
func (r *Runner) accelStep(arg string) error {
	c := r.C
	s := &c.accel
	f := strings.Fields(arg)
	num := func(i, def int) (int, error) {
		if i >= len(f) {
			return def, nil
		}
		return strconv.Atoi(f[i])
	}
	usage := errors.New("accel tilt <orientation> | orientation <orientation> [ms] | turned <quarters> [ms] | lifted [ms] | unlifted [ms]")
	if len(f) == 0 {
		return usage
	}
	switch f[0] {
	case "tilt":
		if len(f) != 2 {
			return usage
		}
		if !c.SetTilt(f[1]) {
			return fmt.Errorf("accel tilt %s: no simulated accelerometer, or no such orientation", f[1])
		}
	case "orientation":
		ms, err := num(2, 3000)
		if len(f) < 2 || err != nil {
			return usage
		}
		if _, ok := r.waitFor(func(string) bool { return s.orient == f[1] }, ms); !ok {
			return fmt.Errorf("the phone reads %q, want %s (reading: %v)", s.orient, f[1], s.polling)
		}
	case "turned":
		want, err := num(1, -1)
		ms, err2 := num(2, 3000)
		if err != nil || err2 != nil || want < 0 || want > 3 {
			return usage
		}
		if _, ok := r.waitFor(func(string) bool { got, ok := c.photoTurned(); return ok && got == want }, ms); !ok {
			got, ok := c.photoTurned()
			if !ok {
				return errors.New("the page in front shows no photo")
			}
			return fmt.Errorf("the photo is turned %d quarters, want %d", got, want)
		}
	case "lifted":
		ms, err := num(1, 3000)
		if err != nil {
			return usage
		}
		if _, ok := r.waitFor(func(string) bool { return s.lifts > s.looked }, ms); !ok {
			return fmt.Errorf("no lift lit the screen (the phone reads %q, reading: %v)", s.orient, s.polling)
		}
		s.looked = s.lifts
	case "unlifted":
		ms, err := num(1, 1000)
		if err != nil {
			return usage
		}
		r.pump(time.Duration(ms*max(1, r.Scale)) * time.Millisecond)
		if s.lifts > s.looked {
			s.looked = s.lifts
			return fmt.Errorf("a lift lit the screen (the phone reads %q)", s.orient)
		}
	default:
		return usage
	}
	return nil
}

// photoTurned is the quarter turns of the first photo on the page of the
// app in front; false without one.
func (c *Core) photoTurned() (int, bool) {
	if c.fg == nil || c.fg.top() == nil {
		return 0, false
	}
	for _, n := range c.fg.top().S.Body {
		if n.Kind == ui.KindImage {
			return n.Turn, true
		}
	}
	return 0, false
}
