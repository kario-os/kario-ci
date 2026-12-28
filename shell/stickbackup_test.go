package shell

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/backup"
	"github.com/kario-os/kario/ui"
)

// stickRig is a phone with a kept backup and the stick 1-2 plugged in,
// allowed and mounted.
type stickRig struct {
	*backupRig
	s      hostSys
	m      *fakeMounter
	toasts *[]string
	// dir is the stick's mount point (its files); file and raw, the kept
	// backup.
	dir, file string
	raw       []byte
}

var stickTime = time.Date(2026, 12, 10, 1, 30, 0, 0, time.UTC)

// smallBackup is a backup of one file under backupPass, made on device.
func smallBackup(t *testing.T, device string) []byte {
	t.Helper()
	data := bytes.Repeat([]byte("kario "), 5000)
	var b bytes.Buffer
	m := backup.Manifest{Created: stickTime.Unix(), Device: device, Kinds: []backup.KindCount{{Kind: backup.KindFiles, Count: 1, Bytes: int64(len(data))}}}
	w, err := backup.Create(&b, backupPass, m, backup.Params{Time: 1, Memory: 8, Threads: 1, Chunk: 4096})
	if err == nil {
		err = w.Add("files/notes.txt", int64(len(data)), stickTime, bytes.NewReader(data))
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// newStickRig: the stick's first sector is first (FAT16 or exFAT), ro its
// write-protect switch; onStick are files on it before it is plugged in,
// by their path from its top, with the time stickTime less their index
// in days.
func newStickRig(t *testing.T, first []byte, ro bool, onStick ...stickFile) *stickRig {
	c, s, m, toasts := stickCore(t)
	c.cfg.StateDir = t.TempDir()
	r := &stickRig{backupRig: &backupRig{t: t, c: c}, s: s, m: m, toasts: toasts,
		dir: filepath.Join(c.usb.host.media, "sda1"), file: "kario-20261210-013000.kbak", raw: smallBackup(t, "Kario T9")}
	r.keep(r.file, r.raw)
	for i, f := range onStick {
		p := filepath.Join(r.dir, f.path)
		os.MkdirAll(filepath.Dir(p), 0o700)
		if f.data == nil {
			os.MkdirAll(p, 0o700)
			continue
		}
		if err := os.WriteFile(p, f.data, 0o600); err != nil {
			t.Fatal(err)
		}
		at := stickTime.AddDate(0, 0, -i)
		os.Chtimes(p, at, at)
	}
	s.plug("1-2", "Stick", 0, 0x80, 100, [][3]uint8{ifStorage}, false)
	s.disk("1-2", "sda", ro, make([]byte, 512), first)
	c.startUSBHost()
	settleSticks(t, c)
	allowStick(t, c)
	if st := r.stick(); st == nil || st.state != stickMounted {
		t.Fatalf("the stick: %+v", st)
	}
	m.took()
	return r
}

// stickFile is a file on a stick (a folder if data is nil).
type stickFile struct {
	path string
	data []byte
}

func (r *stickRig) stick() *usbStick { return r.c.usb.host.devs["1-2"].stick }

// keep puts a backup on the phone, with the time stickTime.
func (r *stickRig) keep(name string, raw []byte) {
	r.t.Helper()
	p := filepath.Join(r.c.backupDir(), name)
	os.MkdirAll(filepath.Dir(p), 0o700)
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		r.t.Fatal(err)
	}
	os.Chtimes(p, stickTime, stickTime)
}

// copy asks for backup.copy as Settings does: it answers at once, the
// copy going on.
func (r *stickRig) copy(args ui.BackupArgs) (ui.BackupState, error) {
	r.t.Helper()
	raw, _ := json.Marshal(args)
	var st ui.BackupState
	var err error
	answered := false
	r.c.dispatchBackup(ui.Msg{Cap: ui.CapBackupCopy, Args: raw}, func(v any, e error) {
		st, _ = v.(ui.BackupState)
		err, answered = e, true
	})
	if !answered {
		r.t.Fatal("backup.copy did not answer at once")
	}
	return st, err
}

// onStick are the names in the stick's KarioBackups folder.
func (r *stickRig) onStick() []string {
	ents, _ := os.ReadDir(filepath.Join(r.dir, stickBackups))
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

func (r *stickRig) lastToast() string {
	if len(*r.toasts) == 0 {
		return ""
	}
	return (*r.toasts)[len(*r.toasts)-1]
}

// holdReadBack makes each copy to a stick send its part's path on parts
// once written, and wait for release before it reads it back.
func holdReadBack(t *testing.T) (parts chan string, release chan struct{}) {
	parts, release = make(chan string, 8), make(chan struct{})
	old := backupWritten
	t.Cleanup(func() { backupWritten = old })
	backupWritten = func(part string) {
		parts <- part
		<-release
	}
	return parts, release
}

func waitPart(t *testing.T, parts chan string) string {
	t.Helper()
	select {
	case p := <-parts:
		return p
	case <-time.After(raceScale * 10 * time.Second):
		t.Fatal("the copy never got to its read-back")
	}
	return ""
}

func stickNames(files []ui.BackupFile) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Name)
	}
	return out
}

// A kept backup copied to a stick lands in its KarioBackups folder under
// its own name (what FAT refuses in a name made "_"), with its time, byte
// for byte, and only once it read back from the stick as written: written
// whole as a part first, read back (the progress starting again, checking),
// renamed. No part is left, the stick's backups and free space are read
// again (its notification too), and the last copy is the one to it.
// Copied again it takes "name (2).kbak", as a computer's copy does on the
// phone. Before, the phone had no backup.copy.
func TestStickBackupCopiedOut(t *testing.T) {
	r := newStickRig(t, fatSector("KARIO", 0), false)
	r.keep("from:pc.kbak", r.raw)
	parts, release := holdReadBack(t)
	st, err := r.copy(ui.BackupArgs{File: r.file, To: "1-2"})
	if err != nil || st.State != ui.BackupCopying || st.To != "KARIO" || st.From != "" || st.File != r.file || st.Total != int64(len(r.raw)) {
		t.Fatalf("started: %+v, %v", st, err)
	}
	part := waitPart(t, parts)
	if want := filepath.Join(r.dir, stickBackups, r.file+backupPart); part != want {
		t.Fatalf("part %s, want %s", part, want)
	}
	if b, _ := os.ReadFile(part); !bytes.Equal(b, r.raw) {
		t.Fatalf("the part holds %d bytes before its read-back, want the backup's %d", len(b), len(r.raw))
	}
	if st := r.c.backupState(); st.State != ui.BackupCopying || !st.Checking || st.Done != 0 || st.Total != int64(len(r.raw)) {
		t.Fatalf("reading back: %+v", st)
	}
	r.m.room(2<<20, 4<<20)
	close(release)
	st = r.settle()
	l := st.Last
	if l == nil || !l.Copy || l.Ended != ui.BackupEndedDone || l.To != "KARIO" || l.StickFile != r.file || l.File != r.file || l.Size != int64(len(r.raw)) || l.From != "" || st.Error != "" {
		t.Fatalf("copied: %+v, %q", l, st.Error)
	}
	got := filepath.Join(r.dir, stickBackups, r.file)
	if b, _ := os.ReadFile(got); !bytes.Equal(b, r.raw) {
		t.Fatal("the copy on the stick is not the backup")
	}
	if info, err := os.Stat(got); err != nil || !info.ModTime().Equal(stickTime) {
		t.Errorf("the copy's time: %v, %v", info, err)
	}
	if names := r.onStick(); !slices.Equal(names, []string{r.file}) {
		t.Errorf("on the stick: %q", names)
	}
	if len(st.Sticks) != 1 || st.Sticks[0].ID != "1-2" || st.Sticks[0].Label != "KARIO" || st.Sticks[0].Free != 2<<20 || st.Sticks[0].ReadOnly ||
		!slices.Equal(stickNames(st.Sticks[0].Files), []string{r.file}) || st.Sticks[0].Files[0].Size != int64(len(r.raw)) || st.Sticks[0].Files[0].At != stickTime.Unix() {
		t.Errorf("the stick listed again: %+v", st.Sticks)
	}
	if n := stickNotifOf(r.c, "1-2"); n == nil || n.n.Body != tr.T("%s free of %s. Eject it before pulling it out.", "2.0 MB", "4.0 MB") {
		t.Errorf("the stick's notification: %+v", n)
	}
	if !slices.Equal(stickNames(st.Files), []string{r.file, "from:pc.kbak"}) {
		t.Errorf("the phone's backups: %q", stickNames(st.Files))
	}

	for _, tc := range []struct{ file, want string }{
		{r.file, "kario-20261210-013000 (2).kbak"},
		{r.file, "kario-20261210-013000 (3).kbak"},
		{"from:pc.kbak", "from_pc.kbak"},
	} {
		if _, err := r.copy(ui.BackupArgs{File: tc.file, To: "1-2"}); err != nil {
			t.Fatal(err)
		}
		waitPart(t, parts)
		st = r.settle()
		if l := st.Last; l == nil || l.Ended != ui.BackupEndedDone || l.StickFile != tc.want || l.File != tc.file {
			t.Fatalf("%s copied again: %+v, %q", tc.file, l, st.Error)
		}
		if b, _ := os.ReadFile(filepath.Join(r.dir, stickBackups, tc.want)); !bytes.Equal(b, r.raw) {
			t.Fatalf("%s is not the backup", tc.want)
		}
	}
	if names := r.onStick(); len(names) != 4 || slices.ContainsFunc(names, func(n string) bool { return strings.HasSuffix(n, backupPart) }) {
		t.Errorf("on the stick: %q", names)
	}
}

// A copy that does not read back from the stick as it was written (one
// byte changed, or cut short) is deleted, part and all, and the phone says
// so; nothing is listed on the stick. Before, nothing read a copy back.
func TestStickBackupReadBackFails(t *testing.T) {
	for _, tc := range []struct {
		name  string
		spoil func([]byte) []byte
	}{
		{"changed", func(b []byte) []byte { b[len(b)/2] ^= 1; return b }},
		{"cut short", func(b []byte) []byte { return b[:len(b)-1] }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newStickRig(t, fatSector("KARIO", 0), false)
			parts, release := holdReadBack(t)
			if _, err := r.copy(ui.BackupArgs{File: r.file, To: "1-2"}); err != nil {
				t.Fatal(err)
			}
			part := waitPart(t, parts)
			b, _ := os.ReadFile(part)
			os.WriteFile(part, tc.spoil(b), 0o600)
			close(release)
			st := r.settle()
			want := tr.T("The copy on “%s” did not read back as it was written, so it was deleted. Try again; if it happens again, the storage may be failing.", "KARIO")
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
}

// A copy the stick cannot take is refused before anything is written to
// it: a FAT32 stick holds no file over 4 GB - 1 (the phone says to use
// exFAT or the cable rather than splitting the backup; exFAT has no such
// limit), a write-protected one nothing, and one with less free than the
// backup and 1 MB says how much it has. Nor does a copy start while
// another run is under way, or to a stick no longer mounted. Before, the
// phone had no backup.copy.
func TestStickBackupRefused(t *testing.T) {
	sparse := func(r *stickRig, name string, size int64) {
		r.keep(name, nil)
		if err := os.Truncate(filepath.Join(r.c.backupDir(), name), size); err != nil {
			t.Fatal(err)
		}
	}
	r := newStickRig(t, fatSector("KARIO", 0), false)
	sparse(r, "big.kbak", fatMaxFile+1)
	sparse(r, "edge.kbak", fatMaxFile)
	st, err := r.copy(ui.BackupArgs{File: "big.kbak", To: "1-2"})
	if want := tr.T("“%s” is formatted as FAT32, which holds no file over 4 GB, and this backup is %s. Hand it to a computer over the cable, or use storage formatted as exFAT.", "KARIO", sizeText(fatMaxFile+1)); err == nil || err.Error() != want || st.State != ui.BackupIdle {
		t.Fatalf("over FAT32's limit: %+v, %v", st, err)
	}
	roomErr := func(label string, free, size uint64) string {
		return tr.T("“%s” has %s free; the backup needs %s. Free some space on it, or use other storage.", label, sizeText(free), sizeText(size+stickSlack))
	}
	need := uint64(len(r.raw)) + stickSlack
	r.m.room(need-1, 4<<20)
	if _, err := r.copy(ui.BackupArgs{File: r.file, To: "1-2"}); err != nil {
		t.Fatal(err)
	}
	if st := r.settle(); st.Last == nil || st.Last.Ended != ui.BackupEndedFailed || st.Error != roomErr("KARIO", need-1, uint64(len(r.raw))) {
		t.Fatalf("no room: %+v, %q", st.Last, st.Error)
	}
	if _, err := os.Stat(filepath.Join(r.dir, stickBackups)); err == nil {
		t.Error("a refused copy wrote to the stick")
	}
	r.m.room(3<<20, 4<<20)
	if _, err := r.copy(ui.BackupArgs{File: "edge.kbak", To: "1-2"}); err != nil {
		t.Fatalf("at FAT32's limit: %v", err)
	}
	if st := r.settle(); st.Last == nil || st.Last.Ended != ui.BackupEndedFailed || st.Error != roomErr("KARIO", 3<<20, fatMaxFile) {
		t.Fatalf("at FAT32's limit, 3 MB free: %+v, %q", st.Last, st.Error)
	}
	r.m.room(need, 4<<20)
	if _, err := r.copy(ui.BackupArgs{File: r.file, To: "1-2"}); err != nil {
		t.Fatal(err)
	}
	if st := r.settle(); st.Last == nil || st.Last.Ended != ui.BackupEndedDone {
		t.Fatalf("just room: %+v, %q", st.Last, st.Error)
	}

	parts, release := holdReadBack(t)
	if _, err := r.copy(ui.BackupArgs{File: r.file, To: "1-2"}); err != nil {
		t.Fatal(err)
	}
	waitPart(t, parts)
	for _, tc := range []struct {
		name string
		args ui.BackupArgs
	}{{"to", ui.BackupArgs{File: r.file, To: "1-2"}}, {"from", ui.BackupArgs{File: r.file, From: "1-2"}}} {
		if _, err := r.copy(tc.args); err == nil || err.Error() != tr.T("A backup or a restore is under way already") {
			t.Errorf("a copy %s while one runs: %v", tc.name, err)
		}
	}
	if err := r.c.backupStart(backupPass); err == nil {
		t.Error("a backup started while a copy runs")
	}
	close(release)
	r.settle()
	for _, tc := range []struct {
		args ui.BackupArgs
		want string
	}{
		{ui.BackupArgs{File: r.file, To: "1-9"}, tr.T("The USB storage is not plugged in any more")},
		{ui.BackupArgs{File: r.file}, tr.T("No such backup")},
		{ui.BackupArgs{File: r.file, To: "1-2", From: "1-2"}, tr.T("No such backup")},
		{ui.BackupArgs{File: "none.kbak", To: "1-2"}, tr.T("No such backup")},
		{ui.BackupArgs{File: "../" + r.file, To: "1-2"}, tr.T("No such backup")},
	} {
		if st, err := r.copy(tc.args); err == nil || err.Error() != tc.want || st.State != ui.BackupIdle {
			t.Errorf("%+v: %v", tc.args, err)
		}
	}

	ex := newStickRig(t, exfatSector(), false)
	sparse(ex, "big.kbak", fatMaxFile+1)
	if _, err := ex.copy(ui.BackupArgs{File: "big.kbak", To: "1-2"}); err != nil {
		t.Fatalf("exFAT: %v", err)
	}
	if st := ex.settle(); st.Error != roomErr(ex.stick().label, 3<<20, fatMaxFile+1) {
		t.Fatalf("exFAT, 3 MB free: %+v, %q", st.Last, st.Error)
	}

	ro := newStickRig(t, fatSector("KARIO", 0), true)
	if _, err := ro.copy(ui.BackupArgs{File: ro.file, To: "1-2"}); err == nil || err.Error() != tr.T("“%s” is write-protected: the phone opens its files but cannot change them.", "KARIO") {
		t.Errorf("write-protected: %v", err)
	}
	if st := ro.c.backupState(); len(st.Sticks) != 1 || !st.Sticks[0].ReadOnly {
		t.Errorf("write-protected: %+v", st.Sticks)
	}
}

// Eject while a copy to or from the stick runs is refused: the stick
// stays mounted (nothing is synced or unmounted, its notification stays)
// and the phone says why and how to stop the copy; once the copy is done,
// Eject works. Before, Eject unmounted a stick a copy was using.
func TestStickBackupEjectDuringCopy(t *testing.T) {
	refused := tr.T("“%s” is in use: a backup is being copied. Eject it once the copy is done, or stop the copy in Settings.", "KARIO")
	eject := func(r *stickRig) {
		r.t.Helper()
		r.c.sendNotifAction(stickNotifOf(r.c, "1-2"), "eject", "")
		if got := r.m.took(); len(got) != 0 || r.stick().state != stickMounted || stickNotifOf(r.c, "1-2") == nil || r.lastToast() != refused {
			r.t.Fatalf("Eject during the copy: %q, %+v, toast %q", got, r.stick(), r.lastToast())
		}
	}
	ejected := func(r *stickRig) {
		r.t.Helper()
		r.c.sendNotifAction(stickNotifOf(r.c, "1-2"), "eject", "")
		settleSticks(r.t, r.c)
		if got := r.m.took(); !slices.Equal(got, []string{"syncfs " + r.dir, "umount " + r.dir + " 0"}) || r.stick().state != stickEjected {
			r.t.Fatalf("Eject after the copy: %q, %+v", got, r.stick())
		}
	}

	t.Run("to the stick", func(t *testing.T) {
		r := newStickRig(t, fatSector("KARIO", 0), false)
		parts, release := holdReadBack(t)
		if _, err := r.copy(ui.BackupArgs{File: r.file, To: "1-2"}); err != nil {
			t.Fatal(err)
		}
		waitPart(t, parts)
		eject(r)
		close(release)
		if st := r.settle(); st.Last == nil || st.Last.Ended != ui.BackupEndedDone {
			t.Fatalf("the copy: %+v, %q", st.Last, st.Error)
		}
		if !slices.Equal(r.onStick(), []string{r.file}) {
			t.Errorf("on the stick: %q", r.onStick())
		}
		ejected(r)
	})
	t.Run("from the stick", func(t *testing.T) {
		r := newStickRig(t, fatSector("KARIO", 0), false, stickFile{stickBackups + "/old.kbak", smallBackup(t, "Kario Flip")})
		if _, err := r.copy(ui.BackupArgs{File: "old.kbak", From: "1-2"}); err != nil {
			t.Fatal(err)
		}
		eject(r)
		if st := r.settle(); st.Last == nil || st.Last.Ended != ui.BackupEndedDone || st.Last.File != "old.kbak" {
			t.Fatalf("the copy: %+v, %q", st.Last, st.Error)
		}
		ejected(r)
	})
}

// A stick pulled out during a copy stops it: nothing is kept on either
// side (the part on the stick, or the one coming in on the phone, goes),
// the copy failed saying the stick was pulled out, and the stick is
// unmounted lazily once the copy's job let go of it. Stopped in Settings,
// a copy ends the same way, stopped. Before, there was no copy to stop.
func TestStickBackupPulledOrStopped(t *testing.T) {
	pulled := tr.T("“%s” was pulled out during the copy, so nothing was kept. Plug it in again and copy once more.", "KARIO")
	pull := func(r *stickRig) {
		r.s.unplug("1-2")
		r.s.noDisks()
		r.c.checkUSBHost()
	}
	stop := func(r *stickRig) { r.call(ui.CapBackupStop, ui.BackupArgs{}) }
	for _, tc := range []struct {
		name  string
		end   func(*stickRig)
		ended string
		err   string
	}{
		{"pulled out", pull, ui.BackupEndedFailed, pulled},
		{"stopped", stop, ui.BackupEndedStopped, ""},
	} {
		t.Run(tc.name+" copying to the stick", func(t *testing.T) {
			r := newStickRig(t, fatSector("KARIO", 0), false)
			parts, release := holdReadBack(t)
			if _, err := r.copy(ui.BackupArgs{File: r.file, To: "1-2"}); err != nil {
				t.Fatal(err)
			}
			waitPart(t, parts)
			tc.end(r)
			close(release)
			st := r.settle()
			settleSticks(t, r.c)
			if l := st.Last; l == nil || l.Ended != tc.ended || l.To != "KARIO" || l.StickFile != "" || st.Error != tc.err {
				t.Fatalf("%+v, %q", l, st.Error)
			}
			if names := r.onStick(); len(names) != 0 {
				t.Errorf("left on the stick: %q", names)
			}
			if tc.ended == ui.BackupEndedFailed {
				if got := r.m.took(); !slices.Equal(got, []string{fmt.Sprintf("umount %s %d", r.dir, unix.MNT_DETACH)}) || len(st.Sticks) != 0 {
					t.Errorf("pulled out: %q, listed %+v", got, st.Sticks)
				}
			}
		})
		t.Run(tc.name+" copying from the stick", func(t *testing.T) {
			r := newStickRig(t, fatSector("KARIO", 0), false, stickFile{stickBackups + "/old.kbak", smallBackup(t, "Kario Flip")})
			if _, err := r.copy(ui.BackupArgs{File: "old.kbak", From: "1-2"}); err != nil {
				t.Fatal(err)
			}
			tc.end(r)
			st := r.settle()
			settleSticks(t, r.c)
			if l := st.Last; l == nil || l.Ended != tc.ended || l.From != "KARIO" || l.StickFile != "old.kbak" || l.File != "old.kbak" || st.Error != tc.err {
				t.Fatalf("%+v, %q", l, st.Error)
			}
			if names := r.backupDirNames(); !slices.Equal(names, []string{r.file}) {
				t.Errorf("on the phone: %q", names)
			}
		})
	}
}

// The backups in a stick's KarioBackups folder are listed for Settings
// once it is mounted, newest first: each .kbak (in any case, none hidden,
// no folder) with its header checked as a computer's copy is. One no
// passphrase could open, or that the phone could not keep under its name,
// says why and is not restored; nothing else is listed, and a part a copy
// cut short goes. Restored, a backup is first copied onto the phone as a
// computer's copy comes in, under a free name, and opens with its
// passphrase there; one the phone has no room for is refused at once.
// Before, Settings listed only the phone's backups.
func TestStickBackupRestoreList(t *testing.T) {
	flip := smallBackup(t, "Kario Flip")
	later := slices.Clone(flip)
	later[len(backup.Magic)]++
	long := strings.Repeat("a", maxFileName) + ".kbak"
	k := func(name string) string { return stickBackups + "/" + name }
	r := newStickRig(t, fatSector("KARIO", 0), false,
		stickFile{k("NEW.KBAK"), flip},
		stickFile{k("old.kbak"), flip},
		stickFile{k("text.kbak"), []byte("hello")},
		stickFile{k("later.kbak"), later},
		stickFile{k("cut.kbak"), flip[:30]},
		stickFile{k(long), flip},
		stickFile{k("notes.txt"), []byte("x")},
		stickFile{k(".hidden.kbak"), flip},
		stickFile{k("stale.kbak.part"), flip[:100]},
		stickFile{k("folder.kbak"), nil},
		stickFile{"top.kbak", flip},
	)
	st := r.c.backupState()
	if !st.USBStorage || len(st.Sticks) != 1 {
		t.Fatalf("sticks: %+v", st)
	}
	want := []ui.BackupFile{
		{Name: "NEW.KBAK", Size: int64(len(flip)), At: stickTime.Unix()},
		{Name: "old.kbak", Size: int64(len(flip)), At: stickTime.AddDate(0, 0, -1).Unix()},
		{Name: "text.kbak", Size: 5, At: stickTime.AddDate(0, 0, -2).Unix(), Error: tr.T("This file is not a Kario backup")},
		{Name: "later.kbak", Size: int64(len(flip)), At: stickTime.AddDate(0, 0, -3).Unix(), Error: tr.T("The backup is of a later version of Kario")},
		{Name: "cut.kbak", Size: 30, At: stickTime.AddDate(0, 0, -4).Unix(), Error: tr.T("The backup is damaged")},
		{Name: long, Size: int64(len(flip)), At: stickTime.AddDate(0, 0, -5).Unix(), Error: tr.T("Its name is too long for the phone: shorten it on a computer")},
	}
	if got := st.Sticks[0].Files; !slices.Equal(got, want) {
		t.Fatalf("listed:\n%+v\nwant\n%+v", got, want)
	}
	if _, err := os.Stat(filepath.Join(r.dir, k("stale.kbak.part"))); err == nil {
		t.Error("the part a copy cut short stayed")
	}

	for _, tc := range []struct{ file, want string }{
		{"text.kbak", tr.T("This file is not a Kario backup")},
		{"cut.kbak", tr.T("The backup is damaged")},
		{long, tr.T("Its name is too long for the phone: shorten it on a computer")},
		{"notes.txt", tr.T("No such backup")},
		{"top.kbak", tr.T("No such backup")},
		{"../top.kbak", tr.T("No such backup")},
	} {
		if st, err := r.copy(ui.BackupArgs{File: tc.file, From: "1-2"}); err == nil || err.Error() != tc.want || st.State != ui.BackupIdle {
			t.Errorf("restoring %s: %v", tc.file, err)
		}
	}
	r.c.SimulateStorage(1<<20, 32<<30)
	if _, err := r.copy(ui.BackupArgs{File: "NEW.KBAK", From: "1-2"}); err == nil || !strings.Contains(err.Error(), sizeText(1<<20)) {
		t.Errorf("no room on the phone: %v", err)
	}
	r.c.SimulateStorage(0, 0)

	st, err := r.copy(ui.BackupArgs{File: "NEW.KBAK", From: "1-2"})
	if err != nil || st.State != ui.BackupCopying || st.From != "KARIO" || st.To != "" || st.File != "NEW.KBAK" || st.Total != int64(len(flip)) {
		t.Fatalf("restoring: %+v, %v", st, err)
	}
	for _, name := range []string{"NEW.kbak", "NEW (2).kbak"} {
		if name != "NEW.kbak" {
			if _, err := r.copy(ui.BackupArgs{File: "NEW.KBAK", From: "1-2"}); err != nil {
				t.Fatal(err)
			}
		}
		st = r.settle()
		if l := st.Last; l == nil || l.Ended != ui.BackupEndedDone || l.From != "KARIO" || l.StickFile != "NEW.KBAK" || l.File != name || l.Size != int64(len(flip)) {
			t.Fatalf("copied in: %+v, %q", l, st.Error)
		}
		if b, _ := os.ReadFile(filepath.Join(r.c.backupDir(), name)); !bytes.Equal(b, flip) {
			t.Fatalf("%s on the phone is not the stick's backup", name)
		}
	}
	if names := r.backupDirNames(); !slices.Equal(names, []string{"NEW (2).kbak", "NEW.kbak", r.file}) {
		t.Errorf("on the phone: %q", names)
	}
	if got := r.c.backupState().Sticks[0].Files; !slices.Equal(got, want) {
		t.Errorf("the stick changed: %+v", got)
	}
	st, err = r.call(ui.CapBackupOpen, ui.BackupArgs{File: "NEW (2).kbak", Passphrase: backupPass})
	if err != nil || st.Info == nil || st.Info.Device != "Kario Flip" {
		t.Fatalf("opened: %+v, %v", st.Info, err)
	}
}
