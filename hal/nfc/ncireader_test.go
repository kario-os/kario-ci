package nfc

import (
	"bytes"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"
)

// An app's session with a CPU card on an NCI controller (Exchanger), as
// nfcd holds one for nfc.transceive.

func hx(b []byte) string { return strings.ToUpper(hex.EncodeToString(b)) }

// exchanger is n as nfcd reaches the card it read.
func exchanger(t *testing.T, n *NCI) Exchanger {
	t.Helper()
	x, ok := Controller(n).(Exchanger)
	if !ok {
		t.Fatal("the NCI backend keeps no card it read for commands (no Exchanger)")
	}
	return x
}

// isoDepA is RF_INTF_ACTIVATED_NTF for an ISO-DEP card with uid on NFC-A
// (ATQA 0400, SAK 20) on the ISO-DEP RF interface: data packets of at
// most max bytes, credits to send them on; then the data exchange's mode
// and bit rates and the card's RATS response.
func isoDepA(uid []byte, max, credits byte) []byte {
	tech := append(append([]byte{0x04, 0x00, byte(len(uid))}, uid...), 0x01, 0x20)
	pl := append([]byte{0x01, IntfISODep, ProtoISODep, PollA, max, credits, byte(len(tech))}, tech...)
	return append(pl, PollA, 0x00, 0x00, 0x05, 0x04, 0x78, 0x80, 0x70, 0x02)
}

type readResult struct {
	tag Tag
	err error
}

// reading starts a Read and waits until the controller is told to poll.
func reading(t *testing.T, f *fakeNFCC, n *NCI) <-chan readResult {
	t.Helper()
	done := make(chan readResult, 1)
	go func() {
		tag, err := n.Read(within(t, 2*time.Second))
		done <- readResult{tag, err}
	}()
	f.waitSent(t, MTCmd, GIDRF, OIDRFDiscover, "0200010101")
	return done
}

// readISODep reads the ISO-DEP card the controller activates, and keeps
// it for commands.
func readISODep(t *testing.T, f *fakeNFCC, n *NCI, max, credits byte) Exchanger {
	t.Helper()
	done := reading(t, f, n)
	f.ntf(GIDRF, OIDRFIntfActivated, isoDepA([]byte{0x08, 0x1A, 0x2B, 0x3C}, max, credits)...)
	r := <-done
	if r.err != nil || hx(r.tag.UID) != "081A2B3C" || !r.tag.ISODep || r.tag.SAK != 0x20 {
		t.Fatalf("read %+v, %v", r.tag, r.err)
	}
	return exchanger(t, n)
}

type cardReply struct {
	resp []byte
	err  error
}

func exchanging(x Exchanger, apdu []byte) <-chan cardReply {
	done := make(chan cardReply, 1)
	go func() {
		r, err := x.Exchange(apdu)
		done <- cardReply{r, err}
	}()
	return done
}

func cardAnswer(t *testing.T, done <-chan cardReply) cardReply {
	t.Helper()
	select {
	case a := <-done:
		return a
	case <-time.After(3 * time.Second):
		t.Fatal("Exchange did not return")
	}
	return cardReply{}
}

// dataSent are the data packets the host sent.
func (f *fakeNFCC) dataSent() []Packet {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Packet
	for _, p := range f.got {
		if p.MT == MTData {
			out = append(out, p)
		}
	}
	return out
}

// sentNow waits until the host sent n commands of the kind, and is them.
func (f *fakeNFCC) sentNow(t *testing.T, gid, oid byte, n int) []string {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if got := f.sent(MTCmd, gid, oid); len(got) >= n {
			return got
		}
	}
	got := f.sent(MTCmd, gid, oid)
	t.Fatalf("the host sent %d of %X/%X, want %d: %v", len(got), gid, oid, n, got)
	return got
}

// listensAgain: after a session the host deactivated the card (the second
// RF_DEACTIVATE, after the one before polling) and listens as before.
func listensAgain(t *testing.T, f *fakeNFCC, v2 bool) {
	t.Helper()
	f.sentNow(t, GIDRF, OIDRFDeactivate, 2)
	if got := f.sentNow(t, GIDRF, OIDRFDiscover, 3); len(got) != 3 || got[2] != "0280018101" {
		t.Fatalf("v2=%v: after the session the phone discovers %v, want to listen again", v2, got)
	}
}

// A SELECT and a READ BINARY to a CPU card: the host maps ISO-DEP to its
// RF interface; the card the controller activates on it stays activated
// after Read (no RF_DEACTIVATE, the phone not listening meanwhile); each
// command goes as a data packet on the static RF connection, the second
// only once the controller gave the credit back; the answers come back
// whole, the second from two segments. Release deactivates the card and
// the phone listens again as before; the card is gone for commands then.
func TestNCIReaderSession(t *testing.T) {
	aid := []byte{0xA0, 0x00, 0x00, 0x00, 0x03, 0x86, 0x98, 0x07}
	for _, v2 := range []bool{true, false} {
		f, n := newFake(t, v2)
		f.waitSent(t, MTCmd, GIDRF, OIDRFDiscoverMap, "01040302")
		if err := n.Present(&Identity{HCE: true}); err != nil {
			t.Fatal(err)
		}
		f.waitSent(t, MTCmd, GIDRF, OIDRFDiscover, "0280018101")
		x := readISODep(t, f, n, 0xFF, 1)
		time.Sleep(50 * time.Millisecond)
		if got := f.sent(MTCmd, GIDRF, OIDRFDeactivate); len(got) != 1 {
			t.Fatalf("v2=%v: the card read was deactivated: %v", v2, got)
		}
		if got := f.sent(MTCmd, GIDRF, OIDRFDiscover); len(got) != 2 {
			t.Fatalf("v2=%v: discovery after reading: %v", v2, got)
		}

		sel := Select(aid)
		done := exchanging(x, sel)
		f.waitSent(t, MTData, 0, 0, hx(sel))
		fci := unhex(t, "6F10 8408 A000000003869807 A504 9F6501FF 9000")
		f.send(Packet{MT: MTData, Payload: fci})
		if a := cardAnswer(t, done); a.err != nil || !bytes.Equal(a.resp, fci) {
			t.Fatalf("v2=%v: SELECT answered %X, %v", v2, a.resp, a.err)
		}

		readBinary := []byte{0x00, 0xB0, 0x95, 0x00, 0x00}
		done = exchanging(x, readBinary)
		time.Sleep(50 * time.Millisecond)
		if got := f.dataSent(); len(got) != 1 {
			t.Fatalf("v2=%v: the READ BINARY went without a credit: %d data packets", v2, len(got))
		}
		f.ntf(GIDCore, OIDCoreConnCredits, 0x01, 0x00, 0x01)
		f.waitSent(t, MTData, 0, 0, hx(readBinary))
		file := append(bytes.Repeat([]byte{0x5A}, 256), 0x90, 0x00)
		f.send(Packet{MT: MTData, PBF: true, Payload: file[:255]})
		f.send(Packet{MT: MTData, Payload: file[255:]})
		if a := cardAnswer(t, done); a.err != nil || !bytes.Equal(a.resp, file) {
			t.Fatalf("v2=%v: READ BINARY answered %d bytes, %v", v2, len(a.resp), a.err)
		}

		x.Release()
		listensAgain(t, f, v2)
		if _, err := x.Exchange(readBinary); !errors.Is(err, ErrLost) {
			t.Fatalf("v2=%v: a command after Release: %v", v2, err)
		}
	}
}

// While the card stays for the app, a new identity (the phone locked, say)
// waits: the card is not deactivated and answers on, and once released
// the phone answers as that identity.
func TestNCIReaderSessionKeepsTheCard(t *testing.T) {
	f, n := newFake(t, true)
	if err := n.Present(&Identity{HCE: true}); err != nil {
		t.Fatal(err)
	}
	x := readISODep(t, f, n, 0xFF, 2)
	if err := n.Present(&Identity{UID: []byte{0x04, 0xD5, 0xE6, 0xF7}}); err != nil {
		t.Fatal(err)
	}
	if got := f.sent(MTCmd, GIDRF, OIDRFDeactivate); len(got) != 1 {
		t.Fatalf("a new identity deactivated the card: %v", got)
	}
	done := exchanging(x, []byte{0x80, 0x5C, 0x00, 0x02, 0x04})
	f.waitSent(t, MTData, 0, 0, "805C000204")
	f.send(Packet{MT: MTData, Payload: []byte{0x00, 0x00, 0x04, 0xD2, 0x90, 0x00}})
	if a := cardAnswer(t, done); a.err != nil || hx(a.resp) != "000004D29000" {
		t.Fatalf("the card after a new identity: %X, %v", a.resp, a.err)
	}
	if got := f.sent(MTCmd, GIDCore, OIDCoreSetConfig); len(got) != 2 {
		t.Fatalf("the identity was set during the session: %v", got)
	}
	x.Release()
	f.waitSent(t, MTCmd, GIDCore, OIDCoreSetConfig, "02330404D5E6F7320108")
	if got := f.sentNow(t, GIDRF, OIDRFDiscover, 3); got[2] != "018001" {
		t.Fatalf("after the session the phone discovers %v, want to answer as the UID card", got)
	}
}

// A command longer than the controller's data packets goes in segments of
// its Max Data Packet Payload Size (32 here), More on all but the last,
// each on a credit: two to begin with, the third once one came back. A
// controller that gives no flow control (credits FF) takes them at once.
func TestNCIReaderLongAPDU(t *testing.T) {
	update := append([]byte{0x00, 0xD6, 0x00, 0x00, 70}, bytes.Repeat([]byte{0xC3}, 70)...)
	for _, credits := range []byte{2, 0xFF} {
		f, n := newFake(t, true)
		x := readISODep(t, f, n, 32, credits)
		done := exchanging(x, update)
		if credits == 2 {
			for end := time.Now().Add(2 * time.Second); len(f.dataSent()) < 2 && time.Now().Before(end); {
				time.Sleep(5 * time.Millisecond)
			}
			time.Sleep(50 * time.Millisecond)
			if got := len(f.dataSent()); got != 2 {
				t.Fatalf("credits %d: %d segments sent on 2 credits", credits, got)
			}
			f.ntf(GIDCore, OIDCoreConnCredits, 0x01, 0x00, 0x01)
		}
		f.waitSent(t, MTData, 0, 0, hx(update[64:]))
		var whole []byte
		for i, p := range f.dataSent() {
			if want := i < 2; p.PBF != want || len(p.Payload) != []int{32, 32, 11}[i] {
				t.Fatalf("credits %d: segment %d of %d bytes, more=%v", credits, i, len(p.Payload), p.PBF)
			}
			whole = append(whole, p.Payload...)
		}
		if !bytes.Equal(whole, update) {
			t.Fatalf("credits %d: the segments carry %X", credits, whole)
		}
		f.send(Packet{MT: MTData, Payload: []byte{0x90, 0x00}})
		if a := cardAnswer(t, done); a.err != nil || hx(a.resp) != "9000" {
			t.Fatalf("credits %d: UPDATE BINARY answered %X, %v", credits, a.resp, a.err)
		}
	}
}

// A card taken away in the middle of a session: the controller
// deactivates it (link loss), reports an RF timeout on the connection, or
// says nothing at all. The command in flight fails as the other backends'
// do (ErrLost), the phone listens again, and the next command fails at
// once.
func TestNCIReaderCardRemoved(t *testing.T) {
	old := cardTimeout
	cardTimeout = 300 * time.Millisecond
	t.Cleanup(func() { cardTimeout = old })
	for _, c := range []struct {
		name string
		gone func(f *fakeNFCC)
	}{
		{"deactivated", func(f *fakeNFCC) { f.ntf(GIDRF, OIDRFDeactivate, DeactDiscovery, 0x02) }},
		{"interface error", func(f *fakeNFCC) { f.ntf(GIDCore, OIDCoreIntfError, 0xB2, 0x00) }},
		{"no answer", func(*fakeNFCC) {}},
	} {
		f, n := newFake(t, true)
		if err := n.Present(&Identity{HCE: true}); err != nil {
			t.Fatal(err)
		}
		x := readISODep(t, f, n, 0xFF, 0xFF)
		done := exchanging(x, []byte{0x00, 0xB2, 0x01, 0x0C, 0x00})
		f.waitSent(t, MTData, 0, 0, "00B2010C00")
		f.send(Packet{MT: MTData, Payload: []byte{0x70, 0x00, 0x90, 0x00}})
		if a := cardAnswer(t, done); a.err != nil {
			t.Fatalf("%s: the first READ RECORD: %v", c.name, a.err)
		}
		done = exchanging(x, []byte{0x00, 0xB2, 0x02, 0x0C, 0x00})
		f.waitSent(t, MTData, 0, 0, "00B2020C00")
		c.gone(f)
		if a := cardAnswer(t, done); !errors.Is(a.err, ErrLost) {
			t.Fatalf("%s: the READ RECORD in flight: %X, %v; want %v", c.name, a.resp, a.err, ErrLost)
		}
		listensAgain(t, f, true)
		t0 := time.Now()
		if _, err := x.Exchange([]byte{0x00, 0xB2, 0x03, 0x0C, 0x00}); !errors.Is(err, ErrLost) || time.Since(t0) > 100*time.Millisecond {
			t.Fatalf("%s: a command after the card went: %v after %v", c.name, err, time.Since(t0))
		}
	}
}

// Two cards on the phone: the controller lists them (RF_DISCOVER_NTF, the
// first with More) and activates the one the host selects, the ISO-DEP
// card, on the ISO-DEP RF interface, though it is listed second and on
// NFC-B (its PUPI is the UID). Without an ISO-DEP card the first is
// selected (a Type 2 tag on the Frame RF interface), and kept for its
// READs until Release. A MIFARE Classic card, on NXP's interface for it,
// is not kept: a command to it is refused, and the phone listens again.
func TestNCIReaderTwoCards(t *testing.T) {
	ntag := []byte{0x01, 0x02, PollA, 12, 0x44, 0x00, 7, 0x04, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x01, 0x00}
	bTech := []byte{0x0B, 0x5A, 0x6B, 0x7C, 0x8D, 0x00, 0x00, 0x00, 0x00, 0x80, 0x71, 0x81}
	f, n := newFake(t, true)
	if err := n.Present(&Identity{HCE: true}); err != nil {
		t.Fatal(err)
	}
	done := reading(t, f, n)
	f.ntf(GIDRF, OIDRFDiscover, append(ntag, 0x02)...)
	f.ntf(GIDRF, OIDRFDiscover, append(append([]byte{0x02, ProtoISODep, PollB, byte(len(bTech))}, bTech...), 0x00)...)
	f.waitSent(t, MTCmd, GIDRF, OIDRFDiscoverSelect, "020402")
	act := append([]byte{0x02, IntfISODep, ProtoISODep, PollB, 0xFF, 1, byte(len(bTech))}, bTech...)
	f.ntf(GIDRF, OIDRFIntfActivated, append(act, PollB, 0x00, 0x00, 0x02, 0x01, 0x00)...)
	r := <-done
	if r.err != nil || hx(r.tag.UID) != "5A6B7C8D" || !r.tag.ISODep {
		t.Fatalf("read %+v, %v; want the NFC-B card 5A6B7C8D", r.tag, r.err)
	}
	if got := f.sent(MTCmd, GIDRF, OIDRFDiscoverSelect); len(got) != 1 {
		t.Fatalf("selected %v", got)
	}
	x := exchanger(t, n)
	ex := exchanging(x, Select([]byte{0xA0, 0x00, 0x00, 0x06, 0x32, 0x01, 0x01, 0x05}))
	f.waitSent(t, MTData, 0, 0, "00A4040008A00000063201010500")
	f.send(Packet{MT: MTData, Payload: []byte{0x90, 0x00}})
	if a := cardAnswer(t, ex); a.err != nil || hx(a.resp) != "9000" {
		t.Fatalf("the chosen card answered %X, %v", a.resp, a.err)
	}
	x.Release()
	listensAgain(t, f, true)

	f, n = newFake(t, true)
	if err := n.Present(&Identity{HCE: true}); err != nil {
		t.Fatal(err)
	}
	done = reading(t, f, n)
	f.ntf(GIDRF, OIDRFDiscover, append(ntag, 0x02)...)
	f.ntf(GIDRF, OIDRFDiscover, 0x02, 0x80, PollA, 0x00, 0x00)
	f.waitSent(t, MTCmd, GIDRF, OIDRFDiscoverSelect, "010201")
	f.onData(answers(f, NewType2Tag(ntag[7:14], EncodeNDEF([]Record{TextRecord("en", "two")})), 255))
	f.ntf(GIDRF, OIDRFIntfActivated, append([]byte{0x01, IntfFrame, 0x02, PollA, 0xFF, 1}, ntag[3:]...)...)
	if r := <-done; r.err != nil || hx(r.tag.UID) != "04112233445566" || r.tag.ISODep {
		t.Fatalf("read %+v, %v; want the Type 2 tag", r.tag, r.err)
	}
	x = exchanger(t, n)
	if r, err := x.Exchange([]byte{0x30, 0x03}); err != nil || len(r) != 16 || hx(r[:4]) != "E1101200" {
		t.Fatalf("READ 3 of the Type 2 tag: %X, %v", r, err)
	}
	if got := f.sent(MTCmd, GIDRF, OIDRFDeactivate); len(got) != 1 {
		t.Fatalf("the Type 2 tag was deactivated before Release: %v", got)
	}
	x.Release()
	listensAgain(t, f, true)

	f, n = newFake(t, true)
	if err := n.Present(&Identity{HCE: true}); err != nil {
		t.Fatal(err)
	}
	done = reading(t, f, n)
	classic := []byte{0x04, 0x00, 4, 0xC1, 0xC2, 0xC3, 0xC4, 0x01, 0x08}
	f.ntf(GIDRF, OIDRFIntfActivated, append([]byte{0x01, IntfMIFARE, ProtoMIFARE, PollA, 0xFF, 1, byte(len(classic))}, classic...)...)
	if r := <-done; r.err != nil || hx(r.tag.UID) != "C1C2C3C4" || r.tag.SAK != 0x08 {
		t.Fatalf("read %+v, %v; want the MIFARE Classic card", r.tag, r.err)
	}
	listensAgain(t, f, true)
	if _, err := exchanger(t, n).Exchange([]byte{0x30, 0x04}); !errors.Is(err, ErrNotISODep) {
		t.Fatalf("a command to the MIFARE Classic card: %v", err)
	}
}

// t2tA is RF_INTF_ACTIVATED_NTF for an NTAG with uid on NFC-A (ATQA 4400,
// SAK 00), protocol T2T on the Frame RF interface, with one credit; then
// the data exchange's mode and bit rates, and no activation parameters.
func t2tA(uid []byte) []byte {
	tech := append(append([]byte{0x44, 0x00, byte(len(uid))}, uid...), 0x01, 0x00)
	pl := append([]byte{0x01, IntfFrame, 0x02, PollA, 0xFF, 1, byte(len(tech))}, tech...)
	return append(pl, PollA, 0x00, 0x00, 0x00)
}

// answers plays tag on the fake controller: each frame answered as tag
// answers it, in data packets of at most seg bytes, the Frame RF
// interface's status octet (STATUS_OK) after the answer.
func answers(f *fakeNFCC, tag Applet, seg int) func(cmd []byte) {
	return func(cmd []byte) {
		for _, p := range DataPackets(0, append(tag.Answer(cmd), 0x00), seg) {
			f.send(p)
		}
	}
}

// readT2T reads the NTAG the controller activates on the Frame RF
// interface, played by card.
func readT2T(t *testing.T, f *fakeNFCC, n *NCI, card func(cmd []byte)) (Tag, Exchanger) {
	t.Helper()
	if err := n.Present(&Identity{HCE: true}); err != nil {
		t.Fatal(err)
	}
	f.waitSent(t, MTCmd, GIDRF, OIDRFDiscover, "0280018101")
	f.onData(card)
	done := reading(t, f, n)
	f.ntf(GIDRF, OIDRFIntfActivated, t2tA(ntagUID)...)
	r := <-done
	if r.err != nil || hx(r.tag.UID) != hx(ntagUID) || r.tag.ISODep || r.tag.SAK != 0x00 || r.tag.ATQA != [2]byte{0x44, 0x00} {
		t.Fatalf("read %+v, %v; want the NTAG", r.tag, r.err)
	}
	return r.tag, exchanger(t, n)
}

// The link on an NTAG213 read over NCI as nfcd reads a tag (ReadNDEF):
// the tag the controller activates on the Frame RF interface stays
// activated after Read (no RF_DEACTIVATE, the phone not listening
// meanwhile); each READ goes as a raw frame (30 and the page) in a data
// packet on the static RF connection, on the credit the controller gave
// back; its 16 bytes come back with the Frame RF interface's status octet
// after them, in one packet or in segments (1.0 here). Five READs cover
// the message; Release deactivates the tag and the phone listens again.
func TestNCIReadType2(t *testing.T) {
	msg := EncodeNDEF([]Record{URIRecord("https://kario.example/poster/" + strings.Repeat("t2", 20))})
	for _, c := range []struct {
		v2  bool
		seg int
	}{{true, 255}, {false, 6}} {
		f, n := newFake(t, c.v2)
		tag, x := readT2T(t, f, n, answers(f, NewType2Tag(ntagUID, msg), c.seg))
		got, err := ReadNDEF(x, tag)
		if err != nil || !bytes.Equal(got, msg) {
			t.Fatalf("v2=%v: read %X, %v; want %X", c.v2, got, err, msg)
		}
		if rs, err := ParseNDEF(got); err != nil || len(rs) != 1 {
			t.Fatalf("v2=%v: the message: %v %v", c.v2, rs, err)
		} else if uri, ok := rs[0].URI(); !ok || uri != "https://kario.example/poster/"+strings.Repeat("t2", 20) {
			t.Fatalf("v2=%v: the link %q", c.v2, uri)
		}
		var reads []string
		for _, p := range f.dataSent() {
			reads = append(reads, hx(p.Payload))
		}
		if got, want := strings.Join(reads, " "), "3003 3007 300B 300F 3013"; got != want {
			t.Fatalf("v2=%v: the frames sent: %s, want %s", c.v2, got, want)
		}
		if got := f.sent(MTCmd, GIDRF, OIDRFDeactivate); len(got) != 1 {
			t.Fatalf("v2=%v: the tag was deactivated while read: %v", c.v2, got)
		}
		if got := f.sent(MTCmd, GIDRF, OIDRFDiscover); len(got) != 2 {
			t.Fatalf("v2=%v: discovery while reading: %v", c.v2, got)
		}
		x.Release()
		listensAgain(t, f, c.v2)
		if _, err := x.Exchange([]byte{0x30, 0x04}); !errors.Is(err, ErrLost) {
			t.Fatalf("v2=%v: a READ after Release: %v", c.v2, err)
		}
	}
}

// A Type 2 tag refusing a READ (a page behind its password, say) answers
// a 4-bit NACK: a data packet of one octet, the four bits low, its status
// STATUS_OK_4_BIT on NCI 2.0 and STATUS_OK on 1.0. It reaches nfcd as one
// octet, told apart from data: the read fails naming the NACK, the tag
// neither gone nor one without NDEF, and stays activated until Release.
func TestNCIType2NACK(t *testing.T) {
	msg := EncodeNDEF([]Record{URIRecord("https://kario.example/" + strings.Repeat("n", 60))})
	for _, c := range []struct {
		v2     bool
		status byte
	}{{true, 0x14}, {false, 0x00}} {
		f, n := newFake(t, c.v2)
		ntag := answers(f, NewType2Tag(ntagUID, msg), 255)
		tag, x := readT2T(t, f, n, func(cmd []byte) {
			if len(cmd) == 2 && cmd[1] >= 11 {
				f.send(Packet{MT: MTData, Payload: []byte{0x00, c.status}})
				return
			}
			ntag(cmd)
		})
		_, err := ReadNDEF(x, tag)
		if err == nil || errors.Is(err, ErrLost) || errors.Is(err, ErrNoNDEF) || !strings.Contains(err.Error(), "READ 11: NACK 0") {
			t.Fatalf("v2=%v: a READ answered with a NACK: %v", c.v2, err)
		}
		if r, err := x.Exchange([]byte{0x30, 0x0F}); err != nil || hx(r) != "00" {
			t.Fatalf("v2=%v: a NACK is %X, %v; want the octet 00", c.v2, r, err)
		}
		if got := f.sent(MTCmd, GIDRF, OIDRFDeactivate); len(got) != 1 {
			t.Fatalf("v2=%v: a NACK let the tag go: %v", c.v2, got)
		}
		x.Release()
		listensAgain(t, f, c.v2)
	}
}

// A Type 2 tag taken away in the middle of a read: the controller
// deactivates it (link loss), reports an RF timeout on the connection,
// ends the answer in a status that is no OK (the frame corrupted, an RF
// timeout), or says nothing at all, which the host waits frameTimeout
// for, not the 6 s an ISO-DEP card gets. The read fails as the tag gone
// (ErrLost), not as one without NDEF; the phone listens again, and the
// next READ fails at once.
func TestNCIType2Removed(t *testing.T) {
	msg := EncodeNDEF([]Record{URIRecord("https://kario.example/" + strings.Repeat("r", 60))})
	tag2 := NewType2Tag(ntagUID, msg)
	for _, c := range []struct {
		name string
		gone func(f *fakeNFCC)
	}{
		{"deactivated", func(f *fakeNFCC) { f.ntf(GIDRF, OIDRFDeactivate, DeactDiscovery, 0x02) }},
		{"interface error", func(f *fakeNFCC) { f.ntf(GIDCore, OIDCoreIntfError, 0xB2, 0x00) }},
		{"frame corrupted", func(f *fakeNFCC) {
			f.send(Packet{MT: MTData, Payload: append(tag2.Answer([]byte{0x30, 0x07}), 0x02)})
		}},
		{"RF timeout in the status", func(f *fakeNFCC) { f.send(Packet{MT: MTData, Payload: []byte{0xB2}}) }},
		{"no answer", func(*fakeNFCC) {}},
	} {
		f, n := newFake(t, true)
		ntag := answers(f, tag2, 255)
		tag, x := readT2T(t, f, n, func(cmd []byte) {
			if len(cmd) == 2 && cmd[1] == 7 {
				c.gone(f)
				return
			}
			ntag(cmd)
		})
		t0 := time.Now()
		_, err := ReadNDEF(x, tag)
		if !errors.Is(err, ErrLost) || !strings.Contains(err.Error(), "READ 7") || time.Since(t0) > 3*time.Second {
			t.Fatalf("%s: the read: %v after %v; want %v at READ 7 within 3 s", c.name, err, time.Since(t0), ErrLost)
		}
		listensAgain(t, f, true)
		t0 = time.Now()
		if _, err := x.Exchange([]byte{0x30, 0x04}); !errors.Is(err, ErrLost) || time.Since(t0) > 100*time.Millisecond {
			t.Fatalf("%s: a READ after the tag went: %v after %v", c.name, err, time.Since(t0))
		}
	}
}
