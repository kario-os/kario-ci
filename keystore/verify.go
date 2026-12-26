package keystore

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"strings"

	"github.com/kario-os/kario/gm"
	"github.com/kario-os/kario/keystore/ta"
	"github.com/kario-os/kario/ui"
)

// Canonical messages. Relying servers rebuild these byte-for-byte.

func DeviceCertMsg(deviceID, devicePub string) []byte {
	return []byte("phone-cert-v0|device|" + deviceID + "|" + devicePub)
}

// DeviceCertMsgSM2 is the device's SM2 key under the same ID: the second
// chain, all SM2 from the certifier's root to the app's signature.
func DeviceCertMsgSM2(deviceID, devicePub string) []byte {
	return []byte("phone-cert-v0|device-sm2|" + deviceID + "|" + devicePub)
}

// DeviceCertMsgP256 is the device's ECDSA P-256 key under the same ID. The
// certifier's Ed25519 root signs it: P-256 is for where the device and app
// keys live (every TEE has it), and whoever checks the root has Ed25519.
func DeviceCertMsgP256(deviceID, devicePub string) []byte {
	return []byte("phone-cert-v0|device-p256|" + deviceID + "|" + devicePub)
}

// DeviceCertMsgSecurity is DeviceCertMsg stating where the device key
// lives (ui.SecurityTEE): the certifier's word, as the factory station
// had the key made there. A certificate over DeviceCertMsg states
// ui.SecuritySoftware.
func DeviceCertMsgSecurity(deviceID, devicePub, security string) []byte {
	return []byte("phone-cert-v1|device|" + deviceID + "|" + devicePub + "|" + security)
}

// DeviceCertMsgSM2Security is DeviceCertMsgSecurity on the SM2 chain.
func DeviceCertMsgSM2Security(deviceID, devicePub, security string) []byte {
	return []byte("phone-cert-v1|device-sm2|" + deviceID + "|" + devicePub + "|" + security)
}

// DeviceCertMsgP256Security is DeviceCertMsgSecurity on the P-256 chain,
// signed by the Ed25519 root as DeviceCertMsgP256 is.
func DeviceCertMsgP256Security(deviceID, devicePub, security string) []byte {
	return []byte("phone-cert-v1|device-p256|" + deviceID + "|" + devicePub + "|" + security)
}

// deviceCertMsg is what the device certificate on alg's chain that states
// security signs.
func deviceCertMsg(alg, deviceID, devicePub, security string) []byte {
	soft := security == ui.SecuritySoftware
	switch {
	case alg == AlgSM2 && soft:
		return DeviceCertMsgSM2(deviceID, devicePub)
	case alg == AlgSM2:
		return DeviceCertMsgSM2Security(deviceID, devicePub, security)
	case alg == AlgP256 && soft:
		return DeviceCertMsgP256(deviceID, devicePub)
	case alg == AlgP256:
		return DeviceCertMsgP256Security(deviceID, devicePub, security)
	case soft:
		return DeviceCertMsg(deviceID, devicePub)
	}
	return DeviceCertMsgSecurity(deviceID, devicePub, security)
}

// A device certificate is the certifier's signature (base64) over
// DeviceCertMsg, or "tee:" and its signature over DeviceCertMsgSecurity.
// A software key keeps the first form, which verifiers that predate the
// level read as before; a level a verifier does not know does not verify.
func splitDeviceCert(cert string) (security, sig string, err error) {
	security, sig, stated := strings.Cut(cert, ":")
	switch {
	case !stated:
		return ui.SecuritySoftware, cert, nil
	case security == ui.SecurityTEE:
		return security, sig, nil
	}
	return "", "", fmt.Errorf("a device certificate of unknown security %q", security)
}

// deviceCertPrefix is what a certificate stating security starts with.
func deviceCertPrefix(security string) (string, error) {
	switch security {
	case ui.SecuritySoftware:
		return "", nil
	case ui.SecurityTEE:
		return security + ":", nil
	}
	return "", fmt.Errorf("unknown security %q", security)
}

// AlgSM2 marks SM2 app keys (GM/T): SM3 digests, SM2 signatures with the
// default signer identity. Ed25519 keys have no algorithm name.
const AlgSM2 = "sm2"

// AlgP256 marks ECDSA P-256 keys (FIPS 186-5, secp256r1) with SHA-256
// digests. A public key is the uncompressed point (65 bytes, 0x04||X||Y), a
// signature r||s, 32 bytes each, big-endian (IEEE P1363: what the
// GlobalPlatform TEE's TEE_ALG_ECDSA_P256, PKCS #11's CKM_ECDSA and
// WebCrypto give), never ASN.1 DER; both in base64.
const AlgP256 = "p256"

// AppKeyCertMsgAlg is AppKeyCertMsg with the key's algorithm bound in, so a
// key cannot be presented as the other kind.
func AppKeyCertMsgAlg(deviceID, app, alias, alg string, userAuth bool, appPub string) []byte {
	if alg == "" {
		return AppKeyCertMsg(deviceID, app, alias, userAuth, appPub)
	}
	ua := "0"
	if userAuth {
		ua = "1"
	}
	return []byte("phone-cert-v0|appkey-" + alg + "|" + deviceID + "|" + app + "|" + alias + "|" + ua + "|" + appPub)
}

// AppKeyCertMsgBio certifies a biometric-bound key: it signs only after a
// fingerprint match, and only while the fingers enrolled when it was made
// stay the same.
func AppKeyCertMsgBio(deviceID, app, alias, alg, appPub string) []byte {
	kind := "appkey-bio"
	if alg != "" {
		kind += "-" + alg
	}
	return []byte("phone-cert-v0|" + kind + "|" + deviceID + "|" + app + "|" + alias + "|1|" + appPub)
}

func AppKeyCertMsg(deviceID, app, alias string, userAuth bool, appPub string) []byte {
	ua := "0"
	if userAuth {
		ua = "1"
	}
	return []byte("phone-cert-v0|appkey|" + deviceID + "|" + app + "|" + alias + "|" + ua + "|" + appPub)
}

func AttestMsg(deviceID, app, nonce, boot string) []byte {
	return []byte("phone-attest-v0|" + deviceID + "|" + app + "|" + nonce + "|" + boot)
}

// ProvisionMsg is what the device key of each chain signs for ProvisionApp
// in place of AttestMsg: both device public keys as the keystore holds
// them (base64), so the Ed25519 key, the device ID's (DeviceIDFor),
// vouches for the SM2 key the CA certifies under that ID, and the SM2 key
// for the Ed25519 one. No field holds a "|" (CheckCSR, CheckAttest,
// checkBoot). It is v0, which names no P-256 key: a keystore older than
// its P-256 key signs it, and checks rebuild it for a CSR naming none.
func ProvisionMsg(deviceID, nonce, boot, devicePub, devicePubSM2 string) []byte {
	return []byte("phone-provision-v0|" + deviceID + "|" + nonce + "|" + boot + "|" + devicePub + "|" + devicePubSM2)
}

// ProvisionMsgV1 is ProvisionMsg naming the device's P-256 key too (its
// uncompressed point, base64), so that each device key vouches for the
// other two: the Ed25519 key for the P-256 key the CA certifies under its
// ID. A keystore with a P-256 key signs it for a station
// (Store.AttestProvision).
func ProvisionMsgV1(deviceID, nonce, boot, devicePub, devicePubSM2, devicePubP256 string) []byte {
	return []byte("phone-provision-v1|" + deviceID + "|" + nonce + "|" + boot + "|" + devicePub + "|" + devicePubSM2 + "|" + devicePubP256)
}

// ProvisionMsgFor is the provisioning message of csr's keys, as the
// possession checks rebuild it: ProvisionMsgV1 where csr names a P-256
// key, ProvisionMsg (v0) where it names none.
func ProvisionMsgFor(csr CSR, nonce, boot string) []byte {
	if csr.DevicePubP256 == "" {
		return ProvisionMsg(csr.DeviceID, nonce, boot, csr.DevicePub, csr.DevicePubSM2)
	}
	return ProvisionMsgV1(csr.DeviceID, nonce, boot, csr.DevicePub, csr.DevicePubSM2, csr.DevicePubP256)
}

// statementMsg is what a backend's device key of any chain signs for st,
// its device keys being pub, pubSM2 and pubP256 ("" where it has none):
// never keys a caller names. ProvisionApp's message names the P-256 key
// only where st asks for v1.
func statementMsg(deviceID string, st Statement, pub, pubSM2, pubP256 string) []byte {
	if st.App != ProvisionApp {
		return AttestMsg(deviceID, st.App, st.Nonce, st.Boot)
	}
	if !st.ProvisionV1 {
		pubP256 = ""
	}
	return ProvisionMsgFor(CSR{DeviceID: deviceID, DevicePub: pub, DevicePubSM2: pubSM2, DevicePubP256: pubP256}, st.Nonce, st.Boot)
}

// TEEStatement is what the trusted application ta signs for the factory:
// the device keys of csr are its own, for the request whose nonce is
// nonce. Kario's TA puts in the Ed25519 key and its UUID itself
// (ta.CmdStatement); the store rebuilds the bytes. csr holds no "|"
// (CheckCSR), nor may nonce or ta.
func TEEStatement(nonce string, csr CSR, ta string) []byte {
	return []byte("kario-tee-keys-v0|" + nonce + "|" + csr.DeviceID + "|" + csr.DevicePub + "|" + csr.DevicePubSM2 + "|" + ta)
}

// TEEStatementV1 is TEEStatement's version 1 (ta.CmdStatementV1): the
// P-256 key of csr too, after the SM2 one, which Kario's TA puts in
// itself as it does the Ed25519 key, "" where it keeps none.
func TEEStatementV1(nonce string, csr CSR, ta string) []byte {
	return []byte("kario-tee-keys-v1|" + nonce + "|" + csr.DeviceID + "|" + csr.DevicePub + "|" + csr.DevicePubSM2 + "|" + csr.DevicePubP256 + "|" + ta)
}

// TEEFormat is TEEEvidence's format from Kario's TA: TEEStatement signed
// there with the Ed25519 device key, the key the CSR names, so no chain.
// TEEFormatV1 is TEEStatementV1's, signed there with the same key.
const (
	TEEFormat   = "kario-ta-device-key"
	TEEFormatV1 = "kario-ta-device-keys-v1"
)

// TEEEvidence is the trusted application's statement of a device's keys
// for a nonce (TEEStatement, TEEStatementV1 by its format): the TA it
// names and its signature, in base64. The station hands it to the store
// with the CSR.
type TEEEvidence struct {
	Format string `json:"format"`
	TA     string `json:"ta"`
	Sig    string `json:"sig"`
}

// TEEChains are the chains whose device key a verified TEE statement
// names as the TA's own: the Ed25519 one, which signs it, and with
// TEEFormatV1 the P-256 one where the CSR names a P-256 key. The SM2 key
// is the normal world's word in either: the TA has no SM2.
type TEEChains struct {
	Ed25519, P256 bool
}

// VerifyTEEStatement checks ev for csr and nonce: Kario's TA's format and
// UUID, and the statement of that format (TEEStatement, TEEStatementV1)
// signed with the Ed25519 device key csr names; and says which chains it
// covers. The TA composes the statement itself and signs none through
// SIGN, but a software keystore's key signs whatever it is asked to: the
// statement is the TA's only where the device key is known to be (31
// §12.7).
func VerifyTEEStatement(nonce string, csr CSR, ev *TEEEvidence) (TEEChains, error) {
	var none TEEChains
	if err := CheckCSR(csr); err != nil {
		return none, err
	}
	switch {
	case ev == nil:
		return none, errors.New("no TEE statement")
	case ev.Format != TEEFormat && ev.Format != TEEFormatV1:
		return none, fmt.Errorf("a TEE statement of format %q, not %q or %q", ev.Format, TEEFormat, TEEFormatV1)
	case ev.TA != ta.UUID:
		return none, fmt.Errorf("the TEE statement names the TA %q, not Kario's %s", ev.TA, ta.UUID)
	case strings.Contains(nonce, "|"):
		return none, errors.New(`a TEE statement's nonce cannot hold "|"`)
	}
	chains, msg := TEEChains{Ed25519: true}, TEEStatement(nonce, csr, ev.TA)
	if ev.Format == TEEFormatV1 {
		chains.P256, msg = csr.DevicePubP256 != "", TEEStatementV1(nonce, csr, ev.TA)
	}
	pub, _ := b64.DecodeString(csr.DevicePub)
	sig, err := b64.DecodeString(ev.Sig)
	if err != nil || !ed25519.Verify(pub, msg, sig) {
		return none, errors.New("the TEE statement is not signed by the device key")
	}
	return chains, nil
}

// AttestSignalsMsg is what an attestation's SigSignals signs: the statement
// AttestMsg signs and the risk signals, so neither moves to another.
func AttestSignalsMsg(deviceID, app, nonce, boot string, s ui.AttestSignals) []byte {
	return fmt.Appendf(nil, "phone-attest-signals-v1|%s|%s|%s|%s|dev=%d|usb=%d|ever=%d|level=%d",
		deviceID, app, nonce, boot, bit(s.DeveloperMode), bit(s.USBDebugging), bit(s.EverUnlocked), s.Level)
}

// AttestSignalsMsgV2 is what SigSignalsV2 signs: v1's message with v2's
// signals added, the developer key last.
func AttestSignalsMsgV2(deviceID, app, nonce, boot string, s ui.AttestSignals) []byte {
	return fmt.Appendf(nil, "phone-attest-signals-v2|%s|%s|%s|%s|dev=%d|usb=%d|ever=%d|level=%d|install=%d|devkey=%s",
		deviceID, app, nonce, boot, bit(s.DeveloperMode), bit(s.USBDebugging), bit(s.EverUnlocked), s.Level, bit(s.DevInstall), s.DevKey)
}

func bit(b bool) int {
	if b {
		return 1
	}
	return 0
}

// signalsV2: the signals carry something only SigSignalsV2 covers.
func signalsV2(s ui.AttestSignals) bool { return s.DevInstall || s.DevKey != "" }

func digest(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(h[:])
}

func digestSM3(parts ...string) string {
	h := gm.SM3([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(h[:])
}

func SignDigest(app, alias, payload string) string {
	return digest("phone-sign-v0", app, alias, payload)
}

func ConfirmDigest(app, alias, prompt, payload string) string {
	return digest("phone-confirm-v0", app, alias, prompt, payload)
}

// SignDigestAlg and ConfirmDigestAlg hash with SM3 for SM2 keys.
func SignDigestAlg(alg, app, alias, payload string) string {
	if alg == AlgSM2 {
		return digestSM3("phone-sign-v0", app, alias, payload)
	}
	return SignDigest(app, alias, payload)
}

func ConfirmDigestAlg(alg, app, alias, prompt, payload string) string {
	if alg == AlgSM2 {
		return digestSM3("phone-confirm-v0", app, alias, prompt, payload)
	}
	return ConfirmDigest(app, alias, prompt, payload)
}

// ErrPromptBar refuses a confirmation's prompt with a "|": the confirmed
// message joins its fields with "|" and the payload after the prompt may
// hold any, so such a prompt splits from its payload in two ways:
// "Pay ¥1|x" with "y" is "Pay ¥1" with "x|y".
var ErrPromptBar = errors.New(`a confirmation's prompt cannot hold "|"`)

// CheckPrompt is the rule for a confirmation's prompt, kept at signing
// (Confirm, ConfirmBio) and at verifying (VerifyConfirm). The app and alias
// before it are the key's own, named by its certificate (CheckKeyName).
func CheckPrompt(prompt string) error {
	if strings.Contains(prompt, "|") {
		return ErrPromptBar
	}
	return nil
}

// PromptText is outside text (a merchant's or a payee's name) as a
// confirmation's prompt quotes it: each "|" the full-width bar U+FF5C,
// which reads alike and passes CheckPrompt. An app shows the name in this
// form wherever it shows it, so its pages show what the device signs; the
// payload keeps the text as it came, and the server builds the prompt
// from the payload the same way.
func PromptText(s string) string { return strings.ReplaceAll(s, "|", "\uff5c") }

// CheckKeyName is the rule for the identity and alias the keystore makes a
// key for (CheckIdentity, safeName), kept by the verifiers for the ones they
// are asked for. The certificate and the digests join the identity and the
// alias with "|", and a mini-program's origin may hold one, so only an alias
// without one names a single key: "host/o" with "a|y" is mini-program
// "o|a"'s key "y".
func CheckKeyName(app, alias string) error {
	if err := CheckIdentity(app); err != nil {
		return err
	}
	if !safeName.MatchString(alias) {
		return errors.New("invalid key alias")
	}
	return nil
}

// ErrNonceBar refuses an attestation's nonce with a "|" (CheckAttest).
var ErrNonceBar = errors.New(`an attestation's nonce cannot hold "|"`)

// CheckAttest is the rule for the identity and nonce of an attestation,
// kept at attesting (Attest) and at verifying (VerifyAttestation,
// VerifyPossession). The statement joins the identity, the nonce and the
// boot state with "|", and a mini-program's origin may hold one, so only a
// nonce and a boot state without one split it a single way: mini-program
// "o|x" attesting "n" is mini-program "o" attesting "x|n", or attesting "x"
// with the boot state "n|<boot>".
func CheckAttest(app, nonce string) error {
	if err := CheckIdentity(app); err != nil {
		return err
	}
	if strings.Contains(nonce, "|") {
		return ErrNonceBar
	}
	return nil
}

// checkBoot refuses an attestation's boot state with a "|" (CheckAttest):
// the keystore's never holds one.
func checkBoot(boot string) error {
	if strings.Contains(boot, "|") {
		return errors.New(`an attestation's boot state cannot hold "|"`)
	}
	return nil
}

// Roots are the certifier's root keys (root.pub): the Ed25519 one on the
// first line, the SM2 one on a line "sm2:<base64 point>". A root.pub
// without the second line verifies Ed25519 chains only.
type Roots struct {
	Ed25519 ed25519.PublicKey
	SM2     *gm.PublicKey
}

func ParseRoots(text string) (*Roots, error) {
	lines := strings.Fields(text)
	if len(lines) == 0 {
		return nil, errors.New("bad root public key")
	}
	pub, err := b64.DecodeString(lines[0])
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("bad root public key")
	}
	r := &Roots{Ed25519: pub}
	for _, l := range lines[1:] {
		v, ok := strings.CutPrefix(l, "sm2:")
		if !ok {
			continue
		}
		raw, err := b64.DecodeString(v)
		if err != nil {
			return nil, errors.New("bad SM2 root public key")
		}
		if r.SM2, err = gm.ParsePublicKey(raw); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// String is the root.pub form.
func (r *Roots) String() string {
	s := b64.EncodeToString(r.Ed25519) + "\n"
	if r.SM2 != nil {
		s += "sm2:" + b64.EncodeToString(r.SM2.Bytes()) + "\n"
	}
	return s
}

func LoadRootPub(path string) (*Roots, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseRoots(string(b))
}

func verify(pubB64 string, msg []byte, sigB64 string) bool {
	pub, err1 := b64.DecodeString(pubB64)
	sig, err2 := b64.DecodeString(sigB64)
	return err1 == nil && err2 == nil && len(pub) == ed25519.PublicKeySize && ed25519.Verify(pub, msg, sig)
}

// verifyApp checks a signature made by a key of the given algorithm (an app
// key, or the device key of that algorithm's chain).
func verifyApp(alg, pubB64 string, msg []byte, sigB64 string) bool {
	if alg != AlgSM2 && alg != AlgP256 {
		return alg == "" && verify(pubB64, msg, sigB64)
	}
	raw, err1 := b64.DecodeString(pubB64)
	sig, err2 := b64.DecodeString(sigB64)
	if err1 != nil || err2 != nil {
		return false
	}
	if alg == AlgP256 {
		pub, err := parseP256(raw)
		return err == nil && verifyP256(pub, msg, sig)
	}
	pub, err := gm.ParsePublicKey(raw)
	return err == nil && gm.Verify(pub, gm.DefaultUID, msg, sig)
}

func parseP256(raw []byte) (*ecdsa.PublicKey, error) {
	return ecdsa.ParseUncompressedPublicKey(elliptic.P256(), raw)
}

// p256Pub is a P-256 public key's form in certificates and proofs: the
// uncompressed point in base64.
func p256Pub(k *ecdsa.PublicKey) string {
	raw, _ := k.Bytes()
	return b64.EncodeToString(raw)
}

// verifyP256 checks an r||s signature over SHA-256(msg) (AlgP256).
func verifyP256(pub *ecdsa.PublicKey, msg, sig []byte) bool {
	if len(sig) != 64 {
		return false
	}
	h := sha256.Sum256(msg)
	return ecdsa.Verify(pub, h[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
}

// verifyDevice checks the device key's certificate on the chain of the
// given algorithm, Ed25519 (""), SM2 or P-256 (signed by the Ed25519
// root), and returns where it says the key lives (ui.Security*).
func verifyDevice(roots *Roots, alg, deviceID, devicePub, deviceCert string) (string, error) {
	if roots == nil {
		return "", errors.New("no trusted root")
	}
	security, sigB64, err := splitDeviceCert(deviceCert)
	if err != nil {
		return "", err
	}
	sig, err := b64.DecodeString(sigB64)
	msg := deviceCertMsg(alg, deviceID, devicePub, security)
	if alg == AlgP256 {
		if err != nil || !ed25519.Verify(roots.Ed25519, msg, sig) {
			return "", errors.New("device P-256 certificate not issued by the trusted root")
		}
		return security, nil
	}
	if alg == AlgSM2 {
		if roots.SM2 == nil {
			return "", errors.New("the trusted root has no SM2 key")
		}
		if err != nil || !gm.Verify(roots.SM2, gm.DefaultUID, msg, sig) {
			return "", errors.New("device SM2 certificate not issued by the trusted root")
		}
		return security, nil
	}
	if alg != "" || err != nil || !ed25519.Verify(roots.Ed25519, msg, sig) {
		return "", errors.New("device certificate not issued by the trusted root")
	}
	return security, nil
}

// VerifyAttestation checks the device's statement that wantApp asked it to
// attest wantNonce, and the risk signals signed beside it. It refuses an
// identity and nonce the keystore attests none for, and a boot state with
// a "|" (CheckAttest).
func VerifyAttestation(roots *Roots, a *ui.Attestation, wantApp, wantNonce string) error {
	_, err := verifyAttestation(roots, a, wantApp, wantNonce)
	return err
}

// verifyAttestation is VerifyAttestation returning where the device
// certificate says the device key lives.
func verifyAttestation(roots *Roots, a *ui.Attestation, wantApp, wantNonce string) (string, error) {
	if err := CheckAttest(wantApp, wantNonce); err != nil {
		return "", err
	}
	security, err := verifyDevice(roots, a.Alg, a.DeviceID, a.DevicePub, a.DeviceCert)
	if err != nil {
		return "", err
	}
	if a.AppID != wantApp || a.Nonce != wantNonce {
		return "", errors.New("attestation is for another app or nonce")
	}
	if err := checkBoot(a.Boot); err != nil {
		return "", err
	}
	if !verifyApp(a.Alg, a.DevicePub, AttestMsg(a.DeviceID, a.AppID, a.Nonce, a.Boot), a.Sig) {
		return "", errors.New("attestation signature invalid")
	}
	if a.Signals == nil {
		return security, nil
	}
	if !verifyApp(a.Alg, a.DevicePub, AttestSignalsMsg(a.DeviceID, a.AppID, a.Nonce, a.Boot, *a.Signals), a.SigSignals) {
		return "", errors.New("attestation risk signals signature invalid")
	}
	if (signalsV2(*a.Signals) || a.SigSignalsV2 != "") &&
		!verifyApp(a.Alg, a.DevicePub, AttestSignalsMsgV2(a.DeviceID, a.AppID, a.Nonce, a.Boot, *a.Signals), a.SigSignalsV2) {
		return "", errors.New("attestation risk signals (v2) signature invalid")
	}
	return security, nil
}

// ErrNoStatement: what a server got is no device's statement.
var ErrNoStatement = errors.New("no statement of the device")

// maxStatement is the longest statement's JSON a server reads.
const maxStatement = 8192

// VerifyStatement reads a device's statement to a server as it travels
// (the attestation's JSON in base64, as a store's X-Kario-Device header
// carries it) and checks that app attested its nonce: against roots, or
// for a server without them (a simulated store or account server) by the
// Ed25519 device key it names, whose ID (DeviceIDFor) it must give, which
// proves the device holds that key and nothing of where the key lives.
// Whether the nonce is recent and new is the server's.
func VerifyStatement(roots *Roots, statement, app string) (*ui.Attestation, error) {
	raw, err := b64.DecodeString(statement)
	var a ui.Attestation
	if err != nil || len(raw) == 0 || len(raw) > maxStatement || json.Unmarshal(raw, &a) != nil {
		return nil, ErrNoStatement
	}
	if roots != nil {
		if err := VerifyAttestation(roots, &a, app, a.Nonce); err != nil {
			return nil, err
		}
		return &a, nil
	}
	pub, err := b64.DecodeString(a.DevicePub)
	if a.Alg != "" || a.AppID != app || CheckAttest(app, a.Nonce) != nil || err != nil || len(pub) != ed25519.PublicKeySize ||
		DeviceIDFor(pub) != a.DeviceID || !verify(a.DevicePub, AttestMsg(a.DeviceID, a.AppID, a.Nonce, a.Boot), a.Sig) {
		return nil, errors.New("attestation signature invalid")
	}
	return &a, nil
}

// VerifyConfirm checks the full chain for a user-confirmed signature.
// For an SM2 key the whole chain is SM2: the device's SM2 key certifies
// the app key, the certifier's SM2 root the device key. For a P-256 key
// the device's P-256 key certifies it, the Ed25519 root the device key
// (DeviceCertMsgP256). A proof with Bio is checked against the
// biometric-bound key's certificate. A prompt with a "|" is refused
// (CheckPrompt), and so are an app and alias the keystore makes no key for
// (CheckKeyName).
func VerifyConfirm(roots *Roots, p *ui.KeyProof, wantApp, alias, prompt, payload string) error {
	if err := CheckKeyName(wantApp, alias); err != nil {
		return err
	}
	if _, err := verifyDevice(roots, p.Alg, p.DeviceID, p.DevicePub, p.DeviceCert); err != nil {
		return err
	}
	if p.AppID != wantApp || p.KeyAlias != alias {
		return fmt.Errorf("key belongs to %s/%s", p.AppID, p.KeyAlias)
	}
	cert := AppKeyCertMsgAlg(p.DeviceID, p.AppID, p.KeyAlias, p.Alg, true, p.AppPub)
	if p.Bio {
		cert = AppKeyCertMsgBio(p.DeviceID, p.AppID, p.KeyAlias, p.Alg, p.AppPub)
	}
	if !p.UserAuth || !verifyApp(p.Alg, p.DevicePub, cert, p.AppKeyCert) {
		return errors.New("key is not attested as user-auth-bound")
	}
	if err := CheckPrompt(prompt); err != nil {
		return err
	}
	if want := ConfirmDigestAlg(p.Alg, wantApp, alias, prompt, payload); p.Digest != want {
		return errors.New("signed content differs from the order")
	}
	if !verifyApp(p.Alg, p.AppPub, []byte(p.Digest), p.Sig) {
		return errors.New("signature invalid")
	}
	return nil
}

// VerifySign checks the full chain for a signature made without the user
// (Sign), by the key of wantApp and alias: as VerifyConfirm, it refuses an
// app and alias the keystore makes no key for (CheckKeyName).
func VerifySign(roots *Roots, p *ui.KeyProof, wantApp, alias, payload string) error {
	if err := CheckKeyName(wantApp, alias); err != nil {
		return err
	}
	if _, err := verifyDevice(roots, p.Alg, p.DeviceID, p.DevicePub, p.DeviceCert); err != nil {
		return err
	}
	if p.AppID != wantApp || p.KeyAlias != alias {
		return fmt.Errorf("key belongs to %s/%s", p.AppID, p.KeyAlias)
	}
	if p.Digest != SignDigestAlg(p.Alg, wantApp, alias, payload) {
		return errors.New("signed content mismatch")
	}
	if !verifyApp(p.Alg, p.DevicePub, AppKeyCertMsgAlg(p.DeviceID, p.AppID, p.KeyAlias, p.Alg, p.UserAuth, p.AppPub), p.AppKeyCert) || !verifyApp(p.Alg, p.AppPub, []byte(p.Digest), p.Sig) {
		return errors.New("signature invalid")
	}
	return nil
}
