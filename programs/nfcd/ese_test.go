package nfcd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/se"
	"github.com/kario-os/kario/hal/se/esetest"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// spiWait: what the host waits at least for a block in these tests.
const spiWait = 200 * time.Millisecond

var eseAppletAID = []byte{0xA0, 0x00, 0x00, 0x06, 0x32, 0x01, 0x01, 0x05}

func tlvDO(tag []byte, value ...[]byte) []byte {
	v := bytes.Join(value, nil)
	return append(append(append([]byte(nil), tag...), byte(len(v))), v...)
}

// eseRules are the ARA-M's rules letting the apps of developer keys keys
// reach eseAppletAID and hear of its transactions.
func eseRules(keys ...string) []byte {
	var rules [][]byte
	for _, key := range keys {
		h := sha256.Sum256([]byte(key))
		rules = append(rules, tlvDO([]byte{0xE2},
			tlvDO([]byte{0xE1}, tlvDO([]byte{0x4F}, eseAppletAID), tlvDO([]byte{0xC1}, h[:])),
			tlvDO([]byte{0xE3}, tlvDO([]byte{0xD0}, []byte{0x01}), tlvDO([]byte{0xD1}, []byte{0x01}))))
	}
	return tlvDO([]byte{0xFF, 0x40}, rules...)
}

// eseWithRules is a fake eSE whose ARA-M lets the app of developer key
// key reach eseAppletAID and hear of its transactions.
func eseWithRules(t *testing.T, key string) (*esetest.ESE, string) {
	h := sha256.Sum256([]byte(key))
	f := esetest.New()
	t.Cleanup(f.Stop)
	f.Set(func(f *esetest.ESE) { f.Rules, f.Applets, f.IFSD = eseRules(key), [][]byte{eseAppletAID}, 32 })
	return f, hex.EncodeToString(h[:])
}

func lastCommand(f *esetest.ESE) []byte {
	var c []byte
	f.Get(func(f *esetest.ESE) { c = f.Commands[len(f.Commands)-1] })
	return c
}

// eSE1 behind a raw NCI controller is NXP's eSE over its SPI (the board's
// nfc_ese): listed, present, its channels opened through it with their
// numbers in each command, and its ARA-M deciding channels and the
// transactions' events as SIM1's does.
func TestESEOverSPI(t *testing.T) {
	f, id := eseWithRules(t, "transit developer")
	h := newSEApps(nil)
	h.withESE(se.NewT1(f.Open, spiWait))
	readers := seDo(t, h, svc.NFCSEReaders, svc.NFCSEArgs{App: "transit"}, "").([]ui.SEReader)
	if !slices.Equal(readers, []ui.SEReader{{Name: ui.SEReaderESE, Present: true}}) {
		t.Fatalf("readers %+v", readers)
	}
	me := svc.NFCSEArgs{App: "transit", Identity: id, Reader: ui.SEReaderESE}
	me.Session = seDo(t, h, svc.NFCSEOpen, me, "").(ui.SESession).Session
	me.AID = strings.ToUpper(hex.EncodeToString(eseAppletAID))
	ch := seDo(t, h, svc.NFCSEChannel, me, "").(ui.SEChannel)
	if ch.Select != "9000" {
		t.Fatalf("SELECT answered %s", ch.Select)
	}
	me.Channel, me.APDU = ch.Channel, "805C000204"
	if r := seDo(t, h, svc.NFCSETransmit, me, "").(ui.SETransmitRes); r.APDU != "9000" {
		t.Fatalf("the command answered %s", r.APDU)
	}
	if c := lastCommand(f); !bytes.Equal(c, []byte{0x81, 0x5C, 0x00, 0x02, 0x04}) {
		t.Fatalf("the eSE had %X; want the command on channel 1", c)
	}

	ev := svc.NFCSEArgs{App: "transit", Identity: id, Reader: ui.SEReaderESE, AID: me.AID}
	seDo(t, h, svc.NFCSEEvents, ev, "")
	ev.Reader = ""
	seDo(t, h, svc.NFCSEEvents, ev, "")
	other := hex.EncodeToString(make([]byte, 32))
	ev.Identity = other
	seDo(t, h, svc.NFCSEEvents, ev, ui.ErrSEDenied)
	ev.Reader = SIM1
	seDo(t, h, svc.NFCSEEvents, ev, ui.ErrSENoReader)

	them := svc.NFCSEArgs{App: "other", Identity: other, Reader: ui.SEReaderESE, AID: me.AID}
	them.Session = seDo(t, h, svc.NFCSEOpen, them, "").(ui.SESession).Session
	seDo(t, h, svc.NFCSEChannel, them, ui.ErrSEDenied)
	them.AID = strings.ToUpper(hex.EncodeToString(se.ISDAID))
	seDo(t, h, svc.NFCSEChannel, them, ui.ErrSEDenied)

	seDo(t, h, svc.NFCSEEnd, svc.NFCSEArgs{App: "transit"}, "")
	seDo(t, h, svc.NFCSEEnd, svc.NFCSEArgs{App: "other"}, "")
	if s, c := h.held("transit"); s != 0 || c != 0 {
		t.Fatalf("transit holds %d sessions and %d channels", s, c)
	}
	f.Get(func(f *esetest.ESE) {
		if f.Seen[len(f.Seen)-1] != 0xC5 {
			t.Fatalf("the last channel's close sent %X; want S(END OF APDU SESSION) last", f.Seen)
		}
	})
}

// eSE1's ARA-M is read again only when its refresh tag moved: while the
// apps' sessions are open, their channels and the question of their
// events read the tag alone; a rule the issuer added moves the tag and
// lets the other app through at its next channel; an ARA-M that gives no
// tag has its rules read each time. Before, each channel and each
// question read every rule over the SPI.
func TestESERulesUnderTheirTag(t *testing.T) {
	f, id := eseWithRules(t, "transit developer")
	f.Set(func(f *esetest.ESE) { f.Refresh = []byte{0, 0, 0, 0, 0, 0, 0, 1} })
	h := newSEApps(nil)
	h.withESE(se.NewT1(f.Open, spiWait))
	reads := func(want int) {
		t.Helper()
		n := 0
		f.Get(func(f *esetest.ESE) {
			for _, c := range f.Commands {
				if len(c) >= 4 && c[1] == 0xCA && c[2] == 0xFF && c[3] == 0x40 {
					n++
				}
			}
		})
		if n != want {
			t.Fatalf("the ARA-M's rules read %d times; want %d", n, want)
		}
	}
	aid := strings.ToUpper(hex.EncodeToString(eseAppletAID))
	open := func(app, identity string) svc.NFCSEArgs {
		a := svc.NFCSEArgs{App: app, Identity: identity, Reader: ui.SEReaderESE, AID: aid}
		a.Session = seDo(t, h, svc.NFCSEOpen, a, "").(ui.SESession).Session
		return a
	}
	channel := func(a svc.NFCSEArgs, want string) {
		t.Helper()
		if r := seDo(t, h, svc.NFCSEChannel, a, want); want == "" {
			seDo(t, h, svc.NFCSEClose, svc.NFCSEArgs{App: a.App, Channel: r.(ui.SEChannel).Channel}, "")
		}
	}
	other := sha256.Sum256([]byte("other developer"))
	me, them := open("transit", id), open("other", hex.EncodeToString(other[:]))
	for range 3 {
		channel(me, "")
	}
	seDo(t, h, svc.NFCSEEvents, me, "")
	channel(them, ui.ErrSEDenied)
	reads(1)

	f.Set(func(f *esetest.ESE) {
		f.Rules, f.Refresh = eseRules("transit developer", "other developer"), []byte{0, 0, 0, 0, 0, 0, 0, 2}
	})
	channel(them, "")
	channel(me, "")
	reads(2)

	f.Set(func(f *esetest.ESE) { f.Refresh = nil })
	channel(them, "")
	seDo(t, h, svc.NFCSEEvents, me, "")
	reads(4)
	seDo(t, h, svc.NFCSEEnd, svc.NFCSEArgs{App: "transit"}, "")
	seDo(t, h, svc.NFCSEEnd, svc.NFCSEArgs{App: "other"}, "")
	if s, c := h.held("transit"); s != 0 || c != 0 {
		t.Fatalf("transit holds %d sessions and %d channels", s, c)
	}
}

// The eSE that stops answering mid-channel: the app's channel is closed,
// its session stays; the next use resets the eSE (cold, through the
// controller, when an interface reset is not answered either).
func TestESEOverSPIStopsAnswering(t *testing.T) {
	f, id := eseWithRules(t, "transit developer")
	h := newSEApps(nil)
	h.withESE(se.NewT1(f.Open, spiWait))
	me := svc.NFCSEArgs{App: "transit", Identity: id, Reader: ui.SEReaderESE, AID: strings.ToUpper(hex.EncodeToString(eseAppletAID))}
	me.Session = seDo(t, h, svc.NFCSEOpen, me, "").(ui.SESession).Session
	me.Channel = seDo(t, h, svc.NFCSEChannel, me, "").(ui.SEChannel).Channel
	f.Set(func(f *esetest.ESE) { f.Silent = true })
	me.APDU = "805C000204"
	seDo(t, h, svc.NFCSETransmit, me, ui.ErrSEClosed)
	if s, c := h.held("transit"); s != 1 || c != 0 {
		t.Fatalf("transit holds %d sessions and %d channels; want 1 and 0", s, c)
	}
	me.Channel = seDo(t, h, svc.NFCSEChannel, me, "").(ui.SEChannel).Channel
	if r := seDo(t, h, svc.NFCSETransmit, me, "").(ui.SETransmitRes); r.APDU != "9000" {
		t.Fatalf("the command answered %s", r.APDU)
	}
	f.Get(func(f *esetest.ESE) {
		if f.ColdResets != 1 {
			t.Fatalf("%d cold resets; want 1", f.ColdResets)
		}
	})
}

// A board whose eSE device does not open (no driver, no access): eSE1 is
// listed but not present, and no channel or transaction gets through.
func TestESEOverSPIAbsent(t *testing.T) {
	h := newSEApps(nil)
	h.withESE(se.NewT1(func() (io.ReadWriteCloser, error) { return nil, fs.ErrPermission }, spiWait))
	readers := seDo(t, h, svc.NFCSEReaders, svc.NFCSEArgs{App: "transit"}, "").([]ui.SEReader)
	if !slices.Equal(readers, []ui.SEReader{{Name: ui.SEReaderESE, Present: false}}) {
		t.Fatalf("readers %+v", readers)
	}
	id := hex.EncodeToString(make([]byte, 32))
	me := svc.NFCSEArgs{App: "transit", Identity: id, Reader: ui.SEReaderESE, AID: strings.ToUpper(hex.EncodeToString(eseAppletAID))}
	me.Session = seDo(t, h, svc.NFCSEOpen, me, "").(ui.SESession).Session
	seDo(t, h, svc.NFCSEChannel, me, ui.ErrSENoReader)
	seDo(t, h, svc.NFCSEEvents, me, ui.ErrSENoReader)
}

// phone-nfcd --probe-ese prints the ATR and the ISD's answer.
func TestProbeESE(t *testing.T) {
	f := esetest.New()
	t.Cleanup(f.Stop)
	var out bytes.Buffer
	if err := probeESE(se.NewT1(f.Open, spiWait), &out); err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("ATR %X\nISD %X\n", esetest.ATR, esetest.ISDAnswer()); out.String() != want {
		t.Fatalf("printed %q, want %q", out.String(), want)
	}
	if err := probeESE(se.NewT1(func() (io.ReadWriteCloser, error) { return nil, fs.ErrNotExist }, spiWait), io.Discard); err == nil {
		t.Fatal("no device, and the probe passed")
	}
}
