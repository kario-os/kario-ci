package shell

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// What the steps unit-watchdog and unit-hang read of a unit.
const watchProps = "LoadState,ActiveState,SubState,Result,MainPID,InvocationID,NRestarts,TriggeredBy,ConditionResult," +
	"WatchdogUSec,WatchdogTimestampMonotonic,ExecMainStartTimestampMonotonic,TimeoutAbortUSec,RestartUSec"

// unitPoll is how often a step waiting on systemd asks it again; journalWait
// how long unit-hang waits for the journal to have the lines it looks for.
var (
	unitPoll    = time.Second
	journalWait = 15 * time.Second
)

// unitSignal signals a unit's process (tests stand in for it).
var unitSignal = syscall.Kill

// monoNow is the monotonic clock, which systemd's ...TimestampMonotonic and
// the journal's __MONOTONIC_TIMESTAMP count (tests stand in for it).
var monoNow = func() time.Duration {
	var ts unix.Timespec
	if unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts) != nil {
		return 0
	}
	return time.Duration(ts.Nano())
}

// unitJournal is this boot's journal of a unit in journalctl's JSON: its
// processes' lines and systemd's about it (tests stand in for it).
var unitJournal = func(unit string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "journalctl", "--no-pager", "-q", "-b", "-o", "json", "-u", unit).Output()
}

// systemdJournal is this boot's lines of systemd's own (PID 1), their
// messages only (tests stand in for it).
var systemdJournal = func() ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "journalctl", "--no-pager", "-q", "-b", "-o", "cat", "_PID=1").Output()
}

// unitShow is what systemctl show printed of a unit, by property.
type unitShow map[string]string

func showUnit(unit string) (unitShow, error) {
	out, said, err := systemctl("show", "-p", watchProps, unit)
	if off := systemctlOff(out, said, err, "LoadState="); off != "" {
		return nil, errors.New(unit + ": " + off)
	}
	u := unitShow(unitProps(out))
	if u["LoadState"] != "loaded" {
		return nil, fmt.Errorf("%s: systemd has no such unit (LoadState=%s)", unit, u["LoadState"])
	}
	return u, nil
}

func (u unitShow) pid() int {
	n, _ := strconv.Atoi(u["MainPID"])
	return n
}

func (u unitShow) restarts() int {
	n, _ := strconv.Atoi(u["NRestarts"])
	return n
}

func (u unitShow) running() bool {
	return u["ActiveState"] == "active" && u["SubState"] == "running" && u.pid() > 0
}

// mono is a ...TimestampMonotonic property (microseconds).
func (u unitShow) mono(name string) time.Duration {
	us, _ := strconv.ParseInt(u[name], 10, 64)
	return time.Duration(us) * time.Microsecond
}

// span is a ...USec property, which systemctl prints as a time span ("1min").
func (u unitShow) span(name string) time.Duration {
	d, _ := parseTimespan(u[name])
	return d
}

func (u unitShow) state() string {
	return fmt.Sprintf("%s/%s, Result=%s", u["ActiveState"], u["SubState"], u["Result"])
}

var spanUnits = map[string]time.Duration{"us": time.Microsecond, "usec": time.Microsecond, "ms": time.Millisecond,
	"msec": time.Millisecond, "s": time.Second, "sec": time.Second, "second": time.Second, "seconds": time.Second,
	"m": time.Minute, "min": time.Minute, "minute": time.Minute, "minutes": time.Minute, "h": time.Hour, "hr": time.Hour,
	"hour": time.Hour, "hours": time.Hour, "d": 24 * time.Hour, "day": 24 * time.Hour, "days": 24 * time.Hour,
	"w": 7 * 24 * time.Hour, "week": 7 * 24 * time.Hour, "weeks": 7 * 24 * time.Hour}

// parseTimespan reads a time span as systemd prints one ("1min 30s",
// "500ms", "0") or a unit file has one with units ("1min30s", "60sec");
// "infinity" is none.
func parseTimespan(s string) (time.Duration, error) {
	rest := strings.TrimSpace(s)
	switch rest {
	case "":
		return 0, errors.New("no time span")
	case "0":
		return 0, nil
	}
	var d time.Duration
	for rest != "" {
		i := strings.IndexFunc(rest, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
		if i <= 0 {
			return 0, fmt.Errorf("time span %q", s)
		}
		n, err := strconv.ParseFloat(rest[:i], 64)
		rest = rest[i:]
		j := strings.IndexFunc(rest, func(r rune) bool { return r == ' ' || r >= '0' && r <= '9' })
		if j < 0 {
			j = len(rest)
		}
		unit, ok := spanUnits[rest[:j]]
		if err != nil || !ok {
			return 0, fmt.Errorf("time span %q", s)
		}
		d += time.Duration(n * float64(unit))
		rest = strings.TrimLeft(rest[j:], " ")
	}
	return d, nil
}

// unitFileWatchdog is the WatchdogSec= systemd gives a unit at its next
// start: the last in its unit file and drop-ins (systemctl cat), a bare
// number seconds. Its WatchdogUSec is infinity until a start.
func unitFileWatchdog(unit string) (time.Duration, string, error) {
	out, said, err := systemctl("cat", unit)
	if err != nil {
		return 0, "", fmt.Errorf("systemctl cat %s: %v %s", unit, err, strings.TrimSpace(string(said)))
	}
	v, section := "", ""
	for _, l := range strings.Split(string(out), "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			section = l
		}
		if k, val, ok := strings.Cut(l, "="); ok && section == "[Service]" && strings.TrimSpace(k) == "WatchdogSec" {
			v = strings.TrimSpace(val)
		}
	}
	if v == "" {
		return 0, "", nil
	}
	if n, err := strconv.ParseFloat(v, 64); err == nil {
		return time.Duration(n * float64(time.Second)), v, nil
	}
	d, err := parseTimespan(v)
	if err != nil {
		return 0, v, fmt.Errorf("%s: WatchdogSec=%s in its unit file: %v", unit, v, err)
	}
	return d, v, nil
}

// pollEvery has a waitFor condition ask f at most once every d.
func pollEvery(d time.Duration, f func() bool) func(string) bool {
	var last time.Time
	ok := false
	return func(string) bool {
		if now := time.Now(); now.Sub(last) >= d {
			last, ok = now, f()
		}
		return ok
	}
}

// pidState is the state letter of a process (T: stopped), "" for none.
func pidState(pid int) string {
	raw, _ := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat"))
	s := string(raw)
	if i := strings.LastIndexByte(s, ')'); i >= 0 && i+2 < len(s) {
		return s[i+2 : i+3]
	}
	return ""
}

// serviceWatchdogsOn: systemd acts on the services' watchdogs
// (systemd.service_watchdogs=0 on the kernel command line has it only log).
func serviceWatchdogsOn() error {
	out, said, err := systemctl("show", "-p", "ServiceWatchdogs")
	if off := systemctlOff(out, said, err, "ServiceWatchdogs="); off != "" {
		return errors.New(off)
	}
	if v := unitProps(out)["ServiceWatchdogs"]; v != "yes" {
		return fmt.Errorf("systemd does not act on the services' watchdogs (ServiceWatchdogs=%s)", v)
	}
	return nil
}

// unitClean: no watchdog's result (an automatic restart is counted from
// systemd's journal, unitNotRestarted).
func unitClean(unit string, u unitShow) error {
	if u["Result"] == "watchdog" {
		return fmt.Errorf("%s: Result=watchdog: its watchdog ended it", unit)
	}
	return nil
}

// restartsScheduled counts systemd's automatic restarts of each unit in
// this boot: a crash's and a watchdog's each log "<unit>: Scheduled
// restart job", which stays where NRestarts is counted from naught again
// (RESTART_RESET=1: telephonyd, nfcd and the Shell, once they ran steadily
// for a minute).
func restartsScheduled() (map[string]int, error) {
	out, err := systemdJournal()
	switch {
	case err != nil:
		return nil, fmt.Errorf("journalctl: %w", err)
	case len(bytes.TrimSpace(out)) == 0:
		return nil, errors.New("journalctl has no line of systemd's in this boot")
	}
	n := map[string]int{}
	for _, l := range strings.Split(string(out), "\n") {
		if unit, msg, ok := strings.Cut(l, ": "); ok && strings.HasPrefix(msg, "Scheduled restart job") {
			n[unit]++
		}
	}
	return n, nil
}

// unitNotRestarted: systemd started the unit again in this boot only after
// this run's unit-hangs (scheduled: restartsScheduled).
func (r *Runner) unitNotRestarted(unit string, u unitShow, scheduled map[string]int) error {
	if n, hung := scheduled[unit], r.hung[unit]; n > hung {
		return fmt.Errorf("%s: systemd started it again in this boot: %d \"Scheduled restart job\" in its journal, %d of them a unit-hang's (NRestarts=%d, %s)",
			unit, n, hung, u.restarts(), u.state())
	}
	return nil
}

// unitWatched is a running unit's: a watchdog of a minute at least, and
// clean.
func unitWatched(unit string, u unitShow) error {
	if u.span("WatchdogUSec") < time.Minute {
		return fmt.Errorf("%s: WatchdogUSec=%s, not a watchdog of a minute", unit, u["WatchdogUSec"])
	}
	return unitClean(unit, u)
}

// unitFileWatched is a stopped unit's: its unit file's watchdog of a
// minute at least, and clean.
func unitFileWatched(unit string, u unitShow) (string, time.Duration, error) {
	w, v, err := unitFileWatchdog(unit)
	switch {
	case err != nil:
		return v, 0, err
	case w < time.Minute:
		return v, 0, fmt.Errorf("%s: WatchdogSec=%s in its unit file, not a watchdog of a minute (%s)", unit, cmp.Or(v, "unset"), u.state())
	}
	return v, w, unitClean(unit, u)
}

func stopUnit(unit string) error {
	if _, said, err := systemctl("stop", unit); err != nil {
		return fmt.Errorf("systemctl stop %s: %v %s", unit, err, strings.TrimSpace(string(said)))
	}
	u, err := showUnit(unit)
	if err == nil && u["ActiveState"] != "inactive" {
		err = fmt.Errorf("%s is %s after a stop", unit, u.state())
	}
	return err
}

// unitWatchdogStep is the step unit-watchdog running|socket|off <unit>...:
// systemd's watchdog of system services (docs/17 §5.6). A unit that does
// not pet is ended a watchdog after it started and started again a second
// later, so one up a watchdog and a beat (a quarter) and still the same
// process with no restart pets. systemd's journal has every restart in
// the boot: once the units are watched, it is read for all of them.
func (r *Runner) unitWatchdogStep(arg string) (err error) {
	f := strings.Fields(arg)
	if len(f) < 2 || !slices.Contains([]string{"running", "socket", "off"}, f[0]) {
		return errors.New("usage: unit-watchdog running|socket|off <unit>...")
	}
	how, units := f[0], f[1:]
	if err := serviceWatchdogsOn(); err != nil {
		return err
	}
	if how == "off" {
		scheduled, err := restartsScheduled()
		if err != nil {
			return err
		}
		for _, unit := range units {
			if err := r.unitKeptOff(unit, scheduled); err != nil {
				return err
			}
		}
		return nil
	}
	var started []string
	defer func() {
		for _, unit := range started {
			if serr := stopUnit(unit); serr != nil && err == nil {
				err = serr
			}
		}
	}()
	var longest time.Duration
	for _, unit := range units {
		u, err := showUnit(unit)
		if err != nil {
			return err
		}
		if u.running() {
			if err := unitWatched(unit, u); err != nil {
				return err
			}
			longest = max(longest, u.span("WatchdogUSec"))
			continue
		}
		if how == "running" || !strings.Contains(u["TriggeredBy"], ".socket") {
			return fmt.Errorf("%s is not running (%s; TriggeredBy=%s)", unit, u.state(), u["TriggeredBy"])
		}
		_, w, err := unitFileWatched(unit, u)
		if err != nil {
			return err
		}
		longest = max(longest, w)
		if _, said, err := systemctl("start", unit); err != nil {
			return fmt.Errorf("systemctl start %s: %v %s", unit, err, strings.TrimSpace(string(said)))
		}
		started = append(started, unit)
	}
	first, now := map[string]unitShow{}, map[string]unitShow{}
	var bad error
	_, ok := r.waitFor(pollEvery(unitPoll, func() bool {
		ready := true
		for _, unit := range units {
			u, err := showUnit(unit)
			if err == nil {
				err = unitWatched(unit, u)
			}
			if err == nil && !u.running() {
				err = fmt.Errorf("%s is not running (%s)", unit, u.state())
			}
			if was := first[unit]; err == nil && was != nil && (u.pid() != was.pid() || u["InvocationID"] != was["InvocationID"]) {
				err = fmt.Errorf("%s: process %d became %d", unit, was.pid(), u.pid())
			}
			if err != nil {
				bad = err
				return true
			}
			if first[unit] == nil {
				first[unit] = u
			}
			now[unit] = u
			w := u.span("WatchdogUSec")
			ready = ready && monoNow()-u.mono("ExecMainStartTimestampMonotonic") >= w+w/4
		}
		return ready
	}), int((longest*5/4+30*time.Second)/time.Millisecond))
	switch {
	case bad != nil:
		return bad
	case !ok:
		return fmt.Errorf("unit-watchdog: not all of %s up a watchdog and a beat yet", strings.Join(units, " "))
	}
	scheduled, err := restartsScheduled()
	if err != nil {
		return err
	}
	at := monoNow()
	for _, unit := range units {
		u := now[unit]
		if err := r.unitNotRestarted(unit, u, scheduled); err != nil {
			return err
		}
		w, start, pet := u.span("WatchdogUSec"), u.mono("ExecMainStartTimestampMonotonic"), u.mono("WatchdogTimestampMonotonic")
		if pet-start < w/2 {
			return fmt.Errorf("%s: its last pet came %s after its start, %s ago: it does not pet", unit, pet-start, at-pet)
		}
		how := ""
		if n := scheduled[unit]; n > 0 {
			how = fmt.Sprintf("; %d \"Scheduled restart job\" in this boot, each a unit-hang's", n)
		}
		if slices.Contains(started, unit) {
			how += "; started here (socket-activated), stopped again"
		}
		fmt.Fprintf(r.Out, "PHONE-WATCHDOG %s: WatchdogUSec=%s NRestarts=%d Result=%s; up %s (process %d), its last pet %s ago, %s after its start%s\n",
			unit, u["WatchdogUSec"], u.restarts(), u["Result"], (at - start).Round(time.Second), u.pid(),
			(at - pet).Round(100*time.Millisecond), (pet - start).Round(time.Second), how)
	}
	return nil
}

// unitKeptOff: the unit's condition keeps it off in this boot (a start
// leaves it inactive, ConditionResult=no); its unit file sets its watchdog
// all the same.
func (r *Runner) unitKeptOff(unit string, scheduled map[string]int) error {
	u, err := showUnit(unit)
	if err != nil {
		return err
	}
	if u["ActiveState"] != "inactive" {
		return fmt.Errorf("%s runs in this boot (%s): not kept off", unit, u.state())
	}
	v, _, err := unitFileWatched(unit, u)
	if err != nil {
		return err
	}
	if err := r.unitNotRestarted(unit, u, scheduled); err != nil {
		return err
	}
	if _, said, err := systemctl("start", unit); err != nil {
		return fmt.Errorf("systemctl start %s: %v %s", unit, err, strings.TrimSpace(string(said)))
	}
	if u, err = showUnit(unit); err != nil {
		return err
	}
	if u["ActiveState"] != "inactive" || u["ConditionResult"] != "no" {
		return errors.Join(fmt.Errorf("%s started (%s, ConditionResult=%s): its condition does not keep it off",
			unit, u.state(), u["ConditionResult"]), stopUnit(unit))
	}
	fmt.Fprintf(r.Out, "PHONE-WATCHDOG %s: WatchdogSec=%s in its unit file, NRestarts=%d Result=%s; kept off in this boot by its condition (a start left it %s, ConditionResult=no)\n",
		unit, v, u.restarts(), u["Result"], u["ActiveState"])
	return nil
}

// journalEntry is a journal line: when (monotonic), whose, what.
type journalEntry struct {
	at  time.Duration
	pid int
	msg string
}

func journalLines(out []byte) []journalEntry {
	var es []journalEntry
	for _, raw := range strings.Split(string(out), "\n") {
		var e struct {
			Mono    string          `json:"__MONOTONIC_TIMESTAMP"`
			PID     string          `json:"_PID"`
			Message json.RawMessage `json:"MESSAGE"`
		}
		if json.Unmarshal([]byte(raw), &e) != nil {
			continue
		}
		us, _ := strconv.ParseInt(e.Mono, 10, 64)
		pid, _ := strconv.Atoi(e.PID)
		es = append(es, journalEntry{time.Duration(us) * time.Microsecond, pid, journalText(e.Message)})
	}
	return es
}

var goroutineLine = regexp.MustCompile(`^goroutine [0-9]+ `)

// abortStatus is how systemd says a main process the SIGABRT itself ended
// (no handler; dumped where the kernel wrote a core).
var abortStatus = regexp.MustCompile(`code=(killed|dumped), status=6/ABRT`)

// hangJournal is what the journal has of a stopped process's end: systemd's
// lines about it (watchdog, the exit, the result, the restart) and the
// process's own (Go's SIGABRT dump).
type hangJournal struct {
	timeout, exited, failed, scheduled *journalEntry
	abort, sdwatch                     bool
	goroutines                         int
}

func readHang(es []journalEntry, since time.Duration, pid int) hangJournal {
	var j hangJournal
	for i := range es {
		e := &es[i]
		switch {
		case e.at < since:
		case e.pid == pid:
			j.abort = j.abort || strings.HasPrefix(e.msg, "SIGABRT: abort")
			j.sdwatch = j.sdwatch || strings.Contains(e.msg, "/sdwatch.")
			if goroutineLine.MatchString(e.msg) {
				j.goroutines++
			}
		case e.pid != 1:
		case j.timeout == nil && strings.Contains(e.msg, "Watchdog timeout"):
			j.timeout = e
		case j.timeout != nil && j.exited == nil && strings.Contains(e.msg, "Main process exited"):
			j.exited = e
		case j.timeout != nil && j.failed == nil && strings.Contains(e.msg, "Failed with result 'watchdog'"):
			j.failed = e
		case j.timeout != nil && j.scheduled == nil && strings.Contains(e.msg, "Scheduled restart job"):
			j.scheduled = e
		}
	}
	return j
}

func (j hangJournal) complete(stacks bool) bool {
	return j.timeout != nil && j.exited != nil && j.failed != nil && j.scheduled != nil && (j.abort || !stacks)
}

// coreSetup is what the kernel goes by when it dumps a process's core
// (core(5)): kernel.core_pattern and core_uses_pid, and of the process its
// core limit, working directory, name (%e) and file system uid, whose the
// file would be.
type coreSetup struct {
	pattern, usesPID, soft, hard, dir, comm, uid string
}

func readCoreSetup(pid int) coreSetup {
	read := func(name string) string {
		raw, _ := os.ReadFile(filepath.Join(procRoot, name))
		return strings.TrimSuffix(string(raw), "\n")
	}
	p := strconv.Itoa(pid)
	c := coreSetup{pattern: read("sys/kernel/core_pattern"), usesPID: cmp.Or(read("sys/kernel/core_uses_pid"), "?"),
		comm: read(p + "/comm"), soft: "?", hard: "?", uid: "?"}
	c.dir, _ = os.Readlink(filepath.Join(procRoot, p, "cwd"))
	for _, l := range strings.Split(read(p+"/limits"), "\n") {
		if rest, ok := strings.CutPrefix(l, "Max core file size"); ok {
			if f := strings.Fields(rest); len(f) >= 2 {
				c.soft, c.hard = f[0], f[1]
			}
		}
	}
	for _, l := range strings.Split(read(p+"/status"), "\n") {
		if rest, ok := strings.CutPrefix(l, "Uid:"); ok {
			if f := strings.Fields(rest); len(f) == 4 {
				c.uid = f[3]
			}
		}
	}
	return c
}

// glob is where the kernel would have written the process's core, the
// specifiers this cannot know (%t, %h, a thread's id...) matching
// anything; "" where the core goes to a program (|) or a socket (@), or
// the pattern is relative to a working directory not known.
func (c coreSetup) glob(pid int) string {
	if c.pattern == "" || c.pattern[0] == '|' || c.pattern[0] == '@' {
		return ""
	}
	var b strings.Builder
	pidIn := false
	for i := 0; i < len(c.pattern); i++ {
		if c.pattern[i] != '%' || i+1 == len(c.pattern) {
			b.WriteByte(c.pattern[i])
			continue
		}
		i++
		switch c.pattern[i] {
		case '%':
			b.WriteByte('%')
		case 'p', 'P':
			pidIn = pidIn || c.pattern[i] == 'p'
			b.WriteString(strconv.Itoa(pid))
		case 's':
			b.WriteString(strconv.Itoa(int(syscall.SIGABRT)))
		case 'e':
			b.WriteString(c.comm)
		default:
			b.WriteByte('*')
		}
	}
	if !pidIn && c.usesPID == "1" {
		fmt.Fprintf(&b, ".%d", pid)
	}
	g := b.String()
	switch {
	case filepath.IsAbs(g):
		return g
	case c.dir == "":
		return ""
	}
	return filepath.Join(c.dir, g)
}

// dirState is a directory as the kernel writing a core there finds it:
// its file system read-write or not, its owner and mode.
func dirState(dir string) string {
	var fs unix.Statfs_t
	fi, err := os.Stat(dir)
	if dir == "" || err != nil || unix.Statfs(dir, &fs) != nil {
		return cmp.Or(dir, "a working directory not known") + " (not seen from here)"
	}
	rw := "read-write"
	if fs.Flags&unix.ST_RDONLY != 0 {
		rw = "read-only"
	}
	owner := "?"
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		owner = strconv.FormatUint(uint64(st.Uid), 10)
	}
	return fmt.Sprintf("%s (%s, uid %s's, %04o)", dir, rw, owner, fi.Mode().Perm())
}

// coreLeft: no core file of the hung process (pid, stopped at since) is
// where the kernel would have written it; one that is, is removed and
// fails the step. It says where it looked and what the kernel went by.
func (c coreSetup) coreLeft(unit string, pid int, since time.Time) (string, error) {
	setup := fmt.Sprintf("process %d (fsuid %s, core limit %s, hard %s) in %s; core_pattern %q, core_uses_pid %s",
		pid, c.uid, c.soft, c.hard, dirState(c.dir), c.pattern, c.usesPID)
	g := c.glob(pid)
	switch {
	case strings.HasPrefix(c.pattern, "|"):
		prog, _, _ := strings.Cut(strings.TrimSpace(c.pattern[1:]), " ")
		return setup + ": piped to " + prog + ", no file looked for", nil
	case strings.HasPrefix(c.pattern, "@"):
		return setup + ": sent to a socket, no file looked for", nil
	case g == "":
		return setup + ": no file looked for", nil
	}
	files, _ := filepath.Glob(g)
	var left []string
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && fi.Mode().IsRegular() && !fi.ModTime().Before(since) {
			gone := "removed"
			if err := os.Remove(f); err != nil {
				gone = "not removed: " + err.Error()
			}
			left = append(left, fmt.Sprintf("%s (%d bytes, %s)", f, fi.Size(), gone))
		}
	}
	if len(left) > 0 {
		return "", fmt.Errorf("%s: the watchdog's abort left a core file, %s; %s", unit, strings.Join(left, ", "), setup)
	}
	return setup + ": no file at " + g, nil
}

// unitHang is the step unit-hang <unit> [nostacks]: its main process
// stopped (SIGSTOP) pets no more; systemd's watchdog ends it a watchdog
// after its last pet (SIGABRT, with SIGCONT: Go writes every goroutine's
// stack to the journal and exits; nostacks: a program with no handler for
// it, telephonyd's C++, writes nothing and the signal ends it) and starts
// the next one a RestartSec after it ended, which pets. NRestarts, naught
// before, is counted from naught again (reset-failed). The abort leaves no
// core file where the kernel would have written it (docs/17 §5.6).
func (r *Runner) unitHang(arg string) (err error) {
	f := strings.Fields(arg)
	if len(f) < 1 || len(f) > 2 || len(f) == 2 && f[1] != "nostacks" {
		return errors.New("usage: unit-hang <unit> [nostacks]")
	}
	unit, stacks := f[0], len(f) == 1
	r.unitBack = 0
	if err := serviceWatchdogsOn(); err != nil {
		return err
	}
	u, err := showUnit(unit)
	if err != nil {
		return err
	}
	w, abort, restart := u.span("WatchdogUSec"), u.span("TimeoutAbortUSec"), u.span("RestartUSec")
	switch {
	case !u.running():
		return fmt.Errorf("%s is not running (%s)", unit, u.state())
	case w <= 0:
		return fmt.Errorf("%s has no watchdog (WatchdogUSec=%s)", unit, u["WatchdogUSec"])
	case u.restarts() != 0:
		return fmt.Errorf("%s: NRestarts=%d before the hang: it would not be left as it was", unit, u.restarts())
	}
	old, restarts := u.pid(), u.restarts()
	core := readCoreSetup(old)
	// A file's times lag the clock by up to a tick.
	since := time.Now().Add(-time.Second)
	if err := unitSignal(old, syscall.SIGSTOP); err != nil {
		return fmt.Errorf("%s (process %d): %w", unit, old, err)
	}
	defer func() {
		if err != nil && pidState(old) == "T" {
			_ = unitSignal(old, syscall.SIGCONT)
		}
	}()
	// selftest-boot.sh counts this watchdog timeout as one a case caused,
	// unit-watchdog the restart after it.
	fmt.Fprintf(r.Out, "PHONE-WATCHDOG-HUNG: %s %s\n", unit, u["InvocationID"])
	if r.hung == nil {
		r.hung = map[string]int{}
	}
	r.hung[unit]++
	if _, ok := r.waitFor(func(string) bool { return pidState(old) == "T" }, 2000); !ok {
		return fmt.Errorf("%s (process %d) did not stop: state %q", unit, old, pidState(old))
	}
	stopped := monoNow()
	if u, err = showUnit(unit); err != nil {
		return err
	}
	lastPet := u.mono("WatchdogTimestampMonotonic")
	next := u
	if _, ok := r.waitFor(pollEvery(unitPoll, func() bool {
		if n, err := showUnit(unit); err == nil {
			next = n
		}
		return next.running() && next.pid() != old
	}), int((w+abort+restart+w/2)/time.Millisecond)); !ok {
		return fmt.Errorf("%s (process %d, stopped) was not ended and started again: %s", unit, old, next.state())
	}
	if _, ok := r.waitFor(pollEvery(unitPoll, func() bool {
		if n, err := showUnit(unit); err == nil {
			next = n
		}
		return next.pid() != old && next.mono("WatchdogTimestampMonotonic")-next.mono("ExecMainStartTimestampMonotonic") >= time.Second
	}), int(w/2/time.Millisecond)); !ok {
		return fmt.Errorf("%s: the next process (%d, %s) has not petted", unit, next.pid(), next.state())
	}
	var j hangJournal
	var jerr error
	r.waitFor(pollEvery(unitPoll, func() bool {
		var out []byte
		if out, jerr = unitJournal(unit); jerr == nil {
			j = readHang(journalLines(out), stopped, old)
		}
		return j.complete(stacks)
	}), int(journalWait/time.Millisecond))
	switch {
	case jerr != nil:
		return fmt.Errorf("%s: journalctl: %w", unit, jerr)
	case j.timeout == nil:
		return fmt.Errorf("%s: no \"Watchdog timeout\" of systemd's in its journal after the stop", unit)
	case j.timeout.at-lastPet < w-time.Second || j.timeout.at-lastPet > w+10*time.Second:
		return fmt.Errorf("%s: %q came %s after its last pet, not a watchdog (%s)", unit, j.timeout.msg, j.timeout.at-lastPet, w)
	case stacks && (!j.abort || j.goroutines < 2 || !j.sdwatch):
		return fmt.Errorf("%s: its journal has no SIGABRT dump of every goroutine (SIGABRT: abort %v, %d goroutines, sdwatch's %v)",
			unit, j.abort, j.goroutines, j.sdwatch)
	case j.exited == nil || j.exited.at-j.timeout.at > abort+5*time.Second:
		return fmt.Errorf("%s: no \"Main process exited\" within TimeoutAbortSec (%s) of the timeout", unit, abort)
	case !stacks && !abortStatus.MatchString(j.exited.msg):
		return fmt.Errorf("%s: %q: the SIGABRT did not end it (status=6/ABRT)", unit, j.exited.msg)
	case j.failed == nil:
		return fmt.Errorf("%s: no \"Failed with result 'watchdog'\"", unit)
	case j.scheduled == nil || j.scheduled.at-j.failed.at < restart/2 || j.scheduled.at-j.failed.at > restart+5*time.Second:
		return fmt.Errorf("%s: its restart was not scheduled a RestartSec (%s) after it failed", unit, restart)
	case next.restarts() != restarts+1 || next["InvocationID"] == u["InvocationID"] || next["Result"] != "success":
		return fmt.Errorf("%s: after the restart NRestarts=%d (was %d), %s", unit, next.restarts(), restarts, next.state())
	}
	if _, said, err := systemctl("reset-failed", unit); err != nil {
		return fmt.Errorf("systemctl reset-failed %s: %v %s", unit, err, strings.TrimSpace(string(said)))
	}
	after, err := showUnit(unit)
	if err != nil {
		return err
	}
	if !after.running() || after.pid() != next.pid() || after.restarts() != 0 {
		return fmt.Errorf("%s after reset-failed: process %d, NRestarts=%d, %s", unit, after.pid(), after.restarts(), after.state())
	}
	for _, e := range []*journalEntry{j.timeout, j.exited, j.failed, j.scheduled} {
		fmt.Fprintf(r.Out, "  +%5.1fs systemd: %s\n", (e.at - stopped).Seconds(), e.msg)
	}
	how := strings.TrimPrefix(j.exited.msg, unit+": ")
	if stacks {
		how = fmt.Sprintf("SIGABRT: abort, %d goroutines in the journal, sdwatch's among them; %s", j.goroutines, how)
	}
	r.unitBack = next.mono("ExecMainStartTimestampMonotonic")
	fmt.Fprintf(r.Out, "PHONE-WATCHDOG-HANG %s: process %d stopped %s after its last pet; ended %s after that pet "+
		"(%s); restart scheduled %s after it failed; process %d → %d, which pets; NRestarts %d → %d → %d (reset-failed)\n",
		unit, old, (stopped - lastPet).Round(100*time.Millisecond), (j.timeout.at - lastPet).Round(100*time.Millisecond),
		how, (j.scheduled.at - j.failed.at).Round(100*time.Millisecond), old, next.pid(), restarts, next.restarts(), after.restarts())
	none, err := core.coreLeft(unit, old, since)
	if err != nil {
		return err
	}
	fmt.Fprintf(r.Out, "PHONE-WATCHDOG-CORE %s: %s\n", unit, none)
	return nil
}

// unitLog is the step unit-log <unit> <text> [ms]: a line of the unit's
// journal holding text, logged since the last unit-hang's next process
// started (a client of the hung unit back with the next one).
func (r *Runner) unitLog(arg string) error {
	rest, ms := lastNum(strings.TrimSpace(arg), 15000)
	unit, text, _ := strings.Cut(rest, " ")
	if text = strings.TrimSpace(text); unit == "" || text == "" {
		return errors.New("usage: unit-log <unit> <text> [ms]")
	}
	if r.unitBack == 0 {
		return errors.New("unit-log: no unit-hang before it")
	}
	var found journalEntry
	var jerr error
	if _, ok := r.waitFor(pollEvery(unitPoll, func() bool {
		var out []byte
		if out, jerr = unitJournal(unit); jerr != nil {
			return false
		}
		for _, e := range journalLines(out) {
			if e.at >= r.unitBack && strings.Contains(e.msg, text) {
				found = e
				return true
			}
		}
		return false
	}), ms); !ok {
		if jerr != nil {
			return fmt.Errorf("%s: journalctl: %w", unit, jerr)
		}
		return fmt.Errorf("no line %q in %s's journal since the hung unit's next process started", text, unit)
	}
	fmt.Fprintf(r.Out, "PHONE-UNIT-LOG %s: process %d, %.1fs after the hung unit's next process started: %s\n",
		unit, found.pid, (found.at - r.unitBack).Seconds(), found.msg)
	return nil
}
