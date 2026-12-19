package shell

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	be "encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/ui"
	"golang.org/x/sys/unix"
)

// fetchSink is the selftest's server for an app's own fetch and WebSocket:
// on the device's loopback, which an app with the "net" permission
// reaches, it keeps "METHOD PATH BODY" of each request and answers "ok",
// except on the paths examples/netcheck checks:
//
//	/stream       128 KB, a second's pause, 128 KB more, in chunks of 32 KB
//	/hold         no answer; "METHOD /hold gone" is kept once the client goes away
//	/held         "true" once a /hold is held (waiting up to holdWait), else "false"
//	/cookie/set   sets sid=netcheck (for the session) and keep=1 (for an hour)
//	/cookie/get   the request's cookies, sorted by name ("" for none)
//	/ws           a WebSocket that echoes each unfragmented message, keeping "WS /ws TEXT"
//
// The same server answers https on another port (secure, which keeps its
// own requests), with a certificate from an authority of its own (ca, PEM)
// that only fetch-trust makes the system trust.
type fetchSink struct {
	url    string
	mu     sync.Mutex
	got    []string
	holds  int
	secure *fetchSink
	ca     []byte
}

// holdWait bounds /held's wait for a /hold, whose connection and TLS
// handshake take their time on a busy emulator.
const holdWait = 10 * time.Second

func (s *fetchSink) keep(line string) {
	s.mu.Lock()
	s.got = append(s.got, line)
	s.mu.Unlock()
}

// hold counts a /hold held (1) or let go (-1).
func (s *fetchSink) hold(n int) {
	s.mu.Lock()
	s.holds += n
	s.mu.Unlock()
}

// held: a /hold is held, or comes before d has passed while req waits.
func (s *fetchSink) held(req *http.Request, d time.Duration) bool {
	end := time.Now().Add(d)
	for {
		s.mu.Lock()
		n := s.holds
		s.mu.Unlock()
		switch {
		case n > 0:
			return true
		case time.Now().After(end), req.Context().Err() != nil:
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (s *fetchSink) seen(prefix, text string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.got {
		if strings.HasPrefix(g, prefix) && strings.Contains(g, text) {
			return true
		}
	}
	return false
}

// fetchServe is the step fetch-server <host:port> (port 0: a free one, as
// selftests running at once on one machine need; fill's {fetch} is its
// URL, {fetch-https} the https one's on a free port of the same host); a
// second one on the same run keeps the first server.
func (r *Runner) fetchServe(arg string) error {
	if r.fetch != nil {
		return nil
	}
	ln, err := net.Listen("tcp", strings.TrimSpace(arg))
	if err != nil {
		return err
	}
	host, _, _ := net.SplitHostPort(ln.Addr().String())
	sln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		ln.Close()
		return err
	}
	cert, ca, err := fetchCerts(host)
	if err != nil {
		ln.Close()
		sln.Close()
		return err
	}
	sink := &fetchSink{url: "http://" + ln.Addr().String(), ca: ca, secure: &fetchSink{url: "https://" + sln.Addr().String()}}
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(sink.serve)}
	go func() { _ = srv.Serve(ln) }()
	// HTTP/1.1 only (a TLSNextProto that is not nil): /ws takes the
	// connection over, which HTTP/2 does not allow.
	ssrv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(sink.secure.serve),
		TLSConfig:    &tls.Config{Certificates: []tls.Certificate{cert}},
		TLSNextProto: map[string]func(*http.Server, *tls.Conn, http.Handler){}}
	go func() { _ = ssrv.ServeTLS(sln, "", "") }()
	r.fetch = sink
	return nil
}

// fetchCerts is an authority for the fetch server (as PEM) and the
// server's certificate from it for host, an address.
func fetchCerts(host string) (tls.Certificate, []byte, error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	now := time.Now()
	caTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Kario selftest fetch CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	ca, _ := x509.ParseCertificate(caDER)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: host},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour), IPAddresses: []net.IP{net.ParseIP(host)},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), nil
}

// fetchTrust is what fetch-trust on added to the system's CA bundle: the
// bundle and its size before.
type fetchTrust struct {
	bundle string
	size   int64
}

// caBundle is the system's CA bundle fetch-trust adds to: libcurl's (an
// app's fetch and WebSocket under kario-jsrt), as the web view's.
var caBundle = systemCAs

// fetchTrustStep is the step fetch-trust on|off. on adds fetch-server's
// authority to the system's CA bundle, as if the image had it (the Shell
// must be root, on a phone of the selftest's: it changes /etc); off, and
// the end of a case that left it on, cuts the bundle back to its size.
func (r *Runner) fetchTrustStep(arg string) error {
	switch strings.TrimSpace(arg) {
	case "on":
		if r.fetch == nil {
			return errors.New("fetch-trust before fetch-server")
		}
		if r.trusted != nil {
			return errors.New("fetch-trust is on already")
		}
		t, err := fetchTrustOn(caBundle, r.fetch.ca)
		if err != nil {
			return err
		}
		r.trusted = t
	case "off":
		if t := r.trusted; t != nil {
			r.trusted = nil
			return t.off()
		}
	default:
		return errors.New("usage: fetch-trust on|off")
	}
	return nil
}

func fetchTrustOn(bundle string, ca []byte) (*fetchTrust, error) {
	f, err := os.OpenFile(bundle, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return nil, fmt.Errorf("the system's CA bundle (ca-certificates): %w", err)
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	t := &fetchTrust{bundle: bundle, size: st.Size()}
	_, err = f.Write(ca)
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, errors.Join(err, t.off())
	}
	return t, nil
}

func (t *fetchTrust) off() error { return os.Truncate(t.bundle, t.size) }

// rootWritable: the root file system takes writes (a single-root image's;
// an A/B phone mounts it read-only), as fetch-trust needs.
func rootWritable() bool { return unix.Access("/etc", unix.W_OK) == nil }

// fetchTrustEnd puts back what a case left on.
func (r *Runner) fetchTrustEnd() {
	if t := r.trusted; t != nil {
		r.trusted = nil
		fmt.Fprintf(r.Out, "  fetch-trust: put back at the end of the case: %v\n", t.off())
	}
}

func (s *fetchSink) serve(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(req.Body, 1<<20))
	s.keep(req.Method + " " + req.URL.Path + " " + string(body))
	switch req.URL.Path {
	case "/stream":
		rc := http.NewResponseController(w)
		chunk := bytes.Repeat([]byte("s"), 32<<10)
		for i := 0; i < 8; i++ {
			if i == 4 {
				time.Sleep(time.Second)
			}
			if _, err := w.Write(chunk); err != nil || rc.Flush() != nil {
				return
			}
		}
	case "/hold":
		s.hold(1)
		defer s.hold(-1)
		select {
		case <-req.Context().Done():
			s.keep(req.Method + " /hold gone")
		case <-time.After(time.Minute):
		}
	case "/held":
		_, _ = io.WriteString(w, strconv.FormatBool(s.held(req, holdWait)))
	case "/cookie/set":
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "netcheck", Path: "/"})
		http.SetCookie(w, &http.Cookie{Name: "keep", Value: "1", Path: "/", MaxAge: 3600})
		_, _ = io.WriteString(w, "set")
	case "/cookie/get":
		var sent []string
		for _, c := range req.Cookies() {
			sent = append(sent, c.Name+"="+c.Value)
		}
		sort.Strings(sent)
		_, _ = io.WriteString(w, strings.Join(sent, "; "))
	case "/ws":
		s.echo(w, req)
	default:
		_, _ = io.WriteString(w, "ok")
	}
}

// echo is a WebSocket server (RFC 6455) as far as the check needs one: it
// echoes text and binary messages, answers a ping with a pong and a close
// with a close.
func (s *fetchSink) echo(w http.ResponseWriter, req *http.Request) {
	key := req.Header.Get("Sec-WebSocket-Key")
	if !strings.EqualFold(req.Header.Get("Upgrade"), "websocket") || key == "" {
		http.Error(w, "not a WebSocket handshake", http.StatusBadRequest)
		return
	}
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Minute))
	_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + wsAccept(key) + "\r\n\r\n")
	if rw.Flush() != nil {
		return
	}
	for {
		op, p, err := readWSFrame(rw.Reader)
		if err != nil {
			return
		}
		switch op {
		case 1, 2:
			s.keep("WS " + req.URL.Path + " " + string(p))
			err = writeWSFrame(rw.Writer, op, p)
		case 8:
			_ = writeWSFrame(rw.Writer, 8, p)
			return
		case 9:
			err = writeWSFrame(rw.Writer, 10, p)
		}
		if err != nil {
			return
		}
	}
}

// wsAccept is the server's Sec-WebSocket-Accept for the client's key.
func wsAccept(key string) string {
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// readWSFrame reads one frame from the client, which masks every frame,
// and unmasks it; at most 1 MB.
func readWSFrame(r *bufio.Reader) (byte, []byte, error) {
	var h [2]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}
	if h[1]&0x80 == 0 {
		return 0, nil, errors.New("an unmasked frame from the client")
	}
	n := uint64(h[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return 0, nil, err
		}
		n = uint64(be.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return 0, nil, err
		}
		n = be.BigEndian.Uint64(b[:])
	}
	if n > 1<<20 {
		return 0, nil, fmt.Errorf("a frame of %d bytes", n)
	}
	var mask [4]byte
	if _, err := io.ReadFull(r, mask[:]); err != nil {
		return 0, nil, err
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(r, p); err != nil {
		return 0, nil, err
	}
	for i := range p {
		p[i] ^= mask[i&3]
	}
	return h[0] & 0x0f, p, nil
}

// writeWSFrame writes one whole frame, unmasked, as a server does.
func writeWSFrame(w *bufio.Writer, op byte, p []byte) error {
	b := []byte{0x80 | op}
	switch n := len(p); {
	case n < 126:
		b = append(b, byte(n))
	case n < 1<<16:
		b = be.BigEndian.AppendUint16(append(b, 126), uint16(n))
	default:
		b = be.BigEndian.AppendUint64(append(b, 127), uint64(n))
	}
	if _, err := w.Write(append(b, p...)); err != nil {
		return err
	}
	return w.Flush()
}

// tlsServe is the step tls-server <host:port> (port 0: a free one; fill's
// {tls} is its URL): an https server on the phone's loopback that answers
// "ok" with a certificate that signs itself, so no authority the phone
// trusts, for a web view's certificate error; a second one on the same run
// keeps the first server.
func (r *Runner) tlsServe(arg string) error {
	if r.tlsURL != "" {
		return nil
	}
	ln, err := net.Listen("tcp", strings.TrimSpace(arg))
	if err != nil {
		return err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		ln.Close()
		return err
	}
	host, _, _ := net.SplitHostPort(ln.Addr().String())
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Kario selftest"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), IPAddresses: []net.IP{net.ParseIP(host)},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		ln.Close()
		return err
	}
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}},
		Handler:   http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })}
	go func() { _ = srv.ServeTLS(ln, "", "") }()
	r.tlsURL = "https://" + ln.Addr().String()
	return nil
}

// fillText is fill's text with {chat}, {chat-port}, {fetch}, {fetch-https},
// {tls} and {keepalive} put in.
func (r *Runner) fillText(arg string) string {
	chat := strings.TrimSuffix(r.C.appEnvValue(ui.EnvChatServer), "/")
	arg = strings.ReplaceAll(arg, "{chat}", chat)
	if u, err := url.Parse(chat); err == nil {
		arg = strings.ReplaceAll(arg, "{chat-port}", u.Port())
	}
	if r.fetch != nil {
		arg = strings.ReplaceAll(arg, "{fetch}", r.fetch.url)
		arg = strings.ReplaceAll(arg, "{fetch-https}", r.fetch.secure.url)
	}
	if r.tlsURL != "" {
		arg = strings.ReplaceAll(arg, "{tls}", r.tlsURL)
	}
	if r.keep != nil {
		arg = strings.ReplaceAll(arg, "{keepalive}", r.keep.addr())
	}
	return arg
}

// permArgs splits the steps perm-state's and perm-set's arguments, filled
// (fillText): the grant's key, which may have spaces (a web page's), the
// permission, the state and the wait in ms that may follow it.
func (r *Runner) permArgs(arg string) (key, perm, state string, ms int, ok bool) {
	f, ms := strings.Fields(r.fillText(arg)), 5000
	if n := len(f); n > 3 {
		if v, err := strconv.Atoi(f[n-1]); err == nil {
			f, ms = f[:n-1], v
		}
	}
	n := len(f)
	if n < 3 {
		return "", "", "", 0, false
	}
	return strings.Join(f[:n-2], " "), f[n-2], f[n-1], ms, true
}

// fetchGot is the step fetch-got [https] <METHOD> <path> <text> [ms]: the
// server (with https: the https one) got such a request with text in its
// body.
func (r *Runner) fetchGot(arg string) error {
	if r.fetch == nil {
		return errors.New("fetch-got before fetch-server")
	}
	rest, ms := lastNum(arg, 8000)
	f := strings.Fields(rest)
	sink := r.fetch
	if len(f) > 0 && f[0] == "https" {
		sink, f = sink.secure, f[1:]
	}
	if len(f) < 3 {
		return errors.New("usage: fetch-got [https] <METHOD> <path> <text> [ms]")
	}
	prefix, text := f[0]+" "+f[1]+" ", strings.Join(f[2:], " ")
	if _, ok := r.waitFor(func(string) bool { return sink.seen(prefix, text) }, ms); !ok {
		sink.mu.Lock()
		defer sink.mu.Unlock()
		return fmt.Errorf("no %s%s… on %s; it got %q", prefix, text, sink.url, sink.got)
	}
	return nil
}
