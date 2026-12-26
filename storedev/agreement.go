package storedev

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kario-os/kario/pkg"
)

// Agreement is a store's developer agreement in force (GET /v1/agreement,
// 33-app-guidelines.md §4.4), which a developer accepts by signing its ID,
// version and the SHA-256 of its text (pkg.AgreementMsg): kario accept,
// or phone-pkg register -accept-agreement.
type Agreement struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	URL     string `json:"url"`
	// Due is from when the store requires it of developers who submit or
	// change products.
	Due string `json:"due"`
}

// Acceptance is a version a developer accepted, as the store keeps it: At
// is when they signed it.
type Acceptance struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	At      string `json:"at"`
}

// ErrNoAgreement is a store that asks for no developer agreement (an
// older one included).
var ErrNoAgreement = errors.New("the store asks for no developer agreement")

// Agreement is the store's developer agreement in force, or
// ErrNoAgreement.
func (c *Client) Agreement() (Agreement, error) {
	var a Agreement
	err := c.do("GET", "/v1/agreement", nil, 0, "", &a)
	switch {
	case errors.As(err, new(errMissing)):
		return Agreement{}, ErrNoAgreement
	case err == nil && (a.ID == "" || a.Version == "" || a.SHA256 == ""):
		return Agreement{}, errors.New("store: GET /v1/agreement: no id, version and sha256")
	}
	return a, err
}

// About is what a developer reads of a before accepting it.
func (a Agreement) About() string {
	return fmt.Sprintf("developer agreement %s version %s: %s\nthe SHA-256 of its text: %s\nrequired of developers who submit or change products from %s",
		a.ID, a.Version, a.URL, a.SHA256, a.Due)
}

// AcceptedAt is when list has a accepted, "" when it has not.
func (a Agreement) AcceptedAt(list []Acceptance) string {
	for _, x := range list {
		if x.ID == a.ID && x.Version == a.Version && x.SHA256 == a.SHA256 {
			return x.At
		}
	}
	return ""
}

// Accepted says that name accepted a at at.
func (a Agreement) Accepted(name, at string) string {
	return fmt.Sprintf("%s accepted the developer agreement %s version %s at %s", name, a.ID, a.Version, at)
}

func (a Agreement) ref() map[string]string {
	return map[string]string{"id": a.ID, "version": a.Version, "sha256": a.SHA256}
}

// Accept accepts a, the agreement in force as Agreement read it, as c.Dev
// (POST /v1/developer/agreement): when they signed the acceptance the
// store keeps.
func (c *Client) Accept(a Agreement) (string, error) {
	body, _ := json.Marshal(a.ref())
	var d struct {
		Agreements []Acceptance `json:"agreements"`
	}
	now := time.Now().Unix()
	if err := c.do("POST", "/v1/developer/agreement", body, now, pkg.AgreementMsg(c.Dev.Name, now, a.ID, a.Version, a.SHA256), &d); err != nil {
		return "", changed(err, a)
	}
	return kept(a, d.Agreements)
}

// Registration is the store's answer to a developer registering: their
// status (pending, verified, rejected) and why, their certificate once
// the staff verified them, and the versions of the agreement they
// accepted.
type Registration struct {
	Status     string       `json:"status"`
	Reason     string       `json:"reason"`
	Cert       *pkg.DevCert `json:"cert"`
	Agreements []Acceptance `json:"agreements"`
}

// Register registers c.Dev's name and key with kind ("company" or
// "person") and the identity number, or reads their status and
// certificate again (POST /v1/developers). With accept, the agreement in
// force as Agreement read it, they accept it in the same request, signed
// with the key they register.
func (c *Client) Register(kind, number string, accept *Agreement) (Registration, error) {
	req := map[string]any{"name": c.Dev.Name, "pub": b64.EncodeToString(c.Dev.Key.Public().(ed25519.PublicKey)), "kind": kind, "number": number}
	var now int64
	msg := ""
	if accept != nil {
		req["agreement"] = accept.ref()
		now = time.Now().Unix()
		msg = pkg.AgreementMsg(strings.TrimSpace(c.Dev.Name), now, accept.ID, accept.Version, accept.SHA256)
	}
	body, err := json.Marshal(req)
	if err != nil {
		return Registration{}, err
	}
	var r Registration
	if err := c.do("POST", "/v1/developers", body, now, msg, &r); err != nil {
		if accept != nil {
			err = changed(err, *accept)
		}
		return Registration{}, err
	}
	if accept != nil {
		if _, err := kept(*accept, r.Agreements); err != nil {
			return Registration{}, err
		}
	}
	return r, nil
}

// kept is when the store's answer has a accepted, an error when it kept no
// acceptance of it.
func kept(a Agreement, list []Acceptance) (string, error) {
	if at := a.AcceptedAt(list); at != "" {
		return at, nil
	}
	return "", fmt.Errorf("store: kept no acceptance of the developer agreement %s version %s", a.ID, a.Version)
}

// changed is err, the store refusing an acceptance of a: when another
// agreement is in force than a, read from it before, saying so.
func changed(err error, a Agreement) error {
	if errors.As(err, new(errSentAlready)) && strings.Contains(err.Error(), "the developer agreement in force is") {
		return fmt.Errorf("%w; not %s version %s with SHA-256 %s, which it gave before: the agreement changed since, the store took nothing: read the one in force, then accept it",
			err, a.ID, a.Version, a.SHA256)
	}
	return missing(err, ErrNoAgreement)
}
