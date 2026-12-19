package main

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

// restartWith restarts the machine with cmd for the bootloader
// (LINUX_REBOOT_CMD_RESTART2) once what is written is on the disks; it
// returns only where the kernel refused.
func restartWith(cmd string) error {
	arg, err := unix.BytePtrFromString(cmd)
	if err != nil {
		return err
	}
	unix.Sync()
	_, _, e := unix.Syscall6(unix.SYS_REBOOT, unix.LINUX_REBOOT_MAGIC1, unix.LINUX_REBOOT_MAGIC2,
		unix.LINUX_REBOOT_CMD_RESTART2, uintptr(unsafe.Pointer(arg)), 0, 0)
	if e != 0 {
		return e
	}
	return nil
}
