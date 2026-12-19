package ta_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/keystore/ta"
)

// The station's verifier takes the TA's statement only as the TA makes
// it: with the device key the CSR names and Kario's TA's UUID in it. A TA
// that put in another key or another UUID is refused, whatever the
// evidence names.
func TestStatementVerifies(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	b64 := base64.StdEncoding.EncodeToString
	csr := keystore.CSR{DeviceID: keystore.DeviceIDFor(pub), DevicePub: b64(pub), DevicePubSM2: b64(append([]byte{4}, make([]byte, 64)...))}
	const nonce = "9c1185a5c5e9fc54612808977ee8f548b2258d31"
	evidence := func(t *testing.T, c *ta.Client, name string) *keystore.TEEEvidence {
		t.Helper()
		st, sig, err := c.Statement(nonce, csr.DeviceID, csr.DevicePubSM2)
		if err != nil {
			t.Fatal(err)
		}
		if name == "" {
			name = string(st[strings.LastIndex(string(st), "|")+1:])
		}
		return &keystore.TEEEvidence{Format: keystore.TEEFormat, TA: name, Sig: b64(sig)}
	}
	if err := keystore.VerifyTEEStatement(nonce, csr, evidence(t, ta.StandIn(key, nil, ""), "")); err != nil {
		t.Fatalf("the TA's statement: %v", err)
	}
	for _, c := range []struct {
		name   string
		client *ta.Client
		ta     string
		want   string
	}{
		{"another key put in", ta.StandIn(key, other, ""), "", "not signed by the device key"},
		{"another UUID put in", ta.StandIn(key, nil, "00000000-0000-0000-0000-000000000000"), "", "not Kario's"},
		{"another UUID put in, Kario's named", ta.StandIn(key, nil, "00000000-0000-0000-0000-000000000000"), ta.UUID, "not signed by the device key"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := keystore.VerifyTEEStatement(nonce, csr, evidence(t, c.client, c.ta)); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%v, want %q", err, c.want)
			}
		})
	}
}
