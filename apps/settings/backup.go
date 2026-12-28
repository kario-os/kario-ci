package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Settings › My device › Backup and restore (backup.*, docs/44 §1): the
// backups kept on the phone (a computer on the cable copies them off and
// on in its Backups folder), each restored with its passphrase once the
// page has shown what it holds, copied to a USB stick, or deleted; a new
// one is written with a passphrase entered twice, then read back. The
// backups on a stick are restored once copied onto the phone. While one
// is written, restored or copied the page asks the system how far every
// second; otherwise it does not poll.

const (
	backupPage     = "backup"
	backupNewPage  = "backup_new"
	backupOpenPage = "backup_open:" // + the backup's file name
	backupInfoPage = "backup_info"
)

// bkState is the system's answer (no State before the first); info, what
// the backup opened holds, and pass, its passphrase for the restore
// (neither is saved); opening, a backup.open not answered yet; shown, the
// state the page shows; restoring, the backup on a stick whose passphrase
// page opens once it is copied onto the phone, while the page stays open;
// to, the stick a new backup goes onto (its ID; none, this phone).
var bkState struct {
	ui.BackupState
	info      *ui.BackupInfo
	pass      string
	opening   bool
	polling   bool
	shown     string
	restoring string
	to        string
	kept      kept
}

func backupKind(k string) string {
	switch k {
	case ui.BackupContacts:
		return tr.T("Contacts")
	case ui.BackupMessages:
		return tr.T("Messages")
	case ui.BackupCalls:
		return tr.T("Call log")
	case ui.BackupPhotos:
		return tr.T("Photos")
	case ui.BackupVideos:
		return tr.T("Videos")
	case ui.BackupFiles:
		return tr.T("Files")
	}
	return k
}

func backupTime(at int64) string {
	return time.Unix(at, 0).In(sdk.Zone()).Format("2006-01-02 15:04")
}

// backupFile is the kept backup of that name, as last listed.
func backupFile(name string) (ui.BackupFile, bool) {
	i := slices.IndexFunc(bkState.Files, func(f ui.BackupFile) bool { return f.Name == name })
	if i < 0 {
		return ui.BackupFile{Name: name}, false
	}
	return bkState.Files[i], true
}

// stickFile is the backup of that name on the stick labelled label, as
// last listed.
func stickFile(label, name string) ui.BackupFile {
	for _, s := range bkState.Sticks {
		if i := slices.IndexFunc(s.Files, func(f ui.BackupFile) bool { return f.Name == name }); s.Label == label && i >= 0 {
			return s.Files[i]
		}
	}
	return ui.BackupFile{Name: name}
}

// backupItem is the page's row in My device.
func (p *app) backupItem() ui.Node {
	return ui.Node{Kind: ui.KindItem, ID: "backup", Title: tr.T("Backup and restore"),
		Subtitle: tr.T("Contacts, messages, photos and files in one encrypted file"), Actions: []ui.Action{sdk.Open(tr.T("Open"))}}
}

func (p *app) backupScreen() ui.Screen {
	st := bkState.BackupState
	s := ui.Screen{ID: backupPage, Title: tr.T("Backup and restore")}
	if st.State == "" {
		s.Busy, s.Body = true, []ui.Node{sdk.Styled(ui.StyleDim, tr.T("Loading…"))}
		return s
	}
	if st.State == ui.BackupWriting || st.State == ui.BackupRestoring || st.State == ui.BackupCopying {
		stop := ui.Action{ID: "bk_stop", Label: tr.T("Stop"), Key: "x", Confirm: tr.T("Stop the backup? The half-written file is deleted.")}
		head := tr.T("Backing up this phone…")
		switch {
		case st.Checking && st.To != "":
			head = tr.T("Checking the backup on “%s”…", st.To)
		case st.Checking:
			head = tr.T("Checking the backup…")
		case st.To != "":
			head = tr.T("Backing up this phone to “%s”…", st.To)
		}
		switch {
		case st.State == ui.BackupRestoring:
			f, _ := backupFile(st.File)
			stop.Confirm = tr.T("Stop restoring? What came in so far stays.")
			head = tr.T("Restoring the backup of %s…", backupTime(f.At))
		case st.State == ui.BackupCopying:
			stop.Confirm = tr.T("Stop copying? The half-copied file is deleted.")
			f, _ := backupFile(st.File)
			head = tr.T("Copying the backup of %s to “%s”…", backupTime(f.At), st.To)
			if st.Checking {
				head = tr.T("Checking the copy on “%s”…", st.To)
			}
			if st.From != "" {
				head = tr.T("Copying the backup of %s from “%s”…", backupTime(stickFile(st.From, st.File).At), st.From)
			}
		}
		s.Actions = []ui.Action{stop}
		var frac float64
		note := bytesLabel(uint64(st.Done))
		if st.Total > 0 {
			frac = min(1, float64(st.Done)/float64(st.Total))
			note = tr.T("%s of %s", bytesLabel(uint64(st.Done)), bytesLabel(uint64(st.Total)))
		}
		s.Body = []ui.Node{sdk.Styled(ui.StyleAccent, head), sdk.Progress("", frac, note),
			sdk.Styled(ui.StyleDim, tr.T("The phone stays awake until it is done; the screen may go off."))}
		return s
	}
	s.Actions = []ui.Action{{ID: "bk_new", Label: tr.T("Back up now"), Key: "b"}}
	s.Body = []ui.Node{sdk.Styled(ui.StyleDim, tr.T("One file with the contacts kept on the phone, the messages, the call log, photos, videos, Files and the data of the apps that back up, encrypted with a passphrase you choose.")),
		sdk.Button("bk_new", tr.T("Back up now"), "bk_new")}
	if st.Error != "" {
		s.Body = append(s.Body, sdk.Styled(ui.StyleWarn, st.Error))
	}
	if l := st.Last; l != nil {
		s.Body = append(s.Body, backupLastNodes(l)...)
	}
	s.Body = append(s.Body, sdk.Section(tr.T("Backups on this phone")))
	var copies []ui.Action
	for _, k := range st.Sticks {
		if !k.ReadOnly {
			copies = append(copies, ui.Action{ID: "bk_copy:" + k.ID, Label: tr.T("Copy to “%s”", k.Label)})
		}
	}
	if len(copies) > 0 {
		copies[0].Key = "c"
	}
	for _, f := range st.Files {
		acts := append([]ui.Action{{ID: "bk_restore", Label: tr.T("Restore"), Primary: true}}, copies...)
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "bk:" + f.Name, Title: backupTime(f.At), Subtitle: bytesLabel(uint64(f.Size)),
			Actions: append(acts, ui.Action{ID: "bk_delete", Label: tr.T("Delete"), Key: "d", Confirm: tr.T("Delete this backup? Nothing can open it again.")})})
	}
	if len(st.Files) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No backups on this phone yet")))
	}
	for _, k := range st.Sticks {
		s.Body = append(s.Body, sdk.Section(tr.T("Backups on “%s” · %s free", k.Label, bytesLabel(uint64(k.Free)))))
		for _, f := range k.Files {
			n := ui.Node{Kind: ui.KindItem, ID: "bkst:" + k.ID + "/" + f.Name, Title: backupTime(f.At), Subtitle: bytesLabel(uint64(f.Size)),
				Actions: []ui.Action{{ID: "bk_stick_restore", Label: tr.T("Restore"), Primary: true}}}
			if f.Error != "" {
				n.Title, n.Subtitle, n.Actions = f.Name, f.Error, nil
			}
			s.Body = append(s.Body, n)
		}
		if len(k.Files) == 0 {
			s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No backups in its KarioBackups folder")))
		}
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Backups are kept in this phone's storage. Without the passphrase nobody can open them, you included.")),
		sdk.Styled(ui.StyleDim, tr.T("Each backup is read back once written. A computer you trust on the cable finds the backups in the phone's Backups folder; a backup it copies there can be restored here.")))
	if st.USBStorage {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("USB storage plugged into the phone takes a new backup, or a copy of one, in its KarioBackups folder; a backup there is copied onto this phone before it is restored.")))
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("%s free on this phone", bytesLabel(uint64(st.Free)))))
	return s
}

// backupLastNodes say how the last backup or restore ended and what it
// held or brought in.
func backupLastNodes(l *ui.BackupLast) []ui.Node {
	at := backupTime(l.At)
	title, style := tr.T("Last backup"), ui.StyleWarn
	copied := l.Copy
	var head string
	switch {
	case copied && l.Ended == ui.BackupEndedDone && l.To != "":
		head, style = tr.T("Copied to “%s” · %s · %s", l.To, at, bytesLabel(uint64(l.Size))), ui.StyleOK
	case copied && l.Ended == ui.BackupEndedDone:
		head, style = tr.T("Copied from “%s” · %s · %s", l.From, at, bytesLabel(uint64(l.Size))), ui.StyleOK
	case copied && l.Ended == ui.BackupEndedStopped:
		head = tr.T("Copy stopped · %s: nothing was kept", at)
	case copied:
		head = tr.T("Copy failed · %s", at)
	case l.Restore && l.Ended == ui.BackupEndedDone:
		head, style = tr.T("Restored · %s", at), ui.StyleOK
	case l.Restore && l.Ended == ui.BackupEndedStopped:
		head = tr.T("Restore stopped · %s: what came in before stays", at)
	case l.Restore:
		head = tr.T("Restore failed · %s", at)
	case l.Ended == ui.BackupEndedDone && l.To != "":
		head, style = tr.T("Backed up to “%s” · %s · %s", l.To, at, bytesLabel(uint64(l.Size))), ui.StyleOK
	case l.Ended == ui.BackupEndedDone:
		head, style = tr.T("Backed up · %s · %s", at, bytesLabel(uint64(l.Size))), ui.StyleOK
	case l.Ended == ui.BackupEndedStopped:
		head = tr.T("Backup stopped · %s: nothing was kept", at)
	default:
		head = tr.T("Backup failed · %s", at)
	}
	switch {
	case l.Restore:
		title = tr.T("Last restore")
	case copied:
		title = tr.T("Last copy")
	}
	out := []ui.Node{sdk.Section(title), sdk.Styled(style, head)}
	if l.To != "" && l.Ended == ui.BackupEndedDone {
		out = append(out, sdk.Styled(ui.StyleDim, tr.T("In its KarioBackups folder as %s. Eject it from its notification before pulling it out.", l.StickFile)))
	}
	for _, k := range l.Kinds {
		n := ui.Node{Kind: ui.KindItem, ID: "bk_last:" + k.Kind, Title: backupKind(k.Kind), Trailing: fmt.Sprint(k.Count)}
		if l.Restore {
			n.Trailing, n.Subtitle = fmt.Sprint(k.Added), switchCounts(0, k.Skipped, k.Failed)
		} else if k.Bytes > 0 {
			n.Subtitle = bytesLabel(uint64(k.Bytes))
		}
		out = append(out, n)
	}
	switch {
	case len(l.Apps) > 0 && l.Restore:
		out = append(out, sdk.Styled(ui.StyleDim, tr.T("App data restored: %s", strings.Join(l.Apps, tr.T(", ")))))
	case len(l.Apps) > 0:
		out = append(out, sdk.Styled(ui.StyleDim, tr.T("App data: %s", strings.Join(l.Apps, tr.T(", ")))))
	}
	if len(l.AppsLeft) > 0 {
		out = append(out, sdk.Styled(ui.StyleWarn, tr.T("App data not restored: %s (not installed, or still running)", strings.Join(l.AppsLeft, tr.T(", ")))))
	}
	return out
}

// backupStick is the stick a new backup goes onto: the one chosen, while
// it is listed and takes writes; nil, this phone.
func backupStick() *ui.BackupStick {
	for i, k := range bkState.Sticks {
		if k.ID == bkState.to && !k.ReadOnly {
			return &bkState.Sticks[i]
		}
	}
	return nil
}

// backupNewScreen asks for the passphrase twice and, while a stick that
// takes writes is plugged in, where the backup goes: this phone, as
// without one, or a stick, chosen in the row's menu. The row comes before
// the passphrase, whose second entry submits, the passphrase focused.
func backupNewScreen() ui.Screen {
	s := ui.Screen{ID: backupNewPage, Title: tr.T("Back up this phone"), Body: []ui.Node{
		sdk.Styled(ui.StyleDim, tr.T("Choose a passphrase of at least %d characters. It is not kept on the phone: without it the backup cannot be opened.", ui.BackupPassMin)),
	}}
	places := []string{""}
	label := map[string]string{"": tr.T("This phone · %s free", bytesLabel(uint64(bkState.Free)))}
	for _, k := range bkState.Sticks {
		if !k.ReadOnly {
			places = append(places, k.ID)
			label[k.ID] = tr.T("“%s” · %s free", k.Label, bytesLabel(uint64(k.Free)))
		}
	}
	if len(places) > 1 {
		cur := ""
		k := backupStick()
		if k != nil {
			cur = k.ID
		}
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "bk_to", Title: tr.T("Back up to"), Trailing: label[cur],
			Actions: sdk.Choices("bk_to:", cur, places, func(id string) string { return label[id] })})
		if k != nil {
			s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("The backup goes straight into the KarioBackups folder on “%s” and is read back there; nothing of it is written to this phone.", k.Label)))
		}
		s.Focus = "pass"
	}
	s.Body = append(s.Body,
		ui.Node{Kind: ui.KindInput, ID: "pass", Placeholder: tr.T("Passphrase"), Secret: true},
		ui.Node{Kind: ui.KindInput, ID: "again", Placeholder: tr.T("Passphrase again"), Secret: true, Submit: "bk_go"},
		sdk.Button("bk_go", tr.T("Back up"), "bk_go"))
	return s
}

// backupCopying shows the copy of file to the stick id, or in from it, on
// the list as it is asked for: the system's answer then says how far it
// is, and only from then on does the page ask every second (a load asked
// before the answer is not shown, kept.go). A stick no longer listed
// shows nothing; the system refuses that copy.
func (p *app) backupCopying(id, file string, in bool) {
	i := slices.IndexFunc(bkState.Sticks, func(k ui.BackupStick) bool { return k.ID == id })
	if n := len(p.pages); i < 0 || n == 0 || p.pages[n-1] != backupPage {
		return
	}
	label := bkState.Sticks[i].Label
	f, _ := backupFile(file)
	bkState.To, bkState.From = label, ""
	if in {
		f = stickFile(label, file)
		bkState.To, bkState.From = "", label
	}
	bkState.State, bkState.File, bkState.Done, bkState.Total, bkState.Checking, bkState.Error = ui.BackupCopying, file, 0, f.Size, false, ""
	p.a.Replace(p.backupScreen())
	bkState.shown = bkState.State
}

// backupOpenScreen asks for the passphrase of the backup name; which one
// it is shows once the list has it (not yet after a restart).
func backupOpenScreen(name string) ui.Screen {
	s := ui.Screen{ID: backupOpenPage + name, Title: tr.T("Restore from a backup")}
	if f, ok := backupFile(name); ok {
		s.Body = append(s.Body, sdk.Styled(ui.StyleAccent, tr.T("Backup of %s · %s", backupTime(f.At), bytesLabel(uint64(f.Size)))))
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Enter the passphrase it was made with.")),
		ui.Node{Kind: ui.KindInput, ID: "pass", Placeholder: tr.T("Passphrase"), Secret: true, Submit: "bk_open"},
		sdk.Button("bk_open", tr.T("Open"), "bk_open"))
	return s
}

// restoreShort is how many bytes more than the phone has free the restore
// of the backup opened may take; 0 when it fits or the system does not
// say.
func restoreShort() int64 {
	if in := bkState.info; in != nil && in.Need > bkState.Free {
		return in.Need - bkState.Free
	}
	return 0
}

// backupInfoScreen is what the backup opened holds, before its restore;
// when the phone has too little space for it, how much is missing and
// what to free, and its Restore asks first (as its button does).
func (p *app) backupInfoScreen() ui.Screen {
	s := ui.Screen{ID: backupInfoPage, Title: tr.T("Restore from a backup")}
	in := bkState.info
	if in == nil {
		return s
	}
	short := restoreShort()
	apps := strings.Join(in.Apps, tr.T(", "))
	restore := ui.Action{ID: "bk_go_restore", Label: tr.T("Restore"), Key: "r"}
	switch {
	case short > 0 && len(in.Apps) > 0:
		restore.Confirm = tr.T("Restore anyway? About %s is missing: the restore stops once the space runs out, keeping what came in by then. The data of %s on this phone is replaced by the backup's.",
			bytesLabel(uint64(short)), apps)
	case short > 0:
		restore.Confirm = tr.T("Restore anyway? About %s is missing: the restore stops once the space runs out, keeping what came in by then.", bytesLabel(uint64(short)))
	case len(in.Apps) > 0:
		restore.Confirm = tr.T("Restore? The data of %s on this phone is replaced by the backup's.", apps)
	}
	s.Actions = []ui.Action{restore}
	s.Body = []ui.Node{sdk.Styled(ui.StyleAccent, tr.T("Backup of %s from %s", backupTime(in.Created), cmp.Or(in.Device, tr.T("a phone"))))}
	if in.System != "" {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, in.System))
	}
	if short > 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleWarn, tr.T("Not enough space for all of it: about %s needed, %s free on this phone.", bytesLabel(uint64(in.Need)), bytesLabel(uint64(bkState.Free)))),
			sdk.Styled(ui.StyleDim, tr.T("Free %s more before restoring: delete photos, videos, files or apps you no longer need. Restored anyway, it stops once the space runs out, keeping what came in by then.", bytesLabel(uint64(short)))))
		var others int64
		for _, f := range bkState.Files {
			if f.Name != in.File {
				others += f.Size
			}
		}
		if others > 0 {
			s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("The other backups on this phone take %s: back in the list, d deletes one you no longer need.", bytesLabel(uint64(others)))))
		}
		s.Body = append(s.Body, p.useRow())
	}
	s.Body = append(s.Body, sdk.Section(tr.T("What it holds")))
	for _, k := range in.Kinds {
		n := ui.Node{Kind: ui.KindItem, ID: "bk_has:" + k.Kind, Title: backupKind(k.Kind), Trailing: fmt.Sprint(k.Count)}
		if k.Bytes > 0 {
			n.Subtitle = bytesLabel(uint64(k.Bytes))
		}
		s.Body = append(s.Body, n)
	}
	if len(in.Apps) > 0 {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "bk_has:apps", Title: tr.T("App data"), Subtitle: apps})
	}
	if len(in.Kinds) == 0 && len(in.Apps) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Nothing: the phone it was made on had nothing to back up")))
	}
	if slices.Contains(in.LeftOut, ui.BackupMessages) {
		s.Body = append(s.Body, sdk.Styled(ui.StyleWarn, tr.T("No messages: the phone it was made on had no messaging service")))
	}
	if slices.Contains(in.LeftOut, ui.BackupCalls) {
		s.Body = append(s.Body, sdk.Styled(ui.StyleWarn, tr.T("No call log: the phone it was made on had no phone service")))
	}
	button := sdk.Button("bk_go_restore", tr.T("Restore"), "bk_go_restore")
	button.Actions[0].Confirm = restore.Confirm
	s.Body = append(s.Body,
		sdk.Styled(ui.StyleDim, tr.T("Contacts, messages, calls, photos and files are added beside what is on this phone; what is here already is not added twice. An installed app that backs up gets the backup's data in place of its own.")),
		sdk.Styled(ui.StyleDim, tr.T("No backup holds account passwords, the lock PIN and fingerprints, cards, Wi-Fi and Bluetooth, settings, the apps themselves or music: sign in and set them up again.")),
		button)
	return s
}

// updateBackupInfo redraws what the backup opened holds while its page is
// open: the free space changed, or what takes it was counted.
func (p *app) updateBackupInfo() {
	if slices.Contains(p.pages, backupInfoPage) {
		p.a.Update(p.backupInfoScreen())
	}
}

// backupUpdate shows the state. On top, a page that moves on to another
// state opens afresh at its top, as switchUpdate's.
func (p *app) backupUpdate() {
	s := p.backupScreen()
	if n := len(p.pages); bkState.State != bkState.shown && n > 0 && p.pages[n-1] == backupPage {
		p.a.Replace(s)
	} else {
		p.a.Update(s)
	}
	if slices.Contains(p.pages, backupNewPage) {
		p.a.Update(backupNewScreen())
	}
	p.updateBackupInfo()
	bkState.shown = bkState.State
	p.pollBackup()
	if name := bkState.restoring; name != "" && bkState.State == ui.BackupIdle {
		bkState.restoring = ""
		l, n := bkState.Last, len(p.pages)
		if l != nil && l.From != "" && l.StickFile == name && l.Ended == ui.BackupEndedDone && n > 0 && p.pages[n-1] == backupPage {
			p.push(backupOpenScreen(l.File))
		}
	}
}

func (p *app) loadBackup(then func()) {
	var st ui.BackupState
	fresh := bkState.kept.load()
	p.a.Go(ui.CapBackupState, nil, &st, func(err error) {
		if err == nil && fresh() {
			bkState.BackupState = st
		}
		if then != nil {
			then()
		}
	})
}

// pollBackup asks for the state a second from now while the page is open
// and a backup or a restore runs.
func (p *app) pollBackup() {
	if bkState.polling || bkState.State == ui.BackupIdle || !slices.Contains(p.pages, backupPage) {
		return
	}
	bkState.polling = true
	time.AfterFunc(time.Second, func() {
		p.a.Post(func() {
			bkState.polling = false
			if slices.Contains(p.pages, backupPage) {
				p.loadBackup(p.backupUpdate)
			}
		})
	})
}

// refreshBackup reloads the page when it is open (back in front).
func (p *app) refreshBackup() {
	if slices.Contains(p.pages, backupPage) {
		p.loadBackup(p.backupUpdate)
	}
}

// restoreBackup is the page opened again after a restart.
func (p *app) restoreBackup() ui.Screen {
	p.loadBackup(p.backupUpdate)
	bkState.shown = bkState.State
	return p.backupScreen()
}

// backupCall sends a backup.* request and shows the answer if show (a
// press's, kept.go) says so.
func (p *app) backupCall(capName string, args any, show func() bool) {
	var st ui.BackupState
	p.a.Go(capName, args, &st, func(err error) {
		ok := show()
		if err != nil {
			if !ui.Cancelled(err) {
				p.a.Toast(sdk.Reason(err))
			}
			bkState.restoring = ""
			p.loadBackup(p.backupUpdate)
			return
		}
		if ok {
			bkState.BackupState = st
		}
		p.backupUpdate()
	})
}

// backupAction handles the pages' actions; false for the rest.
func (p *app) backupAction(e sdk.ActionEvent) bool {
	switch {
	case onMenu(e.Screen) && e.Node == "backup":
		// The page before the request, from the state last read: the
		// answer then fills it in (22-developer-api.md §3.1).
		p.push(p.backupScreen())
		bkState.shown = bkState.State
		p.loadBackup(p.backupUpdate)
	// A page action comes with the focused row: actions first.
	case e.Screen == backupPage && e.Action == "bk_new":
		bkState.to = ""
		p.push(backupNewScreen())
	case e.Screen == backupNewPage && strings.HasPrefix(e.Action, "bk_to:"):
		bkState.to = strings.TrimPrefix(e.Action, "bk_to:")
		p.a.Update(backupNewScreen())
	case e.Screen == backupPage && e.Action == "bk_stop":
		p.backupCall(ui.CapBackupStop, nil, bkState.kept.press())
	case e.Screen == backupPage && e.Action == "bk_restore" && strings.HasPrefix(e.Node, "bk:"):
		p.push(backupOpenScreen(strings.TrimPrefix(e.Node, "bk:")))
	case e.Screen == backupPage && e.Action == "bk_delete" && strings.HasPrefix(e.Node, "bk:"):
		p.backupCall(ui.CapBackupDelete, ui.BackupArgs{File: strings.TrimPrefix(e.Node, "bk:")}, bkState.kept.press())
	case e.Screen == backupPage && strings.HasPrefix(e.Action, "bk_copy:") && strings.HasPrefix(e.Node, "bk:"):
		file, to := strings.TrimPrefix(e.Node, "bk:"), strings.TrimPrefix(e.Action, "bk_copy:")
		p.backupCopying(to, file, false)
		p.backupCall(ui.CapBackupCopy, ui.BackupArgs{File: file, To: to}, bkState.kept.press())
	case e.Screen == backupPage && e.Action == "bk_stick_restore" && strings.HasPrefix(e.Node, "bkst:"):
		id, name, _ := strings.Cut(strings.TrimPrefix(e.Node, "bkst:"), "/")
		bkState.restoring = name
		p.backupCopying(id, name, true)
		p.backupCall(ui.CapBackupCopy, ui.BackupArgs{File: name, From: id}, bkState.kept.press())
	case e.Screen == backupNewPage && e.Action == "bk_go":
		pass := e.Fields["pass"]
		switch {
		case utf8.RuneCountInString(pass) < ui.BackupPassMin:
			p.a.Toast(tr.T("The passphrase needs at least %d characters", ui.BackupPassMin))
		case e.Fields["again"] != pass:
			p.a.Toast(tr.T("The two passphrases are not the same"))
		default:
			args := ui.BackupArgs{Passphrase: pass}
			bkState.To = ""
			if k := backupStick(); k != nil {
				args.To, bkState.To = k.ID, k.Label
			}
			p.a.Pop()
			p.popped(backupNewPage)
			bkState.State, bkState.Done, bkState.Total, bkState.Error = ui.BackupWriting, 0, 0, ""
			p.backupUpdate()
			p.backupCall(ui.CapBackupStart, args, bkState.kept.press())
		}
	case strings.HasPrefix(e.Screen, backupOpenPage) && e.Action == "bk_open":
		if bkState.opening {
			return true
		}
		name, pass := strings.TrimPrefix(e.Screen, backupOpenPage), e.Fields["pass"]
		busy := backupOpenScreen(name)
		busy.Busy = true
		p.a.Update(busy)
		bkState.opening = true
		var st ui.BackupState
		p.a.Go(ui.CapBackupOpen, ui.BackupArgs{File: name, Passphrase: pass}, &st, func(err error) {
			bkState.opening = false
			n := len(p.pages)
			if n == 0 || p.pages[n-1] != e.Screen {
				return
			}
			if err != nil || st.Info == nil {
				p.a.Update(backupOpenScreen(name))
				if err != nil && !ui.Cancelled(err) {
					p.a.Toast(sdk.Reason(err))
				}
				return
			}
			bkState.info, bkState.pass, bkState.Free = st.Info, pass, st.Free
			p.pages[n-1] = backupInfoPage
			p.a.Replace(p.backupInfoScreen())
		})
	case e.Screen == backupInfoPage && e.Node == "use" && e.Action == ui.ActionOpen:
		p.countUse()
		p.push(p.useScreen())
	case e.Screen == backupInfoPage && e.Action == "bk_go_restore" && bkState.info != nil:
		args := ui.BackupArgs{File: bkState.info.File, Passphrase: bkState.pass}
		bkState.info, bkState.pass = nil, ""
		p.a.Pop()
		p.popped(backupInfoPage)
		bkState.State, bkState.File, bkState.Done, bkState.Total, bkState.Error = ui.BackupRestoring, args.File, 0, 0, ""
		p.backupUpdate()
		p.backupCall(ui.CapBackupRestore, args, bkState.kept.press())
	default:
		return false
	}
	return true
}

// backupPopped forgets the passphrase of a backup opened once its page
// is gone, and with the list gone, the backup on a stick whose page was
// to open when copied in (Back while it copies: the copy goes on, as a
// backup or a restore does, and is restored from the list).
func backupPopped(id string) {
	switch id {
	case backupInfoPage:
		bkState.info, bkState.pass = nil, ""
	case backupPage:
		bkState.restoring = ""
	}
}
