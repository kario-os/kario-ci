package appreview

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// What the review sees of an app's network: every name it looks up,
// every connection it opens and every packet it sends out. In a network
// namespace of its own (netns_linux.go) the phone has only the loopback,
// every address is local, the resolver answers each name with an address
// of 198.18.0.0/15 that stands for it, and the recorder's listeners take
// the connections to them (and to any address) on the usual ports: so a
// connection names its destination by its address, its TLS server name or
// its HTTP Host. Unconfined, as only a developer asks for
// (Options.NoNamespace), the apps are given a proxy instead (https_proxy),
// which sees only those that use it.

// Contact is a name looked up, a connection opened or a packet sent.
type Contact struct {
	// At: milliseconds since the recording began.
	At int64 `json:"at_ms"`
	// Proto: dns, tls, http, tcp or udp.
	Proto string `json:"proto"`
	// Host is the name: the one looked up, the TLS server name, the HTTP
	// Host, the one the proxy was asked for, or the name the address
	// stands for.
	Host string `json:"host,omitempty"`
	// Addr is where it went (in a namespace, the address standing for
	// Host); Upstream the real address it was forwarded to.
	Addr     string `json:"addr,omitempty"`
	Upstream string `json:"upstream,omitempty"`
	// App and Device: whose process (an app's PHONE_APP_ID; empty, the
	// system's or not known), on which form factor; PID the process.
	App    string `json:"app,omitempty"`
	Device string `json:"device,omitempty"`
	PID    int    `json:"pid,omitempty"`
	// Out and In: the bytes each way (in sink mode, what came before the
	// recorder closed it).
	Out   int64  `json:"out,omitempty"`
	In    int64  `json:"in,omitempty"`
	Error string `json:"error,omitempty"`
}

// The network modes: sink records and answers nothing; forward also
// connects the app to the real destination (TCP only).
const (
	NetSink    = "sink"
	NetForward = "forward"
)

// maxContacts bounds what a review keeps.
const maxContacts = 4000

// recordPorts are the TCP ports the namespace's recorder listens on: the
// web's, the usual alternatives, MQTT, XMPP and the push services'.
var recordPorts = []uint16{80, 443, 8080, 8443, 1883, 8883, 5222, 5223, 5228}

// synthNet stands for the names the resolver answered (RFC 2544's
// benchmarking range, which no real destination uses).
var synthNet = netip.MustParsePrefix("198.18.0.0/15")

// owner says whose socket client is (talking to server): the process, its
// app and its form factor.
type owner func(client, server netip.AddrPort, udp bool) (pid int, app, device string)

// dialer connects to the real destination; nil: sink.
type dialer func(host string, port uint16) (net.Conn, string, error)

type recorder struct {
	start    time.Time
	owner    owner
	upstream dialer
	mu       sync.Mutex
	contacts []Contact
	dropped  int
	names    map[netip.Addr]string
	addrs    map[string]netip.Addr
	next     uint32
	// wg counts the connections being handled; wgMu orders each one's
	// Add before the Wait of a Contacts that comes as it is accepted (an
	// Add from zero must come before a Wait, and a listener's goroutine
	// may accept one more after it was closed).
	wgMu sync.Mutex
	wg   sync.WaitGroup
}

func newRecorder(o owner, up dialer) *recorder {
	if o == nil {
		o = func(netip.AddrPort, netip.AddrPort, bool) (int, string, string) { return 0, "", "" }
	}
	return &recorder{start: time.Now(), owner: o, upstream: up, names: map[netip.Addr]string{}, addrs: map[string]netip.Addr{}}
}

func (r *recorder) add(c Contact) {
	c.At = time.Since(r.start).Milliseconds()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.contacts) >= maxContacts {
		r.dropped++
		return
	}
	r.contacts = append(r.contacts, c)
}

// Contacts is what was recorded, and how many more were left out, once
// the connections accepted before it are done.
func (r *recorder) Contacts() ([]Contact, int) {
	r.wgMu.Lock()
	r.wg.Wait()
	r.wgMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Contact(nil), r.contacts...), r.dropped
}

// synthetic is the address standing for name.
func (r *recorder) synthetic(name string) netip.Addr {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.addrs[name]; ok {
		return a
	}
	r.next++
	base := synthNet.Addr().As4()
	n := binary.BigEndian.Uint32(base[:]) + r.next
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], n)
	a := netip.AddrFrom4(b)
	if !synthNet.Contains(a) {
		r.next = 0
		return r.addrs[name]
	}
	r.addrs[name], r.names[a] = a, name
	return a
}

func (r *recorder) nameOf(a netip.Addr) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.names[a.Unmap()]
}

// answer is the resolver's reply to a query from client: the address
// standing for each name asked for as A, nothing for the other types.
func (r *recorder) answer(q []byte, client, server netip.AddrPort, udp bool) []byte {
	var p dnsmessage.Parser
	h, err := p.Start(q)
	if err != nil {
		return nil
	}
	qs, err := p.AllQuestions()
	if err != nil || len(qs) == 0 {
		return nil
	}
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: h.ID, Response: true, Authoritative: true,
		RecursionDesired: h.RecursionDesired, RecursionAvailable: true})
	b.EnableCompression()
	_ = b.StartQuestions()
	for _, x := range qs {
		_ = b.Question(x)
	}
	_ = b.StartAnswers()
	pid, app, dev := r.owner(client, server, udp)
	for _, x := range qs {
		name := strings.TrimSuffix(strings.ToLower(x.Name.String()), ".")
		r.add(Contact{Proto: "dns", Host: name, Addr: server.String(), App: app, Device: dev, PID: pid})
		if x.Type == dnsmessage.TypeA && x.Class == dnsmessage.ClassINET {
			a := r.synthetic(name)
			if a.IsValid() {
				_ = b.AResource(dnsmessage.ResourceHeader{Name: x.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60},
					dnsmessage.AResource{A: a.As4()})
			}
		}
	}
	msg, err := b.Finish()
	if err != nil {
		return nil
	}
	return msg
}

// serveDNS answers on a UDP socket until it is closed.
func (r *recorder) serveDNS(pc net.PacketConn) {
	server := addrPort(pc.LocalAddr())
	buf := make([]byte, 4096)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			return
		}
		if msg := r.answer(buf[:n], addrPort(from), server, true); msg != nil {
			_, _ = pc.WriteTo(msg, from)
		}
	}
}

// serveDNSTCP answers queries over TCP until the listener is closed.
func (r *recorder) serveDNSTCP(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(5 * time.Second))
			var n uint16
			if binary.Read(c, binary.BigEndian, &n) != nil {
				return
			}
			q := make([]byte, n)
			if _, err := io.ReadFull(c, q); err != nil {
				return
			}
			if msg := r.answer(q, addrPort(c.RemoteAddr()), addrPort(c.LocalAddr()), false); msg != nil {
				_ = binary.Write(c, binary.BigEndian, uint16(len(msg)))
				_, _ = c.Write(msg)
			}
		}()
	}
}

// serveTCP takes the connections a listener of the namespace gets: their
// destination is the address they were made to.
func (r *recorder) serveTCP(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		r.track(func() { r.relay(c, addrPort(c.LocalAddr()), "", nil) })
	}
}

// track handles a connection (f) on a goroutine of its own, which
// Contacts waits for.
func (r *recorder) track(f func()) {
	r.wgMu.Lock()
	r.wg.Add(1)
	r.wgMu.Unlock()
	go func() {
		defer r.wg.Done()
		f()
	}()
}

// relay records a connection to dst (host: the name it was asked for, if
// any) and, forwarding, joins it to the real destination; head is what
// was read of it already.
func (r *recorder) relay(c net.Conn, dst netip.AddrPort, host string, head []byte) {
	defer c.Close()
	client := addrPort(c.RemoteAddr())
	pid, app, dev := r.owner(client, dst, false)
	if head == nil {
		head = readHead(c)
	}
	proto, named := sniff(head)
	if host == "" {
		host = named
	}
	addr := net.JoinHostPort(host, strconv.Itoa(int(dst.Port())))
	if dst.Addr().IsValid() {
		addr = dst.String()
		if host == "" {
			host = r.nameOf(dst.Addr())
		}
	}
	ct := Contact{Proto: proto, Host: host, Addr: addr, App: app, Device: dev, PID: pid, Out: int64(len(head))}
	if r.upstream == nil {
		r.add(ct)
		return
	}
	target := host
	if !hostName(target) {
		target = dst.Addr().String()
	}
	up, real, err := r.upstream(target, dst.Port())
	ct.Upstream = real
	if err != nil {
		ct.Error = err.Error()
		r.add(ct)
		return
	}
	defer up.Close()
	if _, err := up.Write(head); err != nil {
		ct.Error = err.Error()
		r.add(ct)
		return
	}
	ct.Out, ct.In = pipe(c, up)
	ct.Out += int64(len(head))
	r.add(ct)
}

// readHead is the start of what a client sends: a TLS ClientHello whole,
// or an HTTP request's headers, up to 16 KB or 3 s.
func readHead(c net.Conn) []byte {
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	defer c.SetReadDeadline(time.Time{})
	buf := make([]byte, 0, 16<<10)
	for len(buf) < cap(buf) {
		n, err := c.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if err != nil || headDone(buf) {
			break
		}
	}
	return buf
}

func headDone(b []byte) bool {
	if len(b) >= 5 && b[0] == 0x16 {
		return len(b) >= 5+int(binary.BigEndian.Uint16(b[3:5]))
	}
	return bytes.Contains(b, []byte("\r\n\r\n")) || len(b) > 0 && !httpStart(b)
}

func httpStart(b []byte) bool {
	for _, m := range []string{"GET ", "POST ", "PUT ", "HEAD ", "DELETE ", "PATCH ", "OPTIONS ", "CONNECT "} {
		if bytes.HasPrefix(b, []byte(m)) || len(b) < len(m) && bytes.HasPrefix([]byte(m), b) {
			return true
		}
	}
	return false
}

// sniff tells the protocol and the name a connection's first bytes give
// (none that is not a host name).
func sniff(b []byte) (proto, host string) {
	if name, ok := serverName(b); ok {
		if !hostName(name) {
			name = ""
		}
		return "tls", name
	}
	if httpStart(b) {
		return "http", httpHost(b)
	}
	return "tcp", ""
}

// serverName is the server name (SNI) of a TLS ClientHello; ok: b is one.
func serverName(b []byte) (string, bool) {
	if len(b) < 9 || b[0] != 0x16 || b[5] != 1 {
		return "", false
	}
	b = b[9:]
	skip := func(n int) bool {
		if len(b) < n {
			return false
		}
		b = b[n:]
		return true
	}
	vec := func(size int) bool {
		if len(b) < size {
			return false
		}
		n := 0
		for _, c := range b[:size] {
			n = n<<8 | int(c)
		}
		return skip(size) && skip(n)
	}
	if !skip(2+32) || !vec(1) || !vec(2) || !vec(1) || len(b) < 2 {
		return "", true
	}
	ext := b[2:min(len(b), 2+int(binary.BigEndian.Uint16(b)))]
	for len(ext) >= 4 {
		typ, n := binary.BigEndian.Uint16(ext), int(binary.BigEndian.Uint16(ext[2:]))
		if len(ext) < 4+n {
			break
		}
		data := ext[4 : 4+n]
		ext = ext[4+n:]
		if typ != 0 || len(data) < 2 {
			continue
		}
		list := data[2:]
		for len(list) >= 3 {
			kind, l := list[0], int(binary.BigEndian.Uint16(list[1:]))
			if len(list) < 3+l {
				break
			}
			if kind == 0 {
				return strings.ToLower(string(list[3 : 3+l])), true
			}
			list = list[3+l:]
		}
	}
	return "", true
}

// pipe copies both ways until both are done: the bytes from a to b, and
// back.
func pipe(a, b net.Conn) (out, in int64) {
	done := make(chan int64, 1)
	go func() {
		n, _ := io.Copy(a, b)
		if cw, ok := a.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		done <- n
	}()
	out, _ = io.Copy(b, a)
	if cw, ok := b.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
	return out, <-done
}

func addrPort(a net.Addr) netip.AddrPort {
	var ap netip.AddrPort
	switch a := a.(type) {
	case *net.TCPAddr:
		ap = a.AddrPort()
	case *net.UDPAddr:
		ap = a.AddrPort()
	}
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
}

// serveProxy is the proxy apps are given without a namespace: CONNECT
// and plain HTTP requests in absolute form.
func (r *recorder) serveProxy(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		r.track(func() { r.proxy(c) })
	}
}

func (r *recorder) proxy(c net.Conn) {
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	br := bufio.NewReader(c)
	line, err := br.ReadString('\n')
	if err != nil {
		c.Close()
		return
	}
	method, target, _ := strings.Cut(strings.TrimSpace(line), " ")
	target, _, _ = strings.Cut(target, " ")
	var hdr bytes.Buffer
	for {
		l, err := br.ReadString('\n')
		if err != nil {
			c.Close()
			return
		}
		if l == "\r\n" || l == "\n" {
			break
		}
		hdr.WriteString(l)
	}
	_ = c.SetReadDeadline(time.Time{})
	bc := &bufConn{Conn: c, r: br}
	if method == "CONNECT" {
		host, port := splitHostPort(target, 443)
		if !hostName(host) {
			_, _ = io.WriteString(c, "HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n")
			c.Close()
			return
		}
		_, _ = io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
		r.relay(bc, netip.AddrPortFrom(netip.Addr{}, port), host, readHead(bc))
		return
	}
	rest, ok := strings.CutPrefix(target, "http://")
	hostport, path, _ := strings.Cut(rest, "/")
	host, port := splitHostPort(hostport, 80)
	if !ok || !hostName(host) {
		_, _ = io.WriteString(c, "HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n")
		c.Close()
		return
	}
	head := []byte(method + " /" + path + " HTTP/1.1\r\n" + hdr.String() + "\r\n")
	if r.upstream == nil {
		pid, app, dev := r.owner(addrPort(c.RemoteAddr()), addrPort(c.LocalAddr()), false)
		r.add(Contact{Proto: "http", Host: host, Addr: net.JoinHostPort(host, strconv.Itoa(int(port))), App: app, Device: dev, PID: pid, Out: int64(len(head))})
		_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		c.Close()
		return
	}
	r.relay(bc, netip.AddrPortFrom(netip.Addr{}, port), host, head)
}

func splitHostPort(s string, def uint16) (string, uint16) {
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		return strings.ToLower(strings.Trim(s, "[]")), def
	}
	p, err := strconv.Atoi(port)
	if err != nil || p <= 0 || p > 65535 {
		return strings.ToLower(host), def
	}
	return strings.ToLower(host), uint16(p)
}

// bufConn reads what its reader buffered first.
type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufConn) Read(p []byte) (int, error) { return b.r.Read(p) }

// netDial is forward mode's dialer: the real destination, its address
// as connected, never one that is not public (dialPublic).
func netDial(host string, port uint16) (net.Conn, string, error) {
	if !hostName(host) {
		return nil, "", fmt.Errorf("%q: not a host name", host)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := (&net.Dialer{Control: dialPublic}).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
	if err != nil {
		return nil, "", err
	}
	return c, c.RemoteAddr().String(), nil
}
