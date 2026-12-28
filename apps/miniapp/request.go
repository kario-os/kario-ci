package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/kario-os/kario/sandbox"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// phone.request (22-developer-api.md §9.5): a mini-program's HTTP requests
// go to the one server its app.json declares and to no other. The program
// names a server the phone knows ("merchant") and a path on it, never an
// address: the address is the image's (services.env, in the host's
// environment), so where its requests go is settled by the image and by
// the review of its app.json (33-app-guidelines.md §2.6), not by its code.
// Whatever the program asks:
//
//   - the address is https, or plain http to the phone's own loopback where
//     test servers are allowed (testServers): never plain http on a user
//     image;
//   - the request reaches that server and no other: the host follows no
//     redirect (an answer of 3xx fails), asks no proxy, and over http
//     connects to a loopback address only, whatever the name resolves to;
//   - nothing of the host's goes with it: the host keeps no cookies, the
//     program sets no Cookie, Host, hop-by-hop or Kario-* header and sees
//     no Set-Cookie;
//   - the program's identity goes in ui.HeaderMiniProgram, set by the host;
//   - at most maxRequestBody out and maxResponse back (as text or as
//     bytes alike), reqTimeout for the whole exchange, maxInFlight at a
//     time, a burst of requestBurst and then one per requestEvery;
//   - a closed program (kept warm, warm.go) makes none;
//   - one the program aborts ends at once and frees its place.
//
// The runtime itself opens no socket (sandbox.Policy.NoSockets, under
// phone-sandbox): the network the host has is for these requests. The
// host logs each one: the program, the method, the path without its query,
// the status and size or why it failed, the time. The user sees the server
// on the program's info screen.

const (
	// serverMerchant: the merchant server the image names
	// (ui.EnvMerchantServer), the only server a program declares today.
	serverMerchant = "merchant"
	maxRequestBody = 64 << 10
	maxResponse    = 256 << 10
	reqTimeout     = 15 * time.Second
	maxInFlight    = 4
	requestBurst   = 10
	requestEvery   = time.Second
	maxHeaders     = 16
	maxHeaderValue = 1 << 10
	maxURL         = 2 << 10
	// errNoServer: the phone names no address for the program's server;
	// the program hears "request:fail no server".
	errNoServer = "no server"
	// errAbort: a request the program aborted; it hears "request:fail
	// abort", wx.request's words, from runtime.js.
	errAbort = "abort"
)

// answerAs is how the program takes the answer's body.
type answerAs int

const (
	answerJSON  answerAs = iota // its JSON when it is JSON, its text otherwise
	answerText                  // its text (dataType other than "json")
	answerBytes                 // its bytes (responseType "arraybuffer")
)

// serverEnv: the servers a program may declare, each with the variable in
// which the image gives its address.
var serverEnv = map[string]string{serverMerchant: ui.EnvMerchantServer}

// serverName is a server programs declare as the user reads it.
func serverName(s string) string {
	switch s {
	case serverMerchant:
		return tr.T("the merchant server")
	}
	return s
}

// imageServers are the servers' addresses as the Shell hands them to the
// host (services.env's), "" where the image names none.
func imageServers() map[string]string {
	out := map[string]string{}
	for name, env := range serverEnv {
		out[name] = strings.TrimSpace(os.Getenv(env))
	}
	return out
}

// phoneLib is a phone image's; off one (the developer's machine, make
// selftest) test servers are allowed.
const phoneLib = "/usr/lib/phone"

// testServersAllowed says whether a server may be plain http to the
// loopback: off a phone image and on a development image (the mark of
// sandbox.AllowsTestCA, which tools/productcheck.py refuses in a user
// image).
func testServersAllowed() bool {
	if _, err := os.Stat(phoneLib); errors.Is(err, fs.ErrNotExist) {
		return true
	}
	return sandbox.AllowsTestCA() == nil
}

// requestArgs: phone.request's, as runtime.js sends them; task is its
// number for the request, which an abort names.
type requestArgs struct {
	URL          string            `json:"url"`
	Method       string            `json:"method"`
	Header       map[string]string `json:"header"`
	Data         json.RawMessage   `json:"data"`
	DataType     string            `json:"dataType"`
	ResponseType string            `json:"responseType"`
	Task         int               `json:"task"`
}

// requestRes is the answer as the program gets it: data is its JSON when
// the body is JSON (unless it asked for text), the body as text otherwise,
// its bytes in base64 when it asked for them (runtime.js makes them an
// ArrayBuffer).
type requestRes struct {
	StatusCode int               `json:"statusCode"`
	Header     map[string]string `json:"header"`
	Data       any               `json:"data"`
}

// transfer is a request of the program's: what goes, how the program
// takes the answer and its number for it; under way, how to stop it.
type transfer struct {
	r     *http.Request
	as    answerAs
	task  int
	stop  context.CancelFunc
	start time.Time
}

// failed is a request that did not get an answer: what the program hears,
// and for the log why.
type failed struct {
	say   string
	cause error
}

func (f *failed) Error() string { return f.say }

// spend takes one of p's requests: a burst, then one per requestEvery.
func (p *program) spend(now time.Time) bool {
	if p.reqAt.IsZero() {
		p.reqs = requestBurst
	} else {
		p.reqs = min(requestBurst, p.reqs+float64(now.Sub(p.reqAt))/float64(requestEvery))
	}
	p.reqAt = now
	if p.reqs < 1 {
		return false
	}
	p.reqs--
	return true
}

// request runs phone.request for c's program.
func (h *host) request(c *child, req int, raw json.RawMessage) {
	p := c.prog
	t, err := h.outgoing(p, raw)
	if err == nil && len(c.requests) >= maxInFlight {
		err = fmt.Errorf("at most %d requests at a time", maxInFlight)
	}
	if err == nil && !p.spend(time.Now()) {
		err = fmt.Errorf("too many requests: %d, then one a second", requestBurst)
	}
	if err != nil {
		log.Printf("%s: request refused: %v", p.meta.ID, err)
		c.reply(req, nil, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, h.reqTimeout)
	t.stop, t.start = cancel, time.Now()
	c.requests[req] = t
	client := h.client(t.r.URL.Scheme == "http")
	go func() {
		defer cancel()
		res, n, err := exchange(ctx, client, t.r.WithContext(ctx), t.as, h.reqTimeout)
		h.app.Post(func() {
			if c.requests[req] != t {
				return
			}
			delete(c.requests, req)
			r, took := t.r, time.Since(t.start).Round(time.Millisecond)
			var f *failed
			switch {
			case errors.As(err, &f) && f.cause != nil:
				log.Printf("%s: request %s %s: %v: %v (%v)", p.meta.ID, r.Method, r.URL.Path, err, f.cause, took)
			case err != nil:
				log.Printf("%s: request %s %s: %v (%v)", p.meta.ID, r.Method, r.URL.Path, err, took)
			default:
				log.Printf("%s: request %s %s: %d, %d bytes (%v)", p.meta.ID, r.Method, r.URL.Path, res.StatusCode, n, took)
			}
			c.reply(req, res, err)
		})
	}()
}

// abort stops c's program's request that it numbered task, if it is under
// way: its transfer ends (its HTTP/1 connection closed, its HTTP/2 stream
// reset), its place is free for the next and it is answered errAbort now;
// what its exchange brings later is dropped.
func (h *host) abort(c *child, task int) {
	for req, t := range c.requests {
		if t.task != task {
			continue
		}
		delete(c.requests, req)
		t.stop()
		log.Printf("%s: request %s %s: %s (%v)", c.prog.meta.ID, t.r.Method, t.r.URL.Path, errAbort, time.Since(t.start).Round(time.Millisecond))
		c.reply(req, nil, errors.New(errAbort))
	}
}

// outgoing is the request p's arguments ask for, or why it is refused.
func (h *host) outgoing(p *program, raw json.RawMessage) (*transfer, error) {
	var a requestArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, errors.New("request: url, method, header and data")
	}
	base, err := h.server(p)
	if err != nil {
		return nil, err
	}
	u, err := target(base, a.URL)
	if err != nil {
		return nil, err
	}
	method := strings.ToUpper(a.Method)
	switch method {
	case "":
		method = http.MethodGet
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete:
	default:
		return nil, fmt.Errorf("method: GET, POST, PUT or DELETE, not %q", a.Method)
	}
	as := answerJSON
	switch {
	case a.ResponseType == "arraybuffer":
		as = answerBytes
	case a.ResponseType != "" && a.ResponseType != "text":
		return nil, fmt.Errorf("responseType: text or arraybuffer, not %q", a.ResponseType)
	case a.DataType != "" && a.DataType != "json":
		as = answerText
	}
	header, err := requestHeader(a.Header)
	if err != nil {
		return nil, err
	}
	body, typ, err := requestBody(method, a.Data)
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequest(method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("url: %w", err)
	}
	r.Header = header
	if typ != "" && r.Header.Get("Content-Type") == "" {
		r.Header.Set("Content-Type", typ)
	}
	r.Header.Set(ui.HeaderMiniProgram, url.PathEscape(h.app.ID)+"/"+url.PathEscape(p.meta.Name))
	return &transfer{r: r, as: as, task: a.Task}, nil
}

// server is the address of the server p declared, if this phone has one
// the program may reach.
func (h *host) server(p *program) (*url.URL, error) {
	name := p.meta.Server
	if name == "" {
		return nil, errors.New("the mini-program declares no server (app.json's \"server\")")
	}
	addr := h.servers[name]
	if addr == "" {
		return nil, errors.New(errNoServer)
	}
	u, err := url.Parse(addr)
	if err != nil || u.Host == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("the phone's %s server is not an address", name)
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && h.testServers && loopback(u.Hostname()):
	default:
		return nil, fmt.Errorf("the phone's %s server is not https", name)
	}
	return u, nil
}

// ownNetNS: the host runs in a network namespace of its own (phone-sandbox
// says so), where the phone's services for apps are at svc.ServiceAddr.
var ownNetNS = sandbox.ParseApplied(os.Getenv(sandbox.Env))["netns"]

// loopback: the phone's own, by name or address; in a network namespace
// of the host's own, the phone's service address, which only the phone
// has (its firewall lets only the apps' namespaces reach it).
func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ownNetNS && ip.Equal(net.ParseIP(svc.ServiceAddr)))
}

// target is path (the program's url: a path on its server, its query
// after it) on base; whatever could name another server is refused.
func target(base *url.URL, path string) (*url.URL, error) {
	bad := fmt.Errorf("url: a path on the mini-program's server, like \"/v1/orders\", not %q", path)
	if len(path) > maxURL {
		return nil, fmt.Errorf("url: at most %d bytes", maxURL)
	}
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "\\#") {
		return nil, bad
	}
	for i := 0; i < len(path); i++ {
		if path[i] <= ' ' || path[i] == 0x7f {
			return nil, bad
		}
	}
	rel, err := url.Parse(path)
	if err != nil || rel.Scheme != "" || rel.Host != "" || rel.User != nil || rel.Opaque != "" {
		return nil, bad
	}
	for _, seg := range strings.Split(rel.Path, "/") {
		if seg == "." || seg == ".." {
			return nil, bad
		}
	}
	prefix := strings.TrimSuffix(base.String(), "/")
	u, err := url.Parse(prefix + path)
	if err != nil || u.Scheme != base.Scheme || u.Host != base.Host || u.User != nil ||
		!strings.HasPrefix(u.Path, strings.TrimSuffix(base.Path, "/")+"/") {
		return nil, bad
	}
	return u, nil
}

// hostHeaders are the host's or the connection's, never a program's.
var hostHeaders = map[string]bool{
	"Host": true, "Cookie": true, "Cookie2": true, "Content-Length": true, "Transfer-Encoding": true, "Connection": true,
	"Keep-Alive": true, "Upgrade": true, "Te": true, "Trailer": true, "Expect": true,
}

// requestHeader is the program's header, checked.
func requestHeader(in map[string]string) (http.Header, error) {
	if len(in) > maxHeaders {
		return nil, fmt.Errorf("header: at most %d", maxHeaders)
	}
	out := http.Header{}
	for k, v := range in {
		if !token(k) {
			return nil, fmt.Errorf("header: %q is not a header's name", k)
		}
		name := http.CanonicalHeaderKey(k)
		if hostHeaders[name] || strings.HasPrefix(name, "Kario-") || strings.HasPrefix(name, "Proxy-") || strings.HasPrefix(name, "Sec-") {
			return nil, fmt.Errorf("header: %s is the host's to set, not the mini-program's", name)
		}
		if len(v) > maxHeaderValue {
			return nil, fmt.Errorf("header: %s is over %d bytes", name, maxHeaderValue)
		}
		for i := 0; i < len(v); i++ {
			if v[i] < ' ' && v[i] != '\t' || v[i] == 0x7f {
				return nil, fmt.Errorf("header: %s holds a control character", name)
			}
		}
		out.Set(name, v)
	}
	return out, nil
}

// token: an HTTP header's name (RFC 9110's token).
func token(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0) {
			return false
		}
	}
	return true
}

// requestBody is what data sends: a string as it is, anything else as its
// JSON; with the type that goes with it.
func requestBody(method string, data json.RawMessage) ([]byte, string, error) {
	if len(data) == 0 || string(data) == "null" {
		return nil, "", nil
	}
	if method == http.MethodGet || method == http.MethodDelete {
		return nil, "", fmt.Errorf("data: %s sends none; a query goes in the url", method)
	}
	body, typ := []byte(data), "application/json"
	var s string
	if json.Unmarshal(data, &s) == nil {
		body, typ = []byte(s), "text/plain; charset=utf-8"
	}
	if len(body) > maxRequestBody {
		return nil, "", fmt.Errorf("data: at most %d KB", maxRequestBody>>10)
	}
	return body, typ, nil
}

// client is the host's for requests over http (to the loopback only,
// whatever a name resolves to) or over https. Neither keeps cookies, asks
// a proxy or follows a redirect.
func (h *host) client(plain bool) *http.Client {
	if c := h.clients[plain]; c != nil {
		return c
	}
	d := &net.Dialer{Timeout: 10 * time.Second}
	if plain {
		d.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if ip := net.ParseIP(host); err != nil || ip == nil || !loopback(host) {
				return fmt.Errorf("%s is not this phone's loopback", address)
			}
			return nil
		}
	}
	c := &http.Client{
		Transport: &http.Transport{DialContext: d.DialContext, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: h.tlsRoots},
			TLSHandshakeTimeout: 10 * time.Second, ForceAttemptHTTP2: true, MaxIdleConnsPerHost: maxInFlight, IdleConnTimeout: 30 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if h.clients == nil {
		h.clients = map[bool]*http.Client{}
	}
	h.clients[plain] = c
	return c
}

// exchange sends r and reads its answer as the program takes it, within
// timeout (ctx's, r's context).
func exchange(ctx context.Context, c *http.Client, r *http.Request, as answerAs, timeout time.Duration) (requestRes, int, error) {
	unreached := func(err error) error {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return &failed{fmt.Sprintf("timeout: no answer in %v", timeout), err}
		}
		return &failed{"the server cannot be reached", err}
	}
	res, err := c.Do(r)
	if err != nil {
		return requestRes{}, 0, unreached(err)
	}
	defer res.Body.Close()
	if res.StatusCode/100 == 3 && res.StatusCode != http.StatusNotModified {
		return requestRes{}, 0, &failed{fmt.Sprintf("the server answered %d, a redirect: requests follow none", res.StatusCode), nil}
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil {
		return requestRes{}, 0, unreached(err)
	}
	if len(body) > maxResponse {
		return requestRes{}, 0, &failed{fmt.Sprintf("the answer is over %d KB", maxResponse>>10), nil}
	}
	out := requestRes{StatusCode: res.StatusCode, Header: map[string]string{}, Data: string(body)}
	for k, v := range res.Header {
		if k != "Set-Cookie" && k != "Set-Cookie2" {
			out.Header[k] = strings.Join(v, ", ")
		}
	}
	switch {
	case as == answerBytes:
		out.Data = body
	case as == answerJSON && json.Valid(body):
		out.Data = json.RawMessage(body)
	}
	return out, len(body), nil
}
