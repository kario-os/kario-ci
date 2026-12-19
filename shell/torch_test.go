package shell

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kario-os/kario/hal"
	"github.com/kario-os/kario/hal/led"
)

// torchLockCore is lockCore with a simulated torch and its shortcut alone.
func torchLockCore(t *testing.T) (*Core, *led.SimTorch) {
	c, _ := lockCore(t)
	lockShortcuts = []lockShortcut{torchShortcut}
	sim := led.NewSimTorch("test")
	c.torch.dev = sim
	return c, sim
}

func toastIs(t *testing.T, c *Core, want string) {
	t.Helper()
	if c.toast == nil || c.toast.body != want {
		t.Errorf("toast %+v, want %q", c.toast, want)
	}
}

// On the standby screen the 0 key held lights the torch and puts it out;
// while lit the status bar marks it and the hint says how to put it out.
// A short 0, or a held 0 over a menu, leaves it as it is.
func TestTorchHeldZeroOnStandby(t *testing.T) {
	c := snapCore(t)
	c.GoHome()
	if !c.HasTorch() {
		t.Fatal("no simulated torch on the developer machine")
	}
	hint := c.idleHint()
	c.Key(LongRunes("0"))
	if !c.torch.on || !c.TorchLit() {
		t.Fatalf("held 0: on %v, lit %v", c.torch.on, c.TorchLit())
	}
	toastIs(t, c, tr.T("Torch on"))
	if !c.frameStatus().Torch || !strings.Contains(c.statusMarks(stays), torchMark) {
		t.Errorf("status: frame %v, marks %q", c.frameStatus().Torch, c.statusMarks(stays))
	}
	if got, want := c.idleHint(), tr.T("Hold %s: %s", "0", tr.T("torch off")); got != want {
		t.Errorf("hint %q, want %q", got, want)
	}
	c.Key(Runes("0"))
	c.GoHome()
	if !c.TorchLit() {
		t.Error("a short 0 put it out")
	}
	c.openPowerMenu()
	c.Key(LongRunes("0"))
	if !c.TorchLit() {
		t.Error("a held 0 over the power menu put it out")
	}
	c.Key(Named(KeyEsc))
	if len(c.overlays) != 0 {
		t.Fatalf("power menu still open: %d overlays", len(c.overlays))
	}
	c.Key(LongRunes("0"))
	if c.torch.on || c.TorchLit() {
		t.Fatalf("held again: on %v, lit %v", c.torch.on, c.TorchLit())
	}
	toastIs(t, c, tr.T("Torch off"))
	if c.frameStatus().Torch || strings.Contains(c.statusMarks(stays), torchMark) || c.idleHint() != hint {
		t.Errorf("out: frame %v, marks %q, hint %q", c.frameStatus().Torch, c.statusMarks(stays), c.idleHint())
	}
}

// Locked, the 0 key held lights the torch and puts it out without
// unlocking, on the keypad lock and the PIN's; the hint names it only
// while lit, and a computer's key is refused.
func TestTorchOnTheLockScreen(t *testing.T) {
	for _, pin := range []bool{false, true} {
		c, _ := torchLockCore(t)
		c.lock.pin = pin
		c.lockNow("test")
		hint := c.lockHint()
		c.Key(Key{Name: KeyRunes, Runes: []rune("0"), Long: true, Injected: true})
		if c.torch.on {
			t.Fatalf("pin %v: a computer's key lit it", pin)
		}
		c.Key(LongRunes("0"))
		if !c.torch.on || !c.locked() || len(c.overlays) != 0 {
			t.Fatalf("pin %v: on %v, locked %v, overlays %d", pin, c.torch.on, c.locked(), len(c.overlays))
		}
		if want := tr.T("Hold %s: %s", "0", tr.T("torch off")); !strings.Contains(c.lockHint(), want) {
			t.Errorf("pin %v: hint %q lacks %q", pin, c.lockHint(), want)
		}
		c.Key(LongRunes("0"))
		if c.torch.on || !c.locked() {
			t.Fatalf("pin %v: held again: on %v, locked %v", pin, c.torch.on, c.locked())
		}
		if got := c.lockHint(); got != hint {
			t.Errorf("pin %v: hint out %q, want %q", pin, got, hint)
		}
	}
	c, _ := torchLockCore(t)
	c.torch.dev = nil
	c.lock.pin = true
	c.lockNow("test")
	c.Key(LongRunes("0"))
	if pad, ok := overlayOf[*lockPadOverlay](c); !ok || pad.digits != "0" {
		t.Errorf("without a torch the held 0 is the PIN's: %+v", pad)
	}
}

// A full keyboard's 0 key (qwerty-v1's full stop) typed its letter at the
// press; held, its long press takes that back and lights the torch: the
// standby screen's search closed, the PIN pad closed, the emergency
// number's 0 dropped.
func TestTorchFullKeyboardHeldKey(t *testing.T) {
	held := Key{Name: KeyRunes, Runes: []rune("."), Long: true, Retype: true}
	c := snapCore(t)
	c.SetFnLayer(testFnLayer)
	c.GoHome()
	c.Key(Runes("."))
	if m, ok := overlayOf[*menuOverlay](c); !ok || !m.palette {
		t.Fatalf("the press opened no search: %+v", c.overlays)
	}
	c.Key(held)
	if !c.torch.on || len(c.overlays) != 0 {
		t.Fatalf("standby: on %v, overlays %d", c.torch.on, len(c.overlays))
	}
	c.toggleTorch()
	for _, pin := range []bool{false, true} {
		c, _ := torchLockCore(t)
		c.SetFnLayer(testFnLayer)
		c.lock.pin = pin
		c.lockNow("test")
		c.Key(Runes("."))
		c.Key(held)
		if !c.torch.on || len(c.overlays) != 0 || c.emergency != "" || !c.locked() {
			t.Errorf("pin %v: on %v, overlays %d, emergency %q, locked %v", pin, c.torch.on, len(c.overlays), c.emergency, c.locked())
		}
	}
}

// The power menu's entry 5 lights the torch and puts it out; a phone
// without one has no entry.
func TestTorchPowerMenu(t *testing.T) {
	c := snapCore(t)
	c.GoHome()
	entry := func() string {
		t.Helper()
		c.openPowerMenu()
		m, ok := overlayOf[*menuOverlay](c)
		if !ok {
			t.Fatal("no power menu")
		}
		last := m.entries[len(m.entries)-1]
		if last.key != "5" {
			return ""
		}
		return last.label
	}
	if got := entry(); got != tr.T("Turn torch on") {
		t.Fatalf("entry %q", got)
	}
	c.Key(Runes("5"))
	if !c.torch.on {
		t.Fatal("5 did not light it")
	}
	if got := entry(); got != tr.T("Turn torch off") {
		t.Fatalf("lit, entry %q", got)
	}
	c.Key(Runes("5"))
	if c.torch.on {
		t.Fatal("5 did not put it out")
	}
	c.torch.dev = nil
	if got := entry(); got != "" {
		t.Errorf("without a torch: %q", got)
	}
}

// The torch goes out by itself, saying why: after led.TorchMax (a
// selftest's timeshift too), at a low battery off external power, with the
// phone hot, and when the camera takes its LED; it does not light in
// those states, and lights again once they are over.
func TestTorchGoesOutByItself(t *testing.T) {
	c := snapCore(t)
	c.GoHome()
	sim := c.torch.dev.(*led.SimTorch)
	logged := &bytes.Buffer{}
	c.log = log.New(logged, "", 0)
	on := func(why string) {
		t.Helper()
		c.toggleTorch()
		if !c.torch.on {
			t.Fatalf("%s: not lit", why)
		}
	}
	// The toast saying it went out is held for its time; the next comes
	// after it.
	held := func(want string) {
		t.Helper()
		toastIs(t, c, want)
		c.toast, c.toastNext = nil, ""
	}
	on("time")
	c.torchCheck()
	if !c.torch.on {
		t.Fatal("out at once")
	}
	c.SetClockSkew(led.TorchMax)
	c.torchCheck()
	if c.torch.on || sim.On() {
		t.Fatal("lit after the time limit")
	}
	held(tr.T("Torch off after %d minutes", 10))
	if !strings.Contains(logged.String(), "torch: off (time limit) after 10m0s") {
		t.Errorf("log:\n%s", logged)
	}
	c.SetClockSkew(-led.TorchMax)

	on("battery")
	c.SetPower(Power{Level: batteryLowAt})
	c.checkScreen()
	if c.torch.on || sim.On() {
		t.Fatal("lit at a low battery")
	}
	held(tr.T("Torch off: battery low"))
	c.toggleTorch()
	if c.torch.on {
		t.Fatal("lit at a low battery")
	}
	toastIs(t, c, tr.T("Battery too low for the torch"))
	c.SetPower(Power{Level: batteryLowAt, Charging: true, Plug: true})
	on("charger just plugged in")
	c.checkScreen()
	if !c.torch.on {
		t.Fatal("out on the charger")
	}
	c.toggleTorch()
	c.SetPower(Power{Level: 80})
	c.checkScreen()

	on("heat")
	c.thermalLevel(thermalHot)
	if c.torch.on || sim.On() {
		t.Fatal("lit with the phone hot")
	}
	held(tr.T("Torch off: the phone is hot"))
	c.toggleTorch()
	toastIs(t, c, tr.T("Phone is hot: no torch for now"))
	c.thermalLevel(thermalNormal)

	on("camera")
	sim.Take(true)
	c.torchCheck()
	if c.torch.on {
		t.Fatal("still lit to the Shell with the camera holding its LED")
	}
	held(tr.T("Torch off: the camera is using the flash"))
	c.toggleTorch()
	if c.torch.on {
		t.Fatal("lit with the camera holding its LED")
	}
	toastIs(t, c, tr.T("The camera is using the flash"))
	sim.Take(false)
	on("after the camera")
}

// The phone stays awake while the torch is lit, so that its time limit,
// the battery and the heat are looked at.
func TestTorchKeepsThePhoneAwake(t *testing.T) {
	c := snapCore(t)
	screenOffAWhile(c)
	c.toggleTorch()
	if _, why := c.nextSleep(); why != "torch on" {
		t.Fatalf("lit: %q", why)
	}
	c.toggleTorch()
	if _, why := c.nextSleep(); why == "torch on" {
		t.Fatal("out, still awake for it")
	}
}

// A Shell that starts puts out a torch left lit (one that ended had it
// lit: nothing times it any more).
func TestTorchOutAtStart(t *testing.T) {
	root := t.TempDir()
	hal.SysRoot = root
	t.Cleanup(func() { hal.SysRoot = "/sys" })
	d := filepath.Join(root, "class", "leds", "white:flash")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	for f, v := range map[string]string{"brightness": "255", "max_brightness": "255", "trigger": "[none]"} {
		os.WriteFile(filepath.Join(d, f), []byte(v), 0o644)
	}
	c, _ := lockCore(t)
	sku := SKU{ID: "test-bar"}
	sku.LEDs.Torch.Name = "white:flash"
	c.setupTorch(sku)
	if !c.HasTorch() || c.TorchLit() {
		t.Fatalf("has %v, lit %v", c.HasTorch(), c.TorchLit())
	}
	if b, _ := os.ReadFile(filepath.Join(d, "brightness")); strings.TrimSpace(string(b)) != "0" {
		t.Errorf("brightness %q", b)
	}
	c, _ = lockCore(t)
	c.setupTorch(SKU{ID: "test-bar"})
	if c.HasTorch() {
		t.Error("a torch on a board without one")
	}
}
