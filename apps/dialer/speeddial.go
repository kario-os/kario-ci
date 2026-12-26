package main

import (
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Speed dial (Options › Speed dial): the keys 2 to 9 with the contact the
// system keeps on each (contacts.speeddial). OK on a key puts a contact
// there from the system's contacts picker, x frees it. Holding the key on
// the standby screen calls it: the system opens this app with
// "speed:<number>".

const screenSpeed = "speeddial"

func (d *dialer) speedScreen() ui.Screen {
	on := map[string]ui.SpeedDial{}
	for _, sd := range d.speed {
		on[sd.Key] = sd
	}
	s := ui.Screen{ID: screenSpeed, Title: tr.T("Speed dial")}
	for _, r := range ui.SpeedDialKeys {
		key := string(r)
		n := ui.Node{Kind: ui.KindItem, ID: "sd:" + key, Icon: key}
		if sd, ok := on[key]; ok {
			n.Title, n.Subtitle = sd.Name, sd.Number
			n.Actions = []ui.Action{{ID: "sd-set", Label: tr.T("Change"), Primary: true}, {ID: "sd-clear", Label: tr.T("Remove"), Key: "x"}}
		} else {
			n.Title, n.Style = tr.T("Not set"), ui.StyleDim
			n.Actions = []ui.Action{{ID: "sd-set", Label: tr.T("Choose"), Primary: true}}
		}
		s.Body = append(s.Body, n)
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Hold a key on the standby screen to call its contact.")))
	return s
}

// openSpeed shows the keys as the system has them.
func (d *dialer) openSpeed() {
	if err := d.app.Call(ui.CapContactsSpeedDial, nil, &d.speed); err != nil {
		d.app.Toast(tr.T("Failed: %v", sdk.Reason(err)))
		return
	}
	d.speedOpen = true
	d.app.Push(d.speedScreen())
}

// pickSpeed puts on key the contact the user picks, at the number picked.
// The picker gives this app the contact's ID: two contacts may share the
// number.
func (d *dialer) pickSpeed(key string) {
	var c ui.Contact
	d.app.Go(ui.CapContactsPick, nil, &c, func(err error) {
		switch {
		case ui.Cancelled(err):
		case err != nil:
			d.app.Toast(tr.T("Failed: %v", sdk.Reason(err)))
		default:
			d.setSpeed(ui.SpeedDialArgs{Key: key, ID: c.ID, Number: c.Number}, tr.T("Speed dial %s: %s", key, c.Name))
		}
	})
}

// setSpeed has the system change a key, and says done once it has.
func (d *dialer) setSpeed(args ui.SpeedDialArgs, done string) {
	var got []ui.SpeedDial
	d.app.Go(ui.CapContactsSpeedDial, args, &got, func(err error) {
		if err != nil {
			d.notKept(err, tr.T("Failed: %v", sdk.Reason(err)))
			return
		}
		d.speed = got
		d.app.Toast(done)
		if d.speedOpen {
			d.app.Update(d.speedScreen())
		}
	})
}

// speedChanged: the contacts changed, or the keys did in Contacts.
func (d *dialer) speedChanged() {
	if !d.speedOpen {
		return
	}
	var got []ui.SpeedDial
	d.app.Go(ui.CapContactsSpeedDial, nil, &got, func(err error) {
		if err == nil && d.speedOpen {
			d.speed = got
			d.app.Update(d.speedScreen())
		}
	})
}

// speedDial calls a key's number held on the standby screen, over the main
// page. A call already up is not held for it: the New call page opens with
// the number, as a digit typed during a call does.
func (d *dialer) speedDial(number string) {
	if d.inCall() {
		d.openAdd(number)
		return
	}
	d.query, d.speedOpen = "", false
	d.reload(d.app.Reset)
	d.dial(number)
}
