package main

import (
	"errors"
	"strings"

	"github.com/kario-os/kario/ui"
)

// orientationCheck: the app in front watches the orientation and stops
// watching it; a phone without an accelerometer says it has none.
func orientationCheck(app caller) error {
	var st ui.OrientationState
	err := app.Call(ui.CapOrientationWatch, nil, &st)
	switch {
	case err != nil && strings.HasSuffix(err.Error(), ui.ErrNoAccelerometer):
		return nil
	case err != nil:
		return err
	case !st.Watching:
		return errors.New(tr.T("orientation.watch answered %+v", st))
	}
	if err := app.Call(ui.CapOrientationStop, nil, &st); err != nil {
		return err
	}
	if st.Watching {
		return errors.New(tr.T("orientation.stop answered %+v", st))
	}
	return nil
}
