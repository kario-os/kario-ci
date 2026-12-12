package main

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// fakeShell plays the Shell for the app: it answers the contacts' reads
// from list and books, and saves as the Shell does, telling the app the
// contacts changed before it answers. While held, it keeps the reads'
// answers back (the Shell's loop on a busy disk). seen is what the app
// showed, in order: "toast:<text>", "<kind>:<page id>:<title>", "pop".
type fakeShell struct {
	t     *testing.T
	shell *wire.Conn
	mu    sync.Mutex
	list  []ui.Contact
	books []ui.ContactBook
	held  bool
	queue []ui.Msg
	seen  []string
	pages []ui.Screen
}

func startContacts(t *testing.T, f *fakeShell) {
	t.Helper()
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
	newBook(a)
	go a.Run()
	go f.serve()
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
		case m.T == ui.MsgReq && m.Cap == ui.CapContactsSave:
			var c ui.Contact
			_ = json.Unmarshal(m.Args, &c)
			c.ID, c.Book = "c9", "a1/b1"
			f.list = append(f.list, c)
			f.mu.Unlock()
			f.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventContacts})
			f.answer(m, c)
			continue
		case m.T == ui.MsgReq && f.held:
			f.queue = append(f.queue, m)
		case m.T == ui.MsgReq:
			f.mu.Unlock()
			f.read(m)
			continue
		case m.T == ui.MsgToast:
			f.seen = append(f.seen, "toast:"+m.Text)
		case m.T == ui.MsgPop:
			f.seen = append(f.seen, "pop")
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
		v = []ui.ContactGroup{}
	case ui.CapContactsBooks:
		v = f.books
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
	if err := f.shell.Send(m); err != nil {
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
	defer i18n.SetLang("en")
	i18n.SetLang("en")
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
	if pop, view := f.wait(n, "pop"), f.wait(n, "replace:view:Boss"); pop > view {
		t.Fatalf("the copy's page before the edit page went: %q", f.seen[n:])
	}
	f.mu.Lock()
	copied := f.pages[len(f.pages)-1]
	f.mu.Unlock()
	if copied.ID != "view" {
		t.Fatalf("the last page is %q", copied.ID)
	}
	for _, nd := range copied.Body {
		if strings.Contains(nd.Text, "Read-only") {
			t.Fatalf("the copy's page is the original's: %+v", copied.Body)
		}
	}

	n = f.count()
	f.hold(false)
	f.wait(n, "update:list:")
}
