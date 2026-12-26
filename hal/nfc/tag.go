package nfc

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Reading a tag's NDEF message through a controller that keeps the tag
// it read (Exchanger): an NFC Forum Type 2 tag (NTAG21x, MIFARE
// Ultralight: stickers and posters) by its READ command, a Type 4 tag
// (DESFire, NTAG 424 and other ISO-DEP cards with the NDEF application)
// by the NDEF application's files. MIFARE Classic, Type 1, 3 and 5 tags
// are not read.

var ErrNoNDEF = errors.New("the tag holds no NDEF message")

// MaxNDEF is the longest message read (an NTAG216 holds 868 bytes).
const MaxNDEF = 8192

// ReadNDEF is the NDEF message of the tag t, the one x keeps; ErrNoNDEF
// for a tag without one or of a kind not read.
func ReadNDEF(x Exchanger, t Tag) ([]byte, error) {
	switch {
	case t.ISODep:
		return readType4(x)
	case t.SAK == 0x00:
		return readType2(x)
	}
	return nil, ErrNoNDEF
}

// t2ACK is a Type 2 tag's 4-bit ACK; its other 4-bit answers are NACKs.
const t2ACK = 0x0A

// t2Read is the Type 2 READ of 16 bytes from page.
func t2Read(x Exchanger, page int) ([]byte, error) {
	if page > 0xFF {
		return nil, fmt.Errorf("type 2 tag: page %d is past the first sector", page)
	}
	r, err := x.Exchange([]byte{0x30, byte(page)})
	switch {
	case err != nil:
		return nil, fmt.Errorf("type 2 tag: READ %d: %w", page, err)
	case len(r) == 1 && r[0] != t2ACK:
		return nil, fmt.Errorf("type 2 tag: READ %d: NACK %X", page, r[0])
	case len(r) != 16:
		return nil, fmt.Errorf("type 2 tag: READ %d answered %X", page, r)
	}
	return r, nil
}

// readType2: the capability container in page 3, then the TLVs of the
// data area from page 4 to the NDEF message TLV (lock and memory control
// TLVs skipped; a tag whose reserved areas sit inside its NDEF message,
// which no NTAG21x has, reads wrong).
func readType2(x Exchanger) ([]byte, error) {
	r, err := t2Read(x, 3)
	if err != nil {
		return nil, err
	}
	if r[0] != 0xE1 || r[1]>>4 != 1 || r[3]>>4 != 0 {
		return nil, ErrNoNDEF
	}
	size, data, page := int(r[2])*8, r[4:], 7
	need := func(n int) error {
		if n > size {
			return ErrNoNDEF
		}
		for len(data) < n {
			r, err := t2Read(x, page)
			if err != nil {
				return err
			}
			data, page = append(data, r...), page+4
		}
		return nil
	}
	for pos := 0; ; {
		if err := need(pos + 1); err != nil {
			return nil, err
		}
		switch data[pos] {
		case 0x00:
			pos++
			continue
		case 0xFE:
			return nil, ErrNoNDEF
		}
		if err := need(pos + 2); err != nil {
			return nil, err
		}
		n, hdr := int(data[pos+1]), 2
		if n == 0xFF {
			if err := need(pos + 4); err != nil {
				return nil, err
			}
			n, hdr = int(binary.BigEndian.Uint16(data[pos+2:])), 4
		}
		if data[pos] == 0x03 {
			if n == 0 {
				return nil, ErrNoNDEF
			}
			if n > MaxNDEF {
				return nil, fmt.Errorf("type 2 tag: an NDEF message of %d bytes", n)
			}
			if err := need(pos + hdr + n); err != nil {
				return nil, err
			}
			return clip(data[pos+hdr : pos+hdr+n]), nil
		}
		pos += hdr + n
	}
}

var (
	ndefAID    = []byte{0xD2, 0x76, 0x00, 0x00, 0x85, 0x01, 0x01}
	ndefCCFile = []byte{0xE1, 0x03}
)

// t4 sends an APDU and is its data, an error unless it ends in 9000.
func t4(x Exchanger, apdu []byte) ([]byte, error) {
	r, err := x.Exchange(apdu)
	if err != nil {
		return nil, fmt.Errorf("type 4 tag: %X: %w", apdu[:4], err)
	}
	if SW(r) != 0x9000 {
		return nil, fmt.Errorf("type 4 tag: %X answered %04X", apdu[:4], SW(r))
	}
	return r[:len(r)-2], nil
}

func t4SelectFile(fid []byte) []byte {
	return append([]byte{0x00, 0xA4, 0x00, 0x0C, 0x02}, fid...)
}

func t4ReadBinary(off, n int) []byte {
	return []byte{0x00, 0xB0, byte(off >> 8), byte(off), byte(n)}
}

// readType4 (Type 4 Tag 2.0): SELECT the NDEF application and its
// capability container file, the NDEF file it names, its length (NLEN),
// then the message in reads as long as the tag takes (MLe).
func readType4(x Exchanger) ([]byte, error) {
	for _, apdu := range [][]byte{Select(ndefAID), t4SelectFile(ndefCCFile)} {
		if r, err := x.Exchange(apdu); err != nil {
			return nil, fmt.Errorf("type 4 tag: %X: %w", apdu[:4], err)
		} else if SW(r) != 0x9000 {
			return nil, ErrNoNDEF
		}
	}
	cc, err := t4(x, t4ReadBinary(0, 15))
	if err != nil {
		return nil, err
	}
	if len(cc) < 15 || cc[7] != 0x04 || cc[8] != 0x06 || cc[13] != 0x00 {
		return nil, ErrNoNDEF
	}
	mle, fid, max := int(binary.BigEndian.Uint16(cc[3:])), cc[9:11], int(binary.BigEndian.Uint16(cc[11:]))
	if mle < 0x0F {
		return nil, fmt.Errorf("type 4 tag: MLe %d", mle)
	}
	mle = min(mle, 0xFF)
	if _, err := t4(x, t4SelectFile(fid)); err != nil {
		return nil, err
	}
	r, err := t4(x, t4ReadBinary(0, 2))
	if err != nil {
		return nil, err
	}
	if len(r) != 2 {
		return nil, fmt.Errorf("type 4 tag: an NLEN of %d bytes", len(r))
	}
	n := int(binary.BigEndian.Uint16(r))
	switch {
	case n == 0:
		return nil, ErrNoNDEF
	case n > max-2 || n > MaxNDEF:
		return nil, fmt.Errorf("type 4 tag: an NDEF message of %d bytes in a file of %d", n, max)
	}
	msg := make([]byte, 0, n)
	for len(msg) < n {
		r, err := t4(x, t4ReadBinary(2+len(msg), min(mle, n-len(msg))))
		if err != nil {
			return nil, err
		}
		if len(r) == 0 || len(r) > n-len(msg) {
			return nil, fmt.Errorf("type 4 tag: READ BINARY answered %d bytes", len(r))
		}
		msg = append(msg, r...)
	}
	return msg, nil
}
