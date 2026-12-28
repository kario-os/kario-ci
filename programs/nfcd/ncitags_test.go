package nfcd

import (
	"encoding/hex"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/svc"
)

// nciFake is an NCI 2.0 controller with no NFCEE on a pipe, for nfcd's
// tests over the NCI backend (hal/nfc's own fake is in that package's
// tests): it answers every command, records what the host sent, and plays
// the tag it holds (tag) for the host's frames.
type nciFake struct {
	fromHost *io.PipeReader
	toHost   *io.PipeWriter
	mu       sync.Mutex
	got      []nfc.Packet
	tag      nfc.Applet
}

type nciPipes struct {
	io.Reader
	io.Writer
	closers []io.Closer
}

func (p nciPipes) Close() error {
	for _, c := range p.closers {
		c.Close()
	}
	return nil
}

func newNCIFake(t *testing.T) (*nciFake, *nfc.NCI) {
	t.Helper()
	hr, fw := io.Pipe()
	fr, hw := io.Pipe()
	f := &nciFake{fromHost: fr, toHost: fw}
	go f.run()
	n, err := nfc.NewNCI(nciPipes{Reader: hr, Writer: hw, closers: []io.Closer{hr, hw, fr, fw}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.Close() })
	return f, n
}

func (f *nciFake) send(p nfc.Packet) { _, _ = f.toHost.Write(p.Bytes()) }

func (f *nciFake) ntf(gid, oid byte, pl ...byte) {
	f.send(nfc.Packet{MT: nfc.MTNtf, GID: gid, OID: oid, Payload: pl})
}

func (f *nciFake) run() {
	for {
		p, err := nfc.ReadPacket(f.fromHost)
		if err != nil {
			return
		}
		f.mu.Lock()
		f.got = append(f.got, p)
		tag := f.tag
		f.mu.Unlock()
		rsp := func(pl ...byte) { f.send(nfc.Packet{MT: nfc.MTRsp, GID: p.GID, OID: p.OID, Payload: pl}) }
		switch {
		case p.MT == nfc.MTData && tag != nil:
			f.ntf(nfc.GIDCore, nfc.OIDCoreConnCredits, 0x01, 0x00, 0x01)
			f.send(nfc.Packet{MT: nfc.MTData, Payload: append(tag.Answer(p.Payload), 0x00)})
		case p.MT != nfc.MTCmd:
		case p.GID == nfc.GIDCore && p.OID == nfc.OIDCoreReset:
			rsp(0x00)
			f.ntf(nfc.GIDCore, nfc.OIDCoreReset, 0x02, 0x00, 0x20, 0x04, 0x00)
		case p.GID == nfc.GIDCore && p.OID == nfc.OIDCoreInit:
			rsp(0x00, 0, 0, 0, 0, 1, 0x00, 0x02, 0xFF, 0xFF, 1, 0, 0, 1, nfc.IntfISODep, 0)
		case p.GID == nfc.GIDRF && p.OID == nfc.OIDRFDeactivate:
			rsp(0x00)
			f.ntf(nfc.GIDRF, nfc.OIDRFDeactivate, p.Payload[0], 0x00)
		default:
			rsp(0x00)
		}
	}
}

// sent are the payloads of what the host sent of this kind, in hex.
func (f *nciFake) sent(mt, gid, oid byte) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, p := range f.got {
		if p.MT == mt && (mt == nfc.MTData || p.GID == gid && p.OID == oid) {
			out = append(out, strings.ToUpper(hex.EncodeToString(p.Payload)))
		}
	}
	return out
}

func (f *nciFake) discovers() []string { return f.sent(nfc.MTCmd, nfc.GIDRF, nfc.OIDRFDiscover) }

// waitFor waits until ok holds of what the host sent.
func (f *nciFake) waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%s: discovered %v, deactivated %v", what, f.discovers(), f.sent(nfc.MTCmd, nfc.GIDRF, nfc.OIDRFDeactivate))
		}
	}
}

// till is a payment terminal's tap: its field, the phone activated as
// ISO-DEP on NFC-A, the SELECT of the pay sample's AID, which the app
// answers through nfcd and the controller, the field gone.
func (f *nciFake) till(t *testing.T) {
	t.Helper()
	answered := len(f.sent(nfc.MTData, 0, 0))
	aid, _ := hex.DecodeString(payAID)
	f.ntf(nfc.GIDRF, nfc.OIDRFFieldInfo, 0x01)
	f.ntf(nfc.GIDRF, nfc.OIDRFIntfActivated, 0x01, nfc.IntfISODep, nfc.ProtoISODep, nfc.ListenA, 0xFF, 0xFF, 0, nfc.ListenA, 0, 0, 0)
	f.send(nfc.Packet{MT: nfc.MTData, Payload: nfc.Select(aid)})
	f.waitFor(t, "the till's SELECT answered", func() bool {
		d := f.sent(nfc.MTData, 0, 0)
		return len(d) > answered && d[len(d)-1] == "9000"
	})
	f.ntf(nfc.GIDRF, nfc.OIDRFDeactivate, nfc.DeactDiscovery, 0x02)
	f.ntf(nfc.GIDRF, nfc.OIDRFFieldInfo, 0x00)
}

// nciPollListen: one discovery polling NFC-A and NFC-B and listening on
// both, as the pay sample's cards (HCE) answer.
const nciPollListen = "040001010180018101"

// On the reference phones' NCI controller nfcd looks for tags while the
// phone is in use without stopping card emulation: every discovery then
// polls NFC-A and NFC-B and listens, none polls alone, and nfcd's Reads
// (several here, with no tag) start none anew; a till reaches the payment
// card while it looks, before a tag and after; an NTAG held to the phone
// is told with its link, and the controller goes back to the discovery
// (RF_DEACTIVATE to discovery, 03). Locked, the phone listens alone again.
func TestTagsOverNCI(t *testing.T) {
	gone, repoll := tagGone, tagRepoll
	tagGone, tagRepoll = 200*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { tagGone, tagRepoll = gone, repoll })
	f, n := newNCIFake(t)
	w := newWorldOn(t, t.TempDir(), nfc.NewSim(), n)
	t.Cleanup(func() {
		w.policy(true, false)
		w.e.tagsIdle()
	})
	w.policy(false, true, walletCards...)
	f.waitFor(t, "looking for tags in the discovery that listens", func() bool { return slices.Contains(f.discovers(), nciPollListen) })
	from := slices.Index(f.discovers(), nciPollListen)
	time.Sleep(3 * tagGone)
	f.till(t)

	uid := []byte{0x04, 0xA1, 0xB2, 0xC3, 0xD4, 0xE5, 0xF6}
	f.mu.Lock()
	f.tag = nfc.NewType2Tag(uid, nfc.EncodeNDEF([]nfc.Record{nfc.URIRecord("https://kario.example/demo")}))
	f.mu.Unlock()
	tech := append(append([]byte{0x44, 0x00, byte(len(uid))}, uid...), 0x01, 0x00)
	act := append([]byte{0x01, nfc.IntfFrame, nfc.ProtoT2T, nfc.PollA, 0xFF, 1, byte(len(tech))}, tech...)
	f.ntf(nfc.GIDRF, nfc.OIDRFIntfActivated, append(act, nfc.PollA, 0, 0, 0)...)
	if got := w.waitTags(t, 1)[0].Tag; got == nil || got.UID != "04A1B2C3D4E5F6" || len(got.NDEF) != 1 ||
		got.NDEF[0].URI != "https://kario.example/demo" {
		t.Fatalf("the NTAG told: %+v", got)
	}
	f.mu.Lock()
	f.tag = nil
	f.mu.Unlock()
	if !slices.Contains(f.sent(nfc.MTCmd, nfc.GIDRF, nfc.OIDRFDeactivate), "03") {
		t.Fatalf("after the tag the controller was not sent back to the discovery: deactivated %v", f.sent(nfc.MTCmd, nfc.GIDRF, nfc.OIDRFDeactivate))
	}
	f.till(t)
	if got := f.discovers()[from:]; slices.ContainsFunc(got, func(d string) bool { return d != nciPollListen }) {
		t.Fatalf("while in use, discovered %v; want each to poll and listen", got)
	}

	w.policy(true, true, walletCards...)
	f.waitFor(t, "locked, listening alone", func() bool {
		d := f.discovers()
		return d[len(d)-1] == "0280018101"
	})
	w.e.tagsIdle()
	if got := f.discovers(); got[len(got)-1] != "0280018101" || slices.Contains(got, "0200010101") {
		t.Fatalf("discovered %v; want to listen alone once locked, and never to poll alone", got)
	}
	results := func() []svc.NFCEvent {
		w.mu.Lock()
		defer w.mu.Unlock()
		return slices.Clone(w.results)
	}
	f.waitFor(t, "both tills judged", func() bool { return len(results()) >= 2 })
	for _, r := range results() {
		if !r.OK || r.Card != "com.example.pay/pay" {
			t.Fatalf("a till: %+v", r)
		}
	}
}
