package shell

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// The low level is 5% of the partition up to 500 MB, the full one 50 MB or
// half the low one; a level is left only with a quarter of it more free.
func TestStorageLevels(t *testing.T) {
	const mb, gb = 1 << 20, 1 << 30
	for _, tc := range []struct {
		free, total uint64
		before      int
		want        int
	}{
		{600 * mb, 16 * gb, storageOK, storageOK},
		{499 * mb, 16 * gb, storageOK, storageLow},
		{550 * mb, 16 * gb, storageLow, storageLow},
		{626 * mb, 16 * gb, storageLow, storageOK},
		{49 * mb, 16 * gb, storageOK, storageFull},
		{60 * mb, 16 * gb, storageFull, storageFull},
		{63 * mb, 16 * gb, storageFull, storageLow},
		{700 * mb, 16 * gb, storageFull, storageOK},
		{40 * mb, 1 * gb, storageOK, storageLow},
		{20 * mb, 1 * gb, storageOK, storageFull},
	} {
		if got := storageLevelOf(tc.free, tc.total, tc.before); got != tc.want {
			t.Errorf("%d MB free of %d MB after level %d: level %d, want %d", tc.free/mb, tc.total/mb, tc.before, got, tc.want)
		}
	}
}

// storageCore is dataCore with a state directory holding photos, an app's
// data and messages.
func storageCore(t *testing.T) *Core {
	t.Helper()
	c := dataCore(t, "2026-11-29")
	storageFiles(t, c.cfg.StateDir, map[string]int{"media/photos/a.jpg": 3 << 20, "apps/com.example.x/data": 2 << 20, "smsd/log": 1 << 20, "shell/settings.json": 100})
	return c
}

// storageFiles writes under root a file of each size at each path.
func storageFiles(t *testing.T, root string, files map[string]int) {
	t.Helper()
	for p, n := range files {
		p = filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// runEvents runs what comes to the main loop until a storage notice titled
// title is up, for at most wait; false when none is by then.
func runEvents(c *Core, title string, wait time.Duration) bool {
	end := time.After(wait)
	for {
		select {
		case f := <-c.ev:
			f()
			if n := dataNotifs(c, ui.NotifStorage); len(n) > 0 && n[0].Title == title {
				return true
			}
		case <-end:
			return false
		}
	}
}

// Low storage is notified once in Settings' name with what uses the most,
// full storage again saying what is refused; freeing space takes the
// notice away, without a reboot. A notice the user cleared stays away at
// that level, and a partition hovering at the line does not notify again.
func TestStorageNotice(t *testing.T) {
	i18ntest.SetLang(t, "en")
	c := storageCore(t)
	const mb = 1 << 20
	c.SimulateStorage(400*mb, storageSimTotal)
	if c.StorageLevel() != storageLow {
		t.Fatalf("level %d", c.StorageLevel())
	}
	runEvents(c, "Storage running out", 5*time.Second)
	n := dataNotifs(c, ui.NotifStorage)
	if len(n) != 1 || n[0].Title != "Storage running out" || !strings.HasPrefix(n[0].Body, "400.0 MB free of 16.00 GB.") ||
		!strings.Contains(n[0].Body, "Using the most: Photos, videos and music 3.0 MB, Apps and their data 2.0 MB, Messages 1.0 MB.") {
		t.Fatalf("low: %+v", n)
	}
	if c.banner == nil {
		t.Fatal("no banner")
	}

	c.SimulateStorage(30*mb, storageSimTotal)
	runEvents(c, "Storage full", 5*time.Second)
	if n = dataNotifs(c, ui.NotifStorage); len(n) != 1 || n[0].Title != "Storage full" || !strings.Contains(n[0].Body, "apps are not installed until you free space") {
		t.Fatalf("full: %+v", n)
	}

	c.SimulateStorage(55*mb, storageSimTotal)
	if n = dataNotifs(c, ui.NotifStorage); c.StorageLevel() != storageFull || len(n) != 1 || n[0].Title != "Storage full" {
		t.Fatalf("hovering above the full level: level %d, %+v", c.StorageLevel(), n)
	}

	c.SimulateStorage(2000*mb, storageSimTotal)
	if n = dataNotifs(c, ui.NotifStorage); c.StorageLevel() != storageOK || len(n) != 0 {
		t.Fatalf("freed: level %d, %+v", c.StorageLevel(), n)
	}

	c.SimulateStorage(400*mb, storageSimTotal)
	if !runEvents(c, "Storage running out", 5*time.Second) {
		t.Fatal("low again: no notice")
	}
	c.notifs = nil
	c.SimulateStorage(450*mb, storageSimTotal)
	c.SimulateStorage(480*mb, storageSimTotal)
	if runEvents(c, "Storage running out", 200*time.Millisecond) {
		t.Fatalf("notified again at the same level: %+v", dataNotifs(c, ui.NotifStorage))
	}
}

// The partition is read off the state directory's file system, at most
// every storageEvery; a level the count of the use comes back after is
// not notified.
func TestStorageStatfs(t *testing.T) {
	i18ntest.SetLang(t, "en")
	c := storageCore(t)
	free, read := uint64(100<<20), 0
	old := storageStatfs
	storageStatfs = func(dir string) (uint64, uint64, error) {
		if dir != c.cfg.StateDir {
			t.Errorf("read %s", dir)
		}
		read++
		return free, 8 << 30, nil
	}
	t.Cleanup(func() { storageStatfs = old })
	c.checkStorage()
	c.checkStorage()
	if read != 1 || c.StorageLevel() != storageLow {
		t.Fatalf("%d reads, level %d", read, c.StorageLevel())
	}
	free, c.storage.checked = 8<<30, time.Time{}
	c.checkStorage()
	runEvents(c, "Storage running out", 300*time.Millisecond)
	if n := dataNotifs(c, ui.NotifStorage); c.StorageLevel() != storageOK || len(n) != 0 {
		t.Fatalf("freed before the count came: level %d, %+v", c.StorageLevel(), n)
	}
}

// An app that does not fit with the system's reserve left is refused
// before anything is written, saying why; with space freed it installs.
func TestStorageRefusesInstall(t *testing.T) {
	c := loopCore(t, t.TempDir())
	raw, key := devPackage(t, filepath.Join(t.TempDir(), "devstore"), map[string]string{
		"manifest.json": `{"id": "com.example.big", "name": "Big", "runtime": "js", "version": "1.0"}`,
		"main.js":       `phone.ui.render({});`,
	})
	final := filepath.Join(c.cfg.StateDir, "packages", "com.example.big")
	install := func(free uint64) error {
		return c.onLoopThen(func(done func(error)) {
			c.settings.DeveloperMode = true
			if _, err := c.devTrust(key); err != nil {
				done(err)
				return
			}
			c.SimulateStorage(free, storageSimTotal)
			i18ntest.SetLang(t, "en")
			c.devInstall(raw, func(_ string, err error) { done(err) })
		})
	}
	if err := install(storageFullBytes); err == nil || !strings.Contains(err.Error(), "Not enough storage: 50.0 MB free") {
		t.Fatalf("full: %v", err)
	}
	if _, err := os.Stat(final); !os.IsNotExist(err) {
		t.Fatalf("written while full: %v", err)
	}
	if err := install(1 << 30); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(final, "main.js")); err != nil {
		t.Fatal(err)
	}
}

// While smsd holds received messages it could not store, the SMS app
// notifies once that they wait for space, also when the shell learns it
// on subscribing; the notice goes once they are stored.
func TestSMSHeldNotice(t *testing.T) {
	i18ntest.SetLang(t, "en")
	c := storageCore(t)
	msgs := &App{M: &Manifest{ID: appMessages, Name: "Messages"}, out: make(chan outbound, 64)}
	c.apps = append(c.apps, msgs)
	held := func() []ui.Notification {
		var out []ui.Notification
		for _, n := range c.notifs {
			if n.app == msgs && n.n.ID == smsHeldNotif {
				out = append(out, n.n)
			}
		}
		return out
	}
	c.smsEvent(svc.SMSEvent{Event: svc.SMSEventHeld, Held: 1})
	if n := held(); len(n) != 1 || n[0].Title != "Messages waiting" || !strings.Contains(n[0].Body, "once you free some space") {
		t.Fatalf("held: %+v", n)
	}
	c.notifs = nil
	c.smsEvent(svc.SMSEvent{Event: svc.SMSEventHeld, Held: 2})
	if n := held(); len(n) != 0 {
		t.Fatalf("notified again: %+v", n)
	}
	c.smsUnnotified(svc.SMSUnnotifiedRes{Held: 2})
	c.smsEvent(svc.SMSEvent{Event: svc.SMSEventHeld})
	c.smsUnnotified(svc.SMSUnnotifiedRes{Held: 1})
	if n := held(); len(n) != 1 {
		t.Fatalf("held when subscribing: %+v", n)
	}
	c.smsEvent(svc.SMSEvent{Event: svc.SMSEventHeld})
	if n := held(); len(n) != 0 {
		t.Fatalf("stored: %+v", n)
	}
}

// A picture of a multimedia message that does not fit stays with
// phone-smsd: one whose write the partition refused for want of space,
// and one that came while it was full, kept from the system's reserve.
// The partition is read at once, so the status bar's mark and the notice
// come without waiting for the next check, and nothing else is notified.
// They are not tried again while the partition stays full, not even after
// a clean-up of the caches that freed too little; once the level comes
// back they go into the library by themselves, with no new event for
// their messages: phone-smsd hears each one's media: name and the default
// SMS app may see it. So does one waiting when a clean-up frees enough. A
// picture the library refuses for what it is (not a picture, too large)
// is not tried again. Before, a picture that did not fit stayed with
// phone-smsd until something brought its message again (another event for
// it, a restart), and the mark and the notice waited for the next check.
func TestMMSPictureComesOnceThereIsRoom(t *testing.T) {
	i18ntest.SetLang(t, "en")
	c := dataCore(t, "2026-12-25")
	c.log = log.New(testLog(t), "", 0)
	role := &App{M: &Manifest{ID: "com.example.sms", Name: "SMS+", Permissions: []string{ui.PermSMS}, installed: true}}
	c.apps = append(c.apps, role)
	c.settings.SMSApp = role.M.ID
	c.cfg.RunDir = t.TempDir()
	c.broker = &broker{c: c, clients: map[string]*wire.Client{}}
	c.media = openMedia(filepath.Join(c.cfg.StateDir, "media"), "", t.Logf)
	c.sms.up = true
	pictures := map[string][]byte{"s1": picturePNG(16, 12), "s2": picturePNG(12, 16), "s3": picturePNG(8, 8),
		"text": []byte("not a picture"), "huge": []byte("GIF89a\xff\xff\xff\xff\x00\x00\x00")}
	var mu sync.Mutex
	asked := map[string]int{}
	var told []svc.SMSPartArgs
	if _, err := wire.ServeHub(filepath.Join(c.cfg.RunDir, svc.SmsdSock), func(method string, params json.RawMessage) (any, error) {
		var a svc.SMSPartArgs
		_ = json.Unmarshal(params, &a)
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case svc.SMSPart:
			asked[a.ID]++
			return svc.SMSPartRes{Type: "image/png", Data: pictures[a.ID]}, nil
		case svc.SMSPartMedia:
			told = append(told, a)
		}
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	heard := func() (map[string]int, []svc.SMSPartArgs) {
		mu.Lock()
		defer mu.Unlock()
		return maps.Clone(asked), slices.Clone(told)
	}
	// waitFor runs what comes to the loop until done, false after d; done
	// is asked between events too, as phone-smsd hears of a picture moved
	// off the loop.
	waitFor := func(d time.Duration, done func() bool) bool {
		end := time.After(d)
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for !done() {
			select {
			case f := <-c.ev:
				f()
			case <-tick.C:
			case <-end:
				return false
			}
		}
		return true
	}
	wait := func(done func() bool) bool { return waitFor(raceScale*10*time.Second, done) }
	tried := func(ids ...string) func() bool {
		return func() bool {
			a, _ := heard()
			for _, id := range ids {
				if a[id] == 0 {
					return false
				}
			}
			return len(c.sms.importing) == 0
		}
	}
	mms := func(id string) ui.SMS {
		return ui.SMS{ID: id, Thread: "t1", Dir: "in", Peer: "+8613800138000", Name: "Li Lei", Kind: ui.SMSKindMMS, At: time.Now().Unix(),
			Parts: []ui.SMSPart{{Type: "text/plain", Text: "look"}, {Type: "image/png", Name: "a.png", Local: true}}}
	}
	full := func(when string) {
		t.Helper()
		if c.storageMark() != "full" {
			t.Errorf("%s: the status bar's mark %q, want full at once", when, c.storageMark())
		}
		if !wait(func() bool { return len(dataNotifs(c, ui.NotifStorage)) == 1 }) || len(c.notifs) != 1 || c.notifs[0].n.Title != "Storage full" {
			var n []ui.Notification
			for _, x := range c.notifs {
				n = append(n, x.n)
			}
			t.Errorf("%s: notified %+v, want the storage notice only", when, n)
		}
	}
	inLibrary := len(c.media.items)

	c.SimulateStorage(2000<<20, storageSimTotal)
	saved := writePhoto
	t.Cleanup(func() { writePhoto = saved })
	writePhoto = func(path string, _ []byte, _ fs.FileMode) error {
		c.storage.simFree = 30 << 20
		return &fs.PathError{Op: "write", Path: path, Err: syscall.ENOSPC}
	}
	c.smsImportParts(mms("s1"), nil)
	if !wait(tried("s1")) {
		t.Fatal("the picture not tried")
	}
	full("the write refused for want of space")
	for _, id := range []string{"s2", "text", "huge"} {
		c.smsImportParts(mms(id), nil)
	}
	if !wait(tried("s2", "text", "huge")) {
		t.Fatal("the pictures not tried")
	}

	c.SimulateStorage(40<<20, storageSimTotal)
	cleaned := false
	c.storageClean(func(error) { cleaned = true })
	if !wait(func() bool { return cleaned }) {
		t.Fatal("the clean-up did not end")
	}
	waitFor(300*time.Millisecond, func() bool { return false })
	if a, tl := heard(); a["s1"] != 1 || a["s2"] != 1 || len(tl) != 0 || len(c.media.items) != inLibrary {
		t.Errorf("still full: phone-smsd asked %v, told %+v; the library has %d more", a, tl, len(c.media.items)-inLibrary)
	}

	writePhoto = saved
	c.SimulateStorage(2000<<20, storageSimTotal)
	if !wait(func() bool { _, tl := heard(); return len(tl) == 2 }) {
		a, tl := heard()
		t.Fatalf("with room again: phone-smsd asked %v, told %+v; the library has %d more", a, tl, len(c.media.items)-inLibrary)
	}
	a, tl := heard()
	if a["s1"] != 2 || a["s2"] != 2 || a["text"] != 1 || a["huge"] != 1 {
		t.Errorf("phone-smsd asked %v: twice each picture that did not fit, once the others", a)
	}
	for _, x := range tl {
		if it := c.media.get(x.Media); x.Index != 1 || it == nil || !slices.Contains(it.Grants, role.M.ID) || it.Name != "MMS from Li Lei" {
			t.Errorf("phone-smsd told %+v: the library has %+v", x, it)
		}
	}
	if len(c.media.items) != inLibrary+2 || c.storageMark() != "" || len(c.notifs) != 0 {
		t.Errorf("with room again: the library has %d more, the mark %q, %d notices", len(c.media.items)-inLibrary, c.storageMark(), len(c.notifs))
	}

	writePhoto = func(path string, _ []byte, _ fs.FileMode) error {
		c.storage.simFree = 30 << 20
		return errors.New("write " + path + ": disk quota exceeded")
	}
	c.smsImportParts(mms("s3"), nil)
	if !wait(tried("s3")) {
		t.Fatal("the third picture not tried")
	}
	full("over the quota")
	writePhoto = saved
	cleaned = false
	c.storageClean(func(error) { cleaned = true })
	c.storage.simFree = 2000 << 20
	if !wait(func() bool { _, tl := heard(); return cleaned && len(tl) == 3 }) {
		a, tl := heard()
		t.Errorf("after a clean-up that freed enough: phone-smsd asked %v, told %+v", a, tl)
	}
	addedThumbsMade(t, c.media)
}

// Without room for a photo the system camera is not opened, and an app's
// picture is not offered for saving: both say why at once. Before, the
// viewfinder opened and the photo taken failed to save; media.save asked
// the user first. A small partition (QEMU's 256 MB) keeps its own full
// level, not 50 MB.
func TestStorageRefusesPhotos(t *testing.T) {
	c := loopCore(t, t.TempDir())
	total := uint64(storageSimTotal)
	try := func(free uint64, f func(a *App, reply func(any, error))) (err error, replied, overlay bool) {
		_ = c.onLoop(func() error {
			c.SimulateStorage(free, total)
			i18ntest.SetLang(t, "en")
			before := len(c.overlays)
			f(c.appByID("com.test.sys"), func(_ any, e error) { err, replied = e, true })
			overlay = len(c.overlays) > before
			return nil
		})
		return err, replied, overlay
	}
	capture := func(a *App, reply func(any, error)) { c.capturePhoto(a, "", reply) }
	save := func(a *App, reply func(any, error)) { c.savePhoto(a, "", ui.MediaSaveArgs{Src: "gen:sunset"}, reply) }
	for name, f := range map[string]func(*App, func(any, error)){"camera.capture": capture, "media.save": save} {
		if err, replied, overlay := try(30<<20, f); !replied || err == nil || !strings.HasPrefix(err.Error(), "Not enough storage: 30.0 MB free") || overlay {
			t.Errorf("%s while full: replied %v, %v, overlay %v", name, replied, err, overlay)
		}
	}
	if _, _, overlay := try(1<<30, save); !overlay {
		t.Error("media.save with space: no question")
	}
	total = 256 << 20
	if err, _, overlay := try(20<<20, save); !overlay {
		t.Errorf("media.save with 20 of 256 MB free: %v", err)
	}
}

// What uses the space is counted by the state directory's top
// directories, the most first; the shell's own state is the system's.
func TestStorageUse(t *testing.T) {
	i18ntest.SetLang(t, "en")
	c := storageCore(t)
	use := storageUse(c.cfg.StateDir).kinds
	want := []storageShare{{"media", 3 << 20}, {"apps", 2 << 20}, {"messages", 1 << 20}, {"system", 100}}
	if len(use) != len(want) {
		t.Fatalf("%+v", use)
	}
	for i := range want {
		if use[i] != want[i] {
			t.Fatalf("%+v, want %+v", use, want)
		}
	}
}

// The caches are a kind of their own (an app's kario.cache entries, its
// web cache, the photos' thumbnails), and each app is counted over its
// package, data and web directories, its caches among them, the most
// first.
func TestStorageUseByApp(t *testing.T) {
	c := storageCore(t)
	storageFiles(t, c.cfg.StateDir, map[string]int{
		"apps/com.example.x/kario-cache/1": 512 << 10,
		"packages/com.example.x/main.js":   64 << 10,
		"web/com.example.x/cache/blob":     256 << 10,
		"web/com.example.y/local/db":       32 << 10,
		"media/thumbs/a.jpg":               128 << 10,
	})
	use := storageUse(c.cfg.StateDir)
	kinds := []storageShare{{"media", 3 << 20}, {"apps", 2<<20 + 96<<10}, {"messages", 1 << 20}, {"caches", 896 << 10}, {"system", 100}}
	if !slices.Equal(use.kinds, kinds) {
		t.Errorf("kinds %+v, want %+v", use.kinds, kinds)
	}
	apps := []storageApp{{"com.example.x", 2<<20 + 832<<10, 768 << 10}, {"com.example.y", 32 << 10, 0}}
	if !slices.Equal(use.apps, apps) {
		t.Errorf("apps %+v, want %+v", use.apps, apps)
	}
}

// Settings' storage_clean deletes the caches and nothing else: an app's
// kario.cache entries (its index and a put under way stay), the web cache
// of an app with no web process running, the photos' thumbnails; a link
// an app put among its entries, or as its cache directory, is not
// followed. Then it counts again, reads the partition at once (the mark
// and the notice go with the space freed) and keeps what it freed for
// settings.get.
func TestStorageClean(t *testing.T) {
	i18ntest.SetLang(t, "en")
	c := storageCore(t)
	root := c.cfg.StateDir
	storageFiles(t, root, map[string]int{
		"apps/com.example.x/kario-cache/1":            512 << 10,
		"apps/com.example.x/kario-cache/22":           256 << 10,
		"apps/com.example.x/kario-cache/index.sqlite": 8 << 10,
		"apps/com.example.x/kario-cache/3.part":       4 << 10,
		"web/com.example.x/cache/a/b":                 128 << 10,
		"web/com.example.busy/cache/c":                64 << 10,
		"media/thumbs/a.jpg":                          32 << 10,
		"apps/com.example.evil/data":                  1,
	})
	for at, target := range map[string]string{"apps/com.example.x/kario-cache/9": "smsd/log", "apps/com.example.evil/kario-cache": "smsd"} {
		if err := os.Symlink(filepath.Join(root, target), filepath.Join(root, at)); err != nil {
			t.Fatal(err)
		}
	}
	c.webprocs = map[string]*webProc{"com.example.busy": {}}
	c.SimulateStorage(400<<20, storageSimTotal)
	if c.storageMark() != "low" {
		t.Fatalf("mark %q at 400 MB free", c.storageMark())
	}
	answered := false
	if !c.storageSetting(ui.SettingArgs{Key: ui.SettingStorageClean}, func(err error) { answered = err == nil }) {
		t.Fatal("storage_clean not handled")
	}
	c.storage.simFree = 2000 << 20
	for end := time.After(5 * time.Second); !answered; {
		select {
		case f := <-c.ev:
			f()
		case <-end:
			t.Fatal("no answer after 5 s")
		}
	}
	for _, p := range []string{"apps/com.example.x/kario-cache/1", "apps/com.example.x/kario-cache/22", "web/com.example.x/cache", "media/thumbs/a.jpg"} {
		if _, err := os.Lstat(filepath.Join(root, p)); !os.IsNotExist(err) {
			t.Errorf("%s left: %v", p, err)
		}
	}
	for p, n := range map[string]int64{"apps/com.example.x/kario-cache/index.sqlite": 8 << 10, "apps/com.example.x/kario-cache/3.part": 4 << 10,
		"web/com.example.busy/cache/c": 64 << 10, "smsd/log": 1 << 20, "media/photos/a.jpg": 3 << 20, "apps/com.example.x/data": 2 << 20} {
		if info, err := os.Stat(filepath.Join(root, p)); err != nil || info.Size() != n {
			t.Errorf("%s: %v", p, err)
		}
	}
	if info, err := os.Stat(filepath.Join(root, "media", "thumbs")); err != nil || !info.IsDir() {
		t.Errorf("the thumbnails' directory: %v", err)
	}
	v := c.storageView()
	if v.Cleaned == nil || *v.Cleaned != 928<<10 {
		t.Errorf("cleaned %v, want %d", v.Cleaned, 928<<10)
	}
	if !slices.Contains(v.Use, storageShareView{"caches", "Caches", 76 << 10}) {
		t.Errorf("counted again: %+v", v.Use)
	}
	if c.storageMark() != "" || len(dataNotifs(c, ui.NotifStorage)) != 0 {
		t.Errorf("with 2000 MB free: mark %q, %+v", c.storageMark(), dataNotifs(c, ui.NotifStorage))
	}
}

// An app's storage.full with the partition full: it is read at once (the
// status bar's mark), the app in front gets the system's dialog naming it,
// at most once a minute and over no other, whose Manage storage opens
// Settings › Storage; the answer has the sentence for the app's own page.
// An app out of sight gets the sentence only; with space again it says to
// try again.
func TestStorageFullTells(t *testing.T) {
	c := loopCore(t, t.TempDir())
	settings := &App{M: &Manifest{ID: healthApp, Name: "Settings"}, running: true, ready: true, out: make(chan outbound, 64)}
	var a *App
	call := func(from *App) (res ui.StorageFullRes) {
		t.Helper()
		c.storageFull(from, func(v any, err error) {
			if err != nil {
				t.Error(err)
				return
			}
			res = v.(ui.StorageFullRes)
		})
		return res
	}
	const full = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again."
	_ = c.onLoop(func() error {
		i18ntest.SetLang(t, "en")
		a = c.appByID("com.test.sys")
		c.apps, c.fg = append(c.apps, settings), a
		c.storage.simFree, c.storage.simTotal = 30<<20, storageSimTotal
		res := call(a)
		if c.frameStatus().Storage != "full" || !res.Shown || res.Text != full {
			t.Errorf("full: status %q, %+v", c.frameStatus().Storage, res)
		}
		if o, ok := c.overlays[len(c.overlays)-1].(*confirmOverlay); len(c.overlays) != 1 || !ok ||
			!strings.HasPrefix(o.text, "Storage full\n“Sys” could not save: only 30.0 MB free of 16.00 GB.") || o.yes != "Manage storage" {
			t.Errorf("dialog: %+v", c.overlays)
		}
		if res := call(a); res.Shown || res.Text != full || len(c.overlays) != 1 {
			t.Errorf("over its own dialog: %+v, %d dialogs", res, len(c.overlays))
		}
		c.Key(Named(KeyEsc))
		if res := call(a); res.Shown || len(c.overlays) != 0 {
			t.Errorf("again within a minute: %+v", res)
		}
		c.storage.told[a.M.ID] = time.Now().Add(-storageTellEvery)
		if res := call(settings); res.Shown || res.Text != full || len(c.overlays) != 0 {
			t.Errorf("out of sight: %+v", res)
		}
		if res := call(a); !res.Shown || len(c.overlays) != 1 {
			t.Errorf("a minute on: %+v", res)
			return nil
		}
		c.overlayShown[c.overlays[0]] = time.Now().Add(-overlayArmDelay)
		c.Key(Named(KeyEnter))
		if c.fg != settings || len(c.overlays) != 0 {
			t.Errorf("Manage storage: Settings in front %v, %d dialogs", c.fg == settings, len(c.overlays))
		}
		return nil
	})
	opened := false
	for len(settings.out) > 0 {
		m := (<-settings.out).m
		opened = opened || m.T == ui.MsgNotifAction && m.Value == ui.NotifStorage && m.Action == ui.ActionOpen
	}
	if !opened {
		t.Error("Settings was not told to open its storage page")
	}
	_ = c.onLoop(func() error {
		c.storage.simFree = 2000 << 20
		if res := call(a); res.Shown || res.Text != "There is room again (1.95 GB free): try again." || c.storageMark() != "" {
			t.Errorf("freed: mark %q, %+v", c.storageMark(), res)
		}
		return nil
	})
}

// Settings' storage_count answers once the count is done, off the main
// loop, and settings.get then has it by kind with the kinds' names; asks
// while it runs wait for the same count, and one under a minute old
// answers at once.
func TestStorageCount(t *testing.T) {
	i18ntest.SetLang(t, "en")
	c := storageCore(t)
	if v := c.storageView(); v.Use != nil || v.UseAt != nil {
		t.Fatalf("counted before asked: %+v", v)
	}
	answers := 0
	ask := func() {
		t.Helper()
		if !c.storageSetting(ui.SettingArgs{Key: ui.SettingStorageCount}, func(err error) { answers++ }) {
			t.Fatal("storage_count not handled")
		}
	}
	ask()
	ask()
	if answers != 0 {
		t.Fatalf("%d answers before the count", answers)
	}
	end := time.After(5 * time.Second)
	for answers < 2 {
		select {
		case f := <-c.ev:
			f()
		case <-end:
			t.Fatalf("%d answers after 5 s", answers)
		}
	}
	v := c.storageView()
	if v.UseAt == nil || len(v.Use) != 4 || v.Use[0] != (storageShareView{"media", "Photos, videos and music", 3 << 20}) || v.Use[3].Kind != "system" {
		t.Fatalf("counted: %+v", v.Use)
	}
	ask()
	if answers != 3 {
		t.Fatal("a fresh count did not answer at once")
	}
	if c.storageSetting(ui.SettingArgs{Key: ui.SettingStorageCount + "_not"}, nil) {
		t.Fatal("another key handled")
	}
}
