package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kario-os/kario/adscan"
	"github.com/kario-os/kario/devctl"
	"github.com/kario-os/kario/ui"
)

// secondAdServerJS reaches Pangle's ad server, an entry of adscan/list.json
// other than adServerJS's.
const secondAdServerJS = "\nfetch(\"https://pangle.io/ad\");\n"

func secondAdServerEntry(t *testing.T) string {
	e, _, ok := adscan.Default().List().Host("pangle.io")
	if !ok {
		t.Fatal("secondAdServerJS's server is not on the list")
	}
	return e.Name
}

// auto has the app's background update to version answered: nil installed,
// else why not.
func (r *sideloader) auto(version, js string) error {
	r.t.Helper()
	r.ask(version, js, true)
	return r.answer("the background update to " + version)
}

// manual has version installed through the dialog, whose text it returns.
func (r *sideloader) manual(version, js string) string {
	r.t.Helper()
	r.ask(version, js, false)
	o := r.dialog("the dialog for " + version)
	r.press(o, KeyEnter)
	if err := r.answer("installing " + version); err != nil || r.version() != version {
		r.t.Fatalf("installing %s once the user agreed: %v, installed %q", version, err, r.version())
	}
	return o.text
}

func needsUser(err error) bool { return err != nil && strings.HasSuffix(err.Error(), ui.ErrNeedsUser) }

// A background update carrying only what the scan found in the version the
// user accepted in the dialog installs by itself, and so does the next; a
// version without it ends the acceptance. Before, every background update
// with a finding waited for the user, accepted or not.
func TestUpdateWithAcceptedAdsInstalls(t *testing.T) {
	r := newSideloader(t)
	r.manual("1.0", adServerJS)
	if err := r.auto("2.0", adServerJS); err != nil || r.version() != "2.0" {
		t.Fatalf("a background update with the advertising the user accepted: %v, installed %q; want it installed", err, r.version())
	}
	if err := r.auto("3.0", adServerJS); err != nil || r.version() != "3.0" {
		t.Fatalf("the next one: %v, installed %q; want it installed", err, r.version())
	}
	if err := r.auto("4.0", ""); err != nil || r.version() != "4.0" {
		t.Fatalf("a clean background update: %v, installed %q", err, r.version())
	}
	if err := r.auto("5.0", adServerJS); !needsUser(err) || r.version() != "4.0" {
		t.Errorf("the advertising back after a version without it: %v, installed %q; want it left for the user", err, r.version())
	}
}

// A background update carrying an entry the user did not accept waits for
// the user, whose dialog names that entry first; once accepted, the next
// with both installs by itself. Before, the dialog named the entries in the
// order found, so with more than three on the list the new one could hide
// in "N more".
func TestUpdateWithNewAdsAsks(t *testing.T) {
	r := newSideloader(t)
	accepted, added := adServerEntry(t), secondAdServerEntry(t)
	r.manual("1.0", adServerJS)
	if err := r.auto("2.0", adServerJS+secondAdServerJS); !needsUser(err) || r.version() != "1.0" {
		t.Fatalf("a background update with an entry the user did not accept: %v, installed %q; want it left for the user", err, r.version())
	}
	text := r.manual("2.0", adServerJS+secondAdServerJS)
	if want := tr.T("Carries third-party advertising or tracking: %s", added+tr.T("; ")+accepted); !strings.HasSuffix(text, "\n"+want) {
		t.Errorf("the dialog for the update:\n%s\nwant it to end in %q, the new entry first", text, want)
	}
	if err := r.auto("3.0", adServerJS+secondAdServerJS); err != nil || r.version() != "3.0" {
		t.Errorf("a background update with both, accepted: %v, installed %q; want it installed", err, r.version())
	}
}

// An app installed before the Shell recorded what the user accepted has
// nothing accepted: its background update with a finding waits for the
// user, as it did, and the dialog names the entries in the order found.
func TestUpdateWithAdsOfAnAppInstalledBefore(t *testing.T) {
	r := newSideloader(t)
	entry := adServerEntry(t)
	r.manual("1.0", adServerJS)
	if err := r.c.onLoop(func() error {
		path := filepath.Join(r.c.appByID(sideloadedID).M.dir, installRecordFile)
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var rec map[string]any
		if err := json.Unmarshal(raw, &rec); err != nil {
			return err
		}
		delete(rec, "ads_accepted")
		raw, _ = json.Marshal(rec)
		return os.WriteFile(path, raw, 0o644)
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.auto("2.0", adServerJS); !needsUser(err) || r.version() != "1.0" {
		t.Fatalf("a background update of an app with no record of what was accepted: %v, installed %q; want it left for the user", err, r.version())
	}
	text := r.manual("2.0", adServerJS+secondAdServerJS)
	if want := tr.T("Carries third-party advertising or tracking: %s", entry+tr.T("; ")+secondAdServerEntry(t)); !strings.HasSuffix(text, "\n"+want) {
		t.Errorf("the dialog:\n%s\nwant it to end in %q", text, want)
	}
	if err := r.auto("3.0", adServerJS+secondAdServerJS); err != nil || r.version() != "3.0" {
		t.Errorf("a background update once the user accepted: %v, installed %q; want it installed", err, r.version())
	}
}

// kario device install (developer mode, no dialog) installs a package the
// scan finds advertising in, and its reply tells the computer what the scan
// found; one it finds nothing in gets no warning. Nothing is accepted for
// the user: the record names none. Before, the computer heard nothing.
func TestDevLinkInstallWarnsOfAdvertising(t *testing.T) {
	c := loopCore(t, t.TempDir())
	store := filepath.Join(t.TempDir(), "devstore")
	app := func(version, js string) ([]byte, string) {
		return devPackage(t, store, map[string]string{
			"manifest.json": `{"id": "com.example.devads", "name": "Dev ads", "runtime": "js", "version": "` + version + `"}`,
			"main.js":       "phone.ui.render({});" + js,
		})
	}
	ads, key := app("1.0", adServerJS)
	_ = c.onLoop(func() error {
		c.settings.DeveloperMode, c.usb.trusted, c.usb.simOn = true, true, true
		return nil
	})
	if _, err := devCall(c, devctl.Request{Op: devctl.OpTrust, Key: key}, nil); err != nil {
		t.Fatal(err)
	}
	install := devctl.Request{Op: devctl.OpInstall}
	out, err := devCall(c, install, ads)
	if err != nil || !strings.Contains(out, "installed com.example.devads 1.0") {
		t.Fatalf("install: %q %v", out, err)
	}
	if !strings.Contains(out, "\nwarning: ") || !strings.Contains(out, "main.js:2:") || !strings.Contains(out, "pos.baidu.com") || !strings.Contains(out, adServerEntry(t)) {
		t.Errorf("the computer was not warned of what the scan found:\n%s", out)
	}
	_ = c.onLoop(func() error {
		a := c.appByID("com.example.devads")
		if a == nil || !a.M.installed {
			t.Error("not installed")
			return nil
		}
		if raw, _ := os.ReadFile(filepath.Join(a.M.dir, installRecordFile)); strings.Contains(string(raw), "ads_accepted") {
			t.Errorf("an install from the computer recorded the user's acceptance:\n%s", raw)
		}
		return nil
	})
	clean, _ := app("2.0", "")
	if out, err := devCall(c, install, clean); err != nil || !strings.Contains(out, "installed com.example.devads 2.0") || strings.Contains(out, "warning") {
		t.Fatalf("a clean install: %q %v", out, err)
	}
}
