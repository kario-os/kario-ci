package shell

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/draw"
	"io"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/statefile"
)

// A stored thumbnail is the pixels a surface takes, so showing one is a
// read and a copy, not a PNG to decode (docs/19-core-apps.md §2.1: 3 ms
// on a PC for a 240 px one, against 0.1 ms):
//
//	header (16 bytes, little endian): "KTHUMB", the version (1), width,
//	height (uint16 each), the pixels' CRC-32C (uint32)
//	width × height × 3 bytes of RGB, rows top down
//
// It is stored as large as a cell of the photo grids with the fewest
// columns on the screen (Core.thumbStore: 160 px on one 480 px wide, at
// most 240), so it shows uncut there, and cut from the 240 px one: cells
// keep the pixels they had. A file of another version, cut short or
// damaged reads as missing and the thumbnail is made again. Thumbnails
// stored before (<id>.png, 240 px) move over when first read: written in
// this form, the PNG removed.
const (
	thumbMagic   = "KTHUMB"
	thumbVersion = 1
	thumbHeader  = 16
	thumbExt     = ".thumb"
	maxThumbFile = thumbHeader + 3*thumbSide*thumbSide
)

var (
	crc32c   = crc32.MakeTable(crc32.Castagnoli)
	errThumb = errors.New("not a thumbnail of this version")
)

func encodeThumb(f *media.Frame) []byte {
	b := make([]byte, thumbHeader+len(f.Pix))
	copy(b, thumbMagic)
	binary.LittleEndian.PutUint16(b[6:], thumbVersion)
	binary.LittleEndian.PutUint16(b[8:], uint16(f.W))
	binary.LittleEndian.PutUint16(b[10:], uint16(f.H))
	binary.LittleEndian.PutUint32(b[12:], crc32.Checksum(f.Pix, crc32c))
	copy(b[thumbHeader:], f.Pix)
	return b
}

// decodeThumb is the picture in b, whose pixels it shares.
func decodeThumb(b []byte) (*media.Frame, error) {
	if len(b) < thumbHeader || string(b[:6]) != thumbMagic || binary.LittleEndian.Uint16(b[6:]) != thumbVersion {
		return nil, errThumb
	}
	w, h := int(binary.LittleEndian.Uint16(b[8:])), int(binary.LittleEndian.Uint16(b[10:]))
	pix := b[thumbHeader:]
	if w == 0 || h == 0 || len(pix) != 3*w*h || crc32.Checksum(pix, crc32c) != binary.LittleEndian.Uint32(b[12:]) {
		return nil, errThumb
	}
	return &media.Frame{W: w, H: h, Pix: pix}, nil
}

func readThumb(path string) (*media.Frame, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() > maxThumbFile {
		return nil, errThumb
	}
	b := make([]byte, st.Size())
	if _, err := io.ReadFull(f, b); err != nil {
		return nil, err
	}
	return decodeThumb(b)
}

// legacyThumb is where the thumbnail stored at thumb was kept as a PNG.
func legacyThumb(thumb string) string { return strings.TrimSuffix(thumb, thumbExt) + ".png" }

// thumbWrite is a thumbnail to store at path, and the file it replaces.
type thumbWrite struct {
	path, old string
	f         *media.Frame
}

func (w thumbWrite) do() {
	if statefile.Write(w.path, encodeThumb(w.f), 0o600) == nil && w.old != "" {
		_ = os.Remove(w.old)
	}
}

// findThumb is the thumbnail stored at thumb; when it is missing,
// unreadable or narrower than minW (a wider cell, older ones), the PNG
// stored before it or, failing that, one made again from the photo (none
// without one: a video's; nor while fails has it as no picture), as large
// as side, with the write that stores it. It reads files alone, so it runs
// off the loop.
func findThumb(thumb, photo string, fails *photoFails, minW, side int) (*media.Frame, *thumbWrite) {
	if f, err := readThumb(thumb); err == nil && f.W >= minW {
		return f, nil
	}
	old := legacyThumb(thumb)
	if raw, err := os.ReadFile(old); err == nil {
		if img, _, err := image.Decode(bytes.NewReader(raw)); err == nil && img.Bounds().Dx() >= minW {
			rgba, ok := img.(*image.RGBA)
			if !ok {
				rgba = image.NewRGBA(img.Bounds())
				draw.Draw(rgba, rgba.Rect, img, img.Bounds().Min, draw.Src)
			}
			f := rgbFrame(rgba)
			if f.W > side && f.H > side {
				f = scaleCropRGB(f, side, side)
			}
			return f, &thumbWrite{path: thumb, old: old, f: f}
		}
	}
	if photo == "" {
		return nil, nil
	}
	img, err := fails.decode(photo, thumbSide, thumbSide)
	if err != nil {
		return nil, nil
	}
	f := thumbOf(img, side)
	return f, &thumbWrite{path: thumb, old: old, f: f}
}

// thumbOf is the thumbnail of a picture, side × side: the 240 px one cut
// to side.
func thumbOf(img image.Image, side int) *media.Frame {
	return scaleCropRGB(rgbFrame(scaleCrop(img, thumbSide, thumbSide)), side, side)
}

// loadThumb is findThumb, what it made stored at once.
func loadThumb(thumb, photo string, fails *photoFails, minW, side int) *media.Frame {
	f, w := findThumb(thumb, photo, fails, minW, side)
	if w != nil {
		w.do()
	}
	return f
}

// rgbFrame is an opaque picture's RGB.
func rgbFrame(img *image.RGBA) *media.Frame {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	f := media.NewFrame(w, h)
	for y := range h {
		src, dst := img.Pix[img.PixOffset(img.Rect.Min.X, img.Rect.Min.Y+y):][:4*w], f.Pix[3*w*y:][:3*w]
		for x := range w {
			dst[3*x], dst[3*x+1], dst[3*x+2] = src[4*x], src[4*x+1], src[4*x+2]
		}
	}
	return f
}

// frameRGBA is f as an opaque picture.
func frameRGBA(f *media.Frame) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, f.W, f.H))
	for i := range f.W * f.H {
		img.Pix[4*i], img.Pix[4*i+1], img.Pix[4*i+2], img.Pix[4*i+3] = f.Pix[3*i], f.Pix[3*i+1], f.Pix[3*i+2], 255
	}
	return img
}

// scaleCropRGB is scaleCrop of an RGB picture, to the same pixels: a
// grid's cells look as they did when they were cut from the PNG. The
// rows under a cell are summed first, then the columns, and the sums
// divided by multiplying (exact while 255·n² < 2³²): 0.6 ms from 240 px
// to 160 on a PC, against 1.0 a cell at a time.
func scaleCropRGB(f *media.Frame, w, h int) *media.Frame {
	if f.W == w && f.H == h {
		return f
	}
	sw, sh := float64(f.W), float64(f.H)
	s := math.Max(float64(w)/sw, float64(h)/sh)
	ox, oy := (sw-float64(w)/s)/2, (sh-float64(h)/s)/2
	out := media.NewFrame(w, h)
	cols := make([]int, w+1)
	for x := range cols {
		cols[x] = int(ox + float64(x)/s)
	}
	// at[from[x]:from[x+1]]: the offsets in a row of column x's pixels.
	last, stride := f.W-1, 3*f.W
	from, at := make([]int32, w+1), make([]int32, 0, w+1)
	for x := range w {
		from[x] = int32(len(at))
		for xx := cols[x]; xx <= max(cols[x], cols[x+1]-1); xx++ {
			at = append(at, int32(3*min(xx, last)))
		}
	}
	from[w] = int32(len(at))
	lo, hi := int(slices.Min(at)), int(slices.Max(at))+3
	sums := make([]uint32, stride)
	var recip []uint64
	for y := range h {
		y0, y1 := int(oy+float64(y)/s), int(oy+float64(y+1)/s)
		acc := sums[lo:hi]
		clear(acc)
		rows := 0
		for yy := y0; yy <= max(y0, y1-1); yy++ {
			rows++
			row := f.Pix[stride*min(yy, f.H-1):][lo:hi]
			for i, v := range row[:len(acc)] {
				acc[i] += uint32(v)
			}
		}
		o := out.Pix[3*w*y:][:3*w]
		for x := range w {
			var r, g, b uint32
			for _, i := range at[from[x]:from[x+1]] {
				p := sums[i:][:3]
				r, g, b = r+p[0], g+p[1], b+p[2]
			}
			n := rows * int(from[x+1]-from[x])
			if n >= 4096 {
				o[3*x], o[3*x+1], o[3*x+2] = uint8(r/uint32(n)), uint8(g/uint32(n)), uint8(b/uint32(n))
				continue
			}
			for len(recip) <= n {
				recip = append(recip, 1<<32/uint64(max(len(recip), 1))+1)
			}
			m := recip[n]
			o[3*x], o[3*x+1], o[3*x+2] = uint8(uint64(r)*m>>32), uint8(uint64(g)*m>>32), uint8(uint64(b)*m>>32)
		}
	}
	return out
}

// frameSurface publishes f once in a new surface.
func frameSurface(f *media.Frame) (*media.Surface, error) {
	surf, err := media.NewSurface(f.W, f.H)
	if err != nil {
		return nil, err
	}
	surf.Publish(&media.Frame{W: f.W, H: f.H, Seq: 1, Pix: f.Pix})
	return surf, nil
}
