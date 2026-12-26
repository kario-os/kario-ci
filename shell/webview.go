package shell

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/sandbox"
	"github.com/kario-os/kario/ui"
)

// Web view nodes (14 §5): the page at a web node's Src is rendered by
// phone-webview (WPE WebKit). There is one such process per host app, in a
// sandbox of its own: the uid "<app>/web", the host's network permission, a
// data directory under <state>/web, a cgroup next to the app's; every web
// node of the app is a view in it. A view lives while its node is in one of
// the app's screens and is hidden from the engine while not on screen or
// while the screen is dark, so a page keeps its state under another screen
// or app. Its frames go into a
// media surface handed to the renderer like a video's: the page's pixels
// never pass through the shell. The shell forwards keys, edits the focused
// text field through the system input method, shows the page's dialogs and
// list boxes as system UI naming the page, and answers phone.call through
// the broker, as the host app under the page's origin.

// webCaps are the capabilities pages may call; the host app must hold the
// permissions, runtime ones are granted per origin.
var webCaps = map[string]bool{ui.CapShareOpen: true, ui.CapClipboardSet: true, ui.CapLocationGet: true, ui.CapAuthConfirm: true}

const (
	webIdle     = 30 * time.Second // how long a process without views stays
	webRestarts = 3                // ends a minute the Shell did not ask for before an app's pages give up
	webRetry    = time.Minute      // how long a web process that could not start is not tried again
	webSilent   = 20 * time.Second // how long a view may go without a word from phone-webview once its process is up
)

// webStartWait is how long a web process may take to say it is up before
// its views say they had no answer: on the build host at a load of about
// 100 a start took up to 10 s, one in r163 more than 20 (40-testing.md
// §15.5).
const webStartWait = 60 * time.Second

// The views phone-webview opens, in physical pixels a side and physical
// pixels per CSS pixel: webview/bounds.h's VIEW_SIDE_* and VIEW_SCALE_*,
// the same values (TestWebViewBounds compares). Every SKU's panel
// (tools/sku.py PANEL_MAX) fits, at every scale webPageScale gives.
const (
	webSideMin  = 64
	webSideMax  = 4096
	webScaleMin = 1
	webScaleMax = 8
)

// webCSSMM is a page's CSS pixel on the panel, in mm: about a phone
// browser's (Android's 2.625 device pixels on the 6T, 0.165 mm; an
// iPhone's 3, 0.166 mm), so pages made for phones 360 to 412 CSS pixels
// wide get that width. The Shell's own scale is for its text: the 6T's 4.5
// would leave a page 228 CSS pixels.
const webCSSMM = 0.165

// designPixelMM is the logical pixel the form factors are drawn for, in mm
// (the 2.8" 480x640 target at 2x; tools/sku.py LOGICAL_MM).
const designPixelMM = 0.178

func webSizeOK(w, h int, scale float64) bool {
	return w >= webSideMin && h >= webSideMin && w <= webSideMax && h <= webSideMax &&
		scale >= webScaleMin && scale <= webScaleMax
}

// errNoWebView: the image has no phone-webview (its SKU has no web = true,
// yocto/kas/webview.yml).
var errNoWebView = errors.New("no phone-webview in this image")

// webFail is why an app's pages cannot be shown, in the device's language,
// since when, and the page each web node's screen was told of (key -> src).
type webFail struct {
	why  string
	at   time.Time
	told map[string]string
}

type webProc struct {
	app   *App
	cmd   *exec.Cmd
	ctl   *net.UnixConn
	ended bool
	idle  time.Time // since when it has no views
	// idleCPU: its group's CPU time when its last view went (-1 unknown).
	idleCPU time.Duration
	// front: its group has the foreground CPU weight, as it starts.
	front bool
	// resting: frozen for having no views (restWeb).
	resting bool
	oom     oomSet
	// ooms: the OOM kills counted when last looked (webMemoryKill).
	ooms oomCount
	// sounds: its pages' sounds, by phone-webview's number (websound.go).
	sounds map[int]*webSound
	// touch: it gives a page a finger's drag as a touchscreen's where the
	// page takes it (webtouch.go), as its ready said.
	touch bool
	// point: it takes a long press's point (webtap.go's webPoint), as its
	// ready said.
	point bool
	// resize: it takes size, a view's new size (webAskSize), as its ready
	// said.
	resize bool
	// picks: its states say a label of the link hints chose the focus
	// (webHintPicked), as its ready said.
	picks bool
	// stuck: the stuck watch ended it, off the loop (lowmem.go).
	stuck atomic.Bool
	// started: when the Shell started it (zero for one it did not); up: it
	// said ready, before which it reads none of its views' messages
	// (webAsk).
	started time.Time
	up      bool
	// opened: the windows its pages opened that it holds for the app's
	// next new web nodes (webwindow.go).
	opened []*openedWindow
}

type webView struct {
	proc       *webProc
	id         int
	key        string
	src        string
	file       *os.File // the page's surface (from phone-webview)
	view       *media.Surface
	w, h       int
	scale      float64
	seq        uint32
	frames     int
	url        string
	title      string
	focus      string
	link       string // the address of the link the focus is on, "" if none
	scroll     int    // how far down the page is scrolled, in CSS pixels
	loading    bool
	canBack    bool
	canForward bool
	zoom       float64
	// sizeW, sizeH: the size phone-webview was last asked to make the
	// view (webAskSize) while its surface of that size is on its way; 0
	// for none. w, h are the surface's. full: the size asked last is the
	// panel's, for the page's full screen (webfull.go).
	sizeW, sizeH int
	full         bool
	// keys: the page's focus is on a control of its own that takes the keys
	// itself (a map: nav.js), or the page takes them itself with nothing
	// focused (a game); listens: the page listens for them itself with
	// nothing focused but took none yet, so Back and the hint are still a
	// page's that takes no keys. Either way the characters typed go to it
	// first, those sent waiting in offered for the page to let them by
	// (webUnused). freed: OK gives back the keys the one or the other let
	// go of. fullscreen: an element of the page is shown full screen
	// (a video), which Back ends first.
	keys, listens, freed, fullscreen bool
	offered                          []Key
	// hints: the page shows its link hints, which have the characters
	// typed and Back until one is chosen or they end (webhints.go);
	// hintFocus: the last asked for only bring the focus; hintFrom: the
	// focus and the link when they were asked for (for a phone-webview
	// whose states say no Picked); hintTyped: when such hints were given
	// a character, the last the page was given (zero for none).
	hints, hintFocus bool
	hintFrom         [2]string
	hintTyped        time.Time
	// edit is the kind of text field the page's focus is on ("" if none),
	// value its text; field counts focus moves, so the input method knows a
	// new field from more text in the same one; fieldLogs counts the
	// changes of edit (logWebField), ownLogs the page's own changes to its
	// field's text (logWebOwn); values counts the texts the Shell sent into
	// the page's fields (webPushValue), each with its number.
	edit      string
	value     string
	field     int
	fieldLogs int
	ownLogs   int
	values    uint32
	visible   bool
	// err: the page did not load and the view shows why (phone-webview's
	// error page), "" otherwise.
	err string
	// crashed: the page's web process ended and its last frame is of the
	// dead page, so the node shows err (or that the page is opening) in
	// its place until phone-webview says a new frame came.
	crashed bool
	// origin: the security origin of the page committed in the view ("" before
	// one), as its documents give theirs; url may be another site's while a
	// load is on its way (a redirect, an address asked for), and the page
	// shown until it commits runs on. provisional: such a load has started.
	origin      string
	provisional bool
	// answered: phone-webview has sent something of this view (a surface,
	// a state, a frame) since it was opened; asked: since when it owes the
	// view an answer (zero while its process is not up); asks numbers the
	// silence checks webAsk set, the last one the only one that counts.
	answered bool
	asked    time.Time
	asks     int
	// presses counts the OKs and forms sent in the page; linkAsking: a
	// link of the page's is offered (links.go); linkRefused: the user said
	// no to the last one, at linkPresses.
	presses, linkPresses    int
	linkAsking, linkRefused bool
	// windows: phone-webview was told the host app opens the page's new
	// windows itself (webwindow.go); windowPresses: presses when the app
	// was last given one.
	windows       bool
	windowPresses int
	// fling: the page flung on by a finger let go (webscroll.go), nil
	// for none.
	fling *webFling
	// point: a finger's long press waiting for the page to say where its
	// ring went (webtap.go's webPoint), nil for none; points numbers them.
	point  *webPointing
	points int
	// hz, presented and handover: what phone-webview was last told of the
	// panel and the renderer (webPanel); hz 0 for a view it was never
	// asked to open.
	hz                  int
	presented, handover bool
	// bufs: the buffers phone-webview hands the page's frames over in
	// (23-renderer-protocol.md §4.4), by its numbers; buf: the one frame
	// seq is in, 0 when it is in the surface; copied: a buffer was
	// refused, the frames are copied into the surface for good.
	bufs   map[int]*webBuf
	buf    int
	copied bool
}

// webBuf is a buffer a web view's frames are handed over in: its DMA-BUF,
// holding the view's w×h at offset, rows stride bytes apart, XR24 with
// modifier, size bytes in all. gone: the web process let go of it, which
// goes once no frame is in it (webView.prune).
type webBuf struct {
	file           *os.File
	stride, offset int
	size           int64
	modifier       uint64
	gone           bool
}

// webMaxBufs is the most buffers a view's frames are handed over in that
// the Shell keeps: phone-webview holds three at once (webview/view.c's
// RING), and those of a web process that went await the next frame.
const webMaxBufs = 8

// checkWebBuffer checks a buffer handed over (tests take stand-ins).
var checkWebBuffer = media.CheckBuffer

type webItem struct {
	Label    string `json:"label"`
	Enabled  bool   `json:"enabled"`
	Selected bool   `json:"selected"`
	Group    bool   `json:"group"`
}

type webMsg struct {
	T       string          `json:"t"`
	View    int             `json:"view"`
	W       int             `json:"w"`
	H       int             `json:"h"`
	Seq     uint32          `json:"seq"`
	URL     string          `json:"url"`
	Title   string          `json:"title"`
	Focus   string          `json:"focus"`
	Loading bool            `json:"loading"`
	CanBack bool            `json:"can_back"`
	Edit    string          `json:"edit"`
	Value   string          `json:"value"`
	ID      int             `json:"id"`
	Cap     string          `json:"cap"`
	Args    json.RawMessage `json:"args"`
	Kind    string          `json:"kind"`
	Message string          `json:"message"`
	Items   []webItem       `json:"items"`
	URI     string          `json:"uri"`
	// The browser's additions (webbrowse.go).
	CanForward bool      `json:"can_forward"`
	Zoom       float64   `json:"zoom"`
	Count      int       `json:"count"`
	Name       string    `json:"name"`
	Mime       string    `json:"mime"`
	OK         bool      `json:"ok"`
	Types      []string  `json:"types"`
	Default    string    `json:"default"`
	Sites      []webSite `json:"sites"`
	Error      string    `json:"error"`
	Crashed    bool      `json:"crashed"`
	Memory     bool      `json:"memory"`
	// A state's: the committed page's origin and whether a load has started
	// in its place; a call's: the origin of the document that made it, or
	// of the top page for a frame's, Frame then being the frame's own.
	Origin      string `json:"origin"`
	Frame       string `json:"frame"`
	Provisional bool   `json:"provisional"`
	// A state's Link: the address of the top page's link the focus is on
	// (http or https), "" when on none.
	Link string `json:"link"`
	// A state's Scroll: how far down the top page is scrolled, in CSS
	// pixels, as nav.js last said; 0 from a phone-webview that does not say.
	Scroll int `json:"scroll"`
	// ValueSeq: the last of the Shell's texts (webView.values) the page
	// had taken when it said Value; nil from a phone-webview that does not
	// say, whose Value is taken as it comes. ValueOwn: Value is a change
	// the page made to its field itself while it had the focus (a chat's
	// box emptied once its message went), said as it came; false from one
	// that does not say, whose pages' own changes come with the next focus
	// move.
	ValueSeq *uint32 `json:"value_seq"`
	ValueOwn bool    `json:"value_own"`
	// A state's Keys: the focus or the page takes the keys itself; its
	// Listens: the page listens for them itself with nothing focused but
	// took none yet; its Freed: OK gives back the keys the one or the
	// other let go of. An unused's Text: the character the page let by;
	// its Key: the page key (pageup, pagedown, home, end) it let by.
	Keys    bool   `json:"keys"`
	Listens bool   `json:"listens"`
	Freed   bool   `json:"freed"`
	Text    string `json:"text"`
	Key     string `json:"key"`
	// A state's Fullscreen: an element of the page is shown full screen,
	// which back ends.
	Fullscreen bool `json:"fullscreen"`
	// A seek's At and Length: where the video the keys sought is now and
	// how long it is, in seconds; Length 0 where that is not known. A
	// played's: those of the video OK played or paused, Paused saying
	// which.
	At     float64 `json:"at"`
	Length float64 `json:"length"`
	Paused bool    `json:"paused"`
	// A ready's Touch: it takes probe and touch; a probed's N and Takes:
	// the finger asked for and the axes of its drag the page takes.
	Touch bool   `json:"touch"`
	N     int    `json:"n"`
	Takes string `json:"takes"`
	// A ready's Point: it takes point; a state's Pointed: the point the
	// ring went for (its n), 0 for none.
	Point   bool `json:"point"`
	Pointed int  `json:"pointed"`
	// A ready's Resize: it takes size; its Picks: its states say Picked.
	Resize bool `json:"resize"`
	Picks  bool `json:"picks"`
	// A frame's Buf: the buffer it is handed over in (0: the surface); a
	// buffer's (W and H too): its number and the frame's place in its
	// DMA-BUF; a buffer-gone's Buf: the buffer the web process let go of.
	Buf      int    `json:"buf"`
	Format   string `json:"format"`
	Modifier uint64 `json:"modifier"`
	Stride   int    `json:"stride"`
	Offset   int    `json:"offset"`
	Size     int64  `json:"size"`
	// A state's Hints: the page shows its link hints; a hints' N is how
	// many controls it labelled, its frames' too (webhints.go). A state's
	// Picked, in it alone: a label of the hints that only bring the focus
	// brought it to Focus, where it may have been already; the state that
	// ends them, for a frame's the one that says the frame's stop.
	Hints  bool `json:"hints"`
	Picked bool `json:"picked"`
	// A window's Opened: the view phone-webview made of it, related to the
	// page's (webwindow.go); 0 from a view not told opener, or from a
	// phone-webview that makes none.
	Opened int `json:"opened"`
}

// webWant is a web node the last frame showed.
type webWant struct {
	app *App
	src string
}

// Text fields typed into without the input method, as the shell's own
// input nodes: passwords, numbers.
var webDirect = map[string]bool{"password": true, "number": true, "tel": true}

func webKey(a *App, v *View, n *ui.Node) string { return a.M.ID + "/" + v.S.ID + "/" + n.ID }

// webSize is a page's surface: the renderer's body area in physical pixels
// (phone-paint's layout: margins, status, title and soft key bars), and
// the physical pixels a CSS pixel of it takes.
func (c *Core) webSize() (int, int, float64) {
	d := c.screenDev
	s := d.Scale
	if s <= 0 {
		s = 1
	}
	w, h := float64(d.Width)/s-12, float64(d.Height)/s-64
	if d.Width <= 0 || w < 100 || h < 100 {
		return 456, 512, webPageScale(designPixelMM / 2)
	}
	return int(w * s), int(h * s), webPageScale(c.webPixelMM())
}

// webPixelMM is the size of the panel's pixels in mm: the SKU's where the
// renderer draws its panel, else the form factors' design.
func (c *Core) webPixelMM() float64 {
	d, k := c.screenDev, c.cfg.SKU
	if k.WidthMM > 0 && k.Width == d.Width && k.Height == d.Height {
		return k.WidthMM / float64(k.Width)
	}
	if d.Scale > 0 {
		return designPixelMM / d.Scale
	}
	return designPixelMM
}

// webPageScale is the physical pixels a CSS pixel takes on pixels of mm,
// to two places: phone-webview makes the page a whole number of CSS
// pixels across its surface (webview/view.c view_new).
func webPageScale(mm float64) float64 {
	return min(max(math.Round(100*webCSSMM/mm)/100, webScaleMin), webScaleMax)
}

// webviewBinary is phone-webview, or (developer machine only) the one
// PHONE_WEBVIEW names, run as it is.
func (c *Core) webviewBinary() (string, bool) {
	if p := os.Getenv("PHONE_WEBVIEW"); p != "" && !c.Sandboxed() {
		return p, false
	}
	p := filepath.Join(c.cfg.AppBinDir, "phone-webview")
	if _, err := os.Stat(p); err != nil {
		return "", false
	}
	return p, true
}

// HasWebView: pages can be shown (phone-webview and a pixel renderer).
func (c *Core) HasWebView() bool {
	p, _ := c.webviewBinary()
	return p != "" && c.renderer != nil
}

// webMemTotal is MemTotal in /proc/meminfo in MB, 0 where it cannot be
// read (tests replace it).
var webMemTotal = func() int {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	kb, _, _ := parseMeminfo(string(raw))
	return kb >> 10
}

// webPhoneMB is the memory in the phone in MB: MemTotal lacks what the
// kernel and the firmware keep, up to an eighth (factory's checkMemory).
func webPhoneMB() int { return webMemTotal() * 8 / 7 }

// webTierMB is the memory tier pages are budgeted by: the SKU's, or with
// none the phone's own.
func (c *Core) webTierMB() int {
	if mb := c.cfg.SKU.MemoryMB; mb > 0 {
		return mb
	}
	return webPhoneMB()
}

// webBrowserMemory is the browser's pages' limit on a phone with 6 GB or
// more: at the 6T's scale (4.5) a search page's tree takes more than 768 MB
// (47-6t-checklist-part1.md §14.29).
const webBrowserMemory = 1536 << 20

// webBrowserMemory4GB is the browser's pages' limit on a 4 GB phone: at the
// reference phones' size (456x512 at scale 2) a heavy page's tree takes
// 650 MB with llvmpipe in the development machine's container, and the
// phone's WebKit at least half as much again (14-tui-route-and-app-framework.md
// §5, 47-6t-checklist-part1.md §14.29).
const webBrowserMemory4GB = 1280 << 20

// webMemory is the memory an app's pages may use: the cgroup limit of its
// web process tree. WPE's tree (the view, the web and the network process)
// takes about 250 MB for an ordinary page, so less than 384 MB has it
// thrash at its own limit; an app's pages get their memory tier's. The
// browser opens any site, so it gets what the phone's own memory allows,
// which on a test phone is more than its tier.
func (c *Core) webMemory(a *App) int64 {
	mb, browser := c.webTierMB(), a != nil && a.M.ID == appBrowser
	if browser {
		mb = max(mb, webPhoneMB())
	}
	switch {
	case browser && mb >= 5500:
		return webBrowserMemory
	case browser && mb >= 3500:
		return webBrowserMemory4GB
	case mb >= 3500:
		return 768 << 20
	case mb > 0 && mb < 1500:
		return 384 << 20
	}
	return 512 << 20
}

// webTaskMemory is how much of a web process tree's memory limit buys it
// a task (a process or a thread; WebKit's processes are thread-heavy).
// Each of an app's views is a web process of WebKit's: with a busy page 35
// tasks, with a video playing some 48, and 105 to 110 MB of private memory
// on screen, about 70 hidden (the development machine's container), so at
// this rate a view's tasks cost about what its memory does.
const webTaskMemory = 2 << 20

// webTasks is the tasks an app's web process tree with the memory limit
// mem may run, its cgroup's pids.max and its uid's RLIMIT_NPROC (the uid
// runs nothing else): a task per webTaskMemory, never fewer than an app's.
// With an app's 256 (until 2026-12-23) a fifth view with a video crashed its
// web process or lost its video (its GStreamer found no task left) and a
// seventh without one crashed it: fewer views than a tree of 768 MB or more
// holds.
func webTasks(mem int64) int { return max(sandbox.AppTasks, int(mem/webTaskMemory)) }

// webPoll is how often WebKit measures each of its processes.
const webPoll = time.Second

// webArgs are phone-webview's options for this phone and app (but the
// blocker's). WebKit frees caches as a web process nears its limit and ends
// it there, at 7/8 of the tree's cgroup limit: the rest is the network
// process's and the view's. It measures resident memory, the libraries'
// pages too, only every webPoll: a page that grows faster still meets the
// kernel's limit first.
func (c *Core) webArgs(a *App, gpu bool) []string {
	args := []string{"--memory-limit", fmt.Sprint(c.webMemory(a) * 7 / 8 >> 20), "--memory-poll", fmt.Sprint(webPoll.Seconds()),
		"--cache-model", c.webCache(), "--big-cores", fmt.Sprint(bigCores(cpuSysDir, runtime.NumCPU()))}
	if gpu {
		args = append(args, "--gpu")
		if os.Getenv(webGPUEnv) == "soft" {
			args = append(args, "--soft-gl")
		}
	}
	return args
}

// cpuSysDir is sysfs's directory of the processors.
const cpuSysDir = "/sys/devices/system/cpu"

// bigCores is how many of the processors under cpus are big, the threads
// Mesa's llvmpipe composes pages on (phone-webview's --big-cores): those of
// at least half the biggest capacity, the rule Mesa counts its own big
// cores by; all n this process may run on where the kernel gives no
// capacities. Never more than n.
func bigCores(cpus string, n int) int {
	files, _ := filepath.Glob(filepath.Join(cpus, "cpu[0-9]*", "cpu_capacity"))
	var caps []int
	for _, f := range files {
		if v, err := strconv.Atoi(cgRead(f)); err == nil && v > 0 {
			caps = append(caps, v)
		}
	}
	most, big := slices.Max(append(caps, 0)), 0
	for _, v := range caps {
		if v >= most/2 {
			big++
		}
	}
	if big == 0 || big > n {
		return n
	}
	return big
}

// webCache is WebKit's cache model by memory tier: none on the smallest
// phones (a page stays within its web process's limit; going back reloads
// it), a document browser's in the middle, a web browser's on the biggest.
func (c *Core) webCache() string {
	switch mb := c.webTierMB(); {
	case mb > 0 && mb < 1500:
		return "viewer"
	case mb > 0 && mb < 3500:
		return "browser"
	}
	return "web"
}

// webGPUEnv decides instead of the SKU whether pages render on the GPU, as
// PHONE_PAINT_GPU does for phone-paint (a test boot's, 42-gpu-rendering.md
// §7): 0 on the CPU; 1 on the GPU; soft on the GPU path through Mesa's
// software rasterizer (QEMU's 2D virtio-gpu has a render node Mesa
// renders on none of), the render node in the sandbox all the same.
const webGPUEnv = "PHONE_WEBVIEW_GPU"

// webGPU: the SKU (or webGPUEnv) lets pages render on the GPU and the
// device has a render node (never the display itself) for the sandbox to
// open.
func (c *Core) webGPU() bool {
	switch os.Getenv(webGPUEnv) {
	case "0":
		return false
	case "1", "soft":
	default:
		if !c.cfg.SKU.WebGPU {
			return false
		}
	}
	nodes, _ := filepath.Glob("/dev/dri/renderD*")
	return len(nodes) > 0
}

// webProcFor is the app's web process, started if needed: not once it
// ended webRestarts times within a minute without the Shell asking (it
// crashed, the kernel killed it), a crash loop. The Shell's own ends
// (cleared data, low memory, an idle process, the app's end) do not count:
// a user who cleared the data and opened pages would otherwise be left
// without them for a minute. One that could not start is not tried again
// for webRetry: the reason stays in webFailed.
func (c *Core) webProcFor(a *App) (*webProc, error) {
	if p := c.webprocs[a.M.ID]; p != nil && !p.ended {
		return p, nil
	}
	if c.stopping.Load() {
		return nil, errors.New("the Shell is stopping")
	}
	if err := c.browserNoWeb(a); err != nil {
		return nil, err
	}
	if err := c.webNoMemory(a); err != nil {
		return nil, err
	}
	now := c.now()
	if f := c.webFailed[a.M.ID]; f != nil && now.Sub(f.at) < webRetry {
		return nil, errors.New(f.why)
	}
	var recent []time.Time
	for _, t := range c.webCrashes[a.M.ID] {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	c.webCrashes[a.M.ID] = recent
	if len(recent) >= webRestarts {
		return nil, c.webFailure(a, tr.T("The web view has quit"), fmt.Errorf("its web process ended on its own %d times within a minute", len(recent)))
	}
	p, err := c.startWebProc(a)
	if errors.Is(err, errNoWebView) {
		return nil, c.webFailure(a, tr.T("This phone's system has no web view: web pages cannot open"), err)
	}
	if err != nil {
		return nil, c.webFailure(a, tr.T("The web view could not start: %s", err.Error()), err)
	}
	delete(c.webFailed, a.M.ID)
	c.webprocs[a.M.ID] = p
	c.webStarted++
	return p, nil
}

// webFailure keeps why the app's pages cannot be shown (why, for the user)
// and logs the cause once.
func (c *Core) webFailure(a *App, why string, cause error) error {
	c.log.Printf("web process for %s: not started: %v", a.M.ID, cause)
	c.webFailed[a.M.ID] = &webFail{why: why, at: c.now(), told: map[string]string{}}
	return errors.New(why)
}

func (c *Core) startWebProc(a *App) (*webProc, error) {
	exe, sandboxed := c.webviewBinary()
	if exe == "" {
		return nil, errNoWebView
	}
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	pf := os.NewFile(uintptr(fds[0]), "webview-ctl")
	child := os.NewFile(uintptr(fds[1]), "webview-ctl-child")
	defer child.Close()
	conn, err := net.FileConn(pf)
	pf.Close()
	if err != nil {
		return nil, err
	}
	data := filepath.Join(c.cfg.StateDir, "web", a.M.ID)
	for _, d := range []string{"cache", "data", "config", "run", "tmp"} {
		_ = os.MkdirAll(filepath.Join(data, d), 0o700)
	}
	mem, gpu := c.webMemory(a), c.webGPU()
	args := c.webArgs(a, gpu)
	if rules, ok := c.webBlockRules(a); ok {
		args = append(args, "--block", rules)
	}
	dbg := parseWebDebug(os.Getenv(webDebugEnv))
	var cmd *exec.Cmd
	var dec webDecoder
	if sandboxed {
		dec = findWebDecoder("/dev")
		if cmd, err = c.webCommand(a, exe, data, args, gpu, dec, dbg); err != nil {
			conn.Close()
			return nil, err
		}
	} else {
		cmd = exec.Command(exe, args...)
	}
	cmd.Env = append(append(webEnv(data, tr.Lang(), c.zoneName()), dec.env(data)...), dbg.env...)
	if dbg.core {
		cmd.Dir = data
	}
	if len(dbg.words) > 0 {
		c.log.Printf("web process for %s: debug run (%s=%s, not for daily use): %s", a.M.ID, webDebugEnv, strings.Join(dbg.words, ","), dbg.what(data))
	}
	cmd.ExtraFiles = []*os.File{child}
	if lf, err := os.OpenFile(c.webLog(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		fmt.Fprintf(lf, "== %s %s: %s %s\n", c.now().Format(time.DateTime), a.M.ID, exe, strings.Join(args, " "))
		cmd.Stdout, cmd.Stderr = lf, lf
		defer lf.Close()
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
	group := webGroup(a)
	var cgfd *os.File
	var release func()
	if c.cg != nil && !c.cg.held() {
		if cgfd, err = c.cg.prepareLimits(group, limits{mem: mem, pids: webTasks(mem)}); err == nil {
			cmd.SysProcAttr.UseCgroupFD, cmd.SysProcAttr.CgroupFD = true, int(cgfd.Fd())
		} else {
			c.log.Printf("%s: cgroup: %v", group, err)
		}
	} else if c.cg != nil && sandboxed {
		if release, err = holdLauncher(cmd); err != nil {
			conn.Close()
			return nil, err
		}
	}
	err = StartProcess(cmd)
	if cgfd != nil {
		cgfd.Close()
	}
	if err == nil && c.cg != nil && c.cg.held() {
		if err := c.cg.attachLimits(group, cmd.Process.Pid, limits{mem: mem, pids: webTasks(mem)}); err != nil {
			c.log.Printf("%s: cgroup: %v", group, err)
		}
	}
	var oom oomSet
	if err == nil {
		c.setOOMScore(&oom, cmd.Process.Pid, group, a.M.ID+" pages", c.pagesScore(a, c.bgClass()))
	}
	if release != nil {
		release()
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	p := &webProc{app: a, cmd: cmd, ctl: conn.(*net.UnixConn), oom: oom, front: true, started: c.now()}
	c.webMemoryKill(p)
	go p.read(c)
	gone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(gone)
	}()
	// Stopped as stopWebProc stops it; webProcEnded drops it on the loop.
	c.helpers.add(helperProc{done: gone, stop: func() {
		_ = p.ctl.Close()
		_ = cmd.Process.Kill()
	}, kill: cmd.Process.Kill, app: true})
	given := map[bool]string{true: ", GPU"}[gpu]
	if len(dec.nodes) > 0 {
		given += ", video decoder " + strings.Join(dec.nodes, " ")
	}
	c.log.Printf("web process for %s: pid %d (memory %d MB%s)", a.M.ID, cmd.Process.Pid, mem>>20, given)
	return p, nil
}

// webLog is where the web processes write (phone-webview and WebKit's
// processes under it), a "==" line before each start.
func (c *Core) webLog() string { return filepath.Join(c.cfg.RunDir, "webview.log") }

// webLogTail is the end of webLog, its lines joined for the Shell's log.
func (c *Core) webLogTail(lines int) string {
	raw, err := os.ReadFile(c.webLog())
	if err != nil {
		return err.Error()
	}
	all := strings.Split(strings.TrimSpace(string(raw)), "\n")
	return strings.Join(all[max(0, len(all)-lines):], " | ")
}

// webAsk sets the view's silence check: webSilent from now once its process
// is up, else when the process's webStartWait ends (its ready asks again).
func (c *Core) webAsk(wv *webView) {
	wait := webStartWait
	if p := wv.proc; p.up {
		wv.asked, wait = c.now(), webSilent
	} else if !p.started.IsZero() {
		wait -= ago(c.now(), p.started)
	}
	wv.asks++
	n := wv.asks
	time.AfterFunc(max(wait, 0), func() {
		c.Post(func() {
			if wv.asks == n {
				c.webSilentCheck(wv)
			}
		})
	})
}

// webSilentCheck: a view phone-webview has sent nothing of webSilent after
// its process was up and the view opened, or whose process was not up
// webStartWait after its start, is logged with the end of webLog, and the
// page says so instead of "Opening the web page…".
func (c *Core) webSilentCheck(wv *webView) {
	p := wv.proc
	if c.webviews[wv.key] != wv || wv.answered || wv.err != "" || p.ended {
		return
	}
	now, wait := c.now(), webSilent
	switch {
	case p.up && !wv.asked.IsZero() && ago(now, wv.asked) >= webSilent:
		c.log.Printf("web view %s: no answer from phone-webview in %v; %s ends: %s", wv.key, webSilent, c.webLog(), c.webLogTail(8))
	case !p.up && !p.started.IsZero() && ago(now, p.started) >= webStartWait:
		wait = webStartWait
		c.log.Printf("web view %s: its web process was not up %v after its start; %s ends: %s", wv.key, webStartWait, c.webLog(), c.webLogTail(8))
	default:
		return
	}
	wv.err = tr.T("The web view did not answer in %d seconds: its log is %s", int(wait/time.Second), c.webLog())
	c.webEventFor(wv)
	c.postFrame()
}

// webGroup is the cgroup of an app's web process, a sibling of the app's.
func webGroup(a *App) string { return a.M.ID + ".web" }

// webCommand runs phone-webview through the sandbox launcher: its own uid
// (one per host app), fresh namespaces, the host's network permission
// (with PHONE_APP_NETNS=1 in a network namespace of its own uid's, not the
// host app's: the firewall holds and counts it by that uid), with gpu the
// GPU's render node (never the display device) and the video decoder's
// nodes dec has.
func (c *Core) webCommand(a *App, exe, data string, args []string, gpu bool, dec webDecoder, dbg webDebug) (*exec.Cmd, error) {
	launcher := filepath.Join(c.cfg.AppBinDir, "phone-sandbox")
	if _, err := os.Stat(launcher); err != nil {
		return nil, err
	}
	if err := c.kernelRefusal(); err != nil {
		return nil, err
	}
	p := webPolicy(data, c.webMemory(a), c.netAllowed(a), gpu, dec)
	p.Core, p.Skip = dbg.core, dbg.skip
	attr := &syscall.SysProcAttr{}
	if c.Sandboxed() {
		uid, err := c.appUID(a.M.ID + "/web")
		if err != nil {
			return nil, err
		}
		root := filepath.Join(c.cfg.StateDir, "web")
		if err := os.MkdirAll(data, 0o700); err != nil {
			return nil, err
		}
		for _, d := range []string{c.cfg.StateDir, root} {
			if err := os.Chmod(d, 0o711); err != nil {
				return nil, err
			}
		}
		if err := chownTree(data, int(uid)); err != nil {
			return nil, err
		}
		if !dbg.noUID {
			p.UID = uid
		}
		if !dbg.noNS {
			p.Namespaces = true
			attr.Cloneflags = webCloneflags(p.Net)
		}
		// A debug run without namespaces stays in the Shell's network
		// namespace too.
		if p.NetNS, err = c.startNet(uid, p.Net && p.Namespaces); err != nil {
			return nil, err
		}
		if p.NetNS != "" && c.webNames != nil {
			c.webNames.join(a, p.NetNS)
		}
		p.DNS = netnsDNS(p.NetNS)
	}
	raw, _ := json.Marshal(p)
	cmd := exec.Command(launcher, append([]string{string(raw), exe}, args...)...)
	cmd.SysProcAttr = attr
	return cmd, nil
}

// webPolicy is the sandbox of an app's web process before its uid: its
// data, the system's code, the tasks of a tree with the memory limit mem,
// the app's network permission, with gpu the render node and with dec's
// nodes those, opened as their group.
func webPolicy(data string, mem int64, net, gpu bool, dec webDecoder) sandbox.Policy {
	p := sandbox.Policy{DataDir: data, Code: []string{"/usr", "/lib", "/lib64", "/bin", "/sbin"},
		ReadOnly: readOnly(net), Net: net, GPU: gpu, Tasks: uint64(webTasks(mem))}
	if len(dec.nodes) > 0 {
		p.Devices, p.Groups = dec.nodes, []uint32{dec.gid}
	}
	return p
}

// webCloneflags are the namespaces a sandboxed web process starts in.
func webCloneflags(net bool) uintptr {
	f := uintptr(syscall.CLONE_NEWNS | syscall.CLONE_NEWPID | syscall.CLONE_NEWIPC | syscall.CLONE_NEWUTS)
	if !net {
		f |= syscall.CLONE_NEWNET
	}
	return f
}

// webEnv is a web process's whole environment: its home, caches and
// temporary files in its data.
func webEnv(data, lang, zone string) []string {
	return []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "PHONE_LANG=" + lang, "TZ=" + zone, "HOME=" + data,
		"XDG_CACHE_HOME=" + filepath.Join(data, "cache"), "XDG_DATA_HOME=" + filepath.Join(data, "data"),
		"XDG_CONFIG_HOME=" + filepath.Join(data, "config"), "XDG_RUNTIME_DIR=" + filepath.Join(data, "run"),
		"TMPDIR=" + filepath.Join(data, "tmp")}
}

func chownTree(dir string, uid int) error {
	return filepath.Walk(dir, func(p string, _ os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, uid, uid)
	})
}

func (p *webProc) send(v any) {
	raw, _ := json.Marshal(v)
	_, _ = p.ctl.Write(raw)
}

func (wv *webView) send(m map[string]any) {
	m["view"] = wv.id
	wv.proc.send(m)
}

// show tells phone-webview whether the view is shown, if that changed.
func (wv *webView) show(on bool) {
	if wv.visible == on {
		return
	}
	wv.visible = on
	wv.send(map[string]any{"t": "show", "visible": on})
}

func (p *webProc) read(c *Core) {
	buf, oob := make([]byte, 1<<16), make([]byte, syscall.CmsgSpace(4))
	for {
		n, oobn, _, _, err := p.ctl.ReadMsgUnix(buf, oob)
		files := receivedFiles(oob[:oobn])
		if err != nil || n == 0 {
			closeFiles(files)
			c.Post(func() { c.webProcEnded(p) })
			return
		}
		var m webMsg
		if json.Unmarshal(buf[:n], &m) != nil || len(files) > 1 {
			closeFiles(files)
			continue
		}
		var file *os.File
		if len(files) == 1 {
			file = files[0]
		}
		c.Post(func() { c.webMessage(p, m, file) })
	}
}

// receivedFiles are the descriptors a message carried, every one: those
// the Shell does not keep are its to close.
func receivedFiles(oob []byte) []*os.File {
	msgs, err := syscall.ParseSocketControlMessage(oob)
	if err != nil {
		return nil
	}
	var files []*os.File
	for i := range msgs {
		fds, err := syscall.ParseUnixRights(&msgs[i])
		if err != nil {
			continue
		}
		for _, fd := range fds {
			files = append(files, os.NewFile(uintptr(fd), "webview-surface"))
		}
	}
	return files
}

func (c *Core) webViewOf(p *webProc, id int) *webView {
	for _, wv := range c.webviews {
		if wv.proc == p && wv.id == id {
			return wv
		}
	}
	return nil
}

func (c *Core) webMessage(p *webProc, m webMsg, file *os.File) {
	if m.T == "ready" {
		p.touch, p.point, p.resize, p.picks = m.Touch, m.Point, m.Resize, m.Picks
		if !p.up {
			p.up = true
			if !p.started.IsZero() {
				c.log.Printf("web process for %s: up in %v", p.app.M.ID, ago(c.now(), p.started).Round(time.Millisecond))
			}
			for _, wv := range c.webviews {
				if wv.proc == p && wv.asked.IsZero() && !wv.answered && wv.err == "" {
					c.webAsk(wv)
				}
			}
		}
	}
	// A page's sound outlives neither its view nor the Shell's word on it
	// (closeWebView): its messages need no view.
	if m.T == "sound" || m.T == "sound-close" {
		if file != nil {
			file.Close()
		}
		if m.T == "sound" {
			c.webSoundOpen(p, m)
		} else {
			c.webSoundClose(p, m.ID)
		}
		return
	}
	wv := c.webViewOf(p, m.View)
	if wv == nil {
		if c.webHeld(p, m, file) {
			return
		}
		if file != nil {
			file.Close()
		}
		return
	}
	wv.answered = true
	if file != nil && m.T != "surface" && m.T != "buffer" {
		file.Close()
	}
	switch m.T {
	case "surface":
		// The renderer (and the Shell, for a renderer without shared
		// memory) maps it, so its size must be sealed. After the first,
		// one comes of the size last asked (webAskSize) alone: one of a
		// size asked before is of a view made another size since.
		first := wv.file == nil && m.W == wv.w && m.H == wv.h
		resized := wv.sizeW > 0 && m.W == wv.sizeW && m.H == wv.sizeH
		if file == nil || !first && !resized || media.SealedSurface(file, m.W, m.H) != nil {
			if file != nil {
				file.Close()
			}
			return
		}
		if resized {
			c.log.Printf("web view %s: %dx%d, was %dx%d", wv.key, m.W, m.H, wv.w, wv.h)
			wv.release()
			wv.sizeW, wv.sizeH = 0, 0
		}
		wv.file, wv.w, wv.h = file, m.W, m.H
	case "buffer":
		c.webBuffer(wv, m, file)
	case "buffer-gone":
		if b := wv.bufs[m.Buf]; b != nil {
			b.gone = true
			wv.prune()
		}
	case "frame":
		wv.seq = m.Seq
		wv.frames++
		wv.buf = 0
		if b := wv.bufs[m.Buf]; b != nil && !b.gone {
			wv.buf = m.Buf
		}
		wv.prune()
	case "probed":
		c.webProbed(wv, m.N, m.Takes)
	case "state":
		m.Title = i18n.ToOneLine(m.Title)
		if m.Focus != wv.focus || m.Edit != wv.edit {
			wv.field++
		}
		if m.Edit != wv.edit {
			c.logWebField(wv, m.Edit)
		}
		page := m.URL != wv.url || m.Title != wv.title || m.Loading != wv.loading || m.CanBack != wv.canBack ||
			m.CanForward != wv.canForward || m.Zoom != wv.zoom || m.Error != wv.err || m.Link != wv.link || m.Scroll != wv.scroll
		ended := m.Crashed && m.Error != "" && (m.Error != wv.err || !wv.crashed)
		if ended {
			facts := c.webEndFacts(wv.proc.app)
			if facts != "" {
				facts = " (" + facts + ")"
			}
			c.log.Printf("web view %s: its web process ended; in place of the page: %s%s", wv.key, m.Error, facts)
		}
		prev, prevOrigin := wv.url, wv.origin
		wv.url, wv.title, wv.focus, wv.link, wv.loading, wv.canBack = m.URL, m.Title, m.Focus, m.Link, m.Loading, m.CanBack
		wv.canForward, wv.zoom, wv.err, wv.crashed = m.CanForward, m.Zoom, m.Error, m.Crashed
		wv.edit, wv.keys, wv.listens, wv.freed, wv.fullscreen = m.Edit, m.Keys, m.Listens, m.Freed, m.Fullscreen
		wv.hints = m.Hints
		wv.scroll = m.Scroll
		c.webAskSize(wv)
		// nav.js says a focus move up to three times, each a little
		// later: one said before the page took the Shell's last text
		// would put back the text before it. So too the page's own
		// change: a text of the Shell's on its way wins over it, the page
		// saying its field again once it took that text. A composition
		// goes on over the page's text, as over the Shell's.
		if m.ValueSeq == nil || *m.ValueSeq >= wv.values {
			if m.ValueOwn && m.Value != wv.value {
				c.logWebOwn(wv, 0)
			}
			wv.value = m.Value
		} else if m.ValueOwn {
			c.logWebOwn(wv, wv.values)
		}
		wv.origin, wv.provisional = m.Origin, m.Provisional
		if wv.origin != prevOrigin {
			c.endWebSounds(p, wv, "another site's page committed")
			c.endWebOnce(p.app)
		}
		c.webOOMSaid(wv, ended)
		if c.webHintPicked(wv, m.Picked) {
			c.webHintedEvent(wv)
		} else if page {
			c.webEventFor(wv)
		}
		if pt := wv.point; pt != nil && m.Pointed == pt.n {
			c.webPointed(wv, pt, page)
		}
		if wv.url != prev {
			c.webMoved(wv, prev, prevOrigin)
		}
		if ended && (c.webMemoryKill(p) || m.Memory) && c.webOOMEnded(wv) {
			c.closeWebView(wv)
		}
	case "call":
		c.webCall(wv, m)
		return
	case "unused":
		c.webUnused(wv, m.Text, m.Key)
	case "hints":
		c.webHinted(wv, m.N)
	case "dialog":
		c.webDialog(wv, m)
	case "menu":
		c.webMenu(wv, m)
	case "refused":
		c.webRefused(wv)
	case "blocked":
		c.webBlocked(wv, m.URI)
	case "window":
		c.webWindow(wv, m.URI, m.Opened)
	case "window-close":
		c.webWindowClosed(wv)
	case "found":
		c.webFound(m.Count)
	case "no-video":
		c.showToast(tr.T("No video on this page"))
	case "seek":
		c.webSought(wv, m.At, m.Length)
	case "played":
		c.webPlayed(wv, m.At, m.Length, m.Paused)
	case "download":
		c.webDownload(wv, m)
	case "choose-file":
		c.webChooseFile(wv, m)
	case "cleared":
		if m.OK {
			c.showToast(tr.T("Website data cleared"))
		}
	case "sites":
		c.webSites(wv, m.Sites)
	case "forgot":
		if m.OK {
			c.log.Printf("web view %s: data of %s deleted", wv.key, m.Name)
			c.showToast(tr.T("Deleted the website data of “%s”", m.Name))
		} else {
			c.showToast(tr.T("Could not delete the website data of “%s”", m.Name))
		}
	}
	c.postFrame()
}

// webProcEnded: the process is gone without the Shell asking (it crashed,
// the memory limit; stopWebProc ends it otherwise); its views go, and the
// ones on screen come back in a new process (webProcFor counts this end).
func (c *Core) webProcEnded(p *webProc) {
	if p.ended {
		return
	}
	if p.stuck.Load() {
		c.stuckEnded(p, memNow())
		return
	}
	p.ended = true
	c.webEnded++
	c.webCrashes[p.app.M.ID] = append(c.webCrashes[p.app.M.ID], c.now())
	c.log.Printf("web process for %s ended", p.app.M.ID)
	if p.ctl != nil {
		_ = p.ctl.Close()
	}
	if c.webMemoryKill(p) {
		for _, wv := range c.webviews {
			if wv.proc == p && wv.visible {
				c.webOOMEnded(wv)
			}
		}
	}
	c.webOOMPlaces(p)
	c.dropWebProc(p)
	c.postFrame()
}

func (c *Core) dropWebProc(p *webProc) {
	c.endWebSounds(p, nil, "its web process is gone")
	for key, wv := range c.webviews {
		if wv.proc == p {
			wv.release()
			delete(c.webviews, key)
		}
	}
	if c.webprocs[p.app.M.ID] == p {
		delete(c.webprocs, p.app.M.ID)
	}
	if c.cg != nil {
		c.cg.release(webGroup(p.app))
	}
	c.endWebOnce(p.app)
}

func (c *Core) stopWebProc(p *webProc) {
	p.ended = true
	_ = p.ctl.Close()
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	c.dropWebProc(p)
	c.log.Printf("web process for %s stopped", p.app.M.ID)
}

// endWebProc stops the app's web process with the app.
func (c *Core) endWebProc(a *App) {
	if p := c.webprocs[a.M.ID]; p != nil {
		c.stopWebProc(p)
	}
}

// freezeWeb freezes or thaws the app's web process with the app (the cgroup
// freezer only; without it its views are just hidden); one resting stays
// frozen.
func (c *Core) freezeWeb(a *App, on bool) {
	if p := c.webprocs[a.M.ID]; c.cgFreezer() && p != nil && !p.resting {
		_ = c.cg.freeze(webGroup(a), on)
	}
}

// restWeb freezes a web process left without views, kept webIdle for a
// return, or thaws it for its next view: a closed page's WebKit goes on
// working (40-testing.md §15.4).
func (c *Core) restWeb(p *webProc, on bool) {
	if !c.cgFreezer() || p.resting == on || p.ended {
		return
	}
	p.resting = on
	if !on && p.app.frozen {
		return
	}
	if err := c.cg.freeze(webGroup(p.app), on); err != nil {
		c.log.Printf("web process for %s: freezer: %v", p.app.M.ID, err)
		return
	}
	c.log.Printf("web process for %s: %s", p.app.M.ID, map[bool]string{true: "frozen without a page", false: "thawed for a page"}[on])
}

func (wv *webView) release() {
	if wv.view != nil {
		wv.view.Close()
	} else if wv.file != nil {
		wv.file.Close()
	}
	wv.view, wv.file = nil, nil
	for _, b := range wv.bufs {
		b.file.Close()
	}
	wv.bufs, wv.buf = nil, 0
}

// webBuffer keeps a buffer phone-webview hands wv's frames over in, its
// DMA-BUF file: XR24, the view's size, within the DMA-BUF; a number given
// once. Others are refused (logged), and the view's frames are copied
// into its surface from then on (told "panel" without handover).
func (c *Core) webBuffer(wv *webView, m webMsg, file *os.File) {
	var err error
	switch {
	case file == nil:
		err = errors.New("no DMA-BUF")
	case !wv.handover:
		err = errors.New("the view's frames are not handed over")
	case m.Buf <= 0 || wv.bufs[m.Buf] != nil:
		err = fmt.Errorf("number %d given before", m.Buf)
	case len(wv.bufs) >= webMaxBufs:
		err = fmt.Errorf("more than %d", webMaxBufs)
	case m.Format != media.BufferFormat || m.W != wv.w || m.H != wv.h:
		err = fmt.Errorf("%s %dx%d, not %s %dx%d", m.Format, m.W, m.H, media.BufferFormat, wv.w, wv.h)
	default:
		err = checkWebBuffer(file, m.W, m.H, m.Stride, m.Offset, m.Size)
	}
	if err != nil {
		if file != nil {
			file.Close()
		}
		c.log.Printf("web view %s: buffer %d refused: %v", wv.key, m.Buf, err)
		if wv.handover {
			wv.handover, wv.copied = false, true
			wv.send(map[string]any{"t": "panel", "hz": wv.hz, "presented": wv.presented, "handover": false})
		}
		return
	}
	if wv.bufs == nil {
		wv.bufs = map[int]*webBuf{}
	}
	wv.bufs[m.Buf] = &webBuf{file: file, stride: m.Stride, offset: m.Offset, size: m.Size, modifier: m.Modifier}
}

// prune lets go of the buffers the web process let go of that no frame is
// in any more; the renderer drops them after the next frame (GUI.Push).
func (wv *webView) prune() {
	for n, b := range wv.bufs {
		if b.gone && n != wv.buf {
			b.file.Close()
			delete(wv.bufs, n)
		}
	}
}

func (c *Core) closeWebView(wv *webView) {
	c.endWebSounds(wv.proc, wv, "the page closed")
	wv.send(map[string]any{"t": "close"})
	wv.release()
	delete(c.webviews, wv.key)
	c.endWebOnce(wv.proc.app)
}

// webCall answers the page's phone.call: through the broker as the host
// app, under the page's origin (webOrigin), so grants and system dialogs
// are the page's own; a page that is not secure (webSecure) gets nothing,
// as browsers give these capabilities to secure contexts only. The origin
// is the one the calling document gave (call.js): a call is answered only
// from the page committed in the view, and not while another loads in its
// place, as url may then be the coming page's while the page before runs
// on. A frame's call is its navigator.geolocation's, under the top page's
// origin, which the frames above it let it use (call.js): the location
// alone.
func (c *Core) webCall(wv *webView, m webMsg) {
	reply := func(res ui.Msg, files []*os.File) {
		closeFiles(files)
		out := map[string]any{"t": "reply", "id": m.ID, "ok": res.OK}
		if res.OK {
			out["result"] = json.RawMessage(res.Data)
			if len(res.Data) == 0 {
				out["result"] = nil
			}
		} else {
			out["error"] = res.Err
		}
		wv.send(out)
	}
	origin := webOrigin(wv.origin)
	if key, err := ui.ResolveCap(m.Cap); err == nil {
		m.Cap = key
	}
	if !webCaps[m.Cap] || origin == "" {
		reply(ui.Msg{Err: fmt.Sprintf("%s is not available to web pages", m.Cap)}, nil)
		return
	}
	if !webSecure(origin) {
		c.appLogf(wv.proc.app, "web view %s: %s refused: %s is not a secure page", wv.key, m.Cap, wv.origin)
		reply(ui.Msg{Err: fmt.Sprintf("%s is not available to pages without a secure connection (https)", m.Cap)}, nil)
		return
	}
	if m.Frame != "" && m.Cap != ui.CapLocationGet {
		c.appLogf(wv.proc.app, "web view %s: %s refused: from a frame of %s", wv.key, m.Cap, m.Frame)
		reply(ui.Msg{Err: fmt.Sprintf("%s is not available to frames", m.Cap)}, nil)
		return
	}
	if m.Origin != wv.origin || wv.provisional {
		why := "not from the page shown"
		if m.Origin == wv.origin {
			why = "another page is loading in its place"
		}
		c.appLogf(wv.proc.app, "web view %s: %s refused: %s", wv.key, m.Cap, why)
		reply(ui.Msg{Err: fmt.Sprintf("%s refused: %s", m.Cap, why)}, nil)
		return
	}
	c.broker.handleFor(wv.proc.app, ui.Msg{T: ui.MsgReq, Cap: m.Cap, Args: m.Args, Origin: origin}, reply)
}

func (wv *webView) who() string {
	return tr.T("“%s” › %s", wv.proc.app.M.Name, firstNonEmpty(webPageName(wv.origin), tr.T("Web page")))
}

// webDialog shows a page's alert or confirm as a system dialog that names
// the page, prompt as a system screen with an input (webPrompt); the page
// waits for the answer. Leaving a page is always allowed.
func (c *Core) webDialog(wv *webView, m webMsg) {
	answer := func(ok bool) { wv.send(map[string]any{"t": "answer", "id": m.ID, "ok": ok}) }
	text := tr.T("%s:\n%s", wv.who(), cv.Truncate(m.Message, 200))
	switch m.Kind {
	case "alert":
		c.pushOverlay(&confirmOverlay{text: text, yes: tr.T("Got it"), no: tr.T("Close"), onYes: func() { answer(true) }, onNo: func() { answer(true) }})
	case "confirm":
		c.pushOverlay(&confirmOverlay{text: text, yes: tr.T("OK"), no: tr.T("Cancel"), onYes: func() { answer(true) }, onNo: func() { answer(false) }})
	case "prompt":
		c.webPrompt(wv, m)
	case "beforeunload":
		answer(true)
	default:
		c.log.Printf("web view %s: %s dialogs are not supported", wv.key, m.Kind)
		answer(false)
	}
}

// webMenu shows a page's list box as a system menu.
func (c *Core) webMenu(wv *webView, m webMsg) {
	choose := func(i int) { wv.send(map[string]any{"t": "choose", "id": m.ID, "index": i}) }
	// nav.js reports a focused list box as "<label>\uff1a<choice>" (a
	// full-width colon).
	group, _, _ := strings.Cut(wv.focus, "\uff1a")
	var es []menuEntry
	for i, it := range m.Items {
		if it.Group {
			group = it.Label
			continue
		}
		if !it.Enabled {
			continue
		}
		i, label := i, it.Label
		if it.Selected {
			label = "● " + label
		}
		es = append(es, menuEntry{group: cv.Truncate(firstNonEmpty(group, tr.T("Choose")), 16), label: label, find: it.Label, run: func() { choose(i) }})
	}
	c.pushOverlay(&menuOverlay{title: tr.T("Choose"), entries: es, onCancel: func() { choose(-1) }})
}

// webSurface is the surface a frame names "web:<key>", for the renderer.
func (c *Core) webSurface(id string) (*os.File, int, int, bool) {
	wv := c.webviews[strings.TrimPrefix(id, "web:")]
	if wv == nil || wv.file == nil {
		return nil, 0, 0, false
	}
	return wv.file, wv.w, wv.h, true
}

// webPanel is what web views are told of the panel (phone-webview's
// "panel"): its refresh rate, the thermal cap's if lower, by which a page's
// frames go without word from the renderer; whether the renderer says
// when it has shown a page's frame (feature "presented", GUI.presented),
// on which phone-webview lets WebKit draw the next; and whether it takes
// a page's frames handed over in their buffers (feature "handover"),
// which go back to the web process as it says a newer one is shown.
func (c *Core) webPanel() (hz int, presented, handover bool) {
	hz = c.panelHz()
	if c.thermal.fps > 0 {
		hz = min(hz, c.thermal.fps)
	}
	presented = c.renderer != nil && c.renderer.Has("shm") && c.renderer.Has("presented")
	return hz, presented, presented && c.renderer.Has("handover")
}

// webBufs are the buffers of the web view whose surface a frame names
// "web:<key>", whose frames the renderer takes handed over in them.
func (c *Core) webBufs(id string) map[int]*webBuf {
	if wv := c.webviews[strings.TrimPrefix(id, "web:")]; wv != nil && strings.HasPrefix(id, "web:") {
		return wv.bufs
	}
	return nil
}

// webFrameNode is a web node for the pixel renderer: its page as a media
// surface filling the body.
func (c *Core) webFrameNode(n *ui.Node, v *View, fn *FrameNode) {
	a := c.current()
	key := webKey(a, v, n)
	c.wantWeb[key] = webWant{a, n.Src}
	fn.Kind, fn.Fill, fn.Waiting = ui.KindMedia, true, tr.T("Opening the web page…")
	wv := c.webviews[key]
	if wv == nil || wv.file == nil || wv.frames == 0 || wv.crashed {
		if f := c.webFailed[a.M.ID]; wv == nil && f != nil {
			fn.Waiting = f.why
		} else if why := c.webOOMHeldWhy(key, n.Src); wv == nil && why != "" {
			fn.Waiting = why
		} else if wv != nil && wv.err != "" {
			fn.Waiting = wv.err
		}
		return
	}
	if c.renderer != nil && c.renderer.Has("shm") {
		c.frameSurfs["web:"+key] = true
		fn.Image = &FrameImage{W: wv.w, H: wv.h, Surface: "web:" + key, Seq: wv.seq}
		if c.renderer.Has("handover") {
			fn.Image.Buf = wv.buf
		}
		return
	}
	// A renderer without shared memory gets the pixels in the frame.
	if wv.view == nil {
		s, err := media.OpenSurface(wv.file)
		if err != nil {
			return
		}
		wv.view = s
	}
	if f := wv.view.Latest(); f != nil {
		fn.Image = &FrameImage{W: f.W, H: f.H, RGB: base64.StdEncoding.EncodeToString(f.Pix)}
	}
}

// webNodes are the web nodes in the screens of running apps, and those
// they keep (ui.Node's Keep).
func (c *Core) webNodes() map[string]bool {
	live := map[string]bool{}
	for _, a := range c.apps {
		if !a.running {
			continue
		}
		for _, v := range a.stack {
			for i := range v.S.Body {
				if n := &v.S.Body[i]; n.Kind == ui.KindWeb {
					live[webKey(a, v, n)] = true
					for _, id := range n.Keep {
						live[webKey(a, v, &ui.Node{ID: id})] = true
					}
				}
			}
		}
	}
	return live
}

// reconcileWeb opens the views the last frame showed, hides those it did
// not (every view while the screen is dark: webDark), closes those whose
// screen is gone and stops processes left idle.
func (c *Core) reconcileWeb() {
	dark := c.screen.dark()
	for key, w := range c.wantWeb {
		wv := c.webviews[key]
		switch {
		case wv == nil:
			open, held := c.webOOMOpen(w, key)
			if held {
				continue
			}
			p, err := c.webProcFor(w.app)
			if err != nil {
				c.webNotOpened(w.app, key, w.src)
				continue
			}
			if wv = c.webOpenedView(p, key, open, w.src); wv != nil {
				break
			}
			open = c.webTopOpen(key, open)
			c.webNextID++
			wv = &webView{proc: p, id: c.webNextID, key: key, src: w.src, loading: true, visible: true}
			wv.w, wv.h, wv.scale = c.webSize()
			c.webviews[key] = wv
			if !webSizeOK(wv.w, wv.h, wv.scale) {
				c.webRefused(wv)
				continue
			}
			c.restWeb(p, false)
			wv.hz, wv.presented, wv.handover = c.webPanel()
			wv.send(c.webOOMAt(webOpenAt(map[string]any{"t": "open", "url": open, "w": wv.w, "h": wv.h, "scale": wv.scale, "hz": wv.hz,
				"presented": wv.presented, "handover": wv.handover}, w, key), key))
			c.log.Printf("web view %s: %s", key, open)
			c.webAsk(wv)
		case wv.src != w.src:
			wv.src = w.src
			wv.send(webOpenAt(map[string]any{"t": "open", "url": c.webTopOpen(key, w.src)}, w, key))
		}
		c.webWindows(wv, w.app)
		if !dark {
			wv.show(true)
		}
	}
	live := c.webNodes()
	hz, presented, handover := c.webPanel()
	for key, wv := range c.webviews {
		if !live[key] {
			c.closeWebView(wv)
			continue
		}
		if _, on := c.wantWeb[key]; !on || dark {
			wv.show(false)
		}
		h := handover && !wv.copied
		if wv.hz != 0 && (wv.hz != hz || wv.presented != presented || wv.handover != h) {
			wv.hz, wv.presented, wv.handover = hz, presented, h
			wv.send(map[string]any{"t": "panel", "hz": hz, "presented": presented, "handover": h})
		}
	}
	for key := range c.webOOM.held {
		if !live[key] {
			delete(c.webOOM.held, key)
		}
	}
	for key := range c.webOOM.at {
		if !live[key] {
			delete(c.webOOM.at, key)
		}
	}
	for _, f := range c.webFailed {
		for key := range f.told {
			if _, on := c.wantWeb[key]; !on {
				delete(f.told, key)
			}
		}
	}
	c.webWeights()
	c.reapWebProcs()
}

// webOpenAt adds to the open message m of the web node key, which the last
// frame showed (w), where its page opens (ui.Node's Scroll), unless at its
// top: only for the node's own page, not one the Shell opens in its place
// (webOOMOpen's).
func webOpenAt(m map[string]any, w webWant, key string) map[string]any {
	if m["url"] != w.src {
		return m
	}
	for _, v := range w.app.stack {
		for i := range v.S.Body {
			if n := &v.S.Body[i]; n.Kind == ui.KindWeb && n.Scroll > 0 && webKey(w.app, v, n) == key {
				m["scroll"] = n.Scroll
				return m
			}
		}
	}
	return m
}

// webDark hides every web view as the screen goes dark. No frame is made
// while it is (GUI.Push), so reconcileWeb does not run, and phone-paint
// says a page's frames shown at once with the panel off: a page that
// animates would draw at the panel's rate for nobody. WebKit pauses only
// a hidden page's silent media, so a page's sound plays on. The first
// frame after the screen lights shows those it shows.
func (c *Core) webDark() {
	for _, wv := range c.webviews {
		wv.show(false)
	}
}

// webWeights gives a web process's group the foreground CPU weight only
// while a page of its app is on screen in front: one behind another screen
// or app, or with no page (kept webIdle for a return), has the background
// weight, below the Shell's group, which holds the renderer. While the
// screen is dark the weights stay as they were, as the apps' do: its views
// are hidden (webDark), but a page may be playing sound.
func (c *Core) webWeights() {
	if c.cg == nil || c.screen.dark() {
		return
	}
	for _, p := range c.webprocs {
		front := false
		for _, wv := range c.webviews {
			front = front || wv.proc == p && wv.visible && p.app == c.fg
		}
		if front == p.front || p.ended {
			continue
		}
		p.front = front
		c.cg.weight(webGroup(p.app), front)
		c.log.Printf("web process for %s: cpu.weight %d", p.app.M.ID, map[bool]int{true: cpuFG, false: cpuBG}[front])
	}
}

// webCPU is the CPU time the web process's group has used, -1 unknown.
func (c *Core) webCPU(p *webProc) time.Duration {
	if c.cg == nil {
		return -1
	}
	us := cgKey(c.cg.value(webGroup(p.app), "cpu.stat"), "usage_usec")
	if us <= 0 {
		return -1
	}
	return time.Duration(us) * time.Microsecond
}

// webRefused: the view's size or scale is outside what phone-webview opens
// (the Shell did not ask, or phone-webview said "refused"), so its page
// never draws; the node and the app's web event say why.
func (c *Core) webRefused(wv *webView) {
	c.log.Printf("web view %s: refused at %dx%d, scale %g", wv.key, wv.w, wv.h, wv.scale)
	wv.url, wv.loading = firstNonEmpty(wv.url, wv.src), false
	wv.err = tr.T("The web view cannot draw pages at this screen's size (%d×%d at %g)", wv.w, wv.h, wv.scale)
	c.webEventFor(wv)
	c.postFrame()
}

// webNotOpened tells the app, once per page shown, that its web node's page
// cannot be opened and why (the node itself shows it too).
func (c *Core) webNotOpened(a *App, key, src string) {
	f := c.webFailed[a.M.ID]
	if f == nil {
		return
	}
	if told, ok := f.told[key]; ok && told == src {
		return
	}
	f.told[key] = src
	c.webEvent(a, key, ui.WebState{URL: src, Error: f.why})
}

// reapWebProcs stops the web processes of apps that ended and those
// without views for webIdle.
func (c *Core) reapWebProcs() {
	now := c.now()
	for _, p := range c.webprocs {
		views := false
		for _, wv := range c.webviews {
			views = views || wv.proc == p
		}
		switch {
		case !p.app.running:
			c.stopWebProc(p)
		case views:
			p.idle = time.Time{}
		case p.idle.IsZero():
			p.idle, p.idleCPU = now, c.webCPU(p)
			c.restWeb(p, true)
		case now.Sub(p.idle) >= webIdle:
			if cpu := c.webCPU(p); cpu >= 0 && p.idleCPU >= 0 {
				c.log.Printf("web process for %s: %v without a page, %v of CPU in them", p.app.M.ID, now.Sub(p.idle).Round(time.Second), (cpu - p.idleCPU).Round(time.Millisecond))
			}
			c.stopWebProc(p)
		}
	}
}

// WebProcsStarted counts the web processes started since boot (selftest).
func (c *Core) WebProcsStarted() int { return c.webStarted }

// WebProcsEnded counts the web processes that ended since boot without
// the Shell asking: crashed or killed (selftest).
func (c *Core) WebProcsEnded() int { return c.webEnded }

// WebPainted reports whether every web view on screen shows a painted
// page, not a single colour (a view that fails to render sends blank
// frames). A moved focus is reported after the frame showing it, so after
// a script's wait for the focus line the latest frame has it. The reason
// says why not.
func (c *Core) WebPainted() (bool, string) {
	shown := 0
	for key, wv := range c.webviews {
		if !wv.visible {
			continue
		}
		shown++
		if wv.file == nil || wv.frames == 0 {
			return false, key + " has sent no frame"
		}
		if wv.crashed {
			return false, key + ": its web process ended: " + wv.err
		}
		if b := wv.bufs[wv.buf]; b != nil {
			var first [3]byte
			many := false
			err := media.ReadBuffer(b.file, b.size, func(mem []byte) {
				px := func(x, y int) []byte { return mem[b.offset+y*b.stride+4*x:][:3] }
				copy(first[:], px(0, 0))
				for y := 0; y < wv.h && !many; y++ {
					for x := 0; x < wv.w && !many; x++ {
						many = !bytes.Equal(px(x, y), first[:])
					}
				}
			})
			if err != nil {
				return false, fmt.Sprintf("%s frame %d: its buffer: %v", key, wv.seq, err)
			}
			if !many {
				return false, fmt.Sprintf("%s frame %d is a single colour #%02x%02x%02x", key, wv.seq, first[2], first[1], first[0])
			}
			continue
		}
		if wv.view == nil {
			s, err := media.OpenSurface(wv.file)
			if err != nil {
				return false, err.Error()
			}
			wv.view = s
		}
		f := wv.view.Latest()
		if f == nil || len(f.Pix) < 3 {
			return false, key + " has no complete frame"
		}
		if !varied(f.Pix) {
			return false, fmt.Sprintf("%s frame %d is a single colour #%02x%02x%02x", key, wv.seq, f.Pix[0], f.Pix[1], f.Pix[2])
		}
	}
	if shown == 0 {
		return false, "no web view is on screen"
	}
	return true, ""
}

func varied(rgb []byte) bool {
	for i := 3; i+2 < len(rgb); i += 3 {
		if rgb[i] != rgb[0] || rgb[i+1] != rgb[1] || rgb[i+2] != rgb[2] {
			return true
		}
	}
	return false
}

// webNodeKey routes keys to the focused web node's page: arrows move between
// links, OK activates, back goes back in the page first; in a text field
// the keys type, through the input method. A finger's tap is a tap on the
// page there, never Enter in its field, after the word composed in the
// field has gone to the page (webtap.go). A control of the page's own that
// takes the keys (wv.keys: a map), or a page that does with nothing
// focused (a game), has the arrows and OK first (nav.js), Back as its
// Escape (it lets go of the keys unless it takes that), and the characters
// typed (the page keys too: webPageKey): one it lets by comes back
// (webUnused) for the host app's shortcuts, the system's search (/ never
// goes to the page) and the rest.
// A page that listens for keys but took none yet (wv.listens) has the
// characters first too, and Back is still Back. Link hints on the page
// (wv.hints) have the characters and Back, as Escape (webhints.go).
func (c *Core) webNodeKey(a *App, v *View, n *ui.Node, k Key) bool {
	key := webKey(a, v, n)
	wv := c.webviews[key]
	if wv == nil && k.Name == KeyEnter && c.webOOMReload(key, n.Src) {
		return true
	}
	if wv == nil || wv.proc.ended {
		return false
	}
	wv.hintTyped = time.Time{}
	if k.tap != nil && k.tap.spot != nil && (k.Name == KeyEnter || wv.proc.point) {
		c.commitIME()
		if k.Name == KeyEnter {
			c.webTap(wv, *k.tap.spot)
		} else {
			c.webPoint(wv, k.tap)
		}
		return true
	}
	if wv.edit != "" && c.webEditKey(v, n, wv, k) {
		return true
	}
	switch k.Name {
	case KeyUp, KeyDown, KeyLeft, KeyRight, KeyEnter:
		if k.Name == KeyEnter {
			wv.presses++
		}
		wv.send(map[string]any{"t": "key", "key": map[string]string{KeyUp: "up", KeyDown: "down", KeyLeft: "left", KeyRight: "right", KeyEnter: "enter"}[k.Name]})
		return true
	case KeyEsc, KeyBackspace:
		if k.Name == KeyEsc && c.keypadBack() {
			return true
		}
		if wv.fullscreen {
			wv.send(map[string]any{"t": "back"})
			return true
		}
		if (wv.keys || wv.hints) && !k.Long {
			wv.send(map[string]any{"t": "key", "key": "escape"})
			return true
		}
		if wv.canBack {
			wv.send(map[string]any{"t": "back"})
			return true
		}
	case KeyRunes:
		if !wv.keys && !wv.listens && !wv.hints || k.passed || k.Long || k.Retype || k.Chr > 0 || len(k.Runes) != 1 || k.Runes[0] == '/' {
			return false
		}
		if wv.hints && wv.hintFocus {
			wv.hintTyped = time.Now()
		}
		wv.offer(k, map[string]any{"t": "key", "key": "text", "text": string(k.Runes)})
		return true
	}
	return false
}

// webOffered: the keys a page may have to answer for at once; older ones
// are taken as the page's.
const webOffered = 16

// offer gives the page k in m, to have it back (webUnused) if the page
// lets it by.
func (wv *webView) offer(k Key, m map[string]any) {
	wv.offered = append(wv.offered, k)
	if len(wv.offered) > webOffered {
		wv.offered = wv.offered[1:]
	}
	wv.send(m)
}

// webUnused: the page let by a character (text) or a page key (key, by
// its name) it was given (webNodeKey, webPageKey). It does what it does
// beside a page that takes no keys, if that page is still the focus of
// the screen in front. phone-webview answers in order, so the keys sent
// before it were the page's.
func (c *Core) webUnused(wv *webView, text, key string) {
	i := slices.IndexFunc(wv.offered, func(k Key) bool {
		if key != "" {
			return webPageKeyNames[k.Name] == key
		}
		return k.Name == KeyRunes && string(k.Runes) == text
	})
	if i < 0 {
		return
	}
	k := wv.offered[i]
	wv.offered = slices.Delete(wv.offered, 0, i+1)
	a := c.current()
	v := a.top()
	if len(c.overlays) > 0 || v == nil || a.stale {
		return
	}
	if n := v.focused(); n == nil || n.Kind != ui.KindWeb || webKey(a, v, n) != wv.key {
		return
	}
	k.passed = true
	c.Key(k)
}

// webEditKey types into the page's focused text field. The field's text
// is mirrored in the view's inputs, where the input method composes as in
// the shell's own input nodes, and Backspace held deletes a word as there;
// every change is set on the page.
func (c *Core) webEditKey(v *View, n *ui.Node, wv *webView, k Key) bool {
	v.inputs[n.ID] = wv.value
	defer c.webPushValue(v, n)
	if !webDirect[wv.edit] && c.imeKey(k) {
		return true
	}
	switch k.Name {
	case KeyRunes:
		v.inputs[n.ID] += string(k.Runes)
		return true
	case KeyBackspace:
		r := []rune(v.inputs[n.ID])
		cut := charBefore(v.inputs[n.ID], len(r))
		if k.Long {
			cut = wordStart(r, len(r))
		}
		v.inputs[n.ID] = string(r[:cut])
		return true
	case KeyEnter:
		wv.presses++
		wv.send(map[string]any{"t": "submit"})
		return true
	}
	return false
}

// webPushValue sets the mirrored text on the page if it changed.
func (c *Core) webPushValue(v *View, n *ui.Node) {
	wv := c.webviews[webKey(c.current(), v, n)]
	if wv == nil || wv.edit == "" || v.inputs[n.ID] == wv.value {
		return
	}
	wv.value = v.inputs[n.ID]
	wv.values++
	wv.send(map[string]any{"t": "value", "value": wv.value, "seq": wv.values})
}

// webFieldLogs is how many changes of its page's text field a view logs: a
// page moving its focus in a loop does not fill the log.
const webFieldLogs = 64

// logWebField: the text field with the page's focus is now of kind edit
// ("" none).
func (c *Core) logWebField(wv *webView, edit string) {
	wv.fieldLogs++
	switch {
	case wv.fieldLogs > webFieldLogs+1:
	case wv.fieldLogs > webFieldLogs:
		c.log.Printf("web view %s: %d changes of the page's text field logged, no more", wv.key, webFieldLogs)
	case edit != "":
		c.log.Printf("web view %s: a text field (%q) has the page's focus", wv.key, edit)
	default:
		c.log.Printf("web view %s: no text field has the page's focus", wv.key)
	}
}

// webOwnLogs is how many of the page's own changes to its text field a
// view logs: a page changing it every frame does not fill the log.
const webOwnLogs = 16

// logWebOwn: the page changed the text of its field itself, the Shell
// taking it, or not, the Shell's text number pending (not 0) being on its
// way. The text is not logged: it is the user's.
func (c *Core) logWebOwn(wv *webView, pending uint32) {
	wv.ownLogs++
	switch {
	case wv.ownLogs > webOwnLogs+1:
	case wv.ownLogs > webOwnLogs:
		c.log.Printf("web view %s: %d of the page's own changes to its text field logged, no more", wv.key, webOwnLogs)
	case pending == 0:
		c.log.Printf("web view %s: the page changed its text field's text itself; the Shell follows", wv.key)
	default:
		c.log.Printf("web view %s: the page changed its text field's text itself while the Shell's text %d was on its way, which wins", wv.key, pending)
	}
}

// webField is the page text field the input method may compose into: the
// focused web node's, unless it takes no input method.
func (c *Core) webField(v *View, n *ui.Node) (*webView, bool) {
	wv := c.webviews[webKey(c.current(), v, n)]
	if wv == nil || wv.edit == "" || webDirect[wv.edit] {
		return nil, false
	}
	return wv, true
}

// drawWeb is a web node in the text renderer: what the page is and where
// the focus is (the page itself needs the pixel renderer).
func (c *Core) drawWeb(a *App, v *View, n *ui.Node, W int, focused bool) *cv.Canvas {
	wv := c.webviews[webKey(a, v, n)]
	title, addr, focus, note, field := "", n.Src, "", "", ""
	switch {
	case wv != nil:
		title, focus = wv.title, wv.focus
		if wv.url != "" {
			addr = wv.url
		}
		if wv.loading || wv.frames == 0 || wv.crashed {
			note = tr.T("Loading…")
		}
		if wv.err != "" {
			note = wv.err
		}
		if wv.edit != "" {
			val := wv.value
			if wv.edit == "password" {
				val = strings.Repeat("•", charCount(val))
			}
			if c.imeComposing(v, n) {
				val += "[" + c.ime.Preedit() + "]"
			}
			field = tr.T("Input: %s", val+"▏")
		}
	case c.webFailed[a.M.ID] != nil:
		note = c.webFailed[a.M.ID].why
	case c.webOOMHeld(webKey(a, v, n), n.Src):
		note = c.webOOMHeldWhy(webKey(a, v, n), n.Src)
	case c.HasWebView():
		note = tr.T("Opening…")
	default:
		note = tr.T("This device has no web view (it needs the pixel UI); reading mode works")
	}
	lines := []string{tr.T("Web page · %s", firstNonEmpty(title, tr.T("(untitled)"))), addr}
	if focus != "" {
		lines = append(lines, tr.T("Focus: %s", focus))
	}
	if field != "" {
		lines = append(lines, field)
	}
	if note != "" {
		lines = append(lines, note)
	}
	if focused {
		switch {
		case wv != nil && wv.fullscreen:
			lines = append(lines, tr.T("Full screen · Back ends it"))
		case field != "":
			lines = append(lines, tr.T("Type text · OK submit · ↑↓ leave the field"))
		case wv != nil && wv.hints && wv.hintFocus:
			lines = append(lines, tr.T("Type a label to move the focus there · Back hide the labels"))
		case wv != nil && wv.hints:
			lines = append(lines, tr.T("Type a label to open it · Back hide the labels"))
		case wv != nil && wv.keys:
			lines = append(lines, tr.T("The page takes the keys · Back lets go of them"))
		case wv != nil && wv.freed:
			lines = append(lines, tr.T("OK gives the page the keys · ↑↓←→ move between links · Back go back"))
		default:
			lines = append(lines, tr.T("↑↓←→ move between links · OK open · Back go back"))
		}
	}
	b := cv.New(W, len(lines), stBase)
	for i, l := range lines {
		s := st(colFG, colBG)
		if i > 0 {
			s = st(colDim, colBG)
		}
		if i == 0 && focused {
			s = bold(st(colAccent, colBG))
		}
		b.Text(1, i, cv.Truncate(l, W-2), s, W-2)
	}
	return b
}
