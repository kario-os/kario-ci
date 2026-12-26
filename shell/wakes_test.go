package shell

import (
	"maps"
	"strings"
	"testing"
	"time"
)

// With the screen off the Shell's timers (the housekeeping, the loop's
// watchdog, the renderer's watchdog) are due on one grid and no frame
// timer fires. Before, the loop's watchdog beat every second on a grid of
// its own, the renderer's on another, and every event armed a frame timer:
// the Shell woke about ten times a second with nothing to do. Counted in
// due instants and events: a loaded machine holds timers up, it does not
// add instants to the grid.
func TestScreenOffWakeBudget(t *testing.T) {
	const grid = 100 * time.Millisecond
	saved := [2]time.Duration{loopBeatOff, paintBeatOff}
	loopBeatOff, paintBeatOff = grid, 3*grid
	t.Cleanup(func() { loopBeatOff, paintBeatOff = saved[0], saved[1] })
	c, g, _, _, _ := paintWatchRig(t, "steady")
	answered(t, g)
	c.WatchLoop()
	var from time.Duration
	_ = c.onLoop(func() error {
		c.screenOff("timeout")
		c.screen.tick.Store(int64(grid))
		from = sinceLoopEpoch()
		return nil
	})
	const turns = 30
	var got WakeCounts
	for end := time.Now().Add(30 * time.Second); got.Turns < turns; time.Sleep(grid) {
		if time.Now().After(end) {
			t.Fatalf("%d housekeeping turns in 30 s with the screen off", got.Turns)
		}
		got = c.wakes.counts(time.Now())
	}
	slots := int64((sinceLoopEpoch()-from)/grid) + 1
	if !got.Dark {
		t.Fatal("the meter does not count: the screen is on")
	}
	// One instant over for each timer armed before the screen went off.
	if got.Instants > slots+3 {
		t.Errorf("the Shell's timers were due at %d instants in %d slots of the grid", got.Instants, slots)
	}
	// A turn's events: the housekeeping, the loop watchdog's beat, the
	// renderer's answer.
	if got.Events > 3*got.Turns+8 {
		t.Errorf("%d events in %d housekeeping turns", got.Events, got.Turns)
	}
	if got.Frames > 1 {
		t.Errorf("%d frame timers fired with the screen off", got.Frames)
	}
	var named int64
	for _, n := range got.Sources {
		named += n
	}
	if len(got.Sources) < wakeSourcesShown && named != got.Events {
		t.Errorf("the sources name %d of %d events: %v", named, got.Events, got.Sources)
	}
	t.Logf("%+v in %d slots", got, slots)
}

// The audit names what each event with the screen off ran, Go's name for
// the function posted to the loop, since the screen went off and since the
// Shell started (report 017b's night counted the events, not whose).
func TestWakeAuditNamesTheSources(t *testing.T) {
	var m wakeMeter
	c := &Core{}
	f := func() {}
	const fName = "shell.TestWakeAuditNamesTheSources.func1"
	m.event(f)
	m.screenDark(true, time.Now())
	m.event(f)
	m.event(f)
	m.event(c.trySleep)
	m.event(nil)
	if got := m.counts(time.Now()); got.Events != 4 || !maps.Equal(got.Sources, map[string]int64{fName: 2, "shell.(*Core).trySleep-fm": 1, "?": 1}) {
		t.Errorf("screen off: %d events from %v", got.Events, got.Sources)
	}
	m.screenDark(false, time.Now())
	m.screenDark(true, time.Now())
	m.event(f)
	if got := m.counts(time.Now()); !maps.Equal(got.Sources, map[string]int64{fName: 1}) {
		t.Errorf("the screen off again: %v", got.Sources)
	}
	if all := m.bySource(0); all[fName] != 3 || len(all) != 3 {
		t.Errorf("since the start: %v", all)
	}
	if top := m.bySource(1); !maps.Equal(top, map[string]int64{fName: 3}) {
		t.Errorf("the largest: %v", top)
	}
	st := standbyShell{Sleeps: true, Events: 40, Sources: map[string]int64{"shell.(*Core).startPush.func2": 10, "shell.(*Core).trySleep.func1": 30}}
	want := "  loop events with the screen off since the Shell started (40), by what they ran: shell.(*Core).trySleep.func1 30, shell.(*Core).startPush.func2 10\n"
	if got := st.lines(time.Now()); !strings.Contains(got, want) {
		t.Errorf("the standby report's Shell part:\n%s\nlacks\n%s", got, want)
	}
}
