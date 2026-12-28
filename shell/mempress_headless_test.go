package shell

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// shorten sets *v to d for the test.
func shorten(t *testing.T, v *time.Duration, d time.Duration) {
	old := *v
	*v = d
	t.Cleanup(func() { *v = old })
}

// fakeCleanup plays the low-memory cleanup on a mem-press: once memory.high
// is on (and with full the group uses all of it, with ready once ready says
// so), the group goes over it (memory.events high, unless calm) and the
// cleanup ends the apps of order, the first at once, then one every 20 ms;
// kernel: the kernel's OOM killer ends a process as well. held: an app it
// ends goes only once memory.high is off, and it ends the next only once
// the limit is back on.
type fakeCleanup struct {
	c                        *Core
	base                     string
	order                    []*App
	calm, kernel, full, held bool
	ready                    func() bool
	// ends: how many it ended; rearmed: memory.high when it ended the
	// second.
	ends    int
	rearmed string
}

func (f *fakeCleanup) start() { f.c.Post(f.watch) }

func (f *fakeCleanup) watch() {
	high, err := strconv.ParseInt(cgRead(filepath.Join(f.base, "memory.high")), 10, 64)
	used, _ := strconv.ParseInt(cgRead(filepath.Join(f.base, "memory.current")), 10, 64)
	if err != nil || f.full && used < high || f.ready != nil && !f.ready() {
		postSoon(f.c, f.watch)
		return
	}
	if !f.calm {
		setKey(filepath.Join(f.base, "memory.events"), "high", 5)
	}
	if f.kernel {
		setKey(filepath.Join(f.base, "memory.events"), "oom_kill", 1)
	}
	limit := filepath.Join(f.base, "memory.high")
	var end func()
	end = func() {
		if len(f.order) == 0 {
			return
		}
		if f.held && cgRead(limit) == "max" {
			postSoon(f.c, end)
			return
		}
		a := f.order[0]
		f.order = f.order[1:]
		f.c.lowMem.count++
		if f.ends++; f.ends == 2 {
			f.rearmed = cgRead(limit)
		}
		if !f.held {
			a.running = false
			time.AfterFunc(20*time.Millisecond, func() { f.c.Post(end) })
			return
		}
		var goes func()
		goes = func() {
			if cgRead(limit) != "max" {
				postSoon(f.c, goes)
				return
			}
			a.running = false
			postSoon(f.c, end)
		}
		postSoon(f.c, goes)
	}
	end()
}

// cleanupEndsIn is memPressFor where the cleanup ends the apps named by
// itself: mem-press returns as soon as they are gone, so only a cleanup
// that never does waits it out.
const cleanupEndsIn = raceScale * 30 * time.Second

// Under real pressure the Shell's low-memory cleanup must end the apps
// named, in their order, before the kernel's OOM killer ends anything.
func TestMemPressCleanupBeforeTheKernel(t *testing.T) {
	for _, tc := range []struct {
		name         string
		order        []string
		calm, kernel bool
		want         string // in the error; "" none
	}{
		{"in order", []string{"com.test.frozen", "com.test.bg"}, false, false, ""},
		{"out of order", []string{"com.test.bg", "com.test.frozen"}, false, false, "com.test.bg ended before com.test.frozen"},
		{"the foreground", []string{"com.test.frozen", "com.test.fg"}, false, false, "com.test.fg ended before com.test.bg"},
		{"the kernel too", []string{"com.test.frozen", "com.test.bg"}, false, true, "the kernel's OOM killer ended processes before the low-memory cleanup"},
		{"too slow", []string{"com.test.frozen"}, false, false, "com.test.bg still runs"},
		{"no pressure", []string{"com.test.frozen", "com.test.bg"}, true, false, "memory.events high did not move"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Only the cleanup too slow has mem-press wait its time out.
			wait := cleanupEndsIn
			if tc.name == "too slow" {
				wait = 300 * time.Millisecond
			}
			shorten(t, &memPressFor, wait)
			c, base := memFillCore(t)
			f := &fakeCleanup{c: c, base: base, calm: tc.calm, kernel: tc.kernel}
			for _, id := range tc.order {
				f.order = append(f.order, c.appByID(id))
			}
			f.start()
			var out strings.Builder
			err := (&Runner{C: c, Out: &out}).memPress("com.test.frozen com.test.bg 8")
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("%v\n%s", err, out.String())
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("error %v, want %q\n%s", err, tc.want, out.String())
			}
			if tc.want == "" {
				for _, s := range []string{"memory.high +32 MB", "com.test.frozen after ", "com.test.bg after ", "memory.events high +5 max +0 oom +0 oom_kill +0", "the low-memory cleanup ended 2"} {
					if !strings.Contains(out.String(), s) {
						t.Errorf("no %q in\n%s", s, out.String())
					}
				}
			}
			if got := cgRead(filepath.Join(base, "memory.high")); got != "max" {
				t.Errorf("memory.high afterwards %q, want max", got)
			}
		})
	}
}

// replaceMemPressWrite stands in for the memfd's writes for the test.
func replaceMemPressWrite(t *testing.T, f func(fd int, p []byte) (int, error)) {
	old := memPressWrite
	memPressWrite = f
	t.Cleanup(func() { memPressWrite = old })
}

// replaceMemPressKernel has mem-press see the kernel release for the test.
func replaceMemPressKernel(t *testing.T, release string) {
	old := memPressKernel
	memPressKernel = func() string { return release }
	t.Cleanup(func() { memPressKernel = old })
}

// Each write is charged to the group and nothing reclaims it. mem-press
// writes until the group is a memPressPast-th of memory.high over it, no
// further: what the kernel makes the group's tasks, the Shell's among
// them, wait grows with the square of the excess. Before Linux 5.13 it
// writes only under the limit: on 5.10 a group whose memory reclaim cannot
// free stays over it, and every task in it, the Shell's loop and the
// writes too, reclaims the pages the others read back, without end.
func TestMemPressStaysNearTheLimit(t *testing.T) {
	for _, tc := range []struct {
		kernel string
		past   int64 // how far over memory.high it may write
		wrote  string
	}{
		{"6.18.54-yocto-standard", (1<<20 + memFillOver) / memPressPast, "writes up to 1/16 over it"},
		{"5.10.272-android12-9-00001-g0123456789ab", 0, "writes only under it; wrote 32 MB"},
	} {
		t.Run(tc.kernel, func(t *testing.T) {
			shorten(t, &memPressFor, cleanupEndsIn)
			replaceMemPressKernel(t, tc.kernel)
			c, base := memFillCore(t)
			current := filepath.Join(base, "memory.current")
			var over atomic.Int64
			replaceMemPressWrite(t, func(_ int, p []byte) (int, error) {
				used, _ := strconv.ParseInt(cgRead(current), 10, 64)
				used += int64(len(p))
				if high, err := strconv.ParseInt(cgRead(filepath.Join(base, "memory.high")), 10, 64); err == nil {
					over.Store(max(over.Load(), used-high))
				}
				return len(p), os.WriteFile(current, []byte(strconv.FormatInt(used, 10)+"\n"), 0o644)
			})
			f := &fakeCleanup{c: c, base: base, order: []*App{c.appByID("com.test.frozen"), c.appByID("com.test.bg")}, full: true}
			f.start()
			var out strings.Builder
			if err := (&Runner{C: c, Out: &out}).memPress("com.test.frozen com.test.bg 64"); err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			if over.Load() >= tc.past+memPressChunk {
				t.Errorf("the group went %d kB over memory.high:\n%s", over.Load()>>10, out.String())
			}
			if !strings.Contains(out.String(), tc.wrote) {
				t.Errorf("no %q in\n%s", tc.wrote, out.String())
			}
		})
	}
}

// The kernel takes a write over memory.high back out of the group's page
// cache (the programs' text, which they read back: the pressure), and the
// group stays at the limit while there is cache to take. The cleanup acts
// once the cache is gone, which only writes past the limit bring about.
func TestMemPressWritesPastTheLimit(t *testing.T) {
	shorten(t, &memPressFor, cleanupEndsIn)
	replaceMemPressKernel(t, "6.18.54-yocto-standard")
	c, base := memFillCore(t)
	current, high := filepath.Join(base, "memory.current"), filepath.Join(base, "memory.high")
	var cache atomic.Int64
	cache.Store(1 << 20)
	replaceMemPressWrite(t, func(_ int, p []byte) (int, error) {
		used, _ := strconv.ParseInt(cgRead(current), 10, 64)
		used += int64(len(p))
		if limit, err := strconv.ParseInt(cgRead(high), 10, 64); err == nil && used > limit {
			taken := min(cache.Load(), used-limit)
			cache.Add(-taken)
			used -= taken
		}
		return len(p), os.WriteFile(current, []byte(strconv.FormatInt(used, 10)+"\n"), 0o644)
	})
	f := &fakeCleanup{c: c, base: base, order: []*App{c.appByID("com.test.frozen"), c.appByID("com.test.bg")},
		ready: func() bool { return cache.Load() == 0 }}
	f.start()
	var out strings.Builder
	if err := (&Runner{C: c, Out: &out}).memPress("com.test.frozen com.test.bg 64"); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, s := range []string{"com.test.frozen after ", "com.test.bg after ", "the low-memory cleanup ended 2"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("no %q in\n%s", s, out.String())
		}
	}
}

// The kernel holds a write above memory.high until the limit is off.
// mem-press takes the limit off before it waits for its writes: it waited
// first, and on Linux 5.10 the run hung with the limit on.
func TestMemPressLiftsTheLimitBeforeWaitingForItsWrites(t *testing.T) {
	c, base := memFillCore(t)
	high, gone := filepath.Join(base, "memory.high"), make(chan struct{})
	replaceMemPressWrite(t, func(_ int, p []byte) (int, error) {
		for cgRead(high) != "max" {
			select {
			case <-gone:
				return 0, errors.New("the test gave up")
			case <-time.After(time.Millisecond):
			}
		}
		return len(p), nil
	})
	f := &fakeCleanup{c: c, base: base, order: []*App{c.appByID("com.test.frozen"), c.appByID("com.test.bg")}}
	f.start()
	var out strings.Builder
	res := make(chan error, 1)
	go func() { res <- (&Runner{C: c, Out: &out}).memPress("com.test.frozen com.test.bg 8") }()
	select {
	case err := <-res:
		if err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
	case <-time.After(10 * time.Second):
		close(gone)
		<-res
		t.Fatalf("mem-press waited for its write with memory.high on:\n%s", out.String())
	}
}

// On Linux 5.10 a task over memory.high stays in the kernel's reclaim,
// dying or not: an app the cleanup ends goes only once the limit is off.
// mem-press takes it off from the cleanup's end until the app is gone, and
// puts it back on above what the group uses then for the next app. Before,
// the first app never went.
func TestMemPressLiftsTheLimitWhileAnEndedAppGoes(t *testing.T) {
	shorten(t, &memPressFor, cleanupEndsIn)
	c, base := memFillCore(t)
	f := &fakeCleanup{c: c, base: base, order: []*App{c.appByID("com.test.frozen"), c.appByID("com.test.bg")}, held: true}
	f.start()
	var out strings.Builder
	if err := (&Runner{C: c, Out: &out}).memPress("com.test.frozen com.test.bg 8"); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if want := strconv.Itoa(1<<20 + memFillOver); f.rearmed != want {
		t.Errorf("memory.high %q when the cleanup ended the second app, want %s", f.rearmed, want)
	}
	for _, s := range []string{"com.test.frozen after ", "com.test.bg after ", " s later", "the low-memory cleanup ended 2"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("no %q in\n%s", s, out.String())
		}
	}
	if got := cgRead(filepath.Join(base, "memory.high")); got != "max" {
		t.Errorf("memory.high afterwards %q, want max", got)
	}
}

// An app the kernel ended for its own limit, or that went some other way,
// fails mem-fill; the limit goes all the same.
func TestMemFillNotForTheSystemsMemory(t *testing.T) {
	shorten(t, &memTakenInFor, 200*time.Millisecond)
	c, base := memFillCore(t)
	k := &fakeOOMKiller{c: c, base: base, victims: []*App{c.appByID("com.test.frozen")}, notSystem: true}
	k.start()
	var out strings.Builder
	err := (&Runner{C: c, Out: &out}).memFill("com.test.frozen 64")
	if err == nil || !strings.Contains(err.Error(), "com.test.frozen ended, but not as the kernel's OOM kill for the system's memory") {
		t.Fatalf("error %v\n%s", err, out.String())
	}
	if got := cgRead(filepath.Join(base, "memory.max")); got != "max" {
		t.Errorf("memory.max afterwards %q, want max", got)
	}
}
