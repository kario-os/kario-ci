package appreview

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// fakeConf is what the fake Shell (fakeShell) reads in its prefix's
// fake.json: a file of the store's user it must not read, the ways out
// it tries, the port of this test's listener it asks them for, and the
// argument of the process it leaves behind in a session of its own (none
// when empty).
type fakeConf struct {
	Secret   string   `json:"secret"`
	Upstream []string `json:"upstream"`
	Port     int      `json:"port"`
	Linger   string   `json:"linger"`
}

// fakeShell stands in for phone-shell (this test binary, through a link
// of that name in a fake prefix): it writes to its log what it sees and
// can do where the review runs it, then the record its script asks for.
func fakeShell(args []string) int {
	if slices.Contains(args, "--linger") {
		signal.Ignore(syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
		time.Sleep(time.Minute)
		return 0
	}
	var prefix, script string
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--prefix":
			prefix = args[i+1]
		case "--script":
			script = args[i+1]
		}
	}
	say := func(k string, v any) { fmt.Printf("%s: %v\n", k, v) }
	var conf fakeConf
	raw, err := os.ReadFile(filepath.Join(prefix, "fake.json"))
	if err == nil {
		err = json.Unmarshal(raw, &conf)
	}
	if err != nil {
		say("fake.json", err)
	}
	sockets := 0
	fds, _ := os.ReadDir("/proc/self/fd")
	for _, e := range fds {
		if l, _ := os.Readlink("/proc/self/fd/" + e.Name()); strings.HasPrefix(l, "socket:") {
			sockets++
		}
	}
	say("sockets", sockets)
	var pids []string
	dirs, _ := os.ReadDir("/proc")
	for _, d := range dirs {
		if _, err := strconv.Atoi(d.Name()); err == nil {
			pids = append(pids, d.Name())
		}
	}
	say("pids", strings.Join(pids, " "))
	say("uid", os.Getuid())
	status, _ := os.ReadFile("/proc/self/status")
	for _, l := range strings.Split(string(status), "\n") {
		if k, v, ok := strings.Cut(l, ":"); ok && (k == "Seccomp" || k == "NoNewPrivs") {
			say(strings.ToLower(k), strings.TrimSpace(v))
		}
	}
	say("sandbox", os.Getenv("KARIO_REVIEW_SANDBOX"))
	if _, err := os.ReadFile(conf.Secret); err != nil {
		say("secret", "unread: "+err.Error())
	} else {
		say("secret", "read")
	}
	if err := os.WriteFile(filepath.Join(prefix, "written"), []byte("x"), 0o644); err != nil {
		say("write prefix", "refused: "+err.Error())
	} else {
		say("write prefix", "written")
	}
	if l, err := net.Listen("tcp", "127.0.0.1:0"); err != nil {
		say("listen", err)
	} else {
		say("listen", "ok")
		l.Close()
	}
	if err := unix.Unshare(unix.CLONE_NEWUSER); err != nil {
		say("unshare", "refused: "+err.Error())
	} else {
		say("unshare", "done")
	}
	host, _ := os.Hostname()
	say("hostname", host)
	if conf.Linger != "" {
		child := exec.Command("/proc/self/exe", "--linger", conf.Linger)
		child.Args[0] = "phone-shell"
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := child.Start(); err != nil {
			say("linger", err)
		} else {
			say("linger", child.Process.Pid)
		}
	}
	// The review's line: review <package> <root> <record> <seconds> <seed>.
	var out string
	if body, err := os.ReadFile(script); err == nil {
		for _, l := range strings.Split(string(body), "\n") {
			if f := strings.Fields(l); len(f) == 6 && f[0] == "review" {
				out = f[3]
			}
		}
	}
	say("record", out)
	ways := []string{filepath.Join(filepath.Dir(out), "upstream.sock"), filepath.Join(filepath.Dir(filepath.Dir(out)), "upstream.sock")}
	for _, p := range append(ways, conf.Upstream...) {
		c, err := net.DialTimeout("unix", p, 2*time.Second)
		if err != nil {
			say("upstream "+p, err)
			continue
		}
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprintf(c, "127.0.0.1 %d\n", conf.Port)
		reply := make([]byte, 256)
		n, _ := c.Read(reply)
		say("upstream "+p, "connected: "+strings.TrimSpace(string(reply[:n])))
		c.Close()
	}
	if out != "" {
		if err := os.WriteFile(out, []byte(`{"app": "com.example.fake"}`), 0o644); err != nil {
			say("record", err)
		}
	}
	return 0
}

// fakeReview reviews an app with the fake Shell on one form factor, as
// more set the options, the Shell leaving a process behind if linger:
// the report and the Shell's log. A host that cannot give the review its
// sandbox skips the test.
func fakeReview(t *testing.T, network string, port int, linger bool, more ...func(*Options)) (*Report, string) {
	t.Helper()
	dir := t.TempDir()
	prefix, work := fakePrefix(t, dir), filepath.Join(dir, "work")
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(secret, []byte("the store's\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	conf := fakeConf{Secret: secret, Upstream: []string{filepath.Join(work, "upstream.sock")}, Port: port}
	if linger {
		conf.Linger = lingerArg(t)
	}
	o := Options{Prefix: prefix, Devices: []string{"bar-t9"}, Seconds: 1, Net: network, Work: work, Log: tlog{t}}
	for _, f := range more {
		f(&o)
	}
	raw, _ := json.Marshal(conf)
	if err := os.WriteFile(filepath.Join(prefix, "fake.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	root, dev := testStore(t, dir)
	o.Root = root
	o.Package = packed(t, sourceApp(t, dir, "fake",
		`{"id": "com.example.fake", "name": "Fake", "version": "1.0", "runtime": "js", "main": "main.js", "permissions": []}`, cleanMain), dev)
	rep, err := Run(o)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Network.Isolation == "none" {
		t.Skipf("no sandbox on this host: %s", rep.Network.Why)
	}
	log, _ := os.ReadFile(filepath.Join(work, "bar-t9.log"))
	t.Logf("isolation %s; errors %q; the Shell's log:\n%s", rep.Network.Isolation, rep.Errors, log)
	return rep, string(log)
}

// fakePrefix is a staged system in dir whose phone-shell is the fake one.
func fakePrefix(t *testing.T, dir string) string {
	t.Helper()
	prefix := filepath.Join(dir, "prefix")
	if err := os.MkdirAll(filepath.Join(prefix, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(prefix, "bin", "phone-shell")); err != nil {
		t.Fatal(err)
	}
	return prefix
}

// lingerArg marks the process the fake Shell leaves behind in t: no
// other process on the host has it.
func lingerArg(t *testing.T) string {
	return fmt.Sprintf("kario-review-linger-%d-%s", os.Getpid(), t.Name())
}

// logLine is what the fake Shell said of k.
func logLine(log, k string) string {
	for _, l := range strings.Split(log, "\n") {
		if v, ok := strings.CutPrefix(l, k+": "); ok {
			return v
		}
	}
	return ""
}

// The review's Shell, and with it the app, sees nothing of the store's
// host (33-app-guidelines.md §2.3): not its processes (a PID namespace
// with its own /proc), not its files (a uid of its own, a root of its
// own), and it runs confined as an app is (no_new_privs, seccomp,
// Landlock), writing nothing of the system's and making no namespace.
// Before, it ran as the store's user with the host's /proc and files.
func TestReviewHidesTheHost(t *testing.T) {
	rep, log := fakeReview(t, NetSink, 0, false)
	pids := strings.Fields(logLine(log, "pids"))
	if len(pids) == 0 || len(pids) > 16 || slices.Contains(pids, strconv.Itoa(os.Getpid())) {
		t.Errorf("the Shell lists %d processes in /proc, this test's (%d) among them: %v", len(pids), os.Getpid(), slices.Contains(pids, strconv.Itoa(os.Getpid())))
	}
	if v := logLine(log, "secret"); !strings.HasPrefix(v, "unread") {
		t.Errorf("the Shell read a file of the store's user (%s)", v)
	}
	if v := logLine(log, "write prefix"); !strings.HasPrefix(v, "refused") {
		t.Errorf("the Shell wrote into the system's code (%s)", v)
	}
	if s, n := logLine(log, "seccomp"), logLine(log, "nonewprivs"); s != "2" || n != "1" {
		t.Errorf("the Shell runs with seccomp %q, no_new_privs %q", s, n)
	}
	if s := strings.Split(logLine(log, "sandbox"), ","); !slices.Contains(s, "landlock") || !slices.Contains(s, "seccomp") || !slices.Contains(s, "pid") {
		t.Errorf("the Shell's sandbox: %q", s)
	}
	if v := logLine(log, "unshare"); !strings.HasPrefix(v, "refused") {
		t.Errorf("the Shell made a user namespace (%s)", v)
	}
	if v := logLine(log, "listen"); v != "ok" {
		t.Errorf("the Shell cannot listen in the review's namespace: %s", v)
	}
	if v := logLine(log, "sockets"); v != "0" {
		t.Errorf("the Shell was handed %s sockets", v)
	}
	if len(rep.Devices) != 1 {
		t.Errorf("the record: %d runs: %q", len(rep.Devices), rep.Errors)
	}
}

// In forward mode the Shell and its apps have no way out but the
// recorder's: the runner's socket is out of their sight, and nothing they
// name reaches this host's loopback. Before, it was upstream.sock in the
// work directory, which the app reached by its path and asked for any
// destination, this host's loopback among them, unrecorded.
func TestForwardNoWayOut(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	reached := make(chan struct{}, 8)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			reached <- struct{}{}
			c.Close()
		}
	}()
	_, log := fakeReview(t, NetForward, l.Addr().(*net.TCPAddr).Port, false)
	if strings.Contains(log, ": connected") {
		t.Errorf("the Shell connected to the runner's way out")
	}
	select {
	case <-reached:
		t.Errorf("the Shell reached this host's loopback through the review's way out")
	case <-time.After(time.Second):
	}
}
