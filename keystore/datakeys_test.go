package keystore

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/datacrypt/datacrypttest"
	"github.com/kario-os/kario/statefile"
)

// dataKeysIn is phone-datakeys' DataKeys of dir over the software backend,
// with a test's PIN rounds.
func dataKeysIn(t *testing.T, dir string) *DataKeys {
	t.Helper()
	dk, err := OpenDataKeys(dir, &software{dir: dir, dataIter: 1000})
	if err != nil {
		t.Fatal(err)
	}
	return dk
}

// added is class's raw key as Add gives it to a new kernel.
func added(t *testing.T, dk *DataKeys, class, pin string) ([]byte, error) {
	t.Helper()
	kern := datacrypttest.New()
	id, err := dk.Add(class, pin, kern, dk.dir)
	if err != nil {
		if kern.Added != 0 {
			t.Errorf("%s added under %q though Add failed: %v", class, pin, err)
		}
		return nil, err
	}
	raw := kern.Key(id)
	if len(raw) != 64 || datacrypt.KeyIdentifier(raw) != id {
		t.Fatalf("%s: a key of %d bytes under %s", class, len(raw), id)
	}
	return raw, nil
}

func mustAdd(t *testing.T, dk *DataKeys, class, pin string) []byte {
	t.Helper()
	raw, err := added(t, dk, class, pin)
	if err != nil {
		t.Fatalf("%s under %q: %v", class, pin, err)
	}
	return raw
}

// secdiscardables is the paths of the secdiscardables in dir's DataKeysDir.
func secdiscardables(t *testing.T, dir string) []string {
	t.Helper()
	sds, err := filepath.Glob(filepath.Join(DataKeysDir(dir), "secdiscardable*"))
	if err != nil {
		t.Fatal(err)
	}
	return sds
}

func TestDataKeys(t *testing.T) {
	dir := t.TempDir()
	dk := dataKeysIn(t, dir)
	if _, err := os.Stat(DataSaltPath(dir)); err != nil {
		t.Fatalf("a new device without its data salt: %v", err)
	}
	de, err := dk.Ensure(datacrypt.DE)
	if err != nil {
		t.Fatal(err)
	}
	ce, err := dk.Ensure(datacrypt.CE)
	if err != nil || ce == de {
		t.Fatalf("the credential class's key %s (the device class's %s): %v", ce, de, err)
	}
	for _, name := range []string{"de.json", "de.json.bak", "ce.json", "ce.json.bak"} {
		fi, err := os.Stat(filepath.Join(DataKeysDir(dir), name))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", name, fi, err)
		}
	}
	sds := secdiscardables(t, dir)
	if len(sds) != 2 {
		t.Errorf("not one secdiscardable for each class's wrap: %q", sds)
	}
	for _, sd := range sds {
		if fi, err := os.Stat(sd); err != nil || fi.Mode().Perm() != 0o600 || fi.Size() != 16<<10 {
			t.Errorf("%s: %v %v", filepath.Base(sd), fi, err)
		}
	}
	before, _ := os.ReadFile(dataKeyPath(dir, datacrypt.DE, false))
	if again, err := dk.Ensure(datacrypt.DE); err != nil || again != de {
		t.Fatalf("again: %s %v", again, err)
	}
	if after, _ := os.ReadFile(dataKeyPath(dir, datacrypt.DE, false)); !bytes.Equal(before, after) {
		t.Error("Ensure wrote a key that was there")
	}
	if id, err := DataKeyID(dir, datacrypt.CE); err != nil || id != ce {
		t.Errorf("DataKeyID: %s %v", id, err)
	}

	raw := mustAdd(t, dk, datacrypt.DE, "")
	if got := mustAdd(t, dataKeysIn(t, dir), datacrypt.DE, ""); !bytes.Equal(got, raw) {
		t.Fatal("another start unwraps another device class key")
	}
	for name, b := range snapshot(t, DataKeysDir(dir)) {
		if bytes.Contains(b, raw) || strings.Contains(string(b), b64.EncodeToString(raw)) {
			t.Errorf("%s holds the raw key", name)
		}
	}
	if _, err := added(t, dk, datacrypt.DE, "1234"); !errors.Is(err, ErrDataKeyPIN) {
		t.Errorf("the device class's key under a PIN: %v", err)
	}
	if _, err := dk.Ensure("media"); err == nil {
		t.Error("a class media")
	}
	if _, err := dk.Add("media", "", datacrypttest.New(), dir); err == nil {
		t.Error("a class media added")
	}
}

func TestDataKeyPIN(t *testing.T) {
	dir := t.TempDir()
	dk := dataKeysIn(t, dir)
	dk.Ensure(datacrypt.CE)
	raw := mustAdd(t, dk, datacrypt.CE, "")
	if err := dk.ChangePIN("", "2468", nil); err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []string{"", "1357", "24680", "2468 "} {
		if _, err := added(t, dk, datacrypt.CE, wrong); !errors.Is(err, ErrDataKeyPIN) {
			t.Errorf("unwrapped under %q: %v", wrong, err)
		}
	}
	if got := mustAdd(t, dk, datacrypt.CE, "2468"); !bytes.Equal(got, raw) {
		t.Fatal("setting the PIN changed the key")
	}
	var key DataKey
	if _, err := statefile.ReadJSON(dataKeyPath(dir, datacrypt.CE, false), &key); err != nil || !key.PIN {
		t.Errorf("the file: %+v %v", key, err)
	}

	before := snapshot(t, DataKeysDir(dir))
	if err := dk.ChangePIN("1357", "9999", nil); !errors.Is(err, ErrDataKeyPIN) {
		t.Errorf("changed from a wrong PIN: %v", err)
	}
	if after := snapshot(t, DataKeysDir(dir)); !maps.EqualFunc(before, after, bytes.Equal) {
		t.Error("a change from a wrong PIN wrote")
	}
	if err := dk.ChangePIN("2468", "1357", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := added(t, dk, datacrypt.CE, "2468"); !errors.Is(err, ErrDataKeyPIN) {
		t.Errorf("the old PIN after the change: %v", err)
	}
	if got := mustAdd(t, dataKeysIn(t, dir), datacrypt.CE, "1357"); !bytes.Equal(got, raw) {
		t.Fatal("changing the PIN changed the key")
	}
	if err := dk.ChangePIN("1357", "", nil); err != nil {
		t.Fatal(err)
	}
	if got := mustAdd(t, dk, datacrypt.CE, ""); !bytes.Equal(got, raw) {
		t.Fatal("removing the PIN changed the key")
	}
	if _, err := os.Stat(dataKeyPath(dir, datacrypt.CE, true)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a next key left: %v", err)
	}

	sds := secdiscardables(t, dir)
	failed := errors.New("the disk is full")
	if err := dk.ChangePIN("", "2468", func() error { return failed }); !errors.Is(err, failed) {
		t.Fatalf("a failed commit: %v", err)
	}
	if _, err := os.Stat(dataKeyPath(dir, datacrypt.CE, true)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a failed commit left the next key: %v", err)
	}
	if got := secdiscardables(t, dir); !slices.Equal(got, sds) {
		t.Errorf("a failed commit left the next key's secdiscardable: %q, before it %q", got, sds)
	}
	if got := mustAdd(t, dk, datacrypt.CE, ""); !bytes.Equal(got, raw) {
		t.Fatal("a failed commit changed the key")
	}
}

// A PIN change leaves no wrap that opens but the new one (43 §11.4): the
// old one written back as the class's file, or beside it as a change cut
// short leaves one, opens under no PIN, and its secdiscardable, read
// through another link to it, is zeros of its length. Before, every wrap
// shared one secdiscardable, and an old one opened under its PIN.
func TestARewrapLeavesNoOldWrapThatOpens(t *testing.T) {
	dir := t.TempDir()
	dk := dataKeysIn(t, dir)
	dk.Ensure(datacrypt.CE)
	raw := mustAdd(t, dk, datacrypt.CE, "")
	keys, link := DataKeysDir(dir), filepath.Join(dir, "an old secdiscardable")
	for _, c := range []struct{ old, pin string }{{"", "2468"}, {"2468", "1357"}, {"1357", ""}} {
		old, err := dk.Current(datacrypt.CE)
		if err != nil {
			t.Fatal(err)
		}
		was := secdiscardables(t, dir)
		if len(was) != 1 {
			t.Fatalf("%q to %q: before the change %q", c.old, c.pin, was)
		}
		os.Remove(link)
		if err := os.Link(was[0], link); err != nil {
			t.Fatal(err)
		}
		if err := dk.ChangePIN(c.old, c.pin, nil); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(link); err != nil || len(b) != 16<<10 || !bytes.Equal(b, make([]byte, len(b))) {
			t.Errorf("%q to %q: the old secdiscardable not zeros in place: %d bytes, %v", c.old, c.pin, len(b), err)
		}
		if now := secdiscardables(t, dir); len(now) != 1 || now[0] == was[0] {
			t.Errorf("%q to %q: after the change %q", c.old, c.pin, now)
		}
		changed := snapshot(t, keys)
		for _, next := range []bool{false, true} {
			writeJSONKeep(dataKeyPath(dir, datacrypt.CE, next), old)
			for _, pin := range []string{"", "2468", "1357"} {
				if next && pin == c.pin {
					continue
				}
				if _, err := added(t, dataKeysIn(t, dir), datacrypt.CE, pin); err == nil {
					t.Errorf("%q to %q: the old wrap written back as %s opens under %q", c.old, c.pin, filepath.Base(dataKeyPath(dir, datacrypt.CE, next)), pin)
				}
			}
			restore(t, keys, changed)
		}
		if got := mustAdd(t, dk, datacrypt.CE, c.pin); !bytes.Equal(got, raw) {
			t.Fatalf("%q to %q: the key changed", c.old, c.pin)
		}
	}
}

// snapshot is the files of dir; restore puts dir back to them, as a power
// cut leaves it.
func snapshot(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if files[e.Name()], err = os.ReadFile(filepath.Join(dir, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func restore(t *testing.T, dir string, files map[string][]byte) {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		os.Remove(filepath.Join(dir, e.Name()))
	}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A power cut while the PIN changes: before the store wrote the new PIN
// (the old one opens), after it (the new one opens, and the new key takes
// the old one's place), and halfway through that. The first right PIN
// retires the wrap that lost: written back beside the one that stands, it
// opens no longer. A change after one cut short after its commit, its own
// commit failing, leaves the cut one's PIN, still the store's, opening
// the key; before, that PIN's only wrap went with the next one.
func TestDataKeyPINChangeCutShort(t *testing.T) {
	dir := t.TempDir()
	dk := dataKeysIn(t, dir)
	dk.Ensure(datacrypt.CE)
	raw := mustAdd(t, dk, datacrypt.CE, "")
	if err := dk.ChangePIN("", "2468", nil); err != nil {
		t.Fatal(err)
	}
	keys, next := DataKeysDir(dir), dataKeyPath(dir, datacrypt.CE, true)
	var atCommit map[string][]byte
	if err := dk.ChangePIN("2468", "1357", func() error { atCommit = snapshot(t, keys); return nil }); err != nil {
		t.Fatal(err)
	}
	if _, ok := atCommit["ce-next.json"]; !ok {
		t.Fatalf("no next key at the commit: %v", atCommit)
	}
	promoted := snapshot(t, keys)
	halfPromoted := maps.Clone(atCommit)
	halfPromoted["ce.json"], halfPromoted["ce.json.bak"] = promoted["ce.json"], promoted["ce.json.bak"]

	for _, c := range []struct {
		name     string
		files    map[string][]byte
		pin, not string
		lost     string
	}{
		{"before the commit", atCommit, "2468", "1357", "ce-next.json"},
		{"after the commit", atCommit, "1357", "2468", "ce.json"},
		{"halfway through", halfPromoted, "1357", "2468", "ce.json"},
	} {
		restore(t, keys, c.files)
		dk := dataKeysIn(t, dir)
		if got, err := added(t, dk, datacrypt.CE, c.pin); err != nil || !bytes.Equal(got, raw) {
			t.Errorf("%s: under %s: %v", c.name, c.pin, err)
		}
		if _, err := os.Stat(next); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: the next key left: %v", c.name, err)
		}
		if sds := secdiscardables(t, dir); len(sds) != 1 {
			t.Errorf("%s: the secdiscardables left: %q", c.name, sds)
		}
		if _, err := added(t, dk, datacrypt.CE, c.not); !errors.Is(err, ErrDataKeyPIN) {
			t.Errorf("%s: under %s too: %v", c.name, c.not, err)
		}
		for _, p := range []string{next, next + statefile.Bak} {
			if err := os.WriteFile(p, atCommit[c.lost], 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := added(t, dk, datacrypt.CE, c.not); err == nil {
			t.Errorf("%s: the wrap that lost, written back beside, opens under %s", c.name, c.not)
		}
		if got := mustAdd(t, dataKeysIn(t, dir), datacrypt.CE, c.pin); !bytes.Equal(got, raw) {
			t.Errorf("%s: another start", c.name)
		}
	}

	restore(t, keys, atCommit)
	if err := dk.ChangePIN("1357", "8642", nil); err != nil {
		t.Fatalf("a change after a cut one whose PIN was written: %v", err)
	}
	if got := mustAdd(t, dk, datacrypt.CE, "8642"); !bytes.Equal(got, raw) {
		t.Fatal("the change after a cut one changed the key")
	}
	if sds := secdiscardables(t, dir); len(sds) != 1 {
		t.Errorf("after a change after a cut one: %q", sds)
	}

	restore(t, keys, atCommit)
	failed := errors.New("the disk is full")
	if err := dk.ChangePIN("1357", "8642", func() error { return failed }); !errors.Is(err, failed) {
		t.Fatalf("a failed commit after a cut one: %v", err)
	}
	if got, err := added(t, dataKeysIn(t, dir), datacrypt.CE, "1357"); err != nil || !bytes.Equal(got, raw) {
		t.Errorf("the store's PIN after a failed commit after a cut one: %v", err)
	}
	for _, not := range []string{"2468", "8642"} {
		if _, err := added(t, dk, datacrypt.CE, not); err == nil {
			t.Errorf("a failed commit after a cut one: opens under %s", not)
		}
	}
	if sds := secdiscardables(t, dir); len(sds) != 1 {
		t.Errorf("after a failed commit after a cut one: %q", sds)
	}
}

func TestDataKeysGoneWithTheirWrapping(t *testing.T) {
	dir := t.TempDir()
	dk := dataKeysIn(t, dir)
	dk.Ensure(datacrypt.DE)
	mustAdd(t, dk, datacrypt.DE, "")
	sds := secdiscardables(t, dir)
	if len(sds) != 1 {
		t.Fatalf("the device class's secdiscardables: %q", sds)
	}
	path := sds[0]
	sd, _ := os.ReadFile(path)

	other := bytes.Clone(sd)
	other[len(other)/2] ^= 1
	os.WriteFile(path, other, 0o600)
	if _, err := added(t, dk, datacrypt.DE, ""); !errors.Is(err, ErrDataKeyPIN) {
		t.Errorf("one byte of secdiscardable changed: %v", err)
	}
	os.Remove(path)
	if _, err := added(t, dk, datacrypt.DE, ""); err == nil {
		t.Error("secdiscardable gone")
	}
	os.WriteFile(path, sd, 0o600)
	mustAdd(t, dk, datacrypt.DE, "")

	if err := NewDataSalt(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := added(t, dataKeysIn(t, dir), datacrypt.DE, ""); !errors.Is(err, ErrDataKeyPIN) {
		t.Errorf("a new data salt: %v", err)
	}
	if _, err := added(t, dataKeysIn(t, t.TempDir()), datacrypt.DE, ""); err == nil {
		t.Error("another device's store")
	}
}

func TestDataKeyFilesAreChecked(t *testing.T) {
	dir := t.TempDir()
	dk := dataKeysIn(t, dir)
	de, _ := dk.Ensure(datacrypt.DE)
	path := dataKeyPath(dir, datacrypt.DE, false)
	var key DataKey
	statefile.ReadJSON(path, &key)
	v1, _ := b64.DecodeString(key.Blob)
	v1[0] = 1
	for what, bad := range map[string]DataKey{
		"another identifier": {Blob: key.Blob, ID: datacrypt.KeyIdentifier([]byte("x"))},
		"a PIN it has not":   {Blob: key.Blob, ID: key.ID, PIN: true},
		"a short blob":       {Blob: key.Blob[:40], ID: key.ID},
		"another version":    {Blob: b64.EncodeToString(v1), ID: key.ID},
	} {
		writeJSONKeep(path, bad)
		if _, err := added(t, dk, datacrypt.DE, ""); err == nil {
			t.Errorf("%s added", what)
		}
		if _, err := added(t, dk, datacrypt.DE, "1234"); err == nil {
			t.Errorf("%s added under a PIN", what)
		}
	}

	os.WriteFile(path, []byte("{"), 0o600)
	os.WriteFile(path+statefile.Bak, []byte("{"), 0o600)
	if id, err := dk.Ensure(datacrypt.DE); !errors.Is(err, statefile.ErrDamaged) {
		t.Errorf("a damaged key: %s %v", id, err)
	}
	if b, _ := os.ReadFile(path); string(b) != "{" {
		t.Error("a damaged key was replaced")
	}
	restore(t, DataKeysDir(dir), nil)
	writeJSONKeep(dataKeyPath(dir, datacrypt.DE, true), key)
	if id, err := dk.Ensure(datacrypt.DE); err == nil || id == de {
		t.Errorf("a next key without the current one: %s %v", id, err)
	}

	raw, _ := json.Marshal(key)
	if !strings.Contains(string(raw), `"id":"`+de.String()+`"`) {
		t.Errorf("the file's form: %s", raw)
	}
}
