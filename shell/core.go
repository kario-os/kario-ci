// Package shell is the system shell: it launches app processes, renders their
// phone.Ui screens, owns focus, keys, menus, the back stack, notifications and
// every system dialog, and brokers capability requests to system services.
//
// Concurrency: all state is owned by the loop goroutine. Everything else
// (app sockets, service calls, media frames, timers) posts closures to it.
package shell

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/contacts"
	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

type Config struct {
	W, H      int
	Keypad    string // "qwerty" (full keyboard) or "t9" (9-key pad)
	AppsDir   string
	AppBinDir string
	RunDir    string
	StateDir  string
	Log       io.Writer
	// SKU is the hardware variant (sku.go); zero on a developer machine.
	SKU SKU
	// UpdateURL is the update server (latest.json and bundles, update.go);
	// UpdateKey, if set, the file with the Ed25519 public key its
	// latest.json must be signed with (base64).
	UpdateURL string
	UpdateKey string
	// AccountURL is the Kario account server (its CardDAV, accounts.go);
	// "" for a product without Kario accounts. FamilyKey, if set, the file
	// with the Ed25519 public key (base64) its minor mode policies must be
	// signed with (family.go).
	AccountURL string
	FamilyKey  string
	// FreezeAfter is how long a background app may keep running before it is
	// suspended; 0 means the default, negative never.
	FreezeAfter time.Duration
	// AppEnv is added to every app's environment: endpoints of the
	// simulated app clouds (PHONE_CHAT_SERVER for the chat app's server).
	AppEnv []string
	// ExtraAppsDirs are scanned for manifests too (the compatibility
	// probe, installed only for phone-shell --cts).
	ExtraAppsDirs []string
	// DevApp is the developer's app directory and DevRunner the program
	// that runs it (devapp.go, kario run).
	DevApp    string
	DevRunner []string
	// DevKeysDir is where the image's SSH servers read the keys of the
	// computers allowed to log in to the developer account (dropbear's -D,
	// devkeys.go); "" means StateDir's, which it is on a phone.
	DevKeysDir string
	// ANRAfter is how long the foreground app may take to answer a ping
	// before the system offers to close it; 0 means the default.
	ANRAfter time.Duration
	// FDStore keeps app connections in systemd's fd store, so apps outlive
	// a crashed Shell and the restarted one takes them over.
	FDStore bool
	// DemoContacts: a new contacts store starts with the demo contacts
	// (the selftest, on a phone too); a developer machine's always does.
	DemoContacts bool
	// PersistDir is what a factory reset leaves (reset.go, antitheft.go):
	// its request and the anti-theft lock's record. On a phone
	// /var/lib/slots: the state partition, or slots/ on the data partition
	// where the board has none, which a repair can lose (persistLost); ""
	// where there is none, and no reset.
	PersistDir string
	// Reboot restarts the phone, whose next boot erases the data a reset
	// asked to (package wipe): phone-shell's own on a developer machine;
	// nil on a phone, which restarts through systemd.
	Reboot func()
	// DataKernel is fscrypt's ioctls as the move into encryption asks
	// them (datacrypt.go); nil is the kernel's.
	DataKernel datacrypt.Kernel
	// Setup: a new data partition starts the setup wizard where the
	// product's profile asks for it (setup.go); false while a script runs.
	Setup bool
}

type Manifest struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Icon        string   `json:"icon"`
	Desc        string   `json:"description"`
	Exec        string   `json:"exec"`
	Args        []string `json:"args"`
	Runtime     string   `json:"runtime,omitempty"` // "js": kario-jsrt runs the module Main (jsapp.go)
	Main        string   `json:"main,omitempty"`
	Native      []string `json:"native,omitempty"` // the module's native libraries (jsrt.Check)
	Permissions []string `json:"permissions"`
	// Purposes say why the app needs each runtime permission it declares:
	// the system's dialog shows it, and installing an app without one
	// for each fails (the store's review reads them too).
	Purposes map[string]string `json:"purposes,omitempty"`
	// Privacy is the app's privacy label (33-app-guidelines.md §3), shown
	// on its page in Settings › Apps.
	Privacy    *ui.Privacy `json:"privacy,omitempty"`
	Background []string    `json:"background"` // background modes, e.g. "voip"
	// Granted pre-grants runtime permissions. Honoured only for apps in the
	// system image (AppsDir); the store installer refuses the field.
	Granted  []string `json:"granted"`
	Requires []string `json:"requires"`
	// Order places an app of the system image among the apps, lower
	// first; an installed app's counts for nothing (placeApp).
	Order int `json:"order"`
	// IconImage is a PNG in the app directory (at most 256x256), drawn by
	// the pixel renderer; Icon stays the text renderer's glyph.
	IconImage string `json:"icon_image"`
	// Share lists what the app accepts from the share sheet: "text", "image".
	Share []string `json:"share"`
	// Intents are the actions the app performs for others (intent.go).
	Intents []IntentDecl `json:"intents,omitempty"`
	// Links are the links the app opens once the user chose it (links.go).
	Links []string `json:"links,omitempty"`
	// Settings are shown and kept by the system (Settings › App settings);
	// Widget lets the app keep one line on the standby screen.
	Settings []ui.AppSetting `json:"settings"`
	Widget   bool            `json:"widget"`
	// NotifyActions go on the notifications the system shows for the app's
	// pushes (title and body): a quick reply, say. Notifications the app
	// posts itself carry their own.
	NotifyActions []ui.Action `json:"notify_actions"`
	// Commands are entry points the app contributes to the command palette:
	// each opens the app with its deep link.
	Commands []AppCommand `json:"commands"`
	Version  string       `json:"version"`
	// Paid: sold in the store; installed, it runs with the account's
	// licence (storepay.go).
	Paid bool `json:"paid,omitempty"`
	// MinPlatform is the lowest ui.PlatformLevel the app runs on.
	MinPlatform int `json:"min_platform,omitempty"`
	// Capabilities are the capability versions the app cannot work
	// without ("media.list@2"); the broker does not limit it to them.
	Capabilities []string `json:"capabilities,omitempty"`
	// Folder puts the app in a folder of the main menu ("tools", "apps")
	// instead of on it; apps from the store go in "apps" by default.
	Folder string `json:"folder"`
	// Backup puts the app's data directory into a backup of the phone
	// (docs/44 §6): what is in it must be of use on another phone.
	Backup bool `json:"backup,omitempty"`
	// NFC lists the contactless cards the app answers readers as (nfc.go).
	NFC []ui.NFCCard `json:"nfc,omitempty"`
	// SEAIDs are the applets in the secure element the app may reach (se.go).
	SEAIDs []string `json:"se_aids,omitempty"`
	// Lang is the language of the text above (default zh-Hans), Locales
	// the same text in other languages; the fields above show the
	// device's language (localize), base keeps the manifest's own.
	Lang    string                  `json:"lang,omitempty"`
	Locales map[string]i18n.AppText `json:"locales,omitempty"`
	base    *Manifest
	dir     string
	// installed: from a package (install.go), not the system image.
	installed bool
}

type AppCommand = ui.AppCommand

// IconPath is the absolute path of the app's icon image, or "" without one.
func (m *Manifest) IconPath() string {
	if m.IconImage == "" || m.dir == "" {
		return ""
	}
	p := filepath.Join(m.dir, filepath.Base(m.IconImage))
	if st, err := os.Stat(p); err != nil || !st.Mode().IsRegular() || st.Size() > 512<<10 {
		return ""
	}
	return p
}

func (m *Manifest) Has(perm string) bool {
	if m.installed && systemOnly[perm] {
		return false
	}
	for _, p := range m.Permissions {
		if p == perm {
			return true
		}
	}
	return false
}

type View struct {
	S ui.Screen
	// serial tells this page from any other, as its address does not: a
	// page gone may leave its address to the next (fieldOwner).
	serial   uint64
	focus    string
	focusIdx int
	scroll   int
	ensure   bool
	stick    bool
	inputs   map[string]string
	appVals  map[string]string
	links    map[string][]docLink
	geom     map[int][2]int
	bodyH    int
	// The last frame's screen, focus index and node count, matched against
	// the renderer's reported layout; pixel/pfrac: a tall focused node is
	// being stepped through by pixel geometry (frame scroll.frac); ppos:
	// the same of a page where nothing takes the focus, which the text
	// layout shows whole (frame scroll.pos).
	frameScreen string
	frameFocus  int
	frameNodes  int
	// frameIDs: the node behind each of the frame's body nodes (a grid's,
	// one per tile), for a pointer's click (Tap); frameBody: its index in
	// the body (a grid's first tile's).
	frameIDs  [][]string
	frameBody []int
	pixel     bool
	pfrac     float64
	ppos      float64
	// dragged: a finger scrolled the body to dragOff (touch.go), until a
	// key; slide: the app put the page in for the one before at ← (-1) or
	// → (1), which slides in (motion.go).
	dragged bool
	dragOff float64
	slide   int
	// anchors: what stays in place as the page is updated (anchor.go).
	anchors anchors
	// edits: each text field's caret, selection and undo (textedit.go).
	edits map[string]*fieldEdit
	// dateEdit: the part of a date or time field being edited (datefield.go).
	dateEdit *dateEdit
	// pan: how far ← → moved the page's diagrams too wide for the screen,
	// in columns; docCols: the pixel frame's document width (docpan.go).
	pan, docCols int
}

type App struct {
	M       *Manifest
	started time.Time
	proc    *os.Process
	// adopted: taken over from a previous Shell, so not this one's child.
	adopted bool
	conn    *wire.Conn
	stack   []*View
	ready   bool
	running bool
	system  bool
	arg     string
	out     chan outbound
	frozen  bool
	// clock: the clock offset the app knows (EnvClockOffset, EventClock).
	clock time.Duration
	// focusLost: the app was told a dialog or the screen off took its keys.
	focusLost bool
	bgSince   time.Time
	// bgWhy: what moved bgSince on from when the app left the screen (a
	// wake, its job's end), for the freeze line; empty when nothing did.
	bgWhy string
	// ending: the low-memory killer has ended it; the exit is on its way.
	ending bool
	// killed: the system ended it (not a crash, crash.go).
	killed bool
	// memEnd: the process the system's memory ended and why, the
	// low-memory killer's reason or the kernel's OOM killer (EndedForMemory).
	memEnd struct {
		proc *os.Process
		why  string
	}
	// alerts: when its notifications last alerted (rate limit).
	alerts []time.Time
	// rings: when its calls last rang (mayRing).
	rings []time.Time
	// overLimit: a screen of it was cut (logged once).
	overLimit bool
	// verified: an installed app's files passed the check this boot.
	verified bool
	// ping: the responsiveness probe in flight (anr.go), when the clock
	// last looked at it, and the app's wait for a CPU since.
	ping struct {
		seq           int
		sent, checked time.Time
		cpu           cpuWait
	}
	// waiting counts its capability requests the system has not answered
	// yet (a consent dialog, the trusted confirmation): not an ANR.
	waiting int
	// heldUntil: the Shell reads none of its messages before then (unix
	// nanoseconds), resting for the loop's time its last ones took
	// (guard.go); not an ANR either.
	heldUntil atomic.Int64
	// debugging: the computer's debugger has it (devlink.go), so it may sit
	// paused; debugFile is the debugger socket its next process gets,
	// attachPort where an attaching debugger's goes to the running one.
	debugging  bool
	debugFile  *os.File
	attachPort *os.File
	// Push events waiting for the app to be ready or back in the foreground,
	// and recent background wakes (see push.go).
	pushQ     []ui.Msg
	pushWakes []time.Time
	// wakeAfter: the wake budget of those that came while it was ending,
	// for its next process (endapp.go).
	wakeAfter time.Duration
	// startWake: the wake those that came while it was starting owe it
	// once it is ready (push.go).
	startWake startWake
	// voip: the deadline to report a call after a VoIP push, and the
	// recent misses (push.go).
	voipDue     time.Time
	voipStrikes []time.Time
	// normalDue: when held normal-priority pushes get a wake of their own.
	normalDue time.Time
	// saved: the state the app last handed over (ui.MsgState); tomb: what
	// is kept after the low-memory killer ended it; startData: the state a
	// new process starts with; stale: the stack is the old process's pages,
	// only shown; revive: those pages by screen ID (tomb.go).
	saved     json.RawMessage
	tomb      *tombstone
	startData json.RawMessage
	stale     bool
	revive    map[string]*View
	// heldKeys: pressed before the app had a live page (starting, or its
	// old pages only showing); replayed once its pages settle (tomb.go).
	heldKeys []Key
	keysGen  int
	// input: keys held until the app has handled the action before them
	// (input.go).
	input inputBarrier
	// late: its last action until its screen answers (late.go).
	late lateWatch
	// relaunch: ended on the screen (a language change, or opened again
	// while it was being ended), it starts again at once with relaunchArg
	// (language.go); relaunchLang: for a language change; relaunchWait:
	// the wait for its state.
	relaunch     bool
	relaunchArg  string
	relaunchLang bool
	relaunchWait relaunchWait
	// lang: the language its process started in; langLate: a language
	// change found it with a call under way and left it in that one until
	// the call is over (langCatchUp).
	lang     string
	langLate bool
	// answered: its call was answered on the incoming-call screen and it
	// has asked for no call since; callStarts: its ui.CapCallStart requests
	// phone-mediad has not answered yet (callUnderWay).
	answered   bool
	callStarts int
	// exited: when its last process exited and how (appExited); spawnFailed:
	// when its last start failed and why (spawn). A failed selftest reports
	// them for an app in front without a page.
	exited, spawnFailed time.Time
	exitedHow, spawnErr string
	// guard: this run against the limits (guard.go); full runs when the
	// queue to the app is full.
	guard appGuard
	full  func()
	// proto: the older major this run speaks, nil for the Shell's own
	// (protover.go).
	proto *protoVersion
	// cameFrom: the app in front before it last came to the front (nil:
	// the system's screens), where ui.ActionHide goes back to.
	cameFrom *App
	// oom: its oom_score_adj; oomKillsAt: the kernel's OOM kills when it
	// started (oomscore.go).
	oom        oomSet
	oomKillsAt int64
	// reqFile: the file the app sent with the request being handled
	// (readApp): image.put's picture, video.open's own video; closed
	// after it unless taken.
	reqFile *os.File
	// images: the pictures this run put (appimage.go).
	images imageTable
	// view: what this run was told of its nodes on the screen (appview.go).
	view viewWatch
}

func (a *App) top() *View {
	if len(a.stack) == 0 {
		return nil
	}
	return a.stack[len(a.stack)-1]
}

type outbound struct {
	m ui.Msg
	// raw: m in the older major the app speaks, sent instead (protover.go).
	raw   json.RawMessage
	files []*os.File
	// end: no message; the end of what the Shell sends (endapp.go).
	end bool
}

// send queues a message without blocking the loop; order is preserved.
func (a *App) send(m ui.Msg) { a.sendFiles(m, nil) }

// sendFiles also hands open files to the app; the shell's copies are closed
// once sent (or dropped).
func (a *App) sendFiles(m ui.Msg, files []*os.File) {
	m.FDs = len(files)
	traceOut(a, m)
	if a.out == nil || !a.running {
		closeFiles(files)
		return
	}
	select {
	case a.out <- outbound{m: m, raw: a.proto.form(m), files: files}:
	default:
		closeFiles(files)
		if a.full != nil {
			a.full()
		}
	}
}

func closeFiles(files []*os.File) {
	for _, f := range files {
		f.Close()
	}
}

type Core struct {
	cfg  Config
	log  *log.Logger
	apps []*App
	sys  *App
	fg   *App
	mru  []*App

	// imageApps: every app id loadManifests read, those it left out too;
	// goneApps: the apps an uninstall cut short left (install.go).
	imageApps, goneApps []string

	crashes     []CrashRecord
	crashWrites crashWriter
	reports     reportStore

	lowMem struct {
		checked, killed, idle     time.Time
		simulate, count, webCount int
		simLevel                  memLevel
		// pressed: the pressure trigger fired since the last check;
		// kernelKills: apps the kernel's OOM killer ended for the system's
		// memory (oomscore.go); sample: the memory stall at the last check.
		pressed     bool
		kernelKills int
		sample      memSample
		// simOnly: only the simulated readings count, memory enough
		// otherwise (SimulatedMemoryOnly).
		simOnly bool
		last    lastStep
		stuck   stuckWatch
	}
	storage storageState
	// ends: how the last end the Shell asked of each app went (endapp.go).
	ends map[string]*endRecord
	// pkgs: the installs and uninstalls (install.go).
	pkgs pkgOps

	// dev: the developer link (devlink.go); jsc: store apps' bytecode
	// (jscache.go); helpers: the helper processes running (shutdown.go).
	dev     devLink
	jsc     jsCache
	helpers helperSet

	shutdownMu sync.Mutex
	// protos: the protocol's majors spoken, nil for protoVersions (tests);
	// frames the same of the renderer protocol's (frameVersions).
	protos []protoVersion
	frames []frameVersion

	overlays []overlay
	// overlayShown: when each overlay came up, a decision dialog's when it
	// was last uncovered (input.go); holdScale
	// stretches inputHoldMax and langSaveWait where everything runs slower
	// (a script under emulation).
	overlayShown map[overlay]time.Time
	holdScale    int
	// overlaySerial tells each overlay up from any other, as its address
	// does not: an overlay gone may leave its address to the next
	// (readOverlay).
	overlaySerial map[overlay]uint64
	// dialogScroll: how far the top dialog's body is scrolled where it
	// does not show whole (dialogscroll.go).
	dialogScroll dialogScroll
	// late: pages pushed only once a capability answered (late.go).
	late lateLog
	// fnMode, shiftMode: the renderer's Fn and Shift keys are tapped
	// ("once") or locked (fnlayer.go); capsOff: Shift was tapped where a
	// capital was due, so the next letter is small (imebar.go).
	fnMode, shiftMode string
	capsOff           bool
	banner            *banner
	// screen: the panel's power and the notification light (screen.go);
	// usb: the cable to a computer (usb.go); gui: the renderer in use.
	screen screenState
	usb    usbState
	cpu    cpuStats
	sleep  sleepState
	// standby: the standby phase (standbyphase.go); accel: the
	// accelerometer (accel.go).
	standby phaseState
	accel   accelState
	// outer, lid: a flip's outer display and lid (outer.go, lid.go).
	outer outerState
	lid   lidState
	// sos: the power key's SOS (sos.go).
	sos sosState
	// focusApp: the app updateFocus last spoke to.
	focusApp *App
	// powerKey: the board has its own power key (the end key is not it).
	powerKey bool
	inputs   inputDevices
	keypad   softKeypad
	gui      *GUI
	// touch: the finger the renderer's touchscreen follows (touch.go);
	// callTouch: what a touch may do in a call (calltouch.go); drag: the
	// drags the renderer follows itself (drag.go).
	touch     touchState
	callTouch callTouchState
	drag      dragState
	// side: the page an action of ← or → went from (motion.go); backs
	// counts Back's steps, which the next frame slides as a pop, and homes
	// the swipes home (homeSwipe); switching: the recent apps as the
	// swipes along the bottom edge go through them (switchApp); launched:
	// what an app was last opened from, its page grows out of (motion.go).
	side      sideTurn
	backs     uint64
	homes     uint64
	switching appSwitch
	launched  launchOrigin
	// OnInput hears of keyboards, mice and touchscreens plugged in or out
	// (the frontend reports them on the console).
	OnInput func(kind, name string, added bool)
	toast   *banner
	// toastNext is the toast that waits for a held one to end; videoSaid
	// the last notice of a page's video, which keys take away (webseek.go).
	toastNext string
	videoSaid string
	// onToast hears of every toast shown (the script runner's waits);
	// onAudio of every stream state phone-audiod reports (its audio step).
	onToast func(string)
	onAudio func(audio.Stream)
	notifs  []*notif
	calls   map[string]*callInfo

	broker  *broker
	reply   *replyState // a quick reply being typed (sys.reply)
	subs    map[string]*media.Sub
	want    map[string]bool
	wantGUI map[string]bool // media surfaces the pixel renderer shows
	// surfs: streams in shared memory for a renderer with "shm" (pixels
	// go from mediad to the renderer); frameSurfs: those the last frame
	// shows, whose fds the renderer must have.
	surfs      map[string]*media.SurfaceSub
	frameSurfs map[string]bool
	// webprocs: each app's web process (webview.go); webviews: the pages of
	// web nodes in apps' screens; wantWeb: those the last frame showed;
	// webCrashes: when an app's ended without the Shell asking (webProcFor);
	// webFailed: apps whose web process could not start, and why; phoneMB:
	// the phone's memory the browser goes by (phone-memory), 0 its own.
	webprocs   map[string]*webProc
	webviews   map[string]*webView
	wantWeb    map[string]webWant
	webCrashes map[string][]time.Time
	webFailed  map[string]*webFail
	webNextID  int
	webStarted int
	webEnded   int
	webOOM     webOOMState
	phoneMB    int
	update     updater
	Frames     int
	docCache   map[string]*docResult
	ime        *imeClient
	imeOwner   string
	imeSaved   ime.Mode

	ev       chan func()
	pending  atomic.Bool
	quit     bool
	stopping atomic.Bool
	readOnly atomic.Bool // the state directory's file system is mounted read-only (readonly.go)
	lostSaid bool        // tellLost has run (readonly.go)
	loop     loopWatch   // the loop's watchdog (loopwatch.go)
	wakes    wakeMeter   // waking with the screen off (wakes.go)

	tel        *telStatus            // nil: no telephony service
	telShown   bool                  // a frame's status bar has shown signal bars (noteSignal)
	prompt     *webPromptState       // a page's prompt() on the system screen
	wallpapers map[string]*wallpaper // the standby pictures cut to the screen
	// thumbSurfs: photo thumbnails in shared memory for the renderer
	// (thumbs.go), those the last frame showed; thumbs makes and keeps
	// them, thumbGrid is the grid it makes them ahead in; photos decodes
	// the photos frames show off the loop (photodecode.go).
	thumbSurfs  map[string]*media.Surface
	thumbs      thumbLoader
	thumbGrid   thumbAhead
	photos      photoDecoder
	players     map[string]*videoPlayer // video.open, by mediad's player id
	probing     videoProbes             // the videos' probes waiting for mediad and out (probeVideo)
	simSeen     string                  // SIM state the PIN screen last followed
	simLater    bool                    // the user put the PIN screen off
	cells       map[string]ui.TelCall   // cellular calls in progress
	cellEnds    []string                // "<id> <reason>" of the last calls ended, for the selftest's tel ended
	ownDials    []*ownDial              // the dialer's dials telephonyd has not answered yet (cellcall.go)
	cutCells    map[string]bool         // calls of dials hung up before telephonyd answered them
	endingCells map[string]bool         // calls telephonyd was asked to hang up and has not said ended (cellcall.go)
	endedPage   uint64                  // the serial of the dialer's call page up as a call ended (cellcall.go)
	addressBook *contacts.Store         // contacts.go
	contactsSh  contactsShell           // contacts.go
	alarms      *alarmStore
	sched       *schedStore   // scheduled notifications (schedule.go)
	clockSkew   time.Duration // selftest: pretend time passed
	snapping    *snapView     // selftest: a snapshot to compare is drawn (snapcmp.go)
	testCA      *fetchTrust   // selftest: the CA bundle one app's sandbox binds over the system's (fetch_headless.go)
	webNames    *webNames     // selftest: the chat server's port on the browser's web view's own loopback (webnames_headless.go)
	audioUp     bool
	keylock     bool
	lock        lockState // the PIN, the fingerprints and what the lock hides (lock.go)
	loc         locShell  // the location receiver and who uses it (location.go)
	// speed: the status bar's network speed (netspeed.go).
	speed      netSpeed
	jobs       []*job
	jobsW      reportWriter // writes them off the loop, in order (jobs.go)
	fdstore    bool
	fds        fdStore // what is in systemd's fd store (handoff.go)
	jobBatches int
	// idleWidget is the widget marked on the standby screen (1-based, 0 none).
	idleWidget int
	files      *fileStore
	traffic    *traffic
	prefs      appPrefs
	// lastPushAt is the last push delivery: the radio is up for a while.
	lastPushAt    time.Time
	powerOverride *Power
	supply        supplyState // the battery's last reading (power.go)
	clip          clipboard
	unlockArm     time.Time
	emergency     string          // digits typed on the locked keypad (emergency calls)
	silenced      map[string]bool // ringtones a volume key silenced (volume.go)
	soundSwitch   soundSwitch     // the hardware sound switch's position (soundmode.go)
	vibrations    int
	a11y          a11yState
	bumps         bumpState // the end of a list (motion.go)
	lastPulse     time.Time
	lastKey       time.Time
	settings      sysSettings
	settingsW     reportWriter // writes the settings nobody waits for off the loop, in order (settings.go)
	settingsThen  *[]func()    // while settingsSet changes the settings: what applies the change once written (whenKept)
	started       time.Time
	media         *mediaStore
	// screenDev is the pixel display (zero without a pixel renderer); grid
	// layouts that depend on its shape read it.
	screenDev  Device
	renderer   *RendererInfo // the pixel renderer's handshake, nil without one
	gpu        gpuGuard      // when it keeps off the GPU path (gpuguard.go)
	layout     *Layout       // the geometry it reported for its last frame
	profile    *Profile      // the composition layers (profile.go)
	cg         *cgroups      // per-app cgroups, nil when the shell has no delegated group
	pushUp     bool
	pushNet    pushNetState // the network pushd was told (push.go)
	pushSealed map[string]int
	pushSeen   map[string]int64          // push ids by when they expire at the gateway, unix ms (pushRemember)
	pushSeenAt int                       // how many pushSeen holds when the expired go next
	keep       keepState                 // apps' own long connections (keepalive.go)
	intents    map[string]*pendingIntent // requests to other apps (intent.go)
	use        *appUse                   // when installed apps were last opened (unused.go)
	useW       reportWriter              // writes it off the loop, in order
	unusedAt   time.Time
	wifi       wifiRadio // nil without Wi-Fi (radios.go)
	bt         btRadio
	wifiOrder  inOrder // the Wi-Fi and Bluetooth changes apps ask for, in order (radios.go)
	btOrder    inOrder
	radios     radioShell              // airplane mode, mobile data, Bluetooth file transfer (airplane.go, btobex.go)
	vpn        vpnShell                // WireGuard profiles and the tunnel up (vpn.go)
	accounts   accountsShell           // the contacts account and its sync (accounts.go)
	setup      setupState              // the setup wizard of a new phone (setup.go)
	hotspot    hotspotShell            // the personal hotspot (hotspot.go)
	sw         switchShell             // moving from an old phone (switch.go)
	bk         backupShell             // backing up and restoring (backuprun.go)
	calUndo    calendarUndos           // undos the calendar app has not said are on disk (calendar.go)
	cgOff      string                  // why there are no per-app cgroups
	kernel     kernelReport            // what the kernel lacks (kernel.go)
	streams    map[string]audio.Stream // audiod streams, from its events
	outputs    outputsView             // audiod's outputs (audioout.go)
	callVol    callVolShell            // the call volume (volume.go)
	volumeW    reportWriter            // the volumes and channels on their way to audiod, in order (volume.go)
	controlW   reportWriter            // the streams' controls (the Shell's, the apps' audio.control), the apps' plays, opens and routes, the Shell's route and the output picks on their way to audiod, in order (audio.go)
	audiod     audiodRuns              // which audiod the streams are of (audio.go)
	mediaAsked map[string]mediaAsk     // what a pause or resume asked of a stream that audiod has not answered yet (volume.go)
	sysWant    map[string]bool         // system sounds by key
	sysStream  map[string]string
	notifySeq  int
	booted     time.Time // boot animation until bootDuration later
	bootHeld   bool      // selftest: a compared snapshot shows the animation however late (Runner.holdBoot)
	locale     localeState
	nfc        nfcShell // phone-nfcd and the card pack (nfc.go, cards.go)
	sms        smsShell // phone-smsd and emergency alerts (messaging.go)
	// stime: screen time (screentime.go); parental: minor mode (minor.go).
	stime    stShell
	parental minorShell
	// reset: a factory reset under way (reset.go); theft: the anti-theft
	// lock (antitheft.go).
	reset resetShell
	theft theftShell
	// buy: paid apps and in-app purchases (storepay.go).
	buy buyShell
	// oem: "Allow OEM unlocking" (oemunlock.go).
	oem oemUnlock
	// factory: factory mode (factory.go), nil outside it.
	factory *factoryMode
	// display: phone-displayd and the refresh rate (display.go).
	display displayShell
	// boost: the CPU's floor on input and motion (boost.go).
	boost boostShell
	// saver: the battery saver (saver.go).
	saver saverState
	// thermal: the phone's thermal level (thermal.go).
	thermal thermalShell
	// battery: the low and the empty battery (lowbattery.go).
	battery batteryState
	// torch: the camera's flash LED as a torch (torch.go).
	torch torchState
	// cred: the credential class until it opens (credential.go).
	cred credShell
	// restartNote: what the Shell says once it is up after systemd
	// restarted it, "" for nothing (restartnote.go).
	restartNote string
	// front: the app the user is in, kept for the next Shell and brought
	// back after a take-over (frontback.go).
	front frontState
}

type banner struct {
	title, body string
	until       time.Time
	held        bool   // a toast the next ones wait behind until it ends (holdToast)
	of          *notif // the notification shown, which it goes with (bannerUp)
}

type notif struct {
	app *App
	n   ui.Notification
	at  time.Time
	// seen: the user has had it in front of them (screen.go).
	seen bool
	// arg: the deep link the app opens with from it (scheduled ones).
	arg string
	// ongoing: a state that goes on, not news: it counts in no badge
	// (notice.go).
	ongoing bool
	// about: of a system notice about an app (a missed call of its,
	// missedCall; its use of the battery, checkBackgroundCPU), that app.
	about *App
}

// of is the app n counts as in the centre (trimNotifs, alertBudget,
// clearNotifs): its own, or for a system notice about an app that app, so
// that what apps do neither pushes out the system's own notices nor spends
// the system's alerts.
func (n *notif) of() *App {
	if n.about != nil {
		return n.about
	}
	return n.app
}

func New(cfg Config) (*Core, error) {
	if cfg.Log == nil {
		cfg.Log = io.Discard
	}
	if err := cfg.absDirs(); err != nil {
		return nil, err
	}
	c := &Core{
		cfg:        cfg,
		log:        log.New(cfg.Log, "shell: ", log.Ltime|log.Lmicroseconds),
		fdstore:    cfg.FDStore,
		calls:      map[string]*callInfo{},
		subs:       map[string]*media.Sub{},
		surfs:      map[string]*media.SurfaceSub{},
		webprocs:   map[string]*webProc{},
		webviews:   map[string]*webView{},
		wantWeb:    map[string]webWant{},
		thumbSurfs: map[string]*media.Surface{},
		thumbs:     thumbLoader{budget: thumbBudget()},
		players:    map[string]*videoPlayer{},
		webCrashes: map[string][]time.Time{},
		webFailed:  map[string]*webFail{},
		docCache:   map[string]*docResult{},
		contactsSh: contactsShell{behind: true},
		ev:         make(chan func(), 512),
	}
	c.persistLost()
	keypad := ime.QWERTY
	if cfg.Keypad == string(ime.T9Pad) {
		keypad = ime.T9Pad
	}
	_ = os.MkdirAll(filepath.Join(cfg.StateDir, "shell"), 0o700)
	c.cred.locked = c.credentialAtStart()
	c.sweepOldTemps(time.Now())
	c.moveTopFiles(time.Now())
	c.ime = newIMEClient(filepath.Join(cfg.RunDir, svc.ImedSock), imeUserDict(cfg), keypad, c.log.Printf)
	c.loadProfile()
	if err := c.loadManifests(); err != nil {
		return nil, err
	}
	c.sys = &App{M: &Manifest{ID: "system", Name: tr.T("System")}, running: true, ready: true, system: true}
	if c.cred.locked {
		c.media, c.files = lockedMedia(filepath.Join(cfg.StateDir, "media")), lockedFiles(filepath.Join(cfg.StateDir, "files"))
	} else {
		c.openStores()
	}
	c.loadHeldMMS()
	c.sys.stack = []*View{newView(c.idleScreen())}
	b, err := newBroker(c)
	if err != nil {
		return nil, err
	}
	c.broker = b
	c.probeVideos()
	c.reportUpdate()
	c.booted = time.Now()
	c.alarms = loadAlarms(filepath.Join(cfg.StateDir, "shell", "alarms.json"), c.log.Printf)
	c.started, c.lastKey = time.Now(), time.Now()
	fresh := c.freshData()
	c.loadSettings()
	c.loadPrefs()
	c.ime.SetFuzzy(c.settings.IMEFuzzy)
	c.startLocale()
	// After the zone is in force: a floating reminder's instant follows it.
	c.sched = loadSchedule(filepath.Join(cfg.StateDir, "shell", "scheduled.json"), c.now(), c.zone)
	loadBrand(filepath.Dir(cfg.AppsDir))
	c.loadJobs()
	c.loadKeepalive()
	c.loadVPN()
	if !c.cred.locked {
		c.forgetUninstalled()
	}
	c.setupKernel()
	c.setupBoost()
	c.setupTraffic()
	c.startRadios()
	c.applyWifiCountry()
	c.startVPN()
	c.startTelephony()
	c.startSMS()
	c.startAudio()
	c.startPush()
	c.startNFC()
	c.startDisplay()
	c.setupScreen(cfg.SKU)
	c.startLock()
	c.readShellRestart()
	c.startTheft()
	c.startTheftAsk(fresh)
	c.startOEMUnlock()
	c.startUSB()
	c.startDevLink()
	c.loadSetup(fresh)
	go func() {
		for !c.stopping.Load() {
			c.sleepOnBeat(time.Duration(c.screen.tick.Load()))
			posted := time.Now()
			c.Post(func() {
				c.wakes.turn()
				c.expire(time.Since(posted))
			})
		}
	}()
	return c, nil
}

// absDirs makes the directories given relative to where the Shell started
// (phone-shell --prefix build/usr) absolute: an app starts in its own
// directory, where a relative program or data directory names nothing.
func (cfg *Config) absDirs() error {
	cfg.ExtraAppsDirs = append([]string(nil), cfg.ExtraAppsDirs...)
	dirs := []*string{&cfg.AppsDir, &cfg.AppBinDir, &cfg.RunDir, &cfg.StateDir, &cfg.PersistDir, &cfg.DevApp}
	for i := range cfg.ExtraAppsDirs {
		dirs = append(dirs, &cfg.ExtraAppsDirs[i])
	}
	for _, d := range dirs {
		if *d == "" || filepath.IsAbs(*d) {
			continue
		}
		abs, err := filepath.Abs(*d)
		if err != nil {
			return err
		}
		*d = abs
	}
	return nil
}

// Events is the channel the frontend drains; every closure must run on the loop.
func (c *Core) Events() <-chan func() { return c.ev }

func (c *Core) Post(f func()) { c.ev <- f }

// postFrame coalesces media frame notifications into at most one pending redraw.
func (c *Core) postFrame() {
	if c.pending.CompareAndSwap(false, true) {
		select {
		case c.ev <- func() { c.pending.Store(false) }:
		default:
			c.pending.Store(false)
		}
	}
}

func (c *Core) Quit() bool { return c.quit }

// Trace writes a line into the shell log (selftest steps, interleaved with
// what the shell does).
func (c *Core) Trace(format string, args ...any) { c.log.Printf(format, args...) }

func (c *Core) loadManifests() error {
	paths, _ := filepath.Glob(filepath.Join(c.cfg.AppsDir, "*", "manifest.json"))
	sort.Strings(paths)
	for _, d := range c.cfg.ExtraAppsDirs {
		extra, _ := filepath.Glob(filepath.Join(d, "*", "manifest.json"))
		sort.Strings(extra)
		paths = append(paths, extra...)
	}
	paths = append(paths, c.devManifest()...)
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		m := &Manifest{}
		if err := json.Unmarshal(b, m); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		m.dir = filepath.Dir(p)
		c.imageApps = append(c.imageApps, m.ID)
		missing := false
		for _, r := range m.Requires {
			if _, err := exec.LookPath(r); err != nil {
				missing = true
			}
		}
		if missing {
			c.log.Printf("skip %s: requires %v", m.ID, m.Requires)
			continue
		}
		if c.profile.hidden(m.ID) {
			c.log.Printf("skip %s: not in this product (profile)", m.ID)
			continue
		}
		c.apps = append(c.apps, &App{M: m})
	}
	c.shadowDev()
	if len(c.apps) == 0 {
		return fmt.Errorf("no app manifests under %s", c.cfg.AppsDir)
	}
	c.recoverPackages()
	installed, _ := filepath.Glob(filepath.Join(c.packagesDir(), "*", "manifest.json"))
	sort.Strings(installed)
	for _, p := range installed {
		m := &Manifest{}
		if b, err := os.ReadFile(p); err != nil || json.Unmarshal(b, m) != nil {
			c.log.Printf("skip broken package %s", p)
			continue
		}
		if c.appByID(m.ID) != nil || filepath.Base(filepath.Dir(p)) != m.ID {
			c.log.Printf("skip package %s: id taken or misplaced", m.ID)
			continue
		}
		m.dir, m.installed = filepath.Dir(p), true
		c.apps = append(c.apps, &App{M: m})
	}
	for _, a := range c.apps {
		c.placeApp(a.M)
		if err := checkSettingDecls(a.M); err != nil {
			c.log.Printf("%s: settings ignored: %v", a.M.ID, err)
			a.M.Settings = nil
		}
	}
	sort.SliceStable(c.apps, func(i, j int) bool { return c.apps[i].M.Order < c.apps[j].M.Order })
	return nil
}

// AppByID reports whether an app is installed (manifest loaded).
func (c *Core) AppByID(id string) *App { return c.appByID(id) }

func (c *Core) appByID(id string) *App {
	for _, a := range c.apps {
		if a.M.ID == id {
			return a
		}
	}
	return nil
}

func (c *Core) resolveExec(m *Manifest) string {
	if m.Runtime != "" {
		return c.jsRuntime()
	}
	if m.installed {
		return filepath.Join(m.dir, filepath.Base(m.Exec))
	}
	if strings.Contains(m.Exec, "/") {
		return filepath.Join(m.dir, m.Exec)
	}
	for _, d := range []string{c.cfg.AppBinDir, m.dir} {
		p := filepath.Join(d, m.Exec)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath(m.Exec); err == nil {
		return p
	}
	return m.Exec
}

func (c *Core) spawn(a *App) (err error) {
	defer func() {
		a.spawnFailed, a.spawnErr = time.Time{}, ""
		if err != nil {
			a.spawnFailed, a.spawnErr = time.Now(), err.Error()
		}
	}()
	if c.factory != nil {
		return fmt.Errorf("%s: no app starts in factory mode", a.M.ID)
	}
	if err := c.minorRefusal(a); err != nil {
		return err
	}
	if err := c.credentialRefusal(a); err != nil {
		return err
	}
	if c.pkgs.held == a {
		return fmt.Errorf("%s: its code is being replaced or its data backed up", a.M.ID)
	}
	if err := c.verifyInstalled(a); err != nil {
		return err
	}
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	parent := os.NewFile(uintptr(fds[0]), "ui-parent")
	child := os.NewFile(uintptr(fds[1]), "ui-child")
	dataDir := c.appDataDir(a)
	_ = os.MkdirAll(dataDir, 0o700)
	cmd, err := c.appCommand(a, dataDir)
	if err != nil {
		parent.Close()
		child.Close()
		return err
	}
	logf, lerr := os.OpenFile(filepath.Join(c.cfg.RunDir, a.M.ID+".log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	cmd.Dir = a.M.dir
	cmd.ExtraFiles = []*os.File{child}
	if lerr != nil {
		c.log.Printf("%s: its log: %v (its output goes to /dev/null)", a.M.ID, lerr)
	} else {
		// A nil *os.File here would start the app with descriptors 1 and 2
		// closed, for the first files it opens to take.
		cmd.Stdout, cmd.Stderr = logf, logf
	}
	cmd.Env = []string{
		"PATH=" + appPath(os.Getenv("PATH"), cmd.Path == filepath.Join(c.cfg.AppBinDir, "phone-sandbox")),
		"HOME=" + dataDir,
		"LANG=C.UTF-8",
		// The catalogs apps load follow the system's language (package i18n).
		"PHONE_LANG=" + tr.Lang(),
		"TZ=" + c.zoneName(),
		// The region numbers written nationally are read in (ui.NumberKey).
		"PHONE_REGION=" + c.region(),
		"PHONE_UI_FD=3",
		"PHONE_APP_ID=" + a.M.ID,
		"PHONE_DATA_DIR=" + dataDir,
		fmt.Sprintf("%s=%d", ui.EnvPlatform, ui.PlatformLevel),
		// Prototype stand-in for a root pinned inside the relying party's server.
		"PHONE_TRUST_ROOT=" + c.trustRoot(),
	}
	cmd.Env = append(cmd.Env, c.clockEnv(a)...)
	cmd.Env = append(cmd.Env, c.keypadEnv()...)
	cmd.Env = append(cmd.Env, c.cfg.AppEnv...)
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	// Apps die with the Shell even when it is killed, frozen ones included
	// (on the device systemd also removes the Shell's cgroup), unless their
	// connections sit in systemd's fd store for the restarted Shell.
	if !c.fdstore {
		cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
	}
	cmd.SysProcAttr.Setpgid = true
	var group, hold *os.File
	if c.cg != nil && c.cg.held() {
		// The launcher waits on fd 4 until the app is in its group.
		var r *os.File
		if r, hold, err = os.Pipe(); err == nil {
			cmd.ExtraFiles = append(cmd.ExtraFiles, r)
			defer r.Close()
			cmd.Env = append(cmd.Env, "PHONE_SANDBOX_HOLD=4", "GOMEMLIMIT="+goMemLimit)
		}
	} else if c.cg != nil {
		if group, err = c.cg.prepare(a.M.ID); err != nil {
			c.log.Printf("%s: cgroup: %v (starting it in the shell's group)", a.M.ID, err)
		} else {
			cmd.SysProcAttr.UseCgroupFD, cmd.SysProcAttr.CgroupFD = true, int(group.Fd())
			cmd.Env = append(cmd.Env, "GOMEMLIMIT="+goMemLimit)
			c.boostBorn(a)
		}
	}
	debugFiles := c.debugFiles(a, cmd)
	a.oomKillsAt = systemOOMKills()
	err = StartProcess(cmd)
	closeFiles(debugFiles)
	if group != nil {
		group.Close()
	}
	if err == nil && hold != nil {
		if aerr := c.cg.attach(a.M.ID, cmd.Process.Pid); aerr != nil {
			c.log.Printf("%s: cgroup: %v (running in the shell's group)", a.M.ID, aerr)
		} else {
			c.boostBorn(a)
		}
	}
	if err == nil {
		c.setOOMScore(&a.oom, cmd.Process.Pid, a.M.ID, a.M.ID, c.oomScore(a, c.bgClass()))
	}
	if hold != nil {
		_, _ = hold.Write([]byte{1})
		hold.Close()
	}
	if err != nil {
		parent.Close()
		child.Close()
		if logf != nil {
			logf.Close()
		}
		return err
	}
	child.Close()
	if c.fdstore {
		c.storeConn(a, cmd.Process.Pid, parent)
	}
	a.proc, a.adopted, a.conn, a.running, a.ready, a.started = cmd.Process, false, wire.New(parent), true, false, time.Now()
	a.lang, a.langLate, a.answered, a.callStarts = tr.Lang(), false, false, 0
	c.log.Printf("spawned %s pid=%d", a.M.ID, cmd.Process.Pid)
	c.serveApp(a, func() error {
		endGroup(cmd.Process.Pid)
		err := cmd.Wait()
		if logf != nil {
			logf.Close()
		}
		return err
	}, true)
	a.startData = c.exhume(a)
	return nil
}

// serveApp runs an app connection: a writer for what the Shell sends and a
// reader that hands messages to the event loop until the app goes away;
// wait reaps it. For a child of this Shell (child) wait runs from the start:
// its exit ends the connection, and an end of the connection it does not
// follow within connGoneGrace gets it killed. An adopted app's wait only
// runs once the connection has ended.
func (c *Core) serveApp(a *App, wait func() error, child bool) {
	// Files travel from the system to apps, but for one with a request
	// (image.put's picture, video.open's own video; readApp).
	a.conn.LimitFiles(appMaxFiles)
	a.stack = nil
	a.out = make(chan outbound, appOutQueue)
	a.guard = appGuard{}
	conn, out := a.conn, a.out
	a.full = func() { c.outboundFull(a, conn) }
	proc := a.proc
	if !a.adopted {
		a.proto = nil
	}
	ver := a.proto
	go func() {
		for o := range out {
			if o.end {
				_ = conn.CloseWrite()
				continue
			}
			var v any = o.m
			if o.raw != nil {
				v = o.raw
			}
			err := conn.SendFiles(v, o.files...)
			closeFiles(o.files)
			if err != nil {
				for o := range out {
					closeFiles(o.files)
				}
				return
			}
		}
	}()
	read := make(chan struct{})
	go func() {
		defer close(read)
		c.readApp(a, conn, ver)
	}()
	go func() {
		if !child {
			<-read
			err := wait()
			c.Post(func() { c.appExited(a, err) })
			return
		}
		exited := make(chan error, 1)
		go func() { exited <- wait() }()
		var err error
		select {
		case err = <-exited:
			// What it sent before it went is still read (the state it
			// handed over as it ended), then the reader stops, whoever
			// holds a copy of its socket.
			_ = conn.CloseRead()
			<-read
			conn.Close()
		case <-read:
			select {
			case err = <-exited:
			case <-time.After(connGoneGrace):
				c.Post(func() {
					c.log.Printf("%s: connection closed %s ago but the process lives on; killing it", a.M.ID, connGoneGrace)
				})
				killTree(proc)
				err = <-exited
			}
		}
		c.Post(func() { c.appExited(a, err) })
	}()
}

func (c *Core) appExited(a *App, err error) {
	c.log.Printf("app %s exited: %v", a.M.ID, err)
	c.unstoreConn(a)
	c.endIntents(a)
	c.locGone(a)
	c.accelGone(a)
	c.btSearchEnd(a, "it ended")
	c.keepaliveEnd(a, "the app ended")
	c.seEnd(a)
	c.incomingGone(a)
	a.adopted = false
	oom := false
	if c.cg != nil && c.cg.overMemoryLimit(a.M.ID) {
		oom = true
		c.log.Printf("app %s: killed for its memory limit (%d MB)", a.M.ID, appMemoryMax>>20)
		c.showToast(tr.T("“%s” went over its memory limit (%d MB) and was stopped by the system", a.M.Name, appMemoryMax>>20))
	}
	short := !oom && c.killedForSystemMemory(a, err)
	if short {
		c.log.Printf("app %s: ended by the kernel's OOM killer: the system ran short of memory", a.M.ID)
		c.lowMem.kernelKills++
		a.ending = true
		a.memEnd.proc, a.memEnd.why = a.proc, "the kernel's OOM killer: the system ran short of memory"
	}
	if c.cg != nil {
		c.cg.release(a.M.ID)
	}
	if a.out != nil {
		close(a.out)
		a.out = nil
	}
	c.bury(a)
	a.images.clear()
	a.running, a.ready, a.stack, a.conn = false, false, nil, nil
	a.startData, a.stale, a.revive, a.heldKeys = nil, false, nil, nil
	// A ping the ended process never answered would keep the next one from
	// being probed (the seq goes on, so a late pong matches nothing).
	a.ping.sent = time.Time{}
	c.dropANR(a)
	a.resetInput()
	c.endWebProc(a)
	c.boostSync()
	if a.guard.violation != "" && !c.stopping.Load() {
		c.recordCrash(a, a.guard.violation)
	} else if reason := crashReason(err); reason != "" && !oom && !short && !a.killed && !c.stopping.Load() {
		c.recordCrash(a, reason)
	}
	a.full = nil
	a.exited, a.exitedHow = time.Now(), fmt.Sprint(err)
	if a.guard.violation != "" {
		a.exitedHow += ", " + a.guard.violation
	} else if a.killed || a.ending {
		a.exitedHow += ", ended by the system"
	}
	a.frozen, a.bgSince, a.bgWhy, a.ending, a.killed = false, time.Time{}, "", false, false
	a.startWake = startWake{}
	a.ping.seq, a.ping.sent, a.waiting = 0, time.Time{}, 0
	for id, ci := range c.calls {
		if ci.app == a {
			c.broker.endCall(id)
		}
	}
	if a.tomb == nil {
		c.removeMRU(a)
	}
	c.appEnded(a)
	if c.relaunched(a) {
		return
	}
	if c.fg == a {
		c.fg = nil
		switch {
		case short:
			c.showToast(tr.T("The phone ran short of memory and closed “%s”", a.M.Name))
		case !oom:
			c.showToast(tr.T("“%s” quit", a.M.Name))
		}
	}
}

func (c *Core) removeMRU(a *App) {
	for i, x := range c.mru {
		if x == a {
			c.mru = append(c.mru[:i], c.mru[i+1:]...)
			return
		}
	}
}

// Launch brings an app to the foreground, starting it if needed. arg is a
// deep link: the start argument of a new process, an "open" event for a
// running one.
func (c *Core) Launch(a *App, arg string) {
	if c.holdLaunch(a, arg) {
		return
	}
	switch {
	case a.running && (a.killed || a.ending), !a.running && c.pkgs.held == a:
		// Its exit is not in yet, or its code is being replaced or its
		// data backed up: the new process starts once it is (appExited,
		// unhold).
		a.relaunch, a.relaunchArg = true, arg
	case !a.running:
		a.arg = arg
		started := c.boostCold(a)
		defer started()
		if err := c.spawn(a); err != nil {
			c.log.Printf("%s does not start: %v", a.M.ID, err)
			a.tomb = nil
			c.removeMRU(a)
			// Started again as its old process exited (relaunched): in
			// front with no process, its screen would say it is starting.
			if c.fg == a {
				c.setForeground(nil)
			}
			c.showToast(tr.T("Cannot start: %v", err))
			return
		}
	case arg != "" && a.ready:
		// Keys after a deep link are for the page it opens.
		a.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventOpen, Value: arg})
		c.actionSent(a)
	case arg != "":
		a.arg = arg
	}
	c.setForeground(a)
}

func (c *Core) setForeground(a *App) {
	if c.fg == a {
		return
	}
	if a == nil {
		c.log.Printf("foreground: home")
	} else {
		c.log.Printf("foreground: %s", a.M.ID)
	}
	if c.cg != nil {
		if c.fg != nil {
			c.cg.weight(c.fg.M.ID, false)
		}
		if a != nil {
			c.cg.weight(a.M.ID, true)
		}
	}
	if c.fg != nil {
		c.fg.send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateBackground})
		c.fg.bgSince, c.fg.bgWhy = time.Now(), ""
		c.stopRecording(c.fg)
		c.btSearchEnd(c.fg, "it left the foreground")
	}
	if a != nil {
		a.cameFrom = c.fg
	}
	was := c.fg
	c.fg, c.toast = a, nil
	c.boostFront(was)
	c.locForeground()
	c.accelForeground()
	c.opened(a)
	if a != nil {
		c.markSeen(a)
		c.noticesRead(a)
	}
	if a != nil {
		c.thaw(a)
		c.removeMRU(a)
		c.mru = append([]*App{a}, c.mru...)
		if a.ready {
			a.send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateForeground})
		}
		c.flushPush(a)
	}
	c.setOOMScores()
	c.netPolicyCheck()
	c.recordFront()
}

// GoHome returns to the idle screen (the red key on a Nokia).
func (c *Core) GoHome() {
	c.setForeground(nil)
	c.sys.stack = []*View{newView(c.idleScreen())}
	c.setupReturn()
}

// current returns the app whose screens are visible (system when fg is nil).
func (c *Core) current() *App {
	if c.fg != nil {
		return c.fg
	}
	return c.sys
}

func newView(s ui.Screen) *View {
	v := &View{S: s, serial: viewSerials.Add(1), inputs: map[string]string{}, appVals: map[string]string{}, ensure: true, stick: s.Bottom}
	v.prepareDocs()
	v.syncInputs()
	fs := v.focusables()
	switch {
	case s.Focus != "":
		v.focus = s.Focus
	case s.Bottom && len(fs) > 0:
		v.focus = s.Body[fs[len(fs)-1]].ID
	case len(fs) > 0:
		v.focus = s.Body[fs[0]].ID
	}
	v.focusIdx = v.indexOf(v.focus)
	return v
}

// prepareDocs turns every link in a Markdown node into a menu action, so
// links are reachable by keys (Lynx-style numbered links).
func (v *View) prepareDocs() {
	v.links = map[string][]docLink{}
	for i := range v.S.Body {
		n := &v.S.Body[i]
		if n.Kind != ui.KindDoc {
			continue
		}
		links := docLinks(n.Text)
		if len(links) == 0 {
			continue
		}
		if n.ID == "" {
			n.ID = fmt.Sprintf("_doc%d", i)
		}
		v.links[n.ID] = links
		acts := append([]ui.Action{}, n.Actions...)
		for k, l := range links {
			acts = append(acts, ui.Action{ID: fmt.Sprintf("link:%d", k+1), Label: cvTruncate(tr.T("Link %d: %s", k+1, l.text), 24)})
		}
		n.Actions = acts
	}
}

func (v *View) syncInputs() {
	for _, n := range v.S.Body {
		if n.Kind != ui.KindInput {
			continue
		}
		if _, seen := v.inputs[n.ID]; !seen || n.Value != v.appVals[n.ID] {
			v.inputs[n.ID] = n.Value
		}
		v.appVals[n.ID] = n.Value
	}
}

func (v *View) focusables() []int {
	var out []int
	for i := range v.S.Body {
		if v.S.Body[i].Focusable() && v.S.Body[i].ID != "" {
			out = append(out, i)
		}
	}
	return out
}

func (v *View) indexOf(id string) int {
	for i := range v.S.Body {
		if v.S.Body[i].ID == id && id != "" {
			return i
		}
	}
	return -1
}

func (v *View) focused() *ui.Node {
	if i := v.indexOf(v.focus); i >= 0 && v.S.Body[i].Focusable() {
		return &v.S.Body[i]
	}
	return nil
}

// replace installs a new version of the screen, keeping focus by node id
// and the first node that showed where it was (anchor.go); a focused node
// that was wholly on screen stays so, however the update changed the
// nodes' heights (a long one being read is left where it is).
func (v *View) replace(s ui.Screen) {
	v.anchorUpdate(&s)
	fs := v.focusables()
	wasLast := len(fs) > 0 && v.indexOf(v.focus) == fs[len(fs)-1]
	if g, ok := v.geom[v.indexOf(v.focus)]; ok && v.bodyH > 0 && g[0] >= v.scroll && g[0]+g[1] <= v.scroll+v.bodyH {
		v.ensure = true
	}
	v.S = s
	v.prepareDocs()
	v.syncInputs()
	if v.focused() == nil {
		nf := v.focusables()
		v.focus = ""
		for _, i := range nf {
			if i >= v.focusIdx {
				v.focus = s.Body[i].ID
				break
			}
		}
		if v.focus == "" && len(nf) > 0 {
			v.focus = s.Body[nf[len(nf)-1]].ID
		}
		v.ensure = true
	}
	if s.Bottom && wasLast {
		nf := v.focusables()
		if len(nf) > 0 {
			v.focus = s.Body[nf[len(nf)-1]].ID
		}
		v.stick = true
	}
	v.focusIdx = v.indexOf(v.focus)
}

// What one app may put on the shell: an app message is already at most 4 MB
// (wire), but a screen of a hundred thousand nodes or a stack of thousands of
// screens would still take the shell's memory and every frame's time.
const (
	maxScreenNodes = ui.MaxScreenNodes
	maxStackDepth  = 32
)

// reservedTitle: titles of the system's own dialogs (System permission,
// System security check), which start with "System" in the device's
// language. An app's screen titled so gets the app's name in front, so it
// cannot pass for the system asking for a PIN.
func reservedTitle(t string) bool {
	t = strings.ToLower(t)
	// The word in every language the system offers, anywhere in the title:
	// an app may copy a system dialog's title in any of them ("...del sistema").
	for _, l := range i18n.Languages() {
		if strings.Contains(t, strings.ToLower(tr.In(l.ID).T("System"))) {
			return true
		}
	}
	return false
}

// limitScreen cuts a screen to maxScreenNodes, saying so at the end, and
// marks a reserved title as the app's.
func (c *Core) limitScreen(a *App, s *ui.Screen) {
	if limitContent(s) && !a.guard.cut {
		c.log.Printf("%s: screen %s over the content limits, cut", a.M.ID, capBytes(s.ID, 64))
		a.guard.cut = true
	}
	if reservedTitle(s.Title) {
		s.Title = tr.T("%s: %s", a.M.Name, s.Title)
	}
	if len(s.Body) <= maxScreenNodes {
		return
	}
	if !a.overLimit {
		c.log.Printf("%s: screen %s has %d nodes, cut to %d", a.M.ID, s.ID, len(s.Body), maxScreenNodes)
		a.overLimit = true
	}
	s.Body = append(s.Body[:maxScreenNodes-1:maxScreenNodes-1], ui.Node{Kind: ui.KindText, Style: ui.StyleDim,
		Text: tr.T("(Too long; only the first %d items are shown)", maxScreenNodes-1)})
}

func (c *Core) appMsg(a *App, m ui.Msg) {
	if a.guard.violation != "" {
		return
	}
	if c.gui != nil && a == c.fg {
		c.gui.appAnswered(a, m.T)
	}
	c.pageSeen(a, m)
	if m.Screen != nil {
		c.limitScreen(a, m.Screen)
	}
	if m.T == ui.MsgPush || m.T == ui.MsgReplace || m.T == ui.MsgReset {
		c.replayKeysSoon(a)
	}
	switch m.T {
	case ui.MsgHello:
		if a.guard.hello {
			c.appLogf(a, "%s: second hello ignored", a.M.ID)
			return
		}
		a.guard.hello = true
		if !c.speaks(a, m) {
			return
		}
		c.log.Printf("%s ready %s after start", a.M.ID, time.Since(a.started).Round(time.Millisecond))
		c.netStart(a, func(net *ui.NetState) { c.appStart(a, net) })
	case ui.MsgPush:
		if m.Screen != nil {
			v := a.page(*m.Screen)
			if len(a.stack) >= maxStackDepth {
				// The top page is replaced instead: Back still leads where it did.
				c.appLogf(a, "%s: page stack at %d; push replaces the top page", a.M.ID, maxStackDepth)
				a.stack[len(a.stack)-1] = v
				break
			}
			a.stack = append(a.stack, v)
		}
	case ui.MsgReplace:
		if m.Screen != nil {
			v := a.page(*m.Screen)
			if len(a.stack) == 0 {
				a.stack = []*View{v}
			} else {
				c.slideIn(a, v)
				a.stack[len(a.stack)-1] = v
			}
		}
	case ui.MsgReset:
		if m.Screen != nil {
			a.stack = []*View{a.page(*m.Screen)}
		}
	case ui.MsgState:
		c.saveState(a, m.Data)
		c.stateHandedOver(a)
	case ui.MsgUpdate:
		if m.Screen != nil && !a.stale {
			for _, v := range a.stack {
				if v.S.ID == m.Screen.ID {
					v.replace(*m.Screen)
				}
			}
			c.imagesFollow(a)
		}
	case ui.MsgPop:
		if len(a.stack) > 1 && !a.stale {
			v := a.stack[len(a.stack)-1]
			a.stack = a.stack[:len(a.stack)-1]
			a.send(ui.Msg{T: ui.MsgPopped, ScreenID: v.S.ID})
		}
	case ui.MsgToast:
		if c.fg == a {
			c.showToast(capRunes(m.Text, maxToastRunes))
		}
	case ui.MsgNotify:
		if m.Notif != nil {
			limitNotif(m.Notif)
			c.notify(a, *m.Notif)
		}
	case ui.MsgWithdrawCall:
		c.withdrawCall(a, m.Value)
	case ui.MsgReq:
		c.broker.handle(a, m)
	case ui.MsgPong:
		c.pong(a, m.Value)
	default:
		c.unknownMessage(a, m.T)
	}
	switch m.T {
	case ui.MsgPush, ui.MsgReplace, ui.MsgReset, ui.MsgPop:
		c.imagesFollow(a)
		c.noticesRead(a)
		c.frontBack()
	}
	c.boostPage(a)
}

// appStart starts a, whose hello was taken, with net: what its runtime
// takes of the network before the start handler runs (netStart).
func (c *Core) appStart(a *App, net *ui.NetState) {
	// Asked to end before its hello (askEnd), it is not started: what was
	// held for its next process (wakeAfter) would go to this one, which
	// reads nothing more. netStart's begin refuses it too.
	if a.killed {
		return
	}
	a.ready = true
	a.viewStart()
	opens := a.arg != "" || len(a.startData) > 0
	a.send(ui.Msg{T: ui.MsgStart, Value: a.arg, Data: a.startData, Proto: c.spoken(a), Net: net})
	a.startData = nil
	if c.fg == a {
		a.send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateForeground})
	} else {
		a.send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateBackground})
	}
	c.tellClock(a)
	c.netAppStarted(a, net)
	if a.M.ID == appCalendar {
		c.calendarStarted(a)
	}
	c.flushPush(a)
	c.wokenReady(a)
	c.storeStarted(a)
	if a.M.ID == appDialer {
		c.sendCallHint()
		c.sendCallRoute()
		c.tellEndingCells()
	}
	// A start that opens a page (a deep link, a tombstone's state) may send
	// the pages below it first: the keys pressed meanwhile are for the page
	// it opens, as after a deep link to a running app (Launch).
	if opens && c.fg == a {
		c.actionSent(a)
	}
}

// notifsOff: the user switched the app's notifications off in Settings › App
// permissions.
func (c *Core) notifsOff(a *App) bool {
	return c.broker != nil && c.broker.perms[a.M.ID][ui.PermNotify] == "denied"
}

func (c *Core) notify(a *App, n ui.Notification) { c.notifyArg(a, n, "") }

// notifyArg is notify for a notification that opens the app at arg.
func (c *Core) notifyArg(a *App, n ui.Notification, arg string) {
	n.Title = i18n.ToOneLine(n.Title)
	if n.Kind == "call" {
		if !a.M.Has(ui.PermVoIP) {
			c.appLogf(a, "%s: call notification without voip permission", a.M.ID)
			return
		}
		a.voipDue = time.Time{}
		if !c.mayRing(a, n) {
			return
		}
		// Its report was read off its socket as the freezer took it.
		if a.frozen {
			c.wake(a, pushWakeBudget, "its call "+n.ID)
		}
		c.pushOverlay(&incomingOverlay{app: a, n: n, at: time.Now()})
		c.sound("voip-ring:"+a.M.ID, "ringtone", audio.Ring)
		return
	}
	if !a.M.Has(ui.PermNotify) {
		c.appLogf(a, "%s: notification without notifications permission", a.M.ID)
		return
	}
	if c.notifsOff(a) {
		c.appLogf(a, "%s: notification dropped: the user switched its notifications off", a.M.ID)
		return
	}
	c.addNotifArg(a, n, arg)
}

// addNotif puts a notification into the centre (the system's own come here
// directly, in the name of the system app they lead to).
func (c *Core) addNotif(a *App, n ui.Notification) { c.addNotifArg(a, n, "") }

func (c *Core) addNotifArg(a *App, n ui.Notification, arg string) { c.putNotif(a, n, arg, nil) }

// putNotif is addNotifArg with, for a system notice about an app, that app
// (notif.about; nil for any other notice).
func (c *Core) putNotif(a *App, n ui.Notification, arg string, about *App) {
	for i, x := range c.notifs {
		if x.app == a && x.n.ID == n.ID {
			c.notifs = append(c.notifs[:i], c.notifs[i+1:]...)
			break
		}
	}
	x := &notif{app: a, n: n, at: time.Now(), seen: c.fg == a && a != nil && !c.screen.off, arg: arg, about: about}
	c.notifs = append([]*notif{x}, c.notifs...)
	c.trimNotifs(x.of())
	c.notified()
	if c.notifsOpen() {
		c.sys.top().replace(c.systemScreen("sys.notifs"))
	}
	if c.fg != a && c.alertBudget(x.of()) {
		c.banner = c.notifBanner(x)
		c.ping()
	}
}

// An app's notifications may alert (banner and sound) notifyAlertsPerMinute
// times a minute; past that they still go to the notification centre,
// silently. An alert on a clock set back since is long ago (ago): else
// the app would stay silent until the clock is back there, hours on. The
// centre keeps maxNotifsPerApp of each app, the newest.
const (
	notifyAlertsPerMinute = 5
	maxNotifsPerApp       = 24
)

func (c *Core) alertBudget(a *App) bool {
	now := c.now()
	kept := a.alerts[:0]
	for _, t := range a.alerts {
		if ago(now, t) < time.Minute {
			kept = append(kept, t)
		}
	}
	a.alerts = kept
	if len(kept) >= notifyAlertsPerMinute {
		c.appLogf(a, "%s: notification not alerted (%d alerts in the last minute)", a.M.ID, len(kept))
		return false
	}
	a.alerts = append(a.alerts, now)
	return true
}

func (c *Core) trimNotifs(a *App) {
	n, out := 0, c.notifs[:0]
	for _, x := range c.notifs {
		if x.of() == a {
			if n++; n > maxNotifsPerApp {
				continue
			}
		}
		out = append(out, x)
	}
	c.notifs = out
}

func (c *Core) clearNotifs(a *App) {
	out := c.notifs[:0]
	for _, n := range c.notifs {
		if n.of() != a {
			out = append(out, n)
		}
	}
	c.notifs = out
}

func (c *Core) showToast(s string) {
	if t := c.toast; t != nil && t.held && time.Now().Before(t.until) {
		c.toastNext = s
		return
	}
	c.toastNext = ""
	c.toast = &banner{body: s, until: time.Now().Add(2500 * time.Millisecond)}
	if c.onToast != nil {
		c.onToast(s)
	}
}

// holdToast shows s for its whole time: a toast shown meanwhile comes after
// it, as does the one it replaces.
func (c *Core) holdToast(s string) {
	next := ""
	if t := c.toast; t != nil && time.Now().Before(t.until) {
		next = t.body
	}
	c.toast = nil
	c.showToast(s)
	c.toast.held, c.toastNext = true, next
}

// toastEnds takes the toast away once its time is over, and shows the one
// that waited for it.
func (c *Core) toastEnds(now time.Time) {
	if c.toast == nil || !now.After(c.toast.until) {
		return
	}
	c.toast = nil
	if s := c.toastNext; s != "" {
		c.showToast(s)
	}
}

func (c *Core) expire(waited time.Duration) {
	// A tick posted before Shutdown comes to the loop after it: what it
	// would start (a state write off the loop, an app) outlives the stop.
	if c.stopping.Load() {
		return
	}
	now := time.Now()
	if c.banner != nil && now.After(c.banner.until) {
		c.banner = nil
	}
	c.toastEnds(now)
	c.langCatchUp()
	c.freezeIdle()
	c.checkMemory()
	c.checkStorage()
	c.checkANR(waited)
	c.checkVoIP()
	c.ringOut()
	c.endIntents(nil)
	c.checkNormalPush()
	c.vibrateRinging()
	c.autoLock()
	c.checkSaver()
	c.checkThermal()
	c.runJobs()
	c.keepaliveTick()
	c.checkUnused()
	c.screenTimeTick()
	c.reapWebProcs()
	lv, ln, before := c.liveInput()
	c.imeTick()
	c.liveChanged(lv, ln, before)
	c.fireAlarms()
	c.fireScheduled()
	c.checkScreen()
	c.lockTick()
	c.frontBack()
	c.tellShellRestart()
	c.checkUSB()
	c.sampleSpeed()
	c.wifiBarTick()
	c.dataTick()
	c.checkCPU()
	c.outerTick()
	c.checkSleep()
	c.rtcTick()
	c.checkNFC()
	c.checkDisplay()
	c.locTick()
	c.updateTick()
	c.accountsTick()
	c.renewTick()
	c.updateFocus()
	c.refreshSystemTop()
}

// refreshSystemTop redraws the system screen in front (the clock, the
// notifications) while no app is.
func (c *Core) refreshSystemTop() {
	if c.fg != nil {
		return
	}
	if top := c.sys.top(); top != nil && systemRebuilt(top.S.ID) {
		top.replace(c.systemScreen(top.S.ID))
	}
}

// invoke runs an action of the current view, confirming dangerous ones first.
func (c *Core) invoke(a *App, v *View, node *ui.Node, act ui.Action) {
	run := func() {
		if a.system {
			c.systemAction(v, node, act)
			return
		}
		if act.ID == ui.ActionHide {
			c.hideApp(a)
			return
		}
		if act.ID == ui.ActionHangup {
			c.hungUpOnCallScreen(a, v)
		}
		m := ui.Msg{T: ui.MsgAction, ScreenID: v.S.ID, Action: act.ID, Fields: map[string]string{}}
		if node != nil {
			m.Node = node.ID
			if node.Kind == ui.KindInput {
				m.Value = v.inputs[node.ID]
			}
			var k int
			if _, err := fmt.Sscanf(act.ID, "link:%d", &k); err == nil && k >= 1 && k <= len(v.links[node.ID]) {
				m.Value = v.links[node.ID][k-1].url
			}
		}
		for k, val := range v.inputs {
			// A web page's field (a password, say) is the page's, not the app's.
			if n := v.node(k); n != nil && n.Kind == ui.KindWeb {
				continue
			}
			m.Fields[k] = val
		}
		// A live input's "changed" is no submit: it keeps the text.
		for _, n := range v.S.Body {
			if n.Kind == ui.KindInput && n.Clear && node != nil && node.ID == n.ID && act.ID != "changed" {
				v.inputs[n.ID] = ""
			}
		}
		a.send(m)
		c.actionSent(a)
		c.watchLate(a, m)
	}
	if act.Group == ui.GroupDanger || act.Confirm != "" {
		text := act.Confirm
		if text == "" {
			text = tr.T("Confirm %s?", act.Label)
		}
		c.pushOverlay(&confirmOverlay{text: text, onYes: run})
		return
	}
	run()
}

func (c *Core) back() {
	if c.aloudBack() {
		return
	}
	c.backs++
	a := c.current()
	if top := a.top(); a.system && top != nil && top.S.ID == "sys.reply" {
		c.endReply("")
		return
	}
	if top := a.top(); a.system && top != nil && top.S.ID == "sys.prompt" {
		c.endPrompt(false, "")
		return
	}
	if top := a.top(); a.system && top != nil && strings.HasPrefix(top.S.ID, setupPrefix) {
		c.setupGo(-1, "")
		return
	}
	if top := a.top(); !a.system && top != nil && pageAction(top, ui.ActionHide) != nil {
		c.hideApp(a)
		return
	}
	if top := a.top(); !a.system && top != nil && pageAction(top, ui.ActionLeave) != nil {
		c.invoke(a, top, top.focused(), *pageAction(top, ui.ActionLeave))
		return
	}
	if len(a.stack) > 1 {
		v := a.stack[len(a.stack)-1]
		a.stack = a.stack[:len(a.stack)-1]
		if !a.system {
			a.send(ui.Msg{T: ui.MsgPopped, ScreenID: v.S.ID})
			c.imagesFollow(a)
		}
		return
	}
	if !a.system {
		c.backOut()
	}
}

// backOut is Back on an app's first page: one step, to the system screen
// it was opened from (the menu, a folder, the notification centre), as on
// a Nokia; the end key goes to standby (GoHome).
func (c *Core) backOut() {
	c.setForeground(nil)
	if c.setupReturn() {
		return
	}
	if top := c.sys.top(); top == nil {
		c.GoHome()
	} else if systemRebuilt(top.S.ID) {
		top.replace(c.systemScreen(top.S.ID))
	}
}

// Key handles one key press. Overlays (system UI) always see keys first.
// Key handles one key press. Live inputs (search as you type) are told
// about every edit, whichever path changed them: typing, the input method,
// the symbol table, backspace.
func (c *Core) Key(k Key) {
	if c.lidDrops(k) {
		return
	}
	if k.At.IsZero() {
		k.At = time.Now()
	}
	// A lock due while the screen was off comes before the screen lights.
	c.lockTick()
	woke := c.Wake("key")
	c.lastKey = c.now()
	c.displayInput()
	c.undrag()
	if c.cardPickKey(k) {
		return
	}
	if woke {
		// The press lighting the screen in a call wakes touch too.
		if k.Name == KeyVolUp || k.Name == KeyVolDown {
			c.volumeWakesTouch()
		}
		return
	}
	if c.fingerPressAfterTouch(k) {
		return
	}
	if c.holdKey(k) {
		return
	}
	if k.Name != KeyRunes {
		c.capsOff = false
	}
	if c.torchKey(k) || c.speedDialKey(k) {
		return
	}
	if k.Name == KeyRunes && k.Long && c.longFn(k) {
		return
	}
	v, n, before := c.liveInput()
	if v == nil {
		v, n, before = c.firstLiveInput()
	}
	c.userSaves(func() { c.typedOn(k); c.key(k) })
	c.liveChanged(v, n, before)
}

// firstLiveInput is the top page's first text field when it is live: a
// character typed with the focus elsewhere on the page goes into it (key).
func (c *Core) firstLiveInput() (*View, *ui.Node, string) {
	a := c.current()
	if a == nil || a.system || a.top() == nil {
		return nil, nil, ""
	}
	v := a.top()
	for i := range v.S.Body {
		if n := &v.S.Body[i]; n.Kind == ui.KindInput {
			if !n.Live {
				break
			}
			return v, n, v.inputs[n.ID]
		}
	}
	return nil, nil, ""
}

func (c *Core) liveInput() (*View, *ui.Node, string) {
	a := c.current()
	if a == nil || a.system {
		return nil, nil, ""
	}
	v := a.top()
	if v == nil {
		return nil, nil, ""
	}
	n := v.focused()
	if n == nil || n.Kind != ui.KindInput || !n.Live {
		return nil, nil, ""
	}
	return v, n, v.inputs[n.ID]
}

func (c *Core) liveChanged(v *View, n *ui.Node, before string) {
	if v == nil || v.inputs[n.ID] == before {
		return
	}
	if a := c.current(); a != nil && a.top() == v {
		c.invoke(a, v, n, ui.Action{ID: "changed"})
	}
}

func (c *Core) key(k Key) {
	c.side = sideTurn{}
	c.videoNoticeKey(k)
	// The volume keys work everywhere: over dialogs, on the locked keypad.
	if k.Name == KeyVolUp || k.Name == KeyVolDown {
		c.volumeKey(k.Name == KeyVolUp)
		return
	}
	if k.Name == KeyA11y {
		c.a11yShortcut(k.Long)
		return
	}
	// So do the media keys, as a headset button does on any phone.
	switch k.Name {
	case KeyPlayPause:
		c.mediaKey("playpause")
		return
	case KeyNextTrack, KeyPrevTrack:
		c.mediaKey(k.Name)
		return
	}
	// A click or a tap held meanwhile is for the page, not a dialog.
	if k.tap != nil && len(c.overlays) > 0 {
		return
	}
	// The end key backs out of menus and dialogs (cancelling them) before
	// it hangs up or goes to idle; incoming calls and alarms keep their own
	// handling.
	if k.Name == KeyF4 {
		for n := len(c.overlays); n > 0; n = len(c.overlays) {
			if c.endKeyOwn(c.overlays[n-1]) {
				break
			}
			c.overlays[n-1].key(c, Named(KeyEsc))
			if len(c.overlays) == n {
				break
			}
		}
	}
	if n := len(c.overlays); n > 0 {
		top := c.overlays[n-1]
		// On an incoming call the call key answers and the end key declines.
		switch top.(type) {
		case *incomingOverlay, *cellIncomingOverlay:
			switch k.Name {
			case KeyCall:
				k = Key{Name: KeyEnter, At: k.At}
			case KeyF4:
				k = Key{Name: KeyEsc, At: k.At}
			}
		}
		if !c.overlayTakes(top, k) || c.dialogScrollKey(top, k) {
			return
		}
		top.key(c, k)
		return
	}
	// Securely locked in a call, only the call screen is reachable.
	if c.secureLocked() && c.anyCall() {
		if !c.callApp(c.fg) {
			c.lockedKey(k)
			return
		}
		if !lockedCallKey(k) {
			return
		}
	}
	if c.keylock && !c.anyCall() {
		c.lockedKey(k)
		return
	}
	a := c.current()
	// Keys pressed before the app's first page wait for it; later ones,
	// until those are replayed (keysSettle), queue behind them: typing
	// "152" and OK at once into a starting dialer must not dial "1". The
	// call key waits too, unless it is the way back to a call.
	if !a.system && len(a.heldKeys) > 0 && len(a.heldKeys) < maxHeldKeys && k.Name != KeyF3 && k.Name != KeyF4 && k.Name != KeyEsc &&
		(k.Name != KeyCall || c.liveCell() == nil) {
		a.heldKeys = append(a.heldKeys, k)
		return
	}
	if c.setupKeyTry(k) {
		return
	}
	switch k.Name {
	case KeyF3:
		c.openSystem("sys.tasks")
		return
	case KeyF4:
		if c.onlyEndingCells() || !c.pageKey("hangup") && !c.hangupCellCall("end key") {
			c.GoHome()
		}
		return
	case KeyCall:
		if !a.system && (a.top() == nil || a.stale) && len(a.heldKeys) < maxHeldKeys && c.liveCell() == nil {
			a.heldKeys = append(a.heldKeys, k)
			return
		}
		c.callKey()
		return
	}
	v := a.top()
	if v == nil || a.stale {
		switch {
		case k.Name == KeyEsc:
			c.backOut()
		case !a.system && len(a.heldKeys) < maxHeldKeys:
			a.heldKeys = append(a.heldKeys, k)
		}
		return
	}
	if k.tap != nil {
		if f := v.focused(); f == nil || f.ID != k.tap.id {
			c.commitIME()
		}
		if c.tapFocus(k.tap) == nil {
			return
		}
	}
	node := v.focused()
	if c.longOKKey(a, v, node, k) {
		return
	}
	if node != nil && node.Kind == ui.KindWeb && (c.webNodeKey(a, v, node, k) || c.webPageKey(a, v, node, k)) {
		return
	}
	if node != nil && node.Kind == ui.KindCanvas && node.Canvas != nil && node.Canvas.Keys && !a.system {
		if name := canvasKey(k); name != "" {
			a.send(ui.Msg{T: ui.MsgAction, ScreenID: v.S.ID, Node: node.ID, Action: ui.ActionKey, Value: name})
			c.probe(a)
			return
		}
	}
	inInput := node != nil && node.Kind == ui.KindInput
	if v.dateEdit != nil && (node == nil || v.dateEdit.node != node.ID) {
		v.dateEdit = nil
	}
	if inInput && dateField(node.Keyboard) && c.dateKey(v, node, k) {
		return
	}
	if inInput && c.imeKey(k) {
		return
	}
	if inInput && c.editKey(v, node, k) {
		return
	}
	if k.Name == KeyIME {
		c.ime.Handle(ime.Key{Name: "ime"})
		return
	}
	if c.listKey(a, v, node, k) {
		return
	}
	switch k.Name {
	case KeyUp, KeyLeft, KeyDown, KeyRight:
		if a.system && v.S.ID == "sys.idle" {
			if !c.idleKey(k.Name) && k.Name == KeyUp {
				c.openSystem("sys.notifs")
			}
			return
		}
		if c.moveInGrid(v, k.Name) {
			return
		}
		if k.Name == KeyLeft || k.Name == KeyRight {
			if c.panKey(v, node, map[string]int{KeyLeft: -1, KeyRight: 1}[k.Name]) {
				return
			}
			if !c.sideKey(a, v, node, k.Name) && inGrid(v) {
				c.bump(1, 0)
			}
			return
		}
		dir := map[string]int{KeyUp: -1, KeyDown: 1}[k.Name]
		if !c.moveFocus(v, dir) {
			c.bump(0, dir)
		}
	case KeyEnter:
		if a.system && v.S.ID == "sys.idle" && c.idleKey(KeyEnter) {
			return
		}
		if node == nil {
			if act := pageAction(v, v.S.Center); act != nil {
				c.invoke(a, v, nil, *act)
			}
			return
		}
		if inInput {
			if node.Submit == "" {
				c.moveFocus(v, 1)
			} else if strings.TrimSpace(v.inputs[node.ID]) != "" {
				c.invoke(a, v, node, ui.Action{ID: node.Submit})
			}
			return
		}
		if p := node.PrimaryAction(); p != nil {
			c.invoke(a, v, node, *p)
		} else if len(node.Actions) > 0 && !c.openChoices(a, v, node) {
			c.openMenu(a, v, false)
		}
	case KeyTab:
		c.commitIME()
		c.openMenu(a, v, false)
	case KeyF2:
		c.commitIME()
		if act := pageAction(v, v.S.Right); act != nil {
			c.invoke(a, v, node, *act)
		}
	case KeyEsc:
		if a.system && v.S.ID == "sys.idle" && c.idleKey(KeyEsc) || c.keypadBack() {
			return
		}
		c.back()
	case KeyBackspace:
		// Held, Backspace repeats as a word at a time, for fields; it backs
		// out of one page only.
		if !inInput && !k.Long {
			c.back()
		}
	case KeyRunes:
		if inInput {
			rs := k.Runes
			if numericField(node.Keyboard) && !k.Literal {
				rs = c.fnRunes(rs)
			} else if c.typeChr(v, node, k) {
				return
			}
			v.insertText(node.ID, string(rs))
			return
		}
		if string(k.Runes) == "/" {
			c.openMenu(a, v, true)
			return
		}
		if a.system && v.S.ID == "sys.idle" && c.idleRunes(v, string(k.Runes)) {
			return
		}
		// Main menu and its folders: the keypad's keys open what is in that
		// grid position, as on the Nokia menu grid: 1-9 the first nine, then
		// the keypad's last row, * 0 #.
		if r := k.Runes; a.system && menuGrid(v) && len(r) == 1 && strings.ContainsRune(menuGridKeys, r[0]) {
			i := strings.IndexRune(menuGridKeys, r[0])
			for j := range v.S.Body {
				if t := &v.S.Body[j]; isTile(t) {
					if i == 0 {
						c.systemAction(v, t, ui.Action{ID: ui.ActionOpen})
						break
					}
					i--
				}
			}
			return
		}
		if act, n := shortcut(v, node, string(k.Runes)); act != nil {
			c.invoke(a, v, n, *act)
			return
		}
		// A full keyboard's letter with no shortcut of its own: the digit
		// behind it (a call's keypad tones without Fn).
		if fn := string(c.fnRunes(k.Runes)); fn != string(k.Runes) {
			if act, n := shortcut(v, node, fn); act != nil {
				c.invoke(a, v, n, *act)
				return
			}
		}
		if c.webHintKey(a, v, node, k) {
			return
		}
		for i := range v.S.Body {
			if v.S.Body[i].Kind == ui.KindInput {
				v.focus, v.focusIdx, v.ensure = v.S.Body[i].ID, i, true
				if dateField(v.S.Body[i].Keyboard) {
					c.dateKey(v, &v.S.Body[i], k)
					return
				}
				if rs := k.Runes; !c.imeKey(k) {
					if numericField(v.S.Body[i].Keyboard) {
						rs = c.fnRunes(rs)
					}
					v.insertText(v.focus, string(rs))
				}
				return
			}
		}
		c.letterJump(v, k.Runes)
	}
}

// pageKey runs the page action with that id (the end key's "hangup").
func (c *Core) pageKey(id string) bool {
	a := c.current()
	v := a.top()
	if v == nil {
		return false
	}
	if act := pageAction(v, id); act != nil {
		c.invoke(a, v, v.focused(), *act)
		return true
	}
	return false
}

// callKey: the focused element's "call" / "dial" action, a number field that
// dials, the page's "dial" / "call" action; otherwise (and on the idle
// screen) back to a call in progress, else the recent calls, as the green
// key does on a Nokia.
func (c *Core) callKey() {
	a := c.current()
	v := a.top()
	if v != nil && !(a.system && v.S.ID == "sys.idle") {
		if n := v.focused(); n != nil {
			if n.Kind == ui.KindInput && (n.Submit == "dial" || n.Submit == "call") && strings.TrimSpace(v.inputs[n.ID]) != "" {
				c.invoke(a, v, n, ui.Action{ID: n.Submit})
				return
			}
			for _, act := range n.Actions {
				if act.ID == "call" || act.ID == "dial" {
					c.invoke(a, v, n, act)
					return
				}
			}
		}
		for _, id := range []string{"dial", "call"} {
			if c.pageKey(id) {
				return
			}
		}
	}
	if c.returnToCall() {
		return
	}
	if d := c.appByID(appDialer); d != nil {
		c.sys.stack = c.sys.stack[:1]
		c.Launch(d, "log")
	}
}

// endKeyOwn: overlays where the end key means something of their own.
func (c *Core) endKeyOwn(o overlay) bool {
	switch o.(type) {
	case *incomingOverlay, *cellIncomingOverlay, *alarmOverlay, *alertOverlay:
		return true
	}
	return false
}

// anyCall: a call in any state but ended; the locked keypad lets its keys
// through (hanging up a call still dialling, e.g. an emergency call).
func (c *Core) anyCall() bool {
	if len(c.calls) > 0 {
		return true
	}
	for _, call := range c.cells {
		if call.State != "ended" {
			return true
		}
	}
	return false
}

// lockedKey: with the keypad locked only the left soft key then * (within
// 3 s) unlocks, and an emergency number can be typed and called; incoming
// calls and alarms still get their keys (they are overlays). Lock-screen
// shortcuts come first, then the right soft key's emergency information
// (sosinfo.go); a secure lock (a PIN) has its own keys (lock.go).
func (c *Core) lockedKey(k Key) {
	if k.Injected {
		c.refuseInjected(k, "the lock")
		return
	}
	if c.lockShortcutKey(k) || c.sosInfoKey(k) {
		return
	}
	if c.lock.pin {
		c.secureLockedKey(k)
		return
	}
	if rs := c.fnRunes(k.Runes); k.Name == KeyRunes && len(rs) == 1 && rs[0] >= '0' && rs[0] <= '9' {
		c.emergency += string(rs)
		if len(c.emergency) > maxEmergencyDigits {
			c.emergency = c.emergency[len(c.emergency)-maxEmergencyDigits:]
		}
		if n := c.emergencyTyped(); n != "" {
			c.showToast(tr.T("Emergency number %s · press Call to dial", n))
			return
		}
	}
	if n := c.emergencyTyped(); k.Name == KeyCall && n != "" {
		c.emergencyCall(n)
		c.emergency = ""
		return
	}
	if k.Name == KeyBackspace || k.Name == KeyEsc {
		c.emergency = ""
	}
	if k.Name == KeyF4 {
		// The end key still goes back to standby (after an emergency call).
		c.emergency = ""
		c.GoHome()
		return
	}
	switch {
	case k.Name == KeyTab:
		c.unlockArm = time.Now()
		c.showToast(tr.T("Now press *"))
	case k.Name == KeyRunes && string(k.Runes) == "*" && time.Since(c.unlockArm) < 3*time.Second:
		c.keylock = false
		c.showToast(tr.T("Keypad unlocked"))
	default:
		c.showToast(tr.T("Press “Unlock”, then *"))
	}
}

func pageAction(v *View, id string) *ui.Action {
	for i := range v.S.Actions {
		if v.S.Actions[i].ID == id {
			return &v.S.Actions[i]
		}
	}
	return nil
}

// sideKey is ← or → outside grids, inputs and web pages: an action the
// element or the page binds to it (a volume's Lower / Raise, a player's
// previous / next), else ← goes back and → opens the element, as OK does
// for items that lead somewhere; false when it does nothing.
func (c *Core) sideKey(a *App, v *View, node *ui.Node, key string) bool {
	name := map[string]string{KeyLeft: "left", KeyRight: "right"}[key]
	if act, n := shortcut(v, node, name); act != nil {
		c.side = sideTurn{app: a, view: v, dir: map[string]int{KeyLeft: -1, KeyRight: 1}[key]}
		c.invoke(a, v, n, *act)
		return true
	}
	if key == KeyLeft {
		c.back()
		return true
	}
	if node != nil {
		if p := node.PrimaryAction(); p != nil && p.ID == ui.ActionOpen {
			c.invoke(a, v, node, *p)
			return true
		}
	}
	return false
}

// keyLabel is how menus show an action's key.
func keyLabel(k string) string {
	switch k {
	case "left":
		return "←"
	case "right":
		return "→"
	case ui.KeyLongOK:
		return tr.T("Hold OK")
	}
	return k
}

func shortcut(v *View, node *ui.Node, key string) (*ui.Action, *ui.Node) {
	if node != nil {
		for i := range node.Actions {
			if node.Actions[i].Key == key {
				return &node.Actions[i], node
			}
		}
	}
	for i := range v.S.Actions {
		if v.S.Actions[i].Key == key {
			return &v.S.Actions[i], node
		}
	}
	return nil, nil
}

// moveFocus moves the focus to the next focusable that way (dir), or
// scrolls; false when neither moves: the end of the list (docs/37-motion.md
// §3). The pixel renderer that is the screen keeps the focus in view and
// scrolls no further, so there the end is the last focusable.
func (c *Core) moveFocus(v *View, dir int) bool {
	fs := v.focusables()
	cur := v.indexOf(v.focus)
	// A focused block taller than the screen (a long article) scrolls before
	// focus moves on, so none of its content is skipped: by the pixel
	// renderer's geometry when it is the screen, else by the text layout.
	frac := -1.0
	if area, h, ok := c.pixelGeometry(v); ok {
		if f, inside := pixelScroll(v.pfrac, area, h, dir); inside {
			v.pixel, v.pfrac = true, f
			return true
		}
		frac = map[bool]float64{true: 0, false: 1}[dir > 0]
	} else if g, ok := v.geom[cur]; ok && v.bodyH > 0 {
		top, h := g[0], g[1]
		if (dir > 0 && top+h > v.scroll+v.bodyH) || (dir < 0 && top < v.scroll) {
			v.scroll += 3 * dir
			v.stick = false
			return true
		}
	}
	next := -1
	if dir > 0 {
		for _, i := range fs {
			if i > cur {
				next = i
				break
			}
		}
	} else {
		for j := len(fs) - 1; j >= 0; j-- {
			if fs[j] < cur {
				next = fs[j]
				break
			}
		}
	}
	if next < 0 {
		if len(fs) == 0 && c.pixelPage(v, dir) {
			return true
		}
		return v.scrollBy(3*dir) && frac < 0
	}
	if frac >= 0 {
		v.pixel, v.pfrac = true, frac
	}
	v.focus, v.focusIdx, v.ensure, v.stick = v.S.Body[next].ID, next, true, false
	return true
}

func (c *Core) pushOverlay(o overlay) {
	switch o.(type) {
	case *alarmOverlay:
		c.Wake("alarm")
	case *alertOverlay:
		c.Wake("alert")
	case *incomingOverlay, *cellIncomingOverlay:
		c.Wake("call")
	}
	c.log.Printf("overlay + %T", o)
	if n := len(c.overlays); n > 0 {
		c.overlayCovered(c.overlays[n-1])
	}
	c.dialogScroll = dialogScroll{}
	c.overlays = append(c.overlays, o)
	c.overlayUp(o)
	c.updateFocus()
	c.outerUpdate()
}

func (c *Core) popOverlay(o overlay) {
	for i := len(c.overlays) - 1; i >= 0; i-- {
		if c.overlays[i] == o {
			c.log.Printf("overlay - %T", o)
			top := i == len(c.overlays)-1
			c.overlays = append(c.overlays[:i], c.overlays[i+1:]...)
			delete(c.overlayShown, o)
			delete(c.overlaySerial, o)
			if c.dialogScroll.o == o {
				c.dialogScroll = dialogScroll{}
			}
			if top && i > 0 {
				c.overlayUncovered(c.overlays[i-1])
			}
			if c.usb.prompt != nil && o == overlay(c.usb.prompt) {
				c.usb.prompt = nil
			}
			c.updateFocus()
			c.outerUpdate()
			return
		}
	}
}

// stopGrace is how long apps have after SIGTERM before they are killed:
// enough for a runtime's storage write to finish on slow flash. Apps that
// exit at once end the wait at once. The helpers (shutdown.go) have as
// long.
const stopGrace = 3 * time.Second

// Shutdown stops app processes, the Shell's helper processes and media
// subscriptions; the helpers are gone when it returns. Call it on the
// loop, or once no loop turns (Terminate); calls take turns.
func (c *Core) Shutdown() {
	c.shutdownMu.Lock()
	defer c.shutdownMu.Unlock()
	c.stopping.Store(true)
	c.harvestTraffic()
	for _, s := range c.subs {
		s.Close()
	}
	var left []*os.Process
	for _, a := range c.apps {
		if a.running && a.proc != nil {
			// A frozen app would only see the signal once thawed.
			c.thaw(a)
			_ = a.proc.Signal(syscall.SIGTERM)
			left = append(left, a.proc)
		}
	}
	end := time.Now().Add(stopGrace)
	helpers := c.endHelpers()
	for ; len(left) > 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		alive := left[:0]
		for _, p := range left {
			if processAlive(p.Pid) {
				alive = append(alive, p)
			}
		}
		left = alive
	}
	for _, p := range left {
		killTree(p)
	}
	for _, h := range append(helpers, c.helpers.end(true)...) {
		h.wait(end)
	}
	for _, w := range c.stopWriters() {
		if !w.flush(writeGrace) {
			c.log.Printf("shutdown: %s still being written after %v", w.name, writeGrace)
		}
	}
}
