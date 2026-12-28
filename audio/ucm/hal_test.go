package ucm

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// fakeHAL records each call phone-hal-audio would get; fail fails them.
type fakeHAL struct {
	calls []string
	fail  error
}

func (h *fakeHAL) SetCall(c HALCall) error {
	s := "normal"
	if c.InCall {
		s = c.Output
		if c.Muted {
			s += " muted"
		}
		if c.Volume != nil {
			s += fmt.Sprintf(" %.2f", *c.Volume)
		}
	}
	h.calls = append(h.calls, s)
	return h.fail
}

func (h *fakeHAL) expect(t *testing.T, step string, want ...string) {
	t.Helper()
	if !slices.Equal(h.calls, want) {
		t.Fatalf("%s: the HAL got %q, want %q", step, h.calls, want)
	}
	h.calls = nil
}

// A vendor's board: media through the profile (tools/ucm-from-mixer.py's),
// calls through the audio HAL.
func halPhone(tool Tool, hal CallHAL, state string) *Router {
	return &Router{Tool: tool, Media: Setup{Verb: "HiFi", Devices: []string{"Speaker"}}, State: state, HAL: hal}
}

func TestHALCall(t *testing.T) {
	tool, hal := &fakeTool{}, &fakeHAL{}
	r := halPhone(tool, hal, filepath.Join(t.TempDir(), "audiod-ucm.json"))
	must(t, r.Start())
	tool.expect(t, "start", `set _boot ""`, hifi)
	// Nothing before telephonyd has said what calls there are.
	must(t, r.SetCallVolume(route.Earpiece, 0.7))
	hal.expect(t, "before telephonyd")
	must(t, r.SetCalls(nil))
	hal.expect(t, "no call", "normal")
	must(t, r.Call(tel("1", "incoming", false)))
	hal.expect(t, "ringing")
	if r.InCall() {
		t.Fatal("in a call while it rings")
	}
	must(t, r.Call(tel("1", "active", false)))
	hal.expect(t, "answered", "earpiece 0.70")
	if !r.InCall() {
		t.Fatal("not in the call")
	}
	must(t, r.SetRoute(ui.RouteSpeaker))
	hal.expect(t, "speaker", "speaker")
	must(t, r.SetCallVolume(route.Speaker, 0.4))
	hal.expect(t, "the speaker's volume", "speaker 0.40")
	must(t, r.Call(tel("1", "active", true)))
	hal.expect(t, "muted", "speaker muted 0.40")
	must(t, r.SetCallVolume(route.Earpiece, 0.9))
	hal.expect(t, "the earpiece's volume, the call on the speaker")
	must(t, r.SetRoute(ui.RouteEarpiece))
	hal.expect(t, "earpiece", "earpiece muted 0.90")
	// A held call carries no sound: its mute does not count.
	must(t, r.Call(tel("1", "held", true)))
	hal.expect(t, "held", "earpiece 0.90")
	must(t, r.Call(tel("1", "ended", false)))
	hal.expect(t, "ended", "normal")
	if r.InCall() {
		t.Fatal("in a call after it ended")
	}
	// The next call starts on the earpiece.
	must(t, r.Call(tel("2", "dialing", false)))
	hal.expect(t, "the next call", "earpiece 0.90")
	// The card stays in media's set-up throughout.
	tool.expect(t, "the card")
	if got := slices.Sorted(maps.Keys(r.CallVolumes())); !slices.Equal(got, []string{route.Earpiece, route.Speaker, route.Wired}) {
		t.Fatalf("call volumes on %q", got)
	}
}

func TestHALCallFails(t *testing.T) {
	tool, hal := &fakeTool{}, &fakeHAL{fail: errors.New("phone-hal-audio: setAudioPatch: the HAL raised an exception")}
	r := halPhone(tool, hal, filepath.Join(t.TempDir(), "audiod-ucm.json"))
	must(t, r.Start())
	for _, err := range []error{r.SetCalls([]ui.TelCall{tel("1", "active", false)}), r.Call(tel("1", "active", false))} {
		if err == nil || !strings.Contains(err.Error(), "audio HAL: phone-hal-audio: setAudioPatch") {
			t.Fatalf("error %v", err)
		}
	}
	// Each change tries again, the same call too, until the HAL takes it.
	hal.expect(t, "failing", "earpiece", "earpiece")
	hal.fail = nil
	must(t, r.Call(tel("1", "active", false)))
	must(t, r.Call(tel("1", "active", false)))
	hal.expect(t, "taken", "earpiece")
}

func TestHALCallRestart(t *testing.T) {
	state := filepath.Join(t.TempDir(), "audiod-ucm.json")
	tool, hal := &fakeTool{}, &fakeHAL{}
	r := halPhone(tool, hal, state)
	must(t, r.Start())
	must(t, r.SetCalls([]ui.TelCall{tel("1", "active", false)}))
	hal.expect(t, "the call", "earpiece")

	// audiod restarts mid-call: the Shell gives the volumes again, the
	// HAL hears nothing until telephonyd says the call goes on.
	r = halPhone(tool, hal, state)
	must(t, r.Start())
	must(t, r.SetCallVolume(route.Earpiece, 0.6))
	hal.expect(t, "restarted")
	must(t, r.SetCalls([]ui.TelCall{tel("1", "active", false)}))
	hal.expect(t, "the call goes on", "earpiece 0.60")

	// and once more after it ended meanwhile.
	r = halPhone(tool, hal, state)
	must(t, r.Start())
	must(t, r.SetCalls(nil))
	hal.expect(t, "the call ended meanwhile", "normal")
	tool.expect(t, "the card", `set _boot ""`, hifi)
}

// fakeBridge answers "call" on sock as phone-hal-audio does: an error for
// a wired headset.
func fakeBridge(t *testing.T, sock string) <-chan string {
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	got := make(chan string, 8)
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			conn := wire.New(nc)
			var req wire.RPC
			if conn.Recv(&req) == nil {
				got <- req.Method + " " + string(req.Params)
				if strings.Contains(string(req.Params), `"wired"`) {
					_ = conn.Send(wire.RPC{ID: req.ID, Err: "no wired headset (OUT_HEADSET) device port"})
				} else {
					_ = conn.Send(wire.RPC{ID: req.ID, OK: true, Result: []byte(`{}`)})
				}
			}
			conn.Close()
		}
	}()
	return got
}

func TestHALBridge(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "hal-audio.sock")
	got := fakeBridge(t, sock)
	b := HALBridge{Sock: sock}
	v := 0.5
	must(t, b.SetCall(HALCall{InCall: true, Output: route.Earpiece, Volume: &v}))
	if s := <-got; s != `call {"in_call":true,"output":"earpiece","muted":false,"volume":0.5}` {
		t.Fatalf("sent %s", s)
	}
	must(t, b.SetCall(HALCall{}))
	if s := <-got; s != `call {"in_call":false,"muted":false}` {
		t.Fatalf("sent %s", s)
	}
	err := b.SetCall(HALCall{InCall: true, Output: route.Wired})
	<-got
	if err == nil || err.Error() != "phone-hal-audio: no wired headset (OUT_HEADSET) device port" {
		t.Fatalf("error %v", err)
	}
	err = HALBridge{Sock: filepath.Join(t.TempDir(), "none.sock")}.SetCall(HALCall{})
	if err == nil || !strings.HasPrefix(err.Error(), "phone-hal-audio: ") {
		t.Fatalf("no bridge: %v", err)
	}
}

// No card to set up (the emulator's board): the HAL alone takes calls.
func TestHALNoCard(t *testing.T) {
	hal := &fakeHAL{}
	r := &Router{HAL: hal}
	must(t, r.Start())
	must(t, r.SetCalls([]ui.TelCall{tel("1", "active", false)}))
	must(t, r.SetRoute(ui.RouteSpeaker))
	must(t, r.SetCallVolume(route.Speaker, 0.5))
	must(t, r.Call(tel("1", "ended", false)))
	hal.expect(t, "a call", "earpiece", "speaker", "speaker 0.50", "normal")
	if s := r.Setup(); s.Verb != "" || r.PCM() != "" {
		t.Fatalf("set up %v, PCM %q", s, r.PCM())
	}
}

// phone-hal-audio restarted mid-call has nothing of it: the call as it is
// goes to it again, with no change to it; before telephonyd's word,
// nothing does.
func TestHALBack(t *testing.T) {
	tool, hal := &fakeTool{}, &fakeHAL{}
	r := halPhone(tool, hal, filepath.Join(t.TempDir(), "audiod-ucm.json"))
	must(t, r.Start())
	must(t, r.HALBack())
	hal.expect(t, "before telephonyd")
	must(t, r.SetCalls([]ui.TelCall{tel("1", "active", true)}))
	must(t, r.SetRoute(ui.RouteSpeaker))
	must(t, r.SetCallVolume(route.Speaker, 0.4))
	hal.expect(t, "the call", "earpiece muted", "speaker muted", "speaker muted 0.40")
	must(t, r.HALBack())
	hal.expect(t, "back", "speaker muted 0.40")
	must(t, r.SetCallVolume(route.Speaker, 0.4))
	hal.expect(t, "the same again")
	must(t, r.Call(tel("1", "ended", false)))
	must(t, r.HALBack())
	hal.expect(t, "back after the call", "normal", "normal")
	tool.expect(t, "the card", `set _boot ""`, hifi)
}

// Watch calls back at each connection: the first, and each once the
// bridge is back after it went.
func TestHALBridgeWatch(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "hal-audio.sock")
	backs, stop, ended := make(chan struct{}, 4), make(chan struct{}), make(chan struct{})
	go func() {
		HALBridge{Sock: sock}.Watch(func() { backs <- struct{}{} }, 10*time.Millisecond, stop)
		close(ended)
	}()
	wait := func(step string, c <-chan struct{}) {
		t.Helper()
		select {
		case <-c:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: nothing", step)
		}
	}
	for _, step := range []string{"first", "back"} {
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		ln.SetDeadline(time.Now().Add(5 * time.Second))
		nc, err := ln.Accept()
		if err != nil {
			t.Fatalf("%s: no connection: %v", step, err)
		}
		wait(step, backs)
		select {
		case <-backs:
			t.Fatalf("%s: called back twice", step)
		case <-time.After(50 * time.Millisecond):
		}
		if step == "first" {
			// The socket before the connection: Watch dials again a retry
			// after it lost one, and a socket still there takes the dial,
			// a connection it calls back for.
			ln.Close()
			nc.Close()
			continue
		}
		close(stop)
		wait("stopped", ended)
		nc.Close()
		ln.Close()
	}
}
