package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// volumeAudiod is phone-audiod as far as the volumes go: what the Shell
// set for calls, in the order it came.
type volumeAudiod struct {
	mu    sync.Mutex
	calls []string
}

func (f *volumeAudiod) handle(method string, params json.RawMessage) (any, error) {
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
