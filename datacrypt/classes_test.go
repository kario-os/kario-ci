package datacrypt_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/datacrypt/datacrypttest"
)

const crypt = "iv_ino_lblk_64"

const list = `
# a comment
keystore      none  phone-keystored.socket phone-keystored.service
keystore/de   de    phone-keystored.service   # trailing
keystore/ce   ce    phone-keystored.service
shell         de    phone-shell.service
media         ce
`

var (
	deKey = datacrypt.KeyIdentifier([]byte("device class"))
	ceKey = datacrypt.KeyIdentifier([]byte("credential class"))
	keys  = map[string]datacrypt.Key{datacrypt.DE: {ID: deKey}, datacrypt.CE: {ID: ceKey}}
)

func policy(t *testing.T, id datacrypt.Identifier) datacrypt.Policy {
	p, err := datacrypt.PolicyFor(crypt, id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func parse(t *testing.T, text string) []datacrypt.Dir {
	dirs, err := datacrypt.ParseClasses(text)
	if err != nil {
		t.Fatal(err)
	}
	return dirs
}

func TestParseClasses(t *testing.T) {
	dirs := parse(t, list)
	want := []datacrypt.Dir{
		{Path: "keystore", Class: "none", Units: []string{"phone-keystored.socket", "phone-keystored.service"}},
		{Path: "keystore/de", Class: "de", Units: []string{"phone-keystored.service"}},
		{Path: "keystore/ce", Class: "ce", Units: []string{"phone-keystored.service"}},
		{Path: "shell", Class: "de", Units: []string{"phone-shell.service"}},
		{Path: "media", Class: "ce", Units: []string{}},
	}
	if !reflect.DeepEqual(dirs, want) {
		t.Fatalf("parsed %+v\nwant %+v", dirs, want)
	}
	if dirs := parse(t, "../iwd de iwd.service\n../bluetooth de"); len(dirs) != 2 || dirs[0].Path != "../iwd" || dirs[1].Path != "../bluetooth" {
		t.Errorf("beside the state directory: %+v", dirs)
	}
	if dirs := parse(t, "dev de phone-devssh@.service"); len(dirs) != 1 || !reflect.DeepEqual(dirs[0].Units, []string{"phone-devssh@.service"}) {
		t.Errorf("a template service: %+v", dirs)
	}
	for _, bad := range []string{
		"keystore",
		"keystore secret",
		"/keystore none",
		"../iwd/x de",
		"../.. de",
		"../. de",
		".. de",
		"../ de",
		"../iwd de\n../iwd de",
		"keystore/ none",
		"./keystore none",
		". none",
		"keystore none\nkeystore de",
		"keystore/de de",
		"shell de\nshell/x none",
		"keystore none phone-keystored",
		"keystore none ../x.service",
		"dev de phone-devssh@.socket",
	} {
		if dirs, err := datacrypt.ParseClasses(bad); err == nil {
			t.Errorf("%q parsed as %+v", bad, dirs)
		}
	}
}

func TestTheImagesList(t *testing.T) {
	classes, units := map[string]string{}, map[string][]string{}
	for _, d := range datacrypt.Classes() {
		classes[d.Path], units[d.Path] = d.Class, d.Units
		if len(d.Units) == 0 {
			t.Errorf("%s holds back no unit", d.Path)
		}
	}
	for path, class := range map[string]string{"keystore": "none", "keystore/data-keys": "none", "keystore/de": "de", "keystore/ce": "ce",
		"shell": "de", "packages": "de", "smsd": "de", "nfc": "de", "pushd": "de", "pushgw": "de", "../iwd": "de", "../bluetooth": "de",
		"trust": "de", "profile.d": "de", "devstore": "de", "mpstore": "de", "developer": "de", "reports": "de", "crashes": "de", "dev": "de",
		"apps": "ce", "web": "ce", "media": "ce", "files": "ce", "backups": "ce", "jscache": "ce"} {
		if classes[path] != class {
			t.Errorf("%s is %q, want %q (43-phone-partitions.md §11.3)", path, classes[path], class)
		}
	}
	// The developer account's home: the SSH server's instances,
	// phone-devssh@<link>.service, which the Shell starts.
	if !slices.Contains(units["dev"], "phone-devssh@.service") {
		t.Errorf("dev holds back %q, not the SSH server's template", units["dev"])
	}
}

// A directory beside the state directory, in the data directory
// (/var/lib/iwd), is made and checked as one under it.
func TestApplyBesideTheStateDirectory(t *testing.T) {
	k, data := datacrypttest.New(), t.TempDir()
	state, iwd := filepath.Join(data, "phone"), filepath.Join(data, "iwd")
	dirs := parse(t, "keystore none phone-keystored.service\n../iwd de iwd.service phone-display.service\n")
	r := datacrypt.Apply(k, state, dirs, crypt, keys)
	if !r.OK() || !r.Dirs[1].Made {
		t.Fatalf("%+v", r)
	}
	if got, err := k.Policy(iwd); got != policy(t, deKey) || err != nil {
		t.Errorf("../iwd: %v, %v", got, err)
	}
	if c := datacrypt.Check(k, state, dirs, crypt, keys); !c.OK() {
		t.Errorf("check: %+v", c)
	}
	os.Rename(iwd, filepath.Join(data, "old-iwd"))
	os.Mkdir(iwd, 0o700)
	os.WriteFile(filepath.Join(iwd, "home.psk"), []byte("[Security]\n"), 0o600)
	r = datacrypt.Apply(k, state, dirs, crypt, keys)
	problems, held := result(r)
	if !strings.Contains(problems["../iwd"], "not encrypted and not empty") || len(problems) != 1 || len(held) != 2 ||
		!strings.HasPrefix(r.Held["phone-display.service"], "../iwd: ") {
		t.Errorf("problems %q, held %q", problems, r.Held)
	}
	if _, err := os.Stat(filepath.Join(state, "iwd")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("made under the state directory: %v", err)
	}
}

func TestApplyMakesTheList(t *testing.T) {
	k, state := datacrypttest.New(), filepath.Join(t.TempDir(), "phone")
	dirs := parse(t, list)
	r := datacrypt.Apply(k, state, dirs, crypt, keys)
	if !r.OK() || len(r.Held) != 0 {
		t.Fatalf("%+v", r)
	}
	for _, d := range r.Dirs {
		if !d.Made {
			t.Errorf("%s not made", d.Path)
		}
		got, err := k.Policy(filepath.Join(state, d.Path))
		switch d.Class {
		case "none":
			if !errors.Is(err, datacrypt.ErrNotEncrypted) {
				t.Errorf("%s: %v, %v", d.Path, got, err)
			}
		case "de", "ce":
			if want := policy(t, keys[d.Class].ID); got != want || err != nil {
				t.Errorf("%s: %v, %v; want %v", d.Path, got, err, want)
			}
		}
	}
	if fi, err := os.Stat(filepath.Join(state, "keystore/de")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("keystore/de: %v, %v", fi, err)
	}
	again := datacrypt.Apply(k, state, dirs, crypt, keys)
	if !again.OK() || len(again.Held) != 0 {
		t.Fatalf("again: %+v", again)
	}
	for _, d := range again.Dirs {
		if d.Made {
			t.Errorf("%s made again", d.Path)
		}
	}
	if c := datacrypt.Check(k, state, dirs, crypt, keys); !c.OK() {
		t.Errorf("check: %+v", c)
	}
}

// result is r's problems and held units by path and unit.
func result(r datacrypt.Result) (problems map[string]string, held []string) {
	problems = map[string]string{}
	for _, d := range r.Dirs {
		if d.Problem != "" {
			problems[d.Path] = d.Problem
		}
	}
	for u := range r.Held {
		held = append(held, u)
	}
	return problems, held
}

func TestApplyCatchesSwappedClasses(t *testing.T) {
	k, state := datacrypttest.New(), t.TempDir()
	dirs := parse(t, list)
	datacrypt.Apply(k, state, dirs, crypt, keys)
	de, ce := filepath.Join(state, "keystore/de"), filepath.Join(state, "keystore/ce")
	os.WriteFile(filepath.Join(ce, "pin.json"), []byte("{}"), 0o600)
	tmp := filepath.Join(state, "tmp")
	if os.Rename(de, tmp) != nil || os.Rename(ce, de) != nil || os.Rename(tmp, ce) != nil {
		t.Fatal("swap")
	}
	r := datacrypt.Apply(k, state, dirs, crypt, keys)
	problems, held := result(r)
	if !strings.Contains(problems["keystore/de"], "the ce key") || !strings.Contains(problems["keystore/ce"], "the de key") || len(problems) != 2 {
		t.Errorf("problems %q", problems)
	}
	if !reflect.DeepEqual(held, []string{"phone-keystored.service"}) || !strings.HasPrefix(r.Held["phone-keystored.service"], "keystore/de: ") {
		t.Errorf("held %q", r.Held)
	}
	if b, err := os.ReadFile(filepath.Join(de, "pin.json")); err != nil || string(b) != "{}" {
		t.Errorf("the swapped directory was touched: %q, %v", b, err)
	}
	if got, _ := k.Policy(de); got != policy(t, ceKey) {
		t.Errorf("the swapped directory's policy is now %v", got)
	}
}

func TestApplyCatchesAnUnencryptedDirectory(t *testing.T) {
	k, state := datacrypttest.New(), t.TempDir()
	dirs := parse(t, list)
	datacrypt.Apply(k, state, dirs, crypt, keys)
	shell := filepath.Join(state, "shell")
	os.Rename(shell, filepath.Join(state, "old-shell"))
	os.Mkdir(shell, 0o755)
	os.WriteFile(filepath.Join(shell, "alarms.json"), []byte("[]"), 0o600)
	r := datacrypt.Apply(k, state, dirs, crypt, keys)
	problems, held := result(r)
	if !strings.Contains(problems["shell"], "not encrypted and not empty") || len(problems) != 1 {
		t.Errorf("problems %q", problems)
	}
	if !reflect.DeepEqual(held, []string{"phone-shell.service"}) {
		t.Errorf("held %q", held)
	}
	if _, err := k.Policy(shell); !errors.Is(err, datacrypt.ErrNotEncrypted) {
		t.Errorf("its policy: %v", err)
	}

	os.Remove(filepath.Join(shell, "alarms.json"))
	r = datacrypt.Apply(k, state, dirs, crypt, keys)
	if !r.OK() || !r.Dirs[3].Made {
		t.Errorf("an empty unencrypted directory listed de: %+v", r)
	}
	if got, err := k.Policy(shell); got != policy(t, deKey) || err != nil {
		t.Errorf("its policy %v, %v", got, err)
	}
}

func TestApplyCatchesLinksAndFiles(t *testing.T) {
	k, state := datacrypttest.New(), t.TempDir()
	dirs := parse(t, list)
	datacrypt.Apply(k, state, dirs, crypt, keys)
	shell, media := filepath.Join(state, "shell"), filepath.Join(state, "media")
	os.Rename(shell, filepath.Join(state, "x"))
	os.Symlink(filepath.Join(state, "x"), shell)
	os.Rename(media, filepath.Join(state, "y"))
	os.WriteFile(media, nil, 0o600)
	problems, held := result(datacrypt.Apply(k, state, dirs, crypt, keys))
	if problems["shell"] != "a symbolic link" || problems["media"] != "not a directory" || len(problems) != 2 {
		t.Errorf("problems %q", problems)
	}
	if !reflect.DeepEqual(held, []string{"phone-shell.service"}) {
		t.Errorf("held %q", held)
	}
}

func TestApplyLeavesWhatIsUnderABadDirectory(t *testing.T) {
	k, state := datacrypttest.New(), t.TempDir()
	dirs := parse(t, list)
	ks := filepath.Join(state, "keystore")
	os.Mkdir(ks, 0o700)
	stranger := datacrypt.KeyIdentifier([]byte("someone else's"))
	k.Encrypt(ks, policy(t, stranger))
	r := datacrypt.Apply(k, state, dirs, crypt, keys)
	problems, held := result(r)
	if !strings.HasPrefix(problems["keystore"], "encrypted (") || problems["keystore/de"] != "under keystore, which is not as listed" ||
		problems["keystore/ce"] != "under keystore, which is not as listed" || len(problems) != 3 {
		t.Errorf("problems %q", problems)
	}
	if len(held) != 2 || r.Held["phone-keystored.socket"] == "" || r.Held["phone-keystored.service"] == "" {
		t.Errorf("held %q", r.Held)
	}
	if _, err := os.Lstat(filepath.Join(ks, "de")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("made under it: %v", err)
	}
}

func TestApplyWithoutAKey(t *testing.T) {
	k, state := datacrypttest.New(), t.TempDir()
	dirs := parse(t, list)
	noCE := map[string]datacrypt.Key{datacrypt.DE: {ID: deKey}, datacrypt.CE: {Err: errors.New("damaged")}}
	problems, _ := result(datacrypt.Apply(k, state, dirs, crypt, noCE))
	if problems["keystore/ce"] != "no ce key: damaged" || problems["media"] != "no ce key: damaged" || len(problems) != 2 {
		t.Errorf("problems %q", problems)
	}
	if _, err := os.Lstat(filepath.Join(state, "media")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("made without its key: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(state, "shell")); err != nil {
		t.Errorf("the device class: %v", err)
	}
}

func TestApplyOnAFileSystemWithoutEncryption(t *testing.T) {
	k, state := datacrypttest.New(), t.TempDir()
	k.Unsupported = true
	problems, held := result(datacrypt.Apply(k, state, parse(t, list), crypt, keys))
	if len(problems) != 5 || !strings.Contains(problems["keystore"], datacrypt.ErrUnsupported.Error()) || len(held) != 3 {
		t.Errorf("problems %q, held %q", problems, held)
	}
	if entries, _ := os.ReadDir(state); len(entries) != 0 {
		t.Errorf("made %v", entries)
	}
}

func TestApplyUnderAnEncryptedStateDirectory(t *testing.T) {
	k, state := datacrypttest.New(), t.TempDir()
	k.Encrypt(state, policy(t, deKey))
	problems, _ := result(datacrypt.Apply(k, state, parse(t, list), crypt, keys))
	if len(problems) != 5 || !strings.Contains(problems["shell"], "is encrypted") {
		t.Errorf("problems %q", problems)
	}
}

func TestCheckMakesNothing(t *testing.T) {
	k, state := datacrypttest.New(), t.TempDir()
	problems, _ := result(datacrypt.Check(k, state, parse(t, list), crypt, keys))
	if len(problems) != 5 || problems["keystore"] != "missing" || problems["keystore/de"] != "under keystore, which is not as listed" {
		t.Errorf("problems %q", problems)
	}
	if entries, _ := os.ReadDir(state); len(entries) != 0 {
		t.Errorf("made %v", entries)
	}
}

func TestCheckPlain(t *testing.T) {
	k, state := datacrypttest.New(), t.TempDir()
	if err := datacrypt.CheckPlain(k, state, "keystore/data-keys"); err != nil {
		t.Errorf("missing: %v", err)
	}
	ks := filepath.Join(state, "keystore")
	os.MkdirAll(filepath.Join(ks, "data-keys"), 0o700)
	if err := datacrypt.CheckPlain(k, state, "keystore/data-keys"); err != nil {
		t.Errorf("plain: %v", err)
	}
	k.Encrypt(filepath.Join(ks, "data-keys"), policy(t, deKey))
	if err := datacrypt.CheckPlain(k, state, "keystore/data-keys"); err == nil {
		t.Error("encrypted data-keys passed")
	}
	os.Rename(ks, filepath.Join(state, "elsewhere"))
	os.MkdirAll(filepath.Join(state, "plain/data-keys"), 0o700)
	os.Symlink(filepath.Join(state, "plain"), ks)
	if err := datacrypt.CheckPlain(k, state, "keystore/data-keys"); err == nil {
		t.Error("a link passed")
	}
	if err := datacrypt.CheckPlain(k, filepath.Join(state, "missing"), "."); err == nil {
		t.Error("a missing state directory passed")
	}
}

func TestHold(t *testing.T) {
	run := t.TempDir()
	dir := datacrypt.HeldDir(run)
	if dir != filepath.Join(run, "datakeys", "held") {
		t.Fatalf("HeldDir %s", dir)
	}
	if err := datacrypt.Hold(run, map[string]string{"a.service": "keystore/de: why", "a.socket": "x"}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "a.service")); string(b) != "keystore/de: why\n" || err != nil {
		t.Errorf("a.service: %q, %v", b, err)
	}
	if err := datacrypt.Hold(run, map[string]string{"a.socket": "x"}); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "a.socket" {
		t.Errorf("left %v", entries)
	}
	if err := datacrypt.Hold(run, map[string]string{"../x.service": ""}); err == nil {
		t.Error("held a path")
	}
	if err := datacrypt.Hold(run, nil); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("left %v", entries)
	}
}
