package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/i18n"
)

// psf is a PSF2 font of 32x32 glyphs: a blank glyph 0, then one glyph per
// character given, each of its rows the character's code.
func psf(chars ...rune) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, []uint32{psf2Magic, 0, 32, 1, uint32(len(chars) + 1), 128, 32, 32})
	b.Write(make([]byte, 128))
	for _, r := range chars {
		for range 32 {
			_ = binary.Write(&b, binary.BigEndian, uint32(r))
		}
	}
	b.WriteByte(0xff)
	for _, r := range chars {
		b.WriteString(string(r))
		b.WriteByte(0xff)
	}
	return b.Bytes()
}

func glyphRow(f *font, i, y int) uint32 {
	return binary.BigEndian.Uint32(f.data[(i*fontRows+y)*4:])
}

func TestParseFont(t *testing.T) {
	f, err := parseFont(psf('A', 0x4e00, 0x3002))
	if err != nil {
		t.Fatal(err)
	}
	if f.count != 4 || f.width != 32 || f.height != 32 || len(f.data) != fontGlyphs*fontRows*4 {
		t.Fatalf("count %d, %dx%d, %d bytes", f.count, f.width, f.height, len(f.data))
	}
	if glyphRow(f, 2, 0) != 0x4e00 || glyphRow(f, 2, 31) != 0x4e00 || glyphRow(f, 0, 0) != 0 {
		t.Fatal("the glyphs are not where KD_FONT_OP_SET looks for them")
	}
	if !bytes.Equal(f.data[4*fontRows*4:], make([]byte, (fontGlyphs-4)*fontRows*4)) {
		t.Fatal("the glyphs past the font's are not blank")
	}
	if want := map[rune]int{'A': 1, 0x4e00: 2, 0x3002: 3}; !reflect.DeepEqual(f.chars, want) {
		t.Fatalf("chars %v, want %v", f.chars, want)
	}
	if want := (glyphs{0x4e00: 0xe002, 0x3002: 0xe003}); !reflect.DeepEqual(f.aliases(), want) {
		t.Fatalf("aliases %v, want %v", f.aliases(), want)
	}
	want := []unipair{{'A', 1}, {0x4e00, 2}, {0xe002, 2}, {0x3002, 3}, {0xe003, 3}}
	if got := f.unipairs(); !reflect.DeepEqual(got, want) {
		t.Fatalf("unipairs %v, want %v", got, want)
	}
	if got := f.aliases().vt("A\u4e00\u3002\u00e9\x1b[7m"); got != "A\ue002\ue003?\x1b[7m" {
		t.Fatalf("vt %q", got)
	}
}

func TestParseFontRefuses(t *testing.T) {
	good := psf('A', 0x4e00)
	edit := func(f func(b []byte) []byte) []byte { return f(append([]byte(nil), good...)) }
	for name, raw := range map[string][]byte{
		"magic":    edit(func(b []byte) []byte { b[0] = 0; return b }),
		"no table": edit(func(b []byte) []byte { b[12] = 0; return b }),
		"600":      edit(func(b []byte) []byte { binary.LittleEndian.PutUint32(b[16:], 600); return b }),
		"tall":     edit(func(b []byte) []byte { binary.LittleEndian.PutUint32(b[24:], 33); return b }),
		"short":    good[:32+2*128],
		"table":    good[:len(good)-2],
		"utf-8":    edit(func(b []byte) []byte { b[len(b)-3] = 0xc3; return b }),
	} {
		if _, err := parseFont(raw); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}

// fakeVT stands in for the VT's ioctls: what each call carried, and the
// errors to give.
type fakeVT struct {
	calls  []string
	glyph2 uint32
	pairs  []unipair
	fail   map[uintptr]error
	loaded bool
	// deferred: the dummy console until a character is drawn on the VT
	// (fbcon's deferred takeover): every font operation ENOSYS.
	deferred bool
}

// drawn: b asks the VT to draw a character other than the blank, the
// only output that makes the dummy console hand the VT to fbcon.
func drawn(b []byte) bool {
	for i := 0; i < len(b); i++ {
		switch c := b[i]; {
		case c == 0x1b && i+1 < len(b) && b[i+1] == '[':
			for i += 2; i < len(b) && (b[i] < 0x40 || b[i] > 0x7e); i++ {
			}
		case c == 0x1b:
			i++
		case c > ' ' && c != 0x7f:
			return true
		}
	}
	return false
}

func (v *fakeVT) install(t *testing.T) {
	old := ioctl
	ioctl = func(fd, req uintptr, arg unsafe.Pointer) error {
		buf := make([]byte, 1<<16)
		n, _ := syscall.Pread(int(fd), buf, 0)
		if v.deferred && req == kdFontOp && !drawn(buf[:max(n, 0)]) {
			v.calls = append(v.calls, "dummy")
			return syscall.ENOSYS
		}
		switch req {
		case kdFontOp:
			op := *(*consoleFontOp)(arg)
			switch op.op {
			case kdFontOpSet:
				data := unsafe.Slice(op.data, fontGlyphs*fontRows*4)
				v.glyph2 = binary.BigEndian.Uint32(data[2*fontRows*4:])
				v.calls = append(v.calls, fmt.Sprintf("set %dx%d %d", op.width, op.height, op.charcount))
				v.loaded = v.fail[req] == nil
			case kdFontOpSetDefault:
				name := ""
				if op.data != nil {
					name = string(bytes.TrimRight(unsafe.Slice(op.data, 9), "\x00"))
				}
				v.calls = append(v.calls, "default "+name)
				v.loaded = false
			}
		case pioUnimapClr:
			v.calls = append(v.calls, "clear")
		case pioUnimap:
			d := *(*unimapDesc)(arg)
			v.pairs = append([]unipair(nil), unsafe.Slice(d.entries, d.count)...)
			v.calls = append(v.calls, fmt.Sprintf("unimap %d", d.count))
		}
		return v.fail[req]
	}
	t.Cleanup(func() { ioctl = old })
}

func fontAt(t *testing.T, raw []byte) string {
	p := filepath.Join(t.TempDir(), "zh.psf")
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func ttyFile(t *testing.T) *os.File {
	f, err := os.Create(filepath.Join(t.TempDir(), "tty1"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestLoadFont(t *testing.T) {
	log := logTo(t)
	path := fontAt(t, psf('A', 0x4e00, 0x3002))
	vt := &fakeVT{}
	vt.install(t)
	g, err := loadFont(ttyFile(t), path)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"set 32x32 512", "clear", "unimap 5"}; !reflect.DeepEqual(vt.calls, want) {
		t.Fatalf("calls %v, want %v", vt.calls, want)
	}
	if vt.glyph2 != 0x4e00 {
		t.Fatalf("glyph 2 has %#x", vt.glyph2)
	}
	if want := []unipair{{'A', 1}, {0x4e00, 2}, {0xe002, 2}, {0x3002, 3}, {0xe003, 3}}; !reflect.DeepEqual(vt.pairs, want) {
		t.Fatalf("unimap %v", vt.pairs)
	}
	if g[0x4e00] != 0xe002 {
		t.Fatalf("glyphs %v", g)
	}
	if !strings.Contains(log(), "font "+path+": 4 glyphs, 32x32") {
		t.Fatalf("log:\n%s", log())
	}

	// The table refused: the console's own font again, no glyphs.
	vt = &fakeVT{fail: map[uintptr]error{pioUnimap: syscall.EINVAL}}
	vt.install(t)
	if _, err := loadFont(ttyFile(t), path); err == nil || !strings.Contains(err.Error(), "PIO_UNIMAP") {
		t.Fatalf("err %v", err)
	}
	if want := []string{"set 32x32 512", "clear", "unimap 5", "default "}; !reflect.DeepEqual(vt.calls, want) {
		t.Fatalf("calls %v, want %v", vt.calls, want)
	}
	vt = &fakeVT{fail: map[uintptr]error{kdFontOp: syscall.EINVAL}}
	vt.install(t)
	if _, err := loadFont(ttyFile(t), path); err == nil || !strings.Contains(err.Error(), "KDFONTOP") || len(vt.calls) != 1 {
		t.Fatalf("err %v, calls %v", err, vt.calls)
	}
	if _, err := loadFont(ttyFile(t), path+".none"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err %v", err)
	}
}

// catalogChars: every character of the Chinese catalogs, and ASCII's.
func catalogChars(t *testing.T) []rune {
	set := map[rune]bool{}
	for c := rune(0x20); c < 0x7f; c++ {
		set[c] = true
	}
	for _, name := range []string{"zh-Hans", "zh-Hant"} {
		raw, err := localeFS.ReadFile("locale/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var cat map[string]string
		if err := json.Unmarshal(raw, &cat); err != nil {
			t.Fatal(err)
		}
		for k, v := range cat {
			for _, r := range k + v {
				set[r] = true
			}
		}
	}
	var out []rune
	for r := range set {
		out = append(out, r)
	}
	sort.Slice(out, func(a, b int) bool { return out[a] < out[b] })
	return out
}

// fakeSize has the VT 60x40 in the console's font and 15x20 (480x640 in
// 32x32 cells, the emulator's panel) once a font is loaded.
func fakeSize(t *testing.T, vt *fakeVT, wide int) {
	old := winsize
	winsize = func(*os.File) (int, int, bool) {
		if vt.loaded {
			return 15, 20, true
		}
		return wide, 40, true
	}
	t.Cleanup(func() { winsize = old })
}

func TestChineseScreen(t *testing.T) {
	log := logTo(t)
	old := fontFile
	fontFile = fontAt(t, psf(catalogChars(t)...))
	t.Cleanup(func() { fontFile = old; i18n.SetLang("en") })
	vt := &fakeVT{}
	vt.install(t)
	fakeSize(t, vt, 60)
	term, lang := newTerm(ttyFile(t), "zh-Hans")
	if lang != "zh-Hans" || term.glyphs == nil || term.cols != 15 || term.rows != 20 {
		t.Fatalf("lang %q, glyphs %v, %dx%d", lang, term.glyphs != nil, term.cols, term.rows)
	}
	var out bytes.Buffer
	term.out = &out
	i18n.SetLang(lang)
	term.draw(mainScreen("keys", 0), 0, 0)
	back := map[rune]rune{}
	for r, a := range term.glyphs {
		back[a] = r
	}
	var shown strings.Builder
	for _, r := range out.String() {
		if r >= 0x80 && (r < aliasBase || r >= aliasBase+fontGlyphs) {
			t.Fatalf("%U reached the VT as itself: two cells, a gap after its glyph", r)
		}
		if b, ok := back[r]; ok {
			r = b
		}
		shown.WriteRune(r)
	}
	title := tr.T("Kario rescue mode")
	if !utf8.ValidString(title) || title == "Kario rescue mode" || !strings.Contains(shown.String(), " "+title) {
		t.Fatalf("the screen lacks the Chinese title %q:\n%q", title, shown.String())
	}
	for _, l := range strings.Split(out.String(), "\r\n") {
		for _, esc := range []string{escSetup, escClear, escReverse, escPlain} {
			l = strings.ReplaceAll(l, esc, "")
		}
		if n := utf8.RuneCountInString(l); n > term.cols {
			t.Errorf("a line of %d cells on %d: %q", n, term.cols, l)
		}
	}
	// The title stays on the VT (QEMU, 2026-12-07: this screen is 20 lines
	// on 20 rows, and a break after the last scrolled the title off).
	if n := strings.Count(out.String(), "\r\n"); n >= term.rows {
		t.Errorf("%d line breaks on %d rows: the title scrolls off", n, term.rows)
	}
	if !strings.Contains(log(), "screen main, selected wipe (wipe install logs save reboot poweroff): "+title) {
		t.Fatalf("log:\n%s", log())
	}
}

func TestChineseWithoutGlyphsIsEnglish(t *testing.T) {
	log := logTo(t)
	old := fontFile
	fontFile = filepath.Join(t.TempDir(), "none.psf")
	t.Cleanup(func() { fontFile = old })
	vt := &fakeVT{}
	vt.install(t)
	fakeSize(t, vt, 60)
	term, lang := newTerm(ttyFile(t), "zh-Hant")
	if lang != "en" || term.glyphs != nil || len(vt.calls) != 0 {
		t.Fatalf("lang %q, glyphs %v, calls %v", lang, term.glyphs != nil, vt.calls)
	}
	if !strings.Contains(log(), "no Chinese glyphs (open "+fontFile+": no such file or directory): drawn in English") {
		t.Fatalf("log:\n%s", log())
	}
	if _, lang := newTerm(nil, "zh-Hans"); lang != "en" {
		t.Fatalf("no VT: %q", lang)
	}
}

// A kernel that defers fbcon's takeover (QEMU's 6.18, 2026-12-07: the
// font refused at 6.26 s, fbcon there at 6.36 s after the first screen)
// still gets the Chinese glyphs, and the large font on a wide panel.
func TestFontsAfterTheDeferredTakeover(t *testing.T) {
	old := fontFile
	fontFile = fontAt(t, psf('A', 0x4e00))
	t.Cleanup(func() { fontFile = old })
	vt := &fakeVT{deferred: true}
	vt.install(t)
	fakeSize(t, vt, 60)
	term, lang := newTerm(ttyFile(t), "zh-Hans")
	if lang != "zh-Hans" || term.glyphs == nil || !reflect.DeepEqual(vt.calls, []string{"set 32x32 512", "clear", "unimap 3"}) {
		t.Fatalf("lang %q, glyphs %v, calls %v", lang, term.glyphs != nil, vt.calls)
	}
	vt = &fakeVT{deferred: true}
	vt.install(t)
	fakeSize(t, vt, 135)
	if _, lang := newTerm(ttyFile(t), "en"); lang != "en" || !reflect.DeepEqual(vt.calls, []string{"default TER16x32"}) {
		t.Fatalf("en: lang %q, calls %v", lang, vt.calls)
	}

	// No fbcon at all: English after the bounded wait.
	oldWait := takeOverWait
	takeOverWait = 50 * time.Millisecond
	t.Cleanup(func() { takeOverWait = oldWait })
	vt = &fakeVT{deferred: true}
	vt.install(t)
	fakeSize(t, vt, 60)
	tty, err := os.OpenFile(filepath.Join(t.TempDir(), "tty1"), os.O_CREATE|os.O_RDONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tty.Close() })
	if _, lang := newTerm(tty, "zh-Hans"); lang != "en" {
		t.Fatalf("no fbcon: lang %q, calls %v", lang, vt.calls)
	}
}

// English and Spanish stay in the console's font: the kernel's large one
// on a wide panel, the Chinese glyphs never loaded.
func TestLatinKeepsTheConsoleFont(t *testing.T) {
	old := fontFile
	fontFile = fontAt(t, psf('A'))
	t.Cleanup(func() { fontFile = old })
	for _, lang := range []string{"en", "es"} {
		vt := &fakeVT{}
		vt.install(t)
		fakeSize(t, vt, 135)
		if _, got := newTerm(ttyFile(t), lang); got != lang || !reflect.DeepEqual(vt.calls, []string{"default TER16x32"}) {
			t.Errorf("%s: drawn in %q, calls %v", lang, got, vt.calls)
		}
		vt = &fakeVT{}
		vt.install(t)
		fakeSize(t, vt, 60)
		if _, got := newTerm(ttyFile(t), lang); got != lang || len(vt.calls) != 0 {
			t.Errorf("%s on a narrow panel: drawn in %q, calls %v", lang, got, vt.calls)
		}
	}
}

func TestWrapChinese(t *testing.T) {
	for _, c := range []struct {
		in   string
		cols int
		want []string
	}{
		// One two ... nine, comma, ten: the comma stays with nine.
		{"\u4e00\u4e8c\u4e09\u56db\u4e94\u516d\u4e03\u516b\u4e5d\uff0c\u5341", 8,
			[]string{"\u4e00\u4e8c\u4e09\u56db\u4e94\u516d\u4e03\u516b", "\u4e5d\uff0c\u5341"}},
		// An opening bracket goes down with what it opens.
		{"\u4e00\u4e8c\u4e09\u56db\u4e94\u516d\u4e03\uff08\u516b\uff09", 8,
			[]string{"\u4e00\u4e8c\u4e09\u56db\u4e94\u516d\u4e03", "\uff08\u516b\uff09"}},
		// A Latin word with its space, then Han characters fill the line.
		{"Kario \u6551\u63f4\u6a21\u5f0f", 8, []string{"Kario \u6551\u63f4", "\u6a21\u5f0f"}},
		{"\u4ece U \u76d8\u6216\u5b58\u50a8\u5361\u5b89\u88c5\u66f4\u65b0", 10,
			[]string{"\u4ece U \u76d8\u6216\u5b58\u50a8\u5361\u5b89", "\u88c5\u66f4\u65b0"}},
		// "Choose “Erase all data” in the menu." in the 13 columns of a body
		// line on a 480-dot panel (ref-t9, the emulator): the closing quote
		// and the full stop go down with the character before them.
		{"\u8bf7\u5728\u83dc\u5355\u91cc\u9009\u201c\u6e05\u9664\u5168\u90e8\u6570\u636e\u201d\u3002", 13,
			[]string{"\u8bf7\u5728\u83dc\u5355\u91cc\u9009\u201c\u6e05\u9664\u5168\u90e8\u6570", "\u636e\u201d\u3002"}},
		// "Choose Erase all data (“factory reset”) in the menu.": the opening
		// bracket and quote go down with what they open.
		{"\u5728\u83dc\u5355\u91cc\u9009\u6e05\u9664\u5168\u90e8\u6570\u636e\uff08\u201c\u6062\u590d\u51fa\u5382\u8bbe\u7f6e\u201d\uff09\u3002", 13,
			[]string{"\u5728\u83dc\u5355\u91cc\u9009\u6e05\u9664\u5168\u90e8\u6570\u636e", "\uff08\u201c\u6062\u590d\u51fa\u5382\u8bbe\u7f6e\u201d\uff09\u3002"}},
	} {
		if got := wrap(c.in, c.cols); !reflect.DeepEqual(got, c.want) {
			t.Errorf("wrap(%q, %d) = %q, want %q", c.in, c.cols, got, c.want)
		}
	}
	// Every Chinese string at every width: no line too long, none starting
	// with full-width closing punctuation or ending with opening (an ASCII
	// word may start with a full stop: .raucb), nothing lost.
	for _, name := range []string{"zh-Hans", "zh-Hant"} {
		raw, _ := localeFS.ReadFile("locale/" + name + ".json")
		var cat map[string]string
		if err := json.Unmarshal(raw, &cat); err != nil {
			t.Fatal(err)
		}
		for _, s := range cat {
			for cols := 8; cols <= 33; cols++ {
				lines := wrap(s, cols)
				for i, l := range lines {
					r := []rune(l)
					if len(r) > cols {
						t.Errorf("%s %q at %d: %q too long", name, s, cols, l)
					}
					if i > 0 && len(r) > 0 && r[0] >= 0x80 && strings.ContainsRune(closing, r[0]) {
						t.Errorf("%s %q at %d: a line starts with %q", name, s, cols, string(r[0]))
					}
					if i < len(lines)-1 && len(r) > 0 && r[len(r)-1] >= 0x80 && strings.ContainsRune(opening, r[len(r)-1]) {
						t.Errorf("%s %q at %d: a line ends with %q", name, s, cols, string(r[len(r)-1]))
					}
				}
				if strings.Join(strings.Fields(strings.Join(lines, "")), "") != strings.Join(strings.Fields(s), "") {
					t.Errorf("%s %q at %d: wrapped %q", name, s, cols, lines)
				}
			}
		}
	}
}

// Rescue mode breaks lines as the text renderer and phone-paint do: by the
// marks of canvas/no-line-start.txt and no-line-end.txt, and at the same
// places between them, Han and Latin characters. After a skin tone, an
// emoji it draws as ?, rescue mode breaks only beside a Chinese character
// where the other two break beside every wide one; before one neither does.
func TestBreaksAsTheShellDoes(t *testing.T) {
	rs := []rune(closing + opening + "\u2014\u2015\u4e00\u3042a1-")
	for file, marks := range map[string]string{"../../canvas/no-line-start.txt": closing, "../../canvas/no-line-end.txt": opening} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		got := strings.TrimSpace(string(raw))
		if got != marks {
			t.Errorf("%s lists %q, phone-rescue %q", file, got, marks)
		}
		rs = append(rs, []rune(got)...)
	}
	for _, a := range rs {
		if canvas.RuneWidth(a) == 2 && !cjk(a) {
			continue
		}
		for _, b := range rs {
			if got, want := breaks(a, b), canvas.Breaks(a, b); got != want {
				t.Errorf("between %q and %q: breaks %v, the text renderer %v", a, b, got, want)
			}
		}
	}
}

// spread doubles each of n dots of v, the leftmost the highest.
func spread(v uint32, n int) uint32 {
	var out uint32
	for x := range n {
		if v>>(n-1-x)&1 != 0 {
			out |= 3 << (2*n - 2 - 2*x)
		}
	}
	return out
}

// The build's generator and this loader agree: a font tools/rescuefont.py
// makes from the Chinese catalogs (out of a BDF whose glyphs carry their
// codes) has every character of them, at the glyph drawing it, ASCII at
// its own code and centred, the Han characters doubled to fill the cell.
func TestFontFromTheGenerator(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	var b strings.Builder
	b.WriteString("STARTFONT 2.1\nSTARTPROPERTIES 1\nCOPYRIGHT \"test\"\nENDPROPERTIES\n")
	chars := append(catalogChars(t), 0xfffd)
	for _, r := range chars {
		if r < 0x80 {
			fmt.Fprintf(&b, "STARTCHAR x\nENCODING %d\nBBX 8 16 0 -2\nBITMAP\n%s", r, strings.Repeat(fmt.Sprintf("%02X\n", r), 16))
		} else {
			fmt.Fprintf(&b, "STARTCHAR x\nENCODING %d\nBBX 16 16 0 -2\nBITMAP\n%04X\n%s", r, r&0xffff, strings.Repeat("0000\n", 15))
		}
		b.WriteString("ENDCHAR\n")
	}
	dir := t.TempDir()
	bdf, out := filepath.Join(dir, "test.bdf"), filepath.Join(dir, "zh.psf")
	if err := os.WriteFile(bdf, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(py, "../../tools/rescuefont.py", bdf, out, "locale/zh-Hans.json", "locale/zh-Hant.json")
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("rescuefont.py: %v\n%s", err, msg)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	f, err := parseFont(raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.count > fontGlyphs || len(f.chars) != len(chars) {
		t.Fatalf("%d glyphs drawing %d characters, want %d", f.count, len(f.chars), len(chars))
	}
	for _, r := range chars {
		i, ok := f.chars[r]
		switch {
		case !ok:
			t.Errorf("%U: no glyph", r)
		case r < 0x80 && (i != int(r) || glyphRow(f, i, 0) != spread(uint32(r), 8)<<8 || glyphRow(f, i, 31) != glyphRow(f, i, 0)):
			t.Errorf("%U: glyph %d, row %#08x", r, i, glyphRow(f, i, 0))
		case r >= 0x80 && (glyphRow(f, i, 0) != spread(uint32(r&0xffff), 16) || glyphRow(f, i, 1) != glyphRow(f, i, 0) || glyphRow(f, i, 2) != 0):
			t.Errorf("%U: glyph %d, rows %#08x %#08x", r, i, glyphRow(f, i, 0), glyphRow(f, i, 2))
		}
	}
}
