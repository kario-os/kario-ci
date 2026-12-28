package devctl

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// A computer's key reads as OpenSSH writes it, back as OpenSSH reads it,
// with the fingerprint ssh-keygen -l prints; anything that could put more
// than one key, or options, into authorized_keys is refused.
func TestParseKey(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))) + " carlos@laptop"
	k, err := ParseKey(line + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if k.Line() != line || k.Comment != "carlos@laptop" {
		t.Fatalf("read back as %q", k.Line())
	}
	if got, want := k.Fingerprint(), ssh.FingerprintSHA256(sp); got != want {
		t.Fatalf("fingerprint %s, ssh-keygen's %s", got, want)
	}
	if !k.Same(KeyOf(pub, "")) || k.Same(KeyOf(make(ed25519.PublicKey, ed25519.PublicKeySize), "")) {
		t.Fatal("Same")
	}
	if _, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(KeyOf(pub, "a computer").Line())); err != nil || comment != "a computer" {
		t.Fatalf("OpenSSH reads KeyOf's line: %v %q", err, comment)
	}

	b64 := base64.StdEncoding.EncodeToString(k.Blob)
	other := KeyOf(make(ed25519.PublicKey, ed25519.PublicKeySize), "").Line()
	wrongType := append([]byte(nil), k.Blob...)
	wrongType[14] = 'X'
	for _, bad := range []string{
		"",
		"ssh-rsa " + b64,
		"ecdsa-sha2-nistp256 " + b64,
		`command="sh" ` + line,
		`restrict ` + line,
		"ssh-ed25519\t" + b64,
		"ssh-ed25519 !!" + b64,
		"ssh-ed25519 " + base64.StdEncoding.EncodeToString(k.Blob[:len(k.Blob)-1]),
		"ssh-ed25519 " + base64.StdEncoding.EncodeToString(append(k.Blob, 0)),
		"ssh-ed25519 " + base64.StdEncoding.EncodeToString(wrongType),
		line + "\n" + other,
		line + "\r" + other,
		line + " \x1b[2J",
		line + strings.Repeat("x", MaxKeyComment),
		"ssh-ed25519 " + b64 + strings.Repeat(" ", MaxKeyLine) + "x",
	} {
		if _, err := ParseKey(bad); err == nil {
			t.Errorf("took %q", bad)
		}
	}
	if k, err := ParseKey("ssh-ed25519 " + b64); err != nil || k.Comment != "" || k.Line() != "ssh-ed25519 "+b64 {
		t.Fatalf("a key without a comment: %v %q", err, k.Line())
	}
}
