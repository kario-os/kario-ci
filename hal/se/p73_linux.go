package se

import (
	"fmt"
	"io"
	"math/bits"
	"os"

	"golang.org/x/sys/unix"
)

// The ioctls of NXP's eSE driver (nxpnfc's ese_ese_spi.h, kario-bsp's tag
// NFC_AR_00_7E800_17.07.00_OpnSrc), _IOW(0xEA, nr, long), the argument by
// value: the eSE's power as nfc_common_ese.c's nfc_ese_pwr takes it, and
// its cold reset, which the NFC driver makes by an NCI command of its own
// to the controller (at most one in 3 s, EBUSY).
const (
	p61SetSPMPwr  = 0x04
	eseColdReset  = 0x0C
	esePowerOn    = 0
	iocWrite      = 1 << 30
	p61IoctlMagic = 0xEA
)

func p61IOW(nr uint) uint {
	return iocWrite | uint(bits.UintSize/8)<<16 | p61IoctlMagic<<8 | nr
}

// p73 is the eSE's SPI device: one opener at a time (EBUSY), each write
// one SPI transfer, each read another clocking in the bytes asked (at
// most 780); without the driver's interrupt the host polls.
type p73 struct{ *os.File }

// OpenP73 opens the device at path and asks for the eSE's power, which
// raises the controller's VEN only where the NFC side has not (on the
// SN2xx NXP's HAL asks nothing: its power ioctls are no-ops there).
func OpenP73(path string) (io.ReadWriteCloser, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	if err := unix.IoctlSetInt(int(f.Fd()), p61IOW(p61SetSPMPwr), esePowerOn); err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: the eSE's power: %w", path, err)
	}
	return p73{f}, nil
}

func (d p73) ColdReset() error {
	return unix.IoctlSetInt(int(d.Fd()), p61IOW(eseColdReset), 0)
}
