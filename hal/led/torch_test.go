package led

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// The torch is the LED class brightness at max_brightness; the flash
// files (the strobe, its current and timeout) stay as they were.
func TestTorchLightsInTorchModeOnly(t *testing.T) {
	flash := map[string]string{"flash_strobe": "0", "flash_brightness": "1500000", "flash_timeout": "1280000"}
	files := map[string]string{"max_brightness": "255", "brightness": "0", "trigger": "none [timer]"}
	for f, v := range flash {
		files[f] = v
	}
	d := fakeLED(t, "white:flash", files)
	torch := OpenTorch(Config{Name: "white:flash"})
	if torch.On() {
		t.Fatal("on before it was lit")
	}
	if err := torch.Set(true); err != nil {
		t.Fatal(err)
	}
	if read(t, d, "brightness") != "255" || read(t, d, "trigger") != "none" {
		t.Errorf("lit: brightness %s, trigger %s", read(t, d, "brightness"), read(t, d, "trigger"))
	}
	if !torch.On() {
		t.Error("not on once lit")
	}
	if err := torch.Set(false); err != nil {
		t.Fatal(err)
	}
	if read(t, d, "brightness") != "0" || torch.On() {
		t.Errorf("out: brightness %s, on %v", read(t, d, "brightness"), torch.On())
	}
	for f, v := range flash {
		if got := read(t, d, f); got != v {
			t.Errorf("%s = %s, want %s untouched", f, got, v)
		}
	}
}

// A camera that takes the LED puts it out (the torch reads off) and its
// sysfs then refuses writes with EBUSY, which the torch names.
func TestTorchTakenByTheCamera(t *testing.T) {
	d := fakeLED(t, "white:flash", map[string]string{"max_brightness": "255", "brightness": "0", "trigger": "[none]"})
	torch := OpenTorch(Config{Name: "white:flash"})
	if err := torch.Set(true); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(d, "brightness"), []byte("0\n"), 0o644)
	if torch.On() {
		t.Error("on after the camera put it out")
	}
	busy := &os.PathError{Op: "write", Path: filepath.Join(d, "brightness"), Err: syscall.EBUSY}
	if err := torch.taken(busy); !errors.Is(err, ErrTaken) {
		t.Errorf("EBUSY: %v, want ErrTaken", err)
	}
	other := &os.PathError{Op: "write", Path: filepath.Join(d, "brightness"), Err: syscall.EIO}
	if err := torch.taken(other); errors.Is(err, ErrTaken) {
		t.Errorf("EIO: %v, taken for the camera's", err)
	}
	if err := OpenTorch(Config{Name: "yellow:flash"}).Set(true); err == nil || errors.Is(err, ErrTaken) {
		t.Errorf("a missing LED: %v", err)
	}
}

func TestSimTorchTaken(t *testing.T) {
	s := NewSimTorch("sim")
	if err := s.Set(true); err != nil || !s.On() {
		t.Fatalf("Set(true): %v, on %v", err, s.On())
	}
	s.Take(true)
	if s.On() {
		t.Error("on with the camera holding it")
	}
	if err := s.Set(true); !errors.Is(err, ErrTaken) {
		t.Errorf("Set while held: %v", err)
	}
	s.Take(false)
	if err := s.Set(true); err != nil || !s.On() {
		t.Errorf("after the camera: %v, on %v", err, s.On())
	}
}
