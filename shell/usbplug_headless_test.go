package shell

import (
	"strings"
	"testing"
)

// usb-plug usb-storage off <name> asks whoever plugs to pull the stick and
// find the file on its image, in its root or in a folder there; a name only
// goes with a stick pulled, and one naming a folder's folder, climbing out,
// or two words, is refused before anything is asked. usb-plug usb-storage
// on fat32 asks for the backup stick; a stick not known is refused.
func TestUSBStickPlugStepNamesAFile(t *testing.T) {
	out := &strings.Builder{}
	r := &Runner{C: snapCore(t), Out: out}
	for i, c := range []struct{ arg, asks, err string }{
		{"usb-storage off upan.ics 100", "usb-storage off upan.ics", "the Shell holds"},
		{"usb-storage off KarioBackups/kario-*.kbak 100", "usb-storage off KarioBackups/kario-*.kbak", "the Shell holds"},
		{"usb-storage on fat32 100", "usb-storage on fat32", "usb-plug usb-storage on: the Shell holds"},
	} {
		out.Reset()
		if err := r.step("usb-plug", c.arg); err == nil || !strings.Contains(err.Error(), c.err) {
			t.Fatalf("usb-plug %s: %v, want %q", c.arg, err, c.err)
		}
		if want := " PHONE-SELFTEST-PLUG: " + string(rune('1'+i)) + " " + c.asks + "\n"; !strings.Contains(out.String(), want) {
			t.Errorf("usb-plug %s: asked %q, want a line ending in %q", c.arg, out.String(), want)
		}
	}
	for _, arg := range []string{"usb-storage on upan.ics", "usb-kbd off upan.ics", "usb-storage off DCIM/100/upan.ics", "usb-storage off /upan.ics",
		"usb-storage off DCIM/", "usb-storage off ../upan.ics", "usb-storage off ./upan.ics", `usb-storage off DCIM\upan.ics`, "usb-storage off up an.ics",
		"usb-storage", "usb-storage on fat16", "usb-kbd on fat32", "usb-storage on fat32 KarioBackups"} {
		out.Reset()
		if err := r.step("usb-plug", arg); err == nil || !strings.HasPrefix(err.Error(), "usb-plug usb-kbd|") || out.Len() > 0 {
			t.Errorf("usb-plug %s: %v, asked %q", arg, err, out.String())
		}
	}
}
