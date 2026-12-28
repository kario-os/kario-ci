//go:build !linux

package powerlog

import "time"

var started = time.Now()

// clocks: without CLOCK_BOOTTIME no time counts as suspended.
var clocks = func() (mono, boot time.Duration) {
	d := time.Since(started)
	return d, d
}
