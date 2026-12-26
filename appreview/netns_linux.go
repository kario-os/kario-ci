package appreview

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mdlayher/netlink"
	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"
)

// The review's network namespace, in its sandbox (box_linux.go). The
// helper is root in the review's user namespace, which owns the network
// namespace: it brings the loopback up, makes every address local
// (AnyIP: local 0.0.0.0/0 and ::/0 on lo), answers names on the resolver
// addresses of the host's /etc/resolv.conf (the sandbox's own resolv.conf
// and nsswitch.conf name nothing else), listens on recordPorts and
// watches lo for the rest (TCP SYNs, UDP). The Shell and its apps share
// the namespace and have no capability in it. In forward mode the helper
// hands the runner, outside, one end of a socket pair for each
// connection, over a socket nothing else in the sandbox holds, and the
// runner connects it to the real destination when that is public
// (netfilter.go).

// listen starts the recorder in the namespace: the resolver on each of
// servers, the listeners on recordPorts and the packet watcher on lo, as
// res says. stop ends them.
func (r *recorder) listen(servers []netip.Addr, res *helperResult) (stop func(), err error) {
	var closers []io.Closer
	closeAll := func() {
		for _, c := range closers {
			_ = c.Close()
		}
	}
	lc := net.ListenConfig{Control: freebind}
	for _, ns := range servers {
		addr := net.JoinHostPort(ns.String(), "53")
		pc, err := lc.ListenPacket(context.Background(), "udp", addr)
		if err != nil {
			closeAll()
			return nil, fmt.Errorf("resolver %s: %w", addr, err)
		}
		closers = append(closers, pc)
		go r.serveDNS(pc)
		if l, err := lc.Listen(context.Background(), "tcp", addr); err == nil {
			closers = append(closers, l)
			go r.serveDNSTCP(l)
		}
		res.Resolvers = append(res.Resolvers, addr)
	}
	listening := map[uint16]bool{}
	for _, port := range recordPorts {
		l, err := net.Listen("tcp", ":"+strconv.Itoa(int(port)))
		if err != nil {
			closeAll()
			return nil, fmt.Errorf("port %d: %w", port, err)
		}
		closers = append(closers, l)
		listening[port] = true
		res.Ports = append(res.Ports, port)
		go r.serveTCP(l)
	}
	watch, err := watchLo(r, listening)
	if err != nil {
		closeAll()
		return nil, fmt.Errorf("packet socket: %w", err)
	}
	return func() {
		watch()
		closeAll()
	}, nil
}

// anyIP brings lo up and makes every address local on it.
func anyIP() error {
	lo, err := net.InterfaceByName("lo")
	if err != nil {
		return err
	}
	c, err := netlink.Dial(unix.NETLINK_ROUTE, nil)
	if err != nil {
		return err
	}
	defer c.Close()
	ifi := make([]byte, unix.SizeofIfInfomsg)
	binary.NativeEndian.PutUint32(ifi[4:], uint32(lo.Index))
	binary.NativeEndian.PutUint32(ifi[8:], unix.IFF_UP)
	binary.NativeEndian.PutUint32(ifi[12:], unix.IFF_UP)
	if _, err := c.Execute(netlink.Message{Header: netlink.Header{Type: unix.RTM_NEWLINK, Flags: netlink.Request | netlink.Acknowledge}, Data: ifi}); err != nil {
		return fmt.Errorf("lo up: %w", err)
	}
	for _, fam := range []byte{unix.AF_INET, unix.AF_INET6} {
		rt := []byte{fam, 0, 0, 0, unix.RT_TABLE_LOCAL, unix.RTPROT_BOOT, unix.RT_SCOPE_HOST, unix.RTN_LOCAL, 0, 0, 0, 0}
		ae := netlink.NewAttributeEncoder()
		ae.Uint32(unix.RTA_TABLE, unix.RT_TABLE_LOCAL)
		ae.Uint32(unix.RTA_OIF, uint32(lo.Index))
		attrs, _ := ae.Encode()
		_, err := c.Execute(netlink.Message{Header: netlink.Header{Type: unix.RTM_NEWROUTE,
			Flags: netlink.Request | netlink.Acknowledge | netlink.Create | netlink.Replace}, Data: append(rt, attrs...)})
		if err != nil && fam == unix.AF_INET {
			return fmt.Errorf("local route: %w", err)
		}
	}
	return nil
}

func freebind(network, _ string, rc syscall.RawConn) error {
	var serr error
	err := rc.Control(func(fd uintptr) {
		if strings.HasSuffix(network, "6") {
			serr = unix.SetsockoptInt(int(fd), unix.SOL_IPV6, unix.IPV6_FREEBIND, 1)
		} else {
			serr = unix.SetsockoptInt(int(fd), unix.SOL_IP, unix.IP_FREEBIND, 1)
		}
	})
	if err != nil {
		return err
	}
	return serr
}

// resolvers are the name servers /etc/resolv.conf names (127.0.0.1 when
// it names none, as the C library then asks).
func resolvers() []netip.Addr {
	raw, _ := os.ReadFile("/etc/resolv.conf")
	var out []netip.Addr
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == "nameserver" {
			if a, err := netip.ParseAddr(f[1]); err == nil && !a.Is6() {
				out = append(out, a)
			}
		}
	}
	if len(out) == 0 {
		out = append(out, netip.MustParseAddr("127.0.0.1"))
	}
	return out
}

// loFilter passes the packets lo receives that are UDP or open a TCP
// connection (SYN without ACK), IPv4 and IPv6.
var loFilter = []bpf.Instruction{
	bpf.LoadExtension{Num: bpf.ExtType},
	bpf.JumpIf{Cond: bpf.JumpEqual, Val: unix.PACKET_HOST, SkipFalse: 17},
	bpf.LoadAbsolute{Off: 0, Size: 1},
	bpf.ALUOpConstant{Op: bpf.ALUOpShiftRight, Val: 4},
	bpf.JumpIf{Cond: bpf.JumpEqual, Val: 6, SkipTrue: 7},
	bpf.LoadAbsolute{Off: 9, Size: 1},
	bpf.JumpIf{Cond: bpf.JumpEqual, Val: unix.IPPROTO_UDP, SkipTrue: 11},
	bpf.JumpIf{Cond: bpf.JumpEqual, Val: unix.IPPROTO_TCP, SkipFalse: 11},
	bpf.LoadMemShift{Off: 0},
	bpf.LoadIndirect{Off: 13, Size: 1},
	bpf.ALUOpConstant{Op: bpf.ALUOpAnd, Val: 0x12},
	bpf.JumpIf{Cond: bpf.JumpEqual, Val: 0x02, SkipTrue: 6, SkipFalse: 7},
	bpf.LoadAbsolute{Off: 6, Size: 1},
	bpf.JumpIf{Cond: bpf.JumpEqual, Val: unix.IPPROTO_UDP, SkipTrue: 4},
	bpf.JumpIf{Cond: bpf.JumpEqual, Val: unix.IPPROTO_TCP, SkipFalse: 4},
	bpf.LoadAbsolute{Off: 40 + 13, Size: 1},
	bpf.ALUOpConstant{Op: bpf.ALUOpAnd, Val: 0x12},
	bpf.JumpIf{Cond: bpf.JumpEqual, Val: 0x02, SkipFalse: 1},
	bpf.RetConstant{Val: 0xffff},
	bpf.RetConstant{Val: 0},
}

// watchLo records what lo receives that the listeners do not take: TCP
// connections to other ports and UDP to addresses beyond the loopback.
func watchLo(rec *recorder, listening map[uint16]bool) (stop func(), err error) {
	const ethAll = 0x0300 // htons(ETH_P_ALL)
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, ethAll)
	if err != nil {
		return nil, err
	}
	prog, err := bpf.Assemble(loFilter)
	if err != nil {
		unix.Close(fd)
		return nil, err
	}
	filter := make([]unix.SockFilter, len(prog))
	for i, in := range prog {
		filter[i] = unix.SockFilter{Code: in.Op, Jt: in.Jt, Jf: in.Jf, K: in.K}
	}
	if err := unix.SetsockoptSockFprog(fd, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER, &unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}); err != nil {
		unix.Close(fd)
		return nil, err
	}
	lo, err := net.InterfaceByName("lo")
	if err != nil {
		unix.Close(fd)
		return nil, err
	}
	if err := unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: ethAll, Ifindex: lo.Index}); err != nil {
		unix.Close(fd)
		return nil, err
	}
	_ = unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Usec: 200000})
	var done atomic.Bool
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		buf := make([]byte, 128)
		for !done.Load() {
			n, _, err := unix.Recvfrom(fd, buf, unix.MSG_TRUNC)
			if err != nil {
				continue
			}
			if c, src, dst, ok := packetContact(buf[:min(n, len(buf))], listening); ok {
				c.PID, c.App, c.Device = rec.owner(src, dst, c.Proto == "udp")
				c.Host = rec.nameOf(dst.Addr())
				rec.add(c)
			}
		}
	}()
	return func() {
		done.Store(true)
		<-ended
		unix.Close(fd)
	}, nil
}

// packetContact reads an IP packet: where it went, where from, and
// whether it is one to record (beyond the loopback, not to a listener,
// not to the resolver).
func packetContact(p []byte, listening map[uint16]bool) (c Contact, src, dst netip.AddrPort, ok bool) {
	var from, to netip.Addr
	var proto byte
	var l4 []byte
	switch {
	case len(p) >= 20 && p[0]>>4 == 4:
		ihl := int(p[0]&0xf) * 4
		if len(p) < ihl+4 {
			return c, src, dst, false
		}
		from, to, proto, l4 = netip.AddrFrom4([4]byte(p[12:16])), netip.AddrFrom4([4]byte(p[16:20])), p[9], p[ihl:]
	case len(p) >= 44 && p[0]>>4 == 6:
		from, to, proto, l4 = netip.AddrFrom16([16]byte(p[8:24])).Unmap(), netip.AddrFrom16([16]byte(p[24:40])).Unmap(), p[6], p[40:]
	default:
		return c, src, dst, false
	}
	if to.IsLoopback() {
		return c, src, dst, false
	}
	src = netip.AddrPortFrom(from, binary.BigEndian.Uint16(l4))
	dst = netip.AddrPortFrom(to, binary.BigEndian.Uint16(l4[2:]))
	c.Addr = dst.String()
	switch proto {
	case unix.IPPROTO_TCP:
		if listening[dst.Port()] {
			return c, src, dst, false
		}
		c.Proto = "tcp"
	case unix.IPPROTO_UDP:
		if dst.Port() == 53 {
			return c, src, dst, false
		}
		c.Proto = "udp"
	default:
		return c, src, dst, false
	}
	return c, src, dst, true
}

// procOwner finds the process whose socket client is, through /proc: the
// socket's inode in the network namespace's tables, the process holding
// it, and that process's PHONE_APP_ID and KARIO_REVIEW_DEVICE.
func procOwner(client, server netip.AddrPort, udp bool) (int, string, string) {
	tables := []string{"tcp", "tcp6"}
	if udp {
		tables = []string{"udp", "udp6"}
	}
	var inode string
	for _, t := range tables {
		if inode = socketInode("/proc/self/net/"+t, client, server, udp); inode != "" {
			break
		}
	}
	if inode == "" {
		return 0, "", ""
	}
	pid := inodePID("socket:[" + inode + "]")
	if pid == 0 {
		return 0, "", ""
	}
	env, _ := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	var app, dev string
	for _, kv := range bytes.Split(env, []byte{0}) {
		if v, ok := bytes.CutPrefix(kv, []byte("PHONE_APP_ID=")); ok {
			app = string(v)
		} else if v, ok := bytes.CutPrefix(kv, []byte(DeviceEnv+"=")); ok {
			dev = string(v)
		}
	}
	return pid, app, dev
}

func socketInode(table string, client, server netip.AddrPort, udp bool) string {
	f, err := os.Open(table)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Scan()
	for sc.Scan() {
		fl := strings.Fields(sc.Text())
		if len(fl) < 10 {
			continue
		}
		local, lok := procAddr(fl[1])
		remote, rok := procAddr(fl[2])
		if !lok || !rok || local != client {
			continue
		}
		if !udp && server.IsValid() && server.Addr().IsValid() && remote != server {
			continue
		}
		return fl[9]
	}
	return ""
}

// procAddr reads /proc/net/tcp's address: hex words in the host's order,
// then the port.
func procAddr(s string) (netip.AddrPort, bool) {
	h, p, ok := strings.Cut(s, ":")
	if !ok {
		return netip.AddrPort{}, false
	}
	raw, err := hex.DecodeString(h)
	if err != nil || len(raw) != 4 && len(raw) != 16 {
		return netip.AddrPort{}, false
	}
	for i := 0; i < len(raw); i += 4 {
		binary.BigEndian.PutUint32(raw[i:], binary.NativeEndian.Uint32(raw[i:]))
	}
	port, err := strconv.ParseUint(p, 16, 16)
	if err != nil {
		return netip.AddrPort{}, false
	}
	a, _ := netip.AddrFromSlice(raw)
	return netip.AddrPortFrom(a.Unmap(), uint16(port)), true
}

// inodePID is the process holding the socket link names, 0 when none
// this user can see.
func inodePID(link string) int {
	procs, _ := os.ReadDir("/proc")
	for _, p := range procs {
		pid, err := strconv.Atoi(p.Name())
		if err != nil {
			continue
		}
		dir := filepath.Join("/proc", p.Name(), "fd")
		fds, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			if l, err := os.Readlink(filepath.Join(dir, fd.Name())); err == nil && l == link {
				return pid
			}
		}
	}
	return 0
}

// upstreamPair is forward mode's way out: the runner's end, over which
// the helper hands it the connections to make, and the helper's.
func upstreamPair() (*net.UnixConn, *os.File, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	ours := os.NewFile(uintptr(fds[0]), "upstream")
	defer ours.Close()
	c, err := net.FileConn(ours)
	if err != nil {
		unix.Close(fds[1])
		return nil, nil, err
	}
	return c.(*net.UnixConn), os.NewFile(uintptr(fds[1]), "upstream"), nil
}

// upstreamVia is the helper's dialer in forward mode: for each connection
// it hands the runner one end of a socket pair over ctl, then names the
// destination on it (serveUpstream).
func upstreamVia(ctl *net.UnixConn) dialer {
	return func(host string, port uint16) (net.Conn, string, error) {
		if !hostName(host) {
			return nil, "", fmt.Errorf("%q: not a host name", host)
		}
		fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			return nil, "", err
		}
		_, _, err = ctl.WriteMsgUnix([]byte{0}, unix.UnixRights(fds[1]), nil)
		unix.Close(fds[1])
		ours := os.NewFile(uintptr(fds[0]), "upstream")
		c, ferr := net.FileConn(ours)
		ours.Close()
		if err = errors.Join(err, ferr); err != nil {
			if c != nil {
				c.Close()
			}
			return nil, "", err
		}
		_ = c.SetDeadline(time.Now().Add(15 * time.Second))
		if _, err := fmt.Fprintf(c, "%s %d\n", host, port); err != nil {
			c.Close()
			return nil, "", err
		}
		br := bufio.NewReader(c)
		line, err := br.ReadString('\n')
		if err != nil {
			c.Close()
			return nil, "", err
		}
		_ = c.SetDeadline(time.Time{})
		status, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		if status != "ok" {
			c.Close()
			return nil, "", errors.New(rest)
		}
		return &bufConn{Conn: c, r: br}, rest, nil
	}
}

// serveUpstream takes the connections the helper hands over ctl until it
// ends, and connects each to the destination its first line names.
func serveUpstream(ctl *net.UnixConn) {
	buf, oob := make([]byte, 1), make([]byte, unix.CmsgSpace(4*4))
	for {
		_, oobn, _, _, err := ctl.ReadMsgUnix(buf, oob)
		if err != nil {
			return
		}
		msgs, _ := unix.ParseSocketControlMessage(oob[:oobn])
		for i := range msgs {
			fds, _ := unix.ParseUnixRights(&msgs[i])
			for _, fd := range fds {
				f := os.NewFile(uintptr(fd), "upstream")
				c, err := net.FileConn(f)
				f.Close()
				if err == nil {
					go upstreamConn(c)
				}
			}
		}
	}
}

// upstreamConn connects one of the helper's connections to the
// destination its first line names (netDial).
func upstreamConn(c net.Conn) {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(15 * time.Second))
	br := bufio.NewReaderSize(c, 512)
	line, err := br.ReadSlice('\n')
	if err != nil {
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	host, port, err := upstreamLine(string(line))
	var up net.Conn
	var real string
	if err == nil {
		up, real, err = netDial(host, port)
	}
	if err != nil {
		fmt.Fprintf(c, "error %s\n", strings.ReplaceAll(err.Error(), "\n", " "))
		return
	}
	defer up.Close()
	fmt.Fprintf(c, "ok %s\n", real)
	pipe(&bufConn{Conn: c, r: br}, up)
}

func tail(s string, n int) string {
	if len(s) > n {
		return "…" + s[len(s)-n:]
	}
	return s
}
