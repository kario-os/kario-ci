// Package thumbhash writes and reads ThumbHash, Evan Wallace's format for
// a picture's look in about 25 bytes (https://evanw.github.io/thumbhash/):
// its average colour, the first few cosine terms of its luminance, its
// colour and its alpha, and roughly its aspect ratio. An app puts one in
// an image node (ui.Thumb) and the system draws it, blurred, where the
// picture goes until the picture itself is there. This is the format's
// reference algorithm step for step, so what any ThumbHash library makes
// reads the same here, and the other way round.
//
// A hash comes from an app: Parse checks it is whole before anything reads
// it, and drawing one costs the same whatever it holds.
package thumbhash

import (
	"errors"
	"image"
	"image/draw"
	"math"
)

// MaxSide: Encode works on the picture shrunk to fit this square, as the
// format asks (a larger one only takes longer).
const MaxSide = 100

// Encode is img's ThumbHash.
func Encode(img image.Image) []byte {
	w, h, rgba := shrunk(img)
	return encode(w, h, rgba)
}

// shrunk is img fitted into MaxSide square (area averaging, never made
// larger) as straight RGBA. Whole source rows are converted at a time
// (draw's fast paths): a pixel at a time through At allocates a colour
// for each, which takes seconds for a camera's photo.
func shrunk(img image.Image) (int, int, []byte) {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return 1, 1, []byte{0, 0, 0, 0}
	}
	s := min(1, float64(MaxSide)/float64(max(sw, sh)))
	w, h := max(1, int(math.Round(float64(sw)*s))), max(1, int(math.Round(float64(sh)*s)))
	row := image.NewRGBA(image.Rect(0, 0, sw, 1))
	sums := make([]uint64, 5*w)
	out := make([]byte, 4*w*h)
	for y := 0; y < h; y++ {
		clear(sums)
		for yy := y * sh / h; yy < max(y*sh/h+1, (y+1)*sh/h); yy++ {
			draw.Draw(row, row.Rect, img, image.Pt(b.Min.X, b.Min.Y+yy), draw.Src)
			for x := 0; x < w; x++ {
				sum := sums[5*x : 5*x+5 : 5*x+5]
				for xx := x * sw / w; xx < max(x*sw/w+1, (x+1)*sw/w); xx++ {
					p := row.Pix[4*xx : 4*xx+4 : 4*xx+4]
					sum[0], sum[1], sum[2], sum[3], sum[4] = sum[0]+uint64(p[0]), sum[1]+uint64(p[1]), sum[2]+uint64(p[2]), sum[3]+uint64(p[3]), sum[4]+1
				}
			}
		}
		for x := 0; x < w; x++ {
			sum, o := sums[5*x:5*x+5], out[4*(y*w+x):4*(y*w+x)+4]
			if sum[3] > 0 {
				// draw's pixels are premultiplied; the format takes straight alpha.
				o[0], o[1], o[2] = uint8(min(255, sum[0]*255/sum[3])), uint8(min(255, sum[1]*255/sum[3])), uint8(min(255, sum[2]*255/sum[3]))
			}
			o[3] = uint8(sum[3] / sum[4])
		}
	}
	return w, h, out
}

// encode is the reference's rgbaToThumbHash of w × h straight RGBA.
func encode(w, h int, rgba []byte) []byte {
	n := w * h
	var avgR, avgG, avgB, avgA float64
	for i := 0; i < n; i++ {
		alpha := float64(rgba[4*i+3]) / 255
		avgR += alpha / 255 * float64(rgba[4*i])
		avgG += alpha / 255 * float64(rgba[4*i+1])
		avgB += alpha / 255 * float64(rgba[4*i+2])
		avgA += alpha
	}
	if avgA > 0 {
		avgR /= avgA
		avgG /= avgA
		avgB /= avgA
	}
	hasAlpha := avgA < float64(n)
	limit := 7
	if hasAlpha {
		limit = 5
	}
	lx := max(1, round(float64(limit*w)/float64(max(w, h))))
	ly := max(1, round(float64(limit*h)/float64(max(w, h))))
	l, p, q, a := make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n)
	for i := 0; i < n; i++ {
		alpha := float64(rgba[4*i+3]) / 255
		r := avgR*(1-alpha) + alpha/255*float64(rgba[4*i])
		g := avgG*(1-alpha) + alpha/255*float64(rgba[4*i+1])
		b := avgB*(1-alpha) + alpha/255*float64(rgba[4*i+2])
		l[i] = (r + g + b) / 3
		p[i] = (r+g)/2 - b
		q[i] = r - g
		a[i] = alpha
	}
	lDC, lAC, lScale := encodeChannel(l, w, h, max(3, lx), max(3, ly))
	pDC, pAC, pScale := encodeChannel(p, w, h, 3, 3)
	qDC, qAC, qScale := encodeChannel(q, w, h, 3, 3)
	header24 := round(63*lDC) | round(31.5+31.5*pDC)<<6 | round(31.5+31.5*qDC)<<12 | round(31*lScale)<<18
	if hasAlpha {
		header24 |= 1 << 23
	}
	side := lx
	if w > h {
		side = ly
	}
	header16 := side | round(63*pScale)<<3 | round(63*qScale)<<9
	if w > h {
		header16 |= 1 << 15
	}
	hash := []byte{byte(header24), byte(header24 >> 8), byte(header24 >> 16), byte(header16), byte(header16 >> 8)}
	acs := [][]float64{lAC, pAC, qAC}
	if hasAlpha {
		aDC, aAC, aScale := encodeChannel(a, w, h, 5, 5)
		hash = append(hash, byte(round(15*aDC)|round(15*aScale)<<4))
		acs = append(acs, aAC)
	}
	start, i := len(hash), 0
	for _, ac := range acs {
		for _, f := range ac {
			if start+i>>1 == len(hash) {
				hash = append(hash, 0)
			}
			hash[start+i>>1] |= byte(round(15*f) << ((i & 1) << 2))
			i++
		}
	}
	return hash
}

// encodeChannel is channel's cosine transform: the constant term, the
// varying ones (a triangle of the first nx × ny) put into 0 to 1, and what
// they were scaled by.
func encodeChannel(channel []float64, w, h, nx, ny int) (dc float64, ac []float64, scale float64) {
	fx := make([]float64, w)
	for cy := 0; cy < ny; cy++ {
		for cx := 0; cx*ny < nx*(ny-cy); cx++ {
			f := 0.0
			for x := 0; x < w; x++ {
				fx[x] = math.Cos(math.Pi / float64(w) * float64(cx) * (float64(x) + 0.5))
			}
			for y := 0; y < h; y++ {
				fy := math.Cos(math.Pi / float64(h) * float64(cy) * (float64(y) + 0.5))
				for x := 0; x < w; x++ {
					f += channel[x+y*w] * fx[x] * fy
				}
			}
			f /= float64(w * h)
			if cx > 0 || cy > 0 {
				ac = append(ac, f)
				scale = max(scale, math.Abs(f))
			} else {
				dc = f
			}
		}
	}
	if scale > 0 {
		for i := range ac {
			ac[i] = 0.5 + 0.5/scale*ac[i]
		}
	}
	return dc, ac, scale
}

// round is the reference's Math.round, which rounds halves up; it is only
// given values that are not negative, which Go's rounds the same way.
func round(f float64) int { return int(math.Round(f)) }

// first is where a row cy of terms starts: the constant term is apart.
func first(cy int) int {
	if cy == 0 {
		return 1
	}
	return 0
}

// Hash is a parsed ThumbHash.
type Hash struct {
	alpha                  bool
	lx, ly                 int // luminance terms across and down (at least 3)
	ax, ay                 int // the aspect ratio's, as the header has them
	lDC, pDC, qDC, aDC     float64
	lAC, pAC, qAC, aAC     []float64
	lScale, pScale, qScale float64
}

var ErrHash = errors.New("not a ThumbHash")

// Parse reads a ThumbHash. One too short for the terms its header names
// is an error (the reference reads the missing bytes as zeros); bytes
// past them are left alone.
func Parse(b []byte) (*Hash, error) {
	if len(b) < 5 {
		return nil, ErrHash
	}
	header24 := int(b[0]) | int(b[1])<<8 | int(b[2])<<16
	header16 := int(b[3]) | int(b[4])<<8
	h := &Hash{
		lDC:    float64(header24&63) / 63,
		pDC:    float64(header24>>6&63)/31.5 - 1,
		qDC:    float64(header24>>12&63)/31.5 - 1,
		lScale: float64(header24>>18&31) / 31,
		alpha:  header24>>23 != 0,
		pScale: float64(header16>>3&63) / 63,
		qScale: float64(header16>>9&63) / 63,
		aDC:    1,
	}
	long := 7
	if h.alpha {
		long = 5
	}
	h.ax, h.ay = header16&7, long
	if header16>>15 != 0 {
		h.ax, h.ay = long, header16&7
	}
	if h.ax == 0 || h.ay == 0 {
		return nil, ErrHash
	}
	h.lx, h.ly = max(3, h.ax), max(3, h.ay)
	start, aScale := 5, 0.0
	if h.alpha {
		if len(b) < 6 {
			return nil, ErrHash
		}
		start, h.aDC, aScale = 6, float64(b[5]&15)/15, float64(b[5]>>4)/15
	}
	i := 0
	terms := func(nx, ny int, scale float64) []float64 {
		var ac []float64
		for cy := 0; cy < ny; cy++ {
			for cx := first(cy); cx*ny < nx*(ny-cy); cx++ {
				v := 0.0
				if k := start + i>>1; k < len(b) {
					v = float64(b[k]>>((i&1)<<2)&15)/7.5 - 1
				}
				ac = append(ac, v*scale)
				i++
			}
		}
		return ac
	}
	h.lAC = terms(h.lx, h.ly, h.lScale)
	// The colour terms are boosted 1.25 times for what quantising took.
	h.pAC = terms(3, 3, h.pScale*1.25)
	h.qAC = terms(3, 3, h.qScale*1.25)
	if h.alpha {
		h.aAC = terms(5, 5, aScale)
	}
	if start+(i+1)>>1 > len(b) {
		return nil, ErrHash
	}
	return h, nil
}

// Ratio is the picture's aspect ratio (width over height), as roughly as
// the hash has it.
func (h *Hash) Ratio() float64 { return float64(h.ax) / float64(h.ay) }

// RGB is the hash drawn w × ht, 3 bytes a pixel from the top left, over
// black where it is transparent (as the system draws a picture's alpha).
// The reference draws 32 pixels on the long side at Ratio; any size is the
// same picture stretched, so it may take the real picture's ratio.
func (h *Hash) RGB(w, ht int) []byte {
	w, ht = max(1, w), max(1, ht)
	nx, ny := max(h.lx, 3), max(h.ly, 3)
	if h.alpha {
		nx, ny = max(h.lx, 5), max(h.ly, 5)
	}
	fxs, fys := make([]float64, w*nx), make([]float64, ht*ny)
	for x := 0; x < w; x++ {
		for cx := 0; cx < nx; cx++ {
			fxs[x*nx+cx] = math.Cos(math.Pi / float64(w) * (float64(x) + 0.5) * float64(cx))
		}
	}
	for y := 0; y < ht; y++ {
		for cy := 0; cy < ny; cy++ {
			fys[y*ny+cy] = math.Cos(math.Pi / float64(ht) * (float64(y) + 0.5) * float64(cy))
		}
	}
	out := make([]byte, 3*w*ht)
	for y, i := 0, 0; y < ht; y++ {
		fy := fys[y*ny : y*ny+ny]
		for x := 0; x < w; x, i = x+1, i+3 {
			fx := fxs[x*nx : x*nx+nx]
			l, p, q, a := h.lDC, h.pDC, h.qDC, h.aDC
			for cy, j := 0, 0; cy < h.ly; cy++ {
				fy2 := fy[cy] * 2
				for cx := first(cy); cx*h.ly < h.lx*(h.ly-cy); cx, j = cx+1, j+1 {
					l += h.lAC[j] * fx[cx] * fy2
				}
			}
			for cy, j := 0, 0; cy < 3; cy++ {
				fy2 := fy[cy] * 2
				for cx := first(cy); cx < 3-cy; cx, j = cx+1, j+1 {
					f := fx[cx] * fy2
					p += h.pAC[j] * f
					q += h.qAC[j] * f
				}
			}
			if h.alpha {
				for cy, j := 0, 0; cy < 5; cy++ {
					fy2 := fy[cy] * 2
					for cx := first(cy); cx < 5-cy; cx, j = cx+1, j+1 {
						a += h.aAC[j] * fx[cx] * fy2
					}
				}
			}
			b := l - 2.0/3*p
			r := (3*l - b + q) / 2
			g := r - q
			a = math.Max(0, math.Min(1, a))
			out[i] = uint8(math.Max(0, 255*math.Min(1, r)) * a)
			out[i+1] = uint8(math.Max(0, 255*math.Min(1, g)) * a)
			out[i+2] = uint8(math.Max(0, 255*math.Min(1, b)) * a)
		}
	}
	return out
}
