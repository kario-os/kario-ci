package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// lateControls is phone-audiod as far as the streams' pause, resume and
// stop and the output picks go, busy for a moment with one of them: it
// answers that one late and does it only then, the others at once, each
// request on a goroutine of its own as wire.Serve runs them. late: that
// one ("pause a1"); got: the requests in the order audiod did them;
// state: each stream's state (none: audiod refuses it) and, as "output",
// the output picked.
type lateControls struct {
	mu    sync.Mutex
	late  string
	got   []string
	state map[string]string
}

func (f *lateControls) handle(method string, params json.RawMessage) (any, error) {
	var a struct{ ID, Op string }
	if err := json.Unmarshal(params, &a); err != nil {
		return nil, err
	}
	switch method {
	case svc.AudioOutputPick:
		a.Op = "pick"
	case svc.AudioControl:
	default:
		return nil, errors.New("not in this test")
	}
	req := a.Op + " " + a.ID
	f.mu.Lock()
	late := f.late == req
	if late {
		f.late = ""
	}
	f.mu.Unlock()
	if late {
		time.Sleep(300 * time.Millisecond)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, req)
	switch {
	case a.Op == "pick":
		f.state["output"] = a.ID
		return outputsView{Decision: route.Decision{Media: a.ID, Picked: a.ID}}, nil
	case f.state[a.ID] == "" || f.state[a.ID] == ui.PlayEnded:
		return nil, fmt.Errorf("no stream %s", a.ID)
	}
	f.state[a.ID] = map[string]string{ui.OpPause: ui.PlayPaused, ui.OpResume: ui.PlayPlaying, ui.OpStop: ui.PlayEnded}[a.Op]
	return audio.Stream{ID: a.ID, State: f.state[a.ID]}, nil
}

// requests waits for audiod to have done n requests and returns them.
func (f *lateControls) requests(t *testing.T, n int) []string {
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

// choose runs the entry of a menu labelled label.
func choose(t *testing.T, entries []menuEntry, label string) {
	t.Helper()
	var labels []string
	for _, e := range entries {
		if e.label == label {
			e.run()
			return
		}
		labels = append(labels, e.label)
	}
	t.Fatalf("no %q in the menu %q", label, labels)
}

// Two quick presses of play / pause (the headset's, the system menu's
// entry) reach audiod in the order pressed and leave the music in the
// state of the last, however late audiod answers the first; so do the
// ringtone's stop and two quick choices in the output picker, and a stop
// audiod refuses (its stream gone) does not hold up the next request.
// Once audiod has answered, the Shell goes by audiod's word on the
// stream again. Before, each went from a goroutine of its own, and a
// press before audiod's word on the one before asked for the same again.
func TestMediaControlsInOrder(t *testing.T) {
	speaker := route.Output{ID: route.Speaker, Kind: route.Speaker, Key: route.Speaker}
	dac := route.Output{ID: "usb:1", Kind: route.USB, Name: "KA3", HWVolume: true, Key: "usb:2972:0047"}
	music := audio.Stream{ID: "a1", App: "com.phone.music", Name: "Dawn", Category: audio.Media, State: ui.PlayPlaying}
	playpause := func(c *Core) { c.mediaKey(KeyPlayPause) }
	for _, tc := range []struct {
		name string
		do   func(*testing.T, *Core)
		// late: the request audiod answers late; want: the requests it
		// gets; end: what it ends with.
		late string
		want []string
		end  map[string]string
	}{
		{"two quick presses of play / pause", func(_ *testing.T, c *Core) { playpause(c); playpause(c) },
			"pause a1", []string{"pause a1", "resume a1"}, map[string]string{"a1": ui.PlayPlaying}},
		{"the system menu's entry between two presses", func(t *testing.T, c *Core) {
			playpause(c)
			choose(t, c.globalEntries(), tr.T("Resume “%s”", music.Name))
			playpause(c)
		}, "pause a1", []string{"pause a1", "resume a1", "pause a1"}, map[string]string{"a1": ui.PlayPaused}},
		{"a volume key silencing the ringtone, then play / pause", func(_ *testing.T, c *Core) {
			c.sysWant, c.sysStream = map[string]bool{"ring:1": true}, map[string]string{"ring:1": "r1"}
			c.volumeKey(false)
			playpause(c)
		}, "stop r1", []string{"stop r1", "pause a1"}, map[string]string{"r1": ui.PlayEnded, "a1": ui.PlayPaused}},
		{"a stop of a stream gone, then two presses", func(_ *testing.T, c *Core) {
			c.sysWant, c.sysStream = map[string]bool{"busy:1": true}, map[string]string{"busy:1": "s9"}
			c.quiet("busy:1")
			playpause(c)
			playpause(c)
		}, "pause a1", []string{"stop s9", "pause a1", "resume a1"}, map[string]string{"a1": ui.PlayPlaying}},
		{"two quick choices in the output picker", func(t *testing.T, c *Core) {
			c.audioOutputs(outputsOf(route.Speaker, "", speaker, dac))
			c.openOutputPicker()
			m, ok := overlayOf[*menuOverlay](c)
			if !ok {
				t.Fatal("no output picker")
			}
			choose(t, m.entries, "KA3")
			choose(t, m.entries, tr.T("%s · in use", tr.T("Phone speaker")))
		}, "pick usb:1", []string{"pick usb:1", "pick speaker"}, map[string]string{"output": route.Speaker}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := menuCore(t)
			c.broker = &broker{c: c, clients: map[string]*wire.Client{}}
			c.streams = map[string]audio.Stream{music.ID: music}
			f := &lateControls{late: tc.late, state: map[string]string{music.ID: ui.PlayPlaying, "r1": ui.PlayPlaying}}
			go wire.Serve(filepath.Join(c.cfg.RunDir, svc.AudiodSock), f.handle)
			waitSock(t, filepath.Join(c.cfg.RunDir, svc.AudiodSock))
			tc.do(t, c)
			if got := f.requests(t, len(tc.want)); !slices.Equal(got, tc.want) {
				t.Fatalf("audiod got %q; want %q", got, tc.want)
			}
			f.mu.Lock()
			for k, want := range tc.end {
				if f.state[k] != want {
					t.Errorf("audiod ends with %s %s; want %s", k, f.state[k], want)
				}
			}
			f.mu.Unlock()
			// The Shell's own copy: the output audiod answered last, and
			// the music as the app leaves it next, not as pressed.
			settled := func() bool { return c.outputs.Picked == tc.end["output"] }
			if end, ok := tc.end[music.ID]; ok {
				next := map[string]string{ui.PlayPlaying: ui.PlayPaused, ui.PlayPaused: ui.PlayPlaying}[end]
				c.audioStream(audio.Stream{ID: music.ID, App: music.App, Name: music.Name, Category: audio.Media, State: next})
				settled = func() bool { s := c.nowPlaying(); return s != nil && s.State == next }
			}
			for deadline := time.After(10 * time.Second); !settled(); {
				select {
				case job := <-c.ev:
					job()
				case <-deadline:
					t.Fatalf("the Shell has the music %+v and the output %q picked", c.nowPlaying(), c.outputs.Picked)
				}
			}
		})
	}
}
