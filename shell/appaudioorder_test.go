package shell

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// appAudioCore is menuCore with the music app's streams and lateControls
// as its audiod, answering with the whole stream as audiod does.
func appAudioCore(t *testing.T, f *lateControls, streams ...audio.Stream) *Core {
	t.Helper()
	c := menuCore(t)
	c.broker = &broker{c: c, clients: map[string]*wire.Client{}}
	known := map[string]audio.Stream{}
	for _, s := range streams {
		known[s.ID] = s
	}
	c.streams = maps.Clone(known)
	sock := filepath.Join(c.cfg.RunDir, svc.AudiodSock)
	go wire.Serve(sock, func(method string, params json.RawMessage) (any, error) {
		out, err := f.handle(method, params)
		if s, ok := out.(audio.Stream); ok {
			whole := known[s.ID]
			whole.State = s.State
			out = whole
		}
		return out, err
	})
	waitSock(t, sock)
	return c
}

// appControl is the app's audio.control of req ("pause a1"); got has
// the state of each stream it gets back, or audiod's error.
func appControl(c *Core, a *App, req string, got *[]string) {
	op, id, _ := strings.Cut(req, " ")
	args, _ := json.Marshal(ui.AudioControlArgs{ID: id, Op: op})
	c.broker.dispatchAudio(a, ui.Msg{Cap: ui.CapAudioControl, Args: args}, func(v any, err error) {
		if err != nil {
			*got = append(*got, err.Error())
			return
		}
		*got = append(*got, v.(audio.Stream).State)
	})
}

// runJobsUntil runs the loop's jobs until done says so.
func runJobsUntil(t *testing.T, c *Core, done func() bool, what func() string) {
	t.Helper()
	for deadline := time.After(10 * time.Second); !done(); {
		select {
		case job := <-c.ev:
			job()
		case <-deadline:
			t.Fatal(what())
		}
	}
}

// An app's own pause, resume and stop (audio.control) reach audiod in the
// order asked, however late audiod answers one: among themselves and with
// the headset's play / pause. The app gets each of audiod's answers, or
// its error, in that order; a press of play / pause just after the app's
// pause resumes, as one after the headset's own press does. Before, each
// of the app's requests went from a goroutine of its own, and the press
// went by audiod's last word.
func TestAppAudioControlsInOrder(t *testing.T) {
	music := audio.Stream{ID: "a1", App: "com.phone.music", Name: "Dawn", Category: audio.Media, State: ui.PlayPlaying}
	// A recording audiod has ended, its word not in yet.
	gone := audio.Stream{ID: "a2", App: music.App, Name: "memo", Category: "record", State: ui.PlayPlaying}
	app := &App{M: &Manifest{ID: music.App}}
	for _, tc := range []struct {
		name string
		// do: in order, the app's requests ("pause a1") and the
		// headset's presses ("playpause"); late: the request audiod
		// answers late; want: the requests it gets; replies: what the
		// app gets back; end: the music's state at audiod.
		do, want, replies []string
		late, end         string
	}{
		{"an app's quick pause, then resume", []string{"pause a1", "resume a1"},
			[]string{"pause a1", "resume a1"}, []string{ui.PlayPaused, ui.PlayPlaying}, "pause a1", ui.PlayPlaying},
		{"play / pause, then the app's resume", []string{"playpause", "resume a1"},
			[]string{"pause a1", "resume a1"}, []string{ui.PlayPlaying}, "pause a1", ui.PlayPlaying},
		{"the app's pause, then play / pause", []string{"pause a1", "playpause"},
			[]string{"pause a1", "resume a1"}, []string{ui.PlayPaused}, "pause a1", ui.PlayPlaying},
		{"a stop audiod refuses, then a pause", []string{"stop a2", "pause a1"},
			[]string{"stop a2", "pause a1"}, []string{"no stream a2", ui.PlayPaused}, "stop a2", ui.PlayPaused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &lateControls{late: tc.late, state: map[string]string{music.ID: ui.PlayPlaying}}
			c := appAudioCore(t, f, music, gone)
			var replies []string
			for _, req := range tc.do {
				if req == KeyPlayPause {
					c.mediaKey(KeyPlayPause)
					continue
				}
				appControl(c, app, req, &replies)
			}
			if got := f.requests(t, len(tc.want)); !slices.Equal(got, tc.want) {
				t.Fatalf("audiod got %q; want %q", got, tc.want)
			}
			runJobsUntil(t, c, func() bool { return len(replies) >= len(tc.replies) && len(c.mediaAsked) == 0 },
				func() string { return fmt.Sprintf("the app got %q; the Shell has %v asked", replies, c.mediaAsked) })
			if !slices.Equal(replies, tc.replies) {
				t.Errorf("the app got %q; want %q", replies, tc.replies)
			}
			f.mu.Lock()
			end := f.state[music.ID]
			f.mu.Unlock()
			if end != tc.end {
				t.Errorf("audiod ends with the music %s; want %s", end, tc.end)
			}
		})
	}
}

// Until audiod answers a play / pause, the headset's or the app's own,
// the volume keys go by what it asked: just after a pause they set the
// ring volume, just after a resume the media volume. Before, they went by
// audiod's last word.
func TestVolumeKeysFollowAPendingPress(t *testing.T) {
	app := &App{M: &Manifest{ID: "com.phone.music"}}
	press := func(c *Core) { c.mediaKey(KeyPlayPause) }
	appOp := func(op string) func(*Core) {
		return func(c *Core) {
			var got []string
			appControl(c, app, op+" a1", &got)
		}
	}
	for _, tc := range []struct {
		name string
		// was: the music's state as audiod last said; late: the request
		// audiod answers late; media: the key sets the media volume.
		was   string
		do    func(*Core)
		late  string
		media bool
	}{
		{"a press that pauses", ui.PlayPlaying, press, "pause a1", false},
		{"a press that resumes", ui.PlayPaused, press, "resume a1", true},
		{"the app's pause", ui.PlayPlaying, appOp(ui.OpPause), "pause a1", false},
		{"the app's resume", ui.PlayPaused, appOp(ui.OpResume), "resume a1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			music := audio.Stream{ID: "a1", App: app.M.ID, Name: "Dawn", Category: audio.Media, State: tc.was}
			f := &lateControls{late: tc.late, state: map[string]string{music.ID: tc.was}}
			c := appAudioCore(t, f, music)
			tc.do(c)
			ring, media := c.settings.RingVolume, c.mediaVolume()
			c.volumeKey(false)
			want := fmt.Sprintf(tr.T("Ring volume %d%%"), int(stepVolume(ring, false)*100+0.5))
			if tc.media {
				want = c.mediaVolumeShown(stepVolume(media, false))
			}
			if c.toast == nil || c.toast.body != want {
				t.Errorf("toast %+v, want %q", c.toast, want)
			}
			runJobsUntil(t, c, func() bool { return len(c.mediaAsked) == 0 },
				func() string { return fmt.Sprintf("the Shell still has %v asked", c.mediaAsked) })
		})
	}
}
