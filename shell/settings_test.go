package shell

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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
		raw, _ := json.Marshal(args)
		var got *ui.Msg
		c.broker.handleFor(settings, ui.Msg{T: ui.MsgReq, Req: 1, Cap: capability, Args: raw}, func(m ui.Msg, _ []*os.File) { got = &m })
		for end := time.After(10 * time.Second); got == nil; {
			select {
			case f := <-c.Events():
				f()
			case <-end:
				t.Fatalf("%s %s: no answer", capability, raw)
			}
		}
		return *got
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
