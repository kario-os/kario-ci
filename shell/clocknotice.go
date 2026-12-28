package shell

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/kario-os/kario/hal/rtc"
)

// The clock not known since boot (28-battery.md §6.3): phone-clock restore
// leaves rtc.UnknownFile in the run directory when it could not set the
// clock from the RTC (no offset kept, one that no longer holds, a clock
// moved up to the image's date), so the time alarms, reminders and TLS go
// by is a guess. Until NTP synchronises, the network's time (NITZ) agrees
// or sets it, or the user sets it, the status bar says so (statusMid, kind
// "clock"); the file goes then, so a Shell started again in the same boot
// does not say it again.

func (c *Core) unknownPath() string { return filepath.Join(c.cfg.RunDir, rtc.UnknownFile) }

// startClockKnown reads whether phone-clock left the clock not known.
func (c *Core) startClockKnown() {
	if c.cfg.RunDir == "" || !canSetClock() {
		return
	}
	raw, err := os.ReadFile(c.unknownPath())
	if err != nil {
		return
	}
	why := strings.TrimSpace(string(raw))
	if why == "" {
		why = "phone-clock did not say why"
	}
	c.locale.clockUnknown = why
	c.log.Printf("clock: not known since boot (%s): the status bar says so until the time is set", why)
	c.clockTick()
}

// clockTick: NTP has synchronised the clock since boot.
func (c *Core) clockTick() {
	if c.locale.clockUnknown != "" && ntpSynced() {
		c.clockKnown("ntp")
	}
}

// clockKnown: by ("ntp", "network", "user") set the time, or the network's
// agrees with it.
func (c *Core) clockKnown(by string) {
	if c.locale.clockUnknown == "" {
		return
	}
	c.locale.clockUnknown = ""
	c.syncNFC()
	c.log.Printf("clock: known (%s): the status bar no longer says it is not set", by)
	if err := os.Remove(c.unknownPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		c.log.Printf("clock: %v", err)
	}
}

// clockStatus is the status bar's word on a clock not known.
func (c *Core) clockStatus() string {
	if c.locale.clockUnknown == "" {
		return ""
	}
	return tr.T("● Time not set")
}
