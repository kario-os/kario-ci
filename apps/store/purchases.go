package main

import (
	"slices"
	"time"

	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Paid apps: the price in the catalogue, buying through the system
// (store.buyapp, confirmed on the system's secure page), the account's
// purchases as the system last synced them (store.sync) and refunds.

// owned is the account's licence for the app, if it holds one.
func (pg *page) owned(id string) (ui.StoreOwned, bool) {
	for _, o := range pg.state.Owned {
		if o.App == id && o.Product == "" {
			return o, true
		}
	}
	return ui.StoreOwned{}, false
}

// sells: the catalogue has a paid app.
func (pg *page) sells() bool {
	return slices.ContainsFunc(pg.catalog, func(e entry) bool { return e.Paid })
}

func (pg *page) appName(id string) string {
	for _, e := range pg.catalog {
		if e.ID == id {
			return e.Name
		}
	}
	for _, p := range pg.installed {
		if p.ID == id {
			return p.Name
		}
	}
	return id
}

func day(unix int64) string { return time.Unix(unix, 0).Format("2006-01-02") }

// purchaseNodes is the page's section of the account's purchases, with
// the orders left unpaid on the payment page and the purchases waiting for
// a parent (minor mode): those still open, and those that expired, were
// closed (why, when the store let one go) or were declined in the last
// week; none when the catalogue sells nothing and nothing was bought or
// ordered.
func (pg *page) purchaseNodes() []ui.Node {
	if !pg.sells() && len(pg.state.Owned) == 0 && len(pg.state.Open) == 0 && len(pg.state.Lapsed) == 0 && len(pg.state.Subscriptions) == 0 {
		return nil
	}
	out := []ui.Node{sdk.Section(tr.T("Purchases"))}
	if pg.state.Account != "" {
		out = append(out, sdk.Styled(ui.StyleDim, tr.T("Kario account: %s", pg.state.Account)))
	}
	if pg.state.Problem != "" {
		out = append(out, sdk.Styled(ui.StyleWarn, pg.state.Problem))
	}
	for _, o := range pg.state.Owned {
		title := pg.appName(o.App)
		if o.Product != "" {
			title = tr.T("%s · %s", title, o.Product)
		}
		n := ui.Node{Kind: ui.KindItem, ID: "o:" + o.Transaction, Icon: tr.T("B"), Title: title, Subtitle: tr.T("Bought on %s", day(o.Purchased))}
		if o.Expires > 0 {
			n.Subtitle = tr.T("Bought on %s · until %s", day(o.Purchased), day(o.Expires))
		}
		if o.Refundable {
			n.Actions = []ui.Action{{ID: "refund", Label: tr.T("Refund"), Key: "u"}}
		}
		out = append(out, n)
	}
	for _, o := range pg.state.Open {
		sub := tr.T("%s · awaiting payment until %s", licence.Yuan(o.Price), time.Unix(o.Expires, 0).Format("15:04"))
		if o.Reason == ui.StoreReasonParent {
			sub = tr.T("%s · waiting for a parent until %s", licence.Yuan(o.Price), time.Unix(o.Expires, 0).Format("2006-01-02 15:04"))
		}
		out = append(out, ui.Node{Kind: ui.KindItem, ID: "w:" + o.Order, Title: o.Title, Subtitle: sub})
	}
	for _, o := range pg.state.Lapsed {
		n := ui.Node{Kind: ui.KindItem, ID: "x:" + o.Order, Title: o.Title, Subtitle: tr.T("Not paid: the order expired on %s", day(o.Ended))}
		switch {
		case o.Status == ui.StoreDeclined:
			n.Subtitle = tr.T("Not bought: a parent declined it on %s", day(o.Ended))
		case o.Reason == ui.StoreReasonParent:
			n.Subtitle = tr.T("Not bought: no parent answered by %s", day(o.Ended))
		case o.Why == licence.OrderWhyRenewed:
			n.Subtitle = tr.T("Not charged: the subscription had already renewed; the order was closed on %s", day(o.Ended))
		case o.Why == licence.OrderWhyRenewedRefunded:
			n.Subtitle = tr.T("Refunded: the subscription had already renewed; the order was closed on %s", day(o.Ended))
		case o.Status != licence.OrderExpired:
			n.Subtitle = tr.T("Not paid: the order was closed on %s", day(o.Ended))
		}
		out = append(out, n)
	}
	if len(pg.state.Owned) == 0 && pg.state.Account != "" {
		out = append(out, sdk.Styled(ui.StyleDim, tr.T("Nothing bought with this account yet")))
	}
	if n, ok := pg.subsNode(); ok {
		out = append(out, n)
	}
	return out
}

// refundScreen asks for a purchase's money back.
func (pg *page) refundScreen(o ui.StoreOwned) ui.Screen {
	return ui.Screen{ID: "refund:" + o.Transaction, Title: tr.T("Refund \"%s\"", pg.appName(o.App)), Body: []ui.Node{
		sdk.Styled(ui.StyleDim, tr.T("Within %d hours of buying, a refund is automatic once per purchase and up to %d a year; the purchase is then taken back. Otherwise the store's staff decide.",
			int(licence.RefundWindow/time.Hour), licence.RefundsPerYear)),
		{Kind: ui.KindInput, ID: "reason", Placeholder: tr.T("Reason (optional)"), Submit: "send_refund"},
		{Kind: ui.KindItem, ID: "send", Title: tr.T("Ask for a refund"),
			Actions: []ui.Action{{ID: "send_refund", Label: tr.T("Refund"), Primary: true}}},
	}}
}
