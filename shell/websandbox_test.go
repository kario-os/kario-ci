package shell

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/sandbox"
)

// The web view as the Shell starts it on the OnePlus 6T: in its sandbox
// (the web uid, namespaces, Landlock where the kernel has it, seccomp),
// with the 6T's options and no GPU (39 §14.29). make web-sandbox-test runs
// these in webview/sandbox.Containerfile's image, which has the phone's
// Mesa; PHONE_WEB_SANDBOX is the directory with phone-webview and
// phone-sandbox. Elsewhere they are skipped.

const webSandboxUID = 20001

type sandboxedWeb struct {
	t    *testing.T
	ctl  int
	log  string
	msgs chan webMsg
	mu   sync.Mutex
	surf map[int]*media.Surface // by view
}

// webSandboxDir is PHONE_WEB_SANDBOX, in the container as its root; the
// test is skipped elsewhere.
func webSandboxDir(t *testing.T) string {
	dir := os.Getenv("PHONE_WEB_SANDBOX")
	if dir == "" {
		t.Skip("make web-sandbox-test runs this, in the web view's container")
	}
	if _, err := os.Stat("/run/.containerenv"); err != nil || os.Getuid() != 0 {
		t.Skip("needs the container's root: it changes the system's roots and resolver, and switches to the web uid")
	}
	return dir
}

func startSandboxedWeb(t *testing.T, extraEnv ...string) *sandboxedWeb {
	return startSandboxedWebIn(t, webCloneflags(true), extraEnv...)
}

// startSandboxedWebIn starts it in the namespaces flags make; with
// CLONE_NEWNET in one holding only a loopback that is down, as a phone in
// airplane mode has no network (the permission kept).
func startSandboxedWebIn(t *testing.T, flags uintptr, extraEnv ...string) *sandboxedWeb {
	dir := webSandboxDir(t)
	tmp := t.TempDir()
	data := filepath.Join(tmp, "web", "com.test.web")
	for _, d := range []string{"cache", "data", "config", "run", "tmp"} {
		if err := os.MkdirAll(filepath.Join(data, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := chownTree(data, webSandboxUID); err != nil {
		t.Fatal(err)
	}
	for d := filepath.Dir(data); d != os.TempDir() && d != "/"; d = filepath.Dir(d) {
		if err := os.Chmod(d, 0o711); err != nil {
			t.Fatal(err)
		}
	}
	c := &Core{}
	c.cfg.SKU.MemoryMB = 2048 // the 6T's memory tier
	p := webPolicy(data, true, false)
	// dir is code, as /usr/lib/phone/bin on the phone: without it Landlock
	// refuses to run phone-webview.
	p.UID, p.Namespaces, p.Code = webSandboxUID, true, append(p.Code, dir)
	raw, _ := json.Marshal(p)
	cmd := exec.Command(filepath.Join(dir, "phone-sandbox"), append([]string{string(raw), filepath.Join(dir, "phone-webview")}, c.webArgs(false)...)...)
	cmd.Env = append(webEnv(data, "en", "UTC"), extraEnv...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: flags, Pdeathsig: syscall.SIGKILL}
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	child := os.NewFile(uintptr(fds[1]), "webview-ctl-child")
	defer child.Close()
	cmd.ExtraFiles = []*os.File{child}
	w := &sandboxedWeb{t: t, ctl: fds[0], log: filepath.Join(tmp, "webview.log"), msgs: make(chan webMsg, 256), surf: map[int]*media.Surface{}}
	lf, err := os.Create(w.log)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	cmd.Stdout, cmd.Stderr = lf, lf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		syscall.Close(w.ctl)
		if t.Failed() {
			raw, _ := os.ReadFile(w.log)
			t.Logf("webview.log:\n%s", raw)
		}
	})
	go w.read()
	return w
}

func (w *sandboxedWeb) read() {
	defer close(w.msgs)
	buf, oob := make([]byte, 1<<16), make([]byte, syscall.CmsgSpace(4))
	for {
		n, oobn, _, _, err := syscall.Recvmsg(w.ctl, buf, oob, 0)
		if err == syscall.EINTR {
			continue
		}
		if err != nil || n == 0 {
			return
		}
		var m webMsg
		if json.Unmarshal(buf[:n], &m) != nil {
			continue
		}
		if cms, _ := syscall.ParseSocketControlMessage(oob[:oobn]); len(cms) > 0 {
			if fds, _ := syscall.ParseUnixRights(&cms[0]); len(fds) == 1 {
				f := os.NewFile(uintptr(fds[0]), "surface")
				if s, err := media.OpenSurface(f); err == nil && m.T == "surface" {
					w.mu.Lock()
					w.surf[m.View] = s
					w.mu.Unlock()
				} else {
					f.Close()
				}
			}
		}
		w.msgs <- m
	}
}

// surface is the view's surface, nil before phone-webview sent it.
func (w *sandboxedWeb) surface(view int) *media.Surface {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.surf[view]
}

func (w *sandboxedWeb) send(m map[string]any) {
	raw, _ := json.Marshal(m)
	if err := syscall.Sendto(w.ctl, raw, 0, nil); err != nil {
		w.t.Fatal(err)
	}
}

// until reads messages until ok says so, and fails the test after d.
func (w *sandboxedWeb) until(d time.Duration, what string, ok func(webMsg) bool) webMsg {
	w.t.Helper()
	deadline := time.After(d)
	for {
		select {
		case m, open := <-w.msgs:
			if !open {
				w.t.Fatalf("phone-webview ended while waiting for %s", what)
			}
			if ok(m) {
				return m
			}
		case <-deadline:
			w.t.Fatalf("no %s in %v", what, d)
		}
	}
}

// painted waits until the view's frames are a painted page, not a single
// colour.
func (w *sandboxedWeb) painted(view int, d time.Duration) {
	w.t.Helper()
	surf := w.surface(view)
	if surf == nil {
		w.t.Fatalf("view %d: no surface", view)
	}
	deadline := time.Now().Add(d)
	for {
		if f := surf.Latest(); f != nil && varied(f.Pix) {
			return
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("view %d: the page is not painted: its frames are a single colour", view)
		}
		select {
		case _, open := <-w.msgs:
			if !open {
				w.t.Fatal("phone-webview ended")
			}
		case <-time.After(time.Second):
		}
	}
}

func (w *sandboxedWeb) logText() string {
	raw, _ := os.ReadFile(w.log)
	return string(raw)
}

// logLine is webview.log's first line starting with prefix, "" if none.
func (w *sandboxedWeb) logLine(prefix string) string {
	for _, l := range strings.Split(w.logText(), "\n") {
		if strings.HasPrefix(l, prefix) {
			return l
		}
	}
	return ""
}

// testCA issues the test servers' certificates.
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newTestCA(t *testing.T, name string) *testCA {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return &testCA{cert: cert, key: key}
}

var trustedCA struct {
	once sync.Once
	ca   *testCA
	err  error
}

// trustedTestCA is a CA the container's system trusts as the phone's does
// the public ones: in the bundle glib-networking reads (once a process).
func trustedTestCA(t *testing.T) *testCA {
	trustedCA.once.Do(func() {
		trustedCA.ca = newTestCA(t, "Kario web sandbox test CA")
		bundle, err := os.OpenFile("/etc/ssl/certs/ca-certificates.crt", os.O_APPEND|os.O_WRONLY, 0)
		if err == nil {
			err = errors.Join(pem.Encode(bundle, &pem.Block{Type: "CERTIFICATE", Bytes: trustedCA.ca.cert.Raw}), bundle.Close())
		}
		trustedCA.err = err
	})
	if trustedCA.err != nil {
		t.Fatal(trustedCA.err)
	}
	return trustedCA.ca
}

// leaf is a server certificate for host (a name or an IP address), valid
// from until until.
func (ca *testCA) leaf(t *testing.T, host string, from, until time.Time) tls.Certificate {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: host}, NotBefore: from, NotAfter: until,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// serveTestHTTPS serves a page over https on the loopback and returns its
// port. certs are by the name the client asks for (SNI); "" is the one
// for a client that names none (an address).
func serveTestHTTPS(t *testing.T, certs map[string]tls.Certificate) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pick := func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if c, ok := certs[h.ServerName]; ok {
			return &c, nil
		}
		return nil, fmt.Errorf("no certificate for %q", h.ServerName)
	}
	srv := &http.Server{TLSConfig: &tls.Config{GetCertificate: pick},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><meta name=viewport content="width=device-width"><title>Kario https test</title>
<body style="margin:0;background:#fff"><div style="background:#c33;height:60px"></div><h1>Secure page</h1>
<div style="background:linear-gradient(#36c,#3c6);height:200px;border-radius:20px;transform:rotate(3deg);opacity:.8"></div>`)
		})}
	go func() { _ = srv.ServeTLS(ln, "", "") }()
	t.Cleanup(func() { _ = srv.Close() })
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	return port
}

// A local https page opens and paints at the 6T's size and scale, composed
// by Mesa's software rasterizer, asked for: no hardware or Zink attempt
// (the 6T's log had Zink failing without a Vulkan loader).
func TestWebSandboxHTTPS(t *testing.T) {
	w := startSandboxedWeb(t)
	ca := trustedTestCA(t)
	port := serveTestHTTPS(t, map[string]tls.Certificate{"": ca.leaf(t, "127.0.0.1", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))})
	url := "https://127.0.0.1:" + port + "/"
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url, "w": 1026, "h": 1892, "scale": 4.5})
	w.until(90*time.Second, "the loaded page's state", func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			t.Fatalf("the page did not load: %s", m.Error)
		}
		return m.T == "state" && !m.Loading && m.Title == "Kario https test"
	})
	w.painted(1, 90*time.Second)
	log := w.logText()
	for _, bad := range []string{"ZINK", "failed to create dri2 screen", "the web process ended"} {
		if strings.Contains(log, bad) {
			t.Errorf("webview.log has %q", bad)
		}
	}
}

// The image's resolver files (phone-qemuarm64.yml's RESOLV_CONF =
// "stub-resolv"): /etc/resolv.conf links through resolv-conf.systemd into
// systemd-resolved's directory, whose stub-resolv.conf names the stub.
const (
	stubResolvConf = "/run/systemd/resolve/stub-resolv.conf"
	stubAddr       = "127.0.0.53:53"
	webTestHost    = "web.kario.test"
	webMissingHost = "missing.kario.test" // no such name (NXDOMAIN)
	webOfflineHost = "offline.kario.test" // the stub had no server to ask
)

type stubResolver struct {
	mu    sync.Mutex
	asked map[string]bool
}

// useStubResolver lays the resolver's files out as the image has them and
// answers at the stub's address as systemd-resolved would: names under
// kario.test are the loopback, but webMissingHost does not exist and
// webOfflineHost fails as the stub does without a network (SERVFAIL).
// Before startSandboxedWeb: the sandbox follows the link as it starts.
func useStubResolver(t *testing.T) *stubResolver {
	if err := os.MkdirAll(filepath.Dir(stubResolvConf), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stubResolvConf, []byte("nameserver 127.0.0.53\noptions edns0 trust-ad\nsearch .\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{sandbox.ResolvConf, "/etc/resolv-conf.systemd"} {
		err := os.Remove(p)
		if errors.Is(err, syscall.EBUSY) {
			// The container engine's own file, mounted over the image's.
			if err = syscall.Unmount(p, syscall.MNT_DETACH); err == nil {
				err = os.Remove(p)
			}
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../run/systemd/resolve/stub-resolv.conf", "/etc/resolv-conf.systemd"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("resolv-conf.systemd", sandbox.ResolvConf); err != nil {
		t.Fatal(err)
	}
	conn, err := net.ListenPacket("udp", stubAddr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	r := &stubResolver{asked: map[string]bool{}}
	go r.serve(conn)
	return r
}

func (r *stubResolver) serve(conn net.PacketConn) {
	buf := make([]byte, 1500)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			return
		}
		var p dnsmessage.Parser
		h, err := p.Start(buf[:n])
		if err != nil {
			continue
		}
		q, err := p.Question()
		if err != nil {
			continue
		}
		name := strings.ToLower(strings.TrimSuffix(q.Name.String(), "."))
		r.mu.Lock()
		r.asked[name] = true
		r.mu.Unlock()
		res := dnsmessage.Message{Header: dnsmessage.Header{ID: h.ID, Response: true, RecursionDesired: h.RecursionDesired,
			RecursionAvailable: true}, Questions: []dnsmessage.Question{q}}
		switch {
		case name == webOfflineHost:
			res.RCode = dnsmessage.RCodeServerFailure
		case name == webMissingHost || !strings.HasSuffix(name, ".kario.test"):
			res.RCode = dnsmessage.RCodeNameError
		case q.Type == dnsmessage.TypeA:
			res.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Name, Type: dnsmessage.TypeA,
				Class: dnsmessage.ClassINET, TTL: 60}, Body: &dnsmessage.AResource{A: [4]byte{127, 0, 0, 1}}}}
		}
		if out, err := res.Pack(); err == nil {
			_, _ = conn.WriteTo(out, from)
		}
	}
}

func (r *stubResolver) wasAsked(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.asked[name]
}

// Sites by name, as the phone opens them: the web process resolves through
// the image's resolver files (out of /etc into systemd-resolved's
// directory, which the network permission lets it read) and the stub, and
// checks the certificate against the system's roots. A name that does not
// exist, a stub that could not ask, each kind of bad certificate and no
// network at all say why in place of the page, in its state's error for
// the app.
func TestWebSandboxNames(t *testing.T) {
	webSandboxDir(t)
	dns := useStubResolver(t)
	if ro := readOnly(true); !slices.Contains(ro, filepath.Dir(stubResolvConf)) {
		t.Fatalf("the network permission reads %v, not the stub's directory", ro)
	}
	ca, stranger := trustedTestCA(t), newTestCA(t, "Kario untrusted test CA")
	now := time.Now().UTC().Truncate(time.Second)
	from, until := now.Add(-time.Hour), now.Add(time.Hour)
	expiredFrom, expiredUntil := now.Add(-2*time.Hour), now.Add(-time.Hour)
	port := serveTestHTTPS(t, map[string]tls.Certificate{
		webTestHost:            ca.leaf(t, webTestHost, from, until),
		"expired.kario.test":   ca.leaf(t, "expired.kario.test", expiredFrom, expiredUntil),
		"untrusted.kario.test": stranger.leaf(t, "untrusted.kario.test", from, until),
		"wrongname.kario.test": ca.leaf(t, "other.kario.test", from, until),
	})
	at := func(host string) string { return "https://" + host + ":" + port + "/" }
	w := startSandboxedWeb(t)
	t.Logf("Landlock ABI %d (0: none, the resolver's files unconfined)", sandbox.ProbeKernel().Landlock)
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": at(webTestHost), "w": 456, "h": 512, "scale": 2})
	w.until(90*time.Second, "the page by name", func(m webMsg) bool {
		if m.View == 1 && m.T == "state" && m.Error != "" {
			t.Fatalf("%s did not load: %s", at(webTestHost), m.Error)
		}
		return m.View == 1 && m.T == "state" && !m.Loading && m.Title == "Kario https test"
	})
	w.painted(1, 90*time.Second)
	if !dns.wasAsked(webTestHost) {
		t.Errorf("the stub was not asked for %s", webTestHost)
	}
	date := func(d time.Time) string { return d.Format("2006-01-02 15:04:05 UTC") }
	for i, c := range []struct{ host, title, why, log string }{
		{webMissingHost, "This page cannot be opened", "The site's address was not found: check the address.", "(g-resolver-error-quark 0)"},
		{webOfflineHost, "This page cannot be opened", "The phone could not look up the site's address: check that it is online (Wi-Fi or mobile data).",
			"(g-resolver-error-quark 1)"},
		{"untrusted.kario.test", "Insecure connection", "The site's certificate is not from an authority this phone trusts.", "certificate errors: "},
		{"expired.kario.test", "Insecure connection", "The site's certificate does not fit the phone's date: check the date and time.",
			fmt.Sprintf("certificate valid %s to %s; the phone's date ", date(expiredFrom), date(expiredUntil))},
		{"wrongname.kario.test", "Insecure connection", "The site's certificate is for another site.", "certificate errors: "},
	} {
		view := i + 2
		w.send(map[string]any{"t": "open", "view": view, "url": at(c.host), "w": 456, "h": 512, "scale": 2})
		m := w.until(60*time.Second, c.host+"'s error page", func(m webMsg) bool {
			if m.View != view || m.T != "state" {
				return false
			}
			if m.Error != "" && m.Error != c.why {
				t.Fatalf("%s: the page says %q, want %q", c.host, m.Error, c.why)
			}
			return !m.Loading && m.Error == c.why && m.Title == c.title
		})
		if m.URL != at(c.host) {
			t.Errorf("%s: the state's address is %q", c.host, m.URL)
		}
		prefix := "phone-webview: " + at(c.host) + ": "
		line := w.logLine(prefix)
		if !strings.Contains(line, c.log) {
			t.Errorf("%s: webview.log's line is %q, want %q…%q", c.host, line, prefix, c.log)
		}
		t.Logf("%s", line)
	}

	off := startSandboxedWebIn(t, webCloneflags(true)|syscall.CLONE_NEWNET)
	off.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	off.send(map[string]any{"t": "open", "view": 1, "url": at(webTestHost), "w": 456, "h": 512, "scale": 2})
	const offline = "No network: turn on Wi-Fi or mobile data."
	off.until(60*time.Second, "the error page without a network", func(m webMsg) bool {
		if m.View == 1 && m.T == "state" && m.Error != "" && m.Error != offline {
			t.Fatalf("without a network the page says %q, want %q", m.Error, offline)
		}
		return m.View == 1 && m.T == "state" && !m.Loading && m.Error == offline && m.Title == "This page cannot be opened"
	})
	t.Logf("%s", off.logLine("phone-webview: "+at(webTestHost)+": "))
}

// A web process that cannot start (its EGL fails, as when Mesa has no
// driver for it) is reloaded twice, then left: the state says why and that
// the surface is not the page, and nothing starts it again in a loop.
func TestWebSandboxCrash(t *testing.T) {
	w := startSandboxedWeb(t, "GALLIUM_DRIVER=kario-none")
	const url = "https://127.0.0.1:9/"
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url, "w": 456, "h": 512, "scale": 2})
	const why = "This page crashed repeatedly: Reloading stopped."
	m := w.until(120*time.Second, "the state of a page that stopped reloading", func(m webMsg) bool {
		return m.T == "state" && m.Crashed && m.Error == why
	})
	if m.URL != url {
		t.Errorf("the state's address is %q, want %q", m.URL, url)
	}
	time.Sleep(10 * time.Second)
	if n := strings.Count(w.logText(), "the web process ended: "); n != 3 {
		t.Errorf("the web process ended %d times, want 3", n)
	}
}
