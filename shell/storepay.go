package shell

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/account"
	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/netclock"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// Paid apps and in-app purchases (docs/07 §8). The Shell buys for the
// Kario account signed in, which the store knows by the account server's
// assertion for this phone (kario-account-assert/1, asked with the
// phone's password, kept until shortly before it ends) and the phone by
// the keystore's statement. What is bought and its price, the developer,
// the account and the rule on returns show on the system's purchase page
// (auth.confirm's trusted confirmation), where the payment PIN has
// phone-keystored sign the order with the system's purchase key; the store
// opens the payment, whose code the system's payment page shows for the
// paying phone to scan, and once it is paid hands back the licence and the
// receipt, signed with its licence key. The account's licences, the
// store's grant for this phone and the receipts in force are kept in
// StateDir/store/licences.json and checked against the stores' roots each
// time they count: an installed paid app installs and starts with its
// licence (not taken back, the grant in force by the latest time the store
// signed), or when the latest catalogue of its store lists it free. A sync
// (the store app's, daily) renews them. In minor mode a purchase waits
// for a parent's approval (storeask.go) unless it stays within the
// parent's monthly limit, and an order is at most ¥50, a day's orders
// ¥100. Mini-programs pay through their host, not here.
//
// Back on the payment page leaves the order open at the store until it
// expires (StoreKit's pending purchase): store.buy answers pending, and
// the Shell keeps the order and asks the store about it every openPoll
// while it may still be paid, after each sync and when its app starts. A
// paid one's purchase reaches the app as store.update, at once when it
// runs, else at its next start, at every start until the app finishes it;
// one that expired or was closed lapses, and the store app says so (and
// why, for one the store let go).
//
// A purchase on another phone of the account or a refund reaches the phone
// at once: the store pushes a licence.Push on the system channel
// licence.StoreIdentity (no app is called that), whose token each sync
// hands it. The push says only "sync" and the account's sequence number;
// the Shell checks its signature, skips one its last sync covered, and
// syncs at once, then at most once every storePushEvery, so a flood of
// pushes is a sync a minute. A sync that fails, or whose answer does not
// cover the push, is tried storePushTries times, a minute apart; then the
// store app's and the daily sync are left. The licence keys a store
// retired come with its revocation list (install.go): what they signed
// from then counts no more.

type buyShell struct {
	st *buyState
	// paying: a purchase is between its page and its end; checking: the
	// store is being asked about the open orders; polling: a check is
	// due in openPoll. paysAsk is the request to a parent it pays.
	paying, checking, polling bool
	paysAsk                   string
	// syncing counts the syncs under way. pushDue is the highest sequence
	// number a push brought that no sync covered yet, pushAt when the last
	// sync a push asked for began, pushTries the syncs tried for pushDue,
	// pushTimer the wait for the next. assert is the account server's
	// assertion kept (storeAssert). askedAt is when the last sync for
	// store.purchases ended, for the account askedFor; asking the calls
	// waiting for the one under way. remindAt is when renewTick last
	// looked for renewals to remind of.
	syncing   int
	pushDue   int64
	pushAt    time.Time
	pushTries int
	pushTimer *time.Timer
	assert    *storeAssertion
	askedAt   time.Time
	askedFor  string
	asking    []func(error)
	remindAt  time.Time
	// Before the first unlock (buyState): syncWaits, a sync was asked
	// for; ended, the requests to a parent that ended, whose lapse is
	// kept once the class opens (storeOpened).
	syncWaits bool
	ended     []endedAsk
}

const (
	storePushEvery = time.Minute
	storePushTries = 3
)

// storeFresh is how long after the account's sync store.purchases answers
// from what the phone kept, instead of syncing again.
const storeFresh = time.Minute

// storeAssertion is the account server's assertion that the account user
// buys at the store audience on the phone device: record as the store
// takes it, name the account's as the server gives it, until when the
// phone sends it (assertMargin before its end by the phone's clock).
type storeAssertion struct {
	user, audience, device string
	record, name           string
	until                  time.Time
}

// assertMargin: an assertion is not sent this close to its end, so that a
// request with it reaches the store in time.
const assertMargin = time.Minute

// buyState: Device is this phone's keystore ID the grant names, Floor the
// latest time the store signed, Refunded the apps whose licence it took
// back, Removed when the store said this phone was taken off the account's
// phones (the grant then gone), PushSeq the account's sequence number the
// last sync covered; Offers the paid apps' prices of the last
// catalogue of Store the system checked, Spent a minor's purchases of each
// day of the month; Open the orders left unpaid on the payment page,
// Updates the purchases paid since that their apps have not finished (and
// the ends of requests to a parent), Lapsed the open orders that expired
// or were closed and the requests that ended unpaid; Subs where the account's
// subscriptions stand, as the last sync's signed answer said; Reminded the
// periods (transaction: when it ends) whose renewal the user was reminded
// of (remindRenewals); Prices the rises the sync brought; Told those of
// Prices whose apps were told, Shown those this phone notified that the
// store has not heard were (storeprice.go).
type buyState struct {
	Account  string                 `json:"account,omitempty"`
	Device   string                 `json:"device,omitempty"`
	Grant    string                 `json:"grant,omitempty"`
	Licences []string               `json:"licences,omitempty"`
	Receipts []string               `json:"receipts,omitempty"`
	Revoked  []string               `json:"revoked,omitempty"`
	Refunded []string               `json:"refunded,omitempty"`
	Removed  int64                  `json:"removed,omitempty"`
	Floor    int64                  `json:"floor,omitempty"`
	Synced   int64                  `json:"synced,omitempty"`
	PushSeq  int64                  `json:"push_seq,omitempty"`
	Problem  string                 `json:"problem,omitempty"`
	Store    string                 `json:"store,omitempty"`
	Offers   map[string]buyOffer    `json:"offers,omitempty"`
	Spent    map[string]int64       `json:"spent,omitempty"`
	Open     []buyOrder             `json:"open,omitempty"`
	Updates  []buyUpdate            `json:"updates,omitempty"`
	Lapsed   []buyOrder             `json:"lapsed,omitempty"`
	Subs     []licence.Subscription `json:"subscriptions,omitempty"`
	Reminded map[string]int64       `json:"reminded,omitempty"`
	Prices   []licence.PriceNotice  `json:"prices,omitempty"`
	Told     []string               `json:"told,omitempty"`
	Shown    []string               `json:"shown,omitempty"`
}

// buyOrder is an order left open on the payment page: Device the phone
// that ordered (a paid one's grant names it), Title what it buys as the
// purchase page said, Ordered the phone's time on the order it signed, Ask
// the request to a parent it pays; a lapsed one's Status says how it ended
// on Ended, Why why the store let it go (licence.Order.Why), Reason
// ui.StoreReasonParent for a request that ended unpaid, By the parent who
// declined it from their phone.
type buyOrder struct {
	ID      string `json:"id"`
	Account string `json:"account"`
	Device  string `json:"device"`
	App     string `json:"app"`
	Product string `json:"product,omitempty"`
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Price   int64  `json:"price"`
	Expires int64  `json:"expires"`
	Ordered int64  `json:"ordered,omitempty"`
	Ask     string `json:"ask,omitempty"`
	Status  string `json:"status,omitempty"`
	Ended   int64  `json:"ended,omitempty"`
	Why     string `json:"why,omitempty"`
	Reason  string `json:"reason,omitempty"`
	By      string `json:"by,omitempty"`
}

func (o buyOrder) view() ui.StoreOrder {
	return ui.StoreOrder{Order: o.ID, App: o.App, Product: o.Product, Title: o.Title, Price: o.Price, Expires: o.Expires,
		Status: cmp.Or(o.Status, licence.OrderPending), Ended: o.Ended, Why: o.Why, Reason: cmp.Or(o.Reason, ui.StoreReasonPayment)}
}

// buyUpdate is a purchase of App paid after its store.buy ended, or a
// subscription's renewal, which the app has not finished; or the end of
// its subscription (Status ui.StoreExpired, no receipt: Original, Product,
// its latest Transaction and when it Ended), or its price going up
// (ui.StorePrice, the same with the Rise); or the end of a purchase
// store.buy answered pending that will not be paid (no transaction:
// Status, Reason, Product, Kind, Quantity, Ref). Order is the one
// store.buy answered.
type buyUpdate struct {
	Account     string        `json:"account"`
	App         string        `json:"app"`
	Transaction string        `json:"transaction"`
	Receipt     string        `json:"receipt"`
	Status      string        `json:"status,omitempty"`
	Original    string        `json:"original,omitempty"`
	Product     string        `json:"product,omitempty"`
	Ended       int64         `json:"ended,omitempty"`
	Rise        *ui.StoreRise `json:"rise,omitempty"`
	Order       string        `json:"order,omitempty"`
	Kind        string        `json:"kind,omitempty"`
	Quantity    int           `json:"quantity,omitempty"`
	Ref         string        `json:"ref,omitempty"`
	Reason      string        `json:"reason,omitempty"`
}

// is: the update is the app's purchase txn, or, without a transaction,
// the one store.buy answered as order txn.
func (u buyUpdate) is(txn string) bool {
	return txn != "" && (u.Transaction == txn || u.Transaction == "" && u.Order == txn)
}

type buyOffer struct {
	Name      string `json:"name"`
	Developer string `json:"developer"`
	Paid      bool   `json:"paid,omitempty"`
	Price     int64  `json:"price,omitempty"`
}

// payPoll is how often the payment page asks the store about the order;
// openPoll how often the Shell asks about the orders left open, until
// openGrace after they expire; at most maxOpen are kept open, and lapsed
// ones are shown for lapsedShown.
const (
	payPoll     = 2 * time.Second
	openPoll    = 30 * time.Second
	openGrace   = 5 * time.Minute
	maxOpen     = 20
	lapsedShown = 7 * 24 * time.Hour
)

var chinaZone = time.FixedZone("CST", 8*3600)

func (c *Core) buyPath() string { return filepath.Join(c.cfg.StateDir, "store", "licences.json") }

// buyState is what buyPath keeps, read at its first use. store/ is in the
// credential class (43-phone-partitions.md §11.3): before the first
// unlock nothing there reads, and a state kept from then would be written
// over the file at the first save after it. Until the class opens it is
// an empty state, neither read nor kept, and what would change it waits
// or is refused (c.cred.locked); storeOpened reads it then.
func (c *Core) buyState() *buyState {
	if c.buy.st != nil {
		return c.buy.st
	}
	st := &buyState{}
	if c.cred.locked {
		return st
	}
	readState(c.log.Printf, c.buyPath(), st)
	c.buy.st = st
	return st
}

// saveBuy writes the state buyState read, nothing before it did.
func (c *Core) saveBuy() {
	if c.buy.st == nil {
		return
	}
	raw, _ := json.Marshal(c.buy.st)
	_ = os.MkdirAll(filepath.Dir(c.buyPath()), 0o700)
	if err := statefile.WriteKeep(c.buyPath(), raw, 0o600); err != nil {
		c.log.Printf("store: licences not saved: %v", err)
	}
}

// storeOpened reads the store's state as the credential class opens
// (openCredential) and does what waited for it: the requests to a parent
// that ended lapse, a sync asked for runs, and the open orders are asked
// about (at the sync's end).
func (c *Core) storeOpened() {
	st := c.buyState()
	c.log.Printf("store: %d licences and %d open orders read at the first unlock", len(st.Licences), len(st.Open))
	for _, e := range c.buy.ended {
		c.askLapsed(e.ask, e.status, e.by, e.at)
	}
	c.buy.ended = nil
	if !c.buy.syncWaits {
		c.checkOpen()
		c.storePushSync()
		return
	}
	c.buy.syncWaits = false
	c.storeSync(func(err error) {
		if err != nil {
			c.log.Printf("store: the sync that waited for the first unlock: %v", err)
		}
	})
}

func (c *Core) storeURL() string { return strings.TrimSuffix(c.appEnvValue(ui.EnvStoreServer), "/") }

func (c *Core) licenceVerifier() licence.Verifier {
	return licence.Verifier{Roots: c.storeRoots(), Retired: c.retiredKeys()}
}

// storeNow is the time purchases count by: the phone's clock, not let run
// behind the latest time the store signed.
func (c *Core) storeNow() int64 { return max(c.now().Unix(), c.buyState().Floor) }

func errNoKarioAccount() error {
	return errors.New(tr.T("Sign in to a Kario account first (Settings › Accounts)"))
}

// maskAccount shows an account name as the purchase page does.
func maskAccount(s string) string {
	name, domain, ok := strings.Cut(s, "@")
	if r := []rune(name); len(r) > 2 {
		name = string(r[:2]) + "***"
	}
	if ok {
		return name + "@" + domain
	}
	return name
}

// licensed: the installed app m may start (verifyInstalled).
func (c *Core) licensed(m *Manifest) error {
	if !m.installed || !m.Paid {
		return nil
	}
	return c.licensedFor(m.ID, m.Name, readInstallRecord(m.dir).Store)
}

// licensedFor: the paid app id from store may install or start: its
// store's latest catalogue lists it free, or the phone holds a licence for
// it (heldLicence).
func (c *Core) licensedFor(id, name, store string) error {
	st := c.buyState()
	if o, ok := st.Offers[id]; ok && !o.Paid && st.Store == store {
		return nil
	}
	_, err := c.heldLicence(id, name, store)
	return err
}

// heldLicence is the phone's licence for the paid app id from store, not
// taken back, under the grant of the licence's account for this phone in
// force; or why there is none, none read before the first unlock.
func (c *Core) heldLicence(id, name, store string) (string, error) {
	if c.cred.locked {
		return "", errCredentialLocked()
	}
	st := c.buyState()
	v := c.licenceVerifier()
	var lic *licence.Licence
	var held string
	for _, raw := range st.Licences {
		if l, err := v.Licence([]byte(raw)); err == nil && l.App == id && l.Kind == licence.KindApp && l.Store == store && !slices.Contains(st.Revoked, l.ID) {
			lic, held = l, raw
			break
		}
	}
	switch {
	case lic == nil && slices.Contains(st.Refunded, id):
		return "", errors.New(tr.T("The purchase of “%s” was refunded: buy it again in the Store", name))
	case lic == nil:
		return "", errors.New(tr.T("“%s” is a paid app: buy it or restore your purchases in the Store", name))
	}
	g, err := v.Device([]byte(st.Grant))
	switch {
	case st.Grant == "" && st.Removed != 0:
		return "", errors.New(tr.T("This phone was taken off the Kario account's phones, so “%s” does not open: put it back in Settings › Accounts › Kario account › Phones", name))
	case err != nil || g.Account != lic.Account || g.Device != st.Device || g.Store != store:
		return "", errors.New(tr.T("“%s” was bought with another Kario account or phone: sync your purchases in the Store", name))
	case c.storeNow() > g.Until:
		return "", errors.New(tr.T("Connect to the network and open the Store once to check your purchases"))
	}
	return held, nil
}

func errPhoneRemoved() error {
	return errors.New(tr.T("This phone was taken off the Kario account's phones: put it back in Settings › Accounts › Kario account › Phones"))
}

// endUnlicensed ends the running paid apps that lost their licence; none
// before the first unlock, when the licences are not read.
func (c *Core) endUnlicensed() {
	if c.cred.locked {
		return
	}
	for _, a := range c.apps {
		if !a.running || !a.M.Paid {
			continue
		}
		if err := c.licensed(a.M); err != nil {
			c.log.Printf("%s: no longer licensed (%v); ending it", a.M.ID, err)
			c.kill(a)
		}
	}
}

// noteOffers keeps the paid apps' prices of a checked catalogue (what a
// purchase of an app costs) and which apps it lists free.
func (c *Core) noteOffers(store string, apps json.RawMessage) {
	var entries []struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Developer string `json:"developer"`
		Paid      bool   `json:"paid"`
		Price     int64  `json:"price"`
	}
	if err := json.Unmarshal(apps, &entries); err != nil {
		c.log.Printf("store: the catalogue's prices not read: %v", err)
		return
	}
	st := c.buyState()
	st.Store, st.Offers = store, map[string]buyOffer{}
	for _, e := range entries {
		st.Offers[e.ID] = buyOffer{Name: e.Name, Developer: e.Developer, Paid: e.Paid, Price: e.Price}
	}
	c.saveBuy()
}

type storeErr struct {
	code int
	msg  string
}

func (e storeErr) Error() string { return tr.T("The store says: %s", e.msg) }

// storeWho is who a request to the store comes from: the account, by the
// account server's assertion (name the account's), on the phone device,
// with the keystore's statement att (nil: none) and more headers.
type storeWho struct {
	assertion, name, device string
	att                     *ui.Attestation
	headers                 map[string]string
}

// storeDo is a request to the store from who (nil: anyone); off the loop.
func storeDo(method, target string, who *storeWho, body, out any) error {
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, target, r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if who != nil && who.assertion != "" {
		req.Header.Set(licence.HeaderAssertion, who.assertion)
	}
	if who != nil && who.att != nil {
		req.Header.Set(licence.HeaderDevice, deviceStatement(who.att))
	}
	if who != nil {
		for k, v := range who.headers {
			req.Header.Set(k, v)
		}
	}
	res, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return errors.New(tr.T("Could not reach the store: %v", err))
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		var e struct{ Error string }
		if json.Unmarshal(data, &e) != nil || e.Error == "" {
			e.Error = http.StatusText(res.StatusCode)
		}
		return storeErr{res.StatusCode, e.Error}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

// deviceStatement is the keystore's statement att as a request carries it
// (licence.HeaderDevice, account.Assert): its JSON in base64.
func deviceStatement(att *ui.Attestation) string {
	raw, _ := json.Marshal(att)
	return base64.StdEncoding.EncodeToString(raw)
}

func randomHex() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// storeAttest has the keystore name this phone to the store, its
// statement signing the price notices seen (licence.HeaderSeen, "": none).
func (c *Core) storeAttest(seen string, done func(*ui.Attestation, error)) {
	nonce := licence.DeviceNonce(c.now(), randomHex())
	if seen != "" {
		nonce = licence.SeenNonce(c.now(), randomHex(), strings.Split(seen, ","))
	}
	var att ui.Attestation
	c.broker.call(svc.Keystored, svc.KeyAttest, map[string]string{"app": licence.StoreIdentity, "nonce": nonce}, &att, func(err error) {
		if err != nil {
			done(nil, err)
			return
		}
		done(&att, nil)
	})
}

// storeAccount is the Kario account and the store a request needs.
func (c *Core) storeAccount() (user, base string, err error) {
	acct, base := c.karioAccount(), c.storeURL()
	switch {
	case acct == nil:
		return "", "", errNoKarioAccount()
	case base == "":
		return "", "", errors.New(tr.T("Not connected to the app store"))
	}
	return acct.User, base, nil
}

// storeAs is who a request to the store at base comes from as the account
// user: on the phone device, or with device "" a new statement of the
// keystore names it, which signs seen (storeAttest). On the loop, done
// too.
func (c *Core) storeAs(user, base, device, seen string, done func(*storeWho, error)) {
	asserted := func(att *ui.Attestation, device string) {
		c.storeAssert(user, base, device, func(a *storeAssertion, err error) {
			if err != nil {
				done(nil, err)
				return
			}
			done(&storeWho{assertion: a.record, name: a.name, device: device, att: att}, nil)
		})
	}
	if device != "" {
		asserted(nil, device)
		return
	}
	c.storeAttest(seen, func(att *ui.Attestation, err error) {
		if err != nil {
			done(nil, err)
			return
		}
		asserted(att, att.DeviceID)
	})
}

// storeAssert hands done the account server's assertion that user buys at
// base on device: the one kept while it holds, else a new one asked for
// with the phone's password and the keystore's statement that this phone
// is device. On the loop, done too.
func (c *Core) storeAssert(user, base, device string, done func(*storeAssertion, error)) {
	audience, err := licence.Origin(base)
	if err != nil {
		done(nil, err)
		return
	}
	now := c.now()
	if a := c.buy.assert; a != nil && a.user == user && a.audience == audience && a.device == device && now.Before(a.until) {
		done(a, nil)
		return
	}
	acct := c.karioAccount()
	switch {
	case acct == nil || acct.User != user:
		done(nil, errNoKarioAccount())
		return
	case c.cfg.AccountURL == "":
		done(nil, errors.New(tr.T("This phone has no Kario account server")))
		return
	}
	rec, cl := *acct, c.accountClient()
	var att ui.Attestation
	c.broker.call(svc.Keystored, svc.KeyAttest, map[string]string{"app": licence.StoreIdentity, "nonce": account.AssertNonce(now, audience, randomHex())}, &att, func(err error) {
		if err != nil {
			done(nil, err)
			return
		}
		in := account.Assert{Audience: audience, Device: device, Statement: deviceStatement(&att)}
		go func() {
			out, name, err := c.askAssertion(rec, cl, in)
			c.Post(func() {
				if err != nil {
					c.log.Printf("store: no assertion from the account server: %s", accountErrLog(err))
					done(nil, errors.New(assertText(err)))
					return
				}
				a := &storeAssertion{user: user, audience: audience, device: device, record: out.Assertion, name: name,
					until: now.Add(time.Duration(out.ExpiresIn)*time.Second - assertMargin)}
				c.buy.assert = a
				done(a, nil)
			})
		}()
	})
}

// askAssertion asks the account server (cl) with the phone's password of
// rec for the account's assertion in, and the account's name it gives;
// off the loop.
func (c *Core) askAssertion(rec accountRecord, cl *account.Client, in account.Assert) (account.Assertion, string, error) {
	pass, err := c.openPassword(rec)
	if err != nil {
		return account.Assertion{}, "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), accountCodeTimeout)
	defer cancel()
	out, err := cl.Assert(ctx, rec.User, pass, in)
	if err != nil {
		return out, "", err
	}
	name, err := assertedName(out.Assertion)
	return out, name, err
}

// assertedName is the account's name an assertion gives; the store checks
// its signature, the phone need not.
func assertedName(b64 string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", err
	}
	r, err := licence.Parse(raw)
	if err != nil {
		return "", err
	}
	var a licence.Assertion
	if r.Format != licence.FormatAssertion || json.Unmarshal([]byte(r.Body), &a) != nil || a.Name == "" {
		return "", errors.New("not an account's assertion")
	}
	return a.Name, nil
}

// assertText says why the account server gave no assertion.
func assertText(err error) string {
	var se *account.StatusError
	var ne *account.NetError
	switch {
	case netclock.Behind(err):
		return netclock.Text()
	case errors.As(err, &ne):
		return tr.T("Cannot reach the Kario account server")
	case errors.As(err, &se) && se.Code == http.StatusUnauthorized:
		return deviceAuthText()
	case errors.As(err, &se):
		return tr.T("The server answered with an error (%s)", fmt.Sprint(se.Code))
	}
	return err.Error()
}

// storeCall is a request to the store at base as the account user on
// device ("": with a new statement of the phone, storeAs), with headers
// (nil: none), off the loop; done gets who it came from (nil: it did not
// go) and the answer, on the loop. A refused assertion is not kept.
func (c *Core) storeCall(user, base, device, method, path string, headers map[string]string, body, out any, done func(*storeWho, error)) {
	c.storeAs(user, base, device, headers[licence.HeaderSeen], func(who *storeWho, err error) {
		if err != nil {
			done(nil, err)
			return
		}
		who.headers = headers
		go func() {
			err := storeDo(method, base+path, who, body, out)
			c.Post(func() {
				var se storeErr
				if errors.As(err, &se) && se.code == http.StatusUnauthorized {
					c.buy.assert = nil
				}
				done(who, err)
			})
		}()
	})
}

// storeSync fetches the account's licences, what the store took back, the
// receipts in force and the phone's grant, and gives the store the phone's
// push token and the price notices it showed. Before the first unlock it
// is refused and runs once the class opens (storeOpened).
func (c *Core) storeSync(done func(error)) {
	b := &c.buy
	if c.cred.locked {
		c.log.Printf("store: the sync waits for the first unlock")
		b.syncWaits = true
		done(errCredentialLocked())
		return
	}
	b.syncing++
	end := func(err error) {
		b.syncing--
		done(err)
		c.storePushSync()
	}
	user, base, err := c.storeAccount()
	if err != nil {
		end(err)
		return
	}
	headers := c.deviceNameHeader()
	go func() {
		if tok := c.storePushToken(); tok != "" {
			headers[licence.HeaderPush] = tok
		}
		c.Post(func() {
			if st := c.buyState(); st.Account == user && len(st.Shown) > 0 {
				headers[licence.HeaderSeen] = strings.Join(st.Shown, ",")
			}
			var res licence.SyncResponse
			c.storeCall(user, base, "", "GET", "/v1/store/licences", headers, nil, &res, func(who *storeWho, err error) {
				if who == nil {
					end(err)
					return
				}
				err = c.applySync(user, who.device, who.att.Nonce, &res, err)
				if err == nil {
					c.checkOpen()
				}
				end(err)
			})
		})
	}()
}

// storeSyncFresh syncs for store.purchases unless the account user synced
// within storeFresh, or store.purchases had the store asked for it then
// (the answer refused, the store not reached): an app asking in a loop is
// no stream of syncs. A call while its sync runs waits for it.
func (c *Core) storeSyncFresh(user string, done func(error)) {
	b, st, now := &c.buy, c.buyState(), c.now()
	took := st.Account == user && st.Problem == "" && ago(now, time.Unix(st.Synced, 0)) < storeFresh
	if took || b.askedFor == user && ago(now, b.askedAt) < storeFresh {
		done(nil)
		return
	}
	if b.asking = append(b.asking, done); len(b.asking) > 1 {
		return
	}
	c.storeSync(func(err error) {
		b.askedAt, b.askedFor = c.now(), user
		waiting := b.asking
		b.asking = nil
		for _, f := range waiting {
			f(err)
		}
	})
}

// deviceNameHeader names this phone in the account's list of phones.
func (c *Core) deviceNameHeader() map[string]string {
	return map[string]string{licence.HeaderDeviceName: url.PathEscape(c.accountDeviceName())}
}

// storePushToken is the phone's token on the store's system channel, ""
// without the push service; off the loop.
func (c *Core) storePushToken() string {
	var tok struct {
		Token string `json:"token"`
	}
	if err := c.pushRPC(svc.PushRegister, map[string]string{"app": licence.StoreIdentity}, &tok); err != nil {
		return ""
	}
	return tok.Token
}

// storePush takes the store's push to sync.
func (c *Core) storePush(m push.Message) {
	p, err := c.licenceVerifier().Push([]byte(m.Data))
	if err != nil {
		c.log.Printf("store: push %s refused: %v", m.ID, err)
		return
	}
	b := &c.buy
	if p.Seq <= c.buyState().PushSeq || p.Seq <= b.pushDue {
		c.log.Printf("store: push %s (%d) covered by a sync already", m.ID, p.Seq)
		return
	}
	c.log.Printf("store: push %s (%d): sync", m.ID, p.Seq)
	b.pushDue, b.pushTries = p.Seq, 0
	c.storePushSync()
}

// storePushSync syncs for the push due once storePushEvery passed since
// the last sync a push asked for, and until then waits; a sync under way
// and the first unlock are waited for.
func (c *Core) storePushSync() {
	b := &c.buy
	if b.pushDue != 0 && c.buyState().PushSeq >= b.pushDue {
		b.pushDue, b.pushTries = 0, 0
	}
	if b.pushDue == 0 || b.syncing > 0 {
		return
	}
	if c.cred.locked {
		c.log.Printf("store: the sync for push %d waits for the first unlock", b.pushDue)
		return
	}
	if wait := storePushEvery - ago(c.now(), b.pushAt); wait > 0 {
		if b.pushTimer == nil {
			b.pushTimer = time.AfterFunc(wait, func() {
				c.Post(func() {
					b.pushTimer = nil
					c.storePushSync()
				})
			})
		}
		return
	}
	b.pushAt = c.now()
	c.storeSync(func(err error) {
		if err == nil && c.buyState().PushSeq >= b.pushDue {
			return
		}
		if b.pushTries++; b.pushTries >= storePushTries {
			c.log.Printf("store: the sync for push %d did not take (%v); left to the next sync", b.pushDue, err)
			b.pushDue, b.pushTries = 0, 0
		}
	})
}

// applySync keeps what a sync brought, the answer to the phone's statement
// with nonce ("": not known), its lists taken from all its records; a
// phone taken off the account's phones loses its grant, and its paid apps
// stop. An answer older than one the phone took, replayed, would give back
// what the store took back since: it is refused, as one echoing another
// request's nonce is.
func (c *Core) applySync(user, device, nonce string, res *licence.SyncResponse, err error) error {
	st := c.buyState()
	defer c.saveBuy()
	if err != nil {
		st.Problem = err.Error()
		return err
	}
	v := c.licenceVerifier()
	sy, err := v.SyncAnswer(res)
	var g *licence.Device
	if err == nil && sy.Removed == 0 {
		g, err = v.Device([]byte(res.Grant))
	}
	switch {
	case err != nil:
	case sy.Device != device || g != nil && (g.Device != device || g.Account != sy.Account || g.Store != sy.Store):
		err = errors.New("for another phone or account")
	case nonce != "" && sy.Nonce != "" && sy.Nonce != nonce:
		err = errors.New("the answer to another request")
	case sy.Issued < st.Floor:
		err = fmt.Errorf("signed at %d, before the latest answer the phone took (%d)", sy.Issued, st.Floor)
	}
	if err != nil {
		c.log.Printf("store: the sync's answer refused: %v", err)
		st.Problem = tr.T("The store's answer does not verify")
		return errors.New(st.Problem)
	}
	if sy.Removed != 0 {
		st.Account, st.Device, st.Grant, st.Removed = user, device, "", sy.Removed
		st.Floor, st.Synced, st.Problem = max(st.Floor, sy.Issued), c.now().Unix(), errPhoneRemoved().Error()
		c.log.Printf("store: this phone was taken off the account's phones; its grant is gone")
		c.endUnlicensed()
		return nil
	}
	var lics, rcs []string
	for _, raw := range res.Licences {
		if l, err := v.Licence([]byte(raw)); err == nil && l.Account == sy.Account && l.Store == sy.Store {
			lics = append(lics, raw)
		}
	}
	inForce := map[string]bool{}
	for _, raw := range res.Receipts {
		if rc, err := v.Receipt([]byte(raw)); err == nil && rc.Store == sy.Store {
			rcs = append(rcs, raw)
			inForce[rc.Transaction] = true
		}
	}
	// A purchase the store made before it answered and does not list is
	// no longer in force (refunded, run out): its update is not sent.
	st.Updates = slices.DeleteFunc(st.Updates, func(u buyUpdate) bool {
		if u.Status == ui.StoreExpired || u.Status == ui.StorePrice || u.Transaction == "" {
			return false
		}
		rc, err := v.Receipt([]byte(u.Receipt))
		return u.Account == user && (err != nil || !inForce[u.Transaction] && rc.Purchased <= sy.Issued)
	})
	news := c.subscriptionUpdates(user, rcs, sy.Subscriptions)
	rises, shown := c.priceNotices(user, sy)
	news = append(news, rises...)
	for _, raw := range st.Licences {
		if l, err := v.Licence([]byte(raw)); err == nil && l.Kind == licence.KindApp && slices.Contains(sy.Revoked, l.ID) && !slices.Contains(st.Refunded, l.App) {
			st.Refunded = append(st.Refunded, l.App)
		}
	}
	st.Account, st.Device, st.Grant, st.Licences, st.Receipts, st.Revoked = user, device, res.Grant, lics, rcs, sy.Revoked
	st.Floor, st.Synced, st.PushSeq, st.Problem, st.Removed = max(st.Floor, sy.Issued), c.now().Unix(), sy.Seq, "", 0
	st.Subs, st.Prices = sy.Subscriptions, sy.Prices
	c.log.Printf("store: synced %d licences, %d receipts, %d taken back, %d subscriptions", len(lics), len(rcs), len(sy.Revoked), len(sy.Subscriptions))
	c.remindRenewals()
	c.endUnlicensed()
	for _, u := range news {
		if a := c.appByID(u.App); a != nil {
			c.sendStoreUpdates(a, u.Transaction)
		}
	}
	if shown {
		c.Post(c.storeSeenSync)
	}
	return nil
}

// storeCap serves the store.* capabilities.
func (c *Core) storeCap(a *App, m ui.Msg, reply func(any, error)) {
	if m.Origin != "" {
		reply(nil, errors.New(tr.T("Mini-programs pay through their host, not the store")))
		return
	}
	switch m.Cap {
	case ui.CapStoreProducts:
		var args ui.StoreProductsArgs
		_ = json.Unmarshal(m.Args, &args)
		c.storeProducts(a.M.ID, args.IDs, func(ps []licence.Product, err error) {
			if err != nil {
				reply(nil, err)
				return
			}
			out := []ui.StoreProduct{}
			for _, p := range ps {
				if p.Kind != licence.KindApp {
					p = p.In(tr.Lang(), a.M.Lang)
					out = append(out, ui.StoreProduct{ID: p.ID, Kind: p.Kind, Title: p.Title, Description: p.Description, Price: p.Price,
						PriceText: licence.Yuan(p.Price), PeriodDays: p.Period,
						Renews: p.Renews && p.Kind == licence.KindSubscription})
				}
			}
			reply(out, nil)
		})
	case ui.CapStoreBuy:
		var args ui.StoreBuyArgs
		_ = json.Unmarshal(m.Args, &args)
		c.storeBuyProduct(a, args, reply)
	case ui.CapStorePurchases:
		user, _, err := c.storeAccount()
		if err != nil {
			reply(nil, err)
			return
		}
		c.storeSyncFresh(user, func(err error) {
			if err != nil {
				c.log.Printf("store: purchases of %s from what the phone kept: %v", a.M.ID, err)
			}
			reply(c.purchasesOf(a.M.ID), nil)
		})
	case ui.CapStoreFinish:
		var args ui.StoreFinishArgs
		_ = json.Unmarshal(m.Args, &args)
		c.storeFinish(a, args.Transaction, reply)
	case ui.CapStoreSync:
		var args ui.StoreSyncArgs
		_ = json.Unmarshal(m.Args, &args)
		if args.Offline {
			reply(c.storeStateView(nil), nil)
			return
		}
		c.storeSync(func(err error) { reply(c.storeStateView(err), nil) })
	case ui.CapStoreBuyApp:
		var args ui.StoreBuyAppArgs
		_ = json.Unmarshal(m.Args, &args)
		c.storeBuyApp(a, args.App, reply)
	case ui.CapStoreRefund:
		var args ui.StoreRefundArgs
		_ = json.Unmarshal(m.Args, &args)
		c.storeRefund(args, reply)
	case ui.CapStoreDownload:
		var args ui.StoreDownloadArgs
		_ = json.Unmarshal(m.Args, &args)
		c.storeDownload(args, reply)
	case ui.CapStoreDevices:
		var args ui.StoreDevicesArgs
		_ = json.Unmarshal(m.Args, &args)
		c.storeDevices(a, args, reply)
	case ui.CapStoreManage:
		var args ui.StoreManageArgs
		_ = json.Unmarshal(m.Args, &args)
		c.storeManage(a, args.Product, reply)
	case ui.CapStoreRenew:
		var args ui.StoreRenewArgs
		_ = json.Unmarshal(m.Args, &args)
		c.storeRenew(args, reply)
	}
}

// storeProducts asks the store for the app's products (ids: all).
func (c *Core) storeProducts(app string, ids []string, done func([]licence.Product, error)) {
	base := c.storeURL()
	if base == "" {
		done(nil, errors.New(tr.T("Not connected to the app store")))
		return
	}
	if len(ids) > 100 {
		done(nil, errors.New("up to 100 products at once"))
		return
	}
	for _, id := range ids {
		if err := licence.CheckProduct(id); err != nil {
			done(nil, err)
			return
		}
	}
	q := url.Values{"app": {app}}
	if len(ids) > 0 {
		q.Set("ids", strings.Join(ids, ","))
	}
	go func() {
		var ps []licence.Product
		err := storeDo("GET", base+"/v1/store/products?"+q.Encode(), nil, nil, &ps)
		c.Post(func() { done(ps, err) })
	}()
}

func (c *Core) purchaseView(raw string, rc *licence.Receipt) ui.StorePurchase {
	p := ui.StorePurchase{Receipt: raw, Transaction: rc.Transaction, Original: rc.Original, Product: rc.Product, Kind: rc.Kind,
		Quantity: rc.Quantity, Ref: rc.Ref, Purchased: rc.Purchased, Expires: rc.Expires, Environment: rc.Environment}
	if rc.Kind == licence.KindSubscription {
		_, p.Renews, p.Grace = c.subTerms(rc)
	}
	return p
}

// purchasesOf are the app's purchases in force the phone holds for the
// account signed in: products kept, subscriptions running (subTerms, by
// storeNow), consumables not finished.
func (c *Core) purchasesOf(app string) []ui.StorePurchase {
	out := []ui.StorePurchase{}
	st := c.buyState()
	if acct := c.karioAccount(); acct == nil || acct.User != st.Account {
		return out
	}
	v, now := c.licenceVerifier(), c.storeNow()
	for _, raw := range st.Receipts {
		rc, err := v.Receipt([]byte(raw))
		if err != nil || rc.App != app {
			continue
		}
		if until, _, _ := c.subTerms(rc); rc.Kind == licence.KindSubscription && until <= now {
			continue
		}
		out = append(out, c.purchaseView(raw, rc))
	}
	return out
}

// storeBuyProduct buys one of the app's products at the store's price.
func (c *Core) storeBuyProduct(a *App, args ui.StoreBuyArgs, reply func(any, error)) {
	n := max(args.Quantity, 1)
	if err := licence.CheckProduct(args.Product); err != nil {
		reply(nil, err)
		return
	}
	if err := licence.CheckRef(args.Ref); err != nil {
		reply(nil, err)
		return
	}
	if n > licence.MaxQuantity {
		reply(nil, fmt.Errorf("a quantity is 1 to %d", licence.MaxQuantity))
		return
	}
	c.storeProducts(a.M.ID, []string{args.Product}, func(ps []licence.Product, err error) {
		switch {
		case err != nil:
		case len(ps) != 1 || ps[0].ID != args.Product || ps[0].Kind == licence.KindApp:
			err = errors.New(tr.T("The store does not sell this product"))
		case n > 1 && ps[0].Kind != licence.KindConsumable:
			err = errors.New(tr.T("Only a consumable is bought several at once"))
		}
		if err != nil {
			reply(nil, err)
			return
		}
		dev := readInstallRecord(a.M.dir).Developer
		it := buyItem{asker: a, app: a.M.ID, name: a.M.Name, developer: dev, product: ps[0].In(tr.Lang(), a.M.Lang), quantity: n, ref: args.Ref}
		c.storeBuy(it, func(o *licence.Order, err error) {
			if err != nil {
				reply(nil, err)
				return
			}
			if o.Status == licence.OrderPending {
				reply(ui.StorePurchase{Product: it.product.ID, Kind: it.product.Kind, Quantity: n, Ref: it.ref, Status: ui.StorePending, Order: o.ID,
					Reason: pendingReason(o.ID)}, nil)
				return
			}
			rc, err := c.licenceVerifier().Receipt([]byte(o.Receipt))
			if err != nil {
				reply(nil, err)
				return
			}
			reply(c.purchaseView(o.Receipt, rc), nil)
		})
	})
}

// storeBuyApp buys a paid app at the price of the catalogue checked last.
func (c *Core) storeBuyApp(a *App, app string, reply func(any, error)) {
	o, ok := c.buyState().Offers[app]
	if !ok || !o.Paid || o.Price <= 0 {
		reply(nil, errors.New(tr.T("The store's catalogue does not sell this app")))
		return
	}
	it := buyItem{asker: a, app: app, name: o.Name, developer: o.Developer, product: licence.Product{App: app, Kind: licence.KindApp, Price: o.Price}, quantity: 1}
	c.storeBuy(it, func(ord *licence.Order, err error) {
		if err != nil {
			reply(nil, err)
			return
		}
		if ord.Status == licence.OrderPending {
			reply(ui.StoreOwned{App: app, Kind: licence.KindApp, Status: ui.StorePending, Order: ord.ID, Reason: pendingReason(ord.ID)}, nil)
			return
		}
		l, err := c.licenceVerifier().Licence([]byte(ord.Licence))
		if err != nil {
			reply(nil, err)
			return
		}
		reply(ui.StoreOwned{App: l.App, Kind: l.Kind, Transaction: l.Transaction, Purchased: l.Issued, Refundable: true, Licence: ord.Licence}, nil)
	})
}

// buyItem is what a purchase is for: an app (product.ID "") or one of its
// products, quantity of it; asker is the app that asked, ordered the
// phone's time on the order it signed; renew: a subscription the store
// renews by itself, which the purchase page says (not in minor mode); ask:
// the request to a parent it pays.
type buyItem struct {
	asker     *App
	app       string
	name      string
	developer string
	product   licence.Product
	quantity  int
	ref       string
	ordered   int64
	renew     bool
	ask       string
}

func (it buyItem) total() int64 { return it.product.Price * int64(it.quantity) }

// storeBuy buys it: in minor mode the limits first, and past the monthly
// one a parent's approval (askParent: done gets the request, pending);
// then the purchase page, the order and the payment; done gets the paid
// order.
func (c *Core) storeBuy(it buyItem, done func(*licence.Order, error)) {
	user, base, err := c.storeAccount()
	if err == nil && c.buy.paying {
		err = errors.New(tr.T("Another purchase is under way"))
	}
	if err != nil {
		done(nil, err)
		return
	}
	c.buy.paying = true
	end := func(o *licence.Order, err error) {
		c.buy.paying = false
		if err != nil {
			c.log.Printf("store: purchase of %s %s: %v", it.app, it.product.ID, err)
		}
		done(o, err)
	}
	if !c.minorOn() {
		c.confirmPurchase(it, user, base, false, end)
		return
	}
	if err := c.minorSpend(it.total()); err != nil {
		end(nil, err)
		return
	}
	if c.monthFree(it.total()) {
		c.confirmPurchase(it, user, base, true, end)
		return
	}
	c.askParent(it, user, end)
}

func (c *Core) buyDay() string { return c.now().In(chinaZone).Format("2006-01-02") }

// minorSpend: in minor mode an order is at most MinorOrderLimit and the
// day's at most MinorDayLimit (the store keeps the same per account).
func (c *Core) minorSpend(total int64) error {
	if total > licence.MinorOrderLimit {
		return errors.New(tr.T("In minor mode an order is at most %s", licence.Yuan(licence.MinorOrderLimit)))
	}
	if c.buyState().Spent[c.buyDay()]+total > licence.MinorDayLimit {
		return errors.New(tr.T("In minor mode purchases are at most %s a day", licence.Yuan(licence.MinorDayLimit)))
	}
	return nil
}

// The most of an app's name and of the store's text that a line of the
// purchase page quotes: the longest name a manifest's locales give
// (i18n.DefaultAppTextRules), the longest product title (licence).
const promptName, promptText = 32, 64

// promptLine is an app's or the store's text as one line of the purchase
// page quotes it: what would start a line of its own or turn the page's
// text round (i18n.OutOfLine) is a space, spaces run together, and past
// limit characters it ends in "…". The page's price and developer then
// stand on lines of their own, under no line the app made up.
func promptLine(s string, limit int) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if i18n.OutOfLine(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "?"))), " ")
	if r := []rune(s); len(r) > limit {
		s = string(r[:limit-1]) + "…"
	}
	return s
}

// quoted is line(q), a line quoting apps' or the store's texts, each
// passed through q, and its FrameQuote (Line 0): Spans where those texts
// are in it, Keep how many characters after the last end it. q marks
// the texts with NUL, so they must hold none (promptLine's do not).
func quoted(line func(q func(text string) string) string) (string, FrameQuote) {
	var texts []string
	marked := line(func(s string) string {
		texts = append(texts, s)
		return "\x00" + strconv.Itoa(len(texts)-1) + "\x00"
	})
	var b strings.Builder
	var fq FrameQuote
	n, end := 0, 0
	for i, part := range strings.Split(marked, "\x00") {
		if i%2 == 1 {
			k, _ := strconv.Atoi(part)
			part = texts[k]
			if c := utf8.RuneCountInString(part); c > 0 {
				fq.Spans = append(fq.Spans, [2]int{n, n + c})
			}
		}
		b.WriteString(part)
		n += utf8.RuneCountInString(part)
		if i%2 == 1 {
			end = n
		}
	}
	fq.Keep = n - end
	return b.String(), fq
}

// purchasePrompt is what the purchase page says, and its lines that quote
// the app's or the store's text, wrapped only before the system's words
// (FrameQuote); the text is what the device signs with the order, so it
// holds no "|" (keystore.CheckPrompt).
func purchasePrompt(it buyItem, user string) (string, []FrameQuote) {
	name, title := promptLine(it.name, promptName), promptLine(it.product.Title, promptText)
	what, wq := quoted(func(q func(string) string) string {
		switch {
		case it.product.ID != "" && it.quantity > 1:
			return tr.T("Buy “%s” · “%s” ×%d", q(name), q(title), it.quantity)
		case it.product.ID != "":
			return tr.T("Buy “%s” · “%s”", q(name), q(title))
		}
		return tr.T("Buy “%s”", q(name))
	})
	developer := promptLine(it.developer, promptText)
	if developer == "" {
		developer = "—"
	}
	from, fq := quoted(func(q func(string) string) string { return tr.T("Developer: “%s”", q(developer)) })
	fq.Line = 1
	lines := []string{what, from, tr.T("Price: %s", licence.Yuan(it.total()))}
	switch {
	case it.product.Kind == licence.KindSubscription && it.renew:
		lines = append(lines, tr.T("Every %d days, renewed by itself until you cancel it in the Store", it.product.Period))
	case it.product.Kind == licence.KindSubscription:
		lines = append(lines, tr.T("For %d days; it renews only when you buy it again", it.product.Period))
	}
	lines = append(lines, tr.T("Kario account: %s", maskAccount(user)), tr.T("Digital goods: no seven-day return once bought"))
	return strings.ReplaceAll(strings.Join(lines, "\n"), "|", "/"), []FrameQuote{wq, fq}
}

// confirmPurchase shows the purchase page, for the account as the account
// server's assertion names it; the payment PIN has the keystore sign the
// order, which then goes to the store.
func (c *Core) confirmPurchase(it buyItem, user, base string, minor bool, done func(*licence.Order, error)) {
	it.renew = it.product.Kind == licence.KindSubscription && it.product.Renews && !minor
	c.storeAs(user, base, "", "", func(who *storeWho, err error) {
		if err != nil {
			done(nil, err)
			return
		}
		prompt, quotes := purchasePrompt(it, who.name)
		var payload string
		c.confirmStore(it.asker, prompt, quotes, func() string {
			stmt := licence.Statement{Account: who.name, App: it.app, Product: it.product.ID, Quantity: it.quantity, Ref: it.ref,
				Price: it.total(), Nonce: randomHex(), Time: c.now().Unix(), Minor: minor, Renew: it.renew}
			it.ordered, payload = stmt.Time, stmt.Payload()
			return payload
		}, func(proof ui.KeyProof, err error) {
			if err != nil {
				done(nil, err)
				return
			}
			c.placeOrder(it, user, base, licence.OrderRequest{Statement: payload, Prompt: prompt}, proof, done)
		})
	})
}

// confirmStore shows the system's secure page saying prompt for asker,
// its lines quotes as FrameQuote says; the payment PIN has the keystore sign
// prompt and the payload (made as the PIN is entered, so its time is then)
// with the system's purchase key. done gets the proof, or why not
// (ui.ErrCancelled for Back).
func (c *Core) confirmStore(asker *App, prompt string, quotes []FrameQuote, payload func() string, done func(ui.KeyProof, error)) {
	var o *authOverlay
	o = &authOverlay{app: asker, prompt: prompt, quotes: quotes, started: time.Now(),
		cancel: func() { done(ui.KeyProof{}, errors.New(ui.ErrCancelled)) },
		submit: func(pin string) {
			var proof ui.KeyProof
			c.broker.call(svc.Keystored, svc.KeyConfirm, map[string]string{"app": licence.StoreIdentity, "key": licence.PurchaseKey,
				"prompt": prompt, "payload": payload(), "pin": pin}, &proof, func(err error) {
				o.busy = false
				c.payRefresh(nil)
				switch {
				case err == nil:
					c.popOverlay(o)
					done(proof, nil)
				case strings.HasPrefix(err.Error(), "wrong_pin:"):
					o.err = tr.T("Wrong password, %s tries left", strings.TrimPrefix(err.Error(), "wrong_pin:"))
				case strings.HasPrefix(err.Error(), "pin_wait:"):
					o.err = payWaitText(strings.TrimPrefix(err.Error(), "pin_wait:"))
				default:
					c.popOverlay(o)
					done(ui.KeyProof{}, err)
				}
			})
		}}
	c.pushOverlay(o)
}

func (c *Core) placeOrder(it buyItem, user, base string, req licence.OrderRequest, proof ui.KeyProof, done func(*licence.Order, error)) {
	req.Proof, _ = json.Marshal(proof)
	var o licence.Order
	c.storeCall(user, base, proof.DeviceID, "POST", "/v1/store/orders", c.deviceNameHeader(), req, &o, func(_ *storeWho, err error) {
		if err != nil {
			done(nil, err)
			return
		}
		if k := it.product.Kind; k == licence.KindApp || k == licence.KindNonConsumable {
			st := c.buyState()
			st.Open = slices.DeleteFunc(st.Open, func(open buyOrder) bool {
				return open.Account == user && open.App == it.app && open.Product == it.product.ID
			})
		}
		c.awaitPayment(it, user, base, proof.DeviceID, &o, done)
	})
}

// awaitPayment shows the payment page of a pending order, asking the store
// every payPoll until it is paid or closed; Back leaves the order open
// (done gets it pending). One the store let go says why in place of its
// code until Back, which done then gets as the error.
func (c *Core) awaitPayment(it buyItem, user, base, device string, o *licence.Order, done func(*licence.Order, error)) {
	if o.Status != licence.OrderPending {
		c.orderDone(it, o.ID, device, o, done)
		return
	}
	p := &payCodeOverlay{name: it.name, total: o.Price, code: o.PayCode, until: c.clockText(time.Unix(o.Expires, 0))}
	finished := false
	end := func(got *licence.Order, err error) {
		if finished {
			return
		}
		finished = true
		if why := letGoText(got); err == nil && why != "" {
			c.log.Printf("store: order %s let go: %s", o.ID, got.Why)
			p.ended, p.leave = why, func() {
				c.popOverlay(p)
				done(nil, errors.New(why))
			}
			return
		}
		c.popOverlay(p)
		switch {
		case err != nil:
			done(nil, err)
		case got.Status == licence.OrderPaid:
			c.orderDone(it, o.ID, device, got, done)
		default:
			done(nil, errors.New(tr.T("The payment was not made")))
		}
	}
	orderPath := "/v1/store/orders/" + url.PathEscape(o.ID)
	var poll func()
	poll = func() {
		if finished {
			return
		}
		var got licence.Order
		c.storeCall(user, base, device, "GET", orderPath, nil, nil, &got, func(_ *storeWho, err error) {
			switch {
			case finished:
			case err == nil && got.Status != licence.OrderPending:
				end(&got, nil)
			default:
				if err != nil {
					c.log.Printf("store: order %s: %v", o.ID, err)
				}
				time.AfterFunc(payPoll, func() { c.Post(poll) })
			}
		})
	}
	p.cancel = func() {
		var got licence.Order
		c.storeCall(user, base, device, "GET", orderPath, nil, nil, &got, func(_ *storeWho, err error) {
			switch {
			case finished:
			case err == nil && got.Status != licence.OrderPending:
				end(&got, nil)
			default:
				if err != nil {
					c.log.Printf("store: order %s left: %v", o.ID, err)
				}
				finished = true
				c.popOverlay(p)
				c.leaveOrder(it, user, device, o)
				done(o, nil)
			}
		})
	}
	c.pushOverlay(p)
	time.AfterFunc(payPoll, func() { c.Post(poll) })
}

// letGoText is what the phone says of the order o the store let go
// (licence.Order.Why), "" for one paid, still open or not let go.
func letGoText(o *licence.Order) string {
	if o == nil || o.Status == licence.OrderPaid || o.Status == licence.OrderPending {
		return ""
	}
	switch o.Why {
	case licence.OrderWhyRenewed:
		return tr.T("The subscription had already renewed, so this order was closed: nothing was charged")
	case licence.OrderWhyRenewedRefunded:
		return tr.T("The subscription had already renewed, so this payment was refunded the way it was paid")
	}
	return ""
}

// leaveOrder keeps the order o the user left unpaid on its payment page,
// which the store keeps open until it expires.
func (c *Core) leaveOrder(it buyItem, user, device string, o *licence.Order) {
	st := c.buyState()
	title := it.name
	if it.product.ID != "" {
		title += " · " + it.product.Title
	}
	st.Open = append(st.Open, buyOrder{ID: o.ID, Account: user, Device: device, App: it.app, Product: it.product.ID, Kind: it.product.Kind,
		Title: title, Price: o.Price, Expires: o.Expires, Ordered: it.ordered, Ask: it.ask})
	if len(st.Open) > maxOpen {
		st.Open = slices.Delete(st.Open, 0, len(st.Open)-maxOpen)
	}
	c.saveBuy()
	c.log.Printf("store: order %s of %s %s left open until %d", o.ID, it.app, it.product.ID, o.Expires)
	c.showToast(tr.T("Not paid yet: a payment made by %s still counts", c.clockText(time.Unix(o.Expires, 0))))
	c.pollOpen()
}

// orderDone keeps what the paid order o, the store's order id of it on
// device, brought.
func (c *Core) orderDone(it buyItem, id, device string, o *licence.Order, done func(*licence.Order, error)) {
	want := buyOrder{ID: id, Device: device, App: it.app, Product: it.product.ID, Kind: it.product.Kind, Price: it.total(), Ordered: it.ordered}
	if err := c.keepOrder(want, o); err != nil {
		done(nil, err)
		return
	}
	c.log.Printf("store: bought %s %s for %s (order %s)", it.app, it.product.ID, licence.Yuan(o.Price), o.ID)
	c.showToast(tr.T("Bought: %s", it.name))
	done(o, nil)
}

// keepOrder keeps the records the paid order o brought, once they are
// those of the order the phone made (want, orderRecords).
func (c *Core) keepOrder(want buyOrder, o *licence.Order) error {
	st := c.buyState()
	if err := orderRecords(c.licenceVerifier(), want, o, st); err != nil {
		c.log.Printf("store: order %s paid, its records refused: %v", want.ID, err)
		return errors.New(tr.T("Paid, but the store's records do not verify: sync your purchases in the Store"))
	}
	if o.Licence != "" && !slices.Contains(st.Licences, o.Licence) {
		st.Licences = append(st.Licences, o.Licence)
	}
	if o.Receipt != "" && !slices.Contains(st.Receipts, o.Receipt) {
		st.Receipts = append(st.Receipts, o.Receipt)
		c.remindedAtPurchase(o.Receipt)
	}
	st.Grant, st.Device, st.Removed = o.Grant, want.Device, 0
	if acct := c.karioAccount(); acct != nil {
		st.Account = acct.User
	}
	if c.minorOn() {
		today, month := c.buyDay(), c.buyMonth()
		for d := range st.Spent {
			if !strings.HasPrefix(d, month) {
				delete(st.Spent, d)
			}
		}
		if st.Spent == nil {
			st.Spent = map[string]int64{}
		}
		st.Spent[today] += o.Price
	}
	c.saveBuy()
	return nil
}

// orderRecords checks the records of the paid order o against the order
// the phone made (want): the grant is this phone's, and after the store
// said the phone was taken off the account's phones, signed since; the
// licence of the app, or the receipt of the product (with its licence when
// one comes), is for that app, product, kind and price, of the grant's
// account and store. Each was signed no earlier than licence.NonceWindow
// before the phone signed the order, as the store takes no older order:
// another of the account's records is not this purchase.
func orderRecords(v licence.Verifier, want buyOrder, o *licence.Order, st *buyState) error {
	g, err := v.Device([]byte(o.Grant))
	if err != nil {
		return err
	}
	since := want.Ordered - int64(licence.NonceWindow/time.Second)
	switch {
	case o.ID != want.ID:
		return fmt.Errorf("the answer is order %s's", o.ID)
	case g.Device != want.Device:
		return errors.New("the grant is another phone's")
	case st.Removed != 0 && g.Issued < st.Floor:
		return errors.New("the grant is older than the phone's removal")
	case g.Issued < since:
		return errors.New("the grant is older than the order")
	case want.Kind == licence.KindApp && o.Licence == "", want.Kind != licence.KindApp && o.Receipt == "":
		return errors.New("no record of what was bought")
	}
	transaction := ""
	if o.Licence != "" {
		l, err := v.Licence([]byte(o.Licence))
		switch {
		case err != nil:
			return err
		case l.App != want.App || l.Product != want.Product || l.Kind != want.Kind:
			return fmt.Errorf("the licence is for %s %s (%s)", l.App, l.Product, l.Kind)
		case l.Account != g.Account || l.Store != g.Store:
			return errors.New("the licence is another account's")
		case l.Issued < since:
			return errors.New("the licence is older than the order")
		}
		transaction = l.Transaction
	}
	if o.Receipt != "" {
		rc, err := v.Receipt([]byte(o.Receipt))
		switch {
		case err != nil:
			return err
		case rc.App != want.App || rc.Product != want.Product || rc.Kind != want.Kind || rc.Price != want.Price:
			return fmt.Errorf("the receipt is for %s %s (%s) at %d", rc.App, rc.Product, rc.Kind, rc.Price)
		case rc.Store != g.Store || transaction != "" && rc.Transaction != transaction:
			return errors.New("the receipt is not the licence's")
		case rc.Purchased < since:
			return errors.New("the receipt is older than the order")
		}
	}
	return nil
}

// checkOpen asks the store about the orders the account signed in left
// open, one after the other: a paid one's records are kept and its app
// hears of the purchase, one that expired or was closed lapses, and the
// others are asked about again in openPoll while they may still be paid.
// No assertion from the account server leaves them all to the next time,
// and the first unlock, before which none is read, to storeOpened's sync.
func (c *Core) checkOpen() {
	acct, base := c.karioAccount(), c.storeURL()
	if c.buy.checking || c.cred.locked || acct == nil || base == "" {
		return
	}
	var mine []buyOrder
	for _, o := range c.buyState().Open {
		if o.Account == acct.User {
			mine = append(mine, o)
		}
	}
	if len(mine) == 0 {
		return
	}
	c.buy.checking = true
	var next func(i int)
	next = func(i int) {
		if i == len(mine) {
			c.buy.checking = false
			c.saveBuy()
			c.pollOpen()
			return
		}
		o := mine[i]
		var got licence.Order
		c.storeCall(acct.User, base, o.Device, "GET", "/v1/store/orders/"+url.PathEscape(o.ID), nil, nil, &got, func(who *storeWho, err error) {
			if who == nil {
				c.log.Printf("store: open orders not asked about: %v", err)
				next(len(mine))
				return
			}
			c.openAnswered(o, &got, err)
			next(i + 1)
		})
	}
	next(0)
}

// openAnswered is what the store said of the open order o.
func (c *Core) openAnswered(o buyOrder, got *licence.Order, err error) {
	var se storeErr
	switch {
	case errors.As(err, &se) && se.code == http.StatusNotFound:
		got = &licence.Order{Status: licence.OrderClosed}
	case err != nil:
		c.log.Printf("store: open order %s: %v", o.ID, err)
		return
	case got.Status == licence.OrderPending:
		return
	}
	st := c.buyState()
	st.Open = slices.DeleteFunc(st.Open, func(open buyOrder) bool { return open.ID == o.ID })
	if got.Status != licence.OrderPaid {
		o.Status, o.Ended, o.Why = cmp.Or(got.Status, licence.OrderClosed), c.now().Unix(), got.Why
		cut := c.now().Add(-lapsedShown).Unix()
		st.Lapsed = append(slices.DeleteFunc(st.Lapsed, func(l buyOrder) bool { return l.Ended < cut }), o)
		c.log.Printf("store: open order %s of %s %s %s", o.ID, o.App, o.Product, o.Status)
		if o.Ask != "" && o.Product != "" {
			st.Updates = append(st.Updates, buyUpdate{Account: o.Account, App: o.App, Status: ui.StoreExpired, Order: o.Ask, Product: o.Product,
				Kind: o.Kind, Ended: o.Ended, Reason: ui.StoreReasonPayment})
			if a := c.appByID(o.App); a != nil {
				c.sendStoreUpdates(a, o.Ask)
			}
		}
		return
	}
	if c.keepOrder(o, got) != nil {
		return
	}
	c.log.Printf("store: open order %s of %s %s paid", o.ID, o.App, o.Product)
	c.showToast(tr.T("Bought: %s", o.Title))
	rc, err := c.licenceVerifier().Receipt([]byte(got.Receipt))
	if err != nil {
		return
	}
	st.Updates = append(st.Updates, buyUpdate{Account: o.Account, App: o.App, Transaction: rc.Transaction, Receipt: got.Receipt,
		Order: cmp.Or(o.Ask, o.ID)})
	if a := c.appByID(o.App); a != nil {
		c.sendStoreUpdates(a, rc.Transaction)
	}
}

// pollOpen asks about the open orders again in openPoll while one of
// them may still be paid.
func (c *Core) pollOpen() {
	now := c.storeNow()
	live := slices.ContainsFunc(c.buyState().Open, func(o buyOrder) bool { return now < o.Expires+int64(openGrace/time.Second) })
	if c.buy.polling || !live {
		return
	}
	c.buy.polling = true
	time.AfterFunc(openPoll, func() {
		c.Post(func() {
			c.buy.polling = false
			c.checkOpen()
		})
	})
}

// sendStoreUpdates tells a, when it runs, of its purchases paid after
// their store.buy ended that it has not finished (txn: only that one).
func (c *Core) sendStoreUpdates(a *App, txn string) {
	acct := c.karioAccount()
	if !a.running || !a.ready || a.killed || acct == nil {
		return
	}
	v := c.licenceVerifier()
	for _, u := range c.buyState().Updates {
		if u.App != a.M.ID || u.Account != acct.User || txn != "" && !u.is(txn) {
			continue
		}
		var p ui.StorePurchase
		switch {
		case u.Transaction == "":
			p = ui.StorePurchase{Product: u.Product, Kind: u.Kind, Quantity: u.Quantity, Ref: u.Ref, Status: u.Status, Order: u.Order, Reason: u.Reason}
		case u.Status == ui.StoreExpired || u.Status == ui.StorePrice:
			p = ui.StorePurchase{Transaction: u.Transaction, Original: u.Original, Product: u.Product, Kind: licence.KindSubscription, Quantity: 1,
				Expires: u.Ended, Status: u.Status, Rise: u.Rise}
		default:
			rc, err := v.Receipt([]byte(u.Receipt))
			if err != nil {
				continue
			}
			p = c.purchaseView(u.Receipt, rc)
			p.Order = u.Order
		}
		raw, _ := json.Marshal(p)
		a.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventStoreUpdate, Value: string(raw)})
		c.log.Printf("store: %s told of %s %s", a.M.ID, cmp.Or(u.Transaction, u.Order), u.Status)
	}
}

// storeStarted: an app that may buy hears of the purchases it has not
// finished as it starts (the requests to a parent past their time ended
// first), and the store is asked about its open orders.
func (c *Core) storeStarted(a *App) {
	if !a.M.Has(ui.PermPurchase) {
		return
	}
	c.askTick()
	c.sendStoreUpdates(a, "")
	if slices.ContainsFunc(c.buyState().Open, func(o buyOrder) bool { return o.App == a.M.ID }) {
		c.checkOpen()
	}
}

// storeFinish tells the store the app delivered one of its consumables,
// and takes note that the app heard of a purchase it was sent as an
// update (one without a transaction by its order).
func (c *Core) storeFinish(a *App, txn string, reply func(any, error)) {
	v, st := c.licenceVerifier(), c.buyState()
	consumable := slices.ContainsFunc(st.Receipts, func(raw string) bool {
		rc, err := v.Receipt([]byte(raw))
		return err == nil && rc.Transaction == txn && rc.App == a.M.ID && rc.Kind == licence.KindConsumable
	})
	updated := slices.ContainsFunc(st.Updates, func(u buyUpdate) bool { return u.is(txn) && u.App == a.M.ID })
	switch {
	case !consumable && updated:
		c.updateDone(txn)
		reply(map[string]bool{"finished": true}, nil)
		return
	case !consumable:
		reply(nil, errors.New(tr.T("No such purchase of this app to finish")))
		return
	}
	user, base, err := c.storeAccount()
	if err != nil {
		reply(nil, err)
		return
	}
	c.storeCall(user, base, "", "POST", "/v1/store/finish", nil, licence.FinishRequest{Transaction: txn}, nil, func(_ *storeWho, err error) {
		if err != nil {
			reply(nil, err)
			return
		}
		st := c.buyState()
		st.Receipts = slices.DeleteFunc(st.Receipts, func(raw string) bool {
			rc, err := v.Receipt([]byte(raw))
			return err == nil && rc.Transaction == txn
		})
		c.updateDone(txn)
		reply(map[string]bool{"finished": true}, nil)
	})
}

// updateDone: the app finished txn, whose update is not sent again.
func (c *Core) updateDone(txn string) {
	st := c.buyState()
	st.Updates = slices.DeleteFunc(st.Updates, func(u buyUpdate) bool { return u.is(txn) })
	c.saveBuy()
}

// storeStateView is what the store app shows of the account's purchases;
// err is why the sync just failed.
func (c *Core) storeStateView(err error) ui.StoreState {
	st := c.buyState()
	out := ui.StoreState{Owned: []ui.StoreOwned{}, Problem: st.Problem}
	if err != nil {
		out.Problem = err.Error()
	}
	acct := c.karioAccount()
	if acct == nil {
		out.Problem = errNoKarioAccount().Error()
		return out
	}
	out.Account = maskAccount(acct.User)
	v, now := c.licenceVerifier(), c.storeNow()
	for _, o := range st.Open {
		if o.Account == acct.User {
			out.Open = append(out.Open, o.view())
		}
	}
	for _, a := range c.minor().Asks {
		if a.Account == acct.User {
			out.Open = append(out.Open, a.view())
		}
	}
	for _, o := range st.Lapsed {
		if o.Account == acct.User && now-o.Ended <= int64(lapsedShown/time.Second) {
			out.Lapsed = append(out.Lapsed, o.view())
		}
	}
	if st.Account != acct.User {
		return out
	}
	if st.Removed != 0 && err == nil {
		out.Problem = errPhoneRemoved().Error()
	}
	if g, err := v.Device([]byte(st.Grant)); err == nil {
		out.Grant, out.Until = st.Grant, g.Until
	}
	for _, raw := range st.Licences {
		l, err := v.Licence([]byte(raw))
		if err != nil || slices.Contains(st.Revoked, l.ID) {
			continue
		}
		refundable := (l.Kind == licence.KindApp || l.Kind == licence.KindNonConsumable) && now-l.Issued <= int64(licence.RefundWindow/time.Second)
		out.Owned = append(out.Owned, ui.StoreOwned{App: l.App, Product: l.Product, Kind: l.Kind, Transaction: l.Transaction,
			Purchased: l.Issued, Expires: l.Expires, Refundable: refundable, Licence: raw})
	}
	slices.SortFunc(out.Owned, func(a, b ui.StoreOwned) int {
		return cmp.Or(cmp.Compare(a.Purchased, b.Purchased), strings.Compare(a.App, b.App), strings.Compare(a.Product, b.Product))
	})
	for _, s := range st.Subs {
		out.Subscriptions = append(out.Subscriptions, ui.StoreSubscription{App: s.App, Product: s.Product, Title: cmp.Or(s.Title, s.Product),
			Original: s.Original, Transaction: s.Transaction, Price: s.Price, PeriodDays: s.Period, Expires: s.Expires, Renews: s.Renews,
			Grace: s.Grace, Failed: s.Failed, Cancelled: s.Cancelled, Ended: s.Ended, Rise: c.riseOf(s)})
	}
	return out
}

// storeRefund asks the store for a purchase's money back; refunded, a sync
// takes the licence back.
func (c *Core) storeRefund(args ui.StoreRefundArgs, reply func(any, error)) {
	user, base, err := c.storeAccount()
	if err != nil {
		reply(nil, err)
		return
	}
	var res ui.StoreRefundRes
	req := licence.RefundRequest{Transaction: args.Transaction, Reason: args.Reason}
	c.storeCall(user, base, "", "POST", "/v1/store/refunds", nil, req, &res, func(_ *storeWho, err error) {
		if err != nil {
			reply(nil, err)
			return
		}
		c.log.Printf("store: refund of %s: %s %s", args.Transaction, res.Status, res.Reason)
		if res.Status != licence.RefundDone {
			reply(res, nil)
			return
		}
		c.storeSync(func(error) { reply(res, nil) })
	})
}

// payCodeOverlay is the system's payment page: the code the paying phone
// scans, drawn by the system and masked in screenshots; until is when the
// order expires, as the clock shows it.
type payCodeOverlay struct {
	name   string
	total  int64
	code   string
	until  string
	cancel func()
	// leaving: Back was pressed, the store is asked about the payment
	// once more.
	leaving bool
	// ended: why the store let the order go, said in place of the code;
	// Back then calls leave, once.
	ended string
	leave func()
}

// line is the page's line naming what is paid for, and its FrameQuote.
func (o *payCodeOverlay) line() (string, FrameQuote) {
	return quoted(func(q func(string) string) string {
		return tr.T("Pay %s for “%s”", licence.Yuan(o.total), q(promptLine(o.name, promptName)))
	})
}

// says is the system's own word on paying, and on Back; once the order
// ended, why.
func (o *payCodeOverlay) says() string {
	if o.ended != "" {
		return o.ended
	}
	return tr.T("Scan the code with the phone that pays; this page closes once it is paid, and Back leaves the order open until %s", o.until)
}

func (o *payCodeOverlay) key(c *Core, k Key) {
	switch {
	case k.Name != KeyEsc:
	case o.ended != "":
		if leave := o.leave; leave != nil {
			o.leave = nil
			leave()
		}
	case !o.leaving:
		o.leaving = true
		o.cancel()
	}
}

func (o *payCodeOverlay) frame(c *Core) *FrameOverlay {
	line, q := o.line()
	f := &FrameOverlay{Kind: "scan", Title: tr.T("Payment · System"), Lines: []string{line}, Quotes: []FrameQuote{q},
		Footer: []string{o.says(), tr.T("Back leave")}, Phase: -1}
	if o.ended != "" {
		return f
	}
	if o.leaving {
		f.Lines = append(f.Lines, tr.T("Checking the payment…"))
	}
	if k := codeOf(codeQR + ":" + o.code); k != nil {
		f.Image = k.frame(true)
	}
	return f
}

func (o *payCodeOverlay) render(c *Core, can *cv.Canvas) {
	W, H := c.cfg.W, c.cfg.H
	bs := st(colFG, colTrustBG)
	can.Box(0, 1, W, H-1, st(colTrusted, colTrustBG), true)
	can.Text(2, 2, tr.T("■ Payment · System"), bold(st(colTrusted, colTrustBG)), W-4)
	line, q := o.line()
	rows := append(quoteLines(line, q, W-6), cv.Wrap(o.says(), W-6)...)
	if o.leaving && o.ended == "" {
		rows = append(rows, cv.Wrap(tr.T("Checking the payment…"), W-6)...)
	}
	y := 4
	for _, l := range rows {
		can.Text(3, y, l, bs, W-6)
		y++
	}
	if k := codeOf(codeQR + ":" + o.code); k != nil && o.ended == "" {
		if q := k.canvas(W-6, true); y+1+q.H < H-2 {
			can.Blit((W-q.W)/2, y+1, q)
		}
	}
	can.Text(3, H-2, tr.T("Esc leave"), st(colDim, colTrustBG), W-6)
}
