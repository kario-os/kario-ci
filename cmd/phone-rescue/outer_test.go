package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/kario-os/kario/i18n"
)

// boxFont is a font laid out as the generator lays out its own, each
// glyph a box: ASCII's 8 dots wide doubled and centred in its cell (the
// space blank), the others' filling it; so each character drawn at its
// source's size is a box of 8 or 16 by 16 dots.
func boxFont(t *testing.T) *font {
	f, err := parseFont(boxPSF(t))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func boxPSF(t *testing.T) []byte {
	chars := append(catalogChars(t), 0xfffd)
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, []uint32{psf2Magic, 0, 32, 1, uint32(len(chars) + 1), 128, 32, 32})
	b.Write(make([]byte, 128))
	for _, r := range chars {
		row := uint32(0xffffffff)
		switch {
		case r == ' ':
			row = 0
		case r < 0x80:
			row = 0x00ffff00
		}
		for range 32 {
			_ = binary.Write(&b, binary.BigEndian, row)
		}
	}
	b.WriteByte(0xff)
	for _, r := range chars {
		b.WriteString(string(r))
		b.WriteByte(0xff)
	}
	return b.Bytes()
}

func catalog(t *testing.T, lang string) map[string]string {
	raw, err := localeFS.ReadFile("locale/" + lang + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var cat map[string]string
	if err := json.Unmarshal(raw, &cat); err != nil {
		t.Fatal(err)
	}
	return cat
}

// The outer display says rescue mode is on and to open the lid: in the
// user's language, else in English and then Simplified Chinese.
func TestOuterText(t *testing.T) {
	en := []string{"Kario rescue mode", "Open the lid"}
	in := func(lang string) []string {
		cat := catalog(t, lang)
		return []string{cat[en[0]], cat[en[1]]}
	}
	for lang, want := range map[string][][]string{
		"":        {en, in("zh-Hans")},
		"en":      {en},
		"fr":      {en},
		"zh-Hans": {in("zh-Hans")},
		"zh-TW":   {in("zh-Hant")},
		"es":      {in("es")},
	} {
		if got := outerText(lang); !reflect.DeepEqual(got, want) {
			t.Errorf("outerText(%q) = %q, want %q", lang, got, want)
		}
	}
	for _, lang := range []string{"zh-Hans", "zh-Hant", "es"} {
		for _, s := range in(lang) {
			if s == "" || s == en[0] || s == en[1] {
				t.Errorf("%s: %q is not translated", lang, s)
			}
		}
	}
}

// bands are the runs of rows with ink.
func bands(p *picture) [][2]int {
	var out [][2]int
	for y := range p.h {
		ink := false
		for x := range p.w {
			ink = ink || p.black(x, y)
		}
		switch {
		case !ink:
		case len(out) > 0 && out[len(out)-1][1] == y:
			out[len(out)-1][1] = y + 1
		default:
			out = append(out, [2]int{y, y + 1})
		}
	}
	return out
}

// On the flip's 144x168 panel the text of every language offered, and of
// none, fits: each character the font has (the real one has ASCII and the
// Chinese catalogs' characters only), each line within the margins and
// centred, every glyph drawn whole in a place of its own (as many black
// dots as their boxes have), the whole centred top to bottom.
func TestOuterTextFitsTheFlipsPanel(t *testing.T) {
	f := boxFont(t)
	has := map[rune]bool{}
	for _, r := range catalogChars(t) {
		has[r] = true
	}
	langs := []string{""}
	for _, l := range i18n.Languages() {
		langs = append(langs, l.ID)
	}
	for _, lang := range langs {
		text := outerText(lang)
		p, err := f.layOut(text, 144, 168)
		if err != nil {
			t.Fatalf("%q: %v", lang, err)
		}
		want, lines := 0, 0
		for _, para := range text {
			for _, s := range para {
				lines += len(f.wrapDots(s, 144-2*outerMargin))
				for _, r := range s {
					if !has[r] {
						t.Errorf("%q: %q has %U, which the font lacks", lang, s, r)
					}
					if r != ' ' {
						_, w := f.half(r)
						want += 16 * w
					}
				}
			}
		}
		got, left, right := 0, 144, -1
		for y := range p.h {
			for x := range p.w {
				if p.black(x, y) {
					got++
					left, right = min(left, x), max(right, x)
				}
			}
		}
		if got != want {
			t.Errorf("%q: %d black dots, the glyphs' boxes have %d: one cut or drawn over another", lang, got, want)
		}
		if left < outerMargin || right >= 144-outerMargin || left-(143-right) > 1 || (143-right)-left > 1 {
			t.Errorf("%q: the ink from column %d to %d: not within the margins, centred", lang, left, right)
		}
		bs := bands(p)
		if len(bs) != lines {
			t.Errorf("%q: %d lines drawn, want %d", lang, len(bs), lines)
		}
		for _, b := range bs {
			if b[1]-b[0] != outerRow {
				t.Errorf("%q: a line of %d rows", lang, b[1]-b[0])
			}
		}
		if top, bottom := bs[0][0], 168-bs[len(bs)-1][1]; top-bottom > 1 || bottom-top > 1 {
			t.Errorf("%q: %d rows above the text, %d below", lang, top, bottom)
		}
	}
	// English and Simplified Chinese: two lines each, a line apart.
	p, _ := f.layOut(outerText(""), 144, 168)
	bs := bands(p)
	if len(bs) != 4 || bs[1][0]-bs[0][1] != outerLead || bs[2][0]-bs[1][1] != outerGap || bs[3][0]-bs[2][1] != outerLead {
		t.Errorf("no language: lines at %v", bs)
	}
	if _, err := f.layOut([][]string{{strings.Repeat("Kario rescue mode ", 30)}}, 144, 168); err == nil {
		t.Error("a text taller than the panel was drawn")
	}
}

func TestOuterWrapsByDots(t *testing.T) {
	f := boxFont(t)
	for _, c := range []struct {
		in   string
		max  int
		want []string
	}{
		{"Modo de rescate de Kario", 140, []string{"Modo de rescate", "de Kario"}},
		{"Kario rescue mode", 136, []string{"Kario rescue mode"}},
		{"Kario rescue mode", 135, []string{"Kario rescue", "mode"}},
		{"averyveryverylongword", 64, []string{"averyver", "yverylon", "gword"}},
		// Han characters 16 dots each, a line breaking beside any.
		{"Kario \u6551\u63f4\u6a21\u5f0f", 80, []string{"Kario \u6551\u63f4", "\u6a21\u5f0f"}},
		{"Kario \u6551\u63f4\u6a21\u5f0f", 56, []string{"Kario", "\u6551\u63f4\u6a21", "\u5f0f"}},
	} {
		if got := f.wrapDots(c.in, c.max); !reflect.DeepEqual(got, c.want) {
			t.Errorf("wrapDots(%q, %d) = %q, want %q", c.in, c.max, got, c.want)
		}
	}
}

// The glyphs drawn on the outer display are the generator's source, GNU
// Unifont's: a font tools/rescuefont.py makes from the catalogs, halved,
// gives back each ASCII character's 8 dots and each Han character's 16,
// row by row.
func TestOuterGlyphsAreTheGenerators(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	row := func(r rune, y int) uint16 {
		if r < 0x80 {
			return uint16((int(r) + y) & 0xff)
		}
		return uint16((int(r) + 7*y) & 0xffff)
	}
	var b strings.Builder
	b.WriteString("STARTFONT 2.1\nSTARTPROPERTIES 1\nCOPYRIGHT \"test\"\nENDPROPERTIES\n")
	chars := append(catalogChars(t), 0xfffd)
	for _, r := range chars {
		if r < 0x80 {
			fmt.Fprintf(&b, "STARTCHAR x\nENCODING %d\nBBX 8 16 0 -2\nBITMAP\n", r)
			for y := range 16 {
				fmt.Fprintf(&b, "%02X\n", row(r, y))
			}
		} else {
			fmt.Fprintf(&b, "STARTCHAR x\nENCODING %d\nBBX 16 16 0 -2\nBITMAP\n", r)
			for y := range 16 {
				fmt.Fprintf(&b, "%04X\n", row(r, y))
			}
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
	for _, r := range chars {
		if r >= 0x80 && !cjk(r) {
			continue
		}
		rows, w := f.half(r)
		for y := range 16 {
			want := row(r, y)
			if r < 0x80 {
				want <<= 8
			}
			if (r < 0x80) != (w == 8) || rows[y] != want {
				t.Errorf("%U: %d dots wide, row %d %#04x, want %#04x", r, w, y, rows[y], want)
				break
			}
		}
	}
	if _, w := f.half(0x10fff); w != 16 {
		t.Errorf("a character the font lacks: %d dots, not U+FFFD's 16", w)
	}
}

func TestPictureAsPBM(t *testing.T) {
	p := &picture{w: 10, h: 2, px: make([]bool, 20)}
	p.px[0], p.px[9], p.px[10+8] = true, true, true
	if got, want := p.pbm(), append([]byte("P4\n10 2\n"), 0x80, 0x40, 0x00, 0x80); !bytes.Equal(got, want) {
		t.Fatalf("pbm %q, want %q", got, want)
	}
}

type fakeConn struct {
	id, typ, typeID uint32
	connected       bool
	modes           []drmModeInfo
	// encoder: the one in use (0 none); encoders: those it can take.
	encoder  uint32
	encoders []uint32
}

type fakeEncoder struct{ id, crtc, possible uint32 }

// A fakeCard is a DRM card: its driver, connectors, encoders and CRTCs,
// and what was asked of it.
type fakeCard struct {
	driver   string
	conns    []fakeConn
	encs     []fakeEncoder
	crtcs    []uint32
	noDirty  bool
	calls    []string
	buf      []byte
	pitch    int
	fb       drmFBCmd
	set      drmCRTC
	setConns []uint32
	dirty    []drmClipRect
	dirtyFB  uint32
}

// fakeDRM stands in for the kernel's DRM cards: files named like them in
// drmDir, each holding its name, by which the ioctls and mmap find it.
type fakeDRM struct {
	dir   string
	cards map[string]*fakeCard
}

// at is the n values a uAPI pointer (a __u64) points to.
func at[T any](p uint64, n uint32) []T {
	if p == 0 || n == 0 {
		return nil
	}
	return unsafe.Slice((*T)(*(*unsafe.Pointer)(unsafe.Pointer(&p))), n)
}

func newFakeDRM(t *testing.T) *fakeDRM {
	d := &fakeDRM{dir: t.TempDir(), cards: map[string]*fakeCard{}}
	oldDir, oldIoctl, oldMmap := drmDir, ioctl, mmap
	drmDir = d.dir
	names := map[uintptr]string{drmVersionReq: "VERSION", drmGetResReq: "GETRESOURCES", drmGetConnReq: "GETCONNECTOR",
		drmGetEncoderReq: "GETENCODER", drmCreateDumbReq: "CREATE_DUMB", drmMapDumbReq: "MAP_DUMB", drmAddFBReq: "ADDFB",
		drmSetCRTCReq: "SETCRTC", drmDirtyFBReq: "DIRTYFB"}
	ioctl = func(fd, req uintptr, arg unsafe.Pointer) error {
		c := d.card(fd)
		if c == nil || names[req] == "" {
			return syscall.ENOTTY
		}
		c.calls = append(c.calls, names[req])
		return c.ioctl(req, arg)
	}
	mmap = func(fd int, offset int64, length int) ([]byte, error) {
		c := d.card(uintptr(fd))
		if c == nil || offset != 1<<32 || length != len(c.buf) {
			return nil, syscall.EINVAL
		}
		return c.buf, nil
	}
	t.Cleanup(func() { drmDir, ioctl, mmap = oldDir, oldIoctl, oldMmap })
	return d
}

func (d *fakeDRM) add(t *testing.T, name string, c *fakeCard) string {
	d.cards[name] = c
	p := filepath.Join(d.dir, name)
	if err := os.WriteFile(p, []byte(name), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func (d *fakeDRM) card(fd uintptr) *fakeCard {
	buf := make([]byte, 16)
	n, _ := syscall.Pread(int(fd), buf, 0)
	return d.cards[string(buf[:max(n, 0)])]
}

func (c *fakeCard) ioctl(req uintptr, arg unsafe.Pointer) error {
	switch req {
	case drmVersionReq:
		v := (*drmVersion)(arg)
		if v.nameLen > 0 {
			copy(unsafe.Slice(v.name, v.nameLen), c.driver)
		}
		v.nameLen = uintptr(len(c.driver))
	case drmGetResReq:
		r := (*drmCardRes)(arg)
		var ids []uint32
		for _, k := range c.conns {
			ids = append(ids, k.id)
		}
		if int(r.CountConnectors) >= len(ids) {
			copy(at[uint32](r.Connectors, r.CountConnectors), ids)
		}
		if int(r.CountCRTCs) >= len(c.crtcs) {
			copy(at[uint32](r.CRTCs, r.CountCRTCs), c.crtcs)
		}
		r.CountConnectors, r.CountCRTCs = uint32(len(ids)), uint32(len(c.crtcs))
	case drmGetConnReq:
		g := (*drmGetConnector)(arg)
		for _, k := range c.conns {
			if k.id != g.ConnectorID {
				continue
			}
			if int(g.CountModes) >= len(k.modes) {
				copy(at[drmModeInfo](g.Modes, g.CountModes), k.modes)
			}
			if int(g.CountEncod) >= len(k.encoders) {
				copy(at[uint32](g.Encoders, g.CountEncod), k.encoders)
			}
			g.CountModes, g.CountEncod = uint32(len(k.modes)), uint32(len(k.encoders))
			g.EncoderID, g.ConnectorType, g.ConnectorTypeID, g.Connection = k.encoder, k.typ, k.typeID, 2
			if k.connected {
				g.Connection = drmConnected
			}
			return nil
		}
		return syscall.ENOENT
	case drmGetEncoderReq:
		e := (*drmGetEncoder)(arg)
		for _, x := range c.encs {
			if x.id == e.EncoderID {
				e.CRTCID, e.PossibleCRTCs = x.crtc, x.possible
				return nil
			}
		}
		return syscall.ENOENT
	case drmCreateDumbReq:
		db := (*drmCreateDumb)(arg)
		db.Handle, db.Pitch = 3, db.Width*db.BPP/8+64
		db.Size = uint64(db.Pitch) * uint64(db.Height)
		c.buf, c.pitch = make([]byte, db.Size), int(db.Pitch)
	case drmMapDumbReq:
		m := (*drmMapDumb)(arg)
		if m.Handle != 3 {
			return syscall.EINVAL
		}
		m.Offset = 1 << 32
	case drmAddFBReq:
		fb := (*drmFBCmd)(arg)
		c.fb = *fb
		fb.FBID = 9
	case drmSetCRTCReq:
		s := (*drmCRTC)(arg)
		c.set = *s
		c.setConns = append([]uint32(nil), at[uint32](s.SetConnectors, s.CountConnectors)...)
	case drmDirtyFBReq:
		x := (*drmFBDirty)(arg)
		c.dirty = append([]drmClipRect(nil), at[drmClipRect](x.Clips, x.NumClips)...)
		c.dirtyFB = x.FBID
		if c.noDirty {
			return syscall.ENOSYS
		}
	}
	return nil
}

func mode(w, h uint16, preferred bool) drmModeInfo {
	m := drmModeInfo{Clock: 60 * uint32(w) * uint32(h) / 1000, HDisplay: w, VDisplay: h, HTotal: w, VTotal: h, VRefresh: 60}
	copy(m.Name[:], fmt.Sprintf("%dx%d", w, h))
	if preferred {
		m.Type = drmModeTypePreferred
	}
	return m
}

// virtioCard is one of QEMU's virtio-gpu devices preferring w x h.
func virtioCard(w, h uint16) *fakeCard {
	return &fakeCard{driver: "virtio_gpu", crtcs: []uint32{33},
		conns: []fakeConn{{id: 34, typ: 15, typeID: 1, connected: true, modes: []drmModeInfo{mode(w, h, true), mode(1024, 768, false)}, encoder: 35, encoders: []uint32{35}}},
		encs:  []fakeEncoder{{id: 35, crtc: 33, possible: 1}}}
}

// shown is the card's buffer as a picture, and whether every pixel is
// black or white as a picture's.
func (c *fakeCard) shown(w, h int) (*picture, bool) {
	p := &picture{w: w, h: h, px: make([]bool, w*h)}
	ok := true
	for y := range h {
		for x := range w {
			px := c.buf[y*c.pitch+4*x : y*c.pitch+4*x+4]
			p.px[y*w+x] = bytes.Equal(px, []byte{0, 0, 0, 0xff})
			ok = ok && (p.px[y*w+x] || bytes.Equal(px, []byte{0xff, 0xff, 0xff, 0xff}))
		}
	}
	return p, ok
}

func outerFontFile(t *testing.T) {
	old := fontFile
	fontFile = fontAt(t, boxPSF(t))
	t.Cleanup(func() { fontFile = old })
}

// QEMU's flip: two virtio-gpu cards, the outer display the one preferring
// its size. The picture goes into a dumb buffer on that card's CRTC,
// black on white, all of it marked damaged; the log names the card and
// the picture's checksum, which the emulator's test compares with the
// display it dumps.
func TestOuterOnQEMUsSecondCard(t *testing.T) {
	log := logTo(t)
	outerFontFile(t)
	drm := newFakeDRM(t)
	inner := drm.add(t, "card0", virtioCard(480, 640))
	path := drm.add(t, "card1", virtioCard(144, 168))
	card, code := outer([]string{"-driver", "virtio_gpu", "-size", "144x168"})
	if card == nil {
		t.Fatalf("status %d:\n%s", code, log())
	}
	defer card.f.Close()
	c0, c1 := drm.cards["card0"], drm.cards["card1"]
	if strings.Contains(strings.Join(c0.calls, " "), "DUMB") || c0.set.CRTCID != 0 {
		t.Errorf("the inner display's card %s was asked %v", inner, c0.calls)
	}
	if want := "VERSION VERSION GETRESOURCES GETRESOURCES GETCONNECTOR GETCONNECTOR GETENCODER CREATE_DUMB MAP_DUMB ADDFB SETCRTC DIRTYFB"; strings.Join(c1.calls, " ") != want {
		t.Errorf("card1 was asked %v, want %s", c1.calls, want)
	}
	if c1.set.CRTCID != 33 || c1.set.FBID != 9 || c1.set.ModeValid != 1 || c1.set.Mode != mode(144, 168, true) || !reflect.DeepEqual(c1.setConns, []uint32{34}) {
		t.Errorf("SETCRTC %+v, connectors %v", c1.set, c1.setConns)
	}
	if c1.fb.Width != 144 || c1.fb.Height != 168 || c1.fb.Pitch != 144*4+64 || c1.fb.BPP != 32 || c1.fb.Depth != 24 || c1.fb.Handle != 3 {
		t.Errorf("ADDFB %+v", c1.fb)
	}
	if c1.dirtyFB != 9 || !reflect.DeepEqual(c1.dirty, []drmClipRect{{0, 0, 144, 168}}) {
		t.Errorf("DIRTYFB of %d: %v", c1.dirtyFB, c1.dirty)
	}
	want, _ := boxFont(t).layOut(outerText(""), 144, 168)
	got, ok := c1.shown(144, 168)
	if !ok || !reflect.DeepEqual(got, want) {
		t.Error("the buffer is not the picture, black on white")
	}
	zh := catalog(t, "zh-Hans")
	line := fmt.Sprintf("phone-rescue: outer display %s (virtio_gpu, Virtual-1, 144x168): Kario rescue mode / Open the lid | %s / %s; picture crc32 %08x\n",
		path, zh["Kario rescue mode"], zh["Open the lid"], crc32.ChecksumIEEE(want.pbm()))
	if log() != line {
		t.Errorf("log %q, want %q", log(), line)
	}
}

// The reference flip: the inner display's msm card and the memory LCD's.
// A card of another driver is closed at once, never asked for its modes;
// the connector taken is the first connected, its preferred mode, the
// CRTC one its encoder can take; a driver without DIRTYFB is no failure.
func TestOuterOnTheFlipsSharpCard(t *testing.T) {
	log := logTo(t)
	outerFontFile(t)
	drm := newFakeDRM(t)
	drm.add(t, "card0", &fakeCard{driver: "msm", crtcs: []uint32{90},
		conns: []fakeConn{{id: 91, typ: 16, typeID: 1, connected: true, modes: []drmModeInfo{mode(1080, 2400, true)}, encoder: 92, encoders: []uint32{92}}},
		encs:  []fakeEncoder{{id: 92, crtc: 90, possible: 1}}})
	path := drm.add(t, "card1", &fakeCard{driver: "sharp_memory_display", crtcs: []uint32{50, 51}, noDirty: true,
		conns: []fakeConn{
			{id: 40, typ: 19, typeID: 1, modes: []drmModeInfo{mode(144, 168, true)}, encoders: []uint32{42}},
			{id: 41, typ: 19, typeID: 2, connected: true, modes: []drmModeInfo{mode(200, 200, false), mode(144, 168, true)}, encoders: []uint32{42}},
		},
		encs: []fakeEncoder{{id: 42, possible: 2}}})
	card, code := outer([]string{"-lang", "es", "-driver", "sharp_memory_display", "-size", "144x168"})
	if card == nil {
		t.Fatalf("status %d:\n%s", code, log())
	}
	defer card.f.Close()
	if got := drm.cards["card0"].calls; !reflect.DeepEqual(got, []string{"VERSION", "VERSION"}) {
		t.Errorf("the msm card was asked %v", got)
	}
	c1 := drm.cards["card1"]
	if c1.set.CRTCID != 51 || !reflect.DeepEqual(c1.setConns, []uint32{41}) || c1.set.Mode != mode(144, 168, true) {
		t.Errorf("SETCRTC %+v on %v", c1.set, c1.setConns)
	}
	es := catalog(t, "es")
	if want := fmt.Sprintf("outer display %s (sharp_memory_display, SPI-2, 144x168): %s / %s; picture crc32 ", path, es["Kario rescue mode"], es["Open the lid"]); !strings.Contains(log(), want) {
		t.Errorf("log %q lacks %q", log(), want)
	}
	if _, ok := c1.shown(144, 168); !ok {
		t.Error("the buffer is not black and white")
	}
}

// The card is waited for while its driver comes up (a module loaded just
// now, its SPI bus probing); without it after -wait, the cards seen are
// said and nothing is drawn.
func TestOuterWaitsForItsCard(t *testing.T) {
	log := logTo(t)
	outerFontFile(t)
	drm := newFakeDRM(t)
	drm.add(t, "card0", virtioCard(480, 640))
	clock := time.Unix(1_800_000_000, 0)
	slept, appear := 0, 3
	oldNow, oldSleep := now, sleep
	now = func() time.Time { return clock }
	sleep = func(d time.Duration) {
		clock = clock.Add(d)
		if slept++; slept == appear {
			drm.add(t, "card1", virtioCard(144, 168))
		}
	}
	t.Cleanup(func() { now, sleep = oldNow, oldSleep })
	card, code := outer([]string{"-driver", "virtio_gpu", "-size", "144x168"})
	if card == nil || slept != 3 {
		t.Fatalf("status %d after %d looks:\n%s", code, slept, log())
	}
	card.f.Close()

	drm = newFakeDRM(t)
	drm.add(t, "card0", virtioCard(480, 640))
	drm.add(t, "card2", &fakeCard{driver: "msm"})
	slept, appear = 0, -1
	if card, code := outer([]string{"-wait", "1s", "-driver", "virtio_gpu", "-size", "144x168"}); card != nil || code != 1 {
		t.Fatalf("no outer card: %v, status %d", card, code)
	}
	if want := fmt.Sprintf("phone-rescue: outer display: no virtio_gpu card at 144x168 (%s/card0 virtio_gpu 480x640, %s/card2 msm)\n", drm.dir, drm.dir); !strings.HasSuffix(log(), want) {
		t.Errorf("log %q, want it to end in %q", log(), want)
	}
	if slept != 4 {
		t.Errorf("%d looks in 1s", slept)
	}
	newFakeDRM(t)
	if card, _ := outer([]string{"-wait", "0s", "-driver", "virtio_gpu", "-size", "144x168"}); card != nil || !strings.Contains(log(), "(no "+drmDir+"/card*)") {
		t.Errorf("no cards at all: %v\n%s", card, log())
	}
}

func TestOuterRefuses(t *testing.T) {
	log := logTo(t)
	for _, args := range [][]string{nil, {"-driver", "virtio_gpu"}, {"-size", "144x168"}, {"-driver", "x", "-size", "144"},
		{"-driver", "x", "-size", "0x168"}, {"-driver", "x", "-size", "144x168", "more"}} {
		if card, code := outer(args); card != nil || code != 2 {
			t.Errorf("outer %q: status %d", args, code)
		}
	}
	old := fontFile
	fontFile = filepath.Join(t.TempDir(), "none.psf")
	t.Cleanup(func() { fontFile = old })
	if card, code := outer([]string{"-driver", "virtio_gpu", "-size", "144x168"}); card != nil || code != 1 || !strings.Contains(log(), "outer display: no glyphs: ") {
		t.Errorf("no font: status %d\n%s", code, log())
	}
}
