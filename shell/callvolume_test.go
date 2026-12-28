package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// volumeAudiod is phone-audiod as far as the volumes go: what the Shell
// set for calls, in the order it came, and the calls' routes.
type volumeAudiod struct {
	mu     sync.Mutex
	calls  []string
	routes []string
}

func (f *volumeAudiod) handle(method string, params json.RawMessage) (any, error) {
	if method == svc.AudioRoute {
		var a ui.AudioRouteArgs
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		f.mu.Lock()
		f.routes = append(f.routes, a.Route)
		f.mu.Unlock()
		return map[string]string{"route": a.Route}, nil
	}
	if method != svc.AudioVolume {
		return nil, errors.New("not in this test")
	}
	var a struct {
		Category, Output string
		Level            float64
	}
	if err := json.Unmarshal(params, &a); err != nil {
		return nil, err
	}
	if a.Category == audio.Call {
		f.mu.Lock()
		f.calls = append(f.calls, fmt.Sprintf("%s %v", a.Output, a.Level))
		f.mu.Unlock()
	}
	return map[string]bool{"ok": true}, nil
}

// last waits for the call volumes the Shell has sent to end with want.
func (f *volumeAudiod) last(t *testing.T, want string) {
	t.Helper()
	var got []string
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		got = append([]string(nil), f.calls...)
		f.mu.Unlock()
		if len(got) > 0 && got[len(got)-1] == want {
			return
		}
	}
	t.Fatalf("audiod got call volumes %q, want the last %q", got, want)
}

func (f *volumeAudiod) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// routed waits for the routes the Shell has sent to be want.
func (f *volumeAudiod) routed(t *testing.T, step string, want ...string) {
	t.Helper()
	var got []string
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		got = append([]string(nil), f.routes...)
		f.mu.Unlock()
		if slices.Equal(got, want) {
			return
		}
	}
	t.Fatalf("%s: audiod got the routes %q, want %q", step, got, want)
}

func callVolumeCore(t *testing.T) (*Core, *volumeAudiod, *syncBuffer) {
	t.Helper()
	c := menuCore(t)
	logs := &syncBuffer{}
	c.log = log.New(logs, "", 0)
	c.broker = &broker{c: c, clients: map[string]*wire.Client{}}
	f := &volumeAudiod{}
	go wire.Serve(filepath.Join(c.cfg.RunDir, svc.AudiodSock), f.handle)
	waitSock(t, filepath.Join(c.cfg.RunDir, svc.AudiodSock))
	c.settings.RingVolume = 0.5
	return c, f, logs
}

var (
	speakerOut  = route.Output{ID: route.Speaker, Kind: route.Speaker, Key: route.Speaker, Modem: true}
	earpieceOut = route.Output{ID: route.Earpiece, Kind: route.Earpiece, Key: route.Earpiece, Modem: true}
	headsetOut  = route.Output{ID: route.Wired, Kind: route.Wired, Mic: true, Modem: true, Key: route.Wired}
)

// callOutputs is audiod's word with a cellular call on modem, the call
// volume reaching callVolume.
func callOutputs(modem string, callVolume []string, outs ...route.Output) outputsView {
	return outputsView{Decision: route.Decision{Outputs: outs, Media: route.Speaker, ModemCall: modem}, Volume: 0.5, CallVolume: callVolume}
}

// pressVolume presses a volume key n times.
func pressVolume(c *Core, up bool, n int) {
	for range n {
		c.volumeKey(up)
	}
}

// In a cellular call the volume keys set the call volume of the output
// the call is on, never the ring volume: the earpiece, the speaker and a
// headset each have their own, kept in the settings, handed to audiod in
// the order set (again when audiod comes up), and never below one step;
// the toast says "Call volume", naming the output past the earpiece.
// Before, the keys set the ring volume in a call.
func TestCallVolumeKeys(t *testing.T) {
	c, f, _ := callVolumeCore(t)
	all := []string{route.Earpiece, route.Speaker, route.Wired}
	c.audioOutputs(callOutputs(route.Earpiece, all, speakerOut, earpieceOut))
	c.cellCall(ui.TelCall{ID: "1", Dir: "out", Number: "10086", State: "active"})

	c.volumeKey(true)
	if v := c.settings.CallVolumes[route.Earpiece]; v != 0.9 || c.settings.RingVolume != 0.5 {
		t.Fatalf("a volume key in a call: the earpiece's call volume %v (want 0.9), the ring volume %v (want 0.5)", v, c.settings.RingVolume)
	}
	if want := fmt.Sprintf(tr.T("Call volume %d%%"), 90); c.toast == nil || c.toast.body != want {
		t.Fatalf("toast %+v, want %q", c.toast, want)
	}
	f.last(t, "earpiece 0.9")
	pressVolume(c, false, 12)
	if v := c.settings.CallVolumes[route.Earpiece]; v != volumeStep || c.toast.body != fmt.Sprintf(tr.T("Call volume %d%%"), 10) {
		t.Fatalf("all the way down: %v, toast %q", v, c.toast.body)
	}
	f.last(t, "earpiece 0.1")

	c.callRouted(ui.RouteSpeaker)
	c.volumeKey(false)
	if v := c.settings.CallVolumes[route.Speaker]; v != 0.7 || c.settings.CallVolumes[route.Earpiece] != volumeStep {
		t.Fatalf("on the speaker: %v (want 0.7 from the default), the earpiece's %v", v, c.settings.CallVolumes[route.Earpiece])
	}
	if want := fmt.Sprintf(tr.T("Call volume %d%% · %s"), 70, tr.T("Phone speaker")); c.toast.body != want {
		t.Fatalf("toast %q, want %q", c.toast.body, want)
	}
	f.last(t, "speaker 0.7")
	c.callRouted(ui.RouteEarpiece)
	c.volumeKey(true)
	f.last(t, "earpiece 0.2")

	c.audioOutputs(callOutputs(route.Wired, all, speakerOut, earpieceOut, headsetOut))
	c.volumeKey(true)
	if v := c.settings.CallVolumes[route.Wired]; v != 0.9 || c.toast.body != fmt.Sprintf(tr.T("Call volume %d%% · %s"), 90, tr.T("Wired headset")) {
		t.Fatalf("on the headset: %v, toast %q", v, c.toast.body)
	}
	f.last(t, "wired 0.9")
	if c.settings.RingVolume != 0.5 {
		t.Fatalf("the ring volume %v", c.settings.RingVolume)
	}

	n := len(f.sent())
	c.applyVolumes()
	for end := time.Now().Add(5 * time.Second); len(f.sent()) < n+3 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	again := strings.Join(f.sent()[n:], ", ")
	for _, want := range []string{"earpiece 0.2", "speaker 0.7", "wired 0.9"} {
		if !strings.Contains(again, want) {
			t.Fatalf("audiod coming up got %q, without %q", again, want)
		}
	}
	var kept sysSettings
	readState(t.Logf, c.settingsPath(), &kept)
	if kept.CallVolumes[route.Earpiece] != 0.2 || kept.CallVolumes[route.Speaker] != 0.7 || kept.CallVolumes[route.Wired] != 0.9 {
		t.Fatalf("kept %v", kept.CallVolumes)
	}

	c.cellCall(ui.TelCall{ID: "1", Dir: "out", Number: "10086", State: "ended"})
	c.volumeKey(true)
	if c.settings.RingVolume != 0.6 || c.toast.body != fmt.Sprintf(tr.T("Ring volume %d%%"), 60) {
		t.Fatalf("after the call: the ring volume %v, toast %q", c.settings.RingVolume, c.toast.body)
	}
}

// Where audiod reaches no call volume on the call's output (the board's
// profile names no control for it: the 6T's speaker, every board before
// audiod names one), a volume key in a call sets the ring volume as it
// did, and the Shell says why in its log once for each output.
func TestCallVolumeNone(t *testing.T) {
	c, f, logs := callVolumeCore(t)
	c.audioOutputs(callOutputs(route.Earpiece, []string{route.Earpiece}, speakerOut, earpieceOut))
	c.cellCall(ui.TelCall{ID: "1", Dir: "out", Number: "10086", State: "active"})
	c.callRouted(ui.RouteSpeaker)
	pressVolume(c, true, 2)
	if c.settings.RingVolume != 0.7 || c.settings.CallVolumes != nil || c.toast.body != fmt.Sprintf(tr.T("Ring volume %d%%"), 70) {
		t.Fatalf("on the speaker: the ring volume %v, call volumes %v, toast %q", c.settings.RingVolume, c.settings.CallVolumes, c.toast.body)
	}
	c.callRouted(ui.RouteEarpiece)
	c.volumeKey(false)
	f.last(t, "earpiece 0.7")
	c.audioOutputs(callOutputs(route.Earpiece, nil, speakerOut, earpieceOut))
	pressVolume(c, false, 2)
	if c.settings.RingVolume != 0.5 || c.settings.CallVolumes[route.Earpiece] != 0.7 {
		t.Fatalf("on a board without: the ring volume %v, the earpiece's call volume %v", c.settings.RingVolume, c.settings.CallVolumes[route.Earpiece])
	}
	for _, out := range []string{"speaker", "earpiece"} {
		line := "volume key in a call: no call volume on the " + out + " "
		if n := strings.Count(logs.String(), line); n != 1 {
			t.Errorf("%q logged %d times:\n%s", line, n, logs.String())
		}
	}
}

// In a VoIP call (the chat sample's) the volume keys set the call volume
// of the output audiod plays the call to, kept for each output with a
// cellular call's: the earpiece's, then a USB headset's once the call is
// on it, the toast naming it. Until audiod names the call's output in
// call_volume (the call's sound not in its mixer yet) they set the ring
// volume, logged once; a cellular call comes first; after the call the
// ring volume again. Before, the keys set the ring volume in a VoIP call.
func TestVoIPCallVolumeKeys(t *testing.T) {
	c, f, logs := callVolumeCore(t)
	chat := &App{M: &Manifest{ID: "com.example.chat", Name: "Chat"}, running: true}
	c.calls = map[string]*callInfo{"v1": {id: "v1", app: chat, started: time.Now(), ended: make(chan struct{})}}
	usbOut := route.Output{ID: "usb:1", Kind: route.USB, Name: "Jabra Evolve2", Mic: true, Key: "usb:0b0e:24db"}
	voip := func(media, call string, callVolume ...string) outputsView {
		return outputsView{Decision: route.Decision{Outputs: []route.Output{speakerOut, earpieceOut, usbOut}, Media: media, Call: call,
			ModemCall: route.Earpiece}, Volume: 0.5, CallVolume: callVolume}
	}

	c.audioOutputs(voip(route.Speaker, route.Earpiece))
	pressVolume(c, true, 2)
	if c.settings.RingVolume != 0.7 || c.settings.CallVolumes != nil {
		t.Fatalf("before the call's sound reached audiod: the ring volume %v (want 0.7), call volumes %v", c.settings.RingVolume, c.settings.CallVolumes)
	}
	c.audioOutputs(voip(route.Speaker, route.Earpiece, route.Earpiece))
	c.volumeKey(false)
	if v := c.settings.CallVolumes[route.Earpiece]; v != 0.7 || c.settings.RingVolume != 0.7 {
		t.Fatalf("a volume key in the VoIP call: the earpiece's call volume %v (want 0.7), the ring volume %v (want 0.7)", v, c.settings.RingVolume)
	}
	if want := fmt.Sprintf(tr.T("Call volume %d%%"), 70); c.toast == nil || c.toast.body != want {
		t.Fatalf("toast %+v, want %q", c.toast, want)
	}
	f.last(t, "earpiece 0.7")

	c.audioOutputs(voip(usbOut.ID, usbOut.ID, usbOut.ID))
	c.volumeKey(true)
	if v := c.settings.CallVolumes[usbOut.Key]; v != 0.9 || c.settings.CallVolumes[route.Earpiece] != 0.7 {
		t.Fatalf("on the USB headset: %v (want 0.9 from the default), the earpiece's %v", v, c.settings.CallVolumes[route.Earpiece])
	}
	if want := fmt.Sprintf(tr.T("Call volume %d%% · %s"), 90, "Jabra Evolve2"); c.toast.body != want {
		t.Fatalf("toast %q, want %q", c.toast.body, want)
	}
	f.last(t, "usb:0b0e:24db 0.9")

	c.cellCall(ui.TelCall{ID: "1", Dir: "out", Number: "10086", State: "active"})
	c.audioOutputs(voip(usbOut.ID, usbOut.ID, route.Earpiece))
	c.volumeKey(true)
	if v := c.settings.CallVolumes[route.Earpiece]; v != 0.8 || c.settings.CallVolumes[usbOut.Key] != 0.9 {
		t.Fatalf("a cellular call too: the earpiece's call volume %v (want 0.8), the headset's %v", v, c.settings.CallVolumes[usbOut.Key])
	}
	f.last(t, "earpiece 0.8")
	c.cellCall(ui.TelCall{ID: "1", Dir: "out", Number: "10086", State: "ended"})

	c.calls = map[string]*callInfo{}
	c.volumeKey(true)
	if c.settings.RingVolume != 0.8 || c.toast.body != fmt.Sprintf(tr.T("Ring volume %d%%"), 80) {
		t.Fatalf("after the call: the ring volume %v, toast %q", c.settings.RingVolume, c.toast.body)
	}
	line := "volume key in a call: no call volume on the earpiece (the call's sound is not in audiod's mixer yet): the ring volume instead"
	if n := strings.Count(logs.String(), line); n != 1 {
		t.Errorf("%q logged %d times:\n%s", line, n, logs.String())
	}
}

// e2eVideoVolumeEnv set, TestVideoCallVolumeOnPhonePaint's child runs the
// cases.
const e2eVideoVolumeEnv = "KARIO_E2E_VIDEO_VOLUME"

// callVolumeStep is a step of the selftest's cases of the volume keys in
// the chat sample's video call, and of no other.
const callVolumeStep = "audio-output call-volume"

// The selftest's case of the volume keys in the chat sample's video call
// on a renderer that takes touches, as make pixel-selftest runs them (a
// headless phone-paint on the communicator's frame), after the cases that
// open a chat and start the call: the phone has no proximity sensor, so
// there is no ear check (calltouch.go) and the first volume key sets the
// call volume, as in make selftest and the scenario, which take no
// touches. Before 2026-12-13 that case failed in the pixel selftest on
// every form factor (the first key woke touch), and until 2026-12-14 a
// second case for a touchscreen waited for touch to wake first.
func TestVideoCallVolumeOnPhonePaint(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end stack skipped in -short mode")
	}
	if os.Getenv(e2eVideoVolumeEnv) != "" {
		videoCallVolumeOnPhonePaint(t)
		return
	}
	go stagedPrefix()
	t.Parallel()
	prefix, err := stagedPrefix()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(prefix), "run-"+t.Name())
	r := runChild(t, nil, e2eVideoVolumeEnv+"=1", e2ePrefixEnv+"="+prefix, e2eRunFileEnv+"="+file)
	reapChild(file)
	if r.err == nil && bytes.Contains(r.out, []byte("--- SKIP: "+t.Name()+" ")) {
		t.Skip("\n" + string(r.out))
	}
	r.report(t)
}

func videoCallVolumeOnPhonePaint(t *testing.T) {
	paint := prebuilt.Paint(t)
	c, _ := e2eStack(t)
	dev, _ := DeviceByID("communicator")
	w, err := WatchRenderer(c, dev, paint, "", "--headless", "--snap-dir", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.G.Close() })
	boot, _, _ := strings.Cut(SelftestScript, "\n"+partMark)
	script := boot + "\nat sys.idle 5000\n" + selftestCase(t, "appclear com.example.chat") + selftestCase(t, "audio call")
	for _, k := range scriptCasesWith(SelftestScript, callVolumeStep) {
		script += k
	}
	var out strings.Builder
	r := &Runner{C: c, GUI: w.G, Watch: w, Out: &out, Scale: raceScale}
	if !r.Run(script) {
		t.Fatalf("on the communicator's phone-paint:\n%s", out.String())
	}
	var got []string
	for _, k := range r.Cases {
		got = append(got, k.Status)
	}
	if want := []string{"PASS", "PASS", "PASS"}; !slices.Equal(got, want) {
		t.Fatalf("the chat, the video call and its volume cases: %v, want %v:\n%s", got, want, out.String())
	}
	t.Log("\n" + out.String())
}

// scriptCasesWith is every case of script that has the step, each from
// its name up to the next case or part.
func scriptCasesWith(script, step string) []string {
	var cases []string
	lines := strings.Split(script, "\n")
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i], "== ") {
			continue
		}
		end := i + 1
		for end < len(lines) && !strings.HasPrefix(lines[end], "== ") && !strings.HasPrefix(lines[end], partMark) {
			end++
		}
		if slices.Contains(lines[i+1:end], step) {
			cases = append(cases, strings.Join(lines[i:end], "\n")+"\n")
		}
		i = end - 1
	}
	return cases
}

// The end of an app's call (a VoIP call), the last call, puts the calls'
// sound back on the earpiece as a cellular call's end does, whatever the
// app left it on (audio.route speaker): the next call, VoIP or cellular,
// starts on the earpiece. Not while another call goes on. Before, only a
// cellular call's end did, and an app's speakerphone stayed on for the
// next call (audiod's route, its policy and the card's router).
func TestVoIPCallRouteBack(t *testing.T) {
	c, f, _ := callVolumeCore(t)
	c.audioUp = true
	chat := &App{M: &Manifest{ID: "com.example.chat", Name: "Chat"}, running: true}
	voip := func(ids ...string) {
		for _, id := range ids {
			c.calls[id] = &callInfo{id: id, app: chat, started: time.Now(), ended: make(chan struct{})}
		}
	}
	c.calls = map[string]*callInfo{}
	voip("v1")
	c.callRouted(ui.RouteSpeaker)
	c.dropCall("v1")
	f.routed(t, "the app's call over", ui.RouteEarpiece)
	if c.callOffEar() {
		t.Fatalf("the call touch state kept the route %q", c.callTouch.route)
	}

	voip("v2")
	c.cellCall(ui.TelCall{ID: "1", Dir: "out", Number: "10086", State: "active"})
	c.callRouted(ui.RouteSpeaker)
	c.dropCall("v2")
	time.Sleep(200 * time.Millisecond)
	f.routed(t, "the app's call over, a cellular call going on", ui.RouteEarpiece)
	c.cellCall(ui.TelCall{ID: "1", Dir: "out", Number: "10086", State: "ended"})
	f.routed(t, "the cellular call over too", ui.RouteEarpiece, ui.RouteEarpiece)

	voip("v3", "v4")
	c.dropCall("v3")
	time.Sleep(200 * time.Millisecond)
	f.routed(t, "one of two app calls over", ui.RouteEarpiece, ui.RouteEarpiece)
	c.dropCall("v4")
	f.routed(t, "the other over", ui.RouteEarpiece, ui.RouteEarpiece, ui.RouteEarpiece)
	c.dropCall("v4")
	time.Sleep(200 * time.Millisecond)
	f.routed(t, "a call ended again", ui.RouteEarpiece, ui.RouteEarpiece, ui.RouteEarpiece)
}

// At the face, the panel dark (callprox.go), a volume key sets the call
// volume and the panel stays dark.
func TestCallVolumeAtTheFace(t *testing.T) {
	if !alone(t) {
		return
	}
	r, p, panel, sim := newFaceRig(t)
	p.read(true)
	r.panelIs(panel, sim, false)
	var call, ring float64
	var woke bool
	var toast string
	r.do(func() {
		r.c.audioOutputs(callOutputs(route.Earpiece, []string{route.Earpiece}, speakerOut, earpieceOut))
		r.c.settings.RingVolume = 0.5
		r.c.Press(Named(KeyVolDown))
		call, ring, woke = r.c.settings.CallVolumes[route.Earpiece], r.c.settings.RingVolume, r.c.callTouchWoken()
		if r.c.toast != nil {
			toast = r.c.toast.body
		}
	})
	if call != 0.7 || ring != 0.5 || woke || toast != fmt.Sprintf(tr.T("Call volume %d%%"), 70) {
		t.Fatalf("a volume key at the face: the call volume %v (want 0.7), the ring volume %v (want 0.5), touch woken %v, toast %q", call, ring, woke, toast)
	}
	r.stillDark(panel, sim)
}
