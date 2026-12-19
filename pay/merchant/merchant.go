// Package merchant is the signing side of Kario's payment interface
// (package pay, 22-developer-api.md §4.10): a merchant's server signs its
// orders with SignOrder and checks its provider's notifies with
// VerifyNotify; a payment app (or its server) checks an order with the key
// the merchant registered with it, VerifyOrder. Signatures are Ed25519;
// the wire forms follow WeChat Pay API v3's (serial numbers, a notify
// signed over its timestamp, nonce and body).
package merchant

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/kario-os/kario/pay"
)

// Serial names an Ed25519 public key: the first 8 bytes of its SHA-256, in
// upper-case hex.
func Serial(pub ed25519.PublicKey) string {
	h := sha256.Sum256(pub)
	return strings.ToUpper(hex.EncodeToString(h[:8]))
}

// SignOrder is the order string of o signed with the merchant's key: its
// Serial is the key's, an empty Currency CNY, an empty Nonce a random one.
func SignOrder(key ed25519.PrivateKey, o pay.Order) (string, error) {
	if len(key) != ed25519.PrivateKeySize {
		return "", errors.New("not an Ed25519 private key")
	}
	o.Serial = Serial(key.Public().(ed25519.PublicKey))
	if o.Currency == "" {
		o.Currency = "CNY"
	}
	if o.Nonce == "" {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		o.Nonce = hex.EncodeToString(b)
	}
	if err := o.Check(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(o)
	if err != nil {
		return "", err
	}
	body := pay.Scheme + "." + pay.B64.EncodeToString(raw)
	s := body + "." + pay.B64.EncodeToString(ed25519.Sign(key, []byte(body)))
	if len(s) > pay.MaxOrder {
		return "", fmt.Errorf("the order string is %d bytes, %d at most", len(s), pay.MaxOrder)
	}
	return s, nil
}

// VerifyOrder is the payment app's (or its server's) check of an order
// string against the key the merchant registered with it: the order as
// signed, or pay.ErrSignature.
func VerifyOrder(s string, pub ed25519.PublicKey) (pay.Order, error) {
	o, err := pay.ParseOrder(s)
	if err != nil {
		return pay.Order{}, err
	}
	if len(pub) != ed25519.PublicKeySize || o.Serial != Serial(pub) {
		return pay.Order{}, fmt.Errorf("%w: signed by key %s, not this merchant's", pay.ErrSignature, o.Serial)
	}
	i := strings.LastIndexByte(s, '.')
	sig, err := pay.B64.DecodeString(s[i+1:])
	if err != nil || !ed25519.Verify(pub, []byte(s[:i]), sig) {
		return pay.Order{}, pay.ErrSignature
	}
	return o, nil
}
