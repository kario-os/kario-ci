package shell

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"net/url"
	"path"
	"sync"
	"time"
)

// upstreamIdle: a request to the update server that has had no byte back
// for this long (its headers, or the next bytes of its body) is ended,
// its connection closed with the idle ones. A server that stopped
// sending would otherwise hold RAUC's streaming until the kernel's timeout
// on its block device (300 s, RAUC's) failed the install, and a
// connection a NAT dropped without a word until TCP's keep-alive gave up
// on it; ended, the response breaks off and RAUC's streaming helper asks
// for the range again (5 times, a second apart) on a new connection. Well
// under that timeout, and longer than a mobile network's own pauses.
var upstreamIdle = 60 * time.Second

// installProxy serves the bundle an install downloads to RAUC on the
// loopback, from the update server. RAUC can neither pause nor cancel an
// install, and its streaming helper cannot be stopped from outside without
// RAUC failing on its own socket; cut ends every download through the
// proxy and refuses the next, so that RAUC fails the install as when the
// network goes away, and cleans up as then (updateauto.go).
//
// For an automatic install, or one of a restricted bundle, every
// connection to the server after the first leaves from the first one's
// address: the network the install began on, the Wi-Fi its conditions
// held on. When that Wi-Fi goes, its address goes with it and the download
// fails as when the network goes away, rather than going on over mobile
// data until the shell next looks at the network. An install the user
// started follows the phone to the network it moves to.
//
// For a restricted bundle the proxy holds its download token
// (updatetoken.go) and sends it with each request to the server.
type installProxy struct {
	url    string
	srv    *http.Server
	mu     sync.Mutex
	cut    bool
	conns  map[net.Conn]bool
	from   net.IP
	stay   bool
	tr     *http.Transport
	tokens *bundleTokens
	// idle is upstreamIdle as the proxy was made; log, once set, hears of
	// each request ended for it.
	idle time.Duration
	log  *log.Logger
}

// newInstallProxy: fetch buys the restricted bundle's token, nil for a
// public bundle; stay keeps the downloads on the network of the first.
func newInstallProxy(bundle string, fetch tokenFetch, stay bool) (*installProxy, error) {
	to, err := url.Parse(bundle)
	if err != nil || to.Host == "" || (to.Scheme != "http" && to.Scheme != "https") {
		return nil, errors.New("not a bundle on a server")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	var token [8]byte
	_, _ = rand.Read(token[:])
	at := "/" + hex.EncodeToString(token[:]) + "/" + path.Base(to.Path)
	p := &installProxy{url: "http://" + ln.Addr().String() + at, conns: map[net.Conn]bool{}, stay: stay, tr: http.DefaultTransport.(*http.Transport).Clone(), idle: upstreamIdle}
	p.tr.DialContext = p.dial
	var upstream http.RoundTripper = roundTripper(p.fetch)
	if fetch != nil {
		p.tokens = &bundleTokens{fetch: fetch, cl: &http.Client{Transport: p.tr, Timeout: 30 * time.Second}, now: time.Now}
		upstream = roundTripper(p.withToken)
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			u := *to
			r.Out.URL, r.Out.Host = &u, to.Host
		},
		Transport: upstream,
		ErrorLog:  log.New(io.Discard, "", 0),
	}
	p.srv = &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p.mu.Lock()
			cut := p.cut
			p.mu.Unlock()
			if cut || r.URL.Path != at {
				http.Error(w, "the download was stopped", http.StatusServiceUnavailable)
				return
			}
			rp.ServeHTTP(w, r)
		}),
		ConnState: func(c net.Conn, s http.ConnState) {
			p.mu.Lock()
			defer p.mu.Unlock()
			switch s {
			case http.StateNew:
				p.conns[c] = true
			case http.StateClosed, http.StateHijacked:
				delete(p.conns, c)
			}
		},
		ErrorLog: log.New(io.Discard, "", 0),
	}
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

// dial connects to the update server from the address the first
// connection had.
func (p *installProxy) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	p.mu.Lock()
	from := p.from
	p.mu.Unlock()
	d := net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	if from != nil {
		d.LocalAddr = &net.TCPAddr{IP: from}
	}
	conn, err := d.DialContext(ctx, network, addr)
	if err != nil {
		if from != nil {
			return nil, fmt.Errorf("from %s, where the download began: %w", from, err)
		}
		return nil, err
	}
	if a, ok := conn.LocalAddr().(*net.TCPAddr); ok && from == nil && p.stay {
		p.mu.Lock()
		if p.from == nil {
			p.from = a.IP
		}
		p.mu.Unlock()
	}
	return conn, nil
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// withToken sends r to the server with the bundle's token; after a 403
// (the server restarted since it issued the token) once more with a new
// one.
func (p *installProxy) withToken(r *http.Request) (*http.Response, error) {
	for again := false; ; again = true {
		tok, err := p.tokens.get(r.Context())
		if err != nil {
			return nil, err
		}
		out := r.Clone(r.Context())
		out.Header.Set("Authorization", "Bearer "+tok)
		resp, err := p.fetch(out)
		if err != nil || resp.StatusCode != http.StatusForbidden || again || r.Body != nil {
			return resp, err
		}
		resp.Body.Close()
		p.tokens.drop(tok)
	}
}

// fetch sends r to the update server. Once it has waited p.idle for a
// byte, it is ended and its connection closed: over HTTP/2 the request
// after it would otherwise go on the same connection, which a NAT may
// have dropped with the rest of its flows; the idle ones go too.
func (p *installProxy) fetch(r *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(r.Context())
	var mu sync.Mutex
	var conn net.Conn
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) {
		mu.Lock()
		conn = i.Conn
		mu.Unlock()
	}})
	quiet := time.AfterFunc(p.idle, func() {
		cancel()
		mu.Lock()
		if conn != nil {
			_ = conn.Close()
		}
		mu.Unlock()
		p.tr.CloseIdleConnections()
		p.mu.Lock()
		l := p.log
		p.mu.Unlock()
		if l != nil {
			l.Printf("system update: no byte from the update server for %v: that download ended, RAUC asks again", p.idle)
		}
	})
	resp, err := p.tr.RoundTrip(r.WithContext(ctx))
	quiet.Stop()
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = &quietBody{ReadCloser: resp.Body, quiet: quiet, idle: p.idle, cancel: cancel}
	return resp, nil
}

// quietBody: a response's body from the update server, whose reads run
// fetch's timer while they wait.
type quietBody struct {
	io.ReadCloser
	quiet  *time.Timer
	idle   time.Duration
	cancel context.CancelFunc
}

func (b *quietBody) Read(p []byte) (int, error) {
	b.quiet.Reset(b.idle)
	n, err := b.ReadCloser.Read(p)
	b.quiet.Stop()
	return n, err
}

func (b *quietBody) Close() error {
	b.quiet.Stop()
	b.cancel()
	return b.ReadCloser.Close()
}

// logTo has the requests ended for silence told in l.
func (p *installProxy) logTo(l *log.Logger) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.log = l
}

// ready buys a restricted bundle's first token, before RAUC starts.
func (p *installProxy) ready() error {
	if p.tokens == nil {
		return nil
	}
	_, err := p.tokens.get(context.Background())
	return err
}

// refused: the server would not give this phone the bundle's token.
func (p *installProxy) refused() bool {
	return p.tokens != nil && p.tokens.wasRefused()
}

// stop ends the downloads under way and refuses the next.
func (p *installProxy) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cut = true
	for c := range p.conns {
		_ = c.Close()
	}
}

func (p *installProxy) close() {
	_ = p.srv.Close()
	p.tr.CloseIdleConnections()
}
