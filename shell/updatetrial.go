package shell

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A new system on trial that does not pass the update health check
// (phone-ota's ota-healthy, 25-system-update.md §2) restarts into its next
// try by itself; once its tries are spent the phone starts the last good
// system. ota-healthy writes why into trialFailedFile next to the health
// file. The shell up on the display takes the restart, which it says in
// trialClaimFile (without that phone-ota-unhealthy restarts the phone 30 s
// later), and restarts once nobody is using the phone, as the night's
// restart judges it: the screen off, no call, no alarm due within
// nightAlarmMargin. A restart the system refused is tried again
// nightRestartAgain later. Meanwhile Settings' update page and an install
// say so.
const (
	trialFailedFile = "trial-failed"
	trialClaimFile  = "trial-failed.shell"
)

// trialRestart: the record looked for ("" without a health file); once it
// is there, why the check failed; whether a restart is under way and when
// the system last refused one.
type trialRestart struct {
	file    string
	failed  bool
	why     string
	asked   bool
	refused time.Time
}

// text says that the check failed and what happens now; "" before.
func (t *trialRestart) text() string {
	if !t.failed {
		return ""
	}
	return tr.T("The new system did not pass its check after the restart; the phone restarts by itself while not in use to try it again, and goes back to the previous system if it keeps failing")
}

// trialTick takes the restart once the record is there, and restarts when
// nobody is using the phone; from the update tick. The restart's line goes
// to the journal too: shell.log in /run goes with the restart.
func (c *Core) trialTick(now time.Time) {
	t := &c.update.trial
	if t.file == "" {
		return
	}
	if !t.failed {
		raw, err := os.ReadFile(t.file)
		if err != nil {
			return
		}
		// ota-healthy always writes a reason: an empty record is one still
		// being written (an older ota-healthy wrote it in place).
		why := strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0])
		if why == "" {
			return
		}
		t.failed, t.why = true, why
		if err := os.WriteFile(filepath.Join(filepath.Dir(t.file), trialClaimFile), nil, 0o644); err != nil {
			c.log.Printf("system update: %v", err)
		}
		st := c.updateStatus()
		c.log.Printf("system update: slot %s on trial did not pass its health check (%s): restarting into its next try once the phone is not in use; slot %s is the one to go back to", st.Slot, t.why, st.Good)
	}
	if t.asked || !c.screen.off || c.anyCall() || c.alarmWithin(now, nightAlarmMargin) || ago(now, t.refused) < nightRestartAgain {
		return
	}
	t.asked = true
	c.screenLog("system update: restarting into the next try of the slot on trial: the phone is not in use")
	c.systemReboot(func(err error) {
		if err == nil {
			return
		}
		t.asked, t.refused = false, c.now()
		c.log.Printf("system update: the system refused the restart into the next try: %v; trying again in %s", err, nightRestartAgain)
	})
}
