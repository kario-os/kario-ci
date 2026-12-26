package shell

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// e2eClockEnv names the time of day the child of TestScreenTimeCaseBeforeSeven
// runs at.
const e2eClockEnv = "KARIO_E2E_CLOCK"

// The screen-time case starts downtime now, which lasts until the
// schedule's end at 07:00: run at 06:59:50 (the emulator ran it there after
// the power part's 995 s of timeshift), the downtime ended before the case
// looked again and the snake opened. The case pins its clock, so its
// downtime steps hold whenever it runs.
func TestScreenTimeCaseBeforeSeven(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end stack skipped in -short mode")
	}
	if at := os.Getenv(e2eClockEnv); at != "" {
		screenTimeAt(t, at)
		return
	}
	go stagedPrefix()
	t.Parallel()
	prefix, err := stagedPrefix()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(prefix), "run-"+t.Name())
	r := runChild(t, nil, e2eClockEnv+"=06:59:50", e2ePrefixEnv+"="+prefix, e2eRunFileEnv+"="+file)
	reapChild(file)
	r.report(t)
}

// clock-at with a date puts the shell's clock, the apps' with it, at that
// date and time of the phone's zone, however far from the machine's; the
// time of day alone keeps the date the clock reads. The calendar's cases
// search for events in 2030, each shown at its next occurrence from the
// phone's today: on the machine's clock they failed from 2030-10-16 to
// 10-29 and from 11-05 to 11-11. A date or time that is none fails the
// script at its line and leaves the clock where it was.
func TestClockAtDate(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	r := &Runner{C: c, Out: io.Discard}
	near := func(got, want time.Time) bool { return !got.Before(want) && got.Before(want.Add(10*time.Second)) }
	for _, s := range []struct{ step, reads string }{
		{"2030-10-01 12:00", "2030-10-01 12:00:00"},
		{"06:59:55", "2030-10-01 06:59:55"},
		{"2030-11-04 08:00:30", "2030-11-04 08:00:30"},
		{"2026-02-28 23:59", "2026-02-28 23:59:00"},
	} {
		if err := r.step("clock-at", s.step); err != nil {
			t.Fatalf("clock-at %s: %v", s.step, err)
		}
		want, err := time.ParseInLocation(time.DateTime, s.reads, c.zone())
		if err != nil {
			t.Fatal(err)
		}
		if got := c.now(); !near(got, want) {
			t.Errorf("clock-at %s: the shell's clock reads %s, want %s", s.step, got.Format(time.DateTime), s.reads)
		}
		env := c.clockEnv(&App{M: &Manifest{ID: "com.test.starting"}})
		ms, err := strconv.ParseInt(strings.TrimPrefix(strings.Join(env, ""), ui.EnvClockOffset+"="), 10, 64)
		if app := time.Now().Add(time.Duration(ms) * time.Millisecond); err != nil || !near(app, want) {
			t.Errorf("clock-at %s: an app starting has %q, its clock reads %s", s.step, env, app.In(c.zone()).Format(time.DateTime))
		}
	}
	skew := c.clockSkew
	for _, bad := range []string{"2030-13-01 12:00", "2030-02-30 12:00", "2030-10-01", "2030-10-01 24:00", "2030/10/01 12:00", "12:00 2030-10-01", "30-10-01 12:00"} {
		if err := r.step("clock-at", bad); err == nil || !strings.HasPrefix(err.Error(), "usage: clock-at [<YYYY-MM-DD>] <HH:MM>[:SS]") {
			t.Errorf("clock-at %s: %v", bad, err)
		}
	}
	if c.clockSkew != skew {
		t.Errorf("the steps that failed moved the clock by %v", c.clockSkew-skew)
	}
	if err := r.step("clock-reset", ""); err != nil || c.clockSkew != 0 {
		t.Errorf("clock-reset: %v, the clock %v ahead", err, c.clockSkew)
	}
	var out strings.Builder
	if (&Runner{C: c, Out: &out}).Run("sleep 10\n#part a\n== a1\nclock-at 2030-02-30 12:00\nclock-reset\n") {
		t.Errorf("clock-at 2030-02-30 passed:\n%s", out.String())
	}
	if want := "line 4: clock-at 2030-02-30 12:00: usage: clock-at"; !strings.Contains(out.String(), want) {
		t.Errorf("the run says:\n%s\nwant %q", out.String(), want)
	}
}

// screenTimeAt is TestScreenTimeCaseBeforeSeven in its child: the boot, then
// the case's downtime steps with the shell's clock at that time of day.
func screenTimeAt(t *testing.T, at string) {
	c, _ := e2eStack(t)
	d, err := clockAt(c.now(), at)
	if err != nil {
		t.Fatal(err)
	}
	c.setClockSkew(d)
	boot, _, _ := strings.Cut(SelftestScript, "\n"+partMark)
	script := boot + "\nat sys.idle 5000\n== downtime\n" + downtimeSteps(t)
	var out strings.Builder
	if !(&Runner{C: c, Out: &out, Scale: raceScale}).Run(script) {
		t.Fatalf("at %s:\n%s\n%s", at, script, out.String())
	}
	t.Log("\n" + out.String())
}

// downtimeSteps are the screen-time case's steps from the idle screen to
// downtime started, the snake held, the dialer open, the snake held again
// and the downtime ended, with 20 s passing while the dialer is open (the
// emulator is that much slower); the clock steps before and after them in
// the case go with them.
func downtimeSteps(t *testing.T) string {
	lines := strings.Split(SelftestScript, "\n")
	page := slices.Index(lines, "at downtime")
	if page < 0 {
		t.Fatal("the selftest has no downtime page")
	}
	head := page
	for head > 0 && !strings.HasPrefix(lines[head], "== ") {
		head--
	}
	end := len(lines)
	if i := slices.IndexFunc(lines[page:], func(l string) bool { return strings.HasPrefix(l, "== ") }); i >= 0 {
		end = page + i
	}
	from := page
	for from > head && lines[from] != "at sys.idle" {
		from--
	}
	to := page + slices.Index(lines[page:end], "at com.phone.snake/board")
	if from == head || to < page {
		t.Fatalf("lines %d-%d: no idle screen before the downtime page or no snake after it", head+1, end)
	}
	var steps []string
	clock := func(ls []string) {
		for _, l := range ls {
			if strings.HasPrefix(l, "clock-") {
				steps = append(steps, l)
			}
		}
	}
	clock(lines[head:from])
	for _, l := range lines[from+1 : to+1] {
		steps = append(steps, l)
		if l == "at com.phone.dialer/main" {
			steps = append(steps, "timeshift 20")
		}
	}
	steps = append(steps, "key f4", "at sys.idle")
	clock(lines[to:end])
	return strings.Join(steps, "\n") + "\n"
}
