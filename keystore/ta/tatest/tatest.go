// Package tatest is Kario's TA's data keys and PINs (tee/ta/kario/
// include/kario_ta.h: ta.CmdDataNew and the rest) in memory, for tests:
// what the TA computes, in Go, with maps for its storage, HUK for what
// OP-TEE derives for it from the hardware unique key, and a clock for the
// TEE's system time, which starts again at every boot (Reboot). A Data is
// one phone's TA.
package tatest

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/keystore/ta"
)

// kario_ta.h's KARIO_TA_DATA_KEK.
const kekLabel = "kario-data-kek"

const (
	secretLen = 32
	nonceLen  = 12
)

// Data is the TA's data keys on one phone.
type Data struct {
	mu sync.Mutex
	// HUK is what the TA's key derivation starts from (32 bytes).
	HUK []byte
	// Rand is the TA's random numbers.
	Rand io.Reader
	// Fail, when set, is every command's error.
	Fail error
	// Shared is a TA before protocol 1.6: a domain's verifier and its
	// keys under a PIN share one count, no ResultAccessConflict.
	Shared bool
	// wraps is the TA's storage: each wrap's secret by its object's ID.
	wraps map[string][]byte
	// pins is its PIN records by domain (hex), which the storage keeps.
	pins map[string]pinRecord
	// now is the TEE's system time: since this boot.
	now time.Duration
}

// pinRecord is a domain's PIN record: the verifier (nil: none enrolled),
// whether the domain's keys are under a PIN (keys), the wrong tries in a
// row and the TEE's system time of the last. The count is the verifier's
// or the keys', never both's (protocol 1.6).
type pinRecord struct {
	verifier []byte
	keys     bool
	failures int
	at       time.Duration
}

// NewData is a phone's TA with a hardware unique key of its own.
func NewData() *Data {
	huk := make([]byte, 32)
	rand.Read(huk)
	return &Data{HUK: huk, Rand: rand.Reader, wraps: map[string][]byte{}, pins: map[string]pinRecord{}}
}

// Advance moves the TEE's system time on by d.
func (d *Data) Advance(dt time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.now += dt
}

// Reboot is the phone started again after up: the TEE's system time
// starts again from up, the storage kept.
func (d *Data) Reboot(up time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.now = up
}

// PINRecords is how many PIN records the TA keeps, of every class.
func (d *Data) PINRecords() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.pins)
}

func taErr(op string, r uint32) error {
	return &ta.Error{Op: op, Result: r, Origin: ta.OriginTrustedApp}
}

// Wraps is how many wraps of class the TA keeps a secret for.
func (d *Data) Wraps(class []byte) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	prefix := domainPrefix(domain(class))
	for id := range d.wraps {
		if strings.HasPrefix(id, prefix) {
			n++
		}
	}
	return n
}

// Objects is how many wraps the TA keeps a secret for, of every class.
func (d *Data) Objects() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.wraps)
}

func domain(class []byte) []byte { return ta.DataDomain(class) }

func domainPrefix(dom []byte) string { return "kario.wrap." + hex.EncodeToString(dom) + "." }

func object(dom, head []byte) string {
	return domainPrefix(dom) + hex.EncodeToString(head[ta.DataWrapAt:ta.DataWrapAt+ta.DataWrapLen])
}

func (d *Data) kek(dom, head, secret, pin []byte) []byte {
	m := hmac.New(sha256.New, d.HUK)
	m.Write([]byte(kekLabel + "\x00"))
	m.Write(dom)
	m.Write(head)
	m.Write(secret)
	m.Write(pin)
	return m.Sum(nil)
}

func gcm(kek []byte) cipher.AEAD {
	block, err := aes.NewCipher(kek)
	if err != nil {
		panic(err)
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return g
}

func headOK(head []byte) bool {
	return len(head) >= ta.DataHeadLen && head[0] == ta.DataVersion && head[1]&^ta.DataFlagPIN == 0
}

func pinLen(head []byte) int {
	if head[1]&ta.DataFlagPIN != 0 {
		return ta.DataPINLen
	}
	return 0
}

func (d *Data) read(b []byte) {
	if _, err := io.ReadFull(d.Rand, b); err != nil {
		panic(err)
	}
}

// wrap seals key under head and pin in a new wrap of the domain, pinKeys
// first.
func (d *Data) wrap(op string, dom, head, key, pin []byte) ([]byte, error) {
	if len(head) != ta.DataHeadLen || !headOK(head) || len(pin) != pinLen(head) {
		return nil, taErr(op, ta.ResultBadParameters)
	}
	if len(pin) > 0 {
		if err := d.pinKeys(op, dom); err != nil {
			return nil, err
		}
	}
	h := bytes.Clone(head)
	secret := make([]byte, secretLen)
	for {
		d.read(h[ta.DataWrapAt : ta.DataWrapAt+ta.DataWrapLen])
		d.read(secret)
		if _, ok := d.wraps[object(dom, h)]; !ok {
			break
		}
	}
	d.wraps[object(dom, h)] = secret
	nonce := make([]byte, nonceLen)
	d.read(nonce)
	blob := append(append(make([]byte, 0, ta.DataBlobLen), h...), nonce...)
	return gcm(d.kek(dom, h, secret, pin)).Seal(blob, nonce, key, h), nil
}

// open is the key blob wraps in the domain, a PIN's try counted as
// pinTry counts it once the wrap is there.
func (d *Data) open(op string, dom, blob, pin []byte) ([]byte, error) {
	if len(blob) != ta.DataBlobLen || !headOK(blob) || len(pin) != pinLen(blob) {
		return nil, taErr(op, ta.ResultBadParameters)
	}
	head := blob[:ta.DataHeadLen]
	secret, ok := d.wraps[object(dom, head)]
	if !ok {
		return nil, taErr(op, ta.ResultItemNotFound)
	}
	if len(pin) > 0 {
		if err := d.pinTry(op, dom, true); err != nil {
			return nil, err
		}
	}
	nonce := blob[ta.DataHeadLen : ta.DataHeadLen+nonceLen]
	key, err := gcm(d.kek(dom, head, secret, pin)).Open(nil, nonce, blob[ta.DataHeadLen+nonceLen:], head)
	if err != nil {
		return nil, taErr(op, ta.ResultMACInvalid)
	}
	if len(pin) > 0 {
		d.pinRight(dom)
	}
	return key, nil
}

// pinLoad is the domain's PIN record and the wait left: where the TEE's
// system time is before the last try's, a later boot's, the whole wait
// from now, which the record keeps.
func (d *Data) pinLoad(dom []byte) (pinRecord, time.Duration) {
	id := hex.EncodeToString(dom)
	r := d.pins[id]
	delay := ta.PINDelay(r.failures)
	switch {
	case delay == 0:
		return r, 0
	case d.now < r.at:
		r.at = d.now
		d.pins[id] = r
		return r, delay
	case d.now-r.at < delay:
		return r, delay - (d.now - r.at)
	}
	return r, 0
}

// pinTry counts a try of the domain's PIN before it is checked, a key's
// (keys) or the verifier's, whose tries the count is from then on:
// ResultAccessConflict, nothing counted, where it is the other's;
// ResultAccessDenied, nothing counted, while the wait is on.
func (d *Data) pinTry(op string, dom []byte, keys bool) error {
	r, wait := d.pinLoad(dom)
	other := r.keys
	if keys {
		other = r.verifier != nil
	}
	switch {
	case other && !d.Shared:
		return taErr(op, ta.ResultAccessConflict)
	case wait > 0:
		return taErr(op, ta.ResultAccessDenied)
	}
	r.keys = r.keys || keys
	r.failures++
	r.at = d.now
	d.pins[hex.EncodeToString(dom)] = r
	return nil
}

func (d *Data) pinRight(dom []byte) {
	id := hex.EncodeToString(dom)
	r := d.pins[id]
	r.failures, r.at = 0, 0
	d.pins[id] = r
}

// pinKeys: a key of the domain goes under a PIN, the count the keys'
// from then on; ResultAccessConflict where it is a verifier's.
func (d *Data) pinKeys(op string, dom []byte) error {
	id := hex.EncodeToString(dom)
	r := d.pins[id]
	if r.verifier != nil && !d.Shared {
		return taErr(op, ta.ResultAccessConflict)
	}
	r.keys = true
	d.pins[id] = r
	return nil
}

func (d *Data) verifier(dom, pin []byte) []byte {
	m := hmac.New(sha256.New, d.HUK)
	m.Write([]byte(ta.PINLabel + "\x00"))
	m.Write(dom)
	m.Write(pin)
	return m.Sum(nil)
}

// PINEnroll is ta.Client's.
func (d *Data) PINEnroll(class, pin []byte) error {
	const op = "pin enroll"
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(op, class); err != nil {
		return err
	}
	if len(pin) != ta.DataPINLen {
		return taErr(op, ta.ResultBadParameters)
	}
	dom := domain(class)
	r := d.pins[hex.EncodeToString(dom)]
	if r.keys && !d.Shared {
		return taErr(op, ta.ResultAccessConflict)
	}
	r.verifier = d.verifier(dom, pin)
	d.pins[hex.EncodeToString(dom)] = r
	return nil
}

// PINCheck is ta.Client's.
func (d *Data) PINCheck(class, pin []byte) (int, time.Duration, error) {
	const op = "pin check"
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(op, class); err != nil {
		return 0, 0, err
	}
	if len(pin) != ta.DataPINLen {
		return 0, 0, taErr(op, ta.ResultBadParameters)
	}
	dom := domain(class)
	r, wait := d.pinLoad(dom)
	switch {
	case r.verifier == nil:
		return 0, 0, taErr(op, ta.ResultItemNotFound)
	case wait > 0:
		return r.failures, wait, nil
	}
	if err := d.pinTry(op, dom, false); err != nil {
		return 0, 0, err
	}
	if hmac.Equal(d.verifier(dom, pin), r.verifier) {
		d.pinRight(dom)
		return 0, 0, nil
	}
	n := d.pins[hex.EncodeToString(dom)].failures
	return n, ta.PINDelay(n), nil
}

// PINTries is ta.Client's.
func (d *Data) PINTries(class []byte) (int, time.Duration, error) {
	const op = "pin tries"
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(op, class); err != nil {
		return 0, 0, err
	}
	dom := domain(class)
	if _, ok := d.pins[hex.EncodeToString(dom)]; !ok {
		return 0, 0, taErr(op, ta.ResultItemNotFound)
	}
	r, wait := d.pinLoad(dom)
	return r.failures, wait, nil
}

// PINForget is ta.Client's.
func (d *Data) PINForget(class []byte) error {
	const op = "pin forget"
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(op, class); err != nil {
		return err
	}
	id := hex.EncodeToString(domain(class))
	r, ok := d.pins[id]
	switch {
	case !ok:
	case r.keys && !d.Shared:
		return taErr(op, ta.ResultAccessConflict)
	case r.failures == 0:
		delete(d.pins, id)
	default:
		r.verifier = nil
		d.pins[id] = r
	}
	return nil
}

// PINKept says whether the TA keeps a PIN record of class's domain.
func (d *Data) PINKept(class []byte) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.pins[hex.EncodeToString(domain(class))]
	return ok
}

func (d *Data) check(op string, class []byte) error {
	if d.Fail != nil {
		return d.Fail
	}
	if len(class) > ta.DataClassMax {
		return taErr(op, ta.ResultBadParameters)
	}
	return nil
}

// DataNew is ta.Client's.
func (d *Data) DataNew(class, head, pin []byte) ([]byte, [ta.DataIDLen]byte, error) {
	const op = "data new"
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(op, class); err != nil {
		return nil, [ta.DataIDLen]byte{}, err
	}
	key := make([]byte, ta.DataKeyLen)
	defer clear(key)
	d.read(key)
	blob, err := d.wrap(op, domain(class), head, key, pin)
	if err != nil {
		return nil, [ta.DataIDLen]byte{}, err
	}
	return blob, datacrypt.KeyIdentifier(key), nil
}

// DataUnwrap is ta.Client's.
func (d *Data) DataUnwrap(class, blob, pin []byte) ([]byte, error) {
	const op = "data unwrap"
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(op, class); err != nil {
		return nil, err
	}
	return d.open(op, domain(class), blob, pin)
}

// DataRewrap is ta.Client's.
func (d *Data) DataRewrap(class, head, blob, old, pin []byte) ([]byte, error) {
	const op = "data rewrap"
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(op, class); err != nil {
		return nil, err
	}
	if len(head) != ta.DataHeadLen || !headOK(head) || len(pin) != pinLen(head) {
		return nil, taErr(op, ta.ResultBadParameters)
	}
	dom := domain(class)
	key, err := d.open(op, dom, blob, old)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	return d.wrap(op, dom, head, key, pin)
}

// DataRetire is ta.Client's.
func (d *Data) DataRetire(class, keep []byte) error {
	const op = "data retire"
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(op, class); err != nil {
		return err
	}
	if len(keep) != ta.DataWrapLen {
		return taErr(op, ta.ResultBadParameters)
	}
	dom := domain(class)
	head := make([]byte, ta.DataHeadLen)
	copy(head[ta.DataWrapAt:], keep)
	kept := object(dom, head)
	if _, ok := d.wraps[kept]; !ok {
		return taErr(op, ta.ResultItemNotFound)
	}
	for id := range d.wraps {
		if strings.HasPrefix(id, domainPrefix(dom)) && id != kept {
			delete(d.wraps, id)
		}
	}
	return nil
}

// DataDestroy is ta.Client's.
func (d *Data) DataDestroy(dom []byte) error {
	const op = "data destroy"
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.Fail != nil {
		return d.Fail
	}
	if len(dom) != ta.DataDomLen {
		return taErr(op, ta.ResultBadParameters)
	}
	for id := range d.wraps {
		if strings.HasPrefix(id, domainPrefix(dom)) {
			delete(d.wraps, id)
		}
	}
	delete(d.pins, hex.EncodeToString(dom))
	return nil
}
