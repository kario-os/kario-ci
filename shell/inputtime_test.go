package shell

import (
	"testing"
	"time"
)

// A stamp on CLOCK_MONOTONIC is the same moment on the Shell's clock; one
// after the read, or longer than inputAge before it (another clock, the
// wall clock's time), is the read.
func TestInputTime(t *testing.T) {
	read := time.Now()
	mono := func(d time.Duration) time.Duration { return time.Duration(monoMicros(read.Add(d))) * time.Microsecond }
	for _, x := range []struct {
		name  string
		stamp time.Duration
		want  time.Duration
	}{
		{"300 ms before", mono(-300 * time.Millisecond), -300 * time.Millisecond},
		{"9 s before", mono(-9 * time.Second), -9 * time.Second},
		{"11 s before", mono(-11 * time.Second), 0},
		{"after the read", mono(time.Second), 0},
		{"none", 0, 0},
		{"the wall clock's", time.Duration(read.UnixNano()), 0},
	} {
		if got := inputTime(x.stamp, read).Sub(read); got < x.want-2*time.Microsecond || got > x.want+2*time.Microsecond {
			t.Errorf("%s: %v after the read, want %v", x.name, got, x.want)
		}
	}
}

// The selftest's presses of a burst are made keyGap apart whatever the
// runner took between them, never later than now.
func TestBurstAt(t *testing.T) {
	now := time.Now()
	if got := burstAt(time.Time{}, keyGap); got.Before(now) || time.Since(got) > time.Second {
		t.Errorf("the first press at %v, not now (%v)", got, now)
	}
	long := now.Add(-time.Second)
	if got := burstAt(long, keyGap); !got.Equal(long.Add(keyGap)) {
		t.Errorf("after a press a second ago: %v after it, want %v", got.Sub(long), keyGap)
	}
	if got := burstAt(now, time.Hour); got.After(time.Now()) || got.Before(now) {
		t.Errorf("a gap not yet over: %v after the press before", got.Sub(now))
	}
}
