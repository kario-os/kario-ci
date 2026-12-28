package main

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk/sdktest"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// fakeShell plays the Shell for the app: it answers the contacts' reads
// from list, groups, books and dials (the speed dial keys, which it
// assigns), and saves as the Shell does, telling the app the contacts
// changed before it answers. While held, it keeps the reads'
// answers back (the Shell's loop on a busy disk). seen is what the app
// showed, in order: "toast:<text>", "<kind>:<page id>:<title>", "pop",
// and the changes to the groups it asked for, "group:<args>"; pages[i] is
// the screen seen[i] carried (none for the others).
// While saveErr is set, contacts.save fails with it (the Shell's words),
// and while dialErr is set a change of a speed dial key does;
// storage.full answers full, or fails with fullErr, and is counted in
// asked. Once its test has ended it answers nothing: the app may still be
// reading after the last step the test waited for.
type fakeShell struct {
	t       *testing.T
	shell   *wire.Conn
	closed  atomic.Bool
	mu      sync.Mutex
	list    []ui.Contact
	groups  []ui.ContactGroup
	books   []ui.ContactBook
	dials   []ui.SpeedDial
	held    bool
	queue   []ui.Msg
	seen    []string
	pages   []ui.Screen
	saveErr string
	dialErr string
	full    ui.StorageFullRes
	fullErr string
	asked   int
}

func startContacts(t *testing.T, f *fakeShell) {
	t.Helper()
	f.t = t
	a, shell := sdktest.New(t)
	f.shell = wire.New(shell)
	served := make(chan struct{})
	go func() {
		defer close(served)
		f.serve()
	}()
	// serve may fail the test only while it runs: a t.Fatal after it ends
	// panics the whole test binary.
	t.Cleanup(func() {
		f.closed.Store(true)
		f.shell.Close()
		<-served
	})
	newBook(a)
	go a.Run()
	f.send(ui.Msg{T: ui.MsgStart})
	f.wait(0, "reset:list:")
}

func (f *fakeShell) serve() {
	for {
		var m ui.Msg
		if f.shell.Recv(&m) != nil {
			return
		}
		f.mu.Lock()
		switch {
		case m.T == ui.MsgReq && m.Cap == ui.CapContactsSave && f.saveErr != "":
			why := f.saveErr
			f.mu.Unlock()
			f.send(ui.Msg{T: ui.MsgRes, Req: m.Req, Err: why})
			continue
		case m.T == ui.MsgReq && m.Cap == ui.CapContactsSpeedDial && f.dialErr != "" && strings.Contains(string(m.Args), `"key"`):
			why := f.dialErr
			f.mu.Unlock()
			f.send(ui.Msg{T: ui.MsgRes, Req: m.Req, Err: why})
			continue
		case m.T == ui.MsgReq && m.Cap == ui.CapStorageFull:
			f.asked++
			res, why := f.full, f.fullErr
			f.mu.Unlock()
			if why != "" {
				f.send(ui.Msg{T: ui.MsgRes, Req: m.Req, Err: why})
			} else {
				f.answer(m, res)
			}
			continue
		case m.T == ui.MsgReq && m.Cap == ui.CapContactsSave:
			var c ui.Contact
			_ = json.Unmarshal(m.Args, &c)
			c.ID, c.Book = "c9", "a1/b1"
			f.list = append(f.list, c)
			f.mu.Unlock()
			f.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventContacts})
			f.answer(m, c)
			continue
		case m.T == ui.MsgReq && m.Cap == ui.CapContactsGroup:
			f.seen = append(f.seen, "group:"+string(m.Args))
			f.pages = append(f.pages, ui.Screen{})
			f.mu.Unlock()
			f.read(m)
			continue
		case m.T == ui.MsgReq && f.held:
			f.queue = append(f.queue, m)
		case m.T == ui.MsgReq:
			f.mu.Unlock()
			f.read(m)
			continue
		case m.T == ui.MsgToast:
			f.seen = append(f.seen, "toast:"+m.Text)
			f.pages = append(f.pages, ui.Screen{})
		case m.T == ui.MsgPop:
			f.seen = append(f.seen, "pop")
			f.pages = append(f.pages, ui.Screen{})
		case m.Screen != nil:
			f.seen = append(f.seen, m.T+":"+m.Screen.ID+":"+m.Screen.Title)
			f.pages = append(f.pages, *m.Screen)
		}
		f.mu.Unlock()
	}
}

func (f *fakeShell) read(m ui.Msg) {
	f.mu.Lock()
	var v any = map[string]bool{"ok": true}
	switch m.Cap {
	case ui.CapContacts:
		v = slices.Clone(f.list)
	case ui.CapContactsGroups:
		v = append([]ui.ContactGroup{}, f.groups...)
	case ui.CapContactsBooks:
		v = f.books
	case ui.CapContactsSpeedDial:
		var a ui.SpeedDialArgs
		_ = json.Unmarshal(m.Args, &a)
		if a.Key != "" {
			f.dials = slices.DeleteFunc(f.dials, func(d ui.SpeedDial) bool { return d.Key == a.Key })
		}
		if i := slices.IndexFunc(f.list, func(c ui.Contact) bool { return c.ID == a.ID }); a.Number != "" && i >= 0 {
			f.dials = append(f.dials, ui.SpeedDial{Key: a.Key, ID: a.ID, Name: f.list[i].Name, Number: a.Number})
			slices.SortFunc(f.dials, func(x, y ui.SpeedDial) int { return strings.Compare(x.Key, y.Key) })
		}
		v = slices.Clone(f.dials)
	}
	f.mu.Unlock()
	f.answer(m, v)
}

func (f *fakeShell) answer(m ui.Msg, v any) {
	res := ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true}
	res.Data, _ = json.Marshal(v)
	f.send(res)
}

func (f *fakeShell) send(m ui.Msg) {
	if err := f.shell.Send(m); err != nil && !f.closed.Load() {
		f.t.Fatal(err)
	}
}

// hold keeps the reads back, or answers those it kept, in order.
func (f *fakeShell) hold(on bool) {
	f.mu.Lock()
	f.held = on
	q := f.queue
	f.queue = nil
	f.mu.Unlock()
	for _, m := range q {
		f.read(m)
	}
}

// wait returns the index of the first of seen after n that starts with
// want.
func (f *fakeShell) wait(n int, want string) int {
	f.t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		for i := n; i < len(f.seen); i++ {
			if strings.HasPrefix(f.seen[i], want) {
				f.mu.Unlock()
				return i
			}
		}
		f.mu.Unlock()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.t.Fatalf("no %q after %d in %q", want, n, f.seen)
	return 0
}

func (f *fakeShell) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.seen)
}

func action(screen, node, act string) ui.Msg {
	return ui.Msg{T: ui.MsgAction, ScreenID: screen, Node: node, Action: act}
}

// A copy of a read-only contact shows as saved as soon as the Shell has
// saved it: the toast and the copy's page come while the Shell has not
// answered the reads of the contacts that follow (r122's internal3: an
// fsync per read on a busy disk held them for over 10 s, and the user saw
// the read-only original with no word); the list follows their answers.
func TestSavedCopyShowsAtOnce(t *testing.T) {
	i18ntest.SetLang(t, "en")
	boss := ui.Contact{ID: "c2", Name: "Boss", Number: "1001", Numbers: []ui.ContactNumber{{Number: "1001", Label: ui.NumberWork}},
		Book: "a2/b1", ReadOnly: true}
	f := &fakeShell{list: []ui.Contact{boss}, books: []ui.ContactBook{
		{ID: "a1/b1", Name: "Contacts", Account: "Kario account", Default: true},
		{ID: "a2/b1", Name: "System", Account: "dav.example.org", ReadOnly: true}}}
	startContacts(t, f)
	f.send(action("list", "c:c2", ui.ActionOpen))
	f.wait(0, "push:view:Boss")
	n := f.count()
	f.send(action("view", "", "edit"))
	f.wait(n, "push:edit:")

	f.hold(true)
	n = f.count()
	save := action("edit", "", "save")
	save.Fields = map[string]string{"name": "Boss", "num:0": "1001"}
	f.send(save)
	f.wait(n, "toast:Saved “Boss”")
	pop, view := f.wait(n, "pop"), f.wait(n, "replace:view:Boss")
	if pop > view {
		t.Fatalf("the copy's page before the edit page went: %q", f.seen[n:])
	}
	f.mu.Lock()
	copied := f.pages[view]
	f.mu.Unlock()
	for _, nd := range copied.Body {
		if strings.Contains(nd.Text, "Read-only") {
			t.Fatalf("the copy's page is the original's: %+v", copied.Body)
		}
	}

	n = f.count()
	f.hold(false)
	f.wait(n, "update:list:")
}

// A contact the full disk refused (the Shell's write error) has the system
// say so: its sentence, nothing more once its dialog said it, the app's
// own sentence where the system cannot say; never the raw error. Another
// refusal says why as before. The edit page stays, and saving what it
// holds once there is room saves it. Before, "Not saved: write …: no space
// left on device".
func TestNotSavedStorageFull(t *testing.T) {
	i18ntest.SetLang(t, "en")
	const said = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again."
	own := tr.T("The phone's storage is full, so the change was not saved. Free some space in Settings › My device › Storage, then try again.")
	f := &fakeShell{books: []ui.ContactBook{{ID: "a1/b1", Name: "Contacts", Account: "Kario account", Default: true}},
		saveErr: "write /data/phone/contacts.json.tmp: no space left on device", full: ui.StorageFullRes{Text: said}}
	startContacts(t, f)
	f.send(action("list", "", "new"))
	f.wait(0, "push:edit:")
	save := action("edit", "", "save")
	save.Fields = map[string]string{"name": "Ann", "num:0": "1001"}
	set := func(change func()) {
		f.mu.Lock()
		defer f.mu.Unlock()
		change()
	}
	asked := func(want int) {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			f.mu.Lock()
			n := f.asked
			f.mu.Unlock()
			if n == want {
				return
			}
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		t.Fatalf("storage.full asked %d times, not %d: %q", f.asked, want, f.seen)
	}

	n := f.count()
	f.send(save)
	f.wait(n, "toast:"+said)
	asked(1)

	set(func() { f.full = ui.StorageFullRes{Shown: true, Text: said} })
	f.send(save)
	asked(2)
	set(func() { f.fullErr = `unknown capability "storage.full"` })
	f.send(save)
	f.wait(n, "toast:"+own)
	asked(3)

	set(func() { f.saveErr = "No such contact" })
	f.send(save)
	f.wait(n, "toast:Not saved: No such contact")
	set(func() { f.saveErr = "" })
	f.send(save)
	saved := f.wait(n, "toast:Saved “Ann”")
	f.wait(saved, "replace:view:Ann")
	asked(3)
	f.mu.Lock()
	defer f.mu.Unlock()
	want := []string{"toast:" + said, "toast:" + own, "toast:Not saved: No such contact"}
	if got := f.seen[n:saved]; !slices.Equal(got, want) {
		t.Errorf("before the save that fitted: %q, want %q", got, want)
	}
}
