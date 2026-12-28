package keystore

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/gm"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// The software backend keeps every file and canonical message as the
// store kept them before it had a backend, so that what a phone wrote
// before an update opens, verifies and checks after it: each is recomputed
// here from the device key's file and the data salt alone. The class
// directories (layout.go) change where the files are, not what they hold.
func TestSoftwareBackendKeepsTheFormats(t *testing.T) {
	t.Run("one directory", func(t *testing.T) { keepsTheFormats(t, "keystore/", "keystore/") })
	t.Run("class directories", func(t *testing.T) { keepsTheFormats(t, "keystore/de/", "keystore/ce/") })
}

// keepsTheFormats is TestSoftwareBackendKeepsTheFormats with the device
// class's files under de and the credential class's under ce.
func keepsTheFormats(t *testing.T, de, ce string) {
	dir := t.TempDir()
	if de != "keystore/" {
		classDirs(t, dir)
	}
	ls := openLock(t, dir)
	read := func(rel string) []byte {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	unb64 := func(s string) []byte {
		t.Helper()
		raw, err := b64.DecodeString(strings.TrimSpace(s))
		if err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		return raw
	}
	seed := unb64(string(read("keystore/device.key")))
	dev := ed25519.NewKeyFromSeed(seed)
	devPub := dev.Public().(ed25519.PublicKey)
	salt := read("keystore/data.salt")
	derive := func(label string) []byte {
		m := hmac.New(sha256.New, seed)
		m.Write([]byte(label))
		m.Write([]byte{0})
		m.Write(salt)
		return m.Sum(nil)
	}
	open := func(key, sealed, ad []byte) []byte {
		t.Helper()
		block, err := aes.NewCipher(key)
		if err != nil {
			t.Fatal(err)
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			t.Fatal(err)
		}
		if len(sealed) < gcm.NonceSize() {
			t.Fatalf("sealed: %d bytes", len(sealed))
		}
		plain, err := gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], ad)
		if err != nil {
			t.Fatalf("does not open under the derived key: %v", err)
		}
		return plain
	}
	checkPIN := func(rel, label, pin string) {
		t.Helper()
		var f struct {
			Salt, Hash string
			Iter       int
		}
		if err := json.Unmarshal(read(rel), &f); err != nil {
			t.Fatal(err)
		}
		s, _ := hex.DecodeString(f.Salt)
		m := hmac.New(sha256.New, derive(label))
		m.Write([]byte(pin))
		k, err := pbkdf2.Key(sha256.New, string(m.Sum(nil)), s, f.Iter, 32)
		if err != nil || len(s) != 16 || f.Iter != 1000 || hex.EncodeToString(k) != f.Hash {
			t.Errorf("%s: not PBKDF2 of the PIN under %s: %+v %v", rel, label, f, err)
		}
	}

	id, pub, pubSM2 := ls.CSR()
	if id != DeviceIDFor(devPub) || pub != b64.EncodeToString(devPub) {
		t.Fatalf("the device key: %s %s", id, pub)
	}
	sm2, err := gm.NewPrivateKey(unb64(string(read("keystore/device-sm2.key"))))
	if err != nil || b64.EncodeToString(sm2.PublicKey.Bytes()) != pubSM2 {
		t.Fatalf("the SM2 device key: %v", err)
	}

	const app = "com.example.pay"
	p, err := ls.Sign(app, "codes", "", "payload")
	if err != nil {
		t.Fatal(err)
	}
	var k struct{ Priv, Pub, Cert string }
	if err := json.Unmarshal(read(ce+"apps/"+app+"/codes.json"), &k); err != nil {
		t.Fatal(err)
	}
	appPub := ed25519.NewKeyFromSeed(unb64(k.Priv)).Public().(ed25519.PublicKey)
	if b64.EncodeToString(appPub) != k.Pub || k.Pub != p.AppPub {
		t.Errorf("an app key's file holds no seed of its key: %+v", k)
	}
	if !ed25519.Verify(devPub, AppKeyCertMsgAlg(id, app, "codes", "", false, k.Pub), unb64(k.Cert)) {
		t.Error("the app key's certificate")
	}
	if !ed25519.Verify(appPub, []byte(p.Digest), unb64(p.Sig)) {
		t.Error("the app key's signature")
	}
	p, err = ls.Sign(app, "codes-sm2", AlgSM2, "payload")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(read(ce+"apps/"+app+"/codes-sm2.json"), &k); err != nil {
		t.Fatal(err)
	}
	appSM2, err := gm.NewPrivateKey(unb64(k.Priv))
	if err != nil || b64.EncodeToString(appSM2.PublicKey.Bytes()) != k.Pub || k.Pub != p.AppPub {
		t.Errorf("an SM2 app key's file: %+v %v", k, err)
	}
	if !gm.Verify(&sm2.PublicKey, gm.DefaultUID, AppKeyCertMsgAlg(id, app, "codes-sm2", AlgSM2, false, k.Pub), unb64(k.Cert)) {
		t.Error("the SM2 app key's certificate")
	}

	a, err := ls.AttestWith(app, "nonce", "", ui.AttestSignals{DevInstall: true, DevKey: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	if !ed25519.Verify(devPub, AttestMsg(id, app, "nonce", a.Boot), unb64(a.Sig)) ||
		!ed25519.Verify(devPub, AttestSignalsMsg(id, app, "nonce", a.Boot, *a.Signals), unb64(a.SigSignals)) ||
		!ed25519.Verify(devPub, AttestSignalsMsgV2(id, app, "nonce", a.Boot, *a.Signals), unb64(a.SigSignalsV2)) ||
		a.Security != ui.SecuritySoftware {
		t.Errorf("the attestation: %+v", a)
	}

	pushPub, err := ls.PushKey(app)
	if err != nil {
		t.Fatal(err)
	}
	if raw := read(ce + "push/" + app + ".key"); len(raw) != 32 {
		t.Errorf("a push key's file: %d bytes", len(raw))
	}
	if _, err := ls.RotatePush(app); err != nil {
		t.Fatal(err)
	}
	if prev, err := push.ReadKey(filepath.Join(dir, ce+"push", app+".prev.key")); err != nil || push.PublicKey(prev) != pushPub {
		t.Errorf("the push key kept as the previous one: %v", err)
	}

	sealed, err := ls.SealSecret("wifi", []byte("hunter2"))
	if err != nil || !strings.HasPrefix(sealed, sealedPrefix) {
		t.Fatalf("%q %v", sealed, err)
	}
	raw, err := b64url.DecodeString(strings.TrimPrefix(sealed, sealedPrefix))
	if err != nil {
		t.Fatal(err)
	}
	if got := open(derive("kario-system-secrets"), raw, []byte("wifi")); string(got) != "hunter2" {
		t.Errorf("a system secret: %q", got)
	}

	sealed, err = ls.Seal(app, "notes", []byte("kept"))
	if err != nil || !strings.HasPrefix(sealed, appSealedPrefix) {
		t.Fatalf("%q %v", sealed, err)
	}
	if raw, err = b64url.DecodeString(strings.TrimPrefix(sealed, appSealedPrefix)); err != nil {
		t.Fatal(err)
	}
	m := hmac.New(sha256.New, derive("kario-app-seal"))
	m.Write([]byte(app))
	m.Write([]byte{0})
	m.Write(unb64(string(read(ce + "apps/" + app + "/" + sealKeyName))))
	key := m.Sum(nil)
	kid := sha256.Sum256(append([]byte("kario-app-seal-kid\x00"), key...))
	if !bytes.Equal(raw[:sealOwnerLen], sealOwner(app)) || !bytes.Equal(raw[sealOwnerLen:sealHead], kid[:sealKIDLen]) {
		t.Errorf("an app's sealed data: its head %x", raw[:sealHead])
	}
	if got := open(key, raw[sealHead:], sealAD(app, "notes")); string(got) != "kept" {
		t.Errorf("an app's sealed data: %q", got)
	}

	if r, err := ls.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatalf("%+v %v", r, err)
	}
	checkPIN(de+"lock.json", "kario-lock-pin", "2468")
	if r, err := ls.SetParentPIN("", "1357"); err != nil || !r.OK {
		t.Fatalf("%+v %v", r, err)
	}
	checkPIN(de+"parent.json", "kario-parental-pin", "1357")
	if r, err := ls.SetPayPIN(DefaultPIN, "135790"); err != nil || !r.OK {
		t.Fatalf("%+v %v", r, err)
	}
	checkPIN(ce+"pin.json", "kario-payment-pin", "135790")

	ls.enrol(t, "2468", "thumb", "Thumb")
	ls.CancelSensor()
	var fp struct{ Fingers []struct{ Template string } }
	if err := json.Unmarshal(read(ce+"fingerprints.json"), &fp); err != nil || len(fp.Fingers) != 1 {
		t.Fatalf("fingerprints.json: %+v %v", fp, err)
	}
	if got := open(derive("kario-fingerprint-templates"), unb64(fp.Fingers[0].Template), nil); len(got) == 0 {
		t.Error("an empty fingerprint template")
	}

	// The wrong tries in a row are each PIN file's failures field, last,
	// in the file and in its copy, through wrong tries, a wait, a try
	// refused during it, a restart and the right PIN that clears them.
	type pinFile struct {
		Default  bool   `json:"default,omitempty"`
		Salt     string `json:"salt,omitempty"`
		Hash     string `json:"hash,omitempty"`
		Iter     int    `json:"iter,omitempty"`
		User     uint64 `json:"user,omitempty"`
		Failures int    `json:"failures,omitempty"`
	}
	counted := func(rel string, failures int) {
		t.Helper()
		raw := read(rel)
		var f pinFile
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatal(err)
		}
		f.Failures = failures
		if want, _ := json.MarshalIndent(f, "", "  "); !bytes.Equal(raw, want) {
			t.Errorf("%s: %s, want %s", rel, raw, want)
		}
		if kept := read(rel + statefile.Bak); !bytes.Equal(kept, raw) {
			t.Errorf("%s's copy: %s, the file: %s", rel, kept, raw)
		}
	}
	for range 2 {
		ls.VerifyLockPIN("0000", 0)
	}
	counted(de+"lock.json", 2)
	for range 5 {
		ls.VerifyParentPIN("0000")
		confirmPay(ls, "000000")
	}
	if r, _ := ls.VerifyParentPIN("1357"); r.OK || r.Failures != 5 || r.WaitMS != 30_000 {
		t.Fatalf("the right parental PIN during the wait: %+v", r)
	}
	counted(de+"parent.json", 5)
	counted(ce+"pin.json", 5)
	again := openLock(t, dir)
	if st := again.ParentStatus(); st.Failures != 5 || st.WaitMS != 30_000 {
		t.Fatalf("the parental PIN after a restart: %+v", st)
	}
	counted(de+"lock.json", 2)
	counted(de+"parent.json", 5)
	counted(ce+"pin.json", 5)
	again.pass(30 * time.Second)
	if r, _ := again.VerifyLockPIN("2468", 0); !r.OK {
		t.Fatalf("the PIN: %+v", r)
	}
	if r, _ := again.VerifyParentPIN("1357"); !r.OK {
		t.Fatalf("the parental PIN after the wait: %+v", r)
	}
	if r, err := confirmPay(again, "135790"); err != nil || !r.OK {
		t.Fatalf("the payment PIN after the wait: %+v %v", r, err)
	}
	counted(de+"lock.json", 0)
	counted(de+"parent.json", 0)
	counted(ce+"pin.json", 0)
	again.CancelSensor()
}
