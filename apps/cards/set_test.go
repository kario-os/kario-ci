package main

import (
	"encoding/json"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// A card made the express transit card shows so before the system
// answers; refused, the system's choice shows again.
func TestExpressShownFirst(t *testing.T) {
	i18n.SetLang("en")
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
