package shell

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/usbshare"
	"github.com/kario-os/kario/usbshare/mtp"
)

// written backs the rig's phone up and gives the backup's name and bytes.
func (r *backupRig) written() (string, []byte) {
	r.t.Helper()
	if _, err := r.call(ui.CapBackupStart, ui.BackupArgs{Passphrase: backupPass}); err != nil {
		r.t.Fatal(err)
	}
	st := r.settle()
	if st.Last == nil || st.Last.Ended != ui.BackupEndedDone {
		r.t.Fatalf("not written: %+v %+v", st, st.Last)
	}
	raw, err := os.ReadFile(filepath.Join(r.c.backupDir(), st.Last.File))
	if err != nil {
		r.t.Fatal(err)
	}
	return st.Last.File, raw
}

// The computer on the cable sees the kept backups as the folder Backups:
// it copies one off as it is, and one it copies in is kept under a free
// name with the extension Settings lists, and opens there. A file that is
// no backup, a name Settings would not list, a copy cut short and one
// past the room the system keeps are refused and leave nothing behind; a
// copy still coming in is not taken for a power cut's part.
func TestUSBBackupsFolder(t *testing.T) {
	r := newBackupRig(t, false)
	r.fill()
	file, raw := r.written()
	lib := usbLibrary{r.c}
	var f usbshare.Folder
	for _, x := range lib.Folders() {
		if x.ID == usbBackups {
			f = x
		}
	}
	if f.Name != "Backups" || f.Path != "Backups" || !f.Writable || !slices.Equal(f.Accepts, []string{".kbak"}) || f.MaxBytes <= 4<<30 || f.Nested || f.Thumbs {
		t.Fatalf("the folder %+v", f)
	}
	var items []usbshare.Item
	_ = r.run(func() error { items = lib.List(usbBackups); return nil })
	if len(items) != 1 || items[0].Name != file || items[0].Size != int64(len(raw)) {
		t.Fatalf("listed %+v", items)
	}
	rc, it, err := lib.Open(usbBackups, file)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || !bytes.Equal(got, raw) || it.Name != file || it.Size != int64(len(raw)) {
		t.Fatalf("copied off: %d bytes of %d, %+v, %v", len(got), len(raw), it, err)
	}
	for _, bad := range []string{"none.kbak", "../" + file, "x.txt"} {
		if rc, _, err := lib.Open(usbBackups, bad); err == nil {
			rc.Close()
			t.Errorf("opened %q", bad)
		}
	}

	save := func(name string, body io.Reader) (string, error) {
		var got string
		err := r.run(func() (err error) {
			got, err = lib.Save(usbBackups, name, body)
			return err
		})
		return got, err
	}
	stem := strings.TrimSuffix(file, ".kbak")
	kept := []string{file}
	for _, c := range []struct{ name, want string }{
		{"from-pc.kbak", "from-pc.kbak"},
		{"from-pc.KBAK", "from-pc (2).kbak"},
		{file, stem + " (2).kbak"},
	} {
		got, err := save(c.name, bytes.NewReader(raw))
		if err != nil || got != c.want {
			t.Fatalf("copied in %q: %q, %v; want %q", c.name, got, err, c.want)
		}
		kept = append(kept, got)
	}
	r.c.bk.run = &backupRun{file: "kario-next.kbak"}
	if got, err := save("kario-next.kbak", bytes.NewReader(raw)); err != nil || got != "kario-next (2).kbak" {
		t.Fatalf("named as the backup being written: %q, %v", got, err)
	}
	r.c.bk.run = nil
	kept = append(kept, "kario-next (2).kbak")
	slices.Sort(kept)
	st, _ := r.call(ui.CapBackupState, ui.BackupArgs{})
	var listed []string
	for _, f := range st.Files {
		listed = append(listed, f.Name)
	}
	slices.Sort(listed)
	if !slices.Equal(listed, kept) {
		t.Fatalf("Settings lists %q, want %q", listed, kept)
	}
	st, err = r.call(ui.CapBackupOpen, ui.BackupArgs{File: "from-pc (2).kbak", Passphrase: backupPass})
	if err != nil || st.Info == nil || st.Info.Device != "Kario (test)" {
		t.Fatalf("a backup copied in opens: %+v %v", st.Info, err)
	}

	cut := errors.New("the cable came out")
	notKbak := tr.T("Backups takes Kario backups (.kbak)")
	later := append([]byte(nil), raw...)
	later[len("KARIOBAK")] = 2
	for _, c := range []struct {
		name string
		body io.Reader
		want string
	}{
		{"notes.txt", bytes.NewReader(raw), notKbak},
		{".hidden.kbak", bytes.NewReader(raw), notKbak},
		{".kbak", bytes.NewReader(raw), notKbak},
		{strings.Repeat("x", 60) + ".kbak", bytes.NewReader(raw), notKbak},
		{"text.kbak", strings.NewReader("BEGIN:VCARD\r\nVERSION:3.0\r\n" + strings.Repeat("x", 100)), tr.T("This file is not a Kario backup")},
		{"empty.kbak", strings.NewReader(""), tr.T("This file is not a Kario backup")},
		{"later.kbak", bytes.NewReader(later), tr.T("The backup is of a later version of Kario")},
		{"header.kbak", bytes.NewReader(raw[:20]), tr.T("The backup is damaged")},
		{"cut.kbak", io.MultiReader(bytes.NewReader(raw[:len(raw)/2]), iotest.ErrReader(cut)), cut.Error()},
	} {
		if got, err := save(c.name, c.body); err == nil || err.Error() != c.want {
			t.Errorf("copied in %q: %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	r.c.storage.simFree, r.c.storage.simTotal = 1<<20, 32<<30
	noRoom, _, _ := strings.Cut(tr.T("Not enough storage: %s free, about %s needed. Free some space and try again.", "\x00", "\x00"), "\x00")
	if _, err := save("room.kbak", bytes.NewReader(raw)); err == nil || !strings.HasPrefix(err.Error(), noRoom) {
		t.Errorf("past the room the system keeps: %v", err)
	}
	r.c.storage.simFree, r.c.storage.simTotal = 0, 0
	names := r.backupDirNames()
	slices.Sort(names)
	if !slices.Equal(names, kept) {
		t.Fatalf("after the refusals the backups directory holds %q", names)
	}

	pr, pw := io.Pipe()
	half, more := make(chan error, 1), make(chan struct{})
	go func() {
		_, err := pw.Write(raw[:len(raw)/2])
		half <- err
		<-more
		_, err = pw.Write(raw[len(raw)/2:])
		pw.CloseWithError(err)
	}()
	type saved struct {
		name string
		err  error
	}
	done := make(chan saved, 1)
	go func() {
		name, err := lib.Save(usbBackups, "slow.kbak", pr)
		done <- saved{name, err}
	}()
	deadline := time.After(raceScale * 30 * time.Second)
	for waiting := true; waiting; {
		select {
		case err := <-half:
			if err != nil {
				t.Fatal(err)
			}
			waiting = false
		case f := <-r.c.ev:
			f()
		case <-deadline:
			t.Fatal("the copy did not start")
		}
	}
	r.c.backupFiles()
	incoming := func(n string) bool {
		return strings.HasPrefix(n, backupIncoming) && strings.HasSuffix(n, backupExt+backupPart)
	}
	if names := r.backupDirNames(); !slices.ContainsFunc(names, incoming) {
		t.Fatalf("a listing while a copy comes in: %q", names)
	}
	close(more)
	var s saved
	for waiting := true; waiting; {
		select {
		case s = <-done:
			waiting = false
		case f := <-r.c.ev:
			f()
		case <-deadline:
			t.Fatal("the copy did not end")
		}
	}
	if s.err != nil || s.name != "slow.kbak" {
		t.Fatalf("the slow copy: %q, %v", s.name, s.err)
	}
	if st, _ := r.call(ui.CapBackupState, ui.BackupArgs{}); len(st.Files) != len(kept)+1 || slices.ContainsFunc(r.backupDirNames(), func(n string) bool { return strings.HasSuffix(n, backupPart) }) {
		t.Fatalf("after the slow copy: %+v %q", st.Files, r.backupDirNames())
	}
}

// What the computer copies into Videos, Music, Photos or Files ends, as in
// Backups, before it takes the room the system keeps for its own state:
// refused with why, nothing kept. Before, a computer's videos or albums
// filled the data partition to its last block (the Shell writes as root).
func TestUSBCopiesKeepTheRoom(t *testing.T) {
	c := loopCore(t, t.TempDir())
	var lib usbshare.Library = usbLibrary{c}
	var media, files int
	_ = c.onLoop(func() error {
		media, files = len(c.media.items), len(c.files.Items)
		c.SimulateStorage(1<<20, 32<<30)
		return nil
	})
	noRoom, _, _ := strings.Cut(tr.T("Not enough storage: %s free, about %s needed. Free some space and try again.", "\x00", "\x00"), "\x00")
	photo := string(testPNG(t, 32, 24))
	for _, s := range []struct{ folder, name, body string }{
		{"videos", "Holiday.webm", "from the computer"}, {"music", "Album/01.flac", "from the computer"},
		{"photos", "Beach.png", photo}, {"files", "notes.txt", "from the computer"},
	} {
		if got, err := lib.Save(s.folder, s.name, strings.NewReader(s.body)); err == nil || !strings.HasPrefix(err.Error(), noRoom) {
			t.Errorf("%s: saved %q, %v", s.folder, got, err)
		}
	}
	var dir string
	_ = c.onLoop(func() error {
		if len(c.media.items) != media || len(c.files.Items) != files {
			t.Errorf("kept with no room: %d items in the library (were %d), %d files (were %d)", len(c.media.items), media, len(c.files.Items), files)
		}
		dir = c.media.dir
		return nil
	})
	if left, _ := filepath.Glob(filepath.Join(dir, libraryCopy)); len(left) != 0 {
		t.Errorf("left %q", left)
	}
	_ = filepath.WalkDir(c.music().dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			t.Errorf("music kept with no room: %s", p)
		}
		return nil
	})

	_ = c.onLoop(func() error { c.SimulateStorage(0, 0); return nil })
	if got, err := lib.Save("files", "notes.txt", strings.NewReader("from the computer")); err != nil || got != "notes.txt" {
		t.Fatalf("with room: %q, %v", got, err)
	}
	if _, err := lib.Save("photos", "Beach.png", strings.NewReader(photo)); err != nil {
		t.Fatalf("a photo with room: %v", err)
	}
}

// Over file transfer (MTP) the computer shows Backups beside the other
// storages, copies a kept backup off byte for byte and one onto the
// phone, which Settings then lists; it may neither copy in a file that
// is no backup nor delete one.
func TestBackupsOverMTP(t *testing.T) {
	r := newBackupRig(t, false)
	r.fill()
	file, raw := r.written()
	dev, host, err := mtp.MemSim(mtp.Packet)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- mtp.NewResponder(mtp.Config{Lib: usbLibrary{r.c}, Log: t.Logf}).Serve(dev) }()
	pc := mtp.NewInitiator(host)
	defer func() {
		pc.Close()
		select {
		case <-served:
		case <-time.After(5 * time.Second):
			t.Error("the responder outlived the cable")
		}
	}()
	err = r.run(func() error {
		if err := pc.OpenSession(); err != nil {
			return err
		}
		if err := mtpStep(pc, strings.Fields("storages Photos Videos Music Files Backups")); err != nil {
			return err
		}
		at, err := pc.Find("/Backups/" + file)
		if err != nil {
			return err
		}
		var b bytes.Buffer
		if err := pc.Get(at.Handle, &b); err != nil {
			return err
		}
		if !bytes.Equal(b.Bytes(), raw) {
			return errors.New("the backup copied off is not the one kept")
		}
		if err := mtpPut(pc, "/Backups/from-pc.kbak", raw); err != nil {
			return err
		}
		if err := mtpRefused(pc, "put", "/Backups/notes.kbak", "not a backup"); err != nil {
			return err
		}
		return mtpRefused(pc, "delete", "/Backups/"+file, "")
	})
	if err != nil {
		t.Fatal(err)
	}
	st, _ := r.call(ui.CapBackupState, ui.BackupArgs{})
	if len(st.Files) != 2 || !slices.ContainsFunc(st.Files, func(f ui.BackupFile) bool { return f.Name == "from-pc.kbak" && f.Size == int64(len(raw)) }) {
		t.Fatalf("Settings lists %+v", st.Files)
	}
}
