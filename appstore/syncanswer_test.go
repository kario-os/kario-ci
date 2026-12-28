package appstore

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kario-os/kario/licence"
)

// A phone takes a sync's answer of several records whole
// (licence.Verifier.SyncAnswer): every subscription, notice and licence
// taken back. An account with more than licence.MaxSyncRecords records'
// worth gets that many, what counts least left out: the oldest refunds,
// never a subscription or a notice.
func TestSyncAnswerRecords(t *testing.T) {
	amp := strings.Repeat("&", 64)
	for _, c := range []struct {
		name          string
		revoked, recs int
	}{
		{"within MaxSyncRecords", 1500, 0},
		{"over MaxSyncRecords", 10000, licence.MaxSyncRecords},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newBuyFixture(t)
			alice := f.phone("alice@kario.test")
			want := f.manySubs(t, "alice@kario.test", 160, 60, 20, c.revoked, 64, 128, amp)
			res := alice.sync(t)
			sy, err := f.verifier().SyncAnswer(&res)
			if err != nil || len(res.More) < 2 || c.recs != 0 && len(res.More)+1 != c.recs {
				t.Fatalf("%d records: %v", len(res.More)+1, err)
			}
			got := map[string]bool{}
			for _, k := range syncKeys(sy) {
				if _, ok := want[k]; !ok || got[k] {
					t.Errorf("%s: not the account's, or twice", k)
				}
				got[k] = true
			}
			kept := 0
			for i := range c.revoked {
				if got[fmt.Sprintf("revoked:l%063d", i)] {
					kept++
				}
			}
			for k, rank := range want {
				if !got[k] && (rank < 3 || c.recs == 0) {
					t.Errorf("%s (rank %d) left out", k, rank)
				}
			}
			for i := range c.revoked {
				if got[fmt.Sprintf("revoked:l%063d", i)] != (i < kept) {
					t.Fatalf("%d of %d refunds kept, not the latest: %d", kept, c.revoked, i)
				}
			}
			if c.recs != 0 && kept == c.revoked {
				t.Errorf("all %d refunds in %d records", kept, len(res.More)+1)
			}
		})
	}
}
