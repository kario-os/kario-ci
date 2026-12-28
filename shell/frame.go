package shell

import (
	"encoding/base64"
	"fmt"
	"hash/fnv"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/ui"
)

// The pixel renderer (phone-gui, Rust + Slint) draws the same semantic tree as
// the text renderer. After each change the shell sends it a Frame: what is on
// screen, not how it looks. Layout, fonts and pixels belong to the renderer.
// Scrolling travels as intent (focus, position within the content, position
// within a tall focused block) because every renderer lays out in its own
// units.

type Frame struct {
	T       string        `json:"t"`
	Screen  string        `json:"screen"`
	Status  FrameStatus   `json:"status"`
	Title   string        `json:"title"`
	Loading string        `json:"loading,omitempty"`
	Body    []FrameNode   `json:"body"`
	Focus   int           `json:"focus"`
	Scroll  FrameScroll   `json:"scroll"`
	Soft    [3]string     `json:"soft"`
	IME     []FrameIMERow `json:"ime,omitempty"`
	Keypad  *FrameKeypad  `json:"keypad,omitempty"`
	Toast   string        `json:"toast,omitempty"`
	Banner  []string      `json:"banner,omitempty"`
	Overlay *FrameOverlay `json:"overlay,omitempty"`
	Boot    *FrameBoot    `json:"boot,omitempty"`
	Idle    *FrameIdle    `json:"idle,omitempty"`
	// Charger is charger mode's screen, the phone off and charging
	// (28-battery.md §10), in place of everything else, status bar
	// included (renderers with "charger"; phone-charger sends it).
	Charger *FrameCharger `json:"charger,omitempty"`
	// Pattern fills the whole panel, status bar included, in place of
	// everything else: factory mode's display and touch checks (renderers
	// with "pattern").
	Pattern *FramePattern `json:"pattern,omitempty"`
	// Skeleton: the app has not sent its first page (Loading says so); a
	// renderer may draw the outline of one under the title instead.
	Skeleton bool `json:"skeleton,omitempty"`
	// Busy: the page waits for a service to finish what the user asked
	// (ui.Screen.Busy); a renderer may turn a spinner where its title ends.
	Busy bool `json:"busy,omitempty"`
	// Secure: the page is a secure screen (ui.Screen.Secure); a snapshot
	// shows nothing of the frame below the status bar.
	Secure bool `json:"secure,omitempty"`
	// Fullscreen: the body's one node, a web page showing an element full
	// screen, fills the whole panel, with no status bar, title or soft
	// keys (renderers with "fullscreen"; webfull.go).
	Fullscreen bool `json:"fullscreen,omitempty"`
	// Layout places content that does not fill the body (ui.Layout*).
	Layout string `json:"layout,omitempty"`
	// Theme is Settings › Theme: "" (dark), "light", "retro", "amber",
	// "oled", "terminal"; Appearance the rest of Settings › Display ›
	// Appearance (appearance.go), nil at its defaults.
	Theme      string           `json:"theme,omitempty"`
	Appearance *FrameAppearance `json:"appearance,omitempty"`
	// Zoom is Settings › Large text: the renderer draws everything this much
	// bigger (fewer logical pixels on the same panel), 0 for the normal size.
	Zoom float64 `json:"zoom,omitempty"`
	// Transition: how this frame follows the one before; Motion: Settings ›
	// Animations, reduced by the battery saver (motion.go).
	Transition *FrameTransition `json:"transition,omitempty"`
	Motion     string           `json:"motion,omitempty"`
	// Bump: the key before this frame moved nothing (motion.go).
	Bump *FrameBump `json:"bump,omitempty"`
	// Drag: what a finger may drag on a touch phone with the renderer
	// following it itself, and the last drag gone through that this frame
	// shows (renderers with "drag", drag.go).
	Drag *FrameDrag `json:"drag,omitempty"`
	// Settings › Accessibility (a11y.go): Contrast draws text in black or
	// white, Bold all text in the bold face; Invert inverts the colours
	// (light for dark, hues kept) and Daltonize corrects them for weak
	// cones (ui.Correct*); Magnify zooms the screen this much around the
	// focus (the accessibility shortcut), 0 for none.
	Contrast  bool    `json:"contrast,omitempty"`
	Bold      bool    `json:"bold,omitempty"`
	Invert    bool    `json:"invert,omitempty"`
	Daltonize string  `json:"daltonize,omitempty"`
	Magnify   float64 `json:"magnify,omitempty"`
	// Lang is the UI language (frameLang): the renderer draws Han
	// characters in its forms.
	Lang string `json:"lang,omitempty"`
}

// FramePattern is a full-panel test pattern: Color everywhere; with Grid
// (columns, rows) the panel's cells outlined in Line, those in Done
// (row-major indices) filled with Mark.
type FramePattern struct {
	Color string `json:"color"`
	Grid  [2]int `json:"grid,omitzero"`
	Line  string `json:"line,omitempty"`
	Done  []int  `json:"done,omitempty"`
	Mark  string `json:"mark,omitempty"`
}

// largeTextStep is Settings › Large text: 0 off, 1 large, 2 larger, the
// index in ui.LargeTextZooms.
func (c *Core) largeTextStep() int {
	switch {
	case !c.settings.LargeText:
		return 0
	case c.settings.LargerText:
		return 2
	}
	return 1
}

// setLargeText is settings.set large_text: the step's index. An older
// Settings app sends 1 for its switch on.
func (c *Core) setLargeText(v float64) error {
	i := int(v)
	if float64(i) != v || i < 0 || i >= len(ui.LargeTextZooms) {
		return fmt.Errorf("large_text must be 0 to %d", len(ui.LargeTextZooms)-1)
	}
	c.settings.LargeText, c.settings.LargerText = i > 0, i > 1
	return nil
}

// largeTextZoom is how much bigger Large text draws: text, rows and bars
// together, as a phone's display size setting does, so the layout keeps
// its proportions; 0 while it is off.
func (c *Core) largeTextZoom() float64 {
	if i := c.largeTextStep(); i > 0 {
		return ui.LargeTextZooms[i]
	}
	return 0
}

// lookFrame puts into f what Settings has the renderer draw every frame
// by: large text, the accessibility looks, the animations and the
// appearance.
func (c *Core) lookFrame(f *Frame) {
	f.Zoom = c.largeTextZoom()
	c.a11yFrame(f)
	f.Motion = c.motion()
	f.Appearance = c.appearanceFrame()
}

// FrameIdle is the standby screen; the renderer draws it instead of Body.
type FrameIdle struct {
	Time     string   `json:"time"`
	Date     string   `json:"date"`
	Operator string   `json:"operator"`
	Lines    []string `json:"lines"`
	Hint     string   `json:"hint"`
	// Wallpaper is the standby picture at the screen's size, in a surface
	// of the shell's own (feature "shm").
	Wallpaper *FrameImage `json:"wallpaper,omitempty"`
	// Progress: a bar over the hint, filled this far (0 to 1), the
	// charger's hold of the power key (28-battery.md §10); nil, none.
	Progress *float64 `json:"progress,omitempty"`
}

type FrameBoot struct {
	Progress float64 `json:"progress"`
	Brand    string  `json:"brand"`
}

// FrameCharger is charger mode's screen: the phone is off, its battery
// on a charger (28-battery.md §10).
type FrameCharger struct {
	// Level is the battery's percentage, when Percent (its level read).
	Level   int  `json:"level"`
	Percent bool `json:"percent,omitempty"`
	// Charging: the charger charges the battery or keeps it full; Full:
	// the battery says it is; Low: too low to start the system.
	Charging bool `json:"charging,omitempty"`
	Full     bool `json:"full,omitempty"`
	Low      bool `json:"low,omitempty"`
	// Head says the phone is off and what its battery does; Warn, what
	// is wrong (the charger unplugged, too low to start); Lines, the
	// charger and its current; Hint, what the power key does.
	Head  string   `json:"head"`
	Warn  string   `json:"warn,omitempty"`
	Lines []string `json:"lines"`
	Hint  string   `json:"hint"`
	// Progress: how far the power key's hold has come (0 to 1); nil, none.
	Progress *float64 `json:"progress,omitempty"`
}

type FrameStatus struct {
	Time     string `json:"time"`
	Mid      string `json:"mid,omitempty"`
	MidKind  string `json:"mid_kind,omitempty"` // "call" | "secure" | "mic" | "input" | "location" | "clock" | "awake" | "factory"
	IME      string `json:"ime,omitempty"`
	Net      string `json:"net"`
	Signal   int    `json:"signal"` // bars, 0-4
	Battery  int    `json:"battery"`
	Charging bool   `json:"charging,omitempty"`
	Locked   bool   `json:"locked,omitempty"` // keypad lock (a padlock in the status bar)
	// Percent: the battery's percentage beside its icon (a setting).
	Percent bool `json:"percent,omitempty"`
	// Location: an app is using the location (an icon at the top right).
	Location bool `json:"location,omitempty"`
	// LocationBg: it is used out of sight (an app not in the foreground,
	// the parent's request): the icon takes the colour of the other
	// privacy marks.
	LocationBg bool `json:"location_bg,omitempty"`
	// VPN: a VPN tunnel is up (a key beside the network type).
	VPN bool `json:"vpn,omitempty"`
	// Hotspot: the personal hotspot is on (an icon beside the network).
	Hotspot bool `json:"hotspot,omitempty"`
	// Speed: the network's speed right now ("12K/s"), when the setting is on.
	Speed string `json:"speed,omitempty"`
	// Sound: the sound mode when it is not ring (ui.SoundVibrate,
	// ui.SoundSilent; soundmode.go), an icon beside the network.
	Sound string `json:"sound,omitempty"`
	// VoLTE: calls go over VoLTE (registered on 4G or 5G with IMS
	// registered): a mark left of the network type where the bar has room.
	VoLTE bool `json:"volte,omitempty"`
	// Saver: the battery saver is on (saver.go), in force or waiting on
	// external power: the battery takes the warning colour.
	Saver bool `json:"saver,omitempty"`
	// BatteryUnknown: the battery, or its level, has not answered since
	// the Shell started (Power.Unknown): Battery says nothing, and the
	// renderer draws a battery without a level.
	BatteryUnknown bool `json:"battery_unknown,omitempty"`
	// Wifi: the Wi-Fi station (wifibar.go): "connected" (WifiSignal its
	// bars), "connecting", "no_internet" (on a network, no default route
	// out of it); none while Wi-Fi is off or on no network.
	Wifi       string `json:"wifi,omitempty"`
	WifiSignal int    `json:"wifi_signal,omitempty"` // bars, 0-4
	// Storage: the data partition is "low" or "full" (storage.go): a
	// mark beside the location's that never gives way.
	Storage string `json:"storage,omitempty"`
	// Torch: the torch is lit (torch.go), a mark that never gives way.
	Torch bool `json:"torch,omitempty"`
}

type FrameScroll struct {
	Pos  float64 `json:"pos"`  // 0 top … 1 bottom of the content
	Frac float64 `json:"frac"` // within a focused block taller than the screen, else -1
	// Offset: the body as a finger dragged it, this far down its content
	// (logical pixels, the layout's offset), the focus left where it is.
	Offset *float64 `json:"offset,omitempty"`
	// Anchor: the page was updated, its body dragged or moved by keys; one
	// of its nodes stays where it showed, whatever came above it
	// (anchor.go).
	Anchor *FrameAnchor `json:"anchor,omitempty"`
}

// FrameAnchor: body node Node is drawn Y below the top of the body's area
// (logical pixels; negative, above it), in place of Offset; without one
// (keys), the focus is kept in view after. Tile: Node is a grid and what
// stays is the row of its Tile-th tile (by the tile's ID); Y is where the
// grid's top goes, reckoned from the rows the renderer laid out last, so a
// renderer that does not know Tile still keeps that row under a finger.
type FrameAnchor struct {
	Node int     `json:"node"`
	Y    float64 `json:"y"`
	Tile *int    `json:"tile,omitempty"`
}

type FrameNode struct {
	// ID is the page's node's (none for a grid): the renderer moves the
	// rows inserted, removed or moved from frame to frame by it.
	ID          string       `json:"id,omitempty"`
	Kind        string       `json:"kind"`
	Style       string       `json:"style,omitempty"`
	Text        string       `json:"text,omitempty"`
	Title       string       `json:"title,omitempty"`
	Subtitle    string       `json:"subtitle,omitempty"`
	Trailing    string       `json:"trailing,omitempty"`
	Badge       string       `json:"badge,omitempty"`
	Icon        string       `json:"icon,omitempty"`
	Label       string       `json:"label,omitempty"`
	Placeholder string       `json:"placeholder,omitempty"`
	Value       string       `json:"value,omitempty"`
	Preedit     string       `json:"preedit,omitempty"`
	Secret      bool         `json:"secret,omitempty"`
	Out         bool         `json:"out,omitempty"`
	Focused     bool         `json:"focused,omitempty"`
	Image       *FrameImage  `json:"image,omitempty"`
	Pip         *FrameImage  `json:"pip,omitempty"`
	Waiting     string       `json:"waiting,omitempty"`
	Doc         [][]FrameRun `json:"doc,omitempty"`
	Columns     int          `json:"columns,omitempty"`
	Tiles       []FrameTile  `json:"tiles,omitempty"`
	Sel         int          `json:"sel"` // focused tile, -1 for none
	Fraction    float64      `json:"fraction,omitempty"`
	// Fill: a media node taking the whole body (a web page) instead of a
	// picture's share of it; renderers that do not know it scale it down.
	Fill bool `json:"fill,omitempty"`
	// IconImage is a PNG path for an item's icon (system lists of apps).
	IconImage string `json:"icon_image,omitempty"`
	// Wifi is an item's Wi-Fi signal icon, for renderers with "wifi"; the
	// others get its bars in Trailing.
	Wifi *ui.WifiIcon `json:"wifi,omitempty"`
	// Switch: the item is a switch (ui.RoleSwitch), on or off, drawn as
	// one by renderers with "switch"; the others get its state in Trailing.
	Switch *bool `json:"switch,omitempty"`
	// CaretBack: a focused field's caret is this many characters before
	// the end of its value (the preedit shows there); Selection: the
	// characters [from, to) of the value are selected. Both are omitted
	// in the usual case (caret at the end, nothing selected), which is
	// all a renderer that knows neither draws.
	CaretBack int   `json:"caret_back,omitempty"`
	Selection []int `json:"selection,omitempty"`
	// Wrap: an item's title and subtitle wrap onto more lines rather than
	// end in "…" (ui.Node.Wrap); a renderer that does not know it cuts
	// them as any.
	Wrap bool `json:"wrap,omitempty"`
}

type FrameTile struct {
	// ID is the page's node's: an anchor on the tile (FrameAnchor.Tile)
	// keeps its row by it.
	ID    string `json:"id,omitempty"`
	Icon  string `json:"icon,omitempty"`
	Image string `json:"image,omitempty"` // PNG path, drawn instead of Icon
	// Pixels is an inline image (photo thumbnails), drawn instead of both:
	// the renderer never reads the photo library itself.
	Pixels *FrameImage `json:"pixels,omitempty"`
	Title  string      `json:"title"`
	// Subtitle: a key-like tile's (no icon) second line, under the title
	// (a calendar day's lunar date).
	Subtitle string `json:"subtitle,omitempty"`
	Badge    string `json:"badge,omitempty"`
	Focused  bool   `json:"focused,omitempty"`
	// Photo: a photo grid's cell, the picture filling it without a label.
	Photo bool `json:"photo,omitempty"`
}

// FrameImage carries pixels the system decoded or produced itself (QR codes,
// stand-in photos, media frames); apps never send pixels.
type FrameImage struct {
	W   int    `json:"w"`
	H   int    `json:"h"`
	RGB string `json:"rgb,omitempty"` // base64, W*H*3 bytes
	// Surface names shared memory the renderer was handed (feature "shm")
	// holding the pixels; Seq is the frame in it to show. Buf: a web
	// page's frame handed over in the surface's buffer of that number
	// instead (feature "handover", 23-renderer-protocol.md §4.4).
	Surface   string `json:"surface,omitempty"`
	Seq       uint32 `json:"seq,omitempty"`
	Buf       int    `json:"buf,omitempty"`
	Secure    bool   `json:"secure,omitempty"`
	Pixelated bool   `json:"pixelated,omitempty"`
	// Code: the pixels are a system-drawn code's modules ("qr", "bar"),
	// quiet zones included, to be drawn at a whole number of panel pixels
	// a module; CodeNote, and CodeText under it, show instead when one
	// pixel a module does not fit.
	Code     string `json:"code,omitempty"`
	CodeNote string `json:"code_note,omitempty"`
	CodeText string `json:"code_text,omitempty"`
	// Blur, in place of rgb: a picture not there yet (an app's, ui.Thumb;
	// an album photo being decoded, photoStandIn), a few pixels to draw
	// blurred to fill the W × H it will take. With none of rgb, surface
	// and blur, the W × H stays empty (a picture beside being decoded
	// with no thumbnail, photoImage).
	Blur *FrameBlur `json:"blur,omitempty"`
}

// FrameBlur is a thumbnail's pixels: W × H, RGB in base64.
type FrameBlur struct {
	W   int    `json:"w"`
	H   int    `json:"h"`
	RGB string `json:"rgb"`
}

// FrameRun is a stretch of one document line starting at column Col, Width
// cells wide. Box runs hold box-drawing characters and arrows, which the
// renderer draws as lines on the cell grid instead of using font glyphs.
type FrameRun struct {
	Text   string `json:"text"`
	Col    int    `json:"col"`
	Width  int    `json:"width"`
	Box    bool   `json:"box,omitempty"`
	FG     string `json:"fg"`
	BG     string `json:"bg,omitempty"`
	Bold   bool   `json:"bold,omitempty"`
	Italic bool   `json:"italic,omitempty"`
	Under  bool   `json:"under,omitempty"`
}

type FrameIMERow struct {
	Items    []string `json:"items"`
	Sel      int      `json:"sel"`
	Active   bool     `json:"active"`
	Numbered bool     `json:"numbered"`
	More     bool     `json:"more"`
}

// FrameKeypad is the on-screen keypad (softkeypad.go): its rows, top
// first, each row's keys sharing its width.
type FrameKeypad struct {
	Rows [][]FrameKey `json:"rows"`
}

// FrameKey is a key of the on-screen keypad; a touch on it says its ID.
// Sub is the line under the label (the letters of a 9-key pad's digit);
// Style "ok" is OK's, "fn" a key that edits or moves, "on" one that is on
// (Shift); an ID of "" is a gap. W is its share of the row's width in
// keys (0 is one key): a renderer that does not know it gives every key
// the same.
type FrameKey struct {
	ID    string  `json:"id"`
	Label string  `json:"label"`
	Sub   string  `json:"sub,omitempty"`
	Style string  `json:"style,omitempty"`
	W     float64 `json:"w,omitempty"`
}

type FrameOverlay struct {
	Kind    string          `json:"kind"` // menu | confirm | perm | auth | scan | capture | picker | incoming | alarm
	Title   string          `json:"title,omitempty"`
	Lines   []string        `json:"lines,omitempty"`
	Warn    string          `json:"warn,omitempty"`
	Items   []FrameMenuItem `json:"items,omitempty"`
	Query   *string         `json:"query,omitempty"`
	Choices []string        `json:"choices,omitempty"`
	Choice  int             `json:"choice"`
	PIN     [2]int          `json:"pin"`              // entered, length
	Digits  string          `json:"digits,omitempty"` // a code to type elsewhere, drawn large, pin[0] of it typed (renderers with "digits")
	Note    string          `json:"note,omitempty"`
	NoteBad bool            `json:"note_bad,omitempty"`
	Footer  []string        `json:"footer,omitempty"`
	Image   *FrameImage     `json:"image,omitempty"`
	Phase   float64         `json:"phase"`            // animation position 0…1 (scan line, ringing); -1 for none
	Period  int             `json:"period,omitempty"` // ms a cycle: the phase runs by itself from Phase (renderers with "phase")
	Tiles   []FrameTile     `json:"tiles,omitempty"`
	Columns int             `json:"columns,omitempty"` // tile grid width (picker)
	Anchor  *int            `json:"anchor,omitempty"`  // the body node (index in body) a choice row's menu opens at, below or above it
	Quotes  []FrameQuote    `json:"quotes,omitempty"`  // lines quoting an app's or the store's text, each drawn on one line or wrapped by its spans (renderers that know it)
	// WarnKeep: Warn quotes an app's or a device's text and is drawn on one
	// line as a line of Quotes is, its last WarnKeep characters the
	// system's; absent, Warn is wrapped. WarnSpans: the texts it quotes,
	// as a FrameQuote's Spans.
	WarnKeep  *int     `json:"warn_keep,omitempty"`
	WarnSpans [][2]int `json:"warn_spans,omitempty"`
	// Scrolled: a dialog's, to a renderer with "scrolled": how many lines
	// of its body the arrow keys have scrolled out above, where it does
	// not show whole (dialogscroll.go).
	Scrolled *int `json:"scrolled,omitempty"`
}

// FrameQuote: line (an index in the overlay's lines) quotes an app's or the
// store's text and is drawn on one line: where it is too long, what comes
// before its last keep characters (the system's: a closing quote mark, a
// quantity, the app's ID) ends in "…", and those stay. Spans, the
// characters [from, to) of each text it quotes, let a renderer wrap it
// instead, never starting a line inside a quoted text or at its start
// (canvas.WrapQuote); one that does not know them draws it on one line.
type FrameQuote struct {
	Line  int      `json:"line"`
	Keep  int      `json:"keep,omitempty"`
	Spans [][2]int `json:"spans,omitempty"`
}

type FrameMenuItem struct {
	Header bool   `json:"header,omitempty"`
	Text   string `json:"text"`
	Key    string `json:"key,omitempty"`
	Sel    bool   `json:"sel,omitempty"`
}

// Pixel sizes requested from the media service for the pixel renderer.
const (
	mediaW, mediaH = 192, 144
	pipW, pipH     = 64, 48
)

// Frame describes the current screen for device d. Call it after Render, so
// the text layout it derives scroll intent from is current.
func (c *Core) Frame(d Device) *Frame { return c.frame(d, nil) }

// frame is Frame with its nodes in body's array when that is big enough
// (Push's, which sends a frame and drops it).
func (c *Core) frame(d Device, body []FrameNode) *Frame {
	c.wantGUI, c.frameSurfs, c.wantWeb = map[string]bool{}, map[string]bool{}, map[string]webWant{}
	c.probing.frames++
	defer c.reconcileSubs()
	defer c.reconcileWeb()
	defer c.dropThumbs()
	defer c.photos.frame()
	a := c.current()
	v := a.top()
	f := &Frame{T: "frame", Focus: -1, Scroll: FrameScroll{Frac: -1}, Status: c.frameStatus(), Body: []FrameNode{}, Theme: c.settings.Theme}
	c.noteSignal(f.Status)
	c.lookFrame(f)
	f.Lang = c.frameLang()
	f.Title = a.M.Name
	f.Soft[0] = tr.T("Options")
	if v == nil {
		f.Loading, f.Skeleton = tr.T("Starting “%s”…", a.M.Name), true
	} else {
		c.framePage(f, a, v, d, body)
		c.viewSeen()
	}
	if c.keylock && !c.anyCall() {
		f.Soft = [3]string{tr.T("Unlock"), "", c.lockSoftRight()}
	}
	if _, n := c.imeTarget(); n != nil && c.ime.Active() {
		for _, r := range c.ime.Rows() {
			f.IME = append(f.IME, FrameIMERow{Items: r.Items, Sel: r.Sel, Active: r.Active, Numbered: r.Numbered, More: r.More})
		}
	}
	f.Keypad = c.frameKeypad()
	if c.toast != nil {
		f.Toast = c.toast.body
	}
	if b := c.bannerUp(); b != nil {
		f.Banner = []string{b.title, b.body}
	}
	if len(c.overlays) > 0 {
		top := c.overlays[len(c.overlays)-1]
		f.Overlay = top.frame(c)
		c.dialogFrame(top, f.Overlay)
	}
	if p := c.BootProgress(); p >= 0 {
		f.Boot = &FrameBoot{Progress: p, Brand: Brand}
	}
	if c.factory != nil {
		c.factoryFrame(f)
		return f
	}
	if a.system && v != nil && v.S.ID == "sys.idle" {
		in := c.idleInfo()
		f.Idle = &FrameIdle{Time: in.Time, Date: in.Date, Operator: in.Operator, Lines: in.Lines, Hint: c.idleHint(),
			Wallpaper: c.wallpaperFrame()}
		if f.Idle.Lines == nil {
			f.Idle.Lines = []string{}
		}
	}
	f.Drag = c.frameDrag(f, a, v, d)
	return f
}

// framePage puts page v of app a into f as a frame shows it: its screen,
// title, body (in body's array when that is big enough), focus, scroll and
// soft keys. v keeps which of its nodes each of the frame's is (the
// touches', the layout's and the drags').
func (c *Core) framePage(f *Frame, a *App, v *View, d Device, body []FrameNode) {
	var shown []anchor
	if v.anchors.updated {
		shown, v.anchors.updated = c.laidShown(v), false
	}
	f.Screen = fmt.Sprintf("%s/%s", a.M.ID, v.S.ID)
	f.Title = v.S.Title
	f.Layout, f.Busy, f.Secure = v.S.Layout, v.S.Busy, v.S.Secure
	if f.Body = body[:0]; cap(body) < len(v.S.Body) {
		f.Body = make([]FrameNode, 0, len(v.S.Body))
	}
	v.frameIDs, v.frameBody = v.frameIDs[:0], v.frameBody[:0]
	full := c.webFull(a, v)
	for i := 0; i < len(v.S.Body); i++ {
		n := &v.S.Body[i]
		if full >= 0 && i != full {
			continue
		}
		if v.S.Columns > 1 && isTile(n) {
			_, end := tileRun(v.S.Body, i)
			g := FrameNode{Kind: "grid", Columns: v.S.Columns, Sel: -1, Tiles: make([]FrameTile, 0, end-i)}
			for k := i; k < end; k++ {
				if v.S.Body[k].ID == v.focus {
					g.Sel, g.Focused = k-i, true
				}
			}
			var photos []*mediaItem
			for k := i; k < end; k++ {
				t := &v.S.Body[k]
				focused := t.ID == v.focus
				ft := FrameTile{ID: t.ID, Icon: t.Icon, Image: c.iconImage(a, t), Title: t.Title, Badge: t.Badge, Focused: focused}
				if ft.Icon == "" && ft.Image == "" {
					ft.Subtitle = t.Subtitle
				}
				if it := c.media.get(t.Src); t.Src != "" && it != nil && c.mediaAllowed(a, it) {
					// A photo grid: the system draws the photo, the app names it.
					ft.Photo, ft.Title = true, ""
					if thumbShown(k-i, g.Sel, v.S.Columns) {
						ft.Pixels = c.thumbFrame(it, v.S.Columns)
					}
					if photos == nil {
						photos = make([]*mediaItem, end-i)
					}
					photos[k-i] = it
				}
				g.Tiles = append(g.Tiles, ft)
			}
			if photos != nil {
				c.aheadThumbs(fmt.Sprintf("%s#%d", f.Screen, i), photos, g.Sel, v.S.Columns)
			}
			if g.Focused {
				f.Focus = len(f.Body)
			}
			ids := make([]string, 0, end-i)
			for k := i; k < end; k++ {
				ids = append(ids, v.S.Body[k].ID)
			}
			v.frameIDs, v.frameBody = append(v.frameIDs, ids), append(v.frameBody, i)
			f.Body = append(f.Body, g)
			i = end - 1
			continue
		}
		fn, ok := c.frameNode(n, v, d)
		if !ok {
			continue
		}
		fn.ID, fn.IconImage = n.ID, c.iconImage(a, n)
		if fn.Focused {
			f.Focus = len(f.Body)
		}
		v.frameIDs, v.frameBody = append(v.frameIDs, []string{n.ID}), append(v.frameBody, i)
		f.Body = append(f.Body, fn)
	}
	v.frameScreen, v.frameFocus, v.frameNodes = f.Screen, f.Focus, len(f.Body)
	f.Scroll = scrollIntent(v)
	if k := &v.anchors; v.dragged {
		off := v.dragOff
		f.Scroll.Offset = &off
		f.Scroll.Anchor, k.drag = frameAnchor(v, k.drag, shown)
		k.keys = nil
	} else {
		k.drag = nil
		f.Scroll.Anchor = c.keysAnchor(v, f, shown)
	}
	f.Soft[1], f.Soft[2] = c.softLabels(v)
	if full >= 0 {
		f.Fullscreen, f.Title, f.Soft = true, "", [3]string{}
	}
}

// submitLabel names what OK does in an input: its submit action (Call)
// when the page declares it, else Send.
func submitLabel(v *View, n *ui.Node) string {
	if act := pageAction(v, n.Submit); act != nil {
		return act.Label
	}
	return tr.T("Send")
}

// iconImage resolves the app icon for system screens that list apps
// ("app:<id>"), their notifications ("n:<i>") or a call ("call:<id>").
func (c *Core) iconImage(a *App, n *ui.Node) string {
	if !a.system {
		return ""
	}
	if id, ok := strings.CutPrefix(n.ID, "app:"); ok {
		if x := c.appByID(id); x != nil {
			return x.M.IconPath()
		}
	}
	if strings.HasPrefix(n.ID, "call:") {
		if d := c.appByID(appDialer); d != nil {
			return d.M.IconPath()
		}
		return ""
	}
	if f, ok := strings.CutPrefix(n.ID, "folder:"); ok {
		p := filepath.Join(filepath.Dir(c.cfg.AppsDir), "icons", "folder-"+f+".png")
		if _, err := os.Stat(p); err == nil {
			return p
		}
		return ""
	}
	if s, ok := strings.CutPrefix(n.ID, "n:"); ok {
		if i, err := strconv.Atoi(s); err == nil && i >= 0 && i < len(c.notifs) {
			return c.notifs[i].app.M.IconPath()
		}
	}
	return ""
}

func (c *Core) frameStatus() FrameStatus {
	pw := c.shownPower()
	s := FrameStatus{Time: c.clockText(c.shownNow()), Net: tr.T("No service"), Battery: pw.Level, Charging: pw.Charging, Locked: c.keylock}
	if c.settings.Airplane {
		s.Net = airplaneMark
	} else if n := c.simNet(); n != "" {
		s.Net = n
	} else if c.tel != nil && c.tel.Registered {
		s.Net, s.Signal, s.VoLTE = c.netLabel(), c.shownSignal(), c.volte()
	}
	s.IME = c.inputMode()
	s.Mid, s.MidKind = c.statusMid()
	s.Percent, s.Location, s.Speed = !c.settings.HidePercent, c.locating(), c.speedText()
	s.LocationBg = s.Location && c.locatingBg()
	s.VPN = c.vpnUp()
	s.Hotspot = c.hotspot.on
	s.Saver, s.BatteryUnknown = c.saverMarked(), pw.Unknown
	s.Wifi, s.WifiSignal = c.wifiShown()
	if m := c.soundMode(); m != ui.SoundRing {
		s.Sound = m
	}
	s.Storage = c.storageMark()
	s.Torch = c.torch.on
	return s
}

// statusMid is the middle of the status bar and its kind: a call in progress
// (VoIP or cellular) when its screen is not showing, the microphone in use,
// keys the computer is injecting (devlink), the apps using the location in
// the background, the trusted-UI marker, a clock not known since boot, or
// a developer option keeping the phone awake. The location in use is an
// icon at the right (FrameStatus.Location).
func (c *Core) statusMid() (mid, kind string) {
	for _, ci := range c.calls {
		if c.fg != ci.app || !ci.onCallScreen(c) {
			mid, kind = tr.T("● Call %s", clock(time.Since(ci.started))), "call"
		}
	}
	if s := c.cellStatus(); s != "" && !c.cellOnScreen() {
		mid, kind = s, "call"
	}
	if mid == "" && c.recording() {
		mid, kind = tr.T("● Microphone"), "mic"
	}
	if mid == "" && c.injecting() {
		mid, kind = tr.T("● Keys from the computer"), "input"
	}
	if bg := c.locBgUsers(); mid == "" && len(bg) == 1 {
		mid, kind = tr.T("● %s · location in the background", bg[0].M.Name), "location"
	} else if mid == "" && len(bg) > 1 {
		mid, kind = tr.T("● %d apps · location in the background", len(bg)), "location"
	}
	for _, o := range c.overlays {
		if _, ok := o.(*authOverlay); ok {
			mid, kind = tr.T("■ Secure mode"), "secure"
		}
	}
	if t := c.clockStatus(); mid == "" && t != "" {
		mid, kind = t, "clock"
	}
	if t := c.awakeStatus(); mid == "" && t != "" {
		mid, kind = t, "awake"
	}
	if c.factory != nil {
		mid, kind = tr.T("■ Factory mode"), "factory"
	}
	return mid, kind
}

func (c *Core) softLabels(v *View) (center, right string) {
	if n := v.focused(); n != nil {
		switch {
		case n.Kind == ui.KindInput && (c.imeComposing(v, n) || c.imeAssocPicks(v, n)):
			center = tr.T("Pick")
		case n.Kind == ui.KindInput && n.Submit != "":
			center = submitLabel(v, n)
		case n.PrimaryAction() != nil:
			center = n.PrimaryAction().Label
		case len(n.Actions) > 0:
			center = tr.T("Menu")
		}
	} else if act := pageAction(v, v.S.Center); act != nil {
		center = act.Label
	}
	if act := pageAction(v, v.S.Right); act != nil {
		right = act.Label
	}
	return center, right
}

// scrollIntent translates the text layout's scroll state into proportions.
func scrollIntent(v *View) FrameScroll {
	s := FrameScroll{Frac: -1}
	total := 0
	for _, g := range v.geom {
		total = max(total, g[0]+g[1])
	}
	if m := total - v.bodyH; m > 0 && v.bodyH > 0 {
		s.Pos = math.Min(1, float64(v.scroll)/float64(m))
	} else {
		s.Pos = v.ppos
	}
	if g, ok := v.geom[v.indexOf(v.focus)]; ok && v.bodyH > 0 && g[1] > v.bodyH {
		s.Frac = math.Max(0, math.Min(1, float64(v.scroll-g[0])/float64(g[1]-v.bodyH)))
	}
	if v.pixel {
		s.Frac = v.pfrac
	}
	return s
}

// Layout is the geometry a renderer reports for the frame it laid out
// ("layout", 23-renderer-protocol.md §3), in logical pixels.
type Layout struct {
	Screen string  `json:"screen"`
	Area   float64 `json:"area"`
	Offset float64 `json:"offset"`
	// Top: where on the frame a node's y of 0 is drawn, the offset not
	// taken off (phone-paint's; the selftest's touch steps aim with it).
	Top float64 `json:"top,omitempty"`
	// Left, Width: the body's nodes across the frame; Content: their
	// height, the gaps in (a drag scrolls it to Content - Area at most).
	Left    float64      `json:"left,omitempty"`
	Width   float64      `json:"width,omitempty"`
	Content float64      `json:"content,omitempty"`
	Nodes   []LayoutNode `json:"nodes"`
	// Keys: the on-screen keypad's keys on the frame (the touch steps aim
	// at them).
	Keys []LayoutKey `json:"keys,omitempty"`
	// Frame: the number of the frame it is of, by the renderer's count of
	// the frames and patches it was sent (the message's n); 0 from one
	// that does not say.
	Frame int `json:"-"`
}

// LayoutDialog is the body of the dialog a frame shows, where the Shell
// scrolls it, as the renderer laid it out ("layout"'s "dialog"): how many
// lines it has and how many show at once.
type LayoutDialog struct {
	Lines int `json:"lines"`
	Shown int `json:"shown"`
}

type LayoutKey struct {
	ID string  `json:"id"`
	X  float64 `json:"x"`
	Y  float64 `json:"y"`
	W  float64 `json:"w"`
	H  float64 `json:"h"`
}

type LayoutNode struct {
	Y float64 `json:"y"`
	H float64 `json:"h"`
	// Chars: the focused field's characters as drawn; nil from a renderer
	// that does not say, and while a word is composed at its caret.
	Chars *LayoutChars `json:"chars,omitempty"`
}

// LayoutChars is where a field's characters are drawn: X[k] is the x on
// the frame of the boundary before character From+k of its value (in
// runes, a password's dots), up to the end of the last one shown whole;
// those before From are scrolled out on the left, those after it out on
// the right.
type LayoutChars struct {
	From int       `json:"from"`
	X    []float64 `json:"x"`
}

// pixelGeometry is the body area and the focused node's height as the
// renderer laid them out, when the renderer is the screen (kms) and its
// geometry is of the frame the view last sent.
func (c *Core) pixelGeometry(v *View) (area, h float64, ok bool) {
	l := c.layout
	if l == nil || c.renderer == nil || !c.renderer.Has("kms") || !c.renderer.Has("layout") {
		return 0, 0, false
	}
	if l.Screen != v.frameScreen || len(l.Nodes) != v.frameNodes || v.frameFocus < 0 || v.frameFocus >= len(l.Nodes) {
		return 0, 0, false
	}
	return l.Area, l.Nodes[v.frameFocus].H, true
}

// pixelPage steps page v, where nothing takes the focus, through as
// pixelScroll a tall focused node, by the geometry of the renderer that
// is the screen: the text layout shows all of v, so its scroll.pos would
// keep a smaller panel at the page's top. false where the text layout
// scrolls v, that renderer has not laid it out, or its end is reached.
func (c *Core) pixelPage(v *View, dir int) bool {
	l := c.layout
	if l == nil || c.renderer == nil || !c.renderer.Has("kms") || !c.renderer.Has("layout") ||
		l.Screen != v.frameScreen || len(l.Nodes) != v.frameNodes || v.shownScroll(math.MaxInt32) > 0 {
		return false
	}
	f, ok := pixelScroll(v.ppos, l.Area, l.Content, dir)
	if ok {
		v.ppos = f
	}
	return ok
}

// pixelScroll steps through a focused node taller than the area: 80% of
// the area per key, so a line stays on screen from one step to the next.
// false: the node is not tall, or its end is reached (focus moves on).
func pixelScroll(frac, area, h float64, dir int) (float64, bool) {
	if h <= area || area <= 0 {
		return frac, false
	}
	step := 0.8 * area / (h - area)
	switch {
	case dir > 0 && frac < 1:
		return math.Min(1, frac+step), true
	case dir < 0 && frac > 0:
		return math.Max(0, frac-step), true
	}
	return frac, false
}

func (c *Core) frameNode(n *ui.Node, v *View, d Device) (FrameNode, bool) {
	fn := FrameNode{Kind: n.Kind, Style: n.Style, Sel: -1, Focused: n.ID != "" && n.ID == v.focus && n.Focusable()}
	switch n.Kind {
	case ui.KindSection, ui.KindText, ui.KindButton:
		fn.Text = n.Text
	case ui.KindItem:
		fn.Title, fn.Subtitle, fn.Trailing, fn.Badge, fn.Icon, fn.Wrap = n.Title, n.Subtitle, n.Trailing, n.Badge, n.Icon, n.Wrap
		if n.Wifi != nil {
			if c.renderer != nil && c.renderer.Has("wifi") {
				fn.Wifi = &ui.WifiIcon{Bars: min(max(n.Wifi.Bars, 0), 4), Secured: n.Wifi.Secured}
			} else if fn.Trailing == "" {
				fn.Trailing = wifiRowBars(n.Wifi)
			}
		}
		if n.Role == ui.RoleSwitch {
			if on := n.Checked; c.renderer != nil && c.renderer.Has("switch") {
				fn.Switch = &on
			} else if fn.Trailing == "" {
				fn.Trailing = switchText(on)
			}
		}
		if n.Style == ui.StyleBubbleIn || n.Style == ui.StyleBubbleOut {
			fn.Kind, fn.Out = "bubble", n.Style == ui.StyleBubbleOut
		}
		if n.Src != "" || n.Thumb != nil {
			fn.Image = c.frameImage(n.Src, n.Thumb, max(2, n.Rows), n.Secure)
		}
	case ui.KindInput:
		fn.Placeholder, fn.Secret = n.Placeholder, n.Secret
		var at func(int) int
		fn.Value, at = shownText(n, c.inputText(v, n))
		if !n.Secret && fn.Focused && c.imeComposing(v, n) {
			fn.Preedit = c.ime.Preedit()
		}
		if fn.Focused {
			e := v.edit(n.ID)
			fn.CaretBack = at(len([]rune(e.text))) - at(e.caret)
			if from, to, ok := e.selection(); ok {
				fn.Selection = []int{at(from), at(to)}
			}
		}
	case ui.KindImage:
		fn.Label = n.Label
		var lone bool
		if fn.Image, lone = c.loneFrame(v, n); !lone {
			fn.Image = c.frameImageTurned(n.Src, n.Thumb, n.Rows, n.Turn, n.Secure, false)
		}
	case ui.KindCanvas:
		// Renderers draw it as the picture it is.
		fn.Kind, fn.Label = ui.KindImage, n.Label
		if n.Canvas != nil {
			fn.Image = frameCanvas(n.Canvas)
		}
	case ui.KindMedia:
		fn.Label, fn.Waiting = n.Label, tr.T("Connecting…")
		a := c.current()
		w, h := mediaW, mediaH
		if p := c.players[n.Stream]; p != nil {
			// A video at the size it was decoded for this screen.
			w, h, fn.Waiting = p.w, p.h, tr.T("Opening…")
		}
		if c.streamShown(a, n.Stream) {
			fn.Image = c.frameStream(n.Stream, w, h, n.Secure)
		}
		if n.Pip != "" && c.streamShown(a, n.Pip) {
			fn.Pip = c.frameStream(n.Pip, pipW, pipH, n.Secure)
		}
	case ui.KindDoc:
		fn.Doc = c.frameDoc(v, n, d.DocCols)
	case ui.KindWeb:
		c.webFrameNode(n, v, &fn)
	case ui.KindProgress:
		fn.Text, fn.Trailing, fn.Fraction = n.Text, n.Trailing, clampFrac(n.Fraction)
	default:
		return fn, false
	}
	return fn, true
}

func clampFrac(f float64) float64 { return math.Max(0, math.Min(1, f)) }

func encodeRGB(w, h int, pix []byte, secure, pixelated bool) *FrameImage {
	return &FrameImage{W: w, H: h, RGB: base64.StdEncoding.EncodeToString(pix), Secure: secure, Pixelated: pixelated}
}

// frameImage mirrors imageCanvas at pixel resolution; thumb stands in for
// a picture src does not show.
func (c *Core) frameImage(src string, thumb *ui.Thumb, rows int, secure bool) *FrameImage {
	return c.frameImageTurned(src, thumb, rows, 0, secure, false)
}

// frameImageTurned is frameImage with a photo turned by turn quarter
// turns clockwise (ui.Node's Turn); ahead: a picture beside the one shown
// (photoImage).
func (c *Core) frameImageTurned(src string, thumb *ui.Thumb, rows, turn int, secure, ahead bool) *FrameImage {
	if f := c.frameSrc(src, rows, turn, secure, ahead); f != nil || thumb == nil {
		return f
	}
	w, h := photoBox(rows)
	return frameThumb(thumb, w, h, secure)
}

// photoBox is what a photo is drawn in for an image node of rows rows.
func photoBox(rows int) (int, int) {
	if rows > 0 {
		return 240, min(240, rows*20)
	}
	return 240, 180
}

func (c *Core) frameSrc(src string, rows, turn int, secure, ahead bool) *FrameImage {
	switch {
	case isCode(src):
		if k := codeOf(src); k != nil {
			return k.frame(secure)
		}
		return nil
	case strings.HasPrefix(src, ui.MediaPrefix):
		w, h := photoBox(rows)
		return c.photoImage(src, w, h, turn, secure, ahead)
	case strings.HasPrefix(src, ui.ImagePrefix):
		if p := c.appPicture(src); p != nil {
			w, h := photoBox(rows)
			return p.frameAt(w, h, secure)
		}
		return nil
	case strings.HasPrefix(src, ui.ContactPhotoPrefix):
		f := c.contactPhotoRGB(src, min(240, max(2, rows)*20))
		if f == nil {
			return nil
		}
		return &FrameImage{W: f.W, H: f.H, RGB: f.RGB, Secure: secure}
	case strings.HasPrefix(src, "gen:"):
		h := fnv.New32a()
		h.Write([]byte(src))
		seed := float64(h.Sum32()%1000) / 1000
		w, ht := 160, 80
		if rows > 0 {
			ht = min(160, rows*20)
		}
		pix := make([]byte, w*ht*3)
		for j := 0; j < ht; j++ {
			for i := 0; i < w; i++ {
				u, vv := float64(i)/float64(w), float64(j)/float64(ht)
				var col cv.RGB
				switch {
				case vv < 0.55+0.1*math.Sin(u*6+seed*9):
					col = cv.RGB{R: uint8(80 + 100*seed), G: uint8(140 + 60*vv), B: 230}
				case math.Hypot(u-0.7-0.2*seed, vv-0.3) < 0.12:
					col = cv.RGB{R: 250, G: 220, B: 90}
				default:
					col = cv.RGB{R: uint8(40 + 80*seed), G: uint8(120 + 60*u), B: uint8(60 + 40*vv)}
				}
				k := (j*w + i) * 3
				pix[k], pix[k+1], pix[k+2] = col.R, col.G, col.B
			}
		}
		return encodeRGB(w, ht, pix, secure, false)
	}
	return nil
}

func (c *Core) frameStream(stream string, w, h int, secure bool) *FrameImage {
	key := fmt.Sprintf("%s@%dx%d", stream, w, h)
	if c.renderer != nil && c.renderer.Has("shm") {
		c.wantGUI["surf:"+key] = true
		sub := c.surfs[key]
		// One for the renderer before: laid out for import or not, as
		// this one takes it, from the next subscription.
		if sub == nil || sub.Dmabuf != c.takesDmabufs() {
			return nil
		}
		seq, _ := sub.Seq()
		if seq == 0 {
			return nil
		}
		c.frameSurfs[key] = true
		return &FrameImage{W: w, H: h, Surface: key, Seq: seq, Secure: secure}
	}
	c.wantGUI[key] = true
	sub := c.subs[key]
	if sub == nil {
		return nil
	}
	f, _ := sub.Latest()
	if f == nil {
		return nil
	}
	return encodeRGB(f.W, f.H, f.Pix, secure, false)
}

// takesDmabufs: the renderer reads media surfaces laid out for import and
// imports their slots as dmabufs (feature "dmabuf", 23-renderer-protocol.md
// §4.3).
func (c *Core) takesDmabufs() bool {
	return c.renderer != nil && c.renderer.Has("shm") && c.renderer.Has("dmabuf")
}

func hexColor(c cv.RGB) string { return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B) }

// frameDoc reuses the document renderer at the pixel renderer's monospace
// width, so line breaking, kinsoku and Mermaid diagrams match exactly.
func (c *Core) frameDoc(v *View, n *ui.Node, cols int) [][]FrameRun {
	v.docCols = cols
	res := c.laidDoc(n.Text, cols, docPans(v, n))
	out := make([][]FrameRun, 0, len(res.lines))
	for y := range res.lines {
		runs := []FrameRun{}
		col := 0
		for _, sr := range res.shown(y, v.pan) {
			bg := ""
			if sr.st.BG != colBG {
				bg = hexColor(sr.st.BG)
			}
			w := cv.StringWidth(string(sr.r))
			r := FrameRun{Text: string(sr.r), Col: col, Width: w, Box: isBoxRune(sr.r), FG: hexColor(sr.st.FG), BG: bg,
				Bold: sr.st.Bold, Italic: sr.st.Italic, Under: sr.st.Under}
			col += w
			if k := len(runs) - 1; k >= 0 && runs[k].Box == r.Box && runs[k].FG == r.FG && runs[k].BG == r.BG &&
				runs[k].Bold == r.Bold && runs[k].Italic == r.Italic && runs[k].Under == r.Under {
				runs[k].Text += r.Text
				runs[k].Width += w
				continue
			}
			runs = append(runs, r)
		}
		out = append(out, runs)
	}
	return out
}

func isBoxRune(r rune) bool {
	return r >= 0x2500 && r <= 0x257f || strings.ContainsRune("▲△▼▽▶▷►◀◁◄", r)
}
