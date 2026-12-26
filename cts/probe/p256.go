package main

import (
	"encoding/asn1"
	"encoding/base64"
	"errors"
	"math/big"
	"strings"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/ui"
)

// p256Check: the app's P-256 key (SHA-256 digests, r||s signatures,
// 22-developer-api.md §4.1) signs, and the proof verifies on its chain to
// the root: the device's P-256 key, which the Ed25519 root certifies; the
// same signature in DER does not. The device's P-256 attestation verifies,
// and its copy of the level is the certificate's. An algorithm named
// "P-256" is refused. level is where the P-256 device certificate says
// the device key lives (ui.Security*): software, or tee once the TEE
// backend keeps that key in the TA (31-lock-and-biometrics.md §12.7).
func p256Check(app caller, root *keystore.Roots, id string) (level string, err error) {
	const alias, payload, nonce = "cts-p256", "CTS|1", "cts-p256"
	var p ui.KeyProof
	if err := app.Call(ui.CapKeySign, ui.SignArgs{Key: alias, Alg: keystore.AlgP256, Payload: payload}, &p); err != nil {
		return "", err
	}
	if p.Alg != keystore.AlgP256 {
		return "", errors.New(tr.T("%s with alg p256 answered with algorithm %q", ui.CapKeySign, p.Alg))
	}
	if err := keystore.VerifySign(root, &p, id, alias, payload); err != nil {
		return "", err
	}
	asDER := p
	asDER.Sig = derSig(p.Sig)
	if keystore.VerifySign(root, &asDER, id, alias, payload) == nil {
		return "", errors.New(tr.T("the same signature in DER verified too"))
	}
	var a ui.Attestation
	if err := app.Call(ui.CapAttest, ui.AttestArgs{Nonce: nonce, Alg: keystore.AlgP256}, &a); err != nil {
		return "", err
	}
	v := keystore.Judge(root, &a, id, nonce)
	switch {
	case a.Alg != keystore.AlgP256:
		return "", errors.New(tr.T("%s with alg p256 answered with algorithm %q", ui.CapAttest, a.Alg))
	case v.Integrity == keystore.IntegrityNone:
		return "", errors.New(tr.T("%s: the attestation does not verify: %s", keystore.AlgP256, strings.Join(v.Reasons, "; ")))
	case a.Security != v.Security:
		return v.Security, errors.New(tr.T("the attestation says the device key is %s, its certificate %s", a.Security, v.Security))
	}
	const unknown = "P-256"
	if app.Call(ui.CapKeySign, ui.SignArgs{Key: alias, Alg: unknown, Payload: payload}, nil) == nil {
		return v.Security, errors.New(tr.T("%s with the algorithm name %q was not refused", ui.CapKeySign, unknown))
	}
	if app.Call(ui.CapAttest, ui.AttestArgs{Nonce: nonce, Alg: unknown}, nil) == nil {
		return v.Security, errors.New(tr.T("%s with the algorithm name %q was not refused", ui.CapAttest, unknown))
	}
	return v.Security, nil
}

// derSig is an r||s signature (base64) as ASN.1 DER, the form OpenSSL and
// Go's ecdsa.SignASN1 give.
func derSig(sig string) string {
	raw, _ := base64.StdEncoding.DecodeString(sig)
	half := len(raw) / 2
	der, _ := asn1.Marshal(struct{ R, S *big.Int }{new(big.Int).SetBytes(raw[:half]), new(big.Int).SetBytes(raw[half:])})
	return base64.StdEncoding.EncodeToString(der)
}
