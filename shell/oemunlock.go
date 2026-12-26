package shell

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/ui"
)

// "Allow OEM unlocking" (43-phone-partitions.md §8.2,
// 31-lock-and-biometrics.md §11.4) in Settings › Developer options: the bit
// in frp that the bootloader reads before `fastboot flashing unlock`. The
// privileged phone-oemunlock reads and writes it; the Shell runs it off the
// loop. The switch is there only where the program found an frp partition.
// Turning it on takes the lock-screen PIN and the system's confirmation, and
// is refused while the anti-theft lock is on (a bootloader that may be
// unlocked lets whoever holds the phone flash the lock away) and in minor
// mode. It goes off when the anti-theft lock comes on, with developer mode,
// and at every factory reset the Shell makes.

// oemUnlockProgram is the helper among the system's programs.
const oemUnlockProgram = "phone-oemunlock"

// oemUnlockNoFrp is its exit status without an frp partition
// (oemunlockcmd.NoFrp).
const oemUnlockNoFrp = 3

// oemUnlockWait bounds one run of the helper.
const oemUnlockWait = 10 * time.Second

type oemUnlock struct {
	// prog is the helper; "" where it is not run (a developer machine).
	prog string
	// read: the helper answered once; there: it found frp; allowed: what
	// it read back last.
	read, there, allowed bool
	busy                 bool
	// err is the last run's failure, in the helper's words.
	err string
	// next runs once the run under way ended.
	next []func()
}

var errNoOEMUnlock = errors.New("this phone has no OEM unlocking switch")

// startOEMUnlock finds the helper on a phone, and reads the bit where
// developer mode, which shows the switch, is on.
func (c *Core) startOEMUnlock() {
	if c.cfg.SKU.ID == "" || c.cfg.AppBinDir == "" {
		return
	}
	c.oem.prog = filepath.Join(filepath.Dir(c.devProgram()), oemUnlockProgram)
	if c.settings.DeveloperMode {
		c.oemRun("", nil)
	}
}

// oemRun runs the helper with arg ("" reads, on, off) off the loop, after
// the run under way; then gets the outcome on the loop.
func (c *Core) oemRun(arg string, then func(error)) {
	o := &c.oem
	if o.prog == "" {
		if then != nil {
			then(errNoOEMUnlock)
		}
		return
	}
	if o.busy {
		o.next = append(o.next, func() { c.oemRun(arg, then) })
		return
	}
	o.busy = true
	prog := o.prog
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), oemUnlockWait)
		defer cancel()
		var args []string
		if arg != "" {
			args = []string{arg}
		}
		out, err := exec.CommandContext(ctx, prog, args...).CombinedOutput()
		c.Post(func() { c.oemDone(arg, string(out), err, then) })
	}()
}

func (c *Core) oemDone(arg, out string, err error, then func(error)) {
	o := &c.oem
	o.busy, o.read = false, true
	said := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(out), oemUnlockProgram+": "))
	var exit *exec.ExitError
	switch {
	case err == nil && (said == "allowed" || said == "not allowed"):
		o.there, o.allowed, o.err = true, said == "allowed", ""
	case errors.As(err, &exit) && exit.ExitCode() == oemUnlockNoFrp:
		o.there, o.allowed, o.err = false, false, ""
		err = errNoOEMUnlock
	default:
		if said == "" {
			said = fmt.Sprint(err)
		}
		err = errors.New(said)
		o.err = said
	}
	switch {
	case err != nil && !errors.Is(err, errNoOEMUnlock):
		c.log.Printf("OEM unlocking %s: %v", cmp.Or(arg, "read"), err)
	case err == nil && arg != "":
		c.log.Printf("OEM unlocking %s: allowed %v", arg, o.allowed)
	}
	if then != nil {
		then(err)
	}
	if len(o.next) > 0 {
		f := o.next[0]
		o.next = o.next[1:]
		f()
	}
}

// oemOff turns OEM unlocking off for why (the log says it), where it may
// be on.
func (c *Core) oemOff(why string) {
	o := &c.oem
	if o.prog == "" || o.read && !o.busy && (!o.there || !o.allowed) {
		return
	}
	c.oemRun("off", func(err error) {
		if err == nil {
			c.log.Printf("OEM unlocking no longer allowed: %s", why)
		}
	})
}

// oemSetting is settings.set oem_unlock; false for another key.
func (c *Core) oemSetting(args ui.SettingArgs, done func(error)) bool {
	if args.Key != ui.SettingOEMUnlock {
		return false
	}
	o := &c.oem
	on := args.Value != 0
	switch {
	case !o.there:
		done(errNoOEMUnlock)
	case !on:
		c.oemRun("off", done)
	case o.allowed:
		done(nil)
	case !c.settings.DeveloperMode:
		done(errDevOptions)
	case c.minorOn():
		done(errors.New(tr.T("Not in minor mode")))
	case c.theft.rec != nil:
		done(errors.New(tr.T("Not while the anti-theft lock is on: sign out of the Kario account first")))
	case c.lock.pin:
		c.askLockPIN("oemunlock", 0, func(_ string, err error) {
			if err != nil {
				done(err)
				return
			}
			c.confirmOEMUnlock(done)
		})
	default:
		c.confirmOEMUnlock(done)
	}
	return true
}

// confirmOEMUnlock is the system's own confirmation, which keys from a
// computer cannot answer.
func (c *Core) confirmOEMUnlock(done func(error)) {
	c.pushOverlay(&confirmOverlay{trust: true, yes: tr.T("Allow"),
		text: tr.T("Allow OEM unlocking?") + "\n" + tr.T("Whoever holds the phone can then unlock its bootloader (fastboot flashing unlock), which erases the phone, and start a system not signed for it. Signing in to a Kario account turns this off again: the anti-theft lock comes on."),
		onYes: func() {
			// The anti-theft lock may have come on while the screen was up.
			if c.theft.rec != nil {
				done(errors.New(tr.T("Not while the anti-theft lock is on: sign out of the Kario account first")))
				return
			}
			c.oemRun("on", done)
		},
		onNo: func() { done(errors.New(ui.ErrCancelled)) }})
}

// oemView is settings.get's developer "oem_unlock"; nil without the switch.
func (c *Core) oemView() map[string]any {
	o := &c.oem
	if !o.there {
		return nil
	}
	return map[string]any{"allowed": o.allowed, "error": o.err, "theft": c.theft.rec != nil, "minor": c.minorOn()}
}

// oemForReset turns OEM unlocking off with a factory reset (off the loop:
// the reset's last seconds), so the erased phone starts with the switch as
// a new one has it.
func (c *Core) oemForReset() []func(context.Context) {
	prog := c.oem.prog
	if prog == "" {
		return nil
	}
	return []func(context.Context){func(ctx context.Context) {
		out, err := exec.CommandContext(ctx, prog, "off").CombinedOutput()
		var exit *exec.ExitError
		if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == oemUnlockNoFrp) {
			c.Post(func() {
				c.log.Printf("factory reset: OEM unlocking could not be turned off: %v: %s", err, strings.TrimSpace(string(out)))
			})
		}
	}}
}
