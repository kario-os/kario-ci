//go:build linux

package pushgw

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/push"
)

// keepAlive is SO_KEEPALIVE on the TCP connection under c (TLS or TLCP).
func keepAlive(t *testing.T, c net.Conn) int {
	t.Helper()
	for {
		inner, ok := c.(interface{ NetConn() net.Conn })
		if !ok {
			break
		}
		c = inner.NetConn()
	}
	tc, ok := c.(*net.TCPConn)
	if !ok {
		t.Fatalf("%T is no TCP connection", c)
	}
	rc, err := tc.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	on := -1
	if err := rc.Control(func(fd uintptr) { on, err = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_KEEPALIVE) }); err != nil {
		t.Fatal(err)
	}
	return on
}

// The push connection has no TCP keep-alive at either end: the kernel's
// probes (Go's default: after 15 seconds idle) would wake the radio, and a
// suspended phone on mobile data, between the gateway's pings.
func TestPushConnectionHasNoTCPKeepAlive(t *testing.T) {
	for _, tc := range []struct {
		name      string
		tls, tlcp bool
	}{{"plain", false, false}, {"TLS", true, false}, {"TLCP", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := ""
			if tc.tls {
				dir = t.TempDir()
			}
			ln, url, err := Listen("127.0.0.1:0", dir, tc.tlcp)
			if err != nil {
				t.Fatal(err)
			}
			server := make(chan int, 1)
			srv := &http.Server{
				Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok") }),
				ConnContext: func(ctx context.Context, c net.Conn) context.Context {
					server <- keepAlive(t, c)
					return ctx
				},
			}
			go srv.Serve(ln)
			defer srv.Close()
			pin := ""
			if tc.tls {
				pin = push.CertPath(dir)
			}
			c, err := push.Client(pin, 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			client := -1
			trace := &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) { client = keepAlive(t, i.Conn) }}
			req, _ := http.NewRequestWithContext(httptrace.WithClientTrace(context.Background(), trace), "GET", url, nil)
			resp, err := c.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if client != 0 {
				t.Errorf("phone end: SO_KEEPALIVE %d", client)
			}
			if on := <-server; on != 0 {
				t.Errorf("gateway end: SO_KEEPALIVE %d", on)
			}
		})
	}
}
