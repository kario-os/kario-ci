package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// Telephony, messages, contacts and alarm capabilities. Telephony goes to
// phone-telephonyd, messages to phone-smsd (messaging.go); contacts and
// alarms are kept by the shell itself.

// peerLabel is a number as the confirmations show it: with the contact's
// name when there is one.
func (c *Core) peerLabel(number string) string {
	if n := c.contactName(number); n != "" {
		return tr.T("%s (%s)", n, number)
	}
	return number
}

// telWords are telephonyd's refusals of a dial or a message by the
// ui.TelWhy code they stand for.
var telWords = map[string]string{
	svc.TelErrNoNetwork:     ui.TelWhyNoNetwork,
	svc.TelErrRadioOff:      ui.TelWhyAirplane,
	svc.TelErrNoSIM:         ui.TelWhyNoSIM,
	svc.TelErrSIMLocked:     ui.TelWhySIMLocked,
	svc.TelErrEmergencyOnly: ui.TelWhyEmergencyOnly,
}

// telWhy is the ui.TelWhy code of telephonyd's refusal of a dial or a
// message (passed on by phone-smsd): words it does not know are the
// modem's failure (ModemManager away, the modem's error, no answer).
func telWhy(err error) string {
	if why, ok := telWords[err.Error()]; ok {
		return why
	}
	if strings.HasPrefix(err.Error(), svc.TelErrBadNumber) {
		return ui.TelWhyBadNumber
	}
	return ui.TelWhyModem
}

// telWhyText says why a call (sms: a message) did not go out in tr's
// language.
func telWhyText(tr *i18n.Catalog, why string, sms bool) string {
	switch {
	case why == ui.TelWhyNoNetwork && sms:
		return tr.T("No network: resend it once the phone has a signal")
	case why == ui.TelWhyNoNetwork:
		return tr.T("No network: call again once the phone has a signal")
	case why == ui.TelWhyAirplane && sms:
		return tr.T("Airplane mode is on; turn it off to send")
	case why == ui.TelWhyAirplane:
		return tr.T("Airplane mode is on; turn it off to call")
	case why == ui.TelWhyNoSIM && sms:
		return tr.T("No SIM card: the message stays unsent")
	case why == ui.TelWhyNoSIM:
		return tr.T("No SIM card: only emergency numbers can be called")
	case why == ui.TelWhySIMLocked:
		return tr.T("The SIM card is locked; enter its PIN first")
	case why == ui.TelWhyEmergencyOnly && sms:
		return tr.T("The network takes emergency calls only: the message stays unsent")
	case why == ui.TelWhyEmergencyOnly:
		return tr.T("The network takes emergency calls only")
	case why == ui.TelWhyBadNumber:
		return tr.T("That is not a phone number")
	case sms:
		return tr.T("The modem did not send the message")
	}
	return tr.T("The modem did not place the call")
}

// telBusyWords are telephonyd's refusals of a second call, which the
// Shell mostly says itself first (cellBlocked).
var telBusyWords = map[string]string{
	"another call is being set up": "The call is still connecting",
	"a call is ringing":            "A call is ringing",
	svc.TelErrEmergencyCall:        "An emergency call is in progress",
	"two calls already":            "Two calls already",
}

// telRefusal is telephonyd's refusal of a call (with sms, of a message) in
// the user's language, never in telephonyd's words, which go to the log.
func (c *Core) telRefusal(err error, sms bool) error {
	if err == nil {
		return nil
	}
	if msg, ok := telBusyWords[err.Error()]; ok && !sms {
		return errors.New(tr.T(msg))
	}
	why := telWhy(err)
	if why == ui.TelWhyModem || why == ui.TelWhyBadNumber {
		c.log.Printf("telephony refused: %v", err)
	}
	return errors.New(telWhyText(tr, why, sms))
}

// noModem: telephonyd refused for want of the modem (ModemManager not
// running, or without a modem yet: at boot, until the modem's chain is up).
func noModem(err error) bool {
	return err != nil && (err.Error() == svc.TelErrNoModem || err.Error() == svc.TelErrNoModemManager)
}

// callRefusal is telRefusal of a call to number; for want of the modem the
// phone has no service, as the Shell says without telephonyd.
func (c *Core) callRefusal(err error, number string) error {
	if noModem(err) {
		return errors.New(tr.T("Cannot call %s: no phone service", number))
	}
	return c.telRefusal(err, false)
}

// mmiIMEI is the code every phone answers with its IMEI, from the handset
// itself: nothing goes to the network.
const mmiIMEI = "*#06#"

var telMethods = map[string]string{
	ui.CapTelAnswer: "answer", ui.CapTelHangup: "hangup", ui.CapTelHold: "hold", ui.CapTelMute: "mute",
}

func (b *broker) dispatchPhone(a *App, m ui.Msg, reply func(any, error)) {
	c := b.c
	switch m.Cap {
	case ui.CapTelDial:
		var args ui.DialArgs
		_ = json.Unmarshal(m.Args, &args)
		if c.simLocked() && !c.emergencyNumber(args.Number) {
			c.askSimPin()
			reply(nil, errors.New(telWhyText(tr, ui.TelWhySIMLocked, false)))
			return
		}
		if c.settings.Airplane && !c.emergencyNumber(args.Number) {
			reply(nil, errors.New(telWhyText(tr, ui.TelWhyAirplane, false)))
			return
		}
		if c.tel != nil && c.tel.Sim == "absent" && !c.emergencyNumber(args.Number) {
			reply(nil, errors.New(telWhyText(tr, ui.TelWhyNoSIM, false)))
			return
		}
		if c.minorRefuses(args.Number) {
			reply(nil, errors.New(tr.T("Minor mode: only the contacts a parent allowed can be called")))
			return
		}
		// A second call puts the connected one on hold (telephonyd); one the
		// network cannot take beside the calls up says why in words.
		if why := c.cellBlocked(c.emergencyNumber(args.Number)); why != "" && c.liveCell() != nil {
			reply(nil, errors.New(c.callBlockedHint(why)))
			return
		}
		dial := func() {
			var res map[string]string
			own := &ownDial{}
			if a.M.ID == appDialer {
				c.ownDials = append(c.ownDials, own)
			}
			b.call(svc.Telephonyd, svc.TelDial, args, &res, func(err error) {
				c.dialAnswered(own, res["call_id"])
				err = c.callRefusal(err, args.Number)
				if err == nil && !a.M.Has(ui.PermPhone) {
					// The call screen belongs to the dialer, whoever asked.
					// Launch hands over the call: the start argument of a new
					// dialer, an "open" event for a running one.
					if d := c.appByID(appDialer); d != nil {
						c.Launch(d, "call:"+res["call_id"])
					}
				}
				reply(res, err)
			})
		}
		// A store app never calls on its own, phone permission or not:
		// premium-rate numbers are the oldest phone fraud. The system's
		// Contacts calls as Phone does, the user pressed Call there.
		if a.M.Has(ui.PermPhone) && !a.M.installed || contactsManager(a, m.Origin) {
			dial()
			return
		}
		c.pushOverlay(&confirmOverlay{text: tr.T("“%s” asks to call %s", a.M.Name, c.peerLabel(args.Number)), onYes: dial,
			onNo: func() { reply(nil, errors.New("cancelled by user")) }, trust: true})
	case ui.CapTelUSSD:
		var args ui.USSDArgs
		_ = json.Unmarshal(m.Args, &args)
		var res ui.USSDReply
		done := func(err error) { reply(res, err) }
		switch {
		case a.M.installed:
			reply(nil, errors.New(tr.T("Only the system's phone app can send USSD codes")))
		case args.Code == mmiIMEI:
			res = ui.USSDReply{State: "done", Text: tr.T("IMEI: unknown")}
			if c.tel != nil && c.tel.IMEI != "" {
				res.Text = tr.T("IMEI: %s", c.tel.IMEI)
			}
			reply(res, nil)
		case c.simLocked() && !args.Cancel:
			c.askSimPin()
			reply(nil, errors.New(tr.T("The SIM card is locked; enter its PIN first")))
		case args.Cancel:
			b.call(svc.Telephonyd, svc.TelUSSDCancel, struct{}{}, nil, func(err error) { reply(map[string]bool{"ok": err == nil}, err) })
		case args.Code != "":
			b.call(svc.Telephonyd, svc.TelUSSDInitiate, map[string]string{"code": args.Code}, &res, done)
		default:
			b.call(svc.Telephonyd, svc.TelUSSDRespond, map[string]string{"text": args.Text}, &res, done)
		}
	case ui.CapTelAnswer, ui.CapTelHangup, ui.CapTelHold, ui.CapTelMute:
		var args ui.CallIDArgs
		_ = json.Unmarshal(m.Args, &args)
		hangup := m.Cap == ui.CapTelHangup && args.CallID != ""
		if hangup {
			c.endingCell(args.CallID, true)
		}
		asker := a.conn
		b.call(svc.Telephonyd, telMethods[m.Cap], args, nil, func(err error) {
			if hangup && err != nil {
				c.endingCell(args.CallID, false)
				// A dialer started since was told of the hang-up
				// (tellEndingCells); the one that asked hears the answer.
				if a.M.ID != appDialer || a.conn != asker {
					c.tellEnding(args.CallID, false)
				}
			}
			reply(map[string]bool{"ok": err == nil}, err)
		})
	case ui.CapTelDTMF:
		var args ui.DTMFArgs
		_ = json.Unmarshal(m.Args, &args)
		b.call(svc.Telephonyd, svc.TelDTMF, args, nil, func(err error) { reply(map[string]bool{"ok": err == nil}, err) })
	case ui.CapTelCalls:
		var calls []ui.TelCall
		b.call(svc.Telephonyd, svc.TelCalls, nil, &calls, func(err error) {
			for i := range calls {
				calls[i].Name = c.contactName(calls[i].Number)
			}
			reply(calls, err)
		})
	case ui.CapTelLog:
		var log []ui.TelLogEntry
		b.call(svc.Telephonyd, svc.TelLog, nil, &log, func(err error) {
			for i := range log {
				log[i].Name = c.contactName(log[i].Number)
			}
			reply(log, err)
		})
	case ui.CapSMSSend, ui.CapSMSList, ui.CapSMSRead, ui.CapSMSThreads, ui.CapSMSAlerts, ui.CapSMSDelete, ui.CapSMSBlock, ui.CapSMSBlocked, ui.CapSMSDownload,
		ui.CapSMSDraft, ui.CapSMSBackup, ui.CapSMSRestore, ui.CapSMSVCard, ui.CapSMSOTP:
		b.dispatchSMS(a, m, reply)
	case ui.CapBlockList, ui.CapBlockSet:
		b.dispatchBlock(a, m, reply)
	case ui.CapContacts, ui.CapContactsSave, ui.CapContactsDelete, ui.CapContactsImport, ui.CapContactsExport,
		ui.CapContactsGroups, ui.CapContactsGroup, ui.CapContactsMerge, ui.CapContactsPick, ui.CapContactsPhoto, ui.CapContactsBooks, ui.CapContactsDates,
		ui.CapContactsSpeedDial:
		b.dispatchContacts(a, m, reply)
	case ui.CapAlarmSet:
		var args ui.Alarm
		_ = json.Unmarshal(m.Args, &args)
		reply(c.setAlarm(a.M.ID, args))
	case ui.CapAlarmCancel:
		var args ui.Alarm
		_ = json.Unmarshal(m.Args, &args)
		if err := c.alarms.cancel(a.M.ID, args.ID); err != nil {
			reply(nil, err)
			return
		}
		reply(map[string]bool{"ok": true}, nil)
	case ui.CapAlarmList:
		reply(c.alarms.of(a.M.ID), nil)
	default:
		c.capNotServed(a, m, reply)
	}
}

// capNotServed answers a capability no case serves: the chain's last
// default, and each area's dispatcher for a capability its outer case
// routes to it but its own switch misses.
func (c *Core) capNotServed(a *App, m ui.Msg, reply func(any, error)) {
	c.appLogf(a, "%s: %s refused: no dispatch case serves it", a.M.ID, m.Cap)
	reply(nil, fmt.Errorf("unknown capability %q: %s", m.Cap, ui.ErrCapNotServed))
}
