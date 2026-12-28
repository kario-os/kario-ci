package shell

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/hal"
	"github.com/kario-os/kario/hal/pm"
	"golang.org/x/sys/unix"
)

// The suspend-holder step plays a vendor's daemon on a kernel with user
// space wake locks (CONFIG_PM_WAKELOCKS: the Android common kernel's
// emulator, a vendor's kernel; 24-sku-framework.md §8.10.4): it reads the
// wake-up count, takes a wake lock and checks what hal/pm says of it on
// the running kernel. Nothing suspends: the count is only armed, and the
// lock held makes the kernel refuse it.

// holderWait bounds each wait for the wake-up count, which blocks while a
// wake-up source is active.
const holderWait = 10 * time.Second

// wakeKernel is what the step drives.
type wakeKernel interface {
	Count() (string, error)
	Arm(count string) error
	Lock(name string) error
	Unlock(name string) error
}

// holderKernel is the running kernel's (a test's instead).
var holderKernel = func() wakeKernel { return &sysWakeLocks{} }

// sysWakeLocks is hal/pm's handshake with /sys/power/wake_lock and
// wake_unlock.
type sysWakeLocks struct{ pm.System }

func (k *sysWakeLocks) Lock(name string) error {
	return hal.WriteAttr(filepath.Join(hal.SysRoot, "power", "wake_lock"), []byte(name))
}

func (k *sysWakeLocks) Unlock(name string) error {
	return hal.WriteAttr(filepath.Join(hal.SysRoot, "power", "wake_unlock"), []byte(name))
}

// wakeLocksOff says why this run cannot take a wake lock, "" when it can.
func wakeLocksOff() string {
	for _, f := range []string{"wake_lock", "wake_unlock"} {
		p := filepath.Join(hal.SysRoot, "power", f)
		if _, err := os.Stat(p); err != nil {
			return "the kernel has no user space wake locks (no /sys/power/" + f + ": CONFIG_PM_WAKELOCKS)"
		}
		if unix.Access(p, unix.W_OK) != nil {
			return fmt.Sprintf("this run (uid %d) may not write /sys/power/%s", os.Geteuid(), f)
		}
	}
	return ""
}

func holderNamed(hs []pm.Holder, name string) (pm.Holder, bool) {
	for _, h := range hs {
		if h.Name == name {
			return h, true
		}
	}
	return pm.Holder{}, false
}

func holdersText(hs []pm.Holder) string {
	if len(hs) == 0 {
		return "nothing the kernel names"
	}
	var out []string
	for _, h := range hs {
		out = append(out, h.String())
	}
	return strings.Join(out, ", ")
}

type countRead struct {
	count string
	err   error
}

func readCount(k wakeKernel) <-chan countRead {
	got := make(chan countRead, 1)
	go func() {
		c, err := k.Count()
		got <- countRead{c, err}
	}()
	return got
}

// suspendHolder: the wake lock name, a vendor's (foreign), taken after
// the count is read, is named among what holds the kernel up and by the
// kernel's refusal of the count; the count blocks while it is held and
// comes once it is released, which the step does at its end whatever
// happened. Under autosleep (a vendor's daemon's) it fails saying so.
func (r *Runner) suspendHolder(arg string) (err error) {
	name := strings.TrimSpace(arg)
	if name == "" || strings.ContainsAny(name, " \t") {
		return errors.New("usage: suspend-holder <wake lock name>")
	}
	if !pm.Foreign(name) {
		return fmt.Errorf("%s is a wake lock of Kario's own; the step plays a vendor's", name)
	}
	say := func(f string, a ...any) { fmt.Fprintf(r.Out, "PHONE-SUSPEND-HOLDER: "+f+"\n", a...) }
	k := holderKernel()
	var count string
	select {
	case c := <-readCount(k):
		if c.err != nil {
			return fmt.Errorf("reading the wake-up count: %w", c.err)
		}
		count = c.count
	case <-time.After(holderWait):
		return fmt.Errorf("the wake-up count did not come in %s, before %s was taken: held by %s", holderWait, name, holdersText(pm.Holders()))
	}
	if err := k.Lock(name); err != nil {
		return fmt.Errorf("taking the wake lock %s: %w", name, err)
	}
	held := true
	defer func() {
		if held {
			if uerr := k.Unlock(name); uerr != nil && err == nil {
				err = fmt.Errorf("releasing the wake lock %s: %w", name, uerr)
			}
		}
	}()
	h, ok := holderNamed(pm.Holders(), name)
	if !ok || !h.WakeLock || !h.Foreign {
		return fmt.Errorf("taken, the wake lock %s is not named a foreign one among what holds the kernel up: %s", name, holdersText(pm.Holders()))
	}
	say("held: %s", h)
	aerr := k.Arm(count)
	var ab *pm.Aborted
	if errors.Is(aerr, pm.ErrAutosleep) {
		return fmt.Errorf("the count written back with %s held: %w", name, aerr)
	}
	if !errors.As(aerr, &ab) {
		return fmt.Errorf("the count read before %s was taken, written back with it held: %v, want it refused", name, aerr)
	}
	if h, ok := holderNamed(ab.Holders, name); !ok || !h.WakeLock || !h.Foreign {
		return fmt.Errorf("the count refused names %q, not the foreign wake lock %s", aerr, name)
	}
	say("armed: %v", aerr)
	blocked := readCount(k)
	select {
	case c := <-blocked:
		return fmt.Errorf("the wake-up count came (%q, %v) with %s held", c.count, c.err, name)
	case <-time.After(time.Second):
	}
	held = false
	if err := k.Unlock(name); err != nil {
		return fmt.Errorf("releasing the wake lock %s: %w", name, err)
	}
	select {
	case c := <-blocked:
		if c.err != nil {
			return fmt.Errorf("the wake-up count after %s was released: %w", name, c.err)
		}
		say("released: the wake-up count came (%s, was %s)", c.count, count)
	case <-time.After(holderWait):
		return fmt.Errorf("the wake-up count did not come in %s after %s was released: held by %s", holderWait, name, holdersText(pm.Holders()))
	}
	if _, ok := holderNamed(pm.Holders(), name); ok {
		return fmt.Errorf("released, the wake lock %s still holds the kernel up", name)
	}
	return nil
}
