package svc

import (
	"context"
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// Listen listens on addr (TCP) for apps, as a stand-in for an app server
// does: with AppNets a loopback address is ServiceAddr instead, the same
// port, bound before the Shell puts the address on its link (a system
// service starts before the Shell).
func Listen(addr string) (net.Listener, error) { return ListenFor(addr, AppNets()) }

// ListenFor is Listen with apps in AppNets' place: the apps are in
// network namespaces of their own.
func ListenFor(addr string, apps bool) (net.Listener, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || !apps || !loopback(host) {
		return net.Listen("tcp", addr)
	}
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		if err := c.Control(func(fd uintptr) { serr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_FREEBIND, 1) }); err != nil {
			return err
		}
		return serr
	}}
	return lc.Listen(context.Background(), "tcp4", net.JoinHostPort(ServiceAddr, port))
}
