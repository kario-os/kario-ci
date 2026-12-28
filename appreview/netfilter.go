package appreview

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"syscall"
)

// What forward mode connects to for an app: public unicast addresses
// only. The check is on the address the dialer is about to connect to,
// after the name was resolved (dialPublic, a net.Dialer's Control), so no
// name the app chose (its HTTP Host, its TLS server name, one it looked up)
// leads into the store host's own networks: its loopback, RFC 1918 and
// CGNAT, link-local and with it a cloud's metadata service (169.254.169.254,
// fd00:ec2::254), ULA, and the IPv4-mapped, NAT64 and 6to4 forms of them.

// errNotPublic is forward mode's refusal of an address that is not
// public unicast.
var errNotPublic = errors.New("not a public address")

// notPublic are the special-purpose ranges of IANA's IPv4 and IPv6
// registries (RFC 6890 and its updates) and the reserved ones: no app's
// destination is in them.
var notPublic = prefixes(
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
	"192.0.0.0/24", "192.0.2.0/24", "192.31.196.0/24", "192.52.193.0/24", "192.88.99.0/24", "192.168.0.0/16",
	"192.175.48.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
	"64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16", "2620:4f:8000::/48",
	"3fff::/20", "5f00::/16", "fc00::/7", "fe80::/10", "fec0::/10", "ff00::/8",
)

// globalV6 is the IPv6 space allocated for global unicast.
var globalV6 = netip.MustParsePrefix("2000::/3")

func prefixes(list ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(list))
	for i, s := range list {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

// public says whether forward mode may connect to a.
func public(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.Zone() != "" || !a.IsGlobalUnicast() || a.Is6() && !globalV6.Contains(a) {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// dialPublic refuses to connect to an address that is not public.
func dialPublic(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if !public(ap.Addr()) {
		return fmt.Errorf("%s: %w", ap.Addr(), errNotPublic)
	}
	return nil
}

// DialPublic is dialPublic for the store's other dialers (its notices to
// the developers' servers, appstore): a net.Dialer's Control, whose
// refusal wraps ErrNotPublic.
func DialPublic(network, address string, c syscall.RawConn) error {
	return dialPublic(network, address, c)
}

// ErrNotPublic is DialPublic's refusal.
var ErrNotPublic = errNotPublic

// hostName says whether h may be a destination's name: an IP address, or
// a DNS name of letters, digits, hyphens and underscores in labels of 1
// to 63 bytes, 253 in all. Nothing else (a space, a line's end, a port,
// user information, a zone) gets to a dialer or the line asking the
// runner for one.
func hostName(h string) bool {
	if a, err := netip.ParseAddr(h); err == nil {
		return a.Zone() == ""
	}
	if h == "" || len(h) > 253 {
		return false
	}
	for _, l := range strings.Split(h, ".") {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for i := 0; i < len(l); i++ {
			c := l[i] | 0x20
			if !('a' <= c && c <= 'z' || '0' <= l[i] && l[i] <= '9' || l[i] == '-' || l[i] == '_') {
				return false
			}
		}
	}
	return true
}

// httpHost is the host an HTTP/1 request's head names in its Host header,
// read strictly: every line ends in CRLF (no bare CR or LF), no line is
// folded, every field name is a token, there is one Host and its value is
// a host name with or without a port. Anything else gives no host.
func httpHost(head []byte) string {
	block, _, whole := bytes.Cut(head, []byte("\r\n\r\n"))
	lines := strings.Split(string(block), "\r\n")
	if !whole {
		lines = lines[:len(lines)-1]
	}
	host, seen := "", false
	for i, line := range lines {
		if strings.ContainsAny(line, "\r\n\x00") {
			return ""
		}
		if i == 0 {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok || k == "" || strings.ContainsAny(k, " \t") {
			return ""
		}
		if !strings.EqualFold(k, "host") {
			continue
		}
		if seen {
			return ""
		}
		host, seen = strings.Trim(v, " \t"), true
	}
	host = strings.ToLower(host)
	if h, port, err := net.SplitHostPort(host); err == nil {
		if p, err := strconv.ParseUint(port, 10, 16); err != nil || p == 0 {
			return ""
		}
		host = h
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	host = strings.TrimSuffix(host, ".")
	if !hostName(host) {
		return ""
	}
	return host
}

// upstreamLine reads the helper's request to the runner: a host name, a
// space, a port and the line's end, nothing more.
func upstreamLine(line string) (string, uint16, error) {
	body, ok := strings.CutSuffix(line, "\n")
	host, port, ok2 := strings.Cut(body, " ")
	p, err := strconv.ParseUint(port, 10, 16)
	if !ok || !ok2 || err != nil || p == 0 || !hostName(host) {
		return "", 0, fmt.Errorf("not a destination: %q", line)
	}
	return host, uint16(p), nil
}
