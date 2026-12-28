package shell

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

// mem-fill and mem-press put the Shell's delegated group under real memory
// pressure (selftest: QEMU, as root). The Shell fills shared memory, a
// memfd: charged to its group and never reclaimed without swap. The group
// gets a limit memFillOver above what it uses, and no swap while it runs:
// with zram (17-app-sandbox.md §5.1, the 2 GB tier) the kernel would move
// the memfd's pages of zeros there, for next to nothing, instead of
// killing or making anyone wait.
//
// mem-fill <app-id>... <max-MB>: memory.max, the low-memory cleanup held
// back. The kernel's OOM killer must end the apps named, in that order, and
// nothing else. Filling stops as soon as the group's memory.events counts
// an OOM (oom), and the limit comes off then, before the kill: the kernel
// kills after its report (10-50 ms on QEMU), and it passes over a victim
// whose memory is unmapped while the group is still charged for that
// memory, so an allocation waiting at the limit while the victim exits
// (the fill's own page, another thread's, a service's) has it kill the
// next in line, after the last app one of the Shell's group. An OOM that
// finds the limit off lets go: the limit goes back on and the fill goes
// on, memFillTries times at most. The limit stays off until the Shell has
// taken the death in; for the next app it goes back on above what the
// group uses then, unless the kernel ended that app already. It writes a
// page at a time beside the Shell's loop and looks after every page and
// every millisecond, whoever's allocation had the kernel start: the kernel
// kills inside a write, which goes on charging the group after the kill.
// While it fills it allocates nothing and opens nothing: either is charged
// to the group and waits at the limit with the rest.
//
// mem-press <app-id>... <max-MB>: memory.high. Above it the kernel reclaims
// and makes whoever allocates wait (memory.events high), the group's memory
// pressure rises, and the Shell's low-memory cleanup must end the apps
// named, in that order, while the kernel's OOM killer ends nothing. It
// writes memPressChunk at a time until the group is a memPressPast-th of
// the limit over it: the kernel reclaims the group's page cache, the
// programs' own text with it, which they read back at once, and makes the
// writer itself reclaim and wait (the pressure), as it would an app that
// goes on allocating. Writing only under the limit is not enough: the
// pages read back and the tasks' per-CPU charge caches keep the group a few
// MB over it, the writes stop, and as the kernel reclaims only for a task
// that charges, the stall is the others' alone, which can stay under the
// cleanup's mark for running apps till the deadline. What the kernel makes
// every task of the group that charges wait grows with the square of the
// excess: at a sixteenth it is a quarter of a second per 64 pages for the
// Shell's threads, and the writer has waited seconds in all to get there.
// Linux before 5.13 lets a whole write through and makes the writer wait
// only on its way back to user space; once what reclaim cannot free (the
// memfd, anonymous memory) is over memory.high, every task of the group
// reclaims the pages the others read back, and none gets out
// (24-sku-framework.md §8.10.7): there it writes only while the group is
// under the limit. Even so, on 5.10 an app the cleanup ends stays in that
// reclaim, and so do the Shell's threads that would kill it: the limit is
// off from the cleanup's end until the app is gone, and back on above what
// the group uses then.
//
// The memory and the limit go again whatever happens. Both then wait, the
// cleanup held back, until the group stalls on memory under tightMemPSI of
// a second, and the cleanup judges the stall from then on: the fill's is
// the test's, not the apps'.

// memFillOver is how far above what the Shell's delegated group uses the
// limit goes.
const memFillOver = 32 << 20

// memFillTries is how many fills mem-fill makes for one app, each after an
// OOM that let go.
const memFillTries = 3

// memPressChunk is what mem-press writes at a time; memPressWait how often
// it looks again while the group is as far over the limit as it writes,
// a memPressPast-th of the limit.
const (
	memPressChunk = 256 << 10
	memPressWait  = 20 * time.Millisecond
	memPressPast  = 16
)

// memPressWrite and memFillWrite write to the memfd, memPressKernel says
// the kernel's release (tests replace them).
var (
	memPressWrite, memFillWrite = unix.Write, unix.Write
	memPressKernel              = kernelRelease
)

// memPressFor is how long mem-press waits for the cleanup to end the apps
// named, memTakenInFor how long mem-fill waits for the Shell to take a kill
// in, memKillIn how long for the kill once the limit came off at an OOM,
// memSettleFor how long both wait for the stall to stop (scaled), each
// time judged over memSettleIn (tests shorten them).
var memPressFor, memTakenInFor, memKillIn, memSettleFor, memSettleIn = 30 * time.Second, 5 * time.Second, 2 * time.Second, 30 * time.Second, lowMemEvery

// memFillRun is one mem-fill or mem-press.
type memFillRun struct {
	r *Runner
	// base: the delegated group; limit: its memory.max or memory.high, old
	// what that said before, at what it says now.
	base, limit, old string
	used             int64
	at               atomic.Int64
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
	// eventsFd: the group's memory.events, kept open: mem-fill reads it
	// after every page and every millisecond. limitFd: the limit, kept
	// open to take it off at the limit; off: what it said before.
	eventsFd, limitFd int
	off               []byte
	// appKills: oom_kill in each named app's own group when it began.
	appKills map[string]int64
	// swapWas: the group's memory.swap.max before it began, "" when it had
	// none to take; swapOff: it is 0 now.
	swapWas string
	swapOff bool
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
	m := &memFillRun{r: r, base: g.base, limit: filepath.Join(g.base, limit), fd: -1, eventsFd: -1, limitFd: -1, ids: ids, apps: map[*App]bool{},
		appKills: map[string]int64{}, lastKill: r.C.lowMem.killed}
	for _, a := range r.C.apps {
		if a.running && !a.ending && !a.killed {
			m.apps[a] = true
		}
	}
	for _, id := range ids {
		m.appKills[id] = m.appOOMKills(id)
	}
	m.events, m.shellKills, m.vmKills, m.stall = m.memEvents(), m.shellOOMKills(), systemOOMKills(), m.someTotal()
	fd, err := unix.MemfdCreate("kario-mem-fill", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, err
	}
	m.fd = fd
	if m.eventsFd, err = unix.Open(filepath.Join(m.base, "memory.events"), unix.O_RDONLY|unix.O_CLOEXEC, 0); err != nil {
		m.free()
		return nil, err
	}
	if m.limitFd, err = unix.Open(m.limit, unix.O_WRONLY|unix.O_CLOEXEC, 0); err != nil {
		m.free()
		return nil, err
	}
	// The kernel makes a read's buffer at the first read, charged to the group.
	_, _ = unix.Pread(m.eventsFd, make([]byte, 1024), 0)
	if err := m.takeSwap(); err != nil {
		m.free()
		return nil, err
	}
	old := cgRead(m.limit)
	if m.used, err = m.limitOn(); err != nil {
		m.free()
		return nil, err
	}
	m.old, m.off, m.start = old, []byte(old), time.Now()
	return m, nil
}

// limitOn puts the limit memFillOver above what the group uses now, and
// returns that.
func (m *memFillRun) limitOn() (int64, error) {
	used, err := m.current()
	if err != nil {
		return 0, err
	}
	m.at.Store(used + memFillOver)
	return used, m.setLimit([]byte(strconv.FormatInt(used+memFillOver, 10)))
}

// setLimit writes v through the limit's open file. Truncating does nothing
// on cgroupfs; a test's file then holds v alone.
func (m *memFillRun) setLimit(v []byte) error {
	_ = unix.Ftruncate(m.limitFd, 0)
	_, err := unix.Pwrite(m.limitFd, v, 0)
	return err
}

func (m *memFillRun) current() (int64, error) {
	used, err := strconv.ParseInt(cgRead(filepath.Join(m.base, "memory.current")), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("memory.current: %w", err)
	}
	return used, nil
}

// under: the group uses less than its limit now, with past less than a
// memPressPast-th over it.
func (m *memFillRun) under(past bool) bool {
	used, err := m.current()
	at := m.at.Load()
	if past {
		at += at / memPressPast
	}
	return err == nil && used < at
}

func (m *memFillRun) limitOff() {
	if m.old != "" && m.limitFd >= 0 {
		_ = m.setLimit(m.off)
	}
}

// takeSwap sets the group's memory.swap.max to 0 until free. A kernel
// without swap, or without its accounting in the memory controller, has no
// memory.swap.max.
func (m *memFillRun) takeSwap() error {
	p := filepath.Join(m.base, "memory.swap.max")
	was := cgRead(p)
	if was == "" || was == "0" {
		return nil
	}
	if err := cgWrite(p, "0"); err != nil {
		return fmt.Errorf("memory.swap.max: %w", err)
	}
	m.swapWas, m.swapOff = was, true
	return nil
}

// swapNote says in the report whether the group's swap was taken.
func (m *memFillRun) swapNote() string {
	if m.swapWas == "" {
		return ""
	}
	return fmt.Sprintf(", no swap (memory.swap.max %s before)", m.swapWas)
}

// free gives the memory, the limit and the swap back (again: nothing).
func (m *memFillRun) free() {
	if m.fd >= 0 {
		unix.Close(m.fd)
		m.fd = -1
	}
	if m.eventsFd >= 0 {
		unix.Close(m.eventsFd)
		m.eventsFd = -1
	}
	m.limitOff()
	if m.limitFd >= 0 {
		unix.Close(m.limitFd)
		m.limitFd = -1
	}
	if m.swapOff {
		_ = cgWrite(filepath.Join(m.base, "memory.swap.max"), m.swapWas)
		m.swapOff = false
	}
}

func (m *memFillRun) memEvents() string { return cgRead(filepath.Join(m.base, "memory.events")) }

// appOOMKills is oom_kill in the app's own group.
func (m *memFillRun) appOOMKills(id string) int64 {
	return cgKey(cgRead(filepath.Join(m.r.C.cg.dir(id), "memory.events")), "oom_kill")
}

// oomSince reads the group's memory.events into buf: whether an OOM
// started past ooms or a kill came past kills, and the latter.
func (m *memFillRun) oomSince(buf []byte, ooms, kills int64) (started, killed bool) {
	n, err := unix.Pread(m.eventsFd, buf, 0)
	if err != nil || n <= 0 {
		return false, false
	}
	killed = cgCount(buf[:n], "oom_kill") > kills
	return killed || cgCount(buf[:n], "oom") > ooms, killed
}

// cgCount is cgKey on a file read into a buffer, allocating nothing; -1
// without the key.
func cgCount(file []byte, name string) int64 {
	for len(file) > 0 {
		line := file
		if i := bytes.IndexByte(file, '\n'); i >= 0 {
			line, file = file[:i], file[i+1:]
		} else {
			file = nil
		}
		if len(line) <= len(name) || line[len(name)] != ' ' || string(line[:len(name)]) != name {
			continue
		}
		v := int64(0)
		for _, c := range line[len(name)+1:] {
			if c < '0' || c > '9' {
				break
			}
			v = v*10 + int64(c-'0')
		}
		return v
	}
	return -1
}

// memFillEnd is how a fill ended: whether the kernel killed, and when the
// limit came off: after the kill (late), or lead before the kill was seen.
type memFillEnd struct {
	killed, late bool
	lead         time.Duration
}

// fillTillKill writes to the memfd a page at a time until the group's
// memory.events counts an OOM past ooms or a kill past kills, or until it
// wrote maxMB in all or had maxMB writes refused. It takes the limit off
// at the first it sees, after every page and every millisecond, and then
// waits memKillIn (scaled) at most for the kill. A write the kernel holds
// at the limit returns only once the limit is off or the victim's memory
// free: the looks in between sleep in the kernel, not on a Go timer, which
// the runtime may run late while its threads wait at the limit. It runs
// beside the Shell's loop and touches nothing of it.
func (m *memFillRun) fillTillKill(ooms, kills, maxMB int64, written, refused *atomic.Int64) memFillEnd {
	var stop, late atomic.Bool
	var off atomic.Int64
	look := func(buf []byte) {
		if stop.Load() {
			return
		}
		if started, killed := m.oomSince(buf, ooms, kills); started && !stop.Swap(true) {
			m.limitOff()
			off.Store(time.Now().UnixNano())
			late.Store(killed)
		}
	}
	wrote := make(chan struct{})
	go func() {
		defer close(wrote)
		page, buf := make([]byte, os.Getpagesize()), make([]byte, 1024)
		for !stop.Load() && written.Load() < maxMB<<20 && refused.Load() < maxMB {
			if n, err := memFillWrite(m.fd, page); err != nil {
				refused.Add(1)
			} else {
				written.Add(int64(n))
			}
			look(buf)
		}
	}()
	buf, nap := make([]byte, 1024), unix.NsecToTimespec(int64(time.Millisecond))
	for filling := true; filling; {
		select {
		case <-wrote:
			filling = false
		default:
			_ = unix.Nanosleep(&nap, nil)
		}
		look(buf)
	}
	switch {
	case off.Load() == 0:
		return memFillEnd{}
	case late.Load():
		return memFillEnd{killed: true, late: true}
	}
	from := time.Unix(0, off.Load())
	end := from.Add(m.r.scaled(memKillIn))
	for {
		if _, killed := m.oomSince(buf, ooms, kills); killed {
			return memFillEnd{killed: true, lead: time.Since(from)}
		}
		if time.Now().After(end) {
			return memFillEnd{}
		}
		_ = unix.Nanosleep(&nap, nil)
	}
}

// moved is how far a memory.events counter went up since it began.
func (m *memFillRun) moved(key string) int64 { return cgKey(m.memEvents(), key) - cgKey(m.events, key) }

func (m *memFillRun) shellOOMKills() int64 {
	return cgKey(cgRead(filepath.Join(m.base, "shell", "memory.events")), "oom_kill")
}

// memFillPressureOf reads the group's memory.pressure (tests replace it).
var memFillPressureOf = (*memFillRun).pressure

func (m *memFillRun) pressure() string { return cgRead(filepath.Join(m.base, "memory.pressure")) }

func (m *memFillRun) someTotal() int64 {
	t, _ := psiTotal(memFillPressureOf(m), "some")
	return t
}

func (m *memFillRun) avg10() float64 {
	return parsePSI(memFillPressureOf(m))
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
	kernel0 := r.C.KernelOOMKills()
	var written, refused atomic.Int64
	var took []string
	var failed error
	for i, id := range ids {
		before := m.memEvents()
		m.look()
		if i > 0 && (slices.Contains(m.gone, id) || m.appOOMKills(id) > m.appKills[id]) {
			took = append(took, fmt.Sprintf("%s with %s, before a fill of its own", id, ids[i-1]))
		} else {
			var note string
			if note, failed = m.fillFor(id, i > 0, int64(maxMB), &written, &refused); failed != nil {
				break
			}
			took = append(took, note)
		}
		end := time.Now().Add(r.scaled(memTakenInFor))
		for (len(m.gone) <= i || r.C.KernelOOMKills() <= kernel0+i) && time.Now().Before(end) {
			m.hold()
			r.pumpEach(30*time.Millisecond, m.look)
		}
		if failed = m.outOfTurn(); failed != nil {
			break
		}
		if len(m.gone) <= i {
			failed = fmt.Errorf("the kernel's OOM killer ended %d processes, but no app; %s still runs", cgKey(m.memEvents(), "oom_kill")-cgKey(before, "oom_kill"), id)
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
	fmt.Fprintf(r.Out, "PHONE-MEMFILL: mem-fill: group %s used %d MB, memory.max +%d MB%s; wrote %d MB (%d refused); %s; the Shell's own group oom_kill +%d; /proc/vmstat oom_kill +%d; memory stall (some) %.1f s; stalled under %.0f%% of a second after %.1f s (memory some avg10 %.1f%% then)\n",
		m.base, m.used>>20, memFillOver>>20, m.swapNote(), written.Load()>>20, refused.Load(), strings.Join(took, "; "), shell, systemOOMKills()-m.vmKills,
		float64(m.someTotal()-m.stall)/1e6, tightMemPSI, settled.Seconds(), avg10)
	switch {
	case failed != nil:
		return failed
	case shell != 0:
		return fmt.Errorf("the kernel's OOM killer ended %d processes of the Shell's own group (the Shell, its renderer, the services it started)", shell)
	}
	return unsettled
}

// fillFor fills, the limit put back on first with again, until the
// kernel's OOM killer kills, and says how that went for id; the limit is
// off when it returns. After an OOM that let go it fills again.
func (m *memFillRun) fillFor(id string, again bool, maxMB int64, written, refused *atomic.Int64) (string, error) {
	before, from := m.memEvents(), written.Load()
	ooms, kills := cgKey(before, "oom"), cgKey(before, "oom_kill")
	for tries := 1; ; tries++ {
		if again {
			if _, err := m.limitOn(); err != nil {
				return "", err
			}
		}
		again = true
		done := make(chan memFillEnd, 1)
		go func() { done <- m.fillTillKill(ooms, kills, maxMB, written, refused) }()
		var e memFillEnd
		for filling := true; filling; {
			m.hold()
			m.r.pumpEach(20*time.Millisecond, m.look)
			select {
			case e = <-done:
				filling = false
			default:
			}
		}
		m.limitOff()
		after := m.memEvents()
		delta := func(key string) int64 { return cgKey(after, key) - cgKey(before, key) }
		switch {
		case e.killed:
			note := fmt.Sprintf("%s after %d MB (memory.events max +%d oom +%d oom_kill +%d)", id, (written.Load()-from)>>20, delta("max"), delta("oom"), delta("oom_kill"))
			if e.late {
				note += ", the limit off after the kill"
			} else {
				note += fmt.Sprintf(", the limit off %d ms before the kill", e.lead.Milliseconds())
			}
			if tries > 1 {
				note += fmt.Sprintf(", OOMs that let go first: %d", tries-1)
			}
			return note, nil
		case cgKey(after, "oom") == ooms:
			return "", fmt.Errorf("the kernel's OOM killer ended nothing after %d MB (%d writes refused); %s still runs", written.Load()>>20, refused.Load(), id)
		case tries == memFillTries:
			return "", fmt.Errorf("the kernel's OOM killer let go %d times after %d MB (the limit off before it looked); %s still runs", tries, written.Load()>>20, id)
		}
		ooms = cgKey(after, "oom")
	}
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
	v, known := linuxVersion(memPressKernel())
	past := !known || slices.Compare(v[:], []int{5, 13}) >= 0
	// The writes go on beside the loop: the kernel may make each wait, and
	// the Shell must act meanwhile. None while the limit is off.
	var written, refused, waits atomic.Int64
	var lifted atomic.Bool
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		chunk := make([]byte, memPressChunk)
		for written.Load() < int64(maxMB)<<20 && refused.Load() < int64(maxMB) {
			if off := lifted.Load(); off || !m.under(past) {
				if !off {
					waits.Add(1)
				}
				select {
				case <-stop:
					return
				case <-time.After(memPressWait):
				}
				continue
			}
			select {
			case <-stop:
				return
			default:
			}
			if n, err := memPressWrite(m.fd, chunk); err != nil {
				refused.Add(1)
			} else {
				written.Add(int64(n))
			}
		}
	}()
	var ended []string
	var failed error
	// asked: when the cleanup ended the app now going, and how far it was.
	var asked time.Time
	var askedAt string
	at := func() string {
		return fmt.Sprintf("after %d MB and %.1f s (memory some avg10 %.1f%%)", written.Load()>>20, time.Since(m.start).Seconds(), m.avg10())
	}
	// An app the cleanup ends goes with the limit off: on Linux 5.10 a task
	// over memory.high reclaims as long as reclaim frees a page, dying or
	// not, and the Shell's threads that would kill it do the same.
	look := func() {
		m.look()
		if !lifted.Load() && r.C.LowMemoryKills()-cleanup0 > len(m.gone) {
			m.limitOff()
			lifted.Store(true)
			asked, askedAt = time.Now(), at()
		}
	}
	end := time.Now().Add(r.scaled(memPressFor))
	for len(m.gone) < len(ids) && failed == nil && time.Now().Before(end) {
		n := len(m.gone)
		r.pumpEach(30*time.Millisecond, look)
		for _, id := range m.gone[n:] {
			if askedAt == "" {
				ended = append(ended, id+" "+at())
				continue
			}
			ended = append(ended, fmt.Sprintf("%s %s, gone %.1f s later", id, askedAt, time.Since(asked).Seconds()))
			askedAt = ""
		}
		if failed = m.outOfTurn(); failed == nil && lifted.Load() && r.C.LowMemoryKills()-cleanup0 <= len(m.gone) && len(m.gone) < len(ids) {
			if _, failed = m.limitOn(); failed == nil {
				lifted.Store(false)
			}
		}
	}
	took, pressed := time.Since(m.start), m.avg10()
	// A write the kernel holds above the limit returns only once it is off.
	close(stop)
	m.limitOff()
	<-done
	m.free()
	settled, avg10, unsettled := m.settle()
	if failed == nil {
		failed = m.outOfTurn()
	}
	kernel, vm, cleanup := m.moved("oom_kill"), systemOOMKills()-m.vmKills, r.C.LowMemoryKills()-cleanup0
	bound := "only under it"
	if past {
		bound = fmt.Sprintf("up to 1/%d over it", memPressPast)
	}
	fmt.Fprintf(r.Out, "PHONE-MEMFILL: mem-press: group %s used %d MB, memory.high +%d MB%s, writes %s; wrote %d MB (%d refused) in %.1f s (%.1f s of it waiting there); %s; memory.events high +%d max +%d oom +%d oom_kill +%d; /proc/vmstat oom_kill +%d; the low-memory cleanup ended %d; memory stall (some) %.1f s; stalled under %.0f%% of a second after %.1f s (memory some avg10 %.1f%% then)\n",
		m.base, m.used>>20, memFillOver>>20, m.swapNote(), bound, written.Load()>>20, refused.Load(), took.Seconds(), (time.Duration(waits.Load()) * memPressWait).Seconds(), strings.Join(ended, "; "),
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
