package lastboot

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
)

// files is what is under dir, by path, with what each holds.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(p)
		out[p] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A crash store in an encrypted directory whose key is not in the kernel
// (43-phone-partitions.md §11.3) is not one without records, which is the
// first boot's: nothing there is read or written, and pstore is left for a
// boot that can keep it. The fake still shows what is kept there, which
// the kernel would not find by its plain name.
func TestCrashStoreLocked(t *testing.T) {
	ph := newPhone(t)
	ph.boot("b1", nil)
	ph.boot("b2", map[string]string{"dmesg-ramoops-0": panicDump})
	ph.shellStopped(watchdogEnv, 1)
	crashes := filepath.Join(ph.p.State, Dir)
	before := files(t, crashes)
	statefiletest.Encrypt(t, map[string]statefile.Crypt{crashes: statefile.Locked})

	if r, ok := Read(ph.p.State); ok {
		t.Errorf("record read: %+v", r)
	}
	if got := AskedBefore(ph.p); got != "" {
		t.Errorf("the shutdown asked before: %q", got)
	}
	if got := Kept(ph.p.State); got != nil {
		t.Errorf("kept boots listed: %q", got)
	}
	if got := ReadShellStops(ph.p.State); got != nil {
		t.Errorf("the Shell's stops read: %+v", got)
	}
	if _, ok, err := ShellStopped(ph.p, envOf(crashEnv), time.Date(2026, 11, 30, 9, 2, 0, 0, time.UTC)); ok || !errors.Is(err, statefile.ErrLocked) {
		t.Errorf("the Shell's stop: kept %v, %v", ok, err)
	}
	if err := MarkClean(ph.p); !errors.Is(err, statefile.ErrLocked) {
		t.Errorf("clean shutdown: %v", err)
	}
	if err := os.WriteFile(ph.p.BootID, []byte("b3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ph.p.Pstore, "dmesg-ramoops-0"), []byte(oopsDump), 0o444); err != nil {
		t.Fatal(err)
	}
	if _, err := Collect(ph.p, time.Now(), t.Logf); !errors.Is(err, statefile.ErrLocked) {
		t.Errorf("boot b3: %v", err)
	}
	if left := ph.pstoreLeft(); !slices.Equal(left, []string{"dmesg-ramoops-0"}) {
		t.Errorf("pstore: %q", left)
	}
	if after := files(t, crashes); !maps.Equal(after, before) {
		t.Errorf("written there:\nbefore %q\nafter  %q", before, after)
	}
}
