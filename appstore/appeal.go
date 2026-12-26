package appstore

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/pkg"
)

// Appeals (33-app-guidelines.md §4.4): a developer asks the staff to look
// again at a refused submission, a takedown of their app or their account's
// suspension, in a request signed like a rollout; the staff answer each with
// a decision and a reason, audited. An upheld appeal is acted on with its
// own step, audited too: the scan's override, withdrawing the takedown,
// verifying the developer again. A refusal or a takedown is appealed only
// by its own developer, verified: the store keeps which packages it refused
// whose (the scan, the runtime review and the staff's review).

// What an appeal is about.
const (
	AppealRefusal    = "refusal"    // a refused submission, by its package's digest
	AppealTakedown   = "takedown"   // an app of theirs on the revocation list
	AppealSuspension = "suspension" // their verification rejected
)

// The staff's decisions.
const (
	AppealUpheld    = "upheld"
	AppealDismissed = "dismissed"
)

// An appeal's text and the staff's answer are minAppealText to
// maxAppealText characters; a developer has at most maxOpenAppeals open.
const (
	minAppealText  = 10
	maxAppealText  = 2000
	maxOpenAppeals = 10
)

// Appeal is a developer's appeal and, once given, the staff's answer.
type Appeal struct {
	ID        string `json:"id"`
	Developer string `json:"developer"`
	Kind      string `json:"kind"`
	App       string `json:"app,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Text      string `json:"text"`
	At        string `json:"at"`
	Decision  string `json:"decision,omitempty"`
	Answer    string `json:"answer,omitempty"`
	By        string `json:"by,omitempty"`
	Answered  string `json:"answered,omitempty"`
}

func (a Appeal) subject() string { return a.App + a.SHA256 }

// takenDown is an app on the revocation list and its catalogue entry when
// it was taken down, which withdrawing the takedown lists again (none for
// one from before they were kept).
type takenDown struct {
	pkg.Revoked
	Entry *Entry `json:"entry,omitempty"`
}

// refusal is a package of a developer's the store refused, which they may
// appeal by its digest.
type refusal struct {
	SHA256  string `json:"sha256"`
	App     string `json:"app"`
	Version string `json:"version"`
	At      string `json:"at"`
}

// maxRefusals is how many of a developer's latest refusals the store keeps.
const maxRefusals = 100

// keepRefusal keeps that the store refused developer's package with digest
// sum (app at version); s.mu held, the caller saves.
func (s *Server) keepRefusal(developer, sum, app, version string) {
	if s.refusals == nil {
		s.refusals = map[string][]refusal{}
	}
	rs := slices.DeleteFunc(s.refusals[developer], func(r refusal) bool { return r.SHA256 == sum })
	rs = append(rs, refusal{SHA256: sum, App: app, Version: version, At: time.Now().UTC().Format(time.RFC3339)})
	s.refusals[developer] = rs[max(0, len(rs)-maxRefusals):]
}

// refusedOf says whether the store refused developer's package with digest
// sum (lower-case hex).
func (s *Server) refusedOf(developer, sum string) bool {
	return slices.ContainsFunc(s.refusals[developer], func(r refusal) bool { return r.SHA256 == sum })
}

func textLen(s string) int { return utf8.RuneCountInString(s) }

// appeal is POST /v1/developer/appeals {"kind", "app" or "sha256", "text"},
// signed with pkg.AppealMsg.
func (s *Server) appeal(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind   string `json:"kind"`
		App    string `json:"app"`
		SHA256 string `json:"sha256"`
		Text   string `json:"text"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32768)).Decode(&req); err != nil {
		Fail(w, 400, err)
		return
	}
	a := Appeal{Kind: req.Kind, Text: strings.TrimSpace(req.Text)}
	switch req.Kind {
	case AppealRefusal:
		if sum, err := hex.DecodeString(req.SHA256); err != nil || len(sum) != sha256.Size || req.App != "" {
			Fail(w, 400, errors.New("sha256: the refused package's digest"))
			return
		}
		a.SHA256 = strings.ToLower(req.SHA256)
	case AppealTakedown:
		if req.App == "" || req.SHA256 != "" {
			Fail(w, 400, errors.New("app: the ID of the app taken down"))
			return
		}
		a.App = req.App
	case AppealSuspension:
		if req.App != "" || req.SHA256 != "" {
			Fail(w, 400, errors.New("an appeal of the suspension names no app or package"))
			return
		}
	default:
		Fail(w, 400, fmt.Errorf("kind %q: %s, %s or %s", req.Kind, AppealRefusal, AppealTakedown, AppealSuspension))
		return
	}
	if n := textLen(a.Text); n < minAppealText || n > maxAppealText {
		Fail(w, 400, fmt.Errorf("an appeal says why, in %d to %d characters", minAppealText, maxAppealText))
		return
	}
	subject := req.App + req.SHA256
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.devAuth(r, func(name string, t int64) string { return pkg.AppealMsg(name, t, req.Kind, subject, req.Text) })
	if err != nil {
		Fail(w, 403, err)
		return
	}
	a.Developer = d.Name
	if a.Kind != AppealSuspension && d.Status != "verified" {
		Fail(w, 403, errors.New("only a verified developer appeals a refusal or a takedown"))
		return
	}
	switch a.Kind {
	case AppealRefusal:
		if !s.refusedOf(d.Name, a.SHA256) {
			Fail(w, 404, errors.New("the store refused no package of yours with that digest"))
			return
		}
	case AppealTakedown:
		i := slices.IndexFunc(s.revoked, func(t takenDown) bool { return t.App == a.App })
		if i < 0 {
			Fail(w, 404, fmt.Errorf("%s is not taken down", a.App))
			return
		}
		switch e := s.revoked[i].Entry; {
		case e == nil:
			Fail(w, 403, fmt.Errorf("the store kept no record of whose app %s was", a.App))
			return
		case e.Developer != d.Name:
			Fail(w, 403, errors.New("not an app of yours"))
			return
		}
	case AppealSuspension:
		if d.Status != "rejected" {
			Fail(w, 409, errors.New("your account is not suspended"))
			return
		}
	}
	open := 0
	for _, o := range s.appeals {
		if o.Developer != d.Name || o.Decision != "" {
			continue
		}
		if o.Kind == a.Kind && o.subject() == a.subject() {
			Fail(w, 409, fmt.Errorf("appeal %s about this is open still", o.ID))
			return
		}
		open++
	}
	if open >= maxOpenAppeals {
		Fail(w, 429, fmt.Errorf("you have %d appeals open; wait for the staff's answers", open))
		return
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	a.ID, a.At = hex.EncodeToString(b), time.Now().UTC().Format(time.RFC3339)
	s.appeals = append(s.appeals, a)
	s.save()
	log.Printf("appeal %s by %s: %s %s", a.ID, a.Developer, a.Kind, a.subject())
	WriteJSON(w, 200, a)
}

// answerAppeal is the staff's POST /v1/admin/appeals/{id}
// {"decision": "upheld" or "dismissed", "reason"}.
func (s *Server) answerAppeal(w http.ResponseWriter, r *http.Request) {
	if !s.staff(w, r) {
		return
	}
	var req struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32768)).Decode(&req); err != nil {
		Fail(w, 400, err)
		return
	}
	reason := strings.TrimSpace(req.Reason)
	switch {
	case req.Decision != AppealUpheld && req.Decision != AppealDismissed:
		Fail(w, 400, fmt.Errorf("decision: %s or %s", AppealUpheld, AppealDismissed))
		return
	case textLen(reason) < minAppealText || textLen(reason) > maxAppealText:
		Fail(w, 400, fmt.Errorf("an answer gives the developer the reason, in %d to %d characters", minAppealText, maxAppealText))
		return
	}
	by := s.Who(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.appeals, func(a Appeal) bool { return a.ID == r.PathValue("id") })
	if i < 0 {
		Fail(w, 404, errors.New("no such appeal"))
		return
	}
	a := &s.appeals[i]
	if a.Decision != "" {
		Fail(w, 409, fmt.Errorf("appeal %s was answered already: %s", a.ID, a.Decision))
		return
	}
	a.Decision, a.Answer, a.By, a.Answered = req.Decision, reason, by, time.Now().UTC().Format(time.RFC3339)
	s.save()
	log.Printf("appeal %s (%s %s) %s by %s: %s", a.ID, a.Kind, a.subject(), a.Decision, by, reason)
	s.audit(r, "appeal", fmt.Sprintf("%s %s %s of %s %s: %s", a.ID, a.Decision, a.Kind, a.Developer, a.subject(), reason))
	WriteJSON(w, 200, a)
}

// openAppeals are the appeals not answered yet, oldest first.
func (s *Server) openAppeals() []Appeal {
	out := []Appeal{}
	for _, a := range s.appeals {
		if a.Decision == "" {
			out = append(out, a)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}

// appealsOf are a developer's appeals, newest first, without who answered:
// a developer is not shown the staff's names.
func (s *Server) appealsOf(name string) []Appeal {
	out := []Appeal{}
	for _, a := range s.appeals {
		if a.Developer == name {
			a.By = ""
			out = append(out, a)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At > out[j].At })
	return out
}

// takenDownOf are a developer's apps on the revocation list.
func (s *Server) takenDownOf(name string) []pkg.Revoked {
	out := []pkg.Revoked{}
	for _, t := range s.revoked {
		if t.Entry != nil && t.Entry.Developer == name {
			out = append(out, t.Revoked)
		}
	}
	return out
}

// withdraw is the staff's POST /v1/admin/takedowns/{id}/withdraw
// {"reason"}: the app leaves the revocation list for its withdrawn
// takedowns, so installed copies start again, its entry from before the
// takedown goes back into the catalogue, and the ID may be submitted again.
func (s *Server) withdraw(w http.ResponseWriter, r *http.Request) {
	if !s.staff(w, r) {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	reason := strings.TrimSpace(req.Reason)
	if err != nil || reason == "" || textLen(reason) > 500 {
		Fail(w, 400, errors.New("withdrawing a takedown needs a reason, at most 500 characters"))
		return
	}
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.revoked, func(t takenDown) bool { return t.App == id })
	if i < 0 {
		Fail(w, 404, errors.New("not taken down"))
		return
	}
	t, at := s.revoked[i], s.nextAt()
	s.revoked = slices.Delete(s.revoked, i, i+1)
	s.restored = append(s.restored, pkg.Restored{App: id, Reason: reason, At: at, Revoked: t.At})
	relisted := false
	if _, listed := s.catalog[id]; t.Entry != nil && !listed {
		s.catalog[id], relisted = *t.Entry, true
	}
	s.save()
	log.Printf("takedown of %s withdrawn (relisted %v): %s", id, relisted, reason)
	s.audit(r, "restore", id+": "+reason)
	WriteJSON(w, 200, map[string]any{"status": "restored", "relisted": relisted})
}

// issued is the time of the latest takedown, withdrawal or retired key.
func (s *Server) issued() int64 {
	var at int64
	for _, t := range s.revoked {
		at = max(at, t.At)
	}
	for _, r := range s.restored {
		at = max(at, r.At)
	}
	for _, k := range s.buy.Retired {
		at = max(at, k.Listed)
	}
	return at
}

// nextAt is the time of a new takedown or withdrawal: now, but after all
// before it, so that the list's issue time grows with each even when the
// clock went back (a device takes a list issued no earlier than its own).
func (s *Server) nextAt() int64 { return max(time.Now().UnixMilli(), s.issued()+1) }

// revocationList is the list GET /v1/revocations signs.
func (s *Server) revocationList() pkg.Revocations {
	l := pkg.Revocations{Issued: s.issued(), Revoked: []pkg.Revoked{}, Restored: slices.Clone(s.restored)}
	for _, t := range s.revoked {
		l.Revoked = append(l.Revoked, t.Revoked)
	}
	for _, k := range s.buy.Retired {
		l.Keys = append(l.Keys, k.RetiredKey)
	}
	return l
}
