package keystore

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
)

var pinPaths = map[string]func(string) string{lockPIN: LockPath, parentalPIN: ParentPath, paymentPIN: PayPath}

// onDisk is the count of wrong tries in the file of the PIN label: what a
// power cut now leaves to the next start (-1: no file, or not whole).
func onDisk(dir, label string) int {
	var f struct {
		Failures int `json:"failures"`
	}
	raw, err := os.ReadFile(pinPaths[label](dir))
	if err == nil {
		err = json.Unmarshal(raw, &f)
	}
	if err != nil {
		return -1
	}
	return f.Failures
}

// restarted is the count of wrong tries of the PIN label that a start of
// phone-keystored now reads from the disk: what a power cut leaves.
func restarted(dir, label string) int {
	return NewSoftware(dir).PINTries(Derived{Label: label}).Failures
}

// setPINs sets the lock-screen PIN 2468, the parental PIN 1357 and the
// payment PIN 135790.
func setPINs(t *testing.T, ls *lockStore) {
	t.Helper()
	if r, err := ls.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatalf("set the PIN: %+v %v", r, err)
	}
	if r, err := ls.SetParentPIN("", "1357"); err != nil || !r.OK {
		t.Fatalf("set the parental PIN: %+v %v", r, err)
	}
	if r, err := ls.SetPayPIN(DefaultPIN, "135790"); err != nil || !r.OK {
		t.Fatalf("set the payment PIN: %+v %v", r, err)
	}
}

// Every PIN attempt is written down as a wrong one before the PIN is
// checked, as Gatekeeper counts it: cutting the power the moment a wrong
// PIN shows (an IP-Box) does not take the attempt back, for the
// lock-screen, parental and payment PINs alike. A right PIN clears the
// count afterwards.
func TestPINAttemptCountedBeforeTheCheck(t *testing.T) {
	dir := t.TempDir()
	var sw *software
	ls := lockWith(t, dir, func(l *lockStore) Backend {
		sw = &software{dir: dir, clock: l.clock}
		return sw
	})
	setPINs(t, ls)
	seen := map[string][]int{}
	sw.checking = func(label string) { seen[label] = append(seen[label], onDisk(dir, label)) }
	ls.VerifyLockPIN("0000", 0)
	ls.VerifyLockPIN("2468", 0)
	ls.VerifyParentPIN("0000")
	ls.VerifyParentPIN("1357")
	confirmPay(ls, "000000")
	confirmPay(ls, "135790")
	for label := range pinPaths {
		if got, want := seen[label], []int{1, 2}; !slices.Equal(got, want) {
			t.Errorf("%s: wrong tries on disk as each PIN was checked %v, want %v", label, got, want)
		}
	}
	again := openLock(t, dir)
	if l, pa, py := again.LockStatus(), again.ParentStatus(), again.PayStatus(); l.Failures != 0 || pa.Failures != 0 || py.Failures != 0 {
		t.Errorf("a right PIN left wrong tries: lock %d, parental %d, payment %d", l.Failures, pa.Failures, py.Failures)
	}
}

// A count the disk takes no more (full even for root) does not keep the
// owner out: the PIN is still checked, and the wrong ones count until a
// restart.
func TestPINCheckedWhenTheCountIsNotWritten(t *testing.T) {
	ls := pinStore(t)
	statefiletest.FailPast(t, 16, func() {
		if r, _ := ls.VerifyLockPIN("0000", 0); r.OK || r.Failures != 1 {
			t.Errorf("a wrong PIN: %+v", r)
		}
		if r, _ := ls.VerifyLockPIN("2468", 0); !r.OK {
			t.Errorf("the right PIN: %+v", r)
		}
		if r, _ := ls.VerifyParentPIN("1357"); !r.OK {
			t.Errorf("the right parental PIN: %+v", r)
		}
	})
}

// A disk full even for root takes every PIN's count all the same, before
// the PIN is checked: the counter file is written over in place and
// synced, which needs no block it does not have, and a restart counts on
// from it. Before, the count went into the PIN's file alone, which a full
// disk refuses: it held in memory, and a restart forgot it.
func TestPINCountReachesAFullDisk(t *testing.T) {
	dir := t.TempDir()
	var sw *software
	ls := lockWith(t, dir, func(l *lockStore) Backend {
		sw = &software{dir: dir, clock: l.clock}
		return sw
	})
	setPINs(t, ls)
	// The counter files fit under the limit, the PINs' files do not.
	statefiletest.FailPast(t, triesSize, func() {
		made := map[string]os.FileInfo{}
		for label, path := range pinPaths {
			made[label], _ = os.Stat(triesPath(path(dir)))
		}
		var synced []string
		statefile.WatchSyncs(func(p string) { synced = append(synced, p) })
		defer statefile.WatchSyncs(nil)
		seen := map[string][]int{}
		sw.checking = func(label string) {
			if !slices.Contains(synced, triesPath(pinPaths[label](dir))) {
				t.Errorf("%s checked before its counter file was synced", label)
			}
			synced = nil
			seen[label] = append(seen[label], restarted(dir, label))
		}
		for range 2 {
			ls.VerifyLockPIN("0000", 0)
			ls.VerifyParentPIN("0000")
			confirmPay(ls, "000000")
		}
		for label, path := range pinPaths {
			if got, want := seen[label], []int{1, 2}; !slices.Equal(got, want) {
				t.Errorf("%s: wrong tries a restart read as each PIN was checked %v, want %v", label, got, want)
			}
			if n := onDisk(dir, label); n != 0 {
				t.Errorf("%s: its file took the count %d: the disk is not full", label, n)
			}
			if fi, err := os.Stat(triesPath(path(dir))); err != nil || made[label] == nil || !os.SameFile(fi, made[label]) || fi.Size() != triesSize {
				t.Errorf("%s: the counter file not written in place: %v", label, err)
			}
		}
		again := openLock(t, dir)
		if l, pa, py := again.LockStatus(), again.ParentStatus(), again.PayStatus(); l.Failures != 2 || pa.Failures != 2 || py.Failures != 2 {
			t.Errorf("after a restart: wrong tries lock %d, parental %d, payment %d, want 2 each", l.Failures, pa.Failures, py.Failures)
		}
	})
}

// A counter file's write cut short at any byte, in either slot, leaves the
// count before it: the slot cut short reads as damaged and the other one
// stands, or the write is whole. A lower size limit cuts the write here,
// the kernel writing what fits under it; the PIN's file, the disk full,
// has no count to fall back on. Before, such a disk kept no count at all.
func TestPINCountTornWriteReadsTheOtherSlot(t *testing.T) {
	ls := pinStore(t)
	dir := ls.dir
	path := triesPath(LockPath(dir))
	statefiletest.FailPast(t, triesSize, func() {
		for before := 1; before <= 2; before++ {
			ls.VerifyLockPIN("0000", 0)
			kept, err := os.ReadFile(path)
			if n := restarted(dir, lockPIN); err != nil || n != before {
				t.Fatalf("%d wrong tries on a full disk: a restart reads %d, the counter file %v", before, n, err)
			}
			next := func(limit uint64) []byte {
				if err := os.WriteFile(path, kept, 0o600); err != nil {
					t.Fatal(err)
				}
				again := openLock(t, dir)
				statefiletest.FailPast(t, limit, func() { again.VerifyLockPIN("0000", 0) })
				raw, _ := os.ReadFile(path)
				return raw
			}
			whole := next(triesSize)
			for limit := uint64(1); limit < triesSize; limit++ {
				want := before
				if bytes.Equal(next(limit), whole) {
					want++
				}
				if got := restarted(dir, lockPIN); got != want {
					t.Errorf("after %d wrong tries, the next one's count cut at byte %d: a restart reads %d, want %d", before, limit, got, want)
				}
			}
			if err := os.WriteFile(path, kept, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// The count is the larger of the two places': a counter file gone or
// damaged counts as none, which is never fewer than the PIN's file holds,
// and the next start makes it again with the count. Before, a count that
// only the counter file held (a full disk) was lost.
func TestPINCountMostOfEitherPlace(t *testing.T) {
	ls := pinStore(t)
	dir := ls.dir
	path := triesPath(LockPath(dir))
	for range 3 {
		ls.VerifyLockPIN("0000", 0)
	}
	statefiletest.FailPast(t, triesSize, func() {
		for range 2 {
			ls.VerifyLockPIN("0000", 0)
		}
		if got := restarted(dir, lockPIN); got != 5 {
			t.Errorf("3 wrong tries in both places, 2 more in the counter file alone: a restart reads %d, want 5", got)
		}
		for _, d := range []struct {
			what   string
			damage func() error
		}{
			{"damaged in both slots", func() error {
				raw, err := os.ReadFile(path)
				if err == nil {
					raw[triesSlot-1]++
					raw[triesSize-1]++
					err = os.WriteFile(path, raw, 0o600)
				}
				return err
			}},
			{"cut short", func() error { return os.Truncate(path, triesSize-5) }},
			{"empty", func() error { return os.Truncate(path, 0) }},
			{"gone", func() error { return os.Remove(path) }},
		} {
			if err := d.damage(); err != nil {
				t.Fatal(err)
			}
			if got := restarted(dir, lockPIN); got != 3 {
				t.Errorf("the counter file %s: a restart reads %d, want the PIN's file's 3", d.what, got)
			}
			if n, ok := readTries(path); !ok || n != 3 {
				t.Errorf("the counter file %s: made again with %d (whole %v), want 3", d.what, n, ok)
			}
		}
	})
}

// A symbolic link where a counter file belongs is replaced by a file of
// its own, not written through.
func TestPINCountNotWrittenThroughALink(t *testing.T) {
	ls := pinStore(t)
	path := triesPath(LockPath(ls.dir))
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other.tries")
	if err := os.WriteFile(other, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, path); err != nil {
		t.Fatal(err)
	}
	ls.VerifyLockPIN("0000", 0)
	if got, _ := os.ReadFile(other); !bytes.Equal(got, raw) {
		t.Error("the count written through the link")
	}
	if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("the counter file not a file of its own: %v", err)
	}
	if n, ok := readTries(path); !ok || n != 1 {
		t.Errorf("the counter file holds %d (whole %v), want 1", n, ok)
	}
}
