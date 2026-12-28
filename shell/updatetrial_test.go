package shell

import (
	"encoding/json"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// A new system on trial that did not pass its health check (ota-healthy's
// record beside the health file): the shell takes the restart at once,
// the screen on or off, so phone-ota-unhealthy leaves it to the shell;
// Settings and an install, from Settings or the computer, say why. It
// restarts into the slot's next try once nobody is using the phone, as
// the night's restart judges it: not with the screen on, in a call or with
// an alarm due within the hour. A restart the system refused is tried
// again a quarter of an hour later, not at every tick. Each restart asked
// for is said in the journal too, which outlives the restart.
func TestTrialFailedRestart(t *testing.T) {
	rauc, err := exec.LookPath("true")
	if err != nil {
		t.Fatal(err)
	}
	c := updateCore(t, rauc)
	logged := &syncBuffer{}
	c.log = log.New(logged, "", 0)
	journal := screenLogTo(t)
	_ = os.WriteFile(filepath.Join(c.update.slots, "boot"), []byte("slot=b\ngood=a\ntries=2\nbooted=b\n"), 0o644)
	run := t.TempDir()
	record, claim := filepath.Join(run, "trial-failed"), filepath.Join(run, "trial-failed.shell")
	c.update.restart = nil
	refuse, calls := fakeSystemctl(t)
	ran := 0
	defer func() { waitSystemctl(t, calls, ran) }()
	idle := func() { pumpFor(c, 100*time.Millisecond, func() bool { return false }) }
	c.CheckHealth(filepath.Join(run, "healthy"), "")
	idle()

	c.screen.off = true
	c.updateTick()
	if _, err := os.Stat(claim); err == nil || calls() != 0 {
		t.Fatalf("without the record: claimed (%v), systemctl ran %d times", err, calls())
	}

	c.screen.off = false
	_ = os.WriteFile(record, []byte("the shell did not come up with its renderer and an app\n"), 0o644)
	c.updateTick()
	if _, err := os.Stat(claim); err != nil {
		t.Fatalf("the restart not taken: %v", err)
	}
	said := tr.T("The new system did not pass its check after the restart; the phone restarts by itself while not in use to try it again, and goes back to the previous system if it keeps failing")
	var st map[string]any
	if raw, _ := json.Marshal(c.updateStatus()); json.Unmarshal(raw, &st) != nil || st["trial_failed"] != said {
		t.Fatalf("Settings reads %s", raw)
	}
	c.update.offer = &updateOffer{Version: "0.9.0", URL: "phone.raucb"}
	var refused error
	c.updateInstall(func(_ any, err error) { refused = err })
	if refused == nil || refused.Error() != said {
		t.Fatalf("an install answered %v", refused)
	}
	if err := c.sideloadable(); err == nil || !strings.Contains(err.Error(), "did not pass its health check (the shell did not come up with its renderer and an app)") {
		t.Fatalf("a sideload answered %v", err)
	}

	c.screen.off = true
	c.cells = map[string]ui.TelCall{"c1": {ID: "c1", State: "active"}}
	c.updateTick()
	c.cells = nil
	c.alarms = &alarmStore{path: filepath.Join(t.TempDir(), "alarms.json")}
	_, _ = c.alarms.set("com.phone.clock", uiAlarm(c.now().Add(30*time.Minute)), c.now())
	c.updateTick()
	idle()
	if calls() != 0 {
		t.Fatalf("restarted with the screen on, in a call or with an alarm due: systemctl ran %d times", calls())
	}
	c.alarms.list = nil

	refuse(true)
	ran++
	c.updateTick()
	waitSystemctl(t, calls, ran)
	if !pumpFor(c, raceScale*5*time.Second, func() bool { return strings.Contains(logged.String(), "refused the restart") }) {
		t.Fatalf("the refusal not heard: %s", logged)
	}
	c.SetClockSkew(5 * time.Minute)
	c.updateTick()
	idle()
	if calls() != ran {
		t.Fatalf("tried again at once: systemctl ran %d times", calls())
	}
	refuse(false)
	c.SetClockSkew(nightRestartAgain - 5*time.Minute)
	ran++
	c.updateTick()
	waitSystemctl(t, calls, ran)
	idle()
	c.updateTick()
	idle()
	if calls() != ran {
		t.Fatalf("asked again while the restart was under way: systemctl ran %d times", calls())
	}
	if n := strings.Count(journal.String(), "phone-shell: system update: restarting into the next try of the slot on trial: the phone is not in use\n"); n != ran {
		t.Fatalf("%d restarts asked, %d said in the journal:\n%s", ran, n, journal)
	}
}

// A record still empty (r169's emulator: a tick between its creation and
// its line) is not taken yet: the next tick takes it with its reason.
func TestTrialFailedRecordStillEmpty(t *testing.T) {
	rauc, err := exec.LookPath("true")
	if err != nil {
		t.Fatal(err)
	}
	c := updateCore(t, rauc)
	logged := &syncBuffer{}
	c.log = log.New(logged, "", 0)
	_ = os.WriteFile(filepath.Join(c.update.slots, "boot"), []byte("slot=b\ngood=a\ntries=2\nbooted=b\n"), 0o644)
	run := t.TempDir()
	record, claim := filepath.Join(run, "trial-failed"), filepath.Join(run, "trial-failed.shell")
	c.update.restart = nil
	c.CheckHealth(filepath.Join(run, "healthy"), "")
	pumpFor(c, 100*time.Millisecond, func() bool { return false })

	_ = os.WriteFile(record, nil, 0o644)
	c.updateTick()
	if _, err := os.Stat(claim); err == nil || strings.Contains(logged.String(), "did not pass its health check") {
		t.Fatalf("an empty record taken (claimed: %v):\n%s", err == nil, logged)
	}
	_ = os.WriteFile(record, []byte("telephonyd is not running\n"), 0o644)
	c.updateTick()
	if _, err := os.Stat(claim); err != nil {
		t.Fatalf("the record with its reason not taken: %v", err)
	}
	if !strings.Contains(logged.String(), "did not pass its health check (telephonyd is not running)") {
		t.Fatalf("the reason not said:\n%s", logged)
	}
}

// The shell takes the restart by the names ota-healthy writes and
// phone-ota-unhealthy waits for, beside the health file the display
// service gives it.
func TestTrialFailedNames(t *testing.T) {
	for _, f := range []struct{ path, want string }{
		{filepath.Join("..", "yocto", "meta-phone", "recipes-phone", "phone-ota", "files", "ota-healthy"), " /run/phone/trial-failed.new /run/phone/trial-failed\n"},
		{filepath.Join("..", "yocto", "meta-phone", "recipes-phone", "phone-ota", "files", "ota-unhealthy"), "[ -e /run/phone/trial-failed.shell ]"},
		{filepath.Join("..", "yocto", "meta-phone", "recipes-phone", "phone-fw", "files", "phone-display.service"), "--health-file /run/phone/healthy\n"},
	} {
		if raw, err := os.ReadFile(f.path); err != nil || !strings.Contains(string(raw), f.want) {
			t.Errorf("%s: no %q (%v)", f.path, f.want, err)
		}
	}
}
