package shell

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/hal"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
	"golang.org/x/sys/unix"
)

// svcFuzzServices are the services whose answers and lines an input
// writes. telephonyd's stand-in answers every call with an error, as
// FuzzAppMsg's do: its status moves the region, and with it the language
// of the whole test process.
var svcFuzzServices = []string{svc.Mediad, svc.Audiod, svc.Keystored, svc.Imed, svc.Pushd, svc.Smsd, svc.Nfcd, svc.Displayd}

// svcFuzzSubscribed are those the Shell subscribes to: a line of theirs
// waits for the Shell's subscription.
var svcFuzzSubscribed = map[string]bool{svc.Audiod: true, svc.Pushd: true, svc.Smsd: true, svc.Nfcd: true, svc.Displayd: true}

// svcFuzzKeys are what the bytes of a key line press.
var svcFuzzKeys = []Key{Runes("n"), Runes("i"), Runes("h"), Runes("a"), Runes("1"), Runes(" "), Named(KeyEnter), Named(KeyEsc),
	Named(KeyBackspace), Named(KeyUp), Named(KeyDown), Named(KeyLeft), Named(KeyRight), Named(KeyTab), Named(KeyIME), Named(KeySym)}

// What a line stands for: a line a service writes on every connection it
// has (its subscription among them), its answer to the next call of a
// method (or of any), an app's message (FuzzAppMsg's line), keys. The
// event and the answer must stay 0 and 1 (svcFuzzPick).
const (
	svcFuzzEvent = iota
	svcFuzzAnswer
	svcFuzzAppMsg
	svcFuzzKey
)

// What a service's line or answer carries: nothing, a surface of
// svcFuzzW×svcFuzzH with its size sealed, the same unsealed, both.
const (
	svcFuzzNoFile = iota
	svcFuzzSealed
	svcFuzzUnsealed
	svcFuzzBoth
	svcFuzzFiles
)

const (
	svcFuzzLines   = 64
	svcFuzzInput   = 64 << 10
	svcFuzzKeysMax = 16
	svcFuzzW       = 64
	svcFuzzH       = 48
	// svcFuzzMemfd starts the names of the memfds the stand-ins hand
	// over (namedMemfds), each input's its own: what an earlier one left
	// open may be closed by its finalizer meanwhile.
	svcFuzzMemfd = "svcfuzz"
	// svcFuzzSubWait bounds the wait for the Shell's subscription before
	// a line; svcFuzzWrite, a write to a connection the Shell holds;
	// svcFuzzReadWait, the wait for the Shell to read what was written;
	// svcFuzzFDWait, how long a descriptor handed over may stay open
	// once every request is answered (one on its way to being closed).
	svcFuzzSubWait  = 2 * time.Second
	svcFuzzWrite    = 10 * time.Second
	svcFuzzReadWait = time.Second
	svcFuzzFDWait   = 2 * time.Second
	// What an input may allocate, the Shell started for it included.
	svcFuzzAlloc        = 256 << 20
	svcFuzzAllocPerLine = 16 << 20
)

// svcFuzzStep is a line of the input: its kind, the service it is of, what
// it carries, the method an answer is for ("" any) and the rest.
type svcFuzzStep struct {
	kind    int
	service string
	file    int
	method  string
	rest    []byte
}

func svcFuzzKinds() int { return 2*len(svcFuzzServices) + 2 }

// svcFuzzParse reads a line: its first byte picks the kind, the service
// and what it carries; an answer's rest is a method, a space and the
// answer, or the answer alone, for any method.
func svcFuzzParse(l []byte) svcFuzzStep {
	n := svcFuzzKinds()
	k, file, rest := int(l[0])%n, int(l[0])/n%svcFuzzFiles, l[1:]
	switch {
	case k == n-2:
		return svcFuzzStep{kind: svcFuzzAppMsg, rest: rest}
	case k == n-1:
		return svcFuzzStep{kind: svcFuzzKey, rest: rest}
	}
	st := svcFuzzStep{kind: k % 2, service: svcFuzzServices[k/2], file: file, rest: rest}
	if st.kind == svcFuzzAnswer {
		if m, answer, ok := bytes.Cut(rest, []byte(" ")); ok && svcFuzzMethod(m) {
			st.method, st.rest = string(m), answer
		}
	}
	return st
}

// svcFuzzMethod: m is spelt as the services' methods are.
func svcFuzzMethod(m []byte) bool {
	for _, b := range m {
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '.' || b == '_') {
			return false
		}
	}
	return len(m) > 0
}

// svcFuzzPick is a line of kind, of service, carrying file, with v as it
// is when a string, else its JSON.
func svcFuzzPick(kind int, service string, file int, v any) string {
	n := svcFuzzKinds()
	k := n - 2
	switch kind {
	case svcFuzzKey:
		k = n - 1
	case svcFuzzEvent, svcFuzzAnswer:
		k = 2*slices.Index(svcFuzzServices, service) + kind
	}
	i := k + file*n
	for i == '\n' || i == '\r' {
		i += n * svcFuzzFiles
	}
	return string(append([]byte{byte(i)}, svcFuzzText(v)...))
}

func svcFuzzText(v any) string {
	switch o := v.(type) {
	case nil:
		return ""
	case string:
		return o
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}

func svcEvent(service string, file int, v any) string {
	return svcFuzzPick(svcFuzzEvent, service, file, v)
}

func svcAnswer(service string, file int, method string, v any) string {
	text := svcFuzzText(v)
	if method != "" {
		text = method + " " + text
	}
	return svcFuzzPick(svcFuzzAnswer, service, file, text)
}

func svcApp(msg string) string { return svcFuzzPick(svcFuzzAppMsg, "", 0, msg) }

func svcKeys(keys ...Key) string {
	b := []byte{}
	for _, k := range keys {
		b = append(b, byte(slices.IndexFunc(svcFuzzKeys, func(x Key) bool { return x.Name == k.Name && string(x.Runes) == string(k.Runes) })))
	}
	return svcFuzzPick(svcFuzzKey, "", 0, string(b))
}

// svcFuzzRig is what every input shares: the apps (FuzzAppMsg's, and the
// system's Messages, whose name smsd's messages and alerts are shown in).
type svcFuzzRig struct {
	apps, bin string
	caps      []string
}

func newSvcFuzzRig(f *testing.F) *svcFuzzRig {
	if testing.Short() {
		f.Skip("the services' answers to the Shell are not fuzzed in -short mode")
	}
	if os.Geteuid() == 0 {
		f.Skip("as root the Shell drives the host's network, clock and radios")
	}
	f.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path=/nonexistent")
	for _, v := range []string{"PHONE_SIM_RADIOS", "PHONE_APP_SCOPES", "PHONE_WEBVIEW"} {
		f.Setenv(v, "")
	}
	f.Setenv("TMPDIR", f.TempDir())
	sysRoot := hal.SysRoot
	hal.SysRoot = f.TempDir()
	f.Cleanup(func() { hal.SysRoot = sysRoot })
	inputsEnded(f)
	r := &svcFuzzRig{apps: f.TempDir(), bin: f.TempDir(), caps: appFuzzCaps()}
	appFuzzManifest(f, r.apps)
	m, _ := json.Marshal(map[string]any{"id": appMessages, "name": "Messages", "exec": "./nonexistent",
		"permissions": []string{ui.PermSMS, ui.PermContacts, ui.PermNotify}})
	dir := filepath.Join(r.apps, appMessages)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), m, 0o644); err != nil {
		f.Fatal(err)
	}
	return r
}

// FuzzSvcMsg is what system services (perhaps taken over) send the Shell:
// their answers to its calls and the lines they write on the connections
// it holds to them, events on its subscriptions among them, some with
// descriptors, while an app asks for what makes the Shell call them and
// keys go to the Shell (the input method's). The Shell does not panic,
// answers each of the app's requests once and in its time, keeps its loop
// coming round, draws a frame, closes every descriptor a service handed
// over that it does not hand on, and allocates within a bound.
func FuzzSvcMsg(f *testing.F) {
	rig := newSvcFuzzRig(f)
	stream := audio.Stream{ID: "s1", App: appFuzzID, Name: "Song", Category: audio.Media, State: ui.PlayPlaying}
	appFuzzSeed(f, svcAnswer(svc.Audiod, 0, svc.AudioOutputs, map[string]any{"volume": 0.5, "noisy": ""}),
		svcEvent(svc.Audiod, svcFuzzSealed, map[string]any{"event": svc.AudioEventStream, "stream": stream}),
		svcEvent(svc.Audiod, 0, map[string]any{"event": svc.AudioEventOutputs, "outputs": map[string]any{"volume": 0.3, "noisy": "bt"}}),
		svcAnswer(svc.Audiod, 0, svc.AudioState, map[string]any{"streams": []audio.Stream{stream}}),
		svcApp(appFuzzReq(1, ui.CapAudioState, nil)),
		svcAnswer(svc.Audiod, svcFuzzBoth, svc.AudioOpen, audio.Stream{ID: "s2", App: appFuzzID, Category: audio.Media, State: ui.PlayPlaying}),
		svcApp(appFuzzReq(2, ui.CapAudioStream, ui.AudioOpenArgs{Name: "tone"})),
		svcEvent(svc.Audiod, 0, map[string]any{"event": svc.AudioEventStream, "stream": audio.Stream{ID: "s2", App: appFuzzID, State: ui.PlayEnded}}))
	png, err := encodePNG(image.NewRGBA(image.Rect(0, 0, 4, 4)))
	if err != nil {
		f.Fatal(err)
	}
	appFuzzSeed(f, svcAnswer(svc.Smsd, 0, svc.SMSUnnotified, svc.SMSUnnotifiedRes{
		Messages: []ui.SMS{{ID: "m1", Peer: "10086", Dir: "in", Text: "Your code is 123456", At: 1700000000, Thread: "t1", Code: "123456"}},
		Alerts:   []ui.SMSAlert{{ID: "a1", Level: "extreme", Channel: 4370, Text: "Test alert", At: 1700000000}}, Held: 1}),
		svcEvent(svc.Smsd, svcFuzzUnsealed, svc.SMSEvent{Event: svc.SMSEventMessage, New: true, SMS: &ui.SMS{ID: "m2", Peer: "+8613800000000",
			Dir: "in", Text: "pic", At: 1700000001, Thread: "t2", Kind: ui.SMSKindMMS,
			Parts: []ui.SMSPart{{Type: "image/png", Name: "a.png", Local: true}, {Type: "text/plain", Text: "hi"}}}}),
		svcAnswer(svc.Smsd, svcFuzzSealed, svc.SMSPart, svc.SMSPartRes{Type: "image/png", Data: png}),
		svcEvent(svc.Smsd, 0, svc.SMSEvent{Event: svc.SMSEventFlash, SMS: &ui.SMS{ID: "f1", Peer: "10086", Dir: "in", Text: "Flash!"}}),
		svcEvent(svc.Smsd, 0, svc.SMSEvent{Event: svc.SMSEventAlert, Alert: &ui.SMSAlert{ID: "a2", Level: "presidential", Text: "Alert",
			Area: []ui.AlertArea{{Points: []ui.GeoPoint{{Lat: 39.9, Lon: 116.4}}, RadiusM: 1000}}}}),
		svcEvent(svc.Smsd, 0, svc.SMSEvent{Event: svc.SMSEventHeld}), svcEvent(svc.Smsd, 0, svc.SMSEvent{Event: svc.SMSEventChanged}),
		svcEvent(svc.Smsd, 0, svc.SMSEvent{Event: svc.SMSEventMessage, SMS: &ui.SMS{ID: "m3", Peer: "10086", Dir: "out", State: ui.SMSFailed,
			Text: "x", Thread: "t1"}}))
	appFuzzSeed(f, svcAnswer(svc.Pushd, 0, svc.PushPending, []push.Message{{ID: "p1", App: appFuzzID, Title: "Hi", Body: "there", Data: "d", Sent: 1}}),
		svcEvent(svc.Pushd, svcFuzzSealed, map[string]any{"event": svc.PushEvent, "msg": push.Message{ID: "p2", App: appFuzzID, Kind: "voip", Data: "call"}}),
		svcEvent(svc.Pushd, 0, map[string]any{"event": svc.PushEvent, "msg": push.Message{ID: "p3", App: "nobody", Title: "x"}}),
		svcEvent(svc.Pushd, 0, map[string]any{"event": svc.PushWindowEvent, "heartbeat_ms": 30000}),
		svcEvent(svc.Pushd, 0, map[string]any{"event": svc.PushEvent, "msg": push.Message{ID: "p4", App: appFuzzID, Priority: "normal",
			Data: "later", Collapse: "c"}}))
	appFuzzSeed(f, svcEvent(svc.Nfcd, 0, svc.NFCEvent{Event: svc.NFCEventField, On: true}),
		svcEvent(svc.Nfcd, svcFuzzBoth, svc.NFCEvent{Event: svc.NFCEventTag, Tag: &ui.NFCTag{UID: "04a1b2c3", ATQA: "0044", SAK: "00",
			NDEF: []ui.NFCRecord{{Kind: ui.NFCRecordURI, URI: "https://example.com/"}, {Kind: ui.NFCRecordText, Text: "hi", Lang: "en"}}}}),
		svcEvent(svc.Nfcd, 0, svc.NFCEvent{Event: svc.NFCEventAPDU, Session: "s1", App: appFuzzID, Card: "c1", AID: "A000000003", APDU: "00A40400"}),
		svcEvent(svc.Nfcd, 0, svc.NFCEvent{Event: svc.NFCEventResult, Session: "s1", OK: true, Name: "Gate"}),
		svcEvent(svc.Nfcd, 0, svc.NFCEvent{Event: svc.NFCEventDeactivated, Session: "s1", Reason: "field off"}),
		svcEvent(svc.Nfcd, 0, svc.NFCEvent{Event: svc.NFCEventReaderEnd, Session: "s1"}),
		svcEvent(svc.Nfcd, 0, svc.NFCEvent{Event: svc.NFCEventField}))
	appFuzzSeed(f, svcAnswer(svc.Displayd, 0, svc.DisplayState, svc.DisplayStatus{Seq: 3, Panel: "test", Rates: []int{60, 90}, Hz: 90, Want: 90, Reason: "touch"}),
		svcEvent(svc.Displayd, svcFuzzSealed, svc.DisplayEvent{Event: svc.DisplayEventRate, DisplayStatus: svc.DisplayStatus{Seq: 4, Rates: []int{60, 90}, Hz: 60, Want: 60}}),
		svcEvent(svc.Displayd, 0, `{"event":"rate","seq":2,"hz":120,"want":120}`),
		svcEvent(svc.Displayd, 0, `{"event":"rate","seq":18446744073709551615,"hz":-1,"want":2147483647,"rates":[0,-5]}`),
		svcAnswer(svc.Displayd, 0, svc.DisplayHint, svc.DisplayStatus{Seq: 9, Hz: 30, Want: 30, Rates: []int{30, 60}}),
		svcApp(appFuzzReq(1, ui.CapDisplayHint, ui.DisplayHintArgs{FPS: 30})))
	zh := ime.State{Keypad: ime.QWERTY, Mode: ime.Zh, Indicator: "\u4e2d"}
	composing := zh
	composing.Composing, composing.Active, composing.Preedit = true, true, "ni"
	composing.Rows = []ime.Row{{Items: []string{"\u4f60", "\u5c3c", "\u6ce5"}, Active: true, Numbered: true, More: true}}
	appFuzzSeed(f, svcApp(`{"t":"push","screen":{"id":"home","title":"Notes","body":[{"kind":"input","id":"q"}]}}`),
		svcAnswer(svc.Imed, 0, svc.IMEOpen, zh), svcAnswer(svc.Imed, 0, svc.IMEKey, imeKeyReply{Handled: true, State: composing}),
		svcAnswer(svc.Imed, svcFuzzSealed, svc.IMEKey, imeKeyReply{Handled: true, Text: "\u4f60", State: zh}),
		svcKeys(Runes("n"), Runes("i"), Runes("1")),
		svcAnswer(svc.Imed, 0, svc.IMEKey, `{"handled":true,"state":{"keypad":"weird","mode":"nope","active":true,"composing":true,"rows":[{"items":["a"],"sel":99}],"tapping":true}}`),
		svcKeys(Runes("n"), Named(KeyEnter)))
	appFuzzSeed(f, svcAnswer(svc.Keystored, 0, svc.KeySign, map[string]string{"sig": "AAAA", "alg": "ES256"}),
		svcApp(appFuzzReq(1, ui.CapKeySign, ui.SignArgs{Key: "k", Payload: "p"})),
		svcAnswer(svc.Keystored, svcFuzzSealed, svc.KeyAttest, map[string]any{"chain": []string{"x"}}),
		svcApp(appFuzzReq(2, ui.CapAttest, ui.AttestArgs{Nonce: "n"})),
		svcAnswer(svc.Mediad, 0, svc.MediaScanOpen, map[string]string{"scan_id": "q1", "stream": "scan-1"}),
		svcAnswer(svc.Mediad, svcFuzzUnsealed, svc.MediaScanWait, ui.ScanResult{Text: "https://example.com/"}),
		svcApp(appFuzzReq(3, ui.CapScanQR, nil)),
		svcAnswer(svc.Mediad, svcFuzzBoth, svc.MediaCallStart, ui.CallStartResult{CallID: "c1", Local: "l1", Remote: "r1"}),
		svcApp(appFuzzReq(4, ui.CapCallStart, ui.CallStartArgs{Peer: "bob"})),
		svcAnswer(svc.Mediad, 0, svc.MediaCameraOpen, map[string]string{"cam_id": "cam0", "stream": "cam-1"}),
		svcApp(appFuzzReq(5, ui.CapCameraCapture, nil)),
		svcEvent(svc.Mediad, svcFuzzSealed, `{"id":99,"ok":true,"result":{}}`), svcEvent(svc.Keystored, svcFuzzBoth, `{"event":"x"}`))
	appFuzzSeed(f, svcEvent(svc.Audiod, 0, "not json"), svcEvent(svc.Smsd, svcFuzzSealed, "{"),
		svcEvent(svc.Pushd, 0, `{"event":"push","msg":"x"}`), svcEvent(svc.Nfcd, 0, `{"event":7}`), svcEvent(svc.Displayd, svcFuzzBoth, `[]`),
		svcEvent(svc.Smsd, 0, `{"id":2,"ok":true,"result":{"messages":"x"}}`),
		svcEvent(svc.Pushd, 0, `{"id":2,"ok":true,"result":[{"id":"p9","app":"fuzz.app","title":"t"}]}`),
		svcAnswer(svc.Audiod, svcFuzzUnsealed, "", "null"), svcAnswer(svc.Smsd, 0, svc.SMSUnnotified, "the store is gone"),
		svcAnswer(svc.Imed, 0, "", `{"keypad":7}`), svcEvent(svc.Imed, svcFuzzUnsealed, "garbage"), svcEvent(svc.Mediad, 0, ""),
		svcEvent(svc.Displayd, 0, `{"event":"rate","seq":1,"hz":60,"want":60,"fds":3}`), "\x00", "\x05[1,2]", "\x10{}")
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > svcFuzzInput {
			return
		}
		fuzzInput(t)
		rig.input(t, data)
	})
}

// The Shell's subscriptions to the services' events keep no file a
// service sends along: each one stayed open in the Shell for good.
func TestEventFilesClosed(t *testing.T) {
	c := loopCore(t, t.TempDir())
	memfd := svcFuzzMemfdName()
	var stand []*svcFuzzStandIn
	for _, name := range []string{svc.Audiod, svc.Smsd, svc.Nfcd, svc.Pushd, svc.Displayd, svc.Telephonyd} {
		s := newSvcFuzzStandIn(t, c.cfg.RunDir, name, nil, memfd)
		t.Cleanup(s.hangUp)
		stand = append(stand, s)
	}
	for _, s := range stand {
		for deadline := time.Now().Add(5 * time.Second); !s.subscribed(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the Shell did not subscribe to %s", s.name)
			}
		}
		s.line([]byte(`{"event":"none"}`), svcFuzzBoth)
		s.line([]byte(`{"event":"none"}`), svcFuzzSealed)
	}
	for _, s := range stand {
		s.awaitRead(5 * time.Second)
	}
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		n := namedMemfds(t, memfd)
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d descriptors sent with events are open in the Shell", n)
		}
	}
}

var svcFuzzInputs atomic.Int64

// svcFuzzMemfdName is a name for the memfds of one input (or test).
func svcFuzzMemfdName() string { return fmt.Sprintf("%s%d", svcFuzzMemfd, svcFuzzInputs.Add(1)) }

// read splits an input into its steps, in order, and each service's
// answers; want and slow count the app's requests as FuzzAppMsg does.
func (rig *svcFuzzRig) read(data []byte) (steps []svcFuzzStep, answers map[string][]svcFuzzStep, want, slow map[int]int) {
	answers, want, slow = map[string][]svcFuzzStep{}, map[int]int{}, map[int]int{}
	req := 0
	for i, l := range bytes.Split(data, []byte("\n")) {
		if i == svcFuzzLines {
			break
		}
		if l = bytes.TrimSuffix(l, []byte("\r")); len(l) == 0 {
			continue
		}
		st := svcFuzzParse(l)
		switch st.kind {
		case svcFuzzAnswer:
			answers[st.service] = append(answers[st.service], st)
			continue
		case svcFuzzAppMsg:
			if len(st.rest) == 0 {
				continue
			}
			req++
			st.rest = appFuzzLine(rig.caps, req, st.rest)
			m, ok := appFuzzRead(st.rest)
			if ok && !appFuzzSafe(m) {
				continue
			}
			if ok && m.T == ui.MsgReq {
				if appFuzzSlow[m.Cap] {
					slow[m.Req]++
				} else {
					want[m.Req]++
				}
			}
		}
		steps = append(steps, st)
	}
	return steps, answers, want, slow
}

func (rig *svcFuzzRig) input(t *testing.T, data []byte) {
	steps, answers, want, slow := rig.read(data)
	run, err := os.MkdirTemp("", "svcfuzz-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	memfd := svcFuzzMemfdName()
	stand := map[string]*svcFuzzStandIn{}
	for _, name := range append(slices.Clone(svcFuzzServices), svc.Telephonyd) {
		stand[name] = newSvcFuzzStandIn(t, run, name, answers[name], memfd)
	}
	hangUp := func() {
		for _, s := range stand {
			s.hangUp()
		}
	}
	t.Cleanup(hangUp)
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	alloc0 := ms.TotalAlloc

	r := startAppFuzzRun(t, Config{W: 40, H: 24, AppsDir: rig.apps, AppBinDir: rig.bin, RunDir: run, StateDir: t.TempDir(),
		Log: discardLog{}, FreezeAfter: -1})
	toApp := make(chan []byte, len(steps))
	go func() {
		for l := range toApp {
			if _, err := r.app.Write(append(slices.Clip(l), '\n')); err != nil {
				return
			}
		}
	}()
	for _, st := range steps {
		switch st.kind {
		case svcFuzzAppMsg:
			toApp <- st.rest
		case svcFuzzKey:
			for _, b := range st.rest[:min(len(st.rest), svcFuzzKeysMax)] {
				k := svcFuzzKeys[int(b)%len(svcFuzzKeys)]
				r.on("a key", func() { r.c.Key(k) })
			}
		default:
			stand[st.service].line(st.rest, st.file)
		}
	}
	close(toApp)
	r.awaitAnswers(want, slow)
	dev, _ := DeviceByID("bar-t9")
	r.on("a frame", func() {
		r.c.Frame(dev)
		r.c.Render()
	})
	for _, s := range stand {
		s.awaitRead(svcFuzzReadWait)
	}
	for deadline := time.Now().Add(svcFuzzFDWait); ; time.Sleep(10 * time.Millisecond) {
		n := namedMemfds(t, memfd)
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d descriptors the services handed over are open in the Shell", n)
		}
	}
	r.end()
	hangUp()
	releaseShell(r.c)
	runtime.ReadMemStats(&ms)
	if d, limit := ms.TotalAlloc-alloc0, uint64(svcFuzzAlloc+svcFuzzAllocPerLine*len(steps)); d > limit {
		t.Fatalf("allocated %d MB for %d lines (limit %d MB)", d>>20, len(steps), limit>>20)
	}
}

// svcFuzzStandIn is a service's socket in an input's run directory: it
// answers each call with the input's next answer for the method, else
// its next for any method, else an error, and writes the input's lines on
// every connection it has.
type svcFuzzStandIn struct {
	t     *testing.T
	name  string
	memfd string // the name of the memfds it hands over
	ln    net.Listener
	wg    sync.WaitGroup

	mu      sync.Mutex
	conns   map[*svcFuzzConn]bool
	answers []svcFuzzStep
	closed  bool
}

type svcFuzzConn struct {
	nc  *net.UnixConn
	wmu sync.Mutex
	sub bool // under the stand-in's mu
}

func newSvcFuzzStandIn(t *testing.T, run, name string, answers []svcFuzzStep, memfd string) *svcFuzzStandIn {
	ln, err := net.Listen("unix", filepath.Join(run, svc.Sock(name)))
	if err != nil {
		t.Fatal(err)
	}
	s := &svcFuzzStandIn{t: t, name: name, memfd: memfd, ln: ln, conns: map[*svcFuzzConn]bool{}, answers: answers}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			c := &svcFuzzConn{nc: nc.(*net.UnixConn)}
			s.mu.Lock()
			if s.closed {
				s.mu.Unlock()
				nc.Close()
				return
			}
			s.conns[c] = true
			s.wg.Add(1)
			s.mu.Unlock()
			go s.serve(c)
		}
	}()
	return s
}

// serve answers what the Shell asks on c. Files the Shell sends (mediad
// gets a video to play) are not read, so the kernel closes them.
func (s *svcFuzzStandIn) serve(c *svcFuzzConn) {
	defer s.wg.Done()
	sc := bufio.NewScanner(c.nc)
	sc.Buffer(nil, wire.MaxLine+1)
	for sc.Scan() {
		var req wire.RPC
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			continue
		}
		if req.Method == wire.Subscribe {
			s.mu.Lock()
			c.sub = true
			s.mu.Unlock()
			s.write(c, fmt.Appendf(nil, `{"id":%d,"ok":true,"result":{"ok":true}}`, req.ID), svcFuzzNoFile)
			continue
		}
		line, file := s.answer(req)
		s.write(c, line, file)
	}
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
	c.nc.Close()
}

// answer is the line answering req and what it carries.
func (s *svcFuzzStandIn) answer(req wire.RPC) ([]byte, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pick := slices.IndexFunc(s.answers, func(a svcFuzzStep) bool { return a.method == req.Method })
	if pick < 0 {
		pick = slices.IndexFunc(s.answers, func(a svcFuzzStep) bool { return a.method == "" })
	}
	if pick < 0 {
		return fmt.Appendf(nil, `{"id":%d,"err":"fuzz: no %s"}`, req.ID, s.name), svcFuzzNoFile
	}
	a := s.answers[pick]
	s.answers = slices.Delete(s.answers, pick, pick+1)
	m := map[string]any{"id": req.ID}
	if json.Valid(a.rest) {
		m["ok"], m["result"] = true, json.RawMessage(a.rest)
	} else {
		m["err"] = firstNonEmpty(string(a.rest), "fuzz")
	}
	if n := len(svcFuzzSeals(a.file)); n > 0 {
		m["fds"] = n
	}
	line, _ := json.Marshal(m)
	return line, a.file
}

// line writes l on every connection, once the Shell holds its
// subscription to a service it subscribes to.
func (s *svcFuzzStandIn) line(l []byte, file int) {
	for deadline := time.Now().Add(svcFuzzSubWait); svcFuzzSubscribed[s.name] && !s.subscribed() && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	s.mu.Lock()
	conns := slices.Collect(maps.Keys(s.conns))
	s.mu.Unlock()
	for _, c := range conns {
		s.write(c, l, file)
	}
}

// awaitRead waits up to d until the Shell has read what was written on
// every connection: until then the descriptors sent with it are in the
// kernel, not open in the Shell. A connection the Shell stopped reading
// but holds keeps them there.
func (s *svcFuzzStandIn) awaitRead(d time.Duration) {
	for deadline := time.Now().Add(d); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		s.mu.Lock()
		conns := slices.Collect(maps.Keys(s.conns))
		s.mu.Unlock()
		unread := false
		for _, c := range conns {
			if raw, err := c.nc.SyscallConn(); err == nil {
				_ = raw.Control(func(fd uintptr) {
					n, err := unix.IoctlGetInt(int(fd), unix.SIOCOUTQ)
					unread = unread || err == nil && n > 0
				})
			}
		}
		if !unread {
			return
		}
	}
}

func (s *svcFuzzStandIn) subscribed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		if c.sub {
			return true
		}
	}
	return false
}

// write sends line on c with the memfds file stands for, which it then
// closes: the Shell has its own copies.
func (s *svcFuzzStandIn) write(c *svcFuzzConn, line []byte, file int) {
	var files []*os.File
	for _, seal := range svcFuzzSeals(file) {
		if f, err := surfaceMemfd(s.memfd, webSurfaceBytes(svcFuzzW, svcFuzzH), svcFuzzW, svcFuzzH, seal); err == nil {
			files = append(files, f)
		}
	}
	defer closeFiles(files)
	var oob []byte
	if len(files) > 0 {
		fds := make([]int, len(files))
		for i, f := range files {
			fds[i] = int(f.Fd())
		}
		oob = syscall.UnixRights(fds...)
	}
	b := append(slices.Clip(line), '\n')
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_ = c.nc.SetWriteDeadline(time.Now().Add(svcFuzzWrite))
	n, _, err := c.nc.WriteMsgUnix(b, oob, nil)
	if err == nil && n < len(b) {
		_, err = c.nc.Write(b[n:])
	}
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		s.t.Errorf("the Shell read nothing from %s for %v", s.name, svcFuzzWrite)
	}
}

// svcFuzzSeals are the memfds file stands for: sealed or not.
func svcFuzzSeals(file int) []bool {
	switch file {
	case svcFuzzSealed:
		return []bool{true}
	case svcFuzzUnsealed:
		return []bool{false}
	case svcFuzzBoth:
		return []bool{true, false}
	}
	return nil
}

// hangUp ends the service: its socket and every connection to it.
func (s *svcFuzzStandIn) hangUp() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.ln.Close()
	for c := range s.conns {
		c.nc.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
}
