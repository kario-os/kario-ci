package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// What a case changes in Settings reaches the cases after it only where
// the script means it to (headless.go): a case that runs to its end puts
// back what it changed, or leaves it for the next cases of its part, which
// put it back (partLeaks checks that at the part's end). Where those cases
// do not run, the runner puts the settings back itself (settingsBack).

// settingsLearned are Settings' values the phone learns or makes up by
// itself, which settingsBack leaves as they are: the SIM's country and the
// network's zone (telephonyd tells them again), the hotspot's name and
// passphrase and what it found of Wi-Fi (lookUnchecked).
var settingsLearned = []string{"sim_region", "net_zone", "hotspot_ssid", "hotspot_passphrase", "hotspot_wifi_off"}

// keepLearned gives next the values of settingsLearned now has.
func keepLearned(next *sysSettings, now sysSettings) {
	next.SimRegion, next.NetZone = now.SimRegion, now.NetZone
	next.HotspotSSID, next.HotspotPass, next.HotspotWifiOff = now.HotspotSSID, now.HotspotPass, now.HotspotWifiOff
}

// settingsChanged are the Settings' values, by settingsLook's names, that
// act otherwise in now than in was (shownSettings), but for
// settingsLearned.
func settingsChanged(was, now sysSettings) []string {
	a, b := settingsLook(shownSettings(was)), settingsLook(shownSettings(now))
	keys := slices.Collect(maps.Keys(a))
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var out []string
	for _, k := range keys {
		if a[k] != b[k] && !slices.Contains(settingsLearned, k) {
			out = append(out, k)
		}
	}
	return out
}

// settingsBack puts Settings' values back as the part running found them
// (partSettings) where the cases that would put them back do not run: a
// case that did not run to its end (the run stops there; with --keep-going
// the state copy goes back after it), and the end of a part (of an --only
// run, whose cases that put them back may be left out, or a part that
// leaves them changed, which partLeaks has failed). So neither a later
// part nor a later run on the same state directory (the emulator's
// servicepaths and update tests run several on /var/lib/phone) finds what
// a failed case left. Developer mode goes through its switch, which takes
// its options and the computers' keys with it; the others are written
// back, the looks, the volumes, the locale and the backlight put in force,
// what else they drive at the Shell's next start.
func (r *Runner) settingsBack(why string) {
	c := r.C
	if r.partSettings == nil {
		return
	}
	found := *r.partSettings
	changed := settingsChanged(found, c.settings)
	if len(changed) == 0 {
		return
	}
	var errs []error
	if c.settings.DeveloperMode != found.DeveloperMode {
		errs = append(errs, c.settingsSet(ui.SettingDeveloperMode, map[bool]float64{true: 1}[found.DeveloperMode]))
	}
	was, next := c.settings.clone(), found.clone()
	keepLearned(&next, was)
	c.settings = next
	errs = append(errs, c.keepSettings(was))
	has := func(names ...string) bool {
		return slices.ContainsFunc(changed, func(k string) bool {
			return slices.ContainsFunc(names, func(n string) bool { return k == n || strings.HasPrefix(k, n+".") })
		})
	}
	if has(ui.SettingTheme, "accessibility") {
		textBold = c.settings.A11y.BoldText
		applyTheme(c.settings.Theme, c.settings.A11y.HighContrast)
	}
	if has(ui.SettingRingVolume, ui.SettingMediaVolume, ui.SettingNotifyVolume, ui.SettingSpeechVolume) {
		c.applyVolumes()
	}
	if has(ui.SettingLanguage, ui.SettingRegion, ui.SettingTimeZone, "manual_time", "clock_12h") {
		c.applyLocale()
		c.applyTimeSync()
	}
	if has(ui.SettingBrightness, ui.SettingAutoBrightness) {
		c.resetAutoLevel()
		c.applyBrightness()
	}
	fmt.Fprintf(r.Out, "  settings: %s put back as the part found them (%s): %v\n", strings.Join(changed, ", "), why, errors.Join(errs...))
}

// settingsRecord holds partSettings in the state directory while a run
// is on: a Shell killed or crashed in a case gets to neither the case's
// end nor the part's, and the next selftest on that directory puts them
// back from here (SettingsBackAtStart).
func settingsRecord(stateDir string) string {
	return filepath.Join(stateDir, "shell", "selftest-settings.json")
}

// partFound has the part running go on from found, recorded before any
// case of it changes them.
func (r *Runner) partFound(found sysSettings) {
	r.partSettings = &found
	if r.C.cfg.StateDir == "" {
		return
	}
	raw, _ := json.Marshal(found)
	if err := statefile.Write(settingsRecord(r.C.cfg.StateDir), raw, 0o600); err != nil {
		fmt.Fprintf(r.Out, "  settings: not recorded as the part found them, a Shell killed in a case leaves them to the next run: %v\n", err)
	}
}

// settingsRecordEnd removes the record as the run ends with the settings
// as the part found them; one whose settings did not go back (the disk
// full) stays for the next start.
func (r *Runner) settingsRecordEnd() {
	if r.partSettings == nil || r.C.cfg.StateDir == "" || len(settingsChanged(*r.partSettings, r.C.settings)) > 0 {
		return
	}
	if err := statefile.Remove(settingsRecord(r.C.cfg.StateDir)); err != nil {
		fmt.Fprintf(r.Out, "  settings: %v\n", err)
	}
}

// SettingsBackAtStart puts back, before a Shell on stateDir reads its
// settings, those a selftest there recorded as its part found them and
// did not put back itself: its Shell was killed or crashed in a case. So
// they are in force from the Shell's start, the radios and the battery
// saver too; developer mode off takes the computers' keys with it there
// (startDevKeys). What the phone learned since stays (settingsLearned).
// One line in logf says what went back, and the record goes once it is
// back. phone-shell calls it as the built-in scenario starts: not for a
// script, which may go on from a Shell it killed as a phone's Shell goes
// on after a crash (ota-test's install-left), nor for a run going on
// after a restart (Resume).
func SettingsBackAtStart(stateDir string, logf func(string, ...any)) {
	rec := settingsRecord(stateDir)
	found := defaultSettings()
	if ok, _ := readState(logf, rec, &found); !ok {
		return
	}
	path := (&Core{cfg: Config{StateDir: stateDir}}).settingsPath()
	now := defaultSettings()
	ok, damaged := readState(logf, path, &now)
	if damaged {
		return
	}
	var changed []string
	if ok {
		changed = settingsChanged(found, now)
	}
	why := "a selftest on " + stateDir + " did not end"
	var err error
	if len(changed) == 0 {
		logf("settings: as the part found them (%s)", why)
	} else {
		keepLearned(&found, now)
		raw, _ := json.MarshalIndent(found, "", "  ")
		err = writeSettings(path, raw, 0o600)
		logf("settings: %s put back as the part found them (%s): %v", strings.Join(changed, ", "), why, err)
	}
	if err == nil {
		if err := statefile.Remove(rec); err != nil {
			logf("settings: %v", err)
		}
	}
}
