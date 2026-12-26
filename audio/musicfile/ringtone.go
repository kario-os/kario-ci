package musicfile

import (
	"bytes"
	"errors"
	"math"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// The ringtones of older phones that EAS plays (midi.go): RTTTL and its
// RTX extension, iMelody, Nokia's OTA (Smart Messaging). Each is read as
// Sonivox EAS 4.0.2's parser reads it (arm-wt-22k/lib_src/eas_rtttl.c,
// eas_imelody.c, eas_ota.c), its quirks with it: a file is one only if EAS
// takes it for one, and its length is EAS_ParseMetaData's (phone-midi -l),
// counted in EAS's 256ths of a millisecond with its integer widths, a
// repeat played the times it says, one played for ever once, a length of
// 0x7fffffff>>8 ms and more cut there.

// easMaxMS is the longest length EAS_ParseMetaData gives.
const easMaxMS = math.MaxInt32 >> 8

// maxRingWork bounds the bytes a file's reading takes: repeats can make
// EAS read a file thousands of times over, phone-midi -l with it.
const maxRingWork = 64 << 20

var (
	errRingEOF    = errors.New("a ringtone cut short")
	errRingFormat = errors.New("not a ringtone EAS plays")
	errRingWork   = errors.New("a ringtone whose repeats take too long to read")
)

// easFile is a file as EAS reads it through phone-midi's reader: a seek
// goes anywhere, a read off either end is the end of the file.
type easFile struct {
	b    []byte
	pos  int32
	work int
}

func (f *easFile) byte() (byte, error) {
	if f.work++; f.work > maxRingWork {
		return 0, errRingWork
	}
	if f.pos < 0 || int(f.pos) >= len(f.b) {
		return 0, errRingEOF
	}
	c := f.b[f.pos]
	f.pos++
	return c, nil
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
func isSpace(c byte) bool { return c >= 9 && c <= 13 || c == ' ' }

func toLower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c | 0x20
	}
	return c
}

func toUpper(c byte) byte {
	if c >= 'a' && c <= 'z' {
		return c &^ 0x20
	}
	return c
}

// ringMS is EAS_ParseMetaData's length of a ringtone: the parser's time
// (in 256ths of a ms) when an event ends it.
func ringMS(time *int32, event func() (bool, error)) (int64, error) {
	for {
		ms := *time >> 8
		if uint32(ms) >= easMaxMS {
			return easMaxMS, nil
		}
		stop, err := event()
		if err != nil {
			return 0, err
		}
		if stop {
			return int64(ms), nil
		}
	}
}

// textTitle is a ringtone's name as the file has it, when it is text.
func textTitle(b []byte) string {
	if !utf8.Valid(b) {
		return ""
	}
	return string(bytes.TrimFunc(b, func(r rune) bool { return unicode.IsSpace(r) || r == 0 }))
}

// RTTTL (eas_rtttl.c): "name:controls:notes", the controls d (duration),
// o (octave), b (tempo) and RTX's l (loops) and s (style).
type rtttl struct {
	f            easFile
	title        []byte
	time         int32
	tick         int32
	restTicks    int32
	repeatOffset int32
	repeatCount  uint8
	played       bool
	dataByte     byte
	style        byte
	note         uint8
	octave       uint8
	duration     int8
}

const (
	rtttlRest     = 1
	rtttlForever  = 15
	rtttlTickConv = 1920000
)

var rtttlNotes = [8]uint8{21, 23, 12, 14, 16, 17, 19, 23}

// readRTTTL: ok is EAS taking b for RTTTL (its header reads).
func readRTTTL(b []byte) (s smf, ok bool, err error) {
	r := &rtttl{f: easFile{b: b}}
	if r.header() != nil {
		return smf{}, false, nil
	}
	ms, err := ringMS(&r.time, r.event)
	if err != nil {
		return smf{}, true, err
	}
	return smf{ms: ms, title: textTitle(r.title)}, true, nil
}

func (r *rtttl) header() error {
	r.time, r.tick, r.note, r.duration, r.restTicks, r.octave = 0, 30476, 0, 4, 0, 60
	r.repeatOffset, r.repeatCount, r.style, r.dataByte = -1, 0, 'n', 0
	r.f.pos = 0
	r.title = r.title[:0]
	i := 0
	for ; i < 32; i++ {
		c, err := r.f.byte()
		if err != nil {
			return err
		}
		if c == ':' {
			break
		}
		r.title = append(r.title, c)
	}
	if i == 32 {
		return errRingFormat
	}
	for {
		control, err := r.next()
		if err != nil {
			return err
		}
		eq, err := r.next()
		if err != nil {
			return err
		}
		if eq != '=' {
			return errRingFormat
		}
		switch control {
		case 'b':
			err = r.tempo()
		case 'd':
			var d int8
			if d, err = r.durationOf(); err == nil {
				r.duration = d
			}
		case 'l':
			var n int32
			if n, err = r.number(); err == nil && (n < 0 || n > 15) {
				err = errRingFormat
			}
			r.repeatCount = uint8(n)
		case 'o':
			err = r.octaveOf(&r.octave)
		case 's':
			err = r.styleOf()
		default:
			err = errRingFormat
		}
		if err != nil {
			return err
		}
		sep, err := r.next()
		if err != nil {
			return err
		}
		if sep == ':' {
			break
		}
		if sep != ',' {
			return errRingFormat
		}
	}
	r.repeatOffset = r.f.pos
	r.played = false
	return nil
}

// next is the next character that is not a space, in lower case.
func (r *rtttl) next() (byte, error) {
	for {
		c := r.dataByte
		if c != 0 {
			r.dataByte = 0
		} else {
			var err error
			if c, err = r.f.byte(); err != nil {
				return 0, err
			}
		}
		if !isSpace(c) {
			return toLower(c), nil
		}
	}
}

// peek is next, the character kept for the next read.
func (r *rtttl) peek() (byte, error) {
	for {
		if r.dataByte == 0 {
			c, err := r.f.byte()
			if err != nil {
				return 0, err
			}
			r.dataByte = c
		}
		if !isSpace(r.dataByte) {
			return toLower(r.dataByte), nil
		}
		r.dataByte = 0
	}
}

// number is -1 when no digit comes.
func (r *rtttl) number() (int32, error) {
	v, n := int32(-1), int32(0)
	for {
		c, err := r.peek()
		if err != nil {
			if errors.Is(err, errRingEOF) && v != -1 {
				return v, nil
			}
			return v, err
		}
		if !isDigit(c) {
			return v, nil
		}
		r.dataByte = 0
		if n > 100 {
			return v, errRingFormat
		}
		n = n*10 + int32(c-'0')
		v = n
	}
}

// durationOf is a note value (1, 2, 4 ... 32) in 32nd notes.
func (r *rtttl) durationOf() (int8, error) {
	n, err := r.number()
	if err != nil {
		return 0, err
	}
	switch n {
	case 1, 2, 4, 8, 16, 32:
	default:
		return 0, errRingFormat
	}
	d := int8(64)
	for ; n != 0; n >>= 1 {
		d >>= 1
	}
	return d, nil
}

func (r *rtttl) octaveOf(o *uint8) error {
	n, err := r.number()
	if err != nil {
		return err
	}
	if n < 4 || n > 7 {
		return errRingFormat
	}
	*o = uint8(n * 12)
	return nil
}

func (r *rtttl) tempo() error {
	n, err := r.number()
	if err != nil {
		return err
	}
	if n < 25 || n > 900 {
		return errRingFormat
	}
	r.tick = rtttlTickConv / n
	return nil
}

func (r *rtttl) styleOf() error {
	c, err := r.next()
	if err != nil {
		return err
	}
	if c != 's' && c != 'n' && c != 'c' {
		return errRingFormat
	}
	r.style = c
	return nil
}

// event is RTTTL_Event as EAS_ParseMetaData runs it: true at the end.
func (r *rtttl) event() (bool, error) {
	if r.note != 0 {
		r.note = 0
		if r.restTicks != 0 {
			r.time += r.restTicks
			r.restTicks = 0
			return false, nil
		}
	}
	octave := r.octave
	var note uint8
	ticks := int32(r.duration) * r.tick
	for {
		c, err := r.next()
		if err != nil {
			if !errors.Is(err, errRingEOF) {
				return false, err
			}
			if note == 0 {
				if r.repeatCount == 0 || r.repeatCount == rtttlForever {
					return true, nil
				}
				r.repeatCount--
				if !r.played {
					return false, errRingFormat
				}
				r.f.pos = r.repeatOffset
				r.played = false
				continue
			}
			c, err = ',', nil
		}
		switch {
		case c == 'b':
			c, err := r.peek()
			if err != nil {
				return false, err
			}
			if !isDigit(c) {
				note = rtttlNotes[1]
				break
			}
			n, err := r.number()
			if err != nil {
				return false, err
			}
			switch {
			case n >= 4 && n <= 7:
				octave = uint8(n)
			case n >= 25 && n <= 900:
				r.tick = rtttlTickConv / n
			default:
				return false, errRingFormat
			}
		case c == 'o':
			err = r.octaveOf(&r.octave)
		case c == 's':
			err = r.styleOf()
		case isDigit(c):
			r.dataByte = c
			if note == 0 {
				var d int8
				d, err = r.durationOf()
				ticks = int32(d) * r.tick
			} else {
				err = r.octaveOf(&octave)
			}
		case c >= 'a' && c <= 'h':
			note = rtttlNotes[c-'a']
		case c == 'p':
			note = rtttlRest
		case c == '.':
			if ticks>>1 > math.MaxInt32-ticks {
				return false, errRingFormat
			}
			ticks += ticks >> 1
		case c == '#':
			if note != 0 {
				note++
			}
		case c == ',' && note != 0:
			r.played = true
			if note == rtttlRest {
				if ticks > math.MaxInt32-r.time {
					return false, errRingFormat
				}
				r.time += ticks
				return false, nil
			}
			r.note = note + octave
			switch r.style {
			case 'n':
				r.restTicks = ticks >> 4
			case 'c':
				r.restTicks = 0
			case 's':
				r.restTicks = ticks >> 1
			}
			if ticks-r.restTicks > math.MaxInt32-r.time {
				return false, errRingFormat
			}
			r.time += ticks - r.restTicks
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
}

// iMelody (eas_imelody.c): lines BEGIN:IMELODY ... MELODY: ... END:IMELODY,
// read 75 characters at a time.
type imelody struct {
	f            easFile
	title        []byte
	time         int32
	tick         int32
	restTicks    int32
	startLine    int32
	repeatOffset int32
	repeatTime   int32
	repeatCount  int16
	style        uint8
	index        uint8
	octave       uint8
	volume       uint8
	note         uint8
	modifier     int8
	buf          [imyLine + 1]byte
}

const imyLine = 75

const (
	imyBegin = iota
	imyVersion
	imyFormat
	imyName
	imyComposer
	imyBeat
	imyStyle
	imyVolume
	imyMelody
	imyEnd
	imyNone
)

var imyTokens = [...]string{"BEGIN:IMELODY", "VERSION:", "FORMAT:CLASS", "NAME:", "COMPOSER:", "BEAT:", "STYLE:", "VOLUME:", "MELODY:", "END:IMELODY"}

var imyNotes = [7]int8{9, 11, 0, 2, 4, 5, 7}

// readIMelody: ok is EAS taking b for iMelody (its first line).
func readIMelody(b []byte) (s smf, ok bool, err error) {
	m := &imelody{f: easFile{b: b}}
	if m.readLine(nil) != nil {
		return smf{}, false, nil
	}
	if tok, _ := imyToken(m.buf[:]); tok != imyBegin {
		return smf{}, false, nil
	}
	if err := m.header(); err != nil {
		return smf{}, true, err
	}
	ms, err := ringMS(&m.time, m.event)
	if err == nil && m.f.work > maxRingWork {
		err = errRingWork
	}
	if err != nil {
		return smf{}, true, err
	}
	return smf{ms: ms, title: textTitle(m.title)}, true, nil
}

// readLine reads a line into buf, without its CRs; one longer than 75
// characters goes on as the next.
func (m *imelody) readLine(start *int32) error {
	if start != nil {
		*start = m.f.pos
	}
	m.buf[0] = 0
	i := 0
	for i < imyLine {
		c, err := m.f.byte()
		if err != nil {
			if errors.Is(err, errRingEOF) && i > 0 {
				break
			}
			return err
		}
		if c == '\n' {
			break
		}
		if c != '\r' {
			m.buf[i] = c
			i++
		}
	}
	m.buf[i] = 0
	return nil
}

// imyToken is the token the line in b starts with, in any case, and its
// length.
func imyToken(b []byte) (int, uint8) {
	for i, t := range imyTokens {
		j := 0
		for j < len(t) && t[j] == toUpper(b[j]) {
			j++
		}
		if j == len(t) {
			return i, uint8(j)
		}
	}
	return imyNone, 0
}

func (m *imelody) at(i uint8) byte {
	if int(i) < len(m.buf) {
		return m.buf[i]
	}
	return 0
}

func (m *imelody) putBack() {
	if m.index > 0 {
		m.index--
	}
}

// next is the next character that is not a space; 0 at the line's end in
// the header, at the melody's end in it.
func (m *imelody) next(inHeader bool) byte {
	for {
		c := m.at(m.index)
		m.index++
		if c == 0 {
			if inHeader {
				return 0
			}
			m.index = 0
			m.buf[0] = 0
			if m.readLine(&m.startLine) != nil {
				return 0
			}
			if tok, _ := imyToken(m.buf[:]); tok == imyEnd {
				m.buf[0] = 0
				return 0
			}
			continue
		}
		if !isSpace(c) {
			return c
		}
	}
}

func (m *imelody) header() error {
	m.time, m.tick, m.note, m.modifier, m.restTicks, m.volume, m.octave = 0, 16000, 0, 0, 0, 7, 60
	m.repeatOffset, m.repeatCount, m.style, m.index = -1, -1, 0, 1
	m.f.pos = 0
	for {
		if m.index != 0 {
			if err := m.readLine(&m.startLine); err != nil {
				return err
			}
		}
		tok, n := imyToken(m.buf[:])
		if tok != imyNone {
			m.index = n
		}
		switch tok {
		case imyFormat:
			if v := m.version(); v != 0x0100 && v != 0x0200 {
				return errRingFormat
			}
		case imyVersion:
			if v := m.version(); v != 0x0100 && v != 0x0102 {
				return errRingFormat
			}
		case imyName:
			if m.title == nil {
				name := m.buf[m.index:]
				m.title = append([]byte{}, name[:bytes.IndexByte(name, 0)]...)
			}
		case imyBeat:
			if n, _ := m.number(true); n >= 25 && n <= 900 {
				m.tick = 1920000 / n
			}
		case imyStyle:
			c := m.next(true)
			if c == 'S' {
				c = m.next(true)
			}
			if c >= '0' && c <= '2' {
				m.style = c - '0'
			} else {
				m.putBack()
			}
		case imyVolume:
			c := m.next(true)
			if c != 'V' {
				m.putBack()
				if !isDigit(c) {
					break
				}
			}
			m.volumeOf(true)
		case imyMelody:
			return nil
		case imyEnd:
			return errRingFormat
		case imyNone:
			m.index = 1
		}
	}
}

// version reads "1.2" as 0x0102, to the line's end.
func (m *imelody) version() int32 {
	var v, n int32
	for {
		c := m.at(m.index)
		m.index++
		switch {
		case c == 0 || c == '.':
			v = v<<8 + n
			if c == 0 {
				return v
			}
			n = 0
		case isDigit(c):
			n = n*10 + int32(c-'0')
		}
	}
}

func (m *imelody) number(inHeader bool) (int32, bool) {
	var n int32
	ok := false
	for {
		c := m.next(inHeader)
		if !isDigit(c) {
			if c != 0 {
				m.putBack()
			}
			return n, ok
		}
		n = n*10 + int32(c-'0')
		ok = true
	}
}

func (m *imelody) volumeOf(inHeader bool) bool {
	c := m.next(inHeader)
	var n int32
	switch {
	case c == '+':
		if m.volume < 15 {
			m.volume++
		}
		return true
	case c == '-':
		if m.volume > 0 {
			m.volume--
		}
		return true
	case isDigit(c):
		n = int32(c - '0')
	default:
		return false
	}
	c = m.next(inHeader)
	if isDigit(c) {
		n = n*10 + int32(c-'0')
	} else if c != 0 {
		m.putBack()
	}
	if n >= 0 && n <= 15 && !(inHeader && n == 0) {
		m.volume = uint8(n)
	}
	return true
}

// onOff reads the rest of ledon, ledoff and the like: rest, then "n" or
// "ff".
func (m *imelody) onOff(rest string) bool {
	for i := 0; i < len(rest)+2; i++ {
		c := m.next(false)
		if c == 0 {
			return false
		}
		switch i {
		case len(rest):
			if c == 'n' {
				return true
			}
			if c != 'f' {
				return false
			}
		case len(rest) + 1:
			return c == 'f'
		default:
			if c != rest[i] {
				return false
			}
		}
	}
	return false
}

func (m *imelody) durationOf() (int32, bool) {
	c := m.next(false)
	if c < '0' || c > '5' {
		return 0, false
	}
	d := m.tick * (1 << ('5' - c))
	switch c = m.next(false); c {
	case 0:
	case '.':
		d += d >> 1
	case ':':
		d += d>>1 + d>>2
	case ';':
		d = d * 683 >> 10
	default:
		m.putBack()
	}
	return d, true
}

func (m *imelody) playNote(c byte) bool {
	d, ok := m.durationOf()
	if !ok {
		return false
	}
	m.note = uint8(int(m.octave) + int(imyNotes[c-'a']) + int(m.modifier))
	switch m.style {
	case 1:
		m.restTicks = 0
	case 2:
		m.restTicks = d >> 1
	default:
		m.restTicks = d >> 4
	}
	m.time += d - m.restTicks
	m.modifier = 0
	return true
}

// event is IMY_Event as EAS_ParseMetaData runs it: true at the end.
func (m *imelody) event() (bool, error) {
	if m.note != 0 {
		m.note = 0
		if m.restTicks != 0 {
			m.time += m.restTicks
			m.restTicks = 0
			return false, nil
		}
	}
	for {
		c := m.next(false)
		switch c {
		case '(':
			if m.repeatOffset < 0 {
				m.repeatOffset = m.startLine + int32(m.index)
				m.repeatTime = m.time
			}
		case ')':
			if m.repeatTime == m.time {
				m.repeatCount, m.repeatOffset = -1, -1
				break
			}
			if m.repeatCount < 0 {
				break
			}
			if m.repeatCount > 0 {
				if m.repeatCount--; m.repeatCount == 0 {
					m.repeatCount = -1
				}
			}
			if m.repeatCount != 0 {
				m.f.pos = m.repeatOffset
				_ = m.readLine(&m.startLine)
				m.index = 0
				if m.repeatCount == -1 {
					m.repeatOffset = -1
				}
			}
		case '@':
			n, ok := m.number(false)
			if !ok {
				return true, nil
			}
			if m.repeatOffset > 0 && m.repeatCount < 0 {
				m.repeatCount = int16(n)
			}
		case 'V':
			if !m.volumeOf(false) {
				return true, nil
			}
		case '&':
			m.modifier = -1
		case '#':
			m.modifier = 1
		case '*':
			c := m.next(false)
			if isDigit(c) {
				m.octave = (c - '0' + 1) * 12
			} else if c == 0 {
				return true, nil
			}
		case 'l':
			if !m.onOff("edo") {
				return true, nil
			}
		case 'v':
			if !m.onOff("ibeo") {
				return true, nil
			}
		case 'b':
			if m.next(false) == 'a' {
				if !m.onOff("cko") {
					return true, nil
				}
				break
			}
			m.putBack()
			return !m.playNote('b'), nil
		case 'r', 'R':
			d, ok := m.durationOf()
			if ok {
				m.time += d
			}
			return !ok, nil
		case 0:
			return true, nil
		default:
			if c = toLower(c); c >= 'a' && c <= 'g' {
				return !m.playNote(c), nil
			}
		}
	}
}

// OTA (eas_ota.c): Nokia Smart Messaging's ringing tone, a bit stream of
// patterns of notes.
type ota struct {
	f           easFile
	title       string
	time        int32
	tick        uint32
	restTicks   uint32
	patterns    [4]otaLoc
	cur         otaLoc
	restore     otaLoc
	unicode     bool
	numPatterns uint8
	pattern     uint8
	note        uint8
	octave      uint8
	style       uint8
	loopCount   uint8
}

type otaLoc struct {
	at         int32
	patternLen uint8
	dataByte   uint8
	bitCount   uint8
}

const (
	otaRingtone = 0x25
	otaSound    = 0x1d
	otaUnicode  = 0x22
	otaForever  = 15
)

var otaTempo = [32]uint32{
	76800, 68571, 61935, 54857, 48000, 42667, 38400, 34286,
	30476, 27429, 24000, 21333, 19200, 17143, 15360, 13714,
	12000, 10667, 9600, 8533, 7680, 6737, 6000, 5408,
	4800, 4267, 3840, 3398, 3024, 2685, 2400, 2133,
}

// readOTA: ok is EAS taking b for OTA (its commands: a ringing tone, then
// a sound); an error before EAS knows is its error.
func readOTA(b []byte) (s smf, ok bool, err error) {
	if ok, err = otaCheck(b); !ok {
		return smf{}, false, err
	}
	o := &ota{f: easFile{b: b}}
	if err := o.header(); err != nil {
		return smf{}, true, err
	}
	ms, err := ringMS(&o.time, o.event)
	if err != nil {
		return smf{}, true, err
	}
	return smf{ms: ms, title: o.title}, true, nil
}

func otaCheck(b []byte) (bool, error) {
	if len(b) == 0 {
		return false, errRingEOF
	}
	for i, state := 1, 0; i <= int(b[0]); i++ {
		if i >= len(b) {
			return false, errRingEOF
		}
		c := b[i] >> 1
		if state == 0 {
			if c != otaRingtone {
				return false, nil
			}
			state++
			continue
		}
		if c == otaSound {
			return true, nil
		}
		if c != otaUnicode {
			return false, nil
		}
	}
	return false, nil
}

func (o *ota) fetch(bits int) (uint8, error) {
	var v uint8
	left := int(o.cur.bitCount) - bits
	if left < 0 {
		if o.cur.bitCount != 0 {
			v = o.cur.dataByte << -left
		}
		c, err := o.f.byte()
		if err != nil {
			return 0, err
		}
		o.cur.dataByte = c
		left += 8
	}
	if left > 0 {
		v |= o.cur.dataByte >> left
		o.cur.bitCount = uint8(left)
		o.cur.dataByte &= 0xff >> (8 - left)
	} else {
		v |= o.cur.dataByte
		o.cur.bitCount = 0
	}
	return v, nil
}

func (o *ota) header() error {
	o.unicode, o.time, o.tick = false, 0, 30476
	for i := range o.patterns {
		o.patterns[i].at = -1
	}
	o.cur.bitCount, o.cur.patternLen, o.loopCount, o.restore.at = 0, 0, 0, -1
	o.note, o.restTicks, o.style, o.octave = 0, 0, 0, 59
	o.f.pos = 0
	n, err := o.f.byte()
	if err != nil {
		return err
	}
	for i, state := int(n), 0; i > 0; i-- {
		o.cur.bitCount = 0
		c, err := o.fetch(7)
		if err != nil {
			return err
		}
		if state == 0 {
			if c != otaRingtone {
				return errRingFormat
			}
			state++
			continue
		}
		if c == otaSound {
			break
		}
		if c != otaUnicode {
			return errRingFormat
		}
		o.unicode = true
	}
	switch kind, err := o.fetch(3); {
	case err != nil:
		return err
	case kind == 1:
		n, err := o.fetch(4)
		if err != nil {
			return err
		}
		if o.unicode {
			n <<= 1
		}
		title := make([]byte, n)
		for i := range title {
			if title[i], err = o.fetch(8); err != nil {
				return err
			}
		}
		o.title = otaTitle(title, o.unicode)
	case kind != 2:
		return errRingFormat
	}
	if o.numPatterns, err = o.fetch(8); err != nil {
		return err
	}
	if o.numPatterns == 0 {
		return errRingFormat
	}
	return nil
}

// otaTitle: Latin-1, or UCS-2 (big-endian) in a file that says unicode.
func otaTitle(b []byte, ucs2 bool) string {
	var rs []rune
	if ucs2 {
		u := make([]uint16, len(b)/2)
		for i := range u {
			u[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
		}
		rs = utf16.Decode(u)
	} else {
		for _, c := range b {
			rs = append(rs, rune(c))
		}
	}
	return strings.TrimFunc(string(rs), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
}

func (o *ota) save() otaLoc {
	l := o.cur
	l.at = o.f.pos
	return l
}

func (o *ota) restoreTo(l otaLoc) {
	o.cur = l
	o.restore.at = -1
	o.f.pos = l.at
}

// event is OTA_Event as EAS_ParseMetaData runs it: true at the end.
func (o *ota) event() (bool, error) {
	if o.note != 0 {
		o.note = 0
		if o.restTicks != 0 {
			o.time += int32(o.restTicks)
			o.restTicks = 0
			return false, nil
		}
	}
	for o.cur.patternLen == 0 {
		switch {
		case o.loopCount != 0 && o.loopCount != otaForever:
			o.loopCount--
			o.restoreTo(o.patterns[o.pattern])
		case o.restore.at < 0:
			if o.numPatterns == 0 {
				return true, nil
			}
			var id [4]uint8
			for i, bits := range [4]int{3, 2, 4, 8} {
				var err error
				if id[i], err = o.fetch(bits); err != nil {
					return false, err
				}
			}
			if id[0] != 0 {
				return false, errRingFormat
			}
			o.pattern, o.loopCount, o.cur.patternLen = id[1], id[2], id[3]
			if o.cur.patternLen != 0 {
				o.patterns[o.pattern] = o.save()
			} else {
				if o.patterns[o.pattern].at < 0 {
					return false, errRingFormat
				}
				o.restore = o.save()
				o.restoreTo(o.patterns[o.pattern])
			}
			o.numPatterns--
		default:
			o.restoreTo(o.restore)
		}
	}
	inst, err := o.fetch(3)
	if err != nil {
		return false, err
	}
	switch inst {
	case 1:
		var f [3]uint8
		for i, bits := range [3]int{4, 3, 2} {
			if f[i], err = o.fetch(bits); err != nil {
				return false, err
			}
		}
		o.note = f[0]
		d := o.tick * (0x20 >> f[1])
		switch f[2] {
		case 1:
			d += d >> 1
		case 2:
			d += d>>1 + d>>2
		case 3:
			d = d * 683 >> 10
		}
		if o.note == 0 {
			o.time += int32(d)
			break
		}
		switch o.style {
		case 0:
			o.restTicks = d >> 4
		case 1:
			o.restTicks = 0
		case 2:
			o.restTicks = d >> 1
		}
		o.note += o.octave
		o.time += int32(d) - int32(o.restTicks)
	case 2:
		s, err := o.fetch(2)
		if err != nil {
			return false, err
		}
		o.octave = s*12 + 59
	case 3:
		if o.style, err = o.fetch(2); err != nil {
			return false, err
		}
	case 4:
		t, err := o.fetch(5)
		if err != nil {
			return false, err
		}
		o.tick = otaTempo[t]
	case 5:
		if _, err := o.fetch(4); err != nil {
			return false, err
		}
	default:
		return false, errRingFormat
	}
	o.cur.patternLen--
	return false, nil
}
