package testmedia

import (
	"bytes"
	"compress/zlib"
	"slices"
)

// The ringtone clips, the formats older phones rang with that EAS plays
// (RTTTL, iMelody, Nokia's OTA), and a Mobile XMF file packed with zlib:
// each one note, A4 (440 Hz), a whole note at 80 beats a minute, Seconds
// long, at full volume on the square lead EAS gives ringtones (the XMF:
// MIDITone).

// RTTTLTone is the RTTTL clip.
func RTTTLTone() []byte {
	return []byte("Test tone 440 Hz:d=1,o=4,b=80:a\n")
}

// IMelodyTone is the iMelody clip, played legato (STYLE:S1).
func IMelodyTone() []byte {
	return []byte("BEGIN:IMELODY\r\nVERSION:1.2\r\nFORMAT:CLASS1.0\r\nNAME:Test tone 440 Hz\r\n" +
		"BEAT:80\r\nSTYLE:S1\r\nVOLUME:V15\r\nMELODY:a0\r\nEND:IMELODY\r\n")
}

// OTATitle is the OTA clip's title: a song's title has at most 15
// characters.
const OTATitle = "Tone 440 Hz"

// OTATone is the OTA clip: a ringing tone of one pattern (tempo, legato,
// the scale whose A is 440 Hz, volume 15, a whole A).
func OTATone() []byte {
	var w bitWriter
	w.put(2, 8)
	w.put(0x25<<1, 8)
	w.put(0x1d, 7)
	w.put(1, 3)
	w.put(len(OTATitle), 4)
	for _, c := range []byte(OTATitle) {
		w.put(int(c), 8)
	}
	w.put(1, 8)
	w.put(0, 3)
	w.put(0, 2)
	w.put(0, 4)
	w.put(5, 8)
	w.put(4, 3)
	w.put(10, 5)
	w.put(3, 3)
	w.put(1, 2)
	w.put(2, 3)
	w.put(0, 2)
	w.put(5, 3)
	w.put(15, 4)
	w.put(1, 3)
	w.put(10, 4)
	w.put(0, 3)
	w.put(0, 2)
	return w.b
}

// PackedXMFTone is the Mobile XMF clip: MIDITone packed with zlib in a
// folder.
func PackedXMFTone() []byte {
	return XMF(XMFNode{Items: []XMFNode{{Packed: true, Data: MIDITone()}}})
}

type bitWriter struct {
	b []byte
	n int
}

// put writes v's low bits, the highest first.
func (w *bitWriter) put(v, bits int) {
	for i := bits - 1; i >= 0; i-- {
		if w.n%8 == 0 {
			w.b = append(w.b, 0)
		}
		if v>>i&1 != 0 {
			w.b[len(w.b)-1] |= 0x80 >> (w.n % 8)
		}
		w.n++
	}
}

// XMFNode is a node of a Mobile XMF file's tree: with Items a folder,
// else a file of Data, packed with zlib when Packed. Meta is its metadata
// as the file holds it.
type XMFNode struct {
	Meta   []byte
	Packed bool
	Data   []byte
	Items  []XMFNode
}

// XMF is a Mobile XMF file (version 2.00, file type 2, spec level 1) of
// the tree under root, every node's content inline.
func XMF(root XMFNode) []byte {
	head := []byte("XMF_2.00\x00\x00\x00\x02\x00\x00\x00\x01")
	tree := root.bytes()
	for n, start := 0, 0; ; {
		// The file's length, an empty metadata types table, the tree's
		// first and last byte.
		fields := slices.Concat(vlq(n), vlq(0), vlq(start), vlq(n-1))
		s := len(head) + len(fields)
		if m := s + len(tree); m != n || s != start {
			n, start = m, s
			continue
		}
		return slices.Concat(head, fields, tree)
	}
}

func (x XMFNode) bytes() []byte {
	content, unpackers := x.Data, []byte(nil)
	if len(x.Items) > 0 {
		content = nil
		for _, it := range x.Items {
			content = append(content, it.bytes()...)
		}
	} else if x.Packed {
		var z bytes.Buffer
		w := zlib.NewWriter(&z)
		_, _ = w.Write(x.Data)
		_ = w.Close()
		content = z.Bytes()
		unpackers = slices.Concat(vlq(0), vlq(1), vlq(len(x.Data)))
	}
	items := vlq(len(x.Items))
	rest := slices.Concat(vlq(len(x.Meta)), x.Meta, vlq(len(unpackers)), unpackers)
	body := slices.Concat(vlq(1), content)
	length, header := 0, 0
	for {
		h := len(vlq(length)) + len(items) + len(vlq(header)) + len(rest)
		if l := h + len(body); l != length || h != header {
			length, header = l, h
			continue
		}
		return slices.Concat(vlq(length), items, vlq(header), rest, body)
	}
}
