package shell

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/backup"
	"github.com/kario-os/kario/ui"
)

// newStickBackupRig is newStickRig on a phone with something to back up:
// a photo, a file in Files and the calendar's data (it backs up), the
// backup's key derivation cheap.
func newStickBackupRig(t *testing.T, first []byte) *stickRig {
	t.Helper()
	old := backupParams
	backupParams = backup.Params{Time: 1, Memory: 8, Threads: 1, Chunk: 4096}
	t.Cleanup(func() { backupParams = old })
	r := newStickRig(t, first, false)
	c := r.c
	c.apps = append(c.apps, &App{M: &Manifest{ID: backupCalendar, Name: "Calendar", Backup: true}})
	c.media = openMedia(filepath.Join(c.cfg.StateDir, "media"), "", t.Logf)
	t.Cleanup(func() { c.media.added.flush(time.Minute) })
	c.files = openFiles(filepath.Join(c.cfg.StateDir, "files"), t.Logf)
	if _, err := c.media.add(testPNG(t, 32, 24), "Beach", backupAt); err != nil {
		t.Fatal(err)
	}
	if _, err := c.files.add("notes/1.txt", []byte("milk, eggs"), backupAt); err != nil {
		t.Fatal(err)
	}
	r.appFile(backupCalendar, "kario-storage.json", `{"events":[1]}`)
	return r
}

// askNow asks for a backup.* as Settings does: it answers at once, what it
// started going on.
func (r *stickRig) askNow(capName string, args ui.BackupArgs) (ui.BackupState, error) {
	r.t.Helper()
	raw, _ := json.Marshal(args)
	var st ui.BackupState
	var err error
	answered := false
	r.c.dispatchBackup(ui.Msg{Cap: capName, Args: raw}, func(v any, e error) {
		st, _ = v.(ui.BackupState)
		err, answered = e, true
	})
	if !answered {
		r.t.Fatalf("%s did not answer at once", capName)
	}
	return st, err
}

// looping waits for ch while running what is posted to the loop (a backup
// gathers what it holds there).
func looping[T any](t *testing.T, c *Core, ch chan T, what string) T {
	t.Helper()
	hang := time.After(raceScale * 10 * time.Second)
	for {
		select {
		case v := <-ch:
			return v
		case f := <-c.ev:
			f()
		case <-hang:
			t.Fatalf("%s never came", what)
		}
	}
}

// holdWrite holds the first write to a file on the stick, saying so on
// held, until release says what it gets: nil, it is written.
func (r *stickRig) holdWrite() (held chan struct{}, release chan error) {
	held, release = make(chan struct{}, 1), make(chan error, 1)
	var once sync.Once
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	r.m.write = func(f *os.File, b []byte) (int, error) {
		first := false
		once.Do(func() { first = true })
		if first {
			held <- struct{}{}
			if err := <-release; err != nil {
				return 0, err
			}
		}
		return f.Write(b)
	}
	return held, release
}

// A backup Settings sends to a stick is written straight into its
// KarioBackups folder, nothing of it on the phone, whose storage could not
// have held it: written as its part, read back from the stick with the
// passphrase (the progress starting again, checking), renamed. The
// stick's backups and free space are read again (its notification too),
// and the last backup is the one to it, under which name, with what it
// held. Listed on the stick, it restores on another phone what this one
// had. Before, backup.start wrote only onto the phone, and refused here.
func TestStickBackupWrittenStraight(t *testing.T) {
	r := newStickBackupRig(t, fatSector("KARIO", 0))
	r.c.storage.simFree, r.c.storage.simTotal = 1<<20, 32<<30
	parts, release := holdReadBack(t)
	st, err := r.askNow(ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass, To: "1-2"})
	if err != nil || st.State != ui.BackupWriting || st.To != "KARIO" || st.From != "" || !strings.HasPrefix(st.File, "kario-") || !strings.HasSuffix(st.File, backupExt) {
		t.Fatalf("started: %+v, %v", st, err)
	}
	file := st.File
	part := looping(t, r.c, parts, "the backup's read-back")
	if want := filepath.Join(r.dir, stickBackups, file+backupPart); part != want {
		t.Fatalf("part %s, want %s", part, want)
	}
	if b, _ := os.ReadFile(part); len(b) == 0 {
		t.Fatal("the part is empty before its read-back")
	} else if _, _, err := backup.Verify(bytes.NewReader(b), backupPass); err != nil {
		t.Fatalf("the part before its read-back: %v", err)
	}
	if st := r.c.backupState(); st.State != ui.BackupWriting || st.To != "KARIO" || !st.Checking || st.Done != 0 || st.Total == 0 {
		t.Fatalf("reading back: %+v", st)
	}
	if names := r.backupDirNames(); !slices.Equal(names, []string{r.file}) {
		t.Errorf("on the phone while writing: %q", names)
	}
	r.m.room(2<<20, 4<<20)
	close(release)
	st = r.settle()
	l := st.Last
	if l == nil || l.Ended != ui.BackupEndedDone || l.Restore || l.To != "KARIO" || l.From != "" || l.File != file || l.StickFile != file || l.Size == 0 || st.Error != "" {
		t.Fatalf("written: %+v, %q", l, st.Error)
	}
	if k := backupCounts(l); k[backup.KindPhotos].Count != 1 || k[backup.KindFiles].Count != 1 || !slices.Equal(l.Apps, []string{"Calendar"}) {
		t.Errorf("what it holds: %+v", l)
	}
	raw, err := os.ReadFile(filepath.Join(r.dir, stickBackups, file))
	if err != nil || int64(len(raw)) != l.Size {
		t.Fatalf("on the stick: %d bytes, %v; the last backup's %d", len(raw), err, l.Size)
	}
	if names := r.onStick(); !slices.Equal(names, []string{file}) {
		t.Errorf("on the stick: %q", names)
	}
	if names := r.backupDirNames(); !slices.Equal(names, []string{r.file}) {
		t.Errorf("on the phone: %q", names)
	}
	if !slices.Equal(stickNames(st.Files), []string{r.file}) {
		t.Errorf("the phone's backups: %q", stickNames(st.Files))
	}
	if len(st.Sticks) != 1 || st.Sticks[0].Label != "KARIO" || st.Sticks[0].Free != 2<<20 || !slices.Equal(stickNames(st.Sticks[0].Files), []string{file}) ||
		st.Sticks[0].Files[0].Size != l.Size || st.Sticks[0].Files[0].Error != "" {
		t.Errorf("the stick listed again: %+v", st.Sticks)
	}
	if n := stickNotifOf(r.c, "1-2"); n == nil || n.n.Body != tr.T("%s free of %s. Eject it before pulling it out.", "2.0 MB", "4.0 MB") {
		t.Errorf("the stick's notification: %+v", n)
	}

	phone := newBackupRig(t, false)
	phone.appFile(backupCalendar, "kario-storage.json", `{"events":[]}`)
	res, err := phone.restore(raw, backupPass)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added[backup.KindPhotos] != 1 || res.Added[backup.KindFiles] != 1 || len(res.Failed) != 0 || !slices.Equal(res.Apps, []string{backupCalendar}) {
		t.Errorf("restored %+v", res)
	}
	if got := phone.appFiles(backupCalendar)["kario-storage.json"]; got != `{"events":[1]}` {
		t.Errorf("the calendar's data restored: %q", got)
	}
	if f := phone.c.files.Items; len(f) != 1 || f[0].Name != "notes_1.txt" {
		t.Errorf("files restored: %+v", f)
	}
}

// A backup the stick has no room for is refused before anything is
// written to it, saying how much it has and how much the backup needs
// (what it holds, a hundredth more and 1 MB), as a copy to it is; with
// that much free it is written. Nor is one written that FAT32 could not
// hold in a file (exFAT could: there, the room it has is what counts). A
// write-protected stick, one no longer mounted, a short passphrase and a
// run under way already are refused at once. Before, backup.start wrote
// onto the phone whatever the stick had.
func TestStickBackupStraightRefused(t *testing.T) {
	need := func(r *stickRig) uint64 {
		t.Helper()
		var n int64
		if err := r.run(func() error {
			p, err := r.c.backupGather()
			if err == nil {
				n = p.bytes()
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return uint64(n + n/100)
	}
	roomErr := func(free, need uint64) string {
		return tr.T("“%s” has %s free; the backup needs %s. Free some space on it, or use other storage.", "KARIO", sizeText(free), sizeText(need+stickSlack))
	}
	started := func(r *stickRig) {
		t.Helper()
		if st, err := r.askNow(ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass, To: "1-2"}); err != nil || st.State != ui.BackupWriting || st.To != r.stick().label {
			t.Fatalf("started: %+v, %v", st, err)
		}
	}

	r := newStickBackupRig(t, fatSector("KARIO", 0))
	n := need(r)
	r.m.room(n+stickSlack-1, 4<<20)
	started(r)
	if st := r.settle(); st.Last == nil || st.Last.Ended != ui.BackupEndedFailed || st.Last.To != "KARIO" || st.Last.StickFile != "" || st.Error != roomErr(n+stickSlack-1, n) {
		t.Fatalf("no room: %+v, %q", st.Last, st.Error)
	}
	if _, err := os.Stat(filepath.Join(r.dir, stickBackups)); err == nil {
		t.Error("a refused backup wrote to the stick")
	}
	if names := r.backupDirNames(); !slices.Equal(names, []string{r.file}) {
		t.Errorf("a refused backup on the phone: %q", names)
	}
	r.m.room(n+stickSlack, 4<<20)
	started(r)
	if st := r.settle(); st.Last == nil || st.Last.Ended != ui.BackupEndedDone || len(r.onStick()) != 1 {
		t.Fatalf("just room: %+v, %q, on the stick %q", st.Last, st.Error, r.onStick())
	}

	r.appFile(backupCalendar, "big.bin", "")
	if err := os.Truncate(filepath.Join(r.c.cfg.StateDir, "apps", backupCalendar, "big.bin"), fatMaxFile); err != nil {
		t.Fatal(err)
	}
	n = need(r)
	r.m.room(8<<30, 16<<30)
	started(r)
	fat := tr.T("“%s” is formatted as FAT32, which holds no file over 4 GB, and this backup would be about %s. Back up to this phone and hand the backup to a computer over the cable, or use storage formatted as exFAT.", "KARIO", sizeText(n))
	if st := r.settle(); st.Last == nil || st.Last.Ended != ui.BackupEndedFailed || st.Error != fat {
		t.Fatalf("over FAT32's limit: %+v, %q", st.Last, st.Error)
	}
	if len(r.onStick()) != 1 {
		t.Errorf("over FAT32's limit, on the stick: %q", r.onStick())
	}
	ex := newStickBackupRig(t, exfatSector())
	ex.appFile(backupCalendar, "big.bin", "")
	if err := os.Truncate(filepath.Join(ex.c.cfg.StateDir, "apps", backupCalendar, "big.bin"), fatMaxFile); err != nil {
		t.Fatal(err)
	}
	n = need(ex)
	started(ex)
	if st := ex.settle(); st.Error != tr.T("“%s” has %s free; the backup needs %s. Free some space on it, or use other storage.", ex.stick().label, sizeText(3<<20), sizeText(n+stickSlack)) {
		t.Fatalf("exFAT, 3 MB free: %+v, %q", st.Last, st.Error)
	}

	parts, release := holdReadBack(t)
	r = newStickBackupRig(t, fatSector("KARIO", 0))
	started(r)
	looping(t, r.c, parts, "the backup's read-back")
	for _, tc := range []struct {
		capName string
		args    ui.BackupArgs
	}{
		{ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass, To: "1-2"}},
		{ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass}},
		{ui.CapBackupCopy, ui.BackupArgs{File: r.file, To: "1-2"}},
	} {
		if _, err := r.askNow(tc.capName, tc.args); err == nil || err.Error() != tr.T("A backup or a restore is under way already") {
			t.Errorf("%s %+v while a backup is written onto the stick: %v", tc.capName, tc.args, err)
		}
	}
	close(release)
	r.settle()
	for _, tc := range []struct {
		args ui.BackupArgs
		want string
	}{
		{ui.BackupArgs{Passphrase: backupPass, To: "1-9"}, tr.T("The USB storage is not plugged in any more")},
		{ui.BackupArgs{Passphrase: "1234567", To: "1-2"}, tr.T("The passphrase needs at least %d characters", ui.BackupPassMin)},
	} {
		if st, err := r.askNow(ui.CapBackupStart, tc.args); err == nil || err.Error() != tc.want || st.State != ui.BackupIdle {
			t.Errorf("%+v: %+v, %v", tc.args, st, err)
		}
	}
	ro := newStickRig(t, fatSector("KARIO", 0), true)
	if st, err := ro.askNow(ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass, To: "1-2"}); err == nil || st.State != ui.BackupIdle ||
		err.Error() != tr.T("“%s” is write-protected: the phone opens its files but cannot change them.", "KARIO") {
		t.Errorf("write-protected: %+v, %v", st, err)
	}
}

// A stick pulled out while a backup is written onto it ends the backup:
// the write fails, the part goes (on a real stick, gone with it, the part
// goes the next time the stick is listed), the backup failed saying the
// stick was pulled out, and the stick is let go lazily once the backup's
// job is done. Stopped in Settings, the backup ends the same way,
// stopped. A write the stick refuses, or a stick that fills up, ends it
// saying so. Nothing is left on the stick or on the phone. Before,
// backup.start never wrote onto a stick.
func TestStickBackupStraightPulledOrStopped(t *testing.T) {
	pull := func(r *stickRig) {
		r.s.unplug("1-2")
		r.s.noDisks()
		r.c.checkUSBHost()
	}
	stop := func(r *stickRig) { r.call(ui.CapBackupStop, ui.BackupArgs{}) }
	for _, tc := range []struct {
		name  string
		end   func(*stickRig)
		fail  error
		ended string
		err   string
	}{
		{"pulled out", pull, unix.EIO, ui.BackupEndedFailed, tr.T("“%s” was pulled out during the backup, so nothing was kept. Plug it in again and back up once more.", "KARIO")},
		{"stopped", stop, nil, ui.BackupEndedStopped, ""},
		{"a write refused", nil, unix.EIO, ui.BackupEndedFailed, tr.T("Could not write the backup to “%s”, so it was deleted. Check it on a computer.", "KARIO")},
		{"filled up", nil, unix.ENOSPC, ui.BackupEndedFailed, tr.T("“%s” filled up during the backup; the half-written file was deleted.", "KARIO")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newStickBackupRig(t, fatSector("KARIO", 0))
			held, release := r.holdWrite()
			if st, err := r.askNow(ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass, To: "1-2"}); err != nil || st.To != "KARIO" {
				t.Fatalf("started: %+v, %v", st, err)
			}
			looping(t, r.c, held, "the backup's first write to the stick")
			if _, err := os.Stat(filepath.Join(r.dir, stickBackups)); err != nil {
				t.Errorf("writing, the stick's KarioBackups folder: %v", err)
			}
			if tc.end != nil {
				tc.end(r)
			}
			release <- tc.fail
			st := r.settle()
			settleSticks(t, r.c)
			if l := st.Last; l == nil || l.Ended != tc.ended || l.To != "KARIO" || l.StickFile != "" || l.Size != 0 || st.Error != tc.err {
				t.Fatalf("%+v, %q", l, st.Error)
			}
			if names := r.onStick(); len(names) != 0 {
				t.Errorf("left on the stick: %q", names)
			}
			if names := r.backupDirNames(); !slices.Equal(names, []string{r.file}) {
				t.Errorf("on the phone: %q", names)
			}
			if tc.end != nil && tc.ended == ui.BackupEndedFailed {
				if got := r.m.took(); !slices.Equal(got, []string{fmt.Sprintf("umount %s %d", r.dir, unix.MNT_DETACH)}) || len(st.Sticks) != 0 {
					t.Errorf("pulled out: %q, listed %+v", got, st.Sticks)
				}
			} else if len(st.Sticks) != 1 || len(st.Sticks[0].Files) != 0 {
				t.Errorf("listed: %+v", st.Sticks)
			}
		})
	}
}

// Eject while a backup is written onto the stick is refused, saying a
// backup is being written to it: the stick stays mounted, its
// notification too; once the backup is done, Eject works. A backup that
// does not read back from the stick as it was written is deleted there,
// and the phone says so. Before, backup.start never wrote onto a stick.
func TestStickBackupStraightEjectOrUnread(t *testing.T) {
	t.Run("eject", func(t *testing.T) {
		r := newStickBackupRig(t, fatSector("KARIO", 0))
		parts, release := holdReadBack(t)
		st, err := r.askNow(ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass, To: "1-2"})
		if err != nil || st.To != "KARIO" {
			t.Fatalf("started: %+v, %v", st, err)
		}
		looping(t, r.c, parts, "the backup's read-back")
		r.c.sendNotifAction(stickNotifOf(r.c, "1-2"), "eject", "")
		refused := tr.T("“%s” is in use: a backup is being written to it. Eject it once the backup is done, or stop it in Settings.", "KARIO")
		if got := r.m.took(); len(got) != 0 || r.stick().state != stickMounted || stickNotifOf(r.c, "1-2") == nil || r.lastToast() != refused {
			t.Fatalf("Eject during the backup: %q, %+v, toast %q", got, r.stick(), r.lastToast())
		}
		close(release)
		if st := r.settle(); st.Last == nil || st.Last.Ended != ui.BackupEndedDone || !slices.Equal(r.onStick(), []string{st.Last.StickFile}) {
			t.Fatalf("the backup: %+v, %q, on the stick %q", st.Last, st.Error, r.onStick())
		}
		r.c.sendNotifAction(stickNotifOf(r.c, "1-2"), "eject", "")
		settleSticks(t, r.c)
		if got := r.m.took(); !slices.Equal(got, []string{"syncfs " + r.dir, "umount " + r.dir + " 0"}) || r.stick().state != stickEjected {
			t.Fatalf("Eject after the backup: %q, %+v", got, r.stick())
		}
	})
	t.Run("not read back", func(t *testing.T) {
		r := newStickBackupRig(t, fatSector("KARIO", 0))
		parts, release := holdReadBack(t)
		if st, err := r.askNow(ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass, To: "1-2"}); err != nil || st.To != "KARIO" {
			t.Fatalf("started: %+v, %v", st, err)
		}
		part := looping(t, r.c, parts, "the backup's read-back")
		b, _ := os.ReadFile(part)
		b[len(b)/2] ^= 1
		os.WriteFile(part, b, 0o600)
		close(release)
		st := r.settle()
		want := tr.T("The backup did not read back from “%s” as it was written, so it was deleted. Try again; if it happens again, the storage may be failing.", "KARIO")
		if l := st.Last; l == nil || l.Ended != ui.BackupEndedFailed || l.StickFile != "" || l.Size != 0 || st.Error != want {
			t.Fatalf("not read back: %+v, %q", l, st.Error)
		}
		if names := r.onStick(); len(names) != 0 {
			t.Errorf("left on the stick: %q", names)
		}
		if len(st.Sticks) != 1 || len(st.Sticks[0].Files) != 0 {
			t.Errorf("listed: %+v", st.Sticks)
		}
	})
}

// With a stick plugged in, a backup Settings does not send to it is
// written onto the phone as ever: into the backups directory, nothing on
// the stick or asked of it, the last backup to nowhere else. This held
// before too: the phone's path is as it was.
func TestStickBackupPhoneStill(t *testing.T) {
	r := newStickBackupRig(t, fatSector("KARIO", 0))
	st, err := r.askNow(ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass})
	if err != nil || st.State != ui.BackupWriting || st.To != "" {
		t.Fatalf("started: %+v, %v", st, err)
	}
	file := st.File
	st = r.settle()
	if l := st.Last; l == nil || l.Ended != ui.BackupEndedDone || l.To != "" || l.StickFile != "" || l.File != file || l.Size == 0 || st.Error != "" {
		t.Fatalf("written: %+v, %q", l, st.Error)
	}
	if names := r.backupDirNames(); !slices.Contains(names, file) || len(names) != 2 {
		t.Errorf("on the phone: %q", names)
	}
	if raw, err := os.ReadFile(filepath.Join(r.c.backupDir(), file)); err != nil {
		t.Fatal(err)
	} else if _, _, err := backup.Verify(bytes.NewReader(raw), backupPass); err != nil {
		t.Errorf("the backup on the phone: %v", err)
	}
	if names := r.onStick(); len(names) != 0 {
		t.Errorf("on the stick: %q", names)
	}
	if got := r.m.took(); len(got) != 0 || len(st.Sticks) != 1 || len(st.Sticks[0].Files) != 0 {
		t.Errorf("the stick: asked %q, listed %+v", got, st.Sticks)
	}
}
