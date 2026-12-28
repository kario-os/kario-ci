package led

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// TorchMax is the longest the torch stays lit: a flash LED at torch
// current drains the battery and heats the LED and the phone's back.
const TorchMax = 10 * time.Minute

// Torch is a camera's flash LED lit as a torch: its LED class brightness,
// which flash drivers (leds-qcom-flash) light in torch mode, at the torch
// current of the device tree's led-max-microamp scaled by brightness over
// max_brightness. Never the flash class's strobe (flash_strobe), the pulse
// at flash current a camera fires for a photo.
type Torch interface {
	Name() string
	// Set lights the torch or puts it out.
	Set(on bool) error
	// On is whether the LED is lit, read back.
	On() bool
}

// ErrTaken: the LED class refuses the torch while a camera holds the LED.
// A camera that opens its V4L2 flash sub-device (v4l2-flash-led-class)
// disables the LED's sysfs, whose writes then fail with EBUSY, and puts
// the LED in the mode of its controls, off unless it asks for its own
// torch; the sysfs comes back when it closes the sub-device.
var ErrTaken = errors.New("held by the camera's flash")

// SysfsTorch is a torch of the LED class.
type SysfsTorch struct {
	led *Sysfs
}

// OpenTorch is the LED named in cfg; as with Open, it need not exist yet.
func OpenTorch(cfg Config) *SysfsTorch { return &SysfsTorch{led: Open(cfg)} }

func (t *SysfsTorch) Name() string { return t.led.cfg.Name }

// Set writes brightness alone, max_brightness to light it: no timer
// trigger, no flash file.
func (t *SysfsTorch) Set(on bool) error {
	l := t.led
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, err := os.Stat(l.dir()); err != nil {
		return fmt.Errorf("torch %s: %w", l.cfg.Name, err)
	}
	if !on {
		return t.taken(l.write("brightness", "0"))
	}
	if err := l.write("trigger", "none"); err != nil {
		return t.taken(err)
	}
	top, _ := strconv.Atoi(l.read("max_brightness"))
	return t.taken(l.write("brightness", strconv.Itoa(max(top, 1))))
}

func (t *SysfsTorch) taken(err error) error {
	if errors.Is(err, syscall.EBUSY) {
		return fmt.Errorf("torch %s: %w", t.Name(), ErrTaken)
	}
	return err
}

func (t *SysfsTorch) On() bool {
	l := t.led
	l.mu.Lock()
	defer l.mu.Unlock()
	b, _ := strconv.Atoi(l.read("brightness"))
	return b > 0
}

// SimTorch is a torch in memory; Take stands for a camera taking its LED.
type SimTorch struct {
	name      string
	mu        sync.Mutex
	on, taken bool
}

func NewSimTorch(name string) *SimTorch { return &SimTorch{name: name} }

func (s *SimTorch) Name() string { return s.name }

func (s *SimTorch) Set(on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.taken {
		return fmt.Errorf("torch %s: %w", s.name, ErrTaken)
	}
	s.on = on
	return nil
}

func (s *SimTorch) On() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.on
}

// Take: a camera takes the LED (on), which puts it out, or lets it go.
func (s *SimTorch) Take(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.taken = on
	if on {
		s.on = false
	}
}
