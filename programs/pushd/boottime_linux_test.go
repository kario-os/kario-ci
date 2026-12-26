package pushd

import (
	"testing"
	"time"
)

// The watchdog is a timerfd on CLOCK_BOOTTIME: it fires once at the time
// it was last set to, and never once stopped.
func TestBootTimer(t *testing.T) {
	fired := make(chan time.Time, 4)
	start := time.Now()
	w := newBootTimer(30*time.Millisecond, func() { fired <- time.Now() })
	defer w.Stop()
	if _, ok := w.(*bootTimer); !ok {
		t.Fatalf("%T, want a timerfd", w)
	}
	w.Reset(150 * time.Millisecond)
	select {
	case at := <-fired:
		if took := at.Sub(start); took < 140*time.Millisecond {
			t.Errorf("fired after %s, set to 150ms", took)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("did not fire")
	}
	select {
	case <-fired:
		t.Error("fired twice")
	case <-time.After(200 * time.Millisecond):
	}
	stopped := newBootTimer(30*time.Millisecond, func() { fired <- time.Now() })
	stopped.Stop()
	select {
	case <-fired:
		t.Error("a stopped timer fired")
	case <-time.After(200 * time.Millisecond):
	}
}
