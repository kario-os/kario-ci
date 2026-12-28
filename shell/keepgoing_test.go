package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/fingerprint"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

const keepGoingScript = "== one\nsleep 10\n== two\nwait not-on-the-screen 50\nsleep 10\n== three\nsleep 10\n== four\nwait nothing-here 50\n"

func caseLine(cases []CaseResult) string {
	var s []string
	for _, c := range cases {
		s = append(s, c.Name+" "+c.Status)
	}
	return strings.Join(s, ", ")
}

// By default a run stops at its first failure.
func TestSelftestStopsAtTheFirstFailure(t *testing.T) {
	if !alone(t) {
		return
	}
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	if r.Run(keepGoingScript) {
		t.Fatal("passed")
	}
	if got := caseLine(r.Cases); got != "one PASS, two FAIL" {
		t.Errorf("cases %s\n%s", got, out.String())
	}
	if !strings.Contains(out.String(), "PHONE-SELFTEST-FAILED: two: line 4: wait not-on-the-screen 50: ") ||
		!strings.Contains(out.String(), "PHONE-SELFTEST-RESULT: FAIL (1/2 cases)") {
		t.Errorf("summary:\n%s", out.String())
	}
}

// A failed step prints the Shell's log after the screen and the processes:
// of a case that logged nothing, the failLogLines lines before it, each cut
// at failLogRunes; a run that passes prints none.
func TestSelftestFailurePrintsTheShellLog(t *testing.T) {
	if !alone(t) {
		return
	}
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	var log strings.Builder
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&log, "shell: 12:00:%02d.000000 wifi: joining \"Kario_5G\": line %d\n", i%60, i)
	}
	long := "shell: 12:01:00.000000 " + strings.Repeat("x", 2*failLogRunes)
	log.WriteString(long + "\n")
	if err := os.WriteFile(r.shellLog(), []byte(log.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if !r.Run("== one\nsleep 10\n") || strings.Contains(out.String(), "shell log:") {
		t.Fatalf("a run that passed:\n%s", out.String())
	}
	out.Reset()
	if r.Run(keepGoingScript) {
		t.Fatal("passed")
	}
	got := out.String()
	procs, at := strings.Index(got, "\n  processes:\n"), strings.Index(got, "\n  shell log:\n")
	if procs < 0 || at < procs {
		t.Fatalf("no shell log after the processes:\n%s", got)
	}
	logged, _, _ := strings.Cut(got[at+len("\n  shell log:\n"):], "PHONE-SELFTEST-FAILED")
	lines := strings.Split(strings.TrimRight(logged, "\n"), "\n")
	want := "    " + string([]rune(long)[:failLogRunes]) + "…"
	if len(lines) != failLogLines || lines[0] != `    shell: 12:00:22.000000 wifi: joining "Kario_5G": line 22` || lines[len(lines)-1] != want {
		t.Errorf("%d lines of the log, want %d from line 22, the last cut:\n%s", len(lines), failLogLines, logged)
	}
}

// A failed step prints the Shell's log of its case from the case's first
// step on, however many lines it logged: all of them, or the first
// failLogHead and the last failLogTail with the count left out between.
// Under the processes it says how far the app in front without a page has
// got with its start, here none: no process and none on its way. Without
// the Shell's log it says why there is none. (The soak's round 91 of
// 2026-12-12 printed the chat sample's start on the screen, no process and
// no log.)
func TestSelftestFailureTellsTheCaseAndTheStart(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	still := c.appByID("test.still")
	c.Post(func() { c.setForeground(still) })
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	if r.Run("== no log\nwait not-on-the-screen 50\n") {
		t.Fatal("passed")
	}
	if want := "\n  shell log: none (open " + r.shellLog() + ": "; !strings.Contains(out.String(), want) {
		t.Errorf("without the Shell's log, no %q:\n%s", want, out.String())
	}
	logf, err := os.OpenFile(r.shellLog(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logf.Close() })
	c.log.SetOutput(io.MultiWriter(logf, c.log.Writer()))
	for _, steps := range []int{2 * failLogLines, failLogHead + failLogTail + 10} {
		out.Reset()
		c.Post(func() { c.setForeground(still) })
		if r.Run("== stuck\n" + strings.Repeat("sleep 1\n", steps) + "wait not-on-the-screen 50\n") {
			t.Fatal("passed")
		}
		got := out.String()
		_, procs, _ := strings.Cut(got, "\n  processes:\n")
		procs, logged, _ := strings.Cut(procs, "\n  shell log:\n")
		if want := "test.still in front without a page: no process and none on its way"; !strings.Contains(procs, want) {
			t.Errorf("%d steps: the processes do not say %q:\n%s", steps, want, got)
		}
		want := []string{"script 2: sleep 1", fmt.Sprintf("script %d: wait not-on-the-screen 50", steps+2)}
		if steps+1 > failLogHead+failLogTail {
			want = append(want, " lines …")
		}
		for _, w := range want {
			if !strings.Contains(logged, w) {
				t.Errorf("%d steps: the shell log has no %q:\n%s", steps, w, got)
			}
		}
	}
}

// Of the app in front without a page and with no process, a failed case
// says why its last start failed and shows the end of the app's own log,
// where phone-sandbox says why it refused a start. A case that runs
// through but fails at its end (here it leaves an alarm waiting; the soak
// judges that and the accessibility audit after every case) prints why,
// then the trail of a failed step: the screen, the processes, the Shell's
// log of the case. (Before, the start's error was only in the Shell's log,
// the app's own log nowhere, and such a failure printed only its verdict.)
func TestSelftestCaseEndFailurePrintsTheTrail(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	logf, err := os.OpenFile(r.shellLog(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logf.Close() })
	c.log.SetOutput(io.MultiWriter(logf, c.log.Writer()))
	refused := "phone-sandbox: test.still: no Landlock: refused"
	if err := os.WriteFile(filepath.Join(c.cfg.RunDir, "test.still.log"), []byte(refused+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	still := c.appByID("test.still")
	var spawnErr error
	c.Post(func() {
		spawnErr = c.spawn(still)
		c.setForeground(still)
	})
	inOrder := func(what string, want ...string) {
		t.Helper()
		got := out.String()
		report, _, _ := strings.Cut(got, "PHONE-SELFTEST-FAILED")
		at := 0
		for _, w := range want {
			i := strings.Index(report[at:], w)
			if i < 0 {
				t.Errorf("%s: no %q (in this order) in the report:\n%s", what, w, got)
				return
			}
			at += i + len(w)
		}
	}
	if r.Run("== fails\nwait not-on-the-screen 50\n") {
		t.Fatal("passed")
	}
	if spawnErr == nil {
		t.Fatalf("test.still started:\n%s", out.String())
	}
	start := "\n  processes:\n    test.still in front without a page: no process and none on its way; it never ran; its last start failed "
	startErr := " ago: " + spawnErr.Error() + "\n        log: " + refused
	inOrder("a failed step", start, startErr, "\n  shell log:\n")
	out.Reset()
	c.Post(func() { c.setForeground(still) })
	if r.Run("== leaves an alarm\nalarm-in 600 left\n") {
		t.Fatal("passed")
	}
	inOrder("a failure at the case's end", "FAIL  leaves an alarm", "\n  "+leavesWaiting+": com.phone.clock's alarm a1",
		"\n  screen:\n", start, startErr, "\n  shell log:\n", "script 2: alarm-in 600 left")
}

// A failed step prints the screen it failed on, not the one the case's end
// leaves: the end puts back what the case changed, here the setup wizard,
// which goes for standby (r124's QEMU runs printed standby for a step of
// the wizard).
func TestSelftestFailurePrintsTheScreenItFailedOn(t *testing.T) {
	if !alone(t) {
		return
	}
	var out strings.Builder
	c := snapCore(t)
	c.Post(func() { c.booted = time.Now().Add(-bootDuration) })
	r := &Runner{C: c, Out: &out}
	if r.Run("== wizard\nsetup start\nat sys.setup:language\nwait not-on-the-screen 50\n") {
		t.Fatal("passed")
	}
	got := out.String()
	_, screen, _ := strings.Cut(got, "\n  screen:\n")
	screen, _, _ = strings.Cut(screen, "\n  processes:\n")
	want, _, _ := strings.Cut(tr.T("Setup · step %d of %d"), "%d")
	if !strings.Contains(screen, want) || r.C.setup.on {
		t.Errorf("the screen printed is not the wizard's (%q), or the case left it on (%v):\n%s", want, r.C.setup.on, got)
	}
}

// --keep-going: after a failed case the phone starts over (here: a new
// Core, as a new process would have) and the next case runs; the run
// still fails, the summary and the JUnit report naming every failure. A
// failure in the last case starts nothing over.
func TestSelftestKeepsGoing(t *testing.T) {
	if !alone(t) {
		return
	}
	resume := filepath.Join(t.TempDir(), "resume.json")
	var out strings.Builder
	starts := 0
	runner := func(res *Resume) *Runner {
		out.Reset()
		r := &Runner{C: snapCore(t), Out: &out, ResumeFile: resume, Resume: res}
		r.KeepGoing = func(path string) error {
			starts++
			if path != resume {
				t.Errorf("resume file %s", path)
			}
			return os.ErrProcessDone
		}
		return r
	}
	r := runner(nil)
	r.Run(keepGoingScript)
	if got := caseLine(r.Cases); starts != 1 || got != "one PASS, two FAIL" {
		t.Fatalf("%d starts, cases %s\n%s", starts, got, out.String())
	}
	if !strings.Contains(out.String(), "PHONE-SELFTEST-KEEP-GOING: the phone starts over for the case at line 6") {
		t.Errorf("no note of the start over:\n%s", out.String())
	}
	res, err := LoadResume(resume)
	if err != nil {
		t.Fatal(err)
	}
	if res.Rebooted || res.Line != 5 || res.Case != "(setup)" {
		t.Errorf("resume %+v", res)
	}

	r = runner(res)
	ok := r.Run(keepGoingScript)
	if got := caseLine(r.Cases); ok || starts != 1 || got != "one PASS, two FAIL, three PASS, four FAIL" {
		t.Fatalf("ok %v, %d starts, cases %s\n%s", ok, starts, got, out.String())
	}
	for _, want := range []string{"PHONE-SELFTEST-FAILED: two: line 4", "PHONE-SELFTEST-FAILED: four: line 9", "PHONE-SELFTEST-RESULT: FAIL (2/4 cases)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
	junit := filepath.Join(t.TempDir(), "junit.xml")
	if err := WriteJUnit(junit, "phone-selftest", r.Cases); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(junit)
	if !strings.Contains(string(raw), `tests="4" failures="2"`) {
		t.Errorf("junit:\n%s", raw)
	}
}

// keepPhone is the phone the keep-going tests start over: a Shell on the
// same state and run directories each time, with phone-keystored's store
// (served on its socket) opened afresh from the state directory, as the
// start over does.
type keepPhone struct {
	t                *testing.T
	root, run, state string
	ks               atomic.Pointer[keystore.Store]
	// sim: the simulated fingerprint sensor fp.sim_touch touches, once a
	// test gave the store one.
	sim atomic.Pointer[fingerprint.Sim]
}

func newKeepPhone(t *testing.T) *keepPhone {
	p := &keepPhone{t: t, root: t.TempDir()}
	run, err := os.MkdirTemp("", "keepgoing-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	p.run, p.state = run, filepath.Join(p.root, "state")
	app := filepath.Join(p.root, "apps", "test.still")
	_ = os.MkdirAll(app, 0o755)
	if err := os.WriteFile(filepath.Join(app, "manifest.json"), []byte(`{"id":"test.still","name":"Still","exec":"none"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	p.openKeystore()
	go wire.Serve(filepath.Join(run, svc.KeystoredSock), func(method string, params json.RawMessage) (any, error) {
		var a struct {
			Old, PIN, Token, Name, Finger, App, Key string
			Challenge                               uint64
			ID                                      int
			Asked                                   bool
		}
		_ = json.Unmarshal(params, &a)
		ks := p.ks.Load()
		switch method {
		case keystore.MethodLockStatus:
			return ks.LockStatus(), nil
		case keystore.MethodLockSetPIN:
			return ks.SetLockPIN(a.Old, a.PIN)
		case keystore.MethodLockClearPIN:
			return ks.ClearLockPIN(a.Old)
		case keystore.MethodLockVerify:
			return ks.VerifyLockPIN(a.PIN, a.Challenge)
		case keystore.MethodFPChallenge:
			c, err := ks.EnrollChallenge()
			return map[string]uint64{"challenge": c}, err
		case keystore.MethodFPEnroll:
			steps, err := ks.EnrollBegin(a.Token, a.Name)
			return map[string]int{"steps": steps}, err
		case keystore.MethodFPEnrollNext:
			return ks.EnrollNext(context.Background())
		case keystore.MethodFPAuth:
			return ks.Authenticate(context.Background(), a.App, a.Key)
		case keystore.MethodFPCancel:
			ks.CancelSensor()
			return map[string]bool{}, nil
		case keystore.MethodFPRemove:
			return map[string]bool{}, ks.RemoveFinger(a.Token, a.ID)
		case keystore.MethodFPSimTouch:
			sim := p.sim.Load()
			if sim == nil {
				return nil, errors.New("the fingerprint sensor is not simulated")
			}
			if a.Asked {
				return map[string]bool{"read": sim.TouchAsked(a.Finger)}, nil
			}
			return map[string]bool{"read": sim.Touch(a.Finger)}, nil
		}
		return nil, errors.New("unknown method " + method)
	})
	return p
}

func (p *keepPhone) openKeystore() {
	ks, err := keystore.Open(p.state)
	if err != nil {
		p.t.Fatal(err)
	}
	p.ks.Store(ks)
}

func (p *keepPhone) core() (*Core, func()) {
	c, err := New(Config{W: 40, H: 24, AppsDir: filepath.Join(p.root, "apps"), AppBinDir: filepath.Join(p.root, "bin"),
		RunDir: p.run, StateDir: p.state, FreezeAfter: -1, Log: testLog(p.t)})
	if err != nil {
		p.t.Fatal(err)
	}
	var once sync.Once
	stop := func() { once.Do(c.Shutdown) }
	p.t.Cleanup(stop)
	return c, stop
}

// keepGoing runs the script with --keep-going as phone-shell does it: after a
// failed case everything stops, the state is put back as the case found
// it, and a new Shell (and keystored) goes on at the next case. The script
// is made once the first Shell has set the language.
func (p *keepPhone) keepGoing(script func() string) (*Runner, string) {
	keep := &StateCopy{Dirs: []string{p.state}, Dir: filepath.Join(p.root, "case-start")}
	resume := filepath.Join(p.root, "resume.json")
	var res *Resume
	var out strings.Builder
	text := ""
	for starts := 0; ; starts++ {
		c, stop := p.core()
		if text == "" {
			text = script()
		}
		r := &Runner{C: c, Out: &out, ResumeFile: resume, Resume: res, Keep: keep}
		again := false
		r.KeepGoing = func(string) error {
			again = true
			return os.ErrProcessDone
		}
		r.Run(text)
		stop()
		if !again || starts == 5 {
			return r, out.String()
		}
		if _, err := keep.Restore(); err != nil {
			p.t.Fatal(err)
		}
		p.openKeystore()
		var err error
		if res, err = LoadResume(resume); err != nil {
			p.t.Fatal(err)
		}
	}
}

// --keep-going starts the phone over from the state as the failed case
// found it: a lock-screen PIN the failed case set is gone, a file it put
// into Files too; a PIN an earlier case set stays, so the phone starts
// locked, and the next case unlocks it with the PIN (unlock).
func TestKeepGoingStartsFromTheStateTheCaseFound(t *testing.T) {
	if !alone(t) {
		return
	}
	p := newKeepPhone(t)
	r, out := p.keepGoing(func() string {
		setPIN := fmt.Sprintf("setting lock_pin 1\nwait %s\ntype 2468\nkey enter\nwait %s\ntype 2468\nkey enter\nwait %s\n",
			tr.T("Set a lock-screen PIN"), tr.T("The new PIN once more"), tr.T("Lock-screen PIN set: the phone locks when the screen goes off"))
		return "== sets a PIN and fails\n" + setPIN + "file-put during.txt y\nwait not-on-the-screen 50\n" +
			"== no PIN\nlocked off 100\nfiles during absent 100\nfile-put before.txt x\n" +
			"== sets a PIN\n" + setPIN +
			"== fails with the PIN set\nfile-put during.txt y\nwait not-on-the-screen 50\n" +
			"== starts locked\nlocked on 100\nunlock 2468\nlocked off 100\nfiles during absent 100\nfiles before present 100\n"
	})
	want := "sets a PIN and fails FAIL, no PIN PASS, sets a PIN PASS, fails with the PIN set FAIL, starts locked PASS"
	if got := caseLine(r.Cases); got != want {
		t.Fatalf("cases %s, want %s\n%s", got, want, out)
	}
	if !p.ks.Load().LockStatus().PIN {
		t.Error("the PIN set before the failed case is gone")
	}
	// Counted across the start overs.
	if !strings.Contains(out, "PHONE-SELFTEST-KEPT: the state at 5 case starts") {
		t.Errorf("no report of the copies:\n%s", out)
	}
}

// require-previous: a case going on where the one before it stopped is
// skipped when that one failed, or was skipped for it; cases skipped for
// the environment in between do not count, nor does a case that ran
// through with snapshots different from the baselines.
func TestRequirePrevious(t *testing.T) {
	if !alone(t) {
		return
	}
	script := "== one\nsleep 10\n== two\nrequire-previous\nsleep 10\n== three\nrequire-env KARIO_TEST_NEVER_SET\n" +
		"== four\nrequire-previous\nsleep 10\n== five\nwait nothing-here 50\n== six\nrequire-previous\nsleep 10\n" +
		"== seven\nrequire-previous\nsleep 10\n== eight\nsleep 10\n"
	resume := filepath.Join(t.TempDir(), "resume.json")
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out, ResumeFile: resume}
	r.KeepGoing = func(string) error { return os.ErrProcessDone }
	r.Run(script)
	res, err := LoadResume(resume)
	if err != nil {
		t.Fatal(err)
	}
	r = &Runner{C: snapCore(t), Out: &out, ResumeFile: resume, Resume: res}
	r.Run(script)
	want := "one PASS, two PASS, three SKIP, four PASS, five FAIL, six SKIP, seven SKIP, eight PASS"
	if got := caseLine(r.Cases); got != want {
		t.Fatalf("cases %s, want %s\n%s", got, want, out.String())
	}
	if m := r.Cases[5].Message; m != previousFailed+": five" {
		t.Errorf("six skipped for %q", m)
	}
	if !ranThrough(CaseResult{Status: "FAIL", Message: snapsDiffer + ": 02-chat"}) {
		t.Error("a case whose snapshots differ did not run through")
	}
}

// The requirements on what a board simulates and its kernel: the
// fingerprint sensor (keystored's), the light sensor, the location
// receiver, the protections the kernel probe found missing.
func TestRequireWhatTheBoardSimulates(t *testing.T) {
	if !alone(t) {
		return
	}
	p := newKeepPhone(t)
	c, _ := p.core()
	c.kernel.Missing = map[string]string{"landlock": "no Landlock (Linux 5.13)"}
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	r.Run("== finger\nrequire-fingerprint\n== kernel\nrequire-kernel cgroup-freezer landlock\n== kernel ok\nrequire-kernel cgroup-freezer\n" +
		"== gnss\nrequire-gnss sim fifo\n== gnss other\nrequire-gnss fifo modemmanager\n== lux\nrequire-lux\n")
	want := "finger SKIP, kernel SKIP, kernel ok PASS, gnss PASS, gnss other SKIP, lux PASS"
	if got := caseLine(r.Cases); got != want {
		t.Fatalf("cases %s, want %s\n%s", got, want, out.String())
	}
	if m := r.Cases[0].Message; !strings.Contains(m, "no sensor") {
		t.Errorf("finger skipped for %q", m)
	}
	if m := r.Cases[1].Message; m != "needs kernel landlock: no Landlock (Linux 5.13)" {
		t.Errorf("kernel skipped for %q", m)
	}
	p.ks.Load().SetSensor(fingerprint.NewSim())
	c.lockRefresh(nil)
	c.screen.alsSim = false
	r.Run("== finger\nrequire-fingerprint\nsleep 200\n== lux\nrequire-lux\n")
	if got := caseLine(r.Cases); got != "finger PASS, lux SKIP" {
		t.Fatalf("with the simulated sensor: %s\n%s", got, out.String())
	}
}
