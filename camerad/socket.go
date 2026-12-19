package camerad

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Where phone-mediad runs as a user of its own (docs/17 §5.8), the helper
// is not its child: phone-camerad.socket (Accept=yes) has systemd start a
// phone-camerad@ instance for each connection, as root, which runs the
// helper as List and Start would in a mediad running as root (Serve), the
// connection itself the helper's fd 3. mediad sends one Request line; then
// the connection carries what the helper's socket carries (the hello with
// the surface's memfd, the focus lines and commands), or the cameras
// --list printed, or {"error": "..."} when the instance could not run the
// helper.

// Request is mediad's line on phone-camerad.socket: the cameras (List), or
// a helper on Camera for upright frames of W×H at most FPS a second.
type Request struct {
	List   bool   `json:"list,omitempty"`
	Camera string `json:"camera,omitempty"`
	W      int    `json:"w,omitempty"`
	H      int    `json:"h,omitempty"`
	FPS    int    `json:"fps,omitempty"`
}

const (
	maxRequest    = 4 << 10 // a request's line
	maxCameraName = 256
	maxPixels     = 1920 * 1080 // the largest surface the helper is asked for
	maxFPS        = 60          // the helper's --fps takes 1 to 60
	// requestWait is how long an instance waits for mediad's line.
	requestWait = 10 * time.Second
	// ListWait bounds an instance's --list, as mediad's own wait does.
	ListWait = 20 * time.Second
	// endWait is how long mediad waits, past stopWait, for an instance
	// to have killed its helper and systemd to have closed the connection.
	endWait = 2 * time.Second
)

func checkSize(w, h int) error {
	if w <= 0 || h <= 0 || w > maxPixels || h > maxPixels || w*h > maxPixels {
		return fmt.Errorf("bad frame size %dx%d", w, h)
	}
	return nil
}

// check refuses what the helper's command line would take otherwise: a
// camera that reads as an option or has control characters in it, a size
// or a rate it is never asked for.
func (r Request) check() error {
	if r.List {
		return nil
	}
	if r.Camera == "" || len(r.Camera) > maxCameraName || strings.HasPrefix(r.Camera, "-") ||
		strings.ContainsFunc(r.Camera, func(c rune) bool { return c < 0x20 || c == 0x7f }) {
		return fmt.Errorf("bad camera %q", r.Camera)
	}
	if err := checkSize(r.W, r.H); err != nil {
		return err
	}
	if r.FPS < 1 || r.FPS > maxFPS {
		return fmt.Errorf("bad frame rate %d", r.FPS)
	}
	return nil
}

func startArgs(camera string, w, h, fps int) []string {
	return []string{"--camera", camera, "--size", fmt.Sprintf("%dx%d", w, h), "--fps", fmt.Sprint(fps)}
}

// ask connects to c.Socket and sends req.
func (c Config) ask(req Request, timeout time.Duration) (*net.UnixConn, error) {
	nc, err := net.DialTimeout("unix", c.Socket, timeout)
	if err != nil {
		return nil, err
	}
	conn := nc.(*net.UnixConn)
	line, err := json.Marshal(req)
	if err == nil {
		_ = conn.SetWriteDeadline(time.Now().Add(timeout))
		_, err = conn.Write(append(line, '\n'))
		_ = conn.SetWriteDeadline(time.Time{})
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// listSocket is List through c.Socket.
func listSocket(c Config, timeout time.Duration) ([]Camera, error) {
	conn, err := c.ask(Request{List: true}, timeout)
	if err != nil {
		return nil, fmt.Errorf("%s --list: %w", Program, err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	var out bytes.Buffer
	if _, err := io.Copy(&limited{w: &out, n: 64 << 10}, conn); err != nil {
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return nil, fmt.Errorf("%s --list took longer than %s", Program, timeout)
		}
		return nil, fmt.Errorf("%s --list: %w", Program, err)
	}
	var cams []Camera
	for _, line := range strings.Split(out.String(), "\n") {
		var msg struct {
			Camera
			Error string `json:"error"`
		}
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		if msg.Error != "" {
			return nil, errors.New(msg.Error)
		}
		if msg.ID != "" && len(cams) < maxCameras {
			cams = append(cams, msg.Camera)
		}
	}
	sortCameras(cams)
	return cams, nil
}

// startSocket asks c.Socket for a helper; its hello is still to be read.
func startSocket(c Config, camera string, w, h, fps int, timeout time.Duration) (*Helper, error) {
	conn, err := c.ask(Request{Camera: camera, W: w, H: h, FPS: fps}, timeout)
	if err != nil {
		return nil, err
	}
	return &Helper{conn: conn, done: make(chan struct{})}, nil
}

// Serve answers one connection of phone-camerad.socket, conn (fd 3 of the
// phone-camerad@ instance systemd started for it), with c, which runs the
// helper as root does (c.Root: its own uid, the video group, fresh
// namespaces): mediad's request read, the cameras listed, or the helper
// started with conn as its socket. A helper still there stopWait after
// mediad shut its side is killed, as mediad kills one it started; where
// the kill fails Serve returns at once, so that the instance ends and
// systemd ends the helper with it. The error says why the instance
// answered no helper, or how the helper ended.
func Serve(c Config, conn *os.File) error {
	// conn is used by its descriptor alone but for the helper's start:
	// unreachable, the garbage collector would close it under the list or
	// a refusal.
	defer runtime.KeepAlive(conn)
	fd := int(conn.Fd())
	// The helper gets the socket as it got its end of a socket pair.
	if err := unix.SetNonblock(fd, false); err != nil {
		return err
	}
	req, err := readRequest(fd, requestWait)
	if err != nil {
		return refuse(fd, err)
	}
	if req.List {
		cams, err := List(c, ListWait)
		if err != nil {
			return refuse(fd, err)
		}
		var out []byte
		for _, cam := range cams {
			line, _ := json.Marshal(cam)
			out = append(append(out, line...), '\n')
		}
		return writeAll(fd, out)
	}
	if err := req.check(); err != nil {
		return refuse(fd, err)
	}
	cmd, err := c.command(startArgs(req.Camera, req.W, req.H, req.FPS)...)
	if err != nil {
		return refuse(fd, err)
	}
	cmd.ExtraFiles = []*os.File{conn}
	hup, unwatch, err := watchHangUp(fd)
	if err != nil {
		return refuse(fd, err)
	}
	defer unwatch()
	if err := cmd.Start(); err != nil {
		return refuse(fd, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ended := func(err error) error {
		if err != nil {
			return fmt.Errorf("%s on %s: %w", Program, req.Camera, err)
		}
		return nil
	}
	select {
	case err := <-done:
		return ended(err)
	case <-hup:
	}
	select {
	case err := <-done:
		return ended(err)
	case <-time.After(stopWait):
		if kill(cmd, Program+" on "+req.Camera) != nil {
			return fmt.Errorf("%s on %s still ran %s after mediad shut the socket and was not killed", Program, req.Camera, stopWait)
		}
		<-done
		return fmt.Errorf("%s on %s still ran %s after mediad shut the socket: killed", Program, req.Camera, stopWait)
	}
}

// readRequest reads the request's line from fd, a byte at a time: what
// follows it is the helper's to read.
func readRequest(fd int, timeout time.Duration) (Request, error) {
	deadline := time.Now().Add(timeout)
	var line []byte
	b := make([]byte, 1)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return Request{}, fmt.Errorf("no request in %s", timeout)
		}
		p := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		if _, err := unix.Poll(p, int(left/time.Millisecond)+1); err != nil {
			if err == unix.EINTR {
				continue
			}
			return Request{}, err
		}
		if p[0].Revents == 0 {
			continue
		}
		n, err := unix.Read(fd, b)
		if err == unix.EINTR || err == unix.EAGAIN {
			continue
		}
		if err != nil {
			return Request{}, err
		}
		if n == 0 {
			return Request{}, errors.New("the connection ended before a request")
		}
		if b[0] == '\n' {
			break
		}
		if line = append(line, b[0]); len(line) > maxRequest {
			return Request{}, errors.New("the request is too long")
		}
	}
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		return Request{}, fmt.Errorf("the request: %w", err)
	}
	return req, nil
}

// Refuse tells mediad on conn, a connection of phone-camerad.socket, why
// there is no helper, as Serve does, once its request is read: a
// connection closed with what mediad sent unread is reset, and mediad
// reads that rather than why. err is returned.
func Refuse(conn *os.File, err error) error {
	defer runtime.KeepAlive(conn)
	fd := int(conn.Fd())
	_, _ = readRequest(fd, requestWait)
	return refuse(fd, err)
}

// refuse tells mediad why there is no helper, as a helper would; err is
// returned.
func refuse(fd int, err error) error {
	line, _ := json.Marshal(map[string]string{"error": err.Error()})
	_ = writeAll(fd, append(line, '\n'))
	return err
}

func writeAll(fd int, b []byte) error {
	for len(b) > 0 {
		n, err := unix.Write(fd, b)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

// watchHangUp closes hup once the other end of fd shut its side (or
// closed), or fd failed: data mediad sends meanwhile (focus) stays for the
// helper. unwatch ends the watch and returns once it ended: a poll left
// blocked holds the connection open, so mediad would not see a helper
// that crashed end.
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
