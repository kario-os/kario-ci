package sdwatch

import (
	"testing"
	"time"
)

// Every service's beats fall on the same moments: whole beats of the
// monotonic clock.
func TestBeatsOnTheMonotonicClocksWholeBeats(t *testing.T) {
	ms := time.Millisecond
	for _, c := range []struct{ now, beat, want time.Duration }{
		{37 * ms, 10 * ms, 3 * ms},
		{40 * ms, 10 * ms, 10 * ms},
		{0, 15 * time.Second, 15 * time.Second},
		{time.Hour + 15*time.Second + 1, 15 * time.Second, 15*time.Second - 1},
	} {
		if got := untilBeat(c.now, c.beat); got != c.want {
			t.Errorf("at %v, %v to the next beat of %v, not %v", c.now, got, c.beat, c.want)
		}
	}
	a := monotonic()
	time.Sleep(ms)
	if b := monotonic(); a <= 0 || b < a+ms {
		t.Errorf("the monotonic clock read %v, then %v a millisecond later", a, b)
	}
}
