package shell

import (
	"encoding/base64"
	"encoding/binary"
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

	"github.com/kario-os/kario/hal/usbhost"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ui"
)

// fakeMounter stands in for the kernel's mounts: it records what it is
// asked and keeps what is mounted; nothing is mounted for real, so a
// stick's files are what the test writes into its mount point.
type fakeMounter struct {
	mu      sync.Mutex
	calls   []string
	mounted []usbhost.Mount
	// fail, if set, answers a mount instead.
	fail func(target string, flags uintptr) error
	// busy: something has a file open on the stick (umount without
	// MNT_DETACH refuses).
	busy bool
	// free and total, if total is set, are what Statfs says (3 MB of 4 MB
	// if not); write, if set, answers a write to a file on the stick
	// instead (it may hold it).
	free, total uint64
	write       func(f *os.File, b []byte) (int, error)
}

func (m *fakeMounter) Mount(source, target, fstype string, flags uintptr, data string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, mountCall(source, target, fstype, flags, data))
	if m.fail != nil {
		if err := m.fail(target, flags); err != nil {
			return err
		}
	}
	m.mounted = append(m.mounted, usbhost.Mount{Dir: target, Source: source, FS: fstype})
	return nil
}

func mountCall(source, target, fstype string, flags uintptr, data string) string {
	return fmt.Sprintf("mount %s %s %s %#x %s", source, target, fstype, flags, data)
}

func (m *fakeMounter) Unmount(target string, flags int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, fmt.Sprintf("umount %s %d", target, flags))
	i := slices.IndexFunc(m.mounted, func(x usbhost.Mount) bool { return x.Dir == target })
	switch {
	case i < 0:
		return unix.EINVAL
	case m.busy && flags&unix.MNT_DETACH == 0:
		return unix.EBUSY
	}
	m.mounted = slices.Delete(m.mounted, i, i+1)
	return nil
}

func (m *fakeMounter) Syncfs(dir string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "syncfs "+dir)
	return nil
}

func (m *fakeMounter) Statfs(dir string) (uint64, uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.total != 0 {
		return m.free, m.total, nil
	}
	return 3 << 20, 4 << 20, nil
}

func (m *fakeMounter) Write(f *os.File, b []byte) (int, error) {
	m.mu.Lock()
	w := m.write
	m.mu.Unlock()
	if w != nil {
		return w(f, b)
	}
	return f.Write(b)
}

func (m *fakeMounter) room(free, total uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.free, m.total = free, total
}

func (m *fakeMounter) Mounts(dir string) []usbhost.Mount {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []usbhost.Mount
	for _, x := range m.mounted {
		if x.Dir == dir || strings.HasPrefix(x.Dir, dir+"/") {
			out = append(out, x)
		}
	}
	slices.SortStableFunc(out, func(a, b usbhost.Mount) int { return strings.Count(b.Dir, "/") - strings.Count(a.Dir, "/") })
	return out
}

// took is what the mounter was asked since the last took.
func (m *fakeMounter) took() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	got := m.calls
	m.calls = nil
	return got
}

// fatSector is the boot sector of a FAT16 file system labelled label;
// state 1: it was mounted when it was last pulled out.
func fatSector(label string, state byte) []byte {
	b := make([]byte, 512)
	binary.LittleEndian.PutUint16(b[11:], 512)
	b[13], b[16] = 4, 2
	binary.LittleEndian.PutUint16(b[14:], 1)
	binary.LittleEndian.PutUint16(b[17:], 512)
	binary.LittleEndian.PutUint16(b[22:], 32)
	b[37], b[38] = state, 0x29
	copy(b[43:54], fmt.Sprintf("%-11s", label))
	copy(b[54:], "FAT16   ")
	b[510], b[511] = 0x55, 0xaa
	return b
}

func exfatSector() []byte {
	b := make([]byte, 512)
	copy(b[3:], "EXFAT   ")
	b[108], b[109] = 9, 3
	b[510], b[511] = 0x55, 0xaa
	return b
}

func ntfsSector() []byte {
	b := make([]byte, 512)
	copy(b[3:], "NTFS    ")
	b[510], b[511] = 0x55, 0xaa
	return b
}

// disk gives the USB device name a SCSI disk dev, write-protected or not,
// whose first sectors are whole, and partitions whose first sectors are
// parts (none: no partition table); the block devices' nodes are files in
// usbhost.DevDir.
func (s hostSys) disk(name, dev string, ro bool, whole []byte, parts ...[]byte) {
	s.t.Helper()
	dir := filepath.Join(s.root, "devices", "platform", "a600000.usb", "xhci-hcd.0.auto", "usb1", name, name+":1.0", "host0", "target0:0:0", "0:0:0:0", "block", dev)
	blocks := filepath.Join(s.root, "class", "block")
	add := func(name, dir string, attrs map[string]string, first []byte) {
		os.MkdirAll(dir, 0o755)
		for k, v := range attrs {
			os.WriteFile(filepath.Join(dir, k), []byte(v+"\n"), 0o644)
		}
		os.MkdirAll(blocks, 0o755)
		if err := os.Symlink(dir, filepath.Join(blocks, name)); err != nil {
			s.t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(usbhost.DevDir, name), first, 0o600); err != nil {
			s.t.Fatal(err)
		}
	}
	add(dev, dir, map[string]string{"size": "8192", "ro": map[bool]string{true: "1", false: "0"}[ro]}, whole)
	for i, p := range parts {
		n := fmt.Sprintf("%s%d", dev, i+1)
		add(n, filepath.Join(dir, n), map[string]string{"size": "4096", "partition": fmt.Sprint(i + 1)}, p)
	}
}

// noDisks: the kernel let the disks go (the stick was pulled out or taken
// off).
func (s hostSys) noDisks() {
	os.RemoveAll(filepath.Join(s.root, "class", "block"))
}

// stickCore is hostCore with a loop to post to, the device nodes in a
// directory of the test's, and the toasts shown.
func stickCore(t *testing.T) (*Core, hostSys, *fakeMounter, *[]string) {
	c, s := hostCore(t)
	c.ev = make(chan func(), 256)
	c.ime = &imeClient{keypad: ime.T9Pad}
	usbhost.DevDir = t.TempDir()
	t.Cleanup(func() { usbhost.DevDir = "/dev" })
	toasts := &[]string{}
	c.onToast = func(m string) { *toasts = append(*toasts, m) }
	return c, s, c.usb.host.mounter.(*fakeMounter), toasts
}

// settleSticks lets the sticks' jobs end and runs what they posted to the loop
// (meanwhile too: a job may wait for the loop), until nothing more comes.
func settleSticks(t *testing.T, c *Core) {
	t.Helper()
	for range 100 {
		done := c.usb.host.stickDone
		ran := false
		if done != nil {
			hang := time.After(raceScale * 10 * time.Second)
			for waiting := true; waiting; {
				select {
				case <-done:
					waiting = false
				case f := <-c.ev:
					f()
					ran = true
				case <-hang:
					t.Fatal("a stick's job hangs")
				}
			}
		}
		for more := true; more; {
			select {
			case f := <-c.ev:
				f()
				ran = true
			default:
				more = false
			}
		}
		if !ran && c.usb.host.stickDone == done {
			return
		}
	}
	t.Fatal("the sticks' jobs never settle")
}

// allowStick says yes to the question about the stick, and lets the
// Shell's next check find its disk and mount it.
func allowStick(t *testing.T, c *Core) {
	t.Helper()
	p, ok := overlayOf[*confirmOverlay](c)
	if !ok || c.usb.host.prompt == nil {
		t.Fatal("not asked about the stick")
	}
	c.usb.host.prompt.onYes()
	c.popOverlay(p)
	c.checkUSBHost()
	settleSticks(t, c)
}

func stickNotifOf(c *Core, name string) *notif {
	for _, n := range c.notifs {
		if n.app == c.sys && n.n.ID == stickNotifPrefix+name {
			return n
		}
	}
	return nil
}

var stickFlags = uintptr(unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC)

const fatData = "uid=0,gid=0,fmask=0177,dmask=0077,errors=remount-ro,codepage=936,utf8=1,shortname=mixed,flush"

// A stick the user allows is mounted once its disk is there: the Shell's
// tmpfs at the media directory first, then the first partition, as FAT,
// with nothing on it running, being a device or raising privileges and
// its files root's; its own label names it. A notification gives its
// free space and Eject (back if cleared while it is mounted). Files lists
// it as a place with its label and free space, folders first, only the
// files of the types asked for, nothing hidden; a file picked goes to the
// app read whole or as a read-only file, with no lasting grant. Before,
// the phone said it could not open USB storage yet, and mounted nothing.
func TestUSBStickMountedOnceAllowed(t *testing.T) {
	c, s, m, toasts := stickCore(t)
	media := c.usb.host.media
	s.plug("1-2", "Stick", 0, 0x80, 100, [][3]uint8{ifStorage}, false)
	s.disk("1-2", "sda", false, make([]byte, 512), fatSector("KARIO", 0))
	c.startUSBHost()
	settleSticks(t, c)
	allowStick(t, c)
	dir := filepath.Join(media, "sda1")
	want := []string{
		mountCall("kario-media", media, "tmpfs", stickFlags, "mode=0700,size=64k"),
		mountCall(filepath.Join(usbhost.DevDir, "sda1"), dir, usbhost.FSVFAT, stickFlags, fatData),
	}
	if got := m.took(); !slices.Equal(got, want) {
		t.Fatalf("mounted:\n%q\nwant\n%q", got, want)
	}
	st := c.usb.host.devs["1-2"].stick
	if st == nil || st.state != stickMounted || st.label != "KARIO" || st.dir != dir {
		t.Fatalf("the stick: %+v", st)
	}
	if !slices.Equal(*toasts, []string{tr.T("Opening “%s”…", "Stick"), tr.T("“%s” is ready: its files are in Files.", "KARIO")}) {
		t.Errorf("toasts %q", *toasts)
	}
	n := stickNotifOf(c, "1-2")
	if n == nil || n.n.Title != tr.T("USB storage “%s”", "KARIO") || n.n.Body != tr.T("%s free of %s. Eject it before pulling it out.", "3.0 MB", "4.0 MB") ||
		len(n.n.Actions) != 1 || n.n.Actions[0].ID != "eject" || !n.ongoing {
		t.Fatalf("notification %+v", n)
	}
	c.dropNotif(n)
	c.checkUSBHost()
	if stickNotifOf(c, "1-2") == nil {
		t.Error("the notification, cleared, did not come back while the stick is mounted")
	}

	for f, body := range map[string]string{"plan.ics": "BEGIN:VCALENDAR", "notes.txt": "x", ".hidden.ics": "x", "DCIM/a.ics": "x", "System Volume Information/x.ics": "x"} {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o700)
		os.WriteFile(filepath.Join(dir, f), []byte(body), 0o600)
	}
	c.files = openFiles(filepath.Join(t.TempDir(), "files"), t.Logf)
	a := &App{M: &Manifest{ID: "com.test.cal", Name: "Cal"}}
	var got any
	var gotErr error
	replies := 0
	pick := func(args ui.FileArgs) {
		replies = 0
		c.pickFile(a, "", args, func(v any, err error) { got, gotErr = v, err; replies++ })
	}
	pick(ui.FileArgs{Types: []string{"ics"}, Read: true})
	menu, ok := overlayOf[*menuOverlay](c)
	if !ok || len(menu.entries) != 1 || menu.entries[0].group != tr.T("USB storage") || menu.entries[0].label != tr.T("“%s” · %s free", "KARIO", "3.0 MB") {
		t.Fatalf("Files: %+v", menu)
	}
	c.Key(Named(KeyEnter))
	settleSticks(t, c)
	menu, ok = overlayOf[*menuOverlay](c)
	var labels []string
	if ok {
		for _, e := range menu.entries {
			labels = append(labels, e.label)
		}
	}
	if !ok || menu.title != tr.T("Choose a file on “%s” · for “%s”", "KARIO", "Cal") || !slices.Equal(labels, []string{"DCIM/", "plan.ics · " + sizeLabel(15)}) {
		t.Fatalf("the stick's top folder: %+v, %q", menu, labels)
	}
	c.Key(Named(KeyEnter))
	settleSticks(t, c)
	if menu, ok = overlayOf[*menuOverlay](c); !ok || menu.title != tr.T("Choose a file on “%s” · for “%s”", "KARIO/DCIM", "Cal") || len(menu.entries) != 1 {
		t.Fatalf("DCIM: %+v", menu)
	}
	c.Key(Named(KeyEsc))
	settleSticks(t, c)
	c.Key(Named(KeyDown))
	c.Key(Named(KeyEnter))
	settleSticks(t, c)
	it, _ := got.(ui.FileItem)
	if replies != 1 || gotErr != nil || it.Name != "plan.ics" || it.ID != "" || it.Data != base64.StdEncoding.EncodeToString([]byte("BEGIN:VCALENDAR")) {
		t.Fatalf("picked: %d replies, %+v, %v", replies, got, gotErr)
	}
	if len(c.files.Grants) != 0 {
		t.Errorf("a file on the stick granted in Files: %v", c.files.Grants)
	}
	pick(ui.FileArgs{Types: []string{"ics"}})
	c.Key(Named(KeyEnter))
	settleSticks(t, c)
	c.Key(Named(KeyDown))
	c.Key(Named(KeyEnter))
	settleSticks(t, c)
	wf, ok := got.(withFiles)
	if !ok || len(wf.files) != 1 {
		t.Fatalf("picked as a file: %+v, %v", got, gotErr)
	}
	defer wf.files[0].Close()
	if _, err := wf.files[0].Write([]byte("x")); err == nil {
		t.Error("the app's file on the stick is writable")
	}
	pick(ui.FileArgs{})
	c.Key(Named(KeyEnter))
	settleSticks(t, c)
	c.Key(Named(KeyEsc))
	settleSticks(t, c)
	if menu, ok := overlayOf[*menuOverlay](c); !ok || len(menu.entries) != 1 || menu.entries[0].group != tr.T("USB storage") {
		t.Fatalf("Esc at the stick's top: %+v", menu)
	}
	c.Key(Named(KeyEsc))
	if replies != 1 || gotErr == nil || gotErr.Error() != ui.ErrCancelled {
		t.Errorf("cancelled: %d replies, %v", replies, gotErr)
	}
}

// Eject writes the stick out, then unmounts it, and its device goes off:
// the kernel lets the disk go and the Shell does not mount it again until
// it is pulled out and plugged in. Unplugged then, nothing is left to
// unmount, and the phone does not say it was pulled out early. A stick in
// use stays mounted and says so; ejected again once closed, it goes.
func TestUSBStickEject(t *testing.T) {
	c, s, m, toasts := stickCore(t)
	s.plug("1-2", "Stick", 0, 0x80, 100, [][3]uint8{ifStorage}, false)
	s.disk("1-2", "sda", false, make([]byte, 512), fatSector("KARIO", 0))
	c.startUSBHost()
	settleSticks(t, c)
	allowStick(t, c)
	dir := filepath.Join(c.usb.host.media, "sda1")
	m.took()
	m.busy = true
	c.sendNotifAction(stickNotifOf(c, "1-2"), "eject", "")
	settleSticks(t, c)
	if got := m.took(); !slices.Equal(got, []string{"syncfs " + dir, "umount " + dir + " 0"}) {
		t.Fatalf("in use: %q", got)
	}
	if st := c.usb.host.devs["1-2"].stick; st.state != stickMounted || stickNotifOf(c, "1-2") == nil || !s.authorized("1-2") {
		t.Fatalf("in use: %+v, notification %v, authorized %v", st, stickNotifOf(c, "1-2") != nil, s.authorized("1-2"))
	}
	if last := (*toasts)[len(*toasts)-1]; last != tr.T("“%s” is still in use. Close the app that opened a file on it, then eject again.", "KARIO") {
		t.Errorf("in use: toast %q", last)
	}
	m.busy = false
	c.sendNotifAction(stickNotifOf(c, "1-2"), "eject", "")
	settleSticks(t, c)
	if got := m.took(); !slices.Equal(got, []string{"syncfs " + dir, "umount " + dir + " 0"}) {
		t.Fatalf("ejected: %q", got)
	}
	hd := c.usb.host.devs["1-2"]
	if hd.state != hostEjected || hd.stick.state != stickEjected || s.authorized("1-2") || stickNotifOf(c, "1-2") != nil {
		t.Fatalf("ejected: %+v %+v, authorized %v", hd, hd.stick, s.authorized("1-2"))
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("the mount point stayed")
	}
	if last := (*toasts)[len(*toasts)-1]; last != tr.T("You can pull out “%s” now.", "KARIO") {
		t.Errorf("ejected: toast %q", last)
	}
	s.noDisks()
	c.checkUSBHost()
	settleSticks(t, c)
	shown := len(*toasts)
	s.unplug("1-2")
	c.checkUSBHost()
	settleSticks(t, c)
	if got := m.took(); len(got) != 0 || len(*toasts) != shown {
		t.Errorf("pulled out after the eject: %q, toasts %q", got, (*toasts)[shown:])
	}
}

// Pulled out without Eject, the stick is unmounted lazily (an app with a
// file of it open keeps that until it closes it), its mount point and
// notification go, Files no longer lists it, and the phone says to eject
// first next time.
func TestUSBStickPulledOut(t *testing.T) {
	c, s, m, toasts := stickCore(t)
	s.plug("1-2", "Stick", 0, 0x80, 100, [][3]uint8{ifStorage}, false)
	s.disk("1-2", "sda", false, make([]byte, 512), fatSector("KARIO", 0))
	c.startUSBHost()
	settleSticks(t, c)
	allowStick(t, c)
	dir := filepath.Join(c.usb.host.media, "sda1")
	m.took()
	s.unplug("1-2")
	s.noDisks()
	c.checkUSBHost()
	settleSticks(t, c)
	if got := m.took(); !slices.Equal(got, []string{fmt.Sprintf("umount %s %d", dir, unix.MNT_DETACH)}) {
		t.Fatalf("pulled out: %q", got)
	}
	if left := m.Mounts(dir); len(left) != 0 || stickNotifOf(c, "1-2") != nil {
		t.Fatalf("left mounted %v, notification %v", left, stickNotifOf(c, "1-2") != nil)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("the mount point stayed")
	}
	if last := (*toasts)[len(*toasts)-1]; last != tr.T("“%s” was pulled out without Eject. A file being written to it may be lost: eject it first next time.", "KARIO") {
		t.Errorf("toast %q", last)
	}
	c.files = openFiles(filepath.Join(t.TempDir(), "files"), t.Logf)
	var gotErr error
	c.pickFile(&App{M: &Manifest{ID: "com.test.cal", Name: "Cal"}}, "", ui.FileArgs{}, func(_ any, err error) { gotErr = err })
	if gotErr == nil {
		t.Error("Files still lists the stick")
	}
}

// The phone opens FAT and exFAT only: the first partition with either is
// mounted, the whole disk when it has no partition table; a stick with
// none is not mounted, and the phone says what it is in plain words.
func TestUSBStickOnlyFATAndExFAT(t *testing.T) {
	zero := make([]byte, 512)
	for _, tc := range []struct {
		name        string
		whole       []byte
		parts       [][]byte
		mounted, fs string
		data, toast string
	}{
		{"NTFS", zero, [][]byte{ntfsSector()}, "", "", "", tr.T("“%s” is formatted as %s. The phone opens only FAT32 and exFAT storage.", "Stick", "NTFS")},
		{"nothing known", zero, [][]byte{zero}, "", "", "", tr.T("The phone cannot read “%s”: it is not formatted as FAT32 or exFAT.", "Stick")},
		{"NTFS, then FAT", zero, [][]byte{ntfsSector(), fatSector("SECOND", 0)}, "sda2", usbhost.FSVFAT, fatData, tr.T("“%s” is ready: its files are in Files.", "SECOND")},
		{"no partition table", fatSector("WHOLE", 0), nil, "sda", usbhost.FSVFAT, fatData, tr.T("“%s” is ready: its files are in Files.", "WHOLE")},
		{"exFAT", zero, [][]byte{exfatSector()}, "sda1", usbhost.FSExFAT, "uid=0,gid=0,fmask=0177,dmask=0077,errors=remount-ro", tr.T("“%s” is ready: its files are in Files.", "Stick")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s, m, toasts := stickCore(t)
			media := c.usb.host.media
			s.plug("1-2", "Stick", 0, 0x80, 100, [][3]uint8{ifStorage}, false)
			s.disk("1-2", "sda", false, tc.whole, tc.parts...)
			c.startUSBHost()
			settleSticks(t, c)
			allowStick(t, c)
			got := m.took()
			st := c.usb.host.devs["1-2"].stick
			if tc.mounted == "" {
				if len(got) != 0 || st.state != stickUnusable || stickNotifOf(c, "1-2") != nil {
					t.Fatalf("mounted %q, %+v", got, st)
				}
			} else if len(got) != 2 || got[1] != mountCall(filepath.Join(usbhost.DevDir, tc.mounted), filepath.Join(media, tc.mounted), tc.fs, stickFlags, tc.data) {
				t.Fatalf("mounted %q, want %s as %s", got, tc.mounted, tc.fs)
			}
			if last := (*toasts)[len(*toasts)-1]; last != tc.toast {
				t.Errorf("toast %q, want %q", last, tc.toast)
			}
		})
	}
}

// A write-protected stick (its switch) is mounted read-only and the phone
// says so; one that refuses writes when mounted is mounted again
// read-only. One pulled out without Eject last time (its file system
// still marked in use) is mounted, and the phone says to check it.
func TestUSBStickReadOnlyAndDirty(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ro     bool
		refuse bool
		state  byte
		mounts []uintptr
		toast  string
	}{
		{"the switch", true, false, 0, []uintptr{stickFlags | unix.MS_RDONLY}, tr.T("“%s” is write-protected: the phone opens its files but cannot change them.", "KARIO")},
		{"refused writes", false, true, 0, []uintptr{stickFlags, stickFlags | unix.MS_RDONLY}, tr.T("“%s” is write-protected: the phone opens its files but cannot change them.", "KARIO")},
		{"left in use", false, false, 1, []uintptr{stickFlags}, tr.T("“%s” was pulled out without Eject last time. If a file is missing or damaged, check it on a computer.", "KARIO")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s, m, toasts := stickCore(t)
			if tc.refuse {
				m.fail = func(target string, flags uintptr) error {
					if strings.HasSuffix(target, "sda1") && flags&unix.MS_RDONLY == 0 {
						return unix.EROFS
					}
					return nil
				}
			}
			s.plug("1-2", "Stick", 0, 0x80, 100, [][3]uint8{ifStorage}, false)
			s.disk("1-2", "sda", tc.ro, make([]byte, 512), fatSector("KARIO", tc.state))
			c.startUSBHost()
			settleSticks(t, c)
			allowStick(t, c)
			got := m.took()[1:]
			var want []string
			for _, f := range tc.mounts {
				want = append(want, mountCall(filepath.Join(usbhost.DevDir, "sda1"), filepath.Join(c.usb.host.media, "sda1"), usbhost.FSVFAT, f, fatData))
			}
			if !slices.Equal(got, want) {
				t.Fatalf("mounted\n%q\nwant\n%q", got, want)
			}
			if st := c.usb.host.devs["1-2"].stick; st.state != stickMounted || st.ro != (tc.mounts[len(tc.mounts)-1]&unix.MS_RDONLY != 0) {
				t.Fatalf("%+v", st)
			}
			if last := (*toasts)[len(*toasts)-1]; last != tc.toast {
				t.Errorf("toast %q, want %q", last, tc.toast)
			}
		})
	}
}

// Under a PIN lock a stick is neither asked about nor mounted, however
// long it waits; unlocked, it is asked about, and allowed, mounted.
func TestUSBStickWaitsForTheUnlock(t *testing.T) {
	c, s, m, _ := stickCore(t)
	c.lock.pin = true
	c.lockNow("test")
	s.plug("1-2", "Stick", 0, 0x80, 100, [][3]uint8{ifStorage}, false)
	s.disk("1-2", "sda", false, make([]byte, 512), fatSector("KARIO", 0))
	c.startUSBHost()
	for range 3 {
		c.checkUSBHost()
		settleSticks(t, c)
	}
	if got := m.took(); len(got) != 0 || c.usb.host.devs["1-2"].stick != nil || len(c.overlays) != 0 {
		t.Fatalf("locked: mounted %q, stick %+v, overlays %d", got, c.usb.host.devs["1-2"].stick, len(c.overlays))
	}
	c.unlockNow("test")
	c.checkUSBHost()
	allowStick(t, c)
	if got := m.took(); len(got) != 2 || c.usb.host.devs["1-2"].stick.state != stickMounted {
		t.Fatalf("unlocked and allowed: mounted %q", got)
	}
}

// What an earlier Shell left mounted under its tmpfs (it crashed with a
// stick in) is let go as the Shell starts; a media directory that is not
// the Shell's tmpfs (a computer's, in a test) is left alone.
func TestUSBStickLeftMountedAtStart(t *testing.T) {
	c, _, m, _ := stickCore(t)
	media := c.usb.host.media
	m.mounted = []usbhost.Mount{{Dir: media, Source: mediaSource, FS: "tmpfs"}, {Dir: filepath.Join(media, "sdb1"), Source: "/dev/sdb1", FS: usbhost.FSVFAT}}
	c.startUSBHost()
	settleSticks(t, c)
	if got := m.took(); !slices.Equal(got, []string{fmt.Sprintf("umount %s %d", filepath.Join(media, "sdb1"), unix.MNT_DETACH)}) {
		t.Fatalf("at the start: %q", got)
	}
	c, _, m, _ = stickCore(t)
	media = c.usb.host.media
	m.mounted = []usbhost.Mount{{Dir: media, Source: "tmpfs", FS: "tmpfs"}, {Dir: filepath.Join(media, "sdb1"), Source: "/dev/sdb1", FS: usbhost.FSVFAT}}
	c.startUSBHost()
	settleSticks(t, c)
	if got := m.took(); len(got) != 0 {
		t.Fatalf("not the Shell's: %q", got)
	}
}

// The system's own pickers (the contacts import, a VPN configuration, a
// message backup, Bluetooth sending, a page's upload) start with the
// sticks as file.pick does: a mounted stick first, then in it only the
// files of the picker's types, and the one picked is read from the stick,
// not copied into Files. Before, they listed Files alone.

// stickDir is the mount point of a stick holding files, by their paths on
// it.
func stickDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "sda1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// plugStick gives c the stick mounted at dir as allowStick leaves one,
// with the fake mounter: labelled KARIO, the free space the mounter says.
func plugStick(c *Core, dir string) {
	h := &c.usb.host
	h.mounter = &fakeMounter{}
	if h.devs == nil {
		h.devs = map[string]*hostDevice{}
	}
	h.devs["1-2"] = &hostDevice{dev: usbhost.Device{Name: "1-2", Product: "Stick"}, state: hostAllowed,
		stick: &usbStick{state: stickMounted, label: "KARIO", part: "sda1", dir: dir, free: 3 << 20, total: 4 << 20}}
}

// pickOnStickIn picks, in the picker on top, the stick, which comes first,
// and then the file name in the stick's top folder, as Enter does; on runs
// where the menus are (the loop), settle lets the stick's jobs end. It
// gives the folder's title and entries.
func pickOnStickIn(t *testing.T, c *Core, on func(func()), settle func(), name string) (string, []string) {
	t.Helper()
	var err error
	on(func() {
		m, ok := overlayOf[*menuOverlay](c)
		switch {
		case !ok || len(m.entries) == 0:
			err = fmt.Errorf("no picker: %+v", c.overlays)
		case m.entries[0].group != tr.T("USB storage") || m.entries[0].label != tr.T("“%s” · %s free", "KARIO", "3.0 MB"):
			err = fmt.Errorf("the picker does not start with the stick: %+v", m.entries)
		default:
			c.popOverlay(m)
			m.entries[0].run()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	settle()
	var title string
	var labels []string
	on(func() {
		m, ok := overlayOf[*menuOverlay](c)
		if !ok {
			err = fmt.Errorf("no folder of the stick: %+v", c.overlays)
			return
		}
		title = m.title
		for _, e := range m.entries {
			labels = append(labels, e.label)
		}
		i := slices.IndexFunc(m.entries, func(e menuEntry) bool { return e.find == name })
		if i < 0 {
			err = fmt.Errorf("no %s on the stick: %q", name, labels)
			return
		}
		c.popOverlay(m)
		m.entries[i].run()
	})
	if err != nil {
		t.Fatal(err)
	}
	settle()
	return title, labels
}

// onTest runs f at once: without a loop running, the menus are the test's.
func onTest(f func()) { f() }

// settleSticksOnLoop lets the sticks' jobs end, with the loop running,
// and what they posted run.
func settleSticksOnLoop(t *testing.T, c *Core) {
	t.Helper()
	var done chan struct{}
	onLoopIn(t, c, "the sticks' last job", func() { done = c.usb.host.stickDone })
	if done != nil {
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("a stick's job hangs")
		}
	}
	onLoopIn(t, c, "what the stick's job posted", func() {})
}

func TestUSBStickInContactsImport(t *testing.T) {
	mgr := &App{M: &Manifest{ID: appContacts, Name: "Contacts", Permissions: []string{ui.PermContacts}}, running: true}
	c, b := contactsRig(t, mgr)
	c.ev = make(chan func(), 64)
	vcf := "BEGIN:VCARD\r\nFN:Bo\r\nTEL:2\r\nEND:VCARD\r\n"
	plugStick(c, stickDir(t, map[string]string{"friends.vcf": vcf, "notes.txt": "x", ".friends.vcf": vcf}))
	var r answer
	b.dispatchContacts(mgr, req(ui.CapContactsImport, nil), r.reply)
	title, labels := pickOnStickIn(t, c, onTest, func() { settleSticks(t, c) }, "friends.vcf")
	if title != tr.T("Choose a file on “%s” · for “%s”", "KARIO", "Contacts") || !slices.Equal(labels, []string{"friends.vcf · " + sizeLabel(int64(len(vcf)))}) {
		t.Fatalf("the stick: %q, %q", title, labels)
	}
	posted(t, c, func() bool { _, ok := overlayOf[*confirmOverlay](c); return ok })
	confirm(t, c, tr.T("“%s” holds %d new contacts:\n%s\nFrom: %s\nAdd them to Contacts?", "friends.vcf", 1, "Bo", "Contacts")).onYes()
	res, _ := r.data.(ui.ContactsFile)
	if r.n != 1 || r.err != nil || res.File != "friends.vcf" || res.Count != 1 || len(c.contacts()) != 1 {
		t.Fatalf("import: %+v %+v, %d contacts", r, res, len(c.contacts()))
	}
	if len(c.files.Items) != 0 {
		t.Errorf("the vCard went into Files: %+v", c.files.Items)
	}
}

// Esc at the stick's top goes back to the picker's own menu.
func TestUSBStickInVPNImport(t *testing.T) {
	c := vpnCore(t, &fakeVPN{})
	conf := vpnConf(true, "198.51.100.1:51820")
	plugStick(c, stickDir(t, map[string]string{"office.conf": conf, "readme.txt": "x"}))
	var got any
	var gotErr error
	replies := 0
	c.vpnImport(func(v any, err error) { got, gotErr = v, err; replies++ })
	menu, ok := overlayOf[*menuOverlay](c)
	if !ok || len(menu.entries) == 0 || menu.entries[0].group != tr.T("USB storage") {
		t.Fatalf("no stick in the picker: %+v; %d replies, %v", c.overlays, replies, gotErr)
	}
	c.popOverlay(menu)
	menu.entries[0].run()
	settleSticks(t, c)
	if folder, ok := overlayOf[*menuOverlay](c); ok {
		c.popOverlay(folder)
		folder.onCancel()
	}
	if menu, ok := overlayOf[*menuOverlay](c); !ok || menu.title != tr.T("Import a VPN configuration") || replies != 0 {
		t.Fatalf("Esc at the stick's top: %+v; %d replies", c.overlays, replies)
	}
	title, labels := pickOnStickIn(t, c, onTest, func() { settleSticks(t, c) }, "office.conf")
	if title != tr.T("Import a VPN configuration from “%s”", "KARIO") || !slices.Equal(labels, []string{"office.conf · " + sizeLabel(int64(len(conf)))}) {
		t.Fatalf("the stick: %q, %q", title, labels)
	}
	if replies != 1 || gotErr != nil || got == nil || len(c.vpn.st.Profiles) != 1 || c.vpn.st.Profiles[0].Name != "office" {
		t.Fatalf("imported: %d replies, %+v, %v; profiles %+v", replies, got, gotErr, c.vpn.st.Profiles)
	}
	if len(c.files.Items) != 0 {
		t.Errorf("the configuration went into Files: %+v", c.files.Items)
	}
}

func TestUSBStickInMessageRestore(t *testing.T) {
	msgs := &App{M: &Manifest{ID: appMessages, Name: "Messages", Permissions: []string{ui.PermSMS}}, running: true}
	c, b, f := smsRig(t, msgs)
	backup := `<smses><sms address="13800000001" date="1763000000000" type="1" body="from a stick" read="1"/></smses>`
	plugStick(c, stickDir(t, map[string]string{"sms.xml": backup, "photo.jpg": "x"}))
	var r answer
	b.dispatchSMS(msgs, req(ui.CapSMSRestore, nil), r.reply)
	title, labels := pickOnStickIn(t, c, onTest, func() { settleSticks(t, c) }, "sms.xml")
	if title != tr.T("Choose a file on “%s” · for “%s”", "KARIO", "Messages") || !slices.Equal(labels, []string{"sms.xml · " + sizeLabel(int64(len(backup)))}) {
		t.Fatalf("the stick: %q, %q", title, labels)
	}
	confirm(t, c, tr.T("“%s” holds %d messages.\nFrom: %s\nRestore them to Messages? Those already there are left out.", "sms.xml", 1, "Messages")).onYes()
	posted(t, c, func() bool { return r.n > 0 })
	res, _ := r.data.(ui.SMSFile)
	var imported []ui.SMS
	f.with(func() { imported = f.imported })
	if r.err != nil || res.Count != 1 || len(imported) != 1 || imported[0].Text != "from a stick" {
		t.Fatalf("restored %+v, smsd got %+v", r, imported)
	}
	if len(c.files.Items) != 0 {
		t.Errorf("the backup went into Files: %+v", c.files.Items)
	}
}

// A file larger than Bluetooth sends from memory is not offered.
func TestUSBStickInBluetoothSend(t *testing.T) {
	c, _, _, _ := stickCore(t)
	c.files = openFiles(filepath.Join(t.TempDir(), "files"), t.Logf)
	dir := stickDir(t, map[string]string{"song.mp3": "ID3", "film.mp4": ""})
	if err := os.Truncate(filepath.Join(dir, "film.mp4"), maxFileBytes+1); err != nil {
		t.Fatal(err)
	}
	plugStick(c, dir)
	box := &obexState{}
	blue := &simBT{enabled: true, peerBox: box}
	blue.addPeer("Car kit", false)
	if err := blue.pair(blue.devices[0].Address); err != nil {
		t.Fatal(err)
	}
	settings := &App{M: &Manifest{ID: "com.phone.settings", Name: "Settings"}}
	var r answer
	c.pickToSend(settings, blue, *blue.devices[0], r.reply)
	title, labels := pickOnStickIn(t, c, onTest, func() { settleSticks(t, c) }, "song.mp3")
	if title != tr.T("Choose a file on “%s” · for “%s”", "KARIO", "Car kit") || !slices.Equal(labels, []string{"song.mp3 · " + sizeLabel(3)}) {
		t.Fatalf("the stick: %q, %q", title, labels)
	}
	posted(t, c, func() bool { return r.n > 0 })
	box.mu.Lock()
	got := string(box.got["song.mp3"])
	box.mu.Unlock()
	if r.err != nil || got != "ID3" {
		t.Fatalf("sent: %+v; the device got %q", r, got)
	}
}

// The page gets a copy in its web process's uploads folder, as of a file
// in Files, and no grant.
func TestUSBStickInWebUpload(t *testing.T) {
	c := loopCore(t, t.TempDir())
	r := newWebRig(t, c)
	body := "from the stick"
	dir := stickDir(t, map[string]string{"page.txt": body, "photo.jpg": "x"})
	onLoopIn(t, c, "plugging the stick in", func() { plugStick(c, dir) })
	onLoopIn(t, c, "choosing a file", func() {
		c.webChooseFile(r.wv, webMsg{T: "choose-file", View: 1, ID: 1, Types: []string{"text/plain"}})
	})
	title, labels := pickOnStickIn(t, c, func(f func()) { onLoopIn(t, c, "the picker", f) }, func() { settleSticksOnLoop(t, c) }, "page.txt")
	var who string
	grants := 0
	onLoopIn(t, c, "the page's name", func() { who, grants = r.wv.who(), len(c.files.Grants) })
	if title != tr.T("Choose a file on “%s” · for %s", "KARIO", who) || !slices.Equal(labels, []string{"page.txt · " + sizeLabel(int64(len(body)))}) {
		t.Fatalf("the stick: %q, %q", title, labels)
	}
	buf := make([]byte, 1<<16)
	for {
		_ = r.web.SetReadDeadline(time.Now().Add(5 * time.Second))
		n, err := r.web.Read(buf)
		if err != nil {
			t.Fatalf("the page heard of no file: %v", err)
		}
		var m struct {
			T     string   `json:"t"`
			ID    int      `json:"id"`
			Names []string `json:"names"`
		}
		if json.Unmarshal(buf[:n], &m) != nil || m.T != "files" {
			continue
		}
		if m.ID != 1 || !slices.Equal(m.Names, []string{"page.txt"}) {
			t.Fatalf("the page got %s", buf[:n])
		}
		break
	}
	p := filepath.Join(c.webData(r.a), "uploads", "page.txt")
	raw, err := os.ReadFile(p)
	if st, lerr := os.Lstat(p); err != nil || lerr != nil || !st.Mode().IsRegular() || string(raw) != body {
		t.Fatalf("the upload: %q, %v, %v", raw, err, lerr)
	}
	if grants != 0 {
		t.Errorf("a file on the stick granted to the page: %d grants", grants)
	}
}
