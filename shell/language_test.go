package shell

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/phonenum"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// localeCore is a Core with what the language, region and time code needs;
// the process's language and region come back afterwards.
func localeCore(t *testing.T) *Core {
	keepLocale(t)
	t.Setenv("PHONE_LANG", "")
	c := &Core{log: log.New(io.Discard, "", 0), settings: defaultSettings()}
	c.cfg.StateDir = t.TempDir()
	c.sys = &App{M: &Manifest{ID: "system"}, system: true}
	settingsWritten(t, c)
	return c
}

// keepLocale puts the process's language and phonenum's region back when
// t ends: a Shell sets both for the whole process (New, its boot, a
// setting changed). Called before the Shell is made, it runs after the
// Shell's own cleanups.
func keepLocale(t testing.TB) {
	lang, region := i18n.Lang(), phonenum.Default()
	t.Cleanup(func() {
		i18n.SetLang(lang)
		phonenum.SetDefault(region)
	})
}

// settingsWritten has t wait for c's settings before its directory goes:
// what the network says and the battery saver's own turns are written off
// the loop.
func settingsWritten(t testing.TB, c *Core) {
	t.Cleanup(func() {
		if !c.settingsW.flush(raceScale * time.Minute) {
			t.Error("the settings still being written")
		}
	})
}

// What the network says (the SIM's country, the network's zone) is kept
// without waiting for the flash: that write goes off the loop, and a
// setting the user changes meanwhile is written after it, never overtaken
// by the older settings; Shutdown waits for it. Before, the network's
// report wrote the settings on the loop, for nobody
// (TestTheLoopWaitsForTheFlashOnlyForTheUser).
func TestTheNetworkIsHeardWithoutWaitingForTheFlash(t *testing.T) {
	c := localeCore(t)
	held, wrote := make(chan struct{}), make(chan string, 4)
	release := sync.OnceFunc(func() { close(held) })
	saved := writeSettings
	writeSettings = func(path string, raw []byte, perm fs.FileMode) error {
		<-held
		wrote <- string(raw)
		return saved(path, raw, perm)
	}
	t.Cleanup(func() {
		release()
		writeSettings = saved
	})
	heard := make(chan struct{})
	go func() {
		c.networkSays(netInfo{Sim: "ready", SimMCC: "334", NetMCC: "334", NITZ: &nitz{Offset: -6 * 60}})
		close(heard)
	}()
	select {
	case <-heard:
	case <-time.After(10 * time.Second):
		release()
		<-heard
		t.Fatal("the network's report waited for the settings' write")
	}
	if c.settings.SimRegion != "MX" || c.settings.NetZone != "America/Mexico_City" {
		t.Fatalf("kept the SIM's region %q, the network's zone %q", c.settings.SimRegion, c.settings.NetZone)
	}
	time.AfterFunc(100*time.Millisecond, release)
	if err := c.settingsSet(ui.SettingClock24, 0); err != nil || !c.settings.Clock12 {
		t.Fatalf("12-hour clock: %v", err)
	}
	if !c.settingsW.flush(raceScale * time.Minute) {
		t.Fatal("the settings' writes did not end")
	}
	close(wrote)
	var writes []string
	for w := range wrote {
		writes = append(writes, w)
	}
	if n := len(writes); n < 2 || strings.Contains(writes[0], `"clock_12h": true`) || !strings.Contains(writes[n-1], `"clock_12h": true`) {
		t.Fatalf("written out of order:\n%s", strings.Join(writes, "\n"))
	}
	var s sysSettings
	if _, err := statefile.ReadJSON(c.settingsPath(), &s); err != nil || s.SimRegion != "MX" || s.NetZone != "America/Mexico_City" || !s.Clock12 {
		t.Fatalf("on the disk %+v, %v", s, err)
	}
	if !slices.ContainsFunc(c.stopWriters(), func(w stateWriter) bool { return w.name == "settings" }) {
		t.Fatal("Shutdown does not wait for the settings' writes")
	}
}

func TestRegionData(t *testing.T) {
	for mcc, want := range map[string]string{"334": "MX", "46000": "CN", "466": "TW", "214": "ES", "310": "US", "": "", "999": ""} {
		if got := regionByMCC(mcc); got != want {
			t.Errorf("MCC %q: %q, want %q", mcc, got, want)
		}
	}
	if got := regionName("MX", "es"); got != "M\u00e9xico" {
		t.Errorf("Mexico in Spanish: %q", got)
	}
	if got := zoneCity("America/Mexico_City", "es"); got != "Ciudad de M\u00e9xico" {
		t.Errorf("Mexico City in Spanish: %q", got)
	}
	if got := zoneCity("Asia/Shanghai", "zh-Hant"); got != "\u4e0a\u6d77" {
		t.Errorf("Shanghai in Traditional Chinese: %q", got)
	}
	list := regionList("es")
	pos := map[string]int{}
	for i, r := range list {
		pos[r.Code] = i
	}
	// Alemania, Argentina, ..., Islas Åland folded among the I's, Zambia late.
	if !(pos["DE"] < pos["AR"] && pos["AR"] < pos["ES"] && pos["ES"] < pos["ZM"]) || len(list) < 240 {
		t.Errorf("Spanish order: DE %d AR %d ES %d ZM %d of %d", pos["DE"], pos["AR"], pos["ES"], pos["ZM"], len(list))
	}
	if r := regionByCode("MX"); r == nil || r.Zones[0] != "America/Mexico_City" {
		t.Errorf("Mexico's main zone: %+v", r)
	}
	if r := regionByCode("RU"); r == nil || r.Zones[0] != "Europe/Moscow" {
		t.Errorf("Russia's main zone: %+v", r)
	}
}

// Left to the system the region is the SIM's, then the last SIM's, then the
// SKU's, then the default; the language follows it unless the user chose.
func TestAutoRegionAndLanguage(t *testing.T) {
	c := localeCore(t)
	if r, from := c.autoRegion(); r != "CN" || from != "default" || c.languageInForce() != "zh-Hans" {
		t.Fatalf("no SIM, no SKU: %s %s %s", r, from, c.languageInForce())
	}
	c.cfg.SKU.Region = "tw"
	if r, from := c.autoRegion(); r != "TW" || from != "sku" || c.languageInForce() != "zh-Hant" {
		t.Errorf("SKU region: %s %s %s", r, from, c.languageInForce())
	}
	c.networkSays(netInfo{Sim: "ready", SimMCC: "334", NetMCC: "334"})
	if c.region() != "MX" || c.Language() != "es" || c.settings.SimRegion != "MX" {
		t.Errorf("a SIM from Mexico: %s %s %s", c.region(), c.Language(), c.settings.SimRegion)
	}
	c.networkSays(netInfo{Sim: "absent"})
	if r, from := c.autoRegion(); r != "MX" || from != "sim" {
		t.Errorf("the last SIM's: %s %s", r, from)
	}
	c.settings.Language = "en"
	if c.languageInForce() != "en" {
		t.Error("the user's language")
	}
	c.settings.Language, c.settings.Region = "", "AR"
	if c.region() != "AR" || c.languageInForce() != "es" {
		t.Errorf("the user's region: %s %s", c.region(), c.languageInForce())
	}
	t.Setenv("PHONE_LANG", "en")
	if c.languageInForce() != "en" {
		t.Error("PHONE_LANG stands for the automatic language")
	}
}

func TestAutoZone(t *testing.T) {
	c := localeCore(t)
	zone := func(n netInfo) string {
		c.locale.net, c.locale.netKnown = n, true
		loc, _ := c.autoZone()
		return loc.String()
	}
	for _, x := range []struct {
		n    netInfo
		want string
	}{
		{netInfo{SimMCC: "334", NetMCC: "334", NITZ: &nitz{Offset: -360}}, "America/Mexico_City"},
		{netInfo{SimMCC: "334", NetMCC: "334", NITZ: &nitz{Offset: -300}}, "America/Cancun"},
		{netInfo{SimMCC: "460", NetMCC: "460", NITZ: &nitz{Offset: 480}}, "Asia/Shanghai"},
		{netInfo{SimMCC: "460", NetMCC: "", NITZ: &nitz{Offset: 540}}, "Etc/GMT-9"},
		{netInfo{SimMCC: "460", NetMCC: "214"}, "Europe/Madrid"},
		{netInfo{SimMCC: "460"}, "Asia/Shanghai"},
	} {
		if got := zone(x.n); got != x.want {
			t.Errorf("%+v %+v: %s, want %s", x.n, x.n.NITZ, got, x.want)
		}
	}
	if got := fixedZone(330).String(); got != "UTC+05:30" {
		t.Errorf("a half-hour offset: %s", got)
	}
	c.settings.Zone = "Europe/Lisbon"
	if loc, from := c.zoneInForce(); loc.String() != "Europe/Lisbon" || from != "user" {
		t.Errorf("the user's zone: %s %s", loc, from)
	}
	c.applyZone()
	if c.zone().String() != "Europe/Lisbon" || c.zoneName() != "Europe/Lisbon" || c.now().Location().String() != "Europe/Lisbon" {
		t.Errorf("in force: %s %s %s", c.zone(), c.zoneName(), c.now().Location())
	}
}

// A zone change on the loop while other goroutines read the time (the log,
// servers, helpers) leaves the process's time.Local alone: written, it is a
// data race that go test -race reports.
func TestZoneChangeWhileOthersReadTheTime(t *testing.T) {
	c := localeCore(t)
	local := time.Local
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				_ = time.Now().Format(time.Kitchen) + c.clockText(c.now())
			}
		}
	}()
	for _, z := range []string{"Europe/Lisbon", "Asia/Tokyo", "America/Mexico_City", "Asia/Shanghai"} {
		c.settings.Zone = z
		c.applyZone()
		if c.zoneName() != z {
			t.Errorf("zone in force %s, want %s", c.zoneName(), z)
		}
	}
	close(stop)
	<-done
	if time.Local != local {
		t.Errorf("the process's time.Local was replaced with %s", time.Local)
		time.Local = local
	}
}

// Dates and times in each language, in the zone in force.
func TestDateAndClock(t *testing.T) {
	c := localeCore(t)
	c.locale.zone.Store(time.UTC)
	at := time.Date(2026, 11, 12, 21, 41, 0, 0, time.UTC)
	for lang, want := range map[string][2]string{
		"zh-Hans": {"11\u670812\u65e5 \u661f\u671f\u56db", "\u4e0b\u53489:41"},
		"zh-Hant": {"11\u670812\u65e5 \u661f\u671f\u56db", "\u4e0b\u53489:41"},
		"en":      {"Thursday, November 12", "9:41 PM"},
		"es":      {"jueves, 12 de noviembre", "9:41 p. m."},
	} {
		i18n.SetLang(lang)
		c.settings.Clock12 = true
		if d, h := dateText(at), c.clockText(at); d != want[0] || h != want[1] {
			t.Errorf("%s: %q %q, want %q %q", lang, d, h, want[0], want[1])
		}
		c.settings.Clock12 = false
		if h := c.clockText(at); h != "21:41" {
			t.Errorf("%s 24-hour: %q", lang, h)
		}
	}
	mx, _ := time.LoadLocation("America/Mexico_City")
	c.locale.zone.Store(mx)
	if h := c.clockText(at); h != "15:41" {
		t.Errorf("in Mexico City: %q", h)
	}
}

func TestManifestLocalize(t *testing.T) {
	m := &Manifest{Name: "\u5929\u6c14", Desc: "\u9884\u62a5", Permissions: []string{"location"},
		Purposes: map[string]string{"location": "\u5b9a\u4f4d"},
		Settings: []ui.AppSetting{{Key: "units", Title: "\u5355\u4f4d", Type: "choice", Choices: []string{"c", "f"}}},
		Commands: []AppCommand{{ID: "today", Label: "\u4eca\u5929"}},
		Intents:  []IntentDecl{{Action: "pay", Label: "\u4ed8\u6b3e"}},
		Locales: map[string]i18n.AppText{
			"en": {Name: "Weather", Description: "Forecasts", Purposes: map[string]string{"location": "Your city's weather"},
				Settings: map[string]i18n.SettingText{"units": {Title: "Units", Choices: []string{"Celsius", "Fahrenheit"}}},
				Commands: map[string]string{"today": "Today"}, Intents: map[string]string{"pay": "Pay"}},
			"es": {Name: "Clima", Settings: map[string]i18n.SettingText{"units": {Title: "Unidades"}}},
		}}
	if err := i18n.CheckAppText(m.Lang, m.Locales, m.textRules()); err != nil {
		t.Fatal(err)
	}
	m.localize("es")
	if m.Name != "Clima" || m.Desc != "Forecasts" || m.Settings[0].Title != "Unidades" || m.Purposes["location"] != "Your city's weather" ||
		m.Commands[0].Label != "Today" || m.Intents[0].Label != "Pay" {
		t.Errorf("Spanish, English where it has none: %+v", m)
	}
	if got := strings.Join(m.ChoiceLabels("units", "es"), " "); got != "Celsius Fahrenheit" || m.Settings[0].Choices[0] != "c" {
		t.Errorf("choice labels %q, values %v", got, m.Settings[0].Choices)
	}
	m.localize("zh-Hant")
	if m.Name != "\u5929\u6c14" || m.Settings[0].Title != "\u5355\u4f4d" || m.ChoiceLabels("units", "zh-Hant") != nil {
		t.Errorf("back to the manifest's own: %+v", m)
	}
}

// The system image's manifests: valid locales, and every app's name in each
// language offered (Snake and Music are translated in their own pass).
func TestSystemManifestLocales(t *testing.T) {
	if !alone(t) {
		return
	}
	paths, _ := filepath.Glob(filepath.Join("..", "apps", "*", "manifest.json"))
	if len(paths) < 10 {
		t.Fatalf("%d manifests", len(paths))
	}
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		m := &Manifest{}
		if err := json.Unmarshal(raw, m); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		r := m.textRules()
		// Settings' commands are its rows, titled as settings are.
		r.MaxCommand = r.MaxTitle
		if err := i18n.CheckAppText(m.Lang, m.Locales, r); err != nil {
			t.Errorf("%s: %v", p, err)
		}
		base := firstNonEmpty(m.Lang, i18n.DefaultLang)
		for _, l := range []string{"zh-Hans", "zh-Hant", "en", "es"} {
			if l != base && (m.Locales[l].Name == "" || m.Locales[l].Description == "") {
				t.Errorf("%s: no %s name or description", p, l)
			}
		}
	}
}

// The messages that reach tr.T through a variable, which
// scripts/i18n-check.py does not see, are in every catalog.
func TestMessagesThroughVariablesTranslated(t *testing.T) {
	var msgs []string
	for _, m := range siteDataNames {
		msgs = append(msgs, m)
	}
	for _, m := range telBusyWords {
		msgs = append(msgs, m)
	}
	for _, m := range markNames {
		msgs = append(msgs, m)
	}
	for _, th := range themes {
		msgs = append(msgs, th.Name)
	}
	for _, f := range menuFolders {
		msgs = append(msgs, f.Name)
	}
	for _, d := range Devices {
		msgs = append(msgs, d.Name)
	}
	msgs = append(append(append(msgs, weekdayNames[:]...), monthNames[:]...), weekdayShort[:]...)
	if lack := i18n.Lacking(localeFS, append(msgs, ui.ErrNoService)...); len(lack) > 0 {
		t.Errorf("no translation: %q", lack)
	}
}

// The menu's folders are named in the language shown, those after the
// last app too.
func TestMenuFoldersTranslated(t *testing.T) {
	c := localeCore(t)
	c.apps = []*App{{M: &Manifest{ID: "com.example.first", Name: "First", Order: 1}}}
	i18n.SetLang(i18n.SimplifiedChinese)
	var names []string
	for _, n := range c.menuScreen().Body {
		if strings.HasPrefix(n.ID, "folder:") {
			names = append(names, n.Title)
		}
	}
	if want := []string{tr.T("Tools"), tr.T("Apps")}; !slices.Equal(names, want) || want[0] == "Tools" {
		t.Fatalf("folders %q, want %q", names, want)
	}
}

// Regression: on the 9-key pad the main menu's hint named / and F4, keys it
// does not have (Back and the red key take it to standby), and left out
// * 0 #, which open the grid's last row as on a Nokia; so did its folders'.
func TestMenuHintNamesTheKeypadsKeys(t *testing.T) {
	c := loopCore(t, t.TempDir())
	_ = c.onLoop(func() error {
		for _, pad := range []string{"t9", "qwerty"} {
			c.SetKeypad(pad)
			for _, s := range []ui.Screen{c.menuScreen(), c.folderScreen("tools")} {
				hint := s.Body[len(s.Body)-1].Text
				switch t9 := pad == "t9"; {
				case t9 && (strings.Contains(hint, "/") || strings.Contains(hint, "F4") || !strings.Contains(hint, "* 0 #")):
					t.Errorf("on the 9-key pad %s says %q", s.ID, hint)
				case !t9 && strings.Contains(hint, "* 0 #"):
					t.Errorf("on a keyboard %s says %q", s.ID, hint)
				}
			}
		}
		return nil
	})
}

// The renderer is sent the language in force in every frame, Hong Kong's
// region added to Traditional Chinese (its Han forms are Hong Kong's), and
// gets the change with the next frame.
func TestRendererFrameLang(t *testing.T) {
	t.Setenv("PHONE_LANG", "")
	c := loopCore(t, t.TempDir())
	dir := t.TempDir()
	got, renderer := filepath.Join(dir, "got.jsonl"), filepath.Join(dir, "renderer")
	script := "#!/bin/sh\nread hello\necho '{\"t\":\"ready\",\"proto\":\"phone.frame/1\",\"renderer\":{\"name\":\"x\"},\"features\":[\"snap\"]}'\ncat >> " + got + "\n"
	if err := os.WriteFile(renderer, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	dev, _ := DeviceByID("bar-t9")
	if err := c.onLoop(func() error { _, err := StartGUI(c, renderer, dev); return err }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.onLoop(func() error { c.gui.Close(); return nil }) })
	sent := func(want string) {
		t.Helper()
		if err := c.onLoop(func() error { c.Render(); return c.gui.Push() }); err != nil {
			t.Fatal(err)
		}
		lang := ""
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			raw, _ := os.ReadFile(got)
			for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				var f struct{ T, Lang string }
				if json.Unmarshal([]byte(l), &f) == nil && f.T == "frame" {
					lang = f.Lang
				}
			}
			if lang == want {
				return
			}
		}
		t.Fatalf("the last frame sent has lang %q, want %q", lang, want)
	}
	set := func(key, id string) {
		t.Helper()
		err := c.onLoop(func() error {
			ids := []string{}
			if key == ui.SettingLanguage {
				for _, l := range i18n.Languages() {
					ids = append(ids, l.ID)
				}
			} else {
				for _, r := range regionList(c.locale.lang) {
					ids = append(ids, r.Code)
				}
			}
			for i, x := range ids {
				if x == id {
					return c.settingsSet(key, float64(i+1))
				}
			}
			return errors.New("no " + id)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	sent("zh-Hans")
	set(ui.SettingLanguage, "zh-Hant")
	sent("zh-Hant")
	set(ui.SettingRegion, "HK")
	sent("zh-Hant-HK")
	set(ui.SettingRegion, "TW")
	sent("zh-Hant")
	set(ui.SettingRegion, "HK")
	set(ui.SettingLanguage, "zh-Hans")
	sent("zh-Hans")
	set(ui.SettingLanguage, "es")
	sent("es")
}

// The speech service is told the language in force, English as en-GB in
// Britain (Pico's British voice), as en elsewhere.
func TestSpeechLang(t *testing.T) {
	c := localeCore(t)
	for _, s := range []struct{ lang, region, want string }{
		{"zh-Hans", "GB", "zh-Hans"}, {"en", "US", "en"}, {"en", "GB", "en-GB"}, {"es", "GB", "es"}, {"es", "MX", "es"},
	} {
		c.locale.lang, c.settings.Region = s.lang, s.region
		if got := c.speechLang(); got != s.want {
			t.Errorf("%s in %s: %s, want %s", s.lang, s.region, got, s.want)
		}
	}
}

// settings.set takes the lists' 1-based indexes; 0 leaves it to the system.
func TestLocaleSettings(t *testing.T) {
	c := localeCore(t)
	c.applyLocale()
	if c.Language() != "zh-Hans" {
		t.Fatalf("boot language %s", c.Language())
	}
	if err := c.setLocale(ui.SettingLanguage, 4); err != nil || c.settings.Language != "es" || i18n.Lang() != "es" || c.sys.M.Name != "Sistema" {
		t.Fatalf("Spanish: %v %q %s %q", err, c.settings.Language, i18n.Lang(), c.sys.M.Name)
	}
	got := c.localeSettings()
	regions := got["regions"]
	raw, _ := json.Marshal(regions)
	var list []struct{ ID, Name string }
	_ = json.Unmarshal(raw, &list)
	mx := 0
	for i, r := range list {
		if r.ID == "MX" {
			mx = i + 1
		}
	}
	if err := c.setLocale(ui.SettingRegion, float64(mx)); err != nil || c.region() != "MX" {
		t.Fatalf("region %d: %v %s", mx, err, c.region())
	}
	if loc, _ := c.zoneInForce(); loc.String() != "America/Mexico_City" {
		t.Errorf("Mexico's zone: %s", loc)
	}
	if err := c.setLocale(ui.SettingLanguage, 0); err != nil || c.Language() != "es" {
		t.Errorf("automatic in Mexico: %v %s", err, c.Language())
	}
	if err := c.setLocale(ui.SettingRegion, 0); err != nil || c.Language() != "zh-Hans" {
		t.Errorf("automatic again: %v %s", err, c.Language())
	}
	for _, bad := range []struct {
		key string
		v   float64
	}{{ui.SettingLanguage, 5}, {ui.SettingRegion, 1e6}, {ui.SettingTimeZone, 1.5}, {ui.SettingLanguage, -1}} {
		if err := c.setLocale(bad.key, bad.v); err == nil {
			t.Errorf("%s=%v accepted", bad.key, bad.v)
		}
	}
	if err := c.setLocale(ui.SettingTime, float64(time.Date(2026, 1, 31, 8, 30, 0, 0, time.UTC).Unix())); err == nil {
		t.Error("the time set while automatic")
	}
	if err := c.settingsSet(ui.SettingClock24, 0); err != nil || !c.settings.Clock12 {
		t.Error("12-hour clock")
	}
	if saved, _ := os.ReadFile(c.settingsPath()); !strings.Contains(string(saved), `"clock_12h": true`) {
		t.Errorf("not saved: %s", saved)
	}
}

// rescueLang is the language phone-initramfs reads from the persistent area
// dir: slot-abl's own persist_lang.
func rescueLang(t *testing.T, dir string) string {
	t.Helper()
	abl := filepath.Join("..", "yocto", "meta-phone", "recipes-phone", "phone-ota", "files", "slot-abl")
	out, err := exec.Command("sh", "-c", `. "$1" && persist_lang "$2"`, "sh", abl, dir).Output()
	if err != nil {
		t.Fatalf("persist_lang: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// The language in force is copied to the persistent area, where rescue mode
// and the data check's screen read it before the data partition: at boot,
// at each change, and not again while the copy holds the language.
func TestLanguageCopiedForRescue(t *testing.T) {
	c := localeCore(t)
	c.cfg.PersistDir = t.TempDir()
	path := filepath.Join(c.cfg.PersistDir, langCopyFile)
	copied := func(c *Core, want string) os.FileInfo {
		t.Helper()
		for _, w := range c.stopWriters() {
			if !w.flush(5 * time.Second) {
				t.Fatalf("%s still being written after 5s", w.name)
			}
		}
		raw, err := os.ReadFile(path)
		if err != nil || string(raw) != "lang="+want+"\n" {
			t.Fatalf("the copy: %q (%v), want lang=%s", raw, err, want)
		}
		if got := rescueLang(t, c.cfg.PersistDir); got != want {
			t.Fatalf("phone-initramfs reads %q, want %s", got, want)
		}
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return fi
	}
	c.applyLocale()
	copied(c, "zh-Hans")
	if err := c.setLocale(ui.SettingLanguage, 4); err != nil {
		t.Fatal(err)
	}
	copied(c, "es")
	if err := c.setLocale(ui.SettingLanguage, 3); err != nil {
		t.Fatal(err)
	}
	copied(c, "en")
	if err := c.setLocale(ui.SettingLanguage, 0); err != nil {
		t.Fatal(err)
	}
	kept := copied(c, "zh-Hans")

	again := localeCore(t)
	again.cfg.PersistDir = c.cfg.PersistDir
	again.applyLocale()
	if fi := copied(again, "zh-Hans"); !os.SameFile(kept, fi) {
		t.Error("written again at boot while it held the language")
	}
	if err := os.WriteFile(path, []byte("lang=es; reboot\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	third := localeCore(t)
	third.cfg.PersistDir = c.cfg.PersistDir
	third.applyLocale()
	copied(third, "zh-Hans")
}

// The clock follows the network's time while NTP has not, and the user's
// once automatic time is off; the wall clock the user typed is in the zone
// in force.
func TestSetClock(t *testing.T) {
	c := localeCore(t)
	can, synced, set, write := canSetClock, ntpSynced, setSystemClock, writeRTC
	t.Cleanup(func() { canSetClock, ntpSynced, setSystemClock, writeRTC = can, synced, set, write })
	var got []time.Time
	canSetClock, ntpSynced = func() bool { return true }, func() bool { return false }
	writeRTC = func(time.Time) error { return nil }
	setSystemClock = func(at time.Time, _ string) error { got = append(got, at); return nil }
	now := time.Now().Unix()
	c.syncFromNITZ(&nitz{Offset: 480, Time: now + 3600, Received: now})
	c.syncFromNITZ(&nitz{Offset: 480, Time: now, Received: now})
	if len(got) != 1 || got[0].Unix() < now+3599 {
		t.Fatalf("NITZ an hour ahead sets the clock once: %v", got)
	}
	ntpSynced = func() bool { return true }
	c.syncFromNITZ(&nitz{Time: now + 3600, Received: now})
	if len(got) != 1 {
		t.Fatal("NITZ over NTP")
	}
	c.settings.Zone = "America/Mexico_City"
	wall := float64(time.Date(2026, 1, 31, 8, 30, 0, 0, time.UTC).Unix())
	if err := c.setLocale(ui.SettingTime, wall); err == nil {
		t.Fatal("set by hand while automatic")
	}
	if err := c.setLocale(ui.SettingAutoTime, 0); err != nil || !c.settings.ManualTime {
		t.Fatal("automatic time off")
	}
	c.syncFromNITZ(&nitz{Time: now + 3600, Received: now})
	if err := c.setLocale(ui.SettingTime, wall); err != nil || len(got) != 2 || !got[1].Equal(time.Date(2026, 1, 31, 14, 30, 0, 0, time.UTC)) {
		t.Fatalf("08:30 in Mexico City is 14:30 UTC: %v %v", err, got)
	}
	if err := c.setLocale(ui.SettingTime, float64(time.Date(1999, 1, 1, 0, 0, 0, 0, time.UTC).Unix())); err == nil {
		t.Error("a date before 2020")
	}
}

// An app's title that copies a system dialog's, in any offered language, is
// marked as the app's; an ordinary one is not.
func TestReservedTitle(t *testing.T) {
	for _, l := range i18n.Languages() {
		if title := tr.In(l.ID).T("System security check"); !reservedTitle(title) {
			t.Errorf("%s: %q passes as an app's own title", l.ID, title)
		}
	}
	for _, title := range []string{"Notes", "Calculator", tr.In("es").T("Settings")} {
		if reservedTitle(title) {
			t.Errorf("%q is taken for a system title", title)
		}
	}
}

// ui.SystemWords, which the store's review and kario hold command labels
// to, are the words reservedTitle reads from the catalogs: System in each
// offered language.
func TestSystemWords(t *testing.T) {
	var words []string
	for _, l := range i18n.Languages() {
		if w := strings.ToLower(tr.In(l.ID).T("System")); !slices.Contains(words, w) {
			words = append(words, w)
		}
	}
	slices.Sort(words)
	if want := slices.Sorted(slices.Values(ui.SystemWords)); !slices.Equal(words, want) {
		t.Fatalf("the catalogs say System as %q, ui.SystemWords has %q", words, want)
	}
}

// inLanguageApp is a running app of c's started in the language in force,
// its process a sleep of the test's own.
func inLanguageApp(t *testing.T, c *Core, id string) *App {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	a := &App{M: &Manifest{ID: id, Name: id}, running: true, ready: true, proc: cmd.Process, lang: tr.Lang()}
	c.apps = append(c.apps, a)
	return a
}

// An app a language change found in a call is not restarted once the call
// is over if the language it started in is in force again by then.
func TestLanguageChangedBackDuringACall(t *testing.T) {
	c := localeCore(t)
	c.ev = make(chan func(), 16)
	c.applyLocale()
	a := inLanguageApp(t, c, "com.test.a")
	c.calls = map[string]*callInfo{"v1": {id: "v1", app: a}}
	if err := c.setLocale(ui.SettingLanguage, 4); err != nil {
		t.Fatal(err)
	}
	if !a.langLate || a.ending || a.relaunch {
		t.Fatalf("in its call: left late %v, ending %v, asked %v", a.langLate, a.ending, a.relaunch)
	}
	if err := c.setLocale(ui.SettingLanguage, 0); err != nil || c.Language() != a.lang {
		t.Fatalf("back to %s: %v, in force %s", a.lang, err, c.Language())
	}
	delete(c.calls, "v1")
	c.langCatchUp()
	if a.langLate || a.ending || a.relaunch {
		t.Fatalf("its call over in the language it started in: left late %v, ending %v, asked %v", a.langLate, a.ending, a.relaunch)
	}
}

// The Phone app is in a call while the SIM has one, on hold or not, and
// while its call page stays up after the last: a language change restarts
// it once both are over.
func TestLanguageRestartOfThePhoneAppAfterItsCallPage(t *testing.T) {
	c := localeCore(t)
	c.ev = make(chan func(), 16)
	c.applyLocale()
	d := inLanguageApp(t, c, appDialer)
	d.stack = []*View{newView(ui.Screen{ID: "call"})}
	c.fg = d
	c.cells = map[string]ui.TelCall{"c1": {ID: "c1", State: "held"}, "c2": {ID: "c2", State: "active"}}
	if err := c.setLocale(ui.SettingLanguage, 4); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		what string
		do   func()
	}{
		{"the change", func() {}},
		{"the active call over, the one on hold not", func() { delete(c.cells, "c2") }},
		{"the last call over, its call page up", func() { delete(c.cells, "c1") }},
	} {
		step.do()
		c.langCatchUp()
		if !d.langLate || d.relaunch || d.ending {
			t.Fatalf("%s: left late %v, asked %v, ending %v", step.what, d.langLate, d.relaunch, d.ending)
		}
	}
	d.stack = []*View{newView(ui.Screen{ID: "main"})}
	c.langCatchUp()
	if !d.relaunch || !d.relaunchLang || d.ending {
		t.Fatalf("its call page gone: asked for its state %v (for the language %v), ending %v", d.relaunch, d.relaunchLang, d.ending)
	}
}

// Under emulation an app takes longer to hand over its state before a
// language change ends it, as it does to answer an action.
func TestSaveWaitScales(t *testing.T) {
	c := &Core{}
	if c.saveWait() != langSaveWait {
		t.Fatalf("saveWait %s, want %s", c.saveWait(), langSaveWait)
	}
	c.holdScale = 4
	if c.saveWait() != 4*langSaveWait || c.holdMax() != 4*inputHoldMax {
		t.Fatalf("scaled: saveWait %s, holdMax %s", c.saveWait(), c.holdMax())
	}
}
