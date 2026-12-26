package shell

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/media/codecs"
	"github.com/kario-os/kario/media/testmedia"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The selftest's media formats (40-testing.md §16): the test media's
// clips (media/testmedia) played as a person's are, the videos by mediad
// as the gallery's, the sound by audiod as Music's, each as the image's
// codecs say (testmedia.Clip.Want), and the first MIDI clip (midi.mid) as
// the ringtone too.
// The steps leave the album, Music and the ringtone as they found them.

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
	t0 := time.Now()
	c.probeVideos()
	if _, ok := r.waitFor(func(string) bool { return !c.probingVideos() }, 4*videoWait); !ok {
		return errors.New("mediad has not answered every clip's probe")
	}
	fmt.Fprintf(r.Out, "PHONE-FORMATS: probes: %d videos answered or given up in %.1f s\n", len(all), time.Since(t0).Seconds())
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
	rang := false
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
		} else if cl.Audio == "midi" && !rang {
			rang = true
			if err := r.ringWithClip(tracks[i]); err != nil {
				errs = append(errs, fmt.Errorf("%s as the ringtone: %v", cl.Name, err))
			} else {
				fmt.Fprintf(r.Out, "PHONE-FORMATS: ringtone: %s rang over and over\n", cl.Name)
			}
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

// ringWithClip picks track t (a MIDI clip) as the ringtone, as
// Settings does, and rings as for a call: audiod plays it in the ring
// category past its end and from its start again. The ringtone is put
// back after.
func (r *Runner) ringWithClip(t musicTrack) error {
	c := r.C
	if c.silentSound(audio.Ring) {
		return errors.New("the phone does not ring in its sound mode")
	}
	set := func(id string) error {
		var err error
		done := false
		c.soundSetting(ui.SettingArgs{Key: ui.SettingRingtone, Text: id}, func(e error) { err, done = e, true })
		if _, ok := r.waitFor(func(string) bool { return done }, 10000); !ok {
			return errors.New("settings.set ringtone did not answer")
		}
		return err
	}
	was := c.settings.Ringtone
	if err := set(t.ID); err != nil {
		return fmt.Errorf("not taken: %v", err)
	}
	defer func() { _ = set(was) }()
	const key = "ring:formats"
	c.sound(key, "ringtone", audio.Ring)
	defer c.quiet(key)
	var now audio.Stream
	var asked time.Time
	var furthest int
	looped := false
	r.waitFor(func(string) bool {
		id := c.sysStream[key]
		if id == "" || time.Since(asked) < 250*time.Millisecond {
			return false
		}
		asked = time.Now()
		st, ok := r.audioStreamState(id)
		if !ok {
			return true
		}
		now = st
		looped = looped || furthest >= 2000 && st.PosMS < furthest-1000
		furthest = max(furthest, st.PosMS)
		return looped || st.State == ui.PlayEnded
	}, 20000)
	switch {
	case now.ID == "":
		return errors.New("audiod plays no ringtone")
	case now.Category != audio.Ring || now.Format != t.Format:
		return fmt.Errorf("audiod plays %s %q, want the ring category's %q", now.Category, now.Format, t.Format)
	case !looped:
		return fmt.Errorf("played to %d ms (%s), not past its end again", furthest, now.State)
	}
	return nil
}

// The album's test photos (media/testmedia's Pictures, HEIC and AVIF):
// photo-sample puts one in the album as a file a phone receives (USB, an
// MMS, an app's) is put; photo-shown checks what the gallery shows of it,
// as the frame gets it.

// photoShownWait is how long (ms, times the run's Scale) a test photo's
// picture may take: phone-mediad starts the decoder in its sandbox, which
// reads its libraries from the disk the first time.
var photoShownWait = 30000

// photoSample is the step photo-sample.
func (r *Runner) photoSample(arg string) error {
	file, name, _ := strings.Cut(strings.TrimSpace(arg), " ")
	name = strings.TrimSpace(name)
	p, ok := testmedia.PictureByName(file)
	if !ok || name == "" {
		return errors.New("usage: photo-sample <file> <name>, the file one of media/testmedia's pictures")
	}
	raw, err := testmedia.PictureFile(file)
	if err != nil {
		return err
	}
	c := r.C
	n := len(c.media.items)
	it, err := c.media.add(raw, name, c.now().AddDate(0, 0, -30))
	switch {
	case p.Damaged && err == nil:
		c.media.remove(it)
		return fmt.Errorf("%s: taken as %s (%d x %d), want it refused", file, it.ID, it.W, it.H)
	case p.Damaged && len(c.media.items) != n:
		return fmt.Errorf("%s: refused (%v), and the album has %d photos, not %d", file, err, len(c.media.items), n)
	case p.Damaged:
		fmt.Fprintf(r.Out, "PHONE-PHOTOS: %s: refused (%v), the album's %d photos as they were\n", file, err, n)
		return nil
	case err != nil:
		return fmt.Errorf("%s: not taken: %v", file, err)
	case it.W != p.W || it.H != p.H:
		return fmt.Errorf("%s: taken %d x %d, want %d x %d", file, it.W, it.H, p.W, p.H)
	}
	c.log.Printf("selftest: photo %s (%s, %s) put into the album", it.ID, name, file)
	return nil
}

// photoShown is the step photo-shown.
func (r *Runner) photoShown(arg string) error {
	file, name, _ := strings.Cut(strings.TrimSpace(arg), " ")
	name = strings.TrimSpace(name)
	p, ok := testmedia.PictureByName(file)
	if !ok || p.Damaged || name == "" {
		return errors.New("usage: photo-shown <file> <name>, the file one of media/testmedia's pictures the album takes")
	}
	c := r.C
	var it *mediaItem
	for _, x := range c.media.items {
		if x.Name == name {
			it = x
		}
	}
	if it == nil {
		return fmt.Errorf("no photo %q in the album", name)
	}
	var n *ui.Node
	if v := c.current().top(); v != nil {
		for i := range v.S.Body {
			if c.media.get(v.S.Body[i].Src) == it && (n == nil || v.S.Body[i].Kind == ui.KindImage) {
				n = &v.S.Body[i]
			}
		}
	}
	if n == nil {
		return fmt.Errorf("the screen shows no photo %q", name)
	}
	node := *n
	var w, h int
	var at func(x, y int) testmedia.RGB
	what, turn := "thumbnail", 0
	look := func() bool {
		t := c.thumbImage(it, inlineThumb)
		if t == nil {
			return false
		}
		w, h, at = t.W, t.H, photoPixels(t.Pix, t.W)
		return true
	}
	if node.Kind == ui.KindImage {
		what, turn = "full view", node.Turn
		look = func() bool {
			f := c.frameSrc(node.Src, node.Rows, node.Turn, node.Secure, false)
			if f == nil || f.RGB == "" {
				return false
			}
			pix, err := base64.StdEncoding.DecodeString(f.RGB)
			if err != nil || len(pix) < 3*f.W*f.H {
				return false
			}
			w, h, at = f.W, f.H, photoPixels(pix, f.W)
			return true
		}
	}
	path := c.media.path(it)
	t0 := time.Now()
	if !codecs.Decodes(p.Codec) {
		// phone-mediad is asked and fails; the album shows no picture.
		asked := func() bool {
			c.media.fails.mu.Lock()
			defer c.media.fails.mu.Unlock()
			_, ok := c.media.fails.retry[path]
			return ok
		}
		_, ok := r.waitFor(func(string) bool { return look() || asked() }, photoShownWait)
		switch {
		case w > 0:
			return fmt.Errorf("%s: its %s shown (%d x %d), though the image does not decode %s", file, what, w, h, p.Codec)
		case !ok:
			return fmt.Errorf("%s: phone-mediad not asked for its %s in %.1f s", file, what, time.Since(t0).Seconds())
		}
		fmt.Fprintf(r.Out, "PHONE-PHOTOS: %s: %s not shown, the image does not decode %s (%s)\n", file, what, p.Codec, r.mediadSays(path))
		return nil
	}
	if _, ok := r.waitFor(func(string) bool { return look() }, photoShownWait); !ok {
		return fmt.Errorf("%s: its %s not shown in %.1f s (%s)", file, what, time.Since(t0).Seconds(), r.mediadSays(path))
	}
	if err := p.Shows(w, h, turn, at); err != nil {
		return fmt.Errorf("its %s: %v", what, err)
	}
	fmt.Fprintf(r.Out, "PHONE-PHOTOS: %s: %s %d x %d shown in %.1f s\n", file, what, w, h, time.Since(t0).Seconds())
	return nil
}

// photoPixels reads the pixels of a picture w wide, 3 bytes each.
func photoPixels(pix []byte, w int) func(x, y int) testmedia.RGB {
	return func(x, y int) testmedia.RGB {
		i := 3 * (y*w + x)
		return testmedia.RGB{pix[i], pix[i+1], pix[i+2]}
	}
}

// mediadSays is phone-mediad's answer now for the album's photo at path,
// for a step's message.
func (r *Runner) mediadSays(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return err.Error()
	}
	defer f.Close()
	if _, err := r.C.mediadPicture(f, 64, 64); err != nil {
		return "phone-mediad: " + err.Error()
	}
	return "phone-mediad decodes it now"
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
