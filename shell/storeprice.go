package shell

import (
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/ui"
)

// Price rises (docs/33 §2.4). A sync's answer brings the rises of the
// account's subscriptions' prices not paid yet (licence.PriceNotice). One
// no phone of the account showed yet this phone shows once, as the Store
// app's notification opening its Subscriptions page at the subscription,
// and syncs again at once to say so (licence.HeaderSeen, which the sync's
// statement signs); until the store has heard, every sync says it again.
// The store charges the new price only from the first renewal 7 days
// after it heard. Each app hears once of its own subscription's rise
// (store.update, ui.StorePrice), and the Subscriptions page has a line
// for it, with Cancel.

func riseView(n licence.PriceNotice) *ui.StoreRise {
	return &ui.StoreRise{Old: n.Old, New: n.New, OldPeriodDays: n.OldPeriod, NewPeriodDays: n.NewPeriod, From: n.From, At: n.At}
}

// riseOf is the rise of the subscription s's price the last sync brought,
// nil for none.
func (c *Core) riseOf(s licence.Subscription) *ui.StoreRise {
	for _, n := range c.buyState().Prices {
		if n.Original == s.Original && s.Ended == 0 {
			return riseView(n)
		}
	}
	return nil
}

// priceNotices takes the rises the sync sy brought for the account user:
// their apps not told yet get an update, kept with the others, and one no
// phone showed is notified; shown: the store is to hear so now.
func (c *Core) priceNotices(user string, sy *licence.Sync) (news []buyUpdate, shown bool) {
	st := c.buyState()
	if st.Account != user {
		st.Told, st.Shown = nil, nil
	}
	var told, unheard []string
	for _, n := range sy.Prices {
		told = append(told, n.ID)
		if n.Seen == 0 && slices.Contains(st.Shown, n.ID) {
			unheard = append(unheard, n.ID)
		}
		if slices.Contains(st.Told, n.ID) {
			continue
		}
		txn := n.Original
		for _, s := range sy.Subscriptions {
			if s.Original == n.Original {
				txn = s.Transaction
			}
		}
		news = append(news, buyUpdate{Account: user, App: n.App, Transaction: txn, Status: ui.StorePrice, Original: n.Original, Product: n.Product,
			Rise: riseView(n)})
		c.log.Printf("store: the price of %s of %s goes up (notice %s)", n.Product, n.App, n.ID)
		if n.Seen == 0 && c.notifyRise(n) {
			unheard, shown = append(unheard, n.ID), true
		}
	}
	st.Told, st.Shown = told, unheard
	st.Updates = append(st.Updates, news...)
	return news, shown
}

// notifyRise shows the rise n as the Store app's notification, which
// opens its Subscriptions page at the subscription; false without the
// Store app.
func (c *Core) notifyRise(n licence.PriceNotice) bool {
	store := c.appByID(appStore)
	if store == nil {
		c.log.Printf("store: price notice %s not shown: no Store app", n.ID)
		return false
	}
	name := n.App
	if a := c.appByID(n.App); a != nil {
		name = a.M.Name
	}
	every := func(fen int64, days int) string { return tr.T("%s every %d days", licence.Yuan(fen), days) }
	body := tr.T("%s · %s: %s from %s (now %s). Cancel its renewal in the Store before then to keep from paying more.",
		name, n.Title, every(n.New, n.NewPeriod), time.Unix(n.From, 0).Format("2006-01-02"), every(n.Old, n.OldPeriod))
	c.addNotifArg(store, ui.Notification{ID: "price:" + n.ID, Title: tr.T("A subscription's price goes up"), Body: body},
		ui.StoreManageLink+n.App+"/"+n.Product)
	return true
}

// storeSeenSync syncs to tell the store of the price notices shown.
func (c *Core) storeSeenSync() {
	ids := strings.Join(c.buyState().Shown, ",")
	c.storeSync(func(err error) {
		if err != nil {
			c.log.Printf("store: price notices %s shown, not told yet: %v", ids, err)
		}
	})
}
