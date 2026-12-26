package shell

import (
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// shellStarted is when this Shell's process started, near enough (its
// packages' initialisation): a restart in place execs a new one.
var shellStarted = time.Now()

// sinceBoot is CLOCK_BOOTTIME, the time since the kernel booted with its
// suspends; false where it cannot be read.
var sinceBoot = func() (time.Duration, bool) {
	var ts unix.Timespec
	if unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts) != nil {
		return 0, false
	}
	return time.Duration(ts.Nano()), true
}

// lockDrawn, after a screen is drawn: the first lock screen drawn since
// the start (locked, no call over it, the boot animation over, the screen
// lit) gets one line in the log, how long after the Shell started and
// after the kernel booted, so the boot to the lock screen (a phone with a
// PIN starts locked) needs no stopwatch (45-6t-checklist.md §14.137).
// Later locks get none.
func (c *Core) lockDrawn() {
	if c.lock.drawn || !c.keylock || c.anyCall() || c.factory != nil || c.screen.dark() {
		return
	}
	c.lock.drawn = true
	line := fmt.Sprintf("lock screen first drawn (locked: %s): %d ms after the Shell started", c.lock.why, time.Since(shellStarted).Milliseconds())
	if up, ok := sinceBoot(); ok {
		line += fmt.Sprintf(", %d ms after the kernel booted", up.Milliseconds())
	}
	c.log.Print(line)
}
