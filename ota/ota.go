// Package ota is the part of the system update protocol a phone and an
// update server share (25-system-update.md §0): what the server signs for
// latest.json and the system data it serves (holidays.go), how a phone
// signs its install report, and how it proves itself for a restricted
// bundle (§9).
package ota

import (
	"crypto"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/kario-os/kario/keyset"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/ui"
)

// OfferMessage is what an update server signs for latest.json: the time
// and the exact bytes it serves.
func OfferMessage(issued int64, body []byte) []byte {
	return append([]byte(fmt.Sprintf("kario-offer/1\n%d\n", issued)), body...)
}

// The headers a file the update server signs goes out with (latest.json
// over OfferMessage, system data over DataMessage): when it was signed,
// the Ed25519 signature (base64) and the ID of the key that made it
// (keyset.ID; none from a server before key IDs).
const (
	HeaderIssued    = "X-Offer-Issued"
	HeaderSignature = "X-Offer-Signature"
	HeaderKey       = "X-Offer-Key"
)

// SignHeaders signs msg, made for the time issued, with key (an
// ed25519.PrivateKey or a crypto.Signer holding one, an HSM's) into h.
func SignHeaders(h http.Header, key crypto.Signer, issued int64, msg []byte) error {
	sig, id, err := keyset.Sign(key, msg)
	if err != nil {
		return err
	}
	h.Set(HeaderIssued, strconv.FormatInt(issued, 10))
	h.Set(HeaderSignature, base64.StdEncoding.EncodeToString(sig))
	h.Set(HeaderKey, id)
	return nil
}

// VerifyHeaders checks the signature in h over msg of the time h gives,
// by the key of keys that h names (by any of them when h names none), and
// gives that time.
func VerifyHeaders(h http.Header, keys keyset.Set, msg func(issued int64) []byte) (int64, error) {
	issued, err := strconv.ParseInt(h.Get(HeaderIssued), 10, 64)
	if err != nil {
		return 0, errors.New("no signing time")
	}
	sig, err := base64.StdEncoding.DecodeString(h.Get(HeaderSignature))
	if err != nil {
		return 0, keyset.ErrSignature
	}
	return issued, keys.Verify(h.Get(HeaderKey), msg(issued), sig)
}

// HeaderTrusts is a request header: a phone that asks for latest.json or
// system data names in it the keys it trusts (their keyset.IDs, comma
// separated, in the order of its key file), so that a server rotating its
// key can sign for a phone that missed the image with the next key by an
// older key it still holds (11-platform-architecture.md §15.1).
const HeaderTrusts = "X-Offer-Trusts"

// MaxTrusts bounds the key IDs in HeaderTrusts; a server reads no more
// than maxTrustsLen bytes of it.
const (
	MaxTrusts    = 8
	maxTrustsLen = 256
)

// SetTrusts names the keys of keys (the first MaxTrusts) in h's
// HeaderTrusts, and removes it when keys has none.
func SetTrusts(h http.Header, keys keyset.Set) {
	ids := keyset.Set(nil).Add(keys...).IDs()
	if len(ids) == 0 {
		h.Del(HeaderTrusts)
		return
	}
	h.Set(HeaderTrusts, strings.Join(ids[:min(len(ids), MaxTrusts)], ","))
}

// Trusts are the key IDs h's HeaderTrusts names, in its order, each once,
// at most MaxTrusts: whatever is not a key ID, and whatever lies past its
// first maxTrustsLen bytes, is skipped, never an error. None from a phone
// without keys or from before the header.
func Trusts(h http.Header) []string {
	var ids []string
	left := maxTrustsLen
	for _, v := range h.Values(HeaderTrusts) {
		v = v[:min(len(v), left)]
		left -= len(v)
		for _, f := range strings.Split(v, ",") {
			if f = strings.TrimSpace(f); len(ids) < MaxTrusts && isKeyID(f) && !slices.Contains(ids, f) {
				ids = append(ids, f)
			}
		}
	}
	return ids
}

// isKeyID: keyset.ID's form, 8 bytes in lower-case hex.
func isKeyID(s string) bool {
	if len(s) != 16 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// ReportApp is the app an install report's attestation names; app IDs
// under "system." are not installable.
const ReportApp = "system.ota-report"

// Report is how an install went, as a phone posts it to /report. The
// rollout bucket is the only thing about the phone in the report itself;
// the attestation (the device's, for ReportApp, with ReportNonce) lets a
// server that holds the certifier's root count genuine phones, each once.
type Report struct {
	Version string `json:"version"`
	Outcome string `json:"outcome"`
	Bucket  int    `json:"bucket"`
	// Kind is "" for how the install went, KindDay for the report a day
	// after the new slot was marked good: Crashes counts the app crashes
	// since, so a rollout can also stop for a version that runs badly.
	Kind        string          `json:"kind,omitempty"`
	Crashes     int             `json:"crashes,omitempty"`
	Attestation *ui.Attestation `json:"attestation,omitempty"`
}

// KindDay is the report a day after an update.
const KindDay = "day"

const (
	OutcomeGood     = "good"
	OutcomeRollback = "rollback"
)

// ReportNonce binds an attestation to the report's fields.
func ReportNonce(r Report) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("kario-report/2\n%s\n%s\n%d\n%s\n%d", r.Version, r.Outcome, r.Bucket, r.Kind, r.Crashes)))
	return hex.EncodeToString(h[:])
}

// VerifyReport checks that a device under roots signed the report as it
// stands.
func VerifyReport(r Report, roots *keystore.Roots) error {
	if r.Attestation == nil {
		return errors.New("the report is not signed by the device")
	}
	return keystore.VerifyAttestation(roots, r.Attestation, ReportApp, ReportNonce(r))
}

// A restricted bundle (latest.json's "restricted": it carries closed
// third-party firmware) goes only with a download token for it, which a
// phone buys with its device attestation from the update server that
// serves the bundle: it POSTs an empty object to BundleChallengePath, the
// keystore attests for BundleApp over BundleNonce, it POSTs a
// BundleTokenRequest to BundleTokenPath, and sends the bundle's requests
// with "Authorization: Bearer <token>". The server answers 403 to a phone
// it does not serve the bundle to, and to a token it did not issue (one
// from before it restarted).
const (
	BundleChallengePath = "/v1/bundle/challenge"
	BundleTokenPath     = "/v1/bundle/token"
)

// BundleApp is the app a bundle token's attestation names; app IDs under
// "system." are not installable.
const BundleApp = "system.ota-bundle"

// BundleNonce binds the attestation to the server's challenge and the
// bundle's name.
func BundleNonce(challenge, bundle string) string {
	h := sha256.Sum256([]byte("kario-bundle/1\n" + challenge + "\n" + bundle))
	return hex.EncodeToString(h[:])
}

// BundleChallenge is good once, for ExpiresIn seconds.
type BundleChallenge struct {
	Challenge string `json:"challenge"`
	ExpiresIn int    `json:"expires_in"`
}

// BundleTokenRequest buys a token for Bundle with an attestation over
// BundleNonce(Challenge, Bundle).
type BundleTokenRequest struct {
	Bundle      string          `json:"bundle"`
	Challenge   string          `json:"challenge"`
	Attestation *ui.Attestation `json:"attestation"`
}

// BundleToken opens the one bundle for ExpiresIn seconds.
type BundleToken struct {
	Token     string `json:"token"`
	ExpiresIn int    `json:"expires_in"`
}
