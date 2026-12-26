// Package devrun is what the store's runtime review (package appreview)
// keeps of one device's run of a submitted app: the headless Shell's
// review step writes it, the runner reads it. Times are milliseconds from
// the start of the robot's drive.
package devrun

// Run is one device's drive of the app.
type Run struct {
	// Device is the form factor (filled in by the runner), Keypad and
	// Screen what the Shell ran with.
	Device string `json:"device,omitempty"`
	Keypad string `json:"keypad"`
	Screen string `json:"screen"`
	App    string `json:"app"`
	// Version is the package's.
	Version string `json:"version,omitempty"`
	Seed    uint64 `json:"seed"`
	// Install says why the package did not install; empty, it did.
	Install string `json:"install,omitempty"`
	// MS is how long the robot drove the app; Keys how many keys it
	// pressed.
	MS   int64 `json:"ms"`
	Keys int   `json:"keys"`
	// FirstPage is the time from the first launch to the app's first page
	// (-1: none came).
	FirstPage int64  `json:"first_page_ms"`
	Launches  int    `json:"launches"`
	Exits     []Exit `json:"exits,omitempty"`
	// NoPage are the times the app was in front without a page of its own
	// (starting, or its pages gone) for longer than the review allows, and
	// the times the system found it not responding.
	NoPage []Gap `json:"no_page,omitempty"`
	// Permissions are the runtime permissions the app asked for.
	Permissions []Permission `json:"permissions,omitempty"`
	// Caps counts the capabilities it called, by name.
	Caps          map[string]int `json:"caps,omitempty"`
	Notifications []Notification `json:"notifications,omitempty"`
	// Interruptions are what took the whole screen without the robot
	// asking: the system's call screen or alarm for the app, a page the
	// app put up by itself, the app coming to the front by itself.
	Interruptions []Event `json:"interruptions,omitempty"`
	// Dialogs are the system's confirmations the app raised (a call, a
	// text, a file saved), each once.
	Dialogs []Event `json:"dialogs,omitempty"`
	// Screens are the different pages seen, the first of each: their text
	// and, with a pixel renderer, their snapshot's file.
	Screens []Screen `json:"screens,omitempty"`
	// Actions counts the menu actions and soft keys seen on the app's
	// pages and those the robot tried; Untried names some it did not.
	Actions Coverage `json:"actions"`
	// Late are the pages that came only once a capability had answered
	// (the Shell's late-page report).
	Late []Late `json:"late,omitempty"`
}

// Exit is the app's process ending.
type Exit struct {
	At int64 `json:"at_ms"`
	// Reason is how the process ended ("exit status 1", "signal: killed"),
	// empty for a clean exit; Crash: the Shell recorded a crash.
	Reason string `json:"reason,omitempty"`
	Crash  bool   `json:"crash"`
	// AtLaunch: before its first page, or within the launch's grace.
	AtLaunch bool `json:"at_launch"`
	// System: the system ended it (low memory, a limit), not a crash.
	System bool `json:"system,omitempty"`
	// Screen is the page it was on, Keys the last keys before the end.
	Screen string   `json:"screen,omitempty"`
	Keys   []string `json:"keys,omitempty"`
	// Log is the end of the app's log the crash record kept.
	Log []string `json:"log,omitempty"`
}

// Gap is a time the app showed nothing of its own, or did not answer.
type Gap struct {
	At     int64  `json:"at_ms"`
	MS     int64  `json:"ms"`
	Why    string `json:"why"`
	Screen string `json:"screen,omitempty"`
}

// The gaps' whys.
const (
	GapNoPage     = "no page"
	GapNotRespond = "not responding"
)

// Permission is a request for a runtime permission.
type Permission struct {
	At   int64  `json:"at_ms"`
	Perm string `json:"perm"`
	Cap  string `json:"cap,omitempty"`
	// Declared: the manifest lists it; Purpose is what the system's dialog
	// said of why (empty: none).
	Declared bool   `json:"declared"`
	Purpose  string `json:"purpose,omitempty"`
	// Dialog: the system asked the user; Answer is the robot's.
	Dialog bool   `json:"dialog"`
	Answer string `json:"answer,omitempty"`
}

// Notification is one the app posted.
type Notification struct {
	At    int64  `json:"at_ms"`
	ID    string `json:"id"`
	Kind  string `json:"kind,omitempty"`
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	// InFront: the app was on the screen when it posted it.
	InFront bool `json:"in_front"`
}

// Event is something seen at a time, said in Text.
type Event struct {
	At   int64  `json:"at_ms"`
	Kind string `json:"kind"`
	Text string `json:"text,omitempty"`
}

// The interruptions' kinds.
const (
	CallScreen   = "call screen"
	Alarm        = "alarm"
	PageByItself = "page by itself"
	ToFront      = "to the front by itself"
)

// Screen is a page as the screen showed it.
type Screen struct {
	At   int64  `json:"at_ms"`
	ID   string `json:"id"`
	Text string `json:"text"`
	// PNG is the pixel snapshot's file name, in the run's pixel directory.
	PNG string `json:"png,omitempty"`
}

// Coverage is how many of the actions seen the robot tried.
type Coverage struct {
	Seen    int      `json:"seen"`
	Tried   int      `json:"tried"`
	Untried []string `json:"untried,omitempty"`
}

// Late is a page that came after a capability answered.
type Late struct {
	Screen string `json:"screen"`
	Action string `json:"action"`
	Cap    string `json:"cap"`
	WaitMS int64  `json:"wait_ms"`
	N      int    `json:"n"`
}
