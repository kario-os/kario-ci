package pkg

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Links is the store's word that an app may open the https links of
// Domains (the manifest's "links", 22-developer-api.md §1.1), as Android's
// App Links are verified: before it publishes the package the store
// fetches https://<domain>LinksPath for each domain the manifest's https
// links name and finds the app's id and its developer's key there. It
// rides in the signature file beside the developer's signature, which
// does not cover it (the store adds it after the developer signed: a
// system from before Links drops it unread); its own signature binds it to
// the store that certified the developer, the app and the developer's key,
// so a phone checks it offline against the store roots it trusts.
type Links struct {
	Domains []string `json:"domains"`
	Store   string   `json:"store"`
	Sig     string   `json:"sig"`
	Key     string   `json:"key,omitempty"`
}

// LinksPath is where a domain names the apps that may open its links:
// {"apps": [{"id", "developer_key"}]}, the key as a developer certificate
// has it (base64).
const LinksPath = "/.well-known/kario-app-links.json"

const linksLabel = "phoneapp-links/1\n"

// MaxLinks bounds a manifest's links.
const MaxLinks = 8

// maxDomains bounds a grant: one domain a link at most.
const maxDomains = MaxLinks

// linkPathMax bounds an https link's path in a manifest.
const linkPathMax = 128

var (
	linkScheme = regexp.MustCompile(`^[a-z][a-z0-9+.-]{1,31}$`)
	linkPath   = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)*$`)
)

// reservedSchemes are the web's and the system's own: no app declares them.
var reservedSchemes = map[string]bool{"http": true, "https": true, "ws": true, "wss": true, "ftp": true, "file": true,
	"data": true, "about": true, "blob": true, "javascript": true, "view-source": true, "tel": true, "sms": true,
	"smsto": true, "mms": true, "mailto": true, "geo": true, "intent": true, "content": true}

// LinkPattern is one of a manifest's links: a scheme, or an https host
// and the path its links are under ("" for all of them).
type LinkPattern struct {
	Scheme     string
	Host, Path string
}

// ParseLink reads one of a manifest's links.
func ParseLink(s string) (LinkPattern, error) {
	if scheme, ok := strings.CutSuffix(s, ":"); ok && !strings.Contains(scheme, ":") {
		if !linkScheme.MatchString(scheme) || reservedSchemes[scheme] {
			return LinkPattern{}, fmt.Errorf("link %q: a scheme is 2 to 32 lower case letters, digits, + . or -, none of the web's or the system's", s)
		}
		return LinkPattern{Scheme: scheme}, nil
	}
	u, err := url.Parse(s)
	if err != nil || !strings.HasPrefix(s, "https://") || u.User != nil || u.Port() != "" || u.RawQuery != "" || u.Fragment != "" ||
		strings.ContainsAny(s, "?#*%") {
		return LinkPattern{}, fmt.Errorf("link %q: a scheme (\"examplepay:\") or https://<domain>[/<path>]", s)
	}
	if !ValidDomain(u.Host) {
		return LinkPattern{}, fmt.Errorf("link %q: %q is not a domain name in lower case", s, u.Host)
	}
	p := strings.TrimSuffix(u.Path, "/")
	if len(p) > linkPathMax || !linkPath.MatchString(p) || p != "" && path.Clean(p) != p {
		return LinkPattern{}, fmt.Errorf("link %q: the path is at most %d bytes of letters, digits, - . _ ~ and /, with no empty, . or .. part", s, linkPathMax)
	}
	return LinkPattern{Host: u.Host, Path: p}, nil
}

// Match says whether link u is one of p's.
func (p LinkPattern) Match(u *url.URL) bool {
	if p.Scheme != "" {
		return u.Scheme == p.Scheme
	}
	if u.Scheme != "https" || u.User != nil || !strings.EqualFold(u.Hostname(), p.Host) || u.Port() != "" && u.Port() != "443" {
		return false
	}
	return p.Path == "" || u.Path == p.Path || strings.HasPrefix(u.Path, p.Path+"/")
}

// CheckLinks: a manifest's links (22-developer-api.md §1.1), as the
// installer, the store's review and kario manifest check take them: at
// most MaxLinks, each one ParseLink reads, none twice.
func CheckLinks(links []string) error {
	if len(links) > MaxLinks {
		return fmt.Errorf("at most %d links", MaxLinks)
	}
	for i, s := range links {
		if _, err := ParseLink(s); err != nil {
			return err
		}
		if slices.Contains(links[:i], s) {
			return fmt.Errorf("link %q twice", s)
		}
	}
	return nil
}

func linksMsg(store, app, devPub string, domains []string) []byte {
	return []byte(linksLabel + store + "\n" + app + "\n" + devPub + "\n" + strings.Join(domains, "\n"))
}

// ValidDomain says whether s is a host name a link may be of: lower case
// letters, digits and hyphens in two or more labels, no trailing dot, no
// IP address.
func ValidDomain(s string) bool {
	if len(s) > 253 || !strings.Contains(s, ".") {
		return false
	}
	labels := strings.Split(s, ".")
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for i := 0; i < len(l); i++ {
			if b := l[i]; !('a' <= b && b <= 'z' || '0' <= b && b <= '9' || b == '-') {
				return false
			}
		}
	}
	last := labels[len(labels)-1]
	return last[0] < '0' || last[0] > '9'
}

// GrantLinks is the store's Links for app by the developer of dev, over
// domains it verified.
func (s *Store) GrantLinks(app string, dev DevCert, domains []string) (Links, error) {
	if len(domains) == 0 || len(domains) > maxDomains {
		return Links{}, fmt.Errorf("1 to %d domains", maxDomains)
	}
	for _, d := range domains {
		if !ValidDomain(d) {
			return Links{}, fmt.Errorf("%q is not a domain name", d)
		}
	}
	if dev.Store != s.Name {
		return Links{}, fmt.Errorf("the developer's certificate is from %q, not %q", dev.Store, s.Name)
	}
	sig, id, err := s.sign(linksMsg(s.Name, app, dev.Pub, domains))
	if err != nil {
		return Links{}, err
	}
	return Links{Domains: slices.Clone(domains), Store: s.Name, Sig: sig, Key: id}, nil
}

// AddLinks puts the store's Links into a package's signature file, leaving
// everything the developer signed as it was.
func AddLinks(raw []byte, l Links) ([]byte, error) { return setLinks(raw, &l) }

// DropLinks takes any Links out of a package's signature file (a grant an
// older version of the app had): raw itself when it has none. Of a package
// Build wrote it gives back the bytes AddLinks had, which the package's
// symbol file names the digest of.
func DropLinks(raw []byte) ([]byte, error) { return setLinks(raw, nil) }

func setLinks(raw []byte, l *Links) ([]byte, error) {
	if len(raw) > MaxSize {
		return nil, fmt.Errorf("package is over %d MB", MaxSize>>20)
	}
	tr := tar.NewReader(bytes.NewReader(raw))
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	signed, had := false, false
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("not a package: %w", err)
		}
		body, err := readBody(tr, &total)
		if err != nil {
			return nil, err
		}
		if hdr.Name == SigPath {
			var sig Signature
			if signed || json.Unmarshal(body, &sig) != nil || sig.Format != Format {
				return nil, fmt.Errorf("unknown package format (want %s)", Format)
			}
			had, sig.Links = sig.Links != nil, l
			body, _ = json.MarshalIndent(sig, "", "  ")
			signed = true
		}
		hdr.Size = int64(len(body))
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if _, err := tw.Write(body); err != nil {
			return nil, err
		}
	}
	if !signed {
		return nil, errors.New("package is not signed")
	}
	if l == nil && !had {
		return raw, nil
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// linkDomains are the domains sig's Links grants, checked against roots;
// none without Links, or with one that does not verify.
func linkDomains(sig *Signature, roots Roots) []string {
	l := sig.Links
	if l == nil || l.Store != sig.Developer.Store || len(l.Domains) > maxDomains {
		return nil
	}
	for _, d := range l.Domains {
		if !ValidDomain(d) {
			return nil
		}
	}
	raw, err := b64.DecodeString(l.Sig)
	if err != nil || roots[l.Store].Verify(l.Key, linksMsg(l.Store, sig.App, sig.Developer.Pub, l.Domains), raw) != nil {
		return nil
	}
	return slices.Clone(l.Domains)
}

// LinkDomains are the domains whose https links the package installed in
// dir may open: those its store verified (Links), if its signature still
// verifies against roots.
func LinkDomains(dir string, roots Roots) []string {
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(SigPath)))
	if err != nil {
		return nil
	}
	sig, err := verifySig(raw, roots)
	if err != nil {
		return nil
	}
	return linkDomains(sig, roots)
}
