package shell

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// memFillCore is a Shell with three apps running in a delegated group made
// of files, as mem-fill and mem-press read it.
func memFillCore(t *testing.T) (*Core, string) {
	t.Helper()
	shorten(t, &memSettleIn, 50*time.Millisecond)
	c := snapCore(t)
	base := t.TempDir()
	if err := os.Mkdir(filepath.Join(base, "shell"), 0o755); err != nil {
		t.Fatal(err)
	}
	events := "low 0\nhigh 0\nmax 0\noom 0\noom_kill 0\noom_group_kill 0\n"
	for name, v := range map[string]string{"memory.max": "max\n", "memory.high": "max\n", "memory.current": "1048576\n",
		"memory.events": events, "shell/memory.events": events,
		"memory.pressure": "some avg10=0.00 avg60=0.00 avg300=0.00 total=0\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"} {
		if err := os.WriteFile(filepath.Join(base, name), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c.cg = &cgroups{base: base, feat: cgFeatures{Memory: true, MemoryHigh: true}}
	for _, id := range []string{"com.test.frozen", "com.test.bg", "com.test.fg"} {
		c.apps = append(c.apps, &App{M: &Manifest{ID: id, Name: id}, running: true})
		if err := os.Mkdir(c.cg.dir(id), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(c.cg.dir(id), "memory.events"), []byte(events), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// fakeOOMKiller.start replaces it.
	write := memFillWrite
	t.Cleanup(func() { memFillWrite = write })
	return c, base
}

// setKey sets one value of a flat-keyed group file.
func setKey(path, key string, v int64) {
	lines := strings.Split(cgRead(path), "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, key+" ") {
			lines[i] = key + " " + strconv.FormatInt(v, 10)
		}
	}
	_ = os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

// postSoon posts f to the loop in a moment.
func postSoon(c *Core, f func()) { time.AfterFunc(2*time.Millisecond, func() { c.Post(f) }) }

// fakeOOMKiller plays the kernel's OOM killer on a mem-fill, in the fill's
// writes: once the group took room (1 MB unless set) since the limit went
// on, the next page has it start an OOM (oom in the group's memory.events)
// and look at the limit (the first lateLooks OOMs look only once mem-fill
// has taken it off; an OOM that finds it off lets go), then end the next
// of victims, with dump only once mem-fill has taken the limit off (a
// report that outlasts mem-fill's look) (oom_kill in the group's
// memory.events and the app's own group's, and in the Shell's own group's
// with shellToo). With window, a charge that waited at the limit retries
// at the kill, while the victim exits: with the limit still on then, the
// kernel ends the next of victims too, or one of the Shell's own group.
// With other, another task's allocation has it kill instead, on the loop,
// while the fill's write waits at the limit; the loop then stays busy
// until the limit is off (atBusy: memory.max then). An app frees freed (0:
// enough): past that, what the fill writes while the limit is still on has
// the kernel end one of the Shell's own group too. The Shell takes an
// OOM's deaths in, in their order, once the limit is off again; atLook,
// atKill and atTakeIn are memory.max then. notSystem: the Shell does not
// take it as a kill for the system's memory.
type fakeOOMKiller struct {
	c                                  *Core
	base                               string
	victims                            []*App
	shellToo, notSystem, other, window bool
	room, freed                        int64
	dump                               bool
	lateLooks                          int
	atLook, atKill, atTakeIn, atBusy   []string

	mu sync.Mutex
	// ooms, kills, shellKills: the group's and the Shell's own group's;
	// since: what the fill wrote since the limit went on, over: since the
	// kill.
	ooms, kills, shellKills, since, over int64
	killed, overKilled                   bool
}

func (k *fakeOOMKiller) start() {
	if k.room == 0 {
		k.room = 1 << 20
	}
	memFillWrite = k.write
}

func (k *fakeOOMKiller) limit() string { return cgRead(filepath.Join(k.base, "memory.max")) }

func (k *fakeOOMKiller) write(_ int, p []byte) (int, error) {
	page := os.Getpagesize()
	for off := 0; off < len(p); off += page {
		n := int64(min(page, len(p)-off))
		if k.limit() == "max" {
			continue
		}
		var killed chan struct{}
		k.mu.Lock()
		switch {
		case k.killed:
			if k.over += n; k.freed > 0 && k.over > k.freed && !k.overKilled {
				k.overKilled = true
				k.oom()
				k.kill(nil, k.limit())
			}
		case k.since >= k.room && len(k.victims) > 0 && !k.other:
			k.outOfMemory(n)
		case k.since >= k.room && len(k.victims) > 0:
			a := k.victims[0]
			k.victims, k.killed, k.over = k.victims[1:], true, n
			killed = make(chan struct{})
			k.c.Post(func() {
				k.mu.Lock()
				k.oom()
				k.kill(a, k.limit())
				k.mu.Unlock()
				close(killed)
				k.busy()
				k.c.Post(k.takeIn(a))
			})
		}
		k.since += n
		k.mu.Unlock()
		if killed != nil {
			select {
			case <-killed:
			case <-time.After(oomWaitsFor):
			}
		}
	}
	return len(p), nil
}

// outOfMemory is an OOM in the fill's write of n bytes (k.mu held, let go
// while it waits). The limit it looks at, and with no dump kills at, is
// the one when it started; the charge that retries at the kill sees the
// one at the kill.
func (k *fakeOOMKiller) outOfMemory(n int64) {
	limit := k.limit()
	k.oom()
	if k.lateLooks > 0 {
		k.lateLooks--
		limit = k.offLate()
	}
	if k.atLook = append(k.atLook, limit); limit == "max" {
		return
	}
	if k.dump {
		limit = k.offLate()
	}
	a := k.victims[0]
	k.victims, k.killed, k.over = k.victims[1:], true, n
	k.kill(a, limit)
	gone := []*App{a}
	if k.window && limit != "max" {
		var b *App
		if len(k.victims) > 0 {
			b, k.victims = k.victims[0], k.victims[1:]
		}
		k.oom()
		if k.kill(b, limit); b != nil {
			gone = append(gone, b)
		}
	}
	k.c.Post(k.takeIn(gone...))
}

// oomWaitsFor is the most the fake OOM killer waits for mem-fill to take
// the limit off, or for the loop to run its kill: it waits for what
// mem-fill does, never a set time, as mem-fill's look may come any time
// after the OOM on a busy machine (past 200 ms under -race on GitHub's
// runners); only a mem-fill that leaves the limit on waits this out.
const oomWaitsFor = raceScale * 30 * time.Second

// off waits until mem-fill has taken the limit off, oomWaitsFor at most,
// and returns the limit then.
func (k *fakeOOMKiller) off() string {
	for end := time.Now().Add(oomWaitsFor); ; time.Sleep(time.Millisecond) {
		if limit := k.limit(); limit == "max" || time.Now().After(end) {
			return limit
		}
	}
}

// offLate is off with k.mu let go meanwhile.
func (k *fakeOOMKiller) offLate() string {
	k.mu.Unlock()
	defer k.mu.Lock()
	return k.off()
}

// oom counts an OOM's start (k.mu held).
func (k *fakeOOMKiller) oom() {
	k.ooms++
	setKey(filepath.Join(k.base, "memory.events"), "oom", k.ooms)
}

// kill ends a, or with nil one of the Shell's own group (k.mu held).
func (k *fakeOOMKiller) kill(a *App, limit string) {
	k.kills++
	setKey(filepath.Join(k.base, "memory.events"), "oom_kill", k.kills)
	if a == nil || k.shellToo {
		k.shellKills++
		setKey(filepath.Join(k.base, "shell", "memory.events"), "oom_kill", k.shellKills)
	}
	if a != nil {
		k.atKill = append(k.atKill, limit)
		events := filepath.Join(k.c.cg.dir(a.M.ID), "memory.events")
		setKey(events, "oom_kill", cgKey(cgRead(events), "oom_kill")+1)
	}
}

// busy keeps the loop until the limit is off.
func (k *fakeOOMKiller) busy() { k.atBusy = append(k.atBusy, k.off()) }

// takeIn has the Shell take the apps' deaths in, on the loop: posted at
// the kill, it posts itself again until the limit is off, never through a
// timer, so it is in the loop's queue before mem-fill waits for it
// (memTakenInFor, which a test shortens).
func (k *fakeOOMKiller) takeIn(apps ...*App) func() {
	give := time.Now().Add(oomWaitsFor)
	var f func()
	f = func() {
		limit := k.limit()
		if limit != "max" && time.Now().Before(give) {
			k.c.Post(f)
			return
		}
		for _, a := range apps {
			k.atTakeIn = append(k.atTakeIn, limit)
			a.running = false
			if !k.notSystem {
				k.c.lowMem.kernelKills++
			}
		}
		k.mu.Lock()
		k.since, k.over, k.killed, k.overKilled = 0, 0, false, false
		k.mu.Unlock()
	}
	return f
}

// At its limit the group has the kernel kill again on any allocation in it,
// the renderer's too: mem-fill stops at the kernel's OOM and takes the
// limit off until the Shell has taken the death in. Before, it filled on
// until the Shell saw the app gone and left the limit on until it
// returned: on QEMU (chain r112) the kernel then ended a second process of
// the Shell's group, phone-mediad on one image and phone-storesrv on the
// other.
func TestMemFillLiftsTheLimitAtTheKill(t *testing.T) {
	c, base := memFillCore(t)
	k := &fakeOOMKiller{c: c, base: base, victims: []*App{c.appByID("com.test.frozen")}}
	k.start()
	var out strings.Builder
	if err := (&Runner{C: c, Out: &out}).memFill("com.test.frozen 64"); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if want := []string{"34603008"}; !slices.Equal(k.atKill, want) {
		t.Errorf("memory.max at the kill %q, want %q", k.atKill, want)
	}
	if want := []string{"max"}; !slices.Equal(k.atTakeIn, want) {
		t.Errorf("memory.max while the Shell took the death in %q, want %q", k.atTakeIn, want)
	}
	if !strings.Contains(out.String(), "com.test.frozen after 1 MB") {
		t.Errorf("filled on after the kill:\n%s", out.String())
	}
	if got := cgRead(filepath.Join(base, "memory.max")); got != "max" {
		t.Errorf("memory.max afterwards %q, want max", got)
	}
}

// The kernel kills inside a write, which goes on charging the group after
// the kill, and the app frees only its own few MB: mem-fill writes a page
// at a time. It wrote a megabyte at a time, and on QEMU (night pass 446,
// four emulators on a busy host) the rest of the write and the group's
// next allocations had the kernel end phone-pushgw of the Shell's group 5
// ms after the clock.
func TestMemFillStopsAtThePageOfTheKill(t *testing.T) {
	c, base := memFillCore(t)
	k := &fakeOOMKiller{c: c, base: base, victims: []*App{c.appByID("com.test.frozen"), c.appByID("com.test.bg")}, freed: 64 << 10}
	k.start()
	var out strings.Builder
	if err := (&Runner{C: c, Out: &out}).memFill("com.test.frozen com.test.bg 64"); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "the Shell's own group oom_kill +0") {
		t.Errorf("the kernel ended one of the Shell's group:\n%s", out.String())
	}
}

// Another task's allocation may have the kernel kill while the fill's
// write waits at the limit, and the Shell's loop may be busy then: the
// fill takes the limit off by itself. It wrote and looked between the
// loop's turns, and the limit stayed on until the loop came back.
func TestMemFillLiftsTheLimitWhileTheLoopIsBusy(t *testing.T) {
	c, base := memFillCore(t)
	k := &fakeOOMKiller{c: c, base: base, victims: []*App{c.appByID("com.test.frozen")}, other: true}
	k.start()
	var out strings.Builder
	if err := (&Runner{C: c, Out: &out}).memFill("com.test.frozen 64"); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if want := []string{"max"}; !slices.Equal(k.atBusy, want) {
		t.Errorf("memory.max at the end of the loop's busy time %q, want %q", k.atBusy, want)
	}
}

// The kernel kills after its report, 10-50 ms after the OOM started on
// QEMU, and passes over a victim whose memory is unmapped while the group
// is still charged for that memory: a charge waiting at the limit then has
// it kill the next in line. mem-fill takes the limit off when the OOM
// starts. It took it off at the kill, and on QEMU (chain r130) the fill's
// own write, held at the limit, had the kernel end phone-storesrv of the
// Shell's group 5 ms after the clock (night pass 446: phone-audiod's
// allocation, phone-pushgw).
func TestMemFillLiftsTheLimitWhenTheOOMStarts(t *testing.T) {
	c, base := memFillCore(t)
	k := &fakeOOMKiller{c: c, base: base, victims: []*App{c.appByID("com.test.frozen")}, dump: true, window: true}
	k.start()
	var out strings.Builder
	if err := (&Runner{C: c, Out: &out}).memFill("com.test.frozen 64"); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if want := []string{"34603008"}; !slices.Equal(k.atLook, want) {
		t.Errorf("memory.max when the OOM killer looked %q, want %q", k.atLook, want)
	}
	if want := []string{"max"}; !slices.Equal(k.atKill, want) {
		t.Errorf("memory.max at the kill %q, want %q", k.atKill, want)
	}
	if !strings.Contains(out.String(), "ms before the kill") {
		t.Errorf("not when the limit came off:\n%s", out.String())
	}
}

// When the limit came off too late, the kernel may end the next app named
// too: mem-fill does not fill again for an app already gone, which would
// have the kernel end the next in line, one of the Shell's group after the
// last app.
func TestMemFillSkipsAnAppTheKernelEndedAlready(t *testing.T) {
	c, base := memFillCore(t)
	k := &fakeOOMKiller{c: c, base: base, victims: []*App{c.appByID("com.test.frozen"), c.appByID("com.test.bg")}, window: true}
	k.start()
	var out strings.Builder
	if err := (&Runner{C: c, Out: &out}).memFill("com.test.frozen com.test.bg 64"); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if want := []string{"34603008", "34603008"}; !slices.Equal(k.atKill, want) {
		t.Errorf("memory.max at the kills %q, want %q", k.atKill, want)
	}
	for _, want := range []string{"com.test.frozen after 1 MB (memory.events max +0 oom +2 oom_kill +2)", "com.test.bg with com.test.frozen, before a fill of its own",
		"the Shell's own group oom_kill +0"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q:\n%s", want, out.String())
		}
	}
}

// The kernel's OOM killer must take the apps named in their order, and
// nothing else: no app out of turn, none of the Shell's own group.
func TestMemFillTakesTheAppsInTheirOrder(t *testing.T) {
	for _, tc := range []struct {
		name, arg string
		victims   []string
		shellToo  bool
		want      string // in the error; "" none
	}{
		{"in order", "com.test.frozen com.test.bg 64", []string{"com.test.frozen", "com.test.bg"}, false, ""},
		{"out of order", "com.test.frozen com.test.bg 64", []string{"com.test.bg", "com.test.frozen"}, false, "com.test.bg ended before com.test.frozen"},
		{"the foreground", "com.test.frozen com.test.bg 64", []string{"com.test.frozen", "com.test.fg"}, false, "com.test.fg ended before com.test.bg"},
		{"the Shell's group", "com.test.frozen 64", []string{"com.test.frozen"}, true, "of the Shell's own group"},
		{"nothing", "com.test.frozen 4", nil, false, "ended nothing after 4 MB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, base := memFillCore(t)
			k := &fakeOOMKiller{c: c, base: base, shellToo: tc.shellToo}
			for _, id := range tc.victims {
				k.victims = append(k.victims, c.appByID(id))
			}
			k.start()
			var out strings.Builder
			err := (&Runner{C: c, Out: &out}).memFill(tc.arg)
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("%v\n%s", err, out.String())
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("error %v, want %q\n%s", err, tc.want, out.String())
			}
			if tc.want == "" {
				for _, id := range tc.victims {
					if !strings.Contains(out.String(), id+" after 1 MB (memory.events max +0 oom +1 oom_kill +1)") {
						t.Errorf("no line for %s:\n%s", id, out.String())
					}
				}
				if !slices.Equal(k.atTakeIn, []string{"max", "max"}) {
					t.Errorf("memory.max while the Shell took the deaths in %q", k.atTakeIn)
				}
			}
			if got := cgRead(filepath.Join(base, "memory.max")); got != "max" {
				t.Errorf("memory.max afterwards %q, want max", got)
			}
		})
	}
}

// With zram the kernel moved the fill's pages of zeros there instead of
// killing or making anyone wait (chain r142, qemu-t9: mem-fill wrote 512
// MB past memory.max and the kernel ended nothing; mem-press wrote 512 MB
// past memory.high at 0.2% pressure). Both take the group's swap away
// while they run and give it back.
func TestMemFillAndPressTakeTheSwap(t *testing.T) {
	for _, cmd := range []string{"mem-fill", "mem-press"} {
		t.Run(cmd, func(t *testing.T) {
			shorten(t, &memPressFor, cleanupEndsIn)
			c, base := memFillCore(t)
			swap := filepath.Join(base, "memory.swap.max")
			if err := os.WriteFile(swap, []byte("max\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			seen := map[string]bool{}
			note := func() {
				mu.Lock()
				seen[cgRead(swap)] = true
				mu.Unlock()
			}
			var out strings.Builder
			r := &Runner{C: c, Out: &out}
			var err error
			if cmd == "mem-fill" {
				(&fakeOOMKiller{c: c, base: base, victims: []*App{c.appByID("com.test.frozen")}}).start()
				write := memFillWrite
				memFillWrite = func(fd int, p []byte) (int, error) {
					note()
					return write(fd, p)
				}
				err = r.memFill("com.test.frozen 64")
			} else {
				replaceMemPressWrite(t, func(_ int, p []byte) (int, error) {
					note()
					return len(p), nil
				})
				(&fakeCleanup{c: c, base: base, order: []*App{c.appByID("com.test.frozen")}}).start()
				err = r.memPress("com.test.frozen 8")
			}
			if err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			mu.Lock()
			defer mu.Unlock()
			if len(seen) != 1 || !seen["0"] {
				t.Errorf("memory.swap.max while it wrote: %v, want only 0", seen)
			}
			if got := cgRead(swap); got != "max" {
				t.Errorf("memory.swap.max afterwards %q, want max", got)
			}
			if !strings.Contains(out.String(), "no swap (memory.swap.max max before)") {
				t.Errorf("the report does not say the swap was taken:\n%s", out.String())
			}
		})
	}
}
