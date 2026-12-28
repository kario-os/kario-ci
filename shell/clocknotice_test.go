package shell

import (
	"os"
	"strings"
	"testing"
	"time"

	cv "github.com/kario-os/kario/canvas"
)

// A clock phone-clock left not known at boot: the status bar says so,
// after a call, the microphone, the computer's keys, background location
// and a secure screen, before a developer option keeping the phone awake.
// It goes when NTP has synchronised, when the network's time (NITZ) agrees
// with the clock or sets it, and when the user sets it, and the file goes
// with it, so a Shell started again in the same boot does not say it
// again. A network time before the image's date, or one coming while the
// time is set by hand, leaves it; a clock that is not the Shell's (the
// chroot kit, the developer machine) never says it.
func TestStatusBarSaysTheClockIsNotSet(t *testing.T) {
	c := snapCore(t)
	can, synced, sys := canSetClock, ntpSynced, setSystemClock
	t.Cleanup(func() { canSetClock, ntpSynced, setSystemClock = can, synced, sys })
	isSynced := false
	canSetClock, ntpSynced = func() bool { return true }, func() bool { return isSynced }
	var set []time.Time
	setSystemClock = func(at time.Time, _ string) error { set = append(set, at); return nil }
	c.cfg.SKU.RTC = SKURTC{ReadOnly: true}
	notKnown := func(why string) {
		t.Helper()
		if err := os.WriteFile(c.unknownPath(), []byte(why+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		c.startClockKnown()
	}
	says := func() bool {
		mid, kind := c.statusMid()
		return mid == tr.T("● Time not set") && kind == "clock"
	}
	fileGone := func() bool {
		_, err := os.Stat(c.unknownPath())
		return os.IsNotExist(err)
	}

	c.startClockKnown()
	if says() {
		t.Fatal("said without phone-clock's file")
	}
	notKnown("no offset kept yet: the time has not been set on this phone")
	if !says() || c.frameStatus().MidKind != "clock" || c.locale.clockUnknown != "no offset kept yet: the time has not been set on this phone" {
		mid, kind := c.statusMid()
		t.Fatalf("not said: %q %q (%q)", mid, kind, c.locale.clockUnknown)
	}
	mid, _ := c.statusMid()
	_, shown := c.statusRight(c.cfg.W, mid)
	bar := cv.New(c.cfg.W, 1, stBase)
	c.drawStatus(bar)
	if shown == "" || !strings.Contains(bar.Plain(), shown) {
		t.Errorf("the text status bar: %q, want %q in it", bar.Plain(), shown)
	}
	c.dev.injected = time.Now()
	if _, kind := c.statusMid(); kind != "input" {
		t.Errorf("the computer's keys gave way to the clock: %q", kind)
	}
	c.dev.injected = time.Time{}
	c.settings.DeveloperMode, c.settings.StayAwake, c.screen.charging = true, true, true
	if !says() {
		t.Error("gave way to a developer option keeping the phone awake")
	}
	c.settings.DeveloperMode, c.settings.StayAwake, c.screen.charging = false, false, false

	c.rtcTick()
	if !says() {
		t.Fatal("gone before NTP synchronised")
	}
	isSynced = true
	c.rtcTick()
	if says() || !fileGone() {
		t.Fatalf("NTP synchronised: said %v, the file gone %v", says(), fileGone())
	}
	isSynced = false
	c.startClockKnown()
	if says() {
		t.Fatal("said again by a Shell started again in the same boot")
	}

	now := time.Now().Unix()
	notKnown("rtc0 plus the offset is 2026-03-01T08:00:00Z, before the offset was measured: the RTC started over")
	c.cfg.SKU.ImageDate = time.Unix(now+30*86_400, 0)
	c.syncFromNITZ(&nitz{Time: now + 3600, Received: now})
	if !says() || len(set) != 0 {
		t.Fatalf("a network time before the image's date: said %v, set %v", says(), set)
	}
	c.cfg.SKU.ImageDate = time.Time{}
	c.syncFromNITZ(&nitz{Time: now, Received: now})
	if says() || !fileGone() || len(set) != 0 {
		t.Fatalf("the network's time agreeing: said %v, the file gone %v, set %v", says(), fileGone(), set)
	}
	notKnown("no offset kept yet: the time has not been set on this phone")
	c.syncFromNITZ(&nitz{Time: now + 3600, Received: now})
	if says() || !fileGone() || len(set) != 1 {
		t.Fatalf("set by the network's time: said %v, the file gone %v, set %v", says(), fileGone(), set)
	}

	notKnown("the board's RTC is read-only and keeps no offset")
	c.settings.ManualTime = true
	c.syncFromNITZ(&nitz{Time: now + 7200, Received: now})
	if !says() || len(set) != 1 {
		t.Fatalf("the network's time with the time set by hand: said %v, set %v", says(), set)
	}
	if err := c.setManualTime(float64(time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC).Unix())); err != nil {
		t.Fatal(err)
	}
	if says() || !fileGone() || len(set) != 2 {
		t.Fatalf("set by the user: said %v, the file gone %v, set %v", says(), fileGone(), set)
	}

	canSetClock = func() bool { return false }
	notKnown("no offset kept yet: the time has not been set on this phone")
	if says() {
		t.Error("said where the clock is not the Shell's")
	}
}
