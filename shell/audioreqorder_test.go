package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// lateRequests is phone-audiod as far as the apps' plays, opens and
// routes, the Shell's route and the streams' controls go, busy for a
// moment with one of them: it answers that one late and does it only
// then, the others at once, each on a goroutine of its own as wire.Serve
// runs them. As audiod it plays one media stream at a time, a new one
// ending the one before. late: that one ("play demo:night", "play track
// music:a.mid loop", "open Snake sounds", "record memo", "route speaker",
// "pause a1"); got: the requests
// in the order it did them; streams: by ID, numbered on as it opens them;
// route: the calls'.
type lateRequests struct {
	mu      sync.Mutex
	late    string
	got     []string
	streams map[string]audio.Stream
	route   string
	// run: the run its streams' IDs end in, as audiod's do, and its state
	// names ("" none, as an audiod before runs); hold: if set, the late
	// one waits until it is closed rather than 300 ms, and closes held as
	// it starts to wait; subs: the connections subscribed to its events.
	run        string
	hold, held chan struct{}
	subs       []*wire.Conn
	// rings: if set, a play stream's open hands out a ring, as audiod's
	// does, kept here by the stream's ID (play reads them).
	rings map[string]*audio.RingBuf
}

func (f *lateRequests) handle(method string, params json.RawMessage) (any, error) {
	if method == svc.AudioState {
		f.mu.Lock()
		defer f.mu.Unlock()
		return map[string]string{"run": f.run}, nil
	}
	var a struct {
		ID, Op, App, Name, Category, Source, Dir, Route string

		Track *struct{ Media string }
		Loop  bool
	}
	if err := json.Unmarshal(params, &a); err != nil {
		return nil, err
	}
	var req string
	switch method {
	case svc.AudioPlay:
		req = "play " + a.Source
		if a.Track != nil {
			req = "play track " + a.Track.Media + map[bool]string{true: " loop"}[a.Loop]
		}
	case svc.AudioOpen:
		req = map[string]string{svc.AudioDirPlay: "open", svc.AudioDirRecord: "record"}[a.Dir] + " " + a.Name
	case svc.AudioRoute:
		req = "route " + a.Route
	case svc.AudioControl:
		req = a.Op + " " + a.ID
	default:
		return nil, errors.New("not in this test")
	}
	f.mu.Lock()
	late, run := f.late == req, f.run
	if late {
		f.late = ""
	}
	f.mu.Unlock()
	switch {
	case late && f.hold != nil:
		close(f.held)
		<-f.hold
	case late:
		time.Sleep(300 * time.Millisecond)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, req)
	switch method {
	case svc.AudioRoute:
		f.route = a.Route
		return map[string]string{"route": a.Route}, nil
	case svc.AudioPlay, svc.AudioOpen:
		if a.Dir == svc.AudioDirRecord {
			a.Category = "record"
		}
		for id, s := range f.streams {
			if a.Category == audio.Media && s.Category == audio.Media {
				s.State = ui.PlayEnded
				f.streams[id] = s
			}
		}
		s := audio.Stream{ID: fmt.Sprintf("a%d", len(f.streams)+1), App: a.App, Name: a.Name, Category: a.Category, State: ui.PlayPlaying}
		if run != "" {
			s.ID += "." + run
		}
		f.streams[s.ID] = s
		if f.rings != nil && method == svc.AudioOpen && a.Dir == svc.AudioDirPlay {
			rf, err := audio.NewRingFile(s.ID, audio.Rate/5)
			if err != nil {
				return nil, err
			}
			ring, err := audio.MapRing(rf)
			if err != nil {
				rf.Close()
				return nil, err
			}
			f.rings[s.ID] = ring
			return wire.Files{Result: s, Files: []*os.File{rf}}, nil
		}
		return s, nil
	}
	s, ok := f.streams[a.ID]
	if !ok || s.State == ui.PlayEnded {
		return nil, fmt.Errorf("no stream %s", a.ID)
	}
	s.State = map[string]string{ui.OpPause: ui.PlayPaused, ui.OpResume: ui.PlayPlaying, ui.OpStop: ui.PlayEnded}[a.Op]
	f.streams[a.ID] = s
	return s, nil
}

// requests waits for audiod to have done n requests and returns them.
func (f *lateRequests) requests(t *testing.T, n int) []string {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		got := slices.Clone(f.got)
		f.mu.Unlock()
		if len(got) >= n {
			return got
		}
		if time.Now().After(end) {
			t.Fatalf("audiod got %q, want %d requests", got, n)
		}
	}
}

// play is audiod playing n samples from the ring of each stream that plays.
func (f *lateRequests) play(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	buf := make([]int16, n)
	for id, ring := range f.rings {
		if f.streams[id].State == ui.PlayPlaying {
			ring.Read(buf)
		}
	}
}

// state is a stream's state at audiod, or with "route" the calls' route.
func (f *lateRequests) state(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id == "route" {
		return f.route
	}
	return f.streams[id].State
}

// serve answers on sock, as audiod does on audiod.sock.
func (f *lateRequests) serve(t *testing.T, sock string) {
	t.Helper()
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close(); f.restart("") })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			conn := wire.New(nc)
			go wire.ServeConn(conn, func(method string, params json.RawMessage) (any, error) {
				if method != wire.Subscribe {
					return f.handle(method, params)
				}
				f.mu.Lock()
				defer f.mu.Unlock()
				f.subs = append(f.subs, conn)
				return map[string]bool{"ok": true}, nil
			})
		}
	}()
}

// restart is audiod dying as it answers what it holds and the next one
// starting on the socket phone-audiod.socket keeps: the connections to its
// events end, its streams with it, and what it answers from then on is of
// run.
func (f *lateRequests) restart(run string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, conn := range f.subs {
		conn.Close()
	}
	for id, s := range f.streams {
		s.State = ui.PlayEnded
		f.streams[id] = s
	}
	f.subs, f.run = nil, run
}

// audioReqCore is menuCore with f as its audiod and its streams known.
func audioReqCore(t *testing.T, f *lateRequests) *Core {
	t.Helper()
	c := menuCore(t)
	c.broker = &broker{c: c, clients: map[string]*wire.Client{}}
	c.streams = maps.Clone(f.streams)
	f.serve(t, filepath.Join(c.cfg.RunDir, svc.AudiodSock))
	return c
}

// appAsk is the app's request of capability cap; got has what it gets
// back: the stream's ID and state, the route, or the error.
func appAsk(c *Core, a *App, cap string, args any, got *[]string) {
	raw, _ := json.Marshal(args)
	c.broker.dispatchAudio(a, ui.Msg{Cap: cap, Args: raw}, func(v any, err error) {
		if w, ok := v.(withFiles); ok {
			closeFiles(w.files)
			v = w.data
		}
		if err != nil {
			*got = append(*got, err.Error())
			return
		}
		switch v := v.(type) {
		case audio.Stream:
			*got = append(*got, v.ID+" "+v.State)
		case map[string]string:
			*got = append(*got, v["route"])
		}
	})
}

// An app's plays, its streams' opens and its routes go to audiod in the
// order asked, however late audiod answers one: among themselves, with
// the app's controls and with the Shell's route once the call ended. The
// app gets the answers in that order. Before, each went from a goroutine
// of its own: of two quick plays the first could reach audiod last and
// end the second (one media stream at a time), and of two presses of the
// speaker the first could leave the call on it.
func TestAudioRequestsInOrder(t *testing.T) {
	music := audio.Stream{ID: "a1", App: "com.phone.music", Name: "Dawn", Category: audio.Media, State: ui.PlayPlaying}
	player, dialer := &App{M: &Manifest{ID: music.App}}, &App{M: &Manifest{ID: appDialer}}
	play := func(id string) func(*Core, *[]string) {
		return func(c *Core, got *[]string) { appAsk(c, player, ui.CapAudioPlay, ui.AudioPlayArgs{Media: id}, got) }
	}
	open := func(c *Core, got *[]string) {
		appAsk(c, player, ui.CapAudioStream, ui.AudioOpenArgs{Name: "Snake sounds"}, got)
	}
	control := func(req string) func(*Core, *[]string) {
		return func(c *Core, got *[]string) { appControl(c, player, req, got) }
	}
	route := func(r string) func(*Core, *[]string) {
		return func(c *Core, got *[]string) { appAsk(c, dialer, ui.CapAudioRoute, ui.AudioRouteArgs{Route: r}, got) }
	}
	callEnds := func(c *Core, _ *[]string) { c.callAudioBack() }
	for _, tc := range []struct {
		name string
		// do: in order, the requests; late: the one audiod answers late;
		// want: the requests it gets; replies: what the app gets back;
		// end: each stream's state at audiod, and the calls' route; heard:
		// the route the Shell has the call on, if it follows.
		do            []func(*Core, *[]string)
		late          string
		want, replies []string
		end           map[string]string
		heard         string
	}{
		{"two quick plays", []func(*Core, *[]string){play("demo:night"), play("demo:rain")}, "play demo:night",
			[]string{"play demo:night", "play demo:rain"}, []string{"a2 playing", "a3 playing"},
			map[string]string{"a2": ui.PlayEnded, "a3": ui.PlayPlaying}, ""},
		{"a play, then a stream's open", []func(*Core, *[]string){play("demo:night"), open}, "play demo:night",
			[]string{"play demo:night", "open Snake sounds"}, []string{"a2 playing", "a3 playing"},
			map[string]string{"a2": ui.PlayEnded, "a3": ui.PlayPlaying}, ""},
		{"a stream's open, then a play", []func(*Core, *[]string){open, play("demo:night")}, "open Snake sounds",
			[]string{"open Snake sounds", "play demo:night"}, []string{"a2 playing", "a3 playing"},
			map[string]string{"a2": ui.PlayEnded, "a3": ui.PlayPlaying}, ""},
		{"the app's pause, then a play", []func(*Core, *[]string){control("pause a1"), play("demo:night")}, "pause a1",
			[]string{"pause a1", "play demo:night"}, []string{ui.PlayPaused, "a2 playing"},
			map[string]string{"a1": ui.PlayEnded, "a2": ui.PlayPlaying}, ""},
		{"two quick presses of the speaker", []func(*Core, *[]string){route(ui.RouteSpeaker), route(ui.RouteEarpiece)}, "route speaker",
			[]string{"route speaker", "route earpiece"}, []string{ui.RouteSpeaker, ui.RouteEarpiece},
			map[string]string{"route": ui.RouteEarpiece}, ui.RouteEarpiece},
		{"the speaker, then the call's end", []func(*Core, *[]string){route(ui.RouteSpeaker), callEnds}, "route speaker",
			[]string{"route speaker", "route earpiece"}, []string{ui.RouteSpeaker},
			map[string]string{"route": ui.RouteEarpiece}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &lateRequests{late: tc.late, streams: map[string]audio.Stream{music.ID: music}}
			c := audioReqCore(t, f)
			c.audioUp = true
			c.cells = map[string]ui.TelCall{"1": {ID: "1", State: "active"}}
			var replies []string
			for _, do := range tc.do {
				do(c, &replies)
			}
			if got := f.requests(t, len(tc.want)); !slices.Equal(got, tc.want) {
				t.Fatalf("audiod got %q; want %q", got, tc.want)
			}
			runJobsUntil(t, c, func() bool { return len(replies) >= len(tc.replies) && len(c.mediaAsked) == 0 },
				func() string { return fmt.Sprintf("the app got %q; the Shell has %v asked", replies, c.mediaAsked) })
			if !slices.Equal(replies, tc.replies) {
				t.Errorf("the app got %q; want %q", replies, tc.replies)
			}
			for id, want := range tc.end {
				if got := f.state(id); got != want {
					t.Errorf("audiod ends with %s %s; want %s", id, got, want)
				}
			}
			if tc.heard != "" && c.callTouch.route != tc.heard {
				t.Errorf("the Shell has the call on the %q; want %q", c.callTouch.route, tc.heard)
			}
		})
	}
}

// An app that leaves the foreground while audiod has not yet opened its
// recording does not record in the background: the recording audiod opens
// late is stopped, and the app gets the refusal it would get asking then.
// Before, stopRecording found no stream to stop as the app left, and the
// recording went on.
func TestRecordingOpenedAsTheAppLeaves(t *testing.T) {
	f := &lateRequests{late: "record memo", streams: map[string]audio.Stream{}}
	c := audioReqCore(t, f)
	recorder := &App{M: &Manifest{ID: "com.phone.recorder"}}
	c.fg = recorder
	var replies []string
	appAsk(c, recorder, ui.CapAudioRecord, ui.AudioOpenArgs{Name: "memo"}, &replies)
	c.setForeground(nil)
	runJobsUntil(t, c, func() bool { return len(replies) > 0 }, func() string { return "the app got no answer" })
	if want := []string{errNoRecording.Error()}; !slices.Equal(replies, want) {
		t.Fatalf("the app got %q; want %q", replies, want)
	}
	if got, want := f.requests(t, 2), []string{"record memo", "stop a1"}; !slices.Equal(got, want) {
		t.Fatalf("audiod got %q; want %q", got, want)
	}
	if s := f.state("a1"); s != ui.PlayEnded {
		t.Errorf("audiod ends with the recording %s; want it ended", s)
	}
}

// restartingAudiod is phone-audiod behind phone-audiod.socket, which keeps
// the socket while the process restarts: die ends a run (its connections
// close) and the next run takes the connections made from then on. Every
// run numbers its streams from a1, takes subscriptions, tells its number
// (state) and does each control at once, but run 1 holds the control hold
// ("pause a1") until it dies (held: closed as it gets it). got: each run's
// controls, in order; subs: its subscriptions.
type restartingAudiod struct {
	mu    sync.Mutex
	app   string // the streams'
	hold  string
	run   int
	conns []net.Conn
	held  chan struct{}
	dead  chan struct{}
	got   map[int][]string
	subs  map[int]int
}

func startRestartingAudiod(t *testing.T, sock, app, hold string) *restartingAudiod {
	t.Helper()
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f := &restartingAudiod{app: app, hold: hold, run: 1, held: make(chan struct{}), dead: make(chan struct{}),
		got: map[int][]string{}, subs: map[int]int{}}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			run := f.run
			f.conns = append(f.conns, nc)
			f.mu.Unlock()
			go wire.ServeConn(wire.New(nc), func(method string, params json.RawMessage) (any, error) {
				return f.handle(run, method, params)
			})
		}
	}()
	t.Cleanup(func() { ln.Close(); f.die() })
	return f
}

func (f *restartingAudiod) handle(run int, method string, params json.RawMessage) (any, error) {
	switch method {
	case wire.Subscribe:
		f.mu.Lock()
		f.subs[run]++
		f.mu.Unlock()
		return map[string]bool{"ok": true}, nil
	case svc.AudioState:
		return map[string]int{"run": run}, nil
	case svc.AudioControl:
	default:
		return nil, errors.New("not in this test")
	}
	var a struct{ ID, Op string }
	if err := json.Unmarshal(params, &a); err != nil {
		return nil, err
	}
	req := a.Op + " " + a.ID
	if run == 1 && req == f.hold {
		close(f.held)
		<-f.dead
		return nil, errors.New("gone")
	}
	f.mu.Lock()
	f.got[run] = append(f.got[run], req)
	f.mu.Unlock()
	state := map[string]string{ui.OpPause: ui.PlayPaused, ui.OpResume: ui.PlayPlaying, ui.OpStop: ui.PlayEnded}[a.Op]
	return audio.Stream{ID: a.ID, App: f.app, Category: audio.Media, State: state}, nil
}

// die ends the run: its connections close, and the next run takes the
// connections made from now on.
func (f *restartingAudiod) die() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, nc := range f.conns {
		nc.Close()
	}
	f.conns = nil
	if f.run == 1 {
		close(f.dead)
	}
	f.run++
}

func (f *restartingAudiod) controls(run int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.got[run])
}

func (f *restartingAudiod) subscribed(run int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.subs[run] > 0
}

// A request about a stream that waited on controlW (the app's, the
// Shell's) never reaches the audiod started after the stream's own died,
// whose stream of the same number is another: neither one queued behind a
// request the dying audiod held, nor one asked after it died but before
// the Shell heard, the broker on to the next audiod already. Both are
// refused as audiod refuses a stream it has not got; a stream of the
// audiod that runs is controlled as before. Before, both reached the next
// audiod.
func TestStreamRequestsAfterAudiodRestart(t *testing.T) {
	music := audio.Stream{ID: "a1", App: "com.phone.music", Name: "Dawn", Category: audio.Media, State: ui.PlayPlaying}
	app := &App{M: &Manifest{ID: music.App}}
	const gone = "no stream a1: audiod restarted"
	start := func(t *testing.T, hold string) (*Core, *restartingAudiod) {
		t.Helper()
		c := menuCore(t)
		c.broker = &broker{c: c, clients: map[string]*wire.Client{}}
		f := startRestartingAudiod(t, filepath.Join(c.cfg.RunDir, svc.AudiodSock), music.App, hold)
		c.startAudio()
		t.Cleanup(func() { c.stopping.Store(true) })
		runJobsUntil(t, c, func() bool { return c.audioUp }, func() string { return "the Shell did not subscribe" })
		c.streams = map[string]audio.Stream{music.ID: music}
		return c, f
	}
	answers := func(t *testing.T, c *Core, n int, got *[]string) {
		t.Helper()
		runJobsUntil(t, c, func() bool { return len(*got) >= n }, func() string { return fmt.Sprintf("got %q", *got) })
	}

	t.Run("queued behind a request the dying audiod held", func(t *testing.T) {
		c, f := start(t, "pause a1")
		var replies, shell []string
		appControl(c, app, "pause a1", &replies)
		select {
		case <-f.held:
		case <-time.After(10 * time.Second):
			t.Fatal("audiod got no pause")
		}
		appControl(c, app, "stop a1", &replies)
		c.controlAudio(music.ID, ui.OpStop, func(err error) { shell = append(shell, fmt.Sprint(err)) })
		f.die()
		answers(t, c, 2, &replies)
		answers(t, c, 1, &shell)
		if replies[1] != gone || shell[0] != gone {
			t.Errorf("the app got %q, the Shell %q; want %q", replies[1:], shell, gone)
		}
		if got := f.controls(2); len(got) > 0 {
			t.Errorf("the next audiod got %q", got)
		}
		lost := false
		runJobsUntil(t, c, func() bool { lost = lost || !c.audioUp; return lost && c.audioUp },
			func() string { return "the Shell did not take in audiod's restart" })
		c.streams = map[string]audio.Stream{music.ID: music}
		appControl(c, app, "pause a1", &replies)
		answers(t, c, 3, &replies)
		if got, want := f.controls(2), []string{"pause a1"}; !slices.Equal(got, want) || replies[2] != ui.PlayPaused {
			t.Errorf("the audiod that runs got %q, the app %q; want %q, %q", got, replies[2], want, ui.PlayPaused)
		}
	})

	t.Run("asked after audiod died, before the Shell heard", func(t *testing.T) {
		c, f := start(t, "")
		var replies []string
		appControl(c, app, "pause a1", &replies)
		answers(t, c, 1, &replies)
		f.die()
		// Its subscription to the next run: it has seen this one go, the
		// loop not yet told.
		for end := time.Now().Add(10 * time.Second); !f.subscribed(2); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the Shell did not subscribe to the next audiod")
			}
		}
		var st struct{ Run int }
		for end := time.Now().Add(10 * time.Second); st.Run != 2; {
			_ = c.broker.rpc(svc.Audiod, svc.AudioState, nil, &st)
			if time.Now().After(end) {
				t.Fatal("the broker did not reach the next audiod")
			}
		}
		appControl(c, app, "stop a1", &replies)
		answers(t, c, 2, &replies)
		if replies[1] != gone {
			t.Errorf("the app got %q; want %q", replies[1], gone)
		}
		if got := f.controls(2); len(got) > 0 {
			t.Errorf("the next audiod got %q", got)
		}
	})
}

// subscribedCore is audioReqCore subscribed to f's events, as the Shell is
// to audiod's, and up.
func subscribedCore(t *testing.T, f *lateRequests) *Core {
	t.Helper()
	c := audioReqCore(t, f)
	c.startAudio()
	t.Cleanup(func() { c.stopping.Store(true) })
	runJobsUntil(t, c, func() bool { return c.audioUp }, func() string { return "the Shell did not subscribe" })
	return c
}

// audiodGone is f's audiod dying, the next one (run2) starting, and the
// Shell hearing the first go.
func audiodGone(t *testing.T, c *Core, f *lateRequests) {
	t.Helper()
	f.restart("run2")
	runJobsUntil(t, c, func() bool { return !c.audioUp }, func() string { return "the Shell did not hear audiod go" })
}

// A stream audiod started as it died, its answer reaching the Shell after
// the Shell heard it go, went with it: the Shell keeps no such stream, the
// app is told audiod restarted, and a lasting system sound (the ringtone)
// starts again on the next audiod. A stream the next audiod started is the
// Shell's once the Shell heard the last one go; before, the Shell could
// tell no app of its end, and stops it there. Before, the Shell kept the
// stream of the audiod that died (an app shown playing, the microphone
// shown on, a ringtone the next audiod never played), and the next one's
// played on with no one to stop it.
func TestStreamOfAGoneAudiod(t *testing.T) {
	music := audio.Stream{ID: "a1.run1", App: "com.phone.music", Name: "Dawn", Category: audio.Media, State: ui.PlayPlaying}
	player, recorder := &App{M: &Manifest{ID: music.App}}, &App{M: &Manifest{ID: "com.phone.recorder"}}
	play := func(c *Core, got *[]string) {
		appAsk(c, player, ui.CapAudioPlay, ui.AudioPlayArgs{Media: "demo:night"}, got)
	}
	open := func(c *Core, got *[]string) {
		appAsk(c, player, ui.CapAudioStream, ui.AudioOpenArgs{Name: "Snake sounds"}, got)
	}
	record := func(c *Core, got *[]string) {
		c.fg = recorder
		appAsk(c, recorder, ui.CapAudioRecord, ui.AudioOpenArgs{Name: "memo"}, got)
	}
	const gone = "audiod restarted"
	hold := func() *lateRequests {
		return &lateRequests{run: "run1", streams: map[string]audio.Stream{music.ID: music}, hold: make(chan struct{}), held: make(chan struct{})}
	}
	waitHeld := func(t *testing.T, f *lateRequests) {
		t.Helper()
		select {
		case <-f.held:
		case <-time.After(10 * time.Second):
			t.Fatal("audiod did not get the request it dies holding")
		}
	}
	for _, tc := range []struct {
		name string
		do   func(*Core, *[]string)
		late string
		// when: "held", audiod dies holding the request, its answer
		// reaching the Shell after the Shell heard it go; "after", asked
		// once the Shell heard it go; "unheard", asked as the next one
		// runs, the Shell not yet told. want: the requests audiod gets;
		// replies: what the app gets back; kept: the streams the Shell
		// has; end: each stream's state at audiod.
		when                string
		want, replies, kept []string
		end                 map[string]string
	}{
		{"a play the dying audiod answered", play, "play demo:night", "held",
			[]string{"play demo:night"}, []string{gone}, nil, nil},
		{"an open the dying audiod answered", open, "open Snake sounds", "held",
			[]string{"open Snake sounds"}, []string{gone}, nil, nil},
		{"a recording the dying audiod opened", record, "record memo", "held",
			[]string{"record memo"}, []string{gone}, nil, nil},
		{"a play the next audiod answered before the Shell heard the last go", play, "", "unheard",
			[]string{"play demo:night", "stop a2.run2"}, []string{gone}, []string{music.ID}, map[string]string{"a2.run2": ui.PlayEnded}},
		{"a play the next audiod answered once the Shell heard the last go", play, "", "after",
			[]string{"play demo:night"}, []string{"a2.run2 playing"}, []string{"a2.run2"}, map[string]string{"a2.run2": ui.PlayPlaying}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := hold()
			f.late = tc.late
			c := subscribedCore(t, f)
			var replies []string
			switch tc.when {
			case "held":
				tc.do(c, &replies)
				waitHeld(t, f)
				audiodGone(t, c, f)
				close(f.hold)
			case "after":
				audiodGone(t, c, f)
				tc.do(c, &replies)
			case "unheard":
				f.mu.Lock()
				f.run = "run2"
				f.mu.Unlock()
				tc.do(c, &replies)
			}
			runJobsUntil(t, c, func() bool { return len(replies) > 0 }, func() string { return "the app got no answer" })
			if !slices.Equal(replies, tc.replies) {
				t.Errorf("the app got %q; want %q", replies, tc.replies)
			}
			if got := f.requests(t, len(tc.want)); !slices.Equal(got, tc.want) {
				t.Fatalf("audiod got %q; want %q", got, tc.want)
			}
			if got := slices.Sorted(maps.Keys(c.streams)); !slices.Equal(got, tc.kept) {
				t.Errorf("the Shell has the streams %q; want %q", got, tc.kept)
			}
			for id, want := range tc.end {
				if got := f.state(id); got != want {
					t.Errorf("audiod ends with %s %s; want %s", id, got, want)
				}
			}
		})
	}

	t.Run("a ringtone the dying audiod answered", func(t *testing.T) {
		f := hold()
		f.late = "play tone:ringtone"
		c := subscribedCore(t, f)
		c.sound("ring:1", "ringtone", audio.Ring)
		waitHeld(t, f)
		audiodGone(t, c, f)
		close(f.hold)
		runJobsUntil(t, c, func() bool { return strings.HasSuffix(c.sysStream["ring:1"], ".run2") },
			func() string {
				return fmt.Sprintf("the ringtone plays as %q; want it started again on the next audiod", c.sysStream["ring:1"])
			})
		if got, want := f.requests(t, 2), []string{"play tone:ringtone", "play tone:ringtone"}; !slices.Equal(got, want) {
			t.Errorf("audiod got %q; want %q", got, want)
		}
	})
}
