package datacrypt

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/json"
	"testing"
)

// The kernel's derivation spelled out: HKDF-Extract with a salt of 64 zero
// bytes, then one block of HKDF-Expand over "fscrypt\0" and the context of
// key identifiers (fs/crypto/hkdf.c, HKDF_CONTEXT_KEY_IDENTIFIER).
func TestKeyIdentifierIsTheKernels(t *testing.T) {
	raw := bytes.Repeat([]byte{0x5a, 0x17}, 32)
	extract := hmac.New(sha512.New, make([]byte, 64))
	extract.Write(raw)
	expand := hmac.New(sha512.New, extract.Sum(nil))
	expand.Write([]byte("fscrypt\x00\x01\x01"))
	var want Identifier
	copy(want[:], expand.Sum(nil))
	if got := KeyIdentifier(raw); got != want {
		t.Fatalf("KeyIdentifier = %s, want %s", got, want)
	}
	if KeyIdentifier(raw[:32]) == want {
		t.Fatal("another key gave the same identifier")
	}
}

func TestIdentifierText(t *testing.T) {
	id := KeyIdentifier([]byte("k"))
	b, err := json.Marshal(map[string]Identifier{"id": id})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"id":"` + id.String() + `"}`; string(b) != want || len(id.String()) != 32 {
		t.Fatalf("%s, want %s", b, want)
	}
	var back map[string]Identifier
	if err := json.Unmarshal(b, &back); err != nil || back["id"] != id {
		t.Fatalf("read back %v, %v", back, err)
	}
	for _, bad := range []string{`"abc"`, `"` + id.String() + `00"`, `"zz` + id.String()[2:] + `"`} {
		var got Identifier
		if err := json.Unmarshal([]byte(bad), &got); err == nil {
			t.Errorf("%s read as %s", bad, got)
		}
	}
}

func TestPolicyFor(t *testing.T) {
	key := KeyIdentifier([]byte("de"))
	for crypt, flags := range map[string]uint8{"iv_ino_lblk_64": 0x0b, "iv_ino_lblk_32": 0x13} {
		p, err := PolicyFor(crypt, key)
		want := Policy{Version: 2, Contents: 1, Filenames: 4, Flags: flags, Key: key}
		if err != nil || p != want {
			t.Errorf("PolicyFor(%s) = %+v, %v; want %+v", crypt, p, err, want)
		}
	}
	for _, crypt := range []string{"", "IV_INO_LBLK_64", "direct_key"} {
		if p, err := PolicyFor(crypt, key); err == nil {
			t.Errorf("PolicyFor(%q) = %+v", crypt, p)
		}
	}
}

func TestPolicyBytes(t *testing.T) {
	p, _ := PolicyFor("iv_ino_lblk_64", KeyIdentifier([]byte("ce")))
	b := p.bytes()
	if b[0] != 2 || b[1] != 1 || b[2] != 4 || b[3] != 0x0b || b[4] != 0 || !bytes.Equal(b[5:8], []byte{0, 0, 0}) || !bytes.Equal(b[8:], p.Key[:]) {
		t.Fatalf("bytes % x", b)
	}
	back, err := parsePolicy(b[:])
	if err != nil || back != p {
		t.Fatalf("parsed %+v, %v; want %+v", back, err, p)
	}
	if v1, err := parsePolicy([]byte{0, 1, 4, 0, 1, 2, 3, 4, 5, 6, 7, 8}); err != nil || v1 != (Policy{}) || v1.String() != "a v0 policy" {
		t.Errorf("a v1 policy read as %+v, %v", v1, err)
	}
	for _, short := range [][]byte{nil, b[:12]} {
		if got, err := parsePolicy(short); err == nil {
			t.Errorf("% x read as %+v", short, got)
		}
	}
}
