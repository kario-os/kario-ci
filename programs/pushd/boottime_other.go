//go:build !linux

package pushd

import "time"

var started = time.Now()

func sinceBoot() time.Duration { return time.Since(started) }

func newBootTimer(d time.Duration, f func()) watchdog { return goTimer{time.AfterFunc(d, f)} }
