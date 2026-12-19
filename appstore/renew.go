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
// end it expires. Its price is what it paid until its subscriber was told
// of a rise (pricerise.go). One not renewed by itself (no agreement, the
// user cancelled, the product no longer sold for its period, the app taken
// off the store) expires with its period. Expiring is a transaction too
// (subscription.Ended, NoticeExpired), and the account's phones are pushed
// to sync. The store renews the subscriptions due when its owner calls
// Renew (every minute) and an account's at its phone's sync.

// orderRenewing is a renewal being charged: in purchases.json only.
const orderRenewing = "renewing"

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
// the one before.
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
	}
	sub.Txn, sub.Period = t.ID, period
	sub.Failed, sub.Tries, sub.NextTry, sub.Renewal, sub.Ended, sub.Why = 0, 0, 0, "", 0, ""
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
// in force or that ended within keptEnded, the latest first.
func (s *Server) subscriptionsOf(account string, now time.Time) []licence.Subscription {
	var out []licence.Subscription
	for _, sub := range s.buy.Subs {
		if sub.Account == account && s.buy.Txns[sub.Txn] != nil && (sub.Ended == 0 || now.Unix()-sub.Ended < keptEnded) {
			out = append(out, s.subView(sub, now))
		}
	}
	slices.SortFunc(out, func(a, b licence.Subscription) int {
		return cmp.Or(cmp.Compare(b.Expires, a.Expires), strings.Compare(a.Original, b.Original))
	})
	return out[:min(len(out), licence.MaxSubscriptions)]
}

// Renew renews, tries again or ends the subscriptions due, and ends the
// agreements of those that ended with the payment institution. A store
// calls it every minute or so, once Payments is set.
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

// charge is a renewal to charge through the agreement.
type charge struct {
	sub, order, agreement, title string
	price                        int64
	st                           string
	err                          error
}

// renewDue renews, tries again or ends the subscriptions (of account, ""
// for all) past their period, and the account's phones but except are
// pushed to sync after a change; it says whether anything changed (s.mu
// is let go meanwhile).
func (s *Server) renewDue(account, except string, now time.Time) bool {
	changed := s.endAgreements()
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
		rn := s.renewals()
		s.outside(func() {
			for _, c := range charges {
				c.st, c.err = rn.Charge(c.agreement, c.order, c.price, c.title)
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
// its renewal (a new one, or the one being charged asked again), or done
// when it ended.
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
	return &charge{sub: sub.Original, order: o.ID, agreement: o.Agreement, title: title, price: o.Price}, false
}

// renewalID names the renewal of the period ending at expires, the tries'
// charge: the same for that charge asked again, so that the institution
// takes it once.
func renewalID(original string, expires int64, tries int) string {
	return fmt.Sprintf("r%s-%s-%d", strings.TrimPrefix(original, "t"), strconv.FormatInt(expires, 36), tries)
}

// charged is the institution's answer to a renewal's charge: paid, the
// renewal is fulfilled; refused, tried again in licence.RenewRetry until
// the grace ends. Not answered, the next sweep asks again. It says
// whether the account's phones are to sync.
func (s *Server) charged(c *charge, now time.Time) bool {
	sub, o := s.buy.Subs[c.sub], s.buy.Orders[c.order]
	if c.err != nil {
		log.Printf("renewal %s: the payment service: %v", c.order, c.err)
		return false
	}
	if sub == nil || o == nil || o.Status != orderRenewing {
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
	n := now.Unix()
	sub.NextTry = n + int64(licence.RenewRetry/time.Second)
	log.Printf("renewal %s of %s refused (try %d)", o.ID, sub.Original, sub.Tries)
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
// institution; the developer is told it expired, unless it was refunded
// (that notice said it) or the notice loop told already (t.Ended). The
// caller pushes the account's phones.
func (s *Server) endSub(sub *subscription, t *txn, end int64, why string, now time.Time) {
	sub.Ended, sub.Why, sub.Renewal, sub.NextTry = end, why, "", 0
	if sub.Agreement != "" {
		s.buy.EndAgreements = append(s.buy.EndAgreements, sub.Agreement)
		sub.Agreement = ""
	}
	if why != whyRefunded && t.Receipt != "" && !t.Ended {
		t.Ended = true
		s.notify(t, licence.NoticeExpired, now)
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
