package boardprobe

import (
	"encoding/binary"
	"maps"
	"math/bits"
	"slices"
	"testing"
)

func server(cmd, svc, inst, node, port uint32) []byte {
	b := make([]byte, 20)
	for i, v := range []uint32{cmd, svc, inst, node, port} {
		binary.LittleEndian.PutUint32(b[4*i:], v)
	}
	return b
}

func TestParseServer(t *testing.T) {
	if got := binary.LittleEndian.Uint32(lookupPacket()); got != qrtrNewLookup || len(lookupPacket()) != 20 {
		t.Errorf("lookup packet %x", lookupPacket())
	}
	s, ok, end := parseServer(server(qrtrNewServer, 2, 0x0101, 0, 7))
	if !ok || end || s != (Service{Service: 2, Version: 1, Instance: 1, Node: 0, Port: 7}) || s.String() != "DMS 2 v1" {
		t.Errorf("parseServer = %+v %v %v (%s)", s, ok, end, s)
	}
	if _, ok, end := parseServer(server(qrtrNewServer, 0, 0, 0, 0)); ok || !end {
		t.Errorf("the list's end: ok %v end %v", ok, end)
	}
	for _, b := range [][]byte{server(5, 2, 1, 0, 7), server(qrtrNewServer, 2, 1, 0, 7)[:19]} {
		if _, ok, end := parseServer(b); ok || end {
			t.Errorf("parseServer(%x) took it", b)
		}
	}
	if s := (Service{Service: 77, Version: 2}); s.String() != "service 77 v2" {
		t.Errorf("unknown service: %s", s)
	}
}

func tlv(typ byte, v []byte) []byte {
	b := []byte{typ, 0, 0}
	binary.LittleEndian.PutUint16(b[1:], uint16(len(v)))
	return append(b, v...)
}

func TestParseRevision(t *testing.T) {
	req := qmiMessage(qmiRequest, 1, qmiDMSGetRevision, nil)
	if want := []byte{0, 1, 0, 0x23, 0, 0, 0}; !slices.Equal(req, want) {
		t.Errorf("request %x, want %x", req, want)
	}
	ok := tlv(2, []byte{0, 0, 0, 0})
	rev := tlv(1, []byte("MPSS.HI.4.3.3\x00"))
	for _, c := range []struct {
		name string
		msg  []byte
		rev  string
		mine bool
		err  string
	}{
		{"answer", qmiMessage(qmiResponse, 1, qmiDMSGetRevision, append(ok, rev...)), "MPSS.HI.4.3.3", true, ""},
		{"error", qmiMessage(qmiResponse, 1, qmiDMSGetRevision, tlv(2, []byte{1, 0, 0x47, 0})), "", true, "QMI error 0x47"},
		{"no revision", qmiMessage(qmiResponse, 1, qmiDMSGetRevision, ok), "", true, "no revision in the response"},
		{"cut", qmiMessage(qmiResponse, 1, qmiDMSGetRevision, append(ok, rev...))[:12], "", true, "a cut TLV"},
		{"another transaction", qmiMessage(qmiResponse, 2, qmiDMSGetRevision, append(ok, rev...)), "", false, ""},
		{"another message", qmiMessage(qmiResponse, 1, 0x0025, append(ok, rev...)), "", false, ""},
		{"an indication", qmiMessage(4, 1, qmiDMSGetRevision, append(ok, rev...)), "", false, ""},
		{"short", []byte{2, 1, 0}, "", false, ""},
	} {
		got, mine, err := parseRevision(c.msg, 1)
		if got != c.rev || mine != c.mine || (err == nil) != (c.err == "") || err != nil && err.Error() != c.err {
			t.Errorf("%s: %q %v %v, want %q %v %q", c.name, got, mine, err, c.rev, c.mine, c.err)
		}
	}
}

func TestBitmap(t *testing.T) {
	for _, set := range [][]int{nil, {0}, {1, 14, 28}, {63, 64}, {116, 512, 523}, {0x2ff}} {
		got := slices.Sorted(maps.Keys(bitmap(formatBitmap(set...))))
		if !slices.Equal(got, set) && !(len(set) == 0 && len(got) == 0) {
			t.Errorf("bitmap(formatBitmap(%v)) = %v (%q)", set, got, formatBitmap(set...))
		}
	}
	if got := slices.Sorted(maps.Keys(bitmap("1 0"))); !slices.Equal(got, []int{bits.UintSize}) {
		t.Errorf(`bitmap("1 0") = %v`, got)
	}
	if len(bitmap("")) != 0 || len(bitmap("zz")) != 0 {
		t.Error("bitmap of nothing")
	}
}

func TestSeconds(t *testing.T) {
	for s, want := range map[string]int{"30s": 30, "2min": 120, "10min": 600, "1h": 3600, "0": 0, "off": 0, "": 0} {
		if got := seconds(s); got != want {
			t.Errorf("seconds(%q) = %d, want %d", s, got, want)
		}
	}
}

func TestHasControl(t *testing.T) {
	have := []string{"Master Playback Volume", "SpkrLeft PA Switch", "RX_RX0 Digital Volume", "HPHL"}
	for want, ok := range map[string]bool{"Master": true, "Master Playback Volume": true, "SpkrLeft PA": true, "HPHL": true,
		"RX_RX0 Digital": true, "RX_RX0": false, "Speaker": false, "SpkrLeft": false} {
		if hasControl(have, want) != ok {
			t.Errorf("hasControl(%q) = %v", want, !ok)
		}
	}
}

func TestSkipped(t *testing.T) {
	for id, want := range map[string]bool{"dsp.adsp": true, "dsp": false, "modem.qmi": true, "modem.qrtr": false, "i2c.light": true} {
		if got := skipped([]string{"dsp.*", "modem.qmi", "i2c.*"}, id); got != want {
			t.Errorf("skipped(%s) = %v", id, got)
		}
	}
}
