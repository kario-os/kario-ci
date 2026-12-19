package shell

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// A settings.set the flash did not take (the disk full) is refused with the
// write's error, which Settings reads as storage full and asks the system
// about (storage.full: its dialog), and is neither kept nor applied: the
// settings in memory and on the disk, what the renderer draws by (the
// theme's colours, bold text, large text), what the screen reader said,
// the journal and settings.get stay as they were, for the generic set, the
// settings with side effects and settings.set's other paths (standby, data
// saver, location, the default SMS app). A volume key, the Shell's own
// change, still turns the ringer down. With room each goes through.
// Before, every settings.set answered OK, applied its change and kept it
// until the next restart.
func TestSettingNotKeptOnAFullDisk(t *testing.T) {
	t.Cleanup(func() { applyTheme("", false); textBold = false })
	c := snapCore(t)
	logged := &syncBuffer{}
	c.log = log.New(logged, "", 0)
	settings := &App{M: &Manifest{ID: appSettings, Name: "Settings", Permissions: []string{ui.PermSystem}}, running: true, ready: true, out: make(chan outbound, 64)}
	sms := &App{M: &Manifest{ID: "com.example.sms", Name: "Texts", Permissions: []string{ui.PermSMS}}}
	c.apps = append(c.apps, settings, sms)
	c.saveSettings()
	call := func(capability string, args any) ui.Msg {
		t.Helper()
		return askShell(t, c, settings, capability, args)
	}
	dev, _ := DeviceByID("bar-t9")
	seen := func() string {
		f, g := c.Frame(dev), c.settingsGet()
		looks, _ := json.Marshal([]any{f.Theme, f.Zoom, f.Contrast, f.Bold, f.Motion, f.Appearance,
			g["settings"], g["theme_index"], g[ui.SettingAppearancePreset], g["developer"], g["display"], g["roles"], g["backlight"]})
		return fmt.Sprintf("%s %v %v %v %d", looks, colBG, colFG, textBold, len(c.a11y.reader.said))
	}
	onDisk := func() string {
		raw, err := os.ReadFile(c.settingsPath())
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	said := func() []spokenLine { return c.a11y.reader.said }
	sets := []struct {
		what    string
		args    ui.SettingArgs
		journal string
		applied func() bool
	}{
		{"auto-lock", ui.SettingArgs{Key: ui.SettingAutoLock, Value: 30}, "", func() bool { return c.settings.AutoLock == 30 }},
		{"theme", ui.SettingArgs{Key: ui.SettingTheme, Value: 1}, "", func() bool { return colBG == textThemes["light"].bg }},
		{"bold text", ui.SettingArgs{Key: ui.SettingBoldText, Value: 1}, "", func() bool { return textBold }},
		{"large text", ui.SettingArgs{Key: ui.SettingLargeText, Value: 2}, "", func() bool { return c.Frame(dev).Zoom == ui.LargeTextZooms[2] }},
		{"brightness", ui.SettingArgs{Key: ui.SettingBrightness, Value: 30}, "", func() bool { return c.brightness() == 30 }},
		{"developer mode", ui.SettingArgs{Key: ui.SettingDeveloperMode, Value: 1}, "developer mode true", func() bool { return c.settings.DeveloperMode }},
		{"screen reader", ui.SettingArgs{Key: ui.SettingScreenReader, Value: 1}, "", func() bool {
			s := said()
			return len(s) > 0 && s[len(s)-1].text == tr.T("Screen reader on")
		}},
		{"standby exemption", ui.SettingArgs{Key: ui.SettingAppStandbyExempt, Value: 1, Text: "test.still"}, "standby: test.still not held back",
			func() bool { return c.standbyExempt("test.still") }},
		{"data saver", ui.SettingArgs{Key: ui.SettingDataSaver, Value: 1}, "data saver true", func() bool { return c.settings.DataSaver }},
		{"location", ui.SettingArgs{Key: ui.SettingLocation, Value: 0}, "location turned off by the user", func() bool { return c.settings.LocationOff }},
		{"default SMS app", ui.SettingArgs{Key: ui.SettingSMSApp, Text: sms.M.ID}, "default SMS app: " + sms.M.ID,
			func() bool { return c.settings.SMSApp == sms.M.ID }},
	}

	saved := writeSettings
	t.Cleanup(func() { writeSettings = saved })
	writeSettings = func(path string, _ []byte, _ fs.FileMode) error {
		return &fs.PathError{Op: "write", Path: filepath.Join(filepath.Dir(path), ".settings.json.1.tmp"), Err: syscall.ENOSPC}
	}
	before, disk := seen(), onDisk()
	for _, s := range sets {
		m := call(ui.CapSettingsSet, s.args)
		if m.OK || !strings.HasSuffix(m.Err, ": no space left on device") {
			t.Errorf("%s on a full disk: answered %+v", s.what, m)
		}
		if got := seen(); got != before {
			t.Errorf("%s on a full disk: the Shell shows\n%s\nnot\n%s", s.what, got, before)
		}
		if onDisk() != disk {
			t.Errorf("%s on a full disk: the file changed:\n%s", s.what, onDisk())
		}
		if s.journal != "" && strings.Contains(logged.String(), s.journal) {
			t.Errorf("%s on a full disk: the journal has %q", s.what, s.journal)
		}
	}

	c.storage.simFree, c.storage.simTotal = 30<<20, storageSimTotal
	fg := c.fg
	c.fg = settings
	m := call(ui.CapStorageFull, nil)
	c.fg = fg
	var told ui.StorageFullRes
	if err := json.Unmarshal(m.Data, &told); err != nil || !m.OK || !told.Shown {
		t.Errorf("storage.full after a refused setting: %+v", m)
	}
	if o, ok := overlayOf[*confirmOverlay](c); !ok || o.yes != tr.T("Manage storage") {
		t.Errorf("no storage dialog: %+v", c.overlays)
	} else {
		c.popOverlay(o)
	}

	ring := c.settings.RingVolume
	c.volumeKey(false)
	if c.settings.RingVolume >= ring {
		t.Errorf("a volume key on a full disk: the ring volume %v, was %v", c.settings.RingVolume, ring)
	}

	writeSettings = saved
	for _, s := range sets {
		if m := call(ui.CapSettingsSet, s.args); !m.OK || !s.applied() {
			t.Errorf("%s with room: answered %+v, applied %v", s.what, m, s.applied())
		}
		if s.journal != "" && !strings.Contains(logged.String(), s.journal) {
			t.Errorf("%s with room: the journal has no %q", s.what, s.journal)
		}
	}
	var kept sysSettings
	if _, err := statefile.ReadJSON(c.settingsPath(), &kept); err != nil || kept.AutoLock != 30 || kept.Theme != "light" || !kept.A11y.BoldText ||
		!kept.LargerText || kept.Brightness != 30 || !kept.DeveloperMode || !kept.A11y.Reader || !kept.StandbyExempt["test.still"] ||
		!kept.DataSaver || !kept.LocationOff || kept.SMSApp != sms.M.ID {
		t.Fatalf("with room, on the disk %+v (%v)", kept, err)
	}
}

// clone copies every map and pointer of the settings: a settings.set the
// flash did not take puts back what was, and a map shared with the
// settings in force would keep the change.
func TestSettingsCloneSharesNothing(t *testing.T) {
	var fill func(v reflect.Value)
	fill = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Struct:
			for i := range v.NumField() {
				fill(v.Field(i))
			}
		case reflect.Map:
			if v.CanSet() {
				m := reflect.MakeMap(v.Type())
				m.SetMapIndex(reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem())
				v.Set(m)
			}
		case reflect.Pointer:
			if v.CanSet() {
				v.Set(reflect.New(v.Type().Elem()))
			}
		case reflect.Slice:
			if v.CanSet() {
				v.Set(reflect.MakeSlice(v.Type(), 1, 1))
			}
		}
	}
	var shared func(path string, a, b reflect.Value)
	shared = func(path string, a, b reflect.Value) {
		switch a.Kind() {
		case reflect.Struct:
			for i := range a.NumField() {
				shared(path+"."+a.Type().Field(i).Name, a.Field(i), b.Field(i))
			}
		case reflect.Map, reflect.Pointer, reflect.Slice:
			if !a.IsNil() && a.Pointer() == b.Pointer() {
				t.Errorf("%s is shared with the clone", path)
			}
		}
	}
	var s sysSettings
	fill(reflect.ValueOf(&s).Elem())
	shared("settings", reflect.ValueOf(s), reflect.ValueOf(s.clone()))
}

// askShell sends a's request through the broker and runs the Shell's loop
// until it is answered.
func askShell(t *testing.T, c *Core, a *App, capability string, args any) ui.Msg {
	t.Helper()
	raw, _ := json.Marshal(args)
	var got *ui.Msg
	c.broker.handleFor(a, ui.Msg{T: ui.MsgReq, Req: 1, Cap: capability, Args: raw}, func(m ui.Msg, _ []*os.File) { got = &m })
	for end := time.After(raceScale * 10 * time.Second); got == nil; {
		select {
		case f := <-c.Events():
			f()
		case <-end:
			t.Fatalf("%s %s: no answer", capability, raw)
		}
	}
	return *got
}

// A Wi-Fi network's metered choice (wifi.set), a Bluetooth device's access
// to the contacts and its unpairing (bt.set, bt.forget) and the wallpaper
// (wallpaper.set) the flash did not take (the disk full) are refused with
// the write's error, which Settings and Gallery read as storage full, and
// are neither kept nor applied: the settings in memory and on the disk,
// the network the jobs and updates look at, what wifi.state and bt.state
// tell Settings, the device's pairing, the wallpaper's pictures and the
// frames the renderer gets, the journal and the toasts stay as they were.
// Forgetting a network still drops its choice. With room each goes
// through. Before, each answered OK and was in force until the next
// restart, and the old wallpaper's picture was gone even so.
func TestUserChoicesNotKeptOnAFullDisk(t *testing.T) {
	c := snapCore(t)
	logged := &syncBuffer{}
	c.log = log.New(logged, "", 0)
	var toasts []string
	c.onToast = func(s string) { toasts = append(toasts, s) }
	settings := &App{M: &Manifest{ID: appSettings, Name: "Settings", Permissions: []string{ui.PermSystem}}, running: true, ready: true, out: make(chan outbound, 64)}
	gallery := &App{M: &Manifest{ID: "com.phone.gallery", Name: "Gallery"}, system: true, running: true, ready: true, out: make(chan outbound, 64)}
	c.apps = append(c.apps, settings, gallery)
	wifi, bt := newSimWifi(), &simBT{enabled: true}
	if err := wifi.connect("Kario-Guest", ui.WifiArgs{}); err != nil {
		t.Fatal(err)
	}
	bt.addPeer("Car kit", false)
	car := bt.devices[0].Address
	if err := bt.pair(car); err != nil {
		t.Fatal(err)
	}
	c.wifi, c.bt = wifi, bt
	c.renderer, c.frameSurfs = &RendererInfo{Features: []string{"shm"}}, map[string]bool{}
	c.screenDev.Width, c.screenDev.Height = 240, 320
	var photos []*mediaItem
	for _, w := range []int{64, 96} {
		it, err := c.media.add(testJPEG(t, w, w*3/4), "wall.jpg", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		photos = append(photos, it)
	}
	wallpaper := func(it *mediaItem) ui.WallpaperArgs {
		return ui.WallpaperArgs{Media: ui.MediaPrefix + it.ID, Target: ui.WallpaperBoth}
	}
	ok := func(a *App, capability string, args any) {
		t.Helper()
		if m := askShell(t, c, a, capability, args); !m.OK {
			t.Fatalf("%s %+v: %s", capability, args, m.Err)
		}
	}
	ok(settings, ui.CapWifiSet, ui.WifiArgs{SSID: "CMCC-8F2A", Metered: ui.MeteredNo})
	ok(settings, ui.CapBTSet, ui.BTArgs{Address: car, Phonebook: on(true)})
	ok(gallery, ui.CapWallpaperSet, wallpaper(photos[0]))

	frames := func() string {
		var out []FrameImage
		for _, locked := range []bool{false, true} {
			c.keylock = locked
			if f := c.wallpaperFrame(); f != nil {
				out = append(out, *f)
			}
		}
		c.keylock = false
		return fmt.Sprint(out)
	}
	pictures := func() string {
		names, _ := filepath.Glob(filepath.Join(c.cfg.StateDir, "shell", "wallpaper-*"))
		var out []string
		for _, n := range names {
			raw, _ := os.ReadFile(n)
			out = append(out, fmt.Sprintf("%s %x", filepath.Base(n), sha256.Sum256(raw)))
		}
		return strings.Join(out, ", ")
	}
	seen := func() string {
		w, b := askShell(t, c, settings, ui.CapWifiState, nil), askShell(t, c, settings, ui.CapBTState, nil)
		s, _ := json.Marshal(c.settings)
		return fmt.Sprintf("settings %s\nwifi.state %s\nbt.state %s\nthe network looked at %+v, moved %d\nframes %s\npictures %s\ntoasts %q",
			s, w.Data, b.Data, look(t, c), c.radios.meter.moves, frames(), pictures(), toasts)
	}
	onDisk := func() string {
		raw, err := os.ReadFile(c.settingsPath())
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	refused := []struct {
		what    string
		a       *App
		cap     string
		args    any
		journal string
	}{
		{"a network's metered choice", settings, ui.CapWifiSet, ui.WifiArgs{SSID: "Kario-Guest", Metered: ui.MeteredYes}, `wifi: "Kario-Guest" metered: ` + ui.MeteredYes},
		{"a device's access to the contacts", settings, ui.CapBTSet, ui.BTArgs{Address: car, Phonebook: on(false)}, ""},
		{"a device unpaired", settings, ui.CapBTForget, ui.BTArgs{Address: car}, ""},
		{"the wallpaper", gallery, ui.CapWallpaperSet, wallpaper(photos[1]), "wallpaper (both) from " + photos[1].ID},
	}

	saved := writeSettings
	t.Cleanup(func() { writeSettings = saved })
	writeSettings = func(path string, _ []byte, _ fs.FileMode) error {
		return &fs.PathError{Op: "write", Path: filepath.Join(filepath.Dir(path), ".settings.json.1.tmp"), Err: syscall.ENOSPC}
	}
	before, disk := seen(), onDisk()
	for _, r := range refused {
		m := askShell(t, c, r.a, r.cap, r.args)
		if m.OK || !strings.HasSuffix(m.Err, ": no space left on device") {
			t.Errorf("%s on a full disk: answered %+v", r.what, m)
		}
		if got := seen(); got != before {
			t.Errorf("%s on a full disk: the Shell has\n%s\nnot\n%s", r.what, got, before)
		}
		if onDisk() != disk {
			t.Errorf("%s on a full disk: the file changed:\n%s", r.what, onDisk())
		}
		if r.journal != "" && strings.Contains(logged.String(), r.journal) {
			t.Errorf("%s on a full disk: the journal has %q", r.what, r.journal)
		}
	}
	if m := askShell(t, c, settings, ui.CapWifiForget, ui.WifiArgs{SSID: "CMCC-8F2A"}); !m.OK || c.settings.WifiMetered["CMCC-8F2A"] != "" {
		t.Errorf("a network forgotten on a full disk: answered %+v, its choice %q", m, c.settings.WifiMetered["CMCC-8F2A"])
	}

	writeSettings = saved
	oldFrames, oldIdle := frames(), c.settings.WallpaperIdle
	for _, r := range refused {
		ok(r.a, r.cap, r.args)
		if r.journal != "" && !strings.Contains(logged.String(), r.journal) {
			t.Errorf("%s with room: the journal has no %q:\n%s", r.what, r.journal, logged)
		}
	}
	if n := look(t, c); n.Choice != ui.MeteredYes || !n.Metered {
		t.Errorf("metered with room: the network looked at %+v", n)
	}
	var st ui.BTState
	if m := askShell(t, c, settings, ui.CapBTState, nil); json.Unmarshal(m.Data, &st) != nil || len(st.Devices) != 0 {
		t.Errorf("unpaired with room: bt.state %s", m.Data)
	}
	b, _ := os.ReadFile(c.media.path(photos[1]))
	want := fmt.Sprintf("%x", sha256.Sum256(b))
	if p := pictures(); c.settings.WallpaperIdle == oldIdle || strings.Count(p, want) != 2 || strings.Count(p, ",") != 1 {
		t.Errorf("the wallpaper with room: %s and %s, pictures %s", c.settings.WallpaperIdle, c.settings.WallpaperLock, p)
	}
	if frames() == oldFrames || !strings.Contains(strings.Join(toasts, "\n"), tr.T("Set as the %s wallpaper", tr.T("standby and lock screen"))) {
		t.Errorf("the wallpaper with room: frames %s, toasts %q", frames(), toasts)
	}
	var kept sysSettings
	if _, err := statefile.ReadJSON(c.settingsPath(), &kept); err != nil || kept.WifiMetered["Kario-Guest"] != ui.MeteredYes || kept.WifiMetered["CMCC-8F2A"] != "" ||
		len(kept.BTPhonebook) != 0 || kept.WallpaperIdle != c.settings.WallpaperIdle || kept.WallpaperLock != c.settings.WallpaperLock {
		t.Fatalf("with room, on the disk %+v (%v)", kept, err)
	}
}

// A change the user made whose write queues behind one saveSettingsLater
// has still under way after settingsQueueWait waits for its own write: one
// the flash then does not take (the disk full) is refused and not kept,
// one it takes is kept. One whose write has not started settingsKeepWait
// later is taken out of the queue, refused, and never written. Before, a
// write queued past settingsQueueWait was not waited for: the change
// answered OK and stayed in memory whatever became of its write.
func TestSettingWaitsForItsQueuedWrite(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	settings := &App{M: &Manifest{ID: appSettings, Name: "Settings", Permissions: []string{ui.PermSystem}}, running: true, ready: true, out: make(chan outbound, 64)}
	c.apps = append(c.apps, settings)
	c.saveSettings()
	// in closes as the write held enters, open lets it go on.
	type hold struct{ in, open chan struct{} }
	var mu sync.Mutex
	var held *hold
	full := false
	saved := writeSettings
	t.Cleanup(func() { writeSettings = saved })
	writeSettings = func(path string, raw []byte, mode fs.FileMode) error {
		mu.Lock()
		h, f := held, full
		held = nil
		mu.Unlock()
		switch {
		case h != nil:
			close(h.in)
			<-h.open
		case f:
			return &fs.PathError{Op: "write", Path: filepath.Join(filepath.Dir(path), ".settings.json.1.tmp"), Err: syscall.ENOSPC}
		}
		return saved(path, raw, mode)
	}
	// behind holds the write saveSettingsLater queues of the SIM's region
	// region, the writes after it failing or not; open lets it end.
	behind := func(region string, failing bool) (open func()) {
		t.Helper()
		h := &hold{in: make(chan struct{}), open: make(chan struct{})}
		mu.Lock()
		held, full = h, failing
		mu.Unlock()
		c.settings.SimRegion = region
		c.saveSettingsLater()
		select {
		case <-h.in:
		case <-time.After(raceScale * time.Minute):
			t.Fatal("the region's write did not start")
		}
		open = sync.OnceFunc(func() { close(h.open) })
		t.Cleanup(open)
		return open
	}
	// openWhenQueued opens once a write is queued behind the one held.
	openWhenQueued := func(open func()) {
		go func() {
			for end := time.Now().Add(raceScale * time.Minute); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
				c.settingsW.mu.Lock()
				queued := len(c.settingsW.jobs) > 0
				c.settingsW.mu.Unlock()
				if queued {
					break
				}
			}
			open()
		}()
	}
	autoLock := func(v int) ui.Msg {
		t.Helper()
		return askShell(t, c, settings, ui.CapSettingsSet, ui.SettingArgs{Key: ui.SettingAutoLock, Value: float64(v)})
	}
	onDisk := func() sysSettings {
		t.Helper()
		if !c.settingsW.flush(raceScale * time.Minute) {
			t.Fatal("the settings' writer did not end")
		}
		var s sysSettings
		if _, err := statefile.ReadJSON(c.settingsPath(), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	was := c.settings.AutoLock

	openWhenQueued(behind("MX", true))
	if m := autoLock(30); m.OK || !strings.HasSuffix(m.Err, ": no space left on device") || c.settings.AutoLock != was {
		t.Errorf("held past %s, then the disk full: answered %+v, auto-lock %d", settingsQueueWait, m, c.settings.AutoLock)
	}
	if s := onDisk(); s.AutoLock != was || s.SimRegion != "MX" {
		t.Errorf("held past %s, then the disk full: on the disk auto-lock %d, region %q", settingsQueueWait, s.AutoLock, s.SimRegion)
	}

	open := behind("AR", false)
	start := time.Now()
	m := autoLock(60)
	took := time.Since(start)
	open()
	if m.OK || m.Err != tr.T("The phone is still saving an earlier change, so this one was not saved. Try again.") || c.settings.AutoLock != was {
		t.Errorf("held to the end: answered %+v after %s, auto-lock %d", m, took, c.settings.AutoLock)
	}
	if s := onDisk(); s.AutoLock != was || s.SimRegion != "AR" {
		t.Errorf("held to the end: on the disk auto-lock %d, region %q", s.AutoLock, s.SimRegion)
	}

	openWhenQueued(behind("BR", false))
	if m := autoLock(15); !m.OK || c.settings.AutoLock != 15 {
		t.Errorf("held past %s, then written: answered %+v, auto-lock %d", settingsQueueWait, m, c.settings.AutoLock)
	}
	if s := onDisk(); s.AutoLock != 15 || s.SimRegion != "BR" {
		t.Errorf("held past %s, then written: on the disk auto-lock %d, region %q", settingsQueueWait, s.AutoLock, s.SimRegion)
	}
}
