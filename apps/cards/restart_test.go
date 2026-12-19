package main

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// fakeNFCShell plays the Shell for the card pack, with phone-nfcd behind
// it: while err is set, every call fails with it. pages are the pages the
// app sent, in order; seen its toasts and pops, "toast:<text>" and "pop".
// While setErr is set, nfc.set fails with it (recorded in sets);
// storage.full answers full, or fails with fullErr, and is counted in
// asked.
type fakeNFCShell struct {
	t       *testing.T
	shell   *wire.Conn
	mu      sync.Mutex
	err     string
	st      ui.NFCState
	pages   []ui.Screen
	seen    []string
	setErr  string
	sets    []ui.NFCSetArgs
	full    ui.StorageFullRes
	fullErr string
	asked   int
}

// startCards starts the card pack against f and returns the page it
// starts with.
func startCards(t *testing.T, f *fakeNFCShell) ui.Screen {
	t.Helper()
	i18ntest.SetLang(t, "en")
	f.t = t
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.shell = wire.New(os.NewFile(uintptr(fds[1]), "shell"))
	t.Cleanup(func() { f.shell.Close() })
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	a, err := sdk.New()
	if err != nil {
		t.Fatal(err)
	}
	newCards(a)
	go a.Run()
	go f.serve()
	return f.do(ui.Msg{T: ui.MsgStart}, "cards")
}

func (f *fakeNFCShell) serve() {
	for {
		var m ui.Msg
		if f.shell.Recv(&m) != nil {
			return
		}
		f.mu.Lock()
		switch {
		case m.T == ui.MsgReq && m.Cap == ui.CapStorageFull && f.fullErr != "":
			f.asked++
			_ = f.shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, Err: f.fullErr})
		case m.T == ui.MsgReq && m.Cap == ui.CapStorageFull:
			f.asked++
			data, _ := json.Marshal(f.full)
			_ = f.shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: data})
		case m.T == ui.MsgReq && m.Cap == ui.CapNFCSet && f.setErr != "":
			var args ui.NFCSetArgs
			_ = json.Unmarshal(m.Args, &args)
			f.sets = append(f.sets, args)
			_ = f.shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, Err: f.setErr})
		case m.T == ui.MsgReq && f.err != "":
			_ = f.shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, Err: f.err})
		case m.T == ui.MsgReq:
			data, _ := json.Marshal(f.st)
			_ = f.shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: data})
		case m.T == ui.MsgToast:
			f.seen = append(f.seen, "toast:"+m.Text)
		case m.T == ui.MsgPop:
			f.seen = append(f.seen, "pop")
		case m.Screen != nil:
			f.pages = append(f.pages, *m.Screen)
		}
		f.mu.Unlock()
	}
}

// nfcd sets what phone-nfcd answers: err, else st.
func (f *fakeNFCShell) nfcd(err string, st ui.NFCState) {
	f.mu.Lock()
	f.err, f.st = err, st
	f.mu.Unlock()
}

// do sends m and returns the next page id the app sends for it.
func (f *fakeNFCShell) do(m ui.Msg, id string) ui.Screen {
	f.t.Helper()
	f.mu.Lock()
	n := len(f.pages)
	f.mu.Unlock()
	if err := f.shell.Send(m); err != nil {
		f.t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		for _, s := range f.pages[n:] {
			if s.ID == id {
				f.mu.Unlock()
				return s
			}
		}
		f.mu.Unlock()
	}
	f.t.Fatalf("no page %q after %s %s %s", id, m.T, m.Event, m.State)
	return ui.Screen{}
}

func nodeIDs(s ui.Screen) []string {
	var out []string
	for _, n := range s.Body {
		if n.ID != "" {
			out = append(out, n.ID)
		}
	}
	return out
}

func shows(s ui.Screen, text string) bool {
	return slices.ContainsFunc(s.Body, func(n ui.Node) bool { return n.Text == text })
}

var (
	nfcEvent   = ui.Msg{T: ui.MsgEvent, Event: ui.EventNFCState}
	foreground = ui.Msg{T: ui.MsgLifecycle, State: ui.StateForeground}
	nfcRefused = "nfcd unavailable: dial unix nfcd.sock: connect: connection refused"
	homeDoor   = ui.NFCCardInfo{ID: "door:1", Name: "Home", Kind: ui.NFCDoor, UID: "C3", Locked: true}
	officeDoor = ui.NFCCardInfo{ID: "door:2", Name: "Office", Kind: ui.NFCDoor, UID: "D4", Locked: true}
)

// Back in the card pack while phone-nfcd restarted, the cards it showed
// gave way to "This phone has no NFC". They now stay, and the Shell's
// nfc.state event, once phone-nfcd answers again, reads them again.
func TestCardsStayWhileNfcdRestarts(t *testing.T) {
	f := &fakeNFCShell{st: ui.NFCState{Enabled: true, Cards: []ui.NFCCardInfo{homeDoor}}}
	if s := startCards(t, f); !slices.Contains(nodeIDs(s), "card:door:1") {
		t.Fatalf("started: %v", nodeIDs(s))
	}
	f.nfcd(nfcRefused, ui.NFCState{})
	if s := f.do(foreground, "cards"); !slices.Contains(nodeIDs(s), "card:door:1") || shows(s, tr.T("This phone has no NFC")) {
		t.Fatalf("phone-nfcd away: %v, %+v", nodeIDs(s), s.Body)
	}
	f.nfcd("", ui.NFCState{Enabled: true, Cards: []ui.NFCCardInfo{homeDoor, officeDoor}})
	if s := f.do(nfcEvent, "cards"); !slices.Contains(nodeIDs(s), "card:door:2") {
		t.Fatalf("phone-nfcd back: %v", nodeIDs(s))
	}
}

// Opened while phone-nfcd restarts, the card pack said the phone has no
// NFC. It now says the cards are not there yet, and shows them once the
// Shell's nfc.state event comes. A phone without NFC still says so.
func TestCardsOpenedWhileNfcdRestarts(t *testing.T) {
	f := &fakeNFCShell{err: nfcRefused, st: ui.NFCState{Enabled: true, Cards: []ui.NFCCardInfo{homeDoor}}}
	s := startCards(t, f)
	away := tr.T("Cards are not available right now. They will show again by themselves.")
	if !shows(s, away) || shows(s, tr.T("This phone has no NFC")) || len(s.Actions) != 0 {
		t.Fatalf("opened with phone-nfcd away: %+v", s)
	}
	f.nfcd("", ui.NFCState{Enabled: true, Cards: []ui.NFCCardInfo{homeDoor}})
	if s := f.do(nfcEvent, "cards"); !slices.Contains(nodeIDs(s), "card:door:1") || shows(s, away) {
		t.Fatalf("phone-nfcd back: %v, %+v", nodeIDs(s), s.Body)
	}

	f = &fakeNFCShell{err: ui.ErrNoNFC}
	if s := startCards(t, f); !shows(s, tr.T("This phone has no NFC")) || shows(s, away) {
		t.Fatalf("a phone without NFC: %+v", s.Body)
	}
}
