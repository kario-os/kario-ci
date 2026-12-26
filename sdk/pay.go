package sdk

import (
	"encoding/json"

	"github.com/kario-os/kario/pay"
	"github.com/kario-os/kario/ui"
)

// RequestPayment hands the system an order string the merchant's server
// made and signed (package pay, 22-developer-api.md §4.10); the system
// hands it to the default payment app, where the user confirms, and done
// gets how it went, on the dispatch goroutine. err is for an order the
// system did not hand over (not this app's, not an order, no payment app);
// cancelled and failed are Results. A paid Result is a hint: deliver once
// the merchant's server has the provider's notify, or a query says paid.
func (a *App) RequestPayment(order string, done func(pay.Result, error)) {
	a.RequestPaymentAs("", order, done)
}

// RequestPaymentAs is RequestPayment for content the app hosts (a
// mini-program): the order must name "<app id>/<origin>".
func (a *App) RequestPaymentAs(origin, order string, done func(pay.Result, error)) {
	payload, _ := json.Marshal(pay.Request{Order: order})
	var res ui.IntentRes
	a.GoAs(origin, ui.CapIntentInvoke, ui.IntentArgs{Action: pay.Action, Payload: string(payload)}, &res, func(err error) {
		if err != nil {
			done(pay.Result{}, err)
			return
		}
		done(pay.ParseResult(res.Result))
	})
}
