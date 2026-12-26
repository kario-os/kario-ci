package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

func saveBkState(t *testing.T) {
	saved := bkState
	t.Cleanup(func() { bkState = saved })
}

func actionOf(n ui.Node, id string) (ui.Action, bool) {
	for _, a := range n.Actions {
		if a.ID == id {
			return a, true
		}
	}
	return ui.Action{}, false
}

// The page as the system's state has it: none kept yet, and where a
// computer finds backups; a backup kept, restored by its row's OK and
// deleted only once confirmed; one being written, read back or restored,
// how far, with Stop and nothing else to press; the last backup and the
// last restore, what each held or brought in.
func TestBackupPage(t *testing.T) {
	saveBkState(t)
	i18ntest.SetLang(t, "en")
	var p app
	bkState.BackupState = ui.BackupState{State: ui.BackupIdle, Free: 3 << 30}
	s := p.backupScreen()
	if !strings.Contains(texts(s), "No backups on this phone yet") || !strings.Contains(texts(s), "3.00 GB free on this phone") || node(s, "bk_new").Kind != ui.KindButton ||
		len(s.Actions) != 1 || s.Actions[0].ID != "bk_new" || !strings.Contains(texts(s), "the phone's Backups folder") {
		t.Fatalf("none: %q %+v", texts(s), s.Actions)
	}

	at := time.Date(2026, 12, 10, 1, 30, 0, 0, sdk.Zone()).Unix()
	bkState.BackupState = ui.BackupState{State: ui.BackupIdle, Free: 1 << 30, Files: []ui.BackupFile{{Name: "kario-20261210-013000.kbak", Size: 12 << 20, At: at}},
		Last: &ui.BackupLast{At: at, Ended: ui.BackupEndedDone, File: "kario-20261210-013000.kbak", Size: 12 << 20, Apps: []string{"Calendar"},
			Kinds: []ui.BackupCount{{Kind: ui.BackupContacts, Count: 3, Bytes: 2048}, {Kind: ui.BackupPhotos, Count: 1, Bytes: 12 << 20}}}}
	s = p.backupScreen()
	row := node(s, "bk:kario-20261210-013000.kbak")
	restore, okR := actionOf(row, "bk_restore")
	del, okD := actionOf(row, "bk_delete")
	if row.Title != "2026-12-10 01:30" || row.Subtitle != "12.0 MB" || !okR || !restore.Primary || !okD || del.Confirm == "" || del.Primary {
		t.Fatalf("kept: %+v", row)
	}
	if !strings.Contains(texts(s), "Backed up · 2026-12-10 01:30 · 12.0 MB") || !strings.Contains(texts(s), "App data: Calendar") {
		t.Fatalf("last backup: %q", texts(s))
	}
	if n := node(s, "bk_last:contacts"); n.Title != "Contacts" || n.Trailing != "3" || n.Subtitle != "2.0 KB" {
		t.Fatalf("last backup's contacts: %+v", n)
	}

	bkState.BackupState = ui.BackupState{State: ui.BackupWriting, File: "kario-20261210-020000.kbak", Done: 1 << 20, Total: 4 << 20}
	s = p.backupScreen()
	if len(s.Actions) != 1 || s.Actions[0].ID != "bk_stop" || s.Actions[0].Confirm != "Stop the backup? The half-written file is deleted." {
		t.Fatalf("writing: %+v", s.Actions)
	}
	if len(s.Body) < 2 || s.Body[1].Kind != ui.KindProgress || s.Body[1].Fraction != 0.25 || s.Body[1].Trailing != "1.0 MB of 4.0 MB" || node(s, "bk_new").ID != "" {
		t.Fatalf("writing: %+v", s.Body)
	}
	if strings.Contains(texts(s), "Checking the backup…") || !strings.Contains(texts(s), "Backing up this phone…") {
		t.Fatalf("writing: %q", texts(s))
	}
	bkState.BackupState = ui.BackupState{State: ui.BackupWriting, File: "kario-20261210-020000.kbak", Done: 3 << 20, Total: 4 << 20, Checking: true}
	s = p.backupScreen()
	if !strings.Contains(texts(s), "Checking the backup…") || s.Actions[0].ID != "bk_stop" || s.Body[1].Fraction != 0.75 || s.Body[1].Trailing != "3.0 MB of 4.0 MB" {
		t.Fatalf("checking: %q %+v", texts(s), s.Actions)
	}
	bkState.BackupState = ui.BackupState{State: ui.BackupRestoring, File: "kario-20261210-013000.kbak", Files: []ui.BackupFile{{Name: "kario-20261210-013000.kbak", At: at}}}
	s = p.backupScreen()
	if !strings.Contains(texts(s), "Restoring the backup of 2026-12-10 01:30…") || s.Actions[0].Confirm != "Stop restoring? What came in so far stays." || s.Body[1].Trailing != "0 B" {
		t.Fatalf("restoring: %q %+v", texts(s), s.Actions)
	}

	bkState.BackupState = ui.BackupState{State: ui.BackupIdle, Error: "The backup is damaged", Last: &ui.BackupLast{Restore: true, At: at, Ended: ui.BackupEndedFailed,
		Kinds: []ui.BackupCount{{Kind: ui.BackupMessages, Count: 5, Added: 3, Skipped: 1, Failed: 1}}, Apps: []string{"Calendar"}, AppsLeft: []string{"Notes"}}}
	s = p.backupScreen()
	for _, want := range []string{"The backup is damaged", "Restore failed · 2026-12-10 01:30", "App data restored: Calendar", "App data not restored: Notes (not installed, or still running)"} {
		if !strings.Contains(texts(s), want) {
			t.Errorf("last restore: no %q in %q", want, texts(s))
		}
	}
	if n := node(s, "bk_last:messages"); n.Title != "Messages" || n.Trailing != "3" || n.Subtitle != "1 already here · 1 failed" {
		t.Fatalf("last restore's messages: %+v", n)
	}
	bkState.Last = &ui.BackupLast{At: at, Ended: ui.BackupEndedStopped}
	if s = p.backupScreen(); !strings.Contains(texts(s), "Backup stopped · 2026-12-10 01:30: nothing was kept") {
		t.Fatalf("stopped: %q", texts(s))
	}

	bkState.Files = []ui.BackupFile{{Name: "kario-20261210-013000.kbak", Size: 12 << 20, At: at}}
	if s = backupOpenScreen("kario-20261210-013000.kbak"); !strings.Contains(texts(s), "Backup of 2026-12-10 01:30 · 12.0 MB") || node(s, "pass").Kind != ui.KindInput {
		t.Fatalf("the restore's page: %q", texts(s))
	}
	bkState.Files = nil
	if s = backupOpenScreen("kario-20261210-013000.kbak"); strings.Contains(texts(s), "Backup of") || node(s, "pass").Kind != ui.KindInput {
		t.Fatalf("the restore's page before the list is in (a restart): %q", texts(s))
	}

	bkState.info = &ui.BackupInfo{File: "kario-20261210-013000.kbak", Created: at, Device: "Kario (6T)", System: "Kario 2", Apps: []string{"Calendar", "Notes"},
		Kinds: []ui.BackupCount{{Kind: ui.BackupCalls, Count: 2}}, LeftOut: []string{"accounts", ui.BackupMessages}}
	s = p.backupInfoScreen()
	if !strings.Contains(texts(s), "Backup of 2026-12-10 01:30 from Kario (6T)") || !strings.Contains(texts(s), "No messages: the phone it was made on had no messaging service") ||
		strings.Contains(texts(s), "No call log") || strings.Contains(texts(s), "Not enough space") || node(s, "use").ID != "" {
		t.Fatalf("info: %q", texts(s))
	}
	if n := node(s, "bk_has:calls"); n.Title != "Call log" || n.Trailing != "2" {
		t.Fatalf("info's calls: %+v", n)
	}
	if n := node(s, "bk_has:apps"); n.Subtitle != "Calendar, Notes" {
		t.Fatalf("info's apps: %+v", n)
	}
	if len(s.Actions) != 1 || s.Actions[0].Confirm != "Restore? The data of Calendar, Notes on this phone is replaced by the backup's." {
		t.Fatalf("info's restore: %+v", s.Actions)
	}
	if b, _ := actionOf(node(s, "bk_go_restore"), "bk_go_restore"); b.Confirm != s.Actions[0].Confirm {
		t.Fatalf("info's Restore button asks nothing: %+v", b)
	}
	bkState.info.Apps = nil
	if s = p.backupInfoScreen(); s.Actions[0].Confirm != "" {
		t.Fatalf("no app data, still a question: %+v", s.Actions)
	}
}

// Before a restore the page compares the free space with what the restore
// may take: too little, it says how much is needed and how much to free,
// names what (the other backups on the phone with their size; what takes
// the space, a row away), and Restore, by its key or its button, asks
// first, how much is missing in the question, the app data's question
// kept; with room enough, or a system that does not say, none of it.
func TestBackupRestoreSpace(t *testing.T) {
	saveBkState(t)
	i18ntest.SetLang(t, "en")
	var p app
	const file = "kario-20261210-013000.kbak"
	bkState.BackupState = ui.BackupState{State: ui.BackupIdle, Free: 1 << 30, Files: []ui.BackupFile{
		{Name: "kario-20261211-013000.kbak", Size: 300 << 20, At: 3}, {Name: file, Size: 2 << 30, At: 2}, {Name: "kario-20261209-013000.kbak", Size: 212 << 20, At: 1}}}
	bkState.info = &ui.BackupInfo{File: file, Created: 1, Kinds: []ui.BackupCount{{Kind: ui.BackupPhotos, Count: 9, Bytes: 2 << 30}}, Need: 2<<30 + 50<<20}
	s := p.backupInfoScreen()
	for _, want := range []string{
		"Not enough space for all of it: about 2.05 GB needed, 1.00 GB free on this phone.",
		"Free 1.05 GB more before restoring: delete photos, videos, files or apps you no longer need. Restored anyway, it stops once the space runs out, keeping what came in by then.",
		"The other backups on this phone take 512.0 MB: back in the list, d deletes one you no longer need.",
	} {
		if !strings.Contains(texts(s), want) {
			t.Errorf("too little space: no %q in %q", want, texts(s))
		}
	}
	if use, ok := actionOf(node(s, "use"), ui.ActionOpen); !ok || node(s, "use").Title != "What takes the space" || use.Label == "" {
		t.Errorf("too little space: no way to what takes it: %+v", node(s, "use"))
	}
	ask := "Restore anyway? About 1.05 GB is missing: the restore stops once the space runs out, keeping what came in by then."
	if b, _ := actionOf(node(s, "bk_go_restore"), "bk_go_restore"); len(s.Actions) != 1 || s.Actions[0].Confirm != ask || b.Confirm != ask {
		t.Fatalf("too little space, Restore asks %+v, its button %+v", s.Actions, b)
	}

	bkState.info.Apps = []string{"Calendar"}
	bkState.Files = bkState.Files[1:2]
	s = p.backupInfoScreen()
	if s.Actions[0].Confirm != ask+" The data of Calendar on this phone is replaced by the backup's." {
		t.Fatalf("too little space with app data: %+v", s.Actions)
	}
	if strings.Contains(texts(s), "The other backups") {
		t.Errorf("no other backup, yet: %q", texts(s))
	}

	for _, free := range []int64{bkState.info.Need, 8 << 30} {
		bkState.Free = free
		if s = p.backupInfoScreen(); strings.Contains(texts(s), "Not enough space") || strings.Contains(texts(s), "Free ") || node(s, "use").ID != "" ||
			s.Actions[0].Confirm != "Restore? The data of Calendar on this phone is replaced by the backup's." {
			t.Errorf("%d free, room enough: %q %+v", free, texts(s), s.Actions)
		}
	}
	bkState.Free, bkState.info.Need = 1<<30, 0
	if s = p.backupInfoScreen(); strings.Contains(texts(s), "Not enough space") || node(s, "use").ID != "" {
		t.Errorf("a system that does not say: %q", texts(s))
	}
}

// backupRig plays the Shell for the pages: the stack, the pages as last
// sent and the toasts; asked gets each backup.* request.
type backupRig struct {
	t       *testing.T
	p       *app
	shell   *wire.Conn
	asked   <-chan ui.Msg
	mu      sync.Mutex
	stack   []string
	screens map[string]ui.Screen
	toasts  []string
}

func newBackupPagesRig(t *testing.T) *backupRig {
	others := make(chan ui.Msg, 64)
	p, shell, reqs := fakeShellWith(t, others)
	r := &backupRig{t: t, p: p, shell: shell, asked: reqs, screens: map[string]ui.Screen{}}
	go func() {
		for m := range others {
			r.mu.Lock()
			switch m.T {
			case ui.MsgPush:
				r.stack = append(r.stack, m.Screen.ID)
				r.screens[m.Screen.ID] = *m.Screen
			case ui.MsgReplace:
				r.stack[len(r.stack)-1] = m.Screen.ID
				r.screens[m.Screen.ID] = *m.Screen
			case ui.MsgUpdate:
				r.screens[m.Screen.ID] = *m.Screen
			case ui.MsgPop:
				id := r.stack[len(r.stack)-1]
				r.stack = r.stack[:len(r.stack)-1]
				_ = shell.Send(ui.Msg{T: ui.MsgPopped, ScreenID: id})
			case ui.MsgToast:
				r.toasts = append(r.toasts, m.Text)
			}
			r.mu.Unlock()
		}
	}()
	return r
}

func (r *backupRig) act(e sdk.ActionEvent) { r.p.a.Post(func() { r.p.action(e) }) }

func (r *backupRig) onApp(f func()) {
	done := make(chan bool)
	r.p.a.Post(func() { f(); done <- true })
	<-done
}

// next is the next backup.* request, the args it carries.
func (r *backupRig) next(capName string) (ui.Msg, ui.BackupArgs) {
	r.t.Helper()
	select {
	case m := <-r.asked:
		var args ui.BackupArgs
		_ = json.Unmarshal(m.Args, &args)
		if m.Cap != capName {
			r.t.Fatalf("asked %s %+v, want %s", m.Cap, args, capName)
		}
		return m, args
	case <-time.After(3 * time.Second):
		r.t.Fatalf("no %s asked for", capName)
	}
	return ui.Msg{}, ui.BackupArgs{}
}

// none: the pages ask for nothing for that long.
func (r *backupRig) none(d time.Duration) {
	r.t.Helper()
	select {
	case m := <-r.asked:
		r.t.Fatalf("asked %s", m.Cap)
	case <-time.After(d):
	}
}

func (r *backupRig) answer(m ui.Msg, v any, errText string) {
	raw, _ := json.Marshal(v)
	if err := r.shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: errText == "", Err: errText, Data: raw}); err != nil {
		r.t.Fatal(err)
	}
}

// wait waits until cond, which runs with the rig's state locked.
func (r *backupRig) wait(what string, cond func() bool) {
	r.t.Helper()
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		r.mu.Lock()
		ok := cond()
		r.mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(end) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.t.Fatalf("%s: stack %q, toasts %q", what, r.stack, r.toasts)
		}
	}
}

func (r *backupRig) top() string {
	if len(r.stack) == 0 {
		return ""
	}
	return r.stack[len(r.stack)-1]
}

// read: the list is on top, filled in by the system's answer.
func (r *backupRig) read() bool {
	return r.top() == backupPage && !r.screens[backupPage].Busy
}

// From My device to a backup written and restored, as the user presses:
// the two passphrases must agree and be long enough before anything is
// asked of the system; the page follows the backup every second and stops
// asking once it ended; Open pressed again before the answer asks nothing
// more; a wrong passphrase keeps the restore's page, the right one shows
// what the backup holds and its Restore sends that passphrase, which the
// app then forgets.
func TestBackupPagesFlow(t *testing.T) {
	saveBkState(t)
	r := newBackupPagesRig(t)
	const file = "kario-20261210-013000.kbak"
	idle := ui.BackupState{State: ui.BackupIdle, Free: 1 << 30}

	r.act(sdk.ActionEvent{Screen: groupPrefix + "device", Node: "backup", Action: ui.ActionOpen})
	m, _ := r.next(ui.CapBackupState)
	r.answer(m, idle, "")
	r.wait("the page", r.read)
	r.none(1500 * time.Millisecond)

	r.act(sdk.ActionEvent{Screen: backupPage, Action: "bk_new"})
	r.wait("the passphrase page", func() bool { return r.top() == backupNewPage })
	r.act(sdk.ActionEvent{Screen: backupNewPage, Action: "bk_go", Fields: map[string]string{"pass": "longenough", "again": "longenougH"}})
	r.wait("passphrases apart", func() bool { return len(r.toasts) == 1 && r.toasts[0] == "The two passphrases are not the same" })
	r.act(sdk.ActionEvent{Screen: backupNewPage, Action: "bk_go", Fields: map[string]string{"pass": "short", "again": "short"}})
	r.wait("too short", func() bool { return len(r.toasts) == 2 && r.toasts[1] == "The passphrase needs at least 8 characters" })
	r.none(200 * time.Millisecond)

	r.act(sdk.ActionEvent{Screen: backupNewPage, Action: "bk_go", Fields: map[string]string{"pass": "longenough", "again": "longenough"}})
	m, args := r.next(ui.CapBackupStart)
	if args.Passphrase != "longenough" {
		t.Fatalf("start %+v", args)
	}
	r.wait("back on the page, writing", func() bool {
		return r.top() == backupPage && strings.Contains(texts(r.screens[backupPage]), "Backing up this phone…")
	})
	r.answer(m, ui.BackupState{State: ui.BackupWriting, File: file, Done: 1 << 20, Total: 2 << 20}, "")
	r.wait("progress", func() bool { return r.screens[backupPage].Body[1].Trailing == "1.0 MB of 2.0 MB" })
	m, _ = r.next(ui.CapBackupState)
	done := idle
	done.Files = []ui.BackupFile{{Name: file, Size: 2 << 20, At: 1}}
	done.Last = &ui.BackupLast{At: 1, Ended: ui.BackupEndedDone, File: file, Size: 2 << 20}
	r.answer(m, done, "")
	r.wait("written", func() bool { return node(r.screens[backupPage], "bk:"+file).ID != "" })
	r.none(1500 * time.Millisecond)

	r.act(sdk.ActionEvent{Screen: backupPage, Node: "bk:" + file, Action: "bk_restore"})
	r.wait("the restore's page", func() bool { return r.top() == backupOpenPage+file })
	r.act(sdk.ActionEvent{Screen: backupOpenPage + file, Node: "pass", Action: "bk_open", Fields: map[string]string{"pass": "wrong one"}})
	m, args = r.next(ui.CapBackupOpen)
	if args.File != file || args.Passphrase != "wrong one" {
		t.Fatalf("open %+v", args)
	}
	r.wait("busy", func() bool { return r.screens[backupOpenPage+file].Busy })
	r.act(sdk.ActionEvent{Screen: backupOpenPage + file, Action: "bk_open", Fields: map[string]string{"pass": "wrong one"}})
	r.none(300 * time.Millisecond)
	r.answer(m, nil, "Wrong passphrase")
	r.wait("refused", func() bool {
		return len(r.toasts) == 3 && r.toasts[2] == "Wrong passphrase" && r.top() == backupOpenPage+file && !r.screens[backupOpenPage+file].Busy
	})

	r.act(sdk.ActionEvent{Screen: backupOpenPage + file, Action: "bk_open", Fields: map[string]string{"pass": "longenough"}})
	m, _ = r.next(ui.CapBackupOpen)
	opened := done
	opened.Info = &ui.BackupInfo{File: file, Created: 1, Device: "Kario (6T)", Kinds: []ui.BackupCount{{Kind: ui.BackupContacts, Count: 2}}}
	r.answer(m, opened, "")
	r.wait("what it holds", func() bool {
		return r.top() == backupInfoPage && node(r.screens[backupInfoPage], "bk_has:contacts").Trailing == "2"
	})

	r.act(sdk.ActionEvent{Screen: backupInfoPage, Action: "bk_go_restore"})
	m, args = r.next(ui.CapBackupRestore)
	if args.File != file || args.Passphrase != "longenough" {
		t.Fatalf("restore %+v", args)
	}
	r.wait("back on the page, restoring", func() bool {
		return r.top() == backupPage && strings.Contains(texts(r.screens[backupPage]), "Restoring the backup of")
	})
	r.onApp(func() {
		if bkState.pass != "" || bkState.info != nil {
			t.Errorf("the passphrase kept after the restore was sent: %q", bkState.pass)
		}
	})
	restoring := done
	restoring.State, restoring.File = ui.BackupRestoring, file
	r.answer(m, restoring, "")
	m, _ = r.next(ui.CapBackupState)
	restored := done
	restored.Last = &ui.BackupLast{Restore: true, At: 1, Ended: ui.BackupEndedDone, File: file, Kinds: []ui.BackupCount{{Kind: ui.BackupContacts, Count: 2, Skipped: 2}}}
	r.answer(m, restored, "")
	r.wait("restored", func() bool { return node(r.screens[backupPage], "bk_last:contacts").Subtitle == "2 already here" })
	r.none(1500 * time.Millisecond)

	r.act(sdk.ActionEvent{Screen: backupPage, Node: "bk:" + file, Action: "bk_delete"})
	m, args = r.next(ui.CapBackupDelete)
	if args.File != file {
		t.Fatalf("delete %+v", args)
	}
	r.answer(m, idle, "")
	r.wait("deleted", func() bool { return node(r.screens[backupPage], "bk:"+file).ID == "" })
}

// Backup and restore opens as it is pressed in My device, before the
// system answers (22-developer-api.md §3.1): the first time, with nothing
// read yet, saying it loads and with nothing to press; opened again, as it
// was last read. The answer fills that page in, the page the answer alone
// brought before, and with a backup running it asks every second from
// then on. Back up now opens its page without asking anything. Before, My
// device stayed in front until the answer.
func TestBackupOpensAtOnce(t *testing.T) {
	saveBkState(t)
	bkState.BackupState, bkState.shown = ui.BackupState{}, ""
	r := newBackupPagesRig(t)
	r.onApp(func() { r.p.a.OnPopped = r.p.onPopped })
	const file = "kario-20261210-013000.kbak"
	open := sdk.ActionEvent{Screen: groupPrefix + "device", Node: "backup", Action: ui.ActionOpen}
	idle := ui.BackupState{State: ui.BackupIdle, Free: 1 << 30}
	writing := idle
	writing.State, writing.File, writing.Done, writing.Total = ui.BackupWriting, file, 1<<20, 2<<20

	r.act(open)
	m, _ := r.next(ui.CapBackupState)
	r.wait("loading, before the answer", func() bool {
		s := r.screens[backupPage]
		return r.top() == backupPage && s.Busy && texts(s) == "Loading…\n" && len(s.Actions) == 0
	})
	r.answer(m, idle, "")
	r.wait("filled in by the answer", func() bool {
		s := r.screens[backupPage]
		return r.top() == backupPage && len(r.stack) == 1 && !s.Busy && strings.Contains(texts(s), "No backups on this phone yet") &&
			strings.Contains(texts(s), "1.00 GB free on this phone") && len(s.Actions) == 1 && s.Actions[0].ID == "bk_new"
	})
	var old ui.Screen
	r.onApp(func() { old = r.p.backupScreen() })
	r.mu.Lock()
	got := r.screens[backupPage]
	r.mu.Unlock()
	if texts(got) != texts(old) || len(got.Body) != len(old.Body) {
		t.Fatalf("answered, the page is %q, the answer's own %q", texts(got), texts(old))
	}
	r.none(1500 * time.Millisecond)

	r.act(sdk.ActionEvent{Screen: backupPage, Action: "bk_new"})
	r.wait("the passphrase page", func() bool { return r.top() == backupNewPage })
	r.none(300 * time.Millisecond)
	r.act(sdk.ActionEvent{Screen: backupNewPage, Action: "bk_go", Fields: map[string]string{"pass": "longenough", "again": "longenough"}})
	m, _ = r.next(ui.CapBackupStart)
	r.answer(m, writing, "")
	r.wait("writing", func() bool {
		return r.top() == backupPage && r.screens[backupPage].Body[1].Trailing == "1.0 MB of 2.0 MB"
	})
	m, _ = r.next(ui.CapBackupState)
	writing.Done = 3 << 19
	r.answer(m, writing, "")
	r.wait("how far", func() bool { return r.screens[backupPage].Body[1].Trailing == "1.5 MB of 2.0 MB" })

	r.mu.Lock()
	r.stack = r.stack[:len(r.stack)-1]
	r.mu.Unlock()
	if err := r.shell.Send(ui.Msg{T: ui.MsgPopped, ScreenID: backupPage}); err != nil {
		t.Fatal(err)
	}
	r.none(1500 * time.Millisecond)

	r.act(open)
	m, _ = r.next(ui.CapBackupState)
	r.wait("as last read, before the answer", func() bool {
		s := r.screens[backupPage]
		return r.top() == backupPage && len(r.stack) == 1 && strings.Contains(texts(s), "Backing up this phone…") && s.Body[1].Trailing == "1.5 MB of 2.0 MB" &&
			len(s.Actions) == 1 && s.Actions[0].ID == "bk_stop"
	})
	writing.Done, writing.Checking = 1<<20, true
	r.answer(m, writing, "")
	r.wait("read back, as answered", func() bool {
		s := r.screens[backupPage]
		return strings.Contains(texts(s), "Checking the backup…") && s.Body[1].Trailing == "1.0 MB of 2.0 MB"
	})
	m, _ = r.next(ui.CapBackupState)
	done := idle
	done.Files = []ui.BackupFile{{Name: file, Size: 2 << 20, At: 1}}
	done.Last = &ui.BackupLast{At: 1, Ended: ui.BackupEndedDone, File: file, Size: 2 << 20}
	r.answer(m, done, "")
	r.wait("written", func() bool {
		s := r.screens[backupPage]
		return r.top() == backupPage && len(r.stack) == 1 && node(s, "bk:"+file).ID != "" && len(s.Actions) == 1 && s.Actions[0].ID == "bk_new"
	})
	r.none(1500 * time.Millisecond)
}

// The restore's page follows the free space: opened with too little (as
// the open's answer has it), it says so and leads to what takes the
// space, counted as that opens, after which its row names what takes the
// most; Settings back in front with space freed asks for the state again,
// and the warning and Restore's question go.
func TestBackupRestoreSpaceFlow(t *testing.T) {
	saveBkState(t)
	r := newBackupPagesRig(t)
	const file = "kario-20261210-013000.kbak"
	idle := ui.BackupState{State: ui.BackupIdle, Free: 1 << 30, Files: []ui.BackupFile{{Name: file, Size: 2 << 30, At: 1}}}

	r.act(sdk.ActionEvent{Screen: groupPrefix + "device", Node: "backup", Action: ui.ActionOpen})
	m, _ := r.next(ui.CapBackupState)
	r.answer(m, idle, "")
	r.wait("the page", r.read)
	r.act(sdk.ActionEvent{Screen: backupPage, Node: "bk:" + file, Action: "bk_restore"})
	r.wait("the restore's page", func() bool { return r.top() == backupOpenPage+file })
	r.act(sdk.ActionEvent{Screen: backupOpenPage + file, Action: "bk_open", Fields: map[string]string{"pass": "longenough"}})
	m, _ = r.next(ui.CapBackupOpen)
	opened := idle
	opened.Free = 512 << 20
	opened.Info = &ui.BackupInfo{File: file, Created: 1, Kinds: []ui.BackupCount{{Kind: ui.BackupPhotos, Count: 9, Bytes: 2 << 30}}, Need: 2<<30 + 50<<20}
	r.answer(m, opened, "")
	r.wait("too little space", func() bool {
		s := r.screens[backupInfoPage]
		return r.top() == backupInfoPage && strings.Contains(texts(s), "about 2.05 GB needed, 512.0 MB free on this phone") &&
			s.Actions[0].Confirm == "Restore anyway? About 1.55 GB is missing: the restore stops once the space runs out, keeping what came in by then."
	})

	r.act(sdk.ActionEvent{Screen: backupInfoPage, Node: "use", Action: ui.ActionOpen})
	m, _ = r.next(ui.CapSettingsSet)
	r.wait("what takes the space", func() bool { return r.top() == "storeuse" })
	r.answer(m, map[string]any{"storage": map[string]any{"free": 512 << 20, "total": 16 << 30, "use_at": time.Unix(1, 0),
		"use": []map[string]any{{"kind": "media", "name": "Photos and videos", "bytes": 6 << 30}}}}, "")
	r.wait("counted", func() bool { return node(r.screens[backupInfoPage], "use").Subtitle == "Photos and videos 6.00 GB" })

	r.onApp(r.p.refreshBackup)
	m, _ = r.next(ui.CapBackupState)
	freed := idle
	freed.Free = 4 << 30
	r.answer(m, freed, "")
	r.wait("space freed", func() bool {
		s := r.screens[backupInfoPage]
		return !strings.Contains(texts(s), "Not enough space") && node(s, "use").ID == "" && len(s.Actions) == 1 && s.Actions[0].Confirm == ""
	})
}

// With USB storage plugged into the phone, each backup on the phone can be
// copied to each stick that takes writes (the first by c), and each
// stick's KarioBackups folder is listed: a backup there restored by its
// row's OK, one the phone cannot restore named with why and nothing to
// press, an empty folder said so; where a stick keeps backups is said once
// the phone takes USB storage. A copy says where to (or from) and how far,
// then its read-back, its Stop deleting the half-copied file; the last
// copy where it went, under which name. Before, the page had no stick.
func TestBackupPageSticks(t *testing.T) {
	saveBkState(t)
	i18ntest.SetLang(t, "en")
	var p app
	at := time.Date(2026, 12, 10, 1, 30, 0, 0, sdk.Zone()).Unix()
	const file = "kario-20261210-013000.kbak"
	bkState.BackupState = ui.BackupState{State: ui.BackupIdle, Free: 1 << 30, Files: []ui.BackupFile{{Name: file, Size: 12 << 20, At: at}}}
	s := p.backupScreen()
	if row := node(s, "bk:"+file); len(row.Actions) != 2 || strings.Contains(texts(s), "KarioBackups") {
		t.Fatalf("no USB storage: %+v %q", row, texts(s))
	}

	bkState.USBStorage = true
	bkState.Sticks = []ui.BackupStick{
		{ID: "1-2", Label: "KARIO", Free: 3 << 20, Files: []ui.BackupFile{{Name: "old.kbak", Size: 2 << 20, At: at}, {Name: "text.kbak", Size: 5, At: at, Error: "This file is not a Kario backup"}}},
		{ID: "1-3", Label: "CAMERA", Free: 1 << 30, ReadOnly: true},
		{ID: "1-4", Label: "SPARE", Free: 2 << 30},
	}
	s = p.backupScreen()
	row := node(s, "bk:"+file)
	var ids []string
	for _, a := range row.Actions {
		ids = append(ids, a.ID)
	}
	first, _ := actionOf(row, "bk_copy:1-2")
	other, _ := actionOf(row, "bk_copy:1-4")
	if strings.Join(ids, " ") != "bk_restore bk_copy:1-2 bk_copy:1-4 bk_delete" || first.Label != "Copy to “KARIO”" || first.Key != "c" || first.Primary || first.Confirm != "" ||
		other.Label != "Copy to “SPARE”" || other.Key != "" {
		t.Fatalf("a backup's copies: %+v", row.Actions)
	}
	for _, want := range []string{"Backups on “KARIO” · 3.0 MB free", "Backups on “CAMERA” · 1.00 GB free", "Backups on “SPARE” · 2.00 GB free", "No backups in its KarioBackups folder",
		"USB storage plugged into the phone takes a new backup, or a copy of one, in its KarioBackups folder; a backup there is copied onto this phone before it is restored."} {
		if !strings.Contains(texts(s), want) {
			t.Errorf("no %q in %q", want, texts(s))
		}
	}
	if n := node(s, "bkst:1-2/old.kbak"); n.Title != "2026-12-10 01:30" || n.Subtitle != "2.0 MB" || len(n.Actions) != 1 || n.Actions[0].ID != "bk_stick_restore" || !n.Actions[0].Primary {
		t.Fatalf("a backup on the stick: %+v", n)
	}
	if n := node(s, "bkst:1-2/text.kbak"); n.Title != "text.kbak" || n.Subtitle != "This file is not a Kario backup" || len(n.Actions) != 0 {
		t.Fatalf("a file on the stick the phone cannot restore: %+v", n)
	}

	base := bkState.BackupState
	cp := base
	cp.State, cp.File, cp.To, cp.Done, cp.Total = ui.BackupCopying, file, "KARIO", 3<<20, 12<<20
	bkState.BackupState = cp
	s = p.backupScreen()
	if !strings.Contains(texts(s), "Copying the backup of 2026-12-10 01:30 to “KARIO”…") || len(s.Actions) != 1 || s.Actions[0].ID != "bk_stop" ||
		s.Actions[0].Confirm != "Stop copying? The half-copied file is deleted." || s.Body[1].Trailing != "3.0 MB of 12.0 MB" || node(s, "bk:"+file).ID != "" {
		t.Fatalf("copying: %q %+v", texts(s), s.Actions)
	}
	bkState.Checking = true
	if s = p.backupScreen(); !strings.Contains(texts(s), "Checking the copy on “KARIO”…") || strings.Contains(texts(s), "Checking the backup…") {
		t.Fatalf("reading back: %q", texts(s))
	}
	cp = base
	cp.State, cp.File, cp.From, cp.Total = ui.BackupCopying, "old.kbak", "KARIO", 2<<20
	bkState.BackupState = cp
	if s = p.backupScreen(); !strings.Contains(texts(s), "Copying the backup of 2026-12-10 01:30 from “KARIO”…") || s.Actions[0].Confirm != "Stop copying? The half-copied file is deleted." {
		t.Fatalf("copying in: %q %+v", texts(s), s.Actions)
	}

	for _, tc := range []struct {
		last         ui.BackupLast
		err          string
		want, beside []string
	}{
		{ui.BackupLast{Copy: true, At: at, Ended: ui.BackupEndedDone, File: file, To: "KARIO", StickFile: "kario-20261210-013000 (2).kbak", Size: 12 << 20}, "",
			[]string{"Last copy", "Copied to “KARIO” · 2026-12-10 01:30 · 12.0 MB", "In its KarioBackups folder as kario-20261210-013000 (2).kbak. Eject it from its notification before pulling it out."}, nil},
		{ui.BackupLast{Copy: true, At: at, Ended: ui.BackupEndedDone, File: "old.kbak", From: "KARIO", StickFile: "old.kbak", Size: 2 << 20}, "",
			[]string{"Last copy", "Copied from “KARIO” · 2026-12-10 01:30 · 2.0 MB"}, []string{"In its KarioBackups folder", "Last backup"}},
		{ui.BackupLast{Copy: true, At: at, Ended: ui.BackupEndedStopped, File: file, To: "KARIO"}, "",
			[]string{"Copy stopped · 2026-12-10 01:30: nothing was kept"}, []string{"In its KarioBackups folder", "Backup stopped"}},
		{ui.BackupLast{Copy: true, At: at, Ended: ui.BackupEndedFailed, File: "old.kbak", From: "KARIO", StickFile: "old.kbak"}, "The phone's storage filled up; the half-written backup was deleted",
			[]string{"Copy failed · 2026-12-10 01:30", "The phone's storage filled up"}, []string{"Backup failed"}},
	} {
		bkState.BackupState = base
		bkState.Last, bkState.Error = &tc.last, tc.err
		s = p.backupScreen()
		for _, want := range tc.want {
			if !strings.Contains(texts(s), want) {
				t.Errorf("%+v: no %q in %q", tc.last, want, texts(s))
			}
		}
		for _, not := range tc.beside {
			if strings.Contains(texts(s), not) {
				t.Errorf("%+v: %q in %q", tc.last, not, texts(s))
			}
		}
	}
}

// From the page to a backup copied to a stick, and one on the stick
// restored, as the user presses: Copy sends the backup and the stick and
// the page follows the copy, staying once it is done; Restore on the
// stick's row copies it in, and once it is in, the passphrase page of the
// copy on the phone opens. A Restore refused says why and opens nothing,
// even when a copy in of that backup is the last. Before, the page had
// neither.
func TestBackupStickFlow(t *testing.T) {
	saveBkState(t)
	r := newBackupPagesRig(t)
	at := time.Date(2026, 12, 10, 1, 30, 0, 0, sdk.Zone()).Unix()
	const file = "kario-20261210-013000.kbak"
	old := ui.BackupFile{Name: "old.kbak", Size: 2 << 20, At: at}
	idle := ui.BackupState{State: ui.BackupIdle, Free: 1 << 30, Files: []ui.BackupFile{{Name: file, Size: 12 << 20, At: at}}, USBStorage: true,
		Sticks: []ui.BackupStick{{ID: "1-2", Label: "KARIO", Free: 30 << 20, Files: []ui.BackupFile{old}}}}

	r.act(sdk.ActionEvent{Screen: groupPrefix + "device", Node: "backup", Action: ui.ActionOpen})
	m, _ := r.next(ui.CapBackupState)
	r.answer(m, idle, "")
	r.wait("the page", r.read)

	r.act(sdk.ActionEvent{Screen: backupPage, Node: "bk:" + file, Action: "bk_copy:1-2"})
	m, args := r.next(ui.CapBackupCopy)
	if args.File != file || args.To != "1-2" || args.From != "" {
		t.Fatalf("copy: %+v", args)
	}
	copying := idle
	copying.State, copying.File, copying.To, copying.Done, copying.Total = ui.BackupCopying, file, "KARIO", 1<<20, 12<<20
	r.answer(m, copying, "")
	r.wait("copying", func() bool {
		return strings.Contains(texts(r.screens[backupPage]), "Copying the backup of 2026-12-10 01:30 to “KARIO”…")
	})
	m, _ = r.next(ui.CapBackupState)
	copied := idle
	copied.Sticks = []ui.BackupStick{{ID: "1-2", Label: "KARIO", Free: 18 << 20, Files: []ui.BackupFile{{Name: file, Size: 12 << 20, At: at}, old}}}
	copied.Last = &ui.BackupLast{Copy: true, At: at, Ended: ui.BackupEndedDone, File: file, To: "KARIO", StickFile: file, Size: 12 << 20}
	r.answer(m, copied, "")
	r.wait("copied", func() bool { return strings.Contains(texts(r.screens[backupPage]), "Copied to “KARIO”") })
	r.none(1500 * time.Millisecond)

	stale := copied
	stale.Last = &ui.BackupLast{Copy: true, At: at, Ended: ui.BackupEndedDone, File: "old.kbak", From: "KARIO", StickFile: "old.kbak", Size: 2 << 20}
	r.act(sdk.ActionEvent{Screen: backupPage, Node: "bkst:1-2/old.kbak", Action: "bk_stick_restore"})
	m, args = r.next(ui.CapBackupCopy)
	if args.File != "old.kbak" || args.From != "1-2" || args.To != "" {
		t.Fatalf("restore from the stick: %+v", args)
	}
	r.answer(m, nil, "Not enough storage: 1.0 MB free, about 2.5 MB needed. Free some space and try again.")
	r.wait("refused", func() bool { return len(r.toasts) == 1 && strings.HasPrefix(r.toasts[0], "Not enough storage") })
	m, _ = r.next(ui.CapBackupState)
	r.answer(m, stale, "")
	r.none(500 * time.Millisecond)
	r.mu.Lock()
	top := r.top()
	r.mu.Unlock()
	if top != backupPage {
		t.Errorf("a refused restore opened %s", top)
	}

	r.act(sdk.ActionEvent{Screen: backupPage, Node: "bkst:1-2/old.kbak", Action: "bk_stick_restore"})
	m, _ = r.next(ui.CapBackupCopy)
	in := copied
	in.State, in.File, in.From, in.Total = ui.BackupCopying, "old.kbak", "KARIO", 2<<20
	r.answer(m, in, "")
	r.wait("copying in", func() bool {
		return strings.Contains(texts(r.screens[backupPage]), "Copying the backup of 2026-12-10 01:30 from “KARIO”…")
	})
	m, _ = r.next(ui.CapBackupState)
	got := stale
	got.Files = append([]ui.BackupFile{{Name: "old.kbak", Size: 2 << 20, At: at}}, copied.Files...)
	r.answer(m, got, "")
	r.wait("the passphrase page of the copy on the phone", func() bool { return r.top() == backupOpenPage+"old.kbak" })
	if s := r.screens[backupOpenPage+"old.kbak"]; !strings.Contains(texts(s), "Backup of 2026-12-10 01:30 · 2.0 MB") {
		t.Errorf("the passphrase page: %q", texts(s))
	}
}

// copyShown: the page shows a copy, its head and how far, with Stop alone.
func (r *backupRig) copyShown(head, far string) func() bool {
	return func() bool {
		s := r.screens[backupPage]
		return r.top() == backupPage && len(r.stack) == 1 && strings.Contains(texts(s), head) && len(s.Body) > 1 && s.Body[1].Kind == ui.KindProgress &&
			s.Body[1].Trailing == far && len(s.Actions) == 1 && s.Actions[0].ID == "bk_stop"
	}
}

// Restore on a backup on a stick and Copy to a stick show the copy as
// they are pressed, before the system answers (22-developer-api.md
// §3.1); a refusal puts the list back with the reason, opening nothing;
// answered, the page is the one the answer alone brought before, how far
// it is. Before, the list stayed in front, unchanged, until the answer.
func TestBackupStickCopyShownAtOnce(t *testing.T) {
	saveBkState(t)
	r := newBackupPagesRig(t)
	at := time.Date(2026, 12, 10, 1, 30, 0, 0, sdk.Zone()).Unix()
	const file = "kario-20261210-013000.kbak"
	idle := ui.BackupState{State: ui.BackupIdle, Free: 1 << 30, Files: []ui.BackupFile{{Name: file, Size: 12 << 20, At: at}}, USBStorage: true,
		Sticks: []ui.BackupStick{{ID: "1-2", Label: "KARIO", Free: 30 << 20, Files: []ui.BackupFile{{Name: "old.kbak", Size: 2 << 20, At: at}}}}}
	const out, in = "Copying the backup of 2026-12-10 01:30 to “KARIO”…", "Copying the backup of 2026-12-10 01:30 from “KARIO”…"
	listed := func() bool {
		s := r.screens[backupPage]
		return r.top() == backupPage && len(r.stack) == 1 && node(s, "bk:"+file).ID != "" && node(s, "bkst:1-2/old.kbak").ID != "" && !strings.Contains(texts(s), "Copying")
	}

	r.act(sdk.ActionEvent{Screen: groupPrefix + "device", Node: "backup", Action: ui.ActionOpen})
	m, _ := r.next(ui.CapBackupState)
	r.answer(m, idle, "")
	r.wait("the page", listed)

	r.act(sdk.ActionEvent{Screen: backupPage, Node: "bkst:1-2/old.kbak", Action: "bk_stick_restore"})
	m, _ = r.next(ui.CapBackupCopy)
	r.wait("the copy in, before the answer", r.copyShown(in, "0 B of 2.0 MB"))
	r.answer(m, nil, "Not enough storage: 1.0 MB free, about 2.5 MB needed. Free some space and try again.")
	r.wait("refused", func() bool { return len(r.toasts) == 1 && strings.HasPrefix(r.toasts[0], "Not enough storage") })
	m, _ = r.next(ui.CapBackupState)
	r.answer(m, idle, "")
	r.wait("the list again", listed)
	r.none(500 * time.Millisecond)
	r.mu.Lock()
	top := r.top()
	r.mu.Unlock()
	if top != backupPage {
		t.Fatalf("a refused restore opened %s", top)
	}

	r.act(sdk.ActionEvent{Screen: backupPage, Node: "bk:" + file, Action: "bk_copy:1-2"})
	m, _ = r.next(ui.CapBackupCopy)
	r.wait("the copy to the stick, before the answer", r.copyShown(out, "0 B of 12.0 MB"))
	r.answer(m, nil, "“KARIO” is write-protected: the phone opens its files but cannot change them.")
	r.wait("refused", func() bool {
		return len(r.toasts) == 2 && strings.HasPrefix(r.toasts[1], "“KARIO” is write-protected")
	})
	m, _ = r.next(ui.CapBackupState)
	r.answer(m, idle, "")
	r.wait("the list again", listed)

	r.act(sdk.ActionEvent{Screen: backupPage, Node: "bkst:1-2/old.kbak", Action: "bk_stick_restore"})
	m, _ = r.next(ui.CapBackupCopy)
	r.wait("the copy in, before the answer", r.copyShown(in, "0 B of 2.0 MB"))
	copying := idle
	copying.State, copying.File, copying.From, copying.Done, copying.Total = ui.BackupCopying, "old.kbak", "KARIO", 1<<20, 2<<20
	r.answer(m, copying, "")
	r.wait("how far, once answered", r.copyShown(in, "1.0 MB of 2.0 MB"))
	var old ui.Screen
	r.onApp(func() {
		now := bkState.BackupState
		bkState.BackupState = copying
		old = r.p.backupScreen()
		bkState.BackupState = now
	})
	r.mu.Lock()
	got := r.screens[backupPage]
	r.mu.Unlock()
	if texts(got) != texts(old) || got.Body[1].Fraction != old.Body[1].Fraction || got.Actions[0].Confirm != old.Actions[0].Confirm {
		t.Fatalf("answered, the page is %q %+v, the answer's own %q %+v", texts(got), got.Actions, texts(old), old.Actions)
	}
}

// Back while a backup on a stick is copied in leaves the copy going, as
// Back on a backup or a restore does: the list opened again shows how it
// ended, and its passphrase page does not open of itself later (the list
// shown again, Settings back in front). Before, it opened then.
func TestBackupStickCopyBack(t *testing.T) {
	saveBkState(t)
	r := newBackupPagesRig(t)
	r.onApp(func() { r.p.a.OnPopped = r.p.onPopped })
	at := time.Date(2026, 12, 10, 1, 30, 0, 0, sdk.Zone()).Unix()
	old := ui.BackupFile{Name: "old.kbak", Size: 2 << 20, At: at}
	idle := ui.BackupState{State: ui.BackupIdle, Free: 1 << 30, USBStorage: true,
		Sticks: []ui.BackupStick{{ID: "1-2", Label: "KARIO", Free: 30 << 20, Files: []ui.BackupFile{old}}}}
	const in = "Copying the backup of 2026-12-10 01:30 from “KARIO”…"

	r.act(sdk.ActionEvent{Screen: groupPrefix + "device", Node: "backup", Action: ui.ActionOpen})
	m, _ := r.next(ui.CapBackupState)
	r.answer(m, idle, "")
	r.wait("the page", r.read)
	r.act(sdk.ActionEvent{Screen: backupPage, Node: "bkst:1-2/old.kbak", Action: "bk_stick_restore"})
	m, _ = r.next(ui.CapBackupCopy)
	copying := idle
	copying.State, copying.File, copying.From, copying.Done, copying.Total = ui.BackupCopying, "old.kbak", "KARIO", 1<<20, 2<<20
	r.answer(m, copying, "")
	r.wait("copying in", r.copyShown(in, "1.0 MB of 2.0 MB"))
	m, _ = r.next(ui.CapBackupState)
	copying.Done = 3 << 19
	r.answer(m, copying, "")
	r.wait("how far", r.copyShown(in, "1.5 MB of 2.0 MB"))

	r.mu.Lock()
	r.stack = r.stack[:len(r.stack)-1]
	r.mu.Unlock()
	if err := r.shell.Send(ui.Msg{T: ui.MsgPopped, ScreenID: backupPage}); err != nil {
		t.Fatal(err)
	}
	r.none(1500 * time.Millisecond)

	done := idle
	done.Files = []ui.BackupFile{old}
	done.Last = &ui.BackupLast{Copy: true, At: at, Ended: ui.BackupEndedDone, File: "old.kbak", From: "KARIO", StickFile: "old.kbak", Size: 2 << 20}
	r.act(sdk.ActionEvent{Screen: groupPrefix + "device", Node: "backup", Action: ui.ActionOpen})
	m, _ = r.next(ui.CapBackupState)
	r.answer(m, done, "")
	r.wait("the list, the copy in", func() bool {
		s := r.screens[backupPage]
		return r.top() == backupPage && strings.Contains(texts(s), "Copied from “KARIO”") && node(s, "bk:old.kbak").ID != ""
	})
	r.onApp(r.p.refreshBackup)
	m, _ = r.next(ui.CapBackupState)
	r.answer(m, done, "")
	r.none(500 * time.Millisecond)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.top() != backupPage || len(r.stack) != 1 {
		t.Fatalf("the list shown again opened %q", r.stack)
	}
}

// choiceOf is a choice row's trailing text and its actions: each one's
// ID, label, whether it is checked and whether primary.
func choiceOf(n ui.Node) string {
	var acts []string
	for _, a := range n.Actions {
		acts = append(acts, fmt.Sprintf("%s=%s/%v/%v", a.ID, a.Label, a.Checked, a.Primary))
	}
	return n.Trailing + " | " + strings.Join(acts, " | ")
}

// Where a new backup goes: with no stick that takes writes the passphrase
// page asks nothing more, as before; with one, a choice row lists this
// phone, checked, and each such stick, each with its free space (not one
// that is write-protected), none pressed by OK alone. While the backup is
// written onto a stick the page says where to, and the last backup where
// it went and under which name. Before, the page could only back up onto
// the phone.
func TestBackupNewPageWhere(t *testing.T) {
	saveBkState(t)
	i18ntest.SetLang(t, "en")
	var p app
	bkState.BackupState = ui.BackupState{State: ui.BackupIdle, Free: 1 << 30}
	s := backupNewScreen()
	if len(s.Body) != 4 || s.Body[1].ID != "pass" || s.Body[3].ID != "bk_go" || s.Focus != "" || node(s, "bk_to").ID != "" {
		t.Fatalf("no stick: %+v", s)
	}
	bkState.USBStorage = true
	bkState.Sticks = []ui.BackupStick{{ID: "1-3", Label: "CAMERA", Free: 1 << 30, ReadOnly: true}}
	if s = backupNewScreen(); node(s, "bk_to").ID != "" {
		t.Fatalf("a write-protected stick only: %+v", s.Body)
	}

	bkState.Sticks = []ui.BackupStick{
		{ID: "1-2", Label: "KARIO", Free: 3 << 20},
		{ID: "1-3", Label: "CAMERA", Free: 1 << 30, ReadOnly: true},
		{ID: "1-4", Label: "SPARE", Free: 2 << 30},
	}
	s = backupNewScreen()
	row := node(s, "bk_to")
	if row.Kind != ui.KindItem || row.Title != "Back up to" || len(s.Body) != 5 || s.Body[1].ID != "bk_to" || s.Body[2].ID != "pass" || s.Body[4].ID != "bk_go" || s.Focus != "pass" ||
		choiceOf(row) != "This phone · 1.00 GB free | bk_to:=This phone · 1.00 GB free/true/false | bk_to:1-2=“KARIO” · 3.0 MB free/false/false | bk_to:1-4=“SPARE” · 2.00 GB free/false/false" {
		t.Fatalf("the choice: %s %+v", choiceOf(row), s.Body)
	}
	if strings.Contains(texts(s), "goes straight") {
		t.Fatalf("this phone chosen: %q", texts(s))
	}

	at := time.Date(2026, 12, 10, 1, 30, 0, 0, sdk.Zone()).Unix()
	const file = "kario-20261210-013000.kbak"
	base := bkState.BackupState
	bkState.State, bkState.File, bkState.To, bkState.Done, bkState.Total = ui.BackupWriting, file, "KARIO", 1<<20, 4<<20
	s = p.backupScreen()
	if !strings.Contains(texts(s), "Backing up this phone to “KARIO”…") || strings.Contains(texts(s), "Backing up this phone…") || len(s.Actions) != 1 ||
		s.Actions[0].Confirm != "Stop the backup? The half-written file is deleted." || s.Body[1].Trailing != "1.0 MB of 4.0 MB" {
		t.Fatalf("writing onto the stick: %q %+v", texts(s), s.Actions)
	}
	bkState.Checking = true
	if s = p.backupScreen(); !strings.Contains(texts(s), "Checking the backup on “KARIO”…") || strings.Contains(texts(s), "Checking the backup…") || strings.Contains(texts(s), "copy") {
		t.Fatalf("reading back on the stick: %q", texts(s))
	}

	const full = "“KARIO” filled up during the backup; the half-written file was deleted."
	for _, tc := range []struct {
		last         ui.BackupLast
		err          string
		want, beside []string
	}{
		{ui.BackupLast{At: at, Ended: ui.BackupEndedDone, File: "kario-20261210-013000 (2).kbak", To: "KARIO", StickFile: "kario-20261210-013000 (2).kbak", Size: 12 << 20,
			Kinds: []ui.BackupCount{{Kind: ui.BackupPhotos, Count: 1, Bytes: 12 << 20}}}, "",
			[]string{"Last backup", "Backed up to “KARIO” · 2026-12-10 01:30 · 12.0 MB", "In its KarioBackups folder as kario-20261210-013000 (2).kbak. Eject it from its notification before pulling it out."},
			[]string{"Last copy", "Copied", "Backed up · "}},
		{ui.BackupLast{At: at, Ended: ui.BackupEndedStopped, File: file, To: "KARIO"}, "",
			[]string{"Last backup", "Backup stopped · 2026-12-10 01:30: nothing was kept"}, []string{"In its KarioBackups folder", "Copy stopped"}},
		{ui.BackupLast{At: at, Ended: ui.BackupEndedFailed, File: file, To: "KARIO"}, full,
			[]string{"Backup failed · 2026-12-10 01:30", full}, []string{"In its KarioBackups folder", "Copy failed"}},
	} {
		bkState.BackupState = base
		bkState.Last, bkState.Error = &tc.last, tc.err
		s = p.backupScreen()
		for _, want := range tc.want {
			if !strings.Contains(texts(s), want) {
				t.Errorf("%+v: no %q in %q", tc.last, want, texts(s))
			}
		}
		for _, not := range tc.beside {
			if strings.Contains(texts(s), not) {
				t.Errorf("%+v: %q in %q", tc.last, not, texts(s))
			}
		}
		if n := node(s, "bk_last:photos"); tc.last.Kinds != nil && n.Subtitle != "12.0 MB" {
			t.Errorf("what the backup on the stick holds: %+v", n)
		}
	}
}

// From the page to a backup written onto a stick, as the user presses: on
// the passphrase page the choice row's menu picks a stick, which the page
// then says the backup goes straight onto; once that stick is gone (the
// page read again) this phone is chosen again. Back up sends the stick
// chosen with the passphrase, and the page follows the backup onto it,
// then lists it there and says where it went. Back up once more starts
// from this phone again and sends no stick. Before, backup.start never
// carried one.
func TestBackupToStickFlow(t *testing.T) {
	saveBkState(t)
	r := newBackupPagesRig(t)
	at := time.Date(2026, 12, 10, 1, 30, 0, 0, sdk.Zone()).Unix()
	const file = "kario-20261210-013000.kbak"
	kario := ui.BackupStick{ID: "1-2", Label: "KARIO", Free: 30 << 20}
	idle := ui.BackupState{State: ui.BackupIdle, Free: 1 << 30, USBStorage: true, Sticks: []ui.BackupStick{kario}}
	both := idle
	both.Sticks = []ui.BackupStick{kario, {ID: "1-4", Label: "SPARE", Free: 2 << 30}}
	fields := map[string]string{"pass": "longenough", "again": "longenough"}

	r.act(sdk.ActionEvent{Screen: groupPrefix + "device", Node: "backup", Action: ui.ActionOpen})
	m, _ := r.next(ui.CapBackupState)
	r.answer(m, both, "")
	r.wait("the page", r.read)
	r.act(sdk.ActionEvent{Screen: backupPage, Action: "bk_new"})
	r.wait("the passphrase page, this phone chosen", func() bool {
		return r.top() == backupNewPage && node(r.screens[backupNewPage], "bk_to").Trailing == "This phone · 1.00 GB free"
	})
	r.act(sdk.ActionEvent{Screen: backupNewPage, Node: "bk_to", Action: "bk_to:1-4"})
	const straight = "The backup goes straight into the KarioBackups folder on “SPARE” and is read back there; nothing of it is written to this phone."
	r.wait("SPARE chosen", func() bool {
		s := r.screens[backupNewPage]
		return r.top() == backupNewPage && strings.Contains(texts(s), straight) && s.Body[len(s.Body)-1].ID == "bk_go" && strings.HasPrefix(choiceOf(node(s, "bk_to")),
			"“SPARE” · 2.00 GB free | bk_to:=This phone · 1.00 GB free/false/false | bk_to:1-2=“KARIO” · 30.0 MB free/false/false | bk_to:1-4=“SPARE” · 2.00 GB free/true/false")
	})
	r.onApp(r.p.refreshBackup)
	m, _ = r.next(ui.CapBackupState)
	r.answer(m, idle, "")
	r.wait("SPARE gone, this phone chosen again", func() bool {
		s := r.screens[backupNewPage]
		return r.top() == backupNewPage && !strings.Contains(texts(s), "goes straight") &&
			choiceOf(node(s, "bk_to")) == "This phone · 1.00 GB free | bk_to:=This phone · 1.00 GB free/true/false | bk_to:1-2=“KARIO” · 30.0 MB free/false/false"
	})
	r.act(sdk.ActionEvent{Screen: backupNewPage, Node: "bk_to", Action: "bk_to:1-2"})
	r.wait("KARIO chosen", func() bool {
		return r.top() == backupNewPage && node(r.screens[backupNewPage], "bk_to").Trailing == "“KARIO” · 30.0 MB free"
	})
	r.none(200 * time.Millisecond)

	r.act(sdk.ActionEvent{Screen: backupNewPage, Node: "again", Action: "bk_go", Fields: fields})
	m, args := r.next(ui.CapBackupStart)
	if args.Passphrase != "longenough" || args.To != "1-2" {
		t.Fatalf("start %+v", args)
	}
	r.wait("back on the page, writing onto the stick", func() bool {
		return r.top() == backupPage && strings.Contains(texts(r.screens[backupPage]), "Backing up this phone to “KARIO”…")
	})
	writing := idle
	writing.State, writing.File, writing.To, writing.Done, writing.Total = ui.BackupWriting, file, "KARIO", 1<<20, 2<<20
	r.answer(m, writing, "")
	r.wait("progress", func() bool { return r.screens[backupPage].Body[1].Trailing == "1.0 MB of 2.0 MB" })
	m, _ = r.next(ui.CapBackupState)
	done := idle
	done.Sticks = []ui.BackupStick{{ID: "1-2", Label: "KARIO", Free: 28 << 20, Files: []ui.BackupFile{{Name: file, Size: 2 << 20, At: at}}}}
	done.Last = &ui.BackupLast{At: at, Ended: ui.BackupEndedDone, File: file, To: "KARIO", StickFile: file, Size: 2 << 20}
	r.answer(m, done, "")
	r.wait("written onto the stick", func() bool {
		s := r.screens[backupPage]
		return strings.Contains(texts(s), "Backed up to “KARIO” · 2026-12-10 01:30 · 2.0 MB") && node(s, "bkst:1-2/"+file).ID != "" && node(s, "bk:"+file).ID == ""
	})
	r.none(1500 * time.Millisecond)

	r.act(sdk.ActionEvent{Screen: backupPage, Action: "bk_new"})
	r.wait("the passphrase page again, this phone chosen", func() bool {
		return r.top() == backupNewPage && node(r.screens[backupNewPage], "bk_to").Trailing == "This phone · 1.00 GB free"
	})
	r.act(sdk.ActionEvent{Screen: backupNewPage, Action: "bk_go", Fields: fields})
	m, args = r.next(ui.CapBackupStart)
	if args.Passphrase != "longenough" || args.To != "" {
		t.Fatalf("start onto the phone %+v", args)
	}
	r.wait("writing onto the phone", func() bool {
		s := r.screens[backupPage]
		return r.top() == backupPage && strings.Contains(texts(s), "Backing up this phone…") && !strings.Contains(texts(s), "“KARIO”…")
	})
	r.answer(m, done, "")
	r.wait("idle", func() bool { return strings.Contains(texts(r.screens[backupPage]), "Backed up to “KARIO”") })
}
