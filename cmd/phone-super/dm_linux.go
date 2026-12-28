package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

// The device mapper's ioctls (linux/dm-ioctl.h): struct dm_ioctl, then the
// data from data_start; each target a struct dm_target_spec and its
// parameters, NUL-terminated, the next spec 8-byte aligned.
const (
	dmHeader   = 312
	dmSpec     = 40
	dmNameLen  = 128
	dmTypeLen  = 16
	dmBuffer   = 64 << 10
	dmControl  = "/dev/mapper/control"
	dmSuspend  = 6
	dmLoad     = 9
	dmStatus   = 12
	flagStatus = 1 << 4 // DM_STATUS_TABLE_FLAG: the table, not the status
	flagFull   = 1 << 8 // DM_BUFFER_FULL_FLAG
)

var dmLE = binary.LittleEndian

// dmRequest is a request's buffer: its header (version 4.0.0, the
// interface this needs) for the device name, with data after it.
func dmRequest(name string, data []byte, targets int, size int) ([]byte, error) {
	if len(name) == 0 || len(name) >= dmNameLen {
		return nil, fmt.Errorf("device-mapper name %q", name)
	}
	b := make([]byte, max(size, dmHeader+len(data)))
	dmLE.PutUint32(b[0:], 4)
	dmLE.PutUint32(b[12:], uint32(len(b)))
	dmLE.PutUint32(b[16:], dmHeader)
	dmLE.PutUint32(b[20:], uint32(targets))
	copy(b[48:48+dmNameLen], name)
	copy(b[dmHeader:], data)
	return b, nil
}

// dmTable is t as DM_TABLE_LOAD takes it: each spec's next is the offset
// of the next spec from it.
func dmTable(t []target) []byte {
	var out []byte
	for _, x := range t {
		params := append([]byte(x.params), 0)
		n := (dmSpec + len(params) + 7) &^ 7
		s := make([]byte, n)
		dmLE.PutUint64(s[0:], x.start)
		dmLE.PutUint64(s[8:], x.length)
		dmLE.PutUint32(s[20:], uint32(n))
		copy(s[24:24+dmTypeLen-1], x.kind)
		copy(s[dmSpec:], params)
		out = append(out, s...)
	}
	return out
}

// dmTargets reads DM_TABLE_STATUS's answer: a status spec's next is the
// offset of the next spec from the start of the data.
func dmTargets(b []byte) ([]target, error) {
	if len(b) < dmHeader {
		return nil, fmt.Errorf("device-mapper: an answer of %d bytes", len(b))
	}
	if dmLE.Uint32(b[28:])&flagFull != 0 {
		return nil, fmt.Errorf("device-mapper: the table does not fit %d bytes", len(b))
	}
	start, n := int(dmLE.Uint32(b[16:])), int(dmLE.Uint32(b[20:]))
	if start < dmHeader || start > len(b) {
		return nil, fmt.Errorf("device-mapper: data at %d", start)
	}
	data := b[start:]
	var t []target
	at := 0
	for range n {
		if at+dmSpec > len(data) {
			return nil, fmt.Errorf("device-mapper: a target spec past the answer's %d bytes", len(data))
		}
		s := data[at:]
		params := s[dmSpec:]
		if i := bytes.IndexByte(params, 0); i >= 0 {
			params = params[:i]
		}
		t = append(t, target{start: dmLE.Uint64(s[0:]), length: dmLE.Uint64(s[8:]),
			kind: string(bytes.TrimRight(s[24:24+dmTypeLen], "\x00")), params: strings.TrimSpace(string(params))})
		next := int(dmLE.Uint32(s[20:]))
		if next <= at && len(t) < n {
			return nil, fmt.Errorf("device-mapper: target spec %d goes back to %d", len(t), next)
		}
		at = next
	}
	return t, nil
}

// deviceMapper is the kernel's device mapper, through /dev/mapper/control.
type deviceMapper struct{}

func (deviceMapper) ioctl(cmd uintptr, b []byte) error {
	f, err := os.OpenFile(dmControl, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	req := uintptr(0xC0000000 | dmHeader<<16 | 0xfd<<8 | cmd)
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), req, uintptr(unsafe.Pointer(&b[0]))); e != 0 {
		return e
	}
	return nil
}

func (d deviceMapper) table(name string) ([]target, error) {
	b, err := dmRequest(name, nil, 0, dmBuffer)
	if err != nil {
		return nil, err
	}
	dmLE.PutUint32(b[28:], flagStatus)
	if err := d.ioctl(dmStatus, b); err != nil {
		return nil, fmt.Errorf("device-mapper table: %w", err)
	}
	return dmTargets(b)
}

// reload loads t as the device's inactive table and resumes the device,
// which suspends it, swaps the tables in and resumes it (dmsetup reload,
// then resume).
func (d deviceMapper) reload(name string, t []target) error {
	b, err := dmRequest(name, dmTable(t), len(t), 0)
	if err != nil {
		return err
	}
	if err := d.ioctl(dmLoad, b); err != nil {
		return fmt.Errorf("device-mapper load: %w", err)
	}
	if b, err = dmRequest(name, nil, 0, 0); err != nil {
		return err
	}
	if err := d.ioctl(dmSuspend, b); err != nil {
		return fmt.Errorf("device-mapper resume: %w", err)
	}
	return nil
}
