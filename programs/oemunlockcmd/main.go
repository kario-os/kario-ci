// phone-oemunlock reads and sets "Allow OEM unlocking" where the
// bootloader reads it (43-phone-partitions.md §8.2): the lowest bit of the
// last byte of the partition named frp, the byte Qualcomm's ABL reads at the
// end of frp's last block (ReadAllowUnlockValue) and boot/policy's
// kbp_frp_allows_unlock decides on. Android keeps the same byte (0 or 1,
// PersistentDataBlockService). Settings' switch is meant to run it.
//
//	phone-oemunlock        allowed or not allowed; exit 3 without an frp partition
//	phone-oemunlock on     allow OEM unlocking
//	phone-oemunlock off    no longer allow it
//
// It writes that one bit and nothing else of the partition, only when it
// changes, and reads it back from the device. It refuses when no partition
// or more than one is named frp, or the one there is read-only or held.
package oemunlockcmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Paths are where it looks (tests point them elsewhere).
type Paths struct {
	Sys string // the block devices in sysfs: partitions by their GPT name (PARTNAME)
	Dev string // their device nodes
}

// System is the phone's.
func System() Paths {
	return Paths{Sys: "/sys/class/block", Dev: "/dev"}
}

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	os.Exit(Run(os.Args[1:], os.Stdout, System()))
}

// NoFrp is its exit status on a board without an frp partition (Settings
// shows no switch there).
const NoFrp = 3

var errNoFrp = errors.New("no frp partition")

// beforeReadBack, when set, runs between the write and its read-back (tests).
var beforeReadBack func(path string)

// Run is the program on args, saying what it did on out: its exit status.
// Rescue mode's phone-rescue runs it too (its "oemunlock off").
func Run(args []string, out io.Writer, p Paths) int {
	say := func(f string, a ...any) { fmt.Fprintf(out, "phone-oemunlock: "+f+"\n", a...) }
	want := -1
	switch {
	case len(args) == 0:
	case len(args) == 1 && args[0] == "on":
		want = 1
	case len(args) == 1 && args[0] == "off":
		want = 0
	default:
		say("[on|off]")
		return 2
	}
	dev, err := frp(p)
	if errors.Is(err, errNoFrp) {
		say("%v", err)
		return NoFrp
	}
	if err != nil {
		say("%v", err)
		return 1
	}
	path := filepath.Join(p.Dev, dev)
	if want < 0 {
		b, _, err := last(path, os.O_RDONLY)
		if err != nil {
			say("%v", err)
			return 1
		}
		say("%s", state(b&1 == 1))
		return 0
	}
	if raw, err := os.ReadFile(filepath.Join(p.Sys, dev, "ro")); err == nil && strings.TrimSpace(string(raw)) != "0" {
		say("%s (frp) is read-only; nothing written", path)
		return 1
	}
	if err := set(path, byte(want)); err != nil {
		say("%v", err)
		return 1
	}
	say("%s", state(want == 1))
	return 0
}

func state(on bool) string {
	if on {
		return "allowed"
	}
	return "not allowed"
}

// frp: the kernel's name of the one partition the GPT names frp.
func frp(p Paths) (string, error) {
	ents, err := os.ReadDir(p.Sys)
	if err != nil {
		return "", err
	}
	var found []string
	for _, e := range ents {
		raw, err := os.ReadFile(filepath.Join(p.Sys, e.Name(), "uevent"))
		if err != nil {
			continue
		}
		for _, l := range strings.Split(string(raw), "\n") {
			if l == "PARTNAME=frp" {
				found = append(found, e.Name())
			}
		}
	}
	sort.Strings(found)
	switch len(found) {
	case 0:
		return "", errNoFrp
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("more than one partition is named frp (%s); nothing written", strings.Join(found, ", "))
}

// last: the partition's last byte and its offset, from a file opened so.
func last(path string, flag int) (byte, int64, error) {
	f, err := os.OpenFile(path, flag, 0)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	return lastOf(f, path)
}

func lastOf(f *os.File, path string) (byte, int64, error) {
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, 0, err
	}
	if end <= 0 {
		return 0, 0, fmt.Errorf("%s (frp) is empty", path)
	}
	b := make([]byte, 1)
	if _, err := f.ReadAt(b, end-1); err != nil {
		return 0, 0, fmt.Errorf("%s (frp): %v", path, err)
	}
	return b[0], end - 1, nil
}

// set makes the last byte's lowest bit bit, the byte's other bits as they
// were. O_EXCL: the kernel refuses a block device mounted or held by another.
func set(path string, bit byte) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_EXCL, 0)
	if err != nil {
		return fmt.Errorf("%v; nothing written", err)
	}
	defer f.Close()
	b, at, err := lastOf(f, path)
	if err != nil {
		return err
	}
	if b&1 == bit {
		return nil
	}
	b = b&^1 | bit
	if _, err := f.WriteAt([]byte{b}, at); err != nil {
		return fmt.Errorf("%s (frp): %v", path, err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("%s (frp): %v", path, err)
	}
	dropCache(f)
	if beforeReadBack != nil {
		beforeReadBack(path)
	}
	got := make([]byte, 1)
	if _, err := f.ReadAt(got, at); err != nil {
		return fmt.Errorf("%s (frp): reading back: %v", path, err)
	}
	if got[0] != b {
		return fmt.Errorf("%s (frp) read back is not what was written", path)
	}
	return nil
}
