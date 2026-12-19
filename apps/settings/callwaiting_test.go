package main

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// The Call waiting row asks the network as the Mobile network page opens,
// or as the modem comes up with the page open, and shows its answer; a
// press asks it to switch, saying it is asking meanwhile and taking no
// second press; a switch refused is said in the Shell's words and the
// network asked again; a question refused says why on the row, with Try
// again, and is asked again when the radio changes. Without a modem there
// is no row and nothing is asked. Only the last request's answer shows.
func TestCallWaitingRow(t *testing.T) {
	t.Cleanup(func() { cwState.known, cwState.on, cwState.asking, cwState.err = false, false, false, "" })
	others := make(chan ui.Msg, 256)
	p, shell, reqs := fakeShellWith(t, others)
	rows, pushed, toasts, cw := make(chan ui.Node, 64), make(chan ui.Node, 16), make(chan string, 16), make(chan ui.Msg, 16)
	go func() {
		for m := range others {
			switch {
			case m.T == ui.MsgToast:
				toasts <- m.Text
			case (m.T == ui.MsgPush || m.T == ui.MsgUpdate) && m.Screen != nil && m.Screen.ID == "g.mobile":
				n := node(*m.Screen, "callwaiting")
				if m.T == ui.MsgPush {
					pushed <- n
				}
				rows <- n
			}
		}
	}()
	var radio atomic.Pointer[ui.RadioState]
	radio.Store(&ui.RadioState{})
	go func() {
		for m := range reqs {
			switch {
			case strings.HasPrefix(m.Cap, "callwaiting."):
				cw <- m
			case m.Cap == ui.CapRadioState:
				data, _ := json.Marshal(radio.Load())
				shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: data})
			}
		}
	}()
	do := func(f func()) {
		done := make(chan bool)
		p.a.Post(func() { f(); done <- true })
		<-done
	}
	open := func() { do(func() { g, _ := p.groupScreen("g.mobile"); p.push(g) }) }
	press := func(action string) {
		do(func() { p.action(sdk.ActionEvent{Screen: "g.mobile", Node: "callwaiting", Action: action}) })
	}
	req := func(what, capName string) ui.Msg {
		t.Helper()
		select {
		case m := <-cw:
			if m.Cap != capName {
				t.Fatalf("%s: asked %s %s, want %s", what, m.Cap, m.Args, capName)
			}
			return m
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: no %s", what, capName)
		}
		return ui.Msg{}
	}
	none := func(what string) {
		t.Helper()
		select {
		case m := <-cw:
			t.Fatalf("%s: asked %s %s", what, m.Cap, m.Args)
		case <-time.After(200 * time.Millisecond):
		}
	}
	answer := func(m ui.Msg, on bool, why string) {
		t.Helper()
		res := ui.Msg{T: ui.MsgRes, Req: m.Req, OK: why == "", Err: why}
		if why == "" {
			res.Data, _ = json.Marshal(ui.CallWaiting{On: on})
		}
		if err := shell.Send(res); err != nil {
			t.Fatal(err)
		}
	}
	turnsOn := func(m ui.Msg) bool {
		t.Helper()
		var args ui.CallWaitingArgs
		if json.Unmarshal(m.Args, &args) != nil || args.On == nil {
			t.Fatalf("callwaiting.set %s", m.Args)
		}
		return *args.On
	}
	row := func(what string, ok func(ui.Node) bool) ui.Node {
		t.Helper()
		end := time.After(2 * time.Second)
		for {
			select {
			case n := <-rows:
				if ok(n) {
					return n
				}
			case <-end:
				t.Fatalf("%s: the row never showed it", what)
			}
		}
	}
	asking := func(n ui.Node) bool { return n.Subtitle == "Asking the network…" && n.Trailing == "" && n.Role == "" }
	is := func(word string) func(ui.Node) bool { return func(n ui.Node) bool { return switchState(n) == word } }
	opened := func(what string) ui.Node {
		t.Helper()
		select {
		case n := <-pushed:
			return n
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: the page did not open", what)
		}
		return ui.Node{}
	}

	open()
	opened("without a modem")
	none("the page opened without a modem")
	var shown bool
	do(func() { _, shown = p.row("callwaiting") })
	if shown {
		t.Fatal("a call waiting row without a modem")
	}

	radio.Store(&ui.RadioState{Cellular: "on", Data: "idle"})
	do(func() { p.loadRadio(p.updateMenu) })
	get := req("the modem came up with the page open", ui.CapCallWaitingGet)
	if n := row("asked as the modem came up", asking); strings.Join(actionIDs(n), " ") != "*toggle" {
		t.Fatalf("asking: %+v", n)
	}
	answer(get, true, "")
	if n := row("on", is("On")); n.Subtitle != "A call coming in during a call rings as a second call" || strings.Join(actionIDs(n), " ") != "*toggle" {
		t.Fatalf("on: %+v", n)
	}

	press("toggle")
	set := req("Switch", ui.CapCallWaitingSet)
	if turnsOn(set) {
		t.Fatal("Switch asked to turn it on again")
	}
	row("switching", asking)
	press("toggle")
	none("a second press before the network answered")
	answer(set, false, "")
	if n := row("off", is("Off")); n.Subtitle != "Callers hear busy while you are in a call" {
		t.Fatalf("off: %+v", n)
	}

	press("toggle")
	set = req("Switch again", ui.CapCallWaitingSet)
	if !turnsOn(set) {
		t.Fatal("Switch asked to turn it off again")
	}
	refused := "No network: try again once the phone has a signal"
	answer(set, false, refused)
	select {
	case s := <-toasts:
		if s != refused {
			t.Fatalf("the refusal said %q, want the Shell's %q", s, refused)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the refusal was not said")
	}
	get = req("after the refusal", ui.CapCallWaitingGet)
	noSIM := "No SIM card: insert one to set call waiting"
	answer(get, false, noSIM)
	if n := row("the question refused", func(n ui.Node) bool { return n.Subtitle == noSIM }); n.Trailing != "" || n.Role != "" || strings.Join(actionIDs(n), " ") != "*retry" {
		t.Fatalf("refused: %+v", n)
	}
	press("retry")
	get = req("Try again", ui.CapCallWaitingGet)
	answer(get, false, refused)
	row("refused again", func(n ui.Node) bool { return n.Subtitle == refused })
	do(func() { p.loadRadio(p.updateMenu) })
	none("the radio as it was")
	radio.Store(&ui.RadioState{Cellular: "on", Data: "connected"})
	do(func() { p.loadRadio(p.updateMenu) })
	get = req("the data link came up", ui.CapCallWaitingGet)
	answer(get, false, "")
	row("asked again", is("Off"))
	radio.Store(&ui.RadioState{Cellular: "off", Data: "off"})
	do(func() { p.loadRadio(p.updateMenu) })
	none("the radio went off with the answer in")

	open()
	if n := opened("again"); !asking(n) {
		t.Fatalf("the page opened showing %+v, not asking", n)
	}
	first := req("the page opened again", ui.CapCallWaitingGet)
	open()
	second := req("the page opened once more", ui.CapCallWaitingGet)
	row("asking again", asking)
	answer(first, true, "")
	answer(second, false, "")
	if n := row("the last answer", func(n ui.Node) bool { return n.Role != "" }); switchState(n) != "Off" {
		t.Fatalf("an older question's answer shows: %+v", n)
	}
}

// The row is in every language, and the top's summary of Mobile network
// names it with the switches.
func TestCallWaitingRowWords(t *testing.T) {
	defer func() { cwState.known, cwState.on = false, false }()
	var p app
	rootLinesAsked(t)
	p.radio = ui.RadioState{Cellular: "on"}
	i18ntest.SetLang(t, "en")
	if g := node(p.root(), "g.mobile"); !strings.HasSuffix(g.Subtitle, "Data usage · Call waiting") {
		t.Errorf("the top's summary: %q", g.Subtitle)
	}
	english := map[string]bool{}
	for _, known := range []bool{false, true} {
		cwState.known = known
		for _, on := range []bool{false, true} {
			cwState.on = on
			n := p.callWaitingItem()
			english[n.Title], english[n.Subtitle], english[n.Trailing] = true, true, true
		}
	}
	delete(english, "")
	for _, lang := range []string{"zh-Hans", "zh-Hant", "es"} {
		i18ntest.SetLang(t, lang)
		for _, known := range []bool{false, true} {
			cwState.known = known
			for _, on := range []bool{false, true} {
				cwState.on = on
				n := p.callWaitingItem()
				for _, s := range []string{n.Title, n.Subtitle, n.Trailing} {
					if english[s] {
						t.Errorf("%s: %q untranslated", lang, s)
					}
				}
			}
		}
	}
}
