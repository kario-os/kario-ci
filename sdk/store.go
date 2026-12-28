package sdk

import (
	"encoding/json"

	"github.com/kario-os/kario/ui"
)

// In-app purchases through the store (22-developer-api.md §4.11); the
// manifest asks for "purchase". done runs on the dispatch goroutine.

// Products are the app's in-app products at the store's prices: all of
// them, or those of ids.
func (a *App) Products(ids []string, done func([]ui.StoreProduct, error)) {
	var ps []ui.StoreProduct
	a.Go(ui.CapStoreProducts, ui.StoreProductsArgs{IDs: ids}, &ps, func(err error) { done(ps, err) })
}

// Buy buys quantity (a consumable's, 1 to 99; 0 is 1) of one of the app's
// products. The system shows what it is, its price, the developer and the
// Kario account on its own secure page, takes the payment PIN and the
// payment; done gets the purchase with the store's signed receipt, which
// the app's server checks with the store's keys (package licence), or
// ui.Cancelled(err). ref is the app's own reference, written into the
// receipt. Deliver a consumable, then FinishPurchase it. A purchase whose
// payment page the user left unpaid, or that in minor mode waits for a
// parent, has Status ui.StorePending, its Reason (ui.StoreReasonPayment,
// ui.StoreReasonParent), its Order and no receipt: paid later, it comes as
// a PurchaseUpdate, and so does a parent's decline or no answer.
func (a *App) Buy(product string, quantity int, ref string, done func(ui.StorePurchase, error)) {
	var p ui.StorePurchase
	a.Go(ui.CapStoreBuy, ui.StoreBuyArgs{Product: product, Quantity: quantity, Ref: ref}, &p, func(err error) { done(p, err) })
}

// Purchases are the app's purchases in force (restoring them): products
// kept, subscriptions running, consumables not finished.
func (a *App) Purchases(done func([]ui.StorePurchase, error)) {
	var ps []ui.StorePurchase
	a.Go(ui.CapStorePurchases, nil, &ps, func(err error) { done(ps, err) })
}

// FinishPurchase says a consumable was delivered, one not finished within
// three days is refunded, or that the app took note of a PurchaseUpdate of
// any kind (one without a transaction by its Order), which then stops
// coming.
func (a *App) FinishPurchase(transaction string, done func(error)) {
	a.Go(ui.CapStoreFinish, ui.StoreFinishArgs{Transaction: transaction}, nil, done)
}

// ManageSubscription opens the Store's Subscriptions page at the app's
// subscription to product ("": its first), where the user cancels or
// resumes its renewal; only the app on the screen may. The manifest asks
// for "purchase".
func (a *App) ManageSubscription(product string, done func(error)) {
	var args *ui.StoreManageArgs
	if product != "" {
		args = &ui.StoreManageArgs{Product: product}
	}
	a.Go(ui.CapStoreManage, args, nil, done)
}

// PurchaseUpdate reads the event OnEvent got as a purchase paid after its
// Buy answered ui.StorePending (ui.EventStoreUpdate), a subscription
// renewed (a new Transaction with the same Original), one that ended
// (Status ui.StoreExpired, no receipt) or one whose price goes up (Status
// ui.StorePrice, no receipt, Rise saying how), or a purchase Buy answered
// pending that ended unpaid (Status ui.StoreDeclined or ui.StoreExpired,
// its Order, no transaction). Only one without a Status is to be
// delivered. It comes at once while the app runs, otherwise at its next
// start, and again at every start until the app takes it and calls
// FinishPurchase.
func PurchaseUpdate(name, value string) (ui.StorePurchase, bool) {
	var p ui.StorePurchase
	if name != ui.EventStoreUpdate || json.Unmarshal([]byte(value), &p) != nil || p.Transaction == "" && p.Order == "" {
		return ui.StorePurchase{}, false
	}
	return p, true
}
