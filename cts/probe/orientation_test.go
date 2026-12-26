package main

import (
	"errors"
	"testing"

	"github.com/kario-os/kario/ui"
)

// orientationShell answers orientation.watch and orientation.stop with
// what each case gives.
type orientationShell struct {
	watch, stop ui.OrientationState
	err         error
}

func (s orientationShell) Call(capName string, _, out any) error {
	if s.err != nil {
		return s.err
	}
	st := s.watch
	if capName == ui.CapOrientationStop {
		st = s.stop
	}
	*out.(*ui.OrientationState) = st
	return nil
}

// A phone with an accelerometer watches and stops, one without one says
// so; a watch that is not on, a stop that leaves it on or another refusal
// fails.
func TestOrientationCheck(t *testing.T) {
	on := ui.OrientationState{Watching: true, Orientation: ui.OrientNormal, Upright: ui.OrientNormal}
	for _, c := range []struct {
		name  string
		shell orientationShell
		ok    bool
	}{
		{"watches and stops", orientationShell{watch: on}, true},
		{"no accelerometer", orientationShell{err: errors.New(ui.CapOrientationWatch + ": " + ui.ErrNoAccelerometer)}, true},
		{"not in front", orientationShell{err: errors.New(ui.CapOrientationWatch + ": " + ui.ErrOrientationFront)}, false},
		{"the watch not on", orientationShell{}, false},
		{"the stop leaves it on", orientationShell{watch: on, stop: on}, false},
	} {
		if err := orientationCheck(c.shell); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
