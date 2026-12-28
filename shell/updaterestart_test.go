package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeSystemctl puts a systemctl on PATH, alone there, that logs each call
// and refuses the restart while refuse says so, as systemctl does when
// logind or systemd turns it down; calls counts the calls. A restart runs
// systemctl off the loop: the test waits for the calls it caused before it
// ends (waitSystemctl), for one run after PATH is put back would run the
// machine's own.
func fakeSystemctl(t *testing.T) (refuse func(bool), calls func() int) {
	t.Helper()
	bin := t.TempDir()
	logged, no := filepath.Join(bin, "calls"), filepath.Join(bin, "refuse")
	writeScript(t, filepath.Join(bin, "systemctl"), "#!/bin/sh\necho \"$*\" >> "+logged+"\n"+
		"if [ -e "+no+" ]; then\n\techo 'Failed to reboot system via logind: Operation inhibited' >&2\n\texit 1\nfi\n")
	t.Setenv("PATH", bin)
	refuse = func(on bool) {
		if on {
			_ = os.WriteFile(no, nil, 0o644)
		} else {
			_ = os.Remove(no)
		}
	}
	calls = func() int {
		raw, _ := os.ReadFile(logged)
		return strings.Count(string(raw), "\n")
	}
	return refuse, calls
}

// waitSystemctl waits until systemctl ran want times.
func waitSystemctl(t *testing.T, calls func() int, want int) {
	t.Helper()
	for end := time.Now().Add(raceScale * 30 * time.Second); calls() < want; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Errorf("systemctl ran %d times, want %d", calls(), want)
			return
		}
	}
}

// Settings' Restart is answered once systemd took the restart, with the
// status as the other actions are (a bare "ok" read as one has the page
// say the phone cannot update online); a restart the system refused is
// answered with why, in the user's words, and the update still waits for
// the restart. The notification's Restart now says it the same way.
func TestUpdateRebootRefused(t *testing.T) {
	rauc, err := exec.LookPath("true")
	if err != nil {
		t.Fatal(err)
	}
	c := updateCore(t, rauc)
	_ = os.WriteFile(filepath.Join(c.update.slots, "boot"), []byte("slot=b\ngood=a\ntries=3\nbooted=a\n"), 0o644)
	said := tr.T("The phone could not restart just now; the update stays installed. Try again in a moment.")
	c.update.state, c.update.restart = "installed", nil
	refuse, calls := fakeSystemctl(t)
	ran := 0
	defer func() { waitSystemctl(t, calls, ran) }()
	reboot := func() (any, error) {
		t.Helper()
		var v any
		var err error
		replied := false
		ran++
		c.updateReboot(func(r any, e error) { v, err, replied = r, e, true })
		waitSystemctl(t, calls, ran)
		if !pumpFor(c, raceScale*10*time.Second, func() bool { return replied }) {
			t.Fatal("Restart never answered")
		}
		return v, err
	}

	refuse(true)
	v, err := reboot()
	st, isStatus := v.(UpdateStatus)
	if err == nil || err.Error() != said || !isStatus || st.State != "installed" || st.Pending != "b" {
		t.Fatalf("refused restart answered %#v, %v", v, err)
	}
	if c.update.state != "installed" || c.updateStatus().Pending != "b" {
		t.Fatalf("after the refused restart: %s, %+v", c.update.state, c.updateStatus())
	}

	ran++
	c.updateNotifAction("restart")
	waitSystemctl(t, calls, ran)
	if !pumpFor(c, raceScale*10*time.Second, func() bool { return c.toast != nil }) || c.toast.body != said {
		t.Fatalf("the notification's refused restart said %+v", c.toast)
	}

	refuse(false)
	v, err = reboot()
	if st, ok := v.(UpdateStatus); err != nil || !ok || !st.Supported || st.Pending != "b" {
		t.Fatalf("restart answered %#v, %v", v, err)
	}
}

// A night's restart the system refused keeps the choice: the phone tries
// again a quarter of an hour later, not at every tick, and the night after;
// the morning's notice says the system refused the restart, not that the
// phone was in use.
func TestNightRestartRefused(t *testing.T) {
	c, _, installs, _ := tonightCore(t)
	c.update.restart = nil
	refuse, calls := fakeSystemctl(t)
	ran := 0
	defer func() { waitSystemctl(t, calls, ran) }()
	refused := func(when string) {
		t.Helper()
		ran++
		c.updateTick()
		waitSystemctl(t, calls, ran)
		if !pumpFor(c, raceScale*5*time.Second, func() bool { return c.update.auto.Night != nil }) || !c.update.auto.Night.Installed {
			t.Fatalf("%s: the night's restart, refused, was dropped: %+v", when, c.update.auto)
		}
		if raw, _ := os.ReadFile(c.autoUpdatePath()); !strings.Contains(string(raw), `"installed":true`) {
			t.Fatalf("%s: not kept: %s", when, raw)
		}
	}

	refuse(true)
	clockTo(c, "22:00")
	chooseTonight(t, c)
	nightAt(t, c, "03:00")
	if *installs != 1 || c.update.state != "installed" || c.update.auto.Night == nil || !c.update.auto.Night.Installed {
		t.Fatalf("installed tonight: %d installs, %s, %+v", *installs, c.update.state, c.update.auto.Night)
	}
	refused("03:00")
	if st := c.updateStatus(); !st.Tonight || st.Pending != "b" {
		t.Fatalf("after the refused restart: %+v", st)
	}
	c.SetClockSkew(5 * time.Minute)
	c.updateTick()
	pumpFor(c, 200*time.Millisecond, func() bool { return false })
	if calls() != ran {
		t.Fatalf("tried again at once: systemctl ran %d times", calls())
	}
	c.SetClockSkew(15 * time.Minute)
	refused("03:20")

	clockTo(c, "06:00")
	c.updateTick()
	why := tr.T("The update is installed, but the system refused to restart the phone during the night. It tries again tonight, or restart it now.")
	if st := c.updateStatus(); st.NightSkipped != why || !st.Tonight {
		t.Fatalf("the morning: %+v", st)
	}
	c.screen.off = false
	c.SetClockSkew(nightLook)
	c.updateTick()
	if n := updateNotice(c); n == nil || n.Title != tr.T("The phone did not restart into the update last night") || n.Body != why {
		t.Fatalf("told %+v", n)
	}

	refuse(false)
	c.screen.off = true
	ran++
	nightAt(t, c, "02:30")
	waitSystemctl(t, calls, ran)
	pumpFor(c, 200*time.Millisecond, func() bool { return false })
	if a := c.update.auto; a.Night != nil || a.Tonight {
		t.Fatalf("restarted the next night, the choice still kept: %+v", a)
	}
}
