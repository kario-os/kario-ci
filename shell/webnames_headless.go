package shell

import (
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/kario-os/kario/rtnl"
	"github.com/kario-os/kario/ui"
)

// The selftest's web pages name other sites by .localhost names on the
// chat server's port (phone-test-other.localhost, the content blocker's
// phone-test-vendor.localhost: cmd/phone-chatsrv's /web-test/ and
// /vendor), and the location cases open theirs on the loopback, a secure
// context. A web view resolves such a name to its loopback itself, asking
// no resolver (GLib's resolver, as RFC 6761 lets it), and in a network
// namespace of its own (PHONE_APP_NETNS=1) that loopback is the web
// view's, where nothing listens. So on a development image the selftest
// relays the chat server's port on that loopback to the chat server, in
// the browser's web view's namespace as it first starts there: the names,
// their sites and what a page may do there are as with the switch off.
// Only the browser opens those pages. The relay's sockets are the Shell's,
// so another web view's namespace goes without: there the sandbox's check
// for other apps' connections must see no socket but the web view's own
// (sandbox-net probes the chat sample's). Apps get no relay either: they
// reach the chat server where their environment says.

// webNames relays the chat server's port into the browser's web view's
// namespace.
type webNames struct {
	to   string // the chat server, host:port
	port string
	log  func(string, ...any)
	mu   sync.Mutex
	in   map[uint64]net.Listener // by the namespace's inode
}

// webTestNames is the relay of a run whose web views have network
// namespaces of their own on a development image; nil otherwise, or
// without a chat server.
func (r *Runner) webTestNames() *webNames {
	if !appNets() || testImage() != nil {
		return nil
	}
	return newWebNames(r.C.appEnvValue(ui.EnvChatServer), r.C.log.Printf)
}

func newWebNames(chat string, log func(string, ...any)) *webNames {
	u, err := url.Parse(chat)
	if err != nil || u.Port() == "" {
		return nil
	}
	return &webNames{to: u.Host, port: u.Port(), log: log, in: map[uint64]net.Listener{}}
}

// join relays the chat server's port on the loopback of the network
// namespace at path, once, where a's web view is the browser's.
func (w *webNames) join(a *App, path string) {
	if a.M.ID != appBrowser {
		return
	}
	st, err := os.Stat(path)
	if err != nil {
		w.log("web test names: %v", err)
		return
	}
	ino := st.Sys().(*syscall.Stat_t).Ino
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.in[ino] != nil {
		return
	}
	ln, err := listenIn(path, net.JoinHostPort("127.0.0.1", w.port))
	if err != nil {
		w.log("web test names: the chat server's port in %s: %v", path, err)
		return
	}
	w.in[ino] = ln
	w.log("web test names: port %s of the loopback in %s leads to the chat server %s", w.port, path, w.to)
	go relay(ln, w.to)
}

// listenIn listens on addr (TCP) in the network namespace at path.
func listenIn(path, addr string) (net.Listener, error) {
	ns, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer ns.Close()
	var ln net.Listener
	err = rtnl.InNetns(ns, func() (err error) {
		ln, err = net.Listen("tcp", addr)
		return err
	})
	return ln, err
}

// relay joins each connection ln takes to a new one to to, both ways,
// until ln is closed.
func relay(ln net.Listener, to string) {
	for {
		c, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		go func() {
			defer c.Close()
			s, err := net.DialTimeout("tcp", to, 10*time.Second)
			if err != nil {
				return
			}
			defer s.Close()
			up := make(chan struct{})
			go func() {
				_, _ = io.Copy(s, c)
				_ = s.(*net.TCPConn).CloseWrite()
				close(up)
			}()
			_, _ = io.Copy(c, s)
			_ = c.(*net.TCPConn).CloseWrite()
			<-up
		}()
	}
}
