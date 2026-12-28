// Package imgfmt reads what the album needs of a picture before any pixel
// of it is decoded: its format, its size and how it is turned to be seen
// upright (JPEG's EXIF orientation, HEIF's irot and imir), and hands the
// coded tiles of a HEIF or AVIF image to a decoder as a plain HEVC or AV1
// stream. It is Go: the containers are read where a bug cannot run code,
// and the codecs, C, run in the decoders' sandbox (media/decoder) on what
// it hands them alone.
package imgfmt

import (
	"bytes"
	"encoding/binary"
)

// Format is a picture's file format.
type Format string

const (
	JPEG Format = "jpeg"
	PNG  Format = "png"
	GIF  Format = "gif"
	WebP Format = "webp"
	BMP  Format = "bmp"
	// HEIF is an ISO base media file of still images: HEIC (HEVC) or AVIF
	// (AV1); which one its primary item says (ParseHEIF).
	HEIF Format = "heif"
)

// heifBrands are the ftyp brands of HEIF and AVIF stills and sequences.
var heifBrands = map[string]bool{"heic": true, "heix": true, "heim": true, "heis": true, "hevc": true, "hevx": true,
	"mif1": true, "msf1": true, "avif": true, "avis": true}

// Sniff is the format of a file that starts with head (its first 32
// bytes, more for a HEIF file listing many brands); "" for none of them.
func Sniff(head []byte) Format {
	switch {
	case bytes.HasPrefix(head, []byte("\xff\xd8")):
		return JPEG
	case bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")):
		return PNG
	case bytes.HasPrefix(head, []byte("GIF87a")) || bytes.HasPrefix(head, []byte("GIF89a")):
		return GIF
	case len(head) >= 16 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		return WebP
	case len(head) >= 18 && string(head[:2]) == "BM":
		// The DIB header's size: BITMAPCOREHEADER to BITMAPV5HEADER.
		switch binary.LittleEndian.Uint32(head[14:]) {
		case 12, 40, 52, 56, 108, 124:
			return BMP
		}
	case len(head) >= 16 && string(head[4:8]) == "ftyp":
		end := min(len(head), int(binary.BigEndian.Uint32(head)))
		if heifBrands[string(head[8:12])] {
			return HEIF
		}
		for i := 16; i+4 <= end; i += 4 {
			if heifBrands[string(head[i:i+4])] {
				return HEIF
			}
		}
	}
	return ""
}
