package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/phonenum"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// callRig is a Shell with a stand-in dialer (its messages kept in out, its
// pages set by the test) and a stand-in telephonyd that records requests,
// refuses a dial of a number in refuse with those words, every hang-up with
// hangupErr's and, with answer set, answers a dial with what the test sends
// there when it does.
type callRig struct {
	t         *testing.T
	c         *Core
	dialer    *App
	mu        sync.Mutex
	asked     []string
	refuse    map[string]string
	hangupErr string
	answer    chan any
}

func newCallRig(t *testing.T) *callRig {
	r := &callRig{t: t, c: loopCore(t, t.TempDir())}
	_, err := wire.ServeHub(filepath.Join(r.c.cfg.RunDir, svc.TelephonydSock), func(method string, params json.RawMessage) (any, error) {
		r.mu.Lock()
		r.asked = append(r.asked, method+" "+string(params))
		answer := r.answer
		r.mu.Unlock()
		if method == svc.TelDial && answer != nil {
			return <-answer, nil
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if method == svc.TelStatus {
			return telStatus{Registered: true, Operator: "Kario Mobile", Sim: "ready", Radio: true}, nil
		}
		var dial ui.DialArgs
		if method == svc.TelDial && json.Unmarshal(params, &dial) == nil && r.refuse[dial.Number] != "" {
			return nil, errors.New(r.refuse[dial.Number])
		}
		if method == svc.TelHangup && r.hangupErr != "" {
			return nil, errors.New(r.hangupErr)
		}
		return map[string]bool{"ok": true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r.dialer = &App{M: &Manifest{ID: appDialer, Name: "Phone", Icon: "P", Permissions: []string{ui.PermPhone}}, running: true, ready: true,
		out: make(chan outbound, appOutQueue)}
	r.loop(func() {
		r.c.apps = append(r.c.apps, r.dialer)
		r.dialer.stack = []*View{newView(ui.Screen{ID: "main"}), newView(callScreen())}
	})
	return r
}

// callScreen is the dialer's call screen as far as the system reads it.
func callScreen() ui.Screen {
	return ui.Screen{ID: "call", Right: ui.ActionHide, Actions: []ui.Action{{ID: ui.ActionHangup, Label: "Hang up"}, {ID: ui.ActionHide, Label: "Minimize"}},
		Body: []ui.Node{{Kind: ui.KindButton, ID: "hangup", Text: "Hang up", Actions: []ui.Action{{ID: ui.ActionHangup, Primary: true}}}}}
}

func (r *callRig) loop(f func()) {
	r.t.Helper()
	_ = r.c.onLoop(func() error { f(); return nil })
}

// handled stands for the dialer's answer to what it was sent: the keys
// after it are no longer held (input.go).
func (r *callRig) handled() {
	r.dialer.input, r.dialer.ping.sent = inputBarrier{}, time.Time{}
}

// sent drains what the dialer was sent and returns its events' values.
func (r *callRig) sent() []string {
	defer r.handled()
	var out []string
	for {
		select {
		case o := <-r.dialer.out:
			if o.m.T == ui.MsgEvent {
				out = append(out, o.m.Event+" "+o.m.Value)
			}
		default:
			return out
		}
	}
}

// actions drains what the dialer was sent and returns its actions, each
// as "<screen> <action>".
func (r *callRig) actions() []string {
	defer r.handled()
	var out []string
	for {
		select {
		case o := <-r.dialer.out:
			if o.m.T == ui.MsgAction {
				out = append(out, o.m.ScreenID+" "+o.m.Action)
			}
		default:
			return out
		}
	}
}

// waitAsked waits until telephonyd was asked something starting so.
func (r *callRig) waitAsked(prefix string) {
	r.t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		r.mu.Lock()
		for _, a := range r.asked {
			if strings.HasPrefix(a, prefix) {
				r.mu.Unlock()
				return
			}
		}
		r.mu.Unlock()
	}
	r.t.Fatalf("telephonyd was not asked %q: %q", prefix, r.asked)
}

// takenOn waits until the Shell took the rig's telephonyd on and told it
// the region, then forgets what it was asked. The Shell dials the socket
// on its own (startTelephony: at once, or half a second later) and the
// status it gets sets c.tel: a test that sets c.tel itself or counts what
// telephonyd was asked starts after it. The Shell's other subscription
// (watchNetwork) and the switches it syncs may still ask theirs.
func (r *callRig) takenOn() {
	r.t.Helper()
	until(r.t, r.c, "the telephony subscription", func() bool { return r.c.tel != nil })
	r.waitAsked(svc.TelRegionSet + " ")
	r.mu.Lock()
	r.asked = nil
	r.mu.Unlock()
}

func call(id, state string, connectedAgo time.Duration) ui.TelCall {
	c := ui.TelCall{ID: id, Number: "152", Dir: "out", State: state}
	if connectedAgo > 0 {
		c.Connected = time.Now().Add(-connectedAgo).Unix()
	}
	return c
}

// Back on the call screen puts the call in the background: the page stays
// the dialer's top page, the status bar shows the call with its time, the
// standby screen and the command palette say how to get back, the
// notification centre lists it; the call key brings it back, and the
// right soft key hides it again.
func TestCallScreenToBackgroundAndBack(t *testing.T) {
	r := newCallRig(t)
	c := r.c
	r.loop(func() {
		c.cells = map[string]ui.TelCall{"c1": call("c1", "active", 65*time.Second)}
		c.setForeground(r.dialer)
		if mid, _ := c.statusMid(); mid != "" || !c.cellOnScreen() {
			t.Errorf("on the call screen: status %q, on screen %v", mid, c.cellOnScreen())
		}
		c.Key(Named(KeyEsc))
		if c.fg != nil || r.dialer.top().S.ID != "call" {
			t.Fatalf("after Back: foreground %v, the dialer's top %q", c.fg, r.dialer.top().S.ID)
		}
		if mid, kind := c.statusMid(); !strings.HasPrefix(mid, "● ") || !strings.Contains(mid, "01:0") || kind != "call" {
			t.Errorf("status bar away from the call: %q %q", mid, kind)
		}
		if h := c.idleHint(); !strings.Contains(h, tr.T("Call key: back to the call")) {
			t.Errorf("standby hint %q", h)
		}
		var back bool
		for _, e := range c.globalEntries() {
			back = back || e.label == tr.T("Back to call")
		}
		if !back {
			t.Error("the command palette has no way back to the call")
		}
		s := c.systemScreen("sys.notifs")
		if len(s.Body) == 0 || s.Body[0].ID != "call:c1" || s.Body[0].PrimaryAction() == nil {
			t.Errorf("notification centre: %+v", s.Body)
		}
		r.sent()
		c.Key(Named(KeyCall))
		if c.fg != r.dialer {
			t.Fatalf("call key: foreground %v", c.fg)
		}
		if got := r.sent(); len(got) == 0 || got[len(got)-1] != ui.EventOpen+" call:c1" {
			t.Errorf("call key: the dialer was sent %q", got)
		}
		if mid, _ := c.statusMid(); mid != "" {
			t.Errorf("back on the call screen the status bar says %q", mid)
		}
		c.Key(Named(KeyF2))
		if c.fg != nil {
			t.Errorf("right soft key: foreground %v", c.fg)
		}
		// From the notification centre's row.
		c.openSystem("sys.notifs")
		top := c.sys.top()
		top.focus = "call:c1"
		c.Key(Named(KeyEnter))
		if c.fg != r.dialer {
			t.Errorf("notification centre row: foreground %v", c.fg)
		}
	})
}

// Hidden, the call screen gives way to what was in front before it.
func TestHideReturnsToTheAppBefore(t *testing.T) {
	r := newCallRig(t)
	c := r.c
	music := &App{M: &Manifest{ID: "com.test.music", Name: "Music"}, running: true}
	r.loop(func() {
		c.apps = append(c.apps, music)
		c.cells = map[string]ui.TelCall{"c1": call("c1", "active", time.Second)}
		c.setForeground(music)
		c.returnToCall()
		if c.fg != r.dialer {
			t.Fatalf("back to the call: foreground %v", c.fg)
		}
		r.handled()
		c.Key(Named(KeyEsc))
		if c.fg != music {
			t.Errorf("Back: foreground %v, want the music app", c.fg)
		}
	})
}

// The end key ends the call wherever the phone is, not only on its screen.
func TestEndKeyHangsUpAway(t *testing.T) {
	r := newCallRig(t)
	c := r.c
	r.loop(func() {
		c.cells = map[string]ui.TelCall{"c1": call("c1", "held", time.Minute), "c2": call("c2", "active", time.Second)}
		c.GoHome()
		c.Key(Named(KeyF4))
	})
	r.waitAsked(svc.TelHangup + ` {"call_id":"c2"}`)
}

// A dial hung up on the call screen before telephonyd answered it is over
// for the user: the dialer shows its main page and that the call ended, and
// hangs the call up once the answer brings its id. telephonyd's word on that
// call comes before the answer, or after it, before the dialer's hang-up: the
// end key pressed meanwhile goes to the standby screen, and the status bar
// and the system's toasts know no such call. It used to hang that call up
// again and stay: r115's e2e part phone saw the dialer in front after two
// presses. A dial left to go on (Back) still ends by the end key.
func TestEndKeyAfterAHungUpDial(t *testing.T) {
	for _, tc := range []struct {
		name               string
		hungUp, eventFirst bool
	}{
		{"hung up, telephonyd's word first", true, true},
		{"hung up, the answer first", true, false},
		{"left to go on", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCallRig(t)
			c := r.c
			answer, replied := make(chan any), make(chan error, 1)
			r.mu.Lock()
			r.answer = answer
			r.mu.Unlock()
			dialing := call("c7", "dialing", 0)
			r.loop(func() {
				c.setForeground(r.dialer)
				c.broker.dispatchPhone(r.dialer, req(ui.CapTelDial, ui.DialArgs{Number: "152"}), func(_ any, err error) { replied <- err })
			})
			r.waitAsked(svc.TelDial)
			answered := func() {
				t.Helper()
				answer <- map[string]string{"call_id": "c7"}
				select {
				case err := <-replied:
					if err != nil {
						t.Fatalf("the dial: %v", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("the dial had no answer")
				}
			}
			r.loop(func() {
				if tc.hungUp {
					c.Key(Named(KeyF4))
					r.sent()
					r.dialer.stack = r.dialer.stack[:1]
				} else {
					c.Key(Named(KeyEsc))
				}
			})
			if tc.eventFirst {
				r.loop(func() { c.cellCall(dialing) })
			} else {
				answered()
				r.loop(func() { c.cellCall(dialing) })
			}
			if tc.hungUp {
				r.loop(func() {
					c.Key(Named(KeyF4))
					if c.fg != nil {
						t.Errorf("the end key after the hang-up: foreground %v, want the standby screen", c.fg.M.ID)
					}
					if mid, _ := c.statusMid(); mid != "" {
						t.Errorf("status bar after the hang-up: %q", mid)
					}
				})
			}
			if tc.eventFirst {
				answered()
			}
			r.loop(func() {
				c.GoHome()
				c.toast = nil
				c.Key(Named(KeyF4))
			})
			if !tc.hungUp {
				r.waitAsked(svc.TelHangup + ` {"call_id":"c7"}`)
			}
			r.loop(func() {
				ended := dialing
				ended.State, ended.Reason, ended.Ended = "ended", "hangup", time.Now().Unix()
				c.cellCall(ended)
				if tc.hungUp && c.toast != nil {
					t.Errorf("the dialer said the call ended; the system says %q too", c.toast.body)
				}
				if !tc.hungUp && c.toast == nil {
					t.Error("a call ended away from its screen: the system said nothing")
				}
				c.cellCall(call("c7", "active", time.Second))
				if mid, kind := c.statusMid(); kind != "call" {
					t.Errorf("a later call with the dial's id: status bar %q", mid)
				}
			})
			r.mu.Lock()
			defer r.mu.Unlock()
			for _, a := range r.asked {
				if tc.hungUp && strings.HasPrefix(a, svc.TelHangup) {
					t.Errorf("the system hung up the dial the dialer drops: %s", a)
				}
			}
		})
	}
}

// The end key pressed again while the call it hung up is still ending (the
// dialer, or the system away from the call screen, asked telephonyd, which
// has not said the call ended) goes to the standby screen, without asking
// for a second hang-up, and the call's end leaves it there; a refused
// hang-up leaves a live call, which the end key hangs up again. It used to
// go to the call screen's hang-up once more and stay, and the dialer's main
// page came to the front when the call ended: the selftest case of an
// emergency number beside two calls failed so on CI, its wait for the end
// of the last call matching the toast of the call before.
func TestEndKeyWhileTheCallEnds(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		away, ended, refused bool
	}{
		{name: "on the call screen"},
		{name: "on the call screen, telephonyd's word first", ended: true},
		{name: "away from the call screen", away: true},
		{name: "refused", refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCallRig(t)
			c := r.c
			r.takenOn()
			r.mu.Lock()
			if tc.refused {
				r.hangupErr = "no such call"
			}
			r.mu.Unlock()
			music := &App{M: &Manifest{ID: "com.test.music", Name: "Music"}, running: true}
			replied := make(chan error, 1)
			r.loop(func() {
				c.apps = append(c.apps, music)
				c.cells = map[string]ui.TelCall{"c1": call("c1", "active", time.Second)}
				if tc.away {
					c.setForeground(music)
					c.Key(Named(KeyF4))
					return
				}
				c.setForeground(r.dialer)
				c.broker.dispatchPhone(r.dialer, req(ui.CapTelHangup, ui.CallIDArgs{CallID: "c1"}), func(_ any, err error) { replied <- err })
			})
			r.waitAsked(svc.TelHangup + ` {"call_id":"c1"}`)
			if !tc.away {
				select {
				case err := <-replied:
					if (err != nil) != tc.refused {
						t.Fatalf("the hang-up: %v", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("the hang-up had no answer")
				}
			}
			ended := call("c1", "ended", 0)
			ended.Reason, ended.Ended = "hangup", time.Now().Unix()
			end := func() {
				c.cellCall(ended)
				r.sent()
				r.dialer.stack = r.dialer.stack[:1]
			}
			r.loop(func() {
				if tc.ended {
					end()
				}
				r.handled()
				c.Key(Named(KeyF4))
				if tc.refused {
					if c.fg != r.dialer {
						t.Errorf("the end key after a refused hang-up: foreground %v, want the call screen", c.fg)
					}
					return
				}
				if c.fg != nil {
					t.Errorf("the end key while the call ends: foreground %v, want the standby screen", c.fg.M.ID)
				}
				if !tc.ended {
					end()
				}
				if top := c.sys.top(); c.fg != nil || top == nil || top.S.ID != "sys.idle" {
					t.Errorf("after the call ended: foreground %v, the system's top %v", c.fg, top)
				}
			})
			r.mu.Lock()
			defer r.mu.Unlock()
			n := 0
			for _, a := range r.asked {
				if strings.HasPrefix(a, svc.TelHangup) {
					n++
				}
			}
			if n != 1 {
				t.Errorf("telephonyd was asked to hang up %d times: %q", n, r.asked)
			}
		})
	}
}

// The end key pressed as the last call ends, once telephonyd said so but
// before the dialer's call page gave way to its main page, goes to the
// standby screen: the page left up has no call to hang up. It used to go
// to that page's hang-up, which the dialer drops without a call, and stay,
// the dialer's main page in front once it came: the selftest case of an
// emergency number beside two calls failed so on QEMU (r125), its end key
// coming 40 ms after the one that hung up the last call. The page of a
// call still up (one of two ended), or of a dial telephonyd answered
// before its word on the call came, still hangs up.
func TestEndKeyAsTheLastCallEnds(t *testing.T) {
	ended := func(id, reason string) ui.TelCall {
		e := call(id, "ended", 2*time.Second)
		e.Reason, e.Ended = reason, time.Now().Unix()
		return e
	}
	for _, tc := range []struct {
		name    string
		standby bool // the end key goes to the standby screen, not to the page's hang-up
		hangUps int  // the hang-ups telephonyd was asked for
	}{
		{"hung up on the call screen", true, 1},
		{"the other party hung up", true, 0},
		{"one of two calls ended", false, 0},
		{"a dial answered before telephonyd's word", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCallRig(t)
			c := r.c
			r.takenOn()
			answer, replied := make(chan any, 1), make(chan error, 1)
			r.mu.Lock()
			r.answer = answer
			r.mu.Unlock()
			reply := func(_ any, err error) { replied <- err }
			answered := func(what string) {
				t.Helper()
				select {
				case err := <-replied:
					if err != nil {
						t.Fatalf("%s: %v", what, err)
					}
				case <-time.After(5 * time.Second):
					t.Fatalf("%s had no answer", what)
				}
			}
			r.loop(func() {
				c.cells = map[string]ui.TelCall{"c1": call("c1", "active", 2*time.Second)}
				c.setForeground(r.dialer)
			})
			switch tc.name {
			case "hung up on the call screen":
				// The first end key is the page's hang-up: the dialer asks
				// telephonyd, then answers the ping after the action.
				r.loop(func() {
					c.Key(Named(KeyF4))
					c.broker.dispatchPhone(r.dialer, req(ui.CapTelHangup, ui.CallIDArgs{CallID: "c1"}), reply)
					if got := r.actions(); !slices.Equal(got, []string{"call " + ui.ActionHangup}) {
						t.Errorf("the first end key: the dialer was sent %q", got)
					}
				})
				answered("the hang-up")
				r.loop(func() { c.cellCall(ended("c1", "hangup")) })
			case "the other party hung up":
				r.loop(func() { c.cellCall(ended("c1", "remote")) })
			case "one of two calls ended":
				r.loop(func() {
					c.cells["c2"] = call("c2", "held", time.Minute)
					c.cellCall(ended("c1", "remote"))
				})
			case "a dial answered before telephonyd's word":
				page := callScreen()
				r.loop(func() {
					c.cellCall(ended("c1", "remote"))
					c.appMsg(r.dialer, ui.Msg{T: ui.MsgReset, Screen: &ui.Screen{ID: "main"}})
					c.appMsg(r.dialer, ui.Msg{T: ui.MsgPush, Screen: &page})
					c.broker.dispatchPhone(r.dialer, req(ui.CapTelDial, ui.DialArgs{Number: "10086"}), reply)
				})
				r.waitAsked(svc.TelDial)
				answer <- map[string]string{"call_id": "c2"}
				answered("the dial")
			}
			r.loop(func() {
				fg := func() string {
					if c.fg == nil {
						return "the system"
					}
					return c.fg.M.ID
				}
				r.sent()
				c.Key(Named(KeyF4))
				got := r.actions()
				if !tc.standby {
					if c.fg != r.dialer || !slices.Equal(got, []string{"call " + ui.ActionHangup}) {
						t.Errorf("the end key on the call page: foreground %s, the dialer was sent %q; want its hang-up", fg(), got)
					}
					return
				}
				if c.fg != nil || len(got) > 0 {
					t.Errorf("the end key as the last call ends: foreground %s, the dialer was sent %q; want the standby screen", fg(), got)
				}
				c.appMsg(r.dialer, ui.Msg{T: ui.MsgReset, Screen: &ui.Screen{ID: "main"}})
				if top := c.sys.top(); c.fg != nil || top == nil || top.S.ID != "sys.idle" {
					t.Errorf("after the dialer's main page came: foreground %s, want the standby screen", fg())
				}
			})
			r.mu.Lock()
			defer r.mu.Unlock()
			n := 0
			for _, a := range r.asked {
				if strings.HasPrefix(a, svc.TelHangup) {
					n++
				}
			}
			if n != tc.hangUps {
				t.Errorf("telephonyd was asked to hang up %d times, want %d: %q", n, tc.hangUps, r.asked)
			}
		})
	}
}

// Digits on the standby screen during a call open a second call's number
// page in the dialer, unless no second call can go out: then the phone says
// why and how to get back.
func TestDigitsDuringACall(t *testing.T) {
	r := newCallRig(t)
	c := r.c
	r.loop(func() {
		for _, tc := range []struct {
			cells map[string]ui.TelCall
			want  string
		}{
			{map[string]ui.TelCall{"c1": call("c1", "alerting", 0)}, tr.T("The call is still connecting")},
			{map[string]ui.TelCall{"c1": call("c1", "held", time.Minute), "c2": call("c2", "active", time.Second)}, tr.T("Two calls already")},
			{map[string]ui.TelCall{"c1": {ID: "c1", Number: "112", State: "active", Emergency: true, Connected: time.Now().Unix()}}, tr.T("An emergency call is in progress")},
		} {
			c.cells = tc.cells
			c.GoHome()
			c.toast = nil
			c.Key(Runes("5"))
			if c.fg != nil || c.toast == nil || c.toast.body != c.callBlockedHint(tc.want) {
				t.Errorf("%v: foreground %v, toast %+v, want %q", tc.cells, c.fg, c.toast, c.callBlockedHint(tc.want))
			}
		}
		c.cells = map[string]ui.TelCall{"c1": call("c1", "active", time.Second)}
		c.GoHome()
		r.sent()
		c.Key(Runes("5"))
		if got := r.sent(); c.fg != r.dialer || len(got) == 0 || got[0] != ui.EventOpen+" dial:5" {
			t.Errorf("a second call: foreground %v, the dialer was sent %q", c.fg, got)
		}
	})
}

// An app's dial during a call the network cannot add to says why.
func TestDialRefusedBesideACall(t *testing.T) {
	r := newCallRig(t)
	c := r.c
	var a answer
	r.loop(func() {
		c.cells = map[string]ui.TelCall{"c1": call("c1", "dialing", 0)}
		c.broker.dispatchPhone(r.dialer, req(ui.CapTelDial, ui.DialArgs{Number: "10086"}), a.reply)
	})
	if a.err == nil || a.err.Error() != tr.T("%s: press Call to go back to the call", tr.T("The call is still connecting")) {
		t.Fatalf("dial while a call connects: %v", a.err)
	}
}

// An emergency number goes out whatever calls are up but an emergency call
// (telephonyd ends those in its way, docs/04): an app's dial of one, the
// country's too, goes to telephonyd, and on the standby screen digits an
// emergency number begins with open the dialer.
func TestEmergencyNumberBesideCalls(t *testing.T) {
	r := newCallRig(t)
	c := r.c
	r.takenOn()
	answer := make(chan any, 1)
	r.mu.Lock()
	r.answer = answer
	r.mu.Unlock()
	dial := func(number string) error {
		got := make(chan error, 1)
		r.loop(func() {
			c.broker.dispatchPhone(r.dialer, req(ui.CapTelDial, ui.DialArgs{Number: number}), func(_ any, err error) { got <- err })
		})
		return <-got
	}
	ringing := ui.TelCall{ID: "c3", Number: "139", Dir: "in", State: "incoming"}
	for _, cells := range []map[string]ui.TelCall{
		{"c1": call("c1", "alerting", 0)},
		{"c1": call("c1", "active", time.Second), "c3": ringing},
		{"c1": call("c1", "held", time.Minute), "c2": call("c2", "active", time.Second)},
	} {
		r.loop(func() {
			c.cells = cells
			c.tel.Emergency = sosChina
		})
		for _, number := range []string{"112", "120"} {
			r.mu.Lock()
			r.asked = nil
			r.mu.Unlock()
			select {
			case answer <- map[string]string{"call_id": "c9"}:
			default:
			}
			if err := dial(number); err != nil {
				t.Errorf("%v: %s refused: %v", cells, number, err)
			}
			r.waitAsked(svc.TelDial + ` {"number":"` + number + `"}`)
		}
	}
	sos := map[string]ui.TelCall{"c1": {ID: "c1", Number: "112", Dir: "out", State: "alerting", Emergency: true}}
	inProgress := c.callBlockedHint(tr.T("An emergency call is in progress"))
	r.loop(func() { c.cells = sos })
	if err := dial("911"); err == nil || err.Error() != inProgress {
		t.Errorf("911 beside an emergency call: %v", err)
	}

	r.loop(func() {
		c.cells = map[string]ui.TelCall{"c1": call("c1", "held", time.Minute), "c2": call("c2", "active", time.Second)}
		c.GoHome()
		r.sent()
		c.toast = nil
		c.Key(Runes("1"))
		if got := r.sent(); c.fg != r.dialer || len(got) == 0 || got[0] != ui.EventOpen+" dial:1" || c.toast != nil {
			t.Errorf("1 beside two calls: foreground %v, the dialer was sent %q, toast %+v", c.fg, got, c.toast)
		}
		c.cells = sos
		c.GoHome()
		c.toast = nil
		c.Key(Runes("1"))
		if c.fg != nil || c.toast == nil || c.toast.body != inProgress {
			t.Errorf("1 beside an emergency call: foreground %v, toast %+v", c.fg, c.toast)
		}
	})
}

// Digits on the standby screen just after the user hung up a call, before
// telephonyd says it ended, open the dialer as if it were gone, and the
// dialer's dial goes to telephonyd: the hang-up is asked before it, on the
// Shell's one connection there. An emergency call hung up too (with the
// end key away from the call screen as well), a call still ringing out,
// a second call's dial cut before its answer (the dialer hangs its call up
// once it has it, before any dial of its own after), the connected one of
// two. CI run kario-122 typed 152 290 ms after the end key on an emergency
// call, and telephonyd's word on its end came 23 ms after OK: each digit
// said an emergency call was in progress and went nowhere, and OK opened
// the menu. A hang-up telephonyd refuses leaves the call in the way.
func TestDigitsAsTheCallEnds(t *testing.T) {
	sos := ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: "active", Emergency: true, Connected: time.Now().Unix()}
	for _, tc := range []struct {
		name               string
		cells              map[string]ui.TelCall
		hungUp             string
		away, cut, refused bool
	}{
		{name: "an emergency call", cells: map[string]ui.TelCall{"c1": sos}, hungUp: "c1"},
		{name: "an emergency call, the end key away from it", cells: map[string]ui.TelCall{"c1": sos}, hungUp: "c1", away: true},
		{name: "a call still ringing out", cells: map[string]ui.TelCall{"c1": call("c1", "alerting", 0)}, hungUp: "c1"},
		{name: "a second call's dial cut before its answer", cells: map[string]ui.TelCall{"c1": call("c1", "active", time.Minute), "c2": call("c2", "dialing", 0)}, hungUp: "c2", cut: true},
		{name: "the connected one of two", cells: map[string]ui.TelCall{"c1": call("c1", "held", time.Minute), "c2": call("c2", "active", time.Second)}, hungUp: "c2"},
		{name: "an emergency call, the hang-up refused", cells: map[string]ui.TelCall{"c1": sos}, hungUp: "c1", refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCallRig(t)
			c := r.c
			r.takenOn()
			r.mu.Lock()
			if tc.refused {
				r.hangupErr = "no such call"
			}
			r.answer = make(chan any, 1)
			r.answer <- map[string]string{"call_id": "c9"}
			r.mu.Unlock()
			music := &App{M: &Manifest{ID: "com.test.music", Name: "Music"}, running: true}
			replied := make(chan error, 1)
			r.loop(func() {
				c.apps = append(c.apps, music)
				c.cells = tc.cells
				switch {
				case tc.cut:
					c.cutCell(tc.hungUp)
				case tc.away:
					c.setForeground(music)
					c.Key(Named(KeyF4))
				default:
					c.setForeground(r.dialer)
					c.broker.dispatchPhone(r.dialer, req(ui.CapTelHangup, ui.CallIDArgs{CallID: tc.hungUp}), func(_ any, err error) { replied <- err })
				}
			})
			if !tc.cut {
				r.waitAsked(svc.TelHangup + ` {"call_id":"` + tc.hungUp + `"}`)
			}
			if !tc.away && !tc.cut {
				select {
				case err := <-replied:
					if (err != nil) != tc.refused {
						t.Fatalf("the hang-up: %v", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("the hang-up had no answer")
				}
			}
			inTheWay := c.callBlockedHint(tr.T("An emergency call is in progress"))
			r.loop(func() {
				for _, digit := range []string{"1", "5"} {
					c.GoHome()
					r.sent()
					c.toast = nil
					c.Key(Runes(digit))
					got := r.sent()
					if tc.refused {
						if c.fg != nil || c.toast == nil || c.toast.body != inTheWay {
							t.Errorf("%s after a refused hang-up: foreground %v, toast %+v, want %q", digit, c.fg, c.toast, inTheWay)
						}
						continue
					}
					if c.fg != r.dialer || len(got) == 0 || got[0] != ui.EventOpen+" dial:"+digit || c.toast != nil {
						t.Errorf("%s as the call ends: foreground %v, the dialer was sent %q, toast %+v", digit, c.fg, got, c.toast)
					}
				}
			})
			dialled := make(chan error, 1)
			r.loop(func() {
				c.broker.dispatchPhone(r.dialer, req(ui.CapTelDial, ui.DialArgs{Number: "152"}), func(_ any, err error) { dialled <- err })
			})
			select {
			case err := <-dialled:
				if tc.refused && (err == nil || err.Error() != inTheWay) {
					t.Errorf("152 dialled after a refused hang-up: %v, want %q", err, inTheWay)
				}
				if !tc.refused && err != nil {
					t.Errorf("152 dialled as the call ends: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the dial of 152 had no answer")
			}
			if !tc.refused {
				r.waitAsked(svc.TelDial + ` {"number":"152"}`)
			}
		})
	}
}

// Just after the user hung up a call, before telephonyd says it ended, the
// standby screen, the lock screen, the menu and the notification centre no
// longer offer to go back to it, as digits there no longer count it (cellBlocked):
// hung up on the call screen, with the end key away from it, or a dial cut
// before its answer. The other of two calls is still offered, and a hang-up
// telephonyd refuses offers the call again.
func TestStandbyHintsAsTheCallEnds(t *testing.T) {
	for _, tc := range []struct {
		name               string
		cells              map[string]ui.TelCall
		hungUp, left       string
		away, cut, refused bool
	}{
		{name: "the only call", cells: map[string]ui.TelCall{"c1": call("c1", "active", time.Minute)}, hungUp: "c1"},
		{name: "the only call, the end key away from it", cells: map[string]ui.TelCall{"c1": call("c1", "active", time.Minute)}, hungUp: "c1", away: true},
		{name: "a call still ringing out", cells: map[string]ui.TelCall{"c1": call("c1", "alerting", 0)}, hungUp: "c1"},
		{name: "a dial cut before its answer", cells: map[string]ui.TelCall{"c1": call("c1", "dialing", 0)}, hungUp: "c1", cut: true},
		{name: "the connected one of two", cells: map[string]ui.TelCall{"c1": call("c1", "held", time.Minute), "c2": call("c2", "active", time.Second)}, hungUp: "c2", left: "c1"},
		{name: "the hang-up refused", cells: map[string]ui.TelCall{"c1": call("c1", "active", time.Minute)}, hungUp: "c1", left: "c1", refused: true},
		{name: "the hang-up refused, the end key away from it", cells: map[string]ui.TelCall{"c1": call("c1", "active", time.Minute)}, hungUp: "c1", left: "c1", away: true, refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCallRig(t)
			c := r.c
			r.takenOn()
			if tc.refused {
				r.mu.Lock()
				r.hangupErr = "no such call"
				r.mu.Unlock()
			}
			music := &App{M: &Manifest{ID: "com.test.music", Name: "Music"}, running: true}
			replied := make(chan error, 1)
			r.loop(func() {
				c.apps = append(c.apps, music)
				c.cells = tc.cells
				switch {
				case tc.cut:
					c.cutCell(tc.hungUp)
				case tc.away:
					c.setForeground(music)
					c.Key(Named(KeyF4))
				default:
					c.setForeground(r.dialer)
					c.broker.dispatchPhone(r.dialer, req(ui.CapTelHangup, ui.CallIDArgs{CallID: tc.hungUp}), func(_ any, err error) { replied <- err })
				}
			})
			if !tc.cut {
				r.waitAsked(svc.TelHangup + ` {"call_id":"` + tc.hungUp + `"}`)
			}
			switch {
			case tc.away && tc.refused:
				until(t, c, "the refused hang-up", func() bool { return !c.endingCells[tc.hungUp] })
			case !tc.away && !tc.cut:
				select {
				case err := <-replied:
					if (err != nil) != tc.refused {
						t.Fatalf("the hang-up: %v", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("the hang-up had no answer")
				}
			}
			back := tr.T("Call key: back to the call")
			r.loop(func() {
				c.GoHome()
				idle := c.idleHint()
				c.lock.pin = true
				locked := c.lockHint()
				c.lock.pin = false
				var rows []string
				for _, n := range c.cellNotifNodes() {
					rows = append(rows, n.ID)
				}
				inMenu := slices.ContainsFunc(c.globalEntries(), func(e menuEntry) bool { return e.label == tr.T("Back to call") })
				offered := tc.left != ""
				if strings.Contains(idle, back) != offered || strings.Contains(locked, back) != offered || inMenu != offered {
					t.Errorf("standby hint %q, lock screen hint %q, the menu's \"Back to call\" %v; want the way back to the call: %v", idle, locked, inMenu, offered)
				}
				if want := []string{"call:" + tc.left}; offered && !slices.Equal(rows, want) || !offered && len(rows) != 0 {
					t.Errorf("the notification centre's call rows %q; want %q", rows, tc.left)
				}
			})
		})
	}
}

// The system's own hang-ups tell the dialer (ui.EventTelEnding), which then
// counts the call as one hung up on its call screen: the end key on the
// standby screen and in another app, the power key and the lid away from
// the call screen, the notification centre's Hang up. A hang-up telephonyd
// refuses tells it the call is up again. The dialer used to hear nothing
// until the call's end: an emergency call hung up that way still stood in
// the way of its New call page, and the first digit typed on the standby
// screen only brought that call's screen back.
func TestSystemHangUpTellsTheDialer(t *testing.T) {
	speaker := route.Output{ID: route.Speaker, Kind: route.Speaker, Key: route.Speaker, Modem: true}
	earpiece := route.Output{ID: route.Earpiece, Kind: route.Earpiece, Key: route.Earpiece, Modem: true}
	endKey := func(_ *testing.T, c *Core, _ *App) { c.GoHome(); c.Key(Named(KeyF4)) }
	for _, tc := range []struct {
		name    string
		hangUp  func(t *testing.T, c *Core, music *App)
		refused bool
	}{
		{name: "the end key on the standby screen", hangUp: endKey},
		{name: "the end key in another app", hangUp: func(_ *testing.T, c *Core, music *App) { c.setForeground(music); c.Key(Named(KeyF4)) }},
		{name: "the power key", hangUp: func(t *testing.T, c *Core, _ *App) {
			if err := c.settingsSet(ui.SettingPowerEndsCall, 1); err != nil {
				t.Error(err)
			}
			c.GoHome()
			c.PowerKey(false)
		}},
		{name: "the lid", hangUp: func(_ *testing.T, c *Core, _ *App) {
			c.cfg.SKU.Lid = "Lid"
			c.outputs.Outputs = []route.Output{speaker, earpiece}
			c.outputs.ModemCall = route.Earpiece
			c.GoHome()
			c.lidSwitched(true)
		}},
		{name: "the notification centre", hangUp: func(t *testing.T, c *Core, _ *App) {
			c.openSystem("sys.notifs")
			v := c.sys.top()
			i := slices.IndexFunc(v.S.Body, func(n ui.Node) bool { return n.ID == "call:c1" })
			if i < 0 {
				t.Errorf("no row for the call in the notification centre: %+v", v.S.Body)
				return
			}
			c.systemAction(v, &v.S.Body[i], ui.Action{ID: ui.ActionHangup})
		}},
		{name: "the end key, the hang-up refused", hangUp: endKey, refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCallRig(t)
			c := r.c
			r.takenOn()
			if tc.refused {
				r.mu.Lock()
				r.hangupErr = "no such call"
				r.mu.Unlock()
			}
			music := &App{M: &Manifest{ID: "com.test.music", Name: "Music"}, running: true}
			var told []string
			r.loop(func() {
				c.apps = append(c.apps, music)
				c.cells = map[string]ui.TelCall{"c1": {ID: "c1", Number: "112", Dir: "out", State: "active", Emergency: true, Connected: time.Now().Unix()}}
				r.sent()
				tc.hangUp(t, c, music)
				told = r.sent()
			})
			r.waitAsked(svc.TelHangup + ` {"call_id":"c1"}`)
			if want := ui.EventTelEnding + ` {"call_id":"c1","on":true}`; !slices.Contains(told, want) {
				t.Fatalf("the dialer was sent %q, not %q", told, want)
			}
			if !tc.refused {
				return
			}
			until(t, c, "the refused hang-up", func() bool { return !c.endingCells["c1"] })
			var after []string
			r.loop(func() { after = r.sent() })
			if want := ui.EventTelEnding + ` {"call_id":"c1"}`; !slices.Contains(after, want) {
				t.Errorf("after the refused hang-up the dialer was sent %q, not %q", after, want)
			}
		})
	}
}

// A dialer not running when a call began to be hung up (it crashed during
// the call) hears of the hang-up at its start (ui.EventTelEnding), before
// any word on the call: telephonyd's word on the call before its end used
// to make it a call in progress there, so that the New call page said it
// would be held, or an emergency call stopped the next number. A hang-up
// telephonyd refuses after the start, the end key's or the dialer's own
// from before it crashed, tells it the call is up again; the dialer that
// asked hears only its answer. A start after the end names no call.
func TestDialerStartHearsOfEndingCalls(t *testing.T) {
	on, off := ui.EventTelEnding+` {"call_id":"c1","on":true}`, ui.EventTelEnding+` {"call_id":"c1"}`
	sos := ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: "active", Emergency: true, Connected: time.Now().Unix()}
	for _, tc := range []struct {
		name                  string
		own, refused, crashes bool
	}{
		{name: "the end key on the standby screen", crashes: true},
		{name: "the end key, refused after the start", refused: true, crashes: true},
		{name: "the dialer's own hang-up, refused after its restart", own: true, refused: true, crashes: true},
		{name: "the dialer's own hang-up, refused", own: true, refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCallRig(t)
			c := r.c
			r.takenOn()
			if tc.refused {
				r.mu.Lock()
				r.hangupErr = "no such call"
				r.mu.Unlock()
			}
			p, q := net.Pipe()
			t.Cleanup(func() { p.Close(); q.Close() })
			next := wire.New(p)
			crash := func() { r.dialer.running, r.dialer.ready, r.dialer.stack = false, false, nil }
			start := func() {
				r.dialer.running, r.dialer.conn = true, next
				c.appStart(r.dialer, nil)
			}
			var told []string
			r.loop(func() {
				c.cells = map[string]ui.TelCall{"c1": sos}
				if tc.own {
					c.broker.dispatchPhone(r.dialer, req(ui.CapTelHangup, ui.CallIDArgs{CallID: "c1"}), func(any, error) {})
				}
				if tc.crashes {
					crash()
				}
				if !tc.own {
					c.GoHome()
					c.Key(Named(KeyF4))
				}
				// telephonyd's answer to the hang-up comes after the start.
				if tc.crashes && tc.refused {
					start()
				}
				told = r.sent()
			})
			r.waitAsked(svc.TelHangup + ` {"call_id":"c1"}`)
			if tc.refused {
				until(t, c, "the refused hang-up", func() bool { return !c.endingCells["c1"] })
				var after []string
				r.loop(func() { after = r.sent() })
				switch {
				case !tc.crashes && (slices.Contains(told, on) || slices.Contains(after, off)):
					t.Errorf("the dialer's own hang-up: it was sent %q, then %q; want no %s", told, after, ui.EventTelEnding)
				case tc.crashes && !slices.Contains(told, on):
					t.Fatalf("the dialer started as c1 was hung up was sent %q, not %q", told, on)
				case tc.crashes && !slices.Contains(after, off):
					t.Errorf("after the refused hang-up the dialer started meanwhile was sent %q, not %q", after, off)
				}
				return
			}
			var word string
			r.loop(func() {
				start()
				c.cellCall(sos)
				told = r.sent()
			})
			for _, s := range told {
				if strings.HasPrefix(s, ui.EventTelCall+` {"id":"c1",`) {
					word = s
					break
				}
			}
			if i := slices.Index(told, on); i < 0 || word == "" || i > slices.Index(told, word) {
				t.Fatalf("the dialer started as c1 was hung up was sent %q; want %q before c1's next word", told, on)
			}
			r.loop(func() {
				ended := sos
				ended.State, ended.Reason, ended.Ended = "ended", "hangup", time.Now().Unix()
				c.cellCall(ended)
				crash()
				r.sent()
				start()
				told = r.sent()
			})
			if slices.ContainsFunc(told, func(s string) bool { return strings.HasPrefix(s, ui.EventTelEnding) }) {
				t.Errorf("the dialer started after the call ended was sent %q", told)
			}
		})
	}
}

// e2eCallEndsEnv set, the child of TestDigitsAsTheCallEndsOnTheStack or
// TestDigitsAfterTheEndKeyOnStandbyOnTheStack runs it.
const e2eCallEndsEnv = "KARIO_E2E_CALL_ENDS"

// TestDigitsAsTheCallEnds through the process boundaries: 152 and OK typed
// on the standby screen as an emergency call hung up on the call screen
// ends dial 152, on the dialer and phone-telephonyd on its simulated
// modem. telephonyd is stopped (SIGSTOP) from before the end key until
// after OK, as on CI run kario-122 (its word on the end came 23 ms after
// OK), then until after the first digit. The steps are the selftest's
// (shell/selftest.script, the case of the other party hanging up a call
// in the background, after the one of two calls with an emergency number).
func TestDigitsAsTheCallEndsOnTheStack(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end stack skipped in -short mode")
	}
	if os.Getenv(e2eCallEndsEnv) != "" {
		digitsAsTheCallEndsOnTheStack(t, false)
		return
	}
	go stagedPrefix()
	t.Parallel()
	prefix, err := stagedPrefix()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(prefix), "run-"+t.Name())
	r := runChild(t, nil, e2eCallEndsEnv+"=1", e2ePrefixEnv+"="+prefix, e2eRunFileEnv+"="+file)
	reapChild(file)
	r.report(t)
}

// TestDigitsAsTheCallEndsOnTheStack with the emergency call put in the
// background (Back) and hung up by the end key on the standby screen: the
// system's hang-up, which the dialer hears of from the Shell
// (ui.EventTelEnding). The dialer used to know only its own hang-ups: the
// first digit brought the emergency call's screen back ("An emergency call
// is in progress"), the 5 and the 2 went into the call as keypad tones and
// OK pressed its Hang up, so 152 was never dialled.
func TestDigitsAfterTheEndKeyOnStandbyOnTheStack(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end stack skipped in -short mode")
	}
	if os.Getenv(e2eCallEndsEnv) != "" {
		digitsAsTheCallEndsOnTheStack(t, true)
		return
	}
	go stagedPrefix()
	t.Parallel()
	prefix, err := stagedPrefix()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(prefix), "run-"+t.Name())
	r := runChild(t, nil, e2eCallEndsEnv+"=1", e2ePrefixEnv+"="+prefix, e2eRunFileEnv+"="+file)
	reapChild(file)
	r.report(t)
}

// digitsAsTheCallEndsOnTheStack: away, the end key is pressed on the
// standby screen, the call in the background; else on the call screen.
func digitsAsTheCallEndsOnTheStack(t *testing.T, away bool) {
	c, svcs := e2eStack(t)
	tel := svcs.pids()["phone-telephonyd"]
	if tel == 0 {
		t.Skip("no phone-telephonyd (make telephonyd)")
	}
	boot, _, _ := strings.Cut(SelftestScript, "\n"+partMark)
	var out strings.Builder
	r := &Runner{C: c, Out: &out, Scale: raceScale}
	if !r.Run(boot + "\nat sys.idle 5000\n") {
		t.Fatalf("the boot:\n%s", out.String())
	}
	step := func(cmd, arg string) {
		t.Helper()
		if err := r.step(cmd, arg); err != nil {
			t.Fatalf("%s %s: %v", cmd, arg, err)
		}
	}
	wait := func(what string, cond func() bool, ms int) {
		t.Helper()
		if s, ok := r.waitFor(func(string) bool { return cond() }, ms); !ok {
			t.Fatalf("%s: the Shell has the calls %+v; the screen:\n%s", what, c.cells, s)
		}
	}
	up := func(number string) func() bool {
		return func() bool {
			for _, call := range c.cells {
				if call.Number == number && call.State == "active" {
					return true
				}
			}
			return false
		}
	}
	signal := func(s syscall.Signal) {
		t.Helper()
		if err := syscall.Kill(tel, s); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = syscall.Kill(tel, syscall.SIGCONT) })
	for _, after := range []string{"OK", "the first digit"} {
		step("key", "f4")
		step("at", "sys.idle")
		step("type", "112")
		step("key", "enter")
		wait("the emergency call", up("112"), 12000)
		where := "the call screen"
		if away {
			where = "the standby screen"
			step("key", "esc")
			step("at", "sys.idle")
		}
		signal(syscall.SIGSTOP)
		step("key", "end")
		wait("the end key on "+where, func() bool { return len(c.endingCells) > 0 }, 5000)
		if !away {
			step("key", "f4")
			step("key", "f4")
		}
		step("at", "sys.idle")
		var said []string
		if after == "OK" {
			step("type", "152")
			said = slices.Clone(r.toasts)
			step("key", "enter")
			signal(syscall.SIGCONT)
		} else {
			step("type", "1")
			said = slices.Clone(r.toasts)
			signal(syscall.SIGCONT)
			step("type", "52")
			said = append(said, r.toasts...)
			step("key", "enter")
		}
		wait(fmt.Sprintf("152 typed as the emergency call ended, telephonyd's word on it after %s (the system said %q)", after, said), up("152"), 6000)
		step("key", "end")
		wait("152 hung up", func() bool { return len(c.cells) == 0 }, 6000)
	}
}

// Without a SIM only emergency numbers are dialled, and the Shell says so
// before asking telephonyd; telephonyd's refusals for want of a SIM or a
// network are said in the user's language, others as they are.
func TestDialWithoutSIMOrNetwork(t *testing.T) {
	r := newCallRig(t)
	c := r.c
	var a answer
	r.loop(func() {
		c.tel = &telStatus{Sim: "absent", Radio: true}
		c.broker.dispatchPhone(r.dialer, req(ui.CapTelDial, ui.DialArgs{Number: "10086"}), a.reply)
	})
	if a.err == nil || a.err.Error() != tr.T("No SIM card: only emergency numbers can be called") {
		t.Fatalf("dial without a SIM: %v", a.err)
	}
	r.mu.Lock()
	for _, m := range r.asked {
		if strings.HasPrefix(m, svc.TelDial+" ") {
			t.Errorf("telephonyd was asked to dial without a SIM: %q", m)
		}
	}
	r.mu.Unlock()
	for _, tc := range []struct {
		err  string
		sms  bool
		want string
	}{
		{svc.TelErrNoNetwork, false, tr.T("No network: call again once the phone has a signal")},
		{svc.TelErrNoSIM, false, tr.T("No SIM card: only emergency numbers can be called")},
		{svc.TelErrNoNetwork, true, tr.T("No network: resend it once the phone has a signal")},
		{svc.TelErrNoSIM, true, tr.T("No SIM card: the message stays unsent")},
		{svc.TelErrRadioOff, true, tr.T("Airplane mode is on; turn it off to send")},
		{svc.TelErrSIMLocked, true, tr.T("The SIM card is locked; enter its PIN first")},
		{svc.TelErrEmergencyOnly, false, tr.T("The network takes emergency calls only")},
		{"invalid number '12a'", false, tr.T("That is not a phone number")},
		{"two calls already", false, tr.T("Two calls already")},
		{"the modem refused", true, tr.T("The modem did not send the message")},
		{"ModemManager is not running", false, tr.T("The modem did not place the call")},
	} {
		if err := c.telRefusal(errors.New(tc.err), tc.sms); err.Error() != tc.want {
			t.Errorf("%q (sms %v) says %q, want %q", tc.err, tc.sms, err, tc.want)
		}
	}
	if c.telRefusal(nil, false) != nil {
		t.Error("no error became one")
	}
}

// The dialer is not frozen in the background while a cellular call goes
// on (its call screen follows the call; a frozen app's queue fills up).
func TestDialerRunsDuringACall(t *testing.T) {
	r := newCallRig(t)
	c := r.c
	r.loop(func() {
		if !c.inCall(r.dialer) {
			t.Error("the dialer with its call screen up counts as out of a call")
		}
		r.dialer.stack = r.dialer.stack[:1]
		if c.inCall(r.dialer) {
			t.Error("the dialer counts as in a call without one")
		}
		c.cells = map[string]ui.TelCall{"c1": call("c1", "held", time.Second)}
		if !c.inCall(r.dialer) {
			t.Error("the dialer counts as out of a call during a held one")
		}
	})
}

// A call ending away from its screen is said by the system (the dialer's
// toast only shows in front); on the call screen the dialer says it.
func TestCallEndedInTheBackground(t *testing.T) {
	r := newCallRig(t)
	c := r.c
	r.loop(func() {
		up := call("c1", "active", 12*time.Second)
		c.cellCall(up)
		c.GoHome()
		end := up
		end.State, end.Reason, end.Ended = "ended", "remote", up.Connected+12
		c.cellCall(end)
		if want := tr.T("Call with %s ended · %s", "152", "00:12"); c.toast == nil || c.toast.body != want {
			t.Errorf("toast %+v, want %q", c.toast, want)
		}
		if mid, _ := c.statusMid(); mid != "" {
			t.Errorf("status bar after the call: %q", mid)
		}
		c.toast = nil
		c.cellCall(call("c2", "active", time.Second))
		c.setForeground(r.dialer)
		end = call("c2", "ended", time.Second)
		c.cellCall(end)
		if c.toast != nil {
			t.Errorf("on the call screen the system said %q", c.toast.body)
		}
		ring := ui.TelCall{ID: "c3", Number: "13800000002", Dir: "in", State: "incoming"}
		c.cellCall(ring)
		c.GoHome()
		c.toast = nil
		ring.State, ring.Reason = "ended", "missed"
		c.cellCall(ring)
		if c.toast != nil {
			t.Errorf("a missed call: toast %q (the notification says it)", c.toast.body)
		}
	})
}

// Regression: an elderly user returned a missed call from the recent calls
// (the call key on standby, then on the caller) and the centre and the
// standby screen still showed the missed call. Calling a number back takes
// its missed-call notification away, however the number is written; a
// missed call from someone else stays.
func TestCallingBackClearsTheMissedCall(t *testing.T) {
	old := phonenum.Default()
	phonenum.SetDefault("CN")
	t.Cleanup(func() { phonenum.SetDefault(old) })
	r := newCallRig(t)
	c := r.c
	r.loop(func() {
		miss := func(id, number string) {
			ring := ui.TelCall{ID: id, Number: number, Dir: "in", State: "incoming"}
			c.cellCall(ring)
			ring.State, ring.Reason = "ended", "missed"
			c.cellCall(ring)
		}
		left := func() []string {
			var ids []string
			for _, n := range c.notifs {
				ids = append(ids, n.n.ID)
			}
			return ids
		}
		miss("m1", "13800000002")
		miss("m2", "13800000003")
		if got := left(); len(got) != 2 {
			t.Errorf("two missed calls left the notifications %q", got)
			return
		}
		c.cellCall(ui.TelCall{ID: "o1", Dir: "out", Number: "13800000002", State: "dialing"})
		if got, want := left(), []string{"missed:13800000003"}; !slices.Equal(got, want) {
			t.Errorf("calling 13800000002 back left the notifications %q, want %q", got, want)
		}
		c.cellCall(ui.TelCall{ID: "o1", Dir: "out", Number: "13800000002", State: "ended", Reason: "local"})
		c.cellCall(ui.TelCall{ID: "o2", Dir: "out", Number: "+86 138 0000 0003", State: "dialing"})
		if got := left(); len(got) != 0 {
			t.Errorf("calling +86 138 0000 0003 back left the notifications %q", got)
		}
	})
}

// A call that failed, answered (so still ringing in the Shell's eyes) or
// dialled, says why away from the call screen, where the dialer does not
// show; on it the dialer says it.
func TestCallFailedSaysWhy(t *testing.T) {
	r := newCallRig(t)
	c := r.c
	r.loop(func() {
		ring := ui.TelCall{ID: "c4", Number: "13800000004", Dir: "in", State: "incoming"}
		c.cellCall(ring)
		c.GoHome()
		c.toast = nil
		ring.State, ring.Reason, ring.Error, ring.Cause = "ended", "failed", "answering failed: modem busy", ui.TelWhyModem
		c.cellCall(ring)
		if want := tr.T("Call failed: the modem or the network reported an error"); c.toast == nil || c.toast.body != want {
			t.Errorf("an answer the modem failed: toast %+v, want %q", c.toast, want)
		}
		if len(c.overlays) != 0 {
			t.Errorf("overlays left: %v", c.overlays)
		}
		c.toast = nil
		out := call("c5", "dialing", 0)
		c.cellCall(out)
		out.State, out.Reason = "ended", "failed"
		c.cellCall(out)
		if want := tr.T("The call with %s failed", "152"); c.toast == nil || c.toast.body != want {
			t.Errorf("a dial that failed without a reason: toast %+v, want %q", c.toast, want)
		}
		c.toast = nil
		out = call("c7", "dialing", 0)
		c.cellCall(out)
		out.State, out.Reason, out.Error, out.IMS = "ended", "failed", "the network ended the call before it rang", "not-registered"
		c.cellCall(out)
		if want := tr.T("Call failed: VoLTE is not registered"); c.toast == nil || c.toast.body != want {
			t.Errorf("a dial 4G could not place without IMS: toast %+v, want %q", c.toast, want)
		}
		c.toast = nil
		out = call("c6", "dialing", 0)
		c.cellCall(out)
		c.setForeground(r.dialer)
		out.State, out.Reason, out.Error = "ended", "failed", "no service"
		c.cellCall(out)
		if c.toast != nil {
			t.Errorf("on the call screen the system said %q", c.toast.body)
		}
	})
}

// The status bar follows the call: being set up, connected, all on hold,
// hung up; one hung up gives way to a call left, which the notification
// centre's row names too.
func TestCallIndicator(t *testing.T) {
	r := newCallRig(t)
	c := r.c
	r.loop(func() {
		c.GoHome()
		for _, tc := range []struct {
			cells  map[string]ui.TelCall
			ending string
			want   string
		}{
			{map[string]ui.TelCall{"c1": call("c1", "dialing", 0)}, "", tr.T("● Calling…")},
			{map[string]ui.TelCall{"c1": call("c1", "held", time.Minute)}, "", tr.T("● On hold %s", "01:00")},
			{map[string]ui.TelCall{"c1": call("c1", "held", time.Minute), "c2": call("c2", "active", 5*time.Second)}, "", tr.T("● Call %s", "00:05")},
			{map[string]ui.TelCall{"c1": {ID: "c1", State: "incoming"}}, "", ""},
			{map[string]ui.TelCall{"c1": call("c1", "alerting", 0)}, "c1", tr.T("● Hanging up…")},
			{map[string]ui.TelCall{"c1": call("c1", "active", 5*time.Second)}, "c1", tr.T("● Hanging up…")},
			{map[string]ui.TelCall{"c1": call("c1", "held", time.Minute), "c2": call("c2", "active", 5*time.Second)}, "c2", tr.T("● On hold %s", "01:00")},
			{map[string]ui.TelCall{"c1": call("c1", "active", 5*time.Second), "c2": call("c2", "dialing", 0)}, "c1", tr.T("● Calling…")},
		} {
			c.cells, c.endingCells = tc.cells, map[string]bool{tc.ending: tc.ending != ""}
			if mid, _ := c.statusMid(); mid != tc.want {
				t.Errorf("%v, %q ending: status %q, want %q", tc.cells, tc.ending, mid, tc.want)
			}
			for _, row := range c.cellNotifNodes() {
				if want := r.dialer.M.Name + " · " + strings.TrimPrefix(tc.want, "● "); row.Title != want {
					t.Errorf("%v, %q ending: notification centre %q, want %q", tc.cells, tc.ending, row.Title, want)
				}
			}
		}
	})
}

// A call hung up away from its screen is ending in the status bar and on
// the outer display until telephonyd says it ended, even when it connects
// meanwhile: ModemManager and the radio HAL end it once the modem confirms
// the hang-up. It used to stay "● Calling…", then turn "● Call 00:00".
func TestStatusBarSaysAHungUpCallIsEnding(t *testing.T) {
	r := newCallRig(t)
	c := r.c
	out := call("c1", "alerting", 0)
	says := func(when, want string) {
		t.Helper()
		if mid, kind := c.statusMid(); mid != want || want != "" && kind != "call" {
			t.Errorf("%s: status bar %q (%s), want %q", when, mid, kind, want)
		}
		f := c.outerFrame()
		if want != "" && (f.Mode != outerCall || f.Head != want || f.Title != out.Number) || want == "" && f.Mode == outerCall {
			t.Errorf("%s: outer display %s %q %q, want %q", when, f.Mode, f.Head, f.Title, want)
		}
	}
	r.loop(func() {
		c.GoHome()
		c.cellCall(out)
		says("ringing out", tr.T("● Calling…"))
		c.Key(Named(KeyF4))
		says("hung up", tr.T("● Hanging up…"))
	})
	r.waitAsked(svc.TelHangup + ` {"call_id":"c1"}`)
	r.loop(func() {
		out.State, out.Connected = "active", time.Now().Unix()
		c.cellCall(out)
		says("connected while ending", tr.T("● Hanging up…"))
		out.State, out.Reason, out.Ended = "ended", "hangup", time.Now().Unix()
		c.cellCall(out)
		says("ended", "")
	})
}

// A call coming in during another says that answering holds the first.
func TestWaitingCallNote(t *testing.T) {
	r := newCallRig(t)
	c := r.c
	r.loop(func() {
		c.cells = map[string]ui.TelCall{"c1": call("c1", "active", time.Second)}
		o := &cellIncomingOverlay{call: ui.TelCall{ID: "c2", Number: "13800000002", Dir: "in", State: "incoming"}}
		if n := o.ringNote(c); n != tr.T("Answering puts %s on hold", "152") {
			t.Errorf("note %q", n)
		}
	})
}

// Of two SIM calls ringing at once, the one under the top screen takes no
// answer in its first overlayArmDelay once uncovered, as a screen just
// come up: a quick second Enter after answering the top call does not
// answer it too, an Enter that late does.
func TestIncomingSIMCallUncoveredArmsAgain(t *testing.T) {
	r := newCallRig(t)
	c := r.c
	r.loop(func() {
		c.cellCall(ui.TelCall{ID: "c1", Number: "13800000001", Dir: "in", State: "incoming"})
		c.cellCall(ui.TelCall{ID: "c2", Number: "13800000002", Dir: "in", State: "incoming"})
		for _, o := range c.overlays {
			c.overlayShown[o] = time.Now().Add(-overlayArmDelay)
		}
		c.Key(Named(KeyEnter))
		c.Key(Named(KeyEnter))
	})
	r.waitAsked(svc.TelAnswer + ` {"call_id":"c2"}`)
	if answered, asked := r.askedSoon(svc.TelAnswer + ` {"call_id":"c1"}`); answered {
		t.Fatalf("a second Enter at once after c2 was answered answered c1 too: %q", asked)
	}
	r.loop(func() {
		if o, ok := overlayOf[*cellIncomingOverlay](c); !ok || o.call.ID != "c1" {
			t.Errorf("c1's screen is not on top: %v", ok)
		}
	})
	time.Sleep(overlayArmDelay)
	r.loop(func() { c.Key(Named(KeyEnter)) })
	r.waitAsked(svc.TelAnswer + ` {"call_id":"c1"}`)
}

// A key pressed after a starting app's first page came, while the keys
// from before it wait for their replay, goes after them: "152" and OK
// typed at once on the standby screen dial 152, not 1 (the dialer starts
// with the first digit as its deep link).
func TestKeysAfterTheFirstPageKeepTheirPlace(t *testing.T) {
	r := newCallRig(t)
	c := r.c
	app := &App{M: &Manifest{ID: "com.test.pad", Name: "Pad"}, running: true, ready: true, out: make(chan outbound, appOutQueue)}
	page := ui.Screen{ID: "main", Actions: []ui.Action{{ID: "dial", Label: "Call"}},
		Body: []ui.Node{{Kind: ui.KindInput, ID: "number", Keyboard: "phone", Submit: "dial", Value: "1"}}}
	r.loop(func() {
		c.apps = append(c.apps, app)
		c.setForeground(app)
		c.Key(Runes("5"))
		c.Key(Runes("2"))
		c.appMsg(app, ui.Msg{T: ui.MsgReset, Screen: &page})
		c.Key(Named(KeyEnter))
	})
	var dialled []string
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end) && len(dialled) == 0; time.Sleep(20 * time.Millisecond) {
		r.loop(func() {
			for {
				select {
				case o := <-app.out:
					if o.m.T == ui.MsgAction && o.m.Action == "dial" {
						dialled = append(dialled, o.m.Fields["number"])
					}
					continue
				default:
				}
				break
			}
		})
	}
	if len(dialled) != 1 || dialled[0] != "152" {
		t.Fatalf("dialled %q, want 152", dialled)
	}
}

// "152" and OK typed at once on the standby screen dial 152 however long
// the dialer takes to show the number: started then (its first page comes
// late, and changes again as its contacts come in), or running already
// (it answers the number's deep link late). The keys after the first digit
// wait for the page the digit opens.
func TestNumberTypedWhileTheDialerStarts(t *testing.T) {
	page := func(contacts int) *ui.Screen {
		s := &ui.Screen{ID: "main", Actions: []ui.Action{{ID: "dial", Label: "Call"}},
			Body: []ui.Node{{Kind: ui.KindInput, ID: "number", Keyboard: "phone", Submit: "dial", Value: "1"}}}
		for i := range contacts {
			s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: fmt.Sprintf("c%d", i), Title: "13800000001"})
		}
		return s
	}
	for _, warm := range []bool{false, true} {
		t.Run(map[bool]string{false: "starting", true: "running"}[warm], func(t *testing.T) {
			r := newCallRig(t)
			c, d := r.c, r.dialer
			var dialled, opened []string
			drain := func() {
				for {
					select {
					case o := <-d.out:
						switch {
						case o.m.T == ui.MsgAction && o.m.Action == "dial":
							dialled = append(dialled, o.m.Fields["number"])
						case o.m.T == ui.MsgEvent && o.m.Event == ui.EventOpen:
							opened = append(opened, o.m.Value)
						}
						continue
					default:
					}
					return
				}
			}
			var fg *App
			r.loop(func() {
				if warm {
					d.stack = []*View{newView(ui.Screen{ID: "main", Body: []ui.Node{{Kind: ui.KindInput, ID: "number", Keyboard: "phone", Submit: "dial"}}})}
				} else {
					d.ready, d.stack = false, nil
				}
				c.GoHome()
				drain()
				opened = nil
				for _, k := range []Key{Runes("1"), Runes("5"), Runes("2"), Named(KeyEnter)} {
					c.Key(k)
				}
				fg = c.fg
			})
			if fg != d {
				t.Fatalf("the first digit did not bring the dialer up: foreground %v", fg)
			}
			time.Sleep(keysSettle + 100*time.Millisecond)
			var early []string
			var arg string
			r.loop(func() {
				drain()
				early, arg = slices.Clone(dialled), d.arg
				d.ready = true
				c.appMsg(d, ui.Msg{T: ui.MsgReset, Screen: page(0)})
				c.appMsg(d, ui.Msg{T: ui.MsgReplace, Screen: page(5)})
				if warm {
					c.inputPong(d)
				}
			})
			if len(early) > 0 {
				t.Fatalf("dialled %q before the dialer showed the number", early)
			}
			if warm && (len(opened) != 1 || opened[0] != "dial:1") {
				t.Fatalf("the running dialer was sent %q, want the deep link dial:1", opened)
			}
			if !warm && arg != "dial:1" {
				t.Fatalf("the starting dialer's argument is %q, want dial:1", arg)
			}
			for end := time.Now().Add(3 * time.Second); time.Now().Before(end) && len(dialled) == 0; time.Sleep(20 * time.Millisecond) {
				r.loop(drain)
			}
			time.Sleep(keysSettle)
			r.loop(drain)
			if len(dialled) != 1 || dialled[0] != "152" {
				t.Fatalf("dialled %q, want 152", dialled)
			}
		})
	}
}

// Locked with the call screen in front (the screen went off during the
// call), the call screen stays and cannot be left; locked with the call in
// the background, the call key brings it back without unlocking.
func TestLockDuringACall(t *testing.T) {
	r := newCallRig(t)
	c := r.c
	other := &App{M: &Manifest{ID: "com.test.notes", Name: "Notes"}, running: true}
	r.loop(func() {
		c.apps = append(c.apps, other)
		c.lock.pin = true
		c.cells = map[string]ui.TelCall{"c1": call("c1", "active", time.Second)}
		c.setForeground(r.dialer)
		c.lockNow("screen off")
		if c.fg != r.dialer {
			t.Fatalf("locked on the call screen: foreground %v", c.fg)
		}
		c.Key(Named(KeyEsc))
		c.Key(Named(KeyF2))
		if c.fg != r.dialer {
			t.Errorf("locked: Back and the right soft key left the call screen (foreground %v)", c.fg)
		}
		c.unlockNow("test")
		c.setForeground(other)
		c.lockNow("screen off")
		if c.fg != nil || !strings.Contains(c.lockHint(), tr.T("Call key: back to the call")) {
			t.Fatalf("locked with the call away: foreground %v, hint %q", c.fg, c.lockHint())
		}
		r.sent()
		c.Key(Named(KeyCall))
		if c.fg != r.dialer || !c.secureLocked() {
			t.Errorf("call key on the lock screen: foreground %v, locked %v", c.fg, c.secureLocked())
		}
		if got := r.sent(); len(got) == 0 || got[0] != ui.EventOpen+" call:c1" {
			t.Errorf("the dialer was sent %q", got)
		}
	})
}

// phone-display does not wait for phone-telephonyd, which waits for the
// modem (docs/39 §16.13): the Shell is up first and says "No service", an
// emergency call says why it cannot go out, and telephonyd is taken on
// once its socket appears.
func TestTelephonydAfterTheShell(t *testing.T) {
	c := loopCore(t, t.TempDir())
	var toasts []string
	_ = c.onLoop(func() error {
		c.onToast = func(s string) { toasts = append(toasts, s) }
		if c.HasTelephony() || c.telBars() != tr.T("No service") {
			t.Errorf("without telephonyd: telephony %v, status bar %q", c.HasTelephony(), c.telBars())
		}
		c.emergencyCall("112")
		if len(toasts) != 1 || toasts[0] != tr.T("Cannot call %s: no phone service", "112") {
			t.Errorf("an emergency call without telephonyd: toasts %q", toasts)
		}
		return nil
	})
	if _, err := wire.ServeHub(filepath.Join(c.cfg.RunDir, svc.TelephonydSock), func(method string, params json.RawMessage) (any, error) {
		if method == svc.TelStatus {
			return telStatus{Registered: true, Operator: "Kario Mobile", Sim: "ready", Radio: true, Signal: 3}, nil
		}
		return map[string]bool{"ok": true}, nil
	}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var up bool
		var bars string
		_ = c.onLoop(func() error { up, bars = c.HasTelephony(), c.telBars(); return nil })
		if up && bars != tr.T("No service") {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("telephonyd's socket appeared, the Shell did not take it on: telephony %v, status bar %q", up, bars)
		}
	}
}

// telephonyd up before ModemManager has the modem (at boot the modem's
// chain comes about 20 s after the Shell on the 6T) refuses a dial in
// ModemManager's words: the locked keypad's emergency call and the
// dialer's say the phone has no service, as without telephonyd.
func TestDialBeforeTheModem(t *testing.T) {
	for _, why := range []string{svc.TelErrNoModem, svc.TelErrNoModemManager} {
		c := loopCore(t, t.TempDir())
		if _, err := wire.ServeHub(filepath.Join(c.cfg.RunDir, svc.TelephonydSock), func(method string, _ json.RawMessage) (any, error) {
			switch method {
			case svc.TelDial:
				return nil, errors.New(why)
			case svc.TelStatus:
				return telStatus{Radio: true}, nil
			}
			return map[string]bool{"ok": true}, nil
		}); err != nil {
			t.Fatal(err)
		}
		toasts, errs := make(chan string, 4), make(chan error, 1)
		dialer := &App{M: &Manifest{ID: appDialer, Name: "Phone", Permissions: []string{ui.PermPhone}}, running: true, ready: true,
			out: make(chan outbound, appOutQueue)}
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			var up bool
			_ = c.onLoop(func() error { up = c.HasTelephony(); return nil })
			if up {
				break
			}
			if time.Now().After(end) {
				t.Fatal("the Shell did not take telephonyd on")
			}
		}
		_ = c.onLoop(func() error {
			c.onToast = func(s string) { toasts <- s }
			c.apps = append(c.apps, dialer)
			c.emergencyCall("112")
			c.broker.dispatchPhone(dialer, req(ui.CapTelDial, ui.DialArgs{Number: "10086"}), func(_ any, err error) { errs <- err })
			return nil
		})
		select {
		case s := <-toasts:
			if s != tr.T("Cannot call %s: no phone service", "112") {
				t.Errorf("%s: the emergency call says %q", why, s)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the emergency call said nothing", why)
		}
		select {
		case err := <-errs:
			if err == nil || err.Error() != tr.T("Cannot call %s: no phone service", "10086") {
				t.Errorf("%s: the dialer's call says %v", why, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the dialer's call had no answer", why)
		}
	}
}

// telephonyd holds an emergency number dialled while ModemManager has no
// modem (probing it at boot, or again as the SIM card comes or goes) and
// places it once the modem is back (docs/04): the dial is answered with the
// call, dialing. The locked keypad's emergency call shows the call screen,
// and the status bar says the call is connecting, never "no phone service".
func TestEmergencyCallWaitingForTheModem(t *testing.T) {
	r := &callRig{t: t, c: loopCore(t, t.TempDir())}
	hub, err := wire.ServeHub(filepath.Join(r.c.cfg.RunDir, svc.TelephonydSock), func(method string, params json.RawMessage) (any, error) {
		switch method {
		case svc.TelDial:
			var dial ui.DialArgs
			if json.Unmarshal(params, &dial) == nil && dial.Number == "112" {
				return map[string]string{"call_id": "c1"}, nil
			}
			return nil, errors.New(svc.TelErrNoModem)
		case svc.TelStatus:
			return telStatus{Radio: true, Sim: "absent"}, nil
		}
		return map[string]bool{"ok": true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r.dialer = &App{M: &Manifest{ID: appDialer, Name: "Phone", Icon: "P", Permissions: []string{ui.PermPhone}}, running: true, ready: true,
		out: make(chan outbound, appOutQueue)}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var up bool
		r.loop(func() { up = r.c.HasTelephony() })
		if up {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the Shell did not take telephonyd on")
		}
	}
	var toasts []string
	r.loop(func() {
		r.c.onToast = func(s string) { toasts = append(toasts, s) }
		r.c.apps = append(r.c.apps, r.dialer)
		r.dialer.stack = []*View{newView(ui.Screen{ID: "main"})}
		r.c.emergencyCall("112")
	})
	hub.Broadcast(map[string]any{"event": svc.TelEventCall, "call": ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: "dialing", Emergency: true}})
	var status string
	var sent []string
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		r.loop(func() {
			status = r.c.cellStatus()
			sent = append(sent, r.sent()...)
		})
		if status != "" && slices.Contains(sent, ui.EventOpen+" call:c1") {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the emergency call waiting for the modem: status bar %q, the dialer sent %q", status, sent)
		}
	}
	if status != tr.T("● Calling…") || len(toasts) > 0 {
		t.Errorf("the emergency call waiting for the modem: status bar %q, toasts %q", status, toasts)
	}
}
