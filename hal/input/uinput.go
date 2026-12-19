package input

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unsafe"

	"github.com/kario-os/kario/hal"
)

// SwLid is the kernel's SW_LID: a lid (a flip's Hall switch), on when shut.
const SwLid = 0

const (
	evSw = 5
	// swMax is the kernel's SW_MAX: EVIOCGSW fills a bit for each switch
	// up to it.
	swMax = 0x10
)

// WithSwitch is the event device nodes of the devices called name that
// report the switch, in the order of their names: how a renderer finds a
// flip's lid (sku.json's lid, paint/src/lid.rs).
func WithSwitch(name string, code int) []string {
	caps, _ := filepath.Glob(filepath.Join(hal.SysRoot, "class", "input", "event*", "device", "capabilities", "sw"))
	var out []string
	for _, p := range caps {
		dev := filepath.Dir(filepath.Dir(p))
		raw, err := os.ReadFile(p)
		if err != nil || !hasBit(string(raw), code) {
			continue
		}
		if n, err := os.ReadFile(filepath.Join(dev, "name")); err != nil || strings.TrimSuffix(string(n), "\n") != name {
			continue
		}
		out = append(out, filepath.Join(DevRoot, "input", filepath.Base(filepath.Dir(dev))))
	}
	sort.Strings(out)
	return out
}

// SwitchOn is whether the kernel has the event device's switch on now
// (EVIOCGSW), as a reader opening the device sees it.
func SwitchOn(node string, code int) (bool, error) {
	if code < 0 || code > swMax {
		return false, errors.New("no such switch")
	}
	f, err := os.Open(node)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var bits [swMax/8 + 1]byte
	if err := ioctlPtr(f, ioc(iocRead, 'E', 0x1b, len(bits)), unsafe.Pointer(&bits[0])); err != nil {
		return false, err
	}
	return bits[code/8]&(1<<(code%8)) != 0, nil
}

// UinputPath is the kernel's uinput device, which makes input devices
// from user space; tests point it at a file of their own.
var UinputPath = "/dev/uinput"

// uinput's ioctls (linux/uinput.h).
var (
	uiDevCreate = ioc(iocNone, 'U', 1, 0)
	uiDevSetup  = ioc(iocWrite, 'U', 3, uinputSetupSize)
	uiSetEvBit  = ioc(iocWrite, 'U', 100, 4)
	uiSetSwBit  = ioc(iocWrite, 'U', 109, 4)
)

// struct uinput_setup: the device's struct input_id (bus, vendor, product,
// version, 16 bits each), its name and the force feedback effects it
// takes.
const (
	uinputNameSize  = 80
	uinputSetupSize = 8 + uinputNameSize + 4
	busVirtual      = 6
)

// A Switch is an input device made from user space (uinput) that reports
// one switch: an emulator's stand-in for a board's, the lid of a flip.
// The kernel removes it when it is closed.
type Switch struct {
	f    *os.File
	code int
}

// NewSwitch makes an input device called name that reports the switch,
// off; readers find it as a board's (WithSwitch).
func NewSwitch(name string, code int) (*Switch, error) {
	if name == "" || len(name) >= uinputNameSize || code < 0 || code > swMax {
		return nil, fmt.Errorf("uinput: no switch %d called %q", code, name)
	}
	f, err := os.OpenFile(UinputPath, os.O_WRONLY, 0)
	if err != nil {
		return nil, err
	}
	var setup [uinputSetupSize]byte
	binary.NativeEndian.PutUint16(setup[0:], busVirtual)
	copy(setup[8:], name)
	for _, step := range []struct {
		req uintptr
		arg uintptr
		ptr unsafe.Pointer
	}{
		{req: uiSetEvBit, arg: evSw},
		{req: uiSetSwBit, arg: uintptr(code)},
		{req: uiDevSetup, ptr: unsafe.Pointer(&setup[0])},
		{req: uiDevCreate},
	} {
		if step.ptr != nil {
			err = ioctlPtr(f, step.req, step.ptr)
		} else {
			err = ioctl(f, step.req, step.arg)
		}
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("uinput: %s: %w", name, err)
		}
	}
	return &Switch{f: f, code: code}, nil
}

// Set turns the switch on or off; readers get the event if it moved.
func (s *Switch) Set(on bool) error {
	buf := make([]byte, 2*eventSize)
	at := eventSize - 8
	binary.NativeEndian.PutUint16(buf[at:], evSw)
	binary.NativeEndian.PutUint16(buf[at+2:], uint16(s.code))
	if on {
		binary.NativeEndian.PutUint32(buf[at+4:], 1)
	}
	binary.NativeEndian.PutUint16(buf[eventSize+at:], evSyn)
	_, err := s.f.Write(buf)
	return err
}

// Close removes the device.
func (s *Switch) Close() error {
	return s.f.Close()
}
