package nfcd

import (
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// tagWorld is a world that looks for tags quickly, stopped at the end.
func tagWorld(t *testing.T) *world {
	gone, repoll := tagGone, tagRepoll
	tagGone, tagRepoll = 200*time.Millisecond, 20*time.Millisecond
	w := newWorld(t, t.TempDir())
	t.Cleanup(func() {
		w.must(svc.NFCSimTags, map[string]any{"on": false})
		w.e.tagsIdle()
		tagGone, tagRepoll = gone, repoll
	})
	return w
}

func (w *world) toldTags() []svc.NFCEvent {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]svc.NFCEvent(nil), w.tags...)
}

// waitTags waits for n tags told, and that no more come for a while.
func (w *world) waitTags(t *testing.T, n int) []svc.NFCEvent {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); len(w.toldTags()) < n && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(3 * tagGone)
	got := w.toldTags()
	if len(got) != n {
		t.Fatalf("%d tags told, want %d: %+v", len(got), n, got)
	}
	return got
}

// A tag held to the phone in use is told once with its link and text,
// again only after it was taken away.
func TestTagsTold(t *testing.T) {
	w := tagWorld(t)
	w.must(svc.NFCSimTags, map[string]any{"on": true})
	w.policy(false, true)
	w.must(svc.NFCSimCard, map[string]any{"uid": "04A1B2C3D4E5F6", "uri": "https://kario.example/demo", "text": "Kario"})
	got := w.waitTags(t, 1)[0].Tag
	if got == nil || got.UID != "04A1B2C3D4E5F6" || got.SAK != "00" || got.ATQA != "4400" || len(got.NDEF) != 2 ||
		got.NDEF[0] != (ui.NFCRecord{Kind: ui.NFCRecordURI, URI: "https://kario.example/demo"}) ||
		got.NDEF[1] != (ui.NFCRecord{Kind: ui.NFCRecordText, Text: "Kario", Lang: "en"}) {
		t.Fatalf("%+v", got)
	}
	w.must(svc.NFCSimCard, map[string]any{})
	time.Sleep(2 * tagGone)
	w.must(svc.NFCSimCard, map[string]any{"uid": "04A1B2C3D4E5F6", "uri": "https://kario.example/demo"})
	w.waitTags(t, 2)
	// Another tag put on in place of the first is a new one.
	w.must(svc.NFCSimCard, map[string]any{"uid": "04010203040506", "text": "second", "cpu": true})
	if got := w.waitTags(t, 3)[2].Tag; !got.ISODep || len(got.NDEF) != 1 || got.NDEF[0].Text != "second" {
		t.Fatalf("a Type 4 tag: %+v", got)
	}
	// A phone's card emulation answers with a new random UID at each poll.
	w.must(svc.NFCSimTags, map[string]any{"on": false})
	w.must(svc.NFCSimCard, map[string]any{})
	w.waitTags(t, 3)
	w.must(svc.NFCSimTags, map[string]any{"on": true})
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
				w.sim.Hold(&nfc.Tag{UID: nfc.RandomUID(), SAK: 0x20, ISODep: true})
			}
		}
	}()
	w.waitTags(t, 4)
}

// Tags are looked for only while the phone is in use, NFC on, and no
// reader session has the controller; and only on a controller that
// says so.
func TestTagsOnlyInUse(t *testing.T) {
	w := tagWorld(t)
	w.must(svc.NFCSimCard, map[string]any{"uid": "04A1B2C3D4E5F6", "uri": "https://kario.example"})
	w.policy(false, true)
	w.waitTags(t, 0)
	w.policy(true, true)
	w.must(svc.NFCSimTags, map[string]any{"on": true})
	for _, step := range []struct {
		name string
		do   func()
	}{
		{"locked", func() {}},
		{"screen off", func() { w.policy(false, false) }},
		{"NFC off", func() { w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetEnabled, On: false}); w.policy(false, true) }},
	} {
		step.do()
		w.must(svc.NFCSimCard, map[string]any{})
		time.Sleep(2 * tagGone)
		w.must(svc.NFCSimCard, map[string]any{"uid": "04A1B2C3D4E5F6", "uri": "https://kario.example"})
		if got := w.waitTags(t, 0); len(got) != 0 {
			t.Fatalf("%s: %+v", step.name, got)
		}
	}
	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetEnabled, On: true})
	w.waitTags(t, 1)

	w.must(svc.NFCSimCard, map[string]any{})
	id := w.must(svc.NFCReaderOpen, svc.NFCReaderArgs{App: wallet}).(map[string]string)["session"]
	time.Sleep(2 * tagGone)
	w.must(svc.NFCSimCard, map[string]any{"uid": "04A1B2C3D4E5F6", "uri": "https://kario.example"})
	tag := w.must(svc.NFCReaderWait, svc.NFCReaderArgs{Session: id, App: wallet, Seconds: 1}).(ui.NFCTag)
	if len(tag.NDEF) != 1 || tag.NDEF[0].URI != "https://kario.example" {
		t.Fatalf("the app's read: %+v", tag)
	}
	w.waitEnded(t, 1)
	// The session over, the tag still on the phone is told.
	w.waitTags(t, 2)
}

// A tag held to a locked phone (a merchant's, to pay) is not read; once
// the phone is unlocked with the tag still on it, it is told.
func TestTagHeldWhileLockedToldOnUnlock(t *testing.T) {
	w := tagWorld(t)
	w.must(svc.NFCSimTags, map[string]any{"on": true})
	w.policy(true, true)
	w.must(svc.NFCSimCard, map[string]any{"uid": "04C0FFEE000001", "uri": "examplepay:pay?code=PAY|M10086|Cafe|1500"})
	w.waitTags(t, 0)
	w.policy(false, true)
	if got := w.waitTags(t, 1)[0].Tag; got == nil || got.UID != "04C0FFEE000001" || len(got.NDEF) != 1 ||
		got.NDEF[0].URI != "examplepay:pay?code=PAY|M10086|Cafe|1500" {
		t.Fatalf("%+v", got)
	}
}

func TestReadOnlyState(t *testing.T) {
	b := &readOnly{Sim: nfc.NewSim()}
	w := newWorldOn(t, t.TempDir(), b.Sim, b)
	if st := w.must(svc.NFCState, nil).(svc.NFCStateRes); !st.ReadOnly || st.Simulated {
		t.Fatalf("%+v", st)
	}
}

// readOnly is a controller like the kernel's NFC subsystem's.
type readOnly struct{ *nfc.Sim }

func (r *readOnly) Info() nfc.Info { return nfc.Info{Name: "kernel", ReadOnly: true, Tags: true} }

func TestNDEFRecords(t *testing.T) {
	poster := nfc.Record{TNF: nfc.TNFWellKnown, Type: []byte("Sp"),
		Payload: nfc.EncodeNDEF([]nfc.Record{nfc.URIRecord("https://kario.example"), nfc.TextRecord("en", "Kario")})}
	msg := nfc.EncodeNDEF([]nfc.Record{
		poster,
		{TNF: nfc.TNFMedia, Type: []byte("text/plain"), Payload: []byte("plain")},
		{TNF: nfc.TNFMedia, Type: []byte("application/vnd.wfa.wsc"), Payload: []byte{1, 2}},
		{TNF: nfc.TNFExternal, Type: []byte("android.com:pkg"), Payload: []byte("com.example")},
		nfc.TextRecord("zh", strings.Repeat("\u4e2d", ui.NFCTextMax)),
	})
	got := ndefRecords(msg)
	want := []ui.NFCRecord{
		{Kind: ui.NFCRecordURI, URI: "https://kario.example", Text: "Kario"},
		{Kind: ui.NFCRecordMIME, Type: "text/plain", Text: "plain"},
		{Kind: ui.NFCRecordMIME, Type: "application/vnd.wfa.wsc"},
		{Kind: ui.NFCRecordOther, Type: "android.com:pkg"},
	}
	if len(got) != 5 {
		t.Fatalf("%d records", len(got))
	}
	for i, r := range want {
		if got[i] != r {
			t.Errorf("record %d: %+v, want %+v", i, got[i], r)
		}
	}
	if long := got[4].Text; len(long) > ui.NFCTextMax || len(long) < ui.NFCTextMax-3 || !strings.HasPrefix(long, "\u4e2d") ||
		strings.ContainsRune(long, '\uFFFD') {
		t.Errorf("a long text cut to %d bytes", len(long))
	}
	var many []nfc.Record
	for range ui.NFCRecordsMax + 5 {
		many = append(many, nfc.TextRecord("en", "x"))
	}
	if got := ndefRecords(nfc.EncodeNDEF(many)); len(got) != ui.NFCRecordsMax {
		t.Errorf("%d records given", len(got))
	}
	if got := ndefRecords([]byte{0xD1}); got != nil {
		t.Errorf("a broken message: %+v", got)
	}
}

// The board's probe (phone-nfcd --probe-tag): the tag's kind and its
// records, quoted (a tag's escape sequence does not reach the console),
// its UID left out of what may go into evidence; a tag without NDEF; no
// tag held.
func TestProbeTag(t *testing.T) {
	uid := []byte{0x04, 0xA1, 0xB2, 0xC3, 0xD4, 0xE5, 0xF6}
	ntag := &nfc.Tag{UID: uid, ATQA: [2]byte{0x44, 0x00}}
	sim := nfc.NewSim()
	sim.HoldApplet(ntag, nfc.NewType2Tag(uid, nfc.EncodeNDEF([]nfc.Record{
		nfc.URIRecord("https://kario.example/poster"), nfc.TextRecord("en", "Room 3\x1b[2J")})))
	var out strings.Builder
	if err := probeTag(sim, time.Second, &out); err != nil {
		t.Fatal(err)
	}
	if want := "tag ATQA 4400 SAK 00 ISO-DEP false, a 7-byte UID\nuri \"https://kario.example/poster\"\ntext \"en\" \"Room 3\\x1b[2J\"\n"; out.String() != want {
		t.Fatalf("printed %q, want %q", out.String(), want)
	}
	sim.HoldApplet(ntag, nfc.NewType2Tag(uid, nil))
	out.Reset()
	if err := probeTag(sim, time.Second, &out); err != nil || !strings.HasSuffix(out.String(), "\nno NDEF message\n") {
		t.Fatalf("a blank tag: %q, %v", out.String(), err)
	}
	sim.Hold(nil)
	if err := probeTag(sim, 50*time.Millisecond, &out); err == nil {
		t.Fatal("no tag, and the probe passed")
	}
}
