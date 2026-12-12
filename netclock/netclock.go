// Package netclock tells a request that failed because the phone's clock
// is behind from one that failed for the network, and says so. Certificates
// are issued with the time they start, so TLS refusing one as not valid yet
// means the clock stands before the moment it was issued (a phone that has
// had no network time since a fresh flash, an RTC that started over), not
// the network down or the server away. The Shell, the services it runs
// (network location, the receiver's assistance data) and the apps that make
// their own requests (the store) say it alike; it is a package of its own,
// not part of sdk, so that crypto/x509 is linked only into what makes
// requests.
package netclock

import (
	"crypto/x509"
	"errors"
	"time"
)

// Behind: err is TLS refusing a certificate that is not valid yet by the
// phone's clock, however it is wrapped. An expired certificate, one no
// authority signed, a server away are not the clock's.
func Behind(err error) bool {
	var ce x509.CertificateInvalidError
	return errors.As(err, &ce) && ce.Reason == x509.Expired && ce.Cert != nil && time.Now().Before(ce.Cert.NotBefore)
}

// Text is what a person is told of a request that failed for Behind, in
// the process's language.
func Text() string {
	return tr.T("The phone's date is wrong, so the server's certificate is not valid yet: connect to the internet to set the time, or set it in Settings › Date and time")
}
