// Package adscan finds third-party advertising and tracking in an app or a
// mini-program (33-app-guidelines.md §4): the SDKs' code and the servers
// they reach, from Kario's one list of them (list.json), which the
// browser's content blocking is written from too (web/blocklist.json,
// BrowserJSON). The store refuses a submission it finds something in, with
// the evidence; the mini-program host refuses such a program; kario build
// warns.
//
// It is a static scan of the files as they are: a JavaScript bundle, the
// manifest, a native module's strings and dynamic symbols, any text; and
// of what is compressed in them (archive.go), within fixed limits, past
// which a file cannot be scanned and is refused as a match is. It misses a
// name a program puts together at run time; the human review and users'
// reports are there for what it misses.
package adscan

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Section is the rule what the scan finds breaks.
const Section = "33-app-guidelines.md §4"

// The kinds of entry; and of a finding that is no entry's, compressed data
// the scan cannot look into.
const (
	KindAds       = "ads"
	KindTracking  = "tracking"
	KindUnscanned = "unscanned"
)

//go:embed list.json
var listJSON []byte

// List is list.json: the SDKs and their servers, where the names come from
// and under which licences, and the browser's own rules.
type List struct {
	About   string   `json:"about"`
	Licence string   `json:"licence"`
	Checked string   `json:"checked"`
	Sources []Source `json:"sources"`
	Entries []Entry  `json:"entries"`
	// BrowserTestDomains are blocked in the browser as the entries'
	// domains are, and are no one's advertising: the browser selftest's ad
	// network, .localhost names that are the phone's own loopback.
	BrowserTestDomains []string `json:"browser_test_domains,omitempty"`
	// Browser is what web/blocklist.json has besides blocking those
	// domains.
	Browser []Rule `json:"browser"`
}

// Source is where entries come from, or a list that was looked at and why
// it is not used.
type Source struct {
	Name    string `json:"name"`
	URL     string `json:"url,omitempty"`
	Licence string `json:"licence"`
	Use     string `json:"use"`
}

// Entry is an SDK maker's advertising or tracking: the domains its SDK or
// scripts reach, each with its subdomains (a last label "*" is any
// top-level domain), matched in any case; and markers, the names its code
// carries (Java packages, also in their slashed form, class and script
// names), matched in their case.
type Entry struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Domains []string `json:"domains,omitempty"`
	Markers []string `json:"markers,omitempty"`
	Ref     string   `json:"ref"`
	// Checked are the SDK releases the entry was scanned in (go run
	// ./tools/adlist -scan); an entry without is from its maker's
	// documentation only.
	Checked []Release `json:"checked,omitempty"`
}

// Release is an SDK release an entry was checked against: which one,
// where it was downloaded, when, and the entry's domains and markers the
// scan found in it.
type Release struct {
	SDK     string   `json:"sdk"`
	URL     string   `json:"url"`
	Date    string   `json:"date"`
	Matched []string `json:"matched"`
}

// Rule is a rule of WebKit's content blocker.
type Rule struct {
	Trigger Trigger `json:"trigger"`
	Action  Action  `json:"action"`
}

type Trigger struct {
	URLFilter    string   `json:"url-filter"`
	ResourceType []string `json:"resource-type,omitempty"`
	LoadContext  []string `json:"load-context,omitempty"`
}

// The trigger values WebKit knows from WPE 2.44 to 2.52 (the device's
// 2.52.6, yocto/kas/webview.yml). One it does not know makes it refuse the
// whole file, and the browser then blocks nothing; 2.50's top-document and
// child-document are left out for that reason.
var (
	resourceTypes = []string{"document", "image", "style-sheet", "script", "font", "raw", "svg-document", "media", "popup", "ping", "fetch", "websocket", "other", "csp-report"}
	loadContexts  = []string{"top-frame", "child-frame"}
)

// subresources are the resource types of every load but a document's (a
// popup is a window a page's script opens).
var subresources = []string{"script", "image", "style-sheet", "font", "media", "svg-document", "fetch", "websocket", "ping", "other", "popup"}

type Action struct {
	Type     string `json:"type"`
	Selector string `json:"selector,omitempty"`
}

var (
	domainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+([a-z][a-z0-9-]*[a-z0-9]|\*)$`)
	markerRe = regexp.MustCompile(`^[A-Za-z0-9_$.-]{5,}$`)
	// packageRe is a marker that is a Java package (or a file name):
	// whole between dots, and slashed in a class name.
	packageRe = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)+$`)
	dateRe    = regexp.MustCompile(`^20[0-9]{2}-[01][0-9]-[0-3][0-9]$`)
)

// Parse reads and checks a list.
func Parse(raw []byte) (*List, error) {
	var l List
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&l); err != nil {
		return nil, fmt.Errorf("adscan list: %w", err)
	}
	if err := l.check(); err != nil {
		return nil, fmt.Errorf("adscan list: %w", err)
	}
	return &l, nil
}

func (l *List) check() error {
	if strings.TrimSpace(l.About) == "" || strings.TrimSpace(l.Licence) == "" || len(l.Sources) == 0 {
		return errors.New("say what it is, under which licence, and its sources")
	}
	for _, s := range l.Sources {
		if s.Name == "" || s.Licence == "" || s.Use == "" {
			return fmt.Errorf("source %q: a name, a licence and what it is used for", s.Name)
		}
	}
	names := map[string]bool{}
	seen := map[string]string{}
	var domains []string
	for _, e := range l.Entries {
		switch {
		case strings.TrimSpace(e.Name) == "" || names[e.Name]:
			return fmt.Errorf("entry %q: no name, or twice", e.Name)
		case e.Kind != KindAds && e.Kind != KindTracking:
			return fmt.Errorf("%s: kind %q is not %s or %s", e.Name, e.Kind, KindAds, KindTracking)
		case len(e.Domains)+len(e.Markers) == 0:
			return fmt.Errorf("%s: no domains or markers", e.Name)
		case strings.TrimSpace(e.Ref) == "":
			return fmt.Errorf("%s: no ref, where its names come from", e.Name)
		}
		names[e.Name] = true
		var keys []string
		for _, d := range e.Domains {
			if !domainRe.MatchString(d) {
				return fmt.Errorf("%s: %q is not a lowercase domain", e.Name, d)
			}
			domains = append(domains, d)
			keys = append(keys, "domain "+d)
		}
		for _, m := range e.Markers {
			if !markerRe.MatchString(m) {
				return fmt.Errorf("%s: marker %q: at least 5 letters, digits or . _ $ -", e.Name, m)
			}
			keys = append(keys, "marker "+m)
		}
		for _, k := range keys {
			if other, dup := seen[k]; dup {
				return fmt.Errorf("%s in %s and %s", k, other, e.Name)
			}
			seen[k] = e.Name
		}
		for _, r := range e.Checked {
			if r.SDK == "" || !strings.HasPrefix(r.URL, "https://") || !dateRe.MatchString(r.Date) || len(r.Matched) == 0 {
				return fmt.Errorf("%s: checked %q: the release, its https URL, the date and what matched", e.Name, r.SDK)
			}
			for _, m := range r.Matched {
				if !slices.Contains(e.Domains, m) && !slices.Contains(e.Markers, m) {
					return fmt.Errorf("%s: %s matched %q, which the entry does not have", e.Name, r.SDK, m)
				}
			}
		}
	}
	for _, d := range domains {
		for _, p := range domains {
			if strings.HasSuffix(d, "."+p) {
				return fmt.Errorf("%s is covered by %s", d, p)
			}
		}
	}
	// A real server among the test domains would be blocked in the
	// browser and missed by every scan.
	for _, d := range l.BrowserTestDomains {
		if !domainRe.MatchString(d) || !strings.HasSuffix(d, ".localhost") {
			return fmt.Errorf("browser test domain %q: a lowercase name under .localhost", d)
		}
	}
	for _, r := range l.Browser {
		if r.Trigger.URLFilter == "" || r.Action.Type == "" {
			return errors.New("a browser rule needs a url-filter and an action")
		}
		if err := r.Trigger.check(); err != nil {
			return err
		}
	}
	return nil
}

func (t Trigger) check() error {
	for _, v := range t.ResourceType {
		if !slices.Contains(resourceTypes, v) {
			return fmt.Errorf("%s: resource-type %q is not one WebKit 2.44 to 2.52 knows", t.URLFilter, v)
		}
	}
	for _, v := range t.LoadContext {
		if !slices.Contains(loadContexts, v) {
			return fmt.Errorf("%s: load-context %q is not one WebKit knows", t.URLFilter, v)
		}
	}
	return nil
}

var defaultScanner = sync.OnceValue(func() *Scanner {
	l, err := Parse(listJSON)
	if err != nil {
		panic(err)
	}
	return New(l)
})

// Default is the scanner of Kario's list, list.json.
func Default() *Scanner { return defaultScanner() }

// revision is raised with each change to the scan that may find otherwise
// in the same files with the same list (what it unpacks, its limits, how
// it matches): the results kept with ListVersion are scanned again then.
// revisionPin is the revision and the digest of the package's code it was
// last set at: TestRevisionRaised fails on any change to the code but its
// comments and layout until both are raised together.
const (
	revision    = 1
	revisionPin = "1 79374a0c5ed709b91f8ecefb378d926af5cd6bd7219384e197a01f82f9dbc332"
)

var listVersion = sync.OnceValue(func() string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%d\n%s", revision, listJSON))
	return hex.EncodeToString(sum[:])
})

// ListVersion names what Default finds with, its list and the scan's
// revision: a result kept with it (the mini-program host keeps its
// programs') holds while the system has the same. It neither parses the
// list nor builds the scanner.
func ListVersion() string { return listVersion() }

// BrowserRules are the browser's content blocking: every entry's domains
// and the test domains, with their subdomains, blocked as anything a page
// loads (its scripts, images, requests, pings and frames, on any page,
// the domain's own included) but not as the page the user opens; then the
// list's own rules.
func (l *List) BrowserRules() []Rule {
	var domains []string
	for _, e := range l.Entries {
		domains = append(domains, e.Domains...)
	}
	var out []Rule
	for _, d := range append(domains, l.BrowserTestDomains...) {
		host := regexp.QuoteMeta(d)
		if strings.HasSuffix(d, ".*") {
			host = regexp.QuoteMeta(strings.TrimSuffix(d, "*")) + "[a-z.]+"
		}
		// Any scheme: WebKit's filters have no alternation for http(s)
		// and ws(s).
		filter := `^[a-z]+://([^/]+\.)?` + host + `[:/]`
		out = append(out,
			Rule{Trigger{URLFilter: filter, ResourceType: subresources}, Action{Type: "block"}},
			Rule{Trigger{URLFilter: filter, ResourceType: []string{"document"}, LoadContext: []string{"child-frame"}}, Action{Type: "block"}})
	}
	return append(out, l.Browser...)
}

// BrowserJSON is BrowserRules as web/blocklist.json holds them, a rule a
// line.
func (l *List) BrowserJSON() []byte {
	var b bytes.Buffer
	b.WriteString("[\n")
	for i, r := range l.BrowserRules() {
		if i > 0 {
			b.WriteString(",\n")
		}
		raw, _ := json.Marshal(r)
		b.Write(raw)
	}
	b.WriteString("\n]\n")
	return b.Bytes()
}
