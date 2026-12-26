// Package licence holds the store's signed records of what an account
// bought (docs/07 §8): the licence for a paid app or an in-app product
// (kario-licence/1), the grant that puts an account's purchases on one of
// its phones (kario-store-device/1), the receipt of an in-app purchase
// that the app's own server checks too (kario-receipt/1), the answer to a
// phone's sync (kario-licence-sync/1), the notices to developers
// (kario-store-notice/1) and the push that has an account's phones sync
// (kario-store-push/1). The store's root key certifies a licence key for at
// most 90 days (kario-licence-key/1); the licence key signs the records and
// each carries its certificate, so a phone or a developer's server checks
// one against the store's root alone, offline.
//
// The account service vouches for the buyer the same way: its root
// certifies an assertion key for at most 90 days (kario-account-key/1),
// which signs that an account is signed in on a phone, for one store and
// at most ten minutes (kario-account-assert/1). A store takes the account
// from that, never from what the request says.
//
// A record is a JSON object {format, body, key, sig, cert}: body is the
// record's own JSON as a string, signed as format + "\n" + body, so a
// record that goes through other JSON tools (an app's, a server's) keeps
// its signature as long as the string is kept.
package licence

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kario-os/kario/keyset"
)

const (
	FormatKey        = "kario-licence-key/1"
	FormatLicence    = "kario-licence/1"
	FormatDevice     = "kario-store-device/1"
	FormatReceipt    = "kario-receipt/1"
	FormatSync       = "kario-licence-sync/1"
	FormatNotice     = "kario-store-notice/1"
	FormatPush       = "kario-store-push/1"
	FormatAccountKey = "kario-account-key/1"
	FormatAssertion  = "kario-account-assert/1"
)

// What is bought: the app itself, or an in-app product that is kept,
// used up, or paid for by the period.
const (
	KindApp           = "app"
	KindNonConsumable = "nonconsumable"
	KindConsumable    = "consumable"
	KindSubscription  = "subscription"
)

// A receipt's environment: real money, or the store's simulated payments.
const (
	Production = "production"
	Sandbox    = "sandbox"
)

// What a notice tells the developer. Of a subscription: RenewFailed, the
// renewal at the end of its period failed (it stays in force for its
// grace while the store tries again); Cancelled and Resumed, the user
// turned its renewal off or on again.
const (
	NoticePurchased   = "purchased"
	NoticeRenewed     = "renewed"
	NoticeRenewFailed = "renew_failed"
	NoticeCancelled   = "cancelled"
	NoticeResumed     = "resumed"
	NoticeExpired     = "expired"
	NoticeRefunded    = "refunded"
	NoticeRevoked     = "revoked"
)

const (
	// MaxRecord is the longest record read, as it comes and as Go
	// (json.Marshal) writes it again.
	MaxRecord = 64 << 10
	// MaxKeyWindow is the longest a licence key's certificate runs.
	MaxKeyWindow = 90 * 24 * time.Hour
	// MaxDevices is how many phones an account's purchases are on.
	MaxDevices = 5
	// GrantDays is how long a phone's grant runs: each sync renews it, and
	// a phone offline for longer asks to connect once.
	GrantDays = 180
	// MaxRef is the longest reference a developer puts on a purchase.
	MaxRef = 64
	// MaxQuantity is the most of a consumable bought at once.
	MaxQuantity = 99
	// Currency is the only one prices are in; prices are in fen.
	Currency = "CNY"
	// MaxAssertion is the longest an account service's assertion holds.
	MaxAssertion = 10 * time.Minute
	// MaxAudience is the longest store's origin (Origin) an assertion
	// names: https, a host name as long as DNS has one (253 bytes and the
	// dot after it) and a port.
	MaxAudience = len("https://") + 254 + len(":65535")
)

var b64 = base64.StdEncoding

// Record is a signed record as it travels: the body is the record's own
// JSON, signed with the licence key Key (keyset.ID) as Format + "\n" +
// Body; Cert is that key's certificate, a FormatKey record the store's
// root key signed (with no Cert of its own). An assertion's is a
// FormatAccountKey record its account service's root signed.
type Record struct {
	Format string  `json:"format"`
	Body   string  `json:"body"`
	Key    string  `json:"key"`
	Sig    string  `json:"sig"`
	Cert   *Record `json:"cert,omitempty"`
}

func (r *Record) message() []byte { return []byte(r.Format + "\n" + r.Body) }

// KeyCert is a licence key's certificate: the store and the times between
// which what the key signs counts. An assertion key's names its account
// service (Service) instead of a store.
type KeyCert struct {
	Store     string `json:"store,omitempty"`
	Service   string `json:"service,omitempty"`
	Pub       string `json:"pub"`
	NotBefore int64  `json:"not_before"`
	NotAfter  int64  `json:"not_after"`
}

// Licence says an account owns an app or an in-app product kept or
// subscribed to; a subscription's runs until Expires, one the store
// renews by itself until Grace when the renewal is late or fails. Store
// is the store whose root certified the key (not in the body).
type Licence struct {
	ID          string `json:"id"`
	Account     string `json:"account"`
	App         string `json:"app"`
	Product     string `json:"product,omitempty"`
	Kind        string `json:"kind"`
	Transaction string `json:"transaction"`
	Family      bool   `json:"family,omitempty"`
	Issued      int64  `json:"issued"`
	Expires     int64  `json:"expires,omitempty"`
	Grace       int64  `json:"grace,omitempty"`
	Store       string `json:"-"`
}

// Device grants one phone (its keystore device ID and key) the account's
// purchases until Until.
type Device struct {
	Account   string `json:"account"`
	Device    string `json:"device"`
	DeviceKey string `json:"device_key"`
	Issued    int64  `json:"issued"`
	Until     int64  `json:"until"`
	Store     string `json:"-"`
}

// Receipt is an in-app purchase as the app and its server see it: User is
// the buyer as this developer knows them (the same for all their apps, no
// one else's), Ref the developer's own reference, Price the total in fen.
// Original is the first transaction of a subscription, which each renewal
// keeps. A subscription's period ends at Expires; Grace, when the store
// renews it by itself, is until when it stays in force while that renewal
// is late or fails (Until).
type Receipt struct {
	Transaction string `json:"transaction"`
	Original    string `json:"original"`
	App         string `json:"app"`
	Product     string `json:"product"`
	Kind        string `json:"kind"`
	Quantity    int    `json:"quantity"`
	User        string `json:"user"`
	Ref         string `json:"ref,omitempty"`
	Purchased   int64  `json:"purchased"`
	Expires     int64  `json:"expires,omitempty"`
	Grace       int64  `json:"grace,omitempty"`
	Price       int64  `json:"price"`
	Currency    string `json:"currency"`
	Environment string `json:"environment"`
	Store       string `json:"-"`
}

// Until is when a subscription's receipt stops counting by itself: the
// end of its grace when the store renews it, else of its period. The
// store's later word (a sync's Subscription, a transaction looked up)
// counts over it: the user may have cancelled since.
func (r *Receipt) Until() int64 { return max(r.Expires, r.Grace) }

// Sync is the store's answer to a phone's sync: the licences it took back
// (refunds, revocations) and its time, which the phone's clock is not let
// run behind, nor the next answer it takes (an older one, replayed, would
// undo a refund). Removed: when the phone was taken off the account's
// phones, which takes its grant back (the answer then brings none).
// Seq is the account's latest Push.Seq, which the answer covers. Nonce is
// that of the phone's statement the answer is to (DeviceNonce), so a
// phone takes no answer to another of its requests; a store from before
// it sends none. Subscriptions are where the account's subscriptions
// stand, those that ended in the last month too; Prices the rises of
// their prices not paid yet that the store told the account of. Lists
// that do not fit in one record (MaxRecord) go on in More records after
// it (SyncResponse.More), their Part 1 to More, each the same answer's
// (account, device, time, Seq and Nonce) with the rest of Revoked,
// Subscriptions and Prices (SyncAnswer).
type Sync struct {
	Account       string         `json:"account"`
	Device        string         `json:"device"`
	Issued        int64          `json:"issued"`
	Revoked       []string       `json:"revoked,omitempty"`
	Removed       int64          `json:"removed,omitempty"`
	Seq           int64          `json:"seq,omitempty"`
	Nonce         string         `json:"nonce,omitempty"`
	Subscriptions []Subscription `json:"subscriptions,omitempty"`
	Prices        []PriceNotice  `json:"price_notices,omitempty"`
	More          int            `json:"more,omitempty"`
	Part          int            `json:"part,omitempty"`
	Store         string         `json:"-"`
}

// MaxSyncRecords is the most records one answer to a sync is signed in.
const MaxSyncRecords = 8

// Subscription is where one of the account's subscriptions stands: Original
// is its first transaction, Transaction its latest period's, which ends at
// Expires; Title, Price (fen) and Period (days) are what its next period
// is. Renews: the store renews it then (the payment institution holds the
// buyer's agreement, the user did not cancel, the product is still sold
// for that period; a higher price only from a PriceNotice's From); it
// stays in force until Grace while that renewal
// fails, the first failure at Failed. Cancelled: when the user turned the
// renewal off, which they may turn on again until it ends; Ended: when it
// expired or was refunded.
type Subscription struct {
	Original    string `json:"original"`
	Transaction string `json:"transaction"`
	App         string `json:"app"`
	Product     string `json:"product"`
	Title       string `json:"title,omitempty"`
	Price       int64  `json:"price"`
	Period      int    `json:"period_days"`
	Expires     int64  `json:"expires"`
	Renews      bool   `json:"renews,omitempty"`
	Grace       int64  `json:"grace,omitempty"`
	Failed      int64  `json:"failed,omitempty"`
	Cancelled   int64  `json:"cancelled,omitempty"`
	Ended       int64  `json:"ended,omitempty"`
}

// MaxSubscriptions is the most one record of a sync's answer lists.
const MaxSubscriptions = 100

// PriceNotice tells the account that the price of its subscription
// Original (App's Product, Title) goes up from Old fen for OldPeriod days,
// what it pays now, to New for NewPeriod: from From, its first renewal
// PriceNoticeDelay after the notice reached one of the account's phones
// (Seen; 0: none yet, From then as if one had now), or its next period
// for one the store does not renew by itself. At: when the developer
// raised it. ID is the notice's own, which a phone that showed it
// acknowledges at its next sync (HeaderSeen).
type PriceNotice struct {
	ID        string `json:"id"`
	Original  string `json:"original"`
	App       string `json:"app"`
	Product   string `json:"product"`
	Title     string `json:"title,omitempty"`
	Old       int64  `json:"old"`
	New       int64  `json:"new"`
	OldPeriod int    `json:"old_period_days"`
	NewPeriod int    `json:"new_period_days"`
	From      int64  `json:"from"`
	At        int64  `json:"at"`
	Seen      int64  `json:"seen,omitempty"`
}

// MaxPriceNotices is the most a sync's answer brings (the rest come once
// these are seen) and a phone acknowledges at once.
const MaxPriceNotices = 20

// Push has an account's phones sync now, after a purchase, a refund or a
// revocation: Seq counts the account's changes, so a phone skips a push
// its last sync covered. It says nothing else, as it goes through the push
// gateway; nor does it carry a time, so a retired key's push is refused
// whenever it was signed.
type Push struct {
	T     string `json:"t"`
	Seq   int64  `json:"seq"`
	Store string `json:"-"`
}

// PushSync is the one thing a Push says.
const PushSync = "sync"

// Notice tells a developer's server what happened to a purchase of one of
// its apps (Type), which the store posts to the app's notice URL and keeps
// in the developer's log. ID is the notice's own, the same at every try:
// the store posts a notice at least once. Kind is what was bought (an
// app's has no Product); User the buyer as the receipts name them, never
// the account; Expires a subscription's end.
type Notice struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	App         string `json:"app"`
	Product     string `json:"product,omitempty"`
	Kind        string `json:"kind"`
	Transaction string `json:"transaction"`
	Original    string `json:"original,omitempty"`
	User        string `json:"user"`
	Expires     int64  `json:"expires,omitempty"`
	Time        int64  `json:"time"`
	Environment string `json:"environment"`
	Store       string `json:"-"`
}

// Assertion is the account service vouching that Account (its own ID of
// the account; Name the login the phone signed in with) is signed in on
// the phone Device (its keystore device ID), for the store whose origin
// is Audience, from Issued until Expires (at most MaxAssertion). Nonce
// makes each one unique. Service is the account service whose root
// certified the key (not in the body).
type Assertion struct {
	Account  string `json:"account"`
	Name     string `json:"name"`
	Device   string `json:"device"`
	Audience string `json:"audience"`
	Issued   int64  `json:"issued"`
	Expires  int64  `json:"expires"`
	Nonce    string `json:"nonce"`
	Service  string `json:"-"`
}

var (
	ErrUntrusted        = errors.New("signed for a store this phone does not trust")
	ErrUntrustedService = errors.New("signed by an account service this store does not trust")
	ErrRetired          = errors.New("signed with a licence key the store took back")
)

// keyFormat is the certificate a record of format carries: an account
// service's for an assertion, a store's for the others.
func keyFormat(format string) string {
	if format == FormatAssertion {
		return FormatAccountKey
	}
	return FormatKey
}

// Parse reads a record without checking its signatures. A record is
// UTF-8: the decoder reads other bytes as U+FFFD, a body other than the
// one in the record. json.Marshal writes <, > and & as \u003c and the like,
// six bytes each, so a record also stays within MaxRecord written again:
// what Parse reads, it reads again.
func Parse(raw []byte) (*Record, error) {
	if len(raw) > MaxRecord {
		return nil, errors.New("record too long")
	}
	if !utf8.Valid(raw) {
		return nil, errors.New("not a record: not UTF-8")
	}
	var r Record
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("not a record: %w", err)
	}
	if len(bytes.TrimSpace(raw[dec.InputOffset():])) > 0 {
		return nil, errors.New("not a record: data after it")
	}
	if err := r.check(); err != nil {
		return nil, err
	}
	switch {
	case r.Format == FormatKey || r.Format == FormatAccountKey:
		return nil, errors.New("a key certificate is no record of its own")
	case r.Cert == nil:
		return nil, errors.New("no key certificate")
	case r.Cert.Format != keyFormat(r.Format) || r.Cert.Cert != nil:
		return nil, errors.New("bad key certificate")
	}
	if err := r.Cert.check(); err != nil {
		return nil, fmt.Errorf("key certificate: %w", err)
	}
	if again, _ := json.Marshal(&r); len(again) > MaxRecord {
		return nil, errors.New("record too long as Go writes it again")
	}
	return &r, nil
}

func (r *Record) check() error {
	switch r.Format {
	case FormatKey, FormatLicence, FormatDevice, FormatReceipt, FormatSync, FormatNotice, FormatPush, FormatAccountKey, FormatAssertion:
	default:
		return fmt.Errorf("unknown record format %q", r.Format)
	}
	if !strings.HasPrefix(r.Body, "{") || !json.Valid([]byte(r.Body)) {
		return errors.New("the body is not a JSON object")
	}
	if len(r.Key) != 16 || strings.Trim(r.Key, "0123456789abcdef") != "" {
		return errors.New("bad key ID")
	}
	if sig, err := b64.DecodeString(r.Sig); err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("bad signature")
	}
	return nil
}

// Verifier checks records against the stores' roots, and assertions
// against the account services'.
type Verifier struct {
	// Roots are the stores' root keys by store name (pkg.Roots).
	Roots map[string]keyset.Set
	// Accounts are the account services' root keys by service name.
	Accounts map[string]keyset.Set
	// Retired are the licence keys a store took back (one leaked, the
	// revocation list's pkg.RetiredKey) by ID, with the time (Unix) from
	// which what they signed counts no more. That is judged by the time
	// the record says it was signed, which whoever has the leaked key
	// writes as they like: a server that checks receipts offline needs a
	// time it trusts for a retired key's (docs/22 §4.13).
	Retired map[string]int64
}

// open checks raw's chain, a record of format, and decodes its body into
// body; at reads the time the body says it was signed, which the key's
// certificate must cover (nil: a record without one). It returns the
// store (an assertion's account service).
func (v Verifier) open(raw []byte, format string, body any, at func() int64) (string, error) {
	r, err := Parse(raw)
	if err != nil {
		return "", err
	}
	if r.Format != format {
		return "", fmt.Errorf("a %s record, not %s", r.Format, format)
	}
	var kc KeyCert
	if err := json.Unmarshal([]byte(r.Cert.Body), &kc); err != nil {
		return "", fmt.Errorf("key certificate: %w", err)
	}
	roots, issuer, other, untrusted := v.Roots, kc.Store, kc.Service, ErrUntrusted
	if r.Cert.Format == FormatAccountKey {
		roots, issuer, other, untrusted = v.Accounts, kc.Service, kc.Store, ErrUntrustedService
	}
	keys, ok := roots[issuer]
	if !ok || issuer == "" || other != "" {
		return "", fmt.Errorf("%w (%q)", untrusted, issuer)
	}
	sig, _ := b64.DecodeString(r.Cert.Sig)
	if err := keys.Verify(r.Cert.Key, r.Cert.message(), sig); err != nil {
		return "", fmt.Errorf("key certificate: %w", err)
	}
	pub, err := b64.DecodeString(kc.Pub)
	switch {
	case err != nil || len(pub) != ed25519.PublicKeySize:
		return "", errors.New("key certificate: bad key")
	case keyset.ID(pub) != r.Key:
		return "", errors.New("signed with another key than its certificate's")
	case kc.NotAfter <= kc.NotBefore || kc.NotAfter-kc.NotBefore > int64(MaxKeyWindow/time.Second):
		return "", errors.New("key certificate: not a window of up to 90 days")
	}
	sig, _ = b64.DecodeString(r.Sig)
	if !ed25519.Verify(pub, r.message(), sig) {
		return "", keyset.ErrSignature
	}
	if err := json.Unmarshal([]byte(r.Body), body); err != nil {
		return "", fmt.Errorf("%s: %w", format, err)
	}
	retired, ok := v.Retired[r.Key]
	if at == nil {
		if ok {
			return "", ErrRetired
		}
		return issuer, nil
	}
	switch t := at(); {
	case t < kc.NotBefore || t > kc.NotAfter:
		return "", errors.New("signed outside its key's window")
	case ok && t >= retired:
		return "", ErrRetired
	}
	return issuer, nil
}

// Licence checks raw as a licence.
func (v Verifier) Licence(raw []byte) (*Licence, error) {
	var l Licence
	store, err := v.open(raw, FormatLicence, &l, func() int64 { return l.Issued })
	if err != nil {
		return nil, err
	}
	if err := l.check(); err != nil {
		return nil, err
	}
	l.Store = store
	return &l, nil
}

// Device checks raw as a phone's grant.
func (v Verifier) Device(raw []byte) (*Device, error) {
	var d Device
	store, err := v.open(raw, FormatDevice, &d, func() int64 { return d.Issued })
	if err != nil {
		return nil, err
	}
	if err := d.check(); err != nil {
		return nil, err
	}
	d.Store = store
	return &d, nil
}

// Receipt checks raw as a receipt: what a developer's server calls on the
// receipt its app sent, with the store's root keys (docs/22).
func (v Verifier) Receipt(raw []byte) (*Receipt, error) {
	var rc Receipt
	store, err := v.open(raw, FormatReceipt, &rc, func() int64 { return rc.Purchased })
	if err != nil {
		return nil, err
	}
	if err := rc.check(); err != nil {
		return nil, err
	}
	rc.Store = store
	return &rc, nil
}

// Sync checks raw as the answer to a sync.
func (v Verifier) Sync(raw []byte) (*Sync, error) {
	var s Sync
	store, err := v.open(raw, FormatSync, &s, func() int64 { return s.Issued })
	if err != nil {
		return nil, err
	}
	if err := s.check(); err != nil {
		return nil, err
	}
	s.Store = store
	return &s, nil
}

// SyncAnswer checks res as the answer to a sync: its record and the More
// records after it, whose lists it adds to the first's.
func (v Verifier) SyncAnswer(res *SyncResponse) (*Sync, error) {
	s, err := v.Sync([]byte(res.Sync))
	switch {
	case err != nil:
		return nil, err
	case s.Part != 0:
		return nil, errors.New("sync: the rest of an answer, not its start")
	case len(res.More) != s.More:
		return nil, fmt.Errorf("sync: %d records after the answer, not %d", len(res.More), s.More)
	}
	for i, raw := range res.More {
		p, err := v.Sync([]byte(raw))
		if err != nil {
			return nil, fmt.Errorf("sync, record %d: %w", i+2, err)
		}
		if p.Part != i+1 || p.Account != s.Account || p.Device != s.Device || p.Store != s.Store || p.Issued != s.Issued ||
			p.Seq != s.Seq || p.Nonce != s.Nonce || p.Removed != s.Removed {
			return nil, fmt.Errorf("sync: record %d is not this answer's", i+2)
		}
		s.Revoked = append(s.Revoked, p.Revoked...)
		s.Subscriptions = append(s.Subscriptions, p.Subscriptions...)
		s.Prices = append(s.Prices, p.Prices...)
	}
	if len(s.Prices) > MaxPriceNotices {
		return nil, fmt.Errorf("sync: more than %d price notices", MaxPriceNotices)
	}
	return s, nil
}

// Notice checks raw as a notice.
func (v Verifier) Notice(raw []byte) (*Notice, error) {
	var n Notice
	store, err := v.open(raw, FormatNotice, &n, func() int64 { return n.Time })
	if err != nil {
		return nil, err
	}
	if err := n.check(); err != nil {
		return nil, err
	}
	n.Store = store
	return &n, nil
}

// Push checks raw as a push to sync.
func (v Verifier) Push(raw []byte) (*Push, error) {
	var p Push
	store, err := v.open(raw, FormatPush, &p, nil)
	if err != nil {
		return nil, err
	}
	if p.T != PushSync || p.Seq <= 0 {
		return nil, errors.New("push: not a sync with its sequence number")
	}
	p.Store = store
	return &p, nil
}

// Assertion checks raw as an account service's assertion against the
// account services' roots; whether it holds now (Current) and for whom
// (Audience, Device) is the store's to check.
func (v Verifier) Assertion(raw []byte) (*Assertion, error) {
	var a Assertion
	service, err := v.open(raw, FormatAssertion, &a, func() int64 { return a.Issued })
	if err != nil {
		return nil, err
	}
	if err := a.check(); err != nil {
		return nil, err
	}
	a.Service = service
	return &a, nil
}

// AssertSkew is how far apart the account service's clock and the store's
// may be.
const AssertSkew = time.Minute

// Current: the assertion holds at now, by a clock at most AssertSkew from
// the account service's.
func (a *Assertion) Current(now time.Time) error {
	skew := int64(AssertSkew / time.Second)
	switch {
	case now.Unix()+skew < a.Issued:
		return errors.New("the account's assertion is not valid yet: check the clocks")
	case now.Unix()-skew > a.Expires:
		return errors.New("the account's assertion has expired")
	}
	return nil
}

// Origin is the origin of the store at base, as an assertion names it:
// http or https, the host in lower case, the port unless it is the
// scheme's own; base's path is not part of it. The host is ASCII letters,
// digits and ._:- (an IP address, or a name: one in Unicode in its xn--
// form), and the origin at most MaxAudience bytes.
func Origin(base string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || !token(u.Hostname(), MaxAudience) || u.Opaque != "" || u.User != nil {
		return "", fmt.Errorf("%q is not a store's address", base)
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if u.Scheme == "https" && port == "443" || u.Scheme == "http" && port == "80" {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	origin := u.Scheme + "://" + host
	if len(origin) > MaxAudience {
		return "", fmt.Errorf("a store's origin is up to %d bytes, not %d", MaxAudience, len(origin))
	}
	return origin, nil
}

// token: 1 to max letters, digits and ._:- (IDs, accounts, products).
func token(s string, max int) bool {
	if s == "" || len(s) > max {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == ':' || c == '-') {
			return false
		}
	}
	return true
}

// CheckRef is the rule for a developer's reference: up to MaxRef bytes of
// text without control characters.
func CheckRef(ref string) error {
	if len(ref) > MaxRef || !utf8.ValidString(ref) || strings.IndexFunc(ref, unicode.IsControl) >= 0 {
		return fmt.Errorf("a reference is up to %d bytes of text", MaxRef)
	}
	return nil
}

// CheckProduct is the rule for an in-app product's ID.
func CheckProduct(id string) error {
	if !token(id, 64) {
		return errors.New("a product ID is 1 to 64 letters, digits and ._:-")
	}
	return nil
}

func (l *Licence) check() error {
	switch {
	case !token(l.ID, 64) || !token(l.Account, 64) || !token(l.App, 128) || !token(l.Transaction, 64):
		return errors.New("licence: bad ID, account, app or transaction")
	case l.Issued <= 0:
		return errors.New("licence: no time")
	}
	switch l.Kind {
	case KindApp:
		if l.Product != "" || l.Expires != 0 || l.Grace != 0 {
			return errors.New("licence: an app's has no product or end")
		}
	case KindNonConsumable:
		if CheckProduct(l.Product) != nil || l.Expires != 0 || l.Grace != 0 {
			return errors.New("licence: a product kept has an ID and no end")
		}
	case KindSubscription:
		if CheckProduct(l.Product) != nil || l.Expires <= l.Issued || l.Grace != 0 && l.Grace <= l.Expires {
			return errors.New("licence: a subscription has an ID and an end")
		}
	default:
		return fmt.Errorf("licence: kind %q", l.Kind)
	}
	return nil
}

func (d *Device) check() error {
	switch {
	case !token(d.Account, 64) || !token(d.Device, 128):
		return errors.New("grant: bad account or device")
	case d.DeviceKey == "" || len(d.DeviceKey) > 200:
		return errors.New("grant: bad device key")
	case d.Issued <= 0 || d.Until <= d.Issued || d.Until-d.Issued > (GrantDays+1)*86400:
		return fmt.Errorf("grant: not a time of up to %d days", GrantDays)
	}
	return nil
}

func (r *Receipt) check() error {
	switch {
	case !token(r.Transaction, 64) || !token(r.Original, 64) || !token(r.App, 128) || CheckProduct(r.Product) != nil || !token(r.User, 64):
		return errors.New("receipt: bad transaction, app, product or user")
	case CheckRef(r.Ref) != nil:
		return errors.New("receipt: bad reference")
	case r.Purchased <= 0 || r.Price < 0 || r.Currency != Currency:
		return errors.New("receipt: bad time or price")
	case r.Environment != Production && r.Environment != Sandbox:
		return fmt.Errorf("receipt: environment %q", r.Environment)
	}
	switch r.Kind {
	case KindConsumable:
		if r.Quantity < 1 || r.Quantity > MaxQuantity || r.Expires != 0 || r.Grace != 0 {
			return fmt.Errorf("receipt: a consumable's quantity is 1 to %d", MaxQuantity)
		}
	case KindNonConsumable:
		if r.Quantity != 1 || r.Expires != 0 || r.Grace != 0 {
			return errors.New("receipt: a product kept is bought once")
		}
	case KindSubscription:
		if r.Quantity != 1 || r.Expires <= r.Purchased || r.Grace != 0 && r.Grace <= r.Expires {
			return errors.New("receipt: a subscription has an end")
		}
	default:
		return fmt.Errorf("receipt: kind %q", r.Kind)
	}
	return nil
}

func (s *Sync) check() error {
	if !token(s.Account, 64) || !token(s.Device, 128) || s.Issued <= 0 {
		return errors.New("sync: bad account, device or time")
	}
	if len(s.Nonce) > MaxDeviceNonce {
		return fmt.Errorf("sync: a nonce is up to %d bytes", MaxDeviceNonce)
	}
	if s.More < 0 || s.Part < 0 || s.More >= MaxSyncRecords || s.Part >= MaxSyncRecords || s.More != 0 && s.Part != 0 {
		return fmt.Errorf("sync: an answer is up to %d records", MaxSyncRecords)
	}
	for _, id := range s.Revoked {
		if !token(id, 64) {
			return errors.New("sync: bad licence ID")
		}
	}
	if len(s.Subscriptions) > MaxSubscriptions {
		return fmt.Errorf("sync: more than %d subscriptions", MaxSubscriptions)
	}
	for i := range s.Subscriptions {
		if err := s.Subscriptions[i].check(); err != nil {
			return err
		}
	}
	if len(s.Prices) > MaxPriceNotices {
		return fmt.Errorf("sync: more than %d price notices", MaxPriceNotices)
	}
	for i := range s.Prices {
		if err := s.Prices[i].check(); err != nil {
			return err
		}
	}
	return nil
}

func (n *PriceNotice) check() error {
	switch {
	case !token(n.ID, 64) || !token(n.Original, 64) || !token(n.App, 128) || CheckProduct(n.Product) != nil:
		return errors.New("price notice: bad ID, subscription, app or product")
	case len(n.Title) > 64 || !utf8.ValidString(n.Title) || strings.IndexFunc(n.Title, unicode.IsControl) >= 0:
		return errors.New("price notice: a title is up to 64 bytes of one line")
	case n.Old < 0 || n.New < 0 || n.OldPeriod < 1 || n.OldPeriod > 366 || n.NewPeriod < 1 || n.NewPeriod > 366:
		return errors.New("price notice: bad price or period")
	case n.From <= 0 || n.At <= 0 || n.Seen < 0:
		return errors.New("price notice: bad times")
	}
	return nil
}

func (s *Subscription) check() error {
	switch {
	case !token(s.Original, 64) || !token(s.Transaction, 64) || !token(s.App, 128) || CheckProduct(s.Product) != nil:
		return errors.New("subscription: bad transaction, app or product")
	case len(s.Title) > 64 || !utf8.ValidString(s.Title) || strings.IndexFunc(s.Title, unicode.IsControl) >= 0:
		return errors.New("subscription: a title is up to 64 bytes of one line")
	case s.Expires <= 0 || s.Price < 0 || s.Period < 1 || s.Period > 366:
		return errors.New("subscription: bad end, price or period")
	case s.Renews != (s.Grace != 0) || s.Grace != 0 && s.Grace <= s.Expires:
		return errors.New("subscription: a grace is a renewing one's, after its end")
	case s.Failed < 0 || s.Cancelled < 0 || s.Ended < 0 || s.Ended != 0 && s.Renews:
		return errors.New("subscription: bad times")
	}
	return nil
}

func (a *Assertion) check() error {
	switch {
	case !token(a.Account, 64) || !token(a.Device, 128):
		return errors.New("assertion: bad account or device")
	case a.Name == "" || len(a.Name) > 254 || !utf8.ValidString(a.Name) || strings.IndexFunc(a.Name, unicode.IsControl) >= 0:
		return errors.New("assertion: bad account name")
	case len(a.Nonce) < 16 || !token(a.Nonce, 64):
		return errors.New("assertion: a nonce is 16 to 64 letters, digits and ._:-")
	case a.Issued <= 0 || a.Expires <= a.Issued || a.Expires-a.Issued > int64(MaxAssertion/time.Second):
		return errors.New("assertion: not a time of up to 10 minutes")
	case len(a.Audience) > MaxAudience:
		return fmt.Errorf("assertion: an audience is a store's origin of up to %d bytes", MaxAudience)
	}
	if o, err := Origin(a.Audience); err != nil || o != a.Audience {
		return fmt.Errorf("assertion: audience %q is not a store's origin", a.Audience)
	}
	return nil
}

var (
	noticeTypes = []string{NoticePurchased, NoticeRenewed, NoticeRenewFailed, NoticeCancelled, NoticeResumed, NoticeExpired, NoticeRefunded, NoticeRevoked}
	kinds       = []string{KindApp, KindNonConsumable, KindConsumable, KindSubscription}
)

func (n *Notice) check() error {
	switch {
	case !token(n.ID, 64) || !token(n.App, 128) || !token(n.Transaction, 64) || !token(n.User, 64):
		return errors.New("notice: bad ID, app, transaction or user")
	case !slices.Contains(kinds, n.Kind):
		return fmt.Errorf("notice: kind %q", n.Kind)
	case (n.Kind == KindApp) != (n.Product == ""), n.Product != "" && CheckProduct(n.Product) != nil, n.Original != "" && !token(n.Original, 64):
		return errors.New("notice: bad product or original")
	case !slices.Contains(noticeTypes, n.Type):
		return fmt.Errorf("notice: type %q", n.Type)
	case n.Time <= 0 || n.Expires < 0 || n.Environment != Production && n.Environment != Sandbox:
		return errors.New("notice: bad time or environment")
	}
	return nil
}

// Signer signs records with a licence key (an account service's
// assertions with its assertion key) and hands out its certificate with
// each.
type Signer struct {
	Key  crypto.Signer
	Cert *Record
}

// Certify is the store root's certificate for the licence key pub, valid
// from notBefore to notAfter (at most MaxKeyWindow).
func Certify(root crypto.Signer, store string, pub ed25519.PublicKey, notBefore, notAfter time.Time) (*Record, error) {
	if store == "" {
		return nil, errors.New("no store name")
	}
	return certify(root, FormatKey, KeyCert{Store: store}, pub, notBefore, notAfter)
}

// CertifyAccount is an account service root's certificate for the key pub
// it signs assertions with, valid from notBefore to notAfter (at most
// MaxKeyWindow).
func CertifyAccount(root crypto.Signer, service string, pub ed25519.PublicKey, notBefore, notAfter time.Time) (*Record, error) {
	if service == "" {
		return nil, errors.New("no account service name")
	}
	return certify(root, FormatAccountKey, KeyCert{Service: service}, pub, notBefore, notAfter)
}

func certify(root crypto.Signer, format string, kc KeyCert, pub ed25519.PublicKey, notBefore, notAfter time.Time) (*Record, error) {
	switch {
	case len(pub) != ed25519.PublicKeySize:
		return nil, errors.New("not an Ed25519 key")
	case !notAfter.After(notBefore) || notAfter.Sub(notBefore) > MaxKeyWindow:
		return nil, errors.New("a key is certified for up to 90 days")
	}
	kc.Pub, kc.NotBefore, kc.NotAfter = b64.EncodeToString(pub), notBefore.Unix(), notAfter.Unix()
	body, err := json.Marshal(kc)
	if err != nil {
		return nil, err
	}
	return sign(root, format, body, nil)
}

func sign(key crypto.Signer, format string, body []byte, cert *Record) (*Record, error) {
	r := &Record{Format: format, Body: string(body), Cert: cert}
	sig, id, err := keyset.Sign(key, r.message())
	if err != nil {
		return nil, err
	}
	r.Key, r.Sig = id, b64.EncodeToString(sig)
	return r, nil
}

// Window is when the signer's certificate lets it sign.
func (s *Signer) Window() (notBefore, notAfter time.Time, err error) {
	if s == nil || s.Key == nil || s.Cert == nil {
		return time.Time{}, time.Time{}, errors.New("no licence key")
	}
	var kc KeyCert
	if err := json.Unmarshal([]byte(s.Cert.Body), &kc); err != nil {
		return time.Time{}, time.Time{}, err
	}
	return time.Unix(kc.NotBefore, 0), time.Unix(kc.NotAfter, 0), nil
}

// Sign is body, signed at t, as a record of format: t must be in the
// certificate's window, and the record at most MaxRecord long, the most
// Parse reads (Size).
func (s *Signer) Sign(format string, body any, t time.Time) ([]byte, error) {
	from, until, err := s.Window()
	if err != nil {
		return nil, err
	}
	if t.Before(from) || t.After(until) {
		return nil, errors.New("the licence key's certificate does not cover now")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	r, err := sign(s.Key, format, raw, s.Cert)
	if err != nil {
		return nil, err
	}
	rec, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	if len(rec) > MaxRecord {
		return nil, fmt.Errorf("a %s record of %d bytes is over the %d a phone reads", format, len(rec), MaxRecord)
	}
	return rec, nil
}

// Size is how long body is as a record of format that s signs.
func (s *Signer) Size(format string, body any) (int, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	r := Record{Format: format, Body: string(raw), Key: keyset.ID(make(ed25519.PublicKey, ed25519.PublicKeySize)),
		Sig: b64.EncodeToString(make([]byte, ed25519.SignatureSize)), Cert: s.Cert}
	rec, err := json.Marshal(&r)
	return len(rec), err
}

// Yuan is a price in fen as the phone shows it: "¥6.00".
func Yuan(fen int64) string { return fmt.Sprintf("¥%d.%02d", fen/100, fen%100) }
