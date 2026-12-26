package main

import (
	"encoding/json"
	"io/fs"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/sdk/sdktest"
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
	a, conn := sdktest.New(t)
	shell := wire.New(conn)
	t.Cleanup(func() { shell.Close() })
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

// diskFull makes the app's writes fail for want of space, as on a full
// disk. writeFile is wrapped once, before any test starts an app.
var diskFull atomic.Bool

func init() {
	write := writeFile
	writeFile = func(p string, data []byte, perm fs.FileMode) error {
		if diskFull.Load() {
			return &fs.PathError{Op: "write", Path: p, Err: syscall.ENOSPC}
		}
		return write(p, data, perm)
	}
}

// A setting the full disk did not let the app keep has the system say so
// (storage.full): its sentence, nothing more once its dialog said it, the
// app's own sentence where the system cannot say; the setting stays in
// force. Once there is room the next change writes it. Before, the error
// went to the log only.
func TestSettingsNotKeptStorageFull(t *testing.T) {
	const said = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again."
	own := tr.T("The phone's storage is full, so the change was not saved. Free some space in Settings › My device › Storage, then try again.")
	dir := t.TempDir()
	t.Setenv("PHONE_DATA_DIR", dir)
	diskFull.Store(true)
	t.Cleanup(func() { diskFull.Store(false) })
	f := newFakeShell(t)
	if err := f.shell.Send(ui.Msg{T: ui.MsgAction, ScreenID: "list", Action: "settings"}); err != nil {
		t.Fatal(err)
	}
	f.page(ui.MsgPush, "settings")
	// change presses → on the ReplayGain row; answer answers the
	// storage.full it asks for (nil: it must not ask). The toasts are those
	// before the page shows the change.
	change := func(answer func(ui.Msg)) (toasts []string) {
		t.Helper()
		if err := f.shell.Send(ui.Msg{T: ui.MsgAction, ScreenID: "settings", Node: "replaygain", Action: "step-next"}); err != nil {
			t.Fatal(err)
		}
		if answer != nil {
			answer(f.req(ui.CapStorageFull))
		}
		f.page(ui.MsgUpdate, "settings")
		for {
			select {
			case s := <-f.toasts:
				toasts = append(toasts, s)
			default:
				return toasts
			}
		}
	}
	tell := func(res ui.StorageFullRes) func(ui.Msg) {
		return func(m ui.Msg) {
			data, _ := json.Marshal(res)
			if err := f.shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: data}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := change(tell(ui.StorageFullRes{Text: said})); len(got) != 1 || got[0] != said {
		t.Errorf("the system's sentence: toasts %q", got)
	}
	if got := change(tell(ui.StorageFullRes{Shown: true, Text: said})); len(got) != 0 {
		t.Errorf("the dialog shown: toasts %q", got)
	}
	if got := change(func(m ui.Msg) { f.fail(m, `unknown capability "storage.full"`) }); len(got) != 1 || got[0] != own {
		t.Errorf("an older system: toasts %q, want %q", got, own)
	}
	var gain string
	f.on(func() { gain = f.p.set.ReplayGain })
	if gain != "" {
		t.Fatalf("ReplayGain %q after three changes, want off", gain)
	}
	diskFull.Store(false)
	if got := change(nil); len(got) != 0 {
		t.Errorf("with room: toasts %q", got)
	}
	kept := &player{app: &sdk.App{DataDir: dir}}
	if kept.loadSettings(); kept.set.ReplayGain != "track" {
		t.Fatalf("kept %+v, want ReplayGain track", kept.set)
	}
}

// choiceRow checks that row id of s is a choice row (22-developer-api.md
// §9.7) of the values whose actions are ids and labels labels, the one at
// in in force (its subtitle, its action checked), none primary; it gives
// the IDs of its hidden actions by their keys.
func choiceRow(t *testing.T, s ui.Screen, id string, ids, labels []string, in int) map[string]string {
	t.Helper()
	for _, n := range s.Body {
		if n.ID != id {
			continue
		}
		var got []string
		keys := map[string]string{}
		for _, a := range n.Actions {
			if a.Hidden {
				keys[a.Key] = a.ID
				continue
			}
			got = append(got, a.ID+" "+a.Label+map[bool]string{true: " checked"}[a.Checked]+map[bool]string{true: " primary"}[a.Primary])
		}
		var want []string
		for i := range ids {
			want = append(want, ids[i]+" "+labels[i]+map[bool]string{true: " checked"}[i == in])
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") || n.Subtitle != labels[in] {
			t.Fatalf("%s: actions\n%s\nsubtitle %q; want actions\n%s\nsubtitle %q", id, strings.Join(got, "\n"), n.Subtitle, strings.Join(want, "\n"), labels[in])
		}
		return keys
	}
	t.Fatalf("no row %s on %s", id, s.ID)
	return nil
}

// The playback settings are choice rows: OK lists a row's values beside
// it, on the one in force, and ← → step to the value after or before it,
// round from either end; the value chosen either way goes to audiod and is
// kept at once. Before, OK stepped to the next value, ← left the page and
// → did nothing.
func TestPlaybackSettingsAreChoiceRows(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PHONE_DATA_DIR", dir)
	f := newFakeShell(t)
	f.on(func() { f.p.set, f.p.stream = settings{ReplayGain: "album", DSD: "auto"}, "s1" })
	if err := f.shell.Send(ui.Msg{T: ui.MsgAction, ScreenID: "list", Action: "settings"}); err != nil {
		t.Fatal(err)
	}
	gainIDs, gain := []string{"replaygain:", "replaygain:track", "replaygain:album"}, []string{tr.T("Off"), tr.T("Track gain"), tr.T("Album gain")}
	dsdIDs, dsd := []string{"dsd:auto", "dsd:dop", "dsd:pcm"}, []string{tr.T("Native DSD, else PCM"), tr.T("DoP (DSD over PCM)"), tr.T("Always PCM")}
	s := f.page(ui.MsgPush, "settings")
	keys := choiceRow(t, s, "replaygain", gainIDs, gain, 2)
	if keys["right"] == "" || keys["left"] == "" || keys["right"] == keys["left"] {
		t.Fatalf("ReplayGain's keys %v, want → and ←", keys)
	}
	choiceRow(t, s, "dsd", dsdIDs, dsd, 0)
	// act sends the action of row node and gives what the app has audiod do.
	act := func(node, action string) ui.AudioControlArgs {
		t.Helper()
		if err := f.shell.Send(ui.Msg{T: ui.MsgAction, ScreenID: "settings", Node: node, Action: action}); err != nil {
			t.Fatal(err)
		}
		var args ui.AudioControlArgs
		if err := json.Unmarshal(f.req(ui.CapAudioControl).Args, &args); err != nil {
			t.Fatal(err)
		}
		return args
	}
	if got := act("dsd", "dsd:pcm"); got.ID != "s1" || got.Op != ui.OpOptions || got.DSD != "pcm" {
		t.Fatalf("DSD chosen: sent %+v", got)
	}
	choiceRow(t, f.page(ui.MsgUpdate, "settings"), "dsd", dsdIDs, dsd, 2)
	for _, c := range []struct {
		key, want string
		in        int
	}{{"right", "", 0}, {"left", "album", 2}, {"left", "track", 1}} {
		if got := act("replaygain", keys[c.key]); got.Op != ui.OpQueue || got.ReplayGain != c.want {
			t.Fatalf("ReplayGain %s: sent %+v, want ReplayGain %q", c.key, got, c.want)
		}
		choiceRow(t, f.page(ui.MsgUpdate, "settings"), "replaygain", gainIDs, gain, c.in)
	}
	kept := &player{app: &sdk.App{DataDir: dir}}
	if kept.loadSettings(); kept.set != (settings{ReplayGain: "track", DSD: "pcm"}) {
		t.Fatalf("kept %+v, want ReplayGain track and DSD pcm", kept.set)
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

// clockOf is the now-playing page's clock.
func clockOf(s ui.Screen) string {
	for _, n := range s.Body {
		if n.Kind == ui.KindProgress {
			return n.Trailing
		}
	}
	return ""
}

// While audiod's sound waits for its decoder (ffmpeg starting in its
// sandbox on a loaded phone, or behind), as the stream's answer and its
// events say, the now-playing page says so where it says playing, the
// clock where the sound is; then playing again as the sound goes on, and
// paused when paused. It said playing under a clock that stood still.
func TestBufferingShown(t *testing.T) {
	f := newFakeShell(t)
	twoTracks(f)
	f.on(func() { f.p.start([]int{0, 1}, 0) })
	send := func(m ui.Msg) {
		t.Helper()
		if err := f.shell.Send(m); err != nil {
			t.Fatal(err)
		}
	}
	m := f.req(ui.CapAudioPlay)
	send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: []byte(`{"id":"a1","state":"playing","pos_ms":0,"len_ms":200000,"buffering":true}`)})
	stream := func(raw string) {
		var e streamEvent
		if err := json.Unmarshal([]byte(raw), &e); err != nil {
			t.Fatal(err)
		}
		f.on(func() { f.p.onAudio(e) })
	}
	for _, c := range []struct {
		event, status, clock string
	}{
		{"", tr.T("Buffering…"), "0:00 / 3:20"},
		{`{"id":"a1","state":"playing","pos_ms":1000,"len_ms":200000}`, tr.T("Playing"), "0:01 / 3:20"},
		{`{"id":"a1","state":"playing","pos_ms":5000,"len_ms":200000,"buffering":true}`, tr.T("Buffering…"), "0:05 / 3:20"},
	} {
		if c.event != "" {
			stream(c.event)
		}
		if s := f.page(ui.MsgUpdate, "now", "Morning", c.status); clockOf(s) != c.clock {
			t.Errorf("saying %q the page's clock is %q, want %q", c.status, clockOf(s), c.clock)
		}
	}
	f.press("toggle")
	f.req(ui.CapAudioControl)
	if s := f.page(ui.MsgUpdate, "now", tr.T("Playback paused")); shows(s, tr.T("Buffering…")) {
		t.Error("paused, the page says buffering")
	}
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
