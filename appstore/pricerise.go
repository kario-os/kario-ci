package appstore

import (
	"cmp"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/licence"
)

// A subscription's price going up (docs/33 §2.4) is a priceNotice to each
// account with it in force (noticeRaises), whose phones are pushed to sync:
// the sync's answer brings the account's rises not paid yet (pricesOf),
// and a phone that showed one says so at its next sync, in
// licence.HeaderSeen, which its statement's nonce signs (licence.Seen).
// The subscription renews at the new price only from its first renewal
// licence.PriceNoticeDelay after that, until then at what it paid
// (renewalPrice); a price going down is charged at once, with no notice.

// noticeDelay is licence.PriceNoticeDelay in seconds.
const noticeDelay = int64(licence.PriceNoticeDelay / time.Second)

// noticesOf are the notices of sub's price going up, the latest last.
func (s *Server) noticesOf(sub *subscription) []*priceNotice {
	first := s.buy.Txns[sub.Original]
	var out []*priceNotice
	for i := range s.buy.PriceNotices {
		n := &s.buy.PriceNotices[i]
		if n.Original == sub.Original ||
			n.Original == "" && n.Account == sub.Account && n.App == sub.App && n.Product == sub.Product && first != nil && n.At >= first.Purchased {
			out = append(out, n)
		}
	}
	return out
}

// renewalPrice is what renewing sub at the end of its latest period t
// costs: the product's price, but no more than t's or a price the
// subscriber was told of at least licence.PriceNoticeDelay before.
func (s *Server) renewalPrice(sub *subscription, t *txn) int64 {
	p, _ := s.productOf(sub.App, sub.Product)
	told := t.Price
	for _, n := range s.noticesOf(sub) {
		if n.Seen != 0 && n.Seen+noticeDelay <= t.Expires && n.NewPeriod == sub.Period {
			told = max(told, n.New)
		}
	}
	return min(p.Price, told)
}

// riseFrom is when sub, its latest period t, first pays the price n told
// of: at its first renewal licence.PriceNoticeDelay after a phone showed
// n (none yet: as if one did now), or with its next period when the store
// does not renew it at the old price meanwhile (no agreement, the product
// sold for another period).
func (s *Server) riseFrom(sub *subscription, t *txn, n *priceNotice, now time.Time) int64 {
	p, _ := s.productOf(sub.App, sub.Product)
	if sub.Agreement == "" || s.renewals() == nil || p.Period != sub.Period {
		return t.Expires
	}
	from, step := cmp.Or(n.Seen, now.Unix())+noticeDelay, int64(max(sub.Period, 1))*86400
	if t.Expires >= from {
		return t.Expires
	}
	return t.Expires + (from-t.Expires+step-1)/step*step
}

// pricesOf are the account's subscriptions' rises not paid yet for its
// phones: of each in force whose product costs more than its latest period
// did, its latest notice, at the product's price now; those no phone
// showed first.
func (s *Server) pricesOf(account string, now time.Time) []licence.PriceNotice {
	var out []licence.PriceNotice
	for _, id := range slices.Sorted(maps.Keys(s.buy.Subs)) {
		sub := s.buy.Subs[id]
		t := s.buy.Txns[sub.Txn]
		if sub.Account != account || sub.Ended != 0 || t == nil {
			continue
		}
		p, ok := s.productOf(sub.App, sub.Product)
		ns := s.noticesOf(sub)
		if !ok || len(ns) == 0 || !raised(licence.Product{Kind: licence.KindSubscription, Price: t.Price, Period: max(sub.Period, 1)}, p) {
			continue
		}
		n := ns[len(ns)-1]
		out = append(out, licence.PriceNotice{ID: n.ID, Original: sub.Original, App: sub.App, Product: sub.Product, Title: p.Title,
			Old: t.Price, New: p.Price, OldPeriod: max(sub.Period, 1), NewPeriod: p.Period, From: s.riseFrom(sub, t, n, now), At: n.At, Seen: n.Seen})
	}
	slices.SortFunc(out, func(a, b licence.PriceNotice) int {
		return cmp.Or(cmp.Compare(min(a.Seen, 1), min(b.Seen, 1)), cmp.Compare(a.At, b.At), strings.Compare(a.ID, b.ID))
	})
	return out[:min(len(out), licence.MaxPriceNotices)]
}

// noteSeen marks the account's notices ids shown on one of its phones now,
// those not shown before.
func (s *Server) noteSeen(account string, ids []string, now time.Time) {
	for i := range s.buy.PriceNotices {
		n := &s.buy.PriceNotices[i]
		if n.Account == account && n.Seen == 0 && slices.Contains(ids, n.ID) {
			n.Seen = now.Unix()
			log.Printf("price notice %s shown on a phone of the account", n.ID)
		}
	}
}
