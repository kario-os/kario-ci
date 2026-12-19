package nfc

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

var ntagUID = []byte{0x04, 0x8E, 0x2A, 0x5A, 0x91, 0x6B, 0x80}

// read holds the card on a Sim and reads its message.
func read(t *testing.T, tag Tag, a Applet) ([]byte, error) {
	t.Helper()
	s := NewSim()
	s.HoldApplet(&tag, a)
	got, err := s.Read(within(t, time.Second))
	if err != nil {
		t.Fatal(err)
	}
	return ReadNDEF(s, got)
}

func TestReadType2(t *testing.T) {
	long := EncodeNDEF([]Record{URIRecord("https://kario.example/" + strings.Repeat("a", 90)), TextRecord("en", "demo")})
	for _, msg := range [][]byte{EncodeNDEF([]Record{URIRecord("https://kario.example")}), long} {
		got, err := read(t, Tag{UID: ntagUID, ATQA: [2]byte{0x44, 0x00}}, NewType2Tag(ntagUID, msg))
		if err != nil || !bytes.Equal(got, msg) {
			t.Errorf("a message of %d bytes: %v %X", len(msg), err, got)
		}
	}
}

// type2 is a Type 2 tag whose data area (from page 4) is data.
func type2(cc [4]byte, data ...byte) Type2Tag {
	mem := make([]byte, 45*4)
	copy(mem[12:], cc[:])
	copy(mem[16:], data)
	return Type2Tag{mem: mem}
}

func TestReadType2TLVs(t *testing.T) {
	msg := EncodeNDEF([]Record{TextRecord("en", "hi")})
	ntag := [4]byte{0xE1, 0x10, 0x12, 0x00}
	for _, tc := range []struct {
		name string
		tag  Type2Tag
		want []byte
		err  error
	}{
		{"lock control TLV and NULLs first", type2(ntag, append([]byte{0x01, 0x03, 0xA0, 0x10, 0x44, 0x00, 0x00, 0x03, byte(len(msg))}, msg...)...), msg, nil},
		{"a three-byte length", type2(ntag, append([]byte{0x03, 0xFF, 0x00, byte(len(msg))}, msg...)...), msg, nil},
		{"an empty NDEF TLV (a blank tag)", type2(ntag, 0x03, 0x00, 0xFE), nil, ErrNoNDEF},
		{"the terminator first", type2(ntag, 0xFE), nil, ErrNoNDEF},
		{"not formatted for NDEF", type2([4]byte{}, 0x03, 0x01, 0xD0), nil, ErrNoNDEF},
		{"no read access", type2([4]byte{0xE1, 0x10, 0x12, 0x80}, 0x03, 0x01, 0xD0), nil, ErrNoNDEF},
		{"a TLV past the data area", type2([4]byte{0xE1, 0x10, 0x01, 0x00}, 0x03, 0x10), nil, ErrNoNDEF},
		{"only NULLs", type2(ntag), nil, ErrNoNDEF},
	} {
		got, err := read(t, Tag{UID: ntagUID}, tc.tag)
		if !bytes.Equal(got, tc.want) || (tc.err != nil && !errors.Is(err, tc.err)) || (tc.err == nil && err != nil) {
			t.Errorf("%s: %X %v", tc.name, got, err)
		}
	}
	if _, err := read(t, Tag{UID: ntagUID}, nakTag{}); err == nil || errors.Is(err, ErrNoNDEF) {
		t.Errorf("a tag that NAKs READ: %v", err)
	}
}

type nakTag struct{}

func (nakTag) Answer([]byte) []byte { return []byte{0x00} }

func TestReadType4(t *testing.T) {
	msg := EncodeNDEF([]Record{URIRecord("https://kario.example/" + strings.Repeat("b", 150))})
	card := Tag{UID: []byte{0x04, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66}, SAK: 0x20, ISODep: true}
	got, err := read(t, card, &Type4Tag{NDEF: msg})
	if err != nil || !bytes.Equal(got, msg) {
		t.Fatalf("%v %X", err, got)
	}
	if _, err := read(t, card, &Type4Tag{}); !errors.Is(err, ErrNoNDEF) {
		t.Errorf("an empty NDEF file: %v", err)
	}
	if _, err := read(t, card, TransitApplet{AID: []byte{0xF0, 1, 2, 3, 4, 5, 6}}); !errors.Is(err, ErrNoNDEF) {
		t.Errorf("a card without the NDEF application: %v", err)
	}
}

// failAt passes exchanges on to the Exchanger and fails the nth (from 0)
// with err.
type failAt struct {
	Exchanger
	n   int
	err error
}

func (f *failAt) Exchange(cmd []byte) ([]byte, error) {
	if f.n--; f.n < 0 {
		return nil, f.err
	}
	return f.Exchanger.Exchange(cmd)
}

// A tag that stops answering is not one without NDEF, and the error names
// the command it stopped at.
func TestReadNDEFFails(t *testing.T) {
	timeout := errors.New("timed out")
	msg := EncodeNDEF([]Record{URIRecord("https://kario.example/" + strings.Repeat("c", 40))})
	sticker := Tag{UID: ntagUID}
	card := Tag{UID: []byte{0x04, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66}, SAK: 0x20, ISODep: true}
	for _, tc := range []struct {
		tag  Tag
		a    Applet
		n    int
		want string
	}{
		{sticker, NewType2Tag(ntagUID, msg), 0, "READ 3"},
		{sticker, NewType2Tag(ntagUID, msg), 1, "READ 7"},
		{card, &Type4Tag{NDEF: msg}, 0, "00A40400"},
		{card, &Type4Tag{NDEF: msg}, 1, "00A4000C"},
		{card, &Type4Tag{NDEF: msg}, 4, "00B00000"},
		{card, &Type4Tag{NDEF: msg}, 5, "00B00002"},
	} {
		s := NewSim()
		s.HoldApplet(&tc.tag, tc.a)
		got, err := s.Read(within(t, time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ReadNDEF(&failAt{Exchanger: s, n: tc.n, err: timeout}, got); !errors.Is(err, timeout) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("exchange %d with %X failing: %v", tc.n, got.UID, err)
		}
	}
}

// What is not read: MIFARE Classic (it takes keys), and a card the
// controller does not keep.
func TestReadNDEFNot(t *testing.T) {
	if _, err := read(t, Tag{UID: []byte{1, 2, 3, 4}, SAK: 0x08}, NewType2Tag(ntagUID, []byte{0xD0, 0, 0})); !errors.Is(err, ErrNoNDEF) {
		t.Errorf("MIFARE Classic: %v", err)
	}
	s := NewSim()
	if _, err := ReadNDEF(s, Tag{UID: ntagUID}); !errors.Is(err, ErrLost) {
		t.Errorf("no card read: %v", err)
	}
}
