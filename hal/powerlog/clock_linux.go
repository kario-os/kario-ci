package powerlog

import (
	"time"

	"golang.org/x/sys/unix"
)

// clocks is CLOCK_MONOTONIC and CLOCK_BOOTTIME; tests replace it.
var clocks = func() (mono, boot time.Duration) {
	var m, b unix.Timespec
	_ = unix.ClockGettime(unix.CLOCK_MONOTONIC, &m)
	_ = unix.ClockGettime(unix.CLOCK_BOOTTIME, &b)
	return time.Duration(m.Nano()), time.Duration(b.Nano())
}
