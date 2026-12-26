package shell

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/backup"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/usbshare"
)

// The backups kept on the phone as a trusted computer on the cable sees
// them (docs/44 §4): the folder Backups, over file transfer (MTP) or
// network sharing. The computer copies a backup off the phone, or copies
// one onto it to restore it from Settings; as in every folder, it deletes
// and changes nothing. A copy coming in is the computer's file: it is
// kept only under a name Settings lists, with a header a passphrase may
// open (backup.CheckHeader), and never into the room the system keeps
// for its own state.

const (
	usbBackups = "backups"
	// backupCopyMax bounds a backup a computer copies in; the room left
	// on the phone stops one first.
	backupCopyMax = 1 << 40
	// backupRoomEvery: how many bytes a copy coming in writes between two
	// looks at the room left.
	backupRoomEvery = 16 << 20
	// backupIncoming starts the part file of a copy coming in.
	backupIncoming = ".usb-"
)

// usbBackupList is the Backups folder: the kept backups, as Settings
// lists them; on the loop.
func (c *Core) usbBackupList() []usbshare.Item {
	var out []usbshare.Item
	for _, f := range c.backupFiles() {
		out = append(out, usbshare.Item{Name: f.Name, Size: f.Size, ModTime: time.Unix(f.At, 0)})
	}
	return out
}

// usbBackupOpen opens a kept backup for the computer to copy.
func (c *Core) usbBackupOpen(name string) (io.ReadSeekCloser, usbshare.Item, error) {
	path, err := c.backupPath(name)
	if err != nil {
		return nil, usbshare.Item{}, os.ErrNotExist
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, usbshare.Item{}, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, usbshare.Item{}, err
	}
	return f, usbshare.Item{Name: name, Size: st.Size(), ModTime: st.ModTime()}, nil
}

// roomReader ends a copy coming in before it takes the room the system
// keeps: it asks room every backupRoomEvery bytes.
type roomReader struct {
	r    io.Reader
	room func() error
	left int64
}

func (r *roomReader) Read(p []byte) (int, error) {
	if r.left <= 0 {
		if err := r.room(); err != nil {
			return 0, err
		}
		r.left = backupRoomEvery
	}
	n, err := r.r.Read(p[:min(int64(len(p)), r.left)])
	r.left -= int64(n)
	return n, err
}

// keepingRoom is r, a copy coming in, ended before it takes the room the
// system keeps (roomReader); read off the loop.
func (c *Core) keepingRoom(r io.Reader) io.Reader {
	return &roomReader{r: r, room: func() error {
		return c.onLoop(func() error { return c.storageRoom(backupRoomEvery) })
	}}
}

// usbBackupSave takes in a backup the computer copies (saveBackup).
func (c *Core) usbBackupSave(name string, r io.Reader) (string, error) {
	got, err := c.saveBackup(name, r)
	if err == nil {
		c.log.Printf("usb sharing: the computer added the backup %s", got)
	}
	return got, err
}

// backupNameOK: the phone keeps a backup copied in under the name.
func backupNameOK(name string) bool {
	stem := strings.TrimSpace(strings.TrimSuffix(name, filepath.Ext(name)))
	return strings.EqualFold(filepath.Ext(name), backupExt) && stem != "" && !strings.HasPrefix(stem, ".") &&
		!strings.ContainsAny(stem, `/\`) && len(stem)+len(backupExt) <= maxFileName
}

// saveBackup takes in a backup copied onto the phone (a computer's, or one
// on a stick): written as a part beside the kept backups (which
// backupFiles leaves while the copy runs), its header checked first,
// synced, and renamed once whole under a name no other backup has
// ("name (2).kbak"). It returns that name.
func (c *Core) saveBackup(name string, r io.Reader) (string, error) {
	stem := strings.TrimSpace(strings.TrimSuffix(name, filepath.Ext(name)))
	if !backupNameOK(name) {
		return "", errors.New(tr.T("Backups takes Kario backups (.kbak)"))
	}
	dir := c.backupDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	var part string
	_ = c.onLoop(func() error {
		c.bk.copies++
		part = fmt.Sprintf("%s%d%s%s", backupIncoming, c.bk.copies, backupExt, backupPart)
		if c.bk.incoming == nil {
			c.bk.incoming = map[string]bool{}
		}
		c.bk.incoming[part] = true
		return nil
	})
	got, err := c.copyBackup(filepath.Join(dir, part), stem, r)
	_ = c.onLoop(func() error {
		delete(c.bk.incoming, part)
		return nil
	})
	if err != nil {
		_ = os.Remove(filepath.Join(dir, part))
		return "", err
	}
	statefile.SyncDir(dir)
	return got, nil
}

// copyBackup writes a copy coming in to part and renames it to a free
// name, given on the loop as backup.start gives one.
func (c *Core) copyBackup(part, stem string, r io.Reader) (string, error) {
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	in := c.keepingRoom(r)
	err = backup.CheckHeader(io.TeeReader(in, f))
	switch {
	case errors.Is(err, backup.ErrNotBackup), errors.Is(err, backup.ErrVersion), errors.Is(err, backup.ErrDamaged):
		err = errors.New(backupReason(err, true))
	case err == nil:
		_, err = io.Copy(f, in)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	var got string
	err = c.onLoop(func() error {
		got = stem + backupExt
		for i := 2; c.backupTaken(got); i++ {
			got = fmt.Sprintf("%s (%d)%s", stem, i, backupExt)
		}
		c.bk.listed = false
		return os.Rename(part, filepath.Join(c.backupDir(), got))
	})
	return got, err
}

// backupTaken: a kept backup has the name, or the one being written will;
// on the loop.
func (c *Core) backupTaken(name string) bool {
	if r := c.bk.run; r != nil && !r.restore && r.stick == nil && r.file == name {
		return true
	}
	_, err := os.Lstat(filepath.Join(c.backupDir(), name))
	return !errors.Is(err, os.ErrNotExist)
}
