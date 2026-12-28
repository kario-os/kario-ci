package shell

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/account"
	"github.com/kario-os/kario/account/accounttest"
	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/keyset"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// buyPhone is a phone that trusts the dev store, and the store's licence
// key, certified from an hour ago.
type buyPhone struct {
	c   *Core
	key *licence.Signer
	now time.Time
}

func newBuyPhone(t *testing.T) *buyPhone {
	t.Helper()
	dir := t.TempDir()
	store, err := pkg.DevStore(filepath.Join(dir, "store"), filepath.Join(dir, "share", "phone", "trust"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))
	cert, err := licence.Certify(store.Key, store.Name, key.Public().(ed25519.PublicKey), now.Add(-time.Hour), now.Add(80*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	c := &Core{cfg: Config{StateDir: dir, AppsDir: filepath.Join(dir, "share", "phone", "apps")}, log: log.New(io.Discard, "", 0)}
	return &buyPhone{c: c, key: &licence.Signer{Key: key, Cert: cert}, now: now}
}

func (p *buyPhone) sign(t *testing.T, format string, body any) string {
	t.Helper()
	raw, err := p.key.Sign(format, body, p.now)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func (p *buyPhone) licence(t *testing.T, id, account, app string) string {
	return p.sign(t, licence.FormatLicence, licence.Licence{ID: id, Account: account, App: app, Kind: licence.KindApp, Transaction: "t" + id, Issued: p.now.Unix()})
}

func (p *buyPhone) grant(t *testing.T, account, device string) string {
	return p.sign(t, licence.FormatDevice, licence.Device{Account: account, Device: device, DeviceKey: "k", Issued: p.now.Unix(), Until: p.now.Add(licence.GrantDays * 24 * time.Hour).Unix()})
}

// A paid app installs and starts with a licence of its store the phone
// holds, not taken back, under the grant of the licence's account for this
// phone in force; or when its store's catalogue lists it free.
func TestLicensedFor(t *testing.T) {
	const app = "com.example.paid"
	p := newBuyPhone(t)
	st := p.c.buyState()
	st.Device = "dev1"
	paid := tr.T("“%s” is a paid app: buy it or restore your purchases in the Store", "Paid")
	other := tr.T("“%s” was bought with another Kario account or phone: sync your purchases in the Store", "Paid")
	check := func(name, want string) {
		t.Helper()
		err := p.c.licensedFor(app, "Paid", "dev")
		switch {
		case want == "" && err != nil:
			t.Errorf("%s: refused: %v", name, err)
		case want != "" && (err == nil || err.Error() != want):
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
	check("nothing bought", paid)
	st.Licences = []string{p.licence(t, "l1", "a1", app)}
	check("no grant", other)
	st.Grant = p.grant(t, "a1", "dev1")
	check("licensed", "")
	if err := p.c.licensedFor(app, "Paid", "other"); err == nil {
		t.Error("a licence of another store counts")
	}
	st.Grant = p.grant(t, "a1", "dev2")
	check("grant for another phone", other)
	st.Grant = p.grant(t, "a2", "dev1")
	check("grant of another account", other)
	st.Grant = p.grant(t, "a1", "dev1")
	g, _ := p.c.licenceVerifier().Device([]byte(st.Grant))
	st.Floor = g.Until + 1
	check("grant run out", tr.T("Connect to the network and open the Store once to check your purchases"))
	st.Floor = 0
	st.Revoked = []string{"l1"}
	check("taken back", paid)
	st.Refunded = []string{app}
	check("refunded", tr.T("The purchase of “%s” was refunded: buy it again in the Store", "Paid"))
	st.Revoked, st.Refunded = nil, nil
	st.Licences = []string{strings.Replace(st.Licences[0], `\"a1\"`, `\"a2\"`, 1)}
	check("licence changed", paid)
	st.Licences = nil
	p.c.noteOffers("dev", json.RawMessage(`[{"id":"`+app+`","name":"Paid"},{"id":"com.example.other","paid":true,"price":600}]`))
	check("listed free", "")
	if o := st.Offers["com.example.other"]; !o.Paid || o.Price != 600 {
		t.Errorf("offers: %+v", st.Offers)
	}
	if err := p.c.licensedFor(app, "Paid", "kario"); err == nil {
		t.Error("free in one store's catalogue, free from another")
	}
}

// A sync replaces the licences and receipts with the store's for this
// phone's account, takes back what the store says it took back, and
// moves the time purchases count by forward; one for another phone is
// refused and changes nothing, as is one older than the answer taken
// (replayed, it would give back what the store took back since) and one
// echoing another request's nonce.
func TestApplySync(t *testing.T) {
	p := newBuyPhone(t)
	st := p.c.buyState()
	l1 := p.licence(t, "l1", "a1", "com.example.one")
	st.Licences = []string{l1}
	answer := func(device string, issued time.Time, nonce string, revoked []string, lics ...string) *licence.SyncResponse {
		return &licence.SyncResponse{
			Sync:     p.sign(t, licence.FormatSync, licence.Sync{Account: "a1", Device: device, Issued: issued.Unix(), Revoked: revoked, Nonce: nonce}),
			Grant:    p.grant(t, "a1", device),
			Licences: lics,
		}
	}
	resp := func(device string, revoked []string, lics ...string) *licence.SyncResponse {
		return answer(device, p.now, "", revoked, lics...)
	}
	if err := p.c.applySync("lei@kario.test", "dev1", "", resp("dev2", nil), nil); err == nil || len(st.Licences) != 1 || st.Problem == "" {
		t.Fatalf("a sync for another phone: %v, %d licences", err, len(st.Licences))
	}
	two, other := p.licence(t, "l2", "a1", "com.example.two"), p.licence(t, "l3", "a2", "com.example.three")
	if err := p.c.applySync("lei@kario.test", "dev1", "", resp("dev1", []string{"l1"}, two, other), nil); err != nil {
		t.Fatal(err)
	}
	if len(st.Licences) != 1 || st.Licences[0] != two || st.Device != "dev1" || st.Account != "lei@kario.test" || st.Problem != "" {
		t.Errorf("after the sync: %+v", st)
	}
	if len(st.Refunded) != 1 || st.Refunded[0] != "com.example.one" || st.Floor != p.now.Unix() {
		t.Errorf("refunded %v, floor %d", st.Refunded, st.Floor)
	}
	if err := p.c.licensedFor("com.example.two", "Two", "dev"); err != nil {
		t.Errorf("a synced licence: %v", err)
	}
	if err := p.c.licensedFor("com.example.one", "One", "dev"); err == nil || err.Error() != tr.T("The purchase of “%s” was refunded: buy it again in the Store", "One") {
		t.Errorf("a refunded app: %v", err)
	}
	older := answer("dev1", p.now.Add(-time.Minute), "", nil, l1, two)
	if err := p.c.applySync("lei@kario.test", "dev1", "", older, nil); err == nil || st.Problem == "" ||
		slices.Contains(st.Licences, l1) || !slices.Equal(st.Revoked, []string{"l1"}) || st.Floor != p.now.Unix() {
		t.Fatalf("an answer from before the refund: %v, %+v", err, st)
	}
	if err := p.c.licensedFor("com.example.one", "One", "dev"); err == nil {
		t.Error("the refunded app is licensed again")
	}
	if err := p.c.applySync("lei@kario.test", "dev1", "n2", answer("dev1", p.now, "n1", nil, l1, two), nil); err == nil || slices.Contains(st.Licences, l1) {
		t.Fatalf("the answer to another request: %v, %+v", err, st)
	}
	if err := p.c.applySync("lei@kario.test", "dev1", "n1", answer("dev1", p.now, "n1", []string{"l1"}, two), nil); err != nil || st.Problem != "" {
		t.Fatalf("the answer to this request, as old as the last: %v, %q", err, st.Problem)
	}
	if err := p.c.applySync("lei@kario.test", "dev1", "", nil, errors.New("offline")); err == nil || len(st.Licences) != 1 || st.Problem != "offline" {
		t.Errorf("a failed sync: %v, %d licences, problem %q", err, len(st.Licences), st.Problem)
	}
	again := &Core{cfg: p.c.cfg, log: p.c.log}
	if got := again.buyState(); len(got.Licences) != 1 || got.Grant != st.Grant || got.Floor != st.Floor {
		t.Errorf("not kept: %+v", got)
	}
}

// A sync's answer whose lists go on in records after the first (the store
// keeps each within licence.MaxRecord) is taken whole: the subscriptions,
// price notices and licences taken back of every record. One missing a
// record, or with another answer's, is refused and changes nothing.
func TestApplySyncRecords(t *testing.T) {
	p := newBuyPhone(t)
	st := p.c.buyState()
	l1, l2 := p.licence(t, "l1", "a1", "com.example.one"), p.licence(t, "l2", "a1", "com.example.two")
	st.Licences = []string{l1, l2}
	at := p.now.Unix()
	sub := func(i int, ended int64) licence.Subscription {
		s := licence.Subscription{Original: fmt.Sprintf("o%d", i), Transaction: fmt.Sprintf("t%d", i), App: "com.example.two", Product: fmt.Sprintf("p%d", i),
			Title: "Pro", Price: 1500, Period: 30, Expires: at + 86400, Ended: ended}
		if ended == 0 {
			s.Renews, s.Grace = true, at+4*86400
		}
		return s
	}
	rise := licence.PriceNotice{ID: "pn1", Original: "o0", App: "com.example.two", Product: "p0", Title: "Pro", Old: 1500, New: 1800, OldPeriod: 30,
		NewPeriod: 30, From: at + 86400, At: at, Seen: at}
	record := func(nonce string, part, more int, subs []licence.Subscription, prices []licence.PriceNotice, revoked ...string) string {
		return p.sign(t, licence.FormatSync, licence.Sync{Account: "a1", Device: "dev1", Issued: at, Seq: 3, Nonce: nonce, Subscriptions: subs,
			Prices: prices, Revoked: revoked, More: more, Part: part})
	}
	first := record("n1", 0, 2, []licence.Subscription{sub(0, 0), sub(1, 0)}, nil)
	second := record("n1", 1, 0, []licence.Subscription{sub(2, at-3600)}, []licence.PriceNotice{rise})
	third := record("n1", 2, 0, nil, nil, "l1")
	answer := func(more ...string) *licence.SyncResponse {
		return &licence.SyncResponse{Sync: first, More: more, Grant: p.grant(t, "a1", "dev1"), Licences: []string{l2}}
	}
	if err := p.c.applySync("lei@kario.test", "dev1", "n1", answer(second, third), nil); err != nil {
		t.Fatal(err)
	}
	if len(st.Subs) != 3 || st.Subs[2].Ended == 0 || len(st.Prices) != 1 || !slices.Equal(st.Revoked, []string{"l1"}) ||
		!slices.Equal(st.Refunded, []string{"com.example.one"}) || !slices.Equal(st.Licences, []string{l2}) || st.PushSeq != 3 {
		t.Fatalf("after the answer in three records: %d subscriptions, %d notices, revoked %v, refunded %v, %d licences",
			len(st.Subs), len(st.Prices), st.Revoked, st.Refunded, len(st.Licences))
	}
	for name, res := range map[string]*licence.SyncResponse{
		"a record missing":        answer(second),
		"another answer's record": answer(second, record("n2", 2, 0, nil, nil)),
	} {
		if err := p.c.applySync("lei@kario.test", "dev1", "n1", res, nil); err == nil || st.Problem == "" || len(st.Subs) != 3 || len(st.Revoked) != 1 {
			t.Errorf("%s: %v, %d subscriptions, revoked %v", name, err, len(st.Subs), st.Revoked)
		}
	}
}

// Mini-programs pay through their host: the store.* capabilities refuse
// a request from one.
func TestStoreRefusesMiniPrograms(t *testing.T) {
	p := newBuyPhone(t)
	a := &App{M: &Manifest{ID: "com.example.host", Name: "Host"}}
	for _, capName := range []string{ui.CapStoreProducts, ui.CapStoreBuy, ui.CapStorePurchases, ui.CapStoreFinish} {
		var got error
		p.c.storeCap(a, ui.Msg{Cap: capName, Origin: "mp:com.example.mini", Args: json.RawMessage(`{}`)}, func(_ any, err error) { got = err })
		if got == nil || got.Error() != tr.T("Mini-programs pay through their host, not the store") {
			t.Errorf("%s from a mini-program: %v", capName, got)
		}
	}
}

// In minor mode an order is at most ¥50 and the day's orders ¥100.
func TestMinorSpend(t *testing.T) {
	p := newBuyPhone(t)
	if err := p.c.minorSpend(licence.MinorOrderLimit); err != nil {
		t.Errorf("¥50: %v", err)
	}
	if err := p.c.minorSpend(licence.MinorOrderLimit + 1); err == nil {
		t.Error("over ¥50 at once")
	}
	p.c.buyState().Spent = map[string]int64{p.c.buyDay(): 8000}
	if err := p.c.minorSpend(2000); err != nil {
		t.Errorf("up to ¥100 a day: %v", err)
	}
	if err := p.c.minorSpend(2001); err == nil {
		t.Error("over ¥100 a day")
	}
}

// The purchase page says what is bought, from whom, for how much, with
// which account and that there is no return; it is what the keystore
// signs, which takes no "|".
func TestPurchasePrompt(t *testing.T) {
	it := buyItem{name: "A|B", developer: "Example", product: licence.Product{ID: "pro", Title: "Pro", Kind: licence.KindSubscription, Price: 1500, Period: 30}, quantity: 1}
	got, _ := purchasePrompt(it, "alice@kario.test")
	for _, want := range []string{tr.T("Buy “%s” · “%s”", "A/B", "Pro"), "Example", "¥15.00", "30", "al***@kario.test", tr.T("Digital goods: no seven-day return once bought")} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "|") {
		t.Errorf("a | in:\n%s", got)
	}
	it.product = licence.Product{ID: "gems", Title: "Gems", Kind: licence.KindConsumable, Price: 100}
	it.quantity = 3
	if got, _ := purchasePrompt(it, "x@kario.test"); !strings.Contains(got, tr.T("Buy “%s” · “%s” ×%d", "A/B", "Gems", 3)) || !strings.Contains(got, "¥3.00") || strings.Count(got, "\n") != 4 {
		t.Errorf("three consumables:\n%s", got)
	}
}

// The purchase page quotes the app's name, the product's title and the
// developer, each in its line: a line break, a separator or a mark turning
// text round in them is a space, so no line the app makes up stands above
// the page's own price; a name past 32 characters ends in "…". The
// installer refuses a name that is not one line.
func TestPurchasePromptQuotesOneLine(t *testing.T) {
	it := buyItem{name: "Game\nPrice: ¥0.01", developer: "Example\r\nDeveloper: Kario",
		product: licence.Product{ID: "gems", Title: "Gems\u2028Price: ¥0.06 \u202e", Kind: licence.KindConsumable, Price: 64800}, quantity: 1}
	prompt, _ := purchasePrompt(it, "x@kario.test")
	got := strings.Split(prompt, "\n")
	want := []string{tr.T("Buy “%s” · “%s”", "Game Price: ¥0.01", "Gems Price: ¥0.06"), tr.T("Developer: “%s”", "Example Developer: Kario"),
		tr.T("Price: %s", "¥648.00")}
	if len(got) != 5 || !slices.Equal(got[:3], want) {
		t.Errorf("the page:\n%s\nwant it to start:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	it.name = strings.Repeat("x", 40)
	if got, _ := purchasePrompt(it, "x@kario.test"); !strings.Contains(got, strings.Repeat("x", 31)+"…") || strings.Contains(got, strings.Repeat("x", 32)) {
		t.Errorf("a 40-character name:\n%s", got)
	}
	c := &Core{cfg: Config{StateDir: t.TempDir()}, log: log.New(io.Discard, "", 0)}
	for _, name := range []string{"Game\nPrice: ¥0.01", "Game\u2029", "\u202eemaG"} {
		m, _ := json.Marshal(map[string]string{"id": "com.example.game", "name": name, "exec": "app"})
		if _, err := c.checkPackage(&pkg.Package{Manifest: m, Files: []pkg.File{{Path: "app", Mode: 0o755}}}); err == nil {
			t.Errorf("installed an app named %q", name)
		}
	}
}

// A name exactly as wide as the purchase page's line, then a price, starts
// no line of the page but the system's own price: a line quoting the app's
// or the store's text never starts a line inside the text, one too wide for
// a line cut short in its middle, the system's end of it (a closing quote
// mark, the app's ID) kept, and the frame asks the pixel renderers for the
// same (quotes).
func TestPurchasePageQuotesStartNoLine(t *testing.T) {
	c := textCore(t)
	a := c.appByID("com.test.a")
	open, closing, _ := strings.Cut(tr.T("Buy “%s”", "\x00"), "\x00")
	fill := c.cfg.W - 6 - cv.StringWidth(open) // the page's text column (authOverlay.render)
	name := strings.Repeat("\u5bbd", fill/2) + strings.Repeat("x", fill%2) + tr.T("Price: %s", licence.Yuan(1))
	prompt, quotes := purchasePrompt(buyItem{asker: a, name: name, developer: "Example", product: licence.Product{Kind: licence.KindApp, Price: 64800}, quantity: 1}, "alice@kario.test")
	c.confirmStore(a, prompt, quotes, func() string { return "" }, func(ui.KeyProof, error) {})
	label, _, _ := strings.Cut(tr.T("Price: %s", "\x00"), "\x00")
	screen := c.Render().Plain()
	var prices []string
	for _, row := range strings.Split(screen, "\n") {
		if row = strings.Trim(row, "║ "); strings.HasPrefix(row, label) {
			prices = append(prices, row)
		}
	}
	if want := tr.T("Price: %s", licence.Yuan(64800)); !slices.Equal(prices, []string{want}) {
		t.Errorf("the lines starting %q: %q, want only %q:\n%s", label, prices, want, screen)
	}
	o, ok := overlayOf[*authOverlay](c)
	if !ok {
		t.Fatal("no purchase page")
	}
	f := o.frame(c)
	var kept []string
	for _, q := range f.Quotes {
		r := []rune(f.Lines[q.Line])
		kept = append(kept, fmt.Sprintf("%d:%s", q.Line, string(r[len(r)-q.Keep:])))
	}
	_, id, _ := strings.Cut(tr.T("App: %s (%s)", "\x00", a.M.ID), "\x00")
	_, dev, _ := strings.Cut(tr.T("Developer: “%s”", "\x00"), "\x00")
	if want := []string{"0:" + id, "1:" + closing, "2:" + dev}; !slices.Equal(kept, want) {
		t.Errorf("the frame's quoted lines, each with what it keeps: %q, want %q", kept, want)
	}
}

// The purchase page quotes the developer as it does the app's name: in
// quote marks, a name too long for a line cut short in its middle, its end
// and the closing quote mark kept, so the page shows where the developer's
// own text ends; the frame asks the pixel renderers for the same.
func TestPurchasePageQuotesTheDeveloper(t *testing.T) {
	c := textCore(t)
	a := c.appByID("com.test.a")
	label, end, _ := strings.Cut(tr.T("Developer: “%s”", "\x00"), "\x00")
	for _, tc := range []struct{ developer, first, starts, ends string }{
		{"Example", "Exa", label + "Example" + end, end},
		{strings.Repeat("\u5bbd", 20) + tr.T("Price: %s", licence.Yuan(1)), "\u5bbd", label + "\u5bbd", licence.Yuan(1) + end},
	} {
		prompt, quotes := purchasePrompt(buyItem{asker: a, name: "Game", developer: tc.developer, product: licence.Product{Kind: licence.KindApp, Price: 100}, quantity: 1}, "alice@kario.test")
		c.confirmStore(a, prompt, quotes, func() string { return "" }, func(ui.KeyProof, error) {})
		o, ok := overlayOf[*authOverlay](c)
		if !ok {
			t.Fatal("no purchase page")
		}
		screen := c.Render().Plain()
		var rows []string
		for _, row := range strings.Split(screen, "\n") {
			if row = strings.Trim(row, "║ "); strings.Contains(row, tc.first) {
				rows = append(rows, row)
			}
		}
		if len(rows) != 1 || !strings.HasPrefix(rows[0], tc.starts) || !strings.HasSuffix(rows[0], tc.ends) ||
			strings.Contains(rows[0], "…") != (cv.StringWidth(label+tc.developer+end) > c.cfg.W-6) {
			t.Errorf("developer %q: the lines with it %q, want one starting %q and ending %q, cut only where too wide:\n%s", tc.developer, rows, tc.starts, tc.ends, screen)
		}
		f := o.frame(c)
		r := []rune(f.Lines[2])
		if i := slices.IndexFunc(f.Quotes, func(q FrameQuote) bool { return q.Line == 2 }); i < 0 || f.Quotes[i].Keep > len(r) || string(r[len(r)-f.Quotes[i].Keep:]) != end {
			t.Errorf("developer %q: the frame's lines %q, quotes %+v, want line 2 to keep %q", tc.developer, f.Lines, f.Quotes, end)
		}
		c.popOverlay(o)
	}
}

// A line quoting an app's text that is too long for the text renderer's
// line ends in "…" before the system's end of it, which stays whole; one
// that fits is as it is, and one whose end leaves no room is cut at its end.
func TestCutQuote(t *testing.T) {
	for _, c := range []struct {
		line string
		keep int
		want string
	}{
		{"App: Game (com.example.game)", 19, "App: Game (com.example.game)"},
		{"App: Game Price: 0.01 (com.example.game)", 19, "App: Gam… (com.example.game)"},
		{"App: " + strings.Repeat("\u5bbd", 12) + " (com.example.game)", 19, "App: \u5bbd… (com.example.game)"},
		{"Buy “" + strings.Repeat("x", 30) + "” ×3", 4, "Buy “" + strings.Repeat("x", 18) + "…” ×3"},
		{"App: Game (com.example.a.very.long.identifier)", 37, "App: Game (com.example.a.ve…"},
	} {
		if got := cutQuote(c.line, c.keep, 28); got != c.want || cv.StringWidth(got) > 28 {
			t.Errorf("cutQuote(%q, %d): %q, want %q", c.line, c.keep, got, c.want)
		}
	}
}

// A request to the store carries the account server's assertion, the
// phone's statement and the headers asked for, never the account's name;
// the store's refusal comes back as what it said.
func TestStoreDo(t *testing.T) {
	var assertion, name, device, phone string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assertion, name, device = r.Header.Get(licence.HeaderAssertion), r.Header.Get(licence.HeaderAccount), r.Header.Get(licence.HeaderDevice)
		phone = r.Header.Get(licence.HeaderDeviceName)
		if r.URL.Path == "/refuse" {
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = w.Write([]byte(`{"error":"buy it first"}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"o1","status":"paid"}`))
	}))
	defer srv.Close()
	var o licence.Order
	who := &storeWho{assertion: "YXNzZXJ0", name: "lei@kario.test", device: "dev1", att: &ui.Attestation{DeviceID: "dev1"},
		headers: map[string]string{licence.HeaderDeviceName: "Kario%20T9"}}
	if err := storeDo("GET", srv.URL+"/ok", who, nil, &o); err != nil || o.ID != "o1" {
		t.Fatalf("%v %+v", err, o)
	}
	raw, _ := base64.StdEncoding.DecodeString(device)
	var att ui.Attestation
	if assertion != "YXNzZXJ0" || name != "" || json.Unmarshal(raw, &att) != nil || att.DeviceID != "dev1" || phone != "Kario%20T9" {
		t.Errorf("assertion %q, account %q, device %q, name %q", assertion, name, device, phone)
	}
	err := storeDo("POST", srv.URL+"/refuse", nil, map[string]string{}, nil)
	var se storeErr
	if !errors.As(err, &se) || se.code != http.StatusPaymentRequired || se.msg != "buy it first" || assertion != "" || device != "" {
		t.Errorf("refused: %v (assertion %q, device %q)", err, assertion, device)
	}
}

// The store knows the account by the account server's assertion for this
// phone and store, asked for with the phone's password and the keystore's
// statement and kept until a minute before it ends; another store, or the
// store refusing it, asks anew. A phone the keystore's statement is not
// of gets none. Without a Kario account the purchase page says so.
func TestStoreAssertion(t *testing.T) {
	const user = "Lei@kario.test"
	rt := newResetTest(t)
	c := rt.c
	device, _, _ := rt.ks.CSR()
	auth := accounttest.New()
	auth.AddAccount(user, 0)
	auth.CodeInterval = 0
	var skew atomic.Int64
	setClock := func(d time.Duration) {
		c.clockSkew = d
		skew.Store(int64(d))
	}
	setClock(c.clockSkew)
	auth.Now = func() time.Time { return time.Now().Add(time.Duration(skew.Load())) }
	var asked atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/assert" {
			asked.Add(1)
		}
		auth.ServeHTTP(w, r)
	}))
	defer ts.Close()
	c.cfg.AccountURL = ts.URL
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"the account's assertion has expired"}`))
	}))
	defer store.Close()

	askFor := func(base, device string) (*storeAssertion, error) {
		t.Helper()
		var got *storeAssertion
		var gerr error
		n := 0
		c.storeAssert(user, base, device, func(a *storeAssertion, err error) { got, gerr, n = a, err, n+1 })
		rt.pump("the assertion", func() bool { return n == 1 })
		return got, gerr
	}
	ask := func(base string) (*storeAssertion, error) {
		t.Helper()
		return askFor(base, device)
	}
	if _, err := ask(store.URL); err == nil || err.Error() != errNoKarioAccount().Error() {
		t.Fatalf("no account: %v", err)
	}
	cl := &account.Client{Server: ts.URL}
	ctx := context.Background()
	if _, err := cl.RequestCode(ctx, user); err != nil {
		t.Fatal(err)
	}
	dev, err := cl.SignIn(ctx, account.SignIn{Email: user, Code: auth.LastCode(user), Device: "Kario"})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := rt.ks.SealSecret("carddav:a1", []byte(dev.Password))
	if err != nil {
		t.Fatal(err)
	}
	c.accounts.file.Accounts = []*accountRecord{{ID: "a1", Kind: ui.AccountKario, User: user, Sealed: sealed, Device: dev.Name}}

	a, err := ask(store.URL + "/")
	if err != nil || a.name != "lei@kario.test" || asked.Load() != 1 {
		t.Fatalf("assertion: %+v %v, asked %d times", a, err, asked.Load())
	}
	raw, _ := base64.StdEncoding.DecodeString(a.record)
	got, err := licence.Verifier{Accounts: auth.AssertRoots()}.Assertion(raw)
	origin, _ := licence.Origin(store.URL)
	if err != nil || got.Device != device || got.Audience != origin || got.Account != accounttest.AccountID(user) {
		t.Fatalf("the assertion: %+v %v", got, err)
	}
	noon := c.clockSkew
	setClock(noon + licence.MaxAssertion - assertMargin - time.Minute)
	if b, err := ask(store.URL); err != nil || b.record != a.record || asked.Load() != 1 {
		t.Fatalf("within its time: asked %d times, %v", asked.Load(), err)
	}
	setClock(noon + licence.MaxAssertion - assertMargin + time.Second)
	if b, err := ask(store.URL); err != nil || b.record == a.record || asked.Load() != 2 {
		t.Fatalf("a minute before its end: asked %d times, %v", asked.Load(), err)
	}
	if _, err := ask("http://other.kario.test:8793"); err != nil || asked.Load() != 3 {
		t.Fatalf("another store: asked %d times, %v", asked.Load(), err)
	}
	n := 0
	c.storeCall(user, store.URL, device, "GET", "/v1/store/licences", nil, nil, nil, func(*storeWho, error) { n++ })
	rt.pump("the refused request", func() bool { return n == 1 })
	if _, err := ask(store.URL); err != nil || asked.Load() != 5 {
		t.Fatalf("after the store refused it: asked %d times, %v", asked.Load(), err)
	}
	kept := c.buy.assert
	if _, err := askFor(store.URL, "PH-0123456789ab"); err == nil || err.Error() != tr.T("The server answered with an error (%s)", "403") ||
		asked.Load() != 6 || c.buy.assert != kept {
		t.Fatalf("another phone's: asked %d times, %v", asked.Load(), err)
	}
	auth.Revoke(dev.ID)
	c.buy.assert = nil
	if _, err := ask(store.URL); err == nil || err.Error() != deviceAuthText() {
		t.Fatalf("a revoked password: %v", err)
	}
	c.accounts.file.Accounts = nil
	var bought error
	c.storeBuy(buyItem{app: "com.example.paid", name: "Paid", product: licence.Product{App: "com.example.paid", Kind: licence.KindApp, Price: 600}, quantity: 1},
		func(_ *licence.Order, err error) { bought = err })
	if bought == nil || bought.Error() != errNoKarioAccount().Error() {
		t.Fatalf("a purchase without an account: %v", bought)
	}
}

// testAssertion is the assertion holdAssertion has a Shell keep, which
// the tests' stores take for the account.
const testAssertion = "dGVzdCBhc3NlcnRpb24="

// holdAssertion has c keep the account server's assertion that user buys
// at base on device, as storeAssert does, for a test whose store does not
// check it beyond its being there.
func holdAssertion(t *testing.T, c *Core, user, base, device string) {
	t.Helper()
	audience, err := licence.Origin(base)
	if err != nil {
		t.Fatal(err)
	}
	c.buy.assert = &storeAssertion{user: user, audience: audience, device: device, record: testAssertion, name: user, until: c.now().Add(time.Hour)}
}

// pushRig is a Shell signed in to a Kario account, its phone-keystored
// attesting, confirming and sealing secrets and its phone-pushd handing
// out tokens as they do, with a paid app running, and a store that answers syncs as the store
// backend does: the account's licences, the ones it took back and its
// sequence number, signed with its licence key; routes answer other
// requests ("METHOD /path"). device is the keystore's device ID.
type pushRig struct {
	*locTest
	ks     *keystore.Store
	store  *pkg.Store
	key    *licence.Signer
	now    time.Time
	app    *App
	logs   *syncBuffer
	device string
	routes map[string]http.HandlerFunc

	mu      sync.Mutex
	lics    []string
	revoked []string
	seq     int64
	syncs   int
	token   string
}

const pushRigApp = "com.example.paid"

func newPushRig(t *testing.T) *pushRig {
	t.Helper()
	lt, _ := stCore(t)
	c := lt.c
	c.cfg.RunDir = t.TempDir()
	c.cfg.AppsDir = filepath.Join(c.cfg.StateDir, "share", "phone", "apps")
	c.broker.clients = map[string]*wire.Client{}
	logs := &syncBuffer{}
	c.log = log.New(logs, "", 0)
	store, err := pkg.DevStore(filepath.Join(t.TempDir(), "store"), filepath.Join(c.cfg.StateDir, "share", "phone", "trust"))
	if err != nil {
		t.Fatal(err)
	}
	now := c.now()
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))
	cert, err := licence.Certify(store.Key, store.Name, key.Public().(ed25519.PublicKey), now.Add(-time.Hour), now.Add(80*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	r := &pushRig{locTest: lt, store: store, key: &licence.Signer{Key: key, Cert: cert}, now: now, logs: logs}
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r.ks = ks
	go wire.Serve(filepath.Join(c.cfg.RunDir, svc.KeystoredSock), func(method string, params json.RawMessage) (any, error) {
		var p struct{ App, Key, Nonce, Alg, Prompt, Payload, PIN, Purpose, Data, Sealed string }
		_ = json.Unmarshal(params, &p)
		switch method {
		case svc.KeyAttest:
			return ks.Attest(p.App, p.Nonce, p.Alg)
		case svc.KeyConfirm:
			proof, _, err := ks.Confirm(p.App, p.Key, p.Alg, p.Prompt, p.Payload, p.PIN)
			return proof, err
		case keystore.MethodParentStatus:
			return ks.ParentStatus(), nil
		case keystore.MethodParentVerify:
			return ks.VerifyParentPIN(p.PIN)
		case keystore.MethodSecretSeal:
			plain, _ := base64.StdEncoding.DecodeString(p.Data)
			sealed, err := ks.SealSecret(p.Purpose, plain)
			return map[string]string{"sealed": sealed}, err
		case keystore.MethodSecretOpen:
			plain, err := ks.OpenSecret(p.Purpose, p.Sealed)
			return map[string]string{"data": base64.StdEncoding.EncodeToString(plain)}, err
		}
		return nil, errors.New("unknown method " + method)
	})
	go wire.Serve(filepath.Join(c.cfg.RunDir, svc.PushdSock), func(method string, params json.RawMessage) (any, error) {
		var p struct{ App string }
		_ = json.Unmarshal(params, &p)
		if method == svc.PushRegister {
			return map[string]string{"token": "token-of-" + p.App}, nil
		}
		return nil, nil
	})
	for _, sock := range []string{svc.KeystoredSock, svc.PushdSock} {
		lt.pump(sock, func() bool { return fileExists(filepath.Join(c.cfg.RunDir, sock)) })
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if route := r.routes[req.Method+" "+req.URL.Path]; route != nil {
			route(w, req)
			return
		}
		raw, _ := base64.StdEncoding.DecodeString(req.Header.Get(licence.HeaderDevice))
		var att ui.Attestation
		if req.URL.Path != "/v1/store/licences" || json.Unmarshal(raw, &att) != nil {
			http.NotFound(w, req)
			return
		}
		if req.Header.Get(licence.HeaderAssertion) != testAssertion {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.syncs++
		r.token = req.Header.Get(licence.HeaderPush)
		at := r.now.Unix()
		_ = json.NewEncoder(w).Encode(licence.SyncResponse{
			Sync:     r.signAt(licence.FormatSync, licence.Sync{Account: "a1", Device: att.DeviceID, Issued: at, Revoked: r.revoked, Seq: r.seq}, r.now),
			Grant:    r.signAt(licence.FormatDevice, licence.Device{Account: "a1", Device: att.DeviceID, DeviceKey: "k", Issued: at, Until: at + licence.GrantDays*86400}, r.now),
			Licences: r.lics, Receipts: []string{},
		})
	}))
	t.Cleanup(srv.Close)
	c.cfg.AppEnv = []string{ui.EnvStoreServer + "=" + srv.URL}
	c.accounts.file.Accounts = []*accountRecord{{ID: "k1", Kind: ui.AccountKario, User: "lei@kario.test"}}
	att, err := ks.Attest(licence.StoreIdentity, licence.DeviceNonce(now, "rig"), "")
	if err != nil {
		t.Fatal(err)
	}
	r.device = att.DeviceID
	holdAssertion(t, c, "lei@kario.test", srv.URL, att.DeviceID)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, installRecordFile), []byte(`{"store":"`+store.Name+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r.app = &App{M: &Manifest{ID: pushRigApp, Name: "Paid", Paid: true, installed: true, dir: dir}, running: true, ready: true, out: make(chan outbound, 64)}
	c.apps = append(c.apps, r.app)
	return r
}

func (r *pushRig) signAt(format string, body any, at time.Time) string {
	raw, err := r.key.Sign(format, body, at)
	if err != nil {
		r.t.Error(err)
	}
	return string(raw)
}

func (r *pushRig) licence(id string, at time.Time) string {
	return r.signAt(licence.FormatLicence, licence.Licence{ID: id, Account: "a1", App: pushRigApp, Kind: licence.KindApp, Transaction: "t" + id, Issued: at.Unix()}, at)
}

// push is the store's push with seq.
func (r *pushRig) push(id string, seq int64) push.Message {
	return push.Message{ID: id, App: licence.StoreIdentity, Data: r.signAt(licence.FormatPush, licence.Push{T: licence.PushSync, Seq: seq}, r.now)}
}

func (r *pushRig) syncCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.syncs
}

// idle runs what the loop has for a moment.
func (r *pushRig) idle() {
	for end := time.After(100 * time.Millisecond); ; {
		select {
		case f := <-r.c.ev:
			f()
		case <-end:
			return
		}
	}
}

// drain runs what the loop has queued, without waiting.
func (r *pushRig) drain() {
	for {
		select {
		case f := <-r.c.ev:
			f()
		default:
			return
		}
	}
}

// The store's licences are in the credential class (store/,
// 43-phone-partitions.md §11.3). A Shell started before the first unlock
// reads and writes nothing there while the store pushes or a sync is asked
// for, an open order's poll comes, the renewals and the purchase requests
// are looked at and a paid app's licence is: the sync and the poll wait,
// the app is told the data is locked. Once the class opens the file is
// read and kept with what came then: the sync's licences, the order paid
// meanwhile, and what the phone alone keeps (an order that lapsed, what
// minor mode spent). Before, the Shell took the locked file for an empty
// one, synced and wrote that over it before the unlock.
func TestTheLicencesWaitForTheFirstUnlock(t *testing.T) {
	const user, app = "lei@kario.test", "com.test.paid"
	for _, pushed := range []bool{true, false} {
		t.Run(map[bool]string{true: "a push", false: "a sync asked for"}[pushed], func(t *testing.T) {
			r := buildCredRig(t, statefile.Locked)
			path := filepath.Join(r.state, "store", "licences.json")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			store, err := pkg.DevStore(filepath.Join(t.TempDir(), "store"), filepath.Join(filepath.Dir(r.apps), "trust"))
			if err != nil {
				t.Fatal(err)
			}
			ks, err := keystore.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			r.keys.Store(ks)
			now := time.Now()
			att, err := ks.Attest(licence.StoreIdentity, licence.DeviceNonce(now, "rig"), "")
			if err != nil {
				t.Fatal(err)
			}
			dev := att.DeviceID
			key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))
			cert, err := licence.Certify(store.Key, store.Name, key.Public().(ed25519.PublicKey), now.Add(-time.Hour), now.Add(80*24*time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			signer := &licence.Signer{Key: key, Cert: cert}
			sign := func(format string, body any) string {
				raw, err := signer.Sign(format, body, now)
				if err != nil {
					t.Fatal(err)
				}
				return string(raw)
			}
			lic := func(id string) string {
				return sign(licence.FormatLicence, licence.Licence{ID: id, Account: "a1", App: app, Kind: licence.KindApp, Transaction: "t" + id, Issued: now.Unix()})
			}
			l1, l2 := lic("l1"), lic("l2")
			grant := sign(licence.FormatDevice, licence.Device{Account: "a1", Device: dev, DeviceKey: "k", Issued: now.Unix(), Until: now.Unix() + licence.GrantDays*86400})
			receipt := sign(licence.FormatReceipt, licence.Receipt{Transaction: "t-r1", Original: "t-r1", App: app, Product: "gold", Kind: licence.KindNonConsumable,
				Quantity: 1, User: "u1", Purchased: now.Unix(), Price: 1200, Currency: licence.Currency, Environment: licence.Sandbox})
			synced := licence.SyncResponse{Sync: sign(licence.FormatSync, licence.Sync{Account: "a1", Device: dev, Issued: now.Unix(), Seq: 2}),
				Grant: grant, Licences: []string{l1, l2}, Receipts: []string{receipt}}
			paid := licence.Order{ID: "o1", Status: licence.OrderPaid, App: app, Product: "gold", Price: 1200, Receipt: receipt, Grant: grant}
			var syncs, orders atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch {
				case req.Header.Get(licence.HeaderAssertion) != testAssertion:
					w.WriteHeader(http.StatusUnauthorized)
				case req.URL.Path == "/v1/store/licences":
					syncs.Add(1)
					_ = json.NewEncoder(w).Encode(synced)
				case req.URL.Path == "/v1/store/orders/o1":
					orders.Add(1)
					_ = json.NewEncoder(w).Encode(paid)
				default:
					http.NotFound(w, req)
				}
			}))
			t.Cleanup(srv.Close)
			r.watch.take(t)
			r.start()
			c := r.c
			c.cfg.AppEnv = []string{ui.EnvStoreServer + "=" + srv.URL}
			c.accounts.loaded = true
			c.accounts.file.Accounts = []*accountRecord{{ID: "k1", Kind: ui.AccountKario, User: user}}
			holdAssertion(t, c, user, srv.URL, dev)

			locked := tr.T("Your data is still locked")
			if pushed {
				c.pushMsg(push.Message{ID: "s1", App: licence.StoreIdentity, Data: sign(licence.FormatPush, licence.Push{T: licence.PushSync, Seq: 2})})
			} else {
				var asked error
				c.storeSync(func(err error) { asked = err })
				if asked == nil || asked.Error() != locked {
					t.Errorf("a sync before the first unlock: %v, want %q", asked, locked)
				}
			}
			c.checkOpen()
			c.renewTick()
			c.askTick()
			if err := c.licensedFor(app, "Paid", store.Name); err == nil || err.Error() != locked {
				t.Errorf("a paid app before the first unlock: %v, want %q", err, locked)
			}
			r.settle(300 * time.Millisecond)
			if n, m := syncs.Load(), orders.Load(); n != 0 || m != 0 {
				t.Errorf("before the first unlock the store was asked for %d syncs and %d orders", n, m)
			}
			if got := r.watch.take(t); len(got) != 0 {
				t.Errorf("before the first unlock the Shell opened or changed in the credential class:\n%s", strings.Join(got, "\n"))
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("before the first unlock %s: %v, want nothing written", path, err)
			}

			// What the class held all along, there to read once it opens.
			order := buyOrder{ID: "o1", Account: user, Device: dev, App: app, Product: "gold", Kind: licence.KindNonConsumable, Title: "Paid · Gold",
				Price: 1200, Expires: now.Add(15 * time.Minute).Unix(), Ordered: now.Unix()}
			lapsed := order
			lapsed.ID, lapsed.Status, lapsed.Ended = "o0", licence.OrderClosed, now.Add(-time.Hour).Unix()
			raw, _ := json.Marshal(buyState{Account: user, Device: dev, Grant: grant, Licences: []string{l1}, PushSeq: 1,
				Spent: map[string]int64{"2026-12-01": 600}, Open: []buyOrder{order}, Lapsed: []buyOrder{lapsed}})
			r.write(path, string(raw))
			r.encrypt(statefile.Open)
			c.unlockNow("PIN")
			r.lockStatus(keystore.LockStatus{PIN: true, Fingers: []keystore.Finger{}})
			r.pump("the sync and the order's poll after the first unlock", func() bool {
				st := c.buy.st
				return st != nil && st.PushSeq == 2 && len(st.Open) == 0 && c.buy.syncing == 0 && !c.buy.checking
			})
			var got buyState
			if _, err := statefile.ReadJSON(path, &got); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got.Licences, []string{l1, l2}) || !slices.Equal(got.Receipts, []string{receipt}) || got.PushSeq != 2 {
				t.Errorf("the sync's records: %d licences, %d receipts, push %d, want both licences, the receipt and push 2", len(got.Licences), len(got.Receipts), got.PushSeq)
			}
			if len(got.Open) != 0 || !slices.ContainsFunc(got.Updates, func(u buyUpdate) bool { return u.Order == "o1" && u.Transaction == "t-r1" }) {
				t.Errorf("the order paid meanwhile: open %+v, updates %+v", got.Open, got.Updates)
			}
			if len(got.Lapsed) != 1 || got.Lapsed[0].ID != "o0" || got.Spent["2026-12-01"] != 600 {
				t.Errorf("what the phone alone kept: lapsed %+v, spent %v", got.Lapsed, got.Spent)
			}
			if n, m := syncs.Load(), orders.Load(); n != 1 || m != 1 {
				t.Errorf("after the first unlock the store was asked for %d syncs and %d orders, want one each", n, m)
			}
		})
	}
}

// sync syncs as the store app's reload does.
func (r *pushRig) sync() {
	r.t.Helper()
	done := false
	r.c.storeSync(func(err error) {
		if err != nil {
			r.t.Errorf("sync: %v", err)
		}
		done = true
	})
	r.pump("the sync", func() bool { return done })
}

// A paid order's records are checked against the order: the store answers
// the app's order of gems, paid, with a valid receipt for another app's
// product, then with the app's own from before the order (an earlier
// purchase's answer, sent again). The app hears that the records do not
// verify, and the phone keeps nothing of either, the grant included.
func TestStoreBuyRefusesAnotherAppsReceipt(t *testing.T) {
	r := newPushRig(t)
	c := r.c
	var answer licence.Order
	r.routes = map[string]http.HandlerFunc{
		"GET /v1/store/products": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode([]licence.Product{{App: pushRigApp, ID: "gems", Kind: licence.KindConsumable, Title: "100 gems", Price: 600}})
		},
		"POST /v1/store/orders": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(answer)
		},
	}
	paid := func(app string, at time.Time) licence.Order {
		return licence.Order{ID: "o1", Status: licence.OrderPaid, App: pushRigApp, Product: "gems", Price: 600,
			Grant: r.signAt(licence.FormatDevice, licence.Device{Account: "a1", Device: r.device, DeviceKey: "k", Issued: at.Unix(), Until: at.Unix() + licence.GrantDays*86400}, at),
			Receipt: r.signAt(licence.FormatReceipt, licence.Receipt{Transaction: "t1", Original: "t1", App: app, Product: "gems", Kind: licence.KindConsumable,
				Quantity: 1, User: "u1", Purchased: at.Unix(), Price: 600, Currency: licence.Currency, Environment: licence.Sandbox}, at)}
	}
	want := tr.T("Paid, but the store's records do not verify: sync your purchases in the Store")
	for _, tc := range []struct {
		name string
		o    licence.Order
	}{
		{"another app's product", paid("com.example.other", r.now)},
		{"from before the order", paid(pushRigApp, r.now.Add(-30*time.Minute))},
	} {
		answer = tc.o
		var heard []error
		c.storeCap(r.app, ui.Msg{Cap: ui.CapStoreBuy, Args: json.RawMessage(`{"product":"gems"}`)}, func(_ any, err error) { heard = append(heard, err) })
		r.pump("the purchase page", func() bool { _, ok := overlayOf[*authOverlay](c); return ok || len(heard) > 0 })
		if o, ok := overlayOf[*authOverlay](c); ok {
			o.submit(keystore.DefaultPIN)
		}
		r.pump("the answer to the app", func() bool { return len(heard) > 0 })
		if len(heard) != 1 || heard[0] == nil || heard[0].Error() != want {
			t.Fatalf("%s: the app heard %v, want %q", tc.name, heard, want)
		}
		if st := c.buyState(); len(st.Receipts) != 0 || len(st.Licences) != 0 || st.Grant != "" || len(st.Updates) != 0 {
			t.Fatalf("%s: kept %+v", tc.name, st)
		}
	}
}

// store.purchases answers from what the phone kept when the account synced
// within the last minute: two calls in a row, or at once, are one sync; a
// minute on, the next is a sync again.
func TestStorePurchasesSyncsOncePerMinute(t *testing.T) {
	r := newPushRig(t)
	c := r.c
	purchases := func(n int) {
		t.Helper()
		answered := 0
		for range n {
			c.storeCap(r.app, ui.Msg{Cap: ui.CapStorePurchases}, func(v any, err error) {
				if _, ok := v.([]ui.StorePurchase); err != nil || !ok {
					t.Errorf("store.purchases: %v, %v", v, err)
				}
				answered++
			})
		}
		r.pump("store.purchases", func() bool { return answered == n })
	}
	purchases(1)
	purchases(1)
	if n := r.syncCount(); n != 1 {
		t.Fatalf("two calls in a row: %d syncs", n)
	}
	c.clockSkew += time.Minute
	purchases(2)
	if n := r.syncCount(); n != 2 {
		t.Fatalf("a minute on, two calls at once: %d syncs in all", n)
	}
}

// A refund at the store reaches the phone within one push, no reload: the
// push has the Shell sync at once, which takes the licence back and ends
// the app; the sync gave the store the phone's token on system.store.
func TestStorePushSyncsAtOnce(t *testing.T) {
	r := newPushRig(t)
	c := r.c
	r.lics, r.seq = []string{r.licence("l1", r.now)}, 1
	r.sync()
	if err := c.licensed(r.app.M); err != nil || c.buyState().PushSeq != 1 {
		t.Fatalf("after the first sync: %v, seq %d", err, c.buyState().PushSeq)
	}
	if r.token != "token-of-"+licence.StoreIdentity {
		t.Errorf("the push token the store got: %q", r.token)
	}
	r.mu.Lock()
	r.revoked, r.seq = []string{"l1"}, 2
	r.mu.Unlock()
	c.pushMsg(r.push("p1", 2))
	r.pump("the sync the push asked for", func() bool { return slices.Contains(c.buyState().Refunded, pushRigApp) })
	if n := r.syncCount(); n != 2 {
		t.Errorf("%d syncs", n)
	}
	if !strings.Contains(r.logs.String(), pushRigApp+": no longer licensed") {
		t.Errorf("the refunded app was not ended:\n%s", r.logs.String())
	}
	if err := c.licensed(r.app.M); err == nil || err.Error() != tr.T("The purchase of “%s” was refunded: buy it again in the Store", "Paid") {
		t.Errorf("after the push: %v", err)
	}
	if c.buyState().PushSeq != 2 || c.buy.pushDue != 0 {
		t.Errorf("seq %d, due %d", c.buyState().PushSeq, c.buy.pushDue)
	}
}

// A flood of pushes is one sync a minute; a push the last sync covered, or
// one not the store's, is none.
func TestStorePushDebounced(t *testing.T) {
	r := newPushRig(t)
	c := r.c
	r.lics, r.seq = []string{r.licence("l1", r.now)}, 1
	r.sync()
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, 32))
	cert, _ := licence.Certify(other, r.store.Name, other.Public().(ed25519.PublicKey), r.now.Add(-time.Hour), r.now.Add(time.Hour))
	forged, _ := (&licence.Signer{Key: other, Cert: cert}).Sign(licence.FormatPush, licence.Push{T: licence.PushSync, Seq: 50}, r.now)
	c.pushMsg(push.Message{ID: "forged", App: licence.StoreIdentity, Data: string(forged)})
	c.pushMsg(r.push("old", 1))
	r.idle()
	if n := r.syncCount(); n != 1 || c.buy.pushDue != 0 {
		t.Fatalf("a forged push and a covered one: %d syncs, due %d", n, c.buy.pushDue)
	}
	flood := func(from, to int64) {
		r.mu.Lock()
		r.seq = to
		r.mu.Unlock()
		for i := from; i <= to; i++ {
			c.pushMsg(r.push(fmt.Sprintf("f%d", i), i))
			r.drain()
		}
		r.idle()
	}
	flood(2, 100)
	if n := r.syncCount(); n != 2 || c.buy.pushDue != 0 || c.buyState().PushSeq != 100 {
		t.Fatalf("99 pushes: %d syncs, due %d, seq %d", n, c.buy.pushDue, c.buyState().PushSeq)
	}
	flood(101, 200)
	if n := r.syncCount(); n != 2 || c.buy.pushDue != 200 {
		t.Fatalf("100 more within the minute: %d syncs, due %d", n, c.buy.pushDue)
	}
	c.clockSkew += storePushEvery
	c.storePushSync()
	r.pump("the next minute's sync", func() bool { return c.buy.pushDue == 0 })
	if n := r.syncCount(); n != 3 || c.buyState().PushSeq != 200 {
		t.Errorf("a minute on: %d syncs, seq %d", n, c.buyState().PushSeq)
	}
}

// The licence keys a store retired come with its revocation list: a
// licence one signed from its retirement on no longer counts, and the
// app it is for ends; one signed before still counts. A later list that
// leaves the key out does not give it back.
func TestRetiredLicenceKey(t *testing.T) {
	r := newPushRig(t)
	c := r.c
	st := c.buyState()
	st.Device = "dev1"
	st.Grant = r.signAt(licence.FormatDevice, licence.Device{Account: "a1", Device: "dev1", DeviceKey: "k", Issued: r.now.Add(-50 * time.Minute).Unix(),
		Until: r.now.Add(licence.GrantDays * 24 * time.Hour).Unix()}, r.now.Add(-50*time.Minute))
	before, after := r.licence("l1", r.now.Add(-40*time.Minute)), r.licence("l2", r.now.Add(-20*time.Minute))
	st.Licences = []string{after}
	if err := c.licensed(r.app.M); err != nil {
		t.Fatalf("before the key was retired: %v", err)
	}
	keyID := keyset.ID(r.key.Key.Public().(ed25519.PublicKey))
	list := func(issued int64, keys ...pkg.RetiredKey) string {
		signed, err := r.store.SignRevocations(pkg.Revocations{Issued: issued, Revoked: []pkg.Revoked{}, Keys: keys})
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(signed)
		return string(raw)
	}
	retired := pkg.RetiredKey{Key: keyID, At: r.now.Add(-30 * time.Minute).Unix(), Reason: "leaked"}
	if _, err := c.applyRevocations(list(100, retired)); err != nil {
		t.Fatal(err)
	}
	if err := c.licensed(r.app.M); err == nil {
		t.Error("a licence the retired key signed after its retirement counts")
	}
	if !strings.Contains(r.logs.String(), pushRigApp+": no longer licensed") {
		t.Errorf("the app was not ended:\n%s", r.logs.String())
	}
	st.Licences = []string{before}
	if err := c.licensed(r.app.M); err != nil {
		t.Errorf("a licence signed before the retirement: %v", err)
	}
	if _, err := c.applyRevocations(list(200)); err != nil {
		t.Fatal(err)
	}
	st.Licences = []string{after}
	if err := c.licensed(r.app.M); err == nil {
		t.Error("a list without the key gave it back")
	}
	later := retired
	later.At = r.now.Unix()
	if _, err := c.applyRevocations(list(300, later)); err != nil {
		t.Fatal(err)
	}
	if got := c.retiredKeys()[keyID]; got != retired.At {
		t.Errorf("retired from %d, want the earlier %d", got, retired.At)
	}
}

// The payment page is the system's: its code drawn by the system, masked
// in screenshots, and until when the order stays open; Back leaves once.
func TestPayCodeOverlay(t *testing.T) {
	left := 0
	o := &payCodeOverlay{name: "Paid", total: 600, code: "kario-simpay:o1", until: "12:15", cancel: func() { left++ }}
	f := o.frame(&Core{})
	if lines := strings.Join(append(f.Lines, f.Footer...), "\n"); f.Kind != "scan" || f.Image == nil || !strings.Contains(lines, "¥6.00") || !strings.Contains(lines, "12:15") {
		t.Fatalf("frame: %+v", f)
	}
	o.key(&Core{}, Key{Name: KeyEsc})
	o.key(&Core{}, Key{Name: KeyEsc})
	if left != 1 || !o.leaving {
		t.Errorf("left %d times", left)
	}
}

// Back on the payment page leaves the order open: the store is asked once
// more whether it was paid, never told to close the order, and the
// purchase answers pending.
func TestPaymentPageLeft(t *testing.T) {
	p := newBuyPhone(t)
	p.c.ev = make(chan func(), 64)
	o := licence.Order{ID: "o1", Status: licence.OrderPending, App: "com.example.gems", Product: "gold", Price: 1200,
		PayCode: "kario-simpay:o1", Expires: time.Now().Add(15 * time.Minute).Unix()}
	var closed atomic.Bool
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			closed.Store(true)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get(licence.HeaderAssertion) != testAssertion {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		asked.Add(1)
		_ = json.NewEncoder(w).Encode(o)
	}))
	defer srv.Close()
	holdAssertion(t, p.c, "alice@kario.test", srv.URL, "dev1")
	it := buyItem{app: o.App, name: "Gems", product: licence.Product{App: o.App, ID: "gold", Kind: licence.KindNonConsumable, Title: "Gold", Price: 1200}, quantity: 1}
	var got *licence.Order
	var err error
	answered := false
	sent := o
	p.c.awaitPayment(it, "alice@kario.test", srv.URL, "dev1", &sent, func(o *licence.Order, e error) { got, err, answered = o, e, true })
	page, ok := p.c.overlays[len(p.c.overlays)-1].(*payCodeOverlay)
	if !ok {
		t.Fatalf("overlays: %v", p.c.overlays)
	}
	page.key(p.c, Key{Name: KeyEsc})
	deadline := time.After(raceScale * 20 * time.Second)
	for !answered {
		select {
		case f := <-p.c.ev:
			f()
		case <-deadline:
			t.Fatal("the purchase was not answered")
		}
	}
	if err != nil || got == nil || got.ID != "o1" || got.Status != licence.OrderPending || closed.Load() || len(p.c.overlays) != 0 {
		t.Fatalf("left: %+v, %v (closed %v, %d overlays)", got, err, closed.Load(), len(p.c.overlays))
	}
	if asked.Load() == 0 {
		t.Error("the store was not asked about the payment as the account")
	}
}

// An order the store let go, its subscription renewed first: the payment
// page says so in place of its code, that nothing was charged or that the
// payment went back, whether its poll or Back's question learns it, and
// the purchase is refused with those words once Back leaves the page.
// With no reason the page goes at once, refused with "The payment was not
// made" as before. Until 2026-12-22 every such order said that alone.
func TestPaymentPageSaysWhyLetGo(t *testing.T) {
	for _, tc := range []struct {
		name, why string
		back      bool
		says      string
	}{
		{"refunded, polled", licence.OrderWhyRenewedRefunded, false,
			tr.T("The subscription had already renewed, so this payment was refunded the way it was paid")},
		{"closed, on Back", licence.OrderWhyRenewed, true, tr.T("The subscription had already renewed, so this order was closed: nothing was charged")},
		{"no reason, polled", "", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newBuyPhone(t)
			p.c.ev = make(chan func(), 64)
			sent := licence.Order{ID: "o1", Status: licence.OrderPending, App: "com.example.gems", Product: "pro", Price: 1500,
				PayCode: "kario-simpay:o1", Expires: time.Now().Add(15 * time.Minute).Unix()}
			closed := sent
			closed.Status, closed.PayCode, closed.Why = licence.OrderClosed, "", tc.why
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(closed)
			}))
			defer srv.Close()
			holdAssertion(t, p.c, "alice@kario.test", srv.URL, "dev1")
			it := buyItem{app: sent.App, name: "Gems", product: licence.Product{App: sent.App, ID: "pro", Kind: licence.KindSubscription, Title: "Pro",
				Price: 1500, Period: 30}, quantity: 1}
			var err error
			answers := 0
			p.c.awaitPayment(it, "alice@kario.test", srv.URL, "dev1", &sent, func(o *licence.Order, e error) { err = e; answers++ })
			page, ok := p.c.overlays[len(p.c.overlays)-1].(*payCodeOverlay)
			if !ok {
				t.Fatalf("overlays: %v", p.c.overlays)
			}
			if tc.back {
				page.key(p.c, Key{Name: KeyEsc})
			}
			if tc.says == "" {
				pumpStore(t, p.c, func() bool { return answers > 0 })
				if answers != 1 || err == nil || err.Error() != tr.T("The payment was not made") || len(p.c.overlays) != 0 {
					t.Fatalf("no reason: %d answers, %v, %d overlays", answers, err, len(p.c.overlays))
				}
				return
			}
			pumpStore(t, p.c, func() bool { return answers > 0 || page.says() == tc.says })
			if answers != 0 || len(p.c.overlays) != 1 {
				t.Fatalf("the page went at once, refused with %v (%d overlays): it does not say why", err, len(p.c.overlays))
			}
			f := page.frame(p.c)
			if f.Image != nil || len(f.Lines) != 1 || !slices.Equal(f.Footer, []string{tc.says, tr.T("Back leave")}) {
				t.Errorf("the page once let go: lines %q, footer %q, a code %v", f.Lines, f.Footer, f.Image != nil)
			}
			page.key(p.c, Key{Name: KeyEsc})
			page.key(p.c, Key{Name: KeyEsc})
			if answers != 1 || err == nil || err.Error() != tc.says || len(p.c.overlays) != 0 {
				t.Fatalf("Back: %d answers, %v, %d overlays", answers, err, len(p.c.overlays))
			}
		})
	}
}

// On the narrowest screen the payment page of an order the store let go
// says why whole, in each language, above Esc.
func TestPaymentPageWhyFits(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	c := textCore(t)
	c.cfg.W, c.cfg.H = 36, 20
	for _, lang := range []string{i18n.English, i18n.SimplifiedChinese, i18n.TraditionalChinese, i18n.Spanish} {
		i18n.SetLang(lang)
		for _, why := range []string{licence.OrderWhyRenewed, licence.OrderWhyRenewedRefunded} {
			says := letGoText(&licence.Order{Status: licence.OrderClosed, Why: why})
			o := &payCodeOverlay{name: "Gems · Pro", total: 1500, code: "kario-simpay:o1", until: "12:15", ended: says}
			can := cv.New(36, 20, cv.Style{})
			o.render(c, can)
			screen := can.Plain()
			rows := strings.Split(screen, "\n")
			for _, l := range cv.Wrap(says, 36-6) {
				i := slices.IndexFunc(rows, func(r string) bool { return strings.Contains(r, l) })
				if i < 0 || i >= 20-2 {
					t.Errorf("%s: %q cut, covered or below Esc (row %d):\n%s", lang, l, i, screen)
				}
			}
			if !strings.Contains(rows[20-2], tr.T("Esc leave")) {
				t.Errorf("%s: no Esc:\n%s", lang, screen)
			}
		}
	}
}

const openApp = "com.example.gems"

// openRig is a phone signed in to alice@kario.test whose store's orders
// the test sets, with an app that buys (not running).
type openRig struct {
	*buyPhone
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	orders map[string]licence.Order
	app    *App
}

func newOpenRig(t *testing.T) *openRig {
	t.Helper()
	r := &openRig{buyPhone: newBuyPhone(t), t: t, orders: map[string]licence.Order{}}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get(licence.HeaderAssertion) != testAssertion {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"sign in to a Kario account"}`))
			return
		}
		r.mu.Lock()
		o, ok := r.orders[strings.TrimPrefix(req.URL.Path, "/v1/store/orders/")]
		r.mu.Unlock()
		if !ok || req.Method != http.MethodGet {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"no such order"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(o)
	}))
	t.Cleanup(r.srv.Close)
	r.c = r.phone(r.c.cfg)
	r.c.cfg.AppEnv = []string{ui.EnvStoreServer + "=" + r.srv.URL}
	r.app = r.c.apps[0]
	return r
}

// phone is a Shell on cfg's state with the account signed in and the app
// installed: the one before a restart, or the one after.
func (r *openRig) phone(cfg Config) *Core {
	c := &Core{cfg: cfg, log: r.c.log, ev: make(chan func(), 64)}
	c.accounts.loaded = true
	c.accounts.file.Accounts = []*accountRecord{{ID: "a1", Kind: ui.AccountKario, User: "alice@kario.test"}}
	c.apps = []*App{{M: &Manifest{ID: openApp, Name: "Gems", Permissions: []string{ui.PermPurchase}}}}
	holdAssertion(r.t, c, "alice@kario.test", r.srv.URL, "dev1")
	return c
}

func (r *openRig) set(o licence.Order) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.orders[o.ID] = o
}

func (r *openRig) pending(id string) licence.Order {
	return licence.Order{ID: id, Status: licence.OrderPending, App: openApp, Product: "gold", Price: 1200, PayCode: "kario-simpay:" + id, Expires: r.now.Add(15 * time.Minute).Unix()}
}

func (r *openRig) paid(t *testing.T, id, txn string) licence.Order {
	o := r.pending(id)
	o.Status, o.PayCode = licence.OrderPaid, ""
	o.Receipt = r.sign(t, licence.FormatReceipt, licence.Receipt{Transaction: txn, Original: txn, App: openApp, Product: "gold", Kind: licence.KindNonConsumable,
		Quantity: 1, User: "u1", Purchased: r.now.Unix(), Price: 1200, Currency: licence.Currency, Environment: licence.Sandbox})
	o.Grant = r.grant(t, "a1", "dev1")
	return o
}

// leave keeps order id open as Back on its payment page does.
func (r *openRig) leave(id string) {
	it := buyItem{app: openApp, name: "Gems", product: licence.Product{App: openApp, ID: "gold", Kind: licence.KindNonConsumable, Title: "Gold", Price: 1200}, quantity: 1}
	o := r.pending(id)
	r.c.leaveOrder(it, "alice@kario.test", "dev1", &o)
}

// pumpStore runs c's posted work until done says so.
func pumpStore(t *testing.T, c *Core, done func() bool) {
	t.Helper()
	deadline := time.After(raceScale * 20 * time.Second)
	for !done() {
		select {
		case f := <-c.ev:
			f()
		case <-deadline:
			t.Fatal("the store's answer did not come")
		}
	}
}

func checked(t *testing.T, c *Core) {
	t.Helper()
	c.checkOpen()
	pumpStore(t, c, func() bool { return !c.buy.checking })
}

// startBuyer starts a: it runs, and what the Shell sends it is kept.
func startBuyer(c *Core, a *App) {
	a.running, a.ready, a.out = true, true, make(chan outbound, 64)
	c.storeStarted(a)
}

// updates are the store.update events a got since the last look.
func updates(t *testing.T, a *App) []ui.StorePurchase {
	t.Helper()
	var out []ui.StorePurchase
	for {
		select {
		case m := <-a.out:
			if m.m.Event != ui.EventStoreUpdate {
				continue
			}
			var p ui.StorePurchase
			if err := json.Unmarshal([]byte(m.m.Value), &p); err != nil {
				t.Fatal(err)
			}
			out = append(out, p)
		default:
			return out
		}
	}
}

// An order left open and paid later reaches its app as store.update: at
// its next start when it does not run, after a restart of the Shell too,
// once a run until the app finishes it, and at once when it runs; an
// order that expired gives none and lapses, which the store app shows
// beside the orders still open.
func TestStoreOrderLeftOpen(t *testing.T) {
	r := newOpenRig(t)
	r.leave("o1")
	r.set(r.pending("o1"))
	checked(t, r.c)
	if st := r.c.storeStateView(nil); len(st.Open) != 1 || st.Open[0].Order != "o1" || st.Open[0].Title != "Gems · Gold" || st.Open[0].Status != licence.OrderPending {
		t.Fatalf("open: %+v", st.Open)
	}
	r.set(r.paid(t, "o1", "t1"))
	checked(t, r.c)
	st := r.c.buyState()
	if len(st.Open) != 0 || len(st.Updates) != 1 || len(st.Receipts) != 1 {
		t.Fatalf("paid later: %d open, %d updates, %d receipts", len(st.Open), len(st.Updates), len(st.Receipts))
	}
	startBuyer(r.c, r.app)
	if got := updates(t, r.app); len(got) != 1 || got[0].Transaction != "t1" || got[0].Receipt != st.Receipts[0] || got[0].Status != "" {
		t.Fatalf("at the start: %+v", got)
	}
	checked(t, r.c)
	if got := updates(t, r.app); len(got) != 0 {
		t.Fatalf("again in the same run: %+v", got)
	}

	again := r.phone(r.c.cfg)
	startBuyer(again, again.apps[0])
	if got := updates(t, again.apps[0]); len(got) != 1 || got[0].Transaction != "t1" {
		t.Fatalf("after a restart of the Shell: %+v", got)
	}
	var err error
	again.storeFinish(again.apps[0], "t1", func(_ any, e error) { err = e })
	if err != nil {
		t.Fatalf("finished: %v", err)
	}
	third := r.phone(r.c.cfg)
	startBuyer(third, third.apps[0])
	if got := updates(t, third.apps[0]); len(got) != 0 {
		t.Fatalf("finished, then sent again: %+v", got)
	}

	r.c = third
	r.leave("o2")
	r.set(r.paid(t, "o2", "t2"))
	checked(t, third)
	if got := updates(t, third.apps[0]); len(got) != 1 || got[0].Transaction != "t2" {
		t.Fatalf("while it runs: %+v", got)
	}

	r.leave("o3")
	late := r.pending("o3")
	late.Status, late.PayCode = licence.OrderExpired, ""
	r.set(late)
	checked(t, third)
	view := third.storeStateView(nil)
	if got := updates(t, third.apps[0]); len(got) != 0 || len(view.Open) != 0 || len(view.Lapsed) != 1 || view.Lapsed[0].Status != licence.OrderExpired {
		t.Fatalf("expired: updates %+v, open %+v, lapsed %+v", got, view.Open, view.Lapsed)
	}
	r.leave("o4")
	checked(t, third)
	if view := third.storeStateView(nil); len(view.Lapsed) != 2 || view.Lapsed[1].Status != licence.OrderClosed {
		t.Fatalf("an order the store does not know: lapsed %+v", view.Lapsed)
	}
}

// Orders left open that the store let go, their subscription renewed
// first, lapse with why (nothing charged, or the payment given back),
// which the store app's view carries, after a restart of the Shell too.
func TestStoreOpenOrderLetGo(t *testing.T) {
	r := newOpenRig(t)
	for id, why := range map[string]string{"o1": licence.OrderWhyRenewed, "o2": licence.OrderWhyRenewedRefunded} {
		r.leave(id)
		o := r.pending(id)
		o.Status, o.PayCode, o.Why = licence.OrderClosed, "", why
		r.set(o)
	}
	checked(t, r.c)
	for _, c := range []*Core{r.c, r.phone(r.c.cfg)} {
		view := c.storeStateView(nil)
		whys := map[string]string{}
		for _, l := range view.Lapsed {
			whys[l.Order] = l.Status + " " + l.Why
		}
		if len(view.Open) != 0 || len(whys) != 2 || whys["o1"] != licence.OrderClosed+" "+licence.OrderWhyRenewed ||
			whys["o2"] != licence.OrderClosed+" "+licence.OrderWhyRenewedRefunded || len(c.buyState().Receipts) != 0 {
			t.Fatalf("open %+v, lapsed %+v", view.Open, view.Lapsed)
		}
	}
}

// An order left open whose paid answer brings the receipt of another app's
// product is refused as one paid at once is: the phone keeps nothing of it
// and the app that ordered hears nothing.
func TestStoreOpenOrderOfAnotherApp(t *testing.T) {
	r := newOpenRig(t)
	r.leave("o1")
	o := r.paid(t, "o1", "t1")
	o.Receipt = r.sign(t, licence.FormatReceipt, licence.Receipt{Transaction: "t9", Original: "t9", App: "com.example.other", Product: "gold", Kind: licence.KindNonConsumable,
		Quantity: 1, User: "u1", Purchased: r.now.Unix(), Price: 1200, Currency: licence.Currency, Environment: licence.Sandbox})
	r.set(o)
	startBuyer(r.c, r.app)
	checked(t, r.c)
	if st := r.c.buyState(); len(st.Open) != 0 || len(st.Receipts) != 0 || len(st.Updates) != 0 || st.Grant != "" {
		t.Fatalf("kept: %d open, %d receipts, %d updates, grant %q", len(st.Open), len(st.Receipts), len(st.Updates), st.Grant)
	}
	if got := updates(t, r.app); len(got) != 0 {
		t.Fatalf("the app heard: %+v", got)
	}
}

// A sync drops the update of a purchase the store no longer lists (here
// refunded): the app does not hear of it again.
func TestStoreUpdateDroppedAtSync(t *testing.T) {
	r := newOpenRig(t)
	r.leave("o1")
	r.set(r.paid(t, "o1", "t1"))
	checked(t, r.c)
	later := r.now.Add(time.Minute)
	res := &licence.SyncResponse{Sync: r.sign(t, licence.FormatSync, licence.Sync{Account: "a1", Device: "dev1", Issued: later.Unix()}), Grant: r.grant(t, "a1", "dev1")}
	if err := r.c.applySync("alice@kario.test", "dev1", "", res, nil); err != nil {
		t.Fatal(err)
	}
	if n := len(r.c.buyState().Updates); n != 0 {
		t.Fatalf("%d updates after the sync", n)
	}
}
