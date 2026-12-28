package factory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/ui"
)

// ErrRefused: the unit is not in factory mode (provisioned, or its
// keystore did not answer).
var ErrRefused = errors.New("factory mode is not available on the unit")

// Unit is a runner's client: the station's over the USB link
// ("10.71.0.1:7171"), the Shell's and root's tools' over the runner's
// socket ("unix:/run/phone/factory.sock").
type Unit struct {
	base string
	http *http.Client
}

// USBAddr is the unit's address on the USB link (docs/27-usb-typec.md
// §3.4), with the runner's port.
var USBAddr = fmt.Sprintf("10.71.0.1:%d", Port)

// Dial is a client of the runner at addr (nothing is reached until a call).
// It never goes through a proxy: the unit is on a link of its own.
func Dial(addr string) *Unit {
	if path, ok := strings.CutPrefix(addr, "unix:"); ok {
		tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		}}
		return &Unit{base: "http://factory", http: &http.Client{Transport: tr}}
	}
	if !strings.Contains(addr, "://") {
		addr = "http://" + addr
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	return &Unit{base: strings.TrimSuffix(addr, "/"), http: &http.Client{Transport: tr}}
}

// do sends a request and decodes the answer into out; a 403 is
// ErrRefused, another error status the runner's message.
func (u *Unit) do(ctx context.Context, method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.base+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := u.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return res.StatusCode, err
	}
	if res.StatusCode != http.StatusOK {
		var e apiError
		_ = json.Unmarshal(raw, &e)
		if res.StatusCode == http.StatusForbidden {
			if out != nil && json.Unmarshal(raw, out) == nil && e.Error == "" {
				return res.StatusCode, nil
			}
			return res.StatusCode, fmt.Errorf("%w: %s", ErrRefused, e.Error)
		}
		return res.StatusCode, fmt.Errorf("runner: %s %s: %d %s", method, path, res.StatusCode, e.Error)
	}
	if out != nil {
		return res.StatusCode, json.Unmarshal(raw, out)
	}
	return res.StatusCode, nil
}

func timeout(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}

// Info is which unit this is.
func (u *Unit) Info() (UnitInfo, error) {
	ctx, cancel := timeout(time.Minute)
	defer cancel()
	var info UnitInfo
	_, err := u.do(ctx, "GET", PathUnit, nil, &info)
	return info, err
}

// Test runs the test on the unit; a refused one comes back as a report
// with Refused set.
func (u *Unit) Test(mode string, wait time.Duration) (*Report, error) {
	ctx, cancel := timeout(wait + 5*time.Minute)
	defer cancel()
	var rep Report
	if _, err := u.do(ctx, "POST", PathTest, TestRequest{Mode: mode, WaitS: int(wait / time.Second)}, &rep); err != nil {
		return nil, err
	}
	if rep.Schema != Schema {
		return nil, fmt.Errorf("the unit answered a report of schema %q, not %q", rep.Schema, Schema)
	}
	return &rep, nil
}

// CSR is the unit's keystore's csr for the station, which is to certify
// it: asking for the P-256 key in the unit's TA where the unit's is in
// software (keystore.ReadStationCSR), which a runner older than that
// request does not pass on.
func (u *Unit) CSR() (keystore.CSR, error) {
	ctx, cancel := timeout(time.Minute)
	defer cancel()
	var csr keystore.CSR
	_, err := u.do(ctx, "GET", PathCSR+"?p256_tee=1", nil, &csr)
	return csr, err
}

// Attest has the unit attest nonce as keystore.ProvisionApp, on the
// Ed25519 chain: over keystore.ProvisionMsgV1, naming its P-256 key, from
// a unit with one.
func (u *Unit) Attest(nonce string) (*ui.Attestation, error) {
	return u.attest(map[string]string{"nonce": nonce})
}

// AttestSM2 is Attest on the SM2 chain.
func (u *Unit) AttestSM2(nonce string) (*ui.Attestation, error) {
	return u.attest(map[string]string{"nonce": nonce, "alg": keystore.AlgSM2})
}

// AttestP256 is Attest on the P-256 chain.
func (u *Unit) AttestP256(nonce string) (*ui.Attestation, error) {
	return u.attest(map[string]string{"nonce": nonce, "alg": keystore.AlgP256})
}

func (u *Unit) attest(req map[string]string) (*ui.Attestation, error) {
	ctx, cancel := timeout(time.Minute)
	defer cancel()
	var att ui.Attestation
	if _, err := u.do(ctx, "POST", PathAttest, req, &att); err != nil {
		return nil, err
	}
	return &att, nil
}

// TEEEvidence is the TA's statement of the unit's keys for nonce, nil
// from a unit whose device keys are in software.
func (u *Unit) TEEEvidence(nonce string) (*keystore.TEEEvidence, error) {
	ctx, cancel := timeout(time.Minute)
	defer cancel()
	var ev *keystore.TEEEvidence
	if _, err := u.do(ctx, "POST", PathTEE, map[string]string{"nonce": nonce}, &ev); err != nil {
		return nil, err
	}
	return ev, nil
}

// InstallCerts hands the unit's keystore its certificates.
func (u *Unit) InstallCerts(c keystore.DeviceCerts) error {
	ctx, cancel := timeout(time.Minute)
	defer cancel()
	_, err := u.do(ctx, "POST", PathInstall, c, nil)
	return err
}

// Keystore is a unit's keystore as the station provisions it
// (docs/22-developer-api.md §11): on the line through the unit's runner
// over USB (*Unit), on a developer's machine through the keystore's
// socket (KeystoreSock). It is all the station needs of a unit to
// provision it. CSR is the request the station certifies: on a TEE unit
// whose P-256 device key is in software (set up before the TA kept it),
// it names a P-256 key in the TA instead, which the certificates the
// station installs make the device key (keystore.Store.StationCSR;
// 31-lock-and-biometrics.md §12.7). TEEEvidence is the evidence a unit
// whose device key is in the TEE offers for the station's nonce
// (keystore.TEEStatement, or keystore.TEEStatementV1 where the TA keeps
// the P-256 key too, checked by keystore.VerifyTEEStatement); nil from a
// software unit. AttestP256 is asked of a unit whose CSR names a P-256
// key only.
type Keystore interface {
	CSR() (keystore.CSR, error)
	Attest(nonce string) (*ui.Attestation, error)
	AttestSM2(nonce string) (*ui.Attestation, error)
	AttestP256(nonce string) (*ui.Attestation, error)
	TEEEvidence(nonce string) (*keystore.TEEEvidence, error)
	InstallCerts(keystore.DeviceCerts) error
}

var (
	_ Keystore = (*Unit)(nil)
	_ Keystore = KeystoreSock("")
)

// KeystoreSock is a keystore reached through its socket.
type KeystoreSock string

func (k KeystoreSock) CSR() (keystore.CSR, error) { return keystore.ReadStationCSR(string(k)) }

func (k KeystoreSock) Attest(nonce string) (*ui.Attestation, error) {
	return keystore.AttestFor(string(k), nonce)
}

func (k KeystoreSock) AttestSM2(nonce string) (*ui.Attestation, error) {
	return keystore.AttestForSM2(string(k), nonce)
}

func (k KeystoreSock) AttestP256(nonce string) (*ui.Attestation, error) {
	return keystore.AttestForP256(string(k), nonce)
}

func (k KeystoreSock) TEEEvidence(nonce string) (*keystore.TEEEvidence, error) {
	return keystore.TEEEvidenceFor(string(k), nonce)
}

func (k KeystoreSock) InstallCerts(c keystore.DeviceCerts) error {
	return keystore.InstallCerts(string(k), c)
}

// Plan is what the factory screen runs.
func (u *Unit) Plan() (PlanInfo, error) {
	ctx, cancel := timeout(10 * time.Second)
	defer cancel()
	var p PlanInfo
	_, err := u.do(ctx, "GET", PathPlan, nil, &p)
	return p, err
}

// Record hands the runner an interactive check's result.
func (u *Unit) Record(r CheckResult) error {
	ctx, cancel := timeout(10 * time.Second)
	defer cancel()
	_, err := u.do(ctx, "POST", PathResult, r, nil)
	return err
}

// Microphone has the runner record and measure the microphone.
func (u *Unit) Microphone(loopback bool) (CheckResult, error) {
	ctx, cancel := timeout(30 * time.Second)
	defer cancel()
	var r CheckResult
	_, err := u.do(ctx, "POST", PathMicrophone, MicRequest{Loopback: loopback}, &r)
	return r, err
}

// Provision certifies a unit with a CA at hand, the way the station does
// it with the store's CA (docs/22-developer-api.md §11): csr, an
// attestation on each chain checked against it (the P-256 one where the
// CSR names a P-256 key), each over the provisioning message of the CSR's
// keys (keystore.ProvisionMsgFor: v1 where it names a P-256 key, which a
// unit with one always does, v0 from a unit older than it), the
// certificates installed, each stating software (ProvisionLevels without
// tee). A TEE unit whose P-256 device key is in software has its TA make
// one, which is certified in its place (Keystore.CSR).
func Provision(k Keystore, ca *keystore.CA, nonce string) (string, error) {
	id, _, err := ProvisionLevels(k, ca, nonce, false)
	return id, err
}

// ProvisionLevels is Provision, the certificates stating the levels
// UnitLevels chooses for the unit and nonce, which it returns.
func ProvisionLevels(k Keystore, ca *keystore.CA, nonce string, tee bool) (string, keystore.Levels, error) {
	var none keystore.Levels
	csr, err := k.CSR()
	if err != nil {
		return "", none, err
	}
	att, err := k.Attest(nonce)
	if err != nil {
		return "", none, err
	}
	if err := keystore.VerifyPossession(csr, att, nonce); err != nil {
		return "", none, err
	}
	attSM2, err := k.AttestSM2(nonce)
	if err != nil {
		return "", none, err
	}
	if err := keystore.VerifyPossessionSM2(csr, attSM2, nonce); err != nil {
		return "", none, err
	}
	if csr.DevicePubP256 != "" {
		attP256, err := k.AttestP256(nonce)
		if err != nil {
			return "", none, err
		}
		if err := keystore.VerifyPossessionP256(csr, attP256, nonce); err != nil {
			return "", none, err
		}
	}
	lv := UnitLevels(k, csr, nonce, tee)
	certs, err := ca.CertifyLevels(csr, lv)
	if err != nil {
		return "", none, err
	}
	return csr.DeviceID, lv, k.InstallCerts(certs)
}

// UnitLevels is where the station certifies the unit's device keys in
// csr for the request made over nonce (31-lock-and-biometrics.md §12.7):
// software on every chain, unless tee is set and the unit's TA states
// its keys for nonce (keystore.VerifyTEEStatement): then tee on the
// chains the statement covers, the Ed25519 one, and the P-256 one where
// it is v1 naming csr's P-256 key (Kario's TA of protocol 1.7 keeping
// that key, as it does on a unit set up since 2026-12-23 and on one set
// up before whose CSR names a key in the TA for it). A TA of 1.6,
// or a P-256 key in software, gives v0, which names no P-256 key: that
// chain stays software. No TA keeps the SM2 key, so that chain stays
// software. Without tee the unit is not asked for its statement, which a
// runner older than the statement answers with 404. No caller sets tee
// until the owner decides whether the Ed25519 chain alone may say tee
// (31 §12.7).
func UnitLevels(k Keystore, csr keystore.CSR, nonce string, tee bool) keystore.Levels {
	lv := keystore.Levels{Ed25519: ui.SecuritySoftware, SM2: ui.SecuritySoftware}
	if csr.DevicePubP256 != "" {
		lv.P256 = ui.SecuritySoftware
	}
	if !tee {
		return lv
	}
	ev, err := k.TEEEvidence(nonce)
	if err != nil {
		return lv
	}
	chains, err := keystore.VerifyTEEStatement(nonce, csr, ev)
	if err != nil {
		return lv
	}
	if chains.Ed25519 {
		lv.Ed25519 = ui.SecurityTEE
	}
	if chains.P256 {
		lv.P256 = ui.SecurityTEE
	}
	return lv
}
