package shell

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// fakePlayerSide is audiod's or mediad's side of a video player: the
// controls in the order they took effect there. A pause may take slow to
// (an emulator starved by the ones beside it).
type fakePlayerSide struct {
	mu    sync.Mutex
	ops   []string
	state string
}

func (f *fakePlayerSide) handle(slow time.Duration) wire.Handler {
	return func(method string, params json.RawMessage) (any, error) {
		var a struct{ Op string }
		_ = json.Unmarshal(params, &a)
		if method == svc.MediaPlayerClose {
			a.Op = ui.OpClose
		}
		if a.Op == ui.OpPause {
			time.Sleep(slow)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		switch a.Op {
		case ui.OpPause:
			f.state = ui.PlayPaused
		case ui.OpResume:
			f.state = ui.PlayPlaying
		}
		if a.Op != ui.OpState {
			f.ops = append(f.ops, a.Op)
		}
		return ui.VideoState{Player: "play1", Stream: "play1", State: f.state}, nil
	}
}

func (f *fakePlayerSide) took() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.ops)
}

// newVideoTest: an app in front whose screen has a media node that names
// no stream yet, and its player of a video with sound, just opened.
func newVideoTest(t *testing.T, slowPause time.Duration) (*locTest, *App, *videoPlayer, *fakePlayerSide, *fakePlayerSide) {
	a := locApp("com.test.video")
	lt := newLocTest(t, a)
	c := lt.c
	c.cfg.RunDir = t.TempDir()
	c.broker.clients = map[string]*wire.Client{}
	sound, picture := &fakePlayerSide{state: ui.PlayPlaying}, &fakePlayerSide{state: ui.PlayPlaying}
	go wire.Serve(filepath.Join(c.cfg.RunDir, svc.AudiodSock), sound.handle(slowPause))
	go wire.Serve(filepath.Join(c.cfg.RunDir, svc.MediadSock), picture.handle(slowPause))
	waitSock(t, filepath.Join(c.cfg.RunDir, svc.AudiodSock))
	waitSock(t, filepath.Join(c.cfg.RunDir, svc.MediadSock))
	a.stack = []*View{newView(ui.Screen{ID: "play", Body: []ui.Node{{Kind: ui.KindMedia, ID: "video"}}})}
	c.fg = a
	p := &videoPlayer{id: "play1", app: a, media: "p1", audioID: "a1", opened: time.Now()}
	c.players = map[string]*videoPlayer{p.id: p}
	return lt, a, p, sound, picture
}

// A video just opened is held until the app's screen names its stream,
// then let go, then closed: audiod and mediad take the three in that
// order however long the pause takes there. Each sent from a goroutine of
// its own, the resume could overtake the pause and leave the video at
// 0:00 (QEMU under parallel load), its picture or its sound held for good.
func TestVideoControlsInOrder(t *testing.T) {
	if !alone(t) {
		return
	}
	lt, a, p, sound, picture := newVideoTest(t, 200*time.Millisecond)
	c := lt.c
	c.reconcileVideos()
	if !p.away {
		t.Fatal("a player that no screen names yet plays")
	}
	a.top().S.Body[0].Stream = p.id
	c.reconcileVideos()
	if p.away {
		t.Fatal("a player on screen is held")
	}
	c.closeVideo(p)
	lt.pump("audiod and mediad to take the controls", func() bool { return len(sound.took()) == 3 && len(picture.took()) == 3 })
	if got, want := sound.took(), []string{ui.OpPause, ui.OpResume, ui.OpStop}; !slices.Equal(got, want) {
		t.Errorf("audiod took %v, want %v", got, want)
	}
	if got, want := picture.took(), []string{ui.OpPause, ui.OpResume, ui.OpClose}; !slices.Equal(got, want) {
		t.Errorf("mediad took %v, want %v", got, want)
	}
}

// While the shell holds a player (its stream not on screen) the app is
// told it plays: the app paused nothing. Told paused, the gallery stopped
// asking and showed 0:00 for good once the shell let the video go. The
// app's own pause is the app's to see.
func TestVideoStateHidesTheShellsHold(t *testing.T) {
	lt, a, p, _, picture := newVideoTest(t, 0)
	c := lt.c
	c.reconcileVideos()
	lt.pump("the hold to reach mediad", func() bool { return len(picture.took()) == 1 })
	ask := func(op string) ui.VideoState {
		t.Helper()
		var st ui.VideoState
		answered := false
		c.controlVideo(a, ui.VideoArgs{Player: p.id, Op: op}, func(v any, err error) {
			if err != nil {
				t.Errorf("%s: %v", op, err)
			}
			st, _ = v.(ui.VideoState)
			answered = true
		})
		lt.pump("the answer to "+op, func() bool { return answered })
		return st
	}
	if st := ask(ui.OpState); st.State != ui.PlayPlaying {
		t.Fatalf("held by the shell, the app is told %q", st.State)
	}
	a.top().S.Body[0].Stream = p.id
	c.reconcileVideos()
	if st := ask(ui.OpPause); st.State != ui.PlayPaused {
		t.Fatalf("paused by the app, the app is told %q", st.State)
	}
	if st := ask(ui.OpState); st.State != ui.PlayPaused {
		t.Fatalf("paused by the app, its poll is told %q", st.State)
	}
}

// videoOpenTest is an app handed a video of the library whose name, and
// the name of the file it came from, are the user's; the test reads the
// Shell's log. mediad and audiod answer with the test's handlers.
type videoOpenTest struct {
	*locTest
	a    *App
	it   *mediaItem
	src  string // the file the user added
	logs *syncBuffer
}

func newVideoOpenTest(t *testing.T, mediad wire.FileHandler, audiod wire.Handler) *videoOpenTest {
	a := locApp("com.test.video")
	lt := newLocTest(t, a)
	c := lt.c
	logs := &syncBuffer{}
	c.log = log.New(logs, "", 0)
	c.cfg.RunDir = t.TempDir()
	c.broker.clients = map[string]*wire.Client{}
	c.players = map[string]*videoPlayer{}
	c.media = openMedia(filepath.Join(c.cfg.StateDir, "media"), "", t.Logf)
	src := filepath.Join(t.TempDir(), "Holiday at the lake.webm")
	if err := os.WriteFile(src, []byte("webm bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	it, err := c.media.addVideo(src, "Holiday at the lake", "webm", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	c.media.grant(a.M.ID, it)
	go wire.ServeFiles(filepath.Join(c.cfg.RunDir, svc.MediadSock), mediad)
	go wire.Serve(filepath.Join(c.cfg.RunDir, svc.AudiodSock), audiod)
	waitSock(t, filepath.Join(c.cfg.RunDir, svc.MediadSock))
	waitSock(t, filepath.Join(c.cfg.RunDir, svc.AudiodSock))
	return &videoOpenTest{locTest: lt, a: a, it: it, src: src, logs: logs}
}

// refuseAll is a service that refuses every request.
func refuseAll(why string) wire.Handler {
	return func(string, json.RawMessage) (any, error) { return nil, errors.New(why) }
}

func refuseAllFiles(why string) wire.FileHandler {
	return func(_ string, _ json.RawMessage, files []*os.File) (any, error) {
		closeFiles(files)
		return nil, errors.New(why)
	}
}

// openingMediad opens every video as play1; it refuses controls with why.
func openingMediad(why string) wire.FileHandler {
	return func(method string, _ json.RawMessage, files []*os.File) (any, error) {
		closeFiles(files)
		switch method {
		case svc.MediaPlayerOpen:
			return ui.VideoState{Player: "play1", Stream: "play1", State: ui.PlayPlaying, W: 160, H: 90}, nil
		case svc.MediaPlayerClose:
			return map[string]bool{"closed": true}, nil
		}
		return nil, errors.New(why)
	}
}

func (vt *videoOpenTest) open(media string) error {
	vt.t.Helper()
	var got error
	answered := false
	vt.c.openVideo(vt.a, ui.VideoArgs{Media: media}, func(_ any, err error) { got, answered = err, true })
	vt.pump("the answer to video.open", func() bool { return answered })
	return got
}

func (vt *videoOpenTest) control(p *videoPlayer, op string) error {
	vt.t.Helper()
	var got error
	answered := false
	vt.c.controlVideo(vt.a, ui.VideoArgs{Player: p.id, Op: op}, func(_ any, err error) { got, answered = err, true })
	vt.pump("the answer to "+op, func() bool { return answered })
	return got
}

// private: what the log says of a video names neither the video nor
// the file it came from, nor where the library keeps it.
func (vt *videoOpenTest) private() {
	vt.t.Helper()
	logs := vt.logs.String()
	for _, s := range []string{vt.it.Name, filepath.Base(vt.src), filepath.Dir(vt.src), vt.c.media.path(vt.it), vt.c.media.dir} {
		if strings.Contains(logs, s) {
			vt.t.Errorf("the log has %q:\n%s", s, logs)
		}
	}
}

// refused: the log has n lines of refused opens, the last of them with
// the app, the video's library ID and why.
func (vt *videoOpenTest) refused(n int, id, why string) {
	vt.t.Helper()
	var got []string
	for _, l := range strings.Split(vt.logs.String(), "\n") {
		if strings.Contains(l, "not opened") {
			got = append(got, l)
		}
	}
	if len(got) != n {
		vt.t.Fatalf("%d refused opens logged, want %d:\n%s", len(got), n, vt.logs.String())
	}
	if l := got[n-1]; !strings.Contains(l, vt.a.M.ID) || !strings.Contains(l, "video "+id+" ") || !strings.Contains(l, why) {
		vt.t.Errorf("the refusal is logged as %q, want the app, video %s and %q", l, id, why)
	}
	vt.private()
}

// A video the app may not have, or that is not there, is refused with a
// line in the log: the selftest's failure dump said nothing of it.
func TestVideoOpenRefusedNoSuchVideoLogged(t *testing.T) {
	vt := newVideoOpenTest(t, refuseAllFiles("not asked"), refuseAll("not asked"))
	other := locApp("com.test.other")
	photo := vt.c.media.items[0]
	vt.c.media.grant(vt.a.M.ID, photo)
	asks := []struct {
		a     *App
		media string
		id    string
	}{
		{vt.a, ui.MediaPrefix + "p99", "p99"},
		{vt.a, ui.MediaPrefix + photo.ID, photo.ID},
		{other, ui.MediaPrefix + vt.it.ID, vt.it.ID},
		{vt.a, "music:Holiday at the lake.webm", "?"},
	}
	for i, ask := range asks {
		vt.a = ask.a
		if err := vt.open(ask.media); err == nil || err.Error() != "no such video" {
			t.Fatalf("%s: %v", ask.media, err)
		}
		vt.refused(i+1, ask.id, "no such video")
	}
}

func TestVideoOpenRefusedTooManyLogged(t *testing.T) {
	vt := newVideoOpenTest(t, refuseAllFiles("not asked"), refuseAll("not asked"))
	for _, id := range []string{"play1", "play2"} {
		vt.c.players[id] = &videoPlayer{id: id, app: vt.a, media: vt.it.ID, opened: time.Now()}
	}
	if err := vt.open(ui.MediaPrefix + vt.it.ID); err == nil {
		t.Fatal("a third video opened")
	}
	vt.refused(1, vt.it.ID, "too many videos open")
}

// A file gone from the library: the app is not told where it was either.
func TestVideoOpenRefusedUnreadableLogged(t *testing.T) {
	vt := newVideoOpenTest(t, refuseAllFiles("not asked"), refuseAll("not asked"))
	if err := os.Remove(vt.c.media.path(vt.it)); err != nil {
		t.Fatal(err)
	}
	err := vt.open(ui.MediaPrefix + vt.it.ID)
	vt.refused(1, vt.it.ID, "no such file or directory")
	if err == nil || strings.Contains(err.Error(), vt.c.media.dir) {
		t.Fatalf("the app is told %v", err)
	}
}

func TestVideoOpenRefusedByMediadLogged(t *testing.T) {
	why := "not a video this device plays: exit status 1"
	vt := newVideoOpenTest(t, refuseAllFiles(why), refuseAll("audiod: 32 streams open"))
	if err := vt.open(ui.MediaPrefix + vt.it.ID); err == nil || !strings.Contains(err.Error(), why) {
		t.Fatalf("the app is told %v", err)
	}
	vt.refused(1, vt.it.ID, why)
}

// The app stopped while mediad opened its video: the player is closed.
func TestVideoOpenForStoppedAppLogged(t *testing.T) {
	vt := newVideoOpenTest(t, openingMediad("not asked"), refuseAll("audiod: 32 streams open"))
	var got error
	answered := false
	vt.c.openVideo(vt.a, ui.VideoArgs{Media: ui.MediaPrefix + vt.it.ID}, func(_ any, err error) { got, answered = err, true })
	vt.a.running = false
	vt.pump("the answer to video.open", func() bool { return answered })
	if got == nil || len(vt.c.players) != 0 {
		t.Fatalf("a stopped app's video opened: %v", got)
	}
	vt.refused(1, vt.it.ID, "app stopped")
}

// mediad slow to open (its decoder reading its libraries from a disk after
// the machine dropped its page cache, selftest part svccrash on all three
// form factors at once): the page said opening for 15 s, then a reason in
// English, and the player mediad opened after that went on decoding for no
// one, one of mediad's four. Now the app is told at playerOpenWait that the
// media service did not answer, and the late player is closed.
func TestVideoOpenTooSlowAnsweredAndClosed(t *testing.T) {
	saved := playerOpenWait
	playerOpenWait = 300 * time.Millisecond
	t.Cleanup(func() { playerOpenWait = saved })
	late := make(chan struct{})
	var mu sync.Mutex
	var closed []string
	mediad := func(method string, params json.RawMessage, files []*os.File) (any, error) {
		closeFiles(files)
		switch method {
		case svc.MediaPlayerOpen:
			<-late
			return ui.VideoState{Player: "play1", Stream: "play1", State: ui.PlayPlaying, W: 160, H: 90}, nil
		case svc.MediaPlayerClose:
			mu.Lock()
			closed = append(closed, string(params))
			mu.Unlock()
			return map[string]bool{"closed": true}, nil
		}
		return nil, errors.New("not asked")
	}
	vt := newVideoOpenTest(t, mediad, refuseAll("audiod: 32 streams open"))
	if err := vt.open(ui.MediaPrefix + vt.it.ID); err == nil || err.Error() != tr.T("the media service did not answer") {
		t.Fatalf("the app is told %v", err)
	}
	vt.refused(1, vt.it.ID, "mediad did not answer in 300ms")
	close(late)
	vt.pump("the late player closed", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(closed) == 1
	})
	if !strings.Contains(closed[0], `"play1"`) || len(vt.c.players) != 0 {
		t.Fatalf("closed %q, the Shell's players %v", closed, vt.c.players)
	}
	if logs := vt.logs.String(); !strings.Contains(logs, vt.a.M.ID+": video "+vt.it.ID+" opened as play1 ") || !strings.Contains(logs, "too late: closed") {
		t.Fatalf("no line of the late player:\n%s", logs)
	}
	vt.private()
}

// audiod refusing the sound's ring: the video plays without sound, and
// the log says why.
func TestVideoSoundRefusedLogged(t *testing.T) {
	why := "audiod: 32 streams open"
	vt := newVideoOpenTest(t, openingMediad("not asked"), refuseAll(why))
	if err := vt.open(ui.MediaPrefix + vt.it.ID); err != nil {
		t.Fatal(err)
	}
	logs := vt.logs.String()
	if !strings.Contains(logs, vt.a.M.ID+": video "+vt.it.ID+" plays without sound: "+why) {
		t.Fatalf("no line of the sound refused:\n%s", logs)
	}
	vt.private()
}

// mediad refusing the controls of a player still open (its decoder would
// not start again) has stopped the video: one line, though the app goes on
// asking. A closed player's controls are refused by the Shell without a
// line: the app's poll may come after its close.
func TestVideoControlRefusedLoggedOnce(t *testing.T) {
	why := "the decoder did not start again: exit status 1"
	vt := newVideoOpenTest(t, openingMediad(why), refuseAll("audiod: 32 streams open"))
	p := &videoPlayer{id: "play1", app: vt.a, media: vt.it.ID, opened: time.Now()}
	vt.c.players[p.id] = p
	for _, op := range []string{ui.OpState, ui.OpSeek, ui.OpState} {
		if err := vt.control(p, op); err == nil {
			t.Fatalf("%s: mediad's refusal not passed on", op)
		}
	}
	line := vt.a.M.ID + ": video " + vt.it.ID + " (play1) state refused: " + why
	if n := strings.Count(vt.logs.String(), "refused"); n != 1 || !strings.Contains(vt.logs.String(), line) {
		t.Fatalf("%d lines of refused controls, want 1 (%q):\n%s", n, line, vt.logs.String())
	}
	vt.c.closeVideo(p)
	if err := vt.control(p, ui.OpState); err == nil {
		t.Fatal("a closed player answered")
	}
	if n := strings.Count(vt.logs.String(), "refused"); n != 1 {
		t.Fatalf("a closed player's control is logged:\n%s", vt.logs.String())
	}
	vt.private()
}

// mediad killed mid-video (selftest part svccrash): the new process has no
// such player. The app used to be told so at each poll, which the gallery
// ignores, so it said playing over a picture that stood still for good.
// Now the answer is the video failed, with no player left (the gallery
// then offers to play it again, which opens a new one), and the Shell's
// player is closed, its sound stopped.
func TestVideoPlayerLostWithMediad(t *testing.T) {
	for _, op := range []string{ui.OpState, ui.OpSeek} {
		t.Run(op, func(t *testing.T) {
			var mu sync.Mutex
			var stopped []string
			audiod := func(method string, params json.RawMessage) (any, error) {
				if method == svc.AudioControl {
					mu.Lock()
					stopped = append(stopped, string(params))
					mu.Unlock()
				}
				return map[string]bool{"ok": true}, nil
			}
			vt := newVideoOpenTest(t, openingMediad("no such player"), audiod)
			p := &videoPlayer{id: "play1", app: vt.a, media: vt.it.ID, opened: time.Now(), audioID: "a1"}
			vt.c.players[p.id] = p
			var st ui.VideoState
			var got error
			answered := false
			vt.c.controlVideo(vt.a, ui.VideoArgs{Player: p.id, Op: op}, func(v any, err error) {
				st, _ = v.(ui.VideoState)
				got, answered = err, true
			})
			vt.pump("the answer to "+op, func() bool { return answered })
			if got != nil || st.State != ui.PlayFailed || st.Player != "" || st.Error == "" {
				t.Fatalf("the app is told %+v, %v; want failed, no player, and why", st, got)
			}
			if len(vt.c.players) != 0 {
				t.Errorf("the lost player is still open: %v", vt.c.players)
			}
			vt.pump("its sound stopped", func() bool {
				mu.Lock()
				defer mu.Unlock()
				return slices.ContainsFunc(stopped, func(s string) bool { return strings.Contains(s, `"a1"`) && strings.Contains(s, ui.OpStop) })
			})
		})
	}
}
