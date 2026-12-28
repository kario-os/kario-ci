package shell

import (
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

// The low-memory killer (Android's lmkd, iOS's jetsam): when the system
// runs short, the shell ends background apps itself, least recently used
// first, one at a time, before the kernel's OOM killer picks a victim that
// may be the app on the screen. The foreground app, apps working in the
// background (a call, audio playing, VoIP) and system apps are never
// chosen. The victim is told it is about to be stopped (ui.EventStopping:
// it hands over its state as it is now), asked to end, and killed only if
// it is still there after shortGrace (endapp.go), so that the storage
// write under way is not lost; one with nothing to write goes at once. An
// ended app is cold-started the next time it is opened, from its
// tombstone (tomb.go).
//
// Pages go first: a background app's web process (a page can use hundreds
// of MB) is ended before any app, system apps' included, and the app keeps
// running; its pages load again when it is back on the screen, the way a
// browser discards background tabs.
//
// Two levels (lmkd's medium and critical): memory is tight a while before
// it is low, and then only what loses nothing goes: pages, and frozen apps,
// which saved their state as they left the screen. Running background apps
// go only when memory is low. With swap (zram, 17-app-sandbox.md §5.1),
// what compressing the frozen apps would free counts as available, so they
// are compressed before they are ended. Memory pressure counts while tasks
// still stall: once they stop, the cleanup stops at its next check. A memory
// pressure trigger (Linux 5.2) wakes the Shell as tasks start to stall,
// between the housekeeping's checks (every 5 s with the screen off); what
// its firing counts for in the levels is PHONE_PRESSURE_TRIGGER's
// (pressureTrigger).
//
// The last step: with nothing in the background left to end, the
// foreground app's own pages can hold the phone in reclaim for good. A
// page bigger than what the rest of the phone leaves it, without swap, and
// the kernel, reclaiming the programs' own text and reading it straight
// back, always frees something and so never declares OOM (on QEMU with 485
// MB: stuck for over an hour, not one OOM kill, 17-app-sandbox.md §5.1).
// Once every task stalled on memory together (PSI full) thrashFull of the
// last thrashFor or more, the cleanup ends the foreground app's pages,
// which wait for the user's Reload with why in their place (webThrashHold).
//
// The Shell's loop, which runs the checks, can be stuck meanwhile: in one
// such run (QEMU, 485 MB without swap, 2026-12-21) it made no check for
// 246 s while every task stalled together 34-62% of the time, and the
// pages went 4 minutes late. So a pressure trigger of its own on the full
// stall, thrashFull of thrashFor, wakes a goroutine (watchStuck): with no
// check on the loop for thrashFor by then, it ends the foreground app's
// web process tree as the loop's last check saw it, and the loop holds its
// pages once it comes back (stuckEnded).

const (
	lowMemFree    = 10   // percent of MemTotal still available
	lowMemPSI     = 20.0 // percent of time some task stalled on memory (memState.pressure)
	tightMemFree  = 15
	tightMemPSI   = 10.0
	lowMemEvery   = time.Second
	lowMemSettled = 2 * time.Second // after a kill, before judging again
	// thrashFull: percent of the time every task stalled on memory
	// together (PSI full), over at least thrashFor, that ends the
	// foreground app's pages once nothing else is left. Stuck at 485 MB
	// the apps' group's full ran at about half its some, which the
	// cleanup saw at 70-74%.
	thrashFull = 25.0
	thrashFor  = 10 * time.Second
)

type memLevel int

const (
	memFine memLevel = iota
	memTight
	memLow
)

func (l memLevel) String() string { return [...]string{"fine", "tight", "low"}[l] }

type memState struct {
	totalKB, availKB int
	// swapKB: what compressing the frozen apps' memory into the swap would
	// still free (swapRoom), which counts as available up to swapShare.
	swapKB int
	psi    float64 // some avg10, -1 without PSI
	// some: the some total (µs), -1 without PSI; stalled: the percent of
	// the time since the last check some task stalled on memory, -1 not
	// known (no PSI, or no check before); full: the full total (µs), -1
	// without it.
	some    int64
	stalled float64
	full    int64
}

// pressure is the memory pressure the levels judge, -1 not known: avg10
// says there was pressure, stalled that it still lasts. Once the pressure
// is gone avg10 falls only about a fifth every 2 s (on QEMU 14 s from a
// burst to under 10%), and the cleanup would end a background app every
// lowMemSettled meanwhile.
func (m memState) pressure() float64 {
	if m.psi < 0 || m.stalled < 0 {
		return -1
	}
	return min(m.psi, m.stalled)
}

// swapShare: compressing makes up at most this share of a level's
// available memory. What it frees comes only as fast as kswapd compresses;
// short of it the kernel compresses in the allocating task's time, the
// foreground app's too, and the OOM killer is closer than the numbers say.
const swapShare = 2

// below says whether the memory available is under free percent of the
// total, what compressing would free counted for at most half of it.
func (m memState) below(free int) bool {
	avail := m.availKB + min(m.swapKB, m.totalKB*free/100/swapShare)
	return m.totalKB > 0 && avail*100 < m.totalKB*free
}

func (m memState) level() memLevel {
	switch {
	case m.below(lowMemFree) || m.pressure() >= lowMemPSI:
		return memLow
	case m.below(tightMemFree) || m.pressure() >= tightMemPSI:
		return memTight
	}
	return memFine
}

// The pressure trigger always brings the check at once; what its firing
// counts for in the levels is PHONE_PRESSURE_TRIGGER's (17-app-sandbox.md
// §5.1): tight, memory tight whatever the numbers say (the default); wake,
// the numbers alone; tight-under-25, tight only under triggerFree
// available. On QEMU tight alone ended pages and frozen apps with 25-49%
// of the memory available and under 1% stalled, before zram took any.
type triggerMode int

const (
	triggerTight triggerMode = iota
	triggerWake
	triggerTightUnder
)

const pressureTriggerEnv = "PHONE_PRESSURE_TRIGGER"

// triggerFree: tight-under-25's line, percent of MemTotal available as
// the levels count it.
const triggerFree = 25

var triggerModes = []string{triggerTight: "tight", triggerWake: "wake", triggerTightUnder: "tight-under-25"}

func (t triggerMode) String() string { return triggerModes[t] }

// pressureTrigger is PHONE_PRESSURE_TRIGGER's mode, the default when it is
// not set; ok is false for a value that is no mode (the default then).
func pressureTrigger() (mode triggerMode, ok bool) {
	v := os.Getenv(pressureTriggerEnv)
	if v == "" {
		return triggerTight, true
	}
	if i := slices.Index(triggerModes, v); i >= 0 {
		return triggerMode(i), true
	}
	return triggerTight, false
}

// triggerSaid is what the trigger does, for the log.
func triggerSaid() string {
	mode, ok := pressureTrigger()
	said := map[triggerMode]string{
		triggerTight:      "which makes memory tight",
		triggerWake:       "which only brings the check (the levels by the numbers alone)",
		triggerTightUnder: fmt.Sprintf("which makes memory tight under %d%% available", triggerFree),
	}[mode]
	switch {
	case !ok:
		said += fmt.Sprintf(" (%s=%q is no mode: %s)", pressureTriggerEnv, os.Getenv(pressureTriggerEnv), strings.Join(triggerModes, ", "))
	case os.Getenv(pressureTriggerEnv) != "":
		said += fmt.Sprintf(" (%s=%s)", pressureTriggerEnv, mode)
	}
	return said
}

// pressed is the level of a check after the trigger fired.
func (m memState) pressed(mode triggerMode) memLevel {
	l := m.level()
	if mode == triggerTight || mode == triggerTightUnder && m.below(triggerFree) {
		l = max(l, memTight)
	}
	return l
}

func (m memState) low() bool { return m.level() == memLow }

// readMemOf reads the memory state (tests replace it).
var readMemOf = (*Core).readMem

// memNow is the cleanup's clock (tests replace it).
var memNow = time.Now

// readMem reads /proc/meminfo and memory PSI (pressurePath); checkMemory
// works out stalled.
func (c *Core) readMem() memState {
	m := memState{psi: -1, some: -1, stalled: -1, full: -1}
	raw, _ := os.ReadFile("/proc/meminfo")
	m.totalKB, m.availKB, _ = parseMeminfo(string(raw))
	if m.availKB*100 < m.totalKB*swapCounted() {
		m.swapKB = c.swapRoom(meminfoKB(string(raw), "SwapFree:"))
	}
	if raw, err := os.ReadFile(c.pressurePath()); err == nil {
		m.psi = parsePSI(string(raw))
		if t, ok := psiTotal(string(raw), "some"); ok {
			m.some = t
		}
		if t, ok := psiTotal(string(raw), "full"); ok {
			m.full = t
		}
	}
	return m
}

// swapCounted: under this percent of MemTotal available, the highest line
// a level judges, what compressing would free is read.
func swapCounted() int {
	if mode, _ := pressureTrigger(); mode == triggerTightUnder {
		return triggerFree
	}
	return tightMemFree
}

// memSample is pressurePath's some total (µs, -1 none) at a check.
type memSample struct {
	at   time.Time
	some int64
}

// stalledTill is the percent of the time from s to t, but at least least,
// some task stalled on memory; -1 without both totals.
func (s memSample) stalledTill(t memSample, least time.Duration) float64 {
	if s.at.IsZero() || s.some < 0 || t.some < s.some {
		return -1
	}
	return float64(t.some-s.some) * 100 / float64(max(t.at.Sub(s.at), least).Microseconds())
}

// fullSample is pressurePath's full total (µs, -1 none) at a check.
type fullSample struct {
	at   time.Time
	full int64
}

// lastStep is the last step's state: the full stall at the checks since
// nothing was left to end (the oldest sample the newest one at least
// thrashFor before the last), what the last window said, and the
// foreground apps' pages it ended.
type lastStep struct {
	at    []fullSample
	share float64
	d     time.Duration
	pages int
}

// next takes a check's sample and returns the percent of the time every
// task stalled on memory together over the window, and its length; the
// share is 0 while the window is shorter than thrashFor.
func (l *lastStep) next(s fullSample) (float64, time.Duration) {
	if n := len(l.at); s.full < 0 || n > 0 && s.full < l.at[n-1].full {
		l.reset()
		return 0, 0
	}
	l.at = append(l.at, s)
	for len(l.at) > 2 && s.at.Sub(l.at[1].at) >= thrashFor {
		l.at = slices.Delete(l.at, 0, 1)
	}
	first := l.at[0]
	l.share, l.d = 0, s.at.Sub(first.at)
	if l.d >= thrashFor {
		l.share = float64(s.full-first.full) * 100 / float64(l.d.Microseconds())
	}
	return l.share, l.d
}

func (l *lastStep) reset() { l.at, l.share, l.d = l.at[:0], 0, 0 }

// said is the window's stall for the log, "" before it spans thrashFor.
func (l *lastStep) said() string {
	if l.d < thrashFor {
		return ""
	}
	return fmt.Sprintf(", every task waited on memory together %.0f%% of the last %.1f s", l.share, l.d.Seconds())
}

// endForeground is the cleanup's last step, with nothing else left to end:
// the foreground app's pages once every task stalled on memory together
// thrashFull of thrashFor or more. True when it ended them.
func (c *Core) endForeground(m memState, now time.Time, why string) bool {
	share, d := c.lowMem.last.next(fullSample{now, m.full})
	if d < thrashFor || share < thrashFull || c.fg == nil {
		return false
	}
	a := c.fg
	p := c.webprocs[a.M.ID]
	if p == nil || p.ended || p.stuck.Load() {
		return false
	}
	c.log.Printf("%s%s, nothing else left to end: ending the pages of foreground app %s", why, c.lowMem.last.said(), a.M.ID)
	c.lastStepEnd(p, now)
	return true
}

// lastStepEnd ends p's process tree, its pages on the screen held until
// Reload, for the last step.
func (c *Core) lastStepEnd(p *webProc, now time.Time) {
	c.lowMem.last.reset()
	c.lowMem.last.pages++
	c.lowMem.killed = now
	c.webThrashHold(p)
	c.webOOMPlaces(p)
	c.stopWebProc(p)
	c.postFrame()
}

// stuckWatch is what the loop's checks leave the stuck watch: when the
// last one was (since loopEpoch: a suspend or a clock set is no stuck
// loop) and what it would end.
type stuckWatch struct {
	checked atomic.Int64
	target  atomic.Pointer[stuckTarget]
}

// stuckTarget is the foreground app's web process as a check saw it, with
// its group's directory ("" without one) and whether that has cgroup.kill.
type stuckTarget struct {
	p    *webProc
	dir  string
	kill bool
}

// stuckSeen notes a check for the stuck watch: its time, and the
// foreground app's web process, nil without a live one or with simulated
// readings only.
func (c *Core) stuckSeen(now time.Time) {
	w := &c.lowMem.stuck
	w.checked.Store(int64(now.Sub(loopEpoch)))
	var p *webProc
	if c.fg != nil {
		p = c.webprocs[c.fg.M.ID]
	}
	if p == nil || p.ended || p.cmd == nil || p.cmd.Process == nil || c.lowMem.simOnly {
		w.target.Store(nil)
		return
	}
	if t := w.target.Load(); t != nil && t.p == p {
		return
	}
	t := &stuckTarget{p: p}
	if c.cg != nil {
		t.dir, t.kill = c.cg.dir(webGroup(p.app)), c.cg.feat.Kill
	}
	w.target.Store(t)
}

// stuckTrigger is the stuck watch's trigger: the full stall, thrashFull
// of a thrashFor window.
func stuckTrigger() string {
	return fmt.Sprintf("full %d %d", int64(thrashFull*float64(thrashFor.Microseconds())/100), thrashFor.Microseconds())
}

// stuckEnd is the stuck watch's event, every task stalled on memory
// together thrashFull of thrashFor: with no check on the loop for
// thrashFor, it ends the process tree of the foreground app's web process
// the last check saw, once, and says whether it did. Off the loop: the
// target, the log and the kill only.
func (c *Core) stuckEnd(now time.Time) bool {
	w := &c.lowMem.stuck
	t, since := w.target.Load(), now.Sub(loopEpoch)-time.Duration(w.checked.Load())
	if t == nil || since < thrashFor || !t.p.stuck.CompareAndSwap(false, true) {
		return false
	}
	// Not where the loop stands (the loop's watchdog says it): all
	// goroutines' stacks stop the world, which in this thrashing waits
	// for every thread's page faults (QEMU at 485 MB without swap: 10-30 s,
	// and the loop came back first), and the kill with it.
	c.log.Printf("memory: every task waited on memory together %.0f%% of %v or more and the Shell's loop made no memory check for %.1f s: ending the pages of foreground app %s from outside the loop",
		thrashFull, thrashFor, since.Seconds(), t.p.app.M.ID)
	stuckKill(t)
	return true
}

// stuckKill ends a target's process tree (tests replace it).
var stuckKill = func(t *stuckTarget) {
	if t.kill && t.dir != "" {
		_ = cgWrite(filepath.Join(t.dir, "cgroup.kill"), "1")
	}
	_ = t.p.cmd.Process.Kill()
}

// stuckEnded holds, back on the loop, the pages of a web process the stuck
// watch ended, as the last step does: at the next check or at its end,
// whichever comes first.
func (c *Core) stuckEnded(p *webProc, now time.Time) {
	if p.ended {
		return
	}
	c.log.Printf("web process for %s: ended from outside the loop for the phone's memory", p.app.M.ID)
	c.lastStepEnd(p, now)
}

// pressurePath is the memory pressure the Shell acts on: the apps'
// delegated group when there is one (pressure from the apps themselves),
// else the whole system's; app scopes have no group of the Shell's above
// them.
func (c *Core) pressurePath() string {
	if c.cg != nil && c.cg.base != "" {
		return filepath.Join(c.cg.base, "memory.pressure")
	}
	return "/proc/pressure/memory"
}

// tightStall is the trigger on pressurePath: some task stalled on memory
// this long within a second, tightMemPSI percent.
const tightStall = 100 * time.Millisecond

// watchPressure arms the trigger; its events come to memPressed on the
// loop. False where the kernel has no PSI or no triggers.
func (c *Core) watchPressure() bool {
	return watchTrigger(c.pressurePath(), fmt.Sprintf("some %d %d", tightStall.Microseconds(), time.Second.Microseconds()), func() { c.Post(c.memPressed) })
}

// watchStuck arms the stuck watch's trigger (stuckTrigger); its events
// come to stuckEnd off the loop. False where the kernel has no PSI, no
// triggers or no full stall.
func (c *Core) watchStuck() bool {
	return watchTrigger(c.pressurePath(), stuckTrigger(), func() { c.stuckEnd(memNow()) })
}

// watchTrigger arms the trigger spec on the pressure file path; a
// goroutine calls on at each of its events. False where it cannot be
// armed.
func watchTrigger(path, spec string, on func()) bool {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	if _, err := unix.Write(fd, []byte(spec)); err != nil {
		unix.Close(fd)
		return false
	}
	go func() {
		defer unix.Close(fd)
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLPRI}}
		for {
			if _, err := unix.Poll(fds, -1); err != nil {
				if errors.Is(err, unix.EINTR) {
					continue
				}
				return
			}
			if fds[0].Revents&(unix.POLLERR|unix.POLLNVAL) != 0 {
				return
			}
			if fds[0].Revents&unix.POLLPRI != 0 {
				on()
			}
		}
	}()
	return true
}

// memPressed: the trigger fired; the check comes at once, and the next one
// that judges counts it (memState.pressed).
func (c *Core) memPressed() {
	c.lowMem.pressed = true
	c.lowMem.checked = time.Time{}
	c.checkMemory()
}

// parseMeminfo reads the total and the available memory. Kernels before
// 3.14 have no MemAvailable (estimated): what is free, plus the buffers
// and the page cache less shared memory, which reclaim cannot drop.
func parseMeminfo(s string) (totalKB, availKB int, estimated bool) {
	v := map[string]int{}
	for _, l := range strings.Split(s, "\n") {
		if f := strings.Fields(l); len(f) >= 2 {
			v[f[0]], _ = strconv.Atoi(f[1])
		}
	}
	if n, ok := v["MemAvailable:"]; ok {
		return v["MemTotal:"], n, false
	}
	return v["MemTotal:"], max(0, v["MemFree:"]+v["Buffers:"]+v["Cached:"]-v["Shmem:"]), true
}

// meminfoKB is the kB of one /proc/meminfo line, 0 without it.
func meminfoKB(s, key string) int {
	for _, l := range strings.Split(s, "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == key {
			n, _ := strconv.Atoi(f[1])
			return n
		}
	}
	return 0
}

// zramStat is zram's own count (admin-guide/blockdev/zram.rst, mm_stat):
// the size of the pages it holds (pages of one repeated value apart,
// which take nothing), compressed, then the memory it takes, in bytes.
var zramStat = "/sys/block/zram0/mm_stat"

const (
	// zramKnown: from this much held, zram's own count says what
	// compressing saves; before, zramSavedEst (zstd keeps app memory to a
	// third or so, a half leaves room for worse).
	zramKnown    = 16 << 20
	zramSavedEst = 0.5
)

// zramSaved is the share of a page that compressing it into the swap frees.
func zramSaved() float64 {
	f := strings.Fields(cgRead(zramStat))
	if len(f) < 3 {
		return zramSavedEst
	}
	orig, _ := strconv.ParseFloat(f[0], 64)
	used, _ := strconv.ParseFloat(f[2], 64)
	if orig < zramKnown {
		return zramSavedEst
	}
	return max(1-used/orig, 0)
}

// swapRoom is what compressing the frozen groups' memory into the swap
// would still free, in kB: their anonymous and shared memory as far as the
// swap holds it, times what compressing saves. Only frozen groups may swap
// (cgroups.freeze); without the cgroup freezer nothing does.
func (c *Core) swapRoom(swapFreeKB int) int {
	if swapFreeKB <= 0 || !c.cgFreezer() {
		return 0
	}
	var kb int64
	for _, g := range c.frozenGroups() {
		st := c.cg.value(g, "memory.stat")
		kb += (cgKey(st, "anon") + cgKey(st, "shmem")) >> 10
	}
	return int(float64(min(kb, int64(swapFreeKB))) * zramSaved())
}

// frozenGroups are the groups the cgroup freezer holds: frozen apps' and
// their web processes', and web processes resting without a page.
func (c *Core) frozenGroups() (ids []string) {
	for _, a := range c.apps {
		if a.running && a.frozen {
			ids = append(ids, a.M.ID)
		}
	}
	for _, p := range c.webprocs {
		if !p.ended && (p.resting || p.app.frozen) {
			ids = append(ids, webGroup(p.app))
		}
	}
	return ids
}

// parsePSI returns avg10 of the "some" line of a pressure file.
func parsePSI(s string) float64 { return psiAvg10(s, "some") }

// recentKept is how many of the most recently used background apps are
// ended last (switching back to them is the common case).
const recentKept = 2

// lowMemVictim is the background app to end first (frozenOnly: of the
// frozen ones). Frozen apps before running ones (lowMemRank); within a
// rank the one using the most memory, which frees the most.
func (c *Core) lowMemVictim(frozenOnly bool) *App {
	ok := func(a *App) bool {
		return a.running && !a.ending && !a.killed && a.proc != nil && !a.system && a != c.fg && !c.runsInBackground(a) && !c.inCall(a) &&
			!c.voipRinging(a) && (a.frozen || !frozenOnly)
	}
	class := c.bgClass()
	var best *App
	var bestRank int
	var bestMem int64
	for _, a := range c.apps {
		if !ok(a) {
			continue
		}
		rank, mem := lowMemRank(a, class), c.appMemory(a)
		if best == nil || rank < bestRank || (rank == bestRank && mem > bestMem) {
			best, bestRank, bestMem = a, rank, mem
		}
	}
	return best
}

// lowMemRank orders background apps for the low-memory killer, the lowest
// first: frozen ones (they saved their state as they left the screen and
// do nothing meanwhile) before running ones, each by bgClass.
func lowMemRank(a *App, class map[*App]int) int {
	if a.frozen {
		return class[a]
	}
	return 3 + class[a]
}

// appMemory is what the app uses: its cgroup's memory.current, else the
// resident set of its process.
var appMemoryOf = func(c *Core, a *App) int64 {
	if c.cg != nil {
		if v, err := strconv.ParseInt(c.cg.value(a.M.ID, "memory.current"), 10, 64); err == nil {
			return v
		}
	}
	return statmRSS(a.proc.Pid)
}

func (c *Core) appMemory(a *App) int64 { return appMemoryOf(c, a) }

// bgClass orders background apps for the low-memory killer: 0 never
// brought to the screen, 1 used longer ago, 2 the recentKept most recent.
func (c *Core) bgClass() map[*App]int {
	class := map[*App]int{}
	recent := 0
	for _, a := range c.mru {
		if a == c.fg || !a.running {
			continue
		}
		class[a] = 1
		if recent < recentKept {
			class[a] = 2
		}
		recent++
	}
	return class
}

// lowMemWebVictim is the web process to end before any app: a background
// app's, in the apps' order, the biggest within a rank.
func (c *Core) lowMemWebVictim() *webProc {
	class := c.bgClass()
	var best *webProc
	var bestRank int
	var bestMem int64
	for _, a := range c.apps {
		p := c.webprocs[a.M.ID]
		if p == nil || p.ended || a == c.fg || !a.running || c.runsInBackground(a) || c.inCall(a) || c.voipRinging(a) {
			continue
		}
		rank, mem := lowMemRank(a, class), webMemoryOf(c, p)
		if best == nil || rank < bestRank || (rank == bestRank && mem > bestMem) {
			best, bestRank, bestMem = p, rank, mem
		}
	}
	return best
}

// webMemoryOf is what an app's pages use: their cgroup's memory.current,
// else the resident set of the web process.
var webMemoryOf = func(c *Core, p *webProc) int64 {
	if c.cg != nil {
		if v, err := strconv.ParseInt(c.cg.value(webGroup(p.app), "memory.current"), 10, 64); err == nil {
			return v
		}
	}
	if p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return statmRSS(p.cmd.Process.Pid)
}

func statmRSS(pid int) int64 {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/statm")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(raw))
	if len(f) < 2 {
		return 0
	}
	pages, _ := strconv.ParseInt(f[1], 10, 64)
	return pages * int64(os.Getpagesize())
}

// checkMemory runs with the shell's housekeeping.
func (c *Core) checkMemory() {
	c.checkStalls()
	c.setOOMScores()
	now := memNow()
	if t := c.lowMem.stuck.target.Load(); t != nil && t.p.stuck.Load() {
		c.stuckEnded(t.p, now)
	}
	c.stuckSeen(now)
	var m memState
	level := memFine
	trigger := ""
	if c.lowMem.simulate > 0 {
		c.lowMem.simulate--
		m, level = memState{totalKB: 1 << 20, availKB: 1 << 10, psi: -1, some: -1, stalled: -1, full: -1}, c.lowMem.simLevel
	} else if c.lowMem.simOnly {
		c.lowMem.pressed = false
	} else {
		if now.Sub(c.lowMem.checked) < lowMemEvery || now.Sub(c.lowMem.killed) < lowMemSettled {
			return
		}
		c.lowMem.checked = now
		m = readMemOf(c)
		// A check the trigger brings sooner counts its stall against
		// lowMemEvery: at least that share of the last second.
		s := memSample{now, m.some}
		m.stalled, c.lowMem.sample = c.lowMem.sample.stalledTill(s, lowMemEvery), s
		level = m.level()
		if c.lowMem.pressed {
			c.lowMem.pressed = false
			mode, _ := pressureTrigger()
			trigger = ", the pressure trigger fired"
			if l := m.pressed(mode); l > level {
				level, trigger = l, ", tight for the pressure trigger alone"
			}
		}
	}
	if c.gui != nil {
		c.gui.Memory(level.String())
	}
	if level == memFine {
		c.lowMem.last.reset()
		return
	}
	swap := ""
	if m.swapKB > 0 {
		swap = fmt.Sprintf(", %d more compressing frozen apps", m.swapKB)
	}
	why := fmt.Sprintf("memory %s (available %d of %d kB%s, psi %.1f, stalled %.1f%% since the last check%s)", level, m.availKB, m.totalKB, swap, m.psi, m.stalled, trigger)
	if n := c.thumbs.drop(); n > 0 {
		c.log.Printf("%s: dropped %d kB of photo thumbnails", why, n>>10)
	}
	if n := c.dropLonePictures(); n > 0 {
		c.log.Printf("%s: dropped %d kB of background apps' pictures shown alone", why, n>>10)
	}
	if n := c.photos.dropBeside(); n > 0 {
		c.log.Printf("%s: dropped %d kB of the photos beside the one shown", why, n>>10)
	}
	if p := c.lowMemWebVictim(); p != nil {
		c.lowMem.last.reset()
		c.log.Printf("%s: ending the pages of background app %s", why, p.app.M.ID)
		c.lowMem.killed, c.lowMem.webCount = now, c.lowMem.webCount+1
		c.webOOMPlaces(p)
		c.stopWebProc(p)
		return
	}
	a := c.lowMemVictim(level < memLow)
	if a == nil {
		if c.lowMemVictim(false) != nil {
			c.lowMem.last.reset()
		} else if c.endForeground(m, now, why) {
			return
		}
		// Said once a minute: the pressure may be the foreground's own.
		if now.Sub(c.lowMem.idle) >= time.Minute {
			c.lowMem.idle = now
			c.log.Printf("%s: no background app to end%s", why, c.lowMem.last.said())
		}
		return
	}
	c.lowMem.last.reset()
	c.log.Printf("%s: ending background app %s (%s)", why, a.M.ID, map[bool]string{true: "frozen", false: "running"}[a.frozen])
	c.lowMem.killed, c.lowMem.count = now, c.lowMem.count+1
	c.endForMemory(a, "the low-memory killer: "+why)
}

// SimulateLowMemory makes the next n memory checks read as low, without the
// pauses between them (selftest).
func (c *Core) SimulateLowMemory(n int) { c.lowMem.simulate, c.lowMem.simLevel = n, memLow }

// SimulateTightMemory: the same, tight (selftest).
func (c *Core) SimulateTightMemory(n int) { c.lowMem.simulate, c.lowMem.simLevel = n, memTight }

// SimulatedMemoryOnly makes the memory checks read only what
// SimulateLowMemory and SimulateTightMemory give them, memory enough
// otherwise, whatever the machine's memory and its pressure trigger say
// (selftest on a developer machine, whose memory other work shares).
func (c *Core) SimulatedMemoryOnly() { c.lowMem.simOnly = true }

// LowMemoryKills counts apps ended for low memory.
func (c *Core) LowMemoryKills() int { return c.lowMem.count }

// LowMemoryPageStops counts background apps' pages ended for low memory.
func (c *Core) LowMemoryPageStops() int { return c.lowMem.webCount }

// LowMemoryForegroundPageStops counts the foreground app's pages the last
// step ended.
func (c *Core) LowMemoryForegroundPageStops() int { return c.lowMem.last.pages }
