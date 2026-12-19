package main

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// A card made the express transit card shows so before the system
// answers; refused, the system's choice shows again.
func TestExpressShownFirst(t *testing.T) {
	i18ntest.SetLang(t, "en")
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell := wire.New(os.NewFile(uintptr(fds[1]), "shell"))
	t.Cleanup(func() { shell.Close() })
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	a, err := sdk.New()
	if err != nil {
		t.Fatal(err)
	}
	was := ui.NFCState{Enabled: true, Cards: []ui.NFCCardInfo{
		{ID: "door:1", Name: "Home", Kind: ui.NFCDoor},
		{ID: "w/transit", Name: "Transit", Kind: ui.NFCOther, App: "w", AppName: "W", CanExpress: true},
	}}
	p := &cards{a: a, loaded: true, st: was}
	go a.Run()
	msgs := make(chan ui.Msg, 64)
	go func() {
		for {
			var m ui.Msg
			if shell.Recv(&m) != nil {
				return
			}
			if m.T != ui.MsgHello {
				msgs <- m
			}
		}
	}()
	next := func() ui.Msg {
		t.Helper()
		select {
		case m := <-msgs:
			return m
		case <-time.After(2 * time.Second):
			t.Fatal("nothing from the app")
		}
		return ui.Msg{}
	}
	express := func(m ui.Msg) string {
		if m.Screen == nil {
			return ""
		}
		for _, n := range m.Screen.Body {
			if n.ID == "express" {
				return n.Trailing
			}
		}
		return ""
	}
	a.Post(func() { a.Reset(p.home()) })
	next()
	a.Post(func() { p.action(sdk.ActionEvent{Screen: "cards", Node: "card:w/transit", Action: "express"}) })
	m := next()
	if m.T != ui.MsgUpdate || express(m) != "Transit" {
		t.Fatalf("before the answer: %s %q", m.T, express(m))
	}
	for m.T != ui.MsgReq {
		m = next()
	}
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, Err: "phone-nfcd unavailable"})
	for m = next(); m.T != ui.MsgReq || m.Cap != ui.CapNFCState; m = next() {
	}
	data, _ := json.Marshal(was)
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: data})
	for m = next(); m.T != ui.MsgUpdate || m.Screen.ID != "cards"; m = next() {
	}
	if express(m) == "Transit" {
		t.Fatal("after the refusal the page keeps the card as express")
	}
}

// A door card the system did not keep for want of space (phone-nfcd's
// write error, through the Shell) has the system say so: its sentence,
// nothing more once its dialog said it, the app's own sentence where the
// system cannot say. A delete shown at once gives way to the cards as the
// system kept them; the name page stays, and saving it once there is room
// renames the card. Another refusal says why, as before. Before, the raw
// error.
func TestDoorCardNotKeptStorageFull(t *testing.T) {
	const said = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again."
	const full = "write /var/lib/phone/nfc/.state.json.1.tmp: no space left on device"
	was := ui.NFCState{Enabled: true, Cards: []ui.NFCCardInfo{homeDoor, officeDoor}}
	f := &fakeNFCShell{st: was, setErr: full, full: ui.StorageFullRes{Shown: true, Text: said}}
	startCards(t, f)
	own := tr.T("The phone's storage is full, so the change was not saved. Free some space in Settings › My device › Storage, then try again.")
	act := func(screen, node, action string, fields map[string]string) ui.Msg {
		return ui.Msg{T: ui.MsgAction, ScreenID: screen, Node: node, Action: action, Fields: fields}
	}
	set := func(change func()) {
		f.mu.Lock()
		defer f.mu.Unlock()
		change()
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			f.mu.Lock()
			done := ok()
			f.mu.Unlock()
			if done {
				return
			}
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		t.Fatalf("%s: seen %q, storage.full asked %d times, nfc.set %+v", what, f.seen, f.asked, f.sets)
	}

	f.mu.Lock()
	n := len(f.pages)
	f.mu.Unlock()
	if s := f.do(act("cards", "card:door:2", "delete", nil), "cards"); slices.Contains(nodeIDs(s), "card:door:2") {
		t.Fatalf("deleted: %v", nodeIDs(s))
	}
	until("a refused delete, the dialog shown", func() bool {
		return f.asked == 1 && slices.ContainsFunc(f.pages[n+1:], func(s ui.Screen) bool {
			return s.ID == "cards" && slices.Contains(nodeIDs(s), "card:door:2")
		})
	})

	f.do(act("cards", "card:door:1", "rename", nil), "name")
	save := act("name", "name", "save", map[string]string{"name": "Front door"})
	set(func() { f.full = ui.StorageFullRes{Text: said} })
	_ = f.shell.Send(save)
	until("a refused rename", func() bool { return f.asked == 2 && len(f.seen) == 1 })
	set(func() { f.fullErr = `unknown capability "storage.full": not served` })
	_ = f.shell.Send(save)
	until("a refused rename, an older system", func() bool { return f.asked == 3 && len(f.seen) == 2 })
	set(func() { f.setErr = "phone-nfcd: that card cannot be renamed" })
	_ = f.shell.Send(save)
	until("refused otherwise", func() bool { return len(f.seen) == 3 })
	renamed := ui.NFCState{Enabled: true, Cards: []ui.NFCCardInfo{homeDoor, officeDoor}}
	renamed.Cards[0].Name = "Front door"
	set(func() { f.setErr, f.st = "", renamed })
	_ = f.shell.Send(save)
	until("renamed with room", func() bool { return len(f.seen) == 4 })

	f.mu.Lock()
	defer f.mu.Unlock()
	want := []string{"toast:" + said, "toast:" + own, "toast:phone-nfcd: that card cannot be renamed", "pop"}
	if !slices.Equal(f.seen, want) || f.asked != 3 {
		t.Errorf("seen %q, want %q; storage.full asked %d times", f.seen, want, f.asked)
	}
	for _, a := range f.sets[1:] {
		if a != (ui.NFCSetArgs{Key: ui.NFCSetRename, Card: "door:1", Name: "Front door"}) {
			t.Errorf("saved again: %+v", a)
		}
	}
}

func TestNFCChanged(t *testing.T) {
	st := ui.NFCState{Cards: []ui.NFCCardInfo{{ID: "a"}, {ID: "b"}, {ID: "c"}}}
	if got, ok := nfcChanged(st, ui.NFCSetArgs{Key: ui.NFCSetMove, Card: "c", By: -1}); !ok || got.Cards[1].ID != "c" || st.Cards[1].ID != "b" {
		t.Errorf("moved up: %+v", got.Cards)
	}
	if got, ok := nfcChanged(st, ui.NFCSetArgs{Key: ui.NFCSetMove, Card: "a", By: -1}); ok {
		t.Errorf("moved past the top: %+v", got.Cards)
	}
	if got, ok := nfcChanged(st, ui.NFCSetArgs{Key: ui.NFCSetDelete, Card: "b"}); !ok || len(got.Cards) != 2 || len(st.Cards) != 3 {
		t.Errorf("deleted: %+v", got.Cards)
	}
	if got, ok := nfcChanged(st, ui.NFCSetArgs{Key: ui.NFCSetLocked, Card: "a", On: true}); !ok || !got.Cards[0].Locked || st.Cards[0].Locked {
		t.Errorf("locked: %+v", got.Cards)
	}
	if _, ok := nfcChanged(st, ui.NFCSetArgs{Key: ui.NFCSetRename, Card: "a", Name: "x"}); ok {
		t.Error("a rename shown before the system has it")
	}
}
