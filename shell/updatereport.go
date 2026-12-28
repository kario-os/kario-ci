package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/ota"
	"github.com/kario-os/kario/ota/bootstate"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// How an installed update went, for the update server's staged rollout
// (it raises the share of phones offered a version and pauses
// it when too many roll back). The shell remembers what it installed into
// which slot; once that slot is marked good, or the phone is back on the
// old one, it reports "good" or "rollback" with the rollout bucket,
// trying again while the shell runs (it starts before Wi-Fi or mobile data
// is up, and a rollback's report goes right then) and on later starts
// until the server has it. The keystore signs the report as this device
// (ota.Report): the server can check it came from a genuine phone and
// count each phone once; the report itself names none.
// A day after a good install, the time asleep counted, it reports again
// with the app crashes since (ota.KindDay), so a version that installs
// well but runs badly stops too.

type updateReport struct {
	Version string `json:"version"`
	Slot    string `json:"slot"`   // the slot it was installed into
	Server  string `json:"server"` // the update server it came from
	// At: when the install ended; the record of a later install, the same
	// version into the same slot too, has another.
	At      time.Time `json:"at,omitzero"`
	Outcome string    `json:"outcome,omitempty"`
	Bucket  int       `json:"bucket"`
	Kind    string    `json:"kind,omitempty"`
	// GoodAt: when the install was found good (the day report counts from).
	GoodAt  time.Time `json:"good_at,omitzero"`
	Crashes int       `json:"crashes,omitempty"`
	// Notes: the release notes, in the user's language, for the notice.
	Notes string `json:"notes,omitempty"`
	// Told: the user was told how the install went (once, not at each
	// start until the server has the report).
	Told bool `json:"told,omitempty"`
}

func (r updateReport) wire(att *ui.Attestation) ota.Report {
	return ota.Report{Version: r.Version, Outcome: r.Outcome, Bucket: r.Bucket, Kind: r.Kind, Crashes: r.Crashes, Attestation: att}
}

const (
	// reportWait: how long a start waits for the verdict on its slot.
	reportWait = 15 * time.Minute
	// dayAfter: when the second report goes.
	dayAfter = 24 * time.Hour
	// reportAgain: the wait before a report that did not get through goes
	// again, doubling up to reportAgainMax.
	reportAgain    = 5 * time.Second
	reportAgainMax = time.Hour
)

func (c *Core) reportPath() string {
	return filepath.Join(c.cfg.StateDir, "shell", "update-report.json")
}

func (c *Core) dayReportPath() string {
	return filepath.Join(c.cfg.StateDir, "shell", "update-day.json")
}

func (c *Core) rememberInstall(r updateReport) {
	if r.Server == "" || r.Slot == "" || r.Version == "" {
		return
	}
	raw, _ := json.Marshal(r)
	if err := c.writeUpdate(c.reportPath(), raw); err != nil {
		c.log.Printf("system update: %v", err)
	}
}

// updateOutcome reads the boot state: good once the installed slot was
// marked good, rollback once the phone runs the other slot, "" while the
// new slot is still on trial.
func updateOutcome(boot bootstate.State, slot string) string {
	switch {
	case boot.Booted == slot && boot.Good == slot:
		return ota.OutcomeGood
	case boot.Booted != "" && boot.Booted != slot:
		return ota.OutcomeRollback
	}
	return ""
}

// reportUpdate waits for the verdict on the last install and sends it,
// and the day report when one is due; a start that finds the last install
// rolled back or cut short has Settings say so, and one that sees it
// marked good tells the version the phone now runs; one started from the
// other slot because the good one failed verification says so, and one
// whose data partition was repaired as it started, or could be mounted
// only read-only, too. An install paused
// before the restart waits, paused, again. It keeps the room for the
// update's records.
func (c *Core) reportUpdate() {
	c.update.init()
	if _, why, _ := bootstate.Read(c.update.slots); why != "" {
		c.log.Printf("system update: %s", why)
	}
	c.tellFallback()
	c.tellReadOnly()
	c.tellDataCheck()
	c.interruptedInstall()
	c.pausedLeft()
	c.keepUpdateRoom()
	c.reportDay()
	raw, err := os.ReadFile(c.reportPath())
	if err != nil {
		return
	}
	var r updateReport
	if err := json.Unmarshal(raw, &r); err != nil {
		c.log.Printf("state: %s: %v; dropped", c.reportPath(), err)
		_ = os.Remove(c.reportPath())
		return
	}
	u := &c.update
	slots := u.slots
	if boot, _, _ := bootstate.Read(slots); !r.Told && updateOutcome(boot, r.Slot) == ota.OutcomeRollback {
		left := leftOff{"rollback", r.Version, r.Notes}
		u.left = left
		c.Post(func() { c.tellUpdate(left) })
		c.log.Printf("system update: %s did not come up on slot %s; the phone went back to the system before", r.Version, r.Slot)
		r.Told = true
		c.rememberInstall(r)
	}
	r.Bucket = c.updateBucket()
	go func() {
		deadline := time.Now().Add(reportWait)
		for time.Now().Before(deadline) {
			boot, _, _ := bootstate.Read(slots)
			if r.Outcome = updateOutcome(boot, r.Slot); r.Outcome != "" {
				break
			}
			time.Sleep(10 * time.Second)
		}
		if r.Outcome == "" {
			return
		}
		if r.Outcome == ota.OutcomeGood && !r.Told {
			r.Told = true
			c.rememberInstall(r)
			left := leftOff{"updated", r.Version, r.Notes}
			c.Post(func() { c.tellUpdate(left) })
			c.log.Printf("system update: %s came up on slot %s and was marked good", r.Version, r.Slot)
		}
		if err := c.sendReport(r, "report "+r.Version+" "+r.Outcome); err != nil {
			c.log.Printf("system update: report %s %s: %v (again at the next start)", r.Version, r.Outcome, err)
			return
		}
		if r.Outcome == ota.OutcomeGood {
			day := updateReport{Version: r.Version, Server: r.Server, Outcome: ota.OutcomeGood, Kind: ota.KindDay, GoodAt: time.Now()}
			raw, _ := json.Marshal(day)
			if err := c.writeUpdate(c.dayReportPath(), raw); err != nil {
				c.log.Printf("system update: %v", err)
			}
		}
		dropReport(c.reportPath(), r)
		c.log.Printf("system update: reported %s %s", r.Version, r.Outcome)
		c.Post(c.reportDay)
	}()
}

// sendReport posts r until the server takes it: one that did not get
// through (no network yet, a server error, too many requests) goes again
// after reportAgain, then twice as long each time, as long as the shell
// runs. A report the server refused as sent waits for the next start.
func (c *Core) sendReport(r updateReport, what string) error {
	for wait := reportAgain; ; wait = min(2*wait, reportAgainMax) {
		err := postReport(r, c.attestReport(r))
		var refused reportRefused
		if err == nil || errors.As(err, &refused) {
			return err
		}
		c.log.Printf("system update: %s: %v (again in %s)", what, err, wait)
		time.Sleep(wait)
		if c.stopping.Load() {
			return err
		}
	}
}

// dropReport removes the record at path once the server has r, unless the
// record of a later install replaced it meanwhile.
func dropReport(path string, r updateReport) {
	var on updateReport
	if raw, err := os.ReadFile(path); err == nil && json.Unmarshal(raw, &on) == nil &&
		(on.Version != r.Version || on.Slot != r.Slot || !on.At.Equal(r.At) || !on.GoodAt.Equal(r.GoodAt)) {
		return
	}
	_ = os.Remove(path)
}

// reportDay takes up the day report waiting in the state directory: it
// goes once its day is over (dayReportTick), with the app crashes recorded
// since the install was found good; a phone switched off meanwhile sends
// it at the next start. On the loop.
func (c *Core) reportDay() {
	raw, err := os.ReadFile(c.dayReportPath())
	if err != nil {
		return
	}
	var r updateReport
	if err := json.Unmarshal(raw, &r); err != nil || r.Kind != ota.KindDay {
		c.log.Printf("state: %s: %v (kind %q); dropped", c.dayReportPath(), err, r.Kind)
		_ = os.Remove(c.dayReportPath())
		return
	}
	c.update.day = &r
	c.dayReportTick(c.now())
}

// dayReportTick sends the day report waiting once its day is over by the
// shell's clock, which counts the time asleep: Go's timers stop while the
// system sleeps, and a phone asleep most of the day would report days
// late, after the rollout went on. From the shell's tick too.
func (c *Core) dayReportTick(now time.Time) {
	p := c.update.day
	if p == nil || now.Before(p.GoodAt.Add(dayAfter)) {
		return
	}
	c.update.day = nil
	r := *p
	r.Bucket = c.updateBucket()
	crashFile := c.crashFile()
	go func() {
		r.Crashes = crashesSince(crashFile, r.GoodAt)
		if err := c.sendReport(r, "day report "+r.Version); err != nil {
			c.log.Printf("system update: day report %s: %v (again at the next start)", r.Version, err)
			return
		}
		dropReport(c.dayReportPath(), r)
		c.log.Printf("system update: reported %s a day on: %d app crashes", r.Version, r.Crashes)
	}()
}

// crashesSince counts the crash records after t (read from the file: the
// records belong to the loop).
func crashesSince(path string, t time.Time) int {
	var recs []CrashRecord
	raw, _ := os.ReadFile(path)
	_ = json.Unmarshal(raw, &recs)
	n := 0
	for _, r := range recs {
		if r.Time.After(t) {
			n++
		}
	}
	return n
}

// attestReport has the keystore sign the report as this device. Without
// it the report goes unsigned: a server that wants signatures refuses it,
// and the next start tries again.
func (c *Core) attestReport(r updateReport) *ui.Attestation {
	if c.broker == nil {
		return nil
	}
	var att ui.Attestation
	nonce := ota.ReportNonce(r.wire(nil))
	if err := c.broker.rpc(svc.Keystored, svc.KeyAttest, map[string]string{"app": ota.ReportApp, "nonce": nonce}, &att); err != nil {
		c.log.Printf("system update: report not signed: %v", err)
		return nil
	}
	return &att
}

func postReport(r updateReport, att *ui.Attestation) error {
	body, _ := json.Marshal(r.wire(att))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(r.Server, "/")+"/report", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode/100 == 2:
		return nil
	case resp.StatusCode/100 == 4 && resp.StatusCode != http.StatusRequestTimeout && resp.StatusCode != http.StatusTooManyRequests:
		return reportRefused(resp.Status)
	}
	return fmt.Errorf("update server: %s", resp.Status)
}

// reportRefused: the server answered that it does not take the report as
// sent (a 4xx but 408 and 429); sending it again at once would not change
// that.
type reportRefused string

func (s reportRefused) Error() string { return "update server: " + string(s) }
