package nfcd

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/kario-os/kario/hal/se"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The secure element (30-nfc.md §10). phone-nfcd owns it as it owns the
// controller that routes readers to it: one process decides which AIDs a
// reader reaches in it and which app holds which channel, and the element
// answers readers while the Shell or the app is away. On the simulated
// controller it is hal/se's stand-in, eSE1, kept in <state>/nfc/se.json
// (its applets' state, its access rules and its security domains with
// their keys, as a real element keeps them in its own flash); beside it
// the SIM as a reader reaches it over SWP (§6.4), SIM1, the simulated
// card telephonyd's simulated modem holds too (telephonyd/src/uicc.cpp),
// whose channels apps reach it through (uicc.go): one card, kept in
// <state>/sim-card/sim-card.json, which both processes read and write.
// They are users of their own, nfcd of telephonyd's group: the directory
// is that group's, setgid, which both write (phone-tmpfiles.conf), and
// the file and its copy are the group's to read (simCardMode). An NCI
// controller routes readers to the NFCEEs it enabled (Info().Elements)
// but gives nfcd no channel to them: apps reach SIM1 through telephonyd,
// and eSE1 over the eSE's own SPI where the board has one (nfc_ese,
// ese.go); the kernel's NFC subsystem only reads.

// element is a simulated element and its file, written whenever what it
// holds changed: after a reader's command (a gate's debit) and after an
// app's. A shared element's file is the simulated SIM's, which
// telephonyd changes too: each change is made on what the file holds
// then, under the lock of its directory (lockDir), which telephonyd
// takes as well.
type element struct {
	*se.Sim
	path   string
	shared bool
	mu     sync.Mutex
	saved  []byte
	// locked: the file was locked when last read (statefile.ErrLocked),
	// so what the element holds is not what the file may well hold:
	// nothing is written over it.
	locked bool
}

var (
	appletKinds = map[string]func(json.RawMessage) (se.Applet, error){se.PurseKind: se.LoadPurse}
	// appletCode is what a TSM may load into the element and install.
	appletCode = se.Code{se.PurseKind: func() se.Applet { return se.NewPurse(0) }}
)

// openElement is eSE1 with its issuer security domain (hal/se's test
// keys: the stand-in's issuer is the TSM stand-in, hal/se/tsm) and what
// its file holds.
func openElement(stateDir string) *element {
	el := &element{Sim: se.NewSim(ui.SEReaderESE), path: filepath.Join(stateDir, "nfc", "se.json")}
	if err := el.InstallISD(se.TestISDKeys, appletCode); err != nil {
		panic(err)
	}
	el.load()
	return el
}

// openSWP is the simulated SIM as a reader reaches it over SWP (no issuer
// security domain: the operator's), what it holds read from its file at
// each change.
func openSWP(stateDir string) *element {
	return &element{Sim: se.NewSim(SIM1), path: filepath.Join(stateDir, "sim-card", "sim-card.json"), shared: true}
}

// simCardMode is the shared card's file's and its copy's
// (telephonyd/src/uicc.hpp kSimCardMode).
const simCardMode fs.FileMode = 0o640

// simPurseAID is the purse the simulated SIM comes with, empty
// (telephonyd/src/uicc.hpp kSimPurseAid).
var simPurseAID = []byte("\xF0KARIOPURSE")

// blankSIM is the simulated SIM as it comes, before anything wrote its
// file.
func blankSIM() se.Image {
	s := se.NewSim(SIM1)
	s.Install(simPurseAID, se.NewPurse(0))
	return s.Image()
}

func (el *element) load() {
	var im se.Image
	_, err := statefile.ReadJSON(el.path, &im)
	el.locked = errors.Is(err, statefile.ErrLocked)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case el.locked:
		log.Printf("the secure element's state: %v; it starts empty, and is not written", err)
	case err != nil:
		log.Printf("the secure element's state: %v; it starts empty", err)
	default:
		if err := el.Restore(im, appletKinds); err != nil {
			log.Printf("the secure element's state: %v", err)
		}
	}
	el.saved, _ = json.Marshal(el.Image())
}

func (el *element) Contactless(cmd []byte) []byte {
	var r []byte
	el.update(func() { r = el.Sim.Contactless(cmd) })
	return r
}

// update runs f on what the element holds and writes what f changed; a
// shared element reads its file first, under the lock.
func (el *element) update(f func()) {
	el.mu.Lock()
	defer el.mu.Unlock()
	if el.shared {
		defer lockDir(filepath.Dir(el.path))()
		el.reload()
	}
	f()
	el.saveLocked()
}

// reload makes a shared element hold what its file holds now; with no
// file yet, the card as it comes. A file that does not read leaves it
// as it was; a locked one too, and unwritten.
func (el *element) reload() {
	var im se.Image
	_, err := statefile.ReadJSON(el.path, &im)
	el.locked = errors.Is(err, statefile.ErrLocked)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		im = blankSIM()
	case el.locked:
		log.Printf("the SIM card's state: %v; it stays as it was, and is not written", err)
		return
	case err != nil:
		log.Printf("the SIM card's state: %v; it stays as it was", err)
		return
	}
	if err := el.Refresh(im, appletKinds); err != nil {
		log.Printf("the SIM card's state: %v", err)
	}
	el.saved, _ = json.Marshal(el.Image())
}

// lockDir takes dir's flock (dir made if missing) until the function it
// returns runs. The file in dir is replaced by each write, so a lock on
// the file itself would hold its old copy only.
func lockDir(dir string) func() {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Printf("the SIM card's lock: %v", err)
		return func() {}
	}
	d, err := os.Open(dir)
	if err != nil {
		log.Printf("the SIM card's lock: %v", err)
		return func() {}
	}
	for {
		err = syscall.Flock(int(d.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		log.Printf("the SIM card's lock: %v", err)
	}
	return func() { d.Close() }
}

func (el *element) save() {
	el.mu.Lock()
	defer el.mu.Unlock()
	el.saveLocked()
}

func (el *element) saveLocked() {
	raw, _ := json.Marshal(el.Image())
	if el.locked || bytes.Equal(raw, el.saved) {
		return
	}
	mode := fs.FileMode(0o600)
	if el.shared {
		mode = simCardMode
	}
	if err := statefile.WriteKeep(el.path, raw, mode); err != nil {
		log.Printf("the secure element's state: %v", err)
		return
	}
	el.saved = raw
}

// seApps are the apps' sessions and channels, by the handles the shell
// passes, each with the app it belongs to; el is nil without an element,
// uicc without telephonyd to reach the SIM through (uicc.go). swp is the
// simulated SIM as readers reach it (apps reach the same card through
// uicc; the rules kept with it only say which app has its
// transactions), nil but on the simulated controller. swpSIM: the
// controller reaches SIM1 over SWP (an NFCEE it enabled), so the card
// tells of its transactions (nil: no controller). spi is eSE1 behind a
// real controller, nil without one (ese.go).
type seApps struct {
	mu       sync.Mutex
	el       *element
	swp      *element
	uicc     *simReader
	swpSIM   func() bool
	spi      *spiReader
	seq      int
	sessions map[string]*seSession
	channels map[string]*seChannel
}

// seSession is an app's session: SIM1's (sim), eSE1's over its SPI (spi),
// or the simulated eSE1's.
type seSession struct {
	app      string
	sim, spi bool
	s        seSess
}

type seChannel struct {
	app, session string
	c            seChan
}

// seSess and seChan are a reader's session and channel, eSE1's (hal/se's
// Sim) or SIM1's (its UICC).
type seSess interface {
	open(aid []byte) (seChan, []byte, error)
	Close()
}

type seChan interface {
	Transmit(cmd []byte) ([]byte, error)
	Close()
}

type eseSession struct{ *se.Session }

func (s eseSession) open(aid []byte) (seChan, []byte, error) {
	c, r, err := s.OpenLogicalChannel(aid)
	if err != nil {
		return nil, r, err
	}
	return c, r, nil
}

type uiccSession struct{ *se.UICCSession }

func (s uiccSession) open(aid []byte) (seChan, []byte, error) {
	c, r, err := s.OpenLogicalChannel(aid)
	if err != nil {
		return nil, r, err
	}
	return c, r, nil
}

func newSEApps(el *element) *seApps {
	return &seApps{el: el, sessions: map[string]*seSession{}, channels: map[string]*seChannel{}}
}

// withSIM gives the apps the SIM, reached through telephonyd's socket.
func (h *seApps) withSIM(sock string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.uicc = newSIMReader(sock)
}

// seRefusal is an error of hal/se in the words apps get (ui.ErrSE*): a
// card taken out is no such element.
func seRefusal(err error) error {
	for _, m := range []struct {
		err  error
		text string
	}{{se.ErrDenied, ui.ErrSEDenied}, {se.ErrNoApplet, ui.ErrSENoApplet}, {se.ErrNoChannel, ui.ErrSENoChannel},
		{se.ErrForbidden, ui.ErrSEForbidden}, {se.ErrClosed, ui.ErrSEClosed}, {se.ErrAbsent, ui.ErrSENoReader}} {
		if errors.Is(err, m.err) {
			return errors.New(m.text)
		}
	}
	return err
}

func (h *seApps) handle(method string, a svc.NFCSEArgs) (any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if a.App == "" {
		return nil, errors.New("no app")
	}
	switch method {
	case svc.NFCSEReaders:
		out := []ui.SEReader{}
		switch {
		case h.el != nil:
			out = append(out, ui.SEReader{Name: h.el.Name(), Present: true})
		case h.spi != nil:
			_, err := h.spi.card.ATR()
			eseFailed(err)
			out = append(out, ui.SEReader{Name: ui.SEReaderESE, Present: err == nil})
		}
		if h.uicc != nil {
			if in, err := h.uicc.card.state(); err == nil {
				out = append(out, ui.SEReader{Name: SIM1, Present: in})
			}
		}
		return out, nil
	case svc.NFCSEOpen:
		return h.open(a)
	case svc.NFCSEChannel:
		return h.channel(a)
	case svc.NFCSETransmit:
		return h.transmit(a)
	case svc.NFCSEClose:
		if c := h.channels[a.Channel]; c != nil && c.app == a.App {
			c.c.Close()
			delete(h.channels, a.Channel)
		}
		if s := h.sessions[a.Session]; s != nil && s.app == a.App {
			h.closeSession(a.Session)
		}
		return map[string]bool{"ok": true}, nil
	case svc.NFCSEEnd:
		for id, s := range h.sessions {
			if s.app == a.App {
				h.closeSession(id)
			}
		}
		return map[string]bool{"ok": true}, nil
	case svc.NFCSEEvents:
		return h.events(a)
	}
	return nil, fmt.Errorf("unknown method %q", method)
}

// events: the rules of the element the applet is in let the app have what
// it tells of a reader's transactions (svc.NFCSEEvents): a simulated
// element's own; behind any other controller, SIM1's ARA-M, read through
// telephonyd as for a channel (uicc.go), when the controller reaches the
// SIM over SWP, and eSE1's, read over its SPI (ese.go).
func (h *seApps) events(a svc.NFCSEArgs) (any, error) {
	el := h.simulated(a.Reader)
	var card *se.UICC
	spi := false
	switch {
	case el != nil:
	case a.Reader == SIM1 && h.uicc != nil && h.swpSIM != nil && h.swpSIM():
		card = h.uicc.u
	case (a.Reader == "" || a.Reader == ui.SEReaderESE) && h.spi != nil:
		card, spi = h.spi.u, true
	default:
		return nil, errors.New(ui.ErrSENoReader)
	}
	if a.Identity == "" {
		return nil, errors.New("no identity for the access rules")
	}
	aid, err := ui.ParseAID(a.AID)
	if err != nil {
		return nil, err
	}
	var ok bool
	if card != nil {
		if ok, err = card.EventsAllowed(a.Identity, aid); err != nil {
			if spi {
				eseFailed(err)
			}
			return nil, seRefusal(err)
		}
	} else {
		el.update(func() { ok = el.EventsAllowed(a.Identity, aid) })
	}
	if !ok {
		return nil, errors.New(ui.ErrSEDenied)
	}
	return map[string]bool{"ok": true}, nil
}

// simulated is the simulated element called reader ("" eSE1), nil for
// one nfcd does not hold.
func (h *seApps) simulated(reader string) *element {
	switch reader {
	case "", ui.SEReaderESE:
		return h.el
	case SIM1:
		return h.swp
	}
	return nil
}

func (h *seApps) open(a svc.NFCSEArgs) (any, error) {
	sim := h.uicc != nil && a.Reader == SIM1
	spi := h.el == nil && h.spi != nil && a.Reader == ui.SEReaderESE
	switch {
	case !sim && !spi && (h.el == nil || a.Reader != h.el.Name()):
		return nil, errors.New(ui.ErrSENoReader)
	case a.Identity == "":
		return nil, errors.New("no identity for the access rules")
	}
	n := 0
	for _, s := range h.sessions {
		if s.app == a.App {
			n++
		}
	}
	if n >= ui.MaxSESessions {
		return nil, errors.New(ui.ErrSESessions)
	}
	var s *seSession
	switch {
	case sim:
		if in, err := h.uicc.card.state(); err != nil || !in {
			return nil, errors.New(ui.ErrSENoReader)
		}
		if h.uicc.watch == nil {
			if err := h.uicc.startWatch(h.simGone); err != nil {
				return nil, seRefusal(err)
			}
		}
		s = &seSession{app: a.App, sim: true, s: uiccSession{h.uicc.u.OpenSession(a.Identity)}}
	case spi:
		s = &seSession{app: a.App, spi: true, s: uiccSession{h.spi.u.OpenSession(a.Identity)}}
	default:
		s = &seSession{app: a.App, s: eseSession{h.el.OpenSession(a.Identity)}}
	}
	h.seq++
	id := fmt.Sprintf("e%d", h.seq)
	h.sessions[id] = s
	return ui.SESession{Session: id}, nil
}

// simGone: the card left, or telephonyd went with its channels (the watch
// of generation gen saw it): every session to the SIM is closed.
func (h *seApps) simGone(gen int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.uicc == nil || gen != h.uicc.gen {
		return
	}
	h.uicc.stopWatch()
	h.uicc.u.Gone()
	for id, s := range h.sessions {
		if s.sim {
			h.dropSession(id)
		}
	}
	log.Print("the SIM left: its sessions closed")
}

func (h *seApps) channel(a svc.NFCSEArgs) (any, error) {
	s := h.sessions[a.Session]
	if s == nil || s.app != a.App {
		return nil, errors.New(ui.ErrSEClosed)
	}
	aid, err := ui.ParseAID(a.AID)
	if err != nil {
		return nil, err
	}
	c, sel, err := s.s.open(aid)
	if err != nil {
		if s.spi {
			eseFailed(err)
		}
		return nil, seRefusal(err)
	}
	h.seq++
	id := fmt.Sprintf("c%d", h.seq)
	h.channels[id] = &seChannel{app: a.App, session: a.Session, c: c}
	return ui.SEChannel{Channel: id, Select: strings.ToUpper(hex.EncodeToString(sel))}, nil
}

func (h *seApps) transmit(a svc.NFCSEArgs) (any, error) {
	c := h.channels[a.Channel]
	if c == nil || c.app != a.App {
		return nil, errors.New(ui.ErrSEClosed)
	}
	cmd, err := hex.DecodeString(a.APDU)
	if err != nil || len(cmd) < 4 || len(cmd) > 261 {
		return nil, errors.New("a command APDU is 4 to 261 bytes in hex")
	}
	r, err := c.c.Transmit(cmd)
	if errors.Is(err, se.ErrClosed) {
		delete(h.channels, a.Channel)
	}
	s := h.sessions[c.session]
	if err != nil {
		if s.spi {
			eseFailed(err)
		}
		return nil, seRefusal(err)
	}
	if !s.sim && !s.spi {
		h.el.save()
	}
	return ui.SETransmitRes{APDU: strings.ToUpper(hex.EncodeToString(r))}, nil
}

// closeSession closes a session and its channels; the last of the SIM's
// ends the watch on telephonyd.
func (h *seApps) closeSession(id string) {
	h.sessions[id].s.Close()
	h.dropSession(id)
	if h.uicc != nil && h.uicc.u.Sessions() == 0 {
		h.uicc.stopWatch()
	}
}

func (h *seApps) dropSession(id string) {
	delete(h.sessions, id)
	for cid, c := range h.channels {
		if c.session == id {
			delete(h.channels, cid)
		}
	}
}

// held counts the app's sessions and channels open (tests).
func (h *seApps) held(app string) (sessions, channels int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.sessions {
		if s.app == app {
			sessions++
		}
	}
	for _, c := range h.channels {
		if c.app == app {
			channels++
		}
	}
	return sessions, channels
}

// sim is the card issuer's side of the simulated elements (svc.NFCSimSE):
// what a TSM installs in eSE1 and the rules it writes, or what an
// operator's SIM holds for readers (SIM1).
func (h *seApps) sim(a svc.NFCSimSEArgs) (svc.NFCSimSERes, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	el := h.simulated(a.Reader)
	if el == nil {
		return svc.NFCSimSERes{}, errors.New(ui.ErrSENoReader)
	}
	aid, err := ui.ParseAID(a.AID)
	if err != nil {
		return svc.NFCSimSERes{}, err
	}
	if !a.Read && a.Balance < 0 {
		return svc.NFCSimSERes{}, errors.New("a balance of 0 or more cents")
	}
	res := svc.NFCSimSERes{Balance: -1}
	el.update(func() {
		if !a.Read {
			var rules []se.Rule
			for _, r := range el.Image().Rules {
				if !bytes.Equal(r.AID, aid) {
					rules = append(rules, r)
				}
			}
			if a.Remove {
				el.Install(aid, nil)
			} else {
				el.Install(aid, se.NewPurse(a.Balance))
				for _, id := range a.Allow {
					rules = append(rules, se.Rule{AID: aid, App: id, Allow: true})
				}
			}
			el.SetRules(rules)
		}
		if p, ok := el.Applet(aid).(*se.Purse); ok {
			res.Balance = p.Balance()
		}
	})
	return res, nil
}
