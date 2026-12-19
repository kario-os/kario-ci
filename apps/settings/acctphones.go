package main

import (
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Settings › Accounts › Kario account › Phones: the phones the account's
// purchases are on, as the store lists them (store.devices). Remove takes
// one off them, and Add puts this phone on (one not listed, or taken
// off); the system confirms either with the payment PIN on its own page,
// as it does a purchase.

var phoneState struct {
	ui.StoreDevices
	loaded bool
	err    string
	busy   bool
}

// phonesRow is the Kario account page's way to the list.
func phonesRow() ui.Node {
	return ui.Node{Kind: ui.KindItem, ID: "acct-phones", Title: tr.T("Phones"),
		Subtitle: tr.T("The phones the account's paid apps work on"), Actions: []ui.Action{sdk.Open(tr.T("Open"))}}
}

func phoneName(d ui.StoreDevice) string {
	if d.Name != "" {
		return d.Name
	}
	return d.ID
}

func (p *app) phonesScreen() ui.Screen {
	s := ui.Screen{ID: "acctphones", Title: tr.T("Phones")}
	st := phoneState
	if st.err != "" {
		s.Body = append(s.Body, sdk.Styled(ui.StyleWarn, st.err),
			ui.Node{Kind: ui.KindItem, ID: "phone-retry", Title: tr.T("Ask the store again"), Actions: []ui.Action{{ID: "phone_retry", Label: tr.T("Try again"), Primary: true}}})
	}
	if !st.loaded {
		if st.err == "" {
			s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Asking the store…")))
		}
		return s
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("The paid apps and purchases of the Kario account %s work on these phones, at most %d. A phone taken off them stops its paid apps at its next sync; what was bought stays with the account.", st.Account, st.Max)))
	if st.Removed {
		s.Body = append(s.Body, sdk.Styled(ui.StyleWarn, tr.T("This phone was taken off the account's phones: its paid apps do not open")))
	}
	if st.Removed || !slices.ContainsFunc(st.Devices, func(d ui.StoreDevice) bool { return d.This }) {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "phone-add", Title: tr.T("Add this phone"), Subtitle: tr.T("Confirmed with the payment PIN"),
			Actions: []ui.Action{{ID: "phone_add", Label: tr.T("Add"), Primary: true}}})
	}
	if len(st.Devices) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No phone yet: buying an app, or syncing purchases in the Store, adds this one")))
	}
	for _, d := range st.Devices {
		seen := time.Unix(d.Seen, 0).In(sdk.Zone()).Format("2006-01-02")
		n := ui.Node{Kind: ui.KindItem, ID: "phone:" + d.ID, Title: phoneName(d), Subtitle: tr.T("Device ID %s · last synced %s", d.ID, seen),
			Actions: []ui.Action{{ID: "phone_remove", Label: tr.T("Remove"), Primary: true}}}
		if d.This {
			n.Trailing = tr.T("This phone")
		}
		s.Body = append(s.Body, n)
	}
	return s
}

func (p *app) updatePhones() {
	if slices.Contains(p.pages, "acctphones") {
		p.a.Update(p.phonesScreen())
	}
}

func (p *app) loadPhones() {
	var st ui.StoreDevices
	p.a.Go(ui.CapStoreDevices, nil, &st, func(err error) {
		if err != nil {
			phoneState.err = sdk.Reason(err)
		} else {
			phoneState.StoreDevices, phoneState.loaded, phoneState.err = st, true, ""
		}
		p.updatePhones()
	})
}

// changePhones takes a phone off the account's phones, or puts this one
// on; the system asks for the payment PIN first.
func (p *app) changePhones(args ui.StoreDevicesArgs) {
	if phoneState.busy {
		return
	}
	name := ""
	if i := slices.IndexFunc(phoneState.Devices, func(d ui.StoreDevice) bool { return d.ID == args.Remove }); i >= 0 {
		name = phoneName(phoneState.Devices[i])
	}
	this := args.Remove == phoneState.This
	phoneState.busy = true
	var st ui.StoreDevices
	p.a.Go(ui.CapStoreDevices, args, &st, func(err error) {
		phoneState.busy = false
		toast := ""
		switch {
		case ui.Cancelled(err):
		case err != nil:
			toast = sdk.Reason(err)
		case args.Add:
			toast = tr.T("This phone is on the account's phones")
		case this:
			toast = tr.T("This phone was taken off the account's phones")
		default:
			toast = tr.T("“%s” was taken off the account's phones", name)
		}
		if err == nil {
			phoneState.StoreDevices, phoneState.loaded, phoneState.err = st, true, ""
		}
		p.updatePhones()
		if toast != "" {
			p.a.Toast(toast)
		}
	})
}

// phonesAction handles the Phones page; false for the rest.
func (p *app) phonesAction(e sdk.ActionEvent) bool {
	switch {
	case strings.HasPrefix(e.Screen, "acct:") && (e.Node == "acct-phones" || e.Action == "acct_phones"):
		phoneState.err, phoneState.loaded = "", false
		p.push(p.phonesScreen())
		p.loadPhones()
	case e.Screen != "acctphones":
		return false
	case e.Node == "phone-retry":
		phoneState.err = ""
		p.updatePhones()
		p.loadPhones()
	case e.Node == "phone-add":
		p.changePhones(ui.StoreDevicesArgs{Add: true})
	case strings.HasPrefix(e.Node, "phone:") && e.Action == "phone_remove":
		p.changePhones(ui.StoreDevicesArgs{Remove: strings.TrimPrefix(e.Node, "phone:")})
	default:
		return false
	}
	return true
}
