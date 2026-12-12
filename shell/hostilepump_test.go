package shell

import (
	"strings"
	"syscall"
	"testing"
	"time"
)

// A loop latency sample still queued when a measurement's last pump ended
// is not the next measurement's: it waited through what the test did in
// between (TestHostileApps/toolong counted one of 0.45 s, waiting through
// a collection and an app's start). Here the loop's last closure runs past
// the pump's end, the samples posted meanwhile wait 300 ms for the next
// pump, and none counts for the measurement it makes.
func TestHostilePumpLeavesQueuedSamplesOut(t *testing.T) {
	r := &hostileRig{t: t, c: &Core{ev: make(chan func(), 512)}}
	for range 5 {
		r.c.ev <- func() { time.Sleep(200 * time.Millisecond) }
		r.pump(20 * time.Millisecond)
		if len(r.c.ev) > 0 {
			break
		}
	}
	if len(r.c.ev) == 0 {
		t.Fatal("no sample left queued: the case tells nothing")
	}
	r.loop, r.gen = nil, r.gen+1
	time.Sleep(300 * time.Millisecond)
	r.pump(50 * time.Millisecond)
	if m := quantile(r.loop, 1); m > 250*time.Millisecond {
		t.Fatalf("a sample queued before the measurement counted: %v", m)
	}
}

// syncOnTheLoop holds the thread in a system call for d, as an fsync on
// the loop would.
func syncOnTheLoop(d time.Duration) {
	ts := syscall.NsecToTimespec(d.Nanoseconds())
	for syscall.Nanosleep(&ts, &ts) == syscall.EINTR {
	}
}

// While the loop is measured (ownLoop), a closure that holds it is named
// by what the loop's goroutine was doing, for a failure to say; outside a
// measurement nothing is caught.
func TestHostilePumpSaysWhatHeldTheLoop(t *testing.T) {
	r := &hostileRig{t: t, c: &Core{ev: make(chan func(), 512)}}
	r.c.ev <- func() { syncOnTheLoop(2 * heldAfter) }
	r.pump(3 * heldAfter)
	if got := r.heldCalls(); got != "nothing caught" {
		t.Fatalf("caught outside a measurement: %s", got)
	}
	done := r.ownLoop()
	r.c.ev <- func() { syncOnTheLoop(4 * heldAfter) }
	r.pump(5 * heldAfter)
	done()
	if p := quantile(r.own, 1); p < heldAfter {
		t.Fatalf("the loop's longest own stall %v: the case tells nothing", p)
	}
	if got := r.heldCalls(); !strings.Contains(got, "syscall") || !strings.Contains(got, "shell.syncOnTheLoop") {
		t.Fatalf("held by: %s; want the loop in syncOnTheLoop's system call", got)
	}
}
