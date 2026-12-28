package shell

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/svc"
)

// camera-pattern: the frames of camerad's fake camera provider
// (camerad/test/fakeprovider.cpp), as the viewfinder on top gets them from
// phone-mediad, are its test pattern upright: the top quarter green, the
// rest red on the left and blue on the right. A camera turned the wrong way
// or mirrored puts the green on a side or the red on the right.

// patternW×patternH is the size camera-pattern asks the viewfinder's stream
// for: 3:4, as the camera's upright frames are (1200×1600), so mediad crops
// none of them away as it does to fit the viewfinder's own size.
const patternW, patternH = 90, 120

// patternSpots are where camera-pattern looks, in eighths of the frame's
// width and height, away from the pattern's edges, and the colour there.
var patternSpots = []struct {
	x, y int
	want string
}{
	{2, 1, "green"}, {4, 1, "green"}, {6, 1, "green"},
	{2, 5, "red"}, {2, 7, "red"}, {6, 5, "blue"}, {6, 7, "blue"},
}

// colorName is green, red or blue for a colour strong in that channel alone
// (the fake's are 0 255 1, 254 0 0 and 0 0 254 once phone-camerad converts
// them to RGB), else other.
func colorName(r, g, b uint8) string {
	const strong, weak = 160, 96
	switch {
	case g >= strong && r < weak && b < weak:
		return "green"
	case r >= strong && g < weak && b < weak:
		return "red"
	case b >= strong && r < weak && g < weak:
		return "blue"
	}
	return "other"
}

// patternMisses are the spots of f not of the pattern's colour.
func patternMisses(f *media.Frame) []string {
	var out []string
	for _, s := range patternSpots {
		x, y := s.x*f.W/8, s.y*f.H/8
		r, g, b := f.At(x, y)
		if got := colorName(r, g, b); got != s.want {
			out = append(out, fmt.Sprintf("(%d,%d) is %s (%d %d %d), not %s", x, y, got, r, g, b, s.want))
		}
	}
	return out
}

// cameraPattern subscribes to the stream of the topmost viewfinder and waits
// up to ms (default 10 s) for a frame of the upright pattern.
func (r *Runner) cameraPattern(arg string) error {
	ms, err := strconv.Atoi(strings.TrimSpace(arg))
	if err != nil {
		ms = 10000
	}
	stream := ""
	for _, o := range r.C.overlays {
		if v, ok := o.(*captureOverlay); ok {
			stream = v.stream
		}
	}
	if stream == "" {
		return errors.New("camera-pattern: no viewfinder is open")
	}
	sub, err := media.Subscribe(filepath.Join(r.C.cfg.RunDir, svc.MediadFramesSock), stream, patternW, patternH, nil)
	if err != nil {
		return err
	}
	defer sub.Close()
	end := time.Now().Add(time.Duration(ms*max(1, r.Scale)) * time.Millisecond)
	var misses []string
	seen := 0
	for {
		if f, n := sub.Latest(); f != nil && n != seen {
			seen = n
			if misses = patternMisses(f); misses == nil {
				fmt.Fprintf(r.Out, "PHONE-CAMERA-PATTERN: stream=%s frame=%dx%d upright after %d frames\n", stream, f.W, f.H, n)
				return nil
			}
		}
		if sub.Ended() || time.Now().After(end) {
			break
		}
		r.pump(30 * time.Millisecond)
	}
	if seen == 0 {
		return fmt.Errorf("no frame of %s within %d ms", stream, ms)
	}
	return fmt.Errorf("the camera's pattern is not upright in %d frames: %s", seen, strings.Join(misses, "; "))
}
