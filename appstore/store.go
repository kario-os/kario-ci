// Package appstore is the store backend's open core (07-ecosystem-and-store.md
// §4.1): what devices and developers talk to. Developers register with an
// identity number (checked here, then verified by the store staff before
// the store root certifies their key) and submit signed packages, which
// pass automatic checks and, for a new app or new permissions, a human
// review; published apps appear in the signed catalogue devices download
// from, updates as deltas. Staff take apps down: they leave the catalogue
// and go on a revocation list, signed by the store root, that devices
// enforce. Devices send crash reports, which only the app's developer reads
// back (signed requests), and anyone may report an app.
//
// cmd/phone-storesrv runs it as the simulated store devices are tested
// against. A store built on it (the official one) sets the hooks: who the
// staff are, the audit of what they do, extra rules for a submission, more
// in the staff's queue, and adds its own routes to Routes().
package appstore

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/appreview"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/jsrt"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

var b64 = base64.StdEncoding

// Entry is a published app in the catalogue.
type Entry struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Developer   string   `json:"developer"`
	Summary     string   `json:"summary,omitempty"`
	Permissions []string `json:"permissions,omitempty"`
	// Purposes: why it asks for each runtime permission (its manifest).
	Purposes map[string]string `json:"purposes,omitempty"`
	// Privacy is its manifest's privacy label; none: not provided.
	Privacy *ui.Privacy `json:"privacy,omitempty"`
	// Native: the app brings native code (its manifest's "native"),
	// reviewed as a native app's.
	Native bool `json:"native,omitempty"`
	// MinPlatform: the lowest platform level it runs on (its manifest's
	// min_platform); GET /v1/catalog?platform= leaves it out for lower.
	MinPlatform int    `json:"min_platform,omitempty"`
	Size        int    `json:"size"`
	SHA256      string `json:"sha256"`
	// Thinned: what a device of each architecture downloads instead
	// (GET /v1/packages/...?arch=), for a package with libraries of
	// several (pkg.Thin).
	Thinned   map[string]pkg.Thinned `json:"thinned,omitempty"`
	Published string                 `json:"published"`
	// DeveloperCredit is the developer's unified social credit code when it
	// is a company, shown with the app (compliance.go); Filing the app's
	// APP filing number from its manifest.
	DeveloperCredit string `json:"developer_credit,omitempty"`
	Filing          string `json:"filing,omitempty"`
	// A staged version goes to Rollout percent of devices, Previous to the
	// rest (pkg.OfferedApps); Halted says why the store stopped it.
	Rollout  int          `json:"rollout,omitempty"`
	Previous *pkg.Release `json:"previous,omitempty"`
	Halted   string       `json:"halted,omitempty"`
	// Paid: its manifest says it is sold; the catalogue gives it with its
	// Price in fen (purchase.go) once its developer set one.
	Paid  bool  `json:"paid,omitempty"`
	Price int64 `json:"price,omitempty"`
	// Lang is the language of Name, Summary and Purposes (the manifest's
	// "lang"); Locales the same in other languages (its "locales").
	Lang    string               `json:"lang,omitempty"`
	Locales map[string]EntryText `json:"locales,omitempty"`
}

// EntryText is an entry's text in one language.
type EntryText struct {
	Name     string            `json:"name,omitempty"`
	Summary  string            `json:"summary,omitempty"`
	Purposes map[string]string `json:"purposes,omitempty"`
}

// Text is the entry's name and summary in lang, by its fallback chain
// (i18n.PickText).
func (e Entry) Text(lang string) (name, summary string) {
	locales := map[string]i18n.AppText{}
	for l, t := range e.Locales {
		locales[l] = i18n.AppText{Name: t.Name, Description: t.Summary}
	}
	name = i18n.PickText(lang, e.Lang, locales, e.Name, func(t i18n.AppText) string { return t.Name })
	summary = i18n.PickText(lang, e.Lang, locales, e.Summary, func(t i18n.AppText) string { return t.Description })
	return name, summary
}

func (e Entry) release() pkg.Release {
	r := pkg.Release{Version: e.Version, Size: e.Size, SHA256: e.SHA256, Thinned: e.Thinned, Permissions: e.Permissions, Native: e.Native,
		MinPlatform: e.MinPlatform}
	if e.Privacy != nil {
		r.Privacy, _ = json.Marshal(e.Privacy)
	}
	return r
}

// A staged version that crashes on haltCrashShare of the devices that
// downloaded it (at least haltCrashMin reports) is halted: devices go back
// to being offered the previous release until the developer acts.
const (
	haltCrashMin   = 5
	haltCrashShare = 10 // percent
)

type Crash struct {
	App     string   `json:"app"`
	Version string   `json:"version"`
	Reason  string   `json:"reason"`
	Time    string   `json:"time"`
	Log     []string `json:"log,omitempty"`
	// Backtrace: the native frames of a crash in a TypeScript app's
	// module (jsrt.ParseBacktrace), which the developer maps to source
	// lines with kario symbolize.
	Backtrace []string `json:"backtrace,omitempty"`
}

// Developer is a registered developer: verified ones have a certificate.
type Developer struct {
	Name   string `json:"name"`
	Pub    string `json:"pub"`
	Kind   string `json:"kind"`   // company | person
	Number string `json:"number"` // the identity number, masked
	// Credit is a company's unified social credit code in full: public
	// record, shown with its apps. A person's ID number is kept masked only.
	Credit string       `json:"credit,omitempty"`
	Status string       `json:"status"` // pending | verified | rejected
	Reason string       `json:"reason,omitempty"`
	Cert   *pkg.DevCert `json:"cert,omitempty"`
	// Agreements are the versions of the store's developer agreement they
	// accepted, oldest first (agreement.go).
	Agreements []Acceptance `json:"agreements,omitempty"`
}

// Pending is a submission waiting for a human review, and the rollout its
// developer asked for (none: everyone).
type Pending struct {
	Entry
	Why string `json:"why"`
	// DeveloperWhy is Why as the developer reads it, when that differs
	// (ads.go: without who overrode the scan).
	DeveloperWhy string `json:"developer_why,omitempty"`
	Stages       *int   `json:"stages,omitempty"`
	// Runtime is the runtime review's verdict (runtime.go).
	Runtime *RuntimeResult `json:"runtime,omitempty"`
}

type Server struct {
	mu         sync.Mutex
	dir        string
	store      *pkg.Store
	admin      string
	catalog    map[string]Entry
	crashes    []Crash
	developers map[string]*Developer
	pending    map[string]Pending // id@version
	revoked    []takenDown
	// appeal.go: the takedowns withdrawn, the developers' appeals, and
	// the refused packages each developer may appeal, by name.
	restored []pkg.Restored
	appeals  []Appeal
	refusals map[string][]refusal
	// downloads of staged versions, id@version (the crash share's base).
	downloads map[string]int
	// reports.go: the reports on apps and their rate by address.
	reports     []Report
	reportTimes map[string][]time.Time
	// ads.go: the refused packages the staff sent to review, by digest,
	// and the scan's refusals, oldest first.
	adOverrides map[string]AdOverride
	adRefusals  []AdRefusal
	// agreement.go: the developer agreement in force (nil: none), how
	// long after it came into force developers may still not have
	// accepted it, and every version that was in force, oldest first.
	agreement  *Agreement
	transition time.Duration
	agreements []Agreement
	// runtime.go: the submissions waiting for the runtime review
	// (id@version), the latest it rejected, and the reviews' turns.
	reviewing    map[string]Pending
	rejected     []RuntimeRejection
	runtimeSlots chan struct{}

	// Runtime, when set, is the runtime review of a submission that
	// passed the checks, given the package's file (runtime.go);
	// RuntimeWorkers how many run at once (default 1).
	Runtime        func(path string) (*appreview.Report, error)
	RuntimeWorkers int

	// Staff names who a request comes from, "" for nobody (default: the
	// shared admin token, named "staff").
	Staff func(r *http.Request) string
	// Audit records what the staff did (default: nothing).
	Audit func(r *http.Request, action, detail string)
	// Accept is a store's own rule for a submission it would publish.
	Accept func(Manifest) error
	// Queue adds to what GET /v1/admin/queue lists.
	Queue func() map[string]any
	// RequirePrivacy refuses an app with network access that has no
	// privacy label (ui.NeedsPrivacy). Before PrivacyGrace an update of
	// an app published with network access and no label may still come
	// without one; the store's answer warns of the date.
	RequirePrivacy bool
	PrivacyGrace   time.Time

	// purchase.go: paid apps and in-app purchases. Payments takes the
	// money (nil: the store sells nothing); Accounts says the Kario
	// account a request comes from (nil: none); DeviceRoots, the
	// keystore's root, checks the phones' statements (nil: each by its
	// own device key, a simulated store's); Clock is the time (default
	// time.Now). Push sends data to a phone's push token through the push
	// gateway (nil: phones learn of a change at their next sync).
	// NoticeHTTP posts the notices to the developers' notice URLs
	// (notify.go; nil: NewNoticeClient(nil, false), to public addresses
	// only); one a store sets must follow no redirect.
	Payments    Payments
	Accounts    Accounts
	DeviceRoots *keystore.Roots
	Clock       func() time.Time
	Push        func(token, data string) error
	NoticeHTTP  *http.Client
	buy         buyState
	buyErr      error
	signer      *licence.Signer
	nonces      map[string]int64
	// inflight: the orders being opened and the transactions being
	// refunded with Payments now, closed when it has answered; ordering:
	// the account's apps and products kept an order is being made of.
	inflight map[string]chan struct{}
	ordering map[string]bool
	// noticeWake wakes StartNotices' goroutine when a notice is queued.
	noticeWake chan struct{}
}

// Manifest is what a submission's manifest says that the review looks at.
type Manifest struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Permissions []string          `json:"permissions"`
	Purposes    map[string]string `json:"purposes"`
	Granted     []string          `json:"granted"`
	Filing      string            `json:"filing"`
	// A TypeScript app's runtime, module and native modules
	// (jsrt.Check), and exec.
	Runtime string   `json:"runtime"`
	Main    string   `json:"main"`
	Exec    string   `json:"exec"`
	Native  []string `json:"native"`
	// MinPlatform is the lowest platform level the app runs on;
	// Capabilities the capability versions it cannot work without.
	MinPlatform  int      `json:"min_platform"`
	Capabilities []string `json:"capabilities"`
	// The manifest's text in other languages (i18n.AppText), and what it
	// may refer to.
	Lang     string                  `json:"lang"`
	Locales  map[string]i18n.AppText `json:"locales"`
	Settings []struct {
		Key     string   `json:"key"`
		Choices []string `json:"choices"`
	} `json:"settings"`
	Commands      []ui.AppCommand `json:"commands"`
	Intents       []ui.IntentDecl `json:"intents"`
	Links         []string        `json:"links"`
	NotifyActions []struct {
		ID string `json:"id"`
	} `json:"notify_actions"`
	NFC     []ui.NFCCard `json:"nfc"`
	SEAIDs  []string     `json:"se_aids"`
	Privacy *ui.Privacy  `json:"privacy"`
	Paid    bool         `json:"paid"`
}

// textRules are what the installer checks a manifest's locales against.
func (m Manifest) textRules() i18n.AppTextRules {
	r := i18n.DefaultAppTextRules()
	r.MaxPurpose = ui.MaxPurpose
	r.Settings = map[string]int{}
	for _, st := range m.Settings {
		r.Settings[st.Key] = len(st.Choices)
	}
	r.Permissions = m.Permissions
	for _, c := range m.Commands {
		r.Commands = append(r.Commands, c.ID)
	}
	for _, d := range m.Intents {
		r.Intents = append(r.Intents, d.Action)
	}
	for _, a := range m.NotifyActions {
		r.NotifyActions = append(r.NotifyActions, a.ID)
	}
	return r
}

// New opens a store backend over dir with its root key; admin is the
// shared staff token ("" for none).
func New(dir string, store *pkg.Store, admin string) *Server {
	s := &Server{dir: dir, store: store, admin: admin, catalog: map[string]Entry{}, developers: map[string]*Developer{},
		pending: map[string]Pending{}, downloads: map[string]int{}, reviewing: map[string]Pending{}}
	statefile.SweepOld(time.Now(), log.Printf, statefile.Old{Dir: dir, Name: ".state.json.*"}, statefile.Old{Dir: dir, Name: ".purchases.json.*"})
	s.load()
	s.loadPurchases()
	s.recertify()
	return s
}

// recertify gives each verified developer a certificate from the key that
// signs now, once the store root was rotated: registering again hands it
// out, and the developer's next package carries it, so that the replaced
// key can leave the devices' images once the packages under it are gone.
func (s *Server) recertify() {
	changed := false
	for _, name := range slices.Sorted(maps.Keys(s.developers)) {
		d := s.developers[name]
		if d.Status != "verified" || d.Cert == nil || s.store.Issued(*d.Cert) {
			continue
		}
		pub, _ := b64.DecodeString(d.Pub)
		cert, err := s.store.Certify(d.Name, pub)
		if err != nil {
			log.Printf("developer %s not certified again: %v", d.Name, err)
			continue
		}
		d.Cert, changed = &cert, true
		log.Printf("developer %s certified again with the store's key %s", d.Name, cert.Key)
	}
	if changed {
		s.save()
	}
}

var safeID = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)+$`)

// safeVersion is dotted numbers, as newer compares them.
var safeVersion = ui.StoreVersionPattern

// packagePath is where the store keeps a version of an app: the ID and the
// version name the file, so both must have their shapes to stay inside
// packages/.
func (s *Server) packagePath(id, version string) (string, error) {
	if !safeID.MatchString(id) || !safeVersion.MatchString(version) {
		return "", fmt.Errorf("no package %q version %q", id, version)
	}
	return filepath.Join(s.dir, "packages", id, version+".phoneapp"), nil
}

// reserved permissions belong to the system image; review refuses them.
var reserved = map[string]bool{"system": true, "install": true}

func (s *Server) save() {
	raw, _ := json.MarshalIndent(map[string]any{"catalog": s.catalog, "crashes": s.crashes, "developers": s.developers,
		"pending": s.pending, "revoked": s.revoked, "restored": s.restored, "appeals": s.appeals, "refusals": s.refusals, "reports": s.reports,
		"downloads": s.downloads, "ad_overrides": s.adOverrides, "ad_refusals": s.adRefusals, "reviewing": s.reviewing, "runtime_rejected": s.rejected,
		"agreements": s.agreements}, "", "  ")
	if err := WriteAtomic(filepath.Join(s.dir, "state.json"), raw); err != nil {
		log.Printf("state not saved: %v", err)
	}
}

// WriteAtomic replaces the file whole (statefile.Write, 0600); the store
// and push servers in kario-internal call it.
func WriteAtomic(path string, raw []byte) error { return statefile.Write(path, raw, 0o600) }

func (s *Server) load() {
	raw, err := os.ReadFile(filepath.Join(s.dir, "state.json"))
	if err != nil {
		return
	}
	var st struct {
		Catalog     map[string]Entry      `json:"catalog"`
		Crashes     []Crash               `json:"crashes"`
		Developers  map[string]*Developer `json:"developers"`
		Pending     map[string]Pending    `json:"pending"`
		Revoked     []takenDown           `json:"revoked"`
		Restored    []pkg.Restored        `json:"restored"`
		Appeals     []Appeal              `json:"appeals"`
		Refusals    map[string][]refusal  `json:"refusals"`
		Reports     []Report              `json:"reports"`
		Downloads   map[string]int        `json:"downloads"`
		AdOverrides map[string]AdOverride `json:"ad_overrides"`
		AdRefusals  []AdRefusal           `json:"ad_refusals"`
		Reviewing   map[string]Pending    `json:"reviewing"`
		Rejected    []RuntimeRejection    `json:"runtime_rejected"`
		Agreements  []Agreement           `json:"agreements"`
	}
	if json.Unmarshal(raw, &st) == nil {
		s.reports, s.adOverrides, s.adRefusals, s.rejected, s.agreements = st.Reports, st.AdOverrides, st.AdRefusals, st.Rejected, st.Agreements
		if st.Reviewing != nil {
			s.reviewing = st.Reviewing
		}
		if st.Downloads != nil {
			s.downloads = st.Downloads
		}
		if st.Catalog != nil {
			s.catalog = st.Catalog
		}
		if st.Developers != nil {
			s.developers = st.Developers
		}
		if st.Pending != nil {
			s.pending = st.Pending
		}
		s.crashes, s.revoked, s.restored, s.appeals, s.refusals = st.Crashes, st.Revoked, st.Restored, st.Appeals, st.Refusals
		if st.Refusals == nil {
			for _, r := range s.adRefusals {
				s.keepRefusal(r.Developer, r.SHA256, r.App, r.Version)
			}
			for _, r := range s.rejected {
				s.keepRefusal(r.Developer, r.SHA256, r.ID, r.Version)
			}
		}
		// A state from before developer_why has the overriding staff
		// member's name in why only.
		for _, m := range []map[string]Pending{s.pending, s.reviewing} {
			for key, p := range m {
				if p.DeveloperWhy == "" {
					p.DeveloperWhy = s.developerWhy(p.SHA256, p.Why)
					m[key] = p
				}
			}
		}
	}
}

func WriteJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func Fail(w http.ResponseWriter, code int, err error) {
	WriteJSON(w, code, map[string]string{"error": err.Error()})
}

// register records a developer: a name, a key and an identity number (a
// company's unified social credit code or a person's resident ID), whose
// check character must be right. The key is certified once the staff have
// verified the identity (in production against the business registry or
// the ID card service); asking again returns the status, and the
// certificate when there is one. With "agreement" they accept the version
// of the developer agreement in force (agreement.go), the request signed
// like a developer's others with the key they register.
func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name      string        `json:"name"`
		Pub       string        `json:"pub"`
		Kind      string        `json:"kind"`
		Number    string        `json:"number"`
		Agreement *agreementRef `json:"agreement"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		Fail(w, 400, err)
		return
	}
	name := strings.TrimSpace(req.Name)
	pub, err := b64.DecodeString(req.Pub)
	if err != nil || len(pub) != ed25519.PublicKeySize || name == "" || len(name) > 64 {
		Fail(w, 400, errors.New("need a name and an Ed25519 public key"))
		return
	}
	switch {
	case req.Kind == "company" && pkg.ValidCreditCode(req.Number):
	case req.Kind == "person" && pkg.ValidResidentID(req.Number):
	default:
		Fail(w, 400, errors.New("need kind company with a unified social credit code, or person with a resident ID number"))
		return
	}
	var signed int64
	if req.Agreement != nil {
		if signed, err = signedWith(r, req.Pub, func(t int64) string { return req.Agreement.msg(name, t) }); err != nil {
			Fail(w, 403, err)
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.Agreement != nil {
		if code, err := s.inForce(*req.Agreement); err != nil {
			Fail(w, code, err)
			return
		}
	}
	d := s.developers[name]
	changed := false
	switch {
	case d == nil:
		d = &Developer{Name: name, Pub: req.Pub, Kind: req.Kind, Number: mask(req.Number), Status: "pending"}
		if req.Kind == "company" {
			d.Credit = strings.ToUpper(req.Number)
		}
		s.developers[name], changed = d, true
		log.Printf("developer %s registered (%s %s), waiting for verification", name, d.Kind, d.Number)
	case d.Pub != req.Pub:
		Fail(w, 409, errors.New("this developer name is registered with another key"))
		return
	}
	if req.Agreement != nil && s.accept(d, *req.Agreement, signed, r.Header.Get("X-Signature")) {
		changed = true
	}
	if changed {
		s.save()
	}
	WriteJSON(w, 200, d)
}

func mask(n string) string { return strings.Repeat("*", max(0, len(n)-4)) + n[max(0, len(n)-4):] }

// staff checks the admin token.
func (s *Server) staff(w http.ResponseWriter, r *http.Request) bool {
	if s.Who(r) == "" {
		Fail(w, 401, errors.New("staff only"))
		return false
	}
	return true
}

// verifyDeveloper is the staff's decision on a developer's identity.
func (s *Server) verifyDeveloper(w http.ResponseWriter, r *http.Request) {
	if !s.staff(w, r) {
		return
	}
	var req struct {
		Reject string `json:"reject"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.developers[r.PathValue("name")]
	if d == nil {
		Fail(w, 404, errors.New("no such developer"))
		return
	}
	if req.Reject != "" {
		d.Status, d.Reason, d.Cert = "rejected", req.Reject, nil
	} else {
		pub, _ := b64.DecodeString(d.Pub)
		cert, err := s.store.Certify(d.Name, pub)
		if err != nil {
			Fail(w, 500, err)
			return
		}
		d.Status, d.Reason, d.Cert = "verified", "", &cert
	}
	s.save()
	log.Printf("developer %s %s", d.Name, d.Status)
	s.audit(r, "developer", d.Name+" "+d.Status+" "+d.Reason)
	WriteJSON(w, 200, d)
}

// review checks a submitted package: signed by a verified developer this
// store certified, a sane manifest, no reserved permissions, and an update
// keeps the developer and raises the version. A new app, an update asking
// for permissions the published version did not have, and every version
// with native code or its own connection in the background (keepalive)
// wait for a human review; other updates are published at once. With
// Runtime set, each waits for the runtime review first (runtime.go).
func (s *Server) review(raw []byte, stages int) (Entry, string, error) {
	e, why, err := s.check(raw)
	if ads := (*AdsRefused)(nil); errors.As(err, &ads) {
		s.keepRefusal(ads.Developer, ads.SHA256, ads.App, ads.Version)
		s.keepAdRefusal(ads)
	}
	if err != nil {
		return Entry{}, "", err
	}
	dst, err := s.packagePath(e.ID, e.Version)
	if err != nil {
		return Entry{}, "", err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return Entry{}, "", err
	}
	key := e.ID + "@" + e.Version
	if _, busy := s.reviewing[key]; busy {
		return Entry{}, "", fmt.Errorf("%s %s is under the runtime review already", e.ID, e.Version)
	}
	if err := WriteAtomic(dst, raw); err != nil {
		return Entry{}, "", err
	}
	s.adsAccepted(e)
	if why != "" || s.Runtime != nil {
		p := Pending{Entry: e, Why: why, DeveloperWhy: s.developerWhy(e.SHA256, why)}
		if stages < 100 {
			p.Stages = &stages
		}
		if s.Runtime != nil {
			s.reviewing[key] = p
			s.runtime(key, dst)
			s.save()
			return e, "runtime_review", nil
		}
		s.pending[key] = p
		s.save()
		return e, "pending_review", nil
	}
	if _, stale := s.pending[key]; stale {
		// The same version waited for the staff; its package is the one
		// this submission replaced.
		delete(s.pending, key)
		log.Printf("review: %s waits no more: sent again and published at once", key)
	}
	e = s.publish(e, stages)
	s.save()
	return e, "published", nil
}

// publish puts a version in the catalogue: to everyone, or staged to
// stages percent of devices with the last release everyone has kept for
// the others.
func (s *Server) publish(e Entry, stages int) Entry {
	if old, ok := s.catalog[e.ID]; ok && stages < 100 {
		prev := old.Previous
		if prev == nil {
			r := old.release()
			prev = &r
		}
		e.Previous, e.Rollout = prev, max(stages, 0)
	}
	s.catalog[e.ID] = e
	return e
}

func (s *Server) check(raw []byte) (Entry, string, error) {
	p, err := pkg.Open(raw, s.store.Roots())
	if err != nil {
		return Entry{}, "", err
	}
	d := s.developers[p.Developer.Name]
	if d == nil || d.Status != "verified" || d.Pub != p.Developer.Pub {
		return Entry{}, "", errors.New("the developer is not verified")
	}
	if err := s.agreementRefusal(d); err != nil {
		return Entry{}, "", err
	}
	var m Manifest
	if err := json.Unmarshal(p.Manifest, &m); err != nil {
		return Entry{}, "", fmt.Errorf("manifest: %w", err)
	}
	if err := ui.CheckAppID(m.ID); err != nil {
		return Entry{}, "", err
	}
	if err := ui.CheckStoreID(m.ID); err != nil {
		return Entry{}, "", err
	}
	if err := ui.CheckStoreVersion(p.Version); err != nil {
		return Entry{}, "", err
	}
	if err := ui.CheckFiling(m.Filing); err != nil {
		return Entry{}, "", err
	}
	switch {
	case strings.TrimSpace(m.Name) == "":
		return Entry{}, "", errors.New("the app needs a name")
	case !i18n.OneLine(m.Name):
		return Entry{}, "", errors.New("the app's name is one line of text")
	case len(m.Granted) > 0:
		return Entry{}, "", errors.New("store apps cannot pre-grant permissions")
	case m.MinPlatform < 0 || m.MinPlatform > ui.PlatformLevel:
		return Entry{}, "", fmt.Errorf("min_platform %d: a platform level up to %d, the newest this store knows", m.MinPlatform, ui.PlatformLevel)
	}
	if err := ui.CheckCapabilities(m.Capabilities, m.MinPlatform); err != nil {
		return Entry{}, "", err
	}
	if m.Runtime == jsrt.Runtime {
		if err := ui.CheckImports(ui.KarioImports(p.Data[jsrt.Main(m.Main)]), m.MinPlatform); err != nil {
			return Entry{}, "", err
		}
	}
	if s.Accept != nil {
		if err := s.Accept(m); err != nil {
			return Entry{}, "", err
		}
	}
	for _, perm := range m.Permissions {
		if reserved[perm] {
			return Entry{}, "", fmt.Errorf("permission %q is for the system image", perm)
		}
		_, runtime := ui.RuntimePerms[perm]
		if (runtime || perm == ui.PermKeepalive) && strings.TrimSpace(m.Purposes[perm]) == "" {
			return Entry{}, "", fmt.Errorf("permission %q needs a purpose: why the app asks for it", perm)
		}
	}
	if p, q := ui.MissingPerm(m.Permissions); p != "" {
		return Entry{}, "", fmt.Errorf("permission %q needs %q too", p, q)
	}
	for perm, why := range m.Purposes {
		if !slices.Contains(m.Permissions, perm) {
			return Entry{}, "", fmt.Errorf("a purpose for %q, which the app does not declare", perm)
		}
		if n := utf8.RuneCountInString(strings.TrimSpace(why)); n == 0 || n > ui.MaxPurpose {
			return Entry{}, "", fmt.Errorf("the purpose for %q is 1–%d characters", perm, ui.MaxPurpose)
		}
	}
	if err := ui.CheckCommands(m.Commands, ui.HasSystemWord); err != nil {
		return Entry{}, "", err
	}
	if err := ui.CheckIntents(m.Intents); err != nil {
		return Entry{}, "", err
	}
	if err := pkg.CheckLinks(m.Links); err != nil {
		return Entry{}, "", err
	}
	if err := i18n.CheckAppText(m.Lang, m.Locales, m.textRules()); err != nil {
		return Entry{}, "", err
	}
	if err := ui.CheckNFCCards(m.NFC, m.Permissions, offeredLang); err != nil {
		return Entry{}, "", err
	}
	if err := ui.CheckSE(m.SEAIDs, m.Permissions); err != nil {
		return Entry{}, "", err
	}
	if err := ui.CheckPrivacy(m.Privacy, m.Permissions); err != nil {
		return Entry{}, "", err
	}
	if err := s.privacyRequired(m); err != nil {
		return Entry{}, "", err
	}
	if err := jsrt.Check(jsrt.App{Runtime: m.Runtime, Main: m.Main, Exec: m.Exec, Native: m.Native}, p.Files, jsrt.FromData(p.Data), jsrt.DeviceArch); err != nil {
		return Entry{}, "", err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	adsWhy, err := s.scanAds(p, digest)
	if err != nil {
		return Entry{}, "", err
	}
	if rv, ok := s.revokedApp(m.ID); ok {
		return Entry{}, "", fmt.Errorf("%s was taken down: %s", m.ID, rv.Reason)
	}
	why := "a new app"
	if old, ok := s.catalog[m.ID]; ok {
		if old.Developer != p.Developer.Name {
			return Entry{}, "", fmt.Errorf("%s belongs to another developer", m.ID)
		}
		if !newer(p.Version, old.Version) {
			return Entry{}, "", fmt.Errorf("version %s is not newer than %s", p.Version, old.Version)
		}
		why = ""
		for _, perm := range m.Permissions {
			if !slices.Contains(old.Permissions, perm) {
				why = "asks for the new permission " + perm
			}
		}
		if m.Privacy != nil {
			for _, c := range m.Privacy.Collects {
				if why == "" && !old.Privacy.Sends(c.Data) {
					why = "collects new data: " + c.Data
				}
			}
		}
		// Machine code is reviewed as a native app's: every version.
		if why == "" && len(m.Native) > 0 {
			why = "native code: " + strings.Join(m.Native, ", ")
		}
		// An own connection costs standby: reviewed with every version.
		if why == "" && slices.Contains(m.Permissions, ui.PermKeepalive) {
			why = "its own connection in the background: " + m.Purposes[ui.PermKeepalive]
		}
	}
	if adsWhy != "" {
		why = strings.TrimSuffix(adsWhy+"; "+why, "; ")
	}
	thinned, err := pkg.ThinnedFor(raw)
	if err != nil {
		return Entry{}, "", err
	}
	e := Entry{ID: m.ID, Name: m.Name, Version: p.Version, Developer: p.Developer.Name, Summary: m.Description,
		Permissions: m.Permissions, Purposes: m.Purposes, Privacy: m.Privacy, Native: len(m.Native) > 0, MinPlatform: m.MinPlatform,
		Size: len(raw), SHA256: digest, Thinned: thinned,
		Published: time.Now().UTC().Format(time.RFC3339), DeveloperCredit: s.developers[p.Developer.Name].Credit, Filing: m.Filing, Lang: m.Lang,
		Paid: m.Paid}
	for l, t := range m.Locales {
		if e.Locales == nil {
			e.Locales = map[string]EntryText{}
		}
		e.Locales[l] = EntryText{Name: t.Name, Summary: t.Description, Purposes: t.Purposes}
	}
	return e, why, nil
}

// privacyRequired is the store's rule on privacy labels (RequirePrivacy):
// an app with network access has one, unless it is an update of an app
// published that way without one and the grace has not ended.
func (s *Server) privacyRequired(m Manifest) error {
	if !s.RequirePrivacy || m.Privacy != nil || !ui.NeedsPrivacy(m.Permissions) {
		return nil
	}
	msg := "privacy: no privacy label, which this store requires of an app with network access: " + ui.PrivacyHint(m.Permissions)
	old, ok := s.catalog[m.ID]
	switch {
	case !ok || old.Privacy != nil || !ui.NeedsPrivacy(old.Permissions):
		return errors.New(msg)
	case !time.Now().Before(s.PrivacyGrace):
		if !s.PrivacyGrace.IsZero() {
			msg += "; the grace for apps published without one ended on " + s.PrivacyGrace.UTC().Format(time.DateOnly)
		}
		return errors.New(msg)
	}
	return nil
}

// privacyWarning is what the store tells the developer of an update it
// took without a label in the grace: until when, and what to add.
func (s *Server) privacyWarning(e Entry) string {
	if !s.RequirePrivacy || e.Privacy != nil || !ui.NeedsPrivacy(e.Permissions) {
		return ""
	}
	return "no privacy label: from " + s.PrivacyGrace.UTC().Format(time.DateOnly) + " this store refuses updates without one; " +
		ui.PrivacyHint(e.Permissions)
}

// haltOnCrashes stops a staged version that crashes on too many of the
// devices that took it.
func (s *Server) haltOnCrashes(id string) {
	e, ok := s.catalog[id]
	if !ok || e.Previous == nil || e.Rollout == 0 {
		return
	}
	n := 0
	for _, c := range s.crashes {
		if c.App == id && c.Version == e.Version {
			n++
		}
	}
	got := s.downloads[id+"@"+e.Version]
	if n < haltCrashMin || n*100 < got*haltCrashShare {
		return
	}
	e.Rollout, e.Halted = 0, fmt.Sprintf("%d crash reports from %d downloads", n, got)
	s.catalog[id] = e
	log.Printf("rollout of %s %s halted: %s", id, e.Version, e.Halted)
}

// rollout is a developer moving their staged version: a new percentage, 0
// to hold it back, 100 to give it to everyone (it is staged no more).
func (s *Server) rollout(w http.ResponseWriter, r *http.Request) {
	var req struct {
		App     string `json:"app"`
		Version string `json:"version"`
		Percent int    `json:"percent"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || req.Percent < 0 || req.Percent > 100 {
		Fail(w, 400, errors.New("need app, version and a percentage"))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.devAuth(r, func(name string, t int64) string { return pkg.RolloutMsg(name, t, req.App, req.Version, req.Percent) })
	if err != nil {
		Fail(w, 403, err)
		return
	}
	e, ok := s.catalog[req.App]
	switch {
	case !ok || e.Developer != d.Name:
		Fail(w, 404, errors.New("not an app of yours"))
		return
	case e.Version != req.Version || e.Previous == nil:
		Fail(w, 409, fmt.Errorf("%s %s is not being rolled out", req.App, req.Version))
		return
	}
	e.Rollout, e.Halted = req.Percent, ""
	if req.Percent == 100 {
		e.Rollout, e.Previous = 0, nil
	}
	s.catalog[req.App] = e
	s.save()
	log.Printf("%s: rollout of %s %s at %d%%", d.Name, req.App, req.Version, req.Percent)
	WriteJSON(w, 200, e)
}

// decide is the staff's review of a pending submission.
func (s *Server) decide(w http.ResponseWriter, r *http.Request) {
	if !s.staff(w, r) {
		return
	}
	var req struct {
		Reject string `json:"reject"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	key := r.PathValue("id") + "@" + r.PathValue("version")
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pending[key]
	if !ok {
		Fail(w, 404, errors.New("no such submission"))
		return
	}
	delete(s.pending, key)
	if req.Reject != "" {
		if path, err := s.packagePath(p.ID, p.Version); err == nil && !s.offered(p.ID, p.Version) {
			_ = os.Remove(path)
		}
		s.keepRefusal(p.Developer, p.SHA256, p.ID, p.Version)
		s.save()
		log.Printf("review: %s rejected: %s", key, req.Reject)
		s.audit(r, "review", key+" rejected: "+req.Reject)
		WriteJSON(w, 200, map[string]string{"status": "rejected"})
		return
	}
	if rv, ok := s.revokedApp(p.ID); ok {
		s.refuseTakenDown(r, p, rv.Reason)
		s.save()
		Fail(w, 409, fmt.Errorf("%s is taken down (%s), so %s is refused: withdraw the takedown, then the developer submits it again", p.ID, rv.Reason, key))
		return
	}
	if old, ok := s.catalog[p.ID]; ok && !newer(p.Version, old.Version) {
		s.save()
		Fail(w, 409, fmt.Errorf("a newer version %s is out already", old.Version))
		return
	}
	p.Published = time.Now().UTC().Format(time.RFC3339)
	stages := 100
	if p.Stages != nil {
		stages = *p.Stages
	}
	s.publish(p.Entry, stages)
	s.save()
	log.Printf("review: published %s", key)
	s.audit(r, "review", key+" published")
	WriteJSON(w, 200, map[string]string{"status": "published"})
}

// takedown removes an app from the catalogue and puts it on the signed
// revocation list devices fetch: installed copies stop starting. Its
// submissions waiting for the staff or the runtime review are refused. It
// keeps the entry, which withdrawing the takedown lists again (appeal.go).
func (s *Server) takedown(w http.ResponseWriter, r *http.Request) {
	if !s.staff(w, r) {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || strings.TrimSpace(req.Reason) == "" {
		Fail(w, 400, errors.New("a takedown needs a reason"))
		return
	}
	id, reason := r.PathValue("id"), strings.TrimSpace(req.Reason)
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.catalog[id]
	if !ok {
		Fail(w, 404, errors.New("not in the catalogue"))
		return
	}
	delete(s.catalog, id)
	s.restored = slices.DeleteFunc(s.restored, func(r pkg.Restored) bool { return r.App == id })
	s.revoked = append(s.revoked, takenDown{Revoked: pkg.Revoked{App: id, Reason: reason, At: s.nextAt()}, Entry: &e})
	log.Printf("took down %s: %s", id, reason)
	s.audit(r, "takedown", id+": "+reason)
	refused := []string{}
	for _, m := range []map[string]Pending{s.pending, s.reviewing} {
		for _, key := range slices.Sorted(maps.Keys(m)) {
			if p := m[key]; p.ID == id {
				delete(m, key)
				s.refuseTakenDown(r, p, reason)
				refused = append(refused, key)
			}
		}
	}
	s.save()
	WriteJSON(w, 200, map[string]any{"status": "revoked", "refused": refused})
}

// revokedApp is the app's takedown while it is on the revocation list.
func (s *Server) revokedApp(id string) (pkg.Revoked, bool) {
	i := slices.IndexFunc(s.revoked, func(t takenDown) bool { return t.App == id })
	if i < 0 {
		return pkg.Revoked{}, false
	}
	return s.revoked[i].Revoked, true
}

// offered: the catalogue offers that version of the app (its release or the
// previous one of a staged rollout), or would once its takedown is
// withdrawn. An older store's state can have a version both published and
// waiting (review drops the waiting entry now).
func (s *Server) offered(id, version string) bool {
	var entries []*Entry
	if e, ok := s.catalog[id]; ok {
		entries = append(entries, &e)
	}
	if i := slices.IndexFunc(s.revoked, func(t takenDown) bool { return t.App == id }); i >= 0 && s.revoked[i].Entry != nil {
		entries = append(entries, s.revoked[i].Entry)
	}
	return slices.ContainsFunc(entries, func(e *Entry) bool {
		return e.Version == version || e.Previous != nil && e.Previous.Version == version
	})
}

// refuseTakenDown ends a submission its caller took out of the queue, of an
// app taken down for reason: the package goes, unless the version is
// offered still, and the audit says why, as with the staff's rejection.
func (s *Server) refuseTakenDown(r *http.Request, p Pending, reason string) {
	if path, err := s.packagePath(p.ID, p.Version); err == nil && !s.offered(p.ID, p.Version) {
		_ = os.Remove(path)
	}
	key := p.ID + "@" + p.Version
	log.Printf("review: %s rejected: taken down: %s", key, reason)
	s.audit(r, "review", key+" rejected: taken down: "+reason)
}

// crashAuth: only the app's developer reads its crash reports, signing
// "phone-crashes/1|<app>|<unix time>" with the key the store certified.
func (s *Server) crashAuth(r *http.Request, app string) error {
	d, err := s.devAuth(r, func(_ string, t int64) string { return CrashReadMsg(app, t) })
	if err != nil {
		return err
	}
	if e, ok := s.catalog[app]; !ok || d.Status != "verified" || e.Developer != d.Name {
		return errors.New("only the app's developer reads its crash reports")
	}
	return nil
}

// devAuth checks a request a developer signed (X-Developer, X-Time,
// X-Signature over msg(name, time)) with their registered key. The name may
// be percent-encoded: browsers send header values in Latin-1 only.
func (s *Server) devAuth(r *http.Request, msg func(string, int64) string) (*Developer, error) {
	name := r.Header.Get("X-Developer")
	if n, err := url.PathUnescape(name); err == nil {
		name = n
	}
	d := s.developers[name]
	if d == nil {
		return nil, errors.New("no such developer")
	}
	if _, err := signedWith(r, d.Pub, func(t int64) string { return msg(name, t) }); err != nil {
		return nil, err
	}
	return d, nil
}

// signedWith checks a request's X-Time, within five minutes of now, and its
// X-Signature over msg(time) with the key pub (base64): the time.
func signedWith(r *http.Request, pub string, msg func(int64) string) (int64, error) {
	t, err := strconv.ParseInt(r.Header.Get("X-Time"), 10, 64)
	if err != nil || time.Since(time.Unix(t, 0)).Abs() > 5*time.Minute {
		return 0, errors.New("sign the request with the current time")
	}
	key, _ := b64.DecodeString(pub)
	sig, err := b64.DecodeString(r.Header.Get("X-Signature"))
	if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, []byte(msg(t)), sig) {
		return 0, errors.New("bad signature")
	}
	return t, nil
}

// DevReadMsg is what a developer signs to read their own state.
func DevReadMsg(name string, t int64) string { return fmt.Sprintf("phone-dev/1|%s|%d", name, t) }

// CrashReadMsg is what a developer signs to read an app's crash reports.
func CrashReadMsg(app string, t int64) string { return fmt.Sprintf("phone-crashes/1|%s|%d", app, t) }

// newer compares dotted numeric versions.
func newer(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(pa), len(pb)); i++ {
		var x, y int
		if i < len(pa) {
			fmt.Sscan(pa[i], &x)
		}
		if i < len(pb) {
			fmt.Sscan(pb[i], &y)
		}
		if x != y {
			return x > y
		}
	}
	return false
}

// Routes is the store's API; a store built on it adds its own routes.
func (s *Server) Routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/developers", s.register)
	mux.HandleFunc("POST /v1/admin/developers/{name}", s.verifyDeveloper)
	mux.HandleFunc("POST /v1/admin/reviews/{id}/{version}", s.decide)
	mux.HandleFunc("GET /v1/admin/reviews/{id}/{version}/report", s.runtimeReport)
	mux.HandleFunc("POST /v1/admin/takedowns/{id}", s.takedown)
	mux.HandleFunc("POST /v1/admin/takedowns/{id}/withdraw", s.withdraw)
	mux.HandleFunc("POST /v1/admin/appeals/{id}", s.answerAppeal)
	mux.HandleFunc("POST /v1/admin/adscan-overrides", s.adOverride)
	mux.HandleFunc("POST /v1/reports", s.report)
	mux.HandleFunc("POST /v1/developer/rollout", s.rollout)
	mux.HandleFunc("POST /v1/developer/appeals", s.appeal)
	mux.HandleFunc("GET /v1/admin/queue", func(w http.ResponseWriter, r *http.Request) {
		if !s.staff(w, r) {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		var devs []*Developer
		for _, d := range s.developers {
			if d.Status == "pending" {
				devs = append(devs, d)
			}
		}
		out := map[string]any{"developers": devs, "reviews": s.pending, "reports": s.openReports(),
			"runtime_reviewing": s.reviewing, "runtime_rejected": s.rejected, "appeals": s.openAppeals(), "adscan": s.openAdRefusals()}
		if s.Queue != nil {
			for k, v := range s.Queue() {
				out[k] = v
			}
		}
		WriteJSON(w, 200, out)
	})
	mux.HandleFunc("GET /v1/revocations", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		list := s.revocationList()
		s.mu.Unlock()
		rv, err := s.store.SignRevocations(list)
		if err != nil {
			Fail(w, 500, err)
			return
		}
		WriteJSON(w, 200, rv)
	})
	mux.HandleFunc("POST /v1/submissions", func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(io.LimitReader(r.Body, pkg.MaxSize+1))
		if err != nil {
			Fail(w, 400, err)
			return
		}
		stages := 100
		if v := r.URL.Query().Get("rollout"); v != "" {
			if stages, err = strconv.Atoi(v); err != nil || stages < 0 || stages > 100 {
				Fail(w, 400, errors.New("rollout is a percentage, 0 to 100"))
				return
			}
		}
		s.mu.Lock()
		e, status, err := s.review(raw, stages)
		warn := ""
		if err == nil {
			warn = s.privacyWarning(e)
			if a := s.agreementWarning(s.developers[e.Developer]); a != "" {
				warn = strings.TrimPrefix(warn+"; "+a, "; ")
			}
		}
		s.mu.Unlock()
		if err != nil {
			log.Printf("submission refused: %v", err)
			if ads := (*AdsRefused)(nil); errors.As(err, &ads) {
				WriteJSON(w, 422, map[string]any{"error": err.Error(), "findings": ads.Findings, "sha256": ads.SHA256})
				return
			}
			Fail(w, 422, err)
			return
		}
		log.Printf("%s %s %s by %s", status, e.ID, e.Version, e.Developer)
		out := map[string]any{"status": status, "entry": e}
		if warn != "" {
			out["warning"] = warn
		}
		WriteJSON(w, 200, out)
	})
	// A device that says its platform level is not sent the apps it can
	// run no release of; which release of a staged one it gets, it decides
	// (pkg.OfferedApps).
	mux.HandleFunc("GET /v1/catalog", func(w http.ResponseWriter, r *http.Request) {
		level, err := strconv.Atoi(r.URL.Query().Get("platform"))
		if err != nil || level < 1 {
			level = math.MaxInt
		}
		s.mu.Lock()
		out := make([]Entry, 0, len(s.catalog))
		for _, e := range s.catalog {
			// A paid app is offered once it has its price.
			if e.Paid {
				if e.Price = s.appPrice(e.ID); e.Price <= 0 {
					continue
				}
			}
			if e.MinPlatform <= level || e.Previous != nil && e.Previous.MinPlatform <= level {
				out = append(out, e)
			}
		}
		s.mu.Unlock()
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		cat, err := s.store.SignCatalog(out, time.Now())
		if err != nil {
			Fail(w, 500, err)
			return
		}
		WriteJSON(w, 200, cat)
	})
	mux.HandleFunc("GET /v1/packages/{id}/{version}", func(w http.ResponseWriter, r *http.Request) {
		id, version := r.PathValue("id"), r.PathValue("version")
		s.mu.Lock()
		e, ok := s.catalog[id]
		offered := ok && (e.Version == version || e.Previous != nil && e.Previous.Version == version)
		var refused error
		code := 0
		if offered && e.Paid {
			code, refused = s.mayDownload(r, id)
		}
		if offered && refused == nil && e.Previous != nil && e.Version == version {
			s.downloads[id+"@"+version]++
		}
		s.mu.Unlock()
		full, err := s.packagePath(id, version)
		if !offered || err != nil {
			Fail(w, 404, errors.New("no such package"))
			return
		}
		if refused != nil {
			Fail(w, code, refused)
			return
		}
		// A device that says its architecture gets only its own libraries
		// (the catalogue's "thinned" digest).
		arch := r.URL.Query().Get("arch")
		if !slices.Contains(pkg.Arches, arch) {
			arch = ""
		}
		thin := func(raw []byte) []byte {
			if arch == "" {
				return raw
			}
			if t, err := pkg.Thin(raw, arch); err == nil {
				return t
			}
			return raw
		}
		newRaw, err := os.ReadFile(full)
		if err != nil {
			Fail(w, 404, errors.New("no such package"))
			return
		}
		served := thin(newRaw)
		// An update from a version the store still has goes as a delta.
		from := r.URL.Query().Get("from")
		if old, err := s.packagePath(id, from); err == nil && from != version {
			if oldRaw, err := os.ReadFile(old); err == nil {
				if delta, err := pkg.MakeDelta(oldRaw, newRaw); err == nil {
					if delta = thin(delta); len(delta) < len(served) {
						w.Header().Set("Content-Type", "application/octet-stream")
						w.Header().Set("X-Phoneapp-Delta", from)
						_, _ = w.Write(delta)
						return
					}
				}
			}
		}
		if arch == "" {
			http.ServeFile(w, r, full)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(served)
	})
	mux.HandleFunc("GET /v1/developer", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		d, err := s.devAuth(r, DevReadMsg)
		if err != nil {
			Fail(w, 403, err)
			return
		}
		published, pending := []Entry{}, []Pending{}
		for _, e := range s.catalog {
			if e.Developer == d.Name {
				published = append(published, e)
			}
		}
		for _, m := range []map[string]Pending{s.pending, s.reviewing} {
			for _, p := range m {
				if p.Developer == d.Name {
					pending = append(pending, p.forDeveloper())
				}
			}
		}
		rejected := []RuntimeRejection{}
		for _, rj := range s.rejected {
			if rj.Developer == d.Name {
				rejected = append(rejected, rj)
			}
		}
		sort.Slice(published, func(i, j int) bool { return published[i].Name < published[j].Name })
		sort.Slice(pending, func(i, j int) bool { return pending[i].ID+pending[i].Version < pending[j].ID+pending[j].Version })
		WriteJSON(w, 200, map[string]any{"developer": d, "published": published, "pending": pending, "rejected": rejected,
			"taken_down": s.takenDownOf(d.Name), "appeals": s.appealsOf(d.Name), "agreement": s.agreementFor(d)})
	})
	mux.HandleFunc("POST /v1/crashes", func(w http.ResponseWriter, r *http.Request) {
		var c Crash
		if err := json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&c); err != nil || c.App == "" {
			Fail(w, 400, errors.New("need app and reason"))
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.catalog[c.App]; !ok {
			Fail(w, 404, errors.New("not a store app"))
			return
		}
		if len(c.Reason) > 1024 {
			c.Reason = c.Reason[:1024]
		}
		if len(c.Log) > 40 {
			c.Log = c.Log[len(c.Log)-40:]
		}
		if len(c.Backtrace) > jsrt.MaxBacktrace {
			c.Backtrace = c.Backtrace[:jsrt.MaxBacktrace]
		}
		s.crashes = append(s.crashes, c)
		if len(s.crashes) > 1000 {
			s.crashes = s.crashes[len(s.crashes)-1000:]
		}
		s.haltOnCrashes(c.App)
		s.save()
		WriteJSON(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /v1/crashes", func(w http.ResponseWriter, r *http.Request) {
		app := r.URL.Query().Get("app")
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := s.crashAuth(r, app); err != nil {
			Fail(w, 403, err)
			return
		}
		out := []Crash{}
		for _, c := range s.crashes {
			if c.App == app {
				out = append(out, c)
			}
		}
		WriteJSON(w, 200, out)
	})
	s.purchaseRoutes(mux)
	s.agreementRoutes(mux)
	return mux
}
