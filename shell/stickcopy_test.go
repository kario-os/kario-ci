package shell

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/hal/usbhost"
	"github.com/kario-os/kario/ui"
)

// savedStick is a Core with the FAT stick KARIO mounted (write-protected
// with ro), Files and the media library empty, the app Cal and what its
// file.save or file.pick got.
type savedStick struct {
	t       *testing.T
	c       *Core
	s       hostSys
	m       *fakeMounter
	toasts  *[]string
	dir     string
	a       *App
	got     any
	err     error
	replies int
}

func stickSaveCore(t *testing.T, ro bool) *savedStick {
	c, s, m, toasts := stickCore(t)
	s.plug("1-2", "Stick", 0, 0x80, 100, [][3]uint8{ifStorage}, false)
	s.disk("1-2", "sda", ro, make([]byte, 512), fatSector("KARIO", 0))
	c.startUSBHost()
	settleSticks(t, c)
	allowStick(t, c)
	m.took()
	root := t.TempDir()
	c.files = openFiles(filepath.Join(root, "files"), t.Logf)
	c.media = &mediaStore{dir: filepath.Join(root, "media")}
	os.MkdirAll(c.media.dir, 0o700)
	return &savedStick{t: t, c: c, s: s, m: m, toasts: toasts, dir: filepath.Join(c.usb.host.media, "sda1"), a: &App{M: &Manifest{ID: "com.test.cal", Name: "Cal"}}}
}

func (r *savedStick) answer(v any, err error) { r.got, r.err = v, err; r.replies++ }

// save is the app's file.save of name with data.
func (r *savedStick) save(name, data string) {
	r.replies = 0
	r.c.saveFile(r.a, "", ui.FileArgs{Name: name, Data: base64.StdEncoding.EncodeToString([]byte(data))}, r.answer)
}

// key presses k and lets the sticks' jobs end.
func (r *savedStick) key(k string) {
	r.c.Key(Named(k))
	settleSticks(r.t, r.c)
}

// menu is the menu on top, its title and its rows.
func (r *savedStick) menu() (string, []string) {
	r.t.Helper()
	m, ok := overlayOf[*menuOverlay](r.c)
	if !ok {
		r.t.Fatalf("no menu on top: %d overlays", len(r.c.overlays))
	}
	var rows []string
	for _, e := range m.visible() {
		rows = append(rows, e.label)
	}
	return m.title, rows
}

func (r *savedStick) lastToast() string {
	if len(*r.toasts) == 0 {
		return ""
	}
	return (*r.toasts)[len(*r.toasts)-1]
}

// onStick lists the stick's files and folders, by their path on it.
func (r *savedStick) onStick() []string {
	var out []string
	filepath.WalkDir(r.dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && p != r.dir {
			rel, _ := filepath.Rel(r.dir, p)
			out = append(out, rel)
		}
		return nil
	})
	return out
}

func (r *savedStick) read(rel string) string {
	raw, _ := os.ReadFile(filepath.Join(r.dir, rel))
	return string(raw)
}

// toStick goes from the question where to save to the stick's top folder.
func (r *savedStick) toStick() {
	r.t.Helper()
	if title, rows := r.menu(); len(rows) != 2 || rows[1] != tr.T("“%s” · %s free", "KARIO", sizeText(3<<20)) {
		r.t.Fatalf("where to save: %q, %q", title, rows)
	}
	r.key(KeyDown)
	r.key(KeyEnter)
}

// With a stick mounted, an app's save asks where the file goes: Files
// first, as before, then the stick with its free space; on the stick, its
// folders, "Save here" first. The file is written as a .part, then
// renamed; one the folder has (or has a .part of) gets " (2)" and on, as
// Files does; what FAT refuses in a name becomes "_". The app gets the
// answer a save into Files gives, without an ID, and nothing goes into
// Files or its grants. Esc goes up, then back to where to save, then
// cancels. Before, the phone only asked to save into Files.
func TestUSBStickSave(t *testing.T) {
	r := stickSaveCore(t, false)
	os.MkdirAll(filepath.Join(r.dir, "DCIM"), 0o700)
	os.WriteFile(filepath.Join(r.dir, "plan.ics"), []byte("old"), 0o600)
	os.WriteFile(filepath.Join(r.dir, "plan (2).ics.part"), []byte("cut short"), 0o600)

	r.save("plan.ics", "BEGIN:VCALENDAR")
	title, rows := r.menu()
	if title != tr.T("Save “%s” · %s · from %s", "plan.ics", sizeLabel(15), "Cal") || !slices.Equal(rows, []string{tr.T("Save to Files"), tr.T("“%s” · %s free", "KARIO", "3.0 MB")}) {
		t.Fatalf("where to save: %q, %q", title, rows)
	}
	r.toStick()
	if title, rows := r.menu(); title != tr.T("Save “%s” in “%s”", "plan.ics", "KARIO") || !slices.Equal(rows, []string{tr.T("Save here"), "DCIM/"}) {
		t.Fatalf("the stick's top: %q, %q", title, rows)
	}
	r.key(KeyEnter)
	it, _ := r.got.(ui.FileItem)
	if r.replies != 1 || r.err != nil || it.ID != "" || it.Name != "plan (3).ics" || it.Size != 15 || it.Mime != firstNonEmpty(mimeByExt(".ics"), "application/octet-stream") || it.At == 0 {
		t.Fatalf("saved: %d replies, %+v, %v", r.replies, r.got, r.err)
	}
	if got := r.onStick(); !slices.Equal(got, []string{"DCIM", "plan (2).ics.part", "plan (3).ics", "plan.ics"}) || r.read("plan (3).ics") != "BEGIN:VCALENDAR" || r.read("plan.ics") != "old" {
		t.Fatalf("on the stick: %q", got)
	}
	if !slices.Equal((*r.toasts)[len(*r.toasts)-2:], []string{tr.T("Saving “%s” on “%s”…", "plan.ics", "KARIO"), tr.T("Saved “%s” on “%s”", "plan (3).ics", "KARIO")}) {
		t.Errorf("toasts %q", *r.toasts)
	}
	if len(r.c.files.Items) != 0 || len(r.c.files.Grants) != 0 || len(r.c.overlays) != 0 {
		t.Errorf("Files %v, grants %v, overlays %d", r.c.files.Items, r.c.files.Grants, len(r.c.overlays))
	}
	if n := stickNotifOf(r.c, "1-2"); n == nil || n.n.Body != tr.T("%s free of %s. Eject it before pulling it out.", "3.0 MB", "4.0 MB") {
		t.Errorf("the notification after the save: %+v", n)
	}

	r.save(`a:b?.txt.`, "x")
	r.toStick()
	r.key(KeyDown)
	r.key(KeyEnter)
	if title, rows := r.menu(); title != tr.T("Save “%s” in “%s”", "a:b?.txt.", "KARIO/DCIM") || !slices.Equal(rows, []string{tr.T("Save here")}) {
		t.Fatalf("DCIM: %q, %q", title, rows)
	}
	r.key(KeyEsc)
	if title, _ := r.menu(); title != tr.T("Save “%s” in “%s”", "a:b?.txt.", "KARIO") {
		t.Fatalf("Esc in DCIM: %q", title)
	}
	r.key(KeyDown)
	r.key(KeyEnter)
	r.key(KeyEnter)
	if it, _ := r.got.(ui.FileItem); r.replies != 1 || it.Name != "a_b_.txt" || r.read("DCIM/a_b_.txt") != "x" {
		t.Fatalf("saved in DCIM: %d replies, %+v, %v; %q", r.replies, r.got, r.err, r.onStick())
	}

	r.save("notes.txt", "y")
	r.toStick()
	r.key(KeyEsc)
	if title, _ := r.menu(); !strings.HasPrefix(title, tr.T("Save “%s” · %s · from %s", "notes.txt", sizeLabel(1), "Cal")) {
		t.Fatalf("Esc at the stick's top: %q", title)
	}
	r.key(KeyEsc)
	if r.replies != 1 || r.err == nil || r.err.Error() != ui.ErrCancelled || slices.Contains(r.onStick(), "notes.txt") {
		t.Fatalf("cancelled: %d replies, %v", r.replies, r.err)
	}

	r.save("notes.txt", "y")
	r.key(KeyEnter)
	f, _ := r.got.(ui.FileItem)
	if r.replies != 1 || f.ID == "" || len(r.c.files.Items) != 1 || !r.c.files.Grants[permKey(r.a, "")][f.ID] || r.lastToast() != tr.T("Saved to Files") {
		t.Fatalf("into Files: %d replies, %+v, %v", r.replies, r.got, r.err)
	}
}

// A save the stick has no room for is not written, whether Statfs says so
// before or the write fails with ENOSPC (the .part removed); the phone
// says so and asks again where to save, and the app gets one answer.
func TestUSBStickSaveNoRoom(t *testing.T) {
	for _, during := range []bool{false, true} {
		r := stickSaveCore(t, false)
		if during {
			r.m.write = func(*os.File, []byte) (int, error) { return 0, unix.ENOSPC }
		} else {
			r.m.free, r.m.total = 10, 4<<20
		}
		r.save("plan.ics", "BEGIN:VCALENDAR")
		r.key(KeyDown)
		r.key(KeyEnter)
		r.key(KeyEnter)
		if got := r.onStick(); len(got) != 0 || r.replies != 0 || r.lastToast() != tr.T("Not enough room on “%s” for “%s”.", "KARIO", "plan.ics") {
			t.Fatalf("during %v: on the stick %q, %d replies, toast %q", during, got, r.replies, r.lastToast())
		}
		if title, rows := r.menu(); !strings.HasPrefix(title, tr.T("Save “%s” · %s · from %s", "plan.ics", sizeLabel(15), "Cal")) || len(rows) != 2 {
			t.Fatalf("during %v: asked again %q, %q", during, title, rows)
		}
		r.key(KeyEsc)
		if r.replies != 1 || r.err == nil || r.err.Error() != ui.ErrCancelled {
			t.Fatalf("during %v: %d replies, %v", during, r.replies, r.err)
		}
	}
}

// On FAT32 nothing over 4 GiB - 1 is written: refused before a byte is
// read, while exFAT has no such limit; the kernel's EFBIG while writing
// says the same, the .part removed.
func TestUSBStickSaveFAT32Limit(t *testing.T) {
	r := stickSaveCore(t, false)
	var stop atomic.Bool
	src := iotest.ErrReader(errors.New("read"))
	if _, err := stickSave(r.m, r.dir, usbhost.FSVFAT, ".", "big.iso", src, fatMaxFile+1, &stop); !errors.Is(err, errFATLimit) {
		t.Fatalf("vfat: %v", err)
	}
	if _, err := stickSave(r.m, r.dir, usbhost.FSVFAT, ".", "big.iso", strings.NewReader(""), fatMaxFile, &stop); !errors.Is(err, unix.ENOSPC) {
		t.Fatalf("vfat, 4 GiB - 1: %v", err)
	}
	if _, err := stickSave(r.m, r.dir, usbhost.FSExFAT, ".", "big.iso", src, fatMaxFile+1, &stop); !errors.Is(err, unix.ENOSPC) {
		t.Fatalf("exfat: %v", err)
	}
	r.m.write = func(*os.File, []byte) (int, error) { return 0, unix.EFBIG }
	r.save("plan.ics", "BEGIN:VCALENDAR")
	r.key(KeyDown)
	r.key(KeyEnter)
	r.key(KeyEnter)
	if got := r.onStick(); len(got) != 0 || r.replies != 0 || r.lastToast() != tr.T("“%s” is larger than 4 GB: a FAT32 stick cannot hold it.", "plan.ics") {
		t.Fatalf("on the stick %q, %d replies, toast %q", got, r.replies, r.lastToast())
	}
}

// A read-only stick (its switch) is offered as read-only: chosen, the
// phone says it cannot save on it and asks again. One that turns
// read-only while a file is written (EROFS) refuses the same, the .part
// removed, and is offered as read-only from then on.
func TestUSBStickSaveReadOnly(t *testing.T) {
	r := stickSaveCore(t, true)
	r.save("plan.ics", "BEGIN:VCALENDAR")
	if _, rows := r.menu(); len(rows) != 2 || rows[1] != tr.T("“%s” · read-only", "KARIO") {
		t.Fatalf("where to save: %q", rows)
	}
	r.key(KeyDown)
	r.key(KeyEnter)
	if title, _ := r.menu(); r.replies != 0 || len(r.onStick()) != 0 || r.lastToast() != tr.T("“%s” is read-only: the phone cannot save on it.", "KARIO") ||
		!strings.HasPrefix(title, tr.T("Save “%s” · %s · from %s", "plan.ics", sizeLabel(15), "Cal")) {
		t.Fatalf("read-only: %d replies, %q, toast %q, menu %q", r.replies, r.onStick(), r.lastToast(), title)
	}

	r = stickSaveCore(t, false)
	r.m.write = func(*os.File, []byte) (int, error) { return 0, unix.EROFS }
	r.save("plan.ics", "BEGIN:VCALENDAR")
	r.key(KeyDown)
	r.key(KeyEnter)
	r.key(KeyEnter)
	if _, rows := r.menu(); len(r.onStick()) != 0 || r.replies != 0 || r.lastToast() != tr.T("“%s” is read-only: the phone cannot save on it.", "KARIO") || rows[1] != tr.T("“%s” · read-only", "KARIO") {
		t.Fatalf("EROFS: %q, %d replies, toast %q, rows %q", r.onStick(), r.replies, r.lastToast(), rows)
	}
}

// holdWrites makes the stick's next write wait until the test lets it go,
// and gives a channel closed once it waits.
func (r *savedStick) holdWrites() (held <-chan struct{}, release func()) {
	h, gate := make(chan struct{}), make(chan struct{})
	var once sync.Once
	r.m.write = func(f *os.File, b []byte) (int, error) {
		once.Do(func() { close(h) })
		<-gate
		return f.Write(b)
	}
	return h, func() { close(gate) }
}

// startHeldSave starts a save onto the stick whose write the stick holds.
func (r *savedStick) startHeldSave() func() {
	r.t.Helper()
	held, release := r.holdWrites()
	r.save("plan.ics", "BEGIN:VCALENDAR")
	r.key(KeyDown)
	r.key(KeyEnter)
	r.c.Key(Named(KeyEnter))
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		r.t.Fatal("the save never wrote")
	}
	if n := stickNotifOf(r.c, "1-2"); n == nil || n.n.Body != tr.T("Saving “%s”… Do not pull it out.", "plan.ics") {
		r.t.Errorf("the notification while saving: %+v", n)
	}
	return release
}

// Ejected while a file is written, the save stops (the .part removed, as
// the stick is still there), the phone says the file was not saved, the
// eject goes on, and with no stick left the phone asks to save into Files
// instead. Before, the eject waited for the save, which went on.
func TestUSBStickEjectWhileSaving(t *testing.T) {
	r := stickSaveCore(t, false)
	release := r.startHeldSave()
	r.c.sendNotifAction(stickNotifOf(r.c, "1-2"), "eject", "")
	release()
	settleSticks(t, r.c)
	if got := r.onStick(); len(got) != 0 || r.replies != 0 {
		t.Fatalf("on the stick %q, %d replies", got, r.replies)
	}
	if !slices.Contains(*r.toasts, tr.T("“%s” was ejected: “%s” was not saved.", "KARIO", "plan.ics")) || r.lastToast() != tr.T("You can pull out “%s” now.", "KARIO") {
		t.Errorf("toasts %q", *r.toasts)
	}
	if got := r.m.took(); !slices.Equal(got, []string{"syncfs " + r.dir, "umount " + r.dir + " 0"}) {
		t.Errorf("ejected: %q", got)
	}
	p, ok := overlayOf[*confirmOverlay](r.c)
	if !ok || !strings.HasPrefix(p.text, tr.T("Save “%s” to Files?\nFrom: %s\n%s", "plan.ics", "Cal", sizeLabel(15))) {
		t.Fatalf("asked again: %+v", r.c.overlays)
	}
	p.onNo()
	if r.replies != 1 || r.err == nil || r.err.Error() != ui.ErrCancelled {
		t.Fatalf("%d replies, %v", r.replies, r.err)
	}
}

// Pulled out while a file is written, the save stops, the phone says the
// file was not saved, and asks to save into Files instead; the stick is
// let go lazily after the save's job.
func TestUSBStickPulledOutWhileSaving(t *testing.T) {
	r := stickSaveCore(t, false)
	release := r.startHeldSave()
	r.s.unplug("1-2")
	r.s.noDisks()
	r.c.checkUSBHost()
	release()
	settleSticks(t, r.c)
	if got := r.onStick(); slices.Contains(got, "plan.ics.part") || slices.Contains(got, "plan.ics") || r.replies != 0 {
		t.Fatalf("on the stick %q, %d replies", got, r.replies)
	}
	if r.lastToast() != tr.T("“%s” was pulled out: “%s” was not saved.", "KARIO", "plan.ics") {
		t.Errorf("toasts %q", *r.toasts)
	}
	if got := r.m.took(); !slices.Contains(got, fmt.Sprintf("umount %s %d", r.dir, unix.MNT_DETACH)) {
		t.Errorf("let go: %q", got)
	}
	if _, ok := overlayOf[*confirmOverlay](r.c); !ok {
		t.Fatalf("not asked again: %+v", r.c.overlays)
	}
}

// In a stick's folder in the picker, Tab (the left softkey) moves down
// over a folder and opens a file's options: given to the app, or copied
// into Files under its own name (" (2)" when Files has it), with a toast,
// the picker still there and the app given nothing (no grant); Esc goes
// back to the folder. Before, Tab only moved down and nothing copied.
func TestUSBStickCopyIntoFiles(t *testing.T) {
	r := stickSaveCore(t, false)
	os.MkdirAll(filepath.Join(r.dir, "DCIM"), 0o700)
	os.WriteFile(filepath.Join(r.dir, "plan.ics"), []byte("BEGIN:VCALENDAR"), 0o400)
	if _, err := r.c.files.add("plan.ics", []byte("other"), r.c.now()); err != nil {
		t.Fatal(err)
	}
	r.replies = 0
	r.c.pickFile(r.a, "", ui.FileArgs{Types: []string{"ics"}}, r.answer)
	r.key(KeyEnter)
	listing := tr.T("Choose a file on “%s” · for “%s”", "KARIO", "Cal")
	if title, rows := r.menu(); title != listing || !slices.Equal(rows, []string{"DCIM/", "plan.ics · " + sizeLabel(15)}) {
		t.Fatalf("the stick: %q, %q", title, rows)
	}
	r.key(KeyTab)
	r.key(KeyTab)
	if title, rows := r.menu(); title != tr.T("“%s” on “%s”", "plan.ics", "KARIO") || !slices.Equal(rows, []string{tr.T("Choose it for “%s”", "Cal"), tr.T("Copy into Files")}) {
		t.Fatalf("its options: %q, %q", title, rows)
	}
	r.key(KeyEsc)
	if title, _ := r.menu(); title != listing {
		t.Fatalf("Esc: %q", title)
	}
	r.key(KeyTab)
	r.key(KeyDown)
	r.key(KeyEnter)
	if len(r.c.files.Items) != 2 {
		t.Fatalf("Files: %+v; toasts %q", r.c.files.Items, *r.toasts)
	}
	f := r.c.files.Items[1]
	raw, _ := os.ReadFile(r.c.files.path(f))
	if f.Name != "plan (2).ics" || string(raw) != "BEGIN:VCALENDAR" || f.Size != 15 || f.Mime != firstNonEmpty(mimeByExt(".ics"), "application/octet-stream") {
		t.Fatalf("copied: %+v %q", f, raw)
	}
	if !slices.Equal((*r.toasts)[len(*r.toasts)-2:], []string{tr.T("Copying “%s” into Files…", "plan.ics"), tr.T("Copied into Files as “%s”", "plan (2).ics")}) {
		t.Errorf("toasts %q", *r.toasts)
	}
	if title, _ := r.menu(); title != listing || r.replies != 0 || len(r.c.files.Grants) != 0 || r.read("plan.ics") != "BEGIN:VCALENDAR" {
		t.Fatalf("after the copy: %q, %d replies, grants %v", title, r.replies, r.c.files.Grants)
	}
	if left, _ := filepath.Glob(filepath.Join(r.c.media.dir, libraryCopy)); len(left) != 0 {
		t.Errorf("left %q", left)
	}
	r.key(KeyTab)
	r.key(KeyEnter)
	wf, ok := r.got.(withFiles)
	if !ok || r.replies != 1 || len(r.c.overlays) != 0 {
		t.Fatalf("chosen from its options: %d replies, %+v, %v, overlays %d", r.replies, r.got, r.err, len(r.c.overlays))
	}
	wf.files[0].Close()
}

// A copy into Files is refused as an app's save would be, with a toast and
// nothing added: over 16 MB, Files still locked, a name Files does not
// take, the phone's storage full; a stick no longer mounted says so.
func TestUSBStickCopyRefused(t *testing.T) {
	r := stickSaveCore(t, false)
	hd := r.c.usb.host.devs["1-2"]
	st := hd.stick
	big := filepath.Join(r.dir, "big.ics")
	os.WriteFile(big, nil, 0o600)
	os.Truncate(big, maxFileBytes+1)
	os.WriteFile(filepath.Join(r.dir, "bad\x01.ics"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(r.dir, "plan.ics"), []byte("BEGIN:VCALENDAR"), 0o600)
	files := r.c.files
	for _, tc := range []struct {
		what, rel string
		size      int64
		setup     func()
		toast     string
	}{
		{"over 16 MB", "big.ics", maxFileBytes + 1, nil, tr.T("Files takes files of at most %d MB: “%s” is larger.", 16, "big.ics")},
		{"grown over 16 MB since listed", "big.ics", 15, nil, tr.T("Files takes files of at most %d MB: “%s” is larger.", 16, "big.ics")},
		{"Files locked", "plan.ics", 15, func() { r.c.files = lockedFiles(t.TempDir()) }, tr.T("Could not copy “%s” into Files: %v", "plan.ics", errCredentialLocked())},
		{"a name Files does not take", "bad\x01.ics", 1, nil, tr.T("Could not copy “%s” into Files.", "bad\x01.ics")},
		{"the phone full", "plan.ics", 15, func() { r.c.storage.simFree, r.c.storage.simTotal = 1<<20, 32<<30 }, ""},
		{"no longer mounted", "plan.ics", 15, func() { st.state = stickEjecting }, tr.T("“%s” is no longer plugged in.", "KARIO")},
	} {
		r.c.files, r.c.storage.simFree, r.c.storage.simTotal, st.state = files, 0, 0, stickMounted
		if tc.setup != nil {
			tc.setup()
		}
		want := tc.toast
		if want == "" {
			want = tr.T("Could not copy “%s” into Files: %v", tc.rel, r.c.storageRoom(uint64(tc.size)))
		}
		r.c.copyFromStick(hd, st, tc.rel, tc.size)
		settleSticks(t, r.c)
		if len(files.Items) != 0 || r.lastToast() != want {
			t.Errorf("%s: Files %+v, toast %q, want %q", tc.what, files.Items, r.lastToast(), want)
		}
		if left, _ := filepath.Glob(filepath.Join(r.c.media.dir, libraryCopy)); len(left) != 0 {
			t.Errorf("%s: left %q", tc.what, left)
		}
	}
}

// A name goes onto FAT as FAT takes it; the free name skips what the
// folder has and its .part.
func TestStickNames(t *testing.T) {
	for in, want := range map[string]string{"plan.ics": "plan.ics", `a"b*c:d<e>f?g|h.txt`: "a_b_c_d_e_f_g_h.txt", "notes. . ": "notes", "...": "_", "\u4f1a\u8bae.ics": "\u4f1a\u8bae.ics"} {
		if got := stickName(in); got != want {
			t.Errorf("stickName(%q) = %q, want %q", in, got, want)
		}
	}
	dir := t.TempDir()
	for _, n := range []string{"a.txt", "a (2).txt.part", "b"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o600)
	}
	root, _ := os.OpenRoot(dir)
	defer root.Close()
	for in, want := range map[string]string{"a.txt": "a (3).txt", "b": "b (2)", "c.txt": "c.txt"} {
		if got, err := stickFreeName(root, in); err != nil || got != want {
			t.Errorf("stickFreeName(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	var stop atomic.Bool
	stop.Store(true)
	m := &fakeMounter{}
	if _, err := stickSave(m, dir, usbhost.FSVFAT, ".", "d.txt", strings.NewReader("x"), 1, &stop); !errors.Is(err, errStickStopped) {
		t.Fatalf("stopped: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "d.txt.part")); err == nil {
		t.Error("the .part of a stopped save is left")
	}
	stop.Store(false)
	big := strings.Repeat("z", stickChunk+5)
	if got, err := stickSave(m, dir, usbhost.FSVFAT, ".", "d.txt", strings.NewReader(big), int64(len(big)), &stop); err != nil || got != "d.txt" {
		t.Fatalf("saved: %q, %v", got, err)
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, "d.txt")); string(raw) != big {
		t.Errorf("d.txt has %d bytes, want %d", len(raw), len(big))
	}
}
