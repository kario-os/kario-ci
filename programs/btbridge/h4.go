package btbridge

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// The H4 packet types (Bluetooth Core, Vol 4, Part A), the first byte of
// every packet on the chip's stream and on VHCI.
const (
	typeCommand = 0x01
	typeACL     = 0x02
	typeSCO     = 0x03
	typeEvent   = 0x04
	typeISO     = 0x05
	typeVendor  = 0xff // VHCI's own packet: the controller's creation
)

// maxFrame is the most VHCI takes in one write, the type byte included
// (the kernel's HCI_MAX_FRAME_SIZE): an ACL or ISO packet of the chip's
// with more than 1023 bytes of data cannot pass.
const maxFrame = 1028

// header is a packet type's header: its size, and where in it the length
// of the data follows, in one byte or two (little-endian), as the
// kernel's hci_h4 reads them.
type header struct{ size, lenAt, lenSize int }

// fromChip are the packets a controller sends.
var fromChip = map[byte]header{
	typeACL:   {4, 2, 2},
	typeSCO:   {3, 2, 1},
	typeEvent: {2, 1, 1},
	typeISO:   {4, 2, 2},
}

// toChip are the packets the host sends.
var toChip = map[byte]bool{typeCommand: true, typeACL: true, typeSCO: true, typeISO: true}

// h4Reader takes whole packets off the chip's byte stream, which splits
// and joins them anyhow.
type h4Reader struct{ r *bufio.Reader }

func newH4Reader(r io.Reader) *h4Reader { return &h4Reader{bufio.NewReaderSize(r, 4096)} }

// next is the stream's next packet, its type byte first. A byte where a
// packet should start that is no packet a controller sends means the
// stream is out of step: H4 has no marker to find the next packet by, so
// it is an error (Android's H4 HAL aborts there too).
func (h *h4Reader) next() ([]byte, error) {
	t, err := h.r.ReadByte()
	if err != nil {
		return nil, err
	}
	hd, ok := fromChip[t]
	if !ok {
		return nil, fmt.Errorf("byte 0x%02x where a packet should start: the chip's stream is out of step", t)
	}
	pkt := make([]byte, 1+hd.size)
	pkt[0] = t
	if _, err := io.ReadFull(h.r, pkt[1:]); err != nil {
		return nil, cut(err)
	}
	n := int(pkt[1+hd.lenAt])
	if hd.lenSize == 2 {
		n = int(binary.LittleEndian.Uint16(pkt[1+hd.lenAt:]))
	}
	pkt = append(pkt, make([]byte, n)...)
	if _, err := io.ReadFull(h.r, pkt[1+hd.size:]); err != nil {
		return nil, cut(err)
	}
	return pkt, nil
}

// cut: the stream ended inside a packet.
func cut(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}
