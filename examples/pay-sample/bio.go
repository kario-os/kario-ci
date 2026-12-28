package main

import "github.com/kario-os/kario/ui"

// bioKey is the key a fingerprint confirms payments with. The system
// offers the fingerprint when the user turned it on for payments, makes
// this key when the payment PIN confirms, and voids it when the
// fingerprints or the payment PIN change (the PIN then confirms and makes
// it again); the server takes a proof from either key, the certificate
// saying which.
const bioKey = "pay-bio"

// payKey is the key the server expects the proof from.
func payKey(p *ui.KeyProof) string {
	if p.KeyAlias == bioKey && p.Bio {
		return bioKey
	}
	return "pay"
}

func howConfirmed(p *ui.KeyProof) string {
	if p.Bio {
		return tr.T("Confirmed with a fingerprint")
	}
	return tr.T("Confirmed with the payment PIN")
}

// keyStore says where the phone keeps the key that signed, as the key
// service reports it, unsigned. The device certificate's level (the
// security of keystore.Judge's verdict) is the device key's alone, and no
// certificate states where an app key is, so a real wallet's server cannot
// verify that a fingerprint payment's key is in a TEE.
func keyStore(security string) string {
	if security == ui.SecurityTEE {
		return tr.T("Key kept in the phone's TEE")
	}
	return tr.T("Key kept by the system's key service: this phone has no TEE")
}
