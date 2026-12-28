package shell

import (
	"cmp"
	"encoding/base64"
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
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/hal/usbhost"
	"github.com/kario-os/kario/ui"
)

// USB storage the user allowed (27-usb-typec.md §2.1): the Shell, which
// runs as root in the system's mount namespace and already decides on
// every device, mounts the stick's first FAT or exFAT partition (the
// whole disk when it has no table) at sandbox.MediaDir/<block device>, on
// a tmpfs of its own there, with nothing on it running, being a device or
// raising privileges, and its files root's alone. No app sees the mount
// (the sandbox lets its copy go); Files lists the stick as a place and
// hands over one file at a time, read-only, as it does its own, and so do
// the system's own pickers (stickChoice). The
// stick's notification ejects it: written out, unmounted, its device
// taken off until it is pulled out. Pulled out without that, it is
// unmounted lazily. All the stick's I/O runs off the loop, one job after
// another (stickOp): a stick can take seconds to answer, or hang.

// Stick states.
const (
	stickFinding  = "finding" // allowed; its disk not seen yet
	stickMounting = "mounting"
	stickMounted  = "mounted"
	stickUnusable = "unusable" // nothing on it the phone opens; said so
	stickEjecting = "ejecting"
	stickEjected  = "ejected"
)

// stickWait: a stick's disk shows within seconds of the allow; a device
// with none by then is a card reader without its card.
const stickWait = 15 * time.Second

// mediaSource is the name of the Shell's tmpfs at the media directory in
// mountinfo: only what is under it is the Shell's to unmount.
const mediaSource = "kario-media"

// stickListMax bounds a folder's listing in the file picker.
const stickListMax = 2000

const stickNotifPrefix = "usb-storage:"

type usbStick struct {
	state string
	since time.Time
	told  bool
	// disk: the disk seen at the last check; dirs: where the mount job may
	// have mounted it (one per partition tried).
	disk string
	dirs []string
	// Once mounted: the block device, where, what it is; the backups in
	// its KarioBackups folder (stickbackup.go).
	part        string
	dir         string
	vol         usbhost.Volume
	ro          bool
	label       string
	free, total uint64
	backups     []stickBackup
	// saving: the file a save writes on it now (stickSave); stop: set
	// when it is ejected or pulled out, read by the save's job.
	saving string
	stop   atomic.Bool
}

// stickMounter is what the Shell asks the kernel for a stick.
type stickMounter interface {
	Mount(source, target, fstype string, flags uintptr, data string) error
	Unmount(target string, flags int) error
	Syncfs(dir string) error
	Statfs(dir string) (free, total uint64, err error)
	// Mounts are the mounts at dir and under it, the deepest first.
	Mounts(dir string) []usbhost.Mount
	// Write writes b to f, a file on a stick.
	Write(f *os.File, b []byte) (int, error)
}

type sysMounter struct{}

func (sysMounter) Mount(source, target, fstype string, flags uintptr, data string) error {
	return unix.Mount(source, target, fstype, flags, data)
}

func (sysMounter) Unmount(target string, flags int) error { return unix.Unmount(target, flags) }

func (sysMounter) Syncfs(dir string) error {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	return unix.Syncfs(fd)
}

func (sysMounter) Statfs(dir string) (uint64, uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	return st.Bavail * uint64(st.Bsize), st.Blocks * uint64(st.Bsize), nil
}

func (sysMounter) Mounts(dir string) []usbhost.Mount {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil
	}
	defer f.Close()
	return usbhost.MountsUnder(f, dir)
}

func (sysMounter) Write(f *os.File, b []byte) (int, error) { return f.Write(b) }

// stickOp runs f off the loop once the sticks' jobs before it are done.
func (c *Core) stickOp(f func()) {
	h := &c.usb.host
	prev, done := h.stickDone, make(chan struct{})
	h.stickDone = done
	go func() {
		defer close(done)
		if prev != nil {
			<-prev
		}
		f()
	}()
}

// ownsMedia: the Shell's tmpfs is mounted at media.
func ownsMedia(ms []usbhost.Mount, media string) bool {
	return slices.ContainsFunc(ms, func(m usbhost.Mount) bool { return m.Dir == media && m.Source == mediaSource })
}

// stickCleanup lets go of the sticks an earlier Shell left mounted (it
// crashed or was stopped): their devices are taken off and asked about
// again. Lazily: a stick pulled out since could hang a sync.
func (c *Core) stickCleanup() {
	m, media, logf := c.usb.host.mounter, c.usb.host.media, c.log.Printf
	c.stickOp(func() {
		ms := m.Mounts(media)
		if !ownsMedia(ms, media) {
			return
		}
		for _, x := range ms {
			if x.Dir == media {
				continue
			}
			if err := m.Unmount(x.Dir, unix.MNT_DETACH); err != nil {
				logf("usb host: %s, left mounted by the Shell before: %v", x.Dir, err)
				continue
			}
			_ = os.Remove(x.Dir)
			logf("usb host: %s (%s), left mounted by the Shell before: let go", x.Dir, x.Source)
		}
	})
}

// stickAllowed starts on a storage device the user allowed.
func (c *Core) stickAllowed(hd *hostDevice) {
	hd.stick = &usbStick{state: stickFinding, since: time.Now(), label: hd.dev.Label()}
	c.showToast(tr.T("Opening “%s”…", hd.dev.Label()))
	c.checkStick(hd)
}

// checkStick runs with checkUSBHost for an allowed stick: once its disk
// is there it is mounted; a mounted one keeps its notification, the way
// to eject it (cleared, it comes back).
func (c *Core) checkStick(hd *hostDevice) {
	st := hd.stick
	switch {
	case st == nil:
		return
	case st.state == stickMounted:
		if c.stickNotif(hd) == nil {
			c.stickNotify(hd)
		}
		return
	case st.state != stickFinding:
		return
	}
	var disk *usbhost.Disk
	for _, d := range usbhost.Disks(hd.dev.Name) {
		if d.Size > 0 {
			disk = &d
			break
		}
	}
	if disk == nil {
		if !st.told && time.Since(st.since) > stickWait {
			st.told = true
			c.log.Printf("usb host: %s: no medium after %s", hd.dev.Name, stickWait)
			c.showToast(tr.T("“%s” shows no storage. If it is a card reader, put the card in.", st.label))
		}
		return
	}
	// The kernel adds the disk, then reads its partition table: the
	// partitions are there by the next check.
	if st.disk != disk.Name {
		st.disk = disk.Name
		return
	}
	parts := []string{disk.Name}
	if len(disk.Parts) > 0 {
		parts = parts[:0]
		for _, p := range disk.Parts {
			parts = append(parts, p.Name)
		}
	}
	h := &c.usb.host
	st.state = stickMounting
	for _, p := range parts {
		st.dirs = append(st.dirs, filepath.Join(h.media, p))
	}
	m, media, ro := h.mounter, h.media, disk.ReadOnly
	c.stickOp(func() {
		r := mountStick(m, media, parts, ro)
		if r.dir != "" {
			r.backups = listStickBackups(r.dir)
		}
		c.Post(func() { c.stickMounted(hd, st, r) })
	})
}

// stickMount is what a mount job did.
type stickMount struct {
	part, dir   string
	vol         usbhost.Volume
	ro          bool
	free, total uint64
	backups     []stickBackup
	// Not mounted: other, the first file system found that the phone
	// does not open; err, what went wrong.
	other string
	err   error
}

// mountStick mounts the first of parts with a file system the phone
// opens, read-only if ro or if the medium refuses writes.
func mountStick(m stickMounter, media string, parts []string, ro bool) stickMount {
	var r stickMount
	for _, p := range parts {
		vol, err := usbhost.Probe(p)
		if err != nil {
			r.err = cmp.Or(r.err, err)
			continue
		}
		if !vol.Opens() {
			r.other = cmp.Or(r.other, vol.FS)
			continue
		}
		if err := ownMedia(m, media); err != nil {
			r.err = err
			return r
		}
		dir := filepath.Join(media, p)
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			r.err = err
			return r
		}
		src := filepath.Join(usbhost.DevDir, p)
		flags, data := usbhost.MountArgs(vol.FS, ro)
		err = m.Mount(src, dir, vol.FS, flags, data)
		if !ro && (errors.Is(err, unix.EROFS) || errors.Is(err, unix.EACCES)) {
			ro = true
			flags, data = usbhost.MountArgs(vol.FS, true)
			err = m.Mount(src, dir, vol.FS, flags, data)
		}
		if err != nil {
			_ = os.Remove(dir)
			r.err = err
			return r
		}
		r = stickMount{part: p, dir: dir, vol: vol, ro: ro}
		r.free, r.total, _ = m.Statfs(dir)
		return r
	}
	return r
}

// ownMedia mounts the Shell's tmpfs at media unless it is there: root's
// alone, and small, as it holds only the sticks' mount points.
func ownMedia(m stickMounter, media string) error {
	if ownsMedia(m.Mounts(media), media) {
		return nil
	}
	if err := os.MkdirAll(media, 0o700); err != nil {
		return err
	}
	return m.Mount(mediaSource, media, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "mode=0700,size=64k")
}

// stickMounted takes a mount job's result on the loop; a stick pulled out
// meanwhile has its lazy unmount queued after the job.
func (c *Core) stickMounted(hd *hostDevice, st *usbStick, r stickMount) {
	name := hd.dev.Name
	if hd.stick != st || c.usb.host.devs[name] != hd {
		return
	}
	if r.dir == "" {
		st.state = stickUnusable
		switch {
		case r.other != "":
			c.log.Printf("usb host: %s: %s, not opened", name, r.other)
			c.showToast(tr.T("“%s” is formatted as %s. The phone opens only FAT32 and exFAT storage.", st.label, r.other))
		case r.err != nil:
			c.log.Printf("usb host: %s: not opened: %v", name, r.err)
			c.showToast(tr.T("Could not open “%s”. It may be damaged: check it on a computer.", st.label))
		default:
			c.log.Printf("usb host: %s: no file system the phone knows", name)
			c.showToast(tr.T("The phone cannot read “%s”: it is not formatted as FAT32 or exFAT.", st.label))
		}
		return
	}
	st.state, st.part, st.dir, st.vol, st.ro, st.free, st.total, st.backups = stickMounted, r.part, r.dir, r.vol, r.ro, r.free, r.total, r.backups
	st.label = firstNonEmpty(r.vol.Label, hd.dev.Label())
	mode := "read-write"
	if r.ro {
		mode = "read-only"
	}
	c.log.Printf("usb host: %s: %s (%s, %s, dirty %v) mounted at %s", name, r.part, r.vol.FS, mode, r.vol.Dirty, r.dir)
	c.stickNotify(hd)
	switch {
	case r.ro:
		c.showToast(tr.T("“%s” is write-protected: the phone opens its files but cannot change them.", st.label))
	case r.vol.Dirty:
		c.showToast(tr.T("“%s” was pulled out without Eject last time. If a file is missing or damaged, check it on a computer.", st.label))
	default:
		c.showToast(tr.T("“%s” is ready: its files are in Files.", st.label))
	}
}

func (c *Core) stickNotif(hd *hostDevice) *notif {
	id := stickNotifPrefix + hd.dev.Name
	if i := slices.IndexFunc(c.notifs, func(n *notif) bool { return n.app == c.sys && n.n.ID == id }); i >= 0 {
		return c.notifs[i]
	}
	return nil
}

// stickNotify puts up the mounted stick's notification, with its free
// space and Eject: a state, not news (no banner or sound; the toast said
// it is ready).
func (c *Core) stickNotify(hd *hostDevice) {
	st := hd.stick
	if n := c.stickNotif(hd); n != nil {
		c.dropNotif(n)
	}
	body := tr.T("%s free of %s. Eject it before pulling it out.", sizeText(st.free), sizeText(st.total))
	if st.saving != "" {
		body = tr.T("Saving “%s”… Do not pull it out.", st.saving)
	}
	c.notifs = append([]*notif{{app: c.sys, at: time.Now(), seen: true, ongoing: true, n: ui.Notification{ID: stickNotifPrefix + hd.dev.Name,
		Title:   tr.T("USB storage “%s”", st.label),
		Body:    body,
		Actions: []ui.Action{{ID: "eject", Label: tr.T("Eject"), Key: "e"}}}}}, c.notifs...)
	c.trimNotifs(c.sys)
	if c.sys != nil {
		c.refreshSystemTop()
	}
}

func (c *Core) stickDropNotif(hd *hostDevice) {
	if n := c.stickNotif(hd); n != nil {
		c.dropNotif(n)
	}
}

// ejectStick ejects the stick of the USB device name (its notification's
// Eject): written out, then unmounted. While a backup is copied to or
// from it, or written onto it, it is not: that may take minutes (docs/44
// §4).
func (c *Core) ejectStick(name string) {
	hd := c.usb.host.devs[name]
	if hd == nil || hd.stick == nil || hd.stick.state != stickMounted {
		return
	}
	st := hd.stick
	if r := c.bk.run; r != nil && r.stick == st {
		c.log.Printf("usb host: %s: not ejected: a backup run uses it", name)
		c.stickNotify(hd)
		why := tr.T("“%s” is in use: a backup is being copied. Eject it once the copy is done, or stop the copy in Settings.", st.label)
		if r.direct {
			why = tr.T("“%s” is in use: a backup is being written to it. Eject it once the backup is done, or stop it in Settings.", st.label)
		}
		c.showToast(why)
		return
	}
	st.state = stickEjecting
	st.stop.Store(true)
	c.stickDropNotif(hd)
	c.log.Printf("usb host: %s: ejecting %s", name, st.dir)
	m, dir := c.usb.host.mounter, st.dir
	c.stickOp(func() {
		err := unmountStick(m, dir)
		c.Post(func() { c.stickEjected(hd, st, err) })
	})
}

func unmountStick(m stickMounter, dir string) error {
	if err := m.Syncfs(dir); err != nil {
		return err
	}
	if err := m.Unmount(dir, 0); err != nil {
		return err
	}
	_ = os.Remove(dir)
	return nil
}

// stickEjected: unmounted, the device goes off until it is pulled out
// (the kernel lets the disk go, nothing mounts it again); still in use or
// failing, the stick stays mounted, its notification back.
func (c *Core) stickEjected(hd *hostDevice, st *usbStick, err error) {
	name := hd.dev.Name
	if hd.stick != st || c.usb.host.devs[name] != hd {
		return
	}
	if err != nil {
		st.state = stickMounted
		st.stop.Store(false)
		c.log.Printf("usb host: %s: eject: %v", name, err)
		c.stickNotify(hd)
		if errors.Is(err, unix.EBUSY) {
			c.showToast(tr.T("“%s” is still in use. Close the app that opened a file on it, then eject again.", st.label))
		} else {
			c.showToast(tr.T("Could not eject “%s”. Wait a moment and eject again.", st.label))
		}
		return
	}
	st.state = stickEjected
	if err := usbhost.Authorize(name, false); err != nil {
		c.log.Printf("usb host: %s: %v", name, err)
	}
	hd.dev.Authorized = false
	hd.state = hostEjected
	c.log.Printf("usb host: %s: ejected; off until unplugged", name)
	c.showToast(tr.T("You can pull out “%s” now.", st.label))
}

// stickGone: the stick was pulled out. What was mounted is let go lazily,
// as an app with one of its files open keeps it until it closes the file;
// a backup being copied to or from it, or written onto it, stops at its
// next chunk.
func (c *Core) stickGone(hd *hostDevice) {
	st := hd.stick
	if st == nil {
		return
	}
	if r := c.bk.run; r != nil && r.stick == st {
		r.pulled = true
		r.stop.Store(true)
	}
	hd.stick = nil
	st.stop.Store(true)
	c.stickDropNotif(hd)
	switch st.state {
	case stickMounting, stickMounted, stickEjecting:
		m, dirs, logf, name := c.usb.host.mounter, st.dirs, c.log.Printf, hd.dev.Name
		c.stickOp(func() {
			for _, d := range dirs {
				if err := m.Unmount(d, unix.MNT_DETACH); err == nil {
					logf("usb host: %s: pulled out; %s let go", name, d)
				}
				_ = os.Remove(d)
			}
		})
	}
	if st.state == stickMounted || st.state == stickEjecting {
		c.showToast(tr.T("“%s” was pulled out without Eject. A file being written to it may be lost: eject it first next time.", st.label))
	}
}

// stickChoice is what a file picker (file.pick, or one of the system's)
// takes from the sticks: the files of types, none larger than max (0: any
// size); title names a folder's menu by the folder. read makes what the
// picker wants of the file picked, opened read-only, in the stick's job
// (its I/O off the loop), and closes the file or hands it on; got takes
// that on the loop; back shows the picker's own menu again. by names who
// picked in the log. who, set by file.pick's picker only, is the app it
// picks for: its files then have options (the left softkey), chosen for
// who or copied into Files.
type stickChoice struct {
	types []string
	max   int64
	by    string
	who   string
	title func(place string) string
	read  func(f *os.File, it ui.FileItem) (any, error)
	got   func(it ui.FileItem, v any, err error)
	back  func()
}

// stickTitle is the title of a stick's folder in a picker for who.
func stickTitle(who string) func(string) string {
	return func(place string) string { return tr.T("Choose a file on “%s” · for “%s”", place, who) }
}

// stickPlaces are a picker's entries for the mounted sticks: each its
// label and free space; picked, it lists its files.
func (c *Core) stickPlaces(ch *stickChoice) []menuEntry {
	h := &c.usb.host
	var es []menuEntry
	for _, name := range slices.Sorted(maps.Keys(h.devs)) {
		hd := h.devs[name]
		st := hd.stick
		if st == nil || st.state != stickMounted {
			continue
		}
		es = append(es, menuEntry{group: tr.T("USB storage"), label: tr.T("“%s” · %s free", st.label, sizeText(st.free)), find: st.label, run: func() {
			c.pickOnStick(ch, hd, st, ".")
		}})
	}
	return es
}

// stickEntry is a folder or a file in a stick's folder.
type stickEntry struct {
	name string
	dir  bool
	size int64
}

// listStick lists the folder rel of the stick mounted at dir: its folders,
// then its files of types, none larger than max (0: any size), each by
// name; not what is hidden (dot files, Windows' own folders).
func listStick(dir, rel string, types []string, max int64) ([]stickEntry, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	des, err := f.ReadDir(stickListMax)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	var out []stickEntry
	for _, d := range des {
		name := d.Name()
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "$") || name == "System Volume Information" {
			continue
		}
		info, err := d.Info()
		switch {
		case err != nil:
		case info.IsDir():
			out = append(out, stickEntry{name: name, dir: true})
		case info.Mode().IsRegular() && (max == 0 || info.Size() <= max) && matchesTypes(&fileItem{Name: name, Mime: mimeByExt(name)}, types):
			out = append(out, stickEntry{name: name, size: info.Size()})
		}
	}
	slices.SortFunc(out, func(a, b stickEntry) int {
		if a.dir != b.dir {
			if a.dir {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name))
	})
	return out, nil
}

// pickOnStick lists the folder rel of a stick in the picker: a folder
// opens, a file goes to the picker; Esc goes up, from the stick's top
// back to the picker's own menu.
func (c *Core) pickOnStick(ch *stickChoice, hd *hostDevice, st *usbStick, rel string) {
	if hd.stick != st || st.state != stickMounted {
		c.showToast(tr.T("“%s” is no longer plugged in.", st.label))
		ch.back()
		return
	}
	m, dir := c.usb.host.mounter, st.dir
	c.stickOp(func() {
		ents, err := listStick(dir, rel, ch.types, ch.max)
		free, total, ferr := m.Statfs(dir)
		c.Post(func() {
			if ferr == nil && hd.stick == st {
				st.free, st.total = free, total
			}
			if err != nil {
				c.log.Printf("usb host: %s: listing a folder: %v", hd.dev.Name, err)
				c.showToast(tr.T("Could not read “%s”.", st.label))
				ch.back()
				return
			}
			var listing *menuOverlay
			var es []menuEntry
			for _, e := range ents {
				at := path.Join(rel, e.name)
				if e.dir {
					es = append(es, menuEntry{label: e.name + "/", find: e.name, run: func() { c.pickOnStick(ch, hd, st, at) }})
					continue
				}
				ent := menuEntry{label: e.name + " · " + sizeLabel(e.size), find: e.name, run: func() { c.handStickFile(ch, hd, st, at) }}
				if ch.who != "" {
					ent.options = func() { c.stickFileOptions(ch, hd, st, at, e.size, listing) }
				}
				es = append(es, ent)
			}
			place := st.label
			if rel != "." {
				place += "/" + rel
			}
			listing = &menuOverlay{title: ch.title(place), entries: es,
				onCancel: func() {
					if rel == "." {
						ch.back()
						return
					}
					c.pickOnStick(ch, hd, st, path.Dir(rel))
				}}
			c.pushOverlay(listing)
		})
	})
}

// handStickFile opens the file rel of a stick read-only for the picker;
// it stays the stick's (no lasting grant: it has no ID in Files).
func (c *Core) handStickFile(ch *stickChoice, hd *hostDevice, st *usbStick, rel string) {
	if hd.stick != st || st.state != stickMounted {
		c.showToast(tr.T("“%s” is no longer plugged in.", st.label))
		ch.back()
		return
	}
	dir := st.dir
	c.stickOp(func() {
		f, it, oerr := openOnStick(dir, rel)
		var v any
		err := oerr
		if err == nil {
			v, err = ch.read(f, it)
		}
		c.Post(func() {
			switch {
			case oerr != nil:
				c.log.Printf("usb host: %s: opening a file: %v", hd.dev.Name, oerr)
				c.showToast(tr.T("Could not read “%s” from “%s”.", it.Name, st.label))
			case err != nil:
				c.log.Printf("usb host: %s: reading a file for %s: %v", hd.dev.Name, ch.by, err)
			default:
				c.log.Printf("%s: picked a file on USB storage %s", ch.by, hd.dev.Name)
			}
			ch.got(it, v, err)
		})
	})
}

// openOnStick opens the file rel of the stick mounted at dir, read-only,
// if it is a regular file.
func openOnStick(dir, rel string) (*os.File, ui.FileItem, error) {
	name := path.Base(rel)
	it := ui.FileItem{Name: name}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, it, err
	}
	defer root.Close()
	f, err := root.Open(rel)
	if err != nil {
		return nil, it, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a file", name)
	}
	if err != nil {
		f.Close()
		return nil, it, err
	}
	it.Mime, it.Size, it.At = firstNonEmpty(mimeByExt(name), "application/octet-stream"), info.Size(), info.ModTime().Unix()
	return f, it, nil
}

// handOnStick is what file.pick gives an app of a file on a stick: the
// file, or with read its bytes.
func handOnStick(f *os.File, it ui.FileItem, read bool) (any, error) {
	if !read {
		return withFiles{data: it, files: []*os.File{f}}, nil
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, ui.MaxFileRead+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > ui.MaxFileRead {
		return nil, fmt.Errorf("“%s” is larger than %d KB to read whole", it.Name, ui.MaxFileRead>>10)
	}
	it.Data = base64.StdEncoding.EncodeToString(raw)
	return it, nil
}

// readOnStick reads a file picked on a stick whole, at most max bytes.
func readOnStick(f *os.File, max int64) ([]byte, error) {
	defer f.Close()
	return readAllLimited(f, max)
}
