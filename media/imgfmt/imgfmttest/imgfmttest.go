// Package imgfmttest makes HEIC and AVIF files in tests, as phones write
// them: a picture's tiles coded by the computer's ffmpeg (libx265,
// libaom-av1), put in a HEIF file of a grid of them (or a single image) by
// Build, turned and mirrored as asked (irot, imir). Nothing is committed:
// the files are made as the tests run.
package imgfmttest

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/draw"
	"image/png"
	"os/exec"
	"strings"
	"testing"

	"github.com/kario-os/kario/media/imgfmt"
)

// Spec is a HEIF file to Build.
type Spec struct {
	Codec imgfmt.Codec
	// Tiles: each tile's coded picture, row by row: HEVC in Annex B or AV1
	// low-overhead OBUs (ffmpeg's -f hevc, -f obu).
	Tiles        [][]byte
	Cols, Rows   int
	TileW, TileH int
	W, H         int // the grid's output (a single image: its size)
	// Irot: anticlockwise quarter turns; Imir: -1 none, 0 left to right,
	// 1 top to bottom. Applied irot first.
	Irot, Imir int
}

func bx(typ string, parts ...[]byte) []byte {
	body := bytes.Join(parts, nil)
	return append(append(binary.BigEndian.AppendUint32(nil, uint32(8+len(body))), typ...), body...)
}

func fbx(typ string, version byte, flags uint32, parts ...[]byte) []byte {
	return bx(typ, append([]byte{version, byte(flags >> 16), byte(flags >> 8), byte(flags)}, bytes.Join(parts, nil)...))
}

func u16(v int) []byte { return binary.BigEndian.AppendUint16(nil, uint16(v)) }
func u32(v int) []byte { return binary.BigEndian.AppendUint32(nil, uint32(v)) }

// nals are the NAL units of an Annex B stream.
func nals(b []byte) [][]byte {
	var out [][]byte
	for _, p := range bytes.Split(b, []byte{0, 0, 1}) {
		p = bytes.TrimRight(p, "\x00")
		if len(p) > 0 {
			out = append(out, p)
		}
	}
	return out
}

// obus are the OBUs of a low-overhead stream (each with its size field).
func obus(b []byte) [][]byte {
	var out [][]byte
	for len(b) > 0 {
		hdr := 1
		if b[0]&0x04 != 0 {
			hdr++
		}
		n, i := 0, hdr
		for shift := 0; ; shift += 7 {
			n |= int(b[i]&0x7f) << shift
			i++
			if b[i-1]&0x80 == 0 {
				break
			}
		}
		out = append(out, b[:i+n])
		b = b[i+n:]
	}
	return out
}

// coded splits a tile into its decoder configuration and its item data.
func coded(codec imgfmt.Codec, tile []byte) (config, data []byte) {
	if codec == imgfmt.HEVC {
		var sets [][]byte
		for _, n := range nals(tile) {
			switch t := n[0] >> 1 & 0x3f; {
			case t >= 32 && t <= 34:
				sets = append(sets, n)
			case t < 32:
				data = append(append(data, u32(len(n))...), n...)
			}
		}
		config = []byte{1, 0x01, 0x60, 0, 0, 0, 0x90, 0, 0, 0, 0, 0, 0x5d, 0xf0, 0, 0xfc, 0xfd, 0xf8, 0xf8, 0, 0, 0x0f, byte(len(sets))}
		for _, s := range sets {
			config = append(append(append(append(config, 0x80|s[0]>>1&0x3f), u16(1)...), u16(len(s))...), s...)
		}
		return bx("hvcC", config), data
	}
	config = []byte{0x81, 0x1f, 0x0c, 0}
	for _, o := range obus(tile) {
		switch o[0] >> 3 & 0x0f {
		case 1:
			config = append(config, o...)
			data = append(data, o...)
		case 2:
		default:
			data = append(data, o...)
		}
	}
	return bx("av1C", config), data
}

// Build is the HEIF file s says.
func Build(s Spec) []byte {
	major, item := "heic", "hvc1"
	if s.Codec == imgfmt.AV1 {
		major, item = "avif", "av01"
	}
	ftyp := bx("ftyp", []byte(major), u32(0), []byte("mif1miaf"+major))
	grid := len(s.Tiles) > 1
	var config, mdat []byte
	var offs, lens []int
	for _, t := range s.Tiles {
		c, d := coded(s.Codec, t)
		config = c
		offs, lens = append(offs, len(mdat)), append(lens, len(d))
		mdat = append(mdat, d...)
	}
	// Items: the tiles 1..n, the grid n+1. Properties: 1 the codec's
	// configuration, 2 the tiles' sides, 3 the image's, 4 irot, 5 imir.
	n := len(s.Tiles)
	primary := 1
	if grid {
		primary = n + 1
	}
	meta := func(base int) []byte {
		var infe, iloc, ipma [][]byte
		for i := 1; i <= n; i++ {
			infe = append(infe, fbx("infe", 2, 0, u16(i), u16(0), []byte(item), []byte{0}))
			iloc = append(iloc, u16(i), u16(0), u16(0), u16(1), u32(base+offs[i-1]), u32(lens[i-1]))
			ipma = append(ipma, u16(i), []byte{2, 0x81, 2})
		}
		gridData := []byte{0, 0, byte(s.Rows - 1), byte(s.Cols - 1)}
		gridData = append(append(gridData, u16(s.W)...), u16(s.H)...)
		props := [][]byte{config, fbx("ispe", 0, 0, u32(s.TileW), u32(s.TileH)), fbx("ispe", 0, 0, u32(s.W), u32(s.H)),
			bx("irot", []byte{byte(s.Irot & 3)}), bx("imir", []byte{byte(max(s.Imir, 0))})}
		assoc := []byte{3}
		if s.Irot != 0 {
			assoc = append(assoc, 4)
		}
		if s.Imir >= 0 {
			assoc = append(assoc, 5)
		}
		if grid {
			infe = append(infe, fbx("infe", 2, 0, u16(primary), u16(0), []byte("grid"), []byte{0}))
			iloc = append(iloc, u16(primary), u16(1), u16(0), u16(1), u32(0), u32(len(gridData)))
			ipma = append(ipma, u16(primary), append([]byte{byte(len(assoc))}, assoc...))
		} else {
			ipma = [][]byte{u16(1), append([]byte{byte(1 + len(assoc))}, append([]byte{0x81}, assoc...)...)}
		}
		count := n
		if grid {
			count++
		}
		var refs []byte
		if grid {
			refs = append(u16(primary), u16(n)...)
			for i := 1; i <= n; i++ {
				refs = append(refs, u16(i)...)
			}
			refs = fbx("iref", 0, 0, bx("dimg", refs))
		}
		return fbx("meta", 0, 0,
			fbx("hdlr", 0, 0, u32(0), []byte("pict"), make([]byte, 12), []byte{0}),
			fbx("pitm", 0, 0, u16(primary)),
			fbx("iinf", 0, 0, u16(count), bytes.Join(infe, nil)),
			refs,
			bx("iprp", bx("ipco", props...), fbx("ipma", 0, 0, u32(count), bytes.Join(ipma, nil))),
			fbx("iloc", 1, 0, []byte{0x44, 0x00}, u16(count), bytes.Join(iloc, nil)),
			bx("idat", gridData))
	}
	m := meta(0)
	m = meta(len(ftyp) + len(m) + 8)
	return bytes.Join([][]byte{ftyp, m, bx("mdat", mdat)}, nil)
}

// FFmpeg is the computer's ffmpeg when it has the encoders names; the
// test skips otherwise.
func FFmpeg(t testing.TB, encoders ...string) string {
	t.Helper()
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg here to code the test's pictures")
	}
	out, err := exec.Command(ff, "-hide_banner", "-encoders").Output()
	if err != nil {
		t.Skipf("ffmpeg -encoders: %v", err)
	}
	for _, e := range encoders {
		if !strings.Contains(string(out), " "+e+" ") {
			t.Skipf("this ffmpeg has no %s encoder", e)
		}
	}
	return ff
}

// Encode is img coded as one picture by the computer's ffmpeg: HEVC
// (libx265) or AV1 (libaom-av1); even sides.
func Encode(t testing.TB, codec imgfmt.Codec, img image.Image) []byte {
	t.Helper()
	args := []string{"-c:v", "libx265", "-x265-params", "log-level=error", "-f", "hevc"}
	enc := "libx265"
	if codec == imgfmt.AV1 {
		args = []string{"-c:v", "libaom-av1", "-cpu-used", "8", "-row-mt", "1", "-f", "obu"}
		enc = "libaom-av1"
	}
	ff := FFmpeg(t, enc)
	var in, out, msg bytes.Buffer
	if err := png.Encode(&in, img); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(ff, append(append([]string{"-v", "error", "-f", "png_pipe", "-i", "pipe:0", "-frames:v", "1", "-pix_fmt", "yuv420p"}, args...), "pipe:1")...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = &in, &out, &msg
	if err := cmd.Run(); err != nil || out.Len() == 0 {
		t.Fatalf("%s: %v: %s", enc, err, msg.Bytes())
	}
	return out.Bytes()
}

// File is img as a HEIF file: cut into cols × rows tiles (each coded
// alone, as a phone's grid) unless both are 1, turned irot anticlockwise
// quarter turns and mirrored by imir (Spec).
func File(t testing.TB, codec imgfmt.Codec, img image.Image, cols, rows, irot, imir int) []byte {
	t.Helper()
	b := img.Bounds()
	tw, th := (b.Dx()+cols-1)/cols, (b.Dy()+rows-1)/rows
	tw, th = (tw+1)/2*2, (th+1)/2*2
	s := Spec{Codec: codec, Cols: cols, Rows: rows, TileW: tw, TileH: th, W: b.Dx(), H: b.Dy(), Irot: irot, Imir: imir}
	for r := range rows {
		for c := range cols {
			tile := image.NewRGBA(image.Rect(0, 0, tw, th))
			draw.Draw(tile, tile.Rect, img, b.Min.Add(image.Pt(c*tw, r*th)), draw.Src)
			s.Tiles = append(s.Tiles, Encode(t, codec, tile))
		}
	}
	return Build(s)
}

// WithOrientation is the JPEG raw with an EXIF segment whose orientation
// tag is n, as a phone that stores its photos as the sensor saw them.
func WithOrientation(raw []byte, n int) []byte {
	tiff := append([]byte("MM\x00*\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01"), byte(n>>8), byte(n), 0, 0, 0, 0, 0, 0)
	seg := append([]byte("Exif\x00\x00"), tiff...)
	app1 := append([]byte{0xff, 0xe1, byte((len(seg) + 2) >> 8), byte(len(seg) + 2)}, seg...)
	return append(append(append([]byte(nil), raw[:2]...), app1...), raw[2:]...)
}

// Quadrants is a w × h picture of four colours, red, green, blue and
// white clockwise from the top left: which way it was turned shows.
func Quadrants(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			var c [4]uint8
			switch {
			case x < w/2 && y < h/2:
				c = [4]uint8{230, 20, 20, 255}
			case y < h/2:
				c = [4]uint8{20, 200, 20, 255}
			case x < w/2:
				c = [4]uint8{255, 255, 255, 255}
			default:
				c = [4]uint8{20, 20, 230, 255}
			}
			copy(img.Pix[img.PixOffset(x, y):], c[:])
		}
	}
	return img
}
