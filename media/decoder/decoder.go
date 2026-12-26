// Package decoder runs FFmpeg's programs, ffprobe and ffmpeg, and the MIDI
// synthesizer phone-midi, for the system services that hand them media
// from anywhere (a download, an MMS, Bluetooth, an app): a bug in a
// decoder must not be the service's, root or a user of its own
// (phone-audiod, phone-mediad). Whoever starts them,
// they run as a uid of their own (UID) without supplementary groups, in
// fresh namespaces, the network's empty, through phone-sandbox, as the
// camera's helper does (package camerad): a service running as root
// starts them so itself; for any service where the image has the
// decoders' socket (Socket), a root instance of phone-decoders@ that
// systemd starts for the connection does (Serve), on the descriptors of
// phone-decode, which the service runs in the decoder's place (Relay).
// Landlock lets them read and run their program and the system's
// libraries and nothing else, so they open no file by name and write
// none (on a kernel without, only the namespaces' launch starts them);
// the apps' seccomp filter, without sockets; bounded CPU time and memory;
// the first the kernel's OOM killer takes (OOMScore). They read the one
// file handed to them, as fd 3 (Input).
// As root without phone-sandbox they do not run. A service that is not
// root, away from the socket (a developer machine), runs them as its own
// user, in its groups, Landlock keeping its files from them.
package decoder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/sandbox"
	"github.com/kario-os/kario/subproc"
)

// UID is the decoders' user: beside the camera helper's (camerad.UID),
// below the apps'. It has no name in /etc/passwd.
const UID = 9901

// Memory is the private writable memory a decoder may map (RLIMIT_DATA):
// its pictures, its heap and its threads' stacks, 8 MiB each (FFmpeg
// decodes on up to 16 threads, and has threads of its own besides).
const Memory = 1 << 30

// OOMScore is the decoders' place for the kernel's OOM killer
// (oom_score_adj): before every app (the Shell places them at 990 at
// most, shell/oomscore.go), so a decoder a file blew up is what the
// killer ends, not the app in front or its service (docs/17 §5.6).
const OOMScore = 1000

// Socket is the decoders' socket on the image (phone-decoders.socket):
// systemd starts a root instance of phone-decoders@ for each connection,
// which starts the decoder phone-decode asks for (Serve).
const Socket = "/run/phone/decoders.sock"

// libraries are where the dynamic loader finds the system's libraries.
var libraries = []string{"/lib", "/lib64", "/usr/lib", "/usr/lib64"}

// ErrUnconfined is a decoder a service running as root would start without
// phone-sandbox (and away from the decoders' socket).
var ErrUnconfined = errors.New("does not run as root unconfined (no phone-sandbox)")

// ErrCPU is a decoder the kernel killed once it had used the CPU time its
// policy allowed (Ended).
var ErrCPU = errors.New("killed at its CPU-time limit")

// Config is how a service runs the decoders.
type Config struct {
	// Launcher is phone-sandbox; "" runs them unconfined, which only a
	// service that is not root does (a developer machine).
	Launcher string
	// Root: the service runs as root, so they get UID and fresh
	// namespaces, the network's empty.
	Root bool
	// Socket is the decoders' socket and Relay phone-decode: each decoder
	// is started by one of the socket's instances, as root starts it, for
	// the relay the service runs in its place (Command). Launcher and Root
	// do not count then.
	Socket, Relay string
}

// Find is the configuration of a service run from an install prefix (/usr
// on the image): phone-sandbox from its lib/phone/bin, and Socket where
// the image listens there, with phone-decode beside phone-sandbox.
func Find() Config {
	exe, err := os.Executable()
	if err != nil {
		return Config{Root: os.Geteuid() == 0}
	}
	return find(exe, os.Geteuid() == 0, Socket)
}

// find is the configuration of the service exe, in the prefix's bin, with
// the decoders' socket at socket where there is one.
func find(exe string, root bool, socket string) Config {
	c := Config{Root: root}
	bin := filepath.Join(filepath.Dir(filepath.Dir(exe)), "lib", "phone", "bin")
	if l := filepath.Join(bin, "phone-sandbox"); exists(l) {
		c.Launcher = l
	}
	if r := filepath.Join(bin, RelayName); exists(r) && exists(socket) {
		c.Socket, c.Relay = socket, r
	}
	return c
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// String is how the decoders run, for the service's log.
func (c Config) String() string {
	root := c.Root || os.Geteuid() == 0
	switch {
	case c.Socket != "":
		return "started by the root instances of " + c.Socket + " (phone-decoders@), as their own user without groups"
	case c.Launcher != "" && root:
		return "through " + c.Launcher + ", as their own user without groups"
	case c.Launcher != "":
		return "through " + c.Launcher + ", as this service's user in its groups (no " + Socket + ")"
	case root:
		return "no phone-sandbox in the install prefix: they do not run as root unconfined"
	}
	return "no phone-sandbox in the install prefix: they run unconfined"
}

// CPULimit is the CPU time a decoder given cpu may use: whole seconds,
// rounded up (0: no bound).
func CPULimit(cpu time.Duration) time.Duration {
	return time.Duration(math.Ceil(max(0, cpu.Seconds()))) * time.Second
}

// Policy is the sandbox of program, which may use cpu of CPU time
// (CPULimit). As root's, the namespaces stand in for Landlock where the
// kernel has none.
func (c Config) Policy(program string, cpu time.Duration) sandbox.Policy {
	p := sandbox.Policy{Code: append([]string{program}, libraries...), ReadFiles: []string{"/etc/ld.so.cache"},
		Helper: true, NoSockets: true, CPU: uint64(CPULimit(cpu) / time.Second), Memory: Memory, OOMScore: OOMScore}
	if c.Root {
		p.UID, p.Namespaces, p.LandlockOptional = UID, true, true
	}
	return p
}

// Command is name (ffprobe, ffmpeg or phone-midi, found on PATH) run with
// arg through the launcher, or through the decoders' socket for the relay this
// command is then, killed when ctx is done or once it has used cpu of CPU
// time. The caller hands it its input as fd 3 (Input) and runs it through
// package subproc (Start, Output). A name not on PATH fails with
// exec.ErrNotFound.
func (c Config) Command(ctx context.Context, cpu time.Duration, name string, arg ...string) (*exec.Cmd, error) {
	program, root, err := c.program(name)
	if err != nil {
		return nil, err
	}
	if c.Socket != "" {
		cmd := subproc.CommandContext(ctx, c.Relay, append([]string{c.Socket, strconv.FormatInt(int64(CPULimit(cpu)/time.Second), 10), name}, arg...)...)
		// The decoder holds the pipes the relay handed it until its instance
		// kills it, once the relay is gone.
		cmd.WaitDelay = relayWait
		return cmd, nil
	}
	c.Root = root
	if c.Launcher == "" {
		return subproc.CommandContext(ctx, program, arg...), nil
	}
	raw, err := json.Marshal(c.Policy(program, cpu))
	if err != nil {
		return nil, err
	}
	cmd := subproc.CommandContext(ctx, c.Launcher, append([]string{string(raw), program}, arg...)...)
	if c.Root {
		cmd.SysProcAttr.Cloneflags = syscall.CLONE_NEWNS | syscall.CLONE_NEWPID | syscall.CLONE_NEWIPC | syscall.CLONE_NEWUTS | syscall.CLONE_NEWNET
	}
	return cmd, nil
}

// Check is why Command would not run name: exec.LookPath's error, or
// ErrUnconfined as root without the launcher or the socket.
func (c Config) Check(name string) error {
	_, _, err := c.program(name)
	return err
}

// program is name found on PATH, and whether it would run as root.
func (c Config) program(name string) (string, bool, error) {
	program, err := exec.LookPath(name)
	if err != nil {
		return "", false, err
	}
	// A service running as root whose Config does not say so (the zero
	// one) still never starts a decoder as root.
	root := c.Root || os.Geteuid() == 0
	if root && c.Launcher == "" && c.Socket == "" {
		return "", true, fmt.Errorf("%s %w", name, ErrUnconfined)
	}
	return program, root, nil
}

// Ended is err, how cmd (Command's, given cpu) ended, as ErrCPU when the
// kernel killed it at that limit: SIGKILL once wait4 says it had used it
// (atLimit), or the relay's cpuExit for one its instance saw so.
func (c Config) Ended(cmd *exec.Cmd, cpu time.Duration, err error) error {
	limit, s := CPULimit(cpu), cmd.ProcessState
	if err == nil || s == nil || (c.Launcher == "" && c.Socket == "") || limit == 0 {
		return err
	}
	ws, ok := s.Sys().(syscall.WaitStatus)
	switch {
	case !ok:
		return err
	case c.Socket != "":
		if !ws.Exited() || ws.ExitStatus() != cpuExit {
			return err
		}
	case !ws.Signaled() || ws.Signal() != syscall.SIGKILL || !atLimit(s.UserTime()+s.SystemTime(), limit):
		return err
	}
	return fmt.Errorf("%w (%v)", ErrCPU, limit)
}

// atLimit is whether a decoder SIGKILL ended after it used used (wait4's
// time) was the kernel's kill at limit. The kernel checks the limit
// against a clock that charges each of its ticks wholly to the thread
// running at it; threads that run and sleep again between two ticks are
// charged nothing, and the decoder their time. wait4 reports the time
// used exactly: on a busy machine well short of the limit (818 ms of
// 1 s). Half the limit is still far beyond what any other SIGKILL comes
// after: each limit is several times what decoding takes.
func atLimit(used, limit time.Duration) bool {
	return used >= limit/2
}

// Input is f's file for a decoder to read as fd 3, through FFmpeg's fd
// protocol ("-fd 3" before the input "fd:"), read from the start. The
// decoder opens nothing: its uid could not open the file by any name,
// /dev/fd/3 either, so the service opens it again through /proc, a
// description of its own, seeked without moving f's offset. A service
// that may not open f by name either (not root, given the Shell's library
// or an app's file as a descriptor alone: opening through /proc checks the
// file's mode) gets f's own description back at its start: its decoders
// of f then take turns, each gone before the next reads, and f's offset
// is theirs.
func Input(f *os.File) (*os.File, error) {
	rc, err := f.SyscallConn()
	if err != nil {
		return nil, err
	}
	var in *os.File
	if cerr := rc.Control(func(fd uintptr) {
		in, err = os.Open("/proc/self/fd/" + strconv.FormatUint(uint64(fd), 10))
		if !errors.Is(err, os.ErrPermission) {
			return
		}
		var dup int
		if dup, err = unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 0); err != nil {
			return
		}
		if _, err = unix.Seek(dup, 0, unix.SEEK_SET); err != nil {
			unix.Close(dup)
			return
		}
		in = os.NewFile(uintptr(dup), f.Name())
	}); cerr != nil {
		return nil, cerr
	}
	return in, err
}
