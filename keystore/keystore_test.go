package keystore

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/statefile/statefiletest"
	"github.com/kario-os/kario/ui"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

// A store the factory did not certify (certifyHere) opens again where no
// file can be written, as phone-keystored starts on a full data partition:
// what it keeps is read, nothing written again.
func TestReopensWithNoRoom(t *testing.T) {
	s, dir := open(t)
	statefiletest.FailPast(t, 0, func() {
		again, err := Open(dir)
		if err != nil {
			t.Fatalf("reopened with no room to write: %v", err)
		}
		if again.deviceID != s.deviceID || again.devCert != s.devCert {
			t.Errorf("reopened as %s (%s), was %s (%s)", again.deviceID, again.devCert, s.deviceID, s.devCert)
		}
	})
}

func TestConfirmChainVerifies(t *testing.T) {
	s, dir := open(t)
	root, err := LoadRootPub(RootPubPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := s.Confirm("com.example.pay", "pay", "", "Pay Morning Light Cafe ¥18.00", `{"amount":1800}`, DefaultPIN)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyConfirm(root, p, "com.example.pay", "pay", "Pay Morning Light Cafe ¥18.00", `{"amount":1800}`); err != nil {
		t.Fatalf("valid proof rejected: %v", err)
	}
	cases := map[string]func() error{
		"different prompt shown": func() error {
			return VerifyConfirm(root, p, "com.example.pay", "pay", "Pay Morning Light Cafe ¥1,800.00", `{"amount":1800}`)
		},
		"different payload": func() error {
			return VerifyConfirm(root, p, "com.example.pay", "pay", "Pay Morning Light Cafe ¥18.00", `{"amount":180000}`)
		},
		"other app": func() error {
			return VerifyConfirm(root, p, "com.evil.app", "pay", "Pay Morning Light Cafe ¥18.00", `{"amount":1800}`)
		},
	}
	for name, f := range cases {
		if f() == nil {
			t.Errorf("%s: tampered proof accepted", name)
		}
	}
	other, _ := open(t)
	q, _, _ := other.Confirm("com.example.pay", "pay", "", "x", "y", DefaultPIN)
	if VerifyConfirm(root, q, "com.example.pay", "pay", "x", "y") == nil {
		t.Error("proof from a device not issued by this root accepted")
	}
}

func TestSignKeyIsNotUserAuth(t *testing.T) {
	s, dir := open(t)
	root, _ := LoadRootPub(RootPubPath(dir))
	p, err := s.Sign("com.example.pay", "paycode", "", "PAYCODE|1")
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySign(root, p, "com.example.pay", "paycode", "PAYCODE|1"); err != nil {
		t.Fatal(err)
	}
	if VerifyConfirm(root, p, "com.example.pay", "paycode", "", "PAYCODE|1") == nil {
		t.Error("a key without user auth passed as user-confirmed")
	}
	if _, _, err := s.Confirm("com.example.pay", "paycode", "", "p", "x", DefaultPIN); err == nil {
		t.Error("same alias reused with a different user-auth policy")
	}
}

// barKeys are the confirmation keys of each algorithm the "|" tests use.
var barKeys = map[string]string{"": "pay", AlgSM2: "pay-gm", AlgP256: "pay-p256"}

// The confirmed message joins its fields with "|", so a prompt with one
// splits from its payload in two ways: "Pay ¥1|x" with "y" has the digest
// of "Pay ¥1" with "x|y". The keystore signs no such prompt, with either
// algorithm, and the wrong PIN that came with it does not count.
func TestConfirmRefusesPromptWithBar(t *testing.T) {
	s, _ := open(t)
	for alg, key := range barKeys {
		if ConfirmDigestAlg(alg, "com.example.pay", key, "Pay ¥1|x", "y") != ConfirmDigestAlg(alg, "com.example.pay", key, "Pay ¥1", "x|y") {
			t.Fatalf("%q: the two splits have digests of their own", alg)
		}
		if _, _, err := s.Confirm("com.example.pay", key, alg, "Pay ¥1|x", "y", DefaultPIN); !errors.Is(err, ErrPromptBar) {
			t.Fatalf("%q: a prompt with a bar: %v", alg, err)
		}
		if _, _, err := s.Confirm("com.example.pay", key, alg, "Pay ¥1|x", "y", "000000"); !errors.Is(err, ErrPromptBar) {
			t.Fatalf("%q: a prompt with a bar and a wrong PIN: %v", alg, err)
		}
	}
	if st := s.PayStatus(); st.Failures != 0 {
		t.Fatalf("a refused prompt counted its PIN: %+v", st)
	}
}

// A relying party is never told that the user saw a prompt with a "|": the
// proof of "Pay ¥1" with "x|y" does not verify as "Pay ¥1|x" with "y",
// with either algorithm, while a payload may hold any.
func TestVerifyConfirmRefusesPromptWithBar(t *testing.T) {
	s, dir := open(t)
	root, _ := LoadRootPub(RootPubPath(dir))
	for alg, key := range barKeys {
		p, _, err := s.Confirm("com.example.pay", key, alg, "Pay ¥1", "x|y", DefaultPIN)
		if err != nil {
			t.Fatalf("%q: %v", alg, err)
		}
		if err := VerifyConfirm(root, p, "com.example.pay", key, "Pay ¥1", "x|y"); err != nil {
			t.Fatalf("%q: a payload with a bar: %v", alg, err)
		}
		if err := VerifyConfirm(root, p, "com.example.pay", key, "Pay ¥1|x", "y"); !errors.Is(err, ErrPromptBar) {
			t.Fatalf("%q: verified as the prompt \"Pay ¥1|x\": %v", alg, err)
		}
	}
}

// Outside text goes into a prompt as PromptText has it: every "|" the
// full-width bar, which CheckPrompt takes; other text as it is.
func TestPromptText(t *testing.T) {
	for in, want := range map[string]string{"A|B": "A\uff5cB", "||": "\uff5c\uff5c", "A\uff5cB": "A\uff5cB", "Cafe": "Cafe"} {
		if got := PromptText(in); got != want || CheckPrompt(got) != nil {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// A mini-program's origin may hold a "|" (keyDir), and so the app field may:
// "host/a|b" with alias "pay" and prompt "Pay" joins as "host/a" with alias
// "b" and prompt "pay". That needs no rule: the key is the identity's own,
// its certificate names the app and the alias (which holds no "|",
// CheckKeyName), and VerifyConfirm takes a proof only from the key of the
// app and alias asked.
func TestConfirmOriginWithBar(t *testing.T) {
	s, dir := open(t)
	root, _ := LoadRootPub(RootPubPath(dir))
	const host = "com.example.host"
	if ConfirmDigest(host+"/a|b", "pay", "Pay", "x") != ConfirmDigest(host+"/a", "b", "pay", "Pay|x") {
		t.Fatal("the two splits have digests of their own")
	}
	p, _, err := s.Confirm(host+"/a", "b", "", "pay", "Pay|x", DefaultPIN)
	if err != nil {
		t.Fatal(err)
	}
	if VerifyConfirm(root, p, host+"/a|b", "pay", "Pay", "x") == nil {
		t.Fatal("mini-program a's proof verified as a|b's")
	}
	q := *p
	q.AppID, q.KeyAlias = host+"/a|b", "pay"
	if VerifyConfirm(root, &q, host+"/a|b", "pay", "Pay", "x") == nil {
		t.Fatal("mini-program a's key passed for a|b's")
	}
}

// A server that asks for key "b" takes no signature of key "a", not even
// over the digest computed for "b" (key "a" in the wrong hands): the
// certificate is checked with the proof's alias, the digest with the one
// asked for, and VerifySign holds them to be the same, as VerifyConfirm does.
func TestVerifySignKeyOfAnotherAlias(t *testing.T) {
	s, dir := open(t)
	root, _ := LoadRootPub(RootPubPath(dir))
	const app = "com.example.pay"
	for alg, keys := range map[string][2]string{"": {"a", "b"}, AlgSM2: {"a-gm", "b-gm"}, AlgP256: {"a-p256", "b-p256"}} {
		a, b := keys[0], keys[1]
		p, err := s.Sign(app, a, alg, "x")
		if err != nil {
			t.Fatalf("%q: %v", alg, err)
		}
		s.mu.Lock()
		k, err := s.key(app, a, false, alg)
		s.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		q := *p
		q.Digest = SignDigestAlg(alg, app, b, "x")
		if q.Sig, err = s.be.SignApp(k.Alg, AppKey{Blob: k.Priv, Pub: k.Pub, Cert: k.Cert}, KeyCert{App: app, Alias: a}, "", []byte(q.Digest)); err != nil {
			t.Fatal(err)
		}
		if err := VerifySign(root, &q, app, b, "x"); err == nil || err.Error() != "key belongs to "+app+"/"+a {
			t.Fatalf("%q: key %s's signature checked as key %s's: %v", alg, a, b, err)
		}
		if err := VerifySign(root, p, app, a, "x"); err != nil {
			t.Fatalf("%q: %v", alg, err)
		}
	}
}

// The verifiers refuse to be asked for an identity or alias the keystore
// makes no key for. The certificate and the digests join the two with "|",
// so asked for an alias with one they would take mini-program "o|a"'s key
// "y" as mini-program "o"'s key "a|y", and key "a"'s payload "y|x" as key
// "a|y"'s "x". A mini-program's origin keeps its "|".
func TestVerifyRefusesAliasWithBar(t *testing.T) {
	s, dir := open(t)
	root, _ := LoadRootPub(RootPubPath(dir))
	const host, app = "com.example.host", "com.example.pay"
	p, err := s.Sign(host+"/o|a", "y", "", "x")
	if err != nil {
		t.Fatal(err)
	}
	q := *p
	q.AppID, q.KeyAlias = host+"/o", "a|y"
	if err := VerifySign(root, &q, host+"/o", "a|y", "x"); err == nil || err.Error() != "invalid key alias" {
		t.Errorf("mini-program o|a's key y passed as o's key a|y: %v", err)
	}
	c, _, err := s.Confirm(host+"/o|a", "z", "", "Pay", "x", DefaultPIN)
	if err != nil {
		t.Fatal(err)
	}
	d := *c
	d.AppID, d.KeyAlias = host+"/o", "a|z"
	if err := VerifyConfirm(root, &d, host+"/o", "a|z", "Pay", "x"); err == nil || err.Error() != "invalid key alias" {
		t.Errorf("mini-program o|a's key z confirmed as o's key a|z: %v", err)
	}
	plain, err := s.Sign(app, "a", "", "y|x")
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySign(root, plain, app, "a|y", "x"); err == nil || err.Error() != "invalid key alias" {
		t.Errorf("key a's payload y|x passed as key a|y's x: %v", err)
	}
	if err := VerifySign(root, p, host+"/o|a", "y", "x"); err != nil {
		t.Fatalf("an origin with a bar: %v", err)
	}
	if err := VerifyConfirm(root, c, host+"/o|a", "z", "Pay", "x"); err != nil {
		t.Fatalf("an origin with a bar: %v", err)
	}
	for _, bad := range [][2]string{{app, ""}, {app, "a|"}, {app, "../a"}, {"com.example|pay", "a"}, {"../x", "a"}, {host + "/", "a"}, {host + "/o/p", "a"}} {
		if CheckKeyName(bad[0], bad[1]) == nil || VerifySign(root, plain, bad[0], bad[1], "y|x") == nil || VerifyConfirm(root, c, bad[0], bad[1], "Pay", "x") == nil {
			t.Errorf("identity %q with alias %q accepted", bad[0], bad[1])
		}
	}
}

// An attestation's statement joins the identity, the nonce and the boot
// state with "|", and a mini-program's origin keeps its "|": mini-program
// "o|x"'s attestation of "n" would pass as mini-program "o"'s of "x|n", or
// of "x" with the boot state "n|<boot>". The keystore attests no nonce
// with a "|" and the verifiers take no nonce or boot state with one.
func TestAttestationRefusesBar(t *testing.T) {
	s, dir := open(t)
	root, _ := LoadRootPub(RootPubPath(dir))
	const host = "com.example.host"
	for _, alg := range []string{"", AlgSM2, AlgP256} {
		a, err := s.AttestEnv(host+"/o|x", "n", alg, false, false)
		if err != nil {
			t.Fatalf("%q: %v", alg, err)
		}
		if err := VerifyAttestation(root, a, host+"/o|x", "n"); err != nil {
			t.Fatalf("%q: an origin with a bar: %v", alg, err)
		}
		moved := *a
		moved.AppID, moved.Nonce = host+"/o", "x|n"
		if err := VerifyAttestation(root, &moved, host+"/o", "x|n"); !errors.Is(err, ErrNonceBar) {
			t.Errorf("%q: o|x's attestation of n passed as o's of x|n: %v", alg, err)
		}
		moved = *a
		moved.AppID, moved.Nonce, moved.Boot = host+"/o", "x", "n|"+a.Boot
		if err := VerifyAttestation(root, &moved, host+"/o", "x"); err == nil || !strings.Contains(err.Error(), "boot state") {
			t.Errorf("%q: o|x's attestation of n passed as o's of x with the boot state %q: %v", alg, moved.Boot, err)
		}
	}
	for _, nonce := range []string{"x|n", "|", "n|"} {
		if _, err := s.Attest(host+"/o", nonce, ""); !errors.Is(err, ErrNonceBar) {
			t.Errorf("the keystore attested the nonce %q: %v", nonce, err)
		}
		if _, err := s.AttestEnv(host+"/o", nonce, AlgSM2, false, false); !errors.Is(err, ErrNonceBar) {
			t.Errorf("the keystore attested the nonce %q with signals: %v", nonce, err)
		}
	}
	plain, _ := s.Attest(host, "n", "")
	for _, bad := range [][2]string{{host, "x|n"}, {"com.example|pay", "n"}, {"../x", "n"}, {host + "/", "n"}, {host + "/o/p", "n"}} {
		if CheckAttest(bad[0], bad[1]) == nil || VerifyAttestation(root, plain, bad[0], bad[1]) == nil {
			t.Errorf("identity %q with nonce %q accepted", bad[0], bad[1])
		}
	}

	// A keystore without the rule signed the station's nonce "s" followed
	// by a green boot state, which made an unlocked unit's statement read
	// as green for "s".
	id, pub, pubSM2 := s.CSR()
	csr := CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}
	green := BootGreen + BootVBMeta + testDigest[:64]
	f := &ui.Attestation{DeviceID: id, DevicePub: pub, AppID: ProvisionApp, Nonce: "s", Boot: green + "|" + BootUnlocked}
	f.Sig = b64.EncodeToString(ed25519.Sign(deviceKey(s), ProvisionMsg(id, "s|"+green, BootUnlocked, pub, pubSM2)))
	if err := VerifyPossession(csr, f, "s"); err == nil {
		t.Errorf("an unlocked unit's statement of s|%s passed as green for s", green)
	}
	if a, err := s.Attest(ProvisionApp, "s", ""); err != nil || VerifyPossession(csr, a, "s") != nil {
		t.Fatalf("the station's attestation: %v", err)
	}
}

func TestAttestation(t *testing.T) {
	s, dir := open(t)
	root, _ := LoadRootPub(RootPubPath(dir))
	a, err := s.Attest("com.example.pay", "n1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyAttestation(root, a, "com.example.pay", "n1"); err != nil {
		t.Fatal(err)
	}
	if a.Security != ui.SecuritySoftware {
		t.Errorf("a keystore without a TEE attests security %q", a.Security)
	}
	if VerifyAttestation(root, a, "com.example.pay", "n2") == nil {
		t.Error("replayed attestation accepted for a new nonce")
	}
	if _, err := s.Sign("../etc", "k", "", "x"); err == nil {
		t.Error("path traversal in app id accepted")
	}
}

// A statement as it travels verifies against the roots, or without them
// by its own device key, which signs for the device ID it gives only;
// another app's, a changed one and what is no statement do not.
func TestVerifyStatement(t *testing.T) {
	s, dir := open(t)
	root, _ := LoadRootPub(RootPubPath(dir))
	a, err := s.Attest("system.store", "n1", "")
	if err != nil {
		t.Fatal(err)
	}
	enc := func(a *ui.Attestation) string {
		raw, _ := json.Marshal(a)
		return b64.EncodeToString(raw)
	}
	for _, roots := range []*Roots{root, nil} {
		got, err := VerifyStatement(roots, enc(a), "system.store")
		if err != nil || got.DeviceID != a.DeviceID || got.Nonce != "n1" {
			t.Fatalf("roots %v: %+v %v", roots != nil, got, err)
		}
		if _, err := VerifyStatement(roots, enc(a), "com.example.pay"); err == nil {
			t.Errorf("roots %v: another app's statement", roots != nil)
		}
		changed := *a
		changed.Nonce = "n2"
		if _, err := VerifyStatement(roots, enc(&changed), "system.store"); err == nil {
			t.Errorf("roots %v: a changed nonce", roots != nil)
		}
		for _, junk := range []string{"", "not base64!", b64.EncodeToString([]byte("{")), b64.EncodeToString(make([]byte, maxStatement+1))} {
			if _, err := VerifyStatement(roots, junk, "system.store"); !errors.Is(err, ErrNoStatement) {
				t.Errorf("roots %v: %.20q: %v", roots != nil, junk, err)
			}
		}
	}
	_, other, _ := ed25519.GenerateKey(nil)
	pub := other.Public().(ed25519.PublicKey)
	forged := ui.Attestation{DeviceID: a.DeviceID, DevicePub: b64.EncodeToString(pub), AppID: "system.store", Nonce: "n1", Boot: a.Boot}
	sign := func() {
		forged.Sig = b64.EncodeToString(ed25519.Sign(other, AttestMsg(forged.DeviceID, forged.AppID, forged.Nonce, forged.Boot)))
	}
	sign()
	if _, err := VerifyStatement(nil, enc(&forged), "system.store"); err == nil {
		t.Error("another key's statement for this device's ID")
	}
	forged.DeviceID = DeviceIDFor(pub)
	sign()
	if _, err := VerifyStatement(nil, enc(&forged), "system.store"); err != nil {
		t.Errorf("a key's statement for its own ID: %v", err)
	}
	if _, err := VerifyStatement(root, enc(&forged), "system.store"); err == nil {
		t.Error("an uncertified key's statement against the roots")
	}
}

func TestPushKeys(t *testing.T) {
	dir := t.TempDir()
	ks, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	a, err := ks.PushKey("com.example.a")
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := ks.PushKey("com.example.a"); again != a {
		t.Fatal("push key not kept")
	}
	if b, _ := ks.PushKey("com.example.b"); b == a {
		t.Fatal("two apps share a push key")
	}
	sealed, err := push.Seal(a, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := ks.OpenPush("com.example.a", sealed); err != nil || string(plain) != "secret" {
		t.Fatalf("open: %q %v", plain, err)
	}
	if _, err := ks.OpenPush("com.example.b", sealed); err == nil {
		t.Fatal("another app opened the data")
	}
	if _, err := ks.PushKey("../evil"); err == nil {
		t.Fatal("path in app id accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "apps")); err == nil {
		t.Fatal("key material under an app directory")
	}
}

// cafeOrder is a mini-program named in Chinese (Morning Light Cafe ordering):
// identities keep any UTF-8 and limit characters, not bytes.
const cafeOrder = "com.phone.miniapp/\u6668\u5149\u5496\u5561\u70b9\u9910"

func TestMiniProgramKeys(t *testing.T) {
	s, dir := open(t)
	root, _ := LoadRootPub(RootPubPath(dir))
	host, err := s.Sign("com.phone.miniapp", "pay", "", "x")
	if err != nil {
		t.Fatal(err)
	}
	mp, err := s.Sign(cafeOrder, "pay", "", "x")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := s.Sign("com.phone.miniapp/Another mini-program", "pay", "", "x")
	if mp.AppPub == host.AppPub || mp.AppPub == other.AppPub {
		t.Fatal("a mini-program shares a key with its host or another mini-program")
	}
	if err := VerifySign(root, mp, cafeOrder, "pay", "x"); err != nil {
		t.Fatal(err)
	}
	if VerifySign(root, mp, "com.phone.miniapp", "pay", "x") == nil {
		t.Fatal("a mini-program's signature passed as the host's")
	}
	if again, _ := s.Sign(cafeOrder, "pay", "", "y"); again.AppPub != mp.AppPub {
		t.Fatal("mini-program key not kept")
	}
	for _, bad := range []string{"../cafe", "./x", "com.phone.miniapp/", "com.phone.miniapp/a/b", "com.phone.miniapp/\x00", "../x/cafe", "com.phone.miniapp/" + strings.Repeat("\u957f", MaxOrigin+1)} {
		if _, err := s.Sign(bad, "pay", "", "x"); err == nil {
			t.Errorf("identity %q accepted", bad)
		}
	}
	a, err := s.Attest(cafeOrder, "n", "")
	if err != nil || VerifyAttestation(root, a, cafeOrder, "n") != nil {
		t.Fatalf("mini-program attestation: %v", err)
	}
}

func TestForget(t *testing.T) {
	s, _ := open(t)
	k1, _ := s.Sign("com.example.a", "k", "", "x")
	mp1, _ := s.Sign("com.example.a/mini", "k", "", "x")
	push1, _ := s.PushKey("com.example.a")
	keep, _ := s.Sign("com.example.b", "k", "", "x")
	if err := s.Forget("com.example.a"); err != nil {
		t.Fatal(err)
	}
	if k2, _ := s.Sign("com.example.a", "k", "", "x"); k2.AppPub == k1.AppPub {
		t.Error("app key survived Forget")
	}
	if mp2, _ := s.Sign("com.example.a/mini", "k", "", "x"); mp2.AppPub == mp1.AppPub {
		t.Error("mini-program key survived Forget")
	}
	if push2, _ := s.PushKey("com.example.a"); push2 == push1 {
		t.Error("push key survived Forget")
	}
	if again, _ := s.Sign("com.example.b", "k", "", "x"); again.AppPub != keep.AppPub {
		t.Error("Forget touched another app")
	}
	for _, bad := range []string{"../x", "com.example.a/", "com.example.a/a/b", "../x/mini"} {
		if s.Forget(bad) == nil {
			t.Errorf("Forget accepted %q", bad)
		}
	}
	// The Shell asks again until it hears the answer (svcForgets).
	if err := s.Forget("com.example.a"); err != nil {
		t.Errorf("forgetting again: %v", err)
	}
	if err := s.Forget("com.example.never"); err != nil {
		t.Errorf("forgetting an app with no keys: %v", err)
	}
}

// Forgetting a mini-program (its host deleted it) deletes its keys alone:
// what it sealed no longer opens, and its host's keys, push key and
// sealed data and the other mini-programs' stay. Before, Forget refused a
// mini-program's identity, and its keys went only with its host's.
func TestForgetOneMiniProgram(t *testing.T) {
	s, _ := open(t)
	const host, mini, other = "com.phone.miniapp", "com.phone.miniapp/\u8ba1\u6570\u5668", cafeOrder
	sign := func(id string) string {
		t.Helper()
		p, err := s.Sign(id, "k", "", "x")
		if err != nil {
			t.Fatal(err)
		}
		return p.AppPub
	}
	hostKey, miniKey, otherKey := sign(host), sign(mini), sign(other)
	push1, _ := s.PushKey(host)
	hostSealed := mustSeal(t, s, host, "token", []byte("host"))
	miniSealed := mustSeal(t, s, mini, "token", []byte("mini"))
	otherSealed := mustSeal(t, s, other, "token", []byte("other"))
	if err := s.Forget(mini); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Unseal(mini, "token", miniSealed); !errors.Is(err, ErrSealGone) {
		t.Errorf("the deleted mini-program's sealed data: %q %v, want %v", got, err, ErrSealGone)
	}
	if sign(mini) == miniKey {
		t.Error("the deleted mini-program's key survived Forget")
	}
	if sign(host) != hostKey || sign(other) != otherKey {
		t.Error("Forget of a mini-program touched its host's or another mini-program's key")
	}
	if push2, _ := s.PushKey(host); push2 != push1 {
		t.Error("Forget of a mini-program touched its host's push key")
	}
	for id, sealed := range map[string]string{host: hostSealed, other: otherSealed} {
		if _, err := s.Unseal(id, "token", sealed); err != nil {
			t.Errorf("%s's sealed data after Forget of another: %v", id, err)
		}
	}
	if err := s.Forget(mini); err != nil {
		t.Errorf("forgetting the mini-program again: %v", err)
	}
	if err := s.Forget("com.phone.miniapp/never"); err != nil {
		t.Errorf("forgetting a mini-program with no keys: %v", err)
	}
}

func TestPushKeyRotation(t *testing.T) {
	s, _ := open(t)
	k1, _ := s.PushKey("com.example.a")
	old, _ := push.Seal(k1, []byte("before"))
	k2, err := s.RotatePush("com.example.a")
	if err != nil || k2 == k1 {
		t.Fatalf("rotate: %v", err)
	}
	if again, _ := s.PushKey("com.example.a"); again != k2 {
		t.Fatal("the new key is not current")
	}
	fresh, _ := push.Seal(k2, []byte("after"))
	for sealed, want := range map[string]string{old: "before", fresh: "after"} {
		if plain, err := s.OpenPush("com.example.a", sealed); err != nil || string(plain) != want {
			t.Fatalf("open %q: %q %v", want, plain, err)
		}
	}
	if _, err := s.RotatePush("com.example.a"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenPush("com.example.a", old); err == nil {
		t.Fatal("data sealed two keys ago still opens")
	}
	if plain, err := s.OpenPush("com.example.a", fresh); err != nil || string(plain) != "after" {
		t.Fatal("the previous key no longer opens")
	}
	if err := s.Forget("com.example.a"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenPush("com.example.a", fresh); err == nil {
		t.Fatal("previous push key survived Forget")
	}
}

// keystored answers each request in a goroutine of its own: an app killed
// while it fetched its first push key and started again asks a second
// time before the first key is on the disk. Both get the key that stays,
// so what the app's server seals to either opens.
func TestFirstPushKeyAskedTwiceAtOnce(t *testing.T) {
	s, _ := open(t)
	for round := range 20 {
		app := fmt.Sprintf("com.example.a%d", round)
		keys := make([]string, 4)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range keys {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if i%2 == 1 {
					// A sealed push arriving meanwhile: opening makes the key too.
					_, _ = s.OpenPush(app, "e1.AAAA")
				}
				k, err := s.PushKey(app)
				if err != nil {
					t.Error(err)
				}
				keys[i] = k
			}()
		}
		close(start)
		wg.Wait()
		for _, k := range keys {
			sealed, err := push.Seal(k, []byte("hi"))
			if err != nil {
				t.Fatalf("round %d: key %q: %v", round, k, err)
			}
			if _, err := s.OpenPush(app, sealed); err != nil {
				t.Fatalf("round %d: keys handed out %q: one of them does not open: %v", round, keys, err)
			}
		}
	}
}

// A push key torn by a power cut, or a rotation cut short by a full disk,
// still opens what the app's server sealed to the key it knows.
func TestPushKeysSurviveACut(t *testing.T) {
	s, dir := open(t)
	const app = "com.example.a"
	keys := filepath.Join(dir, "keystore", "push")
	k1, err := s.PushKey(app)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := push.Seal(k1, []byte("before"))
	opens := func(what, sealed, want string) {
		t.Helper()
		if plain, err := s.OpenPush(app, sealed); err != nil || string(plain) != want {
			t.Fatalf("%s: open %q: %q %v", what, want, plain, err)
		}
	}
	tear := func(name string) {
		t.Helper()
		p := filepath.Join(keys, name)
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, raw[:len(raw)/2], 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tear(app + ".key")
	if again, err := s.PushKey(app); err != nil || again != k1 {
		t.Fatalf("torn: the key changed (%v)", err)
	}
	opens("torn", old, "before")

	statefiletest.FailPast(t, 16, func() {
		if _, err := s.RotatePush(app); err == nil {
			t.Error("a rotation written past a full disk")
		}
	})
	if again, err := s.PushKey(app); err != nil || again != k1 {
		t.Fatalf("rotation cut short: the current key changed (%v)", err)
	}
	opens("rotation cut short", old, "before")

	k2, err := s.RotatePush(app)
	if err != nil || k2 == k1 {
		t.Fatalf("rotate: %v", err)
	}
	tear(app + ".prev.key")
	opens("previous key torn", old, "before")
	fresh, _ := push.Seal(k2, []byte("after"))
	opens("previous key torn", fresh, "after")

	if err := s.Forget(app); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(keys); len(ents) != 0 {
		t.Fatalf("left after Forget: %v", ents)
	}
}

func TestUnlock(t *testing.T) {
	s, dir := open(t)
	root, _ := LoadRootPub(RootPubPath(dir))
	k1, _ := s.Sign("com.example.a", "k", "", "x")
	p1, _ := s.PushKey("com.example.a")
	if err := s.SetUnlocked(true); err != nil {
		t.Fatal(err)
	}
	a, _ := s.Attest("com.example.a", "n", "")
	if a.Boot != BootUnlocked || VerifyAttestation(root, a, "com.example.a", "n") != nil {
		t.Fatalf("unlocked attestation: boot %q", a.Boot)
	}
	if k2, _ := s.Sign("com.example.a", "k", "", "x"); k2.AppPub == k1.AppPub {
		t.Fatal("app key survived unlocking")
	}
	if p2, _ := s.PushKey("com.example.a"); p2 == p1 {
		t.Fatal("push key survived unlocking")
	}
	k3, _ := s.Sign("com.example.a", "k", "", "x")
	if err := s.SetUnlocked(false); err != nil {
		t.Fatal(err)
	}
	if a, _ := s.Attest("com.example.a", "n", ""); a.Boot != BootState {
		t.Fatalf("locked again: boot %q", a.Boot)
	}
	if k4, _ := s.Sign("com.example.a", "k", "", "x"); k4.AppPub == k3.AppPub {
		t.Fatal("a key made while unlocked survived locking")
	}
	// An unlocked device cannot pass itself off as locked.
	_ = s.SetUnlocked(true)
	forged, _ := s.Attest("com.example.a", "n3", "")
	forged.Boot = BootState
	if VerifyAttestation(root, forged, "com.example.a", "n3") == nil {
		t.Fatal("an attestation edited to say verified boot passed")
	}
}

func TestSM2AppKey(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	root, err := LoadRootPub(RootPubPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	prompt, payload := "Pay Morning Light Cafe ¥18.00", `{"amount":1800}`
	p, _, err := s.Confirm("com.example.pay", "pay-gm", AlgSM2, prompt, payload, DefaultPIN)
	if err != nil {
		t.Fatal(err)
	}
	if p.Alg != AlgSM2 || p.Digest != digestSM3("phone-confirm-v0", "com.example.pay", "pay-gm", prompt, payload) {
		t.Fatalf("not an SM2/SM3 proof: %+v", p)
	}
	if err := VerifyConfirm(root, p, "com.example.pay", "pay-gm", prompt, payload); err != nil {
		t.Fatal(err)
	}
	if err := VerifyConfirm(root, p, "com.example.pay", "pay-gm", prompt, `{"amount":18000}`); err == nil {
		t.Fatal("other amount verified")
	}
	forged := *p
	forged.Alg = ""
	if err := VerifyConfirm(root, &forged, "com.example.pay", "pay-gm", prompt, payload); err == nil {
		t.Fatal("SM2 proof accepted as Ed25519")
	}
	if _, _, err := s.Confirm("com.example.pay", "pay-gm", "", prompt, payload, DefaultPIN); err == nil {
		t.Fatal("SM2 key used as Ed25519")
	}
	q, err := s.Sign("com.example.pay", "code-gm", AlgSM2, "PAYCODE|1")
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySign(root, q, "com.example.pay", "code-gm", "PAYCODE|1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Sign("com.example.pay", "x", "rsa", "p"); err == nil {
		t.Fatal("unknown algorithm accepted")
	}
}

// P-256 keys work as SM2 keys do, with SHA-256 digests and r||s signatures,
// on the device's P-256 key, which the Ed25519 root certifies: root.pub
// stays as it was.
func TestP256AppKey(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	root, err := LoadRootPub(RootPubPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	prompt, payload := "Pay Morning Light Cafe ¥18.00", `{"amount":1800}`
	p, _, err := s.Confirm("com.example.pay", "pay-p256", AlgP256, prompt, payload, DefaultPIN)
	if err != nil {
		t.Fatal(err)
	}
	if p.Alg != AlgP256 || p.Digest != ConfirmDigest("com.example.pay", "pay-p256", prompt, payload) {
		t.Fatalf("not a P-256/SHA-256 proof: %+v", p)
	}
	if err := VerifyConfirm(root, p, "com.example.pay", "pay-p256", prompt, payload); err != nil {
		t.Fatal(err)
	}
	if err := VerifyConfirm(root, p, "com.example.pay", "pay-p256", prompt, `{"amount":18000}`); err == nil {
		t.Fatal("other amount verified")
	}
	for _, alg := range []string{"", AlgSM2} {
		forged := *p
		forged.Alg = alg
		if err := VerifyConfirm(root, &forged, "com.example.pay", "pay-p256", prompt, payload); err == nil {
			t.Fatalf("P-256 proof accepted as %q", alg)
		}
	}
	if _, _, err := s.Confirm("com.example.pay", "pay-p256", "", prompt, payload, DefaultPIN); err == nil {
		t.Fatal("P-256 key used as Ed25519")
	}
	pubRaw, _ := b64.DecodeString(p.AppPub)
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), pubRaw)
	if err != nil || len(pubRaw) != 65 {
		t.Fatalf("app key %q: %v", p.AppPub, err)
	}
	sig, _ := b64.DecodeString(p.Sig)
	if len(sig) != 64 {
		t.Fatalf("a signature of %d bytes", len(sig))
	}
	r, ss := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
	h := sha256.Sum256([]byte(p.Digest))
	if !ecdsa.Verify(pub, h[:], r, ss) {
		t.Fatal("not r||s over SHA-256 of the digest")
	}
	der, _ := asn1.Marshal(struct{ R, S *big.Int }{r, ss})
	asDER := *p
	asDER.Sig = b64.EncodeToString(der)
	if err := VerifyConfirm(root, &asDER, "com.example.pay", "pay-p256", prompt, payload); err == nil {
		t.Fatal("an ASN.1 DER signature verified")
	}
	q, err := s.Sign("com.example.pay", "code-p256", AlgP256, "PAYCODE|1")
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySign(root, q, "com.example.pay", "code-p256", "PAYCODE|1"); err != nil {
		t.Fatal(err)
	}
	a, err := s.AttestEnv("com.example.pay", "n", AlgP256, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyAttestation(root, a, "com.example.pay", "n"); err != nil {
		t.Fatal(err)
	}
	if a.Alg != AlgP256 || a.DevicePub != q.DevicePub || a.DevicePub != s.DevicePubP256() || a.DeviceCert != p.DeviceCert {
		t.Fatalf("not the device's P-256 chain: %+v", a)
	}
	for _, alg := range []string{"", AlgSM2} {
		forged := *a
		forged.Alg = alg
		if VerifyAttestation(root, &forged, "com.example.pay", "n") == nil {
			t.Fatalf("P-256 attestation accepted as %q", alg)
		}
	}
	ed, _ := s.Attest("com.example.pay", "n", "")
	swapped := *a
	swapped.DeviceCert = ed.DeviceCert
	if VerifyAttestation(root, &swapped, "com.example.pay", "n") == nil {
		t.Fatal("the Ed25519 device certificate passed for the P-256 key")
	}
	other, odir := open(t)
	otherRoot, _ := LoadRootPub(RootPubPath(odir))
	if VerifyAttestation(otherRoot, a, "com.example.pay", "n") == nil {
		t.Fatal("attestation from a device not issued by this root accepted")
	}
	if o, _ := other.Attest("com.example.pay", "n", AlgP256); o == nil || o.DevicePub == a.DevicePub {
		t.Fatal("two devices with one P-256 key")
	}
	want := (&Roots{Ed25519: root.Ed25519, SM2: root.SM2}).String()
	if raw, _ := os.ReadFile(RootPubPath(dir)); string(raw) != want {
		t.Fatalf("root.pub changed:\n%s\nwant\n%s", raw, want)
	}
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := again.Attest("com.example.pay", "n", AlgP256)
	if err != nil || b.DevicePub != a.DevicePub || VerifyAttestation(root, b, "com.example.pay", "n") != nil {
		t.Fatalf("the P-256 chain after reopening: %v", err)
	}
	if d, _ := s.Sign("com.example.pay", "code", "", "x"); d.Alg != "" {
		t.Fatalf("the default algorithm is %q", d.Alg)
	}
	if _, err := s.Sign("com.example.pay", "x", "P-256", "p"); err == nil {
		t.Fatal("unknown algorithm accepted")
	}
}
