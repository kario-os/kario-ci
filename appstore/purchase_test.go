package appstore

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/keyset"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/ui"
)

// buyFixture is a store selling org.example.paid (¥6) and its products,
// with a clock the test moves.
type buyFixture struct {
	srv   *Server
	ts    *httptest.Server
	pay   *SimPayments
	dev   pkg.Developer
	clock time.Time
	n     int
}

const paidApp = "org.example.paid"

func newBuyFixture(t *testing.T) *buyFixture {
	t.Helper()
	srv, ts := newServer(t)
	f := &buyFixture{srv: srv, ts: ts, pay: NewSimPayments(), clock: time.Unix(1_800_000_000, 0)}
	srv.Payments, srv.Accounts, srv.Clock = f.pay, HeaderAccounts{}, func() time.Time { return f.clock }
	f.pay.Clock = srv.Clock
	f.dev = developer(t, ts, "Alice", "91110108MA01ABCD2H")
	f.publish(t, paidApp, true, ui.PermPurchase)
	f.products(t, paidApp, "Alice", f.dev, 200,
		licence.Product{App: paidApp, Kind: licence.KindApp, Price: 600},
		licence.Product{App: paidApp, ID: "gems", Kind: licence.KindConsumable, Title: "100 gems", Price: 100},
		licence.Product{App: paidApp, ID: "gold", Kind: licence.KindNonConsumable, Title: "Gold theme", Price: 1200},
		licence.Product{App: paidApp, ID: "pro", Kind: licence.KindSubscription, Title: "Pro", Price: 1500, Period: 30})
	return f
}

func (f *buyFixture) publish(t *testing.T, id string, paid bool, perms ...string) {
	t.Helper()
	m := map[string]any{"id": id, "name": "Paid " + id, "version": "1.0", "exec": "phone-app-x", "paid": paid, "permissions": perms}
	if code, status := submit(t, f.ts, build(t, f.dev, m)); code != 200 || status != "pending_review" {
		t.Fatalf("submit %s: %d %s", id, code, status)
	}
	if code := call(t, "POST", f.ts.URL+"/v1/admin/reviews/"+id+"/1.0", token, map[string]string{}, nil); code != 200 {
		t.Fatalf("review %s: %d", id, code)
	}
}

func (f *buyFixture) products(t *testing.T, app, name string, dev pkg.Developer, want int, ps ...licence.Product) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"products": ps})
	if code := f.postProducts(t, app, name, dev, time.Now().Unix(), raw, nil); code != want {
		t.Fatalf("products of %s: %d, want %d", app, code, want)
	}
}

// postProducts sends body as name's request to set app's products, the
// headers signed at now over signed (nil: the body).
func (f *buyFixture) postProducts(t *testing.T, app, name string, dev pkg.Developer, now int64, body, signed []byte) int {
	t.Helper()
	if signed == nil {
		signed = body
	}
	req, _ := http.NewRequest("POST", f.ts.URL+"/v1/developer/products?app="+app, bytes.NewReader(body))
	req.Header.Set("X-Developer", name)
	req.Header.Set("X-Time", strconv.FormatInt(now, 10))
	req.Header.Set("X-Signature", b64.EncodeToString(ed25519.Sign(dev.Key, []byte(licence.ProductsMsg(name, now, app, signed)))))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// devGet is a GET the developer signs with msg.
func (f *buyFixture) devGet(t *testing.T, path string, msg func(name string, t int64) string, out any) int {
	t.Helper()
	now := time.Now().Unix()
	req, _ := http.NewRequest("GET", f.ts.URL+path, nil)
	req.Header.Set("X-Developer", "Alice")
	req.Header.Set("X-Time", strconv.FormatInt(now, 10))
	req.Header.Set("X-Signature", b64.EncodeToString(ed25519.Sign(f.dev.Key, []byte(msg("Alice", now)))))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		_ = json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode
}

// phone is a device of the account: its keystore's device key and the
// purchase key it certified, and the name it gives itself; assertion,
// when set, the account service's (base64) it sends instead of the
// account's name. renew: its user agrees to a subscription's renewals.
type phone struct {
	f         *buyFixture
	account   string
	id        string
	dev       ed25519.PrivateKey
	key       ed25519.PrivateKey
	minor     bool
	renew     bool
	name      string
	assertion string
}

func (f *buyFixture) phone(account string) *phone {
	pub, dev, _ := ed25519.GenerateKey(rand.Reader)
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	return &phone{f: f, account: account, id: keystore.DeviceIDFor(pub), dev: dev, key: key}
}

func pubOf(k ed25519.PrivateKey) string { return b64.EncodeToString(k.Public().(ed25519.PublicKey)) }

func (p *phone) proof(prompt, payload string) ui.KeyProof {
	digest := keystore.ConfirmDigestAlg("", licence.StoreIdentity, licence.PurchaseKey, prompt, payload)
	cert := keystore.AppKeyCertMsgAlg(p.id, licence.StoreIdentity, licence.PurchaseKey, "", true, pubOf(p.key))
	return ui.KeyProof{Digest: digest, Sig: b64.EncodeToString(ed25519.Sign(p.key, []byte(digest))), AppID: licence.StoreIdentity,
		KeyAlias: licence.PurchaseKey, AppPub: pubOf(p.key), AppKeyCert: b64.EncodeToString(ed25519.Sign(p.dev, cert)), UserAuth: true,
		DeviceID: p.id, DevicePub: pubOf(p.dev)}
}

func (p *phone) attest() string {
	p.f.n++
	return p.statement(licence.DeviceNonce(p.f.clock, fmt.Sprintf("r%d", p.f.n)))
}

// statement is the keystore's attestation over nonce, signed by the
// phone's device key.
func (p *phone) statement(nonce string) string {
	a := ui.Attestation{DeviceID: p.id, DevicePub: pubOf(p.dev), AppID: licence.StoreIdentity, Nonce: nonce, Boot: "green",
		Sig: b64.EncodeToString(ed25519.Sign(p.dev, keystore.AttestMsg(p.id, licence.StoreIdentity, nonce, "green")))}
	raw, _ := json.Marshal(a)
	return b64.EncodeToString(raw)
}

// signed is the phone's signature over one request at t, a nonce of its
// own.
func (p *phone) signed(method, path string, t time.Time) string {
	p.f.n++
	return p.statement(licence.RequestNonce(t, method, path, fmt.Sprintf("r%d", p.f.n)))
}

func (p *phone) do(t *testing.T, method, path string, body any, headers map[string]string, out any) int {
	t.Helper()
	var r *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		r = bytes.NewReader(raw)
	} else {
		r = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, p.f.ts.URL+path, r)
	p.as(req)
	if p.name != "" {
		req.Header.Set(licence.HeaderDeviceName, url.PathEscape(p.name))
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		_ = json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode
}

// as says on req whose it is: the account (by its assertion when the
// phone has one) and the phone's statement.
func (p *phone) as(req *http.Request) {
	if p.assertion != "" {
		req.Header.Set(licence.HeaderAssertion, p.assertion)
	} else {
		req.Header.Set(licence.HeaderAccount, url.PathEscape(p.account))
	}
	req.Header.Set(licence.HeaderDevice, p.attest())
}

// orderRequest asks for product (quantity of it) at price, as confirmed on
// the purchase page.
func (p *phone) orderRequest(product string, quantity int, price int64, ref string) licence.OrderRequest {
	p.f.n++
	st := licence.Statement{Account: p.account, App: paidApp, Product: product, Quantity: quantity, Ref: ref, Price: price,
		Nonce: fmt.Sprintf("n%d", p.f.n), Time: p.f.clock.Unix(), Minor: p.minor, Renew: p.renew && product == "pro"}
	prompt := "Buy " + licence.Yuan(price)
	proof, _ := json.Marshal(p.proof(prompt, st.Payload()))
	return licence.OrderRequest{Statement: st.Payload(), Prompt: prompt, Proof: proof}
}

func (p *phone) order(t *testing.T, product string, quantity int, price int64, ref string) (int, licence.Order) {
	t.Helper()
	var o licence.Order
	code := p.do(t, "POST", "/v1/store/orders", p.orderRequest(product, quantity, price, ref), nil, &o)
	return code, o
}

// buy orders and pays.
func (p *phone) buy(t *testing.T, product string, quantity int, price int64, ref string) licence.Order {
	t.Helper()
	code, o := p.order(t, product, quantity, price, ref)
	if code != 200 || o.Status != licence.OrderPending || o.PayCode != "kario-simpay:"+o.ID {
		t.Fatalf("order %q: %d %+v", product, code, o)
	}
	if err := p.f.pay.Pay(o.ID); err != nil {
		t.Fatal(err)
	}
	if code := p.do(t, "GET", "/v1/store/orders/"+o.ID, nil, nil, &o); code != 200 || o.Status != licence.OrderPaid {
		t.Fatalf("paid order %q: %d %+v", product, code, o)
	}
	return o
}

// sync syncs the phone's licences; the answer is to its statement.
func (p *phone) sync(t *testing.T) licence.SyncResponse {
	t.Helper()
	p.f.n++
	nonce := licence.DeviceNonce(p.f.clock, fmt.Sprintf("s%d", p.f.n))
	var res licence.SyncResponse
	if code := p.do(t, "GET", "/v1/store/licences", nil, map[string]string{licence.HeaderDevice: p.statement(nonce)}, &res); code != 200 {
		t.Fatalf("sync: %d", code)
	}
	if sy, err := p.f.verifier().Sync([]byte(res.Sync)); err != nil || sy.Nonce != nonce {
		t.Fatalf("the answer to the statement over %s: %+v, %v", nonce, sy, err)
	}
	return res
}

func (p *phone) refund(t *testing.T, txn string) string {
	t.Helper()
	var res struct{ Status string }
	if code := p.do(t, "POST", "/v1/store/refunds", licence.RefundRequest{Transaction: txn}, nil, &res); code != 200 {
		t.Fatalf("refund: %d", code)
	}
	return res.Status
}

func (f *buyFixture) verifier() licence.Verifier { return licence.Verifier{Roots: f.srv.store.Roots()} }

func (f *buyFixture) catalog(t *testing.T) map[string]Entry {
	t.Helper()
	var cat pkg.Catalog
	if code := call(t, "GET", f.ts.URL+"/v1/catalog", "", nil, &cat); code != 200 {
		t.Fatalf("catalog: %d", code)
	}
	var entries []Entry
	if err := json.Unmarshal(cat.Apps, &entries); err != nil {
		t.Fatal(err)
	}
	out := map[string]Entry{}
	for _, e := range entries {
		out[e.ID] = e
	}
	return out
}

const paidPath = "/v1/packages/" + paidApp + "/1.0"

// download asks for the paid app's package with a licence and a grant,
// the request signed by the phone.
func (p *phone) download(t *testing.T, licenceRec, grant string) int {
	t.Helper()
	return p.downloadSigned(t, licenceRec, grant, p.signed("GET", paidPath, p.f.clock))
}

// downloadSigned asks with sig as the phone's signature ("": none).
func (p *phone) downloadSigned(t *testing.T, licenceRec, grant, sig string) int {
	t.Helper()
	h := map[string]string{licence.HeaderDevice: sig}
	if licenceRec != "" {
		h[licence.HeaderLicence] = b64.EncodeToString([]byte(licenceRec))
		h[licence.HeaderGrant] = b64.EncodeToString([]byte(grant))
	}
	return p.do(t, "GET", paidPath, nil, h, nil)
}

// changeDevices sends a change of the account's phones that p confirmed
// on the page saying prompt with proof.
func (p *phone) changeDevices(t *testing.T, ch licence.DeviceChange, prompt string, proof ui.KeyProof, out *licence.DeviceList) int {
	t.Helper()
	method, path := "POST", "/v1/store/devices"
	if ch.Action == licence.DeviceRemove {
		method, path = "DELETE", "/v1/store/devices/"+url.PathEscape(ch.Device)
	}
	raw, _ := json.Marshal(proof)
	return p.do(t, method, path, licence.DeviceChangeRequest{Change: ch.Payload(), Prompt: prompt, Proof: raw}, nil, out)
}

// change takes device off the account's phones (action remove) or puts p
// back on (add), as confirmed on p.
func (p *phone) change(t *testing.T, action, device string) (int, licence.DeviceList) {
	t.Helper()
	p.f.n++
	ch := licence.DeviceChange{Account: p.account, Device: device, Action: action, Nonce: fmt.Sprintf("c%d", p.f.n), Time: p.f.clock.Unix()}
	var out licence.DeviceList
	code := p.changeDevices(t, ch, "Phones", p.proof("Phones", ch.Payload()), &out)
	return code, out
}

func (p *phone) devices(t *testing.T) licence.DeviceList {
	t.Helper()
	var out licence.DeviceList
	if code := p.do(t, "GET", "/v1/store/devices", nil, nil, &out); code != 200 {
		t.Fatalf("devices: %d", code)
	}
	return out
}

func TestPaidAppPurchase(t *testing.T) {
	f := newBuyFixture(t)
	if e := f.catalog(t)[paidApp]; !e.Paid || e.Price != 600 {
		t.Fatalf("catalogue entry: %+v", e)
	}
	alice := f.phone("alice@kario.test")
	if code := alice.download(t, "", ""); code != 402 {
		t.Fatalf("paid package without a licence: %d", code)
	}
	code, o := alice.order(t, "", 1, 600, "")
	if code != 200 || o.Status != licence.OrderPending {
		t.Fatalf("order: %d %+v", code, o)
	}
	if code := alice.do(t, "GET", "/v1/store/orders/"+o.ID, nil, nil, &o); code != 200 || o.Status != licence.OrderPending || o.Licence != "" {
		t.Fatalf("unpaid order: %d %+v", code, o)
	}
	bob := f.phone("bob@kario.test")
	if code := bob.do(t, "GET", "/v1/store/orders/"+o.ID, nil, nil, nil); code != 404 {
		t.Fatalf("another account's order: %d", code)
	}
	if err := f.pay.Pay(o.ID); err != nil {
		t.Fatal(err)
	}
	if code := alice.do(t, "GET", "/v1/store/orders/"+o.ID, nil, nil, &o); code != 200 || o.Status != licence.OrderPaid {
		t.Fatalf("paid order: %d %+v", code, o)
	}
	l, err := f.verifier().Licence([]byte(o.Licence))
	if err != nil || l.App != paidApp || l.Kind != licence.KindApp || l.Store != "store" {
		t.Fatalf("licence: %+v, %v", l, err)
	}
	g, err := f.verifier().Device([]byte(o.Grant))
	if err != nil || g.Device != alice.id || g.Account != l.Account {
		t.Fatalf("grant: %+v, %v", g, err)
	}
	if code, _ := alice.order(t, "", 1, 600, ""); code != 409 {
		t.Fatalf("bought twice: %d", code)
	}
	if code := alice.download(t, o.Licence, o.Grant); code != 200 {
		t.Fatalf("paid package with its licence: %d", code)
	}
	if code := bob.download(t, o.Licence, o.Grant); code != 403 {
		t.Fatalf("a licence and grant copied to another phone: %d", code)
	}
	res := alice.sync(t)
	sy, err := f.verifier().Sync([]byte(res.Sync))
	if err != nil || len(res.Licences) != 1 || len(sy.Revoked) != 0 || sy.Device != alice.id {
		t.Fatalf("sync: %+v %+v, %v", res, sy, err)
	}
	if st := alice.refund(t, l.Transaction); st != licence.RefundDone {
		t.Fatalf("refund within 48 hours: %s", st)
	}
	if got := f.pay.Refunded(o.ID); got != 600 {
		t.Fatalf("refunded %d fen", got)
	}
	res = alice.sync(t)
	if sy, _ := f.verifier().Sync([]byte(res.Sync)); len(res.Licences) != 0 || sy == nil || len(sy.Revoked) != 1 || sy.Revoked[0] != l.ID {
		t.Fatalf("sync after the refund: %+v %+v", res, sy)
	}
	if code := alice.download(t, o.Licence, o.Grant); code != 402 {
		t.Fatalf("refunded licence downloads: %d", code)
	}
	again := alice.buy(t, "", 1, 600, "")
	l2, _ := f.verifier().Licence([]byte(again.Licence))
	if st := alice.refund(t, l2.Transaction); st != licence.RefundReview {
		t.Fatalf("a second refund of the app: %s", st)
	}
}

// A paid app's package goes to the phone the grant names, which signs the
// request: a licence and grant copied without that signature, signed by
// another phone, for another request, too old, or sent again are refused.
func TestCopiedGrantRefused(t *testing.T) {
	f := newBuyFixture(t)
	alice, bob := f.phone("alice@kario.test"), f.phone("bob@kario.test")
	o := alice.buy(t, "", 1, 600, "")
	if code := alice.download(t, o.Licence, o.Grant); code != 200 {
		t.Fatalf("signed by the phone: %d", code)
	}
	if code := bob.downloadSigned(t, o.Licence, o.Grant, ""); code != 403 {
		t.Fatalf("copied, without the phone's signature: %d", code)
	}
	if code := bob.downloadSigned(t, o.Licence, o.Grant, bob.attest()); code != 403 {
		t.Fatalf("with a statement for a sync: %d", code)
	}
	if code := bob.download(t, o.Licence, o.Grant); code != 403 {
		t.Fatalf("signed by another phone: %d", code)
	}
	forged := *bob
	forged.id = alice.id
	if code := forged.download(t, o.Licence, o.Grant); code != 403 {
		t.Fatalf("signed with another key in the phone's name: %d", code)
	}
	if code := alice.downloadSigned(t, o.Licence, o.Grant, alice.signed("GET", "/v1/packages/"+paidApp+"/0.9", f.clock)); code != 403 {
		t.Fatalf("signed for another path: %d", code)
	}
	if code := alice.downloadSigned(t, o.Licence, o.Grant, alice.signed("POST", paidPath, f.clock)); code != 403 {
		t.Fatalf("signed for another method: %d", code)
	}
	if code := alice.downloadSigned(t, o.Licence, o.Grant, alice.signed("GET", paidPath, f.clock.Add(-licence.NonceWindow-time.Second))); code != 403 {
		t.Fatalf("signed too long ago: %d", code)
	}
	if code := alice.downloadSigned(t, o.Licence, o.Grant, alice.signed("GET", paidPath, f.clock.Add(licence.NonceWindow+time.Second))); code != 403 {
		t.Fatalf("signed ahead of the store's clock: %d", code)
	}
	sig := alice.signed("GET", paidPath, f.clock.Add(-licence.NonceWindow+time.Second))
	if code := alice.downloadSigned(t, o.Licence, o.Grant, sig); code != 200 {
		t.Fatalf("signed within the window: %d", code)
	}
	if code := alice.downloadSigned(t, o.Licence, o.Grant, sig); code != 403 {
		t.Fatalf("the same request again: %d", code)
	}
}

// The account's phones are listed with the names they give; one taken off
// them (confirmed with the purchase key on a phone) downloads no more, its
// next sync takes its grant back and later ones do not put it back on; it
// goes back on by its own confirmed request or a purchase on it.
func TestDevicesRemoved(t *testing.T) {
	f := newBuyFixture(t)
	alice := f.phone("alice@kario.test")
	alice.name = "Kario T9"
	old := f.phone("alice@kario.test")
	old.name = "Kario (old)"
	o := alice.buy(t, "", 1, 600, "")
	res := old.sync(t)
	if code := old.download(t, o.Licence, res.Grant); code != 200 {
		t.Fatalf("the account's other phone: %d", code)
	}
	l := alice.devices(t)
	if len(l.Devices) != 2 || l.Max != licence.MaxDevices || l.Removed || l.Devices[0].ID != alice.id || l.Devices[0].Name != "Kario T9" ||
		l.Devices[1].Name != "Kario (old)" || l.Devices[1].Added != f.clock.Unix() {
		t.Fatalf("devices: %+v", l)
	}
	f.n++
	ch := licence.DeviceChange{Account: "alice@kario.test", Device: old.id, Action: licence.DeviceRemove, Nonce: fmt.Sprintf("c%d", f.n), Time: f.clock.Unix()}
	other := ch
	other.Account = "bob@kario.test"
	stale := ch
	stale.Time -= 3600
	for _, c := range []struct {
		name   string
		ch     licence.DeviceChange
		prompt string
		proof  ui.KeyProof
		want   int
	}{
		{"another prompt", ch, "Phones", alice.proof("Remove", ch.Payload()), 403},
		{"another account", other, "Phones", alice.proof("Phones", other.Payload()), 403},
		{"stale", stale, "Phones", alice.proof("Phones", stale.Payload()), 400},
		{"not its purchase key", ch, "Phones", ui.KeyProof{}, 403},
	} {
		if code := alice.changeDevices(t, c.ch, c.prompt, c.proof, nil); code != c.want {
			t.Errorf("%s: %d, want %d", c.name, code, c.want)
		}
	}
	add := ch
	add.Action = licence.DeviceAdd
	if code := alice.changeDevices(t, add, "Phones", alice.proof("Phones", add.Payload()), nil); code != 400 {
		t.Errorf("another phone put on: %d", code)
	}
	var after licence.DeviceList
	if code := alice.changeDevices(t, ch, "Phones", alice.proof("Phones", ch.Payload()), &after); code != 200 || len(after.Devices) != 1 || after.Devices[0].ID != alice.id {
		t.Fatalf("taken off: %d %+v", code, after)
	}
	if code := alice.changeDevices(t, ch, "Phones", alice.proof("Phones", ch.Payload()), nil); code != 409 {
		t.Errorf("the same change again: %d", code)
	}
	if code, _ := alice.change(t, licence.DeviceRemove, old.id); code != 404 {
		t.Errorf("a phone not among them: %d", code)
	}
	if code := old.download(t, o.Licence, res.Grant); code != 403 {
		t.Fatalf("a phone taken off downloads: %d", code)
	}
	for range 2 {
		gone := old.sync(t)
		sy, err := f.verifier().Sync([]byte(gone.Sync))
		if err != nil || sy.Removed != f.clock.Unix() || sy.Device != old.id || gone.Grant != "" || len(gone.Licences) != 0 {
			t.Fatalf("the sync of a phone taken off: %+v %+v, %v", gone, sy, err)
		}
	}
	if l := old.devices(t); !l.Removed || len(l.Devices) != 1 {
		t.Fatalf("its list: %+v", l)
	}
	if code, l := old.change(t, licence.DeviceAdd, old.id); code != 200 || len(l.Devices) != 2 || l.Removed {
		t.Fatalf("put back on: %d %+v", code, l)
	}
	if res := old.sync(t); res.Grant == "" || len(res.Licences) != 1 || old.download(t, o.Licence, res.Grant) != 200 {
		t.Fatalf("back on: %+v", res)
	}
	if code, _ := alice.change(t, licence.DeviceRemove, old.id); code != 200 {
		t.Fatalf("taken off again: %d", code)
	}
	old.buy(t, "gold", 1, 1200, "")
	if l := alice.devices(t); len(l.Devices) != 2 {
		t.Fatalf("a purchase on a phone taken off puts it back on: %+v", l)
	}
}

func TestOrderRefused(t *testing.T) {
	f := newBuyFixture(t)
	alice := f.phone("alice@kario.test")
	if code, _ := alice.order(t, "", 1, 500, ""); code != 409 {
		t.Fatalf("an order at another price: %d", code)
	}
	if code, _ := alice.order(t, "gold", 2, 2400, ""); code != 400 {
		t.Fatalf("two of a product kept: %d", code)
	}
	if code, _ := alice.order(t, "nothing", 1, 1, ""); code != 404 {
		t.Fatalf("no such product: %d", code)
	}
	st := licence.Statement{Account: "alice@kario.test", App: paidApp, Quantity: 1, Price: 600, Nonce: "x1", Time: f.clock.Unix()}
	send := func(st licence.Statement, prompt string, proof ui.KeyProof) int {
		raw, _ := json.Marshal(proof)
		return alice.do(t, "POST", "/v1/store/orders", licence.OrderRequest{Statement: st.Payload(), Prompt: prompt, Proof: raw}, nil, nil)
	}
	if code := send(st, "Buy ¥6.00", alice.proof("Buy ¥0.01", st.Payload())); code != 403 {
		t.Fatalf("a proof of another prompt: %d", code)
	}
	other := st
	other.Account = "bob@kario.test"
	if code := send(other, "Buy", alice.proof("Buy", other.Payload())); code != 403 {
		t.Fatalf("an order for another account: %d", code)
	}
	stale := st
	stale.Time -= 3600
	if code := send(stale, "Buy", alice.proof("Buy", stale.Payload())); code != 400 {
		t.Fatalf("a stale order: %d", code)
	}
	if code := send(st, "Buy", alice.proof("Buy", st.Payload())); code != 200 {
		t.Fatalf("order: %d", code)
	}
	if code := send(st, "Buy", alice.proof("Buy", st.Payload())); code != 409 {
		t.Fatalf("the same order again: %d", code)
	}
	free := f.phone("carol@kario.test")
	f.srv.Accounts = nil
	if code, _ := free.order(t, "", 1, 600, ""); code != 401 {
		t.Fatalf("a store without accounts: %d", code)
	}
}

func TestInAppPurchases(t *testing.T) {
	f := newBuyFixture(t)
	alice := f.phone("alice@kario.test")
	o := alice.buy(t, "gems", 3, 300, "player 7")
	rc, err := f.verifier().Receipt([]byte(o.Receipt))
	if err != nil || rc.Quantity != 3 || rc.Ref != "player 7" || rc.Price != 300 || rc.Environment != licence.Sandbox || o.Licence != "" {
		t.Fatalf("receipt: %+v, %v (licence %q)", rc, err, o.Licence)
	}
	other := alice.buy(t, "gold", 1, 1200, "")
	kept, _ := f.verifier().Receipt([]byte(other.Receipt))
	if rc.User != kept.User || other.Licence == "" {
		t.Fatalf("one user for the developer: %q %q", rc.User, kept.User)
	}
	if res := alice.sync(t); len(res.Receipts) != 2 || len(res.Licences) != 1 {
		t.Fatalf("sync: %d receipts, %d licences", len(res.Receipts), len(res.Licences))
	}
	var looked struct{ Receipt, Status string }
	if code := f.devGet(t, "/v1/iap/transactions/"+rc.Transaction, func(n string, tm int64) string {
		return licence.TransactionMsg(n, tm, rc.Transaction)
	}, &looked); code != 200 || looked.Status != "active" || looked.Receipt != o.Receipt {
		t.Fatalf("lookup: %d %+v", code, looked)
	}
	if code := alice.do(t, "POST", "/v1/store/finish", licence.FinishRequest{Transaction: rc.Transaction}, nil, nil); code != 200 {
		t.Fatalf("finish: %d", code)
	}
	if res := alice.sync(t); len(res.Receipts) != 1 {
		t.Fatalf("a finished consumable is still listed: %d", len(res.Receipts))
	}
	// Not finished in 3 days: refunded.
	left := alice.buy(t, "gems", 1, 100, "")
	lrc, _ := f.verifier().Receipt([]byte(left.Receipt))
	f.clock = f.clock.Add(73 * time.Hour)
	alice.sync(t)
	if f.pay.Refunded(left.ID) != 100 || f.srv.buy.Txns[lrc.Transaction].Refunded == 0 {
		t.Fatal("an unfinished consumable was not refunded after 3 days")
	}
	var notices struct {
		Notices []struct {
			Seq    int64
			Notice string
		}
		Next int64
	}
	if code := f.devGet(t, "/v1/iap/notices?since=0", licence.NoticesMsg, &notices); code != 200 || len(notices.Notices) != 4 {
		t.Fatalf("notices: %d %+v", code, notices)
	}
	last, err := f.verifier().Notice([]byte(notices.Notices[3].Notice))
	if err != nil || last.Type != licence.NoticeRefunded || last.Transaction != lrc.Transaction {
		t.Fatalf("last notice: %+v, %v", last, err)
	}
}

// An order the phone left unpaid stays open: paid later (the simulated
// institution tells the store at once) it is fulfilled and the next sync
// brings its receipt; one not paid in time expires, and its code no
// longer pays; a new order of a product kept closes the one left open, or
// finds it paid.
func TestOrderLeftOpen(t *testing.T) {
	f := newBuyFixture(t)
	alice := f.phone("alice@kario.test")
	code, o := alice.order(t, "gems", 2, 200, "")
	if code != 200 || o.Status != licence.OrderPending {
		t.Fatalf("order: %d %+v", code, o)
	}
	if res := alice.sync(t); len(res.Receipts) != 0 || f.srv.buy.Orders[o.ID].Status != licence.OrderPending {
		t.Fatalf("an unpaid order at the sync: %d receipts, %s", len(res.Receipts), f.srv.buy.Orders[o.ID].Status)
	}
	f.clock = f.clock.Add(10 * time.Minute)
	if code := call(t, "POST", f.ts.URL+"/v1/sim/payments/last", token, map[string]string{}, nil); code != 200 {
		t.Fatalf("paid later: %d", code)
	}
	if st := f.srv.buy.Orders[o.ID].Status; st != licence.OrderPaid {
		t.Fatalf("paid later, the order is %s", st)
	}
	if res := alice.sync(t); len(res.Receipts) != 1 {
		t.Fatalf("the sync after: %d receipts", len(res.Receipts))
	}
	if code := alice.do(t, "GET", "/v1/store/orders/"+o.ID, nil, nil, &o); code != 200 || o.Status != licence.OrderPaid || o.Receipt == "" || o.Grant == "" {
		t.Fatalf("the order paid later: %d %+v", code, o)
	}

	_, late := alice.order(t, "gems", 1, 100, "")
	f.clock = f.clock.Add(16 * time.Minute)
	if err := f.pay.Pay(late.ID); err == nil {
		t.Fatal("an expired code paid")
	}
	alice.sync(t)
	if code := alice.do(t, "GET", "/v1/store/orders/"+late.ID, nil, nil, &late); code != 200 || late.Status != licence.OrderExpired || late.Receipt != "" ||
		late.Why != "" {
		t.Fatalf("an order not paid in time: %d %+v", code, late)
	}

	_, first := alice.order(t, "gold", 1, 1200, "")
	code, second := alice.order(t, "gold", 1, 1200, "")
	if code != 200 || f.srv.buy.Orders[first.ID].Status != licence.OrderClosed || second.Status != licence.OrderPending {
		t.Fatalf("ordered again: %d, the first %s, the second %+v", code, f.srv.buy.Orders[first.ID].Status, second)
	}
	if err := f.pay.Pay(second.ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := alice.order(t, "gold", 1, 1200, ""); code != 409 || f.srv.buy.Orders[second.ID].Status != licence.OrderPaid {
		t.Fatalf("ordered once more after paying the open one: %d, %s", code, f.srv.buy.Orders[second.ID].Status)
	}
}

func TestSubscriptionRenewedByHand(t *testing.T) {
	f := newBuyFixture(t)
	alice := f.phone("alice@kario.test")
	first, _ := f.verifier().Receipt([]byte(alice.buy(t, "pro", 1, 1500, "").Receipt))
	if first.Expires != f.clock.Unix()+30*86400 || first.Original != first.Transaction {
		t.Fatalf("first period: %+v", first)
	}
	f.clock = f.clock.Add(10 * 24 * time.Hour)
	o := alice.buy(t, "pro", 1, 1500, "")
	second, _ := f.verifier().Receipt([]byte(o.Receipt))
	l, err := f.verifier().Licence([]byte(o.Licence))
	if second.Expires != first.Expires+30*86400 || second.Original != first.Transaction || err != nil || l.Expires != second.Expires {
		t.Fatalf("renewed: %+v, licence %+v, %v", second, l, err)
	}
	if st := alice.refund(t, second.Transaction); st != licence.RefundReview {
		t.Fatalf("a subscription's period refunded at once: %s", st)
	}
	f.clock = f.clock.Add(60 * 24 * time.Hour)
	if res := alice.sync(t); len(res.Receipts) != 0 || len(res.Licences) != 2 {
		t.Fatalf("after the end: %d receipts, %d licences", len(res.Receipts), len(res.Licences))
	}
}

func TestRefundRules(t *testing.T) {
	f := newBuyFixture(t)
	now := f.clock
	add := func(id, app, kind string, purchased time.Time, refunded int64, byRule bool) *txn {
		tx := &txn{ID: id, Account: "a1", App: app, Kind: kind, Purchased: purchased.Unix(), Refunded: refunded, ByRule: byRule}
		f.srv.buy.Txns[id] = tx
		return tx
	}
	fresh := add("t1", "x.one", licence.KindApp, now.Add(-time.Hour), 0, false)
	if err := f.srv.refundRule(fresh, now); err != nil {
		t.Fatalf("within 48 hours: %v", err)
	}
	old := add("t2", "x.two", licence.KindApp, now.Add(-49*time.Hour), 0, false)
	if f.srv.refundRule(old, now) == nil {
		t.Fatal("refunded after 48 hours")
	}
	if f.srv.refundRule(add("t3", "x.three", licence.KindConsumable, now, 0, false), now) == nil {
		t.Fatal("a consumable refunded by the rules")
	}
	add("t4", "x.one", licence.KindNonConsumable, now.Add(-24*time.Hour), now.Add(-23*time.Hour).Unix(), true)
	if f.srv.refundRule(fresh, now) == nil {
		t.Fatal("an app refunded twice")
	}
	for i := range 5 {
		add(fmt.Sprintf("y%d", i), fmt.Sprintf("y.app%d", i), licence.KindApp, now.Add(-100*24*time.Hour), now.Add(-99*24*time.Hour).Unix(), true)
	}
	if f.srv.refundRule(add("t5", "x.five", licence.KindApp, now, 0, false), now) == nil {
		t.Fatal("a sixth refund in a year")
	}
	f.clock = now.Add(300 * 24 * time.Hour)
	if err := f.srv.refundRule(add("t6", "x.six", licence.KindApp, f.clock, 0, false), f.clock); err != nil {
		t.Fatalf("a year after the refunds: %v", err)
	}
}

func TestMinorLimits(t *testing.T) {
	f := newBuyFixture(t)
	kid := f.phone("kid@kario.test")
	kid.minor = true
	if code, _ := kid.order(t, "gems", 60, 6000, ""); code != 403 {
		t.Fatalf("over the limit an order: %d", code)
	}
	kid.buy(t, "gems", 50, 5000, "")
	kid.buy(t, "gems", 50, 5000, "")
	if code, _ := kid.order(t, "gems", 1, 100, ""); code != 403 {
		t.Fatalf("over the limit a day: %d", code)
	}
	f.clock = f.clock.Add(24 * time.Hour)
	if code, _ := kid.order(t, "gems", 1, 100, ""); code != 200 {
		t.Fatalf("the next day: %d", code)
	}
	adult := f.phone("kid@kario.test")
	if code, _ := adult.order(t, "gems", 60, 6000, ""); code != 200 {
		t.Fatalf("not a minor's order: %d", code)
	}
}

func TestDeviceLimit(t *testing.T) {
	f := newBuyFixture(t)
	var first *phone
	for i := range licence.MaxDevices {
		p := f.phone("alice@kario.test")
		p.sync(t)
		if i == 0 {
			first = p
		}
	}
	sixth := f.phone("alice@kario.test")
	if code := sixth.do(t, "GET", "/v1/store/licences", nil, nil, nil); code != 409 {
		t.Fatalf("a sixth phone: %d", code)
	}
	if code := first.do(t, "GET", "/v1/store/licences", nil, nil, nil); code == 409 {
		t.Fatal("a phone of the five refused")
	}
	if code, l := sixth.change(t, licence.DeviceRemove, first.id); code != 200 || len(l.Devices) != licence.MaxDevices-1 {
		t.Fatalf("a sixth phone takes one off: %d %+v", code, l)
	}
	sixth.sync(t)
	req, _ := http.NewRequest("GET", f.ts.URL+"/v1/store/licences", nil)
	req.Header.Set(licence.HeaderAccount, "bob@kario.test")
	forged := fmt.Sprintf(`{"device_id":"x","device_pub":"AAAA","app_id":"system.store","nonce":%q}`, licence.DeviceNonce(f.clock, "r"))
	req.Header.Set(licence.HeaderDevice, b64.EncodeToString([]byte(forged)))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("a statement that does not verify: %d", res.StatusCode)
	}
}

// TestDeviceStatementOnce: a phone's statement counts once, and without
// the keystore's root a device ID is its key's (else anyone's key would
// pass for an asserted phone).
func TestDeviceStatementOnce(t *testing.T) {
	f := newBuyFixture(t)
	alice := f.phone("alice@kario.test")
	att := alice.attest()
	h := map[string]string{licence.HeaderDevice: att}
	if code := alice.do(t, "GET", "/v1/store/licences", nil, h, nil); code != 200 {
		t.Fatalf("sync: %d", code)
	}
	if code := alice.do(t, "GET", "/v1/store/licences", nil, h, nil); code != 403 {
		t.Fatalf("the same statement again: %d", code)
	}
	long := map[string]string{licence.HeaderDevice: alice.statement(licence.DeviceNonce(f.clock, strings.Repeat("r", licence.MaxDeviceNonce)))}
	if code := alice.do(t, "GET", "/v1/store/licences", nil, long, nil); code != 403 {
		t.Fatalf("a statement over a nonce longer than an answer echoes: %d", code)
	}
	thief := f.phone("alice@kario.test")
	thief.id = alice.id
	if code := thief.do(t, "GET", "/v1/store/licences", nil, nil, nil); code != 403 {
		t.Fatalf("another key under the phone's ID: %d", code)
	}
	if code, _ := thief.order(t, "", 1, 600, ""); code != 403 {
		t.Fatalf("an order by another key under the phone's ID: %d", code)
	}
}

// TestAssertedAccounts: a store taking the account service's assertion
// buys for the account it names, on the phone it names, for this store,
// while current; the account's name a request says counts for nothing.
func TestAssertedAccounts(t *testing.T) {
	f := newBuyFixture(t)
	iss := newAssertIssuer(t)
	const origin = "https://store.kario.test"
	f.srv.Accounts = &AssertAccounts{Roots: func() map[string]keyset.Set { return iss.roots }, Audience: origin, Clock: f.srv.Clock}
	alice := f.phone("alice@kario.test")
	assert := func(p *phone, mod func(*licence.Assertion)) string {
		a := licence.Assertion{Account: "acct-alice", Name: "alice@kario.test", Device: p.id, Audience: origin,
			Issued: f.clock.Unix(), Expires: f.clock.Add(licence.MaxAssertion).Unix(), Nonce: fmt.Sprintf("nonce-%016d", f.n)}
		if mod != nil {
			mod(&a)
		}
		return iss.sign(t, a)
	}

	forger := f.phone("alice@kario.test")
	if code, _ := forger.order(t, "", 1, 600, ""); code != 401 {
		t.Fatalf("an order by the account's name alone: %d", code)
	}
	if code := forger.do(t, "GET", "/v1/store/licences", nil, nil, nil); code != 401 {
		t.Fatalf("a sync by the account's name alone: %d", code)
	}

	for name, mod := range map[string]func(*licence.Assertion){
		"for another store": func(a *licence.Assertion) { a.Audience = "https://other.kario.test" },
		"expired": func(a *licence.Assertion) {
			a.Issued, a.Expires = f.clock.Add(-20*time.Minute).Unix(), f.clock.Add(-11*time.Minute).Unix()
		},
		"not yet valid": func(a *licence.Assertion) {
			a.Issued, a.Expires = f.clock.Add(5*time.Minute).Unix(), f.clock.Add(10*time.Minute).Unix()
		},
		"for another phone": func(a *licence.Assertion) { a.Device = forger.id },
	} {
		alice.assertion = assert(alice, mod)
		if code, _ := alice.order(t, "", 1, 600, ""); code != 401 && code != 403 {
			t.Fatalf("an order with an assertion %s: %d", name, code)
		}
	}
	untrusted := newAssertIssuer(t)
	alice.assertion = untrusted.sign(t, licence.Assertion{Account: "acct-alice", Name: "alice@kario.test", Device: alice.id, Audience: origin,
		Issued: f.clock.Unix(), Expires: f.clock.Add(time.Minute).Unix(), Nonce: "0123456789abcdef"})
	if code, _ := alice.order(t, "", 1, 600, ""); code != 401 {
		t.Fatalf("an order with an assertion of a service the store does not trust: %d", code)
	}

	alice.assertion = assert(alice, nil)
	o := alice.buy(t, "", 1, 600, "")
	l, err := f.verifier().Licence([]byte(o.Licence))
	if err != nil || l.App != paidApp {
		t.Fatalf("licence: %+v, %v", l, err)
	}
	f.clock = f.clock.Add(9 * time.Minute)
	if res := alice.sync(t); len(res.Licences) != 1 {
		t.Fatalf("the cached assertion's sync: %d licences", len(res.Licences))
	}

	// Another phone with alice's assertion: neither its own statement nor
	// alice's phone's again gets it in.
	forger.assertion = alice.assertion
	if code := forger.do(t, "GET", "/v1/store/licences", nil, nil, nil); code != 403 {
		t.Fatalf("the assertion on another phone: %d", code)
	}
	h := map[string]string{licence.HeaderDevice: alice.attest()}
	if code := alice.do(t, "GET", "/v1/store/licences", nil, h, nil); code != 200 {
		t.Fatalf("sync: %d", code)
	}
	if code := forger.do(t, "GET", "/v1/store/licences", nil, h, nil); code != 403 {
		t.Fatalf("the assertion replayed with the phone's statement: %d", code)
	}
	f.clock = f.clock.Add(3 * time.Minute)
	if code := alice.do(t, "GET", "/v1/store/licences", nil, nil, nil); code != 401 {
		t.Fatalf("the assertion past its expiry: %d", code)
	}

	// The same account by its service's ID, whatever its name now.
	alice.assertion = assert(alice, func(a *licence.Assertion) { a.Name = "alice.new@kario.test" })
	alice.account = "alice.new@kario.test"
	if res := alice.sync(t); len(res.Licences) != 1 {
		t.Fatalf("the account renamed: %d licences", len(res.Licences))
	}
	bob := f.phone("bob@kario.test")
	bob.assertion = assert(bob, func(a *licence.Assertion) { a.Account, a.Name = "acct-bob", "alice@kario.test" })
	if res := bob.sync(t); len(res.Licences) != 0 {
		t.Fatalf("another account under alice's old name: %d licences", len(res.Licences))
	}
}

// A store refuses an assertion whose audience is over licence.MaxAudience,
// even one naming the store's own: no store has so long an origin.
func TestAssertedAudienceLength(t *testing.T) {
	iss := newAssertIssuer(t)
	now := time.Unix(1_800_000_000, 0)
	longest := "https://" + strings.Repeat("a.", 127) + ":65535"
	for audience, ok := range map[string]bool{longest: true, "https://a" + strings.TrimPrefix(longest, "https://"): false} {
		accts := &AssertAccounts{Roots: func() map[string]keyset.Set { return iss.roots }, Audience: audience, Clock: func() time.Time { return now }}
		r := httptest.NewRequest("GET", "/v1/store/licences", nil)
		r.Header.Set(licence.HeaderAssertion, iss.sign(t, licence.Assertion{Account: "acct-alice", Name: "alice@kario.test", Device: "PH-0123456789ab",
			Audience: audience, Issued: now.Unix(), Expires: now.Add(licence.MaxAssertion).Unix(), Nonce: "0123456789abcdef"}))
		if _, err := accts.Account(r); (err == nil) != ok {
			t.Errorf("an audience of %d bytes (licence.MaxAudience %d): %v", len(audience), licence.MaxAudience, err)
		}
	}
}

// assertIssuer is an account service: its root and the key it certified.
type assertIssuer struct {
	roots  map[string]keyset.Set
	signer *licence.Signer
}

func newAssertIssuer(t *testing.T) *assertIssuer {
	t.Helper()
	_, root, _ := ed25519.GenerateKey(rand.Reader)
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Unix(1_800_000_000, 0)
	cert, err := licence.CertifyAccount(root, "kario-account", key.Public().(ed25519.PublicKey), now.Add(-time.Hour), now.Add(80*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return &assertIssuer{roots: map[string]keyset.Set{"kario-account": {root.Public().(ed25519.PublicKey)}},
		signer: &licence.Signer{Key: key, Cert: cert}}
}

func (i *assertIssuer) sign(t *testing.T, a licence.Assertion) string {
	t.Helper()
	rec, err := i.signer.Sign(licence.FormatAssertion, a, time.Unix(a.Issued, 0))
	if err != nil {
		t.Fatal(err)
	}
	return b64.EncodeToString(rec)
}

func TestProductsAuth(t *testing.T) {
	f := newBuyFixture(t)
	bob := developer(t, f.ts, "Bob", "91310000MA1FL0000N")
	f.products(t, paidApp, "Bob", bob, 403, licence.Product{App: paidApp, Kind: licence.KindApp, Price: 1})
	f.products(t, paidApp, "Alice", f.dev, 422, licence.Product{App: paidApp, ID: "x", Kind: licence.KindConsumable, Price: 1})
	f.products(t, paidApp, "Alice", f.dev, 422, licence.Product{App: "org.example.other", Kind: licence.KindApp, Price: 1})
	f.publish(t, "org.example.unpriced", true)
	if _, ok := f.catalog(t)["org.example.unpriced"]; ok {
		t.Fatal("a paid app without a price is offered")
	}
	var ps []licence.Product
	if code := call(t, "GET", f.ts.URL+"/v1/store/products?app="+paidApp+"&ids=gems,pro", "", nil, &ps); code != 200 || len(ps) != 2 {
		t.Fatalf("products: %d %+v", code, ps)
	}

	// The signature covers the body: the same headers with the app's price
	// cut are refused. A request is taken once: sent again after a change
	// within its time, it would undo the change.
	list := func(price int64) []byte {
		raw, _ := json.Marshal(map[string]any{"products": []licence.Product{{App: paidApp, Kind: licence.KindApp, Price: price},
			{App: paidApp, ID: "gems", Kind: licence.KindConsumable, Title: "100 gems", Price: 100}}})
		return raw
	}
	now := time.Now().Unix()
	if code := f.postProducts(t, paidApp, "Alice", f.dev, now, list(800), nil); code != 200 {
		t.Fatalf("a new price: %d", code)
	}
	if code := f.postProducts(t, paidApp, "Alice", f.dev, now, list(1), list(800)); code != 403 {
		t.Fatalf("the same headers with the price cut: %d", code)
	}
	if code := f.postProducts(t, paidApp, "Alice", f.dev, now, list(800), nil); code != 409 {
		t.Fatalf("the same request again: %d", code)
	}
	ps = nil
	if code := call(t, "GET", f.ts.URL+"/v1/store/products?app="+paidApp, "", nil, &ps); code != 200 || len(ps) != 2 || ps[0].Kind != licence.KindApp || ps[0].Price != 800 {
		t.Fatalf("the products after: %d %+v", code, ps)
	}
}

func TestPurchasesFileKept(t *testing.T) {
	dir := t.TempDir()
	store, err := pkg.DevStore(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "purchases.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(dir, store, token)
	s.Accounts = HeaderAccounts{}
	ts := httptest.NewServer(s.Routes())
	defer ts.Close()
	if code := call(t, "POST", ts.URL+"/v1/store/orders", "", map[string]string{}, nil); code != 500 {
		t.Fatalf("orders with a purchases file that does not read: %d", code)
	}
	if raw, _ := os.ReadFile(path); !strings.HasPrefix(string(raw), "{broken") {
		t.Fatal("the purchases file was written over")
	}
}

// syncWith syncs, giving the phone's push token on system.store.
func (p *phone) syncWith(t *testing.T, pushToken string) licence.SyncResponse {
	t.Helper()
	var res licence.SyncResponse
	if code := p.do(t, "GET", "/v1/store/licences", nil, map[string]string{licence.HeaderPush: pushToken}, &res); code != 200 {
		t.Fatalf("sync: %d", code)
	}
	return res
}

// After a purchase or a refund the account's other phones are pushed to
// sync, the phone that asked syncing by itself; a refund by the staff
// pushes all of them. The push is signed, says only sync and the
// account's next sequence number, which the next sync's answer gives too.
func TestPushToSync(t *testing.T) {
	f := newBuyFixture(t)
	type sent struct{ token, data string }
	pushed := make(chan sent, 16)
	f.srv.Push = func(token, data string) error { pushed <- sent{token, data}; return nil }
	a, b, other := f.phone("lei@kario.test"), f.phone("lei@kario.test"), f.phone("wu@kario.test")
	a.syncWith(t, "tok-a")
	b.syncWith(t, "tok-b")
	other.syncWith(t, "tok-c")
	expect := func(what string, wantSeq int64, tokens ...string) {
		t.Helper()
		got := map[string]bool{}
		for range tokens {
			select {
			case p := <-pushed:
				n, err := f.verifier().Push([]byte(p.data))
				if err != nil || n.Seq != wantSeq {
					t.Fatalf("%s: push to %s: %+v, %v", what, p.token, n, err)
				}
				var body map[string]any
				rec, _ := licence.Parse([]byte(p.data))
				if json.Unmarshal([]byte(rec.Body), &body) != nil || len(body) != 2 {
					t.Errorf("%s: the push says more than sync and its number: %s", what, rec.Body)
				}
				got[p.token] = true
			case <-time.After(5 * time.Second):
				t.Fatalf("%s: pushed to %v, want %v", what, got, tokens)
			}
		}
		for _, tok := range tokens {
			if !got[tok] {
				t.Errorf("%s: no push to %s", what, tok)
			}
		}
		select {
		case p := <-pushed:
			t.Errorf("%s: also pushed to %s", what, p.token)
		case <-time.After(50 * time.Millisecond):
		}
	}
	syncSeq := func(p *phone, tok string) (*licence.Sync, licence.SyncResponse) {
		t.Helper()
		res := p.syncWith(t, tok)
		sy, err := f.verifier().Sync([]byte(res.Sync))
		if err != nil {
			t.Fatal(err)
		}
		return sy, res
	}

	o := a.buy(t, "", 1, 600, "")
	expect("bought on a", 1, "tok-b")
	if sy, res := syncSeq(b, "tok-b"); sy.Seq != 1 || len(res.Licences) != 1 {
		t.Fatalf("b's sync after the push: seq %d, %d licences", sy.Seq, len(res.Licences))
	}
	l, _ := f.verifier().Licence([]byte(o.Licence))
	if code := call(t, "POST", f.ts.URL+"/v1/admin/refunds/"+l.Transaction, token, map[string]string{}, nil); code != 200 {
		t.Fatalf("staff refund: %d", code)
	}
	expect("refunded by the staff", 2, "tok-a", "tok-b")
	if sy, _ := syncSeq(b, "tok-b"); sy.Seq != 2 || len(sy.Revoked) != 1 || sy.Revoked[0] != l.ID {
		t.Fatalf("b's sync after the refund: %+v", sy)
	}
	gold := a.buy(t, "gold", 1, 1200, "")
	expect("a product bought on a", 3, "tok-b")
	nl, _ := f.verifier().Licence([]byte(gold.Licence))
	if st := a.refund(t, nl.Transaction); st != licence.RefundDone {
		t.Fatalf("a's refund: %s", st)
	}
	expect("refunded on a", 4, "tok-b")
	if sy, _ := syncSeq(other, "tok-c"); sy.Seq != 0 {
		t.Errorf("another account's sequence: %d", sy.Seq)
	}
	f.srv.Push = nil
	a.buy(t, "pro", 1, 1500, "")
	if sy, _ := syncSeq(b, "tok-b"); sy.Seq != 5 {
		t.Errorf("a change without a push service still counts: seq %d", sy.Seq)
	}
}

// The staff retire a leaked licence key from a time on: it goes on the
// signed revocation list, a licence it signed before still counts and one
// signed from then (a forgery) is refused, for downloads too, and a new
// key signs from now.
func TestRetireLicenceKey(t *testing.T) {
	f := newBuyFixture(t)
	a := f.phone("lei@kario.test")
	o := a.buy(t, "", 1, 600, "")
	old := f.srv.signer
	oldID := keyset.ID(old.Key.Public().(ed25519.PublicKey))
	f.clock = f.clock.Add(time.Hour)
	at := f.clock.Unix()
	retire := "/v1/admin/licence-key/retire"
	if code := call(t, "POST", f.ts.URL+retire, token, map[string]any{"at": at + 1}, nil); code != 400 {
		t.Fatalf("retired from a time to come: %d", code)
	}
	if code := call(t, "POST", f.ts.URL+retire, "", map[string]any{}, nil); code == 200 {
		t.Fatal("retired by anyone")
	}
	var res struct {
		Retired string `json:"retired"`
		At      int64  `json:"at"`
	}
	if code := call(t, "POST", f.ts.URL+retire, token, map[string]any{"at": at, "reason": "leaked"}, &res); code != 200 || res.Retired != oldID || res.At != at {
		t.Fatalf("retire: %d %+v", code, res)
	}
	list := signedRevocations(t, f.srv, f.ts)
	if len(list.Keys) != 1 || list.Keys[0].Key != oldID || list.Keys[0].At != at || list.Keys[0].Reason != "leaked" {
		t.Fatalf("revocation list: %+v", list.Keys)
	}
	v := f.verifier()
	v.Retired = map[string]int64{list.Keys[0].Key: list.Keys[0].At}
	l, err := v.Licence([]byte(o.Licence))
	if err != nil {
		t.Fatalf("a licence signed before the retirement: %v", err)
	}
	forgedLic := *l
	forgedLic.Issued = at
	forged, err := old.Sign(licence.FormatLicence, forgedLic, f.clock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Licence(forged); !errors.Is(err, licence.ErrRetired) {
		t.Errorf("signed by the retired key after: %v", err)
	}
	if code := a.download(t, string(forged), o.Grant); code != 402 {
		t.Errorf("a download with the forgery: %d", code)
	}
	if code := a.download(t, o.Licence, o.Grant); code != 200 {
		t.Errorf("a download with the licence bought before: %d", code)
	}
	gold := a.buy(t, "gold", 1, 1200, "")
	rec, err := licence.Parse([]byte(gold.Licence))
	if err != nil || rec.Key == oldID {
		t.Fatalf("signed after the retirement with %s (%v)", rec.Key, err)
	}
	if _, err := v.Licence([]byte(gold.Licence)); err != nil {
		t.Errorf("the new key's licence: %v", err)
	}
	if again := New(f.srv.dir, f.srv.store, token); len(again.buy.Retired) != 1 || again.issued() < list.Issued {
		t.Errorf("after a restart: %+v", again.buy.Retired)
	}
}
