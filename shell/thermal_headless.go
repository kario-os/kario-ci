package shell

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

var errThermalStep = errors.New("thermal <type> <degrees> | thermal real | thermal level <level> [ms] | thermal fps <n> [ms]")

// thermalStep is the script's thermal command (headless.go): simulated
// thermal zones, the Shell's level and the renderer's cap (thermal.go).
func (r *Runner) thermalStep(arg string) error {
	c := r.C
	f := strings.Fields(arg)
	ms := 3000
	if len(f) == 3 {
		n, err := strconv.Atoi(f[2])
		if err != nil {
			return errThermalStep
		}
		ms = n
	}
	switch {
	case len(f) == 1 && f[0] == "real":
		c.ThermalReal()
	case len(f) >= 2 && f[0] == "level":
		if _, ok := r.waitFor(func(string) bool { return c.ThermalLevel() == f[1] }, ms); !ok {
			return fmt.Errorf("the thermal level is %s, want %s", c.ThermalLevel(), f[1])
		}
	case len(f) >= 2 && f[0] == "fps":
		want, err := strconv.Atoi(f[1])
		if err != nil {
			return errThermalStep
		}
		// A renderer without "fps" (the text one) is told nothing: the
		// Shell's cap for it is what is checked then.
		capped := func() int {
			if g := c.gui; g != nil && g.info.Has("fps") {
				return c.thermal.fps
			}
			return c.thermalCap()
		}
		if _, ok := r.waitFor(func(string) bool { return capped() == want }, ms); !ok {
			return fmt.Errorf("the renderer's cap is %d frames a second (0: none), want %d", capped(), want)
		}
	case len(f) == 2:
		deg, err := strconv.ParseFloat(f[1], 64)
		if err != nil {
			return errThermalStep
		}
		return c.SetThermal(f[0], deg)
	default:
		return errThermalStep
	}
	return nil
}
