package main

import (
	"strings"

	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Subscriptions: the account's, as the system's last sync said
// (StoreState.Subscriptions), what each costs and when it renews or ends;
// a renewal is cancelled (the period paid stays) or resumed through the
// system (store.renew). An app opens the page at its own subscription
// (store.manage: the store app started or opened with
// ui.StoreManageLink), as does the system's notice of its price going
// up, which the page shows under it (a line with Cancel) until paid.

// manageTarget is the app and product ("": the app's first) a link opens
// the page at; ok false for another link.
func manageTarget(link string) (app, product string, ok bool) {
	rest, ok := strings.CutPrefix(link, ui.StoreManageLink)
	if !ok {
		return "", "", false
	}
	app, product, _ = strings.Cut(rest, "/")
	return app, product, true
}

// subsFocus is the page's row of the account's subscription to app's
// product (the line of its price going up, when it has one), "" for none.
func (pg *page) subsFocus(app, product string) string {
	for _, s := range pg.state.Subscriptions {
		if s.App == app && (product == "" || s.Product == product) {
			if s.Rise != nil && s.Ended == 0 {
				return "price:" + s.Original
			}
			return "sub:" + s.Original
		}
	}
	return ""
}

// subOf is the subscription a row of the page is about: its own, or the
// line of its price going up.
func subOf(node string) string {
	_, original, _ := strings.Cut(node, ":")
	return original
}

func (pg *page) subscription(original string) (ui.StoreSubscription, bool) {
	for _, s := range pg.state.Subscriptions {
		if s.Original == original {
			return s, true
		}
	}
	return ui.StoreSubscription{}, false
}

// subsRunning counts the subscriptions that have not ended.
func (pg *page) subsRunning() (n int) {
	for _, s := range pg.state.Subscriptions {
		if s.Ended == 0 {
			n++
		}
	}
	return n
}

func subStanding(s ui.StoreSubscription) string {
	switch {
	case s.Ended != 0:
		return tr.T("Ended on %s", day(s.Ended))
	case s.Renews && s.Failed != 0:
		return tr.T("The payment failed: in force until %s while the store tries again", day(s.Grace))
	case s.Renews:
		return tr.T("%s every %d days · renews on %s", licence.Yuan(s.Price), s.PeriodDays, day(s.Expires))
	case s.Cancelled != 0:
		return tr.T("Cancelled: ends on %s", day(s.Expires))
	}
	return tr.T("Ends on %s", day(s.Expires))
}

// subsScreen is the Subscriptions page, focus on that row ("": the first).
func (pg *page) subsScreen(focus string) ui.Screen {
	s := ui.Screen{ID: "subs", Title: tr.T("Subscriptions"), Focus: focus, Actions: []ui.Action{{ID: "refresh", Label: tr.T("Refresh"), Key: "r"}}}
	if pg.state.Account != "" {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Kario account: %s", pg.state.Account)))
	}
	if pg.state.Problem != "" {
		s.Body = append(s.Body, sdk.Styled(ui.StyleWarn, pg.state.Problem))
	}
	for _, sub := range pg.state.Subscriptions {
		n := ui.Node{Kind: ui.KindItem, ID: "sub:" + sub.Original, Title: tr.T("%s · %s", pg.appName(sub.App), sub.Title), Subtitle: subStanding(sub)}
		switch {
		case sub.Ended != 0:
		case sub.Renews:
			n.Actions = []ui.Action{{ID: "cancel", Label: tr.T("Stop renewing"), Primary: true}}
		case sub.Cancelled != 0:
			n.Actions = []ui.Action{{ID: "resume", Label: tr.T("Renew again"), Primary: true}}
		}
		s.Body = append(s.Body, n)
		if r := sub.Rise; r != nil && sub.Ended == 0 {
			s.Body = append(s.Body, riseNode(sub, r))
		}
	}
	if len(pg.state.Subscriptions) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No subscriptions")))
	}
	return s
}

// riseNode is the line of sub's price going up: from when at what, what it
// costs until then, and Cancel while it renews. It wraps: with a price, a
// period and a day its title is wider than a bar phone's row in every
// language.
func riseNode(sub ui.StoreSubscription, r *ui.StoreRise) ui.Node {
	n := ui.Node{Kind: ui.KindItem, ID: "price:" + sub.Original, Wrap: true,
		Title:    tr.T("Price going up: %s every %d days from %s", licence.Yuan(r.New), r.NewPeriodDays, day(r.From)),
		Subtitle: tr.T("Now %s every %d days", licence.Yuan(r.Old), r.OldPeriodDays)}
	if sub.Renews {
		n.Subtitle = tr.T("Now %s every %d days; cancel before %s to pay no more", licence.Yuan(r.Old), r.OldPeriodDays, day(r.From))
		n.Actions = []ui.Action{{ID: "cancel", Label: tr.T("Stop renewing"), Primary: true}}
	}
	return n
}

// cancelScreen asks before a subscription's renewal is cancelled.
func (pg *page) cancelScreen(s ui.StoreSubscription) ui.Screen {
	what := tr.T("It is not renewed at the end of this period: you keep it until %s, and may resume it until then.", day(s.Expires))
	if s.Failed != 0 {
		what = tr.T("Its period is over and its renewal failed: cancelled, it ends now.")
	}
	return ui.Screen{ID: "cancel:" + s.Original, Title: tr.T("Cancel \"%s\"", s.Title), Body: []ui.Node{
		sdk.Styled(ui.StyleDim, what),
		{Kind: ui.KindItem, ID: "send", Title: tr.T("Stop renewing"),
			Actions: []ui.Action{{ID: "send_cancel", Label: tr.T("Stop renewing"), Primary: true}}},
	}}
}

// subsNode is the purchases section's way to the page, when the account
// has a subscription.
func (pg *page) subsNode() (ui.Node, bool) {
	if len(pg.state.Subscriptions) == 0 {
		return ui.Node{}, false
	}
	return ui.Node{Kind: ui.KindItem, ID: "subs", Title: tr.T("Subscriptions"), Subtitle: tr.T("%d in force", pg.subsRunning()),
		Actions: []ui.Action{{ID: ui.ActionOpen, Label: tr.T("Subscriptions"), Primary: true}}}, true
}
