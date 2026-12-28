package ui

// The accelerometer (24-sku-framework.md §5): which way up the phone is
// held, and the steps its step counter has counted.
//
// orientation.watch (no permission; the app in front only) answers an
// OrientationState and sends "orientation" events with one as the
// orientation changes, the first once it is known, until orientation.stop;
// while the app is in the background nothing comes, and coming back it
// gets the orientation then. steps.get (the activity permission) answers
// Steps, in the foreground or not. A phone without an accelerometer
// refuses both with ErrNoAccelerometer; one whose accelerometer counts no
// steps refuses steps.get with ErrNoStepCounter.
const (
	CapOrientationWatch = "orientation.watch"
	CapOrientationStop  = "orientation.stop"
	CapStepsGet         = "steps.get"

	// PermActivity: the steps the phone counted (steps.get), a runtime
	// permission.
	PermActivity = "activity"

	// EventOrientation brings an OrientationState.
	EventOrientation = "orientation"

	ErrNoAccelerometer  = "this phone has no accelerometer"
	ErrNoStepCounter    = "this phone has no step counter"
	ErrOrientationFront = "orientation is for the app in front only"
	ErrStepsUnreadable  = "the step counter does not read"
)

// Orientations: the edge of the screen that is up (bottom-up: held upside
// down), or the phone lying flat, its screen up or down.
const (
	OrientNormal   = "normal"
	OrientBottomUp = "bottom-up"
	OrientLeftUp   = "left-up"
	OrientRightUp  = "right-up"
	OrientFaceUp   = "face-up"
	OrientFaceDown = "face-down"
)

// OrientationState: Orientation is "" while not known yet; Upright is the
// last of normal, bottom-up, left-up and right-up, which a flat phone
// keeps showing ("" before the first).
type OrientationState struct {
	Watching    bool   `json:"watching"`
	Orientation string `json:"orientation,omitempty"`
	Upright     string `json:"upright,omitempty"`
}

// Steps: the steps counted since Since (Unix seconds: when the counter
// started, at the phone's start).
type Steps struct {
	Steps int64 `json:"steps"`
	Since int64 `json:"since"`
}

// OrientationTurn is how many quarter turns clockwise content turns to
// stand upright on a screen held o (Node's Turn); 0 for a flat or unknown
// one.
func OrientationTurn(o string) int {
	switch o {
	case OrientRightUp:
		return 1
	case OrientBottomUp:
		return 2
	case OrientLeftUp:
		return 3
	}
	return 0
}

// Settings › Display and brightness › Lift to wake: with the screen off,
// lifting the phone from lying flat lights it. The row and the setting
// are there only on a phone with an accelerometer (settings.get's
// "accelerometer").
const SettingLiftToWake = "lift_to_wake"
