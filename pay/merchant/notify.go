package merchant

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// A payment provider tells the merchant's server how an order went by a
// POST to the order's notify URL, signed as WeChat Pay API v3 signs its
// notifies, with Ed25519 in place of RSA: over the timestamp, a nonce and
// the body, each followed by a newline, in these headers. The provider
// signs every try anew; the merchant answers 2xx once it has the notify
// and drops a notify ID it already has.
const (
	HeaderTimestamp = "Kario-Pay-Timestamp"
	HeaderNonce     = "Kario-Pay-Nonce"
	HeaderSerial    = "Kario-Pay-Serial"
	HeaderSignature = "Kario-Pay-Signature"
)

// NotifySkew is how far a notify's timestamp may be from the merchant's
// clock.
const NotifySkew = 5 * time.Minute

// Events of a notify.
const (
	EventPaid     = "TRANSACTION.SUCCESS"
	EventRefunded = "REFUND.SUCCESS"
)

// Notify is a notify's body: which order, and what happened to it. A
// provider may send more fields; they are not read here.
type Notify struct {
	// ID is the same on every try of one notify.
	ID            string `json:"id"`
	Event         string `json:"event"`
	Mchid         string `json:"mchid"`
	OutTradeNo    string `json:"out_trade_no"`
	PrepayID      string `json:"prepay_id"`
	TransactionID string `json:"transaction_id,omitempty"`
	// Amount is the order's, Refunded what has gone back so far (cents).
	Amount   int64 `json:"amount"`
	Refunded int64 `json:"refunded,omitempty"`
	// At is when it happened (Unix seconds).
	At int64 `json:"at,omitempty"`
}

var std64 = base64.StdEncoding

// NotifyMessage is the text a notify's signature is over.
func NotifyMessage(ts int64, nonce string, body []byte) []byte {
	return fmt.Appendf(nil, "%d\n%s\n%s\n", ts, nonce, body)
}

// SignNotify sets the headers that sign body as the provider's key at now
// (the provider's side; and a merchant's tests).
func SignNotify(h http.Header, key ed25519.PrivateKey, now time.Time, body []byte) {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	nonce, ts := hex.EncodeToString(b), now.Unix()
	h.Set(HeaderTimestamp, strconv.FormatInt(ts, 10))
	h.Set(HeaderNonce, nonce)
	h.Set(HeaderSerial, Serial(key.Public().(ed25519.PublicKey)))
	h.Set(HeaderSignature, std64.EncodeToString(ed25519.Sign(key, NotifyMessage(ts, nonce, body))))
}

// VerifyNotify is the merchant's check of a notify: signed by the
// provider's key pub, over this body, within NotifySkew of now. It returns
// the body read as a Notify.
func VerifyNotify(pub ed25519.PublicKey, h http.Header, body []byte, now time.Time) (Notify, error) {
	if len(pub) != ed25519.PublicKeySize || h.Get(HeaderSerial) != Serial(pub) {
		return Notify{}, fmt.Errorf("signed by key %q, not the provider's", h.Get(HeaderSerial))
	}
	ts, err := strconv.ParseInt(h.Get(HeaderTimestamp), 10, 64)
	if d := now.Sub(time.Unix(ts, 0)); err != nil || d >= NotifySkew || d <= -NotifySkew {
		return Notify{}, fmt.Errorf("timestamp %q is not within %v of now", h.Get(HeaderTimestamp), NotifySkew)
	}
	sig, err := std64.DecodeString(h.Get(HeaderSignature))
	if err != nil || !ed25519.Verify(pub, NotifyMessage(ts, h.Get(HeaderNonce), body), sig) {
		return Notify{}, errors.New("the notify's signature does not verify")
	}
	var n Notify
	if err := json.Unmarshal(body, &n); err != nil {
		return Notify{}, fmt.Errorf("the notify is not JSON: %v", err)
	}
	return n, nil
}
