// Package netclocktest serves HTTPS with a certificate valid when a test
// says: what every server looks like to a phone whose clock is wrong.
package netclocktest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Server is an HTTPS server for h whose certificate, for 127.0.0.1 and
// signed by itself, is valid from from to until; it closes with the test.
func Server(t testing.TB, h http.Handler, from, until time.Time) *httptest.Server {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "127.0.0.1"}, NotBefore: from, NotAfter: until,
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(h)
	s.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

// NotValidYet is a server whose certificate starts in two days, as every
// server's does to a phone whose clock stands months back. Go's TLS checks
// the dates before who signed it, so any client takes it for not valid yet.
func NotValidYet(t testing.TB, h http.Handler) *httptest.Server {
	return Server(t, h, time.Now().Add(48*time.Hour), time.Now().Add(90*24*time.Hour))
}
