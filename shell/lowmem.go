package shell

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
// between the housekeeping's checks (every 5 s with the screen off).

const (
	lowMemFree    = 10   // percent of MemTotal still available
	lowMemPSI     = 20.0 // percent of time some task stalled on memory (memState.pressure)
	tightMemFree  = 15
	tightMemPSI   = 10.0
	lowMemEvery   = time.Second
	lowMemSettled = 2 * time.Second // after a kill, before judging again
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
	// known (no PSI, or no check before).
	some    int64
	stalled float64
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

func (m memState) level() memLevel {
	short := func(free int, psi float64) bool {
		avail := m.availKB + min(m.swapKB, m.totalKB*free/100/swapShare)
		return (m.totalKB > 0 && avail*100 < m.totalKB*free) || m.pressure() >= psi
	}
	switch {
	case short(lowMemFree, lowMemPSI):
		return memLow
	case short(tightMemFree, tightMemPSI):
		return memTight
	}
	return memFine
}

func (m memState) low() bool { return m.level() == memLow }

// readMemOf reads the memory state (tests replace it).
var readMemOf = (*Core).readMem

// readMem reads /proc/meminfo and memory PSI (pressurePath); checkMemory
// works out stalled.
func (c *Core) readMem() memState {
	m := memState{psi: -1, some: -1, stalled: -1}
	raw, _ := os.ReadFile("/proc/meminfo")
	m.totalKB, m.availKB, _ = parseMeminfo(string(raw))
	if m.availKB*100 < m.totalKB*tightMemFree {
		m.swapKB = c.swapRoom(meminfoKB(string(raw), "SwapFree:"))
	}
	if raw, err := os.ReadFile(c.pressurePath()); err == nil {
		m.psi = parsePSI(string(raw))
		if t, ok := psiTotal(string(raw), "some"); ok {
			m.some = t
		}
	}
	return m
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
	fd, err := unix.Open(c.pressurePath(), unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	if _, err := unix.Write(fd, fmt.Appendf(nil, "some %d %d", tightStall.Microseconds(), time.Second.Microseconds())); err != nil {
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
				c.Post(c.memPressed)
			}
		}
	}()
	return true
}

// memPressed: the trigger fired; memory counts as tight until the next
// check after this one.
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
func parsePSI(s string) float64 {
	for _, l := range strings.Split(s, "\n") {
		rest, ok := strings.CutPrefix(l, "some ")
		if !ok {
			continue
		}
		for _, f := range strings.Fields(rest) {
			if v, ok := strings.CutPrefix(f, "avg10="); ok {
				x, err := strconv.ParseFloat(v, 64)
				if err == nil {
					return x
				}
			}
		}
	}
	return -1
}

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
	now := time.Now()
	var m memState
	level := memFine
	if c.lowMem.simulate > 0 {
		c.lowMem.simulate--
		m, level = memState{totalKB: 1 << 20, availKB: 1 << 10, psi: -1, some: -1, stalled: -1}, c.lowMem.simLevel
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
			level = max(level, memTight)
		}
	}
	if c.gui != nil {
		c.gui.Memory(level.String())
	}
	if level == memFine {
		return
	}
	swap := ""
	if m.swapKB > 0 {
		swap = fmt.Sprintf(", %d more compressing frozen apps", m.swapKB)
	}
	why := fmt.Sprintf("memory %s (available %d of %d kB%s, psi %.1f, stalled %.1f%% since the last check)", level, m.availKB, m.totalKB, swap, m.psi, m.stalled)
	if n := c.thumbs.drop(); n > 0 {
		c.log.Printf("%s: dropped %d kB of photo thumbnails", why, n>>10)
	}
	if p := c.lowMemWebVictim(); p != nil {
		c.log.Printf("%s: ending the pages of background app %s", why, p.app.M.ID)
		c.lowMem.killed, c.lowMem.webCount = now, c.lowMem.webCount+1
		c.stopWebProc(p)
		return
	}
	a := c.lowMemVictim(level < memLow)
	if a == nil {
		// Said once a minute: the pressure may be the foreground's own.
		if now.Sub(c.lowMem.idle) >= time.Minute {
			c.lowMem.idle = now
			c.log.Printf("%s: no background app to end", why)
		}
		return
	}
	c.log.Printf("%s: ending background app %s (%s)", why, a.M.ID, map[bool]string{true: "frozen", false: "running"}[a.frozen])
	c.lowMem.killed, c.lowMem.count = now, c.lowMem.count+1
	c.stopInBackground(a)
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
