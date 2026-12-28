package mms

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

// amrFile is an AMR-NB file of n frames at 12.2 kbit/s.
func amrFile(n int) []byte {
	frame := append([]byte{0x3c}, make([]byte, 31)...)
	return append([]byte(AMRMagic), bytes.Repeat(frame, n)...)
}

func TestAMRLength(t *testing.T) {
	for _, c := range []struct {
		name string
		b    []byte
		want time.Duration
		ok   bool
	}{
		{"three frames", amrFile(3), 60 * time.Millisecond, true},
		{"4.75 kbit/s and no data", append([]byte(AMRMagic), append(append([]byte{0x04}, make([]byte, 12)...), 0x7c)...), 40 * time.Millisecond, true},
		{"cut short", amrFile(3)[:len(amrFile(3))-1], 0, false},
		{"no frame", []byte(AMRMagic), 0, false},
		{"AMR-WB", append([]byte("#!AMR-WB\n"), amrFile(1)[6:]...), 0, false},
		{"a frame header with its padding set", append([]byte(AMRMagic), 0x3d), 0, false},
		{"not AMR", []byte("RIFF....WAVE"), 0, false},
	} {
		if got, ok := AMRLength(c.b); got != c.want || ok != c.ok {
			t.Errorf("%s: AMRLength = %v, %v; want %v, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

// A voice note goes in an m-send.req as audio/amr, its slide as long as
// it is.
func TestSendReqVoiceNote(t *testing.T) {
	voice := amrFile(300)
	raw, err := Encode(NewSendReq("t1", []string{"13900000001"}, "", "Listen", []Attachment{{ContentType: TypeAMR, Data: voice}}))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	ordered := Order(p)
	if len(ordered) != 2 || ordered[0].ContentType != TypeAMR || ordered[0].Name != "voice1.amr" || !bytes.Equal(ordered[0].Data, voice) || ordered[1].Text() != "Listen" {
		var got []string
		for _, p := range ordered {
			got = append(got, fmt.Sprintf("%s %q (%d bytes)", p.ContentType, p.Name, len(p.Data)))
		}
		t.Fatalf("parts %q", got)
	}
	smil := string(p.Parts[0].Data)
	if !strings.Contains(smil, `<audio src="voice1.amr"/>`) || !strings.Contains(smil, `<par dur="6000ms">`) {
		t.Fatalf("presentation %s", smil)
	}
	if s := string(SMIL([]Part{{ContentType: TypeAMR, Location: "v.amr", Data: amrFile(10)}})); !strings.Contains(s, `<par dur="5000ms">`) {
		t.Fatalf("a short voice note's slide: %s", s)
	}
}
