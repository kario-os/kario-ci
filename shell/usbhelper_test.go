package shell

import (
	"strings"
	"testing"

	"github.com/kario-os/kario/usbshare"
)

// On a phone the USB sharing helper's sandbox has Landlock where the kernel
// has it: on the emulator with the Android common kernel android12-5.10 the
// case failed with "lacks landlock", though its fd-only layer refused every
// path.
func TestTheSharingHelperWithoutLandlock(t *testing.T) {
	root := []string{"ns", "nonet", "rlimit", "seccomp", "uid", "fd-only"}
	hi := usbshare.Hello{Sandbox: root, UID: 10123}
	gki := map[string]string{"landlock": "no Landlock (Linux 5.13): files are guarded by the apps' uids alone"}
	if err := helperConfined(hi, true, gki); err != nil {
		t.Errorf("on a kernel without Landlock: %v", err)
	}
	if err := helperConfined(hi, true, map[string]string{}); err == nil || !strings.Contains(err.Error(), "lacks landlock") {
		t.Errorf("a helper without Landlock on a kernel with it: %v, want it lacks landlock", err)
	}
	hi.Sandbox = append(root, "landlock", "landlock-v6")
	if err := helperConfined(hi, true, map[string]string{}); err != nil {
		t.Errorf("with Landlock: %v", err)
	}
	if err := helperConfined(usbshare.Hello{Sandbox: []string{"rlimit", "seccomp", "fd-only"}, UID: 1000}, false, nil); err != nil {
		t.Errorf("without root (a developer machine): %v", err)
	}
	hi.UID = 0
	if err := helperConfined(hi, true, gki); err == nil {
		t.Error("a helper running as root passed")
	}
	if err := helperConfined(usbshare.Hello{Sandbox: []string{"rlimit", "seccomp"}, UID: 10123}, true, gki); err == nil ||
		!strings.Contains(err.Error(), "lacks fd-only") {
		t.Errorf("a helper without its fd-only layer: %v, want it lacks fd-only", err)
	}
}
