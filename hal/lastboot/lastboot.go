// Package lastboot tells how the boot before this one ended and keeps what
// the kernel's pstore (ramoops, a region of RAM a warm reset keeps) saved
// of it in the Shell's crash store, beside crashes.json: phone-lastboot
// runs Collect early at every boot and MarkClean at shutdown, the Shell
// reads the record for Settings › About › Last restart and the bug report.
//
// The reason comes from what outlives the boot: whether the boot was shut
// down (MarkClean, on the data partition), what pstore holds (only after
// a reset that kept the RAM) and a watchdog driver's finding that its
// timer reset the machine (bootstatus, read once at boot):
//
//	a panic's record                       panic (watchdog: a lockup detector's,
//	                                       or a watchdog's pre-timeout)
//	a watchdog's record of its reset       watchdog
//	shut down                              normal
//	not shut down, a lockup detector's     watchdog
//	warning in pstore's console
//	not shut down, pstore holds something  reset (one that kept the RAM: the power
//	                                       key held, a watchdog that left no record;
//	                                       which is not known)
//	not shut down, pstore empty            power loss (or a reset that lost the RAM)
//
// Where the kernel logged the PMIC's power-on and power-off reasons at
// this boot's start (kario-bsp's qcom-pon patch), they are kept with the
// record, and a reset's cause or a power loss's is what they prove (Pon):
//
//	reset, the PMIC: the power key, PS_HOLD,    reset, that cause
//	its watchdog after a hard reset
//	power loss, the PMIC: one of those          reset (one that lost the RAM), that cause
//	power loss, the PMIC: a sudden momentary    power loss, that cause
//	power loss or its under-voltage lockout
//
// A boot shut down keeps which shutdown it was, a restart or a power-off
// (systemd's job as phone-lastboot stopped). Where the PMIC's reasons are
// known the next boot holds that against them: the kernel restarts with
// the PMIC's hard reset (pm8941-pwrkey sets PS_HOLD's reset type), so a
// restart after which the PMIC powered on cold by other means (the power
// key, a charger) powered off instead, and a power-off after which the
// PMIC reset restarted instead (Restart.Instead).
//
// After a lockup detector's panic, or a reset that kept a detector's
// warning in the console, the summary is the detector's own line (which
// CPU, which task) and the call trace under it is kept for the problem
// report. A watchdog's pre-timeout panic ("watchdog pretimeout event":
// PID 1 stopped pinging it, the board's [watchdog] pretimeout) names
// neither: its own call trace is kept, the stack its interrupt cut into.
//
// pstore is emptied once its files are kept, so the next boot neither
// keeps them again nor takes an old panic for its own.
//
// Warnings finds the detectors that only warn (a hung task, a stalled
// workqueue) in the running boot's log, for the Shell's problem reports.
package lastboot

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/statefile"
)

// The reasons a boot ended.
const (
	Normal    = "normal"
	Panic     = "panic"
	Watchdog  = "watchdog"
	Reset     = "reset"
	PowerLoss = "power-loss"
)

// The shutdowns a boot ends with (Record.Ending, Restart.Asked).
const (
	ShutdownRestart  = "restart"
	ShutdownPowerOff = "power-off"
	ShutdownHalt     = "halt"
)

// shutdownTargets are the targets systemd's shutdowns start, by the
// shutdown each is.
var shutdownTargets = map[string]string{
	"reboot.target": ShutdownRestart, "poweroff.target": ShutdownPowerOff, "halt.target": ShutdownHalt, "kexec.target": "kexec",
}

// shutdownAsk: systemctl's answer at shutdown is given up after this.
const shutdownAsk = 3 * time.Second

const (
	// Dir is the kernel's part of the crash store, under the Shell's state
	// directory (crashes.json is the apps'); a boot's files are in
	// Dir/<its boot id>/.
	Dir = "crashes"
	// File is the record in Dir.
	File = "boot.json"
	// RestartFile describes a boot's kept files, in its directory; written
	// after them.
	RestartFile = "restart.json"
	// Keep: the boots whose files are kept; older ones are removed.
	Keep = 8
	// fileMax: a pstore file is kept by its end past this (ramoops' zones
	// are a few hundred KiB; pmsg's 2 MiB on the 6T).
	fileMax = 4 << 20
	// traceMax: the frames of a call trace kept in the record.
	traceMax = 16
)

// Restart is how one boot ended.
type Restart struct {
	// Boot is the boot id of the boot that ended ("" when no record of it
	// was kept: the first boot, or before phone-lastboot).
	Boot   string `json:"boot,omitempty"`
	Reason string `json:"reason"`
	// Summary is the panic's own line ("Kernel panic - not syncing: ..."),
	// or a lockup detector's ("BUG: soft lockup - CPU#4 stuck for 23s!
	// [modprobe:611]") where one ended the boot.
	Summary string `json:"summary,omitempty"`
	// Watchdog names the watchdog whose driver found that it reset the
	// machine (its identity: "i6300ESB timer", "qcom_wdt").
	Watchdog string `json:"watchdog,omitempty"`
	// Trace is the call trace's frames under Summary's line (under the
	// panic's for a panic without a detector).
	Trace []string `json:"trace,omitempty"`
	// Pon is the PMIC's reasons, where the kernel logged them; Cause what
	// they prove ended a reset or a power loss (CausePowerKey ...), ""
	// where they prove nothing.
	Pon   *Pon   `json:"pon,omitempty"`
	Cause string `json:"cause,omitempty"`
	// Asked is the shutdown the boot was shut down to (its record's
	// Ending), "" where it was not shut down or that was not known.
	// Instead is what Pon proves came of it where that was not Asked:
	// ShutdownPowerOff for a restart, ShutdownRestart for a power-off.
	Asked   string `json:"asked,omitempty"`
	Instead string `json:"instead,omitempty"`
	// Found: when the next boot read it.
	Found time.Time `json:"found"`
	// Dir is where its pstore files are kept, relative to Dir; Files their names.
	Dir   string   `json:"dir,omitempty"`
	Files []string `json:"files,omitempty"`
}

// Record is File: this boot, whether it was shut down and to what
// (Ending: ShutdownRestart ..., "" where systemd did not say), how the
// one before ended.
type Record struct {
	Boot   string  `json:"boot"`
	Clean  bool    `json:"clean,omitempty"`
	Ending string  `json:"ending,omitempty"`
	Last   Restart `json:"last"`
}

// Paths are where Collect reads and writes (tests point them elsewhere).
type Paths struct {
	Pstore string
	State  string
	BootID string
	// Watchdogs is the watchdogs' sysfs class (CONFIG_WATCHDOG_SYSFS):
	// /dev/watchdog would answer only to an opener, which starts it, and
	// PID 1 holds it.
	Watchdogs string
	// Mount: mount pstore's file system on Pstore if nothing is mounted there.
	Mount bool
	// Sysctl is the kernel's sysctl directory, Backend the file naming
	// pstore's backend (GuardPanics).
	Sysctl  string
	Backend string
	// KernelLog reads this boot's kernel log, where the PMIC's reasons
	// are; nil reads none.
	KernelLog func() string
	// Shutdown is the shutdown the system is going through
	// (ShutdownRestart ...), "" for none; nil reads none.
	Shutdown func() string
}

// System is the phone's: pstore's file system, the Shell's state directory.
func System() Paths {
	return Paths{Pstore: "/sys/fs/pstore", State: "/var/lib/phone", BootID: "/proc/sys/kernel/random/boot_id",
		Watchdogs: "/sys/class/watchdog", Mount: true, Sysctl: "/proc/sys/kernel", Backend: "/sys/module/pstore/parameters/backend",
		KernelLog: kernelLog, Shutdown: systemdShutdown}
}

// systemdShutdown is the shutdown systemd's jobs are for: its target's
// start job waits while the units stop, phone-lastboot's among them.
func systemdShutdown() string {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownAsk)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", "list-jobs", "--no-legend", "--plain").Output()
	if err != nil {
		return ""
	}
	return shutdownIn(string(out))
}

// shutdownIn is the shutdown whose target the lines of systemctl
// list-jobs (JOB UNIT TYPE STATE) start.
func shutdownIn(jobs string) string {
	for _, l := range strings.Split(jobs, "\n") {
		if f := strings.Fields(l); len(f) >= 3 && f[2] == "start" && shutdownTargets[f[1]] != "" {
			return shutdownTargets[f[1]]
		}
	}
	return ""
}

func (p Paths) bootID() (string, error) {
	raw, err := os.ReadFile(p.BootID)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(raw))
	if id == "" {
		return "", errors.New("empty boot id")
	}
	return id, nil
}

// Locked says whether the crash store under stateDir is in an encrypted
// directory whose key is not in the kernel (43-phone-partitions.md §11.3).
// Nothing in it is read or written then: no name there is found by its
// plain text, so a record would read as missing, which is the first
// boot's.
func Locked(stateDir string) bool {
	return statefile.DirCrypt(filepath.Join(stateDir, Dir)) == statefile.Locked
}

func lockedErr(stateDir string) error {
	return fmt.Errorf("%s: %w", filepath.Join(stateDir, Dir), statefile.ErrLocked)
}

// Read reads the record in stateDir; false when there is none or the
// crash store is locked.
func Read(stateDir string) (Record, bool) {
	var r Record
	if Locked(stateDir) {
		return Record{}, false
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, Dir, File))
	if err != nil || json.Unmarshal(raw, &r) != nil || r.Boot == "" {
		return Record{}, false
	}
	return r, true
}

func write(stateDir string, r Record) error {
	raw, _ := json.MarshalIndent(r, "", "  ")
	return statefile.Write(filepath.Join(stateDir, Dir, File), append(raw, '\n'), 0o600)
}

// Collect is the boot's part: how the boot before ended, its pstore files
// kept in Dir/<its boot id>/, then pstore emptied. Run again in the same
// boot it changes nothing. With the crash store locked it reads and
// writes nothing and leaves pstore as it is: statefile.ErrLocked.
func Collect(p Paths, now time.Time, logf func(string, ...any)) (Record, error) {
	cur, err := p.bootID()
	if err != nil {
		return Record{}, err
	}
	if Locked(p.State) {
		return Record{}, fmt.Errorf("%w; pstore left as it is", lockedErr(p.State))
	}
	prev, had := Read(p.State)
	if had && prev.Boot == cur {
		return prev, nil
	}
	if p.Mount {
		mountPstore(p.Pstore, logf)
	}
	names, data := readPstore(p.Pstore, logf)
	last := Restart{Found: now.UTC(), Watchdog: watchdogReset(p.Watchdogs)}
	if had {
		last.Boot = prev.Boot
	}
	last.Reason, last.Summary, last.Trace = classify(!had || prev.Clean, last.Watchdog != "", names, data)
	if had && prev.Clean {
		last.Asked = prev.Ending
	}
	if p.KernelLog != nil {
		if pon, ok := PonIn(logLines([]byte(p.KernelLog()))); ok {
			last.Pon = &pon
			last.Reason, last.Cause = pon.proves(last.Reason)
			if last.Reason == Normal {
				last.Instead = pon.instead(last.Asked)
			}
		}
	}
	if len(names) > 0 {
		last.Dir = cmp.Or(last.Boot, "before-"+cur)
		if err := keepFiles(filepath.Join(p.State, Dir, last.Dir), names, data, &last); err != nil {
			return Record{}, err
		}
	}
	r := Record{Boot: cur, Last: last}
	if err := write(p.State, r); err != nil {
		return Record{}, err
	}
	for _, n := range names {
		if err := os.Remove(filepath.Join(p.Pstore, n)); err != nil {
			logf("pstore: %v", err)
		}
	}
	prune(filepath.Join(p.State, Dir), logf)
	return r, nil
}

// MarkClean is the shutdown's part: this boot ended as it should, and
// to what (p.Shutdown).
func MarkClean(p Paths) error {
	cur, err := p.bootID()
	if err != nil {
		return err
	}
	if Locked(p.State) {
		return lockedErr(p.State)
	}
	r, ok := Read(p.State)
	if !ok || r.Boot != cur {
		return fmt.Errorf("no record of this boot (%s) in %s", cur, filepath.Join(p.State, Dir, File))
	}
	if r.Clean {
		return nil
	}
	r.Clean = true
	if p.Shutdown != nil {
		r.Ending = p.Shutdown()
	}
	return write(p.State, r)
}

// AskedBefore is the shutdown the boot before this one was shut down to
// (ShutdownRestart ...), before Collect has run in this boot as after:
// the record's Ending while it is still the boot before's, then what
// Collect took of it. "" where that boot was not shut down, systemd did
// not say, or there is no record to read (none, or the crash store
// locked).
func AskedBefore(p Paths) string {
	cur, err := p.bootID()
	if err != nil {
		return ""
	}
	r, ok := Read(p.State)
	switch {
	case !ok:
		return ""
	case r.Boot == cur:
		return r.Last.Asked
	case r.Clean:
		return r.Ending
	}
	return ""
}

// mountPstore mounts pstore's file system where systemd did not.
func mountPstore(dir string, logf func(string, ...any)) {
	mounts, err := os.ReadFile("/proc/self/mounts")
	if err != nil || bytes.Contains(mounts, []byte(" "+dir+" pstore ")) {
		return
	}
	if _, err := os.Stat(dir); err != nil {
		return
	}
	if err := syscall.Mount("pstore", dir, "pstore", syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, ""); err != nil {
		logf("pstore: mount %s: %v", dir, err)
	}
}

func readPstore(dir string, logf func(string, ...any)) ([]string, map[string][]byte) {
	ents, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		logf("pstore: %v", err)
	}
	var names []string
	data := map[string][]byte{}
	for _, e := range ents {
		if !e.Type().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			logf("pstore: %v", err)
			continue
		}
		if len(raw) > fileMax {
			raw = append([]byte("(the beginning left out)\n"), raw[len(raw)-fileMax:]...)
		}
		names = append(names, e.Name())
		data[e.Name()] = raw
	}
	sort.Strings(names)
	return names, data
}

var (
	panicLine = regexp.MustCompile(`Kernel panic - not syncing: [^\n]*`)
	lockup    = regexp.MustCompile(`(?i)lockup|hung[_ ]task|watchdog`)
	// The lockup detectors' own lines (kernel/watchdog.c, kernel/hung_task.c,
	// kernel/workqueue.c, RCU's stall warning), which name the CPU, the
	// task or the pool.
	detectorLine = regexp.MustCompile(`BUG: soft lockup - CPU#\d+ stuck for \d+s![^\n]*|CPU\d+: Watchdog detected hard LOCKUP on cpu \d+|INFO: task .+? blocked[^\n]*? for more than \d+ seconds\.|BUG: workqueue lockup - [^\n]*|rcu: INFO: \S+ (?:self-detected stall|detected stalls)[^\n]*`)
	// A logged line's level and times ("<0>[  236.081010] ").
	logPrefix = regexp.MustCompile(`^(?:<\d+>)?(?:\[[^\]]*\])* ?`)
	frameLine = regexp.MustCompile(`^\s*[\w.$]+\+0x[0-9a-f]+/0x[0-9a-f]+`)
)

// watchdogReset is the identity of the watchdog whose driver found at
// boot that its timer had reset the machine (i6300esb's timeout flag,
// qcom_wdt's WDT_STS), "" when none did.
func watchdogReset(dir string) string {
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		raw, err := os.ReadFile(filepath.Join(dir, e.Name(), "bootstatus"))
		if err != nil {
			continue
		}
		st, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 32)
		if err != nil || st&unix.WDIOF_CARDRESET == 0 {
			continue
		}
		id, _ := os.ReadFile(filepath.Join(dir, e.Name(), "identity"))
		return cmp.Or(strings.TrimSpace(string(id)), e.Name())
	}
	return ""
}

// classify tells the reason from whether the boot was shut down, whether
// a watchdog reset it and its pstore files. A dmesg record starts with
// the kernel's reason for the dump ("Panic#1 Part1", "Oops#1 Part1").
func classify(clean, watchdog bool, names []string, data map[string][]byte) (reason, summary string, trace []string) {
	var panicked, detector string
	for _, n := range names {
		if !strings.HasPrefix(n, "dmesg-") || !bytes.HasPrefix(data[n], []byte("Panic#")) {
			continue
		}
		reason = Panic
		if panicked != "" {
			continue
		}
		lines := logLines(data[n])
		for i, l := range lines {
			if panicked = panicLine.FindString(l); panicked == "" {
				continue
			}
			if !lockup.MatchString(panicked) {
				trace = traceIn(lines[i+1:])
			} else if detector, trace = detected(lines[:i]); detector == "" {
				trace = cutInto(lines[i+1:])
			}
			break
		}
	}
	// The dump is the log's last few KiB; the console has more of it.
	consoles := func() (string, []string) {
		var lines []string
		for _, n := range names {
			if strings.HasPrefix(n, "console-") {
				lines = append(lines, logLines(data[n])...)
			}
		}
		return detected(lines)
	}
	switch {
	case reason == Panic && lockup.MatchString(panicked):
		if detector == "" {
			if d, t := consoles(); d != "" {
				detector, trace = d, t
			}
		}
		return Watchdog, firstLine(cmp.Or(detector, panicked)), trace
	case reason == Panic:
		return Panic, firstLine(panicked), trace
	case watchdog:
		detector, trace = consoles()
		return Watchdog, firstLine(detector), trace
	case clean:
		return Normal, "", nil
	case len(names) > 0:
		if detector, trace = consoles(); detector != "" {
			return Watchdog, firstLine(detector), trace
		}
		return Reset, "", nil
	}
	return PowerLoss, "", nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// logLines is a pstore file's lines without their levels and times.
func logLines(raw []byte) []string {
	lines := strings.Split(string(raw), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(logPrefix.ReplaceAllString(l, ""), " \r")
	}
	return lines
}

// detected is the last lockup detector's line in lines and the call trace
// that follows it there (a workqueue lockup's: its busy worker's).
func detected(lines []string) (string, []string) {
	for i := len(lines) - 1; i >= 0; i-- {
		m := detectorLine.FindString(lines[i])
		switch {
		case m == "":
			continue
		case wqLockupLine.MatchString(m):
			_, trace := workIn(lines[i+1 : min(len(lines), i+1+wqSpan)])
			return m, trace
		}
		return m, traceIn(lines[i+1:])
	}
	return "", nil
}

// traceIn is the frames of the first call trace in lines.
func traceIn(lines []string) []string {
	f := framesIn(lines)
	return f[:min(len(f), traceMax)]
}

// cutInto is the frames of the first call trace in lines from the pc an
// exception entry saved on (arm64 marks it "(P)"), where the trace has
// one: the stack a watchdog's interrupt cut into, below the frames that
// took the interrupt and panicked.
func cutInto(lines []string) []string {
	f := framesIn(lines)
	if p := slices.IndexFunc(f, func(s string) bool { return strings.HasSuffix(s, " (P)") }); p > 0 {
		f = f[p:]
	}
	return f[:min(len(f), traceMax)]
}

// framesIn is every frame of the first call trace in lines.
func framesIn(lines []string) []string {
	var out []string
	for i, l := range lines {
		if strings.TrimSpace(l) != "Call trace:" {
			continue
		}
		for _, f := range lines[i+1:] {
			if !frameLine.MatchString(f) {
				break
			}
			out = append(out, strings.TrimSpace(f))
		}
		break
	}
	return out
}

// The lockup detectors' panics: the board's kernel turns them on (the
// 6T's, kario-bsp's phone-fajita.cfg) so that a hang restarts the phone
// with its record in pstore.
var lockupPanics = []string{"softlockup_panic", "hardlockup_panic", "hung_task_panic"}

// GuardPanics leaves the lockup detectors' panics on only where pstore has
// a backend to keep their record: without one the restart would keep
// nothing (Settings would call it a power loss) and the warning alone, in
// the journal, says more. Logs what it found.
func GuardPanics(p Paths, logf func(string, ...any)) {
	if p.Sysctl == "" {
		return
	}
	var on []string
	for _, k := range lockupPanics {
		raw, err := os.ReadFile(filepath.Join(p.Sysctl, k))
		if v := strings.TrimSpace(string(raw)); err == nil && v != "" && v != "0" {
			on = append(on, k)
		}
	}
	if len(on) == 0 {
		return
	}
	raw, _ := os.ReadFile(p.Backend)
	if b := strings.TrimSpace(string(raw)); b != "" && b != "(null)" {
		logf("lockup detectors: %s on, pstore's %s keeps the panic", strings.Join(on, ", "), b)
		return
	}
	for _, k := range on {
		if err := os.WriteFile(filepath.Join(p.Sysctl, k), []byte("0\n"), 0o644); err != nil {
			logf("lockup detectors: %v", err)
		}
	}
	logf("lockup detectors: no pstore backend, %s set to 0: a lockup only warns", strings.Join(on, ", "))
}

// keepFiles writes the files into dir, each whole, then RestartFile: a
// directory without it was cut short and is written again.
func keepFiles(dir string, names []string, data map[string][]byte, last *Restart) error {
	for _, n := range names {
		if err := statefile.Write(filepath.Join(dir, n), data[n], 0o600); err != nil {
			return err
		}
	}
	last.Files = slices.Clone(names)
	raw, _ := json.MarshalIndent(last, "", "  ")
	return statefile.Write(filepath.Join(dir, RestartFile), append(raw, '\n'), 0o600)
}

// Kept lists the boots' directories in Dir under stateDir, newest first;
// none while the crash store is locked.
func Kept(stateDir string) []string {
	if Locked(stateDir) {
		return nil
	}
	ents, _ := os.ReadDir(filepath.Join(stateDir, Dir))
	type kept struct {
		name string
		t    time.Time
	}
	var ks []kept
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		var r Restart
		raw, err := os.ReadFile(filepath.Join(stateDir, Dir, e.Name(), RestartFile))
		if err == nil {
			_ = json.Unmarshal(raw, &r)
		}
		ks = append(ks, kept{e.Name(), r.Found})
	}
	sort.SliceStable(ks, func(i, j int) bool { return ks[i].t.After(ks[j].t) })
	out := make([]string, len(ks))
	for i, k := range ks {
		out[i] = k.name
	}
	return out
}

func prune(dir string, logf func(string, ...any)) {
	kept := Kept(filepath.Dir(dir))
	for _, name := range kept[min(len(kept), Keep):] {
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			logf("pstore: %v", err)
		}
	}
}

// Headline is the line a restart is told by: the kernel's own where it
// left one (a panic's, a lockup detector's), else the reason in words.
func (r Restart) Headline() string {
	switch {
	case r.Summary != "":
		return r.Summary
	case r.Reason == Normal && r.Instead == ShutdownPowerOff && r.Pon != nil:
		return "shut down to restart, but the phone powered off and was started again by " + r.Pon.startedBy()
	case r.Reason == Normal && r.Instead == ShutdownRestart:
		return "shut down to power off, but the phone restarted: the PMIC reset it"
	case r.Reason == Normal:
		return "shut down as it should"
	case r.Reason == Panic:
		return "a kernel panic"
	case r.Reason == Watchdog && r.Watchdog != "":
		return "reset by the watchdog " + r.Watchdog
	case r.Reason == Watchdog:
		return "a watchdog's reset"
	case r.Reason == Reset && r.Cause != "" && len(r.Files) == 0:
		return "reset without a shutdown, by " + cmp.Or(causeWords[r.Cause], r.Cause) + "; the memory was not kept"
	case r.Reason == Reset && r.Cause != "":
		return "reset without a shutdown, by " + cmp.Or(causeWords[r.Cause], r.Cause)
	case r.Reason == Reset:
		return "reset without a shutdown, cause unknown: the power key held, or a watchdog that left no record"
	case r.Reason == PowerLoss && r.Cause != "":
		return "a power loss: " + cmp.Or(causeWords[r.Cause], r.Cause)
	case r.Reason == PowerLoss:
		return "a power loss, or a reset that did not keep the memory"
	}
	return r.Reason
}

// AskedWords tells the shutdown asked and, where the PMIC proves
// otherwise, what came instead ("shut down to restart; instead:
// power-off"); "" where it is not known.
func (r Restart) AskedWords() string {
	if r.Asked == "" {
		return ""
	}
	s := "shut down to " + strings.ReplaceAll(r.Asked, "-", " ")
	if r.Instead != "" {
		s += "; instead: " + r.Instead
	}
	return s
}

// causeWords tell the causes in Headline.
var causeWords = map[string]string{
	CausePowerKey:     "the power key held to the PMIC's reset",
	CausePSHold:       "the SoC (PS_HOLD): its watchdog, the firmware or a restart that skipped the shutdown",
	CausePMICWatchdog: "the PMIC's watchdog",
	CauseUnderVoltage: "the PMIC's under-voltage lockout (the battery ran out or was disconnected)",
	CauseSMPL:         "a sudden momentary power loss, after which the PMIC turned the phone on again",
}

// Text tells a bug report's reader how the boot before rec's ended:
// Headline first, then that boot and what pstore kept of it, a panic's
// record first, by the names the files have under dir (where the report
// puts Dir's boots) and where they are on the phone (under stateDir).
func Text(rec Record, dir, stateDir string) string {
	last := rec.Last
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\nhow the boot before ended: %s", last.Headline(), last.Reason)
	if last.Watchdog != "" {
		fmt.Fprintf(&b, " (reset by %s)", last.Watchdog)
	}
	if last.Cause != "" {
		fmt.Fprintf(&b, " (cause: %s)", last.Cause)
	}
	if last.Asked != "" {
		fmt.Fprintf(&b, " (%s)", last.AskedWords())
	}
	fmt.Fprintf(&b, "\nthat boot: %s\nread at the start of boot %s, %s\n", cmp.Or(last.Boot, "not recorded"), rec.Boot, last.Found.Format(time.RFC3339))
	if last.Pon != nil {
		fmt.Fprintf(&b, "the PMIC's reasons: %s\n", last.Pon)
	}
	if len(last.Files) == 0 {
		b.WriteString("pstore kept nothing of it\n")
		return b.String()
	}
	fmt.Fprintf(&b, "what pstore kept of it (on the phone in %s):\n", filepath.Join(stateDir, Dir, last.Dir))
	files := slices.Clone(last.Files)
	rank := func(n string) int {
		switch {
		case strings.HasPrefix(n, "dmesg-"):
			return 0
		case strings.HasPrefix(n, "console-"):
			return 1
		}
		return 2
	}
	slices.SortStableFunc(files, func(a, b string) int { return cmp.Compare(rank(a), rank(b)) })
	for _, f := range files {
		fmt.Fprintf(&b, "  %s\n", path.Join(dir, last.Dir, f))
	}
	return b.String()
}
