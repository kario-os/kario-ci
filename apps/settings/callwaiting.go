package main

import (
	"slices"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Settings › Mobile network › Call waiting (callwaiting.get, .set): the
// network keeps the service for the SIM (docs/04), so the row asks it each
// time the page opens (and when the radio changes after it could not) and
// shows what it answers, and a press asks it to switch. While a request is
// out the row says so and takes no press; a refusal comes in the Shell's
// words, in the user's language already.

// cwState is the service as the network last answered (known, on), whether
// a request is out (asking; gen counts them, so that only the last one's
// answer shows) and why the last one failed.
var cwState struct {
	known, on, asking bool
	err               string
	gen               int
}

func (p *app) callWaitingItem() ui.Node {
	st := &cwState
	n := ui.Node{Kind: ui.KindItem, ID: "callwaiting", Title: tr.T("Call waiting"), Subtitle: tr.T("Asking the network…"),
		Actions: []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}}
	switch {
	case st.asking:
	case st.err != "":
		n.Subtitle, n.Actions = st.err, []ui.Action{{ID: "retry", Label: tr.T("Try again"), Primary: true}}
	case st.known && st.on:
		n.Role, n.Checked, n.Subtitle = ui.RoleSwitch, true, tr.T("A call coming in during a call rings as a second call")
	case st.known:
		n.Role, n.Subtitle = ui.RoleSwitch, tr.T("Callers hear busy while you are in a call")
	}
	return n
}

// callWaiting asks the network for the service, or with on to switch it,
// and shows its answer. A switch it refused is said, and the network asked
// again: its state is not known after one.
func (p *app) callWaiting(on *bool) {
	p.askCallWaiting(on)
	p.updateMenu()
}

// callWaitingOpening asks the network as the Mobile network page s opens,
// its row saying so from the start: the last answer shown meanwhile would
// invite a press the row drops while it asks.
func (p *app) callWaitingOpening(s *ui.Screen) {
	if p.radio.Cellular == "" {
		return
	}
	p.askCallWaiting(nil)
	for i := range s.Body {
		if s.Body[i].ID == "callwaiting" {
			s.Body[i] = p.callWaitingItem()
		}
	}
}

// askCallWaiting is callWaiting but for showing the row asking.
func (p *app) askCallWaiting(on *bool) {
	st := &cwState
	st.gen++
	gen := st.gen
	st.asking, st.err = true, ""
	capName, args := ui.CapCallWaitingGet, any(nil)
	if on != nil {
		capName, args = ui.CapCallWaitingSet, ui.CallWaitingArgs{On: on}
	}
	var res ui.CallWaiting
	p.a.Go(capName, args, &res, func(err error) {
		if gen != st.gen {
			return
		}
		st.asking = false
		switch {
		case err == nil:
			st.known, st.on = true, res.On
		case on != nil:
			p.a.Toast(sdk.Reason(err))
			p.callWaiting(nil)
			return
		default:
			st.known, st.err = false, sdk.Reason(err)
		}
		p.updateMenu()
	})
}

// callWaitingRadio asks the network again, with the Mobile network page
// open, when the modem comes up, or when the radio or the data link changes
// while the row says why it could not ask (airplane mode turned off, say).
func (p *app) callWaitingRadio(was ui.RadioState) {
	now := p.radio
	if now.Cellular == "" || !slices.Contains(p.pages, groupPrefix+"mobile") {
		return
	}
	if was.Cellular == "" || cwState.err != "" && (was.Cellular != now.Cellular || was.Data != now.Data) {
		p.callWaiting(nil)
	}
}

// callWaitingPress: Switch asks for the other state, Try again asks the
// network again.
func (p *app) callWaitingPress() {
	st := &cwState
	switch {
	case st.asking:
	case st.known:
		on := !st.on
		p.callWaiting(&on)
	default:
		p.callWaiting(nil)
	}
}
