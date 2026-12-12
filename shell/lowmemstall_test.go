package shell

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// stallCore is a Shell whose memory pressure is a file of the test's, with
// memory enough available, apps frozen and running in the background (in
// that order, each the cleanup's next pick: bg0, bg1, ...) and one in the
// foreground; psi writes the file.
func stallCore(t *testing.T, frozen, running int) (*Core, func(avg10 float64, total int64)) {
	t.Helper()
	recordOOMScores(t)
	savedMem, savedRead := appMemoryOf, readMemOf
	appMemoryOf = func(*Core, *App) int64 { return 1 }
	readMemOf = func(c *Core) memState { m := c.readMem(); m.totalKB, m.availKB = 1000, 900; return m }
	t.Cleanup(func() { appMemoryOf, readMemOf = savedMem, savedRead })
	dir := t.TempDir()
	fg := &App{M: &Manifest{ID: "fg"}, running: true, proc: &os.Process{}}
	c := &Core{log: log.New(io.Discard, "", 0), cg: &cgroups{base: dir}, apps: []*App{fg}, fg: fg, mru: []*App{fg}}
	for i := range frozen + running {
		c.apps = append(c.apps, &App{M: &Manifest{ID: fmt.Sprintf("bg%d", i)}, running: true, frozen: i < frozen, proc: &os.Process{}})
	}
	return c, func(avg10 float64, total int64) {
		s := fmt.Sprintf("some avg10=%.2f avg60=0.00 avg300=0.00 total=%d\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n", avg10, total)
		if err := os.WriteFile(filepath.Join(dir, "memory.pressure"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// memCheck is the cleanup's next check, the pauses before it over; it
// returns the app it ended, "" none. The checks come back to back: the
// cleanup counts the stall of a check sooner than lowMemEvery after the
// last against lowMemEvery, so each stands for a second.
func memCheck(c *Core) string {
	was := map[*App]bool{}
	for _, a := range c.apps {
		was[a] = a.ending
	}
	c.lowMem.checked, c.lowMem.killed = time.Time{}, time.Time{}
	c.checkMemory()
	for _, a := range c.apps {
		if a.ending && !was[a] {
			return a.M.ID
		}
	}
	return ""
}

// A burst of memory pressure, then none: avg10 falls only about a tenth a
// second (on QEMU 14 s from a burst to under 10%), and the cleanup ended a
// background app at every check meanwhile, running ones too while avg10
// was 20% or more. Now it ends one at most once the stall stops: at the
// check whose second the stall ended in.
func TestLowMemoryStopsWithThePressure(t *testing.T) {
	c, psi := stallCore(t, 4, 2)
	psi(0, 0)
	if e := memCheck(c); e != "" {
		t.Fatalf("no pressure: ended %s", e)
	}
	psi(30, 800_000)
	if e := memCheck(c); e != "bg0" {
		t.Fatalf("the burst: ended %q, want bg0", e)
	}
	var after []string
	for i, avg10 := range []float64{27.2, 24.6, 22.2, 20.1, 18.2, 16.5, 14.9, 13.5, 12.2, 11, 10, 9} {
		// The stall ends half way into the first of these seconds.
		psi(avg10, 1_300_000)
		if e := memCheck(c); e != "" {
			after = append(after, fmt.Sprintf("%s (avg10 %.1f%%, check %d)", e, avg10, i+1))
		}
	}
	if len(after) > 1 {
		t.Fatalf("ended %d after the stall stopped, want one at most: %s", len(after), strings.Join(after, ", "))
	}
}

// Steady pressure: the stall goes on, avg10 climbs, and the cleanup ends
// background apps as it did by avg10 alone: frozen ones once memory is
// tight, running ones too once it is low.
func TestLowMemoryUnderSteadyPressure(t *testing.T) {
	c, psi := stallCore(t, 2, 2)
	psi(0, 0)
	memCheck(c)
	var got []string
	for i, avg10 := range []float64{6, 11.5, 16, 20.5, 24.5, 28} {
		psi(avg10, int64(i+1)*900_000)
		got = append(got, memCheck(c))
	}
	if want := []string{"", "bg0", "bg1", "bg2", "bg3", ""}; !slices.Equal(got, want) {
		t.Fatalf("ended %q at each check, want %q", got, want)
	}
}

// The first check has no stall before it to judge by: avg10 alone (a
// burst's, long over) ends nothing; the next check judges the stall since.
func TestLowMemoryFirstCheck(t *testing.T) {
	c, psi := stallCore(t, 1, 1)
	psi(35, 5_000_000)
	if e := memCheck(c); e != "" {
		t.Fatalf("the first check: ended %s for avg10 alone", e)
	}
	psi(34, 5_000_000)
	if e := memCheck(c); e != "" {
		t.Fatalf("no stall since the first check: ended %s", e)
	}
	psi(34, 5_400_000)
	if e := memCheck(c); e != "bg0" {
		t.Fatalf("stalled 40%% since: ended %q, want bg0", e)
	}
}

// After a fill both wait, the cleanup held back, until the group stalls on
// memory under tightMemPSI of a while, not until avg10 is that low too (14
// s on QEMU). The cleanup then judges the stall from then on, not the
// fill's: with avg10 still at 35% it ends no background app.
func TestMemFillWaitsForTheStallToStop(t *testing.T) {
	shorten(t, &memSettleFor, 400*time.Millisecond)
	recordOOMScores(t)
	saved := readMemOf
	readMemOf = func(c *Core) memState { m := c.readMem(); m.totalKB, m.availKB = 1000, 900; return m }
	t.Cleanup(func() { readMemOf = saved })
	for _, stops := range []bool{true, false} {
		c, base := memFillCore(t)
		canary := &App{M: &Manifest{ID: "com.test.canary", Name: "canary"}, running: true, frozen: true, proc: &os.Process{}}
		c.apps = append(c.apps, canary)
		// Not running at the Shutdown: it waits for a running app's process.
		t.Cleanup(func() { canary.running = false })
		total := int64(2_000_000)
		psi := func(avg10 float64) {
			_ = os.WriteFile(filepath.Join(base, "memory.pressure"), fmt.Appendf(nil, "some avg10=%.2f avg60=9.00 avg300=2.00 total=%d\n", avg10, total), 0o644)
		}
		psi(0)
		c.checkMemory()
		psi(35)
		k := &fakeOOMKiller{c: c, base: base, victims: []*App{c.appByID("com.test.frozen")}}
		k.start()
		// The fill stalls the group 2.5 s; after it the group stalls all
		// the time, unless it stops.
		var t0 time.Time
		done := false
		var stall func()
		stall = func() {
			if done {
				return
			}
			total = 4_500_000 + time.Since(t0).Microseconds()
			psi(35)
			time.AfterFunc(10*time.Millisecond, func() { c.Post(stall) })
		}
		c.Post(func() {
			total = 4_500_000
			psi(35)
			if !stops {
				t0 = time.Now()
				stall()
			}
		})
		before := time.Unix(1, 0)
		c.lowMem.killed, c.lowMem.pressed = before, true
		var out strings.Builder
		err := (&Runner{C: c, Out: &out}).memFill("com.test.frozen 64")
		done = true
		if stops {
			if err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			for _, s := range []string{"memory stall (some) 2.5 s", "memory some avg10 35.0% then"} {
				if !strings.Contains(out.String(), s) {
					t.Errorf("no %q in\n%s", s, out.String())
				}
			}
		} else if err == nil || !strings.Contains(err.Error(), "the group's memory still stalled") {
			t.Errorf("the stall goes on: error %v\n%s", err, out.String())
		}
		if !c.lowMem.killed.Equal(before) || c.lowMem.pressed {
			t.Errorf("the stall stops %v: the cleanup's last kill %v (want %v), pressed %v", stops, c.lowMem.killed, before, c.lowMem.pressed)
		}
		c.lowMem.checked = time.Time{}
		c.checkMemory()
		if canary.ending {
			t.Errorf("the stall stops %v: the cleanup ended a background app for the fill's stall (avg10 35%%)", stops)
		}
	}
}
