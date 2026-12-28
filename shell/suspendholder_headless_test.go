package shell

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/kario-os/kario/hal/pm"
)

// fakeWakeKernel keeps user space wake locks as the kernel does (as
// android12-5.10 did on the GKI emulator, 24-sku-framework.md §8.10.7):
// the wake-up count waits while one is held, a release counts a wake-up
// event, a count written back while one is held or after an event is
// refused, and the locks and their wake-up source show in the sysfs tree
// at root, the source's active time growing while it is held. ignore
// makes it a kernel that takes the count back anyway; autosleep one whose
// autosleep a vendor's daemon turned on.
type fakeWakeKernel struct {
	root      string
	mu        sync.Mutex
	freed     *sync.Cond
	locks     []string
	events    int
	ignore    bool
	autosleep bool
	unlocked  []string
}

func newFakeWakeKernel(t *testing.T, root string) *fakeWakeKernel {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, "power"), 0o755); err != nil {
		t.Fatal(err)
	}
	k := &fakeWakeKernel{root: root, events: 1}
	k.freed = sync.NewCond(&k.mu)
	return k
}

func (k *fakeWakeKernel) Count() (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for len(k.locks) > 0 {
		k.freed.Wait()
	}
	return strconv.Itoa(k.events), nil
}

func (k *fakeWakeKernel) Arm(count string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	switch {
	case k.autosleep:
		return fmt.Errorf("%w (mem), turned on outside Kario: %w", pm.ErrAutosleep,
			&os.PathError{Op: "write", Path: "/sys/power/wakeup_count", Err: syscall.EBUSY})
	case k.ignore:
		return nil
	case len(k.locks) > 0 || count != strconv.Itoa(k.events):
		for _, l := range k.locks {
			if err := k.show(l, "9"); err != nil {
				return err
			}
		}
		return &pm.Aborted{Holders: pm.Holders()}
	}
	return nil
}

func (k *fakeWakeKernel) Lock(name string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.locks = append(k.locks, name)
	return k.show(name, "5")
}

func (k *fakeWakeKernel) Unlock(name string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.unlocked = append(k.unlocked, name)
	k.locks = slices.DeleteFunc(k.locks, func(l string) bool { return l == name })
	k.events++
	k.freed.Broadcast()
	return k.show(name, "0")
}

func (k *fakeWakeKernel) show(name, activeMs string) error {
	src := filepath.Join(k.root, "class", "wakeup", "wakeup9")
	if err := os.MkdirAll(src, 0o755); err != nil {
		return err
	}
	for f, v := range map[string]string{"name": name, "active_count": "1", "active_time_ms": activeMs} {
		if err := os.WriteFile(filepath.Join(src, f), []byte(v+"\n"), 0o644); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(k.root, "power", "wake_lock"), []byte(strings.Join(k.locks, " ")+"\n"), 0o644)
}

// The suspend-holder step on a kernel that keeps wake locks as Linux's
// CONFIG_PM_WAKELOCKS does: the lock taken is named, foreign, by hal/pm and
// by the refused count; on a kernel that takes the count back with it
// held the step fails, and releases the lock either way.
func TestSuspendHolderStep(t *testing.T) {
	if !alone(t) {
		return
	}
	root := sysTree(t)
	if off := wakeLocksOff(); !strings.Contains(off, "no /sys/power/wake_lock: CONFIG_PM_WAKELOCKS") {
		t.Errorf("a kernel without wake locks: %q", off)
	}
	k := newFakeWakeKernel(t, root)
	for _, f := range []string{"wake_lock", "wake_unlock"} {
		if err := os.WriteFile(filepath.Join(root, "power", f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if off := wakeLocksOff(); off != "" {
		t.Errorf("a kernel with wake locks this run may write: %q", off)
	}
	holderKernel = func() wakeKernel { return k }
	t.Cleanup(func() { holderKernel = func() wakeKernel { return &sysWakeLocks{} } })
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	if err := r.step("suspend-holder", "vendor_hold"); err != nil {
		t.Fatalf("suspend-holder vendor_hold: %v\n%s", err, out.String())
	}
	want := "PHONE-SUSPEND-HOLDER: held: wake lock vendor_hold (foreign; active 5ms, 1 activation)\n" +
		"PHONE-SUSPEND-HOLDER: armed: suspend aborted by a wake-up event; held by wake lock vendor_hold (foreign; active 9ms, 1 activation)\n" +
		"PHONE-SUSPEND-HOLDER: released: the wake-up count came (2, was 1)\n"
	if out.String() != want {
		t.Errorf("suspend-holder printed\n%s\nwant\n%s", out.String(), want)
	}

	k = newFakeWakeKernel(t, root)
	k.ignore = true
	err := r.step("suspend-holder", "vendor_hold")
	if err == nil || !strings.Contains(err.Error(), "written back with it held: <nil>, want it refused") {
		t.Errorf("a kernel that takes the count back with the lock held: %v", err)
	}
	if !slices.Equal(k.unlocked, []string{"vendor_hold"}) || len(pm.Holders()) != 0 {
		t.Errorf("the step failed and left released %q, held %v", k.unlocked, pm.Holders())
	}

	k = newFakeWakeKernel(t, root)
	k.autosleep = true
	err = r.step("suspend-holder", "vendor_hold")
	if !errors.Is(err, pm.ErrAutosleep) || !strings.Contains(err.Error(), "the count written back with vendor_hold held: the kernel's autosleep is on (mem)") {
		t.Errorf("a kernel whose autosleep is on: %v", err)
	}
	if !slices.Equal(k.unlocked, []string{"vendor_hold"}) || len(pm.Holders()) != 0 {
		t.Errorf("under autosleep the step left released %q, held %v", k.unlocked, pm.Holders())
	}

	k = newFakeWakeKernel(t, root)
	for arg, msg := range map[string]string{"": "usage: suspend-holder", "phone-bringup": "a wake lock of Kario's own"} {
		if err := r.step("suspend-holder", arg); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("suspend-holder %q: %v, want %q", arg, err, msg)
		}
	}
	if len(k.unlocked) != 0 {
		t.Errorf("a refused step released %q", k.unlocked)
	}
}
