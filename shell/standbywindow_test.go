package shell

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// deepCore is a bar phone with nothing to do, in deep standby for a
// minute.
func deepCore(t *testing.T) (*Core, *nightSleeper) {
	t.Helper()
	c, s := nightCore(t, SKU{ID: "test-bar"})
	jobsWritten(t, c)
	moveTo(c, c.screen.offAt.Add(deepAfterByTime+time.Minute))
	c.standbyCheck()
	if c.standbyPhase() != standbyDeep {
		t.Fatalf("not in deep standby: %s (%s)", c.standbyPhase(), c.standby.why)
	}
	return c, s
}

// docs/28 §13.3: in deep standby the sleep decision leaves the deadlines
// of apps' jobs and of the contacts sync out, as the battery saver does,
// and they wait for a window; the family checks keep theirs. In light
// standby every deadline wakes the phone as before.
func TestDeepStandbyJobDeadlines(t *testing.T) {
	c, _ := nightCore(t, SKU{ID: "test-bar"})
	jobsWritten(t, c)
	set := func() (mail, sync, family *job) {
		now := c.now()
		mail = &job{App: "org.example.mail", ID: "sync", Every: 15, Next: now.Add(time.Minute)}
		sync = &job{App: systemJob, ID: accountJob, Every: 30, Next: now.Add(2 * time.Minute)}
		family = &job{App: systemJob, ID: familyJob, Every: 15, Next: now.Add(3 * time.Minute)}
		c.jobs = []*job{mail, sync, family}
		return
	}
	c.standbyCheck()
	mail, _, _ := set()
	if c.standbyPhase() != standbyLight {
		t.Fatalf("phase %s", c.standbyPhase())
	}
	if got := c.nextWake(c.now()); !got.Equal(mail.deadline()) {
		t.Errorf("light standby: the wake at %s, want the mail's deadline %s", got.Format("15:04:05"), mail.deadline().Format("15:04:05"))
	}

	c, _ = deepCore(t)
	mail, sync, family := set()
	if got := c.nextWake(c.now()); !got.Equal(family.deadline()) {
		t.Errorf("deep standby: the wake at %s, want the family check's deadline %s", got.Format("15:04:05"), family.deadline().Format("15:04:05"))
	}
	moveTo(c, family.deadline())
	c.runJobs()
	for _, j := range []*job{mail, sync} {
		if j.Runs != 0 || j.held != standbyWhy {
			t.Errorf("%s of %q ran %d times, held for %q", j.ID, j.App, j.Runs, j.held)
		}
	}
	if family.Runs != 1 {
		t.Errorf("the family check ran %d times at its deadline", family.Runs)
	}
	c.periodicWake(c.now(), "the push heartbeat")
	if mail.Runs != 1 || sync.Runs != 1 || mail.Batch != sync.Batch {
		t.Errorf("in the window: the mail's job ran %d times (batch %d), the sync %d times (batch %d), want once each in one batch",
			mail.Runs, mail.Batch, sync.Runs, sync.Batch)
	}
}

// The windows' rhythm by itself, and the dump: the 1st, 2nd and 4th
// periodic wakes open one, then the wake nearest windowEvery after the
// last; a window keeps the phone up windowAwake; a new deep standby
// counts from 1 again.
func TestDeepStandbyWindowRhythm(t *testing.T) {
	c, _ := deepCore(t)
	log := screenLogTo(t)
	const beat = 25 * time.Minute
	var opened []int
	for i := 1; i <= 14; i++ {
		moveTo(c, c.now().Add(beat))
		n := c.windows().n
		c.periodicWake(c.now(), "the push heartbeat")
		if c.windows().n > n {
			opened = append(opened, i)
			if _, why := c.sleepPlan(); why != "maintenance window" {
				t.Errorf("at the window of periodic wake %d: awake for %q", i, why)
			}
			moveTo(c, c.windows().last.Add(windowAwake))
			if c.inWindow(c.now()) {
				t.Errorf("the window of periodic wake %d still open after %s", i, windowAwake)
			}
			moveTo(c, c.windows().last)
		}
	}
	// 25 minutes apart: 5 periodic wakes (2h05m) are nearer 2 hours than 4 (1h40m).
	if want := []int{1, 2, 4, 9, 14}; fmt.Sprint(opened) != fmt.Sprint(want) {
		t.Errorf("windows at periodic wakes %v, want %v", opened, want)
	}
	if l := "phone-shell: standby: maintenance window 4 (the push heartbeat, periodic wake 9 of deep standby)\n"; !strings.Contains(log.String(), l) {
		t.Errorf("no %q in the log:\n%s", l, log.String())
	}
	w, _ := c.standbyReport()["windows"].(map[string]any)
	if w["periodic_wakes"] != 14 || w["windows"] != 5 || w["last"] == nil {
		t.Errorf("the dump's windows: %v", w)
	}
	c.screen.off = false
	c.standbyCheck()
	c.screen.off, c.screen.offAt = true, c.now()
	moveTo(c, c.now().Add(deepAfterByTime))
	c.standbyCheck()
	moveTo(c, c.now().Add(beat))
	c.periodicWake(c.now(), "the push heartbeat")
	if w := c.windows(); w.periodic != 1 || w.n != 1 {
		t.Errorf("the next deep standby: %d periodic wakes, %d windows", w.periodic, w.n)
	}
}

// A heartbeat's wake that brought nothing else suspends beatSettle after
// the heartbeat (TestHeartbeatOnlyWakeSleepsSoon); one that opens a
// window keeps the phone up windowAwake, for the window's batch.
func TestDeepStandbyWindowAtAHeartbeatWake(t *testing.T) {
	for _, window := range []bool{false, true} {
		t.Run(map[bool]string{false: "no window", true: "window"}[window], func(t *testing.T) {
			c := beatNight(t, false, nil)
			moveTo(c, c.screen.offAt.Add(deepAfterByTime))
			c.standby.quiet = c.screen.offAt
			c.standbyCheck()
			if c.standbyPhase() != standbyDeep {
				t.Fatalf("phase %s", c.standbyPhase())
			}
			if !window {
				c.windows().periodic = 2
			}
			c.sleep.woke = c.now()
			c.checkSleep()
			const at = 500 * time.Millisecond
			moveTo(c, c.sleep.woke.Add(at))
			c.pushWindow(28 * time.Minute)
			c.heartbeatCame()
			if got := c.windows().n; got != map[bool]int{false: 0, true: 1}[window] {
				t.Fatalf("%d windows", got)
			}
			if slept := sleepsAt(t, c, at+beatSettle+10*time.Millisecond); slept == window {
				t.Fatalf("suspended at beatSettle after the heartbeat: %v (%s)", slept, beatState(c))
			}
			if window && !sleepsAt(t, c, at+windowAwake+10*time.Millisecond) {
				t.Fatalf("awake after the window (%s)", beatState(c))
			}
		})
	}
}

// The automatic system update neither checks nor downloads in deep
// standby between windows; it does in the window, the offer installed.
func TestDeepStandbyHoldsTheUpdateCheck(t *testing.T) {
	var checks, downloads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/phone.raucb" {
			downloads.Add(1)
			fmt.Fprint(w, "the bundle")
			return
		}
		checks.Add(1)
		fmt.Fprint(w, `{"version":"9.0.0","url":"phone.raucb"}`)
	}))
	defer srv.Close()
	c := updateCore(t, "true")
	c.cfg.UpdateURL, c.settings.AutoSystemUpdate = srv.URL, true
	c.update.unmetered = func(then func(bool)) { then(true) }
	c.update.install = func(url string, _ func(string)) (string, error) {
		if resp, err := http.Get(url); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
		return "", os.WriteFile(filepath.Join(c.update.slots, "boot"), []byte("slot=b\ngood=a\ntries=3\nbooted=a\n"), 0o644)
	}
	c.standby.phase, c.standby.since = standbyDeep, c.now()
	for _, skew := range []time.Duration{0, autoUpdateRetry} {
		c.SetClockSkew(skew)
		c.updateTick()
		pumpUntil(t, c, func() bool { return !c.update.auto.busy })
	}
	if checks.Load() != 0 || downloads.Load() != 0 || !c.update.auto.tried.IsZero() {
		t.Fatalf("between windows: %d checks, %d downloads", checks.Load(), downloads.Load())
	}
	c.periodicWake(c.now(), "the push heartbeat")
	c.updateTick()
	pumpUntil(t, c, func() bool { return c.update.state == "installed" })
	if checks.Load() != 1 || downloads.Load() != 1 {
		t.Fatalf("in the window: %d checks, %d downloads", checks.Load(), downloads.Load())
	}
}

// The contacts and calendar sync's run due (a retry, here) waits in deep
// standby between windows, and starts in the window.
func TestDeepStandbyHoldsTheSync(t *testing.T) {
	at := newAccountTest(t)
	c := at.c
	at.signIn()
	r := at.record()
	rt := c.accounts.rtOf(r.ID)
	c.standby.phase, c.standby.since = standbyDeep, c.now()
	rt.pending, rt.dueAt = true, c.now()
	at.later(time.Minute)
	c.accountsTick()
	if rt.probing || c.accounts.run != nil || !rt.pending {
		t.Fatalf("between windows: probing %v, a run %v", rt.probing, c.accounts.run != nil)
	}
	c.periodicWake(c.now(), "the push heartbeat")
	if c.accountsTick(); !rt.probing && c.accounts.run == nil {
		t.Fatal("in the window: no run")
	}
	at.synced()
	if rt.pending {
		t.Error("the run did not go through")
	}
}
