package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/location"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// Deleting messages and the block list are the default SMS app's: a store
// app holding the sms permission is refused before smsd is asked.
func TestOnlyTheDefaultSMSAppDeletesAndBlocks(t *testing.T) {
	other := &App{M: &Manifest{ID: "com.example.sms", Name: "SMS+", Permissions: []string{ui.PermSMS}, installed: true}, running: true}
	fake := &App{M: &Manifest{ID: appMessages, Name: "Messages", Permissions: []string{ui.PermSMS}, installed: true}, running: true}
	c := &Core{log: log.New(io.Discard, "", 0), cfg: Config{StateDir: t.TempDir(), RunDir: t.TempDir()}, apps: []*App{other, fake}}
	b := &broker{c: c}
	for _, a := range []*App{other, fake} {
		for _, m := range []ui.Msg{
			{T: ui.MsgReq, Cap: ui.CapSMSDelete, Args: json.RawMessage(`{"peer":"10086"}`)},
			{T: ui.MsgReq, Cap: ui.CapSMSBlock, Args: json.RawMessage(`{"number":"10086","on":true}`)},
			{T: ui.MsgReq, Cap: ui.CapSMSBlocked},
		} {
			var got error
			b.dispatchSMS(a, m, func(_ any, err error) { got = err })
			if got == nil || got.Error() != tr.T("Only the default SMS app can do this") {
				t.Errorf("%s %s: %v", a.M.ID, m.Cap, got)
			}
		}
	}
	if !c.defaultSMSApp(&App{M: &Manifest{ID: appMessages}}) {
		t.Fatal("the system's Messages is not the default SMS app")
	}
}

// The sms role moves to an app with the sms permission once the user
// agrees; the holder deletes and sends without a confirmation, the
// system's Messages no longer deletes; an app without the permission
// cannot have it, and an app that went away gives it back.
func TestDefaultSMSAppRole(t *testing.T) {
	msgs := &App{M: &Manifest{ID: appMessages, Name: "Messages", Permissions: []string{ui.PermSMS}}, running: true}
	other := &App{M: &Manifest{ID: "com.example.sms", Name: "SMS+", Permissions: []string{ui.PermSMS}, installed: true}, running: true}
	notes := &App{M: &Manifest{ID: "com.example.notes", Name: "Notes", installed: true}}
	c, b := contactsRig(t, msgs, other, notes)
	if !c.defaultSMSApp(msgs) || c.defaultSMSApp(other) {
		t.Fatal("Messages holds the role at first")
	}
	roles := c.rolesView()["sms"].(map[string]any)
	if roles["app"] != appMessages || len(roles["choices"].([]map[string]any)) != 2 {
		t.Fatalf("roles %v", roles)
	}
	var err error
	c.setSMSApp(notes.M.ID, func(e error) { err = e })
	if err == nil {
		t.Fatal("an app without the sms permission became the default")
	}
	c.setSMSApp(other.M.ID, func(e error) { err = e })
	confirm(t, c, "SMS+").onNo()
	if !ui.Cancelled(err) || c.defaultSMSApp(other) {
		t.Fatal("the role moved without the user")
	}
	c.setSMSApp(other.M.ID, func(e error) { err = e })
	confirm(t, c, "SMS+").onYes()
	if err != nil || !c.defaultSMSApp(other) || c.defaultSMSApp(msgs) || c.smsApp() != other {
		t.Fatalf("role: %v", err)
	}
	var got error
	b.dispatchSMS(msgs, ui.Msg{T: ui.MsgReq, Cap: ui.CapSMSDelete, Args: json.RawMessage(`{"peer":"10086"}`)}, func(_ any, e error) { got = e })
	if got == nil || got.Error() != tr.T("Only the default SMS app can do this") {
		t.Fatalf("Messages deletes without the role: %v", got)
	}
	b.dispatchSMS(other, req(ui.CapSMSSend, ui.SMSSendArgs{To: "10086", Text: "hi"}), func(any, error) {})
	if len(c.overlays) != 0 {
		t.Fatal("the default SMS app asked before each message")
	}
	if !c.blockManager(other) || c.blockManager(notes) {
		t.Fatal("the block list is the role's")
	}
	c.apps = []*App{msgs, notes}
	if c.smsApp() != msgs {
		t.Fatal("the role did not come back to Messages")
	}
	c.setSMSApp("", func(e error) { err = e })
	if err != nil || c.settings.SMSApp != "" {
		t.Fatalf("back to Messages: %v %q", err, c.settings.SMSApp)
	}

	// Uninstalled, the holder gives the role back for good: installed
	// again under the same ID, it has to be chosen (and agreed to) again.
	c.apps = []*App{msgs, other, notes}
	c.setSMSApp(other.M.ID, func(e error) { err = e })
	confirm(t, c, "SMS+").onYes()
	if !c.defaultSMSApp(other) {
		t.Fatal("no role")
	}
	c.apps = []*App{msgs, notes}
	c.smsAppRemoved(other.M.ID)
	c.apps = []*App{msgs, other, notes}
	if c.smsApp() != msgs || c.settings.SMSApp != "" {
		t.Fatalf("installed again, %s holds the role without asking", c.smsApp().M.ID)
	}
}

// A ringing call from a blocked number is declined before it rings or
// shows; the others ring as before.
func TestBlockedCallsDoNotRing(t *testing.T) {
	c, _ := contactsRig(t)
	c.sms.blocks = ui.BlockList{Numbers: []string{"+8613700000001", "1065*"}, Hidden: true}
	for _, number := range []string{"137 0000 0001", "10655551234", ""} {
		call := ui.TelCall{ID: "c-" + number, Number: number, Dir: "in", State: "incoming"}
		if !c.blockCall(call) {
			t.Fatalf("%q rang", number)
		}
		if !c.blockCall(ui.TelCall{ID: call.ID, Number: number, Dir: "in", State: "ended"}) || c.sms.blockedCalls[call.ID] {
			t.Fatalf("%q: the end of a declined call", number)
		}
	}
	if c.blockCall(ui.TelCall{ID: "ok", Number: "13800000001", Dir: "in", State: "incoming"}) {
		t.Fatal("a number not on the list was declined")
	}
	if c.blockCall(ui.TelCall{ID: "sos", Number: "112", Dir: "in", State: "incoming"}) && c.callBlocked("112") != "" {
		t.Fatal("an emergency number is never blocked")
	}
	_ = c.contactBook().Seed([]ui.Contact{{Name: "Li", Number: "13800000002"}})
	c.sms.blocks.Unknown = true
	if c.callBlocked("13900000009") != ui.BlockedUnknown || c.callBlocked("+86 138 0000 0002") != "" {
		t.Fatalf("unknown: %q, a contact: %q", c.callBlocked("13900000009"), c.callBlocked("+86 138 0000 0002"))
	}
}

// A flash message is a dialog that the lock screen does not close.
func TestFlashDialog(t *testing.T) {
	c, _ := contactsRig(t)
	c.smsFlash(ui.SMS{ID: "f1", Peer: "10086", Text: "Balance 3.20"})
	c.smsFlash(ui.SMS{ID: "f1", Peer: "10086", Text: "Balance 3.20"})
	if len(c.overlays) != 1 || c.FlashesShown() != 1 {
		t.Fatalf("%d dialogs, %d shown", len(c.overlays), c.FlashesShown())
	}
	c.closeForLock()
	if len(c.overlays) != 1 {
		t.Fatal("the lock closed a flash message")
	}
	if f := c.overlays[0].(*flashOverlay).frame(c); f.Lines[0] != "Balance 3.20" {
		t.Fatalf("frame %+v", f)
	}
}

// An alert for an area shows inside it, and when the phone does not know
// where it is; outside it, it is only recorded.
func TestAlertArea(t *testing.T) {
	c := &Core{log: log.New(io.Discard, "", 0)}
	al := ui.SMSAlert{ID: "a", Area: []ui.AlertArea{{Points: []ui.GeoPoint{{Lat: 39.9087, Lon: 116.3975}}, RadiusM: 2000}}}
	if w := c.alertWhere(al); w == alertOutside {
		t.Fatal("hidden without a position")
	}
	c.loc.last, c.loc.lastAt = location.Fix{Lat: 39.95, Lon: 116.40, AccuracyM: 20}, time.Now()
	if c.alertWhere(al) != alertOutside {
		t.Fatal("shown 4.6 km away")
	}
	c.loc.last.Lat = 39.91
	if c.alertWhere(al) == alertOutside {
		t.Fatal("hidden inside")
	}
	c.loc.last.Lat, c.loc.lastAt = 39.95, time.Now().Add(-time.Hour)
	if c.alertWhere(al) == alertOutside {
		t.Fatal("an hour-old position decided")
	}
	c.loc.lastAt, c.settings.LocationOff = time.Now(), true
	if c.alertWhere(al) == alertOutside {
		t.Fatal("decided with location off")
	}
	if c.alertWhere(ui.SMSAlert{}) != "" {
		t.Fatal("an alert without an area")
	}
}

func TestEmergencyAlertLevels(t *testing.T) {
	c := &Core{log: log.New(io.Discard, "", 0)}
	if !c.alertOn(ui.AlertPresidential) || !c.alertOn(ui.AlertExtreme) || c.alertOn(ui.AlertTest) {
		t.Fatal("defaults: the highest level and extreme on, tests off")
	}
	if c.setAlert("", 0) == nil {
		t.Fatal("the highest level has no switch")
	}
	for _, k := range []string{ui.SettingAlertExtreme, ui.SettingAlertSevere, ui.SettingAlertAmber} {
		if err := c.setAlert(k, 0); err != nil {
			t.Fatal(err)
		}
	}
	_ = c.setAlert(ui.SettingAlertTest, 1)
	c.settings.Alerts[ui.AlertPresidential] = false
	if !c.alertOn(ui.AlertPresidential) || c.alertOn(ui.AlertExtreme) || c.alertOn(ui.AlertAmber) || !c.alertOn(ui.AlertTest) {
		t.Fatalf("after switching: %v", c.settings.Alerts)
	}
	view := c.alertsView()
	if len(view) != 5 || view[0]["locked"] != true || view[0]["on"] != true || view[1]["on"] != false {
		t.Fatalf("Settings' view: %v", view)
	}
}

func TestCopyCodeFromNotification(t *testing.T) {
	msgs := &App{M: &Manifest{ID: appMessages, Name: "Messages"}}
	c := &Core{log: log.New(io.Discard, "", 0)}
	n := &notif{app: msgs, n: ui.Notification{ID: "sms:10690000"}, at: time.Now()}
	if !c.smsNotifAction(n, smsCopyCode+"482913") || c.clipText() != "482913" {
		t.Fatalf("clipboard: %q", c.clipText())
	}
	if c.smsNotifAction(&notif{app: &App{M: &Manifest{ID: "com.example.x"}}}, smsCopyCode+"1") || c.smsNotifAction(n, "reply") {
		t.Fatal("not a code to copy")
	}
}

// fakeSmsdProc is a phone-smsd process that answers every call with an
// empty result, and can die (its socket and connections go) like a
// killed one.
type fakeSmsdProc struct {
	ln    net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

func startFakeSmsd(t *testing.T, sock string) *fakeSmsdProc {
	t.Helper()
	return startFakeSmsdAnswering(t, sock, func(wire.RPC) json.RawMessage { return json.RawMessage(`{}`) })
}

// startFakeSmsdAnswering: answer gives each call's result; a call it gives
// nil for stays unanswered.
func startFakeSmsdAnswering(t *testing.T, sock string, answer func(wire.RPC) json.RawMessage) *fakeSmsdProc {
	t.Helper()
	return startFakeSmsdReplying(t, sock, func(r wire.RPC, reply func(json.RawMessage)) {
		if res := answer(r); res != nil {
			reply(res)
		}
	})
}

// startFakeSmsdReplying: serve answers each call with reply, at once or
// later from another goroutine, after calls that came after it.
func startFakeSmsdReplying(t *testing.T, sock string, serve func(r wire.RPC, reply func(json.RawMessage))) *fakeSmsdProc {
	t.Helper()
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeSmsdProc{ln: ln}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			p.conns = append(p.conns, nc)
			p.mu.Unlock()
			go func() {
				conn := wire.New(nc)
				for {
					var r wire.RPC
					if conn.Recv(&r) != nil {
						return
					}
					serve(r, func(res json.RawMessage) { _ = conn.Send(wire.RPC{ID: r.ID, OK: true, Result: res}) })
				}
			}()
		}
	}()
	return p
}

func (p *fakeSmsdProc) kill() {
	p.ln.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, nc := range p.conns {
		nc.Close()
	}
}

// An SMS app that asked for its conversations while phone-smsd was being
// restarted got an error and shows an empty list; once the shell is
// subscribed to the new phone-smsd, the running SMS apps hear "sms" and
// ask again.
func TestSMSAppsHearSmsdBack(t *testing.T) {
	msgs := &App{M: &Manifest{ID: appMessages, Name: "Messages", Permissions: []string{ui.PermSMS}}, out: make(chan outbound, 64), running: true}
	c, b := contactsRig(t, msgs)
	c.cfg.RunDir = t.TempDir()
	c.ev = make(chan func(), 256)
	b.clients = map[string]*wire.Client{}
	sock := filepath.Join(c.cfg.RunDir, svc.SmsdSock)
	smsd := startFakeSmsd(t, sock)
	t.Cleanup(func() {
		c.stopping.Store(true)
		smsd.kill()
	})
	runUntil := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for !cond() {
			select {
			case f := <-c.ev:
				f()
			case <-deadline:
				t.Fatalf("no %s", what)
			}
		}
	}
	heard := func() bool {
		for {
			select {
			case o := <-msgs.out:
				if o.m.T == ui.MsgEvent && o.m.Event == ui.EventSMS {
					return true
				}
			default:
				return false
			}
		}
	}
	c.startSMS()
	runUntil("first connection", func() bool { return c.sms.up })
	heard()

	smsd.kill()
	runUntil("lost connection", func() bool { return !c.sms.up })
	if heard() {
		t.Fatal("the app heard sms while phone-smsd was away")
	}
	smsd = startFakeSmsd(t, sock)
	runUntil("new connection", func() bool { return c.sms.up })
	runUntil("sms event after the restart", heard)
}

// A message smsd offers again in its unnotified list had not been heard
// shown (smsd restarted before the shell told it): it is not notified
// again, and smsd is told again, or the next shell would notify it.
func TestSMSOfferedAgainIsToldAgain(t *testing.T) {
	msgs := &App{M: &Manifest{ID: appMessages, Name: "Messages", Permissions: []string{ui.PermSMS}}, running: true}
	c, b := contactsRig(t, msgs)
	c.cfg.RunDir = t.TempDir()
	b.clients = map[string]*wire.Client{}
	told := make(chan string, 8)
	smsd := startFakeSmsdAnswering(t, filepath.Join(c.cfg.RunDir, svc.SmsdSock), func(r wire.RPC) json.RawMessage {
		if r.Method == svc.SMSNotified {
			var a struct{ IDs []string }
			_ = json.Unmarshal(r.Params, &a)
			for _, id := range a.IDs {
				told <- id
			}
		}
		return json.RawMessage(`{}`)
	})
	t.Cleanup(smsd.kill)
	m := ui.SMS{ID: "in1", Thread: "13800000021", Peer: "13800000021", Dir: "in", Text: "echo: sent as smsd restarts"}
	c.smsMessage(m, true)
	c.smsUnnotified(svc.SMSUnnotifiedRes{Messages: []ui.SMS{m}})
	if len(c.notifs) != 1 {
		t.Fatalf("%d notifications", len(c.notifs))
	}
	for i := range 2 {
		select {
		case id := <-told:
			if id != m.ID {
				t.Fatalf("told %s", id)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("smsd told %d times", i)
		}
	}
}

// Deleting a conversation takes its notification out of the centre, and
// an event about a deleted message still on its way (received, or not
// sent) notifies nothing; other conversations' notifications stay.
func TestDeletingAConversationTakesItsNotification(t *testing.T) {
	msgs := &App{M: &Manifest{ID: appMessages, Name: "Messages", Permissions: []string{ui.PermSMS}}, running: true}
	c, b := contactsRig(t, msgs)
	c.cfg.RunDir = t.TempDir()
	c.ev = make(chan func(), 256)
	b.clients = map[string]*wire.Client{}
	smsd := startFakeSmsdAnswering(t, filepath.Join(c.cfg.RunDir, svc.SmsdSock), func(r wire.RPC) json.RawMessage {
		if r.Method == svc.SMSDelete {
			return json.RawMessage(`{"deleted":3,"ids":["in1","in2","out1"]}`)
		}
		return json.RawMessage(`{}`)
	})
	t.Cleanup(smsd.kill)
	shown := func() (ids []string) {
		for _, n := range c.notifs {
			ids = append(ids, n.n.ID)
		}
		return ids
	}
	c.smsMessage(ui.SMS{ID: "in1", Thread: "13800000021", Peer: "13800000021", Dir: "in", Text: "echo: sent as smsd restarts"}, true)
	c.smsMessage(ui.SMS{ID: "b1", Thread: "10086", Peer: "10086", Dir: "in", Text: "balance"}, true)
	if got := shown(); len(got) != 2 {
		t.Fatalf("notifications %v", got)
	}
	var got answer
	b.dispatchSMS(msgs, req(ui.CapSMSDelete, ui.SMSDeleteArgs{Peer: "13800000021"}), got.reply)
	for deadline := time.After(10 * time.Second); got.n == 0; {
		select {
		case f := <-c.ev:
			f()
		case <-deadline:
			t.Fatal("no answer")
		}
	}
	if got.err != nil {
		t.Fatal(got.err)
	}
	if ids := shown(); len(ids) != 1 || ids[0] != "sms:10086" {
		t.Fatalf("after deleting 13800000021: %v", ids)
	}
	c.smsMessage(ui.SMS{ID: "in2", Thread: "13800000021", Peer: "13800000021", Dir: "in", Text: "late"}, true)
	c.smsMessage(ui.SMS{ID: "out1", Thread: "13800000021", Peer: "13800000021", Dir: "out", State: ui.SMSFailed, Text: "gone"}, false)
	if ids := shown(); len(ids) != 1 {
		t.Fatalf("a deleted message notified: %v", ids)
	}
	c.smsMessage(ui.SMS{ID: "in3", Thread: "13800000021", Peer: "13800000021", Dir: "in", Text: "new after the delete"}, true)
	if ids := shown(); len(ids) != 2 || ids[0] != "sms:13800000021" {
		t.Fatalf("a message after the delete: %v", ids)
	}
}

// A number the default SMS app blocks is declined from the moment the app
// hears it is blocked (and rings again from the moment it hears it is
// unblocked), not from smsd's change event later; the app hears the
// numbers blocked. smsd answers without versions here, as one before them.
func TestSMSBlockInForceWhenAnswered(t *testing.T) {
	msgs := &App{M: &Manifest{ID: appMessages, Name: "Messages", Permissions: []string{ui.PermSMS}}, running: true}
	c, b := contactsRig(t, msgs)
	c.cfg.RunDir = t.TempDir()
	c.ev = make(chan func(), 256)
	b.clients = map[string]*wire.Client{}
	smsd := startFakeSmsdAnswering(t, filepath.Join(c.cfg.RunDir, svc.SmsdSock), func(r wire.RPC) json.RawMessage {
		var a ui.BlockSetArgs
		_ = json.Unmarshal(r.Params, &a)
		switch {
		case r.Method != svc.SMSBlockSet:
			return json.RawMessage(`{}`)
		case a.On:
			return json.RawMessage(`{"numbers":["+8613700000077"]}`)
		}
		return json.RawMessage(`{"numbers":[]}`)
	})
	t.Cleanup(smsd.kill)
	for _, on := range []bool{true, false} {
		var got answer
		var declined string
		b.dispatchSMS(msgs, req(ui.CapSMSBlock, ui.SMSBlockArgs{Number: "13700000077", On: on}), func(data any, err error) {
			declined = c.callBlocked("137 0000 0077")
			got.reply(data, err)
		})
		for deadline := time.After(10 * time.Second); got.n == 0; {
			select {
			case f := <-c.ev:
				f()
			case <-deadline:
				t.Fatal("no answer")
			}
		}
		if got.err != nil || (declined != "") != on {
			t.Fatalf("block %v answered (%v) while a call from the number is declined for %q", on, got.err, declined)
		}
		if numbers, ok := got.data.([]string); !ok || (len(numbers) == 1) != on {
			t.Fatalf("block %v answered %#v", on, got.data)
		}
	}
	var got answer
	b.dispatchSMS(msgs, req(ui.CapSMSBlock, ui.SMSBlockArgs{Number: " ", On: true}), got.reply)
	if got.n != 1 || got.err == nil {
		t.Fatalf("a blank number: %d answers, %v", got.n, got.err)
	}
}

// A refresh of the block list begun before a change (block.set, sms.block)
// can be answered after the change: the older list it brings is not kept,
// so a number just blocked does not ring and one just unblocked is not
// declined. A changed event for a change the list held covers fetches
// nothing.
func TestBlockListNotReplacedByOlder(t *testing.T) {
	msgs := &App{M: &Manifest{ID: appMessages, Name: "Messages", Permissions: []string{ui.PermSMS}}, running: true}
	c, b := contactsRig(t, msgs)
	c.cfg.RunDir = t.TempDir()
	c.ev = make(chan func(), 256)
	b.clients = map[string]*wire.Client{}
	const blocked, unblocked = `{"numbers":["+8613700000077"],"version":%d}`, `{"numbers":[],"version":%d}`
	refreshes := make(chan func(json.RawMessage), 4)
	smsd := startFakeSmsdReplying(t, filepath.Join(c.cfg.RunDir, svc.SmsdSock), func(r wire.RPC, reply func(json.RawMessage)) {
		var a ui.BlockSetArgs
		_ = json.Unmarshal(r.Params, &a)
		switch {
		case r.Method == svc.SMSBlockList:
			refreshes <- reply
		case r.Method == svc.SMSBlockSet && a.On:
			reply(json.RawMessage(fmt.Sprintf(blocked, 8)))
		case r.Method == svc.SMSBlockSet:
			reply(json.RawMessage(fmt.Sprintf(unblocked, 10)))
		default:
			reply(json.RawMessage(`{}`))
		}
	})
	t.Cleanup(smsd.kill)
	refresh := func() func(json.RawMessage) {
		t.Helper()
		select {
		case reply := <-refreshes:
			return reply
		case <-time.After(10 * time.Second):
			t.Fatal("no refresh")
			return nil
		}
	}
	run := func(what string, cond func() bool) {
		t.Helper()
		for deadline := time.After(10 * time.Second); !cond(); {
			select {
			case f := <-c.ev:
				f()
			case <-deadline:
				t.Fatalf("no %s", what)
			}
		}
	}
	const number = "137 0000 0077"
	for _, step := range []struct {
		cap   string
		on    bool
		older string
	}{
		{ui.CapBlockSet, true, fmt.Sprintf(unblocked, 7)},
		{ui.CapSMSBlock, false, fmt.Sprintf(blocked, 9)},
	} {
		c.smsBlocksRefresh()
		late := refresh()
		var got answer
		m := req(step.cap, map[string]any{"number": number, "on": step.on})
		if step.cap == ui.CapBlockSet {
			b.dispatchBlock(msgs, m, got.reply)
		} else {
			b.dispatchSMS(msgs, m, got.reply)
		}
		run(step.cap+"'s answer", func() bool { return got.n > 0 })
		if got.err != nil || (c.callBlocked(number) != "") != step.on {
			t.Fatalf("%s %v answered (%v); a call declined for %q", step.cap, step.on, got.err, c.callBlocked(number))
		}
		late(json.RawMessage(step.older))
		select {
		case f := <-c.ev:
			f()
		case <-time.After(10 * time.Second):
			t.Fatal("the refresh's answer was not posted")
		}
		if (c.callBlocked(number) != "") != step.on {
			t.Fatalf("after %s %v, the older list from a refresh answered later is in force: %+v", step.cap, step.on, c.sms.blocks)
		}
	}
	c.smsEvent(svc.SMSEvent{Event: svc.SMSEventChanged, Version: 10})
	c.smsEvent(svc.SMSEvent{Event: svc.SMSEventChanged, Version: 11})
	refresh()(json.RawMessage(fmt.Sprintf(blocked, 11)))
	run("the list of the later change", func() bool { return c.callBlocked(number) != "" })
	if len(refreshes) != 0 {
		t.Fatal("a changed event for the list held fetched it again")
	}
}

// smsdPushLog is a phone-smsd that keeps the shell's pushes of its state
// (region, known, only) in the order it takes them and answers every
// other call with an empty result. The next push of the method hold names
// is taken only when the test lets it go, after any that came later.
type smsdPushLog struct {
	mu   sync.Mutex
	took []wire.RPC
	hold string
	held chan func()
}

func startSmsdPushLog(t *testing.T, sock, hold string) (*smsdPushLog, *fakeSmsdProc) {
	t.Helper()
	l := &smsdPushLog{hold: hold, held: make(chan func(), 1)}
	proc := startFakeSmsdReplying(t, sock, func(r wire.RPC, reply func(json.RawMessage)) {
		if r.Method != svc.SMSRegion && r.Method != svc.SMSKnown && r.Method != svc.SMSOnly {
			reply(json.RawMessage(`{}`))
			return
		}
		take := func() {
			l.mu.Lock()
			l.took = append(l.took, r)
			l.mu.Unlock()
			reply(json.RawMessage(`{}`))
		}
		l.mu.Lock()
		held := r.Method == l.hold
		if held {
			l.hold = ""
		}
		l.mu.Unlock()
		if held {
			l.held <- take
			return
		}
		take()
	})
	return l, proc
}

func (l *smsdPushLog) holdNext(method string) {
	l.mu.Lock()
	l.hold = method
	l.mu.Unlock()
}

// release waits for the push held and gives what lets it go.
func (l *smsdPushLog) release(t *testing.T) func() {
	t.Helper()
	select {
	case take := <-l.held:
		return take
	case <-time.After(raceScale * 10 * time.Second):
		t.Fatal("no push held")
		return nil
	}
}

// pushes are the arguments of the pushes of method taken, in order.
func (l *smsdPushLog) pushes(method string) []smsdPushArgs {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []smsdPushArgs
	for _, r := range l.took {
		if r.Method == method {
			var a smsdPushArgs
			_ = json.Unmarshal(r.Params, &a)
			out = append(out, a)
		}
	}
	return out
}

type smsdPushArgs struct {
	Region  string
	On      bool
	Numbers []string
}

// smsPumpUntil runs the loop's work until cond holds.
func smsPumpUntil(t *testing.T, c *Core, what string, cond func() bool) {
	t.Helper()
	for deadline := time.After(raceScale * 10 * time.Second); !cond(); {
		select {
		case f := <-c.ev:
			f()
		case <-time.After(5 * time.Millisecond):
		case <-deadline:
			t.Fatalf("no %s", what)
		}
	}
}

// A later push of a kind had time to pass one held, as one sent from a
// goroutine of its own did.
const smsPushOvertake = 200 * time.Millisecond

// Minor mode turned off and at once on again (at boot the connect push
// and the policy load come close together), the first push answered only
// after the second was made: phone-smsd ends with minor mode on and the
// allowed contact, not off with messages from anyone reaching the child.
func TestSMSOnlyPushesKeepTheirOrder(t *testing.T) {
	c, b := contactsRig(t)
	c.cfg.RunDir = t.TempDir()
	c.ev = make(chan func(), 256)
	b.clients = map[string]*wire.Client{}
	smsd, proc := startSmsdPushLog(t, filepath.Join(c.cfg.RunDir, svc.SmsdSock), svc.SMSOnly)
	t.Cleanup(proc.kill)
	c.sms.up = true
	c.parental.p = &minorPolicy{}
	c.smsPeers()
	release := smsd.release(t)
	c.parental.p = &minorPolicy{On: true, Contacts: []minorContact{{Name: "Mum", Number: "13900001111"}}}
	c.smsOnly()
	time.Sleep(smsPushOvertake)
	release()
	smsPumpUntil(t, c, "both pushes taken", func() bool { return len(smsd.pushes(svc.SMSOnly)) == 2 })
	only := smsd.pushes(svc.SMSOnly)
	if last := only[1]; !last.On || !slices.Contains(last.Numbers, "13900001111") {
		t.Fatalf("phone-smsd took minor mode as %+v, then %+v: off while it is on", only[0], last)
	}
}

// Two changes of the contacts, the first one's push answered only after
// the second was made: phone-smsd ends with the newer numbers, so a
// message from the contact just added is not taken for a stranger's
// (block unknown numbers).
func TestSMSKnownPushesKeepTheirOrder(t *testing.T) {
	c, b := contactsRig(t)
	c.cfg.RunDir = t.TempDir()
	c.ev = make(chan func(), 256)
	b.clients = map[string]*wire.Client{}
	smsd, proc := startSmsdPushLog(t, filepath.Join(c.cfg.RunDir, svc.SmsdSock), svc.SMSKnown)
	t.Cleanup(proc.kill)
	c.sms.up = true
	if _, err := c.contactBook().Save(ui.Contact{Name: "Ann", Number: "13700000001"}); err != nil {
		t.Fatal(err)
	}
	c.notifyContacts()
	release := smsd.release(t)
	if _, err := c.contactBook().Save(ui.Contact{Name: "Bob", Number: "13700000002"}); err != nil {
		t.Fatal(err)
	}
	c.notifyContacts()
	time.Sleep(smsPushOvertake)
	release()
	smsPumpUntil(t, c, "both pushes taken", func() bool { return len(smsd.pushes(svc.SMSKnown)) == 2 })
	known := smsd.pushes(svc.SMSKnown)
	if last := known[1]; !slices.Contains(last.Numbers, "13700000001") || !slices.Contains(last.Numbers, "13700000002") {
		t.Fatalf("phone-smsd took the contacts' numbers %v, then %v: the contact just added is a stranger to it", known[0].Numbers, last.Numbers)
	}
}

// phone-smsd restarting while a push of minor mode (off) waits for its
// answer, and minor mode back on while it is away: once connected again
// the shell sends the new process the region, the contacts' numbers and
// minor mode as they are, and nothing older after them (the push cut off
// is made again to the new process, but before).
func TestSMSPushesAfterReconnect(t *testing.T) {
	c, b := contactsRig(t)
	c.cfg.RunDir = t.TempDir()
	c.ev = make(chan func(), 256)
	b.clients = map[string]*wire.Client{}
	sock := filepath.Join(c.cfg.RunDir, svc.SmsdSock)
	old, oldProc := startSmsdPushLog(t, sock, "")
	var restarted *fakeSmsdProc
	t.Cleanup(func() {
		c.stopping.Store(true)
		oldProc.kill()
		if restarted != nil {
			restarted.kill()
		}
	})
	if _, err := c.contactBook().Save(ui.Contact{Name: "Ann", Number: "13700000001"}); err != nil {
		t.Fatal(err)
	}
	allowed := &minorPolicy{On: true, Contacts: []minorContact{{Name: "Mum", Number: "13900001111"}}}
	c.parental.p = allowed
	c.startSMS()
	smsPumpUntil(t, c, "the first connection's pushes", func() bool { return len(old.pushes(svc.SMSOnly)) == 1 })

	old.holdNext(svc.SMSOnly)
	c.parental.p = &minorPolicy{}
	c.smsOnly()
	old.release(t)
	smsd, proc := startSmsdPushLog(t, sock, svc.SMSOnly)
	restarted = proc
	// The old process's socket is gone already; closing its listener must
	// not take the new one's.
	oldProc.ln.(*net.UnixListener).SetUnlinkOnClose(false)
	oldProc.kill()
	cut := smsd.release(t)
	smsPumpUntil(t, c, "the lost connection", func() bool { return !c.sms.up })
	c.parental.p = allowed
	smsPumpUntil(t, c, "the new connection", func() bool { return c.sms.up })
	time.Sleep(smsPushOvertake)
	cut()
	smsPumpUntil(t, c, "minor mode pushed to the new process", func() bool { return len(smsd.pushes(svc.SMSOnly)) == 2 })
	only := smsd.pushes(svc.SMSOnly)
	if last := only[1]; !last.On || !slices.Contains(last.Numbers, "13900001111") {
		t.Fatalf("the new phone-smsd took minor mode as %+v, then %+v: off while it is on", only[0], last)
	}
	smsPumpUntil(t, c, "the region and the contacts pushed to the new process", func() bool {
		return len(smsd.pushes(svc.SMSRegion)) > 0 && len(smsd.pushes(svc.SMSKnown)) > 0
	})
	if region, known := smsd.pushes(svc.SMSRegion), smsd.pushes(svc.SMSKnown); region[len(region)-1].Region != c.region() ||
		!slices.Contains(known[len(known)-1].Numbers, "13700000001") {
		t.Fatalf("the new phone-smsd took the region %+v and the contacts' numbers %+v", region, known)
	}
}

// A send that phone-smsd's restart cut off before the answer may have been
// stored and handed to telephonyd already: the shell sends it again under
// the same key, which smsd answers with the message it stored, so the
// peer gets it (and replies) once.
func TestSMSSendRepeatedUnderItsKey(t *testing.T) {
	msgs := &App{M: &Manifest{ID: appMessages, Name: "Messages", Permissions: []string{ui.PermSMS}}, running: true}
	c, b := contactsRig(t, msgs)
	c.cfg.RunDir = t.TempDir()
	c.ev = make(chan func(), 256)
	b.clients = map[string]*wire.Client{}
	sock := filepath.Join(c.cfg.RunDir, svc.SmsdSock)
	type sent struct {
		Text string `json:"text"`
		Req  string `json:"req"`
	}
	sends := make(chan sent, 4)
	took := func(answer bool) func(wire.RPC) json.RawMessage {
		return func(r wire.RPC) json.RawMessage {
			if r.Method == svc.SMSSend {
				var req sent
				_ = json.Unmarshal(r.Params, &req)
				sends <- req
				if !answer {
					return nil
				}
			}
			return json.RawMessage(`{}`)
		}
	}
	smsd := startFakeSmsdAnswering(t, sock, took(false))
	t.Cleanup(func() { smsd.kill() })
	var got answer
	b.dispatchSMS(msgs, req(ui.CapSMSSend, ui.SMSSendArgs{To: "13800000021", Text: "sent as smsd restarts"}), got.reply)
	next := func() sent {
		t.Helper()
		select {
		case r := <-sends:
			return r
		case <-time.After(10 * time.Second):
			t.Fatal("smsd was not asked")
			return sent{}
		}
	}
	first := next()
	smsd.kill()
	smsd = startFakeSmsdAnswering(t, sock, took(true))
	again := next()
	if first.Req == "" || again.Req != first.Req || again.Text != first.Text {
		t.Fatalf("sent again under key %q after %q", again.Req, first.Req)
	}
	select {
	case f := <-c.ev:
		f()
	case <-time.After(10 * time.Second):
		t.Fatal("no answer")
	}
	if got.n != 1 || got.err != nil {
		t.Fatalf("%d answers, %v", got.n, got.err)
	}
	b.dispatchSMS(msgs, req(ui.CapSMSSend, ui.SMSSendArgs{To: "13800000021", Text: "sent as smsd restarts"}), got.reply)
	if other := next(); other.Req == first.Req {
		t.Fatal("a second message the user sent has the first one's key")
	}
}

// crash ends the fake as SIGKILL ends phone-smsd: its socket file stays and
// refuses every connect until the next process listens.
func (p *fakeSmsdProc) crash() {
	p.ln.(*net.UnixListener).SetUnlinkOnClose(false)
	p.kill()
}

// A send that finds phone-smsd crashed waits for the next process, which
// serves a second or two later (its supervisor's pause, then its start),
// whether the send came before the crash took the old one (the connect
// refused) or after it had taken the send (the connection broken, no
// answer). Answered with an error instead, Messages put the text back into
// the input while smsd could still have the message: r115b's product QEMU
// run, where smsd served again 2.04 s after the kill.
func TestSMSSendWaitsForSmsdRestart(t *testing.T) {
	for _, took := range []bool{false, true} {
		t.Run(map[bool]string{false: "before", true: "taken"}[took], func(t *testing.T) {
			msgs := &App{M: &Manifest{ID: appMessages, Name: "Messages", Permissions: []string{ui.PermSMS}}, running: true}
			c, b := contactsRig(t, msgs)
			c.cfg.RunDir = t.TempDir()
			c.ev = make(chan func(), 256)
			b.clients = map[string]*wire.Client{}
			sock := filepath.Join(c.cfg.RunDir, svc.SmsdSock)
			keys := make(chan string, 8)
			answering := func(answer bool) func(wire.RPC) json.RawMessage {
				return func(r wire.RPC) json.RawMessage {
					if r.Method != svc.SMSSend {
						return json.RawMessage(`{}`)
					}
					var sent struct {
						Req string `json:"req"`
					}
					_ = json.Unmarshal(r.Params, &sent)
					keys <- sent.Req
					if !answer {
						return nil
					}
					return json.RawMessage(`{"id":"s1"}`)
				}
			}
			old := startFakeSmsdAnswering(t, sock, answering(false))
			first := ""
			if !took {
				old.crash()
			}
			var got answer
			b.dispatchSMS(msgs, req(ui.CapSMSSend, ui.SMSSendArgs{To: "13800000021", Text: "sent as smsd restarts"}), got.reply)
			if took {
				select {
				case first = <-keys:
				case <-time.After(10 * time.Second):
					t.Fatal("smsd was not asked")
				}
				old.crash()
			}
			time.Sleep(2500 * time.Millisecond)
			next := startFakeSmsdAnswering(t, sock, answering(true))
			t.Cleanup(next.kill)
			select {
			case f := <-c.ev:
				f()
			case <-time.After(smsSendWait + 5*time.Second):
				t.Fatal("no answer")
			}
			if got.n != 1 || got.err != nil {
				t.Fatalf("%d answers, %v: the send did not wait for the next phone-smsd", got.n, got.err)
			}
			if id, _ := got.data.(map[string]string); id["id"] != "s1" {
				t.Fatalf("answered %v, not the next smsd's message", got.data)
			}
			if again := <-keys; again == "" || took && again != first {
				t.Fatalf("the next smsd got key %q after %q", again, first)
			}
			select {
			case k := <-keys:
				t.Fatalf("smsd was asked once more (%q) after it answered", k)
			default:
			}
		})
	}
}

// A phone-smsd that does not come back fails the send after smsSendWait (the
// text goes back to the input), and an answer of smsd's own is the send's
// at once.
func TestSMSSendStopsWaiting(t *testing.T) {
	saved := smsSendWait
	smsSendWait = 500 * time.Millisecond
	t.Cleanup(func() { smsSendWait = saved })
	msgs := &App{M: &Manifest{ID: appMessages, Name: "Messages", Permissions: []string{ui.PermSMS}}, running: true}
	c, b := contactsRig(t, msgs)
	c.cfg.RunDir = t.TempDir()
	c.ev = make(chan func(), 256)
	b.clients = map[string]*wire.Client{}
	startFakeSmsd(t, filepath.Join(c.cfg.RunDir, svc.SmsdSock)).crash()
	var got answer
	t0 := time.Now()
	b.dispatchSMS(msgs, req(ui.CapSMSSend, ui.SMSSendArgs{To: "13800000021", Text: "never sent"}), got.reply)
	select {
	case f := <-c.ev:
		f()
	case <-time.After(15 * time.Second):
		t.Fatal("the send waits for good")
	}
	if got.n != 1 || got.err == nil {
		t.Fatalf("%d answers, %v", got.n, got.err)
	}
	if took := time.Since(t0); took > smsSendWait+4*time.Second {
		t.Fatalf("failed after %v", took)
	}
	refused := errors.New("empty message")
	lost := errors.New("service connection lost: EOF")
	away := fmt.Errorf("%s unavailable: %w", svc.Smsd, &net.OpError{Op: "dial", Net: "unix", Err: syscall.ECONNREFUSED})
	if smsdAway(refused) || !smsdAway(lost) || !smsdAway(away) {
		t.Fatalf("away: refused %v, lost %v, unavailable %v", smsdAway(refused), smsdAway(lost), smsdAway(away))
	}
}

// The notices the system posts in its apps' names count as those apps'
// own: anyone can send SMS, and a page can start downloads under any name.
// A flood of either keeps 24 of that app's notices and the system's own,
// and past 5 in a minute brings no banner (before, every one stayed in the
// centre with a banner).
func TestSystemAppNoticesKeptWithinLimits(t *testing.T) {
	kept := func(c *Core, a *App) (n int, usb bool) {
		for _, x := range c.notifs {
			if x.app == a {
				n++
			}
			usb = usb || x.app == c.sys && x.n.ID == "usb-sharing"
		}
		return n, usb
	}
	bannerOf := func(c *Core) string {
		if b := c.bannerUp(); b != nil && b.of != nil {
			return b.of.n.ID
		}
		return ""
	}
	flood := func(c *Core, a *App, what string, post func(i int)) {
		t.Helper()
		c.addNotif(c.sys, ui.Notification{ID: "usb-sharing", Title: "File transfer on"})
		fifth := ""
		for i := range maxNotifsPerApp + 1 {
			post(i)
			if i == notifyAlertsPerMinute-1 {
				fifth = bannerOf(c)
			}
		}
		if n, usb := kept(c, a); n != maxNotifsPerApp || !usb {
			t.Errorf("%d %s: %d of %s's notices kept, want %d; the system's own kept: %v", maxNotifsPerApp+1, what, n, a.M.Name, maxNotifsPerApp, usb)
		}
		if got := bannerOf(c); fifth == "" || got != fifth {
			t.Errorf("%d %s in a minute: the banner is %q's, want the %dth's (%q)", maxNotifsPerApp+1, what, got, notifyAlertsPerMinute, fifth)
		}
	}

	msgs := &App{M: &Manifest{ID: appMessages, Name: "Messages", Permissions: []string{ui.PermSMS}}, running: true}
	c, b := contactsRig(t, msgs)
	c.cfg.RunDir = t.TempDir()
	c.sys = &App{system: true, M: &Manifest{ID: "system"}}
	c.sys.stack = []*View{newView(ui.Screen{ID: "sys.home"})}
	b.clients = map[string]*wire.Client{}
	smsd := startFakeSmsdAnswering(t, filepath.Join(c.cfg.RunDir, svc.SmsdSock), func(wire.RPC) json.RawMessage { return json.RawMessage(`{}`) })
	t.Cleanup(smsd.kill)
	flood(c, msgs, "SMS from as many numbers", func(i int) {
		peer := fmt.Sprintf("1380000%04d", i)
		c.smsMessage(ui.SMS{ID: fmt.Sprintf("in%d", i), Thread: peer, Peer: peer, Dir: "in", Text: "flood"}, true)
	})

	c = loopCore(t, t.TempDir())
	r := newWebRig(t, c)
	onLoopIn(t, c, "the downloads", func() {
		c.fg = nil
		flood(c, r.a, "downloads under as many names", func(i int) {
			c.webDownload(r.wv, webMsg{T: "download", Name: fmt.Sprintf("file%d.bin", i)})
		})
	})
}
