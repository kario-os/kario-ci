package shell

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kario-os/kario/hal"
	"github.com/kario-os/kario/hal/led"
)

// The torch: the camera's flash LED lit in torch mode (hal/led's Torch),
// the board's [leds] torch. On the standby screen, locked or not, the 0
// key held lights it or puts it out: the 9-key pad's 0, a keyboard's
// Alt+0, a full keyboard's key whose Fn character is 0 (the press it
// typed taken back, torchUnpress); so does the power menu's entry 5. With
// the screen off the first press only lights the screen, as any key's. The
// status bar marks it while lit and the standby screen's hint says how to
// put it out. It goes out by itself after led.TorchMax, at a low battery
// off external power (batteryLowAt), with the phone hot (thermalHot), and
// when a camera takes the LED for its flash, and does not light in those
// states. The camera wins: the kernel's V4L2 flash class gives the LED to
// the camera that opens it, puts it out and refuses the LED class's
// writes until it closes it (led.ErrTaken); a photo matters more than a
// torch lit again with one key. The phone stays awake while it is lit
// (nextSleep), so its time limit holds. A Shell that starts puts it out:
// one left lit by a Shell that ended has no time limit.

// torchMark is the text status bar's mark while the torch is lit.
const torchMark = "🔦"

type torchState struct {
	dev led.Torch
	// uled stands in for the LED where the board has none (the emulator);
	// uledLit: the last brightness the kernel set on it is above 0.
	uled    *led.User
	uledLit atomic.Bool
	on      bool
	// litAt (time.Now, monotonic) and litSkew, the clock's skew then: the
	// time limit counts a selftest's timeshift, not the clock set.
	litAt   time.Time
	litSkew time.Duration
}

// torchShortcut is the 0 key held on the lock screen; the hint names it
// while the torch is lit.
var torchShortcut = lockShortcut{Key: "0", Long: true, Label: "torch off",
	Has:  func(c *Core) bool { return c.torch.dev != nil },
	Hint: func(c *Core) bool { return c.torch.on },
	Run:  (*Core).toggleTorch}

func init() { lockShortcuts = append(lockShortcuts, torchShortcut) }

// setupTorch opens the board's torch: a userspace LED of its name where
// the kernel has none (the emulator), the developer machine's in memory.
func (c *Core) setupTorch(sku SKU) {
	t := &c.torch
	name := sku.LEDs.Torch.Name
	switch {
	case name != "":
		if _, err := os.Stat(filepath.Join(hal.SysRoot, "class", "leds", name)); err != nil {
			u, err := led.NewUser(name, 255)
			switch {
			case errors.Is(err, led.ErrNoUleds):
				c.log.Printf("torch %s: not in this kernel", name)
				return
			case err != nil:
				c.log.Printf("torch %s: %v", name, err)
				return
			}
			t.uled = u
			go t.watch(u.Changes)
			c.log.Printf("torch %s: a userspace LED (no LED on this machine)", name)
		}
		t.dev = led.OpenTorch(sku.LEDs.Torch)
	case sku.ID == "":
		t.dev = led.NewSimTorch("sim")
	default:
		return
	}
	if err := t.dev.Set(false); err != nil {
		c.log.Printf("torch %s: %v", t.dev.Name(), err)
	}
}

func (t *torchState) watch(changes <-chan led.Change) {
	for ch := range changes {
		t.uledLit.Store(ch.Brightness > 0)
	}
}

// torchKey: the 0 key held on the standby screen, before longFn would
// take it for a field's Fn character. Locked, it goes to the lock screen,
// whose shortcut lights the torch (a computer's key is refused there).
func (c *Core) torchKey(k Key) bool {
	if c.torch.dev == nil || !k.Long || k.Name != KeyRunes || string(c.fnRunes(k.Runes)) != "0" || c.anyCall() {
		return false
	}
	if k.Retype {
		c.torchUnpress(k)
	}
	if !c.onStandby() {
		return false
	}
	if c.keylock {
		c.lockedKey(k)
	} else {
		c.toggleTorch()
	}
	return true
}

// torchUnpress takes back what a full keyboard's 0 key did at its press
// on the standby screen (its letter, Retype): the search it opened, the
// PIN pad it opened with 0, the 0 it added to an emergency number.
func (c *Core) torchUnpress(k Key) {
	switch o := c.topOverlay().(type) {
	case *menuOverlay:
		if o.palette && o.dial != nil && o.query == string(k.Runes) {
			c.popOverlay(o)
		}
	case *lockPadOverlay:
		if !o.emergency && o.digits == "0" {
			o.digits = ""
			c.popOverlay(o)
		}
	case nil:
		if c.keylock {
			c.emergency = strings.TrimSuffix(c.emergency, "0")
		}
	}
}

// toggleTorch lights the torch or puts it out, as the user asked.
func (c *Core) toggleTorch() {
	t := &c.torch
	if t.on {
		c.torchOut("put out")
		c.showToast(tr.T("Torch off"))
		return
	}
	if why := c.torchRefused(); why != "" {
		c.log.Printf("torch: not lit: %s", why)
		c.showToast(why)
		return
	}
	if err := t.dev.Set(true); err != nil {
		c.log.Printf("torch %s: %v", t.dev.Name(), err)
		if errors.Is(err, led.ErrTaken) {
			c.showToast(tr.T("The camera is using the flash"))
		} else {
			c.showToast(tr.T("The torch did not light"))
		}
		return
	}
	t.on, t.litAt, t.litSkew = true, time.Now(), c.clockSkew
	c.log.Printf("torch: on")
	c.showToast(tr.T("Torch on"))
}

// torchRefused is why the torch does not light now, "" when it may. A
// charger plugged in since the housekeeping's last read counts at once.
func (c *Core) torchRefused() string {
	p := c.power()
	switch {
	case c.torchBatteryLow() && !(p.Charging && !c.saver.weak):
		return tr.T("Battery too low for the torch")
	case c.thermalHot():
		return tr.T("Phone is hot: no torch for now")
	}
	return ""
}

// torchBatteryLow: off external power at batteryLowAt or under, as the
// housekeeping last read it (checkBattery).
func (c *Core) torchBatteryLow() bool {
	l := c.battery.level
	return l > 0 && l <= batteryLowAt
}

func (c *Core) torchLitFor() time.Duration {
	return time.Since(c.torch.litAt) + c.clockSkew - c.torch.litSkew
}

// torchOut puts the torch out, the log saying why.
func (c *Core) torchOut(why string) {
	t := &c.torch
	if !t.on {
		return
	}
	t.on = false
	if err := t.dev.Set(false); err != nil && !errors.Is(err, led.ErrTaken) {
		c.log.Printf("torch %s: %v", t.dev.Name(), err)
	}
	c.log.Printf("torch: off (%s) after %s", why, c.torchLitFor().Round(time.Second))
}

// torchCheck runs with the housekeeping and at a new thermal level: the
// torch lit goes out at its time limit, a low battery, the heat, or a
// camera that took its LED, and says why.
func (c *Core) torchCheck() {
	t := &c.torch
	if !t.on {
		return
	}
	switch {
	case c.torchLitFor() >= led.TorchMax:
		c.torchOut("time limit")
		c.holdToast(tr.T("Torch off after %d minutes", int(led.TorchMax/time.Minute)))
	case c.torchBatteryLow():
		c.torchOut("battery low")
		c.holdToast(tr.T("Torch off: battery low"))
	case c.thermalHot():
		c.torchOut("phone hot")
		c.holdToast(tr.T("Torch off: the phone is hot"))
	case !t.dev.On():
		t.on = false
		c.log.Printf("torch: out by itself (the camera took its LED) after %s", c.torchLitFor().Round(time.Second))
		c.holdToast(tr.T("Torch off: the camera is using the flash"))
	}
}

// torchEntry is the power menu's entry, where the phone has a torch.
func (c *Core) torchEntry() (menuEntry, bool) {
	if c.torch.dev == nil {
		return menuEntry{}, false
	}
	label := tr.T("Turn torch on")
	if c.torch.on {
		label = tr.T("Turn torch off")
	}
	return menuEntry{label: label, key: "5", run: c.toggleTorch}, true
}

// TorchLit is whether the torch's LED is lit: the userspace LED's last
// brightness (the emulator), else the LED read back; false without one.
func (c *Core) TorchLit() bool {
	t := &c.torch
	switch {
	case t.uled != nil:
		return t.uledLit.Load()
	case t.dev != nil:
		return t.dev.On()
	}
	return false
}

// HasTorch: the phone has a torch.
func (c *Core) HasTorch() bool { return c.torch.dev != nil }
