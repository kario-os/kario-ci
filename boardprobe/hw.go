package boardprobe

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Hardware is what the probe cannot do by reading and writing files.
type Hardware interface {
	// Ask reads one byte from the chip at addr on I2C adapter bus
	// (/dev/i2c-<bus>): nil when it answered.
	Ask(bus, addr int) error
	// Controls are the names of an ALSA card's controls.
	Controls(card int) ([]string, error)
	// Services are the servers QRTR's name service knows.
	Services() ([]Service, error)
	// Revision asks the QMI DMS service at node:port for the modem's
	// firmware revision.
	Revision(node, port uint32) (string, error)
	// Clocks are CLOCK_MONOTONIC and CLOCK_BOOTTIME, whose difference grows
	// by the time suspended.
	Clocks() (mono, boot time.Duration)
	// Suspend writes state to /sys/power/state, which returns after the
	// resume.
	Suspend(state string) error
	// ReadDirect reads a block of the disk dev past the page cache.
	ReadDirect(dev string) error
}

// Service is a QRTR server: a QMI service on a node and port.
type Service struct {
	Service, Version, Instance, Node, Port uint32
}

// QMI services by number, as ModemManager's libqmi names them.
var qmiNames = map[uint32]string{
	1: "WDS", 2: "DMS", 3: "NAS", 4: "QOS", 5: "WMS", 9: "VOICE", 10: "CAT", 11: "UIM", 12: "PBM",
	16: "LOC", 26: "WDA", 36: "PDC", 42: "DSD", 43: "SSCTL", 49: "IMSA", 64: "SERVREG_LOC", 66: "SERVREG_NOTIF",
}

// modemServices are what telephonyd's ModemManager needs of the modem:
// data, the device, the network, SMS, calls, the SIM.
var modemServices = []uint32{1, 2, 3, 5, 9, 11}

func (s Service) String() string {
	name := qmiNames[s.Service]
	if name == "" {
		name = "service"
	}
	return fmt.Sprintf("%s %d v%d", name, s.Service, s.Version)
}

// QRTR's name service: its control packets' commands.
const (
	qrtrNewServer = 4
	qrtrNewLookup = 10
)

// lookupPacket asks QRTR's name service for every server it knows.
func lookupPacket() []byte {
	b := make([]byte, 20)
	binary.LittleEndian.PutUint32(b, qrtrNewLookup)
	return b
}

// parseServer reads a control packet of QRTR's name service: a server
// (ok), or the all-zero one that ends the list (end).
func parseServer(b []byte) (s Service, ok, end bool) {
	if len(b) < 20 || binary.LittleEndian.Uint32(b) != qrtrNewServer {
		return s, false, false
	}
	svc, inst := binary.LittleEndian.Uint32(b[4:]), binary.LittleEndian.Uint32(b[8:])
	node, port := binary.LittleEndian.Uint32(b[12:]), binary.LittleEndian.Uint32(b[16:])
	if svc == 0 && inst == 0 && node == 0 && port == 0 {
		return s, false, true
	}
	return Service{Service: svc, Version: inst & 0xff, Instance: inst >> 8, Node: node, Port: port}, true, false
}

// QMI over QRTR: a message is its type, transaction, message id and
// length (little-endian), then its TLVs.
const (
	qmiRequest        = 0
	qmiResponse       = 2
	qmiDMSGetRevision = 0x0023
)

func qmiMessage(typ byte, txn, msg uint16, tlvs []byte) []byte {
	b := []byte{typ, 0, 0, 0, 0, 0, 0}
	binary.LittleEndian.PutUint16(b[1:], txn)
	binary.LittleEndian.PutUint16(b[3:], msg)
	binary.LittleEndian.PutUint16(b[5:], uint16(len(tlvs)))
	return append(b, tlvs...)
}

// parseRevision reads DMS Get Revision's response to txn: the revision
// (TLV 1) or the error its result (TLV 2) gives; mine is false for
// another message.
func parseRevision(b []byte, txn uint16) (rev string, mine bool, err error) {
	if len(b) < 7 || b[0] != qmiResponse || binary.LittleEndian.Uint16(b[1:]) != txn ||
		binary.LittleEndian.Uint16(b[3:]) != qmiDMSGetRevision {
		return "", false, nil
	}
	tlvs := b[7:]
	if n := int(binary.LittleEndian.Uint16(b[5:])); n < len(tlvs) {
		tlvs = tlvs[:n]
	}
	found := false
	for len(tlvs) >= 3 {
		typ, n := tlvs[0], int(binary.LittleEndian.Uint16(tlvs[1:]))
		if 3+n > len(tlvs) {
			return "", true, errors.New("a cut TLV")
		}
		v := tlvs[3 : 3+n]
		switch {
		case typ == 2 && n >= 4:
			if res, code := binary.LittleEndian.Uint16(v), binary.LittleEndian.Uint16(v[2:]); res != 0 {
				return "", true, fmt.Errorf("QMI error 0x%02x", code)
			}
		case typ == 1:
			rev, found = strings.TrimRight(string(v), "\x00"), true
		}
		tlvs = tlvs[3+n:]
	}
	if !found {
		return "", true, errors.New("no revision in the response")
	}
	return rev, true, nil
}
