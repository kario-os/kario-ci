package shell

import (
	"io/fs"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// jobsWritten has t wait for c's jobs before its directories go: an app
// scheduling or cancelling one, a wake's batch, a job stopped and the
// Shell's own jobs write them off the loop.
func jobsWritten(t testing.TB, c *Core) {
	t.Cleanup(func() {
		if !c.jobsW.flush(raceScale * time.Minute) {
			t.Error("the jobs still being written")
		}
	})
}

// An app schedules a job, and a wake's batch of jobs runs, without
// waiting for the flash to take the jobs: those writes go off the loop,
// the batch's while the schedule's is held lands after it, never
// overtaken by the older list, and Shutdown waits for them. Before, each
// made two fsyncs on the loop (TestTheLoopWaitsForTheFlashOnlyForTheUser).
func TestJobsAreScheduledAndRunWithoutWaitingForTheFlash(t *testing.T) {
	c := updateCore(t, "true")
	mail := &App{M: &Manifest{ID: "com.example.mail"}, running: true, ready: true, out: make(chan outbound, 64)}
	c.apps = []*App{mail}
	held, wrote := make(chan struct{}), make(chan string, 4)
	release := sync.OnceFunc(func() { close(held) })
	saved := writeJobs
	writeJobs = func(path string, raw []byte, perm fs.FileMode) error {
		<-held
		wrote <- string(raw)
		return saved(path, raw, perm)
	}
	t.Cleanup(func() {
		release()
		writeJobs = saved
	})
	waited := func(what string, f func()) {
		t.Helper()
		done := make(chan struct{})
		go func() {
			f()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			release()
			<-done
			t.Fatalf("%s waited for the jobs' write", what)
		}
	}
	var err error
	waited("the app scheduling its job", func() { err = c.scheduleJob(mail, ui.JobArgs{ID: "sync", EveryMin: 15}) })
	if err != nil {
		t.Fatal(err)
	}
	c.clockSkew = time.Hour
	waited("the wake's batch", c.runJobs)
	if runs, _ := c.JobRuns(mail.M.ID, "sync"); runs != 1 {
		t.Fatalf("the job ran %d times", runs)
	}
	release()
	if !c.jobsW.flush(raceScale * time.Minute) {
		t.Fatal("the jobs' writes did not end")
	}
	if first, second := <-wrote, <-wrote; strings.Contains(first, `"runs"`) || !strings.Contains(second, `"runs": 1`) {
		t.Fatalf("written out of order:\n%s\n%s", first, second)
	}
	var st jobState
	if _, err := statefile.ReadJSON(c.jobsPath(), &st); err != nil || len(st.Jobs) != 1 || st.Jobs[0].Runs != 1 || st.Batches != c.jobBatches {
		t.Fatalf("on the disk %+v, %v; in memory %d batches", st, err, c.jobBatches)
	}
	if !slices.ContainsFunc(c.stopWriters(), func(w stateWriter) bool { return w.name == "jobs" }) {
		t.Fatal("Shutdown does not wait for the jobs' writes")
	}
}

// A job that asked for the charger and runs when it is unplugged is told
// to stop (reason unplugged), as one on an unmetered network is when the
// network goes; its wake ends after the grace, it does not run again on
// the battery and runs again once the phone is plugged in, keeping its
// schedule and its conditions. A job that did not ask, or whose wake is
// over, is not stopped.
func TestChargingJobStops(t *testing.T) {
	c := updateCore(t, "true")
	store := &App{M: &Manifest{ID: "com.phone.store"}, running: true, ready: true, out: make(chan outbound, 64)}
	weather := &App{M: &Manifest{ID: "com.phone.weather"}, running: true, ready: true, out: make(chan outbound, 64)}
	c.apps = []*App{store, weather}
	past := c.now().Add(-2 * time.Hour)
	c.jobs = []*job{{App: "com.phone.store", ID: "updates", Every: 60, Charging: true, Next: past},
		{App: "com.phone.weather", ID: "refresh", Every: 60, Next: past}}
	c.runJobs()
	if runs, _ := c.JobRuns("com.phone.store", "updates"); runs != 0 {
		t.Fatalf("the charging job ran on the battery: %d", runs)
	}
	jobEvents(weather)

	c.SetPower(Power{Level: 82, Charging: true})
	if runs, _ := c.JobRuns("com.phone.store", "updates"); runs != 1 {
		t.Fatalf("plugged in, the job ran %d times", runs)
	}
	if ev := jobEvents(store); len(ev) != 1 || ev[0] != "job updates" {
		t.Fatalf("the store got %q", ev)
	}
	c.jobs[1].Next = past
	c.runJobs()
	jobEvents(weather)

	c.SetPower(Power{Level: 82})
	if c.JobStops("com.phone.store", "updates") != 1 || c.JobStops("com.phone.weather", "refresh") != 0 {
		t.Fatalf("stops: store %d, weather %d", c.JobStops("com.phone.store", "updates"), c.JobStops("com.phone.weather", "refresh"))
	}
	if ev := jobEvents(store); len(ev) != 1 || ev[0] != `job.stop {"id":"updates","reason":"unplugged"}` {
		t.Fatalf("the store got %q", ev)
	}
	if len(jobEvents(weather)) != 0 {
		t.Fatal("the weather's job was stopped")
	}
	c.runJobs()
	if store.bgSince.Before(time.Now().Add(-c.freezeAfter())) {
		t.Fatal("the job's wake ended before the grace")
	}
	j := c.jobs[0]
	j.stopAt = time.Now().Add(-jobStopGrace)
	c.runJobs()
	if !j.until.IsZero() || store.bgSince.After(time.Now().Add(-c.freezeAfter())) {
		t.Fatalf("the job's wake did not end: until %v, the app freezes after %v", j.until, store.bgSince)
	}
	if runs, _ := c.JobRuns("com.phone.store", "updates"); runs != 1 || !j.Retry {
		t.Fatalf("ran again on the battery: %d runs, retry %v", runs, j.Retry)
	}

	c.SetPower(Power{Level: 82, Charging: true})
	if runs, _ := c.JobRuns("com.phone.store", "updates"); runs != 2 || j.Retry || !j.Charging || j.Next.Sub(c.now()) < 59*time.Minute {
		t.Fatalf("plugged in again: %d runs, retry %v, %+v", runs, j.Retry, j)
	}
	if ev := jobEvents(store); len(ev) != 1 || ev[0] != "job updates" {
		t.Fatalf("the store got %q", ev)
	}

	// A run whose wake is over is not stopped.
	j.until = time.Now().Add(-time.Second)
	c.SetPower(Power{Level: 82})
	if j.Stops != 1 || len(jobEvents(store)) != 0 {
		t.Fatalf("a run that is over was stopped: %+v", j)
	}
}

// A source the battery discharges on (a computer's USB port) is no charger
// for the jobs that ask for one once the battery saver's rule counts it
// too weak (saverWeakAfter), as Android's JobScheduler waits for the
// battery to charge: a due job waits, saying why, and wakes nothing; on a
// charger again it runs, and a run whose source turns too weak is stopped
// (reason unplugged) and waits again. Before, any external power ran it.
func TestChargingJobsWaitOnAWeakSource(t *testing.T) {
	c, logged := saverCore(t)
	store := &App{M: &Manifest{ID: "com.phone.store"}, running: true, ready: true, out: make(chan outbound, 64)}
	c.apps = append(c.apps, store)
	weak := Power{Level: 50, Charging: true, Plug: true, Draining: true}
	charger := Power{Level: 50, Charging: true, Plug: true}
	after := func(d time.Duration, p Power) {
		c.SetPower(p)
		c.SetClockSkew(d)
		c.checkSaver()
	}
	after(0, weak)
	after(saverWeakAfter, weak)
	now := c.now()
	c.jobs = []*job{{App: "com.phone.store", ID: "updates", Every: 60, Charging: true, Next: now.Add(-2 * time.Hour)}}
	c.runJobs()
	if runs, _ := c.JobRuns("com.phone.store", "updates"); runs != 0 {
		t.Fatalf("on a source too weak to charge, the charging job ran %d times", runs)
	}
	if why := c.JobHeld("com.phone.store", "updates"); why != weakWhy {
		t.Errorf("held for %q", why)
	}
	if !strings.Contains(logged.String(), "job updates of com.phone.store waits: "+weakWhy+"\n") {
		t.Errorf("the log:\n%s", logged.String())
	}
	if wake := c.nextWake(now); !wake.After(now.Add(time.Minute)) {
		t.Fatalf("the phone wakes at %v for a job that waits for a charger", wake)
	}

	after(0, charger)
	after(saverWeakAfter, charger)
	c.runJobs()
	if runs, _ := c.JobRuns("com.phone.store", "updates"); runs != 1 {
		t.Fatalf("charging for a minute, the job ran %d times", runs)
	}
	if ev := jobEvents(store); len(ev) != 1 || ev[0] != "job updates" {
		t.Fatalf("the store got %q", ev)
	}

	after(0, weak)
	after(saverWeakAfter, weak)
	c.runJobs()
	if c.JobStops("com.phone.store", "updates") != 1 {
		t.Fatalf("the source too weak under a run: %d stops", c.JobStops("com.phone.store", "updates"))
	}
	if ev := jobEvents(store); len(ev) != 1 || ev[0] != `job.stop {"id":"updates","reason":"unplugged"}` {
		t.Fatalf("the store got %q", ev)
	}
	if !strings.Contains(logged.String(), "job updates of com.phone.store stopped: "+weakWhy+"\n") {
		t.Errorf("the log:\n%s", logged.String())
	}
	c.jobs[0].stopAt = time.Now().Add(-jobStopGrace)
	c.runJobs()
	c.runJobs()
	if runs, _ := c.JobRuns("com.phone.store", "updates"); runs != 1 || !c.jobs[0].Retry {
		t.Fatalf("ran again on the weak source: %d runs, retry %v", runs, c.jobs[0].Retry)
	}
}
