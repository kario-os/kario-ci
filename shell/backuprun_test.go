package shell

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/backup"
	"github.com/kario-os/kario/ui"
)

// call sends a backup.* request as Settings does and waits for its answer,
// the loop running.
func (r *backupRig) call(capName string, args ui.BackupArgs) (ui.BackupState, error) {
	r.t.Helper()
	raw, _ := json.Marshal(args)
	type answer struct {
		st  ui.BackupState
		err error
	}
	got := make(chan answer, 1)
	r.c.dispatchBackup(ui.Msg{Cap: capName, Args: raw}, func(v any, err error) {
		st, _ := v.(ui.BackupState)
		got <- answer{st, err}
	})
	deadline := time.After(raceScale * 30 * time.Second)
	for {
		select {
		case a := <-got:
			return a.st, a.err
		case f := <-r.c.ev:
			f()
		case <-deadline:
			r.t.Fatalf("no answer to %s", capName)
		}
	}
}

// settle runs the loop until the backup or the restore under way ended.
func (r *backupRig) settle() ui.BackupState {
	r.t.Helper()
	deadline := time.After(raceScale * 30 * time.Second)
	for r.c.bk.run != nil {
		select {
		case f := <-r.c.ev:
			f()
		case <-deadline:
			r.t.Fatal("the backup or restore did not end")
		}
	}
	return r.c.backupState()
}

// backupDirNames are the names in the backups directory.
func (r *backupRig) backupDirNames() []string {
	r.t.Helper()
	ents, _ := os.ReadDir(r.c.backupDir())
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

func backupCounts(l *ui.BackupLast) map[string]ui.BackupCount {
	out := map[string]ui.BackupCount{}
	for _, k := range l.Kinds {
		out[k.Kind] = k
	}
	return out
}

// Settings' backup.*: a short passphrase is refused; a backup is written
// into the backups directory, no half file left, a second start and a
// restore refused meanwhile; opened with a wrong passphrase it says so,
// with the right one it lists what it holds; restored on another phone it
// says what came in by kind and whose app data did; deleted, it is gone,
// and a name outside the directory is no backup.
func TestBackupCapabilities(t *testing.T) {
	old := newBackupRig(t, true)
	old.fill()
	if _, err := old.call(ui.CapBackupStart, ui.BackupArgs{Passphrase: "1234567"}); err == nil || err.Error() != tr.T("The passphrase needs at least %d characters", ui.BackupPassMin) {
		t.Fatalf("a passphrase of 7: %v", err)
	}
	st, err := old.call(ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass})
	if err != nil || st.State != ui.BackupWriting || !strings.HasPrefix(st.File, "kario-") || !strings.HasSuffix(st.File, ".kbak") {
		t.Fatalf("start: %+v %v", st, err)
	}
	file := st.File
	if _, err := old.call(ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass}); err == nil || err.Error() != tr.T("A backup or a restore is under way already") {
		t.Fatalf("a second start: %v", err)
	}
	if _, err := old.call(ui.CapBackupRestore, ui.BackupArgs{File: file, Passphrase: backupPass}); err == nil || err.Error() != tr.T("A backup or a restore is under way already") {
		t.Fatalf("a restore while writing: %v", err)
	}
	st = old.settle()
	l := st.Last
	if l == nil || l.Restore || l.Ended != ui.BackupEndedDone || l.File != file || l.Size == 0 || st.Error != "" || st.State != ui.BackupIdle {
		t.Fatalf("written: %+v %+v", st, l)
	}
	if len(st.Files) != 1 || st.Files[0].Name != file || st.Files[0].Size != l.Size || st.Free == 0 {
		t.Fatalf("kept: %+v", st)
	}
	if names := old.backupDirNames(); !slices.Equal(names, []string{file}) {
		t.Fatalf("the backups directory holds %q", names)
	}
	got := backupCounts(l)
	for kind, n := range map[string]int{ui.BackupContacts: 2, ui.BackupMessages: 4, ui.BackupCalls: 2, ui.BackupPhotos: 1, ui.BackupVideos: 1, ui.BackupFiles: 1} {
		if got[kind].Count != n {
			t.Errorf("backed up %d %s, want %d", got[kind].Count, kind, n)
		}
	}
	if !slices.Equal(l.Apps, []string{"Calendar", "Notes"}) {
		t.Errorf("apps backed up %q", l.Apps)
	}

	if _, err := old.call(ui.CapBackupOpen, ui.BackupArgs{File: file, Passphrase: backupPass + " "}); err == nil || err.Error() != tr.T("Wrong passphrase") {
		t.Fatalf("a wrong passphrase: %v", err)
	}
	// One key derivation at a time: a second open before the first's
	// answer is refused.
	first := make(chan error, 1)
	raw0, _ := json.Marshal(ui.BackupArgs{File: file, Passphrase: backupPass})
	old.c.dispatchBackup(ui.Msg{Cap: ui.CapBackupOpen, Args: raw0}, func(_ any, err error) { first <- err })
	if _, err := old.call(ui.CapBackupOpen, ui.BackupArgs{File: file, Passphrase: backupPass}); err == nil || err.Error() != tr.T("A backup is being opened already") {
		t.Fatalf("a second open at once: %v", err)
	}
	for len(first) == 0 {
		(<-old.c.ev)()
	}
	if err := <-first; err != nil {
		t.Fatalf("the first open: %v", err)
	}
	st, err = old.call(ui.CapBackupOpen, ui.BackupArgs{File: file, Passphrase: backupPass})
	if err != nil || st.Info == nil {
		t.Fatalf("open: %+v %v", st, err)
	}
	in := st.Info
	if in.File != file || in.Device != "Kario (test)" || in.Created == 0 || !slices.Equal(in.Apps, []string{"Calendar", "Notes"}) ||
		!slices.Contains(in.LeftOut, "accounts") || len(in.Kinds) != 6 {
		t.Fatalf("what it holds: %+v", in)
	}

	phone := newBackupRig(t, false)
	if err := os.MkdirAll(phone.c.backupDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(old.c.backupDir(), file))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(phone.c.backupDir(), file), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	st, err = phone.call(ui.CapBackupRestore, ui.BackupArgs{File: file, Passphrase: backupPass})
	if err != nil || st.State != ui.BackupRestoring || st.File != file {
		t.Fatalf("restore: %+v %v", st, err)
	}
	st = phone.settle()
	l = st.Last
	if l == nil || !l.Restore || l.Ended != ui.BackupEndedDone || st.Error != "" {
		t.Fatalf("restored: %+v %+v", st, l)
	}
	got = backupCounts(l)
	for kind, n := range map[string]int{ui.BackupContacts: 2, ui.BackupMessages: 4, ui.BackupCalls: 2, ui.BackupPhotos: 1, ui.BackupVideos: 1, ui.BackupFiles: 1} {
		if k := got[kind]; k.Added != n || k.Count != n || k.Skipped != 0 || k.Failed != 0 {
			t.Errorf("restored %s: %+v, want %d added", kind, k, n)
		}
	}
	if !slices.Equal(l.Apps, []string{"Calendar"}) || !slices.Equal(l.AppsLeft, []string{"Notes"}) {
		t.Errorf("apps restored %q, not %q", l.Apps, l.AppsLeft)
	}
	st, _ = phone.call(ui.CapBackupRestore, ui.BackupArgs{File: file, Passphrase: backupPass})
	if st = phone.settle(); backupCounts(st.Last)[ui.BackupContacts].Skipped != 2 || backupCounts(st.Last)[ui.BackupContacts].Added != 0 {
		t.Errorf("restored again: %+v", st.Last)
	}

	st, err = old.call(ui.CapBackupDelete, ui.BackupArgs{File: file})
	if err != nil || len(st.Files) != 0 || len(old.backupDirNames()) != 0 {
		t.Fatalf("deleted: %+v %v %q", st, err, old.backupDirNames())
	}
	if err := os.WriteFile(filepath.Join(old.c.cfg.StateDir, "elsewhere.kbak"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", file, "../elsewhere.kbak", "x.txt", ".x.kbak", "backups"} {
		if _, err := old.call(ui.CapBackupOpen, ui.BackupArgs{File: bad, Passphrase: backupPass}); err == nil || err.Error() != tr.T("No such backup") {
			t.Errorf("open %q: %v", bad, err)
		}
		if _, err := old.call(ui.CapBackupDelete, ui.BackupArgs{File: bad}); err == nil || err.Error() != tr.T("No such backup") {
			t.Errorf("delete %q: %v", bad, err)
		}
	}
	if _, err := os.Stat(filepath.Join(old.c.cfg.StateDir, "elsewhere.kbak")); err != nil {
		t.Errorf("a file outside the backups directory: %v", err)
	}
}

// backup.open says how much free space the restore may take, for Settings
// to tell before it starts: what the backup holds, its apps' data
// included, and the room the system keeps for itself, which follows the
// partition's size; nothing when the storage cannot be read (the restore
// does not check it then).
func TestBackupOpenSaysWhatTheRestoreNeeds(t *testing.T) {
	r := newBackupRig(t, true)
	r.fill()
	r.call(ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass})
	st := r.settle()
	if len(st.Files) != 1 {
		t.Fatalf("written: %+v", st)
	}
	file := st.Files[0].Name
	f, err := os.Open(filepath.Join(r.c.backupDir(), file))
	if err != nil {
		t.Fatal(err)
	}
	br, err := backup.Open(f, backupPass)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	m := br.Manifest()
	var held, apps int64
	for _, k := range m.Kinds {
		held += k.Bytes
	}
	for _, a := range m.Apps {
		apps += a.Bytes
	}
	if held == 0 || apps == 0 {
		t.Fatalf("the manifest: %+v", m)
	}
	for _, c := range []struct{ total, keep int64 }{{32 << 30, 50 << 20}, {1 << 30, (1 << 30) * 5 / 100 / 2}} {
		r.c.storage.simFree, r.c.storage.simTotal = 1<<20, uint64(c.total)
		st, err := r.call(ui.CapBackupOpen, ui.BackupArgs{File: file, Passphrase: backupPass})
		if err != nil || st.Info == nil || st.Info.Need != held+apps+c.keep || st.Free != 1<<20 {
			t.Errorf("on %d bytes: %+v %v, want need %d", c.total, st.Info, err, held+apps+c.keep)
		}
	}

	r.c.storage.simFree, r.c.storage.simTotal = 0, 0
	old := storageStatfs
	t.Cleanup(func() { storageStatfs = old })
	storageStatfs = func(string) (uint64, uint64, error) { return 0, 0, errors.New("no file system") }
	if st, err := r.call(ui.CapBackupOpen, ui.BackupArgs{File: file, Passphrase: backupPass}); err != nil || st.Info == nil || st.Info.Need != 0 {
		t.Errorf("the storage unread: %+v %v", st.Info, err)
	}
}

// A backup stopped leaves no file and no error; a restore stopped says so
// and is no failure; the half file a power cut left is not listed and
// goes; without room the backup fails before it writes, and a damaged
// backup's restore fails with the reason.
func TestBackupStopsAndFailures(t *testing.T) {
	r := newBackupRig(t, false)
	r.fill()
	dir := r.c.backupDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "kario-20260101-000000.kbak.part"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st, _ := r.call(ui.CapBackupState, ui.BackupArgs{}); len(st.Files) != 0 || len(r.backupDirNames()) != 0 {
		t.Fatalf("a power cut's half file: %+v %q", st, r.backupDirNames())
	}

	if _, err := r.call(ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass}); err != nil {
		t.Fatal(err)
	}
	if st, err := r.call(ui.CapBackupStop, ui.BackupArgs{}); err != nil || st.State != ui.BackupWriting {
		t.Fatalf("stop: %+v %v", st, err)
	}
	st := r.settle()
	if st.Last == nil || st.Last.Ended != ui.BackupEndedStopped || st.Error != "" || len(st.Files) != 0 || len(r.backupDirNames()) != 0 {
		t.Fatalf("stopped: %+v %+v %q", st, st.Last, r.backupDirNames())
	}

	r.call(ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass})
	st = r.settle()
	if len(st.Files) != 1 {
		t.Fatalf("written: %+v", st)
	}
	file := st.Files[0].Name
	if _, err := r.call(ui.CapBackupRestore, ui.BackupArgs{File: file, Passphrase: backupPass}); err != nil {
		t.Fatal(err)
	}
	r.call(ui.CapBackupStop, ui.BackupArgs{})
	st = r.settle()
	if st.Last == nil || !st.Last.Restore || st.Last.Ended != ui.BackupEndedStopped || st.Error != "" {
		t.Fatalf("restore stopped: %+v %+v", st, st.Last)
	}

	raw, _ := os.ReadFile(filepath.Join(dir, file))
	if err := os.WriteFile(filepath.Join(dir, "cut.kbak"), raw[:len(raw)-100], 0o600); err != nil {
		t.Fatal(err)
	}
	r.call(ui.CapBackupRestore, ui.BackupArgs{File: "cut.kbak", Passphrase: backupPass})
	st = r.settle()
	if st.Last == nil || st.Last.Ended != ui.BackupEndedFailed || st.Error != tr.T("The backup is damaged") {
		t.Fatalf("a damaged backup: %+v %+v", st, st.Last)
	}

	r.c.storage.simFree, r.c.storage.simTotal = 1<<20, 32<<30
	r.call(ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass})
	st = r.settle()
	noRoom, _, _ := strings.Cut(tr.T("Not enough storage: %s free, about %s needed. Free some space and try again.", "\x00", "\x00"), "\x00")
	if st.Last == nil || st.Last.Ended != ui.BackupEndedFailed || !strings.HasPrefix(st.Error, noRoom+sizeText(1<<20)) || len(st.Files) != 2 || len(r.backupDirNames()) != 2 {
		t.Fatalf("no room: %+v %+v %q", st, st.Last, r.backupDirNames())
	}
	if st.Free != 1<<20 {
		t.Errorf("free %d", st.Free)
	}
}

// A backup is read back whole before it gets its name: meanwhile the
// state says it is being checked, done of its file's bytes. A byte that
// changed on the way to the storage fails it with the reason, and neither
// it nor its part is kept; Stop meanwhile keeps nothing either; the
// backups kept before stay.
func TestBackupReadBack(t *testing.T) {
	r := newBackupRig(t, false)
	r.fill()
	old := backupWritten
	t.Cleanup(func() { backupWritten = old })
	reached, release := make(chan string, 1), make(chan struct{})
	backupWritten = func(part string) {
		reached <- part
		<-release
	}
	if _, err := r.call(ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass}); err != nil {
		t.Fatal(err)
	}
	var part string
	for deadline := time.After(raceScale * 30 * time.Second); part == ""; {
		select {
		case part = <-reached:
		case f := <-r.c.ev:
			f()
		case <-deadline:
			t.Fatal("the backup was not written")
		}
	}
	info, err := os.Stat(part)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := r.call(ui.CapBackupState, ui.BackupArgs{})
	if st.State != ui.BackupWriting || !st.Checking || st.Done != 0 || st.Total != info.Size() || len(st.Files) != 0 {
		t.Fatalf("being read back: %+v, its file %d bytes", st, info.Size())
	}
	close(release)
	st = r.settle()
	if st.Last == nil || st.Last.Ended != ui.BackupEndedDone || st.Checking || len(st.Files) != 1 || st.Files[0].Size != info.Size() {
		t.Fatalf("read back: %+v %+v", st, st.Last)
	}
	kept := st.Files[0].Name

	backupWritten = func(part string) {
		raw, err := os.ReadFile(part)
		if err == nil {
			raw[len(raw)/2] ^= 1
			err = os.WriteFile(part, raw, 0o600)
		}
		if err != nil {
			t.Error(err)
		}
	}
	r.call(ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass})
	st = r.settle()
	if st.Last == nil || st.Last.Ended != ui.BackupEndedFailed ||
		st.Error != tr.T("The backup did not read back as it was written, so it was deleted. Try again; if it happens again, the phone's storage may be failing.") {
		t.Fatalf("a byte changed: %+v %+v", st, st.Last)
	}
	if names := r.backupDirNames(); !slices.Equal(names, []string{kept}) || len(st.Files) != 1 {
		t.Fatalf("after the failed read-back the backups directory holds %q, lists %+v", names, st.Files)
	}

	reached, release = make(chan string, 1), make(chan struct{})
	backupWritten = func(part string) {
		reached <- part
		<-release
	}
	r.call(ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass})
	for deadline, waiting := time.After(raceScale*30*time.Second), true; waiting; {
		select {
		case <-reached:
			waiting = false
		case f := <-r.c.ev:
			f()
		case <-deadline:
			t.Fatal("the third backup was not written")
		}
	}
	r.call(ui.CapBackupStop, ui.BackupArgs{})
	close(release)
	st = r.settle()
	if st.Last == nil || st.Last.Ended != ui.BackupEndedStopped || st.Error != "" {
		t.Fatalf("stopped while read back: %+v %+v", st, st.Last)
	}
	if names := r.backupDirNames(); !slices.Equal(names, []string{kept}) {
		t.Fatalf("after a stop while read back the backups directory holds %q", names)
	}
}

// An app that backs up but has no file yet (the calendar right after the
// first boot) is not among the apps whose data a backup holds: the restore
// would replace nothing, yet Settings would list it and ask to replace it.
func TestBackupLeavesOutAppsWithoutData(t *testing.T) {
	r := newBackupRig(t, true)
	r.appFile(backupNotes, "kario-storage.json", `{"notes":[]}`)
	var p *backupPlan
	if err := r.run(func() (err error) { p, err = r.c.backupGather(); return err }); err != nil {
		t.Fatal(err)
	}
	if m := p.manifest(backupAt); len(m.Apps) != 1 || m.Apps[0].ID != backupNotes || m.Apps[0].Files != 1 {
		t.Fatalf("apps %+v", m.Apps)
	}
}

// The phone does not sleep while a backup or a restore runs, the screen
// off, and stays in the awake phase however long it takes, as for an
// update installing.
func TestBackupKeepsAwake(t *testing.T) {
	c := snapCore(t)
	c.sleep.sys, c.sleep.allowed = &wokenSleeper{slept: make(chan struct{}, 1)}, true
	screenOffAWhile(c)
	before := awakeWhy(c)
	c.bk.run = &backupRun{file: "kario-20261210-010000.kbak"}
	if why := awakeWhy(c); why != "backup or restore running" {
		t.Fatalf("a backup running: awake for %q", why)
	}
	c.screen.offAt = c.now().Add(-2 * deepAfterByTime)
	if phase, why := c.standbyNow(c.now()); phase != standbyAwake || why != "backup or restore running" {
		t.Fatalf("a backup running for long: %s (%s)", phase, why)
	}
	c.bk.run = nil
	if why := awakeWhy(c); why != before {
		t.Fatalf("after the backup: awake for %q, before %q", why, before)
	}
}
