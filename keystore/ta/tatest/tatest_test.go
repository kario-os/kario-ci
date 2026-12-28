package tatest

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/keystore/ta"
)

const header = "../../../tee/ta/kario/include/kario_ta.h"

// blobSum is the SHA-256 of TestBlobFormat's blob: the format pinned.
const blobSum = "fcbb02920ff91d10f39e9b238b8af06e0ef4577aa3baa78aaf412bed90260876"

func rep(b byte, n int) []byte { return bytes.Repeat([]byte{b}, n) }

// The derivations' labels are the TA's.
func TestHeaderLabels(t *testing.T) {
	b, err := os.ReadFile(header)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"KARIO_TA_DATA_KEK": kekLabel, "KARIO_TA_DATA_DOM": ta.DataDomLabel, "KARIO_TA_PIN_LABEL": ta.PINLabel} {
		m := regexp.MustCompile(`(?m)^#define ` + name + ` +"([^"]*)"$`).FindSubmatch(b)
		if m == nil || string(m[1]) != want {
			t.Errorf("%s: %s is %q, want %q", header, name, m, want)
		}
	}
}

// A blob as kario_ta.h describes it, recomputed here from that
// description alone: the head asked for with the wrap put in, the nonce,
// and the key sealed with AES-256-GCM, the head its associated data,
// under HMAC-SHA256 keyed with the HUK's derivation of the KEK's label,
// the class's domain, the head, the wrap's secret and the stretched PIN;
// the identifier fscrypt's. Its SHA-256 pins the format.
func TestBlobFormat(t *testing.T) {
	key, wrap, secret, nonce := rep(0x66, ta.DataKeyLen), rep(0x33, ta.DataWrapLen), rep(0x44, secretLen), rep(0x55, nonceLen)
	d := NewData()
	d.HUK = rep(0x11, 32)
	d.Rand = bytes.NewReader(slices.Concat(key, wrap, secret, nonce))
	class := append([]byte("kario-data-ce\x00"), rep(0x22, 32)...)
	head := make([]byte, ta.DataHeadLen)
	head[0], head[1] = ta.DataVersion, ta.DataFlagPIN
	copy(head[2:18], rep(0x77, 16))
	binary.BigEndian.PutUint32(head[18:22], 1000)
	pin := rep(0x88, ta.DataPINLen)
	blob, id, err := d.DataNew(class, head, pin)
	if err != nil {
		t.Fatal(err)
	}
	wantHead := slices.Concat(head[:ta.DataWrapAt], wrap)
	dom := sha256.Sum256(slices.Concat([]byte("kario-data-dom\x00"), class))
	m := hmac.New(sha256.New, d.HUK)
	m.Write(slices.Concat([]byte("kario-data-kek\x00"), dom[:16], wantHead, secret, pin))
	block, err := aes.NewCipher(m.Sum(nil))
	if err != nil {
		t.Fatal(err)
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	if want := g.Seal(slices.Concat(wantHead, nonce), nonce, key, wantHead); !bytes.Equal(blob, want) {
		t.Errorf("blob\n got %x\nwant %x", blob, want)
	}
	if len(blob) != ta.DataBlobLen || id != datacrypt.KeyIdentifier(key) {
		t.Errorf("a %d-byte blob, identifier %x", len(blob), id)
	}
	if sum := sha256.Sum256(blob); hex.EncodeToString(sum[:]) != blobSum {
		t.Errorf("the blob's SHA-256 is %x, pinned %s", sum, blobSum)
	}
}

// What the keystore relies on: a key that opens with its PIN only, the
// same through a rewrap; a retired wrap, another class's or another
// phone's that does not open; a changed blob that does not either; a
// retire that keeps nothing it was not told to, and destroys nothing
// when the wrap to keep is not there.
func TestData(t *testing.T) {
	d := NewData()
	class := []byte("kario-data-de\x00salt")
	head := make([]byte, ta.DataHeadLen)
	head[0] = ta.DataVersion
	blob, id, err := d.DataNew(class, head, nil)
	if err != nil {
		t.Fatal(err)
	}
	key, err := d.DataUnwrap(class, blob, nil)
	if err != nil || datacrypt.KeyIdentifier(key) != id {
		t.Fatalf("unwrap: %x %v, identifier %x", key, err, id)
	}
	pinHead := bytes.Clone(head)
	pinHead[1] = ta.DataFlagPIN
	pin := rep(0x42, ta.DataPINLen)
	pinned, err := d.DataRewrap(class, pinHead, blob, nil, pin)
	if err != nil || bytes.Equal(pinned[ta.DataWrapAt:ta.DataHeadLen], blob[ta.DataWrapAt:ta.DataHeadLen]) {
		t.Fatalf("rewrap: %x %v", pinned, err)
	}
	if again, err := d.DataUnwrap(class, pinned, pin); err != nil || !bytes.Equal(again, key) {
		t.Errorf("the rewrapped key: %x %v", again, err)
	}
	if _, err := d.DataUnwrap(class, pinned, rep(0x43, ta.DataPINLen)); !ta.IsResult(err, ta.ResultMACInvalid) {
		t.Errorf("another PIN: %v", err)
	}
	if _, err := d.DataUnwrap(class, pinned, nil); !ta.IsResult(err, ta.ResultBadParameters) {
		t.Errorf("no PIN: %v", err)
	}
	for _, i := range []int{1, 5, ta.DataWrapAt - 1, ta.DataHeadLen + 3, ta.DataBlobLen - 1} {
		changed := bytes.Clone(pinned)
		changed[i] ^= 1
		if _, err := d.DataUnwrap(class, changed, pin); err == nil {
			t.Errorf("byte %d changed: it opens", i)
		}
	}
	if n, wait, _ := d.PINTries(class); n != 5 || wait != 30*time.Second {
		t.Errorf("another PIN and four changed blobs with their wrap there: %d wrong tries, a wait of %v", n, wait)
	}
	d.Advance(30 * time.Second)
	if n := d.Wraps(class); n != 2 {
		t.Errorf("%d wraps before the retire", n)
	}
	if err := d.DataRetire(class, rep(9, ta.DataWrapLen)); !ta.IsResult(err, ta.ResultItemNotFound) || d.Wraps(class) != 2 {
		t.Errorf("keeping a wrap that is not there: %v, %d wraps", err, d.Wraps(class))
	}
	other := append(bytes.Clone(class), 'x')
	if _, _, err := d.DataNew(other, head, nil); err != nil {
		t.Fatal(err)
	}
	if err := d.DataRetire(class, pinned[ta.DataWrapAt:ta.DataHeadLen]); err != nil || d.Wraps(class) != 1 || d.Wraps(other) != 1 {
		t.Errorf("retire: %v, %d wraps, the other class %d", err, d.Wraps(class), d.Wraps(other))
	}
	if _, err := d.DataUnwrap(class, blob, nil); !ta.IsResult(err, ta.ResultItemNotFound) {
		t.Errorf("the retired wrap: %v", err)
	}
	if again, err := d.DataUnwrap(class, pinned, pin); err != nil || !bytes.Equal(again, key) {
		t.Errorf("the kept wrap: %x %v", again, err)
	}
	if _, err := d.DataUnwrap(other, pinned, pin); !ta.IsResult(err, ta.ResultItemNotFound) {
		t.Errorf("another class: %v", err)
	}
	if _, err := NewData().DataUnwrap(class, pinned, pin); !ta.IsResult(err, ta.ResultItemNotFound) {
		t.Errorf("another phone: %v", err)
	}
}

// A destroyed domain's wraps are all gone, and its keys never open again;
// another class's stay; a domain with none left is no error.
func TestDataDestroy(t *testing.T) {
	d := NewData()
	head := make([]byte, ta.DataHeadLen)
	head[0] = ta.DataVersion
	old, other := []byte("kario-data-de\x00old salt"), []byte("kario-data-de\x00new salt")
	first, _, err := d.DataNew(old, head, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := d.DataRewrap(old, head, first, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	kept, _, err := d.DataNew(other, head, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.DataDestroy(ta.DataDomain(old)); err != nil || d.Wraps(old) != 0 || d.Wraps(other) != 1 {
		t.Fatalf("destroy: %v, %d wraps left, the other class %d", err, d.Wraps(old), d.Wraps(other))
	}
	for i, b := range [][]byte{first, second} {
		if _, err := d.DataUnwrap(old, b, nil); !ta.IsResult(err, ta.ResultItemNotFound) {
			t.Errorf("wrap %d of the destroyed class: %v", i, err)
		}
	}
	if _, err := d.DataUnwrap(other, kept, nil); err != nil {
		t.Errorf("the other class: %v", err)
	}
	if err := d.DataDestroy(ta.DataDomain(old)); err != nil {
		t.Errorf("destroyed again: %v", err)
	}
	if err := d.DataDestroy(ta.DataDomain(old)[1:]); !ta.IsResult(err, ta.ResultBadParameters) {
		t.Errorf("a short domain: %v", err)
	}
}

type tries struct {
	n    int
	wait time.Duration
}

func pinTries(t *testing.T, d *Data, class []byte) tries {
	t.Helper()
	n, wait, err := d.PINTries(class)
	if err != nil {
		t.Fatal(err)
	}
	return tries{n, wait}
}

// The TA checks an enrolled PIN itself: each try counted before the
// check, a right one clearing the count; past the free tries the waits
// of ta.PINWaits, during which no try is checked or counted, a right one
// neither; the wait from the last wrong try in the TEE's time, the whole
// wait again after a restart (that time before the last try's) and never
// shorter than the time that passed (that time past it); the count kept
// across restarts and a new enrolment, and gone with the domain.
func TestPINCheck(t *testing.T) {
	d := NewData()
	class := []byte("kario-lock-pin\x00salt")
	right, wrong := rep(0x42, ta.DataPINLen), rep(0x43, ta.DataPINLen)
	check := func(pin []byte) tries {
		t.Helper()
		n, wait, err := d.PINCheck(class, pin)
		if err != nil {
			t.Fatal(err)
		}
		return tries{n, wait}
	}
	if _, _, err := d.PINTries(class); !ta.IsResult(err, ta.ResultItemNotFound) || d.PINRecords() != 0 {
		t.Errorf("no PIN: %v, %d records", err, d.PINRecords())
	}
	if _, _, err := d.PINCheck(class, right); !ta.IsResult(err, ta.ResultItemNotFound) {
		t.Errorf("checked before an enrolment: %v", err)
	}
	if err := d.PINEnroll(class, right[1:]); !ta.IsResult(err, ta.ResultBadParameters) {
		t.Errorf("a short stretched PIN: %v", err)
	}
	if err := d.PINEnroll(class, right); err != nil {
		t.Fatal(err)
	}
	if got := check(right); got != (tries{}) {
		t.Errorf("the right PIN: %v", got)
	}
	d.Advance(100 * time.Second)
	for i := 1; i <= 4; i++ {
		if got := check(wrong); got != (tries{i, 0}) {
			t.Errorf("wrong try %d: %v", i, got)
		}
	}
	if got := check(wrong); got != (tries{5, 30 * time.Second}) {
		t.Errorf("the fifth wrong try: %v", got)
	}
	d.Advance(10 * time.Second)
	if got := check(right); got != (tries{5, 20 * time.Second}) {
		t.Errorf("the right PIN during the wait: %v, want refused, not counted", got)
	}
	d.Reboot(2 * time.Second)
	if got := pinTries(t, d, class); got != (tries{5, 30 * time.Second}) {
		t.Errorf("after a restart (the TEE's time before the last try's): %v, want the whole wait again", got)
	}
	d.Advance(29 * time.Second)
	if got := check(right); got != (tries{5, time.Second}) {
		t.Errorf("a second before the wait's end: %v", got)
	}
	d.Advance(time.Second)
	if got := check(wrong); got != (tries{6, 30 * time.Second}) {
		t.Errorf("a wrong try after the wait: %v", got)
	}
	d.Reboot(40 * time.Second)
	if got := pinTries(t, d, class); got != (tries{6, 22 * time.Second}) {
		t.Errorf("after a restart past the last try's time: %v, want the time since it alone counted", got)
	}
	d.Advance(time.Minute)
	if err := d.PINEnroll(class, wrong); err != nil {
		t.Fatal(err)
	}
	if got := pinTries(t, d, class); got != (tries{6, 0}) {
		t.Errorf("a new enrolment: %v, want the count kept", got)
	}
	if got := check(right); got != (tries{7, 30 * time.Second}) {
		t.Errorf("the PIN enrolled before: %v", got)
	}
	d.Advance(30 * time.Second)
	if got := check(wrong); got != (tries{}) {
		t.Errorf("the PIN enrolled now: %v", got)
	}
	for _, c := range []struct {
		n    int
		wait time.Duration
	}{{9, 30 * time.Second}, {10, time.Minute}, {14, time.Minute}, {15, 5 * time.Minute}, {20, 30 * time.Minute}, {30, time.Hour}, {40, 24 * time.Hour}, {1000, 24 * time.Hour}} {
		if got := ta.PINDelay(c.n); got != c.wait {
			t.Errorf("after %d wrong tries: %v, want %v", c.n, got, c.wait)
		}
	}
	if err := d.DataDestroy(ta.DataDomain(class)); err != nil || d.PINRecords() != 0 {
		t.Errorf("destroyed: %v, %d records left", err, d.PINRecords())
	}
	if _, _, err := d.PINCheck(class, wrong); !ta.IsResult(err, ta.ResultItemNotFound) {
		t.Errorf("checked after its domain was destroyed: %v", err)
	}
	if _, _, err := d.PINTries(class); !ta.IsResult(err, ta.ResultItemNotFound) {
		t.Errorf("the tries after its domain was destroyed: %v", err)
	}
}

// PIN_FORGET drops a class's verifier: the record gone where it counts no
// wrong try, so PIN_TRIES finds none; kept with its count and wait where
// it counts some, which neither it nor a new enrolment takes back. A class
// with no record is no error, and another class's record stays.
func TestPINForget(t *testing.T) {
	d := NewData()
	class, other := []byte("kario-lock-pin\x00salt"), []byte("kario-lock-pin\x00another")
	right, wrong := rep(0x42, ta.DataPINLen), rep(0x43, ta.DataPINLen)
	if err := d.PINForget(class); err != nil || d.PINRecords() != 0 {
		t.Errorf("no record: %v, %d records", err, d.PINRecords())
	}
	for _, c := range [][]byte{class, other} {
		if err := d.PINEnroll(c, right); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.PINForget(class); err != nil || d.PINKept(class) || !d.PINKept(other) {
		t.Errorf("no wrong try: %v; the record kept %v, the other class's %v", err, d.PINKept(class), d.PINKept(other))
	}
	if _, _, err := d.PINTries(class); !ta.IsResult(err, ta.ResultItemNotFound) {
		t.Errorf("the tries of a PIN forgotten: %v", err)
	}
	if _, _, err := d.PINCheck(class, right); !ta.IsResult(err, ta.ResultItemNotFound) {
		t.Errorf("a PIN forgotten, checked: %v", err)
	}
	if err := d.PINEnroll(class, right); err != nil {
		t.Fatal(err)
	}
	d.Advance(time.Hour)
	for range 5 {
		if _, _, err := d.PINCheck(class, wrong); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.PINForget(class); err != nil || !d.PINKept(class) {
		t.Errorf("five wrong tries: %v; the record kept %v", err, d.PINKept(class))
	}
	if got := pinTries(t, d, class); got != (tries{5, 30 * time.Second}) {
		t.Errorf("forgotten after five wrong tries: %v, want the count and the wait kept", got)
	}
	d.Advance(30 * time.Second)
	if _, _, err := d.PINCheck(class, right); !ta.IsResult(err, ta.ResultItemNotFound) {
		t.Errorf("a PIN forgotten after wrong tries, checked: %v", err)
	}
	if err := d.PINEnroll(class, wrong); err != nil {
		t.Fatal(err)
	}
	if got := pinTries(t, d, class); got.n != 5 {
		t.Errorf("enrolled again: %v, want the count kept", got)
	}
}

// A blob's PIN counts in its class's record as PIN_CHECK's: a wrong one
// counted, while the wait is on not even the right one tried
// (ResultAccessDenied), the count across a restart, the right one after
// the wait opening it and clearing the count; a retired wrap no try; a
// blob under no PIN never counted or refused.
func TestDataPINTries(t *testing.T) {
	d := NewData()
	class := []byte("kario-data-ce\x00salt")
	head := make([]byte, ta.DataHeadLen)
	head[0], head[1] = ta.DataVersion, ta.DataFlagPIN
	right, wrong := rep(0x42, ta.DataPINLen), rep(0x43, ta.DataPINLen)
	blob, id, err := d.DataNew(class, head, right)
	if err != nil {
		t.Fatal(err)
	}
	d.Advance(time.Hour)
	for i := 1; i <= 5; i++ {
		if _, err := d.DataUnwrap(class, blob, wrong); !ta.IsResult(err, ta.ResultMACInvalid) {
			t.Fatalf("wrong try %d: %v", i, err)
		}
	}
	if got := pinTries(t, d, class); got != (tries{5, 30 * time.Second}) {
		t.Errorf("after five wrong tries: %v", got)
	}
	if _, err := d.DataUnwrap(class, blob, right); !ta.IsResult(err, ta.ResultAccessDenied) {
		t.Errorf("the right PIN during the wait: %v", err)
	}
	if _, err := d.DataRewrap(class, head, blob, right, right); !ta.IsResult(err, ta.ResultAccessDenied) {
		t.Errorf("a rewrap during the wait: %v", err)
	}
	d.Reboot(time.Second)
	if got := pinTries(t, d, class); got != (tries{5, 30 * time.Second}) {
		t.Errorf("after a restart: %v", got)
	}
	d.Advance(30 * time.Second)
	key, err := d.DataUnwrap(class, blob, right)
	if err != nil || datacrypt.KeyIdentifier(key) != id {
		t.Fatalf("the right PIN after the wait: %v", err)
	}
	if got := pinTries(t, d, class); got != (tries{}) {
		t.Errorf("after the right PIN: %v", got)
	}
	nb, err := d.DataRewrap(class, head, blob, right, right)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.DataRetire(class, nb[ta.DataWrapAt:ta.DataHeadLen]); err != nil {
		t.Fatal(err)
	}
	for range 6 {
		if _, err := d.DataUnwrap(class, blob, wrong); !ta.IsResult(err, ta.ResultItemNotFound) {
			t.Fatalf("the retired wrap: %v", err)
		}
	}
	if got := pinTries(t, d, class); got != (tries{}) {
		t.Errorf("tries of a retired wrap: %v, want none counted", got)
	}
	plain := []byte("kario-data-de\x00salt")
	none := make([]byte, ta.DataHeadLen)
	none[0] = ta.DataVersion
	pb, _, err := d.DataNew(plain, none, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 6 {
		if _, err := d.DataUnwrap(plain, pb, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := d.PINTries(plain); !ta.IsResult(err, ta.ResultItemNotFound) || d.PINRecords() != 1 {
		t.Errorf("a blob under no PIN: %v, %d records", err, d.PINRecords())
	}
}

// A domain's count is its verifier's or its keys' under a PIN, never
// both's (protocol 1.6). phone-keystored's user, after five wrong PINs at
// the credential class's key, enrolls a verifier it knows into that
// class's domain, to clear the count with a right check of it and try
// the lock PIN without end: the enrolment is ResultAccessConflict, the
// check finds no verifier, PIN_FORGET does not drop the record, and the
// count and the wait stand, before and after the right PIN. Where a
// verifier came first, no key goes under a PIN (DATA_NEW, DATA_REWRAP)
// and a domain an older TA let have both counts no blob's PIN. Before,
// the enrolment and the check took the count back to 0, the wait gone.
func TestPINCountOneKind(t *testing.T) {
	d := NewData()
	class := []byte("kario-data-ce\x00salt")
	head := make([]byte, ta.DataHeadLen)
	head[0], head[1] = ta.DataVersion, ta.DataFlagPIN
	right, wrong, known := rep(0x42, ta.DataPINLen), rep(0x43, ta.DataPINLen), rep(0x44, ta.DataPINLen)
	blob, id, err := d.DataNew(class, head, right)
	if err != nil {
		t.Fatal(err)
	}
	d.Advance(time.Hour)
	for i := 1; i <= 5; i++ {
		if _, err := d.DataUnwrap(class, blob, wrong); !ta.IsResult(err, ta.ResultMACInvalid) {
			t.Fatalf("wrong try %d: %v", i, err)
		}
	}
	if err := d.PINEnroll(class, known); !ta.IsResult(err, ta.ResultAccessConflict) {
		t.Errorf("a verifier enrolled where a key's PIN is counted: %v", err)
	}
	if n, wait, err := d.PINCheck(class, known); !ta.IsResult(err, ta.ResultItemNotFound) {
		t.Errorf("a check of that verifier: %d, a wait of %v, %v", n, wait, err)
	}
	if err := d.PINForget(class); !ta.IsResult(err, ta.ResultAccessConflict) || !d.PINKept(class) {
		t.Errorf("forgotten: %v, the record kept %v", err, d.PINKept(class))
	}
	if n, wait, err := d.PINTries(class); err != nil || n != 5 || wait != 30*time.Second {
		t.Fatalf("after the enrolment and the check: %d, a wait of %v, %v; want the count and the wait kept", n, wait, err)
	}
	if _, err := d.DataUnwrap(class, blob, right); !ta.IsResult(err, ta.ResultAccessDenied) {
		t.Errorf("the right PIN during the wait: %v", err)
	}
	d.Advance(30 * time.Second)
	if key, err := d.DataUnwrap(class, blob, right); err != nil || datacrypt.KeyIdentifier(key) != id {
		t.Fatalf("the right PIN after the wait: %v", err)
	}
	if err := d.PINEnroll(class, known); !ta.IsResult(err, ta.ResultAccessConflict) {
		t.Errorf("a verifier enrolled with no wrong try counted: %v", err)
	}
	if err := d.PINForget(class); !ta.IsResult(err, ta.ResultAccessConflict) || !d.PINKept(class) {
		t.Errorf("forgotten with no wrong try counted: %v, the record kept %v", err, d.PINKept(class))
	}

	verified := []byte("kario-data-ce\x00another")
	if err := d.PINEnroll(verified, known); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.DataNew(verified, head, right); !ta.IsResult(err, ta.ResultAccessConflict) || d.Wraps(verified) != 0 {
		t.Errorf("a key made under a PIN where a verifier is: %v, %d wraps", err, d.Wraps(verified))
	}
	none := make([]byte, ta.DataHeadLen)
	none[0] = ta.DataVersion
	pb, _, err := d.DataNew(verified, none, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DataRewrap(verified, head, pb, nil, right); !ta.IsResult(err, ta.ResultAccessConflict) || d.Wraps(verified) != 1 {
		t.Errorf("rewrapped under a PIN where a verifier is: %v, %d wraps", err, d.Wraps(verified))
	}
	if _, err := d.DataUnwrap(verified, pb, nil); err != nil {
		t.Errorf("a key under no PIN where a verifier is: %v", err)
	}
	if got := pinTries(t, d, verified); got != (tries{}) {
		t.Errorf("tries counted where a verifier is: %v", got)
	}

	both := []byte("kario-data-ce\x00both")
	bb, _, err := d.DataNew(both, head, right)
	if err != nil {
		t.Fatal(err)
	}
	dom := ta.DataDomain(both)
	d.pins[hex.EncodeToString(dom)] = pinRecord{verifier: d.verifier(dom, known)}
	for _, pin := range [][]byte{wrong, right} {
		if _, err := d.DataUnwrap(both, bb, pin); !ta.IsResult(err, ta.ResultAccessConflict) {
			t.Errorf("a blob's PIN tried where an older TA left a verifier: %v", err)
		}
	}
	if got := pinTries(t, d, both); got != (tries{}) {
		t.Errorf("tries counted where an older TA left a verifier: %v", got)
	}
}

// The hole a TA before protocol 1.6 had (Shared): after five wrong PINs
// at a key, a verifier the REE knows enrolled into the key's domain and
// checked right once the wait is over sets the count to 0, so wrong PINs
// at the key go on without a wait, a right check after every four.
func TestPINShared(t *testing.T) {
	d := NewData()
	d.Shared = true
	class := []byte("kario-data-ce\x00salt")
	head := make([]byte, ta.DataHeadLen)
	head[0], head[1] = ta.DataVersion, ta.DataFlagPIN
	right, wrong, known := rep(0x42, ta.DataPINLen), rep(0x43, ta.DataPINLen), rep(0x44, ta.DataPINLen)
	blob, _, err := d.DataNew(class, head, right)
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		d.DataUnwrap(class, blob, wrong)
	}
	if err := d.PINEnroll(class, known); err != nil {
		t.Fatal(err)
	}
	d.Advance(30 * time.Second)
	for round := range 3 {
		if n, wait, err := d.PINCheck(class, known); err != nil || n != 0 || wait != 0 {
			t.Fatalf("round %d: the verifier's right PIN: %d, a wait of %v, %v", round, n, wait, err)
		}
		for i := 1; i <= 4; i++ {
			if _, err := d.DataUnwrap(class, blob, wrong); !ta.IsResult(err, ta.ResultMACInvalid) {
				t.Fatalf("round %d, wrong try %d: %v, want it tried", round, i, err)
			}
		}
	}
	if got := pinTries(t, d, class); got != (tries{4, 0}) {
		t.Errorf("after 17 wrong tries: %v", got)
	}
}
