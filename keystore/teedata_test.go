package keystore

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/datacrypt/datacrypttest"
	"github.com/kario-os/kario/keystore/ta"
	"github.com/kario-os/kario/statefile"
)

// teeDataKeys is phone-datakeys' DataKeys of a new phone over the TEE
// backend of f, with a test's PIN rounds.
func teeDataKeys(t *testing.T, f *fakeTA) (*DataKeys, *teeBackend) {
	t.Helper()
	state := t.TempDir()
	dials := 0
	cfg := teeOf(t, f, &dials, nil)
	cfg.Required = true
	be, _, err := SelectBackend(state, cfg)
	if err != nil {
		t.Fatal(err)
	}
	tb, ok := be.(*teeBackend)
	if !ok {
		t.Fatalf("%T, not the TEE backend", be)
	}
	tb.dataIter = 1000
	dk, err := OpenDataKeys(state, tb)
	if err != nil {
		t.Fatal(err)
	}
	return dk, tb
}

// keyFile is class's key as its file has it.
func keyFile(t *testing.T, dk *DataKeys, class string) DataKey {
	t.Helper()
	var key DataKey
	if _, err := statefile.ReadJSON(dataKeyPath(dk.dir, class, false), &key); err != nil {
		t.Fatal(err)
	}
	return key
}

// A TEE phone's data keys are the TA's (43-phone-partitions.md §11.5):
// blobs the TA made, added to the kernel unwrapped there, the credential
// class's under the lock screen PIN once one is set. A PIN change rewraps
// the key there and retires the old wrap, which then opens nowhere, as a
// wrap of another class does not; one whose commit fails is retired
// itself. No secdiscardable is made.
func TestTEEDataKeys(t *testing.T) {
	f := newFakeTA()
	dk, tb := teeDataKeys(t, f)
	ids := map[string]datacrypt.Identifier{}
	for _, c := range []string{datacrypt.DE, datacrypt.CE} {
		id, err := dk.Ensure(c)
		if err != nil {
			t.Fatal(err)
		}
		ids[c] = id
		blob, _ := b64.DecodeString(keyFile(t, dk, c).Blob)
		if len(blob) != ta.DataBlobLen || blob[0] != ta.DataVersion {
			t.Errorf("%s: a blob of %d bytes: %x", c, len(blob), blob)
		}
		if in, err := DataKeyInTA(dk.dir, c); !in || err != nil {
			t.Errorf("%s in the TA: %v %v", c, in, err)
		}
	}
	de, ce := mustAdd(t, dk, datacrypt.DE, ""), mustAdd(t, dk, datacrypt.CE, "")
	if datacrypt.KeyIdentifier(de) != ids[datacrypt.DE] || datacrypt.KeyIdentifier(ce) != ids[datacrypt.CE] || bytes.Equal(de, ce) {
		t.Fatal("the keys added are not the ones made")
	}
	if raw := mustAdd(t, dk, datacrypt.DE, ""); !bytes.Equal(raw, de) {
		t.Error("the device class's key changed from one boot to the next")
	}

	k := dk.derived(dataLabels[datacrypt.CE])
	open := keyFile(t, dk, datacrypt.CE)
	if err := dk.ChangePIN("", "2468", nil); err != nil {
		t.Fatal(err)
	}
	pinned := keyFile(t, dk, datacrypt.CE)
	if !pinned.PIN || pinned.ID != ids[datacrypt.CE] || pinned.Blob == open.Blob {
		t.Fatalf("after the PIN change: %+v", pinned)
	}
	for _, pin := range []string{"", "1357"} {
		if _, err := added(t, dk, datacrypt.CE, pin); !errors.Is(err, ErrDataKeyPIN) {
			t.Errorf("under %q: %v", pin, err)
		}
	}
	if raw := mustAdd(t, dk, datacrypt.CE, "2468"); !bytes.Equal(raw, ce) {
		t.Error("the credential class's key changed with the PIN")
	}
	if n := f.data.Wraps(teeClass(k)); n != 1 {
		t.Errorf("the TA keeps %d wraps of the credential class's key", n)
	}
	err := tb.AddDataKey(k, open, "", datacrypttest.New(), dk.dir)
	if !ta.IsResult(err, ta.ResultItemNotFound) || !strings.Contains(err.Error(), "retired") {
		t.Errorf("the wrap before the PIN change: %v", err)
	}
	if err := tb.AddDataKey(dk.derived(dataLabels[datacrypt.DE]), pinned, "2468", datacrypttest.New(), dk.dir); !ta.IsResult(err, ta.ResultItemNotFound) {
		t.Errorf("the credential class's wrap as the device class's: %v", err)
	}

	if err := dk.ChangePIN("2468", "1357", func() error { return errors.New("no record") }); err == nil {
		t.Fatal("a PIN change whose commit failed")
	}
	if n := f.data.Wraps(teeClass(k)); n != 1 {
		t.Errorf("after a commit that failed the TA keeps %d wraps", n)
	}
	if got := keyFile(t, dk, datacrypt.CE); got != pinned {
		t.Errorf("after a commit that failed: %+v", got)
	}
	if raw := mustAdd(t, dk, datacrypt.CE, "2468"); !bytes.Equal(raw, ce) {
		t.Error("the credential class's key after a commit that failed")
	}
	if n := f.data.Wraps(teeClass(dk.derived(dataLabels[datacrypt.DE]))); n != 1 {
		t.Errorf("the TA keeps %d wraps of the device class's key", n)
	}
	if sds := secdiscardables(t, dk.dir); len(sds) != 0 {
		t.Errorf("secdiscardables beside the TA's keys: %v", sds)
	}
}

// A blob the software backend made on a TEE phone (a key older than the
// TA's data keys) stays the software backend's: added, rewrapped and
// retired as before, the TA not asked.
func TestTEEDataKeysOfTheSoftware(t *testing.T) {
	f := newFakeTA()
	dk, tb := teeDataKeys(t, f)
	k := dk.derived(dataLabels[datacrypt.DE])
	key, err := tb.software.NewDataKey(k, "")
	if err != nil {
		t.Fatal(err)
	}
	if blob, _ := b64.DecodeString(key.Blob); blob[0] != dataKeyV2 {
		t.Fatalf("the software backend's blob %x", blob)
	}
	kern := datacrypttest.New()
	if err := tb.AddDataKey(k, key, "", kern, dk.dir); err != nil || kern.Key(key.ID) == nil {
		t.Fatal(err)
	}
	pinned, err := tb.RewrapDataKey(k, key, "", "1234")
	if err != nil {
		t.Fatal(err)
	}
	if blob, _ := b64.DecodeString(pinned.Blob); blob[0] != dataKeyV2 || !pinned.PIN {
		t.Fatalf("rewrapped: %x", blob)
	}
	if err := tb.RetireDataKeys(k, pinned); err != nil {
		t.Fatal(err)
	}
	if err := tb.AddDataKey(k, key, "", datacrypttest.New(), dk.dir); err == nil {
		t.Error("a retired wrap of the software backend's opens")
	}
	if err := tb.AddDataKey(k, pinned, "1234", datacrypttest.New(), dk.dir); err != nil {
		t.Error(err)
	}
	if sds := secdiscardables(t, dk.dir); len(sds) != 1 {
		t.Errorf("secdiscardables: %v", sds)
	}
	if n := f.data.Wraps(teeClass(k)); n != 0 {
		t.Errorf("the TA keeps %d wraps", n)
	}
	sw := dataKeysIn(t, t.TempDir())
	if _, err := sw.Ensure(datacrypt.DE); err != nil {
		t.Fatal(err)
	}
	if in, err := DataKeyInTA(sw.dir, datacrypt.DE); in || err != nil {
		t.Errorf("a software phone's key in the TA: %v %v", in, err)
	}
	if _, err := DataKeyInTA(sw.dir, datacrypt.CE); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("no key: %v", err)
	}
	if _, err := DataKeyInTA(sw.dir, "x"); err == nil {
		t.Error("a class that is none")
	}
}

// keysOnly is a TA of protocol 1.1: no data commands.
type keysOnly struct{ TA }

// A TA that does not answer, or keeps no data keys, makes no key and
// writes no file; its error is the data keys'.
func TestTEEDataKeysWithoutTheTA(t *testing.T) {
	f := newFakeTA()
	dk, tb := teeDataKeys(t, f)
	f.mu.Lock()
	f.fail = ta.ErrTimeout
	f.mu.Unlock()
	if _, err := dk.Ensure(datacrypt.DE); !errors.Is(err, ta.ErrTimeout) {
		t.Errorf("a TA that stopped answering: %v", err)
	}
	noFile(t, dataKeyPath(dk.dir, datacrypt.DE, false))
	f.mu.Lock()
	f.fail = nil
	f.mu.Unlock()
	tb.ta = keysOnly{f}
	if _, err := dk.Ensure(datacrypt.DE); err == nil || !strings.Contains(err.Error(), "keeps no data keys") {
		t.Errorf("a TA of protocol 1.1: %v", err)
	}
	noFile(t, dataKeyPath(dk.dir, datacrypt.DE, false))
	if sds := secdiscardables(t, dk.dir); len(sds) != 0 {
		t.Errorf("secdiscardables: %v", sds)
	}
}

// A blob of the TA's that is not what the TA writes is refused before the
// TA sees it.
func TestTEEDataKeyBlobs(t *testing.T) {
	f := newFakeTA()
	dk, tb := teeDataKeys(t, f)
	if _, err := dk.Ensure(datacrypt.CE); err != nil {
		t.Fatal(err)
	}
	if err := dk.ChangePIN("", "2468", nil); err != nil {
		t.Fatal(err)
	}
	k := dk.derived(dataLabels[datacrypt.CE])
	key := keyFile(t, dk, datacrypt.CE)
	good, _ := b64.DecodeString(key.Blob)
	for name, change := range map[string]func(b []byte) []byte{
		"short":         func(b []byte) []byte { return b[:len(b)-1] },
		"long":          func(b []byte) []byte { return append(b, 0) },
		"version":       func(b []byte) []byte { b[0] = 4; return b },
		"flags":         func(b []byte) []byte { b[1] |= 2; return b },
		"no PIN flag":   func(b []byte) []byte { b[1] = 0; return b },
		"other rounds":  func(b []byte) []byte { b[21]++; return b },
		"empty":         func(b []byte) []byte { return nil },
		"software head": func(b []byte) []byte { b[0] = dataKeyV2; return b[:10] },
	} {
		bad := key
		bad.Blob = b64.EncodeToString(change(bytes.Clone(good)))
		if err := tb.AddDataKey(k, bad, "2468", datacrypttest.New(), dk.dir); err == nil || ta.IsResult(err, ta.ResultMACInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	other := key
	other.PIN = false
	if err := tb.AddDataKey(k, other, "", datacrypttest.New(), dk.dir); err == nil || errors.Is(err, ErrDataKeyPIN) {
		t.Errorf("the file's PIN flag not the blob's: %v", err)
	}
	if err := tb.AddDataKey(k, key, "2468", datacrypttest.New(), dk.dir); err != nil {
		t.Error(err)
	}
}

// A factory reset (the data keys destroyed, a new data salt, the record of
// the TA kept, as package wipe does) ends the old installation's keys in
// the TA at the new one's first key: the old domains destroyed first, so
// the old blobs open nowhere, and the record naming the new ones alone.
// A destroy the TA fails fails the new key and keeps the old domain
// recorded, destroyed at the next try; the record names a new domain
// before the TA makes a key of it. Another state directory on the same
// TA (the selftest's) keeps its keys. Before, the old installation's wraps
// stayed in the TA and opened.
func TestTEEDataKeysReset(t *testing.T) {
	f := newFakeTA()
	dk, tb := teeDataKeys(t, f)
	other, _ := teeDataKeys(t, f)
	classes := []string{datacrypt.DE, datacrypt.CE}
	for _, d := range []*DataKeys{dk, other} {
		for _, c := range classes {
			if _, err := d.Ensure(c); err != nil {
				t.Fatal(err)
			}
		}
	}
	domains := func(d *DataKeys) (cls [][]byte, doms []string) {
		t.Helper()
		for _, c := range classes {
			cl, err := TEEDataClass(d.dir, c)
			if err != nil {
				t.Fatal(err)
			}
			cls, doms = append(cls, cl), append(doms, hex.EncodeToString(ta.DataDomain(cl)))
		}
		return cls, doms
	}
	recorded := func() []string {
		t.Helper()
		return slices.Sorted(slices.Values(readDeviceTEE(t, dk.dir).Data))
	}
	oldClasses, oldDoms := domains(dk)
	otherClasses, _ := domains(other)
	var oldBlobs [][]byte
	for _, c := range classes {
		b, _ := b64.DecodeString(keyFile(t, dk, c).Blob)
		oldBlobs = append(oldBlobs, b)
	}
	if got := recorded(); !slices.Equal(got, slices.Sorted(slices.Values(oldDoms))) {
		t.Fatalf("recorded %v, want %v", got, oldDoms)
	}
	reset := func() *DataKeys {
		t.Helper()
		if err := os.RemoveAll(DataKeysDir(dk.dir)); err != nil {
			t.Fatal(err)
		}
		if err := NewDataSalt(dk.dir); err != nil {
			t.Fatal(err)
		}
		d, err := OpenDataKeys(dk.dir, tb)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	now := reset()
	f.destroyFail = taErr(ta.ResultBusy)
	if _, err := now.Ensure(datacrypt.DE); !ta.IsResult(err, ta.ResultBusy) {
		t.Errorf("the TA failing the destroy: %v", err)
	}
	if got := recorded(); !slices.Equal(got, slices.Sorted(slices.Values(oldDoms))) || f.data.Wraps(oldClasses[0]) != 1 {
		t.Errorf("after a failed destroy: recorded %v, %d old wraps", got, f.data.Wraps(oldClasses[0]))
	}
	f.destroyFail = nil
	for _, c := range classes {
		if _, err := now.Ensure(c); err != nil {
			t.Fatal(err)
		}
	}
	for i, cl := range oldClasses {
		if _, err := f.data.DataUnwrap(cl, oldBlobs[i], nil); !ta.IsResult(err, ta.ResultItemNotFound) || f.data.Wraps(cl) != 0 {
			t.Errorf("the old %s key: %v, %d wraps", classes[i], err, f.data.Wraps(cl))
		}
	}
	newClasses, newDoms := domains(now)
	for i, c := range classes {
		b, _ := b64.DecodeString(keyFile(t, now, c).Blob)
		if _, err := f.data.DataUnwrap(newClasses[i], b, nil); err != nil {
			t.Errorf("the new %s key: %v", c, err)
		}
	}
	if got := recorded(); !slices.Equal(got, slices.Sorted(slices.Values(newDoms))) {
		t.Errorf("recorded %v, want %v", got, newDoms)
	}
	for _, cl := range otherClasses {
		if f.data.Wraps(cl) != 1 {
			t.Errorf("another state directory's keys: %d wraps", f.data.Wraps(cl))
		}
	}

	again := reset()
	f.newFail = taErr(ta.ResultBusy)
	if _, err := again.Ensure(datacrypt.DE); !ta.IsResult(err, ta.ResultBusy) {
		t.Errorf("the TA failing DATA_NEW: %v", err)
	}
	next, err := TEEDataClass(dk.dir, datacrypt.DE)
	if err != nil {
		t.Fatal(err)
	}
	if got := recorded(); !slices.Equal(got, []string{hex.EncodeToString(ta.DataDomain(next))}) || f.data.Wraps(newClasses[0]) != 0 {
		t.Errorf("a new domain not made: recorded %v, %d wraps of the one before", got, f.data.Wraps(newClasses[0]))
	}
}
