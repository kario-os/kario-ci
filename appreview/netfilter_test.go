package appreview

import (
	"net/netip"
	"strings"
	"testing"
)

// Forward mode connects to public unicast addresses only, whatever their
// form: not the special-purpose ranges, nor IPv4's in IPv6's mapped,
// NAT64 and 6to4 forms.
func TestPublic(t *testing.T) {
	for _, tc := range []struct {
		addr string
		ok   bool
	}{
		{"8.8.8.8", true}, {"1.1.1.1", true}, {"::ffff:8.8.8.8", true}, {"2606:4700:4700::1111", true}, {"2001:4860:4860::8888", true},
		{"0.0.0.0", false}, {"0.1.2.3", false}, {"127.0.0.1", false}, {"127.1.2.3", false}, {"10.0.0.1", false},
		{"172.16.0.1", false}, {"172.31.255.255", false}, {"192.168.1.1", false}, {"100.64.0.1", false}, {"100.127.255.254", false},
		{"169.254.169.254", false}, {"169.254.0.23", false}, {"192.0.0.170", false}, {"192.0.2.1", false}, {"192.88.99.1", false},
		{"198.18.0.1", false}, {"198.51.100.1", false}, {"203.0.113.1", false}, {"224.0.0.1", false}, {"239.255.255.250", false},
		{"240.0.0.1", false}, {"255.255.255.255", false},
		{"::", false}, {"::1", false}, {"::127.0.0.1", false}, {"::ffff:127.0.0.1", false}, {"::ffff:10.0.0.1", false},
		{"::ffff:169.254.169.254", false}, {"64:ff9b::7f00:1", false}, {"64:ff9b::808:808", false}, {"2002:7f00:1::1", false},
		{"2001::1", false}, {"2001:db8::1", false}, {"100::1", false}, {"3fff::1", false}, {"5f00::1", false}, {"4000::1", false},
		{"fc00::1", false}, {"fd00:ec2::254", false}, {"fe80::1", false}, {"fe80::1%eth0", false}, {"fec0::1", false}, {"ff02::1", false},
	} {
		if got := public(netip.MustParseAddr(tc.addr)); got != tc.ok {
			t.Errorf("%s: public %v, want %v", tc.addr, got, tc.ok)
		}
	}
	if public(netip.Addr{}) {
		t.Error("the zero address is public")
	}
	if err := dialPublic("tcp", "[::ffff:127.0.0.1]:80", nil); err == nil || !strings.Contains(err.Error(), errNotPublic.Error()) {
		t.Errorf("dialPublic: %v", err)
	}
	if err := dialPublic("tcp", "93.184.215.14:443", nil); err != nil {
		t.Errorf("dialPublic of a public address: %v", err)
	}
}

// A destination's name is an IP address or a DNS name: nothing that would
// split the runner's line, carry a port or a zone, or not be a name.
func TestHostName(t *testing.T) {
	for _, tc := range []struct {
		h  string
		ok bool
	}{
		{"example.com", true}, {"A-B.Example", true}, {"_dmarc.example.com", true}, {"xn--fiqs8s.example", true}, {"localhost", true},
		{"10.0.0.1", true}, {"::1", true}, {strings.Repeat("a", 63) + ".example", true},
		{"", false}, {"a b", false}, {"evil.example\n127.0.0.1 22", false}, {"a\r", false}, {"a\x00", false}, {"-a.example", false},
		{"a-.example", false}, {"a..b", false}, {".a", false}, {"example.com.", false}, {strings.Repeat("a", 64) + ".example", false},
		{strings.Repeat("a.", 127) + "a", false}, {"fe80::1%eth0", false}, {"a/b", false}, {"a:80", false}, {"user@a", false},
		{"[::1]", false}, {"\u00e9.example", false},
	} {
		if got := hostName(tc.h); got != tc.ok {
			t.Errorf("%q: %v, want %v", tc.h, got, tc.ok)
		}
	}
}

// The Host of a request's head, read strictly: a bare line feed or
// carriage return anywhere, a folded line, a field name with a space, a
// second Host, a bad port or anything but a host name give none.
func TestHTTPHost(t *testing.T) {
	for _, tc := range []struct {
		head, host string
	}{
		{"GET / HTTP/1.1\r\nHost: Metrics.Example.com:8080\r\n\r\n", "metrics.example.com"},
		{"GET / HTTP/1.1\r\nUser-Agent: x\r\nhost:a.example\r\n\r\nbody", "a.example"},
		{"GET / HTTP/1.1\r\nHost: [2001:db8::1]:443\r\n\r\n", "2001:db8::1"},
		{"GET / HTTP/1.1\r\nHost: a.example.\r\n\r\n", "a.example"},
		{"GET / HTTP/1.1\r\nHost: a.example\r\nAccept: *", "a.example"},
		{"GET / HTTP/1.1\r\nHost: a.exam", ""},
		{"GET / HTTP/1.1\r\nHost: evil.example\n127.0.0.1 22\r\n\r\n", ""},
		{"GET / HTTP/1.1\nHost: a.example\r\n\r\n", ""},
		{"GET / HTTP/1.1\r\nX: y\rHost: a.example\r\n\r\n", ""},
		{"GET / HTTP/1.1\r\nHost: a.example\r\nHost: b.example\r\n\r\n", ""},
		{"GET / HTTP/1.1\r\nHost : a.example\r\n\r\n", ""},
		{"GET / HTTP/1.1\r\n Host: a.example\r\n\r\n", ""},
		{"GET / HTTP/1.1\r\nX: y\r\n folded\r\nHost: a.example\r\n\r\n", ""},
		{"GET / HTTP/1.1\r\nHost: a.example:0\r\n\r\n", ""},
		{"GET / HTTP/1.1\r\nHost: a.example:65536\r\n\r\n", ""},
		{"GET / HTTP/1.1\r\nHost: a.example:http\r\n\r\n", ""},
		{"GET / HTTP/1.1\r\nHost: a b.example\r\n\r\n", ""},
		{"GET / HTTP/1.1\r\nHost: user@a.example\r\n\r\n", ""},
		{"GET / HTTP/1.1\r\nHost: \r\n\r\n", ""},
		{"GET / HTTP/1.1\r\nHost: a.ex\x00ample\r\n\r\n", ""},
		{"GET / HTTP/1.1\r\n\r\n", ""},
	} {
		if got := httpHost([]byte(tc.head)); got != tc.host {
			t.Errorf("%q: %q, want %q", tc.head, got, tc.host)
		}
	}
}

// The helper's request to the runner is one line: a host name, a space, a
// port, the line's end.
func TestUpstreamLine(t *testing.T) {
	if h, p, err := upstreamLine("api.example.com 443\n"); h != "api.example.com" || p != 443 || err != nil {
		t.Errorf("a good line: %q %d %v", h, p, err)
	}
	for _, line := range []string{"api.example.com 443", "api.example.com 443\n\n", "api.example.com  443\n", "api.example.com 0\n",
		"api.example.com 65536\n", "a b 443\n", "evil\n127.0.0.1 22\n", " 443\n", "api.example.com\n", "api.example.com 443 x\n"} {
		if _, _, err := upstreamLine(line); err == nil {
			t.Errorf("%q: taken", line)
		}
	}
}
