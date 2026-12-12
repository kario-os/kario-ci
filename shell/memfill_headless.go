package shell

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

// mem-fill and mem-press put the Shell's delegated group under real memory
// pressure (selftest: QEMU, as root). The Shell fills shared memory a
// megabyte at a time, a memfd: charged to its group and never reclaimed
// without swap. The group gets a limit memFillOver above what it uses.
//
// mem-fill <app-id>... <max-MB>: memory.max, the low-memory cleanup held
// back. The kernel's OOM killer must end the apps named, in that order, and
// nothing else. Filling stops as soon as the group's memory.events counts a
// kill, and the limit is off until the Shell has taken that death in: at
// the limit any allocation in the group, the renderer's too, has the kernel
// kill again. For the next app it goes back on above what the group uses
// then.
//
// mem-press <app-id>... <max-MB>: memory.high. Above it the kernel reclaims
// and makes whoever allocates wait (memory.events high), the group's memory
// pressure rises, and the Shell's low-memory cleanup must end the apps
// named, in that order, while the kernel's OOM killer ends nothing.
//
// The memory and the limit go again whatever happens. Both then wait, the
// cleanup held back, until the group stalls on memory under tightMemPSI of
// a second, and the cleanup judges the stall from then on: the fill's is
// the test's, not the apps'.

// memFillOver is how far above what the Shell's delegated group uses the
// limit goes.
const memFillOver = 32 << 20

// memPressFor is how long mem-press waits for the cleanup to end the apps
// named, memTakenInFor how long mem-fill waits for the Shell to take a kill
// in, memSettleFor how long both wait for the stall to stop (scaled), each
// time judged over memSettleIn (tests shorten them).
var memPressFor, memTakenInFor, memSettleFor, memSettleIn = 30 * time.Second, 5 * time.Second, 30 * time.Second, lowMemEvery

// memFillRun is one mem-fill or mem-press.
type memFillRun struct {
	r *Runner
	// base: the delegated group; limit: its memory.max or memory.high, old
	// what that said before.
	base, limit, old string
	used             int64
	fd               int
	ids              []string
	start            time.Time
	// apps: those running when it began, not ending; gone: those of them
	// that ended since, in that order.
	apps map[*App]bool
	gone []string
	// What the kernel had counted when it began: the group's memory.events,
	// the Shell's own group's oom_kill, /proc/vmstat's oom_kill and the
	// group's memory stall (some total, µs).
	events              string
	shellKills, vmKills int64
	stall               int64
	// lastKill: the cleanup's, put back at the end.
	lastKill time.Time
}

func (r *Runner) memFillArgs(cmd, arg string) ([]string, int, error) {
	f := strings.Fields(arg)
	maxMB := 0
	if len(f) >= 2 {
		maxMB, _ = strconv.Atoi(f[len(f)-1])
	}
	if maxMB <= 0 {
		return nil, 0, fmt.Errorf("usage: %s <app-id>... <max-MB>", cmd)
	}
	ids := f[:len(f)-1]
	for _, id := range ids {
		if a := r.C.appByID(id); a == nil || !a.running {
			return nil, 0, fmt.Errorf("%s is not running", id)
		}
	}
	return ids, maxMB, nil
}

func (r *Runner) beginMemFill(limit string, ids []string) (*memFillRun, error) {
	g := r.C.cg
	if g == nil || g.base == "" || !g.feat.Memory || limit == "memory.high" && !g.feat.MemoryHigh {
		return nil, errors.New("no delegated group with " + limit)
	}
	m := &memFillRun{r: r, base: g.base, limit: filepath.Join(g.base, limit), fd: -1, ids: ids, apps: map[*App]bool{},
		lastKill: r.C.lowMem.killed}
	for _, a := range r.C.apps {
		if a.running && !a.ending && !a.killed {
			m.apps[a] = true
		}
	}
	m.events, m.shellKills, m.vmKills, m.stall = m.memEvents(), m.shellOOMKills(), systemOOMKills(), m.someTotal()
	fd, err := unix.MemfdCreate("kario-mem-fill", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, err
	}
	m.fd = fd
	old := cgRead(m.limit)
	if m.used, err = m.limitOn(); err != nil {
		m.free()
		return nil, err
	}
	m.old, m.start = old, time.Now()
	return m, nil
}

// limitOn puts the limit memFillOver above what the group uses now, and
// returns that.
func (m *memFillRun) limitOn() (int64, error) {
	used, err := strconv.ParseInt(cgRead(filepath.Join(m.base, "memory.current")), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("memory.current: %w", err)
	}
	return used, cgWrite(m.limit, strconv.FormatInt(used+memFillOver, 10))
}

func (m *memFillRun) limitOff() {
	if m.old != "" {
		_ = cgWrite(m.limit, m.old)
	}
}

// free gives the memory and the limit back (again: nothing).
func (m *memFillRun) free() {
	if m.fd >= 0 {
		unix.Close(m.fd)
		m.fd = -1
	}
	m.limitOff()
}

func (m *memFillRun) memEvents() string { return cgRead(filepath.Join(m.base, "memory.events")) }

// moved is how far a memory.events counter went up since it began.
func (m *memFillRun) moved(key string) int64 { return cgKey(m.memEvents(), key) - cgKey(m.events, key) }

func (m *memFillRun) shellOOMKills() int64 {
	return cgKey(cgRead(filepath.Join(m.base, "shell", "memory.events")), "oom_kill")
}

func (m *memFillRun) someTotal() int64 {
	t, _ := psiTotal(cgRead(filepath.Join(m.base, "memory.pressure")), "some")
	return t
}

func (m *memFillRun) avg10() float64 {
	return parsePSI(cgRead(filepath.Join(m.base, "memory.pressure")))
}

// look notes the apps that ended since it last looked.
func (m *memFillRun) look() {
	for _, a := range m.r.C.apps {
		if m.apps[a] && !a.running {
			delete(m.apps, a)
			m.gone = append(m.gone, a.M.ID)
		}
	}
}

// outOfTurn: an app ended that is not named, or before one named first.
func (m *memFillRun) outOfTurn() error {
	for i, id := range m.gone {
		order := strings.Join(m.gone, ", ")
		if i >= len(m.ids) {
			return fmt.Errorf("%s ended too (in this order: %s)", id, order)
		}
		if id != m.ids[i] {
			return fmt.Errorf("%s ended before %s (in this order: %s)", id, m.ids[i], order)
		}
	}
	return nil
}

// hold keeps the low-memory cleanup back for lowMemSettled, as after a kill
// of its own.
func (m *memFillRun) hold() { m.r.C.lowMem.killed = time.Now() }

// settle waits, the cleanup held back, until the group stalled on memory
// under tightMemPSI of the last memSettleIn; then the cleanup is as it
// was, the trigger's events and the stall during the fill forgotten. It
// returns how long that took and avg10 then, which lags behind.
func (m *memFillRun) settle() (time.Duration, float64, error) {
	start := time.Now()
	end := start.Add(m.r.scaled(memSettleFor))
	from := memSample{start, m.someTotal()}
	defer func() {
		c := m.r.C
		c.lowMem.killed, c.lowMem.pressed, c.lowMem.sample = m.lastKill, false, memSample{time.Now(), m.someTotal()}
	}()
	for {
		m.hold()
		if now := time.Now(); now.Sub(from.at) >= memSettleIn {
			s := memSample{now, m.someTotal()}
			p := from.stalledTill(s, memSettleIn)
			if p < tightMemPSI {
				return now.Sub(start), m.avg10(), nil
			}
			if now.After(end) {
				return now.Sub(start), m.avg10(), fmt.Errorf("the group's memory still stalled %.0f%% of the last %.1f s, %.0f s after the memory went", p, now.Sub(from.at).Seconds(), now.Sub(start).Seconds())
			}
			from = s
		}
		m.r.pumpEach(100*time.Millisecond, m.look)
	}
}

func (r *Runner) memFill(arg string) error {
	ids, maxMB, err := r.memFillArgs("mem-fill", arg)
	if err != nil {
		return err
	}
	m, err := r.beginMemFill("memory.max", ids)
	if err != nil {
		return err
	}
	defer m.free()
	kernel0, chunk := r.C.KernelOOMKills(), make([]byte, 1<<20)
	var written, refused int64
	var took []string
	var failed error
	for i, id := range ids {
		if i > 0 {
			if _, failed = m.limitOn(); failed != nil {
				break
			}
		}
		from, before := written, m.memEvents()
		killed := func() bool { return cgKey(m.memEvents(), "oom_kill") > cgKey(before, "oom_kill") }
		for !killed() && written < int64(maxMB)<<20 && refused < int64(maxMB) {
			m.hold()
			if n, err := unix.Write(m.fd, chunk); err != nil {
				refused++
			} else {
				written += int64(n)
			}
			if killed() {
				break
			}
			r.pumpEach(20*time.Millisecond, m.look)
		}
		m.limitOff()
		after := m.memEvents()
		delta := func(key string) int64 { return cgKey(after, key) - cgKey(before, key) }
		if delta("oom_kill") == 0 {
			failed = fmt.Errorf("the kernel's OOM killer ended nothing after %d MB (%d writes refused); %s still runs", written>>20, refused, id)
			break
		}
		took = append(took, fmt.Sprintf("%s after %d MB (memory.events max +%d oom +%d oom_kill +%d)", id, (written-from)>>20, delta("max"), delta("oom"), delta("oom_kill")))
		end := time.Now().Add(r.scaled(memTakenInFor))
		for (len(m.gone) <= i || r.C.KernelOOMKills() <= kernel0+i) && time.Now().Before(end) {
			m.hold()
			r.pumpEach(30*time.Millisecond, m.look)
		}
		if failed = m.outOfTurn(); failed != nil {
			break
		}
		if len(m.gone) <= i {
			failed = fmt.Errorf("the kernel's OOM killer ended %d processes, but no app; %s still runs", delta("oom_kill"), id)
			break
		}
		if r.C.KernelOOMKills() <= kernel0+i {
			failed = fmt.Errorf("%s ended, but not as the kernel's OOM kill for the system's memory", id)
			break
		}
	}
	m.free()
	settled, avg10, unsettled := m.settle()
	if failed == nil {
		failed = m.outOfTurn()
	}
	shell := m.shellOOMKills() - m.shellKills
	fmt.Fprintf(r.Out, "PHONE-MEMFILL: mem-fill: group %s used %d MB, memory.max +%d MB; wrote %d MB (%d refused); %s; the Shell's own group oom_kill +%d; /proc/vmstat oom_kill +%d; memory stall (some) %.1f s; stalled under %.0f%% of a second after %.1f s (memory some avg10 %.1f%% then)\n",
		m.base, m.used>>20, memFillOver>>20, written>>20, refused, strings.Join(took, "; "), shell, systemOOMKills()-m.vmKills,
		float64(m.someTotal()-m.stall)/1e6, tightMemPSI, settled.Seconds(), avg10)
	switch {
	case failed != nil:
		return failed
	case shell != 0:
		return fmt.Errorf("the kernel's OOM killer ended %d processes of the Shell's own group (the Shell, its renderer, the services it started)", shell)
	}
	return unsettled
}

func (r *Runner) memPress(arg string) error {
	ids, maxMB, err := r.memFillArgs("mem-press", arg)
	if err != nil {
		return err
	}
	m, err := r.beginMemFill("memory.high", ids)
	if err != nil {
		return err
	}
	defer m.free()
	cleanup0, kernel0 := r.C.LowMemoryKills(), r.C.KernelOOMKills()
	// The writes go on beside the loop: above memory.high each waits, up to
	// 2 s, and the Shell must act meanwhile.
	var written, refused atomic.Int64
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		chunk := make([]byte, 1<<20)
		for written.Load() < int64(maxMB)<<20 && refused.Load() < int64(maxMB) {
			select {
			case <-stop:
				return
			default:
			}
			if n, err := unix.Write(m.fd, chunk); err != nil {
				refused.Add(1)
			} else {
				written.Add(int64(n))
			}
		}
	}()
	var ended []string
	var failed error
	end := time.Now().Add(r.scaled(memPressFor))
	for len(m.gone) < len(ids) && failed == nil && time.Now().Before(end) {
		n := len(m.gone)
		r.pumpEach(30*time.Millisecond, m.look)
		for _, id := range m.gone[n:] {
			ended = append(ended, fmt.Sprintf("%s after %d MB and %.1f s (memory some avg10 %.1f%%)", id, written.Load()>>20, time.Since(m.start).Seconds(), m.avg10()))
		}
		failed = m.outOfTurn()
	}
	close(stop)
	<-done
	took, pressed := time.Since(m.start), m.avg10()
	m.free()
	settled, avg10, unsettled := m.settle()
	if failed == nil {
		failed = m.outOfTurn()
	}
	kernel, vm, cleanup := m.moved("oom_kill"), systemOOMKills()-m.vmKills, r.C.LowMemoryKills()-cleanup0
	fmt.Fprintf(r.Out, "PHONE-MEMFILL: mem-press: group %s used %d MB, memory.high +%d MB; wrote %d MB (%d refused) in %.1f s; %s; memory.events high +%d max +%d oom +%d oom_kill +%d; /proc/vmstat oom_kill +%d; the low-memory cleanup ended %d; memory stall (some) %.1f s; stalled under %.0f%% of a second after %.1f s (memory some avg10 %.1f%% then)\n",
		m.base, m.used>>20, memFillOver>>20, written.Load()>>20, refused.Load(), took.Seconds(), strings.Join(ended, "; "),
		m.moved("high"), m.moved("max"), m.moved("oom"), kernel, vm, cleanup, float64(m.someTotal()-m.stall)/1e6, tightMemPSI, settled.Seconds(), avg10)
	switch {
	case failed != nil:
		return failed
	case kernel != 0 || vm != 0 || r.C.KernelOOMKills() != kernel0:
		return fmt.Errorf("the kernel's OOM killer ended processes before the low-memory cleanup (memory.events oom_kill +%d, /proc/vmstat oom_kill +%d)", kernel, vm)
	case len(m.gone) < len(ids):
		return fmt.Errorf("%s still runs after %d MB and %.0f s (memory some avg10 %.1f%% then)", ids[len(m.gone)], written.Load()>>20, took.Seconds(), pressed)
	case cleanup < len(ids):
		return fmt.Errorf("the low-memory cleanup ended %d apps, not %d: the others ended some other way", cleanup, len(ids))
	case m.moved("high") == 0:
		return errors.New("memory.events high did not move: the group never went over memory.high")
	}
	return unsettled
}
