package main

import (
	"encoding/json"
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
	r.wait("the page", func() bool { return r.top() == backupPage })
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
	r.wait("the page", func() bool { return r.top() == backupPage })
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
