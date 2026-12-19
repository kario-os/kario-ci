package shell

// Wi-Fi with the screen off (45-6t-checklist.md §14.59, 28-battery.md §3).
// At screen off the Shell turns power save on on every station where it
// is off (wifisleep.go turns it on again before each suspend); ath10k has
// no module parameter for it, mac80211 hands the setting to the firmware.
// While the screen is off the Shell asks iwd for no scan of its own: the
// network list waits for the screen, a sync asks for the link only, and
// network location scans only once the station is on another access
// point than at its last scan, or on none (the phone moved). iwd itself
// does not scan while connected, but to roam when the signal falls below
// its RoamThreshold, and asleep the radio's signal reports do not wake
// the phone. At screen on the Shell's scans come back; power save stays
// on (the kernel's default, as on Android, where only a low-latency lock
// turns it off).

// wifiQuiet is a Wi-Fi radio whose scans wait for the screen.
type wifiQuiet interface{ screenOff(off bool) }

// wifiScreen: the screen went off or on.
func (c *Core) wifiScreen() {
	off := c.screen.off
	if q, ok := c.wifi.(wifiQuiet); ok {
		q.screenOff(off)
	}
	if w := c.sleep.wifi; off && w != nil {
		go func() {
			if lines := w.powerSave(); len(lines) > 0 {
				c.Post(func() {
					for _, l := range lines {
						c.screenLog("wifi: screen off: %s", l)
					}
				})
			}
		}()
	}
}
