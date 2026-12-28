package shell

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"testing"
)

// The emulator's access point shows a server certificate that names its
// issuer's key: iwd links the chain into a keyring the kernel restricts to
// keys signed by one already there, and Linux before 5.17 (the Android
// common kernel android12-5.10) finds the signer by the authority key ID
// alone, so without it the 802.1X case failed there with bad_certificate.
func TestTestCertsNameTheIssuersKey(t *testing.T) {
	const domain = "radius.kario.test"
	caPEM, certPEM, _, err := testCerts(domain)
	if err != nil {
		t.Fatal(err)
	}
	parse := func(b []byte) *x509.Certificate {
		blk, _ := pem.Decode(b)
		if blk == nil {
			t.Fatalf("no PEM block in %q", b)
		}
		c, err := x509.ParseCertificate(blk.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	ca, srv := parse(caPEM), parse(certPEM)
	if len(ca.SubjectKeyId) == 0 {
		t.Fatal("the CA has no subject key ID")
	}
	if !bytes.Equal(srv.AuthorityKeyId, ca.SubjectKeyId) {
		t.Errorf("the server's authority key ID is %x, want the CA's subject key ID %x", srv.AuthorityKeyId, ca.SubjectKeyId)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	if _, err := srv.Verify(x509.VerifyOptions{DNSName: domain, Roots: roots}); err != nil {
		t.Errorf("the server's certificate does not chain to the CA for %s: %v", domain, err)
	}
}
