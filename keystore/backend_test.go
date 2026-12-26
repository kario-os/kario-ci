package keystore

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/datacrypt/datacrypttest"
	"github.com/kario-os/kario/gm"
	"github.com/kario-os/kario/hal/fingerprint"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// deviceKey is the software backend's Ed25519 device key, for a test that
// forges what only the device signs.
func deviceKey(s *Store) ed25519.PrivateKey { return s.be.(*software).device }

// fakeBackend keeps its keys and secrets, the PINs' wrong tries, its
// counters and its tokens' key in memory, never in a file, and counts the
// calls to each method. A store over it that made, read or derived a key
// of its own would sign, seal or check a PIN with a key the fake never
// had, and what it gave out would not verify or open; one that kept a
// count would not have the fake's; one that made or checked a token
// itself would not have the fake's key. It checks the tokens it signs on
// itself, as a TA does, and knows what each app key was made for (made)
// as a TA's blob would tell it.
type fakeBackend struct {
	mu      sync.Mutex
	calls   map[string]int
	salts   [][]byte
	dev     ed25519.PrivateKey
	devSM2  *gm.PrivateKey
	devP256 *ecdsa.PrivateKey
	n       int
	app     map[string]any              // blob: ed25519.PrivateKey, *gm.PrivateKey or *ecdsa.PrivateKey
	made    map[string]KeyCert          // blob: what NewAppKey made it for
	push    map[string]*ecdh.PrivateKey // the handle a push key's file holds
	data    map[string]fakeData         // the handle a data key's file holds
	secrets map[string][]byte
	// tries: each PIN's by its label; their waits and the tokens' ages go
	// by at, the fake's own clock, as a TA's by the TEE's, which started
	// at born.
	tries    map[string]*fakeTries
	at, born time.Time
	counters map[string]uint64
	tok      []byte
	spent    map[uint64]bool
}

type fakeTries struct {
	failures int
	next     time.Time
}

var _ Backend = (*fakeBackend)(nil)

func newFakeBackend() *fakeBackend {
	now, tok := time.Now(), make([]byte, 32)
	rand.Read(tok)
	return &fakeBackend{calls: map[string]int{}, app: map[string]any{}, made: map[string]KeyCert{}, push: map[string]*ecdh.PrivateKey{},
		data: map[string]fakeData{}, secrets: map[string][]byte{}, tries: map[string]*fakeTries{}, at: now, born: now, counters: map[string]uint64{}, tok: tok,
		spent: map[uint64]bool{}}
}

func (f *fakeBackend) pass(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.at = f.at.Add(d)
}

// call counts a call to the method and takes f.mu, which the method
// releases.
func (f *fakeBackend) call(method string) {
	f.mu.Lock()
	f.calls[method]++
}

func (f *fakeBackend) Level() string {
	f.call("Level")
	defer f.mu.Unlock()
	return "fake"
}

func (f *fakeBackend) DeviceLevel(alg string) string {
	f.call("DeviceLevel")
	defer f.mu.Unlock()
	return "fake-device"
}

func (f *fakeBackend) DeviceKey(alg string) ([]byte, bool, error) {
	f.call("DeviceKey")
	defer f.mu.Unlock()
	var err error
	switch alg {
	case "":
		fresh := f.dev == nil
		if fresh {
			if _, f.dev, err = ed25519.GenerateKey(rand.Reader); err != nil {
				return nil, false, err
			}
		}
		return f.dev.Public().(ed25519.PublicKey), fresh, nil
	case AlgSM2:
		fresh := f.devSM2 == nil
		if fresh {
			if f.devSM2, err = gm.GenerateKey(rand.Reader); err != nil {
				return nil, false, err
			}
		}
		return f.devSM2.PublicKey.Bytes(), fresh, nil
	case AlgP256:
		fresh := f.devP256 == nil
		if fresh {
			if f.devP256, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
				return nil, false, err
			}
		}
		pub, err := f.devP256.PublicKey.Bytes()
		return pub, fresh, err
	}
	return nil, false, fmt.Errorf("unknown key algorithm %q", alg)
}

func (f *fakeBackend) id() string { return DeviceIDFor(f.dev.Public().(ed25519.PublicKey)) }

func (f *fakeBackend) sign(alg string, msg []byte) (string, error) {
	switch alg {
	case AlgSM2:
		sig, err := gm.Sign(rand.Reader, f.devSM2, gm.DefaultUID, msg)
		return b64.EncodeToString(sig), err
	case AlgP256:
		return fakeSignP256(f.devP256, msg)
	}
	return b64.EncodeToString(ed25519.Sign(f.dev, msg)), nil
}

// fakeSignP256 is r||s over SHA-256(msg), as a TA's TEE_ALG_ECDSA_P256
// gives it.
func fakeSignP256(k *ecdsa.PrivateKey, msg []byte) (string, error) {
	h := sha256.Sum256(msg)
	r, s, err := ecdsa.Sign(rand.Reader, k, h[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return b64.EncodeToString(sig), nil
}

func (f *fakeBackend) Attest(alg string, st Statement) (AttestSigs, error) {
	f.call("Attest")
	defer f.mu.Unlock()
	a := AttestSigs{Boot: st.Boot}
	var err error
	pub := b64.EncodeToString(f.dev.Public().(ed25519.PublicKey))
	if a.Sig, err = f.sign(alg, statementMsg(f.id(), st, pub, b64.EncodeToString(f.devSM2.PublicKey.Bytes()), p256Pub(&f.devP256.PublicKey))); err != nil || st.Signals == nil {
		return a, err
	}
	if a.SigSignals, err = f.sign(alg, AttestSignalsMsg(f.id(), st.App, st.Nonce, st.Boot, *st.Signals)); err != nil || !signalsV2(*st.Signals) {
		return a, err
	}
	a.SigSignalsV2, err = f.sign(alg, AttestSignalsMsgV2(f.id(), st.App, st.Nonce, st.Boot, *st.Signals))
	return a, err
}

func (f *fakeBackend) NewAppKey(alg string, c KeyCert) (AppKey, error) {
	f.call("NewAppKey")
	defer f.mu.Unlock()
	f.n++
	k := AppKey{Blob: fmt.Sprintf("fake-app-%d", f.n)}
	switch alg {
	case AlgSM2:
		priv, err := gm.GenerateKey(rand.Reader)
		if err != nil {
			return AppKey{}, err
		}
		f.app[k.Blob], k.Pub = priv, b64.EncodeToString(priv.PublicKey.Bytes())
	case AlgP256:
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return AppKey{}, err
		}
		pub, _ := priv.PublicKey.Bytes()
		f.app[k.Blob], k.Pub = priv, b64.EncodeToString(pub)
	default:
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return AppKey{}, err
		}
		f.app[k.Blob], k.Pub = priv, b64.EncodeToString(pub)
	}
	var err error
	k.Cert, err = f.sign(alg, f.certMsg(alg, c, k.Pub))
	f.made[k.Blob] = c
	return k, err
}

func (f *fakeBackend) certMsg(alg string, c KeyCert, pub string) []byte {
	if c.Bio {
		return AppKeyCertMsgBio(f.id(), c.App, c.Alias, alg, pub)
	}
	return AppKeyCertMsgAlg(f.id(), c.App, c.Alias, alg, c.UserAuth, pub)
}

// RebindAppKey hands the key a new blob, as a TA wrapping it anew would:
// the old one signs no more.
func (f *fakeBackend) RebindAppKey(alg string, k AppKey, c KeyCert, app string) (AppKey, error) {
	f.call("RebindAppKey")
	defer f.mu.Unlock()
	if made, ok := f.made[k.Blob]; !ok || made != c {
		return AppKey{}, fmt.Errorf("%w: no %s app key %q made for %+v", ErrForeignKey, algName(alg), k.Blob, c)
	}
	f.n++
	old := k.Blob
	k.Blob, c.App = fmt.Sprintf("fake-app-%d", f.n), app
	f.app[k.Blob], f.made[k.Blob] = f.app[old], c
	delete(f.app, old)
	delete(f.made, old)
	var err error
	k.Cert, err = f.sign(alg, f.certMsg(alg, c, k.Pub))
	return k, err
}

func (f *fakeBackend) SignApp(alg string, k AppKey, c KeyCert, token string, msg []byte) (string, error) {
	f.call("SignApp")
	defer f.mu.Unlock()
	if made, ok := f.made[k.Blob]; !ok || made != c {
		return "", fmt.Errorf("no %s app key %q made for %+v", algName(alg), k.Blob, c)
	}
	if want := keyAuth(c); want != 0 {
		t, age, err := f.checkToken(token)
		switch {
		case err != nil:
			return "", err
		case t.Type != want || t.Challenge == 0 || f.spent[t.Challenge]:
			return "", ErrBadToken
		case age > bioTokenFor:
			return "", fmt.Errorf("%w: expired", ErrBadToken)
		}
		f.spent[t.Challenge] = true
	}
	switch key := f.app[k.Blob].(type) {
	case ed25519.PrivateKey:
		if alg == "" {
			return b64.EncodeToString(ed25519.Sign(key, msg)), nil
		}
	case *gm.PrivateKey:
		if alg == AlgSM2 {
			sig, err := gm.Sign(rand.Reader, key, gm.DefaultUID, msg)
			return b64.EncodeToString(sig), err
		}
	case *ecdsa.PrivateKey:
		if alg == AlgP256 {
			return fakeSignP256(key, msg)
		}
	}
	return "", fmt.Errorf("no %s app key %q", algName(alg), k.Blob)
}

// mint makes t a token under the fake's key, stamped by its clock; call
// with f.mu held.
func (f *fakeBackend) mint(t AuthToken) string {
	t.Time = uint64(f.at.Sub(f.born).Milliseconds())
	body := t.bytes()
	m := hmac.New(sha256.New, f.tok)
	m.Write(body)
	return b64.EncodeToString(m.Sum(body))
}

// checkToken: call with f.mu held.
func (f *fakeBackend) checkToken(token string) (AuthToken, time.Duration, error) {
	t, body, mac, err := readToken(token)
	if err != nil {
		return AuthToken{}, 0, err
	}
	m := hmac.New(sha256.New, f.tok)
	m.Write(body)
	age := f.at.Sub(f.born) - time.Duration(t.Time)*time.Millisecond
	if !hmac.Equal(m.Sum(nil), mac) || age < 0 {
		return AuthToken{}, 0, ErrBadToken
	}
	return t, age, nil
}

func (f *fakeBackend) CheckToken(token string) (AuthToken, time.Duration, error) {
	f.call("CheckToken")
	defer f.mu.Unlock()
	return f.checkToken(token)
}

func (f *fakeBackend) Match(k Derived, match func(fingerprint.Template, fingerprint.Sample) bool, sample fingerprint.Sample, fingers []SealedFinger, challenge, user uint64) (uint64, string, error) {
	f.call("Match")
	defer f.mu.Unlock()
	gcm := f.aead(k)
	for _, fp := range fingers {
		if len(fp.Template) < gcm.NonceSize() {
			continue
		}
		if t, err := gcm.Open(nil, fp.Template[:gcm.NonceSize()], fp.Template[gcm.NonceSize():], nil); err == nil && match(t, sample) {
			return fp.ID, f.mint(AuthToken{Challenge: challenge, User: user, AuthID: fp.ID, Type: AuthFingerprint}), nil
		}
	}
	return 0, "", nil
}

// pushAt is the push key whose handle the file at path holds, or nil.
func (f *fakeBackend) pushAt(path string) *ecdh.PrivateKey {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return f.push[string(raw)]
}

func (f *fakeBackend) newPush(path string) (string, error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	f.n++
	h := fmt.Sprintf("fake-push-%d", f.n)
	f.push[h] = k
	return push.PublicKey(k), statefile.Write(path, []byte(h), 0o600)
}

func (f *fakeBackend) PushKey(path string) (string, error) {
	f.call("PushKey")
	defer f.mu.Unlock()
	if k := f.pushAt(path); k != nil {
		return push.PublicKey(k), nil
	}
	return f.newPush(path)
}

func (f *fakeBackend) RotatePush(cur, prev string) (string, error) {
	f.call("RotatePush")
	defer f.mu.Unlock()
	if raw, err := os.ReadFile(cur); err == nil {
		if err := statefile.Write(prev, raw, 0o600); err != nil {
			return "", err
		}
	}
	return f.newPush(cur)
}

func (f *fakeBackend) OpenPush(cur, prev, sealed string) ([]byte, error) {
	f.call("OpenPush")
	defer f.mu.Unlock()
	for _, p := range []string{cur, prev} {
		if k := f.pushAt(p); k != nil {
			if plain, err := push.Open(k, sealed); err == nil {
				return plain, nil
			}
		}
	}
	return nil, errors.New("no push key opens it")
}

// secret is k's key: random, made on its first use.
func (f *fakeBackend) secret(k Derived) []byte {
	f.salts = append(f.salts, k.Salt)
	name := k.Label + "\x00" + hex.EncodeToString(k.Salt) + "\x00" + hex.EncodeToString(k.Context)
	key, ok := f.secrets[name]
	if !ok {
		key = make([]byte, 32)
		rand.Read(key)
		f.secrets[name] = key
	}
	return key
}

func (f *fakeBackend) aead(k Derived) cipher.AEAD {
	block, err := aes.NewCipher(f.secret(k))
	if err != nil {
		panic(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return gcm
}

func (f *fakeBackend) Seal(k Derived, plain, ad []byte) ([]byte, error) {
	f.call("Seal")
	defer f.mu.Unlock()
	gcm := f.aead(k)
	nonce := make([]byte, gcm.NonceSize())
	rand.Read(nonce)
	return gcm.Seal(nonce, nonce, plain, ad), nil
}

func (f *fakeBackend) Open(k Derived, sealed, ad []byte) ([]byte, error) {
	f.call("Open")
	defer f.mu.Unlock()
	gcm := f.aead(k)
	if len(sealed) < gcm.NonceSize() {
		return nil, errShortSealed
	}
	return gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], ad)
}

func (f *fakeBackend) KeyID(k Derived) []byte {
	f.call("KeyID")
	defer f.mu.Unlock()
	sum := sha256.Sum256(f.secret(k))
	return sum[:sealKIDLen]
}

func (f *fakeBackend) pinHash(k Derived, pin string, salt []byte) string {
	m := hmac.New(sha256.New, f.secret(k))
	m.Write(salt)
	m.Write([]byte(pin))
	return hex.EncodeToString(m.Sum(nil))
}

func (f *fakeBackend) EnrollPIN(k Derived, pin string, iter int) (PINRecord, error) {
	f.call("EnrollPIN")
	defer f.mu.Unlock()
	salt := make([]byte, 16)
	rand.Read(salt)
	delete(f.tries, k.Label)
	return PINRecord{Salt: hex.EncodeToString(salt), Hash: f.pinHash(k, pin, salt), Iter: iter}, nil
}

func (f *fakeBackend) triesOf(label string) *fakeTries {
	t := f.tries[label]
	if t == nil {
		t = &fakeTries{}
		f.tries[label] = t
	}
	return t
}

func (f *fakeBackend) CheckPIN(k Derived, pin string, rec PINRecord, challenge uint64) (PINResult, error) {
	f.call("CheckPIN")
	defer f.mu.Unlock()
	t := f.triesOf(k.Label)
	if wait := t.next.Sub(f.at); wait > 0 {
		return PINResult{Failures: t.failures, WaitMS: waitMS(wait)}, nil
	}
	t.failures++
	salt, _ := hex.DecodeString(rec.Salt)
	right := pin != "" && !rec.Legacy && (rec.Default && pin == DefaultPIN || !rec.Default && hmac.Equal([]byte(f.pinHash(k, pin, salt)), []byte(rec.Hash)))
	if !right {
		t.next = f.at.Add(pinDelay(t.failures))
		return wrongTry(t.failures), nil
	}
	t.failures, t.next = 0, time.Time{}
	r := PINResult{OK: true}
	if typ := pinAuth[k.Label]; typ != 0 {
		r.Token = f.mint(AuthToken{Challenge: challenge, User: rec.User, Type: typ})
	}
	return r, nil
}

func (f *fakeBackend) PINTries(k Derived) PINResult {
	f.call("PINTries")
	defer f.mu.Unlock()
	t := f.triesOf(k.Label)
	r := PINResult{Failures: t.failures}
	if wait := t.next.Sub(f.at); wait > 0 {
		r.WaitMS = waitMS(wait)
	}
	return r
}

func (f *fakeBackend) Counter(name string, inc bool) (uint64, error) {
	f.call("Counter")
	defer f.mu.Unlock()
	if inc {
		f.counters[name]++
	}
	return f.counters[name], nil
}

// fakeData is a data key the fake keeps for the handle its file holds:
// the raw key, the secret it is under (secret's name) and the PIN.
type fakeData struct {
	raw   []byte
	under string
	pin   string
}

func (f *fakeBackend) wrapData(k Derived, raw []byte, pin string) DataKey {
	f.secret(k)
	f.n++
	h := fmt.Sprintf("fake-data-%d", f.n)
	f.data[h] = fakeData{raw: raw, under: k.Label + "\x00" + hex.EncodeToString(k.Salt), pin: pin}
	return DataKey{Blob: h, ID: datacrypt.KeyIdentifier(raw), PIN: pin != ""}
}

func (f *fakeBackend) unwrapData(k Derived, key DataKey, pin string) ([]byte, error) {
	f.secret(k)
	d, ok := f.data[key.Blob]
	if !ok || d.under != k.Label+"\x00"+hex.EncodeToString(k.Salt) || d.pin != pin {
		return nil, ErrDataKeyPIN
	}
	return d.raw, nil
}

func (f *fakeBackend) NewDataKey(k Derived, pin string) (DataKey, error) {
	f.call("NewDataKey")
	defer f.mu.Unlock()
	raw := make([]byte, 64)
	rand.Read(raw)
	return f.wrapData(k, raw, pin), nil
}

func (f *fakeBackend) AddDataKey(k Derived, key DataKey, pin string, kern datacrypt.Kernel, mnt string) error {
	f.call("AddDataKey")
	defer f.mu.Unlock()
	raw, err := f.unwrapData(k, key, pin)
	if err != nil {
		return err
	}
	if id, err := kern.AddKey(mnt, raw); err != nil || id != key.ID {
		return fmt.Errorf("the kernel's %s: %v", id, err)
	}
	return nil
}

func (f *fakeBackend) RewrapDataKey(k Derived, key DataKey, old, pin string) (DataKey, error) {
	f.call("RewrapDataKey")
	defer f.mu.Unlock()
	raw, err := f.unwrapData(k, key, old)
	if err != nil {
		return DataKey{}, err
	}
	return f.wrapData(k, raw, pin), nil
}

func (f *fakeBackend) RetireDataKeys(k Derived, keep DataKey) error {
	f.call("RetireDataKeys")
	defer f.mu.Unlock()
	under := k.Label + "\x00" + hex.EncodeToString(k.Salt)
	for h, d := range f.data {
		if d.under == under && h != keep.Blob {
			delete(f.data, h)
		}
	}
	return nil
}

// lockOver is openLock's store over be.
func lockOver(t *testing.T, dir string, be Backend) *lockStore {
	t.Helper()
	return lockWith(t, dir, func(*lockStore) Backend { return be })
}

// Every key and secret is the backend's: over one that keeps them in
// memory, the store signs, attests, seals, opens push data and checks
// PINs with them alone, writes none of them, and another backend's store
// over the same files opens nothing.
func TestStoreOverAFakeBackend(t *testing.T) {
	dir := t.TempDir()
	fb := newFakeBackend()
	ls := lockOver(t, dir, fb)
	root, err := LoadRootPub(RootPubPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	const app, prompt, payload = "com.example.pay", "Pay Morning Light Cafe ¥18.00", `{"amount":1800}`
	for _, alg := range []string{"", AlgSM2, AlgP256} {
		name := algName(alg)
		codes, pay, nonce := "codes-"+name, "pay-"+name, "n-"+name
		p, err := ls.Sign(app, codes, alg, payload)
		if err != nil {
			t.Fatalf("%s sign: %v", name, err)
		}
		if err := VerifySign(root, p, app, codes, payload); err != nil || p.Security != ui.SecuritySoftware {
			t.Fatalf("%s sign: %v %q", name, err, p.Security)
		}
		if p, _, err = ls.Confirm(app, pay, alg, prompt, payload, DefaultPIN); err != nil {
			t.Fatalf("%s confirm: %v", name, err)
		}
		if err := VerifyConfirm(root, p, app, pay, prompt, payload); err != nil {
			t.Fatalf("%s confirm: %v", name, err)
		}
		a, err := ls.AttestWith(app, nonce, alg, ui.AttestSignals{DevInstall: true, DevKey: "dev"})
		if err != nil {
			t.Fatalf("%s attest: %v", name, err)
		}
		if err := VerifyAttestation(root, a, app, nonce); err != nil || a.SigSignals == "" || a.SigSignalsV2 == "" || a.Security != ui.SecuritySoftware {
			t.Fatalf("%s attest: %v %+v", name, err, a)
		}
		from, to := app+"/old-"+name, app+"/new-"+name
		before, _, err := ls.Confirm(from, pay, alg, prompt, payload, DefaultPIN)
		if err != nil {
			t.Fatalf("%s confirm as %s: %v", name, from, err)
		}
		if moved, err := ls.Rename(from, to); err != nil || !slices.Equal(moved, []string{pay}) {
			t.Fatalf("%s rename: %v %v", name, moved, err)
		}
		after, _, err := ls.Confirm(to, pay, alg, prompt, payload, DefaultPIN)
		if err != nil || after.AppPub != before.AppPub {
			t.Fatalf("%s confirm as %s after the rename: %v (the same key: %v)", name, to, err, err == nil && after.AppPub == before.AppPub)
		}
		if err := VerifyConfirm(root, after, to, pay, prompt, payload); err != nil {
			t.Fatalf("%s confirm as %s after the rename: %v", name, to, err)
		}
	}

	sealed, err := ls.Seal(app, "notes", []byte("kept"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ls.Unseal(app, "notes", sealed); err != nil || string(got) != "kept" {
		t.Fatalf("unseal: %q %v", got, err)
	}
	secret, err := ls.SealSecret("wifi", []byte("hunter2"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ls.OpenSecret("wifi", secret); err != nil || string(got) != "hunter2" {
		t.Fatalf("open secret: %q %v", got, err)
	}

	pub, err := ls.PushKey(app)
	if err != nil {
		t.Fatal(err)
	}
	first, err := push.Seal(pub, []byte("first"))
	if err != nil {
		t.Fatal(err)
	}
	pub2, err := ls.RotatePush(app)
	if err != nil || pub2 == pub {
		t.Fatalf("rotate: %v", err)
	}
	second, err := push.Seal(pub2, []byte("second"))
	if err != nil {
		t.Fatal(err)
	}
	for msg, want := range map[string]string{first: "first", second: "second"} {
		if got, err := ls.OpenPush(app, msg); err != nil || string(got) != want {
			t.Fatalf("push %s: %q %v", want, got, err)
		}
	}

	if r, err := ls.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatalf("lock PIN: %+v %v", r, err)
	}
	if r, _ := ls.VerifyLockPIN("1357", 0); r.OK {
		t.Fatal("a wrong lock PIN")
	}
	if r, err := ls.SetParentPIN("", "1357"); err != nil || !r.OK {
		t.Fatalf("parental PIN: %+v %v", r, err)
	}
	if r, err := ls.ResetParentPIN("9753"); err != nil || !r.OK {
		t.Fatalf("parental PIN reset: %+v %v", r, err)
	}
	if r, err := ls.VerifyParentPIN("9753"); err != nil || !r.OK {
		t.Fatalf("parental PIN after the reset: %+v %v", r, err)
	}
	ls.enrol(t, "2468", "thumb", "Thumb")
	if err := ls.EnsureBioKey(app, "pay-bio", ""); err != nil {
		t.Fatal(err)
	}
	ls.CancelSensor()
	ls.press("thumb")
	r, err := ls.Authenticate(context.Background(), app, "pay-bio")
	if err != nil || !r.Match {
		t.Fatalf("match: %+v %v", r, err)
	}
	p, err := ls.ConfirmBio(app, "pay-bio", "", prompt, payload, r.Token)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyConfirm(root, p, app, "pay-bio", prompt, payload); err != nil || !p.Bio {
		t.Fatalf("biometric proof: %v %+v", err, p)
	}

	// The fake checks the tokens itself: with the store's checks passed by
	// (proof is the store's way to SignApp), the fingerprint-bound key and
	// the payment PIN's sign on none but a fresh one the fake made for
	// their act, each once, and not as another kind of key.
	ls.lk.mu.Lock()
	set := ls.lk.fp.Set
	ls.lk.mu.Unlock()
	ls.mu.Lock()
	bio, err := ls.readBioKey(app, "pay-bio", set)
	if err != nil {
		ls.mu.Unlock()
		t.Fatal(err)
	}
	payKey, err := ls.key(app, "pay-ed25519", true, "")
	ls.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	proof := func(k *appKey, alias, token string) error {
		ls.mu.Lock()
		defer ls.mu.Unlock()
		_, err := ls.proof(app, alias, k, ConfirmDigestAlg("", app, alias, prompt, payload), token)
		return err
	}
	ls.press("thumb")
	match, err := ls.Authenticate(context.Background(), app, "pay-bio")
	if err != nil || !match.Match {
		t.Fatalf("match: %+v %v", match, err)
	}
	unlock := ls.touch(t, "thumb")
	lockToken, err := ls.VerifyLockPIN("2468", random64())
	if err != nil || lockToken.Token == "" {
		t.Fatalf("lock PIN: %+v %v", lockToken, err)
	}
	forged := newFakeBackend().mint(AuthToken{Challenge: random64(), Type: AuthFingerprint})
	for what, token := range map[string]string{"no token": "", "a token of another backend's": forged,
		"an unlock's match": unlock.Token, "the lock-screen PIN's token": lockToken.Token} {
		if err := proof(bio, "pay-bio", token); !errors.Is(err, ErrBadToken) {
			t.Errorf("the fingerprint-bound key signed on %s: %v", what, err)
		}
		if err := proof(payKey, "pay-ed25519", token); !errors.Is(err, ErrBadToken) {
			t.Errorf("the payment PIN's key signed on %s: %v", what, err)
		}
	}
	if err := proof(payKey, "pay-ed25519", match.Token); !errors.Is(err, ErrBadToken) {
		t.Errorf("the payment PIN's key signed on a match: %v", err)
	}
	if _, err := ls.ConfirmBio(app, "pay-bio", "", prompt, payload, forged); !errors.Is(err, ErrBadToken) {
		t.Errorf("the store took another backend's token: %v", err)
	}
	plain := *bio
	plain.UserAuth, plain.Bio = false, false
	if err := proof(&plain, "pay-bio", ""); err == nil {
		t.Error("the fingerprint-bound key signed as a plain one")
	}
	if err := proof(bio, "pay-bio", match.Token); err != nil {
		t.Fatalf("the match's token: %v", err)
	}
	if err := proof(bio, "pay-bio", match.Token); !errors.Is(err, ErrBadToken) {
		t.Errorf("a match's token signed twice: %v", err)
	}
	ls.press("thumb")
	stale, err := ls.Authenticate(context.Background(), app, "pay-bio")
	if err != nil || !stale.Match {
		t.Fatalf("match: %+v %v", stale, err)
	}
	fb.pass(bioTokenFor + time.Second)
	if err := proof(bio, "pay-bio", stale.Token); !errors.Is(err, ErrBadToken) {
		t.Errorf("a token the fake's clock made stale signed: %v", err)
	}
	if _, err := ls.ConfirmBio(app, "pay-bio", "", prompt, payload, stale.Token); !errors.Is(err, ErrBadToken) {
		t.Errorf("the store took a token the fake's clock made stale: %v", err)
	}
	if _, r, err := ls.Confirm(app, "pay-ed25519", "", prompt, payload, DefaultPIN); err != nil || !r.OK {
		t.Fatalf("the payment PIN's token: %+v %v", r, err)
	}
	if r, err := ls.SetPayPIN(DefaultPIN, "135790"); err != nil || !r.OK {
		t.Fatalf("payment PIN: %+v %v", r, err)
	}
	if _, r, err := ls.Confirm(app, "pay-ed25519", "", prompt, payload, "135790"); err != nil || !r.OK {
		t.Fatalf("the new payment PIN: %+v %v", r, err)
	}
	for range 5 {
		ls.VerifyLockPIN("1357", 0)
		ls.VerifyParentPIN("1357")
		confirmPay(ls, "000000")
	}
	if r, _ := ls.VerifyLockPIN("2468", 0); r.OK || r.Failures != 5 || r.WaitMS != 30_000 {
		t.Fatalf("the right lock PIN during the fake's wait: %+v", r)
	}
	fb.pass(10 * time.Second)
	if l, pa, py := ls.LockStatus(), ls.ParentStatus(), ls.PayStatus(); l.Failures != 5 || l.WaitMS != 20_000 ||
		pa.Failures != 5 || pa.WaitMS != 20_000 || py.Failures != 5 || py.WaitMS != 20_000 {
		t.Fatalf("the fake's counts: lock %+v, parental %+v, payment %+v", l, pa, py)
	}
	for _, want := range []uint64{1, 2} {
		if n, err := ls.Counter("anti-theft", true); err != nil || n != want {
			t.Fatalf("the counter: %d %v, want %d", n, err, want)
		}
	}
	if _, err := ls.Counter("../x", true); err == nil {
		t.Error("a counter named ../x")
	}
	if st := ls.LockStatus(); st.Security != "fake" {
		t.Errorf("lock status: %+v", st)
	}
	ls.CancelSensor()

	ca, err := LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, devPub, devPubSM2 := ls.CSR()
	csr := CSR{DeviceID: id, DevicePub: devPub, DevicePubSM2: devPubSM2, DevicePubP256: ls.DevicePubP256()}
	if tee, err := ca.CertifySecurity(csr, ui.SecurityTEE); err != nil || ls.InstallDeviceCerts(tee) == nil {
		t.Errorf("a tee certificate installed beside a backend whose device keys are fake-device: %v", err)
	}
	certs, err := ca.Certify(csr)
	if err != nil {
		t.Fatal(err)
	}
	if teeP256, err := ca.CertifyLevels(csr, Levels{Ed25519: ui.SecuritySoftware, SM2: ui.SecuritySoftware, P256: ui.SecurityTEE}); err != nil || ls.InstallDeviceCerts(teeP256) == nil {
		t.Errorf("a tee P-256 certificate installed beside a backend whose device keys are fake-device: %v", err)
	}
	if err := ls.InstallDeviceCerts(certs); err != nil {
		t.Fatal(err)
	}
	if root, err = LoadRootPub(RootPubPath(dir)); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"device.key", "device-sm2.key", "device-p256.key"} {
		if _, err := os.Stat(filepath.Join(dir, "keystore", name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("keystore/%s beside a backend that keeps the device keys: %v", name, err)
		}
	}
	var k appKey
	raw, err := os.ReadFile(filepath.Join(dir, "keystore", "apps", app, "codes-ed25519.json"))
	if err != nil || json.Unmarshal(raw, &k) != nil || !strings.HasPrefix(k.Priv, "fake-app-") {
		t.Errorf("an app key's file holds more than the backend's blob: %s %v", raw, err)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "keystore", "push", app+".key")); err != nil || !strings.HasPrefix(string(raw), "fake-push-") {
		t.Errorf("a push key's file holds more than the backend's handle: %v", err)
	}
	for _, p := range []string{LockPath(dir), ParentPath(dir), PayPath(dir)} {
		for _, f := range []string{p, p + statefile.Bak} {
			if raw, err := os.ReadFile(f); err != nil || bytes.Contains(raw, []byte("failures")) {
				t.Errorf("%s beside a backend that keeps the wrong tries: %s %v", f, raw, err)
			}
		}
		if _, err := os.Lstat(triesPath(p)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a counter file beside a backend that keeps the wrong tries: %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "keystore", "counters.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a counters file beside a backend that keeps the counters: %v", err)
	}

	kern, mnt := datacrypttest.New(), t.TempDir()
	dk := ls.DataKeys()
	de, err := dk.Ensure(datacrypt.DE)
	if err != nil {
		t.Fatal(err)
	}
	ce, err := dk.Ensure(datacrypt.CE)
	if err != nil || ce == de {
		t.Fatalf("the credential class's key %s (the device class's %s): %v", ce, de, err)
	}
	if id, err := dk.Add(datacrypt.DE, "", kern, mnt); err != nil || id != de || kern.Key(de) == nil {
		t.Fatalf("the device class's key added: %s %v", id, err)
	}
	unpinned, err := dk.Current(datacrypt.CE)
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.ChangePIN("", "2468", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := dk.Add(datacrypt.CE, "", kern, mnt); !errors.Is(err, ErrDataKeyPIN) || kern.Key(ce) != nil {
		t.Fatalf("the credential class's key added without its PIN: %v", err)
	}
	fb.mu.Lock()
	_, left := fb.data[unpinned.Blob]
	fb.mu.Unlock()
	if left {
		t.Error("the wrap under no PIN still opens in the backend after the PIN change")
	}
	if id, err := dk.Add(datacrypt.CE, "2468", kern, mnt); err != nil || id != ce || kern.Key(ce) == nil {
		t.Fatalf("the credential class's key added: %s %v", id, err)
	}
	for _, class := range []string{datacrypt.DE, datacrypt.CE} {
		var key DataKey
		raw, err := os.ReadFile(filepath.Join(DataKeysDir(dir), class+".json"))
		if err != nil || json.Unmarshal(raw, &key) != nil || !strings.HasPrefix(key.Blob, "fake-data-") {
			t.Errorf("a data key's file holds more than the backend's handle: %s %v", raw, err)
		}
	}
	if sds, err := filepath.Glob(filepath.Join(DataKeysDir(dir), "secdiscardable*")); len(sds) != 0 || err != nil {
		t.Errorf("a secdiscardable beside a backend that wraps the data keys: %q %v", sds, err)
	}

	salt, err := os.ReadFile(DataSaltPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	fb.mu.Lock()
	for _, s := range fb.salts {
		if !bytes.Equal(s, salt) {
			t.Errorf("a secret derived without the data salt: %x", s)
			break
		}
	}
	backend := reflect.TypeFor[Backend]()
	for i := range backend.NumMethod() {
		if m := backend.Method(i).Name; fb.calls[m] == 0 {
			t.Errorf("the store never called %s", m)
		}
	}
	fb.mu.Unlock()

	again := lockOver(t, dir, fb)
	if got, err := again.Unseal(app, "notes", sealed); err != nil || string(got) != "kept" {
		t.Fatalf("unseal after a restart: %q %v", got, err)
	}
	if got, err := again.OpenSecret("wifi", secret); err != nil || string(got) != "hunter2" {
		t.Fatalf("open secret after a restart: %q %v", got, err)
	}
	if l := again.LockStatus(); l.Failures != 5 || l.WaitMS != 20_000 {
		t.Fatalf("the lock PIN's count after a restart over the same fake: %+v", l)
	}
	if r, _ := again.VerifyLockPIN("2468", 0); r.OK || r.WaitMS != 20_000 {
		t.Fatalf("a restart over the fake skipped its wait: %+v", r)
	}
	fb.pass(20 * time.Second)
	if r, err := again.VerifyLockPIN("2468", 0); err != nil || !r.OK {
		t.Fatalf("lock PIN after a restart: %+v %v", r, err)
	}
	if r, err := again.VerifyParentPIN("9753"); err != nil || !r.OK {
		t.Fatalf("parental PIN after a restart: %+v %v", r, err)
	}
	if r, err := confirmPay(again, "135790"); err != nil || !r.OK {
		t.Fatalf("payment PIN after a restart: %+v %v", r, err)
	}
	if l, pa, py := again.LockStatus(), again.ParentStatus(), again.PayStatus(); l.Failures != 0 || pa.Failures != 0 || py.Failures != 0 {
		t.Fatalf("right PINs left wrong tries: lock %+v, parental %+v, payment %+v", l, pa, py)
	}
	if n, err := again.Counter("anti-theft", false); err != nil || n != 2 {
		t.Fatalf("the counter after a restart: %d %v", n, err)
	}
	if p, err := again.Sign(app, "codes-ed25519", "", payload); err != nil || VerifySign(root, p, app, "codes-ed25519", payload) != nil {
		t.Fatalf("sign after a restart: %v", err)
	}
	if p, err := again.Sign(app, "codes-p256", AlgP256, payload); err != nil || VerifySign(root, p, app, "codes-p256", payload) != nil {
		t.Fatalf("P-256 sign after the CA's certificates and a restart: %v", err)
	}
	again.CancelSensor()

	other := lockOver(t, dir, newFakeBackend())
	if _, err := other.Unseal(app, "notes", sealed); !errors.Is(err, ErrSealGone) {
		t.Errorf("another backend unseals: %v", err)
	}
	if _, err := other.OpenSecret("wifi", secret); !errors.Is(err, ErrNotSealed) {
		t.Errorf("another backend opens a secret: %v", err)
	}
	if r, _ := other.VerifyLockPIN("2468", 0); r.OK {
		t.Error("another backend takes the lock PIN")
	}
	if _, err := other.OpenPush(app, second); err == nil {
		t.Error("another backend opens push data")
	}
	if _, err := other.Sign(app, "codes-ed25519", "", payload); err == nil {
		t.Error("another backend signs with the app's key")
	}
	if n, err := other.Counter("anti-theft", false); err != nil || n != 0 {
		t.Errorf("another backend's counter: %d %v", n, err)
	}
	otherKern := datacrypttest.New()
	for class, pin := range map[string]string{datacrypt.DE: "", datacrypt.CE: "2468"} {
		if _, err := other.DataKeys().Add(class, pin, otherKern, mnt); err == nil || otherKern.Added != 0 {
			t.Errorf("another backend adds the %s key: %v", class, err)
		}
	}
	other.CancelSensor()
}
