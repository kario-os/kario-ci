// Package camerad is phone-mediad's side of phone-camerad, the camera helper
// (src/, C++): a program that runs one camera through libcamera, with its
// software ISP where Linux drives no ISP (the OnePlus 6T's), and puts the
// frames upright into a surface (media.Surface) it hands over. mediad starts
// it through phone-sandbox (Config.Policy) only while someone looks at the
// camera, so the sensor and the lens are powered no longer than that.
//
// The helper's socket is fd 3. It sends one JSON object a line: first
// {"hello": Hello} with the surface's memfd, then {"focus": {"position": n}}
// after each focus sweep, or {"error": "..."} before it ends on a failure.
// It reads one command a line ("focus": sweep the lens again) and stops the
// camera and ends when the socket closes.
package camerad

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/sandbox"
)

// Program is the helper's name in lib/phone/bin.
const Program = "phone-camerad"

// UID is the helper's user: below the apps' (the Shell gives them 10000
// and up), above the system's (below 1000). It has no name in /etc/passwd;
// its group is video's (Config.GID), which owns the camera's device nodes.
const UID = 9900

// Devices are the device nodes the helper opens: the media controller and
// V4L2 nodes libcamera drives, and where the software ISP allocates its
// buffers (DMA heaps, udmabuf). The GPU's render node comes with the GPU.
var Devices = []string{"/dev/media*", "/dev/video*", "/dev/v4l-subdev*", "/dev/dma_heap/*", "/dev/udmabuf"}

// maxCameras bounds what --list may print.
const maxCameras = 16

// Camera is one of the cameras --list prints.
type Camera struct {
	ID       string `json:"id"`
	Model    string `json:"model"`
	Location string `json:"location"` // back, front, external or unknown
	Rotation int    `json:"rotation"`
}

// Hello is what the helper says once the camera runs: the camera, the
// surface's size (upright), libcamera's pixel format and buffer size, the
// orientation libcamera left to the helper (EXIF's numbers) and whether it
// focuses a lens.
type Hello struct {
	Camera
	W           int    `json:"w"`
	H           int    `json:"h"`
	Format      string `json:"format"`
	Buffer      string `json:"buffer"`
	Orientation int    `json:"orientation"`
	Lens        bool   `json:"lens"`
}

// Config is how mediad runs the helper.
type Config struct {
	Program  string // the helper
	Launcher string // phone-sandbox; "" runs the helper unconfined (a developer machine)
	// Root: mediad runs as root, so the helper gets its own uid, the video
	// group and fresh namespaces, the network's empty.
	Root   bool
	GID    uint32
	Env    []string  // added to the helper's environment
	Stderr io.Writer // the helper's standard error: its and libcamera's log
}

// Policy is the helper's sandbox (24-sku-framework.md §8.4): its own uid,
// no network, Landlock letting it run the system's code (libcamera, its IPA
// modules, Mesa) and read its configuration and sysfs, and open only the
// camera's device nodes and the GPU's render node (the software ISP draws
// on the GPU); seccomp; no data directory.
func (c Config) Policy() sandbox.Policy {
	p := sandbox.Policy{Code: []string{"/usr", "/lib", "/lib64", filepath.Dir(c.Program)},
		ReadOnly: []string{"/etc", "/sys", "/proc"}, Devices: Devices, GPU: true, Helper: true}
	if c.Root {
		p.UID, p.GID, p.Namespaces = UID, c.GID, true
	}
	return p
}

// env is the helper's environment: libcamera's warnings only, no shader
// cache (the helper has nowhere to write one), and the LIBCAMERA_ settings
// of mediad's environment (a systemd drop-in's: the software ISP's mode,
// the log levels).
func (c Config) env() []string {
	env := []string{"LIBCAMERA_LOG_LEVELS=*:WARN", "MESA_SHADER_CACHE_DISABLE=true"}
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "LIBCAMERA_") {
			env = append(env, kv)
		}
	}
	return append(env, c.Env...)
}

func (c Config) command(args ...string) (*exec.Cmd, error) {
	attr := &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	var cmd *exec.Cmd
	if c.Launcher == "" {
		cmd = exec.Command(c.Program, args...)
	} else {
		raw, err := json.Marshal(c.Policy())
		if err != nil {
			return nil, err
		}
		cmd = exec.Command(c.Launcher, append([]string{string(raw), c.Program}, args...)...)
		if c.Root {
			attr.Cloneflags = syscall.CLONE_NEWNS | syscall.CLONE_NEWPID | syscall.CLONE_NEWIPC | syscall.CLONE_NEWUTS | syscall.CLONE_NEWNET
		}
	}
	cmd.SysProcAttr = attr
	cmd.Env = c.env()
	cmd.Stderr = c.Stderr
	return cmd, nil
}

// List runs the helper with --list: the cameras libcamera finds, by id (of
// two on a side, a device tree's first: the 6T's main sensor is on CCI bus
// 0, its second one on bus 1).
func List(c Config, timeout time.Duration) ([]Camera, error) {
	cmd, err := c.command("--list")
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	cmd.Stdout = &limited{w: &out, n: 64 << 10}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		<-done
		return nil, fmt.Errorf("%s --list took longer than %s", Program, timeout)
	}
	if err != nil {
		return nil, fmt.Errorf("%s --list: %w", Program, err)
	}
	var cams []Camera
	for _, line := range strings.Split(out.String(), "\n") {
		var cam Camera
		if json.Unmarshal([]byte(line), &cam) == nil && cam.ID != "" && len(cams) < maxCameras {
			cams = append(cams, cam)
		}
	}
	slices.SortFunc(cams, func(a, b Camera) int { return strings.Compare(a.ID, b.ID) })
	return cams, nil
}

type limited struct {
	w io.Writer
	n int
}

func (l *limited) Write(p []byte) (int, error) {
	if len(p) > l.n {
		return 0, errors.New("too much output")
	}
	l.n -= len(p)
	return l.w.Write(p)
}

// Helper is a running helper.
type Helper struct {
	Hello Hello
	cmd   *exec.Cmd
	conn  *net.UnixConn
	done  chan struct{} // closed once the process is gone
	mu    sync.RWMutex  // held for reading while the surface is read
	surf  *media.Surface
	state sync.Mutex
	err   error
	focus int // focus sweeps reported
}

// Start runs the helper on camera (back, front, external or an id) for
// upright frames of w×h at most fps a second. It returns once the helper
// said hello, or failed to within timeout.
func Start(c Config, camera string, w, h, fps int, timeout time.Duration) (*Helper, error) {
	if w <= 0 || h <= 0 || w*h > 1920*1080 {
		return nil, fmt.Errorf("bad frame size %dx%d", w, h)
	}
	cmd, err := c.command("--camera", camera, "--size", fmt.Sprintf("%dx%d", w, h), "--fps", fmt.Sprint(fps))
	if err != nil {
		return nil, err
	}
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	mine, theirs := os.NewFile(uintptr(fds[0]), "camerad"), os.NewFile(uintptr(fds[1]), "camerad-child")
	nc, err := net.FileConn(mine)
	mine.Close()
	if err != nil {
		theirs.Close()
		return nil, err
	}
	cmd.ExtraFiles = []*os.File{theirs}
	err = cmd.Start()
	theirs.Close()
	if err != nil {
		nc.Close()
		return nil, err
	}
	hp := &Helper{cmd: cmd, conn: nc.(*net.UnixConn), done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(hp.done)
	}()
	_ = hp.conn.SetReadDeadline(time.Now().Add(timeout))
	hello, rest, f, err := readHello(hp.conn)
	if err == nil {
		hp.surf, err = openSurface(f, hello.W, hello.H)
	} else if f != nil {
		f.Close()
	}
	if err != nil {
		hp.stop()
		return nil, err
	}
	_ = hp.conn.SetReadDeadline(time.Time{})
	hp.Hello = hello
	go hp.read(rest)
	return hp, nil
}

// readHello reads the first line and the descriptor sent with it; rest is
// what came after the line.
func readHello(c *net.UnixConn) (Hello, []byte, *os.File, error) {
	var line []byte
	var file *os.File
	buf, oob := make([]byte, 4096), make([]byte, unix.CmsgSpace(4*4))
	for !bytes.Contains(line, []byte("\n")) {
		if len(line) > 64<<10 {
			return Hello{}, nil, file, errors.New("the helper's hello is too long")
		}
		n, oobn, _, _, err := c.ReadMsgUnix(buf, oob)
		if oobn > 0 {
			msgs, _ := unix.ParseSocketControlMessage(oob[:oobn])
			for _, m := range msgs {
				fds, _ := unix.ParseUnixRights(&m)
				for _, fd := range fds {
					if file == nil {
						file = os.NewFile(uintptr(fd), "camera-surface")
					} else {
						unix.Close(fd)
					}
				}
			}
		}
		line = append(line, buf[:n]...)
		if err != nil {
			return Hello{}, nil, file, fmt.Errorf("the helper said no hello: %w", err)
		}
		if n == 0 {
			return Hello{}, nil, file, errors.New("the helper ended without a hello")
		}
	}
	first, rest, _ := bytes.Cut(line, []byte("\n"))
	var msg struct {
		Hello *Hello `json:"hello"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(first, &msg); err != nil {
		return Hello{}, nil, file, fmt.Errorf("the helper's hello: %w", err)
	}
	if msg.Hello == nil {
		if msg.Error == "" {
			msg.Error = "no hello"
		}
		return Hello{}, nil, file, fmt.Errorf("the camera: %s", msg.Error)
	}
	if file == nil {
		return Hello{}, nil, nil, errors.New("the helper sent no surface")
	}
	return *msg.Hello, rest, file, nil
}

// openSurface maps the helper's surface once its size is sealed: a helper
// that could shrink the memfd under mediad's mapping would crash mediad.
func openSurface(f *os.File, w, h int) (*media.Surface, error) {
	seals, err := unix.FcntlInt(f.Fd(), unix.F_GET_SEALS, 0)
	if err != nil || seals&unix.F_SEAL_SHRINK == 0 {
		f.Close()
		return nil, errors.New("the helper's surface can shrink")
	}
	s, err := media.OpenSurface(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	if s.W != w || s.H != h || w*h > 1920*1080 {
		s.Close()
		return nil, fmt.Errorf("the helper's surface is %dx%d, its hello says %dx%d", s.W, s.H, w, h)
	}
	return s, nil
}

func (hp *Helper) read(rest []byte) {
	r := bufio.NewReader(io.MultiReader(bytes.NewReader(rest), hp.conn))
	for {
		line, err := r.ReadSlice('\n')
		for err == bufio.ErrBufferFull {
			line, err = r.ReadSlice('\n')
			line = nil
		}
		if err != nil {
			return
		}
		var msg struct {
			Focus *struct {
				Position int `json:"position"`
			} `json:"focus"`
			Error string `json:"error"`
		}
		if json.Unmarshal(line, &msg) != nil {
			continue
		}
		hp.state.Lock()
		if msg.Focus != nil {
			hp.focus++
		}
		if msg.Error != "" {
			hp.err = errors.New(msg.Error)
		}
		hp.state.Unlock()
	}
}

// Seq is the newest frame's number, 0 before the first.
func (hp *Helper) Seq() uint32 {
	hp.mu.RLock()
	defer hp.mu.RUnlock()
	if hp.surf == nil {
		return 0
	}
	return hp.surf.Seq()
}

// View calls fn with the newest frame in place (media.Surface.View); false
// once the helper is closed or when the frame was torn.
func (hp *Helper) View(fn func(f *media.Frame)) bool {
	hp.mu.RLock()
	defer hp.mu.RUnlock()
	if hp.surf == nil || hp.surf.Seq() == 0 {
		return false
	}
	return hp.surf.View(fn)
}

// Latest copies the newest frame out; nil before the first.
func (hp *Helper) Latest() *media.Frame {
	hp.mu.RLock()
	defer hp.mu.RUnlock()
	if hp.surf == nil || hp.surf.Seq() == 0 {
		return nil
	}
	return hp.surf.Latest()
}

// Focus asks for a focus sweep.
func (hp *Helper) Focus() error {
	_, err := hp.conn.Write([]byte("focus\n"))
	return err
}

// Focused counts the focus sweeps the helper finished.
func (hp *Helper) Focused() int {
	hp.state.Lock()
	defer hp.state.Unlock()
	return hp.focus
}

// Done is closed once the helper's process is gone.
func (hp *Helper) Done() <-chan struct{} { return hp.done }

// Err is what the helper said went wrong, if anything.
func (hp *Helper) Err() error {
	hp.state.Lock()
	defer hp.state.Unlock()
	return hp.err
}

// Close ends the helper: its socket closes, so it stops the camera and
// ends; one still there after stopWait is killed. The surface is unmapped
// once no reader holds it.
func (hp *Helper) Close() {
	hp.stop()
	hp.mu.Lock()
	if hp.surf != nil {
		hp.surf.Close()
		hp.surf = nil
	}
	hp.mu.Unlock()
}

// stopWait is how long the helper has to stop the camera.
const stopWait = 3 * time.Second

func (hp *Helper) stop() {
	_ = hp.conn.Close()
	select {
	case <-hp.done:
	case <-time.After(stopWait):
		_ = hp.cmd.Process.Kill()
		<-hp.done
	}
}
