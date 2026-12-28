package shell

import (
	"crypto/rand"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/ota"
)

// reportServer serves h as an update server under a path of its own, the
// URL it returns. A shell of another test, or of another test binary on
// the same machine, may still be sending its report to a server since
// closed whose port this one was given: that report is not this test's.
func reportServer(t *testing.T, h http.HandlerFunc) string {
	at := "/" + rand.Text()
	srv := httptest.NewServer(http.StripPrefix(at, h))
	t.Cleanup(srv.Close)
	return srv.URL + at
}

// A report that did not get through goes again while the shell runs, not
// only at the next start: the shell starts before Wi-Fi or mobile data is
// up, and a rollback's report goes right then. Once the server has it, the
// record of a later install written meanwhile (the same version into the
// same slot again, an install that ended later) stays for its own report.
func TestReportRetried(t *testing.T) {
	var posts atomic.Int32
	got := make(chan ota.Report, 4)
	url := reportServer(t, func(w http.ResponseWriter, r *http.Request) {
		if posts.Add(1) == 1 {
			panic(http.ErrAbortHandler)
		}
		var rep ota.Report
		if json.NewDecoder(r.Body).Decode(&rep) == nil {
			got <- rep
		}
	})
	c := updateCore(t, "true")
	logs := &syncBuffer{}
	c.log = log.New(logs, "", 0)
	record := func(at, notes string) string {
		return `{"version":"0.8.0","slot":"b","server":"` + url + `","at":"` + at + `","notes":"` + notes + `"}`
	}
	_ = os.WriteFile(c.reportPath(), []byte(record("2026-12-10T01:00:00Z", "first")), 0o600)
	c.reportUpdate()
	for end := time.Now().Add(raceScale * 10 * time.Second); posts.Load() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no report sent")
		}
	}
	_ = os.WriteFile(c.reportPath(), []byte(record("2026-12-11T01:00:00Z", "again")), 0o600)
	select {
	case rep := <-got:
		if rep.Version != "0.8.0" || rep.Outcome != ota.OutcomeRollback {
			t.Fatalf("reported %+v", rep)
		}
	case <-time.After(raceScale * time.Minute):
		t.Fatalf("the report did not go again: %d posts; %s", posts.Load(), logs)
	}
	for end := time.Now().Add(raceScale * 10 * time.Second); !strings.Contains(logs.String(), "reported 0.8.0 rollback"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not done after the server took it: %s", logs)
		}
	}
	var r updateReport
	if raw, err := os.ReadFile(c.reportPath()); err != nil || json.Unmarshal(raw, &r) != nil || r.Notes != "again" {
		t.Fatalf("the later install's record went with the report: %s %v", raw, err)
	}
}

// A report that did not get through goes again only while the shell runs:
// once it stops, the report waits for the next start. A test's shell stops
// with its test (updateCore, restarted), and sends nothing to a server of
// a later test given the closed server's port.
func TestReportEndsWithTheShell(t *testing.T) {
	var posts atomic.Int32
	url := reportServer(t, func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		http.Error(w, "busy", http.StatusServiceUnavailable)
	})
	c := updateCore(t, "true")
	logs := &syncBuffer{}
	c.log = log.New(logs, "", 0)
	c.rememberInstall(updateReport{Version: "0.8.0", Slot: "b", Server: url})
	c.reportUpdate()
	for end := time.Now().Add(raceScale * 10 * time.Second); posts.Load() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no report sent")
		}
	}
	c.stopping.Store(true)
	for end := time.Now().Add(reportAgain + raceScale*10*time.Second); !strings.Contains(logs.String(), "(again at the next start)"); time.Sleep(5 * time.Millisecond) {
		if n := posts.Load(); n > 1 {
			t.Fatalf("sent again after the shell stopped: %d posts; %s", n, logs)
		}
		if time.Now().After(end) {
			t.Fatalf("still sending after the shell stopped: %s", logs)
		}
	}
	if n := posts.Load(); n != 1 {
		t.Fatalf("%d posts; %s", n, logs)
	}
}

// The day report goes once its day is over by the clock, the time the
// phone slept counted: Go's timers stop while the system sleeps, so a phone
// asleep most of the day reported days late, after the rollout's next
// steps. The shell's clock moved on stands for the time asleep.
func TestDayReportAfterSleep(t *testing.T) {
	got := make(chan ota.Report, 2)
	url := reportServer(t, func(w http.ResponseWriter, r *http.Request) {
		var rep ota.Report
		if json.NewDecoder(r.Body).Decode(&rep) == nil {
			got <- rep
		}
	})
	c := updateCore(t, "true")
	day, _ := json.Marshal(updateReport{Version: "0.8.0", Server: url, Outcome: ota.OutcomeGood, Kind: ota.KindDay, GoodAt: time.Now().Add(-23 * time.Hour)})
	_ = os.WriteFile(c.dayReportPath(), day, 0o600)
	c.reportDay()
	c.updateTick()
	select {
	case rep := <-got:
		t.Fatalf("reported before the day was over: %+v", rep)
	case <-time.After(200 * time.Millisecond):
	}
	c.clockSkew = 2 * time.Hour
	c.updateTick()
	select {
	case rep := <-got:
		if rep.Kind != ota.KindDay || rep.Version != "0.8.0" {
			t.Fatalf("day report %+v", rep)
		}
	case <-time.After(raceScale * 10 * time.Second):
		t.Fatal("no day report once the day was over by the clock")
	}
}
