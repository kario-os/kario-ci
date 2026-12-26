package wipe

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/datacrypt/datacrypttest"
	"github.com/kario-os/kario/keystore"
)

// deviceScript is the phone's wipe (yocto), which must do what Boot does.
const deviceScript = "../yocto/meta-phone/recipes-phone/phone-wipe/files/data-wipe"

// slotAbl is what the initramfs sources before deviceScript: its
// data_repair repairs a data partition that does not mount.
const slotAbl = "../yocto/meta-phone/recipes-phone/phone-ota/files/slot-abl"

// phoneState fills dir as a phone's state dir: a keystore with its identity
// and a PIN, the Shell's files, an app's data, a photo, a hidden file.
func phoneState(t *testing.T, dir string) (id, cert string) {
	t.Helper()
	ks, err := keystore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := ks.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatalf("PIN: %+v %v", r, err)
	}
	if _, err := ks.Sign("com.example.pay", "paycode", "", "x"); err != nil {
		t.Fatal(err)
	}
	for rel, text := range map[string]string{
		"shell/contacts.json":        `[{"name":"Li"}]`,
		"shell/accounts.json":        `{"accounts":[]}`,
		"apps/com.example.chat/x.db": "chat",
		"media/photos/1.jpg":         "jpeg",
		"files/notes.txt":            "notes",
		".hidden":                    "dot",
		"factory/stores/store.pub":   "store root",
		"settings.json":              "{}",
		"keystore/push/com.app.key":  "push",
	} {
		p := filepath.Join(dir, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	att, err := ks.Attest("system.test", "n", "")
	if err != nil {
		t.Fatal(err)
	}
	return att.DeviceID, att.DeviceCert
}

// files lists the regular files under dir, relative, sorted.
func files(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return nil
	})
	slices.Sort(out)
	return out
}

// kept checks that the state dir holds the identity and nothing else, and
// that its keystore is the same device without the PIN.
func kept(t *testing.T, state, id, cert string, saltBefore []byte) {
	t.Helper()
	want := []string{"factory/root-sm2.key", "factory/root.key", "factory/root.pub", "factory/stores/store.pub",
		"keystore/data.salt", "keystore/device-p256.key", "keystore/device-sm2.key", "keystore/device.key"}
	if got := files(t, state); !slices.Equal(got, want) {
		t.Fatalf("left after the wipe:\n%q\nwant\n%q", got, want)
	}
	if st, err := os.Stat(filepath.Join(state, "factory", "root.pub")); err != nil || st.Mode().Perm() != 0o644 {
		t.Fatalf("root.pub: %v %v", st.Mode(), err)
	}
	if st, err := os.Stat(filepath.Join(state, "keystore", "device.key")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("device.key: %v %v", st.Mode(), err)
	}
	salt, _ := os.ReadFile(keystore.DataSaltPath(state))
	if len(salt) != 32 || bytes.Equal(salt, saltBefore) {
		t.Fatalf("data salt %x, before %x", salt, saltBefore)
	}
	ks, err := keystore.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	att, err := ks.Attest("system.test", "n", "")
	if err != nil {
		t.Fatal(err)
	}
	if att.DeviceID != id || att.DeviceCert != cert {
		t.Fatalf("device %s %s, was %s %s", att.DeviceID, att.DeviceCert, id, cert)
	}
	if ks.LockStatus().PIN {
		t.Fatal("the lock-screen PIN outlived the wipe")
	}
}

// dataKeys puts into state what keystore/data-keys holds on a phone whose
// data is encrypted (the wrapped keys, a statefile copy and a temporary
// file, a wrap's secdiscardable) and returns the secdiscardable's bytes
// and a second name of it in other (a hard link), through which a test
// sees what became of its blocks.
func dataKeys(t *testing.T, state, other string) (sd []byte, link string) {
	t.Helper()
	sd = make([]byte, 16<<10)
	if _, err := rand.Read(sd); err != nil {
		t.Fatal(err)
	}
	dir := keystore.DataKeysDir(state)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := keystore.SecdiscardablePath(state, "kario-data-ce", []byte("01234567"))
	for name, raw := range map[string][]byte{"de.json": []byte(`{"blob":"de"}`), "de.json.bak": []byte(`{"blob":"de"}`),
		"ce.json": []byte(`{"blob":"ce"}`), ".ce-next.json.1234.tmp": []byte(`{"blob":"ce-`), filepath.Base(path): sd} {
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link = filepath.Join(other, "secdiscardable")
	if err := os.Link(path, link); err != nil {
		t.Fatal(err)
	}
	return sd, link
}

// destroyed checks that state's data keys are gone and that secdiscardable
// was overwritten in place before it went, not only unlinked: its other
// name reads as many zeros.
func destroyed(t *testing.T, state, link string, sd []byte) {
	t.Helper()
	if _, err := os.Lstat(keystore.DataKeysDir(state)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the data keys outlived the wipe: %v", err)
	}
	raw, err := os.ReadFile(link)
	if err != nil || len(raw) != len(sd) || !bytes.Equal(raw, make([]byte, len(sd))) {
		t.Fatalf("secdiscardable was removed without being overwritten: %d bytes, %d of them not zero, %v",
			len(raw), len(raw)-bytes.Count(raw, []byte{0}), err)
	}
}

// A requested wipe empties the state dir but for the device's identity, with
// a new data salt; the request goes with it, and the next boot does nothing.
func TestBootWipes(t *testing.T) {
	state, persist := t.TempDir(), t.TempDir()
	id, cert := phoneState(t, state)
	salt, _ := os.ReadFile(keystore.DataSaltPath(state))
	if did, err := Boot(state, persist); did || err != nil {
		t.Fatalf("no request: %v %v", did, err)
	}
	if err := os.WriteFile(filepath.Join(persist, "antitheft.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Request(persist, FromLockScreen); err != nil {
		t.Fatal(err)
	}
	if !Requested(persist) || Why(persist) != FromLockScreen {
		t.Fatalf("requested %v, why %q", Requested(persist), Why(persist))
	}
	if did, err := Boot(state, persist); !did || err != nil {
		t.Fatalf("%v %v", did, err)
	}
	kept(t, state, id, cert, salt)
	if Requested(persist) {
		t.Fatal("the request outlived the wipe")
	}
	if got := files(t, persist); !slices.Equal(got, []string{"antitheft.json"}) {
		t.Fatalf("persistent area %q", got)
	}
	before := files(t, state)
	if did, err := Boot(state, persist); did || err != nil || !slices.Equal(files(t, state), before) {
		t.Fatalf("a second boot: %v %v", did, err)
	}
}

// A factory reset removes the notes of the move into encryption
// (43-phone-partitions.md §11.9) with the data they were about: the
// owner's request, an early boot's allowance, a move stopped midway, the
// done note; the rest of the persistent area stays. Both ways, Boot and
// data-wipe. Before, they outlived the reset, its request asking to move
// the new data.
func TestResetRemovesTheMoveNotes(t *testing.T) {
	for _, how := range []string{"Boot", "data-wipe"} {
		t.Run(how, func(t *testing.T) {
			varlib, persist := t.TempDir(), t.TempDir()
			state := filepath.Join(varlib, "phone")
			phoneState(t, state)
			if err := datacrypt.RequestMove(persist); err != nil {
				t.Fatal(err)
			}
			for name, text := range map[string]string{"allowed": "boot=b1\n", "move": "copy media\n", "done": "at=1800000000\nde=00\n"} {
				if err := os.WriteFile(filepath.Join(datacrypt.MoveNotes(persist), name), []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(persist, "antitheft.json"), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := Request(persist, FromSettings); err != nil {
				t.Fatal(err)
			}
			if how == "Boot" {
				if did, err := Boot(state, persist); !did || err != nil {
					t.Fatalf("%v %v", did, err)
				}
			} else if out, err := exec.Command("sh", script(t), "empty", varlib, persist).CombinedOutput(); err != nil {
				t.Fatalf("data-wipe: %v\n%s", err, out)
			}
			if got := files(t, persist); !slices.Equal(got, []string{"antitheft.json"}) || datacrypt.MoveRequested(persist) {
				t.Errorf("the persistent area after the reset: %q", got)
			}
			if _, err := os.Lstat(datacrypt.MoveNotes(persist)); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("datacrypt/ after the reset: %v", err)
			}
		})
	}
}

// A wipe cut short after its copies were made (power lost while emptying)
// starts over at the next boot from the copies: the identity is not lost.
func TestBootStartsOver(t *testing.T) {
	state, persist := t.TempDir(), t.TempDir()
	id, cert := phoneState(t, state)
	salt, _ := os.ReadFile(keystore.DataSaltPath(state))
	if err := Request(persist, FromSettings); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(persist, dirName, keepName)
	for _, rel := range Keep {
		if err := copyTree(filepath.Join(state, rel), filepath.Join(keep, rel)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(persist, dirName, keptMark), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"keystore", "factory", "shell"} {
		if err := os.RemoveAll(filepath.Join(state, rel)); err != nil {
			t.Fatal(err)
		}
	}
	if did, err := Boot(state, persist); !did || err != nil {
		t.Fatalf("%v %v", did, err)
	}
	kept(t, state, id, cert, salt)
}

func script(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs(deviceScript)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	return p
}

// The phone's phone-wipe.service runs data-wipe empty on /var/lib: the same
// identity stays as Boot keeps, Wi-Fi networks and Bluetooth pairings go,
// the rest of /var/lib is not the phone's to empty. Without a request it
// does nothing.
func TestDeviceScriptEmpties(t *testing.T) {
	sh := script(t)
	varlib, persist := t.TempDir(), t.TempDir()
	state := filepath.Join(varlib, "phone")
	id, cert := phoneState(t, state)
	salt, _ := os.ReadFile(keystore.DataSaltPath(state))
	for rel, text := range map[string]string{"iwd/Home.psk": "[Security]", "bluetooth/AA:BB/info": "paired", "systemd/timesync/clock": ""} {
		p := filepath.Join(varlib, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func() {
		t.Helper()
		if out, err := exec.Command("sh", sh, "empty", varlib, persist).CombinedOutput(); err != nil {
			t.Fatalf("data-wipe: %v\n%s", err, out)
		}
	}
	run()
	if _, err := os.Stat(filepath.Join(state, "shell", "contacts.json")); err != nil {
		t.Fatal("data-wipe emptied without a request")
	}
	if err := Request(persist, FromSettings); err != nil {
		t.Fatal(err)
	}
	run()
	kept(t, state, id, cert, salt)
	if got := files(t, varlib); !slices.Contains(got, "systemd/timesync/clock") || slices.ContainsFunc(got, func(f string) bool {
		return strings.HasPrefix(f, "iwd/") || strings.HasPrefix(f, "bluetooth/")
	}) {
		t.Fatalf("/var/lib after the wipe: %q", got)
	}
	if Requested(persist) {
		t.Fatal("the request outlived the wipe")
	}
	if st, err := os.Stat(state); err != nil || st.Mode().Perm() != 0o711 {
		t.Fatalf("/var/lib/phone: %v %v", st.Mode(), err)
	}
}

// Where /var/lib is the data partition (the 6T's A/B layout, rescue mode's
// erase in place), what a repair moved into its lost+found is the user's
// too: data-wipe empty takes it with the rest and leaves the directory.
func TestDeviceScriptEmptiesLostFound(t *testing.T) {
	sh := script(t)
	varlib, persist := t.TempDir(), t.TempDir()
	state := filepath.Join(varlib, "phone")
	id, cert := phoneState(t, state)
	salt, _ := os.ReadFile(keystore.DataSaltPath(state))
	lost := filepath.Join(varlib, "lost+found")
	for rel, text := range map[string]string{"#16386/notes.txt": "the user's notes", "#16386/keystore/device.key": "an old key", "#12": "", ".#9": "x"} {
		p := filepath.Join(lost, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(lost, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Request(persist, FromSettings); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", sh, "empty", varlib, persist).CombinedOutput(); err != nil {
		t.Fatalf("data-wipe: %v\n%s", err, out)
	}
	kept(t, state, id, cert, salt)
	ents, err := os.ReadDir(lost)
	if err != nil || len(ents) != 0 {
		t.Fatalf("lost+found after the wipe: %v %v", ents, err)
	}
	if st, err := os.Stat(lost); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("lost+found: %v %v", st.Mode(), err)
	}
}

// What a repair moved into lost+found beside the state dir (the data
// partition's top) is overwritten with zeros in place before it goes, on
// both paths: a removed file's blocks read back from the partition, and a
// directory of data keys the repair named nowhere is out of Destroy's
// reach. Each file's other name (a hard link outside) reads as many zeros,
// a file of more than one 64 KiB block too; a link in it is removed, its
// target untouched; the directory stays. Before, data-wipe only removed
// them, and Boot left lost+found as it was.
func TestWipeZeroesLostFound(t *testing.T) {
	sh := script(t)
	big := make([]byte, 3<<16+5)
	if _, err := rand.Read(big); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"go", "data-wipe"} {
		t.Run(path, func(t *testing.T) {
			varlib, persist, other := t.TempDir(), t.TempDir(), t.TempDir()
			state := filepath.Join(varlib, "phone")
			id, cert := phoneState(t, state)
			salt, _ := os.ReadFile(keystore.DataSaltPath(state))
			lost := filepath.Join(varlib, "lost+found")
			files := map[string][]byte{
				"#16386/ce.json":          []byte(`{"blob":"ce"}`),
				"#16390/#16391/notes.txt": []byte("the user's notes"),
				"#12":                     big,
				".#9":                     []byte("x"),
			}
			files["#16386/secdiscardable-kario-data-ce-3031323334353637"] = big[:16<<10]
			links := map[string]string{}
			for rel, raw := range files {
				p := filepath.Join(lost, rel)
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, raw, 0o600); err != nil {
					t.Fatal(err)
				}
				links[rel] = filepath.Join(other, strings.ReplaceAll(rel, "/", "_"))
				if err := os.Link(p, links[rel]); err != nil {
					t.Fatal(err)
				}
			}
			target := filepath.Join(other, "not the phone's")
			if err := os.WriteFile(target, []byte("kept"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(lost, "#13")); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(lost, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := Request(persist, FromSettings); err != nil {
				t.Fatal(err)
			}
			if path == "go" {
				if did, err := Boot(state, persist); !did || err != nil {
					t.Fatal(did, err)
				}
			} else if out, err := exec.Command("sh", sh, "empty", varlib, persist).CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			kept(t, state, id, cert, salt)
			if ents, err := os.ReadDir(lost); err != nil || len(ents) != 0 {
				t.Errorf("lost+found after the wipe: %v %v", ents, err)
			}
			if st, err := os.Lstat(lost); err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
				t.Errorf("lost+found: %v %v", st, err)
			}
			for rel, raw := range files {
				got, err := os.ReadFile(links[rel])
				if err != nil || !bytes.Equal(got, make([]byte, len(raw))) {
					t.Errorf("%s not overwritten in place: %d bytes, %d of them not zero, %v",
						rel, len(got), len(got)-bytes.Count(got, []byte{0}), err)
				}
			}
			if got, err := os.ReadFile(target); err != nil || string(got) != "kept" {
				t.Errorf("a link's target: %q %v", got, err)
			}
		})
	}
}

// The request goes last: a power loss while the wipe cleans up (here a
// stand-in rm that stops at the wipe's directory) leaves the request alone,
// and its wipe starts over from the identity put back. A kept mark without a
// request would hand its copies to the next reset, which would put back the
// identity of an earlier one (without the record of an unlock since).
func TestDeviceScriptRequestGoesLast(t *testing.T) {
	sh := script(t)
	varlib, persist, bin := t.TempDir(), t.TempDir(), t.TempDir()
	state := filepath.Join(varlib, "phone")
	id, cert := phoneState(t, state)
	salt, _ := os.ReadFile(keystore.DataSaltPath(state))
	dir := filepath.Join(persist, dirName)
	rm := `for a; do :; done; [ "$a" = "$WIPE_DIR" ] && exit 1; PATH=${PATH#*:}; exec rm "$@"`
	if err := os.WriteFile(filepath.Join(bin, "rm"), []byte("#!/bin/sh\n"+rm+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Request(persist, FromSettings); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", sh, "empty", varlib, persist)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "WIPE_DIR="+dir)
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("data-wipe went past the stand-in rm:\n%s", out)
	}
	if got := files(t, dir); !slices.Equal(got, []string{request}) {
		t.Fatalf("left by the wipe cut short: %q, want the request alone", got)
	}
	if out, err := exec.Command("sh", sh, "empty", varlib, persist).CombinedOutput(); err != nil {
		t.Fatalf("data-wipe: %v\n%s", err, out)
	}
	kept(t, state, id, cert, salt)
	if Requested(persist) {
		t.Fatal("the request outlived the wipe")
	}
}

// The initramfs makes the data partition anew with data-wipe's wipe_format;
// here mount, umount and mkfs.ext4 are stand-ins (a directory is the
// partition, a link the mount): the identity is kept across the new file
// system, and everything else the partition held is gone.
func TestDeviceScriptFormats(t *testing.T) {
	sh := script(t)
	part, mnt, persist, bin := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	state := filepath.Join(part, "phone")
	id, cert := phoneState(t, state)
	salt, _ := os.ReadFile(keystore.DataSaltPath(state))
	if err := os.WriteFile(filepath.Join(part, "dropbear-host-key"), []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"mount":     `[ "$1" = -t ] && shift 2; rmdir "$2" && ln -s "$1" "$2"`,
		"umount":    `rm "$1" && mkdir "$1"`,
		"mkfs.ext4": `for d; do :; done; find "$d" -mindepth 1 -maxdepth 1 -exec rm -rf {} +; mkdir "$d/lost+found"; echo "$*" > "$MKFS_LOG"`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := Request(persist, FromLockScreen); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "mkfs")
	cmd := exec.Command("sh", "-c", `. "$1"; wipe_requested "$4" && wipe_format "$2" "$3" "$4"`, "sh", sh, part, mnt, persist)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "MKFS_LOG="+log)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("wipe_format: %v\n%s", err, out)
	}
	if args, _ := os.ReadFile(log); !strings.Contains(string(args), "-L data "+part) {
		t.Fatalf("mkfs.ext4 %q", args)
	}
	if got := files(t, part); slices.Contains(got, "dropbear-host-key") {
		t.Fatalf("the partition after the wipe: %q", got)
	}
	kept(t, state, id, cert, salt)
	if Requested(persist) {
		t.Fatal("the request outlived the wipe")
	}
	if st, err := os.Lstat(mnt); err != nil || !st.IsDir() {
		t.Fatalf("the partition is still mounted: %v %v", st.Mode(), err)
	}
}

// A data partition that does not mount (its superblock lost, or errors the
// kernel refuses) is repaired before the wipe gives the identity up: here
// the stand-in mount refuses it until the stand-in e2fsck has run (or
// mkfs.ext4 made it anew), and the identity is kept as on one that mounts.
// The partition made anew, nothing is trimmed (a stand-in fstrim).
func TestDeviceScriptRepairsWhatDoesNotMount(t *testing.T) {
	sh := script(t)
	abl, err := filepath.Abs(slotAbl)
	if err != nil {
		t.Fatal(err)
	}
	part, mnt, persist, bin, tmp := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	state := filepath.Join(part, "phone")
	id, cert := phoneState(t, state)
	salt, _ := os.ReadFile(keystore.DataSaltPath(state))
	for name, body := range map[string]string{
		"mount":        `echo "mount $*" >> "$OPS"; [ -e "$MOUNTS" ] || exit 32; [ "$1" = -t ] && shift 2; rmdir "$2" && ln -s "$1" "$2"`,
		"umount":       `echo "umount $*" >> "$OPS"; rm "$1" && mkdir "$1"`,
		"e2fsck":       `echo "e2fsck $*" >> "$OPS"; : > "$MOUNTS"; exit 1`,
		"mkfs.ext4":    `echo "mkfs.ext4 $*" >> "$OPS"; for d; do :; done; find "$d" -mindepth 1 -maxdepth 1 -exec rm -rf {} +; : > "$MOUNTS"`,
		"phone-rescue": `echo "phone-rescue $*" >> "$OPS"`,
		"fstrim":       `echo "fstrim $*" >> "$OPS"`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := Request(persist, FromLockScreen); err != nil {
		t.Fatal(err)
	}
	ops := filepath.Join(tmp, "ops")
	cmd := exec.Command("sh", "-c", `. "$1"; log() { echo "$*"; }; . "$2"; wipe_requested "$5" && wipe_format "$3" "$4" "$5"`,
		"sh", abl, sh, part, mnt, persist)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "OPS="+ops, "MOUNTS="+filepath.Join(tmp, "mounts"), "TMPDIR="+tmp)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("wipe_format: %v\n%s", err, out)
	}
	kept(t, state, id, cert, salt)
	if Requested(persist) {
		t.Fatal("the request outlived the wipe")
	}
	raw, _ := os.ReadFile(ops)
	m := "mount -t ext4 " + part + " " + mnt
	want := []string{m, "phone-rescue ui busy checking", "e2fsck -f -y " + part, m, "umount " + mnt,
		"mkfs.ext4 -F -q -L data " + part, m, "umount " + mnt}
	if got := strings.Split(strings.TrimSpace(string(raw)), "\n"); !slices.Equal(got, want) {
		t.Fatalf("asked:\n%q\nwant\n%q\n%s", got, want, out)
	}
	if !strings.Contains(string(out), "data: checked and repaired") || strings.Contains(string(out), "are lost") {
		t.Fatalf("the log:\n%s", out)
	}
}

// A repair from a backup superblock clears the inodes e2fsck finds damaged,
// the keystore's among them, and the partition may mount all the same:
// here the stand-in e2fsck leaves only the files it is given. Without a
// device key or the record of one in the TEE the wipe says the device's
// keys are lost, and keeps what survived (the factory's store root) and
// makes the partition anew as before. A partition that mounts unrepaired
// with no device key yet (a phone before its keystore's first start) is
// no news.
func TestDeviceScriptSaysARepairLostTheIdentity(t *testing.T) {
	sh := script(t)
	abl, err := filepath.Abs(slotAbl)
	if err != nil {
		t.Fatal(err)
	}
	const lostLine = "phone-wipe: the data partition's repair left no device key: the device's keys and certificates are lost"
	for _, c := range []struct {
		name     string
		survives []string // of the partition, by the stand-in e2fsck; nil: it mounts unrepaired
		left     []string
		said     bool
	}{
		{"the keystore cleared", []string{"phone/factory/stores/store.pub"},
			[]string{"factory/stores/store.pub", "keystore/data.salt"}, true},
		{"the TEE's record left", []string{"phone/factory/stores/store.pub", "phone/keystore/device-tee.json"},
			[]string{"factory/stores/store.pub", "keystore/data.salt", "keystore/device-tee.json"}, false},
		{"no key before the first start", nil,
			[]string{"factory/stores/store.pub", "keystore/data.salt"}, false},
	} {
		part, mnt, persist, bin, tmp := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
		state := filepath.Join(part, "phone")
		mounts := filepath.Join(tmp, "mounts")
		if c.survives == nil {
			if err := os.MkdirAll(filepath.Join(state, "factory", "stores"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(state, "factory", "stores", "store.pub"), []byte("store root"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(mounts, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		} else {
			phoneState(t, state)
			if slices.Contains(c.survives, "phone/keystore/device-tee.json") {
				if err := os.WriteFile(filepath.Join(state, "keystore", "device-tee.json"), []byte("tee"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		for name, body := range map[string]string{
			"mount":  `echo "mount $*" >> "$OPS"; [ -e "$MOUNTS" ] || exit 32; [ "$1" = -t ] && shift 2; rmdir "$2" && ln -s "$1" "$2"`,
			"umount": `echo "umount $*" >> "$OPS"; rm "$1" && mkdir "$1"`,
			"e2fsck": `echo "e2fsck $*" >> "$OPS"; for d; do :; done
find "$d" -type f | while read -r f; do case " $SURVIVES " in *" ${f#"$d"/} "*) ;; *) rm "$f" ;; esac; done
: > "$MOUNTS"; exit 1`,
			"mkfs.ext4": `echo "mkfs.ext4 $*" >> "$OPS"; for d; do :; done; find "$d" -mindepth 1 -maxdepth 1 -exec rm -rf {} +; : > "$MOUNTS"`,
		} {
			if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := Request(persist, FromSettings); err != nil {
			t.Fatal(err)
		}
		ops := filepath.Join(tmp, "ops")
		// As root data-wipe logs to the kernel; here it logs where the test reads it.
		cmd := exec.Command("sh", "-c", `. "$1"; log() { echo "$*"; }; . "$2"; wipe_log() { echo "phone-wipe: $*"; }
wipe_requested "$5" && wipe_format "$3" "$4" "$5"`, "sh", abl, sh, part, mnt, persist)
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "OPS="+ops, "MOUNTS="+mounts, "TMPDIR="+tmp,
			"SURVIVES="+strings.Join(c.survives, " "))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: wipe_format: %v\n%s", c.name, err, out)
		}
		if got := files(t, state); !slices.Equal(got, c.left) {
			t.Fatalf("%s: left after the wipe:\n%q\nwant\n%q\n%s", c.name, got, c.left, out)
		}
		if raw, err := os.ReadFile(filepath.Join(state, "factory", "stores", "store.pub")); err != nil || string(raw) != "store root" {
			t.Fatalf("%s: the store root after the wipe: %q %v", c.name, raw, err)
		}
		if Requested(persist) {
			t.Fatalf("%s: the request outlived the wipe", c.name)
		}
		raw, _ := os.ReadFile(ops)
		if !strings.Contains(string(raw), "mkfs.ext4 -F -q -L data "+part+"\n") || strings.Contains(string(raw), "e2fsck") != (c.survives != nil) {
			t.Fatalf("%s: asked:\n%s", c.name, raw)
		}
		if c.said {
			if strings.Count(string(out), lostLine) != 1 || !strings.Contains(string(out), "data: checked and repaired") ||
				strings.Contains(string(out), "does not mount: the device's") {
				t.Fatalf("%s: the log:\n%s", c.name, out)
			}
		} else if strings.Contains(string(out), "are lost") {
			t.Fatalf("%s: the log:\n%s", c.name, out)
		}
	}
}

// A factory reset keeps the record that the device was unlocked once (and
// locks a simulated unlock again), on both paths: attestations still say so.
func TestEverUnlockedKept(t *testing.T) {
	sh := script(t)
	for _, path := range []string{"go", "data-wipe"} {
		varlib, persist := t.TempDir(), t.TempDir()
		state := filepath.Join(varlib, "phone")
		phoneState(t, state)
		ks, err := keystore.Open(state)
		if err != nil {
			t.Fatal(err)
		}
		if err := ks.SetUnlocked(true); err != nil {
			t.Fatal(err)
		}
		if err := Request(persist, FromSettings); err != nil {
			t.Fatal(err)
		}
		if path == "go" {
			if did, err := Boot(state, persist); !did || err != nil {
				t.Fatalf("%s: %v %v", path, did, err)
			}
		} else if out, err := exec.Command("sh", sh, "empty", varlib, persist).CombinedOutput(); err != nil {
			t.Fatalf("data-wipe: %v\n%s", err, out)
		}
		ks, err = keystore.Open(state)
		if err != nil {
			t.Fatal(err)
		}
		a, err := ks.AttestEnv("system.test", "n", "", false, false)
		if err != nil {
			t.Fatal(err)
		}
		if ks.Unlocked() || a.Signals == nil || !a.Signals.EverUnlocked {
			t.Fatalf("%s: after the wipe unlocked %v, signals %+v", path, ks.Unlocked(), a.Signals)
		}
	}
}

// A factory reset keeps what a TEE phone's identity is beside the factory's
// files, on both paths: the record of the device key in the TA (without
// it, a TA that did not answer at the next start would leave the phone on
// a software key) and the seed of the secrets the device key's would be.
func TestTEEDeviceKeyKept(t *testing.T) {
	sh := script(t)
	rels := []string{"keystore/device-tee.json", "keystore/seed.key"}
	for i, p := range []string{keystore.DeviceTEEPath(""), keystore.SeedPath("")} {
		if p != rels[i] || !slices.Contains(Keep, p) {
			t.Fatalf("%s is not kept (Keep %q)", p, Keep)
		}
	}
	for _, path := range []string{"go", "data-wipe"} {
		varlib, persist := t.TempDir(), t.TempDir()
		state := filepath.Join(varlib, "phone")
		for _, rel := range append(rels, "keystore/lock.json", "factory/device.cert") {
			p := filepath.Join(state, rel)
			_ = os.MkdirAll(filepath.Dir(p), 0o700)
			if err := os.WriteFile(p, []byte(rel), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := Request(persist, FromSettings); err != nil {
			t.Fatal(err)
		}
		if path == "go" {
			if did, err := Boot(state, persist); !did || err != nil {
				t.Fatalf("%s: %v %v", path, did, err)
			}
		} else if out, err := exec.Command("sh", sh, "empty", varlib, persist).CombinedOutput(); err != nil {
			t.Fatalf("data-wipe: %v\n%s", err, out)
		}
		want := []string{"factory/device.cert", "keystore/data.salt", "keystore/device-tee.json", "keystore/seed.key"}
		if got := files(t, state); !slices.Equal(got, want) {
			t.Fatalf("%s: left after the wipe:\n%q\nwant\n%q", path, got, want)
		}
		for _, rel := range rels {
			if raw, err := os.ReadFile(filepath.Join(state, rel)); err != nil || string(raw) != rel {
				t.Errorf("%s: %s after the wipe: %q %v", path, rel, raw, err)
			}
		}
	}
}

// untouched checks that a wipe cut short before it emptied anything left
// state's data, its identity and its PIN, and the request.
func untouched(t *testing.T, state, persist string) {
	t.Helper()
	for _, rel := range []string{"shell/contacts.json", "media/photos/1.jpg", "keystore/lock.json", "keystore/device.key", "factory/root.pub"} {
		if _, err := os.Stat(filepath.Join(state, rel)); err != nil {
			t.Fatalf("%s went before the wipe got to it: %v", rel, err)
		}
	}
	if !Requested(persist) {
		t.Fatal("the request went with a wipe cut short")
	}
}

// A wipe destroys the data keys before anything else (docs/43 §11.6): one
// that stops at its first step after that (here a kept path it cannot
// copy, a link) has overwritten secdiscardable in place and removed it, the
// wrapped keys and the data salt, and left everything else; the next boot
// finishes it.
func TestBootDestroysTheDataKeysFirst(t *testing.T) {
	state, persist, other := t.TempDir(), t.TempDir(), t.TempDir()
	id, cert := phoneState(t, state)
	salt, _ := os.ReadFile(keystore.DataSaltPath(state))
	sd, link := dataKeys(t, state, other)
	bad := filepath.Join(state, "factory", "link")
	if err := os.Symlink("root.pub", bad); err != nil {
		t.Fatal(err)
	}
	if err := Request(persist, FromSettings); err != nil {
		t.Fatal(err)
	}
	if did, err := Boot(state, persist); !did || err == nil {
		t.Fatalf("a link among the kept paths: %v %v", did, err)
	}
	destroyed(t, state, link, sd)
	if _, err := os.Stat(keystore.DataSaltPath(state)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the data salt outlived the wipe's first step: %v", err)
	}
	untouched(t, state, persist)
	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
	if did, err := Boot(state, persist); !did || err != nil {
		t.Fatalf("the next boot: %v %v", did, err)
	}
	kept(t, state, id, cert, salt)
}

// data-wipe destroys the data keys before anything else too, on both its
// paths: emptying in place (phone-wipe.service) and making the partition
// anew (the initramfs' wipe_format; mount, umount and mkfs.ext4 are
// stand-ins). Each stops at its first step after that, a stand-in cp that
// fails as the identity is copied: secdiscardable was overwritten in place
// and removed with the wrapped keys and the data salt, nothing else went,
// wipe_format did not make the partition anew, and the next boot finishes
// the wipe.
func TestDeviceScriptDestroysTheDataKeysFirst(t *testing.T) {
	sh := script(t)
	for _, path := range []string{"empty", "format"} {
		varlib, persist, other, bin, cut := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
		state := filepath.Join(varlib, "phone")
		id, cert := phoneState(t, state)
		salt, _ := os.ReadFile(keystore.DataSaltPath(state))
		sd, link := dataKeys(t, state, other)
		mkfsLog := filepath.Join(other, "mkfs")
		for name, body := range map[string]string{
			"mount":     `[ "$1" = -t ] && shift 2; rmdir "$2" && ln -s "$1" "$2"`,
			"umount":    `rm "$1" && mkdir "$1"`,
			"mkfs.ext4": `for d; do :; done; find "$d" -mindepth 1 -maxdepth 1 -exec rm -rf {} +; mkdir "$d/lost+found"; echo "$*" >> "$MKFS_LOG"`,
		} {
			for _, dir := range []string{bin, cut} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := os.WriteFile(filepath.Join(cut, "cp"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := Request(persist, FromSettings); err != nil {
			t.Fatal(err)
		}
		run := func(dir string) ([]byte, error) {
			cmd := exec.Command("sh", sh, "empty", varlib, persist)
			if path == "format" {
				cmd = exec.Command("sh", "-c", `. "$1"; wipe_requested "$4" && wipe_format "$2" "$3" "$4"`, "sh", sh, varlib, t.TempDir(), persist)
			}
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "MKFS_LOG="+mkfsLog)
			return cmd.CombinedOutput()
		}
		if out, err := run(cut); err == nil {
			t.Fatalf("%s: the wipe went past the stand-in cp:\n%s", path, out)
		}
		destroyed(t, state, link, sd)
		if _, err := os.Stat(keystore.DataSaltPath(state)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s: the data salt outlived the wipe's first step: %v", path, err)
		}
		untouched(t, state, persist)
		if _, err := os.Stat(mkfsLog); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s: the partition was made anew without the identity kept: %v", path, err)
		}
		if out, err := run(bin); err != nil {
			t.Fatalf("%s: the next boot: %v\n%s", path, err, out)
		}
		kept(t, state, id, cert, salt)
	}
}

// What unwraps the data keys is never kept (docs/43 §11.6): Destroy holds
// the data keys' directory, the secdiscardables and the data salt, Keep
// names none of them nor a path above or under one, and data-wipe's lists
// are Go's. Adding one of them, or the whole of keystore/, to Keep fails
// here.
func TestKeepHoldsNoDataKey(t *testing.T) {
	covers := func(dir, p string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }
	sd := keystore.SecdiscardablePath("", "kario-data-ce", make([]byte, 8))
	for _, p := range []string{keystore.DataKeysDir(""), sd, keystore.DataSaltPath("")} {
		if !slices.ContainsFunc(Destroy, func(d string) bool { return covers(d, p) }) {
			t.Errorf("Destroy %q leaves %s", Destroy, p)
		}
	}
	raw, err := os.ReadFile(deviceScript)
	if err != nil {
		t.Fatal(err)
	}
	list := func(name string) []string {
		m := regexp.MustCompile(`(?m)^` + name + `="([^"]*)"$`).FindSubmatch(raw)
		if m == nil {
			t.Fatalf("data-wipe has no %s", name)
		}
		var rels []string
		for _, p := range strings.Fields(string(m[1])) {
			rel, ok := strings.CutPrefix(p, "phone/")
			if !ok {
				t.Errorf("data-wipe's %s names %s, outside phone/", name, p)
			}
			rels = append(rels, rel)
		}
		return rels
	}
	scriptKeep, scriptDestroy := list("WIPE_KEEP"), list("WIPE_DESTROY")
	if !slices.Equal(scriptKeep, Keep) || !slices.Equal(scriptDestroy, Destroy) {
		t.Errorf("data-wipe keeps %q and destroys %q; Go keeps %q and destroys %q", scriptKeep, scriptDestroy, Keep, Destroy)
	}
	for _, keep := range [][]string{Keep, scriptKeep} {
		for _, k := range keep {
			for _, d := range slices.Concat(Destroy, scriptDestroy) {
				if covers(k, d) || covers(d, k) {
					t.Errorf("%s is kept, and %s is destroyed", k, d)
				}
			}
		}
	}
}

// boardCrypt is the crypt of the board the tests encrypt the list on.
const boardCrypt = "iv_ino_lblk_64"

// newKeys adds new keys of the device and credential classes to k, as
// phone-datakeys does at the first boot and at the one after a wipe.
func newKeys(t *testing.T, k *datacrypttest.Kernel, mnt string) map[string]datacrypt.Key {
	t.Helper()
	keys := map[string]datacrypt.Key{}
	for _, c := range []string{datacrypt.DE, datacrypt.CE} {
		raw := make([]byte, datacrypt.MaxKeySize)
		if _, err := rand.Read(raw); err != nil {
			t.Fatal(err)
		}
		id, err := k.AddKey(mnt, raw)
		if err != nil {
			t.Fatal(err)
		}
		keys[c] = datacrypt.Key{ID: id}
	}
	return keys
}

// On a board whose user data is encrypted (docs/43 §11.6) a wipe leaves no
// directory of the list (datacrypt.Classes) with the policy of a key it
// destroyed: the next boot's phone-datakeys makes them anew with new keys
// and holds no unit back. A policy is a directory's, not its path's
// (datacrypttest): one emptied in place keeps it. Boot wipes the state dir
// (on a computer, phone-shell's bootState removes the list's directories
// beside it); data-wipe empties /var/lib/phone and removes iwd and
// bluetooth beside it. The identity is kept.
func TestWipeLeavesNoDirectoryOfTheDestroyedKeys(t *testing.T) {
	sh := script(t)
	for _, path := range []string{"go", "data-wipe"} {
		varlib, persist := t.TempDir(), t.TempDir()
		state := filepath.Join(varlib, "phone")
		dirs := datacrypt.Classes()
		if path == "go" {
			dirs = slices.DeleteFunc(dirs, func(d datacrypt.Dir) bool { return strings.HasPrefix(d.Path, "../") })
		}
		k := datacrypttest.New()
		if r := datacrypt.Apply(k, state, dirs, boardCrypt, newKeys(t, k, varlib)); !r.OK() {
			t.Fatalf("%s: the first boot: %+v", path, r)
		}
		id, cert := phoneState(t, state)
		salt, _ := os.ReadFile(keystore.DataSaltPath(state))
		// Held open, a directory the wipe removes keeps its inode: none
		// made after it takes its number, and with it its policy here.
		before := map[string]fs.FileInfo{}
		for _, d := range dirs {
			p := filepath.Join(state, d.Path)
			if err := os.WriteFile(filepath.Join(p, "used"), []byte(d.Path), 0o600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(p)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { f.Close() })
			if before[d.Path], err = f.Stat(); err != nil {
				t.Fatal(err)
			}
		}
		if err := Request(persist, FromSettings); err != nil {
			t.Fatal(err)
		}
		if path == "go" {
			if did, err := Boot(state, persist); !did || err != nil {
				t.Fatalf("%s: %v %v", path, did, err)
			}
		} else if out, err := exec.Command("sh", sh, "empty", varlib, persist).CombinedOutput(); err != nil {
			t.Fatalf("data-wipe: %v\n%s", err, out)
		}
		kept(t, state, id, cert, salt)
		for _, d := range dirs {
			if now, err := os.Lstat(filepath.Join(state, d.Path)); d.Class != datacrypt.None && err == nil && os.SameFile(before[d.Path], now) {
				t.Errorf("%s: %s (%s) outlived the wipe, the destroyed key's policy with it", path, d.Path, d.Class)
			}
		}
		k.Boot()
		r := datacrypt.Apply(k, state, dirs, boardCrypt, newKeys(t, k, varlib))
		for _, d := range r.Dirs {
			if d.Problem != "" {
				t.Errorf("%s: the boot after the wipe: %s: %s", path, d.Path, d.Problem)
			}
		}
		if len(r.Held) > 0 {
			t.Errorf("%s: the boot after the wipe holds back %v", path, slices.Sorted(maps.Keys(r.Held)))
		}
	}
}

// What a wipe keeps is never in a directory the list encrypts, nor one
// above it: the kept paths go back unencrypted, with files in them, which
// phone-datakeys would find not as listed. Every directory the list
// encrypts beside the state dir (../) is one data-wipe removes whole.
func TestWipeKeepsNothingTheListEncrypts(t *testing.T) {
	covers := func(dir, p string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }
	raw, err := os.ReadFile(deviceScript)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^\tfor d in ([\w ]+); do$`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("data-wipe's wipe_empty names no directories")
	}
	removed := slices.DeleteFunc(strings.Fields(string(m[1])), func(d string) bool { return d == "phone" })
	beside := 0
	for _, d := range datacrypt.Classes() {
		if d.Class == datacrypt.None {
			continue
		}
		for _, k := range Keep {
			if covers(d.Path, k) || covers(k, d.Path) {
				t.Errorf("%s is kept, and the list encrypts %s (%s)", k, d.Path, d.Class)
			}
		}
		if rel, ok := strings.CutPrefix(d.Path, "../"); ok {
			beside++
			if !slices.Contains(removed, rel) {
				t.Errorf("data-wipe removes %q, not %s, which the list encrypts (%s)", removed, d.Path, d.Class)
			}
		}
	}
	if beside == 0 {
		t.Error("the list encrypts nothing beside the state dir: the test looks at nothing")
	}
}

// phone-wipe.service's wipe discards the file system's free blocks once it
// is done (fstrim -v on /var/lib, after the request went), best effort: an
// fstrim that fails, as on storage without discard, leaves the wipe done
// and data-wipe exiting 0, and says so. The initramfs makes the partition
// anew instead, which mke2fs discards, and runs no fstrim
// (TestDeviceScriptRepairsWhatDoesNotMount).
func TestDeviceScriptTrims(t *testing.T) {
	sh := script(t)
	for _, c := range []struct{ name, body, said string }{
		{"no discard", `echo "fstrim: $2: the discard operation is not supported" >&2; exit 1`,
			"phone-wipe: fstrim failed (exit 1; storage without discard?), the wipe stands: fstrim: VARLIB: the discard operation is not supported"},
		{"discard", `echo "$2: 1 GiB (1073741824 bytes) trimmed"`, "phone-wipe: fstrim: VARLIB: 1 GiB (1073741824 bytes) trimmed"},
	} {
		varlib, persist, bin, tmp := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
		state := filepath.Join(varlib, "phone")
		id, cert := phoneState(t, state)
		salt, _ := os.ReadFile(keystore.DataSaltPath(state))
		calls := filepath.Join(tmp, "calls")
		fstrim := `if [ -e "$PERSIST/wipe" ]; then echo "before the request went: $*"; else echo "$*"; fi >> "$CALLS"; ` + c.body
		if err := os.WriteFile(filepath.Join(bin, "fstrim"), []byte("#!/bin/sh\n"+fstrim+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := Request(persist, FromSettings); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", sh, "empty", varlib, persist)
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "CALLS="+calls, "PERSIST="+persist)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: data-wipe: %v\n%s", c.name, err, out)
		}
		kept(t, state, id, cert, salt)
		if Requested(persist) {
			t.Fatalf("%s: the request outlived the wipe", c.name)
		}
		if raw, _ := os.ReadFile(calls); string(raw) != "-v "+varlib+"\n" {
			t.Fatalf("%s: fstrim was asked %q", c.name, raw)
		}
		// As root data-wipe logs to the kernel instead.
		if os.Geteuid() == 0 {
			continue
		}
		said, done := strings.Index(string(out), strings.ReplaceAll(c.said, "VARLIB", varlib)), strings.Index(string(out), "phone-wipe: factory reset: done")
		if said < 0 || done < said {
			t.Fatalf("%s: data-wipe said:\n%s", c.name, out)
		}
	}
}

// A factory reset keeps the device's P-256 key on both paths, so the
// certificate the station issued for it still chains.
func TestP256KeyKept(t *testing.T) {
	sh := script(t)
	ca, err := keystore.LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	roots, _ := keystore.ParseRoots(ca.Root)
	for _, path := range []string{"go", "data-wipe"} {
		varlib, persist := t.TempDir(), t.TempDir()
		state := filepath.Join(varlib, "phone")
		phoneState(t, state)
		ks, err := keystore.Open(state)
		if err != nil {
			t.Fatal(err)
		}
		id, pub, pubSM2 := ks.CSR()
		certs, err := ca.Certify(keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2, DevicePubP256: ks.DevicePubP256()})
		if err != nil {
			t.Fatal(err)
		}
		if err := ks.InstallDeviceCerts(certs); err != nil {
			t.Fatal(err)
		}
		if err := Request(persist, FromSettings); err != nil {
			t.Fatal(err)
		}
		if path == "go" {
			if did, err := Boot(state, persist); !did || err != nil {
				t.Fatalf("%s: %v %v", path, did, err)
			}
		} else if out, err := exec.Command("sh", sh, "empty", varlib, persist).CombinedOutput(); err != nil {
			t.Fatalf("data-wipe: %v\n%s", err, out)
		}
		if ks, err = keystore.Open(state); err != nil {
			t.Fatal(err)
		}
		a, err := ks.Attest("system.test", "n", keystore.AlgP256)
		if err != nil {
			t.Fatal(err)
		}
		if err := keystore.VerifyAttestation(roots, a, "system.test", "n"); err != nil || a.DeviceCert != certs.CertP256 {
			t.Fatalf("%s: the P-256 chain after the wipe: %v", path, err)
		}
	}
}
