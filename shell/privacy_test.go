package shell

import (
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/adscan"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/ui"
)

// The installer applies the store's privacy label check (ui.CheckPrivacy):
// none passes, one that leaves out a permission's data does not.
func TestInstallPrivacyLabel(t *testing.T) {
	c := &Core{log: log.New(io.Discard, "", 0)}
	pack := func(privacy string) *pkg.Package {
		m := `{"id":"com.example.maps","name":"N","exec":"app","permissions":["net","location"],"purposes":{"location":"Nearby places"}` + privacy + `}`
		return &pkg.Package{Manifest: []byte(m), Files: []pkg.File{{Path: "app", Mode: 0o755}}}
	}
	for _, ok := range []string{"", `,"privacy":{"collects":[{"data":"location","use":["app"],"linked":true}]}`, `,"privacy":{"local":["location"]}`} {
		if _, err := c.checkPackage(pack(ok)); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	if _, err := c.checkPackage(pack(`,"privacy":{}`)); err == nil || !strings.Contains(err.Error(), `"location" permission opens location`) {
		t.Errorf("a label without location: %v", err)
	}
	// No third-party advertising or tracking (33-app-guidelines.md §4).
	for _, c2 := range []struct{ label, want string }{
		{`,"privacy":{"collects":[{"data":"location","use":["app","ads"]}]}`, `use "ads": third-party advertising is not allowed`},
		{`,"privacy":{"local":["location"],"collects":[{"data":"identifiers","use":["analytics"],"linked":true,"shared":true}]}`, "track the user across apps"},
	} {
		if _, err := c.checkPackage(pack(c2.label)); err == nil || !strings.Contains(err.Error(), c2.want) || !strings.Contains(err.Error(), "§4") {
			t.Errorf("%s installed: %v", c2.label, err)
		}
	}
}

// Settings gets every app with its privacy label and the permissions that
// decide what the label can say (settings.apps), for the app's page: each
// app of the system image with its manifest's label, those without
// settings too, and an installed app with its own. Every label of the
// system image passes the installer's check, and each of its apps that goes
// online has one (the browser, the store app, the Mini-programs host).
// Before, Settings got only the apps with settings, and no label.
func TestSettingsGetsEachAppsPrivacyLabel(t *testing.T) {
	type declared struct {
		Permissions []string    `json:"permissions"`
		Privacy     *ui.Privacy `json:"privacy"`
	}
	paths, _ := filepath.Glob(filepath.Join("..", "apps", "*", "manifest.json"))
	var manifests [][]byte
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		manifests = append(manifests, raw)
	}
	manifests = append(manifests, []byte(`{"id": "com.example.maps", "name": "Maps", "exec": "app", "permissions": ["net", "location"], "privacy": {"local": ["location"]}}`))
	want := map[string]declared{}
	var apps []*App
	var sys *App
	for _, raw := range manifests {
		m, d := &Manifest{}, declared{}
		if err := json.Unmarshal(raw, m); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		if err := ui.CheckPrivacy(d.Privacy, d.Permissions); err != nil {
			t.Errorf("%s: %v", m.ID, err)
		}
		if d.Privacy == nil && ui.NeedsPrivacy(d.Permissions) {
			t.Errorf("%s goes online without a privacy label: %s", m.ID, ui.PrivacyHint(d.Permissions))
		}
		want[m.ID] = d
		apps = append(apps, &App{M: m})
		if m.ID == appSettings {
			sys = apps[len(apps)-1]
		}
	}
	apps[len(apps)-1].M.installed = true
	if len(paths) < 10 || sys == nil {
		t.Fatalf("%d manifests, Settings %v", len(paths), sys)
	}
	_, b := contactsRig(t, apps...)
	var res ui.Msg
	b.handleFor(sys, ui.Msg{T: ui.MsgReq, Req: 1, Cap: ui.CapSettingsApps}, func(m ui.Msg, files []*os.File) {
		closeFiles(files)
		res = m
	})
	var got []struct {
		App     string `json:"app"`
		Privacy *struct {
			Permissions []string    `json:"permissions"`
			Label       *ui.Privacy `json:"label"`
		} `json:"privacy"`
	}
	if err := json.Unmarshal(res.Data, &got); err != nil || res.Err != "" {
		t.Fatalf("settings.apps: %+v %v", res, err)
	}
	listed := map[string]bool{}
	for _, x := range got {
		listed[x.App] = true
		d, ok := want[x.App]
		if !ok || x.Privacy == nil {
			t.Errorf("%s listed without its privacy: %+v", x.App, x.Privacy)
			continue
		}
		label, _ := json.Marshal(x.Privacy.Label)
		own, _ := json.Marshal(d.Privacy)
		if !slices.Equal(x.Privacy.Permissions, d.Permissions) || string(label) != string(own) {
			t.Errorf("%s: Settings gets %v %s, its manifest declares %v %s", x.App, x.Privacy.Permissions, label, d.Permissions, own)
		}
	}
	for id := range want {
		if !listed[id] {
			t.Errorf("%s not given to Settings", id)
		}
	}
}

// sideloader asks a Shell's installer for development-store packages of
// one app, as the store app does with its downloads.
type sideloader struct {
	t       *testing.T
	c       *Core
	store   string
	answers chan error
}

const sideloadedID = "com.example.sideload"

func newSideloader(t *testing.T) *sideloader {
	return &sideloader{t: t, c: loopCore(t, t.TempDir()), store: filepath.Join(t.TempDir(), "devstore"), answers: make(chan error, 1)}
}

// ask has version of the app, its main.js ending in js, installed (auto:
// as a background update).
func (r *sideloader) ask(version, js string, auto bool) {
	t := r.t
	t.Helper()
	raw, key := devPackage(t, r.store, map[string]string{
		"manifest.json": `{"id": "` + sideloadedID + `", "name": "Sideloaded", "runtime": "js", "version": "` + version + `"}`,
		"main.js":       "phone.ui.render({});" + js,
	})
	file := "downloads/" + version + ".phoneapp"
	if err := r.c.onLoop(func() error {
		r.c.settings.DeveloperMode = true
		if _, err := r.c.devTrust(key); err != nil {
			return err
		}
		sys := r.c.appByID("com.test.sys")
		path := r.c.appFile(sys, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			return err
		}
		r.c.installPkg(sys, ui.PkgArgs{File: file, Auto: auto}, func(_ any, err error) { r.answers <- err })
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// shown is the installer's dialog on the screen, or nil.
func (r *sideloader) shown() *confirmOverlay {
	var o *confirmOverlay
	_ = r.c.onLoop(func() error {
		if n := len(r.c.overlays); n > 0 {
			o, _ = r.c.overlays[n-1].(*confirmOverlay)
		}
		return nil
	})
	return o
}

func (r *sideloader) dialog(what string) *confirmOverlay {
	r.t.Helper()
	until(r.t, r.c, what, func() bool { return len(r.c.overlays) > 0 })
	o := r.shown()
	if o == nil {
		r.t.Fatalf("%s: not the installer's dialog on the screen", what)
	}
	return o
}

func (r *sideloader) press(o *confirmOverlay, key string) {
	_ = r.c.onLoop(func() error { o.key(r.c, Key{Name: key}); return nil })
}

func (r *sideloader) answer(what string) error {
	r.t.Helper()
	select {
	case err := <-r.answers:
		return err
	case <-time.After(raceScale * time.Minute):
		r.t.Fatalf("%s: no answer", what)
		return nil
	}
}

// version is the app's installed version, "" for none.
func (r *sideloader) version() string {
	v := ""
	_ = r.c.onLoop(func() error {
		if a := r.c.appByID(sideloadedID); a != nil && a.M.installed {
			v = readInstallRecord(a.M.dir).Version
		}
		return nil
	})
	return v
}

// adServerEntry is the list's entry adServerJS reaches.
func adServerEntry(t *testing.T) string {
	e, _, ok := adscan.Default().List().Host("pos.baidu.com")
	if !ok {
		t.Fatal("adServerJS's server is not on the list")
	}
	return e.Name
}

// The installer scans a package for third-party advertising and tracking
// as the store does (adscan, 33-app-guidelines.md §4.3): its dialog names
// the entry the scan found, and the user may install it all the same; a
// background update it finds anything in the user did not accept is left
// for the user. Before, a sideloaded or development-store package carrying
// an ad SDK installed with no word, a background update too.
func TestInstallWarnsOfAdvertising(t *testing.T) {
	r := newSideloader(t)
	entry := adServerEntry(t)
	warning := tr.T("Carries third-party advertising or tracking: %s", entry)

	r.ask("1.0", adServerJS, false)
	o := r.dialog("the dialog for 1.0")
	if !strings.HasSuffix(o.text, "\n"+warning) {
		t.Errorf("the dialog does not say what the scan found:\n%s\nwant it to end in %q", o.text, warning)
	}
	r.press(o, KeyEnter)
	if err := r.answer("installing 1.0"); err != nil || r.version() != "1.0" {
		t.Fatalf("installing 1.0 once the user agreed: %v, installed %q", err, r.version())
	}

	r.ask("2.0", adServerJS+secondAdServerJS, true)
	if err := r.answer("the background update to 2.0"); err == nil || !strings.HasSuffix(err.Error(), ui.ErrNeedsUser) || r.version() != "1.0" {
		t.Errorf("a background update carrying advertising the user did not accept: %v, installed %q; want it left for the user", err, r.version())
	}
	r.ask("3.0", "", true)
	if err := r.answer("the background update to 3.0"); err != nil || r.version() != "3.0" {
		t.Fatalf("a clean background update: %v, installed %q", err, r.version())
	}

	r.ask("4.0", "", false)
	o = r.dialog("the dialog for 4.0")
	if strings.Contains(o.text, entry) {
		t.Errorf("the dialog for a clean package warns:\n%s", o.text)
	}
	r.press(o, KeyEsc)
	if err := r.answer("cancelling 4.0"); err == nil || err.Error() != ui.ErrCancelled || r.version() != "3.0" {
		t.Fatalf("cancelling 4.0: %v, installed %q", err, r.version())
	}
}
