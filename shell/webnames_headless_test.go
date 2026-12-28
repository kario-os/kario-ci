package shell

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/rtnl"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

const webNamesChildEnv = "KARIO_TEST_WEBNAMES_CHILD"

// A web view in a network namespace of its own resolves the test pages'
// .localhost names to its own loopback: in a selftest whose web views
// have such namespaces, on a development image, the chat server's port
// there leads to the chat server, the name the page asked for going
// through as it was; once a namespace, however often a web view starts in
// it, and the browser's alone. With the switch off, on a user image or
// without a chat server there is no relay.
func TestWebTestNames(t *testing.T) {
	if os.Getenv(webNamesChildEnv) != "" {
		webNamesInNamespaces(t)
		return
	}
	oldNets, oldImage := appNets, testImage
	t.Cleanup(func() { appNets, testImage = oldNets, oldImage })
	dev := func() error { return nil }
	user := func() error { return errors.New("a user image") }
	chat := "http://" + svc.ServiceAddr + ":8791"
	for _, c := range []struct {
		on    bool
		image func() error
		chat  string
		want  string
	}{{false, dev, chat, ""}, {true, user, chat, ""}, {true, dev, "", ""}, {true, dev, chat, svc.ServiceAddr + ":8791"}} {
		appNets, testImage = func() bool { return c.on }, c.image
		core := snapCore(t)
		core.cfg.AppEnv = append([]string{ui.EnvChatServer + "=" + c.chat}, core.cfg.AppEnv...)
		w := (&Runner{C: core, Out: io.Discard}).webTestNames()
		if got := ""; w != nil && w.to != c.want || w == nil && c.want != "" {
			if w != nil {
				got = w.to
			}
			t.Errorf("switch on %v, a development image %v, chat server %q: relayed to %q, want %q", c.on, c.image() == nil, c.chat, got, c.want)
		}
	}

	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.Env = append(os.Environ(), webNamesChildEnv+"=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err != nil && !errors.As(err, &exit):
		t.Skipf("no user namespace for the test: %v", err)
	case err != nil:
		t.Fatalf("in the namespaces: %v\n%s", err, out)
	case bytes.Contains(out, []byte("--- SKIP")):
		t.Skipf("in the namespaces:\n%s", out)
	}
	t.Logf("in the namespaces:\n%s", out)
}

// webNamesInNamespaces is the test as root of a user namespace of its own,
// in a network namespace of its own (the phone's) with another (a web
// view's).
func webNamesInNamespaces(t *testing.T) {
	if err := rtnl.LinkUp("lo", nil); err != nil {
		t.Skipf("the loopback in a namespace of the test's own: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "chat server: %s %s", r.Host, r.URL.Path)
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	web, err := rtnl.Netns()
	if err != nil {
		t.Fatal(err)
	}
	defer web.Close()
	if err := rtnl.LinkUp("lo", web); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/proc/self/fd/%d", web.Fd())
	page := func() (string, error) {
		var conn net.Conn
		if err := rtnl.InNetns(web, func() (err error) {
			conn, err = net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), 5*time.Second)
			return err
		}); err != nil {
			return "", err
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprintf(conn, "GET /web-test/slides/ HTTP/1.1\r\nHost: phone-test-other.localhost:%s\r\nConnection: close\r\n\r\n", port)
		res, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		return string(body), err
	}
	if got, err := page(); err == nil {
		t.Fatalf("before the relay the web view's loopback answered %q", got)
	}

	var logged []string
	w := newWebNames(srv.URL, func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) })
	w.join(&App{M: &Manifest{ID: "com.example.chat"}}, path)
	if got, err := page(); err == nil || len(w.in) != 0 {
		t.Fatalf("the chat sample's web view's loopback answered %q, %d relays", got, len(w.in))
	}
	browser := &App{M: &Manifest{ID: appBrowser}}
	w.join(browser, path)
	w.join(browser, path)
	if len(w.in) != 1 || len(logged) != 1 {
		t.Fatalf("two web views' starts in one namespace: %d relays, logged %q", len(w.in), logged)
	}
	for range 2 {
		got, err := page()
		if want := "chat server: phone-test-other.localhost:" + port + " /web-test/slides/"; err != nil || got != want {
			t.Errorf("the web view's page: %q, %v; want %q", got, err, want)
		}
	}
}
