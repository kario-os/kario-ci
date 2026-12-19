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
// by what the loop's goroutine was doing, for a failure to say, once for
// each heldAfter it holds the loop; outside a measurement, before or after
// it, nothing is caught.
func TestHostilePumpSaysWhatHeldTheLoop(t *testing.T) {
	saysWhatHeldTheLoop(t)
}

// So too in a process of thousands of goroutines, as the whole package's
// is: there each catch's dump stopped the world once for each doubling of
// its buffer, the catches of every sample piled up, and none was done when
// the hold ended ("held by: nothing caught": 50 of 50 runs with these).
func TestHostilePumpSaysWhatHeldTheLoopAmongThousandsOfGoroutines(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	for range 5000 {
		go parkedCalls(12, release)
	}
	saysWhatHeldTheLoop(t)
}

// parkedCalls parks its goroutine n calls deep until release is closed.
func parkedCalls(n int, release <-chan struct{}) {
	if n == 0 {
		<-release
		return
	}
	parkedCalls(n-1, release)
}

func saysWhatHeldTheLoop(t *testing.T) {
	r := &hostileRig{t: t, c: &Core{ev: make(chan func(), 512)}}
	unmeasured := func() string {
		r.c.ev <- func() { syncOnTheLoop(2 * heldAfter) }
		r.pump(3 * heldAfter)
		return r.heldCalls()
	}
	if got := unmeasured(); got != "nothing caught" {
		t.Fatalf("caught before a measurement: %s", got)
	}
	done := r.ownLoop()
	r.c.ev <- func() { syncOnTheLoop(4 * heldAfter) }
	t0 := time.Now()
	r.pump(5 * heldAfter)
	pumped := time.Since(t0)
	done()
	if p := quantile(r.own, 1); p < heldAfter {
		t.Fatalf("the loop's longest own stall %v: the case tells nothing", p)
	}
	got := r.heldCalls()
	if !strings.Contains(got, "syscall") || !strings.Contains(got, "shell.syncOnTheLoop") {
		t.Fatalf("held by: %s; want the loop in syncOnTheLoop's system call", got)
	}
	if n := strings.Count(got, "into a wait"); n > int(pumped/heldAfter) {
		t.Errorf("%d catches in a pump of %v, more than one for each %v: %s", n, pumped.Round(time.Millisecond), heldAfter, got)
	}
	if after := unmeasured(); after != got {
		t.Errorf("caught after the measurement: %s", strings.TrimPrefix(after, got))
	}
}
