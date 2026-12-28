package licence

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/i18n"
)

// The store's purchase API between the phone's system and the store
// (docs/07 §8): the phone names the account with the account service's
// assertion in HeaderAssertion (the record, base64) and itself with a
// keystore attestation in HeaderDevice (base64 JSON, the nonce
// DeviceNonce's), and what it is called in HeaderDeviceName
// (percent-encoded, shown in the account's list of phones). A paid app's
// package comes with HeaderLicence and HeaderGrant, and HeaderDevice
// signing that request (the nonce RequestNonce's) with the device key the
// grant names. At a sync the phone gives in HeaderPush its push token on
// the system channel StoreIdentity, which the store's Push goes to, and in
// HeaderSeen the price notices it showed its user (their IDs, separated by
// commas), which its statement's nonce signs (SeenNonce).
// HeaderAccount, the account's name as the phone says it, is what only a
// simulated store takes (appstore.HeaderAccounts).
const (
	HeaderAssertion  = "X-Kario-Assertion"
	HeaderAccount    = "X-Kario-Account"
	HeaderDevice     = "X-Kario-Device"
	HeaderDeviceName = "X-Kario-Device-Name"
	HeaderLicence    = "X-Kario-Licence"
	HeaderGrant      = "X-Kario-Grant"
	HeaderPush       = "X-Kario-Push"
	HeaderSeen       = "X-Kario-Seen"
)

// StoreIdentity and PurchaseKey are the keystore identity and key the
// system signs a purchase with, once the user confirmed it on the system's
// page with the payment password.
const (
	StoreIdentity = "system.store"
	PurchaseKey   = "purchase"
)

// The rules on what a store refunds by itself and what a minor buys.
const (
	RefundWindow    = 48 * time.Hour
	RefundsPerYear  = 5
	UnfinishedDays  = 3
	MinorOrderLimit = 5000
	MinorDayLimit   = 10000
	// NonceWindow is how far from the store's clock a device's statement
	// may be.
	NonceWindow = 5 * time.Minute
)

// A subscription the store renews by itself is charged again at the end
// of each period. A charge the payment institution refuses is tried again
// every RenewRetry, and meanwhile the subscription stays in force for its
// Grace after the period's end; then it expires.
const (
	RenewGrace = 3 * 24 * time.Hour
	RenewRetry = 24 * time.Hour
)

// Grace is how long a subscription of periodDays stays in force after its
// period ends while the store renews it: RenewGrace, at most a period.
func Grace(periodDays int) time.Duration {
	return min(RenewGrace, time.Duration(max(periodDays, 1))*24*time.Hour)
}

// PriceNoticeDelay: a subscription whose price rose renews at the new price
// only from its first renewal this long after the store's notice of the
// rise reached one of the subscriber's phones; until then, at the old.
const PriceNoticeDelay = 7 * 24 * time.Hour

const devicePrefix = "kario-store/1:"

// DeviceNonce is the nonce of the attestation a phone names itself with
// at t (no "|": keystore.CheckAttest).
func DeviceNonce(t time.Time, random string) string {
	return fmt.Sprintf("%s%d:%s", devicePrefix, t.Unix(), random)
}

// SeenNonce is the DeviceNonce of a sync's statement at t that signs the
// price notices seen (HeaderSeen) too: their digest after random (no ".").
func SeenNonce(t time.Time, random string, seen []string) string {
	if len(seen) == 0 {
		return DeviceNonce(t, random)
	}
	return DeviceNonce(t, random+"."+seenDigest(strings.Join(seen, ",")))
}

// Seen is the price notices a sync's HeaderSeen (header) acknowledges when
// its statement's nonce signs them (SeenNonce); none otherwise.
func Seen(nonce, header string) []string {
	rest, ok := strings.CutPrefix(nonce, devicePrefix)
	_, random, _ := strings.Cut(rest, ":")
	_, digest, signed := strings.Cut(random, ".")
	if !ok || !signed || header == "" || digest != seenDigest(header) {
		return nil
	}
	ids := strings.Split(header, ",")
	if len(ids) > MaxPriceNotices || slices.ContainsFunc(ids, func(id string) bool { return !token(id, 64) }) {
		return nil
	}
	return ids
}

func seenDigest(header string) string {
	sum := sha256.Sum256([]byte("kario-store-seen/1\n" + header))
	return hex.EncodeToString(sum[:16])
}

// NonceTime is when a DeviceNonce was made, 0 for none.
func NonceTime(nonce string) int64 {
	rest, ok := strings.CutPrefix(nonce, devicePrefix)
	if !ok {
		return 0
	}
	t, _, _ := strings.Cut(rest, ":")
	var n int64
	if _, err := fmt.Sscan(t, &n); err != nil {
		return 0
	}
	return n
}

// MaxDeviceNonce is the longest DeviceNonce the store takes, which its
// answer to a sync echoes (Sync.Nonce).
const MaxDeviceNonce = 128

const requestPrefix = "kario-store-req/1:"

// RequestNonce is the nonce of the attestation a phone signs one request
// with: method and path (the URL's, without its query) at t. The store
// takes each once, within NonceWindow of its clock.
func RequestNonce(t time.Time, method, path, random string) string {
	sum := sha256.Sum256([]byte(method + " " + path))
	return fmt.Sprintf("%s%d:%s:%s", requestPrefix, t.Unix(), random, hex.EncodeToString(sum[:16]))
}

// RequestTime is when the RequestNonce nonce for method and path was made;
// an error for a nonce of another request or none.
func RequestTime(nonce, method, path string) (int64, error) {
	f := strings.Split(strings.TrimPrefix(nonce, requestPrefix), ":")
	if !strings.HasPrefix(nonce, requestPrefix) || len(f) != 3 || !token(f[1], 32) {
		return 0, errors.New("not a request's signature")
	}
	t, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil || t <= 0 || RequestNonce(time.Unix(t, 0), method, path, f[1]) != nonce {
		return 0, errors.New("the signature is another request's")
	}
	return t, nil
}

// Product is what the store sells: an app (ID "") or one of its in-app
// products, at Price fen; a subscription's runs Period days a purchase.
// An in-app product's Title and Description are in the app's own language
// (its manifest's "lang"), Locales the same in other languages.
// Renews: the store renews the subscription by itself once the buyer
// agrees on the purchase page; only the store's list says it, a
// developer does not set it.
type Product struct {
	App         string                 `json:"app"`
	ID          string                 `json:"id"`
	Kind        string                 `json:"kind"`
	Title       string                 `json:"title,omitempty"`
	Description string                 `json:"description,omitempty"`
	Price       int64                  `json:"price"`
	Period      int                    `json:"period_days,omitempty"`
	Renews      bool                   `json:"renews,omitempty"`
	Locales     map[string]ProductText `json:"locales,omitempty"`
}

// ProductText is a product's title and description in one language.
type ProductText struct {
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

// The longest price, in fen; a product's title, in bytes (the purchase
// page's line); its description, in characters (a manifest's,
// i18n.DefaultAppTextRules).
const (
	MaxPrice              = 100000_00
	MaxProductTitle       = 64
	MaxProductDescription = 200
)

// Check is the rule for a product a developer sets.
func (p Product) Check() error {
	switch {
	case !token(p.App, 128):
		return errors.New("a product names its app")
	case p.Price < 0 || p.Price > MaxPrice:
		return errors.New("a price is 0 to 100000 yuan, in fen")
	}
	if err := checkProductText(p.Title, p.Description); err != nil {
		return err
	}
	for _, l := range slices.Sorted(maps.Keys(p.Locales)) {
		t := p.Locales[l]
		switch err := checkProductText(t.Title, t.Description); {
		case !slices.ContainsFunc(i18n.Languages(), func(o i18n.Language) bool { return o.ID == l }):
			return fmt.Errorf("locales: %q is not a language the system offers", l)
		case err != nil:
			return fmt.Errorf("locales.%s: %w", l, err)
		case t == (ProductText{}):
			return fmt.Errorf("locales.%s: no title or description", l)
		}
	}
	titled := strings.TrimSpace(p.Title) != ""
	switch p.Kind {
	case KindApp:
		if p.ID != "" || p.Period != 0 || p.Description != "" || len(p.Locales) > 0 {
			return errors.New("the app itself has no product ID, period, description or translations: its manifest has its name and description")
		}
	case KindNonConsumable, KindConsumable:
		if CheckProduct(p.ID) != nil || p.Period != 0 || !titled {
			return errors.New("an in-app product has an ID, a title and no period")
		}
	case KindSubscription:
		if CheckProduct(p.ID) != nil || p.Period < 1 || p.Period > 366 || !titled {
			return errors.New("a subscription has an ID, a title and a period of 1 to 366 days")
		}
	default:
		return fmt.Errorf("kind %q: app, nonconsumable, consumable or subscription", p.Kind)
	}
	return nil
}

func checkProductText(title, description string) error {
	switch {
	case len(title) > MaxProductTitle:
		return fmt.Errorf("a product's title is up to %d bytes", MaxProductTitle)
	case !i18n.OneLine(title):
		return errors.New("a product's title is one line of text")
	case utf8.RuneCountInString(description) > MaxProductDescription:
		return fmt.Errorf("a product's description is up to %d characters", MaxProductDescription)
	case !i18n.OneLine(description):
		return errors.New("a product's description is one line of text")
	}
	return nil
}

// In is the product with its title and description in lang, the first of
// lang's fallback chain that has them (i18n.PickText), base being the
// language its own are in (the app manifest's "lang").
func (p Product) In(lang, base string) Product {
	locales := make(map[string]i18n.AppText, len(p.Locales))
	for l, t := range p.Locales {
		locales[l] = i18n.AppText{Name: t.Title, Description: t.Description}
	}
	p.Title = i18n.PickText(lang, base, locales, p.Title, func(t i18n.AppText) string { return t.Name })
	p.Description = i18n.PickText(lang, base, locales, p.Description, func(t i18n.AppText) string { return t.Description })
	p.Locales = nil
	return p
}

// Same is whether p and q sell the same thing at the same price: the
// same kind, price, period and text.
func (p Product) Same(q Product) bool {
	return p.App == q.App && p.ID == q.ID && p.Kind == q.Kind && p.Title == q.Title && p.Description == q.Description &&
		p.Price == q.Price && p.Period == q.Period && maps.Equal(p.Locales, q.Locales)
}

// ProductsAnswer is the store's answer to a developer setting an app's
// products: the list as it took it, the products it took off sale (their
// IDs; "" the app's own price), what its review warns of, the
// subscriptions whose price went up, and, during an agreement's
// transition, that the developer has not accepted it yet.
type ProductsAnswer struct {
	Products []Product        `json:"products"`
	Removed  []string         `json:"removed,omitempty"`
	Warnings []ProductProblem `json:"warnings,omitempty"`
	Raised   []PriceRaise     `json:"raised,omitempty"`
	Warning  string           `json:"warning,omitempty"`
}

// PriceRaise is a subscription whose price a period, or a day, went up:
// the store keeps a notice for each account with one in force
// (Subscribers).
type PriceRaise struct {
	Product     string `json:"product"`
	Old         int64  `json:"old"`
	New         int64  `json:"new"`
	OldPeriod   int    `json:"old_period_days"`
	NewPeriod   int    `json:"new_period_days"`
	Subscribers int    `json:"subscribers"`
}

// ProductsRefusal is the store's answer (422) refusing a developer's
// products: Error sums up Problems, each a thing its review found.
type ProductsRefusal struct {
	Error    string           `json:"error"`
	Problems []ProductProblem `json:"problems"`
}

// ProductProblem is one: of the product Product (its ID; Kind app, the
// app's own price), its field Field ("title", "locales.en.title",
// "price"...; "" the product as a whole), and why.
type ProductProblem struct {
	Product string `json:"product"`
	Kind    string `json:"kind,omitempty"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

func (p ProductProblem) String() string {
	who := p.Product
	if p.Kind == KindApp {
		who = "the app's price"
	}
	if p.Field != "" {
		who += " (" + p.Field + ")"
	}
	return who + ": " + p.Message
}

// Statement is the order the user confirms on the system's purchase page:
// Account is the Kario account as the phone knows it, Price the total in
// fen. Renew: the page said the subscription renews by itself until the
// user cancels it, which the user agreed to (a store from before it
// refuses the field, so a phone sends it only to a store whose products
// say Renews). The phone signs StatementPrefix + its JSON with the
// purchase key.
type Statement struct {
	Account  string `json:"account"`
	App      string `json:"app"`
	Product  string `json:"product,omitempty"`
	Quantity int    `json:"quantity"`
	Ref      string `json:"ref,omitempty"`
	Price    int64  `json:"price"`
	Nonce    string `json:"nonce"`
	Time     int64  `json:"time"`
	Minor    bool   `json:"minor,omitempty"`
	Renew    bool   `json:"renew,omitempty"`
}

const StatementPrefix = "kario-purchase/1\n"

// Payload is what the device signs.
func (s Statement) Payload() string {
	raw, _ := json.Marshal(s)
	return StatementPrefix + string(raw)
}

// ParseStatement reads a payload as Payload made it.
func ParseStatement(payload string) (*Statement, error) {
	body, ok := strings.CutPrefix(payload, StatementPrefix)
	if !ok || len(body) > 4096 {
		return nil, errors.New("not a purchase statement")
	}
	var s Statement
	dec := json.NewDecoder(strings.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("purchase statement: %w", err)
	}
	if len(bytes.TrimSpace([]byte(body[dec.InputOffset():]))) > 0 {
		return nil, errors.New("purchase statement: data after it")
	}
	switch {
	case s.Account == "" || len(s.Account) > 254 || !token(s.App, 128) || !token(s.Nonce, 64) || s.Time <= 0:
		return nil, errors.New("purchase statement: bad account, app, nonce or time")
	case s.Product != "" && CheckProduct(s.Product) != nil, CheckRef(s.Ref) != nil:
		return nil, errors.New("purchase statement: bad product or reference")
	case s.Quantity < 1 || s.Quantity > MaxQuantity || s.Price < 0:
		return nil, errors.New("purchase statement: bad quantity or price")
	case s.Renew && (s.Product == "" || s.Quantity != 1):
		return nil, errors.New("purchase statement: only a subscription renews")
	}
	return &s, nil
}

// OrderRequest buys what Statement says: Proof is the keystore's signature
// (ui.KeyProof) over Prompt, what the page showed, and the statement.
type OrderRequest struct {
	Statement string          `json:"statement"`
	Prompt    string          `json:"prompt"`
	Proof     json.RawMessage `json:"proof"`
}

// An order's status: OrderExpired is one closed unpaid for its time.
const (
	OrderPending = "pending"
	OrderPaid    = "paid"
	OrderClosed  = "closed"
	OrderExpired = "expired"
)

// Why the store let an order go (Order.Why): OrderWhyRenewed, the
// subscription it bought had renewed by itself first, and nothing was
// taken; OrderWhyRenewedRefunded, the same, its payment given back.
const (
	OrderWhyRenewed         = "renewed"
	OrderWhyRenewedRefunded = "renewed_refunded"
)

// Order is a purchase under way or done: PayCode is what the payer's
// phone scans until Expires; a paid one brings its records. Why: one
// closed or expired that the store let go, why ("" for any other).
type Order struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	App     string `json:"app"`
	Product string `json:"product,omitempty"`
	Price   int64  `json:"price"`
	PayCode string `json:"pay_code,omitempty"`
	Expires int64  `json:"expires"`
	Licence string `json:"licence,omitempty"`
	Receipt string `json:"receipt,omitempty"`
	Grant   string `json:"grant,omitempty"`
	Why     string `json:"why,omitempty"`
}

// SyncResponse is what a phone gets at a sync: the store's signed answer
// and the records that carry the rest of its lists (Sync.More), its grant,
// the account's licences, and the receipts of its in-app purchases still
// in force (products kept, subscriptions running, consumables not yet
// finished). A phone taken off the account's phones gets the answer alone
// (Sync.Removed).
type SyncResponse struct {
	Sync     string   `json:"sync"`
	More     []string `json:"more,omitempty"`
	Grant    string   `json:"grant"`
	Licences []string `json:"licences"`
	Receipts []string `json:"receipts"`
}

// What a DeviceChange does to the account's phones.
const (
	DeviceRemove = "remove"
	DeviceAdd    = "add"
)

// DeviceChange takes a phone off the account's phones, or puts the phone
// that signs it back on (one taken off, which its syncs no longer add),
// as the user confirmed it on the system's page with the payment
// password: the phone signs DeviceChangePrefix + its JSON with the
// purchase key, as a Statement.
type DeviceChange struct {
	Account string `json:"account"`
	Device  string `json:"device"`
	Action  string `json:"action"`
	Nonce   string `json:"nonce"`
	Time    int64  `json:"time"`
}

const DeviceChangePrefix = "kario-store-devices/1\n"

// Payload is what the device signs.
func (d DeviceChange) Payload() string {
	raw, _ := json.Marshal(d)
	return DeviceChangePrefix + string(raw)
}

// ParseDeviceChange reads a payload as Payload made it.
func ParseDeviceChange(payload string) (*DeviceChange, error) {
	body, ok := strings.CutPrefix(payload, DeviceChangePrefix)
	if !ok || len(body) > 4096 {
		return nil, errors.New("not a change of the account's phones")
	}
	var d DeviceChange
	dec := json.NewDecoder(strings.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("change of the phones: %w", err)
	}
	if len(bytes.TrimSpace([]byte(body[dec.InputOffset():]))) > 0 {
		return nil, errors.New("change of the phones: data after it")
	}
	switch {
	case d.Account == "" || len(d.Account) > 254 || !token(d.Device, 128) || !token(d.Nonce, 64) || d.Time <= 0:
		return nil, errors.New("change of the phones: bad account, phone, nonce or time")
	case d.Action != DeviceRemove && d.Action != DeviceAdd:
		return nil, fmt.Errorf("change of the phones: action %q", d.Action)
	}
	return &d, nil
}

// DeviceChangeRequest is a DeviceChange (Change, its payload), what the
// page showed and the keystore's signature over both (ui.KeyProof).
type DeviceChangeRequest struct {
	Change string          `json:"change"`
	Prompt string          `json:"prompt"`
	Proof  json.RawMessage `json:"proof"`
}

// AccountDevice is one of the account's phones: its keystore device ID,
// the name it gave, when it was added and when it last synced.
type AccountDevice struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Added int64  `json:"added"`
	Seen  int64  `json:"seen"`
}

// DeviceList is the account's phones (at most Max); Removed: the phone
// that asks was taken off them and its syncs do not add it back.
type DeviceList struct {
	Devices []AccountDevice `json:"devices"`
	Max     int             `json:"max"`
	Removed bool            `json:"removed,omitempty"`
}

// MaxDeviceName is the longest name a phone gives itself.
const MaxDeviceName = 64

// RefundRequest asks for a purchase's money back.
type RefundRequest struct {
	Transaction string `json:"transaction"`
	Reason      string `json:"reason,omitempty"`
}

// A refund's outcome: done by the rules, or left to the store's staff.
const (
	RefundDone   = "refunded"
	RefundReview = "review"
)

// FinishRequest says the app delivered a consumable.
type FinishRequest struct {
	Transaction string `json:"transaction"`
}

// RenewalRequest turns off the renewal of the account's subscription whose
// first transaction is Original (Renew false: it ends with the period
// paid), or on again before it ended. The answer is the subscription
// (Subscription, not signed: the phone syncs for the signed one).
type RenewalRequest struct {
	Original string `json:"original"`
	Renew    bool   `json:"renew"`
}

// TransactionMsg is what a developer signs to look a transaction up.
func TransactionMsg(name string, t int64, transaction string) string {
	return fmt.Sprintf("phone-iap/1|%s|%d|%s", name, t, transaction)
}

// NoticesMsg is what a developer signs to read their notices.
func NoticesMsg(name string, t int64) string {
	return fmt.Sprintf("phone-iap-notices/1|%s|%d", name, t)
}

// ProductsMsg is what a developer signs to set an app's products to the
// request's body, by its SHA-256: the same headers set no other list.
func ProductsMsg(name string, t int64, app string, body []byte) string {
	sum := sha256.Sum256(body)
	return fmt.Sprintf("phone-products/2|%s|%d|%s|%s", name, t, app, hex.EncodeToString(sum[:]))
}

// NoticeURLMsg is what a developer signs to set where the store posts an
// app's notices to what the request's body says, by its SHA-256, as
// ProductsMsg.
func NoticeURLMsg(name string, t int64, app string, body []byte) string {
	sum := sha256.Sum256(body)
	return fmt.Sprintf("phone-notice-url/1|%s|%d|%s|%s", name, t, app, hex.EncodeToString(sum[:]))
}

// NoticeURLReadMsg is what a developer signs to read where the store
// posts an app's notices.
func NoticeURLReadMsg(name string, t int64, app string) string {
	return fmt.Sprintf("phone-notice-url-read/1|%s|%d|%s", name, t, app)
}

// NoticeURL is where the store posts App's notices ("" nowhere).
type NoticeURL struct {
	App string `json:"app"`
	URL string `json:"url"`
}

// NoticeLog is a page of a developer's notices (GET /v1/iap/notices):
// those after the sequence number asked for, and Next, the one to ask
// after them.
type NoticeLog struct {
	Notices []LoggedNotice `json:"notices"`
	Next    int64          `json:"next"`
}

// LoggedNotice is a notice in the log, its record and its delivery to the
// app's notice URL: Status pending (tried next at Retry), delivered (at
// Delivered) or failed (given up), "" for one made while the app had no
// URL; Error why the last try failed.
type LoggedNotice struct {
	Seq       int64  `json:"seq"`
	Notice    string `json:"notice"`
	App       string `json:"app,omitempty"`
	Status    string `json:"status,omitempty"`
	Tries     int    `json:"tries,omitempty"`
	Retry     int64  `json:"retry,omitempty"`
	Delivered int64  `json:"delivered,omitempty"`
	Error     string `json:"error,omitempty"`
}

// MaxNoticeURL is the longest notice URL a store takes.
const MaxNoticeURL = 2048

// CheckNoticeURL is the rule for an app's notice URL: https with a host,
// no user information or fragment.
func CheckNoticeURL(s string) error {
	u, err := url.Parse(s)
	switch {
	case err != nil || len(s) > MaxNoticeURL || strings.ContainsAny(s, " \t"):
		return fmt.Errorf("a notice URL is an https URL of up to %d bytes", MaxNoticeURL)
	case u.Scheme != "https" || u.Hostname() == "" || u.Opaque != "":
		return errors.New("a notice URL is https, with a host")
	case u.User != nil || u.Fragment != "":
		return errors.New("a notice URL has no user information or fragment")
	}
	return nil
}

// ProductsListMsg is what a developer signs to read an app's products as
// the store keeps them, before the app is in the catalogue too.
func ProductsListMsg(name string, t int64, app string) string {
	return fmt.Sprintf("phone-products-list/1|%s|%d|%s", name, t, app)
}
