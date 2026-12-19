package shell

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/media/testmedia"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The selftest's media formats (40-testing.md §16): the test media's
// clips (media/testmedia) played as a person's are, the videos by mediad
// as the gallery's, the sound by audiod as Music's, each as the image's
// codecs say (testmedia.Clip.Want). The steps leave the album and Music as
// they found them.

// The apps the steps' players and streams are for, as mediad and audiod
// log them.
const (
	formatsVideoApp = "com.phone.gallery"
	formatsMusicApp = "com.phone.music"
)

// formatsPlayed is how far into a clip (ms) it must play: a second of its
// three.
const formatsPlayed = 1000

// videoFormats is the step video-formats.
func (r *Runner) videoFormats() error {
	clips, err := testmedia.Read(testmedia.GuestDir)
	if err != nil {
		return err
	}
	c := r.C
	type added struct {
		clip testmedia.Clip
		it   *mediaItem
	}
	var all []added
	defer func() {
		for _, a := range all {
			if c.media.get(a.it.ID) == a.it {
				c.media.remove(a.it)
			}
		}
	}()
	for _, cl := range clips {
		if !cl.IsVideo() {
			continue
		}
		ext := strings.TrimPrefix(filepath.Ext(cl.Name), ".")
		it, err := c.media.addVideo(filepath.Join(testmedia.GuestDir, cl.Name), "Format "+cl.Name, ext, c.now())
		if err != nil {
			return fmt.Errorf("%s: not put in the album: %v", cl.Name, err)
		}
		all = append(all, added{cl, it})
	}
	c.probeVideos()
	if _, ok := r.waitFor(func(string) bool { return !c.probingVideos() }, 4*videoWait); !ok {
		return errors.New("mediad has not answered every clip's probe")
	}
	var errs []error
	n := map[testmedia.Want]int{}
	for _, a := range all {
		cl, it, want := a.clip, a.it, a.clip.Want()
		n[want]++
		if want == testmedia.Refuse {
			if it.W != 0 || !strings.HasPrefix(it.probeErr, svc.MediaErrNoCodec+": "+cl.Video) {
				errs = append(errs, fmt.Errorf("%s: probed %dx%d (%q), want its %s picture refused", cl.Name, it.W, it.H, it.probeErr, cl.Video))
			}
			continue
		}
		if it.W != cl.Width || it.H != cl.Height {
			errs = append(errs, fmt.Errorf("%s: probed %dx%d (%q), want %dx%d", cl.Name, it.W, it.H, it.probeErr, cl.Width, cl.Height))
			continue
		}
		if err := r.playVideoClip(it, cl, want == testmedia.Play); err != nil {
			errs = append(errs, fmt.Errorf("%s: %v", cl.Name, err))
		}
	}
	fmt.Fprintf(r.Out, "PHONE-FORMATS: videos: %d to play, %d without their sound, %d refused\n", n[testmedia.Play], n[testmedia.Silent], n[testmedia.Refuse])
	return errors.Join(errs...)
}

// playVideoClip plays video it a second in a player of mediad's that no
// screen shows (the Shell pauses its own players off the screen); sound:
// with its sound, heard by audiod.
func (r *Runner) playVideoClip(it *mediaItem, cl testmedia.Clip, sound bool) error {
	c := r.C
	f, err := os.Open(c.media.path(it))
	if err != nil {
		return err
	}
	defer f.Close()
	var s audio.Stream
	rings, err := c.broker.rpcFiles(svc.Audiod, svc.AudioOpen, map[string]string{"app": formatsVideoApp, "name": cl.Name, "category": audio.Media, "dir": svc.AudioDirPlay}, &s)
	if err != nil || len(rings) != 1 {
		closeFiles(rings)
		return fmt.Errorf("no sound ring from audiod (%v)", err)
	}
	defer func() { _ = c.audioRPC(svc.AudioControl, map[string]string{"id": s.ID, "op": ui.OpStop}, nil) }()
	var st ui.VideoState
	params := map[string]any{"app": formatsVideoApp, "title": cl.Name, "max_w": 320, "max_h": 240, "at": 0.0}
	err = c.broker.rpcWith(svc.Mediad, svc.MediaPlayerOpen, params, []*os.File{f, rings[0]}, &st)
	rings[0].Close()
	if err != nil {
		return fmt.Errorf("mediad opened no player: %v", err)
	}
	defer func() {
		_ = c.broker.rpc(svc.Mediad, svc.MediaPlayerClose, map[string]string{"player": st.Player}, nil)
	}()
	if st.Sound != sound {
		return fmt.Errorf("the player's sound %v, want %v (%s)", st.Sound, sound, cl.Audio)
	}
	now := st
	var asked time.Time
	r.waitFor(func(string) bool {
		if time.Since(asked) >= 250*time.Millisecond {
			asked = time.Now()
			if err := c.broker.rpc(svc.Mediad, svc.MediaPlayerControl, map[string]string{"player": st.Player, "op": ui.OpState}, &now); err != nil {
				now.State, now.Error = ui.PlayFailed, err.Error()
			}
		}
		return now.PosMS >= formatsPlayed || now.State == ui.PlayFailed || now.State == ui.PlayEnded
	}, 15000)
	if now.PosMS < formatsPlayed {
		return fmt.Errorf("played to %d ms (%s %s), want %d", now.PosMS, now.State, now.Error, formatsPlayed)
	}
	if heard, _ := r.audioStreamState(s.ID); sound && heard.HeardMS < 250 {
		return fmt.Errorf("audiod heard %d ms of its sound, want 250", heard.HeardMS)
	}
	return nil
}

// musicFormats is the step music-formats.
func (r *Runner) musicFormats() error {
	clips, err := testmedia.Read(testmedia.GuestDir)
	if err != nil {
		return err
	}
	c := r.C
	l := c.music()
	dir := filepath.Join(c.musicDir(), "Formats")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	defer func() {
		_ = os.RemoveAll(dir)
		l.scan()
	}()
	var sounds []testmedia.Clip
	for _, cl := range clips {
		if cl.IsVideo() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(testmedia.GuestDir, cl.Name))
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, cl.Name), b, 0o600)
		}
		if err != nil {
			return err
		}
		sounds = append(sounds, cl)
	}
	tracks := l.scan()
	var errs []error
	n := map[testmedia.Want]int{}
	for _, cl := range sounds {
		want := cl.Want()
		n[want]++
		i := slices.IndexFunc(tracks, func(t musicTrack) bool { return t.ID == "music:Formats/"+cl.Name })
		if want == testmedia.Refuse {
			if i >= 0 {
				errs = append(errs, fmt.Errorf("%s: in Music as %s, though the image leaves %s out", cl.Name, tracks[i].Format, cl.Audio))
			}
			continue
		}
		if i < 0 {
			l.mu.Lock()
			why := "not in Music"
			if e := l.files[filepath.Join(dir, cl.Name)]; e != nil && e.err != nil {
				why += ": " + e.err.Error()
			}
			l.mu.Unlock()
			errs = append(errs, fmt.Errorf("%s: %s", cl.Name, why))
			continue
		}
		if err := r.playMusicClip(tracks[i]); err != nil {
			errs = append(errs, fmt.Errorf("%s: %v", cl.Name, err))
		}
	}
	fmt.Fprintf(r.Out, "PHONE-FORMATS: music: %d to play, %d left out\n", n[testmedia.Play], n[testmedia.Refuse])
	return errors.Join(errs...)
}

// playMusicClip has audiod play track t a second, as Music does.
func (r *Runner) playMusicClip(t musicTrack) error {
	var s audio.Stream
	req := map[string]any{"app": formatsMusicApp, "name": t.Title, "category": audio.Media, "track": t.spec("")}
	if err := r.C.audioRPC(svc.AudioPlay, req, &s); err != nil {
		return fmt.Errorf("audiod did not play it: %v", err)
	}
	defer func() { _ = r.C.audioRPC(svc.AudioControl, map[string]string{"id": s.ID, "op": ui.OpStop}, nil) }()
	now, ok := s, true
	var asked time.Time
	r.waitFor(func(string) bool {
		if time.Since(asked) >= 250*time.Millisecond {
			asked = time.Now()
			if st, there := r.audioStreamState(s.ID); there {
				now = st
			} else {
				ok = false
			}
		}
		return !ok || now.PosMS >= formatsPlayed || now.State == ui.PlayEnded
	}, 15000)
	if now.PosMS < formatsPlayed {
		return fmt.Errorf("played to %d ms (%s, %s), want %d", now.PosMS, now.State, now.Format, formatsPlayed)
	}
	return nil
}

// audioStreamState is audiod's stream id, while audiod has it.
func (r *Runner) audioStreamState(id string) (audio.Stream, bool) {
	var all struct {
		Streams []audio.Stream `json:"streams"`
	}
	if r.C.audioRPC(svc.AudioState, nil, &all) != nil {
		return audio.Stream{}, false
	}
	i := slices.IndexFunc(all.Streams, func(s audio.Stream) bool { return s.ID == id })
	if i < 0 {
		return audio.Stream{}, false
	}
	return all.Streams[i], true
}
