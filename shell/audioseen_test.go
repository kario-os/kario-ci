package shell

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// fakeAudiod is phone-audiod as the script's audio step sees it: the
// streams its state answers with, and the stream events it sends.
type fakeAudiod struct {
	hub     *wire.Hub
	mu      sync.Mutex
	now     []audio.Stream
	volumes map[string]float64
	// speech answers speech.state and speech.sim; nil: an audiod without
	// the speech service.
	speech any
	// held, when set, runs inside the next state call before it answers:
	// what happened while a stalled guest held the answer up.
	held func()
}

func (f *fakeAudiod) handle(method string, _ json.RawMessage) (any, error) {
	f.mu.Lock()
	speech := f.speech
	f.mu.Unlock()
	switch {
	case (method == svc.SpeechState || method == svc.SpeechSim) && speech != nil:
		return speech, nil
	case method != svc.AudioState:
		return nil, fmt.Errorf("unknown method %q", method)
	}
	f.mu.Lock()
	held := f.held
	f.held = nil
	f.mu.Unlock()
	if held != nil {
		held()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return map[string]any{"streams": append([]audio.Stream{}, f.now...), "volumes": f.volumes}, nil
}

func (f *fakeAudiod) event(s audio.Stream) {
	f.hub.Broadcast(map[string]any{"event": svc.AudioEventStream, "stream": s})
}

// played sends s playing and then ended, each once the Shell has the one
// before: a stream that came and went before the runner looked.
func (f *fakeAudiod) played(t *testing.T, r *Runner, s audio.Stream) {
	t.Helper()
	s.State = ui.PlayPlaying
	f.event(s)
	if _, ok := r.waitFor(func(string) bool { _, ok := r.C.streams[s.ID]; return ok }, 5000); !ok {
		t.Fatalf("the Shell did not hear of %s playing", s.ID)
	}
	s.State = ui.PlayEnded
	f.event(s)
	if _, ok := r.waitFor(func(string) bool { _, ok := r.C.streams[s.ID]; return !ok }, 5000); !ok {
		t.Fatalf("the Shell did not hear of %s ending", s.ID)
	}
}

// audioRunner is a Runner over a Shell whose phone-audiod is the fake.
func audioRunner(t *testing.T) (*Runner, *fakeAudiod) {
	t.Helper()
	f := &fakeAudiod{}
	return fakeAudiodRunner(t, f), f
}

// fakeAudiodRunner is audioRunner with f, as the Shell finds it when it
// connects.
func fakeAudiodRunner(t *testing.T, f *fakeAudiod) *Runner {
	t.Helper()
	c := snapCore(t)
	hub, err := wire.ServeHub(filepath.Join(c.cfg.RunDir, svc.AudiodSock), f.handle)
	if err != nil {
		t.Fatal(err)
	}
	f.hub = hub
	r := &Runner{C: c, Out: io.Discard}
	if err := r.step("sleep", "1"); err != nil {
		t.Fatal(err)
	}
	// The Shell subscribes when it gets to it; an event before that is lost.
	probe := audio.Stream{ID: "a0", App: "system", Name: "notify", Category: audio.Notify, State: ui.PlayPlaying}
	if _, ok := r.waitFor(func(string) bool { f.event(probe); _, ok := c.streams[probe.ID]; return ok }, 10000); !ok {
		t.Fatal("the Shell does not hear phone-audiod")
	}
	f.played(t, r, probe)
	return r
}

// A stream phone-audiod ended stays ended in the Shell. Heard playing after
// its end (audiod told of a 12 ms key click's end before its start; the
// answer to a play taken in after the end came on the events' connection),
// it held the phone awake for sound for good: chain r125's NFC case found
// it, two parts after the key feedback case that clicked.
func TestAStreamThatEndedHoldsThePhoneNoLonger(t *testing.T) {
	r, f := audioRunner(t)
	c := r.C
	click := audio.Stream{ID: "a5", App: "system", Name: "click", Category: audio.Notify, State: ui.PlayEnded}
	f.event(click)
	click.State = ui.PlayPlaying
	f.event(click)
	f.played(t, r, audio.Stream{ID: "a6", App: "system", Name: "click", Category: audio.Notify})
	if c.soundPlaying() {
		t.Errorf("a click heard to end before it played holds the phone awake: %+v", c.streams)
	}

	ping := audio.Stream{ID: "a7", App: "system", Name: "notify", Category: audio.Notify}
	f.played(t, r, ping)
	ping.State = ui.PlayPlaying
	c.audioStream(ping)
	if c.soundPlaying() {
		t.Errorf("the answer to a play taken in after its end holds the phone awake: %+v", c.streams)
	}

	ring := audio.Stream{ID: "a8", App: "system", Name: "ringtone", Category: audio.Ring, State: ui.PlayPlaying}
	f.event(ring)
	if _, ok := r.waitFor(func(string) bool { return c.soundPlaying() }, 5000); !ok {
		t.Fatal("a ringtone that plays does not hold the phone awake")
	}
	ring.State = ui.PlayEnded
	f.event(ring)
	if _, ok := r.waitFor(func(string) bool { return !c.soundPlaying() }, 5000); !ok {
		t.Fatal("the ringtone holds the phone awake after its end")
	}

	// The next audiod without runs numbers its streams from 1 again.
	c.audioLost()
	c.audioStream(click)
	if !c.soundPlaying() {
		t.Error("the next audiod's stream a5 does not hold the phone awake")
	}
}

// audio-volume waits for phone-audiod's mixer to have the category at the
// level; audio idle does not wait for the speech service's voice, as it
// does not for a notification sound.
func TestAudioVolumeStep(t *testing.T) {
	r, f := audioRunner(t)
	f.mu.Lock()
	f.volumes = map[string]float64{audio.Speech: 0.2, audio.Notify: 0}
	f.now = []audio.Stream{{ID: "a9", App: "system", Name: "speech", Category: audio.Speech, State: ui.PlayPlaying}}
	f.mu.Unlock()
	if err := r.step("audio-volume", "speech 0.2 3000"); err != nil {
		t.Error(err)
	}
	mustFail(t, r, "audio-volume", "speech 0.7 300", "the voice is at 0.2")
	mustFail(t, r, "audio-volume", "speech", "no level")
	if err := r.step("audio", "idle 3000"); err != nil {
		t.Error(err)
	}
}

func mustFail(t *testing.T, r *Runner, cmd, arg, why string) {
	t.Helper()
	if err := r.step(cmd, arg); err == nil {
		t.Errorf("%s %s passed: %s", cmd, arg, why)
	}
}

// The QEMU selftest's voice message (d95): the chat sample writes the whole
// second into the ring and closes it, and the stream started and ended
// while the runner's one look at phone-audiod was held up. A person heard
// it, so audio media passes; paused it never was.
func TestAudioSeesAStreamThatCameAndWent(t *testing.T) {
	r, f := audioRunner(t)
	if err := r.step("type", ""); err != nil {
		t.Fatal(err)
	}
	voice := audio.Stream{ID: "a7", App: "com.example.chat", Name: "Voice message", Category: audio.Media, State: ui.PlayPlaying}
	f.mu.Lock()
	f.held = func() {
		f.event(voice)
		voice.State = ui.PlayEnded
		f.event(voice)
	}
	f.mu.Unlock()
	if err := r.step("audio", "media 3000"); err != nil {
		t.Error(err)
	}
	mustFail(t, r, "audio", "paused media 300", "the voice message was never paused")

	if err := r.step("type", ""); err != nil {
		t.Fatal(err)
	}
	f.event(audio.Stream{ID: "a8", App: "com.phone.music", Category: audio.Media, State: ui.PlayPaused})
	f.event(audio.Stream{ID: "a8", App: "com.phone.music", Category: audio.Media, State: ui.PlayEnded})
	if err := r.step("audio", "paused media 3000"); err != nil {
		t.Error(err)
	}
}

// The QEMU selftest's volume keys case (chain r112): audiod answered paused before
// the Shell had run its broadcast, and the system menu the next step opened
// still offered to pause. audio passes once the Shell's own copy agrees.
func TestAudioWaitsForTheShellsOwnCopy(t *testing.T) {
	r, f := audioRunner(t)
	music := audio.Stream{ID: "a9", App: "com.phone.music", Name: "Morning", Category: audio.Media, State: ui.PlayPlaying}
	f.event(music)
	if _, ok := r.waitFor(func(string) bool { _, ok := r.C.streams[music.ID]; return ok }, 5000); !ok {
		t.Fatal("the Shell did not hear of the music playing")
	}
	if err := r.step("type", ""); err != nil {
		t.Fatal(err)
	}
	music.State = ui.PlayPaused
	f.mu.Lock()
	f.now = []audio.Stream{music}
	f.mu.Unlock()
	time.AfterFunc(200*time.Millisecond, func() { f.event(music) })
	if err := r.step("audio", "paused media 3000"); err != nil {
		t.Fatal(err)
	}
	if s := r.C.nowPlaying(); s == nil || s.State != ui.PlayPaused {
		t.Errorf("after audio paused media the Shell's own copy is %+v", s)
	}
	resume := tr.T("Resume “%s”", music.Name)
	if !slices.ContainsFunc(r.C.globalEntries(), func(e menuEntry) bool { return e.label == resume }) {
		t.Errorf("the system menu has no %q", resume)
	}

	f.mu.Lock()
	f.now = []audio.Stream{{ID: "b1", App: "com.example.chat", Category: audio.Media, State: ui.PlayPlaying}}
	f.mu.Unlock()
	mustFail(t, r, "audio", "media 300", "the Shell never heard of the stream audiod reports")
}

// What audio accepts from before it looked: a stream in that state since
// the script's last input or audio step. One that never was in it, or was
// only before then, still fails; audio idle is about now.
func TestAudioSeenOnlySinceTheLastInputOrAudioStep(t *testing.T) {
	r, f := audioRunner(t)
	if err := r.step("type", ""); err != nil {
		t.Fatal(err)
	}
	f.event(audio.Stream{ID: "a1", App: "com.example.chat", Category: audio.Media, State: ui.PlayPaused})
	f.event(audio.Stream{ID: "a1", App: "com.example.chat", Category: audio.Media, State: ui.PlayEnded})
	mustFail(t, r, "audio", "media 300", "the stream was paused, never playing")
	mustFail(t, r, "audio", "ring 300", "nothing rang")

	f.played(t, r, audio.Stream{ID: "a2", App: "com.example.chat", Category: audio.Media})
	if err := r.step("type", ""); err != nil {
		t.Fatal(err)
	}
	mustFail(t, r, "audio", "media 300", "the stream played before the last input")

	// Dialing: the ringback came and went; the call's voice never started.
	f.played(t, r, audio.Stream{ID: "a3", App: "system", Name: "ringback", Category: audio.Call})
	if err := r.step("audio", "call 3000"); err != nil {
		t.Error(err)
	}
	mustFail(t, r, "audio", "call 300", "the ringback counted for the audio step before")

	f.played(t, r, audio.Stream{ID: "a4", App: "com.example.chat", Category: audio.Media})
	if err := r.step("audio", "idle 300"); err != nil {
		t.Errorf("a stream that ended counted against idle: %v", err)
	}
	f.mu.Lock()
	f.now = []audio.Stream{{ID: "a5", App: "com.phone.music", Category: audio.Media, State: ui.PlayPlaying}}
	f.mu.Unlock()
	mustFail(t, r, "audio", "idle 300", "music plays now")
}
