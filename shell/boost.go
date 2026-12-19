package shell

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// CPU boosts (37-motion.md §5 item 13, 28-battery.md §3): a key, a touch
// or an animation of the renderer raises the floor schedutil runs the
// Shell's group (the renderer is in it) and the app in front at, their
// cpu.uclamp.min, for boostHold after the last key or touch and while the
// renderer says it animates; idle, with the screen off, or with the phone
// warm (thermal.go), the floor is 0 again. A background app that runs
// (music, a push woken app) is capped at the little cores' capacity
// (cpu.uclamp.max), so the scheduler keeps it on them; nothing else is
// touched and goes where the scheduler puts it.
// An app the user opens with no process running (a cold start) has the
// same floor, with the Shell's group, from before its process is made
// until its first page, coldBoostMax at most. Without the groups' clamps (off) the windows are
// still kept and counted with the CPU time in them, which is what a
// measurement compares.

const (
	boostHold = 200 * time.Millisecond
	// boostMin is in percent of the biggest core's capacity: above the
	// 6T's little cores (37.6%), so a boosted task runs on a big core at
	// about 1.4 GHz from its first instruction instead of starting low on a
	// little one while schedutil catches up.
	boostMin = 40.0
	// coldBoostMax: a start whose first page takes longer waits for
	// something other than the CPU (the disk, a service, the network), where
	// a floor costs power and buys nothing. Far above a start that only
	// computes: about 90 ms on the 6T, 400 ms at most on two host cores.
	coldBoostMax = 1500 * time.Millisecond
)

type boostShell struct {
	off  string // why no group is written
	root string // where cgroup2 is mounted
	// shell: the Shell's own group, "" when off; min is cpu.uclamp.min
	// while boosted, little the background apps' cpu.uclamp.max ("" on one
	// kind of core).
	shell, min, little string
	hold               time.Duration // 0 before setupBoost: no boost
	until              time.Time     // the last key's or touch's window ends
	motion             bool          // the renderer animates
	due                bool          // a check is queued for until
	on                 map[string]bool
	err                string // the last failure logged
	// cold: the app whose cold start has the floor until its first page
	// (boostCold), nil without one; coldStarting while Launch has not put
	// it in front yet; coldGen tells its cap from a later start's. colds
	// counts the cold boosts by how they ended, coldTotal is their time.
	// coldMax 0: no cold start boost.
	cold         *App
	coldStarting bool
	coldMax      time.Duration
	coldGen      int
	coldSince    time.Time
	colds        map[string]int
	coldTotal    time.Duration
	// since: when the boost began, zero without one; count and total are
	// the boosts so far and their time. cpu is the Shell's group's CPU time
	// when last read, cpuAll and cpuIn what it used since the start and
	// within boosts.
	since         time.Time
	count         int
	total         time.Duration
	cpu           time.Duration
	cpuAll, cpuIn time.Duration
}

// setupBoost runs after the groups are set up (setupKernel).
func (c *Core) setupBoost() {
	b := &c.boost
	b.min, b.hold, b.on, b.coldMax = strconv.FormatFloat(boostMin, 'f', -1, 64), boostHold, map[string]bool{}, coldBoostMax
	min, hold, cold, err := boostTuning(os.Getenv("PHONE_BOOST_MIN"), os.Getenv("PHONE_BOOST_HOLD_MS"), os.Getenv("PHONE_BOOST_COLD_MS"))
	switch {
	case err != nil:
		b.off = err.Error()
	case min == 0:
		b.off, b.hold = "PHONE_BOOST_MIN=0", hold
	case c.cg == nil:
		b.off, b.hold = "no cgroups: "+c.cgOff, hold
	default:
		rel, _ := strings.CutPrefix(cgRead("/proc/self/cgroup"), "0::")
		b.setup("/sys/fs/cgroup", rel, "/sys/devices/system/cpu", min, hold)
	}
	if err == nil {
		b.coldMax = cold
	}
	b.cpu = c.uiCPU()
	if b.off != "" {
		c.log.Printf("boost: off (%s); the windows are counted (the dump's boost)", b.off)
		return
	}
	caps := "every core alike"
	if b.little != "" {
		caps = "background apps at most " + b.little + "% (the little cores)"
	}
	coldText := fmt.Sprintf(" and from an app's cold start to its first page (%s at most)", b.coldMax)
	if b.coldMax == 0 {
		coldText = ", not in a cold start (PHONE_BOOST_COLD_MS=0)"
	}
	c.log.Printf("boost: cpu.uclamp.min %s%% for %s after a key or touch, while the renderer animates%s (the Shell's group %s and the app in front); %s",
		b.min, b.hold, coldText, strings.TrimPrefix(b.shell, b.root+"/"), caps)
}

// boostTuning reads the floor, the window and the cold start's cap the
// environment may set for a measurement (45-6t-checklist.md §14.47, §14.56).
func boostTuning(min, holdMS, coldMS string) (float64, time.Duration, time.Duration, error) {
	m, hold, cold := boostMin, boostHold, coldBoostMax
	if min != "" {
		v, err := strconv.ParseFloat(min, 64)
		if err != nil || v < 0 || v > 100 {
			return 0, 0, 0, fmt.Errorf("PHONE_BOOST_MIN=%s: not a percent", min)
		}
		m = v
	}
	if holdMS != "" {
		v, err := strconv.Atoi(holdMS)
		if err != nil || v <= 0 {
			return 0, 0, 0, fmt.Errorf("PHONE_BOOST_HOLD_MS=%s: not a number of milliseconds", holdMS)
		}
		hold = time.Duration(v) * time.Millisecond
	}
	if coldMS != "" {
		v, err := strconv.Atoi(coldMS)
		if err != nil || v < 0 {
			return 0, 0, 0, fmt.Errorf("PHONE_BOOST_COLD_MS=%s: not a number of milliseconds", coldMS)
		}
		cold = time.Duration(v) * time.Millisecond
	}
	return m, hold, cold, nil
}

// setup finds the Shell's group rel under root and the little cores'
// share under cpus (sysfs's cpu directory).
func (b *boostShell) setup(root, rel, cpus string, min float64, hold time.Duration) {
	b.root, b.hold, b.coldMax = root, hold, coldBoostMax
	b.min = strconv.FormatFloat(min, 'f', -1, 64)
	b.on = map[string]bool{}
	if !cgHas(filepath.Join(root, rel), "cpu.uclamp.min") {
		b.off = "no cpu.uclamp.min in " + rel + ": a kernel without CONFIG_UCLAMP_TASK_GROUP, or no cpu controller for the group"
		return
	}
	b.shell, b.little = filepath.Join(root, rel), littleShare(cpus)
}

// littleShare is the smallest core's capacity in percent of the biggest's
// (sharePercent); "" when every core is alike (or the kernel does not say).
func littleShare(cpus string) string {
	caps, _ := filepath.Glob(filepath.Join(cpus, "cpu[0-9]*", "cpu_capacity"))
	lo, hi := 0, 0
	for _, f := range caps {
		n, err := strconv.Atoi(cgRead(f))
		if err != nil || n <= 0 {
			continue
		}
		if lo == 0 || n < lo {
			lo = n
		}
		hi = max(hi, n)
	}
	if lo == hi {
		return ""
	}
	return sharePercent(lo, hi)
}

// sharePercent is lo in percent of hi, rounded down to the hundredth the
// kernel reads, so that its rounding never puts the cap above lo.
func sharePercent(lo, hi int) string {
	return strconv.FormatFloat(math.Floor(float64(lo)*10000/float64(hi))/100, 'f', 2, 64)
}

// boostInput: a key or a touch went down.
func (c *Core) boostInput() {
	b := &c.boost
	if b.hold == 0 {
		return
	}
	b.until = time.Now().Add(b.hold)
	if b.since.IsZero() {
		c.boostSync()
	}
	c.boostLater()
}

// boostMotion: the renderer began or ended an animation.
func (c *Core) boostMotion(on bool) {
	b := &c.boost
	if on != b.motion {
		b.motion = on
		c.boostSync()
	}
}

func (c *Core) boostLater() {
	b := &c.boost
	if b.due {
		return
	}
	b.due = true
	time.AfterFunc(time.Until(b.until), func() {
		c.Post(func() {
			b.due = false
			if time.Now().Before(b.until) {
				c.boostLater()
				return
			}
			c.boostSync()
		})
	})
}

// boostFront: the app in front changed from was; was goes to the little
// cores, the new one may use any, and the boost follows it.
func (c *Core) boostFront(was *App) {
	b := &c.boost
	if b.shell != "" && b.little != "" && c.cg != nil {
		if was != nil {
			c.boostWrite(c.cg.dir(was.M.ID), "cpu.uclamp.max", b.little)
		}
		if c.fg != nil {
			c.boostWrite(c.cg.dir(c.fg.M.ID), "cpu.uclamp.max", "max")
		}
	}
	c.boostSync()
}

// boostCold: Launch is about to start a, opened in front with no process
// running. The Shell's group has the floor from here, a's group from
// before a's first instruction (boostBorn). Starts the system makes on
// its own (a push, a job, the health check) do not come here, and an app
// that keeps crashing gets no boost. Launch calls started once a is in
// front, or once its start failed.
func (c *Core) boostCold(a *App) (started func()) {
	b := &c.boost
	if b.hold == 0 || b.coldMax == 0 || c.screen.off || c.crashLooping(a) {
		return func() {}
	}
	b.coldOver("left")
	b.cold, b.coldSince, b.coldStarting = a, time.Now(), true
	b.coldGen++
	gen := b.coldGen
	time.AfterFunc(b.coldMax, func() {
		c.Post(func() {
			if b.coldGen == gen && b.cold != nil {
				b.coldOver("cap")
				c.boostSync()
			}
		})
	})
	c.boostSync()
	return func() {
		if b.cold == a {
			b.coldStarting = false
			if !a.running {
				b.coldOver("ended")
			}
		}
		c.boostSync()
	}
}

// boostBorn: spawn has made a's group and a's process has not run yet
// (before it is born in the group, or before the launcher held for the
// move is let go). A cold start's floor is in the group by then.
func (c *Core) boostBorn(a *App) {
	b := &c.boost
	if a != b.cold || b.since.IsZero() || b.shell == "" || c.cg == nil {
		return
	}
	dir := c.cg.dir(a.M.ID)
	c.boostAllow(dir)
	c.boostWrite(dir, "cpu.uclamp.min", b.min)
	b.on[dir] = true
}

// boostPage: a's page stack changed. A cold start's first page ends its
// boost; the page then has boostHold, as after a key, to reach the panel.
func (c *Core) boostPage(a *App) {
	if b := &c.boost; a == b.cold && len(a.stack) > 0 && !a.stale {
		b.coldOver("page")
		c.boostInput()
	}
}

// coldOver ends the cold start's boost; why is how, for the dump.
func (b *boostShell) coldOver(why string) {
	if b.cold == nil {
		return
	}
	if b.colds == nil {
		b.colds = map[string]int{}
	}
	b.colds[why]++
	b.coldTotal += time.Since(b.coldSince)
	b.cold, b.coldStarting = nil, false
}

// boostSync gives the groups that should have the floor now, and only
// them, the floor.
func (c *Core) boostSync() {
	b := &c.boost
	if b.hold == 0 {
		return
	}
	if a := b.cold; a != nil {
		switch {
		case c.screen.off:
			b.coldOver("off")
		case b.coldStarting:
		case c.fg != a:
			b.coldOver("left")
		case !a.running:
			b.coldOver("ended")
		}
	}
	now := time.Now()
	want := !c.screen.off && !c.thermalWarm() && (b.motion || now.Before(b.until) || b.cold != nil)
	switch {
	case want && b.since.IsZero():
		c.boostCount(false)
		b.since = now
		b.count++
	case !want && !b.since.IsZero():
		c.boostCount(true)
		b.total += now.Sub(b.since)
		b.since = time.Time{}
	}
	if b.shell == "" {
		return
	}
	front := ""
	if want && c.cg != nil {
		switch a := b.cold; {
		case a != nil:
			// The app in front may still be the one it leaves; a group
			// made for the start has had the floor since boostBorn.
			if a.running {
				front = c.cg.dir(a.M.ID)
			}
		case c.fg != nil:
			front = c.cg.dir(c.fg.M.ID)
		}
	}
	for dir := range b.on {
		if !want || (dir != b.shell && dir != front) {
			c.boostWrite(dir, "cpu.uclamp.min", "0")
			delete(b.on, dir)
		}
	}
	if want {
		for _, dir := range []string{b.shell, front} {
			if dir != "" && !b.on[dir] {
				c.boostAllow(dir)
				c.boostWrite(dir, "cpu.uclamp.min", b.min)
				b.on[dir] = true
			}
		}
	}
}

// boostCount adds the Shell's group's CPU time since the last read, to
// the boost's when it ran within one.
func (c *Core) boostCount(within bool) {
	b := &c.boost
	now := c.uiCPU()
	// A renderer started again counts from 0.
	if d := now - b.cpu; d > 0 {
		b.cpuAll += d
		if within {
			b.cpuIn += d
		}
	}
	b.cpu = now
}

// uiCPU is the CPU time the Shell's group used: its cpu.stat (the Shell,
// the renderer and their helpers), or without the group the Shell's and
// the renderer's threads'. It is read on a key's way to the screen: the
// Shell's own dozens of threads are one getrusage, not a file each.
func (c *Core) uiCPU() time.Duration {
	b := &c.boost
	if b.shell != "" {
		if us := cgKey(cgRead(filepath.Join(b.shell, "cpu.stat")), "usage_usec"); us > 0 {
			return time.Duration(us) * time.Microsecond
		}
	}
	var t time.Duration
	var ru syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &ru) == nil {
		t = time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
	}
	if c.gui != nil && c.gui.cmd != nil && c.gui.cmd.Process != nil {
		t += threadsCPU("/proc", c.gui.Pid())
	}
	return t
}

// threadsCPU is the time pid's threads ran, from their schedstat under proc.
func threadsCPU(proc string, pid int) time.Duration {
	files, _ := filepath.Glob(filepath.Join(proc, strconv.Itoa(pid), "task", "*", "schedstat"))
	var t time.Duration
	for _, f := range files {
		if ns, err := strconv.ParseInt(strings.Fields(cgRead(f) + " x")[0], 10, 64); err == nil {
			t += time.Duration(ns)
		}
	}
	return t
}

// boostAllow lifts the floor of dir's parents to the boost's: a group's
// floor is at most its parent's, and a new group's is 0 (the slices
// systemd makes, and makes again once they were empty). It only allows
// it: a group with no floor of its own still has none.
func (c *Core) boostAllow(dir string) {
	b := &c.boost
	for p := filepath.Dir(dir); strings.HasPrefix(p, b.root+"/"); p = filepath.Dir(p) {
		if uclampAt(cgRead(filepath.Join(p, "cpu.uclamp.min"))) < uclampAt(b.min) {
			c.boostWrite(p, "cpu.uclamp.min", b.min)
		}
	}
}

// uclampAt is a uclamp file's value in percent ("max" is 100).
func uclampAt(v string) float64 {
	if v == "max" {
		return 100
	}
	f, _ := strconv.ParseFloat(v, 64)
	return f
}

// boostWrite logs a failure once until another comes. A group that is gone
// (its app ended within a boost) needs no floor.
func (c *Core) boostWrite(dir, file, v string) {
	b := &c.boost
	if err := cgWrite(filepath.Join(dir, file), v); err != nil && !errors.Is(err, fs.ErrNotExist) {
		if msg := fmt.Sprintf("%s %s: %v", strings.TrimPrefix(dir, b.root+"/"), file, err); msg != b.err {
			b.err = msg
			c.log.Printf("boost: %s", msg)
		}
	}
}

// boostReport is the dump's "boost": the boosts so far, their time, and
// the CPU time the Shell's group used since the start and within them.
func (c *Core) boostReport() map[string]any {
	b := &c.boost
	c.boostCount(!b.since.IsZero())
	total := b.total
	if !b.since.IsZero() {
		total += time.Since(b.since)
	}
	cold := b.coldTotal
	if b.cold != nil {
		cold += time.Since(b.coldSince)
	}
	r := map[string]any{"min": b.min, "hold_ms": b.hold.Milliseconds(), "little": b.little, "on": !b.since.IsZero(),
		"boosts": b.count, "boosted_ms": total.Milliseconds(), "cpu_ms": b.cpuAll.Milliseconds(), "cpu_boosted_ms": b.cpuIn.Milliseconds(),
		"cold_max_ms": b.coldMax.Milliseconds(), "cold_on": b.cold != nil, "cold_ended": maps.Clone(b.colds), "cold_ms": cold.Milliseconds()}
	if b.off != "" {
		r["off"] = b.off
	}
	return r
}
