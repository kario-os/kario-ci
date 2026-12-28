package shell

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/kario-os/kario/pay"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// Intents (Android's startActivityForResult, iOS's payment sheet handed to
// another app): an app asks for an action another app performs, such as
// paying from a chat with the wallet, and gets the result back. Apps declare
// the actions they handle in their manifest (intents); the system lists
// them (one is opened at once), opens the chosen one with an
// "intent:<json>" deep link naming the caller, and hands its intent.reply
// back to the caller, whom it brings back to the screen. The handler
// confirms with the user itself (the wallet with the trusted confirmation);
// the caller learns which app answered, nothing about the others.
//
// A payment by order (pay.Request, 22-developer-api.md §4.10) goes further:
// the order must name the caller (a mini-program by its own identity), the
// payment app gets the order and nothing else the caller sent, the default
// payment app (the card pack's) gets it without a chooser when it handles
// "pay", and the caller
// always hears a pay.Result with the order's numbers: paid, cancelled, or
// failed (also when the payment app ended or did not answer in time).

// intentTimeout: a request the handler did not answer by then is cancelled.
const (
	intentTimeout    = 5 * time.Minute
	intentPayloadMax = 4 << 10
)

type IntentDecl = ui.IntentDecl

func (m *Manifest) handles(action string) (IntentDecl, bool) {
	for _, d := range m.Intents {
		if d.Action == action {
			return d, true
		}
	}
	return IntentDecl{}, false
}

type pendingIntent struct {
	id             string
	caller, target *App
	reply          func(any, error)
	due            time.Time
	// order: a payment by order, answered with a pay.Result.
	order *pay.Order
}

// invokeIntent is app a's request, or its mini-program origin's.
func (c *Core) invokeIntent(a *App, origin string, args ui.IntentArgs, reply func(any, error)) {
	switch {
	case args.Action == "" || len(args.Action) > 32:
		reply(nil, errors.New("an intent needs an action of at most 32 bytes"))
		return
	case len(args.Payload) > intentPayloadMax || len([]rune(args.What)) > 64:
		reply(nil, errors.New("the payload is at most 4096 bytes, what at most 64 characters"))
		return
	}
	from, fromName := permKey(a, origin), a.M.Name
	if origin != "" {
		fromName = origin
	}
	var order *pay.Order
	if args.Action == pay.Action {
		o, payload, ok, err := pay.Requested(args.Payload)
		switch {
		case err != nil:
			reply(nil, err)
			return
		case ok && o.App != from:
			reply(nil, fmt.Errorf("the order is for %s, not for %s", o.App, from))
			return
		case ok:
			// Neither an amount beside the order nor a description of the
			// caller's reaches the screen.
			order, args.Payload, args.What = &o, payload, ""
		}
	}
	var targets []*App
	label := ""
	for _, t := range c.apps {
		if d, ok := t.M.handles(args.Action); ok && t != a && !c.minorHidden(t) {
			targets = append(targets, t)
			label = d.Label
		}
	}
	if len(targets) == 0 {
		reply(nil, errors.New(ui.ErrNoHandler))
		return
	}
	sort.SliceStable(targets, func(i, j int) bool { return targets[i].M.Order < targets[j].M.Order })
	open := func(t *App) {
		switch {
		case t == nil && order != nil:
			reply(payRes(order.Result("", pay.StatusCancelled, "")), nil)
			return
		case t == nil:
			reply(nil, errors.New(ui.ErrCancelled))
			return
		}
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		p := &pendingIntent{id: hex.EncodeToString(b), caller: a, target: t, reply: reply, due: c.now().Add(intentTimeout), order: order}
		if c.intents == nil {
			c.intents = map[string]*pendingIntent{}
		}
		c.intents[p.id] = p
		raw, _ := json.Marshal(ui.Intent{ID: p.id, Action: args.Action, Payload: args.Payload, From: from, FromName: fromName})
		c.log.Printf("%s: intent %s (%s) to %s", from, args.Action, p.id, t.M.ID)
		c.Launch(t, ui.IntentPrefix+string(raw))
	}
	choose := func() {
		if len(targets) == 1 {
			open(targets[0])
			return
		}
		what := args.What
		if what == "" {
			what = args.Action
		}
		title := tr.T("Choose an app")
		if label != "" {
			title = tr.T("Which app to %s?", label)
		}
		said := func(q func(string) string) string {
			return tr.T("“%s” asks to %s", q(promptLine(fromName, maxOrigin)), q(promptLine(what, promptText)))
		}
		c.pushOverlay(&shareOverlay{from: a, title: title, said: said, targets: targets, done: open})
	}
	if order == nil {
		choose()
		return
	}
	c.defaultPayment(func(id string) {
		if !a.running {
			reply(nil, errors.New(ui.ErrCancelled))
			return
		}
		for _, t := range targets {
			if t.M.ID == id {
				open(t)
				return
			}
		}
		choose()
	})
}

// defaultPayment is the default payment app (the card pack's, nfcd's
// ui.NFCState.DefaultPayment): nfcd's answer, else the last one the Shell
// had, "" with none.
func (c *Core) defaultPayment(done func(id string)) {
	var st ui.NFCState
	c.nfcCall(svc.NFCState, nil, &st, func(err error) {
		if err != nil {
			done(c.nfc.state.DefaultPayment)
			return
		}
		done(st.DefaultPayment)
	})
}

// payRes is intent.invoke's result for an order.
func payRes(r pay.Result) ui.IntentRes {
	raw, _ := json.Marshal(r)
	return ui.IntentRes{App: r.App, OK: r.Status == pay.StatusPaid, Result: string(raw)}
}

// replyIntent is the handler's answer: only the app the request went to
// gives it, once; the caller comes back to the screen.
func (c *Core) replyIntent(t *App, args ui.IntentReplyArgs) error {
	p := c.intents[args.ID]
	if p == nil || p.target != t {
		return errors.New("no such intent for this app")
	}
	delete(c.intents, args.ID)
	if len(args.Result) > intentPayloadMax {
		args.Result = ""
		args.OK = false
	}
	res := ui.IntentRes{App: t.M.ID, OK: args.OK, Result: args.Result}
	if p.order != nil {
		res = payRes(p.order.Answered(t.M.ID, args.OK, args.Result))
	}
	p.reply(res, nil)
	c.log.Printf("%s: intent %s answered by %s (ok %v)", p.caller.M.ID, p.id, t.M.ID, res.OK)
	if p.caller.running && c.fg == t {
		c.setForeground(p.caller)
	}
	return nil
}

// endIntents cancels the requests that went to t (it ended), or, with t
// nil, those past their time. A payment fails instead: the payment app may
// have paid, and the caller asks its server.
func (c *Core) endIntents(t *App) {
	now := c.now()
	for id, p := range c.intents {
		if p.target == t || (t == nil && now.After(p.due)) || !p.caller.running {
			delete(c.intents, id)
			if p.order != nil && p.caller.running {
				why := pay.ReasonTimeout
				if p.target == t {
					why = pay.ReasonEnded
				}
				p.reply(payRes(p.order.Result(p.target.M.ID, pay.StatusFailed, why)), nil)
				continue
			}
			p.reply(nil, errors.New(ui.ErrCancelled))
		}
	}
}
