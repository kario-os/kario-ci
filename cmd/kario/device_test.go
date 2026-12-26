package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kario-os/kario/devctl"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/programs/devcmd"
)

// The test binary is phone-dev on the fake phone: the fake ssh runs it so.
func init() {
	if os.Getenv("KARIO_TEST_PHONE_DEV") == "1" {
		devcmd.Main()
		os.Exit(0)
	}
}

// fakeSSH runs the remote command the way sshd does (the words joined, to
// sh -c) with phone-dev on the PATH and the session's connection on the
// cable; it writes its arguments, one per line, to $FAKE_SSH_ARGS. With
// $FAKE_SSH_SAYS set, it says that and fails as ssh does (exit status
// 255) without running anything. With $FAKE_SSH_ALLOWED set, the phone
// refuses the key, as dropbear does, until that file is there. The command
// is a child, never the ssh process itself (a real one runs on the phone;
// Debian's sh -c forks even its last command), so killing ssh leaves it
// running here as on any machine.
const fakeSSH = `#!/bin/sh
for a in "$@"; do printf '%s\n' "$a"; done >> "$FAKE_SSH_ARGS"
if [ -n "$FAKE_SSH_SAYS" ]; then
	printf '%s\n' "$FAKE_SSH_SAYS" >&2
	exit 255
fi
if [ -n "$FAKE_SSH_ALLOWED" ] && [ ! -e "$FAKE_SSH_ALLOWED" ]; then
	echo "dev@10.71.0.1: Permission denied (publickey)." >&2
	exit 255
fi
while [ $# -gt 0 ] && [ "${1#-}" != "$1" ]; do shift; done
shift
export SSH_CONNECTION="10.71.0.10 40000 10.71.0.1 22" KARIO_TEST_PHONE_DEV=1 PATH="$FAKE_PHONE_BIN:$PATH"
sh -c "$*"
`

// fakePhone is the Shell's side of the developer link: it answers as a
// phone in developer mode with a trusted computer (or, refuse set, as one
// that is not) and keeps what it was asked.
type fakePhone struct {
	mu      sync.Mutex
	refuse  string
	reqs    []devctl.Request
	pkgs    [][]byte
	trusted string
	// ads is what the phone's scan finds in what it installs.
	ads string
	// debug answers a debug request (dap_test.go).
	debug func(conn net.Conn, r *bufio.Reader, req devctl.Request)
}

func (f *fakePhone) serve(t *testing.T, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer conn.Close()
			r := bufio.NewReader(conn)
			req, err := devctl.ReadRequest(r)
			if err != nil {
				_ = devctl.WriteReply(conn, devctl.Reply{Error: err.Error()})
				return
			}
			f.mu.Lock()
			f.reqs = append(f.reqs, req)
			refuse := f.refuse
			f.mu.Unlock()
			if refuse != "" {
				_ = devctl.WriteReply(conn, devctl.Reply{Error: refuse})
				return
			}
			switch req.Op {
			case devctl.OpInstall:
				_ = devctl.WriteReply(conn, devctl.Reply{OK: true})
				raw := make([]byte, req.Size)
				if _, err := io.ReadFull(r, raw); err != nil {
					t.Error(err)
					return
				}
				f.mu.Lock()
				f.pkgs = append(f.pkgs, raw)
				ads := f.ads
				f.mu.Unlock()
				_ = devctl.WriteReply(conn, devctl.Reply{OK: true, Text: "installed com.example.my_app 1.0 (developer D, store dev)", Ads: ads})
			case devctl.OpTrust:
				f.mu.Lock()
				f.trusted = req.Key
				f.mu.Unlock()
				_ = devctl.WriteReply(conn, devctl.Reply{OK: true, Text: "trusting the development store"})
			case devctl.OpLogs:
				_ = devctl.WriteReply(conn, devctl.Reply{OK: true})
				_, _ = io.WriteString(conn, "first line\nsecond line\n")
			case devctl.OpDebug:
				if f.debug == nil {
					_ = devctl.WriteReply(conn, devctl.Reply{Error: "no debugger here"})
					return
				}
				f.debug(conn, r, req)
			case devctl.OpPush, devctl.OpUpdate:
				_ = devctl.WriteReply(conn, devctl.Reply{OK: true})
				raw := make([]byte, req.Size)
				if _, err := io.ReadFull(r, raw); err != nil {
					t.Error(err)
					return
				}
				f.mu.Lock()
				f.pkgs = append(f.pkgs, raw)
				f.mu.Unlock()
				if req.Op == devctl.OpUpdate {
					_ = devctl.WriteReply(conn, devctl.Reply{OK: true, More: true, Text: " 50% installing"})
				}
				_ = devctl.WriteReply(conn, devctl.Reply{OK: true, Text: fmt.Sprintf("%s %s %d %o", req.Op, req.Path, req.Size, req.Mode)})
			case devctl.OpPull, devctl.OpScreenshot, devctl.OpBugreport, devctl.OpStandbyReport:
				body := map[string]string{devctl.OpPull: "file " + req.Path, devctl.OpScreenshot: "\x89PNG picture", devctl.OpBugreport: "PK zip",
					devctl.OpStandbyReport: fmt.Sprintf("Standby report (%d.0 h)\n", req.Hours)}[req.Op]
				_ = devctl.WriteReply(conn, devctl.Reply{OK: true, Size: int64(len(body)), Note: "said beside " + req.Op})
				_, _ = io.WriteString(conn, body)
			case devctl.OpForward:
				_ = devctl.WriteReply(conn, devctl.Reply{OK: true, Text: "forwarding"})
				_, _ = io.WriteString(conn, "phone-dev: developer mode is off\n")
			default:
				_ = devctl.WriteReply(conn, devctl.Reply{OK: true, Text: req.Op + " " + req.App})
			}
		}()
	}
}

// The phone's handlers run on goroutines of their own, and phone-dev talks
// to them from another process: only f.mu orders a test's reads after what
// they wrote, so the tests read through these.
func (f *fakePhone) ops() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.reqs {
		out = append(out, r.Op)
	}
	return out
}

func (f *fakePhone) last() devctl.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reqs[len(f.reqs)-1]
}

// sent is what the phone was sent (installs, pushes, updates), in order.
func (f *fakePhone) sent() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.pkgs)
}

func (f *fakePhone) trust() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.trusted
}

// startFakePhone serves the fake Shell's socket and points kario at it
// through the fake ssh ($KARIO_SSH): the phone, a scratch directory, and
// the file the ssh arguments go to.
func startFakePhone(t *testing.T) (*fakePhone, string, string) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "bin")
	_ = os.MkdirAll(bin, 0o755)
	if err := os.Symlink(self, filepath.Join(bin, devctl.Program)); err != nil {
		t.Fatal(err)
	}
	ssh := filepath.Join(tmp, "ssh")
	if err := os.WriteFile(ssh, []byte(fakeSSH), 0o755); err != nil {
		t.Fatal(err)
	}
	run, err := os.MkdirTemp("", "kario-device-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	ln, err := net.Listen("unix", filepath.Join(run, devctl.Sock))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	phone := &fakePhone{}
	go phone.serve(t, ln)
	args := filepath.Join(tmp, "ssh-args")
	t.Setenv("FAKE_SSH_ARGS", args)
	t.Setenv("FAKE_PHONE_BIN", bin)
	t.Setenv(devctl.RunDirEnv, run)
	t.Setenv("KARIO_SSH", ssh)
	t.Setenv("KARIO_DEVICE", "")
	t.Setenv("KARIO_DEVICE_KEY", filepath.Join(tmp, "config", "devkey"))
	t.Setenv("FAKE_SSH_ALLOWED", "")
	t.Setenv("FAKE_SSH_SAYS", "")
	return phone, tmp, args
}

// kario device runs phone-dev over ssh, which reaches the (fake) Shell:
// a project is signed with a development store whose root goes first,
// logs come back as the app wrote them, the phone's refusal is the error.
func TestDevice(t *testing.T) {
	phone, tmp, args := startFakePhone(t)
	kario := func(a ...string) (string, error) {
		var out, errOut bytes.Buffer
		err := deviceCommand(a, strings.NewReader(""), &out, &errOut)
		return out.String() + errOut.String(), err
	}

	dir := newTestProject(t)
	store := filepath.Join(tmp, "devstore")
	out, err := kario("install", "-devstore", store, "-open", dir)
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if got := strings.Join(phone.ops(), " "); got != "trust install restart" {
		t.Fatalf("the phone was asked: %s", got)
	}
	key, _ := os.ReadFile(filepath.Join(store, "trust", "dev.pub"))
	if got := phone.trust(); got != strings.TrimSpace(string(key)) {
		t.Fatalf("trusted %q, the store's root is %q", got, key)
	}
	first := phone.sent()[0]
	p, err := pkg.Open(first, pkg.LoadRoots(filepath.Join(store, "trust")))
	if err != nil || !strings.Contains(string(p.Manifest), "com.example.my_app") {
		t.Fatalf("the package the phone got: %v", err)
	}
	if !strings.Contains(out, "installed com.example.my_app 1.0") || !strings.Contains(out, "restart com.example.my_app") {
		t.Fatalf("output:\n%s", out)
	}
	sshArgs, _ := os.ReadFile(args)
	withKey := "-i" + filepath.Join(tmp, "config", "devkey") + "\n-oIdentitiesOnly=yes\n-oPasswordAuthentication=no\n-oKbdInteractiveAuthentication=no\n"
	if !strings.Contains(string(sshArgs), withKey+"-T\ndev@"+devctl.USBAddr+"\n"+devctl.Program+"\n") {
		t.Fatalf("ssh ran as:\n%s", sshArgs)
	}

	pkgFile := filepath.Join(tmp, "app.phoneapp")
	_ = os.WriteFile(pkgFile, first, 0o644)
	if out, err := kario("-to", "dev@phone", "install", pkgFile); err != nil {
		t.Fatalf("install a package file: %v\n%s", err, out)
	} else if sent := phone.sent(); len(sent) != 2 || !bytes.Equal(sent[1], first) {
		t.Fatalf("install a package file: the phone got %d files\n%s", len(sent), out)
	}
	if ops := phone.ops(); ops[len(ops)-1] != devctl.OpInstall || ops[len(ops)-2] != devctl.OpRestart {
		t.Fatalf("a package file without -devstore sent no root first: %v", ops)
	}
	if sshArgs, _ = os.ReadFile(args); !strings.Contains(string(sshArgs), "dev@phone") {
		t.Fatal("-to was not the ssh target")
	}

	if out, err := kario("logs", "-f", "com.example.my_app"); err != nil || out != "first line\nsecond line\n" {
		t.Fatalf("logs: %v %q", err, out)
	}
	if last := phone.last(); !last.Follow || last.App != "com.example.my_app" || devctl.ViaAddr(last.Via) != devctl.USBAddr {
		t.Fatalf("logs asked %+v", last)
	}
	for _, op := range []string{"reload", "restart", "uninstall"} {
		if out, err := kario(op, "com.example.my_app"); err != nil || !strings.Contains(out, op+" com.example.my_app") {
			t.Fatalf("%s: %v %q", op, err, out)
		}
	}
	if out, err := kario("shell", "echo", "on the phone"); err != nil || out != "on the phone\n" {
		t.Fatalf("shell: %v %q", err, out)
	}

	phone.mu.Lock()
	phone.refuse = "developer mode is off on the phone (Settings › Developer mode)"
	phone.mu.Unlock()
	n := len(phone.ops())
	if _, err := kario("install", "-devstore", store, dir); err == nil || !strings.Contains(err.Error(), "developer mode is off") {
		t.Fatalf("a refusal: %v", err)
	}
	if ops := phone.ops()[n:]; strings.Join(ops, " ") != "trust" {
		t.Fatalf("went on after the phone refused: %v", ops)
	}
	if _, err := kario("reload", "com.example.my_app; reboot"); err == nil || !strings.Contains(err.Error(), "not an app id") {
		t.Fatalf("a command line in an app id: %v", err)
	}
	if _, err := kario("bogus", "x"); err == nil {
		t.Fatal("an unknown command")
	}
}

// The phone installs from the computer without a dialog whatever its scan
// for advertising and tracking finds; kario device install prints what it
// found as a warning on standard error and goes on (-open restarts the
// app). One it finds nothing in gets no warning.
func TestDeviceInstallWarnsOfAdvertising(t *testing.T) {
	phone, tmp, _ := startFakePhone(t)
	kario := func(a ...string) (string, string, error) {
		var out, errOut bytes.Buffer
		err := deviceCommand(a, strings.NewReader(""), &out, &errOut)
		return out.String(), errOut.String(), err
	}
	found := "main.js:2:8: pos.baidu.com [ads: Baidu Union]"
	phone.mu.Lock()
	phone.ads = found
	phone.mu.Unlock()
	dir, store := newTestProject(t), filepath.Join(tmp, "devstore")
	out, errOut, err := kario("install", "-devstore", store, "-open", dir)
	if err != nil {
		t.Fatalf("install: %v\n%s%s", err, out, errOut)
	}
	if !strings.Contains(out, "installed com.example.my_app 1.0") || !strings.Contains(errOut, devctl.AdsWarning+found+"\n") || strings.Contains(out, "warning") {
		t.Fatalf("standard output:\n%s\nstandard error:\n%s\nwant the warning on standard error", out, errOut)
	}
	if got := strings.Join(phone.ops(), " "); got != "trust install restart" {
		t.Fatalf("the phone was asked: %s", got)
	}
	phone.mu.Lock()
	phone.ads = ""
	phone.mu.Unlock()
	if out, errOut, err := kario("install", "-devstore", store, dir); err != nil || !strings.Contains(out, "installed com.example.my_app 1.0") || strings.Contains(out+errOut, "warning") {
		t.Fatalf("install, nothing found: %v\n%s%s", err, out, errOut)
	}
}

// The tools beside apps reach the phone with every argument as it was
// typed, whatever the remote shell makes of the command line; files come
// back whole into the file named, with what the phone says beside them on
// standard error.
func TestDeviceTools(t *testing.T) {
	phone, tmp, args := startFakePhone(t)
	kario := func(a ...string) (string, string, error) {
		var out, errOut bytes.Buffer
		err := deviceCommand(a, strings.NewReader(""), &out, &errOut)
		return out.String(), errOut.String(), err
	}
	last := phone.last
	lastSent := func() string {
		sent := phone.sent()
		return string(sent[len(sent)-1])
	}

	local := filepath.Join(tmp, "a file.sh")
	_ = os.WriteFile(local, []byte("#!/bin/sh\necho hi\n"), 0o755)
	if out, _, err := kario("push", local, "com.example.my_app:files/it's here.sh"); err != nil || out != "push com.example.my_app:files/it's here.sh 18 755\n" {
		t.Fatalf("push: %v %q", err, out)
	}
	if got := lastSent(); got != "#!/bin/sh\necho hi\n" {
		t.Fatalf("pushed %q", got)
	}
	if _, _, err := kario("push", tmp, "x"); err == nil {
		t.Fatal("pushed a directory")
	}

	if out, _, err := kario("pull", "com.example.my_app:/files/notes.db", tmp); err != nil || !strings.Contains(out, filepath.Join(tmp, "notes.db")) {
		t.Fatalf("pull into a directory: %v %q", err, out)
	}
	if got, _ := os.ReadFile(filepath.Join(tmp, "notes.db")); string(got) != "file com.example.my_app:/files/notes.db" {
		t.Fatalf("pulled %q", got)
	}
	shot := filepath.Join(tmp, "shot.png")
	if out, errOut, err := kario("screenshot", "-o", shot); err != nil || !strings.Contains(out, shot+" (12 bytes)") || !strings.Contains(errOut, "said beside screenshot") {
		t.Fatalf("screenshot: %v %q %q", err, out, errOut)
	}
	if got, _ := os.ReadFile(shot); string(got) != "\x89PNG picture" {
		t.Fatalf("screenshot file %q", got)
	}
	wd, _ := os.Getwd()
	_ = os.Chdir(tmp)
	_, _, err := kario("bugreport")
	_ = os.Chdir(wd)
	if reports, _ := filepath.Glob(filepath.Join(tmp, "bugreport-*.zip")); err != nil || len(reports) != 1 {
		t.Fatalf("bugreport: %v %v", err, reports)
	}

	if out, errOut, err := kario("standby-report", "-hours", "9"); err != nil || out != "Standby report (9.0 h)\n" || !strings.Contains(errOut, "said beside standby-report") {
		t.Fatalf("standby-report: %v %q %q", err, out, errOut)
	}
	if out, _, err := kario("standby-report"); err != nil || out != fmt.Sprintf("Standby report (%d.0 h)\n", devctl.StandbyHours) {
		t.Fatalf("standby-report without hours: %v %q", err, out)
	}
	if _, _, err := kario("standby-report", "-hours", "0"); err == nil {
		t.Fatal("standby-report of 0 hours")
	}

	if _, _, err := kario("key", "down", "shift+right", "enter"); err != nil || !slices.Equal(last().Keys, []string{"down", "shift+right", "enter"}) {
		t.Fatalf("key: %v %+v", err, last())
	}
	if _, _, err := kario("type", "it's", "$HOME; reboot"); err != nil || last().Text != "it's $HOME; reboot" {
		t.Fatalf("type: %v %q", err, last().Text)
	}
	if _, _, err := kario("type", "two\nlines"); err == nil {
		t.Fatal("a control character went into the command line")
	}
	if _, _, err := kario("syslog", "-f", "-u", "phone-pushd.service", "-n", "20"); err != nil {
		t.Fatal(err)
	}
	if r := last(); r.Op != devctl.OpSyslog || !r.Follow || r.Unit != "phone-pushd.service" || r.Lines != 20 {
		t.Fatalf("syslog asked %+v", r)
	}
	if _, _, err := kario("reboot", "bootloader"); err != nil || last().Target != devctl.RebootBootloader {
		t.Fatalf("reboot: %v %+v", err, last())
	}
	if _, _, err := kario("reboot", "recovery"); err != nil || last().Op != devctl.OpReboot || last().Target != devctl.RebootRecovery {
		t.Fatalf("reboot recovery: %v %+v", err, last())
	}
	if _, _, err := kario("reboot", "recovery", "now"); err == nil {
		t.Fatal("reboot with two targets")
	}

	bundle := filepath.Join(tmp, "update.raucb")
	_ = os.WriteFile(bundle, []byte("a signed bundle"), 0o644)
	if out, _, err := kario("update", bundle); err != nil || out != " 50% installing\nupdate  15 0\n" || lastSent() != "a signed bundle" {
		t.Fatalf("update: %v %q", err, out)
	}

	if out, errOut, err := kario("forward", "8080", "80"); err != nil || !strings.Contains(out, "forwarding\nphone-dev: developer mode is off") || !strings.Contains(errOut, "localhost:8080 reaches the phone's port 80") {
		t.Fatalf("forward: %v %q %q", err, out, errOut)
	}
	if r := last(); r.Op != devctl.OpForward || r.Port != 80 || r.Reverse {
		t.Fatalf("forward asked %+v", r)
	}
	sshArgs, _ := os.ReadFile(args)
	if !strings.Contains(string(sshArgs), "-oExitOnForwardFailure=yes\n-L8080:127.0.0.1:80\n-T\n") {
		t.Fatalf("ssh ran as:\n%s", sshArgs)
	}
	if _, _, err := kario("reverse", "9000", "3000"); err != nil {
		t.Fatal(err)
	}
	if r := last(); r.Port != 9000 || !r.Reverse {
		t.Fatalf("reverse asked %+v", r)
	}
	if sshArgs, _ = os.ReadFile(args); !strings.Contains(string(sshArgs), "-R127.0.0.1:9000:127.0.0.1:3000\n") {
		t.Fatalf("ssh ran as:\n%s", sshArgs)
	}
	if _, _, err := kario("reverse", "80", "3000"); err == nil {
		t.Fatal("a reverse forward onto a system port")
	}
	if _, _, err := kario("forward", "8080", "http"); err == nil {
		t.Fatal("a port that is not one")
	}

	phone.mu.Lock()
	phone.refuse = "only the developer directory (/var/lib/phone/dev) and the data of apps installed in developer mode (APP-ID:PATH) are the computer's to read and write"
	phone.mu.Unlock()
	if _, _, err := kario("pull", "/etc/shadow", filepath.Join(tmp, "shadow")); err == nil || !strings.Contains(err.Error(), "the phone: only the developer directory") {
		t.Fatalf("a refused pull: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tmp, "shadow")); !os.IsNotExist(err) {
		t.Fatal("a refused pull left a file")
	}
	if left, _ := filepath.Glob(filepath.Join(tmp, ".kario-device-*")); len(left) != 0 {
		t.Fatalf("left behind %v", left)
	}
}

// ssh gets limits, so a phone that is not there (the cable out, the phone
// off or asleep) fails in seconds and a session whose link went ends
// within a minute, not when TCP gives up; -ssh's own options come first,
// which is what ssh keeps. ssh giving up so is "the phone does not
// answer", not a login that failed.
func TestDeviceSSHLimits(t *testing.T) {
	_, tmp, args := startFakePhone(t)
	kario := func(a ...string) error {
		var out bytes.Buffer
		return deviceCommand(a, strings.NewReader(""), &out, &out)
	}
	ran := func(a ...string) string {
		_ = os.Remove(args)
		if err := kario(a...); err != nil {
			t.Errorf("%s: %v", a, err)
		}
		got, _ := os.ReadFile(args)
		return string(got)
	}
	limits := "-oConnectTimeout=10\n-oServerAliveInterval=15\n-oServerAliveCountMax=4\n"
	for _, a := range [][]string{{"logs", "-f", "com.example.my_app"}, {"shell", "true"}, {"forward", "8080", "80"}} {
		if got := ran(a...); !strings.HasPrefix(got, limits) {
			t.Errorf("%s: ssh ran as:\n%s", a, got)
		}
	}
	ssh := os.Getenv("KARIO_SSH")
	if got := ran("-ssh", ssh+" -oConnectTimeout=3 -oServerAliveInterval=0", "reload", "com.example.my_app"); !strings.HasPrefix(got, "-oConnectTimeout=3\n-oServerAliveInterval=0\n"+limits) {
		t.Errorf("-ssh's options: ssh ran as:\n%s", got)
	}
	t.Setenv("KARIO_SSH", ssh+" -oServerAliveCountMax=1")
	if got := ran("shell", "true"); !strings.HasPrefix(got, "-oServerAliveCountMax=1\n"+limits) {
		t.Errorf("$KARIO_SSH's options: ssh ran as:\n%s", got)
	}
	t.Setenv("KARIO_SSH", ssh)

	for _, said := range []string{
		"ssh: connect to host 10.71.0.1 port 22: Connection timed out",
		"ssh: connect to host 10.71.0.1 port 22: Operation timed out",
		"Connection timed out during banner exchange\nConnection to 10.71.0.1 port 22 timed out",
		"Timeout, server 10.71.0.1 not responding.",
	} {
		t.Setenv("FAKE_SSH_SAYS", said)
		for _, a := range [][]string{{"reload", "com.example.my_app"}, {"logs", "-f", "com.example.my_app"}, {"shell"}, {"screenshot", "-o", filepath.Join(tmp, "shot.png")}} {
			if err := kario(a...); err == nil || !strings.HasPrefix(err.Error(), "the phone does not answer at 10.71.0.1: ") {
				t.Errorf("%s after ssh said %q: %v", a, said, err)
			}
		}
	}
	t.Setenv("FAKE_SSH_SAYS", "ssh: connect to host phone.local port 22: Connection timed out")
	if err := kario("-to", "dev@phone.local", "reload", "com.example.my_app"); err == nil || !strings.HasPrefix(err.Error(), "the phone does not answer at phone.local: ") {
		t.Errorf("-to: %v", err)
	}
	t.Setenv("FAKE_SSH_SAYS", "ssh: connect to host 10.71.0.1 port 22: Connection refused")
	if err := kario("reload", "com.example.my_app"); err == nil || !strings.HasPrefix(err.Error(), "ssh could not reach dev@10.71.0.1: ") {
		t.Errorf("a refused connection: %v", err)
	}
}

// One writer for both outputs, as a terminal or an editor's console is:
// what the session writes to each arrives whole and in its order, and what
// ssh says still tells why it failed. Before, os/exec's two copies wrote
// to that writer at once (the race detector, 2026-12-14).
func TestDeviceShellOneWriter(t *testing.T) {
	startFakePhone(t)
	const n = 200
	var out bytes.Buffer
	loop := fmt.Sprintf("i=0; while [ $i -lt %d ]; do echo out$i; echo err$i >&2; i=$((i+1)); done", n)
	if err := deviceCommand([]string{"-key=", "shell", loop}, strings.NewReader(""), &out, &out); err != nil {
		t.Fatalf("shell: %v\n%s", err, out.String())
	}
	next := map[string]int{}
	for _, line := range strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n") {
		stream := strings.TrimRight(line, "0123456789")
		if stream != "out" && stream != "err" || line != fmt.Sprintf("%s%d", stream, next[stream]) {
			t.Fatalf("line %q, want out%d or err%d:\n%s", line, next["out"], next["err"], out.String())
		}
		next[stream]++
	}
	if next["out"] != n || next["err"] != n {
		t.Fatalf("%d lines of standard output and %d of error output, want %d of each", next["out"], next["err"], n)
	}
	out.Reset()
	err := deviceCommand([]string{"-key=", "shell", "echo out; echo 'Connection to 10.71.0.1 port 22 timed out' >&2; exit 255"}, strings.NewReader(""), &out, &out)
	if err == nil || !strings.HasPrefix(err.Error(), "the phone does not answer at 10.71.0.1: ") || !strings.Contains(out.String(), "out\n") {
		t.Fatalf("ssh timing out: %v %q", err, out.String())
	}
}

func TestRemoteWord(t *testing.T) {
	for in, want := range map[string]string{
		"com.example.app":  "com.example.app",
		"-f":               "-f",
		"a b":              "'a b'",
		"it's":             `'it'\''s'`,
		"$HOME":            "'$HOME'",
		"":                 "''",
		"files/x.db":       "files/x.db",
		"key+/=AAAA":       "key+/=AAAA",
		"com.a.b:files/x":  "com.a.b:files/x",
		"a;reboot":         "'a;reboot'",
		"`id`":             "'`id`'",
		"name with \"q\"":  `'name with "q"'`,
		"100%":             "100%",
		"user@host":        "user@host",
		"a,b":              "a,b",
		"tab\there":        "'tab\there'",
		"\u4e2d\u6587.txt": "'\u4e2d\u6587.txt'",
	} {
		if got := remoteWord(in); got != want {
			t.Errorf("remoteWord(%q) = %q, want %q", in, got, want)
		}
	}
}
