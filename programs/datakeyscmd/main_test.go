package datakeyscmd

import (
	"bytes"
	"errors"
	"fmt"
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
}

func newPhone(t *testing.T) *phone {
	dir := t.TempDir()
	return &phone{t: t, kern: datacrypttest.New(), state: filepath.Join(dir, "phone"), runDir: filepath.Join(dir, "run"), open: software}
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
	for path, class := range map[string]string{"keystore/de": "de", "keystore/ce": "ce", "shell": "de", "smsd": "de", "dev": "de", "../iwd": "de", "../bluetooth": "de"} {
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

// systemdStarts: systemd starts unit with the drop-in as far as its
// conditions on the held files go (ConditionPathExists=!, each to hold),
// %n and %p expanded as systemd.unit(5) has them (the unit's name; an
// instance's part before "@", another unit's name without its type), the
// held directory runDir's.
func systemdStarts(dropIn, unit, runDir string) bool {
	prefix, _, instance := strings.Cut(unit, "@")
	if !instance {
		prefix = strings.TrimSuffix(unit, filepath.Ext(unit))
	}
	spec := strings.NewReplacer("%n", unit, "%p", prefix)
	for _, line := range strings.Split(dropIn, "\n") {
		if path, ok := strings.CutPrefix(line, "ConditionPathExists=!"); ok {
			path = strings.Replace(spec.Replace(path), datacrypt.HeldDir("/run/phone"), datacrypt.HeldDir(runDir), 1)
			if _, err := os.Lstat(path); err == nil {
				return false
			}
		}
	}
	return true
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
	for _, want := range []string{"file://phone-datakeys.service", "file://phone-datakeys.conf",
		"sed -i 's/@CRYPT@/${PHONE_CRYPT}/' ${D}${systemd_system_unitdir}/phone-datakeys.service",
		"${systemd_system_unitdir}/$u.d/phone-datakeys.conf", `SYSTEMD_SERVICE:${PN}-datakeys = "phone-datakeys.service"`} {
		if !strings.Contains(recipe, want) {
			t.Errorf("phone-fw: no %s", want)
		}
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
}
