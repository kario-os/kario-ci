package appreview

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// cgroupEnv names, for the tests that review in a cgroup, a delegated
// cgroup v2 directory that holds no process (a systemd scope with
// Delegate=yes whose own processes moved into a child group).
const cgroupEnv = "KARIO_REVIEW_CGROUP"

// The review's processes run as the first subordinate uid of this user,
// not as it, and none is left when the review ends, not even one in a
// session of its own that ignores SIGTERM.
func TestReviewEndsItsProcesses(t *testing.T) {
	rep, log := fakeReview(t, NetSink, 0, true)
	if _, err := strconv.Atoi(logLine(log, "linger")); err != nil {
		t.Fatalf("the fake Shell left nothing behind: %q", logLine(log, "linger"))
	}
	sb := rep.Sandbox
	if sb == nil || sb.UID == 0 || sb.UID == os.Getuid() || logLine(log, "uid") != strconv.Itoa(boxUID) {
		t.Fatalf("the sandbox: %+v; the Shell's uid %s", sb, logLine(log, "uid"))
	}
	for _, l := range []string{"user", "pid", "mount", "net", "uid", "nonewprivs", "landlock", "seccomp"} {
		if !slices.Contains(sb.Layers, l) {
			t.Errorf("the sandbox's layers %q lack %s", sb.Layers, l)
		}
	}
	if left := processesWith(lingerArg(t)); len(left) != 0 {
		t.Errorf("the process the Shell left behind outlived the review: %v", left)
	}
}

// processesWith are the processes on this host one of whose arguments
// is arg. (Not those of the review's uid: other user namespaces of this
// user may map its first subordinate id too.)
func processesWith(arg string) []int {
	var out []int
	dirs, _ := os.ReadDir("/proc")
	for _, d := range dirs {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", d.Name(), "cmdline"))
		if err == nil && slices.Contains(strings.Split(string(raw), "\x00"), arg) {
			out = append(out, pid)
		}
	}
	return out
}

// A review in a cgroup: a group of its own under the one given, bounded
// as the options say, removed at the end; the report says what it held.
func TestReviewCgroup(t *testing.T) {
	parent := os.Getenv(cgroupEnv)
	if parent == "" {
		t.Skipf("no %s (a delegated cgroup v2 directory holding no process)", cgroupEnv)
	}
	rep, _ := fakeReview(t, NetSink, 0, false, func(o *Options) { o.Cgroup, o.MemoryMB, o.Pids = parent, 256, 64 })
	sb := rep.Sandbox
	if sb == nil || !slices.Contains(sb.Layers, "cgroup") || sb.MemoryMax != 256<<20 || sb.PidsMax != 64 || sb.MemoryPeak == 0 {
		t.Fatalf("the sandbox: %+v", sb)
	}
	t.Logf("the review's cgroup held %d KB at most, %d processes and threads", sb.MemoryPeak>>10, sb.PidsPeak)
	if left, _ := filepath.Glob(filepath.Join(parent, "review-*")); len(left) != 0 {
		t.Errorf("groups left: %v", left)
	}
}

// A cgroup that cannot take the review's group (not delegated, not
// cgroup v2) stops the review: it does not run unbounded.
func TestReviewCgroupRefused(t *testing.T) {
	dir := t.TempDir()
	root, dev := testStore(t, dir)
	app := packed(t, sourceApp(t, dir, "fake",
		`{"id": "com.example.fake", "name": "Fake", "version": "1.0", "runtime": "js", "main": "main.js", "permissions": []}`, cleanMain), dev)
	rep, err := Run(Options{Package: app, Root: root, Prefix: fakePrefix(t, dir), Devices: []string{"bar-t9"}, Seconds: 1,
		Work: filepath.Join(dir, "work"), Cgroup: dir, Log: tlog{t}})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Network.Isolation != "none" || !strings.Contains(rep.Network.Why, "cgroup") || len(rep.Devices) != 0 || rep.Verdict != Flag ||
		len(rep.Reasons) != 1 || rep.Reasons[0].Kind != KindReviewFailed {
		t.Fatalf("a review without its cgroup: %s %+v %+v", rep.Verdict, rep.Network, rep.Reasons)
	}
}

// Forward mode's way out: the helper hands the runner one end of a
// socket pair for each connection, over a socket nothing else holds, and
// the runner connects it when the destination is public; this host is
// not.
func TestUpstreamPair(t *testing.T) {
	ctl, theirs, err := upstreamPair()
	if err != nil {
		t.Fatal(err)
	}
	defer ctl.Close()
	c, err := net.FileConn(theirs)
	theirs.Close()
	if err != nil {
		t.Fatal(err)
	}
	helper := c.(*net.UnixConn)
	go serveUpstream(ctl)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	dial := upstreamVia(helper)
	for _, host := range []string{"127.0.0.1", "localhost", "10.0.0.1", "169.254.169.254", "::1"} {
		start := time.Now()
		conn, _, err := dial(host, uint16(l.Addr().(*net.TCPAddr).Port))
		if err == nil {
			conn.Close()
			t.Errorf("%s: connected", host)
		} else if !strings.Contains(err.Error(), errNotPublic.Error()) || time.Since(start) > 5*time.Second {
			t.Errorf("%s: %v after %v", host, err, time.Since(start))
		}
	}
	if _, _, err := dial("evil.example\n127.0.0.1", 22); err == nil || !strings.Contains(err.Error(), "not a host name") {
		t.Errorf("a host with a line's end: %v", err)
	}
	helper.Close()
}

// A Shell's log stops at its cap, saying so once.
func TestCappedLog(t *testing.T) {
	var b bytes.Buffer
	w := &capped{w: &b, left: 10}
	for _, s := range []string{"12345", "67890ab", "cdef"} {
		if n, err := w.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("write %q: %d %v", s, n, err)
		}
	}
	if got := b.String(); !strings.HasPrefix(got, "1234567890\n[appreview: the rest of the log is left out") || strings.Count(got, "[appreview") != 1 {
		t.Fatalf("log %q", got)
	}
}

// The sandbox's Shell gets none of the runner's environment but its
// language and time zone.
func TestBoxEnv(t *testing.T) {
	t.Setenv("KARIO_STORE_SECRET", "s3cr3t")
	t.Setenv("LANG", "zh_CN.UTF-8")
	env := boxEnv("/opt/kario/usr", "bar-t9")
	want := []string{"PATH=/opt/kario/usr/bin:/usr/local/bin:/usr/bin:/bin", "HOME=/review/home", "TMPDIR=/review/tmp", DeviceEnv + "=bar-t9", "LANG=zh_CN.UTF-8"}
	for _, w := range want {
		if !slices.Contains(env, w) {
			t.Errorf("%s not in %q", w, env)
		}
	}
	if strings.Contains(strings.Join(env, "\n"), "s3cr3t") {
		t.Errorf("the runner's secret in %q", env)
	}
}

// The subordinate ids: the user's first range, by name or by number.
func TestSubID(t *testing.T) {
	f := filepath.Join(t.TempDir(), "subuid")
	if err := os.WriteFile(f, []byte("alice:100000:65536\n# x\n1070:165536:65536\nbob:0:10\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		uid   int
		first int
	}{{"alice", 1000, 100000}, {"xincui", 1070, 165536}, {"bob", 1001, 0}, {"carol", 1002, 0}} {
		got, err := subID(f, tc.name, tc.uid)
		if got != tc.first || (err == nil) != (tc.first != 0) {
			t.Errorf("%s: %d %v", tc.name, got, err)
		}
	}
}

// The records come back from the box as regular files only: never
// through a link, nothing past one directory down.
func TestCopyOut(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside")
	for p, body := range map[string]string{"bar-t9.json": "{}", "bar-t9-png/0001.png": "png", "bar-t9-png/deep/x": "x"} {
		if err := os.MkdirAll(filepath.Join(src, filepath.Dir(p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, p), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(src, "passwd")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dst, "bar-qwerty.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "bar-qwerty.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(dst, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	err = copyOut(src, fd, 0)
	if raw, _ := os.ReadFile(filepath.Join(dst, "bar-t9.json")); string(raw) != "{}" {
		t.Errorf("the record: %q", raw)
	}
	if raw, _ := os.ReadFile(filepath.Join(dst, "bar-t9-png", "0001.png")); string(raw) != "png" {
		t.Errorf("the snapshot: %q", raw)
	}
	for _, p := range []string{"passwd", "bar-t9-png/deep"} {
		if _, err := os.Lstat(filepath.Join(dst, p)); err == nil {
			t.Errorf("%s copied", p)
		}
	}
	if _, serr := os.Stat(outside); serr == nil || err == nil {
		t.Errorf("written through a link in the work directory (%v)", err)
	}
}
