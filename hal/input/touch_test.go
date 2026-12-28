package input

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal"
)

// A touchscreen says its axes are the screen's: QEMU's virtio-multitouch
// and the 6T's RMI4 (slots), a single-contact panel (ABS_X); a touchpad
// (slots, no INPUT_PROP_DIRECT) and a keyboard are not ones.
func TestTouchscreens(t *testing.T) {
	root := t.TempDir()
	saved, savedDev := hal.SysRoot, DevRoot
	hal.SysRoot, DevRoot = root, "/dev"
	t.Cleanup(func() { hal.SysRoot, DevRoot = saved, savedDev })
	// ABS_MT_SLOT, _POSITION_X, _POSITION_Y, _TRACKING_ID (0x2f, 0x35, 0x36, 0x39).
	mt := "260800000000000\n"
	if strconv.IntSize == 32 {
		mt = "2608000 0\n"
	}
	for event, d := range map[string][2]string{
		"event0": {"0\n", "0\n"},  // a keyboard
		"event1": {"2\n", mt},     // virtio-multitouch
		"event2": {"1\n", mt},     // a touchpad: INPUT_PROP_POINTER
		"event3": {"2\n", "3\n"},  // ABS_X, ABS_Y
		"event4": {"2\n", "40\n"}, // ABS_RX only: no position
	} {
		dir := filepath.Join(root, "class", "input", event, "device")
		if err := os.MkdirAll(filepath.Join(dir, "capabilities"), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, "properties"), []byte(d[0]), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "capabilities", "abs"), []byte(d[1]), 0o644)
	}
	if got, want := Touchscreens(), []string{"/dev/input/event1", "/dev/input/event3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Touchscreens() = %v, want %v", got, want)
	}
}

type ev struct {
	typ, code uint16
	value     int32
}

func abs(code uint16, v int32) ev { return ev{evAbs, code, v} }

var syn = ev{evSyn, synReport, 0}

func contacts(c *Contacts, evs ...ev) []Contact {
	var out []Contact
	for _, e := range evs {
		if ct, ok := c.Event(e.typ, e.code, e.value); ok {
			out = append(out, ct)
		}
	}
	return out
}

// The finger followed, as the renderer follows it (paint/src/touch.rs): the
// first down, a second left alone and still left alone once the first has
// lifted, a new one after both are up; lost events cancel the touch.
func TestContactsFollowTheFirstFinger(t *testing.T) {
	c := &Contacts{Multi: true}
	got := contacts(c,
		abs(absMTSlot, 0), abs(absMTTracking, 7), abs(absMTX, 100), abs(absMTY, 200), syn,
		abs(absMTY, 180), syn,
		abs(absMTSlot, 1), abs(absMTTracking, 8), abs(absMTX, 900), syn,
		abs(absMTSlot, 0), abs(absMTTracking, -1), syn,
		abs(absMTSlot, 1), abs(absMTX, 950), syn,
		abs(absMTTracking, -1), syn,
		abs(absMTSlot, 0), abs(absMTTracking, 9), abs(absMTX, 5), abs(absMTY, 6), syn,
		ev{evSyn, synDropped, 0}, abs(absMTX, 7), syn,
		abs(absMTX, 8), syn,
	)
	want := []Contact{{Down, 100, 200, 0}, {Move, 100, 180, 0}, {Up, 100, 180, 0}, {Down, 5, 6, 0}, {Cancel, 5, 6, 0}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("contacts %v, want %v", got, want)
	}
	one := &Contacts{}
	got = contacts(one, abs(absX, 10), abs(absY, 20), ev{evKey, btnTouch, 1}, syn, abs(absX, 12), syn, ev{evKey, btnTouch, 0}, syn)
	if want := []Contact{{Down, 10, 20, 0}, {Move, 12, 20, 0}, {Up, 12, 20, 0}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("one contact %v, want %v", got, want)
	}
}

// recording is a touchscreen's events as evtest prints them, "Event: time
// <s>.<us>, type <t> (...), code <c> (...), value <v>", a report's end
// "... SYN_REPORT ..." and lost events "... SYN_DROPPED ..." (other lines
// left out), as the device node gives them: struct input_event each.
func recording(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`^Event: time (\d+)\.(\d{6}), (?:type (\d+) \(\w+\), code (\d+) \(\w+\), value (-?\d+)|-+ SYN_REPORT -+|>+ (SYN_DROPPED) <+)$`)
	var out []byte
	for i, l := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(l, "Event:") {
			continue
		}
		m := line.FindStringSubmatch(l)
		if m == nil {
			t.Fatalf("%s:%d: not an event as evtest prints it: %q", name, i+1, l)
		}
		num := func(s string) uint64 { n, _ := strconv.ParseInt(s, 10, 64); return uint64(n) }
		ev := event(evSyn, synReport, 0)
		switch {
		case m[6] != "":
			ev = event(evSyn, synDropped, 0)
		case m[3] != "":
			ev = event(uint16(num(m[3])), uint16(num(m[4])), int32(num(m[5])))
		}
		if strconv.IntSize == 64 {
			binary.NativeEndian.PutUint64(ev, num(m[1]))
			binary.NativeEndian.PutUint64(ev[8:], num(m[2]))
		} else {
			binary.NativeEndian.PutUint32(ev, uint32(num(m[1])))
			binary.NativeEndian.PutUint32(ev[4:], uint32(num(m[2])))
		}
		out = append(out, ev...)
	}
	return out
}

// Each contact carries the kernel's time of the report that made it, which
// the selftest's touchscreen step plays to the renderer by
// (shell/touch_headless.go): QEMU's virtio-multitouch flicking as the
// harness does, a panel like the 6T's with a second finger and more than
// one read of events, and one of a single contact losing events.
func TestTouchReportsCarryTheKernelsTime(t *testing.T) {
	for _, tc := range []struct {
		file  string
		multi bool
		start time.Duration
		want  []string
	}{
		{"qemu-flick.evtest", true, 148*time.Second + 203117*time.Microsecond, []string{
			"down 4096,29490 0s", "move 4096,27033 10.212ms", "move 4096,24575 20.391ms", "move 4096,22118 30.118ms",
			"move 4096,19660 40.627ms", "move 4096,17203 50.304ms", "move 4096,14745 60.452ms", "move 4096,12288 70.881ms",
			"move 4096,9830 80.509ms", "move 4096,7373 90.733ms", "move 4096,4915 100.41ms", "up 4096,4915 130.622ms",
		}},
		{"rmi4-flick.evtest", true, 5021*time.Second + 110402*time.Microsecond, []string{
			"down 540,1700 0s", "move 540,1600 8.334ms", "move 540,1480 16.671ms", "move 540,1350 25.002ms",
			"move 540,1210 41.668ms", "move 540,1100 50.003ms", "up 540,1100 58.339ms",
			"down 300,900 225.01ms", "up 300,900 299.998ms",
		}},
		{"single-dropped.evtest", false, 77*time.Second + 500*time.Millisecond, []string{
			"down 2000,3000 0s", "move 2000,2900 12.5ms", "cancel 2000,2900 50ms", "down 1000,2400 200ms", "up 1000,2400 250ms",
		}},
	} {
		w := &TouchWatcher{C: make(chan Contact, 64)}
		w.read(bytes.NewReader(recording(t, tc.file)), &Contacts{Multi: tc.multi})
		var got []string
		start := time.Duration(0)
		for ct := range w.C {
			if got == nil {
				start = ct.At
			}
			got = append(got, fmt.Sprintf("%s %d,%d %v", ct.Phase, ct.X, ct.Y, ct.At-start))
		}
		if !reflect.DeepEqual(got, tc.want) || start != tc.start {
			t.Errorf("%s: %q from %v,\nwant %q from %v", tc.file, got, start, tc.want, tc.start)
		}
	}
}

// A plain file is no touchscreen: it has no axes to ask about.
func TestWatchTouchNeedsADevice(t *testing.T) {
	node := filepath.Join(t.TempDir(), "event0")
	if err := os.WriteFile(node, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if w, err := WatchTouch(node); err == nil {
		w.Close()
		t.Fatal("a plain file opened as a touchscreen")
	}
}
