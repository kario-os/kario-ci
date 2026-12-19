package shell

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	halpower "github.com/kario-os/kario/hal/power"
	"github.com/kario-os/kario/ota"
	"github.com/kario-os/kario/ota/bootstate"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// restarted is c's shell started again on the same phone, the kernel's boot
// named boot ("" the same boot).
func restarted(t *testing.T, c *Core, boot string) *Core {
	t.Helper()
	if boot != "" {
		setBootID(t, boot)
	}
	c2 := &Core{cfg: c.cfg, log: log.New(io.Discard, "", 0), ev: make(chan func(), 64)}
	c2.update.slots, c2.update.rauc, c2.update.deltaLog, c2.update.stopFile = c.update.slots, c.update.rauc, c.update.deltaLog, c.update.stopFile
	c2.powerOverride = c.powerOverride
	c2.reportUpdate()
	return c2
}

func setBootID(t *testing.T, id string) {
	t.Helper()
	f := filepath.Join(t.TempDir(), "boot_id")
	_ = os.WriteFile(f, []byte(id+"\n"), 0o644)
	old := bootIDFile
	bootIDFile = f
	t.Cleanup(func() { bootIDFile = old })
}

// fakeRaucBus puts first on PATH a busctl that reads RAUC's service as
// say last set it: its operation, last error and percent, as busctl
// prints them; with no operation, as busctl fails when the service does
// not run.
func fakeRaucBus(t *testing.T) (say func(operation, lastError string, percent int)) {
	t.Helper()
	bin := t.TempDir()
	answer := filepath.Join(bin, "answer")
	writeScript(t, filepath.Join(bin, "busctl"), "#!/bin/sh\n"+
		"[ \"$*\" = '--system --auto-start=no --json=short get-property de.pengutronix.rauc / de.pengutronix.rauc.Installer Operation LastError Progress' ] || { echo \"busctl $*: not RAUC's properties\" >&2; exit 2; }\n"+
		"[ -s "+answer+" ] || { echo 'Failed to get property Operation on interface de.pengutronix.rauc.Installer: The name de.pengutronix.rauc was not provided by any .service files' >&2; exit 1; }\n"+
		"cat "+answer+"\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func(operation, lastError string, percent int) {
		var raw []byte
		if operation != "" {
			q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
			raw = fmt.Appendf(nil, "{\"type\":\"s\",\"data\":%s}\n{\"type\":\"s\",\"data\":%s}\n{\"type\":\"(isi)\",\"data\":[%d,\"Copying image to rootfs.1\",2]}\n",
				q(operation), q(lastError), percent)
		}
		_ = os.WriteFile(answer, raw, 0o644)
	}
}

// Off the charger with the battery under updateBattery, an install the
// user starts is refused with what to do; on the charger, or at the
// threshold, it goes on.
func TestInstallLowBattery(t *testing.T) {
	dir := t.TempDir()
	rauc, calls := fakeRauc(t, dir, "", "")
	c := updateCore(t, rauc)
	c.powerOverride = &Power{Level: 15}
	st, err := installOffer(t, c, "")
	want := tr.T("The battery is at %d%%: charge it to %d%% or connect the charger to install the update", 15, updateBattery)
	if err == nil || err.Error() != want || st == nil || st.State != "failed" || st.Error != want {
		t.Fatalf("at 15%% off the charger: %+v %v", st, err)
	}
	if _, err := os.Stat(calls); err == nil {
		t.Fatal("rauc ran at 15% off the charger")
	}
	for _, pw := range []Power{{Level: 15, Charging: true}, {Level: updateBattery}} {
		c := updateCore(t, rauc)
		c.powerOverride = &pw
		if st, err := installOffer(t, c, ""); err != nil || st.State != "installed" {
			t.Fatalf("%+v: %+v %v", pw, st, err)
		}
	}
}

// Before a QCM6490 phone's battery first answers (hal/power's
// Supply.NotReady, a few seconds after the ADSP boots), its level says
// nothing: Settings' install, a sideload and the automatic update are not
// held back for the battery. While the ADSP restarts the battery's last
// reading counts: 15% off the charger refuses as it did. Before, each was
// refused with "the battery is at 0%".
func TestInstallBeforeTheBatteryAnswers(t *testing.T) {
	dir := t.TempDir()
	rauc, _ := fakeRauc(t, dir, "", "")
	set := battmgrStandIn(t)
	machine := func() *Core {
		c := updateCore(t, rauc)
		c.powerOverride = nil
		return c
	}
	if st, err := installOffer(t, machine(), ""); err != nil || st.State != "installed" {
		t.Fatalf("Settings' install: %+v %v", st, err)
	}
	if err := machine().sideloadable(); err != nil {
		t.Fatalf("a sideload: %v", err)
	}
	if why := machine().autoBlocked(); why != "" {
		t.Fatalf("the automatic update: %q", why)
	}
	c := machine()
	set(halpower.Supply{Level: 15, Plug: true})
	c.power()
	set(halpower.Supply{NotReady: true})
	st, err := installOffer(t, c, "")
	want := tr.T("The battery is at %d%%: charge it to %d%% or connect the charger to install the update", 15, updateBattery)
	if err == nil || err.Error() != want || st == nil || st.State != "failed" {
		t.Fatalf("at 15%% off the charger, then not answering: %+v %v", st, err)
	}
}

// The 6T's bq27411 failing a read of its level while the PMI8998 answers
// (hal/power's Supply.NoLevel): with no level read since the Shell
// started, Settings' install and a sideload are not held back for the
// battery; after 60% off the charger they go by it; after 15% Settings'
// install is refused as at 15%. Before, each was refused with "the
// battery is at 0%".
func TestInstallWithAFailedGaugeRead(t *testing.T) {
	dir := t.TempDir()
	rauc, _ := fakeRauc(t, dir, "", "")
	set := battmgrStandIn(t)
	machine := func() *Core {
		c := updateCore(t, rauc)
		c.powerOverride = nil
		return c
	}
	noLevel := halpower.Supply{NoLevel: true, Plug: true}
	set(noLevel)
	if st, err := installOffer(t, machine(), ""); err != nil || st.State != "installed" {
		t.Fatalf("Settings' install, no level read yet: %+v %v", st, err)
	}
	if err := machine().sideloadable(); err != nil {
		t.Fatalf("a sideload, no level read yet: %v", err)
	}
	for level, refused := range map[int]bool{60: false, 15: true} {
		c := machine()
		set(halpower.Supply{Level: level, Plug: true})
		c.power()
		set(noLevel)
		st, err := installOffer(t, c, "")
		want := tr.T("The battery is at %d%%: charge it to %d%% or connect the charger to install the update", level, updateBattery)
		switch {
		case refused && (err == nil || err.Error() != want || st == nil || st.State != "failed"):
			t.Errorf("at %d%% off the charger, then a failed read: %+v %v", level, st, err)
		case !refused && (err != nil || st == nil || st.State != "installed"):
			t.Errorf("at %d%% off the charger, then a failed read: %+v %v", level, st, err)
		}
	}
}

// Without updateSpace free where the slots' state is, an install is
// refused with what to do, before RAUC runs, and an automatic one does not
// start; with it, or where the space cannot be read, it goes on.
func TestInstallNoSpace(t *testing.T) {
	free, ferr := uint64(1<<20), error(nil)
	old := slotsFree
	slotsFree = func(string) (uint64, error) { return free, ferr }
	t.Cleanup(func() { slotsFree = old })
	dir := t.TempDir()
	rauc, calls := fakeRauc(t, dir, "", "")
	c := updateCore(t, rauc)
	st, err := installOffer(t, c, "")
	want := tr.T("Not enough storage: %s free, about %s needed. Free some space and try again.", sizeText(1<<20), sizeText(updateSpace))
	if err == nil || err.Error() != want || st == nil || st.State != "failed" || st.Error != want {
		t.Fatalf("with 1 MB free: %+v %v", st, err)
	}
	if _, err := os.Stat(calls); err == nil {
		t.Fatal("rauc ran with 1 MB free")
	}
	var why string
	c.autoConditions(func(w string) { why = w })
	if !strings.HasPrefix(why, "not enough storage") || pauseText(why) != tr.T("The automatic update is paused: storage is full; it goes on once space is freed") {
		t.Fatalf("automatic: %q (%q)", why, pauseText(why))
	}
	for _, f := range []struct {
		free uint64
		err  error
	}{{updateSpace, nil}, {0, syscall.EIO}} {
		free, ferr = f.free, f.err
		c := updateCore(t, rauc)
		if st, err := installOffer(t, c, ""); err != nil || st.State != "installed" {
			t.Fatalf("%d free (%v): %+v %v", f.free, f.err, st, err)
		}
	}
}

// An install the phone's restart cut short (RAUC's with it) is told at the
// next start, once, and Settings offers the same update again without a
// new check; the shell restarting alone in the same boot finds it still
// under way (TestInterruptedShellAlone), an install that ended says
// nothing.
func TestInterruptedInstall(t *testing.T) {
	setBootID(t, "boot-1")
	fakeRaucBus(t)("installing", "", 10)
	dir := t.TempDir()
	rauc, _ := fakeRauc(t, dir, "", "")
	c := updateCore(t, rauc)
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	c.update.install = func(string, func(string)) (string, error) { <-hold; return "", io.EOF }
	offer := &updateOffer{Version: "0.8.0", URL: "http://x/full.raucb", Size: 1234, Notes: "Faster start",
		Delta: &updateDelta{From: "0.7.0", URL: "http://x/delta.raucb"}}
	c.update.offer = offer
	c.updateInstall(func(any, error) {})
	if _, err := os.Stat(c.installingPath()); err != nil || c.update.state != "installing" {
		t.Fatalf("installing %s, nothing kept: %v", c.update.state, err)
	}
	same := restarted(t, c, "")
	if st := same.updateStatus(); st.State != "installing" || st.Error != "" {
		t.Fatalf("the shell restarted in the same boot: %+v", st)
	}

	c.noteInstalling(true)
	c2 := restarted(t, c, "boot-2")
	want := tr.T("Installing %s did not finish: the phone turned off or restarted meanwhile. The system is unchanged; install the update again.", "0.8.0")
	if st := c2.updateStatus(); st.State != "failed" || st.Error != want || st.Slot != "a" {
		t.Fatalf("after the power cut: %+v", st)
	}
	if st := c2.updateStatus(); st.Available == nil || st.Available.Version != "0.8.0" || st.Available.Size != 1234 || st.Available.Notes != "Faster start" {
		t.Fatalf("not offered again after the power cut: %+v", st.Available)
	}
	if o := c2.update.offer; o == nil || o.URL != offer.URL || o.Delta == nil || *o.Delta != *offer.Delta {
		t.Fatalf("offered %+v, not the offer installing", o)
	}
	if again := restarted(t, c2, "boot-3"); again.updateStatus().Error != "" {
		t.Fatalf("told again: %+v", again.updateStatus())
	}
	// Installing again clears it.
	c2.update.install = nil
	if st, err := installOffer(t, c2, ""); err != nil || st.State != "installed" || st.Error != "" {
		t.Fatalf("installed again: %+v %v", st, err)
	}
	if _, err := os.Stat(c2.installingPath()); err == nil {
		t.Fatal("kept after the install ended")
	}
	if st := restarted(t, c2, "boot-4").updateStatus(); st.State != "idle" || st.Error != "" {
		t.Fatalf("after an install that ended: %+v", st)
	}
}

// A power cut once RAUC had made the new slot primary, before rauc install
// returned: the phone starts it, nothing was cut short, and the install is
// remembered as one that ended: told and reported once that slot is marked
// good (or rolled back from).
func TestInterruptedInstallDone(t *testing.T) {
	hits := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rep ota.Report
		_ = json.NewDecoder(r.Body).Decode(&rep)
		hits <- rep.Outcome
		http.Error(w, "busy", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	setBootID(t, "boot-1")
	c := updateCore(t, "true")
	c.cfg.UpdateURL = srv.URL
	c.update.version, c.update.notes = "0.8.0", "Faster start"
	c.noteInstalling(true)
	_ = os.WriteFile(filepath.Join(c.update.slots, "boot"), []byte("slot=b\ngood=a\ntries=2\nbooted=b\n"), 0o644)
	c.cfg.UpdateURL = ""
	if st := restarted(t, c, "boot-2").updateStatus(); st.Error != "" || st.Available != nil {
		t.Fatalf("on the new slot: %+v", st)
	}
	var r updateReport
	if _, err := statefile.ReadJSON(c.reportPath(), &r); err != nil || r.Version != "0.8.0" || r.Slot != "b" || r.Server != srv.URL || r.Notes != "Faster start" {
		t.Fatalf("the install that ended is not remembered: %+v %v", r, err)
	}
	_ = os.WriteFile(filepath.Join(c.update.slots, "boot"), []byte("slot=b\ngood=b\ntries=0\nbooted=b\n"), 0o644)
	c3 := restarted(t, c, "boot-3")
	c3.apps = []*App{{M: &Manifest{ID: healthApp, Name: "Settings"}}}
	pumpUntil(t, c3, func() bool { return updateNotice(c3) != nil })
	if n := updateNotice(c3); n.Title != tr.T("Updated to %s", "0.8.0") {
		t.Fatalf("notified %+v", n)
	}
	if got := <-hits; got != ota.OutcomeGood {
		t.Fatalf("reported %q", got)
	}
}

// The shell alone restarted (a crash, the watchdog) while RAUC installed:
// RAUC's service, outside the shell's unit, goes on. The new shell keeps
// the install under way with RAUC's percent, neither installable again
// nor pausable, and asks RAUC again until it ends. Installed, the restart
// is offered as after an automatic install, and the install remembered
// with the record's version, notes and slot: once the phone restarted
// into it and the new system was marked good, it is told and reported.
func TestInterruptedShellAlone(t *testing.T) {
	hits := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rep ota.Report
		_ = json.NewDecoder(r.Body).Decode(&rep)
		hits <- rep.Outcome
		http.Error(w, "busy", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	say := fakeRaucBus(t)
	setBootID(t, "boot-1")
	c := updateCore(t, "true")
	c.cfg.UpdateURL = srv.URL
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	c.update.install = func(string, func(string)) (string, error) { <-hold; return "", io.EOF }
	c.update.offer = &updateOffer{Version: "0.8.0", URL: "http://x/full.raucb", Notes: "Faster start"}
	c.updateInstall(func(any, error) {})

	say("installing", "", 40)
	c2 := restarted(t, c, "")
	c2.sys = &App{M: &Manifest{ID: "system", Name: "System"}, running: true, ready: true, system: true}
	if st := c2.updateStatus(); st.State != "installing" || st.Error != "" {
		t.Fatalf("the shell restarted while RAUC installs: %+v", st)
	}
	pumpUntil(t, c2, func() bool { return c2.update.percent == 40 })
	if st := c2.updateStatus(); st.State != "installing" || st.Progress == nil || st.Progress.Percent != 40 {
		t.Fatalf("RAUC at 40%%: %+v", st)
	}
	if _, err := os.Stat(c.installingPath()); err != nil {
		t.Fatalf("the record dropped while RAUC installs: %v", err)
	}
	var err error
	c2.updateInstall(func(_ any, e error) { err = e })
	if err == nil || err.Error() != "an update is being installed" {
		t.Fatalf("installed again while RAUC installs: %v", err)
	}
	c2.updatePause(func(_ any, e error) { err = e })
	if err == nil || err.Error() != tr.T("This download cannot be paused") {
		t.Fatalf("paused while RAUC installs: %v", err)
	}

	_ = os.WriteFile(filepath.Join(c.update.slots, "boot"), []byte("slot=b\ngood=a\ntries=3\nbooted=a\n"), 0o644)
	say("idle", "", 100)
	c2.SetClockSkew(raucLook)
	c2.updateTick()
	pumpUntil(t, c2, func() bool { return c2.update.state != "installing" })
	if st := c2.updateStatus(); st.State != "installed" || st.Pending != "b" || st.Error != "" {
		t.Fatalf("RAUC finished: %+v", st)
	}
	var told *ui.Notification
	for _, n := range c2.notifs {
		if n.app == c2.sys && n.n.ID == updateNotif {
			told = &n.n
		}
	}
	if told == nil || told.Title != tr.T("System update installed") ||
		told.Body != tr.T("%s is ready. Restart now, or tonight while the phone is not in use.", "0.8.0") ||
		len(told.Actions) != 2 || told.Actions[0].ID != "restart" || told.Actions[1].ID != "tonight" {
		t.Fatalf("notified %+v", told)
	}
	var r updateReport
	if _, err := statefile.ReadJSON(c.reportPath(), &r); err != nil || r.Version != "0.8.0" || r.Slot != "b" || r.Server != srv.URL || r.Notes != "Faster start" {
		t.Fatalf("not remembered for the report: %+v %v", r, err)
	}
	if _, err := os.Stat(c.installingPath()); err == nil {
		t.Fatal("the record kept after RAUC finished")
	}

	_ = os.WriteFile(filepath.Join(c.update.slots, "boot"), []byte("slot=b\ngood=b\ntries=0\nbooted=b\n"), 0o644)
	c3 := restarted(t, c2, "boot-2")
	c3.apps = []*App{{M: &Manifest{ID: healthApp, Name: "Settings"}}}
	pumpUntil(t, c3, func() bool { return updateNotice(c3) != nil })
	if n := updateNotice(c3); n.Title != tr.T("Updated to %s", "0.8.0") {
		t.Fatalf("after the restart: notified %+v", n)
	}
	if got := <-hits; got != ota.OutcomeGood {
		t.Fatalf("reported %q", got)
	}
}

// The install RAUC failed after the shell alone restarted failed for
// RAUC's reason (its LastError), the offer installable again. RAUC no
// longer running (its error gone with it), the install ended well only
// where RAUC made the slot it wrote the next start. A bundle from the
// update server streamed through the proxy that ended with the old
// shell: what RAUC says of a stream that broke (an I/O error, a chunk
// found nowhere, nothing; on QEMU it died of SIGBUS, leaving no reason)
// is the download's, a reason it names its own; of a bundle on the phone
// (sideloaded), RAUC's reading stands.
func TestInterruptedShellAloneFailed(t *testing.T) {
	say := fakeRaucBus(t)
	const server, sideloaded = "http://x/full.raucb", "/data/shell/sideload.raucb"
	for _, tc := range []struct {
		name, bundle, op, lastError, boot, state, err string
	}{
		{"failed", server, "idle", "Failed to stream bundle http://127.0.0.1:41583/full.raucb: Couldn't connect to server", "", "failed", tr.T("Downloading the update failed")},
		{"the stream broke: an I/O error", server, "idle", "Installation error: Failed updating slot rootfs.1: failed to read: Input/output error", "", "failed", tr.T("Downloading the update failed")},
		{"the stream broke: a chunk found nowhere", server, "idle", "Installation error: Failed updating slot rootfs.1: no chunk with required hash found", "", "failed", tr.T("Downloading the update failed")},
		{"the stream broke: no reason", server, "idle", "", "", "failed", tr.T("Downloading the update failed")},
		{"not running", server, "", "", "", "failed", tr.T("Downloading the update failed")},
		{"a reason RAUC names", server, "idle", "Compatible mismatch: Expected 'phone-qemuarm64' but bundle manifest has 'phone-fajita'", "", "failed", tr.T("This update is not for this device")},
		{"sideloaded: no reason", sideloaded, "idle", "", "", "failed", tr.T("Installation failed")},
		{"sideloaded: an I/O error", sideloaded, "idle", "Installation error: Failed updating slot rootfs.1: failed to read: Input/output error", "", "failed", tr.T("The update is damaged; it was not installed")},
		{"not running, the slot written the next start", server, "", "", "slot=b\ngood=a\ntries=3\nbooted=a\n", "installed", ""},
	} {
		setBootID(t, "boot-1")
		c := updateCore(t, "true")
		c.cfg.UpdateURL = "http://x"
		c.update.version, c.update.notes = "0.8.0", "Faster start"
		c.update.offer = &updateOffer{Version: "0.8.0", URL: tc.bundle}
		c.noteInstalling(true)
		if tc.boot != "" {
			_ = os.WriteFile(filepath.Join(c.update.slots, "boot"), []byte(tc.boot), 0o644)
		}
		say(tc.op, tc.lastError, 0)
		c2 := restarted(t, c, "")
		if st := c2.updateStatus(); st.State != "installing" {
			t.Fatalf("%s: the shell restarted while RAUC installs: %+v", tc.name, st)
		}
		pumpUntil(t, c2, func() bool { return c2.update.state != "installing" })
		st := c2.updateStatus()
		if st.State != tc.state || st.Error != tc.err {
			t.Fatalf("%s: %+v", tc.name, st)
		}
		if tc.state == "failed" && tc.bundle == server && (st.Available == nil || st.Available.Version != "0.8.0") {
			t.Fatalf("%s: not offered again: %+v", tc.name, st.Available)
		}
		if _, err := os.Stat(c.installingPath()); err == nil {
			t.Fatalf("%s: the record kept after RAUC ended", tc.name)
		}
		if _, err := os.Stat(c.reportPath()); (err == nil) != (tc.state == "installed") {
			t.Fatalf("%s: remembered for the report: %v", tc.name, err == nil)
		}
	}
}

// pausedRecord is where the shell keeps the install paused.
func pausedRecord(c *Core) string {
	return filepath.Join(c.cfg.StateDir, "shell", "update-paused.json")
}

// The user's pause outlasts a restart of the shell and of the phone:
// Settings still shows the install paused, with the offer to go on with;
// the automatic update, on and with its conditions all met, does not go
// on with it by itself. Going on installs the same bundle, the incremental
// one resuming at its checkpoint, and the pause is no longer kept.
func TestUserPauseKept(t *testing.T) {
	setBootID(t, "boot-1")
	c := updateCore(t, filepath.Join(t.TempDir(), "rauc"))
	c.cfg.UpdateURL = "http://x"
	calls, _ := stoppableRauc(t, c, false)
	offer := &updateOffer{Version: "0.8.0", URL: "http://x/full.raucb", Notes: "Faster start",
		Delta: &updateDelta{From: "0.7.0", URL: "http://x/delta.raucb"}}
	c.update.offer = offer
	var answer *UpdateStatus
	install := func(c *Core) {
		answer = nil
		c.updateInstall(func(v any, _ error) { st, _ := v.(UpdateStatus); answer = &st })
	}
	install(c)
	c.updatePause(func(any, error) {})
	pumpUntil(t, c, func() bool { return answer != nil })
	if !answer.PausedByUser {
		t.Fatalf("not paused: %+v", answer)
	}
	var c2 *Core
	for _, boot := range []string{"", "boot-2"} {
		c2 = restarted(t, c, boot)
		c2.settings.AutoSystemUpdate = true
		c2.update.unmetered = func(then func(bool)) { then(true) }
		st := c2.updateStatus()
		if st.State != "idle" || !st.PausedByUser || st.Paused != pauseText(userPause) || st.Error != "" ||
			st.Available == nil || st.Available.Version != "0.8.0" || st.Available.Notes != "Faster start" {
			t.Fatalf("restarted (boot %q): %+v", boot, st)
		}
		if o := c2.update.offer; o.URL != offer.URL || o.Delta == nil || *o.Delta != *offer.Delta {
			t.Fatalf("restarted (boot %q): offered %+v, not the offer paused", boot, o)
		}
		c2.SetClockSkew(autoUpdateEvery + 2*autoPauseCheck)
		c2.updateTick()
		if st := c2.updateStatus(); st.State != "idle" || !st.PausedByUser || c2.update.auto.busy {
			t.Fatalf("restarted (boot %q), automatic updates on: %s, paused %q", boot, st.State, c2.update.paused)
		}
	}
	install(c2)
	pumpUntil(t, c2, func() bool { return answer != nil })
	if answer.State != "installed" || answer.Paused != "" {
		t.Fatalf("went on: %+v", answer)
	}
	if raw, _ := os.ReadFile(calls); bundleNames(string(raw)) != "delta.raucb\ndelta.raucb" {
		t.Fatalf("rauc ran for %q, want delta.raucb twice", raw)
	}
	if log, _ := os.ReadFile(c.update.deltaLog); !strings.Contains(string(log), "resumed at operation 40") {
		t.Fatalf("the incremental bundle did not resume: %s", log)
	}
	if _, err := os.Stat(pausedRecord(c)); err == nil {
		t.Fatal("the pause kept after the install went on")
	}
}

// An automatic install's pause outlasts a restart too: after it the
// install waits, paused, while its conditions still do not hold, and goes
// on by itself with the same bundle once they do.
func TestAutoPauseKept(t *testing.T) {
	c := updateCore(t, filepath.Join(t.TempDir(), "rauc"))
	c.settings.AutoSystemUpdate, c.cfg.UpdateURL = true, "http://x"
	c.update.unmetered = func(then func(bool)) { then(true) }
	calls, _ := stoppableRauc(t, c, false)
	c.update.offer = &updateOffer{Version: "0.8.0", URL: "http://x/full.raucb"}
	c.startInstall(nil)
	c.powerOverride = &Power{Level: 30}
	c.updateTick()
	pumpUntil(t, c, func() bool { return c.update.state != "installing" })
	why := c.update.paused
	if !strings.HasPrefix(why, "the battery is at 30%") {
		t.Fatalf("paused %q", why)
	}
	c2 := restarted(t, c, "boot-2")
	c2.settings.AutoSystemUpdate = true
	c2.update.unmetered = func(then func(bool)) { then(true) }
	if st := c2.updateStatus(); st.State != "idle" || st.PausedByUser || st.Paused != pauseText(why) || st.Available == nil || st.Available.Version != "0.8.0" {
		t.Fatalf("restarted: %+v", st)
	}
	c2.updateTick()
	if c2.update.state != "idle" || c2.update.paused != why {
		t.Fatalf("restarted, the battery still low: %s, paused %q", c2.update.state, c2.update.paused)
	}
	c2.powerOverride = &Power{Level: 30, Charging: true}
	c2.SetClockSkew(autoPauseCheck)
	c2.updateTick()
	pumpUntil(t, c2, func() bool { return c2.update.state == "installed" })
	if raw, _ := os.ReadFile(calls); bundleNames(string(raw)) != "full.raucb\nfull.raucb" {
		t.Fatalf("rauc ran for %q, want full.raucb twice", raw)
	}
	if _, err := os.Stat(pausedRecord(c)); err == nil {
		t.Fatal("the pause kept after the install went on")
	}
}

// A pause kept from before a restart is forgotten where it no longer
// holds: paused on another system than the one running (another version
// or slot), or followed by an install a restart cut short; an automatic
// install's pause once automatic updates are off, and the user's once the
// user chooses to install tonight. A check meanwhile is kept with it.
func TestPauseForgotten(t *testing.T) {
	keep := func(c *Core, why, system, slot string) {
		raw, _ := json.Marshal(map[string]any{"why": why, "system": system, "slot": slot,
			"offer": updateOffer{Version: "0.8.0", URL: "http://x/full.raucb"}})
		_ = os.WriteFile(pausedRecord(c), raw, 0o600)
	}
	kept := func(c *Core) bool {
		_, err := os.Stat(pausedRecord(c))
		return err == nil
	}
	for _, tc := range []struct {
		name, system, slot string
		kept               bool
	}{{"the same system", SystemVersion, "a", true}, {"another version", "0.5.0", "a", false}, {"another slot", SystemVersion, "b", false}} {
		c := updateCore(t, "true")
		keep(c, userPause, tc.system, tc.slot)
		st := restarted(t, c, "boot-2").updateStatus()
		if st.PausedByUser != tc.kept || (st.Available != nil) != tc.kept || kept(c) != tc.kept {
			t.Fatalf("%s: %+v, kept %v", tc.name, st, kept(c))
		}
	}

	setBootID(t, "boot-1")
	c := updateCore(t, "true")
	keep(c, userPause, SystemVersion, "a")
	c.update.version = "0.8.0"
	c.noteInstalling(true)
	if st := restarted(t, c, "boot-2").updateStatus(); st.State != "failed" || st.PausedByUser || kept(c) {
		t.Fatalf("an install cut short after the pause: %+v, kept %v", st, kept(c))
	}

	c = updateCore(t, "true")
	keep(c, "in a call", SystemVersion, "a")
	c2 := restarted(t, c, "boot-3")
	if st := c2.updateStatus(); st.Paused != pauseText("in a call") {
		t.Fatalf("an automatic install's pause: %+v", st)
	}
	c2.updateTick()
	if st := c2.updateStatus(); st.Paused != "" || kept(c) {
		t.Fatalf("automatic updates off: %+v, kept %v", st, kept(c))
	}

	c = updateCore(t, "true")
	keep(c, userPause, SystemVersion, "a")
	c2 = restarted(t, c, "boot-4")
	c2.updateTonight(func(any, error) {})
	if st := c2.updateStatus(); st.PausedByUser || !st.InstallTonight || kept(c) {
		t.Fatalf("chosen for tonight: %+v, kept %v", st, kept(c))
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"version":"0.9.0","url":"full.raucb"}`)
	}))
	defer srv.Close()
	c = updateCore(t, "true")
	c.cfg.UpdateURL = srv.URL
	keep(c, userPause, SystemVersion, "a")
	c2 = restarted(t, c, "boot-5")
	checked := false
	c2.updateCheck(func(any, error) { checked = true })
	pumpUntil(t, c2, func() bool { return checked })
	before, after := c2.updateStatus(), restarted(t, c2, "boot-6").updateStatus()
	if after.PausedByUser != before.PausedByUser || after.Available == nil || before.Available == nil || after.Available.URL != before.Available.URL || after.Available.Version != "0.9.0" {
		t.Fatalf("checked while paused: %+v, after a restart %+v", before, after)
	}
}

// The bundle a sideload received, or was receiving, goes at the start after
// the restart that cut it short; after the shell alone restarted in the
// boot that installs it, RAUC may still read it: it goes once RAUC ended.
func TestSideloadLeftBehind(t *testing.T) {
	setBootID(t, "boot-1")
	say := fakeRaucBus(t)
	c := updateCore(t, "true")
	left := func() (n int) {
		for _, name := range []string{"sideload.raucb", "sideload.raucb.part"} {
			if _, err := os.Stat(filepath.Join(c.cfg.StateDir, "shell", name)); err == nil {
				n++
			}
		}
		return n
	}
	put := func() {
		for _, name := range []string{"sideload.raucb", "sideload.raucb.part"} {
			_ = os.WriteFile(filepath.Join(c.cfg.StateDir, "shell", name), make([]byte, 4096), 0o600)
		}
	}
	put()
	restarted(t, c, "boot-2")
	if n := left(); n != 0 {
		t.Fatalf("%d of the sideload's files left after the restart", n)
	}
	put()
	c.update.offer = &updateOffer{Version: "0.8.0", URL: filepath.Join(c.cfg.StateDir, "shell", "sideload.raucb")}
	c.noteInstalling(true)
	say("installing", "", 30)
	same := restarted(t, c, "")
	if same.updateStatus().State != "installing" {
		t.Fatalf("the shell alone restarted while RAUC installs the sideload: %+v", same.updateStatus())
	}
	pumpUntil(t, same, func() bool { return same.update.percent == 30 })
	if n := left(); n != 2 {
		t.Fatalf("the shell alone restarted while RAUC installs the sideload: %d of its files left", n)
	}
	say("idle", "signature verification failed: unable to get local issuer certificate", 0)
	same.SetClockSkew(raucLook)
	same.updateTick()
	pumpUntil(t, same, func() bool { return same.update.state != "installing" })
	if n := left(); n != 0 {
		t.Fatalf("RAUC ended the sideload's install: %d of its files left", n)
	}

	put()
	c.noteInstalling(true)
	c2 := restarted(t, c, "boot-3")
	if st := c2.updateStatus(); left() != 0 || st.Available != nil {
		t.Fatalf("after the restart that cut the sideload's install: %d files left, offered %+v", left(), st.Available)
	}
}

// While the system running is on trial, an install (from Settings or a
// sideload) would write the last good slot: refused, RAUC not run.
func TestInstallOnTrial(t *testing.T) {
	dir := t.TempDir()
	rauc, calls := fakeRauc(t, dir, "", "")
	c := updateCore(t, rauc)
	_ = os.WriteFile(filepath.Join(c.update.slots, "boot"), []byte("slot=b\ngood=a\ntries=2\nbooted=b\n"), 0o644)
	st, err := installOffer(t, c, "")
	want := tr.T("The new system is still on trial; install once it is confirmed, a few minutes after the restart")
	if err == nil || err.Error() != want || st == nil || st.State != "failed" || st.Error != want {
		t.Fatalf("on trial: %+v %v", st, err)
	}
	if _, err := os.Stat(calls); err == nil {
		t.Fatal("rauc ran on trial")
	}
	if err := c.sideloadable(); err == nil || !strings.Contains(err.Error(), "on trial") {
		t.Fatalf("sideload on trial: %v", err)
	}
	_ = os.WriteFile(filepath.Join(c.update.slots, "boot"), []byte("slot=b\ngood=b\ntries=0\nbooted=b\n"), 0o644)
	c.update.state = "idle"
	if st, err := installOffer(t, c, ""); err != nil || st.State != "installed" {
		t.Fatalf("marked good: %+v %v", st, err)
	}
}

// fullDisk fills the partition dir is on: from now, writing one of the
// update's records fails as on a full disk (ENOSPC) unless what was
// removed from dir since makes room for it.
func fullDisk(t *testing.T, dir string) {
	t.Helper()
	used := func() (n int64) {
		_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
			if fi, ierr := d.Info(); err == nil && ierr == nil && fi.Mode().IsRegular() {
				n += fi.Size()
			}
			return nil
		})
		return n
	}
	size := used()
	old := writeUpdateState
	t.Cleanup(func() { writeUpdateState = old })
	writeUpdateState = func(path string, data []byte, perm fs.FileMode) error {
		var had int64
		if fi, err := os.Stat(path); err == nil {
			had = fi.Size()
		}
		if used()-had+int64(len(data)) > size {
			return &fs.PathError{Op: "write", Path: path, Err: syscall.ENOSPC}
		}
		return old(path, data, perm)
	}
}

// On a full data partition the install's records still fit, in the room
// kept for them while there was some: a restart in the middle of the
// install is told, and the install that ended keeps its report for the
// update server.
func TestInstallFullDataPartition(t *testing.T) {
	setBootID(t, "boot-1")
	c := updateCore(t, "true")
	c.cfg.UpdateURL = "http://x"
	c.reportUpdate()
	fullDisk(t, filepath.Join(c.cfg.StateDir, "shell"))
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	c.update.install = func(string, func(string)) (string, error) { <-hold; return "", io.EOF }
	c.update.offer = &updateOffer{Version: "0.8.0", URL: "http://x/full.raucb"}
	c.updateInstall(func(any, error) {})
	c2 := restarted(t, c, "boot-2")
	want := tr.T("Installing %s did not finish: the phone turned off or restarted meanwhile. The system is unchanged; install the update again.", "0.8.0")
	if st := c2.updateStatus(); st.State != "failed" || st.Error != want {
		t.Fatalf("after the power cut on the full partition: %+v", st)
	}

	c2.update.install = func(string, func(string)) (string, error) {
		return "", os.WriteFile(filepath.Join(c2.update.slots, "boot"), []byte("slot=b\ngood=a\ntries=3\nbooted=a\n"), 0o644)
	}
	if st, err := installOffer(t, c2, ""); err != nil || st.State != "installed" {
		t.Fatalf("installed: %+v %v", st, err)
	}
	var r updateReport
	if _, err := statefile.ReadJSON(c2.reportPath(), &r); err != nil || r.Version != "0.8.0" || r.Slot != "b" {
		t.Fatalf("no report kept on the full partition: %+v %v", r, err)
	}

	// No room is kept where updates do not install.
	c3 := updateCore(t, "no-such-rauc")
	c3.reportUpdate()
	if _, err := os.Stat(c3.updateRoomPath()); err == nil {
		t.Fatal("room kept without A/B slots")
	}
}

// Back on the old slot after the new one's tries were spent, Settings says
// the update did not start; once, though the report waits for the server.
func TestRollbackTold(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "busy", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := updateCore(t, "true")
	c.rememberInstall(updateReport{Version: "0.8.0", Slot: "b", Server: srv.URL})
	c2 := restarted(t, c, "boot-2")
	want := tr.T("%s did not start properly, so the phone went back to the system it had before", "0.8.0")
	if st := c2.updateStatus(); st.State != "failed" || st.Error != want {
		t.Fatalf("after the rollback: %+v", st)
	}
	var r updateReport
	raw, _ := os.ReadFile(c.reportPath())
	if json.Unmarshal(raw, &r) != nil || !r.Told || r.Slot != "b" {
		t.Fatalf("report kept as %s", raw)
	}
	c2.apps = []*App{{M: &Manifest{ID: healthApp, Name: "Settings"}}}
	pumpUntil(t, c2, func() bool { return updateNotice(c2) != nil })
	if n := updateNotice(c2); n.Title != tr.T("System update not installed") || n.Body != want {
		t.Fatalf("notified %+v", n)
	}
	if st := restarted(t, c2, "boot-3").updateStatus(); st.Error != "" {
		t.Fatalf("told again: %+v", st)
	}
	// On trial, or marked good: nothing to tell.
	for _, boot := range []string{"slot=b\ngood=a\ntries=2\nbooted=b\n", "slot=b\ngood=b\ntries=0\nbooted=b\n"} {
		c := updateCore(t, "true")
		c.rememberInstall(updateReport{Version: "0.8.0", Slot: "b", Server: srv.URL})
		_ = os.WriteFile(filepath.Join(c.update.slots, "boot"), []byte(boot), 0o644)
		c3 := restarted(t, c, "boot-2")
		if st := c3.updateStatus(); strings.Contains(st.Error, "0.8.0") {
			t.Fatalf("%q: %+v", boot, st)
		}
		// Marked good, the report's goroutine writes the report again
		// before it posts the notice: the test dir goes only after that.
		if strings.Contains(boot, "good=b") {
			c3.apps = []*App{{M: &Manifest{ID: healthApp, Name: "Settings"}}}
			pumpUntil(t, c3, func() bool { return updateNotice(c3) != nil })
		}
	}
}

// The boot phone-initramfs started from the other slot, the good one
// having failed verification (its fallback record names this boot): the
// shell tells the user once, in Settings' name; not again when it restarts
// in the same boot, nor in a later boot.
func TestFallbackTold(t *testing.T) {
	setBootID(t, "0b6f1c2e-5d3a-4f7e-9a1b-2c3d4e5f6a7b")
	settings := []*App{{M: &Manifest{ID: healthApp, Name: "Settings"}}}
	c := updateCore(t, "true")
	_ = os.WriteFile(filepath.Join(c.update.slots, "boot"), bootstate.Format(bootstate.State{Slot: "b", Good: "b", Booted: "b"}), 0o644)
	_ = os.WriteFile(filepath.Join(c.update.slots, bootstate.FallbackFile), []byte("from=a\nto=b\nboot=0b6f1c2e-5d3a-4f7e-9a1b-2c3d4e5f6a7b\n"), 0o644)
	c.apps = settings
	c.reportUpdate()
	pumpUntil(t, c, func() bool { return updateNotice(c) != nil })
	n := updateNotice(c)
	if n.Title != tr.T("The system started from its backup copy") ||
		n.Body != tr.T("The copy of the system the phone usually starts did not pass its check. The next system update replaces it.") {
		t.Fatalf("notified %+v", n)
	}
	for _, boot := range []string{"", "1d2c3b4a-0000-4000-8000-000000000001"} {
		c2 := restarted(t, c, boot)
		c2.apps = settings
		time.Sleep(50 * time.Millisecond)
		for len(c2.ev) > 0 {
			(<-c2.ev)()
		}
		if n := updateNotice(c2); n != nil {
			t.Fatalf("told again (boot %q): %+v", boot, n)
		}
	}
}

// updateNotice is the system's notice, in Settings' name, of how the last
// update went.
func updateNotice(c *Core) *ui.Notification {
	for _, n := range c.notifs {
		if n.app != nil && n.app.M.ID == healthApp && n.n.ID == ui.NotifSystemUpdate {
			return &n.n
		}
	}
	return nil
}

// Once the new system is marked good, the start tells the version the
// phone now runs, in Settings' name, with the first line of its release
// notes, and Settings shows them; once, though the report waits for the
// server. A system still on trial is not told.
func TestUpdatedTold(t *testing.T) {
	hits := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rep ota.Report
		_ = json.NewDecoder(r.Body).Decode(&rep)
		hits <- rep.Outcome
		http.Error(w, "busy", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	settings := []*App{{M: &Manifest{ID: healthApp, Name: "Settings"}}}
	notes := "Faster start\nFixes for calls on Wi-Fi"
	ct := updateCore(t, "true")
	ct.rememberInstall(updateReport{Version: "0.8.0", Slot: "b", Server: srv.URL, Notes: notes})
	_ = os.WriteFile(filepath.Join(ct.update.slots, "boot"), []byte("slot=b\ngood=a\ntries=2\nbooted=b\n"), 0o644)
	trial := restarted(t, ct, "boot-2")
	trial.apps = settings
	time.Sleep(100 * time.Millisecond)
	for len(trial.ev) > 0 {
		(<-trial.ev)()
	}
	if n, st := updateNotice(trial), trial.updateStatus(); n != nil || st.Updated != nil {
		t.Fatalf("on trial: told %+v, %+v", n, st.Updated)
	}

	c := updateCore(t, "true")
	c.rememberInstall(updateReport{Version: "0.8.0", Slot: "b", Server: srv.URL, Notes: notes})
	_ = os.WriteFile(filepath.Join(c.update.slots, "boot"), []byte("slot=b\ngood=b\ntries=0\nbooted=b\n"), 0o644)
	c2 := restarted(t, c, "boot-3")
	c2.apps = settings
	pumpUntil(t, c2, func() bool { return updateNotice(c2) != nil })
	if n := updateNotice(c2); n.Title != tr.T("Updated to %s", "0.8.0") || n.Body != "Faster start…" {
		t.Fatalf("notified %+v", n)
	}
	if st := c2.updateStatus(); st.State != "idle" || st.Error != "" || st.Updated == nil || *st.Updated != (UpdateDone{"0.8.0", notes}) {
		t.Fatalf("status %+v (updated %+v)", st, st.Updated)
	}
	if got := <-hits; got != ota.OutcomeGood {
		t.Fatalf("reported %q", got)
	}
	var r updateReport
	if _, err := statefile.ReadJSON(c.reportPath(), &r); err != nil || !r.Told {
		t.Fatalf("report kept as %+v %v", r, err)
	}

	c3 := restarted(t, c2, "boot-4")
	c3.apps = settings
	if got := <-hits; got != ota.OutcomeGood {
		t.Fatalf("reported %q again", got)
	}
	for len(c3.ev) > 0 {
		(<-c3.ev)()
	}
	if n, st := updateNotice(c3), c3.updateStatus(); n != nil || st.Updated != nil {
		t.Fatalf("told again: %+v, %+v", n, st.Updated)
	}
}
