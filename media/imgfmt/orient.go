package imgfmt

import (
	"encoding/binary"
	"image"
)

// Orient is how a picture's stored pixels are turned to be seen upright:
// mirrored left to right first (Flip), then turned Turn quarter turns
// clockwise. Its zero value leaves them as they are.
type Orient struct {
	Flip bool
	Turn int
}

// EXIF is the Orient of EXIF's orientation tag n (1 to 8; any other is 1).
func EXIF(n int) Orient {
	switch n {
	case 2:
		return Orient{Flip: true}
	case 3:
		return Orient{Turn: 2}
	case 4:
		return Orient{Flip: true, Turn: 2}
	case 5:
		return Orient{Flip: true, Turn: 3}
	case 6:
		return Orient{Turn: 1}
	case 7:
		return Orient{Flip: true, Turn: 1}
	case 8:
		return Orient{Turn: 3}
	}
	return Orient{}
}

// rotate is o, then turned cw quarter turns clockwise.
func (o Orient) rotate(cw int) Orient {
	return Orient{Flip: o.Flip, Turn: ((o.Turn+cw)%4 + 4) % 4}
}

// mirror is o, then mirrored: left to right, or top to bottom when
// vertical (a mirror left to right turned half a turn).
func (o Orient) mirror(vertical bool) Orient {
	m := Orient{Flip: !o.Flip, Turn: (4 - o.Turn) % 4}
	if vertical {
		m = m.rotate(2)
	}
	return m
}

// Size is the upright size of a picture stored w × h.
func (o Orient) Size(w, h int) (int, int) {
	if o.Turn%2 == 1 {
		return h, w
	}
	return w, h
}

// Apply is img turned upright: img itself when o leaves it as it is.
func (o Orient) Apply(img *image.RGBA) *image.RGBA {
	if o == (Orient{}) {
		return img
	}
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	w, h := o.Size(sw, sh)
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < sh; y++ {
		row := img.Pix[img.PixOffset(b.Min.X, b.Min.Y+y):]
		for x := 0; x < sw; x++ {
			fx := x
			if o.Flip {
				fx = sw - 1 - x
			}
			var dx, dy int
			switch o.Turn {
			case 0:
				dx, dy = fx, y
			case 1:
				dx, dy = sh-1-y, fx
			case 2:
				dx, dy = sw-1-fx, sh-1-y
			case 3:
				dx, dy = y, sw-1-fx
			}
			copy(out.Pix[out.PixOffset(dx, dy):out.PixOffset(dx, dy)+4], row[4*x:4*x+4])
		}
	}
	return out
}

// exifScan bounds how far into a JPEG JPEGOrientation looks for EXIF: its
// APP1 segment comes before the frame, within the first 64 KB.
const exifScan = 64 << 10

// JPEGOrientation is the EXIF orientation of the JPEG that starts with
// head (its first 64 KB will do): 1, upright as stored, when it has none.
func JPEGOrientation(head []byte) int {
	head = head[:min(len(head), exifScan)]
	if len(head) < 4 || head[0] != 0xff || head[1] != 0xd8 {
		return 1
	}
	for i := 2; i+4 <= len(head); {
		if head[i] != 0xff {
			return 1
		}
		marker := head[i+1]
		switch {
		case marker == 0xff:
			i++
			continue
		case marker == 0xda || marker == 0xd9:
			return 1
		case marker >= 0xd0 && marker <= 0xd7 || marker == 0x01:
			i += 2
			continue
		}
		n := int(binary.BigEndian.Uint16(head[i+2:]))
		if n < 2 || i+2+n > len(head) {
			return 1
		}
		seg := head[i+4 : i+2+n]
		if marker == 0xe1 && len(seg) > 6 && string(seg[:6]) == "Exif\x00\x00" {
			if o := tiffOrientation(seg[6:]); o != 0 {
				return o
			}
		}
		i += 2 + n
	}
	return 1
}

// tiffOrientation is the orientation tag (0x0112) of a TIFF header's first
// IFD; 0 when it has none.
func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 0
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 0
	}
	off := int(bo.Uint32(t[4:]))
	if off < 8 || off+2 > len(t) {
		return 0
	}
	n := int(bo.Uint16(t[off:]))
	for e := off + 2; n > 0 && e+12 <= len(t); n, e = n-1, e+12 {
		if bo.Uint16(t[e:]) == 0x0112 && bo.Uint16(t[e+2:]) == 3 {
			if v := int(bo.Uint16(t[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 0
		}
	}
	return 0
}
