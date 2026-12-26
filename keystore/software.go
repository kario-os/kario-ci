package keystore

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/gm"
	"github.com/kario-os/kario/hal/fingerprint"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/statefile"
)

// software is the backend of a phone without a TEE: the device keys are
// files under the state dir's keystore/ (device.key, device-sm2.key,
// device-p256.key), an app key's private half is in its key's file (the
// blob), a push key is a file of its own, every derived secret is an HMAC
// of the Ed25519 device key's seed, a PIN's wrong tries are in its counter
// file (tries.go) and its file's failures field (pinFiles), the counters a
// file (countersPath) and the tokens' key in memory. Its level is
// Security. The TEE backend (tee.go) keeps all but the Ed25519 device key
// here (external), and the P-256 one where the TA keeps it
// (externalP256).
type software struct {
	dir string
	// The device keys, set by DeviceKey as the store opens and only read
	// after, but for the P-256 one a station moves into the TA (the TEE
	// backend's moveP256, under the store's mu); ext and extP256 sign with
	// an Ed25519 and a P-256 device key kept elsewhere instead of device
	// and deviceP256, whose public halves are devPub and devPubP256 either
	// way. seed keys the derived secrets.
	device     ed25519.PrivateKey
	devPub     ed25519.PublicKey
	ext        func(msg []byte) ([]byte, error)
	seed       []byte
	deviceSM2  *gm.PrivateKey
	deviceP256 *ecdsa.PrivateKey
	devPubP256 []byte
	extP256    func(msg []byte) ([]byte, error)
	deviceID   string
	// clock is the waits' and the tokens' (nil: time.Now). checking, when
	// set, is called as each PIN is checked, its try counted and kept (a
	// test's power cut).
	clock    func() time.Time
	checking func(label string)
	// dataIter is the data keys' PIN rounds, 0 for PINIterations (a
	// test's fewer).
	dataIter int
	// mu guards pins, the PINs' tries by their secrets' labels, the
	// counters' file, and the tokens: their key, made with the first one
	// (tokenKey), and the challenges of those SignApp took, by when they
	// were made.
	mu       sync.Mutex
	pins     map[string]*pinTries
	tokKey   []byte
	tokStart time.Time
	spent    map[uint64]time.Duration
}

// pinTries is a PIN's wrong tries in a row and the end of the wait after
// them, read from its files the first time they are wanted, the wait
// started then: a restart does not shorten it.
type pinTries struct {
	mu       sync.Mutex
	read     bool
	failures int
	next     time.Time
}

// The PINs' files as the software backend keeps their counts in them:
// the store's fields, then failures, as the store wrote them before the
// backend kept the counts.
type (
	lockCount struct {
		lockFile
		Failures int `json:"failures,omitempty"`
	}
	parentCount struct {
		parentFile
		Failures int `json:"failures,omitempty"`
	}
	payCount struct {
		payFile
		Failures int `json:"failures,omitempty"`
	}
)

type counted interface{ failures() *int }

func (f *lockCount) failures() *int   { return &f.Failures }
func (f *parentCount) failures() *int { return &f.Failures }
func (f *payCount) failures() *int    { return &f.Failures }

// pinFiles are the PINs' files by their secrets' labels.
var pinFiles = map[string]struct {
	path func(stateDir string) string
	file func() counted
}{
	lockPIN:     {LockPath, func() counted { return &lockCount{} }},
	parentalPIN: {ParentPath, func() counted { return &parentCount{} }},
	paymentPIN:  {PayPath, func() counted { return &payCount{} }},
}

// NewSoftware is the software backend of the state dir.
func NewSoftware(stateDir string) Backend { return &software{dir: stateDir} }

// SeedPath is the derived secrets' seed of a phone whose Ed25519 device
// key is in the TEE (external): the software backend's are the device
// key's seed.
func SeedPath(stateDir string) string { return filepath.Join(stateDir, "keystore", "seed.key") }

// DeviceKeyPath is the software backend's Ed25519 device key, and
// DeviceSM2KeyPath and DeviceP256KeyPath its SM2 and P-256 ones, which a
// TEE phone keeps there too.
func DeviceKeyPath(stateDir string) string {
	return filepath.Join(stateDir, "keystore", "device.key")
}

func DeviceSM2KeyPath(stateDir string) string {
	return filepath.Join(stateDir, "keystore", "device-sm2.key")
}

func DeviceP256KeyPath(stateDir string) string {
	return filepath.Join(stateDir, "keystore", "device-p256.key")
}

// SecretKeyPaths are the files the device's secret keys are in, a
// software phone's and a TEE phone's: no app may read any of them.
func SecretKeyPaths(stateDir string) []string {
	return []string{DeviceKeyPath(stateDir), DeviceSM2KeyPath(stateDir), DeviceP256KeyPath(stateDir), SeedPath(stateDir)}
}

// external has b sign with the Ed25519 device key pub, kept elsewhere,
// through sign, and derive its secrets from SeedPath's seed, made on
// first use.
func (b *software) external(pub ed25519.PublicKey, sign func(msg []byte) ([]byte, error)) error {
	seed, err := loadOrCreateSeed(SeedPath(b.dir))
	if err != nil {
		return err
	}
	b.ext, b.seed, b.devPub, b.deviceID = sign, seed, pub, DeviceIDFor(pub)
	return nil
}

// externalP256 has b sign with the P-256 device key pub (the
// uncompressed point), kept elsewhere, through sign.
func (b *software) externalP256(pub []byte, sign func(msg []byte) ([]byte, error)) {
	b.extP256, b.devPubP256 = sign, pub
}

func loadOrCreateSeed(path string) ([]byte, error) {
	if b, err := os.ReadFile(path); err == nil {
		seed, err := b64.DecodeString(string(trim(b)))
		if err != nil || len(seed) != ed25519.SeedSize {
			return nil, fmt.Errorf("corrupt seed %s", path)
		}
		return seed, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	return seed, statefile.Write(path, []byte(b64.EncodeToString(seed)+"\n"), 0o600)
}

// loadOrCreateP256 is the P-256 key at path, its 32-byte scalar in base64,
// made on first use.
func loadOrCreateP256(path string) (*ecdsa.PrivateKey, error) {
	if b, err := os.ReadFile(path); err == nil {
		raw, err := b64.DecodeString(string(trim(b)))
		if err != nil {
			return nil, fmt.Errorf("corrupt key %s", path)
		}
		k, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
		if err != nil {
			return nil, fmt.Errorf("corrupt key %s: %w", path, err)
		}
		return k, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	raw, err := k.Bytes()
	if err != nil {
		return nil, err
	}
	return k, statefile.Write(path, []byte(b64.EncodeToString(raw)+"\n"), 0o600)
}

// signP256 signs SHA-256(msg) with k as r||s (AlgP256).
func signP256(k *ecdsa.PrivateKey, msg []byte) ([]byte, error) {
	h := sha256.Sum256(msg)
	r, s, err := ecdsa.Sign(rand.Reader, k, h[:])
	if err != nil {
		return nil, err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return sig, nil
}

func (b *software) Level() string { return Security }

func (b *software) DeviceLevel(string) string { return Security }

func (b *software) DeviceKey(alg string) ([]byte, bool, error) {
	path := DeviceKeyPath(b.dir)
	switch alg {
	case "":
	case AlgSM2:
		path = DeviceSM2KeyPath(b.dir)
	case AlgP256:
		path = DeviceP256KeyPath(b.dir)
	default:
		return nil, false, fmt.Errorf("unknown key algorithm %q", alg)
	}
	_, err := os.Stat(path)
	fresh := errors.Is(err, os.ErrNotExist)
	switch alg {
	case AlgSM2:
		k, err := loadOrCreateSM2(path)
		if err != nil {
			return nil, false, err
		}
		b.deviceSM2 = k
		return k.PublicKey.Bytes(), fresh, nil
	case AlgP256:
		k, err := loadOrCreateP256(path)
		if err != nil {
			return nil, false, err
		}
		pub, err := k.PublicKey.Bytes()
		if err != nil {
			return nil, false, err
		}
		b.deviceP256, b.devPubP256 = k, pub
		return pub, fresh, nil
	}
	k, err := loadOrCreateKey(path)
	if err != nil {
		return nil, false, err
	}
	pub := k.Public().(ed25519.PublicKey)
	b.device, b.devPub, b.seed, b.deviceID = k, pub, k.Seed(), DeviceIDFor(pub)
	return pub, fresh, nil
}

// sign signs msg with the device key of alg's chain.
func (b *software) sign(alg string, msg []byte) (string, error) {
	switch {
	case alg == AlgSM2:
		raw, err := gm.Sign(rand.Reader, b.deviceSM2, gm.DefaultUID, msg)
		return b64.EncodeToString(raw), err
	case alg == AlgP256 && b.extP256 != nil:
		sig, err := b.extP256(msg)
		return b64.EncodeToString(sig), err
	case alg == AlgP256:
		raw, err := signP256(b.deviceP256, msg)
		return b64.EncodeToString(raw), err
	case b.ext != nil:
		sig, err := b.ext(msg)
		return b64.EncodeToString(sig), err
	}
	return b64.EncodeToString(ed25519.Sign(b.device, msg)), nil
}

func (b *software) Attest(alg string, st Statement) (AttestSigs, error) {
	a := AttestSigs{Boot: st.Boot}
	var err error
	if a.Sig, err = b.sign(alg, statementMsg(b.deviceID, st, b.chainPub(""), b.chainPub(AlgSM2), b.chainPub(AlgP256))); err != nil {
		return AttestSigs{}, err
	}
	if st.Signals == nil {
		return a, nil
	}
	if a.SigSignals, err = b.sign(alg, AttestSignalsMsg(b.deviceID, st.App, st.Nonce, st.Boot, *st.Signals)); err != nil {
		return AttestSigs{}, err
	}
	if signalsV2(*st.Signals) {
		if a.SigSignalsV2, err = b.sign(alg, AttestSignalsMsgV2(b.deviceID, st.App, st.Nonce, st.Boot, *st.Signals)); err != nil {
			return AttestSigs{}, err
		}
	}
	return a, nil
}

// certMsg is what the device key signs to certify the app key pub of alg
// for c.
func (b *software) certMsg(alg string, c KeyCert, pub string) []byte {
	if c.Bio {
		return AppKeyCertMsgBio(b.deviceID, c.App, c.Alias, alg, pub)
	}
	return AppKeyCertMsgAlg(b.deviceID, c.App, c.Alias, alg, c.UserAuth, pub)
}

// chainPub is the public half, base64, of the device key of alg's chain.
func (b *software) chainPub(alg string) string {
	switch alg {
	case AlgSM2:
		if b.deviceSM2 == nil {
			return ""
		}
		return b64.EncodeToString(b.deviceSM2.PublicKey.Bytes())
	case AlgP256:
		if b.devPubP256 == nil {
			return ""
		}
		return b64.EncodeToString(b.devPubP256)
	}
	return b64.EncodeToString(b.devPub)
}

func (b *software) NewAppKey(alg string, c KeyCert) (AppKey, error) {
	var k AppKey
	switch alg {
	case AlgSM2:
		priv, err := gm.GenerateKey(rand.Reader)
		if err != nil {
			return k, err
		}
		k.Blob, k.Pub = b64.EncodeToString(priv.Bytes()), b64.EncodeToString(priv.PublicKey.Bytes())
		k.Cert, err = b.sign(alg, b.certMsg(alg, c, k.Pub))
		return k, err
	case AlgP256:
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return k, err
		}
		raw, err := priv.Bytes()
		if err != nil {
			return k, err
		}
		k.Blob, k.Pub = b64.EncodeToString(raw), p256Pub(&priv.PublicKey)
		k.Cert, err = b.sign(alg, b.certMsg(alg, c, k.Pub))
		return k, err
	case "":
	default:
		return k, fmt.Errorf("unknown key algorithm %q", alg)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return k, err
	}
	k.Blob, k.Pub = b64.EncodeToString(priv.Seed()), b64.EncodeToString(pub)
	k.Cert, err = b.sign(alg, b.certMsg(alg, c, k.Pub))
	return k, err
}

// SignApp knows what a key was made for from the device key's certificate
// of it alone: the blob, the key itself as its file has always held it,
// does not say.
func (b *software) SignApp(alg string, k AppKey, c KeyCert, token string, msg []byte) (string, error) {
	sign, err := b.appSigner(alg, k, c)
	if err != nil {
		return "", err
	}
	if err := b.authorize(c, token); err != nil {
		return "", err
	}
	return sign(msg)
}

// appSigner signs with k, a key this device made for c: the blob's public
// half is the certificate's, and the certificate the device key's for c.
// ErrForeignKey for any other.
func (b *software) appSigner(alg string, k AppKey, c KeyCert) (func(msg []byte) (string, error), error) {
	foreign := fmt.Errorf("app key %q for %s: %w", c.Alias, c.App, ErrForeignKey)
	raw, err := b64.DecodeString(k.Blob)
	if err != nil {
		return nil, foreign
	}
	var pub string
	var sign func(msg []byte) (string, error)
	switch alg {
	case AlgSM2:
		priv, err := gm.NewPrivateKey(raw)
		if err != nil {
			return nil, foreign
		}
		pub = b64.EncodeToString(priv.PublicKey.Bytes())
		sign = func(msg []byte) (string, error) {
			sig, err := gm.Sign(rand.Reader, priv, gm.DefaultUID, msg)
			return b64.EncodeToString(sig), err
		}
	case AlgP256:
		priv, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
		if err != nil {
			return nil, foreign
		}
		pub = p256Pub(&priv.PublicKey)
		sign = func(msg []byte) (string, error) {
			sig, err := signP256(priv, msg)
			return b64.EncodeToString(sig), err
		}
	default:
		if len(raw) != ed25519.SeedSize {
			return nil, foreign
		}
		priv := ed25519.NewKeyFromSeed(raw)
		pub = b64.EncodeToString(priv.Public().(ed25519.PublicKey))
		sign = func(msg []byte) (string, error) { return b64.EncodeToString(ed25519.Sign(priv, msg)), nil }
	}
	if pub != k.Pub || !verifyApp(alg, b.chainPub(alg), b.certMsg(alg, c, k.Pub), k.Cert) {
		return nil, foreign
	}
	return sign, nil
}

// RebindAppKey keeps the blob, the key itself: the device key certifies
// its public half for app.
func (b *software) RebindAppKey(alg string, k AppKey, c KeyCert, app string) (AppKey, error) {
	if _, err := b.appSigner(alg, k, c); err != nil {
		return AppKey{}, err
	}
	c.App = app
	cert, err := b.sign(alg, b.certMsg(alg, c, k.Pub))
	if err != nil {
		return AppKey{}, err
	}
	k.Cert = cert
	return k, nil
}

// authorize: a key made for c needs no token, or token is one of the act
// it needs, fresh, for an operation, its challenge not taken before (and
// taken now).
func (b *software) authorize(c KeyCert, token string) error {
	want := keyAuth(c)
	if want == 0 {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	t, age, err := b.checkToken(token)
	switch {
	case err != nil:
		return err
	case t.Type != want || t.Challenge == 0:
		return ErrBadToken
	case age > bioTokenFor:
		return fmt.Errorf("%w: expired", ErrBadToken)
	}
	now := b.now().Sub(b.tokStart)
	for ch, made := range b.spent {
		if now-made > bioTokenFor {
			delete(b.spent, ch)
		}
	}
	if _, ok := b.spent[t.Challenge]; ok {
		return ErrBadToken
	}
	if b.spent == nil {
		b.spent = map[uint64]time.Duration{}
	}
	b.spent[t.Challenge] = time.Duration(t.Time) * time.Millisecond
	return nil
}

// tokenKey is the tokens' MAC key, made with the first token, when their
// clock starts; a restart makes another. Call with mu held.
func (b *software) tokenKey() []byte {
	if b.tokKey == nil {
		b.tokKey = make([]byte, 32)
		_, _ = rand.Read(b.tokKey)
		b.tokStart = b.now()
	}
	return b.tokKey
}

// mint makes t a token stamped now.
func (b *software) mint(t AuthToken) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := b.tokenKey()
	t.Time = uint64(b.now().Sub(b.tokStart).Milliseconds())
	body := t.bytes()
	m := hmac.New(sha256.New, key)
	m.Write(body)
	return b64.EncodeToString(m.Sum(body))
}

func (b *software) CheckToken(token string) (AuthToken, time.Duration, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.checkToken(token)
}

// checkToken: call with mu held.
func (b *software) checkToken(token string) (AuthToken, time.Duration, error) {
	t, body, mac, err := readToken(token)
	if err != nil {
		return AuthToken{}, 0, err
	}
	m := hmac.New(sha256.New, b.tokenKey())
	m.Write(body)
	if !hmac.Equal(m.Sum(nil), mac) {
		return AuthToken{}, 0, ErrBadToken
	}
	age := b.now().Sub(b.tokStart) - time.Duration(t.Time)*time.Millisecond
	if age < 0 {
		return AuthToken{}, 0, ErrBadToken
	}
	return t, age, nil
}

func (b *software) Match(k Derived, match func(fingerprint.Template, fingerprint.Sample) bool, sample fingerprint.Sample, fingers []SealedFinger, challenge, user uint64) (uint64, string, error) {
	for _, f := range fingers {
		if t, err := b.Open(k, f.Template, nil); err == nil && match(t, sample) {
			return f.ID, b.mint(AuthToken{Challenge: challenge, User: user, AuthID: f.ID, Type: AuthFingerprint}), nil
		}
	}
	return 0, "", nil
}

func (b *software) PushKey(path string) (string, error) {
	k, err := push.KeyFile(path)
	if err != nil {
		return "", err
	}
	return push.PublicKey(k), nil
}

func (b *software) RotatePush(cur, prev string) (string, error) {
	if old, err := push.ReadKey(cur); err == nil {
		if err := statefile.WriteKeep(prev, old.Bytes(), 0o600); err != nil {
			return "", err
		}
	} else if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, statefile.ErrDamaged) {
		return "", err
	}
	k, err := push.NewKeyFile(cur)
	if err != nil {
		return "", err
	}
	return push.PublicKey(k), nil
}

func (b *software) OpenPush(cur, prev, sealed string) ([]byte, error) {
	k, err := push.KeyFile(cur)
	if err != nil {
		return nil, err
	}
	plain, err := push.Open(k, sealed)
	if err == nil {
		return plain, nil
	}
	if old, perr := push.ReadKey(prev); perr == nil {
		if p, oerr := push.Open(old, sealed); oerr == nil {
			return p, nil
		}
	}
	return nil, err
}

// secret is k's: the HMAC of the seed over the label and the salt, and
// over the context the HMAC under that.
func (b *software) secret(k Derived) []byte {
	m := hmac.New(sha256.New, b.seed)
	m.Write([]byte(k.Label))
	if k.Salt != nil {
		m.Write([]byte{0})
		m.Write(k.Salt)
	}
	key := m.Sum(nil)
	if k.Context == nil {
		return key
	}
	m = hmac.New(sha256.New, key)
	m.Write(k.Context)
	return m.Sum(nil)
}

func (b *software) aead(k Derived) (cipher.AEAD, error) {
	block, err := aes.NewCipher(b.secret(k))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (b *software) Seal(k Derived, plain, ad []byte) ([]byte, error) {
	gcm, err := b.aead(k)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plain, ad), nil
}

var errShortSealed = errors.New("sealed value too short")

func (b *software) Open(k Derived, sealed, ad []byte) ([]byte, error) {
	gcm, err := b.aead(k)
	if err != nil {
		return nil, err
	}
	if len(sealed) < gcm.NonceSize()+gcm.Overhead() {
		return nil, errShortSealed
	}
	return gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], ad)
}

func (b *software) KeyID(k Derived) []byte {
	sum := sha256.Sum256(append([]byte("kario-app-seal-kid\x00"), b.secret(k)...))
	return sum[:sealKIDLen]
}

func (b *software) EnrollPIN(k Derived, pin string, iter int) (PINRecord, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return PINRecord{}, err
	}
	rec := PINRecord{Salt: hex.EncodeToString(salt), Hash: hex.EncodeToString(hashPIN(b.secret(k), pin, salt, iter)), Iter: iter}
	if err := b.forgetTries(k.Label); err != nil {
		return PINRecord{}, err
	}
	return rec, nil
}

// forgetTries sets the count of label's PIN to none.
func (b *software) forgetTries(label string) error {
	t := b.tries(label)
	t.mu.Lock()
	defer t.mu.Unlock()
	if path := b.triesFile(label); path != "" {
		if err := keepTries(path, 0); err != nil {
			return err
		}
	}
	t.read, t.failures, t.next = true, 0, time.Time{}
	return nil
}

// CheckPIN writes the count into the PIN's counter file, in place, and
// into its file before the check; a count neither takes (no counter file
// and a disk full even for root) holds until a restart: refusing the try
// would keep the owner out.
func (b *software) CheckPIN(k Derived, pin string, rec PINRecord, challenge uint64) (PINResult, error) {
	t := b.tries(k.Label)
	t.mu.Lock()
	defer t.mu.Unlock()
	now := b.now()
	b.load(k.Label, t, now)
	if wait := t.next.Sub(now); wait > 0 {
		return PINResult{Failures: t.failures, WaitMS: waitMS(wait)}, nil
	}
	t.failures++
	b.keepCount(k.Label, t.failures)
	if b.checking != nil {
		b.checking(k.Label)
	}
	if !b.rightPIN(k, pin, rec) {
		t.next = now.Add(pinDelay(t.failures))
		return wrongTry(t.failures), nil
	}
	t.failures, t.next = 0, time.Time{}
	b.keepCount(k.Label, 0)
	r := PINResult{OK: true}
	if typ := pinAuth[k.Label]; typ != 0 {
		r.Token = b.mint(AuthToken{Challenge: challenge, User: rec.User, Type: typ})
	}
	return r, nil
}

func (b *software) PINTries(k Derived) PINResult {
	t := b.tries(k.Label)
	t.mu.Lock()
	defer t.mu.Unlock()
	now := b.now()
	b.load(k.Label, t, now)
	r := PINResult{Failures: t.failures}
	if wait := t.next.Sub(now); wait > 0 {
		r.WaitMS = waitMS(wait)
	}
	return r
}

// rightPIN: pin is the one rec keeps under k.
func (b *software) rightPIN(k Derived, pin string, rec PINRecord) bool {
	salt, _ := hex.DecodeString(rec.Salt)
	want, _ := hex.DecodeString(rec.Hash)
	switch {
	case pin == "":
		return false
	case rec.Default:
		return subtle.ConstantTimeCompare([]byte(pin), []byte(DefaultPIN)) == 1
	case rec.Legacy:
		got := sha256.Sum256(append(append([]byte{}, salt...), pin...))
		return hmac.Equal(got[:], want)
	}
	return hmac.Equal(hashPIN(b.secret(k), pin, salt, rec.Iter), want)
}

func (b *software) now() time.Time {
	if b.clock != nil {
		return b.clock()
	}
	return time.Now()
}

func (b *software) tries(label string) *pinTries {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pins == nil {
		b.pins = map[string]*pinTries{}
	}
	t := b.pins[label]
	if t == nil {
		t = &pinTries{}
		b.pins[label] = t
	}
	return t
}

// load reads t the first time: the larger of the counts in label's
// counter file and its PIN file, a file gone or damaged counting as none
// and so never as fewer than the other's; a counter file not whole beside
// a whole PIN file is made again with it. Call with t.mu held.
func (b *software) load(label string, t *pinTries, now time.Time) {
	if t.read {
		return
	}
	f, _, err := b.countFile(label)
	if err == nil {
		t.failures = *f.failures()
	}
	if path := b.triesFile(label); path != "" {
		got, ok := readTries(path)
		t.failures = max(t.failures, got, 0)
		if err == nil && !ok {
			_ = keepTries(path, t.failures)
		}
	}
	t.read, t.next = true, now.Add(pinDelay(t.failures))
}

// triesFile is the counter file of label's PIN, "" when no file keeps its
// count.
func (b *software) triesFile(label string) string {
	pf, ok := pinFiles[label]
	if !ok {
		return ""
	}
	return triesPath(pf.path(b.dir))
}

// countFile is label's PIN file, read whole (from the copy kept when
// damaged), and its path.
func (b *software) countFile(label string) (counted, string, error) {
	pf, ok := pinFiles[label]
	if !ok {
		return nil, "", fmt.Errorf("no file keeps the wrong tries of %s", label)
	}
	f, path := pf.file(), pf.path(b.dir)
	_, err := statefile.ReadJSON(path, f)
	return f, path, err
}

// keepCount writes the count into label's counter file, in place, then
// into its PIN file beside what the store keeps there, where that is
// whole: an older release (the other boot slot's) reads it there.
func (b *software) keepCount(label string, failures int) {
	if path := b.triesFile(label); path != "" {
		_ = keepTries(path, failures)
	}
	if f, path, err := b.countFile(label); err == nil {
		*f.failures() = failures
		_ = writeJSONKeep(path, f)
	}
}

// countersPath is the software backend's counters: a file the state dir's
// going back takes back with it, and a factory reset deletes.
func (b *software) countersPath() string { return inClass(b.dir, datacrypt.DE, "counters.json") }

func (b *software) Counter(name string, inc bool) (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	counters := map[string]uint64{}
	if _, err := statefile.ReadJSON(b.countersPath(), &counters); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	if inc {
		counters[name]++
		if err := writeJSONKeep(b.countersPath(), counters); err != nil {
			return 0, err
		}
	}
	return counters[name], nil
}

func hashPIN(pepper []byte, pin string, salt []byte, iter int) []byte {
	m := hmac.New(sha256.New, pepper)
	m.Write([]byte(pin))
	k, _ := pbkdf2.Key(sha256.New, string(m.Sum(nil)), salt, iter, 32)
	return k
}

// A data key's blob (43-phone-partitions.md §11.4): dataKeyV2, the flags
// (dataKeyPIN), the PIN's salt and rounds (big-endian), the identifier of
// the wrap's own secdiscardable, the nonce and the master key sealed with
// AES-256-GCM under dataKEK, all before it bound in. The rounds are
// PINIterations: other rounds are another format, which a version reads
// before one writes it (§11.6), and a blob's own rounds are not trusted
// before it opens.
const (
	dataKeyV2         = 2
	dataKeyPIN        = 1
	dataKeyLen        = 64
	dataKeySD         = 8
	dataKeyHead       = 2 + 16 + 4 + dataKeySD
	secdiscardableLen = 16 << 10
)

// SecdiscardablePath is the random file the wrap of label's data key that
// id names mixes in whole: deleting 16 KiB is likelier to erase what
// unwraps it than deleting a short salt. Every wrap has its own, so that
// zeroing it leaves that wrap nothing to open with, whatever the disk
// still holds of it (RetireDataKeys).
func SecdiscardablePath(stateDir, label string, id []byte) string {
	return filepath.Join(DataKeysDir(stateDir), sdPrefix(label)+hex.EncodeToString(id))
}

func sdPrefix(label string) string { return "secdiscardable-" + label + "-" }

// isSecdiscardable: name is SecdiscardablePath's for a wrap of label's key.
func isSecdiscardable(name, label string) bool {
	id, ok := strings.CutPrefix(name, sdPrefix(label))
	_, err := hex.DecodeString(id)
	return ok && len(id) == 2*dataKeySD && err == nil
}

// newSecdiscardable makes the secdiscardable of a new wrap of label's key,
// synced before the wrap exists: its identifier and its bytes.
func (b *software) newSecdiscardable(label string) ([]byte, []byte, error) {
	id, sd := make([]byte, dataKeySD), make([]byte, secdiscardableLen)
	if _, err := rand.Read(id); err != nil {
		return nil, nil, err
	}
	if _, err := rand.Read(sd); err != nil {
		return nil, nil, err
	}
	return id, sd, statefile.Write(SecdiscardablePath(b.dir, label, id), sd, 0o600)
}

// secdiscardable is the bytes of the secdiscardable of label's wrap id.
func (b *software) secdiscardable(label string, id []byte) ([]byte, error) {
	path := SecdiscardablePath(b.dir, label, id)
	sd, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(sd) != secdiscardableLen {
		return nil, fmt.Errorf("corrupt %s", path)
	}
	return sd, nil
}

// dataKEK wraps k's data keys: the HMAC of k's secret over the SHA-512 of
// secdiscardable, and, unless pin is "", over pin stretched as a PIN's
// hash under its own label and salt, so the lock screen PIN's check value
// does not give it.
func (b *software) dataKEK(k Derived, pin string, salt []byte, iter int, sd []byte) []byte {
	sum := sha512.Sum512(sd)
	m := hmac.New(sha256.New, b.secret(k))
	m.Write(sum[:])
	if pin != "" {
		m.Write(hashPIN(b.secret(Derived{Label: k.Label + "-pin", Salt: k.Salt}), pin, salt, iter))
	}
	return m.Sum(nil)
}

func dataKeyGCM(kek []byte) cipher.AEAD {
	block, err := aes.NewCipher(kek)
	if err != nil {
		panic(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return gcm
}

func (b *software) dataRounds() int {
	if b.dataIter != 0 {
		return b.dataIter
	}
	return PINIterations
}

func dataKeyAD(k Derived, head []byte) []byte {
	return append([]byte("kario-data-key\x00"+k.Label+"\x00"), head...)
}

func (b *software) wrapData(k Derived, raw []byte, pin string) (DataKey, error) {
	head := make([]byte, dataKeyHead)
	head[0] = dataKeyV2
	salt, iter := head[2:18], 0
	if pin != "" {
		head[1] = dataKeyPIN
		if _, err := rand.Read(salt); err != nil {
			return DataKey{}, err
		}
		iter = b.dataRounds()
		binary.BigEndian.PutUint32(head[18:22], uint32(iter))
	}
	id, sd, err := b.newSecdiscardable(k.Label)
	if err != nil {
		return DataKey{}, err
	}
	copy(head[22:], id)
	kek := b.dataKEK(k, pin, salt, iter, sd)
	defer clear(kek)
	gcm := dataKeyGCM(kek)
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return DataKey{}, err
	}
	blob := gcm.Seal(append(head, nonce...), nonce, raw, dataKeyAD(k, head))
	return DataKey{Blob: b64.EncodeToString(blob), ID: datacrypt.KeyIdentifier(raw), PIN: pin != ""}, nil
}

// unwrapData is key's master key, which the caller clears after use.
func (b *software) unwrapData(k Derived, key DataKey, pin string) ([]byte, error) {
	blob, err := b64.DecodeString(key.Blob)
	if err != nil || len(blob) != dataKeyHead+12+dataKeyLen+16 || blob[0] != dataKeyV2 || blob[1]&^dataKeyPIN != 0 {
		return nil, errors.New("corrupt data key")
	}
	withPIN, iter := blob[1] == dataKeyPIN, int(binary.BigEndian.Uint32(blob[18:22]))
	switch {
	case withPIN != key.PIN || withPIN && iter != b.dataRounds() || !withPIN && iter != 0:
		return nil, errors.New("corrupt data key")
	case withPIN != (pin != ""):
		return nil, ErrDataKeyPIN
	}
	sd, err := b.secdiscardable(k.Label, blob[22:dataKeyHead])
	if err != nil {
		return nil, err
	}
	kek := b.dataKEK(k, pin, blob[2:18], iter, sd)
	defer clear(kek)
	gcm := dataKeyGCM(kek)
	nonce := blob[dataKeyHead : dataKeyHead+gcm.NonceSize()]
	raw, err := gcm.Open(nil, nonce, blob[dataKeyHead+gcm.NonceSize():], dataKeyAD(k, blob[:dataKeyHead]))
	if err != nil {
		return nil, ErrDataKeyPIN
	}
	if datacrypt.KeyIdentifier(raw) != key.ID {
		clear(raw)
		return nil, fmt.Errorf("corrupt data key: not the one %s names", key.ID)
	}
	return raw, nil
}

func (b *software) NewDataKey(k Derived, pin string) (DataKey, error) {
	raw := make([]byte, dataKeyLen)
	defer clear(raw)
	if _, err := rand.Read(raw); err != nil {
		return DataKey{}, err
	}
	return b.wrapData(k, raw, pin)
}

func (b *software) AddDataKey(k Derived, key DataKey, pin string, kern datacrypt.Kernel, mnt string) error {
	raw, err := b.unwrapData(k, key, pin)
	if err != nil {
		return err
	}
	defer clear(raw)
	id, err := kern.AddKey(mnt, raw)
	if err != nil {
		return err
	}
	if id != key.ID {
		return fmt.Errorf("the kernel names the data key %s, not %s", id, key.ID)
	}
	return nil
}

func (b *software) RewrapDataKey(k Derived, key DataKey, old, pin string) (DataKey, error) {
	raw, err := b.unwrapData(k, key, old)
	if err != nil {
		return DataKey{}, err
	}
	defer clear(raw)
	return b.wrapData(k, raw, pin)
}

// RetireDataKeys overwrites with zeros in place, syncs and removes every
// secdiscardable of k's label but keep's, then syncs their directory.
// keep's must be there: it is the one wrap that still opens.
func (b *software) RetireDataKeys(k Derived, keep DataKey) error {
	blob, err := b64.DecodeString(keep.Blob)
	if err != nil || len(blob) < dataKeyHead || blob[0] != dataKeyV2 {
		return errors.New("corrupt data key")
	}
	kept := SecdiscardablePath(b.dir, k.Label, blob[22:dataKeyHead])
	if _, err := os.Lstat(kept); err != nil {
		return err
	}
	dir := DataKeysDir(b.dir)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		if p != kept && e.Type().IsRegular() && isSecdiscardable(e.Name(), k.Label) {
			errs = append(errs, erase(p))
		}
	}
	statefile.SyncDir(dir)
	return errors.Join(errs...)
}

// erase overwrites the file at path with as many zeros as it holds, in
// place: a removed or replaced file's blocks read back from the partition
// until they are reused or discarded, an overwritten one's no longer.
// Synced, then removed.
func erase(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err == nil {
		_, err = f.Write(make([]byte, st.Size()))
	}
	if err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Remove(path)
}

// eraseThere is erase where path is there.
func eraseThere(path string) error {
	if err := erase(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
