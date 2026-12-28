package shell

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kario-os/kario/devctl"
)

// The selftest's computer with keys of its own (27-usb-typec.md §4.2): as
// kario device does, it makes a key pair the first time, offers the public
// key over the trusted cable for the person holding the phone to allow,
// and logs in with it through dropbear's client, as the developer account
// unless a step names another.

// pcLogin is what the computer keeps of its keys and sessions.
type pcLogin struct {
	dir  string
	keys map[string]devctl.Key
	// answer: the phone's answer to the offer under way, until dev-key
	// answer takes it.
	answer chan pcAnswer
	// held: the session dev-login-hold opened, what it said and its end.
	held     *exec.Cmd
	heldSaid *lockedBuffer
	heldDone chan error
}

// pcAnswer is the phone's answer to an offered key: the HTTP status and
// text kario device gets.
type pcAnswer struct {
	status int
	text   string
	err    error
}

// pcKeyName is the computer's own key, which dev-ssh, dev-debug -ssh and
// dev-forward log in with, as kario device does with its own.
const pcKeyName = "pc"

func (r *Runner) pcState() *pcLogin {
	if r.pc == nil {
		r.pc = &pcLogin{keys: map[string]devctl.Key{}}
	}
	return r.pc
}

// pcKey is the computer's key name, made the first time with dropbearkey
// (in the client's own format): its private key's file and its public key.
// On the simulated cable, where nothing logs in over SSH, a key of Go's
// stands in where dropbear is not installed.
func (r *Runner) pcKey(name string) (string, devctl.Key, error) {
	pc := r.pcState()
	if name == "" || name == "-" || strings.ContainsAny(name, "/. ") {
		return "", devctl.Key{}, fmt.Errorf("no key may be named %q", name)
	}
	if pc.dir == "" {
		dir, err := os.MkdirTemp("", "selftest-computer-")
		if err != nil {
			return "", devctl.Key{}, err
		}
		pc.dir = dir
	}
	file := filepath.Join(pc.dir, name)
	if k, ok := pc.keys[name]; ok {
		return file, k, nil
	}
	tool, err := exec.LookPath("dropbearkey")
	if err != nil && r.C.usb.sim {
		pub, _, err := ed25519.GenerateKey(nil)
		if err != nil {
			return "", devctl.Key{}, err
		}
		pc.keys[name] = devctl.KeyOf(pub, "selftest-"+name)
		return file, pc.keys[name], nil
	}
	if err != nil {
		return "", devctl.Key{}, fmt.Errorf("no dropbearkey (dropbear's) in the image: %w", err)
	}
	if out, err := exec.Command(tool, "-t", "ed25519", "-f", file).CombinedOutput(); err != nil {
		return "", devctl.Key{}, fmt.Errorf("dropbearkey: %v: %s", err, out)
	}
	out, err := exec.Command(tool, "-y", "-f", file).Output()
	if err != nil {
		return "", devctl.Key{}, fmt.Errorf("dropbearkey -y: %v", err)
	}
	for _, l := range strings.Split(string(out), "\n") {
		if !strings.HasPrefix(l, devctl.KeyType+" ") {
			continue
		}
		k, err := devctl.ParseKey(l)
		if err != nil {
			return "", devctl.Key{}, fmt.Errorf("dropbearkey's public key %q: %v", l, err)
		}
		k.Comment = "selftest-" + name
		pc.keys[name] = k
		return file, k, nil
	}
	return "", devctl.Key{}, fmt.Errorf("no public key in what dropbearkey -y said: %q", out)
}

// devKeyStep is the step dev-key: offer <name>, the computer offers its
// key name (made the first time) to the phone over the cable, as kario
// device does before it first logs in, and the step goes on once the
// phone asks with the key's fingerprint on the screen or has answered
// without asking; answer <status> [-> text], the phone's answer to it, the
// HTTP status kario device gets (200 allowed, 403 not) and its text.
func (r *Runner) devKeyStep(arg string) error {
	spec, want, _ := strings.Cut(arg, " -> ")
	f := strings.Fields(spec)
	switch {
	case len(f) == 2 && f[0] == "offer":
		return r.devKeyOffer(f[1])
	case len(f) == 2 && f[0] == "answer":
		if status, err := strconv.Atoi(f[1]); err == nil {
			return r.devKeyAnswer(status, strings.TrimSpace(want))
		}
	}
	return errors.New("usage: dev-key offer <name> | dev-key answer <status> [-> text]")
}

func (r *Runner) devKeyOffer(name string) error {
	_, key, err := r.pcKey(name)
	if err != nil {
		return err
	}
	pc := r.pcState()
	if pc.answer != nil {
		return errors.New("a key is offered already (dev-key answer)")
	}
	addr, _ := r.usbSharing()
	// The phone answers when the person holding it does: longer than the
	// computer's requests wait (usbComputer's do).
	limit := time.Duration(60*max(1, r.Scale)) * time.Second
	sim := r.C.usb.sim
	answer := make(chan pcAnswer, 1)
	pc.answer = answer
	go func() {
		var a pcAnswer
		a.err = r.C.usbComputer(addr, func(_ httpDo, dial dialPort, base string) error {
			req, err := http.NewRequest(http.MethodPost, base+devctl.KeyPath, strings.NewReader(key.Line()+"\n"))
			if err != nil {
				return err
			}
			req.Header.Set("Content-Type", "text/plain")
			a.status, a.text, err = pcPost(req, dial, sim, limit)
			return err
		})
		answer <- a
	}()
	// The question wraps the fingerprint where the screen ends: both of
	// its ends are on the screen.
	fp := key.Fingerprint()
	head, tail := fp[:20], fp[len(fp)-12:]
	screen, ok := r.waitFor(func(s string) bool {
		return len(answer) > 0 || strings.Contains(s, head) && strings.Contains(s, tail)
	}, 30000)
	if !ok {
		return fmt.Errorf("the phone did not ask about the key %s: %s", fp, screen)
	}
	return nil
}

// pcPost sends req from the computer and waits up to limit for the answer:
// its status and text. The emulator's computer dials from its own thread
// (usbComputer), which a client's transport would not.
func pcPost(req *http.Request, dial dialPort, sim bool, limit time.Duration) (int, string, error) {
	var resp *http.Response
	var err error
	if sim {
		resp, err = (&http.Client{Timeout: limit}).Do(req)
	} else {
		var conn net.Conn
		if conn, err = dial(80); err != nil {
			return 0, "", err
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(limit))
		req.Close = true
		if err = req.Write(conn); err != nil {
			return 0, "", err
		}
		resp, err = http.ReadResponse(bufio.NewReader(conn), req)
	}
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	return resp.StatusCode, strings.TrimSpace(string(body)), err
}

func (r *Runner) devKeyAnswer(status int, want string) error {
	pc := r.pcState()
	if pc.answer == nil {
		return errors.New("no key offered (dev-key offer)")
	}
	answer := pc.answer
	end := time.Now().Add(time.Duration(30*max(1, r.Scale)) * time.Second)
	for {
		select {
		case a := <-answer:
			pc.answer = nil
			r.C.Trace("dev-key answer: %d %q: %v", a.status, a.text, a.err)
			switch {
			case a.err != nil:
				return fmt.Errorf("the offer got no answer: %v", a.err)
			case a.status != status || !strings.Contains(a.text, want):
				return fmt.Errorf("the phone answered %d %q, not %d %q", a.status, a.text, status, want)
			}
			return nil
		default:
		}
		if time.Now().After(end) {
			return errors.New("the phone has not answered the offered key")
		}
		r.pump(20 * time.Millisecond)
	}
}

// pcSSH is dbclient in the emulator's computer logging in over the cable
// as account with the computer's key name (made the first time; "-" none)
// and running remote in the account's shell; a password, where the phone
// asks for one, is empty. extra goes before the account.
func (r *Runner) pcSSH(ctx context.Context, account, name, remote string, extra ...string) (*exec.Cmd, error) {
	dbclient, err := r.dbclient()
	if err != nil {
		return nil, err
	}
	args := []string{"-T", "-y", "-y"}
	if name != "-" {
		file, _, err := r.pcKey(name)
		if err != nil {
			return nil, err
		}
		args = append(args, "-i", file)
	}
	args = append(append(args, extra...), account+"@"+usbAddr, remote)
	cmd := exec.CommandContext(ctx, dbclient, args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=/tmp", "DROPBEAR_PASSWORD="}
	return cmd, nil
}

// devLogin is dbclient logging in as kario device does: as the developer
// account, with the computer's own key, which the phone must have allowed
// (dev-key offer pc).
func (r *Runner) devLogin(remote string, extra ...string) (*exec.Cmd, error) {
	if _, ok := r.pcState().keys[pcKeyName]; !ok {
		return nil, fmt.Errorf("the computer logs in as %s with its key, which it never offered (dev-key offer %s)", devctl.User, pcKeyName)
	}
	return r.pcSSH(context.Background(), devctl.User, pcKeyName, remote, extra...)
}

// devLoginStep is the step dev-login <account> <key>|- [!]<command> [->
// text]: the computer logs in over the cable as the account with its key
// (made the first time; - none, and an empty password) and runs command
// in the account's shell, $STATE naming the Shell's state directory (a
// selftest's own, not the phone's); ! wants the login or the command
// refused. What the command and the client said contains text.
func (r *Runner) devLoginStep(arg string) error {
	spec, want, _ := strings.Cut(arg, " -> ")
	f := strings.Fields(spec)
	if len(f) < 3 {
		return errors.New("usage: dev-login <account> <key>|- [!]<command> [-> text]")
	}
	command, refused := strings.CutPrefix(strings.Join(f[2:], " "), "!")
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(30*max(1, r.Scale))*time.Second)
	defer cancel()
	cmd, err := r.pcSSH(ctx, f[0], f[1], "STATE="+shWord(r.C.cfg.StateDir)+"; "+command)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	addr, _ := r.usbSharing()
	err = r.computer(addr, func(_ httpDo, _ dialPort, _ string) error { return cmd.Run() })
	got := strings.TrimSpace(out.String())
	r.C.Trace("dev-login %s %s %q: %v: %s", f[0], f[1], command, err, got)
	var exit *exec.ExitError
	switch {
	case err != nil && (!errors.As(err, &exit) || ctx.Err() != nil):
		return fmt.Errorf("dbclient as %s: %v: %s", f[0], err, got)
	case refused && err == nil:
		return fmt.Errorf("%s logged in and ran %q: %s", f[0], command, got)
	case !refused && err != nil:
		return fmt.Errorf("%s: %v: %s", f[0], err, got)
	case !strings.Contains(got, strings.TrimSpace(want)):
		return fmt.Errorf("as %s: %q, not %q", f[0], got, want)
	}
	return nil
}

// devLoginHold is the step dev-login-hold <account> <key>: the computer
// logs in as dev-login does and keeps the session open, its shell waiting,
// for dev-login-ended.
func (r *Runner) devLoginHold(arg string) error {
	f := strings.Fields(arg)
	if len(f) != 2 {
		return errors.New("usage: dev-login-hold <account> <key>")
	}
	pc := r.pcState()
	if pc.held != nil {
		return errors.New("a session is held already (dev-login-ended)")
	}
	cmd, err := r.pcSSH(context.Background(), f[0], f[1], "echo holding; exec sleep 3600")
	if err != nil {
		return err
	}
	said := &lockedBuffer{}
	cmd.Stdout, cmd.Stderr = said, said
	addr, _ := r.usbSharing()
	if err := r.computer(addr, func(_ httpDo, _ dialPort, _ string) error { return cmd.Start() }); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	pc.held, pc.heldSaid, pc.heldDone = cmd, said, done
	if _, ok := r.waitFor(func(string) bool { return len(done) > 0 || strings.Contains(said.String(), "holding") }, 30000); !ok || len(done) > 0 {
		r.devLoginDrop()
		return fmt.Errorf("no session held as %s: %s", f[0], strings.TrimSpace(said.String()))
	}
	return nil
}

// devLoginEnded is the step dev-login-ended [ms]: the session
// dev-login-hold opened has ended within ms (the phone ended it).
func (r *Runner) devLoginEnded(arg string) error {
	ms := 10000
	if s := strings.TrimSpace(arg); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil {
			return errors.New("usage: dev-login-ended [ms]")
		}
		ms = n
	}
	pc := r.pcState()
	if pc.held == nil {
		return errors.New("no session held (dev-login-hold)")
	}
	done, said := pc.heldDone, pc.heldSaid
	end := time.Now().Add(time.Duration(ms*max(1, r.Scale)) * time.Millisecond)
	for {
		select {
		case err := <-done:
			pc.held = nil
			r.C.Trace("dev-login-ended: %v: %s", err, strings.TrimSpace(said.String()))
			return nil
		default:
		}
		if time.Now().After(end) {
			r.devLoginDrop()
			return fmt.Errorf("the session went on %d ms: %s", ms, strings.TrimSpace(said.String()))
		}
		r.pump(20 * time.Millisecond)
	}
}

// devLoginDrop ends what the computer left open: the cases after, a run
// that stops at a failure too, find no session held and no key offered.
func (r *Runner) devLoginDrop() {
	if r.pc == nil {
		return
	}
	if h := r.pc.held; h != nil {
		_ = h.Process.Kill()
		<-r.pc.heldDone
		r.pc.held = nil
	}
	r.pc.answer = nil
}

// tcpListenStep is the step tcp-listen <port> [<address>[%<link>]...]:
// within a while the phone's TCP sockets listening on port are those, each
// with the link it is bound to (SO_BINDTODEVICE), where it is; none
// listed, none listens.
func (r *Runner) tcpListenStep(arg string) error {
	f := strings.Fields(arg)
	port := 0
	if len(f) > 0 {
		port, _ = strconv.Atoi(f[0])
	}
	if port <= 0 || port > 0xffff {
		return errors.New("usage: tcp-listen <port> [<address>[%<link>]...]")
	}
	want := slices.Sorted(slices.Values(f[1:]))
	var got []string
	var err error
	end := time.Now().Add(time.Duration(20*max(1, r.Scale)) * time.Second)
	for {
		if got, err = tcpListeners(port); err != nil {
			return err
		}
		if slices.Equal(got, want) {
			break
		}
		if time.Now().After(end) {
			return fmt.Errorf("listening on port %d: %q, not %q", port, got, want)
		}
		r.pump(50 * time.Millisecond)
	}
	say := strings.Join(got, " ")
	if say == "" {
		say = "nothing"
	}
	fmt.Fprintf(r.Out, "PHONE-TCP-LISTEN: port %d: %s\n", port, say)
	return nil
}

// tcpListeners is the phone's TCP sockets listening on port, sorted: each
// its address, with %link where it is bound to one, from the kernel's
// socket diagnostics (sock_diag) as ss reads them.
func tcpListeners(port int) ([]string, error) {
	var found []string
	for _, family := range []uint8{syscall.AF_INET, syscall.AF_INET6} {
		got, err := diagListeners(family, port)
		if err != nil {
			return nil, fmt.Errorf("sock_diag: %w", err)
		}
		found = append(found, got...)
	}
	slices.Sort(found)
	return found, nil
}

// The kernel's inet_diag layout (linux/inet_diag.h): a request
// (inet_diag_req_v2) and each answer (inet_diag_msg) after the netlink
// header; in the answer the socket's id (inet_diag_sockid) from byte 4.
const (
	sockDiagByFamily = 20
	tcpStateListen   = 10
	nlHeaderLen      = 16
	diagReqLen       = 56
	diagMsgLen       = 72
)

func diagListeners(family uint8, port int) ([]string, error) {
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, syscall.NETLINK_INET_DIAG)
	if err != nil {
		return nil, err
	}
	defer syscall.Close(fd)
	req := make([]byte, nlHeaderLen+diagReqLen)
	binary.NativeEndian.PutUint32(req[0:], uint32(len(req)))
	binary.NativeEndian.PutUint16(req[4:], sockDiagByFamily)
	binary.NativeEndian.PutUint16(req[6:], syscall.NLM_F_REQUEST|syscall.NLM_F_DUMP)
	req[nlHeaderLen], req[nlHeaderLen+1] = family, syscall.IPPROTO_TCP
	binary.NativeEndian.PutUint32(req[nlHeaderLen+4:], 1<<tcpStateListen)
	if err := syscall.Sendto(fd, req, 0, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}); err != nil {
		return nil, err
	}
	var found []string
	buf := make([]byte, 64<<10)
	for {
		n, _, err := syscall.Recvfrom(fd, buf, 0)
		if err != nil {
			return nil, err
		}
		msgs, err := syscall.ParseNetlinkMessage(buf[:n])
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			switch m.Header.Type {
			case syscall.NLMSG_DONE:
				return found, nil
			case syscall.NLMSG_ERROR:
				if len(m.Data) >= 4 {
					if errno := -int32(binary.NativeEndian.Uint32(m.Data)); errno > 0 {
						return nil, syscall.Errno(errno)
					}
				}
				return nil, errors.New("an error without a number")
			}
			d := m.Data
			if len(d) < diagMsgLen || int(binary.BigEndian.Uint16(d[4:])) != port {
				continue
			}
			ip := net.IP(slices.Clone(d[8:24]))
			if d[0] == syscall.AF_INET {
				ip = net.IP(slices.Clone(d[8:12]))
			}
			s := ip.String()
			if idx := int(binary.NativeEndian.Uint32(d[40:])); idx != 0 {
				name := strconv.Itoa(idx)
				if ifc, err := net.InterfaceByIndex(idx); err == nil {
					name = ifc.Name
				}
				s += "%" + name
			}
			found = append(found, s)
		}
	}
}
