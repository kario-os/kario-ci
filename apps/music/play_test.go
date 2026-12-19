package main

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/statefile/statefiletest"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// fakeShell starts the app against a socket the test plays the Shell on.
type fakeShell struct {
	t     *testing.T
	p     *player
	shell *wire.Conn
	reqs  chan ui.Msg
	// pages: the app's page messages; toasts: its toasts' text.
	pages  chan ui.Msg
	toasts chan string
}

func newFakeShell(t *testing.T) *fakeShell {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell := wire.New(os.NewFile(uintptr(fds[1]), "shell"))
	t.Cleanup(func() { shell.Close() })
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	a, err := sdk.New()
	if err != nil {
		t.Fatal(err)
	}
	p := &player{app: a, cur: -1, state: ui.PlayStopped}
	a.OnAction = p.action
	go a.Run()
	f := &fakeShell{t: t, p: p, shell: shell, reqs: make(chan ui.Msg, 16), pages: make(chan ui.Msg, 256), toasts: make(chan string, 16)}
	go func() {
		for {
			var m ui.Msg
			if shell.Recv(&m) != nil {
				close(f.reqs)
				return
			}
			switch m.T {
			case ui.MsgReq:
				f.reqs <- m
			case ui.MsgPush, ui.MsgReplace, ui.MsgUpdate, ui.MsgPop:
				f.pages <- m
			case ui.MsgToast:
				f.toasts <- m.Text
			}
		}
	}()
	return f
}

// page is the app's next page message of type typ for screen id that
// shows every one of texts, those before it passed over.
func (f *fakeShell) page(typ, id string, texts ...string) ui.Screen {
	f.t.Helper()
	end := time.After(2 * time.Second)
	for {
		select {
		case m := <-f.pages:
			if m.T == ui.MsgPop {
				f.t.Fatalf("popped, waiting for a %s of %s showing %q", typ, id, texts)
			}
			if m.T == typ && m.Screen != nil && m.Screen.ID == id && shows(*m.Screen, texts...) {
				return *m.Screen
			}
		case <-end:
			f.t.Fatalf("no %s of %s showing %q", typ, id, texts)
			return ui.Screen{}
		}
	}
}

// shows says whether texts are all on s.
func shows(s ui.Screen, texts ...string) bool {
	var all []string
	for _, n := range s.Body {
		all = append(all, n.Text, n.Title, n.Subtitle)
	}
	for _, t := range texts {
		if !strings.Contains(strings.Join(all, "\n"), t) {
			return false
		}
	}
	return true
}

func (f *fakeShell) toast() string {
	f.t.Helper()
	select {
	case s := <-f.toasts:
		return s
	case <-time.After(2 * time.Second):
		f.t.Fatal("no toast")
	}
	return ""
}

// fail answers a request with an error.
func (f *fakeShell) fail(m ui.Msg, why string) {
	f.t.Helper()
	if err := f.shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, Err: why}); err != nil {
		f.t.Fatal(err)
	}
}

// req is the app's next capability request, which must be for cap.
func (f *fakeShell) req(cap string) ui.Msg {
	f.t.Helper()
	select {
	case m := <-f.reqs:
		if m.Cap != cap {
			f.t.Fatalf("asked for %s %s, want %s", m.Cap, m.Args, cap)
		}
		return m
	case <-time.After(2 * time.Second):
		f.t.Fatalf("no %s", cap)
	}
	return ui.Msg{}
}

// answer answers an audio.play with the stream it started.
func (f *fakeShell) answer(m ui.Msg, stream string) {
	f.t.Helper()
	data, _ := json.Marshal(map[string]string{"id": stream})
	if err := f.shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: data}); err != nil {
		f.t.Fatal(err)
	}
}

// play answers an audio.play with the stream it started and waits for the
// app to take it.
func (f *fakeShell) play(m ui.Msg, stream string) {
	f.t.Helper()
	f.answer(m, stream)
	for got, end := "", time.Now().Add(2*time.Second); got != stream; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			f.t.Fatalf("stream %s was not taken", stream)
		}
		f.on(func() { got = f.p.stream })
	}
}

// on runs fn on the app's loop.
func (f *fakeShell) on(fn func()) {
	done := make(chan struct{})
	f.p.app.Post(func() { fn(); close(done) })
	<-done
}

// between plays a library track that ends, so the app starts the demo
// track after it: the request for that stream, not answered yet.
func (f *fakeShell) between() ui.Msg {
	f.t.Helper()
	f.on(func() {
		f.p.lib = []track{{MediaItem: ui.MediaItem{ID: "music:a.dsf", Title: "A"}}, {MediaItem: ui.MediaItem{ID: "demo:dawn", Title: "Dawn"}}}
		f.p.start([]int{0, 1}, 0)
	})
	f.play(f.req(ui.CapAudioPlay), "a1")
	f.on(func() { f.p.onAudio(streamEvent{ID: "a1", State: ui.PlayEnded}) })
	return f.req(ui.CapAudioPlay)
}

func (f *fakeShell) press(action string) {
	f.on(func() { f.p.action(sdk.ActionEvent{Screen: "now", Node: "toggle", Action: action}) })
}

// Stop or Pause pressed as one track ends and the queue starts the next
// (the two-second DSD64 sample on a slow emulator): the next track's
// stream was not there yet, the press was dropped, and the answer set it
// playing, on through the demo tracks. The press shows at once and is
// done to the stream that comes.
func TestPressBetweenTracks(t *testing.T) {
	for _, c := range []struct{ action, op, state string }{
		{ui.OpStop, ui.OpStop, ui.PlayStopped},
		{"toggle", ui.OpPause, ui.PlayPaused},
	} {
		t.Run(c.action, func(t *testing.T) {
			f := newFakeShell(t)
			dawn := f.between()
			f.press(c.action)
			f.play(dawn, "a2")
			var args ui.AudioControlArgs
			if err := json.Unmarshal(f.req(ui.CapAudioControl).Args, &args); err != nil || args.ID != "a2" || args.Op != c.op {
				t.Fatalf("sent %+v (%v), want %s to a2", args, err, c.op)
			}
			var state string
			f.on(func() { state = f.p.state })
			if state != c.state {
				t.Fatalf("state %s, want %s", state, c.state)
			}
		})
	}
}

// Stop and then Play before the next track's stream comes: the track Play
// starts plays, the Stop was for the one before it.
func TestPlayAfterStopBetweenTracks(t *testing.T) {
	f := newFakeShell(t)
	dawn := f.between()
	f.press(ui.OpStop)
	f.press("toggle")
	again := f.req(ui.CapAudioPlay)
	f.answer(dawn, "a2")
	f.play(again, "a3")
	select {
	case m := <-f.reqs:
		t.Fatalf("asked for %s %s after both answers", m.Cap, m.Args)
	case <-time.After(300 * time.Millisecond):
	}
	var state string
	f.on(func() { state = f.p.state })
	if state != ui.PlayPlaying {
		t.Fatalf("state %s, want playing", state)
	}
}

// A settings write that fails midway leaves the settings as they were.
func TestSettingsKeptWhole(t *testing.T) {
	p := &player{app: &sdk.App{DataDir: t.TempDir()}}
	p.loadSettings()
	p.set.ReplayGain = "album"
	p.saveSettings()
	p.set.DSD = "pcm"
	statefiletest.FailPast(t, 8, p.saveSettings)
	got := &player{app: p.app}
	if got.loadSettings(); got.set != (settings{ReplayGain: "album", DSD: "auto"}) {
		t.Fatalf("after a failed write: %+v", got.set)
	}
}

func twoTracks(f *fakeShell) {
	f.on(func() {
		f.p.lib = []track{
			{MediaItem: ui.MediaItem{ID: "music:a.flac", Title: "Morning", Artist: "Lin", LenMS: 200000}},
			{MediaItem: ui.MediaItem{ID: "music:b.flac", Title: "Evening", Artist: "Lin", LenMS: 180000}},
		}
	})
}

// A track pressed in a list (docs/22-developer-api.md §3.1): its
// now-playing page comes with the key, starting, before audiod has the
// sound going; the stream's answer then makes it say playing.
func TestPageBeforeSound(t *testing.T) {
	f := newFakeShell(t)
	twoTracks(f)
	f.on(func() { f.p.action(sdk.ActionEvent{Screen: "list", Node: "t:music:b.flac", Action: "play"}) })
	m := f.req(ui.CapAudioPlay)
	if s := f.page(ui.MsgPush, "now", "Evening", tr.T("Starting…")); !s.Busy {
		t.Error("the starting page is not busy")
	}
	f.play(m, "a1")
	if s := f.page(ui.MsgUpdate, "now", "Evening", tr.T("Playing")); s.Busy {
		t.Error("the playing page is still busy")
	}
}

// Next shows the next track as it asks for its sound. One that cannot
// start says why on its page, with a toast, and the user stays there
// with Play to try again; the track it was to replace, still sounding,
// is stopped with it.
func TestNextFails(t *testing.T) {
	f := newFakeShell(t)
	twoTracks(f)
	f.on(func() { f.p.start([]int{0, 1}, 0) })
	f.play(f.req(ui.CapAudioPlay), "a1")
	f.press("next")
	m := f.req(ui.CapAudioPlay)
	f.page(ui.MsgUpdate, "now", "Evening", tr.T("Starting…"))
	f.fail(m, "no media")
	var args ui.AudioControlArgs
	if err := json.Unmarshal(f.req(ui.CapAudioControl).Args, &args); err != nil || args.ID != "a1" || args.Op != ui.OpStop {
		t.Errorf("sent %+v (%v), want a1 stopped", args, err)
	}
	if s := f.page(ui.MsgUpdate, "now", "Evening", tr.T("Cannot play: %s", "no media"), tr.T("Play")); s.Busy {
		t.Error("the failed page is still busy")
	}
	if got := f.toast(); got != tr.T("Cannot play: %s", "no media") {
		t.Errorf("toast %q", got)
	}
}

// The queue moving on by itself shows the next track as it asks for
// its sound, as a key does.
func TestQueueShowsNext(t *testing.T) {
	f := newFakeShell(t)
	dawn := f.between()
	f.page(ui.MsgUpdate, "now", "Dawn", tr.T("Starting…"))
	f.play(dawn, "a2")
	f.page(ui.MsgUpdate, "now", "Dawn", tr.T("Playing"))
}

// Pause and Play show at once; audiod refusing one puts back what was
// shown, saying why.
func TestPauseShowsAtOnce(t *testing.T) {
	f := newFakeShell(t)
	twoTracks(f)
	f.on(func() { f.p.start([]int{0, 1}, 0) })
	f.play(f.req(ui.CapAudioPlay), "a1")
	f.press("toggle")
	m := f.req(ui.CapAudioControl)
	f.page(ui.MsgUpdate, "now", tr.T("Playback paused"), tr.T("Play"))
	f.fail(m, "no stream a1")
	f.page(ui.MsgUpdate, "now", tr.T("Playing"), tr.T("Pause"))
	if got := f.toast(); !strings.Contains(got, "no stream a1") {
		t.Errorf("toast %q", got)
	}
}
