package shell

import (
	"encoding/json"
	"errors"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The network's call waiting service for Settings (callwaiting.get,
// callwaiting.set): telephonyd asks the network, which keeps it for the
// SIM (docs/04); the Shell passes the calls on. A refusal reaches Settings
// in the user's words; telephonyd's go to the log.
func (b *broker) dispatchCallWaiting(a *App, m ui.Msg, reply func(any, error)) {
	c := b.c
	if m.Cap != ui.CapCallWaitingGet && m.Cap != ui.CapCallWaitingSet {
		c.capNotServed(a, m, reply)
		return
	}
	if !c.HasTelephony() {
		reply(nil, errors.New(tr.T(ui.ErrNoService)))
		return
	}
	set := m.Cap == ui.CapCallWaitingSet
	method, params := svc.TelCallWaitingGet, any(nil)
	if set {
		var args ui.CallWaitingArgs
		if err := json.Unmarshal(m.Args, &args); err != nil || args.On == nil {
			reply(nil, errors.New("on: true or false"))
			return
		}
		method, params = svc.TelCallWaitingSet, args
	}
	var out ui.CallWaiting
	b.call(svc.Telephonyd, method, params, &out, func(err error) {
		if err != nil {
			reply(nil, c.callWaitingRefusal(err, set))
			return
		}
		if set {
			c.log.Printf("call waiting: the network has it %s", map[bool]string{true: "on", false: "off"}[out.On])
		}
		reply(out, nil)
	})
}

// callWaitingRefusal is telephonyd's refusal of callwaiting.get (set: of
// callwaiting.set) in the user's language: why the network cannot be asked
// now, or that it did not answer or refused, its words going to the log.
func (c *Core) callWaitingRefusal(err error, set bool) error {
	if noModem(err) {
		return errors.New(tr.T(ui.ErrNoService))
	}
	switch telWhy(err) {
	case ui.TelWhyNoSIM:
		return errors.New(tr.T("No SIM card: insert one to set call waiting"))
	case ui.TelWhySIMLocked:
		return errors.New(tr.T("The SIM card is locked; enter its PIN first"))
	case ui.TelWhyAirplane:
		return errors.New(tr.T("Airplane mode is on; turn it off to set call waiting"))
	case ui.TelWhyNoNetwork:
		return errors.New(tr.T("No network: try again once the phone has a signal"))
	case ui.TelWhyEmergencyOnly:
		return errors.New(tr.T("The network takes emergency calls only"))
	}
	c.log.Printf("call waiting refused: %v", err)
	if set {
		return errors.New(tr.T("The network did not change call waiting"))
	}
	return errors.New(tr.T("The network did not say whether call waiting is on"))
}
