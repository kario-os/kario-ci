package main

import (
	"fmt"
	"strings"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// The top of Settings lists groups in the order phones put them, in the
// blocks Xiaomi's has (the device and account; connections; the screen and
// sound; security, battery and apps; the rest), an untitled section
// between two; a group of several rows is a page of its own ("g." IDs), a
// group of one is that row. A row's ID and its handling are the same on
// whichever page shows it.

type group struct {
	id, title string
	rows      []string
}

const groupPrefix = "g."

// flipGroup is a flip's page (its lid's rows), not listed on a phone
// without a lid; the Shell's command palette leaves its commands out
// there too (shell/lid.go).
const flipGroup = groupPrefix + "flip"

func blocks() [][]group {
	return [][]group{{
		{groupPrefix + "device", tr.T("My device"), []string{"about", "storage", "update", "switch", "backup", helpPage}},
		{"", "", []string{"accounts"}},
	}, {
		{groupPrefix + "mobile", tr.T("Mobile network"), []string{"airplane", "mobiledata", "roaming", "nationalroaming", "apn", "simlock", "traffic", "volte", "callwaiting"}},
		{"", "", []string{"wifi"}},
		{"", "", []string{"bt"}},
		{"", "", []string{"hotspot"}},
		{"", "", []string{"vpn"}},
		{groupPrefix + "connect", tr.T("More connections"), []string{"nfc", "usb"}},
	}, {
		{"", "", []string{"lock"}},
		{groupPrefix + "display", tr.T("Display and brightness"), []string{ui.SettingBrightness, ui.SettingAutoBrightness, ui.SettingRefreshRate, ui.SettingMotion, ui.SettingTheme, ui.SettingLargeText, ui.SettingLiftToWake}},
		{"", "", []string{"sound"}},
		{flipGroup, tr.T("Flip"), []string{ui.SettingLidAnswer, ui.SettingLidHangup}},
		{groupPrefix + "status", tr.T("Notifications and status bar"), []string{ui.SettingNetSpeed, ui.SettingBatteryPercent, "alerts"}},
		{"", "", []string{"wallpaper"}},
	}, {
		{"", "", []string{"security"}},
		{groupPrefix + "privacy", tr.T("Privacy and security"), []string{"perms", "location", "blocking", "datacrypt", "probe"}},
		{"", "", []string{safetyPage}},
		{"", "", []string{"battery"}},
		{groupPrefix + "apps", tr.T("Apps"), []string{"apps", "defaults"}},
	}, {
		{groupPrefix + "wellbeing", tr.T("Digital wellbeing"), []string{"screentime", "minor"}},
		{a11yGroup, tr.T("Accessibility"), a11yRows()},
		{groupPrefix + "more", tr.T("More settings"), []string{ui.SettingLanguage, ui.SettingRegion, "datetime", ui.SettingIMEFuzzy, ui.SettingSoftKeypadT9, "devmode", "devoptions", "unlock", "reset"}},
		{"", "", []string{"crashes"}},
	}}
}

func groups() []group {
	var out []group
	for _, b := range blocks() {
		out = append(out, b...)
	}
	return out
}

func (p *app) brightness() int {
	if b := p.s.Settings.Brightness; b > 0 {
		return b
	}
	return p.s.Backlight.Brightness
}

// onMenu: the page lists rows of the top (the root or a group's page).
func onMenu(screen string) bool {
	return screen == "root" || strings.HasPrefix(screen, groupPrefix)
}

func (p *app) root() ui.Screen {
	s := ui.Screen{ID: "root", Title: tr.T("Settings"), Actions: []ui.Action{{ID: "probe", Label: tr.T("Sandbox check"), Key: "s"}}}
	for i, b := range blocks() {
		if i > 0 {
			s.Body = append(s.Body, ui.Node{Kind: ui.KindSection})
		}
		for _, g := range b {
			s.Body = append(s.Body, p.groupItem(g)...)
		}
	}
	return s
}

// groupItem is a group's line on the top: the row of a group of one, the
// page's line with what it sets.
func (p *app) groupItem(g group) []ui.Node {
	if g.id == "" {
		if n, ok := p.row(g.rows[0]); ok {
			return []ui.Node{n}
		}
		return nil
	}
	if g.id == flipGroup && p.s.LidAnswer == nil {
		return nil
	}
	// The summary names what the page sets, not what it only shows.
	var titles []string
	for _, id := range g.rows {
		if n, ok := p.row(id); ok && len(n.Actions) > 0 {
			titles = append(titles, n.Title)
		}
	}
	sub := strings.Join(titles, " · ")
	switch g.id {
	case groupPrefix + "device":
		sub = fmt.Sprint(p.s.About["system"], " ", p.s.About["version"])
	case groupPrefix + "display":
		sub = p.themeName() + " · " + tr.T("Brightness %s", pct(float64(p.brightness())/100))
	case a11yGroup:
		sub = p.a11ySummary()
	}
	return []ui.Node{{Kind: ui.KindItem, ID: g.id, Title: g.title, Subtitle: sub, Actions: []ui.Action{sdk.Open(tr.T("Open"))}}}
}

func (p *app) groupScreen(id string) (ui.Screen, bool) {
	for _, g := range groups() {
		if g.id != id || id == "" {
			continue
		}
		s := ui.Screen{ID: g.id, Title: g.title}
		if id == a11yGroup {
			return p.a11yPage(s), true
		}
		for _, r := range g.rows {
			if h := groupHeading(r); h != "" {
				s.Body = append(s.Body, sdk.Section(h))
			}
			if n, ok := p.row(r); ok {
				s.Body = append(s.Body, n)
			}
			if note := groupNote(r); note != "" {
				s.Body = append(s.Body, sdk.Styled(ui.StyleDim, note))
			}
		}
		return s, true
	}
	return ui.Screen{}, false
}

// groupHeading is the section a group's page starts with that row.
func groupHeading(row string) string {
	switch row {
	case ui.SettingNetSpeed:
		return tr.T("Status bar")
	case "alerts":
		return tr.T("Notifications")
	}
	return ""
}

// groupNote is what a group's page says after that row.
func groupNote(row string) string {
	if row == ui.SettingBatteryPercent {
		return tr.T("When the bar is full, the speed gives way first, then VoLTE, the keypad lock's padlock, the percentage, the hotspot, VPN and the sound mode; the clock, the location pin, the input method, the signal and the battery always stay")
	}
	return ""
}

// openGroups are the group pages open now: refreshing the others would
// only cost time (an app slow to refresh is late to hand over its state).
func (p *app) openGroups() []ui.Screen {
	var out []ui.Screen
	for _, id := range p.pages {
		if s, ok := p.groupScreen(id); ok {
			out = append(out, s)
		}
	}
	return out
}

// updateMenu shows a row's new state wherever it is listed.
func (p *app) updateMenu() {
	p.a.Update(p.root())
	for _, s := range p.openGroups() {
		p.a.Update(s)
	}
}

// groupOf is the group page a row is on, "" for a row of the root.
func groupOf(row string) string {
	for _, g := range groups() {
		for _, r := range g.rows {
			if r == row {
				return g.id
			}
		}
	}
	return ""
}

// show is a deep link (the palette's Settings commands): the row of that ID
// focused where it lives, on the root or on its group's page; with
// ui.LinkSettingsPage before it, the row's page alone (showAlone);
// ui.LinkSettingsRoot, the root alone.
func (p *app) show(row string) {
	if r, ok := strings.CutPrefix(row, ui.LinkSettingsPage); ok {
		p.showAlone(r)
		return
	}
	root := p.root()
	p.pages, p.radioPage, p.radioHeld, p.updatePage, p.alone = nil, "", "", false, false
	// The reset drops the pages without OnPopped.
	defer p.btPopped(btPairPage)
	if row == ui.SettingSilent {
		root.Focus = "sound"
		p.a.Reset(root)
		s := p.soundScreen()
		s.Focus = row
		p.push(s)
		return
	}
	g := groupOf(row)
	if g == "" && row != ui.LinkSettingsRoot {
		root.Focus = row
	}
	p.a.Reset(root)
	if s, ok := p.groupScreen(g); ok {
		if _, here := p.row(row); here {
			s.Focus = row
		}
		p.push(s)
	}
}

// showAlone is the setup wizard's deep link: the Wi-Fi page ("wifi"), the
// Wi-Fi page joining a network as its row's Connect does ("wifi:" and its
// name), the time zones ("zone") or the accounts ("accounts", the Kario
// account's row focused) as Settings' only page, so that its Back goes
// back to the wizard; another row as show.
func (p *app) showAlone(row string) {
	ssid, join := strings.CutPrefix(row, "wifi:")
	wifi := row == "wifi" || join
	if !wifi && row != "zone" && row != "accounts" {
		p.show(row)
		return
	}
	// The time zones and the accounts are redrawn (refreshLocale,
	// refreshAccounts) and the accounts polled (watchAccounts) while they
	// are among the pages; the Wi-Fi page while it is radioPage.
	p.pages, p.radioPage, p.radioHeld, p.updatePage, p.alone = []string{row}, "", "", false, true
	defer p.btPopped(btPairPage)
	switch {
	case wifi:
		p.pages, p.radioPage, p.radioOpening = nil, "wifi", true
		p.a.Reset(p.wifiScreen())
		p.loadRadios(func() {
			p.radioOpening = false
			p.a.Update(p.wifiScreen())
		})
		if join {
			p.radioAction(sdk.ActionEvent{Screen: "wifi", Node: "net:" + ssid, Action: "join"})
		}
	case row == "zone":
		p.a.Reset(p.zoneScreen())
	default:
		// Before the first answer of a new process the row is not there
		// yet: the focus goes to it as it comes.
		s := p.accountsScreen()
		s.Focus = "acct-kario"
		p.a.Reset(s)
		p.watchAccounts()
		p.loadAccounts(p.refreshAccounts)
	}
}

// lifecycle: coming to the front reloads. Leaving it with a page shown
// alone puts the root back, so that Settings opened from the menu later
// is not left without one, and stops that page's refreshes.
func (p *app) lifecycle(state string) {
	if state == ui.StateForeground {
		p.load(func(ui.Screen) { p.refresh() }, p.root)
	}
	if state == ui.StateBackground && p.alone {
		p.alone, p.pages, p.radioPage, p.radioHeld = false, nil, "", ""
		p.a.Reset(p.root())
	}
	p.btFront(state == ui.StateForeground)
}

func (p *app) row(id string) (ui.Node, bool) {
	st := p.s.Settings
	item := func(title, sub string) ui.Node {
		return ui.Node{Kind: ui.KindItem, ID: id, Title: title, Subtitle: sub, Actions: []ui.Action{sdk.Open(tr.T("Open"))}}
	}
	toggle := func(title, sub string, on bool) ui.Node {
		return ui.Node{Kind: ui.KindItem, ID: id, Title: title, Subtitle: sub, Role: ui.RoleSwitch, Checked: on,
			Actions: []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}}
	}
	if n, ok := p.a11yRow(id); ok {
		return n, true
	}
	switch id {
	case "about":
		return item(tr.T("About phone"), fmt.Sprint(p.s.About["system"], " ", p.s.About["version"])), true
	case "storage":
		return p.storageItem(), true
	case "update":
		return item(tr.T("System update"), tr.T("Check for and install new versions")), true
	case "switch":
		return p.switchItem(), true
	case "backup":
		return p.backupItem(), true
	case helpPage:
		return item(tr.T("Help"), tr.T("The keys, a call, paying, messages, updates")), true
	case "accounts":
		return p.accountsItem(), true
	case "wifi":
		return item("Wi-Fi", p.wifiSummary()), true
	case "bt":
		return item(tr.T("Bluetooth"), p.btSummary()), true
	case "airplane":
		return p.airplaneItem(), true
	case "mobiledata":
		return p.mobileDataItem(), p.radio.Cellular != ""
	case "roaming":
		return p.roamingItem(), p.radio.Cellular != ""
	case "nationalroaming":
		return p.nationalRoamingItem(), p.radio.Cellular != ""
	case "apn":
		return p.apnItem(), p.radio.Cellular != ""
	case "simlock":
		return p.simLockItem()
	case "traffic":
		return item(tr.T("Data usage"), p.trafficSummary()), true
	case "volte":
		return p.volteItem(), p.radio.Cellular != ""
	case "callwaiting":
		return p.callWaitingItem(), p.radio.Cellular != ""
	case "hotspot":
		return p.hotspotItem(), true
	case "vpn":
		return item("VPN", vpnSummary()), true
	case "nfc":
		return p.nfcItem(), true
	case "usb":
		return p.usbItem(), true
	case "wallpaper":
		return item(tr.T("Wallpaper"), tr.T("Idle %s · Lock %s", setLabel(st.WallpaperIdle), setLabel(st.WallpaperLock))), true
	case "lock":
		return item(tr.T("Keypad lock"), tr.T("Auto lock: %s · Screen off: %s", lockLabel(st.AutoLock), lockLabel(screenOff(st.ScreenOff)))), true
	case ui.SettingNetSpeed:
		return toggle(tr.T("Show network speed"), tr.T("The bytes per second the phone sends and receives, at the top right"), st.NetSpeed), true
	case ui.SettingBatteryPercent:
		return toggle(tr.T("Show battery percentage"), tr.T("Beside the battery in the status bar"), !st.HidePercent), true
	case "alerts":
		return p.alertsItem(), true
	case ui.SettingBrightness:
		sub := tr.T("← dimmer · → brighter, in steps of 10%")
		switch {
		case p.s.Backlight.Simulated:
			sub = tr.T("Simulated: this machine has no backlight")
		case st.AutoBright:
			sub = tr.T("The level in an ordinary room; darker in the dark, brighter outdoors")
		}
		return ui.Node{Kind: ui.KindItem, ID: id, Title: tr.T("Brightness"), Subtitle: sub, Trailing: pct(float64(p.brightness()) / 100),
			Actions: []ui.Action{{ID: "up", Label: tr.T("Brighter"), Primary: true, Key: "right"}, {ID: "down", Label: tr.T("Dimmer"), Key: "left"}}}, true
	case ui.SettingAutoBrightness:
		sub := tr.T("Follows the light around the phone")
		switch {
		case st.AutoBright && p.s.Backlight.SensorSimulated:
			sub = tr.T("Simulated light sensor: this machine has none")
		case st.AutoBright:
			sub = tr.T("%d lux now, backlight %s", int(p.s.Backlight.Lux), pct(float64(p.s.Backlight.Level)/100))
		}
		return toggle(tr.T("Auto brightness"), sub, st.AutoBright), true
	case ui.SettingRefreshRate:
		return p.refreshItem()
	case ui.SettingMotion:
		return stepChoices(ui.Node{Kind: ui.KindItem, ID: id, Title: tr.T("Animations"), Subtitle: motionHint(st.Motion)}, st.Motion, ui.MotionLevels, motionName), true
	case ui.SettingTheme:
		n := item(tr.T("Appearance"), tr.T("Accent colour, icons, clock, wallpaper and effects"))
		n.Trailing = p.themeName()
		return n, true
	case ui.SettingLiftToWake:
		sub := tr.T("Lifting the phone from lying flat lights the screen")
		if st.LiftToWake && p.s.Accel != nil && p.s.Accel.Simulated {
			sub = tr.T("Simulated accelerometer: this machine has none")
		}
		return toggle(tr.T("Lift to wake"), sub, st.LiftToWake), p.s.Accel != nil
	case "sound":
		return item(tr.T("Sound and vibration"), tr.T("Ringtone %s · Media %s", pct(st.RingVolume), pct(st.MediaVolume))), true
	case "security":
		return p.securityItem(), true
	case "perms":
		return item(tr.T("App permissions"), tr.T("%d runtime grants", len(p.perms))), true
	case "location":
		return p.locationItem(), true
	case safetyPage:
		return p.safetyItem(), true
	case "probe":
		return item(tr.T("Sandbox check"), tr.T("Tries one thing after another as a malicious app")), true
	case "apps":
		return item(tr.T("App settings"), tr.T("Each app's settings and privacy label, shown by the system")), true
	case "defaults":
		return p.defaultsItem(), true
	case "blocking":
		return p.blockingItem(), true
	case "datacrypt":
		return p.dataCryptRow()
	case "battery":
		return p.batteryItem(), true
	case "screentime", "minor":
		return p.wellbeingRow(id), true
	case ui.SettingLanguage, ui.SettingRegion, "datetime":
		for _, n := range p.localeItems() {
			if n.ID == id {
				return n, true
			}
		}
	case ui.SettingIMEFuzzy:
		return toggle(tr.T("Fuzzy pinyin"), tr.T("z/zh, c/ch, s/sh, n/l, an/ang, en/eng, in/ing count as the same"), st.IMEFuzzy), true
	case ui.SettingSoftKeypadT9:
		if p.s.SoftKeypadT9 == nil {
			return ui.Node{}, false
		}
		return toggle(tr.T("9-key pad on screen"), tr.T("Text fields get the 9-key pad instead of the full keyboard"), *p.s.SoftKeypadT9), true
	case ui.SettingLidAnswer:
		if p.s.LidAnswer == nil {
			return ui.Node{}, false
		}
		return toggle(tr.T("Open to answer"), tr.T("Opening the lid answers a call that rings with it shut"), *p.s.LidAnswer), true
	case ui.SettingLidHangup:
		if p.s.LidHangup == nil {
			return ui.Node{}, false
		}
		return toggle(tr.T("Close to end call"), tr.T("Closing the lid ends the call, unless it is on the speaker, a headset or Bluetooth"), *p.s.LidHangup), true
	case "devmode":
		return ui.Node{Kind: ui.KindItem, ID: id, Title: tr.T("Developer mode"), Subtitle: tr.T("Trust apps signed by the developer store"),
			Role: ui.RoleSwitch, Checked: st.DeveloperMode,
			Actions: []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true, Confirm: tr.T("Switch developer mode? Once it is off, apps from the developer store no longer run.")}}}, true
	case "devoptions":
		return p.devOptionsItem(), st.DeveloperMode
	case "unlock":
		return ui.Node{Kind: ui.KindItem, ID: id, Title: tr.T("Unlock device"), Subtitle: tr.T("Run system components you built yourself; erases all app keys"),
			Trailing: map[bool]string{true: tr.T("Unlocked"), false: tr.T("Locked")}[p.s.Unlocked],
			Actions:  []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}}, true
	case "crashes":
		return item(tr.T("App crashes"), tr.T("%d records", len(p.s.Crashes))), true
	case "reset":
		return item(tr.T("Factory reset"), tr.T("Erase everything on this phone")), true
	}
	return ui.Node{}, false
}

func (p *app) simLockItem() (ui.Node, bool) {
	sim := p.s.Sim
	if sim == nil || sim.State != "ready" {
		return ui.Node{}, false
	}
	// The PIN is entered on the system's screen, not here.
	n := ui.Node{Kind: ui.KindItem, ID: "simlock", Title: tr.T("SIM lock"), Subtitle: tr.T("Without the PIN at start-up, the card cannot be used"),
		Role: ui.RoleSwitch, Checked: sim.PinLock, Actions: []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}}
	if sim.PinLock {
		n.Subtitle = tr.T("The PIN is needed at start-up")
		n.Actions = append(n.Actions, ui.Action{ID: "change", Label: tr.T("Change PIN"), Key: "c"})
	}
	return n, true
}

func motionName(m string) string {
	switch m {
	case ui.MotionReduced:
		return tr.T("Reduced")
	case ui.MotionOff:
		return tr.T("Off")
	case ui.MotionSpringy:
		return tr.T("Springy")
	}
	return tr.T("Standard")
}

func motionHint(m string) string {
	switch m {
	case ui.MotionReduced:
		return tr.T("No page or menu transitions; the focus and scrolling still move")
	case ui.MotionOff:
		return tr.T("Nothing on the screen moves")
	case ui.MotionSpringy:
		return costLine(ui.SettingMotion, ui.CostSpringyMAh)
	}
	return tr.T("Pages slide in, menus rise, the focus glides; less on a low battery")
}
