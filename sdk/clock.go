package sdk

import (
	"strconv"
	"time"

	"github.com/kario-os/kario/sdk/internal/clock"
)

// clockOffset is how far ahead of the machine's clock the system's is, in
// milliseconds (ui.EnvClockOffset, ui.EventClock): 0 outside a selftest.
// It and zone are the whole process's, kept in package clock for package
// sdktest to put back.
var clockOffset = &clock.Offset

// zone is the time zone in force since the last time zone event (nil
// before one: TZ's at the start, time.Local). time.Local is the process's
// and is never replaced: any goroutine reads it at any time (time.Now, log).
var zone = &clock.Zone

// Now is the time as the system has it: the machine's clock, moved as a
// selftest moves the Shell's (timeshift, clock-at), in the time zone in
// force. Read the time of day from it (today's date, an alarm's minute, a
// message's time); measure durations with time.Now and time.Since.
func Now() time.Time {
	return time.Now().Add(time.Duration(clockOffset.Load()) * time.Millisecond).In(Zone())
}

// Zone is the time zone in force: the one TZ named at the start, then the
// one each time zone event names. Show a stored time in it
// (time.Unix(at, 0).In(sdk.Zone())); time.Local stays the zone at the start,
// New having read it before a time zone event can move TZ.
func Zone() *time.Location {
	if loc := zone.Load(); loc != nil {
		return loc
	}
	return time.Local
}

func setClock(ms string) {
	if n, err := strconv.ParseInt(ms, 10, 64); err == nil {
		clockOffset.Store(n)
	}
}
