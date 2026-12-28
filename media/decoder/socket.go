package decoder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/subproc"
)

// The decoders' socket (Socket, phone-decoders.socket: SOCK_SEQPACKET,
// Accept=yes). A service where the image has it runs phone-decode
// (RelayName) in a decoder's place: the relay sends one request with its
// descriptors, and systemd starts a root instance of phone-decoders@ for
// the connection, phone-decoderstart, which starts the decoder as a
// service running as root would (Serve) and answers how it ended. The
// relay ends as the decoder did; the instance kills a decoder whose relay
// is gone.

// RelayName is phone-decode, beside phone-sandbox in the install prefix's
// lib/phone/bin.
const RelayName = "phone-decode"

const (
	// maxFiles bounds the descriptors a request hands over: 0, 1, 2 and
	// the service's (mediad's player: the input and the sound's pipe).
	maxFiles = 8
	// maxRequest bounds a request: the program and its arguments.
	maxRequest = 64 << 10
	// maxCPU bounds the CPU time a request asks for, in seconds.
	maxCPU = 24 * 60 * 60
	// requestWait is how long an instance waits for its relay's request.
	requestWait = 10 * time.Second
	// relayWait is how long Wait waits for the pipes a relay handed its
	// decoder once the relay has ended; killWait how long an instance
	// waits for the decoder it killed.
	relayWait = 5 * time.Second
	killWait  = 2 * time.Second
	// The relay's exit status for a decoder the kernel killed at its
	// CPU-time limit (Ended), and for one that did not run.
	cpuExit  = 128 + int(syscall.SIGXCPU)
	failExit = 126
)

// programs are what a request may run: names the instance looks up on its
// own PATH, never a path of the service's. phone-amrenc is AMR-NB's
// encoder (package audio/amr), which an image with the patented formats
// has; it reads PCM and writes the file through the pipes it is handed,
// as FFmpeg's decoders read their input. phone-midi is audiod's MIDI
// synthesizer (audio/hifi).
var programs = []string{"ffprobe", "ffmpeg", "phone-amrenc", "phone-midi"}

// request is the relay's one message, with its descriptors (SCM_RIGHTS):
// its 0, 1 and 2, then those its service handed it (3 on: the input).
type request struct {
	Program string   `json:"program"`
	Args    []string `json:"args"`
	CPU     int64    `json:"cpu"` // seconds, 0 unbounded
}

func (r request) check() error {
	if !slices.Contains(programs, r.Program) {
		return fmt.Errorf("no decoder %q (only %v)", r.Program, programs)
	}
	if r.CPU < 0 || r.CPU > maxCPU {
		return fmt.Errorf("CPU time %d s, not within 0-%d s", r.CPU, maxCPU)
	}
	return nil
}

// reply is the instance's one message: how the decoder ended, or why it
// did not run.
type reply struct {
	Exit   int    `json:"exit"`
	Signal int    `json:"signal,omitempty"`
	CPU    bool   `json:"cpu,omitempty"` // killed at its CPU-time limit
	Error  string `json:"error,omitempty"`
}

// Relay is phone-decode; args are the socket, the CPU time in seconds,
// the program and its arguments. It hands the socket's instance its
// descriptors with the request and returns the exit status the decoder's
// end gives: its own; 128 and the signal that killed it (SIGKILL as
// itself, killed by it); cpuExit at its CPU-time limit; failExit, the
// error on its standard error, when it did not run. Killed, the relay
// leaves the connection closed, and the instance kills the decoder.
func Relay(args []string) int {
	files := handed()
	if len(args) < 3 {
		return relayFailed(errors.New("usage: phone-decode <socket> <CPU seconds> <program> [arg...]"))
	}
	cpu, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil {
		return relayFailed(fmt.Errorf("CPU time: %w", err))
	}
	raw, err := json.Marshal(request{Program: args[2], Args: args[3:], CPU: cpu})
	if err != nil {
		return relayFailed(err)
	}
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return relayFailed(err)
	}
	if err := unix.Connect(fd, &unix.SockaddrUnix{Name: args[0]}); err != nil {
		return relayFailed(fmt.Errorf("the decoders' socket %s: %w", args[0], err))
	}
	if err := unix.Sendmsg(fd, raw, unix.UnixRights(files...), nil, unix.MSG_NOSIGNAL); err != nil {
		return relayFailed(fmt.Errorf("the decoders' socket %s: %w", args[0], err))
	}
	b := make([]byte, 4096)
	n, err := unix.Read(fd, b)
	for err == unix.EINTR {
		n, err = unix.Read(fd, b)
	}
	var r reply
	switch {
	case err != nil:
		return relayFailed(fmt.Errorf("the decoders' socket %s: %w", args[0], err))
	case n <= 0:
		return relayFailed(fmt.Errorf("the decoders' socket %s answered nothing (refused, or its instance ended)", args[0]))
	case json.Unmarshal(b[:n], &r) != nil:
		return relayFailed(fmt.Errorf("the decoders' socket %s answered %q", args[0], b[:n]))
	case r.Error != "":
		return relayFailed(errors.New(r.Error))
	case r.CPU:
		return cpuExit
	case r.Signal == int(syscall.SIGKILL):
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		select {}
	case r.Signal != 0:
		return 128 + r.Signal
	}
	return r.Exit
}

func relayFailed(err error) int {
	fmt.Fprintln(os.Stderr, RelayName+":", err)
	return failExit
}

// handed is the descriptors the relay hands on: 0, 1 and 2, and those its
// service handed it after them (exec.Cmd's ExtraFiles: 3 on, one after
// another, inherited, so not close-on-exec, as every one Go opens is).
func handed() []int {
	fds := []int{0, 1, 2}
	for fd := 3; len(fds) < maxFiles; fd++ {
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err != nil || flags&unix.FD_CLOEXEC != 0 {
			break
		}
		fds = append(fds, fd)
	}
	return fds
}

// Serve answers one connection of the decoders' socket, conn (fd 3 of the
// phone-decoders@ instance systemd started for it), with c, phone-sandbox
// as root runs it (the decoders' uid, no groups, fresh namespaces): the
// relay's request read with its descriptors, the decoder started on them,
// how it ended answered. A decoder whose relay is gone (its service
// killed it, or ended) is killed. The error says why no decoder ran; how
// one ended is the relay's to tell.
func Serve(c Config, conn *os.File) error {
	// conn is used by its descriptor alone: unreachable, the garbage
	// collector would close it under the decoder.
	defer runtime.KeepAlive(conn)
	c.Socket, c.Relay = "", ""
	fd := int(conn.Fd())
	if err := unix.SetNonblock(fd, false); err != nil {
		return err
	}
	req, files, err := readRequest(fd, requestWait)
	if err != nil {
		return refuse(fd, err)
	}
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	cpu := time.Duration(req.CPU) * time.Second
	cmd, err := c.Command(context.Background(), cpu, req.Program, req.Args...)
	if err != nil {
		return refuse(fd, err)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr, cmd.ExtraFiles = files[0], files[1], files[2], files[3:]
	hup, unwatch, err := watchHangUp(fd)
	if err != nil {
		return refuse(fd, err)
	}
	defer unwatch()
	if err := subproc.Start(cmd); err != nil {
		return refuse(fd, fmt.Errorf("%s: %w", req.Program, err))
	}
	// The decoder's now: the relay's service sees their end with the
	// decoder's.
	for _, f := range files {
		f.Close()
	}
	files = nil
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		r := reply{Error: fmt.Sprint(err)}
		if s := cmd.ProcessState; s != nil {
			r = reply{CPU: errors.Is(c.Ended(cmd, cpu, err), ErrCPU)}
			if ws, ok := s.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				r.Signal = int(ws.Signal())
			} else {
				r.Exit = s.ExitCode()
			}
		}
		// A relay gone meanwhile wants no answer.
		if err := answer(fd, r); err != nil && !errors.Is(err, unix.EPIPE) && !errors.Is(err, unix.ECONNRESET) {
			return err
		}
		return nil
	case <-hup:
		_ = cmd.Process.Kill()
		select {
		case <-done:
		case <-time.After(killWait):
		}
		return nil
	}
}

// Refuse tells the relay on conn, a connection of the decoders' socket,
// why no decoder runs for it, once its request is read: a connection
// closed with what the relay sent unread is reset, and the relay reads
// that rather than why. err is returned.
func Refuse(conn *os.File, err error) error {
	defer runtime.KeepAlive(conn)
	fd := int(conn.Fd())
	_ = unix.SetNonblock(fd, false)
	if _, files, rerr := readRequest(fd, requestWait); rerr == nil {
		for _, f := range files {
			f.Close()
		}
	}
	return refuse(fd, err)
}

// readRequest reads the relay's request from fd within timeout, with its
// descriptors: 0, 1 and 2, maxFiles at most.
func readRequest(fd int, timeout time.Duration) (request, []*os.File, error) {
	deadline := time.Now().Add(timeout)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return request{}, nil, fmt.Errorf("no request in %v", timeout)
		}
		p := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := unix.Poll(p, int(left/time.Millisecond)+1)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return request{}, nil, err
		}
		if n > 0 {
			break
		}
	}
	b, oob := make([]byte, maxRequest), make([]byte, unix.CmsgSpace(4*maxFiles))
	n, oobn, flags, _, err := unix.Recvmsg(fd, b, oob, unix.MSG_CMSG_CLOEXEC)
	for err == unix.EINTR {
		n, oobn, flags, _, err = unix.Recvmsg(fd, b, oob, unix.MSG_CMSG_CLOEXEC)
	}
	if err != nil {
		return request{}, nil, err
	}
	var files []*os.File
	fail := func(err error) (request, []*os.File, error) {
		for _, f := range files {
			f.Close()
		}
		return request{}, nil, err
	}
	msgs, err := unix.ParseSocketControlMessage(oob[:oobn])
	if err != nil {
		return fail(err)
	}
	for _, m := range msgs {
		fds, err := unix.ParseUnixRights(&m)
		if err != nil {
			continue
		}
		for _, d := range fds {
			files = append(files, os.NewFile(uintptr(d), "fd "+strconv.Itoa(len(files))))
		}
	}
	var req request
	switch {
	case flags&unix.MSG_CTRUNC != 0:
		return fail(fmt.Errorf("the request hands more than %d descriptors", maxFiles))
	case flags&unix.MSG_TRUNC != 0:
		return fail(fmt.Errorf("the request is longer than %d bytes", maxRequest))
	case n == 0:
		return fail(errors.New("the connection ended before a request"))
	case len(files) < 3:
		return fail(fmt.Errorf("the request hands %d descriptors, not 0, 1 and 2", len(files)))
	}
	if err := json.Unmarshal(b[:n], &req); err != nil {
		return fail(fmt.Errorf("the request: %w", err))
	}
	if err := req.check(); err != nil {
		return fail(err)
	}
	return req, files, nil
}

// answer sends the relay on fd its reply.
func answer(fd int, r reply) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	for {
		if err := unix.Sendmsg(fd, raw, nil, nil, unix.MSG_NOSIGNAL); err != unix.EINTR {
			return err
		}
	}
}

// refuse tells the relay on fd why no decoder ran; err is returned.
func refuse(fd int, err error) error {
	_ = answer(fd, reply{Error: err.Error()})
	return err
}

// watchHangUp closes hup once the relay at the other end of fd closed its
// side, or fd failed. unwatch ends the watch and returns once it ended.
func watchHangUp(fd int) (hup <-chan struct{}, unwatch func(), err error) {
	var wake [2]int
	if err := unix.Pipe2(wake[:], unix.O_CLOEXEC); err != nil {
		return nil, nil, err
	}
	ch := make(chan struct{})
	go func() {
		defer close(ch)
		p := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLRDHUP}, {Fd: int32(wake[0]), Events: unix.POLLIN}}
		for {
			if _, err := unix.Poll(p, -1); err != unix.EINTR {
				return
			}
		}
	}()
	return ch, func() {
		unix.Close(wake[1])
		<-ch
		unix.Close(wake[0])
	}, nil
}
