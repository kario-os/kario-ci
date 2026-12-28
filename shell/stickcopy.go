package shell

import (
	"bytes"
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
	"sync/atomic"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/hal/usbhost"
	"github.com/kario-os/kario/ui"
)

// Copies between Files and a USB stick (27-usb-typec.md §2.1): an app's
// file.save may go onto a mounted stick, into a folder the user picks
// there, and a file on a stick may be copied into Files from the picker.
// The app hands the Shell its bytes and gets the answer, never a path on
// the stick.

// fatMaxFile is the largest file FAT32 holds.
const fatMaxFile = 1<<32 - 1

// stickChunk is what a save writes between its checks for an eject or a
// pull-out.
const stickChunk = 1 << 20

// stickPart ends the name of a file being saved on a stick until it is
// whole.
const stickPart = ".part"

// stickNamesMax bounds the " (n)" tried for a name a folder has.
const stickNamesMax = 999

var (
	errStickStopped = errors.New("the stick was ejected or pulled out")
	errFATLimit     = errors.New("FAT32 holds files of at most 4 GiB - 1 byte")
	errFilesLimit   = fmt.Errorf("files are at most %d MB", maxFileBytes>>20)
)

// mountedSticks are the sticks mounted now, by their USB device's name.
func (c *Core) mountedSticks() []*hostDevice {
	h := &c.usb.host
	var out []*hostDevice
	for _, name := range slices.Sorted(maps.Keys(h.devs)) {
		if hd := h.devs[name]; hd.stick != nil && hd.stick.state == stickMounted {
			out = append(out, hd)
		}
	}
	return out
}

// saveWhere asks where an app's file goes while a stick is mounted: into
// Files first, as the question without one does, or onto a stick, into a
// folder picked next. False, asking nothing, without a stick.
func (c *Core) saveWhere(a *App, origin, name string, raw []byte, reply func(any, error)) bool {
	sticks := c.mountedSticks()
	if len(sticks) == 0 {
		return false
	}
	es := []menuEntry{{group: tr.T("Files"), label: tr.T("Save to Files"), run: func() { c.saveToFiles(a, origin, name, raw, reply) }}}
	for _, hd := range sticks {
		st := hd.stick
		e := menuEntry{group: tr.T("USB storage"), label: tr.T("“%s” · %s free", st.label, sizeText(st.free)), find: st.label, run: func() {
			c.saveOnStick(a, origin, name, raw, reply, hd, st, ".")
		}}
		if st.ro {
			e.label = tr.T("“%s” · read-only", st.label)
		}
		es = append(es, e)
	}
	c.pushOverlay(&menuOverlay{title: tr.T("Save “%s” · %s · from %s", name, sizeLabel(int64(len(raw))), c.fileOrigin(a, origin)), entries: es,
		onCancel: func() { reply(nil, errors.New(ui.ErrCancelled)) }})
	return true
}

// stickWritable: the stick is still mounted and not read-only; else the
// phone says why not.
func (c *Core) stickWritable(hd *hostDevice, st *usbStick) bool {
	switch {
	case hd.stick != st || st.state != stickMounted:
		c.showToast(tr.T("“%s” is no longer plugged in.", st.label))
	case st.ro:
		c.showToast(tr.T("“%s” is read-only: the phone cannot save on it.", st.label))
	default:
		return true
	}
	return false
}

// saveOnStick lists the folders in the folder rel of a stick for a save,
// "Save here" first; a folder opens, Esc goes up, from the stick's top
// back to where to save.
func (c *Core) saveOnStick(a *App, origin, name string, raw []byte, reply func(any, error), hd *hostDevice, st *usbStick, rel string) {
	if !c.stickWritable(hd, st) {
		c.askSave(a, origin, name, raw, reply)
		return
	}
	m, dir := c.usb.host.mounter, st.dir
	c.stickOp(func() {
		ents, err := listStick(dir, rel, nil, 0)
		free, total, ferr := m.Statfs(dir)
		c.Post(func() {
			if ferr == nil && hd.stick == st {
				st.free, st.total = free, total
			}
			if err != nil {
				c.log.Printf("usb host: %s: listing a folder: %v", hd.dev.Name, err)
				c.showToast(tr.T("Could not read “%s”.", st.label))
				c.askSave(a, origin, name, raw, reply)
				return
			}
			es := []menuEntry{{label: tr.T("Save here"), run: func() { c.writeOnStick(a, origin, name, raw, reply, hd, st, rel) }}}
			for _, e := range ents {
				if e.dir {
					at := path.Join(rel, e.name)
					es = append(es, menuEntry{label: e.name + "/", find: e.name, run: func() { c.saveOnStick(a, origin, name, raw, reply, hd, st, at) }})
				}
			}
			place := st.label
			if rel != "." {
				place += "/" + rel
			}
			c.pushOverlay(&menuOverlay{title: tr.T("Save “%s” in “%s”", name, place), entries: es,
				onCancel: func() {
					if rel == "." {
						c.askSave(a, origin, name, raw, reply)
						return
					}
					c.saveOnStick(a, origin, name, raw, reply, hd, st, path.Dir(rel))
				}})
		})
	})
}

// writeOnStick saves an app's file in the folder rel of a stick, off the
// loop, the stick's notification saying so meanwhile. The app gets the
// answer a save into Files gives, without an ID: the file is not in Files.
// Not saved, the phone says why and asks again where to save.
func (c *Core) writeOnStick(a *App, origin, name string, raw []byte, reply func(any, error), hd *hostDevice, st *usbStick, rel string) {
	if !c.stickWritable(hd, st) {
		c.askSave(a, origin, name, raw, reply)
		return
	}
	m, dir, fsys, want := c.usb.host.mounter, st.dir, st.vol.FS, stickName(name)
	st.saving = want
	c.stickNotify(hd)
	c.showToast(tr.T("Saving “%s” on “%s”…", want, st.label))
	c.stickOp(func() {
		got, err := stickSave(m, dir, fsys, rel, want, bytes.NewReader(raw), int64(len(raw)), &st.stop)
		free, total, ferr := m.Statfs(dir)
		c.Post(func() {
			gone := hd.stick != st
			if st.saving == want {
				st.saving = ""
			}
			if ferr == nil && !gone {
				st.free, st.total = free, total
			}
			if errors.Is(err, unix.EROFS) && !gone {
				st.ro = true
			}
			if !gone && st.state == stickMounted {
				c.stickNotify(hd)
			}
			if err != nil {
				c.log.Printf("%s: saving a file on USB storage %s: %v", a.M.ID, hd.dev.Name, err)
				c.showToast(stickSaveErr(st, gone, want, err))
				c.askSave(a, origin, name, raw, reply)
				return
			}
			c.log.Printf("%s: saved a file on USB storage %s (%d bytes)", a.M.ID, hd.dev.Name, len(raw))
			c.showToast(tr.T("Saved “%s” on “%s”", got, st.label))
			reply(ui.FileItem{Name: got, Mime: firstNonEmpty(mimeByExt(got), "application/octet-stream"), Size: int64(len(raw)), At: c.now().Unix()}, nil)
		})
	})
}

// stickSaveErr says why a save of name on a stick failed; gone: the stick
// was pulled out.
func stickSaveErr(st *usbStick, gone bool, name string, err error) string {
	switch {
	case gone:
		return tr.T("“%s” was pulled out: “%s” was not saved.", st.label, name)
	case st.state != stickMounted:
		return tr.T("“%s” was ejected: “%s” was not saved.", st.label, name)
	case errors.Is(err, unix.ENOSPC):
		return tr.T("Not enough room on “%s” for “%s”.", st.label, name)
	case errors.Is(err, errFATLimit), errors.Is(err, unix.EFBIG):
		return tr.T("“%s” is larger than 4 GB: a FAT32 stick cannot hold it.", name)
	case errors.Is(err, unix.EROFS):
		return tr.T("“%s” is read-only: the phone cannot save on it.", st.label)
	}
	return tr.T("Could not save “%s” on “%s”.", name, st.label)
}

// stickSave writes size bytes from src as name in the folder rel of the
// stick mounted at dir, whose file system is fsys: as name.part, synced,
// then renamed, " (2)" and on added while the folder has the name. Failing,
// it leaves nothing; stop, once set, ends it at the next chunk. It answers
// the name the file got.
func stickSave(m stickMounter, dir, fsys, rel, name string, src io.Reader, size int64, stop *atomic.Bool) (string, error) {
	if fsys == usbhost.FSVFAT && size > fatMaxFile {
		return "", errFATLimit
	}
	free, _, err := m.Statfs(dir)
	if err != nil {
		return "", err
	}
	if uint64(size) > free {
		return "", fmt.Errorf("%w: %d bytes free, %d to save", unix.ENOSPC, free, size)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	folder, err := root.OpenRoot(rel)
	if err != nil {
		return "", err
	}
	defer folder.Close()
	got, err := stickFreeName(folder, name)
	if err != nil {
		return "", err
	}
	part := got + stickPart
	f, err := folder.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	err = stickWrite(m, f, src, stop)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && stop.Load() {
		err = errStickStopped
	}
	if err == nil {
		err = folder.Rename(part, got)
	}
	if err != nil {
		_ = folder.Remove(part)
		return "", err
	}
	d, err := folder.Open(".")
	if err == nil {
		err = d.Sync()
		d.Close()
	}
	if err != nil {
		_ = folder.Remove(got)
		return "", err
	}
	return got, nil
}

// stickWrite copies src to f a chunk at a time, until stop is set.
func stickWrite(m stickMounter, f *os.File, src io.Reader, stop *atomic.Bool) error {
	buf := make([]byte, stickChunk)
	for {
		if stop.Load() {
			return errStickStopped
		}
		n, err := io.ReadFull(src, buf)
		if n > 0 {
			if _, werr := m.Write(f, buf[:n]); werr != nil {
				return werr
			}
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// stickFreeName is name, or "name (2).ext" and so on as Files' freeName
// gives, while the folder has it or its .part.
func stickFreeName(folder *os.Root, name string) (string, error) {
	got, ext := name, filepath.Ext(name)
	for i := 2; ; i++ {
		taken := false
		for _, n := range []string{got, got + stickPart} {
			_, err := folder.Lstat(n)
			switch {
			case err == nil:
				taken = true
			case !errors.Is(err, fs.ErrNotExist):
				return "", err
			}
		}
		if !taken {
			return got, nil
		}
		if i > stickNamesMax {
			return "", fs.ErrExist
		}
		got = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i, ext)
	}
}

// stickName is name as FAT and exFAT take it: the characters they refuse
// in a name, a control character and "/" become "_", and the dots and
// spaces Windows drops at its end go.
func stickName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`"*/:<>?\|`, r) {
			return '_'
		}
		return r
	}, name)
	return firstNonEmpty(strings.TrimRight(name, ". "), "_")
}

// stickFileOptions are the options of a file in a stick's folder in the
// picker (its left softkey): given to the app, as OK does, or copied into
// Files. Esc goes back to the folder.
func (c *Core) stickFileOptions(ch *stickChoice, hd *hostDevice, st *usbStick, rel string, size int64, listing *menuOverlay) {
	c.pushOverlay(&menuOverlay{title: tr.T("“%s” on “%s”", path.Base(rel), st.label), entries: []menuEntry{
		{label: tr.T("Choose it for “%s”", ch.who), run: func() {
			c.popOverlay(listing)
			c.handStickFile(ch, hd, st, rel)
		}},
		{label: tr.T("Copy into Files"), run: func() { c.copyFromStick(hd, st, rel, size) }},
	}})
}

// copyFromStick copies the file rel of a stick, of size bytes as listed,
// into Files under its own name (" (2)" and on when Files has it), within
// what Files takes from an app; the stick is only read. The phone says how
// it went; the app that asked for a file gets nothing from it.
func (c *Core) copyFromStick(hd *hostDevice, st *usbStick, rel string, size int64) {
	base := path.Base(rel)
	name, nerr := cleanFileName(base)
	why := ""
	switch {
	case hd.stick != st || st.state != stickMounted:
		why = tr.T("“%s” is no longer plugged in.", st.label)
	case c.files.locked:
		why = tr.T("Could not copy “%s” into Files: %v", base, errCredentialLocked())
	case nerr != nil || c.media == nil:
		why = tr.T("Could not copy “%s” into Files.", base)
	case size > maxFileBytes:
		why = tr.T("Files takes files of at most %d MB: “%s” is larger.", maxFileBytes>>20, base)
	default:
		if err := c.storageRoom(uint64(size)); err != nil {
			why = tr.T("Could not copy “%s” into Files: %v", base, err)
		}
	}
	if why != "" {
		c.showToast(why)
		return
	}
	dir, stage := st.dir, c.media.dir
	c.showToast(tr.T("Copying “%s” into Files…", name))
	c.stickOp(func() {
		tmp, err := stickCopyOut(dir, rel, stage)
		c.Post(func() {
			var f *fileItem
			if err == nil {
				if f, err = c.files.addPath(c.files.freeName(name), tmp, "", c.now()); err != nil {
					_ = os.Remove(tmp)
				}
			}
			if err != nil {
				c.log.Printf("usb host: %s: copying a file into Files: %v", hd.dev.Name, err)
				switch {
				case errors.Is(err, errFilesLimit):
					c.showToast(tr.T("Files takes files of at most %d MB: “%s” is larger.", maxFileBytes>>20, base))
				case errors.Is(err, unix.ENOSPC):
					c.showToast(tr.T("Could not copy “%s” into Files: %v", base, c.storageWriteErr(err, uint64(size))))
				default:
					c.showToast(tr.T("Could not copy “%s” into Files.", base))
				}
				return
			}
			c.log.Printf("usb host: %s: a file copied into Files as %s (%d bytes)", hd.dev.Name, f.ID, f.Size)
			c.showToast(tr.T("Copied into Files as “%s”", f.Name))
		})
	})
}

// stickCopyOut copies the file rel of the stick mounted at dir into a
// temporary file in stage, whole on the disk, if Files takes its size.
func stickCopyOut(dir, rel, stage string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	f, err := root.Open(rel)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	switch {
	case err != nil:
		return "", err
	case !info.Mode().IsRegular():
		return "", fmt.Errorf("%s is not a file", path.Base(rel))
	case info.Size() > maxFileBytes:
		return "", errFilesLimit
	}
	tmp, n, err := copyToLibrary(stage, io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return "", err
	}
	if n > maxFileBytes {
		_ = os.Remove(tmp)
		return "", errFilesLimit
	}
	return tmp, nil
}
