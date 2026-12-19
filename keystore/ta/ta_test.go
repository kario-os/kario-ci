package ta

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const (
	header   = "../../tee/ta/kario/include/kario_ta.h"
	makefile = "../../tee/ta/kario/Makefile"
	source   = "../../tee/ta/kario/kario_ta.c"
)

// The TA's header and this package are one protocol in two languages.
func TestHeaderMatches(t *testing.T) {
	b, err := os.ReadFile(header)
	if err != nil {
		t.Fatal(err)
	}
	text := regexp.MustCompile(`\\\n`).ReplaceAllString(string(b), " ")
	defs := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^#define[ \t]+(KARIO_TA_\w+)[ \t]+(.+)$`).FindAllStringSubmatch(text, -1) {
		defs[m[1]] = strings.TrimSpace(m[2])
	}
	num := func(name string) int64 {
		t.Helper()
		v, ok := defs[name]
		if !ok {
			t.Fatalf("%s: no %s", header, name)
		}
		n, err := strconv.ParseInt(v, 0, 64)
		if err != nil {
			t.Fatalf("%s: %s is %q", header, name, v)
		}
		return n
	}
	for name, want := range map[string]int64{
		"KARIO_TA_PROTOCOL":         Protocol,
		"KARIO_TA_CMD_VERSION":      CmdVersion,
		"KARIO_TA_CMD_GENERATE":     CmdGenerate,
		"KARIO_TA_CMD_PUBLIC_KEY":   CmdPublicKey,
		"KARIO_TA_CMD_SIGN":         CmdSign,
		"KARIO_TA_CMD_DELETE":       CmdDelete,
		"KARIO_TA_CMD_STATEMENT":    CmdStatement,
		"KARIO_TA_ALG_P256":         int64(P256),
		"KARIO_TA_ALG_ED25519":      int64(Ed25519),
		"KARIO_TA_KEY_DEVICE":       KeyDevice,
		"KARIO_TA_KEY_SELFTEST":     KeySelftest,
		"KARIO_TA_MSG_MAX":          MsgMax,
		"KARIO_TA_P256_PUB_LEN":     int64(P256.PubLen()),
		"KARIO_TA_ED25519_PUB_LEN":  int64(Ed25519.PubLen()),
		"KARIO_TA_SIG_LEN":          SigLen,
		"KARIO_TA_STATEMENT_IN_MAX": StatementInMax,
	} {
		if got := num(name); got != want {
			t.Errorf("%s is %d, the Go side's %d", name, got, want)
		}
	}
	for name, want := range map[string]string{"KARIO_TA_UUID_STR": UUID, "KARIO_TA_STATEMENT_TAG": StatementTag, "KARIO_TA_STATEMENT_V0": StatementV0} {
		if got := defs[name]; got != strconv.Quote(want) {
			t.Errorf("%s is %s, want %q", name, got, want)
		}
	}
	// TEE_UUID's fields: time low, mid, high and version, then 8 bytes.
	raw, err := hex.DecodeString(strings.ReplaceAll(UUID, "-", ""))
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("{ 0x%x, 0x%x, 0x%x, { ", raw[:4], raw[4:6], raw[6:8])
	for i, c := range raw[8:] {
		if i > 0 {
			want += ", "
		}
		want += fmt.Sprintf("0x%02x", c)
	}
	want += " } }"
	if got := strings.Join(strings.Fields(defs["KARIO_TA_UUID"]), " "); got != want {
		t.Errorf("KARIO_TA_UUID is %s, want %s", got, want)
	}
	mk, err := os.ReadFile(makefile)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^BINARY[ \t]*=[ \t]*(\S+)$`).FindSubmatch(mk)
	if m == nil || string(m[1]) != UUID {
		t.Errorf("%s: BINARY is not the TA's UUID %s", makefile, UUID)
	}
}

// The device key, once made, stays: the TA's DELETE refuses it before it
// opens or deletes anything, no other code of the TA deletes an object, and
// GENERATE never overwrites one.
func TestDeleteKeepsTheDeviceKey(t *testing.T) {
	b, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	m := regexp.MustCompile(`(?ms)^static TEE_Result delete_key\([^)]*uint32_t key\)\n\{\n(.*?)^\}`).FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("%s: no delete_key(..., uint32_t key)", source)
	}
	body := m[1]
	refused := regexp.MustCompile(`\bif \(key == KARIO_TA_KEY_DEVICE\)\s+return TEE_ERROR_ACCESS_DENIED;`).FindStringIndex(body)
	if refused == nil {
		t.Fatalf("%s: delete_key does not refuse KARIO_TA_KEY_DEVICE with TEE_ERROR_ACCESS_DENIED:\n%s", source, body)
	}
	const del = "TEE_CloseAndDeletePersistentObject"
	for _, call := range []string{"open_key(", del} {
		if i := strings.Index(body, call); i >= 0 && i < refused[0] {
			t.Errorf("%s: delete_key calls %s before it refuses the device key", source, call)
		}
	}
	if n, in := strings.Count(src, del), strings.Count(body, del); n != in {
		t.Errorf("%s: %d calls of %s outside delete_key", source, n-in, del)
	}
	if strings.Contains(src, "TEE_DATA_FLAG_OVERWRITE") {
		t.Errorf("%s: an object created with TEE_DATA_FLAG_OVERWRITE replaces the key it names", source)
	}
}

func TestAlgNames(t *testing.T) {
	for _, a := range []Alg{P256, Ed25519} {
		if got, err := ParseAlg(a.String()); err != nil || got != a {
			t.Errorf("ParseAlg(%q) = %v, %v", a.String(), got, err)
		}
	}
	if _, err := ParseAlg("rsa"); err == nil {
		t.Error("ParseAlg took rsa")
	}
	if !Offers(1<<P256|1<<Ed25519, Ed25519) || Offers(1<<P256, Ed25519) || Offers(^uint32(0), 40) {
		t.Error("Offers reads the wrong bits")
	}
}

// p256Sig is a signature as the TA returns it: r and s of 32 bytes each.
func p256Sig(t *testing.T, k *ecdsa.PrivateKey, msg []byte) []byte {
	t.Helper()
	h := sha256.Sum256(msg)
	r, s, err := ecdsa.Sign(rand.Reader, k, h[:])
	if err != nil {
		t.Fatal(err)
	}
	sig := make([]byte, SigLen)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return sig
}

func TestVerifyP256(t *testing.T) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := k.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("kario-tee-selftest|p256")
	sig := p256Sig(t, k, msg)
	if err := Verify(P256, pub, msg, sig); err != nil {
		t.Fatalf("a good signature: %v", err)
	}
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	otherPub, _ := other.PublicKey.Bytes()
	bad := append([]byte(nil), sig...)
	bad[10] ^= 1
	offCurve := append([]byte(nil), pub...)
	offCurve[64] ^= 1
	for _, c := range []struct {
		name          string
		pub, msg, sig []byte
		want          string
	}{
		{"another message", pub, []byte("kario-tee-selftest|p257"), sig, "does not verify"},
		{"another key", otherPub, msg, sig, "does not verify"},
		{"a changed signature", pub, msg, bad, "does not verify"},
		{"a point off the curve", offCurve, msg, sig, "p256: "},
		{"a compressed key", pub[:33], msg, sig, "a 33-byte public key, want 65"},
		{"an ASN.1 signature", pub, msg, append(sig, 0), "a 65-byte signature, want 64"},
	} {
		if err := Verify(P256, c.pub, c.msg, c.sig); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestVerifyEd25519(t *testing.T) {
	pub, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	msg := make([]byte, MsgMax)
	sig := ed25519.Sign(k, msg)
	if err := Verify(Ed25519, pub, msg, sig); err != nil {
		t.Fatalf("a good signature: %v", err)
	}
	if err := Verify(Ed25519, pub, msg[1:], sig); err == nil || !strings.Contains(err.Error(), "does not verify") {
		t.Errorf("another message: %v", err)
	}
	if err := Verify(P256, pub, msg, sig); err == nil || !strings.Contains(err.Error(), "a 32-byte public key, want 65") {
		t.Errorf("an Ed25519 key as P-256: %v", err)
	}
	if err := Verify(Alg(3), pub, msg, sig); err == nil || !strings.Contains(err.Error(), "no algorithm 3") {
		t.Errorf("no such algorithm: %v", err)
	}
}
