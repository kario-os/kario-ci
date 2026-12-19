package appstore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/pkg"
)

// The developer agreement (33-app-guidelines.md §4.4): whoever runs a
// store may put one in force (SetAgreement); a store without one asks for
// nothing. A developer accepts the version in force by signing its ID,
// version and the digest of its text with their key, when they register or
// later; the store keeps each acceptance with its signature, so that it can
// show who accepted which text and when. Once a version has been in force
// for the transition, the store takes no submission and no product change
// from a developer who has not accepted it.

// Agreement is a version of a store's developer agreement.
type Agreement struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	// SHA256 is its text's digest (hex), URL where developers read it.
	SHA256 string `json:"sha256"`
	URL    string `json:"url"`
	// Since is when it came into force at this store.
	Since string `json:"since,omitempty"`
}

// Acceptance is a developer's acceptance of a version of the agreement:
// At is when they signed it, which Signature (base64, over
// pkg.AgreementMsg) covers.
type Acceptance struct {
	ID        string `json:"id"`
	Version   string `json:"version"`
	SHA256    string `json:"sha256"`
	At        string `json:"at"`
	Signature string `json:"signature"`
}

// agreementName is an agreement's ID or version, which go into the message
// a developer signs between "|".
var agreementName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func (a Agreement) check() error {
	if !agreementName.MatchString(a.ID) || !agreementName.MatchString(a.Version) {
		return errors.New("developer agreement: an id and a version, each 1-64 letters, digits, dots, dashes or underscores")
	}
	if sum, err := hex.DecodeString(a.SHA256); err != nil || len(sum) != sha256.Size {
		return errors.New("developer agreement: sha256, the SHA-256 of its text in hex")
	}
	if u, err := url.Parse(a.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("developer agreement: url, where developers read it (http or https)")
	}
	return nil
}

// name is the version as a developer is told to read and accept it.
func (a Agreement) name() string {
	return fmt.Sprintf("%s version %s (%s, SHA-256 %s)", a.ID, a.Version, a.URL, a.SHA256)
}

// SetAgreement puts a version of the developer agreement in force (nil:
// none). Developers who have not accepted it may still submit and change
// products for transition after it first came into force at this store,
// which the store keeps. A version keeps its text: the same ID and version
// with another digest is refused.
func (s *Server) SetAgreement(a *Agreement, transition time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a == nil {
		s.agreement = nil
		return nil
	}
	c := *a
	c.SHA256 = strings.ToLower(c.SHA256)
	if err := c.check(); err != nil {
		return err
	}
	if transition < 0 {
		return errors.New("developer agreement: a negative transition")
	}
	i := slices.IndexFunc(s.agreements, func(x Agreement) bool { return x.ID == c.ID && x.Version == c.Version })
	switch {
	case i < 0:
		c.Since = s.now().UTC().Format(time.RFC3339)
		s.agreements = append(s.agreements, c)
		log.Printf("developer agreement %s in force", c.name())
	case s.agreements[i].SHA256 != c.SHA256:
		return fmt.Errorf("developer agreement %s version %s came into force with another text (SHA-256 %s): a changed text is a new version",
			c.ID, c.Version, s.agreements[i].SHA256)
	default:
		c.Since, s.agreements[i].URL = s.agreements[i].Since, c.URL
	}
	s.agreement, s.transition = &c, transition
	s.save()
	return nil
}

// due is when developers must have accepted the agreement in force; s.mu
// held, one in force.
func (s *Server) due() time.Time {
	since, _ := time.Parse(time.RFC3339, s.agreement.Since)
	return since.Add(s.transition)
}

// hasAccepted says whether d accepted the agreement in force, or there is
// none; s.mu held.
func (s *Server) hasAccepted(d *Developer) bool {
	a := s.agreement
	return a == nil || slices.ContainsFunc(d.Agreements, func(x Acceptance) bool {
		return x.ID == a.ID && x.Version == a.Version && x.SHA256 == a.SHA256
	})
}

// agreementRefusal is why the store takes no submission or product change
// from d: they have not accepted the agreement in force, whose transition
// is over; s.mu held.
func (s *Server) agreementRefusal(d *Developer) error {
	if s.hasAccepted(d) || s.now().Before(s.due()) {
		return nil
	}
	return fmt.Errorf("developer agreement: accept %s, which this store requires since %s of a developer who submits or changes products (POST /v1/developer/agreement, kario accept)",
		s.agreement.name(), s.due().UTC().Format(time.RFC3339))
}

// agreementWarning is what the store tells d during the transition when
// they have not accepted the agreement in force; s.mu held.
func (s *Server) agreementWarning(d *Developer) string {
	if d == nil || s.hasAccepted(d) {
		return ""
	}
	return fmt.Sprintf("developer agreement: from %s this store takes submissions and product changes only from developers who accepted %s (POST /v1/developer/agreement, kario accept)",
		s.due().UTC().Format(time.RFC3339), s.agreement.name())
}

// agreementRef is the version of the agreement a developer accepts, as
// they sign it.
type agreementRef struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

func (r agreementRef) msg(name string, t int64) string {
	return pkg.AgreementMsg(name, t, r.ID, r.Version, r.SHA256)
}

// inForce says whether ref names the agreement in force: if not, the
// status and the error for the developer; s.mu held.
func (s *Server) inForce(ref agreementRef) (int, error) {
	a := s.agreement
	switch {
	case a == nil:
		return 404, errors.New("this store asks for no developer agreement")
	case ref.ID != a.ID || ref.Version != a.Version || ref.SHA256 != a.SHA256:
		return 409, fmt.Errorf("the developer agreement in force is %s", a.name())
	}
	return 200, nil
}

// accept keeps d's acceptance of the agreement in force, which ref names,
// signed at t with sig, unless they accepted it before: whether it did;
// s.mu held, the caller saves.
func (s *Server) accept(d *Developer, ref agreementRef, t int64, sig string) bool {
	if s.hasAccepted(d) {
		return false
	}
	d.Agreements = append(d.Agreements, Acceptance{ID: ref.ID, Version: ref.Version, SHA256: ref.SHA256,
		At: time.Unix(t, 0).UTC().Format(time.RFC3339), Signature: sig})
	log.Printf("developer %s accepted the developer agreement %s version %s", d.Name, ref.ID, ref.Version)
	return true
}

// acceptAgreement is POST /v1/developer/agreement {"id", "version",
// "sha256"}, signed with pkg.AgreementMsg: the developer accepts the
// version in force.
func (s *Server) acceptAgreement(w http.ResponseWriter, r *http.Request) {
	var ref agreementRef
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&ref); err != nil {
		Fail(w, 400, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.devAuth(r, ref.msg)
	if err != nil {
		Fail(w, 403, err)
		return
	}
	if code, err := s.inForce(ref); err != nil {
		Fail(w, code, err)
		return
	}
	t, _ := strconv.ParseInt(r.Header.Get("X-Time"), 10, 64)
	if s.accept(d, ref, t, r.Header.Get("X-Signature")) {
		s.save()
	}
	WriteJSON(w, 200, d)
}

// agreementView is the agreement in force as developers read it: by when
// they must have accepted it and, for one developer, whether they have.
type agreementView struct {
	Agreement
	Due      string `json:"due"`
	Accepted *bool  `json:"accepted,omitempty"`
}

// agreementFor is the agreement in force as d reads it (nil: anyone), nil
// when there is none; s.mu held.
func (s *Server) agreementFor(d *Developer) *agreementView {
	if s.agreement == nil {
		return nil
	}
	v := &agreementView{Agreement: *s.agreement, Due: s.due().UTC().Format(time.RFC3339)}
	if d != nil {
		ok := s.hasAccepted(d)
		v.Accepted = &ok
	}
	return v
}

// agreementStatus is the staff's GET /v1/admin/agreement: the agreement in
// force, every version that was, oldest first, and what each developer
// accepted.
func (s *Server) agreementStatus(w http.ResponseWriter, r *http.Request) {
	if !s.staff(w, r) {
		return
	}
	type accepted struct {
		Name       string       `json:"name"`
		Status     string       `json:"status"`
		Accepted   *bool        `json:"accepted,omitempty"`
		Agreements []Acceptance `json:"agreements"`
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	devs := []accepted{}
	for _, name := range slices.Sorted(maps.Keys(s.developers)) {
		d := s.developers[name]
		a := accepted{Name: d.Name, Status: d.Status, Agreements: append([]Acceptance{}, d.Agreements...)}
		if v := s.agreementFor(d); v != nil {
			a.Accepted = v.Accepted
		}
		devs = append(devs, a)
	}
	WriteJSON(w, 200, map[string]any{"agreement": s.agreementFor(nil), "versions": append([]Agreement{}, s.agreements...), "developers": devs})
}

func (s *Server) agreementRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/agreement", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		v := s.agreementFor(nil)
		s.mu.Unlock()
		if v == nil {
			Fail(w, 404, errors.New("this store asks for no developer agreement"))
			return
		}
		WriteJSON(w, 200, v)
	})
	mux.HandleFunc("POST /v1/developer/agreement", s.acceptAgreement)
	mux.HandleFunc("GET /v1/admin/agreement", s.agreementStatus)
}
