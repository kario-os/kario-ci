package shell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/amr"
	"github.com/kario-os/kario/media/codecs"
	"github.com/kario-os/kario/media/decoder"
	"github.com/kario-os/kario/mms"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The selftest's voice note (step amr-record, 11-platform-architecture.md
// §18.1): recorded as Messages is to record one for an MMS, which the
// app has yet to do, and played back as Music plays sound.
const (
	amrApp    = "com.phone.messages"
	amrTakeMS = 1500
	amrFolder = "AMR"
)

// amrRecord is the step amr-record.
func (r *Runner) amrRecord() error {
	c := r.C
	dec := decoder.Find()
	if !codecs.Encodes(codecs.AMRNB) {
		err := amr.Check(dec)
		if !errors.Is(err, amr.ErrNoEncoder) {
			return fmt.Errorf("an image without the patented formats: %v, want %v", err, amr.ErrNoEncoder)
		}
		if p, lerr := exec.LookPath(amr.Program); lerr == nil {
			return fmt.Errorf("an image without the patented formats has %s", p)
		}
		fmt.Fprintf(r.Out, "PHONE-AMR: none: %v\n", err)
		return nil
	}
	if err := c.audioRPC(svc.AudioMicTake, map[string]int{"ms": amrTakeMS}, nil); err != nil {
		return fmt.Errorf("mic: %w", err)
	}
	var s audio.Stream
	rings, err := c.broker.rpcFiles(svc.Audiod, svc.AudioOpen, map[string]string{"app": amrApp, "name": "voice note", "category": audio.Media, "dir": svc.AudioDirRecord}, &s)
	if err != nil || len(rings) != 1 {
		closeFiles(rings)
		return fmt.Errorf("no recording from audiod (%v)", err)
	}
	ring, err := audio.MapRing(rings[0])
	rings[0].Close()
	if err == nil {
		defer ring.Close()
	}
	// The take is in the ring at once: stopped, the ring holds it all.
	if serr := c.audioRPC(svc.AudioControl, map[string]string{"id": s.ID, "op": ui.OpStop}, nil); err == nil && serr != nil {
		err = fmt.Errorf("the recording did not stop: %v", serr)
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var file bytes.Buffer
	w, err := amr.NewWriter(ctx, dec, &file, audio.Rate, amrTakeMS*time.Millisecond)
	if err != nil {
		return err
	}
	buf := make([]int16, audio.Rate/10)
	took := 0
	for n := ring.Read(buf); n > 0 || !ring.Finished(); n = ring.Read(buf) {
		if n == 0 {
			if ctx.Err() != nil {
				w.Close()
				return fmt.Errorf("the stopped recording's ring did not end: %d samples", took)
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		took += n
		if err := w.Write(buf[:n]); err != nil {
			w.Close()
			return err
		}
	}
	if err := w.Close(); err != nil {
		return err
	}
	d, ok := mms.AMRLength(file.Bytes())
	if want := amrTakeMS * audio.Rate / 1000; !ok || took != want || d != amrTakeMS*time.Millisecond {
		return fmt.Errorf("%d samples of the microphone's %d coded into %v of AMR-NB (%d bytes), want %d ms", took, want, d, file.Len(), amrTakeMS)
	}
	if err := r.playVoiceNote(file.Bytes()); err != nil {
		return fmt.Errorf("the voice note: %v", err)
	}
	fmt.Fprintf(r.Out, "PHONE-AMR: %d ms of the microphone, %d bytes of AMR-NB, coded %s; audiod played it\n", d.Milliseconds(), file.Len(), dec)
	return nil
}

// playVoiceNote puts the AMR file b in Music and has audiod play it a
// second, through the image's FFmpeg; Music is left as it was.
func (r *Runner) playVoiceNote(b []byte) error {
	c := r.C
	l := c.music()
	dir := filepath.Join(c.musicDir(), amrFolder)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	defer func() {
		_ = os.RemoveAll(dir)
		l.scan()
	}()
	if err := os.WriteFile(filepath.Join(dir, "voice.amr"), b, 0o600); err != nil {
		return err
	}
	tracks := l.scan()
	i := slices.IndexFunc(tracks, func(t musicTrack) bool { return t.ID == "music:"+amrFolder+"/voice.amr" })
	if i < 0 {
		return errors.New("not in Music")
	}
	return r.playMusicClip(tracks[i])
}
