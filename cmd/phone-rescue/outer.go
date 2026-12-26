package main

import (
	"errors"
	"flag"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/i18n"
)

// The outer display's text: the glyphs of fontFile at their source's
// size, GNU Unifont's 8x16 and 16x16 cells, which the font doubles.
const (
	outerRow    = 16
	outerMargin = 2
	// outerLead is between the lines of a language, outerGap between
	// the languages.
	outerLead = 4
	outerGap  = 16
)

// outerText is what the outer display says: rescue mode, and to open the
// lid, where the inner display has its screens. In the user's language
// when rescue mode knows it, else in English and Simplified Chinese.
func outerText(lang string) [][]string {
	if l := i18n.Canonical(lang); l != "" {
		return [][]string{outerLines(tr.In(l))}
	}
	return [][]string{outerLines(tr.In(i18n.English)), outerLines(tr.In(i18n.SimplifiedChinese))}
}

func outerLines(tr *i18n.Catalog) []string {
	return []string{tr.T("Kario rescue mode"), tr.T("Open the lid")}
}

// half is r's glyph as its source drew it, 16 rows of up to 16 dots, the
// leftmost the highest bit, and how wide it is: 16 for a Han character or
// one with dots beyond the middle 16 of the cell (where the generator
// centres an 8-dot glyph), else 8. A character the font lacks is U+FFFD's
// glyph, else '?'s.
func (f *font) half(r rune) (rows [outerRow]uint16, w int) {
	i, ok := f.chars[r]
	if !ok {
		if i, ok = f.chars[0xfffd]; !ok {
			i = f.chars['?']
		}
	}
	var cell [fontRows]uint32
	for y := range cell {
		off := (i*fontRows + y) * 4
		cell[y] = uint32(f.data[off])<<24 | uint32(f.data[off+1])<<16 | uint32(f.data[off+2])<<8 | uint32(f.data[off+3])
	}
	w = 8
	for _, v := range cell {
		if v&0xff0000ff != 0 {
			w = 16
		}
	}
	if cjk(r) {
		w = 16
	}
	left := (fontRows - 2*w) / 2
	for y := range rows {
		for x := range w {
			if cell[2*y]>>(31-left-2*x)&1 != 0 {
				rows[y] |= 1 << (15 - x)
			}
		}
	}
	return rows, w
}

func (f *font) dots(s string) int {
	n := 0
	for _, r := range s {
		_, w := f.half(r)
		n += w
	}
	return n
}

// wrapDots breaks a paragraph into lines of at most max dots where wrap
// breaks lines (units), cutting a word longer than a line.
func (f *font) wrapDots(p string, max int) []string {
	var out []string
	cur := ""
	for _, u := range units(printable(p)) {
		w := u.text
		for f.dots(w) > max {
			rs := []rune(w)
			n := 1
			for n < len(rs) && f.dots(string(rs[:n+1])) <= max {
				n++
			}
			if cur != "" {
				out = append(out, cur)
				cur = ""
			}
			out = append(out, string(rs[:n]))
			w = string(rs[n:])
		}
		sep := ""
		if u.space {
			sep = " "
		}
		switch {
		case w == "":
		case cur == "":
			cur = w
		case f.dots(cur+sep+w) <= max:
			cur += sep + w
		default:
			out = append(out, cur)
			cur = w
		}
	}
	if cur != "" || len(out) == 0 {
		out = append(out, cur)
	}
	return out
}

// A picture is the outer display's, a dot each pixel, true where black.
type picture struct {
	w, h int
	px   []bool
}

func (p *picture) black(x, y int) bool {
	return x >= 0 && y >= 0 && x < p.w && y < p.h && p.px[y*p.w+x]
}

// pbm is the picture as a binary PBM (netpbm's P4), as phone-paint writes
// its outer display's: the QEMU test's checksum is of it.
func (p *picture) pbm() []byte {
	out := []byte(fmt.Sprintf("P4\n%d %d\n", p.w, p.h))
	for y := range p.h {
		row := make([]byte, (p.w+7)/8)
		for x := range p.w {
			if p.black(x, y) {
				row[x/8] |= 0x80 >> (x % 8)
			}
		}
		out = append(out, row...)
	}
	return out
}

func (f *font) text(p *picture, s string, x, y int) {
	for _, r := range s {
		rows, w := f.half(r)
		for dy, row := range rows {
			for dx := range w {
				if row>>(15-dx)&1 != 0 && x+dx >= 0 && x+dx < p.w && y+dy >= 0 && y+dy < p.h {
					p.px[(y+dy)*p.w+x+dx] = true
				}
			}
		}
		x += w
	}
}

// layOut draws paragraphs on a w x h picture, black on white: each
// broken into lines within the margins, every line centred, the whole
// centred top to bottom. An error where they do not fit.
func (f *font) layOut(paras [][]string, w, h int) (*picture, error) {
	if f.width != fontRows || f.height != fontRows {
		return nil, fmt.Errorf("a %dx%d font, not the generator's 32x32", f.width, f.height)
	}
	var lines [][]string
	height := 0
	for i, para := range paras {
		var ls []string
		for _, s := range para {
			ls = append(ls, f.wrapDots(s, w-2*outerMargin)...)
		}
		lines = append(lines, ls)
		height += len(ls)*outerRow + (len(ls)-1)*outerLead
		if i > 0 {
			height += outerGap
		}
	}
	if height > h {
		return nil, fmt.Errorf("%d rows of text on %d", height, h)
	}
	p := &picture{w: w, h: h, px: make([]bool, w*h)}
	y := (h - height) / 2
	for i, ls := range lines {
		if i > 0 {
			y += outerGap
		}
		for j, l := range ls {
			if j > 0 {
				y += outerLead
			}
			f.text(p, l, (w-f.dots(l))/2, y)
			y += outerRow
		}
	}
	return p, nil
}

// The DRM uAPI's structures (include/uapi/drm/drm.h, drm_mode.h) as the
// kernel lays them out, those a dumb buffer on one CRTC takes.
type drmVersion struct {
	major, minor, patch int32
	nameLen             uintptr
	name                *byte
	dateLen             uintptr
	date                *byte
	descLen             uintptr
	desc                *byte
}

type drmModeInfo struct {
	Clock                                         uint32
	HDisplay, HSyncStart, HSyncEnd, HTotal, HSkew uint16
	VDisplay, VSyncStart, VSyncEnd, VTotal, VScan uint16
	VRefresh, Flags, Type                         uint32
	Name                                          [32]byte
}

type drmCardRes struct {
	FBs, CRTCs, Connectors, Encoders                  uint64
	CountFBs, CountCRTCs, CountConnectors, CountEncod uint32
	MinWidth, MaxWidth, MinHeight, MaxHeight          uint32
}

type drmGetConnector struct {
	Encoders, Modes, Props, PropValues uint64
	CountModes, CountProps, CountEncod uint32
	EncoderID, ConnectorID             uint32
	ConnectorType, ConnectorTypeID     uint32
	Connection, MMWidth, MMHeight      uint32
	Subpixel, Pad                      uint32
}

type drmGetEncoder struct {
	EncoderID, EncoderType, CRTCID, PossibleCRTCs, PossibleClones uint32
}

type drmCRTC struct {
	SetConnectors                       uint64
	CountConnectors, CRTCID, FBID, X, Y uint32
	GammaSize, ModeValid                uint32
	Mode                                drmModeInfo
}

type drmCreateDumb struct {
	Height, Width, BPP, Flags, Handle, Pitch uint32
	Size                                     uint64
}

type drmMapDumb struct {
	Handle, Pad uint32
	Offset      uint64
}

type drmFBCmd struct {
	FBID, Width, Height, Pitch, BPP, Depth, Handle uint32
}

type drmClipRect struct{ X1, Y1, X2, Y2 uint16 }

type drmFBDirty struct {
	FBID, Flags, Color, NumClips uint32
	Clips                        uint64
}

func drmIOWR(nr, size uintptr) uintptr { return 3<<30 | size<<16 | 'd'<<8 | nr }

var (
	drmVersionReq    = drmIOWR(0x00, unsafe.Sizeof(drmVersion{}))
	drmGetResReq     = drmIOWR(0xA0, unsafe.Sizeof(drmCardRes{}))
	drmSetCRTCReq    = drmIOWR(0xA2, unsafe.Sizeof(drmCRTC{}))
	drmGetEncoderReq = drmIOWR(0xA6, unsafe.Sizeof(drmGetEncoder{}))
	drmGetConnReq    = drmIOWR(0xA7, unsafe.Sizeof(drmGetConnector{}))
	drmAddFBReq      = drmIOWR(0xAE, unsafe.Sizeof(drmFBCmd{}))
	drmDirtyFBReq    = drmIOWR(0xB1, unsafe.Sizeof(drmFBDirty{}))
	drmCreateDumbReq = drmIOWR(0xB2, unsafe.Sizeof(drmCreateDumb{}))
	drmMapDumbReq    = drmIOWR(0xB3, unsafe.Sizeof(drmMapDumb{}))
)

const (
	drmConnected         = 1
	drmModeTypePreferred = 1 << 3
)

// connectorTypes are DRM_MODE_CONNECTOR_*'s names, as the kernel prints
// them (drm_connector_enum_list).
var connectorTypes = []string{"Unknown", "VGA", "DVI-I", "DVI-D", "DVI-A", "Composite", "SVIDEO", "LVDS", "Component", "DIN",
	"DP", "HDMI-A", "HDMI-B", "TV", "eDP", "Virtual", "DSI", "DPI", "Writeback", "SPI", "USB"}

func connectorName(typ, id uint32) string {
	name := "Unknown"
	if int(typ) < len(connectorTypes) {
		name = connectorTypes[typ]
	}
	return fmt.Sprintf("%s-%d", name, id)
}

func drmIoctl(fd, req uintptr, arg unsafe.Pointer) error {
	for {
		err := ioctl(fd, req, arg)
		if !errors.Is(err, unix.EINTR) && !errors.Is(err, unix.EAGAIN) {
			return err
		}
	}
}

func ptr[T any](s []T) uint64 {
	if len(s) == 0 {
		return 0
	}
	return uint64(uintptr(unsafe.Pointer(&s[0])))
}

// mmap maps a dumb buffer (tests give memory of their own).
var mmap = func(fd int, offset int64, length int) ([]byte, error) {
	return unix.Mmap(fd, offset, length, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
}

// drmDir is where the cards are (tests point it elsewhere).
var drmDir = "/dev/dri"

// An outerCard is the outer display's DRM card, open: the first to open a
// card with no master becomes its master, which setting a CRTC takes.
type outerCard struct {
	f                 *os.File
	path, driver, con string
	conn, crtc        uint32
	mode              drmModeInfo
}

func drmDriver(fd uintptr) (string, error) {
	var v drmVersion
	if err := drmIoctl(fd, drmVersionReq, unsafe.Pointer(&v)); err != nil {
		return "", err
	}
	if v.nameLen == 0 {
		return "", nil
	}
	name := make([]byte, v.nameLen)
	v = drmVersion{nameLen: uintptr(len(name)), name: &name[0]}
	err := drmIoctl(fd, drmVersionReq, unsafe.Pointer(&v))
	runtime.KeepAlive(name)
	return string(name[:min(int(v.nameLen), len(name))]), err
}

func drmResources(fd uintptr) (conns, crtcs []uint32, err error) {
	for {
		var res drmCardRes
		if err := drmIoctl(fd, drmGetResReq, unsafe.Pointer(&res)); err != nil {
			return nil, nil, err
		}
		want := res
		conns, crtcs = make([]uint32, want.CountConnectors), make([]uint32, want.CountCRTCs)
		res = drmCardRes{CountConnectors: want.CountConnectors, CountCRTCs: want.CountCRTCs, Connectors: ptr(conns), CRTCs: ptr(crtcs)}
		err := drmIoctl(fd, drmGetResReq, unsafe.Pointer(&res))
		runtime.KeepAlive(conns)
		runtime.KeepAlive(crtcs)
		if err != nil {
			return nil, nil, err
		}
		if res.CountConnectors <= want.CountConnectors && res.CountCRTCs <= want.CountCRTCs {
			return conns[:res.CountConnectors], crtcs[:res.CountCRTCs], nil
		}
	}
}

// drmConnector: a connector, its modes and its encoders, asked for until
// the counts hold (a monitor plugged in between the two calls).
func drmConnector(fd uintptr, id uint32) (drmGetConnector, []drmModeInfo, []uint32, error) {
	for {
		c := drmGetConnector{ConnectorID: id}
		if err := drmIoctl(fd, drmGetConnReq, unsafe.Pointer(&c)); err != nil {
			return c, nil, nil, err
		}
		nm, ne := c.CountModes, c.CountEncod
		modes, encs := make([]drmModeInfo, nm), make([]uint32, ne)
		c = drmGetConnector{ConnectorID: id, CountModes: nm, Modes: ptr(modes), CountEncod: ne, Encoders: ptr(encs)}
		err := drmIoctl(fd, drmGetConnReq, unsafe.Pointer(&c))
		runtime.KeepAlive(modes)
		runtime.KeepAlive(encs)
		if err != nil {
			return c, nil, nil, err
		}
		if c.CountModes <= nm && c.CountEncod <= ne {
			return c, modes[:c.CountModes], encs[:c.CountEncod], nil
		}
	}
}

// openOuter opens the card at path where it is the outer display's, as
// phone-paint tells it (paint/src/outer.rs's is_outer): of driver, its
// first connected connector preferring w x h (else having that mode
// first), with a CRTC for it. Else nil, and what the card is.
func openOuter(path, driver string, w, h int) (*outerCard, string) {
	f, err := os.OpenFile(path, os.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Sprintf("%s (%v)", path, err)
	}
	c, seen := cardIsOuter(f, path, driver, w, h)
	if c == nil {
		f.Close()
	}
	return c, seen
}

func cardIsOuter(f *os.File, path, driver string, w, h int) (*outerCard, string) {
	fd := f.Fd()
	name, err := drmDriver(fd)
	if err != nil {
		return nil, fmt.Sprintf("%s (no driver: %v)", path, err)
	}
	if name != driver {
		return nil, path + " " + name
	}
	conns, crtcs, err := drmResources(fd)
	if err != nil {
		return nil, fmt.Sprintf("%s %s (no modesetting: %v)", path, name, err)
	}
	for _, id := range conns {
		c, modes, encs, err := drmConnector(fd, id)
		if err != nil || c.Connection != drmConnected || len(modes) == 0 {
			continue
		}
		mode := modes[0]
		for _, m := range modes {
			if m.Type&drmModeTypePreferred != 0 {
				mode = m
				break
			}
		}
		if int(mode.HDisplay) != w || int(mode.VDisplay) != h {
			return nil, fmt.Sprintf("%s %s %dx%d", path, name, mode.HDisplay, mode.VDisplay)
		}
		crtc := uint32(0)
		if c.EncoderID != 0 {
			e := drmGetEncoder{EncoderID: c.EncoderID}
			if drmIoctl(fd, drmGetEncoderReq, unsafe.Pointer(&e)) == nil {
				crtc = e.CRTCID
			}
		}
		for _, enc := range encs {
			e := drmGetEncoder{EncoderID: enc}
			if crtc != 0 || drmIoctl(fd, drmGetEncoderReq, unsafe.Pointer(&e)) != nil {
				continue
			}
			for i, cid := range crtcs {
				if e.PossibleCRTCs&(1<<i) != 0 {
					crtc = cid
					break
				}
			}
		}
		if crtc == 0 {
			return nil, fmt.Sprintf("%s %s %dx%d (no CRTC drives it)", path, name, w, h)
		}
		return &outerCard{f: f, path: path, driver: name, con: connectorName(c.ConnectorType, c.ConnectorTypeID),
			conn: c.ConnectorID, crtc: crtc, mode: mode}, ""
	}
	return nil, path + " " + name + " (nothing connected)"
}

// findOuter: the first card (by number) that is the outer display's.
func findOuter(driver string, w, h int) (*outerCard, error) {
	paths, _ := filepath.Glob(filepath.Join(drmDir, "card[0-9]*"))
	sort.Slice(paths, func(a, b int) bool {
		na, _ := strconv.Atoi(strings.TrimPrefix(filepath.Base(paths[a]), "card"))
		nb, _ := strconv.Atoi(strings.TrimPrefix(filepath.Base(paths[b]), "card"))
		return na < nb
	})
	var seen []string
	for _, p := range paths {
		c, s := openOuter(p, driver, w, h)
		if c != nil {
			return c, nil
		}
		seen = append(seen, s)
	}
	said := strings.Join(seen, ", ")
	if said == "" {
		said = "no " + filepath.Join(drmDir, "card*")
	}
	return nil, fmt.Errorf("no %s card at %dx%d (%s)", driver, w, h, said)
}

// show puts the picture on the card in one XRGB8888 dumb buffer: drawn,
// its CRTC set, then all of it marked damaged (the sharp-memory driver
// clears the panel when its CRTC goes on, and sends what is damaged; a
// driver that scans its buffer out has no DIRTYFB: ENOSYS).
func (c *outerCard) show(p *picture) error {
	fd := c.f.Fd()
	w, h := int(c.mode.HDisplay), int(c.mode.VDisplay)
	if p.w != w || p.h != h {
		return fmt.Errorf("a %dx%d picture for %dx%d", p.w, p.h, w, h)
	}
	db := drmCreateDumb{Width: uint32(w), Height: uint32(h), BPP: 32}
	if err := drmIoctl(fd, drmCreateDumbReq, unsafe.Pointer(&db)); err != nil {
		return fmt.Errorf("CREATE_DUMB: %v", err)
	}
	md := drmMapDumb{Handle: db.Handle}
	if err := drmIoctl(fd, drmMapDumbReq, unsafe.Pointer(&md)); err != nil {
		return fmt.Errorf("MAP_DUMB: %v", err)
	}
	buf, err := mmap(int(fd), int64(md.Offset), int(db.Size))
	if err != nil {
		return fmt.Errorf("mmap: %v", err)
	}
	pitch := int(db.Pitch)
	if pitch < 4*w || len(buf) < pitch*h {
		return fmt.Errorf("a dumb buffer of %d bytes, %d a row, for %dx%d", len(buf), pitch, w, h)
	}
	for y := range h {
		for x := range w {
			px := buf[y*pitch+4*x : y*pitch+4*x+4]
			if p.black(x, y) {
				copy(px, []byte{0, 0, 0, 0xff})
			} else {
				copy(px, []byte{0xff, 0xff, 0xff, 0xff})
			}
		}
	}
	fb := drmFBCmd{Width: uint32(w), Height: uint32(h), Pitch: db.Pitch, BPP: 32, Depth: 24, Handle: db.Handle}
	if err := drmIoctl(fd, drmAddFBReq, unsafe.Pointer(&fb)); err != nil {
		return fmt.Errorf("ADDFB: %v", err)
	}
	conns := []uint32{c.conn}
	set := drmCRTC{SetConnectors: ptr(conns), CountConnectors: 1, CRTCID: c.crtc, FBID: fb.FBID, ModeValid: 1, Mode: c.mode}
	err = drmIoctl(fd, drmSetCRTCReq, unsafe.Pointer(&set))
	runtime.KeepAlive(conns)
	if err != nil {
		return fmt.Errorf("SETCRTC: %v", err)
	}
	clips := []drmClipRect{{0, 0, uint16(w), uint16(h)}}
	dirty := drmFBDirty{FBID: fb.FBID, NumClips: 1, Clips: ptr(clips)}
	err = drmIoctl(fd, drmDirtyFBReq, unsafe.Pointer(&dirty))
	runtime.KeepAlive(clips)
	if err != nil && !errors.Is(err, unix.ENOSYS) {
		return fmt.Errorf("DIRTYFB: %v", err)
	}
	return nil
}

func parseSize(s string) (w, h int, ok bool) {
	a, b, found := strings.Cut(s, "x")
	w, errw := strconv.Atoi(a)
	h, errh := strconv.Atoi(b)
	return w, h, found && errw == nil && errh == nil && w > 0 && h > 0 && w <= 4096 && h <= 4096
}

// outer draws the outer display's text and puts it on its card, waiting
// for the card while its driver comes up: the card, held open, or the
// exit status.
func outer(args []string) (*outerCard, int) {
	fl := flag.NewFlagSet("outer", flag.ExitOnError)
	lang := fl.String("lang", "", "the user's language (the persistent area's copy); English and Simplified Chinese without")
	driver := fl.String("driver", "", "the outer display's DRM driver, as DRM_IOCTL_VERSION names it")
	size := fl.String("size", "", "its size, WxH")
	wait := fl.Duration("wait", 30*time.Second, "how long to wait for its card")
	_ = fl.Parse(args)
	w, h, ok := parseSize(*size)
	if *driver == "" || !ok || fl.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: phone-rescue outer [-lang TAG] [-wait D] -driver NAME -size WxH")
		return nil, 2
	}
	raw, err := os.ReadFile(fontFile)
	if err != nil {
		logf("outer display: no glyphs: %v", err)
		return nil, 1
	}
	f, err := parseFont(raw)
	if err != nil {
		logf("outer display: %s: %v", fontFile, err)
		return nil, 1
	}
	text := outerText(*lang)
	pic, err := f.layOut(text, w, h)
	if err != nil {
		logf("outer display: the text does not fit: %v", err)
		return nil, 1
	}
	deadline := now().Add(*wait)
	var card *outerCard
	for {
		if card, err = findOuter(*driver, w, h); card != nil {
			break
		}
		if !now().Before(deadline) {
			logf("outer display: %v", err)
			return nil, 1
		}
		sleep(250 * time.Millisecond)
	}
	if err := card.show(pic); err != nil {
		card.f.Close()
		logf("outer display: %s: %v", card.path, err)
		return nil, 1
	}
	var said []string
	for _, para := range text {
		said = append(said, strings.Join(para, " / "))
	}
	logf("outer display %s (%s, %s, %dx%d): %s; picture crc32 %08x", card.path, card.driver, card.con, w, h, strings.Join(said, " | "),
		crc32.ChecksumIEEE(pic.pbm()))
	return card, 0
}

// outerMain holds the card open until the phone restarts or powers off:
// closing it would take the picture's framebuffer away and turn its CRTC
// off, which clears a memory LCD.
func outerMain(args []string) int {
	card, code := outer(args)
	if card == nil {
		return code
	}
	for {
		time.Sleep(time.Hour)
		runtime.KeepAlive(card)
	}
}
