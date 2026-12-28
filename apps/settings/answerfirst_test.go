package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// shownFirst holds a test of a press that shows its new state before the
// system answers it, and puts the system's state back after a refusal.
type shownFirst struct {
	t      *testing.T
	p      *app
	shell  *wire.Conn
	reqs   <-chan ui.Msg
	pages  chan ui.Screen
	toasts chan string
}

func newShownFirst(t *testing.T) *shownFirst {
	others := make(chan ui.Msg, 256)
	p, shell, reqs := fakeShellWith(t, others)
	f := &shownFirst{t: t, p: p, shell: shell, reqs: reqs, pages: make(chan ui.Screen, 256), toasts: make(chan string, 16)}
	go func() {
		for m := range others {
			switch {
			case m.T == ui.MsgToast:
				f.toasts <- m.Text
			case (m.T == ui.MsgPush || m.T == ui.MsgUpdate) && m.Screen != nil:
				f.pages <- *m.Screen
			}
		}
	}()
	return f
}

func (f *shownFirst) do(fn func()) {
	done := make(chan bool)
	f.p.a.Post(func() { fn(); done <- true })
	<-done
}

// req is the next request for cap, past those for what the pages only
// show (a summary's state); the test answers it later or not.
func (f *shownFirst) req(cap string) ui.Msg {
	f.t.Helper()
	end := time.After(2 * time.Second)
	for {
		select {
		case m := <-f.reqs:
			if m.Cap == cap {
				return m
			}
			f.t.Logf("not answered: %s %s", m.Cap, m.Args)
		case <-end:
			f.t.Fatalf("no %s", cap)
			return ui.Msg{}
		}
	}
}

func (f *shownFirst) answer(m ui.Msg, v any, why string) {
	f.t.Helper()
	res := ui.Msg{T: ui.MsgRes, Req: m.Req, Err: why, OK: why == ""}
	if v != nil {
		res.Data, _ = json.Marshal(v)
	}
	if err := f.shell.Send(res); err != nil {
		f.t.Fatal(err)
	}
}

// shows waits for page id with node's trailing text (or badge) want.
func (f *shownFirst) shows(id, node, want, why string) {
	f.t.Helper()
	end := time.After(2 * time.Second)
	for {
		select {
		case s := <-f.pages:
			for _, n := range s.Body {
				if s.ID == id && n.ID == node && (n.Trailing == want || n.Badge == want || switchState(n) == want) {
					return
				}
			}
		case <-end:
			f.t.Fatalf("%s: page %s does not show %q at %s", why, id, want, node)
		}
	}
}

// row waits for page id with node as a row OK presses (an action of its
// own): a page without it would lose the press.
func (f *shownFirst) row(id, node, why string) {
	f.t.Helper()
	end := time.After(2 * time.Second)
	for {
		select {
		case s := <-f.pages:
			for _, n := range s.Body {
				if s.ID == id && n.ID == node && n.Focusable() {
					return
				}
			}
		case <-end:
			f.t.Fatalf("%s: page %s has no row %s to press", why, id, node)
		}
	}
}

// says waits for page id with a line of text.
func (f *shownFirst) says(id, text, why string) {
	f.t.Helper()
	end := time.After(2 * time.Second)
	for {
		select {
		case s := <-f.pages:
			for _, n := range s.Body {
				if s.ID == id && n.Text == text {
					return
				}
			}
		case <-end:
			f.t.Fatalf("%s: page %s does not say %q", why, id, text)
		}
	}
}

// started gives Settings the system's answer to settings.get, as at its
// start: which radios the device has, before their daemons answer.
func (f *shownFirst) started(answer string) {
	f.t.Helper()
	f.do(func() {
		if err := json.Unmarshal([]byte(answer), &f.p.s); err != nil {
			f.t.Error(err)
		}
	})
}

func (f *shownFirst) toast() {
	f.t.Helper()
	select {
	case <-f.toasts:
	case <-time.After(2 * time.Second):
		f.t.Fatal("a refusal without a toast")
	}
}

// A choice shows as current while the system still takes it; refused, the
// system's choice is current again.
func TestSettingShownFirst(t *testing.T) {
	f := newShownFirst(t)
	var was settings
	was.Choices, was.Settings.AutoLock = []int{30, 60}, 30
	f.do(func() {
		f.p.s = was
		f.p.push(f.p.lockScreen())
	})
	f.do(func() { f.p.action(sdk.ActionEvent{Screen: "lock", Node: ui.SettingAutoLock, Action: "lock:60"}) })
	set := f.req(ui.CapSettingsSet)
	f.shows("lock", ui.SettingAutoLock, lockLabel(60), "before the answer")
	f.answer(set, nil, "the setting is held by policy")
	f.toast()
	f.answer(f.req(ui.CapSettingsGet), was, "")
	f.shows("lock", ui.SettingAutoLock, lockLabel(30), "after the refusal")
}

// A switch on the block list shows switched while the SMS daemon takes it.
func TestBlockShownFirst(t *testing.T) {
	f := newShownFirst(t)
	f.do(func() { f.p.push(f.p.blockingScreen()) })
	f.do(func() { f.p.action(sdk.ActionEvent{Screen: "blocking", Node: "block-hidden", Action: "toggle"}) })
	set := f.req(ui.CapBlockSet)
	f.shows("blocking", "block-hidden", onOff(true), "before the answer")
	f.answer(set, nil, "phone-smsd unavailable")
	f.toast()
	f.answer(f.req(ui.CapBlockList), ui.BlockList{}, "")
	f.shows("blocking", "block-hidden", onOff(false), "after the refusal")
}

// A number or prefix typed on its page is listed at once, but the page stays
// until phone-smsd has it: once the user is back on the list, a message from
// the range meets the block. Refused, it leaves the list and the page keeps
// what was typed. Before, the page went first, and a message from the range
// sent right after could reach phone-smsd before block.set and be notified
// (the device selftest's block list case on r133).
func TestBlockNumberLeftOnceKept(t *testing.T) {
	r := newBackupPagesRig(t)
	r.onApp(func() { r.p.push(r.p.blockingScreen()) })
	r.act(sdk.ActionEvent{Screen: "blocking", Action: "block-add"})
	r.wait("the number's page", func() bool { return r.top() == "block-add" })
	save := sdk.ActionEvent{Screen: "block-add", Node: "number", Action: "block-save", Fields: map[string]string{"number": "1066*"}}
	listed := func() bool { return node(r.screens["blocking"], "blocked:1066*").Title == "Numbers starting with 1066" }
	asked := func() ui.Msg {
		t.Helper()
		m, _ := r.next(ui.CapBlockSet)
		var args ui.BlockSetArgs
		if err := json.Unmarshal(m.Args, &args); err != nil || args.Number != "1066*" || !args.On {
			t.Fatalf("block.set %s", m.Args)
		}
		return m
	}

	r.act(save)
	m := asked()
	r.wait("listed while phone-smsd takes it, its page kept", func() bool { return listed() && r.top() == "block-add" })
	r.answer(m, nil, "phone-smsd unavailable")
	m, _ = r.next(ui.CapBlockList)
	r.answer(m, ui.BlockList{}, "")
	r.wait("refused: off the list, its page kept", func() bool {
		return len(r.toasts) == 1 && r.top() == "block-add" && len(r.screens["blocking"].Body) > 0 && !listed()
	})

	r.act(save)
	m = asked()
	r.wait("listed again, its page kept", func() bool { return listed() && r.top() == "block-add" })
	r.answer(m, ui.BlockList{Numbers: []string{"1066*"}}, "")
	r.wait("kept: back on the list", func() bool { return r.top() == "blocking" && listed() })
}

// Wi-Fi opens on the state last known, turning while the daemons answer.
func TestWifiOpensFirst(t *testing.T) {
	f := newShownFirst(t)
	f.do(func() { f.p.wifi = ui.WifiState{Backend: "iwd", Enabled: true} })
	f.do(func() { f.p.action(sdk.ActionEvent{Screen: "root", Node: "wifi", Action: ui.ActionOpen}) })
	state := f.req(ui.CapWifiState)
	f.shows("wifi", "power", onOff(true), "before the daemons answer")
	f.answer(state, ui.WifiState{Backend: "iwd"}, "")
	f.answer(f.req(ui.CapBTState), ui.BTState{}, "")
	f.answer(f.req(ui.CapRadioState), ui.RadioState{}, "")
	f.answer(f.req(ui.CapHotspotState), ui.HotspotState{}, "")
	end := time.After(2 * time.Second)
	for {
		select {
		case s := <-f.pages:
			if s.ID == "wifi" && !s.Busy && switchState(s.Body[0]) == onOff(false) {
				return
			}
		case <-end:
			t.Fatal("the page does not show the daemons' answer")
		}
	}
}

// Wi-Fi or Bluetooth opened before the daemons first answered (Settings
// just started) has its switch at once, from the system's word that the
// device has the radio: OK pressed at once switches the radio, from the
// state that comes (chain d105's selftest, 2026-11-28: the page was empty,
// and the press went to nothing).
func TestRadioPressedBeforeState(t *testing.T) {
	for _, page := range []string{"wifi", "bt"} {
		t.Run(page, func(t *testing.T) {
			f := newShownFirst(t)
			f.started(`{"radios": {"wifi": true, "bluetooth": true}}`)
			f.do(func() { f.p.action(sdk.ActionEvent{Screen: "root", Node: page, Action: ui.ActionOpen}) })
			state := f.req(ui.CapWifiState)
			f.row(page, "power", "before the daemons answer")
			f.do(func() { f.p.action(sdk.ActionEvent{Screen: page, Node: "power", Action: "toggle"}) })
			f.answer(state, ui.WifiState{Backend: "iwd", Enabled: true}, "")
			f.answer(f.req(ui.CapBTState), ui.BTState{Backend: "bluez", Enabled: true}, "")
			f.answer(f.req(ui.CapRadioState), ui.RadioState{}, "")
			set := f.req(map[string]string{"wifi": ui.CapWifiSet, "bt": ui.CapBTSet}[page])
			var args struct{ Enabled *bool }
			if err := json.Unmarshal(set.Args, &args); err != nil || args.Enabled == nil || *args.Enabled {
				t.Fatalf("the press before the state: %s %s, want it switched off", set.Cap, set.Args)
			}
			f.shows(page, "power", onOff(false), "once the state came")
		})
	}
}

// Pressed twice before the state came, the radio stays as it is: the
// second press takes the first back, as it does once the state is known.
func TestRadioPressedTwiceBeforeState(t *testing.T) {
	f := newShownFirst(t)
	f.started(`{"radios": {"wifi": true, "bluetooth": true}}`)
	f.do(func() { f.p.action(sdk.ActionEvent{Screen: "root", Node: "wifi", Action: ui.ActionOpen}) })
	state := f.req(ui.CapWifiState)
	f.row("wifi", "power", "before the daemons answer")
	for range 2 {
		f.do(func() { f.p.action(sdk.ActionEvent{Screen: "wifi", Node: "power", Action: "toggle"}) })
	}
	f.answer(state, ui.WifiState{Backend: "iwd", Enabled: true}, "")
	f.answer(f.req(ui.CapBTState), ui.BTState{}, "")
	f.answer(f.req(ui.CapRadioState), ui.RadioState{}, "")
	for m := range f.reqs {
		if m.Cap == ui.CapWifiSet {
			t.Fatalf("pressed twice: %s %s", m.Cap, m.Args)
		}
		if m.Cap == ui.CapHotspotState {
			f.answer(m, ui.HotspotState{}, "")
			break
		}
	}
	f.shows("wifi", "power", onOff(true), "once the state came")
}

// On a device without the radio the page says so at once, and never shows
// a switch that would go again.
func TestNoRadioSaysSoAtOnce(t *testing.T) {
	for page, text := range map[string]string{"wifi": "This device has no Wi-Fi", "bt": "This device has no Bluetooth"} {
		t.Run(page, func(t *testing.T) {
			f := newShownFirst(t)
			f.started(`{"radios": {"wifi": false, "bluetooth": false}}`)
			f.do(func() { f.p.action(sdk.ActionEvent{Screen: "root", Node: page, Action: ui.ActionOpen}) })
			state := f.req(ui.CapWifiState)
			f.says(page, text, "before the daemons answer")
			f.answer(state, ui.WifiState{}, "")
			f.answer(f.req(ui.CapBTState), ui.BTState{}, "")
			f.answer(f.req(ui.CapRadioState), ui.RadioState{}, "")
			f.answer(f.req(ui.CapHotspotState), ui.HotspotState{}, "")
			end := time.After(2 * time.Second)
			for {
				select {
				case s := <-f.pages:
					for _, n := range s.Body {
						if s.ID == page && n.ID == "power" {
							t.Fatalf("a device without the radio shows its switch: %+v", s)
						}
					}
					if s.ID == page && !s.Busy {
						return
					}
				case <-end:
					t.Fatal("the page does not show the daemons' answer")
				}
			}
		})
	}
}

// Airplane mode shows on while the radios go off.
func TestAirplaneShownFirst(t *testing.T) {
	f := newShownFirst(t)
	f.do(func() {
		g, _ := f.p.groupScreen(groupPrefix + "mobile")
		f.p.push(g)
	})
	f.do(func() {
		f.p.action(sdk.ActionEvent{Screen: groupPrefix + "mobile", Node: "airplane", Action: "toggle"})
	})
	set := f.req(ui.CapRadioSet)
	f.shows(groupPrefix+"mobile", "airplane", onOff(true), "before the answer")
	f.answer(set, nil, "the modem did not answer")
	f.answer(f.req(ui.CapRadioState), ui.RadioState{}, "")
	f.toast()
	f.answer(f.req(ui.CapWifiState), ui.WifiState{}, "")
	f.answer(f.req(ui.CapBTState), ui.BTState{}, "")
	f.answer(f.req(ui.CapRadioState), ui.RadioState{}, "")
	f.shows(groupPrefix+"mobile", "airplane", onOff(false), "after the refusal")
}
