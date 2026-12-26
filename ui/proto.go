// Package ui defines phone.Ui v0: the semantic UI protocol between apps and
// the system shell. Apps describe content and the actions each element
// supports; the shell owns focus, keys, menus, rendering and system dialogs.
//
// Transport: one JSON object per line over the socket the shell hands to the
// app process (fd 3, see PHONE_UI_FD). Any language that can read and write
// JSON lines can implement an app.
package ui

import "encoding/json"

const Proto = "phone.ui/0"

// Node kinds.
const (
	KindText    = "text"
	KindSection = "section"
	KindItem    = "item"
	KindInput   = "input"
	KindButton  = "button"
	KindImage   = "image"
	KindMedia   = "media"
	// KindDoc carries Markdown in Text; the system renders it (headings, lists,
	// quotes, code, tables, links) in every renderer, so rich documents need
	// no browser. Links become menu actions "link:N" with the URL as value.
	KindDoc = "doc"
	// KindProgress is a bar filled to Fraction (0-1) with an optional label
	// in Text and a right-hand note in Trailing (playback, downloads, updates).
	KindProgress = "progress"
	// KindWeb shows the web page at Src (http or https) as it is: the
	// system runs the web view (WPE WebKit) in a sandbox of its own and the
	// page reaches the screen as a media surface. With focus, the arrow
	// keys move between the page's links and controls, OK activates, back
	// goes back in the page's history. Pages call phone.call(cap, args)
	// under the app's permissions and their origin. Without a pixel
	// renderer the node shows the page's title and address.
	KindWeb = "web"
	// KindCanvas is drawn by the app (the exception tier for games, maps,
	// charts): shapes in Canvas, which the system paints in every renderer.
	KindCanvas = "canvas"
)

// Canvas holds shapes in a W×H grid of the app's own units (at most
// MaxCanvasSide each way, MaxCanvasOps shapes), painted over Bg. Text stays
// in ordinary nodes next to it, which every renderer, search and the input
// method understand. With Keys, a focused canvas gets the keys (OK, arrows,
// digits, * and #, letters) as "key" actions with the key in Value instead
// of moving the focus; back, the soft keys and the end key stay the system's.
type Canvas struct {
	W    int      `json:"w"`
	H    int      `json:"h"`
	Bg   string   `json:"bg,omitempty"`
	Ops  []DrawOp `json:"ops,omitempty"`
	Keys bool     `json:"keys,omitempty"`
}

// DrawOp is one shape: "rect" (X, Y, W, H), "line" (X, Y to X2, Y2),
// "circle" (centre X, Y, radius R), "dot" (X, Y) or "poly" (Pts: x0, y0,
// x1, y1, ...). Color is "#rrggbb"; Fill fills a rect, circle or poly
// instead of outlining it; Width is a line's thickness in units (1).
type DrawOp struct {
	Op    string `json:"op"`
	X     int    `json:"x,omitempty"`
	Y     int    `json:"y,omitempty"`
	W     int    `json:"w,omitempty"`
	H     int    `json:"h,omitempty"`
	X2    int    `json:"x2,omitempty"`
	Y2    int    `json:"y2,omitempty"`
	R     int    `json:"r,omitempty"`
	Pts   []int  `json:"pts,omitempty"`
	Color string `json:"color"`
	Fill  bool   `json:"fill,omitempty"`
	Width int    `json:"width,omitempty"`
}

const (
	MaxCanvasSide = 320
	MaxCanvasOps  = 4000
	// ActionKey is the action a canvas with Keys sends for a key press.
	ActionKey = "key"
	// CodeAwakeSecs: how long a Bright code keeps the screen on after the
	// last key.
	CodeAwakeSecs = 120
	// BarMaxLen: the most characters a "bar:" code (Code 128) holds.
	BarMaxLen = 32
)

// Action groups. The "global" group is owned by the shell and never sent by apps.
const (
	GroupItem   = "item"
	GroupPage   = "page"
	GroupDanger = "danger"
)

type Action struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Key     string `json:"key,omitempty"`
	Primary bool   `json:"primary,omitempty"`
	Group   string `json:"group,omitempty"`
	Confirm string `json:"confirm,omitempty"`
	// Hidden actions only answer their key (a calculator's digits); they
	// are left out of menus and the command palette.
	Hidden bool `json:"hidden,omitempty"`
	// Input: on a notification, the action asks for text first (a quick
	// reply) on a system screen; this is the input's placeholder, and the
	// text comes back in the notif_action message's Text.
	Input string `json:"input,omitempty"`
	// Checked: of a node whose actions are the values to choose from (a
	// setting's, none primary, so OK opens the menu), the one in force; the
	// menu marks it and opens on it.
	Checked bool `json:"checked,omitempty"`
}

// ChoiceMenuMax is the most values of a choice row (Action.Checked) the
// system lists beside the row; a row of more opens the Options menu, and
// the SDKs give it a page of its own instead (sdk.ChoiceRow).
const ChoiceMenuMax = 8

type Node struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`

	Text  string `json:"text,omitempty"`
	Style string `json:"style,omitempty"`

	Title    string `json:"title,omitempty"`
	Subtitle string `json:"subtitle,omitempty"`
	Trailing string `json:"trailing,omitempty"`
	Badge    string `json:"badge,omitempty"`
	Icon     string `json:"icon,omitempty"`
	// Wifi (KindItem): a Wi-Fi network's signal, drawn as the row's icon
	// like the status bar's (a fan with Bars of it lit, a lock on it for a
	// secured network); where the renderer does not draw it, the bars are
	// trailing text.
	Wifi *WifiIcon `json:"wifi,omitempty"`
	// Wrap (KindItem): the row's title and subtitle wrap onto more lines
	// rather than end in "…": text read whole (a payee, a notification's
	// message); where the renderer does not wrap them, they are cut.
	Wrap bool `json:"wrap,omitempty"`

	Value       string `json:"value,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	Secret      bool   `json:"secret,omitempty"`
	Submit      string `json:"submit,omitempty"`
	Clear       bool   `json:"clear,omitempty"`
	// Keyboard hints the input method: "" (text), "number", "phone" (digits
	// bypass pinyin), "email" or "url" (start in English); "date" and
	// "time" are the system's date and time fields.
	Keyboard string `json:"keyboard,omitempty"`
	// Accept is what a "number" or "phone" input takes besides the digits
	// (and a phone number's * # +): the alarm's "+" for minutes from now,
	// an amount's decimal point. The system's on-screen keypad has a key
	// for each of the first four, typed in one press; what is typed is not
	// checked against it.
	Accept string `json:"accept,omitempty"`
	// Live inputs send a "changed" action on every edit (search as you
	// type); others report their value only with an action.
	Live bool `json:"live,omitempty"`

	Src    string `json:"src,omitempty"`
	Stream string `json:"stream,omitempty"`
	Pip    string `json:"pip,omitempty"`
	Rows   int    `json:"rows,omitempty"`
	Label  string `json:"label,omitempty"`
	Secure bool   `json:"secure,omitempty"`
	// Prev and Next (KindImage): the Src of the picture ← and → put in its
	// place (the page's "left" and "right" actions), which a finger
	// dragging it sideways on a touch phone brings in beside it.
	Prev string `json:"prev,omitempty"`
	Next string `json:"next,omitempty"`
	// Turn (KindImage showing a photo of the media library, and its Prev
	// and Next): the system draws the photo turned that many quarter turns
	// clockwise, a viewer's following orientation.watch (OrientationTurn).
	Turn int `json:"turn,omitempty"`
	// Bright (KindImage with a "qr:" or "bar:" code) marks a code shown to
	// a scanner, such as a payment code: while it is on the screen in front
	// the system lights the screen fully and keeps it on, CodeAwakeSecs at
	// most after the last key.
	Bright bool `json:"bright,omitempty"`
	// Thumb (KindImage, and an item's or a bubble's Src) is drawn blurred
	// where the picture goes while Src shows none (an app's picture not
	// put yet), in the same frame as the node's text.
	Thumb *Thumb `json:"thumb,omitempty"`
	// Keep (KindWeb): the IDs of web nodes of the same page that are not in
	// its body but whose pages stay open while this node is on the app's
	// stack, hidden as under another page (a browser's other pages): an
	// update showing one of them shows its page as it was, not loaded
	// again.
	Keep []string `json:"keep,omitempty"`
	// Windows (KindWeb): the app opens the page's new windows itself (a
	// link to a new window, window.open, after the user's OK or tap): each
	// comes as the "web" event's Window, and the node's page stays as it
	// was (a browser's new pages). Without it they open in the node's
	// page.
	Windows bool `json:"windows,omitempty"`
	// Scroll (KindWeb): how far down, in CSS pixels, the page at Src opens:
	// scrolled there once it has loaded, unless the user went on first (a
	// browser's page let go of, opened again where its web event's Scroll
	// last said). Only as the node's page opens or its Src changes.
	Scroll int `json:"scroll,omitempty"`

	Fraction float64 `json:"fraction,omitempty"`

	Canvas *Canvas `json:"canvas,omitempty"`

	Actions []Action `json:"actions,omitempty"`

	// Role is what the node is to the screen reader where its kind does
	// not say (a switch, a heading); Checked is a switch's, checkbox's or
	// radio button's state; A11yLabel is read instead of the node's text
	// (a symbol, an icon). The screen shows only an item's switch: its
	// state drawn as one at the row's end, so Trailing need not say it.
	Role      string `json:"role,omitempty"`
	Checked   bool   `json:"checked,omitempty"`
	A11yLabel string `json:"a11y_label,omitempty"`
}

// WifiIcon is a Wi-Fi network's mark on an item (Node.Wifi): Bars 0-4,
// as WifiNet.Signal.
type WifiIcon struct {
	Bars    int  `json:"bars"`
	Secured bool `json:"secured,omitempty"`
}

// Thumb is a picture's inline thumbnail: Hash is its ThumbHash in base64
// (about 25 bytes, any ThumbHash library makes it; media/thumbhash), W and
// H the picture's size, which only the aspect ratio is taken from (the
// hash's own is rough; without them it is used).
type Thumb struct {
	Hash string `json:"hash"`
	W    int    `json:"w,omitempty"`
	H    int    `json:"h,omitempty"`
}

// Node roles (Node.Role).
const (
	RoleSwitch   = "switch"
	RoleCheckbox = "checkbox"
	RoleRadio    = "radio"
	RoleButton   = "button"
	RoleLink     = "link"
	RoleHeading  = "heading"
	// RoleLive: a line the screen reader says when it changes, the focus
	// elsewhere (a calculator's result, a status line).
	RoleLive = "live"
)

// Input keyboards (Node.Keyboard). KeyboardDate and KeyboardTime are the
// system's date and time fields: the value is "YYYY-MM-DD" or "HH:MM"
// (24-hour) both ways, whatever the user sees (the region's order of the
// parts with the weekday, the 12- or 24-hour clock); the system edits one
// part at a time (22-developer-api.md §3).
const (
	KeyboardText   = ""
	KeyboardNumber = "number"
	KeyboardPhone  = "phone"
	KeyboardEmail  = "email"
	KeyboardURL    = "url"
	KeyboardDate   = "date"
	KeyboardTime   = "time"
)

// Item styles.
const (
	StyleBubbleIn  = "bubble-in"
	StyleBubbleOut = "bubble-out"
	StyleTile      = "tile" // grid cell, see Screen.Columns
)

// Text styles.
const (
	StyleDim    = "dim"
	StyleAccent = "accent"
	StyleTitle  = "title"
	StyleOK     = "ok"
	StyleWarn   = "warn"
	StyleBig    = "big"
	// StyleDisplay is one line as large as the width allows (a calculator's
	// display, a player's title).
	StyleDisplay = "display"
)

// Screen layouts: where content shorter than the screen sits.
const (
	LayoutTop    = ""
	LayoutCenter = "center" // around the optical centre, a little below the middle (players)
	LayoutBottom = "bottom" // against the soft keys, under the thumb (calculators, keypads)
)

type Screen struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Body    []Node   `json:"body"`
	Actions []Action `json:"actions,omitempty"`
	Right   string   `json:"right,omitempty"`
	// Center is the page action OK runs while no element has focus (the
	// idle screen's Menu).
	Center string `json:"center,omitempty"`
	Focus  string `json:"focus,omitempty"`
	Bottom bool   `json:"bottom,omitempty"`
	// Columns lays consecutive "tile" items out as a grid (home screen,
	// calculator keys); arrows then move in two dimensions.
	Columns int `json:"columns,omitempty"`
	// Layout places content that does not fill the screen: LayoutTop,
	// LayoutCenter or LayoutBottom.
	Layout string `json:"layout,omitempty"`
	// Busy: the page is already the answer to what the user did and waits
	// for a service to finish it (a song starting, a message going out);
	// renderers turn a spinner at the end of its title (22-developer-api.md
	// §3.1).
	Busy bool `json:"busy,omitempty"`
	// Secure: the whole page is a secure screen (a bill, a bank card, a
	// chat), as a secure node is: no capture shows anything of it but the
	// status bar, and the app switcher leaves out its title
	// (22-developer-api.md §3).
	Secure bool `json:"secure,omitempty"`
	// View: while the page is the app's top page on the screen, the system
	// tells the app which of its nodes show (EventView, a ViewState) each
	// time that changes, once every ViewEveryMS at most; pages without it
	// are never told (22-developer-api.md §5; platform level 2).
	View bool `json:"view,omitempty"`
	// ViewFocus: so too which of its nodes has the focus (ViewState.Focus),
	// each time the focus moves; without View, only that (a preview of the
	// row the focus is on, 22-developer-api.md §5; platform level 2).
	ViewFocus bool `json:"view_focus,omitempty"`
}

// ViewState is EventView's value: of a page with Screen.View on the
// screen, the first and the last node with an ID that show, wholly or in
// part, in body order ("" when none does). The nodes between them show
// too. Focus: of a page with Screen.ViewFocus, the node with the focus
// ("" none).
type ViewState struct {
	Screen string `json:"screen"`
	First  string `json:"first"`
	Last   string `json:"last"`
	Focus  string `json:"focus,omitempty"`
}

// ViewEveryMS is the shortest time between two EventView of an app, in
// milliseconds: the system sends the latest of what changed meanwhile.
const ViewEveryMS = 100

type Notification struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind,omitempty"` // "" (message) | "call"
	Title   string   `json:"title"`
	Body    string   `json:"body,omitempty"`
	Actions []Action `json:"actions,omitempty"`
	// Thread is the conversation it is of, as a push's thread: the system
	// gives the notification a push shows the push's. notify.cancel@2
	// takes a thread's back at once. A system before platform level 2
	// ignores it.
	Thread string `json:"thread,omitempty"`
}

// Message types, app -> shell.
const (
	MsgHello   = "hello"
	MsgPush    = "push"
	MsgReplace = "replace"
	MsgUpdate  = "update"
	MsgPop     = "pop"
	MsgReset   = "reset"
	MsgToast   = "toast"
	MsgNotify  = "notify"
	MsgReq     = "req"
	MsgPong    = "pong" // answers ping with its value
	// MsgState hands over (in Data, at most MaxSavedState bytes of JSON) what
	// the app needs to rebuild its pages if the system ends it in the
	// background; a new process gets it back in start's Data.
	MsgState = "state"
	// MsgWithdrawCall takes down the incoming-call screen of the app's call
	// notification (Kind "call") with ID Value, its caller having hung up
	// before it was answered: a missed call (22-developer-api.md §3).
	MsgWithdrawCall = "withdraw_call"
)

// MaxSavedState bounds MsgState's Data.
const MaxSavedState = 64 << 10

// MaxScreenNodes is the most nodes a page keeps: the system cuts a longer
// one to its first MaxScreenNodes-1, with a line saying so.
const MaxScreenNodes = 1000

// Message types, shell -> app.
const (
	MsgStart       = "start"
	MsgAction      = "action"
	MsgPopped      = "popped"
	MsgLifecycle   = "lifecycle"
	MsgRes         = "res"
	MsgEvent       = "event"
	MsgNotifAction = "notif_action"
	// MsgPing checks the app is responsive: answer pong from the loop that
	// handles actions, so a stuck handler delays it (ANR detection).
	MsgPing = "ping"
	// MsgResync comes from a Shell that took over this connection after the
	// previous one crashed or restarted: send the page stack again (reset,
	// then push the rest). Requests the previous Shell had not answered get
	// no answer.
	MsgResync = "resync"
)

// Msg is the single envelope for every message in both directions; unused
// fields are omitted on the wire.
type Msg struct {
	T string `json:"t"`

	App string `json:"app,omitempty"`
	// Proto, in hello, is the oldest version the app speaks (what a system
	// that does not negotiate reads); in start, the one the system chose
	// (22-developer-api.md §2.1). Protos, in hello: every one it speaks.
	Proto  string   `json:"proto,omitempty"`
	Protos []string `json:"protos,omitempty"`

	Screen   *Screen           `json:"screen,omitempty"`
	ScreenID string            `json:"screen_id,omitempty"`
	Node     string            `json:"node,omitempty"`
	Action   string            `json:"action,omitempty"`
	Value    string            `json:"value,omitempty"`
	Fields   map[string]string `json:"fields,omitempty"`

	Text  string        `json:"text,omitempty"`
	Notif *Notification `json:"notif,omitempty"`
	State string        `json:"state,omitempty"`

	Req int    `json:"req,omitempty"`
	Cap string `json:"cap,omitempty"`
	// Origin names content the app hosts (e.g. a mini-program) on whose behalf
	// it asks; system dialogs show it next to the app name. Attribution only:
	// the app stays accountable and its own permissions still apply.
	Origin string `json:"origin,omitempty"`
	// Purposes go with Origin: why the hosted content asks for each runtime
	// permission, from its own manifest, shown in the system's dialog; the
	// host vouches for them as it does for Origin.
	Purposes map[string]string `json:"purposes,omitempty"`
	Args     json.RawMessage   `json:"args,omitempty"`
	OK       bool              `json:"ok,omitempty"`
	Err      string            `json:"err,omitempty"`
	Data     json.RawMessage   `json:"data,omitempty"`
	// FDs is how many open files travel with this message (SCM_RIGHTS on
	// the app's socket), e.g. the shared ring of an audio stream.
	FDs int `json:"fds,omitempty"`

	Event string `json:"event,omitempty"`
	// Net, in start: the net.state event that follows it, when the app
	// starts with one (it starts offline), for its runtime to take before
	// the app's start handler runs (22-developer-api.md §9.4).
	Net *NetState `json:"net,omitempty"`
}

// Focusable reports whether the shell gives keyboard focus to the node.
func (n *Node) Focusable() bool {
	switch n.Kind {
	case KindInput, KindButton, KindWeb:
		return true
	case KindItem, KindMedia, KindImage, KindDoc:
		return len(n.Actions) > 0
	case KindCanvas:
		return n.Canvas != nil && n.Canvas.Keys || len(n.Actions) > 0
	}
	return false
}

// PrimaryAction returns the action executed by OK, if any.
func (n *Node) PrimaryAction() *Action {
	for i := range n.Actions {
		if n.Actions[i].Primary {
			return &n.Actions[i]
		}
	}
	if n.Kind == KindButton && len(n.Actions) > 0 {
		return &n.Actions[0]
	}
	return nil
}
