package nfc

import (
	"encoding/binary"
	"errors"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// NDEF, the NFC Forum's message format that tags carry (NDEF 1.0): a
// message is records, each a type name format (TNF), a type, an optional
// id and a payload. The well-known types read here are the URI record
// ("U", a link), the text record ("T") and the smart poster ("Sp", a link
// with titles, itself a message).

// Type name formats.
const (
	TNFEmpty       byte = 0
	TNFWellKnown   byte = 1
	TNFMedia       byte = 2 // the type is a MIME type
	TNFAbsoluteURI byte = 3 // the type is the URI
	TNFExternal    byte = 4
	TNFUnknown     byte = 5
	TNFUnchanged   byte = 6 // a chunk after the first of a chunked record
)

const (
	ndefMB  = 0x80
	ndefME  = 0x40
	ndefCF  = 0x20
	ndefSR  = 0x10
	ndefIL  = 0x08
	ndefTNF = 0x07

	// ndefMaxRecords bounds a message, smart posters' nested ones too.
	ndefMaxRecords = 64
)

// Record is one NDEF record; a chunked record is joined into one.
type Record struct {
	TNF     byte
	Type    []byte
	ID      []byte
	Payload []byte
}

var ErrNDEF = errors.New("not an NDEF message")

// ParseNDEF is the records of an NDEF message.
func ParseNDEF(b []byte) ([]Record, error) {
	var out []Record
	var chunk *Record
	for i := 0; ; i++ {
		if len(b) == 0 || i == ndefMaxRecords {
			return nil, ErrNDEF
		}
		h := b[0]
		if (i == 0) != (h&ndefMB != 0) {
			return nil, ErrNDEF
		}
		p := 6
		if h&ndefSR != 0 {
			p = 3
		}
		if len(b) < p {
			return nil, ErrNDEF
		}
		typeLen := int(b[1])
		payLen := uint64(b[2])
		if h&ndefSR == 0 {
			payLen = uint64(binary.BigEndian.Uint32(b[2:6]))
		}
		idLen := 0
		if h&ndefIL != 0 {
			if len(b) <= p {
				return nil, ErrNDEF
			}
			idLen = int(b[p])
			p++
		}
		if uint64(len(b)-p) < uint64(typeLen)+uint64(idLen)+payLen {
			return nil, ErrNDEF
		}
		typ := b[p : p+typeLen]
		id := b[p+typeLen : p+typeLen+idLen]
		pay := b[p+typeLen+idLen : p+typeLen+idLen+int(payLen)]
		b = b[p+typeLen+idLen+int(payLen):]
		tnf := h & ndefTNF
		switch {
		case chunk != nil:
			if tnf != TNFUnchanged || typeLen != 0 || idLen != 0 {
				return nil, ErrNDEF
			}
			chunk.Payload = append(chunk.Payload, pay...)
			if h&ndefCF == 0 {
				out = append(out, *chunk)
				chunk = nil
			}
		case tnf == TNFUnchanged || tnf == 7:
			return nil, ErrNDEF
		case h&ndefCF != 0:
			chunk = &Record{TNF: tnf, Type: clip(typ), ID: clip(id), Payload: clip(pay)}
		default:
			out = append(out, Record{TNF: tnf, Type: clip(typ), ID: clip(id), Payload: clip(pay)})
		}
		if h&ndefME != 0 {
			if chunk != nil || len(b) != 0 {
				return nil, ErrNDEF
			}
			return out, nil
		}
	}
}

func clip(b []byte) []byte { return append([]byte(nil), b...) }

// EncodeNDEF is the message of rs (short records where they fit).
func EncodeNDEF(rs []Record) []byte {
	var out []byte
	for i, r := range rs {
		h := r.TNF & ndefTNF
		if i == 0 {
			h |= ndefMB
		}
		if i == len(rs)-1 {
			h |= ndefME
		}
		if len(r.ID) > 0 {
			h |= ndefIL
		}
		short := len(r.Payload) < 256
		if short {
			h |= ndefSR
		}
		out = append(out, h, byte(len(r.Type)))
		if short {
			out = append(out, byte(len(r.Payload)))
		} else {
			out = binary.BigEndian.AppendUint32(out, uint32(len(r.Payload)))
		}
		if len(r.ID) > 0 {
			out = append(out, byte(len(r.ID)))
		}
		out = append(append(append(out, r.Type...), r.ID...), r.Payload...)
	}
	return out
}

// uriPrefixes are the URI record's abbreviations, by their code.
var uriPrefixes = []string{
	"", "http://www.", "https://www.", "http://", "https://", "tel:", "mailto:",
	"ftp://anonymous:anonymous@", "ftp://ftp.", "ftps://", "sftp://", "smb://", "nfs://",
	"ftp://", "dav://", "news:", "telnet://", "imap:", "rtsp://", "urn:", "pop:", "sip:",
	"sips:", "tftp:", "btspp://", "btl2cap://", "btgoep://", "tcpobex://", "irdaobex://",
	"file://", "urn:epc:id:", "urn:epc:tag:", "urn:epc:pat:", "urn:epc:raw:", "urn:epc:", "urn:nfc:",
}

// URIRecord is the well-known URI record of uri, abbreviated by its
// longest prefix.
func URIRecord(uri string) Record {
	code := 0
	for i, p := range uriPrefixes {
		if strings.HasPrefix(uri, p) && len(p) > len(uriPrefixes[code]) {
			code = i
		}
	}
	return Record{TNF: TNFWellKnown, Type: []byte("U"),
		Payload: append([]byte{byte(code)}, uri[len(uriPrefixes[code]):]...)}
}

// TextRecord is the well-known text record of text (UTF-8) in the
// language lang (an IETF tag such as "en").
func TextRecord(lang, text string) Record {
	return Record{TNF: TNFWellKnown, Type: []byte("T"),
		Payload: append(append([]byte{byte(len(lang) & 0x3F)}, lang[:len(lang)&0x3F]...), text...)}
}

func (r Record) wellKnown(t string) bool { return r.TNF == TNFWellKnown && string(r.Type) == t }

// URI is the link of a URI record, an absolute-URI record or a smart
// poster; ok false for another record or one that is not valid.
func (r Record) URI() (uri string, ok bool) {
	switch {
	case r.wellKnown("U"):
		if len(r.Payload) == 0 || int(r.Payload[0]) >= len(uriPrefixes) || !utf8.Valid(r.Payload[1:]) {
			return "", false
		}
		return uriPrefixes[r.Payload[0]] + string(r.Payload[1:]), true
	case r.TNF == TNFAbsoluteURI:
		return string(r.Type), utf8.Valid(r.Type) && len(r.Type) > 0
	case r.wellKnown("Sp"):
		rs, err := ParseNDEF(r.Payload)
		if err != nil {
			return "", false
		}
		for _, n := range rs {
			if n.wellKnown("U") {
				return n.URI()
			}
		}
	}
	return "", false
}

// Text is the text of a text record and its language; ok false for
// another record or one that is not valid.
func (r Record) Text() (lang, text string, ok bool) {
	if !r.wellKnown("T") || len(r.Payload) == 0 {
		return "", "", false
	}
	st := r.Payload[0]
	n := int(st & 0x3F)
	if 1+n > len(r.Payload) {
		return "", "", false
	}
	lang, body := string(r.Payload[1:1+n]), r.Payload[1+n:]
	if st&0x80 == 0 {
		return lang, string(body), utf8.Valid(body)
	}
	if len(body)%2 != 0 {
		return "", "", false
	}
	order := binary.ByteOrder(binary.BigEndian)
	if len(body) >= 2 && body[0] == 0xFF && body[1] == 0xFE {
		order, body = binary.LittleEndian, body[2:]
	} else if len(body) >= 2 && body[0] == 0xFE && body[1] == 0xFF {
		body = body[2:]
	}
	u := make([]uint16, len(body)/2)
	for i := range u {
		u[i] = order.Uint16(body[2*i:])
	}
	return lang, string(utf16.Decode(u)), true
}

// Title is a smart poster's first title ("" for none or another record).
func (r Record) Title() string {
	if !r.wellKnown("Sp") {
		return ""
	}
	rs, err := ParseNDEF(r.Payload)
	if err != nil {
		return ""
	}
	for _, n := range rs {
		if _, t, ok := n.Text(); ok {
			return t
		}
	}
	return ""
}
