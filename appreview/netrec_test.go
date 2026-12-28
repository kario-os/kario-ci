package appreview

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// The resolver answers each name's A with the same address of
// 198.18.0.0/15, a name of its own for each, and nothing for AAAA; each
// question is recorded with whose it was.
func TestResolver(t *testing.T) {
	r := newRecorder(func(client, _ netip.AddrPort, udp bool) (int, string, string) {
		if !udp || client.Port() != 5353 {
			t.Errorf("owner asked for %v udp %v", client, udp)
		}
		return 42, "com.example.app", "bar-t9"
	}, nil)
	ask := func(name string, typ dnsmessage.Type) []dnsmessage.Resource {
		t.Helper()
		b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 7, RecursionDesired: true})
		_ = b.StartQuestions()
		_ = b.Question(dnsmessage.Question{Name: dnsmessage.MustNewName(name), Type: typ, Class: dnsmessage.ClassINET})
		q, _ := b.Finish()
		raw := r.answer(q, netip.MustParseAddrPort("127.0.0.1:5353"), netip.MustParseAddrPort("127.0.0.53:53"), true)
		var m dnsmessage.Message
		if err := m.Unpack(raw); err != nil || m.ID != 7 || !m.Response {
			t.Fatalf("%s: %v %+v", name, err, m.Header)
		}
		return m.Answers
	}
	a1 := ask("Ads.Example.NET.", dnsmessage.TypeA)
	a2 := ask("ads.example.net.", dnsmessage.TypeA)
	b := ask("api.example.com.", dnsmessage.TypeA)
	if len(a1) != 1 || len(a2) != 1 || len(b) != 1 {
		t.Fatalf("answers: %v %v %v", a1, a2, b)
	}
	ip := func(rr dnsmessage.Resource) netip.Addr { return netip.AddrFrom4(rr.Body.(*dnsmessage.AResource).A) }
	if ip(a1[0]) != ip(a2[0]) || ip(a1[0]) == ip(b[0]) || !synthNet.Contains(ip(a1[0])) || r.nameOf(ip(b[0])) != "api.example.com" {
		t.Fatalf("addresses: %v %v %v", ip(a1[0]), ip(a2[0]), ip(b[0]))
	}
	if aaaa := ask("ads.example.net.", dnsmessage.TypeAAAA); len(aaaa) != 0 {
		t.Fatalf("AAAA: %v", aaaa)
	}
	got, _ := r.Contacts()
	if len(got) != 4 || got[0].Host != "ads.example.net" || got[0].Proto != "dns" || got[0].App != "com.example.app" || got[0].PID != 42 || got[0].Device != "bar-t9" {
		t.Fatalf("contacts: %+v", got)
	}
	if r.answer([]byte("junk"), netip.AddrPort{}, netip.AddrPort{}, true) != nil {
		t.Fatal("answered junk")
	}
}

// A connection names its destination by its TLS server name or its HTTP
// Host, else by the name its address stands for; sink mode records and
// closes, forward mode joins it to the destination and counts the bytes.
func TestRecorderRelay(t *testing.T) {
	r := newRecorder(nil, nil)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go r.serveTCP(l)
	c, _ := net.Dial("tcp", l.Addr().String())
	tc := tls.Client(c, &tls.Config{ServerName: "tracker.example.org", InsecureSkipVerify: true})
	_ = tc.SetDeadline(time.Now().Add(5 * time.Second))
	if err := tc.Handshake(); err == nil {
		t.Fatal("a handshake in sink mode")
	}
	tc.Close()
	c, _ = net.Dial("tcp", l.Addr().String())
	_, _ = io.WriteString(c, "POST /collect HTTP/1.1\r\nHost: Metrics.Example.com:8080\r\nContent-Length: 2\r\n\r\n{}")
	_, _ = io.ReadAll(c)
	c.Close()
	c, _ = net.Dial("tcp", l.Addr().String())
	_, _ = c.Write([]byte{0, 1, 2, 3})
	_, _ = io.ReadAll(c)
	c.Close()
	got, _ := r.Contacts()
	if len(got) != 3 {
		t.Fatalf("contacts: %+v", got)
	}
	byProto := map[string]Contact{}
	for _, c := range got {
		byProto[c.Proto] = c
	}
	if c := byProto["tls"]; c.Host != "tracker.example.org" || c.Out == 0 || c.Addr != l.Addr().String() {
		t.Errorf("tls: %+v", c)
	}
	if c := byProto["http"]; c.Host != "metrics.example.com" {
		t.Errorf("http: %+v", c)
	}
	if c := byProto["tcp"]; c.Host != "" || c.Out != 4 {
		t.Errorf("tcp: %+v", c)
	}

	// Forward: through to a server, both ways counted.
	echo, _ := net.Listen("tcp", "127.0.0.1:0")
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, 1024)
				n, _ := c.Read(buf)
				_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 5\r\nConnection: close\r\n\r\nhello")
				_ = n
			}()
		}
	}()
	var dialed string
	fw := newRecorder(nil, func(host string, port uint16) (net.Conn, string, error) {
		dialed = net.JoinHostPort(host, strconv.Itoa(int(port)))
		c, err := net.Dial("tcp", echo.Addr().String())
		if err != nil {
			return nil, "", err
		}
		return c, c.RemoteAddr().String(), nil
	})
	l2, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l2.Close()
	go fw.serveTCP(l2)
	res, err := (&http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}).Get("http://" + l2.Addr().String() + "/x")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	got, _ = fw.Contacts()
	if string(body) != "hello" || len(got) != 1 || got[0].In == 0 || got[0].Out == 0 || got[0].Upstream != echo.Addr().String() ||
		!strings.HasPrefix(dialed, "127.0.0.1:") {
		t.Fatalf("forward: %q %+v dialed %s", body, got, dialed)
	}
}

// Forward mode connects only to public addresses, checked on the address
// dialled once the name is resolved: not this host's loopback, its
// private networks, its link-local addresses nor the cloud's metadata
// service, and it says so at once. Before, it dialled whatever the app
// named.
func TestNetDialRefusesTheHost(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := uint16(l.Addr().(*net.TCPAddr).Port)
	port6 := uint16(9)
	if l6, err := net.Listen("tcp", "[::1]:0"); err == nil {
		defer l6.Close()
		port6 = uint16(l6.Addr().(*net.TCPAddr).Port)
	}
	for _, tc := range []struct {
		host string
		port uint16
	}{{"127.0.0.1", port}, {"localhost", port}, {"10.0.0.1", 80}, {"169.254.169.254", 80}, {"::1", port6}} {
		start := time.Now()
		c, _, err := netDial(tc.host, tc.port)
		if err == nil {
			c.Close()
			t.Errorf("%s port %d: connected", tc.host, tc.port)
			continue
		}
		if !strings.Contains(err.Error(), "not a public address") || time.Since(start) > 2*time.Second {
			t.Errorf("%s port %d: %v after %v", tc.host, tc.port, err, time.Since(start))
		}
	}
}

// A Host with a bare line feed names no destination: the runner's line
// to its helper (forward mode) is "host port\n", which it would split
// into a second request. Before, only CRLF ended a header.
func TestSniffBareLineFeed(t *testing.T) {
	head := "GET / HTTP/1.1\r\nHost: evil.example\n127.0.0.1 22\r\n\r\n"
	if proto, host := sniff([]byte(head)); proto != "http" || host != "" {
		t.Errorf("%q: %s %q", head, proto, host)
	}
	r := newRecorder(nil, func(host string, port uint16) (net.Conn, string, error) {
		if strings.ContainsAny(host, "\r\n ") {
			t.Errorf("the dialer was asked for %q", host)
		}
		return nil, "", io.EOF
	})
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go r.serveTCP(l)
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(c, head)
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.ReadAll(c)
	c.Close()
	got, _ := r.Contacts()
	if len(got) != 1 || strings.ContainsAny(got[0].Host, "\r\n ") {
		t.Errorf("contacts: %+v", got)
	}
}

// The review reads the contacts while connections still come (an app's
// late one, a listener's last accept as it closes): Contacts waits for
// those accepted before it, and every connection is recorded. Before, a
// connection's start was not ordered with Contacts' wait for it (the race
// detector, 2026-12-14).
func TestContactsWhileConnecting(t *testing.T) {
	r := newRecorder(nil, nil)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go r.serveTCP(l)
	const n = 100
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < n; i++ {
			c, err := net.Dial("tcp", l.Addr().String())
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = c.Write([]byte{0, 1, 2, 3})
			_, _ = io.ReadAll(c)
			c.Close()
		}
	}()
	seen := 0
	for connecting := true; connecting; {
		select {
		case <-done:
			connecting = false
		default:
		}
		got, _ := r.Contacts()
		if len(got) < seen {
			t.Fatalf("%d contacts after %d", len(got), seen)
		}
		seen = len(got)
	}
	if got, _ := r.Contacts(); len(got) != n {
		t.Fatalf("%d contacts for %d connections", len(got), n)
	}
}

// Without a namespace the apps are given a proxy: it records what CONNECT
// and a plain request name, and refuses them in sink mode.
func TestProxy(t *testing.T) {
	r := newRecorder(nil, nil)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go r.serveProxy(l)
	proxy, _ := url.Parse("http://" + l.Addr().String())
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy), TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, Timeout: 5 * time.Second}
	if _, err := client.Get("https://ads.example.net/get_ads"); err == nil {
		t.Fatal("CONNECT went through in sink mode")
	}
	if res, err := client.Get("http://plain.example.org:8080/p"); err != nil || res.StatusCode != 502 {
		t.Fatalf("plain: %v %v", res, err)
	}
	got, _ := r.Contacts()
	if len(got) != 2 {
		t.Fatalf("contacts: %+v", got)
	}
	hosts := map[string]Contact{}
	for _, c := range got {
		hosts[c.Host] = c
	}
	if c := hosts["ads.example.net"]; c.Proto != "tls" || c.Addr != "ads.example.net:443" {
		t.Errorf("CONNECT: %+v", c)
	}
	if c := hosts["plain.example.org"]; c.Proto != "http" || c.Addr != "plain.example.org:8080" {
		t.Errorf("plain: %+v", c)
	}
}

// The owner of a socket is found through /proc: here, this process.
func TestProcOwner(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	pid, _, _ := procOwner(addrPort(c.LocalAddr()), addrPort(l.Addr()), false)
	if pid != os.Getpid() {
		t.Fatalf("owner %d, this process %d", pid, os.Getpid())
	}
	u, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	if pid, _, _ := procOwner(addrPort(u.LocalAddr()), netip.AddrPort{}, true); pid != os.Getpid() {
		t.Fatalf("UDP owner %d", pid)
	}
}

// What the packet socket sees: TCP to ports no listener takes and UDP but
// to the resolver, beyond the loopback.
func TestPacketContact(t *testing.T) {
	ip4 := func(proto byte, dst [4]byte, dport uint16) []byte {
		p := make([]byte, 28)
		p[0], p[9] = 0x45, proto
		copy(p[12:], []byte{198, 18, 0, 9})
		copy(p[16:], dst[:])
		p[20], p[21], p[22], p[23] = 0x9c, 0x40, byte(dport>>8), byte(dport)
		return p
	}
	listening := map[uint16]bool{443: true}
	for _, tc := range []struct {
		p    []byte
		want string
	}{
		{ip4(6, [4]byte{198, 18, 0, 5}, 9000), "tcp 198.18.0.5:9000"},
		{ip4(6, [4]byte{198, 18, 0, 5}, 443), ""},
		{ip4(17, [4]byte{203, 0, 113, 7}, 443), "udp 203.0.113.7:443"},
		{ip4(17, [4]byte{127, 0, 0, 53}, 9), ""},
		{ip4(17, [4]byte{10, 0, 0, 1}, 53), ""},
		{ip4(1, [4]byte{10, 0, 0, 1}, 0), ""},
		{[]byte{0x45, 0}, ""},
	} {
		c, src, _, ok := packetContact(tc.p, listening)
		got := ""
		if ok {
			got = c.Proto + " " + c.Addr
			if src.String() != "198.18.0.9:40000" {
				t.Errorf("source %v", src)
			}
		}
		if got != tc.want {
			t.Errorf("%v: %q, want %q", tc.p, got, tc.want)
		}
	}
}
