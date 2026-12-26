// Package pay is Kario's open payment interface (22-developer-api.md
// §4.10), the platform's side of wx.requestPayment and my.tradePay. A
// merchant's server makes an order at its payment provider and signs it
// (package merchant); its app hands the order string to the system
// (intent.invoke "pay" with a Request; sdk.App.RequestPayment); the system
// checks that the order names that app and hands it to the default payment
// app, which verifies the merchant's signature (merchant.VerifyOrder),
// shows the order as signed and has the user confirm in the system's
// trusted UI; the app that asked hears a Result. A Result is a hint, as
// the mainstream SDKs' are: the merchant delivers once its server has the
// provider's signed notify (merchant.VerifyNotify) or a query says paid.
//
// This package has no cryptography, so the SDK every app links carries
// none for it.
package pay

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Scheme starts an order string: "kpay1.<order>.<signature>", the order's
// JSON and the merchant's Ed25519 signature of "kpay1.<order>", both
// base64url without padding.
const Scheme = "kpay1"

// Action is the intent a payment is asked by: an order (a Request), or an
// app's own {to, amount, memo} as before orders.
const Action = "pay"

// MaxOrder is the longest order string taken.
const MaxOrder = 2048

// MaxAmount is the largest amount an order may be for, in cents.
const MaxAmount = 100_000_000_00

// sigSize is an Ed25519 signature's.
const sigSize = 64

// Order is what the merchant's server signs. Amounts are in cents.
type Order struct {
	// Mchid is the merchant's id at the payment provider.
	Mchid string `json:"mchid"`
	// Merchant is the name the payment app shows the user.
	Merchant string `json:"merchant"`
	// App is who may hand the order over: the merchant's app id,
	// "<host>/<mini-program>" for a mini-program (the identity its keys
	// have, 22-developer-api.md §4.1), or an H5 cashier's origin
	// ("https://shop.example.com", LinkOrder). The system refuses the
	// order from any other caller.
	App string `json:"app"`
	// PrepayID is the provider's id of the order its server made.
	PrepayID string `json:"prepay_id"`
	// OutTradeNo is the merchant's own order number.
	OutTradeNo  string `json:"out_trade_no"`
	Amount      int64  `json:"amount"`
	Currency    string `json:"currency"`
	Description string `json:"description,omitempty"`
	// Timestamp is when the merchant signed (Unix seconds), Expire when the
	// order can no longer be paid.
	Timestamp int64  `json:"timestamp"`
	Nonce     string `json:"nonce"`
	Expire    int64  `json:"expire"`
	// Serial names the key that signed (merchant.Serial), so a merchant can
	// change keys.
	Serial string `json:"serial"`
}

var (
	// ErrFormat: the text is not an order string, or one of its fields is
	// out of bounds.
	ErrFormat = errors.New("not a valid order")
	// ErrSignature: the order was changed after its merchant signed it, or
	// another key signed it.
	ErrSignature = errors.New("the merchant's signature does not verify")
)

// B64 is how an order string encodes its parts.
var B64 = base64.RawURLEncoding.Strict()

// token says whether s is 1 to n bytes of ASCII letters, digits and extra.
func token(s string, n int, extra string) bool {
	if s == "" || len(s) > n {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !('a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9' || strings.IndexByte(extra, b) >= 0) {
			return false
		}
	}
	return true
}

// shown says whether s is text a payment app may show: at most n
// characters, no control or format characters (a right-to-left override
// would turn the name around).
func shown(s string, n int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= n && !strings.ContainsFunc(s, hidden)
}

func hidden(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }

// identity says whether s is an app id, "app/mini-program" or an https
// origin.
func identity(s string) bool {
	if host, ok := strings.CutPrefix(s, "https://"); ok {
		return webHost(host)
	}
	app, origin, hosted := strings.Cut(s, "/")
	if !token(app, 64, "._-") || !token(app[:1], 1, "") {
		return false
	}
	return !hosted || origin != "" && !strings.Contains(origin, "/") && shown(origin, 64)
}

// webHost says whether s is a domain name in lower case, with a port or
// without, as a web page's origin has it.
func webHost(s string) bool {
	host, port, hasPort := strings.Cut(s, ":")
	if n, err := strconv.Atoi(port); hasPort && (err != nil || n < 1 || n > 65535 || port != strconv.Itoa(n)) {
		return false
	}
	if !token(host, 253, ".-") || host != strings.ToLower(host) || !strings.Contains(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
	}
	return true
}

func upperHex(s string) bool {
	return len(s) == 16 && !strings.ContainsFunc(s, func(r rune) bool { return !('0' <= r && r <= '9' || 'A' <= r && r <= 'F') })
}

// Check is the bounds every field of a signed order keeps.
func (o Order) Check() error {
	switch {
	case !token(o.Mchid, 32, "_-"):
		return errors.New("mchid: 1 to 32 letters, digits, - or _")
	case o.Merchant == "" || !shown(o.Merchant, 64):
		return errors.New("merchant: 1 to 64 characters, none a control character")
	case !identity(o.App):
		return errors.New("app: an app id, app id/mini-program, or https://<domain>")
	case !token(o.PrepayID, 64, "_-"):
		return errors.New("prepay_id: 1 to 64 letters, digits, - or _")
	case !token(o.OutTradeNo, 64, "_-|*"):
		return errors.New("out_trade_no: 1 to 64 letters, digits, _ - | or *")
	case o.Amount <= 0 || o.Amount > MaxAmount:
		return fmt.Errorf("amount: 1 to %d cents", int64(MaxAmount))
	case len(o.Currency) != 3 || strings.ContainsFunc(o.Currency, func(r rune) bool { return r < 'A' || r > 'Z' }):
		return errors.New("currency: three capital letters (CNY)")
	case !shown(o.Description, 127):
		return errors.New("description: at most 127 characters, none a control character")
	case o.Timestamp <= 0 || o.Expire <= o.Timestamp:
		return errors.New("timestamp and expire: Unix seconds, expire after timestamp")
	case !token(o.Nonce, 32, ""):
		return errors.New("nonce: 1 to 32 letters or digits")
	case !upperHex(o.Serial):
		return errors.New("serial: 16 hexadecimal digits (merchant.Serial)")
	}
	return nil
}

// ParseOrder reads an order string without checking its signature: what
// the system looks at before the handover. A payment app pays only what
// merchant.VerifyOrder returns.
func ParseOrder(s string) (Order, error) {
	if len(s) > MaxOrder {
		return Order{}, fmt.Errorf("%w: longer than %d bytes", ErrFormat, MaxOrder)
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 || parts[0] != Scheme {
		return Order{}, fmt.Errorf("%w: not %s.<order>.<signature>", ErrFormat, Scheme)
	}
	raw, err := B64.DecodeString(parts[1])
	if err != nil {
		return Order{}, fmt.Errorf("%w: the order is not base64url", ErrFormat)
	}
	if sig, err := B64.DecodeString(parts[2]); err != nil || len(sig) != sigSize {
		return Order{}, fmt.Errorf("%w: the signature is not 64 bytes of base64url", ErrFormat)
	}
	var o Order
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&o); err != nil || dec.More() {
		return Order{}, fmt.Errorf("%w: the order is not one JSON object", ErrFormat)
	}
	if err := o.Check(); err != nil {
		return Order{}, fmt.Errorf("%w: %v", ErrFormat, err)
	}
	return o, nil
}

// Expired says whether o can no longer be paid at now.
func (o Order) Expired(now time.Time) bool { return !now.Before(time.Unix(o.Expire, 0)) }

// LinkOrder is the order string a payment link carries, in its query's
// "order": "examplepay:pay?order=kpay1…" or
// "https://pay.example.com/kpay?order=kpay1…", a link the payment app
// declared (22-developer-api.md §1.1). An H5 cashier, a merchant's web
// page, goes to it; the system offers the payment app and, once the user
// chose it, opens it with the link and the page's origin, which must be
// the order's App. ok is false for a link without one order string.
func LinkOrder(link string) (string, bool) {
	u, err := url.Parse(link)
	if err != nil || len(link) > MaxOrder+256 {
		return "", false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q["order"]) != 1 || !strings.HasPrefix(q.Get("order"), Scheme+".") {
		return "", false
	}
	return q.Get("order"), true
}

// Request is intent.invoke "pay"'s payload for an order. The system hands
// the payment app exactly this: nothing else the caller put beside the
// order reaches it.
type Request struct {
	Order string `json:"order"`
}

// Requested is the order a "pay" payload asks for, and the payload the
// payment app gets: ok false for a payload without one (an app's own
// {to, amount, memo}), err for an order that does not parse.
func Requested(payload string) (o Order, normal string, ok bool, err error) {
	var r struct {
		Order *string `json:"order"`
	}
	if json.Unmarshal([]byte(payload), &r) != nil || r.Order == nil {
		return Order{}, "", false, nil
	}
	if o, err = ParseOrder(*r.Order); err != nil {
		return Order{}, "", true, err
	}
	raw, _ := json.Marshal(Request{Order: *r.Order})
	return o, string(raw), true, nil
}

// How a payment ended, as the app that asked hears it.
const (
	StatusPaid      = "paid"
	StatusCancelled = "cancelled"
	StatusFailed    = "failed"
)

// TrustNotify is every Result's Trust: the result is a hint, and the
// merchant's server decides by the provider's notify or a query.
const TrustNotify = "notify"

// Reasons the system gives when the payment app did not answer: it was
// still at it after five minutes, or it ended. It may have paid all the
// same.
const (
	ReasonTimeout = "timeout"
	ReasonEnded   = "ended"
)

// maxReason bounds the payment app's reason.
const maxReason = 200

// Result is what the app that asked for an order hears, the JSON of
// intent.invoke's result (ui.IntentRes's Result). The order numbers are
// the order's, not the payment app's say; App is the payment app.
type Result struct {
	Status     string `json:"status"`
	OutTradeNo string `json:"out_trade_no"`
	PrepayID   string `json:"prepay_id"`
	App        string `json:"app,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Trust      string `json:"trust"`
}

// Answer is the payment app's intent.reply result for an order; its ok is
// true for paid only.
type Answer struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// Result is o's Result with status, from payment app app.
func (o Order) Result(app, status, reason string) Result {
	return Result{Status: status, OutTradeNo: o.OutTradeNo, PrepayID: o.PrepayID, App: app, Reason: reason, Trust: TrustNotify}
}

// Answered is o's Result for payment app app's intent.reply (ok, and its
// result, an Answer): paid only with ok, cancelled only when it says so,
// failed otherwise.
func (o Order) Answered(app string, ok bool, reply string) Result {
	var a Answer
	_ = json.Unmarshal([]byte(reply), &a)
	status := StatusFailed
	switch {
	case ok && (a.Status == "" || a.Status == StatusPaid):
		status = StatusPaid
	case !ok && a.Status == StatusCancelled:
		status = StatusCancelled
	}
	reason := strings.Map(func(r rune) rune {
		if hidden(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(a.Reason, ""))
	if r := []rune(reason); len(r) > maxReason {
		reason = string(r[:maxReason])
	}
	return o.Result(app, status, reason)
}

// ParseResult reads intent.invoke's result for an order.
func ParseResult(s string) (Result, error) {
	var r Result
	if err := json.Unmarshal([]byte(s), &r); err != nil || r.Status == "" {
		return Result{}, fmt.Errorf("not a payment result: %q", s)
	}
	return r, nil
}
