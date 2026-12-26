package nfc

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

// Looking for tags while the phone is in use over NCI (TagWatcher), as
// nfcd's loop does: one discovery polls and listens, and card emulation
// goes on.

// pollListen is RF_DISCOVER polling NFC-A and NFC-B and listening on both
// (HCE).
const pollListen = "040001010180018101"

type tagWatcher interface{ WatchTags(on bool) error }

// watch turns n's looking for tags on or off, as nfcd's loop does at its
// start and its end.
func watch(t *testing.T, n *NCI, on bool) {
	t.Helper()
	w, ok := Controller(n).(tagWatcher)
	if !ok || !n.Info().Tags {
		t.Fatalf("the NCI backend does not look for tags while it listens (Tags %v, WatchTags %v)", n.Info().Tags, ok)
	}
	if err := w.WatchTags(on); err != nil {
		t.Fatal(err)
	}
}

// watching is a controller answering as HCE that looks for tags.
func watching(t *testing.T, v2 bool) (*fakeNFCC, *NCI) {
	t.Helper()
	f, n := newFake(t, v2)
	if err := n.Present(&Identity{HCE: true}); err != nil {
		t.Fatal(err)
	}
	f.waitSent(t, MTCmd, GIDRF, OIDRFDiscover, "0280018101")
	watch(t, n, true)
	f.waitSent(t, MTCmd, GIDRF, OIDRFDiscover, pollListen)
	return f, n
}

// rfMark is how many RF_DEACTIVATEs and RF_DISCOVERs the host had sent.
type rfMark struct{ deact, disc int }

func (f *fakeNFCC) mark() rfMark {
	return rfMark{len(f.sent(MTCmd, GIDRF, OIDRFDeactivate)), len(f.sent(MTCmd, GIDRF, OIDRFDiscover))}
}

// since are the RF_DEACTIVATEs the host sent since m; it started no
// discovery since.
func (f *fakeNFCC) since(t *testing.T, m rfMark) string {
	t.Helper()
	if d := f.sent(MTCmd, GIDRF, OIDRFDiscover); len(d) != m.disc {
		t.Fatalf("discovery started anew: %v", d[m.disc:])
	}
	return strings.Join(f.sent(MTCmd, GIDRF, OIDRFDeactivate)[m.deact:], " ")
}

// waiting starts a Read that waits for the controller to find a card.
func waiting(t *testing.T, n *NCI) <-chan readResult {
	done := make(chan readResult, 1)
	go func() {
		tag, err := n.Read(within(t, 2*time.Second))
		done <- readResult{tag, err}
	}()
	return done
}

func result(t *testing.T, done <-chan readResult) readResult {
	t.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(3 * time.Second):
		t.Fatal("Read did not return")
	}
	return readResult{}
}

// settled: the host has taken in what the controller sent before (its
// notifications come in order).
func settled(t *testing.T, f *fakeNFCC, n *NCI) {
	t.Helper()
	f.ntf(GIDRF, OIDRFFieldInfo, 0x01)
	if e := nextEvent(t, n); e.Type != EventField || !e.On {
		t.Fatalf("want the field on, got %+v", e)
	}
}

var otherUID = []byte{0x04, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66}

// While nfcd looks for tags the phone answers readers on: one discovery
// polls NFC-A and NFC-B and listens as HCE, on NCI 2.0 and 1.0; Reads that
// find nothing, as nfcd's loop makes them, neither stop it nor start it
// anew; a reader activating the phone while a Read waits reaches the host
// (the field, the SELECT, the answer, the deselect), the Read waiting on;
// a tag then is that Read's, and letting it go takes the controller back
// to the discovery (RF_DEACTIVATE to discovery, 03).
func TestNCITagsReaderReaches(t *testing.T) {
	aid := []byte{0xF0, 0x01, 0x02, 0x03, 0x04}
	for _, v2 := range []bool{true, false} {
		f, n := newFake(t, v2)
		if err := n.Present(&Identity{HCE: true, AIDs: [][]byte{aid}}); err != nil {
			t.Fatal(err)
		}
		f.waitSent(t, MTCmd, GIDRF, OIDRFDiscover, "0280018101")
		watch(t, n, true)
		f.waitSent(t, MTCmd, GIDRF, OIDRFDiscover, pollListen)
		m := f.mark()
		for range 3 {
			if _, err := n.Read(within(t, 30*time.Millisecond)); !errors.Is(err, ErrNoCard) {
				t.Fatalf("v2=%v: a Read with no tag: %v", v2, err)
			}
		}
		done := waiting(t, n)
		f.ntf(GIDRF, OIDRFFieldInfo, 0x01)
		if e := nextEvent(t, n); e.Type != EventField || !e.On {
			t.Fatalf("v2=%v: want the field on, got %+v", v2, e)
		}
		f.ntf(GIDRF, OIDRFIntfActivated, 0x01, IntfISODep, ProtoISODep, ListenA, 0xFF, 0xFF, 0, ListenA, 0, 0, 0)
		if e := nextEvent(t, n); e.Type != EventActivated || !e.ISODep {
			t.Fatalf("v2=%v: want the reader's ISO-DEP activation, got %+v", v2, e)
		}
		sel := Select(aid)
		f.send(Packet{MT: MTData, Payload: sel})
		if e := nextEvent(t, n); e.Type != EventAPDU || !bytes.Equal(e.APDU, sel) {
			t.Fatalf("v2=%v: want the reader's SELECT, got %+v", v2, e)
		}
		if err := n.Respond(SWOK); err != nil {
			t.Fatal(err)
		}
		f.waitSent(t, MTData, 0, 0, "9000")
		f.ntf(GIDRF, OIDRFDeactivate, DeactSleep, 0x01)
		if e := nextEvent(t, n); e.Type != EventDeactivated || !e.Sleep {
			t.Fatalf("v2=%v: want the reader's deselect, got %+v", v2, e)
		}
		f.ntf(GIDRF, OIDRFDeactivate, DeactDiscovery, 0x02)
		f.ntf(GIDRF, OIDRFFieldInfo, 0x00)
		if e := nextEvent(t, n); e.Type != EventField || e.On {
			t.Fatalf("v2=%v: want the field off, got %+v", v2, e)
		}
		select {
		case r := <-done:
			t.Fatalf("v2=%v: the Read ended with the reader: %+v, %v", v2, r.tag, r.err)
		default:
		}
		if got := f.since(t, m); got != "" {
			t.Fatalf("v2=%v: deactivated %s while looking for tags", v2, got)
		}
		f.ntf(GIDRF, OIDRFIntfActivated, t2tA(ntagUID)...)
		if r := result(t, done); r.err != nil || hx(r.tag.UID) != hx(ntagUID) {
			t.Fatalf("v2=%v: read %+v, %v; want the NTAG", v2, r.tag, r.err)
		}
		n.Release()
		if got := f.since(t, m); got != "03" {
			t.Fatalf("v2=%v: deactivated %q, want once, to discovery (03)", v2, got)
		}
	}
}

// An NTAG found while looking for tags is read as nfcd reads one
// (ReadNDEF): kept on the Frame RF interface, its READs answered (in
// segments on 1.0), the discovery going on. Release takes the controller
// back to it (03), not to idle, and starts nothing anew; a reader then
// reaches the phone, and the next Read gets the next tag.
func TestNCITagsNTAG(t *testing.T) {
	msg := EncodeNDEF([]Record{URIRecord("https://kario.example/poster/" + strings.Repeat("t2", 20))})
	for _, c := range []struct {
		v2  bool
		seg int
	}{{true, 255}, {false, 6}} {
		f, n := watching(t, c.v2)
		m := f.mark()
		f.onData(answers(f, NewType2Tag(ntagUID, msg), c.seg))
		done := waiting(t, n)
		f.ntf(GIDRF, OIDRFIntfActivated, t2tA(ntagUID)...)
		r := result(t, done)
		if r.err != nil || hx(r.tag.UID) != hx(ntagUID) || r.tag.ISODep || r.tag.SAK != 0x00 {
			t.Fatalf("v2=%v: read %+v, %v; want the NTAG", c.v2, r.tag, r.err)
		}
		x := exchanger(t, n)
		if got, err := ReadNDEF(x, r.tag); err != nil || !bytes.Equal(got, msg) {
			t.Fatalf("v2=%v: read %X, %v; want %X", c.v2, got, err, msg)
		}
		if got := f.since(t, m); got != "" {
			t.Fatalf("v2=%v: the tag was deactivated while read: %s", c.v2, got)
		}
		x.Release()
		if got := f.since(t, m); got != "03" {
			t.Fatalf("v2=%v: released, deactivated %q; want to discovery (03)", c.v2, got)
		}
		if _, err := x.Exchange([]byte{0x30, 0x04}); !errors.Is(err, ErrLost) {
			t.Fatalf("v2=%v: a READ after Release: %v", c.v2, err)
		}
		f.ntf(GIDRF, OIDRFIntfActivated, 0x01, IntfISODep, ProtoISODep, ListenB, 0xFF, 0xFF, 0, ListenB, 0, 0, 0)
		if e := nextEvent(t, n); e.Type != EventActivated || !e.ISODep {
			t.Fatalf("v2=%v: after the tag, want a reader's activation, got %+v", c.v2, e)
		}
		f.ntf(GIDRF, OIDRFDeactivate, DeactDiscovery, 0x02)
		done = waiting(t, n)
		f.ntf(GIDRF, OIDRFIntfActivated, t2tA(otherUID)...)
		if r := result(t, done); r.err != nil || hx(r.tag.UID) != hx(otherUID) {
			t.Fatalf("v2=%v: the next tag: %+v, %v", c.v2, r.tag, r.err)
		}
		n.Release()
		if got := f.since(t, m); got != "03 03" {
			t.Fatalf("v2=%v: deactivated %q, want 03 for each tag", c.v2, got)
		}
	}
}

// Two cards found while looking for tags: the ISO-DEP one is picked as in
// reader mode (TestNCIReaderTwoCards), on its interface, and kept for
// commands until Release; a MIFARE Classic card is not kept, and the
// controller goes back to the discovery as Read returns. Neither starts
// discovery anew.
func TestNCITagsTwoCards(t *testing.T) {
	ntag := []byte{0x01, 0x02, PollA, 12, 0x44, 0x00, 7, 0x04, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x01, 0x00}
	bTech := []byte{0x0B, 0x5A, 0x6B, 0x7C, 0x8D, 0x00, 0x00, 0x00, 0x00, 0x80, 0x71, 0x81}
	f, n := watching(t, true)
	m := f.mark()
	done := waiting(t, n)
	f.ntf(GIDRF, OIDRFDiscover, append(ntag, 0x02)...)
	f.ntf(GIDRF, OIDRFDiscover, append(append([]byte{0x02, ProtoISODep, PollB, byte(len(bTech))}, bTech...), 0x00)...)
	f.waitSent(t, MTCmd, GIDRF, OIDRFDiscoverSelect, "020402")
	act := append([]byte{0x02, IntfISODep, ProtoISODep, PollB, 0xFF, 1, byte(len(bTech))}, bTech...)
	f.ntf(GIDRF, OIDRFIntfActivated, append(act, PollB, 0x00, 0x00, 0x02, 0x01, 0x00)...)
	if r := result(t, done); r.err != nil || hx(r.tag.UID) != "5A6B7C8D" || !r.tag.ISODep {
		t.Fatalf("read %+v, %v; want the NFC-B card 5A6B7C8D", r.tag, r.err)
	}
	x := exchanger(t, n)
	ex := exchanging(x, Select([]byte{0xA0, 0x00, 0x00, 0x06, 0x32, 0x01, 0x01, 0x05}))
	f.waitSent(t, MTData, 0, 0, "00A4040008A00000063201010500")
	f.send(Packet{MT: MTData, Payload: []byte{0x90, 0x00}})
	if a := cardAnswer(t, ex); a.err != nil || hx(a.resp) != "9000" {
		t.Fatalf("the chosen card answered %X, %v", a.resp, a.err)
	}
	x.Release()
	if got := f.since(t, m); got != "03" {
		t.Fatalf("deactivated %q, want 03", got)
	}

	done = waiting(t, n)
	classic := []byte{0x04, 0x00, 4, 0xC1, 0xC2, 0xC3, 0xC4, 0x01, 0x08}
	f.ntf(GIDRF, OIDRFIntfActivated, append([]byte{0x01, IntfMIFARE, ProtoMIFARE, PollA, 0xFF, 1, byte(len(classic))}, classic...)...)
	if r := result(t, done); r.err != nil || hx(r.tag.UID) != "C1C2C3C4" || r.tag.SAK != 0x08 {
		t.Fatalf("read %+v, %v; want the MIFARE Classic card", r.tag, r.err)
	}
	if got := f.since(t, m); got != "03 03" {
		t.Fatalf("after the MIFARE Classic card, deactivated %q; want 03 03", got)
	}
	if _, err := x.Exchange([]byte{0x30, 0x04}); !errors.Is(err, ErrNotISODep) {
		t.Fatalf("a command to the MIFARE Classic card: %v", err)
	}
}

// A tag taken away while it is read: the controller deactivates it (link
// loss: back to discovery by itself), reports an RF timeout on the
// connection, or says nothing (frameTimeout). The read fails as the tag
// gone (ErrLost); the host takes the controller back to the discovery (03)
// only where it did not go back by itself, and starts nothing anew; the
// next Read gets the next tag.
func TestNCITagsRemoved(t *testing.T) {
	old := frameTimeout
	frameTimeout = 200 * time.Millisecond
	t.Cleanup(func() { frameTimeout = old })
	tag2 := NewType2Tag(ntagUID, EncodeNDEF([]Record{URIRecord("https://kario.example/" + strings.Repeat("r", 60))}))
	for _, c := range []struct {
		name string
		gone func(f *fakeNFCC)
		want string
	}{
		{"deactivated", func(f *fakeNFCC) { f.ntf(GIDRF, OIDRFDeactivate, DeactDiscovery, 0x02) }, ""},
		{"interface error", func(f *fakeNFCC) { f.ntf(GIDCore, OIDCoreIntfError, 0xB2, 0x00) }, "03"},
		{"no answer", func(*fakeNFCC) {}, "03"},
	} {
		f, n := watching(t, true)
		m := f.mark()
		ntag := answers(f, tag2, 255)
		f.onData(func(cmd []byte) {
			if len(cmd) == 2 && cmd[1] == 7 {
				c.gone(f)
				return
			}
			ntag(cmd)
		})
		done := waiting(t, n)
		f.ntf(GIDRF, OIDRFIntfActivated, t2tA(ntagUID)...)
		r := result(t, done)
		if _, err := ReadNDEF(exchanger(t, n), r.tag); !errors.Is(err, ErrLost) || !strings.Contains(err.Error(), "READ 7") {
			t.Fatalf("%s: the read: %v; want %v at READ 7", c.name, err, ErrLost)
		}
		if got := f.since(t, m); got != c.want {
			t.Fatalf("%s: deactivated %q, want %q", c.name, got, c.want)
		}
		f.onData(answers(f, tag2, 255))
		done = waiting(t, n)
		f.ntf(GIDRF, OIDRFIntfActivated, t2tA(otherUID)...)
		if r := result(t, done); r.err != nil || hx(r.tag.UID) != hx(otherUID) {
			t.Fatalf("%s: the next tag: %+v, %v", c.name, r.tag, r.err)
		}
		n.Release()
		if got := f.since(t, m); got != strings.TrimSpace(c.want+" 03") {
			t.Fatalf("%s: deactivated %q after the next tag", c.name, got)
		}
	}
}

// Between nfcd's Reads (it waits a moment after each tag) a tag the
// controller activates is the next Read's; one it deactivated again by
// then (taken away) is passed over, and the Read waits for the next.
func TestNCITagsBetweenReads(t *testing.T) {
	f, n := watching(t, true)
	m := f.mark()
	f.ntf(GIDRF, OIDRFIntfActivated, t2tA(ntagUID)...)
	settled(t, f, n)
	if tag, err := n.Read(within(t, time.Second)); err != nil || hx(tag.UID) != hx(ntagUID) {
		t.Fatalf("a tag found before the Read: %+v, %v", tag, err)
	}
	n.Release()
	f.ntf(GIDRF, OIDRFIntfActivated, t2tA(otherUID)...)
	f.ntf(GIDRF, OIDRFDeactivate, DeactDiscovery, 0x02)
	settled(t, f, n)
	done := waiting(t, n)
	select {
	case r := <-done:
		t.Fatalf("a tag taken away before the Read was read: %+v, %v", r.tag, r.err)
	case <-time.After(100 * time.Millisecond):
	}
	third := []byte{0x04, 0x77, 0x88, 0x99, 0xAA, 0xBB, 0xCC}
	f.ntf(GIDRF, OIDRFIntfActivated, t2tA(third)...)
	if r := result(t, done); r.err != nil || hx(r.tag.UID) != hx(third) {
		t.Fatalf("the tag after: %+v, %v", r.tag, r.err)
	}
	n.Release()
	if got := f.since(t, m); got != "03 03" {
		t.Fatalf("deactivated %q, want 03 for each tag read", got)
	}
}

// A new identity while looking for tags: with no tag, discovery starts
// anew as it must to set it (RF_DEACTIVATE to idle), polling still beside
// the new listen modes (a UID card: NFC-A only); with a tag kept, the
// controller stays on it, and letting it go starts discovery anew rather
// than going back to the old one. Without an identity it polls alone.
func TestNCITagsNewIdentity(t *testing.T) {
	f, n := watching(t, true)
	if err := n.Present(&Identity{UID: []byte{0x04, 0xD5, 0xE6, 0xF7}}); err != nil {
		t.Fatal(err)
	}
	f.waitSent(t, MTCmd, GIDCore, OIDCoreSetConfig, "02330404D5E6F7320108")
	if got := f.sentNow(t, GIDRF, OIDRFDiscover, 3); got[2] != "03000101018001" {
		t.Fatalf("a UID card while looking for tags discovers %v", got)
	}
	f.onData(answers(f, NewType2Tag(ntagUID, nil), 255))
	done := waiting(t, n)
	f.ntf(GIDRF, OIDRFIntfActivated, t2tA(ntagUID)...)
	if r := result(t, done); r.err != nil {
		t.Fatal(r.err)
	}
	m := f.mark()
	if err := n.Present(&Identity{HCE: true}); err != nil {
		t.Fatal(err)
	}
	if got := f.since(t, m); got != "" {
		t.Fatalf("a new identity cut the tag off: %s", got)
	}
	if r, err := exchanger(t, n).Exchange([]byte{0x30, 0x03}); err != nil || len(r) != 16 {
		t.Fatalf("the tag after a new identity: %X, %v", r, err)
	}
	n.Release()
	if got := f.sentNow(t, GIDRF, OIDRFDiscover, m.disc+1); got[m.disc] != pollListen {
		t.Fatalf("released, the phone discovers %v; want to poll and listen as HCE", got[m.disc:])
	}
	if got := f.sent(MTCmd, GIDRF, OIDRFDeactivate)[m.deact:]; len(got) != 1 || got[0] != "00" {
		t.Fatalf("released with a new identity, deactivated %v; want to idle (00)", got)
	}
	if err := n.Present(nil); err != nil {
		t.Fatal(err)
	}
	if got := f.sentNow(t, GIDRF, OIDRFDiscover, m.disc+2); got[m.disc+1] != "0200010101" {
		t.Fatalf("no identity while looking for tags discovers %v", got[m.disc:])
	}
}

// Looking for tags stopped (the phone locked, a reading session): the
// phone listens alone again, and a Read then is reader mode as before
// (polling alone, then listening again). Turned on twice it starts
// discovery anew once.
func TestNCITagsStop(t *testing.T) {
	f, n := watching(t, true)
	watch(t, n, true)
	if got := f.sent(MTCmd, GIDRF, OIDRFDiscover); len(got) != 2 {
		t.Fatalf("turned on twice, discovers %v", got)
	}
	watch(t, n, false)
	if got := f.sentNow(t, GIDRF, OIDRFDiscover, 3); got[2] != "0280018101" {
		t.Fatalf("no longer looking for tags, discovers %v", got)
	}
	if _, err := n.Read(within(t, 30*time.Millisecond)); !errors.Is(err, ErrNoCard) {
		t.Fatal(err)
	}
	if got := f.sentNow(t, GIDRF, OIDRFDiscover, 5); got[3] != "0200010101" || got[4] != "0280018101" {
		t.Fatalf("a Read in reader mode discovers %v", got[3:])
	}
}

// Looking for tags stopped with a tag kept (nfcd's loop cancelled as its
// Read found one): the tag is let go, and the phone listens alone again
// rather than staying on it.
func TestNCITagsStopWithATag(t *testing.T) {
	f, n := watching(t, true)
	done := waiting(t, n)
	f.ntf(GIDRF, OIDRFIntfActivated, t2tA(ntagUID)...)
	if r := result(t, done); r.err != nil {
		t.Fatal(r.err)
	}
	m := f.mark()
	watch(t, n, false)
	if got := f.sentNow(t, GIDRF, OIDRFDiscover, m.disc+1); got[m.disc] != "0280018101" {
		t.Fatalf("stopped with a tag kept, discovers %v; want to listen alone", got[m.disc:])
	}
	if got := f.sent(MTCmd, GIDRF, OIDRFDeactivate)[m.deact:]; len(got) != 1 || got[0] != "00" {
		t.Fatalf("stopped with a tag kept, deactivated %v; want to idle (00)", got)
	}
	if _, err := exchanger(t, n).Exchange([]byte{0x30, 0x03}); !errors.Is(err, ErrLost) {
		t.Fatalf("a command to the tag let go: %v", err)
	}
	settled(t, f, n)
	f.ntf(GIDRF, OIDRFIntfActivated, 0x01, IntfISODep, ProtoISODep, ListenA, 0xFF, 0xFF, 0, ListenA, 0, 0, 0)
	if e := nextEvent(t, n); e.Type != EventActivated || !e.ISODep {
		t.Fatalf("a reader after: %+v", e)
	}
}
