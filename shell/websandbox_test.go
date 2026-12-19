package shell

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/sandbox"
)

// The web view as the Shell starts it on the OnePlus 6T: in its sandbox
// (the web uid, namespaces, Landlock where the kernel has it, seccomp),
// with the 6T's options and no GPU (45 §14.29). make web-sandbox-test runs
// these in webview/sandbox.Containerfile's image, which has the phone's
// Mesa; PHONE_WEB_SANDBOX is the directory with phone-webview and
// phone-sandbox. Elsewhere they are skipped.

const webSandboxUID = 20001

type sandboxedWeb struct {
	t      *testing.T
	pid    int
	ctl    int
	log    string
	msgs   chan webMsg
	mu     sync.Mutex
	surf   map[int]*media.Surface // by view
	memory int64                  // the cgroup limit its tree would have
	// onSound, if set, takes phone-webview's sound and sound-close
	// messages as the Shell does, on read's goroutine.
	onSound func(w *sandboxedWeb, m webMsg)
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

// noLandlockEnv=1 in a sandboxed web's environment runs phone-sandbox
// through the test binary, which first makes the kernel one without
// Landlock for it, as Nura's is (not built): landlock_create_ruleset fails
// with ENOSYS.
const noLandlockEnv = "KARIO_TEST_NO_LANDLOCK"

func init() {
	if os.Getenv(noLandlockEnv) == "" {
		return
	}
	f := []unix.SockFilter{
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: 0}, // the call's number
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jf: 1, K: unix.SYS_LANDLOCK_CREATE_RULESET},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ERRNO | uint32(unix.ENOSYS)},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW},
	}
	prog := unix.SockFprog{Len: uint16(len(f)), Filter: &f[0]}
	err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0)
	if err == nil {
		_, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&prog)))
		if errno != 0 {
			err = errno
		}
	}
	if err == nil {
		env := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, noLandlockEnv+"=") })
		err = syscall.Exec(os.Args[1], os.Args[1:], env)
	}
	fmt.Fprintln(os.Stderr, "no Landlock:", err)
	os.Exit(126)
}

// startSandboxedWebIn starts it in the namespaces flags make; with
// CLONE_NEWNET in one holding only a loopback that is down, as a phone in
// airplane mode has no network (the permission kept).
func startSandboxedWebIn(t *testing.T, flags uintptr, extraEnv ...string) *sandboxedWeb {
	c := &Core{}
	c.cfg.SKU.MemoryMB = 2048 // the 6T's memory tier
	return startSandboxedWebFor(t, c, nil, flags, extraEnv...)
}

// startSandboxedWebFor starts it with the options c gives a's pages.
func startSandboxedWebFor(t *testing.T, c *Core, a *App, flags uintptr, extraEnv ...string) *sandboxedWeb {
	return startSandboxedWebGPU(t, c, a, flags, sandboxGPU{}, extraEnv...)
}

// sandboxGPU: the render node in the sandbox's policy (the Shell's webGPU)
// and the GPU asked for (--gpu), apart for a test of the one without the
// other.
type sandboxGPU struct{ policy, ask bool }

// startSandboxedWebGPU is startSandboxedWebFor with gpu.
func startSandboxedWebGPU(t *testing.T, c *Core, a *App, flags uintptr, gpu sandboxGPU, extraEnv ...string) *sandboxedWeb {
	dir := webSandboxDir(t)
	tmp := t.TempDir()
	data := webSandboxData(t, tmp)
	p := webPolicy(data, true, gpu.policy, webDecoder{})
	// dir is code, as /usr/lib/phone/bin on the phone: without it Landlock
	// refuses to run phone-webview.
	p.UID, p.Namespaces, p.Code = webSandboxUID, true, append(p.Code, dir)
	raw, _ := json.Marshal(p)
	args := append([]string{filepath.Join(dir, "phone-sandbox"), string(raw), filepath.Join(dir, "phone-webview")}, c.webArgs(a, gpu.ask)...)
	if slices.Contains(extraEnv, noLandlockEnv+"=1") {
		args = append([]string{os.Args[0]}, args...)
	}
	cmd := exec.Command(args[0], args[1:]...)
	// The image's WPE is built without WebKit's bubblewrap sandbox
	// (yocto/kas/webview.yml). Debian's has it, the app filter refuses the
	// namespaces it needs, and WebKit gives it up by itself only where it
	// sees /run/.containerenv, which the sandbox's empty /run hides.
	cmd.Env = append(append(webEnv(data, "en", "UTC"), "WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS=1"), extraEnv...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: flags, Pdeathsig: syscall.SIGKILL}
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	child := os.NewFile(uintptr(fds[1]), "webview-ctl-child")
	defer child.Close()
	cmd.ExtraFiles = []*os.File{child}
	w := &sandboxedWeb{t: t, ctl: fds[0], log: filepath.Join(tmp, "webview.log"), msgs: make(chan webMsg, 256), surf: map[int]*media.Surface{}, memory: c.webMemory(a)}
	lf, err := os.Create(w.log)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	cmd.Stdout, cmd.Stderr = lf, lf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w.pid = cmd.Process.Pid
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		syscall.Close(w.ctl)
		if t.Failed() {
			raw, _ := os.ReadFile(w.log)
			t.Logf("webview.log:\n%s", raw)
			// "signal: killed" is the cleanup's; anything else its own end.
			t.Logf("phone-webview: %v", cmd.ProcessState)
		}
	})
	go w.read()
	return w
}

// webSandboxData makes a web process's data directory in tmp, the web
// uid's, the way to it open to that uid.
func webSandboxData(t *testing.T, tmp string) string {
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
	return data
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
		w.mu.Lock()
		on := w.onSound
		w.mu.Unlock()
		if on != nil && (m.T == "sound" || m.T == "sound-close") {
			on(w, m)
		}
		w.msgs <- m
	}
}

// sendFile sends m with f's descriptor, as the Shell sends a ring; it may
// run on read's goroutine.
func (w *sandboxedWeb) sendFile(m map[string]any, f *os.File) error {
	raw, _ := json.Marshal(m)
	return syscall.Sendmsg(w.ctl, raw, syscall.UnixRights(int(f.Fd())), nil, 0)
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
	return serveTestPages(t, certs, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><meta name=viewport content="width=device-width"><title>Kario https test</title>
<body style="margin:0;background:#fff"><div style="background:#c33;height:60px"></div><h1>Secure page</h1>
<div style="background:linear-gradient(#36c,#3c6);height:200px;border-radius:20px;transform:rotate(3deg);opacity:.8"></div>`)
	})
}

// serveTestPages is serveTestHTTPS with h for the pages.
func serveTestPages(t *testing.T, certs map[string]tls.Certificate, h http.HandlerFunc) string {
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
	srv := &http.Server{TLSConfig: &tls.Config{GetCertificate: pick}, Handler: h}
	go func() { _ = srv.ServeTLS(ln, "", "") }()
	t.Cleanup(func() { _ = srv.Close() })
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	return port
}

// A local https page opens and paints at the 6T's size and scale, composed
// by Mesa's software rasterizer, asked for: no hardware or Zink attempt
// (the 6T's log had Zink failing without a Vulkan loader). The rasterizer
// is llvmpipe, as the image's Mesa with LLVM has it (yocto/kas/webview.yml),
// on a thread a big core, 4 at most (phone-webview.c).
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
	threads := fmt.Sprintf(", %d threads (LP_NUM_THREADS)", min(bigCores(cpuSysDir, runtime.NumCPU()), 4))
	l := w.logLine("phone-webview: Mesa's software rasterizer: ")
	if !strings.Contains(l, "rasterizer: llvmpipe (LLVM ") || !strings.HasSuffix(l, threads) {
		t.Errorf("webview.log's rasterizer: %q, want llvmpipe and %q", l, threads)
	}
	t.Logf("%s", l)
}

// On a kernel without Landlock (Nura's) the launcher mounts an empty /sys,
// read-only, in Landlock's place (17-app-sandbox.md §2): the web view
// opens and paints a page with it all the same.
func TestWebSandboxNoLandlock(t *testing.T) {
	w := startSandboxedWeb(t, noLandlockEnv+"=1")
	ca := trustedTestCA(t)
	port := serveTestHTTPS(t, map[string]tls.Certificate{"": ca.leaf(t, "127.0.0.1", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/mountinfo", w.pid))
	if err != nil {
		t.Fatal(err)
	}
	sys := ""
	for _, l := range strings.Split(string(raw), "\n") {
		// ID, parent, device, root, mount point, options, ... - type, ...
		if m := strings.Fields(l); len(m) > 5 && m[4] == "/sys" {
			if i := slices.Index(m, "-"); i > 5 && i+1 < len(m) {
				sys = m[i+1] + " " + m[5]
			}
		}
	}
	if fs, opts, _ := strings.Cut(sys, " "); fs != "tmpfs" || !slices.Contains(strings.Split(opts, ","), "ro") {
		t.Fatalf("the web process's /sys is %q, want an empty tmpfs, read-only", sys)
	}
	t.Logf("the web process's /sys: %s", sys)
	w.send(map[string]any{"t": "open", "view": 1, "url": "https://127.0.0.1:" + port + "/", "w": 456, "h": 512, "scale": 2})
	w.until(90*time.Second, "the loaded page's state", func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			t.Fatalf("the page did not load: %s", m.Error)
		}
		return m.T == "state" && !m.Loading && m.Title == "Kario https test"
	})
	w.painted(1, 90*time.Second)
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

// GStreamer without the plugin WebKit's media player cannot do without
// (autoaudiosink; here without any plugin): a page with a video crashed its
// web process at every reload, until reloading stopped. After the first
// crash phone-webview turns media off, and the page comes back with the
// video a plain element showing what it holds for browsers without video.
func TestWebSandboxVideoWithoutGStreamerPlugins(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			w.Header().Set("Content-Type", "video/webm")
			_, _ = w.Write(make([]byte, 4096))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><title>video</title>
<body style="margin:0;background:#fff;font:32px sans-serif"><video src="clip.webm" autoplay muted>This browser plays no video.</video>
<script>document.title = 'canPlayType' in document.querySelector('video') ? 'media' : 'no media'</script>`)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	w := startSandboxedWeb(t, "GST_PLUGIN_SYSTEM_PATH_1_0=/kario-no-gstreamer-plugins")
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": "http://" + ln.Addr().String() + "/", "w": 456, "h": 512, "scale": 2})
	w.until(120*time.Second, "the page without media", func(m webMsg) bool {
		if m.T == "state" && m.Crashed && strings.HasSuffix(m.Error, "Reloading stopped.") {
			t.Fatalf("the page crashed at every reload: %s", m.Error)
		}
		return m.T == "state" && !m.Loading && !m.Crashed && m.Title == "no media"
	})
	w.painted(1, 60*time.Second)
	log := w.logText()
	if n := strings.Count(log, "the web process ended: "); n != 1 {
		t.Errorf("the web process ended %d times, want once", n)
	}
	if !strings.Contains(log, "phone-webview: GStreamer has no autoaudiosink") {
		t.Errorf("webview.log does not say media is off")
	}
}

// new Audio() makes a real media element whether media is on or not, so
// with media off (GStreamer without autoaudiosink, as above) its player
// crashed the web process again at every reload, until reloading stopped.
// With media off it is the plain element an <audio> is then, and the page
// is told its sound cannot play.
func TestWebSandboxAudioWithoutGStreamerPlugins(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><title>sound</title>
<body style="margin:0;background:#fff;font:32px sans-serif"><p>This page plays a sound.</p><script>
try { new Audio('x.ogg').play().then(() => { document.title = 'played' }, e => { document.title = 'refused: ' + e.name }) }
catch (e) { document.title = 'error: ' + e.name }
</script>`)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	w := startSandboxedWeb(t, "GST_PLUGIN_SYSTEM_PATH_1_0=/kario-no-gstreamer-plugins")
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": "http://" + ln.Addr().String() + "/", "w": 456, "h": 512, "scale": 2})
	m := w.until(120*time.Second, "the page's script done", func(m webMsg) bool {
		if m.T == "state" && m.Crashed && strings.HasSuffix(m.Error, "Reloading stopped.") {
			t.Fatalf("the page crashed at every reload: %s", m.Error)
		}
		return m.T == "state" && !m.Loading && !m.Crashed && m.Title != "" && m.Title != "sound"
	})
	if want := "refused: NotSupportedError"; m.Title != want {
		t.Errorf("the page's sound: %q, want %q", m.Title, want)
	}
	w.painted(1, 60*time.Second)
	log := w.logText()
	if n := strings.Count(log, "the web process ended: "); n > 1 {
		t.Errorf("the web process ended %d times, want once at most", n)
	}
	if !strings.Contains(log, "phone-webview: GStreamer has no autoaudiosink") {
		t.Errorf("webview.log does not say media is off")
	}
}

// Web Audio takes GStreamer's autoaudiosink too, but goes without it: a
// page's AudioContext without one (no plugin at all, as above) leaves the
// web process alone, whether media is on or off.
func TestWebSandboxWebAudioWithoutGStreamerPlugins(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><title>web audio</title><body style="margin:0">
<button style="width:100%;height:100vh;border:0;background:#36c;color:#fff;font:32px sans-serif" onclick="start()">Play</button><script>
let said = 'ready'
function start() {
  try {
    const ctx = new AudioContext(), o = ctx.createOscillator()
    o.connect(ctx.destination)
    o.start()
    ctx.resume().then(() => { said = 'web audio ' + ctx.state }, e => { said = 'web audio refused: ' + e.name })
    setTimeout(() => { if (said == 'ready') said = 'web audio ' + ctx.state }, 2000)
  } catch (e) { said = 'no web audio: ' + e.name }
}
setInterval(() => { document.title = said }, 200)
</script>`)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	w := startSandboxedWeb(t, "GST_PLUGIN_SYSTEM_PATH_1_0=/kario-no-gstreamer-plugins")
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": "http://" + ln.Addr().String() + "/", "w": 128, "h": 128, "scale": 1})
	crashed := func(m webMsg) {
		if m.T == "state" && m.Crashed {
			t.Fatalf("the web process ended: %s", m.Error)
		}
	}
	w.until(60*time.Second, "the loaded page's state", func(m webMsg) bool {
		crashed(m)
		return m.T == "state" && !m.Loading && m.Title == "ready"
	})
	w.painted(1, 60*time.Second)
	w.send(map[string]any{"t": "tap", "view": 1, "x": 64, "y": 64})
	m := w.until(30*time.Second, "what the page's Web Audio did", func(m webMsg) bool {
		crashed(m)
		return m.T == "state" && m.Title != "ready" && m.Title != "web audio"
	})
	time.Sleep(2 * time.Second)
	if n := strings.Count(w.logText(), "the web process ended: "); n != 0 {
		t.Errorf("the web process ended %d times", n)
	}
	t.Logf("the page's Web Audio without autoaudiosink: %s", m.Title)
}

// soundPlayed is a page's sound played to its end: where the page says it
// ended, in seconds, and the time it took from the tap; origin is the
// page's.
type soundPlayed struct {
	w      *sandboxedWeb
	ended  float64
	took   time.Duration
	origin string
}

// soundPage is how a page plays its sound: muted, its element muted;
// shell, if set, takes phone-webview's sound and sound-close messages as
// the Shell does (else they go unanswered, as by a Shell from before the
// route to phone-audiod); env, the web process's.
type soundPage struct {
	muted bool
	shell func(w *sandboxedWeb, m webMsg)
	env   []string
}

// soundFailed fails the test on a state saying the page's sound did not
// play.
func soundFailed(t *testing.T, m webMsg) {
	t.Helper()
	if m.T == "state" && (m.Crashed || strings.HasPrefix(m.Title, "refused ") || strings.HasPrefix(m.Title, "error ")) {
		t.Fatalf("the page's sound did not play: title %q, error %q", m.Title, m.Error)
	}
}

// playSoundPage plays name to its end; see startSoundPage.
func playSoundPage(t *testing.T, name string, o soundPage) soundPlayed {
	t.Helper()
	w, origin, tapped := startSoundPage(t, name, o)
	m := w.until(60*time.Second, "the page's sound played to its end", func(m webMsg) bool {
		soundFailed(t, m)
		return m.T == "state" && strings.HasPrefix(m.Title, "ended at ")
	})
	took := time.Since(tapped)
	if n := strings.Count(w.logText(), "the web process ended: "); n != 0 {
		t.Errorf("the web process ended %d times", n)
	}
	ended, err := strconv.ParseFloat(strings.Fields(strings.TrimPrefix(m.Title, "ended at "))[0], 64)
	if err != nil {
		t.Fatalf("the page's sound: %q", m.Title)
	}
	return soundPlayed{w: w, ended: ended, took: took, origin: origin}
}

// startSoundPage starts playing name (in PHONE_WEB_SANDBOX) at a tap on a
// page, in a sandboxed web with the phone's GStreamer plugins (the sandbox
// image's /usr/lib/kario-gst-phone), and returns the web, the page's
// origin and the tap's time. The page's title says what its element did
// ("playing 0.4", "ended at 1.0", "paused at 0.6"); another tap plays it
// again, and the title then ends in " #2".
func startSoundPage(t *testing.T, name string, o soundPage) (*sandboxedWeb, string, time.Time) {
	t.Helper()
	sound, err := os.ReadFile(filepath.Join(webSandboxDir(t), name))
	if err != nil {
		t.Fatalf("%v (make web-sandbox-test copies it there)", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	attr := ""
	if o.muted {
		attr += " muted"
	}
	page := `<!doctype html><title>sound</title><body style="margin:0">
<button style="width:100%;height:100vh;border:0;background:#36c;color:#fff;font:32px sans-serif" onclick="start()">Play</button>
<audio id=a src=` + name + attr + `></audio><script>
const a = document.getElementById('a')
let said = 'ready', plays = 0
function start() { a.play().catch(e => { said = 'refused ' + e.name }) }
a.onended = () => { plays++; said = 'ended at ' + a.currentTime.toFixed(1) + (plays > 1 ? ' #' + plays : '') }
a.onpause = () => { if (!a.ended) said = 'paused at ' + a.currentTime.toFixed(1) }
a.onerror = () => { said = 'error ' + a.error.code }
setInterval(() => { document.title = said == 'ready' && !a.paused ? 'playing ' + a.currentTime.toFixed(1) : said }, 200)
</script>`
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+name {
			w.Header().Set("Content-Type", "audio/ogg")
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(sound))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, page)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	w := startSandboxedWeb(t, append([]string{"GST_PLUGIN_SYSTEM_PATH_1_0=/usr/lib/kario-gst-phone", "GST_DEBUG=2"}, o.env...)...)
	w.mu.Lock()
	w.onSound = o.shell
	w.mu.Unlock()
	origin := "http://" + ln.Addr().String()
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": origin + "/", "w": 128, "h": 128, "scale": 1})
	w.until(60*time.Second, "the loaded page's state", func(m webMsg) bool {
		soundFailed(t, m)
		return m.T == "state" && !m.Loading && m.Title == "ready"
	})
	w.painted(1, 60*time.Second)
	tapped := time.Now()
	w.send(map[string]any{"t": "tap", "view": 1, "x": 64, "y": 64})
	return w, origin, tapped
}

// soundLines are webview.log's lines of kariosink, of phone-webview's
// about sound and of the fake phone-audiod.
func (w *sandboxedWeb) soundLines() []string {
	var out []string
	for _, l := range strings.Split(w.logText(), "\n") {
		if strings.Contains(l, "kariosink") || strings.Contains(l, "fake audiod") || strings.Contains(l, "audio device") ||
			(strings.HasPrefix(l, "phone-webview: ") && strings.Contains(l, "sound")) {
			out = append(out, l)
		}
	}
	return out
}

// shellRings is the Shell and phone-audiod for a page's sound: each sound
// gets a ring as phone-audiod makes them (2 s), read at its pace as
// phone-audiod reads one, until it is finished and empty; stop, if set,
// is where the reading stops, as phone-audiod stops reading a stream it
// pauses (another took the media focus, the user paused it).
type shellRings struct {
	t    *testing.T
	stop int
	quit chan struct{}
	mu   sync.Mutex
	got  []webMsg // sound and sound-close, in order
	ring map[int]*shellRing
}

type shellRing struct {
	buf        *audio.RingBuf
	read       []int16
	closed     bool // sound-close came
	done       bool // finished and read to its end
	finishedAt int  // len(read) when it was first seen finished, -1 before
}

func newShellRings(t *testing.T, stop int) *shellRings {
	s := &shellRings{t: t, stop: stop, quit: make(chan struct{}), ring: map[int]*shellRing{}}
	t.Cleanup(func() { close(s.quit) })
	return s
}

func (s *shellRings) answer(w *sandboxedWeb, m webMsg) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, m)
	if m.T == "sound-close" {
		if r := s.ring[m.ID]; r != nil {
			r.closed = true
		}
		return
	}
	f, err := audio.NewRingFile("a"+strconv.Itoa(m.ID), audio.Rate*2)
	if err != nil {
		s.t.Error(err)
		return
	}
	defer f.Close()
	buf, err := audio.MapRing(f)
	if err != nil {
		s.t.Error(err)
		return
	}
	r := &shellRing{buf: buf, finishedAt: -1}
	s.ring[m.ID] = r
	go s.play(r)
	if err := w.sendFile(map[string]any{"t": "ring", "view": m.View, "id": m.ID}, f); err != nil {
		s.t.Errorf("the ring of sound %d not sent: %v", m.ID, err)
	}
}

func (s *shellRings) play(r *shellRing) {
	tick := time.NewTicker(time.Second / 50)
	defer tick.Stop()
	defer r.buf.Close()
	buf := make([]int16, audio.Rate/50)
	for {
		select {
		case <-s.quit:
			return
		case <-tick.C:
		}
		s.mu.Lock()
		if s.stop == 0 || len(r.read) < s.stop {
			finished := r.buf.Finished()
			n := r.buf.Read(buf)
			r.read = append(r.read, buf[:n]...)
			if finished && r.finishedAt < 0 {
				r.finishedAt = len(r.read) - n
			}
			r.done = finished && n == 0
		}
		done := r.done
		s.mu.Unlock()
		if done {
			return
		}
	}
}

// sounds are the sound messages phone-webview sent (sound or sound-close).
func (s *shellRings) sounds(t string) []webMsg {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []webMsg
	for _, m := range s.got {
		if m.T == t {
			out = append(out, m)
		}
	}
	return out
}

// played waits for sound id's ring to be finished and read to its end, and
// returns what was read from it.
func (s *shellRings) played(t *testing.T, id int, w *sandboxedWeb) *shellRing {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		s.mu.Lock()
		r := s.ring[id]
		done := r != nil && r.done
		s.mu.Unlock()
		if done {
			return r
		}
		if time.Now().After(end) {
			t.Fatalf("sound %d's ring was not finished and played to its end (a ring: %v); webview.log:\n%s", id, r != nil, strings.Join(w.soundLines(), "\n"))
		}
	}
}

// toneHeard is the sound read from a ring: from its first sample at -40
// dBFS or louder to its last (span frames), its peak, at peakAt frames
// from its start, and its pitch by zero crossings.
type toneHeard struct {
	span, peak, peakAt int
	hz                 float64
}

func heardTone(read []int16) toneHeard {
	var h toneHeard
	first, last, cross, crossFirst, crossLast := -1, -1, 0, 0, 0
	for i, v := range read {
		if i > 0 && (v < 0) != (read[i-1] < 0) {
			cross++
		}
		a := int(v)
		if a < 0 {
			a = -a
		}
		if a < 328 {
			continue
		}
		if first < 0 {
			first, crossFirst = i, cross
		}
		if a > h.peak {
			h.peak, h.peakAt = a, i-first
		}
		last, crossLast = i, cross
	}
	if first < 0 {
		return h
	}
	h.span = last - first + 1
	h.hz = float64(crossLast-crossFirst) / 2 / (float64(h.span) / audio.Rate)
	return h
}

// A page's sound from a Shell from before the route to phone-audiod, which
// does not answer phone-webview's sound: kariosink opens and asks for a
// ring, phone-webview asks the Shell for the page's origin, hears nothing
// in 1.5 s and answers the sink none, which discards the sound at its pace:
// the sound plays to its end, silent, and the web process stays. The next
// sound is not asked of that Shell again but goes silent at once.
func TestWebSandboxSoundWithAShellThatDoesNotAnswer(t *testing.T) {
	var mu sync.Mutex
	var got []webMsg
	p := playSoundPage(t, "tone660.ogg", soundPage{shell: func(w *sandboxedWeb, m webMsg) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, m)
	}})
	log := p.w.logText()
	if strings.Contains(log, "no sound socket") || strings.Contains(log, "fake audiod") {
		t.Errorf("kariosink did not open on phone-webview's socket; webview.log:\n%s", strings.Join(p.w.soundLines(), "\n"))
	}
	if !strings.Contains(log, "phone-webview: the shell did not answer sound 1 within 1500 ms") {
		t.Errorf("phone-webview does not say the Shell did not answer; webview.log:\n%s", strings.Join(p.w.soundLines(), "\n"))
	}
	p.w.send(map[string]any{"t": "tap", "view": 1, "x": 64, "y": 64})
	p.w.until(30*time.Second, "the sound played again", func(m webMsg) bool {
		return m.T == "state" && strings.HasPrefix(m.Title, "ended at ") && strings.HasSuffix(m.Title, " #2")
	})
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[0].T != "sound" || got[0].ID != 1 || got[0].View != 1 || got[0].Origin != p.origin ||
		got[1].T != "sound-close" || got[1].ID != 1 {
		t.Errorf("the Shell was told %+v, want sound 1 of view 1 of %s and its close", got, p.origin)
	}
	t.Logf("the page's sound ended at %.1f s, %v after the tap; webview.log:\n%s", p.ended, p.took.Round(time.Millisecond), strings.Join(p.w.soundLines(), "\n"))
}

// A page's sound through the Shell's route: phone-webview asks the Shell
// for a ring with the page's origin, the ring the Shell sends back (one of
// phone-audiod's) gets all of the sound at its level and pitch, read at its
// pace, and as the sound ends the sink finishes the ring and phone-webview
// tells the Shell it is over. Played again it asks for another. Vorbis and
// Opus, in Ogg.
func TestWebSandboxSoundThroughTheShell(t *testing.T) {
	for _, k := range []struct {
		file string
		hz   float64
	}{{"tone660.ogg", 660}, {"tone520.opus", 520}} {
		t.Run(k.file, func(t *testing.T) {
			s := newShellRings(t, 0)
			p := playSoundPage(t, k.file, soundPage{shell: s.answer})
			heard := func(play string, id int) {
				t.Helper()
				r := s.played(t, id, p.w)
				s.mu.Lock()
				h := heardTone(r.read)
				read, finishedAt := len(r.read), r.finishedAt
				s.mu.Unlock()
				t.Logf("%s: sound %d's ring: %d frames read, the sound %d frames (%.3f s), peak %d at %.1f ms into it, %.0f Hz, finished at frame %d",
					play, id, read, h.span, float64(h.span)/audio.Rate, h.peak, float64(h.peakAt)*1000/audio.Rate, h.hz, finishedAt)
				if want := p.ended * audio.Rate; math.Abs(float64(h.span)-want) > want/10 {
					t.Errorf("%s: the sound is %d frames, want %.0f (the page's %.1f s) within 10%%", play, h.span, want, p.ended)
				}
				if h.peak < 1600 || math.Abs(h.hz-k.hz) > k.hz*0.03 {
					t.Errorf("%s: the sound is not the tone: peak %d, %.0f Hz", play, h.peak, h.hz)
				}
			}
			heard("played", 1)
			p.w.send(map[string]any{"t": "tap", "view": 1, "x": 64, "y": 64})
			p.w.until(30*time.Second, "the sound played again", func(m webMsg) bool {
				return m.T == "state" && strings.HasPrefix(m.Title, "ended at ") && strings.HasSuffix(m.Title, " #2")
			})
			heard("played again", 2)
			for end := time.Now().Add(5 * time.Second); len(s.sounds("sound-close")) < 2 && time.Now().Before(end); {
				time.Sleep(50 * time.Millisecond)
			}
			opened, closed := s.sounds("sound"), s.sounds("sound-close")
			if len(opened) != 2 || len(closed) != 2 {
				t.Fatalf("phone-webview sent sound %+v and sound-close %+v, want two of each", opened, closed)
			}
			for i, m := range opened {
				if m.ID != i+1 || m.View != 1 || m.Origin != p.origin || closed[i].ID != i+1 {
					t.Errorf("sound %+v, its close %+v: want sound %d of view 1 of %s", m, closed[i], i+1, p.origin)
				}
			}
			if log := p.w.logText(); !strings.Contains(log, "phone-webview: view 1: sound 1 (pid ") || !strings.Contains(log, ") plays into the shell's ring") {
				t.Errorf("webview.log does not say the sound plays into the Shell's ring:\n%s", strings.Join(p.w.soundLines(), "\n"))
			}
		})
	}
}

// phone-audiod stops reading a page's stream it pauses (a call took the
// media focus, the user paused it in the media controls): kariosink finds
// no room in the ring for 2 s and gives the ring back stalled; phone-webview
// tells the Shell the sound is over and pauses the page's media: the page
// sees its sound paused where it was, does not play on silently to its
// end, and asks for no ring until played again, when it gets another.
func TestWebSandboxStalledSoundPausesThePage(t *testing.T) {
	s := newShellRings(t, audio.Rate/2)
	w, _, tapped := startSoundPage(t, "tone660.ogg", soundPage{shell: s.answer})
	m := w.until(30*time.Second, "the page paused", func(m webMsg) bool {
		soundFailed(t, m)
		if m.T == "state" && strings.HasPrefix(m.Title, "ended at ") {
			t.Fatalf("the page played on to the end of its sound: %q; webview.log:\n%s", m.Title, strings.Join(w.soundLines(), "\n"))
		}
		return m.T == "state" && strings.HasPrefix(m.Title, "paused at ")
	})
	took := time.Since(tapped)
	at, _ := strconv.ParseFloat(strings.TrimPrefix(m.Title, "paused at "), 64)
	t.Logf("%q %v after the tap; webview.log:\n%s", m.Title, took.Round(time.Millisecond), strings.Join(w.soundLines(), "\n"))
	if at < 0.4 || at > 0.9 {
		t.Errorf("the page paused at %.1f s, want where the reading stopped (0.5 s and what waited in the ring)", at)
	}
	if took < 2*time.Second {
		t.Errorf("the page paused %v after the tap, before the sink could have waited 2 s", took)
	}
	if !strings.Contains(w.logText(), "kariosink: phone-audiod read none of the page's sound for 2000 ms") {
		t.Error("webview.log does not have kariosink giving the ring back")
	}
	time.Sleep(2 * time.Second)
	opened, closed := s.sounds("sound"), s.sounds("sound-close")
	if len(opened) != 1 || len(closed) != 1 || closed[0].ID != 1 {
		t.Errorf("phone-webview sent sound %+v and sound-close %+v, want sound 1 and its close", opened, closed)
	}
	s.mu.Lock()
	r := s.ring[1]
	finished := r != nil && r.buf.Finished()
	s.mu.Unlock()
	if !finished {
		t.Error("the ring was not finished as it was given back")
	}
	if !strings.Contains(w.logText(), "phone-webview: view 1: its media paused, as its sound was not read") {
		t.Error("webview.log does not have phone-webview pausing the page's media")
	}

	w.send(map[string]any{"t": "tap", "view": 1, "x": 64, "y": 64})
	w.until(30*time.Second, "the sound played again to its end", func(m webMsg) bool {
		soundFailed(t, m)
		return m.T == "state" && strings.HasPrefix(m.Title, "ended at ")
	})
	if opened := s.sounds("sound"); len(opened) != 2 || opened[1].ID != 2 {
		t.Errorf("phone-webview sent sound %+v, want sound 1 and, played again, sound 2", opened)
	}
	if n := strings.Count(w.logText(), "the web process ended: "); n != 0 {
		t.Errorf("the web process ended %d times", n)
	}
}

var fakeAudiodHeard = regexp.MustCompile(`fake audiod: ring \d+ \(pid (-?\d+)\) (given back|left as its connection ended): (\d+) frames read, the sound from frame (\d+) for (\d+) frames, peak (\d+), rms (\d+), (\d+) Hz`)

// With phone-webview's sound socket (served here by the debug word
// fake-audiod's fake phone-audiod) a page's sound goes through kariosink
// into a ring of phone-audiod's: all of it, at its level and pitch, and
// the ring is given back as the sound ends, though WebKit keeps the ended
// element's pipeline; played again, it takes another. Vorbis and Opus, in
// Ogg.
func TestWebSandboxSoundToTheRing(t *testing.T) {
	for _, k := range []struct {
		file string
		hz   float64
	}{{"tone660.ogg", 660}, {"tone520.opus", 520}} {
		t.Run(k.file, func(t *testing.T) {
			p := playSoundPage(t, k.file, soundPage{env: []string{"PHONE_WEBVIEW_DEBUG=fake-audiod"}})
			given := func(n int) [][]string {
				for end := time.Now().Add(5 * time.Second); ; time.Sleep(200 * time.Millisecond) {
					if h := fakeAudiodHeard.FindAllStringSubmatch(p.w.logText(), -1); len(h) >= n || time.Now().After(end) {
						return h
					}
				}
			}
			heard := func(play string, h []string) {
				t.Helper()
				n := func(i int) float64 { v, _ := strconv.ParseFloat(h[i], 64); return v }
				read, span, peak, rms, hz := n(3), n(5), n(6), n(7), n(8)
				t.Logf("%s: the ring %s: %.0f frames read, the sound %.0f frames (%.3f s), peak %.0f, rms %.0f, %.0f Hz, from pid %s",
					play, h[2], read, span, span/48000, peak, rms, hz, h[1])
				if h[2] != "given back" {
					t.Errorf("%s: the ring %s", play, h[2])
				}
				if want := p.ended * 48000; math.Abs(span-want) > want/10 {
					t.Errorf("%s: the sound is %.0f frames, want %.0f (the page's %.1f s) within 10%%", play, span, want, p.ended)
				}
				if peak < 1600 || rms < 800 {
					t.Errorf("%s: the sound is not the tone: peak %.0f, rms %.0f", play, peak, rms)
				}
				if math.Abs(hz-k.hz) > k.hz*0.03 {
					t.Errorf("%s: the sound is at %.0f Hz, want %.0f", play, hz, k.hz)
				}
			}
			t.Logf("ended at %.1f s, %v after the tap", p.ended, p.took.Round(time.Millisecond))
			h := given(1)
			if len(h) < 1 {
				t.Fatalf("the ring was not given back at the sound's end; webview.log:\n%s", strings.Join(p.w.soundLines(), "\n"))
			}
			heard("played", h[0])
			p.w.send(map[string]any{"t": "tap", "view": 1, "x": 64, "y": 64})
			p.w.until(30*time.Second, "the sound played again", func(m webMsg) bool {
				return m.T == "state" && strings.HasPrefix(m.Title, "ended at ") && strings.HasSuffix(m.Title, " #2")
			})
			if h = given(2); len(h) < 2 {
				t.Fatalf("played again, the sound's ring was not given back; webview.log:\n%s", strings.Join(p.w.soundLines(), "\n"))
			}
			heard("played again", h[1])
			if n := strings.Count(p.w.logText(), ") handed out"); n != 2 {
				t.Errorf("%d rings handed out, want 2; webview.log:\n%s", n, strings.Join(p.w.soundLines(), "\n"))
			}
		})
	}
}

// A muted element's sound takes no ring, whose stream would take the media
// focus: a muted video playing by itself would stop the user's music. It
// plays at its pace all the same.
func TestWebSandboxMutedSoundTakesNoRing(t *testing.T) {
	p := playSoundPage(t, "tone660.ogg", soundPage{muted: true, env: []string{"PHONE_WEBVIEW_DEBUG=fake-audiod"}})
	time.Sleep(time.Second)
	log := p.w.logText()
	if !strings.Contains(log, "fake audiod: pid ") {
		t.Fatalf("kariosink did not connect to the fake phone-audiod; webview.log:\n%s", strings.Join(p.w.soundLines(), "\n"))
	}
	if strings.Contains(log, ") handed out") {
		t.Errorf("a muted sound took a ring; webview.log:\n%s", strings.Join(p.w.soundLines(), "\n"))
	}
	if p.took < time.Duration(p.ended*0.8*float64(time.Second)) {
		t.Errorf("%.1f s of sound played in %v", p.ended, p.took)
	}
}

// A WebM plays on the 6T's Mesa (softpipe) with GStreamer's GL plugin there,
// as the image's base set has it. WebKit's GL video sink made GStreamer's GL
// upload abort on softpipe, so every video page crashed its web process; and
// a video WebKit downloads whole (preload=auto, not looping) failed, its
// buffer file refused under /var/tmp.
func TestWebSandboxVideoPlays(t *testing.T) {
	clip, err := os.ReadFile(filepath.Join(webSandboxDir(t), "clip.webm"))
	if err != nil {
		t.Fatalf("%v (make web-sandbox-test copies cmd/phone-chatsrv/testdata/clip.webm there)", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/clip.webm" {
			http.ServeContent(w, r, "clip.webm", time.Time{}, bytes.NewReader(clip))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><title>video</title>
<body style="margin:0;background:#fff"><video src="clip.webm" preload="auto" autoplay muted style="width:100%"></video><script>
const v = document.querySelector('video')
const say = () => { document.title = v.error ? 'video error ' + v.error.code + ': ' + v.error.message : v.currentTime > 0.5 && v.readyState >= 2 ? 'played' : 'loading' }
v.addEventListener('error', say)
setInterval(say, 200)
</script>`)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	w := startSandboxedWeb(t)
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": "http://" + ln.Addr().String() + "/", "w": 456, "h": 512, "scale": 2})
	w.until(90*time.Second, "the video played", func(m webMsg) bool {
		if m.T == "state" && (m.Crashed || strings.HasPrefix(m.Title, "video error")) {
			t.Fatalf("the video does not play: title %q, error %q", m.Title, m.Error)
		}
		return m.T == "state" && m.Title == "played"
	})
	if n := strings.Count(w.logText(), "the web process ended: "); n != 0 {
		t.Errorf("the web process ended %d times", n)
	}
}

// The phone's GStreamer plugins alone (the container's
// /usr/lib/kario-gst-phone, the image's: yocto/kas/webview.yml) play a
// progressive WebM: VP8, and VP9 with Opus sound. They had no WebM demuxer
// and no VP8 or VP9 decoder, so no web video played: "Missing decoder:
// WebM". H.264 and HEVC are refused, as on a phone without a video
// decoder (the container has none: TestWebSandboxMP4Pages), and AV1.
func TestWebSandboxWebMWithThePhonesPlugins(t *testing.T) {
	dir := webSandboxDir(t)
	clips := map[string][]byte{}
	for _, f := range []string{"clip.webm", "clip-vp9.webm"} {
		raw, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatalf("%v (make web-sandbox-test copies cmd/phone-chatsrv/testdata/%s there)", err, f)
		}
		clips["/"+f] = raw
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if clip, ok := clips[r.URL.Path]; ok {
			w.Header().Set("Content-Type", "video/webm")
			http.ServeContent(w, r, r.URL.Path, time.Time{}, bytes.NewReader(clip))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><title>webm</title>
<body style="margin:0;background:#fff"><video src="clip.webm" preload="auto" autoplay muted style="width:50%"></video><video src="clip-vp9.webm" preload="auto" autoplay muted style="width:50%"></video><script>
const v = [...document.querySelectorAll('video')]
const want = {'video/webm; codecs="vp8, vorbis"': 'probably', 'video/webm; codecs="vp9, opus"': 'probably',
  'video/mp4; codecs="avc1.42E01E, mp4a.40.2"': '', 'video/mp4; codecs="hvc1.1.6.L93.B0"': '', 'video/webm; codecs="av01.0.05M.08"': ''}
const say = () => {
  const bad = v.find(e => e.error)
  if (bad) { document.title = bad.getAttribute('src') + ': video error ' + bad.error.code + ': ' + bad.error.message; return }
  if (!v.every(e => e.currentTime > 0.5 && e.readyState >= 2)) { document.title = 'loading'; return }
  const wrong = Object.entries(want).filter(([type, answer]) => v[0].canPlayType(type) != answer)
  document.title = 'played' + wrong.map(([type]) => '; canPlayType(' + type + ') is "' + v[0].canPlayType(type) + '"').join('')
}
v.forEach(e => e.addEventListener('error', say))
setInterval(say, 200)
</script>`)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	w := startSandboxedWeb(t, "GST_PLUGIN_SYSTEM_PATH_1_0=/usr/lib/kario-gst-phone", "GST_DEBUG=2")
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": "http://" + ln.Addr().String() + "/", "w": 456, "h": 512, "scale": 2})
	m := w.until(90*time.Second, "both videos played", func(m webMsg) bool {
		if m.T == "state" && (m.Crashed || strings.Contains(m.Title, "video error")) {
			var missing string
			for _, l := range strings.Split(w.logText(), "\n") {
				if strings.Contains(l, "Missing") {
					missing = l
					break
				}
			}
			t.Fatalf("the WebM does not play with the phone's plugins: title %q, error %q; webview.log: %s", m.Title, m.Error, missing)
		}
		return m.T == "state" && strings.HasPrefix(m.Title, "played")
	})
	if m.Title != "played" {
		t.Errorf("the phone's plugins: %s", m.Title)
	}
	if n := strings.Count(w.logText(), "the web process ended: "); n != 0 {
		t.Errorf("the web process ended %d times", n)
	}
}

// wavTone is secs of a quiet 440 Hz tone, 8 kHz 8-bit mono PCM in a WAV.
func wavTone(secs int) []byte {
	const rate = 8000
	n := rate * secs
	b := make([]byte, 44, 44+n)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(36+n))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1) // PCM
	binary.LittleEndian.PutUint16(b[22:], 1) // mono
	binary.LittleEndian.PutUint32(b[24:], rate)
	binary.LittleEndian.PutUint32(b[28:], rate) // bytes a second
	binary.LittleEndian.PutUint16(b[32:], 1)    // bytes a sample
	binary.LittleEndian.PutUint16(b[34:], 8)    // bits a sample
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(n))
	for i := range n {
		b = append(b, byte(128+16*math.Sin(2*math.Pi*440*float64(i)/rate)))
	}
	return b
}

// A hidden view's page plays its sound on: the Shell hides every view
// while the screen is dark (webDark), and a page playing a video's or a
// radio's sound there must not fall silent. WebKit pauses a hidden page's
// silent playback (a muted element) until it is shown, never its audible
// playback. Sound starts at a tap, as WebKit lets a page play it only
// after one (WebKitWebsitePolicies' autoplay).
func TestWebSandboxHiddenPageKeepsItsSound(t *testing.T) {
	tone := wavTone(60)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/tone.wav" {
			http.ServeContent(w, r, "tone.wav", time.Time{}, bytes.NewReader(tone))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><title>sound</title><body style="margin:0">
<button style="width:100%;height:100vh;border:0;background:#36c;color:#fff;font:32px sans-serif" onclick="start()">Play</button>
<audio id=loud src=tone.wav></audio><audio id=quiet src=tone.wav muted></audio><script>
const loud = document.getElementById('loud'), quiet = document.getElementById('quiet')
let refused = ''
function start() { for (const a of [loud, quiet]) a.play().catch(e => { refused = e.name }) }
const say = a => a.error ? 'error ' + a.error.code : (a.paused ? 'paused ' : 'playing ') + a.currentTime.toFixed(1)
setInterval(() => { document.title = refused ? 'refused ' + refused : 'loud ' + say(loud) + ' quiet ' + say(quiet) }, 200)
</script>`)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	w := startSandboxedWeb(t)
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": "http://" + ln.Addr().String() + "/", "w": 128, "h": 128, "scale": 1})
	w.until(90*time.Second, "the loaded page's state", func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			t.Fatalf("the page did not load: %s", m.Error)
		}
		return m.T == "state" && !m.Loading && strings.HasPrefix(m.Title, "loud ")
	})
	w.painted(1, 60*time.Second)
	w.send(map[string]any{"t": "tap", "view": 1, "x": 64, "y": 64})
	said := regexp.MustCompile(`^loud (playing|paused) ([0-9.]+) quiet (playing|paused) ([0-9.]+)$`)
	type playing struct {
		loud, quiet     bool
		loudAt, quietAt float64
	}
	next := func(d time.Duration, what string, ok func(playing) bool) playing {
		t.Helper()
		var p playing
		w.until(d, what, func(m webMsg) bool {
			if m.T == "state" && (m.Crashed || strings.HasPrefix(m.Title, "refused ") || strings.Contains(m.Title, " error ")) {
				t.Fatalf("the page's sound does not play: title %q, error %q", m.Title, m.Error)
			}
			s := said.FindStringSubmatch(m.Title)
			if m.T != "state" || s == nil {
				return false
			}
			p.loud, p.quiet = s[1] == "playing", s[3] == "playing"
			p.loudAt, _ = strconv.ParseFloat(s[2], 64)
			p.quietAt, _ = strconv.ParseFloat(s[4], 64)
			return ok(p)
		})
		return p
	}
	before := next(90*time.Second, "both elements playing", func(p playing) bool {
		return p.loud && p.quiet && p.loudAt >= 0.5 && p.quietAt >= 0.5
	})
	w.send(map[string]any{"t": "show", "view": 1, "visible": false})
	hidden := time.Now()
	var last playing
	titles := 0
	for time.Since(hidden) < 4*time.Second {
		last = next(5*time.Second, "a new title (the time its sound is at), hidden", func(playing) bool { return true })
		titles++
		if !last.loud {
			t.Fatalf("hidden, the page's audible element stopped: %+v (shown: %+v)", last, before)
		}
	}
	if played := last.loudAt - before.loudAt; played < 3 {
		t.Errorf("hidden for 4 s, the page's audible element played %.1f s of its sound, want 3 or more", played)
	}
	t.Logf("hidden 4 s: the audible element played from %.1f to %.1f s; the muted one %s at %.1f (from %.1f); %d titles from a 200 ms timer",
		before.loudAt, last.loudAt, map[bool]string{true: "playing", false: "paused"}[last.quiet], last.quietAt, before.quietAt, titles)
	w.send(map[string]any{"t": "show", "view": 1, "visible": true})
	next(10*time.Second, "both elements playing, shown again", func(p playing) bool {
		return p.loud && p.quiet && p.loudAt > last.loudAt
	})
}

// An animated page's frames come no faster than the panel refreshes: a CSS
// animation runs in WebKit's compositor, which draws the next frame as soon
// as the last is complete, and a small view on Mesa's software rasterizer
// can draw hundreds a second. Opened without the panel's rate (a Shell
// from before it was given), they go at 60 a second.
func TestWebSandboxFramesPaced(t *testing.T) {
	_, r := spinningPage(t, nil)
	if rate := r.rate(2*time.Second, 4*time.Second); rate < 10 || rate > 66 {
		t.Errorf("the spinning page drew %.0f frames a second, want 10 to 66 (the panels' 60)", rate)
	}
}

// A page's frames go as the renderer shows them (the Shell's presented):
// on a 120 Hz panel (the simulated one, --panel sim) up to 120 a second,
// not 60; on a 50 Hz one no more than 50.
func TestWebSandboxFramesFollowThePanel(t *testing.T) {
	w, r := spinningPage(t, map[string]any{"hz": 120, "presented": true})
	p := w.simPanel(t, r)
	p.present(120)
	if rate := r.rate(time.Second, 4*time.Second); rate < 70 || rate > 126 {
		t.Errorf("shown on a 120 Hz panel, the spinning page drew %.0f frames a second, want 70 to 126", rate)
	}
	w.send(map[string]any{"t": "panel", "view": 1, "hz": 50, "presented": true})
	p.present(50)
	if rate := r.rate(time.Second, 4*time.Second); rate < 30 || rate > 52 {
		t.Errorf("shown on a 50 Hz panel, the spinning page drew %.0f frames a second, want 30 to 52", rate)
	}
}

// A renderer that stops saying it showed the page's frames (headless, the
// view off its panel, the Shell busy): the frames stop for a moment, then
// go by the panel's rate the Shell gave (50 Hz), not 60; once it says
// again, they go as it shows them (25 a second, a renderer showing every
// other refresh). Hidden, the view completes no frame; shown again, its
// frames come again.
func TestWebSandboxFramesWithoutPresenting(t *testing.T) {
	w, r := spinningPage(t, map[string]any{"hz": 50, "presented": true})
	p := w.simPanel(t, r)
	p.present(25)
	if rate := r.rate(time.Second, 3*time.Second); rate < 15 || rate > 27 {
		t.Errorf("shown 25 times a second, the spinning page drew %.0f frames a second, want 15 to 27", rate)
	}

	p.present(0)
	stopped := time.Now()
	time.Sleep(time.Second)
	fs := r.frames(stopped.Add(-200*time.Millisecond), time.Now())
	var gap time.Duration
	for k := 1; k < len(fs); k++ {
		gap = max(gap, fs[k].Sub(fs[k-1]))
	}
	if gap < 90*time.Millisecond {
		t.Errorf("no longer shown, the frames went on without a pause (the longest gap %v), want one of about 100 ms", gap.Round(time.Millisecond))
	}
	if rate := r.rate(0, 3*time.Second); rate < 35 || rate > 52 {
		t.Errorf("no longer shown, the spinning page drew %.0f frames a second, want 35 to 52 (the panel's 50)", rate)
	}
	if l := w.logLine("phone-webview: view 1: frame "); !strings.Contains(l, "not presented") {
		t.Errorf("phone-webview did not say the frames went unshown: %q", l)
	}

	p.present(25)
	if rate := r.rate(500*time.Millisecond, 3*time.Second); rate < 15 || rate > 27 {
		t.Errorf("shown again 25 times a second, the spinning page drew %.0f frames a second, want 15 to 27", rate)
	}

	w.send(map[string]any{"t": "show", "view": 1, "visible": false})
	if rate := r.rate(500*time.Millisecond, time.Second); rate != 0 {
		t.Errorf("hidden, the page drew %.0f frames a second", rate)
	}
	shown := time.Now()
	w.send(map[string]any{"t": "show", "view": 1, "visible": true})
	if _, ok := r.nextFrame(shown, 5*time.Second); !ok {
		t.Fatal("shown again, the page drew no frame in 5 s")
	}
	if rate := r.rate(500*time.Millisecond, 2*time.Second); rate < 15 || rate > 27 {
		t.Errorf("shown again, the spinning page drew %.0f frames a second, want 15 to 27", rate)
	}
}

// spinningPage opens view 1, 128x128 at scale 1, on a page spinning a
// square in a sandboxed web, with open's fields besides; once the page is
// painted, its messages go to the record returned.
func spinningPage(t *testing.T, open map[string]any) (*sandboxedWeb, *webRecord) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><title>spin</title><style>@keyframes spin{to{transform:rotate(360deg)}}</style>
<body style="margin:0;background:#fff"><div style="width:64px;height:64px;margin:32px;background:#36c;animation:spin 1s linear infinite"></div>`)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	w := startSandboxedWeb(t)
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	msg := map[string]any{"t": "open", "view": 1, "url": "http://" + ln.Addr().String() + "/", "w": 128, "h": 128, "scale": 1}
	maps.Copy(msg, open)
	w.send(msg)
	w.until(90*time.Second, "the loaded page's state", func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			t.Fatalf("the page did not load: %s", m.Error)
		}
		return m.T == "state" && !m.Loading && m.Title == "spin"
	})
	w.painted(1, 60*time.Second)
	return w, w.record()
}

// simPanel says view 1's frames are shown, as the Shell does from the
// renderer's page flips: the newest at each refresh of a panel.
type simPanel struct {
	w          *sandboxedWeb
	r          *webRecord
	stop, done chan struct{}
}

func (w *sandboxedWeb) simPanel(t *testing.T, r *webRecord) *simPanel {
	p := &simPanel{w: w, r: r}
	t.Cleanup(func() { p.present(0) })
	return p
}

// present says the newest frame shown hz times a second from now on (0:
// no more).
func (p *simPanel) present(hz int) {
	if p.stop != nil {
		close(p.stop)
		<-p.done
		p.stop = nil
	}
	if hz == 0 {
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	p.stop, p.done = stop, done
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Second / time.Duration(hz))
		defer tick.Stop()
		var told uint32
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			if seq, ok := p.r.lastSeq(1); ok && seq != told {
				told = seq
				raw, _ := json.Marshal(map[string]any{"t": "presented", "view": 1, "seq": seq})
				_ = syscall.Sendto(p.w.ctl, raw, 0, nil)
			}
		}
	}()
}

// The tap page's controls, each of one colour all over, its text too.
var (
	tapButton = [3]byte{0xff, 0x00, 0xff}
	tapField  = [3]byte{0x00, 0xff, 0x00}
	tapLink   = [3]byte{0xff, 0x00, 0x00}
)

const tapPage = `<!doctype html><meta name=viewport content="width=device-width"><title>Kario tap test</title>
<body style="margin:0;background:#fff"><div style="height:900px"></div>
<button style="display:block;margin:20px;width:150px;height:60px;border:0;padding:0;background:#f0f;color:#f0f;-webkit-appearance:none"
 onclick="document.title='button pressed'">Press</button>
<input aria-label=Field value=abcdefghij onclick="document.title='caret '+this.selectionStart"
 style="display:block;margin:20px;width:150px;height:40px;border:0;padding:0;background:#0f0;color:#0f0;font:24px monospace;outline:none;-webkit-appearance:none">
<a href=/next style="display:block;margin:20px;width:150px;height:60px;background:#f00;color:#f00">Next</a>
<div style="height:900px"></div><script>scrollTo(0, 800)</script>`

// serveTapPage serves tapPage, and its link's page, over plain http on the
// loopback, as phone-chatsrv serves /web-test/ on the phone.
func serveTapPage(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/next" {
			fmt.Fprint(w, `<!doctype html><title>next page</title><p>The link's page`)
			return
		}
		fmt.Fprint(w, tapPage)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "http://" + ln.Addr().String() + "/"
}

// colourBox is the box of the frame's pixels of colour rgb, each channel
// within 16 of it: from x0, y0 up to x1, y1.
func colourBox(f *media.Frame, rgb [3]byte) (x0, y0, x1, y1 int) {
	near := func(a, b byte) bool { return int(a)-int(b) <= 16 && int(b)-int(a) <= 16 }
	x0, y0 = f.W, f.H
	for y := 0; y < f.H; y++ {
		for x := 0; x < f.W; x++ {
			if p := f.Pix[(y*f.W+x)*3:]; near(p[0], rgb[0]) && near(p[1], rgb[1]) && near(p[2], rgb[2]) {
				x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x+1), max(y1, y+1)
			}
		}
	}
	return x0, y0, x1, y1
}

// place is the middle of each colour's box in the view's frames, in its
// surface's pixels, once every one shows at least 100×40 of them.
func (w *sandboxedWeb) place(view int, d time.Duration, colours ...[3]byte) [][2]int {
	w.t.Helper()
	deadline := time.Now().Add(d)
	for {
		var at [][2]int
		if f := w.surface(view).Latest(); f != nil {
			for _, c := range colours {
				x0, y0, x1, y1 := colourBox(f, c)
				if x1-x0 < 100 || y1-y0 < 40 {
					break
				}
				at = append(at, [2]int{(x0 + x1) / 2, (y0 + y1) / 2})
			}
		}
		if len(at) == len(colours) {
			return at
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("view %d: %d of the page's %d controls show in its frames", view, len(at), len(colours))
		}
		select {
		case _, open := <-w.msgs:
			if !open {
				w.t.Fatal("phone-webview ended")
			}
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// A finger's tap where a control shows in the frame of a page at the 6T's
// size and scale, scrolled, is a click there, as in a phone's browser
// (report 018 §7.1): the button's handler runs; the text field takes the
// focus, its caret where the finger came down; a tap beside it takes the
// focus off it; the link is followed. The keys' ring follows each, and
// webview.log says where each tap was and what it came down on. A tap was
// OK on the ring, which pressed nothing on a page the keys had not been on.
func TestWebSandboxTap(t *testing.T) {
	w := startSandboxedWeb(t)
	url := serveTapPage(t)
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url, "w": 1026, "h": 1892, "scale": 4.5})
	w.until(90*time.Second, "the loaded page's state", func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			t.Fatalf("the page did not load: %s", m.Error)
		}
		return m.T == "state" && !m.Loading && m.Title == "Kario tap test"
	})
	w.painted(1, 90*time.Second)
	at := w.place(1, 30*time.Second, tapButton, tapField, tapLink)
	t.Logf("the button, the field and the link at %v", at)
	// nav.js takes a tap within 100 ms of the last for the same click (its
	// pointerdown and mousedown), and a finger is never that quick; a page
	// composed by llvmpipe answers in time for one.
	var last time.Time
	tap := func(p [2]int) {
		time.Sleep(time.Until(last.Add(200 * time.Millisecond)))
		last = time.Now()
		w.send(map[string]any{"t": "tap", "view": 1, "x": p[0], "y": p[1]})
	}

	tap(at[0])
	w.until(30*time.Second, "the button pressed, the ring on it", func(m webMsg) bool {
		return m.T == "state" && m.Title == "button pressed" && m.Focus == "Press"
	})
	tap(at[1])
	m := w.until(30*time.Second, "the field focused", func(m webMsg) bool {
		return m.T == "state" && strings.HasPrefix(m.Title, "caret ") && m.Focus == "Field" && m.Edit == "text"
	})
	if n, err := strconv.Atoi(strings.TrimPrefix(m.Title, "caret ")); err != nil || n <= 0 || n >= 10 {
		t.Errorf("a tap in the middle of the field's abcdefghij: %q (want its caret inside the text)", m.Title)
	}
	tap([2]int{900, at[1][1]})
	w.until(30*time.Second, "the focus off the field", func(m webMsg) bool {
		return m.T == "state" && m.Focus == "" && m.Edit == ""
	})
	tap(at[2])
	w.until(60*time.Second, "the link's page", func(m webMsg) bool {
		return m.T == "state" && !m.Loading && strings.HasSuffix(m.URL, "/next") && m.Title == "next page"
	})
	log := w.logText()
	for _, want := range []string{
		fmt.Sprintf("phone-webview: view 1: tap at %d,%d\n", at[0][0], at[0][1]),
		"phone-webview: view 1: the tap came down on <button>\n",
		"phone-webview: view 1: the tap came down on <input type=text>\n",
		"phone-webview: view 1: the tap came down on <body>, nothing a key presses\n",
		"phone-webview: view 1: the tap came down on <a>\n",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("webview.log has no %q", strings.TrimSuffix(want, "\n"))
		}
	}
}

// tapFieldsPage's two text fields are each of one colour all over, their
// text and caret too; the title is what they hold.
var (
	tapWord = [3]byte{0x00, 0x00, 0xff}
	tapNext = [3]byte{0xff, 0xff, 0x00}
)

const tapFieldsPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario tap fields</title>
<body style="margin:0;background:#fff">
<input id=word aria-label=Word style="display:block;margin:20px;width:150px;height:40px;border:0;padding:0;background:#00f;color:#00f;caret-color:#00f;outline:none;-webkit-appearance:none">
<input id=next aria-label=Next style="display:block;margin:20px;width:150px;height:40px;border:0;padding:0;background:#ff0;color:#ff0;caret-color:#ff0;outline:none;-webkit-appearance:none">
<script>const v = id => document.getElementById(id).value;
addEventListener('input', () => { document.title = v('word') + '|' + v('next'); });</script>`

// A finger's tap on a page while a word is composed in its text field: the
// Shell gives the page the word, then at once the tap (webNodeKey), and
// phone-webview sets the word in the field that has the focus before the
// tap moves it on, so the word stays where it was typed and the field
// tapped stays empty. nav.js sets a value in the field with the focus:
// taken after the tap, the word would go into the field tapped.
func TestWebSandboxWordBeforeTheTap(t *testing.T) {
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, tapFieldsPage)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	w.until(90*time.Second, "the loaded page's state", func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			t.Fatalf("the page did not load: %s", m.Error)
		}
		return m.T == "state" && !m.Loading && m.Title == "Kario tap fields"
	})
	w.painted(1, 90*time.Second)
	at := w.place(1, 30*time.Second, tapWord, tapNext)
	tap := func(p [2]int) { w.send(map[string]any{"t": "tap", "view": 1, "x": p[0], "y": p[1]}) }
	tap(at[0])
	w.until(30*time.Second, "the first field focused", func(m webMsg) bool {
		return m.T == "state" && m.Focus == "Word" && m.Edit == "text"
	})
	const word = "\u4f60\u597d"
	w.send(map[string]any{"t": "value", "view": 1, "value": word, "seq": 1})
	tap(at[1])
	m := w.until(30*time.Second, "the field tapped focused", func(m webMsg) bool {
		if m.T == "state" && strings.HasPrefix(m.Title, "|") {
			t.Fatalf("the word went into the field tapped: the fields hold %q", m.Title)
		}
		return m.T == "state" && m.Focus == "Next" && m.Edit == "text"
	})
	if m.Title != word+"|" || m.Value != "" || m.ValueSeq == nil || *m.ValueSeq != 1 {
		t.Errorf("the word, then a tap on the other field: the fields hold %q, the one tapped %q as of the Shell's text %s; want %q, empty, as of 1",
			m.Title, m.Value, seqText(m.ValueSeq), word+"|")
	}
}

// The scroll page: 3000 CSS pixels long, a box 200 pixels down it that
// scrolls of its own, scrollBox all over; its title says how far each is
// scrolled.
var scrollBox = [3]byte{0x00, 0xff, 0xff}

const scrollPage = `<!doctype html><meta name=viewport content="width=device-width"><title>page 0 box 0</title>
<body style="margin:0;background:#fff"><div style="height:200px"></div>
<div id=box style="width:200px;height:120px;overflow:auto;background:#0ff"><div style="height:1000px"></div></div>
<div style="height:3000px"></div>
<script>onscroll = box.onscroll = () => { document.title = 'page ' + Math.round(scrollY) + ' box ' + Math.round(box.scrollTop) }</script>`

func serveScrollPage(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, scrollPage)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "http://" + ln.Addr().String() + "/"
}

// A finger's drag on a page at the 6T's size and scale scrolls what a
// wheel where the finger is scrolls, as far as the Shell says in the
// surface's pixels (report 018 §7.1, where nothing scrolled a page by
// touch): on a box that scrolls of its own, the box, the page staying
// where it was; beside it, the page. Neither goes on by itself after the
// drag's end (the Shell flings them), and webview.log says how far each
// drag went.
func TestWebSandboxScroll(t *testing.T) {
	w := startSandboxedWeb(t)
	url := serveScrollPage(t)
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url, "w": 1026, "h": 1892, "scale": 4.5})
	w.until(90*time.Second, "the loaded page's state", func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			t.Fatalf("the page did not load: %s", m.Error)
		}
		return m.T == "state" && !m.Loading && m.Title == "page 0 box 0"
	})
	w.painted(1, 90*time.Second)
	box := w.place(1, 30*time.Second, scrollBox)[0]
	t.Logf("the box at %v", box)
	// drag is a finger at x, y dragged up steps times dy of the surface's
	// pixels, the page following it, then lifted.
	drag := func(x, y, dy, steps int) {
		for i := 1; i <= steps; i++ {
			w.send(map[string]any{"t": "scroll", "view": 1, "x": x, "y": y - dy*i, "dx": 0, "dy": dy})
		}
		w.send(map[string]any{"t": "scroll", "view": 1, "x": x, "y": y - dy*steps, "dx": 0, "dy": 0, "end": true})
	}
	title := "page 0 box 0"
	// settled is the page's title once it has not changed for 2 s.
	settled := func() string {
		t.Helper()
		deadline, last := time.Now().Add(60*time.Second), time.Now()
		for time.Since(last) < 2*time.Second {
			if time.Now().After(deadline) {
				t.Fatalf("the page still scrolling after a minute: %q", title)
			}
			select {
			case m, open := <-w.msgs:
				if !open {
					t.Fatal("phone-webview ended")
				}
				if m.T == "state" && m.Title != "" && m.Title != title {
					title, last = m.Title, time.Now()
				}
			case <-time.After(200 * time.Millisecond):
			}
		}
		return title
	}

	drag(box[0], box[1], 45, 4)
	if got := settled(); got != "page 0 box 40" {
		t.Fatalf("a drag 180 px up on the box: %q, want the box scrolled 40 CSS pixels and the page not", got)
	}
	drag(960, 1700, 90, 10)
	if got := settled(); got != "page 200 box 40" {
		t.Fatalf("a drag 900 px up beside the box: %q, want the page scrolled 200 CSS pixels", got)
	}
	log := w.logText()
	for _, want := range []string{"phone-webview: view 1: scroll by 0,180\n", "phone-webview: view 1: scroll by 0,900\n"} {
		if !strings.Contains(log, want) {
			t.Errorf("webview.log has no %q", strings.TrimSuffix(want, "\n"))
		}
	}
}

// The viewport page: a bar 100vw wide, a box 200 CSS pixels wide in the
// middle, and in its title what it knows of its viewport, again as that
// changes. META is its viewport tag, or none.
var (
	viewportBar = [3]byte{0xff, 0x98, 0x00}
	viewportBox = [3]byte{0x3f, 0x51, 0xb5}
)

const viewportPage = `<!doctype html><meta charset=utf-8>META<title>-</title>
<body style="margin:0;background:#fff;font-family:sans-serif">
<div style="width:100vw;height:60px;background:#ff9800"></div>
<div style="width:200px;height:100px;margin:20px auto;background:#3f51b5" onclick="document.title='box pressed'"></div>
<p>Text at the page's own size.</p>
<script>
const say = () => document.title = ["w", innerWidth, "mq360", +matchMedia("(min-width:360px)").matches,
  "mq412", +matchMedia("(min-width:412px)").matches, "mobile", +/ Mobile /.test(navigator.userAgent),
  "font", getComputedStyle(document.body).fontSize, "over", document.documentElement.scrollWidth - innerWidth].join(" ");
say();
onresize = say;
</script>`

// serveViewportPages serves the viewport page with a viewport tag at /,
// without one at /plain.
func serveViewportPages(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		meta := `<meta name=viewport content="width=device-width, initial-scale=1">`
		if r.URL.Path == "/plain" {
			meta = ""
		}
		fmt.Fprint(w, strings.Replace(viewportPage, "META", meta, 1))
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "http://" + ln.Addr().String()
}

// Pages lay out as on other phones (report 018 §7.1: on the 6T Bing's
// search box was off the screen's middle and over its edge, the page 228
// CSS pixels wide): at the Shell's size and scale for the 6T a page, with a
// viewport tag or without, is 360 to 412 CSS pixels wide and its media
// queries say so, the user agent is a phone's, text 16 px; a 100vw bar
// spans the surface, a box with auto margins is in its middle, nothing is
// wider than the page, and the first frame leaves no white rows under it.
// A tap on the box clicks it, and the browser's zoom lays the page out
// narrower. On the 480x640 phones a page is about 240 CSS pixels wide.
func TestWebSandboxViewport(t *testing.T) {
	w := startSandboxedWeb(t)
	url := serveViewportPages(t)
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	sixT := &Core{screenDev: Device{Width: 1080, Height: 2180, Scale: 4.5}}
	if err := json.Unmarshal([]byte(`{"device":"bar-t9","width":1080,"height":2180,"scale":4.5,"width_mm":68,"height_mm":137.88}`), &sixT.cfg.SKU); err != nil {
		t.Fatal(err)
	}
	t9 := &Core{screenDev: Device{Width: 480, Height: 640, Scale: 2}}
	view := 0
	figures := func(title string) map[string]string {
		f := strings.Fields(title)
		out := map[string]string{}
		for i := 0; i+1 < len(f); i += 2 {
			out[f[i]] = f[i+1]
		}
		return out
	}
	// open opens path at c's size and scale: the surface, the scale, the
	// page's width in CSS pixels as the Shell's scale makes it, and the
	// page's figures once it has loaded.
	open := func(c *Core, path string) (vw, vh int, s float64, css int, got map[string]string) {
		t.Helper()
		view++
		vw, vh, s = c.webSize()
		w.send(map[string]any{"t": "open", "view": view, "url": url + path, "w": vw, "h": vh, "scale": s})
		m := w.until(90*time.Second, "the page's figures", func(m webMsg) bool {
			if m.T == "state" && m.Error != "" {
				t.Fatalf("the page did not load: %s", m.Error)
			}
			return m.T == "state" && m.View == view && !m.Loading && strings.HasPrefix(m.Title, "w ")
		})
		t.Logf("%s at %dx%d, scale %g: %s", path, vw, vh, s, m.Title)
		return vw, vh, s, int(math.Round(float64(vw) / s)), figures(m.Title)
	}
	check := func(what string, got map[string]string, css, lo, hi int) {
		t.Helper()
		yes := func(b bool) string { return map[bool]string{false: "0", true: "1"}[b] }
		if got["w"] != strconv.Itoa(css) || css < lo || css > hi {
			t.Errorf("%s: the page is %s CSS pixels wide, want %d (%d to %d)", what, got["w"], css, lo, hi)
		}
		for k, v := range map[string]string{"mq360": yes(css >= 360), "mq412": yes(css >= 412), "mobile": "1", "font": "16px", "over": "0"} {
			if got[k] != v {
				t.Errorf("%s: %s %s, want %s", what, k, got[k], v)
			}
		}
	}

	vw, vh, s, css, got := open(sixT, "/")
	check("the 6T", got, css, 360, 412)
	w.painted(view, 90*time.Second)
	w.place(view, 30*time.Second, viewportBar, viewportBox)
	f := w.surface(view).Latest()
	if x0, _, x1, _ := colourBox(f, viewportBar); x0 != 0 || x1 != vw {
		t.Errorf("the 100vw bar spans x %d to %d of the surface's %d", x0, x1, vw)
	}
	x0, y0, x1, y1 := colourBox(f, viewportBox)
	if left, right := x0, vw-x1; left-right > 2 || right-left > 2 {
		t.Errorf("the box in the middle is %d pixels from the left, %d from the right", left, right)
	}
	if want := 200 * float64(vw) / float64(css); math.Abs(float64(x1-x0)-want) > 2 {
		t.Errorf("the box of 200 CSS pixels is %d pixels wide, want %.0f", x1-x0, want)
	}
	for _, want := range []string{
		fmt.Sprintf("phone-webview: view %d: %dx%d at %.2f, the page %dx", view, vw, vh, s, css),
		fmt.Sprintf("phone-webview: view %d: first frame (%dx%d)\n", view, vw, vh),
	} {
		if !strings.Contains(w.logText(), want) {
			t.Errorf("webview.log has no %q", strings.TrimSuffix(want, "\n"))
		}
	}
	w.send(map[string]any{"t": "tap", "view": view, "x": (x0 + x1) / 2, "y": (y0 + y1) / 2})
	w.until(30*time.Second, "the box clicked", func(m webMsg) bool { return m.T == "state" && m.View == view && m.Title == "box pressed" })
	w.send(map[string]any{"t": "control", "view": view, "op": "zoom", "value": 1.5})
	m := w.until(30*time.Second, "the page laid out again, zoomed", func(m webMsg) bool {
		return m.T == "state" && m.View == view && m.Zoom == 1.5 && strings.HasPrefix(m.Title, "w ")
	})
	if n, _ := strconv.Atoi(figures(m.Title)["w"]); math.Abs(float64(n)-float64(css)/1.5) > 1 {
		t.Errorf("zoomed 1.5 times, the page is %d CSS pixels wide, want %.0f", n, float64(css)/1.5)
	}

	_, _, _, css, got = open(sixT, "/plain")
	check("the 6T, a page without a viewport tag", got, css, 360, 412)
	_, _, _, css, got = open(t9, "/")
	check("a 480x640 phone", got, css, 230, 260)
}

// How smoothly a page moved is in webview.log, for a phone run without
// this harness (45 §14.128): a quarter of a second after a drag's last step
// phone-webview writes the frames that followed it, how evenly they came,
// how long the input waited for them, the copy, and what composed them:
// here, without a GPU device in the sandbox, the CPU (Mesa's software
// rasterizer), read from the sandbox's own /proc.
func TestWebSandboxFrameLines(t *testing.T) {
	w := startSandboxedWeb(t)
	url := serveScrollPage(t)
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url, "w": 456, "h": 512, "scale": 2})
	w.until(90*time.Second, "the loaded page's state", func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			t.Fatalf("the page did not load: %s", m.Error)
		}
		return m.T == "state" && !m.Loading
	})
	w.painted(1, 90*time.Second)
	line := w.dragLine(30 * time.Second)
	t.Log(line)
	want := regexp.MustCompile(`^` + dragLinePrefix + `\d+ frames? in [\d.]+ s(: [\d.]+ a second, [\d.]+% of gaps within 1\.5 refresh periods \(25 ms\), median [\d.]+ ms, 95th [\d.]+ ms, worst [\d.]+ ms)?` +
		`; input to the next frame: median [\d.]+ ms, worst [\d.]+ ms of [1-9]\d*(; the last input had no frame)?; copy [\d.]+ ms a frame` +
		`; composed on the CPU: no web process has a GPU device open$`)
	if !want.MatchString(line) {
		t.Errorf("the drag's line is not as a phone run reads it (want %s)", want)
	}
}

const dragLinePrefix = "phone-webview: view 1: after input, "

// dragLine drags view 1's page up a finger's 20 moves and returns the line
// webview.log has of the frames that followed, waiting d for it.
func (w *sandboxedWeb) dragLine(d time.Duration) string {
	w.t.Helper()
	for i := 1; i <= 20; i++ {
		w.send(map[string]any{"t": "scroll", "view": 1, "x": 400, "y": 480 - 10*i, "dx": 0, "dy": 10})
		time.Sleep(16 * time.Millisecond)
	}
	w.send(map[string]any{"t": "scroll", "view": 1, "x": 400, "y": 280, "dx": 0, "dy": 0, "end": true})
	deadline := time.Now().Add(d)
	line := w.logLine(dragLinePrefix)
	for ; line == ""; line = w.logLine(dragLinePrefix) {
		if time.Now().After(deadline) {
			w.t.Fatalf("no line of the drag's frames in webview.log:\n%s", w.logText())
		}
		select {
		case _, open := <-w.msgs:
			if !open {
				w.t.Fatal("phone-webview ended")
			}
		case <-time.After(100 * time.Millisecond):
		}
	}
	return line
}

// WebKit takes the Shell's memory settings: it ends a web process below
// its tree's cgroup limit and measures often enough to come before the
// kernel. Told only a limit, it measured every 30 s and ended none, and the
// kernel killed the 6T's page instead, over and over (45 §14.29).
func TestWebSandboxMemoryPressure(t *testing.T) {
	w := startSandboxedWeb(t)
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	line := w.logLine("phone-webview: WPE WebKit ")
	m := regexp.MustCompile(`memory limit (\d+) MB \(frees caches from \d+%, more from \d+%, ends the web process at (\d+)%, measures every ([\d.]+) s\)`).FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("phone-webview does not end a web process at a limit: %q", line)
	}
	limit, _ := strconv.ParseInt(m[1], 10, 64)
	at, _ := strconv.ParseInt(m[2], 10, 64)
	poll, _ := strconv.ParseFloat(m[3], 64)
	if end := limit * at / 100 << 20; end <= 0 || end >= w.memory {
		t.Errorf("WebKit ends a web process at %d MB, the cgroup's limit is %d MB: %q", end>>20, w.memory>>20, line)
	}
	if poll <= 0 || poll > 5 {
		t.Errorf("WebKit measures every %g s: %q", poll, line)
	}
}

// serveFieldPages serves h's pages over https on the loopback, at the
// address it returns.
func serveFieldPages(t *testing.T, h http.HandlerFunc) string {
	ca := trustedTestCA(t)
	cert := ca.leaf(t, "127.0.0.1", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	return "https://127.0.0.1:" + serveTestPages(t, map[string]tls.Certificate{"": cert}, h) + "/"
}

// webFieldsPage's script focuses its e-mail field while the page is
// parsed, before nav.js comes; once text is typed, it puts the field and
// the text in the title, then focuses the field of that id, or on "blur"
// blurs this one.
const webFieldsPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario fields</title>
<body style="margin:8px;font:16px sans-serif">
<form action="/found"><input id=q type=search name=q placeholder=Search></form>
<p><input id=mail type=email placeholder=Mail><script>document.getElementById('mail').focus()</script>
<p><input id=code inputmode=numeric placeholder=Code>
<p><input id=fixed readonly placeholder=Fixed>
<p><textarea id=note placeholder=Note></textarea>
<script>
document.addEventListener('input', e => {
  const t = e.target, v = t.value, to = document.getElementById(v);
  document.title = t.id + '=' + v;
  setTimeout(() => { if (v === 'blur') t.blur(); else if (to) to.focus(); });
});
</script>`

// The page's own focus reaches the Shell, not the keys' alone (report 018
// §7.1: on the 6T Bing's search field, which its script focuses, brought
// up no keypad): a text field the page's script focuses, as the page is
// parsed or later, is in the state with its kind, by inputmode too, and
// the Shell's text goes into it; once the script blurs it, the state has
// no field; a read-only field is none. The state says which of the
// Shell's texts the page had taken: a field the script focused after
// taking one says that one, and the page opened again, whose field the
// Shell typed none of, says the last the Shell sent, so that the Shell
// takes its empty field and does not keep the text before.
func TestWebSandboxFieldFocus(t *testing.T) {
	w := startSandboxedWeb(t)
	url := serveFieldPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webFieldsPage)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url, "w": 456, "h": 512, "scale": 2})
	state := func(what, title, focus, edit string) webMsg {
		t.Helper()
		return w.until(90*time.Second, what, func(m webMsg) bool {
			if m.T == "state" && m.Error != "" {
				t.Fatalf("the page did not load: %s", m.Error)
			}
			return m.T == "state" && m.Title == title && m.Focus == focus && m.Edit == edit
		})
	}
	seq := 0
	value := func(text string) { seq++; w.send(map[string]any{"t": "value", "view": 1, "value": text, "seq": seq}) }
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	taken := func(m webMsg, text string, n int) {
		t.Helper()
		if m.Value != text || m.ValueSeq == nil || int(*m.ValueSeq) != n {
			t.Errorf("the state says %s has %q as of the Shell's text %s, want %q as of %d", m.Focus, m.Value, seqText(m.ValueSeq), text, n)
		}
	}

	state("the e-mail field the page's script focused as the page was parsed", "Kario fields", "Mail", "email")
	value("me@kario.test")
	state("the address typed into it", "mail=me@kario.test", "Mail", "email")
	value("code")
	taken(state("the field of inputmode numeric the script focused next", "mail=code", "Code", "number"), "", 2)
	value("42")
	state("42 typed into it", "code=42", "Code", "number")
	value("blur")
	state("no field, the script having blurred it", "code=blur", "Code", "")
	key("down")
	state("the read-only field the keys went to, which is no field to type into", "code=blur", "Fixed", "")
	key("down")
	state("the text area the keys went to", "code=blur", "Note", "text")
	value("q")
	state("the search field the script focused", "note=q", "Search", "search")
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "?again"})
	taken(state("the e-mail field focused again, the page opened again", "Kario fields", "Mail", "email"), "", seq)
}

// seqText is a state's value_seq as a test says it.
func seqText(seq *uint32) string {
	if seq == nil {
		return "none"
	}
	return strconv.FormatUint(uint64(*seq), 10)
}

// webSearchPage's search field is focused by nothing but the keys; text
// typed into it goes into the title.
const webSearchPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario search</title>
<body style="margin:8px;font:16px sans-serif">
<form action="/found"><input id=q type=search name=q placeholder=Search></form>
<script>document.addEventListener('input', e => { document.title = e.target.id + '=' + e.target.value; });</script>`

// A page going on to the next takes its text field along as the next
// page commits, before that page has said anything: the keypad is not to
// stay up over a page that is still loading. Before, a search field the
// keys focused takes the Shell's text, Chinese too, and OK sends its form;
// after, Back brings the page back from the back-forward cache with that
// field taking the keys again, its text in it (the selftest's web form
// case goes so).
func TestWebSandboxFieldNavigation(t *testing.T) {
	w := startSandboxedWeb(t)
	const query = "kario \u952e\u76d8"
	asked := make(chan string, 1)
	release := make(chan struct{})
	url := serveFieldPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path != "/found" {
			fmt.Fprint(rw, webSearchPage)
			return
		}
		select {
		case asked <- r.URL.Query().Get("q"):
		default:
		}
		fmt.Fprint(rw, "<!doctype html><meta charset=utf-8><title>Found</title>\n"+strings.Repeat("<!-- the rest is held back -->\n", 100))
		rw.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
			return
		case <-time.After(time.Minute):
		}
		fmt.Fprint(rw, "<p>Found it</p>")
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url, "w": 456, "h": 512, "scale": 2})
	w.until(90*time.Second, "the search page loaded", func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			t.Fatalf("the page did not load: %s", m.Error)
		}
		if m.T == "state" && m.Edit != "" {
			t.Fatalf("the page focused nothing, yet the state has a field of kind %q", m.Edit)
		}
		return m.T == "state" && !m.Loading && m.Title == "Kario search"
	})
	w.send(map[string]any{"t": "key", "view": 1, "key": "down"})
	w.until(30*time.Second, "the search field the keys focused", func(m webMsg) bool {
		return m.T == "state" && m.Focus == "Search" && m.Edit == "search"
	})
	w.send(map[string]any{"t": "value", "view": 1, "value": query, "seq": 1})
	w.until(30*time.Second, "the search typed into it", func(m webMsg) bool {
		return m.T == "state" && m.Title == "q="+query && m.Edit == "search"
	})
	w.send(map[string]any{"t": "submit", "view": 1})
	select {
	case q := <-asked:
		if q != query {
			t.Errorf("the form sent q=%q, want %q", q, query)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("OK in the search field sent no form")
	}
	w.until(30*time.Second, "the next page's state without the field, while that page loads", func(m webMsg) bool {
		return m.T == "state" && strings.Contains(m.URL, "/found") && m.Focus == "" && m.Edit == ""
	})
	close(release)
	w.until(30*time.Second, "the next page loaded", func(m webMsg) bool {
		return m.T == "state" && !m.Loading && strings.Contains(m.URL, "/found")
	})
	w.send(map[string]any{"t": "back", "view": 1})
	m := w.until(30*time.Second, "the search page back from the back-forward cache, its field with the focus and the text", func(m webMsg) bool {
		return m.T == "state" && !m.Loading && m.Title == "q="+query && m.Focus == "Search" && m.Edit == "search" && m.Value == query
	})
	if m.ValueSeq == nil || *m.ValueSeq != 1 {
		t.Errorf("the page back from the cache says its text as of the Shell's text %s, want 1 (the Shell's last)", seqText(m.ValueSeq))
	}
}

// webToolsPage is the chat sample's tools page (bot.Tools) in Chinese as
// the browser shows it with the content blocker on (no ad slot). Its title
// says how far it is scrolled, of how far it can be, the screen's height
// and where its controls are on screen (top..bottom), in CSS pixels.
const webToolsPage = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>-</title></head>
<body style="font-family:sans-serif;margin:12px">
<h3>&#x6d4f;&#x89c8;&#x5668;&#x6d4b;&#x8bd5;&#x9875;</h3>
<p><a href="#manual">&#x4e0b;&#x8f7d;&#x8bf4;&#x660e;&#x4e66;</a></p>
<p><input type="file" id="f" style="width:6em"></p>
<p><button id="name">&#x8d77;&#x4e2a;&#x540d;&#x5b57;</button></p>
<p><a href="#clip">&#x4e0b;&#x8f7d;&#x89c6;&#x9891;</a></p>
<p>&#x952e;&#x76d8;&#x624b;&#x673a;&#x4e5f;&#x80fd;&#x597d;&#x597d;&#x4e0a;&#x7f51;&#x3002;</p>
<script>
const say = () => {
  const at = [...document.querySelectorAll('a,input,button')].map(e => { const r = e.getBoundingClientRect(); return Math.round(r.top) + '..' + Math.round(r.bottom); });
  document.title = 'y ' + Math.round(scrollY) + ' of ' + (document.documentElement.scrollHeight - innerHeight) + ' h ' + innerHeight + ': ' + at.join(' ');
};
say();
onscroll = say;
</script>`

// webScrolledPage's script scrolls it 10 CSS pixels into its second link,
// the first being over the screen's top.
const webScrolledPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario scrolled</title>
<body style="margin:0;font:16px sans-serif">
<a href="#1" style="display:block;height:40px">One</a>
<a href="#2" style="display:block;height:40px">Two</a>
<a href="#3" style="display:block;height:40px">Three</a>
<div style="height:2000px"></div>
<script>onload = () => { scrollTo(0, 50); document.title = 'Kario scrolled ' + Math.round(scrollY); };</script>`

// ringView is a sandboxed web view at a form's page size on the pages of
// a server of its own, with the last state's title and focus.
type ringView struct {
	t            *testing.T
	w            *sandboxedWeb
	url          string
	pw, ph       int
	scale        float64
	title, focus string
}

func startRingView(t *testing.T, form string, h http.HandlerFunc) *ringView {
	dev, _ := DeviceByID(form)
	v := &ringView{t: t, w: startSandboxedWeb(t), url: servePlainPages(t, h)}
	v.pw, v.ph, v.scale = (&Core{screenDev: dev}).webSize()
	v.w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	return v
}

// settle takes phone-webview's messages until none came for a second: the
// last state's title and focus are the page's.
func (v *ringView) settle() {
	for {
		select {
		case m, open := <-v.w.msgs:
			if !open {
				v.t.Fatal("phone-webview ended")
			}
			if m.T == "state" {
				v.title, v.focus = m.Title, m.Focus
			}
			continue
		case <-time.After(time.Second):
		}
		return
	}
}

func (v *ringView) load(path, loaded string) {
	v.t.Helper()
	v.w.send(map[string]any{"t": "open", "view": 1, "url": v.url + path, "w": v.pw, "h": v.ph, "scale": v.scale})
	m := v.w.until(90*time.Second, "the page "+path, func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			v.t.Fatalf("the page did not load: %s", m.Error)
		}
		return m.T == "state" && !m.Loading && strings.HasPrefix(m.Title, loaded)
	})
	v.title, v.focus = m.Title, m.Focus
	v.settle()
}

func (v *ringView) key(k, want, what string) {
	v.t.Helper()
	v.w.send(map[string]any{"t": "key", "view": 1, "key": k})
	m := v.w.until(30*time.Second, what, func(m webMsg) bool { return m.T == "state" })
	v.title, v.focus = m.Title, m.Focus
	v.settle()
	if v.focus != want {
		v.t.Fatalf("%s: the ring on %q, want %q (%s)", what, v.focus, want, v.title)
	}
}

// find finds text in the page, which has n matches of it.
func (v *ringView) find(text string, n int) {
	v.t.Helper()
	v.w.send(map[string]any{"t": "control", "view": 1, "op": "find", "text": text})
	v.w.until(30*time.Second, fmt.Sprintf("the find's %d matches of %q", n, text), func(m webMsg) bool {
		if m.T == "state" {
			v.title, v.focus = m.Title, m.Focus
		}
		return m.T == "found" && m.Count == n
	})
	v.settle()
}

// drag is a finger dragged down the screen by css CSS pixels in steps of
// 10, the page following it back up.
func (v *ringView) drag(css int) {
	step := int(math.Round(10 * v.scale))
	x, y := v.pw/2, v.ph/4
	for i := 1; i <= css/10; i++ {
		v.w.send(map[string]any{"t": "scroll", "view": 1, "x": x, "y": y + step*i, "dx": 0, "dy": -step})
	}
	v.w.send(map[string]any{"t": "scroll", "view": 1, "x": x, "y": y + step*(css/10), "dx": 0, "dy": 0, "end": true})
	v.settle()
}

// The ring from nothing on each form's page size, on the tools page
// scrolled to its end (where find in page took it on the landscape forms
// until the arrows went on from the find's match): the download link over
// the screen's top there. Down takes the first control at least half of
// which is on screen (there the file field under the link), up takes the
// link back on screen, and down from it goes through the controls in
// reading order. Before, down took the first control whose top was on
// screen and passed by one the page was scrolled a few pixels into: on
// the communicator the file field, 25 of its 27 pixels on screen, for the
// button under it; on every form the scrolled page's second link.
func TestWebSandboxRingFromNothing(t *testing.T) {
	controls := []string{"\u4e0b\u8f7d\u8bf4\u660e\u4e66", "Choose file", "\u8d77\u4e2a\u540d\u5b57", "\u4e0b\u8f7d\u89c6\u9891"}
	placed := regexp.MustCompile(`^y (-?\d+) of (-?\d+) h (\d+): (-?\d+)\.\.(-?\d+) (-?\d+)\.\.(-?\d+) (-?\d+)\.\.(-?\d+) (-?\d+)\.\.(-?\d+)$`)
	for _, form := range []string{"bar-t9", "bar-qwerty", "communicator"} {
		t.Run(form, func(t *testing.T) {
			v := startRingView(t, form, func(rw http.ResponseWriter, r *http.Request) {
				rw.Header().Set("Content-Type", "text/html; charset=utf-8")
				switch r.URL.Path {
				case "/scrolled":
					fmt.Fprint(rw, webScrolledPage)
				case "/end":
					fmt.Fprint(rw, webToolsPage+`<script>onload = () => scrollTo(0, document.documentElement.scrollHeight);</script>`)
				default:
					fmt.Fprint(rw, webToolsPage)
				}
			})

			v.load("/end", "y ")
			t.Logf("%dx%d at %g, at the page's end: %s", v.pw, v.ph, v.scale, v.title)
			p := placed.FindStringSubmatch(v.title)
			if p == nil {
				t.Fatalf("the tools page's title %q says no place", v.title)
			}
			n := func(i int) int { x, _ := strconv.Atoi(p[i]); return x }
			if n(1) != max(n(2), 0) {
				t.Fatalf("the tools page is not at its end: %s", v.title)
			}
			first := -1
			for i := range controls {
				if top, bottom := n(4+2*i), n(5+2*i); top+bottom >= 0 && top < n(3) {
					first = i
					break
				}
			}
			if first != 0 && first != 1 {
				t.Fatalf("at the end the first control at least half on screen is number %d (%s), not the download link or the file field under it", first, v.title)
			}
			v.key("down", controls[first], "down from nothing")
			v.key("up", controls[0], "up to the download link")
			for _, c := range controls[1:] {
				v.key("down", c, "down in reading order")
			}

			v.load("/scrolled", "Kario scrolled ")
			if v.title != "Kario scrolled 50" {
				t.Fatalf("the page scrolled itself: %q, want 50 CSS pixels", v.title)
			}
			v.key("down", "Two", "down on the page scrolled 10 pixels into its second link")
		})
	}
}

// webFindPage has a link over a word to find and one under it, screens of
// text between them and a link at each end. Its title says how far it is
// scrolled, the screen's height and where its links are on screen
// (top..bottom), in CSS pixels.
const webFindPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>-</title>
<body style="margin:0;font:16px sans-serif">
<a href="#top" style="display:block;height:40px">Top</a>
<div style="height:800px"></div>
<a href="#before" style="display:block;height:40px">Before</a>
<p style="margin:0;height:40px">Kario finds the needle here.</p>
<a href="#after" style="display:block;height:40px">After</a>
<div style="height:800px"></div>
<a href="#end" style="display:block;height:40px">End</a>
<script>
const say = () => {
  const at = [...document.querySelectorAll('a')].map(e => { const r = e.getBoundingClientRect(); return e.textContent + ' ' + Math.round(r.top) + '..' + Math.round(r.bottom); });
  document.title = 'y ' + Math.round(scrollY) + ' h ' + innerHeight + ': ' + at.join(' ');
};
say();
onscroll = say;
</script>`

// webWrappedPage has a word to find in a box that takes clicks, with a
// link of its own, under a link outside it.
const webWrappedPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario wrapped</title>
<body style="margin:0;font:16px sans-serif">
<a href="#out" style="display:block;height:40px">Out</a>
<div onclick="" style="padding:8px 0"><p style="margin:0;height:40px">A needle in a box that takes clicks.</p>
<a href="#in" style="display:block;height:40px">In</a></div>`

// After a find in page the arrows go on from its match in reading order,
// on each form's page size, as Tab does on a computer: down to the link
// under the word, up to the one over it, though both are on screen. Until
// 2026-12-19 down took the first control on screen (the link over the
// word) and up paged. A find takes the ring off the control it was on.
// Once the page scrolled since, or the last find found nothing, down
// takes the first control on screen again. A link the match is in comes
// first either way, a box with other controls in it not. On the tools
// page of the selftest's browser case, whose word is under all its
// controls, up goes to the last of them and on through them, and down to
// none.
func TestWebSandboxRingFromFind(t *testing.T) {
	tools := []string{"\u4e0b\u8f7d\u8bf4\u660e\u4e66", "Choose file", "\u8d77\u4e2a\u540d\u5b57", "\u4e0b\u8f7d\u89c6\u9891"}
	placed := regexp.MustCompile(`(\w+) (-?\d+)\.\.(-?\d+)`)
	for _, form := range []string{"bar-t9", "bar-qwerty", "communicator"} {
		t.Run(form, func(t *testing.T) {
			v := startRingView(t, form, func(rw http.ResponseWriter, r *http.Request) {
				rw.Header().Set("Content-Type", "text/html; charset=utf-8")
				switch r.URL.Path {
				case "/tools":
					fmt.Fprint(rw, webToolsPage)
				case "/wrapped":
					fmt.Fprint(rw, webWrappedPage)
				default:
					fmt.Fprint(rw, webFindPage)
				}
			})
			// onScreen is the first link at least half of which is on
			// screen, by the find page's title, and how far it is scrolled.
			onScreen := func() (string, int) {
				t.Helper()
				var y, h int
				if _, err := fmt.Sscanf(v.title, "y %d h %d:", &y, &h); err != nil {
					t.Fatalf("the find page's title %q says no place", v.title)
				}
				for _, m := range placed.FindAllStringSubmatch(v.title, -1) {
					top, _ := strconv.Atoi(m[2])
					bottom, _ := strconv.Atoi(m[3])
					if top+bottom >= 0 && top < h {
						return m[1], y
					}
				}
				return "", y
			}

			v.load("/", "y ")
			v.find("needle", 1)
			t.Logf("%dx%d at %g, after the find: %s", v.pw, v.ph, v.scale, v.title)
			if first, y := onScreen(); y == 0 || first != "Before" {
				t.Fatalf("the find did not scroll to the word with the link over it on screen first: %s", v.title)
			}
			v.key("down", "After", "down from the match")
			v.find("needle", 1)
			if v.focus != "" {
				t.Fatalf("the find left the ring on %q", v.focus)
			}
			v.key("up", "Before", "up from the match")

			v.find("needle", 1)
			_, at := onScreen()
			v.drag(60)
			if first, y := onScreen(); y >= at || first != "Before" {
				t.Fatalf("the drag did not scroll the page back with the link over the word first on screen: %s", v.title)
			}
			v.key("down", "Before", "down after the page scrolled since the find")

			v.find("needle", 1)
			v.find("haystack", 0)
			if first, _ := onScreen(); first != "Before" {
				t.Fatalf("the link over the word is not the first on screen: %s", v.title)
			}
			v.key("down", "Before", "down after a find that found nothing")

			v.find("after", 1)
			v.key("up", "After", "up from a match in a link")
			v.load("/wrapped", "Kario wrapped")
			v.find("needle", 1)
			v.key("down", "In", "down from a match in a box that takes clicks")
			v.find("needle", 1)
			v.key("up", "Out", "up from a match in a box that takes clicks")

			v.load("/tools", "y ")
			v.find("\u952e\u76d8", 1)
			t.Logf("the tools page after the find: %s", v.title)
			v.key("up", tools[3], "up from the match under the tools page's controls")
			for i := 2; i >= 0; i-- {
				v.key("up", tools[i], "up in reading order")
			}
			v.find("\u952e\u76d8", 1)
			v.key("down", "", "down from the match with no control after it")
		})
	}
}

// webHoldPage goes on to the address in its ?next, and as it leaves holds
// the commit of that page for 4 s: its pagehide runs after that load
// started and before it commits. It tells its server (WebKit does not
// pass on a title set there).
const webHoldPage = `<!doctype html><title>Kario hold</title><script>
addEventListener('pagehide', () => {
  navigator.sendBeacon('/held');
  for (const end = Date.now() + 4000; Date.now() < end;);
});
onload = () => setTimeout(() => { location.href = new URLSearchParams(location.search).get('next'); }, 300);
</script><p>Hold`

// servePlainPages serves h over http on a port of 127.0.0.1 of its own,
// whose origin it gives: one site, an origin for each.
func servePlainPages(t *testing.T, h http.HandlerFunc) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "http://" + ln.Addr().String()
}

// A page that commits while another load is asked for (the user's back,
// the app's new address) is the one the state's origin names until the
// asked-for page commits, though WebKit gives the view the asked-for
// address at once. Here the page before holds the commit with its
// pagehide while the Shell opens another address; on a phone a busy page
// or a slow web process does. Until 2026-12-16 phone-webview took the
// origin from the address at the commit, and named the page that
// committed after the address asked for. A page back from the
// back-forward cache, and one a redirect brought, are named after
// themselves.
func TestWebSandboxCommitOrigin(t *testing.T) {
	w := startSandboxedWeb(t)
	held := make(chan struct{}, 1)
	release := make(chan struct{})
	page := func(rw http.ResponseWriter, title string) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(rw, "<!doctype html><title>%s</title><p>%s", title, title)
	}
	hold := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/held" {
			select {
			case held <- struct{}{}:
			default:
			}
			return
		}
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webHoldPage)
	})
	var asked string
	next := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(rw, r, asked+"/landed", http.StatusFound)
			return
		}
		page(rw, "Kario next")
	})
	asked = servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			select {
			case <-release:
			case <-r.Context().Done():
				return
			case <-time.After(time.Minute):
			}
		}
		page(rw, "Kario asked")
	})
	var states []string
	state := func(what string, ok func(webMsg) bool) webMsg {
		t.Helper()
		return w.until(90*time.Second, what, func(m webMsg) bool {
			if m.T != "state" {
				return false
			}
			if m.Error != "" {
				t.Fatalf("a page did not load: %s", m.Error)
			}
			s := fmt.Sprintf("%s %q origin %q", m.URL, m.Title, m.Origin)
			if m.Provisional {
				s += " provisional"
			}
			states = append(states, s)
			return ok(m)
		})
	}
	committed := func(what, from, want string) {
		t.Helper()
		m := state(what, func(m webMsg) bool { return m.Origin != from })
		if m.Origin != want || m.Provisional {
			t.Fatalf("%s: the state says origin %q, provisional %v, want %q; the states:\n%s", what, m.Origin, m.Provisional, want, strings.Join(states, "\n"))
		}
	}

	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": hold + "/?next=" + next + "/", "w": 456, "h": 512, "scale": 2})
	committed("the holding page", "", hold)
	deadline := time.After(90 * time.Second)
	for waiting := true; waiting; {
		select {
		case <-held:
			waiting = false
		case _, open := <-w.msgs:
			if !open {
				t.Fatal("phone-webview ended")
			}
		case <-deadline:
			t.Fatal("the page did not hold the next page's commit")
		}
	}
	states = nil
	w.send(map[string]any{"t": "open", "view": 1, "url": asked + "/"})
	committed("the next page, committing while "+asked+"/ was asked for", hold, next)
	state("the asked-for page loading", func(m webMsg) bool {
		if m.Origin != next {
			t.Fatalf("the state says origin %q before the asked-for page came, want %q; the states:\n%s", m.Origin, next, strings.Join(states, "\n"))
		}
		return m.Provisional && m.URL == asked+"/"
	})
	t.Logf("the states from the open of %s/ on:\n%s", asked, strings.Join(states, "\n"))
	close(release)
	committed("the asked-for page", next, asked)

	w.send(map[string]any{"t": "back", "view": 1})
	committed("the next page back", asked, next)
	w.send(map[string]any{"t": "open", "view": 1, "url": next + "/redirect"})
	committed("the page the redirect brought", next, asked)
}
