package imgfmt

import (
	"encoding/binary"
	"errors"
)

// ErrWebP is a file that is no WebP picture this package reads.
var ErrWebP = errors.New("not a WebP picture")

// WebPHeader is the canvas of the WebP file starting with head (its first
// 30 bytes) and whether it is animated.
func WebPHeader(head []byte) (w, h int, animated bool, err error) {
	if len(head) < 30 || string(head[:4]) != "RIFF" || string(head[8:12]) != "WEBP" {
		return 0, 0, false, ErrWebP
	}
	d := head[20:]
	switch string(head[12:16]) {
	case "VP8 ":
		if d[3] != 0x9d || d[4] != 0x01 || d[5] != 0x2a {
			return 0, 0, false, ErrWebP
		}
		w, h = int(binary.LittleEndian.Uint16(d[6:])&0x3fff), int(binary.LittleEndian.Uint16(d[8:])&0x3fff)
	case "VP8L":
		if d[0] != 0x2f {
			return 0, 0, false, ErrWebP
		}
		v := binary.LittleEndian.Uint32(d[1:])
		w, h = int(v&0x3fff)+1, int(v>>14&0x3fff)+1
	case "VP8X":
		animated = d[0]&0x02 != 0
		w, h = int(u24(d[4:]))+1, int(u24(d[7:]))+1
	default:
		return 0, 0, false, ErrWebP
	}
	if w <= 0 || h <= 0 {
		return 0, 0, false, ErrWebP
	}
	return w, h, animated, nil
}

func u24(b []byte) uint32 { return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 }

func le32(n int) []byte { return binary.LittleEndian.AppendUint32(nil, uint32(n)) }

// WebPFirstFrame is the first frame of the animated WebP raw as a still
// WebP a decoder of stills reads (golang.org/x/image/webp), and where it
// goes on the canvas.
func WebPFirstFrame(raw []byte) (still []byte, x, y int, err error) {
	if len(raw) < 12 || string(raw[:4]) != "RIFF" || string(raw[8:12]) != "WEBP" {
		return nil, 0, 0, ErrWebP
	}
	for c := raw[12:]; len(c) >= 8; {
		n := int(binary.LittleEndian.Uint32(c[4:]))
		if n < 0 || n > len(c)-8 {
			return nil, 0, 0, ErrWebP
		}
		typ, d := string(c[:4]), c[8:8+n]
		c = c[min(len(c), 8+n+n&1):]
		if typ != "ANMF" {
			continue
		}
		if len(d) < 16 {
			return nil, 0, 0, ErrWebP
		}
		x, y = 2*int(u24(d)), 2*int(u24(d[3:]))
		fw, fh := int(u24(d[6:]))+1, int(u24(d[9:]))+1
		var alph, bits []byte
		var kind string
		for f := d[16:]; len(f) >= 8; {
			m := int(binary.LittleEndian.Uint32(f[4:]))
			if m < 0 || m > len(f)-8 {
				return nil, 0, 0, ErrWebP
			}
			sub := f[:8+m]
			switch string(f[:4]) {
			case "ALPH":
				alph = sub
			case "VP8 ", "VP8L":
				kind, bits = string(f[:4]), sub
			}
			f = f[min(len(f), 8+m+m&1):]
		}
		if bits == nil {
			return nil, 0, 0, ErrWebP
		}
		var body []byte
		if kind == "VP8 " && alph != nil {
			vp8x := append([]byte("VP8X"), le32(10)...)
			vp8x = append(vp8x, 0x10, 0, 0, 0)
			vp8x = append(vp8x, byte(fw-1), byte((fw-1)>>8), byte((fw-1)>>16), byte(fh-1), byte((fh-1)>>8), byte((fh-1)>>16))
			body = append(vp8x, pad(alph)...)
		}
		body = append(body, pad(bits)...)
		still = append(append(append([]byte("RIFF"), le32(4+len(body))...), "WEBP"...), body...)
		return still, x, y, nil
	}
	return nil, 0, 0, ErrWebP
}

// pad is a chunk padded to an even length.
func pad(chunk []byte) []byte {
	if len(chunk)%2 == 1 {
		return append(append([]byte(nil), chunk...), 0)
	}
	return chunk
}
