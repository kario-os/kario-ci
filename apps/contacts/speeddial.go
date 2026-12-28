package main

import (
	"strings"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Speed dial (a contact's Options › Speed dial): the keys 2 to 9 for the
// number in focus, or the first. A free key takes it, one with another
// contact asks first, the key it is on frees it. The system keeps the
// keys (contacts.speeddial); holding one on the standby screen calls it.

const screenSpeed = "speeddial"

// speedKeys are the keys a contact's number is on, "2 5" for two.
func (b *book) speedKeys(id, number string) string {
	var keys []string
	for _, d := range b.dials {
		if d.ID == id && ui.NumberKey(d.Number) == ui.NumberKey(number) {
			keys = append(keys, d.Key)
		}
	}
	return strings.Join(keys, " ")
}

func (b *book) speedScreen(c ui.Contact) ui.Screen {
	on := map[string]ui.SpeedDial{}
	for _, d := range b.dials {
		on[d.Key] = d
	}
	s := ui.Screen{ID: screenSpeed, Title: tr.T("Speed dial · %s", b.speedNumber)}
	for _, r := range ui.SpeedDialKeys {
		key := string(r)
		n := ui.Node{Kind: ui.KindItem, ID: "sk:" + key, Icon: key}
		d, taken := on[key]
		switch {
		case taken && d.ID == c.ID && ui.NumberKey(d.Number) == ui.NumberKey(b.speedNumber):
			n.Title, n.Subtitle = d.Name, d.Number
			n.Actions = []ui.Action{{ID: "sk-clear", Label: tr.T("Remove"), Primary: true}}
		case taken:
			n.Title, n.Subtitle = d.Name, d.Number
			n.Actions = []ui.Action{{ID: "sk-set", Label: tr.T("Assign"), Primary: true,
				Confirm: tr.T("Key %s calls %s now. Put %s on it instead?", key, d.Name, c.Name)}}
		default:
			n.Title, n.Style = tr.T("Not set"), ui.StyleDim
			n.Actions = []ui.Action{{ID: "sk-set", Label: tr.T("Assign"), Primary: true}}
		}
		s.Body = append(s.Body, n)
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Hold a key on the standby screen to call its contact.")))
	return s
}

// setSpeed puts the page's number on key, or frees the key, and goes back
// to the contact's page.
func (b *book) setSpeed(c ui.Contact, key string, on bool) {
	args, done := ui.SpeedDialArgs{Key: key}, tr.T("Speed dial %s removed", key)
	if on {
		args.ID, args.Number = c.ID, b.speedNumber
		done = tr.T("Speed dial %s: %s", key, c.Name)
	}
	var got []ui.SpeedDial
	if err := b.app.Call(ui.CapContactsSpeedDial, args, &got); err != nil {
		b.notKept(err, tr.T("Not saved: %v", sdk.Reason(err)))
		return
	}
	b.dials, b.speedNumber = got, ""
	b.app.Toast(done)
	b.app.Pop()
	b.refresh()
}
