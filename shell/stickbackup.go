package shell

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/backup"
	"github.com/kario-os/kario/hal/usbhost"
	"github.com/kario-os/kario/ui"
)

// Backups on USB sticks (docs/44 §4): a kept backup copied to a mounted
// stick, into the folder KarioBackups at its top, read back against what
// was written before it gets its name, or a new backup written straight
// there (backupOnStick); the backups in that folder listed for Settings,
// one restored by copying it onto the phone first, as a computer's copy
// comes in (saveBackup). A copy or a backup onto a stick is a backup.*
// run (one at a time, the phone awake) and one of the sticks' jobs
// (stickOp): the stick is not ejected meanwhile, and pulled out it stops
// the run.

const (
	stickBackups = "KarioBackups"
	// stickSlack: what a copy takes on a stick beyond its bytes (the
	// folder's entries, the last cluster).
	stickSlack = 1 << 20
)

var (
	// errStickUnread: a copy on a stick did not read back as written.
	errStickUnread = errors.New("the copy did not read back")
	// errStickName: the phone keeps no backup under the name.
	errStickName = errors.New("name too long")
)

// stickRoomError: a copy needs more than the stick has free.
type stickRoomError struct{ free, need uint64 }

func (e stickRoomError) Error() string {
	return fmt.Sprintf("%d bytes free, %d needed", e.free, e.need)
}

// stickReadError is an error reading a stick, as a copy from it comes in.
type stickReadError struct{ err error }

func (e stickReadError) Error() string { return e.err.Error() }
func (e stickReadError) Unwrap() error { return e.err }

type stickReader struct{ r io.Reader }

func (s stickReader) Read(b []byte) (int, error) {
	n, err := s.r.Read(b)
	if err != nil && err != io.EOF {
		err = stickReadError{err}
	}
	return n, err
}

// stickBackup is a .kbak in a stick's KarioBackups folder; err, why the
// phone cannot restore it.
type stickBackup struct {
	ui.BackupFile
	err error
}

// stickBackupReason says why the phone cannot restore the backup name on
// the stick label.
func stickBackupReason(err error, name, label string) string {
	switch {
	case errors.Is(err, errStickName):
		return tr.T("Its name is too long for the phone: shorten it on a computer")
	case errors.Is(err, backup.ErrNotBackup), errors.Is(err, backup.ErrVersion), errors.Is(err, backup.ErrDamaged):
		return backupReason(err, true)
	}
	return tr.T("Could not read “%s” from “%s”.", name, label)
}

// backupSticks are the sticks mounted and the backups on each, for
// backup.state.
func (c *Core) backupSticks() []ui.BackupStick {
	h := &c.usb.host
	var out []ui.BackupStick
	for _, name := range slices.Sorted(maps.Keys(h.devs)) {
		st := h.devs[name].stick
		if st == nil || st.state != stickMounted {
			continue
		}
		bs := ui.BackupStick{ID: name, Label: st.label, Free: int64(st.free), ReadOnly: st.ro}
		for _, b := range st.backups {
			f := b.BackupFile
			if b.err != nil {
				f.Error = stickBackupReason(b.err, b.Name, st.label)
			}
			bs.Files = append(bs.Files, f)
		}
		out = append(out, bs)
	}
	return out
}

// listStickBackups lists the KarioBackups folder of the stick mounted at
// dir: each .kbak (in any case, nothing hidden), newest first, by the
// name rules of a computer's copies, its header checked (CheckHeader); a
// part a copy cut short left goes.
func listStickBackups(dir string) []stickBackup {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	d, err := root.Open(stickBackups)
	if err != nil {
		return nil
	}
	des, _ := d.ReadDir(stickListMax)
	d.Close()
	var out []stickBackup
	for _, de := range des {
		name := de.Name()
		at := path.Join(stickBackups, name)
		switch {
		case strings.HasPrefix(name, ".") || !de.Type().IsRegular():
			continue
		case strings.HasSuffix(strings.ToLower(name), backupExt+backupPart):
			_ = root.Remove(at)
			continue
		case !strings.EqualFold(path.Ext(name), backupExt):
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		b := stickBackup{BackupFile: ui.BackupFile{Name: name, Size: info.Size(), At: info.ModTime().Unix()}, err: errStickName}
		if backupNameOK(name) {
			b.err = stickHeader(root, at)
		}
		out = append(out, b)
	}
	slices.SortFunc(out, func(a, b stickBackup) int {
		return cmp.Or(cmp.Compare(b.At, a.At), strings.Compare(b.Name, a.Name))
	})
	return out
}

func stickHeader(root *os.Root, name string) error {
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	return backup.CheckHeader(f)
}

// backupCopy is backup.copy: a kept backup To a mounted stick, or one on
// it From it onto the phone.
func (c *Core) backupCopy(args ui.BackupArgs) error {
	if err := c.backupBusy(); err != nil {
		return err
	}
	if (args.To == "") == (args.From == "") {
		return errors.New(tr.T("No such backup"))
	}
	hd := c.usb.host.devs[args.To+args.From]
	if hd == nil || hd.stick == nil || hd.stick.state != stickMounted {
		return errors.New(tr.T("The USB storage is not plugged in any more"))
	}
	if args.From != "" {
		return c.backupFromStick(hd, args.File)
	}
	return c.backupToStick(hd, args.File)
}

// backupToStick starts copying the kept backup file to the stick; refused
// at once when the stick cannot take it.
func (c *Core) backupToStick(hd *hostDevice, file string) error {
	st := hd.stick
	src, err := c.backupPath(file)
	if err != nil {
		return err
	}
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	switch {
	case st.ro:
		return errors.New(tr.T("“%s” is write-protected: the phone opens its files but cannot change them.", st.label))
	case st.vol.FS == usbhost.FSVFAT && info.Size() > fatMaxFile:
		return errors.New(tr.T("“%s” is formatted as FAT32, which holds no file over 4 GB, and this backup is %s. Hand it to a computer over the cable, or use storage formatted as exFAT.",
			st.label, sizeText(uint64(info.Size()))))
	}
	run := &backupRun{file: file, stick: st}
	run.prog.total.Store(info.Size())
	c.bk.run, c.bk.err = run, ""
	c.log.Printf("usb host: %s: copying the backup %s to %s", hd.dev.Name, file, stickBackups)
	m, dir := c.usb.host.mounter, st.dir
	c.stickOp(func() {
		got, err := backupCopyOut(m, run, src, dir, file, info)
		now := stickListing{backups: listStickBackups(dir)}
		now.free, now.total, now.err = m.Statfs(dir)
		c.Post(func() { c.stickCopied(hd, run, got, err, &now) })
	})
	return nil
}

// stickListing is a stick's backups and room after a copy to it.
type stickListing struct {
	backups     []stickBackup
	free, total uint64
	err         error
}

// backupCopyOut copies the kept backup at src into the KarioBackups folder
// of the stick mounted at dir: with room for it, written as its part,
// synced, read back from the stick against what was written (backup.Verify
// would need the passphrase), renamed to a free name and synced. Nothing
// is left on a failure or a stop.
func backupCopyOut(m stickMounter, run *backupRun, src, dir, file string, info fs.FileInfo) (string, error) {
	free, _, err := m.Statfs(dir)
	if err != nil {
		return "", err
	}
	if need := uint64(info.Size()) + stickSlack; free < need {
		return "", stickRoomError{free, need}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := root.Mkdir(stickBackups, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	name := stickName(file)
	part := path.Join(stickBackups, name+backupPart)
	n, sum, err := stickWriteBackup(run, root, src, part, info.ModTime())
	if err == nil {
		err = stickReadBack(run, root, part, filepath.Join(dir, part), n, sum)
	}
	var got string
	if err == nil {
		got, err = stickRename(root, part, name)
	}
	if err != nil {
		_ = root.Remove(part)
		if got != "" {
			_ = root.Remove(path.Join(stickBackups, got))
		}
		return "", err
	}
	return got, nil
}

// stickWriteBackup writes the file at src to part on the stick, with src's
// time, synced and its pages dropped; it gives how many bytes it wrote and
// their SHA-256.
func stickWriteBackup(run *backupRun, root *os.Root, src, part string, at time.Time) (int64, []byte, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, nil, err
	}
	defer in.Close()
	out, err := root.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, nil, err
	}
	sum := sha256.New()
	n, err := io.Copy(out, io.TeeReader(stopReader{progressReader{in, &run.prog}, &run.stop}, sum))
	if err == nil {
		_ = root.Chtimes(part, at, at)
		err = out.Sync()
	}
	if err == nil {
		// Read back from the stick, not from the pages just written
		// (clean once synced, so dropped).
		_ = unix.Fadvise(int(out.Fd()), 0, 0, unix.FADV_DONTNEED)
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return n, sum.Sum(nil), err
}

// stickReadBack reads part back whole from the stick (full is its path,
// for backupWritten): n bytes whose SHA-256 is sum, as written.
func stickReadBack(run *backupRun, root *os.Root, part, full string, n int64, sum []byte) error {
	run.prog.done.Store(0)
	run.prog.total.Store(n)
	run.checking.Store(true)
	backupWritten(full)
	f, err := root.Open(part)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	got, err := io.Copy(h, stopReader{progressReader{f, &run.prog}, &run.stop})
	switch {
	case err != nil:
		return err
	case got != n || !bytes.Equal(h.Sum(nil), sum):
		return errStickUnread
	}
	return nil
}

// stickRename renames part in KarioBackups to name, or "name (2).kbak" and
// on while one is taken (FAT's names match in any case), and syncs it.
func stickRename(root *os.Root, part, name string) (string, error) {
	d, err := root.Open(stickBackups)
	if err != nil {
		return "", err
	}
	defer d.Close()
	fd, stem, got := int(d.Fd()), strings.TrimSuffix(name, backupExt), name
	for i := 2; ; i++ {
		err = unix.Renameat2(fd, path.Base(part), fd, got, unix.RENAME_NOREPLACE)
		if !errors.Is(err, unix.EEXIST) || i > stickListMax {
			break
		}
		got = fmt.Sprintf("%s (%d)%s", stem, i, backupExt)
	}
	if err != nil {
		return "", err
	}
	// vfat writes a renamed file's entry (its first cluster, size and
	// time) only with the file, not with the folder.
	f, err := root.Open(path.Join(stickBackups, got))
	if err == nil {
		err = f.Sync()
		f.Close()
	}
	if err == nil {
		err = d.Sync()
	}
	return got, err
}

// backupFromStick starts copying the backup file on the stick onto the
// phone; refused at once when the phone could not keep it or has no room
// for it beside what the system keeps.
func (c *Core) backupFromStick(hd *hostDevice, file string) error {
	st := hd.stick
	i := slices.IndexFunc(st.backups, func(b stickBackup) bool { return b.Name == file })
	if i < 0 {
		return errors.New(tr.T("No such backup"))
	}
	b := st.backups[i]
	if b.err != nil {
		return errors.New(stickBackupReason(b.err, b.Name, st.label))
	}
	if err := c.storageRoom(uint64(b.Size)); err != nil {
		return err
	}
	run := &backupRun{file: file, stick: st, in: true}
	run.prog.total.Store(b.Size)
	c.bk.run, c.bk.err = run, ""
	c.log.Printf("usb host: %s: copying the backup %s/%s onto the phone", hd.dev.Name, stickBackups, file)
	dir := st.dir
	c.stickOp(func() {
		got, err := c.backupCopyIn(run, dir, file)
		c.Post(func() { c.stickCopied(hd, run, got, err, nil) })
	})
	return nil
}

func (c *Core) backupCopyIn(run *backupRun, dir, file string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", stickReadError{err}
	}
	defer root.Close()
	f, err := root.Open(path.Join(stickBackups, file))
	if err != nil {
		return "", stickReadError{err}
	}
	defer f.Close()
	return c.saveBackup(file, stopReader{progressReader{stickReader{f}, &run.prog}, &run.stop})
}

// stickCopied takes in how a copy to or from a stick ended: got is the
// name it took (on the stick, or with run.in on the phone); now, the
// stick's backups and room listed again after a copy to it.
func (c *Core) stickCopied(hd *hostDevice, run *backupRun, got string, err error, now *stickListing) {
	st := run.stick
	if run.pulled {
		err = errors.New(tr.T("“%s” was pulled out during the copy, so nothing was kept. Plug it in again and copy once more.", st.label))
	}
	last := &ui.BackupLast{Copy: true, At: c.now().Unix(), Ended: backupEnding(err), File: run.file}
	if run.in {
		last.From, last.StickFile = st.label, run.file
		if err == nil {
			last.File = got
		}
	} else {
		last.To, last.StickFile = st.label, got
	}
	if err == nil {
		last.Size = run.prog.total.Load()
	}
	c.stickRelisted(hd, st, now)
	switch {
	case err == nil && run.in:
		c.log.Printf("usb host: %s: copied the backup %s/%s onto the phone as %s", hd.dev.Name, stickBackups, run.file, got)
	case err == nil:
		c.log.Printf("usb host: %s: copied the backup %s to %s/%s", hd.dev.Name, run.file, stickBackups, got)
	default:
		c.log.Printf("usb host: %s: copying the backup %s: %v", hd.dev.Name, run.file, err)
	}
	c.runEnded(last, stickCopyErr(err, run))
}

// stickRelisted takes in the stick's backups and room listed again after
// a job wrote to it, if it is still mounted.
func (c *Core) stickRelisted(hd *hostDevice, st *usbStick, now *stickListing) {
	if now != nil && hd.stick == st && st.state == stickMounted {
		st.backups = now.backups
		if now.err == nil {
			st.free, st.total = now.free, now.total
		}
		c.stickNotify(hd)
	}
}

// stickCopyErr is why a copy failed, in the user's language.
func stickCopyErr(err error, run *backupRun) error {
	var room stickRoomError
	var read stickReadError
	label := run.stick.label
	switch {
	case err == nil || run.pulled || errors.Is(err, errBackupStopped):
		return err
	case errors.Is(err, errStickUnread):
		return errors.New(tr.T("The copy on “%s” did not read back as it was written, so it was deleted. Try again; if it happens again, the storage may be failing.", label))
	case errors.As(err, &room):
		return errors.New(tr.T("“%s” has %s free; the backup needs %s. Free some space on it, or use other storage.", label, sizeText(room.free), sizeText(room.need)))
	case errors.As(err, &read):
		return errors.New(tr.T("Could not read “%s” from “%s”.", run.file, label))
	case !run.in:
		return errors.New(tr.T("Could not write the copy to “%s”, so it was deleted. Check it on a computer.", label))
	}
	return err
}

// stickFATError: a backup of about size bytes is more than FAT32 holds in
// a file.
type stickFATError struct{ size uint64 }

func (e stickFATError) Error() string {
	return fmt.Sprintf("about %d bytes, more than a FAT32 file holds", e.size)
}

// stickWriter writes to a file on a stick.
type stickWriter struct {
	m stickMounter
	f *os.File
}

func (w stickWriter) Write(b []byte) (int, error) { return w.m.Write(w.f, b) }

// backupOnStick starts a new backup written straight onto the mounted
// stick id, nothing of it on the phone's own storage; refused at once as
// backupStart and a copy to the stick are.
func (c *Core) backupOnStick(id, pass string) error {
	if err := c.backupBusy(); err != nil {
		return err
	}
	if utf8.RuneCountInString(pass) < ui.BackupPassMin {
		return errors.New(tr.T("The passphrase needs at least %d characters", ui.BackupPassMin))
	}
	hd := c.usb.host.devs[id]
	if hd == nil || hd.stick == nil || hd.stick.state != stickMounted {
		return errors.New(tr.T("The USB storage is not plugged in any more"))
	}
	st := hd.stick
	if st.ro {
		return errors.New(tr.T("“%s” is write-protected: the phone opens its files but cannot change them.", st.label))
	}
	run := &backupRun{file: "kario-" + c.now().Format("20060102-150405") + backupExt, stick: st, direct: true}
	c.bk.run, c.bk.err = run, ""
	c.log.Printf("usb host: %s: writing the backup %s into %s", hd.dev.Name, run.file, stickBackups)
	m, dir, fsys := c.usb.host.mounter, st.dir, st.vol.FS
	c.stickOp(func() {
		man, size, got, err := c.backupMakeOnStick(m, run, pass, dir, fsys)
		now := stickListing{backups: listStickBackups(dir)}
		now.free, now.total, now.err = m.Statfs(dir)
		c.Post(func() { c.stickBackedUp(hd, run, man, size, got, err, &now) })
	})
	return nil
}

// backupMakeOnStick writes the backup run names into the KarioBackups
// folder of the stick mounted at dir, whose file system is fsys, as
// backupMake does on the phone: refused before writing when the stick has
// no room for the estimate (or FAT32 no file of its size); written as its
// part, synced, read back whole from the stick with the passphrase
// (backupCheck), renamed to a free name as a copy is, and synced. Nothing
// is left on a failure or a stop. It gives the name the backup got.
func (c *Core) backupMakeOnStick(m stickMounter, run *backupRun, pass, dir, fsys string) (backup.Manifest, int64, string, error) {
	p, err := c.backupGather()
	if err != nil {
		return backup.Manifest{}, 0, "", err
	}
	need := p.bytes()
	need += need / 100
	if fsys == usbhost.FSVFAT && need > fatMaxFile {
		return backup.Manifest{}, 0, "", stickFATError{uint64(need)}
	}
	free, _, err := m.Statfs(dir)
	if err != nil {
		return backup.Manifest{}, 0, "", err
	}
	if n := uint64(need) + stickSlack; free < n {
		return backup.Manifest{}, 0, "", stickRoomError{free, n}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return backup.Manifest{}, 0, "", err
	}
	defer root.Close()
	if err := root.Mkdir(stickBackups, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return backup.Manifest{}, 0, "", err
	}
	part := path.Join(stickBackups, run.file+backupPart)
	f, err := root.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return backup.Manifest{}, 0, "", err
	}
	man, err := c.backupWrite(stopWriter{stickWriter{m, f}, &run.stop}, pass, p, &run.prog)
	if err == nil {
		err = f.Sync()
	}
	if err == nil {
		// Read back from the stick, not from the pages just written
		// (clean once synced, so dropped).
		_ = unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED)
	}
	var size int64
	if st, serr := f.Stat(); serr == nil {
		size = st.Size()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = backupCheck(run, filepath.Join(dir, part), pass, size)
	}
	var got string
	if err == nil {
		got, err = stickRename(root, part, run.file)
	}
	if err != nil {
		_ = root.Remove(part)
		if got != "" {
			_ = root.Remove(path.Join(stickBackups, got))
		}
		return man, 0, "", err
	}
	return man, size, got, nil
}

// stickBackedUp takes in how a backup written onto a stick ended, as
// backupEnded does one on the phone: got is the name it took there; now,
// the stick's backups and room listed again.
func (c *Core) stickBackedUp(hd *hostDevice, run *backupRun, m backup.Manifest, size int64, got string, err error, now *stickListing) {
	st := run.stick
	if run.pulled {
		err = errors.New(tr.T("“%s” was pulled out during the backup, so nothing was kept. Plug it in again and back up once more.", st.label))
	}
	c.stickRelisted(hd, st, now)
	if err == nil {
		run.file = got
		c.log.Printf("usb host: %s: wrote the backup %s/%s", hd.dev.Name, stickBackups, got)
	} else {
		c.log.Printf("usb host: %s: writing the backup %s: %v", hd.dev.Name, run.file, err)
	}
	c.backupEnded(run, m, size, stickBackupErr(err, run))
	c.bk.last.To = st.label
	if err == nil {
		c.bk.last.StickFile = got
	}
}

// stickBackupErr is why a backup written onto a stick failed, in the
// user's language.
func stickBackupErr(err error, run *backupRun) error {
	var room stickRoomError
	var fat stickFATError
	label := run.stick.label
	switch {
	case err == nil || run.pulled || errors.Is(err, errBackupStopped):
		return err
	case errors.As(err, &fat):
		return errors.New(tr.T("“%s” is formatted as FAT32, which holds no file over 4 GB, and this backup would be about %s. Back up to this phone and hand the backup to a computer over the cable, or use storage formatted as exFAT.",
			label, sizeText(fat.size)))
	case errors.As(err, &room):
		return errors.New(tr.T("“%s” has %s free; the backup needs %s. Free some space on it, or use other storage.", label, sizeText(room.free), sizeText(room.need)))
	case errors.Is(err, errBackupUnread):
		return errors.New(tr.T("The backup did not read back from “%s” as it was written, so it was deleted. Try again; if it happens again, the storage may be failing.", label))
	case errors.Is(err, unix.ENOSPC):
		return errors.New(tr.T("“%s” filled up during the backup; the half-written file was deleted.", label))
	}
	return errors.New(tr.T("Could not write the backup to “%s”, so it was deleted. Check it on a computer.", label))
}
