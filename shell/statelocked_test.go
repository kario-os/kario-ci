package shell

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/lastboot"
	"github.com/kario-os/kario/keyset"
	"github.com/kario-os/kario/ota"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
	"github.com/kario-os/kario/ui"
)

// lockedShell is a Core on a state directory whose shell/ is encrypted
// with its key not in the kernel (statefile.ErrLocked: no file there is
// found by its name, and the kernel takes no write; here, on a disk
// without encryption, a write would land), with an app installed from the
// store and one of the image.
func lockedShell(t *testing.T) (*Core, []*App) {
	t.Helper()
	state := t.TempDir()
	statefiletest.Encrypt(t, map[string]statefile.Crypt{filepath.Join(state, "shell"): statefile.Locked})
	apps := []*App{{M: &Manifest{ID: "test.store", installed: true, Permissions: []string{ui.PermNet, ui.PermNotify}}},
		{M: &Manifest{ID: "test.image", Permissions: []string{ui.PermNet}}}}
	return &Core{log: log.New(io.Discard, "", 0), cfg: Config{StateDir: state}, apps: apps}, apps
}

// A locked perms.json grants nothing, as one with neither it nor its copy
// whole: the installed app loses the network and notifications, the
// image's keeps them; and nothing is written over it. Before, it read as
// none: every app's network granted, the default.
func TestGrantsFromALockedFile(t *testing.T) {
	c, _ := lockedShell(t)
	b := &broker{c: c, path: filepath.Join(c.cfg.StateDir, "shell", "perms.json")}
	c.broker = b
	b.loadPerms()
	if want := map[string]map[string]string{"test.store": {ui.PermNet: "denied", ui.PermNotify: "denied"}}; !reflect.DeepEqual(b.perms, want) {
		t.Errorf("perms %v, want %v", b.perms, want)
	}
	if got := c.netState("test.image"); got != "granted" {
		t.Errorf("the image's app's network is %q", got)
	}
	noFile(t, b.path)
	noFile(t, b.path+statefile.Bak)
}

// A locked revocations.json does not say which apps the store took down:
// no installed app starts until the store's next list, the image's still
// do. Before, it read as none taken down.
func TestTakedownsInALockedFile(t *testing.T) {
	c, apps := lockedShell(t)
	if err := c.verifyInstalled(apps[0]); !c.Revoked(apps[0].M.ID) || err == nil ||
		err.Error() != tr.T("The store's list of apps taken down was lost: open the Store to fetch it again") {
		t.Fatalf("the installed app: revoked %v, %v", c.Revoked(apps[0].M.ID), err)
	}
	if c.Revoked(apps[1].M.ID) || c.verifyInstalled(apps[1]) != nil {
		t.Fatal("the image's app is held")
	}
}

// A locked record of the last latest.json accepted takes no offer: the
// phone cannot tell an older one, which a server or mirror could serve to
// keep it on an old release. Before, the check was passed over and the
// record written over.
func TestOfferWithALockedRecord(t *testing.T) {
	c, _ := lockedShell(t)
	seen := filepath.Join(c.cfg.StateDir, "shell", "update-issued")
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	body := []byte(`{"version":"0.8.0","url":"phone.raucb"}`)
	issued := time.Now().Add(-time.Hour).Unix()
	h := http.Header{}
	h.Set("X-Offer-Issued", strconv.FormatInt(issued, 10))
	h.Set("X-Offer-Signature", base64.StdEncoding.EncodeToString(ed25519.Sign(priv, ota.OfferMessage(issued, body))))
	if err := checkOfferSignature(keyset.Set{pub}, h, body, seen, time.Now()); !errors.Is(err, statefile.ErrLocked) {
		t.Fatalf("checkOfferSignature: %v; want ErrLocked", err)
	}
	noFile(t, seen)
	noFile(t, seen+statefile.Bak)
}

// lockedState is a Core on a state directory where each of dirs is
// encrypted with its key not in the kernel, and what it logs.
func lockedState(t *testing.T, dirs ...string) (*Core, *syncBuffer) {
	t.Helper()
	state, logs := t.TempDir(), &syncBuffer{}
	crypt := map[string]statefile.Crypt{}
	for _, d := range dirs {
		crypt[filepath.Join(state, d)] = statefile.Locked
	}
	statefiletest.Encrypt(t, crypt)
	return &Core{log: log.New(logs, "", 0), cfg: Config{StateDir: state, AppsDir: filepath.Join(t.TempDir(), "apps")}}, logs
}

// A locked trust/ trusts no development store, as one missing, though
// the fake still shows its dev.pub (the kernel finds no name there by its
// plain text): the Shell does not read it. The computer's request to
// trust its store is refused with ErrLocked and writes nothing. Before,
// trust/ was read as any directory and the request wrote dev.pub there.
func TestNoDevelopmentStoreFromALockedTrustDirectory(t *testing.T) {
	c, logs := lockedState(t, "trust")
	c.settings.DeveloperMode = true
	trust := filepath.Join(c.cfg.StateDir, "trust")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	key := base64.StdEncoding.EncodeToString(pub)
	if err := os.MkdirAll(trust, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(trust, devStoreName+".pub"), []byte(key+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if roots := c.storeRoots(); len(roots[devStoreName]) != 0 {
		t.Errorf("the development store is trusted: %v", roots)
	}
	if !strings.Contains(logs.String(), "trust: "+trust+" is locked") {
		t.Errorf("not said: %q", logs.String())
	}
	_ = os.Remove(filepath.Join(trust, devStoreName+".pub"))
	if text, err := c.devTrust(key); !errors.Is(err, statefile.ErrLocked) {
		t.Errorf("devTrust: %q, %v; want ErrLocked", text, err)
	}
	noFile(t, filepath.Join(trust, devStoreName+".pub"))
}

// The selftest's development stores in a locked devstore/ or mpstore/
// are not missing: no store or developer key is made, nothing is signed
// and no store root is written. Before, a key that did not read was made
// anew, which once the key is in the kernel signs as another store.
func TestDevelopmentStoresInALockedDirectory(t *testing.T) {
	c, _ := lockedState(t, "devstore", "mpstore")
	host := "com.example.host"
	c.apps = []*App{{M: &Manifest{ID: host}}}
	if err := c.buildExample("notes", host, "notes.phoneapp", false, false); !errors.Is(err, statefile.ErrLocked) {
		t.Errorf("buildExample: %v; want ErrLocked", err)
	}
	if err := c.buildMiniProgram("mp-hello", host, "mp.phoneapp", false, false); !errors.Is(err, statefile.ErrLocked) {
		t.Errorf("buildMiniProgram: %v; want ErrLocked", err)
	}
	for _, d := range []string{"devstore", "mpstore"} {
		noFile(t, filepath.Join(c.cfg.StateDir, d, "store.key"))
		noFile(t, filepath.Join(c.cfg.StateDir, d, "developers", exampleDeveloper+".key"))
	}
	noFile(t, filepath.Join(c.cfg.StateDir, "trust", devStoreName+".pub"))
	noFile(t, filepath.Join(c.cfg.StateDir, "apps", host, "trust", devStoreName+".pub"))
}

// A locked developer/ (the selftest's store developer) is not one
// without a key: no other is made, written or registered with the store,
// and nothing is signed with it. Before, a key that did not read was
// made anew and registered.
func TestDeveloperKeyInALockedDirectory(t *testing.T) {
	c, _ := lockedState(t, "developer")
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c.cfg.AppEnv = []string{ui.EnvStoreServer + "=" + srv.URL}
	if err := c.PublishExample("notes", "1.1", 100, false); !errors.Is(err, statefile.ErrLocked) {
		t.Errorf("PublishExample: %v; want ErrLocked", err)
	}
	if err := c.RolloutExample("com.example.notes", "1.1", 50); !errors.Is(err, statefile.ErrLocked) {
		t.Errorf("RolloutExample: %v; want ErrLocked", err)
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("the store was asked %d times", n)
	}
	noFile(t, filepath.Join(c.cfg.StateDir, "developer", "store.key"))
}

// A locked profile.d/ (the developer's layers) is left out, as one
// missing, and said: the image's layers alone make the profile. Before,
// it was read as any directory.
func TestLockedProfileLayersLeftOut(t *testing.T) {
	c, logs := lockedState(t, "profile.d")
	image, dev := filepath.Join(filepath.Dir(c.cfg.AppsDir), "profile.d"), filepath.Join(c.cfg.StateDir, "profile.d")
	for path, body := range map[string]string{
		filepath.Join(image, "00-base.json"): `{"product": "Prototype"}`,
		filepath.Join(dev, "90-dev.json"):    `{"product": "Bench", "hidden_apps": ["com.phone.camera"]}`,
		c.settingsPath():                     `{"developer_mode": true}`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c.loadProfile()
	if p := c.profile; p.Product != "Prototype" || p.hidden("com.phone.camera") {
		t.Errorf("profile %+v", p)
	}
	if !strings.Contains(logs.String(), "profile: "+dev+" is locked") {
		t.Errorf("not said: %q", logs.String())
	}
}

// A locked reports/ is not one without reports: nothing is read or
// written there, an app's crash is a report kept in memory and told of,
// and the boot before's kernel panic is not told of again (the mark that
// it was is not there to read). Before, reports/ read as empty: the panic
// was told of at each start, and files (the Shell's crash output, the
// reports, the marks) were made there.
func TestReportsInALockedDirectory(t *testing.T) {
	c := reportsCore(t, t.TempDir())
	logs := &syncBuffer{}
	c.log = log.New(logs, "", 0)
	keepRestart(t, c.cfg.StateDir)
	statefiletest.Encrypt(t, map[string]statefile.Crypt{c.reportDir(): statefile.Locked})
	c.KeepCrashOutput()
	c.recordCrash(c.appByID("com.example.a"), "exit status 3")
	reportsWritten(t, c)
	if reps := c.Reports(); len(reps) != 1 || reps[0].Who != reportApp {
		t.Errorf("reports %+v", reps)
	}
	if c.reportsNotif() == nil {
		t.Error("the app's crash is not told of")
	}
	if ents, _ := os.ReadDir(c.reportDir()); len(ents) != 0 {
		t.Errorf("written in reports/: %v", ents)
	}
	if !strings.Contains(logs.String(), "report: "+c.reportDir()+" is locked") {
		t.Errorf("not said: %q", logs.String())
	}
}

// A locked crash store (crashes/, phone-lastboot's) is not one without
// records: the Shell reads nothing there, and its start says why. The
// fake still shows the boot before's kernel panic and this boot's stop of
// the Shell, which the kernel would not find by their plain names: the
// panic is not reported, the restart not told, and the bug report leaves
// the restarts out.
func TestCrashStoreInALockedDirectory(t *testing.T) {
	setBootID(t, "b2")
	c := reportsCore(t, t.TempDir())
	logs := &syncBuffer{}
	c.log = log.New(logs, "", 0)
	keepRestart(t, c.cfg.StateDir)
	shellStopped(t, c.cfg.StateDir, "b2", "watchdog", time.Now())
	crashes := filepath.Join(c.cfg.StateDir, lastboot.Dir)
	statefiletest.Encrypt(t, map[string]statefile.Crypt{crashes: statefile.Locked})
	c.KeepCrashOutput()
	reportsWritten(t, c)
	if reps := c.Reports(); len(reps) != 0 {
		t.Errorf("reported: %+v", reps)
	}
	c.readShellRestart()
	c.booted = time.Now().Add(-bootDuration)
	c.tellShellRestart()
	if c.toast != nil {
		t.Errorf("told: %q", c.toast.body)
	}
	raw, err := devReport{stateDir: c.cfg.StateDir}.build()
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range z.File {
		if strings.HasPrefix(f.Name, devReportRestarts) {
			t.Errorf("in the bug report: %s", f.Name)
		}
	}
	for _, want := range []string{"report: " + crashes + " is locked", "restart: " + crashes + " is locked"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("not said %q: %q", want, logs.String())
		}
	}
}
