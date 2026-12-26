package btbridge

import (
	"encoding/binary"
	"fmt"
	"io"
)

// primary asks VHCI for an ordinary controller (HCI_PRIMARY), without
// bit 6 (it waits for an external configuration) or bit 7 (BlueZ leaves
// a raw device alone).
const primary = 0x00

// readSize holds any packet VHCI gives: one read is one packet, cut to
// the reader's buffer.
const readSize = 1<<16 + 8

// create asks VHCI for the controller and returns its index (hci<index>).
// The request must be the first write on /dev/vhci, within a second of
// its open, or the kernel makes a controller by itself. The answer is
// VHCI's own packet: 0xff, the request's opcode, the index (two bytes,
// little-endian).
func create(v io.ReadWriter) (int, error) {
	if _, err := v.Write([]byte{typeVendor, primary}); err != nil {
		return 0, fmt.Errorf("creating the controller: %w", err)
	}
	b := make([]byte, readSize)
	n, err := v.Read(b)
	if err != nil {
		return 0, fmt.Errorf("creating the controller: %w", err)
	}
	if n != 4 || b[0] != typeVendor || b[1] != primary {
		return 0, fmt.Errorf("creating the controller: VHCI answered % x", b[:min(n, 16)])
	}
	return int(binary.LittleEndian.Uint16(b[2:4])), nil
}
