package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/unix"
)

// fontFile is the Chinese languages' glyphs (phone-rescue-font): the
// characters of the Chinese catalogs from GNU Unifont at 32x32, a PSF2 font
// with its Unicode table that the build makes from locale/ (tools/rescuefont.py).
var fontFile = "/usr/share/phone-rescue/zh.psf"

const (
	psf2Magic = 0x864ab572
	// KD_FONT_OP_SET takes 32 rows a glyph whatever the font's height, and
	// fbcon only a font of 256 or 512 glyphs (Linux's vt.c, fbcon.c).
	fontRows   = 32
	fontGlyphs = 512
	// aliasBase is glyph 0's alias: the kernel gives a Han character two
	// cells with its glyph in the first, a gap after each in a cell as wide
	// as the glyph; a Private Use Area code it gives one.
	aliasBase = 0xe000
)

// The VT's ioctls (linux/kd.h).
const (
	kdFontOp     = 0x4B72 // KDFONTOP
	pioUnimapClr = 0x4B68 // PIO_UNIMAPCLR
	pioUnimap    = 0x4B67 // PIO_UNIMAP

	kdFontOpSet        = 0
	kdFontOpGet        = 1
	kdFontOpSetDefault = 2
)

// consoleFontOp is the kernel's struct console_font_op.
type consoleFontOp struct {
	op, flags, width, height, charcount uint32
	data                                *byte
}

// unipair and unimapDesc are the kernel's struct unipair and unimapdesc.
type unipair struct{ unicode, fontpos uint16 }

type unimapDesc struct {
	count   uint16
	entries *unipair
}

// ioctl stands in for the VT in the tests.
var ioctl = func(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, fd, req, uintptr(arg)); errno != 0 {
		return errno
	}
	return nil
}

// A font is a PSF2 font as KD_FONT_OP_SET takes it, and the characters
// each glyph draws.
type font struct {
	width, height, count int
	// data: fontGlyphs glyphs of fontRows rows, those past count blank.
	data []byte
	// table: each glyph's characters, as the file lists them.
	table [][]rune
	chars map[rune]int
}

func parseFont(raw []byte) (*font, error) {
	if len(raw) < 32 || binary.LittleEndian.Uint32(raw) != psf2Magic {
		return nil, errors.New("not a PSF2 font")
	}
	h := func(i int) int { return int(binary.LittleEndian.Uint32(raw[4*i:])) }
	head, flags, count, size, height, width := h(2), h(3), h(4), h(5), h(6), h(7)
	pitch := (width + 7) / 8
	switch {
	case flags&1 == 0:
		return nil, errors.New("no Unicode table")
	case width < 1 || width > 64 || height < 1 || height > fontRows || size != pitch*height:
		return nil, fmt.Errorf("%dx%d glyphs of %d bytes", width, height, size)
	case count < 1 || count > fontGlyphs:
		return nil, fmt.Errorf("%d glyphs, the console takes %d", count, fontGlyphs)
	case head < 32 || len(raw) < head+count*size:
		return nil, errors.New("cut short")
	}
	f := &font{width: width, height: height, count: count,
		data: make([]byte, fontGlyphs*fontRows*pitch), table: make([][]rune, count), chars: map[rune]int{}}
	for i := range count {
		copy(f.data[i*fontRows*pitch:], raw[head+i*size:head+(i+1)*size])
	}
	tab := raw[head+count*size:]
	for i := range count {
		end := bytes.IndexByte(tab, 0xff)
		if end < 0 {
			return nil, errors.New("the Unicode table ends early")
		}
		entry := tab[:end]
		tab = tab[end+1:]
		// Sequences (0xFE, then several characters) the VT cannot use.
		if s := bytes.IndexByte(entry, 0xfe); s >= 0 {
			entry = entry[:s]
		}
		for len(entry) > 0 {
			r, n := utf8.DecodeRune(entry)
			if r == utf8.RuneError && n <= 1 {
				return nil, fmt.Errorf("glyph %d: not UTF-8", i)
			}
			entry = entry[n:]
			if r <= 0xffff {
				f.table[i] = append(f.table[i], r)
				f.chars[r] = i
			}
		}
	}
	return f, nil
}

// unipairs is the Unicode table the VT gets: each character's glyph, and
// the alias of each glyph a character beyond ASCII draws.
func (f *font) unipairs() []unipair {
	var out []unipair
	for i, rs := range f.table {
		aliased := false
		for _, r := range rs {
			out = append(out, unipair{uint16(r), uint16(i)})
			if r >= 0x80 && !aliased {
				aliased = true
				out = append(out, unipair{uint16(aliasBase + i), uint16(i)})
			}
		}
	}
	return out
}

// glyphs maps what the screens write to what the VT gets in the Chinese
// glyphs: each character beyond ASCII its glyph's alias, one the font lacks
// '?'. So every character is one cell, as the screens count them.
type glyphs map[rune]rune

func (f *font) aliases() glyphs {
	g := glyphs{}
	for r, i := range f.chars {
		if r >= 0x80 {
			g[r] = rune(aliasBase + i)
		}
	}
	return g
}

func (g glyphs) vt(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x80 {
			return r
		}
		if a, ok := g[r]; ok {
			return a
		}
		return '?'
	}, s)
}

// loadFont puts the font file into the VT: its glyphs (KDFONTOP), then
// its Unicode table with the aliases (PIO_UNIMAPCLR, PIO_UNIMAP); the
// console's default font again where the table is refused.
func loadFont(tty *os.File, path string) (glyphs, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	f, err := parseFont(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	op := consoleFontOp{op: kdFontOpSet, width: uint32(f.width), height: uint32(f.height),
		charcount: fontGlyphs, data: &f.data[0]}
	err = ioctl(tty.Fd(), kdFontOp, unsafe.Pointer(&op))
	runtime.KeepAlive(f.data)
	if err != nil {
		return nil, fmt.Errorf("KDFONTOP: %v", err)
	}
	pairs := f.unipairs()
	var clr [3]uint16
	err = ioctl(tty.Fd(), pioUnimapClr, unsafe.Pointer(&clr))
	if err == nil {
		desc := unimapDesc{count: uint16(len(pairs)), entries: &pairs[0]}
		err = ioctl(tty.Fd(), pioUnimap, unsafe.Pointer(&desc))
		runtime.KeepAlive(pairs)
	}
	if err != nil {
		reset := consoleFontOp{op: kdFontOpSetDefault}
		_ = ioctl(tty.Fd(), kdFontOp, unsafe.Pointer(&reset))
		return nil, fmt.Errorf("PIO_UNIMAP: %v", err)
	}
	logf("font %s: %d glyphs, %dx%d", path, f.count, f.width, f.height)
	return f.aliases(), nil
}

// cjk: a character a line may break before or after, as between two Han
// characters.
func cjk(r rune) bool {
	return unicode.Is(unicode.Han, r) || (r >= 0x3000 && r <= 0x30ff) || (r >= 0xff00 && r <= 0xffef)
}

// The punctuation a line never starts with (closing, with the rest of an
// emoji sequence: the variation selectors, the zero-width joiner, the
// keycap and the skin tones) and never ends with (opening), and
// the dashes and ellipses never broken in two (doubled): the text
// renderer's and phone-paint's, canvas/no-line-start.txt and
// canvas/no-line-end.txt, which TestBreaksAsTheShellDoes holds them to.
// Copied, not embedded: go:embed reaches no file outside this directory, and
// the canvas package would bring go-runewidth into the rescue image.
const (
	closing = "\uff0c\u3002\u3001\uff1b\uff1a\uff01\uff1f\uff09\u300d\u300f\u3011\u300b\u3009\u3015\u3017\uff3d\uff5d\u201d\u2019\u2026\u22ef\u00b7\u30fb\uff05\uff5e\u301c,.;:!?)]}\ufe0e\ufe0f\u200d\u20e3\U0001f3fb\U0001f3fc\U0001f3fd\U0001f3fe\U0001f3ff"
	opening = "\uff08\u300c\u300e\u3010\u300a\u3008\u3014\u3016\uff3b\uff5b\u201c\u2018\uffe5\uff04\uffe1([{"
	doubled = "\u2014\u2015\u2026\u22ef"
)
