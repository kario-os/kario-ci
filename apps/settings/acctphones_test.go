package main

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// The Kario account's page leads to its phones (another account's page
// does not), which the store lists with this phone marked; each row's
// primary action, on the centre soft key, is Remove, which goes to
// store.devices (whose payment PIN page is the system's). A refusal is
// said, Back on the PIN page says nothing, and this phone taken off offers
// to be put back on.
func TestAccountPhones(t *testing.T) {
	var mu sync.Mutex
	var asked []ui.StoreDevicesArgs
	fail := true
	this := ui.StoreDevice{ID: "PH-1", Name: "Kario (qemu-t9)", Added: 1, Seen: 1765700000, This: true}
	list := ui.StoreDevices{Account: "a***@kario.test", This: "PH-1", Max: 5,
		Devices: []ui.StoreDevice{this, {ID: "PH-2", Name: "Old phone", Added: 1, Seen: 1765600000}, {ID: "PH-3", Added: 1, Seen: 1765600000}}}
	r := newAcctRig(t, func(m ui.Msg, _ ui.AccountArgs) (any, string) {
		if m.Cap != ui.CapStoreDevices {
			return ui.AccountState{KarioServer: "https://account.example.cn"}, ""
		}
		var args ui.StoreDevicesArgs
		_ = json.Unmarshal(m.Args, &args)
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, args)
		switch {
		case fail:
			fail = false
			return nil, "The store could not be reached"
		case args.Remove == "PH-3":
			return nil, ui.ErrCancelled
		case args.Remove == "PH-9":
			return nil, "That phone is not among the Kario account's phones"
		case args.Remove == "PH-2":
			list.Devices = []ui.StoreDevice{this, list.Devices[2]}
		case args.Remove == "PH-1":
			list.Devices, list.Removed = list.Devices[1:], true
		case args.Add:
			list.Devices, list.Removed = append([]ui.StoreDevice{this}, list.Devices...), false
		}
		return list, ""
	})
	t.Cleanup(func() {
		r.onApp(func() { phoneState.StoreDevices, phoneState.loaded, phoneState.err = ui.StoreDevices{}, false, "" })
	})
	r.onApp(func() {
		acctState.Accounts = []ui.Account{{ID: "a1", Kind: ui.AccountKario, User: "ann@kario.test", State: ui.AccountIdle},
			{ID: "a2", Kind: ui.AccountCardDAV, Server: "https://dav.example.org/", User: "bob", State: ui.AccountIdle}}
	})
	p, act, wait := r.p, r.act, r.wait
	var kario, dav ui.Screen
	r.onApp(func() { kario, dav = p.accountScreen("a1"), p.accountScreen("a2") })
	byKey := func(s ui.Screen) bool {
		return slices.Contains(s.Actions, ui.Action{ID: "acct_phones", Label: "Phones", Key: "p"})
	}
	if node(dav, "acct-phones").ID != "" || byKey(dav) || !byKey(kario) {
		t.Fatalf("the phones on the Kario account's page and not on another's: %+v, %+v", kario.Actions, dav.Actions)
	}
	p.a.Post(func() { p.push(p.accountScreen("a1")) })
	wait("the account's page", func() bool { return len(r.stack) == 1 && node(r.screens["acct:a1"], "acct-phones").ID != "" })
	act(sdk.ActionEvent{Screen: "acct:a1", Node: "acct-phones", Action: ui.ActionOpen})
	wait("the store's refusal", func() bool {
		s := r.screens["acctphones"]
		return len(r.stack) == 2 && strings.Contains(texts(s), "The store could not be reached") && node(s, "phone-retry").ID != ""
	})
	act(sdk.ActionEvent{Screen: "acctphones", Node: "phone-retry", Action: "phone_retry"})
	wait("the phones", func() bool { return node(r.screens["acctphones"], "phone:PH-2").ID != "" })
	s, _ := r.state("acctphones")
	mine, other, unnamed := node(s, "phone:PH-1"), node(s, "phone:PH-2"), node(s, "phone:PH-3")
	if mine.Title != "Kario (qemu-t9)" || mine.Trailing != "This phone" || other.Trailing != "" || unnamed.Title != "PH-3" ||
		!strings.HasPrefix(other.Subtitle, "Device ID PH-2 · last synced ") || node(s, "phone-retry").ID != "" || node(s, "phone-add").ID != "" ||
		!strings.Contains(texts(s), "Kario account a***@kario.test work on these phones, at most 5") {
		t.Fatalf("the list: %+v", s.Body)
	}
	if a := other.Actions; len(a) != 1 || a[0] != (ui.Action{ID: "phone_remove", Label: "Remove", Primary: true}) {
		t.Errorf("a phone's action: %+v", a)
	}

	act(sdk.ActionEvent{Screen: "acctphones", Node: "phone:PH-9", Action: "phone_remove"})
	wait("refused", func() bool { return slices.Contains(r.toasts, "That phone is not among the Kario account's phones") })
	act(sdk.ActionEvent{Screen: "acctphones", Node: "phone:PH-3", Action: "phone_remove"})
	for busy := true; busy; time.Sleep(10 * time.Millisecond) {
		r.onApp(func() { busy = phoneState.busy })
	}
	act(sdk.ActionEvent{Screen: "acctphones", Node: "phone:PH-2", Action: "phone_remove"})
	wait("another phone taken off", func() bool {
		return slices.Contains(r.toasts, "“Old phone” was taken off the account's phones") && node(r.screens["acctphones"], "phone:PH-2").ID == ""
	})
	act(sdk.ActionEvent{Screen: "acctphones", Node: "phone:PH-1", Action: "phone_remove"})
	wait("this phone taken off", func() bool {
		s := r.screens["acctphones"]
		return slices.Contains(r.toasts, "This phone was taken off the account's phones") && node(s, "phone:PH-1").ID == "" &&
			node(s, "phone-add").ID != "" && strings.Contains(texts(s), "This phone was taken off the account's phones: its paid apps do not open")
	})
	act(sdk.ActionEvent{Screen: "acctphones", Node: "phone-add", Action: "phone_add"})
	wait("this phone back on", func() bool {
		s := r.screens["acctphones"]
		return slices.Contains(r.toasts, "This phone is on the account's phones") && node(s, "phone:PH-1").Trailing == "This phone" && node(s, "phone-add").ID == ""
	})
	r.mu.Lock()
	toasts := slices.Clone(r.toasts)
	r.mu.Unlock()
	if len(toasts) != 4 {
		t.Errorf("toasts (Back on the PIN page says nothing): %q", toasts)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []ui.StoreDevicesArgs{{}, {}, {Remove: "PH-9"}, {Remove: "PH-3"}, {Remove: "PH-2"}, {Remove: "PH-1"}, {Add: true}}
	if !slices.Equal(asked, want) {
		t.Errorf("asked %+v, want %+v", asked, want)
	}
}

// A restored Settings builds the page again and asks the store; this
// phone not among the account's (it never synced) may be added, though it
// was not taken off.
func TestAccountPhonesRestored(t *testing.T) {
	r := newAcctRig(t, func(ui.Msg, ui.AccountArgs) (any, string) {
		return ui.StoreDevices{Account: "a***@kario.test", This: "PH-1", Max: 5, Devices: []ui.StoreDevice{{ID: "PH-2", Name: "Old phone"}}}, ""
	})
	t.Cleanup(func() {
		r.onApp(func() { phoneState.StoreDevices, phoneState.loaded, phoneState.err = ui.StoreDevices{}, false, "" })
	})
	var s ui.Screen
	var ok bool
	r.onApp(func() {
		if s, ok = r.p.accountsScreenByID("acctphones"); ok {
			r.p.push(s)
		}
	})
	if !ok || !strings.Contains(texts(s), "Asking the store") {
		t.Fatalf("%v %+v", ok, s)
	}
	r.wait("the list", func() bool {
		s := r.screens["acctphones"]
		return node(s, "phone:PH-2").Title == "Old phone" && node(s, "phone-add").Title == "Add this phone" && !strings.Contains(texts(s), "taken off the account's phones:")
	})
}
