package appstore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/adscan"
	"github.com/kario-os/kario/pkg"
)

// No third-party advertising or tracking (33-app-guidelines.md §4): the
// review scans every submission (adscan) and refuses one it finds an
// advertising or tracking SDK or server in, with the evidence, which the
// store keeps for the staff's queue. The scan can be wrong (a content
// blocker names the servers it blocks): a staff member then lets that
// very package go to the human review with a written reason, kept in the
// state and the audit.

// AdOverride is a staff member's letting a refused package, by its
// digest, go to the human review.
type AdOverride struct {
	SHA256 string `json:"sha256"`
	Reason string `json:"reason"`
	By     string `json:"by"`
	At     string `json:"at"`
}

// AdsRefused is a submission the scan refused: what it found, the
// package's digest an override names, and whose package it is.
type AdsRefused struct {
	Findings                []adscan.Finding
	SHA256                  string
	App, Version, Developer string
}

func (e *AdsRefused) Error() string {
	return (&adscan.Error{Findings: e.Findings}).Error() + "; if the scan is wrong, the store's staff can send package " + e.SHA256 + " to review"
}

// AdRefusal is a refusal of the scan's as the store keeps it. The staff's
// queue lists it (GET /v1/admin/queue's adscan) until a staff member
// overrides the scan for the package, or its developer gets a version of
// the app in.
type AdRefusal struct {
	SHA256    string `json:"sha256"`
	App       string `json:"app"`
	Version   string `json:"version"`
	Developer string `json:"developer"`
	// Findings are the first keptFindings of the scan's; Total counts all.
	Findings []adscan.Finding `json:"findings"`
	Total    int              `json:"total"`
	At       string           `json:"at"`
	// Override is the staff member's who sent the package to review.
	Override *AdOverride `json:"override,omitempty"`
}

// The store keeps the newest maxAdRefusals refusals, each with its first
// keptFindings findings.
const (
	maxAdRefusals = 100
	keptFindings  = 20
)

// minOverrideReason is the shortest reason an override takes.
const minOverrideReason = 10

// adOverride is POST /v1/admin/adscan-overrides {"sha256", "reason"}.
func (s *Server) adOverride(w http.ResponseWriter, r *http.Request) {
	if !s.staff(w, r) {
		return
	}
	var req struct {
		SHA256 string `json:"sha256"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		Fail(w, 400, err)
		return
	}
	if sum, err := hex.DecodeString(req.SHA256); err != nil || len(sum) != sha256.Size {
		Fail(w, 400, errors.New("sha256: the refused package's digest, as the refusal names it"))
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if n := utf8.RuneCountInString(reason); n < minOverrideReason || n > 500 {
		Fail(w, 400, fmt.Errorf("an override needs a written reason, %d to 500 characters", minOverrideReason))
		return
	}
	o := AdOverride{SHA256: strings.ToLower(req.SHA256), Reason: reason, By: s.Who(r), At: time.Now().UTC().Format(time.RFC3339)}
	s.mu.Lock()
	if s.adOverrides == nil {
		s.adOverrides = map[string]AdOverride{}
	}
	s.adOverrides[o.SHA256] = o
	if i := slices.IndexFunc(s.adRefusals, func(a AdRefusal) bool { return a.SHA256 == o.SHA256 && a.Override == nil }); i >= 0 {
		s.adRefusals[i].Override = &o
	}
	s.save()
	s.mu.Unlock()
	log.Printf("advertising scan overridden for %s by %s: %s", o.SHA256, o.By, o.Reason)
	s.audit(r, "adscan-override", o.SHA256+": "+o.Reason)
	WriteJSON(w, 200, o)
}

// overriddenBy begins why a package waits for the human review when who
// overrode the scan for it.
func overriddenBy(who string) string { return "advertising scan overridden by " + who + " (" }

// scanAds is the review's scan of a package: a refusal, or, when the
// staff let it through, why the human review has to look at it.
func (s *Server) scanAds(p *pkg.Package, digest string) (string, error) {
	found := adscan.Default().Files(p.Data)
	if len(found) == 0 {
		return "", nil
	}
	o, ok := s.adOverrides[digest]
	if !ok {
		return "", &AdsRefused{Findings: found, SHA256: digest, App: p.ID, Version: p.Version, Developer: p.Developer.Name}
	}
	return overriddenBy(o.By) + o.Reason + "): " + adscan.Summary(found, 3), nil
}

// developerWhy is why, the reason the package of digest waits for the
// human review, as its developer reads it when that differs: the scan
// overridden by the store's staff, not by name, which is in the audit log
// and on the staff's side only.
func (s *Server) developerWhy(digest, why string) string {
	o, ok := s.adOverrides[digest]
	if !ok {
		return ""
	}
	if rest, ok := strings.CutPrefix(why, overriddenBy(o.By)); ok {
		return overriddenBy("the store's staff") + rest
	}
	return ""
}

// forDeveloper is a submission waiting for the review as its developer
// reads it.
func (p Pending) forDeveloper() Pending {
	if p.DeveloperWhy != "" {
		p.Why, p.DeveloperWhy = p.DeveloperWhy, ""
	}
	return p
}

// keepAdRefusal keeps a refusal of the scan's, in place of an open one of
// the same package; s.mu held.
func (s *Server) keepAdRefusal(e *AdsRefused) {
	a := AdRefusal{SHA256: e.SHA256, App: e.App, Version: e.Version, Developer: e.Developer,
		Findings: slices.Clone(e.Findings[:min(len(e.Findings), keptFindings)]), Total: len(e.Findings), At: time.Now().UTC().Format(time.RFC3339)}
	s.adRefusals = slices.DeleteFunc(s.adRefusals, func(x AdRefusal) bool { return x.SHA256 == a.SHA256 && x.Override == nil })
	s.adRefusals = append(s.adRefusals, a)
	if n := len(s.adRefusals) - maxAdRefusals; n > 0 {
		s.adRefusals = slices.Delete(s.adRefusals, 0, n)
	}
	s.save()
}

// adsAccepted takes the open refusals of the app's by the same developer
// off the staff's queue, a version of it having gone in; s.mu held, the
// caller saves.
func (s *Server) adsAccepted(e Entry) {
	s.adRefusals = slices.DeleteFunc(s.adRefusals, func(a AdRefusal) bool {
		return a.Override == nil && a.App == e.ID && a.Developer == e.Developer
	})
}

// openAdRefusals are the refusals no one has overridden, newest first.
func (s *Server) openAdRefusals() []AdRefusal {
	out := []AdRefusal{}
	for _, a := range slices.Backward(s.adRefusals) {
		if a.Override == nil {
			out = append(out, a)
		}
	}
	return out
}
