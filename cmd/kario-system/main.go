// kario-system is the system services in one program (R45, like k3s or
// busybox): the Shell, the services, the sandbox launcher, the USB sharing
// helper, the camera helper's starter, the decoders' starter and relay, nfcd's way to the kernel's NFC subsystem, phone-cts-verify, phone-dev, the boot's phone-clock, phone-datakeys and phone-lastboot, charger mode's phone-charger, the power log's phone-powerlog, the line's phone-factory-test, the A/B firmware's phone-abcopy, the bootloader's unlock bit phone-oemunlock, a vendor Bluetooth chip's phone-btbridge and the emulator's power-cut test phone-statecut (the table below) share one copy of the Go
// runtime and of the packages they all link, so the image carries one
// program instead of one per service and an update ships it once. The image links each service's name to
// it (bin/phone-shell → kario-system); it runs the one it is called by, or
// the one named first (kario-system phone-pushd ...). Apps stay programs of
// their own: they are packages, installed and verified one by one.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/kario-os/kario/programs/abcopycmd"
	"github.com/kario-os/kario/programs/audiod"
	"github.com/kario-os/kario/programs/btbridge"
	"github.com/kario-os/kario/programs/camerastart"
	"github.com/kario-os/kario/programs/chargercmd"
	"github.com/kario-os/kario/programs/clockcmd"
	"github.com/kario-os/kario/programs/ctsverify"
	"github.com/kario-os/kario/programs/datakeyscmd"
	"github.com/kario-os/kario/programs/decode"
	"github.com/kario-os/kario/programs/decoderstart"
	"github.com/kario-os/kario/programs/devcmd"
	"github.com/kario-os/kario/programs/displayd"
	"github.com/kario-os/kario/programs/factorytest"
	"github.com/kario-os/kario/programs/imed"
	"github.com/kario-os/kario/programs/keystored"
	"github.com/kario-os/kario/programs/lastbootcmd"
	"github.com/kario-os/kario/programs/mediad"
	"github.com/kario-os/kario/programs/nfcd"
	"github.com/kario-os/kario/programs/nfcnetlink"
	"github.com/kario-os/kario/programs/oemunlockcmd"
	"github.com/kario-os/kario/programs/powerlogcmd"
	"github.com/kario-os/kario/programs/pushd"
	"github.com/kario-os/kario/programs/sandboxcmd"
	"github.com/kario-os/kario/programs/shellcmd"
	"github.com/kario-os/kario/programs/smsd"
	"github.com/kario-os/kario/programs/statecutcmd"
	"github.com/kario-os/kario/programs/usbshared"
)

var programs = map[string]func(){
	"phone-shell":      shellcmd.Main,
	"phone-pushd":      pushd.Main,
	"phone-keystored":  keystored.Main,
	"phone-imed":       imed.Main,
	"phone-audiod":     audiod.Main,
	"phone-mediad":     mediad.Main,
	"phone-nfcd":       nfcd.Main,
	"phone-displayd":   displayd.Main,
	"phone-smsd":       smsd.Main,
	"phone-sandbox":    sandboxcmd.Main,
	"phone-cts-verify": ctsverify.Main,
	"phone-usbshared":  usbshared.Main,
	"phone-dev":        devcmd.Main,
	"phone-clock":      clockcmd.Main,
	"phone-lastboot":   lastbootcmd.Main,
	"phone-charger":    chargercmd.Main,
	"phone-powerlog":   powerlogcmd.Main,
	"phone-abcopy":     abcopycmd.Main,
	"phone-oemunlock":  oemunlockcmd.Main,

	// The camera's helper for each connection of phone-camerad.socket, mediad not being root (docs/17 §5.8).
	"phone-camerastart": camerastart.Main,

	// The decoders' starter for each connection of phone-decoders.socket, and the relay
	// phone-audiod and phone-mediad run in a decoder's place to ask it (docs/17 §5.8).
	"phone-decoderstart": decoderstart.Main,
	"phone-decode":       decode.Main,

	// The kernel's NFC subsystem's commands for phone-nfcd, for each connection of
	// phone-nfcnetlink.socket, nfcd holding no capability (docs/17 §5.8).
	"phone-nfcnetlink": nfcnetlink.Main,

	// The user data's classes at boot, on a board whose data is encrypted (docs/43 §11.3).
	"phone-datakeys": datakeyscmd.Main,

	// A vendor's Bluetooth chip in user space offered to BlueZ (boards that need it start it).
	"phone-btbridge": btbridge.Main,

	// The line's hardware test; the station runs a build of its own (cmd/phone-factory-test).
	"phone-factory-test": factorytest.Main,

	// Power cuts during state writes, on the emulator only (yocto/qemu-statecut.sh).
	"phone-statecut": statecutcmd.Main,
}

func main() {
	if run, ok := programs[filepath.Base(os.Args[0])]; ok {
		run()
		return
	}
	if len(os.Args) > 1 {
		if run, ok := programs[os.Args[1]]; ok {
			os.Args = os.Args[1:]
			run()
			return
		}
	}
	var names []string
	for name := range programs {
		names = append(names, name)
	}
	sort.Strings(names)
	fmt.Fprintf(os.Stderr, "kario-system runs one of: %v (called by that name, or named first)\n", names)
	os.Exit(2)
}
