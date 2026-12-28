package shell

import (
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// sentEvents drains what a stand-in app was sent and returns its events.
func sentEvents(a *App) []string {
	var out []string
	for {
		select {
		case o := <-a.out:
			if o.m.T == ui.MsgEvent {
				out = append(out, o.m.Event)
			}
		default:
			return out
		}
	}
}

// Only the system's Phone and Contacts apps read and assign the keys, and
// each hears of a change the other made. A key follows its contact: to the
// contact's first number once the one it called is gone, free once the
// contact is. The keys are there after a restart.
func TestSpeedDialCapability(t *testing.T) {
	phone := &App{M: &Manifest{ID: appDialer, Name: "Phone"}, running: true, out: make(chan outbound, appOutQueue)}
	book := &App{M: &Manifest{ID: appContacts, Name: "Contacts"}, running: true, out: make(chan outbound, appOutQueue)}
	other := &App{M: &Manifest{ID: "com.example.crm", Name: "CRM", installed: true}, running: true}
	posing := &App{M: &Manifest{ID: appContacts, Name: "Contacts", installed: true}, running: true}
	c, b := contactsRig(t, phone, book, other)
	ann, err := c.contactBook().Save(ui.Contact{Name: "Ann", Numbers: []ui.ContactNumber{{Number: "1001"}, {Number: "1002", Label: ui.NumberWork}}})
	if err != nil {
		t.Fatal(err)
	}
	bob, err := c.contactBook().Save(ui.Contact{Name: "Bob", Number: "2001"})
	if err != nil {
		t.Fatal(err)
	}
	ask := func(a *App, args any) ([]ui.SpeedDial, error) {
		var r answer
		b.dispatchContacts(a, req(ui.CapContactsSpeedDial, args), r.reply)
		got, _ := r.data.([]ui.SpeedDial)
		return got, r.err
	}
	for _, a := range []*App{other, posing} {
		if _, err := ask(a, nil); err == nil {
			t.Errorf("%s (installed) read the keys", a.M.ID)
		}
	}

	got, err := ask(phone, ui.SpeedDialArgs{Key: "2", Number: "1002"})
	annWork := ui.SpeedDial{Key: "2", ID: ann.ID, Name: "Ann", Number: "1002"}
	if err != nil || !slices.Equal(got, []ui.SpeedDial{annWork}) {
		t.Fatalf("assigned 2: %+v, %v", got, err)
	}
	if ev := sentEvents(book); !slices.Equal(ev, []string{ui.EventContacts}) || len(sentEvents(phone)) != 0 {
		t.Errorf("Contacts heard %q", ev)
	}
	got, err = ask(book, ui.SpeedDialArgs{Key: "5", ID: bob.ID, Number: "2001"})
	if want := []ui.SpeedDial{annWork, {Key: "5", ID: bob.ID, Name: "Bob", Number: "2001"}}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("assigned 5: %+v, %v", got, err)
	}
	if ev := sentEvents(phone); !slices.Equal(ev, []string{ui.EventContacts}) || len(sentEvents(book)) != 0 {
		t.Errorf("Phone heard %q", ev)
	}
	for _, bad := range []ui.SpeedDialArgs{{Key: "1", Number: "2001"}, {Key: "0", Number: "2001"}, {Key: "23", Number: "2001"}} {
		if _, err := ask(phone, bad); err == nil {
			t.Errorf("assigned %+v", bad)
		}
	}
	if _, err := ask(phone, ui.SpeedDialArgs{Key: "3", Number: "9999"}); err == nil || err.Error() != tr.T("No contact has the number %s", "9999") {
		t.Errorf("a number no contact has: %v", err)
	}

	ann.Number, ann.Numbers = "1001", []ui.ContactNumber{{Number: "1001"}}
	if _, err := c.contactBook().Save(ann); err != nil {
		t.Fatal(err)
	}
	if err := c.contactBook().Delete(bob.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = ask(phone, nil)
	if want := []ui.SpeedDial{{Key: "2", ID: ann.ID, Name: "Ann", Number: "1001"}}; !slices.Equal(got, want) {
		t.Fatalf("after the contacts changed: %+v", got)
	}
	again := &Core{log: c.log, cfg: c.cfg}
	if after := again.speedDials(); !slices.Equal(after, got) {
		t.Errorf("after a restart: %+v, want %+v", after, got)
	}
	if got, err = ask(book, ui.SpeedDialArgs{Key: "2"}); err != nil || len(got) != 0 {
		t.Errorf("removed 2: %+v, %v", got, err)
	}
}

// Two contacts share a number and the Phone app's picker chooses the
// second: the picker hands the system's Phone app that contact's ID, so
// the key is the second contact's and follows it to its other number.
// Other apps, one posing with the Phone app's ID among them, still get only
// the name and the number. Before, the key went to the first contact with
// the number.
func TestSpeedDialPickSharedNumber(t *testing.T) {
	c, d := speedRig(t, "")
	d.M.Granted = []string{ui.PermContacts}
	chat := &App{M: &Manifest{ID: "com.example.chat", Name: "Chat", installed: true}, running: true}
	posing := &App{M: &Manifest{ID: appDialer, Name: "Phone", Permissions: []string{ui.PermContacts}, installed: true}, running: true}
	if _, err := c.contactBook().Save(ui.Contact{Name: "Ann", Number: "2001"}); err != nil {
		t.Fatal(err)
	}
	bea, err := c.contactBook().Save(ui.Contact{Name: "Bea", Numbers: []ui.ContactNumber{{Number: "2001"}, {Number: "3001", Label: ui.NumberWork}}})
	if err != nil {
		t.Fatal(err)
	}
	pickBea := func(a *App) ui.Contact {
		t.Helper()
		var r answer
		c.broker.dispatchContacts(a, req(ui.CapContactsPick, nil), r.reply)
		m, ok := overlayOf[*menuOverlay](c)
		if !ok {
			t.Fatalf("no picker for %s: %+v", a.M.ID, c.overlays)
		}
		m.query = "2001"
		vis := m.visible()
		i := slices.IndexFunc(vis, func(e menuEntry) bool { return strings.HasPrefix(e.label, "Bea ") })
		if len(vis) != 2 || i < 0 {
			t.Fatalf("2001 finds %+v", vis)
		}
		c.popOverlay(m)
		vis[i].run()
		got, _ := r.data.(ui.Contact)
		if r.err != nil || got.Name != "Bea" || got.Number != "2001" {
			t.Fatalf("%s picked %+v, %v", a.M.ID, got, r.err)
		}
		return got
	}
	for _, a := range []*App{chat, posing} {
		if got := pickBea(a); got.ID != "" {
			t.Errorf("%s was given the contact's ID %q", a.M.ID, got.ID)
		}
	}

	picked := pickBea(d)
	var r answer
	c.broker.dispatchContacts(d, req(ui.CapContactsSpeedDial, ui.SpeedDialArgs{Key: "2", ID: picked.ID, Number: picked.Number}), r.reply)
	got, _ := r.data.([]ui.SpeedDial)
	if want := []ui.SpeedDial{{Key: "2", ID: bea.ID, Name: "Bea", Number: "2001"}}; r.err != nil || !slices.Equal(got, want) {
		t.Fatalf("Bea picked for 2: %+v, %v", got, r.err)
	}
	holdDigit(c, "2")
	if got := phoneOpened(d); !slices.Equal(got, []string{"speed:2001"}) {
		t.Fatalf("held 2: opened with %q", got)
	}

	c.GoHome()
	bea.Number, bea.Numbers = "3001", []ui.ContactNumber{{Number: "3001", Label: ui.NumberWork}}
	if _, err := c.contactBook().Save(bea); err != nil {
		t.Fatal(err)
	}
	holdDigit(c, "2")
	if got := phoneOpened(d); !slices.Equal(got, []string{"speed:3001"}) {
		t.Errorf("held 2 once Bea's 2001 is gone: opened with %q", got)
	}
}

// In minor mode a key whose number a parent did not allow says so and
// calls nothing; an allowed number and an emergency number on a key are
// called.
func TestSpeedDialInMinorMode(t *testing.T) {
	c, d := speedRig(t, `[{"key":"2","number":"13800000001"},{"key":"3","number":"13900001111"}]`)
	sos, err := c.contactBook().Save(ui.Contact{Name: "SOS", Number: "112"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.assignSpeedDial("9", sos.ID, "112"); err != nil {
		t.Fatal(err)
	}
	c.parental.p = &minorPolicy{On: true, Contacts: []minorContact{{Name: "Mum", Number: "13900001111"}}}
	holdDigit(c, "2")
	if got := phoneOpened(d); len(got) != 0 || c.fg != nil {
		t.Fatalf("a number not allowed: opened with %q, in front %v", got, c.fg)
	}
	toastIs(t, c, tr.T("Minor mode: only the contacts a parent allowed can be called"))
	for _, k := range []struct{ key, number string }{{"3", "13900001111"}, {"9", "112"}} {
		c.GoHome()
		holdDigit(c, k.key)
		if got := phoneOpened(d); !slices.Equal(got, []string{"speed:" + k.number}) {
			t.Errorf("held %s: opened with %q", k.key, got)
		}
	}
}

// A backup's cards carry the speed dial keys of the phone's own contacts
// (an account's contacts are not in it, nor their keys). Restored, a key
// free on the new phone takes its contact; a key in use keeps its own.
func TestBackupCarriesSpeedDials(t *testing.T) {
	old := newBackupRig(t, false)
	old.fill()
	for _, k := range []struct{ key, number string }{{"2", "+15550001"}, {"4", "13800138000"}, {"5", "+15550002"}} {
		if err := old.c.assignSpeedDial(k.key, "", k.number); err != nil {
			t.Fatal(err)
		}
	}
	raw := old.backup()

	phone := newBackupRig(t, false)
	bob, err := phone.c.contactBook().Save(ui.Contact{Name: "Bob", Number: "2001"})
	if err != nil {
		t.Fatal(err)
	}
	if err := phone.c.assignSpeedDial("2", bob.ID, "2001"); err != nil {
		t.Fatal(err)
	}
	if _, err := phone.restore(raw, backupPass); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range phone.c.speedDials() {
		got = append(got, d.Key+" "+d.Name+" "+d.Number)
	}
	if want := []string{"2 Bob 2001", "4 \u6b27\u9633\u9752 13800138000"}; !slices.Equal(got, want) {
		t.Errorf("keys after the restore %q, want %q", got, want)
	}
}
