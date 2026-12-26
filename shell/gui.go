package shell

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
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/cts"
	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/ui"
)

// GUIStderr, when set, also receives the renderer's error output (device
// mode, where the console is the only log anyone sees), in whole lines.
var GUIStderr io.Writer

// wholeLines hands w what is written to it up to its last newline: a
// renderer may write a line in pieces (Rust's eprintln! does, one per part
// of its format), and the shell's own lines on the same stderr would land
// between them. A piece without a newline is held up to 64 KiB.
type wholeLines struct {
	w    io.Writer
	part []byte
}

func (l *wholeLines) Write(p []byte) (int, error) {
	l.part = append(l.part, p...)
	n := bytes.LastIndexByte(l.part, '\n') + 1
	if n == 0 && len(l.part) < 64<<10 {
		return len(p), nil
	}
	if n == 0 {
		n = len(l.part)
	}
	_, err := l.w.Write(l.part[:n])
	l.part = append(l.part[:0], l.part[n:]...)
	return len(p), err
}

// GUI drives a pixel renderer: any program that speaks the renderer protocol
// (RendererProto, specified in 23-renderer-protocol.md). Images carry
// phone-paint or phone-gui in the renderer slot, so nothing here may depend
// on how a renderer is built.
// Shell → renderer on its stdin: "hello", "frame" (frame.go), "keys"
// (a11y.go), "snap", "quit", "power", "rate", "fps" (thermal.go), "touch"
// (a headless one's, the selftest's), "alive" (paintwatch.go), "stats",
// "outer" (outer.go).
// Renderer → shell on its stdout: "ready", "display", "key", "snapped",
// "layout", "tap", "power", "input", "rate", "motion", "touch",
// "sound_switch", "lid", "shown", "presented", "alive", "stats", "outer".
type GUI struct {
	c   *Core
	dev Device
	cmd *exec.Cmd
	in  io.WriteCloser
	enc *json.Encoder
	// last: the last frame sent, as the renderer holds it (patches);
	// frames are made with their nodes in body, encoded in bufs, patches
	// made by patcher in patch.
	last    []byte
	body    []FrameNode
	bufs    frameBufs
	patcher framePatcher
	patch   []byte
	// place: where the last frame was; tn numbers transitions (motion.go).
	place place
	tn    uint64
	stats GUIStats
	// frames: the frames and patches this process was sent; it counts them
	// alike, and its layouts name a frame by that count (stats go on
	// across a restart, RendererWatch).
	frames int
	info   RendererInfo
	ready  chan guiMsg
	acks   chan guiMsg
	done   chan struct{}
	// played: the touches given to it (PlayTouch); touched: the touches
	// it said that the loop has taken (headless, an answer to each played,
	// in order). A finger it drags itself gets no answer per report, only
	// one drag commit/cancel/end at its last, which takes all played then.
	played, touched int
	// side is a socket pair's end the renderer holds as fd 3: shared
	// memory surfaces (media frames) are handed over on it, once each.
	side *net.UnixConn
	// sent: the shared memory each surface name was handed over as (its
	// inode); a name whose memory changed (a new page in the same node) is
	// sent again, and the renderer replaces its mapping.
	sent map[string]string
	// sentBufs: the same of the buffers web pages' frames are handed over
	// in (a renderer with "handover"), by surface name and number.
	sentBufs map[bufSent]string
	// recycled: asked to quit so that it starts again (a language change),
	// not a crash.
	recycled bool
	// snapOnly: a renderer of its own for one screenshot (devshot.go); what
	// it says besides ready and snapped is not about the screen.
	snapOnly bool
	// memLevel: the memory level last told (Memory); none yet is fine.
	memLevel string
	// okLong: a long OK on the focus runs an action, as last told (the
	// keys message's ok_long, longok.go); false until told.
	okLong bool
	// timing: it says what each frame took ("drawn"), for the timeline
	// (trace.go); timed are the frames sent that it has not reported yet.
	timing bool
	timed  []sentFrame
	// latency: it times inputs to the panel (feature "latency"): its keys
	// and touches carry ids, and the frame that shows what they did names
	// them (awaiting: those taken since the last frame sent); marked: the
	// start of each app whose first page a frame named.
	latency  bool
	awaiting []awaited
	marked   map[string]time.Time
	// answered: when a message of the foreground app was last handled
	// while inputs waited for a frame (the app's part of their time).
	answered time.Time
	// answering: inputs typed into a live field of the foreground app
	// (search as you type) whose echo a frame named, waiting for the
	// frame of the page the app answers with to name them again (feature
	// "answer").
	answering []awaited
	// presenting: by surface, the web page whose frame the frames sent
	// last named for it to say when it reached the panel (feature
	// "presented"); its reader passes that on to the page's phone-webview
	// itself, the loop not in the way.
	presentMu  sync.Mutex
	presenting map[string]presentTo
	// fw is in; alive: its watchdog's state (paintwatch.go).
	fw    *frameWriter
	alive aliveWatch
	// fdinfo: its open files as the kernel describes them
	// (/proc/<pid>/fdinfo), where its GPU's time is read (gputime.go).
	fdinfo string
	// held: the reader waits after the first ready until the Shell has
	// taken the renderer (adoptGUI) or closed it (let): what it says next
	// is for the Shell's renderer, which one started off the loop is not
	// yet.
	held    chan struct{}
	letOnce sync.Once
	// waited closes once the process has been waited for (exited), how it
	// ended in waitErr; logf: gui.log while exec copies into it through
	// GUIStderr, closed then.
	waitOnce sync.Once
	waited   chan struct{}
	waitErr  error
	logf     *os.File
}

// presentTo is the page a surface's frames are of: its web view (the
// loop's), its process and number there (the reader's), the frame named.
type presentTo struct {
	wv   *webView
	proc *webProc
	id   int
	seq  uint32
}

// awaited is an input of the renderer's taken by the Shell: when it was
// read from the renderer (in) and when the loop had handled it (at). One
// typed into a live field of app's top page also awaits the page app
// answers with: paged is when that came (zero: not yet).
type awaited struct {
	id     uint64
	in, at time.Time
	app    *App
	paged  time.Time
}

const (
	// maxAwaiting bounds the inputs waiting for a frame to name them.
	maxAwaiting = 256
	// answerWindow: an input whose frame takes longer than this is named
	// by none (whatever frame comes then is not its answer).
	answerWindow = 2 * time.Second
	// startWindow: an app whose first page comes later than this after
	// its start was started in the background, not waited for.
	startWindow = 30 * time.Second
)

// sentFrame is a frame sent to a renderer that reports each: its number
// (frames and patches counted alike), when, how large, as a patch or not,
// and the screen on top.
type sentFrame struct {
	n      int
	at     time.Time
	bytes  int
	patch  bool
	screen string
}

// maxTimed bounds the frames kept waiting for the renderer's report.
const maxTimed = 64

// RendererProto is the renderer protocol: the major number changes only
// with incompatible changes; renderers of the same major interoperate (new
// fields are optional and unknown ones are ignored on both sides).
const RendererProto = "phone.frame/1"

// frameVersion is a major of the renderer protocol the Shell speaks
// (23-renderer-protocol.md §2): its own, RendererProto's, as is; during a
// transition the one before it as well, for at least one release, its
// lines turned each way (in from the renderer, out to it; ui.ProtoForm's
// FromMajor and ToMajor can be them). A renderer's ready names the major
// it chose of those hello offered.
type frameVersion struct {
	major int
	in    func(map[string]json.RawMessage) error
	out   func(map[string]json.RawMessage)
}

var frameVersions = []frameVersion{{major: ownFrameMajor()}}

func ownFrameMajor() int {
	n, _ := protoMajor(RendererProto)
	return n
}

func (c *Core) frameVersions() []frameVersion {
	if c.frames != nil {
		return c.frames
	}
	return frameVersions
}

func frameName(major int) string { return "phone.frame/" + strconv.Itoa(major) }

// frameHello is what hello says of the versions: proto the oldest spoken
// (a renderer that does not negotiate reads only it) and, when there are
// several, protos with all of them, newest first.
func frameHello(vers []frameVersion, hello map[string]any) {
	majors := make([]int, len(vers))
	for i, v := range vers {
		majors[i] = v.major
	}
	slices.Sort(majors)
	hello["proto"] = frameName(majors[0])
	if len(majors) > 1 {
		var names []string
		for _, m := range slices.Backward(majors) {
			names = append(names, frameName(m))
		}
		hello["protos"] = names
	}
}

func frameNames(vers []frameVersion) string {
	var names []string
	for _, v := range vers {
		names = append(names, frameName(v.major))
	}
	return strings.Join(names, " and ")
}

// frameWriter turns what goes to the renderer into the form of the major
// it speaks, line by line, once the handshake chose one that needs it;
// since is when the write under way began (since loopEpoch; 0: none).
type frameWriter struct {
	io.WriteCloser
	out   func(map[string]json.RawMessage)
	since atomic.Int64
}

func (w *frameWriter) Write(p []byte) (int, error) {
	w.since.Store(max(1, int64(sinceLoopEpoch())))
	defer w.since.Store(0)
	if w.out == nil {
		return w.WriteCloser.Write(p)
	}
	var turned []byte
	for _, line := range bytes.SplitAfter(p, []byte("\n")) {
		body, nl := bytes.CutSuffix(line, []byte("\n"))
		if len(body) > 0 {
			t, err := turnLine(body, func(m map[string]json.RawMessage) error { w.out(m); return nil })
			if err != nil {
				return 0, err
			}
			turned = append(turned, t...)
		}
		if nl {
			turned = append(turned, '\n')
		}
	}
	if _, err := w.WriteCloser.Write(turned); err != nil {
		return 0, err
	}
	return len(p), nil
}

// turnLine applies f to a JSON line's fields.
func turnLine(line []byte, f func(map[string]json.RawMessage) error) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(line, &fields); err != nil {
		return nil, err
	}
	if err := f(fields); err != nil {
		return nil, err
	}
	return json.Marshal(fields)
}

// DefaultRenderer is the renderer slot under the install prefix: a link to
// whichever renderer the image carries.
const DefaultRenderer = "lib/phone/renderer"

// nobodyID is the nobody user and group.
const nobodyID = 65534

// RendererInfo is what a renderer says about itself in "ready".
type RendererInfo = cts.RendererInfo

type guiMsg struct {
	T        string        `json:"t"`
	Name     string        `json:"name,omitempty"`
	Key      string        `json:"key,omitempty"`
	Text     string        `json:"text,omitempty"`
	Long     bool          `json:"long,omitempty"`
	Retype   bool          `json:"retype,omitempty"`
	Shift    bool          `json:"shift,omitempty"`
	Ctrl     bool          `json:"ctrl,omitempty"`
	Chr      int           `json:"chr,omitempty"`
	Err      string        `json:"err,omitempty"`
	Proto    string        `json:"proto,omitempty"`
	Renderer *RendererInfo `json:"renderer,omitempty"`
	Features []string      `json:"features,omitempty"`
	Display  *Display      `json:"display,omitempty"`
	// Frame: the frame the renderer holds, in "snapped" when asked to echo.
	Frame map[string]any `json:"frame,omitempty"`
	// Layout: the geometry of the frame laid out ("layout").
	Layout *Layout `json:"layout,omitempty"`
	// Dialog: the body of the dialog the frame shows, where the Shell
	// scrolls it ("layout", from a renderer with "scrolled").
	Dialog *LayoutDialog `json:"dialog,omitempty"`
	// On: the panel's power, confirmed ("power"); an animation began or
	// ended ("motion").
	On *bool `json:"on,omitempty"`
	// MS: how long turning the panel took ("power"), how long the power
	// key was down ("key"), the report's time after the finger's down by
	// the touchscreen's clock ("touch"; nil: none). Age: how long before
	// the renderer sent a finger's down its touchscreen reported it, in
	// milliseconds by that clock ("touch" down; nil: none). Warn: what the
	// renderer noticed about a panel it did turn ("power").
	MS   *float64 `json:"ms,omitempty"`
	Age  *float64 `json:"age,omitempty"`
	Warn string   `json:"warn,omitempty"`
	// At: when the event a key goes on was, on CLOCK_MONOTONIC in
	// microseconds ("key"; nil: not said): the kernel's stamp of the
	// key's event (the power key's short press: its release), or the
	// moment the renderer's own timer made the press. The Shell times the
	// key by it (Key.At): the power key's bursts, the end key's double
	// press.
	At *float64 `json:"at,omitempty"`
	// Hz: the rate of the mode the renderer switched the panel to ("rate").
	Hz int `json:"hz,omitempty"`
	// Kind and Added: a keyboard or mouse plugged in or out ("input"); OK:
	// it can press OK (missing: taken as yes, so that a renderer that does
	// not say never makes the phone one of buttons only).
	Kind  string `json:"kind,omitempty"`
	Added bool   `json:"added,omitempty"`
	OK    *bool  `json:"ok,omitempty"`
	// ID and Bus: the renderer's number for that device and its bus
	// ("usb", "bluetooth"; empty for the phone's own) ("input"); Dev: the
	// number of the device a key or a touch came from ("key", "touch").
	ID  int    `json:"id,omitempty"`
	Bus string `json:"bus,omitempty"`
	Dev int    `json:"dev,omitempty"`
	// Full: the key came from a full keyboard beside the phone's own
	// 9-key pad ("key"; Key.Full).
	Full bool `json:"full,omitempty"`
	// Screen, Node and Tile: where the pointer clicked ("tap").
	Screen string `json:"screen,omitempty"`
	Node   int    `json:"node,omitempty"`
	Tile   int    `json:"tile,omitempty"`
	// Phase, X, Y and Hit: what the finger a touchscreen follows did,
	// where on the frame (logical pixels), and at "down" what it came
	// down on ("touch", touch.go).
	Phase string    `json:"phase,omitempty"`
	X     float64   `json:"x,omitempty"`
	Y     float64   `json:"y,omitempty"`
	Hit   *TouchHit `json:"hit,omitempty"`
	// Caught: the finger came down on the body the renderer was flinging
	// and stopped it ("touch" down; no tap). Dir: which way a picture
	// dragged beside went through (1 →, -1 ←), Offset: where the body
	// dragged is ("drag", drag.go; its Kind, Phase, N and Screen).
	Caught bool     `json:"caught,omitempty"`
	Dir    int      `json:"dir,omitempty"`
	Offset *float64 `json:"offset,omitempty"`
	// Position: where the phone's sound switch is ("sound_switch": ring,
	// vibrate or silent), when the renderer opened it and at each move.
	Position string `json:"position,omitempty"`
	// Shut: whether a flip's lid is shut ("lid"), when the renderer opened
	// its switch and at each move.
	Shut *bool `json:"shut,omitempty"`
	// What frame N took the renderer ("drawn"), in milliseconds: reading
	// it, laying it out, each step of drawing it as the panel would and of
	// the transition it starts. "outer": the outer display holds its frame
	// N, or Err says why the renderer could not draw it.
	N            int       `json:"n,omitempty"`
	ParseMS      float64   `json:"parse_ms,omitempty"`
	LayoutMS     float64   `json:"layout_ms,omitempty"`
	DrawMS       []float64 `json:"draw_ms,omitempty"`
	TransitionMS []float64 `json:"transition_ms,omitempty"`
	// In: a key's or a touch's id (feature "latency"), which the frame
	// showing what it did names back. App: whose first page reached the
	// panel MS after its start ("shown").
	In  uint64 `json:"in,omitempty"`
	App string `json:"app,omitempty"`
	// Surface and Seq: the frame of a surface a frame named (its
	// `present`) is on the panel ("presented").
	Surface string `json:"surface,omitempty"`
	Seq     uint32 `json:"seq,omitempty"`
}

// Display is the panel a renderer actually drives (on a device the display
// mode decides, not the device profile).
type Display struct {
	Width  int     `json:"width"`
	Height int     `json:"height"`
	Scale  float64 `json:"scale,omitempty"`
}

// millis is MS, in whole milliseconds (0: none).
func (m *guiMsg) millis() int {
	if m.MS == nil {
		return 0
	}
	return int(*m.MS)
}

// since is a touch's MS, its report's time after the finger's down
// (negative: none, or none a Duration holds).
func (m *guiMsg) since() time.Duration {
	return touchMillis(m.MS)
}

// age is a touch's Age, how long before the renderer sent the down the
// finger came down (negative: none, or none a Duration holds).
func (m *guiMsg) age() time.Duration {
	return touchMillis(m.Age)
}

func touchMillis(ms *float64) time.Duration {
	if ms == nil || *ms < 0 || *ms >= 1e9 {
		return -1
	}
	return time.Duration(*ms * float64(time.Millisecond))
}

// pressed is when the key the Shell read at read was pressed: by the
// renderer's At where it says one (inputTime), else read.
func (m *guiMsg) pressed(read time.Time) time.Time {
	if m.At == nil || !(*m.At > 0 && *m.At < 1<<53) {
		return read
	}
	return inputTime(time.Duration(*m.At*float64(time.Microsecond)), read)
}

// protoMajor returns the major number of "phone.frame/<major>[.<minor>]".
func protoMajor(p string) (int, bool) {
	v, ok := strings.CutPrefix(p, "phone.frame/")
	if !ok {
		return 0, false
	}
	v, _, _ = strings.Cut(v, ".")
	n, err := strconv.Atoi(v)
	return n, err == nil
}

// checkRenderer accepts a renderer of a major the shell speaks (vers).
func checkRenderer(m guiMsg, vers []frameVersion) (RendererInfo, *frameVersion, error) {
	var info RendererInfo
	if m.Renderer != nil {
		info = *m.Renderer
	}
	info.Proto, info.Features = m.Proto, m.Features
	v, err := pickFrame(vers, m.Proto)
	return info, v, err
}

// pickFrame is the major a renderer's ready names, of those spoken.
func pickFrame(vers []frameVersion, proto string) (*frameVersion, error) {
	got, ok := protoMajor(proto)
	if !ok {
		return nil, fmt.Errorf("renderer did not say which protocol it speaks (want %s)", frameNames(vers))
	}
	for i := range vers {
		if vers[i].major == got {
			return &vers[i], nil
		}
	}
	return nil, fmt.Errorf("renderer speaks %s, this shell speaks %s", proto, frameNames(vers))
}

func StartGUI(c *Core, path string, dev Device, args ...string) (*GUI, error) {
	g, m, err := launchRenderer(c, path, dev, c.rendererEnv(), false, args...)
	if err != nil {
		return nil, err
	}
	c.adoptGUI(g, m, dev)
	return g, nil
}

// adoptGUI makes g, launched for dev and ready with m, the Shell's
// renderer; on the loop.
func (c *Core) adoptGUI(g *GUI, m guiMsg, dev Device) {
	c.screenDev = dev
	c.renderer = &g.info
	if m.Display != nil {
		applyDisplay(&c.screenDev, *m.Display)
	}
	c.log.Printf("renderer: %s (%s, features %s)", g.info, g.info.Proto, strings.Join(g.info.Features, " "))
	c.gui = g
	// The layout of the one before numbers frames of its own count.
	c.layout = nil
	c.dialogScroll = dialogScroll{}
	// A renderer that ended reported no device going; this one reports
	// each again.
	c.inputs.n, c.inputs.ok, c.inputs.kbd, c.inputs.touch, c.inputs.byID = 0, 0, 0, 0, nil
	c.lidReader(g.info.Has("lid"))
	c.outerRenderer()
	c.panelReset()
	c.displayRenderer()
	g.Keys(c.keySettings())
	if g.info.Has("alive") {
		go g.watchAlive(paintBeat, paintBeatOff, paintStuck)
	}
	g.let()
}

// let lets the reader go on past ready (held).
func (g *GUI) let() {
	g.letOnce.Do(func() {
		if g.held != nil {
			close(g.held)
		}
	})
}

// Keys tells a renderer that reads the keyboard (feature "keys") how to
// time and combine keys (a11y.go's keySettings).
func (g *GUI) Keys(msg map[string]any) {
	if !g.info.Has("keys") {
		return
	}
	if err := g.enc.Encode(msg); err != nil {
		g.c.log.Printf("renderer: %v", err)
	}
}

// launchRenderer starts a renderer in env and waits until it is ready; it
// changes nothing of the Shell's, so it runs off the loop (a snapshot
// renderer, snapOnly; RunFrames' restarts), and the panel's renderer says
// nothing past its ready until the Shell takes it (adoptGUI) or closes it.
func launchRenderer(c *Core, path string, dev Device, env []string, snapOnly bool, args ...string) (*GUI, guiMsg, error) {
	cmd := exec.Command(path, args...)
	cmd.Env = env
	// A child of the renderer that keeps GUIStderr's pipe open would hold
	// Wait, and with it the next start (reap), for as long as it lived.
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if snapOnly && os.Geteuid() == 0 {
		// Headless, it drops nothing itself: it starts as what the panel's
		// renderer drops to (23-renderer-protocol.md §5).
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: nobodyID, Gid: nobodyID}
		cmd.SysProcAttr.Cloneflags = syscall.CLONE_NEWNET
	}
	side, child, err := sidePair()
	if err != nil {
		return nil, guiMsg{}, err
	}
	cmd.ExtraFiles = []*os.File{child}
	in, err := cmd.StdinPipe()
	if err != nil {
		closeAll(side, child)
		return nil, guiMsg{}, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		// The stdin pipe's other end is the child's, which only Start or
		// Wait would close.
		closeAll(side, child, in, cmd.Stdin.(io.Closer))
		return nil, guiMsg{}, err
	}
	var logf *os.File
	if f, err := os.OpenFile(filepath.Join(c.cfg.RunDir, "gui.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		logf, cmd.Stderr = f, f
		if GUIStderr != nil {
			cmd.Stderr = io.MultiWriter(f, &wholeLines{w: GUIStderr})
		}
	}
	err = StartProcess(cmd)
	child.Close()
	if logf != nil && (err != nil || cmd.Stderr == io.Writer(logf)) {
		// The renderer has its own; through GUIStderr exec copies into
		// it until Wait (exited closes it then).
		logf.Close()
		logf = nil
	}
	if err != nil {
		side.Close()
		return nil, guiMsg{}, err
	}
	vers := c.frameVersions()
	fw := &frameWriter{WriteCloser: in}
	g := &GUI{c: c, dev: dev, cmd: cmd, in: fw, fw: fw, enc: json.NewEncoder(fw), side: side, sent: map[string]string{},
		ready: make(chan guiMsg, 1), acks: make(chan guiMsg, 4), done: make(chan struct{}), snapOnly: snapOnly,
		fdinfo: filepath.Join(procRoot, strconv.Itoa(cmd.Process.Pid), "fdinfo"), logf: logf}
	if !snapOnly {
		g.held = make(chan struct{})
	}
	go g.read(out, vers)
	hello := map[string]any{"t": "hello", "device": dev, "side_fd": 3}
	frameHello(vers, hello)
	timing := !snapOnly && active.Load() != nil
	if timing {
		hello["timing"] = true
	}
	if !snapOnly && c.cfg.RunDir != "" {
		hello["stats"] = filepath.Join(c.cfg.RunDir, PaintStatsFile)
		hello["gpu_time"] = true
	}
	if err := g.enc.Encode(hello); err != nil {
		g.Close()
		return nil, guiMsg{}, err
	}
	var m guiMsg
	select {
	case m = <-g.ready:
	case <-g.done:
		// read queues the ready before it closes done: a renderer that
		// was ready and exited at once started (and then crashed).
		select {
		case m = <-g.ready:
		default:
			g.Close()
			return nil, guiMsg{}, errors.New("renderer exited during start (see gui.log)")
		}
	case <-time.After(10 * time.Second):
		g.Close()
		return nil, guiMsg{}, errors.New("renderer did not become ready")
	}
	info, v, err := checkRenderer(m, vers)
	if err != nil {
		g.Close()
		return nil, m, err
	}
	if v.major != ownFrameMajor() {
		c.log.Printf("renderer: speaks the older %s", frameName(v.major))
	}
	fw.out = v.out
	g.info = info
	g.timing = timing && info.Has("timing")
	g.latency = info.Has("latency")
	return g, m, nil
}

// Power turns the panel off or on (screen.go), where the renderer can.
func (g *GUI) Power(on bool) {
	if !g.info.Has("power") {
		return
	}
	raw, _ := json.Marshal(map[string]any{"t": "power", "on": on})
	if _, err := g.in.Write(append(raw, '\n')); err != nil {
		g.c.log.Printf("renderer: %v", err)
	}
}

// outerMsg is the "outer" message: what a flip's outer display shows.
type outerMsg struct {
	T string `json:"t"`
	OuterFrame
}

// Outer gives a renderer that draws the outer display (feature "outer")
// what it is to show (outer.go); it answers once the panel holds it.
func (g *GUI) Outer(f OuterFrame) {
	if !g.info.Has("outer") {
		return
	}
	if err := g.enc.Encode(outerMsg{T: "outer", OuterFrame: f}); err != nil {
		g.c.log.Printf("renderer: %v", err)
	}
}

// PlayTouch gives a headless renderer that takes touches (feature "touch")
// a finger's phase at (x, y), logical pixels of the frame: it answers as
// it would for its own touchscreen (the selftest's touch steps). at is the
// phase's time in the gesture, from its down (a touchscreen report's
// time), which it tracks the finger by and answers with; negative: when
// it takes it.
func (g *GUI) PlayTouch(phase string, x, y float64, at time.Duration) error {
	if !g.info.Has("touch") {
		return fmt.Errorf("the renderer (%s) takes no touch", g.info)
	}
	m := map[string]any{"t": "touch", "phase": phase, "x": x, "y": y}
	if at >= 0 {
		m["ms"] = float64(at) / float64(time.Millisecond)
	}
	if err := g.enc.Encode(m); err != nil {
		return err
	}
	g.played++
	return nil
}

// Memory tells the renderer the memory level (lowmem.go: fine, tight,
// low) when it changes, where it takes it (feature "memory"): short of
// memory it lets go of its glyph warm-up and of what its caches redraw
// cheaply (docs/37-motion.md §2.14). It starts out fine.
func (g *GUI) Memory(level string) {
	if !g.info.Has("memory") || level == g.memLevel || (g.memLevel == "" && level == memFine.String()) {
		return
	}
	g.memLevel = level
	raw, _ := json.Marshal(map[string]any{"t": "memory", "level": level})
	if _, err := g.in.Write(append(raw, '\n')); err != nil {
		g.c.log.Printf("renderer: %v", err)
	}
}

// Rate tells the renderer the refresh rate phone-displayd chose: it
// switches the panel to that mode where it drives one, and paces its
// frames by it.
func (g *GUI) Rate(hz int) {
	raw, _ := json.Marshal(map[string]any{"t": "rate", "hz": hz})
	if _, err := g.in.Write(append(raw, '\n')); err != nil {
		g.c.log.Printf("renderer: %v", err)
	}
}

// FPS caps the frames a second the renderer shows, under the panel's rate
// (0: no cap); only to a renderer with the feature "fps".
func (g *GUI) FPS(max int) {
	raw, _ := json.Marshal(map[string]any{"t": "fps", "max": max})
	if _, err := g.in.Write(append(raw, '\n')); err != nil {
		g.c.log.Printf("renderer: %v", err)
	}
}

// Info is the renderer's identity and features from the handshake.
func (g *GUI) Info() RendererInfo { return g.info }

// adopt takes the size the renderer really drives, reported after start;
// layout decisions (grid columns and the like) follow it.
func (g *GUI) adopt(d Display) { g.post(func() { applyDisplay(&g.c.screenDev, d) }) }

func applyDisplay(dev *Device, d Display) {
	if d.Width <= 0 || d.Height <= 0 {
		return
	}
	dev.Width, dev.Height = d.Width, d.Height
	if d.Scale > 0 {
		dev.Scale = d.Scale
	}
}

// read follows the renderer's output; the lines after its ready are of
// the major ready names (vers'), turned into the Shell's own.
func (g *GUI) read(r io.Reader, vers []frameVersion) {
	defer close(g.done)
	sc := bufio.NewScanner(r)
	// A snapshot's echo carries the whole frame.
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	var ver *frameVersion
	for sc.Scan() {
		line := sc.Bytes()
		if ver != nil && ver.in != nil {
			t, err := turnLine(line, ver.in)
			if err != nil {
				g.c.log.Printf("renderer: %s: %v", frameName(ver.major), err)
				continue
			}
			line = t
		}
		var m guiMsg
		if json.Unmarshal(line, &m) != nil || g.snapOnly && m.T != "ready" && m.T != "snapped" {
			continue
		}
		switch m.T {
		case "ready":
			first := ver == nil
			if first {
				ver, _ = pickFrame(vers, m.Proto)
			}
			select {
			case g.ready <- m:
			default:
			}
			if first && g.held != nil {
				<-g.held
			}
		case "display":
			if m.Display != nil {
				g.adopt(*m.Display)
			}
		case "snapped":
			g.acks <- m
		case "alive":
			g.alive.answered.Store(int64(m.N))
			if w := g.alive.held.Load(); w > 0 && int64(m.N) >= w && g.alive.held.CompareAndSwap(w, 0) {
				g.post(func() {
					if g.c.gui == g {
						g.c.touchAnswered(w)
					}
				})
			}
		case "stats":
			// Its sequence played out: its numbers wait for the GPU's time.
			g.post(g.AskStats)
		case "drawn":
			arrived := time.Now()
			g.post(func() { g.drawn(m, arrived) })
		case "input":
			kind, name, added, ok, id, bus := m.Kind, m.Name, m.Added, m.OK == nil || *m.OK, m.ID, m.Bus
			// A headset's OK key does nothing (inputlock.go).
			ok = ok && !avrcpRemote(name, bus)
			g.post(func() {
				if g.c.gui == g {
					g.c.inputChanged(kind, name, added, ok)
					g.c.inputAdded(id, kind, name, bus, added, ok)
				}
			})
		case "power":
			if m.On != nil {
				on, err, ms, warn := *m.On, m.Err, m.millis(), m.Warn
				g.post(func() {
					// A renderer that has gone answers no more: the one after
					// it starts afresh (panelReset).
					if g.c.gui == g {
						g.c.panelAnswered(on, err, ms, warn)
					}
				})
			}
		case "sound_switch":
			pos := m.Position
			g.post(func() {
				if g.c.gui == g {
					g.c.soundSwitched(pos)
				}
			})
		case "lid":
			if m.Shut != nil {
				shut := *m.Shut
				g.post(func() {
					if g.c.gui == g && g.info.Has("lid") {
						g.c.lidSwitched(shut)
					}
				})
			}
		case "outer":
			n, err := m.N, m.Err
			g.post(func() {
				if g.c.gui == g && g.info.Has("outer") {
					g.c.outerDrawn(n, err)
				}
			})
		case "rate":
			hz, err := m.Hz, m.Err
			g.post(func() { g.c.displayApplied(hz, err) })
		case "motion":
			on := m.On != nil && *m.On
			g.post(func() { g.c.displayMotion(on) })
		case "layout":
			if m.Layout != nil {
				l := m.Layout
				l.Frame = m.N
				g.post(func() {
					if g.c.gui == g {
						g.c.layout = l
						g.c.dragLaid()
						g.c.keysLaid()
						g.c.caretLaid()
					}
				})
			}
			if d, n := m.Dialog, m.N; d != nil && g.info.Has("scrolled") {
				g.post(func() {
					if g.c.gui == g {
						g.c.dialogLaid(n, *d)
					}
				})
			}
		case "tap":
			screen, node, tile := m.Screen, m.Node, m.Tile
			g.post(func() { g.c.Tap(screen, node, tile) })
		case "touch":
			if !g.info.Has("touch") {
				continue
			}
			phase, x, y, hit, at, in, dev, caught, since, age := m.Phase, m.X, m.Y, m.Hit, time.Now(), m.In, m.Dev, m.Caught, m.since(), m.age()
			g.post(func() {
				g.c.touchFrom(dev, phase, x, y, hit, at, since, age)
				if caught && phase == "down" {
					g.c.touch.caught = true
				}
				g.taken(in, at)
				g.touched = min(g.touched+1, g.played)
			})
		case "drag":
			if !g.info.Has("drag") {
				continue
			}
			kind, phase, n, screen, dir, off := m.Kind, m.Phase, uint64(m.N), m.Screen, m.Dir, m.Offset
			g.post(func() {
				if g.c.gui == g {
					g.c.dragged(kind, phase, n, screen, dir, off)
				}
				if phase == "commit" || phase == "cancel" || phase == "end" {
					g.touched = g.played
				}
			})
		case "shown":
			app, ms := m.App, time.Duration(m.millis())*time.Millisecond
			g.post(func() { g.c.log.Printf("%s first page shown %s after start", app, ms) })
		case "presented":
			g.presented(m.Surface, m.Seq)
		case "key":
			k := Runes(m.Text)
			k.Long, k.Retype, k.Chr = m.Long, m.Retype, m.Chr
			if m.Key != "" {
				name, ok := keyNames[m.Key]
				if !ok {
					continue
				}
				k = Named(name)
				k.Long, k.Shift, k.Ctrl = m.Long, m.Shift, m.Ctrl
				k.Held = time.Duration(m.millis()) * time.Millisecond
			}
			read := time.Now()
			k.At, k.Dev, k.Full = m.pressed(read), m.Dev, m.Full
			// Logged as it comes, before the loop takes it: a loop that no
			// longer turns still shows that the presses reached the Shell.
			power := k.Name == KeyPower
			if power {
				what := "short press"
				if k.Long {
					what = "long press"
				}
				if k.Held > 0 {
					what += fmt.Sprintf(" (held %d ms)", k.Held.Milliseconds())
				}
				g.c.screenLog("power key: from the renderer: %s", what)
			}
			g.c.loop.keyIn(power)
			in := m.In
			g.post(func() {
				g.c.loop.keyTaken()
				g.c.Press(k)
				g.taken(in, read)
			})
		}
	}
	if err := sc.Err(); err != nil {
		// Its output can no longer be followed: end it, as a crash would.
		g.c.log.Printf("renderer: %v; stopping it", err)
		_ = g.cmd.Process.Kill()
	}
}

// GUIStats counts what went to the renderer: frames, how many as patches,
// and the bytes sent against the bytes whole frames would have taken; and
// what making them allocated (the device mode's).
type GUIStats struct {
	Frames, Patches   int
	Bytes, WholeBytes int
	Cost              FrameCost
}

func (s GUIStats) String() string {
	return fmt.Sprintf("%d frames (%d as patches), %d KB sent, %d KB as whole frames",
		s.Frames, s.Patches, s.Bytes>>10, s.WholeBytes>>10)
}

// Stats is what this renderer process was sent.
func (g *GUI) Stats() GUIStats { return g.stats }

// Push sends the current frame if it changed: as a JSON merge patch
// (RFC 7386) against the previous one when the renderer takes patches and
// the patch is smaller, else whole. It must run on the core loop, after
// Render.
func (g *GUI) Push() error {
	if ok := g.c.longOK(); ok != g.okLong && !g.snapOnly {
		g.okLong = ok
		g.Keys(map[string]any{"t": "keys", "ok_long": ok})
	}
	// Dark, the panel shows nothing: no frames (screen.go).
	if g.c.screen.dark() {
		g.c.takeBump()
		g.awaiting, g.answering = g.awaiting[:0], g.answering[:0]
		return nil
	}
	f := g.c.frame(g.dev, g.body)
	defer func() {
		clear(f.Body)
		g.body = f.Body[:0]
	}()
	here := g.c.placeOf(f)
	if t := transitionFor(g.place, here); t != "" {
		g.tn++
		f.Transition = &FrameTransition{Kind: t, N: g.tn, Origin: g.c.transitionOrigin(t, g.place, here), Home: homeTransition(g.place, here)}
	}
	if !g.snapOnly {
		f.Bump = g.c.takeBump()
	}
	g.place = here
	raw, err := g.bufs.encode(f)
	if v := g.c.snapping; v != nil && err == nil {
		raw, err = v.frame(raw)
	}
	if err != nil || bytes.Equal(raw, g.last) {
		if err == nil {
			g.noFrame()
		}
		return err
	}
	for id := range g.c.frameSurfs {
		if f, _, _ := g.surface(id); f != nil && g.sent[id] != fileID(f) {
			ino, err := g.sendSurface(id)
			if err != nil {
				g.c.log.Printf("renderer: surface %s: %v", id, err)
			}
			g.sent[id] = ino
		}
	}
	if g.info.Has("handover") {
		g.sendBuffers()
	}
	prev := g.last
	g.last = raw
	g.bufs.sent()
	msg := raw
	if g.info.Has("patch") && prev != nil {
		p, ok := g.patcher.message(g.patch[:0], prev, raw)
		g.patch = p
		if ok && len(p) < len(raw) {
			msg = p
			g.stats.Patches++
		}
	}
	g.stats.Frames++
	g.frames++
	g.stats.Bytes += len(msg) + 1
	g.stats.WholeBytes += len(raw) + 1
	if g.timing {
		if len(g.timed) == maxTimed {
			g.timed = g.timed[1:]
		}
		g.timed = append(g.timed, sentFrame{n: g.stats.Frames, at: time.Now(), bytes: len(msg) + 1, patch: len(msg) < len(raw), screen: f.Screen})
	}
	if g.latency || g.info.Has("presented") {
		msg = g.marks(msg, f)
	}
	if _, err = g.in.Write(append(msg, '\n')); err != nil {
		return err
	}
	// After the frame that stopped naming them: the renderer unmaps them.
	for id := range g.sent {
		if !g.c.frameSurfs[id] {
			drop, _ := json.Marshal(map[string]any{"t": "drop", "id": id})
			_, _, _ = g.side.WriteMsgUnix(drop, nil, nil)
			delete(g.sent, id)
		}
	}
	g.dropBuffers()
	return nil
}

// bufSent names a web page's buffer by its surface and number.
type bufSent struct {
	id  string
	buf int
}

// sendBuffers hands the renderer the buffers of the web pages the frame
// names that it has not got, each in a message of its own before the
// frame (23-renderer-protocol.md §4.4).
func (g *GUI) sendBuffers() {
	if g.sentBufs == nil {
		g.sentBufs = map[bufSent]string{}
	}
	for id := range g.c.frameSurfs {
		_, w, h := g.surface(id)
		for n, b := range g.c.webBufs(id) {
			k := bufSent{id, n}
			if ino := fileID(b.file); g.sentBufs[k] != ino {
				if _, _, err := g.side.WriteMsgUnix(bufferHello(id, n, w, h, b), syscall.UnixRights(int(b.file.Fd())), nil); err != nil {
					g.c.log.Printf("renderer: surface %s: buffer %d: %v", id, n, err)
				}
				g.sentBufs[k] = ino
			}
		}
	}
}

// dropBuffers has the renderer let go of the buffers the web process let
// go of, after the frame that names them no more; those of a surface the
// frame names no more went with its drop.
func (g *GUI) dropBuffers() {
	for k := range g.sentBufs {
		if !g.c.frameSurfs[k.id] {
			delete(g.sentBufs, k)
		} else if g.c.webBufs(k.id)[k.buf] == nil {
			drop, _ := json.Marshal(map[string]any{"t": "drop", "id": k.id, "buf": k.buf})
			_, _, _ = g.side.WriteMsgUnix(drop, nil, nil)
			delete(g.sentBufs, k)
		}
	}
}

// bufferHello is the side channel's message handing a web page's buffer
// over, its DMA-BUF the message's one descriptor.
func bufferHello(id string, n, w, h int, b *webBuf) []byte {
	msg, _ := json.Marshal(map[string]any{"t": "buffer", "id": id, "buf": n, "w": w, "h": h, "format": media.BufferFormat,
		"modifier": b.modifier, "stride": b.stride, "offset": b.offset, "size": b.size})
	return msg
}

// PaintStatsFile, in the run directory, is where a renderer that measures
// (feature "latency") writes its numbers (hello's stats; 39-oneplus-6t.md
// §8.1).
const PaintStatsFile = "paint-stats.json"

// taken: the renderer's input id, read from it then, was handled; the next
// frame sent names it.
func (g *GUI) taken(id uint64, read time.Time) {
	if id == 0 || !g.latency {
		return
	}
	if len(g.awaiting) == maxAwaiting {
		g.awaiting = g.awaiting[1:]
	}
	g.awaiting = append(g.awaiting, awaited{id: id, in: read, at: time.Now(), app: g.liveApp()})
}

// liveApp is the foreground app when the input just handled typed into a
// live field of its top page and so sent it an action it is still to
// answer: what the user waits for is the page it answers with (the hits of
// a search), not the Shell's echo of the field.
func (g *GUI) liveApp() *App {
	if !g.info.Has("answer") {
		return nil
	}
	a := g.c.current()
	if v, _, _ := g.c.liveInput(); v == nil || !a.input.up || len(a.input.held) > 0 {
		return nil
	}
	return a
}

// appAnswered: a message of the foreground app a, of type t, was handled.
// A page message answers the inputs typed into a's live field before it.
func (g *GUI) appAnswered(a *App, t string) {
	now := time.Now()
	if len(g.awaiting) > 0 {
		g.answered = now
	}
	switch t {
	case ui.MsgPush, ui.MsgReplace, ui.MsgUpdate, ui.MsgPop, ui.MsgReset:
	default:
		return
	}
	for _, l := range [][]awaited{g.awaiting, g.answering} {
		for i := range l {
			if l[i].app == a && l[i].paged.IsZero() {
				l[i].paged = now
			}
		}
	}
}

// noFrame: a push found nothing new to send. The inputs taken meanwhile
// showed nothing, unless the foreground app is still to answer (an action
// out, keys held for it, its first page to come, a page that waits for a
// request of the action, late.go): they wait for its frame, answerWindow at
// most. A page that answered a live field's input showed nothing new
// either.
func (g *GUI) noFrame() {
	g.answering = slices.DeleteFunc(g.answering, func(w awaited) bool { return !w.paged.IsZero() || time.Since(w.at) > answerWindow })
	if len(g.awaiting) == 0 {
		return
	}
	if a := g.c.current(); a == nil || a.system || !a.input.up && len(a.input.held) == 0 && a.top() != nil && !a.late.waiting() {
		g.awaiting = g.awaiting[:0]
		return
	}
	g.awaiting = slices.DeleteFunc(g.awaiting, func(w awaited) bool { return time.Since(w.at) > answerWindow })
}

// marks adds to a frame message msg (f's) what it shows for the renderer
// to time (23-renderer-protocol.md §3): the inputs taken since the last
// frame (in) and where their time went in the Shell (in_t), the inputs
// typed into a live field whose app's page it is (ans, ans_t), an app's
// first page (start); and the web pages' frames to say it showed
// (present).
func (g *GUI) marks(msg []byte, f *Frame) []byte {
	extra := map[string]any{}
	var ids, ans []uint64
	var stamps, ansStamps [][4]int64
	sent := monoMicros(time.Now())
	for _, w := range g.awaiting {
		if time.Since(w.at) <= answerWindow {
			ids = append(ids, w.id)
			var answered int64
			if g.answered.After(w.at) {
				answered = monoMicros(g.answered)
			}
			stamps = append(stamps, [4]int64{monoMicros(w.in), monoMicros(w.at), answered, sent})
			if w.app != nil {
				if len(g.answering) == maxAwaiting {
					g.answering = g.answering[1:]
				}
				g.answering = append(g.answering, w)
			}
		}
	}
	g.awaiting = g.awaiting[:0]
	g.answering = slices.DeleteFunc(g.answering, func(w awaited) bool {
		switch {
		case time.Since(w.at) > answerWindow:
			return true
		case w.paged.IsZero():
			return false
		}
		ans = append(ans, w.id)
		ansStamps = append(ansStamps, [4]int64{monoMicros(w.in), monoMicros(w.at), monoMicros(w.paged), sent})
		return true
	})
	if len(ids) > 0 {
		extra["in"] = ids
		extra["in_t"] = stamps
	}
	if len(ans) > 0 {
		extra["ans"] = ans
		extra["ans_t"] = ansStamps
	}
	if g.latency {
		if st := g.startMark(f); st != nil {
			extra["start"] = st
		}
	}
	if p := g.presentMarks(f); len(p) > 0 {
		extra["present"] = p
	}
	if len(extra) == 0 || len(msg) < 2 || msg[len(msg)-1] != '}' {
		return msg
	}
	raw, _ := json.Marshal(extra)
	out := make([]byte, 0, len(msg)+len(raw))
	out = append(out, msg[:len(msg)-1]...)
	out = append(out, ',')
	return append(out, raw[1:]...)
}

// presentMarks are the frames of web pages f shows that no frame sent
// before named: the renderer says when each is on the panel ("presented",
// feature "presented"), and their phone-webview lets WebKit draw the next
// then. Each page's frame is named once; a page gone from the frames is
// forgotten.
func (g *GUI) presentMarks(f *Frame) []map[string]any {
	if !g.info.Has("presented") {
		return nil
	}
	var out []map[string]any
	g.presentMu.Lock()
	defer g.presentMu.Unlock()
	for i := range f.Body {
		img := f.Body[i].Image
		if img == nil || !strings.HasPrefix(img.Surface, "web:") {
			continue
		}
		wv := g.c.webviews[strings.TrimPrefix(img.Surface, "web:")]
		if wv == nil {
			continue
		}
		if to, ok := g.presenting[img.Surface]; ok && to.wv == wv && to.seq == img.Seq {
			continue
		}
		if g.presenting == nil {
			g.presenting = map[string]presentTo{}
		}
		g.presenting[img.Surface] = presentTo{wv, wv.proc, wv.id, img.Seq}
		out = append(out, map[string]any{"surface": img.Surface, "seq": img.Seq})
	}
	for s := range g.presenting {
		if !g.c.frameSurfs[s] {
			delete(g.presenting, s)
		}
	}
	return out
}

// presented: the renderer has shown frame seq of a surface a frame named;
// the page's phone-webview hears it from here, as a loop busy elsewhere
// would hold WebKit's next frame up.
func (g *GUI) presented(surface string, seq uint32) {
	g.presentMu.Lock()
	to, ok := g.presenting[surface]
	g.presentMu.Unlock()
	if ok {
		to.proc.send(map[string]any{"t": "presented", "view": to.id, "seq": seq})
	}
}

// startMark: the first page of an app this Shell started (not one taken
// over), with its process's start on CLOCK_MONOTONIC, the renderer's
// clock; the renderer says when it reached the panel ("shown").
func (g *GUI) startMark(f *Frame) map[string]any {
	a := g.c.current()
	if a == nil || a.system || a.adopted || a.started.IsZero() || f.Screen == "" || g.marked[a.M.ID].Equal(a.started) {
		return nil
	}
	if g.marked == nil {
		g.marked = map[string]time.Time{}
	}
	g.marked[a.M.ID] = a.started
	at := monoMicros(a.started)
	if time.Since(a.started) > startWindow || at <= 0 {
		return nil
	}
	return map[string]any{"app": a.M.ID, "at": at}
}

// monoBase is one CLOCK_MONOTONIC reading in nanoseconds (-1 if it cannot
// be read) and the time taken right after it. Go's monotonic clock is
// CLOCK_MONOTONIC, so their offset holds for the process's life; a reading
// per call would move the same instant by the gap between two reads, and a
// key's stamps in its echo's frame and its answer's would differ.
var monoBase = sync.OnceValues(func() (int64, time.Time) {
	var ts unix.Timespec
	if unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts) != nil {
		return -1, time.Time{}
	}
	return ts.Nano(), time.Now()
})

// monoMicros is t on CLOCK_MONOTONIC (the clock of evdev's and DRM's
// timestamps) in microseconds, 0 if it cannot be read.
func monoMicros(t time.Time) int64 {
	ns, at := monoBase()
	if ns < 0 {
		return 0
	}
	return (ns + t.Sub(at).Nanoseconds()) / 1e3
}

// inputAge: an input stamped longer than this before the Shell read it
// has a stamp not to count by (another clock, another unit): the read is
// its time.
const inputAge = 10 * time.Second

// inputTime is when an input the kernel stamped d on CLOCK_MONOTONIC (the
// time since the clock's start) happened, on the Shell's clock; read,
// when the Shell read it, where the stamp cannot be converted or is not
// within inputAge before read.
func inputTime(d time.Duration, read time.Time) time.Time {
	ns, base := monoBase()
	if ns < 0 || d <= 0 {
		return read
	}
	at := base.Add(d - time.Duration(ns))
	if at.After(read) || read.Sub(at) > inputAge {
		return read
	}
	return at
}

// AskStats has a renderer that measures (feature "latency") write its
// numbers to hello's stats file now (phone-shell --dump; its own "stats"
// at the end of its sequence), with what the kernel counts of its GPU's
// time (gpu).
func (g *GUI) AskStats() {
	if !g.latency {
		return
	}
	m := map[string]any{"t": "stats"}
	if t, ok := g.gpuTime(); ok {
		m["gpu"] = t
	}
	if err := g.enc.Encode(m); err != nil {
		g.c.log.Printf("renderer: %v", err)
	}
}

// drawn takes the renderer's report of frame m.N, which arrived then, to
// the timeline; the frames sent before it, which it did not report (one it
// could not read), are dropped.
func (g *GUI) drawn(m guiMsg, arrived time.Time) {
	for i, f := range g.timed {
		if f.n != m.N {
			continue
		}
		g.timed = g.timed[i+1:]
		if t := active.Load(); t != nil {
			t.rendererFrame(f, arrived, m.ParseMS, m.LayoutMS, m.DrawMS, m.TransitionMS)
		}
		return
	}
}

// Snap asks the renderer to write the current screen as <name>.png.
func (g *GUI) Snap(name string) error {
	if !g.info.Has("snap") {
		return fmt.Errorf("pixel snapshot %s: the renderer (%s) has no snapshots", name, g.info)
	}
	if err := g.Push(); err != nil {
		return err
	}
	// The thumbnails and photos that frame asked for (thumbs.go,
	// photodecode.go), then the frame with them: a snapshot is the screen
	// settled.
	if g.c.settleFrame(snapSettle) {
		g.c.Render()
		if err := g.Push(); err != nil {
			return err
		}
	}
	// A renderer that takes patches echoes the frame it rebuilt from them,
	// so every snapshot also checks the patches end to end.
	return g.snap(name, g.info.Has("patch"))
}

// snap asks for <name>.png of the frame the renderer has.
func (g *GUI) snap(name string, echo bool) error {
	if err := g.enc.Encode(map[string]any{"t": "snap", "name": name, "echo": echo}); err != nil {
		return err
	}
	select {
	case m := <-g.acks:
		if m.Err != "" {
			return fmt.Errorf("pixel snapshot %s: %s", name, m.Err)
		}
		if !echo {
			return nil
		}
		var doc map[string]any
		_ = json.Unmarshal(g.last, &doc)
		if !reflect.DeepEqual(m.Frame, doc) {
			return fmt.Errorf("pixel snapshot %s: the renderer's frame differs from the shell's at %s (patches went wrong)", name, firstDiff("", doc, m.Frame))
		}
		return nil
	case <-g.done:
		return errors.New("renderer exited")
	case <-time.After(20 * time.Second):
		return fmt.Errorf("pixel snapshot %s timed out", name)
	}
}

// Done is closed when the renderer process exits.
func (g *GUI) Done() <-chan struct{} { return g.done }

// Pid is the renderer process.
func (g *GUI) Pid() int { return g.cmd.Process.Pid }

// Kill ends the renderer as a crash would (the selftest's gui-crash).
func (g *GUI) Kill() error { return g.cmd.Process.Kill() }

// Recycle asks the renderer to quit so that the watchdog starts it again,
// in the language and time zone now in force; it runs on the core loop.
func (g *GUI) Recycle() {
	g.recycled = true
	if err := g.enc.Encode(map[string]string{"t": "quit"}); err != nil {
		g.c.log.Printf("renderer: %v", err)
	}
}

// Recycled: it quit because Recycle asked (the watchdog need not count a
// crash).
func (g *GUI) Recycled() bool { return g.recycled }

// exitReason is how the renderer, its output ended, ended: waited for up
// to d (it is gone by then, or stopped writing without exiting).
func (g *GUI) exitReason(d time.Duration) string {
	if g.cmd == nil || g.cmd.Process == nil {
		return "ended"
	}
	select {
	case <-g.exited():
		err := g.waitErr
		if r := exitReason(err); r != "" {
			return r
		}
		if err != nil {
			return err.Error()
		}
		return "exit status 0"
	case <-time.After(d):
		return "its output ended, the process still running"
	}
}

// exited is closed once the renderer process has been waited for, which
// the first call starts: exec's Wait runs once per process.
func (g *GUI) exited() <-chan struct{} {
	g.waitOnce.Do(func() {
		g.waited = make(chan struct{})
		go func() {
			g.waitErr = g.cmd.Wait()
			if g.logf != nil {
				_ = g.logf.Close()
			}
			close(g.waited)
		}()
	})
	return g.waited
}

// reap ends a renderer whose output ended before the next one starts,
// which on the panel could not take the display beside it: how it ended
// (exitReason, waited for up to d), killed if it still runs then, waited
// for, its side socket closed. Unlike Close it writes nothing to it, so
// the loop may still hold it meanwhile.
func (g *GUI) reap(d time.Duration) string {
	reason := g.exitReason(d)
	if g.cmd == nil || g.cmd.Process == nil {
		return reason
	}
	select {
	case <-g.exited():
	default:
		_ = g.cmd.Process.Kill()
		<-g.exited()
	}
	_ = g.side.Close()
	return reason
}

// Close asks the renderer to quit and kills it if it has not in 3 s (a
// renderer that stopped reading would block the request itself).
func (g *GUI) Close() {
	g.let()
	go func() {
		_ = g.enc.Encode(map[string]string{"t": "quit"})
		_ = g.in.Close()
	}()
	select {
	case <-g.exited():
	case <-time.After(3 * time.Second):
		_ = g.cmd.Process.Kill()
		<-g.exited()
	}
	_ = g.side.Close()
}

// closeAll closes what a start that failed had opened.
func closeAll(files ...io.Closer) {
	for _, f := range files {
		_ = f.Close()
	}
}

// firstDiff names where two decoded JSON values first differ.
func firstDiff(path string, want, got any) string {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return fmt.Sprintf("%s (want an object, got %v)", path, got)
		}
		keys := make([]string, 0, len(w))
		for k := range w {
			keys = append(keys, k)
		}
		for k := range g {
			if _, ok := w[k]; !ok {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			if !reflect.DeepEqual(w[k], g[k]) {
				return firstDiff(path+"."+k, w[k], g[k])
			}
		}
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return fmt.Sprintf("%s (want %d elements, got %v)", path, len(w), got)
		}
		for i := range w {
			if !reflect.DeepEqual(w[i], g[i]) {
				return firstDiff(fmt.Sprintf("%s[%d]", path, i), w[i], g[i])
			}
		}
	}
	return fmt.Sprintf("%s (want %v, got %v)", path, want, got)
}

// sidePair is the side channel to a renderer: message boundaries kept, so a
// surface's description and its fd arrive together.
func sidePair() (*net.UnixConn, *os.File, error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	f := os.NewFile(uintptr(fds[0]), "renderer-side")
	defer f.Close()
	c, err := net.FileConn(f)
	if err != nil {
		syscall.Close(fds[1])
		return nil, nil, err
	}
	return c.(*net.UnixConn), os.NewFile(uintptr(fds[1]), "renderer-side-child"), nil
}

// sendSurface hands the renderer a media stream's shared memory (read-only
// use; it maps it and reads the frame a FrameImage names), and the slots
// of one laid out for import as dmabufs, in the same message.
func (g *GUI) sendSurface(id string) (string, error) {
	f, w, h := g.surface(id)
	if f == nil {
		return "", errors.New("no such surface")
	}
	fds := []int{int(f.Fd())}
	var stride int
	if s := g.c.surfs[id]; s != nil {
		stride = s.Stride
		for _, b := range s.Bufs {
			fds = append(fds, int(b.Fd()))
		}
	}
	if stride != 0 && !g.info.Has("dmabuf") {
		return "", errors.New("laid out for import, which the renderer does not read")
	}
	_, _, err := g.side.WriteMsgUnix(surfaceHello(id, w, h, stride), syscall.UnixRights(fds...), nil)
	return fileID(f), err
}

// surfaceHello is the side channel's message handing a surface over; one
// laid out for import says its format and rows' bytes.
func surfaceHello(id string, w, h, stride int) []byte {
	m := map[string]any{"t": "surface", "id": id, "w": w, "h": h}
	if stride != 0 {
		m["format"], m["stride"] = media.SurfaceXFormat, stride
	}
	msg, _ := json.Marshal(m)
	return msg
}

func (g *GUI) surface(id string) (*os.File, int, int) {
	if s := g.c.surfs[id]; s != nil {
		return s.File, s.W, s.H
	}
	if f, w, h, ok := g.c.webSurface(id); ok {
		return f, w, h
	}
	if f, w, h, ok := g.c.wallpaperFile(id); ok {
		return f, w, h
	}
	if f, w, h, ok := g.c.thumbFile(id); ok {
		return f, w, h
	}
	if f, w, h, ok := g.c.pictureFile(id); ok {
		return f, w, h
	}
	return nil, 0, 0
}

// fileID names an open file by device and inode (memfds have their own).
func fileID(f *os.File) string {
	var st syscall.Stat_t
	if syscall.Fstat(int(f.Fd()), &st) != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
}
