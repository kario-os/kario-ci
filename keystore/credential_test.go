package keystore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/datacrypt/datacrypttest"
	"github.com/kario-os/kario/statefile"
)

// cryptKernel is the fake kernel on a board whose data is encrypted, ce/'s
// names out of sight while its key is not in it as the kernel's are (a
// plaintext name is not found): what the store looks up there before the
// first unlock is not found, and what it makes there is caught.
type cryptKernel struct {
	*datacrypttest.Kernel
	t         *testing.T
	dir       string
	ce, aside string
	ceKey     datacrypt.Identifier
	hidden    bool
	// booting: phone-datakeys, root, adding the keys through the state
	// directory, which keystored's own user cannot open (docs/17 §5.8).
	booting bool
}

// cryptBoard gives dir's store a board whose data is encrypted: the class
// directories, the fake kernel and phone-datakeys's first boot.
func cryptBoard(t *testing.T, dir string) *cryptKernel {
	t.Helper()
	k := &cryptKernel{Kernel: classDirs(t, dir), t: t, dir: dir, ce: filepath.Join(dir, "keystore", "ce"), aside: t.TempDir()}
	dataKernel = k
	k.boot()
	return k
}

// boot is a restart: the keys out of the kernel and ce/'s names out of
// sight, then phone-datakeys (programs/datakeyscmd): each class's key made
// where there is none and added, the credential class's only where no PIN
// wraps it and no PIN change a power cut stopped waits for the lock-screen
// PIN, and the class directories' policies set. pinned: the credential
// class's was left to the first unlock.
func (k *cryptKernel) boot() (pinned bool) {
	t := k.t
	t.Helper()
	k.booting = true
	defer func() { k.booting = false }()
	k.Kernel.Boot()
	k.move(k.ce, k.aside)
	k.hidden = true
	dk, err := OpenDataKeys(k.dir, NewSoftware(k.dir))
	if err != nil {
		t.Fatal(err)
	}
	for _, class := range []string{datacrypt.DE, datacrypt.CE} {
		id, err := dk.Ensure(class)
		if err != nil {
			t.Fatal(err)
		}
		if class == datacrypt.CE {
			k.ceKey = id
			if dk.Changing(class) && LockPINSet(k.dir) {
				pinned = true
				continue
			}
		}
		_, err = dk.Add(class, "", k, k.dir)
		if class == datacrypt.CE && errors.Is(err, ErrDataKeyPIN) {
			pinned = true
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", class, err)
		}
		p, err := datacrypt.PolicyFor("iv_ino_lblk_64", id)
		if err == nil {
			err = k.SetPolicy(filepath.Join(k.dir, "keystore", class), p)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return pinned
}

func (k *cryptKernel) AddKey(mnt string, raw []byte) (datacrypt.Identifier, error) {
	if !k.booting && mnt != keystoreDir(k.dir) {
		k.t.Errorf("keystored added a key through %s, not its own %s", mnt, keystoreDir(k.dir))
	}
	id, err := k.Kernel.AddKey(mnt, raw)
	if err == nil && id == k.ceKey && k.hidden {
		k.hidden = false
		made, _ := os.ReadDir(k.ce)
		for _, e := range made {
			k.t.Errorf("made in ce/ while it was locked: %s", e.Name())
			_ = os.RemoveAll(filepath.Join(k.ce, e.Name()))
		}
		k.move(k.aside, k.ce)
	}
	return id, err
}

func (k *cryptKernel) move(from, to string) {
	k.t.Helper()
	names, err := os.ReadDir(from)
	if err != nil {
		k.t.Fatal(err)
	}
	for _, e := range names {
		if err := os.Rename(filepath.Join(from, e.Name()), filepath.Join(to, e.Name())); err != nil {
			k.t.Fatal(err)
		}
	}
}

// ceKey is the credential class's key as its file has it.
func ceKey(t *testing.T, dir string) DataKey {
	t.Helper()
	dk, err := OpenDataKeys(dir, NewSoftware(dir))
	if err != nil {
		t.Fatal(err)
	}
	key, err := dk.Current(datacrypt.CE)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// writtenBack is the error of adding the credential class's key under no
// PIN to a new kernel with file, the key's file as it once was, written
// back over both of dir's copies; dir's data keys are put back after.
func writtenBack(t *testing.T, dir string, file []byte) error {
	t.Helper()
	keys, cur := DataKeysDir(dir), dataKeyPath(dir, datacrypt.CE, false)
	now := snapshot(t, keys)
	defer restore(t, keys, now)
	for _, p := range []string{cur, cur + statefile.Bak} {
		if err := os.WriteFile(p, file, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dk, err := OpenDataKeys(dir, NewSoftware(dir))
	if err != nil {
		t.Fatal(err)
	}
	kern := datacrypttest.New()
	if _, err := dk.Add(datacrypt.CE, "", kern, dir); err != nil {
		if kern.Added != 0 {
			t.Errorf("added though Add failed: %v", err)
		}
		return err
	}
	return nil
}

// logTo has ls's store log into lines.
func logTo(ls *lockStore, lines *[]string) {
	ls.SetLog(func(format string, args ...any) { *lines = append(*lines, fmt.Sprintf(format, args...)) })
}

// On a board whose data is encrypted the lock-screen PIN wraps the
// credential class's key, so after a restart phone-datakeys leaves it to
// the first unlock: phone-keystored starts all the same (the lock screen
// needs it) with ce/ locked, looks up and makes nothing there, and answers
// for what is there "credential_locked", the payment PIN's tries
// uncounted. A wrong PIN leaves it locked; the right one adds its key and
// finds everything there. Before, phone-keystored did not start.
func TestFirstUnlockOpensTheCredentialClass(t *testing.T) {
	dir := t.TempDir()
	k := cryptBoard(t, dir)
	f := fill(t, dir)
	if !ceKey(t, dir).PIN {
		t.Fatal("the credential class's key is not under the lock-screen PIN")
	}
	if !k.boot() {
		t.Fatal("phone-datakeys added the credential class's key without the PIN")
	}
	ls := openLock(t, dir)
	t.Cleanup(ls.CancelSensor)
	var logs []string
	logTo(ls, &logs)
	if locked, err := ls.Credential(); !locked || err != nil {
		t.Fatalf("the credential class: locked %v, %v", locked, err)
	}
	if st := ls.LockStatus(); !st.PIN || !st.CredentialLocked || len(st.Fingers) != 0 || st.Failures != 2 || st.CredentialErr != "" {
		t.Errorf("the lock: %+v", st)
	}
	if st := ls.PayStatus(); st != (PayStatus{Locked: true}) {
		t.Errorf("the payment PIN: %+v", st)
	}
	for _, c := range []struct {
		what string
		call func() error
	}{
		{"sign", func() error { _, err := ls.Sign(layoutApp, "codes", "", "payload"); return err }},
		{"push key", func() error { _, err := ls.PushKey(layoutApp); return err }},
		{"rotate the push key", func() error { _, err := ls.RotatePush(layoutApp); return err }},
		{"open a push", func() error { _, err := ls.OpenPush(layoutApp, "x"); return err }},
		{"seal", func() error { _, err := ls.Seal(layoutApp, "notes", []byte("new")); return err }},
		{"unseal", func() error { _, err := ls.Unseal(layoutApp, "notes", f.sealed); return err }},
		{"forget", func() error { return ls.Forget(layoutApp) }},
		{"move keys", func() error { _, err := ls.Rename(layoutApp+"/a", layoutApp+"/b"); return err }},
		{"confirm", func() error { _, _, err := ls.Confirm(layoutApp, "pay", "", "Pay 1", "{}", "135790"); return err }},
		{"payment PIN", func() error { _, err := ls.SetPayPIN("135790", "246802"); return err }},
		{"unlock the device", func() error { return ls.SetUnlocked(true) }},
		{"enrol", func() error { _, err := ls.EnrollBegin("", "Index"); return err }},
		{"rename a finger", func() error { return ls.RenameFinger(1, "Index") }},
		{"remove a finger", func() error { return ls.RemoveFinger("", 1) }},
		{"touch", func() error { _, err := ls.Authenticate(context.Background(), layoutApp, "pay-bio"); return err }},
	} {
		if err := c.call(); !errors.Is(err, ErrCredentialLocked) {
			t.Errorf("%s: %v", c.what, err)
		}
	}
	if r, err := ls.VerifyLockPIN("0000", 0); err != nil || r.OK {
		t.Fatalf("a wrong PIN: %+v %v", r, err)
	}
	if r, err := ls.SetLockPIN("0000", "1357"); err != nil || r.OK {
		t.Fatalf("a change given a wrong PIN: %+v %v", r, err)
	}
	if locked, _ := ls.Credential(); !locked {
		t.Fatal("opened by a wrong PIN")
	}
	if r, err := ls.VerifyLockPIN("2468", 0); err != nil || !r.OK {
		t.Fatalf("the right PIN: %+v %v", r, err)
	}
	if locked, err := ls.Credential(); locked || err != nil {
		t.Fatalf("the credential class after the right PIN: locked %v, %v", locked, err)
	}
	f.checkIn(t, ls)
	if st := ls.PayStatus(); st.Failures != 0 {
		t.Errorf("a payment PIN counted while it was locked: %+v", st)
	}
	if !slices.Contains(logs, "credential class: opened at the first right lock-screen PIN") {
		t.Errorf("the log: %q", logs)
	}
}

// A PIN change rewraps the credential class's key under the new PIN, and
// clearing the PIN puts it under none: after a restart only the PIN in
// force opens the class, and with none phone-datakeys adds the key itself.
// The key's file from before the first PIN, written back after it, opens
// no longer. A change made before the first unlock opens the class first;
// one a power cut stopped between the PIN's file and the key's still opens
// with the new PIN. Before, nothing rewrapped the key, and then the file
// written back still opened under no PIN.
func TestPINChangeRewrapsTheCredentialKey(t *testing.T) {
	dir := t.TempDir()
	k := cryptBoard(t, dir)
	unpinned, err := os.ReadFile(dataKeyPath(dir, datacrypt.CE, false))
	if err != nil {
		t.Fatal(err)
	}
	ls := openLock(t, dir)
	if r, err := ls.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatalf("set: %+v %v", r, err)
	}
	if err := writtenBack(t, dir, unpinned); err == nil {
		t.Fatal("the credential class's key file from before the PIN, written back, opens under no PIN")
	}
	ls.CancelSensor()
	if !k.boot() {
		t.Fatal("the credential class's key added without the PIN")
	}
	ls = openLock(t, dir)
	if r, err := ls.SetLockPIN("2468", "1357"); err != nil || !r.OK {
		t.Fatalf("change before the first unlock: %+v %v", r, err)
	}
	if locked, err := ls.Credential(); locked || err != nil {
		t.Fatalf("the credential class: locked %v, %v", locked, err)
	}
	ls.CancelSensor()
	if !k.boot() {
		t.Fatal("the credential class's key added without the PIN")
	}
	ls = openLock(t, dir)
	if r, err := ls.VerifyLockPIN("1357", 0); err != nil || !r.OK {
		t.Fatalf("the new PIN: %+v %v", r, err)
	}
	if locked, err := ls.Credential(); locked || err != nil {
		t.Fatalf("the new PIN: locked %v, %v", locked, err)
	}

	keys, next := DataKeysDir(dir), dataKeyPath(dir, datacrypt.CE, true)
	before := snapshot(t, keys)
	if r, err := ls.SetLockPIN("1357", "8642"); err != nil || !r.OK {
		t.Fatalf("change: %+v %v", r, err)
	}
	after := snapshot(t, keys)
	cut := maps.Clone(before)
	for name, b := range after {
		if _, ok := before[name]; !ok {
			cut[name] = b
		}
	}
	cut["ce-next.json"], cut["ce-next.json.bak"] = after["ce.json"], after["ce.json.bak"]
	restore(t, keys, cut)
	ls.CancelSensor()
	if !k.boot() {
		t.Fatal("the credential class's key added without the PIN, the change cut short")
	}
	ls = openLock(t, dir)
	if r, err := ls.VerifyLockPIN("8642", 0); err != nil || !r.OK {
		t.Fatalf("the PIN of the change cut short: %+v %v", r, err)
	}
	if locked, err := ls.Credential(); locked || err != nil {
		t.Fatalf("the change cut short: locked %v, %v", locked, err)
	}
	if _, err := os.Stat(next); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the key the change cut short wrote is still beside: %v", err)
	}

	if r, err := ls.ClearLockPIN("8642"); err != nil || !r.OK {
		t.Fatalf("clear: %+v %v", r, err)
	}
	if ceKey(t, dir).PIN {
		t.Fatal("the credential class's key still under a PIN with none")
	}
	ls.CancelSensor()
	if k.boot() {
		t.Fatal("the credential class's key left to an unlock with no PIN")
	}
	ls = openLock(t, dir)
	t.Cleanup(ls.CancelSensor)
	if locked, err := ls.Credential(); locked || err != nil {
		t.Fatalf("no PIN: locked %v, %v", locked, err)
	}
}

// An unlocked bootloader (orange) while the credential class is locked:
// the device is recorded as unlocked once at once; the erase of every app
// key and the unlock flag wait for the class to open, and a restart before
// that still owes them. Before, phone-keystored did not start, and an
// erase in a locked directory would have removed nothing.
func TestOrangeBootWithTheCredentialClassLocked(t *testing.T) {
	dir := t.TempDir()
	k := cryptBoard(t, dir)
	f := fill(t, dir)
	orange := ParseCmdline("androidboot.verifiedbootstate=orange")
	var ls *lockStore
	for range 2 {
		if !k.boot() {
			t.Fatal("the credential class's key added without the PIN")
		}
		ls = openLock(t, dir)
		t.Cleanup(ls.CancelSensor)
		if unlocked, err := ls.SetBoot(orange); !unlocked || err != nil {
			t.Fatalf("orange: unlocked %v, %v", unlocked, err)
		}
		if ls.Unlocked() {
			t.Fatal("the unlock flag written before the erase")
		}
		if _, err := os.Stat(EverUnlockedPath(dir)); err != nil {
			t.Fatalf("not recorded as unlocked once: %v", err)
		}
	}
	var logs []string
	logTo(ls, &logs)
	if r, err := ls.VerifyLockPIN("2468", 0); err != nil || !r.OK {
		t.Fatalf("the right PIN: %+v %v", r, err)
	}
	if !ls.Unlocked() {
		t.Error("not unlocked once the class opened")
	}
	if _, err := ls.Unseal(layoutApp, "notes", f.sealed); !errors.Is(err, ErrSealGone) {
		t.Errorf("sealed under the locked device, opened under the unlocked one: %v", err)
	}
	if pub, err := ls.PushKey(layoutApp); err != nil || pub == f.pushPub {
		t.Errorf("the push key kept: %v", err)
	}
	if !slices.Contains(logs, "every app key erased: the device unlocked by the bootloader") {
		t.Errorf("the log: %q", logs)
	}
	ls.CancelSensor()
	if !k.boot() {
		t.Fatal("the credential class's key added without the PIN")
	}
	ls = openLock(t, dir)
	t.Cleanup(ls.CancelSensor)
	if unlocked, err := ls.SetBoot(orange); unlocked || err != nil {
		t.Fatalf("orange again: unlocked %v, %v", unlocked, err)
	}
	if r, err := ls.VerifyLockPIN("2468", 0); err != nil || !r.OK {
		t.Fatalf("the right PIN: %+v %v", r, err)
	}
	if pub, err := ls.PushKey(layoutApp); err != nil || pub == f.pushPub {
		t.Errorf("the push key: %v", err)
	}
}

// A phone whose lock-screen PIN was set before its board's data was
// encrypted: the credential class's key is made under no PIN and added at
// the boot, the store moves its files in, and the first right PIN wraps
// the key under itself, so from the next restart the class waits for the
// first unlock, and its file from before, written back, opens no longer.
func TestPINSetBeforeTheDataKeys(t *testing.T) {
	dir := t.TempDir()
	f := fill(t, dir)
	k := cryptBoard(t, dir)
	ls := openLock(t, dir)
	if ceKey(t, dir).PIN {
		t.Fatal("the credential class's key under a PIN nobody gave")
	}
	unpinned, err := os.ReadFile(dataKeyPath(dir, datacrypt.CE, false))
	if err != nil {
		t.Fatal(err)
	}
	if r, err := ls.VerifyLockPIN("2468", 0); err != nil || !r.OK {
		t.Fatalf("the right PIN: %+v %v", r, err)
	}
	if !ceKey(t, dir).PIN {
		t.Fatal("the credential class's key not wrapped under the PIN")
	}
	if err := writtenBack(t, dir, unpinned); err == nil {
		t.Fatal("the credential class's key file from before the PIN wrapped it, written back, opens under no PIN")
	}
	ls.CancelSensor()
	if !k.boot() {
		t.Fatal("the credential class's key added without the PIN")
	}
	ls = openLock(t, dir)
	t.Cleanup(ls.CancelSensor)
	if r, err := ls.VerifyLockPIN("2468", 0); err != nil || !r.OK {
		t.Fatalf("the right PIN: %+v %v", r, err)
	}
	f.checkIn(t, ls)
}

// A board whose data is not encrypted (every board today): no data key is
// made, setting, changing and clearing the PIN write what they always
// wrote, and the status answers carry nothing new.
func TestNoCredentialClassWithoutEncryption(t *testing.T) {
	dir := t.TempDir()
	ls := openLock(t, dir)
	t.Cleanup(ls.CancelSensor)
	for _, step := range []func() (PINResult, error){
		func() (PINResult, error) { return ls.SetLockPIN("", "2468") },
		func() (PINResult, error) { return ls.VerifyLockPIN("2468", 0) },
		func() (PINResult, error) { return ls.SetLockPIN("2468", "1357") },
		func() (PINResult, error) { return ls.ClearLockPIN("1357") },
		func() (PINResult, error) { return ls.SetLockPIN("", "2468") },
	} {
		if r, err := step(); err != nil || !r.OK {
			t.Fatalf("%+v %v", r, err)
		}
	}
	for _, p := range []string{DataKeysDir(dir), filepath.Join(dir, "keystore", "de"), filepath.Join(dir, "keystore", "ce")} {
		if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if locked, err := ls.Credential(); locked || err != nil {
		t.Errorf("the credential class: locked %v, %v", locked, err)
	}
	for _, st := range []any{ls.LockStatus(), ls.PayStatus()} {
		raw, err := json.Marshal(st)
		var fields map[string]any
		if err == nil {
			err = json.Unmarshal(raw, &fields)
		}
		for _, name := range []string{"credential_locked", "credential_err", "locked"} {
			if _, ok := fields[name]; ok || err != nil {
				t.Errorf("%s %v", raw, err)
			}
		}
	}
}
