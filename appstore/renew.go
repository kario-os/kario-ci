package appstore

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/licence"
)

// Subscriptions (docs/07 §8). One the buyer agreed to have renewed, with
// a payment institution that renews (Renewals), is charged again through
// that agreement at the end of each period, the renewal a transaction
// like a purchase (NoticeRenewed); a charge refused is tried again every
// licence.RenewRetry while the subscription stays in force for its grace
// (licence.Grace, signed in its licence and receipt), and at the grace's
// end it expires; a charge the institution does not answer is asked again
// under the same order until chargeWait past the grace's end, and one
// still unanswered when its subscription ends (cancelled, refunded) or is
// bought again by hand is closed with the institution (closeRenewals).
// A renewal recorded while an order by hand of the subscription is still
// open closes that order the same way, so that the period is not paid
// twice (letGoByHand), and the phone asking about it is told why.
// Its price is what it paid until its subscriber was told of a rise
// (pricerise.go).
// One not renewed by itself (no agreement, the user cancelled, the
// product no longer sold for its period, the app taken off the store)
// expires with its period. Expiring is a transaction too
// (subscription.Ended, NoticeExpired, not told when found NoticeRetry
// after the end), and the account's phones are pushed to sync. The store
// renews the subscriptions due when its owner calls Renew (every minute)
// and an account's at its phone's sync.

// orderRenewing is a renewal being charged: in purchases.json only.
const orderRenewing = "renewing"

// orderRefunded is a renewal paid once its subscription let it go, or an
// order by hand paid once a renewal let it go, its money given back
// (closeRenewals, giveBack): in purchases.json only.
const orderRefunded = "refunded"

// chargeWait is how long past a subscription's grace the store asks again
// a renewal's charge the payment institution has not answered (an error,
// or neither paid nor closed). Then it closes the order with the
// institution, and only once the institution says so records it closed:
// the subscription ends as a failed payment; found paid, it is renewed;
// not answered, the close is asked again at the next sweep.
const chargeWait = 24 * time.Hour

// Why a subscription ended.
const (
	whyExpired   = "expired"
	whyCancelled = "cancelled"
	whyFailed    = "the payment failed"
	whyRefunded  = "refunded"
	whyNotSold   = "no longer sold"
	whyTakenOff  = "the app was taken off the store"
)

// subscription is where a subscription stands, by its first transaction:
// Txn is its latest period's, Period that period's days, Agreement the
// payment institution's for its renewals ("" for none: it ends with its
// period). Cancelled: when the user turned its renewal off. Failed: when
// the renewal due was first refused, Tries how many charges it took,
// NextTry when to charge again, Renewal the renewal order being charged.
// Ended: when it stopped being in force, and Why.
type subscription struct {
	Original  string `json:"original"`
	Account   string `json:"account"`
	App       string `json:"app"`
	Product   string `json:"product"`
	Txn       string `json:"transaction"`
	Period    int    `json:"period_days"`
	Agreement string `json:"agreement,omitempty"`
	Cancelled int64  `json:"cancelled,omitempty"`
	Failed    int64  `json:"failed,omitempty"`
	Tries     int    `json:"tries,omitempty"`
	NextTry   int64  `json:"next_try,omitempty"`
	Renewal   string `json:"renewal,omitempty"`
	Ended     int64  `json:"ended,omitempty"`
	Why       string `json:"why,omitempty"`
}

// keptEnded is how long a subscription that ended is still listed to the
// account's phones.
const keptEnded = 30 * 86400

func (s *Server) renewals() Renewals {
	rn, _ := s.Payments.(Renewals)
	return rn
}

// subFlight marks the subscription in s.inflight while a renewal of it is
// charged.
func subFlight(original string) string { return "sub:" + original }

// trackSubscriptions keeps a subscription bought before the store kept
// them: renewed by hand, ended when its period did.
func (s *Server) trackSubscriptions(now time.Time) {
	for _, id := range slices.Sorted(maps.Keys(s.buy.Txns)) {
		t := s.buy.Txns[id]
		if t.Kind != licence.KindSubscription || t.Refunded != 0 || s.buy.Subs[t.Original] != nil {
			continue
		}
		last := s.latestSubscription(t.Account, t.App, t.Product)
		if last.Original != t.Original {
			continue
		}
		p, _ := s.productOf(t.App, t.Product)
		sub := &subscription{Original: t.Original, Account: t.Account, App: t.App, Product: t.Product, Txn: last.ID, Period: cmp.Or(p.Period, 30)}
		if last.Expires <= now.Unix() {
			sub.Ended, sub.Why = last.Expires, whyExpired
		}
		s.buy.Subs[t.Original] = sub
	}
}

// subscribed records t, a subscription's new period of period days: by
// hand (a purchase, not a renewal) with its own agreement, which replaces
// the one before, and the renewal being charged let go; a renewal of one
// that renews by itself lets go of its orders by hand still open.
func (s *Server) subscribed(t *txn, period int, agreement string, byHand bool) {
	sub := s.buy.Subs[t.Original]
	if sub == nil {
		sub = &subscription{Original: t.Original, Account: t.Account, App: t.App, Product: t.Product}
		s.buy.Subs[t.Original] = sub
	}
	if byHand {
		if sub.Agreement != "" && sub.Agreement != agreement {
			s.buy.EndAgreements = append(s.buy.EndAgreements, sub.Agreement)
		}
		sub.Agreement, sub.Cancelled = agreement, 0
		s.letGo(sub, t.Purchased)
	}
	sub.Txn, sub.Period = t.ID, period
	sub.Failed, sub.Tries, sub.NextTry, sub.Renewal, sub.Ended, sub.Why = 0, 0, 0, "", 0, ""
	if !byHand && s.renewBlocked(sub, t) == "" {
		s.letGoByHand(t)
	}
}

// letGoByHand lets go of the account's orders by hand of the subscription
// the renewal t renewed that are still open (opened while it could be
// bought by hand, as in its grace, and not paid yet): closed with the
// institution from t on (closeRenewals), never fulfilled, their money
// given back once paid.
func (s *Server) letGoByHand(t *txn) {
	for id, o := range s.buy.Orders {
		if o.Account == t.Account && o.App == t.App && o.Product == t.Product && o.Kind == licence.KindSubscription && o.Renewal == "" &&
			letGoOpen(o) {
			s.buy.CloseRenewals[id] = t.Purchased
		}
	}
}

// renewing: the account's subscription to the product renews by itself
// without trouble, or its renewal is being charged, so that buying it by
// hand would pay twice. One whose renewal failed may be bought by hand.
func (s *Server) renewing(account, app, product string) bool {
	t := s.latestSubscription(account, app, product)
	if t == nil {
		return false
	}
	sub := s.buy.Subs[t.Original]
	return sub != nil && sub.Txn == t.ID && sub.Ended == 0 && (sub.Renewal != "" || sub.Failed == 0 && s.renewBlocked(sub, t) == "")
}

// graceEnd is until when sub, renewing by itself, stays in force after
// its latest period t while the renewal fails.
func graceEnd(sub *subscription, t *txn) int64 {
	if t.Grace > t.Expires {
		return t.Grace
	}
	return t.Expires + int64(licence.Grace(sub.Period)/time.Second)
}

// subUntil is until when the subscription's transaction t is in force: an
// earlier period than the latest, until its end; the latest, until its
// grace's end while the store renews it, else its period's, or when it
// ended.
func (s *Server) subUntil(t *txn) int64 {
	sub := s.buy.Subs[t.Original]
	switch {
	case sub == nil || sub.Txn != t.ID:
		return t.Expires
	case sub.Ended != 0:
		return min(sub.Ended, max(t.Expires, t.Grace))
	case s.renewBlocked(sub, t) != "":
		return t.Expires
	}
	return graceEnd(sub, t)
}

// renewBlocked is why sub does not renew at the end of its latest period
// t, "" when it does: then at renewalPrice.
func (s *Server) renewBlocked(sub *subscription, t *txn) string {
	p, ok := s.productOf(sub.App, sub.Product)
	switch {
	case sub.Cancelled != 0:
		return whyCancelled
	case sub.Agreement == "" || s.renewals() == nil:
		return whyExpired
	case s.catalog[sub.App].ID == "":
		return whyTakenOff
	case !ok || p.Kind != licence.KindSubscription || p.Period != sub.Period:
		return whyNotSold
	}
	return ""
}

// subView is sub as the account's phones see it.
func (s *Server) subView(sub *subscription, now time.Time) licence.Subscription {
	t := s.buy.Txns[sub.Txn]
	p, _ := s.productOf(sub.App, sub.Product)
	v := licence.Subscription{Original: sub.Original, Transaction: t.ID, App: sub.App, Product: sub.Product, Title: p.Title, Price: t.Price,
		Period: max(sub.Period, 1), Expires: t.Expires, Failed: sub.Failed, Ended: sub.Ended}
	if sub.Agreement != "" {
		v.Cancelled = sub.Cancelled
	}
	if sub.Ended == 0 && s.renewBlocked(sub, t) == "" {
		v.Renews, v.Price, v.Grace = true, s.renewalPrice(sub, t), graceEnd(sub, t)
	}
	return v
}

// subscriptionsOf are the account's subscriptions for its phones: those
// in force, the soonest period's end first, then those that ended within
// keptEnded, the latest end first.
func (s *Server) subscriptionsOf(account string, now time.Time) []licence.Subscription {
	var out []licence.Subscription
	for _, sub := range s.buy.Subs {
		if sub.Account == account && s.buy.Txns[sub.Txn] != nil && (sub.Ended == 0 || now.Unix()-sub.Ended < keptEnded) {
			out = append(out, s.subView(sub, now))
		}
	}
	slices.SortFunc(out, func(a, b licence.Subscription) int {
		return cmp.Or(cmp.Compare(min(a.Ended, 1), min(b.Ended, 1)), cmp.Compare(b.Ended, a.Ended), cmp.Compare(a.Expires, b.Expires),
			strings.Compare(a.Original, b.Original))
	})
	return out
}

// Renew renews, tries again or ends the subscriptions due, and closes the
// renewals and ends the agreements of those that ended with the payment
// institution. A store calls it every minute or so, once Payments is set.
func (s *Server) Renew() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.buyErr != nil {
		return
	}
	if s.renewDue("", "", s.now()) {
		s.saveBuy()
	}
}

// charge is a renewal to charge through the agreement, or to close with
// the institution (close: unanswered past chargeWait).
type charge struct {
	sub, order, agreement, title string
	price                        int64
	close                        bool
	st                           string
	err                          error
}

// renewDue renews, tries again or ends the subscriptions (of account, ""
// for all) past their period, and the account's phones but except are
// pushed to sync after a change; it says whether anything changed (s.mu
// is let go meanwhile). A renewal being charged is left as it is while
// Payments renews no subscriptions.
func (s *Server) renewDue(account, except string, now time.Time) bool {
	changed := s.closeRenewals(account, now)
	if s.endAgreements() {
		changed = true
	}
	rn := s.renewals()
	var charges []*charge
	pushed := map[string]bool{}
	for _, id := range slices.Sorted(maps.Keys(s.buy.Subs)) {
		sub := s.buy.Subs[id]
		t := s.buy.Txns[sub.Txn]
		if account != "" && sub.Account != account || sub.Ended != 0 || t == nil || now.Unix() < t.Expires ||
			s.inflight[subFlight(id)] != nil || s.inflight[t.ID] != nil || t.Refunding != 0 {
			continue
		}
		c, done := s.renewalDue(sub, t, now)
		if c != nil && rn == nil {
			if s.unasked(s.buy.Orders[c.order], now) {
				changed = true
			}
			c = nil
		}
		if c != nil {
			charges = append(charges, c)
		}
		if done || c != nil {
			changed = true
		}
		if done {
			pushed[sub.Account] = true
		}
	}
	if len(charges) > 0 {
		for _, c := range charges {
			s.begin(subFlight(c.sub))
		}
		s.saveBuy()
		pay := s.Payments
		s.outside(func() {
			for _, c := range charges {
				if c.close {
					c.st, c.err = pay.Close(c.order)
				} else {
					c.st, c.err = rn.Charge(c.agreement, c.order, c.price, c.title)
				}
			}
		})
		for _, c := range charges {
			s.end(subFlight(c.sub))
			if s.charged(c, now) {
				pushed[s.buy.Subs[c.sub].Account] = true
			}
		}
	}
	for _, a := range slices.Sorted(maps.Keys(pushed)) {
		s.pushAccount(a, except, now)
	}
	return changed
}

// renewalDue is what sub, past its latest period t, does now: a charge of
// its renewal (a new one, or the one being charged asked again, closed
// once unanswered chargeWait past the grace's end), or done when it
// ended.
func (s *Server) renewalDue(sub *subscription, t *txn, now time.Time) (*charge, bool) {
	n := now.Unix()
	if sub.Renewal == "" {
		if why := s.renewBlocked(sub, t); why != "" {
			end := t.Expires
			if sub.Failed != 0 {
				end = min(n, graceEnd(sub, t))
			}
			s.endSub(sub, t, end, why, now)
			return nil, true
		}
		if n >= graceEnd(sub, t) {
			s.endSub(sub, t, graceEnd(sub, t), whyFailed, now)
			return nil, true
		}
		if sub.NextTry > n {
			return nil, false
		}
		sub.Tries++
		o := &order{ID: renewalID(sub.Original, t.Expires, sub.Tries), Account: sub.Account, App: sub.App, Product: sub.Product,
			Kind: licence.KindSubscription, Quantity: 1, Price: s.renewalPrice(sub, t), Created: n, Status: orderRenewing, Renewal: sub.Original, Agreement: sub.Agreement}
		s.buy.Orders[o.ID] = o
		sub.Renewal = o.ID
	}
	o := s.buy.Orders[sub.Renewal]
	if o == nil {
		sub.Renewal = ""
		return nil, false
	}
	title := s.catalog[sub.App].Name
	if p, ok := s.productOf(sub.App, sub.Product); ok {
		title += " · " + p.Title
	}
	return &charge{sub: sub.Original, order: o.ID, agreement: o.Agreement, title: title, price: o.Price,
		close: n >= graceEnd(sub, t)+int64(chargeWait/time.Second)}, false
}

// renewalID names the renewal of the period ending at expires, the tries'
// charge: the same for that charge asked again, so that the institution
// takes it once.
func renewalID(original string, expires int64, tries int) string {
	return fmt.Sprintf("r%s-%s-%d", strings.TrimPrefix(original, "t"), strconv.FormatInt(expires, 36), tries)
}

// charged is the institution's answer to a renewal's charge or close:
// paid, the renewal is fulfilled; closed (refused), tried again in
// licence.RenewRetry until the grace ends. Not answered (an error, or
// neither paid nor closed), the next sweep asks again. One its
// subscription let go meanwhile (bought again by hand) is left to
// closeRenewals. It says whether the account's phones are to sync.
func (s *Server) charged(c *charge, now time.Time) bool {
	sub, o := s.buy.Subs[c.sub], s.buy.Orders[c.order]
	if sub == nil || o == nil || o.Status != orderRenewing || sub.Renewal != o.ID {
		return false
	}
	n := now.Unix()
	if c.err == nil && c.st != licence.OrderPaid && c.st != licence.OrderClosed {
		c.err = fmt.Errorf("it said %q", c.st)
	}
	if c.err != nil {
		o.Unanswered = cmp.Or(o.Unanswered, n)
		what := "charge"
		if c.close {
			what = "close"
		}
		log.Printf("renewal %s of %s: the payment service: %v (its %s not answered for %s)", o.ID, sub.Original, c.err, what,
			time.Duration(n-o.Unanswered)*time.Second)
		return false
	}
	if c.st == licence.OrderPaid {
		if err := s.fulfil(o, now); err != nil {
			log.Printf("renewal %s paid, not fulfilled: %v", o.ID, err)
		}
		return false
	}
	t := s.buy.Txns[sub.Txn]
	o.Status, sub.Renewal = licence.OrderClosed, ""
	sub.NextTry = n + int64(licence.RenewRetry/time.Second)
	if c.close {
		log.Printf("renewal %s of %s closed: the payment service did not answer its charge for %s", o.ID, sub.Original,
			time.Duration(n-cmp.Or(o.Unanswered, o.Created))*time.Second)
	} else {
		log.Printf("renewal %s of %s refused (try %d)", o.ID, sub.Original, sub.Tries)
	}
	if sub.Ended == 0 && t != nil && n >= graceEnd(sub, t) {
		s.endSub(sub, t, graceEnd(sub, t), whyFailed, now)
		return true
	}
	if sub.Failed == 0 && t != nil {
		sub.Failed = n
		s.notify(t, licence.NoticeRenewFailed, now)
		return true
	}
	return false
}

// endSub ends sub at end (why), its agreement left to end with the
// institution and the renewal being charged let go; the developer is told
// it expired, unless it was refunded (that notice said it), the notice
// loop told already (t.Ended), or the end is found NoticeRetry or more
// after it, as endSubscriptions does not tell either (a store stopped that
// long). The caller pushes the account's phones.
func (s *Server) endSub(sub *subscription, t *txn, end int64, why string, now time.Time) {
	s.letGo(sub, now.Unix())
	sub.Ended, sub.Why, sub.NextTry = end, why, 0
	if sub.Agreement != "" {
		s.buy.EndAgreements = append(s.buy.EndAgreements, sub.Agreement)
		sub.Agreement = ""
	}
	if why != whyRefunded && t.Receipt != "" && !t.Ended {
		t.Ended = true
		if now.Unix()-end < int64(NoticeRetry/time.Second) {
			s.notify(t, licence.NoticeExpired, now)
		}
	}
	log.Printf("subscription %s of %s %s ended: %s", sub.Original, sub.App, sub.Product, why)
}

// endAgreements ends the agreements left to end with the institution
// (s.mu is let go meanwhile); one it did not end is tried again later.
func (s *Server) endAgreements() bool {
	rn := s.renewals()
	if rn == nil || len(s.buy.EndAgreements) == 0 || s.inflight["agreements"] != nil {
		return false
	}
	ids := slices.Clone(s.buy.EndAgreements)
	errs := make([]error, len(ids))
	s.begin("agreements")
	s.outside(func() {
		for i, a := range ids {
			errs[i] = rn.EndAgreement(a)
		}
	})
	s.end("agreements")
	left := slices.Clone(s.buy.EndAgreements[len(ids):])
	for i, a := range ids {
		if errs[i] != nil {
			log.Printf("renewal agreement not ended: %v", errs[i])
			left = append(left, a)
		}
	}
	s.buy.EndAgreements = left
	return true
}

// letGo lets go of the renewal sub is charging: one not answered yet is
// closed with the institution from at on (closeRenewals), never charged
// again.
func (s *Server) letGo(sub *subscription, at int64) {
	if o := s.buy.Orders[sub.Renewal]; o != nil && o.Status == orderRenewing {
		s.buy.CloseRenewals[o.ID] = at
	}
	sub.Renewal = ""
}

// letGoOpen: the order o, let go, is still to close with the institution:
// a renewal being charged, or an order by hand not paid yet.
func letGoOpen(o *order) bool {
	if o.Renewal != "" {
		return o.Status == orderRenewing
	}
	return o.Status == licence.OrderPending || o.Status == orderCreating
}

// letGoName names the order o let go in the log.
func letGoName(o *order) string {
	if o.Renewal != "" {
		return "renewal " + o.ID + " of " + o.Renewal
	}
	return "order " + o.ID + " of " + o.App + " " + o.Product
}

// renewalClose is an order let go, to close with the institution and,
// found paid, maybe to refund; an order by hand whose payer agreed to
// renewals (renew) has the agreement they gave ended once refunded.
type renewalClose struct {
	o         *order
	id        string
	price     int64
	renew     bool
	st        string
	agreement string
	err       error
}

// closeRenewals closes with the institution the orders of account (""
// for all) let go (CloseRenewals), s.mu let go meanwhile: renewals, and
// orders by hand a renewal recorded first made needless. Closed, so is
// the order; found paid, a renewal gives the period it paid for when
// keepPaid says so (as a phone's order a close finds paid), and its money
// goes back otherwise, as an order by hand's does. One not answered, or
// not refunded, is asked again at the next sweep, and none is charged
// again or fulfilled; while Payments renews no subscriptions no renewal is
// asked. It says whether anything changed.
func (s *Server) closeRenewals(account string, now time.Time) bool {
	changed := false
	var cs []*renewalClose
	for _, id := range slices.Sorted(maps.Keys(s.buy.CloseRenewals)) {
		o := s.buy.Orders[id]
		switch {
		case o == nil || !letGoOpen(o):
			delete(s.buy.CloseRenewals, id)
			changed = true
		case account != "" && o.Account != account || s.inflight[id] != nil || s.inflight[subFlight(o.Renewal)] != nil:
		case o.Renewal == "" && s.Payments == nil:
		case o.Renewal != "" && s.renewals() == nil:
			if s.unasked(o, now) {
				changed = true
			}
		default:
			cs = append(cs, &renewalClose{o: o, id: id, price: o.Price, renew: o.Renew})
		}
	}
	if len(cs) == 0 {
		return changed
	}
	for _, c := range cs {
		s.begin(c.id)
	}
	pay := s.Payments
	s.outside(func() {
		for _, c := range cs {
			c.st, c.err = pay.Close(c.id)
			if c.err == nil && c.st == licence.OrderPaid && c.renew {
				c.agreement = s.renewalAgreement(c.id)
			}
		}
	})
	n := now.Unix()
	var refunds []*renewalClose
	for _, c := range cs {
		o := c.o
		switch {
		case !letGoOpen(o):
			delete(s.buy.CloseRenewals, c.id)
		case c.err == nil && c.st == licence.OrderClosed:
			o.Status, o.PayCode = licence.OrderClosed, ""
			delete(s.buy.CloseRenewals, c.id)
			why := "let go while the payment service had not answered its charge"
			if o.Renewal == "" {
				o.Why, why = licence.OrderWhyRenewed, "let go, its subscription renewed first"
			}
			log.Printf("%s closed: %s", letGoName(o), why)
		case c.err == nil && c.st == licence.OrderPaid && s.keepPaid(o):
			if err := s.fulfil(o, now); err != nil {
				log.Printf("renewal %s paid, not fulfilled: %v", c.id, err)
				continue
			}
			delete(s.buy.CloseRenewals, c.id)
		case c.err == nil && c.st == licence.OrderPaid:
			refunds = append(refunds, c)
		default:
			if c.err == nil {
				c.err = fmt.Errorf("it said %q", c.st)
			}
			o.Unanswered = cmp.Or(o.Unanswered, n)
			log.Printf("%s: the payment service: %v (its close not answered for %s)", letGoName(o), c.err,
				time.Duration(n-o.Unanswered)*time.Second)
		}
	}
	if len(refunds) > 0 {
		s.outside(func() {
			for _, c := range refunds {
				c.err = pay.Refund(c.id, c.price)
			}
		})
		for _, c := range refunds {
			if c.err != nil {
				log.Printf("%s paid once let go, not refunded: the payment service: %v", letGoName(c.o), c.err)
				continue
			}
			s.refunded(c.o, c.agreement)
		}
	}
	for _, c := range cs {
		s.end(c.id)
	}
	return true
}

// giveBack refunds the order by hand o that a renewal let go, found paid
// by a phone's question or a sync (settle), instead of fulfilling it (s.mu
// is let go meanwhile). One being closed is left to closeRenewals, which
// also asks again one not refunded.
func (s *Server) giveBack(o *order, agreement string) {
	if s.inflight[o.ID] != nil {
		return
	}
	s.begin(o.ID)
	id, price, pay := o.ID, o.Price, s.Payments
	var err error
	s.outside(func() { err = pay.Refund(id, price) })
	s.end(o.ID)
	if err != nil {
		log.Printf("%s paid once let go, not refunded: the payment service: %v", letGoName(o), err)
		return
	}
	s.refunded(o, agreement)
}

// refunded records the order o let go, found paid, as its money given
// back: no transaction, no notice; an order by hand says why. The
// agreement its payer gave with it ends, unless a subscription renews
// through it.
func (s *Server) refunded(o *order, agreement string) {
	o.Status, o.PayCode = orderRefunded, ""
	if o.Renewal == "" {
		o.Why = licence.OrderWhyRenewedRefunded
	}
	delete(s.buy.CloseRenewals, o.ID)
	if agreement != "" && !s.renewsThrough(agreement) {
		s.buy.EndAgreements = append(s.buy.EndAgreements, agreement)
	}
	log.Printf("%s paid once let go: refunded", letGoName(o))
}

// renewsThrough: a subscription renews through agreement.
func (s *Server) renewsThrough(agreement string) bool {
	for _, sub := range s.buy.Subs {
		if sub.Agreement == agreement {
			return true
		}
	}
	return false
}

// keepPaid: the renewal o, found paid once let go, gives the period it
// paid for: its subscription was cancelled in its grace and stayed so,
// the period o renews neither refunded nor followed by one bought by
// hand.
func (s *Server) keepPaid(o *order) bool {
	sub := s.buy.Subs[o.Renewal]
	if sub == nil || sub.Ended == 0 || sub.Why != whyCancelled {
		return false
	}
	t := s.buy.Txns[sub.Txn]
	return t != nil && t.Refunded == 0 && t.Refunding == 0 && t.Expires <= o.Created
}

// unasked leaves the renewal o as it is, neither charged nor closed, while
// Payments renews no subscriptions (a store started again with another):
// the staff's queue lists it, and the log says so once. It says whether o
// changed.
func (s *Server) unasked(o *order, now time.Time) bool {
	if !s.toldUnasked[o.ID] {
		s.toldUnasked[o.ID] = true
		log.Printf("renewal %s of %s left as it is: the payment service renews no subscriptions", o.ID, o.Renewal)
	}
	if o.Unanswered != 0 {
		return false
	}
	o.Unanswered = now.Unix()
	return true
}

// unansweredRenewal is a renewal whose charge the payment institution has
// not answered since Since, as GET /v1/admin/queue lists it: the store
// closes it with the institution from Closes on (chargeWait past the
// grace's end, or when its subscription let it go).
type unansweredRenewal struct {
	Order    string `json:"order"`
	Original string `json:"original"`
	App      string `json:"app"`
	Product  string `json:"product"`
	Since    int64  `json:"since"`
	Closes   int64  `json:"closes"`
}

// unansweredRenewals are the renewals being charged that the institution
// left unanswered, the longest first.
func (s *Server) unansweredRenewals() []unansweredRenewal {
	out := []unansweredRenewal{}
	for _, o := range s.buy.Orders {
		if o.Status != orderRenewing || o.Unanswered == 0 {
			continue
		}
		u := unansweredRenewal{Order: o.ID, Original: o.Renewal, App: o.App, Product: o.Product, Since: o.Unanswered}
		if at, ok := s.buy.CloseRenewals[o.ID]; ok {
			u.Closes = at
		} else if sub := s.buy.Subs[o.Renewal]; sub != nil && s.buy.Txns[sub.Txn] != nil {
			u.Closes = graceEnd(sub, s.buy.Txns[sub.Txn]) + int64(chargeWait/time.Second)
		}
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b unansweredRenewal) int {
		return cmp.Or(cmp.Compare(a.Since, b.Since), strings.Compare(a.Order, b.Order))
	})
	return out
}

// setRenewal turns a subscription's renewal off (it ends with the period
// paid; one in its grace ends now) or on again before it ended, as the
// user of a phone of the account asked (RenewalRequest).
func (s *Server) setRenewal(w http.ResponseWriter, r *http.Request) {
	var req licence.RenewalRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		Fail(w, 400, errors.New("name the subscription"))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.buyReady(w) {
		return
	}
	acct, err := s.accountOf(r)
	if err != nil {
		Fail(w, 401, err)
		return
	}
	dev, _, _, err := s.deviceOf(r)
	if err == nil {
		err = acct.on(dev)
	}
	if err != nil {
		Fail(w, 403, err)
		return
	}
	sub := s.buy.Subs[req.Original]
	if sub == nil || sub.Account != acct.id || s.buy.Txns[sub.Txn] == nil {
		Fail(w, 404, errors.New("no such subscription"))
		return
	}
	for ch := s.inflight[subFlight(sub.Original)]; ch != nil; ch = s.inflight[subFlight(sub.Original)] {
		s.outside(func() { <-ch })
	}
	now := s.now()
	t := s.buy.Txns[sub.Txn]
	switch {
	case sub.Ended != 0:
		Fail(w, 409, errors.New("the subscription ended: buy it again"))
		return
	case sub.Agreement == "":
		Fail(w, 409, errors.New("this subscription does not renew by itself: it ends with its period"))
		return
	case req.Renew == (sub.Cancelled == 0):
	case !req.Renew:
		sub.Cancelled = now.Unix()
		s.notify(t, licence.NoticeCancelled, now)
		if now.Unix() >= t.Expires {
			s.endSub(sub, t, now.Unix(), whyCancelled, now)
		}
		log.Printf("subscription %s cancelled", sub.Original)
		s.pushAccount(sub.Account, dev, now)
	default:
		sub.Cancelled = 0
		s.notify(t, licence.NoticeResumed, now)
		log.Printf("subscription %s resumed", sub.Original)
		s.pushAccount(sub.Account, dev, now)
	}
	s.saveBuy()
	WriteJSON(w, 200, s.subView(sub, now))
}
