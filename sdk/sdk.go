// Package sdk is the Go app SDK for phone.Ui. Apps describe screens and
// handle actions; they never draw, read raw keys or talk to services directly.
//
// Threading: handlers and Post callbacks run one at a time on the dispatch
// goroutine, so app state needs no locking. Call may be used from handlers;
// it blocks only the calling handler while responses keep flowing.
package sdk

import (
	"encoding/json"
	"errors"
	"log"
	"maps"
	"os"
	"os/signal"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

type ActionEvent struct {
	Screen string
	Node   string
	Action string
	Value  string
	Fields map[string]string
}

// ViewEvent: of page Screen (one with ui.Screen.View, the app's top page),
// the nodes First to Last show now (ui.ViewState); of one with
// ui.Screen.ViewFocus, Focus has the focus.
type ViewEvent struct {
	Screen string
	First  string
	Last   string
	Focus  string
}

type App struct {
	ID      string
	DataDir string
	// Platform is the system's ui.PlatformLevel: a capability of a higher
	// level (ui.CapLevels) answers "unknown capability" here.
	Platform int
	conn     *wire.Conn

	OnStart     func(arg string)
	OnAction    func(ActionEvent)
	OnPopped    func(screenID string)
	OnLifecycle func(state string)
	OnNotif     func(id, action string)
	// OnNotifText gets a notification action that asked for text (a quick
	// reply, ui.Action.Input) with what the user typed.
	OnNotifText func(id, action, text string)
	OnEvent     func(name, value string)
	// OnEventText gets an event that comes with a text, in place of
	// OnEvent: why (keepalive lost, ui.KeepaliveLostFull...).
	OnEventText func(name, value, text string)
	// OnView gets ui.EventView, in place of OnEvent: which nodes of a page
	// with ui.Screen.View show, which has the focus on one with
	// ui.Screen.ViewFocus. A system before platform level 2 never sends it.
	OnView func(ViewEvent)

	// OnResync runs after a new Shell took over the connection and the
	// page stack was sent again (apps with state outside pages refresh it);
	// not before OnStart: a Shell that took over before start sends it.
	OnResync func()

	// OnSave runs whenever the app leaves the foreground and returns what
	// it needs to rebuild its pages (JSON, at most ui.MaxSavedState bytes)
	// should the system end it in the background; a new process reads it
	// with Restore. What the user typed into a page comes back by itself
	// when the rebuilt page has the same screen ID. It runs again, after
	// OnEvent, when the system is about to end the app in the background
	// (ui.EventStopping).
	OnSave func() any
	saved  json.RawMessage

	// closed: the Shell has gone; Run finishes what is queued and returns.
	closed  chan struct{}
	mu      sync.Mutex
	next    int
	pending map[int]waiter
	// inbox: what the dispatch goroutine runs, in the order it came, under
	// mu: the Shell's messages, Go's answers where they came among them
	// (after the messages the Shell sent before them), Post's callbacks.
	// It has no bound: were the reader to wait for room while a handler
	// waits in Call, it would never read the Call's answer. wake: something
	// came.
	inbox []func()
	wake  chan struct{}
	// stack mirrors the pages the Shell holds, for a new Shell (MsgResync);
	// changed under mu.
	stack []ui.Screen
	// images: the pictures kept for a new Shell, in the order put, under
	// mu.
	images []*keptImage
	// purposes by origin (SetPurposes).
	purposes map[string]map[string]string

	// forms: the other majors the app speaks (ui.EnvTestForms). With any,
	// messages wait in held until start names the major (form: nil for
	// the SDK's own), under mu. started: start has come, with or without.
	forms   []ui.ProtoForm
	form    *ui.ProtoForm
	started bool
	held    []ui.Msg
	// gone: the connection has ended (under mu); no call is answered now.
	gone bool
}

const errConnLost = "connection lost"

// errTooLong: a message whose line, its newline included, would be longer
// than the Shell reads (wire.MaxLine); the Shell would end the app for it.
var errTooLong = errors.New("the message is over 4 MB")

type response struct {
	m     ui.Msg
	files []*os.File
}

// waiter is where a request's answer goes: to ch for a Call, which blocks
// for it; to run, on the dispatch goroutine in the answer's turn, for Go.
type waiter struct {
	ch  chan response
	run func(response)
}

func New() (*App, error) {
	fd, err := strconv.Atoi(os.Getenv("PHONE_UI_FD"))
	if err != nil {
		return nil, errors.New("PHONE_UI_FD not set: apps are started by phone-shell")
	}
	f := os.NewFile(uintptr(fd), "phone-ui")
	log.SetPrefix(os.Getenv("PHONE_APP_ID") + ": ")
	setClock(os.Getenv(ui.EnvClockOffset))
	// time.Local takes TZ the first time it is read: read it before a time
	// zone event can move TZ (setZone), so that it stays the start zone.
	_ = time.Local.String()
	return &App{
		ID: os.Getenv("PHONE_APP_ID"), DataDir: os.Getenv("PHONE_DATA_DIR"), Platform: platformLevel(os.Getenv(ui.EnvPlatform)),
		conn: wire.New(f), closed: make(chan struct{}), pending: map[int]waiter{},
		wake: make(chan struct{}, 1), forms: otherForms(os.Getenv(ui.EnvTestForms)),
	}, nil
}

// otherForms are the majors besides ui.ProtoMajor in env's forms.
func otherForms(env string) []ui.ProtoForm {
	var forms, out []ui.ProtoForm
	if env == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(env), &forms); err != nil {
		log.Printf("%s: %v", ui.EnvTestForms, err)
		return nil
	}
	for _, f := range forms {
		if f.Major >= 0 && f.Major != ui.ProtoMajor {
			out = append(out, f)
		}
	}
	return out
}

// hello is the app's hello: proto the oldest major it speaks (what a
// system that does not negotiate reads), protos all of them, newest first,
// when there is more than one (22-developer-api.md §2.1).
func (a *App) hello() ui.Msg {
	majors := []int{ui.ProtoMajor}
	for _, f := range a.forms {
		majors = append(majors, f.Major)
	}
	slices.Sort(majors)
	majors = slices.Compact(majors)
	m := ui.Msg{T: ui.MsgHello, App: a.ID, Proto: ui.ProtoName(majors[0])}
	if len(majors) == 1 {
		m.Proto = ui.Proto
		return m
	}
	for i := len(majors) - 1; i >= 0; i-- {
		m.Protos = append(m.Protos, ui.ProtoName(majors[i]))
	}
	return m
}

// choose takes the major start names (none: a system that does not
// negotiate, so hello's proto) and sends what waited for it.
func (a *App) choose(proto string) {
	hello := a.hello()
	if proto == "" {
		proto = hello.Proto
	}
	a.mu.Lock()
	major, _ := ui.ParseProto(proto)
	a.form = nil
	for i := range a.forms {
		if a.forms[i].Major == major {
			a.form = &a.forms[i]
		}
	}
	a.started = true
	held := a.held
	a.held = nil
	a.mu.Unlock()
	for _, m := range held {
		a.send(m)
	}
}

// recv reads the Shell's next message in the SDK's own form.
func (a *App) recv(m *ui.Msg) error {
	if len(a.forms) == 0 {
		return a.conn.Recv(m)
	}
	for {
		var fields map[string]json.RawMessage
		if err := a.conn.Recv(&fields); err != nil {
			return err
		}
		a.mu.Lock()
		started, form := a.started, a.form
		a.mu.Unlock()
		var t, proto string
		_ = json.Unmarshal(fields["t"], &t)
		if !started && t == ui.MsgStart {
			_ = json.Unmarshal(fields["proto"], &proto)
			a.choose(proto)
			a.mu.Lock()
			form = a.form
			a.mu.Unlock()
		}
		if form != nil {
			if err := form.FromMajor(fields); err != nil {
				log.Printf("from the Shell: %v", err)
				continue
			}
		}
		raw, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		*m = ui.Msg{}
		return json.Unmarshal(raw, m)
	}
}

// platformLevel is the level the system says (PHONE_PLATFORM); one that
// says none is level 1.
func platformLevel(v string) int {
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return n
	}
	return 1
}

// Run says hello and dispatches until the shell closes the connection, or
// until SIGTERM, the system stopping the app (systemd stopping its scope at
// a power-off or a restart, the Shell's own stop): then it returns nil at
// once, leaving what is queued, and the app ends with status 0.
func (a *App) Run() error {
	// Caught from before hello: a Go program that does not catch SIGTERM
	// dies of it, and as the first process of its pid namespace (an app on
	// the device), which the signal cannot end, Go's runtime exits with
	// status 2, which the Shell takes for a crash.
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	defer signal.Stop(term)
	if err := a.conn.Send(a.hello()); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		for {
			var m ui.Msg
			if err := a.recv(&m); err != nil {
				a.lost()
				done <- err
				close(a.closed)
				return
			}
			if m.T == ui.MsgRes {
				var files []*os.File
				if m.FDs > 0 {
					files = a.conn.TakeFiles(m.FDs)
				}
				r := response{m, files}
				a.mu.Lock()
				w := a.pending[m.Req]
				delete(a.pending, m.Req)
				a.imageAnswered(m)
				if w.run != nil {
					a.put(func() { w.run(r) })
				}
				a.mu.Unlock()
				if w.ch != nil {
					w.ch <- r
				} else if w.run == nil {
					for _, f := range files {
						f.Close()
					}
				}
				continue
			}
			a.mu.Lock()
			a.put(func() { a.dispatch(m) })
			a.mu.Unlock()
		}
	}()
	for {
		select {
		case <-a.wake:
			a.drain()
		case <-a.closed:
			a.drain()
			return <-done
		case <-term:
			return nil
		}
	}
}

// put queues f for the dispatch goroutine behind what inbox holds, under
// mu; it never waits.
func (a *App) put(f func()) {
	a.inbox = append(a.inbox, f)
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// drain runs what the inbox holds, in order, until it is empty.
func (a *App) drain() {
	for {
		a.mu.Lock()
		if len(a.inbox) == 0 {
			a.mu.Unlock()
			return
		}
		f := a.inbox[0]
		a.inbox[0] = nil
		a.inbox = a.inbox[1:]
		a.mu.Unlock()
		f()
	}
}

func (a *App) dispatch(m ui.Msg) {
	switch m.T {
	case ui.MsgStart:
		a.mu.Lock()
		a.started = true
		a.mu.Unlock()
		a.saved = m.Data
		if a.OnStart != nil {
			a.OnStart(m.Value)
		}
	case ui.MsgAction:
		if a.OnAction != nil {
			a.OnAction(ActionEvent{Screen: m.ScreenID, Node: m.Node, Action: m.Action, Value: m.Value, Fields: m.Fields})
		}
	case ui.MsgPopped:
		a.mu.Lock()
		if n := len(a.stack); n > 1 && a.stack[n-1].ID == m.ScreenID {
			a.stack = a.stack[:n-1]
			a.imagesFollow()
		}
		a.mu.Unlock()
		if a.OnPopped != nil {
			a.OnPopped(m.ScreenID)
		}
	case ui.MsgLifecycle:
		if m.State == ui.StateBackground && a.OnSave != nil {
			a.saveState(a.OnSave())
		}
		if a.OnLifecycle != nil {
			a.OnLifecycle(m.State)
		}
	case ui.MsgNotifAction:
		if m.Text != "" && a.OnNotifText != nil {
			a.OnNotifText(m.Value, m.Action, m.Text)
		} else if a.OnNotif != nil {
			a.OnNotif(m.Value, m.Action)
		}
	case ui.MsgEvent:
		switch m.Event {
		case ui.EventTimeZone:
			setZone(m.Value)
		case ui.EventClock:
			setClock(m.Value)
		case ui.EventKeypad:
			setKeypad(m.Value)
		}
		if m.Event == ui.EventView && a.OnView != nil {
			var s ui.ViewState
			if json.Unmarshal([]byte(m.Value), &s) == nil {
				a.OnView(ViewEvent{Screen: s.Screen, First: s.First, Last: s.Last, Focus: s.Focus})
			}
		} else if m.Text != "" && a.OnEventText != nil {
			a.OnEventText(m.Event, m.Value, m.Text)
		} else if a.OnEvent != nil {
			a.OnEvent(m.Event, m.Value)
		}
		if m.Event == ui.EventStopping && a.OnSave != nil {
			a.saveState(a.OnSave())
		}
	case ui.MsgPing:
		a.send(ui.Msg{T: ui.MsgPong, Value: m.Value})
	case ui.MsgResync:
		a.resync()
	}
}

// lost fails the calls waiting for an answer once the connection has ended:
// a Call returns, Go's callbacks run in their turn as Run finishes. No
// Shell takes the kept pictures now.
func (a *App) lost() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.gone = true
	for _, id := range slices.Sorted(maps.Keys(a.pending)) {
		w := a.pending[id]
		delete(a.pending, id)
		r := response{m: ui.Msg{T: ui.MsgRes, Req: id, Err: errConnLost}}
		if w.run != nil {
			a.put(func() { w.run(r) })
		} else {
			w.ch <- r
		}
	}
	a.keepImages(func(*keptImage) bool { return false })
}

// resync answers a new Shell: calls the old one never answered fail, and the
// mirrored page stack is sent again, then the kept pictures, in the order
// put, with their pages on the stack (a put the old Shell never answered is
// sent again rather than failed, its answer to the app's waiter). One before
// start (the old Shell went after it read hello) gets hello again too, which
// the new Shell answers with start; OnResync is for an app that has started.
// Go's callbacks for the calls that failed run after it, in the order of the
// calls.
func (a *App) resync() {
	a.mu.Lock()
	var failed []func()
	fail := func(id int, w waiter) {
		r := response{m: ui.Msg{T: ui.MsgRes, Req: id, Err: "the shell restarted"}}
		if w.run != nil {
			failed = append(failed, func() { w.run(r) })
		} else {
			w.ch <- r
		}
	}
	waits := map[*keptImage]waiter{}
	for _, k := range a.images {
		if w, ok := a.pending[k.req]; ok {
			waits[k] = w
			delete(a.pending, k.req)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(a.pending)) {
		w := a.pending[id]
		delete(a.pending, id)
		fail(id, w)
	}
	started := a.started
	images := slices.Clone(a.images)
	a.mu.Unlock()
	if !started {
		if err := a.conn.Send(a.hello()); err != nil {
			log.Printf("send %s: %v", ui.MsgHello, err)
		}
	}
	stack := append([]ui.Screen(nil), a.stack...)
	for i, s := range stack {
		t := ui.MsgPush
		if i == 0 {
			t = ui.MsgReset
		}
		a.send(ui.Msg{T: t, Screen: &s})
	}
	for _, k := range images {
		w, ok := waits[k]
		if !ok {
			a.putAgain(k, nil)
		} else if !a.putAgain(k, &w) {
			fail(k.req, w)
		}
	}
	if started && a.OnResync != nil {
		a.OnResync()
	}
	for _, f := range failed {
		f()
	}
}

// SetPurposes says why the content the app hosts as origin (a
// mini-program) asks for each runtime permission; requests made on its
// behalf carry them to the system's permission dialog.
func (a *App) SetPurposes(origin string, purposes map[string]string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.purposes == nil {
		a.purposes = map[string]map[string]string{}
	}
	a.purposes[origin] = purposes
}

// mirror records what a page message does to the Shell's stack, and to the
// pictures put for its pages.
func (a *App) mirror(m ui.Msg) {
	if m.Screen == nil {
		return
	}
	s := *m.Screen
	a.mu.Lock()
	defer a.mu.Unlock()
	defer a.imagesFollow()
	switch m.T {
	case ui.MsgPush:
		a.stack = append(a.stack, s)
	case ui.MsgReplace:
		if len(a.stack) == 0 {
			a.stack = []ui.Screen{s}
		} else {
			a.stack[len(a.stack)-1] = s
		}
	case ui.MsgReset:
		a.stack = []ui.Screen{s}
	case ui.MsgUpdate:
		for i := range a.stack {
			if a.stack[i].ID == s.ID {
				a.stack[i] = s
			}
		}
	}
}

func (a *App) saveState(v any) {
	raw, err := json.Marshal(v)
	if err != nil || len(raw) > ui.MaxSavedState {
		log.Printf("saved state not sent: %d bytes, %v", len(raw), err)
		return
	}
	a.send(ui.Msg{T: ui.MsgState, Data: raw})
}

// Restore reads the state OnSave returned in the process the system ended,
// from OnStart on; false when this process starts afresh.
func (a *App) Restore(v any) bool {
	return len(a.saved) > 0 && json.Unmarshal(a.saved, v) == nil
}

// Post runs f on the dispatch goroutine (use from timers and goroutines),
// after what waits there; it never waits itself. Once the connection has
// ended it does nothing.
func (a *App) Post(f func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.gone {
		a.put(f)
	}
}

func (a *App) send(m ui.Msg) { _ = a.sendFiles(m, nil) }

var errNotStarted = errors.New("files cannot go before start")

// sendFiles is send with files going along with m (the caller's copies
// stay its own); a message that must wait for start cannot have any.
func (a *App) sendFiles(m ui.Msg, files []*os.File) error {
	var out any = m
	if len(a.forms) > 0 {
		a.mu.Lock()
		if !a.started {
			if len(files) > 0 {
				a.mu.Unlock()
				return errNotStarted
			}
			a.held = append(a.held, m)
			a.mu.Unlock()
			return nil
		}
		form := a.form
		a.mu.Unlock()
		if form != nil {
			raw, _ := json.Marshal(m)
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(raw, &fields)
			form.ToMajor(fields)
			out = fields
		}
	}
	raw, err := json.Marshal(out)
	if err == nil && len(raw) >= wire.MaxLine {
		log.Printf("send %s: %v (%d bytes)", m.T, errTooLong, len(raw))
		return errTooLong
	}
	if err == nil {
		err = a.conn.SendFiles(json.RawMessage(raw), files...)
	}
	if err != nil {
		log.Printf("send %s: %v", m.T, err)
	}
	return err
}

func (a *App) page(m ui.Msg) {
	// The Shell drops an update of a page it does not hold; not sending one
	// keeps a refresh of many pages from using up the rate the Shell reads
	// an app at, which would hold up the app's answers to pings.
	if m.T == ui.MsgUpdate && m.Screen != nil && !a.holds(m.Screen.ID) {
		return
	}
	if a.sendFiles(m, nil) != errTooLong {
		a.mirror(m)
	}
}

func (a *App) holds(id string) bool {
	for _, s := range a.stack {
		if s.ID == id {
			return true
		}
	}
	return false
}

// Top is the ID of the page on top of the app's stack ("" before the
// first): a page leaves it when the Shell says it was popped (OnPopped),
// not when Pop is sent.
func (a *App) Top() string {
	if n := len(a.stack); n > 0 {
		return a.stack[n-1].ID
	}
	return ""
}

// Push, Replace, Update, Reset, Toast and Notify have no result: one
// whose message would be longer than the Shell reads (wire.MaxLine, 4 MB:
// a page with a very long list), for which the Shell would end the app, is
// not sent but logged ("send push: the message is over 4 MB (n bytes)"),
// and the Shell keeps the pages it has.
func (a *App) Push(s ui.Screen)    { a.page(ui.Msg{T: ui.MsgPush, Screen: &s}) }
func (a *App) Replace(s ui.Screen) { a.page(ui.Msg{T: ui.MsgReplace, Screen: &s}) }
func (a *App) Update(s ui.Screen)  { a.page(ui.Msg{T: ui.MsgUpdate, Screen: &s}) }
func (a *App) Reset(s ui.Screen)   { a.page(ui.Msg{T: ui.MsgReset, Screen: &s}) }
func (a *App) Pop()                { a.send(ui.Msg{T: ui.MsgPop}) }
func (a *App) Toast(text string)   { a.send(ui.Msg{T: ui.MsgToast, Text: text}) }
func (a *App) Notify(n ui.Notification) {
	a.send(ui.Msg{T: ui.MsgNotify, Notif: &n})
}

// WithdrawCall takes down the incoming-call screen that Notify raised for
// the call notification (Kind "call") with id, its caller having hung up
// before it was answered: the system ends the ring and leaves a missed-call
// notice, and sends no OnNotif for it. A call no longer ringing (answered,
// declined, rung out) is left as it is. A system before platform level 2
// ignores it, and the call rings on there.
func (a *App) WithdrawCall(id string) {
	a.send(ui.Msg{T: ui.MsgWithdrawCall, Value: id})
}

// Call requests a platform capability; the shell checks permissions and may
// show system UI (consent, trusted confirmation, scanner) before replying.
func (a *App) Call(capName string, args any, out any) error {
	return a.CallAs("", capName, args, out)
}

// CallAs is Call on behalf of content this app hosts (e.g. a mini-program);
// system dialogs show origin next to the app's own name.
func (a *App) CallAs(origin, capName string, args any, out any) error {
	data, files, err := a.roundTrip(origin, capName, args)
	for _, f := range files {
		f.Close()
	}
	return decode(data, err, out)
}

func (a *App) roundTrip(origin, capName string, args any, send ...*os.File) (json.RawMessage, []*os.File, error) {
	ch := make(chan response, 1)
	if err := a.start(origin, capName, args, waiter{ch: ch}, send...); err != nil {
		return nil, nil, err
	}
	return result(capName, <-ch)
}

// start sends a capability request, with files if any; its answer goes to
// w.
func (a *App) start(origin, capName string, args any, w waiter, files ...*os.File) error {
	raw, err := json.Marshal(args)
	if err != nil {
		return err
	}
	a.mu.Lock()
	if a.gone {
		a.mu.Unlock()
		return &CallError{Cap: capName, Reason: errConnLost}
	}
	if len(files) > 0 && len(a.forms) > 0 && !a.started {
		a.mu.Unlock()
		return errors.New(capName + ": a file goes with a request only once the app has started")
	}
	a.next++
	id := a.next
	a.pending[id] = w
	purposes := a.purposes[origin]
	if capName == ui.CapImagePut || capName == ui.CapImageDrop {
		a.imageCall(capName, raw, id, files)
	}
	a.mu.Unlock()
	err = a.sendFiles(ui.Msg{T: ui.MsgReq, Req: id, Cap: capName, Args: raw, Origin: origin, Purposes: purposes, FDs: len(files)}, files)
	if err != nil && (len(files) > 0 || err == errTooLong) {
		a.mu.Lock()
		delete(a.pending, id)
		a.keepImages(func(k *keptImage) bool { return k.req != id })
		a.mu.Unlock()
		if err == errTooLong {
			return &CallError{Cap: capName, Reason: err.Error()}
		}
		return err
	}
	return nil
}

// CallWithFile is Call handing the system an open file with the request:
// the app's own video for video.open (ui.VideoArgs). The system gets a
// copy; f stays the app's to write on and close.
func (a *App) CallWithFile(capName string, args any, f *os.File, out any) error {
	data, files, err := a.roundTrip("", capName, args, f)
	for _, f := range files {
		f.Close()
	}
	return decode(data, err, out)
}

// CallError is a capability call the system refused: Error, "cap: reason",
// is for logs; Reason is the system's own words (a sentence in the user's
// language where the Shell has one), what a person is shown (sdk.Reason).
type CallError struct {
	Cap    string
	Reason string
}

func (e *CallError) Error() string { return e.Cap + ": " + e.Reason }

// Reason is what to tell a person about err: a refused call's reason
// without the capability's name, the text of any other error.
func Reason(err error) string {
	var c *CallError
	if errors.As(err, &c) {
		return c.Reason
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

func result(capName string, r response) (json.RawMessage, []*os.File, error) {
	if !r.m.OK {
		return nil, r.files, &CallError{Cap: capName, Reason: r.m.Err}
	}
	return r.m.Data, r.files, nil
}

// decode replaces *out with the result. Unmarshalling into what out held
// would merge: a field the reply leaves out (omitempty) would keep the old
// value, and slice elements are reused, so a call log entry without a name
// would show the name of the entry that sat there before.
func decode(data json.RawMessage, err error, out any) error {
	if err != nil {
		return err
	}
	if out != nil && len(data) > 0 {
		if v := reflect.ValueOf(out); v.Kind() == reflect.Pointer && !v.IsNil() {
			v.Elem().SetZero()
		}
		return json.Unmarshal(data, out)
	}
	return nil
}

// Go runs a capability call off the dispatch goroutine and delivers the result
// back on it, so a handler can start a long system interaction (scanner,
// trusted confirmation) without blocking other events. out is filled on the
// dispatch goroutine just before done runs, like everything else the app
// touches, so concurrent calls may share it. done runs in the answer's turn:
// after what the system sent before the answer, before what it sent after
// (a lifecycle change, an event, an action). done may be nil when the result
// does not matter.
func (a *App) Go(capName string, args any, out any, done func(error)) {
	a.GoAs("", capName, args, out, done)
}

func (a *App) GoAs(origin, capName string, args any, out any, done func(error)) {
	a.goFiles(origin, capName, args, nil, out, done)
}

// GoFiles is Go for capabilities that take files sent with the request
// (image.put): they go before it returns, and the caller's copies stay
// its own to close. A picture put in a sealed file (MemFile) is given to
// a new Shell again as PutImage's are.
func (a *App) GoFiles(capName string, args any, files []*os.File, out any, done func(error)) {
	a.goFiles("", capName, args, files, out, done)
}

func (a *App) goFiles(origin, capName string, args any, send []*os.File, out any, done func(error)) {
	// Sent here, in the caller's order: two presses' requests reach the
	// Shell as they were made, whichever answer comes first.
	err := a.start(origin, capName, args, waiter{run: func(r response) {
		data, files, err := result(capName, r)
		for _, f := range files {
			f.Close()
		}
		if err := decode(data, err, out); done != nil {
			done(err)
		}
	}}, send...)
	if err != nil && done != nil {
		go a.Post(func() { done(err) })
	}
}

// Helpers for building screens.

func Text(s string) ui.Node { return ui.Node{Kind: ui.KindText, Text: s} }

func Styled(style, s string) ui.Node { return ui.Node{Kind: ui.KindText, Text: s, Style: style} }

// Section is a group's heading, or with no words a rule between groups.
func Section(s string) ui.Node {
	n := ui.Node{Kind: ui.KindSection, Text: s}
	if s != "" {
		n.Role = ui.RoleHeading
	}
	return n
}

func Progress(label string, fraction float64, note string) ui.Node {
	return ui.Node{Kind: ui.KindProgress, Text: label, Fraction: fraction, Trailing: note}
}

func Button(id, label, action string) ui.Node {
	return ui.Node{Kind: ui.KindButton, ID: id, Text: label, Actions: []ui.Action{{ID: action, Label: label, Primary: true}}}
}

func Open(label string) ui.Action { return ui.Action{ID: ui.ActionOpen, Label: label, Primary: true} }

// CallFile is Call for capabilities that hand over one file (media.pick):
// use reads it, then it is closed. Like Call it blocks; call it from a
// goroutine of the app's own when the system shows UI (the picker).
func (a *App) CallFile(capName string, args, out any, use func(*os.File) (int64, error)) (int64, error) {
	data, files, err := a.roundTrip("", capName, args)
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	if err := decode(data, err, out); err != nil {
		return 0, err
	}
	if len(files) != 1 {
		return 0, errors.New(capName + ": no file in the reply")
	}
	return use(files[0])
}

// setZone puts a new time zone in force for the app's clock (Now, Zone),
// and into TZ for the processes the app starts.
func setZone(name string) {
	loc, err := time.LoadLocation(name)
	if err != nil {
		return
	}
	_ = os.Setenv("TZ", name)
	zone.Store(loc)
}
