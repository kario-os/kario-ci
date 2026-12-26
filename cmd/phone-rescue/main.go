// phone-rescue is rescue mode's screen and keys for phone-initramfs (its
// rescue script, 43-phone-partitions.md §8.4): text on a VT in the
// kernel's console font, read with the phone's keys through evdev, no
// renderer.
//
//	phone-rescue held [-wait 2s] [-window 500ms] KEY...
//	phone-rescue ui [-lang TAG] [-tty /dev/tty1] [-idle 10m] SCREEN [ARG]...
//	phone-rescue outer [-lang TAG] [-wait 30s] -driver NAME -size WxH
//	phone-rescue oemunlock off
//	phone-rescue restart bootloader
//
// held: whether every KEY (a name such as volumedown, or the kernel's code)
// is down at the same time during the window, which starts once a device
// reporting each key is there (waiting at most -wait for them). Exit
// status 0: held; 1: not.
//
// ui: one screen, drawn on the tty and named in the kernel log (the
// emulator's test follows it there). The item chosen goes to stdout;
// "back" for the back key where the screen has one; "idle" once -idle
// passed without a key. The screens:
//
//	main keys|asked|boots N|verify|nowhere|stuck|state
//	                           why rescue mode started; the actions
//	wipe                       erasing all data, confirmed
//	bundles DIR FILE...        the update bundles found on DIR
//	install FILE               installing one, confirmed
//	view FILE                  a text to scroll through (the boot logs)
//	message ID [ARG]...        a result, until OK
//	busy ID [ARG]...           drawn, nothing read: the work is under way
//
// outer: a flip's outer display says rescue mode is on and to open the lid
// (24-sku-framework.md §9.11), in the user's language, else in English and
// Simplified Chinese: the Chinese glyphs at their source's 16 dots, black
// on white, in a dumb buffer of the first DRM card of the driver whose
// connected connector prefers the size (waiting at most -wait for it). It
// runs until the phone restarts or powers off, holding the card: the
// picture goes with it. Exit status 1 where there is no such card.
//
// oemunlock off: "Allow OEM unlocking" turned off as phone-oemunlock off
// does it (the initramfs has no kario-system), for the factory reset:
// rescue mode's, like every one the Shell makes, leaves it off
// (31-lock-and-biometrics.md §11.4). Its status is phone-oemunlock's (3:
// no frp partition). Never on: anyone holding the phone reaches rescue
// mode.
//
// restart bootloader: the kernel restarts with the command "bootloader"
// (LINUX_REBOOT_CMD_RESTART2), which the board's reboot mode hands its
// bootloader (the OnePlus 6T's ABL stops in fastboot mode); BusyBox's
// reboot names no command. It ends fajita-flash.sh backup's reads in the
// initramfs (backup-read, 39-oneplus-6t.md §3.5). It returns only where the
// kernel refused: status 1.
package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/programs/oemunlockcmd"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "held":
		os.Exit(heldMain(os.Args[2:]))
	case "ui":
		os.Exit(uiMain(os.Args[2:]))
	case "outer":
		os.Exit(outerMain(os.Args[2:]))
	case "oemunlock":
		os.Exit(oemunlockMain(os.Args[2:], os.Stdout))
	case "restart":
		os.Exit(restartMain(os.Args[2:]))
	}
	usage()
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: phone-rescue held [-wait D] [-window D] KEY...\n       phone-rescue ui [-lang TAG] [-tty PATH] [-idle D] SCREEN [ARG]...\n"+
		"       phone-rescue outer [-lang TAG] [-wait D] -driver NAME -size WxH\n       phone-rescue oemunlock off\n       phone-rescue restart bootloader")
	os.Exit(2)
}

// restart is the kernel's restart (tests record it instead).
var restart = restartWith

func restartMain(args []string) int {
	if len(args) != 1 || args[0] != "bootloader" {
		fmt.Fprintln(os.Stderr, "usage: phone-rescue restart bootloader")
		return 2
	}
	logf("restarting into the bootloader")
	err := restart(args[0])
	logf("not restarted into the bootloader: %v", err)
	return 1
}

// oemPaths is where oemunlock looks for frp (tests point it elsewhere).
var oemPaths = oemunlockcmd.System()

func oemunlockMain(args []string, out io.Writer) int {
	if len(args) != 1 || args[0] != "off" {
		fmt.Fprintln(os.Stderr, "usage: phone-rescue oemunlock off")
		return 2
	}
	return oemunlockcmd.Run(args, out, oemPaths)
}

// keyNames are the kernel's codes (input-event-codes.h) of the keys a
// board's rescue chord may name.
var keyNames = map[string]int{
	"esc": 1, "backspace": 14, "enter": 28, "home": 102, "up": 103, "down": 108,
	"volumedown": 114, "volumeup": 115, "power": 116, "menu": 139, "back": 158,
	"camera": 212, "ok": 352, "select": 353,
}

func keyCode(name string) (int, error) {
	if c, ok := keyNames[strings.ToLower(name)]; ok {
		return c, nil
	}
	c, err := strconv.Atoi(name)
	if err != nil || c <= 0 || c > keyMax {
		return 0, fmt.Errorf("no key %q", name)
	}
	return c, nil
}

// kmsg is where the screens and decisions are logged: the kernel log, which
// the console shows and a warm reboot keeps in pstore.
var kmsg = "/dev/kmsg"

func logf(format string, args ...any) {
	line := "phone-rescue: " + fmt.Sprintf(format, args...)
	if len(line) > 900 {
		line = line[:900]
	}
	f, err := os.OpenFile(kmsg, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, line)
		return
	}
	fmt.Fprintln(f, line)
	f.Close()
}

// now and sleep stand in for the clock in the tests.
var (
	now   = time.Now
	sleep = time.Sleep
)
