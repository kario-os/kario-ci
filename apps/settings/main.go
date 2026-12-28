// Settings is a privileged system app: perm.* and settings.* capabilities
// require the "system" manifest permission. It reviews app permissions and
// edits the system settings the shell keeps (volumes, auto keypad lock).
package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

var stateLabel = map[string]string{"granted": "Allowed", "denied": "Denied", "ask": "Ask", "wifi": "Wi-Fi only"}

type settings struct {
	Settings struct {
		AutoLock      int     `json:"auto_lock"`
		ScreenOff     int     `json:"screen_off"`
		RingVolume    float64 `json:"ring_volume"`
		MediaVolume   float64 `json:"media_volume"`
		NotifyVolume  float64 `json:"notify_volume"`
		SpeechVolume  float64 `json:"speech_volume"`
		DeveloperMode bool    `json:"developer_mode"`
		Silent        bool    `json:"silent"`
		LargeText     bool    `json:"large_text"`
		LargerText    bool    `json:"larger_text"`
		IMEFuzzy      bool    `json:"ime_fuzzy"`
		HidePercent   bool    `json:"hide_battery_percent"`
		NetSpeed      bool    `json:"net_speed"`
		Brightness    int     `json:"brightness"`
		AutoBright    bool    `json:"auto_brightness"`
		LiftToWake    bool    `json:"lift_to_wake"`
		Motion        string  `json:"motion"`
		WallpaperIdle string  `json:"wallpaper_idle"`
		WallpaperLock string  `json:"wallpaper_lock"`
		// The rest of the Appearance page (appearance.go).
		Accent         string `json:"accent"`
		IconStyle      string `json:"icon_style"`
		ClockStyle     string `json:"clock_style"`
		WallpaperStyle string `json:"wallpaper_style"`
		Transition     string `json:"transition"`
		Blur           bool   `json:"blur"`
		Parallax       bool   `json:"parallax"`
		// "" leaves them to the system (language.go).
		Language   string `json:"language"`
		Region     string `json:"region"`
		Zone       string `json:"time_zone"`
		ManualTime bool   `json:"manual_time"`
		Clock12    bool   `json:"clock_12h"`
		// AutoSystemUpdate: system updates install by themselves.
		AutoSystemUpdate bool `json:"auto_system_update"`
		// A11y: Settings › Accessibility (a11y.go).
		A11y a11yInfo `json:"accessibility"`
	} `json:"settings"`
	// Sound: the sound mode in force (ui.SoundRing, ...) and whether the
	// phone's sound switch sets it (then it is shown, not chosen); the
	// ringtone and notification sound picked (ringtone.go).
	Sound struct {
		Mode        string     `json:"mode"`
		Switch      bool       `json:"switch"`
		Ringtone    pickedTone `json:"ringtone"`
		NotifySound pickedTone `json:"notify_sound"`
	} `json:"sound"`
	Choices []int `json:"auto_lock_choices"`
	// ScreenOffChoices: seconds without a key before the screen goes off.
	ScreenOffChoices []int `json:"screen_off_choices"`
	// Themes are the names settings.set "theme" takes the index of.
	Themes     []string       `json:"themes"`
	ThemeIndex int            `json:"theme_index"`
	About      map[string]any `json:"about"`
	Unlocked   bool           `json:"device_unlocked"`
	Crashes    []struct {
		Time   time.Time `json:"time"`
		Name   string    `json:"name"`
		Reason string    `json:"reason"`
		Log    []string  `json:"log"`
	} `json:"crashes"`
	Backlight struct {
		Brightness int  `json:"brightness"`
		Simulated  bool `json:"simulated"`
		// Level is the backlight now (the automatic one's), Lux the light
		// sensor's reading; SensorSimulated: the machine has no sensor.
		Level           int     `json:"level"`
		Lux             float64 `json:"lux"`
		SensorSimulated bool    `json:"sensor_simulated"`
	} `json:"backlight"`
	// Accel: the phone's accelerometer, absent without one (the row of
	// lift to wake is there only with one).
	Accel *struct {
		Simulated bool `json:"simulated"`
	} `json:"accelerometer"`
	Data    ui.TrafficUsage  `json:"data_usage"`
	Energy  []ui.EnergyEntry `json:"energy"`
	Battery batteryInfo      `json:"battery"`
	// IMEI is the baseband's, "" without one.
	IMEI string `json:"imei"`
	// LastRestart: how the boot before ended (hal/lastboot); absent where
	// nothing keeps it.
	LastRestart *struct {
		Reason  string `json:"reason"`
		Summary string `json:"summary"`
		Cause   string `json:"cause"`
	} `json:"last_restart"`
	Storage storageInfo `json:"storage"`
	// PowerEndsCall: the power key hangs up a call; absent where the
	// board has no power key of its own (the end key hangs up).
	PowerEndsCall *bool `json:"power_ends_call"`
	// SoftKeypadT9: text fields get the on-screen 9-key pad, not the full
	// keyboard; absent where the phone has keys and no keypad on screen.
	SoftKeypadT9 *bool `json:"soft_keypad_t9"`
	// LidAnswer and LidHangup: a flip's Open to answer and Close to end
	// call; absent where the phone has no lid.
	LidAnswer *bool `json:"lid_answer"`
	LidHangup *bool `json:"lid_hangup"`
	// Sim is absent without a baseband.
	Sim *struct {
		State   string `json:"state"`
		PinLock bool   `json:"pin_lock"`
	} `json:"sim"`
	// Radios: which radios the device has, known before their daemons
	// answer (radios.go); absent from an older Shell.
	Radios *struct {
		Wifi      bool `json:"wifi"`
		Bluetooth bool `json:"bluetooth"`
	} `json:"radios"`
	localeInfo
	securityInfo
	usbInfo
	alertsInfo
	rolesInfo
	blockInfo
	wellbeingInfo
	resetInfo
	dataCryptInfo
	displayInfo
	devInfo
	saverInfo
	standbyInfo
	standbyAppsInfo
	reportsInfo
	voiceInfo
	sosInfo
}

func bytesLabel(n uint64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	case n < 1<<30:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.2f GB", float64(n)/(1<<30))
}

func pct(v float64) string { return fmt.Sprintf("%d%%", int(v*100+0.5)) }

func setLabel(path string) string {
	return map[bool]string{true: tr.T("Photo"), false: tr.T("Default")}[path != ""]
}

func lockLabel(s int) string {
	switch {
	case s == 0:
		return tr.T("Off")
	case s < 60:
		return tr.T("%d s", s)
	}
	return tr.T("%d min", s/60)
}

type app struct {
	a       *sdk.App
	perms   []ui.PermEntry
	s       settings
	sets    []ui.SettingArgs // the changes not answered yet (set)
	visible string
	// started: the start's first page is up; afterStart is what waits for
	// it (whenStarted).
	started    bool
	afterStart []func()
	// apps are the apps, with the settings they declare and their privacy
	// labels (App settings).
	apps  []ui.AppSettings
	upd   update
	tones tonePicker // the ringtone picker's tracks (ringtone.go)
	// The radios (radios.go); radioPage: the Wi-Fi or Bluetooth page is open
	// (they refresh while it is).
	wifi      ui.WifiState
	bt        ui.BTState
	radio     ui.RadioState
	radioPage string
	// radioOpening: the page went up with the state last known;
	// radioHeld: the page whose switch was pressed before its radio's
	// state was known, pressed once it is (radios.go).
	radioOpening bool
	radioHeld    string
	// radios keeps the switches pressed from the refreshes (kept.go).
	radios    kept
	eapMethod int    // the enterprise network page's method (eapMethods)
	pair      btPair // Bluetooth › Pair new device (radios.go)
	// pages: the IDs of the pages open above the root that push opened,
	// after the page shown alone if it is the time zones or the accounts
	// (handed over by OnSave).
	pages []string
	// alone: a deep link's page is the only one (showAlone), until
	// Settings leaves the front.
	alone bool
	// updatePage: System update is open (it refreshes while installing or
	// on trial); updGen counts its actions, updActing is the one waiting
	// for its answer and updPolling a refresh that is (pollUpdate);
	// updRestarted: the system took its restart, until the page is opened
	// again.
	updatePage   bool
	updGen       int
	updActing    string
	updPolling   bool
	updRestarted bool
	// keepLock: the reset page's choice to keep the anti-theft lock.
	keepLock bool
	// sosWaiting: a change of the SOS waits for its answer (safety.go).
	sosWaiting bool
	// helpSlot, helpNoPair: the system slot running and system.update
	// saying there is no A/B pair, for Help (help.go); counting,
	// cleaning: Storage's count of what takes the space, its clean-up of
	// the caches is under way (storage.go).
	helpSlot           string
	helpNoPair         bool
	counting, cleaning bool
	// The refreshes of the Mobile network and APN pages, the VPN pages and
	// the accounts pages.
	mobileTick, vpnTick, acctTick refresher
	// About phone › Open-source licences (licenses.go).
	lic licenses
}

// update is system.update's answer (the shell's UpdateStatus).
type update struct {
	Supported bool   `json:"supported"`
	Version   string `json:"version"`
	Slot      string `json:"slot"`
	Pending   string `json:"pending"`
	State     string `json:"state"`
	Error     string `json:"error"`
	Held      string `json:"held"`
	// Rollout: the server's version goes out in stages (update.go).
	Rollout *rollout `json:"rollout"`
	// Progress of the install: RAUC's percent, an incremental bundle's
	// operations; Retry: the download stopped and is tried again.
	Progress *struct {
		Percent int `json:"percent"`
		Done    int `json:"done"`
		Total   int `json:"total"`
		Resumed int `json:"resumed"`
	} `json:"progress"`
	Retry *struct {
		Attempt int    `json:"attempt"`
		Of      int    `json:"of"`
		At      string `json:"at"`
	} `json:"retry"`
	Tonight bool `json:"tonight"`
	// InstallTonight: the offer installs tonight, NightNote says when;
	// NightSkipped: why last night did not.
	InstallTonight bool   `json:"install_tonight"`
	NightNote      string `json:"night_note"`
	NightSkipped   string `json:"night_skipped"`
	// Paused: why an install that stopped part way waits; the user's goes
	// on when installed again.
	Paused       string `json:"paused"`
	PausedByUser bool   `json:"paused_by_user"`
	// Updated: this start found the last update's system good.
	Updated *struct {
		Version string `json:"version"`
		Notes   string `json:"notes"`
	} `json:"updated"`
	// Good: the slot last marked good; another than Slot, the system
	// running is on trial and Good is the one the phone goes back to.
	Good string `json:"good"`
	// TrialFailed: the new system on trial did not pass its health check
	// (the shell's words).
	TrialFailed string `json:"trial_failed"`
	Available   *struct {
		Version string `json:"version"`
		Size    int64  `json:"size"`
		Notes   string `json:"notes"`
		// Delta: the incremental bundle for the system this phone runs.
		Delta *struct {
			Size int64 `json:"size"`
		} `json:"delta"`
	} `json:"available"`
}

func slotName(s string) string { return tr.T("System slot %s", strings.ToUpper(s)) }

// onTrial: the system running is not yet marked good (the shell's
// onTrial); without Good the shell does not know.
func (u update) onTrial() bool { return u.Supported && u.Good != "" && u.Good != u.Slot }

func (p *app) updateScreen() ui.Screen {
	u := p.upd
	restarting := p.updActing == ui.UpdateReboot || p.updRestarted
	s := ui.Screen{ID: "update", Title: tr.T("System update"), Busy: p.updActing == ui.UpdateCheck || restarting}
	row := func(id, title, value string) ui.Node {
		return ui.Node{Kind: ui.KindItem, ID: id, Title: title, Trailing: value}
	}
	s.Body = append(s.Body, row("version", tr.T("Current version"), u.Version))
	if !u.Supported {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("This device cannot update online: it has no A/B pair of system partitions.")))
		return s
	}
	s.Actions = append(s.Actions, ui.Action{ID: "check", Label: tr.T("Check for updates"), Key: "c"})
	running := slotName(u.Slot)
	if u.onTrial() {
		running = tr.T("%s (on trial)", running)
	}
	s.Body = append(s.Body, row("slot", tr.T("Running"), running))
	if u.Pending != "" {
		s.Body = append(s.Body, row("pending", tr.T("Next start"), tr.T("%s (newly installed)", slotName(u.Pending))))
	}
	switch {
	case u.TrialFailed != "" && u.Error != u.TrialFailed:
		s.Body = append(s.Body, sdk.Styled(ui.StyleWarn, u.TrialFailed))
	case u.onTrial() && u.TrialFailed == "":
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("The new system is on trial: it is kept once it passes its check, a few minutes after the restart, and updates install after that. If it does not pass, the phone goes back to %s.", slotName(u.Good))))
	}
	// A page action, not a row: the offer stays the page's only focusable
	// row, so Install is what OK and the palette reach.
	s.Actions = append(s.Actions, ui.Action{ID: ui.SettingAutoSystemUpdate, Label: tr.T("Switch automatic updates"), Key: "a"})
	s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "auto", Title: tr.T("Automatic updates"),
		Subtitle: tr.T("Downloads and installs on Wi-Fi, charging or with the battery at least half full; then asks to restart"),
		Role:     ui.RoleSwitch, Checked: p.s.Settings.AutoSystemUpdate})
	switch u.State {
	case "installing":
		s.Body = append(s.Body, sdk.Styled(ui.StyleAccent, tr.T("Installing… You can keep using the phone meanwhile.")))
		if line := installProgress(u); line != "" {
			s.Body = append(s.Body, sdk.Styled(ui.StyleDim, line))
		}
		s.Actions = append(s.Actions, ui.Action{ID: ui.UpdatePause, Label: tr.T("Pause"), Key: "p"})
	case "installed":
		s.Body = append(s.Body, sdk.Styled(ui.StyleOK, tr.T("Installed; it takes effect after a restart.")))
		switch {
		case restarting:
			s.Body = append(s.Body, sdk.Styled(ui.StyleAccent, tr.T("Restarting…")))
		case u.InstallTonight:
			s.Body = append(s.Body, sdk.Styled(ui.StyleDim, u.NightNote))
		case u.Tonight:
			s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("It restarts tonight while the phone is not in use.")))
		}
		if !restarting {
			s.Actions = append(s.Actions, ui.Action{ID: "reboot", Label: tr.T("Restart"), Key: "r", Confirm: tr.T("Restart into the new system now?")})
		}
	case "failed":
		s.Body = append(s.Body, sdk.Styled(ui.StyleWarn, tr.T("Not updated: %s", u.Error)))
	}
	if d := u.Updated; d != nil && u.State == "idle" {
		s.Body = append(s.Body, sdk.Styled(ui.StyleOK, tr.T("Updated to %s", d.Version)))
		s.Body = append(s.Body, notesBody(d.Notes)...)
	}
	if u.Paused != "" {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, u.Paused))
	}
	if u.Held != "" {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No update to install for now: %s", u.Held)))
		if r := u.Rollout; r != nil && u.Available == nil {
			s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "rollout", Title: tr.T("Staged rollout"),
				Subtitle: tr.T("%g%% of phones so far; this phone by %g%%", r.Share, r.Turn), Actions: []ui.Action{sdk.Open(tr.T("Open"))}})
		}
	}
	if u.InstallTonight {
		if u.State != "installed" {
			s.Body = append(s.Body, sdk.Styled(ui.StyleAccent, u.NightNote))
		}
		s.Actions = append(s.Actions, ui.Action{ID: ui.UpdateCancelTonight, Label: tr.T("Cancel install tonight"), Key: "t"})
	}
	if u.NightSkipped != "" {
		s.Body = append(s.Body, sdk.Styled(ui.StyleWarn, u.NightSkipped))
	}
	if a := u.Available; a != nil && u.State != "installing" && u.State != "installed" {
		var delta *int64
		if a.Delta != nil {
			delta = &a.Delta.Size
		}
		sub := notesHeadline(a.Notes)
		if size := offerSize(a.Size, delta); size != "" {
			sub = strings.TrimPrefix(sub+" · "+size, " · ")
		}
		var actions []ui.Action
		switch {
		case u.onTrial():
			// The shell refuses it: it would write the slot to go back to.
		case u.PausedByUser:
			actions = append(actions, ui.Action{ID: "install", Label: tr.T("Resume"), Primary: true})
		default:
			actions = append(actions, ui.Action{ID: "install", Label: tr.T("Install now"), Primary: true, Confirm: tr.T("Install this system update? It takes effect after a restart; if that fails, the phone goes back to the current system.")})
		}
		if !u.InstallTonight {
			actions = append(actions, ui.Action{ID: ui.UpdateTonight, Label: tr.T("Install tonight"), Key: "t"})
		}
		if strings.TrimSpace(a.Notes) != "" || u.Rollout != nil {
			actions = append(actions, ui.Action{ID: "notes", Label: tr.T("Release notes"), Key: "n"})
		}
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "available", Title: tr.T("Available: %s", a.Version), Subtitle: sub, Actions: actions})
	}
	return s
}

// installProgress is how far the install is: the download being tried
// again, an incremental bundle's operations (and where it resumed), or
// RAUC's percent.
func installProgress(u update) string {
	switch p, r := u.Progress, u.Retry; {
	case r != nil:
		return tr.T("The download stopped; trying again at %s (%d of %d)", r.At, r.Attempt, r.Of)
	case p == nil:
		return ""
	case p.Total > 0 && p.Resumed > 0:
		return tr.T("Operation %d of %d (resumed at %d)", p.Done, p.Total, p.Resumed)
	case p.Total > 0:
		return tr.T("Operation %d of %d", p.Done, p.Total)
	case p.Percent > 0:
		return tr.T("%d%% done", p.Percent)
	}
	return ""
}

// offerSize is what installing the offer downloads: the incremental bundle
// the shell chose for this system where there is one (delta, its size; 0
// when the server did not say), never the full bundle's size alone then,
// else the full bundle.
func offerSize(full int64, delta *int64) string {
	switch {
	case delta != nil && *delta > 0 && full > 0:
		return tr.T("%s incremental (the full system is %s)", bytesLabel(uint64(*delta)), bytesLabel(uint64(full)))
	case delta != nil && *delta > 0:
		return tr.T("%s incremental", bytesLabel(uint64(*delta)))
	case delta != nil:
		return tr.T("Incremental")
	case full > 0:
		return bytesLabel(uint64(full))
	}
	return ""
}

// pollUpdate refreshes System update while it installs, and while the
// system running is on trial (installing waits for it). The install's
// own answer comes when it ends, and calls run side by side: an answer
// to a refresh sent before the latest action, or one saying the install
// has not begun while its call waits (the system answered the refresh
// first), would show the state from before it and stop the refreshing.
func (p *app) pollUpdate() {
	if !p.updatePage || (p.upd.State != "installing" && !p.upd.onTrial()) || p.updPolling {
		return
	}
	p.updPolling = true
	gen := p.updGen
	var u update
	p.a.Go(ui.CapSystemUpdate, ui.UpdateArgs{Action: ui.UpdateStatus}, &u, func(err error) {
		p.updPolling = false
		if err != nil || gen != p.updGen || (p.updActing == ui.UpdateInstall && u.State != "installing") {
			return
		}
		p.upd = u
		p.a.Update(p.updateScreen())
	})
}

func (p *app) updateAction(action string) {
	if action == "install" {
		p.upd.State = "installing"
	}
	p.updGen++
	p.updActing = action
	p.a.Update(p.updateScreen())
	var reply json.RawMessage
	p.a.Go(ui.CapSystemUpdate, ui.UpdateArgs{Action: action}, &reply, func(err error) {
		p.updActing = ""
		if err != nil {
			p.a.Toast(sdk.Reason(err))
		} else if u, ok := updateOf(reply); ok {
			p.upd = u
		} else {
			p.loadUpdate()
		}
		if err == nil && action == ui.UpdateReboot {
			p.updRestarted = true
		}
		p.a.Update(p.updateScreen())
	})
}

// updateOf is a reply of system.update as the state it has, which every
// action's reply is today; one without a state (an action that answers
// something else) is not, and would read as a device that cannot update.
func updateOf(raw json.RawMessage) (update, bool) {
	var u update
	if json.Unmarshal(raw, &u) != nil || u.State == "" {
		return update{}, false
	}
	return u, true
}

// loadUpdate shows the state as the system has it, unless an action was
// sent meanwhile.
func (p *app) loadUpdate() {
	gen := p.updGen
	var u update
	p.a.Go(ui.CapSystemUpdate, ui.UpdateArgs{Action: ui.UpdateStatus}, &u, func(err error) {
		if err == nil && gen == p.updGen {
			p.upd = u
			p.a.Update(p.updateScreen())
		}
	})
}

func (p *app) permsScreen() ui.Screen {
	s := ui.Screen{ID: "perms", Title: tr.T("App permissions"), Actions: []ui.Action{
		{ID: "refresh", Label: tr.T("Refresh"), Key: "r"}, {ID: "probe", Label: tr.T("Sandbox check"), Key: "s"}}}
	for _, e := range p.perms {
		sub := e.App
		if e.Uses > 0 {
			sub += " · " + tr.T("Last used %s · %d times in all", time.UnixMilli(e.LastUsed).In(sdk.Zone()).Format("01-02 15:04"), e.Uses)
		}
		if e.Reset > 0 {
			sub += " · " + tr.T("Not opened for a long time; taken back on %s", time.UnixMilli(e.Reset).In(sdk.Zone()).Format("01-02"))
		}
		if e.StateOff != "" {
			sub += " · " + tr.T("Not in force on its connections: %s", e.StateOff)
		}
		actions := []ui.Action{
			{ID: "granted", Label: tr.T("Allow"), Key: "a"},
			{ID: "denied", Label: tr.T("Deny"), Key: "d"},
			{ID: "ask", Label: tr.T("Ask next time"), Key: "q", Primary: true},
		}
		switch e.Perm {
		case ui.PermNet:
			actions = []ui.Action{
				{ID: "granted", Label: tr.T("Allow"), Key: "a", Primary: true},
				{ID: "wifi", Label: tr.T("Wi-Fi only"), Key: "w"},
				{ID: "denied", Label: tr.T("Deny"), Key: "d"},
			}
		case ui.PermNotify:
			actions = []ui.Action{
				{ID: "granted", Label: tr.T("Allow"), Key: "a", Primary: true},
				{ID: "denied", Label: tr.T("Turn off"), Key: "d"},
			}
		case ui.PermLocation, ui.PermLocationBackground:
			sub, actions = locationPermRow(e, sub, actions)
		}
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: e.App + "/" + e.Perm, Title: e.Name + " · " + e.Label,
			Trailing: tr.T(stateLabel[e.State]), Subtitle: sub, Actions: actions})
	}
	if len(p.perms) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No app has asked for runtime permissions")))
	}
	return s
}

func (p *app) soundScreen() ui.Screen {
	st := p.s.Settings
	s := ui.Screen{ID: "sound", Title: tr.T("Sound and vibration")}
	for _, v := range []struct {
		key, label string
		val        float64
	}{{ui.SettingRingVolume, tr.T("Ringtone and alarms"), st.RingVolume}, {ui.SettingMediaVolume, tr.T("Media"), st.MediaVolume}, {ui.SettingNotifyVolume, tr.T("Notification sounds"), st.NotifyVolume}} {
		s.Body = append(s.Body,
			ui.Node{Kind: ui.KindItem, ID: v.key, Title: v.label, Trailing: pct(v.val), Actions: []ui.Action{
				{ID: "up", Label: tr.T("Louder"), Primary: true, Key: "right"}, {ID: "down", Label: tr.T("Quieter"), Key: "left"}}},
			sdk.Progress("", v.val, ""))
	}
	s.Body = append(s.Body, p.speechVolumeRow(), sdk.Progress("", st.SpeechVolume, ""))
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("← quieter · → louder, in steps of 10%")))
	s.Body = append(s.Body, p.toneRows()...)
	if p.s.Sound.Switch {
		return p.soundSwitchRows(s)
	}
	s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: ui.SettingSilent, Title: tr.T("Silent mode"), Subtitle: tr.T("Calls and notifications only vibrate; alarms still ring"),
		Role: ui.RoleSwitch, Checked: st.Silent, Actions: []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}})
	return s
}

// soundSwitchRows: on a phone with a sound switch the mode is where the
// switch is, shown here with what it does; no choice to make.
func (p *app) soundSwitchRows(s ui.Screen) ui.Screen {
	name, sub := tr.T("Ring"), tr.T("Calls and notifications ring")
	switch p.s.Sound.Mode {
	case ui.SoundVibrate:
		name, sub = tr.T("Vibrate"), tr.T("Calls and notifications only vibrate; alarms still ring")
	case ui.SoundSilent:
		name, sub = tr.T("Silent"), tr.T("Calls and notifications neither ring nor vibrate; alarms still ring")
	}
	s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: ui.SettingSilent, Title: tr.T("Sound mode"), Subtitle: sub, Trailing: name},
		sdk.Styled(ui.StyleDim, tr.T("Set by the sound switch on the side of the phone")))
	return s
}

// soundChanged takes the sound mode the system says the switch moved to
// (an EventSettings of key "sound").
func (p *app) soundChanged(value string) {
	var ev struct{ Key, Value string }
	if json.Unmarshal([]byte(value), &ev) != nil || ev.Key != "sound" {
		return
	}
	p.s.Sound.Mode = ev.Value
	p.a.Update(p.soundScreen())
}

func (p *app) themeName() string {
	if i := p.s.ThemeIndex; i < len(p.s.Themes) {
		return p.s.Themes[i]
	}
	return ""
}

func (p *app) wallpaperScreen() ui.Screen {
	st := p.s.Settings
	s := ui.Screen{ID: "wallpaper", Title: tr.T("Wallpaper")}
	for _, w := range []struct {
		id, title, sub, path string
	}{{"wp:1", tr.T("Idle screen"), tr.T("The idle screen while unlocked"), st.WallpaperIdle}, {"wp:2", tr.T("Lock screen"), tr.T("While the keypad is locked; without one, the idle wallpaper"), st.WallpaperLock}} {
		n := ui.Node{Kind: ui.KindItem, ID: w.id, Title: w.title, Subtitle: w.sub, Trailing: setLabel(w.path)}
		if w.path != "" {
			n.Actions = []ui.Action{{ID: "clear", Label: tr.T("Use default"), Primary: true}}
		}
		s.Body = append(s.Body, n)
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("While viewing a photo in “Pictures”, press Options and choose “Set as wallpaper”")))
	return s
}

func (p *app) lockScreen() ui.Screen {
	lock, off := p.s.Settings.AutoLock, screenOff(p.s.Settings.ScreenOff)
	screen := ui.Node{Kind: ui.KindItem, ID: ui.SettingScreenOff, Title: tr.T("Screen off"), Trailing: lockLabel(off),
		Actions: sdk.Choices("screen:", off, p.s.ScreenOffChoices, screenOffLabel)}
	if off >= longScreenOff {
		screen.Subtitle = tr.T("Uses more battery: the screen draws the most")
	}
	return ui.Screen{ID: "lock", Title: tr.T("Keypad lock"), Body: []ui.Node{
		{Kind: ui.KindItem, ID: ui.SettingAutoLock, Title: tr.T("Auto lock"), Trailing: lockLabel(lock), Actions: sdk.Choices("lock:", lock, p.s.Choices, lockLabel)},
		sdk.Styled(ui.StyleDim, tr.T("The keypad locks when the idle screen has had no key press for this long; to lock it any time, press the left soft key and then * on the idle screen")),
		screen,
		sdk.Styled(ui.StyleDim, tr.T("With no key pressed for this long the screen goes off; any key lights it again. New messages do not light it: the notification light blinks slowly instead")),
	}}
}

// screenOffLabel is a screen timeout in its row's menu.
func screenOffLabel(s int) string {
	if s >= longScreenOff {
		return tr.T("%s, uses more battery", lockLabel(s))
	}
	return lockLabel(s)
}

// screenOff is the screen timeout in force (0 is the shell's default).
func screenOff(s int) int {
	if s <= 0 {
		return 30
	}
	return s
}

func (p *app) aboutScreen() ui.Screen {
	a := p.s.About
	row := func(label, key string) ui.Node {
		return ui.Node{Kind: ui.KindItem, ID: key, Title: label, Trailing: fmt.Sprint(a[key])}
	}
	// The crash list is the page's action (OK), not a row's: a row that
	// takes the focus is scrolled to as the page opens, which hides the
	// page's top on a small screen.
	s := ui.Screen{ID: "about", Title: tr.T("About phone"), Center: "crashes", Actions: []ui.Action{
		{ID: "crashes", Label: tr.T("Crashes")}, {ID: licensesPage, Label: tr.T("Open-source licences"), Key: "l"},
	}, Body: []ui.Node{
		sdk.Styled(ui.StyleBig, fmt.Sprint(a["system"])),
		row(tr.T("Version"), "version"), row(tr.T("UI protocol"), "proto"), row(tr.T("Screen"), "screen"), row(tr.T("Keypad"), "keypad"),
		row(tr.T("Kernel"), "kernel"), row(tr.T("Installed apps"), "apps"), row(tr.T("Uptime"), "uptime"),
		{Kind: ui.KindItem, ID: "crashes", Title: tr.T("App crashes"), Trailing: tr.T("%d records", len(p.s.Crashes))},
	}}
	if _, ok := a["product"]; ok {
		s.Body = append(s.Body[:2], append([]ui.Node{row(tr.T("Product"), "product")}, s.Body[2:]...)...)
	}
	if p.s.IMEI != "" {
		s.Body = append(s.Body[:len(s.Body)-1], ui.Node{Kind: ui.KindItem, ID: "imei", Title: "IMEI", Trailing: p.s.IMEI}, s.Body[len(s.Body)-1])
	}
	if r := p.s.LastRestart; r != nil {
		reason, open := restartReason(r.Reason, r.Cause)
		s.Body = append(s.Body[:len(s.Body)-1], ui.Node{Kind: ui.KindItem, ID: "last_restart", Title: tr.T("Last restart"),
			Trailing: reason, Subtitle: cmp.Or(r.Summary, open)}, s.Body[len(s.Body)-1])
	}
	return s
}

// restartReason is how the boot before ended (hal/lastboot's reasons) and
// what the reason leaves open, or the cause the PMIC proved.
func restartReason(reason, cause string) (string, string) {
	switch reason {
	case "normal":
		return tr.T("Normal"), ""
	case "panic":
		return tr.T("Kernel panic"), ""
	case "watchdog":
		return tr.T("Watchdog"), ""
	case "reset":
		return tr.T("Reset (not shut down)"), cmp.Or(restartCause(cause), tr.T("Cause unknown"))
	case "power-loss":
		return tr.T("Power loss"), cmp.Or(restartCause(cause), tr.T("Or a reset that did not keep the memory"))
	}
	return reason, ""
}

// restartCause tells hal/lastboot's causes, "" for none.
func restartCause(cause string) string {
	switch cause {
	case "power-key":
		return tr.T("The power key was held")
	case "ps-hold":
		return tr.T("The processor reset the phone: its watchdog, the firmware or a forced restart")
	case "pmic-watchdog":
		return tr.T("The power chip's watchdog")
	case "under-voltage":
		return tr.T("The battery ran out or was disconnected")
	case "smpl":
		return tr.T("A brief power loss; the phone turned itself back on")
	}
	return ""
}

func (p *app) appsScreen() ui.Screen {
	s := ui.Screen{ID: "appsettings", Title: tr.T("App settings")}
	for _, x := range p.apps {
		n := ui.Node{Kind: ui.KindItem, ID: "a:" + x.App, Icon: x.Icon, Title: x.Name, Actions: []ui.Action{sdk.Open(tr.T("Open"))}}
		if len(x.Settings) > 0 {
			n.Subtitle = tr.T("%d settings", len(x.Settings))
		}
		s.Body = append(s.Body, n)
	}
	if len(s.Body) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No app declares settings")))
	}
	return s
}

func (p *app) appScreen(id string) ui.Screen {
	for _, x := range p.apps {
		if x.App != id {
			continue
		}
		s := ui.Screen{ID: "aps:" + id, Title: x.Name}
		for _, st := range x.Settings {
			n := ui.Node{Kind: ui.KindItem, ID: "k:" + st.Key, Title: st.Title}
			switch st.Type {
			case "toggle":
				on, _ := st.Value.(bool)
				n.Role, n.Checked = ui.RoleSwitch, on
				n.Actions = []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}
			case "number":
				n.Trailing = fmt.Sprint(st.Value)
				n.Actions = []ui.Action{{ID: "inc", Label: tr.T("Increase"), Primary: true, Key: "+"}, {ID: "dec", Label: tr.T("Decrease"), Key: "-"}}
			case "text":
				n.Trailing = fmt.Sprint(st.Value)
				n.Actions = []ui.Action{{ID: "edit", Label: tr.T("Edit"), Primary: true}}
			default:
				n = stepChoices(n, fmt.Sprint(st.Value), st.Choices, choiceLabel(st))
			}
			s.Body = append(s.Body, n)
		}
		if x.Privacy != nil {
			s.Body = append(s.Body, sdk.PrivacyNodes(x.Privacy.Permissions, x.Privacy.Label, tr.T("Declared by the app's developer"))...)
		}
		return s
	}
	return ui.Screen{ID: "aps:" + id, Title: tr.T("App settings"), Body: []ui.Node{sdk.Styled(ui.StyleDim, tr.T("This app has been uninstalled"))}}
}

func (p *app) setAppSetting(id, key string, v any) {
	p.a.Go(ui.CapSettingsAppSet, ui.AppSettingArgs{App: id, Key: key, Value: v}, nil, func(err error) {
		if err != nil {
			p.a.Toast(sdk.Reason(err))
		}
		p.a.Go(ui.CapSettingsApps, nil, &p.apps, func(error) { p.a.Update(p.appScreen(id)) })
	})
}

func (p *app) setting(id, key string) (ui.AppSetting, bool) {
	for _, x := range p.apps {
		for _, st := range x.Settings {
			if x.App == id && st.Key == key {
				return st, true
			}
		}
	}
	return ui.AppSetting{}, false
}

// changeAppSetting flips a toggle, moves a choice on, steps a number or
// opens a text for editing, through the system.
func (p *app) changeAppSetting(id, key, action string) {
	st, ok := p.setting(id, key)
	if !ok {
		return
	}
	switch st.Type {
	case "number":
		v, _ := st.Value.(float64)
		step := st.Step
		if step == 0 {
			step = 1
		}
		if action == "dec" {
			step = -step
		}
		p.setAppSetting(id, key, max(st.Min, min(st.Max, v+step)))
		return
	case "text":
		p.a.Push(ui.Screen{ID: "apt:" + id + ":" + key, Title: st.Title, Body: []ui.Node{
			{Kind: ui.KindInput, ID: "v", Value: fmt.Sprint(st.Value), Placeholder: st.Title, Submit: "save"},
		}})
		return
	}
	p.changeChoice(id, key, action)
}

// choiceLabel names a choice of an app's setting in the user's language.
func choiceLabel(st ui.AppSetting) func(string) string {
	return func(ch string) string {
		if i := slices.Index(st.Choices, ch); i >= 0 && i < len(st.Labels) {
			return st.Labels[i]
		}
		return ch
	}
}

// changeChoice flips a toggle or takes a choice: from the row's menu or
// its page ("apc:<app>:<key>", for more choices than the menu lists), or
// the one before or after.
func (p *app) changeChoice(id, key, action string) {
	st, ok := p.setting(id, key)
	switch {
	case !ok:
	case st.Type == "toggle":
		on, _ := st.Value.(bool)
		p.setAppSetting(id, key, !on)
	case action == ui.ActionOpen:
		p.push(sdk.ChoicePage("apc:"+id+":"+key, st.Title, choicePrefix, fmt.Sprint(st.Value), st.Choices, choiceLabel(st)))
	default:
		if v, ok := chosen(action, fmt.Sprint(st.Value), st.Choices); ok {
			p.setAppSetting(id, key, v)
		}
	}
}

func (p *app) crashScreen() ui.Screen {
	s := ui.Screen{ID: "crashes", Title: tr.T("App crashes")}
	for i := len(p.s.Crashes) - 1; i >= 0; i-- {
		r := p.s.Crashes[i]
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: fmt.Sprint("c", i), Title: r.Name,
			Subtitle: r.Reason, Trailing: r.Time.In(sdk.Zone()).Format("01-02 15:04"),
			Actions: []ui.Action{{ID: ui.SettingCrashSend, Label: tr.T("Send to the developer"), Key: "s"}}})
	}
	if len(s.Body) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No records")))
	}
	return s
}

func (p *app) load(show func(ui.Screen), next func() ui.Screen) {
	p.a.Go(ui.CapPermList, nil, &p.perms, func(err error) {
		if err != nil {
			p.a.Toast(sdk.Reason(err))
		}
		p.a.Go(ui.CapSettingsGet, nil, &p.s, func(err error) {
			if err != nil {
				p.a.Toast(sdk.Reason(err))
			}
			// The shell answers radio.state itself, so the airplane and mobile
			// data rows are right from the first paint: a row added later
			// moves the ones under it while the user is picking. The radio
			// daemons may be slow to answer; the rest does not wait.
			p.a.Go(ui.CapRadioState, nil, &p.radio, func(error) {
				show(next())
				p.loadRadios(func() { p.loadVPN(func() { p.loadAccounts(p.refresh) }) })
			})
		})
	})
}

// startShown puts up the start's first page (the root, the pages open
// before a restart, or the page the start asked for), then what waited for it.
func (p *app) startShown(root ui.Screen, arg string, restored bool, saved savedPages) {
	if arg != "" {
		p.show(arg)
	} else {
		p.a.Reset(root)
		if restored {
			p.restorePages(saved)
		}
	}
	p.started = true
	for _, f := range p.afterStart {
		f()
	}
	p.afterStart = nil
}

// whenStarted runs f once the start's first page is up. A notification
// that opened the app arrives during its start: the start's reset, answered
// after the notification's pages, would take them away.
func (p *app) whenStarted(f func()) {
	if p.started {
		f()
		return
	}
	p.afterStart = append(p.afterStart, f)
}

// openNotif shows the page of a notification of Settings' that was opened.
func (p *app) openNotif(id string) {
	if id == ui.NotifUnusedPerms {
		p.load(p.bringUp, p.permsScreen)
	}
	if id == ui.NotifBgLocation || id == ui.NotifSOSLocation || strings.HasPrefix(id, ui.NotifBgLocationUse+":") {
		p.openLocation()
	}
	if id == ui.NotifDataUsage {
		p.load(p.bringUp, p.trafficScreen)
	}
	if app, ok := strings.CutPrefix(id, ui.NotifAppDataLimit+":"); ok {
		p.load(func(s ui.Screen) {
			if p.a.Top() == s.ID {
				p.a.Update(p.trafficScreen())
			} else {
				p.bringUp(p.trafficScreen())
			}
			p.bringUp(s)
		}, func() ui.Screen { return p.appDataScreen(app) })
	}
	if id == ui.NotifHotspotLimit {
		p.openHotspot()
	}
	if id == ui.NotifDataRoaming {
		p.load(p.bringUp, p.mobilePage)
	}
	if id == ui.NotifSystemUpdate {
		p.openUpdate()
	}
	if id == ui.NotifReports {
		p.load(p.bringUp, p.reportsScreen)
	}
	if id == ui.NotifStorage || id == ui.NotifDataCheck || id == ui.NotifIdentity {
		p.load(p.bringUp, p.storageScreen)
	}
	if id == ui.NotifBatterySaver {
		p.load(p.bringUp, p.batteryScreen)
	}
	if strings.HasPrefix(id, ui.NotifPurchaseAsk+":") {
		p.load(p.bringUp, p.minorAsksScreen)
	}
}

func (p *app) refresh() {
	for _, s := range append(p.openGroups(), p.root(), p.permsScreen(), p.trafficScreen(), p.batteryScreen(), p.standbyScreen(), p.soundScreen(), p.themeScreen(), p.effectsScreen(), p.stylesScreen(), p.wallpaperScreen(),
		p.lockScreen(), p.aboutScreen(), p.storageScreen(), p.crashScreen(), p.wifiScreen(), p.btScreen(), p.btPairScreen(), p.updateScreen(), p.resetScreen(), p.devOptionsScreen(),
		p.todayScreen(), p.useScreen(), p.dataCryptScreen(), p.safetyScreen()) {
		p.a.Update(s)
	}
	p.refreshHelp()
	p.refreshLocale()
	p.refreshWellbeing()
	p.refreshData()
	p.refreshReports()
	p.refreshBackup()
}

// screenByID builds a page of the app's own (not the locale pages) by its
// ID, for one restored after a restart.
func (p *app) screenByID(id string) (ui.Screen, bool) {
	switch id {
	case "perms":
		return p.permsScreen(), true
	case "traffic":
		return p.trafficScreen(), true
	case "dataplan":
		return p.planScreen(), true
	case "battery":
		return p.batteryScreen(), true
	case "standbypage":
		return p.standbyScreen(), true
	case "sound":
		return p.soundScreen(), true
	case ui.SettingTheme, effectsPage, stylesPage:
		return p.appearanceScreen(id), true
	case "wallpaper":
		return p.wallpaperScreen(), true
	case "lock":
		return p.lockScreen(), true
	case "about":
		return p.aboutScreen(), true
	case "storage":
		return p.storageScreen(), true
	case "storeuse":
		return p.useScreen(), true
	case "battoday":
		return p.todayScreen(), true
	case "crashes":
		return p.crashScreen(), true
	case "alerts":
		return p.alertsScreen(), true
	case "defaults":
		return p.defaultsScreen(), true
	case "blocking":
		return p.blockingScreen(), true
	case "location":
		return p.locationScreen(), true
	case "hotspot":
		return p.restoreHotspot(), true
	case "hotspotdevices":
		return p.hotspotDevicesScreen(), true
	case "switch":
		return p.restoreSwitch(), true
	case backupPage:
		return p.restoreBackup(), true
	case backupNewPage:
		return backupNewScreen(), true
	case "reset":
		return p.resetScreen(), true
	case "datacrypt":
		return p.dataCryptScreen(), true
	case "devoptions":
		return p.devOptionsScreen(), true
	case safetyPage:
		return p.safetyScreen(), true
	}
	if name, ok := strings.CutPrefix(id, backupOpenPage); ok {
		return backupOpenScreen(name), true
	}
	if s, ok := p.restoreHelp(id); ok {
		return s, true
	}
	if s, ok := p.vpnScreenByID(id); ok {
		return s, true
	}
	if s, ok := p.apnScreenByID(id); ok {
		return s, true
	}
	if s, ok := p.accountsScreenByID(id); ok {
		return s, true
	}
	if s, ok := p.wellbeingScreenByID(id); ok {
		return s, true
	}
	if s, ok := p.dataScreenByID(id); ok {
		return s, true
	}
	if s, ok := p.reportsScreenByID(id); ok {
		return s, true
	}
	if s, ok := p.licensesScreenByID(id); ok {
		return s, true
	}
	if key, ok := strings.CutPrefix(id, "locuse:"); ok {
		return p.locUsesScreen(key), true
	}
	return p.groupScreen(id)
}

// set sends one change at a time, as it is pressed: calls run side by
// side, so the system could take two quick presses in the wrong order,
// and the answer to the older one would undo the newer one kept at once.
// Only the last answer is shown; what the press kept shows at once.
func (p *app) set(key string, v float64) {
	p.sets = append(p.sets, ui.SettingArgs{Key: key, Value: v})
	p.refresh()
	if len(p.sets) == 1 {
		p.sendSet()
	}
}

func (p *app) sendSet() {
	var st settings
	p.a.Go(ui.CapSettingsSet, p.sets[0], &st, func(err error) {
		// A lost connection answers every call still waiting, including
		// ones whose press is no longer in p.sets.
		if len(p.sets) == 0 {
			return
		}
		if err != nil && !ui.Cancelled(err) {
			p.notKept(err, sdk.Reason(err))
		}
		if p.sets = p.sets[1:]; len(p.sets) > 0 {
			p.sendSet()
			return
		}
		if err != nil {
			// What the press kept is not so: the system's state again.
			p.a.Go(ui.CapSettingsGet, nil, &st, func(err error) {
				if err == nil && len(p.sets) == 0 {
					p.s = st
				}
				p.refresh()
			})
			return
		}
		p.s = st
		p.refresh()
	})
}

func clamp(v float64) float64 { return max(0, min(1, float64(int(v*10+0.5))/10)) }

func main() {
	a, err := sdk.New()
	if err != nil {
		log.Fatal(err)
	}
	p := &app{a: a}
	a.OnStart = func(arg string) {
		var saved savedPages
		restored := a.Restore(&saved)
		p.load(func(s ui.Screen) { p.startShown(s, arg, restored, saved) }, p.root)
	}
	a.OnEvent = func(name, value string) {
		// At once, so the keys the system holds behind the link land on
		// its page. No reload: coming to the front reloads already, and a
		// reload's answer arriving after a change the user just made would
		// show the value from before it.
		if name == ui.EventOpen {
			p.show(value)
		}
		if name == ui.EventFocus {
			p.btFocus(value == ui.FocusLost)
		}
		if name == ui.EventSettings {
			p.soundChanged(value)
		}
	}
	a.OnSave = func() any { return savedPages{Pages: p.pages} }
	a.OnNotif = func(id, _ string) {
		p.whenStarted(func() { p.openNotif(id) })
	}
	a.OnLifecycle = p.lifecycle
	a.OnPopped = p.onPopped
	a.OnView = p.appearanceViewed
	go func() {
		for range time.Tick(2 * time.Second) {
			a.Post(func() {
				if p.radioPage != "" {
					p.loadRadios(p.refresh)
				}
			})
		}
	}()
	go func() {
		for range time.Tick(time.Second) {
			a.Post(p.pollUpdate)
		}
	}()
	a.OnAction = p.action
	if err := a.Run(); err != nil {
		log.Print(err)
	}
}

func (p *app) onPopped(id string) {
	p.popped(id)
	if id == "wifi" || id == "bt" {
		p.radioPage, p.radioHeld = "", ""
	}
	if id == "update" {
		p.updatePage = false
	}
	p.btPopped(id)
	backupPopped(id)
	appearancePopped(id)
}

// action handles a press on one of the app's pages.
func (p *app) action(e sdk.ActionEvent) {
	a := p.a
	if p.radioAction(e) || p.localeAction(e) || p.batteryAction(e) || p.securityAction(e) || p.nfcAction(e) || p.usbAction(e) || p.alertsAction(e) || p.locationAction(e) || p.hotspotAction(e) || p.switchAction(e) || p.backupAction(e) || p.vpnAction(e) || p.apnAction(e) || p.accountsAction(e) ||
		p.defaultsAction(e) || p.blockingAction(e) || p.wellbeingAction(e) || p.dataAction(e) || p.resetAction(e) || p.dataCryptAction(e) || p.refreshAction(e) || p.a11yAction(e) || p.devOptionsAction(e) || p.reportsAction(e) ||
		p.helpAction(e) || p.storageAction(e) || p.appearanceAction(e) || p.licensesAction(e) || p.toneAction(e) || p.safetyAction(e) {
		return
	}
	st := p.s.Settings
	switch {
	case onMenu(e.Screen) && strings.HasPrefix(e.Node, groupPrefix) && e.Action == ui.ActionOpen:
		if s, ok := p.groupScreen(e.Node); ok {
			p.push(s)
		}
	case e.Action == "probe" || (onMenu(e.Screen) && e.Node == "probe"):
		a.Push(probe(a))
	case e.Node == ui.SettingSilent && p.s.Sound.Switch:
		// The switch sets it: nothing to choose.
	case (onMenu(e.Screen) || e.Screen == "sound") && (e.Node == ui.SettingSilent || e.Node == ui.SettingIMEFuzzy ||
		e.Node == ui.SettingNetSpeed || e.Node == ui.SettingBatteryPercent ||
		e.Node == ui.SettingAutoBrightness || e.Node == ui.SettingLiftToWake && p.s.Accel != nil):
		s := &p.s.Settings
		flag := map[string]*bool{ui.SettingSilent: &s.Silent, ui.SettingIMEFuzzy: &s.IMEFuzzy,
			ui.SettingNetSpeed: &s.NetSpeed, ui.SettingBatteryPercent: &s.HidePercent, ui.SettingAutoBrightness: &s.AutoBright,
			ui.SettingLiftToWake: &s.LiftToWake}[e.Node]
		// Kept at once, as the volumes are: a second press before the
		// system's answer switches back.
		*flag = !*flag
		on := *flag
		if e.Node == ui.SettingBatteryPercent {
			// The setting is the percentage shown; the field hides it.
			on = !on
		}
		p.set(e.Node, map[bool]float64{true: 1, false: 0}[on])
	case onMenu(e.Screen) && e.Node == ui.SettingSoftKeypadT9 && p.s.SoftKeypadT9 != nil:
		on := !*p.s.SoftKeypadT9
		p.s.SoftKeypadT9 = &on
		p.set(e.Node, map[bool]float64{true: 1, false: 0}[on])
	case onMenu(e.Screen) && e.Node == ui.SettingLidAnswer && p.s.LidAnswer != nil:
		on := !*p.s.LidAnswer
		p.s.LidAnswer = &on
		p.set(e.Node, map[bool]float64{true: 1, false: 0}[on])
	case onMenu(e.Screen) && e.Node == ui.SettingLidHangup && p.s.LidHangup != nil:
		on := !*p.s.LidHangup
		p.s.LidHangup = &on
		p.set(e.Node, map[bool]float64{true: 1, false: 0}[on])
	case onMenu(e.Screen) && e.Node == "unlock":
		// The system asks for confirmation itself.
		p.set(ui.SettingDeviceUnlocked, map[bool]float64{true: 0, false: 1}[p.s.Unlocked])
	case onMenu(e.Screen) && e.Node == "simlock" && p.s.Sim != nil:
		if e.Action == "change" {
			p.set(ui.SettingSimPinChange, 0)
		} else {
			p.set(ui.SettingSimPinLock, map[bool]float64{true: 0, false: 1}[p.s.Sim.PinLock])
		}
	case onMenu(e.Screen) && e.Node == "devmode":
		p.set(ui.SettingDeveloperMode, map[bool]float64{true: 0, false: 1}[p.s.Settings.DeveloperMode])
	case (onMenu(e.Screen) || e.Screen == effectsPage) && e.Node == ui.SettingMotion:
		m, ok := chosen(e.Action, p.s.Settings.Motion, ui.MotionLevels)
		if !ok {
			break
		}
		// Kept at once, as the volumes are.
		p.s.Settings.Motion = m
		p.set(ui.SettingMotion, float64(slices.Index(ui.MotionLevels, m)))
		if c := choiceCost(ui.SettingMotion, m); c > 0 {
			a.Toast(costLine(ui.SettingMotion, c))
		}
	case onMenu(e.Screen) && e.Node == ui.SettingBrightness && (e.Action == "up" || e.Action == "down"):
		step := 10
		if e.Action == "down" {
			step = -10
		}
		// Kept at once, as the volumes are.
		v := min(100, max(ui.MinBrightness, p.brightness()+step))
		p.s.Settings.Brightness, p.s.Backlight.Brightness = v, v
		p.set(ui.SettingBrightness, float64(v))
	case onMenu(e.Screen):
		switch e.Node {
		case "perms":
			// Grants change while Settings sits in the background: show
			// the current ones.
			a.Go(ui.CapPermList, nil, &p.perms, func(err error) {
				if err != nil {
					a.Toast(sdk.Reason(err))
				}
				p.bringUp(p.permsScreen())
			})
		case "apps":
			a.Go(ui.CapSettingsApps, nil, &p.apps, func(error) { a.Push(p.appsScreen()) })
		case "sound":
			p.push(p.soundScreen())
		case ui.SettingTheme:
			p.push(p.themeScreen())
		case "wallpaper":
			p.push(p.wallpaperScreen())
		case "lock":
			p.push(p.lockScreen())
		case "about":
			p.push(p.aboutScreen())
		case "storage":
			p.load(p.bringUp, p.storageScreen)
		case "crashes":
			p.push(p.crashScreen())
		case "update":
			p.openUpdate()
		}
	case e.Screen == "update" && (e.Action == "check" || e.Action == "install" || e.Action == ui.UpdatePause || e.Action == "reboot" ||
		e.Action == ui.UpdateTonight || e.Action == ui.UpdateCancelTonight):
		p.updateAction(e.Action)
	case e.Screen == "update" && e.Action == "notes":
		a.Push(p.notesScreen())
	case e.Screen == "update" && e.Node == "rollout":
		a.Push(p.rolloutScreen())
	case e.Screen == "update" && e.Action == ui.SettingAutoSystemUpdate:
		p.s.Settings.AutoSystemUpdate = !p.s.Settings.AutoSystemUpdate
		p.set(ui.SettingAutoSystemUpdate, map[bool]float64{true: 1, false: 0}[p.s.Settings.AutoSystemUpdate])
	case e.Screen == "about" && e.Action == "crashes":
		p.push(p.crashScreen())
	case e.Screen == "appsettings" && strings.HasPrefix(e.Node, "a:"):
		a.Push(p.appScreen(strings.TrimPrefix(e.Node, "a:")))
	case strings.HasPrefix(e.Screen, "aps:") && strings.HasPrefix(e.Node, "k:"):
		p.changeAppSetting(strings.TrimPrefix(e.Screen, "aps:"), strings.TrimPrefix(e.Node, "k:"), e.Action)
	case strings.HasPrefix(e.Screen, "apt:") && e.Action == "save":
		id, key, _ := strings.Cut(strings.TrimPrefix(e.Screen, "apt:"), ":")
		a.Pop()
		p.setAppSetting(id, key, e.Fields["v"])
	case strings.HasPrefix(e.Screen, "apc:"):
		id, key, _ := strings.Cut(strings.TrimPrefix(e.Screen, "apc:"), ":")
		a.Pop()
		p.changeChoice(id, key, e.Action)
	case e.Screen == "crashes" && e.Action == ui.SettingCrashSend:
		// The system asks before anything leaves the device.
		var i int
		if _, err := fmt.Sscanf(e.Node, "c%d", &i); err == nil {
			p.set(ui.SettingCrashSend, float64(i))
		}
	case e.Action == "refresh":
		p.load(func(ui.Screen) { p.refresh() }, p.root)
	case e.Screen == "sound" && e.Node == ui.SettingSpeechVolume:
		p.stepSpeechVolume(e.Action == "up")
	case e.Screen == "sound":
		cur := map[string]float64{ui.SettingRingVolume: st.RingVolume, ui.SettingMediaVolume: st.MediaVolume, ui.SettingNotifyVolume: st.NotifyVolume}[e.Node]
		step := 0.1
		if e.Action == "down" {
			step = -0.1
		}
		// Kept at once: the next press, before the system's answer, steps
		// on from this one.
		v := clamp(cur + step)
		switch e.Node {
		case ui.SettingRingVolume:
			p.s.Settings.RingVolume = v
		case ui.SettingMediaVolume:
			p.s.Settings.MediaVolume = v
		case ui.SettingNotifyVolume:
			p.s.Settings.NotifyVolume = v
		}
		p.set(e.Node, v)
	case e.Screen == "wallpaper" && e.Action == "clear":
		var i int
		fmt.Sscanf(e.Node, "wp:%d", &i)
		switch i {
		case 1:
			p.s.Settings.WallpaperIdle = ""
		case 2:
			p.s.Settings.WallpaperLock = ""
		}
		p.set(ui.SettingWallpaperClear, float64(i))
	case e.Screen == "lock" && e.Node == ui.SettingScreenOff && strings.HasPrefix(e.Action, "screen:"):
		var v int
		fmt.Sscanf(e.Action, "screen:%d", &v)
		p.s.Settings.ScreenOff = v
		p.set(ui.SettingScreenOff, float64(v))
	case e.Screen == "lock" && e.Node == ui.SettingAutoLock && strings.HasPrefix(e.Action, "lock:"):
		var v int
		fmt.Sscanf(e.Action, "lock:%d", &v)
		p.s.Settings.AutoLock = v
		p.set(ui.SettingAutoLock, float64(v))
	case e.Screen == "perms":
		for _, pe := range p.perms {
			if pe.App+"/"+pe.Perm == e.Node {
				a.Go(ui.CapPermSet, ui.PermSetArgs{App: pe.App, Perm: pe.Perm, State: e.Action}, nil, func(err error) {
					if err != nil {
						a.Toast(sdk.Reason(err))
					}
					p.load(func(ui.Screen) { p.refresh() }, p.root)
				})
			}
		}
	}
}
