package se_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/hal/se"
	"github.com/kario-os/kario/hal/se/esetest"
)

// testWait: what the host waits at least for a block here, short for the
// timeouts and long enough for a busy runner.
const testWait = 200 * time.Millisecond

func newLink(t *testing.T) (*esetest.ESE, *se.T1) {
	f := esetest.New()
	l := se.NewT1(f.Open, testWait)
	t.Cleanup(func() {
		l.Close()
		f.Stop()
	})
	return f, l
}

func seen(f *esetest.ESE) []byte {
	var s []byte
	f.Get(func(f *esetest.ESE) { s = append(s, f.Seen...) })
	return s
}

func clearSeen(f *esetest.ESE) { f.Set(func(f *esetest.ESE) { f.Seen = nil }) }

var selectISD = nfc.Select(se.ISDAID)

// The link comes up with S(INTERFACE RESET), whose answer is the ATR;
// I-blocks then count from 0.
func TestT1ATRAndAPDUs(t *testing.T) {
	f, l := newLink(t)
	atr, err := l.ATR()
	if err != nil || !bytes.Equal(atr, esetest.ATR) {
		t.Fatalf("ATR = %X, %v; want %X", atr, err, esetest.ATR)
	}
	for range 2 {
		r, err := l.Transceive(selectISD)
		if err != nil || !bytes.Equal(r, esetest.ISDAnswer()) {
			t.Fatalf("SELECT ISD = %X, %v", r, err)
		}
	}
	if s := seen(f); !bytes.Equal(s, []byte{0xC4, 0x00, 0x40}) {
		t.Fatalf("the host sent %X; want S(INTERFACE RESET), I(0), I(1)", s)
	}
	l.Close()
	if s := seen(f); s[len(s)-1] != 0xC5 {
		t.Fatalf("closing sent %X; want S(END OF APDU SESSION) last", s)
	}
}

// An answer longer than the eSE's IFSD comes chained, each block but the
// last acknowledged by R(N(R)); a command longer than the IFSC goes
// chained the same way.
func TestT1Chaining(t *testing.T) {
	f, l := newLink(t)
	rules := bytes.Repeat([]byte{0xAB}, 40)
	f.Set(func(f *esetest.ESE) { f.IFSD, f.Rules = 16, rules })
	if _, err := l.ATR(); err != nil {
		t.Fatal(err)
	}
	clearSeen(f)
	r, err := l.Transceive(se.GetDataAll)
	if want := append(append([]byte(nil), rules...), 0x90, 0x00); err != nil || !bytes.Equal(r, want) {
		t.Fatalf("GET DATA = %X, %v; want %X", r, err, want)
	}
	if s := seen(f); !bytes.Equal(s, []byte{0x00, 0x90, 0x80}) {
		t.Fatalf("the host sent %X; want I(0), R(1), R(0)", s)
	}

	clearSeen(f)
	long := append([]byte{0x80, 0xE2, 0x00, 0x00, 0xFF}, bytes.Repeat([]byte{0x5C}, 255)...)
	if r, err := l.Transceive(long); err != nil || !bytes.Equal(r, []byte{0x90, 0x00}) {
		t.Fatalf("a 260-byte command = %X, %v", r, err)
	}
	if s := seen(f); !bytes.Equal(s, []byte{0x60, 0x00}) {
		t.Fatalf("the host sent %X; want I(1) chained, I(0)", s)
	}
	var cmds [][]byte
	f.Get(func(f *esetest.ESE) { cmds = f.Commands })
	if !bytes.Equal(cmds[len(cmds)-1], long) {
		t.Fatalf("the eSE had %X", cmds[len(cmds)-1])
	}
}

// The eSE asks for more time (S(WTX)); the host grants it, with 01 as
// NXP's HAL does, and waits on.
func TestT1WTX(t *testing.T) {
	f, l := newLink(t)
	if _, err := l.ATR(); err != nil {
		t.Fatal(err)
	}
	clearSeen(f)
	f.Set(func(f *esetest.ESE) { f.WTX = 3 })
	if r, err := l.Transceive(selectISD); err != nil || !bytes.Equal(r, esetest.ISDAnswer()) {
		t.Fatalf("SELECT ISD = %X, %v", r, err)
	}
	if s := seen(f); !bytes.Equal(s, []byte{0x00, 0xE3, 0xE3, 0xE3}) {
		t.Fatalf("the host sent %X; want I(0) and three S(WTX response)", s)
	}
}

// A block whose LRC is wrong, and bytes that are no block, are refused
// with R(N(R)) and an EDC error; the eSE sends the block again.
func TestT1CorruptedBlock(t *testing.T) {
	f, l := newLink(t)
	if _, err := l.ATR(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		set  func(*esetest.ESE)
		want []byte
	}{
		{"a wrong LRC", func(f *esetest.ESE) { f.Corrupt = 1 }, []byte{0x00, 0x81}},
		{"junk", func(f *esetest.ESE) { f.Junk = 1 }, []byte{0x40, 0x91}},
	} {
		clearSeen(f)
		f.Set(c.set)
		if r, err := l.Transceive(selectISD); err != nil || !bytes.Equal(r, esetest.ISDAnswer()) {
			t.Fatalf("%s: SELECT ISD = %X, %v", c.name, r, err)
		}
		if s := seen(f); !bytes.Equal(s, c.want) {
			t.Fatalf("%s: the host sent %X; want %X", c.name, s, c.want)
		}
	}
}

// Blocks that keep failing end in S(RESYNCH); a command the eSE may have
// run is not sent again, and the next one goes through.
func TestT1Resynch(t *testing.T) {
	f, l := newLink(t)
	if _, err := l.ATR(); err != nil {
		t.Fatal(err)
	}
	clearSeen(f)
	f.Set(func(f *esetest.ESE) { f.Corrupt = 4 })
	if _, err := l.Transceive(selectISD); !errors.Is(err, se.ErrLink) {
		t.Fatalf("SELECT ISD through four bad blocks: %v; want ErrLink", err)
	}
	if s := seen(f); !bytes.Equal(s, []byte{0x00, 0x81, 0x81, 0x81, 0xC0}) {
		t.Fatalf("the host sent %X; want I(0), three R-blocks, S(RESYNCH)", s)
	}
	if r, err := l.Transceive(selectISD); err != nil || !bytes.Equal(r, esetest.ISDAnswer()) {
		t.Fatalf("SELECT ISD after = %X, %v", r, err)
	}
}

// An eSE that answers nothing: the host sends its block once more, then
// gives up in a bounded time; the next exchange resets the eSE, cold
// when it stays silent.
func TestT1Timeout(t *testing.T) {
	f, l := newLink(t)
	if _, err := l.ATR(); err != nil {
		t.Fatal(err)
	}
	clearSeen(f)
	f.Set(func(f *esetest.ESE) { f.Silent = true })
	start := time.Now()
	if _, err := l.Transceive(selectISD); !errors.Is(err, se.ErrTimeout) {
		t.Fatalf("SELECT ISD to a silent eSE: %v; want ErrTimeout", err)
	}
	if d := time.Since(start); d > 10*testWait {
		t.Fatalf("giving up took %v", d)
	}
	if s := seen(f); !bytes.Equal(s, []byte{0x00, 0x00}) {
		t.Fatalf("the host sent %X; want I(0) twice", s)
	}
	if r, err := l.Transceive(selectISD); err != nil || !bytes.Equal(r, esetest.ISDAnswer()) {
		t.Fatalf("SELECT ISD after = %X, %v", r, err)
	}
	f.Get(func(f *esetest.ESE) {
		if f.ColdResets != 1 || f.Resets != 2 {
			t.Fatalf("%d cold resets and %d interface resets; want 1 and 2", f.ColdResets, f.Resets)
		}
	})
}

// An eSE whose device does not open is no card.
func TestESEAbsent(t *testing.T) {
	e := se.NewESE(se.NewT1(func() (io.ReadWriteCloser, error) { return nil, errors.New("no device") }, testWait))
	if _, err := e.ATR(); !errors.Is(err, se.ErrAbsent) {
		t.Fatalf("the ATR through a device that does not open: %v; want ErrAbsent", err)
	}
	if _, _, err := e.OpenChannel(se.ISDAID); !errors.Is(err, se.ErrAbsent) {
		t.Fatalf("a channel through a device that does not open: %v; want ErrAbsent", err)
	}
}

// ESE's channels: MANAGE CHANNEL and a SELECT on the new channel, its
// number in each command's class byte, the link closed with the last.
func TestESEChannels(t *testing.T) {
	f, l := newLink(t)
	e := se.NewESE(l)
	if atr, err := e.ATR(); err != nil || !bytes.Equal(atr, esetest.ATR) {
		t.Fatalf("ATR = %X, %v", atr, err)
	}
	var chs []string
	for i := range 5 {
		ch, sel, err := e.OpenChannel(se.ISDAID)
		if err != nil || !bytes.Equal(sel, esetest.ISDAnswer()) {
			t.Fatalf("channel %d: %q, %X, %v", i, ch, sel, err)
		}
		chs = append(chs, ch)
	}
	if !slices.Equal(chs, []string{"1.1", "2.2", "3.3", "4.4", "5.5"}) {
		t.Fatalf("channels %q", chs)
	}
	for i, cla := range []byte{0x01, 0x02, 0x03, 0x40, 0x41} {
		if r, err := e.Transmit(chs[i], []byte{0x80, 0xCA, 0x00, 0x66, 0x00}); err != nil || nfc.SW(r) != 0x9000 {
			t.Fatalf("channel %s: %X, %v", chs[i], r, err)
		}
		var last []byte
		f.Get(func(f *esetest.ESE) { last = f.Commands[len(f.Commands)-1] })
		if last[0] != cla|0x80 {
			t.Fatalf("channel %s's command went with class %02X; want %02X", chs[i], last[0], cla|0x80)
		}
	}
	if _, _, err := e.OpenChannel([]byte{0xA0, 0x00, 0x00, 0x09, 0x99}); !errors.Is(err, se.ErrNoApplet) {
		t.Fatalf("a channel to no applet: %v; want ErrNoApplet", err)
	}

	f.Set(func(f *esetest.ESE) { f.Held = []byte{1, 2, 3} })
	if r, err := e.Transmit(chs[0], []byte{0x80, 0x10, 0x00, 0x00, 0x00}); err != nil || !bytes.Equal(r, []byte{1, 2, 3, 0x90, 0x00}) {
		t.Fatalf("an answer behind 61xx = %X, %v", r, err)
	}

	for _, ch := range chs {
		e.CloseChannel(ch)
	}
	if _, err := e.Transmit(chs[0], []byte{0x80, 0xCA, 0x00, 0x66, 0x00}); !errors.Is(err, se.ErrClosed) {
		t.Fatalf("a closed channel: %v; want ErrClosed", err)
	}
	var cmds [][]byte
	f.Get(func(f *esetest.ESE) { cmds = f.Commands })
	if !slices.ContainsFunc(cmds, func(c []byte) bool { return bytes.Equal(c, []byte{0x40, 0x70, 0x80, 0x04}) }) {
		t.Fatal("channel 4 was not closed with MANAGE CHANNEL")
	}
	if s := seen(f); s[len(s)-1] != 0xC5 {
		t.Fatalf("the last close sent %X; want S(END OF APDU SESSION) last", s)
	}
}

// A link that fails mid-channel ends every channel; the next channel
// starts with a reset. The eSE numbers that one 1 again, but the handle of
// the channel 1 that ended neither reaches nor closes it: an app still
// holding it would send its commands to another app's applet.
func TestESELinkLost(t *testing.T) {
	f, l := newLink(t)
	e := se.NewESE(l)
	a, _, err := e.OpenChannel(se.ISDAID)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := e.OpenChannel(se.ISDAID)
	if err != nil {
		t.Fatal(err)
	}
	f.Set(func(f *esetest.ESE) { f.Silent = true })
	if _, err := e.Transmit(a, []byte{0x80, 0xCA, 0x00, 0x66, 0x00}); !errors.Is(err, se.ErrClosed) || !errors.Is(err, se.ErrTimeout) {
		t.Fatalf("a channel of a silent eSE: %v; want ErrClosed and ErrTimeout", err)
	}
	if _, err := e.Transmit(b, []byte{0x80, 0xCA, 0x00, 0x66, 0x00}); !errors.Is(err, se.ErrClosed) {
		t.Fatalf("the other channel: %v; want ErrClosed", err)
	}
	f.Set(func(f *esetest.ESE) { f.Silent = false })
	c, _, err := e.OpenChannel(se.ISDAID)
	if err != nil {
		t.Fatalf("a channel after: %v", err)
	}
	var last []byte
	if _, err := e.Transmit(a, []byte{0x80, 0xCA, 0x00, 0x66, 0x00}); !errors.Is(err, se.ErrClosed) {
		f.Get(func(f *esetest.ESE) { last = f.Commands[len(f.Commands)-1] })
		t.Fatalf("the ended channel %s's command reached channel %s: %v (%X)", a, c, err, last)
	}
	e.CloseChannel(a)
	if r, err := e.Transmit(c, []byte{0x80, 0xCA, 0x00, 0x66, 0x00}); err != nil || nfc.SW(r) != 0x9000 {
		t.Fatalf("the channel after, once the ended one's handle closed: %X, %v", r, err)
	}
}

func der(tag []byte, value ...[]byte) []byte {
	v := bytes.Join(value, nil)
	return append(append(append([]byte(nil), tag...), byte(len(v))), v...)
}

// The eSE's ARA-M decides as the SIM's does (UICC over ESE): a rule for
// the app's hash lets it reach the applet and hear of its transactions.
func TestESEAccessRules(t *testing.T) {
	f, l := newLink(t)
	app := bytes.Repeat([]byte{0x11}, 32)
	hash := sha256.Sum256(app)
	aid := []byte{0xA0, 0x00, 0x00, 0x00, 0x03, 0x86, 0x98, 0x07, 0x01}
	rules := der([]byte{0xFF, 0x40}, der([]byte{0xE2},
		der([]byte{0xE1}, der([]byte{0x4F}, aid), der([]byte{0xC1}, hash[:])),
		der([]byte{0xE3}, der([]byte{0xD0}, []byte{0x01}), der([]byte{0xD1}, []byte{0x01}))))
	f.Set(func(f *esetest.ESE) { f.Rules, f.Applets, f.IFSD = rules, [][]byte{aid}, 32 })
	u := se.NewUICC("eSE1", se.NewESE(l))
	id := hex.EncodeToString(hash[:])
	if ok, err := u.EventsAllowed(id, aid); err != nil || !ok {
		t.Fatalf("events for the rule's app: %v, %v", ok, err)
	}
	if ok, err := u.EventsAllowed(hex.EncodeToString(make([]byte, 32)), aid); err != nil || ok {
		t.Fatalf("events for another app: %v, %v", ok, err)
	}
	s := u.OpenSession(id)
	c, _, err := s.OpenLogicalChannel(aid)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := c.Transmit([]byte{0x80, 0x50, 0x00, 0x00, 0x00}); err != nil || nfc.SW(r) != 0x9000 {
		t.Fatalf("a command = %X, %v", r, err)
	}
	if _, _, err := u.OpenSession(hex.EncodeToString(make([]byte, 32))).OpenLogicalChannel(aid); !errors.Is(err, se.ErrDenied) {
		t.Fatalf("another app's channel: %v; want ErrDenied", err)
	}
	s.Close()
}
