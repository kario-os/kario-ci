package shell

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// unitSystemd stands in for systemctl, the journal, the monotonic clock and
// the units' processes: each show of a unit is a tick later, and moved
// moves the units on after it.
type unitSystemd struct {
	t         *testing.T
	units     map[string]map[string]string
	files     map[string]string
	clock     time.Duration
	tick      time.Duration
	watchdogs string
	asked     []string
	signals   []string
	journal   []fakeJournalLine
	moved     func()
	verb      func(verb, unit string)
	signal    func(pid int, sig syscall.Signal)
	cwd       string // the hung process's working directory (hangFake)
}

func newUnitSystemd(t *testing.T) *unitSystemd {
	f := &unitSystemd{t: t, units: map[string]map[string]string{}, files: map[string]string{}, clock: 300 * time.Second,
		tick: 2 * time.Second, watchdogs: "yes"}
	oldCtl, oldMono, oldJournal, oldSystemd, oldSignal, oldPoll, oldWait, oldProc := systemctl, monoNow, unitJournal, systemdJournal, unitSignal, unitPoll, journalWait, procRoot
	t.Cleanup(func() {
		systemctl, monoNow, unitJournal, systemdJournal, unitSignal, unitPoll, journalWait, procRoot = oldCtl, oldMono, oldJournal, oldSystemd, oldSignal, oldPoll, oldWait, oldProc
	})
	systemctl, monoNow, unitPoll, journalWait, procRoot = f.systemctl, func() time.Duration { return f.clock }, 0, 300*time.Millisecond, t.TempDir()
	unitJournal = func(unit string) ([]byte, error) {
		var b []byte
		for _, e := range f.journal {
			if e.unit == unit {
				raw, _ := json.Marshal(e.fields)
				b = append(append(b, raw...), '\n')
			}
		}
		return b, nil
	}
	systemdJournal = func() ([]byte, error) {
		var b []byte
		for _, e := range f.journal {
			if e.fields["_PID"] == "1" {
				b = append(append(b, e.fields["MESSAGE"]...), '\n')
			}
		}
		return b, nil
	}
	unitSignal = func(pid int, sig syscall.Signal) error {
		f.signals = append(f.signals, fmt.Sprintf("%d %s", pid, sig))
		if f.signal != nil {
			f.signal(pid, sig)
		}
		return nil
	}
	f.logged("", 0, 1, "systemd 259 running in system mode")
	return f
}

// unitFile is a unit file as systemctl cat prints it, with the watchdog
// the layer's units have.
const unitFile = "# /usr/lib/systemd/system/phone-x.service\n[Unit]\nDescription=WatchdogSec=1s in a description\n\n" +
	"[Service]\nType=notify\nWatchdogSec=60s\nTimeoutAbortSec=10s\n\n[Install]\nWantedBy=multi-user.target\n"

func (f *unitSystemd) systemctl(args ...string) ([]byte, []byte, error) {
	if args[0] == "cat" {
		if s, ok := f.files[args[1]]; ok {
			return []byte(s), nil, nil
		}
		return []byte(unitFile), nil, nil
	}
	if args[0] != "show" {
		f.asked = append(f.asked, strings.Join(args, " "))
		if f.verb != nil {
			f.verb(args[0], args[1])
		}
		return nil, nil, nil
	}
	if args[len(args)-1] == "ServiceWatchdogs" {
		return []byte("ServiceWatchdogs=" + f.watchdogs + "\n"), nil, nil
	}
	if want := []string{"show", "-p", watchProps}; !slices.Equal(args[:3], want) {
		f.t.Errorf("asked systemctl %q", args)
	}
	f.clock += f.tick
	if f.moved != nil {
		f.moved()
	}
	p := f.units[args[3]]
	if p == nil {
		return []byte("LoadState=not-found\nActiveState=inactive\n"), nil, nil
	}
	var b strings.Builder
	for _, k := range strings.Split(watchProps, ",") {
		fmt.Fprintf(&b, "%s=%s\n", k, p[k])
	}
	return []byte(b.String()), nil, nil
}

func (f *unitSystemd) stat(pid int, state string) {
	dir := filepath.Join(procRoot, strconv.Itoa(pid))
	if state == "" {
		_ = os.RemoveAll(dir)
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(strconv.Itoa(pid)+" (phone-x (1)) "+state+" 1 1 1\n"), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// fakeJournalLine is a line journalctl -u unit prints, or, unit "", one
// of systemd's own of no unit.
type fakeJournalLine struct {
	unit   string
	fields map[string]string
}

func (f *unitSystemd) logged(unit string, at time.Duration, pid int, msg string) {
	f.journal = append(f.journal, fakeJournalLine{unit, map[string]string{"__MONOTONIC_TIMESTAMP": usec(at), "_PID": strconv.Itoa(pid), "MESSAGE": msg}})
}

func usec(d time.Duration) string { return strconv.FormatInt(int64(d/time.Microsecond), 10) }

func usecOf(s string) time.Duration {
	n, _ := strconv.ParseInt(s, 10, 64)
	return time.Duration(n) * time.Microsecond
}

// runningUnit is a service systemd started at start, as process pid.
func runningUnit(pid int, start time.Duration) map[string]string {
	return map[string]string{"LoadState": "loaded", "ActiveState": "active", "SubState": "running", "Result": "success",
		"MainPID": strconv.Itoa(pid), "InvocationID": fmt.Sprintf("inv%d", pid), "NRestarts": "0",
		"WatchdogUSec": "1min", "TimeoutAbortUSec": "10s", "RestartUSec": "1s",
		"ExecMainStartTimestampMonotonic": usec(start), "WatchdogTimestampMonotonic": usec(start)}
}

// inactiveUnit is a service systemd has not started in this boot: its
// WatchdogUSec is infinity until a start.
func inactiveUnit(triggeredBy string) map[string]string {
	return map[string]string{"LoadState": "loaded", "ActiveState": "inactive", "SubState": "dead", "Result": "success",
		"MainPID": "0", "NRestarts": "0", "TriggeredBy": triggeredBy, "WatchdogUSec": "infinity", "ConditionResult": "yes"}
}

// pets has a running unit's last pet where sdwatch's comes: 300 ms after
// its start, then on every whole beat of 15 s.
func pets(p map[string]string, clock time.Duration) {
	pet := usecOf(p["ExecMainStartTimestampMonotonic"]) + 300*time.Millisecond
	if beat := clock - clock%(15*time.Second); beat > pet {
		pet = beat
	}
	if pet <= clock {
		p["WatchdogTimestampMonotonic"] = usec(pet)
	}
}

func watchdogRun(t *testing.T, script string) (*Runner, string) {
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run(script)
	return r, out.String()
}

// The system services' watchdogs on the image: each unit's WatchdogUSec, no
// restart and no watchdog's result; a running one up a watchdog and a beat
// and still the same process has petted.
func TestUnitWatchdogRunning(t *testing.T) {
	if !alone(t) {
		return
	}
	units := []string{"phone-displayd.service", "phone-nfcd.service", "phone-pushd.service", "phone-smsd.service", "phone-telephonyd.service"}
	script := "== watched\nunit-watchdog running " + strings.Join(units, " ") + "\n"
	for _, c := range []struct {
		name   string
		change func(f *unitSystemd)
		want   string
	}{
		{"all", nil, ""},
		{"restarted", func(f *unitSystemd) {
			f.units[units[1]]["NRestarts"] = "1"
			f.logged(units[1], 19*time.Second, 1, units[1]+": Scheduled restart job, restart counter is at 1.")
		}, `phone-nfcd.service: systemd started it again in this boot: 1 "Scheduled restart job" in its journal, 0 of them a unit-hang's (NRestarts=1, active/running`},
		{"ended by its watchdog", func(f *unitSystemd) { f.units[units[2]]["Result"] = "watchdog" }, "phone-pushd.service: Result=watchdog"},
		{"no watchdog", func(f *unitSystemd) { f.units[units[0]]["WatchdogUSec"] = "0" }, "phone-displayd.service: WatchdogUSec=0, not a watchdog of a minute"},
		{"short watchdog", func(f *unitSystemd) { f.units[units[0]]["WatchdogUSec"] = "30s" }, "WatchdogUSec=30s, not a watchdog of a minute"},
		{"not running", func(f *unitSystemd) { f.units[units[3]] = inactiveUnit("phone-smsd.socket") }, "phone-smsd.service is not running (inactive/dead"},
		{"not petting", func(f *unitSystemd) { f.moved = func() { f.petAllBut(units[3]) } }, "phone-smsd.service: its last pet came 0s after its start"},
		{"systemd ignores watchdogs", func(f *unitSystemd) { f.watchdogs = "no" }, "systemd does not act on the services' watchdogs (ServiceWatchdogs=no)"},
		{"no such unit", func(f *unitSystemd) { delete(f.units, units[2]) }, "phone-pushd.service: systemd has no such unit"},
		{"restarted meanwhile", func(f *unitSystemd) {
			f.units[units[1]]["ExecMainStartTimestampMonotonic"] = usec(f.clock - 10*time.Second)
			polls := 0
			f.moved = func() {
				f.petAllBut("")
				if polls++; polls == 8 {
					f.units[units[1]]["MainPID"], f.units[units[1]]["InvocationID"] = "999", "inv999"
				}
			}
		}, "phone-nfcd.service: process 2 became 999"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newUnitSystemd(t)
			for i, u := range units {
				f.units[u] = runningUnit(i+1, 20*time.Second)
			}
			f.moved = func() { f.petAllBut("") }
			if c.change != nil {
				c.change(f)
			}
			r, out := watchdogRun(t, script)
			if c.want == "" {
				if got := caseLine(r.Cases); got != "watched PASS" {
					t.Fatalf("%s: %s\n%s", got, r.Cases[0].Message, out)
				}
				for i, u := range units {
					if want := fmt.Sprintf("PHONE-WATCHDOG %s: WatchdogUSec=1min NRestarts=0 Result=success; up ", u); !strings.Contains(out, want) {
						t.Errorf("no %q in\n%s", want, out)
					}
					if want := fmt.Sprintf("(process %d)", i+1); !strings.Contains(out, want) {
						t.Errorf("no %q in\n%s", want, out)
					}
				}
				if len(f.asked) != 0 {
					t.Errorf("asked systemd %q of running units", f.asked)
				}
				return
			}
			if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "watched FAIL" || !strings.Contains(m, c.want) {
				t.Fatalf("%s %q, want %q\n%s", got, m, c.want, out)
			}
		})
	}
}

func (f *unitSystemd) petAllBut(unit string) {
	for name, p := range f.units {
		if name != unit && p["ActiveState"] == "active" {
			pets(p, f.clock)
		}
	}
}

// A socket-activated service no one started, its unit file's watchdog a
// minute, is started, checked once up a watchdog and a beat, and stopped
// again, whether it passed or not; one something started already is
// checked and left running.
func TestUnitWatchdogSocketActivated(t *testing.T) {
	if !alone(t) {
		return
	}
	dropIn := unitFile + "\n# /etc/systemd/system/phone-imed.service.d/50-off.conf\n[Service]\nWatchdogSec=0\n"
	for _, c := range []struct {
		name    string
		file    string
		restart bool
		want    string
	}{
		{"pets", "", false, ""},
		{"seconds as a bare number", "[Service]\nWatchdogSec=90\n", false, ""},
		{"restarted by its watchdog", "", true, `phone-imed.service: systemd started it again in this boot: 1 "Scheduled restart job" in its journal, 0 of them a unit-hang's (NRestarts=1`},
		{"no watchdog in its unit file", "[Unit]\nDescription=x\n[Service]\nType=notify\n[Socket]\nWatchdogSec=60s\n", false,
			"phone-imed.service: WatchdogSec=unset in its unit file, not a watchdog of a minute (inactive/dead, Result=success)"},
		{"a drop-in turns it off", dropIn, false, "phone-imed.service: WatchdogSec=0 in its unit file, not a watchdog of a minute"},
		{"half a minute", "[Service]\nWatchdogSec=30s\n", false, "phone-imed.service: WatchdogSec=30s in its unit file, not a watchdog"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newUnitSystemd(t)
			if c.file != "" {
				f.files["phone-imed.service"] = c.file
			}
			f.units["phone-imed.service"] = inactiveUnit("phone-imed.socket")
			f.units["phone-keystored.service"] = runningUnit(7, 30*time.Second)
			f.units["phone-keystored.service"]["TriggeredBy"] = "phone-keystored.socket"
			var startedAt time.Duration
			f.verb = func(verb, unit string) {
				switch verb {
				case "start":
					startedAt = f.clock
					f.units[unit] = runningUnit(77, f.clock)
					f.units[unit]["TriggeredBy"] = "phone-imed.socket"
				case "stop":
					f.units[unit] = inactiveUnit("phone-imed.socket")
				}
			}
			f.moved = func() {
				f.petAllBut("")
				if p := f.units["phone-imed.service"]; c.restart && p["ActiveState"] == "active" && f.clock-startedAt > time.Minute && p["NRestarts"] == "0" {
					p["NRestarts"], p["Result"] = "1", "success"
					f.logged("phone-imed.service", f.clock, 1, "phone-imed.service: Scheduled restart job, restart counter is at 1.")
				}
			}
			r, out := watchdogRun(t, "== socket\nunit-watchdog socket phone-imed.service phone-keystored.service\n")
			want := []string{"start phone-imed.service", "stop phone-imed.service"}
			if strings.Contains(c.want, "unit file") {
				want = nil
			}
			if !slices.Equal(f.asked, want) {
				t.Errorf("asked systemd %q, want %q", f.asked, want)
			}
			if c.want != "" {
				if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "socket FAIL" || !strings.Contains(m, c.want) {
					t.Fatalf("%s %q, want %q\n%s", got, m, c.want, out)
				}
				return
			}
			if got := caseLine(r.Cases); got != "socket PASS" {
				t.Fatalf("%s: %s\n%s", got, r.Cases[0].Message, out)
			}
			line := func(unit string) string {
				for _, l := range strings.Split(out, "\n") {
					if strings.HasPrefix(l, "PHONE-WATCHDOG "+unit+": ") {
						return l
					}
				}
				return ""
			}
			if l := line("phone-imed.service"); !strings.Contains(l, ": WatchdogUSec=1min NRestarts=0 Result=success; up 1m") ||
				!strings.Contains(l, "(process 77)") || !strings.HasSuffix(l, "; started here (socket-activated), stopped again") {
				t.Errorf("imed's line %q in\n%s", l, out)
			}
			if l := line("phone-keystored.service"); !strings.Contains(l, "(process 7)") || strings.Contains(l, "started here") {
				t.Errorf("keystored's line %q in\n%s", l, out)
			}
		})
	}
}

// A unit its condition keeps off in this boot: a start leaves it inactive
// with ConditionResult=no; one that starts after all is stopped again.
func TestUnitWatchdogOff(t *testing.T) {
	if !alone(t) {
		return
	}
	for _, c := range []struct {
		name      string
		file      string
		starts    bool
		restarted bool
		want      string
	}{
		{"kept off", "", false, false, ""},
		{"starts", "", true, false, "phone-audiod.service started (active/running, Result=success, ConditionResult=yes): its condition does not keep it off"},
		{"no watchdog in its unit file", "[Service]\nType=notify\n", false, false, "phone-audiod.service: WatchdogSec=unset in its unit file, not a watchdog of a minute"},
		{"restarted in this boot", "", false, true,
			`phone-audiod.service: systemd started it again in this boot: 1 "Scheduled restart job" in its journal, 0 of them a unit-hang's (NRestarts=0, inactive/dead`},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newUnitSystemd(t)
			if c.file != "" {
				f.files["phone-audiod.service"] = c.file
			}
			if c.restarted {
				f.logged("phone-audiod.service", 10*time.Second, 1, "phone-audiod.service: Scheduled restart job, restart counter is at 1.")
			}
			f.units["phone-audiod.service"] = inactiveUnit("phone-audiod.socket")
			f.verb = func(verb, unit string) {
				switch {
				case verb == "start" && c.starts:
					f.units[unit] = runningUnit(5, f.clock)
					f.units[unit]["ConditionResult"] = "yes"
				case verb == "start":
					f.units[unit]["ConditionResult"] = "no"
				case verb == "stop":
					f.units[unit] = inactiveUnit("phone-audiod.socket")
				}
			}
			r, out := watchdogRun(t, "== off\nunit-watchdog off phone-audiod.service\n")
			want := []string{"start phone-audiod.service"}
			switch {
			case c.starts:
				want = append(want, "stop phone-audiod.service")
			case c.file != "" || c.restarted:
				want = nil
			}
			if !slices.Equal(f.asked, want) {
				t.Errorf("asked systemd %q, want %q", f.asked, want)
			}
			if c.want != "" {
				if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "off FAIL" || !strings.Contains(m, c.want) {
					t.Fatalf("%s %q, want %q\n%s", got, m, c.want, out)
				}
				return
			}
			if got := caseLine(r.Cases); got != "off PASS" {
				t.Fatalf("%s: %s\n%s", got, r.Cases[0].Message, out)
			}
			if !strings.Contains(out, "PHONE-WATCHDOG phone-audiod.service: WatchdogSec=60s in its unit file, NRestarts=0 Result=success; "+
				"kept off in this boot by its condition (a start left it inactive, ConditionResult=no)\n") {
				t.Errorf("audiod's line:\n%s", out)
			}
		})
	}
}

// hangCase is how the fake systemd and the stopped service behave.
type hangCase struct {
	after   time.Duration // from the last pet to the watchdog timeout
	restart time.Duration // from the failure to the restart
	ends    bool          // systemd ends the stopped process
	stacks  []string      // what it writes to the journal on SIGABRT
	unit    string        // phone-smsd.service if ""
	exit    string        // how its main process exited, Go's exit after the dump if ""
	// back runs as the next process starts at next.
	back func(f *unitSystemd, next time.Duration)
	// Its core limit (soft and hard, "0 0" if ""), core_pattern ("core" if
	// ""), and the core file its end leaves, relative to its working
	// directory (none if "").
	limit, pattern, core string
}

var goStacks = []string{"SIGABRT: abort", "PC=0x47f3c4 m=0 sigcode=0", "",
	"goroutine 1 gp=0x4000002380 m=0 mp=0x5a2b40 [IO wait]:", "internal/poll.(*FD).Accept(0x40000d6000)",
	"goroutine 7 gp=0x4000003500 m=nil [select]:", "github.com/kario-os/kario/sdwatch.watch.func1()",
	"\t/usr/src/debug/phone-fw/kario/sdwatch/sdwatch.go:96 +0x150"}

// hangFake is phone-smsd (or c's unit) running since 100 s and petting,
// which the selftest stops; systemd ends it as c says and starts the next
// one.
func hangFake(t *testing.T, c hangCase) *unitSystemd {
	f := newUnitSystemd(t)
	unit := cmp.Or(c.unit, "phone-smsd.service")
	exit := cmp.Or(c.exit, "code=exited, status=2/INVALIDARGUMENT")
	f.units[unit] = runningUnit(4242, 100*time.Second)
	f.stat(4242, "S")
	f.cwd = t.TempDir()
	comm := strings.TrimSuffix(unit, ".service")
	comm = comm[:min(len(comm), 15)]
	limit := strings.Fields(cmp.Or(c.limit, "0 0"))
	for name, s := range map[string]string{
		"sys/kernel/core_pattern":  cmp.Or(c.pattern, "core") + "\n",
		"sys/kernel/core_uses_pid": "1\n",
		"4242/comm":                comm + "\n",
		"4242/status":              "Name:\t" + comm + "\nUmask:\t0022\nState:\tS (sleeping)\nUid:\t9802\t9802\t9802\t9802\nGid:\t9802\t9802\t9802\t9802\n",
		"4242/limits": fmt.Sprintf("%-26s%-21s%-21s%-10s\n%-26s%-21s%-21s%-10s\n%-26s%-21s%-21s%-10s\n",
			"Limit", "Soft Limit", "Hard Limit", "Units", "Max file size", "unlimited", "unlimited", "bytes",
			"Max core file size", limit[0], limit[1], "bytes"),
	} {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(procRoot, name)), 0o755)
		if err := os.WriteFile(filepath.Join(procRoot, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(f.cwd, filepath.Join(procRoot, "4242", "cwd")); err != nil {
		t.Fatal(err)
	}
	stopped, ended := false, false
	var lastPet time.Duration
	f.signal = func(pid int, sig syscall.Signal) {
		switch sig {
		case syscall.SIGSTOP:
			stopped, lastPet = true, usecOf(f.units[unit]["WatchdogTimestampMonotonic"])
			f.stat(pid, "T")
		case syscall.SIGCONT:
			f.stat(pid, "S")
		}
	}
	f.verb = func(verb, unit string) {
		if verb == "reset-failed" {
			f.units[unit]["NRestarts"] = "0"
		}
	}
	f.moved = func() {
		p := f.units[unit]
		if !stopped || ended {
			pets(p, f.clock)
			return
		}
		timeout := lastPet + c.after + 100*time.Millisecond
		exited := timeout + 300*time.Millisecond
		next := exited + c.restart
		if !c.ends || f.clock < next+100*time.Millisecond {
			return
		}
		ended = true
		f.logged(unit, timeout, 1, unit+": Watchdog timeout (limit 1min)!")
		for i, l := range c.stacks {
			f.logged(unit, timeout+time.Duration(i+1)*time.Millisecond, 4242, l)
		}
		f.logged(unit, exited, 1, unit+": Main process exited, "+exit)
		f.logged(unit, exited, 1, unit+": Failed with result 'watchdog'.")
		f.logged(unit, next, 1, unit+": Scheduled restart job, restart counter is at 1.")
		f.logged(unit, next, 1, "Started "+unit+".")
		if c.core != "" {
			core := c.core
			if !filepath.IsAbs(core) {
				core = filepath.Join(f.cwd, core)
			}
			if err := os.WriteFile(core, make([]byte, 4096), 0o600); err != nil {
				t.Error(err)
			}
		}
		f.stat(4242, "")
		f.units[unit] = runningUnit(4343, next+50*time.Millisecond)
		f.units[unit]["NRestarts"] = "1"
		if c.back != nil {
			c.back(f, next+50*time.Millisecond)
		}
	}
	return f
}

// A service stopped whole pets no more: systemd's watchdog ends it a
// watchdog after its last pet (Go's stacks in the journal) and starts the
// next a RestartSec after it failed, which pets; the selftest leaves its
// restart count as it found it, and a stopped process running again where
// it fails.
func TestUnitHang(t *testing.T) {
	if !alone(t) {
		return
	}
	minute := hangCase{after: time.Minute, restart: time.Second, ends: true, stacks: goStacks}
	for _, c := range []struct {
		name   string
		hang   hangCase
		change func(f *unitSystemd)
		want   string
	}{
		{"ended and restarted", minute, nil, ""},
		{"no stacks", hangCase{after: time.Minute, restart: time.Second, ends: true}, nil,
			"no SIGABRT dump of every goroutine (SIGABRT: abort false, 0 goroutines, sdwatch's false)"},
		{"only the goroutine it stopped in", hangCase{after: time.Minute, restart: time.Second, ends: true, stacks: goStacks[:5]}, nil,
			"(SIGABRT: abort true, 1 goroutines, sdwatch's false)"},
		{"ended too soon", hangCase{after: 20 * time.Second, restart: time.Second, ends: true, stacks: goStacks}, nil,
			"came 20.1s after its last pet, not a watchdog (1m0s)"},
		{"restarted late", hangCase{after: time.Minute, restart: 10 * time.Second, ends: true, stacks: goStacks}, nil,
			"its restart was not scheduled a RestartSec (1s) after it failed"},
		{"restarted before", minute, func(f *unitSystemd) { f.units["phone-smsd.service"]["NRestarts"] = "2" },
			"NRestarts=2 before the hang: it would not be left as it was"},
		{"not running", minute, func(f *unitSystemd) { f.units["phone-smsd.service"] = inactiveUnit("phone-smsd.socket") },
			"phone-smsd.service is not running (inactive/dead"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := hangFake(t, c.hang)
			if c.change != nil {
				c.change(f)
			}
			r, out := watchdogRun(t, "== hang\nunit-hang phone-smsd.service\n")
			if c.want != "" {
				if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "hang FAIL" || !strings.Contains(m, c.want) {
					t.Fatalf("%s %q, want %q\n%s", got, m, c.want, out)
				}
				return
			}
			if got := caseLine(r.Cases); got != "hang PASS" {
				t.Fatalf("%s: %s\n%s", got, r.Cases[0].Message, out)
			}
			if want := []string{"4242 stopped (signal)"}; !slices.Equal(f.signals, want) {
				t.Errorf("signals %q, want %q", f.signals, want)
			}
			if want := []string{"reset-failed phone-smsd.service"}; !slices.Equal(f.asked, want) {
				t.Errorf("asked systemd %q, want %q", f.asked, want)
			}
			for _, want := range []string{
				"PHONE-WATCHDOG-HUNG: phone-smsd.service inv4242\n",
				"systemd: phone-smsd.service: Watchdog timeout (limit 1min)!",
				"PHONE-WATCHDOG-HANG phone-smsd.service: process 4242 stopped ",
				"; ended 1m0.1s after that pet (SIGABRT: abort, 2 goroutines in the journal, sdwatch's among them; " +
					"Main process exited, code=exited, status=2/INVALIDARGUMENT); restart scheduled 1s after it failed; " +
					"process 4242 → 4343, which pets; NRestarts 0 → 1 → 0 (reset-failed)\n",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("no %q in\n%s", want, out)
				}
			}
			if i, j := strings.Index(out, "PHONE-WATCHDOG-HUNG"), strings.Index(out, "Watchdog timeout"); i < 0 || j < i {
				t.Errorf("PHONE-WATCHDOG-HUNG not first:\n%s", out)
			}
		})
	}
}

// A stopped service systemd does not end (its watchdog not acted on) is
// running again once the step gives up.
func TestUnitHangNotEndedRunsAgain(t *testing.T) {
	if !alone(t) {
		return
	}
	f := hangFake(t, hangCase{ends: false})
	p := f.units["phone-smsd.service"]
	p["WatchdogUSec"], p["TimeoutAbortUSec"], p["RestartUSec"] = "1s", "500ms", "100ms"
	r, out := watchdogRun(t, "== hang\nunit-hang phone-smsd.service\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "hang FAIL" || !strings.Contains(m, "phone-smsd.service (process 4242, stopped) was not ended and started again") {
		t.Fatalf("%s %q\n%s", got, m, out)
	}
	if want := []string{"4242 stopped (signal)", "4242 continued"}; !slices.Equal(f.signals, want) {
		t.Errorf("signals %q, want %q", f.signals, want)
	}
	if s := pidState(4242); s != "S" {
		t.Errorf("process 4242 left in state %q", s)
	}
}

// A program that writes no stacks (telephonyd's C++, no handler for
// SIGABRT) is ended by the signal itself: unit-hang's nostacks wants
// SIGABRT's status where Go's dump was, and fails on one ended otherwise
// (systemd's SIGKILL after TimeoutAbortSec, an exit of its own).
func TestUnitHangNoStacks(t *testing.T) {
	if !alone(t) {
		return
	}
	const unit = "phone-telephonyd.service"
	minute := hangCase{after: time.Minute, restart: time.Second, ends: true, unit: unit, exit: "code=killed, status=6/ABRT"}
	with := func(c hangCase, change func(*hangCase)) hangCase {
		change(&c)
		return c
	}
	for _, c := range []struct {
		name string
		hang hangCase
		mode string
		want string
	}{
		{"ended by the SIGABRT", minute, " nostacks", ""},
		{"its core dumped", with(minute, func(c *hangCase) { c.exit = "code=dumped, status=6/ABRT" }), " nostacks", ""},
		{"killed after TimeoutAbortSec", with(minute, func(c *hangCase) { c.exit = "code=killed, status=9/KILL" }), " nostacks",
			`"phone-telephonyd.service: Main process exited, code=killed, status=9/KILL": the SIGABRT did not end it (status=6/ABRT)`},
		{"exited by itself", with(minute, func(c *hangCase) { c.exit = "code=exited, status=1/FAILURE" }), " nostacks",
			"code=exited, status=1/FAILURE\": the SIGABRT did not end it"},
		{"ended too soon", with(minute, func(c *hangCase) { c.after = 20 * time.Second }), " nostacks",
			"came 20.1s after its last pet, not a watchdog (1m0s)"},
		{"restarted late", with(minute, func(c *hangCase) { c.restart = 10 * time.Second }), " nostacks",
			"its restart was not scheduled a RestartSec (1s) after it failed"},
		{"Go's stacks wanted of it", minute, "",
			"no SIGABRT dump of every goroutine (SIGABRT: abort false, 0 goroutines, sdwatch's false)"},
		{"another mode", minute, " stacks", "usage: unit-hang <unit> [nostacks]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := hangFake(t, c.hang)
			r, out := watchdogRun(t, "== hang\nunit-hang "+unit+c.mode+"\n")
			if c.want != "" {
				if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "hang FAIL" || !strings.Contains(m, c.want) {
					t.Fatalf("%s %q, want %q\n%s", got, m, c.want, out)
				}
				return
			}
			if got := caseLine(r.Cases); got != "hang PASS" {
				t.Fatalf("%s: %s\n%s", got, r.Cases[0].Message, out)
			}
			if want := []string{"4242 stopped (signal)"}; !slices.Equal(f.signals, want) {
				t.Errorf("signals %q, want %q", f.signals, want)
			}
			if want := []string{"reset-failed " + unit}; !slices.Equal(f.asked, want) {
				t.Errorf("asked systemd %q, want %q", f.asked, want)
			}
			for _, want := range []string{
				"PHONE-WATCHDOG-HUNG: phone-telephonyd.service inv4242\n",
				"systemd: phone-telephonyd.service: Main process exited, " + c.hang.exit + "\n",
				"PHONE-WATCHDOG-HANG phone-telephonyd.service: process 4242 stopped ",
				"; ended 1m0.1s after that pet (Main process exited, " + c.hang.exit + "); restart scheduled 1s after it failed; " +
					"process 4242 → 4343, which pets; NRestarts 0 → 1 → 0 (reset-failed)\n",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("no %q in\n%s", want, out)
				}
			}
		})
	}
}

// The watchdog's abort leaves no core file (docs/17 §5.6): unit-hang says
// where the kernel would have written one and what it went by, and fails
// on one that is there, which it removes; one from before the hang is not
// the abort's.
func TestUnitHangCore(t *testing.T) {
	if !alone(t) {
		return
	}
	const unit = "phone-telephonyd.service"
	other := t.TempDir()
	for _, c := range []struct {
		name                       string
		limit, pattern, core, exit string
		old                        bool   // a core.4242 from before the hang in its working directory
		want                       string // the end of its PHONE-WATCHDOG-CORE line
		fail                       string // the step's failure
	}{
		{name: "its limit 0", limit: "0 0", exit: "code=killed, status=6/ABRT", want: ": no file at $CWD/core.4242"},
		{name: "dumped where it runs", limit: "unlimited unlimited", core: "core.4242", exit: "code=dumped, status=6/ABRT",
			fail: unit + ": the watchdog's abort left a core file, $CWD/core.4242 (4096 bytes, removed); $SETUP"},
		{name: "a pattern of its own", limit: "unlimited unlimited", pattern: other + "/core.%e.%p.%t",
			core: other + "/core.phone-telephony.4242.1765790000", exit: "code=dumped, status=6/ABRT",
			fail: "left a core file, " + other + "/core.phone-telephony.4242.1765790000 (4096 bytes, removed); "},
		{name: "piped to a program", limit: "unlimited unlimited", pattern: "|/bin/false", exit: "code=killed, status=6/ABRT",
			want: ": piped to /bin/false, no file looked for"},
		{name: "one from before", limit: "0 0", old: true, exit: "code=killed, status=6/ABRT", want: ": no file at $CWD/core.4242"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := hangFake(t, hangCase{after: time.Minute, restart: time.Second, ends: true, unit: unit, exit: c.exit,
				limit: c.limit, pattern: c.pattern, core: c.core})
			old := filepath.Join(f.cwd, "core.4242")
			if c.old {
				if err := os.WriteFile(old, []byte("core"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(old, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour)); err != nil {
					t.Fatal(err)
				}
			}
			dir, err := os.Stat(f.cwd)
			if err != nil {
				t.Fatal(err)
			}
			limit := strings.Fields(c.limit)
			setup := fmt.Sprintf("process 4242 (fsuid 9802, core limit %s, hard %s) in %s (read-write, uid %d's, %04o); "+
				"core_pattern %q, core_uses_pid 1", limit[0], limit[1], f.cwd, os.Getuid(), dir.Mode().Perm(), cmp.Or(c.pattern, "core"))
			expand := func(s string) string { return strings.NewReplacer("$CWD", f.cwd, "$SETUP", setup).Replace(s) }
			r, out := watchdogRun(t, "== hang\nunit-hang "+unit+" nostacks\n")
			if c.fail != "" {
				if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "hang FAIL" || !strings.Contains(m, expand(c.fail)) {
					t.Fatalf("%s %q, want %q\n%s", got, m, expand(c.fail), out)
				}
				if !strings.Contains(out, "PHONE-WATCHDOG-HANG "+unit+": ") || strings.Contains(out, "PHONE-WATCHDOG-CORE") {
					t.Errorf("want the hang's line and no core line:\n%s", out)
				}
				core := c.core
				if !filepath.IsAbs(core) {
					core = filepath.Join(f.cwd, core)
				}
				if _, err := os.Stat(core); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s not removed: %v", core, err)
				}
				return
			}
			if got := caseLine(r.Cases); got != "hang PASS" {
				t.Fatalf("%s: %s\n%s", got, r.Cases[0].Message, out)
			}
			if want := "\nPHONE-WATCHDOG-CORE " + unit + ": " + setup + expand(c.want) + "\n"; !strings.Contains(out, want) {
				t.Errorf("no %q in\n%s", want, out)
			}
			if _, err := os.Stat(old); c.old != (err == nil) {
				t.Errorf("%s from before the hang: %v", old, err)
			}
		})
	}
}

// After a hang, a client of the hung unit (phone-smsd of telephonyd) is
// back with its next process: unit-log counts only the lines logged since
// that process started, not the ones from before the hang.
func TestUnitLog(t *testing.T) {
	if !alone(t) {
		return
	}
	const client = "phone-smsd.service"
	hang := hangCase{after: time.Minute, restart: time.Second, ends: true, unit: "phone-telephonyd.service", exit: "code=killed, status=6/ABRT"}
	for _, c := range []struct {
		name   string
		script string
		back   time.Duration // when the client says it is back, after the next process started; 0: never
		want   string
	}{
		{"back", "unit-hang phone-telephonyd.service nostacks\nunit-log " + client + " connected to telephonyd\n", 2 * time.Second, ""},
		{"only before the hang", "unit-hang phone-telephonyd.service nostacks\nunit-log " + client + " connected to telephonyd 500\n", 0,
			`no line "connected to telephonyd" in phone-smsd.service's journal since the hung unit's next process started`},
		{"only the hung unit's own lines", "unit-hang phone-telephonyd.service nostacks\nunit-log " + client + " Started 500\n", 2 * time.Second,
			`no line "Started" in phone-smsd.service's journal`},
		{"no hang before it", "unit-log " + client + " connected to telephonyd 500\n", 2 * time.Second, "unit-log: no unit-hang before it"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := hang
			h.back = func(f *unitSystemd, next time.Duration) {
				if c.back != 0 {
					f.logged(client, next+c.back, 77, "connected to telephonyd")
				}
			}
			f := hangFake(t, h)
			f.logged(client, 30*time.Second, 77, "connected to telephonyd")
			r, out := watchdogRun(t, "== back\n"+c.script)
			if c.want != "" {
				if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "back FAIL" || !strings.Contains(m, c.want) {
					t.Fatalf("%s %q, want %q\n%s", got, m, c.want, out)
				}
				return
			}
			if got := caseLine(r.Cases); got != "back PASS" {
				t.Fatalf("%s: %s\n%s", got, r.Cases[0].Message, out)
			}
			if want := "PHONE-UNIT-LOG phone-smsd.service: process 77, 2.0s after the hung unit's next process started: connected to telephonyd\n"; !strings.Contains(out, want) {
				t.Errorf("no %q in\n%s", want, out)
			}
		})
	}
}

// systemd's journal keeps each automatic restart in the boot where
// NRestarts is counted from naught again once the unit ran steadily
// (RESTART_RESET=1: telephonyd, nfcd): unit-watchdog fails on a restart
// of a watched unit that no unit-hang of the run caused, and a Shell
// started over in between keeps the count of those.
func TestUnitWatchdogRestartsInTheJournal(t *testing.T) {
	if !alone(t) {
		return
	}
	const tel, sms = "phone-telephonyd.service", "phone-smsd.service"
	restarted := func(f *unitSystemd, unit string) {
		f.logged(unit, 50*time.Second, 1, unit+": Scheduled restart job, restart counter is at 1.")
	}
	hang := "== hang\nunit-hang " + tel + " nostacks\n"
	for _, c := range []struct {
		name   string
		hang   bool // telephonyd hung by unit-hang before the watch
		apart  bool // by a Shell that started over since
		change func(f *unitSystemd)
		want   string
	}{
		{"none", false, false, nil, ""},
		{"a crash's, NRestarts counted afresh", false, false, func(f *unitSystemd) { restarted(f, tel) },
			`phone-telephonyd.service: systemd started it again in this boot: 1 "Scheduled restart job" in its journal, 0 of them a unit-hang's (NRestarts=0, active/running`},
		{"a unit-hang's", true, false, nil, ""},
		{"a unit-hang's, the Shell started over since", true, true, nil, ""},
		{"a crash's besides a unit-hang's", true, false, func(f *unitSystemd) { restarted(f, tel) },
			`phone-telephonyd.service: systemd started it again in this boot: 2 "Scheduled restart job" in its journal, 1 of them a unit-hang's (NRestarts=0`},
		{"another watched unit's crash besides a unit-hang's", true, false, func(f *unitSystemd) {
			f.units[sms] = runningUnit(5, 20*time.Second)
			moved := f.moved
			f.moved = func() { moved(); pets(f.units[sms], f.clock) }
			restarted(f, sms)
		}, `phone-smsd.service: systemd started it again in this boot: 1 "Scheduled restart job" in its journal, 0 of them a unit-hang's`},
		{"units not watched", false, false, func(f *unitSystemd) {
			for _, u := range []string{"iwd.service", "bluetooth.service", "phone-hal-fake.service", sms} {
				restarted(f, u)
			}
		}, ""},
		{"no line of systemd's", false, false, func(f *unitSystemd) { f.journal = nil }, "journalctl has no line of systemd's in this boot"},
		{"journalctl fails", false, false, func(*unitSystemd) {
			systemdJournal = func() ([]byte, error) { return nil, errors.New("exit status 1") }
		}, "journalctl: exit status 1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := hangFake(t, hangCase{after: time.Minute, restart: time.Second, ends: true, unit: tel, exit: "code=killed, status=6/ABRT"})
			if c.change != nil {
				c.change(f)
			}
			units := tel
			if f.units[sms] != nil {
				units += " " + sms
			}
			watch := "== watched\nunit-watchdog running " + units + "\n"
			var out strings.Builder
			r := &Runner{C: snapCore(t), Out: &out}
			switch {
			case c.apart:
				r.Run(hang)
				raw, err := json.Marshal(r.resume(Resume{Case: "(setup)"}))
				var res Resume
				if err == nil {
					err = json.Unmarshal(raw, &res)
				}
				if got := caseLine(r.Cases); err != nil || got != "hang PASS" {
					t.Fatalf("%s %v\n%s", got, err, out.String())
				}
				r = &Runner{C: r.C, Out: &out, Resume: &res}
				r.Run(watch)
			case c.hang:
				r.Run(hang + watch)
			default:
				r.Run(watch)
			}
			cases, m := "watched", ""
			if c.hang && !c.apart {
				cases = "hang PASS, watched"
			}
			if n := len(r.Cases); n > 0 {
				m = r.Cases[n-1].Message
			}
			if c.want != "" {
				if got := caseLine(r.Cases); got != cases+" FAIL" || !strings.Contains(m, c.want) {
					t.Fatalf("%s %q, want %q\n%s", got, m, c.want, out.String())
				}
				return
			}
			if got := caseLine(r.Cases); got != cases+" PASS" {
				t.Fatalf("%s: %s\n%s", got, m, out.String())
			}
			end := " after its start"
			if c.hang {
				end += `; 1 "Scheduled restart job" in this boot, each a unit-hang's`
			}
			for _, l := range strings.Split(out.String(), "\n") {
				if strings.HasPrefix(l, "PHONE-WATCHDOG "+tel+": ") && (!strings.Contains(l, " NRestarts=0 Result=success; up ") || !strings.HasSuffix(l, end)) {
					t.Errorf("telephonyd's line %q, want it to end %q", l, end)
				}
			}
			if !strings.Contains(out.String(), "PHONE-WATCHDOG "+tel+": ") {
				t.Errorf("no PHONE-WATCHDOG line of telephonyd's in\n%s", out.String())
			}
		})
	}
}

func TestParseTimespan(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"1min": time.Minute, "10s": 10 * time.Second, "1min 30s": 90 * time.Second, "500ms": 500 * time.Millisecond,
		"1.500000s": 1500 * time.Millisecond, "0": 0, "2h 5min": 2*time.Hour + 5*time.Minute, "100us": 100 * time.Microsecond,
		"1min30s": 90 * time.Second, "60sec": time.Minute, "1m": time.Minute, " 2minutes ": 2 * time.Minute,
	} {
		if got, err := parseTimespan(in); err != nil || got != want {
			t.Errorf("parseTimespan(%q) = %v, %v, want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "infinity", "60", "1 min", "1mins"} {
		if got, err := parseTimespan(in); err == nil {
			t.Errorf("parseTimespan(%q) = %v, want an error", in, got)
		}
	}
}
