package shell

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/backup"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// Settings' backup.* (docs/44 §1): one backup, restore or copy to or from
// a stick at a time, run off the loop, of the backups kept in the backups
// directory; the last one that ended is shown until the Shell stops.

const (
	backupExt  = ".kbak"
	backupPart = ".part"
)

// backupKinds are the kinds a restore's result lists, in order.
var backupKinds = []string{backup.KindContacts, backup.KindMessages, backup.KindCalls, backup.KindPhotos, backup.KindVideos, backup.KindFiles}

// backupShell is the loop's: the run under way, the kept backups as last
// listed, why the last run failed and how it ended; opening, a backup.open
// whose key derivation runs (one at a time: each takes its memory);
// incoming, the part files of the copies a computer is sending
// (backupusb.go), copies how many were.
type backupShell struct {
	run      *backupRun
	files    []ui.BackupFile
	listed   bool
	err      string
	last     *ui.BackupLast
	opening  bool
	incoming map[string]bool
	copies   int
}

// backupRun is a backup being written to file, or file being restored,
// or being copied to a stick (with in, from it; with direct, a backup
// written onto it; stickbackup.go): pulled, the stick was pulled out
// meanwhile. prog, checking and stop are shared with the goroutine that
// runs it.
type backupRun struct {
	restore  bool
	file     string
	stick    *usbStick
	in       bool
	direct   bool
	pulled   bool
	prog     backupProgress
	checking atomic.Bool
	stop     atomic.Bool
}

var (
	errBackupStopped = errors.New("stopped")
	// errBackupUnread: a backup just written did not read back.
	errBackupUnread = errors.New("the backup did not read back")
)

// backupWritten sees a backup's part file once it is written and synced,
// before it is read back (tests change the file there).
var backupWritten = func(part string) {}

// stopWriter and stopReader end a run once stop is set, at the next chunk.
type stopWriter struct {
	w    io.Writer
	stop *atomic.Bool
}

func (s stopWriter) Write(b []byte) (int, error) {
	if s.stop.Load() {
		return 0, errBackupStopped
	}
	return s.w.Write(b)
}

type stopReader struct {
	r    io.Reader
	stop *atomic.Bool
}

func (s stopReader) Read(b []byte) (int, error) {
	if s.stop.Load() {
		return 0, errBackupStopped
	}
	return s.r.Read(b)
}

// backupDir holds the backups kept on the phone.
func (c *Core) backupDir() string { return filepath.Join(c.cfg.StateDir, "backups") }

func (c *Core) dispatchBackup(m ui.Msg, reply func(any, error)) {
	var args ui.BackupArgs
	_ = json.Unmarshal(m.Args, &args)
	switch m.Cap {
	case ui.CapBackupStart:
		var err error
		if args.To != "" {
			err = c.backupOnStick(args.To, args.Passphrase)
		} else {
			err = c.backupStart(args.Passphrase)
		}
		reply(c.backupState(), err)
	case ui.CapBackupOpen:
		c.backupOpen(args.File, args.Passphrase, reply)
	case ui.CapBackupRestore:
		err := c.restoreStart(args.File, args.Passphrase)
		reply(c.backupState(), err)
	case ui.CapBackupStop:
		if r := c.bk.run; r != nil {
			r.stop.Store(true)
		}
		reply(c.backupState(), nil)
	case ui.CapBackupDelete:
		err := c.backupDelete(args.File)
		reply(c.backupState(), err)
	case ui.CapBackupCopy:
		err := c.backupCopy(args)
		reply(c.backupState(), err)
	default:
		reply(c.backupState(), nil)
	}
}

func (c *Core) backupState() ui.BackupState {
	w := &c.bk
	free, _ := c.storageRead()
	st := ui.BackupState{State: ui.BackupIdle, Files: c.backupFiles(), Free: int64(free), Sticks: c.backupSticks(), USBStorage: c.usb.host.on,
		Error: w.err, Last: w.last}
	if r := w.run; r != nil {
		st.State, st.File = ui.BackupWriting, r.file
		switch {
		case r.stick != nil && r.in:
			st.State, st.From = ui.BackupCopying, r.stick.label
		case r.stick != nil && r.direct:
			st.To = r.stick.label
		case r.stick != nil:
			st.State, st.To = ui.BackupCopying, r.stick.label
		case r.restore:
			st.State = ui.BackupRestoring
		}
		st.Done, st.Total, st.Checking = r.prog.done.Load(), r.prog.total.Load(), r.checking.Load()
	}
	return st
}

// backupFiles are the kept backups, newest first: listed afresh unless a
// run is under way (which changes none but its own, unlisted yet). With
// none running, a half-written one but a computer's copy still coming in
// is what a power cut left: it goes.
func (c *Core) backupFiles() []ui.BackupFile {
	w := &c.bk
	if w.listed && w.run != nil {
		return w.files
	}
	if c.cred.locked {
		return nil
	}
	dir := c.backupDir()
	w.listed, w.files = true, nil
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		name := e.Name()
		switch {
		case strings.HasSuffix(name, backupExt+backupPart) && w.run == nil && !w.incoming[name]:
			_ = os.Remove(filepath.Join(dir, name))
			continue
		case !strings.HasSuffix(name, backupExt) || strings.HasPrefix(name, ".") || !e.Type().IsRegular():
			continue
		}
		if info, err := e.Info(); err == nil {
			w.files = append(w.files, ui.BackupFile{Name: name, Size: info.Size(), At: info.ModTime().Unix()})
		}
	}
	sort.Slice(w.files, func(i, j int) bool {
		a, b := w.files[i], w.files[j]
		return a.At > b.At || a.At == b.At && a.Name > b.Name
	})
	return w.files
}

// backupPath is where the kept backup file is; an error when there is no
// such backup (a name of another directory included).
func (c *Core) backupPath(file string) (string, error) {
	path := filepath.Join(c.backupDir(), file)
	if file == "" || file != filepath.Base(file) || strings.HasPrefix(file, ".") || !strings.HasSuffix(file, backupExt) {
		return "", errors.New(tr.T("No such backup"))
	}
	if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() {
		return "", errors.New(tr.T("No such backup"))
	}
	return path, nil
}

// backupBusy: a run is under way already.
func (c *Core) backupBusy() error {
	if c.bk.run != nil {
		return errors.New(tr.T("A backup or a restore is under way already"))
	}
	if c.cred.locked {
		return errCredentialLocked()
	}
	return nil
}

func (c *Core) backupStart(pass string) error {
	if err := c.backupBusy(); err != nil {
		return err
	}
	if utf8.RuneCountInString(pass) < ui.BackupPassMin {
		return errors.New(tr.T("The passphrase needs at least %d characters", ui.BackupPassMin))
	}
	stem := "kario-" + c.now().Format("20060102-150405")
	file := stem + backupExt
	for i := 2; ; i++ {
		if _, err := os.Lstat(filepath.Join(c.backupDir(), file)); errors.Is(err, os.ErrNotExist) {
			break
		}
		file = fmt.Sprintf("%s-%d%s", stem, i, backupExt)
	}
	run := &backupRun{file: file}
	c.bk.run, c.bk.err = run, ""
	c.log.Printf("backup: writing %s", file)
	go func() {
		m, size, err := c.backupMake(run, pass)
		c.Post(func() { c.backupEnded(run, m, size, err) })
	}()
	return nil
}

// backupMake writes the backup run names: as its .part file, synced, read
// back whole and only then renamed; the part goes on a failure or a stop.
// It is refused before writing when the phone has no room for it.
func (c *Core) backupMake(run *backupRun, pass string) (backup.Manifest, int64, error) {
	p, err := c.backupGather()
	if err != nil {
		return backup.Manifest{}, 0, err
	}
	need := p.bytes()
	if err := c.onLoop(func() error { return c.storageRoom(uint64(need + need/100)) }); err != nil {
		return backup.Manifest{}, 0, err
	}
	dir := c.backupDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return backup.Manifest{}, 0, err
	}
	part := filepath.Join(dir, run.file+backupPart)
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return backup.Manifest{}, 0, err
	}
	m, err := c.backupWrite(stopWriter{f, &run.stop}, pass, p, &run.prog)
	if err == nil {
		err = f.Sync()
	}
	if err == nil {
		// Read back from the storage, not from the pages just written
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
		err = backupCheck(run, part, pass, size)
	}
	if err == nil {
		err = os.Rename(part, filepath.Join(dir, run.file))
	}
	if err != nil {
		_ = os.Remove(part)
		return m, 0, err
	}
	statefile.SyncDir(dir)
	return m, size, nil
}

// backupCheck reads the backup written at part back whole with its
// passphrase: every chunk, and every entry against the index (docs/44
// §2.4).
func backupCheck(run *backupRun, part, pass string, size int64) error {
	run.prog.done.Store(0)
	run.prog.total.Store(size)
	run.checking.Store(true)
	backupWritten(part)
	f, err := os.Open(part)
	if err != nil {
		return err
	}
	defer f.Close()
	_, _, err = backup.Verify(stopReader{progressReader{f, &run.prog}, &run.stop}, pass)
	for _, e := range []error{backup.ErrDamaged, backup.ErrPassphrase, backup.ErrNotBackup, backup.ErrVersion} {
		if errors.Is(err, e) {
			return fmt.Errorf("%w: %w", errBackupUnread, err)
		}
	}
	return err
}

// backupEnded takes in how the backup run ended.
func (c *Core) backupEnded(run *backupRun, m backup.Manifest, size int64, err error) {
	last := &ui.BackupLast{At: c.now().Unix(), File: run.file, Ended: backupEnding(err)}
	if err == nil {
		last.Size = size
		for _, k := range m.Kinds {
			last.Kinds = append(last.Kinds, ui.BackupCount{Kind: k.Kind, Count: k.Count, Bytes: k.Bytes})
		}
		for _, a := range m.Apps {
			last.Apps = append(last.Apps, cmp.Or(a.Name, a.ID))
		}
		c.log.Printf("backup: wrote %s (%d bytes) and read it back", run.file, size)
	} else {
		c.log.Printf("backup: %s: %v", run.file, err)
	}
	c.runEnded(last, err)
}

func (c *Core) restoreStart(file, pass string) error {
	if err := c.backupBusy(); err != nil {
		return err
	}
	path, err := c.backupPath(file)
	if err != nil {
		return err
	}
	run := &backupRun{restore: true, file: file}
	c.bk.run, c.bk.err = run, ""
	c.log.Printf("restore: reading %s", file)
	go func() {
		res, err := c.restoreMake(run, path, pass)
		c.Post(func() { c.restoreEnded(run, res, err) })
	}()
	return nil
}

func (c *Core) restoreMake(run *backupRun, path, pass string) (*backupResult, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil {
		run.prog.total.Store(st.Size())
	}
	return c.backupRestore(stopReader{f, &run.stop}, pass, &run.prog)
}

// restoreEnded takes in how the restore run ended: what it brought in by
// kind, and the apps by name.
func (c *Core) restoreEnded(run *backupRun, res *backupResult, err error) {
	last := &ui.BackupLast{Restore: true, At: c.now().Unix(), File: run.file, Ended: backupEnding(err)}
	if res != nil {
		kinds := slices.Clone(backupKinds)
		for _, counts := range []map[string]int{res.Added, res.Skipped, res.Failed} {
			for k := range counts {
				if !slices.Contains(kinds, k) {
					kinds = append(kinds, k)
				}
			}
		}
		slices.Sort(kinds[len(backupKinds):])
		for _, k := range kinds {
			if n := (ui.BackupCount{Kind: k, Count: res.Manifest.Count(k).Count, Added: res.Added[k], Skipped: res.Skipped[k], Failed: res.Failed[k]}); n.Added+n.Skipped+n.Failed > 0 {
				last.Kinds = append(last.Kinds, n)
			}
		}
		name := func(id string) string {
			if a := c.appByID(id); a != nil {
				return cmp.Or(a.M.Name, id)
			}
			for _, a := range res.Manifest.Apps {
				if a.ID == id {
					return cmp.Or(a.Name, id)
				}
			}
			return id
		}
		for _, id := range res.Apps {
			last.Apps = append(last.Apps, name(id))
		}
		for _, id := range res.AppsLeft {
			last.AppsLeft = append(last.AppsLeft, name(id))
		}
		c.log.Printf("restore: %s: added %v, there already %v, not restored %v; apps %v, not %v", run.file, res.Added, res.Skipped, res.Failed, res.Apps, res.AppsLeft)
	}
	if err != nil {
		c.log.Printf("restore: %s: %v", run.file, err)
	}
	c.runEnded(last, err)
}

func (c *Core) runEnded(last *ui.BackupLast, err error) {
	w := &c.bk
	w.run, w.listed, w.last = nil, false, last
	if last.Ended == ui.BackupEndedFailed {
		w.err = backupReason(err, last.Restore)
	}
}

func backupEnding(err error) string {
	switch {
	case err == nil:
		return ui.BackupEndedDone
	case errors.Is(err, errBackupStopped):
		return ui.BackupEndedStopped
	}
	return ui.BackupEndedFailed
}

// backupReason says why a backup could not be written or read, in the
// user's language; an error the Shell already put so stays as it is.
func backupReason(err error, restore bool) string {
	switch {
	case errors.Is(err, errBackupUnread):
		return tr.T("The backup did not read back as it was written, so it was deleted. Try again; if it happens again, the phone's storage may be failing.")
	case errors.Is(err, backup.ErrPassphrase):
		return tr.T("Wrong passphrase")
	case errors.Is(err, backup.ErrDamaged):
		return tr.T("The backup is damaged")
	case errors.Is(err, backup.ErrNotBackup):
		return tr.T("This file is not a Kario backup")
	case errors.Is(err, backup.ErrVersion):
		return tr.T("The backup is of a later version of Kario")
	case errors.Is(err, syscall.ENOSPC) && restore:
		return tr.T("The phone's storage filled up during the restore")
	case errors.Is(err, syscall.ENOSPC):
		return tr.T("The phone's storage filled up; the half-written backup was deleted")
	}
	return err.Error()
}

// backupOpen answers with what the kept backup file holds, read with pass
// off the loop (the key derivation takes a while on a phone).
func (c *Core) backupOpen(file, pass string, reply func(any, error)) {
	path, err := c.backupPath(file)
	if err == nil && c.bk.opening {
		err = errors.New(tr.T("A backup is being opened already"))
	}
	if err != nil {
		reply(c.backupState(), err)
		return
	}
	c.bk.opening = true
	go func() {
		var m backup.Manifest
		f, err := os.Open(path)
		if err == nil {
			var br *backup.Reader
			if br, err = backup.Open(f, pass); err == nil {
				m = br.Manifest()
			}
			f.Close()
		}
		c.Post(func() {
			c.bk.opening = false
			st := c.backupState()
			if err != nil {
				reply(st, errors.New(backupReason(err, true)))
				return
			}
			info := &ui.BackupInfo{File: file, Created: m.Created, Device: m.Device, System: m.System, LeftOut: m.LeftOut, Need: c.restoreNeed(m)}
			for _, k := range m.Kinds {
				info.Kinds = append(info.Kinds, ui.BackupCount{Kind: k.Kind, Count: k.Count, Bytes: k.Bytes})
			}
			for _, a := range m.Apps {
				info.Apps = append(info.Apps, cmp.Or(a.Name, a.ID))
			}
			st.Info = info
			reply(st, nil)
		})
	}()
}

// restoreNeed is the free bytes the restore of the backup m describes may
// take: every kind's and every app's bytes, and the room the system keeps
// for itself (storageRoom). 0 when the storage cannot be read, which the
// restore does not check either.
func (c *Core) restoreNeed(m backup.Manifest) int64 {
	_, total := c.storageRead()
	if total == 0 {
		return 0
	}
	_, keep := storageLevels(total)
	n := int64(keep)
	for _, k := range m.Kinds {
		n += k.Bytes
	}
	for _, a := range m.Apps {
		n += a.Bytes
	}
	return n
}

func (c *Core) backupDelete(file string) error {
	path, err := c.backupPath(file)
	if err != nil {
		return err
	}
	if r := c.bk.run; r != nil && r.file == file {
		return errors.New(tr.T("A backup or a restore is under way already"))
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	statefile.SyncDir(c.backupDir())
	c.bk.listed = false
	c.log.Printf("backup: deleted %s", file)
	return nil
}
