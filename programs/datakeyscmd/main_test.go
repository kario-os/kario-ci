package datakeyscmd

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/datacrypt/datacrypttest"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/keystore/ta"
	"github.com/kario-os/kario/keystore/ta/tatest"
	"github.com/kario-os/kario/wipe"
)

const crypt = "iv_ino_lblk_64"

func software(stateDir, tee string) (keystore.Backend, string, error) {
	return keystore.NewSoftware(stateDir), "software: a test's", nil
}

type phone struct {
	t             *testing.T
	kern          *datacrypttest.Kernel
	state, runDir string
	open          opener
	// trims are the paths a move trimmed (datacrypt.FakeTrim), each 2 MiB.
	trims []string
}

func newPhone(t *testing.T) *phone {
	dir := t.TempDir()
	p := &phone{t: t, kern: datacrypttest.New(), state: filepath.Join(dir, "phone"), runDir: filepath.Join(dir, "run"), open: software}
	datacrypt.FakeTrim(func(path string) (int64, error) {
		p.trims = append(p.trims, path)
		return 2 << 20, nil
	})
	t.Cleanup(func() { datacrypt.FakeTrim(nil) })
	return p
}

func (p *phone) do(cmd string, extra ...string) (int, string) {
	var out bytes.Buffer
	args := append([]string{cmd, "--crypt", crypt, "--state-dir", p.state, "--run-dir", p.runDir}, extra...)
	code := run(args, &out, p.kern, p.open)
	return code, out.String()
}

func (p *phone) held() map[string]string {
	held := map[string]string{}
	entries, _ := os.ReadDir(datacrypt.HeldDir(p.runDir))
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(datacrypt.HeldDir(p.runDir), e.Name()))
		held[e.Name()] = string(b)
	}
	return held
}

// listUnits are the units the image's list holds back, sorted, each once.
func listUnits() []string {
	var units []string
	for _, d := range datacrypt.Classes() {
		units = append(units, d.Units...)
	}
	slices.Sort(units)
	return slices.Compact(units)
}

func (p *phone) id(class string) datacrypt.Identifier {
	id, err := keystore.DataKeyID(p.state, class)
	if err != nil {
		p.t.Fatalf("the %s key: %v", class, err)
	}
	return id
}

func TestStart(t *testing.T) {
	p := newPhone(t)
	code, out := p.do("start")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, want := range []string{"phone-datakeys: the keystore's backend: software: a test's\n", "phone-datakeys: keystore/de (de): made\n",
		"phone-datakeys: keystore/ce (ce): made\n", "phone-datakeys: the de key " + p.id("de").String() + ": in the kernel\n",
		"phone-datakeys: the ce key " + p.id("ce").String() + ": in the kernel\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if len(p.held()) != 0 {
		t.Errorf("held %v", p.held())
	}
	if p.kern.Key(p.id("de")) == nil || p.kern.Key(p.id("ce")) == nil {
		t.Error("not both classes' keys in the kernel")
	}
	for path, class := range map[string]string{"keystore/de": "de", "keystore/ce": "ce", "shell": "de", "smsd": "de", "dev": "de", "telephony": "de",
		"store": "ce", "devkeys": "de", "pushgw-tls": "de", "sim-card": "de", "ime": "ce", "../iwd": "de", "../bluetooth": "de"} {
		want, _ := datacrypt.PolicyFor(crypt, p.id(class))
		if got, err := p.kern.Policy(filepath.Join(p.state, path)); got != want || err != nil {
			t.Errorf("%s: %v %v", path, got, err)
		}
	}
	if fi, err := os.Stat(p.state); err != nil || fi.Mode().Perm() != 0o711 {
		t.Errorf("the state directory: %v %v", fi, err)
	}

	code, out = p.do("status")
	if code != 0 {
		t.Fatalf("status: exit %d\n%s", code, out)
	}
	for _, want := range []string{"the de key " + p.id("de").String() + ": present\n", "the ce key " + p.id("ce").String() + ": present\n",
		"keystore/de (de): as listed\n", "keystore/data-keys (none): as listed\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("status: no %q in\n%s", want, out)
		}
	}

	p.kern.Boot()
	before := p.id("de")
	if code, out := p.do("start"); code != 0 || !strings.Contains(out, "keystore/de (de): as listed\n") || p.id("de") != before ||
		p.kern.Key(before) == nil || p.kern.Key(p.id("ce")) == nil {
		t.Errorf("the next boot: exit %d\n%s", code, out)
	}
}

// A credential class's key a lock-screen PIN wraps stays out of the kernel
// at boot, and its directory as listed: the first unlock adds it.
func TestStartLeavesAPINsKey(t *testing.T) {
	p := newPhone(t)
	p.do("start")
	dk, err := keystore.OpenDataKeys(p.state, keystore.NewSoftware(p.state))
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.ChangePIN("", "2468", nil); err != nil {
		t.Fatal(err)
	}
	p.kern.Boot()
	code, out := p.do("start")
	if code != 0 || len(p.held()) != 0 || !strings.Contains(out, "the ce key "+p.id("ce").String()+": under the lock-screen PIN, for the first unlock to add\n") ||
		!strings.Contains(out, "keystore/ce (ce): as listed\n") {
		t.Errorf("exit %d, held %v\n%s", code, p.held(), out)
	}
	if p.kern.Key(p.id("de")) == nil || p.kern.Key(p.id("ce")) != nil {
		t.Error("not the device class's key alone in the kernel")
	}
}

// A PIN change a power cut stopped leaves the credential class's next key
// beside its key, and only the PIN the store has tells which unwraps. With
// a lock-screen PIN set the boot adds neither, and the first unlock's PIN
// finishes the change; with none, the one under no PIN is added.
func TestStartAfterAPINChangeCutShort(t *testing.T) {
	for _, tc := range []struct {
		name      string
		old, pin  string
		committed bool
		left      bool
	}{
		{"setting the first PIN, cut after the store wrote it", "", "2468", true, true},
		{"setting the first PIN, cut before the store wrote it", "", "2468", false, false},
		{"removing the PIN, cut before the store wrote it", "2468", "", false, true},
		{"removing the PIN, cut after the store wrote it", "2468", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPhone(t)
			p.do("start")
			dk, err := keystore.OpenDataKeys(p.state, keystore.NewSoftware(p.state))
			if err != nil {
				t.Fatal(err)
			}
			lock := keystore.LockPath(p.state)
			if tc.old != "" {
				if err := dk.ChangePIN("", tc.old, nil); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(lock, []byte("{}"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			dir := keystore.DataKeysDir(p.state)
			kept := map[string][]byte{}
			cut := errors.New("the power cut")
			err = dk.ChangePIN(tc.old, tc.pin, func() error {
				if tc.committed && tc.pin != "" {
					os.WriteFile(lock, []byte("{}"), 0o600)
				} else if tc.committed {
					os.Remove(lock)
				}
				entries, _ := os.ReadDir(dir)
				for _, e := range entries {
					if !e.IsDir() {
						kept[e.Name()], _ = os.ReadFile(filepath.Join(dir, e.Name()))
					}
				}
				return cut
			})
			if !errors.Is(err, cut) {
				t.Fatal(err)
			}
			for name, b := range kept {
				if _, err := os.Lstat(filepath.Join(dir, name)); errors.Is(err, os.ErrNotExist) {
					if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			if !dk.Changing(datacrypt.CE) {
				t.Fatal("no next key beside the key")
			}
			ce := p.id("ce")

			p.kern.Boot()
			code, out := p.do("start")
			if tc.left {
				if code != 0 || len(p.held()) != 0 || p.kern.Key(ce) != nil || !dk.Changing(datacrypt.CE) ||
					!strings.Contains(out, "the ce key "+ce.String()+": a PIN change a power cut stopped, which the first unlock finishes\n") {
					t.Fatalf("exit %d, held %v, added %v\n%s", code, p.held(), p.kern.Key(ce) != nil, out)
				}
				if _, err := dk.Add(datacrypt.CE, "2468", p.kern, p.state); err != nil || p.kern.Key(ce) == nil || dk.Changing(datacrypt.CE) {
					t.Fatalf("the first unlock: %v", err)
				}
			} else if code != 0 || p.kern.Key(ce) == nil || dk.Changing(datacrypt.CE) {
				t.Fatalf("exit %d, added %v\n%s", code, p.kern.Key(ce) != nil, out)
			}
			want := tc.old != ""
			if tc.committed {
				want = tc.pin != ""
			}
			if key, err := dk.Current(datacrypt.CE); err != nil || key.PIN != want {
				t.Errorf("the key under a PIN: %v, the store's PIN: %v (%v)", key.PIN, want, err)
			}
		})
	}
}

// A credential class's key the backend fails to add for another reason
// holds back what uses its directory, as the device class's does.
func TestStartHoldsBackWithoutTheCredentialKey(t *testing.T) {
	p := newPhone(t)
	p.do("start")
	ce := p.id("ce")
	p.open = func(stateDir, tee string) (keystore.Backend, string, error) {
		return refusing{keystore.NewSoftware(stateDir), ce}, "software: a test's", nil
	}
	p.kern.Boot()
	code, out := p.do("start")
	held := p.held()
	if code != 0 || !strings.Contains(out, "the ce key: adding it to the kernel: the TEE refuses\n") ||
		!strings.HasPrefix(held["phone-keystored.service"], "keystore/ce: no ce key: adding it to the kernel") || p.kern.Key(p.id("de")) == nil {
		t.Errorf("exit %d, held %q\n%s", code, held, out)
	}
}

// refusing is a backend that adds no data key of the identifier id.
type refusing struct {
	keystore.Backend
	id datacrypt.Identifier
}

func (b refusing) AddDataKey(k keystore.Derived, key keystore.DataKey, pin string, kern datacrypt.Kernel, mnt string) error {
	if key.ID == b.id {
		return errors.New("the TEE refuses")
	}
	return b.Backend.AddDataKey(k, key, pin, kern, mnt)
}

func TestStartHoldsBack(t *testing.T) {
	p := newPhone(t)
	p.do("start")
	de, ce, tmp := filepath.Join(p.state, "keystore/de"), filepath.Join(p.state, "keystore/ce"), filepath.Join(p.state, "x")
	if os.Rename(de, tmp) != nil || os.Rename(ce, de) != nil || os.Rename(tmp, ce) != nil {
		t.Fatal("swap")
	}
	code, out := p.do("start")
	if code != 0 || !strings.Contains(out, "keystore/de (de): encrypted with the ce key, listed as de\n") ||
		!strings.Contains(out, "held back: phone-keystored.service\n") {
		t.Errorf("exit %d\n%s", code, out)
	}
	held := p.held()
	if len(held) != 2 || !strings.HasPrefix(held["phone-keystored.socket"], "keystore/de: encrypted with the ce key") {
		t.Errorf("held %q", held)
	}
	code, out = p.do("status")
	if code != 1 || !strings.Contains(out, "held back at boot: phone-keystored.service (keystore/de: ") {
		t.Errorf("status: exit %d\n%s", code, out)
	}

	if os.Rename(de, tmp) != nil || os.Rename(ce, de) != nil || os.Rename(tmp, ce) != nil {
		t.Fatal("swap back")
	}
	if code, out := p.do("start"); code != 0 || len(p.held()) != 0 {
		t.Errorf("swapped back: exit %d, held %v\n%s", code, p.held(), out)
	}
}

// systemdStarts: systemd starts unit with the drop-in (or unit file) as
// far as its conditions on the held directory and the files in it go
// (ConditionPathExists=, there, with ! not there; each to hold, but of
// those written with | one at least), %n and %p expanded as
// systemd.unit(5) has them (the unit's name; an instance's part before
// "@", another unit's name without its type), the held directory
// runDir's. Its conditions on other paths (the image's files) are taken
// to hold.
func systemdStarts(dropIn, unit, runDir string) bool {
	prefix, _, instance := strings.Cut(unit, "@")
	if !instance {
		prefix = strings.TrimSuffix(unit, filepath.Ext(unit))
	}
	spec := strings.NewReplacer("%n", unit, "%p", prefix)
	held := datacrypt.HeldDir("/run/phone")
	all, triggers, one := true, false, false
	for _, line := range strings.Split(dropIn, "\n") {
		cond, ok := strings.CutPrefix(line, "ConditionPathExists=")
		if !ok {
			continue
		}
		trigger := strings.HasPrefix(cond, "|")
		cond = strings.TrimPrefix(cond, "|")
		not := strings.HasPrefix(cond, "!")
		path := spec.Replace(strings.TrimPrefix(cond, "!"))
		holds := true
		if name, ok := strings.CutPrefix(path, held); ok && (name == "" || strings.HasPrefix(name, "/")) {
			_, err := os.Lstat(datacrypt.HeldDir(runDir) + name)
			holds = (err == nil) != not
		}
		if trigger {
			triggers, one = true, one || holds
		} else {
			all = all && holds
		}
	}
	return all && (!triggers || one)
}

// The data locked screen (phone-datalocked.service, phone-charger
// --data-locked) starts exactly where phone-datakeys keeps the Shell from
// starting: its conditions are the drop-in's on phone-display.service
// turned round, besides the Shell's own on the display. shell/ not as
// listed (a plain one with settings.json swapped in) holds the Shell back
// and starts the screen, which reads why from the Shell's held file; as
// listed again, the Shell starts and the screen does not; a factory reset
// pending holds the Shell back. It waits for phone-datakeys and holds
// nothing up: no Requires= (where phone-datakeys failed the rest boots as
// it would), no Before= (phone-telephonyd, emergency calls, starts all
// the same), a service started once it runs.
func TestTheDataLockedScreenStartsWhereTheShellDoesNot(t *testing.T) {
	read := func(p string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("..", "..", p))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	dropIn := read("yocto/meta-phone/recipes-phone/phone-fw/files/phone-datakeys.conf")
	locked := read("yocto/meta-phone/recipes-phone/phone-fw/files/phone-datalocked.service")
	shellUnit := read("yocto/meta-phone/recipes-phone/phone-fw/files/phone-display.service")
	p := newPhone(t)
	starts := func(when string, shell bool) {
		t.Helper()
		if got := systemdStarts(dropIn, "phone-display.service", p.runDir); got != shell {
			t.Errorf("%s: the Shell starts %v, want %v; held %v", when, got, shell, p.held())
		}
		if got := systemdStarts(locked, "phone-datalocked.service", p.runDir); got == shell {
			t.Errorf("%s: the data locked screen starts %v, want %v; held %v", when, got, !shell, p.held())
		}
	}
	if code, out := p.do("start"); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	starts("a new phone", true)

	// Made beside, the encrypted one kept: the fake kernel knows a
	// directory by its inode, which one made later can get again.
	sh, plain, de := filepath.Join(p.state, "shell"), filepath.Join(p.state, "shell.plain"), filepath.Join(p.state, "shell.de")
	if os.Mkdir(plain, 0o700) != nil || os.WriteFile(filepath.Join(plain, "settings.json"), []byte(`{"language":"en"}`), 0o600) != nil ||
		os.Rename(sh, de) != nil || os.Rename(plain, sh) != nil {
		t.Fatal("shell/")
	}
	code, out := p.do("start")
	why := p.held()["phone-display.service"]
	if code != 0 || why != "shell: not encrypted and not empty, listed as de\n" {
		t.Errorf("shell/ not as listed: exit %d, held %q\n%s", code, p.held(), out)
	}
	starts("shell/ not as listed", false)
	if want := "\nExecStart=/usr/bin/phone-charger --data-locked " + filepath.Join(datacrypt.HeldDir("/run/phone"), "phone-display.service") + " "; !strings.Contains(locked, want) {
		t.Errorf("phone-datalocked.service does not run %q", want)
	}

	if os.RemoveAll(sh) != nil || os.Rename(de, sh) != nil {
		t.Fatal("shell/ back")
	}
	if code, out := p.do("start"); code != 0 || len(p.held()) != 0 {
		t.Errorf("shell/ as listed again: exit %d, held %v\n%s", code, p.held(), out)
	}
	starts("shell/ as listed again", true)

	persist := filepath.Join(filepath.Dir(p.state), "slots")
	if err := wipe.Request(persist, wipe.FromSettings); err != nil {
		t.Fatal(err)
	}
	if code, out := p.do("start", "--persist-dir", persist); code != 0 || p.held()["phone-display.service"] == "" {
		t.Errorf("a factory reset pending: exit %d, held %v\n%s", code, p.held(), out)
	}
	starts("a factory reset pending", false)

	for _, line := range strings.Split(shellUnit, "\n") {
		if strings.HasPrefix(line, "Condition") && !strings.Contains(locked, "\n"+line+"\n") {
			t.Errorf("phone-datalocked.service lacks the Shell's %s", line)
		}
	}
	for _, re := range []string{`^Requires=`, `^BindsTo=`, `^Requisite=`, `^Before=`, `^Type=(?:oneshot|notify|forking)`} {
		if regexp.MustCompile(`(?m)` + re).MatchString(locked) {
			t.Errorf("phone-datalocked.service has %s: it holds the boot up", re)
		}
	}
	if !regexp.MustCompile(`(?m)^After=.*\bphone-datakeys\.service\b`).MatchString(locked) ||
		!regexp.MustCompile(`(?m)^WantedBy=multi-user\.target$`).MatchString(locked) {
		t.Errorf("phone-datalocked.service is not started after phone-datakeys by multi-user.target:\n%s", locked)
	}
}

// Where phone-datakeys fails there is no held directory: it never ran (a
// unit it requires failed), its start ended before holding anything back
// (an exit status: here a bad --crypt; a crash) or holding back failed.
// The Shell, whose drop-in requires phone-datakeys, does not start, and
// the data locked screen does (phone-charger then says the data key
// program failed: its file's directory is missing). A start that
// succeeds, again in this boot or at the restart's, makes the directory:
// the Shell starts and the screen does not. The screen is ordered after
// phone-datakeys, which ends before sysinit.target, so its condition
// sees how that went; it takes the panel from the display of a move a
// failed phone-datakeys left up, without Conflicts= (whose stop would
// cancel its start where phone-datakeys starts that display at boot).
// A board without crypt has none of them (TestInstalled).
func TestTheDataLockedScreenStartsWherePhoneDatakeysFailed(t *testing.T) {
	read := func(p string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("..", "..", p))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	dropIn := read("yocto/meta-phone/recipes-phone/phone-fw/files/phone-datakeys.conf")
	locked := read("yocto/meta-phone/recipes-phone/phone-fw/files/phone-datalocked.service")
	keys := read("yocto/meta-phone/recipes-phone/phone-fw/files/phone-datakeys.service")
	p := newPhone(t)
	starts := func(when string, code int, shell bool) {
		t.Helper()
		if got := code == 0 && systemdStarts(dropIn, "phone-display.service", p.runDir); got != shell {
			t.Errorf("%s: the Shell starts %v, want %v; phone-datakeys exit %d, held directory %v", when, got, shell, code, datacrypt.Started(p.runDir))
		}
		if got := systemdStarts(locked, "phone-datalocked.service", p.runDir); got == shell {
			t.Errorf("%s: the data locked screen starts %v, want %v; phone-datakeys exit %d, held directory %v", when, got, !shell, code,
				datacrypt.Started(p.runDir))
		}
	}
	starts("phone-datakeys never ran", 1, false)

	code, out := p.do("start", "--crypt", "IV_INO_LBLK_64")
	if code != 2 || datacrypt.Started(p.runDir) {
		t.Errorf("a bad --crypt: exit %d, held directory %v\n%s", code, datacrypt.Started(p.runDir), out)
	}
	starts("a bad --crypt", code, false)

	unheld := datacrypt.UnheldDir(p.runDir)
	if os.MkdirAll(filepath.Dir(unheld), 0o755) != nil || os.WriteFile(unheld, nil, 0o644) != nil {
		t.Fatal("unheld")
	}
	code, out = p.do("start")
	if code != 1 || datacrypt.Started(p.runDir) || !strings.Contains(out, "phone-datakeys: holding back []: ") {
		t.Errorf("holding back failed: exit %d, held directory %v\n%s", code, datacrypt.Started(p.runDir), out)
	}
	starts("holding back failed", code, false)

	if os.Remove(unheld) != nil {
		t.Fatal("unheld")
	}
	code, out = p.do("start")
	if code != 0 || !datacrypt.Started(p.runDir) {
		t.Errorf("started again: exit %d\n%s", code, out)
	}
	starts("started again in this boot", code, true)

	p.kern.Boot()
	p.runDir = filepath.Join(t.TempDir(), "run")
	code, out = p.do("start")
	starts("the restart", code, true)
	if code != 0 {
		t.Errorf("the restart: exit %d\n%s", code, out)
	}

	if want := "\nConditionPathExists=|!" + datacrypt.HeldDir("/run/phone") + "\n"; !strings.Contains(locked, want) {
		t.Errorf("phone-datalocked.service has no %q", strings.TrimSpace(want))
	}
	if !regexp.MustCompile(`(?m)^After=.*\bphone-datakeys\.service\b`).MatchString(locked) || strings.Contains(locked, "\nDefaultDependencies=no\n") ||
		!regexp.MustCompile(`(?m)^Before=.*\bsysinit\.target\b`).MatchString(keys) {
		t.Error("phone-datalocked.service's condition is not evaluated once phone-datakeys has ended")
	}
	if !strings.Contains(locked, "\nExecStartPre=-/usr/bin/systemctl stop phone-datamoving.service\n") ||
		regexp.MustCompile(`(?m)^Conflicts=.*\bphone-datamoving\.service\b`).MatchString(locked) {
		t.Error("phone-datalocked.service does not stop phone-datamoving.service before it starts, or conflicts with it")
	}
}

// Emergency calls from the data locked screen: it reaches telephonyd's
// socket (mode 0660, telephonyd's user and group) as root, which
// telephonyd lets call it all, as the Shell; it wants telephonyd and
// phone-audiod (the call's sound, which nothing else starts without the
// Shell) and does not wait for, require or go with telephonyd: the
// screen stands without it, and telephonyd's restarts leave it up.
func TestTheDataLockedScreenReachesTelephonyd(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "yocto/meta-phone/recipes-phone/phone-fw/files/phone-datalocked.service"))
	if err != nil {
		t.Fatal(err)
	}
	locked := string(raw)
	for _, re := range []string{`^User=`, `^DynamicUser=`, `^Group=`, `^CapabilityBoundingSet=`, `^PrivateUsers=`, `^RestrictAddressFamilies=`,
		`^(?:Inaccessible|ReadOnly)Paths=.*/run\b`, `^(?:Requires|BindsTo|PartOf|Requisite|Upholds|PropagatesStopTo|After|Before)=.*\bphone-telephonyd\.service\b`} {
		if regexp.MustCompile(`(?m)` + re).MatchString(locked) {
			t.Errorf("phone-datalocked.service has %s", re)
		}
	}
	wants := regexp.MustCompile(`(?m)^Wants=(.*)$`).FindAllStringSubmatch(locked, -1)
	var wanted []string
	for _, w := range wants {
		wanted = append(wanted, strings.Fields(w[1])...)
	}
	for _, u := range []string{"phone-telephonyd.service", "phone-audiod.service"} {
		if !slices.Contains(wanted, u) {
			t.Errorf("phone-datalocked.service does not want %s: Wants= %q", u, wanted)
		}
	}
}

// A template on the list is held back with each of its instances, whose
// names the list cannot know: dev/ not as listed (not encrypted, a file in
// it), phone-datakeys holds phone-devssh@.service back, and the drop-in,
// which systemd reads for every instance from the template's
// phone-devssh@.service.d/, keeps phone-devssh@usb0.service from starting;
// the units of the directories as listed start.
func TestStartHoldsBackEachInstanceOfATemplate(t *testing.T) {
	p := newPhone(t)
	p.do("start")
	// Made beside the encrypted one: the fake kernel knows a directory by its
	// inode, which one made where another was removed can get again.
	dev, plain := filepath.Join(p.state, "dev"), filepath.Join(p.state, "dev.plain")
	if os.Mkdir(plain, 0o700) != nil || os.WriteFile(filepath.Join(plain, "screenshot-20261215-120000.png"), nil, 0o600) != nil ||
		os.RemoveAll(dev) != nil || os.Rename(plain, dev) != nil {
		t.Fatal("dev/")
	}
	code, out := p.do("start")
	held := p.held()
	if code != 0 || !strings.Contains(out, "dev (de): not encrypted and not empty, listed as de\n") || len(held) != 1 ||
		!strings.HasPrefix(held["phone-devssh@.service"], "dev: not encrypted and not empty") {
		t.Errorf("exit %d, held %q\n%s", code, held, out)
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "yocto/meta-phone/recipes-phone/phone-fw/files/phone-datakeys.conf"))
	if err != nil {
		t.Fatal(err)
	}
	for unit, want := range map[string]bool{"phone-devssh@usb0.service": false, "phone-devssh@rndis0.service": false,
		"phone-display.service": true, "phone-smsd.socket": true, "phone-lastboot.service": true} {
		if got := systemdStarts(string(raw), unit, p.runDir); got != want {
			t.Errorf("%s starts: %v, want %v", unit, got, want)
		}
	}

	os.RemoveAll(dev)
	if code, out := p.do("start"); code != 0 || len(p.held()) != 0 || !systemdStarts(string(raw), "phone-devssh@usb0.service", p.runDir) {
		t.Errorf("dev/ made anew: exit %d, held %v\n%s", code, p.held(), out)
	}
}

// telephony/ is made and checked as any directory of the list, but not as
// listed it holds phone-telephonyd back never, emergency calls going
// through it: phone-datakeys says so, at boot and in status, and the
// service starts on whatever is there (its readers take locked files as
// locked). Not encrypted with files in it (a phone from before crypt, or
// one swapped offline), encrypted with the credential class's key, with
// no device class's key, or with a factory reset pending: never held
// back, and phone-fw gives it no drop-in.
func TestStartNeverHoldsBackTelephonyd(t *testing.T) {
	p := newPhone(t)
	if code, out := p.do("start"); code != 0 || !strings.Contains(out, "phone-datakeys: telephony (de): made\n") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "yocto/meta-phone/recipes-phone/phone-fw/files/phone-datakeys.conf"))
	if err != nil {
		t.Fatal(err)
	}
	starts := func(when string) {
		t.Helper()
		if _, held := p.held()["phone-telephonyd.service"]; held || !systemdStarts(string(raw), "phone-telephonyd.service", p.runDir) {
			t.Errorf("%s: phone-telephonyd.service held back: %v", when, p.held())
		}
	}

	// Each made beside, none encrypted removed: the fake kernel knows a
	// directory by its inode, which one made later can get again.
	tel, plain := filepath.Join(p.state, "telephony"), filepath.Join(p.state, "telephony.plain")
	if os.Mkdir(plain, 0o700) != nil || os.WriteFile(filepath.Join(plain, "telephony.json"), []byte(`{"log":[]}`), 0o600) != nil ||
		os.Rename(tel, filepath.Join(p.state, "telephony.de")) != nil || os.Rename(plain, tel) != nil {
		t.Fatal("telephony/")
	}
	code, out := p.do("start")
	if code != 0 || len(p.held()) != 0 || !strings.Contains(out, "phone-datakeys: telephony (de): not encrypted and not empty, listed as de\n") ||
		!strings.Contains(out, "phone-datakeys: not held back: phone-telephonyd.service\n") || strings.Contains(out, "phone-datakeys: held back: phone-telephonyd") {
		t.Errorf("not encrypted: exit %d, held %v\n%s", code, p.held(), out)
	}
	starts("not encrypted")
	if b, err := os.ReadFile(filepath.Join(tel, "telephony.json")); string(b) != `{"log":[]}` || err != nil {
		t.Errorf("its call log touched: %q, %v", b, err)
	}
	code, out = p.do("status")
	if code != 1 || !strings.Contains(out, "phone-datakeys: telephony (de): not encrypted and not empty, listed as de\n") ||
		!strings.Contains(out, "phone-datakeys: not held back at boot: phone-telephonyd.service (telephony: not encrypted and not empty, listed as de)\n") {
		t.Errorf("status: exit %d\n%s", code, out)
	}

	ce := filepath.Join(p.state, "telephony.ce")
	if os.Mkdir(ce, 0o700) != nil || os.Rename(tel, plain) != nil || os.Rename(ce, tel) != nil {
		t.Fatal("telephony/")
	}
	cePolicy, _ := datacrypt.PolicyFor(crypt, p.id("ce"))
	p.kern.Encrypt(tel, cePolicy)
	code, out = p.do("start")
	if code != 0 || len(p.held()) != 0 || !strings.Contains(out, "phone-datakeys: telephony (de): encrypted with the ce key, listed as de\n") {
		t.Errorf("encrypted with the ce key: exit %d, held %v\n%s", code, p.held(), out)
	}
	starts("encrypted with the ce key")

	p.open = func(string, string) (keystore.Backend, string, error) {
		return nil, "", errors.New("the device key is in the TEE, which does not answer")
	}
	p.kern.Boot()
	code, out = p.do("start")
	if code != 0 || !strings.Contains(out, "phone-datakeys: telephony (de): no de key: the device key is in the TEE") ||
		!strings.Contains(out, "phone-datakeys: not held back: phone-telephonyd.service\n") || p.held()["phone-smsd.service"] == "" {
		t.Errorf("no device class's key: exit %d, held %v\n%s", code, p.held(), out)
	}
	starts("no device class's key")

	persist := filepath.Join(filepath.Dir(p.state), "slots")
	if err := wipe.Request(persist, wipe.FromSettings); err != nil {
		t.Fatal(err)
	}
	if code, out := p.do("start", "--persist-dir", persist); code != 0 || len(p.held()) != len(listUnits()) ||
		!strings.Contains(out, "phone-datakeys: not held back: phone-telephonyd.service\n") {
		t.Errorf("a factory reset pending: exit %d, held %v\n%s", code, p.held(), out)
	}
	starts("a factory reset pending")
}

// sim-card/, the simulated SIM card that phone-nfcd and phone-telephonyd
// both read and write, not as listed (not encrypted, the card in it) holds
// phone-nfcd's socket and service back, as nfc/ does, and
// phone-telephonyd never: said at boot and in status, the card not
// touched.
func TestStartHoldsBackNfcdNotTelephonydForTheSimCard(t *testing.T) {
	p := newPhone(t)
	if code, out := p.do("start"); code != 0 || !strings.Contains(out, "phone-datakeys: sim-card (de): made\n") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	// Made beside the encrypted one, as in TestStartNeverHoldsBackTelephonyd.
	sim, plain := filepath.Join(p.state, "sim-card"), filepath.Join(p.state, "sim-card.plain")
	const card = `{"purses":{"transit":500}}`
	if os.Mkdir(plain, 0o700) != nil || os.WriteFile(filepath.Join(plain, "sim-card.json"), []byte(card), 0o640) != nil ||
		os.Rename(sim, filepath.Join(p.state, "sim-card.de")) != nil || os.Rename(plain, sim) != nil {
		t.Fatal("sim-card/")
	}
	const why = "sim-card: not encrypted and not empty, listed as de"
	code, out := p.do("start")
	held := p.held()
	if code != 0 || len(held) != 2 || held["phone-nfcd.socket"] != why+"\n" || held["phone-nfcd.service"] != why+"\n" ||
		!strings.Contains(out, "phone-datakeys: sim-card (de): not encrypted and not empty, listed as de\n") ||
		!strings.Contains(out, "phone-datakeys: not held back: phone-telephonyd.service\n") {
		t.Errorf("exit %d, held %q\n%s", code, held, out)
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "yocto/meta-phone/recipes-phone/phone-fw/files/phone-datakeys.conf"))
	if err != nil {
		t.Fatal(err)
	}
	for unit, want := range map[string]bool{"phone-nfcd.socket": false, "phone-nfcd.service": false, "phone-telephonyd.service": true,
		"phone-display.service": true} {
		if got := systemdStarts(string(raw), unit, p.runDir); got != want {
			t.Errorf("%s starts: %v, want %v", unit, got, want)
		}
	}
	if b, err := os.ReadFile(filepath.Join(sim, "sim-card.json")); string(b) != card || err != nil {
		t.Errorf("the card touched: %q, %v", b, err)
	}
	code, out = p.do("status")
	if code != 1 || !strings.Contains(out, "phone-datakeys: held back at boot: phone-nfcd.service ("+why+")\n") ||
		!strings.Contains(out, "phone-datakeys: not held back at boot: phone-telephonyd.service ("+why+")\n") {
		t.Errorf("status: exit %d\n%s", code, out)
	}
}

// kernelWith has start see a kernel whose ext4 takes encrypted directories
// or not.
func kernelWith(t *testing.T, encrypts bool) {
	was := kernelEncrypts
	kernelEncrypts = func() bool { return encrypts }
	t.Cleanup(func() { kernelEncrypts = was })
}

// A kernel without fscrypt: what is encrypted stays locked, so every unit
// of the list is held back.
func TestStartWithoutEncryption(t *testing.T) {
	p := newPhone(t)
	p.kern.Unsupported = true
	kernelWith(t, false)
	code, out := p.do("start")
	if code != 0 || len(p.held()) != len(listUnits()) || !strings.Contains(out, "no keys: where they are kept: ") {
		t.Errorf("exit %d, held %v\n%s", code, p.held(), out)
	}
	if _, err := os.Stat(keystore.DataKeysDir(p.state)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("keys made on a file system without encryption: %v", err)
	}
}

// A data partition made before its board encrypted the user data (its
// file system without the features, the kernel with them): the phone runs
// unencrypted as it did, no key made or added, nothing held back (the
// Shell's Settings among them, where the owner asks for the move), until
// the owner asks and the early boot allows a boot (43-phone-partitions.md
// §11.9); a request a boot was not allowed to act on is said, with why.
func TestStartOnAPartitionMadeBeforeEncryption(t *testing.T) {
	p := newPhone(t)
	p.kern.Unsupported = true
	kernelWith(t, true)
	datacrypt.FakeBootID("b1")
	t.Cleanup(func() { datacrypt.FakeBootID("") })
	persist := filepath.Join(filepath.Dir(p.state), "slots")
	settings := filepath.Join(p.state, "shell", "settings.json")
	os.MkdirAll(filepath.Dir(settings), 0o700)
	os.WriteFile(settings, []byte("{}"), 0o600)
	code, out := p.do("start", "--persist-dir", persist)
	if code != 0 || len(p.held()) != 0 || !strings.Contains(out, "phone-datakeys: the data partition was made before its board encrypted the user data: ") {
		t.Errorf("exit %d, held %v\n%s", code, p.held(), out)
	}
	if _, err := os.Stat(keystore.DataKeysDir(p.state)); !errors.Is(err, os.ErrNotExist) || p.kern.Added != 0 {
		t.Errorf("keys made (%v) or added (%d)", err, p.kern.Added)
	}
	if err := datacrypt.RequestMove(persist); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(persist, "datacrypt", "refused"), []byte("why=trial\nboot=b1\n"), 0o600)
	code, out = p.do("start", "--persist-dir", persist)
	if code != 0 || len(p.held()) != 0 || !strings.Contains(out, "phone-datakeys: the owner's request to move them: not at this boot: "+
		"this start is a new system's trial; at a start once it is marked good\n") {
		t.Errorf("asked: exit %d, held %v\n%s", code, p.held(), out)
	}
	if b, err := os.ReadFile(settings); err != nil || string(b) != "{}" {
		t.Errorf("settings: %q %v", b, err)
	}
}

// oldFiles are what a phone from before encryption held in listed
// directories, by path under the state directory.
var oldFiles = map[string]string{
	"shell/settings.json":     `{"theme":"dark"}`,
	"apps/org.example/state":  "the app's state",
	"media/photos/1.jpg":      strings.Repeat("jpeg", 5000),
	"../iwd/home.psk":         "[Security]\nPassphrase=secret\n",
	"keystore/keystored.json": "the keystore's own",
}

func (p *phone) writeOld() {
	for rel, text := range oldFiles {
		path := filepath.Join(p.state, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			p.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			p.t.Fatal(err)
		}
	}
}

func (p *phone) oldKept() {
	for rel, text := range oldFiles {
		if b, err := os.ReadFile(filepath.Join(p.state, rel)); err != nil || string(b) != text {
			p.t.Errorf("%s: %q %v", rel, b, err)
		}
	}
}

// The owner asked, and the early boot gave the file system the features
// and allowed this boot: the keys are made and added, each listed
// directory holding files moves into its class, nothing is held back, the
// request is done; the next boot finds them as listed.
func TestStartMovesAtTheOwnersRequest(t *testing.T) {
	p := newPhone(t)
	datacrypt.FakeBootID("b1")
	t.Cleanup(func() { datacrypt.FakeBootID("") })
	persist := filepath.Join(filepath.Dir(p.state), "slots")
	p.writeOld()
	if err := datacrypt.RequestMove(persist); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(persist, "datacrypt", "allowed"), []byte("boot=b1\n"), 0o600)
	code, out := p.do("start", "--persist-dir", persist)
	if code != 0 || len(p.held()) != 0 {
		t.Fatalf("exit %d, held %v\n%s", code, p.held(), out)
	}
	for _, want := range []string{"phone-datakeys: shell: moved into its class\n", "phone-datakeys: apps: moved into its class\n",
		"phone-datakeys: media: moved into its class\n", "phone-datakeys: ../iwd: moved into its class\n",
		"phone-datakeys: every directory of the list is in its class: the owner's request is done\n", "phone-datakeys: shell (de): as listed\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	p.oldKept()
	for path, class := range map[string]string{"shell": "de", "apps": "ce", "media": "ce", "../iwd": "de"} {
		want, _ := datacrypt.PolicyFor(crypt, p.id(class))
		if got, err := p.kern.Policy(filepath.Join(p.state, path)); got != want || err != nil {
			t.Errorf("%s: %v %v", path, got, err)
		}
	}
	if _, err := p.kern.Policy(filepath.Join(p.state, "keystore")); !errors.Is(err, datacrypt.ErrNotEncrypted) {
		t.Errorf("keystore (none): %v", err)
	}
	if datacrypt.MoveRequested(persist) {
		t.Error("the request left")
	}
	p.kern.Boot()
	datacrypt.FakeBootID("b2")
	if code, out := p.do("start", "--persist-dir", persist); code != 0 || len(p.held()) != 0 || strings.Contains(out, "moved") ||
		!strings.Contains(out, "media (ce): as listed\n") {
		t.Errorf("the next boot: exit %d, held %v\n%s", code, p.held(), out)
	}
	p.oldKept()
}

// failingAt is a fake kernel refusing once the policy of a directory
// named at: a move stopped there, as by a power cut.
type failingAt struct {
	*datacrypttest.Kernel
	at     string
	failed bool
}

func (k *failingAt) SetPolicy(dir string, p datacrypt.Policy) error {
	if filepath.Base(dir) == k.at && !k.failed {
		k.failed = true
		return errors.New("the power cut")
	}
	return k.Kernel.SetPolicy(dir, p)
}

// The owner asked and the early boot allowed this boot, but a lock-screen
// PIN wraps the credential class's key (set after the keys were made): the
// device class's directories move, the credential class's wait for the
// first unlock, which has the Shell move them (the board's crypt left in
// the run directory), and the units using them but the Shell and
// phone-keystored, which the unlock needs, are held back: none writes
// into one while it moves. The first unlock's key moves them; one it did
// not finish (stopped in the middle) waits for the next boot's first
// unlock, the other's units no longer held back; that one moves it all,
// the data file system trimmed once. Before, they waited at every boot,
// their units not held back, and nothing moved them.
func TestStartLeavesTheCredentialClassToTheFirstUnlock(t *testing.T) {
	p := newPhone(t)
	datacrypt.FakeBootID("b1")
	t.Cleanup(func() { datacrypt.FakeBootID("") })
	persist := filepath.Join(filepath.Dir(p.state), "slots")
	p.writeOld()
	p.do("start")
	dk, err := keystore.OpenDataKeys(p.state, keystore.NewSoftware(p.state))
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.ChangePIN("", "2468", nil); err != nil {
		t.Fatal(err)
	}
	allow := func(boot string) {
		t.Helper()
		p.kern.Boot()
		datacrypt.FakeBootID(boot)
		if err := os.WriteFile(filepath.Join(persist, "datacrypt", "allowed"), []byte("boot="+boot+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := datacrypt.RequestMove(persist); err != nil {
		t.Fatal(err)
	}
	allow("b1")
	code, out := p.do("start", "--persist-dir", persist)
	for _, want := range []string{"phone-datakeys: shell: moved into its class\n", "phone-datakeys: ../iwd: moved into its class\n",
		"phone-datakeys: apps: still to move: the ce key is not in the kernel\n", "phone-datakeys: media: still to move: the ce key is not in the kernel\n",
		"phone-datakeys: apps, media: moved by the Shell at the first unlock, once it has added the ce key\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if want := map[string]string{"phone-chatsrv.service": "apps: moved at the first unlock: held back until the next start\n"}; code != 0 || !maps.Equal(p.held(), want) {
		t.Errorf("exit %d, held %v, want %v\n%s", code, p.held(), want, out)
	}
	if b, err := os.ReadFile(datacrypt.AtUnlockFile(p.runDir)); err != nil || string(b) != crypt+"\n" || !datacrypt.AtUnlock(p.runDir, persist) {
		t.Errorf("left to the first unlock: %q %v", b, err)
	}
	if len(p.trims) > 0 {
		t.Errorf("trimmed before the last move: %q", p.trims)
	}

	unlock := func() map[string]datacrypt.Key {
		t.Helper()
		if _, err := dk.Add(datacrypt.CE, "2468", p.kern, filepath.Join(p.state, "keystore")); err != nil {
			t.Fatal(err)
		}
		return map[string]datacrypt.Key{datacrypt.DE: {ID: p.id(datacrypt.DE)}, datacrypt.CE: {ID: p.id(datacrypt.CE)}}
	}
	cut := &failingAt{Kernel: p.kern, at: "media.crypt-new"}
	r, err := datacrypt.MoveAtUnlock(cut, p.state, persist, p.runDir, datacrypt.Classes(), unlock())
	if err == nil || !slices.Equal(r.Moved, []string{"apps"}) || r.Done {
		t.Fatalf("the first unlock, cut short: %+v %v", r, err)
	}
	allow("b2")
	code, out = p.do("start", "--persist-dir", persist)
	if code != 0 || len(p.held()) != 0 || !strings.Contains(out, "phone-datakeys: media: moved by the Shell at the first unlock") ||
		!strings.Contains(out, "phone-datakeys: apps (ce): as listed\n") {
		t.Errorf("the next boot: exit %d, held %v\n%s", code, p.held(), out)
	}
	if _, err := os.Lstat(filepath.Join(p.state, "media.crypt-new")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy cut short: %v, want dropped", err)
	}
	r, err = datacrypt.MoveAtUnlock(p.kern, p.state, persist, p.runDir, datacrypt.Classes(), unlock())
	if err != nil || !slices.Equal(r.Moved, []string{"media"}) || !r.Done || r.Trim != "the data file system trimmed: 2048 KiB of free blocks discarded" {
		t.Fatalf("its first unlock: %+v %v", r, err)
	}
	p.oldKept()
	for _, d := range []string{"apps", "media"} {
		want, _ := datacrypt.PolicyFor(crypt, p.id(datacrypt.CE))
		if got, err := p.kern.Policy(filepath.Join(p.state, d)); got != want || err != nil {
			t.Errorf("%s: %v %v", d, got, err)
		}
	}
	if !slices.Equal(p.trims, []string{p.state}) {
		t.Errorf("trimmed %q, want once", p.trims)
	}
	p.kern.Boot()
	datacrypt.FakeBootID("b3")
	if code, out := p.do("start", "--persist-dir", persist); code != 0 || len(p.held()) != 0 || strings.Contains(out, "moved") ||
		datacrypt.AtUnlock(p.runDir, persist) {
		t.Errorf("the boot after: exit %d, held %v\n%s", code, p.held(), out)
	}
	if _, out := p.do("status", "--persist-dir", persist); !strings.Contains(out, "; the file system's free blocks were trimmed then\n") {
		t.Errorf("status:\n%s", out)
	}
}

// The owner asked, but the early boot did not allow this boot (its note
// names an earlier one): nothing moves, the directories left to move hold
// back nothing, as before the request, and why is said. Without a request
// a listed directory there unencrypted with files in it holds its units
// back, as before.
func TestStartLeavesTheMoveToAnAllowedBoot(t *testing.T) {
	p := newPhone(t)
	datacrypt.FakeBootID("b2")
	t.Cleanup(func() { datacrypt.FakeBootID("") })
	persist := filepath.Join(filepath.Dir(p.state), "slots")
	p.writeOld()
	if err := datacrypt.RequestMove(persist); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(persist, "datacrypt", "allowed"), []byte("boot=b1\n"), 0o600)
	code, out := p.do("start", "--persist-dir", persist)
	if code != 0 || len(p.held()) != 0 {
		t.Errorf("exit %d, held %v\n%s", code, p.held(), out)
	}
	for _, want := range []string{"phone-datakeys: the owner's request to move the directories into their classes: not at this boot: " +
		"the early boot left no note allowing this boot\n", "phone-datakeys: shell (de): unencrypted, still to move\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if _, err := p.kern.Policy(filepath.Join(p.state, "shell")); !errors.Is(err, datacrypt.ErrNotEncrypted) {
		t.Errorf("shell: %v, want not moved", err)
	}
	p.oldKept()
	if err := os.RemoveAll(filepath.Join(persist, "datacrypt")); err != nil {
		t.Fatal(err)
	}
	if code, out := p.do("start", "--persist-dir", persist); code != 0 || p.held()["phone-display.service"] == "" {
		t.Errorf("without the request: exit %d, held %v\n%s", code, p.held(), out)
	}
}

// status says where the owner's request to move the directories stands
// (what Settings shows): not made on a partition from before encryption,
// this boot's refusal and why (room with what it needs and has), what is
// left, a move a record says stopped, then the move done.
func TestStatusSaysTheMove(t *testing.T) {
	p := newPhone(t)
	datacrypt.FakeBootID("b1")
	t.Cleanup(func() { datacrypt.FakeBootID("") })
	persist := filepath.Join(filepath.Dir(p.state), "slots")
	status := func(wants ...string) {
		t.Helper()
		_, out := p.do("status", "--persist-dir", persist)
		for _, want := range wants {
			if !strings.Contains(out, "phone-datakeys: "+want) {
				t.Errorf("no %q in\n%s", want, out)
			}
		}
	}
	note := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(persist, "datacrypt", name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p.writeOld()
	p.kern.Unsupported = true
	kernelWith(t, true)
	status("the data partition was made before its board encrypted the user data: unencrypted until the owner asks for the move (Settings)\n")
	if err := datacrypt.RequestMove(persist); err != nil {
		t.Fatal(err)
	}
	note("refused", "why=trial\nboot=b1\n")
	status("the owner's request to move the directories into their classes: made 20",
		"this boot: not moved: this start is a new system's trial; at a start once it is marked good\n")
	p.kern.Unsupported = false
	note("refused", "why=room\nneed=1048576\nfree=204800\nboot=b1\n")
	status("this boot: not moved: no room on the data partition for the largest directory to move: 1024 KiB needed, 200 KiB free\n",
		"still to move: shell, apps, media, ../iwd\n")
	note("refused", "why=room\nboot=b0\n")
	note("move", "copy media\n")
	status("this boot: not moved: the early boot left no note allowing this boot\n",
		"media: its move stopped before it was done; the next boot allowed goes on with it\n")
	os.Remove(filepath.Join(persist, "datacrypt", "move"))
	note("allowed", "boot=b1\n")
	status("this boot: allowed to move them\n")
	if code, out := p.do("start", "--persist-dir", persist); code != 0 || !strings.Contains(out, "the owner's request is done") {
		t.Fatalf("start: exit %d\n%s", code, out)
	}
	_, out := p.do("status", "--persist-dir", persist)
	if !strings.Contains(out, "phone-datakeys: the directories of the list moved into their classes 20") || strings.Contains(out, "request") ||
		strings.Contains(out, "still to move") {
		t.Errorf("done:\n%s", out)
	}
}

func TestStartWithoutTheBackend(t *testing.T) {
	p := newPhone(t)
	p.open = func(string, string) (keystore.Backend, string, error) {
		return nil, "", errors.New("the device key is in the TEE, which does not answer")
	}
	code, out := p.do("start")
	held := p.held()
	if code != 0 || !strings.Contains(held["phone-keystored.service"], "keystore/de: no de key: the device key is in the TEE") ||
		!strings.Contains(out, "keystore (none): made\n") {
		t.Errorf("exit %d, held %q\n%s", code, held, out)
	}
}

// teePhone is Kario's TA for phone-datakeys: the Ed25519 device key and
// the data keys (tatest's).
type teePhone struct {
	*tatest.Data
	key ed25519.PrivateKey
}

func (f *teePhone) Version() (uint32, uint32, error) { return ta.Protocol, 1 << ta.Ed25519, nil }

func (f *teePhone) Generate(ta.Alg, uint32) ([]byte, error) {
	if f.key != nil {
		return nil, &ta.Error{Op: "generate", Result: ta.ResultAccessConflict, Origin: ta.OriginTrustedApp}
	}
	_, f.key, _ = ed25519.GenerateKey(rand.Reader)
	return f.key.Public().(ed25519.PublicKey), nil
}

func (f *teePhone) PublicKey(ta.Alg, uint32) ([]byte, error) {
	if f.key == nil {
		return nil, &ta.Error{Op: "public", Result: ta.ResultItemNotFound, Origin: ta.OriginTrustedApp}
	}
	return f.key.Public().(ed25519.PublicKey), nil
}

func (f *teePhone) Sign(_ ta.Alg, _ uint32, msg []byte) ([]byte, error) {
	return ed25519.Sign(f.key, msg), nil
}

func (f *teePhone) Statement(string, string, string) ([]byte, []byte, error) {
	return nil, nil, errors.New("no statements here")
}

func (f *teePhone) Close() error { return nil }

// overTA is phone-datakeys' opener (required) on an image with Kario's TA,
// its file and the TEE's driver files in a temporary directory: the TA is
// f, or the TEE does not answer (dialErr).
func overTA(t *testing.T, f *teePhone, dialErr error) opener {
	t.Helper()
	dir := t.TempDir()
	device, taFile := filepath.Join(dir, "tee0"), filepath.Join(dir, ta.UUID+".ta")
	for _, p := range []string{device, taFile} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return required(func(string) keystore.TEE {
		return keystore.TEE{Device: device, TAFile: taFile, Dial: func(string) (keystore.TA, error) {
			if dialErr != nil {
				return nil, dialErr
			}
			return f, nil
		}}
	})
}

// On an image with Kario's TA a new phone's data keys are the TA's: made
// and wrapped there, the device class's added at each boot, status saying
// where; a boot where the TA does not answer adds no key and holds back
// the list's units. A new phone whose TA does not answer gets no keys,
// rather than software ones it would keep for good: no device key, no
// data key, every unit held back.
func TestStartWithTheTA(t *testing.T) {
	f := &teePhone{Data: tatest.NewData()}
	p := newPhone(t)
	p.open = overTA(t, f, nil)
	code, out := p.do("start")
	if code != 0 || len(p.held()) != 0 || !strings.Contains(out, "the keystore's backend: "+keystore.TEEReason+", a new phone\n") {
		t.Fatalf("exit %d, held %v\n%s", code, p.held(), out)
	}
	for _, c := range classes {
		if in, err := keystore.DataKeyInTA(p.state, c); !in || err != nil {
			t.Errorf("the %s key in the TA: %v %v", c, in, err)
		}
	}
	de := p.id(datacrypt.DE)
	if p.kern.Key(de) == nil {
		t.Fatal("the device class's key is not in the kernel")
	}
	if code, out := p.do("status"); code != 0 || !strings.Contains(out, "the de key "+de.String()+": wrapped in Kario's TA\n") {
		t.Errorf("status: exit %d\n%s", code, out)
	}
	p.kern.Boot()
	if code, out := p.do("start"); code != 0 || len(p.held()) != 0 || p.kern.Key(de) == nil || !strings.Contains(out, " records\n") {
		t.Errorf("the next boot: exit %d, held %v\n%s", code, p.held(), out)
	}
	p.kern.Boot()
	p.open = overTA(t, f, ta.ErrTimeout)
	if code, out := p.do("start"); code != 0 || p.kern.Key(de) != nil || len(p.held()) != len(listUnits()) || !strings.Contains(out, keystore.NoSoftwareKey) {
		t.Errorf("the TA not answering: exit %d, held %v\n%s", code, p.held(), out)
	}

	q := newPhone(t)
	q.open = overTA(t, &teePhone{Data: tatest.NewData()}, ta.ErrTimeout)
	code, out = q.do("start")
	if code != 0 || len(q.held()) != len(listUnits()) || !strings.Contains(out, "no keys: a new phone, and Kario's TA (") || !strings.Contains(out, keystore.NoSoftwareKey) {
		t.Errorf("a new phone, the TA not answering: exit %d, held %v\n%s", code, q.held(), out)
	}
	for _, name := range []string{"keystore/device.key", "keystore/data-keys/de.json", "keystore/data-keys/ce.json"} {
		if _, err := os.Stat(filepath.Join(q.state, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s on a new phone whose TA does not answer: %v", name, err)
		}
	}
	if _, out := q.do("status"); strings.Contains(out, "wrapped") {
		t.Errorf("status without keys:\n%s", out)
	}
}

// taBlob is the blob of class's key in state, as its file has it.
func taBlob(t *testing.T, state, class string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(keystore.DataKeysDir(state), class+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var k keystore.DataKey
	if err := json.Unmarshal(raw, &k); err != nil {
		t.Fatal(err)
	}
	blob, err := base64.StdEncoding.DecodeString(k.Blob)
	if err != nil {
		t.Fatal(err)
	}
	return blob
}

// A factory reset on an image with Kario's TA ends the keys the TA kept
// for the installation it wiped: the wipe keeps the record of the TA's
// device key and of the data classes' domains, and the next start
// destroys the old installation's in the TA before it makes the new
// keys. The old blobs open nowhere, the new ones do, the record names the
// new domains alone and the TA keeps their two wraps. Before, the old
// installation's wraps stayed in the TA for good, and opened.
func TestFactoryResetEndsTheTAKeys(t *testing.T) {
	f := &teePhone{Data: tatest.NewData()}
	p := newPhone(t)
	p.open = overTA(t, f, nil)
	if code, out := p.do("start"); code != 0 || len(p.held()) != 0 {
		t.Fatalf("exit %d, held %v\n%s", code, p.held(), out)
	}
	var oldClasses, oldBlobs [][]byte
	for _, c := range classes {
		class, err := keystore.TEEDataClass(p.state, c)
		if err != nil {
			t.Fatal(err)
		}
		oldClasses, oldBlobs = append(oldClasses, class), append(oldBlobs, taBlob(t, p.state, c))
	}
	persist := filepath.Join(filepath.Dir(p.state), "slots")
	if err := wipe.Request(persist, wipe.FromSettings); err != nil {
		t.Fatal(err)
	}
	if _, err := wipe.Boot(p.state, persist); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"iwd", "bluetooth"} {
		if err := os.RemoveAll(filepath.Join(filepath.Dir(p.state), d)); err != nil {
			t.Fatal(err)
		}
	}
	p.kern.Boot()
	if code, out := p.do("start", "--persist-dir", persist); code != 0 || len(p.held()) != 0 {
		t.Fatalf("after the reset: exit %d, held %v\n%s", code, p.held(), out)
	}
	for i, class := range oldClasses {
		if _, err := f.DataUnwrap(class, oldBlobs[i], nil); !ta.IsResult(err, ta.ResultItemNotFound) || f.Wraps(class) != 0 {
			t.Errorf("the %s key of before the reset: %v, %d wraps in the TA", classes[i], err, f.Wraps(class))
		}
	}
	var doms []string
	for _, c := range classes {
		class, err := keystore.TEEDataClass(p.state, c)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.DataUnwrap(class, taBlob(t, p.state, c), nil); err != nil {
			t.Errorf("the new %s key: %v", c, err)
		}
		doms = append(doms, hex.EncodeToString(ta.DataDomain(class)))
	}
	raw, err := os.ReadFile(keystore.DeviceTEEPath(p.state))
	if err != nil {
		t.Fatal(err)
	}
	var rec struct {
		Data []string `json:"data"`
	}
	if err := json.Unmarshal(raw, &rec); err != nil || !slices.Equal(slices.Sorted(slices.Values(rec.Data)), slices.Sorted(slices.Values(doms))) {
		t.Errorf("the record %s (%v), want the domains %v", raw, err, doms)
	}
	if n := f.Objects(); n != len(classes) {
		t.Errorf("the TA keeps %d wraps, want %d", n, len(classes))
	}
}

func TestStartUnderAnEncryptedKeystore(t *testing.T) {
	p := newPhone(t)
	ks := filepath.Join(p.state, "keystore")
	os.MkdirAll(ks, 0o700)
	stranger, _ := datacrypt.PolicyFor(crypt, datacrypt.KeyIdentifier([]byte("someone else's")))
	p.kern.Encrypt(ks, stranger)
	code, out := p.do("start")
	if code != 0 || len(p.held()) != len(listUnits()) || !strings.Contains(out, "no keys: where they are kept: ") {
		t.Errorf("exit %d, held %v\n%s", code, p.held(), out)
	}
	if entries, _ := os.ReadDir(ks); len(entries) != 0 {
		t.Errorf("written into it: %v", entries)
	}
}

// A factory reset whose wipe did not finish at this boot, after destroying
// the keys: its request still in the persistent area, the old encrypted
// directories still there. No key is made or added, nothing is made, and
// every unit of the list is held back; the boot whose wipe finishes (the
// data partition made anew, the request gone) starts as a new phone.
func TestStartWhileAWipeIsPending(t *testing.T) {
	p := newPhone(t)
	persist := filepath.Join(filepath.Dir(p.state), "slots")
	if code, out := p.do("start", "--persist-dir", persist); code != 0 || len(p.held()) != 0 {
		t.Fatalf("exit %d, held %v\n%s", code, p.held(), out)
	}
	if err := wipe.Request(persist, wipe.FromSettings); err != nil {
		t.Fatal(err)
	}
	for _, rel := range wipe.Destroy {
		if err := os.RemoveAll(filepath.Join(p.state, rel)); err != nil {
			t.Fatal(err)
		}
	}
	p.kern.Boot()
	code, out := p.do("start", "--persist-dir", persist)
	held := p.held()
	if code != 0 || !strings.Contains(out, "phone-datakeys: a factory reset is pending in "+persist+": ") || len(held) != len(listUnits()) {
		t.Errorf("exit %d, held %v\n%s", code, held, out)
	}
	for u, why := range held {
		if why != "a factory reset is pending: its wipe did not finish at this boot\n" {
			t.Errorf("%s held back for %q", u, why)
		}
	}
	if _, err := os.Stat(keystore.DataKeysDir(p.state)); !errors.Is(err, os.ErrNotExist) || p.kern.Added != 0 {
		t.Errorf("keys made (%v) or added (%d) while a factory reset is pending", err, p.kern.Added)
	}

	for _, d := range []string{p.state, filepath.Join(filepath.Dir(p.state), "iwd"), filepath.Join(filepath.Dir(p.state), "bluetooth"),
		filepath.Join(persist, "wipe")} {
		if err := os.RemoveAll(d); err != nil {
			t.Fatal(err)
		}
	}
	p.kern = datacrypttest.New()
	if code, out := p.do("start", "--persist-dir", persist); code != 0 || len(p.held()) != 0 || p.kern.Key(p.id("de")) == nil {
		t.Errorf("after the wipe: exit %d, held %v\n%s", code, p.held(), out)
	}
}

// stop takes the keys out of the kernel as a power-off does (phone-shell's
// restart in place): the next start finds the credential class's key, now
// under a PIN, out of the kernel and its directory locked. Where there are
// no keys, or they are out already, it does nothing; one the kernel keeps
// is said.
func TestStop(t *testing.T) {
	p := newPhone(t)
	if code, out := p.do("stop"); code != 0 || out != "" {
		t.Errorf("no keys yet: exit %d\n%s", code, out)
	}
	p.do("start")
	dk, err := keystore.OpenDataKeys(p.state, keystore.NewSoftware(p.state))
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.ChangePIN("", "2468", nil); err != nil {
		t.Fatal(err)
	}
	de, ce := p.id("de"), p.id("ce")
	code, out := p.do("stop")
	if code != 0 || out != "phone-datakeys: the de key "+de.String()+": out of the kernel\nphone-datakeys: the ce key "+ce.String()+": out of the kernel\n" {
		t.Errorf("exit %d\n%s", code, out)
	}
	if p.kern.Key(de) != nil || p.kern.Key(ce) != nil {
		t.Error("a key still in the kernel")
	}
	if code, _ := p.do("stop"); code != 0 {
		t.Errorf("again: exit %d", code)
	}
	if code, out := p.do("start"); code != 0 || !strings.Contains(out, "the ce key "+ce.String()+": under the lock-screen PIN") ||
		p.kern.Key(de) == nil || p.kern.Key(ce) != nil {
		t.Errorf("the next start: exit %d\n%s", code, out)
	}

	var said bytes.Buffer
	code = run([]string{"stop", "--crypt", crypt, "--state-dir", p.state}, &said, keeping{p.kern}, p.open)
	if code != 1 || !strings.HasPrefix(said.String(), "phone-datakeys: the de key: still present after its removal\n") || p.kern.Key(de) == nil {
		t.Errorf("a key the kernel keeps: exit %d\n%s", code, said.String())
	}
}

// keeping is a kernel whose keys outlive their removal, as another user's
// claim keeps one.
type keeping struct{ *datacrypttest.Kernel }

func (keeping) RemoveKey(string, datacrypt.Identifier) error { return nil }

// A key files still open keep (an app of the restart still ending) is
// removed again until they are closed, within busyFor, and said after it.
func TestStopWhileFilesAreOpen(t *testing.T) {
	p := newPhone(t)
	p.do("start")
	de := p.id("de")
	b := &busy{Kernel: p.kern, left: 3}
	var said bytes.Buffer
	if code := run([]string{"stop", "--crypt", crypt, "--state-dir", p.state}, &said, b, p.open); code != 0 || p.kern.Key(de) != nil {
		t.Errorf("closed after 3 tries: exit %d\n%s", code, said.String())
	}

	p.do("start")
	saved := busyFor
	busyFor = 300 * time.Millisecond
	t.Cleanup(func() { busyFor = saved })
	b.left = 1000
	said.Reset()
	code := run([]string{"stop", "--crypt", crypt, "--state-dir", p.state}, &said, b, p.open)
	if code != 1 || !strings.Contains(said.String(), "phone-datakeys: the de key: removing key "+de.String()+": files in use keep the key\n") {
		t.Errorf("never closed: exit %d\n%s", code, said.String())
	}
}

// busy is a kernel whose first left removals find files open under the
// key.
type busy struct {
	*datacrypttest.Kernel
	left int
}

func (b *busy) RemoveKey(mnt string, id datacrypt.Identifier) error {
	if b.left > 0 {
		b.left--
		return fmt.Errorf("removing key %s: %w", id, datacrypt.ErrKeyBusy)
	}
	return b.Kernel.RemoveKey(mnt, id)
}

func TestBadArguments(t *testing.T) {
	var out bytes.Buffer
	for _, args := range [][]string{nil, {"stop"}, {"forget", "--crypt", crypt}, {"start"}, {"start", "--crypt", "IV_INO_LBLK_64"}, {"status", "--crypt", crypt, "x"}} {
		out.Reset()
		if code := run(args, &out, datacrypttest.New(), software); code != 2 {
			t.Errorf("%q: exit %d\n%s", args, code, out.String())
		}
	}
}

// The image has it: kario-system runs it, stage.sh links it, phone-fw
// installs its unit and its drop-in for each unit of the list apart
// (phone-fw-datakeys), and only a board with crypt installs that.
func TestInstalled(t *testing.T) {
	read := func(p string) string {
		raw, err := os.ReadFile(filepath.Join("..", "..", p))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if !regexp.MustCompile(`for b in [^;]* phone-datakeys[ ;]`).MatchString(read("scripts/stage.sh")) {
		t.Error("stage.sh does not link phone-datakeys to kario-system")
	}
	if !regexp.MustCompile(`"phone-datakeys": +datakeyscmd\.Main,`).MatchString(read("cmd/kario-system/main.go")) {
		t.Error("kario-system does not run phone-datakeys")
	}
	fw := "yocto/meta-phone/recipes-phone/phone-fw/"
	recipe := read(fw + "phone-fw_0.1.bb")
	m := regexp.MustCompile(`(?m)^PHONE_DATAKEYS_UNITS = "([^"]*)"$`).FindStringSubmatch(recipe)
	units := listUnits()
	if m == nil {
		t.Fatal("phone-fw has no PHONE_DATAKEYS_UNITS")
	}
	got := strings.Fields(m[1])
	slices.Sort(got)
	if !slices.Equal(got, units) {
		t.Errorf("PHONE_DATAKEYS_UNITS %v, the list's units %v", got, units)
	}
	// Its drop-in's Requires= would stop it where phone-datakeys failed.
	if slices.Contains(got, "phone-telephonyd.service") {
		t.Error("phone-telephonyd.service gets phone-datakeys.conf")
	}
	// phone-datakeys makes a listed directory root's, 0700, before
	// systemd-tmpfiles-setup.service; one that a unit without a
	// StateDirectory= of it reaches as another user is given its owner and
	// mode by tmpfiles.d, which a d line does to one that is there.
	listed := map[string]bool{}
	for _, d := range datacrypt.Classes() {
		listed[d.Path] = true
	}
	tmpfiles := read(fw + "files/phone-tmpfiles.conf")
	for dir, line := range map[string]string{
		"dev": "d /var/lib/phone/dev 0700 dev dev -",
		// The SSH server reads authorized_keys as the developer account.
		"devkeys":    "d /var/lib/phone/devkeys 0755 root root -",
		"pushgw-tls": "d /var/lib/phone/pushgw-tls 0750 root phone-pushd -",
		"sim-card":   "d /var/lib/phone/sim-card 2770 phone-telephonyd phone-telephonyd -",
	} {
		if !listed[dir] {
			t.Errorf("%s is not on the list", dir)
		}
		if !strings.Contains("\n"+tmpfiles, "\n"+line+"\n") {
			t.Errorf("phone-tmpfiles.conf: no %q", line)
		}
	}
	// One that a service running as a user of its own names in
	// StateDirectory= is handed over by systemd before each start, and
	// whatever an older image left in it as root by the boot's tmpfiles.d
	// (Z), the key's policy staying (17-app-sandbox.md §5.8).
	for dir, unit := range map[string]string{"smsd": "phone-smsd.service", "nfc": "phone-nfcd.service", "ime": "phone-imed.service"} {
		user := strings.TrimSuffix(unit, ".service")
		if !listed[dir] {
			t.Errorf("%s is not on the list", dir)
		}
		service := read(fw + "files/" + unit)
		for _, want := range []string{"\nUser=" + user + "\n", "\nStateDirectory=phone/" + dir + "\n", "\nStateDirectoryMode=0700\n"} {
			if !strings.Contains(service, want) {
				t.Errorf("%s: no %q", unit, strings.TrimSpace(want))
			}
		}
		if line := "Z /var/lib/phone/" + dir + " - " + user + " " + user + " -"; !strings.Contains("\n"+tmpfiles, "\n"+line+"\n") {
			t.Errorf("phone-tmpfiles.conf: no %q", line)
		}
	}
	// phone-imed starts at its first request, maybe once the data
	// partition is full, where systemd cannot make its StateDirectory=:
	// the boot makes it while there is room.
	if line := "d /var/lib/phone/ime 0700 phone-imed phone-imed -"; !strings.Contains("\n"+tmpfiles, "\n"+line+"\n") {
		t.Errorf("phone-tmpfiles.conf: no %q", line)
	}
	elsewhere := map[string]string{
		"iwd.service":           "yocto/meta-phone/dynamic-layers/openembedded-layer/recipes-connectivity/iwd/iwd_%.bbappend",
		"bluetooth.service":     "yocto/meta-phone/recipes-connectivity/bluez5/bluez5_%.bbappend",
		"phone-devssh@.service": "yocto/meta-phone/recipes-phone/phone-devssh/files/phone-devssh@.service",
	}
	for _, u := range units {
		have := filepath.Join(fw, "files", u)
		if b, ok := elsewhere[u]; ok {
			have = b
		}
		if _, err := os.Stat(filepath.Join("..", "..", have)); err != nil {
			t.Errorf("the list holds back %s, which neither phone-fw nor the recipe that has it has: %v", u, err)
		}
	}
	for _, want := range []string{"file://phone-datakeys.service", "file://phone-datakeys.conf", "file://phone-datalocked.service",
		"sed -i 's/@CRYPT@/${PHONE_CRYPT}/' ${D}${systemd_system_unitdir}/phone-datakeys.service",
		"${systemd_system_unitdir}/$u.d/phone-datakeys.conf", "install -m 0644 ${UNPACKDIR}/phone-datalocked.service ${D}${systemd_system_unitdir}/\n",
		`SYSTEMD_SERVICE:${PN}-datakeys = "phone-datakeys.service phone-datalocked.service"`} {
		if !strings.Contains(recipe, want) {
			t.Errorf("phone-fw: no %s", want)
		}
	}
	// The data locked screen goes with phone-datakeys, in no other package.
	seen := false
	for _, m := range regexp.MustCompile(`(?m)^FILES:\$\{PN\}(-[\w-]+)? *[+.?:]?= *"([^"]*)"`).FindAllStringSubmatch(recipe, -1) {
		seen = seen || m[1] == "-datakeys"
		if has := strings.Contains(m[2], "${systemd_system_unitdir}/phone-datalocked.service"); has != (m[1] == "-datakeys") {
			t.Errorf("FILES:${PN}%s has phone-datalocked.service: %v", m[1], has)
		}
	}
	if !seen {
		t.Error("phone-fw: no FILES:${PN}-datakeys")
	}
	unit := read(fw + "files/phone-datakeys.service")
	if !strings.Contains(unit, "\nExecStart=/usr/bin/phone-datakeys start --crypt @CRYPT@\n") {
		t.Errorf("phone-datakeys.service:\n%s", unit)
	}
	dropIn := read(fw + "files/phone-datakeys.conf")
	for _, want := range []string{"\nRequires=phone-datakeys.service\n", "\nAfter=phone-datakeys.service\n",
		"\nConditionPathExists=!" + datacrypt.HeldDir("/run/phone") + "/%n\n", "\nConditionPathExists=!" + datacrypt.HeldDir("/run/phone") + "/%p@.service\n"} {
		if !strings.Contains(dropIn, want) {
			t.Errorf("phone-datakeys.conf: no %q", want)
		}
	}
	image := read("yocto/meta-phone/recipes-core/images/phone-image.bb")
	if !strings.Contains(image, `IMAGE_INSTALL:append = "${@' phone-fw-datakeys' if d.getVar('PHONE_CRYPT') else ''}"`) {
		t.Error("phone-image.bb does not install phone-fw-datakeys where PHONE_CRYPT is set")
	}

	tee := "yocto/meta-phone/dynamic-layers/meta-arm/recipes-security/phone-tee/"
	recipe = read(tee + "phone-tee_0.1.bb")
	for _, f := range []string{"phone-datakeys-tee.conf", "tee-supplicant-phone.conf"} {
		if !regexp.MustCompile(`(?m)^SRC_URI \+= "[^"]*\bfile://` + regexp.QuoteMeta(f) + `[ "]`).MatchString(recipe) {
			t.Errorf("phone-tee: no file://%s in SRC_URI", f)
		}
	}
	for _, want := range []string{"${UNPACKDIR}/phone-datakeys-tee.conf ${D}${systemd_system_unitdir}/phone-datakeys.service.d/phone-tee.conf",
		"${UNPACKDIR}/tee-supplicant-phone.conf ${D}${systemd_system_unitdir}/tee-supplicant@.service.d/phone-tee.conf",
		"${systemd_system_unitdir}/phone-datakeys.service.d/", "${systemd_system_unitdir}/tee-supplicant@.service.d/"} {
		if !strings.Contains(recipe, want) {
			t.Errorf("phone-tee: no %s", want)
		}
	}
	if after := read(tee + "files/phone-datakeys-tee.conf"); !strings.Contains(after, "\n[Unit]\nWants=tee-supplicant@teepriv0.service\nAfter=tee-supplicant@teepriv0.service\n") {
		t.Errorf("phone-datakeys-tee.conf:\n%s", after)
	}
	storage := read(tee + "files/tee-supplicant-phone.conf")
	if !strings.Contains(storage, "\n[Service]\nStateDirectory=tee\n") || regexp.MustCompile(`(?m)^(After|Requires)=.*local-fs`).MatchString(storage) {
		t.Errorf("tee-supplicant-phone.conf:\n%s", storage)
	}
	if !strings.Contains(read(fw+"files/phone-datakeys.service"), "\nDefaultDependencies=no\n") {
		t.Error("phone-datakeys.service has the default dependencies, after sysinit.target")
	}
}
