package shell

import (
	"fmt"
	"strings"
	"time"
)

// USBPlugEnv, when set, says whoever runs the selftest plugs a USB keyboard,
// mouse or stick into the phone's port when the usb-plug step asks: QEMU's
// harness does it through QMP (yocto/qemu-selftest.sh, qemu-buttons.py).
const USBPlugEnv = "PHONE_SELFTEST_USB_PLUG"

// usbPlugKinds: what the step plugs and what the Shell has to make of it.
var usbPlugKinds = map[string]string{"usb-kbd": "keyboard", "usb-mouse": "mouse", "usb-storage": "storage"}

// usbPlugged counts the devices of a kind the Shell holds in a state.
func (r *Runner) usbPlugged(kind, state string) int {
	n := 0
	for _, hd := range r.C.usb.host.devs {
		if hostKind(hd.dev) == kind && (state == "" || hd.state == state) {
			n++
		}
	}
	return n
}

// usbPlugSticks: the sticks usb-plug usb-storage on can ask for besides
// the small FAT one; whoever plugs makes the image (qemu-buttons.py's
// STICKS).
var usbPlugSticks = map[string]bool{"fat32": true}

// usbStickFile: whether a pulled stick's image can be asked to hold name, a
// file in its root or in a folder there.
func usbStickFile(name string) bool {
	parts := strings.Split(name, "/")
	if len(parts) > 2 || strings.Contains(name, `\`) {
		return false
	}
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return false
		}
	}
	return true
}

// usb-plug usb-kbd|usb-mouse|usb-storage on|off [ms]: a USB keyboard,
// mouse or stick (a small FAT image) plugged into the port or pulled when
// asked on the output (PHONE-SELFTEST-PLUG; ask_headless.go); done once
// the Shell has allowed one more of that kind (a stick: holds one more, as
// it asks the user first), or holds one fewer. usb-plug usb-storage on
// fat32 [ms]: the stick is an empty FAT32 image big enough for a backup.
// usb-plug usb-storage off [<folder>/]<name> [ms]: the pulled stick's image
// must hold the file name, whole, in its root or in that folder there (*
// in name: each file it matches, one at least), which whoever plugs reads
// back and fails the run otherwise (the Shell's own listing may come from
// the kernel's caches).
func (r *Runner) usbPlug(arg string) error {
	rest, ms := lastNum(strings.TrimSpace(arg), 20000)
	f := strings.Fields(rest)
	third := len(f) == 3 && f[0] == "usb-storage" && (f[1] == "off" && usbStickFile(f[2]) || f[1] == "on" && usbPlugSticks[f[2]])
	if (len(f) != 2 && !third) || usbPlugKinds[f[0]] == "" || (f[1] != "on" && f[1] != "off") {
		return fmt.Errorf("usb-plug usb-kbd|usb-mouse|usb-storage on|off [ms], usb-plug usb-storage on fat32 [ms], usb-plug usb-storage off [<folder>/]<name> [ms]")
	}
	kind, on := usbPlugKinds[f[0]], f[1] == "on"
	state := hostAllowed
	if kind == "storage" {
		state = ""
	}
	r.C.checkUSBHost()
	before, held := r.usbPlugged(kind, state), r.usbPlugged(kind, "")
	r.plugs++
	again := r.ask("plug", r.plugs, fmt.Sprintf("PHONE-SELFTEST-PLUG: %d %s", r.plugs, strings.Join(f, " ")))
	if _, ok := r.waitFor(func(string) bool {
		r.C.checkUSBHost()
		if on && r.usbPlugged(kind, state) > before || !on && r.usbPlugged(kind, "") < held {
			return true
		}
		again()
		return false
	}, ms); !ok {
		var seen []string
		for name, hd := range r.C.usb.host.devs {
			seen = append(seen, fmt.Sprintf("%s %s %s", name, hostKind(hd.dev), hd.state))
		}
		return fmt.Errorf("usb-plug %s %s: the Shell holds %s", f[0], f[1], strings.Join(seen, ", "))
	}
	r.pump(40 * time.Millisecond)
	return nil
}
