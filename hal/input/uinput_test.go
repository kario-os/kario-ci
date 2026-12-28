package input

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal"
)

// The requests as linux/uinput.h and linux/input.h make them on arm64 and
// x86-64.
func TestRequests(t *testing.T) {
	for _, c := range []struct {
		name      string
		got, want uintptr
	}{
		{"UI_DEV_CREATE", uiDevCreate, 0x5501},
		{"UI_DEV_SETUP", uiDevSetup, 0x405c5503},
		{"UI_SET_EVBIT", uiSetEvBit, 0x40045564},
		{"UI_SET_SWBIT", uiSetSwBit, 0x4004556d},
		{"EVIOCGSW(3)", ioc(iocRead, 'E', 0x1b, swMax/8+1), 0x8003451b},
		{"EVIOCGKEY(96)", ioc(iocRead, 'E', 0x18, keyMax/8+1), 0x80604518},
		{"EVIOCSCLOCKID", ioc(iocWrite, 'E', 0xa0, 4), 0x400445a0},
		{"EVIOCGABS(ABS_MT_POSITION_X)", ioc(iocRead, 'E', 0x40+absMTX, 24), 0x80184575},
	} {
		if c.got != c.want {
			t.Errorf("%s = %#x, want %#x", c.name, c.got, c.want)
		}
	}
}

func TestWithSwitch(t *testing.T) {
	root := t.TempDir()
	saved, savedDev := hal.SysRoot, DevRoot
	hal.SysRoot, DevRoot = root, "/dev"
	t.Cleanup(func() { hal.SysRoot, DevRoot = saved, savedDev })
	for event, dev := range map[string][2]string{
		"event0": {"Lid\n", "1\n"},       // SW_LID
		"event1": {"Lid\n", "2\n"},       // SW_TABLET_MODE only
		"event2": {"gpio-keys\n", "1\n"}, // a lid of another name
		"event3": {"Lid\n", "10001\n"},   // SW_LID and SW_MACHINE_COVER
		"event4": {"Lid\n", ""},          // no switches
	} {
		d := filepath.Join(root, "class", "input", event, "device")
		if err := os.MkdirAll(filepath.Join(d, "capabilities"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "name"), []byte(dev[0]), 0o644); err != nil {
			t.Fatal(err)
		}
		if dev[1] != "" {
			if err := os.WriteFile(filepath.Join(d, "capabilities", "sw"), []byte(dev[1]), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got, want := WithSwitch("Lid", SwLid), []string{"/dev/input/event0", "/dev/input/event3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("WithSwitch(Lid) = %v, want %v", got, want)
	}
	if got := WithSwitch("Hall", SwLid); got != nil {
		t.Fatalf("WithSwitch(Hall) = %v", got)
	}
}

// A switch's move is its event and the report that ends it, as the
// kernel's own drivers send them.
func TestSwitchSet(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "uinput"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Switch{f: f, code: SwLid}
	if err := s.Set(true); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(false); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Join([][]byte{event(evSw, SwLid, 1), event(evSyn, 0, 0), event(evSw, SwLid, 0), event(evSyn, 0, 0)}, nil)
	if !bytes.Equal(got, want) {
		t.Fatalf("wrote %x, want %x", got, want)
	}
}

// Without the kernel's uinput there is no device, and a name the kernel
// would cut or a switch it does not have is refused before trying.
func TestNewSwitchRefused(t *testing.T) {
	saved := UinputPath
	t.Cleanup(func() { UinputPath = saved })
	UinputPath = filepath.Join(t.TempDir(), "uinput")
	if err := os.WriteFile(UinputPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSwitch("Lid", SwLid); err == nil || !strings.Contains(err.Error(), "uinput: Lid:") {
		t.Fatalf("a plain file made a device: %v", err)
	}
	for _, c := range []struct {
		name string
		code int
	}{{"", SwLid}, {strings.Repeat("x", uinputNameSize), SwLid}, {"Lid", -1}, {"Lid", swMax + 1}} {
		if _, err := NewSwitch(c.name, c.code); err == nil || !strings.Contains(err.Error(), "no switch") {
			t.Errorf("NewSwitch(%q, %d): %v", c.name, c.code, err)
		}
	}
	if _, err := SwitchOn(UinputPath, SwLid); err == nil {
		t.Error("a plain file told a switch's state")
	}
	if _, err := SwitchOn(UinputPath, -1); err == nil {
		t.Error("switch -1 has a state")
	}
}

// With the kernel's uinput (root, or an emulator's guest) the device is
// there by its name until closed, its state the last one set. Not the lid
// (SW_LID): a desktop's login manager would suspend the machine.
func TestSwitchInTheKernel(t *testing.T) {
	const name, lensCover = "kario-test-switch", 9
	s, err := NewSwitch(name, lensCover)
	if err != nil {
		t.Skipf("no uinput here: %v", err)
	}
	defer s.Close()
	var nodes []string
	for i := 0; i < 100 && len(nodes) == 0; i++ {
		if nodes = WithSwitch(name, lensCover); len(nodes) == 0 {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if len(nodes) != 1 {
		t.Fatalf("devices called %s: %v", name, nodes)
	}
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(nodes[0]); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(nodes[0]); err != nil {
		t.Skipf("the kernel made the device, this /dev has no node for it (a container's): %v", err)
	}
	for _, on := range []bool{false, true, false} {
		if err := s.Set(on); err != nil {
			t.Fatal(err)
		}
		got, err := SwitchOn(nodes[0], lensCover)
		for i := 0; i < 100 && err == nil && got != on; i++ {
			time.Sleep(10 * time.Millisecond)
			got, err = SwitchOn(nodes[0], lensCover)
		}
		if err != nil || got != on {
			t.Fatalf("set %v, the kernel has %v (%v)", on, got, err)
		}
	}
	s.Close()
	for i := 0; i < 100 && len(WithSwitch(name, lensCover)) > 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if got := WithSwitch(name, lensCover); got != nil {
		t.Fatalf("closed, still %v", got)
	}
}
