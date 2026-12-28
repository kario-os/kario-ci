package licence

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// Size is the length of the record Sign makes of the same body.
func TestSignerSize(t *testing.T) {
	s, _ := testSigner(t)
	as, _ := testIssuer(t)
	for _, c := range []struct {
		s      *Signer
		format string
		body   any
	}{
		{s, FormatLicence, testLicence()},
		{s, FormatSync, longSync(3, 2, 64, 128, strings.Repeat("&", 64))},
		{s, FormatNotice, map[string]string{"name": "<a> & \u2028 \u8ba2"}},
		{as, FormatAssertion, testAssertion()},
	} {
		n, err := c.s.Size(c.format, c.body)
		if raw := mustSign(t, c.s, c.format, c.body); err != nil || n != len(raw) {
			t.Errorf("%s: size %d, %v; signed %d bytes", c.format, n, err, len(raw))
		}
	}
}

// An answer to a sync whose lists do not fit in one record goes on in the
// records after it: the phone takes their lists after the first's, each
// record the same answer's, in order, as many as the first says; and no
// more price notices in all than a phone acknowledges at once.
func TestSyncAnswer(t *testing.T) {
	s, v := testSigner(t)
	other, _ := testSigner(t)
	other.Key = seedKey(3)
	all := longSync(6, 4, 19, 19, "Pro")
	all.Revoked = []string{"l1", "l2", "l3"}
	part := func(i, more int, subs []Subscription, prices []PriceNotice, revoked ...string) Sync {
		p := all
		p.Part, p.More, p.Subscriptions, p.Prices, p.Revoked = i, more, subs, prices, revoked
		return p
	}
	first := part(0, 2, all.Subscriptions[:2], all.Prices[:1], "l1")
	second := part(1, 0, all.Subscriptions[2:5], all.Prices[1:], "l2", "l3")
	third := part(2, 0, all.Subscriptions[5:], nil)
	answer := func(first Sync, more ...Sync) *SyncResponse {
		res := &SyncResponse{Sync: string(mustSign(t, s, FormatSync, first))}
		for _, m := range more {
			res.More = append(res.More, string(mustSign(t, s, FormatSync, m)))
		}
		return res
	}
	got, err := v.SyncAnswer(answer(first, second, third))
	if err != nil || !slices.Equal(got.Subscriptions, all.Subscriptions) || !slices.Equal(got.Prices, all.Prices) || !slices.Equal(got.Revoked, all.Revoked) ||
		got.Issued != all.Issued || got.Nonce != all.Nonce || got.Store != "kario" {
		t.Fatalf("the answer in three records: %+v, %v", got, err)
	}
	if got, err := v.SyncAnswer(answer(all)); err != nil || len(got.Subscriptions) != 6 || len(got.Prices) != 4 || len(got.Revoked) != 3 {
		t.Fatalf("the answer in one record: %+v, %v", got, err)
	}

	moved := func(f func(p *Sync)) Sync {
		p := third
		f(&p)
		return p
	}
	forged := answer(first, second, third)
	raw, _ := other.Sign(FormatSync, third, t0.Add(time.Hour))
	forged.More[1] = string(raw)
	tooMany := all
	tooMany.Prices = longSync(MaxPriceNotices, MaxPriceNotices, 19, 19, "Pro").Prices
	for name, res := range map[string]*SyncResponse{
		"a record missing":         answer(first, second),
		"a record more":            answer(first, second, third, third),
		"records swapped":          answer(first, third, second),
		"the rest as the start":    answer(second, third),
		"another nonce's":          answer(first, second, moved(func(p *Sync) { p.Nonce = DeviceNonce(t0, "other") })),
		"another time's":           answer(first, second, moved(func(p *Sync) { p.Issued++ })),
		"another phone's":          answer(first, second, moved(func(p *Sync) { p.Device = "dev2" })),
		"another sequence's":       answer(first, second, moved(func(p *Sync) { p.Seq-- })),
		"a removal's":              answer(first, second, moved(func(p *Sync) { p.Removed = p.Issued })),
		"a start in the rest":      answer(first, second, moved(func(p *Sync) { p.Part, p.More = 0, 1 })),
		"both a start and a part":  answer(part(0, 1, nil, nil), moved(func(p *Sync) { p.Part, p.More = 1, 1 })),
		"more than MaxSyncRecords": answer(part(0, MaxSyncRecords, nil, nil)),
		"signed by another key":    forged,
		"too many price notices":   answer(part(0, 1, nil, all.Prices), part(1, 0, nil, tooMany.Prices[:MaxPriceNotices-len(all.Prices)+1])),
	} {
		if got, err := v.SyncAnswer(res); err == nil {
			t.Errorf("%s: taken, %d subscriptions", name, len(got.Subscriptions))
		}
	}
	if _, err := v.SyncAnswer(answer(part(0, 1, nil, all.Prices), part(1, 0, nil, tooMany.Prices[:MaxPriceNotices-len(all.Prices)]))); err != nil {
		t.Errorf("MaxPriceNotices in two records: %v", err)
	}
}
