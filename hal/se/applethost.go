package se

import (
	"bytes"
	"cmp"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/wire"
)

// Applets of the simulated element hosted outside it (30-nfc.md §6.3.1):
// a kind whose code is not compiled in runs in a process of its own, the
// kind's host, reached over a Unix socket, so an image can carry an applet
// kario does not have. The element keeps what a real one keeps in its
// flash, the applet's registry entry and its state, which it does not
// read, and sends the host each command with that state; the host answers
// with the applet's answer and its state after the command, keeping
// nothing itself. A command that gets no answer changes nothing, as a
// card torn from the reader keeps what it last committed.

// AppletMethod is a host's one method: an AppletCommand in, an
// AppletAnswer out.
const AppletMethod = "se.applet"

// AppletCommand is one command for an applet of Kind: State is the state
// the element keeps for it (null for one just installed, which the host
// makes new), APDU the command in hex, Contactless a reader's (else an
// app's, on its channel). With Store it is the personalisation's STORE
// DATA instead (Personalizer): APDU its data, Last the last block.
type AppletCommand struct {
	Kind        string          `json:"kind"`
	State       json.RawMessage `json:"state"`
	APDU        string          `json:"apdu"`
	Contactless bool            `json:"contactless,omitempty"`
	Store       bool            `json:"store,omitempty"`
	Last        bool            `json:"last,omitempty"`
}

// AppletAnswer is the applet's answer in hex (its status word last), its
// state after the command, and what it tells of a reader's transaction
// (Notifier; hex, "" for nothing).
type AppletAnswer struct {
	APDU   string          `json:"apdu"`
	State  json.RawMessage `json:"state"`
	Notice string          `json:"notice,omitempty"`
}

// AppletWait is how long the element waits for a host's answer to one
// command, as long as phone-nfcd waits for a real eSE's (DefaultWait);
// past it the applet is mute, a card that let the reader's frame wait run
// out.
const AppletWait = DefaultWait

// MaxAppletState is the most state the element keeps for a hosted applet.
const MaxAppletState = 64 << 10

// AppletHost is the element's side of the host listening at Path. It
// connects at the first command, and again after the host went away (a
// socket unit starts it again).
type AppletHost struct {
	Path string
	// Wait is how long a command waits for the answer (0: AppletWait).
	Wait time.Duration
	// Logf tells why a command got no answer (nil: nothing told).
	Logf func(format string, args ...any)

	mu sync.Mutex
	c  *wire.Client
}

// Code is the Code entry for kind run by the host: an applet installed
// with no state until the host answers its first command.
func (h *AppletHost) Code(kind string) func() Applet {
	return func() Applet { return &hosted{h: h, kind: kind, state: json.RawMessage("null")} }
}

// Loader makes an applet of kind run by the host from the state the
// element kept, as Restore's kinds do.
func (h *AppletHost) Loader(kind string) func(json.RawMessage) (Applet, error) {
	return func(state json.RawMessage) (Applet, error) {
		if len(state) > MaxAppletState || !json.Valid(state) {
			return nil, fmt.Errorf("the state of a hosted applet is JSON of %d bytes at most", MaxAppletState)
		}
		return &hosted{h: h, kind: kind, state: bytes.Clone(state)}, nil
	}
}

func (h *AppletHost) dial() (*wire.Client, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.c != nil && !h.c.Lost() {
		return h.c, nil
	}
	c, err := wire.Dial(h.Path)
	if err != nil {
		h.c = nil
		return nil, err
	}
	h.c = c
	return c, nil
}

// drop closes c, which a command waited on in vain: a send the host does
// not read ends with it, and the next command connects again.
func (h *AppletHost) drop(c *wire.Client) {
	h.mu.Lock()
	if h.c == c {
		h.c = nil
	}
	h.mu.Unlock()
	c.Close()
}

// call is the host's answer to cmd, an error when none came within Wait
// (the host not there, gone, or stuck) or it is not an applet's.
func (h *AppletHost) call(cmd AppletCommand) (r []byte, state json.RawMessage, notice []byte, err error) {
	c, err := h.dial()
	if err != nil {
		return nil, nil, nil, err
	}
	type result struct {
		a   AppletAnswer
		err error
	}
	done := make(chan result, 1)
	go func() {
		var res result
		res.err = c.Call(AppletMethod, cmd, &res.a)
		done <- res
	}()
	wait := cmp.Or(h.Wait, AppletWait)
	t := time.NewTimer(wait)
	defer t.Stop()
	var res result
	select {
	case res = <-done:
	case <-t.C:
		h.drop(c)
		return nil, nil, nil, fmt.Errorf("no answer within %v", wait)
	}
	if res.err != nil {
		return nil, nil, nil, res.err
	}
	r, err = hex.DecodeString(res.a.APDU)
	if err != nil || len(r) < 2 || len(r) > 65538 {
		return nil, nil, nil, errors.New("the answer is not a response APDU")
	}
	if st := bytes.TrimSpace(res.a.State); len(st) == 0 || string(st) == "null" || len(res.a.State) > MaxAppletState {
		return nil, nil, nil, fmt.Errorf("the answer has no state, or one of more than %d bytes", MaxAppletState)
	}
	if notice, err = hex.DecodeString(res.a.Notice); err != nil {
		return nil, nil, nil, errors.New("the notice is not hex")
	}
	if len(notice) == 0 {
		notice = nil
	}
	return r, res.a.State, notice, nil
}

// Dormant makes an applet of kind no host runs now (the host registered
// when it was installed is not, its drop-in gone) from the state the
// element kept, as Restore's kinds do: it keeps that state as it is and
// answers nothing, a mute card. The element keeps its registry entry and
// its load file too (Restore), so the next image holds it all, and a
// start that runs kind again makes the applet from that state. The
// element makes no new applet of the kind meanwhile: none is in its Code.
func Dormant(kind string) func(json.RawMessage) (Applet, error) {
	return func(state json.RawMessage) (Applet, error) {
		if len(state) > MaxAppletState || !json.Valid(state) {
			return nil, fmt.Errorf("the state of a hosted applet is JSON of %d bytes at most", MaxAppletState)
		}
		return &dormant{kind: kind, state: bytes.Clone(state)}, nil
	}
}

type dormant struct {
	kind  string
	state json.RawMessage
}

func (a *dormant) Kind() string                  { return a.kind }
func (a *dormant) State() json.RawMessage        { return a.state }
func (a *dormant) Process([]byte, bool) []byte   { return nil }
func (a *dormant) StoreData([]byte, bool) []byte { return append([]byte(nil), nfc.SWUnknown...) }

// hosted is an applet of kind its host runs. Its commands go one at a
// time (run); mu guards what the element reads of it meanwhile, its state
// (Image) and its notice (Transaction).
type hosted struct {
	h      *AppletHost
	kind   string
	run    sync.Mutex
	mu     sync.Mutex
	state  json.RawMessage
	notice []byte
}

func (a *hosted) Kind() string { return a.kind }

func (a *hosted) State() json.RawMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state
}

// Process is nil when the host does not answer.
func (a *hosted) Process(cmd []byte, contactless bool) []byte {
	r, _ := a.send(AppletCommand{APDU: hex.EncodeToString(cmd), Contactless: contactless})
	return r
}

// StoreData is 6F00 (no precise diagnosis) when the host does not answer.
func (a *hosted) StoreData(data []byte, last bool) []byte {
	if r, ok := a.send(AppletCommand{APDU: hex.EncodeToString(data), Store: true, Last: last}); ok {
		return r
	}
	return append([]byte(nil), nfc.SWUnknown...)
}

func (a *hosted) Notice() []byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := a.notice
	a.notice = nil
	return n
}

func (a *hosted) send(cmd AppletCommand) ([]byte, bool) {
	a.run.Lock()
	defer a.run.Unlock()
	cmd.Kind, cmd.State = a.kind, a.State()
	r, state, notice, err := a.h.call(cmd)
	if err != nil {
		if a.h.Logf != nil {
			a.h.Logf("the host of applet kind %q (%s): %v", a.kind, a.h.Path, err)
		}
		return nil, false
	}
	a.mu.Lock()
	a.state = state
	if cmd.Contactless {
		a.notice = notice
	}
	a.mu.Unlock()
	return r, true
}

// HostedKind is an applet kind a host runs: New makes one just installed,
// Load one from its state (a Stateful's State).
type HostedKind struct {
	New  func() Applet
	Load func(json.RawMessage) (Applet, error)
}

// ServeApplets is a host's handler (wire.Serve's): each command runs on an
// applet of its kind made from the state that came with it, and the
// answer carries the applet's state after it. Everything an applet needs
// from one command to the next is in that state: a host keeps nothing,
// so it may be stopped between any two commands, and it may run several
// at once. Its applets must be Stateful, their state never null (the
// element takes that for no answer: the next command would make the
// applet new).
func ServeApplets(kinds map[string]HostedKind) wire.Handler {
	return func(method string, params json.RawMessage) (any, error) {
		if method != AppletMethod {
			return nil, fmt.Errorf("unknown method %q", method)
		}
		var c AppletCommand
		if err := json.Unmarshal(params, &c); err != nil {
			return nil, err
		}
		k, ok := kinds[c.Kind]
		if !ok {
			return nil, fmt.Errorf("no applet of kind %q here", c.Kind)
		}
		cmd, err := hex.DecodeString(c.APDU)
		if err != nil {
			return nil, errors.New("the command is not hex")
		}
		var a Applet
		if s := bytes.TrimSpace(c.State); len(s) == 0 || string(s) == "null" {
			a = k.New()
		} else if a, err = k.Load(c.State); err != nil {
			return nil, err
		}
		st, ok := a.(Stateful)
		if !ok {
			return nil, fmt.Errorf("an applet of kind %q keeps no state", c.Kind)
		}
		var r []byte
		switch p, ok := a.(Personalizer); {
		case !c.Store:
			r = a.Process(cmd, c.Contactless)
		case ok:
			r = p.StoreData(cmd, c.Last)
		default:
			r = sw(0x6D, 0x00)
		}
		out := AppletAnswer{APDU: hex.EncodeToString(r), State: st.State()}
		if n, ok := a.(Notifier); ok && c.Contactless {
			out.Notice = hex.EncodeToString(n.Notice())
		}
		return out, nil
	}
}
