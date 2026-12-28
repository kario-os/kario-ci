package shell

import (
	"cmp"
	"errors"
	"slices"
	"time"

	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/ui"
)

// Subscriptions (docs/07 §8). One the store renews by itself is charged
// at the end of each period through the agreement the buyer gave on the
// purchase page; a failed renewal leaves it in force for its grace
// (licence.Grace) while the store tries again. A receipt says until when
// it counts by itself (its period's end, or its grace's for one that
// renews), and the latest sync where the subscription stands (cancelled,
// ended); store.purchases weighs both against storeNow, the phone's clock
// not let run behind the latest time the store signed, so a phone offline
// tells an app that the subscription ended once that time passed. A sync
// that brings a renewal or an end tells the app (store.update). An app
// opens the store app's Subscriptions page at its own subscription
// (store.manage), where the user cancels its renewal or resumes it
// (store.renew). renewRemind before the store renews one by itself the
// Shell reminds the user of it, once a period (remindRenewals).

const appStore = "com.phone.store"

// renewRemind is how long before a subscription renews by itself the user
// is reminded of it: China's Measures for the Supervision of Online
// Transactions (article 18) ask for a conspicuous reminder five days
// before an automatic renewal.
const renewRemind = 5 * 24 * time.Hour

// renewNotif is the ID of the Store's notice of a subscription's renewal,
// by its original transaction.
const renewNotif = "renew:"

// subTerms is how a subscription's receipt counts: until when, whether the
// store renews it, and until when it stays in force past its period while
// that renewal is late or failed (0: not). The latest sync's word on the
// subscription counts over the receipt's own dates when it is about that
// period or a later one: an earlier period ends with itself; cancelled
// since, the period's end; ended, then.
func (c *Core) subTerms(rc *licence.Receipt) (until int64, renews bool, grace int64) {
	for _, s := range c.buyState().Subs {
		switch {
		case s.Original != rc.Original || s.Expires < rc.Expires:
			continue
		case s.Transaction != rc.Transaction:
			return rc.Expires, false, 0
		case s.Ended != 0:
			return min(rc.Until(), s.Ended), false, 0
		case !s.Renews:
			return rc.Expires, false, 0
		}
		return rc.Until(), rc.Grace != 0, rc.Grace
	}
	return rc.Until(), rc.Grace != 0, rc.Grace
}

// subscriptionUpdates are the account user's subscription updates a sync
// brings, kept for their apps: the renewals among the receipts rcs the
// phone did not hold, and the ends among subs of subscriptions the last
// sync had running. A phone's first sync of the account brings none.
func (c *Core) subscriptionUpdates(user string, rcs []string, subs []licence.Subscription) []buyUpdate {
	st := c.buyState()
	if st.Account != user || st.Synced == 0 {
		return nil
	}
	v := c.licenceVerifier()
	held := map[string]bool{}
	for _, raw := range st.Receipts {
		if rc, err := v.Receipt([]byte(raw)); err == nil {
			held[rc.Transaction] = true
		}
	}
	kept := func(txn, status string) bool {
		return slices.ContainsFunc(st.Updates, func(u buyUpdate) bool { return u.Transaction == txn && u.Status == status })
	}
	var news []buyUpdate
	for _, raw := range rcs {
		rc, err := v.Receipt([]byte(raw))
		if err != nil || rc.Kind != licence.KindSubscription || rc.Original == rc.Transaction || held[rc.Transaction] || kept(rc.Transaction, "") {
			continue
		}
		news = append(news, buyUpdate{Account: user, App: rc.App, Transaction: rc.Transaction, Receipt: raw})
	}
	for _, s := range subs {
		was := slices.IndexFunc(st.Subs, func(p licence.Subscription) bool { return p.Original == s.Original })
		if s.Ended == 0 || was < 0 || st.Subs[was].Ended != 0 || kept(s.Transaction, ui.StoreExpired) {
			continue
		}
		news = append(news, buyUpdate{Account: user, App: s.App, Transaction: s.Transaction, Status: ui.StoreExpired, Original: s.Original,
			Product: s.Product, Ended: s.Ended})
	}
	for _, u := range news {
		c.log.Printf("store: %s %s of %s for its app", u.Transaction, cmp.Or(u.Status, "renewed"), u.App)
	}
	st.Updates = append(st.Updates, news...)
	return news
}

// storeManage opens the store app's Subscriptions page at the asking app's
// subscription to product ("": its first), over the app on the screen.
func (c *Core) storeManage(a *App, product string, reply func(any, error)) {
	if product != "" {
		if err := licence.CheckProduct(product); err != nil {
			reply(nil, err)
			return
		}
	}
	store := c.appByID(appStore)
	switch {
	case store == nil:
		reply(nil, errors.New(tr.T("The Store app is not installed")))
		return
	case c.fg != a:
		reply(nil, errors.New(tr.T("Only the app on the screen opens the Store")))
		return
	}
	link := ui.StoreManageLink + a.M.ID
	if product != "" {
		link += "/" + product
	}
	reply(nil, nil)
	c.Launch(store, link)
}

// storeRenew turns a subscription's renewal off or on at the store, then
// syncs: the answer is the account's purchases as the store app shows
// them.
func (c *Core) storeRenew(args ui.StoreRenewArgs, reply func(any, error)) {
	user, base, err := c.storeAccount()
	if err != nil {
		reply(nil, err)
		return
	}
	var res licence.Subscription
	req := licence.RenewalRequest{Original: args.Original, Renew: args.Renew}
	c.storeCall(user, base, "", "POST", "/v1/store/subscriptions", nil, req, &res, func(_ *storeWho, err error) {
		if err != nil {
			reply(nil, err)
			return
		}
		c.log.Printf("store: renewal of %s %v", args.Original, args.Renew)
		c.storeSync(func(err error) { reply(c.storeStateView(err), nil) })
	})
}

// renewTick looks for renewals to remind of with the housekeeping, once a
// minute by the Shell's clock (moved on, at once), from the first unlock.
func (c *Core) renewTick() {
	now := c.now()
	if c.cred.locked || ago(now, c.buy.remindAt) < time.Minute {
		return
	}
	c.buy.remindAt = now
	if c.remindRenewals() {
		c.saveBuy()
	}
}

// remindRenewals reminds the account user of each subscription the store
// renews by itself once its renewal is renewRemind away or less: one
// notice a period in the Store's name, saying what it is, the price, when
// and how to stop it, which opens the Store's Subscriptions page at it
// (store.manage's link). It goes by the last sync's dates against
// storeNow, so offline too; the periods reminded are kept
// (buyState.Reminded) until they end, so neither another sync nor a
// restart reminds again. A subscription the last sync says no longer
// renews (cancelled, the price rose) takes its notice back; a minor's
// never renews by itself. It says whether the state changed, for the
// caller to save.
func (c *Core) remindRenewals() bool {
	st, now := c.buyState(), c.storeNow()
	changed := false
	for txn, end := range st.Reminded {
		if end <= now || slices.ContainsFunc(st.Subs, func(s licence.Subscription) bool { return s.Transaction == txn && s.Ended != 0 }) {
			delete(st.Reminded, txn)
			changed = true
		}
	}
	acct, store := c.karioAccount(), c.appByID(appStore)
	if acct == nil || st.Account != acct.User || store == nil {
		return changed
	}
	for _, s := range st.Subs {
		switch {
		case !s.Renews:
			if c.locDropNotif(store, renewNotif+s.Original) {
				c.updateLight()
				if c.sys != nil {
					c.refreshSystemTop()
				}
			}
			continue
		case s.Expires <= now || s.Expires-now > int64(renewRemind/time.Second) || st.Reminded[s.Transaction] != 0:
			continue
		}
		if st.Reminded == nil {
			st.Reminded = map[string]int64{}
		}
		st.Reminded[s.Transaction], changed = s.Expires, true
		name := s.App
		if a := c.appByID(s.App); a != nil {
			name = a.M.Name
		} else if o, ok := st.Offers[s.App]; ok && o.Name != "" {
			name = o.Name
		}
		at := time.Unix(s.Expires, 0).In(c.zone())
		title := tr.T("Subscription renews by itself on %s", at.Format("2006-01-02")+" "+c.clockText(at))
		body := tr.T("%s: %s for another %d days. To stop it, open this and cancel the renewal in the Store.",
			name+" · "+cmp.Or(s.Title, s.Product), licence.Yuan(s.Price), s.Period)
		c.addNotifArg(store, ui.Notification{ID: renewNotif + s.Original, Title: title, Body: body}, ui.StoreManageLink+s.App+"/"+s.Product)
		c.log.Printf("store: reminded of the renewal of %s %s at %d (%s)", s.App, s.Product, s.Expires, s.Transaction)
	}
	return changed
}

// remindedAtPurchase: a subscription bought on this phone that the store
// renews by itself within renewRemind was told so on the purchase page
// (every N days, renewed by itself until cancelled in the Store), which
// is that renewal's reminder: its period gets no notice.
func (c *Core) remindedAtPurchase(raw string) {
	rc, err := c.licenceVerifier().Receipt([]byte(raw))
	if err != nil || rc.Kind != licence.KindSubscription || rc.Grace == 0 || rc.Expires-c.storeNow() > int64(renewRemind/time.Second) {
		return
	}
	st := c.buyState()
	if st.Reminded == nil {
		st.Reminded = map[string]int64{}
	}
	st.Reminded[rc.Transaction] = rc.Expires
}
