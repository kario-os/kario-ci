package shell

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/ui"
)

// A sync bringing a rise of a subscription's price that no phone showed
// yet notifies it once, as the Store app's notification opening its
// Subscriptions page at the subscription; tells the app once (store.update,
// status price, the rise); and syncs again at once saying it was shown, in
// a header the sync's statement signs, which no later sync repeats once
// the store heard. The store app's view has the rise on the subscription,
// and Cancel there turns that subscription's renewal off. A rise another
// phone showed is told to its app but not notified; one the store no
// longer brings (the price went down) leaves nothing.
func TestPriceRiseNotifiedOnce(t *testing.T) {
	r := newPushRig(t)
	c := r.c
	store := &App{M: &Manifest{ID: appStore, Name: "Store", installed: true}, out: make(chan outbound, 64)}
	c.apps = append(c.apps, store)
	from := r.now.Add(30 * 24 * time.Hour).Unix()
	vip := licence.Subscription{Original: "t1", Transaction: "t2", App: pushRigApp, Product: "vip", Title: "VIP", Price: 1500, Period: 30, Expires: from,
		Renews: true, Grace: from + 3*86400}
	gold := licence.Subscription{Original: "t5", Transaction: "t5", App: pushRigApp, Product: "gold", Title: "Gold", Price: 300, Period: 7,
		Expires: from, Renews: true, Grace: from + 3*86400}
	rise := licence.PriceNotice{ID: "pn1", Original: "t1", App: pushRigApp, Product: "vip", Title: "VIP", Old: 1500, New: 1800, OldPeriod: 30, NewPeriod: 30,
		From: from, At: r.now.Unix()}
	var mu sync.Mutex
	var heard []string
	var prices []licence.PriceNotice
	var cancelled licence.RenewalRequest
	subs := []licence.Subscription{vip, gold}
	r.routes = map[string]http.HandlerFunc{
		"GET /v1/store/licences": func(w http.ResponseWriter, req *http.Request) {
			raw, _ := base64.StdEncoding.DecodeString(req.Header.Get(licence.HeaderDevice))
			var att ui.Attestation
			_ = json.Unmarshal(raw, &att)
			mu.Lock()
			defer mu.Unlock()
			header := req.Header.Get(licence.HeaderSeen)
			seen := licence.Seen(att.Nonce, header)
			heard = append(heard, header+"="+strings.Join(seen, ","))
			for i := range prices {
				if slices.Contains(seen, prices[i].ID) && prices[i].Seen == 0 {
					prices[i].Seen = r.now.Unix()
				}
			}
			at := r.now.Unix()
			_ = json.NewEncoder(w).Encode(licence.SyncResponse{
				Sync: r.signAt(licence.FormatSync, licence.Sync{Account: "a1", Device: att.DeviceID, Issued: at, Nonce: att.Nonce, Subscriptions: subs,
					Prices: slices.Clone(prices)}, r.now),
				Grant:    r.signAt(licence.FormatDevice, licence.Device{Account: "a1", Device: att.DeviceID, DeviceKey: "k", Issued: at, Until: at + licence.GrantDays*86400}, r.now),
				Licences: []string{}, Receipts: []string{},
			})
		},
		"POST /v1/store/subscriptions": func(w http.ResponseWriter, req *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			_ = json.NewDecoder(req.Body).Decode(&cancelled)
			subs[0].Renews, subs[0].Grace, subs[0].Cancelled = false, 0, r.now.Unix()
			_ = json.NewEncoder(w).Encode(subs[0])
		},
	}
	syncs := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(heard)
	}
	notes := func() (n int, arg string) {
		for _, x := range c.notifs {
			if x.app == store {
				n, arg = n+1, x.arg
			}
		}
		return n, arg
	}
	r.sync()
	if n, _ := notes(); n != 0 || len(updates(t, r.app)) != 0 {
		t.Fatalf("no rise: %d notifications", n)
	}

	mu.Lock()
	prices = []licence.PriceNotice{rise}
	mu.Unlock()
	r.sync()
	r.pump("the sync saying the rise was shown", func() bool { return syncs() == 3 && c.buy.syncing == 0 })
	if n, arg := notes(); n != 1 || arg != ui.StoreManageLink+pushRigApp+"/vip" ||
		!c.hasNotif(appStore, "Paid \u00b7 VIP") || !c.hasNotif(appStore, tr.T("%s every %d days", "\u00a518.00", 30)) {
		t.Fatalf("notified: %d, opening %q", n, arg)
	}
	got := updates(t, r.app)
	want := ui.StoreRise{Old: 1500, New: 1800, OldPeriodDays: 30, NewPeriodDays: 30, From: from, At: rise.At}
	if len(got) != 1 || got[0].Status != ui.StorePrice || got[0].Original != "t1" || got[0].Transaction != "t2" || got[0].Product != "vip" ||
		got[0].Receipt != "" || got[0].Rise == nil || *got[0].Rise != want {
		t.Fatalf("the app's update: %+v", got)
	}
	mu.Lock()
	said, seen := slices.Clone(heard), prices[0].Seen
	mu.Unlock()
	if !slices.Equal(said, []string{"=", "=", "pn1=pn1"}) || seen == 0 {
		t.Fatalf("the store heard %q", said)
	}
	view := c.storeStateView(nil)
	if len(view.Subscriptions) != 2 || view.Subscriptions[0].Rise == nil || *view.Subscriptions[0].Rise != want || view.Subscriptions[1].Rise != nil {
		t.Fatalf("the store app's view: %+v", view.Subscriptions)
	}

	mu.Lock()
	prices = append(prices, licence.PriceNotice{ID: "pn2", Original: "t5", App: pushRigApp, Product: "gold", Title: "Gold", Old: 300, New: 600,
		OldPeriod: 7, NewPeriod: 7, From: from, At: r.now.Unix(), Seen: r.now.Unix()})
	mu.Unlock()
	r.sync()
	r.idle()
	if n, _ := notes(); n != 1 || syncs() != 4 {
		t.Fatalf("again, and a rise another phone showed: %d notifications, %d syncs", n, syncs())
	}
	if got := updates(t, r.app); len(got) != 1 || got[0].Original != "t5" || got[0].Rise.New != 600 {
		t.Fatalf("the app hears of the rise another phone showed: %+v", got)
	}
	mu.Lock()
	said = slices.Clone(heard)
	mu.Unlock()
	if said[3] != "=" {
		t.Fatalf("said again once heard: %q", said)
	}

	done := false
	c.storeRenew(ui.StoreRenewArgs{Original: view.Subscriptions[0].Original}, func(v any, err error) {
		if st, _ := v.(ui.StoreState); err != nil || len(st.Subscriptions) == 0 || st.Subscriptions[0].Renews || st.Subscriptions[0].Rise == nil {
			t.Errorf("cancelled: %+v, %v", v, err)
		}
		done = true
	})
	r.pump("the cancel", func() bool { return done })
	mu.Lock()
	asked := cancelled
	mu.Unlock()
	if asked.Original != "t1" || asked.Renew {
		t.Fatalf("the store was asked %+v", asked)
	}

	mu.Lock()
	prices = nil
	mu.Unlock()
	r.sync()
	r.idle()
	if n, _ := notes(); n != 1 || len(updates(t, r.app)) != 0 || c.storeStateView(nil).Subscriptions[0].Rise != nil || len(c.buyState().Told) != 0 {
		t.Fatalf("no rise brought: %d notifications, told %v", n, c.buyState().Told)
	}
}
