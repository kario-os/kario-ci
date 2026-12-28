package shell

import (
	"net"
	"net/url"
	"strings"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// A web page's grants are kept under its host app and its origin
// (permKey), as webOrigin writes it: the scheme, host and port, in words
// that no language changes. An identity's origin holds no "/"
// (keystore.CheckIdentity: auth.confirm's keys are kept under it too), so
// the serialized origin loses its "//". People read it as originName says
// it, in the language in use.

// webOrigin is the origin of the page at raw (an address, or a document's
// serialized origin such as "https://maps.example") as grants are kept
// under it: "https:maps.example", "http:127.0.0.1:8791" (the host in lower
// case, the scheme's default port left out); "" for anything but an http
// or https page with a host.
func webOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return ""
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" && port != map[string]string{"http": "80", "https": "443"}[u.Scheme] {
		host += ":" + port
	}
	return u.Scheme + ":" + host
}

// webOriginURL is a key's origin that webOrigin wrote, as an address; nil
// for any other origin (a mini-program's).
func webOriginURL(origin string) *url.URL {
	scheme, rest, ok := strings.Cut(origin, ":")
	if !ok {
		return nil
	}
	raw := scheme + "://" + rest
	if webOrigin(raw) != origin {
		return nil
	}
	u, _ := url.Parse(raw)
	return u
}

// webSecure: the origin is a secure context's (a potentially trustworthy
// origin of W3C Secure Contexts, as WebKit's window.isSecureContext says
// for the page): https, or http on the phone's own loopback (localhost,
// *.localhost, 127.0.0.0/8, ::1), which nobody on the network can stand in
// for. On a development image with the apps in network namespaces of their
// own (appNets), also http on the phone's service address, where the
// stand-ins for app servers serve their pages then: only the phone has it
// and only lo and the apps' namespaces reach it (netfw.ApplyService), but
// WebKit does not count it (a page there has no navigator.geolocation).
func webSecure(origin string) bool {
	u := webOriginURL(origin)
	switch {
	case u == nil:
		return false
	case u.Scheme == "https":
		return true
	}
	h := u.Hostname()
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && (ip.IsLoopback() || ip.Equal(net.ParseIP(svc.ServiceAddr)) && appNets() && testImage() == nil)
}

// originName is how people read the origin of content an app hosts: a web
// page's as "Web page <host>" in the language in use, with its scheme when
// the page is not secure, a mini-program's as its host names it.
func originName(origin string) string {
	u := webOriginURL(origin)
	if u == nil {
		return origin
	}
	host := strings.TrimPrefix(origin, u.Scheme+":")
	if !webSecure(origin) {
		host = u.Scheme + "://" + host
	}
	return tr.T("Web page %s", host)
}

// webPageName is originName of the page at raw, "" for an address without
// an origin.
func webPageName(raw string) string {
	if o := webOrigin(raw); o != "" {
		return originName(o)
	}
	return ""
}

// oldWebOrigin is the origin of today for one that kept a web page's
// grants until 2026-12-18: the words "Web page %s" had in the language
// then in use (any catalog's) and the host, whose scheme it did not say.
// That was the https page's, which keeps it; a page served without TLS had
// it too and asks again. ok false for any other origin.
func oldWebOrigin(origin string) (string, bool) {
	for _, l := range i18n.Languages() {
		pre, post, _ := strings.Cut(tr.In(l.ID).T("Web page %s", "\x00"), "\x00")
		host, ok := strings.CutPrefix(origin, pre)
		if !ok {
			continue
		}
		host, ok = strings.CutSuffix(host, post)
		if !ok || host == "" || strings.ContainsAny(host, "/?#@\\ ") {
			continue
		}
		if o := webOrigin("https://" + host); o != "" {
			return o, true
		}
	}
	return "", false
}

// moveWebKeys moves what m keeps under the keys of web pages' old origins
// (oldWebOrigin) to their keys of today, join merging two that meet; one
// whose origin of today would be too long for a key (maxOrigin) stays. It
// returns the keys it moved, each old one to today's.
func moveWebKeys[V any](m map[string]V, join func(into, from V) V) map[string]string {
	moved := map[string]string{}
	for key, v := range m {
		app, origin, hosted := strings.Cut(key, "/")
		if !hosted {
			continue
		}
		o, ok := oldWebOrigin(origin)
		if !ok || len([]rune(o)) > maxOrigin {
			continue
		}
		to := app + "/" + o
		if have, ok := m[to]; ok {
			v = join(have, v)
		}
		delete(m, key)
		m[to] = v
		moved[key] = to
	}
	return moved
}

// joinGrants merges two records of the user's answers for one key: a
// refusal in either stands.
func joinGrants(into, from map[string]string) map[string]string {
	if into == nil {
		into = map[string]string{}
	}
	for p, state := range from {
		if state == "denied" || into[p] == "" {
			into[p] = state
		}
	}
	return into
}

// joinUse merges two records of a key's use: the later use, the uses of
// both.
func joinUse(into, from map[string]*permUse) map[string]*permUse {
	if into == nil {
		into = map[string]*permUse{}
	}
	for p, u := range from {
		if w := into[p]; w != nil && u != nil {
			w.Last, w.Count = max(w.Last, u.Last), w.Count+u.Count
		} else if w == nil {
			into[p] = u
		}
	}
	return into
}

// joinLater merges two records of when the system took a key's grants
// back for disuse: the later of each.
func joinLater(into, from map[string]int64) map[string]int64 {
	if into == nil {
		into = map[string]int64{}
	}
	for p, at := range from {
		into[p] = max(into[p], at)
	}
	return into
}

// endWebOnce takes back what the user allowed a's web pages this time only
// (broker.once) from a site none of a's views shows a page of any more:
// its page went to another site's, closed, or its web process ended.
func (c *Core) endWebOnce(a *App) {
	if c.broker == nil || len(c.broker.once) == 0 {
		return
	}
	shown := map[string]bool{}
	for _, wv := range c.webviews {
		if wv.proc != nil && wv.proc.app == a {
			shown[permKey(a, webOrigin(wv.origin))] = true
		}
	}
	ended := false
	for key, perms := range c.broker.once {
		if !strings.HasPrefix(key, a.M.ID+"/") || shown[key] {
			continue
		}
		delete(c.broker.once, key)
		if perms[ui.PermLocation] && c.broker.perms[key][ui.PermLocation] != "granted" {
			c.locSetApprox(key, false)
			ended = true
		}
		c.log.Printf("%s: what it was allowed this time only is taken back: no page of it is shown", key)
	}
	if ended && c.loc.ready {
		c.locSync()
	}
}
