package thumbhash

import (
	"bytes"
	"encoding/hex"
	"image"
	"image/color"
	"runtime"
	"strings"
	"testing"
)

// The hashes another implementation (go.n16f.net/thumbhash v1.1.0, which
// follows the reference) made of the same pixels, and three pixels of its
// drawing of the first at the reference's size, 32 × 23: a hash made by
// another library reads the same here, and one made here there.
func TestReferenceHashes(t *testing.T) {
	a := image.NewNRGBA(image.Rect(0, 0, 60, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < 60; x++ {
			a.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 4), G: uint8(y * 6), B: uint8(x * y % 256), A: 255})
		}
	}
	want, _ := hex.DecodeString("1d080a25987076777077877688688777b0900bf777")
	if got := Encode(a); !bytes.Equal(got, want) {
		t.Fatalf("opaque: %x, want %x", got, want)
	}
	h, err := Parse(want)
	if err != nil {
		t.Fatal(err)
	}
	if r := h.Ratio(); r != 7.0/5 {
		t.Fatalf("ratio %v", r)
	}
	px := h.RGB(32, 23)
	for _, p := range []struct {
		x, y    int
		r, g, b int
	}{{0, 0, 0, 16, 37}, {31, 0, 243, 5, 90}, {15, 10, 124, 93, 149}} {
		i := 3 * (p.y*32 + p.x)
		for k, v := range []int{p.r, p.g, p.b} {
			if d := int(px[i+k]) - v; d < -1 || d > 1 {
				t.Fatalf("(%d, %d): %v, want %d %d %d", p.x, p.y, px[i:i+3], p.r, p.g, p.b)
			}
		}
	}

	// Alpha: straight values, as the reference takes them.
	raw := make([]byte, 4*30*50)
	for y := 0; y < 50; y++ {
		for x := 0; x < 30; x++ {
			i := 4 * (y*30 + x)
			raw[i], raw[i+1], raw[i+2] = 200, uint8(x*8), uint8(y*5)
			if (x-15)*(x-15)+(y-25)*(y-25) < 144 {
				raw[i+3] = 255
			}
		}
	}
	want, _ = hex.DecodeString("2599820b0434908489ee77907ef7768737688778808aa7")
	if got := encode(30, 50, raw); !bytes.Equal(got, want) {
		t.Fatalf("alpha: %x, want %x", got, want)
	}
	if h, err = Parse(want); err != nil || h.Ratio() != 3.0/5 {
		t.Fatalf("alpha: %v %v", h, err)
	}
	// Transparent corners are drawn over black.
	if px := h.RGB(30, 50); px[0] > 8 || px[1] > 8 || px[2] > 8 {
		t.Fatalf("a transparent corner: %v", px[:3])
	}
}

// Every hash Encode makes parses; one cut short, or naming no terms
// across or down, does not; one a byte longer reads the same.
func TestParse(t *testing.T) {
	for _, size := range [][2]int{{1, 1}, {100, 3}, {3, 100}, {64, 64}, {640, 480}} {
		img := image.NewNRGBA(image.Rect(0, 0, size[0], size[1]))
		for i := range img.Pix {
			img.Pix[i] = uint8(i * 7)
		}
		hash := Encode(img)
		if _, err := Parse(hash); err != nil {
			t.Fatalf("%v: %x: %v", size, hash, err)
		}
		if _, err := Parse(hash[:len(hash)-1]); err == nil {
			t.Fatalf("%v: one byte short parsed", size)
		}
		h1, _ := Parse(hash)
		h2, err := Parse(append(append([]byte{}, hash...), 0xff))
		if err != nil || !bytes.Equal(h1.RGB(8, 8), h2.RGB(8, 8)) {
			t.Fatalf("%v: a byte more: %v", size, err)
		}
	}
	for _, bad := range []string{"", "00", "1d080a2598", "1d080a2500", "1d080a2000" + strings.Repeat("77", 30)} {
		b, _ := hex.DecodeString(bad)
		if _, err := Parse(b); err == nil {
			t.Fatalf("%q parsed", bad)
		}
	}
}

// A camera's photo is shrunk before the transform, by whole rows, and its
// hash is that of the shrunk picture. Counted, not timed (under the race
// detector on a busy host the right Encode took 6 s): the transform of
// every pixel would allocate hundreds of megabytes, a colour per pixel
// through At millions of times; the right one a few dozen, under 1 MB.
func TestEncodeShrinks(t *testing.T) {
	big := image.NewYCbCr(image.Rect(0, 0, 4000, 3000), image.YCbCrSubsampleRatio420)
	for i := range big.Y {
		big.Y[i] = uint8(i % 251)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	hash := Encode(big)
	runtime.ReadMemStats(&after)
	if n, b := after.Mallocs-before.Mallocs, after.TotalAlloc-before.TotalAlloc; n > 1000 || b > 4<<20 {
		t.Fatalf("encoding a 4000x3000 picture: %d allocations, %d bytes", n, b)
	}
	h, err := Parse(hash)
	if err != nil || h.Ratio() != 7.0/5 {
		t.Fatalf("%x: %v", hash, err)
	}
	w, ht, rgba := shrunk(big)
	if w != 100 || ht != 75 {
		t.Fatalf("shrunk to %dx%d", w, ht)
	}
	if want := encode(w, ht, rgba); !bytes.Equal(hash, want) {
		t.Fatalf("%x, the shrunk picture's is %x", hash, want)
	}
}
