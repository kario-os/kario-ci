package camerastart

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/camerad"
	"github.com/kario-os/kario/programs/sandboxcmd"
	"github.com/kario-os/kario/wire"
)

const (
	// capsEnv: the test binary runs as phone-camerastart with these
	// capabilities (their names) as its bounding set (bound).
	capsEnv   = "KARIO_CAMERASTART_CAPS"
	helperEnv = "KARIO_CAMERASTART_HELPER"
)

func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case "phone-sandbox":
		sandboxcmd.Main()
	case camerad.Program:
		// A helper stuck in the camera: it neither reads its socket nor ends.
		time.Sleep(time.Hour)
		os.Exit(1)
	case "phone-camerastart":
		Main()
		os.Exit(0)
	}
	if caps, ok := os.LookupEnv(capsEnv); ok {
		bound(caps)
	}
	os.Exit(m.Run())
}

// Root and the group's processes may ask, the group by the peer's own gid
// or a supplementary one; nobody by group when the group is unknown, gid
// 0 (root's group) included.
func TestAllowed(t *testing.T) {
	for _, c := range []struct {
		peer  wire.Peer
		gid   uint32
		known bool
		want  bool
	}{
		{wire.Peer{UID: 0, GID: 0}, 9807, true, true},
		{wire.Peer{UID: 0, GID: 0}, 0, false, true},
		{wire.Peer{UID: 9807, GID: 9807}, 9807, true, true},
		{wire.Peer{UID: 1000, GID: 1000, Groups: []uint32{44, 9807}}, 9807, true, true},
		{wire.Peer{UID: 1000, GID: 1000, Groups: []uint32{44}}, 9807, true, false},
		{wire.Peer{UID: 9900, GID: 44}, 9807, true, false},
		{wire.Peer{UID: 1000, GID: 0}, 0, false, false},
	} {
		if got := allowed(&c.peer, c.gid, c.known); got != c.want {
			t.Errorf("%+v, group %d (known %v): %v", c.peer, c.gid, c.known, got)
		}
	}
}

// It runs only as systemd's instance of an Accept=yes socket: one
// connection, for this process.
func TestConnection(t *testing.T) {
	for _, env := range [][2]string{{"", ""}, {"1", "1"}, {strconv.Itoa(os.Getpid()), "2"}, {strconv.Itoa(os.Getpid()), ""}} {
		t.Setenv("LISTEN_PID", env[0])
		t.Setenv("LISTEN_FDS", env[1])
		if f, err := connection(); err == nil {
			t.Errorf("LISTEN_PID=%q LISTEN_FDS=%q: %v", env[0], env[1], f.Name())
		}
	}
}

// pair is a connection as systemd hands it to an instance (a file) and
// the end of the process that opened it, this test.
func pair(t *testing.T) (*os.File, *net.UnixConn) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	conn, mine := os.NewFile(uintptr(fds[0]), "connection"), os.NewFile(uintptr(fds[1]), "mediad")
	nc, err := net.FileConn(mine)
	mine.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nc.Close() })
	return conn, nc.(*net.UnixConn)
}

// ask sends line on a new connection served as phone-camerastart serves
// one, and returns what came back and what serve returned.
func ask(t *testing.T, line, group, helper string) (string, error) {
	t.Helper()
	conn, nc := pair(t)
	if _, err := io.WriteString(nc, line); err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	go func() {
		errc <- serve(conn, group, helper)
		conn.Close()
	}()
	got, err := io.ReadAll(nc)
	if err != nil {
		t.Fatal(err)
	}
	return string(got), <-errc
}

// The helper runs for root and the group alone (by the credentials the
// kernel recorded); a refused peer and a missing helper are told why.
// As root the helper runs through phone-sandbox only: the emulator's test
// (servicepaths-test.sh) has that.
func TestServe(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("as root the helper needs phone-sandbox beside it")
	}
	g, err := user.LookupGroupId(strconv.Itoa(os.Getegid()))
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	helper := filepath.Join(dir, "phone-camerad")
	ran := helper + ".ran"
	script := "#!/bin/sh\n: > \"$0.ran\"\n[ \"$1\" = --list ] && echo '{\"id\":\"/cam0\",\"model\":\"m\",\"location\":\"back\",\"rotation\":90}'\nexit 0\n"
	if err := os.WriteFile(helper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := ask(t, "{\"list\":true}\n", g.Name, helper)
	if err != nil || got != "{\"id\":\"/cam0\",\"model\":\"m\",\"location\":\"back\",\"rotation\":90}\n" {
		t.Errorf("the group's: %q, %v", got, err)
	}
	if err := os.Remove(ran); err != nil {
		t.Fatalf("the helper did not run: %v", err)
	}
	got, err = ask(t, "{\"list\":true}\n", "kario-no-such-group", helper)
	if err == nil || !strings.HasPrefix(got, `{"error":"refused uid `) {
		t.Errorf("not in the group: %q, %v", got, err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the helper ran for a peer refused")
	}
	got, err = ask(t, "{\"list\":true}\n", g.Name, filepath.Join(dir, "none"))
	if err == nil || !strings.Contains(got, "no such file") {
		t.Errorf("no helper: %q, %v", got, err)
	}
}

// An instance kills the helper it runs once the helper outstays its time,
// with what its unit leaves it: root whose bounding set is the unit's
// CapabilityBoundingSet=. phone-sandbox gave the helper a user of its own
// (camerad.UID), which root may signal only with CAP_KILL: without it the
// kill failed (EPERM), and a stuck helper kept the camera and the
// connection while the instance waited for it. The helper here neither
// reads its socket nor ends; it is gone, and the connection ended, once
// mediad shut its side (camerad's stopWait later), once --list outstayed
// camerad.ListWait, or once its instance died: its parent-death signal,
// which the kernel sends as the instance, so with CAP_KILL too (on the
// phone systemd also ends it with the instance's cgroup).
func TestStuckHelperKilled(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root: the instance's capabilities and the helper's user")
	}
	caps, mask := unitCaps(t)
	const start = `{"camera":"back","w":60,"h":80,"fps":15}`
	listed := fmt.Sprintf("%s --list took longer than %s", camerad.Program, camerad.ListWait)
	for _, c := range []struct {
		name, request string
		end           func(*instance)
		within        time.Duration
		reply, log    string
	}{
		{"mediad hung up", start, func(in *instance) { _ = in.conn.CloseWrite() }, 10 * time.Second,
			"", "after mediad shut the socket: killed\n"},
		{"list", `{"list":true}`, func(*instance) {}, camerad.ListWait + 10*time.Second,
			`{"error":"` + listed + `"}`, listed + "\n"},
		{"instance died", start, func(in *instance) { _ = in.cmd.Process.Kill() }, 5 * time.Second, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			in := startInstance(t, caps, installed(t))
			if _, err := io.WriteString(in.conn, c.request+"\n"); err != nil {
				t.Fatal(err)
			}
			hp := helperOf(in.cmd.Process.Pid)
			if hp == 0 {
				t.Fatalf("no helper as uid %d in 10 s; the instance logged:\n%s", camerad.UID, in.logged())
			}
			defer func() {
				if uid(status(hp)) == strconv.Itoa(camerad.UID) {
					_ = syscall.Kill(hp, syscall.SIGKILL)
				}
			}()
			if eff, err := strconv.ParseUint(status(in.cmd.Process.Pid)["CapEff"], 16, 64); err != nil || eff != mask {
				t.Fatalf("the instance's capabilities %x (%v), not its unit's %x (%s)", eff, err, mask, caps)
			}
			c.end(in)
			_ = in.conn.SetReadDeadline(time.Now().Add(c.within))
			got, err := io.ReadAll(in.conn)
			if err != nil || !gone(hp, time.Second) {
				t.Fatalf("the helper (pid %d) still runs and the connection is open %s later (%v); the instance, its bounding set %s, logged:\n%s",
					hp, c.within, err, caps, in.logged())
			}
			if !strings.Contains(string(got), c.reply) {
				t.Errorf("mediad read %q, wanting %q", got, c.reply)
			}
			select {
			case <-in.done:
			case <-time.After(5 * time.Second):
				t.Fatalf("the instance runs on without its helper; it logged:\n%s", in.logged())
			}
			if !strings.Contains(in.logged(), c.log) {
				t.Errorf("the instance logged:\n%s\nwanting %q", in.logged(), c.log)
			}
		})
	}
}

// capabilities are the numbers of the capabilities phone-camerad@.service
// may name.
var capabilities = map[string]uintptr{"CAP_KILL": unix.CAP_KILL, "CAP_SETGID": unix.CAP_SETGID,
	"CAP_SETUID": unix.CAP_SETUID, "CAP_SYS_ADMIN": unix.CAP_SYS_ADMIN}

// unitCaps is the bounding set of phone-camerad@.service, which its
// instances run in as root: the capabilities' names, and the mask
// /proc/<pid>/status shows of them.
func unitCaps(t *testing.T) (string, uint64) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "yocto", "meta-phone", "recipes-phone", "phone-fw", "files", "phone-camerad@.service"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^CapabilityBoundingSet=(.*)$`).FindAllSubmatch(raw, -1)
	if len(m) != 1 {
		t.Fatalf("phone-camerad@.service: %d CapabilityBoundingSet= lines", len(m))
	}
	caps := string(m[0][1])
	var mask uint64
	for _, name := range strings.Fields(caps) {
		c, ok := capabilities[name]
		if !ok {
			t.Fatalf("phone-camerad@.service: no number known for %s", name)
		}
		mask |= 1 << c
	}
	return caps, mask
}

// bound runs the test binary again as phone-camerastart, as systemd starts
// an instance of phone-camerad@: root whose bounding set is caps alone,
// which are then all the capabilities it has; fd 3, the connection, for
// this process (LISTEN_PID, LISTEN_FDS).
func bound(caps string) {
	// The bounding set is the thread's, and the exec keeps that of the
	// thread it runs on.
	runtime.LockOSThread()
	keep := map[uintptr]bool{}
	for _, name := range strings.Fields(caps) {
		c, ok := capabilities[name]
		if !ok {
			fatal(fmt.Errorf("no number known for %s", name))
		}
		keep[c] = true
	}
	for c := uintptr(0); ; c++ {
		if keep[c] {
			continue
		}
		if err := unix.Prctl(unix.PR_CAPBSET_DROP, c, 0, 0, 0); err == unix.EINVAL {
			break
		} else if err != nil {
			fatal(fmt.Errorf("dropping capability %d: %w", c, err))
		}
	}
	exe, err := os.Executable()
	if err != nil {
		fatal(err)
	}
	env := []string{"LISTEN_PID=" + strconv.Itoa(os.Getpid()), "LISTEN_FDS=1"}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, capsEnv+"=") {
			env = append(env, kv)
		}
	}
	fatal(syscall.Exec(exe, []string{"phone-camerastart", "--helper", os.Getenv(helperEnv)}, env))
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "camerastart.test:", err)
	os.Exit(125)
}

// installed lays the helper out as the instance finds it in lib/phone/bin:
// the test binary as phone-camerad (stuck) with phone-sandbox beside it,
// in a directory the helper's own user reaches. It returns the helper.
func installed(t *testing.T) string {
	t.Helper()
	exe, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "camerastart")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(dir, camerad.Program)
	if err := os.WriteFile(helper, exe, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(camerad.Program, filepath.Join(dir, "phone-sandbox")); err != nil {
		t.Fatal(err)
	}
	return helper
}

// instance is phone-camerastart as systemd runs it for a connection of
// phone-camerad.socket.
type instance struct {
	cmd  *exec.Cmd
	conn *net.UnixConn // mediad's end
	log  string        // the file of its standard error, and the helper's
	done chan struct{} // closed once it ended
}

// startInstance starts an instance as root whose bounding set is caps, for
// the helper at helper.
func startInstance(t *testing.T, caps, helper string) *instance {
	t.Helper()
	conn, nc := pair(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	logf, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	in := &instance{conn: nc, log: logf.Name(), done: make(chan struct{})}
	in.cmd = exec.Command(exe, "-test.run=^$")
	in.cmd.Env = append(os.Environ(), capsEnv+"="+caps, helperEnv+"="+helper)
	in.cmd.ExtraFiles = []*os.File{conn}
	in.cmd.Stderr = logf
	err = in.cmd.Start()
	conn.Close()
	logf.Close()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = in.cmd.Wait()
		close(in.done)
	}()
	t.Cleanup(func() {
		_ = in.cmd.Process.Kill()
		<-in.done
	})
	return in
}

func (in *instance) logged() string {
	raw, _ := os.ReadFile(in.log)
	return string(raw)
}

// status is the fields of /proc/<pid>/status; nil once the process is gone.
func status(pid int) map[string]string {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return nil
	}
	fields := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok {
			fields[k] = strings.TrimSpace(v)
		}
	}
	return fields
}

// helperOf is the child of the process pid once phone-sandbox gave it the
// helper's user, within 10 s; 0 if none.
func helperOf(pid int) int {
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		dirs, _ := filepath.Glob("/proc/[0-9]*")
		for _, d := range dirs {
			child, _ := strconv.Atoi(filepath.Base(d))
			st := status(child)
			if st["PPid"] == strconv.Itoa(pid) && uid(st) == strconv.Itoa(camerad.UID) {
				return child
			}
		}
	}
	return 0
}

// uid is the real user id a status shows, "" without one.
func uid(st map[string]string) string {
	if f := strings.Fields(st["Uid"]); len(f) > 0 {
		return f[0]
	}
	return ""
}

// gone: the process ended within d (a zombie not yet reaped too). Its
// files close as it exits, a moment before it is a zombie.
func gone(pid int, d time.Duration) bool {
	for end := time.Now().Add(d); ; time.Sleep(10 * time.Millisecond) {
		if st := status(pid); st == nil || strings.HasPrefix(st["State"], "Z") {
			return true
		}
		if time.Now().After(end) {
			return false
		}
	}
}
