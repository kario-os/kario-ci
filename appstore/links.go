package appstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/pkg"
)

// Links (22-developer-api.md §1.1): an app's https links count on phones
// for the domains the store verified, as Android's App Links are. Each
// upload whose manifest names https links has every domain's
// pkg.LinksPath fetched once, all at once and outside s.mu, before its
// review; when every domain names the app with its developer's key the
// review signs the grant (pkg.Links) into the package it keeps, which the
// runtime review, the staff's decision and the catalogue then take as it
// is. Otherwise the package goes on without one (links are optional) and
// the answer says which domains failed and why. A grant the upload brought
// (an older version's) is dropped: each version is checked anew, and a
// site's change counts from the next version the developer sends.

const (
	// linksTimeout bounds the fetches of an upload's domains together.
	linksTimeout = 10 * time.Second
	// linksMaxFile bounds a domain's pkg.LinksPath.
	linksMaxFile = 64 << 10
	// linksRedirects is the most redirects followed, each on the same
	// domain over https.
	linksRedirects = 3
)

// LinkCheck is what the review found at the domains of an app's https
// links: Granted when every one named the app with its developer's key
// and the store signed them into the package.
type LinkCheck struct {
	Domains []LinkDomain `json:"domains"`
	Granted bool         `json:"granted"`
	At      string       `json:"at"`
	app     string
	dev     pkg.DevCert
}

// LinkDomain is one domain's answer; Error says why it does not name the
// app ("" when it does).
type LinkDomain struct {
	Domain string `json:"domain"`
	Error  string `json:"error,omitempty"`
}

// defaultLinksClient fetches the domains' files for a store that sets no
// LinksHTTP; whichever client fetches, a redirect is followed only to the
// same domain over https.
var defaultLinksClient = NewNoticeClient(nil, false)

var (
	errLinksRedirect = errors.New("redirects to another host")
	errLinksTooMany  = errors.New("redirects too often")
)

// checkLinks fetches each domain of the https links of the package raw,
// outside s.mu: nil for a package without any, or one the review refuses
// anyway. A developer the store would refuse gets nothing fetched.
func (s *Server) checkLinks(raw []byte) *LinkCheck {
	p, err := pkg.Open(raw, s.store.Roots())
	if err != nil {
		return nil
	}
	var m struct {
		Links []string `json:"links"`
	}
	if json.Unmarshal(p.Manifest, &m) != nil || pkg.CheckLinks(m.Links) != nil {
		return nil
	}
	lc := &LinkCheck{At: time.Now().UTC().Format(time.RFC3339), app: p.ID, dev: p.Developer}
	for _, l := range m.Links {
		if lp, _ := pkg.ParseLink(l); lp.Host != "" && !slices.ContainsFunc(lc.Domains, func(d LinkDomain) bool { return d.Domain == lp.Host }) {
			lc.Domains = append(lc.Domains, LinkDomain{Domain: lp.Host})
		}
	}
	if len(lc.Domains) == 0 {
		return nil
	}
	s.mu.Lock()
	d := s.developers[p.Developer.Name]
	verified := d != nil && d.Status == "verified" && d.Pub == p.Developer.Pub
	s.mu.Unlock()
	if !verified {
		for i := range lc.Domains {
			lc.Domains[i].Error = "not fetched: the developer is not verified"
		}
		return lc
	}
	client := defaultLinksClient
	if s.LinksHTTP != nil {
		client = s.LinksHTTP
	}
	wait := linksTimeout
	if s.linksWait > 0 {
		wait = s.linksWait
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	var wg sync.WaitGroup
	for i := range lc.Domains {
		wg.Go(func() { lc.Domains[i].Error = fetchLinks(ctx, *client, lc.Domains[i].Domain, lc.app, lc.dev.Pub) })
	}
	wg.Wait()
	lc.Granted = !slices.ContainsFunc(lc.Domains, func(d LinkDomain) bool { return d.Error != "" })
	return lc
}

// fetchLinks is why domain's pkg.LinksPath does not name app with the
// developer key pub, "" when it does.
func fetchLinks(ctx context.Context, client http.Client, domain, app, pub string) string {
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		switch {
		case r.URL.Scheme != "https" || r.URL.Host != domain:
			return errLinksRedirect
		case len(via) > linksRedirects:
			return errLinksTooMany
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, "GET", "https://"+domain+pkg.LinksPath, nil)
	if err != nil {
		return "could not connect"
	}
	res, err := client.Do(req)
	if err != nil {
		return linksError(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Sprintf("HTTP %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, linksMaxFile+1))
	switch {
	case err != nil:
		return linksError(err)
	case len(body) > linksMaxFile:
		return fmt.Sprintf("over %d KB", linksMaxFile>>10)
	}
	var f struct {
		Apps []struct {
			ID  string `json:"id"`
			Key string `json:"developer_key"`
		} `json:"apps"`
	}
	if json.Unmarshal(body, &f) != nil {
		return `not JSON of the form {"apps": [{"id", "developer_key"}]}`
	}
	named := false
	for _, a := range f.Apps {
		if a.ID == app && a.Key == pub {
			return ""
		}
		named = named || a.ID == app
	}
	if named {
		return "names " + app + " with another developer key"
	}
	return "does not name " + app
}

// linksError is a failed fetch as the developer reads it: what they could
// see from their own site, nothing of the store's networks.
func linksError(err error) string {
	for _, e := range []error{errLinksRedirect, errLinksTooMany} {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return noticeError(err)
}

// warning is what the developer reads of a check that granted nothing.
func (lc *LinkCheck) warning() string {
	if lc == nil || lc.Granted {
		return ""
	}
	var failed []string
	for _, d := range lc.Domains {
		if d.Error != "" {
			failed = append(failed, d.Domain+": "+d.Error)
		}
	}
	return "links: phones open none of the app's https links, as the store grants them only when every domain names the app " +
		"with its developer key at https://<domain>" + pkg.LinksPath + " (checked again with each version): " + strings.Join(failed, "; ")
}

// signLinks is raw as the store keeps it: with lc's grant when it is one,
// with none otherwise, not even one the upload brought; e takes the size
// and digests of what it keeps.
func (s *Server) signLinks(raw []byte, e *Entry, lc *LinkCheck) ([]byte, error) {
	out, err := pkg.DropLinks(raw)
	if err != nil {
		return nil, err
	}
	if lc != nil && lc.Granted {
		if lc.app != e.ID {
			return nil, fmt.Errorf("links: checked for %s, not %s", lc.app, e.ID)
		}
		domains := make([]string, len(lc.Domains))
		for i, d := range lc.Domains {
			domains[i] = d.Domain
		}
		l, err := s.store.GrantLinks(e.ID, lc.dev, domains)
		if err != nil {
			return nil, fmt.Errorf("links: %w", err)
		}
		if out, err = pkg.AddLinks(out, l); err != nil {
			return nil, err
		}
	}
	if bytes.Equal(out, raw) {
		return raw, nil
	}
	thinned, err := pkg.ThinnedFor(out)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(out)
	e.Size, e.SHA256, e.Thinned = len(out), hex.EncodeToString(sum[:]), thinned
	return out, nil
}
