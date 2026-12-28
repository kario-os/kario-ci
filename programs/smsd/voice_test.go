package smsd

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/mms"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// amrFile is an AMR-NB file of n frames at 12.2 kbit/s (20 ms each).
func amrFile(n int) []byte {
	frame := append([]byte{0x3c}, make([]byte, 31)...)
	return append([]byte(mms.AMRMagic), bytes.Repeat(frame, n)...)
}

// A voice note goes out as an audio/amr part, as it is, its slide as long
// as it is; sound in another format, or more than a message holds, does
// not go. Before 2026-12-21 smsd took every part for a picture.
func TestMMSSendVoiceNote(t *testing.T) {
	e := newMMSEnv(t)
	s := e.s
	got := make(chan string, 1)
	e.mmsc.OnSend = func(_ *mms.PDU, id string) { got <- id }
	voice := amrFile(400)
	out, err := s.send(svc.SMSSendReq{To: "13900000001", Text: "Listen", Parts: []svc.SMSPartIn{{Type: mms.TypeAMR, Data: voice, Media: "media:v1"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Parts) != 1 || out.Parts[0].Type != mms.TypeAMR || out.Parts[0].Name != "voice1.amr" || out.Parts[0].Size != int64(len(voice)) || out.Parts[0].Media != "media:v1" {
		t.Fatalf("send: %+v", out)
	}
	<-got
	waitFor(t, "sent", func() bool { m, _ := s.message(out.ID); return m.State == ui.SMSSent })
	req := e.mmsc.Sent()[0]
	ordered := mms.Order(req)
	if len(ordered) != 2 || ordered[0].ContentType != mms.TypeAMR || ordered[0].Name != "voice1.amr" || !bytes.Equal(ordered[0].Data, voice) || ordered[1].Text() != "Listen" {
		var got []string
		for _, p := range ordered {
			got = append(got, p.ContentType+" "+p.Name)
		}
		t.Fatalf("parts %q", got)
	}
	if smil := string(req.Parts[0].Data); !strings.Contains(smil, `<audio src="voice1.amr"/>`) || !strings.Contains(smil, `dur="8000ms"`) {
		t.Fatalf("presentation %s", smil)
	}

	// Without a type, the file's magic says it is one.
	untyped, err := s.send(svc.SMSSendReq{To: "13900000001", Parts: []svc.SMSPartIn{{Data: amrFile(5)}}})
	if err != nil || untyped.Parts[0].Type != mms.TypeAMR {
		t.Fatalf("an untyped AMR file: %+v %v", untyped, err)
	}
	<-got
	waitFor(t, "sent", func() bool { m, _ := s.message(untyped.ID); return m.State == ui.SMSSent })
	for _, c := range []struct {
		name string
		part svc.SMSPartIn
		why  string
	}{
		{"MP3", svc.SMSPartIn{Type: "audio/mpeg", Data: []byte("ID3\x04\x00\x00\x00\x00\x00\x00")}, "AMR-NB"},
		{"an AMR file cut short", svc.SMSPartIn{Type: mms.TypeAMR, Data: amrFile(3)[:50]}, "AMR-NB"},
		{"AMR-WB", svc.SMSPartIn{Type: "audio/amr-wb", Data: append([]byte("#!AMR-WB\n"), 0x44)}, "AMR-NB"},
		{"over three minutes", svc.SMSPartIn{Type: mms.TypeAMR, Data: amrFile(int(maxSendBytes / 32))}, "too long"},
	} {
		if _, err := s.send(svc.SMSSendReq{To: "13900000001", Parts: []svc.SMSPartIn{c.part}}); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// A voice note received is kept as the message's part: audio/amr, its
// bytes as they came.
func TestMMSReceiveVoiceNote(t *testing.T) {
	e := newMMSEnv(t)
	s := e.s
	voice := amrFile(150)
	parts := []mms.Part{
		{ContentType: mms.TypeAMR, Name: "voice.amr", ContentID: "v", Location: "voice.amr", Data: voice},
		{ContentType: mms.TypeText, Charset: "utf-8", ContentID: "t", Location: "text.txt", Data: []byte("Hear this")},
	}
	parts = append([]mms.Part{{ContentType: mms.TypeSMIL, ContentID: "smil", Location: "smil.xml", Data: mms.SMIL(parts)}}, parts...)
	loc, err := e.mmsc.Offer(e.srv.URL, mms.RetrieveConfOf("+8613800138000", []string{"+8613900139000"}, "", 1700000000, parts, mms.TypeSMIL))
	if err != nil {
		t.Fatal(err)
	}
	push := telSMS{SMS: ui.SMS{ID: "v1", Peer: "1065800001", Dir: "in", At: time.Now().Unix()},
		Data: hex.EncodeToString(mms.NotificationPush("tx-v1", "+8613800138000", "", loc, 4000, 3600))}
	if _, err := s.receivedTel(push, "k1"); err != nil {
		t.Fatal(err)
	}
	s.mmsRun()
	m := s.st.byID["v1"]
	if m.MMS != "" || m.Text != "Hear this" || len(m.Parts) != 1 || m.Parts[0].Type != mms.TypeAMR || m.Parts[0].Name != "voice.amr" || !m.Parts[0].Local {
		t.Fatalf("downloaded: %+v", m)
	}
	res, err := s.part(svc.SMSPartArgs{ID: "v1", Index: 0})
	if err != nil || res.Type != mms.TypeAMR || !bytes.Equal(res.Data, voice) {
		t.Fatalf("part: %+v %v", res.Type, err)
	}
}
