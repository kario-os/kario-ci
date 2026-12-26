package musicfile

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Mobile XMF (midi.go): a tree of nodes, a file node's content inline or
// at an offset, packed with zlib or not. Its SMF is found as EAS finds it
// (eas_xmf.c, XMF_FindFileContents and XMF_ReadNode): the tree walked in
// order with EAS's bounds, the last file node that starts "MThd" its SMF;
// a packed one is inflated into its unpacked size, bounded as the file
// is.

var errXMF = errors.New("an XMF file EAS does not read")

// xmfStart is where an XMF file's tree fields start; 0 when EAS takes the
// file for another format (no "XMF_", another version, type or level).
func xmfStart(b []byte) (int32, error) {
	if len(b) < 4 || string(b[:4]) != "XMF_" {
		return 0, nil
	}
	if len(b) < 8 {
		return 0, io.ErrUnexpectedEOF
	}
	switch string(b[4:8]) {
	case "1.00", "1.01":
		return 8, nil
	case "2.00":
		if len(b) < 12 {
			return 0, io.ErrUnexpectedEOF
		}
		if binary.BigEndian.Uint32(b[8:]) != 2 {
			return 0, nil
		}
		if len(b) < 16 {
			return 0, io.ErrUnexpectedEOF
		}
		if binary.BigEndian.Uint32(b[12:]) != 1 {
			return 0, nil
		}
		return 16, nil
	}
	return 0, nil
}

// readXMF: ok is EAS taking b for XMF.
func readXMF(b []byte) (s smf, ok bool, err error) {
	at, err := xmfStart(b)
	if at == 0 || err != nil {
		return smf{}, false, err
	}
	w := &xmfWalk{f: easFile{b: b, pos: at}}
	if err := w.find(); err != nil {
		return smf{}, true, err
	}
	s, err = readSMF(w.smf)
	return s, true, err
}

type xmfWalk struct {
	f   easFile
	smf []byte // from the SMF's "MThd" to its data's end
}

// vlq reads a number of the tree, a byte of left at a time.
func (w *xmfWalk) vlq(left *uint32) (int32, error) {
	var v int32
	for {
		if *left == 0 {
			return 0, errXMF
		}
		*left--
		c, err := w.f.byte()
		if err != nil {
			return 0, err
		}
		v = v<<7 | int32(c&0x7f)
		if c < 0x80 {
			return v, nil
		}
	}
}

func (w *xmfWalk) find() error {
	left := uint32(16)
	length, err := w.vlq(&left)
	if err != nil {
		return err
	}
	if length < 0 {
		return errXMF
	}
	left = uint32(length) + left - 16
	types, err := w.vlq(&left)
	if err != nil {
		return err
	}
	if uint32(types) > left {
		return errXMF
	}
	w.f.pos += types
	left -= uint32(types)
	start, err := w.vlq(&left)
	if err != nil {
		return err
	}
	if start < 0 {
		return errXMF
	}
	end, err := w.vlq(&left)
	if err != nil {
		return err
	}
	if end < start || end >= length {
		return errXMF
	}
	if _, err := w.node(start, end+1, 0); err != nil {
		return err
	}
	if w.smf == nil {
		return errNoSMF
	}
	return nil
}

// node reads the node at at, which ends by end, and what it holds; its
// length.
func (w *xmfWalk) node(at, end int32, depth int) (int32, error) {
	if depth > 100 {
		return 0, errXMF
	}
	left := uint32(end - at)
	w.f.pos = at
	length, err := w.vlq(&left)
	if err != nil {
		return 0, err
	}
	if length < 0 || length > end-at {
		return 0, errXMF
	}
	delta := uint32(end - at - length)
	if left < delta {
		return 0, errXMF
	}
	left -= delta
	end = at + length
	items, err := w.vlq(&left)
	if err != nil {
		return 0, err
	}
	if items < 0 {
		return 0, errXMF
	}
	header, err := w.vlq(&left)
	if err != nil {
		return 0, err
	}
	if header < 0 || header > length {
		return 0, errXMF
	}
	meta, err := w.vlq(&left)
	if err != nil {
		return 0, err
	}
	if meta < 0 {
		return 0, errXMF
	}
	w.f.pos += meta
	n, err := w.vlq(&left)
	if err != nil {
		return 0, err
	}
	unpackers := uint32(n)
	packed, size := false, uint32(0)
	for unpackers != 0 {
		var u [3]int32
		for i := range u {
			if u[i], err = w.vlq(&unpackers); err != nil {
				return 0, err
			}
			switch {
			case i == 0 && u[0] != 0:
				return 0, errXMF
			case i == 1 && (u[1] > 1 || u[1] < 0 || u[1] == 1 && packed):
				return 0, errXMF
			}
		}
		packed = packed || u[1] == 1
		size = uint32(u[2])
	}
	if w.f.pos-at > header {
		return 0, errXMF
	}
	w.f.pos = at + header
	left = uint32(end - (at + header))
	ref, err := w.vlq(&left)
	if err != nil {
		return 0, err
	}
	offset := w.f.pos
	if items == 0 {
		switch ref {
		case 2:
			if offset, err = w.vlq(&left); err != nil {
				return 0, err
			}
			w.f.pos = offset
		case 1:
		default:
			return 0, errXMF
		}
		data := easFile{b: w.f.b, pos: offset}
		if packed {
			b, err := w.inflate(size)
			if err != nil {
				return 0, err
			}
			data = easFile{b: b}
		}
		if data.pos < 0 || int64(data.pos)+4 > int64(len(data.b)) {
			return 0, errRingEOF
		}
		switch string(data.b[data.pos : data.pos+4]) {
		case "RIFF":
			if int64(data.pos)+12 > int64(len(data.b)) {
				return 0, errRingEOF
			}
		case "MThd":
			w.smf = data.b[data.pos:]
		}
		return length, nil
	}
	for ; items > 0; items-- {
		n, err := w.node(offset, end, depth+1)
		if err != nil {
			return 0, err
		}
		offset += n
	}
	return length, nil
}

// inflate unpacks the zlib stream at the file's position into size bytes
// (zeros past its end); the stream must end within them.
func (w *xmfWalk) inflate(size uint32) ([]byte, error) {
	if size == 0 || size > maxMIDI {
		return nil, fmt.Errorf("a packed SMF of %d bytes unpacked", size)
	}
	if w.f.work += int(size); w.f.work > maxRingWork {
		return nil, errRingWork
	}
	if w.f.pos < 0 || int(w.f.pos) >= len(w.f.b) {
		return nil, errRingEOF
	}
	z, err := zlib.NewReader(bytes.NewReader(w.f.b[w.f.pos:]))
	if err != nil {
		return nil, fmt.Errorf("a packed SMF: %w", err)
	}
	out, err := io.ReadAll(io.LimitReader(z, int64(size)+1))
	if err != nil {
		return nil, fmt.Errorf("a packed SMF: %w", err)
	}
	if len(out) > int(size) {
		return nil, errors.New("a packed SMF longer than its unpacked size")
	}
	b := make([]byte, size)
	copy(b, out)
	return b, nil
}
