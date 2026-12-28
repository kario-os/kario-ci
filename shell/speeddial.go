package shell

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// Speed dial: a digit 2 to 9 held on the standby screen (on a keyboard,
// the key whose Fn character it is) calls the contact on that key, and a
// key with none offers to put one there. The keys are the user's, kept
// beside the contacts in the Shell's state and carried by a backup's cards
// (backup.go); the system's Phone and Contacts apps show and change them
// through contacts.speeddial. The call is the Phone app's dial of the
// number, so what stops a number typed there stops it (minor mode, the SIM
// lock, airplane mode, no SIM), emergency numbers excepted.

func (c *Core) speedDialPath() string {
	return filepath.Join(c.cfg.StateDir, "shell", "speed_dial.json")
}

// speedDialManager: the system's Phone and Contacts apps, where the user
// assigns the keys.
func speedDialManager(a *App, origin string) bool {
	return (a.M.ID == appDialer || a.M.ID == appContacts) && !a.M.installed && origin == ""
}

// speedDials are the keys with a contact on them, in SpeedDialKeys'
// order, each with the contact's name and the number it calls. A key kept
// for a contact since deleted is free.
func (c *Core) speedDials() []ui.SpeedDial {
	k := &c.contactsSh
	if !k.dialsRead {
		k.dialsRead = true
		var kept []ui.SpeedDial
		if ok, _ := readState(c.log.Printf, c.speedDialPath(), &kept); ok {
			k.dials = kept
		}
	}
	var out []ui.SpeedDial
	for _, key := range ui.SpeedDialKeys {
		i := slices.IndexFunc(k.dials, func(d ui.SpeedDial) bool { return d.Key == string(key) })
		if i < 0 {
			continue
		}
		if d, ok := c.speedDialOf(k.dials[i]); ok {
			out = append(out, d)
		}
	}
	return out
}

// speedDialOf is a key's contact as it is now: the one with the ID kept,
// else the one with the number (a contact synced again may come back
// under another ID). It calls the number kept while the contact has it,
// else the contact's first.
func (c *Core) speedDialOf(d ui.SpeedDial) (ui.SpeedDial, bool) {
	book := c.contactBook()
	x, ok := book.Get(d.ID)
	if !ok {
		if x, ok = book.ByNumber(d.Number); !ok {
			return ui.SpeedDial{}, false
		}
	}
	nums := ui.NumbersOf(x)
	if len(nums) == 0 {
		return ui.SpeedDial{}, false
	}
	number, want := nums[0].Number, ui.NumberKey(d.Number)
	for _, n := range nums {
		if want != "" && ui.NumberKey(n.Number) == want {
			number = n.Number
			break
		}
	}
	return ui.SpeedDial{Key: d.Key, ID: x.ID, Name: x.Name, Number: number}, true
}

// assignSpeedDial puts on key the contact id, or the one with number when
// id names none, calling number; neither frees the key.
func (c *Core) assignSpeedDial(key, id, number string) error {
	if len(key) != 1 || !strings.Contains(ui.SpeedDialKeys, key) {
		return errors.New("speed dial keys are 2 to 9")
	}
	list := slices.DeleteFunc(c.speedDials(), func(d ui.SpeedDial) bool { return d.Key == key })
	if id != "" || number != "" {
		d, ok := c.speedDialOf(ui.SpeedDial{Key: key, ID: id, Number: number})
		if !ok {
			return errors.New(tr.T("No contact has the number %s", number))
		}
		list = append(list, d)
		slices.SortFunc(list, func(a, b ui.SpeedDial) int { return strings.Compare(a.Key, b.Key) })
	}
	kept := make([]ui.SpeedDial, len(list))
	for i, d := range list {
		kept[i] = ui.SpeedDial{Key: d.Key, ID: d.ID, Number: d.Number}
	}
	raw, _ := json.Marshal(kept)
	if err := statefile.Write(c.speedDialPath(), raw, 0o600); err != nil {
		c.log.Printf("speed dial: not written: %v", err)
		return errors.New(tr.T("Not saved: %v", err))
	}
	c.contactsSh.dials = kept
	return nil
}

// restoreSpeedDials puts a restored contact (id) on the keys its card
// carried that are free on this phone; a key in use keeps its contact.
func (c *Core) restoreSpeedDials(id string, keys []ui.SpeedDial) bool {
	restored := false
	for _, d := range keys {
		if slices.ContainsFunc(c.speedDials(), func(x ui.SpeedDial) bool { return x.Key == d.Key }) {
			continue
		}
		if err := c.assignSpeedDial(d.Key, id, d.Number); err != nil {
			c.log.Printf("backup: speed dial %s not restored: %v", d.Key, err)
			continue
		}
		restored = true
	}
	return restored
}

// speedDialsChanged tells the running Phone and Contacts apps, but the one
// that changed them (by), to read the keys again.
func (c *Core) speedDialsChanged(by *App) {
	for _, a := range c.apps {
		if a != by && a.running && speedDialManager(a, "") {
			a.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventContacts})
		}
	}
}

func (c *Core) speedDialCap(a *App, origin string, args ui.SpeedDialArgs, reply func(any, error)) {
	if !speedDialManager(a, origin) {
		reply(nil, errors.New("only the system's Phone and Contacts apps read and assign speed dial keys"))
		return
	}
	if args.Key != "" {
		if err := c.assignSpeedDial(args.Key, args.ID, args.Number); err != nil {
			reply(nil, err)
			return
		}
		c.log.Printf("%s: speed dial %s changed", a.M.ID, args.Key)
		c.speedDialsChanged(a)
	}
	reply(c.speedDials(), nil)
}

// speedDialKey: a digit 2 to 9 held on the standby screen, before longFn
// would take it for a field's Fn character. A keyboard's key typed its
// letter at the press (Retype), which opened the search: that goes first,
// as for the torch's 0. Locked, in a call or away from the standby screen
// the key does what it did before.
func (c *Core) speedDialKey(k Key) bool {
	if !k.Long || k.Name != KeyRunes || c.keylock || c.anyCall() {
		return false
	}
	key := string(c.fnRunes(k.Runes))
	if len(key) != 1 || !strings.Contains(ui.SpeedDialKeys, key) || c.appByID(appDialer) == nil {
		return false
	}
	if o, ok := c.topOverlay().(*menuOverlay); ok && k.Retype && o.palette && o.dial != nil && o.query == string(k.Runes) {
		c.popOverlay(o)
	}
	if !c.onStandby() {
		return false
	}
	for _, d := range c.speedDials() {
		if d.Key == key {
			c.speedDialCall(d)
			return true
		}
	}
	c.pushOverlay(&confirmOverlay{text: tr.T("Speed dial: no contact on key %s yet. Choose one?", key), yes: tr.T("Choose"),
		onYes: func() { c.pickSpeedDial(key) }})
	return true
}

// speedDialCall has the Phone app call the key's number as it calls one
// typed; minor mode's refusal is said before the call screen comes up.
func (c *Core) speedDialCall(d ui.SpeedDial) {
	if c.minorRefuses(d.Number) {
		c.showToast(tr.T("Minor mode: only the contacts a parent allowed can be called"))
		return
	}
	c.log.Printf("speed dial %s: calling", d.Key)
	c.Launch(c.appByID(appDialer), "speed:"+d.Number)
}

// pickSpeedDial puts on key the contact number the user picks.
func (c *Core) pickSpeedDial(key string) {
	es := c.contactNumbers(func(id, name string, n ui.ContactNumber) {
		if err := c.assignSpeedDial(key, id, n.Number); err != nil {
			c.showToast(err.Error())
			return
		}
		c.speedDialsChanged(nil)
		c.showToast(tr.T("Speed dial %s: %s", key, name))
	})
	if len(es) == 0 {
		c.showToast(tr.T("There are no contacts with a number"))
		return
	}
	c.pushOverlay(&menuOverlay{title: tr.T("Speed dial %s · choose a contact", key), entries: es, palette: true})
}
