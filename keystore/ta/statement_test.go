package ta_test

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/keystore/ta"
)

var b64 = base64.StdEncoding.EncodeToString

const nonce = "9c1185a5c5e9fc54612808977ee8f548b2258d31"

// evidence is c's statement of csr's keys for nonce as the station gets
// it: v1's or v0's, the TA named as its statement does unless name says.
func evidence(t *testing.T, c *ta.Client, csr keystore.CSR, v1 bool, name string) *keystore.TEEEvidence {
	t.Helper()
	state, format := c.Statement, keystore.TEEFormat
	if v1 {
		state, format = c.StatementV1, keystore.TEEFormatV1
	}
	st, sig, err := state(nonce, csr.DeviceID, csr.DevicePubSM2)
	if err != nil {
		t.Fatal(err)
	}
	if name == "" {
		name = string(st[strings.LastIndex(string(st), "|")+1:])
	}
	return &keystore.TEEEvidence{Format: format, TA: name, Sig: b64(sig)}
}

// The station's verifier takes the TA's statement only as the TA makes
// it: with the device key the CSR names and Kario's TA's UUID in it. A TA
// that put in another key or another UUID is refused, whatever the
// evidence names.
func TestStatementVerifies(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	csr := keystore.CSR{DeviceID: keystore.DeviceIDFor(pub), DevicePub: b64(pub), DevicePubSM2: b64(append([]byte{4}, make([]byte, 64)...))}
	chains, err := keystore.VerifyTEEStatement(nonce, csr, evidence(t, ta.StandIn(key, nil, nil, ""), csr, false, ""))
	if err != nil || chains != (keystore.TEEChains{Ed25519: true}) {
		t.Fatalf("the TA's statement covers %+v: %v", chains, err)
	}
	for _, c := range []struct {
		name   string
		client *ta.Client
		ta     string
		want   string
	}{
		{"another key put in", ta.StandIn(key, other, nil, ""), "", "not signed by the device key"},
		{"another UUID put in", ta.StandIn(key, nil, nil, "00000000-0000-0000-0000-000000000000"), "", "not Kario's"},
		{"another UUID put in, Kario's named", ta.StandIn(key, nil, nil, "00000000-0000-0000-0000-000000000000"), ta.UUID, "not signed by the device key"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := keystore.VerifyTEEStatement(nonce, csr, evidence(t, c.client, csr, false, c.ta)); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%v, want %q", err, c.want)
			}
		})
	}
}

// v1 as the TA makes it, the P-256 device key put in by the TA, verifies
// for the CSR naming that key and covers the P-256 chain too; for a CSR
// naming another P-256 key or none it does not, nor where the TA put in
// another key, and v1 handed over as v0 or v0 as v1 does not either. From
// a TA keeping no P-256 key v1 names none: it verifies for a CSR naming
// none, covering the Ed25519 chain alone.
func TestStatementV1Verifies(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	p256 := func() []byte {
		k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		raw, _ := k.PublicKey.Bytes()
		return raw
	}
	mine, other := p256(), p256()
	csr := keystore.CSR{DeviceID: keystore.DeviceIDFor(pub), DevicePub: b64(pub), DevicePubSM2: b64(append([]byte{4}, make([]byte, 64)...)), DevicePubP256: b64(mine)}
	noP256, otherP256 := csr, csr
	noP256.DevicePubP256, otherP256.DevicePubP256 = "", b64(other)

	v1 := evidence(t, ta.StandIn(key, nil, mine, ""), csr, true, "")
	if chains, err := keystore.VerifyTEEStatement(nonce, csr, v1); err != nil || chains != (keystore.TEEChains{Ed25519: true, P256: true}) {
		t.Fatalf("the TA's statement v1 covers %+v: %v", chains, err)
	}
	none := evidence(t, ta.StandIn(key, nil, nil, ""), csr, true, "")
	if chains, err := keystore.VerifyTEEStatement(nonce, noP256, none); err != nil || chains != (keystore.TEEChains{Ed25519: true}) {
		t.Fatalf("the statement v1 of a TA keeping no P-256 key covers %+v: %v", chains, err)
	}
	asV0 := *v1
	asV0.Format = keystore.TEEFormat
	asV1 := *evidence(t, ta.StandIn(key, nil, mine, ""), csr, false, "")
	asV1.Format = keystore.TEEFormatV1
	for _, c := range []struct {
		name string
		csr  keystore.CSR
		ev   *keystore.TEEEvidence
	}{
		{"another P-256 key named", otherP256, v1},
		{"no P-256 key named", noP256, v1},
		{"another P-256 key put in", csr, evidence(t, ta.StandIn(key, nil, other, ""), csr, true, "")},
		{"no P-256 key put in", csr, none},
		{"another key put in", csr, evidence(t, ta.StandIn(key, otherPub, mine, ""), csr, true, "")},
		{"v1 as v0", csr, &asV0},
		{"v0 as v1", csr, &asV1},
	} {
		t.Run(c.name, func(t *testing.T) {
			if chains, err := keystore.VerifyTEEStatement(nonce, c.csr, c.ev); err == nil || !strings.Contains(err.Error(), "not signed by the device key") {
				t.Errorf("%+v %v", chains, err)
			}
		})
	}
}
