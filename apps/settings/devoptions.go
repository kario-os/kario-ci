package main

import (
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Settings › More settings › Developer options (28-battery.md §4.1),
// listed while developer mode is on: what keeps the phone awake for the
// developer, both off by default, and "No deep standby" (28-battery.md
// §13.3) for comparing measurements; the system turns them off with
// developer mode. Where the phone has an frp partition, "Allow OEM
// unlocking" (43-phone-partitions.md §8.2), which the system asks the
// lock-screen PIN for. Below them, the problem reports (reports.go).

type devInfo struct {
	Developer struct {
		StayAwake      bool `json:"stay_awake"`
		USBAwake       bool `json:"usb_awake"`
		NoDeepStandby  bool `json:"no_deep_standby"`
		StayAwakeHolds bool `json:"stay_awake_holds"`
		USBAwakeHolds  bool `json:"usb_awake_holds"`
		USBAwakeLow    bool `json:"usb_awake_low"`
		USBAwakeBelow  int  `json:"usb_awake_below"`
		// OEMUnlock: "Allow OEM unlocking", only where the phone has the
		// partition the bootloader reads it from (frp).
		OEMUnlock *struct {
			Allowed bool   `json:"allowed"`
			Error   string `json:"error"`
			Theft   bool   `json:"theft"`
			Minor   bool   `json:"minor"`
		} `json:"oem_unlock"`
	} `json:"developer"`
}

func (p *app) devOptionsItem() ui.Node {
	d := p.s.Developer
	sub := tr.T("Nothing keeps the phone awake")
	if d.StayAwake || d.USBAwake {
		sub = tr.T("Keeps the phone awake: uses more battery")
	}
	return ui.Node{Kind: ui.KindItem, ID: "devoptions", Title: tr.T("Developer options"), Subtitle: sub, Actions: []ui.Action{sdk.Open(tr.T("Open"))}}
}

func (p *app) devOptionsScreen() ui.Screen {
	d := p.s.Developer
	toggle := func(id, title, sub string, on bool) ui.Node {
		return ui.Node{Kind: ui.KindItem, ID: id, Title: title, Subtitle: sub, Role: ui.RoleSwitch, Checked: on,
			Trailing: onOff(on), Actions: []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}}
	}
	stay := tr.T("The screen stays on while a charger or a computer powers the phone; the power key still turns it off")
	if d.StayAwakeHolds {
		stay = tr.T("On now: external power is in")
	}
	usb := tr.T("No sleep while a computer you trusted is on the cable, so SSH and file transfers go on with the screen off; ends when the cable comes out or the battery is below %d%%", d.USBAwakeBelow)
	switch {
	case d.USBAwake && d.USBAwakeLow:
		usb = tr.T("Not now: the battery is below %d%%", d.USBAwakeBelow)
	case d.USBAwakeHolds:
		usb = tr.T("On now: the trusted computer keeps the phone awake")
	}
	body := []ui.Node{
		toggle(ui.SettingStayAwake, tr.T("Stay awake while charging"), stay, d.StayAwake),
		toggle(ui.SettingUSBAwake, tr.T("Keep awake for a trusted computer"), usb, d.USBAwake),
		sdk.Styled(ui.StyleDim, tr.T("Both use more battery and show in the status bar while they hold. Turning developer mode off turns them off")),
		toggle(ui.SettingNoDeepStandby, tr.T("No deep standby"), tr.T("With the screen off the phone stays in light standby, to compare battery measurements; uses more battery. Turning developer mode off turns it off"), d.NoDeepStandby),
	}
	if o := d.OEMUnlock; o != nil {
		n := toggle(ui.SettingOEMUnlock, tr.T("Allow OEM unlocking"), tr.T("Lets the bootloader be unlocked with fastboot flashing unlock, which erases the phone. Needs the lock-screen PIN"), o.Allowed)
		switch {
		case o.Allowed && o.Theft:
			n.Subtitle = tr.T("On, so the anti-theft lock cannot protect this phone: turn it off")
		case o.Allowed:
			n.Subtitle = tr.T("On: the bootloader may be unlocked, which erases the phone. Turning developer mode off or signing in to a Kario account turns it off")
		case o.Theft:
			n.Subtitle, n.Actions = tr.T("Not while the anti-theft lock is on: sign out of the Kario account first"), nil
		case o.Minor:
			n.Subtitle, n.Actions = tr.T("Not in minor mode"), nil
		}
		if o.Error != "" {
			n.Subtitle = tr.T("Could not change it: %s", o.Error)
		}
		body = append(body, n)
	}
	return ui.Screen{ID: "devoptions", Title: tr.T("Developer options"), Body: append(body, p.reportsItem())}
}

// devOptionsAction handles the Developer options page; false for the rest.
func (p *app) devOptionsAction(e sdk.ActionEvent) bool {
	d := &p.s.Developer
	switch {
	case onMenu(e.Screen) && e.Node == "devoptions":
		p.push(p.devOptionsScreen())
	case e.Screen == "devoptions" && e.Action == "toggle" && (e.Node == ui.SettingStayAwake || e.Node == ui.SettingUSBAwake || e.Node == ui.SettingNoDeepStandby):
		// Kept at once, as the other switches are.
		flag := map[string]*bool{ui.SettingStayAwake: &d.StayAwake, ui.SettingUSBAwake: &d.USBAwake, ui.SettingNoDeepStandby: &d.NoDeepStandby}[e.Node]
		*flag = !*flag
		p.set(e.Node, map[bool]float64{true: 1, false: 0}[*flag])
	case e.Screen == "devoptions" && e.Action == "toggle" && e.Node == ui.SettingOEMUnlock && d.OEMUnlock != nil:
		// Not flipped here: the system asks for the PIN first, and its
		// answer brings the state read back from the partition.
		p.set(e.Node, map[bool]float64{true: 0, false: 1}[d.OEMUnlock.Allowed])
	default:
		return false
	}
	return true
}
