package smsd

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/mms"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

const telFuzzEnd = "fuzz-end"

// FuzzTelEvents is what telephonyd, or what took its place, writes on the
// connection smsd subscribed with: one line per event (sms, cb, status) or
// answer (the pending list, the status), any fields. However they come,
// smsd's store stays whole: every message is found by its id, and the store
// opened again holds exactly what smsd held.
func FuzzTelEvents(f *testing.F) {
	line := func(v any) string { return string(mustJSON(v)) + "\n" }
	push := hex.EncodeToString(mms.NotificationPush("tx-1", "13900000001", "Trip", "http://127.0.0.1:1/mms/1", 4000, 3600))
	class0 := 0
	f.Add(line(map[string]any{"event": "sms", "key": "k1", "sms": telSMS{SMS: ui.SMS{ID: "s1", Peer: "10010", Dir: "in", Text: "balance 12.30", At: 1700000000}}}) +
		line(map[string]any{"event": "sms", "key": "s1@sent", "sms": ui.SMS{ID: "s1", Peer: "10010", Dir: "out", Text: "balance?", State: ui.SMSSent}}) +
		line(map[string]any{"event": "status", "status": telStatus{Own: "+8613800000000", Backend: "mm", Operator: "46001", SimMCC: "460", SimMNC: "01"}}))
	f.Add(line(map[string]any{"event": "sms", "key": "k2", "sms": telSMS{SMS: ui.SMS{ID: "w1", Peer: "10658", Dir: "in"}, Data: push}}) +
		line(map[string]any{"event": "sms", "key": "k3", "sms": telSMS{SMS: ui.SMS{ID: "d1", Peer: "10658", Dir: "in"},
			Data: hex.EncodeToString(mms.DeliveryPush("m-1", "13900000001", mms.StatusRetrieved, 1))}}) +
		line(map[string]any{"event": "sms", "key": "k4", "sms": telSMS{SMS: ui.SMS{ID: "f1", Peer: "10086", Dir: "in", Text: "flash"}, Class: &class0}}))
	f.Add(line(map[string]any{"event": "cb", "key": "b1", "cb": telCB{ID: "b1", Channel: 4371, Serial: 1, Text: "Flood", At: 1,
		WAC: hex.EncodeToString(ui.EncodeWAC([]ui.AlertArea{{Points: []ui.GeoPoint{{Lat: 31.2, Lon: 121.5}}, RadiusM: 2000}}, 0))}}) +
		line(map[string]any{"event": "cb", "key": "b2", "cb": telCB{ID: "b2", Channel: 4370, Serial: 1, Text: "Flood", At: 2}}))
	f.Add(line(map[string]any{"id": pendingReq, "ok": true, "result": []map[string]any{
		{"event": "sms", "key": "p1", "sms": ui.SMS{ID: "s2", Peer: "+86 138 0000 0001", Dir: "in", Text: "later", At: 1700000100}},
		{"event": "cb", "key": "p2", "cb": telCB{ID: "b3", Channel: 919, Serial: 7, Text: "test"}}}}) +
		line(map[string]any{"id": statusReq, "ok": true, "result": telStatus{Own: "10010"}}))
	f.Add(`{"event":"sms","key":"k1","sms":{"id":"","peer":"","dir":"in","text":"","at":-1}}` + "\n" +
		`{"event":"sms","key":"k1","sms":{"id":"x","peer":"10010","dir":"in","data":"zz"}}` + "\n" +
		`{"event":"sms","key":"k5","sms":{"id":"x","peer":"10010","dir":"in","class":0,"at":9223372036854775807}}` + "\n" +
		`{"event":"sms","key":"k6","sms":{"id":"x","dir":"sideways","state":"sent"}}` + "\n" +
		`{"event":"cb","key":"k7","cb":{"id":"","channel":-1,"serial":-1,"wac":"0"}}` + "\n" +
		`{"event":"status","status":null}` + "\n" +
		`{"id":2,"ok":true,"result":{"not":"a list"}}` + "\n" +
		`{"id":"2"}` + "\n")
	f.Fuzz(func(t *testing.T, data string) {
		if len(data) > 1<<16 {
			return
		}
		out := log.Writer()
		log.SetOutput(io.Discard)
		defer log.SetOutput(out)
		dir := t.TempDir()
		sock := filepath.Join(dir, "tel.sock")
		tel := newFakeTel(t, sock)
		defer tel.close()
		st, err := openStore(filepath.Join(dir, "smsd"))
		if err != nil {
			t.Fatal(err)
		}
		r := &runningSMSD{stop: make(chan struct{}), done: make(chan struct{})}
		r.s = newService(st, func(svc.SMSEvent) {})
		r.s.tel.stop = r.stop
		go func() {
			defer close(r.done)
			r.s.tel.run(sock)
		}()
		for until := time.Now().Add(3 * time.Second); !tel.subscribed(); time.Sleep(time.Millisecond) {
			if time.Now().After(until) {
				t.Fatal("smsd did not subscribe")
			}
		}
		for _, l := range bytes.Split([]byte(data), []byte("\n")) {
			if json.Valid(l) {
				tel.write(json.RawMessage(l))
			}
		}
		// A line smsd cannot read ends its session: the end goes again
		// until the next one has it.
		end := mustJSON(map[string]any{"event": "status", "status": telStatus{Own: telFuzzEnd}})
		var again time.Time
		for until := time.Now().Add(10 * time.Second); r.s.tel.statusNow().Own != telFuzzEnd; time.Sleep(time.Millisecond) {
			if time.Now().After(until) {
				t.Fatal("smsd did not take the events")
			}
			if time.Now().After(again) {
				tel.write(end)
				again = time.Now().Add(100 * time.Millisecond)
			}
		}
		r.halt()
		held := storeView(t, r.s.st)
		reopened, err := openStore(filepath.Join(dir, "smsd"))
		if err != nil {
			t.Fatalf("the store does not open again: %v", err)
		}
		defer reopened.close()
		if got := storeView(t, reopened); got != held {
			t.Fatalf("the store opened again holds\n%s\nsmsd held\n%s", got, held)
		}
	})
}

func (f *fakeTel) subscribed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.subs) > 0
}

// write sends one line to the subscribed connections, without keeping it
// as pending.
func (f *fakeTel) write(line json.RawMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.subs {
		_ = c.Send(line)
	}
}

// storeView: what a store holds that it keeps (the messages, alerts and
// downloads), after checking every message is the one its id finds.
func storeView(t *testing.T, s *store) string {
	t.Helper()
	if len(s.byID) != len(s.msgs) {
		t.Fatalf("%d messages, %d ids", len(s.msgs), len(s.byID))
	}
	for _, m := range s.msgs {
		if s.byID[m.ID] != m {
			t.Fatalf("message %q is not the one its id finds", m.ID)
		}
	}
	b, err := json.MarshalIndent(struct {
		Msgs   []*ui.SMS
		Alerts []ui.SMSAlert
		Jobs   map[string]*mmsJob
		Notify []string
	}{s.msgs, s.alerts, s.jobs, s.notify}, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
