package nfc

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Messages as tags carry them (encoded by hand from NDEF 1.0 and the RTD
// specifications, not by EncodeNDEF).
func TestParseNDEF(t *testing.T) {
	for _, tc := range []struct {
		name, msg   string
		uri, text   string
		lang, title string
	}{
		{name: "URI, https:// abbreviated", msg: "D1 01 13 55 04 6B6172696F2E6578616D706C65 2F64656D6F",
			uri: "https://kario.example/demo"},
		{name: "URI, no abbreviation", msg: "D1 01 0A 55 00 74656C3A3132333435", uri: "tel:12345"},
		{name: "text, UTF-8", msg: "D1 01 08 54 02 656E 48656C6C6F", text: "Hello", lang: "en"},
		{name: "text, UTF-16 big-endian", msg: "D1 01 09 54 82 656E FEFF 0048 0069", text: "Hi", lang: "en"},
		{name: "text, UTF-16 little-endian", msg: "D1 01 09 54 82 656E FFFE 4800 6900", text: "Hi", lang: "en"},
		{name: "text, UTF-16 without a BOM", msg: "D1 01 07 54 82 656E 0048 0069", text: "Hi", lang: "en"},
		{name: "absolute URI", msg: "D3 15 00 68747470733A2F2F6B6172696F2E6578616D706C65", uri: "https://kario.example"},
		{name: "chunked text", msg: "B1 01 03 54 02656E 36 00 02 4869 56 00 01 21", text: "Hi!", lang: "en"},
		{name: "smart poster", msg: "D1 02 1E 5370 91 01 08 54 02656E 4B6172696F 51 01 0E 55 04 6B6172696F2E6578616D706C65",
			uri: "https://kario.example", title: "Kario"},
	} {
		rs, err := ParseNDEF(unhex(t, tc.msg))
		if err != nil || len(rs) != 1 {
			t.Errorf("%s: %v %+v", tc.name, err, rs)
			continue
		}
		uri, _ := rs[0].URI()
		lang, text, _ := rs[0].Text()
		if uri != tc.uri || text != tc.text || lang != tc.lang || rs[0].Title() != tc.title {
			t.Errorf("%s: uri %q text %q (%q) title %q", tc.name, uri, text, lang, rs[0].Title())
		}
	}
}

func TestParseNDEFRejects(t *testing.T) {
	for _, tc := range []struct{ name, msg string }{
		{"empty", ""},
		{"no message begin", "51 01 01 55 00"},
		{"no message end", "91 01 01 55 00"},
		{"truncated payload", "D1 01 13 55 04 6B61"},
		{"truncated header", "C1 01 00 00"},
		{"bytes after the end", "D1 01 01 55 00 00"},
		{"a second message begin", "91 01 01 55 00 D1 01 01 55 00"},
		{"an unchanged record outside a chunk", "D6 00 00"},
		{"a chunk with a type", "B1 01 01 54 02 56 01 01 54 00"},
		{"a chunk never ended", "B1 01 01 54 02 76 00 01 00"},
		{"the reserved TNF", "D7 00 00"},
		{"an id length past the end", "D9 01 00"},
	} {
		if rs, err := ParseNDEF(unhex(t, tc.msg)); err == nil {
			t.Errorf("%s: parsed %+v", tc.name, rs)
		}
	}
	many := bytes.Repeat([]byte{0x11, 0x00, 0x00}, ndefMaxRecords+1)
	many[0] |= ndefMB
	many[len(many)-3] |= ndefME
	if _, err := ParseNDEF(many); err == nil {
		t.Errorf("a message of %d records parsed", ndefMaxRecords+1)
	}
}

func TestEncodeNDEF(t *testing.T) {
	if got := hex.EncodeToString(EncodeNDEF([]Record{URIRecord("https://kario.example/demo")})); got != "d101135504"+hex.EncodeToString([]byte("kario.example/demo")) {
		t.Errorf("URI record %s", got)
	}
	long := strings.Repeat("x", 300)
	msg := EncodeNDEF([]Record{URIRecord("http://www.kario.example"), TextRecord("zh-Hans", long), {TNF: TNFMedia, Type: []byte("text/plain"), ID: []byte("1"), Payload: []byte("hi")}})
	rs, err := ParseNDEF(msg)
	if err != nil || len(rs) != 3 {
		t.Fatalf("%v %+v", err, rs)
	}
	if uri, ok := rs[0].URI(); !ok || uri != "http://www.kario.example" || rs[0].Payload[0] != 0x01 {
		t.Errorf("URI %q %v %X", uri, ok, rs[0].Payload)
	}
	if lang, text, ok := rs[1].Text(); !ok || lang != "zh-Hans" || text != long {
		t.Errorf("text (%q) of %d bytes %v", lang, len(text), ok)
	}
	if string(rs[2].Type) != "text/plain" || string(rs[2].ID) != "1" || string(rs[2].Payload) != "hi" {
		t.Errorf("MIME record %+v", rs[2])
	}
	if _, ok := rs[2].URI(); ok {
		t.Error("a MIME record has a URI")
	}
	if _, ok := (Record{TNF: TNFWellKnown, Type: []byte("U"), Payload: []byte{0x24, 'x'}}).URI(); ok {
		t.Error("a URI record with an unknown prefix code read")
	}
}

func FuzzParseNDEF(f *testing.F) {
	f.Add(EncodeNDEF([]Record{URIRecord("https://kario.example"), TextRecord("en", "hi")}))
	f.Fuzz(func(t *testing.T, b []byte) {
		rs, err := ParseNDEF(b)
		if err != nil {
			return
		}
		for _, r := range rs {
			r.URI()
			r.Text()
			r.Title()
		}
		if again, err := ParseNDEF(EncodeNDEF(rs)); err != nil || len(again) != len(rs) {
			t.Fatalf("%X: re-encoded %v %d records, was %d", b, err, len(again), len(rs))
		}
	})
}
