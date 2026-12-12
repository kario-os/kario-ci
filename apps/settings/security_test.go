package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// A sensor in the OK key never unlocks: the fingerprints page has no
// unlocking switch there, asks for presses of OK and says why.
func TestFingersInTheOKKey(t *testing.T) {
	p, _, _ := fakeShell(t)
	page := func(place string) []ui.Node {
		got := make(chan []ui.Node)
		p.a.Post(func() {
			p.s.Security.PIN, p.s.Security.Sensor, p.s.Security.MaxFingers, p.s.Security.Place = true, "simulated", 5, place
			got <- p.fingersScreen().Body
		})
		return <-got
	}
	find := func(body []ui.Node, id string) *ui.Node {
		for i := range body {
			if body[i].ID == id {
				return &body[i]
			}
		}
		return nil
	}
	said := func(body []ui.Node, text string) bool {
		for _, n := range body {
			if strings.Contains(n.Text, text) {
				return true
			}
		}
		return false
	}
	own := page("")
	if find(own, "unlock") == nil || find(own, "pay") == nil || said(own, "OK key") {
		t.Fatalf("a sensor of its own: %+v", own)
	}
	ok := page(ui.FingerprintOKKey)
	if find(ok, "unlock") != nil {
		t.Fatal("the OK key's sensor offers unlocking")
	}
	if find(ok, "pay") == nil || !said(ok, "reads a finger resting on it, without a press") {
		t.Fatalf("the OK key's sensor: %+v", ok)
	}
	if add := find(ok, "add"); add == nil || !strings.Contains(add.Subtitle, "Rest the same finger on the OK key") {
		t.Fatalf("adding a finger: %+v", add)
	}
}

// Settings › Security has a row to change the payment PIN, with or
// without a lock-screen PIN; its line says what pay.status says (still the
// factory PIN, the wait, the damaged record), and the row asks the system
// with pay_pin, which raises the system's screen: no digits here.
func TestPaymentPINRow(t *testing.T) {
	p, _, reqs := fakeShell(t)
	var shell settings
	if err := json.Unmarshal([]byte(`{"security":{"pin":true,"pay":{"default":true,"failures":5,"wait_ms":30000,"damaged":true}}}`), &shell); err != nil {
		t.Fatal(err)
	}
	if pay := shell.Security.Pay; !pay.Default || pay.WaitMS != 30000 || !pay.Damaged {
		t.Fatalf("settings.get's pay read as %+v", pay)
	}
	row := func(pin, def bool, wait int64, damaged bool) (ui.Node, bool) {
		type found struct {
			n  ui.Node
			ok bool
		}
		got := make(chan found)
		p.a.Post(func() {
			p.s.Security.PIN = pin
			pay := &p.s.Security.Pay
			pay.Default, pay.WaitMS, pay.Damaged = def, wait, damaged
			n, ok := nodeOf(p.securityScreen(), "paypin")
			got <- found{n, ok}
		})
		f := <-got
		return f.n, f.ok
	}
	for _, c := range []struct {
		pin, def bool
		wait     int64
		damaged  bool
		want     string
	}{
		{false, true, 0, false, "Still the factory payment PIN 123456: change it"},
		{true, true, 0, false, "Still the factory payment PIN 123456: change it"},
		{true, false, 0, false, "6 digits, asked for when an app confirms a payment; not the lock-screen PIN"},
		{true, true, 29_001, false, "Too many wrong payment PINs: try again in 30 s"},
		{true, false, 90_000, false, "Too many wrong payment PINs: try again in 2 min"},
		{true, false, 24 * 3600_000, false, "Too many wrong payment PINs: try again in 24 h"},
		{true, false, 0, true, "The payment PIN's record is damaged: no payment PIN is right and it cannot be changed; a factory reset brings back the factory payment PIN"},
		{true, true, 30_000, true, "The payment PIN's record is damaged: no payment PIN is right and it cannot be changed; a factory reset brings back the factory payment PIN"},
	} {
		n, ok := row(c.pin, c.def, c.wait, c.damaged)
		if !ok || n.Title != "Change the payment PIN" || n.Subtitle != c.want || len(n.Actions) != 1 || !n.Actions[0].Primary {
			t.Errorf("PIN %v, default %v, wait %d, damaged %v: %+v (found %v), want %q", c.pin, c.def, c.wait, c.damaged, n, ok, c.want)
		}
	}
	p.a.Post(func() { p.action(sdk.ActionEvent{Screen: "security", Node: "paypin", Action: "change"}) })
	for {
		select {
		case m := <-reqs:
			var args ui.SettingArgs
			if m.Cap != ui.CapSettingsSet || json.Unmarshal(m.Args, &args) != nil {
				continue
			}
			if args != (ui.SettingArgs{Key: ui.SettingPayPIN, Value: 1}) {
				t.Fatalf("the row asked %+v", args)
			}
			return
		case <-time.After(5 * time.Second):
			t.Fatal("the row asked the system nothing")
		}
	}
}
