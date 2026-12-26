package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync/atomic"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/hal/lastboot"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// System settings, kept by the shell and edited by the Settings app through
// settings.get / settings.set (system apps only).

type sysSettings struct {
	AutoLock int `json:"auto_lock"` // seconds idle before the keypad locks, 0 = off
	// ScreenOff: seconds without a key before the screen goes off (0: the
	// default, screen.go).
	ScreenOff    int     `json:"screen_off,omitempty"`
	RingVolume   float64 `json:"ring_volume"`
	MediaVolume  float64 `json:"media_volume"`
	NotifyVolume float64 `json:"notify_volume"`
	// SpeechVolume: the speech service's voice (the screen reader, a
	// reading aloud), never below ui.MinSpeechVolume, whatever the file
	// or a settings.set says.
	SpeechVolume float64 `json:"speech_volume"`
	// OutputVolumes: media's volume on each headset, USB and Bluetooth
	// device, by its key (audio/route); MediaVolume is the speaker's.
	OutputVolumes map[string]float64 `json:"output_volumes,omitempty"`
	// CallVolumes: a call's volume on each output, by its key, once a
	// volume key set it there (volume.go).
	CallVolumes map[string]float64 `json:"call_volumes,omitempty"`
	// DeveloperMode trusts the development store (StateDir/trust): packages
	// signed by it install and run only while it is on.
	DeveloperMode bool `json:"developer_mode"`
	// StayAwake, USBAwake and NoDeepStandby: Settings › Developer options
	// (stayawake.go, standby.go), in force only with DeveloperMode, which
	// turns them off as it goes.
	StayAwake     bool `json:"stay_awake,omitempty"`
	USBAwake      bool `json:"usb_awake,omitempty"`
	NoDeepStandby bool `json:"no_deep_standby,omitempty"`
	// Silent: ringtones and notification sounds vibrate instead (vibrate
	// mode); a sound switch's position overrides it (soundmode.go).
	Silent bool `json:"silent"`
	// IMEFuzzy: fuzzy pinyin (z/zh, c/ch, s/sh, n/l, an/ang, en/eng, in/ing).
	IMEFuzzy bool `json:"ime_fuzzy"`
	// SoftKeypadT9: the on-screen keypad of a text field is the 9-key
	// pad, not the full keyboard (softkeypad.go).
	SoftKeypadT9 bool `json:"soft_keypad_t9,omitempty"`
	// LidAnswerOff and LidHangupOff: a flip's "Open to answer" and "Close
	// to end call" turned off; both are on until then (lid.go).
	LidAnswerOff bool `json:"lid_answer_off,omitempty"`
	LidHangupOff bool `json:"lid_hangup_off,omitempty"`
	// Theme names the colours both renderers use ("" is dark).
	Theme string `json:"theme"`
	// LargeText: the pixel renderer draws everything a step bigger, and
	// with LargerText two (ui.LargeTextZooms); the text renderer keeps its
	// cells. A Shell before the second step reads LargeText alone.
	LargeText  bool `json:"large_text"`
	LargerText bool `json:"larger_text,omitempty"`
	// The status bar (frame.go): HidePercent leaves the battery's icon
	// alone; NetSpeed shows how fast data goes right now (netspeed.go).
	HidePercent bool `json:"hide_battery_percent"`
	NetSpeed    bool `json:"net_speed"`
	// Brightness: the backlight in percent, 0 for the default (screen.go).
	Brightness int `json:"brightness,omitempty"`
	// AutoBrightness: the backlight follows the light sensor
	// (autobright.go).
	AutoBrightness bool `json:"auto_brightness"`
	// LiftToWake: with the screen off, lifting the phone from lying flat
	// lights it (accel.go).
	LiftToWake bool `json:"lift_to_wake,omitempty"`
	// Motion: Settings › Animations, "" standard, "reduced", "off",
	// "springy" (motion.go).
	Motion string `json:"motion"`
	// The rest of Settings › Display › Appearance (appearance.go): each a
	// name in its ui list, "" its default; Blur and Parallax its switches.
	Accent         string `json:"accent,omitempty"`
	IconStyle      string `json:"icon_style,omitempty"`
	ClockStyle     string `json:"clock_style,omitempty"`
	WallpaperStyle string `json:"wallpaper_style,omitempty"`
	Transition     string `json:"transition,omitempty"`
	Blur           bool   `json:"blur,omitempty"`
	Parallax       bool   `json:"parallax,omitempty"`
	// RefreshRate: Settings › Refresh rate, "" automatic, ui.RefreshStandard
	// or ui.RefreshHigh (display.go).
	RefreshRate string `json:"refresh_rate,omitempty"`
	// BatterySaver: Settings › Battery › Battery saver is on, by the user
	// or by itself at BatterySaverAt percent (0 never); BatterySaverFired:
	// it turned on by itself, or was turned off below that level, since
	// the phone was last charged (saver.go).
	BatterySaver      bool `json:"battery_saver,omitempty"`
	BatterySaverAt    int  `json:"battery_saver_at"`
	BatterySaverFired bool `json:"battery_saver_fired,omitempty"`
	// StandbyExempt: the apps "Not held back in standby" (standbykeep.go).
	StandbyExempt map[string]bool `json:"standby_exempt,omitempty"`
	// The standby pictures (wallpaper.go): unlocked and with the keypad
	// locked; "" is none. Each is a copy, kept apart from the photos.
	WallpaperIdle string `json:"wallpaper_idle,omitempty"`
	WallpaperLock string `json:"wallpaper_lock,omitempty"`
	// Language (a tag), Region (ISO 3166) and Zone (IANA): "" leaves them to
	// the system (language.go, region.go, clock.go). ManualTime: the user
	// sets the clock instead of network time; Clock12: the 12-hour clock.
	Language   string `json:"language,omitempty"`
	Region     string `json:"region,omitempty"`
	Zone       string `json:"time_zone,omitempty"`
	ManualTime bool   `json:"manual_time,omitempty"`
	Clock12    bool   `json:"clock_12h,omitempty"`
	// SimRegion and NetZone: the last SIM's country and the last zone the
	// network gave, for when telephonyd has not said (boot) or no SIM is in.
	SimRegion string `json:"sim_region,omitempty"`
	NetZone   string `json:"net_zone,omitempty"`
	// WifiOff and BTOff: the user turned Wi-Fi or Bluetooth off outside
	// airplane mode; iwd and BlueZ power their radios up whenever they
	// start, and the Shell turns them off again (radiosAtBoot).
	WifiOff bool `json:"wifi_off,omitempty"`
	BTOff   bool `json:"bt_off,omitempty"`
	// Airplane mode (airplane.go): the user's Wi-Fi and Bluetooth switches
	// it restores when it ends, and the radios the user turned on in
	// airplane mode, which it then leaves on (Android and iOS remember
	// that). MobileDataOff: the mobile data switch; DataRoaming: the data
	// roaming switch (off by default); NationalRoamingOff: the national
	// roaming switch off (on by default).
	Airplane           bool `json:"airplane,omitempty"`
	AirplaneWifi       bool `json:"airplane_wifi,omitempty"`
	AirplaneBT         bool `json:"airplane_bt,omitempty"`
	KeepWifi           bool `json:"airplane_keep_wifi,omitempty"`
	KeepBT             bool `json:"airplane_keep_bt,omitempty"`
	MobileDataOff      bool `json:"mobile_data_off,omitempty"`
	DataRoaming        bool `json:"data_roaming,omitempty"`
	NationalRoamingOff bool `json:"national_roaming_off,omitempty"`
	// BTPhonebook: paired devices (by address) allowed or refused the
	// contacts and the call log (btobex.go).
	BTPhonebook map[string]bool `json:"bt_phonebook,omitempty"`
	// WifiMetered: the user's metered choice for Wi-Fi networks by name
	// (ui.MeteredYes, ui.MeteredNo); the others are automatic (metered.go).
	WifiMetered map[string]string `json:"wifi_metered,omitempty"`
	// Alerts: emergency alert levels the user switched on or off
	// (messaging.go); the others keep their default.
	Alerts map[string]bool `json:"alerts,omitempty"`
	// SMSApp: the app the user made the default SMS app ("" the system's
	// Messages, smsrole.go).
	SMSApp string `json:"sms_app,omitempty"`
	// Ringtone and NotifySound: the music library's tracks (media IDs)
	// the user picked for the ringtone and the notification sound, ""
	// the system's tones (ringtone.go).
	Ringtone    string `json:"ringtone,omitempty"`
	NotifySound string `json:"notify_sound,omitempty"`
	// USBMode: what a trusted computer gets (usbmtp.go): ui.USBModeMTP,
	// or "" for network sharing.
	USBMode string `json:"usb_mode,omitempty"`
	// AutoSystemUpdate: system updates download and install by themselves
	// (updateauto.go); off unless the product's profile turns it on.
	AutoSystemUpdate bool `json:"auto_system_update,omitempty"`
	// LocationOff: the user turned location off for every app;
	// LocationApprox: the apps (permission keys) given only their
	// approximate location (location.go); LocationNetworkOff: the network
	// location service is never asked (location_net.go).
	LocationOff        bool            `json:"location_off,omitempty"`
	LocationApprox     map[string]bool `json:"location_approximate,omitempty"`
	LocationNetworkOff bool            `json:"location_network_off,omitempty"`
	// The personal hotspot (hotspot.go): its switch, network name and WPA2
	// passphrase (made up the first time; shown in Settings, never logged),
	// and HotspotWifiOff: Wi-Fi was off when it came on, and stays off
	// when it goes off.
	Hotspot        bool   `json:"hotspot,omitempty"`
	HotspotSSID    string `json:"hotspot_ssid,omitempty"`
	HotspotPass    string `json:"hotspot_passphrase,omitempty"`
	HotspotWifiOff bool   `json:"hotspot_wifi_off,omitempty"`
	// HotspotSecurity ("" WPA2), HotspotHidden, HotspotBand ("" 2.4 GHz)
	// and HotspotMax (devices at once, 0 no limit): ui.HotspotArgs's.
	HotspotSecurity string `json:"hotspot_security,omitempty"`
	HotspotHidden   bool   `json:"hotspot_hidden,omitempty"`
	HotspotBand     string `json:"hotspot_band,omitempty"`
	HotspotMax      int    `json:"hotspot_max_clients,omitempty"`
	// HotspotDayLimit: what the hotspot's devices may use in a day, in
	// bytes, 0 no limit (hotspot_usage.go).
	HotspotDayLimit uint64 `json:"hotspot_daily_limit,omitempty"`
	// The mobile data plan (datausage.go): the monthly allowance in bytes
	// (0 none) and the day its cycles start (0 the 1st); the warning, an
	// amount of its own or else DataWarnPercent of the allowance (0:
	// dataWarnPercent), or none (DataWarnOff); DataLimitOff: the allowance
	// used up holds mobile data off.
	DataLimit       uint64 `json:"data_limit,omitempty"`
	DataCycleDay    int    `json:"data_cycle_day,omitempty"`
	DataWarn        uint64 `json:"data_warning,omitempty"`
	DataWarnPercent int    `json:"data_warning_percent,omitempty"`
	DataWarnOff     bool   `json:"data_warning_off,omitempty"`
	DataLimitOff    bool   `json:"data_limit_off,omitempty"`
	// The apps' own (netpolicy.go): background data off, Data Saver and
	// the apps exempt from it, and each app's mobile data a cycle, in
	// bytes.
	BgDataOff      map[string]bool   `json:"background_data_off,omitempty"`
	DataSaver      bool              `json:"data_saver,omitempty"`
	DataSaverAllow map[string]bool   `json:"data_saver_allow,omitempty"`
	AppDataLimit   map[string]uint64 `json:"app_data_limit,omitempty"`
	// The SOS (sos.go): SOSOff turns the power key's five presses off,
	// SOSAlarmOff the countdown's alarm; SOSNumber is the emergency number
	// it calls ("" the region's), SOSFirst calls it before the contacts;
	// SOSName and SOSMedical are the lock screen's emergency information
	// (sosinfo.go). Here, in shell/ (device class), they are read before
	// the first unlock.
	SOSOff      bool         `json:"sos_off,omitempty"`
	SOSAlarmOff bool         `json:"sos_alarm_off,omitempty"`
	SOSNumber   string       `json:"sos_number,omitempty"`
	SOSFirst    bool         `json:"sos_emergency_first,omitempty"`
	SOSContacts []sosContact `json:"sos_contacts,omitempty"`
	SOSName     string       `json:"sos_name,omitempty"`
	SOSMedical  string       `json:"sos_medical,omitempty"`
	// A11y: Settings › Accessibility (a11y.go).
	A11y a11ySettings `json:"accessibility"`
}

// themes are Settings › Theme's choices, in order (settings.set "theme" takes
// the index); Name is translated where it is shown.
var themes = []struct{ ID, Name string }{{"", "Dark"}, {"light", "Light"}, {"retro", "Retro green"}, {"amber", "Amber"}, {"oled", "True black"}, {"terminal", "Terminal"}}

var autoLockChoices = []int{0, 15, 30, 60}

func defaultSettings() sysSettings {
	return sysSettings{RingVolume: 0.9, MediaVolume: 0.7, NotifyVolume: 0.6, SpeechVolume: 0.7, BatterySaverAt: saverAtDefault, A11y: defaultA11y()}
}

// settingsPaths: where the settings were, at the state directory's top,
// and where they are on a phone whose data is encrypted (moveTopFiles).
func (c *Core) settingsPaths() (old, path string) {
	return filepath.Join(c.cfg.StateDir, "settings.json"), filepath.Join(c.cfg.StateDir, "shell", "settings.json")
}

func (c *Core) settingsPath() string { return statefile.Moved(c.settingsPaths()) }

func (c *Core) loadSettings() {
	c.settings = defaultSettings()
	if c.profile != nil && len(c.profile.Settings) > 0 {
		if err := json.Unmarshal(c.profile.Settings, &c.settings); err != nil {
			c.log.Printf("profile settings: %v", err)
		}
	}
	readState(c.log.Printf, c.settingsPath(), &c.settings)
	c.settings.SpeechVolume = max(c.settings.SpeechVolume, ui.MinSpeechVolume)
	moveWebKeys(c.settings.LocationApprox, func(a, b bool) bool { return a || b })
	textBold = c.settings.A11y.BoldText
	applyTheme(c.settings.Theme, c.settings.A11y.HighContrast)
}

// settingsQueueWait: how long a change the user made waits for a write
// saveSettingsLater queued still under way, as the alarms' (alarmQueueWait).
const settingsQueueWait = alarmQueueWait

// writeSettings writes the file (tests replace it).
var writeSettings = statefile.Write

// saveSettings writes the settings on the loop: a change the user made, on
// the flash before the request returns, after a write saveSettingsLater
// queued still under way. One that does not end in settingsQueueWait has
// it queued behind instead, never to be overtaken by those older settings.
// The error is the write's on the loop (the disk full); one queued behind
// is not waited for (saveSettingsNow's is).
func (c *Core) saveSettings() error {
	raw, _ := json.MarshalIndent(c.settings, "", "  ")
	path := c.settingsPath()
	if c.settingsW.flush(settingsQueueWait) {
		return writeSettings(path, raw, 0o600)
	}
	c.settingsW.do(func() { _ = writeSettings(path, raw, 0o600) })
	return nil
}

// settingsKeepWait: how long past settingsQueueWait a change the user made
// waits for the write still under way to let its own start. One held up
// longer is taken back rather than hold the keys and the screen past the
// loop's watchdog's loopStuck for a write that is not its own.
const settingsKeepWait = settingsQueueWait

// saveSettingsNow is saveSettings for a change the user is told was kept
// or not (keepSettings): queued behind a write still under way, it waits
// for its own write's error, for good once that write has started, as for
// one on the loop. One not started in settingsKeepWait is not written:
// the error says so.
func (c *Core) saveSettingsNow() error {
	raw, _ := json.MarshalIndent(c.settings, "", "  ")
	path := c.settingsPath()
	if c.settingsW.flush(settingsQueueWait) {
		return writeSettings(path, raw, 0o600)
	}
	const queued, started, takenBack = 0, 1, 2
	var state atomic.Int32
	done := make(chan error, 1)
	c.settingsW.do(func() {
		if state.CompareAndSwap(queued, started) {
			done <- writeSettings(path, raw, 0o600)
		}
	})
	select {
	case err := <-done:
		return err
	case <-time.After(settingsKeepWait):
	}
	if state.CompareAndSwap(queued, takenBack) {
		return errors.New(tr.T("The phone is still saving an earlier change, so this one was not saved. Try again."))
	}
	return <-done
}

// keepSettings writes the settings a user's change (settings.set, a Wi-Fi
// network's metered choice, a Bluetooth device's phone book, the
// wallpaper) changed from was. A change the flash did not take (the disk
// full) is not kept: the settings are was again, and the error is the
// write's.
func (c *Core) keepSettings(was sysSettings) error {
	if reflect.DeepEqual(was, c.settings) {
		return nil
	}
	if err := c.saveSettingsNow(); err != nil {
		c.settings = was
		c.log.Printf("settings: a change not kept: %v", err)
		return err
	}
	return nil
}

// whenKept runs f, which applies a change of the settings, once
// settingsSet has written the change; at once outside settingsSet.
func (c *Core) whenKept(f func()) {
	if c.settingsThen != nil {
		*c.settingsThen = append(*c.settingsThen, f)
		return
	}
	f()
}

// clone is s with maps and pointers of its own: one shared with the
// settings in force would keep a change keepSettings puts back.
func (s sysSettings) clone() sysSettings {
	s.OutputVolumes, s.CallVolumes = maps.Clone(s.OutputVolumes), maps.Clone(s.CallVolumes)
	s.StandbyExempt, s.LocationApprox, s.BTPhonebook = maps.Clone(s.StandbyExempt), maps.Clone(s.LocationApprox), maps.Clone(s.BTPhonebook)
	s.WifiMetered, s.Alerts = maps.Clone(s.WifiMetered), maps.Clone(s.Alerts)
	s.BgDataOff, s.DataSaverAllow, s.AppDataLimit = maps.Clone(s.BgDataOff), maps.Clone(s.DataSaverAllow), maps.Clone(s.AppDataLimit)
	s.SOSContacts = slices.Clone(s.SOSContacts)
	if p := s.A11y.PowerEndsCall; p != nil {
		on := *p
		s.A11y.PowerEndsCall = &on
	}
	return s
}

// saveSettingsLater writes the settings off the loop: what nobody waits
// for, the network's word (the SIM's region, the network's zone) and the
// battery saver turning on or off by itself.
func (c *Core) saveSettingsLater() {
	raw, _ := json.MarshalIndent(c.settings, "", "  ")
	path := c.settingsPath()
	c.settingsW.do(func() { _ = writeSettings(path, raw, 0o600) })
}

// applyVolumes hands the volumes to audiod (when it comes up, and on change).
func (c *Core) applyVolumes() {
	s := c.settings
	for cat, v := range map[string]float64{audio.Ring: s.RingVolume, audio.Alarm: s.RingVolume, audio.Media: s.MediaVolume, audio.Notify: s.NotifyVolume, audio.Speech: s.SpeechVolume} {
		c.sendVolume(cat, v, "")
	}
	for key, v := range s.OutputVolumes {
		c.sendVolume(audio.Media, v, key)
	}
	for key, v := range s.CallVolumes {
		c.sendVolume(audio.Call, v, key)
	}
	if a := s.A11y; a.Mono || a.Balance != 0 {
		c.applyChannels()
	}
}

// about is what Settings → About phone shows.
func (c *Core) about() map[string]any {
	kernel := kernelRelease()
	dev := c.screenDev
	screen := tr.T("Text %d×%d characters", c.cfg.W, c.cfg.H)
	if dev.Width > 0 {
		screen = fmt.Sprintf("%s · %d×%d", tr.T(dev.Name), dev.Width, dev.Height)
	}
	// The hardware keypad, not the input method (scripts type on QWERTY).
	keypad := map[string]string{"t9": tr.T("12-key"), "qwerty": tr.T("QWERTY"), "full": tr.T("Wide QWERTY")}[dev.Keypad]
	if keypad == "" {
		keypad = map[bool]string{true: tr.T("12-key"), false: tr.T("QWERTY")}[c.ownKeypad() == "t9"]
	}
	out := map[string]any{"system": Brand, "version": shownVersion(), "proto": ui.Proto, "screen": screen,
		"keypad": keypad, "kernel": kernel, "apps": len(c.apps), "uptime": time.Since(c.started).Round(time.Second).String()}
	if c.renderer != nil {
		out["renderer"] = c.renderer.String()
	}
	if c.profile != nil && c.profile.Product != "" {
		out["product"] = c.profile.Product
	}
	return out
}

// SystemVersion is shown in About phone; a release sets it when it links
// (-X github.com/kario-os/kario/shell.SystemVersion=<version>, PHONE_VERSION in
// the phone-fw recipe). A development build's is not a release version
// (releaseVersion) and is shown translated.
var SystemVersion = "0.6 (prototype)"

// shownVersion is SystemVersion as the user reads it.
func shownVersion() string { return tr.T(SystemVersion) }

func (c *Core) settingsGet() map[string]any {
	recent := c.Crashes()[max(0, len(c.Crashes())-10):]
	names, cur := make([]string, len(themes)), 0
	for i, t := range themes {
		names[i] = tr.T(t.Name)
		if t.ID == c.settings.Theme {
			cur = i
		}
	}
	shown := c.settings
	shown.MediaVolume = c.mediaVolume()
	out := map[string]any{"settings": shown, "auto_lock_choices": autoLockChoices, "screen_off_choices": screenOffChoices, "about": c.about(), "crashes": recent,
		ui.SettingDeviceUnlocked: c.unlocked(), "themes": names, "theme_index": cur}
	for k, v := range c.localeSettings() {
		out[k] = v
	}
	out["data_usage"] = c.dataUsageView()
	pw := c.power()
	out["energy"], out["battery"] = c.energyView(), map[string]any{"level": pw.Level, "charging": pw.Charging, "simulated": pw.Simulated, "unknown": pw.Unknown}
	if n := c.sleep.night; n != nil && time.Since(n.Until) < nightWithin {
		out["standby_budget"] = n
	}
	if t := c.todayView(); t != nil {
		out["battery_today"] = t
	}
	out["standby_apps"] = c.standbyApps()
	if c.tel != nil {
		out["sim"] = map[string]any{"state": c.tel.Sim, "pin_lock": c.tel.PinLock}
		// Not in about(): that goes into compatibility reports.
		if c.tel.IMEI != "" {
			out["imei"] = c.tel.IMEI
		}
	}
	// How the boot before ended (phone-lastboot.service, hal/lastboot);
	// absent where nothing keeps it (the developer machine).
	if r, ok := lastboot.Read(c.cfg.StateDir); ok {
		out["last_restart"] = r.Last
	}
	// Known at once, unlike the radios' state (iwd and BlueZ take seconds):
	// Settings opens their pages with the switch before those answer.
	out["radios"] = map[string]bool{"wifi": c.wifi != nil, "bluetooth": c.bt != nil}
	out["security"] = c.securityInfo()
	out["reset"] = c.resetView()
	if v := c.dataCrypt(); v != nil {
		out["datacrypt"] = v
	}
	out["alerts"] = c.alertsView()
	out["sound"] = c.soundView()
	if v := c.a11y.voice; v != nil {
		out["speech"] = v
	}
	out["roles"] = c.rolesView()
	out["blocking"] = c.sms.blocks
	out["screen_time"], out["minor"] = c.screenTimeView(), c.minorView()
	out["usb"] = c.usbView()
	out["developer"] = c.developerView()
	out["saver"] = c.saverView()
	out["reports"] = c.reportsView()
	out["storage"] = c.storageView()
	out[ui.SettingLocation] = c.locationView()
	out[ui.SettingSOS] = c.sosView()
	out["display"] = c.displayView()
	// Where the end key is the power key, the end key hangs up anyway.
	if c.powerKey {
		out[ui.SettingPowerEndsCall] = c.powerEndsCall()
	}
	// Only a phone with a touchscreen draws a keypad on it.
	if c.touchSKU() {
		out[ui.SettingSoftKeypadT9] = c.settings.SoftKeypadT9
	}
	if c.cfg.SKU.Lid != "" {
		out[ui.SettingLidAnswer], out[ui.SettingLidHangup] = c.lidAnswers(), c.lidHangsUp()
	}
	out["backlight"] = map[string]any{"brightness": c.brightness(), "simulated": c.screen.blSim, "level": c.level(),
		"lux": math.Round(max(c.screen.lux, 0)), "sensor_simulated": c.screen.alsSim}
	if v := c.accelView(); v != nil {
		out["accelerometer"] = v
	}
	return out
}

// settingsSet is settings.set of the settings kept here. The change is
// written before anything applies it (whenKept): one the flash did not
// take (the disk full) is not kept, in memory as on the disk, nothing has
// applied it, and the error is the write's.
func (c *Core) settingsSet(key string, v float64) error {
	was := c.settings.clone()
	then, err := c.changeSetting(key, v)
	if err != nil {
		c.settings = was
		return err
	}
	if err := c.keepSettings(was); err != nil {
		return err
	}
	for _, f := range then {
		f()
	}
	return nil
}

// changeSetting is settingsSet's change of the settings; then applies it.
// What changes nothing kept here (a dialog, a report, the clock) is done
// at once.
func (c *Core) changeSetting(key string, v float64) (then []func(), err error) {
	c.settingsThen = &then
	defer func() { c.settingsThen = nil }()
	vol := func(p *float64) error {
		if v < 0 || v > 1 {
			return errors.New("volume must be 0–1")
		}
		*p = v
		c.whenKept(c.applyVolumes)
		return nil
	}
	switch key {
	case ui.SettingAutoLock:
		err = errors.New("auto_lock must be one of the choices")
		for _, ch := range autoLockChoices {
			if int(v) == ch {
				c.settings.AutoLock, err = ch, nil
			}
		}
	case ui.SettingScreenOff:
		err = errors.New("screen_off must be one of the choices, or 0 for the default")
		for _, ch := range append([]int{0}, screenOffChoices...) {
			if v == float64(ch) {
				c.settings.ScreenOff, err = ch, nil
			}
		}
	case ui.SettingRingVolume:
		err = vol(&c.settings.RingVolume)
	case ui.SettingMediaVolume:
		if v < 0 || v > 1 {
			err = errors.New("volume must be 0–1")
			break
		}
		c.mediaVolumeSet(v)
	case ui.SettingNotifyVolume:
		err = vol(&c.settings.NotifyVolume)
	case ui.SettingSpeechVolume:
		if v >= 0 {
			v = max(v, ui.MinSpeechVolume)
		}
		err = vol(&c.settings.SpeechVolume)
	case ui.SettingIMEFuzzy:
		c.settings.IMEFuzzy = v != 0
		c.whenKept(func() { c.ime.SetFuzzy(c.settings.IMEFuzzy) })
	case ui.SettingSoftKeypadT9:
		c.settings.SoftKeypadT9 = v != 0
	case ui.SettingLidAnswer, ui.SettingLidHangup:
		if c.cfg.SKU.Lid == "" {
			err = errors.New("the phone has no lid")
			break
		}
		if key == ui.SettingLidAnswer {
			c.settings.LidAnswerOff = v == 0
		} else {
			c.settings.LidHangupOff = v == 0
		}
	case ui.SettingSilent:
		if c.soundSwitch.pos != "" {
			err = errSoundSwitch
			break
		}
		c.settings.Silent = v != 0
		c.whenKept(func() {
			if c.settings.Silent && c.ringing() {
				c.silenceRing("the silent mode")
			}
		})
	case ui.SettingDeviceUnlocked:
		c.confirmUnlock(v != 0)
	case ui.SettingCrashSend:
		// v indexes the recent records settingsGet lists.
		c.confirmCrashSend(int(v))
	case ui.SettingReportSave, ui.SettingReportShare, ui.SettingReportDelete:
		err = c.reportAction(key, v)
	case ui.SettingLargeText:
		err = c.setLargeText(v)
	case ui.SettingBatteryPercent:
		c.settings.HidePercent = v == 0
	case ui.SettingNetSpeed:
		c.settings.NetSpeed = v != 0
		c.whenKept(func() { c.speed = netSpeed{} })
	case ui.SettingBrightness:
		c.settings.Brightness = min(max(int(v), ui.MinBrightness), 100)
		c.whenKept(c.brightnessChanged)
	case ui.SettingMotion:
		err = c.setMotion(v)
	case ui.SettingRefreshRate:
		err = c.setRefreshRate(v)
	case ui.SettingAutoBrightness:
		c.settings.AutoBrightness = v != 0
		c.whenKept(c.brightnessChanged)
	case ui.SettingLiftToWake:
		err = c.setLiftToWake(v != 0)
	case ui.SettingTheme:
		if i := int(v); v >= 0 && i < len(themes) && float64(i) == v {
			c.settings.Theme = themes[i].ID
			c.whenKept(func() { applyTheme(c.settings.Theme, c.settings.A11y.HighContrast) })
		} else {
			err = errors.New("no such theme")
		}
	case ui.SettingAccent, ui.SettingIconStyle, ui.SettingClockStyle, ui.SettingWallpaperStyle, ui.SettingTransition, ui.SettingBlur, ui.SettingParallax,
		ui.SettingEffects:
		err = c.setAppearance(key, v)
	case ui.SettingWallpaperClear:
		// 1: the standby picture, 2: the lock screen's, 3: both.
		c.clearWallpaper(int(v))
	case ui.SettingDeveloperMode:
		on := v != 0
		c.settings.DeveloperMode = on
		c.whenKept(func() {
			// Every installed app is checked again against the roots now trusted.
			for _, a := range c.apps {
				a.verified = false
			}
			c.usbDeveloperMode()
			c.log.Printf("developer mode %v", on)
		})
		if !on {
			c.devOptionsOff()
		}
		c.whenKept(func() {
			if !on {
				c.forgetDevKeys("developer mode is off")
			} else if c.oem.prog != "" && !c.oem.busy {
				c.oemRun("", nil)
			}
		})
	case ui.SettingDevKeysRevoke:
		c.forgetDevKeys("revoked in Settings")
	case ui.SettingStayAwake, ui.SettingUSBAwake, ui.SettingNoDeepStandby:
		err = c.setDevOption(key, v != 0)
	case ui.SettingBatterySaver, ui.SettingBatterySaverAt:
		err = c.setSaver(key, v)
	case ui.SettingLanguage, ui.SettingRegion, ui.SettingTimeZone, ui.SettingAutoTime, ui.SettingTime, ui.SettingClock24:
		err = c.setLocale(key, v)
	case ui.SettingAlertExtreme, ui.SettingAlertSevere, ui.SettingAlertAmber, ui.SettingAlertTest:
		err = c.setAlert(key, v)
	case ui.SettingUSBMode:
		err = c.setUSBMode(v)
	case ui.SettingAutoSystemUpdate:
		c.settings.AutoSystemUpdate = v != 0
		c.whenKept(func() { c.log.Printf("automatic system updates %v", c.settings.AutoSystemUpdate) })
	case ui.SettingDataLimit, ui.SettingDataCycleDay, ui.SettingDataWarning, ui.SettingDataWarningPercent, ui.SettingDataLimitOff:
		err = c.setDataPlan(key, v)
	case ui.SettingHighContrast, ui.SettingBoldText, ui.SettingColorInversion, ui.SettingColorCorrection, ui.SettingMagnification,
		ui.SettingScreenReader, ui.SettingReaderOnDemand, ui.SettingKeyRepeatDelay, ui.SettingKeyRepeatRate, ui.SettingStickyKeys,
		ui.SettingSlowKeys, ui.SettingLongPress, ui.SettingKeyFeedback, ui.SettingMonoAudio, ui.SettingAudioBalance, ui.SettingA11yShortcut,
		ui.SettingShortcutAsked, ui.SettingPowerEndsCall:
		err = c.setA11y(key, v)
	default:
		err = fmt.Errorf("unknown setting %q", key)
	}
	return then, err
}

// brightnessChanged puts a brightness or automatic brightness set in force.
func (c *Core) brightnessChanged() {
	c.resetAutoLevel()
	c.applyBrightness()
}

// autoLock locks the keypad after the idle screen has sat untouched for the
// chosen time (Nokia's automatic keyguard).
func (c *Core) autoLock() {
	s := c.settings.AutoLock
	if s <= 0 || c.keylock || c.fg != nil || len(c.overlays) > 0 || c.anyCall() {
		return
	}
	if top := c.sys.top(); top == nil || top.S.ID != "sys.idle" {
		return
	}
	if c.now().Sub(c.lastKey) >= time.Duration(s)*time.Second {
		c.keylock = true
		c.log.Printf("keypad locked after %ds idle", s)
	}
}

// unlocked: the owner unlocked the device (keystore.SetUnlocked).
func (c *Core) unlocked() bool {
	_, err := os.Stat(keystore.UnlockedPath(c.cfg.StateDir))
	return err == nil
}

// devModeSetting is settings.set developer_mode; false for another key.
// Developer mode gives a computer trusted on the cable the developer link
// (27-usb-typec.md §4): with a lock-screen PIN set, turning it on takes the
// PIN first, as unlocking the device does, so holding the unlocked phone is
// not enough. The answer waits for the PIN: Settings shows its switch from
// the answer.
func (c *Core) devModeSetting(args ui.SettingArgs, done func(error)) bool {
	if args.Key != ui.SettingDeveloperMode {
		return false
	}
	if args.Value == 0 || c.settings.DeveloperMode || !c.lock.pin {
		done(c.settingsSet(args.Key, args.Value))
		return true
	}
	c.askLockPIN("devmode", 0, func(_ string, err error) {
		if err == nil {
			err = c.settingsSet(args.Key, args.Value)
		}
		done(err)
	})
	return true
}

// confirmUnlock asks the owner, in a system dialog, before unlocking or
// locking the device again: both erase every app key in the keystore, and
// unlocking leaves attestation's ever_unlocked on for good. So with a
// lock-screen PIN set the PIN comes first, as for allowing OEM unlocking:
// holding the phone unlocked is not enough.
func (c *Core) confirmUnlock(on bool) {
	if on == c.unlocked() {
		return
	}
	if !c.lock.pin {
		c.unlockDialog(on)
		return
	}
	c.askLockPIN(map[bool]string{true: "unlock", false: "relock"}[on], 0, func(_ string, err error) {
		if err == nil {
			c.unlockDialog(on)
		}
	})
}

func (c *Core) unlockDialog(on bool) {
	text := tr.T("Unlock the device?\nEvery app's keys are erased; then system components you built yourself (such as a renderer) can be swapped in, device attestation reports “unlocked”, and payment apps may refuse service.")
	done := tr.T("Device unlocked")
	if !on {
		text = tr.T("Lock it again?\nEvery app's keys are erased once more, and the swapped-in system components are no longer used.")
		done = tr.T("Device locked again")
	}
	c.pushOverlay(&confirmOverlay{text: text, trust: true, onYes: func() {
		c.broker.call(svc.Keystored, svc.KeySetUnlocked, map[string]bool{"on": on}, nil, func(err error) {
			if err != nil {
				c.showToast(tr.T("Failed: %v", err))
				return
			}
			c.log.Printf("device unlocked=%v by the owner", on)
			c.pushKeyChanged()
			c.showToast(done)
		})
	}})
}

// rendererPaths: where the owner's renderer was, at the state directory's
// top, and where it is on a phone whose data is encrypted (MoveRenderer).
func rendererPaths(stateDir string) (old, path string) {
	return filepath.Join(stateDir, "renderer"), filepath.Join(stateDir, "shell", "renderer")
}

// MoveRenderer moves the owner's renderer at the state directory's top
// into shell/ where that is encrypted (statefile.MoveAtStart), as the
// Shell starts and before RendererOverride reads it: a renderer that
// crashes is started again from the path read.
func MoveRenderer(start time.Time, logf func(string, ...any), stateDir string) {
	old, path := rendererPaths(stateDir)
	statefile.MoveAtStart(start, logf, old, path)
}

// RendererOverride is a renderer the owner put in the state directory of an
// unlocked device (their own build, e.g. the GPLv3 phone-gui), or "": in
// shell/, or at the top until a start moves it (statefile.Moved).
func RendererOverride(stateDir string) string {
	if _, err := os.Stat(keystore.UnlockedPath(stateDir)); err != nil {
		return ""
	}
	p := statefile.Moved(rendererPaths(stateDir))
	if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
		return p
	}
	return ""
}

// localeSettings is what Settings › Language, Region and Date and time
// show: the lists settings.set takes the 1-based index in, what is in
// force and what the system would choose.
func (c *Core) localeSettings() map[string]any {
	lang := c.locale.lang
	type named struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	var langs []named
	for _, l := range i18n.Languages() {
		langs = append(langs, named{l.ID, l.Name})
	}
	var regions []named
	for _, r := range regionList(lang) {
		regions = append(regions, named{r.Code, localName(r.Names, lang, r.Code)})
	}
	autoRegion, regionFrom := c.autoRegion()
	region := c.region()
	var regionZones []string
	if r := regionByCode(region); r != nil {
		regionZones = r.Zones
	}
	now := time.Now().In(c.zone())
	zone, zoneFrom := c.zoneInForce()
	auto, autoFrom := c.autoZone()
	return map[string]any{
		"languages": langs, ui.SettingLanguage: lang, "language_auto": c.autoLanguage(),
		"regions": regions, ui.SettingRegion: region, "region_auto": map[string]string{"code": autoRegion, "from": regionFrom},
		"zones": zoneList(lang, now), "region_zones": regionZones,
		ui.SettingTimeZone: map[string]string{"id": zone.String(), "city": zoneCity(zone.String(), lang), "from": zoneFrom},
		"time_zone_auto":   map[string]string{"id": auto.String(), "city": zoneCity(auto.String(), lang), "from": autoFrom},
		"clock": map[string]any{"date": now.Format(time.DateOnly), "time": now.Format("15:04"), "date_text": dateText(now),
			"time_text": c.clockText(now), "text": dateText(now) + " " + c.clockText(now), "can_set": canSetClock(), "ntp": c.locale.timeSync},
	}
}

// setLocale is settings.set for the language, the region and the time.
func (c *Core) setLocale(key string, v float64) error {
	i := int(v)
	if float64(i) != v || i < 0 {
		return fmt.Errorf("%s takes an index", key)
	}
	switch key {
	case ui.SettingLanguage:
		langs := i18n.Languages()
		if i > len(langs) {
			return errors.New("no such language")
		}
		c.settings.Language = ""
		if i > 0 {
			c.settings.Language = langs[i-1].ID
		}
	case ui.SettingRegion:
		list := regionList(c.locale.lang)
		if i > len(list) {
			return errors.New("no such region")
		}
		c.settings.Region = ""
		if i > 0 {
			c.settings.Region = list[i-1].Code
		}
	case ui.SettingTimeZone:
		zones := zoneList(c.locale.lang, time.Now())
		if i > len(zones) {
			return errors.New("no such time zone")
		}
		c.settings.Zone = ""
		if i > 0 {
			c.settings.Zone = zones[i-1].ID
		}
	case ui.SettingAutoTime:
		c.settings.ManualTime = v == 0
		c.whenKept(c.applyTimeSync)
	case ui.SettingClock24:
		c.settings.Clock12 = v == 0
		c.whenKept(c.refreshSystemScreens)
	case ui.SettingTime:
		return c.setManualTime(v)
	}
	c.whenKept(c.applyLocale)
	return nil
}
